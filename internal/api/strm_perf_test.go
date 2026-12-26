package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
)

type cachingMockPlaybackClient struct {
	mockPlaybackClient
	mu    sync.Mutex
	cache map[string]string
}

func (c *cachingMockPlaybackClient) ResolveDirectURL(ctx context.Context, req storage.DirectURLRequest) (*storage.DirectURLResult, error) {
	c.mu.Lock()
	if c.cache == nil {
		c.cache = make(map[string]string)
	}
	key := req.PickCode + "|" + req.FileID + "|" + req.FilePath
	if cachedURL, ok := c.cache[key]; ok {
		c.hits++
		c.mu.Unlock()
		return &storage.DirectURLResult{
			URL:    cachedURL,
			Cached: true,
		}, nil
	}
	c.misses++
	c.mu.Unlock()

	res, err := c.mockPlaybackClient.resolveFn(ctx, req)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.cache[key] = res.URL
	c.mu.Unlock()
	return res, nil
}

func (c *cachingMockPlaybackClient) CacheStats() (int64, int64, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits, c.misses, len(c.cache)
}

func TestPlaybackClientSelectiveInvalidationOnConfigUpdate(t *testing.T) {
	var (
		factoryCalls atomic.Int32
		closeCalls   atomic.Int32
	)
	env := setupTestEnvWithOptions(t,
		WithInitialPassword("secret"),
		WithPlaybackClientFactory(func(c config.AppConfig) (storage.Client, error) {
			n := factoryCalls.Add(1)
			return &cachingMockPlaybackClient{
				mockPlaybackClient: mockPlaybackClient{
					backend:    c.Backend,
					closeCount: &closeCalls,
					resolveFn: func(_ context.Context, req storage.DirectURLRequest) (*storage.DirectURLResult, error) {
						return &storage.DirectURLResult{
							URL:    fmt.Sprintf("http://127.0.0.1:19999/v%d/%s.mp4", n, req.PickCode+req.FilePath),
							Cached: false,
						}, nil
					},
				},
			}, nil
		}),
	)
	env.login(t, "secret")

	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	// 1. Enable STRM with CD2 backend.
	putResp, putRaw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "cd2_token_v1",
		"cookies_115": "UID=1_A1_1; CID=2; SEID=seid_v1",
		"strm": map[string]any{
			"enabled":           true,
			"output_root":       t.TempDir(),
			"playback_base_url": env.httpTS.URL,
			"playback_mode":     "redirect",
		},
	})
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config = %d body=%s", putResp.StatusCode, putRaw)
	}
	cfg, err := env.db.LoadConfig(t.Context())
	if err != nil || cfg.Strm.SignSecret == "" {
		t.Fatalf("LoadConfig sign secret missing: err=%v", err)
	}

	cd2Ref := strm.EncodePlaybackRefCD2("/lib/movie.mp4")
	playCD2URL := buildSignedTestPlayURL(t, env.httpTS.URL, cfg.Strm.SignSecret, config.BackendCD2, cd2Ref, "movie.mp4", false)

	// Warm CD2 playback client and direct-URL cache (miss -> hit).
	resp, err := noRedirect.Get(playCD2URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("first CD2 play status = %d, want 302", resp.StatusCode)
	}
	resp, err = noRedirect.Get(playCD2URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("second CD2 play status = %d, want 302", resp.StatusCode)
	}
	if factoryCalls.Load() != 1 || closeCalls.Load() != 0 {
		t.Fatalf("after warm: factory=%d close=%d, want 1/0", factoryCalls.Load(), closeCalls.Load())
	}
	if stats := env.srv.playbackCacheStats(); stats.Hits != 1 || stats.Misses != 1 || stats.Size != 1 {
		t.Fatalf("unexpected warm cache stats: %+v", stats)
	}

	// 2. Updating unrelated settings (Appearance, Emby, Engine DelayMin, Scraper) MUST preserve playbackClient & direct-URL cache!
	appResp, appRaw := env.doJSON(t, http.MethodPatch, "/api/appearance", map[string]any{
		"initial": map[string]any{
			"mode":         "dark",
			"lightPreset":  "liquid-glass",
			"darkPreset":   "liquid-dark",
			"customAccent": "",
			"ambientGlow":  true,
			"density":      "modern",
			"glassOpacity": 0.72,
		},
		"changes": map[string]any{"mode": "dark"},
	})
	if appResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /api/appearance = %d body=%s", appResp.StatusCode, appRaw)
	}

	unrelatedResp, unrelatedRaw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"emby": map[string]any{
			"enabled":  true,
			"base_url": "http://127.0.0.1:8096",
		},
		"engine": map[string]any{
			"op_delay_min_sec": 3,
			"op_delay_max_sec": 8,
		},
		"scraper": map[string]any{
			"timeout_sec": 25,
		},
	})
	if unrelatedResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT unrelated config = %d body=%s", unrelatedResp.StatusCode, unrelatedRaw)
	}
	if closeCalls.Load() != 0 {
		t.Fatalf("unrelated config update must NOT close playbackClient, got closeCalls=%d", closeCalls.Load())
	}

	// Next CD2 play MUST hit existing cached client and cached direct URL.
	resp, err = noRedirect.Get(playCD2URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("play after unrelated update status = %d, want 302", resp.StatusCode)
	}
	if factoryCalls.Load() != 1 || closeCalls.Load() != 0 {
		t.Fatalf("after unrelated update: factory=%d close=%d, want 1/0", factoryCalls.Load(), closeCalls.Load())
	}
	if stats := env.srv.playbackCacheStats(); stats.Hits != 2 || stats.Misses != 1 || stats.Size != 1 {
		t.Fatalf("expected direct-URL cache preserved (hits=2, misses=1, size=1), got %+v", stats)
	}

	// 3. Updating Cd2Token MUST invalidate and rebuild playbackClient immediately.
	tokResp, tokRaw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"cd2_token": "cd2_token_v2",
	})
	if tokResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT cd2_token = %d body=%s", tokResp.StatusCode, tokRaw)
	}
	if closeCalls.Load() != 1 {
		t.Fatalf("updating cd2_token must close old playbackClient, got closeCalls=%d", closeCalls.Load())
	}
	resp, _ = noRedirect.Get(playCD2URL)
	resp.Body.Close()
	if factoryCalls.Load() != 2 {
		t.Fatalf("expected new playbackClient built after cd2_token change, factoryCalls=%d", factoryCalls.Load())
	}

	// 4. Updating Cd2Address MUST invalidate and rebuild playbackClient immediately.
	addrResp, addrRaw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"cd2_address": "127.0.0.1:19799",
	})
	if addrResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT cd2_address = %d body=%s", addrResp.StatusCode, addrRaw)
	}
	if closeCalls.Load() != 2 {
		t.Fatalf("updating cd2_address must close old playbackClient, got closeCalls=%d", closeCalls.Load())
	}

	// 5. Even when default backend is still CD2, if active cached playbackClient is 115, updating Cookies115 MUST invalidate it!
	play115URL := buildSignedTestPlayURL(t, env.httpTS.URL, cfg.Strm.SignSecret, config.Backend115, "pc_warm_115", "video.mp4", false)
	resp, _ = noRedirect.Get(play115URL)
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || factoryCalls.Load() != 3 {
		t.Fatalf("warm 115 client failed: status=%d factoryCalls=%d", resp.StatusCode, factoryCalls.Load())
	}
	ckResp, ckRaw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"cookies_115": "UID=1_A1_1; CID=2; SEID=seid_v2",
	})
	if ckResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT cookies_115 = %d body=%s", ckResp.StatusCode, ckRaw)
	}
	if closeCalls.Load() != 3 {
		t.Fatalf("updating cookies_115 while active client is 115 must close it, got closeCalls=%d", closeCalls.Load())
	}
	resp, _ = noRedirect.Get(play115URL)
	resp.Body.Close()
	if factoryCalls.Load() != 4 {
		t.Fatalf("expected rebuilt 115 playbackClient after cookies_115 update, factoryCalls=%d", factoryCalls.Load())
	}
}

func TestStrmPlayDiagnosticsMetricsTracesAndRingBuffer(t *testing.T) {
	const (
		secretToken = "TOP_SECRET_DIRECT_TOKEN_ABC"
		cd2Auth     = "Bearer CD2_INTERNAL_AUTH_XYZ"
	)

	var (
		slowStreamStarted = make(chan struct{}, 1)
		releaseSlowStream = make(chan struct{})
	)

	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(15 * time.Millisecond)
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Accept-Ranges", "bytes")
		if r.URL.Path == "/slow-stream" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("FIRST_CHUNK_BYTES"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case slowStreamStarted <- struct{}{}:
			default:
			}
			<-releaseSlowStream
			_, _ = w.Write([]byte("_FINAL_CHUNK_BYTES"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("CD2_PROXY_STREAM_OK"))
	}))
	t.Cleanup(func() {
		select {
		case <-releaseSlowStream:
		default:
			close(releaseSlowStream)
		}
		upstreamSrv.Close()
	})

	var (
		mu          sync.Mutex
		resolveMode string
		callNum     atomic.Int32
	)

	env := setupTestEnvWithOptions(t,
		WithInitialPassword("secret"),
		WithPlaybackClientFactory(func(c config.AppConfig) (storage.Client, error) {
			return &mockPlaybackClient{
				backend: c.Backend,
				resolveFn: func(_ context.Context, req storage.DirectURLRequest) (*storage.DirectURLResult, error) {
					mu.Lock()
					mode := resolveMode
					mu.Unlock()
					switch mode {
					case "redirect_miss":
						time.Sleep(12 * time.Millisecond)
						return &storage.DirectURLResult{
							URL:    upstreamSrv.URL + "/redirect.mp4?token=" + secretToken,
							Cached: false,
						}, nil
					case "redirect_hit":
						return &storage.DirectURLResult{
							URL:    upstreamSrv.URL + "/redirect.mp4?token=" + secretToken,
							Cached: true,
						}, nil
					case "cd2_fallback":
						time.Sleep(10 * time.Millisecond)
						return &storage.DirectURLResult{
							URL: upstreamSrv.URL + "/cd2-fallback.mp4?token=" + secretToken,
							Headers: map[string]string{
								"Authorization": cd2Auth,
								"User-Agent":    "BoundCD2UA/1.0",
							},
							Cached: false,
						}, nil
					case "slow_proxy":
						return &storage.DirectURLResult{
							URL: upstreamSrv.URL + "/slow-stream?token=" + secretToken,
							Headers: map[string]string{
								"Authorization": cd2Auth,
							},
							Cached: true,
						}, nil
					case "error_not_exist":
						time.Sleep(5 * time.Millisecond)
						return nil, fmt.Errorf("missing file token=%s: %w", secretToken, os.ErrNotExist)
					case "error_upstream":
						return nil, errors.New("upstream 503 token=" + secretToken)
					default:
						n := callNum.Add(1)
						return &storage.DirectURLResult{
							URL:    fmt.Sprintf("%s/item-%d.mp4", upstreamSrv.URL, n),
							Cached: n%2 == 0,
						}, nil
					}
				},
			}, nil
		}),
	)
	env.login(t, "secret")

	putResp, putRaw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"backend":     "115",
		"cookies_115": "UID=1; CID=2; SEID=3",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
		"strm": map[string]any{
			"enabled":           true,
			"output_root":       t.TempDir(),
			"playback_base_url": env.httpTS.URL,
			"playback_mode":     "redirect",
		},
	})
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config = %d body=%s", putResp.StatusCode, putRaw)
	}
	cfg, _ := env.db.LoadConfig(t.Context())
	secret := cfg.Strm.SignSecret

	type statusPayload struct {
		RecentPlays []strmPlayTrace        `json:"recent_plays"`
		PlayMetrics strmPlayMetricsSummary `json:"play_metrics"`
	}
	fetchStatus := func(t *testing.T) (statusPayload, string) {
		t.Helper()
		resp, raw := env.doJSON(t, http.MethodGet, "/api/strm/status", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/strm/status = %d body=%s", resp.StatusCode, raw)
		}
		var out statusPayload
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal status: %v body=%s", err, raw)
		}
		return out, string(raw)
	}

	// 1. Initial empty state: recent_plays must be [] (non-null JSON array).
	st0, raw0 := fetchStatus(t)
	if !strings.Contains(raw0, `"recent_plays":[]`) {
		t.Fatalf("expected non-null empty recent_plays array, got %s", raw0)
	}
	if st0.PlayMetrics.TotalRequests != 0 {
		t.Fatalf("expected 0 total_requests initially, got %+v", st0.PlayMetrics)
	}

	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	// 2. 302 redirect (cache miss then cache hit).
	play115URL := buildSignedTestPlayURL(t, env.httpTS.URL, secret, config.Backend115, "pc_diag", "movie.mp4", false)
	mu.Lock()
	resolveMode = "redirect_miss"
	mu.Unlock()
	r1, err := noRedirect.Get(play115URL)
	if err != nil {
		t.Fatal(err)
	}
	r1.Body.Close()
	if r1.StatusCode != http.StatusFound {
		t.Fatalf("redirect miss status = %d, want 302", r1.StatusCode)
	}

	mu.Lock()
	resolveMode = "redirect_hit"
	mu.Unlock()
	r2, err := noRedirect.Get(play115URL)
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()
	if r2.StatusCode != http.StatusFound {
		t.Fatalf("redirect hit status = %d, want 302", r2.StatusCode)
	}

	// 3. CD2 auto-proxy fallback (auth + UA mismatch).
	cd2Ref := strm.EncodePlaybackRefCD2("/lib/cd2_movie.mp4")
	playCD2URL := buildSignedTestPlayURL(t, env.httpTS.URL, secret, config.BackendCD2, cd2Ref, "cd2_movie.mp4", false)
	mu.Lock()
	resolveMode = "cd2_fallback"
	mu.Unlock()
	cd2Req, _ := http.NewRequest(http.MethodGet, playCD2URL, nil)
	cd2Req.Header.Set("User-Agent", "EmbyPlayer/4.9")
	r3, err := noRedirect.Do(cd2Req)
	if err != nil {
		t.Fatal(err)
	}
	body3, _ := io.ReadAll(r3.Body)
	r3.Body.Close()
	if r3.StatusCode != http.StatusOK || string(body3) != "CD2_PROXY_STREAM_OK" {
		t.Fatalf("cd2 fallback status=%d body=%q", r3.StatusCode, body3)
	}

	// 4. Error scenarios (404 not exist & 502 resolve error).
	mu.Lock()
	resolveMode = "error_not_exist"
	mu.Unlock()
	r4, _ := noRedirect.Get(play115URL)
	r4.Body.Close()
	if r4.StatusCode != http.StatusNotFound {
		t.Fatalf("not exist status = %d, want 404", r4.StatusCode)
	}

	mu.Lock()
	resolveMode = "error_upstream"
	mu.Unlock()
	r5, _ := noRedirect.Get(play115URL)
	r5.Body.Close()
	if r5.StatusCode != http.StatusBadGateway {
		t.Fatalf("upstream error status = %d, want 502", r5.StatusCode)
	}

	st1, raw1 := fetchStatus(t)
	if strings.Contains(raw1, secretToken) || strings.Contains(raw1, cd2Auth) {
		t.Fatalf("status diagnostics leaked secrets: %s", raw1)
	}
	if len(st1.RecentPlays) != 5 {
		t.Fatalf("expected 5 traces, got %d: %+v", len(st1.RecentPlays), st1.RecentPlays)
	}
	// Newest first: [0]=error_upstream, [1]=error_not_exist, [2]=cd2_fallback, [3]=redirect_hit, [4]=redirect_miss.
	if st1.RecentPlays[0].Status != http.StatusBadGateway || st1.RecentPlays[0].Error == "" {
		t.Fatalf("unexpected trace[0] (error_upstream): %+v", st1.RecentPlays[0])
	}
	if st1.RecentPlays[1].Status != http.StatusNotFound || st1.RecentPlays[1].Error != "目标云端文件不存在" {
		t.Fatalf("unexpected trace[1] (error_not_exist): %+v", st1.RecentPlays[1])
	}
	cd2Trace := st1.RecentPlays[2]
	if cd2Trace.Mode != config.StrmPlaybackProxy ||
		cd2Trace.FallbackReason != "auth_header_and_ua_mismatch" ||
		cd2Trace.Status != http.StatusOK ||
		cd2Trace.TTFBMs < 10 ||
		cd2Trace.ResolveMs < 5 ||
		cd2Trace.TargetHost != "127.0.0.1" {
		t.Fatalf("unexpected trace[2] (cd2_fallback): %+v", cd2Trace)
	}
	if !st1.RecentPlays[3].Cached || st1.RecentPlays[3].Mode != config.StrmPlaybackRedirect || st1.RecentPlays[3].Status != http.StatusFound {
		t.Fatalf("unexpected trace[3] (redirect_hit): %+v", st1.RecentPlays[3])
	}
	if st1.RecentPlays[4].Cached || st1.RecentPlays[4].Mode != config.StrmPlaybackRedirect || st1.RecentPlays[4].ResolveMs < 5 {
		t.Fatalf("unexpected trace[4] (redirect_miss): %+v", st1.RecentPlays[4])
	}
	if st1.PlayMetrics.TotalRequests != 5 || st1.PlayMetrics.CacheHits != 1 || st1.PlayMetrics.ProxyFallbacks != 1 {
		t.Fatalf("unexpected play_metrics: %+v", st1.PlayMetrics)
	}
	if st1.PlayMetrics.AvgTTFBMs < 10 {
		t.Fatalf("expected avg_ttfb_ms >= 10, got %+v", st1.PlayMetrics)
	}

	// 5. Proxy trace MUST be recorded immediately when headers are written (before long movie body finishes!).
	mu.Lock()
	resolveMode = "slow_proxy"
	mu.Unlock()
	slowDone := make(chan string, 1)
	go func() {
		resp, err := noRedirect.Get(playCD2URL)
		if err != nil {
			slowDone <- "ERR:" + err.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		slowDone <- string(b)
	}()

	select {
	case <-slowStreamStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for slow proxy stream to start")
	}

	// While the body is STILL streaming, GET /api/strm/status must already include this trace!
	stLive, _ := fetchStatus(t)
	if stLive.PlayMetrics.TotalRequests != 6 || len(stLive.RecentPlays) != 6 {
		t.Fatalf("expected trace recorded immediately before stream body ends, got total=%d len=%d", stLive.PlayMetrics.TotalRequests, len(stLive.RecentPlays))
	}
	if stLive.RecentPlays[0].Mode != config.StrmPlaybackProxy || stLive.RecentPlays[0].FallbackReason != "auth_header_required" || !stLive.RecentPlays[0].Cached {
		t.Fatalf("unexpected live proxy trace: %+v", stLive.RecentPlays[0])
	}

	// Release remaining stream body and verify intact delivery.
	close(releaseSlowStream)
	select {
	case gotBody := <-slowDone:
		if gotBody != "FIRST_CHUNK_BYTES_FINAL_CHUNK_BYTES" {
			t.Fatalf("slow proxy body = %q, want FIRST_CHUNK_BYTES_FINAL_CHUNK_BYTES", gotBody)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for slow proxy stream completion")
	}

	// 6. Ring buffer cap: send 30 more requests -> total_requests=36, recent_plays capped at 30, newest first.
	mu.Lock()
	resolveMode = "ring"
	mu.Unlock()
	for i := 1; i <= 30; i++ {
		fname := fmt.Sprintf("ring_%02d.mp4", i)
		u := buildSignedTestPlayURL(t, env.httpTS.URL, secret, config.Backend115, "pc_ring", fname, false)
		resp, err := noRedirect.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	stCap, _ := fetchStatus(t)
	if stCap.PlayMetrics.TotalRequests != 36 {
		t.Fatalf("expected total_requests=36, got %d", stCap.PlayMetrics.TotalRequests)
	}
	if len(stCap.RecentPlays) != maxStrmPlayTraces {
		t.Fatalf("expected recent_plays capped at %d, got %d", maxStrmPlayTraces, len(stCap.RecentPlays))
	}
	if stCap.RecentPlays[0].Filename != "ring_30.mp4" || stCap.RecentPlays[len(stCap.RecentPlays)-1].Filename != "ring_01.mp4" {
		t.Fatalf("unexpected ring buffer ordering: first=%q last=%q", stCap.RecentPlays[0].Filename, stCap.RecentPlays[len(stCap.RecentPlays)-1].Filename)
	}
}

func TestStrmSafeStreamProxyClientTransportAndBufferedFirstChunkFlush(t *testing.T) {
	// 1. Verify safeStreamProxyClient transport tuning.
	tr, ok := safeStreamProxyClient.Transport.(*http.Transport)
	if !ok || tr == nil {
		t.Fatalf("expected *http.Transport on safeStreamProxyClient, got %T", safeStreamProxyClient.Transport)
	}
	if !tr.DisableCompression {
		t.Fatal("expected safeStreamProxyClient DisableCompression == true")
	}
	if tr.MaxIdleConns != 128 || tr.MaxIdleConnsPerHost != 32 {
		t.Fatalf("unexpected idle conn limits: MaxIdleConns=%d MaxIdleConnsPerHost=%d", tr.MaxIdleConns, tr.MaxIdleConnsPerHost)
	}
	if tr.WriteBufferSize != 128*1024 || tr.ReadBufferSize != 128*1024 {
		t.Fatalf("unexpected IO buffer sizes: Write=%d Read=%d", tr.WriteBufferSize, tr.ReadBufferSize)
	}
	if tr.ResponseHeaderTimeout != 30*time.Second {
		t.Fatalf("unexpected ResponseHeaderTimeout: %v", tr.ResponseHeaderTimeout)
	}

	// 2. Verify proxy requests do NOT send Accept-Encoding: gzip, flush first chunk immediately,
	//    and stream >128KB payload losslessly through strmProxyBufPool.
	firstChunk := bytes.Repeat([]byte("A"), 4096)
	tailPayload := make([]byte, 300*1024)
	for i := range tailPayload {
		tailPayload[i] = byte(i % 251)
	}
	expectedFull := append(append([]byte(nil), firstChunk...), tailPayload...)

	var (
		seenAcceptEncoding atomic.Value
		allowTail          = make(chan struct{})
	)
	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAcceptEncoding.Store(r.Header.Get("Accept-Encoding"))
		w.Header().Set("Content-Type", "video/mp4")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(firstChunk)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-allowTail
		_, _ = w.Write(tailPayload)
	}))
	t.Cleanup(func() {
		select {
		case <-allowTail:
		default:
			close(allowTail)
		}
		upstreamSrv.Close()
	})

	env := setupTestEnvWithOptions(t,
		WithInitialPassword("secret"),
		WithPlaybackClientFactory(func(c config.AppConfig) (storage.Client, error) {
			return &mockPlaybackClient{
				backend: c.Backend,
				resolveFn: func(_ context.Context, _ storage.DirectURLRequest) (*storage.DirectURLResult, error) {
					return &storage.DirectURLResult{
						URL:    upstreamSrv.URL + "/large.mp4",
						Cached: true,
					}, nil
				},
			}, nil
		}),
	)
	env.login(t, "secret")

	putResp, putRaw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"backend":     "115",
		"cookies_115": "UID=1; CID=2; SEID=3",
		"strm": map[string]any{
			"enabled":           true,
			"output_root":       t.TempDir(),
			"playback_base_url": env.httpTS.URL,
			"playback_mode":     "proxy",
		},
	})
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config = %d body=%s", putResp.StatusCode, putRaw)
	}
	cfg, _ := env.db.LoadConfig(t.Context())
	playURL := buildSignedTestPlayURL(t, env.httpTS.URL, cfg.Strm.SignSecret, config.Backend115, "pc_stream", "large.mp4", false)

	// Start proxy request and verify first chunk arrives BEFORE upstream sends tailPayload.
	client := &http.Client{
		Transport: &http.Transport{DisableCompression: true},
	}
	resp, err := client.Get(playURL)
	if err != nil {
		t.Fatalf("GET proxy stream: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxy status = %d, want 200", resp.StatusCode)
	}

	gotFirst := make([]byte, len(firstChunk))
	firstReadDone := make(chan error, 1)
	go func() {
		_, rErr := io.ReadFull(resp.Body, gotFirst)
		firstReadDone <- rErr
	}()

	select {
	case rErr := <-firstReadDone:
		if rErr != nil {
			t.Fatalf("failed reading flushed first chunk: %v", rErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first chunk was not flushed immediately while tail was blocked")
	}
	if !bytes.Equal(gotFirst, firstChunk) {
		t.Fatal("first chunk bytes mismatch")
	}

	// Now unblock tail payload and verify complete stream integrity across 128KB buffer boundary.
	close(allowTail)
	gotTail, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read remaining stream: %v", err)
	}
	gotFull := append(gotFirst, gotTail...)
	if !bytes.Equal(gotFull, expectedFull) {
		t.Fatalf("stream payload mismatch: got %d bytes, want %d bytes", len(gotFull), len(expectedFull))
	}
	if ae, _ := seenAcceptEncoding.Load().(string); strings.Contains(strings.ToLower(ae), "gzip") {
		t.Fatalf("proxy upstream request must not negotiate gzip compression, got Accept-Encoding=%q", ae)
	}
}

func TestStrmConfigSnapshotCacheAndInvalidation(t *testing.T) {
	env := setupTestEnvWithOptions(t, WithInitialPassword("secret"))
	env.login(t, "secret")

	putResp, putRaw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"backend":     "115",
		"cookies_115": "UID=1; CID=2; SEID=3",
		"strm": map[string]any{
			"enabled":           true,
			"output_root":       t.TempDir(),
			"playback_base_url": env.httpTS.URL,
			"playback_mode":     "redirect",
		},
	})
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config = %d body=%s", putResp.StatusCode, putRaw)
	}

	// First load populates in-memory snapshot.
	cfg1, err := env.srv.loadStrmPlayConfig(t.Context())
	if err != nil {
		t.Fatalf("loadStrmPlayConfig #1: %v", err)
	}
	if cfg1.Strm.PlaybackMode != config.StrmPlaybackRedirect {
		t.Fatalf("unexpected initial playback_mode = %q", cfg1.Strm.PlaybackMode)
	}
	env.srv.strmCfgMu.RLock()
	hasSnap := env.srv.strmCfgSnapshot != nil
	env.srv.strmCfgMu.RUnlock()
	if !hasSnap {
		t.Fatal("expected strmCfgSnapshot to be populated after loadStrmPlayConfig")
	}

	// Mutating returned config copy must not corrupt cached snapshot.
	cfg1.Strm.PlaybackMode = config.StrmPlaybackProxy
	cfg2, err := env.srv.loadStrmPlayConfig(t.Context())
	if err != nil {
		t.Fatalf("loadStrmPlayConfig #2: %v", err)
	}
	if cfg2.Strm.PlaybackMode != config.StrmPlaybackRedirect {
		t.Fatalf("cached snapshot was mutated: got %q, want redirect", cfg2.Strm.PlaybackMode)
	}

	// PUT /api/config invalidates snapshot immediately so next load sees new mode.
	putResp2, putRaw2 := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"strm": map[string]any{
			"playback_mode": "proxy",
		},
	})
	if putResp2.StatusCode != http.StatusOK {
		t.Fatalf("PUT playback_mode=proxy = %d body=%s", putResp2.StatusCode, putRaw2)
	}
	cfg3, err := env.srv.loadStrmPlayConfig(t.Context())
	if err != nil {
		t.Fatalf("loadStrmPlayConfig #3: %v", err)
	}
	if cfg3.Strm.PlaybackMode != config.StrmPlaybackProxy {
		t.Fatalf("expected invalidated snapshot to load proxy mode, got %q", cfg3.Strm.PlaybackMode)
	}
}
