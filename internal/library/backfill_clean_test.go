package library

import (
	"context"
	"encoding/json"
	"image/color"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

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
