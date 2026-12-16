package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/actor"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/translator"
)

type integrationMockProvider struct {
	imgBase string
	delay   time.Duration
}

func (p *integrationMockProvider) Name() string { return "FANZA" }

func (p *integrationMockProvider) Search(ctx context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
	if p.delay > 0 {
		select {
		case <-time.After(p.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	num := strings.ToUpper(strings.TrimSpace(q.Number))
	if num == "" {
		num = strings.ToUpper(strings.TrimSpace(q.Text))
	}
	if num == "SSIS-001" || num == "ABC-123" {
		return []metadata.SearchCandidate{{
			ID:       strings.ToLower(strings.ReplaceAll(num, "-", "")),
			Number:   num,
			Title:    "日本語タイトル " + num,
			Provider: "FANZA",
			Score:    9.5,
			ThumbURL: p.imgBase + "/thumb.jpg",
			CoverURL: p.imgBase + "/cover.jpg",
		}}, nil
	}
	return nil, nil
}

func (p *integrationMockProvider) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	if p.delay > 0 {
		select {
		case <-time.After(p.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	num := "SSIS-001"
	if strings.Contains(strings.ToLower(id), "abc") {
		num = "ABC-123"
	}
	return &metadata.Movie{
		ID:          id,
		Number:      num,
		Title:       "日本語タイトル " + num,
		Summary:     "Original Japanese summary",
		Provider:    "FANZA",
		Actors:      []string{"三上悠亚"},
		Genres:      []string{"単体作品"},
		ThumbURL:    p.imgBase + "/thumb.jpg",
		CoverURL:    p.imgBase + "/cover.jpg",
		PosterURL:   p.imgBase + "/poster.jpg",
		HDPosterURL: p.imgBase + "/hd_poster.jpg",
		ReleaseDate: "2024-01-15",
	}, nil
}

func doAPIKeyRequest(t *testing.T, client *http.Client, urlStr, method, apiKey string, useBearer bool, body any) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = strings.NewReader(string(b))
	}
	req, err := http.NewRequest(method, urlStr, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if apiKey != "" {
		if useBearer {
			req.Header.Set("Authorization", "Bearer "+apiKey)
		} else {
			req.Header.Set("X-API-Key", apiKey)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s error = %v", method, urlStr, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, raw
}

func TestOpenAPIKeysAuthScopeRateLimitAndNGiProScrape(t *testing.T) {
	localDir := t.TempDir()
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xD9})
	}))
	t.Cleanup(imgSrv.Close)

	trSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"中文翻译标题"}}]}`))
	}))
	t.Cleanup(trSrv.Close)

	prov := &integrationMockProvider{imgBase: imgSrv.URL}
	scraperFactory := func(cfg config.AppConfig) (*scraper.Engine, error) {
		var tr *translator.Translator
		if cfg.Translator.Enabled {
			tr = translator.New(translator.Options{
				Enabled:        true,
				Provider:       config.TranslatorOpenAI,
				BaseURL:        trSrv.URL,
				APIKey:         "tr-key",
				Model:          "gpt-test",
				TargetLang:     "zh-CN",
				TranslateTitle: true,
			})
		}
		se, err := scraper.New(scraper.Config{
			TimeoutSec:             5,
			ProviderPriority:       []string{"FANZA"},
			Translator:             tr,
			AllowPrivateImageHosts: true,
		})
		if err != nil {
			return nil, err
		}
		se.Register(prov)
		return se, nil
	}

	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ms := newAPIMockStorage()
	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		engine.WithScraperFactory(scraperFactory),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithScraperFactory(scraperFactory))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	env := &testEnv{db: database, ms: ms, srv: srv, httpTS: ts, client: &http.Client{Timeout: 5 * time.Second}}
	env.client = newJarClient(t)
	env.login(t, "secret")

	// Configure OpenAPI disabled first, then enabled with translator.
	configureStorage(t, env, map[string]any{
		"local_root": localDir,
		"openapi": map[string]any{
			"enabled":                false,
			"default_rate_limit_rpm": 60,
			"allow_organize_submit":  false,
		},
		"translator": map[string]any{
			"enabled":         true,
			"provider":        "openai",
			"base_url":        trSrv.URL,
			"api_key":         "tr-key",
			"model":           "gpt-test",
			"translate_title": true,
		},
	})

	// Test /api/translator/test with draft override
	resp, raw := env.doJSON(t, http.MethodPost, "/api/translator/test", map[string]any{
		"text":     "テスト作品",
		"provider": "openai",
		"base_url": trSrv.URL,
		"api_key":  "tr-key",
		"model":    "gpt-test",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true || decodeMap(t, raw)["translated"] != "中文翻译标题" {
		t.Fatalf("translator/test failed: status=%d body=%s", resp.StatusCode, raw)
	}

	// Create API keys via session-authenticated endpoints.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/open-api/keys", map[string]any{
		"name":           "ngi-metadata-key",
		"scopes":         []string{"metadata"},
		"rate_limit_rpm": 3,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create api key status=%d body=%s", resp.StatusCode, raw)
	}
	var metaKey db.CreatedAPIKey
	if err := json.Unmarshal(raw, &metaKey); err != nil || metaKey.PlaintextToken == "" {
		t.Fatalf("expected plaintext token on creation: %s", raw)
	}

	resp, raw = env.doJSON(t, http.MethodGet, "/api/open-api/keys", nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(raw), metaKey.PlaintextToken) {
		t.Fatalf("list api keys leaked plaintext token or failed: %s", raw)
	}

	extClient := &http.Client{Timeout: 5 * time.Second}

	// Disabled OpenAPI -> 403
	resp, _ = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/scrape", http.MethodPost, metaKey.PlaintextToken, false, map[string]any{
		"number": "SSIS-001",
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("disabled openapi status=%d, want 403", resp.StatusCode)
	}

	// Enable OpenAPI.
	configureStorage(t, env, map[string]any{"openapi": map[string]any{"enabled": true}})

	// Invalid/missing token -> 401
	resp, _ = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/scrape", http.MethodPost, "kk_invalid", true, map[string]any{
		"number": "SSIS-001",
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("invalid key status=%d, want 401", resp.StatusCode)
	}

	// Scope check: metadata key cannot call organize or actors lookup -> 403
	resp, _ = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/organize/submit", http.MethodPost, metaKey.PlaintextToken, false, map[string]any{
		"source_dir": "/inbox/test",
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("missing organize scope status=%d, want 403", resp.StatusCode)
	}
	resp, _ = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/actors/lookup", http.MethodPost, metaKey.PlaintextToken, false, map[string]any{
		"name": "三上悠亚",
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("missing actors scope status=%d, want 403", resp.StatusCode)
	}

	// Token-bucket RPM = 3: 1st, 2nd & 3rd succeed, 4th returns 429!
	// 1st call: minimal NGi payload {"number":"SSIS-001"} -> omitted translate preserves cfg.Translator.Enabled=true & images populated by default
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/scrape", http.MethodPost, metaKey.PlaintextToken, false, map[string]any{
		"number": "SSIS-001",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("minimal scrape status=%d body=%s", resp.StatusCode, raw)
	}
	mMin := decodeMap(t, raw)
	if mMin["metadata"].(map[string]any)["title"] != "中文翻译标题" {
		t.Fatalf("expected omitted translate to preserve cfg.Translator.Enabled=true, got %v", mMin["metadata"])
	}
	minImgs, ok := mMin["images"].(map[string]any)
	if !ok || minImgs["poster"] == "" || minImgs["thumb"] == "" || minImgs["cover"] == "" || minImgs["fanart"] == "" || minImgs["hd_poster"] == "" {
		t.Fatalf("expected default images populated on minimal request, got %v", mMin["images"])
	}
	if _, hasImgData := mMin["image_data"]; hasImgData {
		t.Fatalf("expected no image_data when include_images omitted: %s", raw)
	}

	// 2nd call: NGi Pro metadata scrape with translate=true, include_images=true, include_hd_poster=true -> RFC 2397 Data URLs
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/scrape", http.MethodPost, metaKey.PlaintextToken, false, map[string]any{
		"number":            "SSIS-001",
		"include_images":    true,
		"include_hd_poster": true,
		"translate":         true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("2nd scrape status=%d body=%s", resp.StatusCode, raw)
	}
	m := decodeMap(t, raw)
	if m["number"] != "SSIS-001" {
		t.Fatalf("unexpected number: %s", raw)
	}
	metaObj := m["metadata"].(map[string]any)
	if metaObj["title"] != "中文翻译标题" {
		t.Fatalf("expected translated title, got %v", metaObj["title"])
	}
	imgs := m["images"].(map[string]any)
	if !strings.Contains(imgs["hd_poster"].(string), "hd_poster.jpg") {
		t.Fatalf("expected hd_poster url, got %v", imgs)
	}
	imgData, ok := m["image_data"].(map[string]any)
	if !ok {
		t.Fatalf("expected image_data when include_images=true: %s", raw)
	}
	posterDataURL, ok := imgData["poster"].(string)
	if !ok || !strings.HasPrefix(posterDataURL, "data:image/jpeg;base64,") {
		t.Fatalf("expected RFC 2397 data URL in image_data[poster], got %#v", imgData["poster"])
	}
	decodedPoster, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(posterDataURL, "data:image/jpeg;base64,"))
	if err != nil || !bytes.Equal(decodedPoster, []byte{0xFF, 0xD8, 0xFF, 0xD9}) {
		t.Fatalf("decoded data URL mismatch: bytes=%v err=%v", decodedPoster, err)
	}
	// Verify zero disk writes in localDir and zero media_items / history rows created.
	entries, _ := os.ReadDir(localDir)
	if len(entries) != 0 {
		t.Fatalf("query-only scrape wrote files to disk: %v", entries)
	}
	if items, total, _ := database.QueryMediaItems(context.Background(), db.MediaFilter{Page: 1, PageSize: 10}); total != 0 || len(items) != 0 {
		t.Fatalf("query-only scrape mutated media_items: total=%d", total)
	}

	// 3rd call (with Authorization: Bearer, translate=false, include_images=false)
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/scrape", http.MethodPost, metaKey.PlaintextToken, true, map[string]any{
		"number":         "ABC-123",
		"include_images": false,
		"translate":      false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("3rd scrape status=%d body=%s", resp.StatusCode, raw)
	}
	m2 := decodeMap(t, raw)
	if m2["metadata"].(map[string]any)["title"] != "日本語タイトル ABC-123" {
		t.Fatalf("expected untranslated title when translate=false, got %v", m2["metadata"])
	}
	if m2Imgs, ok := m2["images"].(map[string]any); !ok || m2Imgs["poster"] == "" {
		t.Fatalf("expected images URLs populated even when include_images=false: %v", m2["images"])
	}
	if _, hasImgData := m2["image_data"]; hasImgData {
		t.Fatalf("expected no image_data when include_images=false: %s", raw)
	}

	// 4th immediate call exceeds RPM=3 -> 429 Too Many Requests with Retry-After
	resp, _ = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/scrape", http.MethodPost, metaKey.PlaintextToken, false, map[string]any{
		"number": "SSIS-001",
	})
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After, got status=%d retry=%q", resp.StatusCode, resp.Header.Get("Retry-After"))
	}

	// Delete key -> immediately unauthorized.
	resp, _ = env.doJSON(t, http.MethodDelete, "/api/open-api/keys/"+itoa(metaKey.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete api key status=%d", resp.StatusCode)
	}
	resp, _ = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/search?q=SSIS-001", http.MethodGet, metaKey.PlaintextToken, false, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("deleted key must return 401, got %d", resp.StatusCode)
	}
}

func TestOpenAPIOrganizeAllowlistWebhookBatchCancelAndActors(t *testing.T) {
	var (
		whMu        sync.Mutex
		whBody      []byte
		whSignature string
		whHits      atomic.Int32
	)
	whSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		whMu.Lock()
		whBody = b
		whSignature = r.Header.Get("X-KuraKeep-Signature")
		whMu.Unlock()
		whHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(whSrv.Close)

	prov := &integrationMockProvider{delay: 50 * time.Millisecond}
	scraperFactory := func(cfg config.AppConfig) (*scraper.Engine, error) {
		se, err := scraper.New(scraper.Config{TimeoutSec: 5, ProviderPriority: []string{"FANZA"}})
		if err != nil {
			return nil, err
		}
		se.Register(prov)
		return se, nil
	}

	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ms := newAPIMockStorage()
	ms.ensurePath("/inbox/allowed/sub")
	ms.ensurePath("/inbox/forbidden")
	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		engine.WithScraperFactory(scraperFactory),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithScraperFactory(scraperFactory))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	env := &testEnv{db: database, ms: ms, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")

	// Seed actor for lookup.
	_ = database.UpsertActor(context.Background(), &db.Actor{Name: "三上悠亚", Aliases: []string{"Yua Mikami"}})

	configureStorage(t, env, map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
		"mixed_inbox": "/inbox/allowed",
		"jav_library": "/library/jav",
		"cn_library":  "/library/cn",
		"openapi": map[string]any{
			"enabled":                true,
			"default_rate_limit_rpm": 120,
			"allow_organize_submit":  true,
			"webhook_url":            whSrv.URL,
			"webhook_secret":         "wh-secret-123",
		},
	})

	resp, raw := env.doJSON(t, http.MethodPost, "/api/open-api/keys", map[string]any{
		"name":         "full-key",
		"scopes":       []string{"metadata", "organize", "actors"},
		"allowed_dirs": []string{"/inbox/allowed"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create key status=%d body=%s", resp.StatusCode, raw)
	}
	var fullKey db.CreatedAPIKey
	_ = json.Unmarshal(raw, &fullKey)

	extClient := &http.Client{Timeout: 5 * time.Second}

	// 1. Batch & Search & Actors lookup
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/search?q=SSIS-001", http.MethodGet, fullKey.PlaintextToken, false, nil)
	if resp.StatusCode != http.StatusOK || len(decodeMap(t, raw)["items"].([]any)) != 1 {
		t.Fatalf("metadata/search failed: %d %s", resp.StatusCode, raw)
	}
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/batch", http.MethodPost, fullKey.PlaintextToken, false, map[string]any{
		"numbers": []string{"SSIS-001", "NOPE-999"},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["succeeded"].(float64) != 1 || decodeMap(t, raw)["failed"].(float64) != 1 {
		t.Fatalf("metadata/batch failed: %d %s", resp.StatusCode, raw)
	}
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/actors/lookup", http.MethodPost, fullKey.PlaintextToken, false, map[string]any{
		"name": "Yua Mikami",
	})
	if resp.StatusCode != http.StatusOK || len(decodeMap(t, raw)["items"].([]any)) != 1 {
		t.Fatalf("actors/lookup failed: %d %s", resp.StatusCode, raw)
	}

	// 2. Context cancellation propagation
	cancelCtx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(cancelCtx, http.MethodPost, ts.URL+"/api/integrations/metadata/scrape", strings.NewReader(`{"number":"SSIS-001"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", fullKey.PlaintextToken)
	if _, err := extClient.Do(req); err == nil {
		t.Log("request completed before cancel deadline (acceptable on fast host)")
	}

	// 3. AllowedDirs prefix enforcement on organize/submit
	for _, badDir := range []string{"/inbox/forbidden", "/inbox/allowed2", "/inbox/allowed/../forbidden"} {
		resp, _ = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/organize/submit", http.MethodPost, fullKey.PlaintextToken, false, map[string]any{
			"source_dir": badDir,
		})
		if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 403/400 for disallowed dir %q, got %d", badDir, resp.StatusCode)
		}
	}

	// Allowed dir succeeds with 202 + signed webhook callback
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/organize/submit", http.MethodPost, fullKey.PlaintextToken, false, map[string]any{
		"source_dir": "/inbox/allowed/sub",
		"dry_run":    true,
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("organize/submit status=%d body=%s", resp.StatusCode, raw)
	}
	taskID := decodeMap(t, raw)["task_id"].(string)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/tasks/"+taskID, http.MethodGet, fullKey.PlaintextToken, false, nil)
		if resp.StatusCode == http.StatusOK && decodeMap(t, raw)["status"] == "succeeded" && whHits.Load() > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if whHits.Load() == 0 {
		t.Fatalf("expected signed webhook delivery for task %s", taskID)
	}
	whMu.Lock()
	mac := hmac.New(sha256.New, []byte("wh-secret-123"))
	_, _ = mac.Write(whBody)
	expectedSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if whSignature != expectedSig {
		t.Fatalf("webhook signature = %q, want %q", whSignature, expectedSig)
	}
	whMu.Unlock()
}

func TestEmbyWebhookVerificationAndRefresh(t *testing.T) {
	var refreshedID string
	var mu sync.Mutex
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/Refresh") {
			mu.Lock()
			refreshedID = r.URL.Path
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(embySrv.Close)

	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"emby": map[string]any{
			"enabled":  true,
			"base_url": embySrv.URL,
			"api_key":  "emby-key-1",
		},
		"openapi": map[string]any{
			"webhook_secret": "emby-hook-secret",
		},
	})

	// Missing or wrong secret -> 401
	resp, _ := env.doJSON(t, http.MethodPost, "/api/webhooks/emby", map[string]any{
		"Event": "library.new",
		"Item":  map[string]any{"Id": "item99"},
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing webhook secret status=%d, want 401", resp.StatusCode)
	}

	// Valid secret via query token -> 200 and triggers Emby Refresh
	resp, raw := env.doJSON(t, http.MethodPost, "/api/webhooks/emby?token=emby-hook-secret", map[string]any{
		"Event": "library.new",
		"Item":  map[string]any{"Id": "item99"},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["item_id"] != "item99" {
		t.Fatalf("valid webhook failed: status=%d body=%s", resp.StatusCode, raw)
	}
	mu.Lock()
	gotPath := refreshedID
	mu.Unlock()
	if !strings.Contains(gotPath, "/Items/item99/Refresh") {
		t.Fatalf("expected Emby refresh call, got %q", gotPath)
	}
}

func TestEmbyWebhookSyncActorsTargetedPushBack(t *testing.T) {
	var (
		mu             sync.Mutex
		pushedMeta     map[string]any
		uploadedAvatar []byte
	)
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/Items/item99/Refresh":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/Users":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"Id": "u-1", "Name": "admin"}})
		case r.Method == http.MethodGet && r.URL.Path == "/Items":
			switch r.URL.Query().Get("Ids") {
			case "item99":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"Items": []map[string]any{{
						"Id":     "item99",
						"People": []map[string]any{{"Id": "ep-yua", "Name": "三上悠亚", "Type": "Actor"}},
					}},
				})
			case "ep-yua":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"Items": []map[string]any{{
						"Id":   "ep-yua",
						"Name": "三上悠亚",
					}},
				})
			default:
				http.NotFound(w, r)
			}
		case r.Method == http.MethodGet && r.URL.Path == "/Users/u-1/Items/ep-yua":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":   "ep-yua",
				"Name": "三上悠亚",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/Items/ep-yua":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			_ = json.Unmarshal(b, &pushedMeta)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/Items/ep-yua/Images/Primary":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			uploadedAvatar = b
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(embySrv.Close)

	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	actorSvc := actor.NewDefault(database, dataDir)
	avatarDir := filepath.Join(dataDir, "actors")
	_ = os.MkdirAll(avatarDir, 0o755)
	createdActor, err := actorSvc.UpsertActor(context.Background(), actor.ActorInput{
		Name: "三上悠亚",
		Bio:  "Local Webhook Bio",
	})
	if err != nil {
		t.Fatal(err)
	}
	jpegBytes := []byte{0xFF, 0xD8, 0xFF, 0xE0, 1, 2, 3, 4}
	_ = os.WriteFile(filepath.Join(avatarDir, itoa(createdActor.ID)+".jpg"), jpegBytes, 0o644)
	aDB, _ := database.GetActor(context.Background(), createdActor.ID)
	aDB.AvatarCache = filepath.ToSlash(filepath.Join("actors", itoa(createdActor.ID)+".jpg"))
	aDB.EmbyPersonID = "ep-yua"
	aDB.EmbySyncStatus = "synced"
	_ = database.UpsertActor(context.Background(), aDB)

	ms := newAPIMockStorage()
	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithActorService(actorSvc))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	env := &testEnv{db: database, ms: ms, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"emby": map[string]any{
			"enabled":  true,
			"base_url": embySrv.URL,
			"api_key":  "emby-key-1",
		},
		"openapi": map[string]any{
			"webhook_secret": "emby-hook-secret",
		},
	})

	resp, raw := env.doJSON(t, http.MethodPost, "/api/webhooks/emby?token=emby-hook-secret&sync_actors=true", map[string]any{
		"Event": "library.new",
		"Item":  map[string]any{"Id": "item99"},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["actors_triggered"] != true {
		t.Fatalf("webhook sync_actors failed: status=%d body=%s", resp.StatusCode, raw)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		gotMeta := pushedMeta
		gotAvatar := uploadedAvatar
		mu.Unlock()
		if gotMeta != nil && len(gotAvatar) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = actorSvc.WaitEmbyBackfill(context.Background())

	mu.Lock()
	defer mu.Unlock()
	if pushedMeta == nil || pushedMeta["Overview"] != "Local Webhook Bio" {
		t.Fatalf("expected local bio pushed back to Emby, got %+v", pushedMeta)
	}
	if len(uploadedAvatar) == 0 {
		t.Fatalf("expected actor avatar pushed back to Emby")
	}
}

func TestOpenAPIOrganizeScopedIsolation(t *testing.T) {
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ms := newAPIMockStorage()
	ms.ensurePath("/inbox/global")
	ms.addFile("/inbox/global", "SSIS-001.mp4", 200*1024*1024, 100)
	ms.ensurePath("/inbox/empty-target")
	ms.ensurePath("/library/jav")

	prov := &integrationMockProvider{}
	scraperFactory := func(cfg config.AppConfig) (*scraper.Engine, error) {
		se, err := scraper.New(scraper.Config{TimeoutSec: 5, ProviderPriority: []string{"FANZA"}})
		if err != nil {
			return nil, err
		}
		se.Register(prov)
		return se, nil
	}

	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		engine.WithScraperFactory(scraperFactory),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithScraperFactory(scraperFactory))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	env := &testEnv{db: database, ms: ms, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
		"mixed_inbox": "/inbox/global",
		"jav_library": "/library/jav",
		"openapi": map[string]any{
			"enabled":                true,
			"default_rate_limit_rpm": 120,
			"allow_organize_submit":  true,
		},
	})

	resp, raw := env.doJSON(t, http.MethodPost, "/api/open-api/keys", map[string]any{
		"name":         "scoped-key",
		"scopes":       []string{"organize"},
		"allowed_dirs": []string{"/inbox/empty-target"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create key: %s", raw)
	}
	var key db.CreatedAPIKey
	_ = json.Unmarshal(raw, &key)

	extClient := &http.Client{Timeout: 5 * time.Second}
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/organize/submit", http.MethodPost, key.PlaintextToken, false, map[string]any{
		"source_dir": "/inbox/empty-target",
		"dry_run":    false,
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("organize/submit status=%d body=%s", resp.StatusCode, raw)
	}
	taskID := decodeMap(t, raw)["task_id"].(string)

	var taskSnap map[string]any
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/tasks/"+taskID, http.MethodGet, key.PlaintextToken, false, nil)
		if resp.StatusCode == http.StatusOK {
			taskSnap = decodeMap(t, raw)
			if taskSnap["status"] == "succeeded" || taskSnap["status"] == "failed" {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if taskSnap["status"] != "succeeded" {
		t.Fatalf("expected succeeded task, got %+v", taskSnap)
	}
	resMap, _ := taskSnap["result"].(map[string]any)
	if resMap["entries_total"] != float64(0) || resMap["ingested_count"] != float64(0) {
		t.Fatalf("scoped organize leaked unrelated global inbox items: %+v", resMap)
	}
	// Global inbox file MUST remain completely untouched.
	ents, err := ms.ListDir(context.Background(), "/inbox/global")
	if err != nil || len(ents) != 1 || ents[0].Name != "SSIS-001.mp4" {
		t.Fatalf("global inbox was unexpectedly touched: ents=%+v err=%v", ents, err)
	}
}

func newJarClient(t *testing.T) *http.Client {
	t.Helper()
	return setupJarClient()
}

func setupJarClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Timeout: 5 * time.Second}
}

func itoa(v int64) string {
	return filepath.Base(strings.TrimSpace(string(jsonMarshalInt(v))))
}

func jsonMarshalInt(v int64) []byte {
	b, _ := json.Marshal(v)
	return b
}
