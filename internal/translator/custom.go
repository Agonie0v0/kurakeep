package translator

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// jsonEscape 返回可嵌入 JSON 字符串字面量内部的转义文本（不含外层引号）。
func jsonEscape(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

func (t *Translator) custom(ctx context.Context, text string) (string, error) {
	const name = "custom"
	base := strings.TrimSpace(t.opts.BaseURL)
	if base == "" {
		return "", t.errorf(name, "base url is required")
	}
	method := strings.ToUpper(strings.TrimSpace(t.opts.CustomMethod))
	if method == "" {
		method = http.MethodPost
	}
	source := t.sourceOrAuto()
	target := t.opts.TargetLang

	endpoint := strings.NewReplacer(
		"{{text}}", url.QueryEscape(text),
		"{{target}}", url.QueryEscape(target),
		"{{source}}", url.QueryEscape(source),
		"{{api_key}}", url.QueryEscape(t.opts.APIKey),
	).Replace(base)

	var req *http.Request
	var err error
	if method == http.MethodGet || method == http.MethodHead {
		req, err = http.NewRequestWithContext(ctx, method, endpoint, nil)
	} else {
		tpl := t.opts.CustomBodyTemplate
		if tpl == "" {
			tpl = `{"text":"{{text}}","source":"{{source}}","target":"{{target}}"}`
		}
		bodyStr := strings.NewReplacer(
			"{{text}}", jsonEscape(text),
			"{{target}}", jsonEscape(target),
			"{{source}}", jsonEscape(source),
			"{{api_key}}", jsonEscape(t.opts.APIKey),
		).Replace(tpl)
		req, err = http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(bodyStr))
		if req != nil {
			req.Header.Set("Content-Type", "application/json")
		}
	}
	if err != nil {
		return "", t.errorf(name, "bad request: %v", err)
	}
	hasAuth := false
	for k, v := range t.opts.CustomHeaders {
		v = strings.ReplaceAll(v, "{{api_key}}", t.opts.APIKey)
		req.Header.Set(k, v)
		if strings.EqualFold(k, "Authorization") {
			hasAuth = true
		}
	}
	if !hasAuth && t.opts.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+t.opts.APIKey)
	}
	body, err := t.do(req, name)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(t.opts.CustomResponsePath) == "" {
		out := strings.TrimSpace(string(body))
		if out == "" {
			return "", t.errorf(name, "empty response")
		}
		return out, nil
	}
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		return "", t.errorf(name, "decode response: %v: %s", err, snippet(body))
	}
	out, ok := lookupPath(root, t.opts.CustomResponsePath)
	if !ok || strings.TrimSpace(out) == "" {
		return "", t.errorf(name, "path %q not found in response: %s", t.opts.CustomResponsePath, snippet(body))
	}
	return strings.TrimSpace(out), nil
}

// lookupPath 按点路径取值，数字段可索引数组（如 data.0.text）。
func lookupPath(v any, path string) (string, bool) {
	for _, seg := range strings.Split(strings.TrimSpace(path), ".") {
		switch cur := v.(type) {
		case map[string]any:
			next, ok := cur[seg]
			if !ok {
				return "", false
			}
			v = next
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(cur) {
				return "", false
			}
			v = cur[i]
		default:
			return "", false
		}
	}
	switch s := v.(type) {
	case string:
		return s, true
	case float64:
		return strconv.FormatFloat(s, 'f', -1, 64), true
	case bool, nil:
		return fmt.Sprint(s), s != nil
	}
	return "", false
}
