package translator

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

const googleDefaultURL = "https://translate.googleapis.com/translate_a/single"

func (t *Translator) google(ctx context.Context, text string) (string, error) {
	const name = "google"
	base := strings.TrimSpace(t.opts.BaseURL)
	if base == "" {
		base = googleDefaultURL
	}
	u, err := url.Parse(base)
	if err != nil {
		return "", t.errorf(name, "bad base url: %v", err)
	}
	q := u.Query()
	q.Set("client", "gtx")
	q.Set("sl", t.sourceOrAuto())
	q.Set("tl", t.opts.TargetLang)
	q.Set("dt", "t")
	q.Set("q", text)
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", t.errorf(name, "bad request: %v", err)
	}
	body, err := t.do(req, name)
	if err != nil {
		return "", err
	}
	var root []any
	if err := json.Unmarshal(body, &root); err != nil || len(root) == 0 {
		return "", t.errorf(name, "decode response: %s", snippet(body))
	}
	segs, _ := root[0].([]any)
	var sb strings.Builder
	for _, s := range segs {
		arr, _ := s.([]any)
		if len(arr) == 0 {
			continue
		}
		if str, ok := arr[0].(string); ok {
			sb.WriteString(str)
		}
	}
	out := strings.TrimSpace(sb.String())
	if out == "" {
		return "", t.errorf(name, "empty response: %s", snippet(body))
	}
	return out, nil
}
