package subtitle

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const defaultZimukuBase = "https://zimuku.org"

// ZimukuProvider 抓取字幕库（zimuku.org）搜索页、详情页与下载中转页。
type ZimukuProvider struct {
	httpConfig
	MaxDetail int // 最多抓取的详情页数量，默认 5
}

// NewZimukuProvider 创建 ZimukuProvider；baseURL 为空时使用默认站点。
func NewZimukuProvider(baseURL string) *ZimukuProvider {
	p := &ZimukuProvider{}
	p.BaseURL = baseURL
	return p
}

func (p *ZimukuProvider) Name() string { return "zimuku" }

func (p *ZimukuProvider) base() string {
	if p.BaseURL == "" {
		return defaultZimukuBase
	}
	return strings.TrimRight(p.BaseURL, "/")
}

var (
	reZimukuDetail   = regexp.MustCompile(`(?i)^/?detail/(\d+)\.html$`)
	reZimukuDld      = regexp.MustCompile(`(?i)^/?dld/(\d+)\.html$`)
	reZimukuMirror   = regexp.MustCompile(`(?i)(?:/download/|/downloader|\.(?:srt|ass|ssa|vtt|zip)$)`)
	reZimukuDownStat = regexp.MustCompile(`(?i)(?:下载(?:次数)?|downloads?)\s*[:：]?\s*(\d+(?:\.\d+)?)\s*(万|w|k)?`)
	reZimukuImgAlt   = regexp.MustCompile(`(?is)<img[^>]+(?:alt|title)\s*=\s*["']([^"']+)["']`)
)

func parseZimukuDownloads(text string) int {
	m := reZimukuDownStat.FindStringSubmatch(text)
	if m == nil {
		return 0
	}
	val, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	switch strings.ToLower(m[2]) {
	case "万", "w":
		val *= 10000
	case "k":
		val *= 1000
	}
	return int(val)
}

func detectZimukuLang(htmlStr, title, filename string) string {
	if info := ParseSubtitleFile(filename); info.Lang != "" {
		return info.Lang
	}
	if c := detectLangInText(title); c != "" {
		return c
	}
	var imgHints []string
	for _, m := range reZimukuImgAlt.FindAllStringSubmatch(htmlStr, -1) {
		imgHints = append(imgHints, m[1])
	}
	if len(imgHints) > 0 {
		if c := detectLangInText(strings.Join(imgHints, " ")); c != "" {
			return c
		}
	}
	return detectLangInText(cleanText(htmlStr))
}

func (p *ZimukuProvider) searchOnce(ctx context.Context, q Query, searchText string) ([]Result, error) {
	searchURL := p.base() + "/search?q=" + url.QueryEscape(searchText)
	data, _, err := p.do(ctx, "GET", searchURL, nil, browserHeaders(p.base()+"/"))
	if err != nil {
		return nil, err
	}
	links := parseAnchors(string(data))

	type detailItem struct {
		id   string
		url  string
		text string
	}
	var details []detailItem
	seenDetail := map[string]bool{}
	for _, l := range links {
		m := reZimukuDetail.FindStringSubmatch(urlPathOnly(l.href))
		if m == nil {
			continue
		}
		full, rerr := p.resolve(searchURL, l.href)
		if rerr != nil || seenDetail[full] {
			continue
		}
		seenDetail[full] = true
		if !q.relevant(l.text, m[1]) {
			continue
		}
		details = append(details, detailItem{id: m[1], url: full, text: l.text})
	}
	if len(details) == 0 {
		if cerr := detectAntiBotChallenge(data); cerr != nil {
			return nil, fmt.Errorf("zimuku: %w", cerr)
		}
		return nil, nil
	}

	max := p.MaxDetail
	if max <= 0 {
		max = 5
	}
	if len(details) > max {
		details = details[:max]
	}

	var (
		out      []Result
		firstErr error
	)
	for _, d := range details {
		body, _, derr := p.do(ctx, "GET", d.url, nil, browserHeaders(searchURL))
		if derr != nil {
			if firstErr == nil {
				firstErr = derr
			}
			continue
		}
		dstr := string(body)
		var dldURL string
		for _, a := range parseAnchors(dstr) {
			if reZimukuDld.MatchString(urlPathOnly(a.href)) {
				if resolved, rerr := p.resolve(d.url, a.href); rerr == nil {
					dldURL = resolved
					break
				}
			}
		}
		if dldURL == "" {
			if cerr := detectAntiBotChallenge(body); cerr != nil {
				if firstErr == nil {
					firstErr = cerr
				}
				continue
			}
			continue
		}

		title := d.text
		if hm := reSubHDHeading.FindStringSubmatch(dstr); hm != nil {
			if t := cleanText(hm[1]); t != "" {
				title = t
			}
		}
		if title == "" {
			if tm := rePageTitle.FindStringSubmatch(dstr); tm != nil {
				title = cleanText(tm[1])
			}
		}
		plain := cleanText(dstr)
		downloads := parseZimukuDownloads(plain)
		format := formatFromName(title)
		if format == "" {
			if fm := reSubHDFormat.FindStringSubmatch(plain); fm != nil {
				format = strings.ToLower(fm[1])
			}
		}
		fn := strings.TrimSpace(title)
		if fn == "" {
			fn = "zimuku-" + d.id
		}
		if formatFromName(fn) == "" {
			if format != "" {
				fn += "." + format
			} else {
				fn += ".zip"
			}
		}
		lang := detectZimukuLang(dstr, title, fn)
		if !q.relevant(fn, title) || !q.langWanted(lang) {
			continue
		}
		out = append(out, Result{
			Provider:    p.Name(),
			ID:          d.id,
			Title:       title,
			Lang:        lang,
			Filename:    fn,
			DownloadURL: dldURL,
			Downloads:   downloads,
			Score:       scoreResult(q, title, fn, lang, downloads),
			Format:      format,
		})
	}
	if len(out) == 0 && firstErr != nil {
		return nil, fmt.Errorf("zimuku: %w", firstErr)
	}
	return out, nil
}

func (p *ZimukuProvider) Search(ctx context.Context, q Query) ([]Result, error) {
	text := q.text()
	if text == "" {
		return nil, errors.New("zimuku: empty query")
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

func zimukuMirrorLinks(pageStr string) []string {
	anchors := parseAnchors(pageStr)
	var primary, secondary []string
	seen := map[string]bool{}
	for _, a := range anchors {
		href := strings.TrimSpace(a.href)
		if href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(strings.ToLower(href), "javascript:") {
			continue
		}
		pOnly := urlPathOnly(href)
		if reZimukuDetail.MatchString(pOnly) || reZimukuDld.MatchString(pOnly) || strings.Contains(strings.ToLower(pOnly), "/search") {
			continue
		}
		if seen[href] {
			continue
		}
		seen[href] = true
		if reZimukuMirror.MatchString(pOnly) {
			primary = append(primary, href)
			continue
		}
		txt := strings.ToLower(a.text)
		if strings.Contains(txt, "下载") || strings.Contains(txt, "电信") || strings.Contains(txt, "联通") ||
			strings.Contains(txt, "移动") || strings.Contains(txt, "备用") || strings.Contains(txt, "mirror") ||
			strings.Contains(txt, "download") {
			secondary = append(secondary, href)
		}
	}
	return append(primary, secondary...)
}

func (p *ZimukuProvider) Download(ctx context.Context, r Result) ([]byte, string, error) {
	if strings.TrimSpace(r.DownloadURL) == "" {
		return nil, "", errors.New("zimuku: result has no download URL")
	}
	dldURL, err := p.resolve(p.base()+"/", r.DownloadURL)
	if err != nil {
		return nil, "", err
	}
	referer := p.base() + "/"
	if r.ID != "" {
		referer = p.base() + "/detail/" + url.PathEscape(r.ID) + ".html"
	}
	data, hdr, err := p.do(ctx, "GET", dldURL, nil, browserHeaders(referer))
	if err != nil {
		return nil, "", err
	}
	if IsZipData(data) || ValidateDownloaded(data) == nil {
		return data, filenameFrom(hdr, r.Filename, dldURL), nil
	}
	if cerr := detectAntiBotChallenge(data); cerr != nil {
		return nil, "", fmt.Errorf("zimuku: %w", cerr)
	}

	mirrors := zimukuMirrorLinks(string(data))
	if len(mirrors) == 0 {
		return nil, "", errors.New("zimuku: no download mirror link found on download page")
	}
	if len(mirrors) > 3 {
		mirrors = mirrors[:3]
	}

	dlHdrs := browserHeaders(dldURL)
	dlHdrs["Accept"] = "*/*"
	var lastErr error
	for _, m := range mirrors {
		mirrorURL, rerr := p.resolve(dldURL, m)
		if rerr != nil {
			lastErr = rerr
			continue
		}
		content, mhdr, merr := p.do(ctx, "GET", mirrorURL, nil, dlHdrs)
		if merr != nil {
			lastErr = merr
			continue
		}
		if IsZipData(content) || ValidateDownloaded(content) == nil {
			return content, filenameFrom(mhdr, r.Filename, mirrorURL), nil
		}
		if cerr := detectAntiBotChallenge(content); cerr != nil {
			lastErr = cerr
			continue
		}
		lastErr = ErrInvalidFormat
	}
	if lastErr != nil {
		return nil, "", fmt.Errorf("zimuku: all mirrors failed: %w", lastErr)
	}
	return nil, "", errors.New("zimuku: failed to download subtitle from mirrors")
}
