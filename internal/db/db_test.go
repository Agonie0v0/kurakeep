package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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

	// Legacy persisted app_config JSON with explicit false/"openai" must not be overridden by new defaults.
	legacyJSON := `{
		"backend": "cd2",
		"engine": {"duplicate_intercept": false, "cross_run_backoff": false, "auto_organize_offline": false},
		"cover": {"generate_nfo": false},
		"backup": {"enabled": false, "hour": 3, "keep_count": 7},
		"translator": {"enabled": false, "provider": "openai", "translate_summary": false},
		"subtitle": {"enabled": true, "online_enabled": false, "auto_backfill": false, "skip_hardcoded_sub": false},
		"replacement": {"enabled": false}
	}`
	if err := database.SetKV(ctx, configKVKey, legacyJSON); err != nil {
		t.Fatalf("SetKV legacy app_config: %v", err)
	}
	legacyLoaded, err := database.LoadConfig(ctx)
	if err != nil {
		t.Fatalf("LoadConfig(legacy) error = %v", err)
	}
	if legacyLoaded.Engine.DuplicateIntercept || legacyLoaded.Engine.CrossRunBackoff || legacyLoaded.Engine.AutoOrganizeOffline ||
		legacyLoaded.Cover.GenerateNfo || legacyLoaded.Backup.Enabled ||
		legacyLoaded.Translator.Provider != config.TranslatorOpenAI || legacyLoaded.Translator.TranslateSummary ||
		legacyLoaded.Subtitle.OnlineEnabled || legacyLoaded.Subtitle.AutoBackfill || legacyLoaded.Subtitle.SkipHardcodedSub ||
		legacyLoaded.Replacement.Enabled {
		t.Fatalf("LoadConfig overwrote legacy user settings: engine=%+v cover=%+v backup=%+v translator=%+v subtitle=%+v replacement=%+v",
			legacyLoaded.Engine, legacyLoaded.Cover, legacyLoaded.Backup, legacyLoaded.Translator, legacyLoaded.Subtitle, legacyLoaded.Replacement)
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
	if es.Actors == nil || es.Providers == nil || es.SuffixCounts == nil || es.QualityCounts == nil || len(es.Actors) != 0 {
		t.Fatalf("empty summary must use empty slices/maps: %+v", es)
	}
}

func TestV1SchemaTablesAndLegacyMigration(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "kurakeep.db")

	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy sqlite: %v", err)
	}
	_, err = rawDB.Exec(`
		CREATE TABLE kv (k TEXT PRIMARY KEY, v TEXT NOT NULL, updated_at INTEGER NOT NULL);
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
		CREATE TABLE review_queue (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			source_key TEXT UNIQUE NOT NULL,
			source_dir TEXT NOT NULL DEFAULT '',
			source_id TEXT NOT NULL DEFAULT '',
			source_name TEXT NOT NULL DEFAULT '',
			is_dir INTEGER NOT NULL DEFAULT 0,
			route_hint TEXT NOT NULL DEFAULT '',
			files_json TEXT NOT NULL DEFAULT '[]',
			detected_type TEXT NOT NULL DEFAULT '',
			detected_number TEXT NOT NULL DEFAULT '',
			jav_suffix TEXT NOT NULL DEFAULT '',
			reason TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'pending',
			manual_number TEXT NOT NULL DEFAULT '',
			manual_type TEXT NOT NULL DEFAULT '',
			scraped_json TEXT NOT NULL DEFAULT '{}',
			preview_target_dir TEXT NOT NULL DEFAULT '',
			preview_files_json TEXT NOT NULL DEFAULT '[]',
			deleted_files_json TEXT NOT NULL DEFAULT '[]',
			created_at INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0
		);
		INSERT INTO history (run_id, ts, dry_run, media_type, action, original_name, target_dir)
		VALUES (1, 1700000000, 0, 'cn', 'ingested', 'old.mp4', '/cn/old');
		INSERT INTO review_queue (source_key, source_name, status)
		VALUES ('old:key', 'old_rev.mp4', 'pending');
	`)
	if err != nil {
		rawDB.Close()
		t.Fatalf("seed legacy db: %v", err)
	}
	rawDB.Close()

	database, err := Open(dir)
	if err != nil {
		t.Fatalf("Open(legacy) error = %v", err)
	}
	defer database.Close()

	ctx := context.Background()
	for _, tbl := range []string{"learn_events", "learn_candidates", "title_aliases", "duplicate_groups", "run_actions"} {
		var name string
		if err := database.sqlDB.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name = ?`, tbl).Scan(&name); err != nil || name != tbl {
			t.Fatalf("v1 table %q missing (name=%q, err=%v)", tbl, name, err)
		}
	}
	for _, idx := range []string{"idx_history_quality", "idx_history_fingerprint", "idx_history_checked", "idx_run_actions_run_seq"} {
		var name string
		if err := database.sqlDB.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='index' AND name = ?`, idx).Scan(&name); err != nil || name != idx {
			t.Fatalf("v1 index %q missing (name=%q, err=%v)", idx, name, err)
		}
	}

	hist, err := database.GetHistory(ctx, 1)
	if err != nil {
		t.Fatalf("GetHistory after migration: %v", err)
	}
	if hist.FileSize != 0 || hist.QualityTier != "" || hist.Fingerprint != "" || hist.LinkStatus != "" || hist.EmbyStatus != "" {
		t.Fatalf("unexpected migrated history defaults: %+v", hist)
	}
	rev, err := database.GetReviewItemBySourceKey(ctx, "old:key")
	if err != nil {
		t.Fatalf("GetReviewItemBySourceKey after migration: %v", err)
	}
	if rev.ManualTitle != "" {
		t.Fatalf("expected empty migrated manual_title, got %q", rev.ManualTitle)
	}

	// Re-open to verify migrations are idempotent.
	if err := database.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	database2, err := Open(dir)
	if err != nil {
		t.Fatalf("second Open(idempotent) error = %v", err)
	}
	defer database2.Close()
}

func TestHistoryV1FieldsFiltersSummaryAndHelpers(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	now := time.Now().Unix()

	items := []*HistoryItem{
		{
			RunID: 1, Ts: now + 1, DryRun: false, MediaType: "jav", Action: "ingested",
			OriginalName: "SSIS-001.mp4", JavNumber: "SSIS-001", TargetDir: "/jav/SSIS-001",
			FileSize: 4096, QualityTier: "4K", QualityJSON: `{"tier":"4K"}`,
			Fingerprint: "jav:SSIS-001", LastCheckedAt: 100, LinkStatus: "ok", EmbyStatus: "verified",
		},
		{
			RunID: 1, Ts: now + 2, DryRun: false, MediaType: "cn", Action: "ingested",
			OriginalName: "cn-a.mp4", JavTitle: "原始标题A", TargetDir: "/cn/原始标题A",
			FileSize: 2048, QualityTier: "1080p", Fingerprint: "cn:titlea:",
			SuspectReason: "抽帧画面全程静止", LastCheckedAt: 0, LinkStatus: "", EmbyStatus: "",
		},
		{
			RunID: 1, Ts: now + 3, DryRun: false, MediaType: "cn", Action: "ingested",
			OriginalName: "cn-b.mp4", JavTitle: "标题B", TargetDir: "/cn/标题B",
			FileSize: 1024, QualityTier: "720p", Fingerprint: "cn:titleb:",
			LastCheckedAt: 50, LinkStatus: "missing", EmbyStatus: "pending",
		},
		{
			RunID: 1, Ts: now + 4, DryRun: false, MediaType: "jav", Action: "ingested",
			OriginalName: "SSIS-001-dup.mp4", JavNumber: "SSIS-001", TargetDir: "/jav/SSIS-001-dup",
			FileSize: 512, QualityTier: "", Fingerprint: "jav:SSIS-001",
			LastCheckedAt: 200, LinkStatus: "ok", EmbyStatus: "missing",
		},
		{
			RunID: 2, Ts: now + 5, DryRun: true, MediaType: "cn", Action: "ingested",
			OriginalName: "dry.mp4", QualityTier: "4K", Fingerprint: "jav:SSIS-001",
			LinkStatus: "missing", EmbyStatus: "",
		},
	}
	for _, it := range items {
		if err := database.InsertHistory(ctx, it); err != nil {
			t.Fatalf("InsertHistory(%s): %v", it.OriginalName, err)
		}
	}

	// Filters: Quality, LinkStatus, EmbyStatus, SuspectOnly
	q4k, tot, err := database.QueryHistory(ctx, HistoryFilter{OnlyLive: true, Quality: "4k"})
	if err != nil || tot != 1 || len(q4k) != 1 || q4k[0].FileSize != 4096 {
		t.Fatalf("QueryHistory(Quality=4k) got tot=%d items=%+v err=%v", tot, q4k, err)
	}
	qUnk, tot, err := database.QueryHistory(ctx, HistoryFilter{OnlyLive: true, Quality: "unknown"})
	if err != nil || tot != 1 || qUnk[0].OriginalName != "SSIS-001-dup.mp4" {
		t.Fatalf("QueryHistory(Quality=unknown) got tot=%d items=%+v err=%v", tot, qUnk, err)
	}
	qMiss, tot, err := database.QueryHistory(ctx, HistoryFilter{OnlyLive: true, LinkStatus: "missing"})
	if err != nil || tot != 1 || qMiss[0].OriginalName != "cn-b.mp4" {
		t.Fatalf("QueryHistory(LinkStatus=missing) got tot=%d err=%v", tot, err)
	}
	qEmby, tot, err := database.QueryHistory(ctx, HistoryFilter{OnlyLive: true, EmbyStatus: "verified"})
	if err != nil || tot != 1 || qEmby[0].OriginalName != "SSIS-001.mp4" {
		t.Fatalf("QueryHistory(EmbyStatus=verified) got tot=%d err=%v", tot, err)
	}
	qSus, tot, err := database.QueryHistory(ctx, HistoryFilter{OnlyLive: true, SuspectOnly: true})
	if err != nil || tot != 1 || qSus[0].OriginalName != "cn-a.mp4" {
		t.Fatalf("QueryHistory(SuspectOnly) got tot=%d err=%v", tot, err)
	}

	// LibrarySummary QualityCounts
	sum, err := database.GetLibrarySummary(ctx)
	if err != nil {
		t.Fatalf("GetLibrarySummary: %v", err)
	}
	if sum.QualityCounts["4K"] != 1 || sum.QualityCounts["1080p"] != 1 || sum.QualityCounts["720p"] != 1 || sum.QualityCounts["SD"] != 0 || sum.QualityCounts["unknown"] != 1 {
		t.Fatalf("unexpected QualityCounts: %+v", sum.QualityCounts)
	}

	// Query helpers
	recentCN, err := database.ListRecentIngestedCN(ctx, 10)
	if err != nil || len(recentCN) != 2 || recentCN[0].OriginalName != "cn-b.mp4" {
		t.Fatalf("ListRecentIngestedCN = %+v, err=%v", recentCN, err)
	}
	allFP, err := database.ListIngestedForFingerprint(ctx)
	if err != nil || len(allFP) != 4 {
		t.Fatalf("ListIngestedForFingerprint len=%d, err=%v", len(allFP), err)
	}
	dupFP, err := database.FindIngestedByFingerprint(ctx, "jav:SSIS-001")
	if err != nil || len(dupFP) != 2 {
		t.Fatalf("FindIngestedByFingerprint len=%d, err=%v", len(dupFP), err)
	}
	emptyFP, err := database.FindIngestedByFingerprint(ctx, " ")
	if err != nil || len(emptyFP) != 0 {
		t.Fatalf("FindIngestedByFingerprint(empty) = %v, %v", emptyFP, err)
	}
	linkBatch, err := database.ListHistoryForLinkCheck(ctx, 2)
	if err != nil || len(linkBatch) != 2 || linkBatch[0].LastCheckedAt != 0 || linkBatch[1].LastCheckedAt != 50 {
		t.Fatalf("ListHistoryForLinkCheck order mismatch: %+v, err=%v", linkBatch, err)
	}
	deadLinks, err := database.ListDeadLinkHistory(ctx, 10)
	if err != nil || len(deadLinks) != 1 || deadLinks[0].OriginalName != "cn-b.mp4" {
		t.Fatalf("ListDeadLinkHistory = %+v, err=%v", deadLinks, err)
	}
	embyVerify, err := database.ListHistoryForEmbyVerify(ctx, 10)
	if err != nil || len(embyVerify) != 2 {
		t.Fatalf("ListHistoryForEmbyVerify len=%d, err=%v", len(embyVerify), err)
	}

	// Update helpers
	cnID := items[1].ID
	if err := database.UpdateHistoryQuality(ctx, cnID, "SD", `{"tier":"SD"}`); err != nil {
		t.Fatalf("UpdateHistoryQuality: %v", err)
	}
	if err := database.UpdateHistorySuspect(ctx, cnID, ""); err != nil {
		t.Fatalf("UpdateHistorySuspect: %v", err)
	}
	if err := database.UpdateHistoryFingerprint(ctx, cnID, "cn:rewashed:"); err != nil {
		t.Fatalf("UpdateHistoryFingerprint: %v", err)
	}
	if err := database.UpdateHistoryRewash(ctx, cnID, "新标题A", "/cn/新标题A", []string{"新标题A.mp4"}, "dir-9", "file-9", "cn:newa:"); err != nil {
		t.Fatalf("UpdateHistoryRewash: %v", err)
	}
	if err := database.UpdateHistoryLinkCheck(ctx, cnID, 99999, "ok"); err != nil {
		t.Fatalf("UpdateHistoryLinkCheck: %v", err)
	}
	if err := database.UpdateHistoryEmbyStatus(ctx, cnID, "verified"); err != nil {
		t.Fatalf("UpdateHistoryEmbyStatus: %v", err)
	}
	if err := database.UpdateHistoryAction(ctx, cnID, "rolled_back", "已回滚"); err != nil {
		t.Fatalf("UpdateHistoryAction: %v", err)
	}

	got, err := database.GetHistory(ctx, cnID)
	if err != nil {
		t.Fatalf("GetHistory(%d): %v", cnID, err)
	}
	if got.QualityTier != "SD" || got.QualityJSON != `{"tier":"SD"}` || got.SuspectReason != "" ||
		got.JavTitle != "新标题A" || got.TargetDir != "/cn/新标题A" || !slices.Equal(got.KeptFiles, []string{"新标题A.mp4"}) ||
		got.TargetDirID != "dir-9" || got.PrimaryFileID != "file-9" || got.Fingerprint != "cn:newa:" ||
		got.LastCheckedAt != 99999 || got.LinkStatus != "ok" || got.EmbyStatus != "verified" ||
		got.Action != "rolled_back" || got.Message != "已回滚" {
		t.Fatalf("unexpected updated HistoryItem: %+v", got)
	}

	if err := database.UpdateHistoryQuality(ctx, 999999, "4K", "{}"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows, got %v", err)
	}
}

func TestReviewManualTitlePreservedOnUpsert(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	item := &ReviewItem{
		SourceKey:  "cn:/inbox/clip.mp4",
		SourceName: "clip.mp4",
		Reason:     "blocked_source",
	}
	if err := database.UpsertReviewItem(ctx, item); err != nil {
		t.Fatalf("UpsertReviewItem: %v", err)
	}
	if err := database.UpdateReviewItemScrape(ctx, item.ID, ReviewScrapeUpdate{
		ManualType:  "cn",
		ManualTitle: "手工修正标题",
		Reason:      "manual_edited",
	}); err != nil {
		t.Fatalf("UpdateReviewItemScrape: %v", err)
	}

	// Re-upsert with empty manual_title must preserve existing manual_title.
	rescan := &ReviewItem{
		SourceKey:  "cn:/inbox/clip.mp4",
		SourceName: "clip.mp4",
		Reason:     "rescanned",
	}
	if err := database.UpsertReviewItem(ctx, rescan); err != nil {
		t.Fatalf("UpsertReviewItem(rescan): %v", err)
	}
	if rescan.ManualTitle != "手工修正标题" {
		t.Fatalf("expected ManualTitle preserved, got %q", rescan.ManualTitle)
	}
	fetched, err := database.GetReviewItem(ctx, item.ID)
	if err != nil || fetched.ManualTitle != "手工修正标题" {
		t.Fatalf("GetReviewItem manual_title = %q, err=%v", fetched.ManualTitle, err)
	}
}

func TestV1TablesCRUD(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	// 1. learn_events
	ev1 := &LearnEvent{ReviewID: 10, Kind: "cn_edit", RawName: "[站A]测试.mp4", AutoTitle: "站A测试", FixedTitle: "测试"}
	if err := database.InsertLearnEvent(ctx, ev1); err != nil || ev1.ID == 0 || ev1.CreatedAt == 0 {
		t.Fatalf("InsertLearnEvent failed: ev=%+v err=%v", ev1, err)
	}
	events, err := database.ListLearnEvents(ctx, 10)
	if err != nil || len(events) != 1 || events[0].FixedTitle != "测试" {
		t.Fatalf("ListLearnEvents = %+v, err=%v", events, err)
	}

	// 2. learn_candidates
	if err := database.UpsertLearnCandidate(ctx, "站A", "bracket_hints", "[站A]1.mp4"); err != nil {
		t.Fatalf("UpsertLearnCandidate(1): %v", err)
	}
	if err := database.UpsertLearnCandidate(ctx, "站A", "bracket_hints", "[站A]2.mp4"); err != nil {
		t.Fatalf("UpsertLearnCandidate(2): %v", err)
	}
	if err := database.UpsertLearnCandidate(ctx, "广告词", "ad_words", "广告词 视频.mp4"); err != nil {
		t.Fatalf("UpsertLearnCandidate(3): %v", err)
	}

	cands, err := database.ListLearnCandidates(ctx, "pending", 2)
	if err != nil || len(cands) != 1 || cands[0].Token != "站A" || cands[0].Hits != 2 || cands[0].SampleRaw != "[站A]2.mp4" {
		t.Fatalf("ListLearnCandidates(pending, minHits=2) = %+v, err=%v", cands, err)
	}
	candID := cands[0].ID
	if err := database.UpdateLearnCandidateStatus(ctx, candID, "rejected"); err != nil {
		t.Fatalf("UpdateLearnCandidateStatus(rejected): %v", err)
	}
	// Upserting a rejected candidate must NOT increment hits or reset status.
	if err := database.UpsertLearnCandidate(ctx, "站A", "bracket_hints", "[站A]3.mp4"); err != nil {
		t.Fatalf("UpsertLearnCandidate(after reject): %v", err)
	}
	gotCand, err := database.GetLearnCandidate(ctx, candID)
	if err != nil || gotCand.Status != "rejected" || gotCand.Hits != 2 || gotCand.SampleRaw != "[站A]2.mp4" {
		t.Fatalf("rejected candidate was modified: %+v, err=%v", gotCand, err)
	}
	// Also test accepted candidate is ignored.
	allCands, _ := database.ListLearnCandidates(ctx, "pending", 0)
	if len(allCands) != 1 {
		t.Fatalf("expected 1 pending candidate left, got %+v", allCands)
	}
	if err := database.UpdateLearnCandidateStatus(ctx, allCands[0].ID, "accepted"); err != nil {
		t.Fatalf("UpdateLearnCandidateStatus(accepted): %v", err)
	}
	_ = database.UpsertLearnCandidate(ctx, "广告词", "ad_words", "广告词 新样本.mp4")
	acceptedCand, _ := database.GetLearnCandidate(ctx, allCands[0].ID)
	if acceptedCand.Status != "accepted" || acceptedCand.Hits != 1 {
		t.Fatalf("accepted candidate was modified: %+v", acceptedCand)
	}

	// 3. title_aliases
	alias, err := database.UpsertTitleAlias(ctx, "糖心", "糖心Vlog")
	if err != nil || alias.ID == 0 || alias.Canonical != "糖心Vlog" {
		t.Fatalf("UpsertTitleAlias = %+v, err=%v", alias, err)
	}
	if err := database.IncrementAliasHits(ctx, "糖心"); err != nil {
		t.Fatalf("IncrementAliasHits: %v", err)
	}
	updatedAlias, err := database.UpsertTitleAlias(ctx, "糖心", "糖心传媒")
	if err != nil || updatedAlias.ID != alias.ID || updatedAlias.Canonical != "糖心传媒" || updatedAlias.Hits != 1 {
		t.Fatalf("UpsertTitleAlias(update) = %+v, err=%v", updatedAlias, err)
	}
	aliases, err := database.ListTitleAliases(ctx)
	if err != nil || len(aliases) != 1 {
		t.Fatalf("ListTitleAliases = %+v, err=%v", aliases, err)
	}
	if err := database.DeleteTitleAlias(ctx, alias.ID); err != nil {
		t.Fatalf("DeleteTitleAlias: %v", err)
	}
	if err := database.DeleteTitleAlias(ctx, alias.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("DeleteTitleAlias(missing) = %v, want sql.ErrNoRows", err)
	}

	// 4. duplicate_groups
	grp := &DuplicateGroup{
		Fingerprint:   "jav:SSIS-001",
		MediaType:     "jav",
		HistoryIDs:    []int64{5, 2, 5},
		RecommendedID: 2,
	}
	if err := database.UpsertDuplicateGroup(ctx, grp); err != nil {
		t.Fatalf("UpsertDuplicateGroup: %v", err)
	}
	if grp.ID == 0 || grp.Status != "pending" || !slices.Equal(grp.HistoryIDs, []int64{2, 5}) {
		t.Fatalf("unexpected inserted DuplicateGroup: %+v", grp)
	}
	if err := database.UpdateDuplicateGroupStatus(ctx, grp.ID, "keep_all"); err != nil {
		t.Fatalf("UpdateDuplicateGroupStatus: %v", err)
	}
	// Re-upsert with same IDs (even unsorted) must preserve status='keep_all'.
	sameGrp := &DuplicateGroup{
		Fingerprint:   "jav:SSIS-001",
		MediaType:     "jav",
		Status:        "pending",
		HistoryIDs:    []int64{5, 2},
		RecommendedID: 2,
	}
	if err := database.UpsertDuplicateGroup(ctx, sameGrp); err != nil {
		t.Fatalf("UpsertDuplicateGroup(same ids): %v", err)
	}
	if sameGrp.Status != "keep_all" {
		t.Fatalf("expected status 'keep_all' preserved for same IDs, got %q", sameGrp.Status)
	}
	// Adding a new duplicate ID resets status to 'pending'.
	grownGrp := &DuplicateGroup{
		Fingerprint:   "jav:SSIS-001",
		MediaType:     "jav",
		Status:        "pending",
		HistoryIDs:    []int64{2, 5, 9},
		RecommendedID: 9,
	}
	if err := database.UpsertDuplicateGroup(ctx, grownGrp); err != nil {
		t.Fatalf("UpsertDuplicateGroup(new id): %v", err)
	}
	if grownGrp.Status != "pending" || !slices.Equal(grownGrp.HistoryIDs, []int64{2, 5, 9}) {
		t.Fatalf("expected reset to pending with new IDs, got %+v", grownGrp)
	}
	fetchedGrp, err := database.GetDuplicateGroupByFingerprint(ctx, "jav:SSIS-001")
	if err != nil || fetchedGrp.RecommendedID != 9 {
		t.Fatalf("GetDuplicateGroupByFingerprint = %+v, err=%v", fetchedGrp, err)
	}
	fetchedByID, err := database.GetDuplicateGroup(ctx, grp.ID)
	if err != nil || fetchedByID.Fingerprint != "jav:SSIS-001" {
		t.Fatalf("GetDuplicateGroup = %+v, err=%v", fetchedByID, err)
	}
	pendingGrps, err := database.ListDuplicateGroups(ctx, "pending")
	if err != nil || len(pendingGrps) != 1 {
		t.Fatalf("ListDuplicateGroups(pending) = %+v, err=%v", pendingGrps, err)
	}

	// 5. run_actions
	a3 := &RunAction{RunID: 7, HistoryID: 100, Seq: 3, ActionType: "move", Backend: "cd2", SrcID: "/a", DstID: "/b"}
	a1 := &RunAction{RunID: 7, HistoryID: 100, Seq: 1, ActionType: "mkdir", Backend: "cd2", DstID: "/b"}
	a2 := &RunAction{RunID: 7, HistoryID: 100, Seq: 2, ActionType: "rename", Backend: "cd2", SrcID: "/a", OldName: "old", NewName: "new"}
	for _, act := range []*RunAction{a3, a1, a2} {
		if err := database.InsertRunAction(ctx, act); err != nil {
			t.Fatalf("InsertRunAction(seq=%d): %v", act.Seq, err)
		}
	}
	actions, err := database.ListRunActions(ctx, 7)
	if err != nil || len(actions) != 3 || actions[0].Seq != 1 || actions[1].Seq != 2 || actions[2].Seq != 3 {
		t.Fatalf("ListRunActions order mismatch: %+v, err=%v", actions, err)
	}
	if err := database.UpdateRunActionStatus(ctx, a2.ID, "rolled_back"); err != nil {
		t.Fatalf("UpdateRunActionStatus: %v", err)
	}
	actions, _ = database.ListRunActions(ctx, 7)
	if actions[1].Status != "rolled_back" {
		t.Fatalf("expected action seq=2 status rolled_back, got %+v", actions[1])
	}
	if err := database.UpdateRunActionStatus(ctx, 999999, "rolled_back"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows, got %v", err)
	}
}

func TestBackupNameValidationMemoryRejectionAndPrune(t *testing.T) {
	ctx := context.Background()

	// Strict filename validation
	validNames := []string{
		"kurakeep-20261209-163000.db",
		"kurakeep-20261209-163000-manual.db",
		"kurakeep-20261209-163000-pre-restore.db",
		"kurakeep-20261209-163000-auto_01.db",
	}
	for _, name := range validNames {
		if err := ValidateBackupName(name); err != nil {
			t.Fatalf("ValidateBackupName(%q) unexpected error: %v", name, err)
		}
	}
	invalidNames := []string{
		"",
		"../kurakeep-20261209-163000.db",
		"sub/kurakeep-20261209-163000.db",
		`sub\kurakeep-20261209-163000.db`,
		"kurakeep-20261209-163000.sql",
		"kurakeep-20261209-163000-UPPER.db",
		"kurakeep-2026120-163000.db",
		"other-20261209-163000.db",
	}
	for _, name := range invalidNames {
		if err := ValidateBackupName(name); err == nil {
			t.Fatalf("ValidateBackupName(%q) expected error, got nil", name)
		}
	}

	// :memory: DB rejects backup & restore cleanly
	memDB, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:): %v", err)
	}
	defer memDB.Close()
	if memDB.BackupDir() != "" {
		t.Fatalf("expected empty BackupDir for :memory:, got %q", memDB.BackupDir())
	}
	if _, err := memDB.CreateBackup(ctx, "manual"); err == nil {
		t.Fatal("expected CreateBackup on :memory: to fail")
	}
	if _, err := memDB.BackupFilePath("kurakeep-20261209-163000.db"); err == nil {
		t.Fatal("expected BackupFilePath on :memory: to fail")
	}
	if err := memDB.ReplaceFromFile(ctx, "anything.db"); err == nil {
		t.Fatal("expected ReplaceFromFile on :memory: to fail")
	}

	// File-backed DB backup, list, prune, delete
	database := openTestDB(t)
	if err := database.SetKV(ctx, "k1", "v1"); err != nil {
		t.Fatalf("SetKV: %v", err)
	}

	b1, err := database.CreateBackup(ctx, "auto")
	if err != nil || b1.Size == 0 || ValidateBackupName(b1.Name) != nil {
		t.Fatalf("CreateBackup(1) = %+v, err=%v", b1, err)
	}
	bPreOld, err := database.CreateBackup(ctx, "pre-restore")
	if err != nil {
		t.Fatalf("CreateBackup(pre-restore 1): %v", err)
	}
	bPreNew, err := database.CreateBackup(ctx, "pre-restore")
	if err != nil {
		t.Fatalf("CreateBackup(pre-restore 2): %v", err)
	}
	b2, err := database.CreateBackup(ctx, "auto")
	if err != nil {
		t.Fatalf("CreateBackup(2): %v", err)
	}
	b3, err := database.CreateBackup(ctx, "manual")
	if err != nil {
		t.Fatalf("CreateBackup(3): %v", err)
	}
	b4, err := database.CreateBackup(ctx, "manual")
	if err != nil {
		t.Fatalf("CreateBackup(4): %v", err)
	}

	// Set deterministic mtimes so newest ordering is guaranteed regardless of clock granularity.
	baseTime := time.Now().Add(-10 * time.Minute)
	ordered := []string{bPreOld.Name, b1.Name, b2.Name, bPreNew.Name, b3.Name, b4.Name}
	for i, name := range ordered {
		p, err := database.BackupFilePath(name)
		if err != nil {
			t.Fatalf("BackupFilePath(%q): %v", name, err)
		}
		ts := baseTime.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatalf("Chtimes(%q): %v", name, err)
		}
	}

	// Drop an unrelated temp file into BackupDir to confirm ListBackups ignores it.
	_ = os.WriteFile(filepath.Join(database.BackupDir(), ".tmp-ignore.db"), []byte("tmp"), 0o600)

	listed, err := database.ListBackups()
	if err != nil || len(listed) != 6 || listed[0].Name != b4.Name {
		t.Fatalf("ListBackups before prune = %+v, err=%v", listed, err)
	}

	// Keep 2 regular backups -> keep b4, b3 AND preserve latest pre-restore (bPreNew); prune b1, b2, bPreOld.
	if err := database.PruneBackups(2); err != nil {
		t.Fatalf("PruneBackups(2): %v", err)
	}
	afterPrune, err := database.ListBackups()
	if err != nil {
		t.Fatalf("ListBackups after prune: %v", err)
	}
	gotNames := make([]string, len(afterPrune))
	for i, b := range afterPrune {
		gotNames[i] = b.Name
	}
	wantKept := []string{b4.Name, b3.Name, bPreNew.Name}
	if !slices.Equal(gotNames, wantKept) {
		t.Fatalf("backups after PruneBackups(2) = %v, want %v", gotNames, wantKept)
	}

	if err := database.DeleteBackup(b3.Name); err != nil {
		t.Fatalf("DeleteBackup(%q): %v", b3.Name, err)
	}
	if err := database.DeleteBackup(b3.Name); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("DeleteBackup(missing) = %v, want os.ErrNotExist", err)
	}
	if err := database.DeleteBackup("../escape.db"); err == nil {
		t.Fatal("DeleteBackup(traversal) expected error")
	}
}

func TestReplaceFromFileRejectsCorruptedAndRestoresSafely(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	// Seed snapshot v1 state
	if err := database.SetKV(ctx, "state_marker", "v1"); err != nil {
		t.Fatalf("SetKV(v1): %v", err)
	}
	if err := database.InsertHistory(ctx, &HistoryItem{
		RunID: 1, MediaType: "cn", Action: "ingested", OriginalName: "snap-v1.mp4",
	}); err != nil {
		t.Fatalf("InsertHistory(v1): %v", err)
	}
	snap1, err := database.CreateBackup(ctx, "snap")
	if err != nil {
		t.Fatalf("CreateBackup(snap1): %v", err)
	}
	snap1Path, err := database.BackupFilePath(snap1.Name)
	if err != nil {
		t.Fatalf("BackupFilePath(snap1): %v", err)
	}

	// Mutate live DB to v2 state
	if err := database.SetKV(ctx, "state_marker", "v2"); err != nil {
		t.Fatalf("SetKV(v2): %v", err)
	}
	if err := database.InsertHistory(ctx, &HistoryItem{
		RunID: 2, MediaType: "cn", Action: "ingested", OriginalName: "live-v2.mp4",
	}); err != nil {
		t.Fatalf("InsertHistory(v2): %v", err)
	}

	tmpDir := t.TempDir()

	// 1. Reject empty file
	emptyFile := filepath.Join(tmpDir, "empty.db")
	_ = os.WriteFile(emptyFile, nil, 0o600)
	if err := database.ReplaceFromFile(ctx, emptyFile); err == nil {
		t.Fatal("expected error restoring empty file")
	}

	// 2. Reject plain text / non-SQLite garbage
	garbageFile := filepath.Join(tmpDir, "garbage.db")
	_ = os.WriteFile(garbageFile, []byte("definitely not a sqlite database file"), 0o600)
	if err := database.ReplaceFromFile(ctx, garbageFile); err == nil {
		t.Fatal("expected error restoring garbage file")
	}

	// 3. Reject corrupted SQLite file (valid header followed by corrupted payload)
	corruptBytes, err := os.ReadFile(snap1Path)
	if err != nil {
		t.Fatalf("ReadFile(snap1): %v", err)
	}
	if len(corruptBytes) > 4096 {
		for i := 100; i < len(corruptBytes); i++ {
			corruptBytes[i] = 0xFF
		}
	}
	corruptFile := filepath.Join(tmpDir, "corrupt.db")
	_ = os.WriteFile(corruptFile, corruptBytes, 0o600)
	if err := database.ReplaceFromFile(ctx, corruptFile); err == nil {
		t.Fatal("expected error restoring corrupted sqlite file")
	}

	// 4. Reject valid SQLite file missing required tables
	wrongSchemaPath := filepath.Join(tmpDir, "wrong_schema.db")
	wrongDB, err := sql.Open("sqlite", wrongSchemaPath)
	if err != nil {
		t.Fatalf("open wrong_schema.db: %v", err)
	}
	_, _ = wrongDB.Exec(`CREATE TABLE other_table (id INTEGER PRIMARY KEY);`)
	_ = wrongDB.Close()
	if err := database.ReplaceFromFile(ctx, wrongSchemaPath); err == nil {
		t.Fatal("expected error restoring sqlite missing kv/history/review_queue")
	}

	// 5. Reject restoring live DB onto itself
	if err := database.ReplaceFromFile(ctx, database.Path()); err == nil {
		t.Fatal("expected error restoring active db path onto itself")
	}

	// Verify live DB is completely untouched after all rejected attempts.
	marker, ok, err := database.GetKV(ctx, "state_marker")
	if err != nil || !ok || marker != "v2" {
		t.Fatalf("live DB state_marker changed after rejected restores: (%q, %v, %v)", marker, ok, err)
	}

	// 6. Valid restore from snap1
	if err := database.ReplaceFromFile(ctx, snap1Path); err != nil {
		t.Fatalf("ReplaceFromFile(snap1) error = %v", err)
	}

	marker, ok, err = database.GetKV(ctx, "state_marker")
	if err != nil || !ok || marker != "v1" {
		t.Fatalf("after restore expected state_marker=v1, got (%q, %v, %v)", marker, ok, err)
	}
	items, total, err := database.QueryHistory(ctx, HistoryFilter{})
	if err != nil || total != 1 || items[0].OriginalName != "snap-v1.mp4" {
		t.Fatalf("after restore expected 1 history row (snap-v1.mp4), got total=%d items=%+v err=%v", total, items, err)
	}

	// Verify restored DB accepts new writes and created a pre-restore backup containing v2.
	if err := database.SetKV(ctx, "post_restore_write", "ok"); err != nil {
		t.Fatalf("post-restore write failed: %v", err)
	}
	backups, err := database.ListBackups()
	if err != nil {
		t.Fatalf("ListBackups: %v", err)
	}
	var preRestorePath string
	for _, b := range backups {
		if strings.Contains(b.Name, "-pre-restore") {
			preRestorePath, _ = database.BackupFilePath(b.Name)
			break
		}
	}
	if preRestorePath == "" {
		t.Fatalf("expected pre-restore backup to be created, backups=%+v", backups)
	}
	checkPre, err := sql.Open("sqlite", preRestorePath)
	if err != nil {
		t.Fatalf("open pre-restore backup: %v", err)
	}
	var preMarker string
	err = checkPre.QueryRow(`SELECT v FROM kv WHERE k = 'state_marker'`).Scan(&preMarker)
	_ = checkPre.Close()
	if err != nil || preMarker != "v2" {
		t.Fatalf("pre-restore backup state_marker = %q (err=%v), want v2", preMarker, err)
	}

	// 7. Restoring a legacy-schema backup automatically migrates new columns & v1 tables.
	legacySnap := filepath.Join(tmpDir, "legacy_backup.db")
	legDB, err := sql.Open("sqlite", legacySnap)
	if err != nil {
		t.Fatalf("open legacy_backup.db: %v", err)
	}
	_, err = legDB.Exec(`
		CREATE TABLE kv (k TEXT PRIMARY KEY, v TEXT NOT NULL, updated_at INTEGER NOT NULL);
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
		CREATE TABLE review_queue (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			source_key TEXT UNIQUE NOT NULL,
			source_dir TEXT NOT NULL DEFAULT '',
			source_id TEXT NOT NULL DEFAULT '',
			source_name TEXT NOT NULL DEFAULT '',
			is_dir INTEGER NOT NULL DEFAULT 0,
			route_hint TEXT NOT NULL DEFAULT '',
			files_json TEXT NOT NULL DEFAULT '[]',
			detected_type TEXT NOT NULL DEFAULT '',
			detected_number TEXT NOT NULL DEFAULT '',
			jav_suffix TEXT NOT NULL DEFAULT '',
			reason TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'pending',
			manual_number TEXT NOT NULL DEFAULT '',
			manual_type TEXT NOT NULL DEFAULT '',
			scraped_json TEXT NOT NULL DEFAULT '{}',
			preview_target_dir TEXT NOT NULL DEFAULT '',
			preview_files_json TEXT NOT NULL DEFAULT '[]',
			deleted_files_json TEXT NOT NULL DEFAULT '[]',
			created_at INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0
		);
		INSERT INTO kv (k, v, updated_at) VALUES ('app_config', '{"backend":"cd2"}', 1700000000);
		INSERT INTO history (run_id, ts, dry_run, media_type, action, original_name) VALUES (1, 1700000000, 0, 'cn', 'ingested', 'from-legacy.mp4');
	`)
	_ = legDB.Close()
	if err != nil {
		t.Fatalf("seed legacy_backup.db: %v", err)
	}

	if err := database.ReplaceFromFile(ctx, legacySnap); err != nil {
		t.Fatalf("ReplaceFromFile(legacy) error = %v", err)
	}
	loadedCfg, err := database.LoadConfig(ctx)
	if err != nil {
		t.Fatalf("LoadConfig after legacy restore: %v", err)
	}
	if !loadedCfg.Words.NormalizeSimplified || loadedCfg.Backup.Hour != 3 || loadedCfg.Backup.KeepCount != 7 || loadedCfg.Emby.RefreshDelaySec != 30 {
		t.Fatalf("legacy app_config missing v1 defaults: words=%+v backup=%+v emby=%+v", loadedCfg.Words, loadedCfg.Backup, loadedCfg.Emby)
	}
	if err := database.UpsertLearnCandidate(ctx, "旧库迁移测试", "ad_words", "sample.mp4"); err != nil {
		t.Fatalf("v1 table usable after legacy restore failed: %v", err)
	}
}

func TestDashboardAndLibrarySummaryDynamicCategories(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	// Empty DB still returns non-nil ByCategory maps.
	emptyStats, err := database.GetDashboardStats(ctx)
	if err != nil {
		t.Fatalf("GetDashboardStats(empty) error = %v", err)
	}
	if emptyStats.Totals.ByCategory == nil || len(emptyStats.Totals.ByCategory) != 0 {
		t.Fatalf("expected non-nil empty Totals.ByCategory, got %#v", emptyStats.Totals.ByCategory)
	}
	for i, d := range emptyStats.Daily14d {
		if d.ByCategory == nil || len(d.ByCategory) != 0 {
			t.Fatalf("Daily14d[%d].ByCategory nil or non-empty: %#v", i, d.ByCategory)
		}
	}

	emptySum, err := database.GetLibrarySummary(ctx)
	if err != nil {
		t.Fatalf("GetLibrarySummary(empty) error = %v", err)
	}
	if emptySum.Totals.ByCategory == nil || len(emptySum.Totals.ByCategory) != 0 {
		t.Fatalf("expected non-nil empty LibrarySummary.Totals.ByCategory, got %#v", emptySum.Totals.ByCategory)
	}

	now := time.Now().In(time.Local)
	todayNoon := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, time.Local).Unix()
	seed := []*HistoryItem{
		{Ts: todayNoon, MediaType: "jav", Action: "ingested", OriginalName: "SSIS-001.mp4"},
		{Ts: todayNoon + 1, MediaType: "cn", Action: "ingested", OriginalName: "cn.mp4"},
		{Ts: todayNoon + 2, MediaType: "western", Action: "ingested", OriginalName: "Brazzers.mp4"},
		{Ts: todayNoon + 3, MediaType: "western", Action: "ingested", OriginalName: "Vixen.mp4"},
		{Ts: todayNoon + 4, MediaType: "kr", Action: "ingested", OriginalName: "BJ.mp4"},
		{Ts: todayNoon + 5, MediaType: "anime", Action: "ingested", OriginalName: "ova.mp4"},
		{Ts: todayNoon + 6, MediaType: "custom-doc", Action: "ingested", OriginalName: "doc.mp4"},
		{Ts: todayNoon + 7, DryRun: true, MediaType: "western", Action: "ingested", OriginalName: "dry.mp4"},
	}
	for _, it := range seed {
		if err := database.InsertHistory(ctx, it); err != nil {
			t.Fatalf("InsertHistory(%s) error = %v", it.OriginalName, err)
		}
	}

	stats, err := database.GetDashboardStats(ctx)
	if err != nil {
		t.Fatalf("GetDashboardStats error = %v", err)
	}
	if stats.Totals.TotalIngested != 7 || stats.Totals.JavIngested != 1 || stats.Totals.CnIngested != 1 {
		t.Fatalf("unexpected Totals: %+v", stats.Totals)
	}
	wantCats := map[string]int{
		"jav":        1,
		"cn":         1,
		"western":    2,
		"kr":         1,
		"anime":      1,
		"custom-doc": 1,
	}
	for k, want := range wantCats {
		if stats.Totals.ByCategory[k] != want {
			t.Fatalf("Totals.ByCategory[%q] = %d, want %d (all=%+v)", k, stats.Totals.ByCategory[k], want, stats.Totals.ByCategory)
		}
	}

	todayStr := time.Unix(todayNoon, 0).In(time.Local).Format("2006-01-02")
	var foundToday *DailyStat
	for i := range stats.Daily14d {
		if stats.Daily14d[i].Date == todayStr {
			foundToday = &stats.Daily14d[i]
			break
		}
	}
	if foundToday == nil {
		t.Fatalf("missing today %s in Daily14d", todayStr)
	}
	if foundToday.Jav != 1 || foundToday.Cn != 1 || foundToday.ByCategory["western"] != 2 || foundToday.ByCategory["kr"] != 1 || foundToday.ByCategory["anime"] != 1 || foundToday.ByCategory["custom-doc"] != 1 {
		t.Fatalf("unexpected today DailyStat: %+v", *foundToday)
	}

	sum, err := database.GetLibrarySummary(ctx)
	if err != nil {
		t.Fatalf("GetLibrarySummary error = %v", err)
	}
	for k, want := range wantCats {
		if sum.Totals.ByCategory[k] != want {
			t.Fatalf("LibrarySummary.Totals.ByCategory[%q] = %d, want %d", k, sum.Totals.ByCategory[k], want)
		}
	}

	// Verify StorageLedger dynamically includes buckets for all categories present in history.
	ledgerByKey := make(map[string]StorageBucket, len(sum.StorageLedger))
	ledgerCountSum := 0
	for _, b := range sum.StorageLedger {
		ledgerByKey[b.Key] = b
		ledgerCountSum += b.Count
	}
	if ledgerCountSum != 7 {
		t.Fatalf("StorageLedger total count = %d, want 7 (ledger=%+v)", ledgerCountSum, sum.StorageLedger)
	}
	for _, wantKey := range []string{"jav_hd", "cn_hd", "western_hd", "kr_hd", "anime_hd", "custom-doc_hd"} {
		if b, ok := ledgerByKey[wantKey]; !ok || b.Count == 0 {
			t.Fatalf("StorageLedger missing or zero bucket %q: %+v", wantKey, sum.StorageLedger)
		}
	}
}

func TestPragmaDSNPersistsAcrossReconnectionsAndStaleRunsCleanup(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatalf("Open(%q): %v", dir, err)
	}
	ctx := context.Background()

	// Force connection recycle in database/sql pool by dropping idle conns to 0 and issuing a query.
	database.sqlDB.SetMaxIdleConns(0)
	if _, err := database.sqlDB.ExecContext(ctx, `SELECT 1`); err != nil {
		t.Fatalf("SELECT 1: %v", err)
	}
	database.sqlDB.SetMaxIdleConns(1)

	var busyTimeout, foreignKeys int
	if err := database.sqlDB.QueryRowContext(ctx, `PRAGMA busy_timeout;`).Scan(&busyTimeout); err != nil {
		t.Fatalf("PRAGMA busy_timeout: %v", err)
	}
	if err := database.sqlDB.QueryRowContext(ctx, `PRAGMA foreign_keys;`).Scan(&foreignKeys); err != nil {
		t.Fatalf("PRAGMA foreign_keys: %v", err)
	}
	if busyTimeout != 5000 || foreignKeys != 1 {
		t.Fatalf("reconnected pragmas = (busy_timeout=%d, foreign_keys=%d), want (5000, 1)", busyTimeout, foreignKeys)
	}

	// Seed a zombie 'running' run and a 'completed' run, close DB, and reopen to verify crash recovery.
	staleRun := &RunRecord{Mode: "live", Trigger: "scheduler", Status: "running", StartedAt: 1700000000}
	if err := database.CreateRun(ctx, staleRun); err != nil {
		t.Fatalf("CreateRun(stale): %v", err)
	}
	doneRun := &RunRecord{Mode: "live", Trigger: "manual", Status: "completed", StartedAt: 1700000010, FinishedAt: 1700000020}
	if err := database.CreateRun(ctx, doneRun); err != nil {
		t.Fatalf("CreateRun(done): %v", err)
	}
	if err := database.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	defer reopened.Close()

	gotStale, err := reopened.GetRun(ctx, staleRun.ID)
	if err != nil {
		t.Fatalf("GetRun(stale): %v", err)
	}
	if gotStale.Status != "failed" || gotStale.ErrorMsg != "进程重启，未完成任务已中止" || gotStale.FinishedAt <= 0 {
		t.Fatalf("expected stale running run aborted on Open, got %+v", gotStale)
	}
	gotDone, err := reopened.GetRun(ctx, doneRun.ID)
	if err != nil || gotDone.Status != "completed" || gotDone.FinishedAt != 1700000020 {
		t.Fatalf("completed run unexpectedly modified: %+v err=%v", gotDone, err)
	}
}

func TestUpsertReviewItemResetsManualFieldsAfterTerminalStatus(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	// 1. Insert, manually edit, and approve an item at a reusable CD2 folder path.
	first := &ReviewItem{
		SourceKey:      "cd2:mixed:/inbox/temp_folder",
		SourceDir:      "/inbox",
		SourceID:       "/inbox/temp_folder",
		SourceName:     "temp_folder",
		IsDir:          true,
		RouteHint:      "mixed",
		DetectedType:   "jav",
		DetectedNumber: "OLD-001",
		Status:         "pending",
	}
	if err := database.UpsertReviewItem(ctx, first); err != nil {
		t.Fatalf("UpsertReviewItem(first): %v", err)
	}
	if err := database.UpdateReviewItemScrape(ctx, first.ID, ReviewScrapeUpdate{
		ManualNumber: "SSIS-999",
		ManualType:   "jav",
		ManualTitle:  "旧片手工标题",
	}); err != nil {
		t.Fatalf("UpdateReviewItemScrape: %v", err)
	}
	if err := database.UpdateReviewItemStatus(ctx, first.ID, "approved"); err != nil {
		t.Fatalf("UpdateReviewItemStatus(approved): %v", err)
	}

	// 2. New movie arrives at the exact same path -> pending upsert with empty manual_* MUST clear old manual edits!
	second := &ReviewItem{
		SourceKey:    "cd2:mixed:/inbox/temp_folder",
		SourceDir:    "/inbox",
		SourceID:     "/inbox/temp_folder",
		SourceName:   "temp_folder",
		IsDir:        true,
		RouteHint:    "mixed",
		DetectedType: "cn",
		Status:       "pending",
	}
	if err := database.UpsertReviewItem(ctx, second); err != nil {
		t.Fatalf("UpsertReviewItem(second): %v", err)
	}
	if second.Status != "pending" || second.ManualNumber != "" || second.ManualType != "" || second.ManualTitle != "" {
		t.Fatalf("stale manual_* leaked from approved item into new pending item: %+v", second)
	}

	fetched, err := database.GetReviewItem(ctx, second.ID)
	if err != nil {
		t.Fatalf("GetReviewItem: %v", err)
	}
	if fetched.ManualNumber != "" || fetched.ManualType != "" || fetched.ManualTitle != "" {
		t.Fatalf("persisted row still contains stale manual_*: %+v", fetched)
	}
}

func TestListIngestedByMediaTypesUnboundedAndQueryLogsForRun(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	now := time.Now().Unix()

	for _, mt := range []string{"cn", "kr", "anime", "custom_clean", "jav", "western"} {
		if err := database.InsertHistory(ctx, &HistoryItem{
			RunID: 1, Ts: now, MediaType: mt, Action: "ingested", OriginalName: mt + ".mp4",
		}); err != nil {
			t.Fatalf("InsertHistory(%s): %v", mt, err)
		}
	}

	cleanRows, err := database.ListIngestedByMediaTypes(ctx, []string{"cn", "kr", "anime", "custom_clean"}, 0)
	if err != nil {
		t.Fatalf("ListIngestedByMediaTypes: %v", err)
	}
	if len(cleanRows) != 4 {
		t.Fatalf("expected 4 clean-category rows, got %d: %+v", len(cleanRows), cleanRows)
	}

	// Logs filtering by RunID
	_ = database.InsertLog(ctx, &LogEntry{Ts: now, Level: "INFO", Module: "engine", RunID: 11, Message: "msg-r11"})
	_ = database.InsertLog(ctx, &LogEntry{Ts: now + 1, Level: "ERROR", Module: "engine", RunID: 22, Message: "msg-r22"})
	r11Logs, err := database.QueryLogsForRun(ctx, 50, "", "", 11)
	if err != nil || len(r11Logs) != 1 || r11Logs[0].Message != "msg-r11" {
		t.Fatalf("QueryLogsForRun(11) = %+v, err=%v", r11Logs, err)
	}
}

func TestReplaceFromFileCanceledContextNeverClosesDB(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	if err := database.SetKV(ctx, "k", "before"); err != nil {
		t.Fatalf("SetKV: %v", err)
	}
	snap, err := database.CreateBackup(ctx, "snap")
	if err != nil {
		t.Fatalf("CreateBackup: %v", err)
	}
	snapPath, err := database.BackupFilePath(snap.Name)
	if err != nil {
		t.Fatalf("BackupFilePath: %v", err)
	}
	if err := database.SetKV(ctx, "k", "after"); err != nil {
		t.Fatalf("SetKV(after): %v", err)
	}

	// Calling ReplaceFromFile with an already-canceled context fails cleanly without closing the active DB.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_ = database.ReplaceFromFile(canceledCtx, snapPath)

	val, ok, err := database.GetKV(ctx, "k")
	if err != nil || !ok || val != "after" {
		t.Fatalf("active DB unusable or corrupted after canceled ReplaceFromFile: (%q, %v, %v)", val, ok, err)
	}
}

func TestReviewItemProtectedFilesJSONHydration(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	// 1. Legacy review item without plan_id: ProtectedFilesJSON stays "" and is omitted from JSON.
	legacy := &ReviewItem{
		SourceKey:  "cd2:mixed:/inbox/legacy",
		SourceDir:  "/inbox",
		SourceID:   "/inbox/legacy",
		SourceName: "legacy",
		IsDir:      true,
		RouteHint:  "mixed",
		Status:     "pending",
	}
	if err := database.UpsertReviewItem(ctx, legacy); err != nil {
		t.Fatalf("UpsertReviewItem(legacy): %v", err)
	}
	gotLegacy, err := database.GetReviewItem(ctx, legacy.ID)
	if err != nil {
		t.Fatalf("GetReviewItem(legacy): %v", err)
	}
	if gotLegacy.ProtectedFilesJSON != "" {
		t.Fatalf("legacy ProtectedFilesJSON = %q, want empty", gotLegacy.ProtectedFilesJSON)
	}
	rawLegacy, err := json.Marshal(gotLegacy)
	if err != nil {
		t.Fatalf("json.Marshal(legacy): %v", err)
	}
	if strings.Contains(string(rawLegacy), "protected_files_json") {
		t.Fatalf("expected protected_files_json omitted when empty, got %s", rawLegacy)
	}

	// 2. Plan snapshot exists with 0 protected files (key omitted in plan_json): returns explicit "[]".
	cleanItem := &ReviewItem{
		SourceKey:  "cd2:cn:/inbox/clean",
		SourceDir:  "/inbox",
		SourceID:   "/inbox/clean",
		SourceName: "clean",
		IsDir:      true,
		RouteHint:  "cn",
		Status:     "pending",
	}
	if err := database.UpsertReviewItem(ctx, cleanItem); err != nil {
		t.Fatalf("UpsertReviewItem(clean): %v", err)
	}
	cleanPlan := &OrganizePlanRecord{
		ReviewID:     cleanItem.ID,
		SourceKey:    cleanItem.SourceKey,
		CategoryID:   "cn",
		OrganizeMode: "move",
		Status:       "planned",
		PlanJSON:     `{"backend":"cd2","source_id":"/inbox/clean","moves":[{"source":{"id":"v1","name":"01.mp4","is_dir":false,"size":100,"mtime":1},"target_name":"clean 01.mp4"}]}`,
	}
	if err := database.SaveOrganizePlan(ctx, cleanPlan); err != nil {
		t.Fatalf("SaveOrganizePlan(clean): %v", err)
	}
	gotClean, err := database.GetReviewItem(ctx, cleanItem.ID)
	if err != nil {
		t.Fatalf("GetReviewItem(clean): %v", err)
	}
	if gotClean.ProtectedFilesJSON != "[]" {
		t.Fatalf("clean ProtectedFilesJSON = %q, want %q", gotClean.ProtectedFilesJSON, "[]")
	}
	rawClean, err := json.Marshal(gotClean)
	if err != nil {
		t.Fatalf("json.Marshal(clean): %v", err)
	}
	if !strings.Contains(string(rawClean), `"protected_files_json":"[]"`) {
		t.Fatalf("expected explicit [] in JSON for clean snapshot, got %s", rawClean)
	}

	// 3. Plan snapshot exists with non-empty protected_files: returns exact entries across all query paths.
	protItem := &ReviewItem{
		SourceKey:  "cd2:cn:/inbox/protected",
		SourceDir:  "/inbox",
		SourceID:   "/inbox/protected",
		SourceName: "protected",
		IsDir:      true,
		RouteHint:  "cn",
		Status:     "pending",
	}
	if err := database.UpsertReviewItem(ctx, protItem); err != nil {
		t.Fatalf("UpsertReviewItem(protected): %v", err)
	}
	protPlan := &OrganizePlanRecord{
		ReviewID:     protItem.ID,
		SourceKey:    protItem.SourceKey,
		CategoryID:   "cn",
		OrganizeMode: "move",
		Status:       "draft",
		PlanJSON:     `{"backend":"cd2","source_id":"/inbox/protected","protected_files":[{"id":"p1","name":"489155.com@companion.mp4","is_dir":false,"size":794000000,"mtime":1700000000}]}`,
	}
	if err := database.SaveOrganizePlan(ctx, protPlan); err != nil {
		t.Fatalf("SaveOrganizePlan(protected): %v", err)
	}

	checkProtected := func(label string, item *ReviewItem) {
		t.Helper()
		var parsed []struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			IsDir bool   `json:"is_dir"`
			Size  int64  `json:"size"`
			Mtime int64  `json:"mtime"`
		}
		if err := json.Unmarshal([]byte(item.ProtectedFilesJSON), &parsed); err != nil {
			t.Fatalf("%s: unmarshal ProtectedFilesJSON (%q) err = %v", label, item.ProtectedFilesJSON, err)
		}
		if len(parsed) != 1 || parsed[0].ID != "p1" || parsed[0].Name != "489155.com@companion.mp4" || parsed[0].Size != 794000000 || parsed[0].Mtime != 1700000000 || parsed[0].IsDir {
			t.Fatalf("%s: unexpected parsed protected_files = %+v", label, parsed)
		}
	}

	byID, err := database.GetReviewItem(ctx, protItem.ID)
	if err != nil {
		t.Fatalf("GetReviewItem(protected): %v", err)
	}
	checkProtected("GetReviewItem", byID)

	byKey, err := database.GetReviewItemBySourceKey(ctx, protItem.SourceKey)
	if err != nil {
		t.Fatalf("GetReviewItemBySourceKey(protected): %v", err)
	}
	checkProtected("GetReviewItemBySourceKey", byKey)

	bySource, err := database.FindPendingReviewBySource(ctx, "cd2", protItem.SourceKey, protItem.SourceID)
	if err != nil || bySource == nil {
		t.Fatalf("FindPendingReviewBySource(protected): item=%v err=%v", bySource, err)
	}
	checkProtected("FindPendingReviewBySource", bySource)

	listed, err := database.ListReviewItems(ctx, "pending")
	if err != nil {
		t.Fatalf("ListReviewItems(pending): %v", err)
	}
	foundProt, foundClean, foundLegacy := false, false, false
	for i := range listed {
		switch listed[i].ID {
		case protItem.ID:
			checkProtected("ListReviewItems(protected)", &listed[i])
			foundProt = true
		case cleanItem.ID:
			if listed[i].ProtectedFilesJSON != "[]" {
				t.Fatalf("ListReviewItems(clean) ProtectedFilesJSON = %q, want []", listed[i].ProtectedFilesJSON)
			}
			foundClean = true
		case legacy.ID:
			if listed[i].ProtectedFilesJSON != "" {
				t.Fatalf("ListReviewItems(legacy) ProtectedFilesJSON = %q, want empty", listed[i].ProtectedFilesJSON)
			}
			foundLegacy = true
		}
	}
	if !foundProt || !foundClean || !foundLegacy {
		t.Fatalf("missing items in ListReviewItems: prot=%v clean=%v legacy=%v", foundProt, foundClean, foundLegacy)
	}
}

func TestLocalNormalizeDBSourceIDNonTerminalStatusesAndAtomicScrapeUpdate(t *testing.T) {
	ctx := context.Background()
	database, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer database.Close()

	// 1. normalizeDBSourceID treats local backend identically to path-based cd2.
	if got := normalizeDBSourceID("local", `inbox\jav\SSIS-001/`, ""); got != "/inbox/jav/SSIS-001" {
		t.Fatalf("normalizeDBSourceID(local) = %q, want /inbox/jav/SSIS-001", got)
	}
	if got := normalizeDBSourceID("115", "123456789", ""); got != "123456789" {
		t.Fatalf("normalizeDBSourceID(115) = %q, want 123456789", got)
	}

	// Upsert physical duplicates on local backend with mixed vs specific route and trailing slash must deduplicate.
	localMixed := &ReviewItem{
		SourceKey:  "local:mixed:/inbox/jav/SSIS-001",
		SourceDir:  "/inbox/jav",
		SourceID:   `inbox\jav\SSIS-001/`,
		SourceName: "SSIS-001",
		IsDir:      true,
		RouteHint:  "mixed",
		Status:     "pending",
	}
	if err := database.UpsertReviewItem(ctx, localMixed); err != nil {
		t.Fatalf("UpsertReviewItem(localMixed): %v", err)
	}
	localJav := &ReviewItem{
		SourceKey:  "local:jav:/inbox/jav/SSIS-001",
		SourceDir:  "/inbox/jav",
		SourceID:   "/inbox/jav/SSIS-001",
		SourceName: "SSIS-001",
		IsDir:      true,
		RouteHint:  "jav",
		Status:     "edited",
	}
	if err := database.UpsertReviewItem(ctx, localJav); err != nil {
		t.Fatalf("UpsertReviewItem(localJav): %v", err)
	}
	if localJav.ID != localMixed.ID {
		t.Fatalf("expected local duplicate routes to merge into single row, got %d vs %d", localJav.ID, localMixed.ID)
	}

	// 2. Non-terminal statuses (matched, needs_review, edited) behave consistently across all queries.
	matchedItem := &ReviewItem{
		SourceKey:  "local:jav:/inbox/jav/SSIS-002",
		SourceDir:  "/inbox/jav",
		SourceID:   "/inbox/jav/SSIS-002",
		SourceName: "SSIS-002",
		IsDir:      true,
		RouteHint:  "jav",
		Status:     "matched",
	}
	needsItem := &ReviewItem{
		SourceKey:  "local:cn:/inbox/cn/Work-003",
		SourceDir:  "/inbox/cn",
		SourceID:   "/inbox/cn/Work-003",
		SourceName: "Work-003",
		IsDir:      true,
		RouteHint:  "cn",
		Status:     "needs_review",
	}
	dismissedItem := &ReviewItem{
		SourceKey:  "local:cn:/inbox/cn/Ignored-004",
		SourceDir:  "/inbox/cn",
		SourceID:   "/inbox/cn/Ignored-004",
		SourceName: "Ignored-004",
		IsDir:      true,
		RouteHint:  "cn",
		Status:     "dismissed",
	}
	for _, it := range []*ReviewItem{matchedItem, needsItem, dismissedItem} {
		if err := database.UpsertReviewItem(ctx, it); err != nil {
			t.Fatalf("UpsertReviewItem(%s): %v", it.SourceKey, err)
		}
	}

	// SaveOrganizePlan binds to edited / matched / needs_review rows without failing.
	pEdited := &OrganizePlanRecord{
		SourceKey:    localJav.SourceKey,
		CategoryID:   "jav",
		OrganizeMode: "move",
		Status:       "planned",
		SourcePath:   "/inbox/jav/SSIS-001",
		TargetDir:    "/lib/jav/SSIS-001",
		PlanJSON:     `{"explicit_category_id":"jav"}`,
		ReviewID:     localJav.ID,
	}
	if err := database.SaveOrganizePlan(ctx, pEdited); err != nil {
		t.Fatalf("SaveOrganizePlan(edited): %v", err)
	}
	if pEdited.ID <= 0 {
		t.Fatalf("expected positive plan ID")
	}

	pendingList, err := database.ListReviewItems(ctx, "pending")
	if err != nil {
		t.Fatalf("ListReviewItems(pending): %v", err)
	}
	if len(pendingList) != 3 {
		t.Fatalf("ListReviewItems(pending) returned %d items, want 3 (edited+matched+needs_review, excluding dismissed)", len(pendingList))
	}

	stats, err := database.GetDashboardStats(ctx)
	if err != nil {
		t.Fatalf("GetDashboardStats: %v", err)
	}
	if stats.Totals.PendingReview != 3 {
		t.Fatalf("GetDashboardStats.PendingReview = %d, want 3", stats.Totals.PendingReview)
	}

	reservations, err := database.ListPendingReviewReservations(ctx, "local", true)
	if err != nil {
		t.Fatalf("ListPendingReviewReservations: %v", err)
	}
	if len(reservations) != 3 {
		t.Fatalf("ListPendingReviewReservations = %d, want 3", len(reservations))
	}
	sources, err := database.PendingReviewSources(ctx, "local", true)
	if err != nil {
		t.Fatalf("PendingReviewSources: %v", err)
	}
	if sources["/inbox/jav/SSIS-001"] != pEdited.ID {
		t.Fatalf("PendingReviewSources missing edited item: %+v", sources)
	}

	// 3. UpdateReviewItemScrapeWithPlan atomically updates scrape + plan_id, and rolls back cleanly on failure.
	nextPlan := &OrganizePlanRecord{
		SourceKey:    localJav.SourceKey,
		CategoryID:   "jav",
		OrganizeMode: "move",
		Status:       "planned",
		SourcePath:   "/inbox/jav/SSIS-001",
		TargetDir:    "/lib/jav/SSIS-001-v2",
		PlanJSON:     `{"explicit_category_id":"jav","v":2}`,
		ReviewID:     localJav.ID,
	}
	if err := database.UpdateReviewItemScrapeWithPlan(ctx, localJav.ID, ReviewScrapeUpdate{
		ManualNumber:     "SSIS-001",
		ManualType:       "jav",
		PreviewTargetDir: "/lib/jav/SSIS-001-v2",
	}, nextPlan); err != nil {
		t.Fatalf("UpdateReviewItemScrapeWithPlan: %v", err)
	}
	reloaded, err := database.GetReviewItem(ctx, localJav.ID)
	if err != nil || reloaded.PlanID != nextPlan.ID || reloaded.PreviewTargetDir != "/lib/jav/SSIS-001-v2" {
		t.Fatalf("unexpected reloaded item after atomic update: %+v err=%v", reloaded, err)
	}

	// Failing atomic update (wrong source_key) MUST roll back without zeroing existing plan_id or inserting orphan plan.
	badPlan := &OrganizePlanRecord{
		SourceKey:    "local:jav:/inbox/jav/WRONG",
		CategoryID:   "jav",
		OrganizeMode: "move",
		Status:       "planned",
		PlanJSON:     `{}`,
	}
	if err := database.UpdateReviewItemScrapeWithPlan(ctx, localJav.ID, ReviewScrapeUpdate{
		ManualNumber: "BAD-999",
	}, badPlan); err == nil {
		t.Fatal("expected error when UpdateReviewItemScrapeWithPlan source_key mismatches")
	}
	afterFail, err := database.GetReviewItem(ctx, localJav.ID)
	if err != nil || afterFail.PlanID != nextPlan.ID || afterFail.ManualNumber != "SSIS-001" {
		t.Fatalf("failed UpdateReviewItemScrapeWithPlan corrupted existing review/plan_id: %+v err=%v", afterFail, err)
	}
}

func TestAddLogSinkAndLockFreedom(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	// Nil sink must be safely ignored.
	database.AddLogSink(nil)

	var (
		mu         sync.Mutex
		gotSink1   []LogEntry
		gotSink2   []LogEntry
		connMuFree bool
	)

	database.AddLogSink(func(e LogEntry) {
		// Verify connMu has been released before invoking sinks by acquiring an exclusive write lock.
		if database.connMu.TryLock() {
			database.connMu.Unlock()
			mu.Lock()
			connMuFree = true
			mu.Unlock()
		}
		// Mutate local copy to verify isolation across sinks and caller.
		orig := e
		e.Message = "mutated-by-sink-1"
		mu.Lock()
		gotSink1 = append(gotSink1, orig)
		mu.Unlock()
	})

	database.AddLogSink(func(e LogEntry) {
		// Sinks must be able to read DB safely without deadlocking.
		if _, err := database.QueryLogsByFilter(ctx, LogFilter{Limit: 1}); err != nil {
			t.Errorf("QueryLogsByFilter inside sink failed: %v", err)
		}
		mu.Lock()
		gotSink2 = append(gotSink2, e)
		mu.Unlock()
	})

	// Failed InsertLog (nil entry) must NOT trigger sinks.
	if err := database.InsertLog(ctx, nil); err == nil {
		t.Fatal("expected error for nil LogEntry")
	}

	// Single-threaded InsertLog deterministically proves connMu is released before sinks run.
	first := &LogEntry{Level: "INFO", Module: "strm", RunID: 9, Message: "sync-first"}
	if err := database.InsertLog(ctx, first); err != nil {
		t.Fatalf("InsertLog(first) failed: %v", err)
	}
	mu.Lock()
	wasFree := connMuFree
	mu.Unlock()
	if !wasFree {
		t.Fatal("expected connMu to be released before log sinks are invoked")
	}

	// Concurrent inserts + concurrent AddLogSink must be race-free.
	var wg sync.WaitGroup
	const workers = 4
	const perWorker = 10
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				if i == 3 {
					database.AddLogSink(func(LogEntry) {})
				}
				entry := &LogEntry{
					Level:   "INFO",
					Module:  "strm",
					RunID:   int64(workerID + 1),
					Message: fmt.Sprintf("w%d-msg-%d", workerID, i),
				}
				if err := database.InsertLog(ctx, entry); err != nil {
					t.Errorf("InsertLog failed: %v", err)
				}
				if entry.ID <= 0 || entry.Message != fmt.Sprintf("w%d-msg-%d", workerID, i) {
					t.Errorf("unexpected caller entry after InsertLog: %+v", entry)
				}
			}
		}(w)
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	wantTotal := 1 + workers*perWorker
	if len(gotSink1) != wantTotal || len(gotSink2) != wantTotal {
		t.Fatalf("sink counts = (%d, %d), want %d", len(gotSink1), len(gotSink2), wantTotal)
	}
	for i, e := range gotSink2 {
		if e.ID <= 0 || e.Ts <= 0 || e.Module != "strm" || e.Message == "mutated-by-sink-1" {
			t.Fatalf("sink2[%d] unexpected entry: %+v", i, e)
		}
	}
}

func TestQueryLogsByFilterBeforeIDAndModule(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	seed := []LogEntry{
		{Ts: 100, Level: "INFO", Module: "engine", RunID: 1, Message: "m1"},
		{Ts: 101, Level: "INFO", Module: "strm", RunID: 0, Message: "m2"},
		{Ts: 102, Level: "WARN", Module: "STRM", RunID: 0, Message: "m3"},
		{Ts: 103, Level: "ERROR", Module: "api", RunID: 0, Message: "m4"},
		{Ts: 104, Level: "INFO", Module: "strm", RunID: 0, Message: "m5"},
		{Ts: 105, Level: "INFO", Module: "cover", RunID: 2, Message: "m6"},
		{Ts: 106, Level: "ERROR", Module: "strm", RunID: 0, Message: "m7"},
	}
	ids := make([]int64, len(seed))
	for i := range seed {
		entry := seed[i]
		if err := database.InsertLog(ctx, &entry); err != nil {
			t.Fatalf("InsertLog(%d): %v", i, err)
		}
		ids[i] = entry.ID
	}

	// 1. Module filter is case-insensitive.
	strmLogs, err := database.QueryLogsByFilter(ctx, LogFilter{Module: "StRm", Limit: 20})
	if err != nil {
		t.Fatalf("QueryLogsByFilter(strm): %v", err)
	}
	if len(strmLogs) != 4 {
		t.Fatalf("strm logs len = %d, want 4: %+v", len(strmLogs), strmLogs)
	}
	if strmLogs[0].Message != "m7" || strmLogs[1].Message != "m5" || strmLogs[2].Message != "m3" || strmLogs[3].Message != "m2" {
		t.Fatalf("unexpected strm order: %+v", strmLogs)
	}

	// 2. Module "all" / "ALL" / "" returns all modules.
	for _, mod := range []string{"", "all", "ALL"} {
		all, err := database.QueryLogsByFilter(ctx, LogFilter{Module: mod, Limit: 20})
		if err != nil {
			t.Fatalf("QueryLogsByFilter(%q): %v", mod, err)
		}
		if len(all) != len(seed) {
			t.Fatalf("Module=%q returned %d logs, want %d", mod, len(all), len(seed))
		}
	}

	// 3. BeforeID pagination walks strictly backward without overlap.
	page1, err := database.QueryLogsByFilter(ctx, LogFilter{Limit: 3})
	if err != nil || len(page1) != 3 {
		t.Fatalf("page1 len=%d err=%v", len(page1), err)
	}
	page2, err := database.QueryLogsByFilter(ctx, LogFilter{Limit: 3, BeforeID: page1[len(page1)-1].ID})
	if err != nil || len(page2) != 3 {
		t.Fatalf("page2 len=%d err=%v", len(page2), err)
	}
	page3, err := database.QueryLogsByFilter(ctx, LogFilter{Limit: 3, BeforeID: page2[len(page2)-1].ID})
	if err != nil || len(page3) != 1 {
		t.Fatalf("page3 len=%d err=%v", len(page3), err)
	}
	if page1[0].ID != ids[6] || page2[0].ID != ids[3] || page3[0].ID != ids[0] {
		t.Fatalf("unexpected pagination IDs: p1=%v p2=%v p3=%v", page1, page2, page3)
	}

	// 4. Combined BeforeID + Module + Level.
	combo, err := database.QueryLogsByFilter(ctx, LogFilter{
		Module:   "strm",
		Level:    "warn",
		BeforeID: ids[4], // strictly before m5 -> only m3 (WARN) matches
		Limit:    10,
	})
	if err != nil {
		t.Fatalf("combo query err=%v", err)
	}
	if len(combo) != 1 || combo[0].Message != "m3" {
		t.Fatalf("unexpected combo result: %+v", combo)
	}
}

func TestReviewManualTargetDirMigrationAndUpsert(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "kurakeep.db")

	// 1. Seed a legacy review_queue table WITHOUT manual_target_dir / manual_target_dir_mode and verify auto-migration.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	_, err = rawDB.Exec(`
		CREATE TABLE review_queue (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			source_key TEXT UNIQUE NOT NULL,
			source_dir TEXT NOT NULL DEFAULT '',
			source_id TEXT NOT NULL DEFAULT '',
			source_name TEXT NOT NULL DEFAULT '',
			is_dir INTEGER NOT NULL DEFAULT 0,
			route_hint TEXT NOT NULL DEFAULT '',
			files_json TEXT NOT NULL DEFAULT '[]',
			detected_type TEXT NOT NULL DEFAULT '',
			detected_number TEXT NOT NULL DEFAULT '',
			jav_suffix TEXT NOT NULL DEFAULT '',
			reason TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'pending',
			manual_number TEXT NOT NULL DEFAULT '',
			manual_type TEXT NOT NULL DEFAULT '',
			scraped_json TEXT NOT NULL DEFAULT '{}',
			preview_target_dir TEXT NOT NULL DEFAULT '',
			preview_files_json TEXT NOT NULL DEFAULT '[]',
			deleted_files_json TEXT NOT NULL DEFAULT '[]',
			created_at INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0
		);
		INSERT INTO review_queue (source_key, source_id, source_name, status)
		VALUES ('cd2:cn:/inbox/legacy.mp4', '/inbox/legacy.mp4', 'legacy.mp4', 'pending');
	`)
	_ = rawDB.Close()
	if err != nil {
		t.Fatalf("seed legacy review_queue: %v", err)
	}

	database, err := Open(tmpDir)
	if err != nil {
		t.Fatalf("Open migrated db: %v", err)
	}
	defer database.Close()

	legacy, err := database.GetReviewItemBySourceKey(ctx, "cd2:cn:/inbox/legacy.mp4")
	if err != nil {
		t.Fatalf("GetReviewItemBySourceKey(legacy): %v", err)
	}
	if legacy.ManualTargetDir != "" || legacy.ManualTargetDirMode != "" {
		t.Fatalf("migrated defaults = (%q, %q), want empty", legacy.ManualTargetDir, legacy.ManualTargetDirMode)
	}

	// 2. Upsert sets ManualTargetDir/Mode; subsequent upsert with empty fields preserves them.
	item := &ReviewItem{
		SourceKey:           "cd2:cn:/inbox/sample.mp4",
		SourceDir:           "/inbox",
		SourceID:            "/inbox/sample.mp4",
		SourceName:          "sample.mp4",
		RouteHint:           "cn",
		Status:              "pending",
		ManualTargetDir:     "/custom/DirA",
		ManualTargetDirMode: "direct",
	}
	if err := database.UpsertReviewItem(ctx, item); err != nil {
		t.Fatalf("UpsertReviewItem #1: %v", err)
	}
	if item.ManualTargetDir != "/custom/DirA" || item.ManualTargetDirMode != "direct" {
		t.Fatalf("after upsert #1 = (%q, %q), want (/custom/DirA, direct)", item.ManualTargetDir, item.ManualTargetDirMode)
	}

	rescan := &ReviewItem{
		SourceKey:  "cd2:cn:/inbox/sample.mp4",
		SourceDir:  "/inbox",
		SourceID:   "/inbox/sample.mp4",
		SourceName: "sample.mp4",
		RouteHint:  "cn",
		Status:     "pending",
	}
	if err := database.UpsertReviewItem(ctx, rescan); err != nil {
		t.Fatalf("UpsertReviewItem #2: %v", err)
	}
	if rescan.ManualTargetDir != "/custom/DirA" || rescan.ManualTargetDirMode != "direct" {
		t.Fatalf("rescan should preserve manual target, got (%q, %q)", rescan.ManualTargetDir, rescan.ManualTargetDirMode)
	}

	// 3. UpdateReviewItemScrape can overwrite and explicitly clear ManualTargetDir/Mode.
	if err := database.UpdateReviewItemScrape(ctx, item.ID, ReviewScrapeUpdate{
		ManualType:          "cn",
		ManualTargetDir:     "/custom/DirB",
		ManualTargetDirMode: "nested",
	}); err != nil {
		t.Fatalf("UpdateReviewItemScrape(set): %v", err)
	}
	got, err := database.GetReviewItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetReviewItem: %v", err)
	}
	if got.ManualTargetDir != "/custom/DirB" || got.ManualTargetDirMode != "nested" {
		t.Fatalf("after scrape update = (%q, %q), want (/custom/DirB, nested)", got.ManualTargetDir, got.ManualTargetDirMode)
	}

	if err := database.UpdateReviewItemScrape(ctx, item.ID, ReviewScrapeUpdate{
		ManualType:          "cn",
		ManualTargetDir:     "",
		ManualTargetDirMode: "",
	}); err != nil {
		t.Fatalf("UpdateReviewItemScrape(clear): %v", err)
	}
	gotCleared, err := database.GetReviewItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetReviewItem(cleared): %v", err)
	}
	if gotCleared.ManualTargetDir != "" || gotCleared.ManualTargetDirMode != "" {
		t.Fatalf("after scrape clear = (%q, %q), want empty", gotCleared.ManualTargetDir, gotCleared.ManualTargetDirMode)
	}

	// 4. Terminal reset: set manual target, mark approved, then re-upsert as pending -> must reset to empty.
	if err := database.UpdateReviewItemScrape(ctx, item.ID, ReviewScrapeUpdate{
		ManualType:          "cn",
		ManualTargetDir:     "/custom/DirC",
		ManualTargetDirMode: "direct",
	}); err != nil {
		t.Fatalf("UpdateReviewItemScrape(re-set): %v", err)
	}
	if err := database.UpdateReviewItemStatus(ctx, item.ID, "approved"); err != nil {
		t.Fatalf("UpdateReviewItemStatus(approved): %v", err)
	}
	reopen := &ReviewItem{
		SourceKey:  "cd2:cn:/inbox/sample.mp4",
		SourceDir:  "/inbox",
		SourceID:   "/inbox/sample.mp4",
		SourceName: "sample.mp4",
		RouteHint:  "cn",
		Status:     "pending",
	}
	if err := database.UpsertReviewItem(ctx, reopen); err != nil {
		t.Fatalf("UpsertReviewItem(reopen): %v", err)
	}
	if reopen.ManualTargetDir != "" || reopen.ManualTargetDirMode != "" {
		t.Fatalf("reopening terminal review should clear manual target, got (%q, %q)", reopen.ManualTargetDir, reopen.ManualTargetDirMode)
	}
}
