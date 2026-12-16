package subtitle

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

const defaultSubtitleCatBase = "https://www.subtitlecat.com"

// SubtitleCatProvider 通过正则抓取 subtitlecat.com 搜索页与详情页。
type SubtitleCatProvider struct {
	httpConfig
	MaxDetail int // 最多抓取的详情页数量，默认 5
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

var (
	reAnchor    = regexp.MustCompile(`(?is)<a\s([^>]*)>(.*?)</a>`)
	reAttrHref  = regexp.MustCompile(`(?is)\bhref\s*=\s*["']([^"']+)["']`)
	reAttrID    = regexp.MustCompile(`(?is)\bid\s*=\s*["']download_([^"']+)["']`)
	reTag       = regexp.MustCompile(`(?s)<[^>]*>`)
	reDetailURL = regexp.MustCompile(`(?i)subs/\d+/[^"'?#]*\.html?$`)
	reSrtURL    = regexp.MustCompile(`(?i)\.srt$`)
	reDownloads = regexp.MustCompile(`(?i)(\d[\d,]*)\s*downloads?`)
	reLangInFN  = regexp.MustCompile(`(?i)[-_.]([a-z]{2,3}(?:-[a-z]{2,4})?)\.srt$`)
	rePageTitle = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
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

func (p *SubtitleCatProvider) Search(ctx context.Context, q Query) ([]Result, error) {
	text := q.text()
	if text == "" {
		return nil, errors.New("subtitlecat: empty query")
	}
	pageURL := p.base() + "/index.php?search=" + url.QueryEscape(text)
	data, _, err := p.do(ctx, "GET", pageURL, nil, map[string]string{"Accept": "text/html"})
	if err != nil {
		return nil, err
	}
	var out []Result
	seen := map[string]bool{}
	addSrt := func(links []catLink, page, from, pageTitle string) {
		for _, l := range links {
			if !reSrtURL.MatchString(pathOnly(l.href)) {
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
			if !q.relevant(fn, title) || !q.langWanted(lang) {
				continue
			}
			seen[full] = true
			out = append(out, Result{
				Provider: p.Name(), ID: full, Title: title, Lang: lang, Filename: fn, DownloadURL: full,
				Downloads: l.downloads, Score: scoreResult(q, title, fn, lang, l.downloads),
			})
		}
	}
	links := parseAnchors(string(data))
	addSrt(links, string(data), pageURL, "")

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
		body, _, derr := p.do(ctx, "GET", detailURL, nil, map[string]string{"Accept": "text/html"})
		if derr != nil {
			if firstErr == nil {
				firstErr = derr
			}
			continue
		}
		title := l.text
		if title == "" {
			if tm := rePageTitle.FindStringSubmatch(string(body)); tm != nil {
				title = cleanText(tm[1])
			}
		}
		before := len(out)
		addSrt(parseAnchors(string(body)), string(body), detailURL, title)
		for i := before; i < len(out); i++ { // 详情页链接上的下载数更可靠
			if out[i].Downloads == 0 {
				out[i].Downloads = l.downloads
				out[i].Score = scoreResult(q, out[i].Title, out[i].Filename, out[i].Lang, l.downloads)
			}
		}
	}
	if len(out) == 0 && firstErr != nil {
		return nil, fmt.Errorf("subtitlecat: %w", firstErr)
	}
	return out, nil
}

func (p *SubtitleCatProvider) Download(ctx context.Context, r Result) ([]byte, string, error) {
	link, err := p.resolve(p.base()+"/", r.DownloadURL)
	if err != nil {
		return nil, "", err
	}
	data, hdr, err := p.do(ctx, "GET", link, nil, map[string]string{"Accept": "*/*"})
	if err != nil {
		return nil, "", err
	}
	return data, filenameFrom(hdr, r.Filename, link), nil
}
