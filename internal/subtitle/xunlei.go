package subtitle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

const defaultXunleiBase = "https://api-shoulei-ssl.xunlei.com"

// XunleiProvider 通过迅雷云字幕公开检索接口获取网友上传字幕并支持直链下载。
type XunleiProvider struct {
	httpConfig
}

// NewXunleiProvider 创建 XunleiProvider；baseURL 为空时使用官方接口地址。
func NewXunleiProvider(baseURL string) *XunleiProvider {
	p := &XunleiProvider{}
	p.BaseURL = baseURL
	return p
}

func (p *XunleiProvider) Name() string { return "xunlei" }

func (p *XunleiProvider) base() string {
	if p.BaseURL == "" {
		return defaultXunleiBase
	}
	return strings.TrimRight(p.BaseURL, "/")
}

type xunleiResp struct {
	Code   int    `json:"code"`
	Result string `json:"result"`
	Data   []struct {
		GCID       string   `json:"gcid"`
		CID        string   `json:"cid"`
		URL        string   `json:"url"`
		Ext        string   `json:"ext"`
		Name       string   `json:"name"`
		SimpleName string   `json:"simple_name"`
		Duration   int64    `json:"duration"` // 毫秒
		Languages  []string `json:"languages"`
		Score      float64  `json:"score"`
		ExtraName  string   `json:"extra_name"`
	} `json:"data"`
}

func formatXunleiDuration(ms int64) string {
	if ms <= 0 {
		return ""
	}
	totalSec := ms / 1000
	if totalSec <= 0 {
		totalSec = 1
	}
	h := totalSec / 3600
	m := (totalSec % 3600) / 60
	s := totalSec % 60
	return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
}

func isSupportedXunleiFormat(ext string) bool {
	switch ext {
	case "srt", "ass", "ssa", "vtt", "zip":
		return true
	default:
		return false
	}
}

// xunleiFormat 校验并返回支持的字幕扩展名（srt/ass/ssa/vtt/zip）。
// 若明确指定了不支持的扩展名返回 ("", false)；均无扩展名线索时默认按 srt 处理。
func xunleiFormat(rawExt, name, dlURL string) (string, bool) {
	e := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(rawExt), "."))
	if e != "" {
		if isSupportedXunleiFormat(e) {
			return e, true
		}
		return "", false
	}
	if f := formatFromName(name); f != "" {
		return f, true
	}
	if f := formatFromName(dlURL); f != "" {
		return f, true
	}
	if ne := extOf(baseName(strings.TrimSpace(name))); ne != "" {
		return "", false
	}
	if ue := extOf(baseName(pathOnly(dlURL))); ue != "" {
		return "", false
	}
	return "srt", true
}

func appendUniqueLangCodes(dst []string, code string) []string {
	for _, part := range strings.Split(code, "+") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		dup := false
		for _, e := range dst {
			if e == part {
				dup = true
				break
			}
		}
		if !dup {
			dst = append(dst, part)
		}
	}
	return dst
}

func hasChineseLangCode(codes []string) bool {
	for _, c := range codes {
		if c == "zh" || strings.HasPrefix(c, "zh-") {
			return true
		}
	}
	return false
}

func containsBilingualHint(s string) bool {
	return strings.Contains(s, "双语") || strings.Contains(s, "雙語")
}

func xunleiResolveLang(langs []string, simpleName, name, extraName string) string {
	var codes []string
	for _, raw := range langs {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if c, _ := NormalizeLang(t); c != "" {
			codes = appendUniqueLangCodes(codes, c)
			continue
		}
		if c := detectLangInText(t); c != "" {
			codes = appendUniqueLangCodes(codes, c)
			continue
		}
		if containsBilingualHint(t) {
			codes = appendUniqueLangCodes(codes, "zh")
		}
	}
	if len(codes) > 0 {
		return strings.Join(codes, "+")
	}

	if info := ParseSubtitleFile(name); info.Lang != "" {
		codes = appendUniqueLangCodes(codes, info.Lang)
	}
	for _, txt := range []string{simpleName, name, extraName} {
		if c := detectLangInText(txt); c != "" {
			codes = appendUniqueLangCodes(codes, c)
		}
	}
	combined := simpleName + " " + name + " " + extraName
	if containsBilingualHint(combined) && !hasChineseLangCode(codes) {
		codes = append([]string{"zh"}, codes...)
	}
	return strings.Join(codes, "+")
}

func (p *XunleiProvider) searchOnce(ctx context.Context, q Query, searchText string) ([]Result, error) {
	searchURL := p.base() + "/oracle/subtitle?name=" + url.QueryEscape(searchText)
	hdrs := browserHeaders(p.base() + "/")
	hdrs["Accept"] = "application/json"

	data, _, err := p.do(ctx, "GET", searchURL, nil, hdrs)
	if err != nil {
		return nil, err
	}
	var resp xunleiResp
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("xunlei: bad JSON: %w", err)
	}
	if resp.Code != 0 && resp.Code != 200 && !strings.EqualFold(strings.TrimSpace(resp.Result), "ok") && len(resp.Data) == 0 {
		return nil, fmt.Errorf("xunlei: api error %d: %s", resp.Code, strings.TrimSpace(resp.Result))
	}

	var out []Result
	seenCID := map[string]bool{}
	seenURL := map[string]bool{}

	for _, item := range resp.Data {
		dlURL, rerr := p.resolve(searchURL, item.URL)
		if rerr != nil {
			continue
		}
		cid := strings.TrimSpace(item.CID)
		if cid != "" && seenCID[cid] {
			continue
		}
		if seenURL[dlURL] {
			continue
		}

		format, ok := xunleiFormat(item.Ext, item.Name, dlURL)
		if !ok {
			continue
		}

		fn := strings.TrimSpace(item.Name)
		if fn != "" {
			fn = baseName(fn)
		}
		if fn == "" {
			if sn := strings.TrimSpace(item.SimpleName); sn != "" {
				fn = baseName(sn)
			} else {
				fn = filenameFrom(nil, searchText, dlURL)
			}
		}
		if formatFromName(fn) == "" {
			ext := format
			if ext == "" {
				ext = "srt"
			}
			fn += "." + ext
		}

		simple := strings.TrimSpace(item.SimpleName)
		lang := xunleiResolveLang(item.Languages, simple, item.Name, item.ExtraName)
		if !q.relevant(fn, simple) || !q.langWanted(lang) {
			continue
		}

		if cid != "" {
			seenCID[cid] = true
		}
		seenURL[dlURL] = true

		title := simple
		if title == "" {
			title = fn
		}
		if dur := formatXunleiDuration(item.Duration); dur != "" {
			title += " · " + dur
		}

		score := scoreResult(q, title, fn, lang, 0)
		if item.Duration > 0 {
			score += 2
		}
		if item.Score > 0 {
			bonus := item.Score
			if bonus > 5 {
				bonus = 5
			}
			score += bonus
		}

		id := cid
		if id == "" {
			id = strings.TrimSpace(item.GCID)
		}
		if id == "" {
			id = dlURL
		}

		out = append(out, Result{
			Provider:    p.Name(),
			ID:          id,
			Title:       title,
			Lang:        lang,
			Filename:    fn,
			DownloadURL: dlURL,
			Score:       score,
			Format:      format,
		})
	}
	return out, nil
}

func (p *XunleiProvider) Search(ctx context.Context, q Query) ([]Result, error) {
	text := q.text()
	if text == "" {
		return nil, errors.New("xunlei: empty query")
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

func (p *XunleiProvider) Download(ctx context.Context, r Result) ([]byte, string, error) {
	if strings.TrimSpace(r.DownloadURL) == "" {
		return nil, "", errors.New("xunlei: result has no download URL")
	}
	link, err := p.resolve(p.base()+"/", r.DownloadURL)
	if err != nil {
		return nil, "", err
	}
	hdrs := browserHeaders(p.base() + "/")
	hdrs["Accept"] = "*/*"
	data, hdr, err := p.do(ctx, "GET", link, nil, hdrs)
	if err != nil {
		return nil, "", err
	}
	return data, filenameFrom(hdr, r.Filename, link), nil
}
