package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

type hookListClient struct {
	*storage.LocalClient
	targetDir string
	atCall    int
	calls     int
	onList    func()
}

func (c *hookListClient) ListDir(ctx context.Context, id string) ([]storage.Entry, error) {
	list, err := c.LocalClient.ListDir(ctx, id)
	if err == nil && id == c.targetDir {
		c.calls++
		if c.calls == c.atCall && c.onList != nil {
			fn := c.onList
			c.onList = nil
			fn()
		}
	}
	return list, err
}

type hookResolveClient struct {
	*storage.LocalClient
	watchDir  string
	listed    bool
	targetRef string
	onResolve func()
}

func (c *hookResolveClient) ListDir(ctx context.Context, id string) ([]storage.Entry, error) {
	list, err := c.LocalClient.ListDir(ctx, id)
	if err == nil && id == c.watchDir {
		c.listed = true
	}
	return list, err
}

func (c *hookResolveClient) ResolveDir(ctx context.Context, ref string) (string, error) {
	if ref == c.targetRef && c.listed && c.onResolve != nil {
		fn := c.onResolve
		c.onResolve = nil
		fn()
	}
	return c.LocalClient.ResolveDir(ctx, ref)
}

func TestV204Issue03_InitialHashProtectsSameSizeSameMtimeSwap(t *testing.T) {
	t.Run("no_video_dir_swap_before_second_list", func(t *testing.T) {
		ctx := t.Context()
		eng, cfg, target := reviewFixture(t, "pack/SSIS-001.mp4", false)
		videoOS := v202OSPath(cfg.LocalRoot, target.SourceID)
		if err := os.Remove(videoOS); err != nil {
			t.Fatal(err)
		}
		promoOS := filepath.Join(filepath.Dir(videoOS), "promo.url")
		ts := time.Unix(target.Mtime, 0)
		writeSameStat := func(s string) {
			if err := os.WriteFile(promoOS, []byte(s), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(promoOS, ts, ts); err != nil {
				t.Fatal(err)
			}
		}
		writeSameStat("original")
		_ = os.Chtimes(filepath.Dir(videoOS), ts, ts)

		lc, err := storage.NewLocalClient(cfg.LocalRoot)
		if err != nil {
			t.Fatal(err)
		}
		client := &hookListClient{
			LocalClient: lc,
			targetDir:   cfg.JavInbox + "/pack",
			atCall:      2,
			onList:      func() { writeSameStat("personal") },
		}
		eng.storageFactory = func(config.AppConfig) (storage.Client, error) { return client, nil }

		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err == nil || rec.DeletedCount != 0 {
			t.Fatalf("expected cleanup refusal on swapped promo.url, rec=%+v err=%v", rec, err)
		}
		got, err := os.ReadFile(promoOS)
		if err != nil || string(got) != "personal" {
			t.Fatalf("swapped promo.url must survive: got=%q err=%v", got, err)
		}
	})

	t.Run("video_move_dir_swap_after_planning", func(t *testing.T) {
		ctx := t.Context()
		eng, cfg, target := reviewFixture(t, "pack/SSIS-001.mp4", false)
		cfg.Engine.SettleMinutes = 0
		cfg.Replacement.Enabled = false
		if err := eng.db.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		videoOS := v202OSPath(cfg.LocalRoot, target.SourceID)
		promoOS := filepath.Join(filepath.Dir(videoOS), "promo.url")
		ts := time.Unix(target.Mtime, 0)
		writeSameStat := func(s string) {
			if err := os.WriteFile(promoOS, []byte(s), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(promoOS, ts, ts); err != nil {
				t.Fatal(err)
			}
		}
		writeSameStat("original")
		_ = os.Chtimes(filepath.Dir(videoOS), ts, ts)

		lc, err := storage.NewLocalClient(cfg.LocalRoot)
		if err != nil {
			t.Fatal(err)
		}
		client := &hookResolveClient{
			LocalClient: lc,
			watchDir:    cfg.JavInbox + "/pack",
			targetRef:   cfg.JavLibrary,
			onResolve:   func() { writeSameStat("personal") },
		}
		eng.storageFactory = func(config.AppConfig) (storage.Client, error) { return client, nil }

		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err == nil || rec.DeletedCount != 0 {
			t.Fatalf("expected cleanup refusal on swapped promo.url, rec=%+v err=%v", rec, err)
		}
		got, err := os.ReadFile(promoOS)
		if err != nil || string(got) != "personal" {
			t.Fatalf("swapped promo.url must survive: got=%q err=%v", got, err)
		}
	})

	t.Run("missing_initial_hash_refuses_delete", func(t *testing.T) {
		ctx := t.Context()
		root := t.TempDir()
		dir := filepath.Join(root, "inbox")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		fn := filepath.Join(dir, "promo.url")
		if err := os.WriteFile(fn, []byte("original"), 0o644); err != nil {
			t.Fatal(err)
		}
		lc, err := storage.NewLocalClient(root)
		if err != nil {
			t.Fatal(err)
		}
		files, err := lc.ListDir(ctx, "/inbox")
		if err != nil || len(files) != 1 {
			t.Fatalf("list: %v %v", files, err)
		}
		c := prepareSourceCleanup(ctx, lc, files)
		c.requireHashes(map[string]string{})
		if err := c.execute(ctx, lc, nil, "/inbox", nil, false, "test: "); err == nil || !strings.Contains(err.Error(), "缺少原始内容校验") {
			t.Fatalf("expected missing hash error, got %v", err)
		}
		if _, err := os.Stat(fn); err != nil {
			t.Fatalf("promo.url must remain on disk: %v", err)
		}
	})
}

func TestV204Issue04_CopyRollbackVerifiesSourceExistsAndMatches(t *testing.T) {
	for _, scenario := range []string{"source_deleted", "source_mutated_same_mtime", "source_intact"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			env := newV202RollbackEnv(t, config.OrganizeModeCopy, nil)
			dst := v202OSPath(env.root, v202TargetRel)
			h0 := env.history(t)

			switch scenario {
			case "source_deleted":
				if err := os.Remove(env.srcFile); err != nil {
					t.Fatal(err)
				}
			case "source_mutated_same_mtime":
				st, err := os.Stat(env.srcFile)
				if err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(env.srcFile)
				if err != nil {
					t.Fatal(err)
				}
				data[len(data)/2] ^= 1
				if err := os.WriteFile(env.srcFile, data, 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(env.srcFile, st.ModTime(), st.ModTime()); err != nil {
					t.Fatal(err)
				}
			}

			rb, err := env.eng.RollbackRun(ctx, env.runID)
			if err != nil {
				t.Fatalf("RollbackRun err = %v", err)
			}
			h, err := env.database.GetHistory(ctx, h0.ID)
			if err != nil {
				t.Fatal(err)
			}

			if scenario == "source_intact" {
				if !rb.OK || rb.Failed != 0 {
					t.Fatalf("expected clean rollback with intact source: %+v", rb)
				}
				if _, err := os.Stat(dst); !os.IsNotExist(err) {
					t.Fatalf("copy target must be removed when source intact: %v", err)
				}
				if h.Action != "rolled_back" {
					t.Fatalf("expected rolled_back history, got %s", h.Action)
				}
				return
			}

			if rb.OK || rb.Failed == 0 {
				t.Fatalf("expected copy rollback refusal for %s, got %+v", scenario, rb)
			}
			if _, err := os.Stat(dst); err != nil {
				t.Fatalf("surviving library copy MUST remain intact: %v", err)
			}
			if h.Action == "rolled_back" {
				t.Fatalf("history MUST NOT be marked rolled_back when copy deletion was refused")
			}
			joined := strings.Join(rb.Errors, "; ")
			if !strings.Contains(joined, v202TargetRel) {
				t.Fatalf("expected surviving path %q in rollback error %q", v202TargetRel, joined)
			}
		})
	}
}

func TestV204Issue06_RollbackKeptNonEmptyDirSyncsHistoryAndIndex(t *testing.T) {
	ctx := t.Context()
	env := newV202RollbackEnv(t, config.OrganizeModeMove, func(c *config.AppConfig) {
		c.Artwork.GenerateNFO = true
		c.Artwork.Mode = config.ArtworkModeCloud
	})
	dst := v202OSPath(env.root, v202TargetRel)
	personal := filepath.Join(filepath.Dir(dst), "personal.txt")
	if err := os.WriteFile(personal, []byte("keep-me"), 0o644); err != nil {
		t.Fatal(err)
	}
	h0 := env.history(t)

	rb, err := env.eng.RollbackRun(ctx, env.runID)
	if err != nil {
		t.Fatalf("RollbackRun err = %v", err)
	}
	if rb.Failed != 0 || rb.OK || len(rb.Errors) == 0 {
		t.Fatalf("expected kept-dir notice with 0 failures, got %+v", rb)
	}
	if _, err := os.Stat(env.srcFile); err != nil {
		t.Fatalf("moved video must be restored to inbox: %v", err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("target video must be removed from library: %v", err)
	}
	if got, err := os.ReadFile(personal); err != nil || string(got) != "keep-me" {
		t.Fatalf("personal.txt must be preserved: got=%q err=%v", got, err)
	}
	h, err := env.database.GetHistory(ctx, h0.ID)
	if err != nil || h.Action != "rolled_back" {
		t.Fatalf("history must be marked rolled_back, got (%+v, %v)", h, err)
	}
	items, _, err := env.database.QueryMediaItems(ctx, db.MediaFilter{PageSize: 10})
	if err != nil || len(items) != 0 {
		t.Fatalf("media_items index must be deleted, got (%+v, %v)", items, err)
	}
}

type cd2MockConflictClient struct {
	*mockStorage
	returnResultPath bool
	renamedPath      string
}

func (m *cd2MockConflictClient) moveConflict(ctx context.Context, id, dir string, p *storage.Pacer) (string, error) {
	dst := path.Join(dir, path.Base(id))
	if m.exists(dst) {
		renamedName := strings.TrimSuffix(path.Base(id), ".mp4") + " (1).mp4"
		if err := m.mockStorage.Rename(ctx, id, renamedName, nil); err != nil {
			return "", err
		}
		id = path.Join(path.Dir(id), renamedName)
		dst = path.Join(dir, renamedName)
		m.renamedPath = dst
	}
	if err := m.mockStorage.Move(ctx, id, dir, p); err != nil {
		return "", err
	}
	if m.returnResultPath {
		return dst, nil
	}
	return "", nil
}

type cd2WithMoveResult struct {
	*cd2MockConflictClient
}

func (m *cd2WithMoveResult) MoveWithResult(ctx context.Context, id, dir string, p *storage.Pacer) (string, error) {
	return m.cd2MockConflictClient.moveConflict(ctx, id, dir, p)
}

type cd2WithoutMoveResult struct {
	*cd2MockConflictClient
}

func (m *cd2WithoutMoveResult) Move(ctx context.Context, id, dir string, p *storage.Pacer) error {
	_, err := m.cd2MockConflictClient.moveConflict(ctx, id, dir, p)
	return err
}

func TestV204Issue07_CD2ConflictResultFilePathsAndUnconfirmedRefusal(t *testing.T) {
	for _, withResultPath := range []bool{true, false} {
		name := "without_result_paths"
		if withResultPath {
			name = "with_result_paths"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			base := &cd2MockConflictClient{
				mockStorage:      newMockStorage(config.BackendCD2),
				returnResultPath: withResultPath,
			}
			var client storage.Client
			if withResultPath {
				client = &cd2WithMoveResult{base}
			} else {
				client = &cd2WithoutMoveResult{base}
			}
			database := newTestDB(t)
			saveEngineTestConfig(t, database, base.mockStorage, func(c *config.AppConfig) {
				c.CnInbox = ""
				c.Engine.DryRun = false
				c.Engine.PreviewBeforeLive = false
				c.Engine.DuplicateIntercept = false
				c.Scraper.Enabled = true
				c.Translator.Enabled = false
				c.Artwork.Enabled = false
				c.Artwork.GenerateNFO = false
				c.Replacement.Enabled = false
			})
			inbox := base.ensurePath("/inbox/jav")
			src := base.addFile(inbox, "SSIS-001.mp4", 2<<20, 100)
			libDir := base.ensurePath(path.Dir(v202TargetRel))
			preExisting := base.addFile(libDir, "SSIS-001.mp4", 3<<20, 90)

			factory, _ := newMockScraperFactory(t, nil, nil)
			eng := New(database, NewHub(),
				WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return client, nil }),
				WithScraperFactory(factory),
				WithOpDelayOverride(0, 0),
			)
			rec, err := eng.RunOnce(ctx, nil, "manual")
			if err != nil || rec.IngestedCount != 1 {
				t.Fatalf("RunOnce = (%+v, %v)", rec, err)
			}

			actions, err := database.ListRunActions(ctx, rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			var moveAct db.RunAction
			for _, a := range actions {
				if a.ActionType == "move" {
					moveAct = a
				}
			}
			if withResultPath {
				if moveAct.DstID != base.renamedPath {
					t.Fatalf("move action DstID = %q, want %q", moveAct.DstID, base.renamedPath)
				}
				rb, err := eng.RollbackRun(ctx, rec.ID)
				if err != nil || !rb.OK || rb.Failed != 0 {
					t.Fatalf("RollbackRun = (%+v, %v)", rb, err)
				}
				restoredPath := "/inbox/jav/" + path.Base(base.renamedPath)
				if base.nodes[restoredPath] == nil || base.nodes[restoredPath].size != 2<<20 {
					t.Fatalf("expected 2 MiB incoming video restored to %s, nodes=%+v", restoredPath, base.nodes)
				}
				if base.nodes[preExisting] == nil || base.nodes[preExisting].size != 3<<20 {
					t.Fatalf("pre-existing 3 MiB file must remain untouched")
				}
				return
			}

			if moveAct.DstID != "" {
				t.Fatalf("unconfirmed move MUST NOT bind DstID to pre-existing file, got %q", moveAct.DstID)
			}
			var meta runActionMeta
			if err := json.Unmarshal([]byte(moveAct.MetaJSON), &meta); err != nil || !meta.UnconfirmedTarget {
				t.Fatalf("expected UnconfirmedTarget meta, got %q (%v)", moveAct.MetaJSON, err)
			}
			rb, err := eng.RollbackRun(ctx, rec.ID)
			if err != nil {
				t.Fatalf("RollbackRun err = %v", err)
			}
			if rb.OK || rb.Failed == 0 || !strings.Contains(strings.Join(rb.Errors, ";"), "人工核对") {
				t.Fatalf("expected unsafe rollback refusal with manual notice, got %+v", rb)
			}
			if base.nodes[preExisting] == nil || base.nodes[preExisting].size != 3<<20 {
				t.Fatalf("pre-existing 3 MiB file must remain untouched")
			}
			if base.nodes[src] != nil {
				t.Fatalf("pre-existing file must NOT be moved back to %s", src)
			}
		})
	}
}

func TestV204Issue08_PendingScopedCopyExcludesParentScanOverlap(t *testing.T) {
	ctx := t.Context()
	eng, cfg, target := reviewFixture(t, "pack/SSIS-001.mp4", true)
	cfg.Engine.SettleMinutes = 0
	if err := eng.db.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	run, err := eng.RunScopedOrganize(ctx, ScopedOrganizeRequest{
		SourceDir:  cfg.JavInbox + "/pack",
		TargetDir:  "/selected",
		Mode:       config.OrganizeModeCopy,
		CategoryID: "jav",
	})
	if err != nil || run.ReviewCount != 1 {
		t.Fatalf("RunScopedOrganize = (%+v, %v)", run, err)
	}
	rev := onlyPendingReview(t, eng)

	cfg.Engine.PreviewBeforeLive = false
	if err := eng.db.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	sched, err := eng.RunOnce(ctx, nil, "scheduler")
	if err != nil {
		t.Fatalf("scheduler RunOnce err = %v", err)
	}
	if sched.IngestedCount != 0 || sched.OpsUsed != 0 {
		t.Fatalf("scheduler must perform 0 file ops on held subtree, got %+v", sched)
	}
	revs, err := eng.db.ListReviewItems(ctx, "pending")
	if err != nil || len(revs) != 1 {
		t.Fatalf("expected no duplicate review item, got %d (%v)", len(revs), err)
	}

	hist, err := eng.ApproveReviewItemVersion(ctx, rev.ID, false, rev.PlanID)
	if err != nil || hist == nil || hist.Action != "ingested" {
		t.Fatalf("ApproveReviewItemVersion = (%+v, %v)", hist, err)
	}
	srcOS := v202OSPath(cfg.LocalRoot, target.SourceID)
	dstOS := v202OSPath(cfg.LocalRoot, "/selected/三上悠亚/SSIS-001 日本語タイトル/SSIS-001.mp4")
	if _, err := os.Stat(srcOS); err != nil {
		t.Fatalf("source must stay readable after copy approval: %v", err)
	}
	if _, err := os.Stat(dstOS); err != nil {
		t.Fatalf("copy destination must exist after approval: %v", err)
	}
}

func TestV204Issue09_WorkbenchRescanHonorsManualOverrides(t *testing.T) {
	ctx := t.Context()
	eng, cfg, _ := reviewFixture(t, "SSIS-001.mp4", true)
	if _, _, err := eng.ScanToWorkbench(ctx); err != nil {
		t.Fatal(err)
	}
	v1 := onlyPendingReview(t, eng)
	v2, err := eng.RescrapeReviewItemDetailed(ctx, v1.ID, ReviewRescrapeOptions{
		Number:    "ABP-123",
		MediaType: "jav",
		PlanID:    v1.PlanID,
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed err = %v", err)
	}
	if _, _, err := eng.ScanToWorkbench(ctx); err != nil {
		t.Fatal(err)
	}
	v3 := onlyPendingReview(t, eng)
	if v3.PlanID <= v2.PlanID {
		t.Fatalf("expected new plan version > %d, got %d", v2.PlanID, v3.PlanID)
	}
	if v3.ManualNumber != "ABP-123" || v3.DetectedNumber != "ABP-123" || !strings.Contains(v3.PreviewTargetDir, "ABP-123") {
		t.Fatalf("rescan must honor manual override in v3: %+v", v3)
	}
	if _, oldErr := eng.ApproveReviewItemVersion(ctx, v2.ID, false, v2.PlanID); !errors.Is(oldErr, ErrPlanStale) {
		t.Fatalf("expected ErrPlanStale for v2, got %v", oldErr)
	}
	hist, err := eng.ApproveReviewItemVersion(ctx, v3.ID, false, v3.PlanID)
	if err != nil {
		t.Fatalf("v3 approval err = %v", err)
	}
	if hist.JavNumber != "ABP-123" || !strings.Contains(hist.TargetDir, "ABP-123") {
		t.Fatalf("approved v3 mismatched manual override: %+v", hist)
	}

	// Disabled manual category on a pending item (scanned via MixedInbox) should surface conflict instead of silently discarding override.
	eng2, cfg2, _ := reviewFixture(t, "SSIS-001.mp4", true)
	cfg2.MixedInbox = "/inbox/mixed"
	cfg2.CnInbox = "/inbox/cn"
	cfg2.CnLibrary = "/library/cn"
	if err := os.MkdirAll(v202OSPath(cfg2.LocalRoot, cfg2.MixedInbox), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(v202OSPath(cfg2.LocalRoot, cfg2.CnInbox), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(v202OSPath(cfg2.LocalRoot, cfg2.CnLibrary), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(
		v202OSPath(cfg2.LocalRoot, cfg2.JavInbox+"/SSIS-001.mp4"),
		v202OSPath(cfg2.LocalRoot, cfg2.MixedInbox+"/SSIS-001.mp4"),
	); err != nil {
		t.Fatal(err)
	}
	hasEnabledCN := false
	for i := range cfg2.Categories {
		if cfg2.Categories[i].ID == "cn" {
			cfg2.Categories[i].Enabled = true
			cfg2.Categories[i].InboxDir = cfg2.CnInbox
			cfg2.Categories[i].LibraryDir = cfg2.CnLibrary
			hasEnabledCN = true
		}
	}
	if !hasEnabledCN {
		t.Fatalf("expected cn category in fixture: %+v", cfg2.Categories)
	}
	if err := eng2.db.SaveConfig(ctx, cfg2); err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng2.ScanToWorkbench(ctx); err != nil {
		t.Fatal(err)
	}
	r1 := onlyPendingReview(t, eng2)
	if _, err := eng2.RescrapeReviewItemDetailed(ctx, r1.ID, ReviewRescrapeOptions{Number: "ABP-123", MediaType: "jav", PlanID: r1.PlanID}); err != nil {
		t.Fatal(err)
	}
	for i := range cfg2.Categories {
		if cfg2.Categories[i].ID == "jav" {
			cfg2.Categories[i].Enabled = false
		}
	}
	if err := eng2.db.SaveConfig(ctx, cfg2); err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng2.ScanToWorkbench(ctx); err != nil {
		t.Fatal(err)
	}
	r2 := onlyPendingReview(t, eng2)
	if r2.PlanStatus != planStatusDraft || !strings.Contains(r2.Reason, "不可用") {
		t.Fatalf("expected draft conflict for disabled manual category, got status=%s reason=%q", r2.PlanStatus, r2.Reason)
	}
	_ = cfg
}

func TestV204Issue10_UnifiedArticleSubtreeProtectionAcrossAllEntries(t *testing.T) {
	for _, entryPoint := range []string{"scoped_live", "approve_plan_id", "approve_review_id"} {
		for _, pathMode := range []string{"samePath", "cidAndPath"} {
			t.Run(entryPoint+"/"+pathMode, func(t *testing.T) {
				ctx := t.Context()
				eng, ms, _, _, leaf := newArticleSafetyEngine(t)
				folder := ms.addDir(leaf, "Willow", 100)
				vid := ms.addFile(folder, "Willow.mp4", 20<<20, 100)
				attach := ms.addFile(folder, "notes.zip", 2<<20, 100)
				clutter := ms.addFile(folder, "saved.url", 50, 100)
				cfg, err := eng.db.LoadConfig(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if pathMode == "samePath" {
					cfg.Article.Inbox = "/Article"
				}
				cfg.Engine.PreviewBeforeLive = entryPoint != "scoped_live"
				if err := eng.db.SaveConfig(ctx, cfg); err != nil {
					t.Fatal(err)
				}

				if entryPoint == "scoped_live" {
					ms.setOfflineTasks([]storage.OfflineTask{{Name: "Willow", DirID: leaf, StatusText: storage.OfflineStatusRunning}})
				}
				rec, err := eng.RunScopedOrganize(ctx, ScopedOrganizeRequest{
					SourceDir:  "/Article/影像/甲组",
					CategoryID: "cn",
					TargetDir:  "/library/cn",
					Mode:       config.OrganizeModeMove,
					Trigger:    "openapi",
				})
				if err != nil {
					t.Fatalf("RunScopedOrganize err = %v", err)
				}
				if entryPoint == "scoped_live" {
					if rec.IngestedCount != 0 || len(ms.moveCalls) != 0 || !ms.exists(attach) || !ms.exists(clutter) || ms.nodes[vid].parentID != folder {
						t.Fatalf("active download must not be touched in scoped_live: rec=%+v moves=%d", rec, len(ms.moveCalls))
					}
					// Once download finishes, moving succeeds: real attachments stay preserved while known clutter is cleaned.
					ms.setOfflineTasks(nil)
					rec2, err := eng.RunScopedOrganize(ctx, ScopedOrganizeRequest{
						SourceDir:  "/Article/影像/甲组",
						CategoryID: "cn",
						TargetDir:  "/library/cn",
						Mode:       config.OrganizeModeMove,
						Trigger:    "openapi",
					})
					if err != nil || rec2.IngestedCount != 1 || !ms.exists(attach) || ms.exists(clutter) {
						t.Fatalf("completed Article scoped move must preserve notes.zip and clean saved.url: rec=%+v err=%v attach=%v clutter=%v", rec2, err, ms.exists(attach), ms.exists(clutter))
					}
					return
				}

				if rec.ReviewCount != 1 {
					t.Fatalf("expected 1 review item, got %+v", rec)
				}
				r := onlyPendingReview(t, eng)
				ms.setOfflineTasks([]storage.OfflineTask{{Name: "Willow", DirID: leaf, StatusText: storage.OfflineStatusRunning}})
				if entryPoint == "approve_plan_id" {
					_, err = eng.ApproveOrganizePlan(ctx, r.PlanID)
				} else {
					_, err = eng.ApproveReviewItemVersion(ctx, r.ID, false, r.PlanID)
				}
				if err == nil || !strings.Contains(err.Error(), "下载进行中") || len(ms.moveCalls) != 0 || !ms.exists(attach) || !ms.exists(clutter) {
					t.Fatalf("expected active download block & untouched files, err=%v moves=%d attach=%v clutter=%v", err, len(ms.moveCalls), ms.exists(attach), ms.exists(clutter))
				}

				// Clear offline task -> approval succeeds, preserves real attachment, and cleans known clutter.
				ms.setOfflineTasks(nil)
				var hist *db.HistoryItem
				if entryPoint == "approve_plan_id" {
					hist, err = eng.ApproveOrganizePlan(ctx, r.PlanID)
				} else {
					hist, err = eng.ApproveReviewItemVersion(ctx, r.ID, false, r.PlanID)
				}
				if err != nil || hist == nil || !ms.exists(attach) || ms.exists(clutter) {
					t.Fatalf("completed Article approval must preserve notes.zip and clean saved.url: hist=%+v err=%v attach=%v clutter=%v", hist, err, ms.exists(attach), ms.exists(clutter))
				}
			})
		}
	}
}

func TestV204Issue13_TopLevelMultiPartFilesGrouped(t *testing.T) {
	ctx := t.Context()
	eng, cfg, base := reviewFixture(t, "SSIS-001-CD1-4K.mp4", false)
	cfg.Engine.SettleMinutes = 0
	cfg.Replacement.Enabled = false
	if err := eng.db.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	cd2 := base
	cd2.SourceID = cfg.JavInbox + "/SSIS-001-CD2-4K.mp4"
	cd2.SourceName = "SSIS-001-CD2-4K.mp4"
	writeReviewSource(t, cfg.LocalRoot, cd2)

	sub := base
	sub.SourceID = cfg.JavInbox + "/SSIS-001.zh.srt"
	sub.SourceName = "SSIS-001.zh.srt"
	sub.Size = 128
	writeReviewSource(t, cfg.LocalRoot, sub)

	// Distinct 720p version at top level must remain a separate work unit.
	other := base
	other.SourceID = cfg.JavInbox + "/ABP-123-720p.mp4"
	other.SourceName = "ABP-123-720p.mp4"
	writeReviewSource(t, cfg.LocalRoot, other)

	rec, err := eng.RunOnce(ctx, nil, "manual")
	if err != nil {
		t.Fatalf("RunOnce err = %v", err)
	}
	if rec.EntriesTotal != 2 || rec.IngestedCount != 2 {
		t.Fatalf("expected 2 grouped work units (SSIS-001 parts+sub, ABP-123), got %+v", rec)
	}
	for _, rel := range []string{
		"/library/jav/三上悠亚/SSIS-001 日本語タイトル/SSIS-001-CD1.mp4",
		"/library/jav/三上悠亚/SSIS-001 日本語タイトル/SSIS-001-CD2.mp4",
		"/library/jav/三上悠亚/SSIS-001 日本語タイトル/SSIS-001-CD1.zh.srt",
		"/library/jav/桃乃木かな/ABP-123 FANZA原版标题/ABP-123.mp4",
	} {
		if _, err := os.Stat(v202OSPath(cfg.LocalRoot, rel)); err != nil {
			t.Fatalf("expected grouped output %s: %v", rel, err)
		}
	}
}

func TestV204Issue20_NestedMultiWorkSplitTracksPerFileParents(t *testing.T) {
	t.Run("local_nested_bundle_with_subdir_subtitle", func(t *testing.T) {
		ctx := t.Context()
		eng, cfg, target := reviewFixture(t, "bundle/a/SSIS-001.mp4", true)
		abp := target
		abp.SourceID = cfg.JavInbox + "/bundle/b/ABP-123.mp4"
		writeReviewSource(t, cfg.LocalRoot, abp)

		sub := target
		sub.SourceID = cfg.JavInbox + "/bundle/a/subs/SSIS-001.zh.srt"
		sub.Size = 64
		writeReviewSource(t, cfg.LocalRoot, sub)

		_, pending, err := eng.ScanToWorkbench(ctx)
		if err != nil || len(pending) != 2 {
			t.Fatalf("ScanToWorkbench = (%d, %v)", len(pending), err)
		}
		for _, r := range pending {
			hist, err := eng.ApproveReviewItemVersion(ctx, r.ID, false, r.PlanID)
			if err != nil || hist == nil || hist.Action != "ingested" {
				t.Fatalf("ApproveReviewItemVersion(%s) = (%+v, %v)", r.SourceID, hist, err)
			}
		}
		if _, err := os.Stat(v202OSPath(cfg.LocalRoot, "/library/jav/三上悠亚/SSIS-001 日本語タイトル/SSIS-001.zh.srt")); err != nil {
			t.Fatalf("nested subdir subtitle must move with SSIS-001: %v", err)
		}
	})

	t.Run("115_opaque_id_nested_bundle", func(t *testing.T) {
		ctx := t.Context()
		ms := newMockStorage(config.Backend115)
		inbox := ms.ensurePath("/inbox/jav")
		ms.ensurePath("/library/jav")
		bundle := ms.addDir(inbox, "bundle", 100)
		dirA := ms.addDir(bundle, "a", 100)
		dirB := ms.addDir(bundle, "b", 100)
		ms.addFile(dirA, "SSIS-001.mp4", 20<<20, 100)
		ms.addFile(dirB, "ABP-123.mp4", 20<<20, 100)

		database := newTestDB(t)
		saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
			c.CnInbox = ""
			c.Engine.DryRun = false
			c.Engine.PreviewBeforeLive = true
			c.Engine.SettleMinutes = 0
			c.Scraper.Enabled = true
			c.Translator.Enabled = false
			c.Artwork.Enabled = false
			c.Artwork.GenerateNFO = false
			c.Replacement.Enabled = false
		})
		factory, _ := newMockScraperFactory(t, nil, nil)
		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(factory),
			WithOpDelayOverride(0, 0),
		)
		_, pending, err := eng.ScanToWorkbench(ctx)
		if err != nil || len(pending) != 2 {
			t.Fatalf("ScanToWorkbench(115) = (%d, %v)", len(pending), err)
		}
		for _, r := range pending {
			hist, err := eng.ApproveReviewItemVersion(ctx, r.ID, false, r.PlanID)
			if err != nil || hist == nil || hist.Action != "ingested" {
				t.Fatalf("ApproveReviewItemVersion(115 %s) = (%+v, %v)", r.SourceID, hist, err)
			}
		}
	})
}

func TestV204Issue22_ReservedPendingDoesNotStarveMaxItemsPerRun(t *testing.T) {
	ctx := t.Context()
	eng, cfg, target := reviewFixture(t, "ABP-123.mp4", true)
	cfg.Article.Inbox = ""
	cfg.Engine.MaxItemsPerRun = 1
	if err := eng.db.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	run, err := eng.RunScopedOrganize(ctx, ScopedOrganizeRequest{
		SourceDir:  cfg.JavInbox,
		TargetDir:  "/selected",
		Mode:       config.OrganizeModeCopy,
		CategoryID: "jav",
	})
	if err != nil || run.ReviewCount != 1 {
		t.Fatalf("RunScopedOrganize = (%+v, %v)", run, err)
	}
	held := onlyPendingReview(t, eng)

	second := target
	second.SourceID = cfg.JavInbox + "/SSIS-001.mp4"
	second.SourceName = "SSIS-001.mp4"
	writeReviewSource(t, cfg.LocalRoot, second)

	rec, err := eng.RunOnce(ctx, nil, "scheduler")
	if err != nil {
		t.Fatalf("RunOnce err = %v", err)
	}
	if rec.ReviewCount != 1 {
		t.Fatalf("expected unreserved SSIS-001 to be processed in maxItems=1 slot, got %+v", rec)
	}
	pending, err := eng.db.ListReviewItems(ctx, "pending")
	if err != nil || len(pending) != 2 {
		t.Fatalf("expected both held (%s) and SSIS-001 pending, got %d (%v)", held.SourceID, len(pending), err)
	}
	// Verify held item's plan is still valid and approvable.
	hist, err := eng.ApproveReviewItemVersion(ctx, held.ID, false, held.PlanID)
	if err != nil || hist == nil || hist.JavNumber != "ABP-123" {
		t.Fatalf("held plan approval after non-starving scan failed: (%+v, %v)", hist, err)
	}
	_ = bytes.Equal
}
