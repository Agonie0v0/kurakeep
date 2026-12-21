package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// countingCancelStorage wraps mockStorage to count ListDir calls per parent directory
// and optionally cancel a context after a configured number of Mkdir or Move operations.
type countingCancelStorage struct {
	*mockStorage
	trackMu          sync.Mutex
	listDirCalls     map[string]int
	mkdirCount       int
	moveCount        int
	cancelAfterMkdir int
	cancelAfterMove  int
	cancelFn         context.CancelFunc
}

func newCountingCancelStorage(ms *mockStorage) *countingCancelStorage {
	return &countingCancelStorage{
		mockStorage:  ms,
		listDirCalls: make(map[string]int),
	}
}

func (c *countingCancelStorage) resetListDirCounts() {
	c.trackMu.Lock()
	defer c.trackMu.Unlock()
	c.listDirCalls = make(map[string]int)
}

func (c *countingCancelStorage) listDirCount(dirID string) int {
	c.trackMu.Lock()
	defer c.trackMu.Unlock()
	return c.listDirCalls[dirID]
}

func (c *countingCancelStorage) ListDir(ctx context.Context, dirID string) ([]storage.Entry, error) {
	c.trackMu.Lock()
	c.listDirCalls[dirID]++
	c.trackMu.Unlock()
	return c.mockStorage.ListDir(ctx, dirID)
}

func (c *countingCancelStorage) Mkdir(ctx context.Context, parentID, name string, pacer *storage.Pacer) (string, error) {
	id, err := c.mockStorage.Mkdir(ctx, parentID, name, pacer)
	if err != nil {
		return id, err
	}
	c.trackMu.Lock()
	c.mkdirCount++
	shouldCancel := c.cancelAfterMkdir > 0 && c.mkdirCount >= c.cancelAfterMkdir && c.cancelFn != nil
	fn := c.cancelFn
	c.trackMu.Unlock()
	if shouldCancel {
		fn()
	}
	return id, nil
}

func (c *countingCancelStorage) Move(ctx context.Context, fileID, targetDirID string, pacer *storage.Pacer) error {
	err := c.mockStorage.Move(ctx, fileID, targetDirID, pacer)
	if err != nil {
		return err
	}
	c.trackMu.Lock()
	c.moveCount++
	shouldCancel := c.cancelAfterMove > 0 && c.moveCount >= c.cancelAfterMove && c.cancelFn != nil
	fn := c.cancelFn
	c.trackMu.Unlock()
	if shouldCancel {
		fn()
	}
	return nil
}

func TestRollbackAfterCancel_CD2MkdirAndMoveCapturesIdentityAndReverts(t *testing.T) {
	t.Run("direct_cancelled_ctx_and_parent_listdir_cache", func(t *testing.T) {
		ctx := context.Background()
		now := time.Unix(1735000000, 0)
		ms := newMockStorage(config.BackendCD2)
		ms.strictMissingDirs = true
		client := newCountingCancelStorage(ms)

		srcParent := ms.ensurePath("/inbox/cn/Nana taipei")
		baseTarget := ms.ensurePath("/media/OnlyFans/Nana taipei")

		const numDirs = 10
		actions := make([]db.RunAction, 0, numDirs+2)
		createdDirs := make([]string, 0, numDirs)
		seq := 1
		for i := 1; i <= numDirs; i++ {
			subName := fmt.Sprintf("clip-%02d", i)
			subID := ms.addDir(baseTarget, subName, now.Unix())
			createdDirs = append(createdDirs, subID)
			actions = append(actions, db.RunAction{
				Seq:        seq,
				ActionType: "mkdir",
				Backend:    config.BackendCD2,
				DstID:      subID,
				ParentID:   baseTarget,
				NewName:    subName,
			})
			seq++
		}

		const clipSize = int64(25 << 20)
		clipMtime := now.Add(-time.Hour).Unix()
		f1Dst := ms.addFile(createdDirs[0], "video-01.mp4", clipSize, clipMtime)
		f2Dst := ms.addFile(createdDirs[1], "video-02.mp4", clipSize+1024, clipMtime+60)
		actions = append(actions,
			db.RunAction{
				Seq:        seq,
				ActionType: "move",
				Backend:    config.BackendCD2,
				SrcID:      srcParent + "/video-01.mp4",
				DstID:      f1Dst,
				ParentID:   srcParent,
				OldName:    "video-01.mp4",
				NewName:    "video-01.mp4",
			},
			db.RunAction{
				Seq:        seq + 1,
				ActionType: "move",
				Backend:    config.BackendCD2,
				SrcID:      srcParent + "/video-02.mp4",
				DstID:      f2Dst,
				ParentID:   srcParent,
				OldName:    "video-02.mp4",
				NewName:    "video-02.mp4",
			},
		)

		database := newTestDB(t)
		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.CnInbox = "/inbox/cn"
		cfg.CnLibrary = "/media/OnlyFans"
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return client, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		client.resetListDirCounts()
		cancelledCtx, cancel := context.WithCancel(ctx)
		cancel()

		const runID = 9001
		eng.recordRunActions(cancelledCtx, cfg, client, runID, 0, actions)

		if got := client.listDirCount(baseTarget); got != 1 {
			t.Fatalf("ListDir(%s) called %d times during identity capture for %d sibling mkdirs, want 1", baseTarget, got, numDirs)
		}

		// Verify missing parent directory is also cached once instead of queried N times.
		client.resetListDirCounts()
		missingActions := make([]db.RunAction, 0, 5)
		for i := 1; i <= 5; i++ {
			missingActions = append(missingActions, db.RunAction{
				Seq:        i,
				ActionType: "mkdir",
				Backend:    config.BackendCD2,
				DstID:      fmt.Sprintf("/media/OnlyFans/NoSuchParent/dir-%02d", i),
			})
		}
		_ = buildRunActionMetas(ctx, cfg, client, missingActions, nil)
		if got := client.listDirCount("/media/OnlyFans/NoSuchParent"); got != 1 {
			t.Fatalf("ListDir(missing parent) called %d times for 5 actions, want 1", got)
		}

		recorded, err := database.ListRunActions(ctx, runID)
		if err != nil {
			t.Fatalf("ListRunActions err = %v", err)
		}
		if len(recorded) != len(actions) {
			t.Fatalf("recorded actions = %d, want %d", len(recorded), len(actions))
		}
		wantInstance := storageInstanceID(cfg, client)
		if wantInstance == "" {
			t.Fatal("expected non-empty CD2 storage instance id")
		}
		for _, act := range recorded {
			m := v202ActionMeta(t, act)
			if !m.IdentityCaptured {
				t.Fatalf("action #%d (%s %s) IdentityCaptured=false, meta=%+v", act.ID, act.ActionType, act.DstID, m)
			}
			if m.StorageInstanceID != wantInstance {
				t.Fatalf("action #%d StorageInstanceID=%q, want %q", act.ID, m.StorageInstanceID, wantInstance)
			}
			if act.ActionType == "mkdir" {
				if !m.IsDir || !m.RecordedCreation {
					t.Fatalf("mkdir action #%d meta=%+v, want IsDir=true and RecordedCreation=true", act.ID, m)
				}
			} else if act.ActionType == "move" {
				if m.IsDir || m.Size <= 0 || m.Mtime <= 0 {
					t.Fatalf("move action #%d meta=%+v, want non-dir file identity with size & mtime", act.ID, m)
				}
			}
		}

		rb, err := eng.RollbackRun(ctx, runID)
		if err != nil {
			t.Fatalf("RollbackRun err = %v", err)
		}
		if !rb.OK || rb.Failed != 0 || rb.Reverted != len(actions) || len(rb.Errors) != 0 {
			t.Fatalf("RollbackRun = %+v, want OK=true Failed=0 Reverted=%d", rb, len(actions))
		}
		for _, dirID := range createdDirs {
			if ms.exists(dirID) {
				t.Fatalf("created dir %s still exists after rollback", dirID)
			}
		}
		for _, restored := range []string{srcParent + "/video-01.mp4", srcParent + "/video-02.mp4"} {
			if !ms.exists(restored) {
				t.Fatalf("moved file %s was not restored to source parent", restored)
			}
		}
	})

	t.Run("execute_storage_plan_cancel_mid_run_and_rollback", func(t *testing.T) {
		ctx := context.Background()
		now := time.Unix(1735000000, 0)
		ms := newMockStorage(config.BackendCD2)
		ms.strictMissingDirs = true
		client := newCountingCancelStorage(ms)

		inboxDir := ms.ensurePath("/inbox/cn/Nana taipei")
		ms.ensurePath("/media/OnlyFans")
		moves := make([]fileMovePlan, 0, 8)
		for i := 1; i <= 8; i++ {
			name := fmt.Sprintf("ep-%02d.mp4", i)
			fid := ms.addFile(inboxDir, name, 20<<20, now.Add(-time.Hour).Unix())
			moves = append(moves, fileMovePlan{
				Source:     storage.Entry{ID: fid, Name: name, Size: 20 << 20, Mtime: now.Add(-time.Hour).Unix()},
				SubDir:     fmt.Sprintf("sub-%02d", i),
				TargetName: name,
			})
		}

		database := newTestDB(t)
		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.CnInbox = "/inbox/cn"
		cfg.CnLibrary = "/media/OnlyFans"
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return client, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		runCtx, runCancel := context.WithCancel(ctx)
		defer runCancel()
		client.cancelAfterMkdir = 5 // 1 parent dir ("Nana taipei") + 4 subdirs ("sub-01".."sub-04")
		client.cancelFn = runCancel

		const runID = 9002
		entry := storage.Entry{ID: inboxDir, Name: "Nana taipei", IsDir: true}
		plan := &resourcePlan{
			MediaType:      "cn",
			OrganizeMode:   config.OrganizeModeMove,
			RelDir:         "Nana taipei",
			TargetDir:      "/media/OnlyFans/Nana taipei",
			SourceParentID: "/inbox/cn",
			Moves:          moves,
		}
		pacer := eng.newPacerWithBackoff(runCtx, cfg, false, nil)
		execRes, execErr := eng.executeStoragePlan(runCtx, cfg, client, pacer, entry, "/media/OnlyFans", plan, runID, nil)
		if execErr == nil {
			t.Fatal("expected executeStoragePlan to stop after cancellation")
		}
		if runCtx.Err() != context.Canceled {
			t.Fatalf("runCtx.Err() = %v, want context.Canceled", runCtx.Err())
		}
		if len(execRes.Actions) != 5 {
			t.Fatalf("expected 5 partial mkdir actions before cancellation, got %d: %+v", len(execRes.Actions), execRes.Actions)
		}

		client.resetListDirCounts()
		eng.recordRunActions(runCtx, cfg, client, runID, 0, execRes.Actions)

		if got := client.listDirCount("/media/OnlyFans/Nana taipei"); got != 1 {
			t.Fatalf("ListDir(/media/OnlyFans/Nana taipei) called %d times during recordRunActions, want 1", got)
		}

		recorded, err := database.ListRunActions(ctx, runID)
		if err != nil || len(recorded) != 5 {
			t.Fatalf("ListRunActions = (%d, %v), want 5", len(recorded), err)
		}
		for _, act := range recorded {
			m := v202ActionMeta(t, act)
			if !m.IdentityCaptured || !m.RecordedCreation || !m.IsDir || m.StorageInstanceID == "" {
				t.Fatalf("cancelled mkdir action #%d meta=%+v, want full captured dir identity", act.ID, m)
			}
		}

		rb, err := eng.RollbackRun(ctx, runID)
		if err != nil {
			t.Fatalf("RollbackRun err = %v", err)
		}
		if !rb.OK || rb.Failed != 0 || rb.Reverted != 5 || len(rb.Errors) != 0 {
			t.Fatalf("RollbackRun = %+v, want OK=true Failed=0 Reverted=5", rb)
		}
		if ms.exists("/media/OnlyFans/Nana taipei") {
			t.Fatal("expected /media/OnlyFans/Nana taipei and all subdirs to be removed on rollback")
		}
	})

	t.Run("run_once_cancel_mid_run_marks_snapshot_failed_and_rollbacks", func(t *testing.T) {
		ctx := context.Background()
		now := time.Unix(1735000000, 0)
		ms := newMockStorage(config.BackendCD2)
		ms.strictMissingDirs = true
		client := newCountingCancelStorage(ms)

		inboxRoot := ms.ensurePath("/inbox/cn")
		ms.ensurePath("/media/OnlyFans")
		pkgDir := ms.addDir(inboxRoot, "OnlyFans - CreatorA", now.Add(-time.Hour).Unix())
		// Put multiple nested dated subfolders inside pkgDir so CN hierarchical bucketing
		// creates multiple subdirectories under the target directory.
		for i := 1; i <= 5; i++ {
			sub := ms.addDir(pkgDir, fmt.Sprintf("2025-01-0%d 作品%d", i, i), now.Add(-time.Hour).Unix())
			ms.addFile(sub, fmt.Sprintf("part-%02d.mp4", i), 50<<20, now.Add(-time.Hour).Unix())
		}

		database := newTestDB(t)
		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "test-token"
		cfg.CnInbox = "/inbox/cn"
		cfg.CnLibrary = "/media/OnlyFans"
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 1
		cfg.Engine.SettleMinutes = 5
		cfg.Cover.Enabled = false
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = false
		cfg.Scraper.Enabled = false
		for i := range cfg.Categories {
			if cfg.Categories[i].ID == "cn" {
				cfg.Categories[i].OrganizeMode = config.OrganizeModeMove
				cfg.Categories[i].InboxDir = "/inbox/cn"
				cfg.Categories[i].LibraryDir = "/media/OnlyFans"
			}
		}
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return client, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		runCtx, runCancel := context.WithCancel(ctx)
		defer runCancel()
		client.cancelAfterMkdir = 2
		client.cancelFn = runCancel

		rec, runErr := eng.RunOnce(runCtx, nil, "manual")
		if rec == nil || rec.ID <= 0 {
			t.Fatalf("expected run record even on cancel, got rec=%+v err=%v", rec, runErr)
		}

		// Verify organize plan snapshot was marked "failed" despite cancelled context.
		plans, err := database.ListOrganizePlans(ctx, rec.ID, "", 10)
		if err != nil {
			t.Fatalf("ListOrganizePlans err = %v", err)
		}
		if len(plans) == 0 {
			t.Fatal("expected at least one organize plan snapshot for cancelled run")
		}
		if plans[0].Status != "failed" {
			t.Fatalf("organize plan snapshot status = %q, want \"failed\"", plans[0].Status)
		}

		recorded, err := database.ListRunActions(ctx, rec.ID)
		if err != nil {
			t.Fatalf("ListRunActions err = %v", err)
		}
		if len(recorded) < 2 {
			t.Fatalf("expected >=2 recorded actions before cancel, got %d: %+v", len(recorded), recorded)
		}
		for _, act := range recorded {
			m := v202ActionMeta(t, act)
			if !m.IdentityCaptured || m.StorageInstanceID == "" {
				t.Fatalf("action #%d (%s %s) missing identity after cancel: %+v", act.ID, act.ActionType, act.DstID, m)
			}
			if act.ActionType == "mkdir" && !m.RecordedCreation {
				t.Fatalf("mkdir action #%d (%s) missing RecordedCreation: %+v", act.ID, act.DstID, m)
			}
		}

		rb, err := eng.RollbackRun(ctx, rec.ID)
		if err != nil {
			t.Fatalf("RollbackRun err = %v", err)
		}
		if !rb.OK || rb.Failed != 0 || rb.Reverted != len(recorded) || len(rb.Errors) != 0 {
			t.Fatalf("RollbackRun = %+v, want OK=true Failed=0 Reverted=%d", rb, len(recorded))
		}
		for _, act := range recorded {
			if act.ActionType == "mkdir" && ms.exists(act.DstID) {
				t.Fatalf("created dir %s still exists after rollback", act.DstID)
			}
		}
	})
}

func TestRollbackAfterCancel_LocalFileCapturesSHA256AndReverts(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "inbox", "cn", "pkg")
	libDir := filepath.Join(tmp, "library", "cn")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}
	payload := []byte("kurakeep-local-cancel-rollback-video-content")
	srcFile := filepath.Join(srcDir, "demo.mp4")
	if err := os.WriteFile(srcFile, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	lc, err := storage.NewLocalClient(tmp)
	if err != nil {
		t.Fatal(err)
	}
	dstDirID, err := lc.Mkdir(ctx, "/library/cn", "target-dir", nil)
	if err != nil {
		t.Fatalf("Mkdir err = %v", err)
	}
	if err := lc.Move(ctx, "/inbox/cn/pkg/demo.mp4", dstDirID, nil); err != nil {
		t.Fatalf("Move err = %v", err)
	}
	dstFileID := dstDirID + "/demo.mp4"

	database := newTestDB(t)
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = tmp
	cfg.CnInbox = "/inbox/cn"
	cfg.CnLibrary = "/library/cn"
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
		WithOpDelayOverride(0, 0),
	)

	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()

	const runID = 9003
	actions := []db.RunAction{
		{
			Seq:        1,
			ActionType: "mkdir",
			Backend:    config.BackendLocal,
			DstID:      dstDirID,
			ParentID:   "/library/cn",
			NewName:    "target-dir",
		},
		{
			Seq:        2,
			ActionType: "move",
			Backend:    config.BackendLocal,
			SrcID:      "/inbox/cn/pkg/demo.mp4",
			DstID:      dstFileID,
			ParentID:   "/inbox/cn/pkg",
			OldName:    "demo.mp4",
			NewName:    "demo.mp4",
		},
	}
	eng.recordRunActions(cancelledCtx, cfg, lc, runID, 0, actions)

	recorded, err := database.ListRunActions(ctx, runID)
	if err != nil || len(recorded) != 2 {
		t.Fatalf("ListRunActions = (%d, %v), want 2", len(recorded), err)
	}
	mkdirMeta := v202ActionMeta(t, recorded[0])
	if !mkdirMeta.IdentityCaptured || !mkdirMeta.IsDir || !mkdirMeta.RecordedCreation {
		t.Fatalf("mkdir meta = %+v, want IdentityCaptured=true IsDir=true RecordedCreation=true", mkdirMeta)
	}
	moveMeta := v202ActionMeta(t, recorded[1])
	if !moveMeta.IdentityCaptured || moveMeta.IsDir {
		t.Fatalf("move meta = %+v, want IdentityCaptured=true IsDir=false", moveMeta)
	}
	if !storage.IsContentHash(moveMeta.Fingerprint) {
		t.Fatalf("move meta Fingerprint = %q, want valid sha256 content hash", moveMeta.Fingerprint)
	}

	rb, err := eng.RollbackRun(ctx, runID)
	if err != nil {
		t.Fatalf("RollbackRun err = %v", err)
	}
	if !rb.OK || rb.Failed != 0 || rb.Reverted != 2 || len(rb.Errors) != 0 {
		t.Fatalf("RollbackRun = %+v, want OK=true Failed=0 Reverted=2", rb)
	}
	got, err := os.ReadFile(srcFile)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("restored local file = (%q, %v), want %q", got, err, payload)
	}
	if _, err := os.Stat(filepath.Join(libDir, "target-dir")); !os.IsNotExist(err) {
		t.Fatalf("expected target-dir to be removed on rollback, stat err = %v", err)
	}
}

func TestUpdateOrganizePlanSnapshotStatus_SucceedsWithCancelledContext(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	eng := New(database, NewHub())

	rec := &db.OrganizePlanRecord{
		RunID:        9004,
		SourceKey:    "cd2:cn:/inbox/cn/item",
		CategoryID:   "cn",
		OrganizeMode: config.OrganizeModeMove,
		Status:       "executing",
		SourcePath:   "/inbox/cn/item",
		TargetDir:    "/media/OnlyFans/item",
		PlanJSON:     `{"version":3}`,
	}
	if err := database.SaveOrganizePlan(ctx, rec); err != nil {
		t.Fatalf("SaveOrganizePlan err = %v", err)
	}

	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()

	eng.updateOrganizePlanSnapshotStatus(cancelledCtx, rec.ID, "failed")

	got, err := database.GetOrganizePlan(ctx, rec.ID)
	if err != nil {
		t.Fatalf("GetOrganizePlan err = %v", err)
	}
	if got.Status != "failed" {
		t.Fatalf("plan status = %q, want \"failed\"", got.Status)
	}
}
