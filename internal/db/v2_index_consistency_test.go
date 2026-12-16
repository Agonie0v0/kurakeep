package db

import (
	"context"
	"path/filepath"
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
