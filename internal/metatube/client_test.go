package metatube

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

func TestClientScrapeByNumberRankingAndTranslate(t *testing.T) {
	var authMu sync.Mutex
	var authHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authMu.Lock()
		authHeader = r.Header.Get("Authorization")
		authMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/providers":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": ProvidersInfo{
					ActorProviders: map[string]string{"GFRIENDS": "1.0"},
					MovieProviders: map[string]string{"FANZA": "1.0", "JAVDB": "1.0"},
				},
			})
		case "/v1/movies/search":
			if got := r.URL.Query().Get("q"); got != "SSIS-001" {
				t.Errorf("search q = %q, want SSIS-001", got)
			}
			provParam := r.URL.Query().Get("provider")
			wantFallback := "false"
			if provParam == "" {
				wantFallback = "true"
			}
			if got := r.URL.Query().Get("fallback"); got != wantFallback {
				t.Errorf("search provider=%q fallback=%q, want %q", provParam, got, wantFallback)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []MovieSearchResult{
					{ID: "db-1", Number: "SSIS-001", Title: "DB Title", Provider: "JAVDB", Score: 9.5},
					{ID: "ssis00001", Number: "SSIS-001", Title: "日本語タイトル", Provider: "FANZA", Score: 9.0},
					{ID: "other", Number: "SSIS-0010", Title: "Partial", Provider: "FANZA", Score: 10.0},
				},
			})
		case "/v1/movies/FANZA/ssis00001":
			if r.URL.Query().Get("lazy") != "true" {
				t.Errorf("lazy = %q, want true", r.URL.Query().Get("lazy"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": MovieInfo{
					ID:          "ssis00001",
					Number:      "SSIS-001",
					Title:       "日本語タイトル",
					Provider:    "FANZA",
					Actors:      []string{"三上悠亜"},
					Maker:       "S1 NO.1 STYLE",
					ReleaseDate: "2023-05-01T00:00:00Z",
				},
			})
		case "/v1/translate":
			if r.URL.Query().Get("to") != "zh-CN" {
				t.Errorf("translate to = %q, want zh-CN", r.URL.Query().Get("to"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]string{
					"from":            "ja",
					"to":              "zh-CN",
					"translated_text": "中文翻译标题",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := config.DefaultConfig().MetaTube
	cfg.BaseURL = srv.URL
	cfg.Token = "secret-token"
	client := NewClientFromConfig(cfg)

	prov, err := client.TestConnection(context.Background())
	if err != nil {
		t.Fatalf("TestConnection failed: %v", err)
	}
	authMu.Lock()
	gotAuth := authHeader
	authMu.Unlock()
	if gotAuth != "Bearer secret-token" {
		t.Errorf("Authorization = %q, want Bearer secret-token", gotAuth)
	}
	if prov.MovieProviders["FANZA"] != "1.0" {
		t.Errorf("unexpected providers: %+v", prov)
	}

	res, err := client.ScrapeByNumber(context.Background(), "SSIS-001", cfg)
	if err != nil {
		t.Fatalf("ScrapeByNumber failed: %v", err)
	}
	if res.Movie.Provider != "FANZA" || res.Movie.ID != "ssis00001" {
		t.Errorf("selected movie = %s/%s, want FANZA/ssis00001", res.Movie.Provider, res.Movie.ID)
	}
	if res.Movie.Title != "中文翻译标题" {
		t.Errorf("translated title = %q, want 中文翻译标题", res.Movie.Title)
	}
	if len(res.Candidates) != 3 {
		t.Fatalf("candidates len = %d, want 3", len(res.Candidates))
	}
	if res.Candidates[0].Provider != "FANZA" || res.Candidates[1].Provider != "JAVDB" || res.Candidates[2].Number != "SSIS-0010" {
		t.Errorf("candidates ranking unexpected: %+v", res.Candidates)
	}
}

func TestTranslateFailureDoesNotBreakMetadata(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/movies/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []MovieSearchResult{
					{ID: "abp123", Number: "ABP-123", Title: "Original JP", Provider: "JAVBUS"},
				},
			})
		case "/v1/movies/JAVBUS/abp123":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": MovieInfo{
					ID:       "abp123",
					Number:   "ABP-123",
					Title:    "Original JP",
					Provider: "JAVBUS",
				},
			})
		case "/v1/translate":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"code":500,"message":"translator down"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := config.DefaultConfig().MetaTube
	cfg.BaseURL = srv.URL
	cfg.TranslateTitle = true
	client := NewClientFromConfig(cfg)

	res, err := client.ScrapeByNumber(context.Background(), "ABP-123", cfg)
	if err != nil {
		t.Fatalf("expected non-fatal translate error, got %v", err)
	}
	if res.Movie.Title != "Original JP" {
		t.Errorf("title = %q, want Original JP", res.Movie.Title)
	}
}

func TestScrapeSpecificAndNotFoundAndFetchImage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/movies/search":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []MovieSearchResult{}})
		case r.URL.Path == "/v1/movies/JAVDB/id-99":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": MovieInfo{ID: "id-99", Number: "IPX-099", Title: "Specific Title", Provider: "JAVDB"},
			})
		case r.URL.Path == "/v1/images/primary/FANZA/ssis00001":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xE0})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := config.DefaultConfig().MetaTube
	cfg.BaseURL = srv.URL
	cfg.TranslateTitle = false
	client := NewClientFromConfig(cfg)

	_, err := client.ScrapeByNumber(context.Background(), "NONE-999", cfg)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	info, err := client.ScrapeSpecific(context.Background(), "JAVDB", "id-99", cfg)
	if err != nil {
		t.Fatalf("ScrapeSpecific failed: %v", err)
	}
	if info.Number != "IPX-099" || info.Title != "Specific Title" {
		t.Errorf("ScrapeSpecific mismatch: %+v", info)
	}

	img, ct, err := client.FetchImage(context.Background(), "primary", "FANZA", "ssis00001")
	if err != nil {
		t.Fatalf("FetchImage failed: %v", err)
	}
	if ct != "image/jpeg" || len(img) != 4 {
		t.Errorf("FetchImage = (%d bytes, %q), want (4 bytes, image/jpeg)", len(img), ct)
	}
}

func TestClientTimeoutAndHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/providers") {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":401,"message":"invalid token"}}`))
			return
		}
		time.Sleep(150 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", 50*time.Millisecond)
	_, err := c.TestConnection(context.Background())
	if err == nil || !strings.Contains(err.Error(), "invalid token") {
		t.Errorf("expected invalid token error, got %v", err)
	}

	_, err = c.SearchMovies(context.Background(), "SSIS-001", "", true)
	if err == nil {
		t.Fatal("expected timeout error")
	}
}

func TestScrapeByNumberFastWinWhenHigherProviderHangs(t *testing.T) {
	hangDone := make(chan struct{})
	defer close(hangDone)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/providers":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": ProvidersInfo{
					MovieProviders: map[string]string{
						"FANZA":  "1.0",
						"JAVBUS": "1.0",
						"JAV321": "1.0",
					},
				},
			})
		case "/v1/movies/search":
			prov := strings.ToUpper(r.URL.Query().Get("provider"))
			if prov == "FANZA" {
				// Simulate geo-blocked or hanging FANZA scraper waiting cleanly until request cancel or test cleanup.
				select {
				case <-r.Context().Done():
				case <-hangDone:
				case <-time.After(4 * time.Second):
				}
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []MovieSearchResult{
					{ID: "ipzz938", Number: "IPZZ-938", Title: "IPZZ-938 Movie Title", Provider: "JAVBUS", Score: 9.2},
				},
			})
		case "/v1/movies/JAVBUS/ipzz938":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": MovieInfo{
					ID:       "ipzz938",
					Number:   "IPZZ-938",
					Title:    "IPZZ-938 Movie Title",
					Provider: "JAVBUS",
					Actors:   []string{"明里つむぎ"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := config.DefaultConfig().MetaTube
	cfg.BaseURL = srv.URL
	cfg.TranslateTitle = false
	cfg.TimeoutSec = 10
	client := NewClientFromConfig(cfg)
	client.fastWinGrace = 80 * time.Millisecond

	start := time.Now()
	res, err := client.ScrapeByNumber(context.Background(), "IPZZ-938", cfg)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("ScrapeByNumber failed even with fast JAVBUS hit: %v", err)
	}
	if res.Movie.Number != "IPZZ-938" || res.Movie.Provider != "JAVBUS" {
		t.Fatalf("unexpected movie result: %+v", res.Movie)
	}
	if elapsed > 1200*time.Millisecond {
		t.Fatalf("expected fast-win early return < 1.2s, took %v", elapsed)
	}
}

func TestScrapeByNumberAllProvidersFailDiagnosticError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/providers":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": ProvidersInfo{
					MovieProviders: map[string]string{"FANZA": "1.0", "JAVBUS": "1.0"},
				},
			})
		case "/v1/movies/search":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"code":500,"message":"dial tcp timeout"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := config.DefaultConfig().MetaTube
	cfg.BaseURL = srv.URL
	client := NewClientFromConfig(cfg)

	_, err := client.ScrapeByNumber(context.Background(), "JUR-107", cfg)
	if err == nil {
		t.Fatal("expected diagnostic error when all providers fail")
	}
	if !strings.Contains(err.Error(), "HTTP_PROXY") {
		t.Fatalf("expected HTTP_PROXY troubleshooting hint in error, got: %v", err)
	}
}

func TestResolveEffectiveProvidersAppendsFallbackForLegacyConfig(t *testing.T) {
	legacyPriority := []string{"FANZA", "JAVBUS", "JAVDB", "MGS"}
	avail := map[string]string{
		"FANZA":  "FANZA",
		"JAVBUS": "JavBus",
		"MGS":    "MGS",
		"AVBASE": "AVBASE",
		"JAV321": "JAV321",
		"FC2":    "FC2",
	}

	got := resolveEffectiveProviders("SSIS-001", legacyPriority, avail)
	want := []string{"FANZA", "JavBus", "MGS", "AVBASE", "JAV321"}
	if !slices.Equal(got, want) {
		t.Fatalf("resolveEffectiveProviders(SSIS-001) = %v, want %v", got, want)
	}

	gotFC2 := resolveEffectiveProviders("FC2-123456", legacyPriority, avail)
	wantFC2 := []string{"FC2", "FANZA", "JavBus", "MGS"}
	if !slices.Equal(gotFC2, wantFC2) {
		t.Fatalf("resolveEffectiveProviders(FC2-123456) = %v, want %v", gotFC2, wantFC2)
	}
	if slices.Contains(gotFC2, "AVBASE") || slices.Contains(gotFC2, "JAV321") {
		t.Fatalf("FC2-123456 must not append censored fallbacks, got %v", gotFC2)
	}

	gotUncensored := resolveEffectiveProviders("010120-001", legacyPriority, avail)
	if slices.Contains(gotUncensored, "AVBASE") || slices.Contains(gotUncensored, "JAV321") {
		t.Fatalf("uncensored date code must not append censored fallbacks, got %v", gotUncensored)
	}
}

func TestScrapeByNumberLegacyConfigFallbackToAVBASE(t *testing.T) {
	hangDone := make(chan struct{})
	var mu sync.Mutex
	queriedProviders := make(map[string]int)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/providers":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": ProvidersInfo{
					MovieProviders: map[string]string{
						"FANZA":  "1.0",
						"JavBus": "1.0",
						"MGS":    "1.0",
						"AVBASE": "1.0",
					},
				},
			})
		case "/v1/movies/search":
			prov := r.URL.Query().Get("provider")
			mu.Lock()
			queriedProviders[prov]++
			mu.Unlock()

			switch strings.ToUpper(prov) {
			case "FANZA":
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":{"code":500,"message":"not-available-in-your-region"}}`))
			case "MGS":
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Forbidden"}}`))
			case "JAVBUS":
				select {
				case <-r.Context().Done():
				case <-hangDone:
				case <-time.After(4 * time.Second):
				}
			case "AVBASE":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": []MovieSearchResult{
						{ID: "avbase-ssis001", Number: "SSIS-001", Title: "AVBASE Title", Provider: "AVBASE", Score: 9.0},
					},
				})
			default:
				http.NotFound(w, r)
			}
		case "/v1/movies/AVBASE/avbase-ssis001":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": MovieInfo{
					ID:       "avbase-ssis001",
					Number:   "SSIS-001",
					Title:    "AVBASE Title",
					Provider: "AVBASE",
					Actors:   []string{"三上悠亜"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer close(hangDone)

	cfg := config.DefaultConfig().MetaTube
	cfg.BaseURL = srv.URL
	cfg.TranslateTitle = false
	cfg.TimeoutSec = 10
	cfg.ProviderPriority = []string{"FANZA", "JAVBUS", "MGS"}

	client := NewClientFromConfig(cfg)
	client.fastWinGrace = 80 * time.Millisecond

	start := time.Now()
	res, err := client.ScrapeByNumber(context.Background(), "SSIS-001", cfg)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("ScrapeByNumber legacy fallback failed: %v", err)
	}
	if res.Movie.Provider != "AVBASE" || res.Movie.ID != "avbase-ssis001" || res.Movie.Number != "SSIS-001" {
		t.Fatalf("unexpected movie result: %+v", res.Movie)
	}
	if elapsed > 1200*time.Millisecond {
		t.Fatalf("expected fast-win fallback < 1.2s, took %v", elapsed)
	}

	mu.Lock()
	avbaseHits := queriedProviders["AVBASE"]
	mu.Unlock()
	if avbaseHits != 1 {
		t.Fatalf("expected AVBASE to be queried once as fallback, got %d", avbaseHits)
	}
}

func TestScrapeByNumberRejectsFuzzyMismatchAndSingleFallbackSearch(t *testing.T) {
	var mu sync.Mutex
	var searchCalls []string
	detailCalled := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/providers":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": ProvidersInfo{
					MovieProviders: map[string]string{"FANZA": "1.0", "JAVDB": "1.0"},
				},
			})
		case r.URL.Path == "/v1/movies/search":
			prov := r.URL.Query().Get("provider")
			fb := r.URL.Query().Get("fallback")
			mu.Lock()
			searchCalls = append(searchCalls, prov+":"+fb)
			mu.Unlock()
			// Return only tier=1 substring mismatch (SSIS-123 for query SSIS-12) and tier=0 unrelated match.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []MovieSearchResult{
					{ID: "ssis123", Number: "SSIS-123", Title: "Substring Mismatch", Provider: "FANZA", Score: 9.8},
					{ID: "unrelated", Number: "ABP-999", Title: "Unrelated", Provider: "JAVDB", Score: 9.9},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/v1/movies/"):
			mu.Lock()
			detailCalled = true
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := config.DefaultConfig().MetaTube
	cfg.BaseURL = srv.URL
	cfg.ProviderPriority = []string{"FANZA", "JAVDB"}
	client := NewClientFromConfig(cfg)

	_, err := client.ScrapeByNumber(context.Background(), "SSIS-12", cfg)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound when all candidates have numberMatchTier < 2, got %v", err)
	}
	mu.Lock()
	gotDetail := detailCalled
	calls := slices.Clone(searchCalls)
	mu.Unlock()
	if gotDetail {
		t.Fatal("GetMovieInfo must not be called for candidates with numberMatchTier < 2")
	}
	// 2 explicit provider searches with fallback=false + 1 single fallback search with provider="" and fallback=true
	fallbackCount := 0
	for _, c := range calls {
		if c == ":true" {
			fallbackCount++
		} else if strings.HasSuffix(c, ":true") {
			t.Errorf("explicit provider call unexpectedly used fallback=true: %s", c)
		}
	}
	if fallbackCount != 1 {
		t.Errorf("expected exactly 1 fallback search (:true), got %d in %v", fallbackCount, calls)
	}
}

func TestFetchImageRejectsOversizedPayload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		// Stream maxImageBytes + 16 bytes without upfront Content-Length (chunked)
		chunk := make([]byte, 64<<10)
		written := 0
		target := maxImageBytes + 16
		for written < target {
			n := min(len(chunk), target-written)
			if _, err := w.Write(chunk[:n]); err != nil {
				return
			}
			written += n
		}
	}))
	defer srv.Close()

	client := NewClient(srv.URL, "", 10*time.Second)
	_, _, err := client.FetchImage(context.Background(), "primary", "FANZA", "oversized")
	if err == nil {
		t.Fatal("expected error when image exceeds maxImageBytes, got nil")
	}
}
