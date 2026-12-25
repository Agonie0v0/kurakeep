package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/db"
)

func TestRandomSortHistoryAndMediaItems(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	ctx := context.Background()

	// Seed ingested history items (mix of items with and without cover/number).
	for i := 1; i <= 12; i++ {
		item := db.HistoryItem{
			RunID:        1,
			Ts:           int64(100 + i),
			DryRun:       false,
			Action:       "ingested",
			MediaType:    "jav",
			OriginalName: fmt.Sprintf("SAMPLE-%03d.mp4", i),
			JavNumber:    fmt.Sprintf("SAMPLE-%03d", i),
			JavTitle:     fmt.Sprintf("影片 %d", i),
			KeptFiles:    []string{fmt.Sprintf("SAMPLE-%03d.mp4", i)},
		}
		if err := env.db.InsertHistory(ctx, &item); err != nil {
			t.Fatalf("insert history %d: %v", i, err)
		}
	}

	resp, raw := env.doJSON(t, http.MethodGet, "/api/history?only_live=true&action=ingested&page=1&page_size=9&sort=random", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("history random status=%d body=%s", resp.StatusCode, raw)
	}
	var histRes struct {
		Total int              `json:"total"`
		Items []db.HistoryItem `json:"items"`
	}
	if err := json.Unmarshal(raw, &histRes); err != nil {
		t.Fatalf("unmarshal history random: %v", err)
	}
	if histRes.Total != 12 || len(histRes.Items) != 9 {
		t.Fatalf("expected total=12 items=9, got total=%d len=%d", histRes.Total, len(histRes.Items))
	}

	// Seed library root + media_items (some with present poster assets, some without) to verify cover-prioritized random selection.
	root := &db.LibraryRoot{
		Name:       "日区库",
		CategoryID: "jav",
		Backend:    "local",
		RootKind:   "library",
		RootPath:   "/library/jav",
		Status:     "online",
	}
	if err := env.db.UpsertLibraryRoot(ctx, root); err != nil {
		t.Fatalf("upsert library root: %v", err)
	}
	for i := 1; i <= 6; i++ {
		mi := &db.MediaItem{
			RootID:     root.ID,
			CategoryID: "jav",
			ItemKey:    fmt.Sprintf("item-%03d", i),
			Number:     fmt.Sprintf("LIB-%03d", i),
			Title:      fmt.Sprintf("库藏 %d", i),
			TargetDir:  fmt.Sprintf("/library/jav/LIB-%03d", i),
			IngestedAt: int64(200 + i),
		}
		if err := env.db.UpsertMediaItem(ctx, mi); err != nil {
			t.Fatalf("upsert media item %d: %v", i, err)
		}
		if i <= 3 {
			if err := env.db.UpsertMediaAsset(ctx, &db.MediaAsset{
				MediaItemID: mi.ID,
				Kind:        "poster",
				AssetKey:    "poster",
				LocalPath:   fmt.Sprintf("/library/jav/LIB-%03d/poster.jpg", i),
				Status:      "present",
			}); err != nil {
				t.Fatalf("upsert poster asset %d: %v", i, err)
			}
		}
	}

	mResp, mRaw := env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items?root_id=%d&page=1&page_size=3&sort=random", root.ID), nil)
	if mResp.StatusCode != http.StatusOK {
		t.Fatalf("media items random status=%d body=%s", mResp.StatusCode, mRaw)
	}
	var mediaRes struct {
		Total int            `json:"total"`
		Items []db.MediaItem `json:"items"`
	}
	if err := json.Unmarshal(mRaw, &mediaRes); err != nil {
		t.Fatalf("unmarshal media items random: %v", err)
	}
	if mediaRes.Total != 6 || len(mediaRes.Items) != 3 {
		t.Fatalf("expected media total=6 len=3, got total=%d len=%d", mediaRes.Total, len(mediaRes.Items))
	}
	// All 3 returned items should be from the 3 poster-bearing entries (LIB-001..LIB-003).
	for _, it := range mediaRes.Items {
		if it.Number != "LIB-001" && it.Number != "LIB-002" && it.Number != "LIB-003" {
			t.Fatalf("expected poster-bearing item prioritized in random sample, got %s", it.Number)
		}
	}

	// Also verify global random query across all roots returns full page without error.
	allResp, allRaw := env.doJSON(t, http.MethodGet, "/api/media/items?page=1&page_size=9&sort=random", nil)
	if allResp.StatusCode != http.StatusOK {
		t.Fatalf("all media random status=%d body=%s", allResp.StatusCode, allRaw)
	}
	var allMediaRes struct {
		Total int            `json:"total"`
		Items []db.MediaItem `json:"items"`
	}
	if err := json.Unmarshal(allRaw, &allMediaRes); err != nil {
		t.Fatalf("unmarshal all media random: %v", err)
	}
	if len(allMediaRes.Items) != 9 || allMediaRes.Total < 6 {
		t.Fatalf("expected global media random len=9 total>=6, got len=%d total=%d", len(allMediaRes.Items), allMediaRes.Total)
	}
}
