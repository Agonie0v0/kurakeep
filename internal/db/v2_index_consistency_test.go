package db

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

func TestCanonicalMediaItemKeyAndInsertHistorySync(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	root := &LibraryRoot{
		Name:       "JAV Lib",
		CategoryID: "jav",
		Backend:    config.BackendLocal,
		RootKind:   "library",
		RootPath:   "/lib/jav",
	}
	if err := database.UpsertLibraryRoot(ctx, root); err != nil {
		t.Fatalf("UpsertLibraryRoot: %v", err)
	}

	// 1. Dry-run history must NOT create media_items.
	dryHist := &HistoryItem{
		RunID:        1,
		Ts:           1700000001,
		DryRun:       true,
		MediaType:    "jav",
		Action:       "ingested",
		OriginalName: "DRY-001.mp4",
		JavNumber:    "DRY-001",
		TargetDir:    "/lib/jav/DRY-001",
		KeptFiles:    []string{"DRY-001.mp4"},
	}
	if err := database.InsertHistory(ctx, dryHist); err != nil {
		t.Fatalf("InsertHistory(dryRun): %v", err)
	}
	if items, total, err := database.QueryMediaItems(ctx, MediaFilter{}); err != nil || total != 0 || len(items) != 0 {
		t.Fatalf("dry-run InsertHistory mutated media_items: total=%d err=%v", total, err)
	}

	// 2. Live ingested history immediately syncs media_items + media_files and matches owning root_id.
	h1 := &HistoryItem{
		RunID:         1,
		Ts:            1700000100,
		DryRun:        false,
		MediaType:     "jav",
		Action:        "ingested",
		OriginalName:  "SSIS-001.mp4",
		JavNumber:     "SSIS-001",
		JavProvider:   "FANZA",
		JavTitle:      "Title 1",
		JavActors:     []string{"三上悠亚"},
		TargetDir:     "/lib/jav/ActorA",
		TargetDirID:   "/lib/jav/ActorA",
		PrimaryFileID: "/lib/jav/ActorA/SSIS-001.mp4",
		KeptFiles:     []string{"SSIS-001.mp4", "SSIS-001.zh.srt"},
		FileSize:      1024,
		QualityTier:   "1080p",
	}
	if err := database.InsertHistory(ctx, h1); err != nil {
		t.Fatalf("InsertHistory(ingested 1): %v", err)
	}

	wantKey1 := CanonicalMediaItemKey("/lib/jav/ActorA", "jav:SSIS-001")
	got1, err := database.GetMediaItemByKey(ctx, wantKey1)
	if err != nil {
		t.Fatalf("GetMediaItemByKey(%q): %v", wantKey1, err)
	}
	if got1.HistoryID != h1.ID || got1.RootID != root.ID || got1.FileSize != 1024 {
		t.Fatalf("unexpected synced media_item: %+v (want history_id=%d root_id=%d)", got1, h1.ID, root.ID)
	}
	files1, err := database.ListMediaFiles(ctx, got1.ID)
	if err != nil || len(files1) != 2 {
		t.Fatalf("expected 2 media_files, got %+v err=%v", files1, err)
	}

	// 3. Action="replaced" for the same work & dir updates in-place with zero duplicates.
	hRep := &HistoryItem{
		RunID:         2,
		Ts:            1700000200,
		DryRun:        false,
		MediaType:     "jav",
		Action:        "replaced",
		OriginalName:  "SSIS-001-4K.mp4",
		JavNumber:     "SSIS-001",
		JavTitle:      "Title 1",
		TargetDir:     "/lib/jav/ActorA",
		TargetDirID:   "/lib/jav/ActorA",
		PrimaryFileID: "/lib/jav/ActorA/SSIS-001-4K.mp4",
		KeptFiles:     []string{"SSIS-001-4K.mp4", "SSIS-001.zh.srt"},
		FileSize:      4096,
		QualityTier:   "4K",
	}
	if err := database.InsertHistory(ctx, hRep); err != nil {
		t.Fatalf("InsertHistory(replaced): %v", err)
	}
	_, totalAfterReplace, err := database.QueryMediaItems(ctx, MediaFilter{})
	if err != nil || totalAfterReplace != 1 {
		t.Fatalf("expected 1 media_item after replace, got %d err=%v", totalAfterReplace, err)
	}
	got1After, _ := database.GetMediaItemByKey(ctx, wantKey1)
	if got1After.ID != got1.ID || got1After.FileSize != 4096 || got1After.QualityTier != "4K" {
		t.Fatalf("replaced item not updated in-place: %+v", got1After)
	}
	filesRep, _ := database.ListMediaFiles(ctx, got1.ID)
	if len(filesRep) != 2 {
		t.Fatalf("expected 2 media_files after replace (stale old video cleaned), got %+v", filesRep)
	}

	// 4. Adding a 2nd work into the SAME TargetDir results in exact count = 2.
	h2 := &HistoryItem{
		RunID:         3,
		Ts:            1700000300,
		DryRun:        false,
		MediaType:     "jav",
		Action:        "ingested",
		OriginalName:  "ABP-200.mp4",
		JavNumber:     "ABP-200",
		JavTitle:      "Title 2",
		TargetDir:     "/lib/jav/ActorA",
		TargetDirID:   "/lib/jav/ActorA",
		PrimaryFileID: "/lib/jav/ActorA/ABP-200.mp4",
		KeptFiles:     []string{"ABP-200.mp4"},
		FileSize:      2048,
	}
	if err := database.InsertHistory(ctx, h2); err != nil {
		t.Fatalf("InsertHistory(ingested 2): %v", err)
	}
	_, totalTwo, err := database.QueryMediaItems(ctx, MediaFilter{})
	if err != nil || totalTwo != 2 {
		t.Fatalf("expected 2 distinct works in same dir, got %d err=%v", totalTwo, err)
	}
}

func TestMigrateV1ToV2DeduplicatesNormalizedDirAndAdoptsLegacyKeys(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	database, err := Open(dataDir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ctx := context.Background()

	// Seed a legacy media_item using old "dir:jav:..." and legacy "item:<id>:file:..." file_key,
	// plus two history rows pointing to the same work with different path separators/trailing slashes.
	legacy := &MediaItem{
		ItemKey:     "dir:jav:/lib/jav/actor/ssis-101",
		CategoryID:  "jav",
		Number:      "SSIS-101",
		Title:       "Legacy Title",
		TargetDir:   "/lib/jav/Actor/SSIS-101",
		TargetDirID: "/lib/jav/Actor/SSIS-101",
		FileSize:    500,
	}
	if err := database.UpsertMediaItem(ctx, legacy); err != nil {
		t.Fatalf("UpsertMediaItem legacy: %v", err)
	}
	if _, err := database.sqlDB.ExecContext(ctx, `
		INSERT INTO media_files (media_item_id, version_id, file_key, kind, file_name, file_path, size, part, quality_json, created_at, updated_at)
		VALUES (?, 0, 'item:1:file:ssis-101.mp4', 'video', 'SSIS-101.mp4', '/lib/jav/Actor/SSIS-101/SSIS-101.mp4', 500, 1, '{}', 100, 100)
	`, legacy.ID); err != nil {
		t.Fatalf("insert legacy media_file: %v", err)
	}
	if _, err := database.sqlDB.ExecContext(ctx, `
		INSERT INTO history (run_id, ts, dry_run, media_type, action, original_name, jav_number, jav_title, target_dir, kept_files, file_size)
		VALUES
		(1, 1700000100, 0, 'jav', 'ingested', 'SSIS-101.mp4', 'SSIS-101', 'Legacy Title', '\lib\jav\Actor\SSIS-101\', '["SSIS-101.mp4"]', 500),
		(2, 1700000200, 0, 'jav', 'ingested', 'SSIS-101.mp4', 'SSIS-101', 'Legacy Title', '/lib/jav/Actor/SSIS-101/', '["SSIS-101.mp4"]', 500)
	`); err != nil {
		t.Fatalf("insert raw history rows: %v", err)
	}
	if err := database.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopen twice: migrateV1ToV2 must adopt canonical key and create ZERO duplicates!
	for i := 0; i < 2; i++ {
		database, err = Open(dataDir)
		if err != nil {
			t.Fatalf("Reopen #%d: %v", i+1, err)
		}
		items, total, qerr := database.QueryMediaItems(ctx, MediaFilter{})
		if qerr != nil || total != 1 || len(items) != 1 {
			t.Fatalf("reopen #%d: expected exactly 1 deduplicated item, got total=%d items=%+v err=%v", i+1, total, items, qerr)
		}
		wantKey := CanonicalMediaItemKey("/lib/jav/Actor/SSIS-101", "jav:SSIS-101")
		if items[0].ItemKey != wantKey {
			t.Fatalf("reopen #%d: expected adopted canonical key %q, got %q", i+1, wantKey, items[0].ItemKey)
		}
		files, _ := database.ListMediaFiles(ctx, items[0].ID)
		if len(files) != 1 {
			t.Fatalf("reopen #%d: expected 1 deduplicated media_file, got %+v", i+1, files)
		}
		_ = database.Close()
	}
}

func TestV202ContractsNoResurrectionScopeFingerprintAndRootEdit(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	database, err := Open(dataDir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ctx := context.Background()

	// 1. RunAction.MetaJSON round-trip
	act := &RunAction{
		RunID:      99,
		HistoryID:  1,
		Seq:        1,
		ActionType: "copy",
		Backend:    config.BackendLocal,
		SrcID:      "/in/a.mp4",
		DstID:      "/out/a.mp4",
		MetaJSON:   `{"storage_instance_id":"local:/out","size":123,"fingerprint":"sha256:abc"}`,
	}
	if err := database.InsertRunAction(ctx, act); err != nil {
		t.Fatalf("InsertRunAction: %v", err)
	}
	acts, err := database.ListRunActions(ctx, 99)
	if err != nil || len(acts) != 1 || acts[0].MetaJSON != act.MetaJSON {
		t.Fatalf("ListRunActions MetaJSON mismatch: %+v err=%v", acts, err)
	}

	// 2. Section 7: NEVER write work dedup keys like "jav:SSIS-001" into media_files.fingerprint,
	// while valid full sha256 content hashes ARE preserved.
	hWorkFP := &HistoryItem{
		RunID:        1,
		DryRun:       false,
		MediaType:    "jav",
		Action:       "ingested",
		OriginalName: "SSIS-001.mp4",
		JavNumber:    "SSIS-001",
		JavTitle:     "Movie 1",
		TargetDir:    "/Movies/SSIS-001",
		KeptFiles:    []string{"SSIS-001.mp4"},
		FileSize:     100,
		Fingerprint:  "jav:SSIS-001",
	}
	if err := database.InsertHistory(ctx, hWorkFP); err != nil {
		t.Fatalf("InsertHistory(work fp): %v", err)
	}
	item1, err := database.GetMediaItemByKey(ctx, CanonicalMediaItemKey("/Movies/SSIS-001", "jav:SSIS-001"))
	if err != nil {
		t.Fatalf("GetMediaItemByKey: %v", err)
	}
	files1, _ := database.ListMediaFiles(ctx, item1.ID)
	if len(files1) != 1 || files1[0].Fingerprint != "" {
		t.Fatalf("expected empty media_files.fingerprint for work dedup key, got %+v", files1)
	}

	validSHA := "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	hShaFP := &HistoryItem{
		RunID:        2,
		DryRun:       false,
		MediaType:    "jav",
		Action:       "ingested",
		OriginalName: "ABP-200.mp4",
		JavNumber:    "ABP-200",
		JavTitle:     "Movie 2",
		TargetDir:    "/Movies/ABP-200",
		KeptFiles:    []string{"ABP-200.mp4"},
		FileSize:     200,
		Fingerprint:  validSHA,
	}
	if err := database.InsertHistory(ctx, hShaFP); err != nil {
		t.Fatalf("InsertHistory(sha fp): %v", err)
	}
	item2, _ := database.GetMediaItemByKey(ctx, CanonicalMediaItemKey("/Movies/ABP-200", "jav:ABP-200"))
	files2, _ := database.ListMediaFiles(ctx, item2.ID)
	if len(files2) != 1 || files2[0].Fingerprint != validSHA {
		t.Fatalf("expected valid sha256 preserved, got %+v", files2)
	}

	// 3. DeleteMediaItem & DeleteMediaItemsByHistoryID prevent DB reopen resurrection.
	if err := database.DeleteMediaItem(ctx, item1.ID); err != nil {
		t.Fatalf("DeleteMediaItem: %v", err)
	}
	if err := database.DeleteMediaItemsByHistoryID(ctx, hShaFP.ID); err != nil {
		t.Fatalf("DeleteMediaItemsByHistoryID: %v", err)
	}
	_ = database.Close()

	database, err = Open(dataDir)
	if err != nil {
		t.Fatalf("Reopen after deletes: %v", err)
	}
	defer database.Close()
	if items, total, qerr := database.QueryMediaItems(ctx, MediaFilter{}); qerr != nil || total != 0 || len(items) != 0 {
		t.Fatalf("deleted items resurrected on DB reopen: total=%d items=%+v err=%v", total, items, qerr)
	}

	// 4. UpsertLibraryRoot updates WHERE id = ? when ID > 0 instead of creating a second row.
	r := &LibraryRoot{
		Name:         "Root A",
		CategoryID:   "jav",
		Backend:      config.BackendLocal,
		RootKind:     "library",
		RootPath:     "/Movies",
		WatchEnabled: true,
	}
	if err := database.UpsertLibraryRoot(ctx, r); err != nil {
		t.Fatalf("UpsertLibraryRoot create: %v", err)
	}
	origID := r.ID
	r.RootPath = "/Second"
	r.Name = "Root B"
	if err := database.UpsertLibraryRoot(ctx, r); err != nil {
		t.Fatalf("UpsertLibraryRoot update path: %v", err)
	}
	if r.ID != origID {
		t.Fatalf("expected same root ID %d after path change, got %d", origID, r.ID)
	}
	roots, err := database.ListLibraryRoots(ctx, "", "")
	if err != nil || len(roots) != 1 || roots[0].RootPath != "/Second" {
		t.Fatalf("expected single updated root at /Second, got %+v err=%v", roots, err)
	}

	// 5. StorageScope isolation, MediaFile.Mtime, MediaAsset.{Mtime,Fingerprint},
	//    ReplaceMediaFilesForItem, PruneStaleMediaFiles, CountMediaAssetReferences, ListActiveRecyclePaths.
	miA := &MediaItem{RootID: r.ID, CategoryID: "jav", Number: "SSIS-555", Title: "Local", TargetDir: "/Movies/SSIS-555", StorageScope: "local:/roota"}
	miB := &MediaItem{RootID: r.ID, CategoryID: "jav", Number: "SSIS-555", Title: "CD2", TargetDir: "/Movies/SSIS-555", StorageScope: "cd2:default"}
	if err := database.UpsertMediaItem(ctx, miA); err != nil || database.UpsertMediaItem(ctx, miB) != nil {
		t.Fatalf("dual storage UpsertMediaItem failed: errA=%v", err)
	}
	if miA.ID == miB.ID || miA.ItemKey == miB.ItemKey {
		t.Fatalf("expected distinct scoped items, got A=%+v B=%+v", miA, miB)
	}
	if err := database.ReplaceMediaFilesForItem(ctx, miA.ID, []MediaFile{
		{Kind: "video", FileName: "SSIS-555.mp4", FilePath: "/Movies/SSIS-555/SSIS-555.mp4", Size: 6, Mtime: 12345, Fingerprint: validSHA},
		{Kind: "subtitle", FileName: "stale.srt", FilePath: "/Movies/SSIS-555/stale.srt", Size: 10, Mtime: 12345},
	}); err != nil {
		t.Fatalf("ReplaceMediaFilesForItem: %v", err)
	}
	if err := database.PruneStaleMediaFiles(ctx, miA.ID, map[string]struct{}{
		"item:" + itoaInt64(miA.ID) + ":video:ssis-555.mp4": {},
	}); err != nil {
		t.Fatalf("PruneStaleMediaFiles: %v", err)
	}
	remFiles, _ := database.ListMediaFiles(ctx, miA.ID)
	if len(remFiles) != 1 || remFiles[0].Mtime != 12345 || remFiles[0].Fingerprint != validSHA {
		t.Fatalf("unexpected remaining files after prune: %+v", remFiles)
	}

	_ = database.UpsertMediaAsset(ctx, &MediaAsset{
		MediaItemID: miA.ID, Kind: "poster", AssetKey: "poster",
		LocalPath: "/Movies/SSIS-555/poster.jpg", Size: 99, Mtime: 555, Fingerprint: validSHA, Status: "present",
	})
	_ = database.UpsertMediaAsset(ctx, &MediaAsset{
		MediaItemID: miB.ID, Kind: "poster", AssetKey: "poster",
		LocalPath: "/Movies/SSIS-555/poster.jpg", Size: 99, Mtime: 555, Fingerprint: validSHA, Status: "present",
	})
	if assetsA, _ := database.ListMediaAssets(ctx, miA.ID); len(assetsA) != 1 || assetsA[0].Mtime != 555 || assetsA[0].Fingerprint != validSHA {
		t.Fatalf("unexpected MediaAsset metadata: %+v", assetsA)
	}
	// miA (local:/roota) and miB (cd2:default) are in different storage scopes, so ref count excluding miA must be 0!
	if refs, rerr := database.CountMediaAssetReferences(ctx, "/Movies/SSIS-555/poster.jpg", miA.ID); rerr != nil || refs != 0 {
		t.Fatalf("expected 0 cross-scope refs, got %d err=%v", refs, rerr)
	}
	// Same scope item sharing the asset counts as 1!
	miA2 := &MediaItem{RootID: r.ID, CategoryID: "jav", Number: "SSIS-556", Title: "Local2", TargetDir: "/Movies/SSIS-555", StorageScope: "local:/roota"}
	_ = database.UpsertMediaItem(ctx, miA2)
	_ = database.UpsertMediaAsset(ctx, &MediaAsset{
		MediaItemID: miA2.ID, Kind: "poster", AssetKey: "poster",
		LocalPath: "/Movies/SSIS-555/poster.jpg", Status: "present",
	})
	if refs, rerr := database.CountMediaAssetReferences(ctx, "/Movies/SSIS-555/poster.jpg", miA.ID); rerr != nil || refs != 1 {
		t.Fatalf("expected 1 same-scope ref, got %d err=%v", refs, rerr)
	}

	_ = database.InsertReplacementRecord(ctx, &ReplacementRecord{MediaItemID: miA.ID, RecyclePath: "/OldVersions/a.mp4", Status: "replaced"})
	_ = database.InsertReplacementRecord(ctx, &ReplacementRecord{MediaItemID: miA.ID, RecyclePath: "/OldVersions/purged.mp4", Status: "purged"})
	recPaths, err := database.ListActiveRecyclePaths(ctx)
	if err != nil || !slices.Equal(recPaths, []string{"/OldVersions/a.mp4"}) {
		t.Fatalf("ListActiveRecyclePaths = %v err=%v", recPaths, err)
	}

	pruned, err := database.PruneMissingRootItems(ctx, r.ID, map[string]struct{}{miA.ItemKey: {}})
	if err != nil || pruned != 2 {
		t.Fatalf("PruneMissingRootItems = (%d, %v), want 2", pruned, err)
	}
}

func itoaInt64(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [24]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
