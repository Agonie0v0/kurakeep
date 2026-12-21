package db

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestFindMediaItemsByTargetDirAndEmbyItemID(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)

	items := []*MediaItem{
		{
			ItemKey:    "k-1",
			CategoryID: "jav",
			Number:     "SSIS-001",
			Title:      "Work 1",
			TargetDir:  "/115/JAV/Actor/SSIS-001/",
			EmbyItemID: "emby-101",
			FileSize:   1000,
		},
		{
			ItemKey:    "k-2",
			CategoryID: "jav",
			Number:     "SSIS-002",
			Title:      "Work 2",
			TargetDir:  `\115\jav\Actor\SSIS-001`,
			EmbyItemID: "emby-102",
			FileSize:   2000,
		},
		{
			ItemKey:    "k-3",
			CategoryID: "jav",
			Number:     "SSIS-003",
			Title:      "Other Dir",
			TargetDir:  "/115/JAV/Actor/SSIS-0012",
			EmbyItemID: "",
			FileSize:   3000,
		},
	}
	for _, it := range items {
		if err := database.UpsertMediaItem(ctx, it); err != nil {
			t.Fatalf("UpsertMediaItem %q: %v", it.ItemKey, err)
		}
	}

	// Empty path returns empty non-nil slice.
	emptyRes, err := database.FindMediaItemsByTargetDir(ctx, "   ")
	if err != nil || len(emptyRes) != 0 || emptyRes == nil {
		t.Fatalf("FindMediaItemsByTargetDir empty = (%#v, %v), want empty non-nil slice", emptyRes, err)
	}

	// Normalized slash / trailing slash / case-insensitive lookup matches both k-1 and k-2, not k-3.
	found, err := database.FindMediaItemsByTargetDir(ctx, "/115/JAV/Actor/SSIS-001")
	if err != nil {
		t.Fatalf("FindMediaItemsByTargetDir: %v", err)
	}
	if len(found) != 2 || found[0].ItemKey != "k-1" || found[1].ItemKey != "k-2" {
		t.Fatalf("unexpected FindMediaItemsByTargetDir results: %+v", found)
	}

	// Lookup by EmbyItemID
	if _, err := database.FindMediaItemByEmbyItemID(ctx, "   "); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for empty embyItemID, got %v", err)
	}
	if _, err := database.FindMediaItemByEmbyItemID(ctx, "emby-missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for unknown embyItemID, got %v", err)
	}
	byEmby, err := database.FindMediaItemByEmbyItemID(ctx, " emby-102 ")
	if err != nil {
		t.Fatalf("FindMediaItemByEmbyItemID: %v", err)
	}
	if byEmby.ItemKey != "k-2" || byEmby.Number != "SSIS-002" {
		t.Fatalf("unexpected FindMediaItemByEmbyItemID result: %+v", byEmby)
	}
}

func TestDeleteMediaFileAndRefreshLibraryRootStats(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)

	root := &LibraryRoot{
		Name:       "JAV Lib",
		CategoryID: "jav",
		Backend:    "cd2",
		RootKind:   "library",
		RootPath:   "/115/JAV",
	}
	if err := database.UpsertLibraryRoot(ctx, root); err != nil {
		t.Fatalf("UpsertLibraryRoot: %v", err)
	}

	item1 := &MediaItem{
		RootID:     root.ID,
		ItemKey:    "item-1",
		CategoryID: "jav",
		Number:     "ABC-001",
		TargetDir:  "/115/JAV/ABC-001",
		FileSize:   3000,
	}
	item2 := &MediaItem{
		RootID:     root.ID,
		ItemKey:    "item-2",
		CategoryID: "jav",
		Number:     "ABC-002",
		TargetDir:  "/115/JAV/ABC-002",
		FileSize:   5000,
	}
	if err := database.UpsertMediaItem(ctx, item1); err != nil {
		t.Fatalf("UpsertMediaItem item1: %v", err)
	}
	if err := database.UpsertMediaItem(ctx, item2); err != nil {
		t.Fatalf("UpsertMediaItem item2: %v", err)
	}

	fVid1 := &MediaFile{MediaItemID: item1.ID, Kind: "video", FileName: "ABC-001-cd1.mp4", FilePath: "/115/JAV/ABC-001/ABC-001-cd1.mp4", Size: 1000}
	fVid2 := &MediaFile{MediaItemID: item1.ID, Kind: "video", FileName: "ABC-001-cd2.mp4", FilePath: "/115/JAV/ABC-001/ABC-001-cd2.mp4", Size: 2000}
	fSub := &MediaFile{MediaItemID: item1.ID, Kind: "subtitle", FileName: "ABC-001.zh.srt", FilePath: "/115/JAV/ABC-001/ABC-001.zh.srt", Size: 50}
	for _, f := range []*MediaFile{fVid1, fVid2, fSub} {
		if err := database.UpsertMediaFile(ctx, f); err != nil {
			t.Fatalf("UpsertMediaFile %s: %v", f.FileName, err)
		}
	}
	subAsset := &MediaAsset{MediaItemID: item1.ID, Kind: "subtitle", AssetKey: "ABC-001.zh.srt", Status: "present"}
	if err := database.UpsertMediaAsset(ctx, subAsset); err != nil {
		t.Fatalf("UpsertMediaAsset subtitle: %v", err)
	}

	// RefreshLibraryRootStats computes initial root stats (2 items, 3000 + 5000 = 8000)
	if err := database.RefreshLibraryRootStats(ctx, 0); err != nil {
		t.Fatalf("RefreshLibraryRootStats(0) should be nil, got %v", err)
	}
	if err := database.RefreshLibraryRootStats(ctx, root.ID); err != nil {
		t.Fatalf("RefreshLibraryRootStats: %v", err)
	}
	gotRoot, err := database.GetLibraryRoot(ctx, root.ID)
	if err != nil {
		t.Fatalf("GetLibraryRoot: %v", err)
	}
	if gotRoot.ItemCount != 2 || gotRoot.TotalBytes != 8000 {
		t.Fatalf("initial root stats = (%d, %d), want (2, 8000)", gotRoot.ItemCount, gotRoot.TotalBytes)
	}

	// Delete missing file returns sql.ErrNoRows.
	if err := database.DeleteMediaFile(ctx, 999999); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for missing file, got %v", err)
	}

	// Delete first video file -> remaining video size = 2000 (ignores 50-byte subtitle while video remains), root total = 2000 + 5000 = 7000.
	if err := database.DeleteMediaFile(ctx, fVid1.ID); err != nil {
		t.Fatalf("DeleteMediaFile fVid1: %v", err)
	}
	gotItem1, err := database.GetMediaItem(ctx, item1.ID)
	if err != nil {
		t.Fatalf("GetMediaItem item1: %v", err)
	}
	if gotItem1.FileSize != 2000 {
		t.Fatalf("item1.FileSize after deleting fVid1 = %d, want 2000", gotItem1.FileSize)
	}
	gotRoot, err = database.GetLibraryRoot(ctx, root.ID)
	if err != nil {
		t.Fatalf("GetLibraryRoot: %v", err)
	}
	if gotRoot.ItemCount != 2 || gotRoot.TotalBytes != 7000 {
		t.Fatalf("root stats after deleting fVid1 = (%d, %d), want (2, 7000)", gotRoot.ItemCount, gotRoot.TotalBytes)
	}

	// Delete second video file -> no videos left, falls back to all remaining media_files (50-byte subtitle), root total = 50 + 5000 = 5050.
	if err := database.DeleteMediaFile(ctx, fVid2.ID); err != nil {
		t.Fatalf("DeleteMediaFile fVid2: %v", err)
	}
	gotItem1, err = database.GetMediaItem(ctx, item1.ID)
	if err != nil {
		t.Fatalf("GetMediaItem item1: %v", err)
	}
	if gotItem1.FileSize != 50 {
		t.Fatalf("item1.FileSize with only subtitle remaining = %d, want 50", gotItem1.FileSize)
	}
	gotRoot, err = database.GetLibraryRoot(ctx, root.ID)
	if err != nil {
		t.Fatalf("GetLibraryRoot: %v", err)
	}
	if gotRoot.ItemCount != 2 || gotRoot.TotalBytes != 5050 {
		t.Fatalf("root stats after deleting fVid2 = (%d, %d), want (2, 5050)", gotRoot.ItemCount, gotRoot.TotalBytes)
	}

	// Delete subtitle file -> removes matching subtitle media_asset, item1 size becomes 0, root total = 5000.
	if err := database.DeleteMediaFile(ctx, fSub.ID); err != nil {
		t.Fatalf("DeleteMediaFile fSub: %v", err)
	}
	gotItem1, err = database.GetMediaItem(ctx, item1.ID)
	if err != nil {
		t.Fatalf("GetMediaItem item1: %v", err)
	}
	if gotItem1.FileSize != 0 {
		t.Fatalf("item1.FileSize after deleting all files = %d, want 0", gotItem1.FileSize)
	}
	assets, err := database.ListMediaAssets(ctx, item1.ID)
	if err != nil {
		t.Fatalf("ListMediaAssets: %v", err)
	}
	if len(assets) != 0 {
		t.Fatalf("expected matching subtitle asset deleted, got %+v", assets)
	}
	gotRoot, err = database.GetLibraryRoot(ctx, root.ID)
	if err != nil {
		t.Fatalf("GetLibraryRoot: %v", err)
	}
	if gotRoot.ItemCount != 2 || gotRoot.TotalBytes != 5000 {
		t.Fatalf("root stats after deleting fSub = (%d, %d), want (2, 5000)", gotRoot.ItemCount, gotRoot.TotalBytes)
	}

	// DeleteMediaItem + RefreshLibraryRootStats updates item_count to 1.
	if err := database.DeleteMediaItem(ctx, item1.ID); err != nil {
		t.Fatalf("DeleteMediaItem: %v", err)
	}
	if err := database.RefreshLibraryRootStats(ctx, root.ID); err != nil {
		t.Fatalf("RefreshLibraryRootStats after delete: %v", err)
	}
	gotRoot, err = database.GetLibraryRoot(ctx, root.ID)
	if err != nil {
		t.Fatalf("GetLibraryRoot: %v", err)
	}
	if gotRoot.ItemCount != 1 || gotRoot.TotalBytes != 5000 {
		t.Fatalf("root stats after DeleteMediaItem = (%d, %d), want (1, 5000)", gotRoot.ItemCount, gotRoot.TotalBytes)
	}
}

func TestFindHistoryByTargetDir(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)

	hDry := &HistoryItem{
		DryRun:    true,
		MediaType: "jav",
		Action:    "ingested",
		TargetDir: "/115/JAV/SSIS-100",
	}
	hLive1 := &HistoryItem{
		DryRun:    false,
		MediaType: "jav",
		Action:    "ingested",
		TargetDir: "/115/JAV/SSIS-100/",
	}
	hLive2 := &HistoryItem{
		DryRun:    false,
		MediaType: "jav",
		Action:    "deleted",
		TargetDir: `\115\jav\SSIS-100`,
	}
	hOther := &HistoryItem{
		DryRun:    false,
		MediaType: "jav",
		Action:    "ingested",
		TargetDir: "/115/JAV/SSIS-1000",
	}
	for _, h := range []*HistoryItem{hDry, hLive1, hLive2, hOther} {
		if err := database.InsertHistory(ctx, h); err != nil {
			t.Fatalf("InsertHistory: %v", err)
		}
	}

	emptyRes, err := database.FindHistoryByTargetDir(ctx, "")
	if err != nil || len(emptyRes) != 0 || emptyRes == nil {
		t.Fatalf("FindHistoryByTargetDir empty = (%#v, %v), want empty non-nil slice", emptyRes, err)
	}

	got, err := database.FindHistoryByTargetDir(ctx, "/115/JAV/SSIS-100")
	if err != nil {
		t.Fatalf("FindHistoryByTargetDir: %v", err)
	}
	// Expect only non-dry-run matching rows ordered by id DESC: hLive2 then hLive1.
	if len(got) != 2 || got[0].ID != hLive2.ID || got[1].ID != hLive1.ID {
		t.Fatalf("unexpected FindHistoryByTargetDir results: %+v", got)
	}
}
