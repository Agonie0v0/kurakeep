package subtitle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// CustomFields 指定 JSON 列表项中各字段的键名（支持 a.b.c 点路径），空值取默认。
type CustomFields struct {
	ID, Title, Lang, Filename, URL, Downloads string
}

func (f CustomFields) withDefaults() CustomFields {
	d := func(v, def string) string {
		if v == "" {
			return def
		}
		return v
	}
	return CustomFields{
		ID: d(f.ID, "id"), Title: d(f.Title, "title"), Lang: d(f.Lang, "lang"),
		Filename: d(f.Filename, "filename"), URL: d(f.URL, "url"), Downloads: d(f.Downloads, "downloads"),
	}
}

// CustomProvider 使用可配置 URL 模板（{number} / {query} / {title} 占位符）。
// 响应为 JSON 列表（可通过 ListPath 指向嵌套数组）时按 Fields 映射；
// 响应为字幕文本本身时视为直链单文件。
type CustomProvider struct {
	httpConfig
	ProviderName string            // Name() 返回值，默认 "custom"
	URLTemplate  string            // 如 https://example.com/api?q={number}
	Headers      map[string]string // 额外请求头
	ListPath     string            // JSON 列表路径，空表示根即数组
	Fields       CustomFields
}

// NewCustomProvider 创建 CustomProvider。BaseURL 为空时取模板中的 host 作为信任主机。
func NewCustomProvider(name, urlTemplate string) *CustomProvider {
	p := &CustomProvider{ProviderName: name, URLTemplate: urlTemplate}
	return p
}

func (p *CustomProvider) Name() string {
	if p.ProviderName == "" {
		return "custom"
	}
	return p.ProviderName
}

func (p *CustomProvider) ensureBase() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.BaseURL == "" {
		probe := strings.NewReplacer("{number}", "x", "{query}", "x", "{title}", "x").Replace(p.URLTemplate)
		if u, err := url.Parse(probe); err == nil && u.Host != "" {
			p.BaseURL = u.Scheme + "://" + u.Host
		}
	}
}

func (p *CustomProvider) searchURL(q Query) string {
	return strings.NewReplacer(
		"{number}", url.QueryEscape(strings.TrimSpace(q.Number)),
		"{query}", url.QueryEscape(q.text()),
		"{title}", url.QueryEscape(strings.TrimSpace(q.Title)),
	).Replace(p.URLTemplate)
}

func jsonPath(v any, path string) any {
	if path == "" {
		return v
	}
	for _, k := range strings.Split(path, ".") {
		switch t := v.(type) {
		case map[string]any:
			v = t[k]
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(t) {
				return nil
			}
			v = t[i]
		default:
			return nil
		}
	}
	return v
}

func jsonString(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case json.Number:
		return t.String()
	case bool:
		return strconv.FormatBool(t)
	}
	return ""
}

func (p *CustomProvider) Search(ctx context.Context, q Query) ([]Result, error) {
	if p.URLTemplate == "" {
		return nil, errors.New("custom: URL template not configured")
	}
	if q.text() == "" {
		return nil, errors.New("custom: empty query")
	}
	p.ensureBase()
	su := p.searchURL(q)
	data, hdr, err := p.do(ctx, "GET", su, nil, p.Headers)
	if err != nil {
		return nil, err
	}
	trim := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
	if len(trim) == 0 || (trim[0] != '[' && trim[0] != '{') {
		// 直链单文件
		if err := ValidateDownloaded(data); err != nil {
			return nil, fmt.Errorf("custom: response is neither JSON nor subtitle: %w", err)
		}
		fn := filenameFrom(hdr, "", su)
		lang, _ := NormalizeLang(ParseSubtitleFile(fn).Lang)
		return []Result{{
			Provider: p.Name(), ID: su, Title: q.text(), Lang: lang, Filename: fn, DownloadURL: su,
			Score: scoreResult(q, q.text(), fn, lang, 0),
		}}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trim))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, fmt.Errorf("custom: bad JSON: %w", err)
	}
	list, ok := jsonPath(root, p.ListPath).([]any)
	if !ok {
		return nil, errors.New("custom: JSON list not found at ListPath")
	}
	f := p.Fields.withDefaults()
	var out []Result
	for _, it := range list {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		raw := jsonString(jsonPath(m, f.URL))
		var dl string
		if raw != "" {
			if dl, err = p.resolve(su, raw); err != nil {
				continue // 非 http(s) 或被 SSRF 规则拒绝的链接直接丢弃
			}
		}
		id := jsonString(jsonPath(m, f.ID))
		if id == "" {
			id = dl
		}
		if id == "" {
			continue
		}
		title := jsonString(jsonPath(m, f.Title))
		fn := jsonString(jsonPath(m, f.Filename))
		lang := jsonString(jsonPath(m, f.Lang))
		if c, _ := NormalizeLang(lang); c != "" {
			lang = c
		}
		dls, _ := strconv.Atoi(jsonString(jsonPath(m, f.Downloads)))
		out = append(out, Result{
			Provider: p.Name(), ID: id, Title: title, Lang: lang, Filename: fn, DownloadURL: dl,
			Downloads: dls, Score: scoreResult(q, title, fn, lang, dls),
		})
	}
	return out, nil
}

func (p *CustomProvider) Download(ctx context.Context, r Result) ([]byte, string, error) {
	p.ensureBase()
	if r.DownloadURL == "" {
		return nil, "", errors.New("custom: result has no download URL")
	}
	link, err := p.resolve(p.BaseURL+"/", r.DownloadURL)
	if err != nil {
		return nil, "", err
	}
	data, hdr, err := p.do(ctx, "GET", link, nil, p.Headers)
	if err != nil {
		return nil, "", err
	}
	return data, filenameFrom(hdr, r.Filename, link), nil
}
