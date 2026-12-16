package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestRootDelete6BTo50BSwapAndMiddleBytePreserved(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	dirA := filepath.Join(libRoot, "SwapSize")
	dirB := filepath.Join(libRoot, "SwapMiddle")
	_ = os.MkdirAll(dirA, 0o755)
	_ = os.MkdirAll(dirB, 0o755)

	file6B := filepath.Join(dirA, "SSIS-001.mp4")
	fileMid := filepath.Join(dirB, "ABP-200.mp4")
	_ = os.WriteFile(file6B, []byte("123456"), 0o644)
	origMid := []byte("AAAAAA-middle-BBBBBB")
	_ = os.WriteFile(fileMid, origMid, 0o644)
	midInfo, _ := os.Stat(fileMid)

	svc := New(d, covSvc, nil, Options{DataDir: dataDir})
	root, err := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatal(err)
	}

	// Verify fingerprint & mtime were stored in media_files.
	items, _, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	files, _ := d.ListMediaFiles(ctx, items[0].ID)
	if len(files) != 1 || files[0].Mtime == 0 || !strings.HasPrefix(files[0].Fingerprint, "sha256:") {
		t.Fatalf("expected live mtime and sha256 fingerprint stored, got %+v", files)
	}

	// 1. Replace 6B file with 50B file on disk.
	swapped50 := strings.Repeat("Z", 50)
	_ = os.WriteFile(file6B, []byte(swapped50), 0o644)

	// 2. Mutate middle byte while preserving exact size and mtime!
	mutatedMid := []byte("AAAAAA-Xiddle-BBBBBB")
	_ = os.WriteFile(fileMid, mutatedMid, 0o644)
	_ = os.Chtimes(fileMid, midInfo.ModTime(), midInfo.ModTime())

	if err := svc.RemoveRootWithOptions(ctx, root.ID, RemoveRootOptions{
		DeleteFiles: true,
		Confirm:     true,
	}); err != nil {
		t.Fatalf("RemoveRootWithOptions: %v", err)
	}

	// Both swapped/mutated files MUST be preserved!
	got50, err := os.ReadFile(file6B)
	if err != nil || string(got50) != swapped50 {
		t.Fatalf("expected 50B swapped file preserved, got %q err=%v", string(got50), err)
	}
	gotMid, err := os.ReadFile(fileMid)
	if err != nil || string(gotMid) != string(mutatedMid) {
		t.Fatalf("expected middle-mutated file preserved, got %q err=%v", string(gotMid), err)
	}

	// Conflict logs must be recorded.
	logs, err := d.QueryLogs(ctx, 20, "WARN", "")
	if err != nil || len(logs) < 2 {
		t.Fatalf("expected conflict WARN logs recorded, got %+v err=%v", logs, err)
	}
}

type concurrentWriteLocalClient struct {
	*storage.LocalClient
	dirToWrite  string
	fileToWrite string
	injected    atomic.Bool
}

func (c *concurrentWriteLocalClient) DeleteEmptyDir(ctx context.Context, id string, pacer *storage.Pacer, what string) error {
	if !c.injected.Swap(true) {
		// Simulate a concurrent writer creating report.txt right as DeleteEmptyDir runs.
		_ = os.WriteFile(filepath.Join(c.dirToWrite, c.fileToWrite), []byte("concurrent report"), 0o644)
	}
	return c.LocalClient.DeleteEmptyDir(ctx, id, pacer, what)
}

func TestRootDeleteAtomicDirPreservesConcurrentReportTxtAndSkipsUnsupportedSafeDelete(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	itemDir := filepath.Join(libRoot, "WorkDir")
	_ = os.MkdirAll(itemDir, 0o755)
	_ = os.WriteFile(filepath.Join(itemDir, "SSIS-001.mp4"), []byte("video1"), 0o644)

	lc, err := storage.NewLocalClient(libRoot)
	if err != nil {
		t.Fatal(err)
	}
	concClient := &concurrentWriteLocalClient{
		LocalClient: lc,
		dirToWrite:  itemDir,
		fileToWrite: "report.txt",
	}

	svc := New(d, covSvc, func(config.AppConfig) (storage.Client, error) {
		return concClient, nil
	}, Options{DataDir: dataDir})

	root, err := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.RemoveRootWithOptions(ctx, root.ID, RemoveRootOptions{
		DeleteFiles: true,
		Confirm:     true,
	}); err != nil {
		t.Fatalf("RemoveRootWithOptions: %v", err)
	}

	if _, err := os.Stat(filepath.Join(itemDir, "SSIS-001.mp4")); !os.IsNotExist(err) {
		t.Fatalf("expected tracked video deleted, err=%v", err)
	}
	if b, err := os.ReadFile(filepath.Join(itemDir, "report.txt")); err != nil || string(b) != "concurrent report" {
		t.Fatalf("expected concurrent report.txt preserved atomically, got %q err=%v", string(b), err)
	}

	// Non-SafeDeleteClient backend MUST NOT call Client.Delete on directories.
	d2, cov2, dataDir2, libRoot2 := setupTestEnv(t)
	cfg2, _ := d2.LoadConfig(ctx)
	cfg2.Cookies115 = "UID=1_a_2;CID=c;SEID=s"
	if err := d2.SaveConfig(ctx, cfg2); err != nil {
		t.Fatal(err)
	}
	itemDir2 := filepath.Join(libRoot2, "NoSafeDir")
	_ = os.MkdirAll(itemDir2, 0o755)
	_ = os.WriteFile(filepath.Join(itemDir2, "ABP-001.mp4"), []byte("video2"), 0o644)
	lc2, _ := storage.NewLocalClient(libRoot2)
	svc2 := New(d2, cov2, func(config.AppConfig) (storage.Client, error) {
		return minimalClient{inner: lc2}, nil
	}, Options{DataDir: dataDir2})
	root2, err := svc2.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.Backend115, RootPath: "/"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc2.ScanRoot(ctx, root2.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc2.RemoveRootWithOptions(ctx, root2.ID, RemoveRootOptions{DeleteFiles: true, Confirm: true}); err != nil {
		t.Fatalf("RemoveRootWithOptions(minimalClient): %v", err)
	}
	if _, err := os.Stat(filepath.Join(itemDir2, "ABP-001.mp4")); !os.IsNotExist(err) {
		t.Fatalf("expected tracked file deleted on minimalClient, err=%v", err)
	}
	if _, err := os.Stat(itemDir2); err != nil {
		t.Fatalf("expected dir preserved when SafeDeleteClient is unsupported, err=%v", err)
	}
}

func TestCustomRecycleDirAndActiveRecyclePathsExcludedFromScanAndDelete(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	cfg, _ := d.LoadConfig(ctx)
	cfg.Replacement.RecycleDir = "OldVersions"
	_ = d.SaveConfig(ctx, cfg)

	liveDir := filepath.Join(libRoot, "Live")
	customRecycleDir := filepath.Join(libRoot, "OldVersions")
	activeRecycleFile := filepath.Join(libRoot, "CustomTrap", "SSIS-999-old.mp4")
	_ = os.MkdirAll(liveDir, 0o755)
	_ = os.MkdirAll(customRecycleDir, 0o755)
	_ = os.MkdirAll(filepath.Dir(activeRecycleFile), 0o755)

	_ = os.WriteFile(filepath.Join(liveDir, "SSIS-001.mp4"), []byte("live"), 0o644)
	_ = os.WriteFile(filepath.Join(customRecycleDir, "SSIS-001-720p.mp4"), []byte("old-in-custom-recycle"), 0o644)
	_ = os.WriteFile(activeRecycleFile, []byte("active-replacement-recycle"), 0o644)

	_ = d.InsertReplacementRecord(ctx, &db.ReplacementRecord{
		MediaItemID: 1,
		Number:      "SSIS-999",
		RecyclePath: filepath.ToSlash(activeRecycleFile),
		Status:      "replaced",
	})

	svc := New(d, covSvc, nil, Options{DataDir: dataDir})
	root, err := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatal(err)
	}

	items, total, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	if total != 1 || items[0].Number != "SSIS-001" {
		t.Fatalf("expected OldVersions & active recycle file excluded from ScanRoot, got %+v", items)
	}

	// Even if tracked in media_assets, deleteRootTrackedFiles MUST exclude both customRecycleDir and activeRecycleFile!
	_ = d.UpsertMediaAsset(ctx, &db.MediaAsset{
		MediaItemID: items[0].ID, Kind: "poster", AssetKey: "trap1",
		LocalPath: filepath.Join(customRecycleDir, "SSIS-001-720p.mp4"), Status: "present",
	})
	_ = d.UpsertMediaAsset(ctx, &db.MediaAsset{
		MediaItemID: items[0].ID, Kind: "poster", AssetKey: "trap2",
		LocalPath: activeRecycleFile, Status: "present",
	})

	if err := svc.RemoveRootWithOptions(ctx, root.ID, RemoveRootOptions{DeleteFiles: true, Confirm: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(liveDir, "SSIS-001.mp4")); !os.IsNotExist(err) {
		t.Fatalf("expected live SSIS-001.mp4 deleted, err=%v", err)
	}
	for _, mustKeep := range []string{filepath.Join(customRecycleDir, "SSIS-001-720p.mp4"), activeRecycleFile} {
		if _, err := os.Stat(mustKeep); err != nil {
			t.Fatalf("expected recycle path %q preserved, err=%v", mustKeep, err)
		}
	}
}

func TestMultiScanSubtitleDetachAndReorganizeForeignSubtitleProtection(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	sharedDir := filepath.Join(libRoot, "Shared")
	_ = os.MkdirAll(sharedDir, 0o755)
	_ = os.WriteFile(filepath.Join(sharedDir, "SSIS-001.mp4"), []byte("movie-a"), 0o644)
	_ = os.WriteFile(filepath.Join(sharedDir, "ABP-200.zh.srt"), []byte("sub-b"), 0o644)
	// Preserve same second timestamp for ABP-200.mp4 to ensure mtime equality doesn't skip detach!
	infoA, _ := os.Stat(filepath.Join(sharedDir, "SSIS-001.mp4"))

	svc := New(d, covSvc, nil, Options{DataDir: dataDir})
	root, _ := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatal(err)
	}

	items1, _, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	if len(items1) != 1 || !items1[0].HasSubtitle {
		t.Fatalf("expected 1 item with absorbed subtitle initially, got %+v", items1)
	}
	itemAID := items1[0].ID

	// Add Movie B with older/equal mtime, then rescan -> Sub B must immediately detach from Movie A!
	movieBPath := filepath.Join(sharedDir, "ABP-200.mp4")
	_ = os.WriteFile(movieBPath, []byte("movie-b"), 0o644)
	_ = os.Chtimes(movieBPath, infoA.ModTime(), infoA.ModTime())

	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	gotA, _ := svc.GetItemDetail(ctx, itemAID)
	for _, f := range gotA.Files {
		if f.Kind == "subtitle" {
			t.Fatalf("expected ABP-200.zh.srt detached from Movie A after rescan, still has %+v", gotA.Files)
		}
	}
	if gotA.Item.HasSubtitle {
		t.Fatalf("expected Movie A HasSubtitle=false after Sub B detached")
	}

	// Even if a foreign subtitle is linked to Movie A in DB before ReorganizeItem runs,
	// ReorganizeItem MUST NOT steal ABP-200.zh.srt!
	_ = d.UpsertMediaFile(ctx, &db.MediaFile{
		MediaItemID: itemAID,
		FileKey:     "item:stale:abp",
		Kind:        "subtitle",
		FileName:    "ABP-200.zh.srt",
		FilePath:    filepath.ToSlash(filepath.Join(sharedDir, "ABP-200.zh.srt")),
	})
	if _, err := svc.ReorganizeItem(ctx, itemAID, ReorganizeOptions{
		Mode:          config.OrganizeModeMove,
		TargetRootDir: "Out",
		DirTemplate:   "{number}",
		FileTemplate:  "{number}",
	}); err != nil {
		t.Fatalf("ReorganizeItem(A): %v", err)
	}
	if _, err := os.Stat(filepath.Join(sharedDir, "ABP-200.zh.srt")); err != nil {
		t.Fatalf("expected ABP-200.zh.srt left with Movie B in Shared dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(libRoot, "Out", "SSIS-001", "SSIS-001.zh.srt")); !os.IsNotExist(err) {
		t.Fatalf("Movie A must not steal ABP-200.zh.srt during reorganize")
	}
}

type failRenameClient struct {
	*storage.LocalClient
	failRename bool
}

func (c *failRenameClient) Rename(ctx context.Context, id, newName string, pacer *storage.Pacer) error {
	if c.failRename {
		return errors.New("simulated rename failure")
	}
	return c.LocalClient.Rename(ctx, id, newName, pacer)
}

func TestReorganizeCollisionPrecheckAndRenameFailureCompensation(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	srcDir := filepath.Join(libRoot, "Src")
	dstDir := filepath.Join(libRoot, "Dst", "SSIS-001")
	_ = os.MkdirAll(srcDir, 0o755)
	_ = os.MkdirAll(dstDir, 0o755)

	srcFile := filepath.Join(srcDir, "SSIS-001-raw.mp4")
	collidingFile := filepath.Join(dstDir, "SSIS-001.mp4")
	_ = os.WriteFile(srcFile, []byte("new-video"), 0o644)
	_ = os.WriteFile(collidingFile, []byte("existing-video"), 0o644)

	lc, _ := storage.NewLocalClient(libRoot)
	frc := &failRenameClient{LocalClient: lc}
	svc := New(d, covSvc, func(config.AppConfig) (storage.Client, error) {
		return frc, nil
	}, Options{DataDir: dataDir})

	root, _ := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	items, _, _ := svc.ListItems(ctx, db.MediaFilter{Query: "Src"})
	if len(items) != 1 {
		t.Fatalf("expected 1 source item, got %d", len(items))
	}

	// 1. Precheck collision BEFORE moving: fails with ErrAlreadyExists, source stays in srcDir, colliding file untouched!
	_, err := svc.ReorganizeItem(ctx, items[0].ID, ReorganizeOptions{
		Mode:          config.OrganizeModeMove,
		TargetRootDir: "Dst",
		DirTemplate:   "{number}",
		FileTemplate:  "{number}",
	})
	if !errors.Is(err, storage.ErrAlreadyExists) {
		t.Fatalf("expected ErrAlreadyExists on precheck collision, got %v", err)
	}
	if _, err := os.Stat(srcFile); err != nil {
		t.Fatalf("expected source file preserved in original dir after collision precheck: %v", err)
	}

	// 2. Rename failure AFTER Move compensates by moving the file back to srcDir!
	_ = os.Remove(collidingFile)
	frc.failRename = true
	_, err = svc.ReorganizeItem(ctx, items[0].ID, ReorganizeOptions{
		Mode:          config.OrganizeModeMove,
		TargetRootDir: "Dst",
		DirTemplate:   "{number}",
		FileTemplate:  "{number}",
	})
	if err == nil {
		t.Fatal("expected rename error")
	}
	if _, err := os.Stat(srcFile); err != nil {
		t.Fatalf("expected source file compensated back to original dir after rename failure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "SSIS-001-raw.mp4")); !os.IsNotExist(err) {
		t.Fatalf("expected moved temp file not stranded in dstDir after compensation")
	}
}

func TestReorganizeVirtualPathNormalizationDirRenamePruneAndDualStorageIsolation(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	moviesDir := filepath.Join(libRoot, "Movies")
	_ = os.MkdirAll(filepath.Join(moviesDir, "Unsorted"), 0o755)
	_ = os.WriteFile(filepath.Join(moviesDir, "Unsorted", "SSIS-001.mp4"), []byte("v1"), 0o644)

	svc := New(d, covSvc, nil, Options{DataDir: dataDir})
	// Root configured with virtual path "/Movies" inside cfg.LocalRoot=libRoot!
	rootA, err := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: "/Movies"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ScanRoot(ctx, rootA.ID); err != nil {
		t.Fatal(err)
	}

	items, total, _ := svc.ListItems(ctx, db.MediaFilter{RootID: rootA.ID})
	if total != 1 || items[0].TargetDir != "/Movies/Unsorted" {
		t.Fatalf("expected /Movies/Unsorted, got %+v", items)
	}

	// Reorganize without explicit TargetRootDir -> must normalize TargetDir as "/Movies/SSIS-001" matching ScanRoot!
	res, err := svc.ReorganizeItem(ctx, items[0].ID, ReorganizeOptions{
		Mode:         config.OrganizeModeMove,
		DirTemplate:  "{number}",
		FileTemplate: "{number}",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.NewDir != "/Movies/SSIS-001" {
		t.Fatalf("expected normalized NewDir=/Movies/SSIS-001, got %q", res.NewDir)
	}
	if _, err := svc.ScanRoot(ctx, rootA.ID); err != nil {
		t.Fatal(err)
	}
	if _, total2, _ := svc.ListItems(ctx, db.MediaFilter{RootID: rootA.ID}); total2 != 1 {
		t.Fatalf("expected count=1 after virtual path reorganize+rescan, got %d", total2)
	}

	// Rename directory on disk -> ScanRoot prunes old item via PruneMissingRootItems -> stays 1!
	_ = os.Rename(filepath.Join(moviesDir, "SSIS-001"), filepath.Join(moviesDir, "Renamed-SSIS-001"))
	if _, err := svc.ScanRoot(ctx, rootA.ID); err != nil {
		t.Fatal(err)
	}
	items3, total3, _ := svc.ListItems(ctx, db.MediaFilter{RootID: rootA.ID})
	if total3 != 1 || items3[0].TargetDir != "/Movies/Renamed-SSIS-001" {
		t.Fatalf("expected 1 pruned/updated item after dir rename, got total=%d items=%+v", total3, items3)
	}

	// Dual-storage isolation: second standalone local root with identical virtual subpath "/Movies/Renamed-SSIS-001"!
	libRootB := t.TempDir()
	_ = os.MkdirAll(filepath.Join(libRootB, "Movies", "Renamed-SSIS-001"), 0o755)
	_ = os.WriteFile(filepath.Join(libRootB, "Movies", "Renamed-SSIS-001", "SSIS-001.mp4"), []byte("v2-root-b"), 0o644)
	rootB, err := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRootB})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ScanRoot(ctx, rootB.ID); err != nil {
		t.Fatal(err)
	}
	if _, totalAll, _ := svc.ListItems(ctx, db.MediaFilter{}); totalAll != 2 {
		t.Fatalf("expected 2 isolated items across dual storages, got %d", totalAll)
	}
}

func TestEditRootPathStopsWatchingOldPathAndDetachesStaleItems(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	moviesDir := filepath.Join(libRoot, "Movies")
	secondDir := filepath.Join(libRoot, "Second")
	_ = os.MkdirAll(filepath.Join(moviesDir, "A"), 0o755)
	_ = os.MkdirAll(filepath.Join(secondDir, "B"), 0o755)
	_ = os.WriteFile(filepath.Join(moviesDir, "A", "SSIS-001.mp4"), []byte("old-movie"), 0o644)

	var mu sync.Mutex
	curTime := time.Unix(1700000000, 0)
	svc := New(d, covSvc, nil, Options{
		DataDir:           dataDir,
		WatchTickInterval: 15 * time.Millisecond,
		Now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return curTime
		},
	})

	root, err := svc.AddRoot(ctx, RootInput{
		Name:             "Watched",
		CategoryID:       "jav",
		Backend:          config.BackendLocal,
		RootPath:         "/Movies",
		WatchEnabled:     true,
		WatchIntervalSec: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatal(err)
	}

	// Edit root from /Movies -> /Second
	updated, err := svc.UpdateRoot(ctx, root.ID, RootInput{
		RootPath:         "/Second",
		WatchEnabled:     true,
		WatchIntervalSec: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != root.ID || updated.RootPath != "/Second" || updated.LastScannedAt != 0 {
		t.Fatalf("expected updated root in-place with reset scan state, got %+v", updated)
	}
	roots, _ := svc.ListRoots(ctx, "", "")
	if len(roots) != 1 {
		t.Fatalf("expected 1 root after edit (no duplicate row), got %d", len(roots))
	}
	if _, rootItems, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID}); rootItems != 0 {
		t.Fatalf("expected stale items detached from root %d, got %d", root.ID, rootItems)
	}

	// Add a new file in BOTH old /Movies and new /Second -> scheduler must ONLY pick up /Second!
	_ = os.WriteFile(filepath.Join(moviesDir, "A", "SSIS-999.mp4"), []byte("ignored-old-watch"), 0o644)
	_ = os.WriteFile(filepath.Join(secondDir, "B", "ABP-200.mp4"), []byte("new-second-watch"), 0o644)
	mu.Lock()
	curTime = curTime.Add(5 * time.Second)
	mu.Unlock()

	svc.StartScheduler(ctx)
	defer svc.StopScheduler()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, cnt, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
		if cnt == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	newItems, cnt, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	if cnt != 1 || newItems[0].Number != "ABP-200" {
		t.Fatalf("expected scheduler to watch only /Second (ABP-200), got %+v", newItems)
	}
	if _, oldWatchCnt, _ := svc.ListItems(ctx, db.MediaFilter{Query: "SSIS-999"}); oldWatchCnt != 0 {
		t.Fatalf("old /Movies path was still watched after edit!")
	}
}

func TestNFORetryPreservesEditedXMLAndMultiWorkSeparateStemNFO(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	// 1. NFO retry preserves edited XML when disk write failed
	singleDir := filepath.Join(libRoot, "Single")
	_ = os.MkdirAll(singleDir, 0o755)
	_ = os.WriteFile(filepath.Join(singleDir, "SSIS-777.mp4"), []byte("v1"), 0o644)
	_ = os.WriteFile(filepath.Join(singleDir, "movie.nfo"), []byte(`<movie><title>Old Disk Title</title><num>SSIS-777</num></movie>`), 0o644)

	// 2. Multi-work directory with 2 movies + shared movie.nfo
	multiDir := filepath.Join(libRoot, "Multi")
	_ = os.MkdirAll(multiDir, 0o755)
	_ = os.WriteFile(filepath.Join(multiDir, "SSIS-101.mp4"), []byte("m1"), 0o644)
	_ = os.WriteFile(filepath.Join(multiDir, "ABP-202.mp4"), []byte("m2"), 0o644)
	sharedXML := `<movie><title>Shared Untouched</title></movie>`
	_ = os.WriteFile(filepath.Join(multiDir, "movie.nfo"), []byte(sharedXML), 0o644)

	lc, _ := storage.NewLocalClient(libRoot)
	flaky := &failingReplaceStorage{LocalClient: lc}
	svc := New(d, covSvc, func(config.AppConfig) (storage.Client, error) {
		return flaky, nil
	}, Options{DataDir: dataDir})

	root, _ := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatal(err)
	}

	items, _, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	byNum := map[string]db.MediaItem{}
	for _, it := range items {
		byNum[it.Number] = it.MediaItem
	}

	// Failed NFO save on SSIS-777 -> GetNFO must return edited DB XML, NOT Old Disk Title!
	editedXML := `<?xml version="1.0" encoding="UTF-8"?><movie><title>New Edited Title</title><num>SSIS-777</num></movie>`
	flaky.failReplace.Store(true)
	if _, err := svc.SaveNFO(ctx, byNum["SSIS-777"].ID, editedXML); err != nil {
		t.Fatalf("SaveNFO(fail): %v", err)
	}
	view, err := svc.GetNFO(ctx, byNum["SSIS-777"].ID)
	if err != nil || !strings.Contains(view.XML, "New Edited Title") {
		t.Fatalf("expected GetNFO to return edited DB XML when status=failed, got %q err=%v", view.XML, err)
	}

	// A pending edit must also survive a listing with its work entirely missing.
	video := filepath.Join(singleDir, "SSIS-777.mp4")
	if err := os.Rename(video, video+".tmp"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	if detail, err := svc.GetItemDetail(ctx, byNum["SSIS-777"].ID); err != nil || !pendingNFO(detail.Assets) {
		t.Fatalf("lost edit during partial listing: %+v %v", detail, err)
	}
	if err := os.Rename(video+".tmp", video); err != nil {
		t.Fatal(err)
	}
	// Force a new directory scan, then exercise external directory renaming.
	if err := os.WriteFile(filepath.Join(singleDir, "SSIS-777.zh.srt"), []byte("sub"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, rename := range []bool{false, true} {
		if rename {
			renamed := filepath.Join(libRoot, "Renamed")
			if err := os.Rename(singleDir, renamed); err != nil {
				t.Fatal(err)
			}
			singleDir = renamed
		}
		scan, err := svc.ScanRoot(ctx, root.ID)
		if err != nil || len(scan.Errors) == 0 || !strings.Contains(scan.Errors[0], "NFO") || !strings.Contains(scan.Errors[0], "Old Disk Title") || !strings.Contains(scan.Errors[0], "New Edited Title") {
			t.Fatalf("pending NFO status: %+v %v", scan, err)
		}
		detail, err := svc.GetItemDetail(ctx, byNum["SSIS-777"].ID)
		if err != nil || detail.Item.Title != "New Edited Title" || !pendingNFO(detail.Assets) || detail.Item.TargetDir != filepath.ToSlash(singleDir) {
			t.Fatalf("lost edit or item identity: %+v %v", detail, err)
		}
		view, err = svc.GetNFO(ctx, detail.Item.ID)
		if err != nil || !strings.Contains(view.XML, "New Edited Title") {
			t.Fatalf("pending NFO replaced: %v %v", view, err)
		}
	}
	// Retry SaveNFO once writable -> writes edited XML to disk!
	flaky.failReplace.Store(false)
	retryRes, err := svc.SaveNFO(ctx, byNum["SSIS-777"].ID, view.XML)
	if err != nil || retryRes.NFODelivery == nil || retryRes.NFODelivery.Status != "synced" {
		t.Fatalf("retry SaveNFO failed: res=%+v err=%v", retryRes, err)
	}
	onDisk, _ := os.ReadFile(filepath.Join(singleDir, "movie.nfo"))
	if !strings.Contains(string(onDisk), "New Edited Title") {
		t.Fatalf("expected retried movie.nfo on disk to contain New Edited Title, got %q", string(onDisk))
	}

	// Multi-work dir: SaveNFO on SSIS-101 writes SSIS-101.nfo and leaves movie.nfo untouched!
	multiEdit := `<?xml version="1.0" encoding="UTF-8"?><movie><title>SSIS-101 Own NFO</title><num>SSIS-101</num></movie>`
	mRes, err := svc.SaveNFO(ctx, byNum["SSIS-101"].ID, multiEdit)
	if err != nil || mRes.NFODelivery == nil || mRes.NFODelivery.Status != "synced" {
		t.Fatalf("multi-work SaveNFO failed: res=%+v err=%v", mRes, err)
	}
	stemBytes, err := os.ReadFile(filepath.Join(multiDir, "SSIS-101.nfo"))
	if err != nil || !strings.Contains(string(stemBytes), "SSIS-101 Own NFO") {
		t.Fatalf("expected SSIS-101.nfo written in multi-work dir, got %q err=%v", string(stemBytes), err)
	}
	sharedAfter, _ := os.ReadFile(filepath.Join(multiDir, "movie.nfo"))
	if string(sharedAfter) != sharedXML {
		t.Fatalf("shared movie.nfo was overwritten in multi-work dir: %q", string(sharedAfter))
	}
	multiView, err := svc.GetNFO(ctx, byNum["SSIS-101"].ID)
	if err != nil || !strings.Contains(multiView.XML, "SSIS-101 Own NFO") {
		t.Fatalf("expected GetNFO on multi-work item to read SSIS-101.nfo, got %q err=%v", multiView.XML, err)
	}
}
