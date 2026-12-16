package engine

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
)

func TestNewScraperEngineWiresAndEnforcesRateLimitRPS(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch {
		case r.URL.Path == "/works":
			num := r.URL.Query().Get("q")
			_, _ = w.Write([]byte(fmt.Sprintf(`<html><head><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"works":[{"work_id":%q,"number":%q,"title":%q}]}}}</script></head></html>`, strings.ToLower(num), num, num+" Title")))
		case strings.HasPrefix(r.URL.Path, "/works/"):
			id := strings.TrimPrefix(r.URL.Path, "/works/")
			num := strings.ToUpper(id)
			_, _ = w.Write([]byte(fmt.Sprintf(`<html><head><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"work":{"work_id":%q,"number":%q,"title":%q,"min_date":"2024-01-01"}}}}</script></head></html>`, id, num, num+" Title")))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	database := newTestDB(t)
	cfg := config.DefaultConfig()
	cfg.Scraper.Enabled = true
	cfg.Scraper.MaxConcurrency = 4
	cfg.Scraper.ProviderPriority = []string{"AVBASE"}
	cfg.Scraper.Providers = map[string]config.ProviderConfig{
		"AVBASE": {Enabled: true, BaseURL: srv.URL, TimeoutSec: 10, RateLimitRPS: 10},
	}
	for _, name := range providers.Names() {
		up := strings.ToUpper(name)
		if up != "AVBASE" {
			cfg.Scraper.Providers[up] = config.ProviderConfig{Enabled: false}
		}
	}

	eng := New(database, NewHub())
	sc, err := eng.NewScraperEngine(cfg)
	if err != nil {
		t.Fatalf("NewScraperEngine error = %v", err)
	}
	if got := sc.Config().Providers["AVBASE"].RateLimitRPS; got != 10 {
		t.Fatalf("RateLimitRPS not wired through NewScraperEngine: got %v want 10", got)
	}

	// 2 distinct scrapes -> 4 HTTP calls (2 searches + 2 details) at 10 RPS => >= ~240ms.
	start := time.Now()
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, num := range []string{"SSIS-101", "SSIS-102"} {
		wg.Add(1)
		go func(i int, num string) {
			defer wg.Done()
			_, errs[i] = sc.ScrapeByNumber(context.Background(), num, nil)
		}(i, num)
	}
	wg.Wait()
	elapsed := time.Since(start)
	for i, err := range errs {
		if err != nil {
			t.Fatalf("scrape %d failed: %v", i, err)
		}
	}
	if hits.Load() < 4 {
		t.Fatalf("expected >=4 HTTP hits, got %d", hits.Load())
	}
	if elapsed < 240*time.Millisecond {
		t.Fatalf("expected RateLimitRPS=10 to pace >=4 requests over >=240ms, took %v", elapsed)
	}
}
