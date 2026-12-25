package engine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/library"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestNFOFileModeScrapeDelivery(t *testing.T) {
	ctx := context.Background()

	t.Run("video_mode_writes_stem_nfo_and_preserves_existing_movie_nfo_locks", func(t *testing.T) {
		database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
		if err != nil {
			t.Fatalf("db.Open: %v", err)
		}
		defer database.Close()

		cloudRoot := t.TempDir()
		strmRoot := t.TempDir()
		client, err := storage.NewLocalClient(cloudRoot)
		if err != nil {
			t.Fatalf("NewLocalClient: %v", err)
		}
		targetDirID, err := storage.EnsureDir(ctx, client, "/", "library/jav/ActorA/SSIS-001", nil)
		if err != nil {
			t.Fatalf("EnsureDir: %v", err)
		}

		// Pre-existing movie.nfo in local STRM dir (from before switching to video mode) with locked title & custom tag.
		localTargetDir := filepath.Join(strmRoot, "ActorA", "SSIS-001")
		if err := os.MkdirAll(localTargetDir, 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		existingNFO := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<movie>
  <title>手动锁定标题</title>
  <customtag>keep-this-tag</customtag>
</movie>`
		if err := os.WriteFile(filepath.Join(localTargetDir, "movie.nfo"), []byte(existingNFO), 0o644); err != nil {
			t.Fatalf("WriteFile existing movie.nfo: %v", err)
		}

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendLocal
		cfg.LocalRoot = cloudRoot
		cfg.JavLibrary = "/library/jav"
		cfg.Cover.LocalStrmRoot = strmRoot
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = true
		cfg.Artwork.Mode = config.ArtworkModeBoth
		cfg.Artwork.OverwritePolicy = config.OverwriteReplace
		cfg.Artwork.NFOFileMode = config.NFOFileModeVideo
		cfg.Subtitle.Enabled = false
		cfg.Normalize()

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return client, nil }),
			WithCoverService(cover.NewService(t.TempDir())),
			WithNowFunc(func() time.Time { return time.Unix(1700040000, 0) }),
		)

		hist := &db.HistoryItem{
			RunID:        1,
			Ts:           1700040000,
			MediaType:    "jav",
			Action:       "ingested",
			OriginalName: "SSIS-001-C.mp4",
			SourcePath:   "/inbox/SSIS-001-C.mp4",
			JavNumber:    "SSIS-001",
			TargetDir:    "/library/jav/ActorA/SSIS-001",
			TargetDirID:  targetDirID,
			StorageScope: storageInstanceID(cfg, client),
			KeptFiles:    []string{"SSIS-001-C.mp4"},
		}
		if err := database.InsertHistory(ctx, hist); err != nil {
			t.Fatalf("InsertHistory: %v", err)
		}
		mediaItemID, err := database.MediaItemIDForHistory(ctx, hist.ID, hist.StorageScope)
		if err != nil || mediaItemID <= 0 {
			t.Fatalf("MediaItemIDForHistory: id=%d err=%v", mediaItemID, err)
		}

		cat, _ := cfg.CategoryByID("jav")
		st := &scrapeJobState{
			HistoryID:        hist.ID,
			TargetDir:        hist.TargetDir,
			RelDir:           "ActorA/SSIS-001",
			TargetDirID:      targetDirID,
			PrimaryVideoName: "SSIS-001-C.mp4",
			OriginalName:     "SSIS-001-C.mp4",
			CategoryID:       "jav",
			Number:           "SSIS-001",
			Movie: &metadata.Movie{
				ID:           "ssis001",
				Number:       "SSIS-001",
				Title:        "新刮削标题",
				Provider:     "JAVDB",
				LockedFields: []string{"title"},
			},
		}

		if err := eng.executeScrapeAssetDelivery(ctx, cfg, cat, 1, hist, st, nil, client, nil); err != nil {
			t.Fatalf("executeScrapeAssetDelivery: %v", err)
		}

		localStemPath := filepath.Join(localTargetDir, "SSIS-001-C.nfo")
		rawLocal, err := os.ReadFile(localStemPath)
		if err != nil {
			t.Fatalf("expected local SSIS-001-C.nfo: %v", err)
		}
		if !strings.Contains(string(rawLocal), "<title>手动锁定标题</title>") || !strings.Contains(string(rawLocal), "<customtag>keep-this-tag</customtag>") {
			t.Fatalf("expected locked title & custom tag preserved from existing movie.nfo, got:\n%s", string(rawLocal))
		}

		cloudStemPath := filepath.Join(cloudRoot, "library", "jav", "ActorA", "SSIS-001", "SSIS-001-C.nfo")
		if _, err := os.Stat(cloudStemPath); err != nil {
			t.Fatalf("expected cloud SSIS-001-C.nfo: %v", err)
		}
		if _, err := os.Stat(filepath.Join(cloudRoot, "library", "jav", "ActorA", "SSIS-001", "movie.nfo")); !os.IsNotExist(err) {
			t.Fatalf("did not expect cloud movie.nfo in video mode, stat err=%v", err)
		}
		if !slices.Contains(hist.KeptFiles, "SSIS-001-C.nfo") {
			t.Fatalf("expected SSIS-001-C.nfo in hist.KeptFiles, got %v", hist.KeptFiles)
		}
		assets, err := database.ListMediaAssets(ctx, mediaItemID)
		if err != nil {
			t.Fatalf("ListMediaAssets: %v", err)
		}
		foundNFO := false
		for _, a := range assets {
			if a.Kind == "nfo" && strings.HasSuffix(a.LocalPath, "/SSIS-001-C.nfo") {
				foundNFO = true
			}
		}
		if !foundNFO {
			t.Fatalf("expected nfo media_asset referencing SSIS-001-C.nfo, got %+v", assets)
		}
	})

	t.Run("movie_mode_default_writes_movie_nfo", func(t *testing.T) {
		database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
		if err != nil {
			t.Fatalf("db.Open: %v", err)
		}
		defer database.Close()

		strmRoot := t.TempDir()
		cfg := config.DefaultConfig()
		cfg.Cover.LocalStrmRoot = strmRoot
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = true
		cfg.Artwork.Mode = config.ArtworkModeLocalStrm
		cfg.Artwork.NFOFileMode = config.NFOFileModeMovie
		cfg.Subtitle.Enabled = false
		cfg.Normalize()

		eng := New(database, NewHub(),
			WithCoverService(cover.NewService(t.TempDir())),
			WithNowFunc(func() time.Time { return time.Unix(1700040000, 0) }),
		)

		hist := &db.HistoryItem{ID: 1, MediaType: "jav", TargetDir: "/library/jav/ActorA/SSIS-002"}
		cat, _ := cfg.CategoryByID("jav")
		st := &scrapeJobState{
			HistoryID:        1,
			TargetDir:        hist.TargetDir,
			RelDir:           "ActorA/SSIS-002",
			PrimaryVideoName: "SSIS-002-C.mp4",
			CategoryID:       "jav",
			Number:           "SSIS-002",
			Movie:            &metadata.Movie{ID: "ssis002", Number: "SSIS-002", Title: "Movie Mode Title", Provider: "JAVDB"},
		}
		if err := eng.executeScrapeAssetDelivery(ctx, cfg, cat, 1, hist, st, nil, nil, nil); err != nil {
			t.Fatalf("executeScrapeAssetDelivery: %v", err)
		}
		if _, err := os.Stat(filepath.Join(strmRoot, "ActorA", "SSIS-002", "movie.nfo")); err != nil {
			t.Fatalf("expected movie.nfo in movie mode: %v", err)
		}
		if _, err := os.Stat(filepath.Join(strmRoot, "ActorA", "SSIS-002", "SSIS-002-C.nfo")); !os.IsNotExist(err) {
			t.Fatalf("did not expect SSIS-002-C.nfo in movie mode")
		}
	})
}

func TestNFOFileModeCNCoverFlow(t *testing.T) {
	ctx := context.Background()

	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer database.Close()

	cloudRoot := t.TempDir()
	strmRoot := t.TempDir()
	client, err := storage.NewLocalClient(cloudRoot)
	if err != nil {
		t.Fatalf("NewLocalClient: %v", err)
	}
	if _, err := storage.EnsureDir(ctx, client, "/", "inbox/cn/精彩国产大片", nil); err != nil {
		t.Fatalf("EnsureDir inbox: %v", err)
	}
	if _, err := storage.EnsureDir(ctx, client, "/", "library/cn", nil); err != nil {
		t.Fatalf("EnsureDir lib: %v", err)
	}
	srcVid := filepath.Join(cloudRoot, "inbox", "cn", "精彩国产大片", "精彩国产大片.mp4")
	if err := os.WriteFile(srcVid, make([]byte, 2048), 0o644); err != nil {
		t.Fatalf("write video: %v", err)
	}
	oldTime := time.Unix(1700000000, 0)
	_ = os.Chtimes(srcVid, oldTime, oldTime)
	_ = os.Chtimes(filepath.Dir(srcVid), oldTime, oldTime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = cloudRoot
	cfg.CnInbox = "/inbox/cn"
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 0
	cfg.Engine.SettleMinutes = 0
	cfg.Cover.Enabled = false
	cfg.Cover.GenerateNfo = true
	cfg.Cover.Mode = config.CoverModeBoth
	cfg.Cover.LocalStrmRoot = strmRoot
	cfg.Artwork.NFOFileMode = config.NFOFileModeVideo
	cfg.Normalize()
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return client, nil }),
		WithCoverService(cover.NewService(t.TempDir())),
		WithNowFunc(func() time.Time { return time.Unix(1700050000, 0) }),
		WithOpDelayOverride(0, 0),
	)

	dry := false
	rec, err := eng.RunOnce(ctx, &dry, "manual")
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if rec.CnCount != 1 {
		t.Fatalf("expected CnCount=1, got %+v", rec)
	}

	// Verify <video_stem>.nfo written in both local STRM and cloud, and NO movie.nfo.
	localNFO := filepath.Join(strmRoot, "精彩国产大片", "精彩国产大片.nfo")
	if _, err := os.Stat(localNFO); err != nil {
		t.Fatalf("expected local 精彩国产大片.nfo: %v", err)
	}
	if _, err := os.Stat(filepath.Join(strmRoot, "精彩国产大片", "movie.nfo")); !os.IsNotExist(err) {
		t.Fatalf("did not expect local movie.nfo in video mode")
	}
	cloudNFO := filepath.Join(cloudRoot, "library", "cn", "精彩国产大片", "精彩国产大片.nfo")
	if _, err := os.Stat(cloudNFO); err != nil {
		t.Fatalf("expected cloud 精彩国产大片.nfo: %v", err)
	}

	hists, err := database.ListAllHistoryForExport(ctx, db.HistoryFilter{MediaType: "cn", Action: "ingested"})
	if err != nil || len(hists) != 1 {
		t.Fatalf("ListAllHistoryForExport: len=%d err=%v", len(hists), err)
	}
	if !slices.Contains(hists[0].KeptFiles, "精彩国产大片.nfo") {
		t.Fatalf("expected 精彩国产大片.nfo in KeptFiles, got %v", hists[0].KeptFiles)
	}

	// Verify single-video nested subdir in video mode also writes <sub_video_stem>.nfo instead of movie.nfo.
	t.Run("nested_single_video_subdir_uses_video_stem_nfo", func(t *testing.T) {
		db2, err := db.Open(filepath.Join(t.TempDir(), "test2.db"))
		if err != nil {
			t.Fatalf("db.Open: %v", err)
		}
		defer db2.Close()

		cloudRoot2 := t.TempDir()
		strmRoot2 := t.TempDir()
		client2, err := storage.NewLocalClient(cloudRoot2)
		if err != nil {
			t.Fatalf("NewLocalClient: %v", err)
		}
		for _, sub := range []string{"inbox/cn/合集测试/温泉旅行", "inbox/cn/合集测试/睡衣特辑", "library/cn"} {
			if _, err := storage.EnsureDir(ctx, client2, "/", sub, nil); err != nil {
				t.Fatalf("EnsureDir %s: %v", sub, err)
			}
		}
		v1 := filepath.Join(cloudRoot2, "inbox", "cn", "合集测试", "温泉旅行", "温泉片段.mp4")
		v2 := filepath.Join(cloudRoot2, "inbox", "cn", "合集测试", "睡衣特辑", "睡衣片段.mp4")
		for _, p := range []string{v1, v2} {
			if err := os.WriteFile(p, make([]byte, 2048), 0o644); err != nil {
				t.Fatalf("write %s: %v", p, err)
			}
			_ = os.Chtimes(p, oldTime, oldTime)
			_ = os.Chtimes(filepath.Dir(p), oldTime, oldTime)
		}
		_ = os.Chtimes(filepath.Join(cloudRoot2, "inbox", "cn", "合集测试"), oldTime, oldTime)

		cfg2 := config.DefaultConfig()
		cfg2.Backend = config.BackendLocal
		cfg2.LocalRoot = cloudRoot2
		cfg2.CnInbox = "/inbox/cn"
		cfg2.CnLibrary = "/library/cn"
		cfg2.Engine.DryRun = false
		cfg2.Engine.MinVideoMB = 0
		cfg2.Engine.SettleMinutes = 0
		cfg2.Cover.Enabled = false
		cfg2.Cover.GenerateNfo = true
		cfg2.Cover.Mode = config.CoverModeBoth
		cfg2.Cover.LocalStrmRoot = strmRoot2
		cfg2.Artwork.NFOFileMode = config.NFOFileModeVideo
		cfg2.Normalize()
		if err := db2.SaveConfig(ctx, cfg2); err != nil {
			t.Fatalf("SaveConfig: %v", err)
		}

		eng2 := New(db2, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return client2, nil }),
			WithCoverService(cover.NewService(t.TempDir())),
			WithNowFunc(func() time.Time { return time.Unix(1700050000, 0) }),
			WithOpDelayOverride(0, 0),
		)
		dry2 := false
		rec2, err := eng2.RunOnce(ctx, &dry2, "manual")
		if err != nil {
			t.Fatalf("RunOnce: %v", err)
		}
		if rec2.CnCount != 1 {
			t.Fatalf("expected CnCount=1, got %+v", rec2)
		}
		for _, pair := range [][2]string{
			{"温泉旅行", "温泉片段.nfo"},
			{"睡衣特辑", "睡衣片段.nfo"},
		} {
			if _, err := os.Stat(filepath.Join(strmRoot2, "合集测试", pair[0], pair[1])); err != nil {
				t.Fatalf("expected local %s/%s: %v", pair[0], pair[1], err)
			}
			if _, err := os.Stat(filepath.Join(strmRoot2, "合集测试", pair[0], "movie.nfo")); !os.IsNotExist(err) {
				t.Fatalf("did not expect movie.nfo in nested subdir %s in video mode", pair[0])
			}
			if _, err := os.Stat(filepath.Join(cloudRoot2, "library", "cn", "合集测试", pair[0], pair[1])); err != nil {
				t.Fatalf("expected cloud %s/%s: %v", pair[0], pair[1], err)
			}
		}
	})
}

func TestNFOFileModeLibraryReadWriteAndScan(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(filepath.Join(t.TempDir(), "lib.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer database.Close()

	libRoot := t.TempDir()
	itemDir := filepath.Join(libRoot, "SSIS-555")
	if err := os.MkdirAll(itemDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(itemDir, "SSIS-555-C.mp4"), []byte("video"), 0o644); err != nil {
		t.Fatalf("write video: %v", err)
	}
	// Start with legacy movie.nfo only.
	legacyXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><movie><title>旧版标题</title><num>SSIS-555</num></movie>`
	if err := os.WriteFile(filepath.Join(itemDir, "movie.nfo"), []byte(legacyXML), 0o644); err != nil {
		t.Fatalf("write movie.nfo: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = libRoot
	cfg.Artwork.Mode = config.ArtworkModeCloud
	cfg.Artwork.NFOFileMode = config.NFOFileModeVideo
	cfg.Normalize()
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	svc := library.New(database, cover.NewService(t.TempDir()), nil, library.Options{})
	root, err := svc.AddRoot(ctx, library.RootInput{
		Name:       "JAV",
		Backend:    config.BackendLocal,
		RootPath:   libRoot,
		CategoryID: "jav",
	})
	if err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatalf("ScanRoot: %v", err)
	}

	items, _, err := svc.ListItems(ctx, db.MediaFilter{PageSize: 10})
	if err != nil || len(items) != 1 {
		t.Fatalf("ListItems: len=%d err=%v", len(items), err)
	}
	itemID := items[0].ID

	// Reading NFO & artwork("nfo") before re-saving falls back to legacy movie.nfo.
	nfoView, err := svc.GetNFO(ctx, itemID)
	if err != nil || !strings.Contains(nfoView.XML, "旧版标题") {
		t.Fatalf("GetNFO fallback failed: view=%+v err=%v", nfoView, err)
	}
	rawArt, _, err := svc.GetArtworkBytes(ctx, itemID, "nfo")
	if err != nil || !strings.Contains(string(rawArt), "旧版标题") {
		t.Fatalf("GetArtworkBytes(nfo) fallback failed: raw=%q err=%v", string(rawArt), err)
	}

	// Saving NFO in video mode writes SSIS-555-C.nfo.
	updatedXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><movie><title>新版同名标题</title><num>SSIS-555</num></movie>`
	detail, err := svc.SaveNFO(ctx, itemID, updatedXML)
	if err != nil || detail == nil || detail.NFODelivery == nil || detail.NFODelivery.Status != "synced" {
		t.Fatalf("SaveNFO failed: detail=%+v err=%v", detail, err)
	}
	stemBytes, err := os.ReadFile(filepath.Join(itemDir, "SSIS-555-C.nfo"))
	if err != nil || !strings.Contains(string(stemBytes), "新版同名标题") {
		t.Fatalf("expected SSIS-555-C.nfo with updated title, err=%v content=%q", err, string(stemBytes))
	}

	// Subsequent ScanRoot in video mode prefers SSIS-555-C.nfo over stale movie.nfo.
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatalf("second ScanRoot: %v", err)
	}
	reloaded, err := svc.GetItemDetail(ctx, itemID)
	if err != nil || reloaded.Item.Title != "新版同名标题" {
		t.Fatalf("expected ScanRoot to prefer SSIS-555-C.nfo, got title=%q err=%v", reloaded.Item.Title, err)
	}
}

func TestFreeTextScrapeNonJAVCustomPluginHit(t *testing.T) {
	ctx := context.Background()
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/library/cn"
	cfg.Scraper.Enabled = true
	cfg.Normalize()

	cnCat := config.CategoryConfig{
		ID:               "cn",
		Name:             "国产",
		Enabled:          true,
		Pipeline:         config.PipelineScrape,
		Scraper:          config.ScraperBuiltin,
		ScraperProviders: []string{"MY_TXVLOG"},
		LibraryDir:       "/library/cn",
		MatchRules:       config.CategoryMatchRule{Builtin: config.MatchBuiltinCn},
	}
	cfg.Categories = []config.CategoryConfig{cnCat}

	sc, err := scraper.New(scraper.Config{
		ProviderPriority: []string{"MY_TXVLOG"},
		MaxSources:       1,
		FastWinGrace:     20 * time.Millisecond,
		Providers:        disabledBuiltinProviderMap(),
	})
	if err != nil {
		t.Fatalf("scraper.New: %v", err)
	}
	var gotQuery string
	sc.Register(&mockScraperProvider{
		name: "MY_TXVLOG",
		search: func(ctx context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
			gotQuery = firstNonEmpty(q.Text, q.Number)
			return []metadata.SearchCandidate{
				{ID: "tx-100", Title: "糖心Vlog 柚子猫 旗袍", Actors: []string{"柚子猫"}, Provider: "MY_TXVLOG", Score: 9.5},
			}, nil
		},
		movie: func(ctx context.Context, id string) (*metadata.Movie, error) {
			return &metadata.Movie{
				ID:       "tx-100",
				Title:    "糖心Vlog 柚子猫 旗袍",
				Actors:   []string{"柚子猫"},
				Provider: "MY_TXVLOG",
			}, nil
		},
	})

	entry := storage.Entry{
		ID:   "/inbox/cn/[91porn.com] 糖心Vlog 柚子猫 旗袍 1080p.mp4",
		Name: "[91porn.com] 糖心Vlog 柚子猫 旗袍 1080p.mp4",
		Size: 100 * 1024 * 1024,
	}
	plan, err := buildResourcePlan(ctx, entry, []storage.Entry{entry}, "cn", cfg, sc, nil, planOptions{
		LiveScrape: true,
	})
	if err != nil {
		t.Fatalf("buildResourcePlan: %v", err)
	}
	if plan.NeedsReview {
		t.Fatalf("expected non-JAV custom plugin scrape not blocked for review, reason=%q scrapeErr=%q", plan.Reason, plan.ScrapeErr)
	}
	if plan.ScrapeErr != "" {
		t.Fatalf("unexpected ScrapeErr=%q", plan.ScrapeErr)
	}
	if !strings.Contains(gotQuery, "柚子猫") || strings.Contains(strings.ToLower(gotQuery), "91porn") || strings.Contains(strings.ToLower(gotQuery), "1080p") {
		t.Fatalf("expected cleaned query passed to custom plugin, got %q", gotQuery)
	}
	if plan.Movie == nil || plan.Movie.Title != "糖心Vlog 柚子猫 旗袍" {
		t.Fatalf("expected scraped movie from MY_TXVLOG, got %+v", plan.Movie)
	}
	if plan.RelDir != "糖心Vlog 柚子猫 旗袍" {
		t.Fatalf("expected RelDir=%q, got %q", "糖心Vlog 柚子猫 旗袍", plan.RelDir)
	}
	if len(plan.Moves) != 1 || plan.Moves[0].TargetName != "糖心Vlog 柚子猫 旗袍.mp4" {
		t.Fatalf("expected TargetName=%q, got %+v", "糖心Vlog 柚子猫 旗袍.mp4", plan.Moves)
	}
}

func TestFreeTextScrapeNonJAVCustomPluginMissAndFallback(t *testing.T) {
	ctx := context.Background()
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/library/cn"
	cfg.Scraper.Enabled = true
	cfg.Cover.CaptureEnabled = true
	cfg.Artwork.Enabled = true
	cfg.Artwork.GenerateNFO = true
	cfg.Artwork.NFOFileMode = config.NFOFileModeVideo
	cfg.Subtitle.Enabled = false
	cfg.Normalize()

	cnCat := config.CategoryConfig{
		ID:               "cn",
		Name:             "国产",
		Enabled:          true,
		Pipeline:         config.PipelineScrape,
		Scraper:          config.ScraperBuiltin,
		ScraperProviders: []string{"MY_TXVLOG"},
		LibraryDir:       "/library/cn",
		MatchRules:       config.CategoryMatchRule{Builtin: config.MatchBuiltinCn},
	}
	cfg.Categories = []config.CategoryConfig{cnCat}

	if isUnidentifiedNumberScrape(cnCat, "", nil) {
		t.Fatal("expected isUnidentifiedNumberScrape=false for non-JAV category with ScraperProviders")
	}

	sc, err := scraper.New(scraper.Config{
		ProviderPriority: []string{"MY_TXVLOG"},
		MaxSources:       1,
		FastWinGrace:     20 * time.Millisecond,
		Providers:        disabledBuiltinProviderMap(),
	})
	if err != nil {
		t.Fatalf("scraper.New: %v", err)
	}
	var pluginHits atomic.Int32
	sc.Register(&mockScraperProvider{
		name: "MY_TXVLOG",
		search: func(ctx context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
			pluginHits.Add(1)
			return nil, metadata.ErrNotFound
		},
	})

	entry := storage.Entry{
		ID:   "/inbox/cn/[91porn.com] 糖心Vlog 柚子猫 旗袍 1080p.mp4",
		Name: "[91porn.com] 糖心Vlog 柚子猫 旗袍 1080p.mp4",
		Size: 100 * 1024 * 1024,
	}
	plan, err := buildResourcePlan(ctx, entry, []storage.Entry{entry}, "cn", cfg, sc, nil, planOptions{
		LiveScrape: true,
	})
	if err != nil {
		t.Fatalf("buildResourcePlan: %v", err)
	}
	if pluginHits.Load() == 0 {
		t.Fatal("expected custom plugin MY_TXVLOG to be called")
	}
	if plan.NeedsReview {
		t.Fatalf("scrape miss on free-text category should not trigger unidentified-number NeedsReview, reason=%q", plan.Reason)
	}
	if plan.RelDir == "" || strings.Contains(plan.RelDir, "未知女优") || plan.RelDir == "unknown" {
		t.Fatalf("expected clean fallback RelDir, got %q", plan.RelDir)
	}
	if len(plan.Moves) != 1 || plan.Moves[0].TargetName == "video.mp4" || !strings.HasSuffix(plan.Moves[0].TargetName, ".mp4") {
		t.Fatalf("expected clean fallback TargetName, got %+v", plan.Moves)
	}

	// Verify executeScrapeAssetDelivery writes <video_stem>.nfo with clean title and triggers cover fallback probe only for non-JAV.
	strmRoot := t.TempDir()
	cfg.Cover.LocalStrmRoot = strmRoot
	cfg.Artwork.Mode = config.ArtworkModeLocalStrm

	spy := newCNCoverSpyStorage(config.BackendCD2)
	spy.errByID["/library/cn/"+plan.RelDir+"/"+plan.Moves[0].TargetName] = context.DeadlineExceeded // non-fatal source error

	covSvc := cover.NewService(t.TempDir())
	eng := New(nil, NewHub(),
		WithCoverService(covSvc),
		WithNowFunc(func() time.Time { return time.Unix(1700060000, 0) }),
	)

	hist := &db.HistoryItem{
		ID:        1,
		MediaType: "cn",
		JavTitle:  plan.CleanTitle,
		TargetDir: plan.TargetDir,
	}
	st := &scrapeJobState{
		HistoryID:        1,
		TargetDir:        plan.TargetDir,
		RelDir:           plan.RelDir,
		PrimaryFileID:    "/library/cn/" + plan.RelDir + "/" + plan.Moves[0].TargetName,
		PrimaryVideoName: plan.Moves[0].TargetName,
		OriginalName:     entry.Name,
		CategoryID:       "cn",
		Movie:            nil,
	}
	if err := eng.executeScrapeAssetDelivery(ctx, cfg, cnCat, 1, hist, st, nil, spy, nil); err != nil {
		t.Fatalf("executeScrapeAssetDelivery(cn miss): %v", err)
	}

	expectedNFO := filepath.Join(strmRoot, filepath.FromSlash(plan.RelDir), strings.TrimSuffix(plan.Moves[0].TargetName, ".mp4")+".nfo")
	rawNFO, err := os.ReadFile(expectedNFO)
	if err != nil {
		t.Fatalf("expected fallback video-stem NFO %s: %v", expectedNFO, err)
	}
	if strings.Contains(string(rawNFO), "<title>Unknown</title>") || !strings.Contains(string(rawNFO), "<title>"+plan.CleanTitle+"</title>") {
		t.Fatalf("expected clean title in fallback NFO, got:\n%s", string(rawNFO))
	}
	if covSvc.FFmpegAvailable() && spy.totalGetSourceCalls() == 0 {
		t.Fatal("expected non-JAV scrape miss with CaptureEnabled=true to attempt ffmpeg fallback")
	}

	// Confirm JAV category with Movie == nil does NOT attempt ffmpeg cover fallback.
	javSpy := newCNCoverSpyStorage(config.BackendCD2)
	javCat := config.CategoryConfig{
		ID:         "jav",
		Pipeline:   config.PipelineScrape,
		Scraper:    config.ScraperBuiltin,
		MatchRules: config.CategoryMatchRule{Builtin: config.MatchBuiltinJav},
	}
	javSt := &scrapeJobState{
		HistoryID:        2,
		TargetDir:        "/library/jav/SSIS-999",
		RelDir:           "SSIS-999",
		PrimaryFileID:    "/library/jav/SSIS-999/SSIS-999.mp4",
		PrimaryVideoName: "SSIS-999.mp4",
		CategoryID:       "jav",
		Number:           "SSIS-999",
		Movie:            nil,
	}
	if err := eng.executeScrapeAssetDelivery(ctx, cfg, javCat, 1, &db.HistoryItem{ID: 2, MediaType: "jav"}, javSt, nil, javSpy, nil); err != nil {
		t.Fatalf("executeScrapeAssetDelivery(jav miss): %v", err)
	}
	if javSpy.totalGetSourceCalls() != 0 {
		t.Fatalf("expected JAV scrape miss to NOT attempt ffmpeg fallback, got %d calls", javSpy.totalGetSourceCalls())
	}
}

func TestFreeTextScrapeJAVStillRequiresNumber(t *testing.T) {
	ctx := context.Background()
	cfg := config.DefaultConfig()
	cfg.JavLibrary = "/library/jav"
	cfg.Normalize()

	javCat, ok := cfg.CategoryByID("jav")
	if !ok {
		t.Fatal("missing default jav category")
	}
	javCat.ScraperProviders = []string{"JAVDB"}
	cfg.Categories = []config.CategoryConfig{javCat}

	if !isUnidentifiedNumberScrape(javCat, "", nil) {
		t.Fatal("expected JAV category with empty number to remain unidentified")
	}

	entry := storage.Entry{
		ID:   "/inbox/jav/完全没有番号的普通视频.mp4",
		Name: "完全没有番号的普通视频.mp4",
		Size: 100 * 1024 * 1024,
	}
	plan, err := buildResourcePlan(ctx, entry, []storage.Entry{entry}, "jav", cfg, nil, nil, planOptions{
		LiveScrape: true,
	})
	if err != nil {
		t.Fatalf("buildResourcePlan: %v", err)
	}
	if !plan.NeedsReview || plan.ScrapeErr != "未识别出日区番号" {
		t.Fatalf("expected JAV without number to require review with 未识别出日区番号, got NeedsReview=%v ScrapeErr=%q Reason=%q", plan.NeedsReview, plan.ScrapeErr, plan.Reason)
	}

	// Verify jav.RenderDir presets {number} and {actor}/{number} produce clean paths without trailing spaces.
	meta := jav.Meta{Number: "SSIS-001", Actors: []string{"三上悠亚"}, Title: "测试标题"}
	if got := jav.RenderDir("{number}", meta, cfg.Jav); got != "SSIS-001" {
		t.Fatalf("RenderDir({number}) = %q, want SSIS-001", got)
	}
	if got := jav.RenderDir("{actor}/{number}", meta, cfg.Jav); got != "三上悠亚/SSIS-001" {
		t.Fatalf("RenderDir({actor}/{number}) = %q, want 三上悠亚/SSIS-001", got)
	}
}
