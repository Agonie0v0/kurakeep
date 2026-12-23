package library

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/color"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/artwork"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func setupStrmRepairTestEnv(t *testing.T) (*db.DB, *cover.Service, string, config.AppConfig, *Service) {
	t.Helper()
	ctx := context.Background()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	mediaRoot := t.TempDir()
	strmRoot := t.TempDir()
	coverSvc := cover.NewService(t.TempDir())

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = mediaRoot
	cfg.Strm.Enabled = true
	cfg.Strm.OutputRoot = strmRoot
	cfg.Strm.LayoutMode = config.StrmLayoutPreserveCategory
	cfg.Artwork.Enabled = true
	cfg.Artwork.Mode = config.ArtworkModeLocalStrm
	cfg.Categories = []config.CategoryConfig{{
		ID:         "jav",
		Name:       "日区",
		Enabled:    true,
		Pipeline:   config.PipelineScrape,
		InboxDir:   "/115open/kurakeep/inbox/日区",
		LibraryDir: "/115open/kurakeep/media/日区",
	}}
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	svc := New(
		database,
		coverSvc,
		func(c config.AppConfig) (storage.Client, error) {
			return storage.NewLocalClient(mediaRoot)
		},
		Options{},
	)
	return database, coverSvc, strmRoot, cfg, svc
}

func TestRelativeDirForItemLeadingSlashAndPriorities(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Categories = []config.CategoryConfig{
		{ID: "parent", Name: "Media", LibraryDir: "/115open/kurakeep/media"},
		{ID: "jav", Name: "日区", LibraryDir: "115open/kurakeep/media/日区"},
	}

	got := relativeDirForItem(cfg, nil, "jav", "/115open/kurakeep/media/日区/葵つかさ/SSIS-352 标题")
	if got != "葵つかさ/SSIS-352 标题" {
		t.Fatalf("expected '葵つかさ/SSIS-352 标题', got %q", got)
	}

	// Longest LibraryDir fallback when categoryID is unknown
	gotUnknown := relativeDirForItem(cfg, nil, "other", "/115open/kurakeep/media/日区/葵つかさ/SSIS-352 标题")
	if gotUnknown != "葵つかさ/SSIS-352 标题" {
		t.Fatalf("expected longest LibraryDir match '葵つかさ/SSIS-352 标题', got %q", gotUnknown)
	}

	// Root fallback when no category matches
	root := &db.LibraryRoot{RootPath: "custom/root"}
	gotRoot := relativeDirForItem(cfg, root, "other", "/custom/root/sub/WORK-001")
	if gotRoot != "sub/WORK-001" {
		t.Fatalf("expected root relative 'sub/WORK-001', got %q", gotRoot)
	}
}

func TestBackfillDetachedItemStrmPreserveCategoryNoMisplacement(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	mediaRoot := t.TempDir()
	strmRoot := t.TempDir()
	coverSvc := cover.NewService(t.TempDir())

	fanartSrc := makeTestJPEG(1280, 720, color.RGBA{55, 110, 190, 255})
	existingPoster := makeTestJPEG(600, 900, color.RGBA{200, 40, 80, 255})
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(fanartSrc)
	}))
	defer imgSrv.Close()

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = mediaRoot
	cfg.Strm.Enabled = true
	cfg.Strm.OutputRoot = strmRoot
	cfg.Strm.LayoutMode = config.StrmLayoutPreserveCategory
	cfg.Artwork.Enabled = true
	cfg.Artwork.Mode = config.ArtworkModeLocalStrm
	cfg.Categories = []config.CategoryConfig{{
		ID:         "jav",
		Name:       "日区",
		Enabled:    true,
		Pipeline:   config.PipelineScrape,
		InboxDir:   "/115open/kurakeep/inbox/日区",
		LibraryDir: "/115open/kurakeep/media/日区",
	}}
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	dl := artwork.NewDownloader()
	dl.AllowHosts = []string{"127.0.0.1"}

	prov := &staticMovieProvider{
		movie: metadata.Movie{
			ID:        "SSIS-352",
			Number:    "SSIS-352",
			Title:     "标题",
			Provider:  "STATIC",
			PosterURL: imgSrv.URL + "/poster.jpg",
			CoverURL:  imgSrv.URL + "/cover.jpg",
		},
	}

	localCli, err := storage.NewLocalClient(mediaRoot)
	if err != nil {
		t.Fatalf("NewLocalClient: %v", err)
	}

	svc := New(
		database,
		coverSvc,
		func(c config.AppConfig) (storage.Client, error) {
			return localCli, nil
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

	scope := svc.storageScopeForRoot(cfg, nil, localCli)
	item := &db.MediaItem{
		RootID:       0, // Detached legacy item (the exact bug scenario)
		ItemKey:      "detached:ssis-352",
		CategoryID:   "jav",
		Number:       "SSIS-352",
		Title:        "标题",
		TargetDir:    "/115open/kurakeep/media/日区/葵つかさ/SSIS-352 标题",
		TargetDirID:  "/115open/kurakeep/media/日区/葵つかさ/SSIS-352 标题",
		StorageScope: scope,
	}
	if err := database.UpsertMediaItem(ctx, item); err != nil {
		t.Fatalf("UpsertMediaItem: %v", err)
	}

	// Pre-populate canonical STRM dir with existing .strm and existing WebUI poster cache.
	canonicalDir := filepath.Join(strmRoot, "日区", "葵つかさ", "SSIS-352 标题")
	if err := os.MkdirAll(canonicalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(canonicalDir, "SSIS-352.strm"), []byte("http://example/play/SSIS-352.mp4"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := coverSvc.SaveCache(cacheKeyID(item.ID), existingPoster, nil); err != nil {
		t.Fatalf("SaveCache: %v", err)
	}

	res, err := svc.RunBackfill(ctx, BackfillOptions{
		ItemIDs: []int64{item.ID},
		Kinds:   []string{"thumb", "fanart"},
	})
	if err != nil {
		t.Fatalf("RunBackfill: %v", err)
	}
	if res.Progress.Succeeded != 1 || res.Progress.Failed != 0 || len(res.Jobs) != 1 || res.Jobs[0].Status != "done" {
		t.Fatalf("expected backfill done, got progress=%+v jobs=%+v", res.Progress, res.Jobs)
	}

	// 1. thumb.jpg and fanart.jpg must exist inside the canonical STRM directory.
	for _, name := range []string{"thumb.jpg", "fanart.jpg"} {
		p := filepath.Join(canonicalDir, name)
		raw, rerr := os.ReadFile(p)
		if rerr != nil || len(raw) == 0 {
			t.Fatalf("expected %s in canonical STRM dir %s: err=%v", name, canonicalDir, rerr)
		}
	}

	// 2. Misplaced directory 日区/SSIS-352 标题 must NOT have been created!
	misplacedDir := filepath.Join(strmRoot, "日区", "SSIS-352 标题")
	if _, serr := os.Stat(misplacedDir); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("misplaced directory %s must NOT exist, stat err=%v", misplacedDir, serr)
	}

	// 3. media_assets must record local_path, fingerprint, mtime, and retain remote SourceURL.
	assets, err := database.ListMediaAssets(ctx, item.ID)
	if err != nil {
		t.Fatalf("ListMediaAssets: %v", err)
	}
	byKind := map[string]db.MediaAsset{}
	for _, a := range assets {
		byKind[a.Kind] = a
	}
	for _, kind := range []string{"thumb", "fanart"} {
		a, ok := byKind[kind]
		if !ok {
			t.Fatalf("missing media_asset for %s", kind)
		}
		wantPath := filepath.ToSlash(filepath.Join(canonicalDir, kind+".jpg"))
		if !strings.EqualFold(a.LocalPath, wantPath) {
			t.Fatalf("asset %s local_path=%q, want %q", kind, a.LocalPath, wantPath)
		}
		if a.Mtime <= 0 || !strings.HasPrefix(a.Fingerprint, "sha256:") {
			t.Fatalf("asset %s missing mtime or sha256 fingerprint: %+v", kind, a)
		}
		if a.SourceURL != imgSrv.URL+"/cover.jpg" {
			t.Fatalf("asset %s expected SourceURL=%q, got %q", kind, imgSrv.URL+"/cover.jpg", a.SourceURL)
		}
	}

	// 4. WebUI cache must preserve existing poster and now also contain fanart cache.
	cachedPoster, err := coverSvc.ReadCache(cover.CachePosterName(cacheKeyID(item.ID)))
	if err != nil || !bytes.Equal(cachedPoster, existingPoster) {
		t.Fatalf("existing poster cache was modified or missing: err=%v", err)
	}
	cachedFanart, err := coverSvc.ReadCache(fmt.Sprintf("h_%d_fanart.jpg", cacheKeyID(item.ID)))
	if err != nil || len(cachedFanart) == 0 {
		t.Fatalf("expected fanart cache to be written on fanart backfill: err=%v", err)
	}

	// 5. Verify metadata_dir mode with MetadataRoot == Strm.OutputRoot also resolves to canonical dir and records local_path.
	cfg.Artwork.Mode = config.ArtworkModeMetadataDir
	cfg.Artwork.MetadataRoot = strmRoot
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UploadArtwork(ctx, item.ID, "thumb", fanartSrc); err != nil {
		t.Fatalf("UploadArtwork metadata_dir: %v", err)
	}
	if _, serr := os.Stat(misplacedDir); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("metadata_dir upload should not create misplaced dir %s", misplacedDir)
	}
	assetsAfter, _ := database.ListMediaAssets(ctx, item.ID)
	for _, a := range assetsAfter {
		if a.Kind == "thumb" {
			wantPath := filepath.ToSlash(filepath.Join(canonicalDir, "thumb.jpg"))
			if !strings.EqualFold(a.LocalPath, wantPath) || a.SourceURL != "metadata_dir" {
				t.Fatalf("expected metadata_dir asset local_path=%q source_url='metadata_dir', got %+v", wantPath, a)
			}
		}
	}
}

func TestPreviewAndRepairMisplacedLocalArtwork(t *testing.T) {
	ctx := context.Background()
	database, _, strmRoot, _, svc := setupStrmRepairTestEnv(t)

	item := &db.MediaItem{
		RootID:      0,
		ItemKey:     "detached:ssis-352",
		CategoryID:  "jav",
		Number:      "SSIS-352",
		Title:       "SSIS-352 标题",
		TargetDir:   "/115open/kurakeep/media/日区/葵つかさ/SSIS-352 标题",
		TargetDirID: "/115open/kurakeep/media/日区/葵つかさ/SSIS-352 标题",
	}
	if err := database.UpsertMediaItem(ctx, item); err != nil {
		t.Fatalf("UpsertMediaItem: %v", err)
	}

	canonicalDir := filepath.Join(strmRoot, "日区", "葵つかさ", "SSIS-352 标题")
	misplacedDir := filepath.Join(strmRoot, "日区", "SSIS-352 标题")
	if err := os.MkdirAll(canonicalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(misplacedDir, 0o755); err != nil {
		t.Fatal(err)
	}

	strmContent := []byte("http://127.0.0.1:8080/strm/play/115/abc/SSIS-352.mp4")
	nfoContent := []byte("<movie><title>SSIS-352</title></movie>")
	thumbBytes := makeTestJPEG(800, 450, color.RGBA{30, 140, 210, 255})
	fanartBytes := makeTestJPEG(1280, 720, color.RGBA{90, 60, 180, 255})

	if err := os.WriteFile(filepath.Join(canonicalDir, "SSIS-352.strm"), strmContent, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(canonicalDir, "movie.nfo"), nfoContent, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(misplacedDir, "thumb.jpg"), thumbBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(misplacedDir, "fanart.jpg"), fanartBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Preview
	preview, err := svc.PreviewMisplacedLocalArtwork(ctx, 0, "")
	if err != nil {
		t.Fatalf("PreviewMisplacedLocalArtwork: %v", err)
	}
	if preview.TotalItemsChecked != 1 || preview.MisplacedDirs != 1 || preview.MovableFiles != 2 || preview.MissingLocalPosters != 1 {
		t.Fatalf("unexpected preview totals: %+v", preview)
	}
	if len(preview.Items) != 1 {
		t.Fatalf("expected 1 preview item, got %d", len(preview.Items))
	}
	entry := preview.Items[0]
	if entry.ItemID != item.ID || !entry.TargetExists || !entry.TargetHasStrm || !entry.MissingLocalPoster || !entry.CanRemoveDir {
		t.Fatalf("unexpected preview entry flags: %+v", entry)
	}
	if entry.MisplacedDir != "日区/SSIS-352 标题" || entry.TargetDir != "日区/葵つかさ/SSIS-352 标题" {
		t.Fatalf("unexpected entry dirs: misplaced=%q target=%q", entry.MisplacedDir, entry.TargetDir)
	}
	if !slices.Equal(entry.Files, []string{"fanart.jpg", "thumb.jpg"}) {
		t.Fatalf("unexpected entry files: %v", entry.Files)
	}

	// 2. Repair with SyncMissingPoster=true
	repairRes, err := svc.RepairMisplacedLocalArtwork(ctx, MisplacedArtworkRepairOptions{
		SyncMissingPoster: true,
		OverwriteExisting: false,
	})
	if err != nil {
		t.Fatalf("RepairMisplacedLocalArtwork: %v", err)
	}
	if repairRes.RepairedItems != 1 || repairRes.MovedFiles != 2 || repairRes.SkippedFiles != 0 || repairRes.RemovedDirs != 1 || repairRes.PostersSynced != 1 || repairRes.FailedItems != 0 {
		t.Fatalf("unexpected repair result: %+v", repairRes)
	}

	// Verify moved files exist in canonicalDir with identical bytes.
	gotThumb, err := os.ReadFile(filepath.Join(canonicalDir, "thumb.jpg"))
	if err != nil || !bytes.Equal(gotThumb, thumbBytes) {
		t.Fatalf("thumb.jpg not moved cleanly: err=%v", err)
	}
	gotFanart, err := os.ReadFile(filepath.Join(canonicalDir, "fanart.jpg"))
	if err != nil || !bytes.Equal(gotFanart, fanartBytes) {
		t.Fatalf("fanart.jpg not moved cleanly: err=%v", err)
	}

	// Verify poster.jpg was generated purely offline and is a valid JPEG.
	gotPoster, err := os.ReadFile(filepath.Join(canonicalDir, "poster.jpg"))
	if err != nil || len(gotPoster) == 0 {
		t.Fatalf("expected generated poster.jpg in canonical dir: err=%v", err)
	}
	if _, derr := artwork.DecodeImage(gotPoster); derr != nil {
		t.Fatalf("generated poster.jpg is not a valid image: %v", derr)
	}

	// Verify existing .strm and movie.nfo untouched.
	gotStrm, err := os.ReadFile(filepath.Join(canonicalDir, "SSIS-352.strm"))
	if err != nil || !bytes.Equal(gotStrm, strmContent) {
		t.Fatalf("SSIS-352.strm modified or missing: err=%v", err)
	}
	gotNFO, err := os.ReadFile(filepath.Join(canonicalDir, "movie.nfo"))
	if err != nil || !bytes.Equal(gotNFO, nfoContent) {
		t.Fatalf("movie.nfo modified or missing: err=%v", err)
	}

	// Verify misplaced directory was completely deleted.
	if _, serr := os.Stat(misplacedDir); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("expected misplaced dir %s to be deleted, stat err=%v", misplacedDir, serr)
	}

	// Verify DB media_assets updated to canonicalDir.
	assets, err := database.ListMediaAssets(ctx, item.ID)
	if err != nil {
		t.Fatalf("ListMediaAssets: %v", err)
	}
	byKind := map[string]db.MediaAsset{}
	for _, a := range assets {
		byKind[a.Kind] = a
	}
	for _, kind := range []string{"thumb", "fanart", "poster"} {
		a, ok := byKind[kind]
		if !ok || a.Status != "present" {
			t.Fatalf("expected present media_asset for %s, got %+v", kind, a)
		}
		wantPath := filepath.ToSlash(filepath.Join(canonicalDir, kind+".jpg"))
		if !strings.EqualFold(a.LocalPath, wantPath) {
			t.Fatalf("media_asset %s local_path=%q, want %q", kind, a.LocalPath, wantPath)
		}
		if !strings.HasPrefix(a.Fingerprint, "sha256:") || a.Size <= 0 {
			t.Fatalf("media_asset %s missing fingerprint or size: %+v", kind, a)
		}
	}

	// Subsequent preview should report 0 misplaced dirs.
	afterPreview, err := svc.PreviewMisplacedLocalArtwork(ctx, 0, "")
	if err != nil {
		t.Fatalf("second preview: %v", err)
	}
	if afterPreview.MisplacedDirs != 0 || len(afterPreview.Items) != 0 {
		t.Fatalf("expected 0 misplaced dirs after repair, got %+v", afterPreview)
	}
}

func TestMisplacedArtworkSafetyGuards(t *testing.T) {
	t.Run("hard skip dir with strm or feature video", func(t *testing.T) {
		ctx := context.Background()
		database, _, strmRoot, _, svc := setupStrmRepairTestEnv(t)

		itemStrm := &db.MediaItem{
			ItemKey:    "item:strm",
			CategoryID: "jav",
			Number:     "SAFE-001",
			Title:      "SAFE-001",
			TargetDir:  "/115open/kurakeep/media/日区/ActorA/SAFE-001",
		}
		itemMp4 := &db.MediaItem{
			ItemKey:    "item:mp4",
			CategoryID: "jav",
			Number:     "SAFE-002",
			Title:      "SAFE-002",
			TargetDir:  "/115open/kurakeep/media/日区/ActorB/SAFE-002",
		}
		if err := database.UpsertMediaItem(ctx, itemStrm); err != nil {
			t.Fatal(err)
		}
		if err := database.UpsertMediaItem(ctx, itemMp4); err != nil {
			t.Fatal(err)
		}

		candStrm := filepath.Join(strmRoot, "日区", "SAFE-001")
		candMp4 := filepath.Join(strmRoot, "日区", "SAFE-002")
		_ = os.MkdirAll(candStrm, 0o755)
		_ = os.MkdirAll(candMp4, 0o755)
		_ = os.WriteFile(filepath.Join(candStrm, "thumb.jpg"), makeTestJPEG(200, 120, color.RGBA{10, 20, 30, 255}), 0o644)
		_ = os.WriteFile(filepath.Join(candStrm, "SAFE-001.strm"), []byte("http://example/play"), 0o644)
		_ = os.WriteFile(filepath.Join(candMp4, "thumb.jpg"), makeTestJPEG(200, 120, color.RGBA{40, 50, 60, 255}), 0o644)
		_ = os.WriteFile(filepath.Join(candMp4, "SAFE-002.mp4"), makeFakeMP4(), 0o644)

		prev, err := svc.PreviewMisplacedLocalArtwork(ctx, 0, "")
		if err != nil {
			t.Fatalf("PreviewMisplacedLocalArtwork: %v", err)
		}
		if prev.MisplacedDirs != 0 || len(prev.Items) != 0 {
			t.Fatalf("expected dirs containing .strm or .mp4 to be hard-skipped, got %+v", prev)
		}

		res, err := svc.RepairMisplacedLocalArtwork(ctx, MisplacedArtworkRepairOptions{})
		if err != nil {
			t.Fatalf("RepairMisplacedLocalArtwork: %v", err)
		}
		if res.MovedFiles != 0 || res.RemovedDirs != 0 {
			t.Fatalf("expected no files moved or dirs removed, got %+v", res)
		}
		// Both directories and their contents must remain intact.
		if _, err := os.Stat(filepath.Join(candStrm, "thumb.jpg")); err != nil {
			t.Fatalf("candStrm thumb.jpg must remain intact: %v", err)
		}
		if _, err := os.Stat(filepath.Join(candMp4, "SAFE-002.mp4")); err != nil {
			t.Fatalf("candMp4 video must remain intact: %v", err)
		}
	})

	t.Run("preserve dir containing unknown file keep.txt", func(t *testing.T) {
		ctx := context.Background()
		database, _, strmRoot, _, svc := setupStrmRepairTestEnv(t)

		item := &db.MediaItem{
			ItemKey:    "item:keep",
			CategoryID: "jav",
			Number:     "KEEP-001",
			Title:      "KEEP-001",
			TargetDir:  "/115open/kurakeep/media/日区/ActorC/KEEP-001",
		}
		if err := database.UpsertMediaItem(ctx, item); err != nil {
			t.Fatal(err)
		}

		canonicalDir := filepath.Join(strmRoot, "日区", "ActorC", "KEEP-001")
		misplacedDir := filepath.Join(strmRoot, "日区", "KEEP-001")
		_ = os.MkdirAll(canonicalDir, 0o755)
		_ = os.MkdirAll(misplacedDir, 0o755)
		_ = os.WriteFile(filepath.Join(misplacedDir, "thumb.jpg"), makeTestJPEG(300, 200, color.RGBA{100, 120, 140, 255}), 0o644)
		_ = os.WriteFile(filepath.Join(misplacedDir, "keep.txt"), []byte("user note"), 0o644)

		prev, err := svc.PreviewMisplacedLocalArtwork(ctx, 0, "")
		if err != nil {
			t.Fatal(err)
		}
		if prev.MisplacedDirs != 1 || prev.Items[0].CanRemoveDir {
			t.Fatalf("expected CanRemoveDir=false for dir with keep.txt, got %+v", prev)
		}
		if prev.Items[0].SkipReason == "" {
			t.Fatalf("expected non-empty SkipReason for dir with keep.txt")
		}

		res, err := svc.RepairMisplacedLocalArtwork(ctx, MisplacedArtworkRepairOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if res.MovedFiles != 1 || res.RemovedDirs != 0 {
			t.Fatalf("expected 1 moved file and 0 removed dirs, got %+v", res)
		}
		if _, err := os.Stat(filepath.Join(canonicalDir, "thumb.jpg")); err != nil {
			t.Fatalf("expected thumb.jpg moved to canonical dir: %v", err)
		}
		keepRaw, err := os.ReadFile(filepath.Join(misplacedDir, "keep.txt"))
		if err != nil || string(keepRaw) != "user note" {
			t.Fatalf("expected keep.txt preserved in original dir: err=%v content=%q", err, string(keepRaw))
		}
	})

	t.Run("do not overwrite existing target when overwrite_existing is false", func(t *testing.T) {
		ctx := context.Background()
		database, _, strmRoot, _, svc := setupStrmRepairTestEnv(t)

		item := &db.MediaItem{
			ItemKey:    "item:nooverwrite",
			CategoryID: "jav",
			Number:     "KEEP-002",
			Title:      "KEEP-002",
			TargetDir:  "/115open/kurakeep/media/日区/ActorD/KEEP-002",
		}
		if err := database.UpsertMediaItem(ctx, item); err != nil {
			t.Fatal(err)
		}

		canonicalDir := filepath.Join(strmRoot, "日区", "ActorD", "KEEP-002")
		misplacedDir := filepath.Join(strmRoot, "日区", "KEEP-002")
		_ = os.MkdirAll(canonicalDir, 0o755)
		_ = os.MkdirAll(misplacedDir, 0o755)

		origBytes := makeTestJPEG(320, 180, color.RGBA{250, 10, 10, 255})
		dupBytes := makeTestJPEG(320, 180, color.RGBA{10, 250, 10, 255})
		_ = os.WriteFile(filepath.Join(canonicalDir, "thumb.jpg"), origBytes, 0o644)
		_ = os.WriteFile(filepath.Join(misplacedDir, "thumb.jpg"), dupBytes, 0o644)

		res, err := svc.RepairMisplacedLocalArtwork(ctx, MisplacedArtworkRepairOptions{
			OverwriteExisting: false,
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.MovedFiles != 0 || res.SkippedFiles != 1 || res.RemovedDirs != 1 {
			t.Fatalf("expected 0 moved, 1 skipped, 1 removed dir, got %+v", res)
		}
		got, err := os.ReadFile(filepath.Join(canonicalDir, "thumb.jpg"))
		if err != nil || !bytes.Equal(got, origBytes) {
			t.Fatalf("existing canonical thumb.jpg must NOT be overwritten: err=%v", err)
		}
		if _, err := os.Stat(misplacedDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected empty misplaced dir to be removed: err=%v", err)
		}
	})

	t.Run("never touch another item's canonical target directory", func(t *testing.T) {
		ctx := context.Background()
		database, _, strmRoot, _, svc := setupStrmRepairTestEnv(t)

		// Item A lives under ActorE/SHARED-001; Item B legitimately lives directly at 日区/SHARED-001.
		itemA := &db.MediaItem{
			ItemKey:    "item:a",
			CategoryID: "jav",
			Number:     "SHARED-001",
			Title:      "Item A",
			TargetDir:  "/115open/kurakeep/media/日区/ActorE/SHARED-001",
		}
		itemB := &db.MediaItem{
			ItemKey:    "item:b",
			CategoryID: "jav",
			Number:     "SHARED-001",
			Title:      "Item B",
			TargetDir:  "/115open/kurakeep/media/日区/SHARED-001",
		}
		if err := database.UpsertMediaItem(ctx, itemA); err != nil {
			t.Fatal(err)
		}
		if err := database.UpsertMediaItem(ctx, itemB); err != nil {
			t.Fatal(err)
		}

		// Item B's canonical dir only has thumb.jpg (no .strm yet) — still MUST NOT be treated as item A's misplaced dir!
		dirB := filepath.Join(strmRoot, "日区", "SHARED-001")
		_ = os.MkdirAll(dirB, 0o755)
		_ = os.WriteFile(filepath.Join(dirB, "thumb.jpg"), makeTestJPEG(300, 200, color.RGBA{12, 34, 56, 255}), 0o644)

		prev, err := svc.PreviewMisplacedLocalArtwork(ctx, 0, "")
		if err != nil {
			t.Fatal(err)
		}
		if prev.MisplacedDirs != 0 || len(prev.Items) != 0 {
			t.Fatalf("another item's canonical target dir must never be flagged as misplaced: %+v", prev)
		}

		res, err := svc.RepairMisplacedLocalArtwork(ctx, MisplacedArtworkRepairOptions{ItemIDs: []int64{itemA.ID}})
		if err != nil {
			t.Fatal(err)
		}
		if res.MovedFiles != 0 || res.RemovedDirs != 0 {
			t.Fatalf("item B's canonical dir must never be modified when repairing item A: %+v", res)
		}
		if _, err := os.Stat(filepath.Join(dirB, "thumb.jpg")); err != nil {
			t.Fatalf("item B's thumb.jpg must remain intact: %v", err)
		}
	})

	t.Run("busy guard during backfill and unconfigured root error", func(t *testing.T) {
		ctx := context.Background()
		database, _, _, cfg, svc := setupStrmRepairTestEnv(t)

		svc.backfillMu.Lock()
		svc.backfill.Running = true
		svc.backfillMu.Unlock()
		_, err := svc.RepairMisplacedLocalArtwork(ctx, MisplacedArtworkRepairOptions{})
		svc.backfillMu.Lock()
		svc.backfill.Running = false
		svc.backfillMu.Unlock()
		if !errors.Is(err, ErrBusy) {
			t.Fatalf("expected ErrBusy when backfill is running, got %v", err)
		}

		cfg.Strm.Enabled = false
		cfg.Strm.OutputRoot = ""
		cfg.Cover.LocalStrmRoot = ""
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		prev, err := svc.PreviewMisplacedLocalArtwork(ctx, 0, "")
		if err != nil {
			t.Fatalf("preview with empty root should not error: %v", err)
		}
		if len(prev.Warnings) == 0 || prev.Items == nil {
			t.Fatalf("expected warning and non-nil empty items slice, got %+v", prev)
		}
		if _, err := svc.RepairMisplacedLocalArtwork(ctx, MisplacedArtworkRepairOptions{}); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("repair with empty root expected ErrInvalidArgument, got %v", err)
		}
	})
}

func TestRecycleMatcherExcludesVirtualSearchDirs(t *testing.T) {
	matcher := newRecycleMatcher(context.Background(), nil, config.DefaultConfig(), "/115open/kurakeep/media/日区")
	if !matcher.isExcludedDir("/115open/kurakeep/media/日区/[Search]352", "/115open/kurakeep/media/日区/[Search]352") {
		t.Fatalf("expected [Search]352 dir to be excluded by ScanRoot matcher")
	}
	if !matcher.isExcludedFile("/115open/kurakeep/media/日区/[Search]352/SSIS-352/SSIS-352.mp4", "") {
		t.Fatalf("expected file inside [Search]352 to be excluded by ScanRoot matcher")
	}
	if matcher.isExcludedDir("/115open/kurakeep/media/日区/葵つかさ/SSIS-352", "") {
		t.Fatalf("normal actress dir must NOT be excluded")
	}
}
