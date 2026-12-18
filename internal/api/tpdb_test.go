package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestTPDBAndCategoryPresetsEndpoints(t *testing.T) {
	env := setupTestEnv(t, "secret")

	// Unauthenticated requests must be rejected.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/test/tpdb"},
		{http.MethodGet, "/api/tpdb/image?url=https://cdn.theporndb.net/a.jpg"},
		{http.MethodGet, "/api/categories/presets"},
	} {
		resp, _ := env.doJSON(t, tc.method, tc.path, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s unauthenticated = %d, want 401", tc.method, tc.path, resp.StatusCode)
		}
	}

	env.login(t, "secret")

	// 1. GET /api/categories/presets
	resp, raw := env.doJSON(t, http.MethodGet, "/api/categories/presets", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/categories/presets status = %d, body=%s", resp.StatusCode, raw)
	}
	var presetsRes struct {
		Items []config.CategoryConfig `json:"items"`
	}
	if err := json.Unmarshal(raw, &presetsRes); err != nil {
		t.Fatalf("unmarshal presets: %v", err)
	}
	if len(presetsRes.Items) < 3 {
		t.Fatalf("expected >= 3 category presets, got %d", len(presetsRes.Items))
	}

	// 2. Mock TPDB server for /api/test/tpdb and /api/tpdb/image
	var tpdbSrv *httptest.Server
	tpdbSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/scenes":
			if r.Header.Get("Authorization") != "Bearer saved-tpdb-key" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"message":"Unauthenticated."}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"id": "s-1", "title": "Blacked Test Scene"},
				},
			})
		case "/poster.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xD9})
		case "/evil.svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
		case "/evil.html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><script>alert(1)</script></html>`))
		case "/redirect-ssrf":
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(tpdbSrv.Close)

	// Save TPDB config first.
	resp, raw = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"tpdb": map[string]any{
			"enabled":     true,
			"base_url":    tpdbSrv.URL,
			"api_key":     "saved-tpdb-key",
			"timeout_sec": 15,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config tpdb status = %d, body=%s", resp.StatusCode, raw)
	}

	// Empty api_key in body falls back to saved key and succeeds.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/test/tpdb", map[string]any{
		"base_url": tpdbSrv.URL,
		"api_key":  "",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/test/tpdb status = %d, body=%s", resp.StatusCode, raw)
	}
	testRes := decodeMap(t, raw)
	if testRes["ok"] != true || testRes["sample_title"] != "Blacked Test Scene" {
		t.Fatalf("unexpected test/tpdb response: %s", raw)
	}

	// Override with invalid key returns ok=false with Chinese hint.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/test/tpdb", map[string]any{
		"api_key": "wrong-key",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/test/tpdb invalid key status = %d, body=%s", resp.StatusCode, raw)
	}
	badTestRes := decodeMap(t, raw)
	if badTestRes["ok"] != false || !strings.Contains(badTestRes["message"].(string), "TPDB API Key 无效或已过期") {
		t.Fatalf("unexpected invalid key response: %s", raw)
	}

	// 3. /api/tpdb/image SSRF rejection vs whitelisted image proxy.
	for _, badURL := range []string{
		"",
		"http://127.0.0.1:9999/secret",
		"http://169.254.169.254/latest/meta-data/",
		"https://evil.com/poster.jpg",
		"http://cdn.theporndb.net/poster.jpg",
		"file:///etc/passwd",
	} {
		resp, _ = env.doJSON(t, http.MethodGet, "/api/tpdb/image?url="+badURL, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("GET /api/tpdb/image?url=%q status = %d, want 400", badURL, resp.StatusCode)
		}
	}

	resp, imgData := env.doJSON(t, http.MethodGet, "/api/tpdb/image?url="+tpdbSrv.URL+"/poster.jpg", nil)
	if resp.StatusCode != http.StatusOK || len(imgData) != 4 {
		t.Fatalf("whitelisted /api/tpdb/image status=%d len=%d", resp.StatusCode, len(imgData))
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("Content-Type = %q, want image/jpeg", ct)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); csp != "default-src 'none'; sandbox" {
		t.Fatalf("tpdb image CSP = %q, want default-src 'none'; sandbox", csp)
	}

	for _, badPath := range []string{"/evil.svg", "/evil.html"} {
		resp, _ = env.doJSON(t, http.MethodGet, "/api/tpdb/image?url="+tpdbSrv.URL+badPath, nil)
		if resp.StatusCode != http.StatusUnsupportedMediaType {
			t.Fatalf("non-raster %s status = %d, want 415", badPath, resp.StatusCode)
		}
	}

	resp, _ = env.doJSON(t, http.MethodGet, "/api/tpdb/image?url="+tpdbSrv.URL+"/redirect-ssrf", nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("redirect SSRF status = %d, want 502", resp.StatusCode)
	}
}

func TestDynamicCategoriesExplorerOfflineInboxAndConfigExportImport(t *testing.T) {
	mock := &apiMockOfflineStorage{
		apiMockStorage: newAPIMockStorage(),
		backendName:    config.BackendCD2,
		listResult: storage.OfflineListResult{
			Backend: config.BackendCD2,
			Tasks:   []storage.OfflineTask{},
		},
		addHashes: []string{"h1"},
	}
	env := setupOfflineTestEnv(t, mock)
	env.login(t, "secret")

	// Prepare dynamic categories including western (TPDB) and custom anime/kr.
	mock.ensurePath("/inbox/mixed")
	mock.ensurePath("/inbox/jav")
	mock.ensurePath("/inbox/western")
	mock.ensurePath("/library/jav")
	mock.ensurePath("/library/western")
	mock.ensurePath("/library/kr")

	cats := []config.CategoryConfig{
		{
			ID:         "jav",
			Name:       "日区",
			Enabled:    true,
			Pipeline:   config.PipelineScrape,
			Scraper:    config.ScraperBuiltin,
			InboxDir:   "/inbox/jav",
			LibraryDir: "/library/jav",
			Color:      "sky",
		},
		{
			ID:           "western",
			Name:         "欧美",
			Enabled:      true,
			Pipeline:     config.PipelineScrape,
			Scraper:      config.ScraperTPDB,
			InboxDir:     "/inbox/western",
			LibraryDir:   "/library/western",
			DirTemplate:  "{studio}/{date} {title}",
			FileTemplate: "{studio} - {date} - {title}",
			Color:        "amber",
		},
		{
			ID:         "kr",
			Name:       "韩国",
			Enabled:    true,
			Pipeline:   config.PipelineClean,
			LibraryDir: "/library/kr",
			Color:      "violet",
		},
	}

	// Prime offline cache before updating categories to verify PUT /api/config invalidates it.
	configureStorage(t, env.testEnv, map[string]any{
		"mixed_inbox": "/inbox/mixed",
		"jav_inbox":   "/inbox/jav",
	})
	resp, raw := env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initial GET /api/offline/tasks status = %d", resp.StatusCode)
	}
	if n := len(decodeMap(t, raw)["targets"].([]any)); n != 3 {
		t.Fatalf("expected 3 initial targets, got %d", n)
	}

	// Update config with dynamic categories + TPDB API key.
	resp, raw = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"mixed_inbox": "/inbox/mixed",
		"categories":  cats,
		"tpdb": map[string]any{
			"enabled":  true,
			"api_key":  "tpdb-secret-token",
			"base_url": "https://api.theporndb.net",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config categories status = %d, body=%s", resp.StatusCode, raw)
	}
	cfgResp := decodeMap(t, raw)
	if cfgResp["jav_inbox"] != "/inbox/jav" || cfgResp["cn_inbox"] != "" {
		t.Fatalf("expected bidirectional legacy sync (cn cleared), got jav_inbox=%v cn_inbox=%v", cfgResp["jav_inbox"], cfgResp["cn_inbox"])
	}

	// 1. Dynamic explorer roots & protected directory checks.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/explorer/roots", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/explorer/roots status = %d, body=%s", resp.StatusCode, raw)
	}
	var rootsRes struct {
		Items []explorerRoot `json:"items"`
	}
	if err := json.Unmarshal(raw, &rootsRes); err != nil {
		t.Fatalf("unmarshal explorer roots: %v", err)
	}
	rootMap := make(map[string]explorerRoot, len(rootsRes.Items))
	for _, it := range rootsRes.Items {
		rootMap[it.Key] = it
	}
	if wIn, ok := rootMap["western_inbox"]; !ok || !wIn.Configured || wIn.CategoryID != "western" || wIn.Ref != "/inbox/western" {
		t.Fatalf("missing or invalid western_inbox root: %+v", wIn)
	}
	if wLib, ok := rootMap["western_library"]; !ok || !wLib.Configured || wLib.CategoryID != "western" || wLib.Ref != "/library/western" {
		t.Fatalf("missing or invalid western_library root: %+v", wLib)
	}
	if krLib, ok := rootMap["kr_library"]; !ok || !krLib.Configured || krLib.CategoryID != "kr" {
		t.Fatalf("missing or invalid kr_library root: %+v", krLib)
	}

	// Protected ref must block deleting dynamic category library/inbox directories.
	for _, prot := range []string{"/inbox/western", "/library/western", "/library/kr"} {
		if resp, _ := env.doJSON(t, http.MethodPost, "/api/explorer/delete", map[string]any{"ids": []string{prot}}); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("delete protected dynamic ref %q status = %d, want 400", prot, resp.StatusCode)
		}
	}

	// 2. Dynamic offline targets (immediately refreshed after PUT /api/config) + key target resolution.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/offline/tasks after update status = %d", resp.StatusCode)
	}
	var offRes offlineListResponse
	if err := json.Unmarshal(raw, &offRes); err != nil {
		t.Fatalf("unmarshal offline response: %v", err)
	}
	if len(offRes.Targets) != 4 {
		t.Fatalf("expected 4 dynamic offline targets (mixed+jav+western+kr), got %+v", offRes.Targets)
	}
	targetByKey := make(map[string]offlineTargetOption, len(offRes.Targets))
	for _, tg := range offRes.Targets {
		targetByKey[tg.Key] = tg
	}
	if !targetByKey["western_inbox"].Configured || targetByKey["western_inbox"].Ref != "/inbox/western" {
		t.Fatalf("unexpected western_inbox target: %+v", targetByKey["western_inbox"])
	}
	if targetByKey["kr_inbox"].Configured {
		t.Fatalf("kr_inbox without inbox_dir should not be configured: %+v", targetByKey["kr_inbox"])
	}

	// Target resolution by key ("western_inbox" / "western").
	resp, raw = env.doJSON(t, http.MethodPost, "/api/offline/tasks", map[string]any{
		"urls":   []string{"https://example.com/western.mp4"},
		"target": "western_inbox",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["target_dir"] != "/inbox/western" {
		t.Fatalf("POST /api/offline/tasks target=western_inbox failed: status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/offline/tasks", map[string]any{
		"urls":       []string{"https://example.com/western2.mp4"},
		"target_dir": "western",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["target_dir"] != "/inbox/western" {
		t.Fatalf("POST /api/offline/tasks target_dir=western failed: status=%d body=%s", resp.StatusCode, raw)
	}
	// Unconfigured category inbox key returns 400 instead of passing literal key.
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/offline/tasks", map[string]any{
		"urls":   []string{"https://example.com/kr.mp4"},
		"target": "kr_inbox",
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unconfigured target kr_inbox status = %d, want 400", resp.StatusCode)
	}

	// 3. Dynamic inbox route filtering accepts configured category IDs and rejects unknown ones.
	if resp, raw := env.doJSON(t, http.MethodGet, "/api/inbox?route=western", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/inbox?route=western status = %d, body=%s", resp.StatusCode, raw)
	}
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/inbox?route=unknown_cat", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("GET /api/inbox?route=unknown_cat status = %d, want 400", resp.StatusCode)
	}

	// 4. Config export redacts TPDB.APIKey when include_secrets=false and preserves it on redacted full import.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/config/export?scope=all&include_secrets=false", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export redacted status = %d", resp.StatusCode)
	}
	if strings.Contains(string(raw), "tpdb-secret-token") {
		t.Fatalf("redacted export leaked TPDB API key: %s", raw)
	}
	var exported config.AppConfig
	if err := json.Unmarshal(raw, &exported); err != nil {
		t.Fatalf("unmarshal exported config: %v", err)
	}
	if len(exported.Categories) != 3 || exported.TPDB.APIKey != "" {
		t.Fatalf("unexpected exported categories/tpdb: cats=%d apiKey=%q", len(exported.Categories), exported.TPDB.APIKey)
	}

	// Import redacted config back -> must preserve existing TPDB.APIKey.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/config/import", map[string]any{
		"mode": "full",
		"data": exported,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("import redacted full config status = %d, body=%s", resp.StatusCode, raw)
	}
	loaded, err := env.db.LoadConfig(t.Context())
	if err != nil {
		t.Fatalf("LoadConfig after import: %v", err)
	}
	if loaded.TPDB.APIKey != "tpdb-secret-token" {
		t.Fatalf("expected preserved TPDB APIKey after redacted import, got %q", loaded.TPDB.APIKey)
	}
}
