package engine

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func reviewFixture(t *testing.T, name string, preview bool) (*Engine, config.AppConfig, InboxTargetItem) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = t.TempDir()
	cfg.JavInbox, cfg.JavLibrary = "/inbox/jav", "/library/jav"
	cfg.Scraper.Enabled, cfg.Translator.Enabled = true, false
	cfg.Scraper.OnScrapeFail = config.OnScrapeFailReview
	cfg.Artwork.Enabled, cfg.Artwork.GenerateNFO = false, false
	cfg.Engine.DryRun, cfg.Engine.PreviewBeforeLive, cfg.Engine.MinVideoMB = false, preview, 1
	cfg.Engine.DuplicateIntercept = true
	cfg.Replacement.Enabled = true
	cfg.Replacement.AutoReplace = false
	if err := os.MkdirAll(v202OSPath(cfg.LocalRoot, cfg.JavLibrary), 0755); err != nil {
		t.Fatal(err)
	}
	target := InboxTargetItem{SourceID: cfg.JavInbox + "/" + name, SourceName: name, InboxRef: cfg.JavInbox, RouteHint: "jav", Size: 2 << 20, Mtime: 1700000000}
	writeReviewSource(t, cfg.LocalRoot, target)
	database := newTestDB(t)
	if err := database.SaveConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	factory, _ := newMockScraperFactory(t, nil, nil)
	eng := New(database, NewHub(), WithStorageFactory(func(c config.AppConfig) (storage.Client, error) { return storage.NewLocalClient(c.LocalRoot) }), WithScraperFactory(factory), WithOpDelayOverride(0, 0))
	return eng, cfg, target
}

func writeReviewSource(t *testing.T, root string, target InboxTargetItem) {
	t.Helper()
	p := v202OSPath(root, target.SourceID)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, bytes.Repeat([]byte("V"), int(target.Size)), 0644); err != nil {
		t.Fatal(err)
	}
	ts := time.Unix(target.Mtime, 0)
	if err := os.Chtimes(p, ts, ts); err != nil {
		t.Fatal(err)
	}
}

func onlyPendingReview(t *testing.T, eng *Engine) db.ReviewItem {
	t.Helper()
	pending, err := eng.db.ListReviewItems(t.Context(), "pending")
	if err != nil || len(pending) != 1 || pending[0].PlanID == 0 {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}
	return pending[0]
}

func TestReviewScopedCopyPreservesRequestedDestination(t *testing.T) {
	for _, preview := range []bool{false, true} {
		for _, trial := range []string{"miss", "duplicate"} {
			t.Run(fmt.Sprintf("%s/preview=%t", trial, preview), func(t *testing.T) {
				ctx := t.Context()
				name := "SSIS-001.mp4"
				if trial == "miss" {
					name = "UNK-123.mp4"
				}
				eng, cfg, target := reviewFixture(t, name, preview)
				req := ScopedOrganizeRequest{SourceDir: cfg.JavInbox, TargetDir: "/selected", Mode: config.OrganizeModeCopy, CategoryID: "jav"}
				if trial == "duplicate" {
					first := req
					first.TargetDir = "/first"
					run, err := eng.RunScopedOrganize(ctx, first)
					if err != nil {
						t.Fatal(err)
					}
					if run.ReviewCount > 0 {
						r := onlyPendingReview(t, eng)
						if _, err := eng.ApproveReviewItemVersion(ctx, r.ID, false, r.PlanID); err != nil {
							t.Fatal(err)
						}
					}
				}
				run, err := eng.RunScopedOrganize(ctx, req)
				if err != nil || run.ReviewCount != 1 || run.IngestedCount != 0 || run.OpsUsed != 0 {
					t.Fatalf("run=%+v err=%v", run, err)
				}
				r := onlyPendingReview(t, eng)
				if r.OrganizeMode != "copy" || !strings.HasPrefix(r.PreviewTargetDir, "/selected/") {
					t.Fatalf("wrong scope %s %s", r.OrganizeMode, r.PreviewTargetDir)
				}
				if _, _, err := eng.ScanToWorkbench(ctx); err != nil {
					t.Fatal(err)
				}
				if after := onlyPendingReview(t, eng); after.PlanID != r.PlanID {
					t.Fatal("passive scan changed the scoped review")
				}
				if scheduled, err := eng.RunOnce(ctx, nil, "scheduler"); err != nil || scheduled.OpsUsed != 0 || onlyPendingReview(t, eng).PlanID != r.PlanID {
					t.Fatalf("scheduler changed scoped review: %+v, %v", scheduled, err)
				}
				if trial == "miss" {
					if _, err := eng.ApproveReviewItem(ctx, r.ID, false); !errors.Is(err, ErrNoValidSnapshot) {
						t.Fatalf("unresolved candidate approved: %v", err)
					}
					updated, err := eng.RescrapeReviewItem(ctx, r.ID, "SSIS-001", "jav", "", "")
					if err != nil {
						t.Fatal(err)
					}
					r = *updated
				} else if !strings.Contains(r.Reason, "重复") {
					t.Fatalf("reason=%s", r.Reason)
				}
				hist, err := eng.ApproveReviewItemVersion(ctx, r.ID, false, r.PlanID)
				if err != nil || hist == nil || !strings.HasPrefix(hist.TargetDir, "/selected/") || len(hist.KeptFiles) == 0 {
					t.Fatalf("hist=%+v err=%v", hist, err)
				}
				paths := []string{target.SourceID, hist.TargetDir + "/" + hist.KeptFiles[0]}
				if trial == "duplicate" {
					paths = append(paths, strings.Replace(paths[1], "/selected/", "/first/", 1))
				}
				for _, p := range paths {
					got, err := os.ReadFile(v202OSPath(cfg.LocalRoot, p))
					if err != nil || !bytes.Equal(got, bytes.Repeat([]byte("V"), int(target.Size))) {
						t.Fatalf("file %s: %v", p, err)
					}
				}
				if entries, err := os.ReadDir(v202OSPath(cfg.LocalRoot, cfg.JavLibrary)); err != nil || len(entries) != 0 {
					t.Fatalf("default library was changed: %v, %v", entries, err)
				}
			})
		}
	}
}

func TestReviewNoReplanningOnApproval(t *testing.T) {
	for _, change := range []string{"storage", "unavailable", "mode", "middle-byte"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			eng, cfg, target := reviewFixture(t, "SSIS-001.mp4", true)
			original := cfg.LocalRoot
			if change == "middle-byte" {
				res, err := eng.OrganizeInboxItems(ctx, []InboxTargetItem{target}, true, true)
				if err != nil || !res.OK || res.PlanIDs[target.SourceID] == 0 {
					t.Fatalf("dry run=%+v err=%v", res, err)
				}
				target.PlanID = res.PlanIDs[target.SourceID]
				path := v202OSPath(original, target.SourceID)
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				data[len(data)/2] ^= 1
				if err := os.WriteFile(path, data, 0644); err != nil {
					t.Fatal(err)
				}
				ts := time.Unix(target.Mtime, 0)
				if err := os.Chtimes(path, ts, ts); err != nil {
					t.Fatal(err)
				}
			} else {
				if change == "mode" {
					for i := range cfg.Categories {
						if cfg.Categories[i].ID == "jav" {
							cfg.Categories[i].OrganizeMode = config.OrganizeModeCopy
						}
					}
					if err := eng.db.SaveConfig(ctx, cfg); err != nil {
						t.Fatal(err)
					}
				}
				if _, _, err := eng.ScanToWorkbench(ctx); err != nil {
					t.Fatal(err)
				}
				rev := onlyPendingReview(t, eng)
				target.PlanID = rev.PlanID
				cfg.Engine.PreviewBeforeLive = false
				switch change {
				case "mode":
					for i := range cfg.Categories {
						if cfg.Categories[i].ID == "jav" {
							cfg.Categories[i].OrganizeMode = config.OrganizeModeMove
						}
					}
				case "storage":
					cfg.LocalRoot = t.TempDir()
					writeReviewSource(t, cfg.LocalRoot, target)
				case "unavailable":
					cfg.LocalRoot = filepath.Join(t.TempDir(), "missing")
				}
				if err := eng.db.SaveConfig(ctx, cfg); err != nil {
					t.Fatal(err)
				}
				if change != "mode" {
					if _, err := eng.RescrapeReviewItem(ctx, rev.ID, "ABP-123", "jav", "", ""); !errors.Is(err, ErrPlanStale) {
						t.Fatalf("rescrape=%v", err)
					}
					if r := onlyPendingReview(t, eng); r.PlanID != rev.PlanID {
						t.Fatal("failed rescrape changed plan")
					}
					if change == "unavailable" {
						return
					}
				}
				if _, err := eng.ApproveReviewItem(ctx, rev.ID, false); !errors.Is(err, ErrPlanStale) {
					t.Fatalf("single approval=%v", err)
				}
				if n, failed, _ := eng.ApproveReviewBatch(ctx, []int64{rev.ID}, false); n != 0 || failed != 1 {
					t.Fatalf("batch approved=%d failed=%d", n, failed)
				}
			}
			if res, err := eng.OrganizeInboxItems(ctx, []InboxTargetItem{target}, false, true); err != nil || res.Approved != 0 || res.Failed != 1 {
				t.Fatalf("selected approval=%+v err=%v", res, err)
			}
			for _, root := range []string{original, cfg.LocalRoot} {
				if _, err := os.Stat(v202OSPath(root, target.SourceID)); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestReviewReplacementPolicyDriftAndAmbiguousTarget(t *testing.T) {
	for _, change := range []string{"disabled", "whitelist", "ambiguous"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			eng, cfg, target := reviewFixture(t, "SSIS-001-4K.mp4", false)
			lc, err := storage.NewLocalClient(cfg.LocalRoot)
			if err != nil {
				t.Fatal(err)
			}
			seed := func(dir string) string {
				_, old := seedLocalLibraryMovie(t, eng.db, cfg.LocalRoot, lc, dir, []string{"SSIS-001-720p.mp4"}, "SSIS-001", "720P", [][]byte{bytes.Repeat([]byte("o"), 1100000)}, time.Unix(target.Mtime, 0), nil)
				return old[0]
			}
			files := []string{target.SourceID, seed("/selected/old")}
			if change == "ambiguous" {
				files = append(files, seed("/selected/other"))
			}
			req := ScopedOrganizeRequest{SourceDir: cfg.JavInbox, TargetDir: "/selected", Mode: "move", CategoryID: "jav"}
			run, err := eng.RunScopedOrganize(ctx, req)
			if err != nil || run.ReviewCount != 1 {
				t.Fatalf("run=%+v err=%v", run, err)
			}
			rev := onlyPendingReview(t, eng)
			if change == "ambiguous" {
				if _, err := eng.ApproveReviewItem(ctx, rev.ID, false); !errors.Is(err, ErrNoValidSnapshot) {
					t.Fatalf("ambiguous approval=%v", err)
				}
				if _, err := eng.RescrapeReviewItem(ctx, rev.ID, "SSIS-001", "jav", "", ""); !errors.Is(err, ErrNoValidSnapshot) {
					t.Fatalf("ambiguous rescrape=%v", err)
				}
			} else {
				if rev.PreviewTargetDir != "/selected/old" {
					t.Fatalf("incorrect preview target %s", rev.PreviewTargetDir)
				}
				if change == "disabled" {
					cfg.Replacement.Enabled = false
				} else {
					cfg.Replacement.WhitelistNumbers = []string{"SSIS-001"}
				}
				if err := eng.db.SaveConfig(ctx, cfg); err != nil {
					t.Fatal(err)
				}
				if _, err := eng.ApproveOrganizePlan(ctx, rev.PlanID); !errors.Is(err, ErrPlanStale) || !strings.Contains(err.Error(), "洗版策略") {
					t.Fatalf("policy drift=%v", err)
				}
			}
			for _, p := range files {
				if _, err := os.Stat(v202OSPath(cfg.LocalRoot, p)); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestArticlePlanIDRechecksDownload(t *testing.T) {
	ctx := t.Context()
	eng, ms, _, _, leaf := newArticleSafetyEngine(t)
	folder := ms.addDir(leaf, "Willow", 100)
	ms.addFile(folder, "Willow.mp4", 20<<20, 100)
	if _, _, err := eng.ScanToWorkbench(ctx); err != nil {
		t.Fatal(err)
	}
	rev := onlyPendingReview(t, eng)
	ms.setOfflineTasks([]storage.OfflineTask{{Name: "Willow", DirID: leaf, StatusText: storage.OfflineStatusRunning}})
	if _, err := eng.ApproveOrganizePlan(ctx, rev.PlanID); err == nil || !strings.Contains(err.Error(), "下载进行中") {
		t.Fatalf("direct approval=%v", err)
	}
	if _, err := eng.ApproveReviewItem(ctx, rev.ID, false); err == nil || !strings.Contains(err.Error(), "下载进行中") {
		t.Fatalf("review approval=%v", err)
	}
	if len(ms.mkdirCalls)+len(ms.moveCalls)+len(ms.renameCalls)+len(ms.deleteCalls) != 0 {
		t.Fatal("download in progress modified storage")
	}
}
