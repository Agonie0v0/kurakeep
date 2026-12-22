package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestBgTaskRegistry_LifecycleAndCancel(t *testing.T) {
	reg := NewBgTaskRegistry()

	// Idle state before Begin.
	if idle := reg.Get(BgKindMediaPurge); idle.Status != BgTaskIdle || idle.Running {
		t.Fatalf("expected idle snapshot, got %+v", idle)
	}

	var cancelled atomic.Bool
	snap, ok := reg.Begin(BgKindMediaPurge, "批量彻底删除", 3, 0, true, func() {
		cancelled.Store(true)
	}, map[string]any{"k": "v"})
	if !ok {
		t.Fatalf("expected Begin to succeed")
	}
	if !snap.Running || snap.Status != BgTaskRunning || snap.Total != 3 || snap.Meta["k"] != "v" {
		t.Fatalf("unexpected Begin snapshot: %+v", snap)
	}

	// Duplicate Begin on the same running kind must be rejected.
	if dupSnap, dupOK := reg.Begin(BgKindMediaPurge, "dup", 1, 0, true, nil, nil); dupOK || !dupSnap.Running {
		t.Fatalf("expected duplicate Begin to return ok=false with running snapshot, got ok=%v snap=%+v", dupOK, dupSnap)
	}

	// Update progress atomically.
	reg.Update(BgKindMediaPurge, func(s *BgTaskSnapshot) {
		s.Done = 2
		s.Succeeded = 2
		s.Current = "Work-2"
		s.Message = "正在彻底删除 (2/3)"
	})
	cur := reg.Get(BgKindMediaPurge)
	if cur.Done != 2 || cur.Succeeded != 2 || cur.Current != "Work-2" {
		t.Fatalf("unexpected updated snapshot: %+v", cur)
	}

	// Dismiss while running must fail.
	if reg.Dismiss(BgKindMediaPurge) {
		t.Fatalf("expected Dismiss on running task to return false")
	}

	// Cancel must invoke cancel func and keep running until Finish.
	if !reg.Cancel(BgKindMediaPurge) {
		t.Fatalf("expected Cancel on running cancellable task to succeed")
	}
	if !cancelled.Load() {
		t.Fatalf("expected cancel callback to be invoked")
	}

	// Start a second task to verify List ordering (running tasks first).
	if _, ok := reg.Begin(BgKindInboxOrganize, "收件箱模拟整理", 1, 0, true, nil, nil); !ok {
		t.Fatalf("expected second task Begin to succeed")
	}

	// Finish first task.
	reg.Finish(BgKindMediaPurge, BgTaskCancelled, "已停止", []string{"err1"}, func(s *BgTaskSnapshot) {
		s.Failed = 1
		s.Current = ""
	})
	doneSnap := reg.Get(BgKindMediaPurge)
	if doneSnap.Running || doneSnap.Status != BgTaskCancelled || doneSnap.FinishedAt == 0 || len(doneSnap.Errors) != 1 {
		t.Fatalf("unexpected finished snapshot: %+v", doneSnap)
	}

	// List must place running task (BgKindInboxOrganize) before finished task (BgKindMediaPurge).
	list := reg.List()
	if len(list) != 2 {
		t.Fatalf("expected 2 listed tasks, got %d", len(list))
	}
	if list[0].Kind != BgKindInboxOrganize || !list[0].Running {
		t.Fatalf("expected running task first in List(), got %+v", list)
	}
	if list[1].Kind != BgKindMediaPurge || list[1].Running {
		t.Fatalf("expected finished task second in List(), got %+v", list)
	}

	// Dismiss after finish must succeed and reset to idle.
	if !reg.Dismiss(BgKindMediaPurge) {
		t.Fatalf("expected Dismiss after Finish to return true")
	}
	if after := reg.Get(BgKindMediaPurge); after.Status != BgTaskIdle {
		t.Fatalf("expected idle status after Dismiss, got %+v", after)
	}
}

func TestStartBatchPurgeAsync_ProgressAndValidation(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ms := newMockStorage(config.BackendCD2)
	cfg := newPurgeTestConfig(t.TempDir(), "")
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	// Create 2 media items to purge.
	var itemIDs []int64
	for i := 1; i <= 2; i++ {
		dirPath := fmt.Sprintf("/115/JAV/SSIS-%03d", i)
		dirID := ms.ensurePath(dirPath)
		vidID := ms.addFile(dirID, fmt.Sprintf("SSIS-%03d.mp4", i), 2048, 100)
		item := &db.MediaItem{
			CategoryID:  "jav",
			Number:      fmt.Sprintf("SSIS-%03d", i),
			Title:       fmt.Sprintf("Work %d", i),
			TargetDir:   dirPath,
			TargetDirID: dirID,
			FileSize:    2048,
		}
		if err := database.UpsertMediaItem(ctx, item); err != nil {
			t.Fatal(err)
		}
		if err := database.UpsertMediaFile(ctx, &db.MediaFile{
			MediaItemID:   item.ID,
			FileKey:       fmt.Sprintf("v-%d", i),
			Kind:          "video",
			FileName:      fmt.Sprintf("SSIS-%03d.mp4", i),
			FilePath:      vidID,
			StorageFileID: vidID,
			Size:          2048,
		}); err != nil {
			t.Fatal(err)
		}
		itemIDs = append(itemIDs, item.ID)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)

	// 1. Unconfirmed request must fail with ErrPurgeConfirmRequired.
	if _, err := eng.StartBatchPurgeAsync(itemIDs, PurgeMediaRequest{Confirm: false}); !errors.Is(err, ErrPurgeConfirmRequired) {
		t.Fatalf("expected ErrPurgeConfirmRequired, got %v", err)
	}

	// 2. More than 20 distinct items must fail with ErrPurgeBatchLimitExceeded.
	tooMany := make([]int64, maxBatchPurgeItems+1)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	if _, err := eng.StartBatchPurgeAsync(tooMany, PurgeMediaRequest{Confirm: true}); !errors.Is(err, ErrPurgeBatchLimitExceeded) {
		t.Fatalf("expected ErrPurgeBatchLimitExceeded, got %v", err)
	}

	// 3. Valid async purge returns Running=true immediately and completes cleanly.
	snap, err := eng.StartBatchPurgeAsync(itemIDs, PurgeMediaRequest{
		Confirm:         true,
		DeleteLocalStrm: true,
		NotifyEmby:      false,
	})
	if err != nil {
		t.Fatalf("StartBatchPurgeAsync unexpected error: %v", err)
	}
	if !snap.Running || snap.Status != BgTaskRunning || snap.Total != 2 {
		t.Fatalf("expected running snapshot with Total=2, got %+v", snap)
	}

	eng.WaitBackground()

	final := eng.BgTasks().Get(BgKindMediaPurge)
	if final.Running || final.Status != BgTaskDone {
		t.Fatalf("expected BgTaskDone, got %+v", final)
	}
	if final.Total != 2 || final.Done != 2 || final.Succeeded != 2 || final.Failed != 0 {
		t.Fatalf("unexpected final purge counts: %+v", final)
	}
	if !strings.Contains(final.Message, "云端删除") {
		t.Fatalf("expected summary message to mention cloud deleted files, got %q", final.Message)
	}
	deletedRaw, ok := final.Meta["deleted_ids"]
	if !ok {
		t.Fatalf("expected deleted_ids in Meta, got %+v", final.Meta)
	}
	deletedIDs, ok := deletedRaw.([]int64)
	if !ok || len(deletedIDs) != 2 {
		t.Fatalf("expected 2 deleted_ids in Meta, got %#v", deletedRaw)
	}
}

func TestStartOrganizeInboxAsync_ProgressAndCompletion(t *testing.T) {
	now := time.Unix(1733630000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	spy := newSpyStorage(config.BackendCD2)
	mixed := spy.ensurePath("/dl")
	spy.ensurePath("/media/jav")
	spy.ensurePath("/media/cn")

	dCn := spy.addDir(mixed, "国产测试片", settledMtime)
	spy.addFile(dCn, "clip.mp4", 250*1024*1024, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/dl"
	cfg.JavLibrary = "/media/jav"
	cfg.CnLibrary = "/media/cn"
	cfg.Scraper.Enabled = false
	cfg.Translator.Enabled = false
	cfg.Translator.TranslateTitle = false
	cfg.Cover.Enabled = false
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	items := []InboxTargetItem{
		{
			SourceID:   dCn,
			SourceName: "国产测试片",
			InboxRef:   "/dl",
			RouteHint:  "mixed",
			IsDir:      true,
		},
	}

	snap, err := eng.StartOrganizeInboxAsync(items, true, false)
	if err != nil {
		t.Fatalf("StartOrganizeInboxAsync unexpected error: %v", err)
	}
	if !snap.Running || snap.Status != BgTaskRunning || snap.Total != 1 {
		t.Fatalf("expected Running=true snapshot, got %+v", snap)
	}
	if snap.Title != "收件箱模拟整理" {
		t.Fatalf("expected dry_run title '收件箱模拟整理', got %q", snap.Title)
	}

	eng.WaitBackground()

	final := eng.BgTasks().Get(BgKindInboxOrganize)
	if final.Running || final.Status != BgTaskDone {
		t.Fatalf("expected BgTaskDone, got %+v", final)
	}
	if final.Done != 1 || final.Succeeded != 1 || final.Failed != 0 {
		t.Fatalf("expected Done=1 Succeeded=1 Failed=0, got %+v", final)
	}
	if final.Meta["dry_run"] != true {
		t.Fatalf("expected dry_run=true in Meta, got %+v", final.Meta)
	}
	if _, ok := final.Meta["approved_source_ids"]; !ok {
		t.Fatalf("expected approved_source_ids in Meta, got %+v", final.Meta)
	}
	if _, ok := final.Meta["plan_ids"]; !ok {
		t.Fatalf("expected plan_ids in Meta, got %+v", final.Meta)
	}
	if td, ok := final.Meta["first_target_dir"].(string); !ok || strings.TrimSpace(td) == "" {
		t.Fatalf("expected non-empty first_target_dir in Meta, got %+v", final.Meta)
	}
}
