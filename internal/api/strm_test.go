package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
)

type mockPlaybackClient struct {
	backend    string
	mu         sync.Mutex
	closed     atomic.Bool
	closeCount *atomic.Int32
	resolveFn  func(ctx context.Context, req storage.DirectURLRequest) (*storage.DirectURLResult, error)
	hits       int64
	misses     int64
}

func (c *mockPlaybackClient) BackendName() string                       { return c.backend }
func (c *mockPlaybackClient) TestConnection(context.Context) error      { return nil }
func (c *mockPlaybackClient) ResolveDir(context.Context, string) (string, error) {
	return "/", nil
}
func (c *mockPlaybackClient) ListDir(context.Context, string) ([]storage.Entry, error) {
	return nil, nil
}
func (c *mockPlaybackClient) Mkdir(context.Context, string, string, *storage.Pacer) (string, error) {
	return "", nil
}
func (c *mockPlaybackClient) Rename(context.Context, string, string, *storage.Pacer) error {
	return nil
}
func (c *mockPlaybackClient) Move(context.Context, string, string, *storage.Pacer) error {
	return nil
}
func (c *mockPlaybackClient) Delete(context.Context, []string, *storage.Pacer, string) error {
	return nil
}

func (c *mockPlaybackClient) Close() error {
	if c.closed.CompareAndSwap(false, true) && c.closeCount != nil {
		c.closeCount.Add(1)
	}
	return nil
}

func (c *mockPlaybackClient) CacheStats() (int64, int64, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits, c.misses, int(c.misses)
}

func (c *mockPlaybackClient) ResolveDirectURL(ctx context.Context, req storage.DirectURLRequest) (*storage.DirectURLResult, error) {
	c.mu.Lock()
	c.misses++
	c.mu.Unlock()
	if c.resolveFn != nil {
		return c.resolveFn(ctx, req)
	}
	return &storage.DirectURLResult{URL: "http://127.0.0.1:9999/video.mp4"}, nil
}

func buildSignedTestPlayURL(t *testing.T, baseURL, secret, backend, ref, fileName string, encodeASCII bool) string {
	t.Helper()
	uStr, err := strm.BuildStrmContent(config.AppConfig{
		Backend: backend,
		Strm: config.StrmConfig{
			Enabled:         true,
			ContentMode:     config.StrmContentKuraKeep302,
			PlaybackBaseURL: baseURL,
			SignSecret:      secret,
			URLEncode:       encodeASCII,
		},
	}, strm.ContentInput{
		Backend:       backend,
		CloudFilePath: "/library/cn/" + fileName,
		FileID:        "fid_1",
		PickCode:      "pc_default",
		FileName:      fileName,
	})
	if err != nil {
		t.Fatalf("BuildStrmContent: %v", err)
	}
	_ = uStr
	sig := strm.ComputeSignature(secret, backend, ref, fileName)
	return baseURL + "/strm/play/" + url.PathEscape(backend) + "/" + url.PathEscape(ref) + "/" + strm.EncodeURLSegment(fileName, encodeASCII) + "?sig=" + sig
}

func TestStrmPlayRedirectHeadProxyCachingAndRotation(t *testing.T) {
	const upstreamData = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	var (
		mu           sync.Mutex
		lastUpUA     string
		lastUpCookie string
		lastUpRange  string
		lastUpMethod string
	)
	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		lastUpUA = r.Header.Get("User-Agent")
		lastUpCookie = r.Header.Get("Cookie")
		lastUpRange = r.Header.Get("Range")
		lastUpMethod = r.Method
		mu.Unlock()
		w.Header().Set("Set-Cookie", "secret_leak=must_not_forward")
		w.Header().Set("Authorization", "Bearer must_not_forward")
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, r, "movie.mp4", time.Unix(1700000000, 0), strings.NewReader(upstreamData))
	}))
	t.Cleanup(upstreamSrv.Close)

	var (
		factoryCalls atomic.Int32
		closeCalls   atomic.Int32
		lastReq      storage.DirectURLRequest
	)
	env := setupTestEnvWithOptions(t,
		WithInitialPassword("secret"),
		WithPlaybackClientFactory(func(c config.AppConfig) (storage.Client, error) {
			factoryCalls.Add(1)
			return &mockPlaybackClient{
				backend:    c.Backend,
				closeCount: &closeCalls,
				resolveFn: func(_ context.Context, req storage.DirectURLRequest) (*storage.DirectURLResult, error) {
					mu.Lock()
					lastReq = req
					mu.Unlock()
					if req.PickCode == "missing" {
						return nil, os.ErrNotExist
					}
					return &storage.DirectURLResult{
						URL: upstreamSrv.URL + "/stream/video.mp4?t=direct_secret_token",
						Headers: map[string]string{
							"Cookie":     "uid=123; seid=super_secret_cookie",
							"User-Agent": "UpstreamUA/1.0",
						},
						ExpiresAt: 1800000000,
					}, nil
				},
			}, nil
		}),
	)
	env.login(t, "secret")

	strmRoot := t.TempDir()
	noRedirectClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// 1. Disabled STRM rejects /strm/play with 404.
	resp, _ := noRedirectClient.Get(env.httpTS.URL + "/strm/play/115/pc1/test.mp4?sig=deadbeef")
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("disabled /strm/play status = %d, want 404", resp.StatusCode)
	}

	// 2. PUT /api/config enabling STRM with empty SignSecret auto-generates and persists SignSecret.
	putResp, rawPut := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"backend":     "115",
		"cookies_115": "UID=1_A1_1; CID=2; SEID=secret_115",
		"strm": map[string]any{
			"enabled":           true,
			"output_root":       strmRoot,
			"playback_base_url": env.httpTS.URL,
			"playback_mode":     "redirect",
		},
	})
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config = %d body=%s", putResp.StatusCode, rawPut)
	}
	var putBody map[string]any
	_ = json.Unmarshal(rawPut, &putBody)
	if strmMap, ok := putBody["strm"].(map[string]any); !ok || strmMap["sign_secret_set"] != true {
		t.Fatalf("expected auto-generated sign_secret_set=true, got %s", rawPut)
	}
	cfg, err := env.db.LoadConfig(t.Context())
	if err != nil || strings.TrimSpace(cfg.Strm.SignSecret) == "" {
		t.Fatalf("expected persisted SignSecret, got %q err=%v", cfg.Strm.SignSecret, err)
	}
	oldSecret := cfg.Strm.SignSecret

	// 3. Invalid signature -> 403; unsupported backend -> 400.
	resp, raw := env.doJSON(t, http.MethodGet, "/strm/play/115/pc1/test.mp4?sig=00000000000000000000000000000000", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("invalid sig status = %d, body=%s", resp.StatusCode, raw)
	}
	badRef := strm.EncodePlaybackRefCD2("/a.mp4")
	badSig := strm.ComputeSignature(oldSecret, "s3", badRef, "a.mp4")
	badBackendURL := env.httpTS.URL + "/strm/play/s3/" + url.PathEscape(badRef) + "/a.mp4?sig=" + badSig
	resp, _ = noRedirectClient.Get(badBackendURL)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unsupported backend status = %d, want 400", resp.StatusCode)
	}

	// 4. Valid 115 GET redirect (no auth cookie required!), including '+' / '%' / CJK in filename & "fid:999" ref.
	specialName := "影片 [4K]+100%.mp4"
	play115URL := buildSignedTestPlayURL(t, env.httpTS.URL, oldSecret, "115", "fid:999", specialName, true)
	req115, _ := http.NewRequest(http.MethodGet, play115URL, nil)
	req115.Header.Set("User-Agent", "Infuse/8.0")
	resp, err = noRedirectClient.Do(req115)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("115 redirect status = %d, want 302", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != upstreamSrv.URL+"/stream/video.mp4?t=direct_secret_token" {
		t.Fatalf("unexpected Location %q", loc)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", cc)
	}
	mu.Lock()
	if lastReq.FileID != "999" || lastReq.PickCode != "" || lastReq.UserAgent != "Infuse/8.0" {
		t.Fatalf("unexpected DirectURLRequest: %+v", lastReq)
	}
	mu.Unlock()

	// 5. CD2 HEAD request with matching UA returns 302 + Location with empty body & reuses cached client.
	cd2Ref := strm.EncodePlaybackRefCD2("/电影库/Movie 1080p.mp4")
	playCD2URL := buildSignedTestPlayURL(t, env.httpTS.URL, oldSecret, "cd2", cd2Ref, "Movie 1080p.mp4", false)
	headReq, _ := http.NewRequest(http.MethodHead, playCD2URL, nil)
	headReq.Header.Set("User-Agent", "UpstreamUA/1.0")
	resp, err = noRedirectClient.Do(headReq)
	if err != nil {
		t.Fatal(err)
	}
	headBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") == "" || len(headBody) != 0 {
		t.Fatalf("CD2 HEAD redirect failed: status=%d loc=%q body=%d", resp.StatusCode, resp.Header.Get("Location"), len(headBody))
	}
	if factoryCalls.Load() != 2 {
		// Note: first call built "115" client; second call switched backend fingerprint to "cd2" and closed "115".
		t.Fatalf("expected 2 factory calls across 115->cd2 switch, got %d", factoryCalls.Load())
	}
	// Another CD2 call MUST reuse cached client (factoryCalls remains 2).
	getCD2Req, _ := http.NewRequest(http.MethodGet, playCD2URL, nil)
	getCD2Req.Header.Set("User-Agent", "UpstreamUA/1.0")
	resp2, err := noRedirectClient.Do(getCD2Req)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusFound {
		t.Fatalf("expected CD2 matching-UA GET to redirect 302, got %d", resp2.StatusCode)
	}
	if factoryCalls.Load() != 2 {
		t.Fatalf("expected CD2 client reused (factoryCalls=2), got %d", factoryCalls.Load())
	}

	// 6. Unauthenticated ?mode=proxy MUST NOT bypass global redirect policy.
	proxyBypassURL := play115URL + "&mode=proxy"
	bypassReq, _ := http.NewRequest(http.MethodGet, proxyBypassURL, nil)
	bypassReq.Header.Set("User-Agent", "Infuse/8.0")
	resp, err = noRedirectClient.Do(bypassReq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("?mode=proxy under global redirect mode status = %d, want 302", resp.StatusCode)
	}

	// Enable global proxy mode -> streams Range bytes without leaking Set-Cookie / Authorization,
	// while ?mode=redirect is allowed to downgrade back to 302.
	putProxyResp, rawPutProxy := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"strm": map[string]any{
			"playback_mode": "proxy",
		},
	})
	if putProxyResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT playback_mode=proxy = %d body=%s", putProxyResp.StatusCode, rawPutProxy)
	}
	rangeReq, _ := http.NewRequest(http.MethodGet, play115URL, nil)
	rangeReq.Header.Set("User-Agent", "Infuse/8.0")
	rangeReq.Header.Set("Range", "bytes=2-9")
	resp, err = noRedirectClient.Do(rangeReq)
	if err != nil {
		t.Fatal(err)
	}
	proxyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("proxy Range status = %d, want 206, body=%s", resp.StatusCode, proxyBytes)
	}
	if string(proxyBytes) != upstreamData[2:10] {
		t.Fatalf("proxy Range body = %q, want %q", proxyBytes, upstreamData[2:10])
	}
	if resp.Header.Get("Set-Cookie") != "" || resp.Header.Get("Authorization") != "" {
		t.Fatalf("proxy mode must strip Set-Cookie and Authorization headers")
	}
	mu.Lock()
	if lastUpCookie != "uid=123; seid=super_secret_cookie" || lastUpRange != "bytes=2-9" || lastUpUA != "UpstreamUA/1.0" {
		t.Fatalf("upstream headers mismatch: cookie=%q range=%q ua=%q", lastUpCookie, lastUpRange, lastUpUA)
	}
	mu.Unlock()

	// Proxy HEAD request forwards status and headers without body.
	proxyHeadReq, _ := http.NewRequest(http.MethodHead, play115URL, nil)
	proxyHeadReq.Header.Set("User-Agent", "Infuse/8.0")
	resp, err = noRedirectClient.Do(proxyHeadReq)
	if err != nil {
		t.Fatal(err)
	}
	proxyHeadBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(proxyHeadBody) != 0 {
		t.Fatalf("proxy HEAD status=%d bodyLen=%d", resp.StatusCode, len(proxyHeadBody))
	}
	mu.Lock()
	if lastUpMethod != http.MethodHead {
		t.Fatalf("expected upstream HEAD, got %s", lastUpMethod)
	}
	mu.Unlock()

	// ?mode=redirect downgrades global proxy mode to 302.
	downgradeReq, _ := http.NewRequest(http.MethodGet, play115URL+"&mode=redirect", nil)
	downgradeReq.Header.Set("User-Agent", "Infuse/8.0")
	resp, err = noRedirectClient.Do(downgradeReq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("?mode=redirect downgrade status = %d, want 302", resp.StatusCode)
	}

	// Restore redirect mode and warm playback client cache before secret rotation assertion below.
	if r2, b2 := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"strm": map[string]any{"playback_mode": "redirect"},
	}); r2.StatusCode != http.StatusOK {
		t.Fatalf("restore redirect mode = %d body=%s", r2.StatusCode, b2)
	}
	warmReq, _ := http.NewRequest(http.MethodGet, play115URL, nil)
	warmReq.Header.Set("User-Agent", "Infuse/8.0")
	warmResp, err := noRedirectClient.Do(warmReq)
	if err != nil {
		t.Fatal(err)
	}
	warmResp.Body.Close()
	if warmResp.StatusCode != http.StatusFound {
		t.Fatalf("warm playback cache before rotate-secret status = %d, want 302", warmResp.StatusCode)
	}

	// 7. POST /api/strm/rotate-secret invalidates old signatures and playback client cache immediately.
	prevCloseCalls := closeCalls.Load()
	rotResp, rotRaw := env.doJSON(t, http.MethodPost, "/api/strm/rotate-secret", map[string]any{})
	if rotResp.StatusCode != http.StatusOK {
		t.Fatalf("rotate-secret = %d body=%s", rotResp.StatusCode, rotRaw)
	}
	if closeCalls.Load() <= prevCloseCalls {
		t.Fatalf("expected rotate-secret to close cached playback client")
	}
	resp, _ = noRedirectClient.Get(play115URL)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("old signed URL after rotate-secret = %d, want 403", resp.StatusCode)
	}
	newCfg, _ := env.db.LoadConfig(t.Context())
	if newCfg.Strm.SignSecret == "" || newCfg.Strm.SignSecret == oldSecret {
		t.Fatalf("expected rotated SignSecret")
	}
	newPlayURL := buildSignedTestPlayURL(t, env.httpTS.URL, newCfg.Strm.SignSecret, "115", "fid:999", specialName, true)
	resp, _ = noRedirectClient.Get(newPlayURL)
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("new signed URL after rotate-secret = %d, want 302", resp.StatusCode)
	}

	// Verify Server.Close() cleans up the remaining cached playback client.
	beforeClose := closeCalls.Load()
	env.srv.Close()
	if closeCalls.Load() <= beforeClose {
		t.Fatalf("expected Server.Close() to close cached playback client")
	}
}

func TestStrmManagementEndpointsSyncWebhookDiagnosticsAndConfigImport(t *testing.T) {
	upstreamHostSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstreamHostSrv.Close)

	env := setupTestEnvWithOptions(t,
		WithInitialPassword("secret"),
		WithPlaybackClientFactory(func(c config.AppConfig) (storage.Client, error) {
			return &mockPlaybackClient{
				backend: c.Backend,
				resolveFn: func(_ context.Context, req storage.DirectURLRequest) (*storage.DirectURLResult, error) {
					return &storage.DirectURLResult{
						URL:       upstreamHostSrv.URL + "/download?token=very_sensitive_token",
						Headers:   map[string]string{"Cookie": "seid=secret_cookie_val"},
						ExpiresAt: 1800000100,
					}, nil
				},
			}, nil
		}),
	)
	env.login(t, "secret")

	strmRoot := t.TempDir()

	// 1. POST /api/config/import enabling STRM with empty SignSecret auto-generates SignSecret.
	imported := config.DefaultConfig()
	imported.Backend = config.BackendCD2
	imported.Cd2Address = "http://127.0.0.1:19798"
	imported.Cd2Token = "tok"
	imported.CnLibrary = "/library/cn"
	imported.JavLibrary = "/library/jav"
	imported.OpenAPI.Enabled = true
	imported.Strm = config.DefaultStrmConfig()
	imported.Strm.Enabled = true
	imported.Strm.OutputRoot = strmRoot
	imported.Strm.PlaybackBaseURL = env.httpTS.URL
	imported.Strm.SignSecret = ""
	rawImported, _ := json.Marshal(imported)
	impResp, impBody := env.doJSON(t, http.MethodPost, "/api/config/import", map[string]any{
		"mode": "full",
		"data": json.RawMessage(rawImported),
	})
	if impResp.StatusCode != http.StatusOK {
		t.Fatalf("config/import = %d body=%s", impResp.StatusCode, impBody)
	}
	cfg, _ := env.db.LoadConfig(t.Context())
	if cfg.Strm.SignSecret == "" {
		t.Fatalf("expected config import to auto-generate SignSecret")
	}

	// 2. GET /api/diagnostics includes strm section when STRM is enabled.
	diagResp, diagRaw := env.doJSON(t, http.MethodGet, "/api/diagnostics", nil)
	if diagResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/diagnostics = %d body=%s", diagResp.StatusCode, diagRaw)
	}
	var diagPayload map[string]any
	_ = json.Unmarshal(diagRaw, &diagPayload)
	strmDiag, ok := diagPayload["strm"].(map[string]any)
	if !ok || strmDiag["enabled"] != true || strmDiag["ok"] != true || strmDiag["writable"] != true {
		t.Fatalf("unexpected diagnostics.strm payload: %s", diagRaw)
	}

	// 3. POST /api/strm/preview supports draft strm_override without persisting to DB.
	prevResp, prevRaw := env.doJSON(t, http.MethodPost, "/api/strm/preview", map[string]any{
		"cloud_path":  "/library/cn/ActorA/Movie.mp4",
		"file_name":   "Movie.mp4",
		"category_id": "cn",
		"strm_override": map[string]any{
			"layout_mode":  "flat_legacy",
			"content_mode": "url_prefix",
			"url_prefix":   "https://cdn.example.com",
		},
	})
	if prevResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/strm/preview = %d body=%s", prevResp.StatusCode, prevRaw)
	}
	var prevBody map[string]any
	_ = json.Unmarshal(prevRaw, &prevBody)
	if prevBody["strm_content"] != "https://cdn.example.com/library/cn/ActorA/Movie.mp4" {
		t.Fatalf("unexpected strm_override preview content: %s", prevRaw)
	}
	if !strings.HasSuffix(filepath.ToSlash(prevBody["local_strm_path"].(string)), "/ActorA/Movie.strm") {
		t.Fatalf("unexpected flat_legacy preview local_strm_path: %s", prevRaw)
	}
	afterPrevCfg, _ := env.db.LoadConfig(t.Context())
	if afterPrevCfg.Strm.ContentMode != config.StrmContentKuraKeep302 {
		t.Fatalf("preview strm_override must not persist to DB")
	}

	// 4. POST /api/strm/test-play returns host only and NEVER leaks full token URL or Cookie.
	tpResp, tpRaw := env.doJSON(t, http.MethodPost, "/api/strm/test-play", map[string]any{
		"backend":    "115",
		"pick_code":  "pc_test",
		"user_agent": "Emby/4.8",
	})
	if tpResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/strm/test-play = %d body=%s", tpResp.StatusCode, tpRaw)
	}
	tpStr := string(tpRaw)
	if strings.Contains(tpStr, "very_sensitive_token") || strings.Contains(tpStr, "secret_cookie_val") || strings.Contains(tpStr, cfg.Strm.SignSecret) {
		t.Fatalf("test-play leaked sensitive token/cookie/secret: %s", tpStr)
	}
	var tpBody map[string]any
	_ = json.Unmarshal(tpRaw, &tpBody)
	wantHost, _ := url.Parse(upstreamHostSrv.URL)
	if tpBody["ok"] != true || tpBody["target_host"] != wantHost.Host {
		t.Fatalf("unexpected test-play response: %s", tpStr)
	}

	// 5. POST /api/strm/sync (source="index") generates .strm with zero cloud requests, updates last_sync & status.
	scope := storage.InstanceID(cfg, nil)
	root := &db.LibraryRoot{Name: "CN", CategoryID: "cn", Backend: config.BackendCD2, RootKind: "library", RootPath: "/library/cn", StorageScope: scope}
	if err := env.db.UpsertLibraryRoot(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	mi := &db.MediaItem{
		RootID: root.ID, CategoryID: "cn", StorageScope: root.StorageScope,
		ItemKey: "k1", Number: "IDX-01", Title: "IndexedWork", TargetDir: "/library/cn/IndexedWork", TargetDirID: "/library/cn/IndexedWork",
	}
	if err := env.db.SaveLibraryIndex(t.Context(), root, mi, []db.MediaFile{{
		Kind: "video", FileName: "IndexedWork.mp4", FilePath: "/library/cn/IndexedWork/IndexedWork.mp4", StorageFileID: "/library/cn/IndexedWork/IndexedWork.mp4", Size: 1000, Mtime: 50,
	}}, nil); err != nil {
		t.Fatal(err)
	}
	syncIdxResp, syncIdxRaw := env.doJSON(t, http.MethodPost, "/api/strm/sync", map[string]any{
		"source":  "index",
		"dry_run": false,
	})
	if syncIdxResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/strm/sync(index) = %d body=%s", syncIdxResp.StatusCode, syncIdxRaw)
	}
	idxStrm := filepath.Join(strmRoot, "cn", "IndexedWork", "IndexedWork.strm")
	if _, err := os.Stat(idxStrm); err != nil {
		t.Fatalf("expected index sync .strm %s: %v", idxStrm, err)
	}

	// Create an orphan .strm plus a user file, then run storage sync with clean_orphans=true.
	orphanDir := filepath.Join(strmRoot, "cn", "OrphanDir")
	_ = os.MkdirAll(orphanDir, 0o755)
	orphanStrm := filepath.Join(orphanDir, "Orphan.strm")
	keepNote := filepath.Join(orphanDir, "keep.txt")
	_ = os.WriteFile(orphanStrm, []byte("old"), 0o644)
	_ = os.WriteFile(keepNote, []byte("keep"), 0o644)

	cloudWorkDir := env.ms.ensurePath("/library/cn/CloudWork")
	env.ms.addFile(cloudWorkDir, "CloudWork.mp4", 60*1024*1024, 123)
	syncStorResp, syncStorRaw := env.doJSON(t, http.MethodPost, "/api/strm/sync", map[string]any{
		"source":        "storage",
		"dry_run":       false,
		"clean_orphans": true,
	})
	if syncStorResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/strm/sync(storage) = %d body=%s", syncStorResp.StatusCode, syncStorRaw)
	}
	if _, err := os.Stat(filepath.Join(strmRoot, "cn", "CloudWork", "CloudWork.strm")); err != nil {
		t.Fatalf("expected storage sync .strm: %v", err)
	}
	if _, err := os.Stat(orphanStrm); !os.IsNotExist(err) {
		t.Fatalf("expected orphan strm removed by clean_orphans=true")
	}
	if _, err := os.Stat(keepNote); err != nil {
		t.Fatalf("non-strm user file %s must NOT be removed: %v", keepNote, err)
	}

	// 6. GET /api/strm/status reflects file count and last_sync.
	stResp, stRaw := env.doJSON(t, http.MethodGet, "/api/strm/status", nil)
	if stResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/strm/status = %d body=%s", stResp.StatusCode, stRaw)
	}
	var stBody map[string]any
	_ = json.Unmarshal(stRaw, &stBody)
	if stBody["enabled"] != true || stBody["output_root_writable"] != true || int(stBody["strm_file_count"].(float64)) < 1 || stBody["last_sync"] == nil {
		t.Fatalf("unexpected strm status: %s", stRaw)
	}

	// 7. OpenAPI POST /api/integrations/strm/webhook permissions & actions (file, batch_files, directory_scan).
	keyMeta, _ := env.db.CreateAPIKey(t.Context(), "meta-only", []string{"metadata"}, nil, 60, 0)
	keyStrm, _ := env.db.CreateAPIKey(t.Context(), "strm-only", []string{"strm"}, nil, 60, 0)
	keyOrgScoped, _ := env.db.CreateAPIKey(t.Context(), "org-cn", []string{"organize"}, []string{"/library/cn"}, 60, 0)

	callWebhook := func(token string, payload map[string]any) (*http.Response, []byte) {
		b, _ := json.Marshal(payload)
		req, _ := http.NewRequest(http.MethodPost, env.httpTS.URL+"/api/integrations/strm/webhook", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-API-Key", token)
		cli := &http.Client{}
		resp, err := cli.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp, raw
	}

	// metadata-only key rejected with 403
	whResp, _ := callWebhook(keyMeta.PlaintextToken, map[string]any{"action": "file", "path": "/library/cn/Hook/Hook.mp4"})
	if whResp.StatusCode != http.StatusForbidden {
		t.Fatalf("metadata-only webhook status = %d, want 403", whResp.StatusCode)
	}

	// organize key rejected outside AllowedDirs
	whResp, _ = callWebhook(keyOrgScoped.PlaintextToken, map[string]any{"action": "file", "path": "/library/jav/SSIS-001/SSIS-001.mp4"})
	if whResp.StatusCode != http.StatusForbidden {
		t.Fatalf("out-of-scope AllowedDirs webhook status = %d, want 403", whResp.StatusCode)
	}

	// action: "file" via strm key
	whResp, whRaw := callWebhook(keyStrm.PlaintextToken, map[string]any{
		"action":    "file",
		"path":      "/library/cn/HookWork/HookWork.mp4",
		"file_id":   "/library/cn/HookWork/HookWork.mp4",
		"pick_code": "pc_hook",
		"size":      100,
	})
	if whResp.StatusCode != http.StatusOK {
		t.Fatalf("webhook(file) = %d body=%s", whResp.StatusCode, whRaw)
	}
	if _, err := os.Stat(filepath.Join(strmRoot, "cn", "HookWork", "HookWork.strm")); err != nil {
		t.Fatalf("expected webhook(file) strm: %v", err)
	}

	// action: "batch_files" via organize key (inside /library/cn)
	whResp, whRaw = callWebhook(keyOrgScoped.PlaintextToken, map[string]any{
		"action": "batch_files",
		"items": []map[string]any{
			{"path": "/library/cn/BatchWork/Part1.mp4", "size": 100},
			{"path": "/library/cn/BatchWork/Part2.mp4", "size": 100},
		},
	})
	if whResp.StatusCode != http.StatusOK {
		t.Fatalf("webhook(batch_files) = %d body=%s", whResp.StatusCode, whRaw)
	}
	if _, err := os.Stat(filepath.Join(strmRoot, "cn", "BatchWork", "Part2.strm")); err != nil {
		t.Fatalf("expected webhook(batch_files) Part2.strm: %v", err)
	}

	// action: "directory_scan"
	scanDir := env.ms.ensurePath("/library/cn/WebhookDir")
	env.ms.addFile(scanDir, "Scanned.mp4", 60*1024*1024, 555)
	whResp, whRaw = callWebhook(keyStrm.PlaintextToken, map[string]any{
		"action":         "directory_scan",
		"directory_path": "/library/cn/WebhookDir",
	})
	if whResp.StatusCode != http.StatusOK {
		t.Fatalf("webhook(directory_scan) = %d body=%s", whResp.StatusCode, whRaw)
	}
	if _, err := os.Stat(filepath.Join(strmRoot, "cn", "WebhookDir", "Scanned.strm")); err != nil {
		t.Fatalf("expected webhook(directory_scan) Scanned.strm: %v", err)
	}
}
