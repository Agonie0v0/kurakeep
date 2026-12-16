package engine

import (
	"slices"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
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
	run, err := eng.RunOnce(t.Context(), nil, "scheduler")
	if err != nil || run.IngestedCount != 1 || run.DeletedCount != 0 {
		t.Fatalf("run = %+v, err = %v", run, err)
	}
	if got := testNames(ms.listChildrenByPath(folder)); !slices.Equal(got, []string{"movie.nfo", "notes.zip"}) {
		t.Fatalf("source attachments = %v", got)
	}
	if got := testNames(ms.listChildrenByPath("/library/cn/Willow")); !slices.Equal(got, []string{"Willow.mp4"}) {
		t.Fatalf("library = %v", got)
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
