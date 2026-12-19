package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"unicode/utf8"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
)

type retryableMockPlaybackClient struct {
	mockPlaybackClient
	invalidateCalls atomic.Int32
}

func (c *retryableMockPlaybackClient) InvalidateDirectURL(storage.DirectURLRequest) {
	c.invalidateCalls.Add(1)
}

type nonResolverMockClient struct {
	backend string
}

func (c *nonResolverMockClient) BackendName() string                       { return c.backend }
func (c *nonResolverMockClient) TestConnection(context.Context) error      { return nil }
func (c *nonResolverMockClient) ResolveDir(context.Context, string) (string, error) {
	return "/", nil
}
func (c *nonResolverMockClient) ListDir(context.Context, string) ([]storage.Entry, error) {
	return nil, nil
}
func (c *nonResolverMockClient) Mkdir(context.Context, string, string, *storage.Pacer) (string, error) {
	return "", nil
}
func (c *nonResolverMockClient) Rename(context.Context, string, string, *storage.Pacer) error {
	return nil
}
func (c *nonResolverMockClient) Move(context.Context, string, string, *storage.Pacer) error {
	return nil
}
func (c *nonResolverMockClient) Delete(context.Context, []string, *storage.Pacer, string) error {
	return nil
}

type localPathMockClient struct {
	nonResolverMockClient
	root string
}

func (c *localPathMockClient) ResolveOSPath(rel string) (string, bool) {
	if strings.Contains(rel, "..") || strings.Contains(rel, "escape") {
		return "", false
	}
	return filepath.Join(c.root, filepath.FromSlash(strings.TrimLeft(rel, "/"))), true
}

func TestStrmPlayLoggingAllPathsAndNoSecretLeak(t *testing.T) {
	const (
		directTokenSecret = "DIRECT_URL_SUPER_SECRET_TOKEN_999"
		cookieSecret      = "SEID_SUPER_SECRET_COOKIE_888"
		cd2AuthSecret     = "CD2_BEARER_SUPER_SECRET_777"
		errURLTokenSecret = "ERR_QUERY_TOKEN_SECRET_666"
		errUserPassSecret = "erruser:errpass_secret_555"
		badProvidedSig    = "bad_sig_provided_value_444"
	)

	var upstreamStatus atomic.Int32
	upstreamStatus.Store(http.StatusOK)
	var proxyHits atomic.Int32
	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit := proxyHits.Add(1)
		st := int(upstreamStatus.Load())
		if r.URL.Path == "/retry403" {
			if hit == 1 {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("retry-ok"))
			return
		}
		w.WriteHeader(st)
		_, _ = w.Write([]byte("stream-body"))
	}))
	t.Cleanup(upstreamSrv.Close)

	localRoot := t.TempDir()
	localVideo := filepath.Join(localRoot, "ok.mp4")
	if err := os.WriteFile(localVideo, []byte("fake-mp4-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	localSubDir := filepath.Join(localRoot, "adir")
	if err := os.MkdirAll(localSubDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu             sync.Mutex
		factoryErr     error
		useNonResolver bool
		resolveMode    string
		retryAttempt   atomic.Int32
	)
	retryClient := &retryableMockPlaybackClient{
		mockPlaybackClient: mockPlaybackClient{
			backend: "115",
		},
	}

	env := setupTestEnvWithOptions(t,
		WithInitialPassword("secret"),
		WithPlaybackClientFactory(func(c config.AppConfig) (storage.Client, error) {
			mu.Lock()
			fErr := factoryErr
			nonRes := useNonResolver
			mu.Unlock()
			if fErr != nil {
				return nil, fErr
			}
			if c.Backend == config.BackendLocal {
				return &localPathMockClient{
					nonResolverMockClient: nonResolverMockClient{backend: config.BackendLocal},
					root:                  localRoot,
				}, nil
			}
			if nonRes {
				return &nonResolverMockClient{backend: c.Backend}, nil
			}
			retryClient.backend = c.Backend
			retryClient.resolveFn = func(_ context.Context, req storage.DirectURLRequest) (*storage.DirectURLResult, error) {
				mu.Lock()
				mode := resolveMode
				mu.Unlock()
				switch mode {
				case "error_with_secrets":
					return nil, fmt.Errorf(`Get "https://%s@cdn.115.com/d/secretpath/video.mp4?token=%s&sig=SIGLEAK": status 503 upstream overloaded; Cookie: UID=1; SEID=%s`, errUserPassSecret, errURLTokenSecret, cookieSecret)
				case "empty_url":
					return &storage.DirectURLResult{URL: ""}, nil
				case "cd2_auto_proxy":
					return &storage.DirectURLResult{
						URL: upstreamSrv.URL + "/cd2/movie.mp4?t=" + directTokenSecret,
						Headers: map[string]string{
							"Authorization": "Bearer " + cd2AuthSecret,
							"User-Agent":    "BoundCD2UA/1.0",
						},
						Cached: false,
					}, nil
				case "proxy_403_retry":
					n := retryAttempt.Add(1)
					if n == 1 {
						return &storage.DirectURLResult{
							URL:    upstreamSrv.URL + "/retry403?t=" + directTokenSecret,
							Cached: true,
						}, nil
					}
					return &storage.DirectURLResult{
						URL:    upstreamSrv.URL + "/retry403?fresh=1&t=" + directTokenSecret,
						Cached: false,
					}, nil
				case "proxy_network_error":
					return &storage.DirectURLResult{
						URL:    "http://127.0.0.1:1/dead?token=" + directTokenSecret,
						Cached: false,
					}, nil
				default:
					return &storage.DirectURLResult{
						URL: upstreamSrv.URL + "/stream/video.mp4?t=" + directTokenSecret,
						Headers: map[string]string{
							"Cookie": "UID=1; SEID=" + cookieSecret,
						},
						Cached: true,
					}, nil
				}
			}
			return retryClient, nil
		}),
	)
	env.login(t, "secret")

	// Capture sink entries and SSE log events simultaneously.
	var (
		sinkMu   sync.Mutex
		sinkLogs []db.LogEntry
	)
	env.db.AddLogSink(func(e db.LogEntry) {
		sinkMu.Lock()
		sinkLogs = append(sinkLogs, e)
		sinkMu.Unlock()
	})
	sseCh, unsub := env.srv.engine.Hub().Subscribe()
	defer unsub()
	var (
		sseMu   sync.Mutex
		sseLogs []db.LogEntry
		sseDone = make(chan struct{})
	)
	go func() {
		defer close(sseDone)
		for ev := range sseCh {
			if ev.Type != "log" {
				continue
			}
			var le db.LogEntry
			if json.Unmarshal(ev.Data, &le) == nil {
				sseMu.Lock()
				sseLogs = append(sseLogs, le)
				sseMu.Unlock()
			}
		}
	}()

	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	latestStrmLog := func(t *testing.T) db.LogEntry {
		t.Helper()
		rows, err := env.db.QueryLogsByFilter(context.Background(), db.LogFilter{Module: "strm", Limit: 1})
		if err != nil || len(rows) == 0 {
			t.Fatalf("expected at least 1 strm log, got rows=%d err=%v", len(rows), err)
		}
		return rows[0]
	}

	// 1. Disabled STRM -> WARN.
	resp, err := noRedirect.Get(env.httpTS.URL + "/strm/play/115/pc1/movie.mp4?sig=" + badProvidedSig)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("disabled status = %d, want 404", resp.StatusCode)
	}
	l := latestStrmLog(t)
	if l.Level != "WARN" || !strings.Contains(l.Message, "reason=strm_disabled") || !strings.Contains(l.Message, "elapsed_ms=") {
		t.Fatalf("unexpected disabled log: %+v", l)
	}

	// Enable STRM.
	strmRoot := t.TempDir()
	putResp, putRaw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"backend":     "115",
		"cookies_115": "UID=1; CID=2; SEID=" + cookieSecret,
		"cd2_token":   cd2AuthSecret,
		"strm": map[string]any{
			"enabled":           true,
			"output_root":       strmRoot,
			"playback_base_url": env.httpTS.URL,
			"playback_mode":     "redirect",
		},
	})
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config = %d body=%s", putResp.StatusCode, putRaw)
	}
	cfg, err := env.db.LoadConfig(context.Background())
	if err != nil || cfg.Strm.SignSecret == "" {
		t.Fatalf("LoadConfig sign secret missing: err=%v", err)
	}
	signSecret := cfg.Strm.SignSecret

	// 2. Invalid signature + >80 char UA -> WARN, UA truncated <=80, NO secret/sig leak.
	longUA := strings.Repeat("PlayerAgentX", 10) // 120 chars
	reqBadSig, _ := http.NewRequest(http.MethodGet, env.httpTS.URL+"/strm/play/115/pc1/movie.mp4?sig="+badProvidedSig, nil)
	reqBadSig.Header.Set("User-Agent", longUA)
	resp, err = noRedirect.Do(reqBadSig)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad sig status = %d, want 403", resp.StatusCode)
	}
	l = latestStrmLog(t)
	if l.Level != "WARN" || !strings.Contains(l.Message, "reason=invalid_signature") {
		t.Fatalf("unexpected invalid sig log: %+v", l)
	}
	if strings.Contains(l.Message, longUA) {
		t.Fatalf("expected long UA to be truncated in log: %s", l.Message)
	}
	if got := truncateStrmUA(longUA); utf8.RuneCountInString(got) > 80 {
		t.Fatalf("truncateStrmUA length = %d, want <= 80", utf8.RuneCountInString(got))
	}

	// 3. Invalid 115 ref -> WARN.
	invalidRefSig := strm.ComputeSignature(signSecret, "115", "fid:", "movie.mp4")
	resp, _ = noRedirect.Get(env.httpTS.URL + "/strm/play/115/fid:/movie.mp4?sig=" + invalidRefSig)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid ref status = %d, want 400", resp.StatusCode)
	}
	if l := latestStrmLog(t); l.Level != "WARN" || !strings.Contains(l.Message, "reason=invalid_ref") {
		t.Fatalf("unexpected invalid_ref log: %+v", l)
	}

	// 4. Local backend: out-of-bounds (WARN), missing (WARN), isDir (WARN), served (INFO).
	callLocal := func(relPath, fname string) *http.Response {
		ref := strm.EncodePlaybackRefCD2(relPath)
		sig := strm.ComputeSignature(signSecret, "local", ref, fname)
		u := env.httpTS.URL + "/strm/play/local/" + url.PathEscape(ref) + "/" + url.PathEscape(fname) + "?sig=" + sig
		r, err := noRedirect.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		r.Body.Close()
		return r
	}
	if r := callLocal("/escape/secret.mp4", "secret.mp4"); r.StatusCode != http.StatusForbidden {
		t.Fatalf("local out-of-bounds status = %d, want 403", r.StatusCode)
	}
	if l := latestStrmLog(t); l.Level != "WARN" || !strings.Contains(l.Message, "local_path_out_of_bounds") {
		t.Fatalf("unexpected local out-of-bounds log: %+v", l)
	}
	if r := callLocal("/missing.mp4", "missing.mp4"); r.StatusCode != http.StatusNotFound {
		t.Fatalf("local missing status = %d, want 404", r.StatusCode)
	}
	if l := latestStrmLog(t); l.Level != "WARN" || !strings.Contains(l.Message, "local_file_missing") {
		t.Fatalf("unexpected local missing log: %+v", l)
	}
	if r := callLocal("/adir", "adir"); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("local dir status = %d, want 400", r.StatusCode)
	}
	if l := latestStrmLog(t); l.Level != "WARN" || !strings.Contains(l.Message, "local_path_is_dir") {
		t.Fatalf("unexpected local dir log: %+v", l)
	}
	if r := callLocal("/ok.mp4", "ok.mp4"); r.StatusCode != http.StatusOK {
		t.Fatalf("local served status = %d, want 200", r.StatusCode)
	}
	if l := latestStrmLog(t); l.Level != "INFO" || !strings.Contains(l.Message, "mode=local") {
		t.Fatalf("unexpected local served log: %+v", l)
	}

	// 5. 302 redirect success -> INFO with mode=redirect, cached=true, target_host=127.0.0.1 (hostname ONLY), status=302.
	play115URL := buildSignedTestPlayURL(t, env.httpTS.URL, signSecret, "115", "fid:77", "demo.mp4", true)
	req302, _ := http.NewRequest(http.MethodGet, play115URL, nil)
	req302.Header.Set("User-Agent", "Infuse/8.1")
	resp, err = noRedirect.Do(req302)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("302 status = %d, want 302", resp.StatusCode)
	}
	l = latestStrmLog(t)
	if l.Level != "INFO" ||
		!strings.Contains(l.Message, "mode=redirect") ||
		!strings.Contains(l.Message, "cached=true") ||
		!strings.Contains(l.Message, "target_host=127.0.0.1 ") ||
		!strings.Contains(l.Message, "status=302") ||
		!strings.Contains(l.Message, "elapsed_ms=") {
		t.Fatalf("unexpected 302 redirect log: %+v", l)
	}

	// 6. ResolveDirectURL error -> ERROR with sanitized real error, NO URL query token/cookie/userinfo leak.
	mu.Lock()
	resolveMode = "error_with_secrets"
	mu.Unlock()
	resp, _ = noRedirect.Get(play115URL)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("resolve error status = %d, want 502", resp.StatusCode)
	}
	l = latestStrmLog(t)
	if l.Level != "ERROR" || !strings.Contains(l.Message, "status 503 upstream overloaded") || !strings.Contains(l.Message, "https://cdn.115.com/[redacted]") {
		t.Fatalf("unexpected resolve error log: %+v", l)
	}

	// 7. Empty URL -> ERROR.
	mu.Lock()
	resolveMode = "empty_url"
	mu.Unlock()
	resp, _ = noRedirect.Get(play115URL)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("empty url status = %d, want 502", resp.StatusCode)
	}
	if l := latestStrmLog(t); l.Level != "ERROR" || !strings.Contains(l.Message, "reason=empty_direct_url") {
		t.Fatalf("unexpected empty url log: %+v", l)
	}

	// 8. Unsupported DirectURLResolver -> ERROR.
	env.srv.invalidatePlaybackClient()
	mu.Lock()
	useNonResolver = true
	mu.Unlock()
	resp, _ = noRedirect.Get(play115URL)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("non-resolver status = %d, want 400", resp.StatusCode)
	}
	if l := latestStrmLog(t); l.Level != "ERROR" || !strings.Contains(l.Message, "unsupported_direct_url_resolver") {
		t.Fatalf("unexpected non-resolver log: %+v", l)
	}

	// 9. Storage client init error -> ERROR.
	env.srv.invalidatePlaybackClient()
	mu.Lock()
	useNonResolver = false
	factoryErr = errors.New("connect failed token=" + errURLTokenSecret)
	mu.Unlock()
	resp, _ = noRedirect.Get(play115URL)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("client init err status = %d, want 502", resp.StatusCode)
	}
	if l := latestStrmLog(t); l.Level != "ERROR" || !strings.Contains(l.Message, "storage_client_init_error") || !strings.Contains(l.Message, "connect failed") {
		t.Fatalf("unexpected client init error log: %+v", l)
	}

	// Clear factory error and test CD2 auto-proxy fallback (global mode is redirect).
	env.srv.invalidatePlaybackClient()
	mu.Lock()
	factoryErr = nil
	resolveMode = "cd2_auto_proxy"
	mu.Unlock()
	cd2Ref := strm.EncodePlaybackRefCD2("/lib/movie.mp4")
	playCD2URL := buildSignedTestPlayURL(t, env.httpTS.URL, signSecret, "cd2", cd2Ref, "movie.mp4", true)
	reqCD2, _ := http.NewRequest(http.MethodGet, playCD2URL, nil)
	reqCD2.Header.Set("User-Agent", "DifferentPlayerUA/2.0")
	resp, err = noRedirect.Do(reqCD2)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cd2 auto-proxy status = %d, want 200", resp.StatusCode)
	}
	recent2, err := env.db.QueryLogsByFilter(context.Background(), db.LogFilter{Module: "strm", Limit: 2})
	if err != nil || len(recent2) < 2 {
		t.Fatalf("expected 2 logs for cd2 auto-proxy, got %+v err=%v", recent2, err)
	}
	if recent2[0].Level != "INFO" || !strings.Contains(recent2[0].Message, "mode=proxy") || !strings.Contains(recent2[0].Message, "status=200") {
		t.Fatalf("expected proxy response INFO log, got %+v", recent2[0])
	}
	if recent2[1].Level != "INFO" || !strings.Contains(recent2[1].Message, "cd2 auto-proxy fallback") || !strings.Contains(recent2[1].Message, "auth_header_and_ua_mismatch") {
		t.Fatalf("expected cd2 auto-proxy fallback INFO log, got %+v", recent2[1])
	}

	// 10. Switch to proxy mode & test 403 cache invalidation retry + upstream non-2xx + upstream network error.
	if r, b := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"strm": map[string]any{"playback_mode": "proxy"},
	}); r.StatusCode != http.StatusOK {
		t.Fatalf("PUT proxy mode = %d body=%s", r.StatusCode, b)
	}
	proxyHits.Store(0)
	retryAttempt.Store(0)
	mu.Lock()
	resolveMode = "proxy_403_retry"
	mu.Unlock()
	resp, err = noRedirect.Get(play115URL)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("403 retry status = %d, want 200", resp.StatusCode)
	}
	recent2, _ = env.db.QueryLogsByFilter(context.Background(), db.LogFilter{Module: "strm", Limit: 2})
	if len(recent2) < 2 ||
		recent2[1].Level != "WARN" || !strings.Contains(recent2[1].Message, "upstream_403_cache_retry") ||
		recent2[0].Level != "INFO" || !strings.Contains(recent2[0].Message, "status=200") {
		t.Fatalf("expected WARN 403 retry + INFO 200 logs, got %+v", recent2)
	}

	// Upstream 502 non-2xx -> ERROR.
	upstreamStatus.Store(http.StatusBadGateway)
	mu.Lock()
	resolveMode = "default"
	mu.Unlock()
	resp, _ = noRedirect.Get(play115URL)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("upstream 502 status = %d, want 502", resp.StatusCode)
	}
	if l := latestStrmLog(t); l.Level != "ERROR" || !strings.Contains(l.Message, "status=502") || !strings.Contains(l.Message, "upstream_non_2xx") {
		t.Fatalf("expected ERROR for upstream 502, got %+v", l)
	}

	// Upstream network error -> ERROR.
	mu.Lock()
	resolveMode = "proxy_network_error"
	mu.Unlock()
	resp, _ = noRedirect.Get(play115URL)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("upstream net err status = %d, want 502", resp.StatusCode)
	}
	if l := latestStrmLog(t); l.Level != "ERROR" || !strings.Contains(l.Message, "upstream_request_error") {
		t.Fatalf("expected ERROR for upstream network error, got %+v", l)
	}

	// 11. handleStrmTestPlay: ok (INFO) and error (WARN with sanitized real error).
	upstreamStatus.Store(http.StatusOK)
	mu.Lock()
	resolveMode = "default"
	mu.Unlock()
	tpResp, tpRaw := env.doJSON(t, http.MethodPost, "/api/strm/test-play", map[string]any{
		"backend":   "115",
		"pick_code": "pc_ok",
	})
	if tpResp.StatusCode != http.StatusOK {
		t.Fatalf("test-play ok status = %d body=%s", tpResp.StatusCode, tpRaw)
	}
	if l := latestStrmLog(t); l.Level != "INFO" || !strings.Contains(l.Message, "test-play") || !strings.Contains(l.Message, "ok=true") {
		t.Fatalf("expected INFO test-play ok log, got %+v", l)
	}

	mu.Lock()
	resolveMode = "error_with_secrets"
	mu.Unlock()
	tpResp, tpRaw = env.doJSON(t, http.MethodPost, "/api/strm/test-play", map[string]any{
		"backend":   "115",
		"pick_code": "pc_err",
	})
	if tpResp.StatusCode != http.StatusOK {
		t.Fatalf("test-play err status = %d body=%s", tpResp.StatusCode, tpRaw)
	}
	if l := latestStrmLog(t); l.Level != "WARN" || !strings.Contains(l.Message, "test-play") || !strings.Contains(l.Message, "ok=false") || !strings.Contains(l.Message, "status 503 upstream overloaded") {
		t.Fatalf("expected WARN test-play error log with sanitized real error, got %+v", l)
	}

	// 12. Manual STRM Sync logs: start (INFO) + completion (INFO with stats & duration_ms).
	syncResp, syncRaw := env.doJSON(t, http.MethodPost, "/api/strm/sync", map[string]any{
		"source":        "index",
		"dry_run":       true,
		"clean_orphans": false,
		"category_id":   "cn",
	})
	if syncResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/strm/sync = %d body=%s", syncResp.StatusCode, syncRaw)
	}
	syncLogs, _ := env.db.QueryLogsByFilter(context.Background(), db.LogFilter{Module: "strm", Limit: 2})
	if len(syncLogs) < 2 {
		t.Fatalf("expected start+done sync logs, got %+v", syncLogs)
	}
	if syncLogs[1].Level != "INFO" || !strings.Contains(syncLogs[1].Message, "source=index") || !strings.Contains(syncLogs[1].Message, "dry_run=true") || !strings.Contains(syncLogs[1].Message, "scope=category=cn") {
		t.Fatalf("unexpected sync start log: %+v", syncLogs[1])
	}
	if syncLogs[0].Level != "INFO" || !strings.Contains(syncLogs[0].Message, "duration_ms=") || !strings.Contains(syncLogs[0].Message, "created=") {
		t.Fatalf("unexpected sync completion log: %+v", syncLogs[0])
	}

	// Unsubscribe SSE and wait for consumer goroutine to drain.
	unsub()
	<-sseDone

	// 13. GLOBAL SECURITY ASSERTION: NO secret, signed URL, token, cookie, or provided sig in ANY DB log, sink log, or SSE log!
	forbidden := []string{
		signSecret,
		directTokenSecret,
		cookieSecret,
		cd2AuthSecret,
		errURLTokenSecret,
		errUserPassSecret,
		badProvidedSig,
		"SIGLEAK",
		"secretpath",
		"/stream/video.mp4",
	}
	allDBLogs, err := env.db.QueryLogsByFilter(context.Background(), db.LogFilter{Limit: 1000})
	if err != nil {
		t.Fatalf("QueryLogsByFilter(all): %v", err)
	}
	if len(allDBLogs) == 0 {
		t.Fatal("expected persisted logs")
	}
	for _, entry := range allDBLogs {
		for _, secret := range forbidden {
			if strings.Contains(entry.Message, secret) {
				t.Fatalf("DB log leaked forbidden secret %q in entry: %+v", secret, entry)
			}
		}
	}

	sinkMu.Lock()
	sinkCount := len(sinkLogs)
	for _, entry := range sinkLogs {
		for _, secret := range forbidden {
			if strings.Contains(entry.Message, secret) {
				t.Fatalf("sink log leaked forbidden secret %q in entry: %+v", secret, entry)
			}
		}
	}
	sinkMu.Unlock()
	if sinkCount < len(allDBLogs) {
		t.Fatalf("sink received %d logs, fewer than DB count %d", sinkCount, len(allDBLogs))
	}

	sseMu.Lock()
	sseCount := len(sseLogs)
	sseSeenIDs := make(map[int64]int, sseCount)
	for _, entry := range sseLogs {
		sseSeenIDs[entry.ID]++
		if sseSeenIDs[entry.ID] > 1 {
			t.Fatalf("duplicate SSE log broadcast for ID %d: %+v", entry.ID, entry)
		}
	}
	sseMu.Unlock()
	if sseCount == 0 {
		t.Fatal("expected SSE hub to receive strm logs")
	}
}
