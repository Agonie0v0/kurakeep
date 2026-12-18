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
	srv := openaiServer(t, &calls, func(sys, user string) string { return "译:" + user })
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
	if got, err := tr.TranslateTitle(bg, "これは日本語の漢字タイトル", nil); err != nil || got == "これは日本語の漢字タイトル" {
		t.Errorf("japanese should be translated: %q %v", got, err)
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
