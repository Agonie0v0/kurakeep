package db

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
)

func TestCreateBackupWALDoesNotBlockConcurrentQueries(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)

	for i := 0; i < 50; i++ {
		if err := database.SetKV(ctx, fmt.Sprintf("seed:%02d", i), fmt.Sprintf("val-%02d", i)); err != nil {
			t.Fatalf("seed SetKV %d: %v", i, err)
		}
	}

	var journalMode string
	sqlDB, err := database.rlockDB()
	if err != nil {
		t.Fatal(err)
	}
	_ = sqlDB.QueryRowContext(ctx, `PRAGMA journal_mode;`).Scan(&journalMode)
	database.connMu.RUnlock()
	if journalMode != "wal" {
		t.Fatalf("expected WAL journal_mode, got %q", journalMode)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			if err := database.SetKV(ctx, fmt.Sprintf("concurrent:%02d", i), "ok"); err != nil {
				errCh <- fmt.Errorf("concurrent write %d: %w", i, err)
				return
			}
			if _, _, err := database.GetKV(ctx, "seed:00"); err != nil {
				errCh <- fmt.Errorf("concurrent read %d: %w", i, err)
				return
			}
		}
	}()

	info, err := database.CreateBackup(ctx, "wal-nonblock")
	if err != nil {
		t.Fatalf("CreateBackup: %v", err)
	}
	if info.Size == 0 || ValidateBackupName(info.Name) != nil {
		t.Fatalf("invalid BackupInfo: %+v", info)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}

	bakPath, err := database.BackupFilePath(info.Name)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateSQLiteBackupFile(ctx, bakPath); err != nil {
		t.Fatalf("backup validation failed: %v", err)
	}
}

func TestQueryMediaItemsMinRatingAndMissingAssetKinds(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)

	items := []*MediaItem{
		{ItemKey: "r0", Number: "SSIS-000", Title: "Zero", UserRating: 0, IngestedAt: 100},
		{ItemKey: "r3", Number: "SSIS-003", Title: "Three", UserRating: 3, IngestedAt: 200},
		{ItemKey: "r4", Number: "SSIS-004", Title: "Four", UserRating: 4, IngestedAt: 300},
		{ItemKey: "r5", Number: "SSIS-005", Title: "Five", UserRating: 5, IngestedAt: 400},
	}
	for _, it := range items {
		if err := database.UpsertMediaItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}

	// r0: missing nfo & poster; r3: has poster only (missing nfo); r4: has poster + nfo; r5: has poster + nfo + failed thumb
	_ = database.UpsertMediaAsset(ctx, &MediaAsset{MediaItemID: items[1].ID, Kind: "poster", AssetKey: "poster", Status: "present"})
	_ = database.UpsertMediaAsset(ctx, &MediaAsset{MediaItemID: items[2].ID, Kind: "poster", AssetKey: "poster", Status: "present"})
	_ = database.UpsertMediaAsset(ctx, &MediaAsset{MediaItemID: items[2].ID, Kind: "nfo", AssetKey: "nfo", Status: "present"})
	_ = database.UpsertMediaAsset(ctx, &MediaAsset{MediaItemID: items[3].ID, Kind: "poster", AssetKey: "poster", Status: "present"})
	_ = database.UpsertMediaAsset(ctx, &MediaAsset{MediaItemID: items[3].ID, Kind: "nfo", AssetKey: "nfo", Status: "present"})
	_ = database.UpsertMediaAsset(ctx, &MediaAsset{MediaItemID: items[3].ID, Kind: "thumb", AssetKey: "thumb", Status: "failed"})

	got4, total4, err := database.QueryMediaItems(ctx, MediaFilter{MinRating: 4, Page: 1, PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total4 != 2 || len(got4) != 2 {
		t.Fatalf("expected 2 items with rating >= 4, got total=%d len=%d", total4, len(got4))
	}
	for _, it := range got4 {
		if it.UserRating < 4 {
			t.Fatalf("expected user_rating >= 4, got %d on %s", it.UserRating, it.Number)
		}
	}

	missingCore, totalMissing, err := database.QueryMediaItems(ctx, MediaFilter{
		MissingAssetKinds: []string{"poster", "nfo"},
		Page:              1,
		PageSize:          10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if totalMissing != 2 || len(missingCore) != 2 {
		t.Fatalf("expected 2 items missing poster or nfo, got total=%d items=%+v", totalMissing, missingCore)
	}
	gotNums := []string{missingCore[0].Number, missingCore[1].Number}
	if !slices.Contains(gotNums, "SSIS-000") || !slices.Contains(gotNums, "SSIS-003") {
		t.Fatalf("unexpected items for MissingAssetKinds=[poster nfo]: %v", gotNums)
	}

	missingWithThumb, totalThumb, err := database.QueryMediaItems(ctx, MediaFilter{
		MissingAssetKinds: []string{"thumb"},
		Page:              1,
		PageSize:          10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if totalThumb != 4 || len(missingWithThumb) != 4 {
		t.Fatalf("expected all 4 items missing thumb, got total=%d", totalThumb)
	}
}

func TestSetMediaActorsAndHistoryMigrationResolveByAlias(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)

	primary := &Actor{Name: "三上悠亜", Aliases: []string{"鬼頭桃菜"}}
	if err := database.UpsertActor(ctx, primary); err != nil {
		t.Fatal(err)
	}
	dup := &Actor{Name: "Yua Mikami"}
	if err := database.UpsertActor(ctx, dup); err != nil {
		t.Fatal(err)
	}
	if err := database.MergeActors(ctx, primary.ID, []int64{dup.ID}); err != nil {
		t.Fatal(err)
	}

	// 1. SetMediaActors with merged alias (different case/spacing) must resolve to primary actor without resurrecting dup.
	item := &MediaItem{ItemKey: "alias-item-1", Number: "SSIS-101", Title: "Alias Test 1"}
	if err := database.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := database.SetMediaActors(ctx, item.ID, []MediaActorLink{{Name: "  yua   MIKAMI  "}}); err != nil {
		t.Fatal(err)
	}

	actors, err := database.ListActors(ctx, "", "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(actors) != 1 || actors[0].ID != primary.ID {
		t.Fatalf("alias resurrected duplicate actor! actors=%+v", actors)
	}
	links, err := database.ListMediaActors(ctx, item.ID)
	if err != nil || len(links) != 1 || links[0].ActorID != primary.ID || links[0].Name != "三上悠亜" {
		t.Fatalf("unexpected media_actors links: %+v err=%v", links, err)
	}
	reloaded, err := database.GetMediaItem(ctx, item.ID)
	if err != nil || !slices.Equal(reloaded.Actors, []string{"三上悠亜"}) {
		t.Fatalf("expected canonical actor in actors_json, got %+v err=%v", reloaded, err)
	}

	// 2. InsertHistory (syncHistoryItemToV2Tx) with alias must also resolve to primary actor without creating new row.
	if err := database.InsertHistory(ctx, &HistoryItem{
		MediaType:  "jav",
		Action:     "ingested",
		JavNumber:  "SSIS-102",
		JavTitle:   "History Alias Test",
		JavActors:  []string{"鬼頭桃菜", "Yua Mikami"},
		TargetDir:  "/Library/SSIS-102",
		KeptFiles:  []string{"SSIS-102.mp4"},
	}); err != nil {
		t.Fatal(err)
	}
	actorsAfterHist, err := database.ListActors(ctx, "", "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(actorsAfterHist) != 1 || actorsAfterHist[0].ID != primary.ID {
		t.Fatalf("syncHistoryItemToV2Tx resurrected alias actor! actors=%+v", actorsAfterHist)
	}
}
