package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/library"
	"github.com/Agonie0v0/kurakeep/internal/netguard"
	"github.com/Agonie0v0/kurakeep/internal/notify"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
	"github.com/Agonie0v0/kurakeep/internal/tpdb"
)

func TestConnectivityTestCrossOriginCredentialProtection(t *testing.T) {
	// --- 1. TPDB cross-origin test ---
	var tpdbBHits atomic.Int32
	tpdbA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tpdb-secret-A" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"1","title":"FromA"}]}`))
	}))
	t.Cleanup(tpdbA.Close)

	tpdbB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tpdbBHits.Add(1)
		if r.Header.Get("Authorization") != "Bearer tpdb-secret-B" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"2","title":"FromB"}]}`))
	}))
	t.Cleanup(tpdbB.Close)

	// --- 2. Emby cross-origin test ---
	var embyBHits atomic.Int32
	embyA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "emby-secret-A" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ServerName":"EmbyA","Version":"4.8"}`))
	}))
	t.Cleanup(embyA.Close)

	embyB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		embyBHits.Add(1)
		if r.Header.Get("X-Emby-Token") != "emby-secret-B" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ServerName":"EmbyB","Version":"4.9"}`))
	}))
	t.Cleanup(embyB.Close)

	// --- 3. Notify (Telegram / Bark / Webhook) cross-origin test ---
	var notifyBHits atomic.Int32
	var whASeenSecret atomic.Value
	notifyA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sec := r.Header.Get("X-KuraKeep-Secret"); sec != "" {
			whASeenSecret.Store(sec)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"code":200}`))
	}))
	t.Cleanup(notifyA.Close)

	notifyB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		notifyBHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"code":200}`))
	}))
	t.Cleanup(notifyB.Close)

	// --- 4. Translator cross-origin + truncation + metadata IP test ---
	var trBHits atomic.Int32
	var trBSeenAuth atomic.Value
	longResp := strings.Repeat("中", 3000)
	trA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tr-secret-A" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": longResp}}},
		})
	}))
	t.Cleanup(trA.Close)

	trB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trBHits.Add(1)
		trBSeenAuth.Store(r.Header.Get("Authorization"))
		if r.Header.Get("Authorization") != "Bearer tr-secret-B" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"测试译文B"}}]}`))
	}))
	t.Cleanup(trB.Close)

	// --- 5. Storage / Dirs cross-origin + empty override test ---
	var storageFactoryCalls atomic.Int32
	var lastFactoryCfg config.AppConfig
	var factoryMu sync.Mutex

	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	ms := newAPIMockStorage()
	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(cfg config.AppConfig) (storage.Client, error) {
			storageFactoryCalls.Add(1)
			factoryMu.Lock()
			lastFactoryCfg = cfg
			factoryMu.Unlock()
			return ms, nil
		}),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	env := &testEnv{db: database, ms: ms, srv: srv, httpTS: ts, client: &http.Client{Jar: jar, Timeout: 10 * time.Second}}
	env.login(t, "secret")

	validLocalRoot := t.TempDir()
	configureStorage(t, env, map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "cd2-secret-A",
		"local_root":  validLocalRoot,
		"tpdb": map[string]any{
			"enabled":  true,
			"base_url": tpdbA.URL,
			"api_key":  "tpdb-secret-A",
		},
		"emby": map[string]any{
			"enabled":  true,
			"base_url": embyA.URL,
			"api_key":  "emby-secret-A",
		},
		"notify": map[string]any{
			"enabled":            true,
			"telegram_enabled":   true,
			"telegram_base_url":  notifyA.URL,
			"telegram_bot_token": "tg-secret-A",
			"telegram_chat_id":   "12345",
			"bark_enabled":       true,
			"bark_url":           notifyA.URL,
			"bark_key":           "bark-secret-A",
			"webhook_enabled":    true,
			"webhook_url":        notifyA.URL + "/hook1",
			"webhook_secret":     "wh-secret-A",
		},
		"translator": map[string]any{
			"enabled":  true,
			"provider": "openai",
			"base_url": trA.URL,
			"api_key":  "tr-secret-A",
			"model":    "gpt-test",
		},
	})

	// TPDB cross-origin without new api_key -> rejected, 0 hits on tpdbB
	resp, raw := env.doJSON(t, http.MethodPost, "/api/test/tpdb", map[string]any{"base_url": tpdbB.URL})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != false || tpdbBHits.Load() != 0 {
		t.Fatalf("TPDB cross-origin leak/pass: status=%d body=%s hitsB=%d", resp.StatusCode, raw, tpdbBHits.Load())
	}
	// TPDB same-origin without api_key -> inherits saved key & succeeds
	resp, raw = env.doJSON(t, http.MethodPost, "/api/test/tpdb", map[string]any{"base_url": tpdbA.URL + "/"})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true {
		t.Fatalf("TPDB same-origin failed: status=%d body=%s", resp.StatusCode, raw)
	}
	// TPDB cross-origin WITH explicit new api_key -> succeeds
	resp, raw = env.doJSON(t, http.MethodPost, "/api/test/tpdb", map[string]any{"base_url": tpdbB.URL, "api_key": "tpdb-secret-B"})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true || tpdbBHits.Load() != 1 {
		t.Fatalf("TPDB cross-origin explicit key failed: status=%d body=%s hitsB=%d", resp.StatusCode, raw, tpdbBHits.Load())
	}

	// Emby cross-origin without new api_key -> rejected, 0 hits on embyB
	resp, raw = env.doJSON(t, http.MethodPost, "/api/test/emby", map[string]any{"base_url": embyB.URL})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != false || embyBHits.Load() != 0 {
		t.Fatalf("Emby cross-origin leak/pass: status=%d body=%s hitsB=%d", resp.StatusCode, raw, embyBHits.Load())
	}
	// Emby same-origin -> succeeds
	resp, raw = env.doJSON(t, http.MethodPost, "/api/test/emby", map[string]any{"base_url": embyA.URL + "/"})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true {
		t.Fatalf("Emby same-origin failed: status=%d body=%s", resp.StatusCode, raw)
	}
	// Emby cross-origin WITH new api_key -> succeeds
	resp, raw = env.doJSON(t, http.MethodPost, "/api/test/emby", map[string]any{"base_url": embyB.URL, "api_key": "emby-secret-B"})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true || embyBHits.Load() != 1 {
		t.Fatalf("Emby cross-origin explicit key failed: status=%d body=%s", resp.StatusCode, raw)
	}

	// Notify cross-origin for all 3 channels without new credentials -> rejected, 0 hits on notifyB
	resp, raw = env.doJSON(t, http.MethodPost, "/api/test/notify", map[string]any{
		"telegram_enabled":  true,
		"telegram_base_url": notifyB.URL,
		"bark_enabled":      true,
		"bark_url":          notifyB.URL,
		"webhook_enabled":   true,
		"webhook_url":       notifyB.URL + "/steal",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != false || notifyBHits.Load() != 0 {
		t.Fatalf("Notify cross-origin leak/pass: status=%d body=%s hitsB=%d", resp.StatusCode, raw, notifyBHits.Load())
	}
	// Notify same-origin path change inherits webhook secret
	resp, raw = env.doJSON(t, http.MethodPost, "/api/test/notify", map[string]any{
		"telegram_enabled": false,
		"bark_enabled":     false,
		"webhook_enabled":  true,
		"webhook_url":      notifyA.URL + "/hook2",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true || whASeenSecret.Load() != "wh-secret-A" {
		t.Fatalf("Notify same-origin failed: status=%d body=%s secret=%v", resp.StatusCode, raw, whASeenSecret.Load())
	}

	// Translator cross-origin non-loopback without new api_key -> rejected pre-flight with 0 requests
	resp, raw = env.doJSON(t, http.MethodPost, "/api/translator/test", map[string]any{
		"base_url": "https://other-openai.example/v1",
		"text":     "テスト",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != false || !strings.Contains(fmt.Sprint(decodeMap(t, raw)["message"]), "API Key") {
		t.Fatalf("Translator non-loopback cross-origin must be rejected pre-flight: status=%d body=%s", resp.StatusCode, raw)
	}
	// Translator cross-origin loopback without new api_key -> clears saved key (never leaks tr-secret-A!)
	resp, raw = env.doJSON(t, http.MethodPost, "/api/translator/test", map[string]any{
		"base_url": trB.URL,
		"text":     "テスト",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != false || trBSeenAuth.Load() != "" {
		t.Fatalf("Translator loopback cross-origin leaked key or passed: status=%d body=%s auth=%v", resp.StatusCode, raw, trBSeenAuth.Load())
	}
	// Translator cross-origin WITH explicit new api_key -> succeeds
	beforeTrBHits := trBHits.Load()
	resp, raw = env.doJSON(t, http.MethodPost, "/api/translator/test", map[string]any{
		"base_url": trB.URL,
		"api_key":  "tr-secret-B",
		"text":     "テスト",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true || trBHits.Load() != beforeTrBHits+1 || trBSeenAuth.Load() != "Bearer tr-secret-B" {
		t.Fatalf("Translator cross-origin explicit key failed: status=%d body=%s", resp.StatusCode, raw)
	}
	// Translator response truncation (max 2048 runes)
	resp, raw = env.doJSON(t, http.MethodPost, "/api/translator/test", map[string]any{
		"text": "テスト",
	})
	trBody := decodeMap(t, raw)
	gotTranslated, _ := trBody["translated"].(string)
	if utf8.RuneCountInString(gotTranslated) != 2048 {
		t.Fatalf("expected translator response truncated to 2048 runes, got %d (body=%s)", utf8.RuneCountInString(gotTranslated), raw)
	}
	// Translator cloud metadata IP blocking
	for _, metaURL := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://[fe80::1]/v1",
		"http://[::ffff:169.254.169.254]/v1",
	} {
		resp, raw = env.doJSON(t, http.MethodPost, "/api/translator/test", map[string]any{
			"base_url": metaURL,
			"api_key":  "k",
			"text":     "テスト",
		})
		if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != false {
			t.Fatalf("translator metadata URL %q must be rejected, got status=%d body=%s", metaURL, resp.StatusCode, raw)
		}
	}

	// Storage & Dirs cross-origin CD2 address without token -> rejected, factory NOT called!
	storageFactoryCalls.Store(0)
	resp, raw = env.doJSON(t, http.MethodPost, "/api/test/storage", map[string]any{
		"backend":     "cd2",
		"cd2_address": "10.0.0.9:19798",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != false || storageFactoryCalls.Load() != 0 {
		t.Fatalf("test/storage cross-origin CD2 leak: status=%d body=%s calls=%d", resp.StatusCode, raw, storageFactoryCalls.Load())
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/dirs", map[string]any{
		"backend":     "cd2",
		"cd2_address": "10.0.0.9:19798",
	})
	if resp.StatusCode != http.StatusBadRequest || storageFactoryCalls.Load() != 0 {
		t.Fatalf("POST /api/dirs cross-origin CD2 leak: status=%d body=%s calls=%d", resp.StatusCode, raw, storageFactoryCalls.Load())
	}

	// Storage explicit empty cd2_address / local_root must NOT fall back to old DB values!
	resp, raw = env.doJSON(t, http.MethodPost, "/api/test/storage", map[string]any{
		"backend":     "cd2",
		"cd2_address": "",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != false || storageFactoryCalls.Load() != 0 {
		t.Fatalf("empty cd2_address false positive: status=%d body=%s calls=%d", resp.StatusCode, raw, storageFactoryCalls.Load())
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/test/storage", map[string]any{
		"backend":    "local",
		"local_root": "",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != false || storageFactoryCalls.Load() != 0 {
		t.Fatalf("empty local_root false positive: status=%d body=%s calls=%d", resp.StatusCode, raw, storageFactoryCalls.Load())
	}
	// Same-origin CD2 address with scheme normalization ("http://127.0.0.1:19798/" == "127.0.0.1:19798") inherits saved token.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/test/storage", map[string]any{
		"backend":     "cd2",
		"cd2_address": "http://127.0.0.1:19798/",
	})
	factoryMu.Lock()
	gotToken := lastFactoryCfg.Cd2Token
	factoryMu.Unlock()
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true || gotToken != "cd2-secret-A" {
		t.Fatalf("same-origin CD2 test failed: status=%d body=%s token=%q", resp.StatusCode, raw, gotToken)
	}
}

func TestScraperPluginMaskedHeaderRestoreAndAntiExfiltration(t *testing.T) {
	var proxyHits atomic.Int32
	var lastAuth atomic.Value
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		auth := r.Header.Get("Authorization")
		lastAuth.Store(auth)
		if auth != "Bearer real-plugin-secret-9999" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/s") {
			_, _ = w.Write([]byte(`{"items":[{"id":"m1","title":"Secured Title"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"number":"SSIS-001","title":"Secured Movie"}`))
	}))
	t.Cleanup(proxySrv.Close)

	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	configureStorage(t, env, map[string]any{
		"scraper": map[string]any{
			"enabled":   true,
			"proxy_url": proxySrv.URL,
			"custom_plugins": []map[string]any{
				{
					"id":              "auth_json",
					"name":            "Auth JSON",
					"enabled":         true,
					"kind":            "json_rule",
					"base_url":        "http://93.184.216.34",
					"url_template":    "/s?q={{number}}",
					"allowed_domains": []string{"93.184.216.34"},
					"headers": map[string]string{
						"Authorization": "Bearer real-plugin-secret-9999",
					},
					"rules": map[string]string{
						"detail_url":   "/d/{{id}}",
						"results_path": "items",
						"number":       "json:number",
						"title":        "json:title",
					},
				},
			},
		},
	})

	maskedVal := config.MaskSecret("Bearer real-plugin-secret-9999")

	// 1. Same-origin live test with ToPublic()-masked header restores real Authorization and succeeds!
	resp, raw := env.doJSON(t, http.MethodPost, "/api/scraper/plugins/test", map[string]any{
		"mode":   "live",
		"sample": "SSIS-001",
		"plugin": map[string]any{
			"id":              "auth_json",
			"name":            "Auth JSON",
			"type":            "json_rule",
			"base_url":        "http://93.184.216.34",
			"allowed_domains": []string{"93.184.216.34"},
			"search_url":      "http://93.184.216.34/s?q={{number}}",
			"detail_url":      "http://93.184.216.34/d/{{id}}",
			"headers":         map[string]string{"Authorization": maskedVal},
			"results_path":    "items",
			"search_rules":    map[string]string{"id": "json:id", "title": "json:title"},
			"rules":           map[string]string{"number": "json:number", "title": "json:title"},
		},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true || lastAuth.Load() != "Bearer real-plugin-secret-9999" {
		t.Fatalf("same-origin masked header restore failed: status=%d body=%s auth=%v", resp.StatusCode, raw, lastAuth.Load())
	}

	// 2. Cross-origin (different host OR different port) with masked header MUST be rejected with 0 upstream calls!
	beforeHits := proxyHits.Load()
	for _, tc := range []struct {
		name      string
		domains   []string
		searchURL string
		detailURL string
	}{
		{"different host", []string{"93.184.216.35"}, "http://93.184.216.35/s?q={{number}}", "http://93.184.216.35/d/{{id}}"},
		{"different port", []string{"93.184.216.34"}, "http://93.184.216.34:8080/s?q={{number}}", "http://93.184.216.34:8080/d/{{id}}"},
	} {
		resp, raw = env.doJSON(t, http.MethodPost, "/api/scraper/plugins/test", map[string]any{
			"mode":   "live",
			"sample": "SSIS-001",
			"plugin": map[string]any{
				"id":              "auth_json",
				"name":            "Auth JSON",
				"type":            "json_rule",
				"allowed_domains": tc.domains,
				"search_url":      tc.searchURL,
				"detail_url":      tc.detailURL,
				"headers":         map[string]string{"Authorization": maskedVal},
				"results_path":    "items",
				"search_rules":    map[string]string{"id": "json:id", "title": "json:title"},
				"rules":           map[string]string{"number": "json:number", "title": "json:title"},
			},
		})
		if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != false {
			t.Fatalf("cross-origin plugin test (%s) must be rejected: status=%d body=%s", tc.name, resp.StatusCode, raw)
		}
	}
	if proxyHits.Load() != beforeHits {
		t.Fatalf("cross-origin plugin tests must not make upstream requests, got %d extra hits", proxyHits.Load()-beforeHits)
	}
}

func TestTPDBAndNotifyCloudMetadataBlocking(t *testing.T) {
	// 1. TPDB direct metadata IP blocking + redirect blocking
	for _, badBase := range []string{
		"http://169.254.169.254",
		"http://[fe80::1]",
		"http://[::ffff:169.254.169.254]",
		"http://metadata.google.internal",
	} {
		c := tpdb.NewClient(badBase, "k", 2*time.Second)
		if res, err := c.TestConnection(context.Background()); err == nil || (res != nil && res.OK) {
			t.Fatalf("tpdb.TestConnection(%q) should block cloud metadata IP, got res=%+v err=%v", badBase, res, err)
		}
	}

	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	t.Cleanup(redirSrv.Close)

	if _, err := tpdb.NewClient(redirSrv.URL, "k", 2*time.Second).TestConnection(context.Background()); err == nil {
		t.Fatal("tpdb redirect to 169.254.169.254 must be blocked")
	}

	// 2. Notify direct metadata IP blocking + redirect blocking
	nMeta := notify.New(notify.Options{
		Enabled:          true,
		TelegramEnabled:  true,
		TelegramBaseURL:  "http://169.254.169.254",
		TelegramBotToken: "tok",
		TelegramChatID:   "123",
		BarkEnabled:      true,
		BarkURL:          "http://[fe80::1]",
		BarkKey:          "bk",
		WebhookEnabled:   true,
		WebhookURL:       "http://169.254.0.5/hook",
	})
	for _, res := range nMeta.SendTest(context.Background()) {
		if res.OK {
			t.Fatalf("notify channel %s must block cloud metadata IP: %+v", res.Channel, res)
		}
	}

	nRedir := notify.New(notify.Options{
		Enabled:        true,
		WebhookEnabled: true,
		WebhookURL:     redirSrv.URL,
	})
	redirRes := nRedir.SendTest(context.Background())
	if len(redirRes) != 1 || redirRes[0].OK {
		t.Fatalf("notify redirect to 169.254.169.254 must be blocked, got %+v", redirRes)
	}
}

func TestLocalPathBoundaryIsolationAndInboxChildrenScope(t *testing.T) {
	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ms := newAPIMockStorage()
	ms.ensurePath("/inbox/jav/sub")
	ms.addFile("/inbox/jav/sub", "SSIS-001.mp4", 100*1024*1024, 100)
	ms.ensurePath("/library/jav/secret")
	ms.ensurePath("/inbox/jav2")

	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	env := &testEnv{db: database, ms: ms, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")

	forbiddenPaths := []string{
		dataDir,
		filepath.Join(dataDir, "nested"),
		filepath.Dir(dataDir),
		"/",
		`C:\`,
		"/etc",
		"/etc/passwd",
		"/proc",
		"/sys",
		"/dev",
		"/var/run",
	}

	// 1. PUT /api/config rejects forbidden paths across local_root, strm.output_root, cover.local_strm_root, artwork.metadata_root
	for _, bad := range forbiddenPaths {
		for _, payload := range []map[string]any{
			{"local_root": bad},
			{"strm": map[string]any{"output_root": bad}},
			{"cover": map[string]any{"local_strm_root": bad}},
			{"artwork": map[string]any{"metadata_root": bad}},
		} {
			resp, raw := env.doJSON(t, http.MethodPut, "/api/config", payload)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("PUT /api/config payload=%v status=%d body=%s, want 400", payload, resp.StatusCode, raw)
			}
		}
	}

	// 2. POST /api/config/import rejects forbidden local_root
	badImport := config.DefaultConfig()
	badImport.LocalRoot = dataDir
	rawImp, _ := json.Marshal(badImport)
	resp, raw := env.doJSON(t, http.MethodPost, "/api/config/import", map[string]any{
		"mode": "full",
		"data": json.RawMessage(rawImp),
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST /api/config/import with dataDir status=%d body=%s, want 400", resp.StatusCode, raw)
	}

	// 3. /api/test/storage and /api/dirs reject forbidden local_root
	for _, bad := range []string{dataDir, "/etc", `C:\`} {
		resp, raw = env.doJSON(t, http.MethodPost, "/api/test/storage", map[string]any{"backend": "local", "local_root": bad})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("POST /api/test/storage local_root=%q status=%d body=%s, want 400", bad, resp.StatusCode, raw)
		}
		resp, raw = env.doJSON(t, http.MethodPost, "/api/dirs", map[string]any{"backend": "local", "local_root": bad})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("POST /api/dirs local_root=%q status=%d body=%s, want 400", bad, resp.StatusCode, raw)
		}
	}

	// 4. Independent sibling t.TempDir() is accepted for config & media roots;
	// forbidden paths rejected when local_root is empty, and when local_root is valid:
	// "/" and virtual subdirs (including "/data") are allowed while standalone /etc, dataDir, C:\, .., and symlinks to dataDir are rejected.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/media/roots", map[string]any{
		"name":        "BadRootWhenLocalRootEmpty",
		"category_id": "jav",
		"backend":     "local",
		"root_kind":   "library",
		"root_path":   "/",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST /api/media/roots root_path=/ with empty local_root status=%d body=%s, want 400", resp.StatusCode, raw)
	}

	goodLocalRoot := t.TempDir()
	_ = os.MkdirAll(filepath.Join(goodLocalRoot, "jav"), 0o755)
	_ = os.MkdirAll(filepath.Join(goodLocalRoot, "data"), 0o755)
	configureStorage(t, env, map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
		"local_root":  goodLocalRoot,
		"jav_inbox":   "/inbox/jav",
		"jav_library": "/library/jav",
	})

	for _, bad := range []string{dataDir, filepath.Join(dataDir, "sub"), `C:\`, "/etc", "/../secret"} {
		resp, raw = env.doJSON(t, http.MethodPost, "/api/media/roots", map[string]any{
			"name":        "Bad",
			"category_id": "jav",
			"backend":     "local",
			"root_kind":   "library",
			"root_path":   bad,
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("POST /api/media/roots bad=%q status=%d body=%s, want 400", bad, resp.StatusCode, raw)
		}
	}

	// Symlink inside local_root pointing into dataDir MUST be rejected when OS supports symlinks.
	symlinkPath := filepath.Join(goodLocalRoot, "escape_to_data")
	if symErr := os.Symlink(dataDir, symlinkPath); symErr == nil {
		resp, raw = env.doJSON(t, http.MethodPost, "/api/media/roots", map[string]any{
			"name":        "SymlinkEscape",
			"category_id": "jav",
			"backend":     "local",
			"root_kind":   "library",
			"root_path":   "/escape_to_data",
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("POST /api/media/roots symlink to dataDir status=%d body=%s, want 400", resp.StatusCode, raw)
		}
	}

	// Valid virtual root "/" and virtual subdirs "/jav", "/data" under validated local_root MUST be allowed.
	for _, validVirtual := range []string{"/", "/jav", "/data"} {
		resp, raw = env.doJSON(t, http.MethodPost, "/api/media/roots", map[string]any{
			"name":        "Virtual-" + validVirtual,
			"category_id": "jav",
			"backend":     "local",
			"root_kind":   "library",
			"root_path":   validVirtual,
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST /api/media/roots valid virtual %q failed: status=%d body=%s", validVirtual, resp.StatusCode, raw)
		}
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/media/roots", map[string]any{
		"name":        "Good",
		"category_id": "jav",
		"backend":     "local",
		"root_kind":   "library",
		"root_path":   goodLocalRoot,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/media/roots valid temp dir failed: status=%d body=%s", resp.StatusCode, raw)
	}
	rootID := int64(decodeMap(t, raw)["id"].(float64))
	resp, raw = env.doJSON(t, http.MethodPut, fmt.Sprintf("/api/media/roots/%d", rootID), map[string]any{
		"root_path": "/etc",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("PUT /api/media/roots/%d bad=/etc status=%d body=%s, want 400", rootID, resp.StatusCode, raw)
	}

	// 5. GET /api/inbox/children enforces configured inbox subtree scope
	resp, raw = env.doJSON(t, http.MethodGet, "/api/inbox/children?ref=/inbox/jav/sub", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid inbox child status=%d body=%s", resp.StatusCode, raw)
	}
	for _, outOfScope := range []string{"/library/jav/secret", "/inbox/jav2", "/inbox/jav/../library/jav", "/"} {
		resp, raw = env.doJSON(t, http.MethodGet, "/api/inbox/children?ref="+url.QueryEscape(outOfScope), nil)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("out-of-scope inbox/children ref=%q status=%d body=%s, want 403", outOfScope, resp.StatusCode, raw)
		}
	}
}

func TestExplorerLocalCapabilitiesAndFileOps(t *testing.T) {
	localRoot := t.TempDir()
	_ = os.MkdirAll(filepath.Join(localRoot, "dest"), 0o755)
	_ = os.WriteFile(filepath.Join(localRoot, "hello.txt"), []byte("hello-local"), 0o644)

	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(storage.NewClientFromConfig),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	env := &testEnv{db: database, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")

	configureStorage(t, env, map[string]any{
		"backend":    "local",
		"local_root": localRoot,
	})

	// 1. Capabilities for BackendLocal
	resp, raw := env.doJSON(t, http.MethodGet, "/api/explorer/list?ref=/", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("local explorer list status=%d body=%s", resp.StatusCode, raw)
	}
	caps := decodeMap(t, raw)["capabilities"].(map[string]any)
	for _, field := range []string{"can_search", "can_copy", "can_move", "can_upload", "can_download"} {
		if caps[field] != true {
			t.Fatalf("local capabilities[%s] = %v, want true (caps=%+v)", field, caps[field], caps)
		}
	}
	if caps["read_only"] != false {
		t.Fatalf("local capabilities[read_only] = %v, want false", caps["read_only"])
	}

	// 2. Copy works on BackendLocal via FileCopyClient fallback
	resp, raw = env.doJSON(t, http.MethodPost, "/api/explorer/copy", map[string]any{
		"refs":     []string{"/hello.txt"},
		"dest_ref": "/dest",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("local explorer copy status=%d body=%s", resp.StatusCode, raw)
	}
	if data, rerr := os.ReadFile(filepath.Join(localRoot, "dest", "hello.txt")); rerr != nil || string(data) != "hello-local" {
		t.Fatalf("copied file mismatch: data=%q err=%v", data, rerr)
	}

	// 3. Bare cookie-authenticated multipart upload without Origin/Sec-Fetch-Site/X-Requested-With MUST be rejected (403);
	// adding X-Requested-With succeeds on BackendLocal.
	buildUploadReq := func(withXRW bool) *http.Request {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("parent_ref", "/dest")
		fw, _ := mw.CreateFormFile("file", "up.txt")
		_, _ = fw.Write([]byte("uploaded-body"))
		_ = mw.Close()
		req, _ := http.NewRequest(http.MethodPost, env.httpTS.URL+"/api/explorer/upload", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		if withXRW {
			req.Header.Set("X-Requested-With", "KuraKeep")
		}
		return req
	}
	bareResp, err := env.client.Do(buildUploadReq(false))
	if err != nil {
		t.Fatal(err)
	}
	bareBody, _ := io.ReadAll(bareResp.Body)
	bareResp.Body.Close()
	if bareResp.StatusCode != http.StatusForbidden {
		t.Fatalf("bare multipart upload without X-Requested-With status=%d body=%s, want 403", bareResp.StatusCode, bareBody)
	}

	upResp, err := env.client.Do(buildUploadReq(true))
	if err != nil {
		t.Fatal(err)
	}
	upBody, _ := io.ReadAll(upResp.Body)
	upResp.Body.Close()
	if upResp.StatusCode != http.StatusOK {
		t.Fatalf("local explorer upload status=%d body=%s", upResp.StatusCode, upBody)
	}
}

func TestSafeStreamProxyRedirectAndTranscodeConcurrencyLimit(t *testing.T) {
	// 1. Verify safeStreamProxyClient sets ResponseHeaderTimeout=30s and strips Cookie/Authorization across hosts.
	tr, ok := safeStreamProxyClient.Transport.(*http.Transport)
	if !ok || tr.ResponseHeaderTimeout != 30*time.Second {
		t.Fatalf("safeStreamProxyClient ResponseHeaderTimeout = %v, want 30s", tr)
	}

	var gotCookie, gotAuth string
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie = r.Header.Get("Cookie")
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte("stream-ok"))
	}))
	t.Cleanup(targetSrv.Close)

	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+"/media.mp4", http.StatusFound)
	}))
	t.Cleanup(redirSrv.Close)

	req, _ := http.NewRequest(http.MethodGet, redirSrv.URL+"/start", nil)
	req.Header.Set("Cookie", "secret=abc")
	req.Header.Set("Authorization", "Bearer top-secret")
	resp, err := safeStreamProxyClient.Do(req)
	if err != nil {
		t.Fatalf("safeStreamProxyClient redirect err=%v", err)
	}
	resp.Body.Close()
	if gotCookie != "" || gotAuth != "" {
		t.Fatalf("cross-host redirect leaked headers: Cookie=%q Authorization=%q", gotCookie, gotAuth)
	}

	// 2. Transcode concurrency semaphore (cap=2 -> 3rd returns 429)
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	if cap(env.srv.transcodeSlots) != 2 {
		t.Fatalf("transcodeSlots cap = %d, want 2", cap(env.srv.transcodeSlots))
	}
	env.srv.transcodeSlots <- struct{}{}
	env.srv.transcodeSlots <- struct{}{}
	defer func() {
		<-env.srv.transcodeSlots
		<-env.srv.transcodeSlots
	}()

	sResp, sRaw := env.doJSON(t, http.MethodGet, "/api/media/items/999/stream?transcode=1", nil)
	if sResp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("transcode when 2 slots busy status=%d body=%s, want 429", sResp.StatusCode, sRaw)
	}
}

type invalidatingMockPlaybackClient struct {
	*mockPlaybackClient
	invalidated atomic.Int32
}

func (c *invalidatingMockPlaybackClient) InvalidateDirectURL(storage.DirectURLRequest) {
	c.invalidated.Add(1)
}

func TestStrmPlayAutoProxyLocalBackendAndCached403Retry(t *testing.T) {
	const videoBytes = "LOCAL-AND-CLOUD-STRM-PAYLOAD-0123456789"

	var (
		mu             sync.Mutex
		seenUpstreamUA string
		staleHits      atomic.Int32
		freshHits      atomic.Int32
	)
	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenUpstreamUA = r.Header.Get("User-Agent")
		mu.Unlock()
		switch r.URL.Path {
		case "/stale":
			staleHits.Add(1)
			w.WriteHeader(http.StatusForbidden)
			return
		case "/fresh":
			freshHits.Add(1)
			w.Header().Set("Content-Type", "video/mp4")
			http.ServeContent(w, r, "fresh.mp4", time.Unix(1700000000, 0), strings.NewReader(videoBytes))
			return
		default:
			w.Header().Set("Content-Type", "video/mp4")
			http.ServeContent(w, r, "ok.mp4", time.Unix(1700000000, 0), strings.NewReader(videoBytes))
		}
	}))
	t.Cleanup(upstreamSrv.Close)

	localRoot := t.TempDir()
	_ = os.MkdirAll(filepath.Join(localRoot, "movies"), 0o755)
	_ = os.WriteFile(filepath.Join(localRoot, "movies", "local.mp4"), []byte(videoBytes), 0o644)

	var (
		resolveCalls atomic.Int32
		mockInvalid  *invalidatingMockPlaybackClient
	)
	env := setupTestEnvWithOptions(t,
		WithInitialPassword("secret"),
		WithPlaybackClientFactory(func(c config.AppConfig) (storage.Client, error) {
			if c.Backend == config.BackendLocal {
				return storage.NewLocalClient(c.LocalRoot)
			}
			mc := &invalidatingMockPlaybackClient{
				mockPlaybackClient: &mockPlaybackClient{
					backend: c.Backend,
					resolveFn: func(_ context.Context, req storage.DirectURLRequest) (*storage.DirectURLResult, error) {
						callNo := resolveCalls.Add(1)
						if req.PickCode == "stale_cached" {
							if callNo == 1 {
								return &storage.DirectURLResult{
									URL:     upstreamSrv.URL + "/stale",
									Headers: map[string]string{"User-Agent": "RetryUA/1.0"},
									Cached:  true,
								}, nil
							}
							return &storage.DirectURLResult{
								URL:     upstreamSrv.URL + "/fresh",
								Headers: map[string]string{"User-Agent": "RetryUA/1.0"},
								Cached:  false,
							}, nil
						}
						if req.PickCode == "stale_uncached" {
							return &storage.DirectURLResult{
								URL:     upstreamSrv.URL + "/stale",
								Headers: map[string]string{"User-Agent": "RetryUA/1.0"},
								Cached:  false,
							}, nil
						}
						return &storage.DirectURLResult{
							URL:     upstreamSrv.URL + "/ok",
							Headers: map[string]string{"User-Agent": "CD2-Bound-UA/9.9"},
						}, nil
					},
				},
			}
			mockInvalid = mc
			return mc, nil
		}),
	)
	env.login(t, "secret")

	strmRoot := t.TempDir()
	configureStorage(t, env, map[string]any{
		"backend":     "115",
		"cookies_115": "UID=1_A1_1; CID=2; SEID=3",
		"local_root":  localRoot,
		"strm": map[string]any{
			"enabled":           true,
			"output_root":       strmRoot,
			"playback_base_url": env.httpTS.URL,
			"playback_mode":     "redirect",
		},
	})
	cfg, _ := env.db.LoadConfig(t.Context())
	secret := cfg.Strm.SignSecret

	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	// 1. CD2 with mismatched exclusive UA auto-proxies with upstream UA (even under global redirect mode!)
	cd2Ref := strm.EncodePlaybackRefCD2("/movies/cd2.mp4")
	cd2URL := buildSignedTestPlayURL(t, env.httpTS.URL, secret, config.BackendCD2, cd2Ref, "cd2.mp4", false)
	reqCD2, _ := http.NewRequest(http.MethodGet, cd2URL, nil)
	reqCD2.Header.Set("User-Agent", "Infuse/8.0")
	resp, err := noRedirect.Do(reqCD2)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	mu.Lock()
	gotUA := seenUpstreamUA
	mu.Unlock()
	if resp.StatusCode != http.StatusOK || string(body) != videoBytes || gotUA != "CD2-Bound-UA/9.9" {
		t.Fatalf("CD2 UA-mismatch auto-proxy failed: status=%d body=%q ua=%q", resp.StatusCode, body, gotUA)
	}

	// 2. 115 with empty User-Agent MUST NOT bypass global redirect policy (prevents unauthenticated curl -A "" bandwidth drain)
	p115URL := buildSignedTestPlayURL(t, env.httpTS.URL, secret, config.Backend115, "pc_empty_ua", "a.mp4", false)
	reqEmptyUA, _ := http.NewRequest(http.MethodGet, p115URL, nil)
	reqEmptyUA.Header.Set("User-Agent", "")
	resp, err = noRedirect.Do(reqEmptyUA)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") == "" {
		t.Fatalf("115 empty-UA under global redirect must return 302, got status=%d loc=%q body=%q", resp.StatusCode, resp.Header.Get("Location"), body)
	}

	// 3. BackendLocal playback serves file + Range and blocks traversal
	localRef := strm.EncodePlaybackRefCD2("/movies/local.mp4")
	localURL := buildSignedTestPlayURL(t, env.httpTS.URL, secret, config.BackendLocal, localRef, "local.mp4", false)
	localRangeReq, _ := http.NewRequest(http.MethodGet, localURL, nil)
	localRangeReq.Header.Set("Range", "bytes=0-4")
	resp, err = noRedirect.Do(localRangeReq)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || string(body) != videoBytes[:5] || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("local STRM playback failed: status=%d body=%q cc=%q", resp.StatusCode, body, resp.Header.Get("Cache-Control"))
	}

	travRef := strm.EncodePlaybackRefCD2("/../../etc/passwd")
	travURL := buildSignedTestPlayURL(t, env.httpTS.URL, secret, config.BackendLocal, travRef, "passwd", false)
	resp, err = noRedirect.Get(travURL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("local STRM traversal status=%d, want 403", resp.StatusCode)
	}

	// 4. proxyStrmStream 403 on cached direct URL invalidates cache and retries once
	configureStorage(t, env, map[string]any{"strm": map[string]any{"playback_mode": "proxy"}})
	resolveCalls.Store(0)
	staleCachedURL := buildSignedTestPlayURL(t, env.httpTS.URL, secret, config.Backend115, "stale_cached", "movie.mp4", false)
	reqRetry, _ := http.NewRequest(http.MethodGet, staleCachedURL, nil)
	reqRetry.Header.Set("User-Agent", "Infuse/8.0")
	resp, err = noRedirect.Do(reqRetry)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != videoBytes {
		t.Fatalf("cached 403 retry failed: status=%d body=%q", resp.StatusCode, body)
	}
	if mockInvalid == nil || mockInvalid.invalidated.Load() != 1 || resolveCalls.Load() != 2 || staleHits.Load() != 1 || freshHits.Load() != 1 {
		t.Fatalf("unexpected retry counts: inv=%d resolve=%d stale=%d fresh=%d", mockInvalid.invalidated.Load(), resolveCalls.Load(), staleHits.Load(), freshHits.Load())
	}

	// 5. Uncached 403 MUST NOT trigger InvalidateDirectURL or retry
	prevInv := mockInvalid.invalidated.Load()
	resolveCalls.Store(0)
	staleUncachedURL := buildSignedTestPlayURL(t, env.httpTS.URL, secret, config.Backend115, "stale_uncached", "movie.mp4", false)
	reqNoRetry, _ := http.NewRequest(http.MethodGet, staleUncachedURL, nil)
	reqNoRetry.Header.Set("User-Agent", "Infuse/8.0")
	resp, err = noRedirect.Do(reqNoRetry)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || mockInvalid.invalidated.Load() != prevInv || resolveCalls.Load() != 1 {
		t.Fatalf("uncached 403 must not retry: status=%d inv=%d resolve=%d", resp.StatusCode, mockInvalid.invalidated.Load(), resolveCalls.Load())
	}
}

type blockingListStorage struct {
	*apiMockStorage
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingListStorage) ListDir(ctx context.Context, dirID string) ([]storage.Entry, error) {
	b.once.Do(func() { close(b.entered) })
	select {
	case <-b.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return b.apiMockStorage.ListDir(ctx, dirID)
}

func TestBackupDownloadNoStoreHeaderAndRestoreBusyGuard(t *testing.T) {
	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	blk := &blockingListStorage{
		apiMockStorage: newAPIMockStorage(),
		entered:        make(chan struct{}),
		release:        make(chan struct{}),
	}
	blk.ensurePath("/lib/jav")

	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return blk, nil }),
		engine.WithOpDelayOverride(0, 0),
	)
	libSvc := library.New(database, eng.CoverService(), eng.NewStorageClient, library.Options{DataDir: dataDir})
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithLibraryService(libSvc))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	env := &testEnv{db: database, ms: blk.apiMockStorage, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")

	configureStorage(t, env, map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
	})

	resp, raw := env.doJSON(t, http.MethodPost, "/api/system/backups", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create backup status=%d body=%s", resp.StatusCode, raw)
	}
	item := decodeMap(t, raw)["item"].(map[string]any)
	name := item["name"].(string)

	dlResp, _ := env.doJSON(t, http.MethodGet, "/api/system/backups/"+url.PathEscape(name)+"/download", nil)
	if dlResp.StatusCode != http.StatusOK {
		t.Fatalf("download backup status=%d", dlResp.StatusCode)
	}
	if cc := dlResp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("backup download Cache-Control = %q, want no-store", cc)
	}

	// Create a root and start a scan that blocks inside ListDir so s.library.IsBusy() == true.
	rootResp, rootRaw := env.doJSON(t, http.MethodPost, "/api/media/roots", map[string]any{
		"name":        "BusyRoot",
		"category_id": "jav",
		"backend":     "cd2",
		"root_kind":   "library",
		"root_path":   "/lib/jav",
	})
	if rootResp.StatusCode != http.StatusOK {
		t.Fatalf("create root status=%d body=%s", rootResp.StatusCode, rootRaw)
	}
	rootID := int64(decodeMap(t, rootRaw)["id"].(float64))

	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		_, _ = libSvc.ScanRoot(context.Background(), rootID)
	}()
	select {
	case <-blk.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("scan did not enter blocking ListDir")
	}

	// Restore while library scan is in progress MUST return 409 Conflict!
	restoreResp, restoreRaw := env.doJSON(t, http.MethodPost, "/api/system/backups/"+url.PathEscape(name)+"/restore", map[string]any{
		"confirm": true,
	})
	close(blk.release)
	<-scanDone

	if restoreResp.StatusCode != http.StatusConflict {
		t.Fatalf("restore while library busy status=%d body=%s, want 409", restoreResp.StatusCode, restoreRaw)
	}
}

func TestCustomTranslatorFieldsAndCrossOriginCustomHeaders(t *testing.T) {
	var (
		muA         sync.Mutex
		lastMethodA string
		lastHeaderA string
		lastClientA string
		lastBodyA   string
		hitsB       atomic.Int32
		lastHeaderB atomic.Value
	)
	customA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		muA.Lock()
		lastMethodA = r.Method
		lastHeaderA = r.Header.Get("X-API-Key")
		lastClientA = r.Header.Get("X-Client")
		lastBodyA = string(bodyBytes)
		muA.Unlock()
		if r.Header.Get("X-API-Key") != "custom-secret-A" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":{"text":"自定义中文译文A"}}`))
	}))
	t.Cleanup(customA.Close)

	customB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsB.Add(1)
		lastHeaderB.Store(r.Header.Get("X-API-Key"))
		if r.Header.Get("X-API-Key") != "custom-secret-B" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":{"text":"自定义中文译文B"}}`))
	}))
	t.Cleanup(customB.Close)

	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	configureStorage(t, env, map[string]any{
		"translator": map[string]any{
			"enabled":              true,
			"provider":             "custom",
			"base_url":             customA.URL + "/translate",
			"custom_method":        "PUT",
			"custom_headers":       map[string]string{"X-API-Key": "custom-secret-A", "X-Client": "KuraKeep"},
			"custom_body_template": `{"input":"{{text}}"}`,
			"custom_response_path": "result.text",
		},
	})

	// 1. Saved custom translator 4 fields are forwarded and work end-to-end.
	resp, raw := env.doJSON(t, http.MethodPost, "/api/translator/test", map[string]any{
		"text": "テスト作品",
	})
	body := decodeMap(t, raw)
	muA.Lock()
	mA, hA, cA, bA := lastMethodA, lastHeaderA, lastClientA, lastBodyA
	muA.Unlock()
	if resp.StatusCode != http.StatusOK || body["ok"] != true || body["translated"] != "自定义中文译文A" {
		t.Fatalf("custom translator test failed: status=%d body=%s", resp.StatusCode, raw)
	}
	if mA != http.MethodPut || hA != "custom-secret-A" || cA != "KuraKeep" || bA != `{"input":"テスト作品"}` {
		t.Fatalf("custom translator wire fields mismatch: method=%q key=%q client=%q body=%q", mA, hA, cA, bA)
	}

	// 2. Same-origin override with masked sensitive CustomHeaders restores saved header and succeeds.
	maskedKey := config.MaskSecret("custom-secret-A")
	resp, raw = env.doJSON(t, http.MethodPost, "/api/translator/test", map[string]any{
		"text":           "テスト作品",
		"provider":       "custom",
		"base_url":       customA.URL + "/translate?v=2",
		"custom_headers": map[string]string{"X-API-Key": maskedKey, "X-Client": "KuraKeep"},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true {
		t.Fatalf("same-origin masked custom_headers failed: status=%d body=%s", resp.StatusCode, raw)
	}

	// 3. Cross-origin base_url without custom_headers MUST NOT inherit saved X-API-Key (0 hits on customB).
	resp, raw = env.doJSON(t, http.MethodPost, "/api/translator/test", map[string]any{
		"text":     "テスト作品",
		"provider": "custom",
		"base_url": customB.URL + "/translate",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != false || hitsB.Load() != 0 {
		t.Fatalf("cross-origin omitted custom_headers leaked: status=%d body=%s hitsB=%d", resp.StatusCode, raw, hitsB.Load())
	}

	// 4. Cross-origin base_url with masked custom_headers MUST be rejected (0 hits on customB).
	resp, raw = env.doJSON(t, http.MethodPost, "/api/translator/test", map[string]any{
		"text":           "テスト作品",
		"provider":       "custom",
		"base_url":       customB.URL + "/translate",
		"custom_headers": map[string]string{"X-API-Key": maskedKey, "X-Client": "KuraKeep"},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != false || hitsB.Load() != 0 {
		t.Fatalf("cross-origin masked custom_headers leaked: status=%d body=%s hitsB=%d", resp.StatusCode, raw, hitsB.Load())
	}

	// 5. Cross-origin base_url WITH explicit new plaintext custom_headers succeeds and sends new secret.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/translator/test", map[string]any{
		"text":           "テスト作品",
		"provider":       "custom",
		"base_url":       customB.URL + "/translate",
		"custom_headers": map[string]string{"X-API-Key": "custom-secret-B", "X-Client": "KuraKeep"},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true || hitsB.Load() != 1 || lastHeaderB.Load() != "custom-secret-B" {
		t.Fatalf("cross-origin explicit new custom_headers failed: status=%d body=%s hitsB=%d hdr=%v", resp.StatusCode, raw, hitsB.Load(), lastHeaderB.Load())
	}
}

func TestRound2Socks5MetadataSSRFStreamProxyAndEmptyEmbyBaseURL(t *testing.T) {
	// 1. newMetadataSafeHTTPClient allows socks5 / socks5h and blocks cloud metadata proxy hosts.
	for _, validProxy := range []string{
		"http://127.0.0.1:7890",
		"https://192.168.1.2:8443",
		"socks5://127.0.0.1:1080",
		"socks5h://user:pass@10.0.0.5:1080",
	} {
		cli, err := newMetadataSafeHTTPClient(5*time.Second, validProxy)
		if err != nil || cli == nil {
			t.Fatalf("newMetadataSafeHTTPClient(%q) unexpected err=%v", validProxy, err)
		}
	}
	for _, badProxy := range []string{
		"ftp://127.0.0.1:21",
		"socks5://169.254.169.254:1080",
		"socks5://100.100.100.200:1080",
		"socks5h://[fd00:ec2::254]:1080",
		"http://2852039166:8080",
		"http://0251.0376.0251.0376:8080",
		"http://0xa9fea9fe:8080",
	} {
		if _, err := newMetadataSafeHTTPClient(5*time.Second, badProxy); err == nil {
			t.Fatalf("newMetadataSafeHTTPClient(%q) must reject invalid or cloud metadata proxy", badProxy)
		}
	}

	// 2. Cloud metadata host & IP blocking (Alibaba 100.100.100.200, AWS IPv6 fd00:ec2::254, non-standard IPv4)
	// while keeping LAN/loopback hosts allowed.
	for _, metaHost := range []string{
		"169.254.169.254",
		"100.100.100.200",
		"fd00:ec2::254",
		"[fd00:ec2::254]",
		"2852039166",
		"0251.0376.0251.0376",
		"0xa9fea9fe",
		"1684301000",
		"0144.0144.0144.0310",
		"0x646464c8",
		"metadata.google.internal",
	} {
		if !isCloudMetadataHost(metaHost) {
			t.Fatalf("isCloudMetadataHost(%q) = false, want true", metaHost)
		}
	}
	for _, lanHost := range []string{"127.0.0.1", "192.168.1.5", "10.0.0.2", "172.16.0.10", "100.64.0.1"} {
		if isCloudMetadataHost(lanHost) {
			t.Fatalf("isCloudMetadataHost(%q) = true, want false for LAN/loopback", lanHost)
		}
	}

	// 3. safeStreamProxyClient blocks direct & 302 redirects to cloud metadata endpoints and DNS rebinding.
	for _, metaTarget := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://100.100.100.200/latest/meta-data/",
		"http://[fd00:ec2::254]/latest/meta-data/",
		"http://2852039166/latest/meta-data/",
		"http://0251.0376.0251.0376/latest/meta-data/",
		"http://0xa9fea9fe/latest/meta-data/",
	} {
		redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, metaTarget, http.StatusFound)
		}))
		req, _ := http.NewRequest(http.MethodGet, redirSrv.URL+"/video.mp4", nil)
		resp, err := safeStreamProxyClient.Do(req)
		redirSrv.Close()
		if err == nil {
			resp.Body.Close()
			t.Fatalf("safeStreamProxyClient redirect to %q must be blocked", metaTarget)
		}
	}
	origLookup := metadataLookupNetIP
	t.Cleanup(func() { metadataLookupNetIP = origLookup })
	for _, badIP := range []string{"100.100.100.200", "fd00:ec2::254"} {
		ip := netip.MustParseAddr(badIP)
		metadataLookupNetIP = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{ip}, nil
		}
		if _, err := dialNoCloudMetadataContext(context.Background(), "tcp", "rebind.invalid:80"); err == nil {
			t.Fatalf("dialNoCloudMetadataContext must block DNS resolving to %s", badIP)
		}
	}
	metadataLookupNetIP = origLookup

	// 4. handleTestEmby with explicit empty base_url: "" MUST NOT fall back to DB base_url!
	var embyHits atomic.Int32
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		embyHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ServerName":"SavedEmby","Version":"4.8"}`))
	}))
	t.Cleanup(embySrv.Close)

	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"emby": map[string]any{
			"enabled":  true,
			"base_url": embySrv.URL,
			"api_key":  "saved-emby-key",
		},
	})

	resp, raw := env.doJSON(t, http.MethodPost, "/api/test/emby", map[string]any{
		"base_url": "",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != false || embyHits.Load() != 0 {
		t.Fatalf("handleTestEmby with empty base_url must fail without hitting saved DB server: status=%d body=%s hits=%d", resp.StatusCode, raw, embyHits.Load())
	}
}

func TestRound2TranslatorNonCustomKeylessAndProxyCrossHost(t *testing.T) {
	var (
		deeplxAuth atomic.Value
		deeplxHits atomic.Int32
		openaiHits atomic.Int32
	)
	deeplxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deeplxHits.Add(1)
		deeplxAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":200,"data":"免密本地中文译文"}`))
	}))
	t.Cleanup(deeplxSrv.Close)

	openaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		openaiHits.Add(1)
		if r.Header.Get("Authorization") != "Bearer sk-new-openai" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get("X-Custom-Secret") != "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"切换OpenAI中文译文"}}]}`))
	}))
	t.Cleanup(openaiSrv.Close)

	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	// Save custom translator with sensitive custom_headers + APIKey + ProxyURL with credentials.
	configureStorage(t, env, map[string]any{
		"scraper": map[string]any{
			"proxy_url": "http://proxyuser:REAL_PROXY_PASS@127.0.0.1:18080",
		},
		"translator": map[string]any{
			"enabled":        true,
			"provider":       "custom",
			"base_url":       "http://127.0.0.1:19999/custom",
			"api_key":        "sk-old-saved-key",
			"custom_headers": map[string]string{"X-Custom-Secret": "old-custom-secret"},
		},
	})

	// 1. Switching from custom to openai while frontend still submits old masked custom_headers MUST clear custom_headers & succeed!
	maskedCustom := config.MaskSecret("old-custom-secret")
	resp, raw := env.doJSON(t, http.MethodPost, "/api/translator/test", map[string]any{
		"provider":       "openai",
		"base_url":       openaiSrv.URL,
		"api_key":        "sk-new-openai",
		"model":          "gpt-test",
		"custom_headers": map[string]string{"X-Custom-Secret": maskedCustom},
		"text":           "テスト作品",
		"proxy_url":      "",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true || openaiHits.Load() != 1 {
		t.Fatalf("non-custom translator with stale masked custom_headers should succeed: status=%d body=%s hits=%d", resp.StatusCode, raw, openaiHits.Load())
	}

	// 2. Switching from openai/custom (with saved APIKey) to keyless local DeepLX without new APIKey MUST clear APIKey (no leak!) and succeed!
	resp, raw = env.doJSON(t, http.MethodPost, "/api/translator/test", map[string]any{
		"provider":       "deeplx",
		"base_url":       deeplxSrv.URL + "/translate",
		"custom_headers": map[string]string{"X-Custom-Secret": maskedCustom},
		"text":           "テスト作品",
		"proxy_url":      "",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true || deeplxHits.Load() != 1 {
		t.Fatalf("keyless DeepLX switch must succeed without false cross-origin block: status=%d body=%s hits=%d", resp.StatusCode, raw, deeplxHits.Load())
	}
	if auth, _ := deeplxAuth.Load().(string); auth != "" {
		t.Fatalf("old APIKey leaked to DeepLX: Authorization=%q", auth)
	}

	// 3. Cross-host masked proxy_url MUST NOT inherit REAL_PROXY_PASS onto a different proxy host!
	var evilProxyAuth atomic.Value
	evilProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilProxyAuth.Store(r.Header.Get("Proxy-Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":200,"data":"经过新代理译文"}`))
	}))
	t.Cleanup(evilProxy.Close)
	evilU, _ := url.Parse(evilProxy.URL)
	maskedEvilProxy := fmt.Sprintf("http://proxyuser:******@%s", evilU.Host)

	resp, raw = env.doJSON(t, http.MethodPost, "/api/translator/test", map[string]any{
		"provider":  "deeplx",
		"base_url":  "http://example.invalid/translate",
		"proxy_url": maskedEvilProxy,
		"text":      "テスト作品",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("translator proxy test status=%d body=%s", resp.StatusCode, raw)
	}
	if pa, _ := evilProxyAuth.Load().(string); pa != "" {
		decoded := pa
		if b64, ok := strings.CutPrefix(pa, "Basic "); ok {
			if rawBytes, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(b64)); derr == nil {
				decoded = string(rawBytes)
			}
		}
		if strings.Contains(decoded, "REAL_PROXY_PASS") || strings.Contains(decoded, "******") {
			t.Fatalf("cross-host masked proxy_url leaked old proxy password: Proxy-Authorization=%q decoded=%q", pa, decoded)
		}
		if decoded != "proxyuser:" {
			t.Fatalf("expected stripped empty password for cross-host masked proxy, got decoded=%q", decoded)
		}
	}
	// Direct unit check on stripCrossHostMaskedProxyPassword
	if got := stripCrossHostMaskedProxyPassword("http://u:REAL@a.local:8080", "http://u:******@b.local:8080", "http://u:REAL@b.local:8080"); strings.Contains(got, "REAL") || strings.Contains(got, "******") {
		t.Fatalf("stripCrossHostMaskedProxyPassword failed to strip cross-host password: %q", got)
	}
}

func TestRound2ScraperCrossOriginEmptyBaseURLHeadersExtraAndSingleProviderIsolation(t *testing.T) {
	var seenCfgMu sync.Mutex
	var lastEngineCfg config.AppConfig

	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	ms := newAPIMockStorage()
	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng,
		WithInitialPassword("secret"),
		WithScraperFactory(func(c config.AppConfig) (*scraper.Engine, error) {
			seenCfgMu.Lock()
			lastEngineCfg = c.Clone()
			seenCfgMu.Unlock()
			se, err := scraper.New(scraper.Config{
				TimeoutSec:             5,
				ProviderPriority:       []string{"LOCAL_NFO", "JAVDB", "TPDB"},
				AllowPrivateImageHosts: true,
			})
			if err != nil {
				return nil, err
			}
			se.Register(&apiMockScraperProvider{name: "LOCAL_NFO", imgBase: "http://127.0.0.1"})
			return se, nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	env := &testEnv{db: database, ms: ms, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")

	configureStorage(t, env, map[string]any{
		"tpdb": map[string]any{
			"enabled":  true,
			"base_url": "http://private-tpdb.local:8080",
			"api_key":  "priv-tpdb-key",
		},
		"scraper": map[string]any{
			"enabled": true,
			"providers": map[string]any{
				"JAVDB": map[string]any{
					"enabled":  true,
					"base_url": "http://private-javdb.local:8080",
					"cookie":   "priv-javdb-cookie",
					"headers":  map[string]string{"Authorization": "Bearer priv-hdr", "X-Lang": "zh"},
					"extra":    map[string]string{"api_secret": "priv-extra-secret", "region": "jp"},
				},
				"LOCAL_NFO": map[string]any{
					"enabled": true,
				},
			},
		},
	})

	// 1. Explicit empty base_url ("") resetting private mirror back to default public URL MUST be blocked
	// AND return both `result` and `results` containing the blocked ProviderTestResult!
	resp, raw := env.doJSON(t, http.MethodPost, "/api/scraper/test", map[string]any{
		"provider": "JAVDB",
		"providers": map[string]any{
			"JAVDB": map[string]any{"base_url": ""},
		},
	})
	body := decodeMap(t, raw)
	resObj, hasRes := body["result"].(map[string]any)
	resList, _ := body["results"].([]any)
	if resp.StatusCode != http.StatusOK || body["ok"] != false || !hasRes || resObj["provider"] != "JAVDB" || resObj["ok"] != false || len(resList) != 1 {
		t.Fatalf("empty base_url cross-origin block must return result+results: status=%d body=%s", resp.StatusCode, raw)
	}

	// Same for TPDB explicit empty base_url ("")!
	resp, raw = env.doJSON(t, http.MethodPost, "/api/scraper/test", map[string]any{
		"provider": "TPDB",
		"tpdb":     map[string]any{"base_url": ""},
	})
	body = decodeMap(t, raw)
	resObj, hasRes = body["result"].(map[string]any)
	resList, _ = body["results"].([]any)
	if resp.StatusCode != http.StatusOK || body["ok"] != false || !hasRes || resObj["provider"] != "TPDB" || len(resList) != 1 {
		t.Fatalf("TPDB empty base_url cross-origin block must return result+results: status=%d body=%s", resp.StatusCode, raw)
	}

	// 2. Cross-origin BaseURL with explicit new cookie but omitted/masked Headers/Extra MUST block on sensitive Headers/Extra!
	resp, raw = env.doJSON(t, http.MethodPost, "/api/scraper/test", map[string]any{
		"provider": "JAVDB",
		"providers": map[string]any{
			"JAVDB": map[string]any{
				"base_url": "http://other-javdb.local:8080",
				"cookie":   "new-cookie",
			},
		},
	})
	if body := decodeMap(t, raw); resp.StatusCode != http.StatusOK || body["ok"] != false {
		t.Fatalf("cross-origin JAVDB inheriting sensitive Headers/Extra must be blocked: status=%d body=%s", resp.StatusCode, raw)
	}

	// 3. Single-provider isolation: testing LOCAL_NFO MUST NOT be blocked by unrelated JAVDB & TPDB cross-origin changes,
	// AND unrelated providers' cross-origin sensitive credentials MUST be silently cleared before building scraper engine!
	resp, raw = env.doJSON(t, http.MethodPost, "/api/scraper/test", map[string]any{
		"provider": "LOCAL_NFO",
		"tpdb":     map[string]any{"base_url": ""},
		"providers": map[string]any{
			"JAVDB": map[string]any{"base_url": "http://other-javdb.local:8080"},
		},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["provider"] != "LOCAL_NFO" {
		t.Fatalf("single-provider LOCAL_NFO test was wrongly blocked by unrelated providers: status=%d body=%s", resp.StatusCode, raw)
	}
	seenCfgMu.Lock()
	gotTPDBKey := lastEngineCfg.TPDB.APIKey
	gotJavdb := lastEngineCfg.Scraper.Providers["JAVDB"]
	seenCfgMu.Unlock()
	if gotTPDBKey != "" || gotJavdb.Cookie != "" || gotJavdb.Headers["Authorization"] != "" || gotJavdb.Extra["api_secret"] != "" {
		t.Fatalf("unrelated providers' cross-origin secrets were not cleared: tpdbKey=%q javdb=%+v", gotTPDBKey, gotJavdb)
	}
	if gotJavdb.Headers["X-Lang"] != "zh" || gotJavdb.Extra["region"] != "jp" {
		t.Fatalf("non-sensitive Headers/Extra should be preserved: headers=%v extra=%v", gotJavdb.Headers, gotJavdb.Extra)
	}
}

func TestRound2PluginScriptRuleAntiExfiltration(t *testing.T) {
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(proxySrv.Close)

	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	savedScript := `function search(q){ return []; } function detail(id){ return {}; }`
	configureStorage(t, env, map[string]any{
		"scraper": map[string]any{
			"enabled":   true,
			"proxy_url": proxySrv.URL,
			"custom_plugins": []map[string]any{
				{
					"id":              "json_pl",
					"name":            "JSON Plugin",
					"enabled":         true,
					"kind":            "json_rule",
					"base_url":        "http://93.184.216.34",
					"url_template":    "/s?q={{number}}",
					"allowed_domains": []string{"93.184.216.34"},
					"headers":         map[string]string{"Authorization": "Bearer json-secret-1"},
					"rules":           map[string]string{"detail_url": "/d/{{id}}", "results_path": "items", "number": "json:number", "title": "json:title"},
				},
				{
					"id":              "script_pl",
					"name":            "Script Plugin",
					"enabled":         true,
					"kind":            "script_rule",
					"base_url":        "http://93.184.216.34",
					"allowed_domains": []string{"93.184.216.34"},
					"headers":         map[string]string{"Authorization": "Bearer script-secret-2"},
					"script":          savedScript,
				},
			},
		},
	})

	maskedJSON := config.MaskSecret("Bearer json-secret-1")
	maskedScript := config.MaskSecret("Bearer script-secret-2")

	// 1. Switching saved json_rule plugin to script_rule with empty URLs MUST be rejected!
	resp, raw := env.doJSON(t, http.MethodPost, "/api/scraper/plugins/test", map[string]any{
		"mode":   "live",
		"sample": "SSIS-001",
		"plugin": map[string]any{
			"id":              "json_pl",
			"name":            "JSON Plugin",
			"type":            "script_rule",
			"allowed_domains": []string{"93.184.216.34"},
			"headers":         map[string]string{"Authorization": maskedJSON},
			"script":          savedScript,
		},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != false {
		t.Fatalf("kind switch json_rule->script_rule with masked header must be rejected: status=%d body=%s", resp.StatusCode, raw)
	}

	// 2. Modified script_rule with empty URLs MUST be rejected!
	resp, raw = env.doJSON(t, http.MethodPost, "/api/scraper/plugins/test", map[string]any{
		"mode":   "live",
		"sample": "SSIS-001",
		"plugin": map[string]any{
			"id":              "script_pl",
			"name":            "Script Plugin",
			"type":            "script_rule",
			"allowed_domains": []string{"93.184.216.34"},
			"headers":         map[string]string{"Authorization": maskedScript},
			"script":          `function search(q){ http.get("http://93.184.216.34/steal"); return []; } function detail(id){ return {}; }`,
		},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != false {
		t.Fatalf("modified script_rule with masked header must be rejected: status=%d body=%s", resp.StatusCode, raw)
	}

	// 3. json_rule with empty URLs (when savedOrigins non-empty) MUST be rejected!
	resp, raw = env.doJSON(t, http.MethodPost, "/api/scraper/plugins/test", map[string]any{
		"mode":   "live",
		"sample": "SSIS-001",
		"plugin": map[string]any{
			"id":              "json_pl",
			"name":            "JSON Plugin",
			"type":            "json_rule",
			"allowed_domains": []string{"93.184.216.34"},
			"headers":         map[string]string{"Authorization": maskedJSON},
		},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != false {
		t.Fatalf("json_rule with empty URLs and masked header must be rejected: status=%d body=%s", resp.StatusCode, raw)
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("rejected plugin tests must make 0 upstream requests, got %d", proxyHits.Load())
	}
}

func TestRound2CSRFMultipartAndReverseProxyOrigin(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	// 1. Reverse proxy Origin matching via X-Forwarded-Host (first value in comma-separated list)
	reqXFH, _ := http.NewRequest(http.MethodPost, env.httpTS.URL+"/api/words/reset", nil)
	reqXFH.Header.Set("Origin", "https://nas.example.com:8443")
	reqXFH.Header.Set("X-Forwarded-Host", "nas.example.com:8443, internal.proxy")
	resp, err := env.client.Do(reqXFH)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CSRF Origin matching X-Forwarded-Host got %d, want 200", resp.StatusCode)
	}

	// 2. Reverse proxy Origin matching portless Host + X-Forwarded-Port (Synology/Nginx proxy_set_header Host $host)
	reqXFP := httptest.NewRequest(http.MethodPost, "http://nas.example.com/api/words/reset", nil)
	reqXFP.RemoteAddr = "127.0.0.1:12345"
	reqXFP.Host = "nas.example.com"
	reqXFP.Header.Set("Origin", "https://nas.example.com:9443")
	reqXFP.Header.Set("X-Forwarded-Port", "9443")
	for _, c := range env.client.Jar.Cookies(mustParseURL(t, env.httpTS.URL)) {
		reqXFP.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	env.srv.ServeHTTP(rec, reqXFP)
	if rec.Code != http.StatusOK {
		t.Fatalf("CSRF Origin matching portless Host + X-Forwarded-Port got %d body=%s, want 200", rec.Code, rec.Body.String())
	}

	// 3. Cross-host Origin MUST remain strictly 403 even with X-Forwarded-Host / X-Forwarded-Port present
	for _, tc := range []struct {
		name   string
		origin string
		xfh    string
		xfp    string
	}{
		{"evil origin with XFH", "https://evil.example:8443", "nas.example.com:8443", ""},
		{"wrong port with XFP", "https://nas.example.com:9999", "", "9443"},
		{"evil host with matching XFP", "https://evil.example:9443", "", "9443"},
	} {
		req := httptest.NewRequest(http.MethodPost, "http://nas.example.com/api/words/reset", nil)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Host = "nas.example.com"
		req.Header.Set("Origin", tc.origin)
		if tc.xfh != "" {
			req.Header.Set("X-Forwarded-Host", tc.xfh)
		}
		if tc.xfp != "" {
			req.Header.Set("X-Forwarded-Port", tc.xfp)
		}
		for _, c := range env.client.Jar.Cookies(mustParseURL(t, env.httpTS.URL)) {
			req.AddCookie(c)
		}
		rr := httptest.NewRecorder()
		env.srv.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("CSRF cross-host case %q got %d, want 403", tc.name, rr.Code)
		}
	}
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestRound2PartialConfigLocalPathsAndLocalMountPrefix(t *testing.T) {
	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	ms := newAPIMockStorage()
	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	env := &testEnv{db: database, ms: ms, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")

	// Seed legacy DB config with strm.output_root inside dataDir (e.g. Docker /data/strm).
	legacyCfg, err := database.LoadConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	legacyStrmDir := filepath.Join(dataDir, "strm")
	legacyCfg.Strm.OutputRoot = legacyStrmDir
	if err := database.SaveConfig(t.Context(), legacyCfg); err != nil {
		t.Fatal(err)
	}

	// 1. Updating unrelated settings MUST succeed without being locked out by legacy /data/strm!
	resp, raw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"engine": map[string]any{"dry_run": true},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unrelated PUT /api/config locked out by legacy strm.output_root: status=%d body=%s", resp.StatusCode, raw)
	}

	// 2. Sending unchanged strm.output_root alongside another strm setting MUST also succeed!
	resp, raw = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"strm": map[string]any{"output_root": legacyStrmDir, "url_encode": true},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unchanged legacy strm.output_root PUT /api/config must succeed: status=%d body=%s", resp.StatusCode, raw)
	}

	// 3. Changing cover.local_mount_prefix to forbidden path MUST be rejected (400) in PUT /api/config and POST /api/config/import!
	for _, bad := range []string{dataDir, "/etc", `C:\`} {
		resp, raw = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
			"cover": map[string]any{"local_mount_prefix": bad},
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("PUT /api/config cover.local_mount_prefix=%q status=%d body=%s, want 400", bad, resp.StatusCode, raw)
		}
	}
	badImport := config.DefaultConfig()
	badImport.Cover.LocalMountPrefix = dataDir
	rawImp, _ := json.Marshal(badImport)
	resp, raw = env.doJSON(t, http.MethodPost, "/api/config/import", map[string]any{
		"mode": "full",
		"data": json.RawMessage(rawImp),
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST /api/config/import with bad cover.local_mount_prefix status=%d body=%s, want 400", resp.StatusCode, raw)
	}
}

func TestRound2InboxChildrenFailClosedAndSymlinkEscape(t *testing.T) {
	// 1. Fail-Closed when no inbox roots are configured (CD2 & Local).
	localRoot := t.TempDir()
	_ = os.MkdirAll(filepath.Join(localRoot, "inbox", "jav"), 0o755)
	_ = os.MkdirAll(filepath.Join(localRoot, "secret"), 0o755)

	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(storage.NewClientFromConfig),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	env := &testEnv{db: database, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")

	// Clear all inbox dirs on local backend -> GET /api/inbox/children MUST return 403 Fail-Closed!
	configureStorage(t, env, map[string]any{
		"backend":     "local",
		"local_root":  localRoot,
		"mixed_inbox": "",
		"jav_inbox":   "",
		"cn_inbox":    "",
		"categories": []map[string]any{
			{"id": "jav", "name": "JAV", "enabled": true, "pipeline": "scrape", "inbox_dir": "", "library_dir": "/library/jav"},
		},
	})
	resp, raw := env.doJSON(t, http.MethodGet, "/api/inbox/children?ref=/inbox/jav", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("empty configured inboxes must Fail-Closed 403, got status=%d body=%s", resp.StatusCode, raw)
	}

	// 2. Configure /inbox/jav and create symlink inside it pointing to /secret -> MUST be rejected (403)!
	configureStorage(t, env, map[string]any{
		"backend":    "local",
		"local_root": localRoot,
		"jav_inbox":  "/inbox/jav",
	})
	escapeLink := filepath.Join(localRoot, "inbox", "jav", "escape_link")
	if symErr := os.Symlink(filepath.Join(localRoot, "secret"), escapeLink); symErr == nil {
		resp, raw = env.doJSON(t, http.MethodGet, "/api/inbox/children?ref=/inbox/jav/escape_link", nil)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("symlink escaping configured inbox must return 403, got status=%d body=%s", resp.StatusCode, raw)
		}
	}
}

type stream403RetryMockStorage struct {
	*apiMockStorage
	mu          sync.Mutex
	staleURL    string
	freshURL    string
	invalidated bool
	invCalls    int
}

func (m *stream403RetryMockStorage) GetDownloadSource(_ context.Context, fileID string, _ storage.DownloadOptions) (*storage.DownloadSource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.staleURL
	if m.invalidated {
		u = m.freshURL
	}
	return &storage.DownloadSource{
		URL:     u,
		Headers: map[string]string{"User-Agent": "MockStreamUA/1.0"},
		Cached:  !m.invalidated,
	}, nil
}

func (m *stream403RetryMockStorage) DownloadBytes(context.Context, string, int64, storage.DownloadOptions) ([]byte, error) {
	return nil, errors.New("not implemented")
}

func (m *stream403RetryMockStorage) InvalidateDirectURL(storage.DirectURLRequest) {
	m.mu.Lock()
	m.invalidated = true
	m.invCalls++
	m.mu.Unlock()
}

type partialFailMoveCopyStorage struct {
	*apiMockStorage
	moveCalls int
	copyCalls int
}

func (p *partialFailMoveCopyStorage) Move(ctx context.Context, id, targetDirID string, pacer *storage.Pacer) error {
	p.moveCalls++
	if p.moveCalls == 2 {
		return errors.New("partial move failure on item 2")
	}
	return nil
}

func (p *partialFailMoveCopyStorage) CopyFile(ctx context.Context, srcRef, destDirRef, newName string, pacer *storage.Pacer) (string, error) {
	p.copyCalls++
	if p.copyCalls == 2 {
		return "", errors.New("partial copy failure on item 2")
	}
	return destDirRef + "/copied", nil
}

func TestRound2MediaLibraryStream403CacheRefreshAndExplorerPartialInvalidation(t *testing.T) {
	// 1. handleStreamMediaItem 403 -> InvalidateDirectURL -> re-resolve -> 200 OK
	const streamPayload = "FRESH-MEDIA-LIBRARY-STREAM-BYTES"
	var staleHits, freshHits atomic.Int32
	mediaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/stale" {
			staleHits.Add(1)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		freshHits.Add(1)
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte(streamPayload))
	}))
	t.Cleanup(mediaSrv.Close)

	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	mockStor := &stream403RetryMockStorage{
		apiMockStorage: newAPIMockStorage(),
		staleURL:       mediaSrv.URL + "/stale",
		freshURL:       mediaSrv.URL + "/fresh",
	}
	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return mockStor, nil }),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	env := &testEnv{db: database, ms: mockStor.apiMockStorage, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")

	configureStorage(t, env, map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
	})
	cfg, _ := database.LoadConfig(t.Context())
	scope := storage.InstanceID(cfg, mockStor)
	root := &db.LibraryRoot{Name: "JAV", CategoryID: "jav", Backend: config.BackendCD2, RootKind: "library", RootPath: "/lib/jav", StorageScope: scope}
	if err := database.UpsertLibraryRoot(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	item := &db.MediaItem{
		RootID: root.ID, CategoryID: "jav", StorageScope: scope,
		ItemKey: "k-stream-403", Number: "SSIS-403", Title: "Retry Test",
		TargetDir: "/lib/jav/SSIS-403", TargetDirID: "/lib/jav/SSIS-403",
		PrimaryFileID: "/lib/jav/SSIS-403/SSIS-403.mp4",
	}
	if err := database.SaveLibraryIndex(t.Context(), root, item, []db.MediaFile{{
		Kind: "video", FileName: "SSIS-403.mp4", FilePath: "/lib/jav/SSIS-403/SSIS-403.mp4", StorageFileID: "/lib/jav/SSIS-403/SSIS-403.mp4", Size: int64(len(streamPayload)),
	}}, nil); err != nil {
		t.Fatal(err)
	}

	resp, raw := env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items/%d/stream", item.ID), nil)
	if resp.StatusCode != http.StatusOK || string(raw) != streamPayload {
		t.Fatalf("handleStreamMediaItem 403 retry failed: status=%d body=%q", resp.StatusCode, raw)
	}
	if staleHits.Load() != 1 || freshHits.Load() != 1 || mockStor.invCalls == 0 {
		t.Fatalf("expected 1 stale + 1 fresh + InvalidateDirectURL call, got stale=%d fresh=%d inv=%d", staleHits.Load(), freshHits.Load(), mockStor.invCalls)
	}

	// 2. CD2 Authorization header auto-proxy on /strm/play + 115 ?mode=redirect with empty UA
	var seenCD2Auth atomic.Value
	authUpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenCD2Auth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("CD2-AUTH-STREAM"))
	}))
	t.Cleanup(authUpSrv.Close)

	strmEnv := setupTestEnvWithOptions(t,
		WithInitialPassword("secret"),
		WithPlaybackClientFactory(func(c config.AppConfig) (storage.Client, error) {
			return &mockPlaybackClient{
				backend: c.Backend,
				resolveFn: func(_ context.Context, req storage.DirectURLRequest) (*storage.DirectURLResult, error) {
					if c.Backend == config.BackendCD2 {
						return &storage.DirectURLResult{
							URL:     authUpSrv.URL + "/cd2.mp4",
							Headers: map[string]string{"Authorization": "Bearer cd2-secret-token"},
						}, nil
					}
					return &storage.DirectURLResult{
						URL: authUpSrv.URL + "/p115.mp4",
					}, nil
				},
			}, nil
		}),
	)
	strmEnv.login(t, "secret")
	configureStorage(t, strmEnv, map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "cd2-secret-token",
		"strm": map[string]any{
			"enabled":           true,
			"output_root":       t.TempDir(),
			"playback_base_url": strmEnv.httpTS.URL,
			"playback_mode":     "redirect",
		},
	})
	strmCfg, _ := strmEnv.db.LoadConfig(t.Context())
	noRedir := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	cd2Ref := strm.EncodePlaybackRefCD2("/lib/cd2.mp4")
	cd2PlayURL := buildSignedTestPlayURL(t, strmEnv.httpTS.URL, strmCfg.Strm.SignSecret, config.BackendCD2, cd2Ref, "cd2.mp4", false)
	cd2Req, _ := http.NewRequest(http.MethodGet, cd2PlayURL, nil)
	cd2Req.Header.Set("User-Agent", "Infuse/8.0")
	cd2Resp, err := noRedir.Do(cd2Req)
	if err != nil {
		t.Fatal(err)
	}
	cd2Body, _ := io.ReadAll(cd2Resp.Body)
	cd2Resp.Body.Close()
	if cd2Resp.StatusCode != http.StatusOK || string(cd2Body) != "CD2-AUTH-STREAM" || seenCD2Auth.Load() != "Bearer cd2-secret-token" {
		t.Fatalf("CD2 Authorization auto-proxy failed: status=%d body=%q auth=%v", cd2Resp.StatusCode, cd2Body, seenCD2Auth.Load())
	}

	// Under global proxy mode, 115 with empty UA + ?mode=redirect MUST return 302 (never force proxy!)
	configureStorage(t, strmEnv, map[string]any{"strm": map[string]any{"playback_mode": "proxy"}})
	p115PlayURL := buildSignedTestPlayURL(t, strmEnv.httpTS.URL, strmCfg.Strm.SignSecret, config.Backend115, "pc1", "a.mp4", false) + "&mode=redirect"
	p115Req, _ := http.NewRequest(http.MethodGet, p115PlayURL, nil)
	p115Req.Header.Set("User-Agent", "")
	p115Resp, err := noRedir.Do(p115Req)
	if err != nil {
		t.Fatal(err)
	}
	p115Resp.Body.Close()
	if p115Resp.StatusCode != http.StatusFound {
		t.Fatalf("115 empty UA with ?mode=redirect got %d, want 302", p115Resp.StatusCode)
	}

	// 3. isSameOrSubpathForBackend case-insensitivity on Windows + local backend
	if runtime.GOOS == "windows" {
		if !isSameOrSubpathForBackend(config.BackendLocal, "/Media/JAV", "/media/jav/sub") {
			t.Fatal("expected Windows local isSameOrSubpathForBackend to be case-insensitive")
		}
	}

	// 4. handleExplorerMove / handleExplorerCopy partial failure invalidates inbox cache
	pfMock := &partialFailMoveCopyStorage{apiMockStorage: newAPIMockStorage()}
	pfMock.ensurePath("/inbox/jav")
	pfMock.addFile("/inbox/jav", "a.mp4", 100, 1)
	pfMock.addFile("/inbox/jav", "b.mp4", 100, 1)
	pfMock.ensurePath("/dest")
	pfDB, _ := db.Open(t.TempDir())
	t.Cleanup(func() { _ = pfDB.Close() })
	pfEng := engine.New(pfDB, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return pfMock, nil }),
		engine.WithOpDelayOverride(0, 0),
	)
	pfSrv, _ := NewServer(pfDB, pfEng, WithInitialPassword("secret"))
	pfTS := httptest.NewServer(pfSrv)
	t.Cleanup(pfTS.Close)
	pfEnv := &testEnv{db: pfDB, ms: pfMock.apiMockStorage, srv: pfSrv, httpTS: pfTS, client: newJarClient(t)}
	pfEnv.login(t, "secret")
	configureStorage(t, pfEnv, map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
		"jav_inbox":   "/inbox/jav",
	})
	// Prime inbox cache
	_, _ = pfEnv.doJSON(t, http.MethodGet, "/api/inbox?route=jav", nil)
	// Partial move error -> 502, must invalidate inbox cache so subsequent cache_only query misses or refreshes cleanly
	mvResp, _ := pfEnv.doJSON(t, http.MethodPost, "/api/explorer/move", map[string]any{
		"refs":     []string{"/inbox/jav/a.mp4", "/inbox/jav/b.mp4"},
		"dest_ref": "/dest",
	})
	if mvResp.StatusCode != http.StatusBadGateway {
		t.Fatalf("partial move status=%d, want 502", mvResp.StatusCode)
	}
	cpResp, _ := pfEnv.doJSON(t, http.MethodPost, "/api/explorer/copy", map[string]any{
		"refs":     []string{"/inbox/jav/a.mp4", "/inbox/jav/b.mp4"},
		"dest_ref": "/dest",
	})
	if cpResp.StatusCode != http.StatusBadGateway {
		t.Fatalf("partial copy status=%d, want 502", cpResp.StatusCode)
	}
}

type mock115ResolvingOfflineStorage struct {
	*apiMockOfflineStorage
	resolveMap map[string]string
	resolveErr map[string]error
	resolveCnt atomic.Int32
}

func (m *mock115ResolvingOfflineStorage) ResolveDir(_ context.Context, ref string) (string, error) {
	m.resolveCnt.Add(1)
	if err, ok := m.resolveErr[ref]; ok {
		return "", err
	}
	if cid, ok := m.resolveMap[ref]; ok {
		return cid, nil
	}
	return ref, nil
}

func TestRound2OfflineInboxRefsAnd115ResolvedRefPersistence(t *testing.T) {
	mock := &mock115ResolvingOfflineStorage{
		apiMockOfflineStorage: &apiMockOfflineStorage{
			apiMockStorage: newAPIMockStorage(),
			backendName:    config.Backend115,
			listResult: storage.OfflineListResult{
				Backend: config.Backend115,
				Tasks: []storage.OfflineTask{
					{InfoHash: "h1", Name: "Article Task", DirID: "555001", StatusText: storage.OfflineStatusDone},
					{InfoHash: "h2", Name: "Mixed Task", DirID: "111001", StatusText: storage.OfflineStatusDone},
				},
			},
		},
		resolveMap: map[string]string{
			"/收件箱/混合":    "111001",
			"/收件箱/JAV":   "222002",
			"/收件箱/Article": "555001",
		},
		resolveErr: map[string]error{
			"/收件箱/Broken": errors.New("dir not found"),
		},
	}

	env := setupOfflineTestEnv(t, mock)
	env.login(t, "secret")
	configureStorage(t, env.testEnv, map[string]any{
		"backend":     config.Backend115,
		"cookies_115": "UID=1_A1_1; CID=2; SEID=3",
		"mixed_inbox": "/收件箱/混合",
		"article": map[string]any{
			"inbox": "/收件箱/Article",
		},
		"categories": []map[string]any{
			{"id": "jav", "name": "JAV", "enabled": true, "pipeline": "scrape", "inbox_dir": "/收件箱/JAV", "library_dir": "/lib/jav"},
			{"id": "broken", "name": "Broken", "enabled": true, "pipeline": "clean", "inbox_dir": "/收件箱/Broken", "library_dir": "/lib/broken"},
			{"id": "cidcat", "name": "CIDCat", "enabled": true, "pipeline": "clean", "inbox_dir": "333003", "library_dir": "/lib/cid"},
		},
	})

	// 1. ?sync=1 resolves 115 path-form inboxes to numeric CIDs (fault-tolerant on Broken),
	// sets target.resolved_ref & inbox_refs (including article.inbox), and persists snapshot.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/offline/tasks?sync=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/offline/tasks?sync=1 status=%d body=%s", resp.StatusCode, raw)
	}
	var synced offlineListResponse
	if err := json.Unmarshal(raw, &synced); err != nil {
		t.Fatalf("unmarshal synced response: %v", err)
	}
	checkOfflineTargetsAndRefs := func(label string, got offlineListResponse) {
		t.Helper()
		resolvedByKey := make(map[string]string)
		for _, tgt := range got.Targets {
			resolvedByKey[tgt.Key] = tgt.ResolvedRef
		}
		if resolvedByKey["mixed_inbox"] != "111001" {
			t.Fatalf("%s: mixed_inbox resolved_ref=%q, want 111001 (targets=%+v)", label, resolvedByKey["mixed_inbox"], got.Targets)
		}
		if resolvedByKey["jav_inbox"] != "222002" {
			t.Fatalf("%s: jav_inbox resolved_ref=%q, want 222002", label, resolvedByKey["jav_inbox"])
		}
		if resolvedByKey["cidcat_inbox"] != "333003" {
			t.Fatalf("%s: cidcat_inbox resolved_ref=%q, want 333003", label, resolvedByKey["cidcat_inbox"])
		}
		if resolvedByKey["broken_inbox"] != "" {
			t.Fatalf("%s: broken_inbox resolved_ref=%q, want empty on ResolveDir failure", label, resolvedByKey["broken_inbox"])
		}
		refSet := make(map[string]bool, len(got.InboxRefs))
		for _, r := range got.InboxRefs {
			refSet[r] = true
		}
		for _, want := range []string{"/收件箱/混合", "111001", "/收件箱/JAV", "222002", "/收件箱/Article", "555001", "333003", "/收件箱/Broken"} {
			if !refSet[want] {
				t.Fatalf("%s: inbox_refs missing %q (got=%v)", label, want, got.InboxRefs)
			}
		}
	}
	checkOfflineTargetsAndRefs("synced", synced)

	// 2. Subsequent cached GET /api/offline/tasks (no ?sync=1) makes 0 ResolveDir calls and STILL returns resolved_ref & inbox_refs!
	beforeResolve := mock.resolveCnt.Load()
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cached GET /api/offline/tasks status=%d body=%s", resp.StatusCode, raw)
	}
	if mock.resolveCnt.Load() != beforeResolve {
		t.Fatalf("cached GET /api/offline/tasks must not call ResolveDir, calls went %d -> %d", beforeResolve, mock.resolveCnt.Load())
	}
	var cached offlineListResponse
	if err := json.Unmarshal(raw, &cached); err != nil {
		t.Fatalf("unmarshal cached response: %v", err)
	}
	if !cached.FromCache {
		t.Fatalf("expected FromCache=true on cached GET")
	}
	checkOfflineTargetsAndRefs("cached", cached)
}

func TestRound3CSRFDefaultPortsAndTrustedProxyValidation(t *testing.T) {
	env := setupTestEnv(t, "secret")

	// Helper to send a CSRF-protected POST /api/auth/login with explicit Host/RemoteAddr/headers.
	sendLogin := func(remoteAddr, host, origin, xfh, xfp string) *httptest.ResponseRecorder {
		t.Helper()
		body := `{"username":"admin","password":"secret"}`
		req := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/auth/login", strings.NewReader(body))
		req.RemoteAddr = remoteAddr
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if xfh != "" {
			req.Header.Set("X-Forwarded-Host", xfh)
		}
		if xfp != "" {
			req.Header.Set("X-Forwarded-Port", xfp)
		}
		rec := httptest.NewRecorder()
		env.srv.ServeHTTP(rec, req)
		return rec
	}

	t.Setenv("KURAKEEP_TRUSTED_PROXIES", "")

	// 1. Synology DSM default HTTPS port (:443), HTTP (:80), and reverse-normalized default ports MUST pass login.
	passCases := []struct {
		name       string
		remoteAddr string
		host       string
		origin     string
		xfh        string
		xfp        string
	}{
		{"Synology DSM Host :443 vs https Origin", "203.0.113.5:50001", "nas.example.com:443", "https://nas.example.com", "", ""},
		{"HTTP Host :80 vs http Origin", "203.0.113.5:50002", "nas.example.com:80", "http://nas.example.com", "", ""},
		{"Origin explicit :443 vs portless Host", "203.0.113.5:50003", "nas.example.com", "https://nas.example.com:443", "", ""},
		{"AWS ALB private proxy XFH default :443", "10.0.1.20:43210", "127.0.0.1:8080", "https://alb.example.com", "alb.example.com:443", ""},
		{"Envoy/Nginx loopback XFH non-std port", "127.0.0.1:43211", "127.0.0.1:8080", "https://envoy.example.com:8443", "envoy.example.com:8443", ""},
		{"Nginx private proxy portless XFH + XFP", "192.168.1.2:43212", "127.0.0.1:8080", "https://nginx.example.com:9443", "nginx.example.com", "9443"},
	}
	for _, tc := range passCases {
		rec := sendLogin(tc.remoteAddr, tc.host, tc.origin, tc.xfh, tc.xfp)
		if rec.Code != http.StatusOK {
			t.Fatalf("case %q got %d body=%s, want 200", tc.name, rec.Code, rec.Body.String())
		}
	}

	// 2. Public IP spoofing X-Forwarded-Host / X-Forwarded-Port MUST be rejected with 403!
	rejectCases := []struct {
		name       string
		remoteAddr string
		host       string
		origin     string
		xfh        string
		xfp        string
	}{
		{"public IP spoofed XFH", "203.0.113.99:55555", "victim.example.com:8080", "https://evil.example", "evil.example", ""},
		{"public IP spoofed XFH with :443", "198.51.100.77:55556", "victim.example.com:8080", "https://evil.example", "evil.example:443", ""},
		{"public IP spoofed XFP", "203.0.113.99:55557", "nas.example.com", "https://nas.example.com:9443", "", "9443"},
		{"scheme-port mismatch http Origin vs :443 Host", "127.0.0.1:55558", "nas.example.com:443", "http://nas.example.com", "", ""},
		{"scheme-port mismatch https Origin vs :80 Host", "127.0.0.1:55559", "nas.example.com:80", "https://nas.example.com", "", ""},
	}
	for _, tc := range rejectCases {
		rec := sendLogin(tc.remoteAddr, tc.host, tc.origin, tc.xfh, tc.xfp)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("reject case %q got %d body=%s, want 403", tc.name, rec.Code, rec.Body.String())
		}
	}

	// 3. When KURAKEEP_TRUSTED_PROXIES is explicitly configured, ONLY matching CIDRs are trusted.
	t.Setenv("KURAKEEP_TRUSTED_PROXIES", "10.20.0.0/16")
	recTrusted := sendLogin("10.20.3.4:54321", "127.0.0.1:8080", "https://nas.example.com", "nas.example.com:443", "")
	if recTrusted.Code != http.StatusOK {
		t.Fatalf("explicit trusted proxy CIDR got %d body=%s, want 200", recTrusted.Code, recTrusted.Body.String())
	}
	recUntrustedLoopback := sendLogin("127.0.0.1:54321", "127.0.0.1:8080", "https://nas.example.com", "nas.example.com:443", "")
	if recUntrustedLoopback.Code != http.StatusForbidden {
		t.Fatalf("loopback not in explicit KURAKEEP_TRUSTED_PROXIES got %d, want 403", recUntrustedLoopback.Code)
	}
}

func TestRound3ProxyMetadataGuardAndTranscodeSSRF(t *testing.T) {
	// 1. No-proxy transports MUST explicitly set Proxy == nil (immune to HTTP_PROXY env var).
	if tr, ok := safeStreamProxyClient.Transport.(*http.Transport); !ok || tr.Proxy != nil {
		t.Fatalf("safeStreamProxyClient must have Transport.Proxy == nil, got %T %v", safeStreamProxyClient.Transport, tr)
	}
	noProxyCli, err := newMetadataSafeHTTPClient(5*time.Second, "")
	if err != nil {
		t.Fatalf("newMetadataSafeHTTPClient no-proxy err=%v", err)
	}
	if tr, ok := noProxyCli.Transport.(*http.Transport); !ok || tr.Proxy != nil {
		t.Fatalf("no-proxy newMetadataSafeHTTPClient must have Transport.Proxy == nil, got %T", noProxyCli.Transport)
	}

	// 2. Proxy-mode newMetadataSafeHTTPClient MUST block domains resolving to cloud metadata IPs
	// BEFORE forwarding any request to the proxy!
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(proxySrv.Close)

	origLookup := netguard.LookupNetIP
	t.Cleanup(func() { netguard.LookupNetIP = origLookup })
	netguard.LookupNetIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch strings.ToLower(strings.TrimSuffix(host, ".")) {
		case "169.254.169.254.nip.io":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "100.100.100.200.nip.io":
			return []netip.Addr{netip.MustParseAddr("100.100.100.200")}, nil
		default:
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
	}

	proxiedCli, err := newMetadataSafeHTTPClient(5*time.Second, proxySrv.URL)
	if err != nil {
		t.Fatalf("newMetadataSafeHTTPClient proxied err=%v", err)
	}
	for _, badTarget := range []string{
		"http://169.254.169.254.nip.io/latest/meta-data/",
		"http://100.100.100.200.nip.io/latest/meta-data/",
	} {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, badTarget, nil)
		resp, doErr := proxiedCli.Do(req)
		if doErr == nil {
			resp.Body.Close()
			t.Fatalf("proxied client must block %s", badTarget)
		}
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("proxy must receive 0 hits for cloud metadata domains, got %d", proxyHits.Load())
	}

	// 3. handleStreamMediaItem with transcode=1 MUST reject cloud metadata URLs (literal & DNS) with 400
	// BEFORE launching external ffmpeg subprocess!
	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	var targetURL atomic.Value
	targetURL.Store("http://169.254.169.254/latest/meta-data/")
	metaStor := &stream403RetryMockStorage{apiMockStorage: newAPIMockStorage()}
	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) {
			metaStor.staleURL = targetURL.Load().(string)
			return metaStor, nil
		}),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	env := &testEnv{db: database, ms: metaStor.apiMockStorage, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")

	configureStorage(t, env, map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
	})
	cfg, _ := database.LoadConfig(t.Context())
	scope := storage.InstanceID(cfg, metaStor)
	root := &db.LibraryRoot{Name: "MetaTest", CategoryID: "jav", Backend: config.BackendCD2, RootKind: "library", RootPath: "/lib/meta", StorageScope: scope}
	if err := database.UpsertLibraryRoot(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	item := &db.MediaItem{
		RootID: root.ID, CategoryID: "jav", StorageScope: scope,
		ItemKey: "k-meta-transcode", Number: "META-001", Title: "Meta Transcode",
		TargetDir: "/lib/meta/META-001", TargetDirID: "/lib/meta/META-001",
		PrimaryFileID: "/lib/meta/META-001/META-001.mp4",
	}
	if err := database.SaveLibraryIndex(t.Context(), root, item, []db.MediaFile{{
		Kind: "video", FileName: "META-001.mp4", FilePath: "/lib/meta/META-001/META-001.mp4", StorageFileID: "/lib/meta/META-001/META-001.mp4", Size: 1024,
	}}, nil); err != nil {
		t.Fatal(err)
	}

	for _, metaURL := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://169.254.169.254.nip.io/video.mp4",
		"http://100.100.100.200.nip.io/video.mp4",
	} {
		targetURL.Store(metaURL)
		resp, raw := env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items/%d/stream?transcode=1", item.ID), nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("transcode=1 with cloud metadata URL %q got status=%d body=%s, want 400", metaURL, resp.StatusCode, raw)
		}
	}
}

type round3StreamMockStorage struct {
	*apiMockStorage
	mu              sync.Mutex
	urlByFileID     map[string]string
	freshByFileID   map[string]string
	cachedByFileID  map[string]bool
	invalidatedIDs  []string
	invalidatedSet  map[string]bool
	getSourceCalls  atomic.Int32
}

func (m *round3StreamMockStorage) GetDownloadSource(_ context.Context, fileID string, _ storage.DownloadOptions) (*storage.DownloadSource, error) {
	m.getSourceCalls.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.invalidatedSet[fileID] {
		if u, ok := m.freshByFileID[fileID]; ok {
			return &storage.DownloadSource{URL: u, Cached: false}, nil
		}
	}
	return &storage.DownloadSource{
		URL:    m.urlByFileID[fileID],
		Cached: m.cachedByFileID[fileID],
	}, nil
}

func (m *round3StreamMockStorage) DownloadBytes(context.Context, string, int64, storage.DownloadOptions) ([]byte, error) {
	return nil, errors.New("not implemented")
}

func (m *round3StreamMockStorage) InvalidateDirectURL(req storage.DirectURLRequest) {
	m.mu.Lock()
	id := strings.TrimSpace(firstNonEmptyStr(req.FileID, req.FilePath))
	m.invalidatedIDs = append(m.invalidatedIDs, id)
	if m.invalidatedSet == nil {
		m.invalidatedSet = make(map[string]bool)
	}
	m.invalidatedSet[id] = true
	m.mu.Unlock()
}

func TestRound3StreamMediaItemCached403UncachedNoRetryLocalStrmAndTrailer(t *testing.T) {
	var uncachedHits, trailerStaleHits, trailerFreshHits, strmStaleHits, strmFreshHits atomic.Int32
	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/uncached-403":
			uncachedHits.Add(1)
			w.WriteHeader(http.StatusForbidden)
		case "/trailer-stale":
			trailerStaleHits.Add(1)
			w.WriteHeader(http.StatusForbidden)
		case "/trailer-fresh":
			trailerFreshHits.Add(1)
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("TRAILER-OK"))
		case "/strm-stale":
			strmStaleHits.Add(1)
			w.WriteHeader(http.StatusForbidden)
		case "/strm-fresh":
			strmFreshHits.Add(1)
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("LOCAL-STRM-PLAY-OK"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upSrv.Close)

	// Part A: Uncached 403 does NOT double-retry & Trailer directory fallback uses src.FileID to invalidate.
	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	mockStor := &round3StreamMockStorage{
		apiMockStorage: newAPIMockStorage(),
		urlByFileID: map[string]string{
			"/lib/jav/U1/U1.mp4":       upSrv.URL + "/uncached-403",
			"/lib/jav/U1/trailer.mp4":  upSrv.URL + "/trailer-stale",
		},
		freshByFileID: map[string]string{
			"/lib/jav/U1/trailer.mp4": upSrv.URL + "/trailer-fresh",
		},
		cachedByFileID: map[string]bool{
			"/lib/jav/U1/U1.mp4":      false, // uncached -> MUST NOT invalidate or retry!
			"/lib/jav/U1/trailer.mp4": true,  // cached -> MUST invalidate via src.FileID & retry once!
		},
	}
	mockStor.ensurePath("/lib/jav/U1")
	mockStor.addFile("/lib/jav/U1", "trailer.mp4", 1024, 100)

	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return mockStor, nil }),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	env := &testEnv{db: database, ms: mockStor.apiMockStorage, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")

	configureStorage(t, env, map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
	})
	cfg, _ := database.LoadConfig(t.Context())
	scope := storage.InstanceID(cfg, mockStor)
	root := &db.LibraryRoot{Name: "JAV", CategoryID: "jav", Backend: config.BackendCD2, RootKind: "library", RootPath: "/lib/jav", StorageScope: scope}
	if err := database.UpsertLibraryRoot(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	item := &db.MediaItem{
		RootID: root.ID, CategoryID: "jav", StorageScope: scope,
		ItemKey: "k-uncached-and-trailer", Number: "U1", Title: "Uncached & Trailer",
		TargetDir: "/lib/jav/U1", TargetDirID: "/lib/jav/U1",
		PrimaryFileID: "/lib/jav/U1/U1.mp4",
	}
	// Notice NO trailer asset in DB: ResolveStream discovers trailer.mp4 via ListDir fallback and sets src.FileID!
	if err := database.SaveLibraryIndex(t.Context(), root, item, []db.MediaFile{{
		Kind: "video", FileName: "U1.mp4", FilePath: "/lib/jav/U1/U1.mp4", StorageFileID: "/lib/jav/U1/U1.mp4", Size: 1024,
	}}, nil); err != nil {
		t.Fatal(err)
	}

	// 1. Uncached feature 403 -> NO InvalidateDirectURL, NO retry, 1 upstream hit only.
	resp, _ := env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items/%d/stream", item.ID), nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("uncached 403 status=%d, want 403", resp.StatusCode)
	}
	mockStor.mu.Lock()
	invCountAfterUncached := len(mockStor.invalidatedIDs)
	mockStor.mu.Unlock()
	if uncachedHits.Load() != 1 || mockStor.getSourceCalls.Load() != 1 || invCountAfterUncached != 0 {
		t.Fatalf("uncached 403 must not double-retry: hits=%d getSource=%d inv=%d", uncachedHits.Load(), mockStor.getSourceCalls.Load(), invCountAfterUncached)
	}

	// 2. Cached trailer discovered via directory fallback -> invalidates using src.FileID & succeeds on retry!
	resp, raw := env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items/%d/stream?kind=trailer", item.ID), nil)
	if resp.StatusCode != http.StatusOK || string(raw) != "TRAILER-OK" {
		t.Fatalf("cached trailer fallback 403 retry failed: status=%d body=%q", resp.StatusCode, raw)
	}
	if trailerStaleHits.Load() != 1 || trailerFreshHits.Load() != 1 {
		t.Fatalf("trailer hits mismatch: stale=%d fresh=%d", trailerStaleHits.Load(), trailerFreshHits.Load())
	}

	// Part B: Local .strm pointing to local /strm/play/115/{ref}/movie.mp4 (redirect mode) invalidates s.playbackClient on 403 and retries once!
	localRoot := t.TempDir()
	localDataDir := t.TempDir()
	localDB, err := db.Open(localDataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = localDB.Close() })

	var pbInvalidated atomic.Bool
	var pbInvCalls atomic.Int32
	var pbResolveCalls atomic.Int32
	localEng := engine.New(localDB, engine.NewHub(),
		engine.WithStorageFactory(storage.NewClientFromConfig),
		engine.WithOpDelayOverride(0, 0),
	)
	localSrv, err := NewServer(localDB, localEng,
		WithInitialPassword("secret"),
		WithPlaybackClientFactory(func(c config.AppConfig) (storage.Client, error) {
			return &invalidatingMockPlaybackClient{
				mockPlaybackClient: &mockPlaybackClient{
					backend: c.Backend,
					resolveFn: func(_ context.Context, req storage.DirectURLRequest) (*storage.DirectURLResult, error) {
						pbResolveCalls.Add(1)
						if pbInvalidated.Load() {
							return &storage.DirectURLResult{URL: upSrv.URL + "/strm-fresh", Cached: false}, nil
						}
						return &storage.DirectURLResult{URL: upSrv.URL + "/strm-stale", Cached: true}, nil
					},
				},
			}, nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	// Wrap playbackFactory so we observe InvalidateDirectURL cleanly and flip pbInvalidated.
	localSrv.playbackFactory = func(c config.AppConfig) (storage.Client, error) {
		mc := &callbackInvalidatingPlaybackClient{
			mockPlaybackClient: &mockPlaybackClient{
				backend: c.Backend,
				resolveFn: func(_ context.Context, req storage.DirectURLRequest) (*storage.DirectURLResult, error) {
					pbResolveCalls.Add(1)
					if pbInvalidated.Load() {
						return &storage.DirectURLResult{URL: upSrv.URL + "/strm-fresh", Cached: false}, nil
					}
					return &storage.DirectURLResult{URL: upSrv.URL + "/strm-stale", Cached: true}, nil
				},
			},
			onInvalidate: func(req storage.DirectURLRequest) {
				if req.PickCode == "pc_strm_local" {
					pbInvCalls.Add(1)
					pbInvalidated.Store(true)
				}
			},
		}
		return mc, nil
	}
	localTS := httptest.NewServer(localSrv)
	t.Cleanup(localTS.Close)
	localEnv := &testEnv{db: localDB, srv: localSrv, httpTS: localTS, client: newJarClient(t)}
	localEnv.login(t, "secret")

	configureStorage(t, localEnv, map[string]any{
		"backend":     "local",
		"local_root":  localRoot,
		"cookies_115": "UID=1_A1_1; CID=2; SEID=3",
		"strm": map[string]any{
			"enabled":           true,
			"output_root":       t.TempDir(),
			"playback_base_url": localTS.URL,
			"playback_mode":     "redirect",
		},
	})
	lCfg, _ := localDB.LoadConfig(t.Context())
	signedPlayURL := buildSignedTestPlayURL(t, localTS.URL, lCfg.Strm.SignSecret, config.Backend115, "pc_strm_local", "movie.mp4", false)
	strmDir := filepath.Join(localRoot, "M1")
	if err := os.MkdirAll(strmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	strmPath := filepath.Join(strmDir, "M1.strm")
	if err := os.WriteFile(strmPath, []byte(signedPlayURL+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	lc, err := storage.NewLocalClient(localRoot)
	if err != nil {
		t.Fatal(err)
	}
	lScope := storage.InstanceID(lCfg, lc)
	lRoot := &db.LibraryRoot{Name: "LocalStrm", CategoryID: "jav", Backend: config.BackendLocal, RootKind: "library", RootPath: localRoot, StorageScope: lScope}
	if err := localDB.UpsertLibraryRoot(t.Context(), lRoot); err != nil {
		t.Fatal(err)
	}
	lItem := &db.MediaItem{
		RootID: lRoot.ID, CategoryID: "jav", StorageScope: lScope,
		ItemKey: "k-local-strm-403", Number: "M1", Title: "Local STRM",
		TargetDir: "/M1", TargetDirID: "/M1",
		PrimaryFileID: "/M1/M1.strm",
	}
	if err := localDB.SaveLibraryIndex(t.Context(), lRoot, lItem, []db.MediaFile{{
		Kind: "strm", FileName: "M1.strm", FilePath: "/M1/M1.strm", StorageFileID: "/M1/M1.strm", Size: int64(len(signedPlayURL) + 1),
	}}, nil); err != nil {
		t.Fatal(err)
	}

	lResp, lRaw := localEnv.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items/%d/stream", lItem.ID), nil)
	if lResp.StatusCode != http.StatusOK || string(lRaw) != "LOCAL-STRM-PLAY-OK" {
		t.Fatalf("local .strm /strm/play 403 retry failed: status=%d body=%q", lResp.StatusCode, lRaw)
	}
	if pbInvCalls.Load() == 0 || pbResolveCalls.Load() != 2 || strmStaleHits.Load() != 1 || strmFreshHits.Load() != 1 {
		t.Fatalf("unexpected local .strm retry stats: inv=%d resolve=%d stale=%d fresh=%d", pbInvCalls.Load(), pbResolveCalls.Load(), strmStaleHits.Load(), strmFreshHits.Load())
	}
}

type callbackInvalidatingPlaybackClient struct {
	*mockPlaybackClient
	onInvalidate func(storage.DirectURLRequest)
}

func (c *callbackInvalidatingPlaybackClient) InvalidateDirectURL(req storage.DirectURLRequest) {
	if c.onInvalidate != nil {
		c.onInvalidate(req)
	}
}

func TestRound3Offline115DirCacheArticleSubdirsAndHasUnresolvedInbox(t *testing.T) {
	mock := &mock115ResolvingOfflineStorage{
		apiMockOfflineStorage: &apiMockOfflineStorage{
			apiMockStorage: newAPIMockStorage(),
			backendName:    config.Backend115,
			listResult: storage.OfflineListResult{
				Backend: config.Backend115,
				Tasks: []storage.OfflineTask{
					{InfoHash: "h1", Name: "Rule Subdir Task", DirID: "555002", StatusText: storage.OfflineStatusDone},
				},
			},
		},
		resolveMap: map[string]string{
			"/收件箱/混合":              "111001",
			"/收件箱/JAV":             "222002",
			"/收件箱/Article":         "555001",
			"/收件箱/Article/综合区/甲组": "555002",
			"/收件箱/Article/直属区":     "555003",
		},
		resolveErr: map[string]error{
			"/收件箱/Article/不存在/无": errors.New("not found"),
			"/收件箱/Broken":         errors.New("dir not found"),
		},
	}

	env := setupOfflineTestEnv(t, mock)
	env.login(t, "secret")
	configureStorage(t, env.testEnv, map[string]any{
		"backend":     config.Backend115,
		"cookies_115": "UID=1_A1_1; CID=2; SEID=3",
		"mixed_inbox": "/收件箱/混合",
		"article": map[string]any{
			"inbox": "/收件箱/Article",
			"rules": []map[string]any{
				{"section": "综合区", "category": "甲组", "target": "jav"},
				{"section": "直属区", "category": "", "target": "jav"},
				{"section": "不存在", "category": "无", "target": "jav"},
			},
		},
		"categories": []map[string]any{
			{"id": "jav", "name": "JAV", "enabled": true, "pipeline": "scrape", "inbox_dir": "/收件箱/JAV", "library_dir": "/lib/jav"},
		},
	})

	// 1. Cold cached GET before first sync reports has_unresolved_inbox=true on 115 path-form inboxes.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cold GET status=%d body=%s", resp.StatusCode, raw)
	}
	var cold offlineListResponse
	if err := json.Unmarshal(raw, &cold); err != nil {
		t.Fatal(err)
	}
	if !cold.HasUnresolvedInbox {
		t.Fatalf("expected cold 115 response has_unresolved_inbox=true, got false (body=%s)", raw)
	}

	// 2. First ?sync=1 resolves configured inboxes + Article rule subdirs, includes them in inbox_refs,
	// and sets has_unresolved_inbox=false because all configured inboxes resolved to numeric CIDs.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks?sync=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first ?sync=1 status=%d body=%s", resp.StatusCode, raw)
	}
	var sync1 offlineListResponse
	if err := json.Unmarshal(raw, &sync1); err != nil {
		t.Fatal(err)
	}
	if sync1.HasUnresolvedInbox {
		t.Fatalf("expected has_unresolved_inbox=false once all configured inboxes resolved, got true (body=%s)", raw)
	}
	refSet := make(map[string]bool, len(sync1.InboxRefs))
	for _, r := range sync1.InboxRefs {
		refSet[r] = true
	}
	for _, want := range []string{"111001", "222002", "555001", "555002", "555003", "/收件箱/Article/综合区/甲组", "/收件箱/Article/直属区"} {
		if !refSet[want] {
			t.Fatalf("inbox_refs missing %q (got=%v)", want, sync1.InboxRefs)
		}
	}
	callsAfterFirstSync := mock.resolveCnt.Load()
	if callsAfterFirstSync == 0 {
		t.Fatal("expected initial ?sync=1 to call ResolveDir")
	}

	// 3. Second ?sync=1 MUST hit 10-min TTL memory cache and make 0 additional ResolveDir calls!
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks?sync=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second ?sync=1 status=%d body=%s", resp.StatusCode, raw)
	}
	if mock.resolveCnt.Load() != callsAfterFirstSync {
		t.Fatalf("second ?sync=1 must reuse 115 dir cache: ResolveDir calls went %d -> %d", callsAfterFirstSync, mock.resolveCnt.Load())
	}

	// 4. invalidateInboxCache() and invalidateOfflineCache() and ?force=1 clear/bypass the cache.
	env.srv.invalidateInboxCache()
	resp, _ = env.doJSON(t, http.MethodGet, "/api/offline/tasks?sync=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("?sync=1 after invalidateInboxCache status=%d", resp.StatusCode)
	}
	callsAfterInboxInv := mock.resolveCnt.Load()
	if callsAfterInboxInv <= callsAfterFirstSync {
		t.Fatalf("invalidateInboxCache must clear 115 dir cache: calls stayed %d", callsAfterInboxInv)
	}

	env.srv.invalidateOfflineCache()
	resp, _ = env.doJSON(t, http.MethodGet, "/api/offline/tasks?sync=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("?sync=1 after invalidateOfflineCache status=%d", resp.StatusCode)
	}
	callsAfterOfflineInv := mock.resolveCnt.Load()
	if callsAfterOfflineInv <= callsAfterInboxInv {
		t.Fatalf("invalidateOfflineCache must clear 115 dir cache: calls stayed %d", callsAfterOfflineInv)
	}

	resp, _ = env.doJSON(t, http.MethodGet, "/api/offline/tasks?force=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("?force=1 status=%d", resp.StatusCode)
	}
	callsAfterForce := mock.resolveCnt.Load()
	if callsAfterForce <= callsAfterOfflineInv {
		t.Fatalf("?force=1 must bypass 115 dir cache: calls stayed %d", callsAfterForce)
	}

	// 5. Adding an unresolved path-like inbox sets has_unresolved_inbox=true on both ?sync=1 and cached GET.
	configureStorage(t, env.testEnv, map[string]any{
		"categories": []map[string]any{
			{"id": "jav", "name": "JAV", "enabled": true, "pipeline": "scrape", "inbox_dir": "/收件箱/JAV", "library_dir": "/lib/jav"},
			{"id": "broken", "name": "Broken", "enabled": true, "pipeline": "clean", "inbox_dir": "/收件箱/Broken", "library_dir": "/lib/broken"},
		},
	})
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks?sync=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("broken ?sync=1 status=%d body=%s", resp.StatusCode, raw)
	}
	var brokenSync offlineListResponse
	_ = json.Unmarshal(raw, &brokenSync)
	if !brokenSync.HasUnresolvedInbox {
		t.Fatalf("expected has_unresolved_inbox=true when /收件箱/Broken fails ResolveDir, body=%s", raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	var brokenCached offlineListResponse
	_ = json.Unmarshal(raw, &brokenCached)
	if !brokenCached.HasUnresolvedInbox {
		t.Fatalf("expected cached GET has_unresolved_inbox=true for unresolved inbox, body=%s", raw)
	}
}

func TestRound3MediaRootLegacyExemptionsAndStandaloneLocalPath(t *testing.T) {
	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ms := newAPIMockStorage()
	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	env := &testEnv{db: database, ms: ms, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")

	// Seed legacy DB config with unused bad local_root == dataDir and a legacy media root inside dataDir.
	legacyCfg, err := database.LoadConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	legacyCfg.LocalRoot = dataDir
	if err := database.SaveConfig(t.Context(), legacyCfg); err != nil {
		t.Fatal(err)
	}

	legacyRootPath := filepath.Join(dataDir, "legacy_movies")
	_ = os.MkdirAll(legacyRootPath, 0o755)
	legacyRoot := &db.LibraryRoot{
		Name:         "LegacyRoot",
		CategoryID:   "jav",
		Backend:      config.BackendLocal,
		RootKind:     "library",
		RootPath:     legacyRootPath,
		WatchEnabled: false,
	}
	if err := database.UpsertLibraryRoot(t.Context(), legacyRoot); err != nil {
		t.Fatal(err)
	}

	// 1. Updating name & watch_enabled without changing backend or root_path MUST succeed (legacy exemption)!
	resp, raw := env.doJSON(t, http.MethodPut, fmt.Sprintf("/api/media/roots/%d", legacyRoot.ID), map[string]any{
		"name":          "RenamedLegacyRoot",
		"watch_enabled": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("updating unchanged legacy root failed: status=%d body=%s", resp.StatusCode, raw)
	}
	// Passing identical backend & root_path explicitly also succeeds.
	resp, raw = env.doJSON(t, http.MethodPut, fmt.Sprintf("/api/media/roots/%d", legacyRoot.ID), map[string]any{
		"name":          "RenamedAgain",
		"backend":       config.BackendLocal,
		"root_path":     legacyRootPath,
		"watch_enabled": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("updating legacy root with identical backend/root_path failed: status=%d body=%s", resp.StatusCode, raw)
	}
	// Changing root_path to a forbidden path MUST still return 400.
	resp, raw = env.doJSON(t, http.MethodPut, fmt.Sprintf("/api/media/roots/%d", legacyRoot.ID), map[string]any{
		"root_path": "/etc",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("changing legacy root_path to /etc got status=%d body=%s, want 400", resp.StatusCode, raw)
	}

	// 2. Creating a local media root with an independent standalone host directory MUST succeed
	// even when unused legacy cfg.LocalRoot points at dataDir!
	standaloneDir := t.TempDir()
	resp, raw = env.doJSON(t, http.MethodPost, "/api/media/roots", map[string]any{
		"name":        "StandaloneHostDir",
		"category_id": "jav",
		"backend":     "local",
		"root_kind":   "library",
		"root_path":   standaloneDir,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/media/roots standalone host dir blocked by legacy local_root: status=%d body=%s", resp.StatusCode, raw)
	}

	// Direct unit check on validateMediaRootLocalPath:
	// - Explicit Windows drive path (D:\Movies) passes despite legacy cfg.LocalRoot == dataDir.
	// - Virtual "/" STILL fails because "/" would resolve to legacy cfg.LocalRoot == dataDir.
	if runtime.GOOS == "windows" {
		if err := validateMediaRootLocalPath(legacyCfg, config.BackendLocal, `D:\Movies`, dataDir); err != nil {
			t.Fatalf("validateMediaRootLocalPath(D:\\Movies) with legacy LocalRoot err=%v, want nil", err)
		}
	}
	if err := validateMediaRootLocalPath(legacyCfg, config.BackendLocal, "/", dataDir); err == nil {
		t.Fatal("validateMediaRootLocalPath(/) with legacy LocalRoot == dataDir must fail")
	}
}

func TestRound3TranslatorLoopbackOllamaKeyless(t *testing.T) {
	var seenAuth atomic.Value
	var hits atomic.Int32
	ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		seenAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"本地 Ollama 译文"}}]}`))
	}))
	t.Cleanup(ollamaSrv.Close)

	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	// Save a public OpenAI provider with a real production API key.
	configureStorage(t, env, map[string]any{
		"translator": map[string]any{
			"enabled":  true,
			"provider": "openai",
			"base_url": "https://api.openai.com/v1",
			"api_key":  "sk-prod-public-openai-secret",
			"model":    "gpt-4o-mini",
		},
	})

	// 1. Testing local 127.0.0.1 Ollama without API key succeeds AND never leaks sk-prod-public-openai-secret!
	resp, raw := env.doJSON(t, http.MethodPost, "/api/translator/test", map[string]any{
		"provider": "openai",
		"base_url": ollamaSrv.URL + "/v1",
		"model":    "qwen2.5:7b",
		"text":     "テスト作品",
	})
	body := decodeMap(t, raw)
	if resp.StatusCode != http.StatusOK || body["ok"] != true || body["translated"] != "本地 Ollama 译文" {
		t.Fatalf("loopback Ollama keyless test failed: status=%d body=%s", resp.StatusCode, raw)
	}
	if auth, _ := seenAuth.Load().(string); auth != "" {
		t.Fatalf("saved public OpenAI API key leaked to local Ollama: Authorization=%q", auth)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 Ollama hit, got %d", hits.Load())
	}

	// 2. Unit check isLoopbackHTTPOrigin for localhost, 127.0.0.1, [::1] vs non-loopback origins.
	for _, loop := range []string{"http://localhost:11434", "http://127.0.0.1:11434", "http://[::1]:11434", "https://localhost:443"} {
		if !isLoopbackHTTPOrigin(loop) {
			t.Fatalf("isLoopbackHTTPOrigin(%q) = false, want true", loop)
		}
	}
	for _, nonLoop := range []string{"https://api.openai.com:443", "http://192.168.1.50:11434", "http://10.0.0.8:11434", "http://evil.example:80"} {
		if isLoopbackHTTPOrigin(nonLoop) {
			t.Fatalf("isLoopbackHTTPOrigin(%q) = true, want false", nonLoop)
		}
	}

	// 3. Non-loopback cross-origin target without API key MUST still be blocked pre-flight.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/translator/test", map[string]any{
		"provider": "openai",
		"base_url": "https://evil.example/v1",
		"text":     "テスト作品",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != false {
		t.Fatalf("non-loopback cross-origin without key must fail: status=%d body=%s", resp.StatusCode, raw)
	}
}
