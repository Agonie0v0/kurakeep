package subtitle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
)

const (
	defaultGitHubAPIBase  = "https://api.github.com"
	defaultGitHubRawBase  = "https://raw.githubusercontent.com"
	defaultGitHubCacheTTL = 30 * time.Minute
	defaultGitHubAPIMax   = 32 << 20 // 允许拉取大型字幕仓库的 git tree JSON
)

type ghEntry struct {
	path   string
	base   string
	lang   string
	format string
	key    string
}

type ghRepoIndex struct {
	owner     string
	repo      string
	branch    string
	fetchedAt time.Time
	truncated bool
	byKey     map[string][]ghEntry
	all       []ghEntry
}

// GitHubRepoProvider 从配置的 GitHub 字幕仓库建立内存倒排索引并直接从 Raw 地址下载。
type GitHubRepoProvider struct {
	httpConfig
	Repos      []string      // 如 ["owner/repo@main", "owner/repo2"]
	Token      string        // 可选 GitHub PAT
	APIBaseURL string        // 默认 https://api.github.com（测试可覆盖）
	RawBaseURL string        // 默认 https://raw.githubusercontent.com（支持镜像，测试可覆盖）
	CacheTTL   time.Duration // 默认 30m

	cacheMu sync.RWMutex
	cache   map[string]*ghRepoIndex

	cfgMu  sync.Mutex
	apiCfg *httpConfig
	rawCfg *httpConfig
}

// NewGitHubRepoProvider 创建 GitHubRepoProvider。
func NewGitHubRepoProvider(repos []string, token string) *GitHubRepoProvider {
	return &GitHubRepoProvider{
		Repos:    append([]string(nil), repos...),
		Token:    strings.TrimSpace(token),
		CacheTTL: defaultGitHubCacheTTL,
	}
}

func (p *GitHubRepoProvider) Name() string { return "github" }

// ClearCache 清空所有已缓存的仓库目录树索引。
func (p *GitHubRepoProvider) ClearCache() {
	p.cacheMu.Lock()
	defer p.cacheMu.Unlock()
	p.cache = nil
}

func (p *GitHubRepoProvider) apiBase() string {
	if s := strings.TrimSpace(p.APIBaseURL); s != "" {
		return strings.TrimRight(s, "/")
	}
	return defaultGitHubAPIBase
}

func (p *GitHubRepoProvider) rawBase() string {
	if s := strings.TrimSpace(p.RawBaseURL); s != "" {
		return strings.TrimRight(s, "/")
	}
	return defaultGitHubRawBase
}

func (p *GitHubRepoProvider) cacheTTL() time.Duration {
	if p.CacheTTL > 0 {
		return p.CacheTTL
	}
	return defaultGitHubCacheTTL
}

func (p *GitHubRepoProvider) apiHTTP() *httpConfig {
	base := p.apiBase()
	proxy := strings.TrimSpace(p.ProxyURL)
	maxBytes := p.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultGitHubAPIMax
	}
	p.cfgMu.Lock()
	defer p.cfgMu.Unlock()
	if p.apiCfg == nil || p.apiCfg.BaseURL != base || p.apiCfg.ProxyURL != proxy ||
		p.apiCfg.Client != p.Client || p.apiCfg.Timeout != p.Timeout || p.apiCfg.MaxBytes != maxBytes {
		p.apiCfg = &httpConfig{
			Client:   p.Client,
			BaseURL:  base,
			ProxyURL: proxy,
			MaxBytes: maxBytes,
			Timeout:  p.Timeout,
		}
	}
	return p.apiCfg
}

func (p *GitHubRepoProvider) rawHTTP() *httpConfig {
	base := p.rawBase()
	proxy := strings.TrimSpace(p.ProxyURL)
	p.cfgMu.Lock()
	defer p.cfgMu.Unlock()
	if p.rawCfg == nil || p.rawCfg.BaseURL != base || p.rawCfg.ProxyURL != proxy ||
		p.rawCfg.Client != p.Client || p.rawCfg.Timeout != p.Timeout || p.rawCfg.MaxBytes != p.MaxBytes {
		p.rawCfg = &httpConfig{
			Client:   p.Client,
			BaseURL:  base,
			ProxyURL: proxy,
			MaxBytes: p.MaxBytes,
			Timeout:  p.Timeout,
		}
	}
	return p.rawCfg
}

func (p *GitHubRepoProvider) apiHeaders() map[string]string {
	h := map[string]string{
		"Accept": "application/vnd.github+json",
	}
	if tok := strings.TrimSpace(p.Token); tok != "" {
		h["Authorization"] = "Bearer " + tok
	}
	return h
}

func parseGitHubRepoSpec(spec string) (owner, repo, branch string, ok bool) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return "", "", "", false
	}
	for _, prefix := range []string{"https://github.com/", "http://github.com/", "github.com/"} {
		if len(s) > len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
			s = s[len(prefix):]
			break
		}
	}
	s = strings.Trim(s, "/")
	if idx := strings.LastIndex(s, "@"); idx > 0 {
		branch = strings.TrimSpace(s[idx+1:])
		s = strings.TrimSpace(s[:idx])
	}
	s = strings.TrimSuffix(s, ".git")
	parts := strings.Split(s, "/")
	if len(parts) != 2 {
		return "", "", "", false
	}
	owner = strings.TrimSpace(parts[0])
	repo = strings.TrimSpace(parts[1])
	if owner == "" || repo == "" || strings.ContainsAny(owner+repo, " \t\r\n?#") {
		return "", "", "", false
	}
	return owner, repo, branch, true
}

func isChineseNamedRepo(owner, repo string) bool {
	s := strings.ToLower(owner + "/" + repo)
	if detectLangInText(s) != "" {
		return true
	}
	for _, kw := range []string{"chinese", "zhongwen", "zimu", "sub_cn", "sub-cn", "jav_sub", "jav-sub", "subtitle_cn"} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

func escapeGitHubPath(rawPath string) string {
	norm := strings.TrimPrefix(strings.ReplaceAll(rawPath, `\`, "/"), "/")
	segs := strings.Split(norm, "/")
	for i, seg := range segs {
		segs[i] = url.PathEscape(seg)
	}
	return strings.Join(segs, "/")
}

func buildGitHubRawURL(rawBase, owner, repo, branch, entryPath string) string {
	return fmt.Sprintf("%s/%s/%s/%s/%s",
		strings.TrimRight(rawBase, "/"),
		url.PathEscape(owner),
		url.PathEscape(repo),
		escapeGitHubPath(branch),
		escapeGitHubPath(entryPath),
	)
}

func inferGitHubEntryLang(normPath, base, owner, repo string) string {
	if lang := ParseSubtitleFile(base).Lang; lang != "" {
		return lang
	}
	if lang := inferLangFromPath(normPath); lang != "" {
		return lang
	}
	if lang := detectLangInText(base); lang != "" {
		return lang
	}
	if isChineseNamedRepo(owner, repo) {
		return "zh"
	}
	return ""
}

func entryWorkKey(normPath, base string) string {
	k, _, _, coded := analyzeFile(base)
	if coded {
		return k
	}
	if k2, _, _, c2 := analyzeFile(strings.ReplaceAll(normPath, "/", " ")); c2 {
		return k2
	}
	return k
}

func (p *GitHubRepoProvider) resolveDefaultBranch(ctx context.Context, owner, repo string) string {
	metaURL := fmt.Sprintf("%s/repos/%s/%s", p.apiBase(), url.PathEscape(owner), url.PathEscape(repo))
	data, _, err := p.apiHTTP().do(ctx, "GET", metaURL, nil, p.apiHeaders())
	if err != nil {
		return ""
	}
	var meta struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return ""
	}
	return strings.TrimSpace(meta.DefaultBranch)
}

func (p *GitHubRepoProvider) fetchTree(ctx context.Context, owner, repo, branch string) (*ghRepoIndex, error) {
	treeURL := fmt.Sprintf("%s/repos/%s/%s/git/trees/%s?recursive=1",
		p.apiBase(), url.PathEscape(owner), url.PathEscape(repo), url.PathEscape(branch))
	data, _, err := p.apiHTTP().do(ctx, "GET", treeURL, nil, p.apiHeaders())
	if err != nil {
		return nil, err
	}
	var resp struct {
		Truncated bool `json:"truncated"`
		Tree      []struct {
			Path string `json:"path"`
			Type string `json:"type"`
			Size int64  `json:"size"`
		} `json:"tree"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("github: bad tree JSON for %s/%s: %w", owner, repo, err)
	}
	idx := &ghRepoIndex{
		owner:     owner,
		repo:      repo,
		branch:    branch,
		fetchedAt: time.Now(),
		truncated: resp.Truncated,
		byKey:     map[string][]ghEntry{},
	}
	for _, item := range resp.Tree {
		if item.Type != "blob" {
			continue
		}
		norm := strings.TrimPrefix(strings.ReplaceAll(item.Path, `\`, "/"), "/")
		if isIgnoredZipPath(norm) {
			continue
		}
		base := baseName(norm)
		ext := extOf(base)
		if !archiveSubExts[ext] && ext != ".zip" {
			continue
		}
		key := entryWorkKey(norm, base)
		ent := ghEntry{
			path:   norm,
			base:   base,
			lang:   inferGitHubEntryLang(norm, base, owner, repo),
			format: strings.TrimPrefix(ext, "."),
			key:    key,
		}
		if key != "" {
			idx.byKey[key] = append(idx.byKey[key], ent)
		}
		idx.all = append(idx.all, ent)
	}
	return idx, nil
}

func (p *GitHubRepoProvider) getOrFetchIndex(ctx context.Context, owner, repo, branch string) (*ghRepoIndex, error) {
	cacheKey := strings.ToLower(owner + "/" + repo + "@" + branch)
	ttl := p.cacheTTL()

	p.cacheMu.RLock()
	if p.cache != nil {
		if cached, ok := p.cache[cacheKey]; ok && time.Since(cached.fetchedAt) < ttl {
			p.cacheMu.RUnlock()
			return cached, nil
		}
	}
	p.cacheMu.RUnlock()

	var branches []string
	if branch != "" {
		branches = []string{branch}
	} else {
		if def := p.resolveDefaultBranch(ctx, owner, repo); def != "" {
			branches = append(branches, def)
		}
		for _, fb := range []string{"main", "master"} {
			dup := false
			for _, b := range branches {
				if b == fb {
					dup = true
					break
				}
			}
			if !dup {
				branches = append(branches, fb)
			}
		}
	}

	var (
		idx     *ghRepoIndex
		lastErr error
	)
	for _, b := range branches {
		fetched, err := p.fetchTree(ctx, owner, repo, b)
		if err == nil {
			idx = fetched
			break
		}
		lastErr = err
	}
	if idx == nil {
		return nil, lastErr
	}

	p.cacheMu.Lock()
	if p.cache == nil {
		p.cache = map[string]*ghRepoIndex{}
	}
	p.cache[cacheKey] = idx
	p.cacheMu.Unlock()
	return idx, nil
}

func (p *GitHubRepoProvider) codeSearchFallback(ctx context.Context, owner, repo, branch string, q Query) ([]Result, error) {
	if strings.TrimSpace(p.Token) == "" {
		return nil, nil
	}
	term := q.text()
	if vs := q.NumberVariants(); len(vs) > 0 {
		term = vs[0]
	}
	v := url.Values{}
	v.Set("q", term+" repo:"+owner+"/"+repo)
	v.Set("per_page", "20")

	searchURL := p.apiBase() + "/search/code?" + v.Encode()
	data, _, err := p.apiHTTP().do(ctx, "GET", searchURL, nil, p.apiHeaders())
	if err != nil {
		return nil, err
	}
	var resp struct {
		Items []struct {
			Name       string `json:"name"`
			Path       string `json:"path"`
			Repository struct {
				DefaultBranch string `json:"default_branch"`
			} `json:"repository"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("github: bad code search JSON: %w", err)
	}
	var out []Result
	for _, it := range resp.Items {
		norm := strings.TrimPrefix(strings.ReplaceAll(it.Path, `\`, "/"), "/")
		base := baseName(norm)
		ext := extOf(base)
		if !archiveSubExts[ext] && ext != ".zip" {
			continue
		}
		b := branch
		if b == "" {
			b = it.Repository.DefaultBranch
		}
		if b == "" {
			b = "main"
		}
		lang := inferGitHubEntryLang(norm, base, owner, repo)
		title := fmt.Sprintf("%s/%s: %s", owner, repo, norm)
		if !q.relevant(base, norm) || !q.langWanted(lang) {
			continue
		}
		rawURL := buildGitHubRawURL(p.rawBase(), owner, repo, b, norm)
		out = append(out, Result{
			Provider:    p.Name(),
			ID:          fmt.Sprintf("%s/%s@%s:%s", owner, repo, b, norm),
			Title:       title,
			Lang:        lang,
			Filename:    base,
			DownloadURL: rawURL,
			Score:       scoreResult(q, title, base, lang, 0),
			Format:      strings.TrimPrefix(ext, "."),
		})
	}
	return out, nil
}

func queryLookupKeys(q Query) ([]string, bool) {
	var keys []string
	seen := map[string]bool{}
	add := func(k string) {
		if k != "" && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	codedAny := false
	if s := strings.TrimSpace(q.Number); s != "" {
		if k, _, _, coded := analyzeFile(s); k != "" {
			add(k)
			if coded {
				codedAny = true
			}
		}
	}
	for _, v := range q.NumberVariants() {
		if k, _, _, coded := analyzeFile(v); k != "" {
			add(k)
			if coded {
				codedAny = true
			}
		}
	}
	return keys, codedAny
}

func (p *GitHubRepoProvider) Search(ctx context.Context, q Query) ([]Result, error) {
	text := q.text()
	if text == "" {
		return nil, errors.New("github: empty query")
	}
	if len(p.Repos) == 0 {
		return nil, errors.New("github: no repositories configured")
	}

	keys, coded := queryLookupKeys(q)
	lowNeedle := strings.ToLower(text)

	var (
		out      []Result
		seenID   = map[string]bool{}
		firstErr error
		anyOK    bool
	)
	for _, spec := range p.Repos {
		owner, repo, branch, ok := parseGitHubRepoSpec(spec)
		if !ok {
			if firstErr == nil {
				firstErr = fmt.Errorf("invalid repository spec %q", spec)
			}
			continue
		}
		idx, err := p.getOrFetchIndex(ctx, owner, repo, branch)
		if err != nil {
			// tree 接口不可用且有 Token 时降级到 Code Search
			if strings.TrimSpace(p.Token) != "" {
				if fb, ferr := p.codeSearchFallback(ctx, owner, repo, branch, q); ferr == nil {
					anyOK = true
					for _, r := range fb {
						if !seenID[r.ID] {
							seenID[r.ID] = true
							out = append(out, r)
						}
					}
					continue
				}
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		anyOK = true

		matchedBefore := len(out)
		var hits []ghEntry
		seenPath := map[string]bool{}
		if coded {
			for _, k := range keys {
				for _, e := range idx.byKey[k] {
					if !seenPath[e.path] {
						seenPath[e.path] = true
						hits = append(hits, e)
					}
				}
			}
		} else {
			for _, e := range idx.all {
				if strings.Contains(strings.ToLower(e.path), lowNeedle) {
					hits = append(hits, e)
					if len(hits) >= 20 {
						break
					}
				}
			}
		}

		for _, e := range hits {
			if !q.langWanted(e.lang) {
				continue
			}
			id := fmt.Sprintf("%s/%s@%s:%s", idx.owner, idx.repo, idx.branch, e.path)
			if seenID[id] {
				continue
			}
			seenID[id] = true
			title := fmt.Sprintf("%s/%s: %s", idx.owner, idx.repo, e.path)
			rawURL := buildGitHubRawURL(p.rawBase(), idx.owner, idx.repo, idx.branch, e.path)
			out = append(out, Result{
				Provider:    p.Name(),
				ID:          id,
				Title:       title,
				Lang:        e.lang,
				Filename:    e.base,
				DownloadURL: rawURL,
				Score:       scoreResult(q, title, e.base, e.lang, 0),
				Format:      e.format,
			})
		}

		// 若 tree 截断且未命中，并且配置了 Token，则用 Code Search 补全
		if idx.truncated && len(out) == matchedBefore && strings.TrimSpace(p.Token) != "" {
			if fb, ferr := p.codeSearchFallback(ctx, idx.owner, idx.repo, idx.branch, q); ferr == nil {
				for _, r := range fb {
					if !seenID[r.ID] {
						seenID[r.ID] = true
						out = append(out, r)
					}
				}
			}
		}
	}

	if !anyOK && firstErr != nil {
		return nil, fmt.Errorf("github: %w", firstErr)
	}
	return out, nil
}

func (p *GitHubRepoProvider) Download(ctx context.Context, r Result) ([]byte, string, error) {
	if strings.TrimSpace(r.DownloadURL) == "" {
		return nil, "", errors.New("github: result has no download URL")
	}
	rcfg := p.rawHTTP()
	link, err := rcfg.resolve(p.rawBase()+"/", r.DownloadURL)
	if err != nil {
		return nil, "", err
	}
	hdrs := map[string]string{"Accept": "*/*"}
	if tok := strings.TrimSpace(p.Token); tok != "" {
		if u, uerr := url.Parse(link); uerr == nil && hostPortOf(u) == baseHostPort(p.rawBase()) {
			hdrs["Authorization"] = "Bearer " + tok
		}
	}
	data, hdr, err := rcfg.do(ctx, "GET", link, nil, hdrs)
	if err != nil {
		return nil, "", err
	}
	fallback := r.Filename
	if fallback == "" {
		fallback = path.Base(pathOnly(link))
	}
	return data, filenameFrom(hdr, fallback, link), nil
}
