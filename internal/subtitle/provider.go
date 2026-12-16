package subtitle

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Provider 是在线字幕源。
type Provider interface {
	Name() string
	Search(ctx context.Context, q Query) ([]Result, error)
	// Download 返回字幕原始数据与文件名。
	Download(ctx context.Context, r Result) ([]byte, string, error)
}

// Query 是搜索条件。Langs 接受任意 NormalizeLang 可识别的标记。
type Query struct {
	Number string
	Title  string
	Langs  []string
	Part   int
	Year   int
}

// Result 是一条搜索结果。
type Result struct {
	Provider    string
	ID          string
	Title       string
	Lang        string
	Filename    string
	DownloadURL string
	Score       float64
	Downloads   int
}

func (q Query) text() string {
	if s := strings.TrimSpace(q.Number); s != "" {
		return s
	}
	return strings.TrimSpace(q.Title)
}

// wantedLangs 返回归一化后的期望语言（保持顺序，拆分双语）。
func (q Query) wantedLangs() []string {
	var out []string
	seen := map[string]bool{}
	for _, l := range q.Langs {
		c, _ := NormalizeLang(l)
		for _, p := range strings.Split(c, "+") {
			if p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// langWanted：lang 未知或 Langs 为空时视为可接受。
func (q Query) langWanted(lang string) bool {
	w := q.wantedLangs()
	if len(w) == 0 || lang == "" {
		return true
	}
	for _, l := range strings.Split(lang, "+") {
		for _, x := range w {
			if langMatches(l, x) {
				return true
			}
		}
	}
	return false
}

// relevant 判断结果文本（文件名/标题）是否与查询番号一致：
// 查询或结果无法识别番号时不排除；两者都有番号且不同则排除。
func (q Query) relevant(texts ...string) bool {
	qk, _, _, qcoded := analyzeFile(q.Number)
	if !qcoded {
		return true
	}
	anyCoded := false
	for _, t := range texts {
		if t == "" {
			continue
		}
		k, _, _, coded := analyzeFile(t)
		if coded {
			anyCoded = true
			if k == qk {
				return true
			}
		}
	}
	return !anyCoded
}

// scoreResult 综合番号匹配、语言偏好、分段与下载量打分。
func scoreResult(q Query, title, filename, lang string, downloads int) float64 {
	var s float64
	if q.Number != "" {
		qk, _, _, qcoded := analyzeFile(q.Number)
		if qcoded {
			matched, unknown := false, true
			for _, t := range []string{filename, title} {
				if t == "" {
					continue
				}
				if k, _, _, coded := analyzeFile(t); coded {
					unknown = false
					if k == qk {
						matched = true
					}
				}
			}
			switch {
			case matched:
				s += 100
			case unknown:
				s += 10
			}
		}
	}
	// 语言偏好
	prefer := q.wantedLangs()
	if len(prefer) == 0 {
		prefer = []string{"zh-Hans", "zh-Hant", "zh", "ja", "en"}
	}
	best := -1
	for _, l := range strings.Split(lang, "+") {
		for i, p := range prefer {
			if l != "" && langMatches(l, p) && (best < 0 || i < best) {
				best = i
			}
		}
	}
	if best >= 0 {
		s += 30 - 5*float64(best)
	}
	if q.Part > 0 {
		for _, t := range []string{filename, title} {
			if _, p, _, _ := analyzeFile(t); p > 0 {
				if p == q.Part {
					s += 10
				} else {
					s -= 30
				}
				break
			}
		}
	}
	if downloads > 0 {
		d := float64(downloads)
		if d > 1000 {
			d = 1000
		}
		s += d / 1000 * 10
	}
	return s
}

// Registry 管理多个 Provider。
type Registry struct {
	// Timeout 为每个 Provider 单次搜索/下载的超时，默认 20s。
	Timeout time.Duration

	mu        sync.RWMutex
	providers []Provider
}

func NewRegistry() *Registry { return &Registry{Timeout: 20 * time.Second} }

// Register 注册 Provider；同名则替换。
func (r *Registry) Register(p Provider) {
	if p == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, e := range r.providers {
		if e.Name() == p.Name() {
			r.providers[i] = p
			return
		}
	}
	r.providers = append(r.providers, p)
}

// Names 返回已注册 Provider 名称（注册顺序）。
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, len(r.providers))
	for i, p := range r.providers {
		out[i] = p.Name()
	}
	return out
}

func (r *Registry) get(name string) Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, p := range r.providers {
		if p.Name() == name {
			return p
		}
	}
	return nil
}

func (r *Registry) timeout() time.Duration {
	if r.Timeout > 0 {
		return r.Timeout
	}
	return 20 * time.Second
}

// SearchAll 并行搜索所有 Provider，结果去重后按 Score、Downloads 降序排列。
func (r *Registry) SearchAll(ctx context.Context, q Query) ([]Result, []error) {
	r.mu.RLock()
	ps := append([]Provider(nil), r.providers...)
	r.mu.RUnlock()

	type outcome struct {
		res []Result
		err error
	}
	outs := make([]outcome, len(ps))
	var wg sync.WaitGroup
	for i, p := range ps {
		wg.Add(1)
		go func(i int, p Provider) {
			defer wg.Done()
			defer func() {
				if rec := recover(); rec != nil {
					outs[i].err = fmt.Errorf("%s: panic: %v", p.Name(), rec)
				}
			}()
			cctx, cancel := context.WithTimeout(ctx, r.timeout())
			defer cancel()
			res, err := p.Search(cctx, q)
			if err != nil {
				outs[i].err = fmt.Errorf("%s: %w", p.Name(), err)
				return
			}
			for j := range res {
				if res[j].Provider == "" {
					res[j].Provider = p.Name()
				}
			}
			outs[i].res = res
		}(i, p)
	}
	wg.Wait()

	var all []Result
	var errs []error
	seen := map[string]bool{}
	for _, o := range outs {
		if o.err != nil {
			errs = append(errs, o.err)
		}
		for _, x := range o.res {
			k := x.Provider + "|" + x.ID
			if x.ID == "" {
				k = x.Provider + "|url|" + x.DownloadURL
			}
			if seen[k] {
				continue
			}
			seen[k] = true
			all = append(all, x)
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.Downloads != b.Downloads {
			return a.Downloads > b.Downloads
		}
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		return a.ID < b.ID
	})
	return all, errs
}

// Fetch 通过指定 Provider 下载并校验字幕（可解码、非 HTML 错误页、具备字幕格式特征）。
func (r *Registry) Fetch(ctx context.Context, providerName string, res Result) ([]byte, string, error) {
	p := r.get(providerName)
	if p == nil {
		return nil, "", fmt.Errorf("subtitle: provider %q not registered", providerName)
	}
	cctx, cancel := context.WithTimeout(ctx, r.timeout())
	defer cancel()
	data, name, err := p.Download(cctx, res)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", providerName, err)
	}
	if err := ValidateDownloaded(data); err != nil {
		return nil, "", fmt.Errorf("%s: %w", providerName, err)
	}
	return data, name, nil
}
