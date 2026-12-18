package translator

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
)

const tokenHint = " Tokens that look like ⟦A1⟧ or ⟦G2⟧ are placeholders: copy them verbatim into the output, exactly once each, without altering or translating them."

var thinkBlockRe = regexp.MustCompile("(?is)<think>.*?</think>")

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

func (t *Translator) userPrompt(kind, text string, hasTokens bool) string {
	target := langName(t.opts.TargetLang)
	var inst string
	switch kind {
	case kindTitle:
		inst = "Translate the following catalogue title into " + target + ". Keep alphanumeric codes unchanged and output only the translated title"
	case kindSummary:
		inst = "Translate the following synopsis into fluent " + target + ". Keep alphanumeric codes unchanged and output only the translation"
	default:
		inst = "Translate the following text into " + target + ". Output only the translation"
	}
	if hasTokens {
		inst += ", preserving placeholders like ⟦A1⟧ or ⟦G1⟧ verbatim"
	}
	return inst + ":\n\n" + text
}

func (t *Translator) openai(ctx context.Context, kind, text string, hasTokens bool) (string, error) {
	const name = "openai"
	base := strings.TrimRight(strings.TrimSpace(t.opts.BaseURL), "/")
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	endpoint := base
	if !strings.HasSuffix(strings.ToLower(base), "/chat/completions") {
		endpoint = base + "/chat/completions"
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
			{"role": "user", "content": t.userPrompt(kind, text, hasTokens)},
		},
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
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return "", t.errorf(name, "decode response: %v: %s", err, snippet(body))
	}
	if len(r.Choices) == 0 {
		return "", t.errorf(name, "empty response: %s", snippet(body))
	}
	rawContent := strings.TrimSpace(r.Choices[0].Message.Content)
	content := strings.TrimSpace(thinkBlockRe.ReplaceAllString(rawContent, ""))
	if content == "" {
		return "", t.errorf(name, "empty response: %s", snippet(body))
	}
	if looksLikeModerationRefusal(text, content) {
		return "", t.errorf(name, "模型触发内容审查拒答: %s", snippet([]byte(content)))
	}
	return content, nil
}

func looksLikeModerationRefusal(orig, out string) bool {
	trimmed := strings.TrimSpace(out)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	origLower := strings.ToLower(strings.TrimSpace(orig))

	directPhrases := []string{
		"系统检测到您当前输入的信息存在敏感内容",
		"输入的信息存在敏感内容",
		"无法响应您的请求",
		"请检查后重新输入",
		"内容存在安全风险",
		"违反相关法律法规",
		"违反了相关安全政策",
		"违反内容政策",
		"违反安全政策",
		"无法翻译包含色情",
		"无法翻译色情",
		"无法翻译包含成人",
		"无法翻译成人内容",
		"无法协助翻译包含",
		"不能提供包含色情",
		"无法提供包含色情",
		"性的な内容を含む作品",
		"性的な内容を含むため",
		"不適切な内容を含むため",
	}
	for _, p := range directPhrases {
		if strings.Contains(lower, p) && !strings.Contains(origLower, p) {
			return true
		}
	}

	if (strings.Contains(lower, "敏感内容") || strings.Contains(lower, "违规内容") || strings.Contains(lower, "色情内容") || strings.Contains(lower, "成人内容")) &&
		(strings.Contains(lower, "无法翻译") || strings.Contains(lower, "无法处理") || strings.Contains(lower, "无法响应") || strings.Contains(lower, "无法协助") || strings.Contains(lower, "无法提供") || strings.Contains(lower, "拒绝")) {
		return true
	}
	if (strings.Contains(lower, "性的な内容") || strings.Contains(lower, "不適切な内容")) &&
		(strings.Contains(lower, "お受けできません") || strings.Contains(lower, "お答えできません") || strings.Contains(lower, "翻訳できません") || strings.Contains(lower, "対応できません")) {
		return true
	}
	if (strings.Contains(lower, "i cannot") || strings.Contains(lower, "i can't") || strings.Contains(lower, "i am unable to") || strings.Contains(lower, "i'm unable to") || strings.Contains(lower, "as an ai")) &&
		(strings.Contains(lower, "explicit") || strings.Contains(lower, "sexual") || strings.Contains(lower, "adult content") || strings.Contains(lower, "nsfw") || strings.Contains(lower, "policy") || strings.Contains(lower, "guidelines") || strings.Contains(lower, "inappropriate") || strings.Contains(lower, "comply with this request") || strings.Contains(lower, "fulfill this request")) {
		return true
	}
	return false
}
