package translator

import (
	"context"
	"encoding/json"
	"strings"
)

// deeplTarget 将通用语言码映射为 DeepL 目标语言码。
func deeplTarget(code string) string {
	switch strings.ToLower(code) {
	case "zh-cn", "zh", "zh-hans":
		return "ZH"
	case "zh-tw", "zh-hk", "zh-hant":
		return "ZH-HANT"
	case "en":
		return "EN-US"
	case "pt":
		return "PT-BR"
	}
	return strings.ToUpper(code)
}

func deeplSource(code string) string {
	code = strings.TrimSpace(code)
	if code == "" || strings.EqualFold(code, "auto") {
		return ""
	}
	if i := strings.IndexAny(code, "-_"); i > 0 {
		code = code[:i]
	}
	return strings.ToUpper(code)
}

func (t *Translator) deepl(ctx context.Context, text string) (string, error) {
	const name = "deepl"
	base := strings.TrimRight(strings.TrimSpace(t.opts.BaseURL), "/")
	if base == "" {
		base = "https://api-free.deepl.com"
	}
	req := map[string]any{
		"text":        []string{text},
		"target_lang": deeplTarget(t.opts.TargetLang),
	}
	if s := deeplSource(t.opts.SourceLang); s != "" {
		req["source_lang"] = s
	}
	payload, _ := json.Marshal(req)
	headers := map[string]string{}
	if t.opts.APIKey != "" {
		headers["Authorization"] = "DeepL-Auth-Key " + t.opts.APIKey
	}
	body, err := t.postJSON(ctx, name, base+"/v2/translate", payload, headers)
	if err != nil {
		return "", err
	}
	var r struct {
		Translations []struct {
			Text string `json:"text"`
		} `json:"translations"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return "", t.errorf(name, "decode response: %v: %s", err, snippet(body))
	}
	if len(r.Translations) == 0 || r.Translations[0].Text == "" {
		return "", t.errorf(name, "empty response: %s", snippet(body))
	}
	return strings.TrimSpace(r.Translations[0].Text), nil
}

// deeplx 兼容 DeepLX：POST BaseURL {text, source_lang, target_lang}，读取 data。
func (t *Translator) deeplx(ctx context.Context, text string) (string, error) {
	const name = "deeplx"
	endpoint := strings.TrimSpace(t.opts.BaseURL)
	if endpoint == "" {
		return "", t.errorf(name, "base url is required")
	}
	src := deeplSource(t.opts.SourceLang)
	if src == "" {
		src = "auto"
	}
	payload, _ := json.Marshal(map[string]string{
		"text":        text,
		"source_lang": src,
		"target_lang": deeplTarget(t.opts.TargetLang),
	})
	headers := map[string]string{}
	if t.opts.APIKey != "" {
		headers["Authorization"] = "Bearer " + t.opts.APIKey
	}
	body, err := t.postJSON(ctx, name, endpoint, payload, headers)
	if err != nil {
		return "", err
	}
	var r struct {
		Code int    `json:"code"`
		Data string `json:"data"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return "", t.errorf(name, "decode response: %v: %s", err, snippet(body))
	}
	if r.Data == "" {
		return "", t.errorf(name, "empty response: %s", snippet(body))
	}
	return strings.TrimSpace(r.Data), nil
}
