package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestQueryMediaItemsExcludeFolders(t *testing.T) {
	ctx := context.Background()
	database, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer database.Close()

	insertWithFiles := func(it MediaItem, files []MediaFile) int64 {
		t.Helper()
		if err := database.UpsertMediaItem(ctx, &it); err != nil {
			t.Fatalf("UpsertMediaItem(%s): %v", it.ItemKey, err)
		}
		for i := range files {
			files[i].MediaItemID = it.ID
			if err := database.UpsertMediaFile(ctx, &files[i]); err != nil {
				t.Fatalf("UpsertMediaFile(%s): %v", files[i].FileKey, err)
			}
		}
		return it.ID
	}

	// 1. Multi-part JAV movie (has number + CD1/CD2): MUST be kept.
	javID := insertWithFiles(MediaItem{
		ItemKey:       "work:/lib/jav/SSIS-001::jav:ssis-001",
		CategoryID:    "jav",
		Number:        "SSIS-001",
		Title:         "日区双分片作品",
		TargetDir:     "/lib/jav/SSIS-001",
		PrimaryFileID: "/lib/jav/SSIS-001/SSIS-001-CD1.mp4",
	}, []MediaFile{
		{FileKey: "jav-cd1", Kind: "video", FileName: "SSIS-001-CD1.mp4", FilePath: "/lib/jav/SSIS-001/SSIS-001-CD1.mp4"},
		{FileKey: "jav-cd2", Kind: "video", FileName: "SSIS-001-CD2.mp4", FilePath: "/lib/jav/SSIS-001/SSIS-001-CD2.mp4"},
	})

	// 2. Single-video CN/OnlyFans work + subtitle: MUST be kept.
	singleCNID := insertWithFiles(MediaItem{
		ItemKey:       "work:/lib/cn/单部作品::file:video.mp4",
		CategoryID:    "cn",
		Title:         "国产单部作品",
		TargetDir:     "/lib/cn/单部作品",
		PrimaryFileID: "/lib/cn/单部作品/video.mp4",
	}, []MediaFile{
		{FileKey: "cn-v1", Kind: "video", FileName: "video.mp4", FilePath: "/lib/cn/单部作品/video.mp4"},
		{FileKey: "cn-sub", Kind: "subtitle", FileName: "video.zh.srt", FilePath: "/lib/cn/单部作品/video.zh.srt"},
	})

	// 3. Multi-video CN folder collection (no number, 2+ videos): MUST be excluded.
	multiFolderID := insertWithFiles(MediaItem{
		ItemKey:       "work:/lib/cn/91Tims原版福利",
		CategoryID:    "cn",
		Title:         "91Tims原版福利",
		TargetDir:     "/lib/cn/91Tims原版福利",
		PrimaryFileID: "/lib/cn/91Tims原版福利/01.mp4",
	}, []MediaFile{
		{FileKey: "pack-1", Kind: "video", FileName: "01.mp4", FilePath: "/lib/cn/91Tims原版福利/01.mp4"},
		{FileKey: "pack-2", Kind: "video", FileName: "02.mp4", FilePath: "/lib/cn/91Tims原版福利/02.mp4"},
	})

	// 4. Nested subdirectory collection (no number, video under subdir): MUST be excluded.
	nestedFolderID := insertWithFiles(MediaItem{
		ItemKey:       "work:/lib/onlyfans/BunnyUmi",
		CategoryID:    "onlyfans",
		Title:         "BunnyUmi 合集",
		TargetDir:     "/lib/onlyfans/BunnyUmi",
		PrimaryFileID: "/lib/onlyfans/BunnyUmi/288VIP/01.mp4",
	}, []MediaFile{
		{FileKey: "nested-1", Kind: "video", FileName: "288VIP/01.mp4", FilePath: "/lib/onlyfans/BunnyUmi/288VIP/01.mp4"},
	})

	// 5. Bare folder record with no playable video file and empty PrimaryFileID: MUST be excluded.
	emptyFolderID := insertWithFiles(MediaItem{
		ItemKey:    "work:/lib/cn/空壳目录",
		CategoryID: "cn",
		Title:      "空壳目录",
		TargetDir:  "/lib/cn/空壳目录",
	}, nil)

	items, total, err := database.QueryMediaItems(ctx, MediaFilter{
		Page:           1,
		PageSize:       20,
		Sort:           "random",
		ExcludeFolders: true,
	})
	if err != nil {
		t.Fatalf("QueryMediaItems(ExcludeFolders=true): %v", err)
	}
	if total != 2 || len(items) != 2 {
		t.Fatalf("expected 2 non-folder items, got total=%d len=%d items=%+v", total, len(items), items)
	}
	gotIDs := map[int64]bool{}
	for _, it := range items {
		gotIDs[it.ID] = true
	}
	if !gotIDs[javID] || !gotIDs[singleCNID] {
		t.Fatalf("expected javID(%d) and singleCNID(%d), got %+v", javID, singleCNID, gotIDs)
	}
	for _, bad := range []int64{multiFolderID, nestedFolderID, emptyFolderID} {
		if gotIDs[bad] {
			t.Fatalf("folder item %d should have been excluded", bad)
		}
	}

	// Without ExcludeFolders, all 5 remain visible (normal media library unaffected).
	allItems, allTotal, err := database.QueryMediaItems(ctx, MediaFilter{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("QueryMediaItems(default): %v", err)
	}
	if allTotal != 5 || len(allItems) != 5 {
		t.Fatalf("default query expected 5 items, got total=%d len=%d", allTotal, len(allItems))
	}
}
