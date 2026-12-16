package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper/merger"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
)

func TestV204Issue18HashPrefixedPartLabels(t *testing.T) {
	for _, tc := range []struct {
		name         string
		query        string
		candTitle    string
		detailTitle  string
		wantConflict bool
	}{
		{
			name:         "swapped episode and part with hashes rejected on detail",
			query:        "Western Film Episode #1 Part #2",
			candTitle:    "Western Film Episode #1 Part #2",
			detailTitle:  "Western Film Episode #2 Part #1",
			wantConflict: true,
		},
		{
			name:         "swapped episode and part with hashes rejected on search",
			query:        "Western Film Episode #1 Part #2",
			candTitle:    "Western Film Episode #2 Part #1",
			detailTitle:  "Western Film Episode #2 Part #1",
			wantConflict: true,
		},
		{
			name:         "hash and plain part labels match when numbers agree",
			query:        "Western Film Episode #1 Part #2",
			candTitle:    "Western Film Episode 1 Part 2",
			detailTitle:  "Western Film Episode 1 Part 2",
			wantConflict: false,
		},
		{
			name:         "swapped scene and disc with hashes rejected",
			query:        "Western Film Scene #1 Disc #2",
			candTitle:    "Western Film Scene #1 Disc #2",
			detailTitle:  "Western Film Scene #2 Disc #1",
			wantConflict: true,
		},
		{
			name:         "standalone hash numbers still conflict",
			query:        "Western Film #1",
			candTitle:    "Western Film #2",
			detailTitle:  "Western Film #2",
			wantConflict: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prov := &previewSource{
				richFakeProvider: &richFakeProvider{
					name:  "STASHDB",
					movie: metadata.Movie{ID: "scene-1", Title: tc.detailTitle, ReleaseDate: "2024-01-02"},
				},
				preview: metadata.SearchCandidate{ID: "scene-1", Title: tc.candTitle, ReleaseDate: "2024-01-02"},
			}
			eng := newEngine(t, Config{ProviderPriority: []string{"STASHDB"}}, prov)
			res, err := eng.ScrapeFilename(context.Background(), tc.query+".mp4", nil)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Conflict != tc.wantConflict {
				t.Fatalf("Conflict=%v want %v (reason=%q title=%q)", res.Conflict, tc.wantConflict, res.ConflictReason, res.Movie.Title)
			}
		})
	}
}

func TestV204Issue19FanzaExactSampleCIDAndSharedCacheEvidence(t *testing.T) {
	var detailHTML atomic.Value
	detailHTML.Store(`<html><body><h1 id="title">Welcome to Storefront</h1><img src="/img/ssis00001a-1.jpg"></body></html>`)
	var detailHits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/search/") {
			_, _ = w.Write([]byte(`<html><body><a href="/digital/videoa/-/detail/=/cid=ssis00001/">SSIS-001 Movie</a></body></html>`))
			return
		}
		detailHits.Add(1)
		_, _ = w.Write([]byte(detailHTML.Load().(string)))
	}))
	defer srv.Close()

	// 1. Seed a legacy v2.0.2 single-field (date-only) FANZA cache record; shared HasFanzaProductEvidence must reject it.
	legacyWeak := metadata.Movie{
		ID:             "ssis00001",
		Number:         "SSIS-001",
		OriginalNumber: "ssis00001",
		Provider:       "FANZA",
		Title:          "Welcome to Storefront",
		ReleaseDate:    "2024-01-02",
	}
	if providers.HasFanzaProductEvidence(legacyWeak) {
		t.Fatal("single-field date-only FANZA record must fail HasFanzaProductEvidence")
	}

	cache := &MemoryCache{}
	rawLegacy, _ := json.Marshal(legacyWeak)
	_ = cache.Set(context.Background(), "FANZA", cacheKeyPrefix+"movie:ssis00001", rawLegacy, time.Hour)

	eng := newEngine(t, Config{
		ProviderPriority: []string{"FANZA"},
		Cache:            cache,
		CacheTTL:         time.Hour,
		Providers: map[string]ProviderSettings{
			"FANZA": {Enabled: true, BaseURL: srv.URL},
		},
	})

	// 2. Weak cache triggers live fetch; ssis00001a-1.jpg must NOT match cid=ssis00001, so live fetch rejects it too.
	if _, err := eng.ScrapeByNumber(context.Background(), "SSIS-001", nil); !errors.Is(err, ErrAllProvidersFailed) {
		t.Fatalf("expected ErrAllProvidersFailed on prefix sample + weak cache, got %v", err)
	}
	if detailHits.Load() == 0 {
		t.Fatal("expected weak FANZA cache entry to trigger live refresh")
	}

	// 3. Exact CID sample ssis00001-1.jpg IS genuine evidence and succeeds cleanly.
	detailHTML.Store(`<html><body><h1 id="title">SSIS-001 Genuine Movie</h1><div id="sample-image-block"><img src="/img/ssis00001-1.jpg"></div></body></html>`)
	res, err := eng.ScrapeByNumber(context.Background(), "SSIS-001", nil)
	if err != nil || res.Conflict || res.Movie.Title != "Genuine Movie" {
		t.Fatalf("expected genuine exact-CID sample movie, got err=%v res=%+v", err, res)
	}
	if len(res.Movie.ExtraFanart) != 1 || !strings.HasSuffix(res.Movie.ExtraFanart[0], "/img/ssis00001jp-1.jpg") {
		t.Fatalf("unexpected ExtraFanart: %+v", res.Movie.ExtraFanart)
	}
}

func TestV204Issue25EffectivePriorityFastWinAndCancellation(t *testing.T) {
	m := metadata.Movie{ID: "ssis00001", Number: "SSIS-001", Title: "Movie", ReleaseDate: "2024-01-01"}

	// 1. Inherited global order (empty FieldPriorities): FANZA (no poster) + fast JAVDB (lower) must wait for AVBASE.
	preview := m.ToCandidate()
	preview.PosterURL = "https://fanza.invalid/preview-poster.jpg"
	fanza := &previewSource{richFakeProvider: &richFakeProvider{name: "FANZA", movie: m}, preview: preview}
	avbase := &richFakeProvider{name: "AVBASE", movie: m, delay: 80 * time.Millisecond}
	avbase.movie.PosterURL = "https://avbase.invalid/poster.jpg"
	javdb := &richFakeProvider{name: "JAVDB", movie: m}
	javdb.movie.PosterURL = "https://javdb.invalid/poster.jpg"

	eng := newEngine(t, Config{
		ProviderPriority: []string{"FANZA", "AVBASE", "JAVDB"},
		FastWinGrace:     20 * time.Millisecond,
	}, fanza, javdb, avbase)
	res, err := eng.ScrapeByNumber(context.Background(), "SSIS-001", nil)
	if err != nil || res.Conflict || res.Movie.PosterURL != "https://avbase.invalid/poster.jpg" {
		t.Fatalf("global fallback skipped AVBASE: err=%v res=%+v", err, res)
	}

	// 2. Lagging lower-priority source (JAVDB slow 3s) is cancelled immediately at FastWinGrace once FANZA + AVBASE settle.
	fastAV := &richFakeProvider{name: "AVBASE", movie: m}
	fastAV.movie.PosterURL = "https://avbase.invalid/poster.jpg"
	slowJDB := &richFakeProvider{name: "JAVDB", movie: m, delay: 3 * time.Second}
	slowJDB.movie.PosterURL = "https://javdb.invalid/poster.jpg"

	engFast := newEngine(t, Config{
		ProviderPriority: []string{"FANZA", "AVBASE", "JAVDB"},
		FastWinGrace:     30 * time.Millisecond,
	}, fanza, fastAV, slowJDB)
	start := time.Now()
	res, err = engFast.ScrapeByNumber(context.Background(), "SSIS-001", nil)
	if err != nil || res.Conflict || res.Movie.PosterURL != "https://avbase.invalid/poster.jpg" {
		t.Fatalf("unexpected error: err=%v res=%+v", err, res)
	}
	if elapsed := time.Since(start); elapsed > 600*time.Millisecond {
		t.Fatalf("lower-priority lagging source was not cancelled fast: took %v", elapsed)
	}
}

type blockingTranslator struct{ delay time.Duration }

func (b *blockingTranslator) Enabled() bool { return true }
func (b *blockingTranslator) TranslateTitle(ctx context.Context, text string, _ []string) (string, error) {
	select {
	case <-time.After(b.delay):
		return "ZH:" + text, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
func (b *blockingTranslator) TranslateSummary(ctx context.Context, text string, _ []string) (string, error) {
	return b.TranslateTitle(ctx, text, nil)
}

func TestV204Issue26VotesFanzaImagesAndTranslationHeadroom(t *testing.T) {
	// 1. FANZA API votes parsing (number and comma-formatted string) + no guessed images / no thumb->poster copy.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cid := r.URL.Query().Get("cid")
		item := map[string]any{
			"content_id": cid,
			"title":      "SSIS-001 Test",
			"date":       "2024-02-01",
			"review":     map[string]any{"average": "4.5", "count": "1,234"},
		}
		if cid == "ssis00002" {
			item["review"] = map[string]any{"average": 4.2, "count": 42}
			item["imageURL"] = map[string]string{
				"large": "https://img.example/cover.jpg",
				"small": "https://img.example/thumb.jpg",
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": map[string]any{"status": 200, "items": []any{item}},
		})
	}))
	defer srv.Close()

	p := providers.NewFanza(providers.Options{
		APIKey:    "k",
		APISecret: "s",
		Extra:     map[string]string{"api_base": srv.URL},
	})

	mv1, err := p.GetMovie(context.Background(), "ssis00001")
	if err != nil {
		t.Fatal(err)
	}
	if mv1.Votes != 1234 {
		t.Fatalf("Votes=%d want 1234", mv1.Votes)
	}
	if mv1.CoverURL != "" || mv1.ThumbURL != "" || mv1.PosterURL != "" || mv1.BigCoverURL != "" || mv1.HDPosterURL != "" {
		t.Fatalf("omitted imageURL must not fabricate pl.jpg/ps.jpg: %+v", mv1)
	}

	mv2, err := p.GetMovie(context.Background(), "ssis00002")
	if err != nil {
		t.Fatal(err)
	}
	if mv2.Votes != 42 || mv2.CoverURL != "https://img.example/cover.jpg" || mv2.ThumbURL != "https://img.example/thumb.jpg" || mv2.PosterURL != "" {
		t.Fatalf("unexpected mv2 votes/images: %+v", mv2)
	}

	// 2. Merger merges Votes by field/global priority and supports locking.
	mr := merger.Merge(context.Background(), merger.Config{
		ProviderPriority: []string{"JAVBUS", "FANZA"},
		FieldPriorities:  map[string][]string{"votes": {"FANZA", "JAVBUS"}},
	}, merger.Input{
		Identity: metadata.NewIdentity("SSIS-001"),
		Sources: []merger.Source{
			{Provider: "JAVBUS", Movie: metadata.Movie{ID: "SSIS-001", Number: "SSIS-001", Title: "Test", Votes: 10}},
			{Provider: "FANZA", Movie: metadata.Movie{ID: "ssis00002", Number: "SSIS-001", Title: "Test", Votes: 42}},
		},
	})
	if mr.Conflict || mr.Movie.Votes != 42 {
		t.Fatalf("merged Votes=%d want 42 (conflict=%v)", mr.Movie.Votes, mr.Conflict)
	}

	// 3. Merger translation timeout degrades gracefully inside caller deadline without expiring parent ctx.
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	mrSlow := merger.Merge(ctx, merger.Config{
		ProviderPriority: []string{"FANZA"},
		Translator:       &blockingTranslator{delay: 2 * time.Second},
		TranslateTimeout: 5 * time.Second,
	}, merger.Input{
		Identity: metadata.NewIdentity("SSIS-001"),
		Sources: []merger.Source{
			{Provider: "FANZA", Movie: metadata.Movie{ID: "ssis00002", Number: "SSIS-001", Title: "Original Title", Summary: "Original Summary"}},
		},
	})
	if ctx.Err() != nil {
		t.Fatalf("parent ctx expired during translation timeout: %v", ctx.Err())
	}
	if mrSlow.Movie.Title != "Original Title" || len(mrSlow.Warnings) == 0 {
		t.Fatalf("expected original title with translation warning, got title=%q warnings=%v", mrSlow.Movie.Title, mrSlow.Warnings)
	}
}

func TestV204Issue27StashDBURLNormalization(t *testing.T) {
	for _, suffix := range []string{"", "/", "/graphql", "/graphql/"} {
		t.Run("base_"+suffix, func(t *testing.T) {
			var paths []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				if r.URL.Path != "/graphql" {
					http.NotFound(w, r)
					return
				}
				var req struct{ Query string }
				_ = json.NewDecoder(r.Body).Decode(&req)
				scene := map[string]any{"id": "s1", "title": "Stash Scene", "date": "2024-01-01"}
				var data any = map[string]any{"findScene": scene}
				if strings.Contains(req.Query, "queryScenes(") {
					data = map[string]any{"queryScenes": map[string]any{"scenes": []any{scene}}}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
			}))
			defer srv.Close()

			p := providers.NewStashDB(providers.Options{BaseURL: srv.URL + suffix, APIKey: "k"})
			cands, err := p.Search(context.Background(), providers.Query{Text: "Stash Scene"})
			if err != nil || len(cands) != 1 {
				t.Fatalf("search failed: err=%v cands=%+v paths=%v", err, cands, paths)
			}
			if cands[0].Homepage != srv.URL+"/scenes/s1" {
				t.Fatalf("Homepage=%q want %q", cands[0].Homepage, srv.URL+"/scenes/s1")
			}
			mv, err := p.GetMovie(context.Background(), "s1")
			if err != nil || mv.Homepage != srv.URL+"/scenes/s1" {
				t.Fatalf("GetMovie failed: err=%v mv=%+v", err, mv)
			}
			for _, path := range paths {
				if path != "/graphql" {
					t.Fatalf("unexpected GraphQL path %q", path)
				}
			}
		})
	}
}

func TestV204Issue28StashDBFingerprintProvenance(t *testing.T) {
	var fpHit atomic.Bool
	var detailTitle atomic.Value
	detailTitle.Store("Western Film Part 10")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Query string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "findScenesBySceneFingerprints("):
			if fpHit.Load() {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{"findScenesBySceneFingerprints": [][]map[string]any{{{"id": "fp1", "title": "Unrelated Name By Hash"}}}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"findScenesBySceneFingerprints": [][]any{{}}},
			})
		case strings.Contains(req.Query, "queryScenes("):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"queryScenes": map[string]any{"scenes": []map[string]any{{"id": "txt1", "title": "Western Film Part 1"}}}},
			})
		case strings.Contains(req.Query, "findScene("):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"findScene": map[string]any{"id": "fp1", "title": detailTitle.Load().(string)}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := providers.NewStashDB(providers.Options{BaseURL: srv.URL, APIKey: "k"})

	// 1. Direct provider: byText fallback sets FingerprintMatched=false; byFingerprint hit sets FingerprintMatched=true.
	candsMiss, err := p.Search(context.Background(), providers.Query{Oshash: "00001111", Text: "Western Film Part 1"})
	if err != nil || len(candsMiss) != 1 || candsMiss[0].FingerprintMatched {
		t.Fatalf("fallback candidate must have FingerprintMatched=false: err=%v cands=%+v", err, candsMiss)
	}
	fpHit.Store(true)
	candsHit, err := p.Search(context.Background(), providers.Query{Oshash: "00001111", Text: "Western Film Part 1"})
	if err != nil || len(candsHit) != 1 || !candsHit[0].FingerprintMatched {
		t.Fatalf("fingerprint candidate must have FingerprintMatched=true: err=%v cands=%+v", err, candsHit)
	}

	// 2. Engine with unmatched fingerprint: byText fallback candidate matches Part 1, detail returns Part 10 -> MUST conflict!
	fpHit.Store(false)
	eng := newEngine(t, Config{ProviderPriority: []string{"STASHDB"}}, p)
	resMiss, err := eng.ScrapeFilename(context.Background(), "Western Film Part 1.mp4", &ScrapeOptions{Oshash: "00001111", NoCache: true})
	if err != nil || !resMiss.Conflict {
		t.Fatalf("expected detail conflict on fingerprint-miss byText fallback, got err=%v res=%+v", err, resMiss)
	}

	// 3. Engine with real fingerprint match bypasses text relevance even when title differs from filename.
	fpHit.Store(true)
	detailTitle.Store("Unrelated Name By Hash")
	resHit, err := eng.ScrapeFilename(context.Background(), "Western Film Part 1.mp4", &ScrapeOptions{Oshash: "00001111", NoCache: true})
	if err != nil || resHit.Conflict || resHit.Movie.Title != "Unrelated Name By Hash" {
		t.Fatalf("expected genuine fingerprint match to succeed, got err=%v res=%+v", err, resHit)
	}
	_ = fmt.Sprintf("verified")
}
