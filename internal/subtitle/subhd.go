package subtitle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

const defaultSubHDBase = "https://subhd.tv"

// SubHDProvider 抓取 SubHD（subhd.tv）字幕搜索页与详情页。
// 若遇反爬或验证码拦截则直接返回清晰错误，绝不尝试绕过。
type SubHDProvider struct {
	httpConfig
	MaxDetail int // 最多抓取的详情页数量，默认 5
}

// NewSubHDProvider 创建 SubHDProvider；baseURL 为空时使用默认站点。
func NewSubHDProvider(baseURL string) *SubHDProvider {
	p := &SubHDProvider{}
	p.BaseURL = baseURL
	return p
}

func (p *SubHDProvider) Name() string { return "subhd" }

func (p *SubHDProvider) base() string {
	if p.BaseURL == "" {
		return defaultSubHDBase
	}
	return strings.TrimRight(p.BaseURL, "/")
}

var (
	reSubHDDetail    = regexp.MustCompile(`(?i)^/?a/([a-z0-9_-]+)$`)
	reSubHDDirectURL = regexp.MustCompile(`(?i)(?:\.(?:srt|ass|ssa|vtt|zip)$|/down/)`)
	reSubHDAttrSid   = regexp.MustCompile(`(?i)\b(?:data-sid|sid|sub_id)\s*[:=]\s*["']([a-z0-9_-]+)["']`)
	reSubHDAttrToken = regexp.MustCompile(`(?i)\b(?:data-dtoken|dtoken)\s*[:=]\s*["']([^"']+)["']`)
	reSubHDHeading   = regexp.MustCompile(`(?is)<h1[^>]*>(.*?)</h1>`)
	reSubHDDownCnt   = regexp.MustCompile(`(?i)(?:下载(?:次数|量)?|downloads?)\s*[:：]?\s*(\d[\d,]*)`)
	reSubHDFormat    = regexp.MustCompile(`(?i)\b(srt|ass|ssa|vtt|zip)\b`)
)

func (p *SubHDProvider) searchOnce(ctx context.Context, q Query, searchText string) ([]Result, error) {
	searchURL := p.base() + "/search/" + url.PathEscape(searchText)
	data, _, err := p.do(ctx, "GET", searchURL, nil, browserHeaders(p.base()+"/"))
	if err != nil {
		return nil, err
	}
	pageStr := string(data)
	links := parseAnchors(pageStr)

	type detailItem struct {
		id   string
		url  string
		text string
	}
	var details []detailItem
	seenDetail := map[string]bool{}
	for _, l := range links {
		pOnly := urlPathOnly(l.href)
		m := reSubHDDetail.FindStringSubmatch(pOnly)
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
			return nil, fmt.Errorf("subhd: %w", cerr)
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
		downloads := 0
		if dm := reSubHDDownCnt.FindStringSubmatch(plain); dm != nil {
			downloads, _ = strconv.Atoi(strings.ReplaceAll(dm[1], ",", ""))
		}

		// 查找直链下载
		var dlURL, fn, format string
		for _, a := range parseAnchors(dstr) {
			if !reSubHDDirectURL.MatchString(pathOnly(a.href)) {
				continue
			}
			resolved, rerr := p.resolve(d.url, a.href)
			if rerr != nil {
				continue
			}
			dlURL = resolved
			if b, uerr := url.PathUnescape(path.Base(pathOnly(resolved))); uerr == nil && b != "" && b != "/" && b != "." {
				fn = b
			}
			format = formatFromName(fn)
			break
		}

		// 若无直链，查找 ajax 下载触发标识
		if dlURL == "" {
			if cerr := detectAntiBotChallenge(body); cerr != nil {
				if firstErr == nil {
					firstErr = cerr
				}
				continue
			}
			sid := ""
			if sm := reSubHDAttrSid.FindStringSubmatch(dstr); sm != nil {
				sid = sm[1]
			} else if strings.Contains(strings.ToLower(dstr), "down_ajax") {
				sid = d.id
			}
			if sid != "" {
				qvals := url.Values{}
				qvals.Set("sub_id", sid)
				if tm := reSubHDAttrToken.FindStringSubmatch(dstr); tm != nil {
					qvals.Set("dtoken", tm[1])
				}
				dlURL = p.base() + "/ajax/down_ajax?" + qvals.Encode()
			}
		}

		if dlURL == "" {
			continue
		}
		if format == "" {
			if fm := reSubHDFormat.FindStringSubmatch(plain); fm != nil {
				format = strings.ToLower(fm[1])
			}
		}
		if fn == "" {
			ext := ".srt"
			if format != "" {
				ext = "." + format
			}
			baseTitle := strings.TrimSpace(title)
			if baseTitle == "" {
				baseTitle = d.id
			}
			fn = baseTitle + ext
		}

		lang := ParseSubtitleFile(fn).Lang
		if lang == "" {
			lang = detectLangInText(title + " " + plain)
		}
		if !q.relevant(fn, title) || !q.langWanted(lang) {
			continue
		}
		out = append(out, Result{
			Provider:    p.Name(),
			ID:          d.id,
			Title:       title,
			Lang:        lang,
			Filename:    fn,
			DownloadURL: dlURL,
			Downloads:   downloads,
			Score:       scoreResult(q, title, fn, lang, downloads),
			Format:      format,
		})
	}
	if len(out) == 0 && firstErr != nil {
		return nil, fmt.Errorf("subhd: %w", firstErr)
	}
	return out, nil
}

func (p *SubHDProvider) Search(ctx context.Context, q Query) ([]Result, error) {
	text := q.text()
	if text == "" {
		return nil, errors.New("subhd: empty query")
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

func (p *SubHDProvider) Download(ctx context.Context, r Result) ([]byte, string, error) {
	if strings.TrimSpace(r.DownloadURL) == "" {
		return nil, "", errors.New("subhd: result has no download URL")
	}
	link, err := p.resolve(p.base()+"/", r.DownloadURL)
	if err != nil {
		return nil, "", err
	}
	u, err := url.Parse(link)
	if err != nil {
		return nil, "", ErrBadURL
	}

	// 支持 /ajax/down_ajax 两步下载
	if strings.Contains(strings.ToLower(u.Path), "/ajax/down_ajax") {
		subID := u.Query().Get("sub_id")
		if subID == "" {
			subID = r.ID
		}
		if subID == "" {
			return nil, "", errors.New("subhd: missing sub_id for ajax download")
		}
		form := url.Values{}
		form.Set("sub_id", subID)
		if dtoken := u.Query().Get("dtoken"); dtoken != "" {
			form.Set("dtoken", dtoken)
		}
		epURL := p.base() + "/ajax/down_ajax"
		hdrs := browserHeaders(p.base() + "/a/" + url.PathEscape(subID))
		hdrs["Content-Type"] = "application/x-www-form-urlencoded"
		hdrs["Accept"] = "application/json, text/javascript, */*; q=0.01"
		hdrs["X-Requested-With"] = "XMLHttpRequest"

		ajaxData, _, aerr := p.do(ctx, "POST", epURL, []byte(form.Encode()), hdrs)
		if aerr != nil {
			return nil, "", fmt.Errorf("subhd: ajax download failed: %w", aerr)
		}
		if cerr := detectAntiBotChallenge(ajaxData); cerr != nil {
			return nil, "", fmt.Errorf("subhd: %w", cerr)
		}
		var resp struct {
			Success *bool  `json:"success"`
			Pass    *bool  `json:"pass"`
			URL     string `json:"url"`
			Msg     string `json:"msg"`
		}
		if err := json.Unmarshal(ajaxData, &resp); err != nil {
			return nil, "", fmt.Errorf("subhd: invalid ajax response: %w", err)
		}
		lowMsg := strings.ToLower(resp.Msg)
		if (resp.Pass != nil && !*resp.Pass) || strings.Contains(lowMsg, "captcha") || strings.Contains(resp.Msg, "验证") {
			return nil, "", fmt.Errorf("subhd: %w (%s)", ErrChallengeRequired, strings.TrimSpace(resp.Msg))
		}
		if (resp.Success != nil && !*resp.Success) || strings.TrimSpace(resp.URL) == "" {
			msg := strings.TrimSpace(resp.Msg)
			if msg == "" {
				msg = "no download url returned"
			}
			return nil, "", fmt.Errorf("subhd: ajax download rejected: %s", msg)
		}
		realURL, rerr := p.resolve(p.base()+"/", resp.URL)
		if rerr != nil {
			return nil, "", rerr
		}
		dlHdrs := browserHeaders(p.base() + "/a/" + url.PathEscape(subID))
		dlHdrs["Accept"] = "*/*"
		content, hdr, derr := p.do(ctx, "GET", realURL, nil, dlHdrs)
		if derr != nil {
			return nil, "", derr
		}
		if !IsZipData(content) {
			if cerr := detectAntiBotChallenge(content); cerr != nil {
				return nil, "", fmt.Errorf("subhd: %w", cerr)
			}
		}
		return content, filenameFrom(hdr, r.Filename, realURL), nil
	}

	dlHdrs := browserHeaders(p.base() + "/")
	dlHdrs["Accept"] = "*/*"
	content, hdr, derr := p.do(ctx, "GET", link, nil, dlHdrs)
	if derr != nil {
		return nil, "", derr
	}
	if !IsZipData(content) {
		if cerr := detectAntiBotChallenge(content); cerr != nil {
			return nil, "", fmt.Errorf("subhd: %w", cerr)
		}
	}
	return content, filenameFrom(hdr, r.Filename, link), nil
}
