package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestReviewManualTypePreservedAcrossRunOnceAndPrepareInbox(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1736500000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	javInbox := ms.ensurePath("/dl/jav")
	ms.ensurePath("/media/jav")
	ms.ensurePath("/media/cn")

	dir := ms.addDir(javInbox, "国产合集无番号作品", settledMtime)
	vid := ms.addFile(dir, "第一集.mp4", 200<<20, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.JavInbox = "/dl/jav"
	cfg.JavLibrary = "/media/jav"
	cfg.CnInbox = "/dl/cn"
	cfg.CnLibrary = "/media/cn"
	cfg.Cover.Enabled = false
	cfg.Artwork.Enabled = false
	cfg.Artwork.GenerateNFO = false
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Engine.DryRun = false
	cfg.Engine.PreviewBeforeLive = false
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.SettleMinutes = 5
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	scraperFactory, _ := newMockScraperFactory(t, nil, nil)
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// 1. No-number directory in JAV inbox first enters pending review as a draft.
	firstRun, err := eng.RunOnce(ctx, nil, "manual")
	if err != nil {
		t.Fatalf("first RunOnce error = %v", err)
	}
	if firstRun.ReviewCount != 1 || firstRun.IngestedCount != 0 {
		t.Fatalf("expected 1 review and 0 ingested on first run, got %+v", firstRun)
	}
	pending, err := database.ListReviewItems(ctx, "pending")
	if err != nil || len(pending) != 1 {
		t.Fatalf("expected 1 pending review, got len=%d err=%v", len(pending), err)
	}
	draftPlan, err := database.GetOrganizePlan(ctx, pending[0].PlanID)
	if err != nil || draftPlan.Status != planStatusDraft {
		t.Fatalf("expected initial draft plan, got plan=%+v err=%v", draftPlan, err)
	}

	// 2. User switches the review item to ManualType="cn" via RescrapeReviewItemDetailed.
	updated, err := eng.RescrapeReviewItemDetailed(ctx, pending[0].ID, ReviewRescrapeOptions{
		PlanID:      pending[0].PlanID,
		MediaType:   "cn",
		ManualTitle: "国产合集修订标题",
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(cn) error = %v", err)
	}
	if updated.ManualType != "cn" || updated.ManualTitle != "国产合集修订标题" {
		t.Fatalf("expected manual cn/title persisted, got %+v", updated)
	}
	plannedBefore, err := database.GetOrganizePlan(ctx, updated.PlanID)
	if err != nil || plannedBefore.Status != planStatusPlanned {
		t.Fatalf("expected planned snapshot after switching to cn, got plan=%+v err=%v", plannedBefore, err)
	}

	// 3. Subsequent RunOnce(manual) must skip the manually revised item without overwriting it or moving source files.
	secondRun, err := eng.RunOnce(ctx, nil, "manual")
	if err != nil {
		t.Fatalf("second RunOnce error = %v", err)
	}
	if secondRun.SkippedCount != 1 || secondRun.IngestedCount != 0 || secondRun.ReviewCount != 0 {
		t.Fatalf("expected RunOnce to skip manually revised review item, got %+v", secondRun)
	}
	if !ms.exists(dir) || !ms.exists(vid) {
		t.Fatalf("RunOnce must not move files of a manually revised pending review item")
	}
	afterRunRev, err := database.GetReviewItem(ctx, updated.ID)
	if err != nil {
		t.Fatalf("GetReviewItem after RunOnce error = %v", err)
	}
	if afterRunRev.PlanID != updated.PlanID || afterRunRev.ManualType != "cn" || afterRunRev.ManualTitle != "国产合集修订标题" {
		t.Fatalf("RunOnce overwrote review item: before=%+v after=%+v", updated, afterRunRev)
	}
	afterRunPlan, err := database.GetOrganizePlan(ctx, afterRunRev.PlanID)
	if err != nil || afterRunPlan.Status != planStatusPlanned {
		t.Fatalf("RunOnce degraded planned snapshot: %+v err=%v", afterRunPlan, err)
	}

	// 4. Subsequent PrepareInboxItems must preserve ManualType="cn" / ManualTitle and keep a planned CN snapshot (never JAV draft).
	prep, err := eng.PrepareInboxItems(ctx, []InboxTargetItem{{
		InboxRef:   "/dl/jav",
		SourceID:   dir,
		SourceName: "国产合集无番号作品",
		IsDir:      true,
		RouteHint:  "jav",
	}}, true)
	if err != nil {
		t.Fatalf("PrepareInboxItems error = %v", err)
	}
	if prep.Prepared != 1 || len(prep.Items) != 1 {
		t.Fatalf("expected 1 prepared item, got %+v", prep)
	}
	afterPrepRev, err := database.GetReviewItem(ctx, updated.ID)
	if err != nil {
		t.Fatalf("GetReviewItem after PrepareInboxItems error = %v", err)
	}
	if afterPrepRev.ManualType != "cn" || afterPrepRev.ManualTitle != "国产合集修订标题" {
		t.Fatalf("PrepareInboxItems lost manual overrides: %+v", afterPrepRev)
	}
	if !strings.HasPrefix(afterPrepRev.PreviewTargetDir, "/media/cn/") {
		t.Fatalf("PrepareInboxItems reverted preview target dir to non-CN: %q", afterPrepRev.PreviewTargetDir)
	}
	afterPrepPlan, err := database.GetOrganizePlan(ctx, afterPrepRev.PlanID)
	if err != nil || afterPrepPlan.Status != planStatusPlanned || afterPrepPlan.CategoryID != "cn" {
		t.Fatalf("PrepareInboxItems degraded snapshot to draft or non-CN: plan=%+v err=%v", afterPrepPlan, err)
	}
}

func TestZombieCnSkinJavDraftRecoversViaRescrapeAndApprovesDryRun(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1736500000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	javInbox := ms.ensurePath("/dl/jav")
	ms.ensurePath("/media/jav")
	ms.ensurePath("/media/cn")

	dir := ms.addDir(javInbox, "僵尸草稿国产资源", settledMtime)
	ms.addFile(dir, "完整正片.mp4", 300<<20, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.JavInbox = "/dl/jav"
	cfg.JavLibrary = "/media/jav"
	cfg.CnLibrary = "/media/cn"
	cfg.Cover.Enabled = false
	cfg.Artwork.Enabled = false
	cfg.Artwork.GenerateNFO = false
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.SettleMinutes = 5
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	scraperFactory, _ := newMockScraperFactory(t, nil, nil)
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	if _, err := eng.RunOnce(ctx, nil, "manual"); err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	pending, err := database.ListReviewItems(ctx, "pending")
	if err != nil || len(pending) != 1 {
		t.Fatalf("expected 1 pending review, got len=%d err=%v", len(pending), err)
	}
	zombie := pending[0]

	// Simulate the legacy #129 split-brain state: ManualType="cn" on top of a JAV empty draft snapshot.
	origDraft, err := database.GetOrganizePlan(ctx, zombie.PlanID)
	if err != nil || origDraft.Status != planStatusDraft {
		t.Fatalf("expected initial draft plan, got plan=%+v err=%v", origDraft, err)
	}
	zombieDraft := *origDraft
	zombieDraft.ID = 0
	if err := database.UpdateReviewItemScrapeWithPlan(ctx, zombie.ID, db.ReviewScrapeUpdate{
		ManualType: "cn",
		Reason:     zombie.Reason,
	}, &zombieDraft); err != nil {
		t.Fatalf("UpdateReviewItemScrapeWithPlan(zombie) error = %v", err)
	}
	zombieLoaded, err := database.GetReviewItem(ctx, zombie.ID)
	if err != nil {
		t.Fatalf("GetReviewItem(zombie) error = %v", err)
	}
	if zombieLoaded.ManualType != "cn" || zombieLoaded.PlanID == 0 {
		t.Fatalf("expected zombie ManualType=cn with draft PlanID, got %+v", zombieLoaded)
	}
	zombiePlan, err := database.GetOrganizePlan(ctx, zombieLoaded.PlanID)
	if err != nil || zombiePlan.Status != planStatusDraft {
		t.Fatalf("expected draft snapshot on zombie review, got plan=%+v err=%v", zombiePlan, err)
	}

	// Approving the draft directly must fail with ErrNoValidSnapshot and the clarified draft error text.
	if _, err := eng.ApproveReviewItemVersion(ctx, zombieLoaded.ID, true, zombieLoaded.PlanID); !errors.Is(err, ErrNoValidSnapshot) {
		t.Fatalf("ApproveReviewItemVersion on draft expected ErrNoValidSnapshot, got %v", err)
	} else if !strings.Contains(err.Error(), "草稿状态") {
		t.Fatalf("ErrNoValidSnapshot message should explain draft state, got %q", err.Error())
	}

	// Applying/rescraping as "cn" converts the snapshot to plan_status="planned".
	recovered, err := eng.RescrapeReviewItemDetailed(ctx, zombieLoaded.ID, ReviewRescrapeOptions{
		PlanID:    zombieLoaded.PlanID,
		MediaType: "cn",
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(cn) error = %v", err)
	}
	recoveredPlan, err := database.GetOrganizePlan(ctx, recovered.PlanID)
	if err != nil || recoveredPlan.Status != planStatusPlanned {
		t.Fatalf("expected recovered plan status=planned, got plan=%+v err=%v", recoveredPlan, err)
	}

	// Immediately approving with dryRun=true must succeed.
	hist, err := eng.ApproveReviewItemVersion(ctx, recovered.ID, true, recovered.PlanID)
	if err != nil {
		t.Fatalf("ApproveReviewItemVersion(dryRun=true) error = %v", err)
	}
	if hist == nil || hist.MediaType != "cn" || !strings.HasPrefix(hist.TargetDir, "/media/cn/") {
		t.Fatalf("unexpected dry-run approval history: %+v", hist)
	}
}

func TestCleanPipelineCleansBelowMinSizeFilesRegardlessOfProtectUnknown(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := context.Background()

	entry := storage.Entry{ID: "/dl/cn/国产测试合集", Name: "国产测试合集", IsDir: true}
	files := []storage.Entry{
		{ID: "/dl/cn/国产测试合集/01.mp4", Name: "01.mp4", Size: 120 * mb},
		{ID: "/dl/cn/国产测试合集/02.mp4", Name: "02.mp4", Size: 140 * mb},
		{ID: "/dl/cn/国产测试合集/cover.jpg", Name: "cover.jpg", Size: 120 * 1024},
		{ID: "/dl/cn/国产测试合集/thumb.png", Name: "thumb.png", Size: 80 * 1024},
		{ID: "/dl/cn/国产测试合集/readme.txt", Name: "readme.txt", Size: 512},
		{ID: "/dl/cn/国产测试合集/guide.chm", Name: "guide.chm", Size: 32 * 1024},
		{ID: "/dl/cn/国产测试合集/movie.nfo", Name: "movie.nfo", Size: 2048},
		{ID: "/dl/cn/国产测试合集/small_pack.zip", Name: "small_pack.zip", Size: 4 * mb},
		{ID: "/dl/cn/国产测试合集/ad_clip.mp4", Name: "ad_clip.mp4", Size: 3 * mb},
		{ID: "/dl/cn/国产测试合集/big_extra.zip", Name: "big_extra.zip", Size: 65 * mb},
	}

	// Case 1: MinVideoMB = 50, ProtectUnknownFiles = true
	// All < 50MB non-kept attachments go straight to plan.Junk; >= 50MB big_extra.zip stays in plan.ProtectedFiles.
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/media/cn"
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.ProtectUnknownFiles = true

	plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
	if err != nil {
		t.Fatalf("buildResourcePlan(MinVideoMB=50) error = %v", err)
	}
	if plan.NeedsReview {
		t.Fatalf("unexpected NeedsReview=true reason=%q", plan.Reason)
	}
	if len(plan.Moves) != 2 {
		t.Fatalf("expected 2 moved videos, got %+v", plan.Moves)
	}
	entryNames := func(entries []storage.Entry) []string {
		out := make([]string, len(entries))
		for i, e := range entries {
			out[i] = e.Name
		}
		slices.Sort(out)
		return out
	}

	gotJunk := entryNames(plan.Junk)
	wantJunk := []string{"ad_clip.mp4", "cover.jpg", "guide.chm", "movie.nfo", "readme.txt", "small_pack.zip", "thumb.png"}
	if !slices.Equal(gotJunk, wantJunk) {
		t.Fatalf("plan.Junk = %v, want %v", gotJunk, wantJunk)
	}
	gotProtected := entryNames(plan.ProtectedFiles)
	wantProtected := []string{"big_extra.zip"}
	if !slices.Equal(gotProtected, wantProtected) {
		t.Fatalf("plan.ProtectedFiles = %v, want %v", gotProtected, wantProtected)
	}

	// Case 2: .strm file below MinVideoMB must still be protected (never deleted as below-min junk).
	filesWithStrm := append(slices.Clone(files), storage.Entry{
		ID:   "/dl/cn/国产测试合集/index.strm",
		Name: "index.strm",
		Size: 128,
	})
	planWithStrm, err := buildResourcePlan(ctx, entry, filesWithStrm, "cn", cfg, nil, nil, planOptions{})
	if err != nil {
		t.Fatalf("buildResourcePlan(with strm) error = %v", err)
	}
	if !slices.Equal(entryNames(planWithStrm.ProtectedFiles), []string{"big_extra.zip", "index.strm"}) {
		t.Fatalf("expected .strm and big_extra.zip protected, got %v", entryNames(planWithStrm.ProtectedFiles))
	}

	// Case 3: MinVideoMB = 0, ProtectUnknownFiles = true
	// Existing ProtectUnknownFiles protection remains intact when no size limit is configured.
	cfgNoLimit := cfg
	cfgNoLimit.Engine.MinVideoMB = 0
	planNoLimit, err := buildResourcePlan(ctx, entry, files, "cn", cfgNoLimit, nil, nil, planOptions{})
	if err != nil {
		t.Fatalf("buildResourcePlan(MinVideoMB=0) error = %v", err)
	}
	gotProtectedNoLimit := entryNames(planNoLimit.ProtectedFiles)
	for _, mustKeep := range []string{"big_extra.zip", "cover.jpg", "movie.nfo", "readme.txt", "small_pack.zip", "thumb.png"} {
		if !slices.Contains(gotProtectedNoLimit, mustKeep) {
			t.Fatalf("MinVideoMB=0 should still protect %q, got protected=%v junk=%v", mustKeep, gotProtectedNoLimit, entryNames(planNoLimit.Junk))
		}
	}
}

func TestLocalCleanOrganizeDeletesBelowMinSizeAttachmentsAndEmptySourceDir(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1736500000, 0)
	settled := now.Add(-time.Hour)

	root := t.TempDir()
	srcDir := filepath.Join(root, "inbox", "cn", "本地国产清洗测试")
	libDir := filepath.Join(root, "library", "cn")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}

	writeSettled := func(relPath string, data []byte) {
		t.Helper()
		full := filepath.Join(srcDir, relPath)
		if err := os.WriteFile(full, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(full, settled, settled); err != nil {
			t.Fatal(err)
		}
	}
	writeSettled("主视频.mp4", make([]byte, 2<<20)) // 2MB >= MinVideoMB(1MB)
	writeSettled("poster.jpg", []byte("fake-jpeg-bytes"))
	writeSettled("宣传说明.txt", []byte("plain notes below min size"))
	writeSettled("preview.mp4", make([]byte, 128<<10)) // 128KB < 1MB
	if err := os.Chtimes(srcDir, settled, settled); err != nil {
		t.Fatal(err)
	}

	lc, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	database := newTestDB(t)
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = root
	cfg.CnInbox = "/inbox/cn"
	cfg.CnLibrary = "/library/cn"
	cfg.Cover.Enabled = false
	cfg.Artwork.Enabled = false
	cfg.Artwork.GenerateNFO = false
	cfg.Engine.DryRun = false
	cfg.Engine.PreviewBeforeLive = false
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.ProtectUnknownFiles = true
	cfg.Engine.SettleMinutes = 5
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	rec, err := eng.RunOnce(ctx, nil, "manual")
	if err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if rec.CnCount != 1 || rec.IngestedCount != 1 || rec.DeletedCount != 3 {
		t.Fatalf("expected 1 CN ingested and 3 below-min attachments deleted, got %+v", rec)
	}

	// Main video moved to library; all small attachments and the now-empty source dir removed.
	targetVideo := filepath.Join(libDir, "本地国产清洗测试", "主视频.mp4")
	if _, err := os.Stat(targetVideo); err != nil {
		t.Fatalf("expected target video at %s: %v", targetVideo, err)
	}
	if _, err := os.Stat(srcDir); !os.IsNotExist(err) {
		entries, _ := os.ReadDir(srcDir)
		t.Fatalf("expected empty source dir removed, stat err=%v remaining=%v", err, entries)
	}
}

func TestCleanRawSourceOverrideStripsAdDomainAndArticlePreservesManualType(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1736600000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	artRoot := ms.ensurePath("/115open/kurakeep/Article")
	sec := ms.addDir(artRoot, "综合讨论区", settledMtime)
	catDir := ms.addDir(sec, "情色分享", settledMtime)
	ms.ensurePath("/media/cn")

	rawFileID := ms.addFile(catDir, "www.98T.la@丝足玩家V9.MP4", 625<<20, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.Article.Inbox = "/115open/kurakeep/Article"
	cfg.CnLibrary = "/media/cn"
	cfg.Cover.Enabled = false
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.SettleMinutes = 5
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// 1. Initial prepare of unclassified Article entry yields ambiguous draft.
	prep1, err := eng.PrepareInboxItems(ctx, []InboxTargetItem{{
		SourceID:   rawFileID,
		SourceName: "www.98T.la@丝足玩家V9.MP4",
		InboxRef:   "/115open/kurakeep/Article/综合讨论区/情色分享",
		RouteHint:  "mixed",
		IsDir:      false,
		Size:       625 << 20,
		Mtime:      settledMtime,
	}}, false)
	if err != nil || len(prep1.Items) != 1 {
		t.Fatalf("PrepareInboxItems #1 = (%+v, %v)", prep1, err)
	}
	revID := prep1.Items[0].ID

	// 2. Rescrape switching to "cn" even when caller passes raw uncleaned stem "www.98T.la@丝足玩家V9"
	//    MUST still strip the ad domain prefix, clear poisoned ManualTitle, and build a planned snapshot.
	rescraped, err := eng.RescrapeReviewItemDetailed(ctx, revID, ReviewRescrapeOptions{
		PlanID:      prep1.Items[0].PlanID,
		MediaType:   "cn",
		ManualTitle: "www.98T.la@丝足玩家V9",
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(raw title) error = %v", err)
	}
	if rescraped.PlanStatus != planStatusPlanned {
		t.Fatalf("expected PlanStatus=planned, got %q (reason=%q)", rescraped.PlanStatus, rescraped.Reason)
	}
	if rescraped.PreviewTargetDir != "/media/cn/丝足玩家" {
		t.Fatalf("expected cleaned series target dir /media/cn/丝足玩家, got %q", rescraped.PreviewTargetDir)
	}
	if !strings.Contains(rescraped.PreviewFilesJSON, "09.mp4") || strings.Contains(rescraped.PreviewFilesJSON, "98T.la") {
		t.Fatalf("expected cleaned series preview file 09.mp4 without ad domain, got %s", rescraped.PreviewFilesJSON)
	}
	if rescraped.ManualTitle != "" {
		t.Fatalf("expected raw filename not persisted into ManualTitle, got %q", rescraped.ManualTitle)
	}

	// 3. Re-running PrepareInboxItems ("预览") on the manually-classified Article item MUST preserve
	//    ManualType="cn" and keep PlanStatus="planned" (never clobber back into ambiguous Article draft).
	prep2, err := eng.PrepareInboxItems(ctx, []InboxTargetItem{{
		SourceID:   rawFileID,
		SourceName: "www.98T.la@丝足玩家V9.MP4",
		InboxRef:   "/115open/kurakeep/Article/综合讨论区/情色分享",
		RouteHint:  "mixed",
		IsDir:      false,
		Size:       625 << 20,
		Mtime:      settledMtime,
	}}, false)
	if err != nil || len(prep2.Items) != 1 {
		t.Fatalf("PrepareInboxItems #2 = (%+v, %v)", prep2, err)
	}
	if prep2.Items[0].ManualType != "cn" || prep2.Items[0].PlanStatus != planStatusPlanned || prep2.Items[0].PreviewTargetDir != "/media/cn/丝足玩家" {
		t.Fatalf("PrepareInboxItems #2 clobbered manual Article review: %+v", prep2.Items[0])
	}

	// 4. Genuine custom ManualTitle (distinct from raw source name) is still respected and persisted.
	custom, err := eng.RescrapeReviewItemDetailed(ctx, revID, ReviewRescrapeOptions{
		PlanID:      prep2.Items[0].PlanID,
		MediaType:   "cn",
		ManualTitle: "丝足玩家 精选V9",
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(custom) error = %v", err)
	}
	if custom.ManualTitle != "丝足玩家 精选V9" || custom.PreviewTargetDir != "/media/cn/丝足玩家 精选V9" {
		t.Fatalf("expected custom title honored, got ManualTitle=%q TargetDir=%q", custom.ManualTitle, custom.PreviewTargetDir)
	}
}
