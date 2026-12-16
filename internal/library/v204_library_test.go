package library

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestV204Issue01StaleRootDeleteProtection(t *testing.T) {
	ctx := context.Background()
	s, _, root := hookedLibrary(t)
	oldFile := putTestFile(t, root, "Old/SSIS-001/SSIS-001.mp4", "old-video")
	otherFile := putTestFile(t, root, "Other/ABP-111/ABP-111.mp4", "other-video")

	r, _ := scanOne(t, s, "/Old")
	prevOld, err := s.PrepareRemoveRoot(ctx, r.ID)
	if err != nil {
		t.Fatalf("PrepareRemoveRoot: %v", err)
	}
	if prevOld.ConfirmStorageScope == "" || prevOld.ConfirmRootPath != "/Old" || prevOld.ConfirmManifestVersion == "" || prevOld.TrackedFileCount != 1 {
		t.Fatalf("unexpected preview: %+v", prevOld)
	}

	// Missing confirm fields -> ErrConfirmStale, 0 files deleted.
	err = s.RemoveRootWithOptions(ctx, r.ID, RemoveRootOptions{
		DeleteFiles: true,
		Confirm:     true,
	})
	if !errors.Is(err, ErrConfirmStale) {
		t.Fatalf("expected ErrConfirmStale when confirm fields empty, got %v", err)
	}
	if _, statErr := os.Stat(oldFile); statErr != nil {
		t.Fatalf("oldFile must survive missing confirm metadata: %v", statErr)
	}

	// Mutate root path & rescan (simulating tab 2 modifying the root while tab 1 holds stale dialog).
	if _, err := s.UpdateRoot(ctx, r.ID, RootInput{Name: "Other", RootPath: "/Other"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ScanRoot(ctx, r.ID); err != nil {
		t.Fatal(err)
	}

	// Stale preview from /Old MUST fail with ErrConfirmStale and delete ZERO files in /Other or /Old!
	err = s.RemoveRootWithOptions(ctx, r.ID, RemoveRootOptions{
		DeleteFiles:            true,
		DeleteIndexItems:       true,
		Confirm:                true,
		ConfirmStorageScope:    prevOld.ConfirmStorageScope,
		ConfirmRootPath:        prevOld.ConfirmRootPath,
		ConfirmManifestVersion: prevOld.ConfirmManifestVersion,
	})
	if !errors.Is(err, ErrConfirmStale) {
		t.Fatalf("expected ErrConfirmStale for stale preview, got %v", err)
	}
	if _, statErr := os.Stat(otherFile); statErr != nil {
		t.Fatalf("otherFile must not be deleted by stale confirmation: %v", statErr)
	}
	if _, statErr := os.Stat(oldFile); statErr != nil {
		t.Fatalf("oldFile must survive: %v", statErr)
	}

	// Adding an item under /Other invalidates manifest version too.
	prevOther, err := s.PrepareRemoveRoot(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	putTestFile(t, root, "Other/IPX-222/IPX-222.mp4", "new-video")
	if _, err := s.ScanRoot(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	err = s.RemoveRootWithOptions(ctx, r.ID, RemoveRootOptions{
		DeleteFiles:            true,
		DeleteIndexItems:       true,
		Confirm:                true,
		ConfirmStorageScope:    prevOther.ConfirmStorageScope,
		ConfirmRootPath:        prevOther.ConfirmRootPath,
		ConfirmManifestVersion: prevOther.ConfirmManifestVersion,
	})
	if !errors.Is(err, ErrConfirmStale) {
		t.Fatalf("expected ErrConfirmStale after new scan changed manifest, got %v", err)
	}

	// Fresh preview confirms cleanly.
	if err := removeRootConfirmed(t, ctx, s, r.ID); err != nil {
		t.Fatalf("fresh confirmed remove failed: %v", err)
	}
}

func TestV204Issue02ThreeWayStorageMismatchAndTargetIdentityGuard(t *testing.T) {
	ctx := context.Background()
	d, cov, dataDir, rootA := setupTestEnv(t)
	rootB := t.TempDir()

	s := New(d, cov, nil, Options{
		DataDir: dataDir,
		Prober:  fakeProber{fn: func(_ *storage.DownloadSource) (*cover.MediaProbeInfo, error) { return nil, nil }},
	})

	const rel = "Movies/SSIS-001/"
	putTestFile(t, rootA, rel+"SSIS-001.mp4", "video-a")
	nfoA := putTestFile(t, rootA, rel+"movie.nfo", "<movie><title>Title A</title></movie>")
	subA := putTestFile(t, rootA, rel+"SSIS-001.zh.srt", "1\n00:00:00,000 --> 00:00:01,000\nSub A\n")
	putTestFile(t, rootA, rel+"poster.jpg", string(makeTestJPEG(200, 300, color.RGBA{10, 20, 30, 255})))

	putTestFile(t, rootB, rel+"SSIS-001.mp4", "video-b")
	nfoB := putTestFile(t, rootB, rel+"movie.nfo", "<movie><title>Title B</title></movie>")
	subB := putTestFile(t, rootB, rel+"SSIS-001.zh.srt", "1\n00:00:00,000 --> 00:00:01,000\nSub B\n")

	_, item := scanOne(t, s, "/Movies")
	files, err := d.ListMediaFiles(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	var subID int64
	for _, f := range files {
		if f.Kind == "subtitle" {
			subID = f.ID
		}
	}

	// Switch LocalRoot to rootB -> ALL read/write operations on item must return ErrStorageMismatch!
	cfg, _ := d.LoadConfig(ctx)
	cfg.LocalRoot = rootB
	if err := d.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	if _, err := s.GetNFO(ctx, item.ID); !errors.Is(err, ErrStorageMismatch) {
		t.Fatalf("GetNFO expected ErrStorageMismatch, got %v", err)
	}
	if _, err := s.SaveNFO(ctx, item.ID, "<movie><title>Overwrite</title></movie>"); !errors.Is(err, ErrStorageMismatch) {
		t.Fatalf("SaveNFO expected ErrStorageMismatch, got %v", err)
	}
	if _, err := s.ListSubtitles(ctx, item.ID); !errors.Is(err, ErrStorageMismatch) {
		t.Fatalf("ListSubtitles expected ErrStorageMismatch, got %v", err)
	}
	if _, err := s.ReadSubtitlePreview(ctx, item.ID, subID, 10); !errors.Is(err, ErrStorageMismatch) {
		t.Fatalf("ReadSubtitlePreview expected ErrStorageMismatch, got %v", err)
	}
	if _, err := s.SaveSubtitleEdit(ctx, item.ID, subID, "1\n00:00:00,000 --> 00:00:01,000\nHack\n"); !errors.Is(err, ErrStorageMismatch) {
		t.Fatalf("SaveSubtitleEdit expected ErrStorageMismatch, got %v", err)
	}
	newTitle := "Changed"
	if _, err := s.UpdateItemMeta(ctx, item.ID, ItemMetaUpdate{Title: &newTitle}); !errors.Is(err, ErrStorageMismatch) {
		t.Fatalf("UpdateItemMeta expected ErrStorageMismatch, got %v", err)
	}
	if _, _, err := s.GetArtworkBytes(ctx, item.ID, "poster"); !errors.Is(err, ErrStorageMismatch) {
		t.Fatalf("GetArtworkBytes expected ErrStorageMismatch, got %v", err)
	}
	if _, err := s.ManualCropPoster(ctx, item.ID, 0, 0, 10, 10); !errors.Is(err, ErrStorageMismatch) {
		t.Fatalf("ManualCropPoster expected ErrStorageMismatch, got %v", err)
	}
	if _, err := s.ResolveStream(ctx, item.ID, "feature", false); !errors.Is(err, ErrStorageMismatch) {
		t.Fatalf("ResolveStream expected ErrStorageMismatch, got %v", err)
	}
	if _, err := s.ProbeItem(ctx, item.ID); !errors.Is(err, ErrStorageMismatch) {
		t.Fatalf("ProbeItem expected ErrStorageMismatch, got %v", err)
	}
	if _, err := s.ReorganizeItem(ctx, item.ID, ReorganizeOptions{}); !errors.Is(err, ErrStorageMismatch) {
		t.Fatalf("ReorganizeItem expected ErrStorageMismatch, got %v", err)
	}

	if b, _ := os.ReadFile(nfoB); string(b) != "<movie><title>Title B</title></movie>" {
		t.Fatalf("rootB movie.nfo was mutated: %q", string(b))
	}
	if b, _ := os.ReadFile(subB); !strings.Contains(string(b), "Sub B") {
		t.Fatalf("rootB subtitle was mutated: %q", string(b))
	}

	// Switch back to rootA, externally swap NFO and subtitle on disk -> overwrite must refuse with ErrIdentityConflict!
	cfg.LocalRoot = rootA
	if err := d.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	putTestFile(t, rootA, rel+"movie.nfo", "<movie><title>External Swap</title></movie>")
	if _, err := s.SaveNFO(ctx, item.ID, "<movie><title>My Edit</title></movie>"); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("SaveNFO expected ErrIdentityConflict after external NFO swap, got %v", err)
	}
	if b, _ := os.ReadFile(nfoA); !strings.Contains(string(b), "External Swap") {
		t.Fatalf("externally modified movie.nfo should be preserved, got %q", string(b))
	}

	putTestFile(t, rootA, rel+"SSIS-001.zh.srt", "1\n00:00:00,000 --> 00:00:01,000\nExternal Sub\n")
	if _, err := s.SaveSubtitleEdit(ctx, item.ID, subID, "1\n00:00:00,000 --> 00:00:01,000\nMy Sub\n"); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("SaveSubtitleEdit expected ErrIdentityConflict after external subtitle swap, got %v", err)
	}
	if b, _ := os.ReadFile(subA); !strings.Contains(string(b), "External Sub") {
		t.Fatalf("externally modified subtitle should be preserved, got %q", string(b))
	}
}

type failNthDeleteClient struct {
	*storage.LocalClient
	failAt int
	calls  int
}

func (c *failNthDeleteClient) DeleteFile(ctx context.Context, id string, pacer *storage.Pacer, what string) error {
	c.calls++
	if c.failAt > 0 && c.calls == c.failAt {
		return errors.New("injected mid-run delete failure")
	}
	return c.LocalClient.DeleteFile(ctx, id, pacer, what)
}

func TestV204Issue05BudgetAbortAndMidRunPartialReconcileRetry(t *testing.T) {
	ctx := context.Background()

	// Part 1: Pre-flight budget abort deletes ZERO files when opsNeeded > MaxOpsPerRun.
	d1, cov1, dataDir1, libRoot1 := setupTestEnv(t)
	cfg1, _ := d1.LoadConfig(ctx)
	cfg1.Engine.MaxOpsPerRun = 3
	if err := d1.SaveConfig(ctx, cfg1); err != nil {
		t.Fatal(err)
	}
	s1 := New(d1, cov1, nil, Options{DataDir: dataDir1})
	for i := 1; i <= 4; i++ {
		putTestFile(t, libRoot1, fmt.Sprintf("Movies/ABC-%03d.mp4", i), "video")
	}
	r1, err := s1.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: "/Movies"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s1.ScanRoot(ctx, r1.ID); err != nil {
		t.Fatal(err)
	}
	prev1, err := s1.PrepareRemoveRoot(ctx, r1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !prev1.ExceedsBudget || prev1.OpsNeeded != 4 || prev1.MaxOpsPerRun != 3 {
		t.Fatalf("expected budget exceeded preview, got %+v", prev1)
	}
	err = s1.RemoveRootWithOptions(ctx, r1.ID, RemoveRootOptions{
		DeleteFiles:            true,
		DeleteIndexItems:       true,
		Confirm:                true,
		ConfirmStorageScope:    prev1.ConfirmStorageScope,
		ConfirmRootPath:        prev1.ConfirmRootPath,
		ConfirmManifestVersion: prev1.ConfirmManifestVersion,
	})
	if !errors.Is(err, ErrOpsBudgetExceeded) {
		t.Fatalf("expected ErrOpsBudgetExceeded, got %v", err)
	}
	entries1, _ := os.ReadDir(filepath.Join(libRoot1, "Movies"))
	_, total1, _ := s1.ListItems(ctx, db.MediaFilter{RootID: r1.ID})
	if len(entries1) != 4 || total1 != 4 {
		t.Fatalf("budget abort must delete 0 files and keep 4 items, got files=%d items=%d", len(entries1), total1)
	}

	// Part 2: Mid-run failure reconciles deleted DB records, preserves remaining items, and allows retry!
	d2, cov2, dataDir2, libRoot2 := setupTestEnv(t)
	lc2, err := storage.NewLocalClient(libRoot2)
	if err != nil {
		t.Fatal(err)
	}
	flaky := &failNthDeleteClient{LocalClient: lc2, failAt: 3}
	s2 := New(d2, cov2, func(config.AppConfig) (storage.Client, error) { return flaky, nil }, Options{DataDir: dataDir2})
	for i := 1; i <= 4; i++ {
		putTestFile(t, libRoot2, fmt.Sprintf("Movies/DEF-%03d.mp4", i), "video")
	}
	r2, err := s2.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: "/Movies"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s2.ScanRoot(ctx, r2.ID); err != nil {
		t.Fatal(err)
	}
	prev2, err := s2.PrepareRemoveRoot(ctx, r2.ID)
	if err != nil {
		t.Fatal(err)
	}
	err = s2.RemoveRootWithOptions(ctx, r2.ID, RemoveRootOptions{
		DeleteFiles:            true,
		DeleteIndexItems:       true,
		Confirm:                true,
		ConfirmStorageScope:    prev2.ConfirmStorageScope,
		ConfirmRootPath:        prev2.ConfirmRootPath,
		ConfirmManifestVersion: prev2.ConfirmManifestVersion,
	})
	var partial *RemoveRootPartialError
	if !errors.As(err, &partial) || partial.Result.DeletedFiles != 2 || partial.Result.RemainingFiles != 2 || partial.Result.RemainingItems != 2 {
		t.Fatalf("expected RemoveRootPartialError(deleted=2, remaining=2, items=2), got %v", err)
	}
	entries2, _ := os.ReadDir(filepath.Join(libRoot2, "Movies"))
	_, total2, _ := s2.ListItems(ctx, db.MediaFilter{RootID: r2.ID})
	if len(entries2) != 2 || total2 != 2 {
		t.Fatalf("after mid-run failure expected 2 files & 2 indexed items, got files=%d items=%d", len(entries2), total2)
	}
	if _, rerr := s2.GetRoot(ctx, r2.ID); rerr != nil {
		t.Fatalf("root must remain until all tracked files are gone: %v", rerr)
	}

	// Retry clears remaining 2 files and deletes root cleanly.
	flaky.failAt = 0
	if err := removeRootConfirmed(t, ctx, s2, r2.ID); err != nil {
		t.Fatalf("retry root delete failed: %v", err)
	}
	entries2After, _ := os.ReadDir(filepath.Join(libRoot2, "Movies"))
	if len(entries2After) != 0 {
		t.Fatalf("expected all files removed on retry, got %v", entries2After)
	}
	if _, rerr := s2.GetRoot(ctx, r2.ID); !errors.Is(rerr, ErrNotFound) {
		t.Fatalf("expected root removed after retry, got %v", rerr)
	}
}

func TestV204Issue14ScanSkipsLockedItemAndDirWithoutPruning(t *testing.T) {
	ctx := context.Background()
	s, _, root := hookedLibrary(t)
	putTestFile(t, root, "Movies/SSIS-001/SSIS-001.mp4", "video-1")
	putTestFile(t, root, "Movies/ABP-002/ABP-002.mp4", "video-2")
	r, err := s.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: "/Movies"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ScanRoot(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	items, _, _ := s.ListItems(ctx, db.MediaFilter{RootID: r.ID})
	byNum := map[string]db.MediaItem{}
	for _, it := range items {
		byNum[it.Number] = it.MediaItem
	}
	ssis := byNum["SSIS-001"]
	abp := byNum["ABP-002"]

	// Simulate mid-replacement state: SSIS-001 video temporarily removed from disk (dir empty!) while item lease is held,
	// AND ABP-002 replaced on disk with a new file while dir lease is held.
	_ = os.Remove(filepath.Join(root, "Movies", "SSIS-001", "SSIS-001.mp4"))
	putTestFile(t, root, "Movies/ABP-002/ABP-002-4K.mp4", "video-2-4k")

	relItem := s.db.AcquireMediaItemLease(ssis.ID)
	defer relItem()
	relDir := s.db.AcquireMediaDirLease(abp.StorageScope, abp.TargetDir)
	defer relDir()

	scanRes, err := s.ScanRoot(ctx, r.ID)
	if err != nil {
		t.Fatalf("ScanRoot while locked: %v", err)
	}
	if len(scanRes.Errors) > 0 {
		t.Fatalf("unexpected scan errors: %v", scanRes.Errors)
	}
	// Both SSIS-001 and ABP-002 must survive without being pruned or duplicated!
	after, total, err := s.ListItems(ctx, db.MediaFilter{RootID: r.ID})
	if err != nil || total != 2 {
		t.Fatalf("expected exact 2 items preserved during locked scan, got total=%d items=%+v err=%v", total, after, err)
	}
	if _, err := s.getItem(ctx, ssis.ID); err != nil {
		t.Fatalf("locked SSIS-001 item was pruned: %v", err)
	}
	if gotABP, err := s.getItem(ctx, abp.ID); err != nil || gotABP.ItemKey != abp.ItemKey {
		t.Fatalf("dir-locked ABP-002 was modified/pruned: %+v err=%v", gotABP, err)
	}
}

func TestV204Issue15CrossRootReorganizePreservesItemIDAndRating(t *testing.T) {
	ctx := context.Background()
	s, _, root := hookedLibrary(t)
	putTestFile(t, root, "Movies/SSIS-101/SSIS-101.mp4", "video-101")
	putTestFile(t, root, "Movies/SSIS-101/movie.nfo", "<movie><title>Original</title><num>SSIS-101</num></movie>")
	if err := os.MkdirAll(filepath.Join(root, "NewLibrary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "OtherScope"), 0o755); err != nil {
		t.Fatal(err)
	}

	oldRoot, err := s.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: "/Movies"})
	if err != nil {
		t.Fatal(err)
	}
	newRoot, err := s.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: "/NewLibrary"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ScanRoot(ctx, oldRoot.ID); err != nil {
		t.Fatal(err)
	}
	items, _, err := s.ListItems(ctx, db.MediaFilter{RootID: oldRoot.ID})
	if err != nil || len(items) != 1 {
		t.Fatalf("expected 1 item under oldRoot, got len=%d err=%v", len(items), err)
	}
	origID := items[0].ID

	rating := 8
	if _, err := s.UpdateItemMeta(ctx, origID, ItemMetaUpdate{UserRating: &rating}); err != nil {
		t.Fatalf("UpdateItemMeta: %v", err)
	}

	res, err := s.ReorganizeItem(ctx, origID, ReorganizeOptions{
		Mode:          config.OrganizeModeMove,
		TargetRootDir: "/NewLibrary",
	})
	if err != nil {
		t.Fatalf("ReorganizeItem cross-root: %v", err)
	}
	if res.NewRootID != newRoot.ID {
		t.Fatalf("expected NewRootID=%d, got %d (res=%+v)", newRoot.ID, res.NewRootID, res)
	}
	if !strings.HasPrefix(res.NewDir, "/NewLibrary/") {
		t.Fatalf("expected virtual NewDir under /NewLibrary/, got %q", res.NewDir)
	}

	afterMove, err := s.getItem(ctx, origID)
	if err != nil {
		t.Fatalf("getItem after cross-root move: %v", err)
	}
	if afterMove.RootID != newRoot.ID || afterMove.UserRating != 8 || !strings.HasPrefix(afterMove.TargetDir, "/NewLibrary/") {
		t.Fatalf("unexpected moved item state: %+v", afterMove)
	}

	// Scan oldRoot then newRoot, and then reverse order — origID and UserRating=8 MUST survive!
	for i := 0; i < 2; i++ {
		if i == 0 {
			if _, err := s.ScanRoot(ctx, oldRoot.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := s.ScanRoot(ctx, newRoot.ID); err != nil {
				t.Fatal(err)
			}
		} else {
			if _, err := s.ScanRoot(ctx, newRoot.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := s.ScanRoot(ctx, oldRoot.ID); err != nil {
				t.Fatal(err)
			}
		}
		_, oldTotal, _ := s.ListItems(ctx, db.MediaFilter{RootID: oldRoot.ID})
		newItems, newTotal, _ := s.ListItems(ctx, db.MediaFilter{RootID: newRoot.ID})
		if oldTotal != 0 || newTotal != 1 || newItems[0].ID != origID || newItems[0].UserRating != 8 {
			t.Fatalf("pass %d: expected origID=%d rating=8 under newRoot, oldTotal=%d newItems=%+v", i, origID, oldTotal, newItems)
		}
	}

	// Cross-scope target root must be rejected with ErrStorageMismatch.
	otherScope := &db.LibraryRoot{
		Name:         "OtherScope",
		CategoryID:   "jav",
		Backend:      config.BackendLocal,
		StorageScope: "local:other-instance-mismatch",
		RootPath:     "/OtherScope",
		Status:       "online",
	}
	if err := s.db.UpsertLibraryRoot(ctx, otherScope); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReorganizeItem(ctx, origID, ReorganizeOptions{
		Mode:          config.OrganizeModeMove,
		TargetRootDir: "/OtherScope",
	}); !errors.Is(err, ErrStorageMismatch) {
		t.Fatalf("expected ErrStorageMismatch moving to different-scope root, got %v", err)
	}
}

type hookReplaceClient struct {
	*storage.LocalClient
	mu        sync.Mutex
	onReplace func(ctx context.Context, parentDirID, fileName string, data []byte, policy storage.OverwritePolicy, pacer *storage.Pacer) (storage.ReplaceResult, error, bool)
}

func (c *hookReplaceClient) ReplaceFile(ctx context.Context, parentDirID, fileName string, data []byte, policy storage.OverwritePolicy, pacer *storage.Pacer) (storage.ReplaceResult, error) {
	c.mu.Lock()
	fn := c.onReplace
	c.mu.Unlock()
	if fn != nil {
		if res, err, handled := fn(ctx, parentDirID, fileName, data, policy, pacer); handled {
			return res, err
		}
	}
	return c.LocalClient.ReplaceFile(ctx, parentDirID, fileName, data, policy, pacer)
}

func TestV204Issue16AtomicNFOSaveConcurrencyAndScanDuringDelivery(t *testing.T) {
	ctx := context.Background()
	d, cov, dataDir, libRoot := setupTestEnv(t)
	lc, err := storage.NewLocalClient(libRoot)
	if err != nil {
		t.Fatal(err)
	}
	hc := &hookReplaceClient{LocalClient: lc}
	s := New(d, cov, func(config.AppConfig) (storage.Client, error) { return hc, nil }, Options{DataDir: dataDir})

	nfoPath := putTestFile(t, libRoot, "Movies/SSIS-201/SSIS-201.mp4", "video")
	_ = nfoPath
	diskNFO := putTestFile(t, libRoot, "Movies/SSIS-201/movie.nfo", "<movie><title>Old Disk</title><num>SSIS-201</num></movie>")
	r, item := scanOne(t, s, "/Movies")

	// Part 1: During SaveNFO delivery (pending_sync in DB, old file still on disk), ScanRoot MUST NOT overwrite DB NFO.
	var scanErrDuringDelivery error
	hc.onReplace = func(_ context.Context, _ string, fileName string, _ []byte, _ storage.OverwritePolicy, _ *storage.Pacer) (storage.ReplaceResult, error, bool) {
		if !strings.EqualFold(fileName, "movie.nfo") {
			return storage.ReplaceResult{}, nil, false
		}
		// DB should already have pending_sync and new XML at this moment.
		assets, _ := d.ListMediaAssets(ctx, item.ID)
		nfoSt := ""
		for _, a := range assets {
			if a.Kind == "nfo" {
				nfoSt = a.Status
			}
		}
		if nfoSt != "pending_sync" {
			scanErrDuringDelivery = fmt.Errorf("expected nfo status pending_sync before delivery, got %q", nfoSt)
			return storage.ReplaceResult{}, errors.New("delivery failed"), true
		}
		// Run ScanRoot right while NFO delivery is in flight (disk still has "Old Disk").
		_, scanErrDuringDelivery = s.ScanRoot(ctx, r.ID)
		return storage.ReplaceResult{}, errors.New("transient cloud write error"), true
	}

	editedXML := `<?xml version="1.0" encoding="UTF-8"?><movie><title>Edited NFO</title><num>SSIS-201</num></movie>`
	detail, err := s.SaveNFO(ctx, item.ID, editedXML)
	if err != nil {
		t.Fatalf("SaveNFO expected durable DB save on delivery error, got %v", err)
	}
	if scanErrDuringDelivery != nil {
		t.Fatalf("in-flight scan error: %v", scanErrDuringDelivery)
	}
	if detail.NFODelivery == nil || detail.NFODelivery.Status != "failed" || !detail.NFODelivery.Retryable {
		t.Fatalf("expected failed retryable NFODelivery, got %+v", detail.NFODelivery)
	}
	gotDoc, err := s.GetNFO(ctx, item.ID)
	if err != nil || !strings.Contains(gotDoc.XML, "Edited NFO") {
		t.Fatalf("in-flight scan clobbered edited NFO! got=%+v err=%v", gotDoc, err)
	}
	if diskRaw, _ := os.ReadFile(diskNFO); !strings.Contains(string(diskRaw), "Old Disk") {
		t.Fatalf("expected disk NFO still old on failed delivery, got %q", string(diskRaw))
	}

	// Subsequent ScanRoot while failed must ALSO preserve DB NFO.
	putTestFile(t, libRoot, "Movies/SSIS-201/SSIS-201.zh.srt", "1\n00:00:00,000 --> 00:00:01,000\nSub\n")
	if _, err := s.ScanRoot(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if gotDoc, _ := s.GetNFO(ctx, item.ID); !strings.Contains(gotDoc.XML, "Edited NFO") {
		t.Fatalf("subsequent scan clobbered failed DB NFO: %s", gotDoc.XML)
	}

	// Part 2: Concurrent edit #2 advances revision; stale CompleteMediaNFODelivery(rev1) returns false without overwriting #2.
	it1, _ := s.getItem(ctx, item.ID)
	rev1, err := d.BeginMediaNFOSave(ctx, it1, `<movie><title>Edit 1</title><num>SSIS-201</num></movie>`, "fp-1")
	if err != nil {
		t.Fatal(err)
	}
	it2, _ := s.getItem(ctx, item.ID)
	rev2, err := d.BeginMediaNFOSave(ctx, it2, `<movie><title>Edit 2</title><num>SSIS-201</num></movie>`, "fp-2")
	if err != nil || rev2 <= rev1 {
		t.Fatalf("expected monotonic revision %d -> %d err=%v", rev1, rev2, err)
	}
	okStale, err := d.CompleteMediaNFODelivery(ctx, item.ID, rev1, &db.MediaAsset{
		MediaItemID: item.ID,
		Kind:        "nfo",
		AssetKey:    "nfo",
		Fingerprint: "fp-1",
		Status:      "present",
	})
	if err != nil || okStale {
		t.Fatalf("expected stale CompleteMediaNFODelivery(rev1) to return ok=false, got ok=%v err=%v", okStale, err)
	}
	hc.onReplace = nil
	if _, err := s.SaveNFO(ctx, item.ID, editedXML); err != nil {
		t.Fatalf("retry SaveNFO failed: %v", err)
	}
	if diskRaw, _ := os.ReadFile(diskNFO); !strings.Contains(string(diskRaw), "Edited NFO") {
		t.Fatalf("expected disk NFO synced on retry, got %q", string(diskRaw))
	}
}

func TestV204Issue17AlternateNFODestinationsAndScanIsolation(t *testing.T) {
	ctx := context.Background()
	d, cov, dataDir, libRoot := setupTestEnv(t)
	metaRoot := t.TempDir()
	strmRoot := t.TempDir()
	s := New(d, cov, nil, Options{DataDir: dataDir})

	mediaNFO := putTestFile(t, libRoot, "Movies/SSIS-301/SSIS-301.mp4", "video")
	_ = mediaNFO
	staleMediaNFO := putTestFile(t, libRoot, "Movies/SSIS-301/movie.nfo", "<movie><title>Stale Media Dir</title><num>SSIS-301</num></movie>")
	r, item := scanOne(t, s, "/Movies")

	// Mode 1: metadata_dir -> GetNFO returns metadata_dir NFO and ScanRoot ignores stale media-dir movie.nfo.
	cfg, _ := d.LoadConfig(ctx)
	cfg.Artwork.Enabled = true
	cfg.Artwork.GenerateNFO = true
	cfg.Artwork.Mode = config.ArtworkModeMetadataDir
	cfg.Artwork.MetadataRoot = metaRoot
	cfg.Cover.LocalStrmRoot = strmRoot
	if err := d.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	metaXML := `<?xml version="1.0" encoding="UTF-8"?><movie><title>MetaDir Authoritative</title><num>SSIS-301</num></movie>`
	detail, err := s.SaveNFO(ctx, item.ID, metaXML)
	if err != nil {
		t.Fatalf("SaveNFO metadata_dir: %v", err)
	}
	if detail.NFODelivery == nil || detail.NFODelivery.Status != "synced" {
		t.Fatalf("expected synced metadata_dir NFO, got %+v", detail.NFODelivery)
	}
	if staleRaw, _ := os.ReadFile(staleMediaNFO); !strings.Contains(string(staleRaw), "Stale Media Dir") {
		t.Fatalf("media-dir movie.nfo should not be touched in metadata_dir mode, got %q", string(staleRaw))
	}
	// Mutate DB NFO to ensure GetNFO actively prefers metadata_dir over stale media-dir and DB if edited/present.
	if got, err := s.GetNFO(ctx, item.ID); err != nil || !strings.Contains(got.XML, "MetaDir Authoritative") {
		t.Fatalf("GetNFO metadata_dir expected MetaDir Authoritative, got %+v err=%v", got, err)
	}
	// Add subtitle to force ScanRoot to re-index this directory.
	putTestFile(t, libRoot, "Movies/SSIS-301/SSIS-301.zh.srt", "1\n00:00:00,000 --> 00:00:01,000\nSub\n")
	if _, err := s.ScanRoot(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetNFO(ctx, item.ID); err != nil || !strings.Contains(got.XML, "MetaDir Authoritative") {
		t.Fatalf("ScanRoot overwrote metadata_dir NFO with stale media-dir NFO! got=%+v err=%v", got, err)
	}

	// Mode 2: local_strm -> SaveNFO writes under strmRoot and ScanRoot does not clobber with stale media-dir movie.nfo.
	cfg.Artwork.Mode = config.ArtworkModeLocalStrm
	if err := d.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	strmXML := `<?xml version="1.0" encoding="UTF-8"?><movie><title>LocalStrm Authoritative</title><num>SSIS-301</num></movie>`
	detail, err = s.SaveNFO(ctx, item.ID, strmXML)
	if err != nil || detail.NFODelivery == nil || detail.NFODelivery.Status != "synced" {
		t.Fatalf("SaveNFO local_strm failed: detail=%+v err=%v", detail, err)
	}
	putTestFile(t, libRoot, "Movies/SSIS-301/SSIS-301.en.srt", "1\n00:00:00,000 --> 00:00:01,000\nSub2\n")
	if _, err := s.ScanRoot(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetNFO(ctx, item.ID); err != nil || !strings.Contains(got.XML, "LocalStrm Authoritative") {
		t.Fatalf("ScanRoot overwrote local_strm NFO with stale media-dir NFO! got=%+v err=%v", got, err)
	}
}

type failReadbackAfterCopyClient struct {
	*storage.LocalClient
	mu             sync.Mutex
	copies         int
	failNextTarget bool
}

func (c *failReadbackAfterCopyClient) CopyFile(ctx context.Context, srcID, targetDirID, newName string, pacer *storage.Pacer) (string, error) {
	id, err := c.LocalClient.CopyFile(ctx, srcID, targetDirID, newName, pacer)
	if err == nil {
		c.mu.Lock()
		c.copies++
		if c.copies == 2 {
			c.failNextTarget = true
		}
		c.mu.Unlock()
	}
	return id, err
}

func (c *failReadbackAfterCopyClient) ListDir(ctx context.Context, dirID string) ([]storage.Entry, error) {
	c.mu.Lock()
	fail := c.failNextTarget
	if fail {
		c.failNextTarget = false
	}
	c.mu.Unlock()
	if fail && strings.HasPrefix(dirID, "/Library/") {
		return nil, errors.New("transient ListDir failure right after CopyFile")
	}
	return c.LocalClient.ListDir(ctx, dirID)
}

func TestV204Issue21CopyRollbackBeforeListDirReadback(t *testing.T) {
	ctx := context.Background()
	d, cov, dataDir, libRoot := setupTestEnv(t)
	lc, err := storage.NewLocalClient(libRoot)
	if err != nil {
		t.Fatal(err)
	}
	flaky := &failReadbackAfterCopyClient{LocalClient: lc}
	s := New(d, cov, func(config.AppConfig) (storage.Client, error) { return flaky, nil }, Options{DataDir: dataDir})

	putTestFile(t, libRoot, "Inbox/SSIS-401/SSIS-401-CD1.mp4", "cd1-data")
	putTestFile(t, libRoot, "Inbox/SSIS-401/SSIS-401-CD2.mp4", "cd2-data")
	if err := os.MkdirAll(filepath.Join(libRoot, "Library"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, item := scanOne(t, s, "/Inbox")

	_, err = s.ReorganizeItem(ctx, item.ID, ReorganizeOptions{
		Mode:          config.OrganizeModeCopy,
		TargetRootDir: "/Library",
		DirTemplate:   "SSIS-401",
	})
	if err == nil {
		t.Fatal("expected ReorganizeItem to fail on transient ListDir readback")
	}
	// Both CD1 and CD2 copied before ListDir failed on CD2 MUST have been rolled back cleanly.
	dstDir := filepath.Join(libRoot, "Library", "SSIS-401")
	entries, readErr := os.ReadDir(dstDir)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("expected rolled-back copy directory empty (no stranded duplicate), got %v", entries)
	}

	// Retry copy -> must succeed with zero blocking duplicate!
	flaky.copies = 100
	flaky.failNextTarget = false
	res, err := s.ReorganizeItem(ctx, item.ID, ReorganizeOptions{
		Mode:          config.OrganizeModeCopy,
		TargetRootDir: "/Library",
		DirTemplate:   "SSIS-401",
	})
	if err != nil {
		t.Fatalf("retry ReorganizeItem failed after rollback: %v", err)
	}
	if !strings.HasPrefix(res.NewDir, "/Library/SSIS-401") {
		t.Fatalf("unexpected retry NewDir: %+v", res)
	}
	entriesAfter, err := os.ReadDir(dstDir)
	if err != nil || len(entriesAfter) != 2 {
		t.Fatalf("expected exact 2 copied parts on retry, got %v err=%v", entriesAfter, err)
	}
}

func TestV204Issue24SharedArtworkCopyOnMultiWorkMove(t *testing.T) {
	ctx := context.Background()
	s, _, root := hookedLibrary(t)
	posterBytes := string(makeTestJPEG(120, 180, color.RGBA{200, 10, 10, 255}))
	thumbBytes := string(makeTestJPEG(180, 120, color.RGBA{10, 200, 10, 255}))

	// Scan SSIS-501 alone with poster.jpg + thumb.jpg first so its media_assets point to the shared dir.
	putTestFile(t, root, "Inbox/Shared/SSIS-501.mp4", "video-501")
	origPoster := putTestFile(t, root, "Inbox/Shared/poster.jpg", posterBytes)
	origThumb := putTestFile(t, root, "Inbox/Shared/thumb.jpg", thumbBytes)
	if err := os.MkdirAll(filepath.Join(root, "Library"), 0o755); err != nil {
		t.Fatal(err)
	}
	inboxRoot, ssis := scanOne(t, s, "/Inbox")
	libRoot, err := s.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: "/Library"})
	if err != nil {
		t.Fatal(err)
	}

	// Capture scanned poster asset identity before ABP-502 arrives.
	origAssets, err := s.db.ListMediaAssets(ctx, ssis.ID)
	if err != nil {
		t.Fatal(err)
	}
	var origPosterAsset *db.MediaAsset
	for i := range origAssets {
		if origAssets[i].Kind == "poster" {
			cp := origAssets[i]
			origPosterAsset = &cp
			break
		}
	}
	if origPosterAsset == nil || origPosterAsset.CloudFileID == "" {
		t.Fatalf("expected SSIS-501 poster asset with CloudFileID, got %+v", origAssets)
	}

	// Now sibling ABP-502 appears in the same shared dir -> directory is now multi-work.
	putTestFile(t, root, "Inbox/Shared/ABP-502.mp4", "video-502")
	if _, err := s.ScanRoot(ctx, inboxRoot.ID); err != nil {
		t.Fatal(err)
	}
	items, _, _ := s.ListItems(ctx, db.MediaFilter{RootID: inboxRoot.ID})
	var abpID int64
	for _, it := range items {
		if it.Number == "ABP-502" {
			abpID = it.ID
		}
	}
	if abpID == 0 {
		t.Fatalf("expected sibling ABP-502 indexed in Shared dir, items=%+v", items)
	}
	// Restore/share real poster identity onto both items (simulating shared poster indexed on both siblings).
	ssisPosterCopy := *origPosterAsset
	ssisPosterCopy.ID = 0
	ssisPosterCopy.MediaItemID = ssis.ID
	ssisPosterCopy.Status = "present"
	abpPosterCopy := *origPosterAsset
	abpPosterCopy.ID = 0
	abpPosterCopy.MediaItemID = abpID
	abpPosterCopy.Status = "present"
	if err := s.db.UpsertMediaAsset(ctx, &ssisPosterCopy); err != nil {
		t.Fatal(err)
	}
	if err := s.db.UpsertMediaAsset(ctx, &abpPosterCopy); err != nil {
		t.Fatal(err)
	}

	// Move SSIS-501 out of shared dir to /Library/SSIS-501 -> shared poster MUST be copied, leaving original for ABP-502!
	res, err := s.ReorganizeItem(ctx, ssis.ID, ReorganizeOptions{
		Mode:          config.OrganizeModeMove,
		TargetRootDir: "/Library",
		DirTemplate:   "SSIS-501",
	})
	if err != nil {
		t.Fatalf("ReorganizeItem SSIS-501 out of shared dir: %v", err)
	}
	if res.NewRootID != libRoot.ID {
		t.Fatalf("expected NewRootID=%d, got %+v", libRoot.ID, res)
	}
	if _, statErr := os.Stat(origPoster); statErr != nil {
		t.Fatalf("original shared poster.jpg must stay untouched for sibling ABP-502: %v", statErr)
	}
	if _, statErr := os.Stat(origThumb); statErr != nil {
		t.Fatalf("original shared thumb.jpg must stay untouched for sibling ABP-502: %v", statErr)
	}
	movedPoster := filepath.Join(root, "Library", "SSIS-501", "poster.jpg")
	if b, err := os.ReadFile(movedPoster); err != nil || string(b) != posterBytes {
		t.Fatalf("expected copied poster.jpg in new SSIS-501 dir, err=%v len=%d", err, len(b))
	}

	// Rescan both roots -> SSIS-501 keeps its copied poster and ABP-502 still has the original poster!
	if _, err := s.ScanRoot(ctx, inboxRoot.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ScanRoot(ctx, libRoot.ID); err != nil {
		t.Fatal(err)
	}
	if b, _, err := s.GetArtworkBytes(ctx, ssis.ID, "poster"); err != nil || len(b) == 0 {
		t.Fatalf("expected SSIS-501 poster present after rescan: len=%d err=%v", len(b), err)
	}
	if b, _, err := s.GetArtworkBytes(ctx, abpID, "poster"); err != nil || len(b) == 0 {
		t.Fatalf("expected ABP-502 poster present after rescan: len=%d err=%v", len(b), err)
	}
}
