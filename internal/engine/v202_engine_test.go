package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/replacement"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// seedLocalLibraryMovie writes a library video (+ optional sidecars) to disk and indexes it in media_items/media_files.
func seedLocalLibraryMovie(
	t *testing.T,
	database *db.DB,
	root string,
	lc *storage.LocalClient,
	relDir string,
	fileNames []string,
	number string,
	qualityTier string,
	payloads [][]byte,
	mtime time.Time,
	sidecars []string,
) (*db.MediaItem, []string) {
	t.Helper()
	ctx := context.Background()
	osDir := v202OSPath(root, relDir)
	if err := os.MkdirAll(osDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var filePaths []string
	var totalSize int64
	var mfList []db.MediaFile
	for i, name := range fileNames {
		p := filepath.Join(osDir, name)
		data := payloads[i]
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, mtime, mtime)
		storageID := joinCD2ChildPath(relDir, name)
		fp, err := storage.ComputeFileSHA256(ctx, lc, storageID)
		if err != nil {
			t.Fatalf("ComputeFileSHA256(%s): %v", storageID, err)
		}
		totalSize += int64(len(data))
		filePaths = append(filePaths, storageID)
		part := 0
		if len(fileNames) > 1 {
			part = i + 1
		}
		mfList = append(mfList, db.MediaFile{
			Kind:          "video",
			FileName:      name,
			FilePath:      storageID,
			StorageFileID: storageID,
			Size:          int64(len(data)),
			Mtime:         mtime.Unix(),
			Part:          part,
			Fingerprint:   fp,
		})
	}
	mi := &db.MediaItem{
		ItemKey:       db.CanonicalMediaItemKeyForScope(lc.StorageInstanceID(), relDir, "jav:"+strings.ToLower(number)),
		CategoryID:    "jav",
		Number:        number,
		Title:         number + " Indexed Title",
		QualityTier:   qualityTier,
		TargetDir:     relDir,
		TargetDirID:   relDir,
		PrimaryFileID: filePaths[0],
		FileSize:      totalSize,
		StorageScope:  lc.StorageInstanceID(),
		IngestedAt:    mtime.Unix(),
	}
	if err := database.UpsertMediaItem(ctx, mi); err != nil {
		t.Fatal(err)
	}
	if err := database.ReplaceMediaFilesForItem(ctx, mi.ID, mfList); err != nil {
		t.Fatal(err)
	}
	for _, sc := range sidecars {
		scPath := filepath.Join(osDir, sc)
		if err := os.WriteFile(scPath, []byte("shared-"+sc), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(scPath, mtime, mtime)
		scID := joinCD2ChildPath(relDir, sc)
		kind := "poster"
		if strings.HasSuffix(sc, ".nfo") {
			kind = "nfo"
		}
		if err := database.UpsertMediaAsset(ctx, &db.MediaAsset{
			MediaItemID: mi.ID,
			Kind:        kind,
			AssetKey:    sc,
			LocalPath:   scID,
			CloudFileID: scID,
			Status:      "present",
		}); err != nil {
			t.Fatal(err)
		}
	}
	return mi, filePaths
}

func TestV202_ScopedCopyAndTargetIsolationWithAutoReplace(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1735000000, 0)
	oldTime := now.Add(-2 * time.Hour)
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)

	// Case 1: Scoped copy to /selected with AutoReplace=true while 720p is in /library/jav:
	// MUST leave source 4K & /library/jav 720p untouched and place 4K copy under /selected.
	rootA := t.TempDir()
	lcA, err := storage.NewLocalClient(rootA)
	if err != nil {
		t.Fatal(err)
	}
	dbA := newTestDB(t)
	_ = os.MkdirAll(filepath.Join(rootA, "selected"), 0o755)
	_ = os.MkdirAll(filepath.Join(rootA, "inbox", "selected", "SSIS-001-4K"), 0o755)
	src4K := filepath.Join(rootA, "inbox", "selected", "SSIS-001-4K", "SSIS-001.4k.mp4")
	if err := os.WriteFile(src4K, bytes.Repeat([]byte("4K"), 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(src4K, oldTime, oldTime)
	_ = os.Chtimes(filepath.Dir(src4K), oldTime, oldTime)

	_, libPaths := seedLocalLibraryMovie(
		t, dbA, rootA, lcA,
		"/library/jav/三上悠亚/SSIS-001 日本語タイトル",
		[]string{"SSIS-001-720p.mp4"},
		"SSIS-001", "720P",
		[][]byte{bytes.Repeat([]byte("720"), 400000)},
		oldTime, nil,
	)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = rootA
	cfg.JavInbox = "/inbox/jav"
	cfg.JavLibrary = "/library/jav"
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Artwork.Enabled = false
	cfg.Artwork.GenerateNFO = false
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.SettleMinutes = 5
	cfg.Engine.DuplicateIntercept = false
	cfg.Replacement.Enabled = true
	cfg.Replacement.AutoReplace = true
	if err := dbA.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(dbA, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lcA, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	rec, err := eng.RunScopedOrganize(ctx, ScopedOrganizeRequest{
		SourceDir:  "/inbox/selected",
		TargetDir:  "/selected",
		CategoryID: "jav",
		Mode:       config.OrganizeModeCopy,
	})
	if err != nil || rec.IngestedCount != 1 {
		t.Fatalf("RunScopedOrganize(copy) = (%+v, %v)", rec, err)
	}
	// Source 4K and /library/jav 720p must remain untouched.
	if _, err := os.Stat(src4K); err != nil {
		t.Fatalf("source 4K must stay untouched in copy mode: %v", err)
	}
	if _, err := os.Stat(v202OSPath(rootA, libPaths[0])); err != nil {
		t.Fatalf("/library/jav 720p must stay untouched: %v", err)
	}
	selCopy := v202OSPath(rootA, "/selected/三上悠亚/SSIS-001 日本語タイトル/SSIS-001.mp4")
	if _, err := os.Stat(selCopy); err != nil {
		t.Fatalf("expected 4K copy at %s: %v", selCopy, err)
	}

	// Case 2: Cross-root StorageScope isolation: Root B has its own config & client,
	// DB still holds Root A's 720p item at /library/jav/... with StorageScope=local:rootA.
	// Root B move into /library/jav MUST NOT match Root A's item for auto-replace.
	rootB := t.TempDir()
	lcB, err := storage.NewLocalClient(rootB)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(rootB, "inbox", "jav", "SSIS-001"), 0o755)
	_ = os.MkdirAll(filepath.Join(rootB, "library", "jav"), 0o755)
	srcB := filepath.Join(rootB, "inbox", "jav", "SSIS-001", "SSIS-001-4K.mp4")
	if err := os.WriteFile(srcB, bytes.Repeat([]byte("B4"), 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(srcB, oldTime, oldTime)
	_ = os.Chtimes(filepath.Dir(srcB), oldTime, oldTime)

	cfg.LocalRoot = rootB
	if err := dbA.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	engB := New(dbA, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lcB, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	recB, err := engB.RunOnce(ctx, nil, "manual")
	if err != nil || recB.IngestedCount != 1 {
		t.Fatalf("RunOnce on Root B = (%+v, %v)", recB, err)
	}
	// Root A's 720p must remain untouched and no replacement record created.
	if _, err := os.Stat(v202OSPath(rootA, libPaths[0])); err != nil {
		t.Fatalf("Root A 720p must remain untouched: %v", err)
	}
	if repls, _ := dbA.ListReplacementRecords(ctx, "", 0, 10); len(repls) != 0 {
		t.Fatalf("expected 0 replacements across distinct storage scopes, got %d", len(repls))
	}
}

func TestV202_PendingReplacementApprovalOverridesAndSharedAssets(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1735000000, 0)
	oldTime := now.Add(-2 * time.Hour)
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)

	root := t.TempDir()
	lc, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	database := newTestDB(t)

	// Existing 720p inside /selected sharing poster.jpg + movie.nfo with another work.
	mi1, oldPaths := seedLocalLibraryMovie(
		t, database, root, lc,
		"/selected/三上悠亚/SSIS-001 日本語タイトル",
		[]string{"SSIS-001-720p.mp4"},
		"SSIS-001", "720P",
		[][]byte{bytes.Repeat([]byte("720"), 400000)},
		oldTime,
		[]string{"poster.jpg", "movie.nfo"},
	)
	// Second movie referencing the exact same poster.jpg & movie.nfo in media_assets.
	mi2 := &db.MediaItem{
		ItemKey:      db.CanonicalMediaItemKeyForScope(lc.StorageInstanceID(), "/selected/三上悠亚/SSIS-001 日本語タイトル", "jav:ssis-002"),
		CategoryID:   "jav",
		Number:       "SSIS-002",
		Title:        "SSIS-002 Companion",
		TargetDir:    "/selected/三上悠亚/SSIS-001 日本語タイトル",
		TargetDirID:  "/selected/三上悠亚/SSIS-001 日本語タイトル",
		StorageScope: lc.StorageInstanceID(),
	}
	if err := database.UpsertMediaItem(ctx, mi2); err != nil {
		t.Fatal(err)
	}
	for _, sc := range []string{"poster.jpg", "movie.nfo"} {
		scID := "/selected/三上悠亚/SSIS-001 日本語タイトル/" + sc
		kind := "poster"
		if sc == "movie.nfo" {
			kind = "nfo"
		}
		if err := database.UpsertMediaAsset(ctx, &db.MediaAsset{
			MediaItemID: mi2.ID,
			Kind:        kind,
			AssetKey:    sc,
			LocalPath:   scID,
			CloudFileID: scID,
			Status:      "present",
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Incoming 4K in /inbox/selected.
	_ = os.MkdirAll(filepath.Join(root, "inbox", "selected", "SSIS-001-4K"), 0o755)
	in4K := filepath.Join(root, "inbox", "selected", "SSIS-001-4K", "SSIS-001.4k.mp4")
	if err := os.WriteFile(in4K, bytes.Repeat([]byte("4K"), 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(in4K, oldTime, oldTime)
	_ = os.Chtimes(filepath.Dir(in4K), oldTime, oldTime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = root
	cfg.JavInbox = "/inbox/jav"
	cfg.JavLibrary = "/library/jav"
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Artwork.Enabled = false
	cfg.Artwork.GenerateNFO = false
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.SettleMinutes = 5
	cfg.Replacement.Enabled = true
	cfg.Replacement.AutoReplace = false // holds pending replacement!
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	rec, err := eng.RunScopedOrganize(ctx, ScopedOrganizeRequest{
		SourceDir:  "/inbox/selected",
		TargetDir:  "/selected",
		CategoryID: "jav",
		Mode:       config.OrganizeModeMove,
	})
	if err != nil || rec.ReviewCount != 1 {
		t.Fatalf("RunScopedOrganize(pending repl) = (%+v, %v)", rec, err)
	}

	plans, err := database.ListOrganizePlans(ctx, rec.ID, "", 10)
	if err != nil || len(plans) != 1 {
		t.Fatalf("ListOrganizePlans = (%+v, %v)", plans, err)
	}
	var snap organizePlanSnapshot
	if err := json.Unmarshal([]byte(plans[0].PlanJSON), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.TaskKind != snapshotTaskReplacement || snap.ReplacementMediaItemID != mi1.ID ||
		snap.ExplicitMode != config.OrganizeModeMove || snap.ExplicitTargetDir != "/selected" ||
		snap.StorageInstanceID != lc.StorageInstanceID() {
		t.Fatalf("unexpected replacement snapshot: %+v", snap)
	}

	// Mutate category defaults AFTER snapshot creation: explicit overrides MUST still allow approval!
	for i := range cfg.Categories {
		if cfg.Categories[i].ID == "jav" {
			cfg.Categories[i].OrganizeMode = config.OrganizeModeCopy
			cfg.Categories[i].LibraryDir = "/library/other"
		}
	}
	cfg.JavLibrary = "/library/other"
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	hist, err := eng.ApproveOrganizePlan(ctx, plans[0].ID)
	if err != nil || hist == nil || hist.Action != "replaced" {
		t.Fatalf("ApproveOrganizePlan(replacement) = (%+v, %v)", hist, err)
	}
	// Shared poster.jpg & movie.nfo MUST still exist in /selected/...!
	for _, sc := range []string{"poster.jpg", "movie.nfo"} {
		if _, err := os.Stat(v202OSPath(root, "/selected/三上悠亚/SSIS-001 日本語タイトル/"+sc)); err != nil {
			t.Fatalf("shared asset %s was deleted during replacement: %v", sc, err)
		}
	}
	// Old 720p moved to recycle, new 4K installed in /selected/...
	if _, err := os.Stat(v202OSPath(root, oldPaths[0])); !os.IsNotExist(err) {
		t.Fatalf("old 720p should be recycled, still at %s", oldPaths[0])
	}
	if _, err := os.Stat(v202OSPath(root, "/selected/三上悠亚/SSIS-001 日本語タイトル/SSIS-001.mp4")); err != nil {
		t.Fatalf("installed 4K missing: %v", err)
	}
}

func TestV202_MultiPartReplaceDBSyncMiddleByteMutationAndRestore(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1735000000, 0)
	oldTime := now.Add(-2 * time.Hour)
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)

	root := t.TempDir()
	lc, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	database := newTestDB(t)

	mi, oldPaths := seedLocalLibraryMovie(
		t, database, root, lc,
		"/library/jav/三上悠亚/SSIS-001 日本語タイトル",
		[]string{"SSIS-001-720p.mp4"},
		"SSIS-001", "720P",
		[][]byte{bytes.Repeat([]byte("720"), 400000)},
		oldTime, nil,
	)

	// Incoming 4K multi-part CD1 + CD2.
	inDir := filepath.Join(root, "inbox", "jav", "SSIS-001-4K")
	_ = os.MkdirAll(inDir, 0o755)
	cd1 := filepath.Join(inDir, "SSIS-001-CD1-4K.mp4")
	cd2 := filepath.Join(inDir, "SSIS-001-CD2-4K.mp4")
	cd1Bytes := bytes.Repeat([]byte("C1"), 700000)
	cd2Bytes := bytes.Repeat([]byte("C2"), 650000)
	if err := os.WriteFile(cd1, cd1Bytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cd2, cd2Bytes, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(cd1, oldTime, oldTime)
	_ = os.Chtimes(cd2, oldTime, oldTime)
	_ = os.Chtimes(inDir, oldTime, oldTime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = root
	cfg.JavInbox = "/inbox/jav"
	cfg.JavLibrary = "/library/jav"
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Artwork.Enabled = false
	cfg.Artwork.GenerateNFO = false
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.SettleMinutes = 5
	cfg.Replacement.Enabled = true
	cfg.Replacement.AutoReplace = true
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	rec, err := eng.RunOnce(ctx, nil, "manual")
	if err != nil || rec.IngestedCount != 1 {
		t.Fatalf("RunOnce(multi-part auto-replace) = (%+v, %v)", rec, err)
	}

	hists, _, _ := database.QueryHistory(ctx, db.HistoryFilter{Action: "replaced", PageSize: 10})
	if len(hists) != 1 || len(hists[0].KeptFiles) != 2 {
		t.Fatalf("expected replaced history with 2 kept files (CD1+CD2), got %+v", hists)
	}
	afterMI, err := database.GetMediaItem(ctx, mi.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterMI.QualityTier != "4K" || afterMI.FileSize != int64(len(cd1Bytes)+len(cd2Bytes)) {
		t.Fatalf("media_item not synced after multi-part replace: %+v", afterMI)
	}
	afterFiles, _ := database.ListMediaFiles(ctx, mi.ID)
	if len(afterFiles) != 2 {
		t.Fatalf("expected 2 media_files (CD1+CD2), got %+v", afterFiles)
	}
	for _, mf := range afterFiles {
		if !storage.IsContentHash(mf.Fingerprint) || mf.Mtime == 0 {
			t.Fatalf("expected full SHA-256 + mtime on %+v", mf)
		}
	}

	repls, _ := database.ListReplacementRecords(ctx, replacement.StatusReplaced, mi.ID, 10)
	if len(repls) != 1 {
		t.Fatalf("expected 1 replacement record, got %d", len(repls))
	}

	// Mutate 1 middle byte of installed CD1 preserving exact size + mtime -> Restore MUST reject!
	instCD1 := v202OSPath(root, "/library/jav/三上悠亚/SSIS-001 日本語タイトル/SSIS-001-CD1.mp4")
	st1, _ := os.Stat(instCD1)
	mut := append([]byte(nil), cd1Bytes...)
	mut[len(mut)/2] ^= 0xff
	if err := os.WriteFile(instCD1, mut, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(instCD1, st1.ModTime(), st1.ModTime())

	svc := eng.NewReplacementService(lc, cfg.Replacement)
	if _, err := svc.Restore(ctx, repls[0].ID); err == nil {
		t.Fatal("Restore must reject 1-byte middle mutation with preserved mtime")
	}

	// Repair CD1 back to original bytes & mtime, then Restore succeeds and reverts DB back to 720p!
	if err := os.WriteFile(instCD1, cd1Bytes, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(instCD1, st1.ModTime(), st1.ModTime())
	restRes, err := svc.Restore(ctx, repls[0].ID)
	if err != nil || !restRes.MediaSynced {
		t.Fatalf("Restore = (%+v, %v)", restRes, err)
	}
	restoredMI, _ := database.GetMediaItem(ctx, mi.ID)
	restoredFiles, _ := database.ListMediaFiles(ctx, mi.ID)
	if restoredMI.QualityTier != "720P" || len(restoredFiles) != 1 || restoredFiles[0].FilePath != oldPaths[0] {
		t.Fatalf("Restore did not revert DB to 720p: mi=%+v files=%+v", restoredMI, restoredFiles)
	}
	if _, err := os.Stat(v202OSPath(root, oldPaths[0])); err != nil {
		t.Fatalf("720p file missing after restore: %v", err)
	}
}

func TestV202_RemoteAutoReplaceStopsWithoutCorruptingManualApproval(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1735000000, 0)
	oldTime := now.Add(-2 * time.Hour)
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	ms.strictMissingDirs = true
	inbox := ms.ensurePath("/inbox/jav")
	libDir := ms.ensurePath("/library/jav/三上悠亚/SSIS-001 日本語タイトル")
	oldID := ms.addFile(libDir, "SSIS-001-720p.mp4", 300<<20, oldTime.Unix())

	inDir := ms.addDir(inbox, "SSIS-001-4K", oldTime.Unix())
	ms.addFile(inDir, "SSIS-001.4k.mp4", 900<<20, oldTime.Unix())

	mi := &db.MediaItem{
		ItemKey:       db.CanonicalMediaItemKeyForScope("cd2:127.0.0.1:19798", libDir, "jav:ssis-001"),
		CategoryID:    "jav",
		Number:        "SSIS-001",
		Title:         "SSIS-001",
		QualityTier:   "720P",
		TargetDir:     libDir,
		TargetDirID:   libDir,
		PrimaryFileID: oldID,
		FileSize:      300 << 20,
		StorageScope:  "cd2:127.0.0.1:19798",
	}
	if err := database.UpsertMediaItem(ctx, mi); err != nil {
		t.Fatal(err)
	}
	if err := database.ReplaceMediaFilesForItem(ctx, mi.ID, []db.MediaFile{{
		Kind:          "video",
		FileName:      "SSIS-001-720p.mp4",
		FilePath:      oldID,
		StorageFileID: oldID,
		Size:          300 << 20,
		Mtime:         oldTime.Unix(),
	}}); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.JavInbox = "/inbox/jav"
	cfg.JavLibrary = "/library/jav"
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Artwork.Enabled = false
	cfg.Artwork.GenerateNFO = false
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.SettleMinutes = 5
	cfg.Replacement.Enabled = true
	cfg.Replacement.AutoReplace = true
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	// Subcase A: Remote backend WITH complete StorageFileID + Size + Mtime succeeds automatically.
	rec, err := eng.RunOnce(ctx, nil, "manual")
	if err != nil || rec.ReviewCount != 0 || rec.IngestedCount != 1 {
		t.Fatalf("CD2 AutoReplace with StorageFileID+Size+Mtime should auto-execute, got (%+v, %v)", rec, err)
	}

	// Subcase B: Incomplete remote identity (Mtime == 0) MUST hold in review and still allow manual approval.
	database2 := newTestDB(t)
	ms2 := newMockStorage(config.BackendCD2)
	ms2.strictMissingDirs = true
	inbox2 := ms2.ensurePath("/inbox/jav")
	libDir2 := ms2.ensurePath("/library/jav/三上悠亚/SSIS-001 日本語タイトル")
	oldID2 := ms2.addFile(libDir2, "SSIS-001-720p.mp4", 300<<20, 0) // Mtime=0 -> incomplete remote lock
	inDir2 := ms2.addDir(inbox2, "SSIS-001-4K", 0)
	ms2.addFile(inDir2, "SSIS-001.4k.mp4", 900<<20, 0)
	mi2 := &db.MediaItem{
		ItemKey:       db.CanonicalMediaItemKeyForScope("cd2:127.0.0.1:19798", libDir2, "jav:ssis-001"),
		CategoryID:    "jav",
		Number:        "SSIS-001",
		Title:         "SSIS-001",
		QualityTier:   "720P",
		TargetDir:     libDir2,
		TargetDirID:   libDir2,
		PrimaryFileID: oldID2,
		FileSize:      300 << 20,
		StorageScope:  "cd2:127.0.0.1:19798",
	}
	if err := database2.UpsertMediaItem(ctx, mi2); err != nil {
		t.Fatal(err)
	}
	if err := database2.ReplaceMediaFilesForItem(ctx, mi2.ID, []db.MediaFile{{
		Kind:          "video",
		FileName:      "SSIS-001-720p.mp4",
		FilePath:      oldID2,
		StorageFileID: oldID2,
		Size:          300 << 20,
		Mtime:         0,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := database2.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	eng2 := New(database2, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms2, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	rec2, err := eng2.RunOnce(ctx, nil, "manual")
	if err != nil || rec2.ReviewCount != 1 || rec2.IngestedCount != 0 {
		t.Fatalf("CD2 AutoReplace with missing Mtime must hold in review, got (%+v, %v)", rec2, err)
	}
	revs, _ := database2.ListReviewItems(ctx, "pending")
	if len(revs) != 1 {
		t.Fatalf("expected 1 pending review, got %d", len(revs))
	}
	hist, err := eng2.ApproveReviewItem(ctx, revs[0].ID, false)
	if err != nil || hist == nil || hist.Action != "replaced" {
		t.Fatalf("manual ApproveReviewItem(replacement) on CD2 = (%+v, %v), plan # %d status %s reason %s", hist, err, revs[0].PlanID, revs[0].PlanStatus, revs[0].Reason)
	}
}

func TestV202_SnapshotsWorkbenchRescrapeDismissAndPreviewEnforcement(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1735000000, 0)
	oldTime := now.Add(-2 * time.Hour)
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)

	root := t.TempDir()
	lc, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	database := newTestDB(t)
	_ = os.MkdirAll(filepath.Join(root, "inbox", "mixed", "RAW-CLIP"), 0o755)
	_ = os.MkdirAll(filepath.Join(root, "library", "jav"), 0o755)
	_ = os.MkdirAll(filepath.Join(root, "library", "cn"), 0o755)
	vidPath := filepath.Join(root, "inbox", "mixed", "RAW-CLIP", "clip.mp4")
	vidData := bytes.Repeat([]byte("RAW"), 700000)
	if err := os.WriteFile(vidPath, vidData, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(vidPath, oldTime, oldTime)
	_ = os.Chtimes(filepath.Dir(vidPath), oldTime, oldTime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = root
	cfg.MixedInbox = "/inbox/mixed"
	cfg.JavLibrary = "/library/jav"
	cfg.CnLibrary = "/library/cn"
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Artwork.Enabled = false
	cfg.Artwork.GenerateNFO = false
	cfg.Engine.DryRun = false
	cfg.Engine.PreviewBeforeLive = true
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.SettleMinutes = 5
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// 1. ScanToWorkbench holds unclassified clip without an executable organize snapshot yet;
	// RescrapeReviewItem("ABP-123", "jav") creates a versioned snapshot with StorageInstanceID & FileHashes.
	_, pending, err := eng.ScanToWorkbench(ctx)
	if err != nil || len(pending) != 1 {
		t.Fatalf("ScanToWorkbench = (%d, %v)", len(pending), err)
	}
	if _, err := eng.ApproveReviewItem(ctx, pending[0].ID, false); !errors.Is(err, ErrNoValidSnapshot) {
		t.Fatalf("PreviewBeforeLive without planned snapshot must return ErrNoValidSnapshot, got %v", err)
	}

	rescraped, err := eng.RescrapeReviewItem(ctx, pending[0].ID, "ABP-123", "jav", "", "")
	if err != nil {
		t.Fatalf("RescrapeReviewItem(ABP-123): %v", err)
	}
	plans, err := database.ListOrganizePlans(ctx, 0, rescraped.SourceKey, 10)
	if err != nil || len(plans) != 2 || plans[0].Status != planStatusPlanned || plans[1].Status != planStatusSuperseded || plans[0].ID != rescraped.PlanID {
		t.Fatalf("expected 1 planned snapshot after rescrape, got %+v (%v)", plans, err)
	}
	var snap organizePlanSnapshot
	_ = json.Unmarshal([]byte(plans[0].PlanJSON), &snap)
	if snap.StorageInstanceID != lc.StorageInstanceID() || len(snap.FileHashes) != 1 {
		t.Fatalf("snapshot missing instance/hash: %+v", snap)
	}

	// Re-rescraping with SSIS-001 supersedes the ABP-123 snapshot.
	if _, err := eng.RescrapeReviewItem(ctx, pending[0].ID, "SSIS-001", "jav", "", ""); err != nil {
		t.Fatalf("RescrapeReviewItem(SSIS-001): %v", err)
	}
	plans2, _ := database.ListOrganizePlans(ctx, 0, rescraped.SourceKey, 10)
	if len(plans2) != 3 || plans2[0].Status != planStatusPlanned || plans2[1].Status != planStatusSuperseded || plans2[0].ID == rescraped.PlanID || plans2[1].PlanJSON != plans[0].PlanJSON {
		t.Fatalf("expected updated planned snapshot, got %+v", plans2)
	}
	if _, err := eng.ApproveOrganizePlan(ctx, rescraped.PlanID); !errors.Is(err, ErrPlanStale) {
		t.Fatalf("old plan approved after rescrape: %v", err)
	}
	if _, err := eng.ApproveReviewItemVersion(ctx, rescraped.ID, false, rescraped.PlanID); !errors.Is(err, ErrPlanStale) {
		t.Fatalf("stale workbench approval = %v", err)
	}
	if n, failed, _ := eng.ApproveReviewBatchVersions(ctx, []int64{rescraped.ID}, false, map[int64]int64{rescraped.ID: rescraped.PlanID}); n != 0 || failed != 1 {
		t.Fatalf("stale batch approval = %d approved, %d failed", n, failed)
	}
	target := InboxTargetItem{SourceID: rescraped.SourceID, SourceName: rescraped.SourceName, InboxRef: rescraped.SourceDir, RouteHint: rescraped.RouteHint, IsDir: true, PlanID: rescraped.PlanID}
	if result, err := eng.OrganizeInboxItems(ctx, []InboxTargetItem{target}, false, false); err != nil || result.Approved != 0 || result.Failed != 1 {
		t.Fatalf("stale selection = %+v, %v", result, err)
	}

	// Middle-byte 1-byte mutation with preserved mtime -> ApproveReviewItem rejects with ErrPlanStale.
	st, _ := os.Stat(vidPath)
	mut := append([]byte(nil), vidData...)
	mut[len(mut)/2] ^= 0x55
	if err := os.WriteFile(vidPath, mut, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(vidPath, st.ModTime(), st.ModTime())
	if _, err := eng.ApproveReviewItem(ctx, pending[0].ID, false); !errors.Is(err, ErrPlanStale) {
		t.Fatalf("middle-byte mutation must fail with ErrPlanStale, got %v", err)
	}

	// A metadata edit must not adopt a new source. Explicitly rescan before rescraping.
	if _, err := eng.RescrapeReviewItem(ctx, pending[0].ID, "SSIS-001", "jav", "", ""); !errors.Is(err, ErrPlanStale) {
		t.Fatalf("changed source accepted by rescrape: %v", err)
	}
	if _, _, err := eng.ScanToWorkbench(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.RescrapeReviewItem(ctx, pending[0].ID, "SSIS-001", "jav", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := eng.DismissReviewItem(ctx, pending[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ApproveReviewItem(ctx, pending[0].ID, false); !errors.Is(err, ErrReviewDismissed) {
		t.Fatalf("ApproveReviewItem on dismissed must return ErrReviewDismissed, got %v", err)
	}
	if _, err := eng.ApproveOrganizePlan(ctx, plans2[0].ID); !errors.Is(err, ErrReviewDismissed) {
		t.Fatalf("ApproveOrganizePlan on dismissed must return ErrReviewDismissed, got %v", err)
	}
}

func TestV202_MixedInboxUnclassifiedCopySafetyAcrossTwoScans(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1735000000, 0)
	oldTime := now.Add(-2 * time.Hour)

	root := t.TempDir()
	lc, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	database := newTestDB(t)

	packDir := filepath.Join(root, "dl", "random-site-pack")
	_ = os.MkdirAll(packDir, 0o755)
	_ = os.MkdirAll(filepath.Join(root, "media", "jav"), 0o755)
	_ = os.MkdirAll(filepath.Join(root, "media", "cn"), 0o755)
	pageHTML := filepath.Join(packDir, "page.html")
	tinyMP4 := filepath.Join(packDir, "tiny.mp4")
	_ = os.WriteFile(pageHTML, []byte("<html>info</html>"), 0o644)
	_ = os.WriteFile(tinyMP4, bytes.Repeat([]byte("T"), 512*1024), 0o644)
	_ = os.Chtimes(pageHTML, oldTime, oldTime)
	_ = os.Chtimes(tinyMP4, oldTime, oldTime)
	_ = os.Chtimes(packDir, oldTime, oldTime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = root
	cfg.MixedInbox = "/dl"
	cfg.JavLibrary = "/media/jav"
	cfg.CnLibrary = "/media/cn"
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.ProtectUnknownFiles = false
	cfg.Engine.SettleMinutes = 5
	for i := range cfg.Categories {
		cfg.Categories[i].OrganizeMode = config.OrganizeModeCopy
	}
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	for scan := 1; scan <= 2; scan++ {
		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil {
			t.Fatalf("scan %d RunOnce err = %v", scan, err)
		}
		if rec.DeletedCount != 0 || rec.SkippedCount != 1 {
			t.Fatalf("scan %d unexpected counts: %+v", scan, rec)
		}
		if _, err := os.Stat(pageHTML); err != nil {
			t.Fatalf("scan %d deleted page.html: %v", scan, err)
		}
		if _, err := os.Stat(tinyMP4); err != nil {
			t.Fatalf("scan %d deleted tiny.mp4: %v", scan, err)
		}
	}
}

func TestV202_TPDBConflictInplacePathsAndRescrapeLocalNFO(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1735000000, 0)
	oldTime := now.Add(-2 * time.Hour)

	// 1. TPDB conflict must hold entry in review instead of organizing blindly.
	t.Run("tpdb_conflict_holds_for_review", func(t *testing.T) {
		tpdbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"id": "s1", "title": "Completely Unrelated Alpha", "date": "2024-01-01", "site": map[string]any{"id": 1, "name": "Brazzers"}},
					{"id": "s2", "title": "Completely Unrelated Beta", "date": "2024-02-02", "site": map[string]any{"id": 1, "name": "Brazzers"}},
				},
			})
		}))
		defer tpdbSrv.Close()

		database := newTestDB(t)
		ms := newMockStorage(config.BackendCD2)
		ms.strictMissingDirs = true
		dl := ms.ensurePath("/dl")
		ms.ensurePath("/media/western")
		ms.addFile(dl, "Brazzers - Unmatched Title.mp4", 200<<20, oldTime.Unix())

		wCat := presetByID(t, "western")
		wCat.LibraryDir = "/media/western"
		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.MixedInbox = "/dl"
		cfg.Categories = append(config.DefaultCategories(), wCat)
		cfg.Scraper.Enabled = false
		cfg.TPDB = config.TPDBConfig{Enabled: true, BaseURL: tpdbSrv.URL, APIKey: "k", TimeoutSec: 5}
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 1
		cfg.Engine.SettleMinutes = 5
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil || rec.ReviewCount != 1 || rec.IngestedCount != 0 {
			t.Fatalf("TPDB conflict must hold for review, got (%+v, %v)", rec, err)
		}
	})

	// 2. OrganizeModeInplace stores real source dir and paths in media_items/media_files.
	t.Run("inplace_stores_actual_source_paths", func(t *testing.T) {
		root := t.TempDir()
		lc, err := storage.NewLocalClient(root)
		if err != nil {
			t.Fatal(err)
		}
		database := newTestDB(t)
		srcDir := filepath.Join(root, "inbox", "cn", "ClipPack")
		_ = os.MkdirAll(srcDir, 0o755)
		_ = os.MkdirAll(filepath.Join(root, "unused_library", "cn"), 0o755)
		vid := filepath.Join(srcDir, "raw_1080p.mp4")
		_ = os.WriteFile(vid, bytes.Repeat([]byte("CN"), 700000), 0o644)
		_ = os.Chtimes(vid, oldTime, oldTime)
		_ = os.Chtimes(srcDir, oldTime, oldTime)

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendLocal
		cfg.LocalRoot = root
		cfg.CnInbox = "/inbox/cn"
		cfg.CnLibrary = "/unused_library/cn"
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = false
		cfg.Cover.Enabled = false
		cfg.Cover.GenerateNfo = false
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 1
		cfg.Engine.SettleMinutes = 5
		for i := range cfg.Categories {
			if cfg.Categories[i].ID == "cn" {
				cfg.Categories[i].OrganizeMode = config.OrganizeModeInplace
			}
		}
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil || rec.CnCount != 1 {
			t.Fatalf("RunOnce(inplace) = (%+v, %v)", rec, err)
		}
		items, _, _ := database.QueryMediaItems(ctx, db.MediaFilter{CategoryID: "cn", PageSize: 10})
		if len(items) != 1 || items[0].TargetDir != "/inbox/cn/ClipPack" || items[0].TargetDirID != "/inbox/cn/ClipPack" {
			t.Fatalf("inplace media_items must point to source dir, got %+v", items)
		}
		mfs, _ := database.ListMediaFiles(ctx, items[0].ID)
		if len(mfs) != 1 || !strings.HasPrefix(mfs[0].FilePath, "/inbox/cn/ClipPack/") || strings.Contains(mfs[0].FilePath, "unused_library") {
			t.Fatalf("inplace media_files must point to source file, got %+v", mfs)
		}
	})

	// 3. RescrapeReviewItem passes resolved Dir so LOCAL_NFO works on manual rescrape.
	t.Run("rescrape_passes_dir_for_local_nfo", func(t *testing.T) {
		root := t.TempDir()
		lc, err := storage.NewLocalClient(root)
		if err != nil {
			t.Fatal(err)
		}
		database := newTestDB(t)
		dir := filepath.Join(root, "inbox", "mixed", "MysteryFolder")
		_ = os.MkdirAll(dir, 0o755)
		_ = os.MkdirAll(filepath.Join(root, "library", "jav"), 0o755)
		vid := filepath.Join(dir, "video.mp4")
		nfoPath := filepath.Join(dir, "movie.nfo")
		_ = os.WriteFile(vid, bytes.Repeat([]byte("V"), 2<<20), 0o644)
		_ = os.WriteFile(nfoPath, []byte(`<?xml version="1.0" encoding="utf-8"?><movie><num>ABP-123</num><title>Local NFO Rescrape Title</title><actor><name>Aoi</name></actor></movie>`), 0o644)
		_ = os.Chtimes(vid, oldTime, oldTime)
		_ = os.Chtimes(nfoPath, oldTime, oldTime)
		_ = os.Chtimes(dir, oldTime, oldTime)

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendLocal
		cfg.LocalRoot = root
		cfg.MixedInbox = "/inbox/mixed"
		cfg.JavLibrary = "/library/jav"
		cfg.Scraper.Enabled = true
		cfg.Scraper.ProviderPriority = []string{"LOCAL_NFO"}
		cfg.Translator.Enabled = false
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = false
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 1
		cfg.Engine.SettleMinutes = 5
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
			WithScraperFactory(func(cfg config.AppConfig) (*scraper.Engine, error) {
				return scraper.New(scraper.Config{ProviderPriority: []string{"LOCAL_NFO"}})
			}),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		_, pending, err := eng.ScanToWorkbench(ctx)
		if err != nil || len(pending) != 1 {
			t.Fatalf("ScanToWorkbench = (%d, %v)", len(pending), err)
		}
		updated, err := eng.RescrapeReviewItemDetailed(ctx, pending[0].ID, ReviewRescrapeOptions{
			Number:    "ABP-123",
			MediaType: "jav",
			Providers: []string{"LOCAL_NFO"},
		})
		if err != nil {
			t.Fatalf("RescrapeReviewItemDetailed(LOCAL_NFO): %v", err)
		}
		if !strings.Contains(updated.ScrapedJSON, "Local NFO Rescrape Title") || !strings.Contains(updated.PreviewTargetDir, "Local NFO Rescrape Title") {
			t.Fatalf("LOCAL_NFO did not load movie.nfo on rescrape: scraped=%s preview=%q", updated.ScrapedJSON, updated.PreviewTargetDir)
		}
		if !slices.Contains([]string{updated.ManualType, updated.DetectedType}, "jav") {
			t.Fatalf("unexpected media types: %+v", updated)
		}
	})
}

func TestV202_AmbiguousMultiHitAndDedupKeyNonInterference(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1735000000, 0)
	oldTime := now.Add(-2 * time.Hour)
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)

	root := t.TempDir()
	lc, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	database := newTestDB(t)

	// Two matching SSIS-001 media items inside /library/jav -> ambiguous review!
	mi1, _ := seedLocalLibraryMovie(
		t, database, root, lc,
		"/library/jav/A1/SSIS-001",
		[]string{"SSIS-001-720p.mp4"},
		"SSIS-001", "720P",
		[][]byte{bytes.Repeat([]byte("A"), 400000)},
		oldTime, nil,
	)
	_, _ = seedLocalLibraryMovie(
		t, database, root, lc,
		"/library/jav/A2/SSIS-001",
		[]string{"SSIS-001-720p.mp4"},
		"SSIS-001", "720P",
		[][]byte{bytes.Repeat([]byte("B"), 400000)},
		oldTime, nil,
	)

	// Incoming 4K.
	inDir := filepath.Join(root, "inbox", "jav", "SSIS-001-4K")
	_ = os.MkdirAll(inDir, 0o755)
	inFile := filepath.Join(inDir, "SSIS-001.4k.mp4")
	_ = os.WriteFile(inFile, bytes.Repeat([]byte("4K"), 1<<20), 0o644)
	_ = os.Chtimes(inFile, oldTime, oldTime)
	_ = os.Chtimes(inDir, oldTime, oldTime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = root
	cfg.JavInbox = "/inbox/jav"
	cfg.JavLibrary = "/library/jav"
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Artwork.Enabled = false
	cfg.Artwork.GenerateNFO = false
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.SettleMinutes = 5
	cfg.Replacement.Enabled = true
	cfg.Replacement.AutoReplace = true
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	rec, err := eng.RunOnce(ctx, nil, "manual")
	if err != nil || rec.ReviewCount != 1 || rec.IngestedCount != 0 {
		t.Fatalf("ambiguous multi-hit replacement must hold for review, got (%+v, %v)", rec, err)
	}

	// Remove second item & store a non-content dedup key ("jav:ssis-001") in mi1's media_files.fingerprint:
	// per Issue 11, auto-replace must hold weak legacy dedup-key records for manual review without replacing,
	// while a real SHA-256 content identity executes auto-replace cleanly.
	if err := database.DeleteMediaItem(ctx, mi1.ID+1); err != nil {
		t.Fatal(err)
	}
	mfs, _ := database.ListMediaFiles(ctx, mi1.ID)
	origFP := mfs[0].Fingerprint
	mfs[0].Fingerprint = "jav:ssis-001"
	if err := database.ReplaceMediaFilesForItem(ctx, mi1.ID, mfs); err != nil {
		t.Fatal(err)
	}
	rec2, err := eng.RunOnce(ctx, nil, "manual")
	if err != nil || rec2.ReviewCount != 1 || rec2.IngestedCount != 0 {
		t.Fatalf("weak dedup key must hold for manual review instead of auto-replacing: (%+v, %v)", rec2, err)
	}
	mfs[0].Fingerprint = origFP
	if err := database.ReplaceMediaFilesForItem(ctx, mi1.ID, mfs); err != nil {
		t.Fatal(err)
	}
	revs, _ := database.ListReviewItems(ctx, "pending")
	if len(revs) == 1 {
		_ = database.UpdateReviewItemStatus(ctx, revs[0].ID, "dismissed")
	}
	rec3, err := eng.RunOnce(ctx, nil, "manual")
	if err != nil || rec3.IngestedCount != 1 {
		t.Fatalf("real SHA-256 identity must execute auto-replace: (%+v, %v)", rec3, err)
	}
}
