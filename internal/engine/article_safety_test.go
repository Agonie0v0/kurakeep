package engine

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func newArticleSafetyEngine(t *testing.T) (*Engine, *mockOfflineUploadStorage, string, string, string) {
	t.Helper()
	ms := newMockOfflineUploadStorage(config.Backend115)
	root := ms.ensurePath("/Article")
	section := ms.addDir(root, "影像", 100)
	leaf := ms.addDir(section, "甲组", 100)
	ms.ensurePath("/library/cn")
	database := newTestDB(t)
	saveEngineTestConfig(t, database, ms.mockStorage, func(c *config.AppConfig) {
		c.CnInbox, c.JavInbox, c.JavLibrary = "", "", ""
		c.Article.Inbox = root
		c.Article.Rules = []config.ArticleRule{{Section: "影像", Category: "甲组", Target: "cn"}}
		c.Engine.DryRun = false
		c.Engine.MaxItemsPerRun = 1
	})
	eng := New(database, NewHub(), WithOpDelayOverride(0, 0),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }))
	return eng, ms, root, section, leaf
}

func TestArticleBatchProgressAndPendingReview(t *testing.T) {
	ctx := t.Context()
	eng, ms, _, _, leaf := newArticleSafetyEngine(t)
	short := ms.addDir(leaf, "A", 100)
	ms.addFile(short, "short.mp4", 1024, 100)
	ms.addFile(leaf, "ABP-123.mp4", 20<<20, 100) // Conflicts with the mapped category.
	ms.addFile(leaf, "Busy.mp4", 20<<20, 100)
	ms.addFile(leaf, "Willow.mp4", 20<<20, 100)
	ms.setOfflineTasks([]storage.OfflineTask{{Name: "Busy.mp4", DirID: leaf, StatusText: storage.OfflineStatusRunning}})

	// Give the scheduler two passes so it revisits the front of the queue.
	var reviewID int64
	for i := range 8 {
		run, err := eng.RunOnce(ctx, nil, "scheduler")
		if err != nil || run.EntriesTotal > 1 {
			t.Fatalf("round %d = %+v, err = %v", i, run, err)
		}
		if run.ReviewCount == 0 {
			continue
		}
		pending, err := eng.db.ListReviewItems(ctx, "pending")
		if err != nil || reviewID != 0 || len(pending) != 1 || pending[0].SourceName != "ABP-123.mp4" {
			t.Fatalf("round %d unexpected review = %+v, err = %v", i, pending, err)
		}
		reviewID = pending[0].ID
		if err := eng.db.UpdateReviewItemScrape(ctx, reviewID, db.ReviewScrapeUpdate{ManualTitle: "人工修订", Reason: "人工核对"}); err != nil {
			t.Fatal(err)
		}
	}
	if rev, err := eng.db.GetReviewItem(ctx, reviewID); err != nil || rev.Status != "pending" || rev.ManualTitle != "人工修订" || rev.Reason != "人工核对" {
		t.Fatalf("pending review = %+v, err = %v", rev, err)
	}
	if got := testNames(ms.listChildrenByPath(leaf)); !slices.Equal(got, []string{"A", "ABP-123.mp4", "Busy.mp4"}) {
		t.Fatalf("remaining items = %v", got)
	}
	if got := testNames(ms.listChildrenByPath("/library/cn/Willow")); !slices.Equal(got, []string{"Willow.mp4"}) {
		t.Fatalf("library = %v", got)
	}
}

func TestArticleKeepsAttachments(t *testing.T) {
	eng, ms, _, _, leaf := newArticleSafetyEngine(t)
	folder := ms.addDir(leaf, "Willow", 100)
	ms.addFile(folder, "Willow.mp4", 20<<20, 100)
	ms.addFile(folder, "notes.zip", 2<<20, 100)
	ms.addFile(folder, "movie.nfo", 1024, 100)
	// With MinVideoMB = 1 (from newArticleSafetyEngine) on CN clean pipeline:
	// >= 1MB notes.zip stays protected while < 1MB movie.nfo is cleaned directly.
	run, err := eng.RunOnce(t.Context(), nil, "scheduler")
	if err != nil || run.IngestedCount != 1 || run.DeletedCount != 1 {
		t.Fatalf("run = %+v, err = %v", run, err)
	}
	if got := testNames(ms.listChildrenByPath(folder)); !slices.Equal(got, []string{"notes.zip"}) {
		t.Fatalf("source attachments (>= MinVideoMB) = %v", got)
	}
	if got := testNames(ms.listChildrenByPath("/library/cn/Willow")); !slices.Equal(got, []string{"Willow.mp4"}) {
		t.Fatalf("library = %v", got)
	}

	// When MinVideoMB = 0 (no size limit), all attachments including small .nfo remain preserved.
	cfg, err := eng.db.LoadConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Engine.MinVideoMB = 0
	if err := eng.db.SaveConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	folder2 := ms.addDir(leaf, "Cedar", 100)
	ms.addFile(folder2, "Cedar.mp4", 20<<20, 100)
	ms.addFile(folder2, "notes.zip", 2<<20, 100)
	ms.addFile(folder2, "movie.nfo", 1024, 100)
	run2, err := eng.RunOnce(t.Context(), nil, "scheduler")
	if err != nil || run2.IngestedCount != 1 || run2.DeletedCount != 0 {
		t.Fatalf("run2 (MinVideoMB=0) = %+v, err = %v", run2, err)
	}
	if got := testNames(ms.listChildrenByPath(folder2)); !slices.Equal(got, []string{"movie.nfo", "notes.zip"}) {
		t.Fatalf("source attachments (MinVideoMB=0) = %v", got)
	}
}

func TestArticleWorkbenchAndPreviewAdvanceSeparately(t *testing.T) {
	ctx := t.Context()
	eng, ms, _, _, leaf := newArticleSafetyEngine(t)
	ms.addFile(leaf, "Busy.mp4", 20<<20, 100)
	ms.addFile(leaf, "River.mp4", 20<<20, 100)
	ms.addFile(leaf, "Willow.mp4", 20<<20, 100)
	ms.setOfflineTasks([]storage.OfflineTask{{Name: "Busy.mp4", DirID: leaf, StatusText: storage.OfflineStatusRunning}})
	dry := true
	for i, want := range []int{0, 1} {
		run, err := eng.RunOnce(ctx, &dry, "manual")
		if err != nil || run.IngestedCount != want {
			t.Fatalf("preview %d = %+v, err = %v", i, run, err)
		}
	}
	if run, err := eng.RunOnce(ctx, nil, "scheduler"); err != nil || run.IngestedCount != 0 || run.SkippedCount != 1 {
		t.Fatalf("first live batch = %+v, err = %v", run, err)
	}
	for i, want := range []int{0, 1, 2} {
		_, pending, err := eng.ScanToWorkbench(ctx)
		if err != nil || len(pending) != want {
			t.Fatalf("scan %d = %+v, err = %v", i, pending, err)
		}
	}
	// An existing pending entry should not consume the next workbench quota.
	ms.setOfflineTasks(nil)
	if n, pending, err := eng.ScanToWorkbench(ctx); err != nil || n != 1 || len(pending) != 3 {
		t.Fatalf("completed download: scanned=%d, pending=%+v, err=%v", n, pending, err)
	}
	ms.addFile(leaf, "Winter.mp4", 20<<20, 100)
	if n, pending, err := eng.ScanToWorkbench(ctx); err != nil || n != 1 || len(pending) != 4 {
		t.Fatalf("new download: scanned=%d, pending=%+v, err=%v", n, pending, err)
	}
}

func TestArticleDiscoveryBoundedAndResumes(t *testing.T) {
	ctx := t.Context()
	eng, ms, root, section, leaf := newArticleSafetyEngine(t)
	spy := newSpyStorage(config.Backend115)
	spy.mockStorage = ms.mockStorage
	spy.failListDirs[ms.addDir(section, "00", 100)] = errors.New("directory not found")
	for i := range articleDirectoryBatch + 1 {
		ms.addDir(section, fmt.Sprintf("%03d", i+1), 100)
	}
	first := ms.addFile(leaf, "River.mp4", 20<<20, 100)
	for i := range articleDirectoryBatch {
		ms.addDir(root, fmt.Sprintf("组%03d", i), 100)
	}
	lastSection := ms.addDir(root, "组999", 100)
	last := ms.addFile(ms.addDir(lastSection, "乙组", 100), "Winter.mp4", 20<<20, 100)
	cfg, err := eng.db.LoadConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Article.Inbox = "/Article"
	var got []string
	for range 3 {
		spy.resetListDirHistory()
		items, err := eng.collectInboxWorkItems(ctx, spy, cfg, 1)
		if err != nil || len(items) > 1 || spy.listDirCount() > 1+2*articleDirectoryBatch {
			t.Fatalf("batch = %+v, listed = %v, err = %v", items, spy.listDirHistory(), err)
		}
		for _, item := range items {
			got = append(got, item.entry.ID)
		}
	}
	if !slices.Equal(got, []string{first, last}) {
		t.Fatalf("entries reached = %v, want %s and %s", got, first, last)
	}
	if routes, err := articleInboxRoutes(ctx, spy, cfg, make(map[string]struct{})); err != nil || len(routes) != articleDirectoryBatch+4 {
		t.Fatalf("manual category list = %+v, err = %v", routes, err)
	}
}

func TestArticleBatchUses115CategoryID(t *testing.T) {
	ctx := t.Context()
	eng, ms, _, section, leaf := newArticleSafetyEngine(t)
	other := ms.addDir(section, "乙组", 100)
	ms.nodes[other].name = ms.nodes[leaf].name
	ms.addFile(leaf, "Willow.mp4", 20<<20, 100)
	ms.addFile(other, "River.mp4", 20<<20, 100)
	cfg, err := eng.db.LoadConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	visited := make(map[string]bool)
	for range 2 {
		items, err := eng.collectInboxWorkItems(ctx, ms, cfg, 1)
		if err != nil || len(items) != 1 || visited[items[0].inboxID] {
			t.Fatalf("expected different 115 categories, visited=%v batch=%+v err=%v", visited, items, err)
		}
		visited[items[0].inboxID] = true
	}
}

func TestArticleApprovalRechecksCurrentSource(t *testing.T) {
	for _, change := range []string{"partial", "size", "mtime", "rename", "move"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			eng, ms, _, section, leaf := newArticleSafetyEngine(t)
			folder := leaf
			if change == "partial" {
				folder = ms.addDir(leaf, "Willow", 100)
			}
			file := ms.addFile(folder, "Willow.mp4", 20<<20, 100)
			_, pending, err := eng.ScanToWorkbench(ctx)
			if err != nil || len(pending) != 1 {
				t.Fatalf("pending=%+v, err=%v", pending, err)
			}
			switch change {
			case "partial":
				ms.addFile(folder, "extra.mp4.part", 1, 200)
			case "size":
				ms.nodes[file].size++
			case "mtime":
				ms.nodes[file].mtime++
			case "rename":
				ms.nodes[file].name = "River.mp4"
			case "move":
				ms.nodes[file].parentID = section
			}
			_, err = eng.ApproveReviewItem(ctx, pending[0].ID, false)
			if err == nil || !strings.Contains(err.Error(), "重新扫描") || len(ms.mkdirCalls)+len(ms.moveCalls)+len(ms.renameCalls)+len(ms.deleteCalls) != 0 {
				t.Fatalf("changed source should require a rescan before writing: %v", err)
			}
		})
	}
}
func TestArticleUnfinishedDownloadsStayInPlace(t *testing.T) {
	for _, scenario := range []string{"partial", "failed"} {
		t.Run(scenario, func(t *testing.T) {
			eng, ms, _, _, leaf := newArticleSafetyEngine(t)
			folder := ms.addDir(leaf, "Willow", 100)
			ms.addFile(folder, "Willow.mp4", 20<<20, 100)
			if scenario == "partial" {
				ms.addFile(folder, "extra.mp4.part", 1024, 100)
			} else {
				ms.setOfflineTasks([]storage.OfflineTask{{Name: "Willow", DirID: leaf, StatusText: storage.OfflineStatusFailed}})
			}
			before := testNames(ms.listChildrenByPath(folder))
			run, err := eng.RunOnce(t.Context(), nil, "scheduler")
			if err != nil || run.IngestedCount != 0 || run.ReviewCount != 0 || run.OpsUsed != 0 {
				t.Fatalf("run = %+v, err = %v", run, err)
			}
			if got := testNames(ms.listChildrenByPath(folder)); !slices.Equal(got, before) {
				t.Fatalf("source files = %v, want %v", got, before)
			}
		})
	}
}

func TestArticleMissingFirstPartNeedsReview(t *testing.T) {
	eng, ms, _, section, _ := newArticleSafetyEngine(t)
	ctx := t.Context()
	leaf := ms.addDir(section, "高清有码", 100)
	file := ms.addFile(leaf, "SSIS-001-CD2.mp4", 20<<20, 100)
	cfg, err := eng.db.LoadConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg.JavLibrary = ms.ensurePath("/library/jav")
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)
	eng.scraperFactory = scraperFactory // A matching movie must not override a missing part.
	if err := eng.db.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	run, err := eng.RunOnce(ctx, nil, "scheduler")
	if err != nil || run.ReviewCount != 1 || run.IngestedCount != 0 || run.OpsUsed != 0 {
		t.Fatalf("run = %+v, err = %v", run, err)
	}
	pending, err := eng.db.ListReviewItems(ctx, "pending")
	if err != nil || len(pending) != 1 || pending[0].SourceID != file || pending[0].DetectedNumber != "SSIS-001" {
		t.Fatalf("pending review = %+v, err = %v", pending, err)
	}
}

func TestArticleManual115RoutingLevels(t *testing.T) {
	ctx := t.Context()
	eng, ms, root, section, leaf := newArticleSafetyEngine(t)
	file := ms.addFile(leaf, "Willow.mp4", 20<<20, 100)
	ref := root + "/影像/甲组"
	list, err := eng.ListInboxEntries(ctx, "mixed")
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("inbox = %+v, err = %v", list, err)
	}
	item := list.Items[0]
	if item.InboxRef != ref || item.InboxID != leaf || item.SourceID != file || item.RouteHint != "mixed" || item.GuessType != "cn" {
		t.Fatalf("listed item = %+v", item)
	}
	// The 115 directory browser supplies raw CIDs, without the display path or file size.
	targets := []InboxTargetItem{
		{InboxRef: root, SourceID: section, SourceName: "影像", IsDir: true},
		{InboxRef: section, SourceID: leaf, SourceName: "甲组", IsDir: true},
		{InboxRef: leaf, SourceID: file, SourceName: item.SourceName},
	}
	prep, err := eng.PrepareInboxItems(ctx, targets, false)
	if err != nil || prep.Prepared != 1 || prep.Failed != 2 || len(prep.Items) != 1 {
		t.Fatalf("prepare = %+v, err = %v", prep, err)
	}
	if rev := prep.Items[0]; rev.SourceDir != ref || rev.SourceID != file || rev.DetectedType != "cn" || rev.PreviewTargetDir != "/library/cn/Willow" {
		t.Fatalf("prepared item = %+v", rev)
	}
	result, err := eng.OrganizeInboxItems(ctx, targets, false, false)
	if err != nil || result.Approved != 1 || result.Failed != 2 || len(result.Records) != 1 || result.Records[0].SourcePath != ref+"/Willow.mp4" {
		t.Fatalf("organize = %+v, err = %v", result, err)
	}
	if got := testNames(ms.listChildrenByPath("/library/cn/Willow")); !ms.exists(section) || !ms.exists(leaf) || !slices.Equal(got, []string{"Willow.mp4"}) {
		t.Fatalf("expected both routing directories and the organized file, got %v", got)
	}
}

func TestArticleManualOverridesSettlePeriodWhileSchedulerRespectsIt(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1733630000, 0)
	settlingMtime := now.Add(-2 * time.Minute).Unix()

	ms := newMockOfflineUploadStorage(config.Backend115)
	root := ms.ensurePath("/Article")
	section := ms.addDir(root, "影像", settlingMtime)
	leaf := ms.addDir(section, "甲组", settlingMtime)
	ms.ensurePath("/library/cn")
	database := newTestDB(t)
	saveEngineTestConfig(t, database, ms.mockStorage, func(c *config.AppConfig) {
		c.CnInbox, c.JavInbox, c.JavLibrary = "", "", ""
		c.Article.Inbox = root
		c.Article.Rules = []config.ArticleRule{{Section: "影像", Category: "甲组", Target: "cn"}}
		c.Engine.DryRun = false
		c.Engine.SettleMinutes = 10
		c.Engine.MaxItemsPerRun = 10
	})
	eng := New(database, NewHub(),
		WithOpDelayOverride(0, 0),
		WithNowFunc(func() time.Time { return now }),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
	)

	// 1. Freshly completed Article folder still inside 10-minute settle period.
	freshDir := ms.addDir(leaf, "Willow", settlingMtime)
	ms.addFile(freshDir, "Willow.mp4", 20<<20, settlingMtime)

	// Automated scheduled run must still respect settle period and skip it.
	schedRun, err := eng.RunOnce(ctx, nil, "scheduler")
	if err != nil || schedRun.IngestedCount != 0 || schedRun.SkippedCount != 1 {
		t.Fatalf("scheduler should skip settling Article item: run=%+v err=%v", schedRun, err)
	}

	// Manual preview (PrepareInboxItems) must succeed immediately despite settle period.
	target := InboxTargetItem{
		SourceID:   freshDir,
		SourceName: "Willow",
		InboxRef:   root + "/影像/甲组",
		RouteHint:  "mixed",
		IsDir:      true,
		Mtime:      settlingMtime,
	}
	prep, err := eng.PrepareInboxItems(ctx, []InboxTargetItem{target}, false)
	if err != nil || !prep.OK || prep.Prepared != 1 || len(prep.Items) != 1 {
		t.Fatalf("manual preview should override settle period: res=%+v err=%v", prep, err)
	}

	// Manual live organize must also succeed immediately despite settle period.
	target.PlanID = prep.Items[0].PlanID
	org, err := eng.OrganizeInboxItems(ctx, []InboxTargetItem{target}, false, false)
	if err != nil || !org.OK || org.Approved != 1 {
		t.Fatalf("manual organize should override settle period: res=%+v err=%v", org, err)
	}
	if got := testNames(ms.listChildrenByPath("/library/cn/Willow")); !slices.Equal(got, []string{"Willow.mp4"}) {
		t.Fatalf("expected Willow.mp4 organized immediately, got %v", got)
	}

	// 2. Folder containing an active .part temp file: read-only preview allowed, live write still blocked.
	partDir := ms.addDir(leaf, "River", settlingMtime)
	ms.addFile(partDir, "River.mp4", 20<<20, settlingMtime)
	ms.addFile(partDir, "River.mp4.part", 1024, settlingMtime)
	partTarget := InboxTargetItem{
		SourceID:   partDir,
		SourceName: "River",
		InboxRef:   root + "/影像/甲组",
		RouteHint:  "mixed",
		IsDir:      true,
		Mtime:      settlingMtime,
	}
	prepPart, err := eng.PrepareInboxItems(ctx, []InboxTargetItem{partTarget}, false)
	if err != nil || !prepPart.OK || prepPart.Prepared != 1 {
		t.Fatalf("read-only preview should inspect folder with .part file: res=%+v err=%v", prepPart, err)
	}
	partTarget.PlanID = prepPart.Items[0].PlanID
	orgPart, err := eng.OrganizeInboxItems(ctx, []InboxTargetItem{partTarget}, false, false)
	if err != nil || orgPart.OK || orgPart.Approved != 0 || len(orgPart.Errors) == 0 || !strings.Contains(orgPart.Errors[0], "临时文件") {
		t.Fatalf("manual live write must still block folder with .part temp file: res=%+v err=%v", orgPart, err)
	}
}

func TestArticleAdVideosAndPromoClutterCleanedWhileAttachmentsPreserved(t *testing.T) {
	ctx := t.Context()
	eng, ms, _, section, _ := newArticleSafetyEngine(t)
	leaf := ms.addDir(section, "无码破解", 100)
	ms.ensurePath("/library/jav")
	cfg, err := eng.db.LoadConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg.JavLibrary = "/library/jav"
	cfg.Engine.MinVideoMB = 100
	cfg.Engine.ProtectUnknownFiles = true
	cfg.Engine.MaxItemsPerRun = 10
	cfg.Engine.DuplicateIntercept = false
	cfg.Replacement.Enabled = false
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Translator.TranslateTitle = false
	cfg.Jav.DirTemplate = "{number} {title}"
	cfg.Article.Rules = append(cfg.Article.Rules, config.ArticleRule{
		Section:  "影像",
		Category: "无码破解",
		Target:   "jav",
	})
	if err := eng.db.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)
	eng.scraperFactory = scraperFactory

	// 1. Folder with qualifying main video + small BT ad videos + promo txt + html (no attachments)
	cleanDir := ms.addDir(leaf, "SSIS-001-LTX", 100)
	ms.addFile(cleanDir, "489155.com@SSIS-001-LTX.mp4", 200<<20, 100)
	ms.addFile(cleanDir, "台湾uu美少女直播 20年信誉保证服务全球.mp4", 5<<20, 100)
	ms.addFile(cleanDir, "社 區 最 新 情 報.mp4", 3<<20, 100)
	ms.addFile(cleanDir, "最 新 位 址 獲 取：489155.com 收藏不迷路.txt", 128, 100)
	ms.addFile(cleanDir, "聚 合 全 網 H 直 播.html", 256, 100)

	// Verify LTX custom watermark rule auto-detects from folder/file name.
	badges := collectArtworkBadges(
		jav.ParseResult{},
		cleaner.QualityInfo{},
		false,
		nil,
		"SSIS-001-LTX",
		[]string{"/Article/影像/无码破解/SSIS-001-LTX", "489155.com@SSIS-001-LTX.mp4"},
		cfg.Artwork.WatermarkBadges,
		cfg.Artwork.WatermarkCustomRules,
	)
	if !slices.Contains(badges, "LTX") {
		t.Fatalf("expected LTX badge auto-detected for SSIS-001-LTX, got %v", badges)
	}

	run, err := eng.RunOnce(ctx, nil, "scheduler")
	if err != nil || run.IngestedCount != 1 || run.ReviewCount != 0 || run.DeletedCount < 4 {
		t.Fatalf("expected Article ad-clutter item auto-organized & cleaned, got run=%+v err=%v", run, err)
	}
	if ms.exists(cleanDir) {
		t.Fatalf("expected empty source dir removed after cleaning ad clutter, remaining=%v", testNames(ms.listChildrenByPath(cleanDir)))
	}
	if got := testNames(ms.listChildrenByPath("/library/jav/SSIS-001 日本語タイトル")); !slices.Equal(got, []string{"SSIS-001.mp4"}) {
		t.Fatalf("unexpected organized files = %v", got)
	}

	// 2. Same ad clutter alongside a real user attachment (notes.zip) -> ad clutter cleaned, notes.zip preserved!
	attachDir := ms.addDir(leaf, "SSIS-001-LTX-ATTACH", 100)
	ms.addFile(attachDir, "489155.com@SSIS-001-LTX.mp4", 200<<20, 100)
	ms.addFile(attachDir, "台湾uu美少女直播 20年信誉保证服务全球.mp4", 5<<20, 100)
	ms.addFile(attachDir, "最 新 位 址 獲 取：489155.com 收藏不迷路.txt", 128, 100)
	ms.addFile(attachDir, "聚 合 全 網 H 直 播.html", 256, 100)
	ms.addFile(attachDir, "notes.zip", 2<<20, 100)

	run2, err := eng.RunOnce(ctx, nil, "scheduler")
	if err != nil || run2.IngestedCount != 1 || run2.DeletedCount != 3 {
		t.Fatalf("expected 3 ad files cleaned while preserving notes.zip, got run=%+v err=%v", run2, err)
	}
	if got := testNames(ms.listChildrenByPath(attachDir)); !slices.Equal(got, []string{"notes.zip"}) {
		t.Fatalf("expected only notes.zip preserved in source dir, got %v", got)
	}
}
