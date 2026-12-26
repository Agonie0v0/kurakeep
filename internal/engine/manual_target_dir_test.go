package engine

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func strPtr(s string) *string { return &s }

func TestOrganizeInboxItems_ManualTargetDirDirectAndCollision(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1737000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	ms := newMockStorage(config.BackendCD2)
	cnInbox := ms.ensurePath("/inbox/cn")
	// Existing library has a sibling folder "糖心Vlog" to prove direct mode does NOT redirect there.
	libRoot := ms.ensurePath("/library/cn")
	ms.addDir(libRoot, "糖心Vlog", settled)

	// Target custom folder already has "圣诞特辑.mp4" to verify collision-safe renaming.
	customDir := ms.ensurePath("/custom/BunnyUmi")
	ms.addFile(customDir, "圣诞特辑.mp4", 100<<20, settled)

	f1 := ms.addFile(cnInbox, "www.98T.la@圣诞特辑.mp4", 120<<20, settled)
	f2 := ms.addFile(cnInbox, "www.98T.la@糖心Vlog 卧室自拍.mp4", 125<<20, settled)

	database := newTestDB(t)
	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Backend = config.BackendCD2
		c.JavInbox = "/inbox/jav"
		c.JavLibrary = "/library/jav" // Global config is ready, while category "cn" has NO library_dir.
		c.CnInbox = "/inbox/cn"
		c.CnLibrary = "" // Category has NO default library_dir; explicit TargetDir must still succeed!
		c.Cover.Enabled = false
		c.Engine.DryRun = false
		c.Engine.MinVideoMB = 10
		c.Engine.PreviewBeforeLive = false
	})

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	targets := []InboxTargetItem{
		{
			SourceID:      f1,
			SourceName:    "www.98T.la@圣诞特辑.mp4",
			InboxRef:      "/inbox/cn",
			RouteHint:     "cn",
			TargetDir:     "/custom/BunnyUmi",
			TargetDirMode: "", // empty mode defaults to "direct"
			Size:          120 << 20,
			Mtime:         settled,
		},
		{
			SourceID:      f2,
			SourceName:    "www.98T.la@糖心Vlog 卧室自拍.mp4",
			InboxRef:      "/inbox/cn",
			RouteHint:     "cn",
			TargetDir:     "/custom/BunnyUmi",
			TargetDirMode: "direct",
			Size:          125 << 20,
			Mtime:         settled,
		},
	}

	res, err := eng.OrganizeInboxItems(ctx, targets, false, false)
	if err != nil {
		t.Fatalf("OrganizeInboxItems error = %v", err)
	}
	if !res.OK || res.Approved != 2 || res.Failed != 0 {
		t.Fatalf("OrganizeInboxItems = (ok=%v approved=%d failed=%d errs=%v), want 2 approved", res.OK, res.Approved, res.Failed, res.Errors)
	}

	for _, rec := range res.Records {
		if rec.TargetDir != "/custom/BunnyUmi" {
			t.Fatalf("record TargetDir = %q, want /custom/BunnyUmi", rec.TargetDir)
		}
	}

	children := ms.listChildrenByPath("/custom/BunnyUmi")
	for _, ch := range children {
		if ch.isDir {
			t.Fatalf("direct mode must not create nested subdirectories, found dir %q", ch.name)
		}
	}
	names := testNames(children)
	wantNames := []string{"圣诞特辑.mp4", "圣诞特辑_2.mp4", "糖心Vlog 卧室自拍.mp4"}
	slices.Sort(names)
	slices.Sort(wantNames)
	if !slices.Equal(names, wantNames) {
		t.Fatalf("/custom/BunnyUmi files = %v, want %v", names, wantNames)
	}
}

func TestOrganizeInboxItems_ManualTargetDirNested(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1737000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	ms := newMockStorage(config.BackendCD2)
	cnInbox := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/cn")
	ms.ensurePath("/custom/OnlyFans")

	f1 := ms.addFile(cnInbox, "www.98T.la@海边写真特辑.mp4", 120<<20, settled)

	database := newTestDB(t)
	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Backend = config.BackendCD2
		c.JavInbox, c.JavLibrary = "", ""
		c.CnInbox = "/inbox/cn"
		c.CnLibrary = "/library/cn"
		c.Cover.Enabled = false
		c.Engine.DryRun = false
		c.Engine.MinVideoMB = 10
		c.Engine.PreviewBeforeLive = false
	})

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	res, err := eng.OrganizeInboxItems(ctx, []InboxTargetItem{
		{
			SourceID:      f1,
			SourceName:    "www.98T.la@海边写真特辑.mp4",
			InboxRef:      "/inbox/cn",
			RouteHint:     "cn",
			TargetDir:     "/custom/OnlyFans",
			TargetDirMode: "nested",
			Size:          120 << 20,
			Mtime:         settled,
		},
	}, false, false)
	if err != nil {
		t.Fatalf("OrganizeInboxItems error = %v", err)
	}
	if !res.OK || res.Approved != 1 || res.Failed != 0 {
		t.Fatalf("OrganizeInboxItems = (ok=%v approved=%d failed=%d errs=%v)", res.OK, res.Approved, res.Failed, res.Errors)
	}
	if res.Records[0].TargetDir != "/custom/OnlyFans/海边写真特辑" {
		t.Fatalf("nested TargetDir = %q, want /custom/OnlyFans/海边写真特辑", res.Records[0].TargetDir)
	}
	gotFiles := testNames(ms.listChildrenByPath("/custom/OnlyFans/海边写真特辑"))
	if !slices.Equal(gotFiles, []string{"海边写真特辑.mp4"}) {
		t.Fatalf("nested files = %v, want [海边写真特辑.mp4]", gotFiles)
	}
}

func TestPrepareRescrapeApprove_ManualTargetDirLifecycle(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1737000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	ms := newMockStorage(config.BackendCD2)
	cnInbox := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/cn")
	ms.ensurePath("/custom/FolderA")
	ms.ensurePath("/custom/FolderB")

	f1 := ms.addFile(cnInbox, "www.98T.la@卧室写真.mp4", 120<<20, settled)

	database := newTestDB(t)
	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Backend = config.BackendCD2
		c.JavInbox, c.JavLibrary = "", ""
		c.CnInbox = "/inbox/cn"
		c.CnLibrary = "/library/cn"
		c.Cover.Enabled = false
		c.Engine.DryRun = false
		c.Engine.MinVideoMB = 10
		c.Engine.PreviewBeforeLive = true
	})

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// 1. Prepare with TargetDir = /custom/FolderA (direct)
	prep, err := eng.PrepareInboxItems(ctx, []InboxTargetItem{
		{
			SourceID:      f1,
			SourceName:    "www.98T.la@卧室写真.mp4",
			InboxRef:      "/inbox/cn",
			RouteHint:     "cn",
			TargetDir:     "/custom/FolderA",
			TargetDirMode: "direct",
			Size:          120 << 20,
			Mtime:         settled,
		},
	}, false)
	if err != nil || !prep.OK || len(prep.Items) != 1 {
		t.Fatalf("PrepareInboxItems = (ok=%v items=%d err=%v errs=%v)", prep.OK, len(prep.Items), err, prep.Errors)
	}
	rev := prep.Items[0]
	if rev.ManualTargetDir != "/custom/FolderA" || rev.ManualTargetDirMode != "direct" {
		t.Fatalf("prepared manual target = (%q, %q), want (/custom/FolderA, direct)", rev.ManualTargetDir, rev.ManualTargetDirMode)
	}
	if rev.PreviewTargetDir != "/custom/FolderA" {
		t.Fatalf("prepared PreviewTargetDir = %q, want /custom/FolderA", rev.PreviewTargetDir)
	}

	// 2. Rescrape changing TargetDir -> /custom/FolderB + nested
	updated1, err := eng.RescrapeReviewItemDetailed(ctx, rev.ID, ReviewRescrapeOptions{
		PlanID:        rev.PlanID,
		MediaType:     "cn",
		ManualTitle:   "精修卧室写真",
		TargetDir:     strPtr("/custom/FolderB"),
		TargetDirMode: strPtr("nested"),
	})
	if err != nil {
		t.Fatalf("Rescrape #1 error = %v", err)
	}
	if updated1.ManualTargetDir != "/custom/FolderB" || updated1.ManualTargetDirMode != "nested" {
		t.Fatalf("rescrape #1 manual target = (%q, %q), want (/custom/FolderB, nested)", updated1.ManualTargetDir, updated1.ManualTargetDirMode)
	}
	if updated1.PreviewTargetDir != "/custom/FolderB/精修卧室写真" {
		t.Fatalf("rescrape #1 PreviewTargetDir = %q, want /custom/FolderB/精修卧室写真", updated1.PreviewTargetDir)
	}

	// 3. Rescrape omitting TargetDir (nil) preserves existing ManualTargetDir & Mode
	updated2, err := eng.RescrapeReviewItemDetailed(ctx, rev.ID, ReviewRescrapeOptions{
		PlanID:      updated1.PlanID,
		MediaType:   "cn",
		ManualTitle: "精修卧室写真二",
	})
	if err != nil {
		t.Fatalf("Rescrape #2 error = %v", err)
	}
	if updated2.ManualTargetDir != "/custom/FolderB" || updated2.ManualTargetDirMode != "nested" {
		t.Fatalf("rescrape #2 should preserve manual target, got (%q, %q)", updated2.ManualTargetDir, updated2.ManualTargetDirMode)
	}
	if updated2.PreviewTargetDir != "/custom/FolderB/精修卧室写真二" {
		t.Fatalf("rescrape #2 PreviewTargetDir = %q, want /custom/FolderB/精修卧室写真二", updated2.PreviewTargetDir)
	}

	// 4. Rescrape with empty TargetDir ("") clears override back to default library
	updated3, err := eng.RescrapeReviewItemDetailed(ctx, rev.ID, ReviewRescrapeOptions{
		PlanID:      updated2.PlanID,
		MediaType:   "cn",
		ManualTitle: "精修卧室写真二",
		TargetDir:   strPtr(""),
	})
	if err != nil {
		t.Fatalf("Rescrape #3 error = %v", err)
	}
	if updated3.ManualTargetDir != "" || updated3.ManualTargetDirMode != "" {
		t.Fatalf("rescrape #3 should clear manual target, got (%q, %q)", updated3.ManualTargetDir, updated3.ManualTargetDirMode)
	}
	if updated3.PreviewTargetDir != "/library/cn/精修卧室写真二" {
		t.Fatalf("rescrape #3 PreviewTargetDir = %q, want /library/cn/精修卧室写真二", updated3.PreviewTargetDir)
	}

	// 5. Rescrape back to /custom/FolderA (direct) and approve execution
	updated4, err := eng.RescrapeReviewItemDetailed(ctx, rev.ID, ReviewRescrapeOptions{
		PlanID:        updated3.PlanID,
		MediaType:     "cn",
		ManualTitle:   "最终成片",
		TargetDir:     strPtr("/custom/FolderA"),
		TargetDirMode: strPtr("direct"),
	})
	if err != nil {
		t.Fatalf("Rescrape #4 error = %v", err)
	}
	hist, err := eng.ApproveReviewItemVersion(ctx, rev.ID, false, updated4.PlanID)
	if err != nil {
		t.Fatalf("ApproveReviewItemVersion error = %v", err)
	}
	if hist.TargetDir != "/custom/FolderA" {
		t.Fatalf("approved TargetDir = %q, want /custom/FolderA", hist.TargetDir)
	}
	gotFiles := testNames(ms.listChildrenByPath("/custom/FolderA"))
	if !slices.Equal(gotFiles, []string{"最终成片.mp4"}) {
		t.Fatalf("/custom/FolderA files = %v, want [最终成片.mp4]", gotFiles)
	}
}

func TestOrganizeInboxItems_ManualTargetDirReplanOverPending(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1737000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	ms := newMockStorage(config.BackendCD2)
	cnInbox := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/cn")
	ms.ensurePath("/custom/DirA")
	ms.ensurePath("/custom/DirB")

	f1 := ms.addFile(cnInbox, "www.98T.la@清纯日常.mp4", 120<<20, settled)

	database := newTestDB(t)
	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Backend = config.BackendCD2
		c.JavInbox, c.JavLibrary = "", ""
		c.CnInbox = "/inbox/cn"
		c.CnLibrary = "/library/cn"
		c.Cover.Enabled = false
		c.Engine.DryRun = false
		c.Engine.MinVideoMB = 10
		c.Engine.PreviewBeforeLive = false
	})

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// Prepare into DirA first.
	prep, err := eng.PrepareInboxItems(ctx, []InboxTargetItem{
		{
			SourceID:      f1,
			SourceName:    "www.98T.la@清纯日常.mp4",
			InboxRef:      "/inbox/cn",
			RouteHint:     "cn",
			TargetDir:     "/custom/DirA",
			TargetDirMode: "direct",
			Size:          120 << 20,
			Mtime:         settled,
		},
	}, false)
	if err != nil || !prep.OK || len(prep.Items) != 1 {
		t.Fatalf("PrepareInboxItems failed: err=%v errs=%v", err, prep.Errors)
	}

	// Now organize from inbox with a DIFFERENT TargetDir (/custom/DirB): must replan and ingest into DirB!
	res, err := eng.OrganizeInboxItems(ctx, []InboxTargetItem{
		{
			SourceID:      f1,
			SourceName:    "www.98T.la@清纯日常.mp4",
			InboxRef:      "/inbox/cn",
			RouteHint:     "cn",
			TargetDir:     "/custom/DirB",
			TargetDirMode: "direct",
			Size:          120 << 20,
			Mtime:         settled,
		},
	}, false, false)
	if err != nil {
		t.Fatalf("OrganizeInboxItems error = %v", err)
	}
	if !res.OK || res.Approved != 1 || res.Failed != 0 {
		t.Fatalf("OrganizeInboxItems = (ok=%v approved=%d failed=%d errs=%v)", res.OK, res.Approved, res.Failed, res.Errors)
	}
	if res.Records[0].TargetDir != "/custom/DirB" {
		t.Fatalf("TargetDir = %q, want /custom/DirB", res.Records[0].TargetDir)
	}
	if gotA := testNames(ms.listChildrenByPath("/custom/DirA")); len(gotA) != 0 {
		t.Fatalf("DirA should remain empty, got %v", gotA)
	}
	if gotB := testNames(ms.listChildrenByPath("/custom/DirB")); !slices.Equal(gotB, []string{"清纯日常.mp4"}) {
		t.Fatalf("DirB files = %v, want [清纯日常.mp4]", gotB)
	}
}

func TestResolveScopedTargetLibID_115NumericCIDGuard(t *testing.T) {
	ctx := t.Context()
	ms := newMockStorage(config.Backend115)
	existingID := ms.addDir(ms.ensurePath("/"), "OnlyFans", time.Now().Unix())
	// Replace entry with numeric CID to simulate 115 behavior on missing numeric CID.
	if existingID == "" {
		t.Fatal("failed to create test dir")
	}
	// Missing numeric CID on 115 must error instead of calling Mkdir("999888777") under root.
	_, err := resolveScopedTargetLibID(ctx, ms, "999888777", nil, 0, config.Backend115)
	if err == nil {
		t.Fatalf("expected error for nonexistent numeric 115 CID, got nil")
	}
	for _, ch := range ms.listChildrenByPath("/") {
		if strings.TrimSpace(ch.name) == "999888777" {
			t.Fatalf("resolveScopedTargetLibID must NOT create a directory named after a numeric 115 CID")
		}
	}
}
