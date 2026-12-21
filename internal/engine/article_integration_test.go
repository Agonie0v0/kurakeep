package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestArticleScheduledIngestion(t *testing.T) {
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)
	for _, backend := range []string{config.BackendCD2, config.Backend115} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			database := newTestDB(t)
			ms := newMockOfflineUploadStorage(backend)
			now := time.Unix(1700000000, 0)
			old := now.Add(-time.Hour).Unix()
			const size = 200 << 20
			root := ms.ensurePath("/115open/Article")
			section := ms.addDir(root, "影像", old)
			cn := ms.addDir(section, "甲组", old)
			jav := ms.addDir(section, "乙组", old)
			ms.ensurePath("/library/cn")
			ms.ensurePath("/library/jav")
			saveEngineTestConfig(t, database, ms.mockStorage, func(c *config.AppConfig) {
				c.CnInbox, c.JavInbox = "", ""
				c.Article.Inbox = root
				c.Article.Rules = []config.ArticleRule{
					{Section: "影像", Category: "甲组", Target: "cn"},
					{Section: "影像", Category: "乙组", Target: "jav"},
				}
				c.Scraper.Enabled = true
				c.Translator.Enabled = false
				c.Translator.TranslateTitle = false
				c.Scraper.OnScrapeFail = config.OnScrapeFailFallbackNumber
				c.Jav.DirTemplate = "{number} {title}"
				c.Engine.DryRun = false
				c.Engine.SettleMinutes = 10
				c.Engine.AutoOrganizeOffline = false
			})
			eng := New(database, NewHub(),
				WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
				WithScraperFactory(scraperFactory),
				WithNowFunc(func() time.Time { return now }), WithOpDelayOverride(0, 0))

			// The single-word filename needs the Article mapping to reach the clean pipeline.
			ms.addFile(cn, "Willow 1080p.mp4", size, old)
			movie := ms.addDir(jav, "SSIS-001", old)
			ms.addFile(movie, "SSIS-001.mkv", size, old)
			ms.addFile(cn, "ABP-123.mp4", size, old) // number conflicts with the source category
			ms.addFile(jav, "MISS-404.mp4", size, old)
			ms.addFile(cn, "短片.mp4", 1024, old)
			bundle := ms.addDir(cn, "双片合集", old)
			ms.addFile(bundle, "清晨.mp4", size, old)
			ms.addFile(bundle, "日落.mp4", size, old)
			javBundle := ms.addDir(jav, "双番号合集", old)
			ms.addFile(javBundle, "SSIS-002.mp4", size, old)
			ms.addFile(javBundle, "SSIS-003.mp4", size, old)
			recent := ms.addDir(cn, "码头新作", old)
			ms.addFile(recent, "码头新作.mp4", size, now.Unix())
			ms.addFile(cn, "Rivers.mp4", size, old)
			// External submissions have no locally tracked hash. Match the actual leaf directory.
			active := storage.OfflineTask{Name: "Rivers.mp4", StatusText: storage.OfflineStatusRunning}
			if backend == config.Backend115 {
				active.DirID = cn
			} else {
				active.SavePath = cn
			}
			ms.setOfflineTasks([]storage.OfflineTask{active})

			dry := true
			preview, err := eng.RunOnce(ctx, &dry, "manual")
			if err != nil || preview.IngestedCount != 3 {
				t.Fatalf("preview = %+v, err = %v", preview, err)
			}
			if pending, err := database.ListReviewItems(ctx, "pending"); err != nil || len(pending) != 0 {
				t.Fatalf("pending after preview = %v, err = %v", pending, err)
			}

			run, err := eng.RunOnce(ctx, nil, "scheduler")
			if err != nil || run.JavCount != 1 || run.CnCount != 2 {
				t.Fatalf("scheduled run = %+v, err = %v", run, err)
			}
			checkFiles := func(dir string, want ...string) {
				t.Helper()
				if got := testNames(ms.listChildrenByPath(dir)); !slices.Equal(got, want) {
					t.Errorf("contents of %q = %v, want %v", dir, got, want)
				}
			}
			checkFiles("/library/cn/Willow", "Willow 1080p.mp4")
			checkFiles("/library/cn/双片合集", "日落.mp4", "清晨.mp4")
			checkFiles("/library/jav/SSIS-001 日本語タイトル", "SSIS-001.mkv")
			checkFiles(cn, "ABP-123.mp4", "Rivers.mp4", "短片.mp4", "码头新作")
			checkFiles(jav, "MISS-404.mp4", "双番号合集")
			checkFiles(javBundle, "SSIS-002.mp4", "SSIS-003.mp4")
			checkFiles(recent, "码头新作.mp4")
			pending, err := database.ListReviewItems(ctx, "pending")
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, rev := range pending {
				if rev.RouteHint != "mixed" || rev.Reason == "" {
					t.Errorf("missing Article review context: %+v", rev)
				}
				names = append(names, rev.SourceName)
			}
			for _, want := range []string{"ABP-123.mp4", "双番号合集", "MISS-404.mp4"} {
				if !slices.Contains(names, want) {
					t.Errorf("missing review for %q, got %v", want, names)
				}
			}

			// A later tick must pick up completed downloads even after their tasks disappear.
			now = now.Add(15 * time.Minute)
			ms.setOfflineTasks(nil)
			next, err := eng.RunOnce(ctx, nil, "scheduler")
			if err != nil || next.IngestedCount != 2 {
				t.Fatalf("second scheduled run = %+v, err = %v", next, err)
			}
			checkFiles("/library/cn/Rivers", "Rivers.mp4")
			checkFiles("/library/cn/码头新作", "码头新作.mp4")
			checkFiles(section, "乙组", "甲组")
		})
	}
}
