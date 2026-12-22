package db

import (
	"fmt"
	"testing"
)

func TestPanelTotalVideosSingleAndSidecars(t *testing.T) {
	database := openTestDB(t)
	ctx := t.Context()

	emptyPanel, _, err := database.GetPanelStats(ctx)
	if err != nil {
		t.Fatalf("GetPanelStats empty: %v", err)
	}
	if emptyPanel.Totals.TotalIngested != 0 || emptyPanel.TotalVideos != 0 {
		t.Fatalf("empty panel: got total_ingested=%d total_videos=%d, want 0/0", emptyPanel.Totals.TotalIngested, emptyPanel.TotalVideos)
	}

	items := []HistoryItem{
		{
			MediaType:    "jav",
			Action:       "ingested",
			OriginalName: "LEGACY-001.mp4",
			TargetDir:    "/lib/LEGACY-001",
			KeptFiles:    nil,
		},
		{
			MediaType:    "jav",
			Action:       "ingested",
			OriginalName: "SSIS-001.mp4",
			TargetDir:    "/lib/SSIS-001",
			KeptFiles:    []string{"SSIS-001.mp4", "SSIS-001.srt", "poster.jpg", "SSIS-001.nfo"},
		},
		{
			MediaType:    "cn",
			Action:       "ingested",
			OriginalName: "SIDECAR-ONLY",
			TargetDir:    "/lib/SIDECAR-ONLY",
			KeptFiles:    []string{"cover.jpg", "movie.nfo", "sub.srt"},
		},
	}
	for i := range items {
		if err := database.InsertHistory(ctx, &items[i]); err != nil {
			t.Fatalf("insert history %d: %v", i, err)
		}
	}

	panel, _, err := database.GetPanelStats(ctx)
	if err != nil {
		t.Fatalf("GetPanelStats: %v", err)
	}
	if panel.Totals.TotalIngested != 3 || panel.TotalVideos != 3 {
		t.Fatalf("single/sidecar records: got total_ingested=%d total_videos=%d, want 3/3", panel.Totals.TotalIngested, panel.TotalVideos)
	}
}

func TestPanelTotalVideosMultiVideoCollection(t *testing.T) {
	database := openTestDB(t)
	ctx := t.Context()

	items := []HistoryItem{
		{
			MediaType:    "cn",
			Action:       "ingested",
			OriginalName: "Nana taipei",
			TargetDir:    "/lib/Nana taipei",
			KeptFiles: []string{
				"001.mp4",
				"002.MP4",
				"sub/003.mp4",
				`sub\004.mp4`,
				"005.mp4",
				"001.srt",
				"002.srt",
				"poster.jpg",
			},
		},
		{
			MediaType:    "jav",
			Action:       "ingested",
			OriginalName: "ABP-001.mkv",
			TargetDir:    "/lib/ABP-001",
			KeptFiles:    []string{"ABP-001.mkv", "ABP-001.nfo"},
		},
		{
			MediaType:    "jav",
			Action:       "ingested",
			OriginalName: "ABP-002.mkv",
			TargetDir:    "/lib/ABP-002",
			KeptFiles:    []string{"ABP-002.mkv"},
		},
	}
	for i := range items {
		if err := database.InsertHistory(ctx, &items[i]); err != nil {
			t.Fatalf("insert history %d: %v", i, err)
		}
	}

	panel, _, err := database.GetPanelStats(ctx)
	if err != nil {
		t.Fatalf("GetPanelStats: %v", err)
	}
	if panel.Totals.TotalIngested != 3 {
		t.Fatalf("total_ingested = %d, want 3", panel.Totals.TotalIngested)
	}
	if panel.TotalVideos != 7 {
		t.Fatalf("total_videos = %d, want 7", panel.TotalVideos)
	}

	dash, err := database.GetDashboardStats(ctx)
	if err != nil {
		t.Fatalf("GetDashboardStats: %v", err)
	}
	if dash.Totals.TotalIngested != 3 {
		t.Fatalf("dashboard total_ingested = %d, want 3", dash.Totals.TotalIngested)
	}
}

func TestPanelTotalVideosMediaFilesAndCacheConsistency(t *testing.T) {
	database := openTestDB(t)
	ctx := t.Context()

	for i := 1; i <= 3; i++ {
		item := HistoryItem{
			MediaType:    "jav",
			Action:       "ingested",
			OriginalName: fmt.Sprintf("HIST-%03d.mp4", i),
			TargetDir:    fmt.Sprintf("/lib/HIST-%03d", i),
			KeptFiles:    []string{fmt.Sprintf("HIST-%03d.mp4", i)},
		}
		if err := database.InsertHistory(ctx, &item); err != nil {
			t.Fatalf("insert history %d: %v", i, err)
		}
	}

	// Warm d.panelHistory cache before adding scanned media_files.
	initial, _, err := database.GetPanelStats(ctx)
	if err != nil {
		t.Fatalf("initial GetPanelStats: %v", err)
	}
	if initial.Totals.TotalIngested != 3 || initial.TotalVideos != 3 {
		t.Fatalf("initial panel: got total_ingested=%d total_videos=%d, want 3/3", initial.Totals.TotalIngested, initial.TotalVideos)
	}

	// Add a scanned collection in media_items + media_files (7 more videos -> 10 total videos),
	// plus non-video rows (subtitle, strm, nfo, other) that must not be counted.
	scannedItem := MediaItem{
		ItemKey:    "work:/lib/scanned-pack::stem:scanned-pack",
		CategoryID: "cn",
		Title:      "Scanned Pack",
		TargetDir:  "/lib/scanned-pack",
	}
	if err := database.UpsertMediaItem(ctx, &scannedItem); err != nil {
		t.Fatalf("upsert scanned media item: %v", err)
	}
	for i := 1; i <= 7; i++ {
		kind := "video"
		if i == 7 {
			kind = " VIDEO "
		}
		mf := MediaFile{
			MediaItemID: scannedItem.ID,
			FileKey:     fmt.Sprintf("scan:vid:%d", i),
			Kind:        kind,
			FileName:    fmt.Sprintf("clip-%02d.mp4", i),
			FilePath:    fmt.Sprintf("/lib/scanned-pack/clip-%02d.mp4", i),
		}
		if err := database.UpsertMediaFile(ctx, &mf); err != nil {
			t.Fatalf("upsert video media file %d: %v", i, err)
		}
	}
	for idx, kind := range []string{"subtitle", "strm", "nfo", "other"} {
		mf := MediaFile{
			MediaItemID: scannedItem.ID,
			FileKey:     fmt.Sprintf("scan:nonvid:%d", idx),
			Kind:        kind,
			FileName:    fmt.Sprintf("extra-%d.%s", idx, kind),
			FilePath:    fmt.Sprintf("/lib/scanned-pack/extra-%d.%s", idx, kind),
		}
		if err := database.UpsertMediaFile(ctx, &mf); err != nil {
			t.Fatalf("upsert non-video media file %s: %v", kind, err)
		}
	}

	// Even without touching history, GetPanelStats must immediately reflect the 10 video files.
	afterScan, _, err := database.GetPanelStats(ctx)
	if err != nil {
		t.Fatalf("afterScan GetPanelStats: %v", err)
	}
	if afterScan.Totals.TotalIngested != 3 {
		t.Fatalf("afterScan total_ingested = %d, want 3", afterScan.Totals.TotalIngested)
	}
	if afterScan.TotalVideos != 10 {
		t.Fatalf("afterScan total_videos = %d, want 10", afterScan.TotalVideos)
	}

	// Deleting the scanned media_item cascades its media_files and must immediately reflect.
	if err := database.DeleteMediaItem(ctx, scannedItem.ID); err != nil {
		t.Fatalf("delete scanned media item: %v", err)
	}
	afterDelete, _, err := database.GetPanelStats(ctx)
	if err != nil {
		t.Fatalf("afterDelete GetPanelStats: %v", err)
	}
	if afterDelete.TotalVideos != 3 {
		t.Fatalf("afterDelete total_videos = %d, want 3", afterDelete.TotalVideos)
	}
}

func TestPanelTotalVideosExcludesDryRunAndNonIngested(t *testing.T) {
	database := openTestDB(t)
	ctx := t.Context()

	records := []HistoryItem{
		{
			MediaType:    "jav",
			Action:       "ingested",
			OriginalName: "LIVE-001",
			TargetDir:    "/lib/LIVE-001",
			KeptFiles:    []string{"LIVE-001-CD1.mp4", "LIVE-001-CD2.mkv", "LIVE-001.srt"},
		},
		{
			MediaType:    "jav",
			Action:       "ingested",
			DryRun:       true,
			OriginalName: "DRYRUN-001",
			TargetDir:    "/lib/DRYRUN-001",
			KeptFiles:    []string{"a.mp4", "b.mp4", "c.mp4", "d.mp4", "e.mp4"},
		},
		{
			MediaType:    "jav",
			Action:       "deleted_manual",
			OriginalName: "DELETED-001",
			TargetDir:    "/lib/DELETED-001",
			KeptFiles:    []string{"d1.mkv", "d2.mkv", "d3.mkv", "d4.mkv"},
		},
		{
			MediaType:    "cn",
			Action:       "review",
			OriginalName: "REVIEW-001",
			TargetDir:    "/lib/REVIEW-001",
			KeptFiles:    []string{"r1.avi", "r2.avi", "r3.avi"},
		},
		{
			MediaType:    "cn",
			Action:       "skipped",
			OriginalName: "SKIP-001",
			TargetDir:    "/lib/SKIP-001",
			KeptFiles:    []string{"s1.mov", "s2.mov"},
		},
	}
	for i := range records {
		if err := database.InsertHistory(ctx, &records[i]); err != nil {
			t.Fatalf("insert record %d: %v", i, err)
		}
	}

	panel, _, err := database.GetPanelStats(ctx)
	if err != nil {
		t.Fatalf("GetPanelStats: %v", err)
	}
	if panel.Totals.TotalIngested != 1 {
		t.Fatalf("total_ingested = %d, want 1", panel.Totals.TotalIngested)
	}
	if panel.TotalVideos != 2 {
		t.Fatalf("total_videos = %d, want 2", panel.TotalVideos)
	}
}
