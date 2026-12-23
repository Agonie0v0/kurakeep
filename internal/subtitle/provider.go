package subtitle

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"regexp"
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
	Number    string
	Title     string
	Langs     []string
	Part      int
	Year      int
	Providers []string // 可选：限定仅搜索指定 provider 名称列表（大小写不敏感；空则全搜）
}

// Result 是一条搜索结果。
type Result struct {
	Provider     string
	ID           string
	Title        string
	Lang         string
	Filename     string
	DownloadURL  string
	Score        float64
	Downloads    int
	Format       string `json:",omitempty"` // srt / ass / vtt / zip
	IsTranslated bool   `json:",omitempty"` // 站点按需翻译项（如 SubtitleCat Translate）
	SourceLang   string `json:",omitempty"` // 源语言（如 ja）
}

var reStdWithPrefix = regexp.MustCompile(`(?:^|[^A-Z0-9])(\d{0,4})([A-Z]{2,8})[-_]?(\d{2,5})(?:[^0-9]|$)`)

// NumberVariants 根据输入的日区番号自动生成去重后的搜索变体列表。
// 例：
//   - SSIS-001 / ssis-001-C / SSIS-001-UC -> ["SSIS-001", "SSIS001"]
//   - FC2-PPV-1234567 / FC2-1234567 -> ["FC2-PPV-1234567", "FC2-1234567", "1234567"]
//   - 012345-678 / 012345_678 -> ["012345-678", "012345_678"]
//   - 常规无番号文本 -> [trimmed]
func NumberVariants(number string) []string {
	trimmed := strings.TrimSpace(number)
	if trimmed == "" {
		return nil
	}
	stem, _, _, _, _ := stripTags(stripKnownExt(baseName(trimmed)))
	s := stem
	for i := 0; i < 4; i++ {
		n := reSite.ReplaceAllString(s, " ")
		n = reNoise.ReplaceAllString(n, " ")
		if n == s {
			break
		}
		s = n
	}
	s = strings.ToUpper(s)
	if m := rePart.FindStringSubmatchIndex(s); m != nil {
		s = s[:m[2]] + " " + s[m[5]:]
	}

	var out []string
	seen := map[string]bool{}
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		k := strings.ToUpper(v)
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, v)
	}

	if m := reFC2.FindStringSubmatch(s); m != nil {
		num := strings.TrimLeft(m[1], "0")
		if num == "" {
			num = m[1]
		}
		add("FC2-PPV-" + num)
		add("FC2-" + num)
		add(num)
		return out
	}
	if m := reStdWithPrefix.FindStringSubmatch(s); m != nil {
		prefix, letters, digits := m[1], m[2], m[3]
		n := strings.TrimLeft(digits, "0")
		for len(n) < 3 {
			n = "0" + n
		}
		add(letters + "-" + n)
		add(letters + n)
		if prefix != "" {
			add(prefix + letters + "-" + n)
		}
		return out
	}
	if m := reDate.FindStringSubmatch(s); m != nil {
		add(m[1] + "-" + m[2])
		add(m[1] + "_" + m[2])
		return out
	}
	return []string{trimmed}
}

// NumberVariants 返回当前查询对应的搜索变体列表。
func (q Query) NumberVariants() []string {
	if s := strings.TrimSpace(q.Number); s != "" {
		return NumberVariants(s)
	}
	if s := strings.TrimSpace(q.Title); s != "" {
		return NumberVariants(s)
	}
	return nil
}

// fallbackVariant 返回与 primary 不同的下一个搜索变体；无则返回 ""。
func (q Query) fallbackVariant(primary string) string {
	for _, v := range q.NumberVariants() {
		if !strings.EqualFold(v, strings.TrimSpace(primary)) {
			return v
		}
	}
	return ""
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
	for _, p := range r.providers {
		if strings.EqualFold(p.Name(), name) {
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

// SearchAll 并行搜索所有 Provider（当 q.Providers 非空时仅搜索指定名称的 Provider，大小写不敏感），
// 结果去重后按 Score、Downloads 降序排列。
func (r *Registry) SearchAll(ctx context.Context, q Query) ([]Result, []error) {
	var allow map[string]bool
	for _, name := range q.Providers {
		n := strings.ToLower(strings.TrimSpace(name))
		if n != "" {
			if allow == nil {
				allow = map[string]bool{}
			}
			allow[n] = true
		}
	}

	r.mu.RLock()
	var ps []Provider
	for _, p := range r.providers {
		if len(allow) == 0 || allow[strings.ToLower(p.Name())] {
			ps = append(ps, p)
		}
	}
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

func defaultExtractHint(res Result) ExtractHint {
	hint := ExtractHint{}
	if _, p, _, coded := analyzeFile(res.Filename); coded {
		hint.Number = res.Filename
		hint.Part = p
	} else if _, p, _, coded := analyzeFile(res.Title); coded {
		hint.Number = res.Title
		hint.Part = p
	} else if res.Title != "" {
		hint.Number = res.Title
	} else {
		hint.Number = res.Filename
	}
	if res.Lang != "" {
		hint.Langs = []string{res.Lang}
	}
	return hint
}

// Fetch 通过指定 Provider 下载并校验字幕（若返回 ZIP 压缩包则自动提取最佳字幕），
// 校验内容可解码、非 HTML 错误页且具备字幕格式特征。
func (r *Registry) Fetch(ctx context.Context, providerName string, res Result) ([]byte, string, error) {
	return r.FetchWithHint(ctx, providerName, res, defaultExtractHint(res))
}

// FetchWithHint 通过指定 Provider 下载字幕，当下载内容为 ZIP 压缩包时使用 hint 辅助挑选最佳字幕。
func (r *Registry) FetchWithHint(ctx context.Context, providerName string, res Result, hint ExtractHint) ([]byte, string, error) {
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
	if isGzipData(data) {
		unz, gerr := gunzipBounded(data, MaxSubtitleBytes)
		if gerr != nil {
			return nil, "", fmt.Errorf("%s: %w", providerName, gerr)
		}
		data = unz
		name = strings.TrimSuffix(name, ".gz")
	}
	if IsZipData(data) {
		def := defaultExtractHint(res)
		if strings.TrimSpace(hint.Number) == "" {
			hint.Number = def.Number
		}
		if hint.Part <= 0 {
			hint.Part = def.Part
		}
		if len(hint.Langs) == 0 {
			hint.Langs = def.Langs
		}
		extracted, extractedName, zerr := ExtractBestFromZip(data, hint)
		if zerr != nil {
			return nil, "", fmt.Errorf("%s: %w", providerName, zerr)
		}
		data, name = extracted, extractedName
	}
	if err := ValidateDownloaded(data); err != nil {
		return nil, "", fmt.Errorf("%s: %w", providerName, err)
	}
	return data, name, nil
}

func isGzipData(data []byte) bool {
	return len(data) >= 2 && data[0] == 0x1F && data[1] == 0x8B
}

func gunzipBounded(data []byte, maxBytes int) ([]byte, error) {
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, ErrUnknownEncoding
	}
	defer gr.Close()
	out, err := io.ReadAll(io.LimitReader(gr, int64(maxBytes)+1))
	if err != nil {
		return nil, ErrUnknownEncoding
	}
	if len(out) > maxBytes {
		return nil, ErrTooLarge
	}
	return out, nil
}

// FetchPreview 下载字幕并解码生成在线预览，返回 (*PreviewResult, filename, rawSize, error)。
func (r *Registry) FetchPreview(ctx context.Context, providerName string, res Result, maxLines int) (*PreviewResult, string, int, error) {
	data, name, err := r.Fetch(ctx, providerName, res)
	if err != nil {
		return nil, "", 0, err
	}
	prev, err := Preview(data, maxLines)
	if err != nil {
		return nil, name, len(data), fmt.Errorf("%s: %w", providerName, err)
	}
	return prev, name, len(data), nil
}
