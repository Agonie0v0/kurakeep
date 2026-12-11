package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/metatube"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

type countingDiagStorage struct {
	*apiMockStorage
	testCalls atomic.Int32
	testDelay time.Duration
}

func (s *countingDiagStorage) TestConnection(ctx context.Context) error {
	s.testCalls.Add(1)
	if s.testDelay > 0 {
		select {
		case <-time.After(s.testDelay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func setupDiagTestEnv(t *testing.T, st *countingDiagStorage, mtHandler http.HandlerFunc) *testEnv {
	t.Helper()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatalf("db.Open error = %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	mtSrv := httptest.NewServer(mtHandler)
	t.Cleanup(mtSrv.Close)

	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return st, nil }),
		engine.WithNowFunc(func() time.Time { return time.Unix(1700000000, 0) }),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatalf("NewServer error = %v", err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	return &testEnv{
		db:     database,
		ms:     st.apiMockStorage,
		mtSrv:  mtSrv,
		srv:    srv,
		httpTS: ts,
		client: &http.Client{Jar: jar, Timeout: 5 * time.Second},
	}
}

func TestDiagnosticsCacheLifecycleAndZeroProbe(t *testing.T) {
	st := &countingDiagStorage{apiMockStorage: newAPIMockStorage()}
	var mtHits atomic.Int32
	var embyHits atomic.Int32

	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		embyHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ServerName":"MockEmby","Version":"4.8.0"}`))
	}))
	t.Cleanup(embySrv.Close)

	env := setupDiagTestEnv(t, st, func(w http.ResponseWriter, r *http.Request) {
		mtHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/providers":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": metatube.ProvidersInfo{
					MovieProviders: map[string]string{"FANZA": "1.0"},
				},
			})
		case "/v1/movies/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []metatube.MovieSearchResult{
					{ID: "ssis001", Number: "SSIS-001", Title: "Sample", Provider: "FANZA"},
				},
			})
		case "/v1/movies/FANZA/ssis001":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": metatube.MovieInfo{ID: "ssis001", Number: "SSIS-001", Title: "Sample", Provider: "FANZA"},
			})
		default:
			http.NotFound(w, r)
		}
	})

	// Auth guard on GET /api/diagnostics
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/diagnostics", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/diagnostics status = %d, want 401", resp.StatusCode)
	}

	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"metatube": map[string]any{"enabled": true, "base_url": env.mtSrv.URL, "translate_title": false},
		"emby":     map[string]any{"enabled": true, "base_url": embySrv.URL, "api_key": "emby-key"},
	})

	// 1. GET /api/diagnostics before any probe -> zero external/115 calls, checked_at=0, stale=true
	resp, raw := env.doJSON(t, http.MethodGet, "/api/diagnostics", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/diagnostics status = %d, body=%s", resp.StatusCode, raw)
	}
	var d diagnosticsResponse
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatalf("unmarshal diagnostics: %v", err)
	}
	if d.CheckedAt != 0 || d.Cached || !d.Stale || d.CacheTTLSec != 1800 || d.ExpiresAt != 0 {
		t.Fatalf("unexpected initial GET /api/diagnostics metadata: %+v", d)
	}
	if st.testCalls.Load() != 0 || mtHits.Load() != 0 || embyHits.Load() != 0 {
		t.Fatalf("GET /api/diagnostics must not probe externally: storage=%d mt=%d emby=%d",
			st.testCalls.Load(), mtHits.Load(), embyHits.Load())
	}

	// 2. First POST /api/diagnostics/check runs live probes and populates 30m cache
	resp, raw = env.doJSON(t, http.MethodPost, "/api/diagnostics/check", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/diagnostics/check status = %d, body=%s", resp.StatusCode, raw)
	}
	_ = json.Unmarshal(raw, &d)
	if d.CheckedAt <= 0 || d.Cached || d.Stale || d.CacheTTLSec != 1800 || d.ExpiresAt <= d.CheckedAt {
		t.Fatalf("unexpected live check metadata: %+v", d)
	}
	if st.testCalls.Load() != 1 || embyHits.Load() != 1 || mtHits.Load() == 0 {
		t.Fatalf("expected 1 live probe run: storage=%d mt=%d emby=%d",
			st.testCalls.Load(), mtHits.Load(), embyHits.Load())
	}
	mtSnapshot := mtHits.Load()

	// 3. GET /api/diagnostics hits cache with zero probes
	resp, raw = env.doJSON(t, http.MethodGet, "/api/diagnostics", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/diagnostics cached status = %d", resp.StatusCode)
	}
	_ = json.Unmarshal(raw, &d)
	if !d.Cached || d.Stale || d.CheckedAt <= 0 || !d.Storage.OK {
		t.Fatalf("expected fresh cached GET response: %+v", d)
	}
	if st.testCalls.Load() != 1 || mtHits.Load() != mtSnapshot || embyHits.Load() != 1 {
		t.Fatalf("cached GET must not probe: storage=%d mt=%d emby=%d", st.testCalls.Load(), mtHits.Load(), embyHits.Load())
	}

	// 4. Second POST /api/diagnostics/check without force returns cached immediately (zero probes)
	resp, raw = env.doJSON(t, http.MethodPost, "/api/diagnostics/check", map[string]any{"force": false})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second POST /api/diagnostics/check status = %d", resp.StatusCode)
	}
	_ = json.Unmarshal(raw, &d)
	if !d.Cached || d.Stale {
		t.Fatalf("expected cached=true stale=false on second POST: %+v", d)
	}
	if st.testCalls.Load() != 1 || mtHits.Load() != mtSnapshot || embyHits.Load() != 1 {
		t.Fatalf("cached POST must not probe: storage=%d mt=%d emby=%d", st.testCalls.Load(), mtHits.Load(), embyHits.Load())
	}

	// 5. Force=true bypasses valid cache
	resp, raw = env.doJSON(t, http.MethodPost, "/api/diagnostics/check", map[string]any{"force": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("force POST /api/diagnostics/check status = %d", resp.StatusCode)
	}
	_ = json.Unmarshal(raw, &d)
	if d.Cached || d.Stale || st.testCalls.Load() != 2 {
		t.Fatalf("expected forced refresh (cached=false, storage=2): %+v calls=%d", d, st.testCalls.Load())
	}

	// 6. Expired cache reports stale=true on GET and refreshes on POST
	env.srv.diagMu.Lock()
	env.srv.diagCache.expiresAt = time.Now().Unix() - 5
	env.srv.diagMu.Unlock()

	resp, raw = env.doJSON(t, http.MethodGet, "/api/diagnostics", nil)
	_ = json.Unmarshal(raw, &d)
	if !d.Cached || !d.Stale || st.testCalls.Load() != 2 {
		t.Fatalf("expired GET must report cached=true stale=true without probing: %+v calls=%d", d, st.testCalls.Load())
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/diagnostics/check", nil)
	_ = json.Unmarshal(raw, &d)
	if d.Cached || d.Stale || st.testCalls.Load() != 3 {
		t.Fatalf("expired POST must re-run probe: %+v calls=%d", d, st.testCalls.Load())
	}

	// 7. Config update invalidates diagnostics cache cleanly
	if resp, _ := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"engine": map[string]any{"dry_run": false},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config status = %d", resp.StatusCode)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/diagnostics", nil)
	_ = json.Unmarshal(raw, &d)
	if d.CheckedAt != 0 || d.Cached || !d.Stale || st.testCalls.Load() != 3 {
		t.Fatalf("after config update GET must be uncached without probing: %+v calls=%d", d, st.testCalls.Load())
	}

	// 8. diagnostics_cache_min = 0 disables POST cache reuse
	if resp, _ := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"engine": map[string]any{"diagnostics_cache_min": 0},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config ttl=0 status = %d", resp.StatusCode)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/diagnostics/check", nil)
	_ = json.Unmarshal(raw, &d)
	if d.Cached || d.CacheTTLSec != 0 || st.testCalls.Load() != 4 {
		t.Fatalf("ttl=0 first POST failed: %+v calls=%d", d, st.testCalls.Load())
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/diagnostics", nil)
	_ = json.Unmarshal(raw, &d)
	if !d.Cached || !d.Stale || d.CacheTTLSec != 0 || st.testCalls.Load() != 4 {
		t.Fatalf("ttl=0 GET must show stale=true without probing: %+v calls=%d", d, st.testCalls.Load())
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/diagnostics/check", nil)
	_ = json.Unmarshal(raw, &d)
	if d.Cached || st.testCalls.Load() != 5 {
		t.Fatalf("ttl=0 second POST must re-run probe: %+v calls=%d", d, st.testCalls.Load())
	}

	// 9. Single-flight coalescing on concurrent POST /api/diagnostics/check
	if resp, _ := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"engine": map[string]any{"diagnostics_cache_min": 30},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config ttl=30 status = %d", resp.StatusCode)
	}
	st.testDelay = 80 * time.Millisecond
	beforeFlight := st.testCalls.Load()
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, _ := env.doJSON(t, http.MethodPost, "/api/diagnostics/check", nil)
			if r.StatusCode != http.StatusOK {
				t.Errorf("concurrent check status = %d", r.StatusCode)
			}
		}()
	}
	wg.Wait()
	if delta := st.testCalls.Load() - beforeFlight; delta != 1 {
		t.Fatalf("concurrent diagnostics checks triggered %d storage probes, want 1", delta)
	}
}

func TestMetaTubeImageCacheCoalescingAndTimeoutIsolation(t *testing.T) {
	origTimeout := metaTubeImageTimeout
	metaTubeImageTimeout = 80 * time.Millisecond
	t.Cleanup(func() { metaTubeImageTimeout = origTimeout })

	var (
		mu   sync.Mutex
		hits = map[string]int{}
	)
	mtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/v1/images/thumb/FANZA/fast":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("fast-img"))
		case "/v1/images/thumb/FANZA/coalesce":
			time.Sleep(40 * time.Millisecond)
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("coalesced-img"))
		case "/v1/images/thumb/FANZA/slow":
			time.Sleep(250 * time.Millisecond)
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("too-late"))
		case "/v1/images/thumb/FANZA/healthy":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("healthy-after-timeout"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mtSrv.Close)

	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	if resp, _ := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"metatube": map[string]any{"enabled": true, "base_url": mtSrv.URL},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config status = %d", resp.StatusCode)
	}

	// 1. Sequential cache hit
	for i := range 2 {
		resp, body := env.doJSON(t, http.MethodGet, "/api/metatube/image?kind=thumb&provider=FANZA&id=fast", nil)
		if resp.StatusCode != http.StatusOK || string(body) != "fast-img" {
			t.Fatalf("try %d failed: status=%d body=%q", i+1, resp.StatusCode, string(body))
		}
	}
	mu.Lock()
	fastHits := hits["/v1/images/thumb/FANZA/fast"]
	mu.Unlock()
	if fastHits != 1 {
		t.Fatalf("expected 1 upstream hit for cached image, got %d", fastHits)
	}

	// 2. Concurrent single-flight coalescing
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, b := env.doJSON(t, http.MethodGet, "/api/metatube/image?kind=thumb&provider=FANZA&id=coalesce", nil)
			if r.StatusCode != http.StatusOK || string(b) != "coalesced-img" {
				t.Errorf("concurrent image fetch status=%d body=%q", r.StatusCode, string(b))
			}
		}()
	}
	wg.Wait()
	mu.Lock()
	coalesceHits := hits["/v1/images/thumb/FANZA/coalesce"]
	mu.Unlock()
	if coalesceHits != 1 {
		t.Fatalf("expected 1 upstream hit for coalesced requests, got %d", coalesceHits)
	}

	// 3. Single slow image timeout must NOT trip circuit breaker
	resp, _ := env.doJSON(t, http.MethodGet, "/api/metatube/image?kind=thumb&provider=FANZA&id=slow", nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("slow image status = %d, want 502", resp.StatusCode)
	}
	if env.srv.isMetaTubeImageDown(mtSrv.URL, time.Now()) {
		t.Fatal("single image timeout must not trip MetaTube image circuit breaker")
	}
	resp, body := env.doJSON(t, http.MethodGet, "/api/metatube/image?kind=thumb&provider=FANZA&id=healthy", nil)
	if resp.StatusCode != http.StatusOK || string(body) != "healthy-after-timeout" {
		t.Fatalf("healthy image after timeout failed: status=%d body=%q", resp.StatusCode, string(body))
	}

	// 4. MetaTube config update clears image cache
	if resp, _ := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"metatube": map[string]any{"timeout_sec": 30},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config metatube status = %d", resp.StatusCode)
	}
	resp, _ = env.doJSON(t, http.MethodGet, "/api/metatube/image?kind=thumb&provider=FANZA&id=fast", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-fetch after cache invalidation status = %d", resp.StatusCode)
	}
	mu.Lock()
	fastHitsAfter := hits["/v1/images/thumb/FANZA/fast"]
	mu.Unlock()
	if fastHitsAfter != 2 {
		t.Fatalf("expected cache cleared on MetaTube config update (hits=%d, want 2)", fastHitsAfter)
	}

	// 5. Bounded LRU eviction (>128 items)
	env.srv.metaTubeImgMu.Lock()
	for i := range 140 {
		env.srv.storeMetaTubeImageCacheLocked("k-"+string(rune('A'+i/26))+string(rune('a'+i%26)), []byte("img"), "image/jpeg")
	}
	cacheCount := len(env.srv.metaTubeImgCache)
	env.srv.metaTubeImgMu.Unlock()
	if cacheCount > metaTubeImgCacheMaxItems {
		t.Fatalf("cache len = %d, exceeded max %d", cacheCount, metaTubeImgCacheMaxItems)
	}
}
