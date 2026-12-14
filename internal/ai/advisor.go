package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/jav"
)

// ErrDisabled is returned when the AI advisor is disabled or missing credentials.
var ErrDisabled = errors.New("ai: advisor disabled")

const systemPrompt = "你是一个文件元数据整理工具的分类组件。用户在整理本地媒体文件的文件名，" +
	"你的工作只是做字段提取和判断，属于文件管理任务。" +
	"不要复述、扩写或评价文件名内容，只按要求输出 JSON，不要输出任何其他文字。" +
	`如果无法判断，输出 {"ok": false}。`

// Advisor provides optional OpenAI-compatible filename classification and extraction.
type Advisor struct {
	baseURL    string
	apiKey     string
	model      string
	assistJav  bool
	enabled    bool
	httpClient *http.Client
	calls      atomic.Int64
	failures   atomic.Int64
}

// NewAdvisor constructs an Advisor directly from endpoint parameters.
func NewAdvisor(baseURL, apiKey, model string, timeout time.Duration) *Advisor {
	base := normalizeBaseURL(baseURL)
	key := strings.TrimSpace(apiKey)
	mdl := strings.TrimSpace(model)
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	return &Advisor{
		baseURL:    base,
		apiKey:     key,
		model:      mdl,
		enabled:    base != "" && key != "" && mdl != "",
		httpClient: &http.Client{Timeout: timeout},
	}
}

func normalizeBaseURL(raw string) string {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	if base == "" {
		return ""
	}
	const suffix = "/chat/completions"
	for strings.HasSuffix(strings.ToLower(base), suffix) {
		base = strings.TrimRight(base[:len(base)-len(suffix)], "/")
	}
	return base
}

func (a *Advisor) sanitizeText(s string) string {
	if a != nil && a.apiKey != "" {
		s = strings.ReplaceAll(s, a.apiKey, "***")
	}
	return s
}

func (a *Advisor) wrapErr(prefix string, err error) error {
	if err == nil {
		return nil
	}
	if a != nil && a.apiKey != "" && strings.Contains(err.Error(), a.apiKey) {
		return fmt.Errorf("%s: %s", prefix, a.sanitizeText(err.Error()))
	}
	return fmt.Errorf("%s: %w", prefix, err)
}

func stripMarkdownJSONFence(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "```") {
		if fenceStart := strings.Index(s, "```"); fenceStart >= 0 {
			if fenceEnd := strings.LastIndex(s, "```"); fenceEnd > fenceStart+3 {
				s = strings.TrimSpace(s[fenceStart : fenceEnd+3])
			}
		}
	}
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 && !strings.Contains(s[:nl], "{") {
			s = s[nl+1:]
		} else {
			s = strings.TrimPrefix(s, "```")
			if len(s) >= 4 && strings.EqualFold(s[:4], "json") {
				s = s[4:]
			}
		}
		s = strings.TrimSpace(s)
		if strings.HasSuffix(s, "```") {
			s = strings.TrimSpace(strings.TrimSuffix(s, "```"))
		}
	}
	return s
}

func sanitizeFilenameText(s string, replaceWithSpace bool) string {
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := false
	for _, r := range s {
		isIllegal := r < 0x20 || r == 0x7f
		if !isIllegal {
			switch r {
			case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
				isIllegal = true
			}
		}
		if isIllegal {
			if replaceWithSpace && !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		if unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	return strings.Trim(strings.TrimSpace(b.String()), ".")
}

// NewAdvisorFromConfig constructs an Advisor from AiConfig.
func NewAdvisorFromConfig(cfg config.AiConfig, timeout ...time.Duration) *Advisor {
	t := 20 * time.Second
	if len(timeout) > 0 && timeout[0] > 0 {
		t = timeout[0]
	}
	adv := NewAdvisor(cfg.BaseURL, cfg.APIKey, cfg.Model, t)
	adv.assistJav = cfg.AssistJavNumber
	adv.enabled = cfg.Enabled && adv.baseURL != "" && adv.apiKey != "" && adv.model != ""
	return adv
}

// Enabled reports whether the advisor is enabled and configured with base URL, API key, and model.
func (a *Advisor) Enabled() bool {
	return a != nil && a.enabled && a.baseURL != "" && a.apiKey != "" && a.model != ""
}

// AssistJavEnabled reports whether AI-assisted JAV number guessing is enabled.
func (a *Advisor) AssistJavEnabled() bool {
	return a.Enabled() && a.assistJav
}

// Calls returns the total number of chat completion requests attempted.
func (a *Advisor) Calls() int {
	if a == nil {
		return 0
	}
	return int(a.calls.Load())
}

// Failures returns the total number of failed or rejected AI calls.
func (a *Advisor) Failures() int {
	if a == nil {
		return 0
	}
	return int(a.failures.Load())
}

type chatRequest struct {
	Model          string        `json:"model"`
	Temperature    float64       `json:"temperature"`
	MaxTokens      int           `json:"max_tokens"`
	Messages       []chatMessage `json:"messages"`
	ResponseFormat struct {
		Type string `json:"type"`
	} `json:"response_format"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

func (a *Advisor) chatJSON(ctx context.Context, userPrompt string, dst any) error {
	if !a.Enabled() {
		return ErrDisabled
	}

	reqBody := chatRequest{
		Model:       a.model,
		Temperature: 0,
		MaxTokens:   300,
		Messages: []chatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: userPrompt},
		},
	}
	reqBody.ResponseFormat.Type = "json_object"

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return a.wrapErr("ai marshal request failed", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return a.wrapErr("ai build request failed", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.apiKey)

	a.calls.Add(1)
	resp, err := a.httpClient.Do(req)
	if err != nil {
		a.failures.Add(1)
		return a.wrapErr("ai request failed", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		a.failures.Add(1)
		return a.wrapErr("ai read body failed", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		a.failures.Add(1)
		return fmt.Errorf("ai HTTP %d", resp.StatusCode)
	}

	var parsed chatResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		a.failures.Add(1)
		return a.wrapErr("ai invalid response json", err)
	}
	if len(parsed.Choices) == 0 {
		a.failures.Add(1)
		return errors.New("ai empty choices")
	}

	content := stripMarkdownJSONFence(parsed.Choices[0].Message.Content)
	if content == "" {
		a.failures.Add(1)
		return errors.New("ai empty message content")
	}

	// Check {"ok": false} before or alongside target fields.
	var probe struct {
		OK *bool `json:"ok"`
	}
	if err := json.Unmarshal([]byte(content), &probe); err != nil {
		a.failures.Add(1)
		return a.wrapErr("ai invalid content json", err)
	}
	if probe.OK != nil && !*probe.OK {
		a.failures.Add(1)
		return errors.New("ai declined to answer")
	}
	if err := json.Unmarshal([]byte(content), dst); err != nil {
		a.failures.Add(1)
		return a.wrapErr("ai content field mismatch", err)
	}
	return nil
}

// PickMainIndex asks the AI to select the main feature video index when file sizes are ambiguous.
func (a *Advisor) PickMainIndex(ctx context.Context, candidates []cleaner.VideoCandidate) (int, error) {
	if !a.Enabled() {
		return -1, ErrDisabled
	}
	if len(candidates) == 0 {
		return -1, errors.New("ai: empty candidates")
	}

	type item struct {
		Index  int    `json:"index"`
		Name   string `json:"name"`
		SizeMB int64  `json:"size_mb"`
	}
	listing := make([]item, len(candidates))
	for i, c := range candidates {
		listing[i] = item{
			Index:  i,
			Name:   c.Name,
			SizeMB: c.Size / (1024 * 1024),
		}
	}
	listingJSON, err := json.Marshal(listing)
	if err != nil {
		return -1, err
	}

	prompt := fmt.Sprintf(
		"下面是同一个资源包里的多个视频文件，其中只有一个是正片，其余可能是广告、预告或引流视频。结合文件名语义和大小判断哪个是正片。\n文件列表：%s\n只输出 JSON：{\"ok\": true, \"index\": 正片的index数字}。",
		string(listingJSON),
	)

	var out struct {
		Index *int `json:"index"`
	}
	if err := a.chatJSON(ctx, prompt, &out); err != nil {
		return -1, err
	}
	if out.Index == nil || *out.Index < 0 || *out.Index >= len(candidates) {
		a.failures.Add(1)
		return -1, errors.New("ai returned out-of-range index")
	}
	return *out.Index, nil
}

// RefineTitle asks the AI to extract a clean title when rule-based cleaning leaves a weak title.
func (a *Advisor) RefineTitle(ctx context.Context, originalNames []string, ruleTitle string) (string, error) {
	if !a.Enabled() {
		return "", ErrDisabled
	}
	namesJSON, err := json.Marshal(originalNames)
	if err != nil {
		return "", err
	}

	prompt := fmt.Sprintf(
		"下面是同一个媒体资源的原始文件名列表和规则清洗出的标题。\n原始文件名：%s\n规则标题：%s\n请提取其中的主体关键词（人物名、系列名、主题），组成一个简洁标题，去掉网址、站点名、广告词和技术参数。只输出 JSON：{\"ok\": true, \"title\": \"标题\"}，标题不超过 40 个字。",
		string(namesJSON),
		ruleTitle,
	)

	var out struct {
		Title string `json:"title"`
	}
	if err := a.chatJSON(ctx, prompt, &out); err != nil {
		return "", err
	}
	rawTitle := strings.TrimSpace(out.Title)
	rawLower := strings.ToLower(rawTitle)
	if strings.Contains(rawLower, "http") || strings.Contains(rawLower, ".com") {
		a.failures.Add(1)
		return "", errors.New("ai returned invalid refined title")
	}
	title := sanitizeFilenameText(rawTitle, true)
	lower := strings.ToLower(title)
	if title == "" || len([]rune(title)) > 60 || strings.Contains(lower, "http") || strings.Contains(lower, ".com") {
		a.failures.Add(1)
		return "", errors.New("ai returned invalid refined title")
	}
	return title, nil
}

// GuessJavNumber asks the AI to infer a JAV catalog number from noisy filenames when regex parsing fails.
func (a *Advisor) GuessJavNumber(ctx context.Context, names []string) (string, error) {
	if !a.Enabled() {
		return "", ErrDisabled
	}
	namesJSON, err := json.Marshal(names)
	if err != nil {
		return "", err
	}

	prompt := fmt.Sprintf(
		"下面是媒体资源的文件名列表。请判断它是否对应日本影视标准番号（例如 SSIS-001、ABP-123、FC2-PPV-1234567、HEYZO-1234、010123_001 等）。如果能确定番号，只输出 JSON：{\"ok\": true, \"number\": \"规范番号\"}；如果不是日区作品或无法确定，只输出 {\"ok\": false}。\n文件名：%s",
		string(namesJSON),
	)

	var out struct {
		Number string `json:"number"`
	}
	if err := a.chatJSON(ctx, prompt, &out); err != nil {
		return "", err
	}

	rawNum := strings.TrimSpace(out.Number)
	rawLower := strings.ToLower(rawNum)
	if strings.Contains(rawLower, "http") || strings.Contains(rawLower, ".com") {
		a.failures.Add(1)
		return "", errors.New("ai returned invalid jav number")
	}
	num := strings.Trim(sanitizeFilenameText(rawNum, false), ".- ")
	lower := strings.ToLower(num)
	if num == "" || len([]rune(num)) > 32 ||
		strings.ContainsAny(num, " \t\r\n/\\:*?\"<>|") ||
		strings.Contains(lower, "http") || strings.Contains(lower, ".com") ||
		!containsDigit(num) {
		a.failures.Add(1)
		return "", errors.New("ai returned invalid jav number")
	}

	if parsed := jav.ParseName(num); parsed.IsJAV && parsed.Number != "" {
		return parsed.Number, nil
	}
	return strings.ToUpper(num), nil
}

// CategoryOption describes an enabled category candidate for AI classification fallback.
type CategoryOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Hint string `json:"hint,omitempty"`
}

// ClassifyCategory asks the AI to select the best matching category ID from enabled candidates,
// or decline when filenames do not match any category confidently.
func (a *Advisor) ClassifyCategory(ctx context.Context, names []string, categories []CategoryOption) (string, error) {
	if !a.Enabled() {
		return "", ErrDisabled
	}
	if len(names) == 0 {
		return "", errors.New("ai: empty filenames")
	}

	allowed := make(map[string]string, len(categories))
	cleanedCats := make([]CategoryOption, 0, len(categories))
	for _, cat := range categories {
		id := strings.TrimSpace(cat.ID)
		if id == "" {
			continue
		}
		key := strings.ToLower(id)
		if _, dup := allowed[key]; dup {
			continue
		}
		allowed[key] = id
		cleanedCats = append(cleanedCats, CategoryOption{
			ID:   id,
			Name: strings.TrimSpace(cat.Name),
			Hint: strings.TrimSpace(cat.Hint),
		})
	}
	if len(cleanedCats) == 0 {
		return "", errors.New("ai: empty categories")
	}

	namesJSON, err := json.Marshal(names)
	if err != nil {
		return "", err
	}
	catsJSON, err := json.Marshal(cleanedCats)
	if err != nil {
		return "", err
	}

	prompt := fmt.Sprintf(
		"下面是媒体资源的文件名列表与当前启用的分类列表。请根据文件名特征判断它最归属哪一个分类，只输出 JSON：{\"ok\": true, \"category_id\": \"分类id\"}；如果无法判断或均不符合，只输出 {\"ok\": false}。\n文件名：%s\n可选分类：%s",
		string(namesJSON),
		string(catsJSON),
	)

	var out struct {
		CategoryID string `json:"category_id"`
	}
	if err := a.chatJSON(ctx, prompt, &out); err != nil {
		return "", err
	}

	matchedID, ok := allowed[strings.ToLower(strings.TrimSpace(out.CategoryID))]
	if !ok {
		a.failures.Add(1)
		return "", fmt.Errorf("ai returned invalid category_id %q", a.sanitizeText(out.CategoryID))
	}
	return matchedID, nil
}

func containsDigit(s string) bool {
	for _, r := range s {
		if unicode.IsDigit(r) {
			return true
		}
	}
	return false
}
