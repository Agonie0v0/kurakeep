package db

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestMediaMetaMigrationUpdateAndFilters(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "kurakeep.db")

	// Simulate an existing database prior to user_rating / user_tags / emby_item_id columns.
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
		INSERT INTO history (run_id, ts, dry_run, media_type, action, original_name, jav_number)
		VALUES (1, 1700000000, 0, 'jav', 'ingested', 'SSIS-001.mp4', 'SSIS-001');
	`)
	_ = rawDB.Close()
	if err != nil {
		t.Fatalf("seed legacy table: %v", err)
	}

	database, err := Open(dir)
	if err != nil {
		t.Fatalf("Open(migrated): %v", err)
	}
	defer database.Close()

	ctx := context.Background()
	item, err := database.GetHistory(ctx, 1)
	if err != nil {
		t.Fatalf("GetHistory(1): %v", err)
	}
	if item.UserRating != 0 || len(item.UserTags) != 0 || item.UserTags == nil || item.EmbyItemID != "" {
		t.Fatalf("unexpected migrated defaults: %+v", item)
	}

	// Update rating only
	rating4 := 4
	updated, err := database.UpdateHistoryMeta(ctx, 1, &rating4, nil)
	if err != nil {
		t.Fatalf("UpdateHistoryMeta(rating): %v", err)
	}
	if updated.UserRating != 4 || len(updated.UserTags) != 0 {
		t.Fatalf("after rating update got %+v", updated)
	}

	// Update tags only (trim, dedup, omit empty) while preserving rating
	rawTags := []string{" 4K收藏 ", "", "中字", "4K收藏", "   ", "精选"}
	updated, err = database.UpdateHistoryMeta(ctx, 1, nil, &rawTags)
	if err != nil {
		t.Fatalf("UpdateHistoryMeta(tags): %v", err)
	}
	if updated.UserRating != 4 || !slices.Equal(updated.UserTags, []string{"4K收藏", "中字", "精选"}) {
		t.Fatalf("after tag update got %+v", updated)
	}

	// Clear rating to 0 and tags to empty slice
	rating0 := 0
	emptyTags := []string{}
	cleared, err := database.UpdateHistoryMeta(ctx, 1, &rating0, &emptyTags)
	if err != nil {
		t.Fatalf("UpdateHistoryMeta(clear): %v", err)
	}
	if cleared.UserRating != 0 || cleared.UserTags == nil || len(cleared.UserTags) != 0 {
		t.Fatalf("after clear got %+v", cleared)
	}
	// Restore rating4 and tags for downstream filter assertions
	if _, err := database.UpdateHistoryMeta(ctx, 1, &rating4, &rawTags); err != nil {
		t.Fatalf("UpdateHistoryMeta(restore): %v", err)
	}

	// Update EmbyItemID
	if err := database.UpdateHistoryEmbyItemID(ctx, 1, "  emby-item-42  "); err != nil {
		t.Fatalf("UpdateHistoryEmbyItemID: %v", err)
	}
	updated, err = database.GetHistory(ctx, 1)
	if err != nil || updated.EmbyItemID != "emby-item-42" {
		t.Fatalf("expected emby_item_id='emby-item-42', got %+v err=%v", updated, err)
	}

	// Validation & not-found errors
	for _, bad := range []int{-1, 6, 99} {
		b := bad
		if _, err := database.UpdateHistoryMeta(ctx, 1, &b, nil); !errors.Is(err, ErrInvalidRating) {
			t.Fatalf("UpdateHistoryMeta(rating=%d) err = %v, want ErrInvalidRating", bad, err)
		}
	}
	if _, err := database.UpdateHistoryMeta(ctx, 9999, &rating4, nil); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("UpdateHistoryMeta(missing) err = %v, want sql.ErrNoRows", err)
	}
	if err := database.UpdateHistoryEmbyItemID(ctx, 9999, "x"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("UpdateHistoryEmbyItemID(missing) err = %v, want sql.ErrNoRows", err)
	}

	// Insert second item with exact tag superset ("中文字幕") to verify exact JSON member matching
	now := time.Now().Unix()
	if err := database.InsertHistory(ctx, &HistoryItem{
		RunID: 2, Ts: now, MediaType: "jav", Action: "ingested",
		OriginalName: "IPX-002.mp4", JavNumber: "IPX-002",
		UserRating: 2, UserTags: []string{"中文字幕", "1080p%"},
	}); err != nil {
		t.Fatalf("InsertHistory(2): %v", err)
	}

	// MinRating filter
	r4Items, r4Total, err := database.QueryHistory(ctx, HistoryFilter{MinRating: 4})
	if err != nil || r4Total != 1 || r4Items[0].ID != 1 {
		t.Fatalf("MinRating=4 got total=%d items=%+v err=%v", r4Total, r4Items, err)
	}
	r2Items, r2Total, err := database.QueryHistory(ctx, HistoryFilter{MinRating: 2})
	if err != nil || r2Total != 2 || len(r2Items) != 2 {
		t.Fatalf("MinRating=2 got total=%d err=%v", r2Total, err)
	}

	// Tag exact JSON member filter ("中字" must match id=1, NOT id=2 "中文字幕")
	tagItems, tagTotal, err := database.QueryHistory(ctx, HistoryFilter{Tag: "中字"})
	if err != nil || tagTotal != 1 || tagItems[0].ID != 1 {
		t.Fatalf("Tag=中字 got total=%d items=%+v err=%v", tagTotal, tagItems, err)
	}
	tagWildcard, wildTotal, err := database.QueryHistory(ctx, HistoryFilter{Tag: "1080p%"})
	if err != nil || wildTotal != 1 || tagWildcard[0].JavNumber != "IPX-002" {
		t.Fatalf("Tag=1080p%% got total=%d items=%+v err=%v", wildTotal, tagWildcard, err)
	}
	if _, noMatchTotal, err := database.QueryHistory(ctx, HistoryFilter{Tag: "1080p"}); err != nil || noMatchTotal != 0 {
		t.Fatalf("Tag=1080p expected 0, got %d err=%v", noMatchTotal, err)
	}
}

func TestLibrarySummaryExtendedStatsLedgerAndTags(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	baseTs := int64(1700000100)

	seed := []*HistoryItem{
		{
			Ts: baseTs + 1, MediaType: "jav", Action: "ingested",
			OriginalName: "SSIS-001.mp4", JavNumber: "SSIS-001", JavProvider: "FANZA", JavID: "ssis001",
			JavActors: []string{"三上悠亚", "相泽南"}, QualityTier: "4K", FileSize: 8000,
			UserRating: 5, UserTags: []string{"收藏", "中字"},
		},
		{
			Ts: baseTs + 2, MediaType: "jav", Action: "ingested",
			OriginalName: "SSIS-002.mp4", JavNumber: "SSIS-002", JavProvider: "AVBASE", JavID: "ssis002",
			JavActors: []string{"三上悠亚"}, QualityTier: "1080p", FileSize: 4000,
			CoverFile: "h_2_poster.jpg", UserRating: 3, UserTags: []string{"收藏"},
		},
		{
			Ts: baseTs + 3, MediaType: "jav", Action: "ingested",
			OriginalName: "SSIS-003.mp4", JavNumber: "SSIS-003",
			JavActors: []string{"三上悠亚"}, QualityTier: "720p", FileSize: 2000,
			UserRating: 0, UserTags: []string{}, // unrated should not dilute avg_rating
		},
		{
			Ts: baseTs + 4, MediaType: "cn", Action: "ingested",
			OriginalName: "cn4k.mp4", QualityTier: "4K", FileSize: 6000,
			UserRating: 4, UserTags: []string{"国产精品"},
		},
		{
			Ts: baseTs + 5, MediaType: "cn", Action: "ingested",
			OriginalName: "cnsd.mp4", QualityTier: "", FileSize: 1000,
		},
		{
			// Dry-run and non-ingested must be excluded
			Ts: baseTs + 6, DryRun: true, MediaType: "jav", Action: "ingested",
			OriginalName: "dry.mp4", JavActors: []string{"三上悠亚"}, QualityTier: "4K", FileSize: 99999,
			UserRating: 1, UserTags: []string{"干跑标签"},
		},
	}
	for _, it := range seed {
		if err := database.InsertHistory(ctx, it); err != nil {
			t.Fatalf("InsertHistory(%s): %v", it.OriginalName, err)
		}
	}

	sum, err := database.GetLibrarySummary(ctx)
	if err != nil {
		t.Fatalf("GetLibrarySummary: %v", err)
	}

	if sum.TotalBytes != 21000 {
		t.Fatalf("TotalBytes = %d, want 21000", sum.TotalBytes)
	}

	// Non-overlapping StorageLedger: jav_4k, jav_hd, cn_4k, cn_hd
	if len(sum.StorageLedger) != 4 {
		t.Fatalf("StorageLedger len = %d, want 4: %+v", len(sum.StorageLedger), sum.StorageLedger)
	}
	byKey := map[string]StorageBucket{}
	for _, b := range sum.StorageLedger {
		byKey[b.Key] = b
	}
	if byKey["jav_4k"].Count != 1 || byKey["jav_4k"].TotalBytes != 8000 ||
		byKey["jav_hd"].Count != 2 || byKey["jav_hd"].TotalBytes != 6000 ||
		byKey["cn_4k"].Count != 1 || byKey["cn_4k"].TotalBytes != 6000 ||
		byKey["cn_hd"].Count != 1 || byKey["cn_hd"].TotalBytes != 1000 {
		t.Fatalf("unexpected StorageLedger: %+v", sum.StorageLedger)
	}

	// ActorStats
	if len(sum.ActorStats) != 2 || sum.ActorStats[0].Name != "三上悠亚" || sum.ActorStats[1].Name != "相泽南" {
		t.Fatalf("ActorStats = %+v", sum.ActorStats)
	}
	mikami := sum.ActorStats[0]
	if mikami.Count != 3 || mikami.TotalSize != 14000 || mikami.AvgRating != 4.0 {
		t.Fatalf("mikami stat = %+v, want count=3 total_size=14000 avg_rating=4", mikami)
	}
	// Newest codes first
	if !slices.Equal(mikami.SampleCodes, []string{"SSIS-003", "SSIS-002", "SSIS-001"}) {
		t.Fatalf("mikami SampleCodes = %v", mikami.SampleCodes)
	}
	// Prefers local cover_file over provider+id
	if mikami.CoverHistoryID != seed[1].ID || mikami.CoverProvider != "AVBASE" || mikami.CoverMovieID != "ssis002" {
		t.Fatalf("mikami cover = (%d, %q, %q), want (%d, AVBASE, ssis002)",
			mikami.CoverHistoryID, mikami.CoverProvider, mikami.CoverMovieID, seed[1].ID)
	}

	// Tags aggregation
	if len(sum.Tags) != 3 || sum.Tags[0].Name != "收藏" || sum.Tags[0].Count != 2 {
		t.Fatalf("Tags = %+v", sum.Tags)
	}
}

func TestQueryHistoryChineseActorsPrecision(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	ts := time.Now().Unix()

	records := []*HistoryItem{
		{
			RunID: 1, Ts: ts, MediaType: "jav", Action: "ingested",
			OriginalName: "SSIS-888.mp4", JavNumber: "SSIS-888",
			JavActors: []string{"河北彩伽"},
		},
		{
			RunID: 1, Ts: ts + 1, MediaType: "jav", Action: "ingested",
			OriginalName: "IPX-999.mp4", JavNumber: "IPX-999",
			JavActors: []string{"桃乃木香奈"},
		},
		{
			RunID: 1, Ts: ts + 2, MediaType: "jav", Action: "ingested",
			OriginalName: "MIDE-777.mp4", JavNumber: "MIDE-777",
			JavActors: []string{"三上悠亚", "相泽南"},
		},
		{
			RunID: 2, Ts: ts + 3, DryRun: true, MediaType: "jav", Action: "ingested",
			OriginalName: "SSIS-889.mp4", JavNumber: "SSIS-889",
			JavActors: []string{"河北彩伽"},
		},
		{
			RunID: 2, Ts: ts + 4, MediaType: "jav", Action: "review",
			OriginalName: "SSIS-890.mp4", JavNumber: "SSIS-890",
			JavActors: []string{"河北彩伽"},
		},
	}
	for _, it := range records {
		if err := database.InsertHistory(ctx, it); err != nil {
			t.Fatalf("InsertHistory(%s): %v", it.JavNumber, err)
		}
	}

	items, total, err := database.QueryHistory(ctx, HistoryFilter{
		Actor:    "河北彩伽",
		Action:   "ingested",
		OnlyLive: true,
	})
	if err != nil {
		t.Fatalf("QueryHistory(河北彩伽): %v", err)
	}
	if total != 1 || len(items) != 1 || items[0].JavNumber != "SSIS-888" {
		t.Fatalf("QueryHistory(河北彩伽) = total:%d items:%+v, want SSIS-888", total, items)
	}

	items2, total2, err := database.QueryHistory(ctx, HistoryFilter{
		Actor:    "桃乃木香奈",
		Action:   "ingested",
		OnlyLive: true,
	})
	if err != nil {
		t.Fatalf("QueryHistory(桃乃木香奈): %v", err)
	}
	if total2 != 1 || len(items2) != 1 || items2[0].JavNumber != "IPX-999" {
		t.Fatalf("QueryHistory(桃乃木香奈) = total:%d items:%+v, want IPX-999", total2, items2)
	}
}
