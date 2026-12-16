package library

import (
	"context"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestRemoveRootIndexedOnlyPreservesUnindexedAndRecycle(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	// Indexed item 1 in a clean dir (all files indexed -> dir & parent removed when empty).
	dir1 := filepath.Join(libRoot, "Actors", "SSIS-001")
	_ = os.MkdirAll(filepath.Join(dir1, "extrafanart"), 0o755)
	_ = os.WriteFile(filepath.Join(dir1, "SSIS-001.mp4"), []byte("v1"), 0o644)
	_ = os.WriteFile(filepath.Join(dir1, "SSIS-001.zh.srt"), []byte("1\n00:00:01,000 --> 00:00:02,000\nhi\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir1, "movie.nfo"), []byte(`<movie><title>T1</title><num>SSIS-001</num></movie>`), 0o644)
	_ = os.WriteFile(filepath.Join(dir1, "poster.jpg"), makeTestJPEG(200, 300, color.RGBA{200, 10, 10, 255}), 0o644)
	_ = os.WriteFile(filepath.Join(dir1, "extrafanart", "extrafanart-1.jpg"), makeTestJPEG(200, 200, color.RGBA{10, 200, 10, 255}), 0o644)

	// Indexed item 2 sharing directory with an unindexed personal file -> tracked video deleted, unindexed file & dir preserved!
	dir2 := filepath.Join(libRoot, "MixedKeep", "ABP-200")
	_ = os.MkdirAll(dir2, 0o755)
	_ = os.WriteFile(filepath.Join(dir2, "ABP-200.mp4"), []byte("v2"), 0o644)
	_ = os.WriteFile(filepath.Join(dir2, "keep_note.txt"), []byte("unindexed note in item dir"), 0o644)

	// Unindexed directory & recycle bin -> MUST be completely untouched!
	personalNote := filepath.Join(libRoot, "personal", "note.txt")
	recycleFile := filepath.Join(libRoot, ".kurakeep_recycle", "restore.txt")
	_ = os.MkdirAll(filepath.Dir(personalNote), 0o755)
	_ = os.MkdirAll(filepath.Dir(recycleFile), 0o755)
	_ = os.WriteFile(personalNote, []byte("keep personal note"), 0o644)
	_ = os.WriteFile(recycleFile, []byte("keep recycle restore"), 0o644)

	// Outside file referenced by a media_asset -> MUST NEVER be deleted!
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "outside_poster.jpg")
	_ = os.WriteFile(outsideFile, []byte("outside-bytes"), 0o644)

	svc := New(d, covSvc, nil, Options{DataDir: dataDir})
	root, err := svc.AddRoot(ctx, RootInput{
		Name:       "LibRoot",
		CategoryID: "jav",
		Backend:    config.BackendLocal,
		RootPath:   libRoot,
	})
	if err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatalf("ScanRoot: %v", err)
	}

	items, total, err := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	if err != nil || total != 2 {
		t.Fatalf("expected 2 items, got total=%d err=%v", total, err)
	}
	// Attach an outside asset AND a sneaky .kurakeep_recycle asset path to verify strict boundary checks.
	_ = d.UpsertMediaAsset(ctx, &db.MediaAsset{
		MediaItemID: items[0].ID,
		Kind:        "poster",
		AssetKey:    "outside",
		LocalPath:   outsideFile,
		Status:      "present",
	})
	_ = d.UpsertMediaAsset(ctx, &db.MediaAsset{
		MediaItemID: items[0].ID,
		Kind:        "poster",
		AssetKey:    "recycle_trap",
		LocalPath:   recycleFile,
		Status:      "present",
	})

	if err := svc.RemoveRootWithOptions(ctx, root.ID, RemoveRootOptions{
		DeleteFiles: true,
		Confirm:     true,
	}); err != nil {
		t.Fatalf("RemoveRootWithOptions: %v", err)
	}

	// Indexed files & empty dirs removed:
	if _, err := os.Stat(dir1); !os.IsNotExist(err) {
		t.Fatalf("expected dir1 removed when only indexed files remained, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(libRoot, "Actors")); !os.IsNotExist(err) {
		t.Fatalf("expected empty parent Actors removed, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir2, "ABP-200.mp4")); !os.IsNotExist(err) {
		t.Fatalf("expected indexed ABP-200.mp4 deleted, err=%v", err)
	}

	// Unindexed files, non-empty dirs, .kurakeep_recycle, root.RootPath, and outside files MUST survive:
	for _, mustExist := range []string{
		libRoot,
		filepath.Join(dir2, "keep_note.txt"),
		personalNote,
		recycleFile,
		outsideFile,
	} {
		if _, err := os.Stat(mustExist); err != nil {
			t.Fatalf("expected %q preserved, got stat err=%v", mustExist, err)
		}
	}
}

func TestReorganizeItemLocalTargetRootAndMultiWorkIsolation(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	// Part 1: Single-work reorganize with TargetRootDir="Chosen"
	dirSingle := filepath.Join(libRoot, "InboxOld")
	_ = os.MkdirAll(dirSingle, 0o755)
	_ = os.WriteFile(filepath.Join(dirSingle, "SSIS-101.mp4"), []byte("video-101"), 0o644)
	_ = os.WriteFile(filepath.Join(dirSingle, "SSIS-101.zh.srt"), []byte("sub-101"), 0o644)

	// Part 2: Multi-work directory holding two movies + shared sidecars + work-specific trailer + other work's subtitle
	dirMulti := filepath.Join(libRoot, "SharedMulti")
	_ = os.MkdirAll(filepath.Join(dirMulti, "extrafanart"), 0o755)
	_ = os.WriteFile(filepath.Join(dirMulti, "SSIS-202.mp4"), []byte("video-202"), 0o644)
	_ = os.WriteFile(filepath.Join(dirMulti, "SSIS-202.zh.srt"), []byte("sub-202"), 0o644)
	_ = os.WriteFile(filepath.Join(dirMulti, "SSIS-202-trailer.mp4"), makeFakeMP4(), 0o644)
	_ = os.WriteFile(filepath.Join(dirMulti, "ABP-303.mp4"), []byte("video-303"), 0o644)
	_ = os.WriteFile(filepath.Join(dirMulti, "ABP-303.zh.srt"), []byte("sub-303"), 0o644)
	_ = os.WriteFile(filepath.Join(dirMulti, "movie.nfo"), []byte(`<movie><title>Shared</title></movie>`), 0o644)
	_ = os.WriteFile(filepath.Join(dirMulti, "poster.jpg"), makeTestJPEG(200, 300, color.RGBA{100, 100, 100, 255}), 0o644)
	_ = os.WriteFile(filepath.Join(dirMulti, "fanart.jpg"), makeTestJPEG(400, 200, color.RGBA{100, 100, 100, 255}), 0o644)
	_ = os.WriteFile(filepath.Join(dirMulti, "thumb.jpg"), makeTestJPEG(400, 200, color.RGBA{100, 100, 100, 255}), 0o644)
	_ = os.WriteFile(filepath.Join(dirMulti, "trailer.mp4"), makeFakeMP4(), 0o644)
	_ = os.WriteFile(filepath.Join(dirMulti, "extrafanart", "extrafanart-1.jpg"), makeTestJPEG(200, 200, color.RGBA{50, 50, 50, 255}), 0o644)

	svc := New(d, covSvc, nil, Options{DataDir: dataDir})
	root, err := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatal(err)
	}

	items, total, err := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	if err != nil || total != 3 {
		t.Fatalf("expected 3 items, got total=%d err=%v", total, err)
	}
	byNum := map[string]db.MediaItem{}
	for _, it := range items {
		byNum[it.Number] = it.MediaItem
	}

	// Reorganize SSIS-101 to TargetRootDir="Chosen" -> must land in <libRoot>/Chosen/SSIS-101 and return "Chosen/SSIS-101"
	res1, err := svc.ReorganizeItem(ctx, byNum["SSIS-101"].ID, ReorganizeOptions{
		Mode:          config.OrganizeModeMove,
		TargetRootDir: "Chosen",
		DirTemplate:   "{number}",
		FileTemplate:  "{number}",
	})
	if err != nil {
		t.Fatalf("ReorganizeItem(SSIS-101): %v", err)
	}
	if res1.NewDir != "Chosen/SSIS-101" {
		t.Fatalf("expected NewDir=Chosen/SSIS-101, got %q", res1.NewDir)
	}
	if _, err := os.Stat(filepath.Join(libRoot, "Chosen", "SSIS-101", "SSIS-101.mp4")); err != nil {
		t.Fatalf("expected SSIS-101.mp4 at <libRoot>/Chosen/SSIS-101: %v", err)
	}
	if _, err := os.Stat(filepath.Join(libRoot, "SSIS-101")); !os.IsNotExist(err) {
		t.Fatalf("SSIS-101 must NOT be placed directly under root ignoring Chosen: err=%v", err)
	}

	// Reorganize ONLY SSIS-202 out of multi-work SharedMulti -> shared sidecars & ABP-303 files MUST stay intact!
	res2, err := svc.ReorganizeItem(ctx, byNum["SSIS-202"].ID, ReorganizeOptions{
		Mode:          config.OrganizeModeMove,
		TargetRootDir: "Chosen",
		DirTemplate:   "{number}",
		FileTemplate:  "{number}",
	})
	if err != nil {
		t.Fatalf("ReorganizeItem(SSIS-202): %v", err)
	}
	if res2.NewDir != "Chosen/SSIS-202" {
		t.Fatalf("expected NewDir=Chosen/SSIS-202, got %q", res2.NewDir)
	}

	for _, movedPath := range []string{
		filepath.Join(libRoot, "Chosen", "SSIS-202", "SSIS-202.mp4"),
		filepath.Join(libRoot, "Chosen", "SSIS-202", "SSIS-202.zh.srt"),
		filepath.Join(libRoot, "Chosen", "SSIS-202", "SSIS-202-trailer.mp4"),
	} {
		if _, err := os.Stat(movedPath); err != nil {
			t.Fatalf("expected owned file %q moved to Chosen/SSIS-202: %v", movedPath, err)
		}
	}

	for _, intactPath := range []string{
		filepath.Join(dirMulti, "ABP-303.mp4"),
		filepath.Join(dirMulti, "ABP-303.zh.srt"),
		filepath.Join(dirMulti, "movie.nfo"),
		filepath.Join(dirMulti, "poster.jpg"),
		filepath.Join(dirMulti, "fanart.jpg"),
		filepath.Join(dirMulti, "thumb.jpg"),
		filepath.Join(dirMulti, "trailer.mp4"),
		filepath.Join(dirMulti, "extrafanart", "extrafanart-1.jpg"),
	} {
		if _, err := os.Stat(intactPath); err != nil {
			t.Fatalf("expected remaining/shared file %q intact in multi-work dir: %v", intactPath, err)
		}
	}

	// Re-scanning root must NOT duplicate reorganized items.
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatalf("ScanRoot after reorganize: %v", err)
	}
	_, totalAfterScan, err := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	if err != nil || totalAfterScan != 3 {
		t.Fatalf("expected exact count=3 after reorganize + rescan, got %d err=%v", totalAfterScan, err)
	}
}

func TestHistoryToScanToReopenToSecondWorkCanonicalConsistency(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	libRoot := t.TempDir()

	d, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = libRoot
	cfg.Engine.OpDelayMinSec = 0
	cfg.Engine.OpDelayMaxSec = 0
	if err := d.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	actorDir := filepath.Join(libRoot, "ActorShared")
	_ = os.MkdirAll(actorDir, 0o755)
	_ = os.WriteFile(filepath.Join(actorDir, "SSIS-001.mp4"), []byte("video-1"), 0o644)

	covSvc := cover.NewService(dataDir)
	svc := New(d, covSvc, nil, Options{DataDir: dataDir})
	root, err := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	if err != nil {
		t.Fatal(err)
	}

	// 1. InsertHistory immediately syncs SSIS-001 under root_id.
	if err := d.InsertHistory(ctx, &db.HistoryItem{
		RunID:        1,
		Ts:           1700000100,
		DryRun:       false,
		MediaType:    "jav",
		Action:       "ingested",
		OriginalName: "SSIS-001.mp4",
		JavNumber:    "SSIS-001",
		JavTitle:     "First Movie",
		TargetDir:    actorDir,
		KeptFiles:    []string{"SSIS-001.mp4"},
		FileSize:     7,
	}); err != nil {
		t.Fatalf("InsertHistory: %v", err)
	}

	// 2. ScanRoot finds the same canonical item -> count remains 1!
	initial, err := svc.ScanRoot(ctx, root.ID)
	if err != nil {
		t.Fatalf("ScanRoot 1: %v", err)
	}
	if initial.ClaimRequired != nil {
		initial, err = svc.ScanRootWithOptions(ctx, root.ID, *initial.ClaimRequired)
		if err != nil {
			t.Fatalf("confirm old history: %v", err)
		}
	}
	if len(initial.Errors) > 0 || initial.TotalItems != 1 {
		t.Fatalf("history scan: %+v", initial)
	}
	_, total1, _ := d.QueryMediaItems(ctx, db.MediaFilter{})
	if total1 != 1 {
		t.Fatalf("expected 1 item after history+scan, got %d", total1)
	}

	// 3. Reopen DB (runs migrateV1ToV2) -> count remains 1!
	_ = d.Close()
	d, err = db.Open(dataDir)
	if err != nil {
		t.Fatalf("Reopen DB: %v", err)
	}
	defer d.Close()
	_, totalReopen, _ := d.QueryMediaItems(ctx, db.MediaFilter{})
	if totalReopen != 1 {
		t.Fatalf("expected 1 item after reopen, got %d", totalReopen)
	}

	// 4. Add a legacy single-dir row in another dir, then add a 2nd movie there too,
	//    and add a 2nd movie to actorDir -> exact counts with zero zombie duplicates!
	_ = os.WriteFile(filepath.Join(actorDir, "ABP-200.mp4"), []byte("video-2"), 0o644)
	legacyDir := filepath.Join(libRoot, "LegacyDir")
	_ = os.MkdirAll(legacyDir, 0o755)
	_ = os.WriteFile(filepath.Join(legacyDir, "IPX-100.mp4"), []byte("legacy-1"), 0o644)
	_ = os.WriteFile(filepath.Join(legacyDir, "IPX-200.mp4"), []byte("legacy-2"), 0o644)
	if err := d.UpsertMediaItem(ctx, &db.MediaItem{
		RootID:     root.ID,
		ItemKey:    "root:1:dir:" + filepath.ToSlash(legacyDir),
		CategoryID: "jav",
		Number:     "IPX-100",
		Title:      "Legacy 1",
		TargetDir:  filepath.ToSlash(legacyDir),
	}); err != nil {
		t.Fatal(err)
	}

	svc2 := New(d, covSvc, nil, Options{DataDir: dataDir})
	review, err := svc2.ScanRoot(ctx, root.ID)
	if err != nil || review.ClaimRequired == nil {
		t.Fatalf("legacy root must ask for confirmation: %+v %v", review, err)
	}
	if _, err := svc2.ScanRootWithOptions(ctx, root.ID, *review.ClaimRequired); err != nil {
		t.Fatal(err)
	}

	actorItems, _, _ := d.QueryMediaItems(ctx, db.MediaFilter{Query: "ActorShared"})
	if len(actorItems) != 2 {
		t.Fatalf("expected exact count=2 in ActorShared, got %d (%+v)", len(actorItems), actorItems)
	}
	legacyItems, _, _ := d.QueryMediaItems(ctx, db.MediaFilter{Query: "LegacyDir"})
	if len(legacyItems) != 2 {
		t.Fatalf("expected exact count=2 in LegacyDir (legacy key adopted without zombie duplicate), got %d (%+v)", len(legacyItems), legacyItems)
	}
}

func TestWatchSchedulerAutoScansNewFiles(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	workDir := filepath.Join(libRoot, "Watched")
	_ = os.MkdirAll(workDir, 0o755)
	_ = os.WriteFile(filepath.Join(workDir, "SSIS-001.mp4"), []byte("video-1"), 0o644)

	var mu sync.Mutex
	curTime := time.Unix(1700000000, 0)
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return curTime
	}

	svc := New(d, covSvc, nil, Options{
		DataDir:           dataDir,
		WatchTickInterval: 15 * time.Millisecond,
		Now:               nowFn,
	})
	root, err := svc.AddRoot(ctx, RootInput{
		Name:             "WatchedLib",
		CategoryID:       "jav",
		Backend:          config.BackendLocal,
		RootPath:         libRoot,
		WatchEnabled:     true,
		WatchIntervalSec: 2,
	})
	if err != nil {
		t.Fatal(err)
	}

	svc.StartScheduler(ctx)
	defer svc.StopScheduler()

	// Wait for initial scheduled scan to pick up SSIS-001.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, total, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
		if total == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, total, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID}); total != 1 {
		t.Fatalf("expected scheduler initial scan total=1, got %d", total)
	}

	// Add a 2nd file and advance clock past WatchIntervalSec -> scheduler auto-scans it!
	_ = os.WriteFile(filepath.Join(workDir, "ABP-200.mp4"), []byte("video-2"), 0o644)
	mu.Lock()
	curTime = curTime.Add(5 * time.Second)
	mu.Unlock()

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, total, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
		if total == 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, total, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID}); total != 2 {
		t.Fatalf("expected scheduler follow-up scan total=2, got %d", total)
	}
	svc.StopScheduler()
}

type failingReplaceStorage struct {
	*storage.LocalClient
	failReplace atomic.Bool
}

func (f *failingReplaceStorage) ReplaceFile(ctx context.Context, dirID, name string, data []byte, policy storage.OverwritePolicy, pacer *storage.Pacer) (storage.ReplaceResult, error) {
	if f.failReplace.Load() {
		return storage.ReplaceResult{}, os.ErrPermission
	}
	return f.LocalClient.ReplaceFile(ctx, dirID, name, data, policy, pacer)
}

func TestNFOSaveDeliveryStatusesAndRetryable(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	workDir := filepath.Join(libRoot, "SSIS-777")
	_ = os.MkdirAll(workDir, 0o755)
	_ = os.WriteFile(filepath.Join(workDir, "SSIS-777.mp4"), []byte("video"), 0o644)

	lc, err := storage.NewLocalClient(libRoot)
	if err != nil {
		t.Fatal(err)
	}
	flakyClient := &failingReplaceStorage{LocalClient: lc}
	var overrideArtMode atomic.Value
	overrideArtMode.Store("")
	svc := New(d, covSvc, func(config.AppConfig) (storage.Client, error) {
		return flakyClient, nil
	}, Options{
		DataDir: dataDir,
		LoadConfig: func(ctx context.Context) (config.AppConfig, error) {
			c, err := d.LoadConfig(ctx)
			if err != nil {
				return c, err
			}
			if m, _ := overrideArtMode.Load().(string); m != "" {
				c.Artwork.Mode = m
				c.Cover.Mode = m
			}
			return c, nil
		},
	})

	root, _ := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	items, _, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	itemID := items[0].ID

	xmlDoc := `<?xml version="1.0" encoding="UTF-8"?><movie><title>NFO Status Test</title><num>SSIS-777</num></movie>`

	// 1. Failed disk delivery -> SavedToDB=true, Status="failed", Retryable=true, Warnings non-empty
	flakyClient.failReplace.Store(true)
	resFail, err := svc.SaveNFO(ctx, itemID, xmlDoc)
	if err != nil {
		t.Fatalf("SaveNFO(failed disk) should persist to DB and return status, got err=%v", err)
	}
	if resFail.NFODelivery == nil || !resFail.NFODelivery.SavedToDB || resFail.NFODelivery.Status != "failed" || !resFail.NFODelivery.Retryable || len(resFail.NFODelivery.Warnings) == 0 {
		t.Fatalf("expected failed retryable NFODelivery with warnings, got %+v", resFail.NFODelivery)
	}

	// 2. Partial delivery (mode="both" where local_strm succeeds but cloud fails) -> Status="partial"
	cfg, _ := d.LoadConfig(ctx)
	strmRoot := t.TempDir()
	cfg.Artwork.Mode = config.ArtworkModeBoth
	cfg.Cover.LocalStrmRoot = strmRoot
	_ = d.SaveConfig(ctx, cfg)

	resPartial, err := svc.SaveNFO(ctx, itemID, xmlDoc)
	if err != nil {
		t.Fatalf("SaveNFO(partial): %v", err)
	}
	if resPartial.NFODelivery == nil || resPartial.NFODelivery.Status != "partial" || !resPartial.NFODelivery.Retryable || len(resPartial.NFODelivery.WrittenTargets) != 1 || len(resPartial.NFODelivery.Warnings) == 0 {
		t.Fatalf("expected partial NFODelivery, got %+v", resPartial.NFODelivery)
	}

	// 3. Cached-only (0 targets configured, e.g. mode="none") -> Status="cached_only"
	overrideArtMode.Store("none")
	resCached, err := svc.SaveNFO(ctx, itemID, xmlDoc)
	if err != nil {
		t.Fatalf("SaveNFO(cached_only): %v", err)
	}
	if resCached.NFODelivery == nil || !resCached.NFODelivery.SavedToDB || resCached.NFODelivery.Status != "cached_only" || !resCached.NFODelivery.Retryable {
		t.Fatalf("expected cached_only NFODelivery, got %+v", resCached.NFODelivery)
	}
	overrideArtMode.Store("")

	// 4. Synced (cloud mode restored and writable) -> Status="synced", Retryable=false
	flakyClient.failReplace.Store(false)
	cfg.Artwork.Mode = config.ArtworkModeCloud
	cfg.Cover.LocalStrmRoot = ""
	_ = d.SaveConfig(ctx, cfg)
	newTitle := "Updated Synced Title"
	resMeta, err := svc.UpdateItemMeta(ctx, itemID, ItemMetaUpdate{Title: &newTitle})
	if err != nil {
		t.Fatalf("UpdateItemMeta(synced): %v", err)
	}
	if resMeta.NFODelivery == nil || !resMeta.NFODelivery.SavedToDB || resMeta.NFODelivery.Status != "synced" || resMeta.NFODelivery.Retryable || !slices.Contains(resMeta.NFODelivery.WrittenTargets, "cloud:movie.nfo") {
		t.Fatalf("expected synced NFODelivery from UpdateItemMeta, got %+v", resMeta.NFODelivery)
	}
}
