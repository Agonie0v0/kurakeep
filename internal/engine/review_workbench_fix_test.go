package engine

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func waitBgTaskDone(t *testing.T, eng *Engine, kind string, timeout time.Duration) BgTaskSnapshot {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		snap := eng.BgTasks().Get(kind)
		if !snap.Running && snap.Status != BgTaskIdle {
			return snap
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("background task %q did not finish within %s, last=%+v", kind, timeout, eng.BgTasks().Get(kind))
	return BgTaskSnapshot{}
}

func TestScanToWorkbenchDetailed_PrunesDeletedGhostItemsAndPreservesExisting(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1737000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	ms := newMockOfflineUploadStorage(config.Backend115)
	cnInbox := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/cn")
	articleRoot := ms.ensurePath("/Article")
	section := ms.addDir(articleRoot, "影像", settled)
	leaf := ms.addDir(section, "甲组", settled)

	normalGhostID := ms.addFile(cnInbox, "将被删除的普通文件.mp4", 60<<20, settled)
	normalKeepID := ms.addFile(cnInbox, "保留的普通文件.mp4", 60<<20, settled)
	articleGhostID := ms.addFile(leaf, "将被删除的Article文件.mp4", 60<<20, settled)
	articleKeepID := ms.addFile(leaf, "保留的Article文件.mp4", 60<<20, settled)

	database := newTestDB(t)
	saveEngineTestConfig(t, database, ms.mockStorage, func(c *config.AppConfig) {
		c.Backend = config.Backend115
		c.JavInbox = ""
		c.JavLibrary = ""
		c.CnInbox = cnInbox
		c.CnLibrary = "/library/cn"
		c.Article.Inbox = articleRoot
		c.Article.Rules = []config.ArticleRule{{Section: "影像", Category: "甲组", Target: "cn"}}
		c.Engine.DryRun = false
		c.Engine.MinVideoMB = 10
		c.Engine.MaxItemsPerRun = 20
	})

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	scanned1, pruned1, pending1, err := eng.ScanToWorkbenchDetailed(ctx)
	if err != nil {
		t.Fatalf("ScanToWorkbenchDetailed #1 error = %v", err)
	}
	if scanned1 != 4 || pruned1 != 0 || len(pending1) != 4 {
		t.Fatalf("ScanToWorkbenchDetailed #1 = (scanned=%d, pruned=%d, pending=%d), want (4, 0, 4)", scanned1, pruned1, len(pending1))
	}

	var normalGhostKey, articleGhostKey string
	for _, it := range pending1 {
		switch it.SourceID {
		case normalGhostID:
			normalGhostKey = it.SourceKey
		case articleGhostID:
			articleGhostKey = it.SourceKey
		}
	}
	if normalGhostKey == "" || articleGhostKey == "" {
		t.Fatalf("missing ghost keys in initial pending list: %+v", pending1)
	}

	// Delete 1 normal file and 1 Article file directly from cloud storage.
	if err := ms.Delete(ctx, []string{normalGhostID, articleGhostID}, nil, "test-delete"); err != nil {
		t.Fatalf("mock delete failed: %v", err)
	}

	_, pruned2, pending2, err := eng.ScanToWorkbenchDetailed(ctx)
	if err != nil {
		t.Fatalf("ScanToWorkbenchDetailed #2 error = %v", err)
	}
	if pruned2 != 2 {
		t.Fatalf("ScanToWorkbenchDetailed #2 pruned = %d, want 2", pruned2)
	}
	if len(pending2) != 2 {
		t.Fatalf("ScanToWorkbenchDetailed #2 pending count = %d, want 2; items=%+v", len(pending2), pending2)
	}

	gotIDs := []string{pending2[0].SourceID, pending2[1].SourceID}
	slices.Sort(gotIDs)
	wantIDs := []string{normalKeepID, articleKeepID}
	slices.Sort(wantIDs)
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("remaining pending IDs = %v, want %v", gotIDs, wantIDs)
	}

	// Must NOT pollute dismissed list!
	dismissed, err := database.ListReviewItems(ctx, "dismissed")
	if err != nil {
		t.Fatalf("ListReviewItems(dismissed) error = %v", err)
	}
	if len(dismissed) != 0 {
		t.Fatalf("deleted ghost items must NOT be marked dismissed, got %+v", dismissed)
	}

	// Associated organize_plans for deleted ghost items must be marked stale.
	for _, sk := range []string{normalGhostKey, articleGhostKey} {
		plans, pErr := database.ListOrganizePlans(ctx, 0, sk, 10)
		if pErr != nil || len(plans) == 0 {
			t.Fatalf("ListOrganizePlans(%q) = (%+v, %v)", sk, plans, pErr)
		}
		for _, p := range plans {
			if p.Status != planStatusStale {
				t.Fatalf("plan #%d for ghost %q has status %q, want %q", p.ID, sk, p.Status, planStatusStale)
			}
		}
	}
}

type flakyListDirStorage struct {
	*mockStorage
	failDirID    string
	failAfter    int32
	listDirCalls atomic.Int32
	transientErr error
}

func (f *flakyListDirStorage) ListDir(ctx context.Context, dirID string) ([]storage.Entry, error) {
	if dirID == f.failDirID {
		n := f.listDirCalls.Add(1)
		if n > f.failAfter {
			return nil, f.transientErr
		}
	}
	return f.mockStorage.ListDir(ctx, dirID)
}

func TestScanToWorkbenchDetailed_ConservativeOnTransientStorageError(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1737000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	base := newMockStorage(config.BackendCD2)
	cnInbox := base.ensurePath("/inbox/cn")
	base.ensurePath("/library/cn")
	fileID := base.addFile(cnInbox, "网络抖动保留条目.mp4", 60<<20, settled)

	flaky := &flakyListDirStorage{
		mockStorage:  base,
		failDirID:    cnInbox,
		failAfter:    99,
		transientErr: errors.New("upstream 503 service temporarily unavailable"),
	}

	database := newTestDB(t)
	saveEngineTestConfig(t, database, base, func(c *config.AppConfig) {
		c.Backend = config.BackendCD2
		c.JavInbox = ""
		c.JavLibrary = ""
		c.CnInbox = "/inbox/cn"
		c.CnLibrary = "/library/cn"
		c.Engine.MinVideoMB = 10
	})

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return flaky, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// First scan populates pending item.
	scanned1, pruned1, pending1, err := eng.ScanToWorkbenchDetailed(ctx)
	if err != nil || scanned1 != 1 || pruned1 != 0 || len(pending1) != 1 {
		t.Fatalf("Scan #1 = (scanned=%d, pruned=%d, len=%d, err=%v)", scanned1, pruned1, len(pending1), err)
	}

	// On second scan, allow the first ListDir (inbox collection) to succeed,
	// then fail the subsequent ListDir (ghost verification) with a transient 503 error.
	flaky.listDirCalls.Store(0)
	flaky.failAfter = 1

	_, pruned2, pending2, err := eng.ScanToWorkbenchDetailed(ctx)
	if err != nil {
		t.Fatalf("Scan #2 unexpected error = %v", err)
	}
	if pruned2 != 0 || len(pending2) != 1 || pending2[0].SourceID != fileID {
		t.Fatalf("transient storage error must NOT prune pending items: pruned=%d pending=%+v", pruned2, pending2)
	}
}

func TestRescrapeReviewItemDetailed_HealsMildSnapshotDrift(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1737000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	t.Run("article_file_mtime_drift_heals_without_deadlock", func(t *testing.T) {
		ms := newMockOfflineUploadStorage(config.Backend115)
		articleRoot := ms.ensurePath("/Article")
		section := ms.addDir(articleRoot, "影像", settled)
		leaf := ms.addDir(section, "未映射", settled)
		ms.ensurePath("/library/cn")
		fileID := ms.addFile(leaf, "www.98T.la@丝足玩家V6.MP4", 80<<20, settled)

		database := newTestDB(t)
		saveEngineTestConfig(t, database, ms.mockStorage, func(c *config.AppConfig) {
			c.Backend = config.Backend115
			c.CnInbox, c.JavInbox, c.JavLibrary = "", "", ""
			c.CnLibrary = "/library/cn"
			c.Article.Inbox = articleRoot
			c.Article.Rules = nil // Unmapped -> scans as draft 待分类
			c.Engine.DryRun = false
			c.Engine.MinVideoMB = 10
			c.Engine.MaxItemsPerRun = 10
		})

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		_, _, pending, err := eng.ScanToWorkbenchDetailed(ctx)
		if err != nil || len(pending) != 1 {
			t.Fatalf("ScanToWorkbenchDetailed = (%+v, %v)", pending, err)
		}
		item := pending[0]

		// Simulate cloud mtime drift on the Article file (would previously deadlock with ErrPlanStale).
		ms.mu.Lock()
		ms.nodes[fileID].mtime = settled + 120
		ms.mu.Unlock()

		updated, err := eng.RescrapeReviewItemDetailed(ctx, item.ID, ReviewRescrapeOptions{
			PlanID:    item.PlanID,
			MediaType: "cn",
		})
		if err != nil {
			t.Fatalf("RescrapeReviewItemDetailed should heal mtime drift, got error = %v", err)
		}
		if updated.ManualType != "cn" || updated.PlanStatus != planStatusPlanned {
			t.Fatalf("expected planned cn item after heal, got type=%q status=%q reason=%q", updated.ManualType, updated.PlanStatus, updated.Reason)
		}
		if path.Base(updated.PreviewTargetDir) != "丝足玩家" {
			t.Fatalf("expected cleaned series dir 丝足玩家, got %q", updated.PreviewTargetDir)
		}

		hist, err := eng.ApproveReviewItemVersion(ctx, updated.ID, false, updated.PlanID)
		if err != nil || hist == nil {
			t.Fatalf("ApproveReviewItemVersion after heal failed: hist=%+v err=%v", hist, err)
		}
	})

	t.Run("dir_sibling_arrival_heals_and_deleted_file_rejects", func(t *testing.T) {
		ms := newMockStorage(config.BackendCD2)
		cnInbox := ms.ensurePath("/inbox/cn")
		ms.ensurePath("/library/cn")
		workDir := ms.addDir(cnInbox, "合集测试目录", settled)
		ms.addFile(workDir, "01.mp4", 80<<20, settled)
		singleFile := ms.addFile(cnInbox, "独立文件测试.mp4", 80<<20, settled)

		database := newTestDB(t)
		saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
			c.Backend = config.BackendCD2
			c.JavInbox, c.JavLibrary = "", ""
			c.CnInbox = "/inbox/cn"
			c.CnLibrary = "/library/cn"
			c.Engine.MinVideoMB = 10
		})

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		_, _, pending, err := eng.ScanToWorkbenchDetailed(ctx)
		if err != nil || len(pending) != 2 {
			t.Fatalf("ScanToWorkbenchDetailed = (%+v, %v)", pending, err)
		}
		var dirItem, fileItem *struct{ id, planID int64 }
		for _, p := range pending {
			if p.SourceID == workDir {
				dirItem = &struct{ id, planID int64 }{p.ID, p.PlanID}
			} else if p.SourceID == singleFile {
				fileItem = &struct{ id, planID int64 }{p.ID, p.PlanID}
			}
		}

		// Add a new sibling video inside workDir -> Rescrape should self-heal.
		ms.addFile(workDir, "02.mp4", 90<<20, settled+60)
		updatedDir, err := eng.RescrapeReviewItemDetailed(ctx, dirItem.id, ReviewRescrapeOptions{
			PlanID:      dirItem.planID,
			MediaType:   "cn",
			ManualTitle: "合集修订标题",
		})
		if err != nil {
			t.Fatalf("RescrapeReviewItemDetailed(dir sibling arrival) failed: %v", err)
		}
		if updatedDir.PlanStatus != planStatusPlanned || !strings.Contains(updatedDir.PreviewFilesJSON, "02.mp4") {
			t.Fatalf("expected healed dir plan containing 02.mp4, got status=%q files=%s", updatedDir.PlanStatus, updatedDir.PreviewFilesJSON)
		}

		// Delete singleFile from cloud storage -> Rescrape MUST fail with ErrPlanStale and preserve PlanID.
		_ = ms.Delete(ctx, []string{singleFile}, nil, "test-delete")
		if _, err := eng.RescrapeReviewItemDetailed(ctx, fileItem.id, ReviewRescrapeOptions{
			PlanID:    fileItem.planID,
			MediaType: "cn",
		}); !errors.Is(err, ErrPlanStale) {
			t.Fatalf("deleted single file rescrape expected ErrPlanStale, got %v", err)
		}
		afterErr, err := database.GetReviewItem(ctx, fileItem.id)
		if err != nil || afterErr.PlanID != fileItem.planID {
			t.Fatalf("failed rescrape must preserve PlanID=%d, got %+v err=%v", fileItem.planID, afterErr, err)
		}
	})
}

func TestStartBatchAssignReviewAsync_ArticleUnclassifiedToCNAndApproveBatch(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1737000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	ms := newMockOfflineUploadStorage(config.Backend115)
	articleRoot := ms.ensurePath("/Article")
	section := ms.addDir(articleRoot, "影像", settled)
	leaf := ms.addDir(section, "未分类目录", settled)
	ms.ensurePath("/library/cn")

	ms.addFile(leaf, "www.98T.la@丝足玩家V6.MP4", 120<<20, settled)
	ms.addFile(leaf, "hhd800.com@极品女神温泉旅行.mp4", 130<<20, settled)
	ms.addFile(leaf, "糖心Vlog 小猫咪的日常.mkv", 140<<20, settled)

	database := newTestDB(t)
	saveEngineTestConfig(t, database, ms.mockStorage, func(c *config.AppConfig) {
		c.Backend = config.Backend115
		c.CnInbox, c.JavInbox, c.JavLibrary = "", "", ""
		c.CnLibrary = "/library/cn"
		c.Article.Inbox = articleRoot
		c.Article.Rules = nil // Unmapped category -> scans as 待分类 draft
		c.Engine.DryRun = false
		c.Engine.MinVideoMB = 10
		c.Engine.MaxItemsPerRun = 10
		c.Engine.DuplicateIntercept = false
	})

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	scanned, pruned, pending, err := eng.ScanToWorkbenchDetailed(ctx)
	if err != nil {
		t.Fatalf("ScanToWorkbenchDetailed error = %v", err)
	}
	if scanned != 3 || pruned != 0 || len(pending) != 3 {
		t.Fatalf("initial scan = (scanned=%d, pruned=%d, pending=%d), want (3, 0, 3)", scanned, pruned, len(pending))
	}

	ids := make([]int64, 0, len(pending))
	for _, it := range pending {
		if it.DetectedType != "" || it.PlanStatus != planStatusDraft {
			t.Fatalf("expected unclassified draft item before batch assign, got %+v", it)
		}
		ids = append(ids, it.ID)
	}

	// Pass duplicate ID to also verify deduplication.
	startSnap, err := eng.StartBatchAssignReviewAsync(append(ids, ids[0]), "cn", "")
	if err != nil {
		t.Fatalf("StartBatchAssignReviewAsync error = %v", err)
	}
	if startSnap.Kind != BgKindReviewBatchAssign || startSnap.Total != 3 {
		t.Fatalf("unexpected start snapshot: %+v", startSnap)
	}

	doneSnap := waitBgTaskDone(t, eng, BgKindReviewBatchAssign, 10*time.Second)
	if doneSnap.Status != BgTaskDone || doneSnap.Succeeded != 3 || doneSnap.Failed != 0 || doneSnap.Skipped != 0 {
		t.Fatalf("unexpected finished batch assign snapshot: %+v", doneSnap)
	}

	updatedPending, err := database.ListReviewItems(ctx, "pending")
	if err != nil || len(updatedPending) != 3 {
		t.Fatalf("ListReviewItems after batch assign = (%d, %v)", len(updatedPending), err)
	}

	planIDs := make(map[int64]int64, len(updatedPending))
	foundSizu := false
	for _, it := range updatedPending {
		if it.ManualType != "cn" {
			t.Fatalf("item #%d (%s) ManualType = %q, want cn", it.ID, it.SourceName, it.ManualType)
		}
		if it.PlanStatus != planStatusPlanned {
			t.Fatalf("item #%d (%s) PlanStatus = %q, want planned (reason=%q)", it.ID, it.SourceName, it.PlanStatus, it.Reason)
		}
		if it.PlanID <= 0 {
			t.Fatalf("item #%d (%s) has invalid PlanID=%d", it.ID, it.SourceName, it.PlanID)
		}
		if it.SourceName == "www.98T.la@丝足玩家V6.MP4" {
			foundSizu = true
			if path.Base(it.PreviewTargetDir) != "丝足玩家" {
				t.Fatalf("expected ad prefix & V6 stripped to 丝足玩家, got PreviewTargetDir=%q", it.PreviewTargetDir)
			}
		}
		planIDs[it.ID] = it.PlanID
	}
	if !foundSizu {
		t.Fatal("did not find www.98T.la@丝足玩家V6.MP4 in updated pending items")
	}

	// Immediately approve all 3 items in batch using their generated PlanIDs.
	approved, failed, errs := eng.ApproveReviewBatchVersions(ctx, ids, false, planIDs)
	if approved != 3 || failed != 0 || len(errs) != 0 {
		t.Fatalf("ApproveReviewBatchVersions = (approved=%d, failed=%d, errs=%v), want (3, 0, [])", approved, failed, errs)
	}

	if got := testNames(ms.listChildrenByPath("/library/cn/丝足玩家")); !slices.Equal(got, []string{"06.mp4"}) {
		t.Fatalf("organized 丝足玩家 files = %v, want [06.mp4]", got)
	}

	// Re-approving the already-applied items in batch should skip them gracefully instead of reporting failures.
	reApproved, reFailed, reErrs := eng.ApproveReviewBatchVersions(ctx, ids, false, planIDs)
	if reApproved != 0 || reFailed != 0 || len(reErrs) != 0 {
		t.Fatalf("re-approving already-applied batch = (approved=%d, failed=%d, errs=%v), want (0, 0, [])", reApproved, reFailed, reErrs)
	}
}

func TestStartBatchReplanReviewAsync_UpdatesOldPlansAndSkipsUnclassified(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1735200000, 0)
	settled := now.Add(-2 * time.Hour).Unix()

	ms := newMockStorage(config.BackendCD2)
	articleRoot := ms.ensurePath("/115open/kurakeep/Article")
	sec := ms.addDir(articleRoot, "综合讨论区", settled)
	leaf := ms.addDir(sec, "情色分享", settled)
	ms.ensurePath("/library/cn")

	ms.addFile(leaf, "www.98T.la@丝足玩家V82.mp4", 120<<20, settled)
	ms.addFile(leaf, "www.98T.la@丝足玩家V63.mp4", 110<<20, settled)
	ms.addFile(leaf, "未分类文件.mp4", 100<<20, settled)

	database := newTestDB(t)
	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Backend = config.BackendCD2
		c.CnInbox, c.JavInbox, c.JavLibrary = "", "", ""
		c.CnLibrary = "/library/cn"
		c.Article.Inbox = articleRoot
		c.Article.Rules = nil
		c.Engine.DryRun = false
		c.Engine.MinVideoMB = 10
		c.Engine.DuplicateIntercept = false
	})

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	_, _, pending, err := eng.ScanToWorkbenchDetailed(ctx)
	if err != nil || len(pending) != 3 {
		t.Fatalf("ScanToWorkbenchDetailed = (%d, %v)", len(pending), err)
	}

	var classifiedIDs, allIDs []int64
	for _, it := range pending {
		allIDs = append(allIDs, it.ID)
		if strings.Contains(it.SourceName, "丝足玩家") {
			classifiedIDs = append(classifiedIDs, it.ID)
		}
	}

	// Assign the two 丝足玩家 items to cn, then simulate legacy v2.6.1 target paths stored on their snapshots.
	if _, err := eng.StartBatchAssignReviewAsync(classifiedIDs, "cn", ""); err != nil {
		t.Fatalf("StartBatchAssignReviewAsync error = %v", err)
	}
	waitBgTaskDone(t, eng, BgKindReviewBatchAssign, 10*time.Second)

	// Replan all 3 items: the 2 classified cn items recalculate cleanly into /library/cn/丝足玩家,
	// and the 1 unclassified item is skipped without error.
	snap, err := eng.StartBatchReplanReviewAsync(allIDs)
	if err != nil {
		t.Fatalf("StartBatchReplanReviewAsync error = %v", err)
	}
	if snap.Meta["mode"] != "replan" {
		t.Fatalf("expected replan meta mode, got %+v", snap.Meta)
	}
	done := waitBgTaskDone(t, eng, BgKindReviewBatchAssign, 10*time.Second)
	if done.Status != BgTaskDone || done.Succeeded != 2 || done.Skipped != 1 || done.Failed != 0 {
		t.Fatalf("unexpected replan result: %+v", done)
	}

	after, err := database.ListReviewItems(ctx, "pending")
	if err != nil {
		t.Fatalf("ListReviewItems: %v", err)
	}
	for _, it := range after {
		if strings.Contains(it.SourceName, "丝足玩家") {
			if it.PreviewTargetDir != "/library/cn/丝足玩家" {
				t.Fatalf("item %s PreviewTargetDir = %q, want /library/cn/丝足玩家", it.SourceName, it.PreviewTargetDir)
			}
		}
	}
}
