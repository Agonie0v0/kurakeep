package library

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"image/color"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/artwork"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

type spyZeroScrapeProvider struct {
	calls atomic.Int32
}

func (p *spyZeroScrapeProvider) Name() string { return "SPY" }
func (p *spyZeroScrapeProvider) Search(_ context.Context, _ providers.Query) ([]metadata.SearchCandidate, error) {
	p.calls.Add(1)
	return nil, metadata.ErrNotFound
}
func (p *spyZeroScrapeProvider) GetMovie(_ context.Context, _ string) (*metadata.Movie, error) {
	p.calls.Add(1)
	return nil, metadata.ErrNotFound
}

func TestBackfillCleanPipelineSkipsScraperAndDerivesThumbAndNFOOffline(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	rootDir := t.TempDir()
	workDir := filepath.Join(rootDir, "OnlyFans", "Nana taipei")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "01.mp4"), makeFakeMP4(), 0o644); err != nil {
		t.Fatal(err)
	}
	// Existing poster.jpg & fanart.jpg on disk; missing thumb.jpg and movie.nfo!
	if err := os.WriteFile(filepath.Join(workDir, "poster.jpg"), makeTestJPEG(600, 900, color.RGBA{180, 70, 90, 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "fanart.jpg"), makeTestJPEG(1280, 720, color.RGBA{40, 120, 200, 255}), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = rootDir
	cfg.Categories = []config.CategoryConfig{{
		ID:         "onlyfans",
		Name:       "OnlyFans",
		Enabled:    true,
		Pipeline:   config.PipelineClean,
		InboxDir:   "/inbox/OnlyFans",
		LibraryDir: "/OnlyFans",
	}}
	cfg.Artwork.Enabled = true
	cfg.Artwork.Mode = config.ArtworkModeCloud
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	spyProv := &spyZeroScrapeProvider{}
	svc := New(
		database,
		cover.NewService(t.TempDir()),
		func(c config.AppConfig) (storage.Client, error) {
			return storage.NewLocalClient(rootDir)
		},
		Options{
			ScraperFactory: func(c config.AppConfig) (*scraper.Engine, error) {
				eng, err := scraper.New(scraper.Config{
					TimeoutSec:       5,
					ProviderPriority: []string{"SPY"},
				})
				if err != nil {
					return nil, err
				}
				eng.Register(spyProv)
				return eng, nil
			},
		},
	)

	root, err := svc.AddRoot(ctx, RootInput{
		Name:         "OnlyFans库",
		Backend:      config.BackendLocal,
		CategoryID:   "onlyfans",
		RootKind:     "library",
		RootPath:     "/OnlyFans",
		OrganizeMode: config.OrganizeModeInplace,
	})
	if err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatalf("ScanRoot: %v", err)
	}

	// Verify initial missing summary sees missing NFO and thumb, while poster/fanart exist.
	sumBefore, err := svc.GetBackfillSummary(ctx, root.ID, "")
	if err != nil {
		t.Fatalf("GetBackfillSummary before: %v", err)
	}
	if sumBefore.TotalItems != 1 || sumBefore.MissingByKind["nfo"] != 1 || sumBefore.MissingByKind["thumb"] != 1 || sumBefore.MissingByKind["poster"] != 0 {
		t.Fatalf("unexpected summary before backfill: %+v", sumBefore)
	}

	// Run backfill including online-only kinds (extrafanart/trailer/subtitle) to confirm clean skip!
	res, err := svc.RunBackfill(ctx, BackfillOptions{
		RootID: root.ID,
		Kinds:  []string{"nfo", "poster", "thumb", "fanart", "extrafanart", "trailer", "subtitle"},
	})
	if err != nil {
		t.Fatalf("RunBackfill: %v", err)
	}
	if spyProv.calls.Load() != 0 {
		t.Fatalf("expected 0 scraper calls for clean-pipeline unnumbered item, got %d", spyProv.calls.Load())
	}
	if res.Progress.Succeeded != 1 || res.Progress.Failed != 0 || len(res.Jobs) != 1 {
		t.Fatalf("expected 1 succeeded 0 failed, got progress=%+v jobs=%+v", res.Progress, res.Jobs)
	}
	if res.Jobs[0].Status != "done" {
		t.Fatalf("expected job status=done, got %+v", res.Jobs[0])
	}

	// Verify step states recorded skipped for scrape/extrafanart/trailer/subtitle and done for thumb/nfo.
	var st jobStepState
	if err := json.Unmarshal([]byte(res.Jobs[0].ResultJSON), &st); err != nil {
		t.Fatalf("decode ResultJSON: %v", err)
	}
	if st.Steps["scrape"] != "skipped" || st.Steps["thumb"] != "done" || st.Steps["nfo"] != "done" || st.Steps["trailer"] != "skipped" {
		t.Fatalf("unexpected step states: %+v", st.Steps)
	}

	// Verify thumb.jpg and movie.nfo were actually written on disk!
	if _, err := os.Stat(filepath.Join(workDir, "thumb.jpg")); err != nil {
		t.Fatalf("expected derived thumb.jpg on disk: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workDir, "movie.nfo")); err != nil {
		t.Fatalf("expected generated movie.nfo on disk: %v", err)
	}

	// Verify ListJobs hydrates readable ItemTitle and TargetDir from media_items.
	listed, err := svc.ListJobs(ctx, "", 20)
	if err != nil || len(listed) != 1 {
		t.Fatalf("ListJobs: len=%d err=%v", len(listed), err)
	}
	if listed[0].ItemTitle == "" || listed[0].TargetDir != "/OnlyFans/Nana taipei" {
		t.Fatalf("expected hydrated non-empty ItemTitle and TargetDir='/OnlyFans/Nana taipei', got %+v", listed[0])
	}

	// Verify ClearScrapeJobs removes completed/failed jobs while keeping running jobs intact.
	runningJob := &db.ScrapeJob{
		JobKey:      "backfill:running:keep",
		MediaItemID: listed[0].MediaItemID,
		SourceKey:   listed[0].SourceKey,
		CategoryID:  "onlyfans",
		Status:      "running",
		Step:        "thumb",
		Attempts:    1,
		MaxAttempts: 3,
	}
	if err := database.CreateScrapeJob(ctx, runningJob); err != nil {
		t.Fatal(err)
	}
	deleted, err := database.ClearScrapeJobs(ctx, "")
	if err != nil {
		t.Fatalf("ClearScrapeJobs: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("expected 1 cleared non-running job, got %d", deleted)
	}
	remaining, err := svc.ListJobs(ctx, "", 20)
	if err != nil || len(remaining) != 1 || remaining[0].Status != "running" {
		t.Fatalf("expected only running job to remain, got %+v err=%v", remaining, err)
	}
}

// makeTestWebP returns a valid 1x1 lossless WebP image decodable by golang.org/x/image/webp.
func makeTestWebP(t *testing.T) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString("UklGRh4AAABXRUJQVlA4TBEAAAAvAAAAAAfQ//73v/+BiOh/AAA=")
	if err != nil {
		t.Fatalf("decode test webp base64: %v", err)
	}
	return b
}

func TestBackfillOfflineWebPPosterDerivesThumbAndFanart(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	rootDir := t.TempDir()
	workDir := filepath.Join(rootDir, "OnlyFans", "WebPCreator")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "01.mp4"), makeFakeMP4(), 0o644); err != nil {
		t.Fatal(err)
	}
	// Save real WebP bytes under poster.jpg; thumb.jpg and fanart.jpg are missing.
	if err := os.WriteFile(filepath.Join(workDir, "poster.jpg"), makeTestWebP(t), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = rootDir
	cfg.Categories = []config.CategoryConfig{{
		ID:         "onlyfans",
		Name:       "OnlyFans",
		Enabled:    true,
		Pipeline:   config.PipelineClean,
		InboxDir:   "/inbox/OnlyFans",
		LibraryDir: "/OnlyFans",
	}}
	cfg.Artwork.Enabled = true
	cfg.Artwork.Mode = config.ArtworkModeCloud
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	svc := New(
		database,
		cover.NewService(t.TempDir()),
		func(c config.AppConfig) (storage.Client, error) {
			return storage.NewLocalClient(rootDir)
		},
		Options{},
	)
	root, err := svc.AddRoot(ctx, RootInput{
		Name:         "OnlyFansWebP",
		Backend:      config.BackendLocal,
		CategoryID:   "onlyfans",
		RootKind:     "library",
		RootPath:     "/OnlyFans",
		OrganizeMode: config.OrganizeModeInplace,
	})
	if err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatalf("ScanRoot: %v", err)
	}

	res, err := svc.RunBackfill(ctx, BackfillOptions{
		RootID: root.ID,
		Kinds:  []string{"thumb", "fanart"},
	})
	if err != nil {
		t.Fatalf("RunBackfill: %v", err)
	}
	if res.Progress.Succeeded != 1 || res.Progress.Failed != 0 || len(res.Jobs) != 1 || res.Jobs[0].Status != "done" {
		t.Fatalf("expected WebP offline backfill to succeed, got progress=%+v jobs=%+v", res.Progress, res.Jobs)
	}

	for _, name := range []string{"thumb.jpg", "fanart.jpg"} {
		raw, rerr := os.ReadFile(filepath.Join(workDir, name))
		if rerr != nil {
			t.Fatalf("expected generated %s: %v", name, rerr)
		}
		if _, derr := artwork.DecodeImage(raw); derr != nil {
			t.Fatalf("generated %s is not a valid image: %v", name, derr)
		}
	}
}

type staticMovieProvider struct {
	movie metadata.Movie
}

func (p *staticMovieProvider) Name() string { return "STATIC" }
func (p *staticMovieProvider) Search(_ context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
	return []metadata.SearchCandidate{{
		Provider: "STATIC",
		ID:       p.movie.ID,
		Number:   p.movie.Number,
		Title:    p.movie.Title,
	}}, nil
}
func (p *staticMovieProvider) GetMovie(_ context.Context, _ string) (*metadata.Movie, error) {
	cp := p.movie
	return &cp, nil
}

func TestBackfillScrapeArtwork403SurfacesRealErrorInJob(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "hotlink forbidden", http.StatusForbidden)
	}))
	defer imgSrv.Close()

	rootDir := t.TempDir()
	workDir := filepath.Join(rootDir, "JAV", "SSIS-403")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "SSIS-403.mp4"), makeFakeMP4(), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = rootDir
	cfg.Categories = []config.CategoryConfig{{
		ID:         "jav",
		Name:       "JAV",
		Enabled:    true,
		Pipeline:   config.PipelineScrape,
		InboxDir:   "/inbox/JAV",
		LibraryDir: "/JAV",
	}}
	cfg.Artwork.Enabled = true
	cfg.Artwork.Mode = config.ArtworkModeCloud
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	dl := artwork.NewDownloader()
	dl.AllowHosts = []string{"127.0.0.1"}

	prov := &staticMovieProvider{
		movie: metadata.Movie{
			ID:        "SSIS-403",
			Number:    "SSIS-403",
			Title:     "Forbidden Cover Test",
			Provider:  "STATIC",
			PosterURL: imgSrv.URL + "/poster.jpg",
			CoverURL:  imgSrv.URL + "/cover.jpg",
		},
	}
	svc := New(
		database,
		cover.NewService(t.TempDir()),
		func(c config.AppConfig) (storage.Client, error) {
			return storage.NewLocalClient(rootDir)
		},
		Options{
			Images: dl,
			ScraperFactory: func(c config.AppConfig) (*scraper.Engine, error) {
				eng, err := scraper.New(scraper.Config{
					TimeoutSec:       5,
					ProviderPriority: []string{"STATIC"},
				})
				if err != nil {
					return nil, err
				}
				eng.Register(prov)
				return eng, nil
			},
		},
	)

	root, err := svc.AddRoot(ctx, RootInput{
		Name:         "JAV库",
		Backend:      config.BackendLocal,
		CategoryID:   "jav",
		RootKind:     "library",
		RootPath:     "/JAV",
		OrganizeMode: config.OrganizeModeInplace,
	})
	if err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatalf("ScanRoot: %v", err)
	}

	res, err := svc.RunBackfill(ctx, BackfillOptions{
		RootID: root.ID,
		Kinds:  []string{"thumb"},
	})
	if err != nil {
		t.Fatalf("RunBackfill: %v", err)
	}
	if len(res.Jobs) != 1 || res.Jobs[0].Status != "failed" {
		t.Fatalf("expected 1 failed job, got %+v", res.Jobs)
	}
	errMsg := res.Jobs[0].ErrorMsg
	if !strings.Contains(errMsg, "no thumb image URL or download failed") {
		t.Fatalf("expected recognizable prefix in error_msg, got %q", errMsg)
	}
	if !strings.Contains(errMsg, "403") {
		t.Fatalf("expected real 403 reason surfaced in scrape_jobs.error_msg, got %q", errMsg)
	}
}

func TestFetchRemoteArtworkImagesFallsBackToScraperEngine(t *testing.T) {
	ctx := context.Background()
	posterBytes := makeTestJPEG(300, 450, color.RGBA{200, 50, 60, 255})
	fanartBytes := makeTestWebP(t)

	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/poster.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(posterBytes)
		case "/fanart.webp":
			w.Header().Set("Content-Type", "image/webp")
			_, _ = w.Write(fanartBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer imgSrv.Close()

	var factoryCalls atomic.Int32
	svc := New(
		nil,
		nil,
		nil,
		Options{
			// Do NOT set Images so s.customImages == false and default artwork.Downloader blocks 127.0.0.1,
			// triggering the ScraperFactory fallback.
			ScraperFactory: func(c config.AppConfig) (*scraper.Engine, error) {
				factoryCalls.Add(1)
				return scraper.New(scraper.Config{
					TimeoutSec:             5,
					AllowPrivateImageHosts: true,
				})
			},
		},
	)

	cfg := config.DefaultConfig()
	cfg.Scraper.ProxyURL = ""
	mv := &metadata.Movie{
		PosterURL: imgSrv.URL + "/poster.jpg",
		CoverURL:  imgSrv.URL + "/fanart.webp",
	}

	posterImg, fanartImg, posterURL, fanartURL, warnings := svc.fetchRemoteArtworkImages(ctx, cfg, mv, false)
	if posterImg == nil || fanartImg == nil {
		t.Fatalf("expected fallback to fetch and decode both images, got poster=%v fanart=%v warnings=%v", posterImg != nil, fanartImg != nil, warnings)
	}
	if posterURL != mv.PosterURL || fanartURL != mv.CoverURL {
		t.Fatalf("unexpected resolved URLs: poster=%q fanart=%q", posterURL, fanartURL)
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings after fallback success, got %v", warnings)
	}
	if factoryCalls.Load() != 1 {
		t.Fatalf("expected ScraperFactory to be called exactly once, got %d", factoryCalls.Load())
	}
}
