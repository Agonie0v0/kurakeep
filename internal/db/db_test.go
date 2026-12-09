package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

func openTestDB(t *testing.T) *DB {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "nested", "data")
	database, err := Open(dir)
	if err != nil {
		t.Fatalf("Open(%q) error = %v", dir, err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	return database
}

func TestOpenSchemaAndPragmas(t *testing.T) {
	database := openTestDB(t)
	if _, err := os.Stat(database.Path()); err != nil {
		t.Fatalf("db file %q missing: %v", database.Path(), err)
	}

	ctx := context.Background()
	tables := []string{"kv", "runs", "history", "review_queue", "logs"}
	for _, tbl := range tables {
		var name string
		err := database.sqlDB.QueryRowContext(
			ctx,
			`SELECT name FROM sqlite_master WHERE type='table' AND name = ?`,
			tbl,
		).Scan(&name)
		if err != nil || name != tbl {
			t.Fatalf("table %q not created (name=%q, err=%v)", tbl, name, err)
		}
	}

	var journalMode string
	if err := database.sqlDB.QueryRowContext(ctx, `PRAGMA journal_mode;`).Scan(&journalMode); err != nil {
		t.Fatalf("PRAGMA journal_mode err = %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}

	var foreignKeys int
	if err := database.sqlDB.QueryRowContext(ctx, `PRAGMA foreign_keys;`).Scan(&foreignKeys); err != nil {
		t.Fatalf("PRAGMA foreign_keys err = %v", err)
	}
	if foreignKeys != 1 {
		t.Fatalf("foreign_keys = %d, want 1", foreignKeys)
	}
}

func TestKVAndConfigPersistence(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	if val, ok, err := database.GetKV(ctx, "missing"); err != nil || ok || val != "" {
		t.Fatalf("GetKV(missing) = (%q, %v, %v), want (\"\", false, nil)", val, ok, err)
	}

	if err := database.SetKV(ctx, "password_hash", "hash-v1"); err != nil {
		t.Fatalf("SetKV error = %v", err)
	}
	if err := database.SetKV(ctx, "password_hash", "hash-v2"); err != nil {
		t.Fatalf("SetKV overwrite error = %v", err)
	}
	val, ok, err := database.GetKV(ctx, "password_hash")
	if err != nil || !ok || val != "hash-v2" {
		t.Fatalf("GetKV(password_hash) = (%q, %v, %v), want (hash-v2, true, nil)", val, ok, err)
	}

	// Default config returned before saving.
	defCfg, err := database.LoadConfig(ctx)
	if err != nil {
		t.Fatalf("LoadConfig(default) error = %v", err)
	}
	if defCfg.Backend != config.BackendCD2 || defCfg.Engine.MaxOpsPerRun != 60 {
		t.Fatalf("unexpected default config: %+v", defCfg)
	}

	cfg := config.DefaultConfig()
	cfg.Backend = " 115 "
	cfg.Cookies115 = " UID=u1; CID=c1; SEID=s1 "
	cfg.MixedInbox = "/inbox"
	cfg.JavLibrary = "/jav"
	cfg.Engine.DryRun = false
	cfg.Engine.OpDelayMinSec = 5
	cfg.Engine.OpDelayMaxSec = 2 // Normalize should clamp max >= min
	cfg.Words.AdWords = []string{"custom-ad", "  "}

	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	loaded, err := database.LoadConfig(ctx)
	if err != nil {
		t.Fatalf("LoadConfig error = %v", err)
	}
	if loaded.Backend != config.Backend115 {
		t.Fatalf("loaded.Backend = %q, want 115", loaded.Backend)
	}
	if loaded.Cookies115 != "UID=u1; CID=c1; SEID=s1" {
		t.Fatalf("loaded.Cookies115 = %q", loaded.Cookies115)
	}
	if loaded.Engine.DryRun {
		t.Fatalf("loaded.Engine.DryRun = true, want false")
	}
	if loaded.Engine.OpDelayMaxSec != 5 {
		t.Fatalf("loaded.Engine.OpDelayMaxSec = %d, want 5", loaded.Engine.OpDelayMaxSec)
	}
	if len(loaded.Words.AdWords) != 1 || loaded.Words.AdWords[0] != "custom-ad" {
		t.Fatalf("loaded.Words.AdWords = %v, want [custom-ad]", loaded.Words.AdWords)
	}
}

func TestRunsCRUD(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	run1 := &RunRecord{
		Mode:         "dry_run",
		Trigger:      "manual",
		Status:       "running",
		EntriesTotal: 10,
	}
	if err := database.CreateRun(ctx, run1); err != nil {
		t.Fatalf("CreateRun error = %v", err)
	}
	if run1.ID == 0 || run1.StartedAt == 0 {
		t.Fatalf("expected non-zero ID and StartedAt, got %+v", run1)
	}

	run1.Status = "completed"
	run1.FinishedAt = run1.StartedAt + 12
	run1.JavCount = 6
	run1.CnCount = 3
	run1.ReviewCount = 1
	run1.OpsUsed = 18
	if err := database.UpdateRun(ctx, run1); err != nil {
		t.Fatalf("UpdateRun error = %v", err)
	}

	got, err := database.GetRun(ctx, run1.ID)
	if err != nil {
		t.Fatalf("GetRun error = %v", err)
	}
	if got.Status != "completed" || got.JavCount != 6 || got.OpsUsed != 18 {
		t.Fatalf("GetRun mismatch: %+v", got)
	}

	run2 := &RunRecord{Mode: "live", Trigger: "scheduler", Status: "failed", ErrorMsg: "stop run"}
	if err := database.CreateRun(ctx, run2); err != nil {
		t.Fatalf("CreateRun(2) error = %v", err)
	}

	list, err := database.ListRuns(ctx, 10)
	if err != nil {
		t.Fatalf("ListRuns error = %v", err)
	}
	if len(list) != 2 || list[0].ID != run2.ID || list[1].ID != run1.ID {
		t.Fatalf("ListRuns order/len mismatch: %+v", list)
	}

	if err := database.UpdateRun(ctx, &RunRecord{ID: 99999}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("UpdateRun(missing) error = %v, want sql.ErrNoRows", err)
	}
}

func TestHistoryQueryExportAndDashboardStats(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	now := time.Now().In(time.Local)
	todayNoon := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, time.Local)
	twoDaysAgo := todayNoon.AddDate(0, 0, -2).Unix()
	twentyDaysAgo := todayNoon.AddDate(0, 0, -20).Unix()

	items := []*HistoryItem{
		{
			RunID:        1,
			Ts:           todayNoon.Unix(),
			DryRun:       false,
			MediaType:    "jav",
			Action:       "ingested",
			OriginalName: "hhd800.com@SSIS-001.mp4",
			SourcePath:   "/inbox/SSIS-001.mp4",
			JavNumber:    "SSIS-001",
			JavProvider:  "FANZA",
			JavID:        "ssis00001",
			JavTitle:     "Example Title",
			JavActors:    []string{"Actor A", "Actor B"},
			JavCoverURL:  "https://img.example/1.jpg",
			JavSuffix:    "-C",
			TargetDir:    "/jav/Actor A/SSIS-001 Example Title",
			KeptFiles:    []string{"SSIS-001-C.mp4"},
			DeletedFiles: []string{"ad.txt", "promo.url"},
			AiUsed:       false,
			Message:      "ok",
		},
		{
			RunID:        1,
			Ts:           todayNoon.Unix() + 10,
			DryRun:       false,
			MediaType:    "cn",
			Action:       "ingested",
			OriginalName: "2025-01-02 国产测试 [1080p].mp4",
			TargetDir:    "/cn/2025-01-02 国产测试",
			KeptFiles:    []string{"2025-01-02 国产测试.mp4"},
			DeletedFiles: []string{"spam.jpg"},
			AiUsed:       true,
		},
		{
			RunID:        1,
			Ts:           twoDaysAgo,
			DryRun:       false,
			MediaType:    "jav",
			Action:       "review",
			OriginalName: "unknown-item.mp4",
		},
		{
			RunID:        2,
			Ts:           todayNoon.Unix() + 20,
			DryRun:       true,
			MediaType:    "jav",
			Action:       "ingested",
			OriginalName: "SSIS-999-dry.mp4",
			JavNumber:    "SSIS-999",
			DeletedFiles: []string{"should_not_count.txt"},
		},
		{
			RunID:        3,
			Ts:           twentyDaysAgo,
			DryRun:       false,
			MediaType:    "cn",
			Action:       "ingested",
			OriginalName: "old-cn-video.mp4",
			TargetDir:    "/cn/old-cn-video",
		},
	}

	for _, it := range items {
		if err := database.InsertHistory(ctx, it); err != nil {
			t.Fatalf("InsertHistory error = %v", err)
		}
	}

	// Add pending & dismissed review items for PendingReview total.
	if err := database.UpsertReviewItem(ctx, &ReviewItem{
		SourceKey:  "k1",
		SourceName: "pending.mp4",
		Status:     "pending",
	}); err != nil {
		t.Fatalf("UpsertReviewItem(pending) error = %v", err)
	}
	if err := database.UpsertReviewItem(ctx, &ReviewItem{
		SourceKey:  "k2",
		SourceName: "dismissed.mp4",
		Status:     "dismissed",
	}); err != nil {
		t.Fatalf("UpsertReviewItem(dismissed) error = %v", err)
	}

	// Pagination & filters
	page1, total, err := database.QueryHistory(ctx, HistoryFilter{
		Page:     1,
		PageSize: 2,
		OnlyLive: true,
	})
	if err != nil {
		t.Fatalf("QueryHistory error = %v", err)
	}
	if total != 4 || len(page1) != 2 {
		t.Fatalf("QueryHistory(OnlyLive) got total=%d len=%d, want total=4 len=2", total, len(page1))
	}

	searchItems, searchTotal, err := database.QueryHistory(ctx, HistoryFilter{
		MediaType: "jav",
		Query:     "SSIS-001",
		OnlyLive:  true,
	})
	if err != nil {
		t.Fatalf("QueryHistory(search) error = %v", err)
	}
	if searchTotal != 1 || len(searchItems) != 1 {
		t.Fatalf("QueryHistory(search) got total=%d len=%d", searchTotal, len(searchItems))
	}
	if len(searchItems[0].JavActors) != 2 || len(searchItems[0].DeletedFiles) != 2 {
		t.Fatalf("JSON slices not restored: %+v", searchItems[0])
	}

	exported, err := database.ListAllHistoryForExport(ctx, HistoryFilter{Action: "ingested", OnlyLive: true})
	if err != nil {
		t.Fatalf("ListAllHistoryForExport error = %v", err)
	}
	if len(exported) != 3 {
		t.Fatalf("ListAllHistoryForExport len = %d, want 3", len(exported))
	}

	// Dashboard stats
	stats, err := database.GetDashboardStats(ctx)
	if err != nil {
		t.Fatalf("GetDashboardStats error = %v", err)
	}
	if stats.Totals.TotalIngested != 3 || stats.Totals.JavIngested != 1 || stats.Totals.CnIngested != 2 {
		t.Fatalf("unexpected ingested totals: %+v", stats.Totals)
	}
	if stats.Totals.PendingReview != 1 {
		t.Fatalf("PendingReview = %d, want 1", stats.Totals.PendingReview)
	}
	if stats.Totals.DeletedJunk != 3 {
		t.Fatalf("DeletedJunk = %d, want 3", stats.Totals.DeletedJunk)
	}
	if len(stats.Daily14d) != 14 {
		t.Fatalf("Daily14d len = %d, want 14", len(stats.Daily14d))
	}

	todayStr := todayNoon.Format("2006-01-02")
	twoDaysStr := todayNoon.AddDate(0, 0, -2).Format("2006-01-02")
	byDate := make(map[string]DailyStat, len(stats.Daily14d))
	for _, d := range stats.Daily14d {
		byDate[d.Date] = d
	}
	if byDate[todayStr].Jav != 1 || byDate[todayStr].Cn != 1 || byDate[todayStr].Review != 0 {
		t.Fatalf("unexpected today DailyStat: %+v", byDate[todayStr])
	}
	if byDate[twoDaysStr].Review != 1 {
		t.Fatalf("unexpected 2-days-ago DailyStat: %+v", byDate[twoDaysStr])
	}
}

func TestReviewQueueUpsertAndTransitions(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	item := &ReviewItem{
		SourceKey:      "mixed:/inbox/item1",
		SourceDir:      "/inbox",
		SourceID:       "id1",
		SourceName:     "mystery.mp4",
		IsDir:          false,
		RouteHint:      "mixed",
		DetectedType:   "jav",
		DetectedNumber: "ABC-123",
		Reason:         "scrape_not_found",
	}
	if err := database.UpsertReviewItem(ctx, item); err != nil {
		t.Fatalf("UpsertReviewItem error = %v", err)
	}
	if item.ID == 0 || item.Status != "pending" {
		t.Fatalf("unexpected inserted item: %+v", item)
	}

	if err := database.UpdateReviewItemScrape(ctx, item.ID, ReviewScrapeUpdate{
		ManualNumber:     "SSIS-123",
		ManualType:       "jav",
		JavSuffix:        "-C",
		Reason:           "manual_matched",
		ScrapedJSON:      `{"title":"Updated"}`,
		PreviewTargetDir: "/jav/Actor/SSIS-123 Updated",
		PreviewFilesJSON: `["SSIS-123-C.mp4"]`,
		DeletedFilesJSON: `["junk.txt"]`,
	}); err != nil {
		t.Fatalf("UpdateReviewItemScrape error = %v", err)
	}

	// Re-upserting with empty manual overrides should preserve manual fields while refreshing scan fields.
	reupsert := &ReviewItem{
		SourceKey:      "mixed:/inbox/item1",
		SourceDir:      "/inbox",
		SourceID:       "id1",
		SourceName:     "mystery.mp4",
		RouteHint:      "mixed",
		DetectedType:   "jav",
		DetectedNumber: "ABC-123",
		Reason:         "rescanned",
	}
	if err := database.UpsertReviewItem(ctx, reupsert); err != nil {
		t.Fatalf("UpsertReviewItem(update) error = %v", err)
	}
	if reupsert.ID != item.ID {
		t.Fatalf("upsert created duplicate ID %d != %d", reupsert.ID, item.ID)
	}
	if reupsert.ManualNumber != "SSIS-123" || reupsert.ManualType != "jav" {
		t.Fatalf("expected manual fields preserved, got %+v", reupsert)
	}

	if err := database.UpdateReviewItemStatus(ctx, item.ID, "approved"); err != nil {
		t.Fatalf("UpdateReviewItemStatus error = %v", err)
	}

	fetched, err := database.GetReviewItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetReviewItem error = %v", err)
	}
	if fetched.Status != "approved" {
		t.Fatalf("fetched.Status = %q, want approved", fetched.Status)
	}

	pending, err := database.ListReviewItems(ctx, "pending")
	if err != nil {
		t.Fatalf("ListReviewItems(pending) error = %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("expected 0 pending items, got %d", len(pending))
	}

	allItems, err := database.ListReviewItems(ctx, "")
	if err != nil {
		t.Fatalf("ListReviewItems(all) error = %v", err)
	}
	if len(allItems) != 1 {
		t.Fatalf("expected 1 total item, got %d", len(allItems))
	}
}

func TestLogsQueryAndPruning(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	// Fast batch seed 9,995 rows inside one transaction, then verify live InsertLog pruning across 10,000 cap.
	tx, err := database.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx error = %v", err)
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO logs (ts, level, module, run_id, message) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		t.Fatalf("PrepareContext error = %v", err)
	}
	now := time.Now().Unix()
	for i := 1; i <= 9995; i++ {
		if _, err := stmt.ExecContext(ctx, now, "INFO", "seed", 1, fmt.Sprintf("seed-msg-%05d", i)); err != nil {
			t.Fatalf("seed exec %d error = %v", i, err)
		}
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit error = %v", err)
	}
	database.logCount.Store(9995)

	// Insert 60 more via InsertLog (total inserted = 10,055 -> must prune to 10,000).
	for i := 9996; i <= 10055; i++ {
		lvl := "INFO"
		if i == 10050 {
			lvl = "WARN"
		}
		if err := database.InsertLog(ctx, &LogEntry{
			Ts:      now,
			Level:   lvl,
			Module:  "engine",
			RunID:   2,
			Message: fmt.Sprintf("live-msg-%05d", i),
		}); err != nil {
			t.Fatalf("InsertLog(%d) error = %v", i, err)
		}
	}

	var count int
	if err := database.sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM logs`).Scan(&count); err != nil {
		t.Fatalf("count logs error = %v", err)
	}
	if count != defaultMaxLogs {
		t.Fatalf("logs count = %d, want %d", count, defaultMaxLogs)
	}

	// Oldest 55 seed rows should have been pruned; min message id should be 56.
	var minID int64
	if err := database.sqlDB.QueryRowContext(ctx, `SELECT MIN(id) FROM logs`).Scan(&minID); err != nil {
		t.Fatalf("MIN(id) error = %v", err)
	}
	if minID != 56 {
		t.Fatalf("MIN(id) = %d, want 56", minID)
	}

	warns, err := database.QueryLogs(ctx, 10, "warn", "live-msg-10050")
	if err != nil {
		t.Fatalf("QueryLogs error = %v", err)
	}
	if len(warns) != 1 || warns[0].Level != "WARN" {
		t.Fatalf("QueryLogs(WARN) mismatch: %+v", warns)
	}
}

func TestLegacyHistoryMigrationAndCoverUpdate(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "kurakeep.db")

	// Simulate an existing NAS database created BEFORE cover columns were introduced.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy sqlite: %v", err)
	}
	_, err = rawDB.Exec(`
		CREATE TABLE history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			run_id INTEGER NOT NULL DEFAULT 0,
			ts INTEGER NOT NULL DEFAULT 0,
			dry_run INTEGER NOT NULL DEFAULT 0,
			media_type TEXT NOT NULL DEFAULT '',
			action TEXT NOT NULL DEFAULT '',
			original_name TEXT NOT NULL DEFAULT '',
			source_path TEXT NOT NULL DEFAULT '',
			jav_number TEXT NOT NULL DEFAULT '',
			jav_provider TEXT NOT NULL DEFAULT '',
			jav_id TEXT NOT NULL DEFAULT '',
			jav_title TEXT NOT NULL DEFAULT '',
			jav_actors TEXT NOT NULL DEFAULT '[]',
			jav_cover_url TEXT NOT NULL DEFAULT '',
			jav_suffix TEXT NOT NULL DEFAULT '',
			target_dir TEXT NOT NULL DEFAULT '',
			kept_files TEXT NOT NULL DEFAULT '[]',
			deleted_files TEXT NOT NULL DEFAULT '[]',
			ai_used INTEGER NOT NULL DEFAULT 0,
			message TEXT NOT NULL DEFAULT ''
		);
		INSERT INTO history (run_id, ts, dry_run, media_type, action, original_name, target_dir, kept_files)
		VALUES (1, 1700000000, 0, 'cn', 'ingested', 'legacy.mp4', '/cn/legacy', '["legacy.mp4"]');
	`)
	if err != nil {
		rawDB.Close()
		t.Fatalf("seed legacy table: %v", err)
	}
	rawDB.Close()

	// Opening via db.Open must add missing columns idempotently and read legacy row cleanly.
	database, err := Open(dir)
	if err != nil {
		t.Fatalf("Open(migrated) error = %v", err)
	}
	defer database.Close()

	ctx := context.Background()
	item, err := database.GetHistory(ctx, 1)
	if err != nil {
		t.Fatalf("GetHistory(1) after migration error = %v", err)
	}
	if item.OriginalName != "legacy.mp4" || item.CoverFile != "" || item.CoverSource != "" {
		t.Fatalf("unexpected migrated item: %+v", item)
	}

	if err := database.UpdateHistoryCover(ctx, 1, "h_1_poster.jpg", "manual"); err != nil {
		t.Fatalf("UpdateHistoryCover error = %v", err)
	}
	updated, err := database.GetHistory(ctx, 1)
	if err != nil {
		t.Fatalf("GetHistory(1) after update error = %v", err)
	}
	if updated.CoverFile != "h_1_poster.jpg" || updated.CoverSource != "manual" {
		t.Fatalf("expected updated cover fields, got %+v", updated)
	}
}

func TestHistoryFilterActorProviderSuffixAndLibrarySummary(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	ts := time.Now().Unix()

	seed := []*HistoryItem{
		{Ts: ts, MediaType: "jav", Action: "ingested", OriginalName: "a.mp4", JavNumber: "SSIS-001", JavProvider: "FANZA", JavActors: []string{"三上悠亚", "Actor_B"}, JavSuffix: "-C"},
		{Ts: ts + 1, MediaType: "jav", Action: "ingested", OriginalName: "b.mp4", JavNumber: "IPZZ-002", JavProvider: "AVBASE", JavActors: []string{"三上悠亚"}, JavSuffix: "-UC"},
		{Ts: ts + 2, MediaType: "jav", Action: "ingested", OriginalName: "c.mp4", JavNumber: "MIDV-003", JavProvider: "fanza", JavActors: []string{"桥本有菜"}, JavSuffix: "-U"},
		{Ts: ts + 3, MediaType: "jav", Action: "ingested", OriginalName: "d.mp4", JavNumber: "ABP-004", JavProvider: "FANZA", JavActors: []string{}, JavSuffix: ""},
		{Ts: ts + 4, MediaType: "cn", Action: "ingested", OriginalName: "e.mp4"},
		{Ts: ts + 5, MediaType: "jav", Action: "review", OriginalName: "f.mp4", JavProvider: "FANZA", JavActors: []string{"三上悠亚"}, JavSuffix: "-C"},
		{Ts: ts + 6, DryRun: true, MediaType: "jav", Action: "ingested", OriginalName: "g.mp4", JavProvider: "FANZA", JavActors: []string{"三上悠亚"}, JavSuffix: "-C"},
	}
	for _, it := range seed {
		if err := database.InsertHistory(ctx, it); err != nil {
			t.Fatalf("InsertHistory(%s) error = %v", it.OriginalName, err)
		}
	}

	count := func(f HistoryFilter) int {
		t.Helper()
		_, total, err := database.QueryHistory(ctx, f)
		if err != nil {
			t.Fatalf("QueryHistory(%+v) error = %v", f, err)
		}
		return total
	}
	live := HistoryFilter{OnlyLive: true, Action: "ingested"}

	f := live
	f.Actor = "三上悠亚"
	if got := count(f); got != 2 {
		t.Fatalf("actor filter = %d, want 2", got)
	}
	// LIKE wildcards in user input must be escaped, not interpreted.
	f.Actor = "Actor_B"
	if got := count(f); got != 1 {
		t.Fatalf("actor underscore filter = %d, want 1", got)
	}
	f.Actor = "Actor%"
	if got := count(f); got != 0 {
		t.Fatalf("actor percent filter = %d, want 0", got)
	}

	f = live
	f.Provider = "fanza"
	if got := count(f); got != 3 {
		t.Fatalf("provider (case-insensitive) = %d, want 3", got)
	}
	f.Provider = "FAN"
	if got := count(f); got != 0 {
		t.Fatalf("provider must be exact, got %d", got)
	}

	f = live
	f.Suffix = "C"
	if got := count(f); got != 2 {
		t.Fatalf("suffix C = %d, want 2 (-C and -UC)", got)
	}
	f.Suffix = "u"
	if got := count(f); got != 2 {
		t.Fatalf("suffix U = %d, want 2 (-UC and -U)", got)
	}
	f.Suffix = "-UC"
	if got := count(f); got != 1 {
		t.Fatalf("suffix -UC = %d, want 1", got)
	}

	exported, err := database.ListAllHistoryForExport(ctx, HistoryFilter{Actor: "桥本有菜"})
	if err != nil || len(exported) != 1 || exported[0].OriginalName != "c.mp4" {
		t.Fatalf("export with actor filter = %+v, err=%v", exported, err)
	}

	sum, err := database.GetLibrarySummary(ctx)
	if err != nil {
		t.Fatalf("GetLibrarySummary error = %v", err)
	}
	if sum.Totals.TotalIngested != 5 || sum.Totals.JavIngested != 4 || sum.Totals.CnIngested != 1 {
		t.Fatalf("summary totals = %+v", sum.Totals)
	}
	if len(sum.Actors) != 3 || sum.Actors[0].Name != "三上悠亚" || sum.Actors[0].Count != 2 {
		t.Fatalf("summary actors = %+v", sum.Actors)
	}
	provMap := map[string]int{}
	for _, p := range sum.Providers {
		provMap[p.Name] = p.Count
	}
	if provMap["FANZA"] != 2 || provMap["fanza"] != 1 || provMap["AVBASE"] != 1 {
		t.Fatalf("summary providers = %+v", sum.Providers)
	}
	if sum.SuffixCounts["C"] != 2 || sum.SuffixCounts["U"] != 2 || sum.SuffixCounts["UC"] != 1 || sum.SuffixCounts["none"] != 2 {
		t.Fatalf("summary suffix counts = %+v", sum.SuffixCounts)
	}

	empty := openTestDB(t)
	es, err := empty.GetLibrarySummary(ctx)
	if err != nil {
		t.Fatalf("GetLibrarySummary(empty) error = %v", err)
	}
	if es.Actors == nil || es.Providers == nil || es.SuffixCounts == nil || len(es.Actors) != 0 {
		t.Fatalf("empty summary must use empty slices/maps: %+v", es)
	}
}
