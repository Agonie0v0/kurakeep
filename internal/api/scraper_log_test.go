package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
)

type failingMockScraperProvider struct {
	name string
	err  error
}

func (p *failingMockScraperProvider) Name() string { return p.name }

func (p *failingMockScraperProvider) Search(_ context.Context, _ providers.Query) ([]metadata.SearchCandidate, error) {
	return nil, p.err
}

func (p *failingMockScraperProvider) GetMovie(_ context.Context, _ string) (*metadata.Movie, error) {
	return nil, p.err
}

func TestScraperTestWritesLogsAndPublishesSSE(t *testing.T) {
	env := setupTestEnvWithOptions(
		t,
		WithInitialPassword("secret"),
		WithScraperFactory(func(cfg config.AppConfig) (*scraper.Engine, error) {
			if strings.Contains(cfg.Scraper.ProxyURL, "badscheme://") {
				return scraper.New(scraper.Config{ProxyURL: cfg.Scraper.ProxyURL})
			}
			se, err := scraper.New(scraper.Config{
				TimeoutSec:             5,
				ProviderPriority:       []string{"JAVDB", "JAVBUS"},
				AllowPrivateImageHosts: true,
			})
			if err != nil {
				return nil, err
			}
			se.Register(&apiMockScraperProvider{name: "JAVDB", imgBase: "http://127.0.0.1"})
			se.Register(&failingMockScraperProvider{
				name: "JAVBUS",
				err:  errors.New("HTTP 403 https://www.javbus.com/doc/driver-verify: JAVBUS age verification wall"),
			})
			return se, nil
		}),
	)
	env.login(t, "secret")

	ch, unsub := env.srv.engine.Hub().Subscribe()
	defer unsub()

	// 1. Single provider failure writes WARN log and publishes SSE log event.
	resp, raw := env.doJSON(t, http.MethodPost, "/api/scraper/test", map[string]any{
		"provider": "JAVBUS",
		"sample":   "SSIS-816",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("single scraper test status = %d, body=%s", resp.StatusCode, raw)
	}

	var sawSingleWarnSSE bool
	deadline := time.After(2 * time.Second)
	for !sawSingleWarnSSE {
		select {
		case ev := <-ch:
			if ev.Type != "log" {
				continue
			}
			var entry db.LogEntry
			if err := json.Unmarshal(ev.Data, &entry); err == nil &&
				entry.Module == "scraper" &&
				entry.Level == "WARN" &&
				strings.Contains(entry.Message, "JAVBUS age verification wall") {
				sawSingleWarnSSE = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for SSE log event on single scraper test failure")
		}
	}

	// 2. Batch test writes failure log for failing provider plus partial summary WARN log.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/scraper/test", map[string]any{
		"sample": "SSIS-001",
		"providers": map[string]any{
			"JAVDB":        map[string]any{"enabled": true},
			"JAVBUS":       map[string]any{"enabled": true},
			"AVBASE":       map[string]any{"enabled": false},
			"FC2":          map[string]any{"enabled": false},
			"1PONDO":       map[string]any{"enabled": false},
			"CARIBBEANCOM": map[string]any{"enabled": false},
			"HEYZO":        map[string]any{"enabled": false},
			"LOCAL_NFO":    map[string]any{"enabled": false},
			"FANZA":        map[string]any{"enabled": false},
			"MGS":          map[string]any{"enabled": false},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("batch scraper test status = %d, body=%s", resp.StatusCode, raw)
	}

	// 3. Invalid proxy URL with credentials must redact password before logging.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/scraper/test", map[string]any{
		"provider":  "JAVDB",
		"proxy_url": "badscheme://myuser:supersecretpwd@127.0.0.1:7890",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("invalid proxy test status = %d, body=%s", resp.StatusCode, raw)
	}

	// Verify persisted logs via /api/logs.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/logs?limit=50", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/logs status = %d, body=%s", resp.StatusCode, raw)
	}
	var logsPayload struct {
		Items []db.LogEntry `json:"items"`
	}
	if err := json.Unmarshal(raw, &logsPayload); err != nil {
		t.Fatalf("unmarshal logs: %v", err)
	}

	var foundSingleWarn, foundBatchSummary, foundRedactedInitErr bool
	for _, item := range logsPayload.Items {
		if item.Module != "scraper" {
			continue
		}
		if strings.Contains(item.Message, "supersecretpwd") {
			t.Fatalf("proxy password leaked into log entry: %q", item.Message)
		}
		if item.Level == "WARN" && strings.Contains(item.Message, "数据源测试失败 [JAVBUS]") && strings.Contains(item.Message, "JAVBUS age verification wall") {
			foundSingleWarn = true
		}
		if item.Level == "WARN" && strings.Contains(item.Message, "数据源批量测试完成 (sample=SSIS-001): 成功 1/2") {
			foundBatchSummary = true
		}
		if item.Level == "ERROR" && strings.Contains(item.Message, "刮削引擎初始化失败:") {
			foundRedactedInitErr = true
		}
	}
	if !foundSingleWarn || !foundBatchSummary || !foundRedactedInitErr {
		t.Fatalf("missing expected scraper logs: single=%v batch=%v initErr=%v items=%+v",
			foundSingleWarn, foundBatchSummary, foundRedactedInitErr, logsPayload.Items)
	}
}

func TestTranslatorTestDetectsBadOutputs(t *testing.T) {
	var mockReply string
	trSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": mockReply}}},
		})
	}))
	defer trSrv.Close()

	env := setupTestEnvWithOptions(t, WithInitialPassword("secret"))
	env.login(t, "secret")

	postTest := func(text string) map[string]any {
		resp, raw := env.doJSON(t, http.MethodPost, "/api/translator/test", map[string]any{
			"text":        text,
			"provider":    "openai",
			"base_url":    trSrv.URL,
			"api_key":     "sk-test",
			"model":       "gpt-test",
			"target_lang": "zh-CN",
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST /api/translator/test status = %d, body=%s", resp.StatusCode, raw)
		}
		return decodeMap(t, raw)
	}

	// 1. 中文敏感词审查拒答在 translator 层直接报错拦截，不污染译文
	mockReply = "抱歉，系统检测到您当前输入的信息存在敏感内容，我无法响应您的请求，请检查后重新输入。"
	resRefusal := postTest("連れ込みSEX隠し撮り 303")
	if resRefusal["ok"] != false {
		t.Fatalf("expected ok=false for moderation refusal, got %+v", resRefusal)
	}
	if msg, _ := resRefusal["message"].(string); !strings.Contains(msg, "内容审查拒答") {
		t.Fatalf("expected message to mention 内容审查拒答, got %q", msg)
	}

	// 2. 日文普通对话反问（未命中拒答短语）由测试接口语义校验拦截并保留原文与返回文本
	mockReply = "「新人女優デビュー作品」についてのご質問ですが、具体的に何をお知りになりたいでしょうか？"
	res1 := postTest("新人女優デビュー作品")
	if res1["ok"] != false {
		t.Fatalf("expected ok=false for Japanese conversational reply, got %+v", res1)
	}
	if res1["original"] != "新人女優デビュー作品" || res1["translated"] != mockReply {
		t.Fatalf("expected original & translated preserved, got %+v", res1)
	}
	if msg, _ := res1["message"].(string); !strings.Contains(msg, "日文假名") {
		t.Fatalf("expected message to mention 日文假名, got %q", msg)
	}

	// 3. 原样回显应判失败
	mockReply = "新人女優デビュー作品"
	res2 := postTest("新人女優デビュー作品")
	if res2["ok"] != false {
		t.Fatalf("expected ok=false for echo reply, got %+v", res2)
	}
	if msg, _ := res2["message"].(string); !strings.Contains(msg, "完全一致") {
		t.Fatalf("expected message to mention 完全一致, got %q", msg)
	}

	// 4. 无假名但异常冗长回复应判失败
	mockReply = strings.Repeat("这是一个无关的冗长解释说明段落。", 8)
	res3 := postTest("新人女優デビュー作品")
	if res3["ok"] != false {
		t.Fatalf("expected ok=false for verbose reply, got %+v", res3)
	}
	if msg, _ := res3["message"].(string); !strings.Contains(msg, "异常冗长") {
		t.Fatalf("expected message to mention 异常冗长, got %q", msg)
	}

	// 5. 正常中文译文应成功并写入 INFO 日志
	mockReply = "新人女优出道作品"
	res4 := postTest("新人女優デビュー作品")
	if res4["ok"] != true || res4["translated"] != "新人女优出道作品" {
		t.Fatalf("expected ok=true for valid Chinese translation, got %+v", res4)
	}

	resp, raw := env.doJSON(t, http.MethodGet, "/api/logs?limit=50", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/logs status = %d, body=%s", resp.StatusCode, raw)
	}
	var logsPayload struct {
		Items []db.LogEntry `json:"items"`
	}
	if err := json.Unmarshal(raw, &logsPayload); err != nil {
		t.Fatalf("unmarshal logs: %v", err)
	}

	var warnAbnormalCount int
	var foundRefusalWarn, foundInfo bool
	for _, item := range logsPayload.Items {
		if item.Module != "scraper" {
			continue
		}
		if item.Level == "WARN" && strings.Contains(item.Message, "翻译测试失败 [openai]") && strings.Contains(item.Message, "内容审查拒答") {
			foundRefusalWarn = true
		}
		if item.Level == "WARN" && strings.Contains(item.Message, "翻译测试结果异常 [openai]") {
			warnAbnormalCount++
		}
		if item.Level == "INFO" && strings.Contains(item.Message, "翻译测试成功 [openai]") {
			foundInfo = true
		}
	}
	if !foundRefusalWarn || warnAbnormalCount != 3 || !foundInfo {
		t.Fatalf("unexpected translator test logs: refusal=%v abnormal=%d foundInfo=%v items=%+v", foundRefusalWarn, warnAbnormalCount, foundInfo, logsPayload.Items)
	}
}
