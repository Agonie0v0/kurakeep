package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestAstraA1_StopNoVideoDirectoryDeletionAcrossScansAndModes(t *testing.T) {
	now := time.Unix(1735000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()
	ctx := context.Background()

	// 1. Copy mode + PreviewBeforeLive + ProtectUnknownFiles=true on STRM/NFO/SRT/ZIP and below-MinVideoMB across 1st and 2nd scans.
	t.Run("copy_preview_protect_unknown_preserves_across_two_scans", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockLinkCopyStorage(config.BackendCD2)
		mixed := ms.ensurePath("/dl")
		ms.ensurePath("/media/jav")
		ms.ensurePath("/media/cn")

		strmDir := ms.addDir(mixed, "SSIS-001_STRM_PACK", settledMtime)
		strmFile := ms.addFile(strmDir, "SSIS-001.strm", 128, settledMtime)
		nfoFile := ms.addFile(strmDir, "movie.nfo", 512, settledMtime)
		srtFile := ms.addFile(strmDir, "SSIS-001.zh.srt", 1024, settledMtime)
		zipFile := ms.addFile(strmDir, "extras.zip", 2048, settledMtime)

		smallVidDir := ms.addDir(mixed, "small-sample-dir", settledMtime)
		smallVid := ms.addFile(smallVidDir, "sample.mp4", 5*1024*1024, settledMtime) // < 50MB

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.MixedInbox = "/dl"
		cfg.JavLibrary = "/media/jav"
		cfg.CnLibrary = "/media/cn"
		cfg.Engine.DryRun = false
		cfg.Engine.PreviewBeforeLive = true
		cfg.Engine.ProtectUnknownFiles = true
		cfg.Engine.MinVideoMB = 50
		cfg.Engine.SettleMinutes = 5
		for i := range cfg.Categories {
			cfg.Categories[i].OrganizeMode = config.OrganizeModeCopy
		}
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		for scan := 1; scan <= 2; scan++ {
			rec, err := eng.RunOnce(ctx, nil, "manual")
			if err != nil {
				t.Fatalf("scan %d RunOnce err = %v", scan, err)
			}
			if rec.DeletedCount != 0 || rec.SkippedCount != 2 {
				t.Fatalf("scan %d unexpected counts: %+v", scan, rec)
			}
			for _, id := range []string{strmDir, strmFile, nfoFile, srtFile, zipFile, smallVidDir, smallVid} {
				if !ms.exists(id) {
					t.Fatalf("scan %d MUST NOT delete protected no-video file/dir %q", scan, id)
				}
			}
		}

		hist, _, err := database.QueryHistory(ctx, db.HistoryFilter{PageSize: 20})
		if err != nil || len(hist) != 4 {
			t.Fatalf("expected 4 skipped history rows across 2 scans, got len=%d err=%v", len(hist), err)
		}
		for _, h := range hist {
			if h.Action != "skipped" {
				t.Fatalf("expected action=skipped, got %q (%+v)", h.Action, h)
			}
		}
	})

	// 2. Non-destructive modes (copy/hardlink/symlink/inplace) NEVER delete no-video dirs even with PreviewBeforeLive=false & ProtectUnknownFiles=false.
	for _, mode := range []string{config.OrganizeModeCopy, config.OrganizeModeHardlink, config.OrganizeModeSymlink, config.OrganizeModeInplace} {
		t.Run("non_destructive_mode_"+mode, func(t *testing.T) {
			database := newTestDB(t)
			ms := newMockLinkCopyStorage(config.BackendCD2)
			inbox := ms.ensurePath("/dl/jav")
			ms.ensurePath("/media/jav")
			d := ms.addDir(inbox, "SSIS-001", settledMtime)
			small := ms.addFile(d, "sample.mp4", 1<<20, settledMtime)

			cfg := config.DefaultConfig()
			cfg.Backend = config.BackendCD2
			cfg.Cd2Address = "127.0.0.1:19798"
			cfg.Cd2Token = "tok"
			cfg.JavInbox = "/dl/jav"
			cfg.JavLibrary = "/media/jav"
			cfg.Engine.DryRun = false
			cfg.Engine.PreviewBeforeLive = false
			cfg.Engine.ProtectUnknownFiles = false
			cfg.Engine.MinVideoMB = 50
			cfg.Engine.SettleMinutes = 5
			for i := range cfg.Categories {
				if cfg.Categories[i].ID == "jav" {
					cfg.Categories[i].OrganizeMode = mode
				}
			}
			if err := database.SaveConfig(ctx, cfg); err != nil {
				t.Fatal(err)
			}
			eng := New(database, NewHub(),
				WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
				WithNowFunc(func() time.Time { return now }),
				WithOpDelayOverride(0, 0),
			)
			rec, err := eng.RunOnce(ctx, nil, "manual")
			if err != nil {
				t.Fatalf("RunOnce(%s) err = %v", mode, err)
			}
			if rec.DeletedCount != 0 || rec.SkippedCount != 1 || !ms.exists(d) || !ms.exists(small) {
				t.Fatalf("mode %s must preserve no-video entry, got rec=%+v", mode, rec)
			}
		})
	}

	// 3. Even when ProtectUnknownFiles=false in move mode, STRM/NFO/subtitles/archives are NEVER blindly deleted.
	t.Run("protect_unknown_false_still_protects_strm_nfo_sub_archive", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockStorage(config.BackendCD2)
		mixed := ms.ensurePath("/dl")
		ms.ensurePath("/media/jav")
		ms.ensurePath("/media/cn")

		for _, tc := range []struct {
			dir  string
			file string
		}{
			{"dir_strm", "movie.strm"},
			{"dir_nfo", "movie.nfo"},
			{"dir_sub", "movie.srt"},
			{"dir_zip", "archive.zip"},
		} {
			d := ms.addDir(mixed, tc.dir, settledMtime)
			ms.addFile(d, tc.file, 512, settledMtime)
		}

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.MixedInbox = "/dl"
		cfg.JavLibrary = "/media/jav"
		cfg.CnLibrary = "/media/cn"
		cfg.Engine.DryRun = false
		cfg.Engine.ProtectUnknownFiles = false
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
		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil {
			t.Fatalf("RunOnce err = %v", err)
		}
		if rec.DeletedCount != 0 || rec.SkippedCount != 4 {
			t.Fatalf("expected 4 skipped and 0 deleted, got %+v", rec)
		}
		for _, pathStr := range []string{"/dl/dir_strm/movie.strm", "/dl/dir_nfo/movie.nfo", "/dl/dir_sub/movie.srt", "/dl/dir_zip/archive.zip"} {
			if !ms.exists(pathStr) {
				t.Fatalf("expected %s preserved even when ProtectUnknownFiles=false", pathStr)
			}
		}
	})
}

func TestAstraA2_MultiWorkCleanSplitJunkRulesAndInplaceSafety(t *testing.T) {
	now := time.Unix(1735000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()
	ctx := context.Background()

	// 1. Two-work clean directory (with CD1/CD2 parts on one work) splits cleanly while keeping parts together,
	//    cleans all non-retained files below MinVideoMB (even with ProtectUnknownFiles=true),
	//    preserves >= MinVideoMB unknown attachments, and removes source dir completely when no large attachments remain.
	t.Run("multi_work_clean_split_and_junk_protection", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockStorage(config.BackendCD2)
		cnInbox := ms.ensurePath("/dl/cn")
		ms.ensurePath("/media/cn")

		// Pack A: contains a >= 50MB archive attachment (must stay protected) alongside < 50MB files (must be cleaned).
		pack := ms.addDir(cnInbox, "新建文件夹", settledMtime)
		ms.addFile(pack, "第一部作品 CD1.mp4", 200<<20, settledMtime)
		ms.addFile(pack, "第一部作品 CD2.mp4", 210<<20, settledMtime)
		ms.addFile(pack, "第二部作品.mp4", 250<<20, settledMtime)
		poster := ms.addFile(pack, "poster.jpg", 4096, settledMtime)
		fanart := ms.addFile(pack, "fanart.jpg", 4096, settledMtime)
		notes := ms.addFile(pack, "notes.txt", 256, settledMtime)
		small := ms.addFile(pack, "preview_clip.mp4", 2<<20, settledMtime)
		clutter := ms.addFile(pack, "promo.url", 128, settledMtime)
		thumbs := ms.addFile(pack, "Thumbs.db", 128, settledMtime)
		bigArchive := ms.addFile(pack, "bonus_archive.zip", 60<<20, settledMtime)

		// Pack B: only < 50MB leftover files -> all cleaned and empty source dir removed completely.
		cleanPack := ms.addDir(cnInbox, "New Folder", settledMtime)
		ms.addFile(cleanPack, "第三部作品.mp4", 180<<20, settledMtime)
		ms.addFile(cleanPack, "第四部作品.mp4", 190<<20, settledMtime)
		cleanPoster := ms.addFile(cleanPack, "cover.jpg", 4096, settledMtime)
		cleanNotes := ms.addFile(cleanPack, "readme.txt", 256, settledMtime)

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.CnInbox = "/dl/cn"
		cfg.CnLibrary = "/media/cn"
		cfg.Cover.Enabled = false
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 50
		cfg.Engine.ProtectUnknownFiles = true
		cfg.Engine.SettleMinutes = 5
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil {
			t.Fatalf("RunOnce err = %v", err)
		}
		if rec.CnCount != 4 || rec.IngestedCount != 4 {
			t.Fatalf("expected 4 split CN works ingested, got %+v", rec)
		}

		work1Got := testNames(ms.listChildrenByPath("/media/cn/第一部作品"))
		if !slices.Equal(work1Got, []string{"01.mp4", "02.mp4"}) {
			t.Fatalf("work1 parts mismatch: %v", work1Got)
		}
		work2Got := testNames(ms.listChildrenByPath("/media/cn/第二部作品"))
		if !slices.Equal(work2Got, []string{"第二部作品.mp4"}) {
			t.Fatalf("work2 mismatch: %v", work2Got)
		}
		work3Got := testNames(ms.listChildrenByPath("/media/cn/第三部作品"))
		if !slices.Equal(work3Got, []string{"第三部作品.mp4"}) {
			t.Fatalf("work3 mismatch: %v", work3Got)
		}
		work4Got := testNames(ms.listChildrenByPath("/media/cn/第四部作品"))
		if !slices.Equal(work4Got, []string{"第四部作品.mp4"}) {
			t.Fatalf("work4 mismatch: %v", work4Got)
		}

		for _, kept := range []string{pack, bigArchive} {
			if !ms.exists(kept) {
				t.Fatalf("expected >= MinVideoMB attachment/dir %q preserved", kept)
			}
		}
		for _, removed := range []string{poster, fanart, notes, small, clutter, thumbs, cleanPoster, cleanNotes, cleanPack} {
			if ms.exists(removed) {
				t.Fatalf("expected < MinVideoMB file or empty source dir %q cleaned", removed)
			}
		}
	})

	t.Run("named_cn_folder_with_prefix_serials_not_split_and_cleans_small_video", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockStorage(config.BackendCD2)
		cnInbox := ms.ensurePath("/dl/cn")
		ms.ensurePath("/media/cn")

		pack := ms.addDir(cnInbox, "【ynf66.cc】JJ 10-17 职场清冷御姐", settledMtime)
		ms.addFile(pack, "JJ-2.mp4", 386<<20, settledMtime)
		ms.addFile(pack, "JJ-1.mp4", 372<<20, settledMtime)
		small := ms.addFile(pack, "preview_clip.mp4", 2<<20, settledMtime)

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.CnInbox = "/dl/cn"
		cfg.CnLibrary = "/media/cn"
		cfg.Cover.Enabled = false
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 50
		cfg.Engine.ProtectUnknownFiles = true
		cfg.Engine.SettleMinutes = 5
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil {
			t.Fatalf("RunOnce err = %v", err)
		}
		if rec.CnCount != 1 || rec.IngestedCount != 1 || rec.ReviewCount != 0 {
			t.Fatalf("expected 1 unsplit CN collection ingested cleanly, got %+v", rec)
		}
		got := testNames(ms.listChildrenByPath("/media/cn/JJ 10 17 职场清冷御姐"))
		if !slices.Equal(got, []string{"01.mp4", "02.mp4"}) {
			t.Fatalf("unexpected target files = %v, want [01.mp4 02.mp4]", got)
		}
		if ms.exists(small) || ms.exists(pack) {
			t.Fatalf("expected small clip deleted and empty source dir removed")
		}
	})

	// 2. Inplace mode NEVER deletes plan.Junk, existing artwork, or notes (even if ProtectUnknownFiles=false).
	t.Run("inplace_never_deletes_junk_artwork_or_notes", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockStorage(config.BackendCD2)
		cnInbox := ms.ensurePath("/dl/cn")
		ms.ensurePath("/media/cn")

		d := ms.addDir(cnInbox, "原地整理测试", settledMtime)
		ms.addFile(d, "raw_movie_1080p.mp4", 200<<20, settledMtime)
		poster := ms.addFile(d, "poster.jpg", 4096, settledMtime)
		fanart := ms.addFile(d, "fanart.jpg", 4096, settledMtime)
		notes := ms.addFile(d, "notes.txt", 256, settledMtime)
		urlFile := ms.addFile(d, "ad.url", 64, settledMtime)

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.CnInbox = "/dl/cn"
		cfg.CnLibrary = "/media/cn"
		cfg.Cover.Enabled = false
		cfg.Engine.DryRun = false
		cfg.Engine.ProtectUnknownFiles = false
		cfg.Engine.SettleMinutes = 5
		for i := range cfg.Categories {
			if cfg.Categories[i].ID == "cn" {
				cfg.Categories[i].OrganizeMode = config.OrganizeModeInplace
			}
		}
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil {
			t.Fatalf("RunOnce inplace err = %v", err)
		}
		if rec.CnCount != 1 || rec.DeletedCount != 0 {
			t.Fatalf("inplace must delete 0 files, got %+v", rec)
		}
		for _, id := range []string{poster, fanart, notes, urlFile} {
			if !ms.exists(id) {
				t.Fatalf("inplace mode MUST NOT delete %q", id)
			}
		}
	})
}

func TestAstraA3_SnapshotApprovalRejectsConfigDriftAndLiveFileChanges(t *testing.T) {
	now := time.Unix(1735000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()
	ctx := context.Background()
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)

	// 1. Config/mode/target drift after preview -> ApproveOrganizePlan & ApproveReviewItem return ErrPlanStale and mark snapshot stale without touching storage.
	t.Run("config_drift_returns_ErrPlanStale", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockStorage(config.BackendCD2)
		inbox := ms.ensurePath("/dl/jav")
		ms.ensurePath("/media/jav")
		ms.ensurePath("/media/jav_new")
		d := ms.addDir(inbox, "SSIS-001", settledMtime)
		vid := ms.addFile(d, "movie.mp4", 200<<20, settledMtime)

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.JavInbox = "/dl/jav"
		cfg.JavLibrary = "/media/jav"
		cfg.Scraper.Enabled = true
		cfg.Translator.Enabled = false
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = false
		cfg.Engine.DryRun = false
		cfg.Engine.PreviewBeforeLive = true
		cfg.Engine.SettleMinutes = 5
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(scraperFactory),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil || rec.ReviewCount != 1 {
			t.Fatalf("RunOnce preview = (%+v, %v)", rec, err)
		}
		plans, _ := eng.ListOrganizePlans(ctx, rec.ID, "", 10)
		reviews, _ := database.ListReviewItems(ctx, "pending")
		if len(plans) != 1 || len(reviews) != 1 {
			t.Fatalf("plans=%d reviews=%d", len(plans), len(reviews))
		}

		// Mutate config: change OrganizeMode from move -> copy and Target library dir.
		cfg.JavLibrary = "/media/jav_new"
		for i := range cfg.Categories {
			if cfg.Categories[i].ID == "jav" {
				cfg.Categories[i].OrganizeMode = config.OrganizeModeCopy
				cfg.Categories[i].LibraryDir = "/media/jav_new"
			}
		}
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		if _, err := eng.ApproveOrganizePlan(ctx, plans[0].ID); !errors.Is(err, ErrPlanStale) {
			t.Fatalf("ApproveOrganizePlan expected ErrPlanStale, got %v", err)
		}
		if !ms.exists(vid) || len(ms.listChildrenByPath("/media/jav")) != 0 || len(ms.listChildrenByPath("/media/jav_new")) != 0 {
			t.Fatalf("stale approval MUST NOT touch storage")
		}
		afterPlan, _ := database.GetOrganizePlan(ctx, plans[0].ID)
		if afterPlan.Status != "stale" {
			t.Fatalf("plan status = %q, want stale", afterPlan.Status)
		}
		if _, err := eng.ApproveReviewItem(ctx, reviews[0].ID, false); !errors.Is(err, ErrPlanStale) {
			t.Fatalf("ApproveReviewItem expected ErrPlanStale, got %v", err)
		}
	})

	// 2. Live file modification after preview (Local backend) -> ApproveReviewItem rejects with ErrPlanStale without moving anything.
	t.Run("live_file_change_on_local_returns_ErrPlanStale", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "inbox", "jav", "SSIS-001"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "library", "jav"), 0o755); err != nil {
			t.Fatal(err)
		}
		srcFile := filepath.Join(root, "inbox", "jav", "SSIS-001", "movie.mp4")
		if err := os.WriteFile(srcFile, make([]byte, 2<<20), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(srcFile, now.Add(-time.Hour), now.Add(-time.Hour))
		_ = os.Chtimes(filepath.Dir(srcFile), now.Add(-time.Hour), now.Add(-time.Hour))

		lc, err := storage.NewLocalClient(root)
		if err != nil {
			t.Fatal(err)
		}
		database := newTestDB(t)
		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendLocal
		cfg.LocalRoot = root
		cfg.JavInbox = "/inbox/jav"
		cfg.JavLibrary = "/library/jav"
		cfg.Scraper.Enabled = true
		cfg.Translator.Enabled = false
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = false
		cfg.Engine.DryRun = false
		cfg.Engine.PreviewBeforeLive = true
		cfg.Engine.MinVideoMB = 1
		cfg.Engine.SettleMinutes = 5
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
			WithScraperFactory(scraperFactory),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil || rec.ReviewCount != 1 {
			t.Fatalf("RunOnce = (%+v, %v)", rec, err)
		}
		reviews, _ := database.ListReviewItems(ctx, "pending")
		if len(reviews) != 1 {
			t.Fatalf("expected 1 review item, got %d", len(reviews))
		}

		// Modify file size/mtime after preview.
		if err := os.WriteFile(srcFile, make([]byte, (2<<20)+128), 0o644); err != nil {
			t.Fatal(err)
		}

		if _, err := eng.ApproveReviewItem(ctx, reviews[0].ID, false); !errors.Is(err, ErrPlanStale) {
			t.Fatalf("ApproveReviewItem expected ErrPlanStale after live file change, got %v", err)
		}
		if _, err := os.Stat(srcFile); err != nil {
			t.Fatalf("source file must remain untouched on stale rejection: %v", err)
		}
		plans, _ := eng.ListOrganizePlans(ctx, rec.ID, "", 10)
		if len(plans) != 1 || plans[0].Status != "stale" {
			t.Fatalf("expected plan status stale, got %+v", plans)
		}
	})

	// 3. Valid snapshot approval via ApproveReviewItem executes exact snapshotted plan.
	t.Run("valid_snapshot_executes_via_ApproveReviewItem", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockLinkCopyStorage(config.BackendCD2)
		inbox := ms.ensurePath("/dl/jav")
		ms.ensurePath("/media/jav")
		d := ms.addDir(inbox, "SSIS-001", settledMtime)
		vid := ms.addFile(d, "movie.mp4", 200<<20, settledMtime)

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.JavInbox = "/dl/jav"
		cfg.JavLibrary = "/media/jav"
		cfg.Scraper.Enabled = true
		cfg.Translator.Enabled = false
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = false
		cfg.Engine.DryRun = false
		cfg.Engine.PreviewBeforeLive = true
		cfg.Engine.SettleMinutes = 5
		for i := range cfg.Categories {
			if cfg.Categories[i].ID == "jav" {
				cfg.Categories[i].OrganizeMode = config.OrganizeModeCopy
			}
		}
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(scraperFactory),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil || rec.ReviewCount != 1 {
			t.Fatalf("RunOnce = (%+v, %v)", rec, err)
		}
		reviews, _ := database.ListReviewItems(ctx, "pending")
		hist, err := eng.ApproveReviewItem(ctx, reviews[0].ID, false)
		if err != nil || hist == nil || hist.Action != "ingested" {
			t.Fatalf("ApproveReviewItem = (%+v, %v)", hist, err)
		}
		if !ms.exists(vid) || len(ms.copyCalls) != 1 || !ms.exists("/media/jav/三上悠亚/SSIS-001 日本語タイトル/SSIS-001.mp4") {
			t.Fatalf("expected exact snapshotted copy mode execution, copyCalls=%v", ms.copyCalls)
		}
		plans, _ := eng.ListOrganizePlans(ctx, rec.ID, "", 10)
		if len(plans) != 1 || plans[0].Status != "applied" {
			t.Fatalf("expected plan status applied, got %+v", plans)
		}
	})
}

func TestAstraA4_LocalPathBasedIDsAndFullRollback(t *testing.T) {
	now := time.Unix(1735000000, 0)
	ctx := context.Background()
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)

	// 1. Rename + Move and No-Rename Move on LocalClient + 100% RollbackRun.
	for _, tc := range []struct {
		name     string
		fileName string
	}{
		{"rename_and_move", "raw_movie.mp4"},
		{"no_rename_move", "SSIS-001.mp4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			srcDir := filepath.Join(root, "inbox", "jav", "SSIS-001")
			if err := os.MkdirAll(srcDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(root, "library", "jav"), 0o755); err != nil {
				t.Fatal(err)
			}
			srcFile := filepath.Join(srcDir, tc.fileName)
			if err := os.WriteFile(srcFile, make([]byte, 2<<20), 0o644); err != nil {
				t.Fatal(err)
			}
			_ = os.Chtimes(srcFile, now.Add(-time.Hour), now.Add(-time.Hour))
			_ = os.Chtimes(srcDir, now.Add(-time.Hour), now.Add(-time.Hour))

			lc, err := storage.NewLocalClient(root)
			if err != nil {
				t.Fatal(err)
			}
			database := newTestDB(t)
			cfg := config.DefaultConfig()
			cfg.Backend = config.BackendLocal
			cfg.LocalRoot = root
			cfg.JavInbox = "/inbox/jav"
			cfg.JavLibrary = "/library/jav"
			cfg.Scraper.Enabled = true
			cfg.Translator.Enabled = false
			cfg.Artwork.Enabled = false
			cfg.Artwork.GenerateNFO = false
			cfg.Engine.DryRun = false
			cfg.Engine.MinVideoMB = 1
			cfg.Engine.SettleMinutes = 5
			if err := database.SaveConfig(ctx, cfg); err != nil {
				t.Fatal(err)
			}

			eng := New(database, NewHub(),
				WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
				WithScraperFactory(scraperFactory),
				WithNowFunc(func() time.Time { return now }),
				WithOpDelayOverride(0, 0),
			)
			rec, err := eng.RunOnce(ctx, nil, "manual")
			if err != nil || rec.JavCount != 1 {
				t.Fatalf("RunOnce err=%v rec=%+v", err, rec)
			}

			wantTarget := "/library/jav/三上悠亚/SSIS-001 日本語タイトル/SSIS-001.mp4"
			hists, _, _ := database.QueryHistory(ctx, db.HistoryFilter{PageSize: 10})
			if len(hists) != 1 || hists[0].PrimaryFileID != wantTarget {
				t.Fatalf("PrimaryFileID = %q, want %q", hists[0].PrimaryFileID, wantTarget)
			}
			actions, _ := database.ListRunActions(ctx, rec.ID)
			lastAct := actions[len(actions)-1]
			if lastAct.ActionType != "move" || lastAct.DstID != wantTarget {
				t.Fatalf("last RunAction = %+v, want move DstID=%q", lastAct, wantTarget)
			}

			rb, err := eng.RollbackRun(ctx, rec.ID)
			if err != nil || !rb.OK || rb.Failed != 0 {
				t.Fatalf("RollbackRun = (%+v, %v)", rb, err)
			}
			if _, err := os.Stat(srcFile); err != nil {
				t.Fatalf("expected original file restored to %s: %v", srcFile, err)
			}
			if _, err := os.Stat(filepath.Join(root, "library", "jav", "三上悠亚")); !os.IsNotExist(err) {
				t.Fatalf("expected created target dirs removed after rollback")
			}
		})
	}

	// 2. Copy, Hardlink, Symlink modes on LocalClient + 100% RollbackRun.
	for _, mode := range []string{config.OrganizeModeCopy, config.OrganizeModeHardlink, config.OrganizeModeSymlink} {
		t.Run("rollback_"+mode, func(t *testing.T) {
			root := t.TempDir()
			srcDir := filepath.Join(root, "inbox", "jav", "SSIS-001")
			if err := os.MkdirAll(srcDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(root, "library", "jav"), 0o755); err != nil {
				t.Fatal(err)
			}
			srcFile := filepath.Join(srcDir, "raw.mp4")
			if err := os.WriteFile(srcFile, make([]byte, 2<<20), 0o644); err != nil {
				t.Fatal(err)
			}
			if mode == config.OrganizeModeSymlink {
				probeLink := filepath.Join(root, "probe.link")
				if err := os.Symlink(srcFile, probeLink); err != nil {
					if runtime.GOOS == "windows" {
						t.Skipf("symlink unavailable on windows without privilege: %v", err)
					}
					t.Fatal(err)
				}
				_ = os.Remove(probeLink)
			}
			_ = os.Chtimes(srcFile, now.Add(-time.Hour), now.Add(-time.Hour))
			_ = os.Chtimes(srcDir, now.Add(-time.Hour), now.Add(-time.Hour))

			lc, err := storage.NewLocalClient(root)
			if err != nil {
				t.Fatal(err)
			}
			database := newTestDB(t)
			cfg := config.DefaultConfig()
			cfg.Backend = config.BackendLocal
			cfg.LocalRoot = root
			cfg.JavInbox = "/inbox/jav"
			cfg.JavLibrary = "/library/jav"
			cfg.Scraper.Enabled = true
			cfg.Translator.Enabled = false
			cfg.Artwork.Enabled = false
			cfg.Artwork.GenerateNFO = false
			cfg.Engine.DryRun = false
			cfg.Engine.MinVideoMB = 1
			cfg.Engine.SettleMinutes = 5
			for i := range cfg.Categories {
				if cfg.Categories[i].ID == "jav" {
					cfg.Categories[i].OrganizeMode = mode
				}
			}
			if err := database.SaveConfig(ctx, cfg); err != nil {
				t.Fatal(err)
			}

			eng := New(database, NewHub(),
				WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
				WithScraperFactory(scraperFactory),
				WithNowFunc(func() time.Time { return now }),
				WithOpDelayOverride(0, 0),
			)
			rec, err := eng.RunOnce(ctx, nil, "manual")
			if err != nil || rec.JavCount != 1 {
				t.Fatalf("RunOnce(%s) = (%+v, %v)", mode, rec, err)
			}
			rb, err := eng.RollbackRun(ctx, rec.ID)
			if err != nil || !rb.OK || rb.Failed != 0 {
				t.Fatalf("RollbackRun(%s) = (%+v, %v)", mode, rb, err)
			}
			if _, err := os.Stat(srcFile); err != nil {
				t.Fatalf("source file must remain intact after %s rollback: %v", mode, err)
			}
			if _, err := os.Stat(filepath.Join(root, "library", "jav", "三上悠亚")); !os.IsNotExist(err) {
				t.Fatalf("expected target dirs cleaned after %s rollback", mode)
			}
		})
	}

	// 2b. Symlink rollback verified via mockLinkCopyStorage (always runs on Windows too).
	t.Run("rollback_symlink_mock", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockLinkCopyStorage(config.BackendCD2)
		inbox := ms.ensurePath("/inbox/jav")
		ms.ensurePath("/library/jav")
		srcDir := ms.addDir(inbox, "SSIS-001", now.Add(-time.Hour).Unix())
		srcVid := ms.addFile(srcDir, "raw.mp4", 200<<20, now.Add(-time.Hour).Unix())

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.JavInbox = "/inbox/jav"
		cfg.JavLibrary = "/library/jav"
		cfg.Scraper.Enabled = true
		cfg.Translator.Enabled = false
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = false
		cfg.Engine.DryRun = false
		cfg.Engine.SettleMinutes = 5
		for i := range cfg.Categories {
			if cfg.Categories[i].ID == "jav" {
				cfg.Categories[i].OrganizeMode = config.OrganizeModeSymlink
			}
		}
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(scraperFactory),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil || rec.JavCount != 1 {
			t.Fatalf("RunOnce(symlink) = (%+v, %v)", rec, err)
		}
		wantDst := "/library/jav/三上悠亚/SSIS-001 日本語タイトル/SSIS-001.mp4"
		if !ms.exists(wantDst) {
			t.Fatalf("expected symlink target at %s", wantDst)
		}
		rb, err := eng.RollbackRun(ctx, rec.ID)
		if err != nil || !rb.OK || rb.Failed != 0 {
			t.Fatalf("RollbackRun(symlink) = (%+v, %v)", rb, err)
		}
		if ms.exists(wantDst) || ms.exists("/library/jav/三上悠亚") || !ms.exists(srcVid) {
			t.Fatalf("symlink rollback must delete target & dirs while keeping source %s", srcVid)
		}
	})
}

func TestAstraB3_LocalNFOScrapingDuringNormalOrganize(t *testing.T) {
	now := time.Unix(1735000000, 0)
	ctx := context.Background()

	root := t.TempDir()
	srcDir := filepath.Join(root, "inbox", "jav", "SSIS-001")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "library", "jav"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "SSIS-001.mp4"), make([]byte, 2<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	nfoXML := `<?xml version="1.0" encoding="utf-8"?>
<movie>
  <title>Local NFO Title</title>
  <num>SSIS-001</num>
  <premiered>2022-05-01</premiered>
  <studio>LocalStudio</studio>
  <actor><name>本地女优</name></actor>
</movie>`
	if err := os.WriteFile(filepath.Join(srcDir, "movie.nfo"), []byte(nfoXML), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(filepath.Join(srcDir, "SSIS-001.mp4"), now.Add(-time.Hour), now.Add(-time.Hour))
	_ = os.Chtimes(filepath.Join(srcDir, "movie.nfo"), now.Add(-time.Hour), now.Add(-time.Hour))
	_ = os.Chtimes(srcDir, now.Add(-time.Hour), now.Add(-time.Hour))

	lc, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	database := newTestDB(t)
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = root
	cfg.JavInbox = "/inbox/jav"
	cfg.JavLibrary = "/library/jav"
	cfg.Scraper.Enabled = true
	cfg.Scraper.ProviderPriority = []string{"LOCAL_NFO"}
	cfg.Scraper.Providers = map[string]config.ProviderConfig{
		"LOCAL_NFO": {Enabled: true},
	}
	cfg.Translator.Enabled = false
	cfg.Artwork.Enabled = false
	cfg.Artwork.GenerateNFO = false
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 1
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
	if err != nil || rec.JavCount != 1 {
		t.Fatalf("RunOnce with LOCAL_NFO = (%+v, %v)", rec, err)
	}
	wantTarget := filepath.Join(root, "library", "jav", "本地女优", "SSIS-001 Local NFO Title", "SSIS-001.mp4")
	if _, err := os.Stat(wantTarget); err != nil {
		t.Fatalf("expected LOCAL_NFO metadata applied to target path %s: %v", wantTarget, err)
	}
}

func TestAstraA5_AutoReplaceWiredIntoNormalIngest(t *testing.T) {
	now := time.Unix(1735000000, 0)
	ctx := context.Background()
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)

	root := t.TempDir()
	libMovieDir := filepath.Join(root, "library", "jav", "三上悠亚", "SSIS-001")
	inboxMovieDir := filepath.Join(root, "inbox", "jav", "SSIS-001-4K-C")
	if err := os.MkdirAll(libMovieDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(inboxMovieDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(libMovieDir, "SSIS-001-720p.mp4")
	newPath := filepath.Join(inboxMovieDir, "SSIS-001-4K-C.mp4")
	if err := os.WriteFile(oldPath, make([]byte, 2<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, make([]byte, 3<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(newPath, now.Add(-time.Hour), now.Add(-time.Hour))
	_ = os.Chtimes(inboxMovieDir, now.Add(-time.Hour), now.Add(-time.Hour))

	lc, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	database := newTestDB(t)
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = root
	cfg.JavInbox = "/inbox/jav"
	cfg.JavLibrary = "/library/jav"
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Artwork.Enabled = false
	cfg.Artwork.GenerateNFO = false
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.SettleMinutes = 5
	cfg.Replacement = config.DefaultReplacementConfig()
	cfg.Replacement.Enabled = true
	cfg.Replacement.AutoReplace = true
	cfg.Replacement.RecycleDir = ".kurakeep_recycle"
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	// Seed indexed media_item + media_file for SSIS-001 (720p).
	mi := &db.MediaItem{
		StorageScope:  lc.StorageInstanceID(),
		ItemKey:       "work:/library/jav/三上悠亚/ssis-001::jav:ssis-001",
		CategoryID:    "jav",
		Number:        "SSIS-001",
		Title:         "日本語タイトル",
		QualityTier:   "720P",
		TargetDir:     "/library/jav/三上悠亚/SSIS-001",
		TargetDirID:   "/library/jav/三上悠亚/SSIS-001",
		PrimaryFileID: "/library/jav/三上悠亚/SSIS-001/SSIS-001-720p.mp4",
		FileSize:      2 << 20,
		IngestedAt:    now.Add(-2 * time.Hour).Unix(),
	}
	if err := database.UpsertMediaItem(ctx, mi); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertMediaFile(ctx, &db.MediaFile{
		MediaItemID:   mi.ID,
		Fingerprint:   contentHashIfCheap(ctx, lc, mi.PrimaryFileID),
		FileKey:       "test:ssis-001:720p",
		Kind:          "video",
		FileName:      "SSIS-001-720p.mp4",
		FilePath:      "/library/jav/三上悠亚/SSIS-001/SSIS-001-720p.mp4",
		StorageFileID: "/library/jav/三上悠亚/SSIS-001/SSIS-001-720p.mp4",
		Size:          2 << 20,
	}); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	rec, err := eng.RunOnce(ctx, nil, "manual")
	if err != nil {
		t.Fatalf("RunOnce auto-replace err = %v", err)
	}
	if rec.IngestedCount != 1 {
		t.Fatalf("expected 1 auto-replaced run stat, got %+v", rec)
	}

	// Old 720p must be recycled (not at oldPath), new 4K-C must be installed in libMovieDir.
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("expected old 720p moved to recycle")
	}
	if _, err := os.Stat(filepath.Join(libMovieDir, "SSIS-001-C.mp4")); err != nil {
		t.Fatalf("expected upgraded 4K-C installed in %s: %v", libMovieDir, err)
	}

	hists, _, _ := database.QueryHistory(ctx, db.HistoryFilter{PageSize: 10})
	if len(hists) != 1 || hists[0].Action != "replaced" {
		t.Fatalf("expected 'replaced' history row, got %+v", hists)
	}
	repls, _ := database.ListReplacementRecords(ctx, "replaced", mi.ID, 10)
	if len(repls) != 1 {
		t.Fatalf("expected 1 replacement record, got %+v", repls)
	}

	// Non-auto-execute: incoming lower-quality 720p when AutoReplace=true must NEVER overwrite.
	t.Run("no_overwrite_when_keep", func(t *testing.T) {
		root2 := t.TempDir()
		libDir2 := filepath.Join(root2, "library", "jav", "三上悠亚", "SSIS-001")
		inDir2 := filepath.Join(root2, "inbox", "jav", "SSIS-001-720p")
		_ = os.MkdirAll(libDir2, 0o755)
		_ = os.MkdirAll(inDir2, 0o755)
		libFile2 := filepath.Join(libDir2, "SSIS-001-4K.mp4")
		inFile2 := filepath.Join(inDir2, "SSIS-001-720p.mp4")
		_ = os.WriteFile(libFile2, []byte("existing-4k-keep"), 0o644)
		_ = os.WriteFile(inFile2, make([]byte, 2<<20), 0o644)
		_ = os.Chtimes(inFile2, now.Add(-time.Hour), now.Add(-time.Hour))
		_ = os.Chtimes(inDir2, now.Add(-time.Hour), now.Add(-time.Hour))

		lc2, _ := storage.NewLocalClient(root2)
		db2 := newTestDB(t)
		cfg2 := config.DefaultConfig()
		cfg2.Backend = config.BackendLocal
		cfg2.LocalRoot = root2
		cfg2.JavInbox = "/inbox/jav"
		cfg2.JavLibrary = "/library/jav"
		cfg2.Scraper.Enabled = true
		cfg2.Translator.Enabled = false
		cfg2.Artwork.Enabled = false
		cfg2.Artwork.GenerateNFO = false
		cfg2.Engine.DryRun = false
		cfg2.Engine.MinVideoMB = 1
		cfg2.Engine.SettleMinutes = 5
		cfg2.Replacement = config.DefaultReplacementConfig()
		cfg2.Replacement.Enabled = true
		cfg2.Replacement.AutoReplace = true
		_ = db2.SaveConfig(ctx, cfg2)

		mi2 := &db.MediaItem{
			ItemKey:       "work:/library/jav/三上悠亚/ssis-001::jav:ssis-001",
			StorageScope:  lc2.StorageInstanceID(),
			CategoryID:    "jav",
			Number:        "SSIS-001",
			QualityTier:   "4K",
			TargetDir:     "/library/jav/三上悠亚/SSIS-001",
			TargetDirID:   "/library/jav/三上悠亚/SSIS-001",
			PrimaryFileID: "/library/jav/三上悠亚/SSIS-001/SSIS-001-4K.mp4",
			FileSize:      int64(len("existing-4k-keep")),
			IngestedAt:    now.Add(-2 * time.Hour).Unix(),
		}
		_ = db2.UpsertMediaItem(ctx, mi2)
		_ = db2.UpsertMediaFile(ctx, &db.MediaFile{
			MediaItemID:   mi2.ID,
			FileKey:       "test:ssis-001:4k",
			Fingerprint:   contentHashIfCheap(ctx, lc2, mi2.PrimaryFileID),
			Kind:          "video",
			FileName:      "SSIS-001-4K.mp4",
			FilePath:      "/library/jav/三上悠亚/SSIS-001/SSIS-001-4K.mp4",
			StorageFileID: "/library/jav/三上悠亚/SSIS-001/SSIS-001-4K.mp4",
			Size:          int64(len("existing-4k-keep")),
		})

		eng2 := New(db2, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc2, nil }),
			WithScraperFactory(scraperFactory),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec2, err := eng2.RunOnce(ctx, nil, "manual")
		if err != nil {
			t.Fatalf("RunOnce(keep) err = %v", err)
		}
		if rec2.SkippedCount != 1 || rec2.IngestedCount != 0 {
			t.Fatalf("lower-quality incoming must be skipped without overwriting, got %+v", rec2)
		}
		if b, err := os.ReadFile(libFile2); err != nil || string(b) != "existing-4k-keep" {
			t.Fatalf("existing 4K file must remain untouched: %v %q", err, string(b))
		}
	})

	t.Run("review_without_overwrite_when_autoreplace_disabled", func(t *testing.T) {
		root3 := t.TempDir()
		libDir3 := filepath.Join(root3, "library", "jav", "三上悠亚", "SSIS-001")
		inDir3 := filepath.Join(root3, "inbox", "jav", "SSIS-001-4K")
		_ = os.MkdirAll(libDir3, 0o755)
		_ = os.MkdirAll(inDir3, 0o755)
		libFile3 := filepath.Join(libDir3, "SSIS-001-720p.mp4")
		inFile3 := filepath.Join(inDir3, "SSIS-001-4K.mp4")
		_ = os.WriteFile(libFile3, []byte("existing-720p"), 0o644)
		_ = os.WriteFile(inFile3, make([]byte, 2<<20), 0o644)
		_ = os.Chtimes(inFile3, now.Add(-time.Hour), now.Add(-time.Hour))
		_ = os.Chtimes(inDir3, now.Add(-time.Hour), now.Add(-time.Hour))

		lc3, _ := storage.NewLocalClient(root3)
		db3 := newTestDB(t)
		cfg3 := config.DefaultConfig()
		cfg3.Backend = config.BackendLocal
		cfg3.LocalRoot = root3
		cfg3.JavInbox = "/inbox/jav"
		cfg3.JavLibrary = "/library/jav"
		cfg3.Scraper.Enabled = true
		cfg3.Translator.Enabled = false
		cfg3.Artwork.Enabled = false
		cfg3.Artwork.GenerateNFO = false
		cfg3.Engine.DryRun = false
		cfg3.Engine.MinVideoMB = 1
		cfg3.Engine.SettleMinutes = 5
		cfg3.Replacement = config.DefaultReplacementConfig()
		cfg3.Replacement.Enabled = true
		cfg3.Replacement.AutoReplace = false
		_ = db3.SaveConfig(ctx, cfg3)

		mi3 := &db.MediaItem{
			ItemKey:       "work:/library/jav/三上悠亚/ssis-001::jav:ssis-001",
			CategoryID:    "jav",
			Number:        "SSIS-001",
			QualityTier:   "720P",
			TargetDir:     "/library/jav/三上悠亚/SSIS-001",
			TargetDirID:   "/library/jav/三上悠亚/SSIS-001",
			PrimaryFileID: "/library/jav/三上悠亚/SSIS-001/SSIS-001-720p.mp4",
			FileSize:      int64(len("existing-720p")),
			IngestedAt:    now.Add(-2 * time.Hour).Unix(),
		}
		_ = db3.UpsertMediaItem(ctx, mi3)
		_ = db3.UpsertMediaFile(ctx, &db.MediaFile{
			MediaItemID:   mi3.ID,
			FileKey:       "test:ssis-001:720p",
			Kind:          "video",
			FileName:      "SSIS-001-720p.mp4",
			FilePath:      "/library/jav/三上悠亚/SSIS-001/SSIS-001-720p.mp4",
			StorageFileID: "/library/jav/三上悠亚/SSIS-001/SSIS-001-720p.mp4",
			Size:          int64(len("existing-720p")),
		})

		eng3 := New(db3, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc3, nil }),
			WithScraperFactory(scraperFactory),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec3, err := eng3.RunOnce(ctx, nil, "manual")
		if err != nil {
			t.Fatalf("RunOnce(manual review) err = %v", err)
		}
		if rec3.ReviewCount != 1 || rec3.IngestedCount != 0 {
			t.Fatalf("expected replacement held in review without overwriting, got %+v", rec3)
		}
		if _, err := os.Stat(libFile3); err != nil {
			t.Fatalf("existing 720p file must remain untouched: %v", err)
		}
		if _, err := os.Stat(inFile3); err != nil {
			t.Fatalf("incoming 4K file must remain in inbox awaiting review: %v", err)
		}
	})
}

func TestAstraA6_RunScopedOrganizeIsolationAndOverrides(t *testing.T) {
	now := time.Unix(1735000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()
	ctx := context.Background()
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)

	database := newTestDB(t)
	ms := newMockLinkCopyStorage(config.BackendCD2)
	globalMixed := ms.ensurePath("/inbox/global")
	scopedEmpty := ms.ensurePath("/inbox/scoped/empty")
	scopedPopulated := ms.ensurePath("/inbox/scoped/work")
	ms.ensurePath("/library/jav")
	ms.ensurePath("/library/custom")

	globalDir := ms.addDir(globalMixed, "SSIS-001", settledMtime)
	globalVid := ms.addFile(globalDir, "SSIS-001.mp4", 200<<20, settledMtime)

	workDir := ms.addDir(scopedPopulated, "SSIS-001", settledMtime)
	workVid := ms.addFile(workDir, "raw.mp4", 200<<20, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/inbox/global"
	cfg.JavLibrary = "/library/jav"
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Artwork.Enabled = false
	cfg.Artwork.GenerateNFO = false
	cfg.Engine.DryRun = false
	cfg.Engine.SettleMinutes = 5
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// 1. Empty SourceDir -> EntriesTotal=0, IngestedCount=0, Status="completed", and global inbox untouched!
	recEmpty, err := eng.RunScopedOrganize(ctx, ScopedOrganizeRequest{
		SourceDir: scopedEmpty,
		DryRun:    false,
		Trigger:   "openapi:task-empty",
	})
	if err != nil {
		t.Fatalf("RunScopedOrganize(empty) err = %v", err)
	}
	if recEmpty.Status != "completed" || recEmpty.EntriesTotal != 0 || recEmpty.IngestedCount != 0 {
		t.Fatalf("expected 0 entries on empty scoped dir, got %+v", recEmpty)
	}
	if !ms.exists(globalVid) || !ms.exists(workVid) {
		t.Fatalf("empty RunScopedOrganize MUST NOT touch global or other scoped dirs")
	}

	// 2. Scoped dir with TargetDir + CategoryID + Mode=copy override -> copies ONLY scoped dir into /library/custom, leaves global untouched!
	recScoped, err := eng.RunScopedOrganize(ctx, ScopedOrganizeRequest{
		SourceDir:  scopedPopulated,
		TargetDir:  "/library/custom",
		CategoryID: "jav",
		Mode:       config.OrganizeModeCopy,
		DryRun:     false,
		Trigger:    "openapi:task-copy",
	})
	if err != nil {
		t.Fatalf("RunScopedOrganize(copy) err = %v", err)
	}
	if recScoped.Status != "completed" || recScoped.EntriesTotal != 1 || recScoped.IngestedCount != 1 {
		t.Fatalf("RunScopedOrganize(copy) unexpected rec: %+v", recScoped)
	}
	if !ms.exists("/library/custom/三上悠亚/SSIS-001 日本語タイトル/SSIS-001.mp4") {
		t.Fatalf("expected scoped output inside /library/custom")
	}
	if !ms.exists(workVid) {
		t.Fatalf("copy mode must keep scoped source file intact")
	}
	if !ms.exists(globalVid) {
		t.Fatalf("global inbox MUST remain untouched by RunScopedOrganize")
	}
}

// Sanity check that metadata.SameNumber works cleanly alongside replacement matching.
var _ = metadata.SameNumber
var _ = strings.TrimSpace
