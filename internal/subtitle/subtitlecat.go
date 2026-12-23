package subtitle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

const defaultSubtitleCatBase = "https://www.subtitlecat.com"

type catTranslateMeta struct {
	targetLangRaw string
	sourcePath    string
	endpoint      string
	referer       string
}

// SubtitleCatProvider 通过正则抓取 subtitlecat.com 搜索页与详情页，
// 支持直接下载（.srt/.ass/.ssa/.vtt）以及详情页按需翻译触发项。
type SubtitleCatProvider struct {
	httpConfig
	MaxDetail int // 最多抓取的详情页数量，默认 5

	metaMu         sync.RWMutex
	translateHints map[string]catTranslateMeta
}

// NewSubtitleCatProvider 创建 Provider；baseURL 为空时使用官方站点。
func NewSubtitleCatProvider(baseURL string) *SubtitleCatProvider {
	p := &SubtitleCatProvider{}
	p.BaseURL = baseURL
	return p
}

func (p *SubtitleCatProvider) Name() string { return "subtitlecat" }

func (p *SubtitleCatProvider) base() string {
	if p.BaseURL == "" {
		return defaultSubtitleCatBase
	}
	return strings.TrimRight(p.BaseURL, "/")
}

func (p *SubtitleCatProvider) setTranslateMeta(key string, meta catTranslateMeta) {
	p.metaMu.Lock()
	defer p.metaMu.Unlock()
	if p.translateHints == nil {
		p.translateHints = map[string]catTranslateMeta{}
	}
	p.translateHints[key] = meta
}

func (p *SubtitleCatProvider) getTranslateMeta(key string) (catTranslateMeta, bool) {
	p.metaMu.RLock()
	defer p.metaMu.RUnlock()
	if p.translateHints == nil {
		return catTranslateMeta{}, false
	}
	m, ok := p.translateHints[key]
	return m, ok
}

var (
	reAnchor            = regexp.MustCompile(`(?is)<a\s([^>]*)>(.*?)</a>`)
	reAttrHref          = regexp.MustCompile(`(?is)\bhref\s*=\s*["']([^"']+)["']`)
	reAttrID            = regexp.MustCompile(`(?is)\bid\s*=\s*["']download_([^"']+)["']`)
	reTag               = regexp.MustCompile(`(?s)<[^>]*>`)
	reDetailURL         = regexp.MustCompile(`(?i)subs/\d+/[^"'?#]*\.html?$`)
	reSubFileURL        = regexp.MustCompile(`(?i)\.(?:srt|ass|ssa|vtt)$`)
	reDownloads         = regexp.MustCompile(`(?i)(\d[\d,]*)\s*downloads?`)
	reLangInFN          = regexp.MustCompile(`(?i)[-_.]([a-z]{2,3}(?:-[a-z]{2,4})?)\.(?:srt|ass|ssa|vtt)$`)
	rePageTitle         = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	reTranslateCall     = regexp.MustCompile(`(?is)translate_from_server\s*\(([^)]*)\)`)
	reQuotedArg         = regexp.MustCompile(`'([^']*)'|"([^"]*)"`)
	reTranslateEndpoint = regexp.MustCompile(`(?i)["']([^"']*translate_from_server[^"']*\.php(?:\?[^"']*)?)["']`)
	reTranslateAnyPHP   = regexp.MustCompile(`(?i)["']([^"']*translate[^"']*\.php(?:\?[^"']*)?)["']`)
	reOrigLangHint      = regexp.MustCompile(`(?i)(?:translated\s+from|original\s+language\s*:?)\s+([a-z][a-z\s-]{1,20})`)
)

type catLink struct {
	href, text, id string
	downloads      int
}

func cleanText(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(reTag.ReplaceAllString(s, " "))), " ")
}

func pathOnly(href string) string {
	if i := strings.IndexAny(href, "?#"); i >= 0 {
		return href[:i]
	}
	return href
}

func parseAnchors(page string) []catLink {
	var out []catLink
	for _, m := range reAnchor.FindAllStringSubmatchIndex(page, -1) {
		attrs := page[m[2]:m[3]]
		hm := reAttrHref.FindStringSubmatch(attrs)
		if hm == nil {
			continue
		}
		l := catLink{href: html.UnescapeString(strings.TrimSpace(hm[1])), text: cleanText(page[m[4]:m[5]])}
		if im := reAttrID.FindStringSubmatch(attrs); im != nil {
			l.id = im[1]
		}
		tail := page[m[1]:]
		if len(tail) > 400 {
			tail = tail[:400]
		}
		if dm := reDownloads.FindStringSubmatch(tail); dm != nil {
			l.downloads, _ = strconv.Atoi(strings.ReplaceAll(dm[1], ",", ""))
		}
		out = append(out, l)
	}
	return out
}

func catLang(l catLink) string {
	if l.id != "" {
		if c, _ := NormalizeLang(l.id); c != "" {
			return c
		}
	}
	if m := reLangInFN.FindStringSubmatch(pathOnly(l.href)); m != nil {
		if c, _ := NormalizeLang(m[1]); c != "" {
			return c
		}
	}
	return ""
}

type catTranslateCall struct {
	targetLangRaw string
	targetLang    string
	sourcePath    string
	sourceLang    string
	targetPath    string
}

func detectPageSourceLang(page, sourcePath string) string {
	if m := reLangInFN.FindStringSubmatch(pathOnly(sourcePath)); m != nil {
		if c, _ := NormalizeLang(m[1]); c != "" {
			return c
		}
	}
	if m := reOrigLangHint.FindStringSubmatch(cleanText(page)); m != nil {
		first := strings.Fields(m[1])
		if len(first) > 0 {
			if c, _ := NormalizeLang(first[0]); c != "" {
				return c
			}
		}
	}
	return ""
}

func deriveTranslatedPath(sourcePath, targetLangRaw string) string {
	p := pathOnly(sourcePath)
	ext := path.Ext(p)
	if ext == "" {
		ext = ".srt"
	}
	stem := strings.TrimSuffix(p, ext)
	low := strings.ToLower(stem)
	switch {
	case strings.HasSuffix(low, "-orig"):
		stem = stem[:len(stem)-len("-orig")]
	case strings.HasSuffix(low, "_orig"):
		stem = stem[:len(stem)-len("_orig")]
	default:
		if m := reLangInFN.FindStringSubmatchIndex(p); m != nil {
			// m[2]-1 是分隔符位置
			if m[2] > 0 {
				stem = p[:m[2]-1]
			}
		}
	}
	return stem + "-" + targetLangRaw + ext
}

func urlPathOnly(href string) string {
	s := strings.TrimSpace(href)
	if u, err := url.Parse(s); err == nil && u.Path != "" {
		return u.Path
	}
	return pathOnly(s)
}

func parseTranslateCalls(page string) ([]catTranslateCall, string) {
	endpoint := "/translate_from_server.php"
	if em := reTranslateEndpoint.FindStringSubmatch(page); em != nil {
		endpoint = strings.TrimSpace(em[1])
	} else if em := reTranslateAnyPHP.FindStringSubmatch(page); em != nil {
		endpoint = strings.TrimSpace(em[1])
	}
	unescaped := html.UnescapeString(page)
	matches := reTranslateCall.FindAllStringSubmatch(unescaped, -1)
	if len(matches) == 0 {
		return nil, endpoint
	}
	var out []catTranslateCall
	seen := map[string]bool{}
	for _, m := range matches {
		argStr := m[1]
		var args []string
		for _, qa := range reQuotedArg.FindAllStringSubmatch(argStr, -1) {
			val := qa[1]
			if val == "" {
				val = qa[2]
			}
			val = strings.TrimSpace(val)
			if val != "" {
				args = append(args, val)
			}
		}
		var targetRaw, targetCode, srcPath string
		for _, a := range args {
			if srcPath == "" && reSubFileURL.MatchString(pathOnly(a)) {
				srcPath = a
				continue
			}
			if targetCode == "" && !strings.Contains(a, "/") && !strings.HasPrefix(strings.ToLower(a), "download_") {
				if c, _ := NormalizeLang(a); c != "" {
					targetRaw = a
					targetCode = c
				}
			}
		}
		if targetCode == "" || srcPath == "" {
			continue
		}
		key := targetCode + "|" + srcPath
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, catTranslateCall{
			targetLangRaw: targetRaw,
			targetLang:    targetCode,
			sourcePath:    srcPath,
			sourceLang:    detectPageSourceLang(page, srcPath),
			targetPath:    deriveTranslatedPath(srcPath, targetRaw),
		})
	}
	return out, endpoint
}

func (p *SubtitleCatProvider) searchOnce(ctx context.Context, q Query, searchText string) ([]Result, error) {
	pageURL := p.base() + "/index.php?search=" + url.QueryEscape(searchText)
	data, _, err := p.do(ctx, "GET", pageURL, nil, browserHeaders(p.base()+"/"))
	if err != nil {
		return nil, err
	}
	var out []Result
	seen := map[string]bool{}
	addSrt := func(links []catLink, from, pageTitle string) map[string]bool {
		directLangs := map[string]bool{}
		for _, l := range links {
			if !reSubFileURL.MatchString(pathOnly(l.href)) {
				continue
			}
			full, rerr := p.resolve(from, l.href)
			if rerr != nil || seen[full] {
				continue
			}
			fn, _ := url.PathUnescape(path.Base(pathOnly(full)))
			title := pageTitle
			if title == "" {
				title = strings.TrimSuffix(fn, path.Ext(fn))
			}
			lang := catLang(l)
			if lang != "" {
				directLangs[lang] = true
			}
			if !q.relevant(fn, title) || !q.langWanted(lang) {
				continue
			}
			seen[full] = true
			out = append(out, Result{
				Provider:    p.Name(),
				ID:          full,
				Title:       title,
				Lang:        lang,
				Filename:    fn,
				DownloadURL: full,
				Downloads:   l.downloads,
				Score:       scoreResult(q, title, fn, lang, l.downloads),
				Format:      formatFromName(fn),
			})
		}
		return directLangs
	}

	links := parseAnchors(string(data))
	addSrt(links, pageURL, "")

	max := p.MaxDetail
	if max <= 0 {
		max = 5
	}
	var firstErr error
	fetched := 0
	for _, l := range links {
		if fetched >= max {
			break
		}
		if !reDetailURL.MatchString(pathOnly(l.href)) {
			continue
		}
		detailURL, rerr := p.resolve(pageURL, l.href)
		if rerr != nil || seen["detail|"+detailURL] {
			continue
		}
		seen["detail|"+detailURL] = true
		if !q.relevant(l.text, path.Base(pathOnly(l.href))) {
			continue
		}
		fetched++
		body, _, derr := p.do(ctx, "GET", detailURL, nil, browserHeaders(pageURL))
		if derr != nil {
			if firstErr == nil {
				firstErr = derr
			}
			continue
		}
		pageStr := string(body)
		title := l.text
		if title == "" {
			if tm := rePageTitle.FindStringSubmatch(pageStr); tm != nil {
				title = cleanText(tm[1])
			}
		}
		before := len(out)
		directLangs := addSrt(parseAnchors(pageStr), detailURL, title)
		for i := before; i < len(out); i++ { // 详情页链接上的下载数更可靠
			if out[i].Downloads == 0 {
				out[i].Downloads = l.downloads
				out[i].Score = scoreResult(q, out[i].Title, out[i].Filename, out[i].Lang, l.downloads)
			}
		}

		// 识别详情页的按需翻译触发按钮
		calls, endpoint := parseTranslateCalls(pageStr)
		for _, c := range calls {
			if directLangs[c.targetLang] || !q.langWanted(c.targetLang) {
				continue
			}
			targetURL, rerr := p.resolve(detailURL, c.targetPath)
			if rerr != nil || seen[targetURL] {
				continue
			}
			fn, _ := url.PathUnescape(path.Base(pathOnly(targetURL)))
			itemTitle := title
			if itemTitle == "" {
				itemTitle = strings.TrimSuffix(fn, path.Ext(fn))
			}
			if !q.relevant(fn, itemTitle) {
				continue
			}
			seen[targetURL] = true
			p.setTranslateMeta(targetURL, catTranslateMeta{
				targetLangRaw: c.targetLangRaw,
				sourcePath:    c.sourcePath,
				endpoint:      endpoint,
				referer:       detailURL,
			})
			score := scoreResult(q, itemTitle, fn, c.targetLang, l.downloads) - 5
			out = append(out, Result{
				Provider:     p.Name(),
				ID:           "translate|" + targetURL,
				Title:        itemTitle,
				Lang:         c.targetLang,
				Filename:     fn,
				DownloadURL:  targetURL,
				Downloads:    l.downloads,
				Score:        score,
				Format:       formatFromName(fn),
				IsTranslated: true,
				SourceLang:   c.sourceLang,
			})
		}
	}
	if len(out) == 0 && firstErr != nil {
		return nil, fmt.Errorf("subtitlecat: %w", firstErr)
	}
	return out, nil
}

func (p *SubtitleCatProvider) Search(ctx context.Context, q Query) ([]Result, error) {
	text := q.text()
	if text == "" {
		return nil, errors.New("subtitlecat: empty query")
	}
	out, err := p.searchOnce(ctx, q, text)
	if err != nil || len(out) > 0 {
		return out, err
	}
	if alt := q.fallbackVariant(text); alt != "" {
		return p.searchOnce(ctx, q, alt)
	}
	return out, nil
}

func catTargetLangParam(lang string) string {
	switch lang {
	case "zh-Hans":
		return "zh-CN"
	case "zh-Hant":
		return "zh-TW"
	case "zh":
		return "zh-CN"
	default:
		return lang
	}
}

func extractTranslateRedirectURL(data []byte) string {
	trim := strings.TrimSpace(string(data))
	if trim == "" {
		return ""
	}
	if strings.HasPrefix(trim, "{") {
		var m map[string]any
		if err := json.Unmarshal([]byte(trim), &m); err == nil {
			for _, k := range []string{"url", "download_url", "file", "path", "subtitle"} {
				if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
					return strings.TrimSpace(v)
				}
			}
		}
	}
	if !strings.Contains(trim, "\n") && reSubFileURL.MatchString(pathOnly(trim)) {
		return trim
	}
	if anchors := parseAnchors(trim); len(anchors) > 0 {
		for _, a := range anchors {
			if reSubFileURL.MatchString(pathOnly(a.href)) {
				return a.href
			}
		}
	}
	return ""
}

func (p *SubtitleCatProvider) Download(ctx context.Context, r Result) ([]byte, string, error) {
	link, err := p.resolve(p.base()+"/", r.DownloadURL)
	if err != nil {
		return nil, "", err
	}
	meta, hasMeta := p.getTranslateMeta(link)
	referer := p.base() + "/"
	if hasMeta && meta.referer != "" {
		referer = meta.referer
	}
	hdrs := browserHeaders(referer)
	hdrs["Accept"] = "*/*"

	data, hdr, err := p.do(ctx, "GET", link, nil, hdrs)
	if err == nil {
		if !r.IsTranslated && !hasMeta {
			return data, filenameFrom(hdr, r.Filename, link), nil
		}
		if ValidateDownloaded(data) == nil {
			return data, filenameFrom(hdr, r.Filename, link), nil
		}
		err = ErrInvalidFormat
	}

	if !r.IsTranslated && !hasMeta {
		return nil, "", err
	}

	// 按需翻译项直接 GET 失败或未生成时，尝试调用站点翻译端点触发生成后再拉取。
	endpoint := "/translate_from_server.php"
	if hasMeta && meta.endpoint != "" {
		endpoint = meta.endpoint
	}
	epURL, rerr := p.resolve(p.base()+"/", endpoint)
	if rerr != nil {
		return nil, "", fmt.Errorf("subtitlecat: on-demand translation endpoint invalid: %w", rerr)
	}
	form := url.Values{}
	targetLang := meta.targetLangRaw
	if targetLang == "" {
		targetLang = catTargetLangParam(r.Lang)
	}
	if targetLang != "" {
		form.Set("lang", targetLang)
		form.Set("target_lang", targetLang)
	}
	if meta.sourcePath != "" {
		form.Set("url", meta.sourcePath)
		form.Set("source", meta.sourcePath)
		form.Set("file", meta.sourcePath)
	}
	form.Set("target", link)

	postHdrs := browserHeaders(referer)
	postHdrs["Content-Type"] = "application/x-www-form-urlencoded"
	postHdrs["Accept"] = "*/*"
	postHdrs["X-Requested-With"] = "XMLHttpRequest"

	tdata, thdr, terr := p.do(ctx, "POST", epURL, []byte(form.Encode()), postHdrs)
	if terr != nil {
		return nil, "", fmt.Errorf("subtitlecat: on-demand translation trigger failed for %s: %w", r.Filename, terr)
	}
	if ValidateDownloaded(tdata) == nil {
		return tdata, filenameFrom(thdr, r.Filename, link), nil
	}

	fetchURL := link
	if redir := extractTranslateRedirectURL(tdata); redir != "" {
		if resolved, uerr := p.resolve(p.base()+"/", redir); uerr == nil {
			fetchURL = resolved
		}
	}
	data2, hdr2, err2 := p.do(ctx, "GET", fetchURL, nil, hdrs)
	if err2 != nil {
		return nil, "", fmt.Errorf("subtitlecat: failed to fetch translated subtitle %s: %w", r.Filename, err2)
	}
	if verr := ValidateDownloaded(data2); verr != nil {
		return nil, "", fmt.Errorf("subtitlecat: translated subtitle %s invalid: %w", r.Filename, verr)
	}
	return data2, filenameFrom(hdr2, r.Filename, fetchURL), nil
}
