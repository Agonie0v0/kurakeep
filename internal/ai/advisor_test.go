package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
)

func TestAdvisorDisabledAndConfig(t *testing.T) {
	cfg := config.AiConfig{
		Enabled:         false,
		BaseURL:         "http://127.0.0.1:9999/v1",
		APIKey:          "key",
		Model:           "gpt-4o-mini",
		AssistJavNumber: true,
	}
	adv := NewAdvisorFromConfig(cfg)
	if adv.Enabled() || adv.AssistJavEnabled() {
		t.Fatal("expected advisor to be disabled when cfg.Enabled=false")
	}

	if idx, err := adv.PickMainIndex(context.Background(), []cleaner.VideoCandidate{{Name: "a.mp4"}}); !errors.Is(err, ErrDisabled) || idx != -1 {
		t.Fatalf("PickMainIndex disabled = (%d, %v), want (-1, ErrDisabled)", idx, err)
	}
	if title, err := adv.RefineTitle(context.Background(), []string{"a.mp4"}, "a"); !errors.Is(err, ErrDisabled) || title != "" {
		t.Fatalf("RefineTitle disabled = (%q, %v), want (\"\", ErrDisabled)", title, err)
	}
	if num, err := adv.GuessJavNumber(context.Background(), []string{"a.mp4"}); !errors.Is(err, ErrDisabled) || num != "" {
		t.Fatalf("GuessJavNumber disabled = (%q, %v), want (\"\", ErrDisabled)", num, err)
	}
	if cat, err := adv.ClassifyCategory(context.Background(), []string{"a.mp4"}, []CategoryOption{{ID: "western", Name: "欧美"}}); !errors.Is(err, ErrDisabled) || cat != "" {
		t.Fatalf("ClassifyCategory disabled = (%q, %v), want (\"\", ErrDisabled)", cat, err)
	}
	if adv.Calls() != 0 || adv.Failures() != 0 {
		t.Fatalf("disabled advisor should not increment counters: calls=%d failures=%d", adv.Calls(), adv.Failures())
	}
}

func TestAdvisorSuccessAllMethods(t *testing.T) {
	var callNum int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("Authorization = %q, want Bearer test-key", r.Header.Get("Authorization"))
		}
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if req.ResponseFormat.Type != "json_object" {
			t.Errorf("response_format.type = %q, want json_object", req.ResponseFormat.Type)
		}

		callNum++
		var content string
		switch callNum {
		case 1:
			content = `{"ok": true, "index": 1}`
		case 2:
			content = `{"ok": true, "title": "糖心 小猫咪的日常"}`
		case 3:
			content = `{"ok": true, "number": "ssis-001"}`
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": content}},
			},
		})
	}))
	defer srv.Close()

	cfg := config.AiConfig{
		Enabled:         true,
		BaseURL:         srv.URL,
		APIKey:          "test-key",
		Model:           "deepseek-chat",
		AssistJavNumber: true,
	}
	adv := NewAdvisorFromConfig(cfg)
	if !adv.Enabled() || !adv.AssistJavEnabled() {
		t.Fatal("expected advisor and assistJav to be enabled")
	}

	cands := []cleaner.VideoCandidate{
		{ID: "1", Name: "宣传预告.mp4", Size: 600 * 1024 * 1024},
		{ID: "2", Name: "正片完整.mp4", Size: 700 * 1024 * 1024},
	}
	idx, err := adv.PickMainIndex(context.Background(), cands)
	if err != nil || idx != 1 {
		t.Fatalf("PickMainIndex = (%d, %v), want (1, nil)", idx, err)
	}

	title, err := adv.RefineTitle(context.Background(), []string{"raw1.mp4"}, "小")
	if err != nil || title != "糖心 小猫咪的日常" {
		t.Fatalf("RefineTitle = (%q, %v), want (糖心 小猫咪的日常, nil)", title, err)
	}

	num, err := adv.GuessJavNumber(context.Background(), []string{"神秘文件_001.mp4"})
	if err != nil || num != "SSIS-001" {
		t.Fatalf("GuessJavNumber = (%q, %v), want (SSIS-001, nil)", num, err)
	}

	if adv.Calls() != 3 || adv.Failures() != 0 {
		t.Errorf("counters = (calls=%d, failures=%d), want (3, 0)", adv.Calls(), adv.Failures())
	}
}

func TestAdvisorFallbacksAndErrors(t *testing.T) {
	mode := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch mode {
		case "http_error":
			w.WriteHeader(http.StatusTooManyRequests)
		case "bad_json":
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"not json at all"}}]}`))
		case "refused":
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":false}"}}]}`))
		case "bad_index":
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true,\"index\":99}"}}]}`))
		case "bad_title_url":
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true,\"title\":\"visit https://bad.com\"}"}}]}`))
		case "bad_number":
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true,\"number\":\"not a number\"}"}}]}`))
		case "slow":
			time.Sleep(150 * time.Millisecond)
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true,\"index\":0}"}}]}`))
		}
	}))
	defer srv.Close()

	adv := NewAdvisor(srv.URL, "k", "m", 60*time.Millisecond)
	cands := []cleaner.VideoCandidate{{ID: "1", Name: "a.mp4", Size: 100 << 20}}

	mode = "http_error"
	if _, err := adv.PickMainIndex(context.Background(), cands); err == nil {
		t.Error("expected error on HTTP 429")
	}

	mode = "bad_json"
	if title, err := adv.RefineTitle(context.Background(), []string{"a.mp4"}, "a"); err == nil || title != "" {
		t.Errorf("expected error on bad json, got (%q, %v)", title, err)
	}

	mode = "refused"
	if num, err := adv.GuessJavNumber(context.Background(), []string{"a.mp4"}); err == nil || num != "" {
		t.Errorf("expected error on refused ok=false, got (%q, %v)", num, err)
	}

	mode = "bad_index"
	if idx, err := adv.PickMainIndex(context.Background(), cands); err == nil || idx != -1 {
		t.Errorf("expected error on out-of-range index, got (%d, %v)", idx, err)
	}

	mode = "bad_title_url"
	if title, err := adv.RefineTitle(context.Background(), []string{"a.mp4"}, "a"); err == nil || title != "" {
		t.Errorf("expected error on URL title, got (%q, %v)", title, err)
	}

	mode = "bad_number"
	if num, err := adv.GuessJavNumber(context.Background(), []string{"a.mp4"}); err == nil || num != "" {
		t.Errorf("expected error on invalid number, got (%q, %v)", num, err)
	}

	mode = "slow"
	if idx, err := adv.PickMainIndex(context.Background(), cands); err == nil || idx != -1 {
		t.Errorf("expected timeout error, got (%d, %v)", idx, err)
	}

	if adv.Calls() != 7 || adv.Failures() != 7 {
		t.Errorf("counters = (calls=%d, failures=%d), want (7, 7)", adv.Calls(), adv.Failures())
	}
}

func TestAdvisorConcurrentCounters(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true,\"index\":0}"}}]}`))
	}))
	defer srv.Close()

	adv := NewAdvisor(srv.URL, "k", "m", 5*time.Second)
	cands := []cleaner.VideoCandidate{{ID: "1", Name: "main.mp4", Size: 100 << 20}}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if idx, err := adv.PickMainIndex(context.Background(), cands); err != nil || idx != 0 {
				t.Errorf("concurrent PickMainIndex = (%d, %v)", idx, err)
			}
		}()
	}
	wg.Wait()

	if adv.Calls() != 16 || adv.Failures() != 0 {
		t.Errorf("concurrent counters = (calls=%d, failures=%d), want (16, 0)", adv.Calls(), adv.Failures())
	}
}

func TestAdvisorClassifyCategory(t *testing.T) {
	mode := "valid"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var content string
		switch mode {
		case "valid":
			content = `{"ok": true, "category_id": "WESTERN"}`
		case "unknown":
			content = `{"ok": true, "category_id": "non_existent"}`
		case "declined":
			content = `{"ok": false}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": content}},
			},
		})
	}))
	defer srv.Close()

	adv := NewAdvisor(srv.URL, "k", "m", 5*time.Second)
	cats := []CategoryOption{
		{ID: "jav", Name: "日区", Hint: "日本番号"},
		{ID: "western", Name: "欧美", Hint: "欧美厂商"},
		{ID: "cn", Name: "国产", Hint: "中文自拍"},
	}

	got, err := adv.ClassifyCategory(context.Background(), []string{"Brazzers.24.01.01.Sample.mp4"}, cats)
	if err != nil || got != "western" {
		t.Fatalf("ClassifyCategory(valid) = (%q, %v), want (\"western\", nil)", got, err)
	}

	mode = "unknown"
	if got, err := adv.ClassifyCategory(context.Background(), []string{"x.mp4"}, cats); err == nil || got != "" {
		t.Fatalf("ClassifyCategory(unknown) = (%q, %v), want error", got, err)
	}

	mode = "declined"
	if got, err := adv.ClassifyCategory(context.Background(), []string{"x.mp4"}, cats); err == nil || got != "" {
		t.Fatalf("ClassifyCategory(declined) = (%q, %v), want error", got, err)
	}

	if adv.Calls() != 3 || adv.Failures() != 2 {
		t.Fatalf("counters = (calls=%d, failures=%d), want (3, 2)", adv.Calls(), adv.Failures())
	}
}

func TestAdvisorMarkdownFencesBaseURLSanitizeAndKeyRedaction(t *testing.T) {
	var seenPaths []string
	callIdx := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.Path)
		callIdx++
		w.Header().Set("Content-Type", "application/json")
		var content string
		switch callIdx {
		case 1:
			content = "```json\n{\"ok\": true, \"title\": \"糖心/小猫咪:日常*特辑?\\n完整<版>|\"}\n```"
		case 2:
			content = "Here is the JSON:\n```\n{\"ok\": true, \"number\": \"../SSIS:001*?|\\u0007\"}\n```"
		case 3:
			content = "```JSON {\"ok\": true, \"number\": \"CUSTOM-99*?|<>\"} ```"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": content}},
			},
		})
	}))
	defer srv.Close()

	// BaseURL configured with trailing /chat/completions/ must NOT double /chat/completions
	adv := NewAdvisor(srv.URL+"/v1/chat/completions/", "sk-SUPER-SECRET-KEY-999", "gpt-4o-mini", 5*time.Second)
	title, err := adv.RefineTitle(context.Background(), []string{"raw.mp4"}, "raw")
	if err != nil {
		t.Fatalf("RefineTitle with markdown fence failed: %v", err)
	}
	if strings.ContainsAny(title, `/\:*?"<>|`+"\n\r\t") || title != "糖心 小猫咪 日常 特辑 完整 版" {
		t.Fatalf("sanitized RefineTitle = %q, want %q", title, "糖心 小猫咪 日常 特辑 完整 版")
	}

	num, err := adv.GuessJavNumber(context.Background(), []string{"raw.mp4"})
	if err != nil || num != "SSIS-001" {
		t.Fatalf("GuessJavNumber with fence & illegal chars = (%q, %v), want (SSIS-001, nil)", num, err)
	}

	num2, err := adv.GuessJavNumber(context.Background(), []string{"raw.mp4"})
	if err != nil || strings.ContainsAny(num2, `/\:*?"<>|`) || num2 != "CUSTOM-99" {
		t.Fatalf("GuessJavNumber fallback sanitization = (%q, %v), want (CUSTOM-99, nil)", num2, err)
	}

	for _, p := range seenPaths {
		if p != "/v1/chat/completions" {
			t.Fatalf("request path = %q, want /v1/chat/completions (no double /chat/completions)", p)
		}
	}

	// API key must never appear in returned error strings even if embedded in URL or upstream error
	secretKey := "sk-LEAK-TEST-TOKEN-12345"
	badAdv := NewAdvisor("http://127.0.0.1:1/"+secretKey+"/chat/completions", secretKey, "m", 200*time.Millisecond)
	_, err = badAdv.RefineTitle(context.Background(), []string{"a.mp4"}, "a")
	if err == nil {
		t.Fatal("expected connection error")
	}
	if strings.Contains(err.Error(), secretKey) {
		t.Fatalf("API key leaked in error string: %q", err.Error())
	}
}
