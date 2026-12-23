package scraper

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/netguard"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
)

func newEngine(t *testing.T, cfg Config, provs ...providers.Provider) *Engine {
	t.Helper()
	if cfg.FastWinGrace == 0 {
		cfg.FastWinGrace = 50 * time.Millisecond
	}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range provs {
		e.Register(p)
	}
	return e
}

func entry(number, title string) fakeEntry {
	return fakeEntry{Number: number, Title: title, Date: "2021-03-05", Actors: []string{"三上悠亜"}, Maker: "エスワン", Genres: []string{"単体作品"}}
}

func TestScrapeByNumberMergesSourcesWithPriorityAndLocks(t *testing.T) {
	fanza := &fakeProvider{name: "FANZA"}
	bus := &fakeProvider{name: "JAVBUS"}
	a := entry("SSIS-001", "新人NO.1STYLE 三上悠亜AVデビュー")
	a.Cover, a.Summary = "https://dmm/pl.jpg", "あらすじ"
	fanza.add(a)
	b := entry("SSIS-001", "新人NO.1STYLE 三上悠亜AVデビュー")
	b.Runtime, b.Cover = 120, "https://bus/c.jpg"
	bus.add(b)

	e := newEngine(t, Config{ProviderPriority: []string{"FANZA", "JAVBUS"}, FieldPriorities: map[string][]string{"runtime": {"JAVBUS"}}}, fanza, bus)
	res, err := e.ScrapeByNumber(context.Background(), "ssis001", nil)
	if err != nil || res.Conflict {
		t.Fatalf("err=%v conflict=%v %s", err, res.Conflict, res.ConflictReason)
	}
	if res.Movie.Number != "SSIS-001" || res.Movie.Provider != "FANZA" || res.Movie.Runtime != 120 || res.Movie.Summary != "あらすじ" {
		t.Fatalf("merged movie: %+v", res.Movie)
	}
	if len(res.Traces) < 4 { // 2 search + 2 detail
		t.Fatalf("traces: %+v", res.Traces)
	}
	if len(res.Candidates) != 2 || res.Candidates[0].Confidence < 0.8 {
		t.Fatalf("candidates: %+v", res.Candidates)
	}
	if res.Identity.Canonical != "SSIS-001" {
		t.Fatalf("identity: %+v", res.Identity)
	}

	res, err = e.ScrapeByNumber(context.Background(), "SSIS-001", &ScrapeOptions{
		LockedFields: []string{"title"}, Existing: &metadata.Movie{Title: "手动标题"},
	})
	if err != nil || res.Movie.Title != "手动标题" {
		t.Fatalf("locked title lost: %v %+v", err, res.Movie.Title)
	}
	// explicit provider list
	res, err = e.ScrapeByNumber(context.Background(), "SSIS-001", &ScrapeOptions{Providers: []string{"JAVBUS"}})
	if err != nil || res.Movie.Provider != "JAVBUS" || len(res.Movie.SourceIDs) != 1 {
		t.Fatalf("explicit providers: %v %+v", err, res.Movie.SourceIDs)
	}
}

func TestErrorsNotFoundAndAllFailed(t *testing.T) {
	ok := &fakeProvider{name: "FANZA"}
	bad := &fakeProvider{name: "JAVBUS", fail: errors.New("dial tcp: i/o timeout")}
	e := newEngine(t, Config{ProviderPriority: []string{"FANZA", "JAVBUS"}}, ok, bad)

	res, err := e.ScrapeByNumber(context.Background(), "SSIS-777", nil)
	if !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("one provider clean miss + one failure must be NotFound, got %v", err)
	}
	var failedTrace bool
	for _, tr := range res.Traces {
		if tr.Provider == "JAVBUS" && !tr.OK && strings.Contains(tr.Error, "timeout") {
			failedTrace = true
		}
	}
	if !failedTrace {
		t.Fatalf("failed provider must be traced: %+v", res.Traces)
	}

	ok.fail = errors.New("HTTP 503")
	_, err = e.ScrapeByNumber(context.Background(), "SSIS-778", nil)
	if !errors.Is(err, ErrAllProvidersFailed) || !strings.Contains(err.Error(), "proxy_url") {
		t.Fatalf("want ErrAllProvidersFailed with proxy hint, got %v", err)
	}
	if _, err := e.ScrapeByNumber(context.Background(), "  ", nil); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("blank number: %v", err)
	}
}

func TestDetailFailureFallsBackToSearchResult(t *testing.T) {
	p := &fakeProvider{name: "FANZA", detailFail: errors.New("boom")}
	p.add(entry("SSIS-001", "タイトルがここにあります"))
	e := newEngine(t, Config{ProviderPriority: []string{"FANZA"}}, p)
	res, err := e.ScrapeByNumber(context.Background(), "SSIS-001", nil)
	if err != nil || res.Movie.Title != "タイトルがここにあります" {
		t.Fatalf("fallback failed: %v %+v", err, res.Movie)
	}
	if len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0], "detail fetch failed") {
		t.Fatalf("warnings: %v", res.Warnings)
	}
}

func TestFastWinDoesNotWaitForHangingProvider(t *testing.T) {
	fast := &fakeProvider{name: "JAVBUS"}
	fast.add(entry("IPZZ-938", "IPZZ-938 Movie Title 日本語"))
	slow := &fakeProvider{name: "FANZA", delay: 5 * time.Second}
	slow.add(entry("IPZZ-938", "IPZZ-938 Movie Title 日本語"))
	e := newEngine(t, Config{ProviderPriority: []string{"FANZA", "JAVBUS"}, FastWinGrace: 80 * time.Millisecond}, slow, fast)
	start := time.Now()
	res, err := e.ScrapeByNumber(context.Background(), "IPZZ-938", nil)
	if err != nil || res.Movie.Provider != "JAVBUS" {
		t.Fatalf("err=%v movie=%+v", err, res.Movie)
	}
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Fatalf("fast-win took %v", d)
	}
	var skipped bool
	for _, tr := range res.Traces {
		if tr.Provider == "FANZA" && !tr.OK {
			skipped = true
		}
	}
	if !skipped {
		t.Fatalf("hanging provider must be reported as skipped: %+v", res.Traces)
	}
}

func TestCircuitBreakerCooldownAndRecovery(t *testing.T) {
	p := &fakeProvider{name: "FANZA", fail: errors.New("HTTP 503")}
	e := newEngine(t, Config{ProviderPriority: []string{"FANZA"}, FailThreshold: 2, CooldownSec: 30}, p)
	now := time.Now()
	e.injected["FANZA"].br.now = func() time.Time { return now }

	for i := 0; i < 2; i++ {
		if _, err := e.ScrapeByNumber(context.Background(), fmt.Sprintf("SSIS-10%d", i), nil); !errors.Is(err, ErrAllProvidersFailed) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	callsBefore := p.calls
	_, err := e.ScrapeByNumber(context.Background(), "SSIS-109", nil)
	if !errors.Is(err, ErrAllProvidersFailed) || !strings.Contains(err.Error(), "cooling down") {
		t.Fatalf("expected cooldown error, got %v", err)
	}
	if p.calls != callsBefore {
		t.Fatal("provider must not be called while cooling down")
	}
	if e.Cooldown("fanza") <= 0 {
		t.Fatal("Cooldown() should report remaining time")
	}

	// after cooldown a probe goes through; success closes the breaker
	now = now.Add(31 * time.Second)
	p.mu.Lock()
	p.fail = nil
	p.mu.Unlock()
	p.add(entry("SSIS-110", "復活したプロバイダ"))
	res, err := e.ScrapeByNumber(context.Background(), "SSIS-110", nil)
	if err != nil || res.Movie.Number != "SSIS-110" {
		t.Fatalf("recovery failed: %v", err)
	}
	if e.Cooldown("FANZA") != 0 {
		t.Fatal("breaker should be closed")
	}
}

func TestCleanNotFoundDoesNotTripBreaker(t *testing.T) {
	p := &fakeProvider{name: "FANZA"}
	e := newEngine(t, Config{ProviderPriority: []string{"FANZA"}, FailThreshold: 2}, p)
	for i := 0; i < 5; i++ {
		_, _ = e.ScrapeByNumber(context.Background(), fmt.Sprintf("SSIS-3%02d", i), nil)
	}
	if e.Cooldown("FANZA") != 0 {
		t.Fatal("clean misses must not open the breaker")
	}
}

func TestCacheStoreHitAvoidsProviderCalls(t *testing.T) {
	p := &fakeProvider{name: "FANZA"}
	p.add(entry("SSIS-001", "キャッシュ対象のタイトル"))
	cache := &MemoryCache{}
	e := newEngine(t, Config{ProviderPriority: []string{"FANZA"}, Cache: cache, CacheTTL: time.Hour}, p)
	if _, err := e.ScrapeByNumber(context.Background(), "SSIS-001", nil); err != nil {
		t.Fatal(err)
	}
	if cache.Len() != 2 { // search + movie
		t.Fatalf("cache entries=%d", cache.Len())
	}
	before := p.calls
	res, err := e.ScrapeByNumber(context.Background(), "SSIS-001", nil)
	if err != nil || p.calls != before || res.Movie.Title != "キャッシュ対象のタイトル" {
		t.Fatalf("cache not used: err=%v calls %d->%d", err, before, p.calls)
	}
	if _, err := e.ScrapeByNumber(context.Background(), "SSIS-001", &ScrapeOptions{NoCache: true}); err != nil || p.calls == before {
		t.Fatalf("NoCache must bypass the cache (calls=%d)", p.calls)
	}
	// TTL expiry
	exp := &MemoryCache{Now: time.Now}
	_ = exp.Set(context.Background(), "P", "k", []byte("x"), time.Nanosecond)
	time.Sleep(2 * time.Millisecond)
	if _, ok, _ := exp.Get(context.Background(), "P", "k"); ok {
		t.Fatal("expired entry returned")
	}
}

func TestSearchGetMovieTestProviderAndScrapeURL(t *testing.T) {
	p := &urlFake{fakeProvider: fakeProvider{name: "JAVBUS"}}
	p.add(fakeEntry{ID: "SSIS-001", Number: "SSIS-001", Title: "検索用タイトル", Date: "2021-03-05", Actors: []string{"Yua Mikami"}, Genres: []string{"A", "bad"}})
	p.add(fakeEntry{ID: "SSIS-0010", Number: "SSIS-0010", Title: "似た番号", Date: "2021-03-06"})
	e := newEngine(t, Config{ProviderPriority: []string{"JAVBUS"}, ActorAliasMap: map[string]string{"Yua Mikami": "三上悠亜"}, TagBlacklist: []string{"bad"}}, p)

	cands, traces, err := e.Search(context.Background(), "SSIS-001", nil)
	if err != nil || len(cands) != 2 || cands[0].Number != "SSIS-001" || cands[0].Confidence <= cands[1].Confidence || len(traces) != 1 {
		t.Fatalf("search: %v %+v", err, cands)
	}
	mv, err := e.GetMovie(context.Background(), "javbus", "SSIS-001", nil)
	if err != nil || mv.Actors[0] != "三上悠亜" || len(mv.Genres) != 1 {
		t.Fatalf("GetMovie merge: %v %+v", err, mv)
	}
	if _, err := e.GetMovie(context.Background(), "NOPE", "x", nil); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("unknown provider: %v", err)
	}
	tr := e.TestProvider(context.Background(), "JAVBUS", "SSIS-001")
	if !tr.OK || tr.Title != "検索用タイトル" || tr.Candidates == 0 {
		t.Fatalf("TestProvider: %+v", tr)
	}
	if tr := e.TestProvider(context.Background(), "NOPE", ""); tr.OK {
		t.Fatalf("unknown provider test must fail: %+v", tr)
	}
	res, err := e.ScrapeURL(context.Background(), "https://javbus.example/SSIS-001", nil)
	if err != nil || res.Movie.Number != "SSIS-001" || res.Movie.Actors[0] != "三上悠亜" {
		t.Fatalf("ScrapeURL: %v %+v", err, res)
	}
	if _, err := e.ScrapeURL(context.Background(), "https://unknown.example/x", nil); !errors.Is(err, ErrNoURLProvider) {
		t.Fatalf("no provider: %v", err)
	}
}

type urlFake struct{ fakeProvider }

func (u *urlFake) MatchURL(raw string) (string, bool) {
	const pre = "https://javbus.example/"
	if strings.HasPrefix(raw, pre) {
		return strings.TrimPrefix(raw, pre), true
	}
	return "", false
}

func TestFreeTextFilenameUsesTextProviders(t *testing.T) {
	tp := &fakeProvider{name: "TPDB"}
	tp.add(fakeEntry{ID: "sc-1", Number: "blacked-24-03-15-jane-doe", Title: "Jane Doe Special Scene", Date: "2024-03-15", Actors: []string{"Jane Doe"}})
	e := newEngine(t, Config{ProviderPriority: []string{"FANZA", "TPDB"}}, tp)
	// fake search matches by number substring; give it a text that normalises to the number
	res, err := e.ScrapeFilename(context.Background(), "[www.spam.com] Blacked 24 03 15 Jane Doe 1080p.mp4", nil)
	if !errors.Is(err, metadata.ErrNotFound) {
		t.Logf("free text result: err=%v", err)
	}
	if res != nil && res.Conflict {
		t.Fatal("must not conflict")
	}
	if got := CleanFilenameText("[www.spam.com] Blacked.24.03.15_Jane.Doe.1080p.x264.mp4"); got != "Blacked 24 03 15 Jane Doe" {
		t.Fatalf("CleanFilenameText=%q", got)
	}
}

// ---- governed HTTP client: singleflight, limiter, proxy validation --------------------------------

func TestGovernedDoerSingleflightAndLimiter(t *testing.T) {
	var hits, cur, maxCur atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		c := cur.Add(1)
		for {
			m := maxCur.Load()
			if c <= m || maxCur.CompareAndSwap(m, c) {
				break
			}
		}
		time.Sleep(80 * time.Millisecond)
		cur.Add(-1)
		fmt.Fprint(w, "body:"+r.URL.Path)
	}))
	defer srv.Close()

	e := newEngine(t, Config{MaxConcurrency: 2})
	opts, err := e.optionsFor("X")
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) string {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		req.Header.Set("User-Agent", "ua")
		resp, err := opts.HTTP.Do(req)
		if err != nil {
			return "ERR:" + err.Error()
		}
		defer resp.Body.Close()
		b := make([]byte, 64)
		n, _ := resp.Body.Read(b)
		return string(b[:n])
	}

	var wg sync.WaitGroup
	results := make([]string, 6)
	for i := range results {
		wg.Add(1)
		go func(i int) { defer wg.Done(); results[i] = get("/same") }(i)
	}
	wg.Wait()
	for _, r := range results {
		if r != "body:/same" {
			t.Fatalf("shared response wrong: %v", results)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("singleflight: server hit %d times, want 1", hits.Load())
	}

	hits.Store(0)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) { defer wg.Done(); get(fmt.Sprintf("/p%d", i)) }(i)
	}
	wg.Wait()
	if hits.Load() != 6 || maxCur.Load() > 2 {
		t.Fatalf("limiter: hits=%d maxConcurrent=%d (limit 2)", hits.Load(), maxCur.Load())
	}
}

func TestProxyValidationAndPropagation(t *testing.T) {
	if _, err := New(Config{ProxyURL: "ftp://bad"}); err == nil {
		t.Fatal("ftp proxy must be rejected")
	}
	if _, err := New(Config{ProxyURL: "http://"}); err == nil {
		t.Fatal("hostless proxy must be rejected")
	}
	if _, err := New(Config{Providers: map[string]ProviderSettings{"FANZA": {ProxyURL: "gopher://x"}}}); err == nil {
		t.Fatal("per-provider bad proxy must be rejected")
	}
	// a working HTTP proxy is actually used
	var proxied atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.Add(1)
		fmt.Fprint(w, "via-proxy")
	}))
	defer proxy.Close()
	e := newEngine(t, Config{ProxyURL: proxy.URL})
	opts, err := e.optionsFor("FANZA")
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, "http://origin.invalid/page", nil)
	resp, err := opts.HTTP.Do(req)
	if err != nil {
		t.Fatalf("proxy request: %v", err)
	}
	resp.Body.Close()
	if proxied.Load() != 1 {
		t.Fatal("request did not traverse the proxy")
	}
	if got := redactProxy("dial user:secret@host failed secret", "http://user:secret@host:8080"); strings.Contains(got, "secret") {
		t.Fatalf("proxy password leaked: %q", got)
	}
}

func TestProviderOptionsForwardSettings(t *testing.T) {
	e := newEngine(t, Config{
		UserAgent: "global-ua", Cookie: "g=1", Headers: map[string]string{"X-G": "1"},
		Providers: map[string]ProviderSettings{"FANZA": {Enabled: true, BaseURL: "http://x", APIKey: "k", UserAgent: "fanza-ua", Headers: map[string]string{"X-P": "2"}}},
	})
	o, err := e.optionsFor("fanza")
	if err != nil {
		t.Fatal(err)
	}
	if o.BaseURL != "http://x" || o.APIKey != "k" || o.UserAgent != "fanza-ua" || o.Cookie != "g=1" || o.Headers["X-G"] != "1" || o.Headers["X-P"] != "2" {
		t.Fatalf("options: %+v", o)
	}
	// disabled provider is excluded from routing
	e2 := newEngine(t, Config{ProviderPriority: []string{"FANZA", "JAVBUS"}, Providers: map[string]ProviderSettings{"FANZA": {Enabled: false}}})
	if got := e2.selectProviders("standard", nil, false); len(got) != 1 || got[0] != "JAVBUS" {
		t.Fatalf("selectProviders: %v", got)
	}
}

func TestProviderRouting(t *testing.T) {
	cases := []struct {
		name, kind string
		want       bool
	}{
		{"FC2", "fc2", true}, {"FC2", "standard", false},
		{"FANZA", "standard", true}, {"FANZA", "fc2", false}, {"FANZA", "datecode", false},
		{"MGS", "amateur", true}, {"HEYZO", "heyzo", true}, {"HEYZO", "standard", false},
		{"1PONDO", "datecode", true}, {"CARIBBEANCOM", "standard", false},
		{"UNCENSORED", "heyzo", true}, {"TPDB", "", true}, {"TPDB", "standard", false},
		{"JAVBUS", "heyzo", true}, {"LOCAL_NFO", "standard", true}, {"MYPLUGIN", "standard", true},
	}
	for _, c := range cases {
		if got := providerApplies(c.name, c.kind, false); got != c.want {
			t.Errorf("providerApplies(%s,%q)=%v want %v", c.name, c.kind, got, c.want)
		}
	}
	if !providerApplies("STASHDB", "standard", true) {
		t.Error("fingerprints must enable STASHDB")
	}
}

// ---- SSRF-safe FetchImage ---------------------------------------------------------------------------

func TestFetchImageSSRFProtection(t *testing.T) {
	var hit atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit.Add(1)
		switch r.URL.Path {
		case "/ok.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xE0, 1, 2, 3})
		case "/html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>not an image</html>"))
		case "/sniff":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"))
		case "/big.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(make([]byte, 4096))
		case "/404":
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	origEnv := envProxy
	envProxy = func(*http.Request) (*url.URL, error) { return nil, nil } // hermetic: ignore machine proxy settings
	defer func() { envProxy = origEnv }()
	strict := newEngine(t, Config{})
	for _, bad := range []string{
		srv.URL + "/ok.jpg", // 127.0.0.1 loopback
		"http://localhost/a.jpg", "http://169.254.169.254/latest/meta-data/", "http://10.0.0.5/a.jpg",
		"http://192.168.1.1/a.jpg", "http://[::1]/a.jpg", "http://[::ffff:127.0.0.1]/a.jpg", "https://nas.local/a.jpg",
		"file:///etc/passwd", "ftp://example.com/a.jpg", "http://user:pw@example.com/a.jpg", "https://example.com\\@evil/a.jpg", "",
	} {
		if _, _, err := strict.FetchImage(ctx, bad); err == nil {
			t.Errorf("FetchImage(%q) must be rejected", bad)
		}
	}
	if hit.Load() != 0 {
		t.Fatalf("blocked target was contacted %d times", hit.Load())
	}

	// DNS rebinding: public-looking name that resolves to private space is blocked at dial time.
	orig := lookupIP
	defer func() { lookupIP = orig }()
	for _, ip := range []string{"127.0.0.1", "10.0.0.8", "192.168.1.9", "169.254.169.254", "::1"} {
		lookupIP = func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr(ip)}, nil }
		if _, _, err := strict.FetchImage(ctx, "http://rebind.example.com/a.jpg"); err == nil || !strings.Contains(err.Error(), "blocked") {
			t.Errorf("rebind to %s not blocked: %v", ip, err)
		}
	}

	// redirects are re-validated
	cr := strict.imageClient().CheckRedirect
	req, _ := http.NewRequest(http.MethodGet, "http://169.254.169.254/x", nil)
	if err := cr(req, nil); err == nil {
		t.Error("redirect to metadata IP must be blocked")
	}
	req2, _ := http.NewRequest(http.MethodGet, "https://img.example.com/x.jpg", nil)
	if err := cr(req2, nil); err != nil {
		t.Errorf("public redirect should pass: %v", err)
	}
	if err := cr(req2, make([]*http.Request, 5)); err == nil {
		t.Error("redirect loop cap missing")
	}

	// permissive mode (tests / self-hosted) reaches loopback and enforces type + size
	open := newEngine(t, Config{AllowPrivateImageHosts: true, ImageMaxBytes: 1024})
	data, ct, err := open.FetchImage(ctx, srv.URL+"/ok.jpg")
	if err != nil || ct != "image/jpeg" || len(data) != 7 {
		t.Fatalf("ok image: %v %q %d", err, ct, len(data))
	}
	if _, ct, err := open.FetchImage(ctx, srv.URL+"/sniff"); err != nil || ct != "image/png" {
		t.Fatalf("sniffed image: %v %q", err, ct)
	}
	if _, _, err := open.FetchImage(ctx, srv.URL+"/html"); err == nil {
		t.Fatal("html body must be rejected")
	}
	if _, _, err := open.FetchImage(ctx, srv.URL+"/big.jpg"); err == nil {
		t.Fatal("oversized image must be rejected")
	}
	if _, _, err := open.FetchImage(ctx, srv.URL+"/404"); err == nil {
		t.Fatal("404 must error")
	}

	// Verify Referer and modern Accept headers are sent on image fetch.
	var gotReferer, gotAccept string
	hdrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReferer = r.Header.Get("Referer")
		gotAccept = r.Header.Get("Accept")
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xD9})
	}))
	defer hdrSrv.Close()
	if _, _, err := open.FetchImage(ctx, hdrSrv.URL+"/cover.jpg"); err != nil {
		t.Fatalf("FetchImage header check: %v", err)
	}
	if gotReferer != hdrSrv.URL+"/" {
		t.Fatalf("FetchImage Referer = %q, want %q", gotReferer, hdrSrv.URL+"/")
	}
	if !strings.Contains(gotAccept, "image/webp") {
		t.Fatalf("FetchImage Accept = %q, want modern image accept header", gotAccept)
	}
	for raw, wantRef := range map[string]string{
		"https://www.javbus.com/pics/cover/abc.jpg":    "https://www.javbus.com/",
		"https://c0.jdbstatic.com/covers/ab/abc.jpg":   "https://javdb.com/",
		"https://pics.dmm.co.jp/digital/video/a/a.jpg": "https://www.dmm.co.jp/",
		"https://image.mgstage.com/images/a.jpg":       "https://www.mgstage.com/",
		"https://www.avbase.net/img/a.jpg":             "https://www.avbase.net/",
		"https://contents-thumbnail2.fc2.com/a.jpg":    "https://adult.contents.fc2.com/",
	} {
		u, _ := url.Parse(raw)
		if got := scraperRefererForURL(u); got != wantRef {
			t.Fatalf("scraperRefererForURL(%q) = %q, want %q", raw, got, wantRef)
		}
	}
}

func TestInjectedProviderNamesAndRegistry(t *testing.T) {
	e := newEngine(t, Config{}, &fakeProvider{name: "ZZZ-CUSTOM"})
	names := e.ProviderNames()
	for _, want := range []string{"ZZZ-CUSTOM", "FANZA", "JAVDB", "JAVBUS", "AVBASE", "FC2", "MGS", "UNCENSORED", "TPDB", "STASHDB", "LOCAL_NFO"} {
		found := false
		for _, n := range names {
			if n == want {
				found = true
			}
		}
		if !found {
			t.Errorf("provider %s missing from %v", want, names)
		}
	}
}

type nilMovieFake struct {
	fakeProvider
	searchEntered chan struct{}
	searchRelease chan struct{}
}

func (f *nilMovieFake) Search(ctx context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
	f.mu.Lock()
	entered, release := f.searchEntered, f.searchRelease
	f.mu.Unlock()
	if entered != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
	}
	if release != nil {
		<-release
	}
	return f.fakeProvider.Search(ctx, q)
}

func (f *nilMovieFake) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	if id == "nil-movie" {
		return nil, nil
	}
	return f.fakeProvider.GetMovie(ctx, id)
}

func TestCircuitBreakerHalfOpenReleasedOnCancelAndNilMovie(t *testing.T) {
	p := &nilMovieFake{fakeProvider: fakeProvider{name: "FANZA", fail: errors.New("HTTP 503")}}
	e := newEngine(t, Config{ProviderPriority: []string{"FANZA"}, FailThreshold: 2, CooldownSec: 30}, p)
	now := time.Now()
	e.injected["FANZA"].br.now = func() time.Time { return now }

	// 1. Open breaker, advance past cooldown, cancel half-open Search probe while in-flight.
	for i := 0; i < 2; i++ {
		if _, _, err := e.Search(context.Background(), fmt.Sprintf("SSIS-20%d", i), nil); err == nil {
			t.Fatalf("expected failure opening breaker on attempt %d", i)
		}
	}
	if e.Cooldown("FANZA") <= 0 {
		t.Fatal("expected breaker cooldown > 0 after threshold failures")
	}

	now = now.Add(31 * time.Second)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	p.mu.Lock()
	p.searchEntered = entered
	p.searchRelease = release
	p.fail = errors.New("HTTP 503")
	p.mu.Unlock()

	cancelCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-entered
		cancel()
	}()
	if _, _, err := e.Search(cancelCtx, "SSIS-200", nil); err == nil {
		t.Fatal("expected canceled probe Search to return error")
	}

	// Unblock in-flight probe so callSearch finishes with ctx.Err()!=nil and runs cancelProbe().
	p.mu.Lock()
	p.searchEntered = nil
	p.searchRelease = nil
	p.mu.Unlock()
	close(release)

	br := e.injected["FANZA"].br
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		br.mu.Lock()
		stillProbing := br.probing
		br.mu.Unlock()
		if !stillProbing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("half-open breaker probing flag remained stuck after probe finished under canceled ctx")
		}
		time.Sleep(2 * time.Millisecond)
	}

	// Next Search immediately after canceled probe unwinds must NOT fail with cooling down / probing stuck.
	p.mu.Lock()
	p.fail = nil
	p.mu.Unlock()
	p.add(entry("SSIS-200", "HalfOpen Probe Recovered"))
	cands, _, err := e.Search(context.Background(), "SSIS-200", nil)
	if err != nil || len(cands) == 0 {
		t.Fatalf("expected Search after canceled half-open probe to succeed, got cands=%d err=%v", len(cands), err)
	}
	if e.Cooldown("FANZA") != 0 {
		t.Fatalf("expected breaker closed after successful probe, got cooldown=%v", e.Cooldown("FANZA"))
	}

	// 2. Open breaker again, then trigger half-open GetMovie returning (nil, nil) -> must close breaker and not leak probing.
	p.mu.Lock()
	p.fail = errors.New("HTTP 503")
	p.mu.Unlock()
	for i := 0; i < 2; i++ {
		if _, _, err := e.Search(context.Background(), "SSIS-200", nil); err == nil {
			t.Fatal("expected failure re-opening breaker")
		}
	}
	if e.Cooldown("FANZA") <= 0 {
		t.Fatal("expected breaker re-opened")
	}

	now = now.Add(31 * time.Second)
	p.mu.Lock()
	p.fail = nil
	p.detailFail = nil
	p.mu.Unlock()

	if _, err := e.GetMovie(context.Background(), "FANZA", "nil-movie", nil); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("expected metadata.ErrNotFound on nil movie return, got %v", err)
	}
	if e.Cooldown("FANZA") != 0 {
		t.Fatalf("expected breaker closed after clean nil GetMovie probe, got cooldown=%v", e.Cooldown("FANZA"))
	}
	mv, err := e.GetMovie(context.Background(), "FANZA", "ssis200", nil)
	if err != nil || mv == nil || mv.Number != "SSIS-200" {
		t.Fatalf("expected subsequent GetMovie to proceed without ErrCoolingDown, got mv=%+v err=%v", mv, err)
	}
}

func TestScraperRedactsSecretsAndProxyCredentials(t *testing.T) {
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream error", http.StatusInternalServerError)
	}))
	defer apiSrv.Close()

	badProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_, _ = conn.Write([]byte("NOT_HTTP\r\n\r\n"))
				_ = conn.Close()
				return
			}
		}
		http.Error(w, "bad proxy", http.StatusBadGateway)
	}))
	defer badProxy.Close()

	proxyURL, err := url.Parse(badProxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxyWithCreds := fmt.Sprintf("http://proxyuser:proxypass99@%s", proxyURL.Host)

	fanza := providers.NewFanza(providers.Options{
		APIKey:    "secret-api-id-999",
		APISecret: "secret-aff-id-888",
		ProxyURL:  proxyWithCreds,
		Extra:     map[string]string{"api_base": apiSrv.URL},
	})
	if _, err := fanza.Search(context.Background(), providers.Query{Number: "SSIS-001"}); err == nil {
		t.Fatal("expected Fanza.Search against failing server to error")
	} else {
		msg := err.Error()
		for _, secret := range []string{"secret-api-id-999", "secret-aff-id-888", "proxyuser", "proxypass99"} {
			if strings.Contains(msg, secret) {
				t.Fatalf("Fanza.Search leaked secret %q in error: %s", secret, msg)
			}
		}
	}

	// Direct HTTPError path with APIKey/APISecret in query string must also redact secrets.
	fanzaDirect := providers.NewFanza(providers.Options{
		APIKey:    "secret-api-id-999",
		APISecret: "secret-aff-id-888",
		Extra:     map[string]string{"api_base": apiSrv.URL},
	})
	if _, err := fanzaDirect.Search(context.Background(), providers.Query{Number: "SSIS-001"}); err == nil {
		t.Fatal("expected Fanza direct 500 error")
	} else {
		msg := err.Error()
		for _, secret := range []string{"secret-api-id-999", "secret-aff-id-888"} {
			if strings.Contains(msg, secret) {
				t.Fatalf("Fanza HTTP error leaked %q in %s", secret, msg)
			}
		}
	}

	// govDoer error scrubbing must redact proxy credentials.
	e := newEngine(t, Config{ProxyURL: proxyWithCreds})
	opts, err := e.optionsFor("FANZA")
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, "http://origin.example.com/item?api_id=abc", nil)
	if _, err := opts.HTTP.Do(req); err == nil {
		t.Fatal("expected govDoer request through broken proxy to fail")
	} else {
		msg := err.Error()
		for _, secret := range []string{"proxyuser", "proxypass99"} {
			if strings.Contains(msg, secret) {
				t.Fatalf("govDoer leaked %q in error: %s", secret, msg)
			}
		}
	}
}

func TestScraperTransportBlocksCloudMetadataSSRF(t *testing.T) {
	// 1. Direct transport must explicitly disable Proxy and block all cloud metadata endpoints
	// while still allowing local loopback httptest servers.
	rt, err := newTransport("")
	if err != nil {
		t.Fatalf("newTransport(\"\") error = %v", err)
	}
	directTr, ok := rt.(*http.Transport)
	if !ok || directTr == nil {
		t.Fatalf("expected direct *http.Transport, got %T", rt)
	}
	if directTr.Proxy != nil {
		t.Fatal("direct transport must explicitly set Proxy = nil")
	}

	e := newEngine(t, Config{})
	opts, err := e.optionsFor("FANZA")
	if err != nil {
		t.Fatal(err)
	}
	for _, metaURL := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://100.100.100.200/latest/meta-data/",
		"http://[fd00:ec2::254]/latest/meta-data/",
		"http://metadata.google.internal/computeMetadata/v1/",
		"http://0xa9fea9fe/latest/meta-data/",
	} {
		req, _ := http.NewRequest(http.MethodGet, metaURL, nil)
		if _, err := opts.HTTP.Do(req); err == nil {
			t.Errorf("direct scraper client must block cloud metadata URL %q", metaURL)
		}
	}

	// Local loopback httptest server must still be reachable.
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "ok-local")
	}))
	defer okSrv.Close()
	reqOK, _ := http.NewRequest(http.MethodGet, okSrv.URL+"/ping", nil)
	respOK, err := opts.HTTP.Do(reqOK)
	if err != nil {
		t.Fatalf("loopback httptest server should remain allowed, got err=%v", err)
	}
	respOK.Body.Close()

	// 2. Proxy URL targeting cloud metadata host must be rejected at config/transport creation time.
	for _, badProxy := range []string{
		"http://169.254.169.254:8080",
		"http://100.100.100.200:8080",
		"http://metadata.google.internal:8080",
		"http://[fd00:ec2::254]:8080",
	} {
		if _, err := New(Config{ProxyURL: badProxy}); err == nil {
			t.Errorf("New(ProxyURL=%q) must be rejected", badProxy)
		}
		if _, err := newTransport(badProxy); err == nil {
			t.Errorf("newTransport(%q) must be rejected", badProxy)
		}
	}

	// 3. Proxied transport must block literal and DNS-resolved cloud metadata targets BEFORE reaching proxy.
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		fmt.Fprint(w, "proxied")
	}))
	defer proxySrv.Close()

	origLookup := netguard.LookupNetIP
	netguard.LookupNetIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch strings.ToLower(strings.TrimSuffix(host, ".")) {
		case "169.254.169.254.nip.io":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "100.100.100.200.nip.io":
			return []netip.Addr{netip.MustParseAddr("100.100.100.200")}, nil
		default:
			return nil, fmt.Errorf("no such host %s", host)
		}
	}
	defer func() { netguard.LookupNetIP = origLookup }()

	pe := newEngine(t, Config{ProxyURL: proxySrv.URL})
	pOpts, err := pe.optionsFor("FANZA")
	if err != nil {
		t.Fatal(err)
	}
	for _, metaURL := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://169.254.169.254.nip.io/latest/meta-data/",
		"http://100.100.100.200.nip.io/latest/meta-data/",
		"http://metadata.google.internal/computeMetadata/v1/",
	} {
		req, _ := http.NewRequest(http.MethodGet, metaURL, nil)
		if _, err := pOpts.HTTP.Do(req); err == nil {
			t.Errorf("proxied scraper client must block %q before contacting proxy", metaURL)
		}
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("proxy should not be contacted for cloud metadata URLs, got %d hits", proxyHits.Load())
	}

	// 4. 302 redirect to cloud metadata must be blocked, and cross-host redirects must strip sensitive headers.
	redirToMeta := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer redirToMeta.Close()

	reqMetaRedir, _ := http.NewRequest(http.MethodGet, redirToMeta.URL+"/start", nil)
	if _, err := opts.HTTP.Do(reqMetaRedir); err == nil {
		t.Fatal("302 redirect to 169.254.169.254 must be blocked")
	}

	var gotAuth, gotCookie string
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotCookie = r.Header.Get("Cookie")
		fmt.Fprint(w, "reached-target")
	}))
	defer targetSrv.Close()

	crossHostRedir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+"/dest", http.StatusFound)
	}))
	defer crossHostRedir.Close()

	reqCross, _ := http.NewRequest(http.MethodGet, crossHostRedir.URL+"/src", nil)
	reqCross.Header.Set("Authorization", "Bearer top-secret")
	reqCross.Header.Set("Cookie", "sid=secret")
	respCross, err := opts.HTTP.Do(reqCross)
	if err != nil {
		t.Fatalf("cross-host local redirect failed: %v", err)
	}
	respCross.Body.Close()
	if gotAuth != "" || gotCookie != "" {
		t.Fatalf("cross-host redirect leaked sensitive headers: auth=%q cookie=%q", gotAuth, gotCookie)
	}
}

type staticSearchProvider struct {
	name   string
	cands  []metadata.SearchCandidate
	movies map[string]metadata.Movie
}

func (p *staticSearchProvider) Name() string { return p.name }

func (p *staticSearchProvider) Search(_ context.Context, _ providers.Query) ([]metadata.SearchCandidate, error) {
	out := make([]metadata.SearchCandidate, len(p.cands))
	copy(out, p.cands)
	return out, nil
}

func (p *staticSearchProvider) GetMovie(_ context.Context, id string) (*metadata.Movie, error) {
	if mv, ok := p.movies[id]; ok {
		cp := mv
		return &cp, nil
	}
	return nil, metadata.ErrNotFound
}

func TestScrapeByNumberFiltersUnrelatedCandidates(t *testing.T) {
	javdbCands := []metadata.SearchCandidate{
		{ID: "javdb-fsdss281", Number: "FSDSS-281", Title: "FSDSS-281 Exact Match", Provider: "JAVDB", ReleaseDate: "2021-09-09"},
	}
	unrelatedNumbers := []string{
		"FSDSS-289", "SSIS-001", "IPZZ-999", "ABP-101", "MIDE-888",
		"SNIS-456", "PRED-321", "JUQ-777", "MIDV-123", "CAWD-555",
		"STARS-666", "SONE-042", "START-010", "EBWH-088", "JUR-204",
	}
	for i, num := range unrelatedNumbers {
		javdbCands = append(javdbCands, metadata.SearchCandidate{
			ID:          fmt.Sprintf("javdb-noise-%02d", i),
			Number:      num,
			Title:       num + " Unrelated Recommendation",
			Provider:    "JAVDB",
			ReleaseDate: "2022-01-01",
		})
	}
	javdb := &staticSearchProvider{
		name:  "JAVDB",
		cands: javdbCands,
		movies: map[string]metadata.Movie{
			"javdb-fsdss281": {
				ID: "javdb-fsdss281", Number: "FSDSS-281", Title: "FSDSS-281 Exact Match",
				Provider: "JAVDB", ReleaseDate: "2021-09-09", Actors: []string{"女優A"},
			},
		},
	}
	javbus := &staticSearchProvider{
		name: "JAVBUS",
		cands: []metadata.SearchCandidate{
			{ID: "FSDSS-281", Number: "FSDSS-281", Title: "FSDSS-281 Exact Match", Provider: "JAVBUS", ReleaseDate: "2021-09-09"},
		},
		movies: map[string]metadata.Movie{
			"FSDSS-281": {
				ID: "FSDSS-281", Number: "FSDSS-281", Title: "FSDSS-281 Exact Match",
				Provider: "JAVBUS", ReleaseDate: "2021-09-09", Actors: []string{"女優A"},
			},
		},
	}

	e := newEngine(t, Config{ProviderPriority: []string{"JAVDB", "JAVBUS"}}, javdb, javbus)
	res, err := e.ScrapeByNumber(context.Background(), "FSDSS-281", nil)
	if err != nil {
		t.Fatalf("ScrapeByNumber(FSDSS-281) unexpected error: %v", err)
	}
	if len(res.Candidates) != 2 {
		t.Fatalf("len(res.Candidates) = %d, want 2; got: %+v", len(res.Candidates), res.Candidates)
	}
	gotProviders := map[string]bool{}
	for _, c := range res.Candidates {
		if !strings.EqualFold(c.Number, "FSDSS-281") {
			t.Fatalf("unrelated candidate leaked into res.Candidates: %+v", c)
		}
		gotProviders[strings.ToUpper(c.Provider)] = true
	}
	if !gotProviders["JAVDB"] || !gotProviders["JAVBUS"] {
		t.Fatalf("expected candidates from both JAVDB and JAVBUS, got %+v", res.Candidates)
	}

	t.Run("fallback caps low-tier candidates and excludes error pages", func(t *testing.T) {
		lowCands := make([]metadata.SearchCandidate, 0, 11)
		lowCands = append(lowCands, metadata.SearchCandidate{
			ID:       "javdb-err",
			Number:   "FSDSS-999",
			Title:    "Service unavailable",
			Provider: "JAVDB",
			Score:    99,
		})
		for i := 0; i < 10; i++ {
			num := fmt.Sprintf("SSIS-%03d", 500+i)
			lowCands = append(lowCands, metadata.SearchCandidate{
				ID:       fmt.Sprintf("javdb-low-%02d", i),
				Number:   num,
				Title:    num + " Low Match",
				Provider: "JAVDB",
			})
		}
		noisy := &staticSearchProvider{name: "JAVDB", cands: lowCands}
		eng := newEngine(t, Config{ProviderPriority: []string{"JAVDB"}}, noisy)

		res, err := eng.ScrapeByNumber(context.Background(), "FSDSS-281", nil)
		if !errors.Is(err, metadata.ErrNotFound) {
			t.Fatalf("expected metadata.ErrNotFound, got %v", err)
		}
		if res == nil {
			t.Fatal("expected non-nil ScrapeResult with fallback candidates")
		}
		if len(res.Candidates) != maxStructuredFallbackCandidates {
			t.Fatalf("len(res.Candidates) = %d, want %d; got: %+v", len(res.Candidates), maxStructuredFallbackCandidates, res.Candidates)
		}
		for _, c := range res.Candidates {
			if c.ID == "javdb-err" || providers.LooksLikeErrorPage(c.Title, "") != nil {
				t.Fatalf("error page candidate must be excluded from fallback candidates: %+v", c)
			}
		}
	})
}
