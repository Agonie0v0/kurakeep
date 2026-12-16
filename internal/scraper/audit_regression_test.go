package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
)

func TestFanzaHTTP200ServiceUnavailableNotBackfilled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<html><body><h1>Service unavailable</h1></body></html>`))
	}))
	defer srv.Close()

	e := newEngine(t, Config{
		ProviderPriority: []string{"LOCAL_NFO", "FANZA"},
		Providers: map[string]ProviderSettings{
			"LOCAL_NFO": {Enabled: true},
			"FANZA":     {Enabled: true, BaseURL: srv.URL},
		},
	})
	res, err := e.ScrapeByNumber(context.Background(), "SSIS-001", nil)
	if !errors.Is(err, ErrAllProvidersFailed) {
		t.Fatalf("expected ErrAllProvidersFailed on FANZA HTTP 200 Service unavailable, got err=%v movie=%+v", err, res)
	}
}

func TestStashDBFreeTextRelevanceAndAmbiguity(t *testing.T) {
	var mode atomic.Int32 // 0=exact+unrelated, 1=ambiguous, 2=weak-only, 3=fingerprint-2
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.Unmarshal(b, &req)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "findScenesBySceneFingerprints("):
			if mode.Load() == 3 {
				_, _ = w.Write([]byte(`{"data":{"findScenesBySceneFingerprints":[[{"id":"fp-1","title":"Scene Alpha","date":"2024-01-01"},{"id":"fp-2","title":"Scene Beta","date":"2024-02-01"}]]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"findScenesBySceneFingerprints":[[{"id":"fp-1","title":"Exact Fingerprint Match","date":"2024-01-01"}]]}}`))
		case strings.Contains(req.Query, "queryScenes("):
			switch mode.Load() {
			case 0:
				_, _ = w.Write([]byte(`{"data":{"queryScenes":{"count":2,"scenes":[
					{"id":"u-1","title":"Unrelated story","date":"2023-01-01"},
					{"id":"w-1","title":"Western Film","date":"2024-03-15"}
				]}}}`))
			case 1:
				_, _ = w.Write([]byte(`{"data":{"queryScenes":{"count":2,"scenes":[
					{"id":"w-1","title":"Western Film Part 1","date":"2024-03-15"},
					{"id":"w-2","title":"Western Film Part 2","date":"2024-04-01"}
				]}}}`))
			case 2:
				_, _ = w.Write([]byte(`{"data":{"queryScenes":{"count":1,"scenes":[
					{"id":"w-3","title":"Western Story","date":"2024-03-15"}
				]}}}`))
			}
		case strings.Contains(req.Query, "findScene("):
			id, _ := req.Variables["id"].(string)
			switch id {
			case "w-1":
				_, _ = w.Write([]byte(`{"data":{"findScene":{"id":"w-1","title":"Western Film","date":"2024-03-15"}}}`))
			case "fp-1":
				_, _ = w.Write([]byte(`{"data":{"findScene":{"id":"fp-1","title":"Exact Fingerprint Match","date":"2024-01-01"}}}`))
			default:
				_, _ = w.Write([]byte(`{"data":{"findScene":{"id":"` + id + `","title":"Other","date":"2024-01-01"}}}`))
			}
		}
	}))
	defer srv.Close()

	e := newEngine(t, Config{
		ProviderPriority: []string{"STASHDB"},
		Providers: map[string]ProviderSettings{
			"STASHDB": {Enabled: true, BaseURL: srv.URL, APIKey: "k"},
		},
	})

	// 1. Exact match wins cleanly over unrelated candidate.
	mode.Store(0)
	res, err := e.ScrapeFilename(context.Background(), "Western Film.mp4", &ScrapeOptions{NoCache: true})
	if err != nil || res.Conflict || res.Movie.ID != "w-1" || res.Movie.Title != "Western Film" {
		t.Fatalf("exact match failed: err=%v conflict=%v reason=%q movie=%+v", err, res.Conflict, res.ConflictReason, res.Movie)
	}
	if len(res.Candidates) < 2 || res.Candidates[0].Title != "Western Film" {
		t.Fatalf("candidates not ranked by relevance: %+v", res.Candidates)
	}

	// 2. Ambiguous plausible candidates must flag Conflict for manual review.
	mode.Store(1)
	res, err = e.ScrapeFilename(context.Background(), "Western Film.mp4", &ScrapeOptions{NoCache: true})
	if err != nil || !res.Conflict || res.ConflictReason == "" {
		t.Fatalf("expected conflict on ambiguous free-text matches: err=%v res=%+v", err, res)
	}

	// 3. Single weak/partial relevance match must flag Conflict for manual review.
	mode.Store(2)
	res, err = e.ScrapeFilename(context.Background(), "Western Film.mp4", &ScrapeOptions{NoCache: true})
	if err != nil || !res.Conflict || res.ConflictReason == "" {
		t.Fatalf("expected conflict on weak free-text match: err=%v res=%+v", err, res)
	}

	// 4. Fingerprint match bypasses text relevance when 1 scene hits, conflicts on 2 distinct scenes.
	res, err = e.ScrapeFilename(context.Background(), "0001.mp4", &ScrapeOptions{Oshash: "abcd1234", NoCache: true})
	if err != nil || res.Conflict || res.Movie.ID != "fp-1" {
		t.Fatalf("fingerprint single match failed: err=%v res=%+v", err, res)
	}
	mode.Store(3)
	res, err = e.ScrapeFilename(context.Background(), "0001.mp4", &ScrapeOptions{Oshash: "abcd1234", NoCache: true})
	if err != nil || !res.Conflict {
		t.Fatalf("fingerprint multiple hits must conflict: err=%v res=%+v", err, res)
	}
}

type richFakeProvider struct {
	name  string
	delay time.Duration
	movie metadata.Movie
}

func (p *richFakeProvider) Name() string { return p.name }

func (p *richFakeProvider) Search(ctx context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
	if p.delay > 0 {
		select {
		case <-time.After(p.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return []metadata.SearchCandidate{p.movie.ToCandidate()}, nil
}

func (p *richFakeProvider) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	cp := p.movie
	return &cp, nil
}

func TestFourMatchedProvidersWithFieldPrioritiesAndFastWinGrace(t *testing.T) {
	fanza := &richFakeProvider{name: "FANZA", movie: metadata.Movie{
		ID: "ssis00001", Number: "SSIS-001", Title: "FANZA Title", OriginalTitle: "FANZA Orig",
		Summary: "FANZA Summary", Genres: []string{"FanzaTag"}, ReleaseDate: "2024-01-01",
	}}
	javdb := &richFakeProvider{name: "JAVDB", movie: metadata.Movie{
		ID: "j1", Number: "SSIS-001", Title: "JAVDB Title", OriginalTitle: "JAVDB Orig",
		Summary: "JAVDB Summary", Genres: []string{"JavdbTag1", "JavdbTag2"}, ReleaseDate: "2024-01-01",
	}}
	javbus := &richFakeProvider{name: "JAVBUS", movie: metadata.Movie{
		ID: "SSIS-001", Number: "SSIS-001", Title: "JAVBUS Title", OriginalTitle: "JAVBUS Orig",
		Summary: "JAVBUS Summary", Genres: []string{"JavbusTag"}, ReleaseDate: "2024-01-01",
	}}
	// 4th provider is slower than FastWinGrace (30ms) to verify FastWinGrace does not drop it.
	avbase := &richFakeProvider{name: "AVBASE", delay: 80 * time.Millisecond, movie: metadata.Movie{
		ID: "av1", Number: "SSIS-001", Title: "AVBASE Title", OriginalTitle: "AVBASE Orig",
		Summary: "AVBASE Summary", Genres: []string{"AvbaseTag"}, ReleaseDate: "2024-01-01",
	}}

	e := newEngine(t, Config{
		MaxSources:       3,
		FastWinGrace:     30 * time.Millisecond,
		TimeoutSec:       5,
		ProviderPriority: []string{"FANZA", "JAVDB", "JAVBUS", "AVBASE"},
		FieldPriorities: map[string][]string{
			"summary":        {"AVBASE"},
			"original_title": {"JAVBUS"},
			"genres":         {"JAVDB"},
		},
	}, fanza, javdb, javbus, avbase)

	res, err := e.ScrapeByNumber(context.Background(), "SSIS-001", nil)
	if err != nil || res.Conflict {
		t.Fatalf("scrape failed: err=%v conflict=%v %s", err, res.Conflict, res.ConflictReason)
	}
	m := res.Movie
	if m.Title != "FANZA Title" {
		t.Fatalf("Title = %q, want FANZA Title", m.Title)
	}
	if m.OriginalTitle != "JAVBUS Orig" {
		t.Fatalf("OriginalTitle = %q, want JAVBUS Orig", m.OriginalTitle)
	}
	if m.Summary != "AVBASE Summary" {
		t.Fatalf("Summary = %q, want AVBASE Summary", m.Summary)
	}
	if len(m.Genres) < 2 || m.Genres[0] != "JavdbTag1" || m.Genres[1] != "JavdbTag2" {
		t.Fatalf("Genres should lead with JAVDB tags, got %v", m.Genres)
	}
	traces := map[string]metadata.FieldTrace{}
	for _, tr := range m.FieldTraces {
		traces[tr.Field] = tr
	}
	if traces["original_title"].Provider != "JAVBUS" {
		t.Fatalf("original_title trace = %+v", traces["original_title"])
	}
	if traces["genres"].Provider != "JAVDB" {
		t.Fatalf("genres trace = %+v", traces["genres"])
	}
	if traces["summary"].Provider != "AVBASE" {
		t.Fatalf("summary trace = %+v", traces["summary"])
	}
}

func TestLocalNFOEmptyDirDoesNotMaskRemoteErrors(t *testing.T) {
	badFanza := &fakeProvider{name: "FANZA", fail: &providers.HTTPError{Status: 503, Snippet: "Service unavailable"}}

	// 1. Default routing with empty Dir and no roots: must return ErrAllProvidersFailed.
	e := newEngine(t, Config{
		ProviderPriority: []string{"LOCAL_NFO", "FANZA"},
		Providers:        map[string]ProviderSettings{"LOCAL_NFO": {Enabled: true}},
	}, badFanza)
	if _, err := e.ScrapeByNumber(context.Background(), "SSIS-001", nil); !errors.Is(err, ErrAllProvidersFailed) {
		t.Fatalf("empty Dir LOCAL_NFO masked remote failure: %v", err)
	}

	// 2. Explicit Force call with LOCAL_NFO + FANZA and empty Dir/roots: ErrProviderSkipped still must not mask failure.
	if _, err := e.ScrapeByNumber(context.Background(), "SSIS-001", &ScrapeOptions{
		Providers: []string{"LOCAL_NFO", "FANZA"},
		Force:     true,
	}); !errors.Is(err, ErrAllProvidersFailed) {
		t.Fatalf("forced LOCAL_NFO masked remote failure: %v", err)
	}

	// 3. When Dir contains a matching movie.nfo, LOCAL_NFO works normally.
	dir := t.TempDir()
	nfo := `<movie><title>本地命中</title><num>SSIS-001</num></movie>`
	if err := os.WriteFile(filepath.Join(dir, "movie.nfo"), []byte(nfo), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := e.ScrapeByNumber(context.Background(), "SSIS-001", &ScrapeOptions{Dir: dir})
	if err != nil || res.Movie.Provider != "LOCAL_NFO" {
		t.Fatalf("LOCAL_NFO with Dir should succeed: err=%v res=%+v", err, res)
	}

	// 4. When configured roots exist (even with empty Dir), LOCAL_NFO works normally.
	root := t.TempDir()
	sub := filepath.Join(root, "SSIS-002")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "movie.nfo"), []byte(`<movie><title>Root Hit</title><num>SSIS-002</num></movie>`), 0o644); err != nil {
		t.Fatal(err)
	}
	eWithRoot := newEngine(t, Config{
		ProviderPriority: []string{"LOCAL_NFO", "FANZA"},
		Providers: map[string]ProviderSettings{
			"LOCAL_NFO": {Enabled: true, Extra: map[string]string{"roots": root}},
		},
	}, badFanza)
	res, err = eWithRoot.ScrapeByNumber(context.Background(), "SSIS-002", nil)
	if err != nil || res.Movie.Provider != "LOCAL_NFO" || res.Movie.Title != "Root Hit" {
		t.Fatalf("LOCAL_NFO with configured root should succeed: err=%v res=%+v", err, res)
	}
}

func TestGovDoerRateLimitRPSConcurrency(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, "ok")
	}))
	defer srv.Close()

	e := newEngine(t, Config{
		MaxConcurrency: 4,
		Providers: map[string]ProviderSettings{
			"FANZA": {Enabled: true, RateLimitRPS: 10}, // 100ms per request
		},
	})
	opts, err := e.optionsFor("FANZA")
	if err != nil {
		t.Fatal(err)
	}

	const n = 4
	start := time.Now()
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/item/%d", srv.URL, i), nil)
			resp, derr := opts.HTTP.Do(req)
			if derr != nil {
				errs[i] = derr
				return
			}
			resp.Body.Close()
		}(i)
	}
	wg.Wait()
	elapsed := time.Since(start)
	for i, derr := range errs {
		if derr != nil {
			t.Fatalf("req %d failed: %v", i, derr)
		}
	}
	if hits.Load() != n {
		t.Fatalf("hits=%d want %d", hits.Load(), n)
	}
	// 4 requests at 10 RPS require at least ~3 intervals (300ms); allow small clock jitter.
	if elapsed < 240*time.Millisecond {
		t.Fatalf("rate limiter did not pace requests: elapsed=%v for %d requests at 10 RPS", elapsed, n)
	}

	// Context cancellation while waiting for rate slot returns promptly.
	cctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(cctx, http.MethodGet, srv.URL+"/cancel-me", nil)
	if _, err := opts.HTTP.Do(req); !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		// Ensure rate slot is busy when testing immediate cancel by doing back-to-back call with slow RPS.
		eSlow := newEngine(t, Config{
			Providers: map[string]ProviderSettings{"FANZA": {Enabled: true, RateLimitRPS: 1}},
		})
		oSlow, _ := eSlow.optionsFor("FANZA")
		r1, _ := http.NewRequest(http.MethodGet, srv.URL+"/r1", nil)
		resp1, err1 := oSlow.HTTP.Do(r1)
		if err1 == nil {
			resp1.Body.Close()
		}
		cctx2, cancel2 := context.WithTimeout(context.Background(), 15*time.Millisecond)
		defer cancel2()
		r2, _ := http.NewRequestWithContext(cctx2, http.MethodGet, srv.URL+"/r2", nil)
		if _, err2 := oSlow.HTTP.Do(r2); !errors.Is(err2, context.DeadlineExceeded) {
			t.Fatalf("expected context deadline exceeded while rate limited, got %v", err2)
		}
	}
}
