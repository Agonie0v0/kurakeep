package translator

import (
	"context"
	"encoding/json"
	"strings"
)

const tokenHint = " Tokens that look like ⟦A1⟧ or ⟦G2⟧ are placeholders: copy them verbatim into the output, exactly once each, without altering or translating them."

func (t *Translator) systemPrompt(kind string, hasTokens bool) string {
	target := langName(t.opts.TargetLang)
	var p string
	switch kind {
	case kindTitle:
		p = "You are a professional translator for video/product catalogue titles. Translate the given title into " + target +
			". Keep it short and natural. Keep product codes, model numbers and other alphanumeric identifiers (e.g. ABC-123) exactly unchanged. " +
			"Output only the translated title, with no quotes, notes or explanation."
	case kindSummary:
		p = "You are a professional translator. Translate the given synopsis/description into fluent, natural " + target +
			" paragraph text, preserving meaning and tone. Keep product codes and numbers unchanged. " +
			"Output only the translation, with no notes or explanation."
	default:
		p = "You are a professional translator. Translate the user's text into " + target +
			". Output only the translation, with no notes or explanation."
	}
	if hasTokens {
		p += tokenHint
	}
	return p
}

func (t *Translator) openai(ctx context.Context, kind, text string, hasTokens bool) (string, error) {
	const name = "openai"
	base := strings.TrimRight(strings.TrimSpace(t.opts.BaseURL), "/")
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	model := t.opts.Model
	if model == "" {
		model = "gpt-4o-mini"
	}
	payload, _ := json.Marshal(map[string]any{
		"model":       model,
		"temperature": 0,
		"messages": []map[string]string{
			{"role": "system", "content": t.systemPrompt(kind, hasTokens)},
			{"role": "user", "content": text},
		},
	})
	headers := map[string]string{}
	if t.opts.APIKey != "" {
		headers["Authorization"] = "Bearer " + t.opts.APIKey
	}
	body, err := t.postJSON(ctx, name, base+"/chat/completions", payload, headers)
	if err != nil {
		return "", err
	}
	var r struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return "", t.errorf(name, "decode response: %v: %s", err, snippet(body))
	}
	if len(r.Choices) == 0 || strings.TrimSpace(r.Choices[0].Message.Content) == "" {
		return "", t.errorf(name, "empty response: %s", snippet(body))
	}
	return strings.TrimSpace(r.Choices[0].Message.Content), nil
}
