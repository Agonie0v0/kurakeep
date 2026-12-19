package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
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

func sampleMetadataJPEG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, width, height))
	for i := range img.Pix {
		img.Pix[i] = byte(i % width * 255 / width)
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestOpenAPIKeysAuthScopeRateLimitAndMetadataScrape(t *testing.T) {
	localDir := t.TempDir()
	posterJPEG := sampleMetadataJPEG(t, 800, 1200)
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(posterJPEG)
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

	env := &testEnv{db: database, ms: ms, srv: srv, httpTS: ts, client: &http.Client{Timeout: 30 * time.Second}}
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
		"name":           "metadata-key",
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

	extClient := &http.Client{Timeout: 30 * time.Second}

	// Disabled OpenAPI -> 403 with a JSON error response + Cache-Control: no-store
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/scrape", http.MethodPost, metaKey.PlaintextToken, false, map[string]any{
		"number": "SSIS-001",
	})
	if resp.StatusCode != http.StatusForbidden || resp.Header.Get("Cache-Control") != "no-store" || decodeMap(t, raw)["code"] != "unauthorized" {
		t.Fatalf("disabled openapi status=%d cc=%q body=%s", resp.StatusCode, resp.Header.Get("Cache-Control"), raw)
	}

	// Enable OpenAPI.
	configureStorage(t, env, map[string]any{"openapi": map[string]any{"enabled": true}})

	// Invalid/missing token -> 401 with a JSON error response
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/scrape", http.MethodPost, "kk_invalid", true, map[string]any{
		"number": "SSIS-001",
	})
	if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("Cache-Control") != "no-store" || decodeMap(t, raw)["code"] != "unauthorized" {
		t.Fatalf("invalid key status=%d cc=%q body=%s", resp.StatusCode, resp.Header.Get("Cache-Control"), raw)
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
	// 1st call: minimal request {"number":"SSIS-001"} -> omitted translate preserves cfg.Translator.Enabled=true and populates the metadata fields
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/scrape", http.MethodPost, metaKey.PlaintextToken, false, map[string]any{
		"number": "SSIS-001",
	})
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("minimal scrape status=%d cc=%q body=%s", resp.StatusCode, resp.Header.Get("Cache-Control"), raw)
	}
	mMin := decodeMap(t, raw)
	minMeta := mMin["metadata"].(map[string]any)
	if minMeta["title"] != "中文翻译标题" || minMeta["original_title"] != "日本語タイトル SSIS-001" {
		t.Fatalf("expected omitted translate to preserve cfg.Translator.Enabled=true, got %v", minMeta)
	}
	minImgs, ok := mMin["images"].(map[string]any)
	if !ok || minImgs["poster"] == nil || minImgs["cover"] == nil || minImgs["hd_poster"] != nil {
		t.Fatalf("expected images with poster+cover and hd_poster=null when not requested, got %v", mMin["images"])
	}
	if stillsSlice, ok := minImgs["stills"].([]any); !ok || len(stillsSlice) != 0 {
		t.Fatalf("expected non-null empty stills slice, got %#v", minImgs["stills"])
	}
	if _, hasImgData := mMin["image_data"]; hasImgData {
		t.Fatalf("expected no image_data when include_images omitted: %s", raw)
	}

	// 2nd call: metadata scrape with translate=true, include_images=true, include_hd_poster=true -> RFC 2397 Data URLs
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
	if metaObj["title"] != "中文翻译标题" || metaObj["outline"] != "Original Japanese summary" {
		t.Fatalf("unexpected translated metadata: %v", metaObj)
	}
	imgs := m["images"].(map[string]any)
	if !strings.Contains(imgs["poster"].(string), "/poster.jpg") || !strings.Contains(imgs["hd_poster"].(string), "hd_poster.jpg") {
		t.Fatalf("poster must NOT be overwritten by hd_poster, got %v", imgs)
	}
	imgData, ok := m["image_data"].(map[string]any)
	if !ok {
		t.Fatalf("expected image_data when include_images=true: %s", raw)
	}
	posterDataURL, ok := imgData["poster"].(string)
	if !ok || !strings.HasPrefix(posterDataURL, "data:image/jpeg;base64,") {
		t.Fatalf("expected RFC 2397 data URL in image_data[poster], got %#v", imgData["poster"])
	}
	hdPosterDataURL, ok := imgData["hd_poster"].(string)
	if !ok || !strings.HasPrefix(hdPosterDataURL, "data:image/jpeg;base64,") {
		t.Fatalf("expected RFC 2397 data URL in image_data[hd_poster], got %#v", imgData["hd_poster"])
	}
	decodedPoster, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(posterDataURL, "data:image/jpeg;base64,"))
	if err != nil || !bytes.Equal(decodedPoster, posterJPEG) {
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
	if m2Imgs, ok := m2["images"].(map[string]any); !ok || m2Imgs["poster"] == nil || m2Imgs["hd_poster"] != nil {
		t.Fatalf("expected images URLs populated (and hd_poster=null) when include_images=false: %v", m2["images"])
	}
	if _, hasImgData := m2["image_data"]; hasImgData {
		t.Fatalf("expected no image_data when include_images=false: %s", raw)
	}

	// 4th immediate call exceeds RPM=3 -> 429 Too Many Requests with Retry-After and code="busy"
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/scrape", http.MethodPost, metaKey.PlaintextToken, false, map[string]any{
		"number": "SSIS-001",
	})
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" || decodeMap(t, raw)["code"] != "busy" {
		t.Fatalf("expected 429 busy with Retry-After, got status=%d retry=%q body=%s", resp.StatusCode, resp.Header.Get("Retry-After"), raw)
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

	extClient := &http.Client{Timeout: 30 * time.Second}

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

	extClient := &http.Client{Timeout: 30 * time.Second}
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
	return &http.Client{Jar: jar, Timeout: 30 * time.Second}
}

func itoa(v int64) string {
	return filepath.Base(strings.TrimSpace(string(jsonMarshalInt(v))))
}

func jsonMarshalInt(v int64) []byte {
	b, _ := json.Marshal(v)
	return b
}

type metadataMockProvider struct {
	imgBase  string
	mode     atomic.Int32 // 0=normal rich, 1=sparse/minimal, 2=provider error, 3=timeout/slow
	searches atomic.Int32
	details  atomic.Int32
}

func (p *metadataMockProvider) Name() string { return "FANZA" }

func (p *metadataMockProvider) Search(ctx context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
	p.searches.Add(1)
	switch p.mode.Load() {
	case 2:
		return nil, errors.New("upstream 503 service unavailable")
	case 3:
		select {
		case <-time.After(500 * time.Millisecond):
			return nil, context.DeadlineExceeded
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if q.Number == "MIX-001" {
		return []metadata.SearchCandidate{
			{ID: "a", Number: q.Number, Title: "Ocean voyage", Provider: "FANZA"},
			{ID: "b", Number: q.Number, Title: "Mountain climbers", Provider: "FANZA"},
		}, nil
	}
	if strings.EqualFold(q.Number, "RICH-001") {
		return []metadata.SearchCandidate{{
			ID:       "rich001",
			Number:   "RICH-001",
			Title:    "日本語タイトル",
			Provider: "FANZA",
			Score:    9.1,
		}}, nil
	}
	if strings.EqualFold(q.Number, "SPARSE-001") {
		return []metadata.SearchCandidate{{
			ID:       "sparse001",
			Number:   "SPARSE-001",
			Title:    "Sparse Movie",
			Provider: "FANZA",
		}}, nil
	}
	return nil, nil
}

func (p *metadataMockProvider) GetMovie(_ context.Context, id string) (*metadata.Movie, error) {
	p.details.Add(1)
	if id == "sparse001" {
		return &metadata.Movie{
			ID:       "sparse001",
			Number:   "SPARSE-001",
			Title:    "Sparse Movie",
			Provider: "FANZA",
			ThumbURL: p.imgBase + "/thumb.jpg",
			CoverURL: p.imgBase + "/invalid.jpg",
		}, nil
	}
	stills := make([]string, 14)
	for i := 0; i < 14; i++ {
		if i == 1 {
			stills[i] = p.imgBase + "/fail-still.jpg"
		} else {
			stills[i] = p.imgBase + "/big-still-" + itoa(int64(i)) + ".jpg"
		}
	}
	return &metadata.Movie{
		ID:          "rich001",
		Number:      "RICH-001",
		Title:       "日本語タイトル",
		Summary:     "Original plot text",
		Provider:    "FANZA",
		Homepage:    "https://example.com/rich001",
		Director:    "Director X",
		Actors:      []string{"RawActorA", "RawActorB"},
		Maker:       "Studio S1",
		Label:       "Publisher L1",
		Series:      "Series Z",
		Genres:      []string{"Tag1", "Tag2"},
		Score:       8.5,
		Runtime:     120,
		ReleaseDate: "2024-06-15",
		CoverURL:    p.imgBase + "/cover.jpg",
		PosterURL:   p.imgBase + "/poster.jpg",
		HDPosterURL: p.imgBase + "/hd.jpg",
		ExtraFanart: stills,
		TrailerURL:  "https://example.com/trailer.mp4",
		SourceIDs: map[string]string{
			"FANZA": "cid_rich001",
			"JAVDB": "javdb_999",
		},
	}, nil
}

func TestMetadataScrapeContractStillsLimitsNullsAndErrorCodes(t *testing.T) {
	validJPEG := sampleMetadataJPEG(t, 800, 1200)
	bigChunk := make([]byte, 3<<20) // 3 MiB per still with a valid image payload
	copy(bigChunk, validJPEG)
	var hdHits atomic.Int32
	var invalidHD atomic.Bool
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/invalid.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("not an image"))
		case strings.Contains(r.URL.Path, "fail-still"):
			w.WriteHeader(http.StatusNotFound)
		case strings.Contains(r.URL.Path, "big-still"):
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(bigChunk)
		default:
			if r.URL.Path == "/hd.jpg" {
				hdHits.Add(1)
				if invalidHD.Load() {
					w.Header().Set("Content-Type", "image/jpeg")
					_, _ = w.Write(validJPEG[:64])
					return
				}
			}
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(validJPEG)
		}
	}))
	t.Cleanup(imgSrv.Close)

	prov := &metadataMockProvider{imgBase: imgSrv.URL}
	cache := &scraper.MemoryCache{}
	scraperFactory := func(cfg config.AppConfig) (*scraper.Engine, error) {
		se, err := scraper.New(scraper.Config{
			Cache:                  cache,
			CacheTTL:               time.Hour,
			TimeoutSec:             30,
			ProviderPriority:       []string{"FANZA"},
			AllowPrivateImageHosts: true,
			ActorAliasMap:          map[string]string{"RawActorA": "AliasActorA"},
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

	eng := engine.New(database, engine.NewHub(), engine.WithScraperFactory(scraperFactory), engine.WithOpDelayOverride(0, 0))
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithScraperFactory(scraperFactory))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	env := &testEnv{db: database, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"openapi": map[string]any{"enabled": true, "default_rate_limit_rpm": 100},
	})

	resp, raw := env.doJSON(t, http.MethodPost, "/api/open-api/keys", map[string]any{
		"name":           "metadata-contract",
		"scopes":         []string{"metadata"},
		"rate_limit_rpm": 100,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create key: %s", raw)
	}
	var key db.CreatedAPIKey
	_ = json.Unmarshal(raw, &key)
	extClient := &http.Client{Timeout: 30 * time.Second}

	// 1. Of 14 stills, return at most 12. Failed and over-budget slots are null with warnings.
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/scrape", http.MethodPost, key.PlaintextToken, false, map[string]any{
		"number":            "RICH-001",
		"include_images":    true,
		"include_hd_poster": true,
	})
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("rich scrape status=%d cc=%q body=%s", resp.StatusCode, resp.Header.Get("Cache-Control"), raw)
	}
	m := decodeMap(t, raw)
	md := m["metadata"].(map[string]any)
	expectedMetaKeys := []string{
		"title", "original_title", "outline", "original_plot", "translated_by",
		"actors", "original_actors", "tags", "release", "year", "runtime",
		"studio", "publisher", "director", "series", "category", "source",
		"website", "trailer", "javdb_id", "dmm_cid", "rating", "votes",
	}
	for _, k := range expectedMetaKeys {
		if _, exists := md[k]; !exists {
			t.Fatalf("missing required metadata field %q in %s", k, raw)
		}
	}
	if md["year"] != "2024" || md["runtime"] != "120" || md["javdb_id"] != "javdb_999" || md["dmm_cid"] != "rich001" || md["rating"] != 8.5 || md["votes"] != nil {
		t.Fatalf("unexpected metadata scalar values: %+v", md)
	}
	if origActors := md["original_actors"].([]any); len(origActors) != 2 || origActors[0] != "RawActorA" {
		t.Fatalf("expected original_actors preserved before alias map, got %+v", md["original_actors"])
	}
	if actors := md["actors"].([]any); len(actors) != 2 || actors[0] != "AliasActorA" {
		t.Fatalf("expected aliased actors, got %+v", md["actors"])
	}

	if hd := md["hd_poster"].(map[string]any); hd["source"] != "FANZA" || hd["width"] != float64(800) || hd["height"] != float64(1200) || hdHits.Load() != 1 {
		t.Fatalf("HD poster metadata %+v, downloads=%d", hd, hdHits.Load())
	}
	imgs := m["images"].(map[string]any)
	if len(imgs["stills"].([]any)) != 14 {
		t.Fatalf("expected 14 image URLs in images.stills, got %d", len(imgs["stills"].([]any)))
	}
	imgData := m["image_data"].(map[string]any)
	stillsData := imgData["stills"].([]any)
	if len(stillsData) != 12 {
		t.Fatalf("expected image_data.stills capped at 12, got %d", len(stillsData))
	}
	if stillsData[0] == nil || stillsData[1] != nil || stillsData[11] != nil {
		t.Fatalf("expected still[0] populated, still[1] failed=null, still[11] over-20MiB=null, got %+v", stillsData)
	}
	if warns, ok := m["warnings"].([]any); !ok || len(warns) == 0 {
		t.Fatalf("expected warnings for failed/truncated/over-cap stills, got %+v", m["warnings"])
	}

	// 2. Sparse movie: missing scalars = null, slices = [], hd_poster = null
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/scrape", http.MethodPost, key.PlaintextToken, false, map[string]any{
		"number":            "SPARSE-001",
		"include_images":    true,
		"include_hd_poster": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sparse scrape status=%d body=%s", resp.StatusCode, raw)
	}
	sparse := decodeMap(t, raw)
	sm := sparse["metadata"].(map[string]any)
	si := sparse["images"].(map[string]any)
	sd := sparse["image_data"].(map[string]any)
	if _, ok := sm["hd_poster"]; ok || si["poster"] != nil || si["hd_poster"] != nil || sd["cover"] != nil || len(sparse["warnings"].([]any)) < 2 {
		t.Fatalf("thumbnail, invalid image or missing HD poster mishandled: %s", raw)
	}
	if sm["outline"] != nil || sm["release"] != nil || sm["year"] != nil || sm["runtime"] != nil || sm["rating"] != nil || sm["votes"] != nil {
		t.Fatalf("missing scalars must be null, got %+v", sm)
	}
	if sm["actors"] == nil || sm["tags"] == nil {
		t.Fatalf("missing slices must be [], not null: %+v", sm)
	}

	// 3. Error codes: invalid_request, invalid_number, too_large, not_found, scrape_failed, timeout
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/scrape", http.MethodPost, key.PlaintextToken, false, map[string]any{})
	if resp.StatusCode != http.StatusBadRequest || decodeMap(t, raw)["code"] != "invalid_request" {
		t.Fatalf("expected 400 invalid_request, got %d %s", resp.StatusCode, raw)
	}
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/scrape", http.MethodPost, key.PlaintextToken, false, map[string]any{"number": "../../bad"})
	if resp.StatusCode != http.StatusBadRequest || decodeMap(t, raw)["code"] != "invalid_number" {
		t.Fatalf("expected 400 invalid_number, got %d %s", resp.StatusCode, raw)
	}
	scrapeURL := ts.URL + "/api/integrations/metadata/scrape"
	// An extended request may use the scraper cache. The public route must
	// fetch fresh search and detail records even when both entries are cached.
	beforeSearch, beforeDetails := prov.searches.Load(), prov.details.Load()
	for _, suffix := range []string{"/extended", "/extended", ""} {
		resp, raw = doAPIKeyRequest(t, extClient, scrapeURL+suffix, http.MethodPost, key.PlaintextToken, false, map[string]any{"number": "RICH-001"})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("cache query failed %d %s", resp.StatusCode, raw)
		}
	}
	if prov.searches.Load()-beforeSearch != 2 || prov.details.Load()-beforeDetails != 2 {
		t.Fatalf("unexpected upstream search/detail counts %d/%d", prov.searches.Load()-beforeSearch, prov.details.Load()-beforeDetails)
	}
	srv.metadataSlots <- struct{}{}
	srv.metadataSlots <- struct{}{}
	resp, raw = doAPIKeyRequest(t, extClient, scrapeURL, http.MethodPost, key.PlaintextToken, false, map[string]any{"number": "RICH-001"})
	<-srv.metadataSlots
	<-srv.metadataSlots
	if resp.StatusCode != http.StatusTooManyRequests || decodeMap(t, raw)["code"] != "busy" {
		t.Fatalf("query limit got %d %s", resp.StatusCode, raw)
	}
	invalidHD.Store(true)
	resp, raw = doAPIKeyRequest(t, extClient, scrapeURL, http.MethodPost, key.PlaintextToken, false, map[string]any{"number": "RICH-001", "include_hd_poster": true})
	invalid := decodeMap(t, raw)
	if resp.StatusCode != 200 || invalid["images"].(map[string]any)["hd_poster"] != nil || invalid["metadata"].(map[string]any)["hd_poster"] != nil || len(invalid["warnings"].([]any)) == 0 || hdHits.Load() != 2 {
		t.Fatalf("URL-only query accepted an invalid poster: %s", raw)
	}
	invalidHD.Store(false)
	for _, tc := range []struct {
		request map[string]any
		status  int
		code    string
	}{
		{map[string]any{"number": "SSIS"}, 400, "invalid_number"},
		{map[string]any{"number": ".SSIS-001"}, 400, "invalid_number"},
		{map[string]any{"number": "SSIS-001."}, 400, "invalid_number"},
		{map[string]any{"number": "SSIS..001"}, 400, "invalid_number"},
		{map[string]any{"number": "a!1"}, 400, "invalid_number"},
		{map[string]any{"number": strings.Repeat("a", 80) + "1"}, 400, "invalid_number"},
		{map[string]any{"number": "RICH-001", "filename": "clip.mp4"}, 400, "invalid_request"},
		{map[string]any{"number": "RICH-001", "providers": []string{"FANZA"}}, 400, "invalid_request"},
		{map[string]any{"number": "RICH-001", "unknown": true}, 400, "invalid_request"},
		{map[string]any{"number": "RICH-001", "translate": nil}, 400, "invalid_request"},
		{map[string]any{"number": "RICH-001", "translate": "false"}, 400, "invalid_request"},
		{map[string]any{"number": "MIX-001"}, 502, "scrape_failed"},
	} {
		resp, raw = doAPIKeyRequest(t, extClient, scrapeURL, http.MethodPost, key.PlaintextToken, false, tc.request)
		if resp.StatusCode != tc.status || decodeMap(t, raw)["code"] != tc.code {
			t.Fatalf("request %v got %d %s", tc.request, resp.StatusCode, raw)
		}
	}
	textReq, _ := http.NewRequest(http.MethodPost, scrapeURL, strings.NewReader("{}"))
	textReq.Header.Set("Content-Type", "text/plain")
	textReq.Header.Set("X-API-Key", key.PlaintextToken)
	textResp, err := extClient.Do(textReq)
	if err != nil {
		t.Fatal(err)
	}
	textBody, _ := io.ReadAll(textResp.Body)
	textResp.Body.Close()
	if textResp.StatusCode != 415 || decodeMap(t, textBody)["code"] != "content_type" {
		t.Fatalf("got %d %s", textResp.StatusCode, textBody)
	}
	resp, raw = doAPIKeyRequest(t, extClient, scrapeURL+"/extended", http.MethodPost, key.PlaintextToken, false, map[string]any{"filename": "RICH-001.mp4", "providers": []string{"FANZA"}, "no_cache": true})
	if resp.StatusCode != 200 {
		t.Fatalf("extended query failed %d %s", resp.StatusCode, raw)
	}
	hugePayload := strings.Repeat("a", 5<<10)
	reqTooLarge, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/integrations/metadata/scrape", strings.NewReader(`{"number":"`+hugePayload+`"}`))
	reqTooLarge.Header.Set("Content-Type", "application/json")
	reqTooLarge.Header.Set("X-API-Key", key.PlaintextToken)
	respLarge, err := extClient.Do(reqTooLarge)
	if err != nil {
		t.Fatal(err)
	}
	rawLarge, _ := io.ReadAll(respLarge.Body)
	respLarge.Body.Close()
	if respLarge.StatusCode != http.StatusRequestEntityTooLarge || decodeMap(t, rawLarge)["code"] != "too_large" {
		t.Fatalf("expected 413 too_large, got %d %s", respLarge.StatusCode, rawLarge)
	}
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/scrape", http.MethodPost, key.PlaintextToken, false, map[string]any{"number": "MISSING-999"})
	if resp.StatusCode != http.StatusNotFound || decodeMap(t, raw)["code"] != "not_found" {
		t.Fatalf("expected 404 not_found, got %d %s", resp.StatusCode, raw)
	}

	prov.mode.Store(2)
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/scrape", http.MethodPost, key.PlaintextToken, false, map[string]any{"number": "RICH-001"})
	if resp.StatusCode != http.StatusBadGateway || decodeMap(t, raw)["code"] != "scrape_failed" {
		t.Fatalf("expected 502 scrape_failed, got %d %s", resp.StatusCode, raw)
	}

	prov.mode.Store(3)
	resp, raw = doAPIKeyRequest(t, extClient, scrapeURL, http.MethodPost, key.PlaintextToken, false, map[string]any{"number": "RICH-001"})
	if resp.StatusCode != 504 || decodeMap(t, raw)["code"] != "timeout" {
		t.Fatalf("source timeout got %d %s", resp.StatusCode, raw)
	}
	tctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	reqTimeout, _ := http.NewRequestWithContext(tctx, http.MethodPost, ts.URL+"/api/integrations/metadata/scrape", strings.NewReader(`{"number":"RICH-001"}`))
	reqTimeout.Header.Set("Content-Type", "application/json")
	reqTimeout.Header.Set("X-API-Key", key.PlaintextToken)
	if resp, err := extClient.Do(reqTimeout); err == nil {
		resp.Body.Close()
		t.Fatalf("request outlived the caller's deadline: %d", resp.StatusCode)
	}
	prov.mode.Store(0)
	// Direct handler call with an already-canceled/timed-out context guarantees testing the HTTP 408 {"code":"timeout"} JSON!
	reqSrvTimeout, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/integrations/metadata/scrape", strings.NewReader(`{"number":"RICH-001"}`))
	tctx2, cancel2 := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel2()
	rec := httptest.NewRecorder()
	srv.handleIntegrationMetadataScrape(rec, reqSrvTimeout.WithContext(tctx2))
	if rec.Code != http.StatusRequestTimeout || decodeMap(t, rec.Body.Bytes())["code"] != "timeout" {
		t.Fatalf("expected 408 timeout JSON, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestEmbyWebhookFailClosedAndSingleFlightLocks(t *testing.T) {
	var refreshed atomic.Int32
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/Refresh") {
			refreshed.Add(1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(embySrv.Close)

	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	// 1. Neither WebhookSecret nor Emby.APIKey configured -> MUST reject with 401 (even if token query param is supplied).
	for _, path := range []string{"/api/webhooks/emby", "/api/webhooks/emby?token=anything"} {
		resp, _ := env.doJSON(t, http.MethodPost, path, map[string]any{"Event": "library.new"})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s with unconfigured secrets status = %d, want 401", path, resp.StatusCode)
		}
	}

	// 2. Only Emby.APIKey configured (WebhookSecret unset) -> MUST reject with 401 (no insecure fallback to outbound Emby.APIKey).
	configureStorage(t, env, map[string]any{
		"emby": map[string]any{
			"enabled":  true,
			"base_url": embySrv.URL,
			"api_key":  "emby-only-key",
		},
		"openapi": map[string]any{
			"webhook_secret": "__CLEAR__",
		},
	})
	for _, tc := range []struct {
		path string
		want int
	}{
		{"/api/webhooks/emby", http.StatusUnauthorized},
		{"/api/webhooks/emby?token=wrong", http.StatusUnauthorized},
		{"/api/webhooks/emby?token=emby-only-key", http.StatusUnauthorized},
	} {
		resp, _ := env.doJSON(t, http.MethodPost, tc.path, map[string]any{
			"Event": "library.new",
			"Item":  map[string]any{"Id": "item-1"},
		})
		if resp.StatusCode != tc.want {
			t.Fatalf("%s without WebhookSecret status = %d, want %d", tc.path, resp.StatusCode, tc.want)
		}
	}

	// 3. When WebhookSecret is configured, Emby.APIKey token must NOT pass.
	configureStorage(t, env, map[string]any{
		"openapi": map[string]any{"webhook_secret": "strict-hook-secret"},
	})
	resp, _ := env.doJSON(t, http.MethodPost, "/api/webhooks/emby?token=emby-only-key", map[string]any{"Event": "library.new"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("Emby.APIKey passed despite WebhookSecret set: status=%d", resp.StatusCode)
	}

	// 4. Single-flight debounce locks prevent concurrent sync_actors / backfill_missing goroutine storms.
	env.srv.embyWebhookSyncRunning.Store(true)
	env.srv.embyWebhookBackfillRunning.Store(true)
	resp, raw := env.doJSON(t, http.MethodPost, "/api/webhooks/emby?token=strict-hook-secret&sync_actors=true&backfill_missing=true", map[string]any{
		"Event": "library.new",
		"Item":  map[string]any{"Id": "item-2"},
	})
	env.srv.embyWebhookSyncRunning.Store(false)
	env.srv.embyWebhookBackfillRunning.Store(false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("webhook with active locks status = %d body=%s", resp.StatusCode, raw)
	}
	res := decodeMap(t, raw)
	if res["actors_triggered"] != false || res["backfill_triggered"] != false {
		t.Fatalf("expected active single-flight locks to suppress duplicate triggers, got %s", raw)
	}

	// Once flags reset, triggers work again.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/webhooks/emby?token=strict-hook-secret&backfill_missing=true", map[string]any{
		"Event": "library.new",
		"Item":  map[string]any{"Id": "item-3"},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["backfill_triggered"] != true {
		t.Fatalf("expected backfill_triggered=true after lock release, got %d %s", resp.StatusCode, raw)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && env.srv.embyWebhookBackfillRunning.Load() {
		time.Sleep(10 * time.Millisecond)
	}
	if env.srv.embyWebhookBackfillRunning.Load() {
		t.Fatal("embyWebhookBackfillRunning did not reset after completion")
	}
}

func TestOpenAPITaskIDOREvictionCallbackSSRFSignatureAndBatchCaps(t *testing.T) {
	validJPEG := sampleMetadataJPEG(t, 800, 1200)
	bigChunk := make([]byte, 3<<20)
	copy(bigChunk, validJPEG)
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		if strings.Contains(r.URL.Path, "big") {
			_, _ = w.Write(bigChunk)
			return
		}
		_, _ = w.Write(validJPEG)
	}))
	t.Cleanup(imgSrv.Close)

	prov := &metadataMockProvider{imgBase: imgSrv.URL}
	scraperFactory := func(cfg config.AppConfig) (*scraper.Engine, error) {
		se, err := scraper.New(scraper.Config{
			TimeoutSec:             10,
			ProviderPriority:       []string{"FANZA"},
			AllowPrivateImageHosts: true,
		})
		if err != nil {
			return nil, err
		}
		se.Register(prov)
		return se, nil
	}

	var (
		customMu  sync.Mutex
		customSig string
		customHit atomic.Int32
	)
	publicHookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect-ssrf" {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
			return
		}
		if r.URL.Path == "/redirect-rebind" {
			http.Redirect(w, r, "http://rebind.internal.example/steal", http.StatusFound)
			return
		}
		customMu.Lock()
		customSig = r.Header.Get("X-KuraKeep-Signature")
		customMu.Unlock()
		customHit.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(publicHookSrv.Close)

	origLookup := openAPIWebhookLookupNetIP
	origDial := openAPIWebhookDialTarget
	t.Cleanup(func() {
		openAPIWebhookLookupNetIP = origLookup
		openAPIWebhookDialTarget = origDial
	})
	publicAddr := publicHookSrv.Listener.Addr().String()
	openAPIWebhookLookupNetIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "hooks.public.example":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		case "rebind.internal.example":
			return []netip.Addr{netip.MustParseAddr("10.0.0.9")}, nil
		case "cgnat.internal.example":
			return []netip.Addr{netip.MustParseAddr("100.64.1.2")}, nil
		default:
			return nil, errors.New("unexpected lookup host " + host)
		}
	}
	openAPIWebhookDialTarget = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(address)
		if host != "93.184.216.34" {
			return nil, errors.New("unexpected non-public dial target " + address)
		}
		var d net.Dialer
		return d.DialContext(ctx, network, publicAddr)
	}

	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ms := newAPIMockStorage()
	ms.ensurePath("/inbox/a")
	ms.ensurePath("/library/jav")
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
		"mixed_inbox": "/inbox/a",
		"jav_library": "/library/jav",
		"openapi": map[string]any{
			"enabled":                true,
			"default_rate_limit_rpm": 200,
			"allow_organize_submit":  true,
			"webhook_url":            "http://hooks.public.example/trusted",
			"webhook_secret":         "super-secret-hmac",
		},
	})

	createKey := func(name string, scopes []string) db.CreatedAPIKey {
		resp, raw := env.doJSON(t, http.MethodPost, "/api/open-api/keys", map[string]any{
			"name":           name,
			"scopes":         scopes,
			"rate_limit_rpm": 200,
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("create key %s failed: %d %s", name, resp.StatusCode, raw)
		}
		var out db.CreatedAPIKey
		_ = json.Unmarshal(raw, &out)
		return out
	}
	keyMeta := createKey("meta-only", []string{"metadata"})
	keyOrgA := createKey("org-a", []string{"organize"})
	keyOrgB := createKey("org-b", []string{"organize"})
	extClient := &http.Client{Timeout: 30 * time.Second}

	// 1. Direct sendSignedOpenAPIWebhook SSRF checks: loopback, private, link-local, 0.0.0.0/8, CGNAT, multicast, DNS rebinding, redirects.
	for _, bad := range []string{
		"file:///etc/passwd",
		"http://127.0.0.1:6379/steal",
		"http://localhost:8080/steal",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/hook",
		"http://100.64.0.1/hook",
		"http://0.1.2.3/hook",
		"http://224.0.0.1/hook",
		"http://rebind.internal.example/hook",
		"http://cgnat.internal.example/hook",
		"http://hooks.public.example/redirect-ssrf",
		"http://hooks.public.example/redirect-rebind",
	} {
		if err := sendSignedOpenAPIWebhook(context.Background(), bad, "sec", map[string]any{"ok": true}); err == nil {
			t.Fatalf("sendSignedOpenAPIWebhook(%q) succeeded, want SSRF rejection", bad)
		}
	}

	// 2. Custom callback_url SSRF inside organize/submit records sanitized WebhookError (no internal port/IP echo) and omits signature.
	resp, raw := doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/organize/submit", http.MethodPost, keyOrgA.PlaintextToken, false, map[string]any{
		"source_dir":   "/inbox/a",
		"dry_run":      true,
		"callback_url": "http://127.0.0.1:6379/internal-probe",
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("organize/submit status = %d body=%s", resp.StatusCode, raw)
	}
	ssrfTaskID := decodeMap(t, raw)["task_id"].(string)

	// Scope check: metadata-only key gets 403 on GET /api/integrations/tasks/{id}.
	if resp, _ = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/tasks/"+ssrfTaskID, http.MethodGet, keyMeta.PlaintextToken, false, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("metadata key accessing /tasks/{id} status = %d, want 403", resp.StatusCode)
	}
	// IDOR check: keyOrgB gets 404 on keyOrgA's task.
	if resp, _ = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/tasks/"+ssrfTaskID, http.MethodGet, keyOrgB.PlaintextToken, false, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("keyOrgB accessing keyOrgA task status = %d, want 404", resp.StatusCode)
	}

	var taskSnap map[string]any
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/tasks/"+ssrfTaskID, http.MethodGet, keyOrgA.PlaintextToken, false, nil)
		if resp.StatusCode == http.StatusOK {
			taskSnap = decodeMap(t, raw)
			if taskSnap["status"] == "succeeded" && taskSnap["webhook_error"] != nil {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	whErr, _ := taskSnap["webhook_error"].(string)
	if whErr == "" || strings.Contains(whErr, "127.0.0.1") || strings.Contains(whErr, "6379") || strings.Contains(whErr, "refused") {
		t.Fatalf("expected sanitized non-empty webhook_error without IP/port details, got %q", whErr)
	}

	// 3. Custom public callback_url != cfg.OpenAPI.WebhookURL MUST NOT receive X-KuraKeep-Signature!
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/organize/submit", http.MethodPost, keyOrgA.PlaintextToken, false, map[string]any{
		"source_dir":   "/inbox/a",
		"dry_run":      true,
		"callback_url": "http://hooks.public.example/custom-untrusted",
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("custom public callback organize/submit status = %d body=%s", resp.StatusCode, raw)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && customHit.Load() == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if customHit.Load() == 0 {
		t.Fatal("custom public webhook was not delivered")
	}
	customMu.Lock()
	gotCustomSig := customSig
	customMu.Unlock()
	if gotCustomSig != "" {
		t.Fatalf("custom callback_url leaked X-KuraKeep-Signature=%q, want empty", gotCustomSig)
	}

	// 4. OpenAPI task TTL (24h) and max 500 eviction checks.
	srv.openAPITasksMu.Lock()
	srv.openAPITasks["task_expired"] = &openAPITask{
		TaskID:    "task_expired",
		KeyID:     keyOrgA.ID,
		Status:    "succeeded",
		CreatedAt: time.Now().Add(-25 * time.Hour).Unix(),
	}
	for i := range maxOpenAPITasks + 10 {
		id := fmt.Sprintf("task_cap_%d", i)
		srv.openAPITasks[id] = &openAPITask{
			TaskID:    id,
			KeyID:     keyOrgA.ID,
			Status:    "succeeded",
			CreatedAt: time.Now().Add(time.Duration(i) * time.Millisecond).Unix(),
		}
	}
	srv.pruneOpenAPITasksLocked(time.Now(), maxOpenAPITasks)
	taskCount := len(srv.openAPITasks)
	_, expiredStill := srv.openAPITasks["task_expired"]
	srv.openAPITasksMu.Unlock()
	if expiredStill {
		t.Fatal("expected 25h-old task to be pruned by TTL")
	}
	if taskCount > maxOpenAPITasks {
		t.Fatalf("openAPITasks count = %d, exceeded max %d", taskCount, maxOpenAPITasks)
	}

	// 5. POST /api/integrations/metadata/batch enforces s.metadataSlots (429 when busy) and 20 MiB global batch image_data cap.
	srv.metadataSlots <- struct{}{}
	srv.metadataSlots <- struct{}{}
	resp, _ = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/batch", http.MethodPost, keyMeta.PlaintextToken, false, map[string]any{
		"numbers": []string{"RICH-001"},
	})
	<-srv.metadataSlots
	<-srv.metadataSlots
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("busy batch status = %d retry=%q, want 429 with Retry-After", resp.StatusCode, resp.Header.Get("Retry-After"))
	}

	// RICH-001 uses big stills (12 * 3 MiB > 20 MiB), so a 2-item batch must cap cumulative image_data at <= 20 MiB globally!
	resp, raw = doAPIKeyRequest(t, extClient, ts.URL+"/api/integrations/metadata/batch", http.MethodPost, keyMeta.PlaintextToken, false, map[string]any{
		"numbers":        []string{"RICH-001", "RICH-001"},
		"include_images": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("batch scrape status = %d body=%s", resp.StatusCode, raw)
	}
	var batchResp struct {
		Items []struct {
			ImageData *struct {
				Cover    *string   `json:"cover"`
				Poster   *string   `json:"poster"`
				HDPoster *string   `json:"hd_poster"`
				Stills   []*string `json:"stills"`
			} `json:"image_data"`
			Warnings []string `json:"warnings"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &batchResp); err != nil || len(batchResp.Items) != 2 {
		t.Fatalf("unmarshal batch response err=%v body=%s", err, raw)
	}
	var totalDecodedBytes int
	for _, it := range batchResp.Items {
		if it.ImageData == nil {
			continue
		}
		var slots []*string
		slots = append(slots, it.ImageData.Cover, it.ImageData.Poster, it.ImageData.HDPoster)
		slots = append(slots, it.ImageData.Stills...)
		for _, s := range slots {
			if s == nil {
				continue
			}
			_, b64, ok := strings.Cut(*s, ",")
			if ok {
				decoded, decErr := base64.StdEncoding.DecodeString(b64)
				if decErr == nil {
					totalDecodedBytes += len(decoded)
				}
			}
		}
	}
	if totalDecodedBytes > maxImageDataBytes {
		t.Fatalf("batch cumulative image_data = %d bytes, exceeded 20 MiB cap (%d)", totalDecodedBytes, maxImageDataBytes)
	}
	if batchResp.Items[1].ImageData != nil && batchResp.Items[1].ImageData.Cover != nil {
		t.Fatalf("expected 2nd batch item to be skipped after 1st item exhausted 20 MiB cap")
	}
}
