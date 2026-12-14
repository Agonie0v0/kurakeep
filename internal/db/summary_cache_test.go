package db

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

func TestSummaryCacheRevisionAndCopies(t *testing.T) {
	database := openTestDB(t)
	ctx := t.Context()
	item := HistoryItem{
		MediaType: "cn", Action: "ingested", FileSize: 91, QualityTier: "4K", JavNumber: "MV-123",
		JavActors: []string{"Actor"}, UserTags: []string{"favorite"}, DeletedFiles: []string{"ad.txt"},
	}
	if err := database.InsertHistory(ctx, &item); err != nil {
		t.Fatal(err)
	}
	summary := func() LibrarySummary {
		t.Helper()
		sum, err := database.GetLibrarySummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return sum
	}
	sum := summary()
	sum.QualityCounts["4K"] = 0
	sum.StorageLedger[0].Label = "changed"
	sum.ActorStats[0].SampleCodes[0] = "changed"
	sum.Tags[0].Name = "changed"
	sum.Totals.ByCategory["cn"] = 0
	stats, err := database.GetDashboardStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stats.Daily14d[13].ByCategory["cn"] = -1
	stats.Daily14d[13].Date = "changed"
	stats, err = database.GetDashboardStats(ctx)
	if err != nil || stats.Daily14d[13].ByCategory["cn"] == -1 || stats.Daily14d[13].Date == "changed" {
		t.Fatalf("mutable dashboard result: %+v, %v", stats, err)
	}

	// Changes outside history should be reflected without rescanning the library.
	entry := database.library.entry.Load()
	if err := database.UpsertReviewItem(ctx, &ReviewItem{SourceKey: "one", Status: "pending"}); err != nil {
		t.Fatal(err)
	}
	if err := database.InsertHistory(ctx, &HistoryItem{Action: "ingested", DryRun: true}); err != nil {
		t.Fatal(err)
	}
	sum = summary()
	if database.library.entry.Load() != entry || sum.Totals.PendingReview != 1 || sum.Totals.ByCategory["cn"] != 1 ||
		sum.QualityCounts["4K"] != 1 || sum.StorageLedger[0].Label == "changed" || sum.Tags[0].Name != "favorite" ||
		sum.ActorStats[0].SampleCodes[0] != "MV-123" {
		t.Fatalf("cached library changed: %+v", sum)
	}

	rating, tags := 5, []string{"updated"}
	if _, err := database.UpdateHistoryMeta(ctx, item.ID, &rating, &tags); err != nil {
		t.Fatal(err)
	}
	sum = summary()
	if sum.ActorStats[0].AvgRating != 5 || sum.Tags[0].Name != "updated" {
		t.Fatalf("stale user metadata: %+v", sum)
	}
	cfg := config.DefaultConfig()
	cfg.Categories = []config.CategoryConfig{{ID: "jav", Name: "Renamed", Enabled: true}}
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if label := summary().StorageLedger[0].Label; label != "Renamed 4K" {
		t.Fatalf("stale category label: %q", label)
	}

	// A separate writer changing the same row must invalidate all views too.
	other, err := openSingleConnSQLite(database.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	filter := HistoryFilter{Action: "ingested", OnlyLive: true}
	if _, total, err := database.QueryHistory(ctx, filter); err != nil || total != 1 {
		t.Fatalf("initial page: total=%d, err=%v", total, err)
	}
	if _, err := other.ExecContext(ctx, `UPDATE history SET dry_run=1 WHERE id=?`, item.ID); err != nil {
		t.Fatal(err)
	}
	if sum := summary(); sum.TotalBytes != 0 || sum.Totals.TotalIngested != 0 || sum.Totals.DeletedJunk != 0 {
		t.Fatalf("stale history: %+v", sum)
	}
	if items, total, err := database.QueryHistory(ctx, filter); err != nil || total != 0 || len(items) != 0 {
		t.Fatalf("stale page: %+v, total=%d, err=%v", items, total, err)
	}
	if _, err := other.ExecContext(ctx, `UPDATE history SET dry_run=0 WHERE id=?`, item.ID); err != nil {
		t.Fatal(err)
	}
	if sum := summary(); sum.Totals.TotalIngested != 1 {
		t.Fatalf("restored live record: %+v", sum)
	}
	if _, err := other.ExecContext(ctx, `INSERT OR REPLACE INTO history(id, dry_run) VALUES (?, 1)`, item.ID); err != nil {
		t.Fatal(err)
	}
	if sum := summary(); sum.Totals.TotalIngested != 0 {
		t.Fatalf("stale replaced record: %+v", sum)
	}
}

func TestSummaryCacheRolloverCancellationAndRestore(t *testing.T) {
	ctx := t.Context()
	current, other := openTestDB(t), openTestDB(t)
	for database, category := range map[*DB]string{current: "cn", other: "jav"} {
		if err := database.InsertHistory(ctx, &HistoryItem{MediaType: category, Action: "ingested"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := current.GetLibrarySummary(ctx); err != nil {
		t.Fatal(err)
	}
	// Simulate a result retained from the day before, without changing the clock.
	yesterday := *current.dashboard.entry.Load()
	yesterday.day = yesterday.day.AddDate(0, 0, -1)
	yesterday.value.Daily14d = nil
	current.dashboard.entry.Store(&yesterday)
	stats, err := current.GetDashboardStats(ctx)
	if err != nil || len(stats.Daily14d) != 14 || stats.Daily14d[13].Date != time.Now().Format(time.DateOnly) {
		t.Fatalf("stale dates: %+v, %v", stats, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := current.GetLibrarySummary(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled read: %v", err)
	}
	// Equal revision, different contents.
	backup, err := other.CreateBackup(ctx, "test")
	if err != nil {
		t.Fatal(err)
	}
	path, err := other.BackupFilePath(backup.Name)
	if err != nil {
		t.Fatal(err)
	}
	if err := current.ReplaceFromFile(ctx, path); err != nil {
		t.Fatal(err)
	}
	sum, err := current.GetLibrarySummary(ctx)
	if err != nil || sum.Totals.JavIngested != 1 || sum.StorageLedger[1].Count != 1 {
		t.Fatalf("stale results after restore: %+v, %v", sum, err)
	}
}

func TestSummaryCacheConcurrentIngestion(t *testing.T) {
	database := openTestDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 12 {
				sum, err := database.GetLibrarySummary(ctx)
				if err != nil || int64(sum.Totals.TotalIngested) != sum.TotalBytes {
					t.Errorf("inconsistent snapshot: %+v, %v", sum, err)
					return
				}
			}
		}()
	}
	for i := range 12 {
		item := HistoryItem{Action: "ingested", MediaType: "cn", FileSize: 1, OriginalName: fmt.Sprint(i)}
		if err := database.InsertHistory(ctx, &item); err != nil {
			t.Error(err)
			break
		}
	}
	wg.Wait()
	sum, err := database.GetLibrarySummary(ctx)
	if err != nil || sum.TotalBytes != 12 || sum.Totals.TotalIngested != 12 {
		t.Fatalf("final snapshot: %+v, %v", sum, err)
	}
}
