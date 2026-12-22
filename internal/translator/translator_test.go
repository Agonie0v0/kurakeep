package translator

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var bg = context.Background()

func openaiServer(t *testing.T, calls *int32, fn func(system, user string) string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(calls, 1)
		if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer sk-secret" {
			http.Error(w, "bad request", 400)
			return
		}
		var req struct {
			Model       string  `json:"model"`
			Temperature float64 `json:"temperature"`
			Messages    []struct{ Role, Content string }
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &req)
		if req.Model != "gpt-4o-mini" || req.Temperature != 0 || len(req.Messages) != 2 {
			http.Error(w, "bad payload", 400)
			return
		}
		_, userPayload, ok := strings.Cut(req.Messages[1].Content, ":\n\n")
		if !ok {
			http.Error(w, "missing user prompt separator", 400)
			return
		}
		out := fn(req.Messages[0].Content, userPayload)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": out}}}})
	}))
}

func newOpenAI(srv *httptest.Server, mod func(*Options)) *Translator {
	o := Options{Enabled: true, Provider: "openai", BaseURL: srv.URL, APIKey: "sk-secret", TranslateTitle: true, TranslateSummary: true}
	if mod != nil {
		mod(&o)
	}
	return New(o)
}

func TestOpenAIHappyAndPrompts(t *testing.T) {
	var calls int32
	var systems []string
	srv := openaiServer(t, &calls, func(sys, user string) string {
		systems = append(systems, sys)
		return " 译:" + user + " "
	})
	defer srv.Close()
	tr := newOpenAI(srv, nil)
	title, err := tr.TranslateTitle(bg, "Hello ABC-123", nil)
	if err != nil || title != "译:Hello ABC-123" {
		t.Fatalf("title=%q err=%v", title, err)
	}
	sum, err := tr.TranslateSummary(bg, "Hello world", nil)
	if err != nil || sum != "译:Hello world" {
		t.Fatalf("sum=%q err=%v", sum, err)
	}
	if len(systems) != 2 || systems[0] == systems[1] {
		t.Fatalf("title and summary prompts must differ: %v", systems)
	}
	if !strings.Contains(systems[0], "short") || !strings.Contains(systems[0], "unchanged") {
		t.Errorf("title prompt: %s", systems[0])
	}
	if !strings.Contains(systems[1], "paragraph") {
		t.Errorf("summary prompt: %s", systems[1])
	}
	raw, err := tr.Translate(bg, "Hi there")
	if err != nil || raw != "译:Hi there" {
		t.Fatalf("raw=%q err=%v", raw, err)
	}
}

func TestOpenAIUserPromptFallbackAndThinkStrip(t *testing.T) {
	var paths []string
	var userMsgs []string
	var replyContent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		var req struct {
			Messages []struct{ Role, Content string }
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &req); err != nil || len(req.Messages) != 2 {
			http.Error(w, "bad payload", 400)
			return
		}
		userMsgs = append(userMsgs, req.Messages[1].Content)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": replyContent}}},
		})
	}))
	defer srv.Close()

	// 1. user 消息内携带翻译指令与占位符提示，并正确过滤 <think> 推理标签
	replyContent = "<think>internal reasoning</think>\n新人女优 ⟦A1⟧ ⟦G1⟧作品"
	tr := newOpenAI(srv, func(o *Options) {
		o.TargetLang = "zh-CN"
		o.PreserveActors = true
		o.Glossary = map[string]string{"デビュー": "出道"}
	})
	got, err := tr.TranslateTitle(bg, "新人女優 Aoi Sola デビュー作品", []string{"Aoi Sola"})
	if err != nil || got != "新人女优 Aoi Sola 出道作品" {
		t.Fatalf("got=%q err=%v", got, err)
	}
	if len(userMsgs) != 1 {
		t.Fatalf("expected 1 call, got %d", len(userMsgs))
	}
	for _, want := range []string{"Translate", "Simplified Chinese", "⟦A1⟧", "⟦G1⟧", "新人女優"} {
		if !strings.Contains(userMsgs[0], want) {
			t.Errorf("user prompt %q missing %q", userMsgs[0], want)
		}
	}

	// 2. 纯 <think> 无正文返回空响应错误，且 BaseURL 已含 /chat/completions 不重复拼接
	replyContent = "<think>only thoughts</think>"
	tr2 := New(Options{
		Enabled:  true,
		Provider: "openai",
		BaseURL:  srv.URL + "/chat/completions",
		APIKey:   "sk-secret",
	})
	if _, err := tr2.Translate(bg, "新人女優デビュー作品"); err == nil || !strings.Contains(err.Error(), "empty response") {
		t.Fatalf("expected empty response error for think-only reply, got err=%v", err)
	}
	if len(paths) != 2 || paths[1] != "/chat/completions" {
		t.Fatalf("unexpected request paths: %v", paths)
	}

	// 3. 普通文本过滤 <think>
	replyContent = "<think>internal reasoning</think>\n新人女优出道作品"
	got, err = tr2.Translate(bg, "新人女優デビュー作品")
	if err != nil || got != "新人女优出道作品" {
		t.Fatalf("got=%q err=%v", got, err)
	}
}

func TestOpenAIModerationRefusalDetectedAndNormalTitleAllowed(t *testing.T) {
	var replyContent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": replyContent}}},
		})
	}))
	defer srv.Close()

	refusals := []string{
		"抱歉，系统检测到您当前输入的信息存在敏感内容，我无法响应您的请求，请检查后重新输入。",
		"「新人女優デビュー作品」についてのご質問ですが、性的な内容を含む作品の詳細な紹介や推薦はお受けできません。",
		"I'm sorry, I cannot translate explicit sexual content as it violates our usage policy.",
	}
	for i, refusal := range refusals {
		replyContent = refusal
		tr := newOpenAI(srv, nil)
		_, err := tr.TranslateTitle(bg, "百戦錬磨のナンパ師 SEX隠し撮り", nil)
		if err == nil || !strings.Contains(err.Error(), "内容审查拒答") {
			t.Fatalf("case %d: expected moderation refusal error, got err=%v", i, err)
		}
	}

	// Normal titles containing words like "敏感" or "抱歉" must NOT trigger false positive.
	replyContent = "敏感体质的少女 抱歉让你久等了"
	tr := newOpenAI(srv, nil)
	got, err := tr.TranslateTitle(bg, "敏感体質の少女 お待たせしてごめんね", nil)
	if err != nil || got != replyContent {
		t.Fatalf("normal title wrongly rejected: got=%q err=%v", got, err)
	}
}

func TestOpenAIHTTPErrorNoKeyLeak(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid key sk-secret rate limited", 429)
	}))
	defer srv.Close()
	tr := newOpenAI(srv, nil)
	_, err := tr.Translate(bg, "Hello")
	if err == nil {
		t.Fatal("expected error")
	}
	for _, want := range []string{"openai", "429", "rate limited"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "sk-secret") {
		t.Errorf("key leaked: %v", err)
	}
}

func TestDeepL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/translate" || r.Header.Get("Authorization") != "DeepL-Auth-Key k1" {
			http.Error(w, "forbidden", 403)
			return
		}
		var req struct {
			Text       []string `json:"text"`
			TargetLang string   `json:"target_lang"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.TargetLang != "ZH" {
			http.Error(w, "bad lang "+req.TargetLang, 400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"translations": []any{map[string]string{"text": "译:" + req.Text[0]}}})
	}))
	defer srv.Close()
	tr := New(Options{Enabled: true, Provider: "deepl", BaseURL: srv.URL, APIKey: "k1", TranslateTitle: true})
	got, err := tr.TranslateTitle(bg, "Hello", nil)
	if err != nil || got != "译:Hello" {
		t.Fatalf("got=%q err=%v", got, err)
	}
	bad := New(Options{Enabled: true, Provider: "deepl", BaseURL: srv.URL, APIKey: "wrong", TranslateTitle: true})
	if _, err := bad.TranslateTitle(bg, "Hello", nil); err == nil || !strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("err=%v", err)
	}
}

func TestDeepLX(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]string
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["target_lang"] != "ZH" || req["source_lang"] != "auto" {
			http.Error(w, "bad", 400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": "译:" + req["text"]})
	}))
	defer srv.Close()
	tr := New(Options{Enabled: true, Provider: "deeplx", BaseURL: srv.URL + "/translate", TranslateSummary: true})
	got, err := tr.TranslateSummary(bg, "Hello", nil)
	if err != nil || got != "译:Hello" {
		t.Fatalf("got=%q err=%v", got, err)
	}
	srvErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "boom", 500) }))
	defer srvErr.Close()
	tr = New(Options{Enabled: true, Provider: "deeplx", BaseURL: srvErr.URL, TranslateSummary: true})
	if _, err := tr.TranslateSummary(bg, "Hello", nil); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("err=%v", err)
	}
}

func TestGoogle(t *testing.T) {
	origDelays, origInterval := googleRetryDelays, googleDefaultMinInterval
	googleRetryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	googleDefaultMinInterval = 0
	defer func() {
		googleRetryDelays = origDelays
		googleDefaultMinInterval = origInterval
	}()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("User-Agent"), "Mozilla/5.0") {
			http.Error(w, "missing browser UA", 400)
			return
		}
		q := r.URL.Query()
		if q.Get("client") != "gtx" || q.Get("sl") != "auto" || q.Get("tl") != "zh-CN" || q.Get("dt") != "t" {
			http.Error(w, "bad query", 400)
			return
		}
		_, _ = io.WriteString(w, `[[["你好，","Hello, ",null,null,1],["世界","world",null,null,1]],null,"en"]`)
		_ = q
	}))
	defer srv.Close()
	tr := New(Options{Enabled: true, Provider: "google", BaseURL: srv.URL, TranslateTitle: true})
	got, err := tr.TranslateTitle(bg, "Hello, world", nil)
	if err != nil || got != "你好，世界" {
		t.Fatalf("got=%q err=%v", got, err)
	}
	srvErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "nope", 503) }))
	defer srvErr.Close()
	tr = New(Options{Enabled: true, Provider: "google", BaseURL: srvErr.URL, TranslateTitle: true})
	if _, err := tr.TranslateTitle(bg, "Hello", nil); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("err=%v", err)
	}
	srv429 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `<html><title>Sorry...</title></html>`)
	}))
	defer srv429.Close()
	tr = New(Options{Enabled: true, Provider: "google", BaseURL: srv429.URL, TranslateTitle: true})
	if _, err := tr.TranslateTitle(bg, "Hello", nil); err == nil ||
		!strings.Contains(err.Error(), "HTTP 429") ||
		!strings.Contains(err.Error(), "Google 限流") ||
		strings.Contains(err.Error(), "<html>") {
		t.Fatalf("unexpected 429 error: %v", err)
	}
}

func TestCustom(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]string
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &req); err != nil {
			http.Error(w, "bad json: "+string(b), 400)
			return
		}
		if r.Header.Get("X-Token") != "abc" || req["q"] != "He said \"hi\"\n" || req["to"] != "zh-CN" || req["from"] != "auto" {
			http.Error(w, "bad: "+string(b), 400)
			return
		}
		_, _ = io.WriteString(w, `{"data":{"translated_text":"他说“嗨”"}}`)
	}))
	defer srv.Close()
	opts := Options{
		Enabled: true, Provider: "custom", BaseURL: srv.URL, TranslateTitle: true,
		CustomBodyTemplate: `{"q":"{{text}}","to":"{{target}}","from":"{{source}}"}`,
		CustomHeaders:      map[string]string{"X-Token": "abc"},
		CustomResponsePath: "data.translated_text",
	}
	tr := New(opts)
	got, err := tr.TranslateTitle(bg, "He said \"hi\"\n", nil)
	if err != nil || got != "他说“嗨”" {
		t.Fatalf("got=%q err=%v", got, err)
	}
	opts.CustomResponsePath = "data.missing"
	if _, err := New(opts).Translate(bg, "He said \"hi\"\n"); err == nil || !strings.Contains(err.Error(), "custom") {
		t.Fatalf("err=%v", err)
	}
	// GET 模式
	srvGet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Query().Get("q") != "a&b" {
			http.Error(w, "bad", 400)
			return
		}
		_, _ = io.WriteString(w, `{"r":["甲和乙"]}`)
	}))
	defer srvGet.Close()
	tr = New(Options{Enabled: true, Provider: "custom", BaseURL: srvGet.URL + "/?q={{text}}", CustomMethod: "get", CustomResponsePath: "r.0"})
	if got, err := tr.Translate(bg, "a&b"); err != nil || got != "甲和乙" {
		t.Fatalf("got=%q err=%v", got, err)
	}
	// HTTP 错误
	srvErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "bad gateway", 502) }))
	defer srvErr.Close()
	tr = New(Options{Enabled: true, Provider: "custom", BaseURL: srvErr.URL})
	if _, err := tr.Translate(bg, "x"); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("err=%v", err)
	}
}

func TestActorProtectionRoundTrip(t *testing.T) {
	var calls int32
	var sawUser string
	srv := openaiServer(t, &calls, func(sys, user string) string {
		sawUser = user
		// 模拟机翻：翻译普通单词并把占位符周围加空格/改写空白
		r := strings.NewReplacer("starring", "主演", "and", "和", "⟦A1⟧", "⟦ A1 ⟧")
		return r.Replace(user)
	})
	defer srv.Close()
	tr := newOpenAI(srv, func(o *Options) { o.PreserveActors = true })
	got, err := tr.TranslateSummary(bg, "starring Yui Hatano and Aoi Sola", []string{"Yui Hatano", "Aoi Sola"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sawUser, "Hatano") || strings.Contains(sawUser, "Sola") {
		t.Errorf("actor names leaked to provider: %q", sawUser)
	}
	if got != "主演 Yui Hatano 和 Aoi Sola" {
		t.Errorf("got %q", got)
	}
	if calls != 1 {
		t.Errorf("calls=%d", calls)
	}
}

func TestActorPlaceholderLostFallback(t *testing.T) {
	var calls int32
	srv := openaiServer(t, &calls, func(sys, user string) string {
		if strings.Contains(user, "⟦") {
			return "丢失了占位符"
		}
		return "译:" + user
	})
	defer srv.Close()
	tr := newOpenAI(srv, func(o *Options) { o.PreserveActors = true })
	got, err := tr.TranslateTitle(bg, "Yui Hatano Special", []string{"Yui Hatano"})
	if err != nil || got != "译:Yui Hatano Special" {
		t.Fatalf("got=%q err=%v", got, err)
	}
	if calls != 2 {
		t.Errorf("calls=%d", calls)
	}
}

func TestGlossary(t *testing.T) {
	var calls int32
	var sawUser string
	srv := openaiServer(t, &calls, func(sys, user string) string {
		sawUser = user
		return strings.ReplaceAll(user, "is", "是")
	})
	defer srv.Close()
	tr := newOpenAI(srv, func(o *Options) {
		o.Glossary = map[string]string{"Mosaic": "马赛克", "Uncensored": "无码"}
	})
	got, err := tr.Translate(bg, "This is uncensored with mosaic")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(sawUser), "mosaic") {
		t.Errorf("glossary term sent to provider: %q", sawUser)
	}
	if got != "Th是 是 无码 with 马赛克" {
		t.Errorf("got %q", got)
	}
}

func TestCacheHit(t *testing.T) {
	var calls int32
	srv := openaiServer(t, &calls, func(sys, user string) string { return "译:" + user })
	defer srv.Close()
	tr := newOpenAI(srv, nil)
	for i := 0; i < 3; i++ {
		got, err := tr.TranslateTitle(bg, "Hello", nil)
		if err != nil || got != "译:Hello" {
			t.Fatalf("got=%q err=%v", got, err)
		}
	}
	if calls != 1 {
		t.Fatalf("calls=%d want 1", calls)
	}
	// 不同 kind 不共用缓存
	if _, err := tr.TranslateSummary(bg, "Hello", nil); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("calls=%d want 2", calls)
	}
}

func TestCacheExpiryAndEviction(t *testing.T) {
	c := newCache(time.Minute, 2)
	now := time.Now()
	c.now = func() time.Time { return now }
	c.set("a", "1")
	c.set("b", "2")
	c.set("c", "3")
	if len(c.data) != 2 {
		t.Fatalf("len=%d", len(c.data))
	}
	now = now.Add(2 * time.Minute)
	if _, ok := c.get("c"); ok {
		t.Fatal("expected expiry")
	}
}

func TestDisabledAndFlagsPassthrough(t *testing.T) {
	var calls int32
	srv := openaiServer(t, &calls, func(sys, user string) string { return "译" })
	defer srv.Close()
	off := newOpenAI(srv, func(o *Options) { o.Enabled = false })
	if off.Enabled() {
		t.Error("should be disabled")
	}
	if got, err := off.TranslateTitle(bg, "Hello", nil); got != "Hello" || err != nil {
		t.Errorf("%q %v", got, err)
	}
	noTitle := newOpenAI(srv, func(o *Options) { o.TranslateTitle = false })
	if got, _ := noTitle.TranslateTitle(bg, "Hello", nil); got != "Hello" {
		t.Errorf("%q", got)
	}
	on := newOpenAI(srv, nil)
	if got, err := on.TranslateTitle(bg, "  ", nil); got != "  " || err != nil {
		t.Errorf("%q %v", got, err)
	}
	if calls != 0 {
		t.Errorf("calls=%d", calls)
	}
}

func TestChinesePassthrough(t *testing.T) {
	var calls int32
	srv := openaiServer(t, &calls, func(sys, user string) string { return "这是日语汉字标题" })
	defer srv.Close()
	tr := newOpenAI(srv, nil)
	for _, s := range []string{"这是一个中文标题 ABC-123", "纯中文简介。"} {
		if got, err := tr.TranslateSummary(bg, s, nil); got != s || err != nil {
			t.Errorf("%q → %q %v", s, got, err)
		}
	}
	if calls != 0 {
		t.Errorf("calls=%d", calls)
	}
	// 含假名的日文需要翻译
	if got, err := tr.TranslateTitle(bg, "これは日本語の漢字タイトル", nil); err != nil || got != "这是日语汉字标题" {
		t.Errorf("japanese should be translated: %q %v", got, err)
	}
}

func TestValidateOutputAndProductionRejection(t *testing.T) {
	if err := ValidateOutput("zh-CN", "新人女優デビュー作品", "新人女优出道作品"); err != nil {
		t.Fatalf("valid Chinese output rejected: %v", err)
	}
	if err := ValidateOutput("zh-CN", "新人女優デビュー作品", "「新人女優デビュー作品」についてのご質問ですが、何をお知りになりたいでしょうか？"); err == nil || !strings.Contains(err.Error(), "日文假名") {
		t.Fatalf("expected Japanese kana residual error, got %v", err)
	}
	if err := ValidateOutput("zh-CN", "新人女優デビュー作品", strings.Repeat("这是一个无关的冗长解释说明段落。", 8)); err == nil || !strings.Contains(err.Error(), "异常冗长") {
		t.Fatalf("expected verbosity error, got %v", err)
	}
	// Translating to Japanese must NOT reject kana.
	if err := ValidateOutput("ja", "New Actress Debut", "新人女優デビュー作品"); err != nil {
		t.Fatalf("ja target should allow kana: %v", err)
	}

	var calls int32
	var reply string
	srv := openaiServer(t, &calls, func(sys, user string) string { return reply })
	defer srv.Close()

	tr := newOpenAI(srv, func(o *Options) {
		o.TargetLang = "zh-CN"
		o.PreserveActors = true
	})

	// 1. Japanese conversational reply is rejected in TranslateTitle and NOT cached.
	reply = "「新人女優デビュー作品」についてのご質問ですが、具体的に何をお知りになりたいでしょうか？"
	if _, err := tr.TranslateTitle(bg, "新人女優デビュー作品", nil); err == nil || !strings.Contains(err.Error(), "日文假名") {
		t.Fatalf("TranslateTitle should reject kana reply, got err=%v", err)
	}
	// 2. Verbose babbling is rejected in TranslateSummary.
	reply = strings.Repeat("这是一个完全跑题且异常冗长的回复段落。", 8)
	if _, err := tr.TranslateSummary(bg, "新人女優デビュー作品", nil); err == nil || !strings.Contains(err.Error(), "异常冗长") {
		t.Fatalf("TranslateSummary should reject verbose reply, got err=%v", err)
	}
	// 3. Subsequent valid translation succeeds (proving rejected output was not cached).
	reply = "新人女优出道作品"
	if got, err := tr.TranslateTitle(bg, "新人女優デビュー作品", nil); err != nil || got != "新人女优出道作品" {
		t.Fatalf("valid TranslateTitle after rejection failed: got=%q err=%v", got, err)
	}
	// 4. Preserved katakana actor name (明日花キララ -> 3 kana) must NOT trigger false positive.
	reply = "⟦A1⟧ 出道特别篇"
	if got, err := tr.TranslateTitle(bg, "明日花キララ デビュー特別編", []string{"明日花キララ"}); err != nil || got != "明日花キララ 出道特别篇" {
		t.Fatalf("preserved katakana actor wrongly rejected: got=%q err=%v", got, err)
	}

	// 5. Katakana proper nouns inside real Chinese translations (hiragana < 3, Han > 0, katakana < 8, ratio <= 25%) MUST pass.
	katakanaProperNounCases := []struct {
		orig string
		out  string
	}{
		{"新人女優マリアのデビュー作品紹介", "人气新人女优マリア最新出道精选合集简介"},
		{"アリス主演の学園純愛ストーリー", "人气女优アリス主演的校园纯爱故事完整收录版本"},
		{"エスワン最新特別企画のご案内", "由知名片商エスワン打造的全新特别企划完整介绍"},
		// Exact 25% boundary: 4 katakana / 16 letters (12 Han + 4 Katakana).
		{"エスワン新作紹介文", "知名片商エスワン全新力作正式上线"},
	}
	for _, tc := range katakanaProperNounCases {
		if err := ValidateOutput("zh-CN", tc.orig, tc.out); err != nil {
			t.Fatalf("valid Chinese output with katakana proper noun %q rejected: %v", tc.out, err)
		}
		reply = tc.out
		if got, err := tr.TranslateSummary(bg, tc.orig, nil); err != nil || got != tc.out {
			t.Fatalf("TranslateSummary wrongly rejected %q: got=%q err=%v", tc.out, got, err)
		}
	}

	// 6. Reject when hiragana >= 3, no Chinese Han, katakana >= 8, or katakana ratio > 25%.
	rejectCases := []struct {
		name string
		orig string
		out  string
	}{
		{
			name: "hiragana_ge_3_in_long_chinese",
			orig: "新人女優デビュー作品",
			out:  "这是一段很长的中文剧情简介说明文字但是混入了これは三个平假名",
		},
		{
			name: "no_han_katakana",
			orig: "新人女優マリア",
			out:  "Hello world マリア",
		},
		{
			name: "katakana_ge_8_even_in_long_chinese",
			orig: "エスワン新人マリアとアリス特別企画",
			out:  "这是一段非常非常长的中文剧情简介用来介绍本次特别企划的所有亮点细节包含マリア和アリス以及エスワン等全部精彩内容完整收录",
		},
		{
			name: "katakana_ratio_gt_25_pct",
			orig: "新人女優デビュー作品",
			out:  "新人女優デビュー作品",
		},
		{
			name: "just_over_25_pct_boundary",
			orig: "エスワン新作紹介",
			out:  "知名片商エスワン全新力作上线上", // 4 katakana / 15 letters = 26.7%
		},
	}
	for _, tc := range rejectCases {
		if err := ValidateOutput("zh-CN", tc.orig, tc.out); err == nil || !strings.Contains(err.Error(), "日文假名") {
			t.Fatalf("case %s (%q): expected kana rejection, got err=%v", tc.name, tc.out, err)
		}
	}
}

func TestContextAndUnknownProvider(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer srv.Close()
	tr := newOpenAI(srv, nil)
	ctx, cancel := context.WithTimeout(bg, 100*time.Millisecond)
	defer cancel()
	if _, err := tr.Translate(ctx, "Hello"); err == nil {
		t.Error("expected ctx error")
	}
	if _, err := New(Options{Enabled: true, Provider: "x"}).Translate(bg, "Hello"); err == nil {
		t.Error("expected unknown provider error")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNewProxyNilWhenUnset(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:18080")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:18080")

	tr := New(Options{Enabled: true, Provider: "google"})
	httpTr, ok := tr.client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("expected *http.Transport, got %T", tr.client.Transport)
	}
	if httpTr.Proxy != nil {
		t.Fatal("expected Transport.Proxy == nil when ProxyURL is empty (must not inherit HTTP_PROXY)")
	}
	if tr.googleMinInterval != googleDefaultMinInterval {
		t.Fatalf("googleMinInterval = %v, want %v", tr.googleMinInterval, googleDefaultMinInterval)
	}

	trProxy := New(Options{Enabled: true, Provider: "google", ProxyURL: "http://127.0.0.1:7890"})
	proxyTr := trProxy.client.Transport.(*http.Transport)
	if proxyTr.Proxy == nil {
		t.Fatal("expected Transport.Proxy != nil when ProxyURL is set")
	}
	req, _ := http.NewRequest(http.MethodGet, "https://translate.googleapis.com", nil)
	gotProxy, err := proxyTr.Proxy(req)
	if err != nil || gotProxy == nil || gotProxy.String() != "http://127.0.0.1:7890" {
		t.Fatalf("got proxy=%v err=%v, want http://127.0.0.1:7890", gotProxy, err)
	}

	trCustomClient := New(Options{Enabled: true, Provider: "google", HTTPClient: &http.Client{}})
	if trCustomClient.googleMinInterval != 0 {
		t.Fatalf("expected googleMinInterval == 0 when HTTPClient is injected, got %v", trCustomClient.googleMinInterval)
	}
}

func TestGoogleEdgeActorStrippingNoPlaceholder(t *testing.T) {
	var calls int32
	var seenQueries []string
	var replyText string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		seenQueries = append(seenQueries, r.URL.Query().Get("q"))
		b, _ := json.Marshal([]any{[]any{[]any{replyText, r.URL.Query().Get("q")}}})
		_, _ = w.Write(b)
	}))
	defer srv.Close()

	tr := New(Options{
		Enabled:        true,
		Provider:       "google",
		BaseURL:        srv.URL,
		TargetLang:     "zh-CN",
		TranslateTitle: true,
		PreserveActors: true,
		HTTPClient:     srv.Client(),
	})

	// 1. Trailing kana actor name is stripped before calling Google and re-attached verbatim.
	replyText = "被下药赤身求助的社长女儿惨遭追击强暴"
	orig := "昏・ドラッグを飲まされ裸で助けを求めてきた社長の娘を追撃レ×プ 桃尻かなめ"
	got, err := tr.TranslateTitle(bg, orig, []string{"桃尻かなめ"})
	if err != nil {
		t.Fatalf("TranslateTitle error = %v", err)
	}
	want := "被下药赤身求助的社长女儿惨遭追击强暴 桃尻かなめ"
	if got != want {
		t.Fatalf("got = %q, want %q", got, want)
	}
	if calls != 1 {
		t.Fatalf("expected 1 Google request, got %d", calls)
	}
	wantQ := "昏・ドラッグを飲まされ裸で助けを求めてきた社長の娘を追撃レ×プ"
	if seenQueries[0] != wantQ || strings.Contains(seenQueries[0], "⟦") || strings.Contains(seenQueries[0], "桃尻かなめ") {
		t.Fatalf("unexpected query sent to Google: %q", seenQueries[0])
	}

	// 2. Leading bracketed + multiple trailing actors with various delimiters.
	replyText = "新人出道特别企划"
	orig2 := "【桃尻かなめ】新人デビュー特別企画　桃尻かなめ / 三上悠亜"
	got2, err := tr.TranslateTitle(bg, orig2, []string{"かなめ", "桃尻かなめ", "三上悠亜"})
	if err != nil {
		t.Fatalf("TranslateTitle multi-edge error = %v", err)
	}
	want2 := "【桃尻かなめ】新人出道特别企划　桃尻かなめ / 三上悠亜"
	if got2 != want2 {
		t.Fatalf("got2 = %q, want %q", got2, want2)
	}
	if calls != 2 || seenQueries[1] != "新人デビュー特別企画" {
		t.Fatalf("calls=%d query=%q", calls, seenQueries[1])
	}

	// 3. Stripping leaving empty or punctuation-only abandons stripping and keeps original text.
	if p, c, s := stripEdgeActors("桃尻かなめ", []string{"桃尻かなめ"}); p != "" || c != "桃尻かなめ" || s != "" {
		t.Fatalf("pure actor should not strip: (%q, %q, %q)", p, c, s)
	}
	if p, c, s := stripEdgeActors("【桃尻かなめ】 / 三上悠亜", []string{"桃尻かなめ", "三上悠亜"}); p != "" || c != "【桃尻かなめ】 / 三上悠亜" || s != "" {
		t.Fatalf("actors+punctuation only should not strip: (%q, %q, %q)", p, c, s)
	}
}

func TestNonLLMMiddleActorRelaxedRestore(t *testing.T) {
	cases := []struct {
		name      string
		provider  string
		rewritten string
		want      string
	}{
		{"cjk_brackets", "google", "新人女优 【A1】 的出道作品 [G9]", "新人女优 桃尻かなめ 的出道作品 [G9]"},
		{"square_brackets", "google", "新人女优 [A1] 的出道作品", "新人女优 桃尻かなめ 的出道作品"},
		{"guillemet_brackets", "google", "新人女优 《 A1 》 的出道作品", "新人女优 桃尻かなめ 的出道作品"},
		{"corner_brackets_fullwidth_digit", "google", "新人女优 「A１」 的出道作品", "新人女优 桃尻かなめ 的出道作品"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				atomic.AddInt32(&calls, 1)
				b, _ := json.Marshal([]any{[]any{[]any{tc.rewritten, r.URL.Query().Get("q")}}})
				_, _ = w.Write(b)
			}))
			defer srv.Close()

			tr := New(Options{
				Enabled:        true,
				Provider:       tc.provider,
				BaseURL:        srv.URL,
				TargetLang:     "zh-CN",
				TranslateTitle: true,
				PreserveActors: true,
				HTTPClient:     srv.Client(),
			})
			got, err := tr.TranslateTitle(bg, "新人女優 桃尻かなめ のデビュー作品", []string{"桃尻かなめ"})
			if err != nil {
				t.Fatalf("TranslateTitle error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("got = %q, want %q", got, tc.want)
			}
			if calls != 1 {
				t.Fatalf("expected 1 call without fallback, got %d", calls)
			}
		})
	}
}

func TestGoogleRetryRotationPacingAndCancel(t *testing.T) {
	origDelays, origInterval := googleRetryDelays, googleDefaultMinInterval
	defer func() {
		googleRetryDelays = origDelays
		googleDefaultMinInterval = origInterval
	}()

	// 1. Custom BaseURL: 429 -> 503 -> 200 succeeds on 3rd attempt, staying on custom BaseURL.
	googleRetryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		switch n {
		case 1:
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, "rate limited")
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, "unavailable")
		default:
			_, _ = io.WriteString(w, `[[["重试成功","retry ok",null,null,1]],null,"en"]`)
		}
	}))
	defer srv.Close()

	tr := New(Options{
		Enabled:        true,
		Provider:       "google",
		BaseURL:        srv.URL,
		TranslateTitle: true,
		HTTPClient:     srv.Client(),
	})
	got, err := tr.TranslateTitle(bg, "retry ok", nil)
	if err != nil || got != "重试成功" {
		t.Fatalf("got=%q err=%v", got, err)
	}
	if calls != 3 {
		t.Fatalf("expected 3 attempts (429->503->200), got %d", calls)
	}

	// 2. Persistent 429 exhausts retries and returns friendly message.
	var calls429 int32
	srv429 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls429, 1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `<html>Sorry</html>`)
	}))
	defer srv429.Close()
	tr429 := New(Options{
		Enabled:        true,
		Provider:       "google",
		BaseURL:        srv429.URL,
		TranslateTitle: true,
		HTTPClient:     srv429.Client(),
	})
	if _, err := tr429.TranslateTitle(bg, "still 429", nil); err == nil ||
		!strings.Contains(err.Error(), "HTTP 429") ||
		!strings.Contains(err.Error(), "Google 限流") {
		t.Fatalf("unexpected persistent 429 error: %v", err)
	}
	if calls429 != 3 {
		t.Fatalf("expected 3 attempts before failing 429, got %d", calls429)
	}

	// 3. Default BaseURL ("") rotates googleDefaultURLs across retries.
	var seenHosts []string
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		seenHosts = append(seenHosts, req.URL.Host)
		if len(seenHosts) < 3 {
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Body:       io.NopCloser(strings.NewReader("too many")),
				Header:     make(http.Header),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`[[["轮换成功","rotate",null,null,1]],null,"en"]`)),
			Header:     make(http.Header),
		}, nil
	})}
	trRotate := New(Options{
		Enabled:        true,
		Provider:       "google",
		TranslateTitle: true,
		HTTPClient:     client,
	})
	gotRotate, err := trRotate.TranslateTitle(bg, "rotate", nil)
	if err != nil || gotRotate != "轮换成功" {
		t.Fatalf("rotate got=%q err=%v", gotRotate, err)
	}
	wantHosts := []string{"translate.googleapis.com", "translate.google.com", "translate.googleapis.com"}
	if strings.Join(seenHosts, ",") != strings.Join(wantHosts, ",") {
		t.Fatalf("seenHosts = %v, want %v", seenHosts, wantHosts)
	}

	// 4. Context cancellation during retry backoff aborts promptly.
	googleRetryDelays = []time.Duration{2 * time.Second, 2 * time.Second}
	var cancelCalls int32
	srvCancel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&cancelCalls, 1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, "429")
	}))
	defer srvCancel.Close()
	trCancel := New(Options{
		Enabled:        true,
		Provider:       "google",
		BaseURL:        srvCancel.URL,
		TranslateTitle: true,
		HTTPClient:     srvCancel.Client(),
	})
	ctx, cancel := context.WithTimeout(bg, 40*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = trCancel.TranslateTitle(ctx, "cancel me", nil)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected context cancellation error")
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("retry backoff ignored ctx cancel: elapsed=%v", elapsed)
	}
	if cancelCalls != 1 {
		t.Fatalf("expected 1 call before ctx cancelled during backoff, got %d", cancelCalls)
	}

	// 5. Pacing enforces googleMinInterval and respects ctx cancellation.
	googleRetryDelays = []time.Duration{time.Millisecond}
	var paceTimes []time.Time
	srvPace := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paceTimes = append(paceTimes, time.Now())
		b, _ := json.Marshal([]any{[]any{[]any{"译:" + r.URL.Query().Get("q"), r.URL.Query().Get("q")}}})
		_, _ = w.Write(b)
	}))
	defer srvPace.Close()
	trPace := New(Options{
		Enabled:        true,
		Provider:       "google",
		BaseURL:        srvPace.URL,
		TranslateTitle: true,
		HTTPClient:     srvPace.Client(),
	})
	trPace.googleMinInterval = 35 * time.Millisecond
	if _, err := trPace.TranslateTitle(bg, "first text", nil); err != nil {
		t.Fatalf("first pace call err=%v", err)
	}
	if _, err := trPace.TranslateTitle(bg, "second text", nil); err != nil {
		t.Fatalf("second pace call err=%v", err)
	}
	if len(paceTimes) != 2 || paceTimes[1].Sub(paceTimes[0]) < 25*time.Millisecond {
		t.Fatalf("expected pacing gap >= 25ms, times=%v", paceTimes)
	}
	// Cancel while waiting for pace slot.
	trPace.googleMinInterval = 2 * time.Second
	paceCtx, paceCancel := context.WithTimeout(bg, 30*time.Millisecond)
	defer paceCancel()
	if _, err := trPace.TranslateTitle(paceCtx, "third text", nil); err == nil {
		t.Fatal("expected ctx cancellation during google pace wait")
	}
}
