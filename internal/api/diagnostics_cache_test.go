package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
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

type diagMockProvider struct {
	name    string
	handler http.HandlerFunc
	imgURL  string
	hits    *atomic.Int32
}

func (p *diagMockProvider) Name() string { return p.name }

func (p *diagMockProvider) Search(ctx context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
	if p.hits != nil {
		p.hits.Add(1)
	}
	if p.handler != nil {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, p.imgURL+"/search?q="+q.Number, nil).WithContext(ctx)
		p.handler(rec, req)
	}
	return []metadata.SearchCandidate{{
		ID:       "ssis001",
		Number:   "SSIS-001",
		Title:    "Sample",
		Provider: p.name,
		ThumbURL: p.imgURL + "/v1/images/thumb/FANZA/ssis001",
	}}, nil
}

func (p *diagMockProvider) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	if p.hits != nil {
		p.hits.Add(1)
	}
	return &metadata.Movie{
		ID:       id,
		Number:   "SSIS-001",
		Title:    "Sample",
		Provider: p.name,
		ThumbURL: p.imgURL + "/v1/images/thumb/FANZA/" + id,
	}, nil
}

func setupDiagTestEnv(t *testing.T, st *countingDiagStorage, imgHandler http.HandlerFunc) (*testEnv, *atomic.Int32) {
	t.Helper()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatalf("db.Open error = %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	if imgHandler == nil {
		imgHandler = http.NotFound
	}
	imgSrv := httptest.NewServer(imgHandler)
	t.Cleanup(imgSrv.Close)

	var scraperHits atomic.Int32
	prov := &diagMockProvider{name: "FANZA", handler: imgHandler, imgURL: imgSrv.URL, hits: &scraperHits}
	scraperFactory := func(cfg config.AppConfig) (*scraper.Engine, error) {
		se, err := scraper.New(scraper.Config{
			TimeoutSec:             2,
			ProviderPriority:       []string{"FANZA"},
			AllowPrivateImageHosts: true,
		})
		if err != nil {
			return nil, err
		}
		se.Register(prov)
		return se, nil
	}

	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return st, nil }),
		engine.WithScraperFactory(scraperFactory),
		engine.WithNowFunc(func() time.Time { return time.Unix(1700000000, 0) }),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithScraperFactory(scraperFactory))
	if err != nil {
		t.Fatalf("NewServer error = %v", err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	return &testEnv{
		db:     database,
		ms:     st.apiMockStorage,
		imgSrv: imgSrv,
		srv:    srv,
		httpTS: ts,
		client: &http.Client{Jar: jar, Timeout: 5 * time.Second},
	}, &scraperHits
}

func TestDiagnosticsCacheLifecycleAndZeroProbe(t *testing.T) {
	st := &countingDiagStorage{apiMockStorage: newAPIMockStorage()}
	var embyHits atomic.Int32

	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		embyHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ServerName":"MockEmby","Version":"4.8.0"}`))
	}))
	t.Cleanup(embySrv.Close)

	env, scraperHits := setupDiagTestEnv(t, st, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	// Auth guard on GET /api/diagnostics
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/diagnostics", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/diagnostics status = %d, want 401", resp.StatusCode)
	}

	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"scraper": map[string]any{
			"enabled": true,
			"providers": map[string]any{
				"FANZA": map[string]any{"enabled": true},
			},
		},
		"emby": map[string]any{"enabled": true, "base_url": embySrv.URL, "api_key": "emby-key"},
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
	if st.testCalls.Load() != 0 || scraperHits.Load() != 0 || embyHits.Load() != 0 {
		t.Fatalf("GET /api/diagnostics must not probe externally: storage=%d scraper=%d emby=%d",
			st.testCalls.Load(), scraperHits.Load(), embyHits.Load())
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
	if st.testCalls.Load() != 1 || embyHits.Load() != 1 || scraperHits.Load() == 0 {
		t.Fatalf("expected 1 live probe run: storage=%d scraper=%d emby=%d",
			st.testCalls.Load(), scraperHits.Load(), embyHits.Load())
	}
	scrSnapshot := scraperHits.Load()

	// 3. GET /api/diagnostics hits cache with zero probes
	resp, raw = env.doJSON(t, http.MethodGet, "/api/diagnostics", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/diagnostics cached status = %d", resp.StatusCode)
	}
	_ = json.Unmarshal(raw, &d)
	if !d.Cached || d.Stale || d.CheckedAt <= 0 || !d.Storage.OK {
		t.Fatalf("expected fresh cached GET response: %+v", d)
	}
	if st.testCalls.Load() != 1 || scraperHits.Load() != scrSnapshot || embyHits.Load() != 1 {
		t.Fatalf("cached GET must not probe: storage=%d scraper=%d emby=%d", st.testCalls.Load(), scraperHits.Load(), embyHits.Load())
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
	if st.testCalls.Load() != 1 || scraperHits.Load() != scrSnapshot || embyHits.Load() != 1 {
		t.Fatalf("cached POST must not probe: storage=%d scraper=%d emby=%d", st.testCalls.Load(), scraperHits.Load(), embyHits.Load())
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

	// 10. Single-flight isolates probe_scraper=false vs probe_scraper=true, and first caller cancellation does not abort waiters.
	st.testDelay = 120 * time.Millisecond
	if resp, _ := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"engine": map[string]any{"diagnostics_cache_min": 30},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config reset cache status = %d", resp.StatusCode)
	}

	cancelCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	cancelReq, _ := http.NewRequestWithContext(cancelCtx, http.MethodPost, env.httpTS.URL+"/api/diagnostics/check", strings.NewReader(`{"probe_scraper":false}`))
	cancelReq.Header.Set("Content-Type", "application/json")

	var wgIsolate sync.WaitGroup
	var followerCode atomic.Int32
	var probeTrueCode atomic.Int32
	var probeTrueCount atomic.Int32

	wgIsolate.Add(3)
	go func() {
		defer wgIsolate.Done()
		if r, err := env.client.Do(cancelReq); err == nil {
			r.Body.Close()
		}
	}()
	time.Sleep(5 * time.Millisecond)
	go func() {
		defer wgIsolate.Done()
		r, _ := env.doJSON(t, http.MethodPost, "/api/diagnostics/check", map[string]any{"probe_scraper": false})
		followerCode.Store(int32(r.StatusCode))
	}()
	go func() {
		defer wgIsolate.Done()
		r, raw := env.doJSON(t, http.MethodPost, "/api/diagnostics/check", map[string]any{"probe_scraper": true})
		probeTrueCode.Store(int32(r.StatusCode))
		var respObj diagnosticsResponse
		if json.Unmarshal(raw, &respObj) == nil {
			probeTrueCount.Store(int32(len(respObj.ScraperProviders)))
		}
	}()
	wgIsolate.Wait()

	if followerCode.Load() != http.StatusOK {
		t.Fatalf("concurrent waiter after first-caller cancel got %d, want 200", followerCode.Load())
	}
	if probeTrueCode.Load() != http.StatusOK || probeTrueCount.Load() == 0 {
		t.Fatalf("concurrent probe_scraper=true failed to run isolated flight: code=%d providers=%d", probeTrueCode.Load(), probeTrueCount.Load())
	}
}

func TestScraperImageCacheCoalescingAndTimeoutIsolation(t *testing.T) {
	var (
		mu   sync.Mutex
		hits = map[string]int{}
	)
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/v1/images/thumb/FANZA/fast":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xD9})
		case "/v1/images/thumb/FANZA/coalesce":
			time.Sleep(40 * time.Millisecond)
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xE0})
		case "/v1/images/thumb/FANZA/slow":
			time.Sleep(1500 * time.Millisecond)
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xD9})
		case "/v1/images/thumb/FANZA/healthy":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xE1})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(imgSrv.Close)

	st := &countingDiagStorage{apiMockStorage: newAPIMockStorage()}
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatalf("db.Open error = %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	prov := &diagMockProvider{name: "FANZA", imgURL: imgSrv.URL}
	scraperFactory := func(cfg config.AppConfig) (*scraper.Engine, error) {
		se, err := scraper.New(scraper.Config{
			TimeoutSec:             1,
			ProviderPriority:       []string{"FANZA"},
			AllowPrivateImageHosts: true,
			HTTPClient:             &http.Client{Timeout: 300 * time.Millisecond},
		})
		if err != nil {
			return nil, err
		}
		se.Register(prov)
		return se, nil
	}
	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return st, nil }),
		engine.WithScraperFactory(scraperFactory),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithScraperFactory(scraperFactory))
	if err != nil {
		t.Fatalf("NewServer error = %v", err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	env := &testEnv{
		db:     database,
		ms:     st.apiMockStorage,
		imgSrv: imgSrv,
		srv:    srv,
		httpTS: ts,
		client: &http.Client{Jar: jar, Timeout: 5 * time.Second},
	}
	env.login(t, "secret")
	if resp, _ := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"scraper": map[string]any{"enabled": true},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config status = %d", resp.StatusCode)
	}

	// 1. Sequential cache hit
	for i := range 2 {
		resp, body := env.doJSON(t, http.MethodGet, "/api/scraper/image?kind=thumb&provider=FANZA&id=fast", nil)
		if resp.StatusCode != http.StatusOK || len(body) != 4 {
			t.Fatalf("try %d failed: status=%d len=%d", i+1, resp.StatusCode, len(body))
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
			r, b := env.doJSON(t, http.MethodGet, "/api/scraper/image?kind=thumb&provider=FANZA&id=coalesce", nil)
			if r.StatusCode != http.StatusOK || len(b) != 4 {
				t.Errorf("concurrent image fetch status=%d len=%d", r.StatusCode, len(b))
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

	// 3. Healthy image succeeds even if another URL failed/not-found, and failed URL is negative-cached.
	missingURL := "/api/scraper/image?url=" + strings.ReplaceAll(imgSrv.URL+"/v1/images/thumb/FANZA/missing", " ", "")
	resp, _ := env.doJSON(t, http.MethodGet, missingURL, nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("missing image status = %d, want 502", resp.StatusCode)
	}
	resp, _ = env.doJSON(t, http.MethodGet, missingURL, nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("negative-cached missing image status = %d, want 502", resp.StatusCode)
	}
	mu.Lock()
	missingHits := hits["/v1/images/thumb/FANZA/missing"]
	mu.Unlock()
	if missingHits != 1 {
		t.Fatalf("expected failed image to be negative-cached (hits=%d, want 1)", missingHits)
	}
	resp, body := env.doJSON(t, http.MethodGet, "/api/scraper/image?kind=thumb&provider=FANZA&id=healthy", nil)
	if resp.StatusCode != http.StatusOK || len(body) != 4 {
		t.Fatalf("healthy image failed: status=%d len=%d", resp.StatusCode, len(body))
	}

	// 4. Scraper config update clears both positive and negative image caches
	if resp, _ := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"scraper": map[string]any{"timeout_sec": 30},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config scraper status = %d", resp.StatusCode)
	}
	resp, _ = env.doJSON(t, http.MethodGet, missingURL, nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("re-fetch missing after cache invalidation status = %d, want 502", resp.StatusCode)
	}
	mu.Lock()
	missingHitsAfter := hits["/v1/images/thumb/FANZA/missing"]
	mu.Unlock()
	if missingHitsAfter != 2 {
		t.Fatalf("expected negative cache cleared on Scraper config update (hits=%d, want 2)", missingHitsAfter)
	}
	resp, _ = env.doJSON(t, http.MethodGet, "/api/scraper/image?kind=thumb&provider=FANZA&id=fast", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-fetch after cache invalidation status = %d", resp.StatusCode)
	}
	mu.Lock()
	fastHitsAfter := hits["/v1/images/thumb/FANZA/fast"]
	mu.Unlock()
	if fastHitsAfter != 2 {
		t.Fatalf("expected cache cleared on Scraper config update (hits=%d, want 2)", fastHitsAfter)
	}

	// 5. Bounded LRU eviction (>128 items)
	env.srv.scraperImgMu.Lock()
	for i := range 140 {
		env.srv.storeScraperImageCacheLocked("k-"+string(rune('A'+i/26))+string(rune('a'+i%26)), []byte("img"), "image/jpeg")
	}
	cacheCount := len(env.srv.scraperImgCache)
	env.srv.scraperImgMu.Unlock()
	if cacheCount > scraperImgCacheMaxItems {
		t.Fatalf("cache len = %d, exceeded max %d", cacheCount, scraperImgCacheMaxItems)
	}
}
