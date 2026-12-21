package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestV214_PromotionalAdKeywordsTightened(t *testing.T) {
	shouldNotMatch := []string{
		"sehuatang_01.mp4",
		"98tang合集.mp4",
		"色花堂精选.mp4",
		"草榴首发.mp4",
		"桃花族作品.mp4",
		"美女主播日常.mp4",
		"美女直播录像.mp4",
		"美少女直播切片.mp4",
		"福利直播回放.mp4",
		"激情直播片段.mp4",
		"午夜直播录屏.mp4",
	}
	for _, name := range shouldNotMatch {
		if IsPromotionalAdName(name) {
			t.Errorf("IsPromotionalAdName(%q) = true, want false (removed overly-broad forum/live keyword)", name)
		}
	}

	shouldMatch := []string{
		"台湾uu美少女直播 20年信誉保证服务全球.mp4",
		"最新网址发布页.txt",
		"社 區 最 新 情 報.mp4",
		"澳门新葡京 棋牌游戏.mp4",
		"聚合全网 H直播.html",
		"免费试玩 提现秒到.mp4",
	}
	for _, name := range shouldMatch {
		if !IsPromotionalAdName(name) {
			t.Errorf("IsPromotionalAdName(%q) = false, want true", name)
		}
	}
}

func TestV214_SerialCompanionNamingNarrowMergeSubtitlesAndTotalFileSize(t *testing.T) {
	const mb = int64(1024 * 1024)

	t.Run("preserves_subtitle_suffix_and_moves_subtitles_and_sums_video_sizes", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.CnLibrary = "/library/cn"
		cfg.Engine.MinVideoMB = 50
		cfg.Engine.ProtectUnknownFiles = true

		entry := storage.Entry{ID: "/inbox/dir", Name: "迷人的猫老师 写真合集", IsDir: true}
		files := []storage.Entry{
			{ID: "s1", Name: "01.mp4", Size: 200 * mb},
			{ID: "s2", Name: "02.mp4", Size: 300 * mb},
			{ID: "c_sub", Name: "迷人的猫老师 写真合集 幕后花絮.mp4", Size: 150 * mb},
			{ID: "c_bonus", Name: "SP01.mkv", Size: 100 * mb},
			{ID: "sub1", Name: "01.zh.srt", Size: 8192},
			{ID: "sub2", Name: "02.ass", Size: 12000},
			{ID: "sub_c", Name: "迷人的猫老师 写真合集 幕后花絮.srt", Size: 4096},
		}

		plan, err := buildResourcePlan(context.Background(), entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if plan.NeedsReview || len(plan.ProtectedFiles) != 0 {
			t.Fatalf("expected clean serial plan, got needsReview=%v reason=%q protected=%+v", plan.NeedsReview, plan.Reason, plan.ProtectedFiles)
		}
		if !plan.HasLocalSub {
			t.Fatalf("expected plan.HasLocalSub = true")
		}
		wantTotalSize := (200 + 300 + 150 + 100) * mb
		if plan.FileSize != wantTotalSize {
			t.Fatalf("plan.FileSize = %d, want sum of all moved videos %d", plan.FileSize, wantTotalSize)
		}

		byID := make(map[string]string, len(plan.Moves))
		for _, m := range plan.Moves {
			byID[m.Source.ID] = m.TargetName
		}
		if byID["s1"] != "01.mp4" || byID["s2"] != "02.mp4" {
			t.Fatalf("serial targets = (%q, %q), want (01.mp4, 02.mp4)", byID["s1"], byID["s2"])
		}
		if byID["c_bonus"] != "03.mkv" {
			t.Fatalf("bonus companion target = %q, want 03.mkv", byID["c_bonus"])
		}
		if byID["c_sub"] != "迷人的猫老师 写真合集 幕后花絮.mp4" {
			t.Fatalf("companion target = %q, want 迷人的猫老师 写真合集 幕后花絮.mp4", byID["c_sub"])
		}
		if byID["sub1"] != "01.zh.srt" {
			t.Fatalf("sub1 target = %q, want 01.zh.srt", byID["sub1"])
		}
		if byID["sub2"] != "02.ass" {
			t.Fatalf("sub2 target = %q, want 02.ass", byID["sub2"])
		}
		if byID["sub_c"] != "迷人的猫老师 写真合集 幕后花絮.srt" {
			t.Fatalf("sub_c target = %q, want 迷人的猫老师 写真合集 幕后花絮.srt", byID["sub_c"])
		}
	})

	t.Run("cn_keeps_all_qualifying_videos_and_cleans_small_videos_while_jav_protects_extras", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.CnLibrary = "/library/cn"
		cfg.JavLibrary = "/library/jav"
		cfg.Engine.MinVideoMB = 50
		cfg.Engine.ProtectUnknownFiles = false

		entry := storage.Entry{ID: "/inbox/dir2", Name: "迷人的猫老师 写真合集", IsDir: true}
		files := []storage.Entry{
			{ID: "s1", Name: "01.mp4", Size: 200 * mb},
			{ID: "s2", Name: "02.mp4", Size: 210 * mb},
			{ID: "c_promo_title", Name: "信誉保证@迷人的猫老师 写真合集.mp4", Size: 180 * mb},
			{ID: "unrelated", Name: "完全无关的另一部电影.mp4", Size: 500 * mb},
			{ID: "tiny_ad", Name: "社区最新情报.mp4", Size: 5 * mb},
			{ID: "tiny_sample", Name: "sample.mp4", Size: 3 * mb},
		}

		plan, err := buildResourcePlan(context.Background(), entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if plan.NeedsReview || len(plan.ProtectedFiles) != 0 || len(plan.Moves) != 4 {
			t.Fatalf("expected all qualifying CN videos numbered cleanly without protection: needsReview=%v protected=%+v moves=%+v", plan.NeedsReview, plan.ProtectedFiles, plan.Moves)
		}
		byID := make(map[string]string, len(plan.Moves))
		for _, m := range plan.Moves {
			byID[m.Source.ID] = m.TargetName
		}
		for _, id := range []string{"s1", "s2", "c_promo_title", "unrelated"} {
			if _, ok := byID[id]; !ok {
				t.Fatalf("qualifying CN video %q must be kept in Moves, got %+v", id, plan.Moves)
			}
		}
		if len(plan.Junk) != 2 {
			t.Fatalf("expected both small videos (tiny_ad, tiny_sample) in plan.Junk, got %+v", plan.Junk)
		}

		// JAV scrape pipeline MUST still protect extra unrelated qualifying video even when ProtectUnknownFiles=false.
		javEntry := storage.Entry{ID: "/inbox/jav/SSIS-001", Name: "SSIS-001", IsDir: true}
		javFiles := []storage.Entry{
			{ID: "j1", Name: "SSIS-001.mp4", Size: 500 * mb},
			{ID: "j_extra", Name: "unrelated_movie.mp4", Size: 300 * mb},
		}
		javPlan, err := buildResourcePlan(context.Background(), javEntry, javFiles, "jav", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan(jav) error = %v", err)
		}
		if !javPlan.NeedsReview || len(javPlan.ProtectedFiles) != 1 || javPlan.ProtectedFiles[0].ID != "j_extra" {
			t.Fatalf("expected JAV scrape pipeline to protect extra qualifying video, got needsReview=%v protected=%+v", javPlan.NeedsReview, javPlan.ProtectedFiles)
		}
	})
}

func TestV214_LocalBackendParityAcrossHelpersAndGovernance(t *testing.T) {
	// 1. Path normalization, route resolution, mixed skip, dismissed mtime, offline match on BackendLocal.
	if got := normalizeSourceID(config.BackendLocal, `inbox\jav\SSIS-001/`); got != "/inbox/jav/SSIS-001" {
		t.Fatalf("normalizeSourceID(local) = %q", got)
	}
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.JavInbox = "/inbox/jav"
	cfg.CnInbox = "/inbox/cn"
	cfg.MixedInbox = "/inbox"
	cfg.JavLibrary = "/lib/jav"
	cfg.CnLibrary = "/lib/cn"
	cfg.Normalize()

	if got := resolveEffectiveRoute(cfg, config.BackendLocal, "/inbox/jav/SSIS-001", "mixed"); got != "jav" {
		t.Fatalf("resolveEffectiveRoute(local) = %q, want jav", got)
	}
	if !isMixedSkippedEntry("/inbox/jav/SSIS-001", "/inbox", map[string]struct{}{"/inbox/jav": {}}, isPathBasedBackend(config.BackendLocal)) {
		t.Fatalf("isMixedSkippedEntry(local) = false, want true")
	}
	dismissedMap := map[string]int64{"local:jav:/inbox/jav/SSIS-001": 1000}
	if isDismissedMatchAt(dismissedMap, "local:jav:/inbox/jav/SSIS-001", config.BackendLocal, "/inbox/jav/SSIS-001", 2000) {
		t.Fatalf("isDismissedMatchAt(local) should re-open item when entryMtime > updatedAt")
	}
	if !offlineTaskMatchesWorkItem(config.BackendLocal, storage.OfflineTask{
		Name:     "WorkA",
		SavePath: "/inbox/cn",
	}, inboxWorkItem{
		entry:    storage.Entry{ID: "/inbox/cn/WorkA", Name: "WorkA", IsDir: true},
		inboxRef: "/inbox/cn",
		inboxID:  "/inbox/cn",
	}) {
		t.Fatalf("offlineTaskMatchesWorkItem(local) should match by SavePath")
	}

	// 2. RewashExecute and ScanDeadLinks on real LocalClient update path-based IDs and detect live vs missing.
	ctx := context.Background()
	root := t.TempDir()
	lc, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatalf("NewLocalClient: %v", err)
	}
	database := newTestDB(t)
	cfg.LocalRoot = root
	cfg.Engine.DryRun = false
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	workOSDir := filepath.Join(root, "lib", "cn", "旧标题")
	if err := os.MkdirAll(workOSDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workOSDir, "旧标题.mp4"), []byte("video-data"), 0o644); err != nil {
		t.Fatal(err)
	}

	hist := &db.HistoryItem{
		RunID:         1,
		Ts:            time.Now().Unix(),
		MediaType:     "cn",
		Action:        "ingested",
		OriginalName:  "旧标题.mp4",
		JavTitle:      "旧标题",
		TargetDir:     "/lib/cn/旧标题",
		TargetDirID:   "/lib/cn/旧标题",
		PrimaryFileID: "/lib/cn/旧标题/旧标题.mp4",
		KeptFiles:     []string{"旧标题.mp4"},
	}
	if err := database.InsertHistory(ctx, hist); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
		WithOpDelayOverride(0, 0),
	)
	rewRes, err := eng.RewashExecute(ctx, "cn", []RewashExecuteItem{{
		HistoryID: hist.ID,
		DirID:     "/lib/cn/旧标题",
		OldDir:    "/lib/cn/旧标题",
		NewDir:    "/lib/cn/新标题",
	}})
	if err != nil || rewRes.Renamed != 1 {
		t.Fatalf("RewashExecute(local) = (%+v, %v)", rewRes, err)
	}
	updatedHist, err := database.GetHistory(ctx, hist.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updatedHist.TargetDirID != "/lib/cn/新标题" || updatedHist.PrimaryFileID != "/lib/cn/新标题/新标题.mp4" {
		t.Fatalf("RewashExecute(local) did not update path-based IDs: dirID=%q primaryFileID=%q", updatedHist.TargetDirID, updatedHist.PrimaryFileID)
	}

	// ScanDeadLinks on local backend finds the renamed file intact ("ok"), then detects missing after deletion.
	scan1, err := eng.ScanDeadLinks(ctx, 10)
	if err != nil || scan1.Checked != 1 || scan1.Missing != 0 {
		t.Fatalf("ScanDeadLinks(local, intact) = (%+v, %v)", scan1, err)
	}
	if err := os.Remove(filepath.Join(root, "lib", "cn", "新标题", "新标题.mp4")); err != nil {
		t.Fatal(err)
	}
	scan2, err := eng.ScanDeadLinks(ctx, 10)
	if err != nil || scan2.Checked != 1 || scan2.Missing != 1 {
		t.Fatalf("ScanDeadLinks(local, missing) = (%+v, %v)", scan2, err)
	}
}

type downloadCountingStorage struct {
	*mockStorage
	downloadSourceCalls atomic.Int32
}

func (d *downloadCountingStorage) GetDownloadSource(ctx context.Context, fileID string, opts storage.DownloadOptions) (*storage.DownloadSource, error) {
	d.downloadSourceCalls.Add(1)
	return d.mockStorage.GetDownloadSource(ctx, fileID, opts)
}

func TestV214_CoverFlowSkipsRemoteProbeWhenBundledCoverReusedOnCloud(t *testing.T) {
	for _, backend := range []string{config.Backend115, config.BackendCD2} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			database := newTestDB(t)
			ms := &downloadCountingStorage{mockStorage: newMockStorage(backend)}
			cnInboxID := ms.ensurePath("/inbox/cn")
			ms.ensurePath("/library/cn")
			ms.ensurePath("/inbox/jav")
			ms.ensurePath("/library/jav")

			const mb = 1024 * 1024
			imgBytes := mustValidBundledCoverJPEG(t)
			workDir := ms.addDir(cnInboxID, "自带封面测试作品", 100)
			ms.addFile(workDir, "自带封面测试作品.mp4", 120*mb, 101)
			imgID := ms.addFile(workDir, "poster.jpg", int64(len(imgBytes)), 102)
			ms.setBlob(imgID, imgBytes)

			saveEngineTestConfig(t, database, ms.mockStorage, func(c *config.AppConfig) {
				c.Backend = backend
				c.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
				c.Cd2Address = "127.0.0.1:19798"
				c.Cd2Token = "tok"
				c.Cover.Enabled = true
				c.Cover.PreferBundledImage = true
				c.Cover.CaptureEnabled = true
				c.Cover.Mode = config.CoverModeLocalStrm
				c.Cover.LocalStrmRoot = t.TempDir()
			})

			eng := New(database, NewHub(),
				WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
				WithNowFunc(func() time.Time { return time.Unix(1700000000, 0) }),
				WithOpDelayOverride(0, 0),
			)
			dryRun := false
			rec, err := eng.RunOnce(ctx, &dryRun, "manual")
			if err != nil || rec.CnCount != 1 {
				t.Fatalf("RunOnce(%s) = (%+v, %v)", backend, rec, err)
			}
			if got := ms.downloadSourceCalls.Load(); got != 0 {
				t.Fatalf("backend %s called GetDownloadSource %d times when reusing bundled cover, want 0", backend, got)
			}
		})
	}
}

func TestV214_StrmWebhookSubtitlesExtraDirProtectionAndUncappedReadScan(t *testing.T) {
	ctx := context.Background()

	// 1. TriggerStrmWebhook passes real storage client when SyncSubtitles=true.
	t.Run("webhook_syncs_subtitles_with_real_storage_client", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockStorage(config.BackendCD2)
		workDir := ms.ensurePath("/library/cn/字幕测试作品")
		vidID := ms.addFile(workDir, "字幕测试作品.mp4", 100<<20, 100)
		subContent := []byte("1\n00:00:01,000 --> 00:00:03,000\nWebhook字幕同步成功\n")
		subID := ms.addFile(workDir, "字幕测试作品.zh.srt", int64(len(subContent)), 100)
		ms.setBlob(subID, subContent)

		strmRoot := t.TempDir()
		saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
			c.Backend = config.BackendCD2
			c.Strm = config.DefaultStrmConfig()
			c.Strm.Enabled = true
			c.Strm.OutputRoot = strmRoot
			c.Strm.LayoutMode = config.StrmLayoutPreserveCategory
			c.Strm.ContentMode = config.StrmContentPathReplace
			c.Strm.PathReplaceFrom = "/library/cn"
			c.Strm.PathReplaceTo = "/mnt/cn"
			c.Strm.SyncSubtitles = true
		})

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithOpDelayOverride(0, 0),
		)
		res, err := eng.TriggerStrmWebhook(ctx, StrmWebhookRequest{
			Action: "batch_files",
			Items: []StrmWebhookItem{
				{Path: "/library/cn/字幕测试作品/字幕测试作品.mp4", FileID: vidID, Size: 100 << 20, Mtime: 100},
				{Path: "/library/cn/字幕测试作品/字幕测试作品.zh.srt", FileID: subID, Size: int64(len(subContent)), Mtime: 100},
			},
		})
		if err != nil || !res.OK || res.Created != 1 {
			t.Fatalf("TriggerStrmWebhook = (%+v, %v)", res, err)
		}
		localSub := filepath.Join(strmRoot, "cn", "字幕测试作品", "字幕测试作品.zh.srt")
		gotSub, err := os.ReadFile(localSub)
		if err != nil || string(gotSub) != string(subContent) {
			t.Fatalf("expected downloaded subtitle at %s, got %q err=%v", localSub, gotSub, err)
		}
	})

	// 2. cleanIndexOrphanStrms protects ExtraSyncDirs even when nested or in flat_legacy mode.
	t.Run("clean_index_orphans_protects_extra_sync_dirs", func(t *testing.T) {
		database := newTestDB(t)
		strmRoot := t.TempDir()

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.CnLibrary = "/library/cn"
		cfg.Strm = config.DefaultStrmConfig()
		cfg.Strm.Enabled = true
		cfg.Strm.OutputRoot = strmRoot
		cfg.Strm.LayoutMode = config.StrmLayoutPreserveCategory
		cfg.Strm.ContentMode = config.StrmContentPathReplace
		cfg.Strm.ExtraSyncDirs = []config.StrmExtraSyncDir{
			{ID: "extra_nested", Enabled: true, CloudDir: "/extra/special", LocalSubdir: "cn/extra_special"},
			{ID: "extra_top", Enabled: true, CloudDir: "/extra/movies", LocalSubdir: "extra_movies"},
		}
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		// Create an orphan inside category dir, and valid extra .strm files inside both ExtraSyncDirs.
		orphanPath := filepath.Join(strmRoot, "cn", "StaleOrphan", "StaleOrphan.strm")
		nestedExtraStrm := filepath.Join(strmRoot, "cn", "extra_special", "Special01", "Special01.strm")
		topExtraStrm := filepath.Join(strmRoot, "extra_movies", "Movie01.strm")
		for _, p := range []string{orphanPath, nestedExtraStrm, topExtraStrm} {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("/mnt/video.mp4\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		eng := New(database, NewHub(), WithOpDelayOverride(0, 0))
		res, err := eng.SyncStrm(ctx, StrmSyncRequest{
			Source:       "index",
			CleanOrphans: true,
		})
		if err != nil {
			t.Fatalf("SyncStrm(index) error = %v", err)
		}
		if res.Stats.OrphansRemoved != 1 {
			t.Fatalf("expected 1 orphan removed, got %+v", res.Stats)
		}
		if _, err := os.Stat(orphanPath); !os.IsNotExist(err) {
			t.Fatalf("expected orphan %s removed", orphanPath)
		}
		for _, keep := range []string{nestedExtraStrm, topExtraStrm} {
			if _, err := os.Stat(keep); err != nil {
				t.Fatalf("ExtraSyncDir file %s MUST be preserved, err=%v", keep, err)
			}
		}
	})

	// 3. Storage STRM scan is NOT truncated by default MaxOpsPerRun (even when directories > MaxOpsPerRun).
	t.Run("storage_scan_not_truncated_by_max_ops_per_run", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockStorage(config.BackendCD2)
		cnLib := ms.ensurePath("/library/cn")
		const mb = 1024 * 1024
		for i := 1; i <= 10; i++ {
			d := ms.addDir(cnLib, fmt.Sprintf("Work-%02d", i), 100)
			ms.addFile(d, fmt.Sprintf("Work-%02d.mp4", i), 80*mb, 100)
		}

		strmRoot := t.TempDir()
		saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
			c.Backend = config.BackendCD2
			c.Engine.MaxOpsPerRun = 3 // Much smaller than 10 directories!
			c.Strm = config.DefaultStrmConfig()
			c.Strm.Enabled = true
			c.Strm.OutputRoot = strmRoot
			c.Strm.LayoutMode = config.StrmLayoutPreserveCategory
			c.Strm.ContentMode = config.StrmContentPathReplace
			c.Strm.PathReplaceFrom = "/library/cn"
			c.Strm.PathReplaceTo = "/mnt/cn"
		})

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithOpDelayOverride(0, 0),
		)
		res, err := eng.SyncStrm(ctx, StrmSyncRequest{
			Source:       "storage",
			CleanOrphans: true,
		})
		if err != nil {
			t.Fatalf("SyncStrm(storage) error = %v", err)
		}
		if res.Incomplete {
			t.Fatalf("storage STRM scan must NOT be truncated by MaxOpsPerRun=3: warnings=%v", res.Warnings)
		}
		if res.Stats.Created != 10 || res.Stats.ScannedDirs < 11 {
			t.Fatalf("expected all 10 videos created across >=11 dirs, got %+v", res.Stats)
		}
	})
}

func TestV214_InboxCacheConsistencySeqSignatureCapacityAndInvalidation(t *testing.T) {
	ctx := context.Background()

	// 1. Signature reflects Words, Jav.MaxTitleLen, Engine.MinVideoMB, and Category.MatchRules.
	baseCfg := config.DefaultConfig()
	baseCfg.Normalize()
	baseSig := inboxCacheSignature(baseCfg)

	cWords := baseCfg.Clone()
	cWords.Words.AdWords = append(cWords.Words.AdWords, "newadword")
	if inboxCacheSignature(cWords) == baseSig {
		t.Fatal("inboxCacheSignature must change when Words changes")
	}

	cMaxLen := baseCfg.Clone()
	cMaxLen.Jav.MaxTitleLen = 42
	if inboxCacheSignature(cMaxLen) == baseSig {
		t.Fatal("inboxCacheSignature must change when Jav.MaxTitleLen changes")
	}

	cMinMB := baseCfg.Clone()
	cMinMB.Engine.MinVideoMB = 123
	if inboxCacheSignature(cMinMB) == baseSig {
		t.Fatal("inboxCacheSignature must change when Engine.MinVideoMB changes")
	}

	cMatch := baseCfg.Clone()
	cMatch.Categories[0].MatchRules.Keywords = []string{"custom-kw"}
	if inboxCacheSignature(cMatch) == baseSig {
		t.Fatal("inboxCacheSignature must change when Category.MatchRules changes")
	}

	// 2. Single-route force-refresh invalidates "all"; mutation seq blocks stale writeback; children cache capped at 256.
	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	javInbox := ms.ensurePath("/inbox/jav")
	cnInbox := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/jav")
	ms.ensurePath("/library/cn")
	ms.addDir(javInbox, "SSIS-001", 100)
	ms.addDir(cnInbox, "国产影片A", 100)

	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Backend = config.BackendCD2
		c.JavInbox = "/inbox/jav"
		c.CnInbox = "/inbox/cn"
		c.JavLibrary = "/library/jav"
		c.CnLibrary = "/library/cn"
	})

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return time.Unix(1700000000, 0) }),
		WithOpDelayOverride(0, 0),
	)

	// Populate "all" cache.
	all1, err := eng.ListInboxEntriesWithOptions(ctx, "all", InboxListOptions{ForceRefresh: true})
	if err != nil || len(all1.Items) != 2 {
		t.Fatalf("initial all list = (%+v, %v)", all1, err)
	}
	// Add a new item in jav inbox and force-refresh ONLY "jav" -> must evict "all" cache!
	ms.addDir(javInbox, "SSIS-002", 200)
	javRefreshed, err := eng.ListInboxEntriesWithOptions(ctx, "jav", InboxListOptions{ForceRefresh: true})
	if err != nil || len(javRefreshed.Items) != 2 {
		t.Fatalf("jav force refresh = (%+v, %v)", javRefreshed, err)
	}
	allCacheOnly, err := eng.ListInboxEntriesWithOptions(ctx, "all", InboxListOptions{CacheOnly: true})
	if err != nil || allCacheOnly.Cached {
		t.Fatalf("expected 'all' cache evicted after single-route force-refresh, got cached=%v items=%d", allCacheOnly.Cached, len(allCacheOnly.Items))
	}

	// Verify inboxMutationSeq rejects stale writeback when InvalidateInboxCache fires mid-scan.
	loadedCfg, _ := database.LoadConfig(ctx)
	sig := inboxCacheSignature(loadedCfg)
	oldSeq := eng.currentInboxMutationSeq()
	eng.InvalidateInboxCache()
	eng.writeInboxCache(sig, "all", oldSeq, config.BackendCD2, 1700000000, all1.Inboxes, all1.Items, false)
	if _, hit := eng.readInboxCache(sig, "all"); hit {
		t.Fatal("stale scan with outdated inboxMutationSeq must NOT overwrite cache")
	}

	// Verify inboxChildrenCache enforces 256 entry capacity cap.
	for i := 0; i < 280; i++ {
		dirPath := fmt.Sprintf("/inbox/jav/child_%03d", i)
		ms.addDir(javInbox, fmt.Sprintf("child_%03d", i), 100)
		if _, err := eng.ListInboxChildrenWithOptions(ctx, dirPath, InboxListOptions{ForceRefresh: true}); err != nil {
			t.Fatalf("ListInboxChildren(%s): %v", dirPath, err)
		}
	}
	eng.inboxCacheMu.RLock()
	childrenCount := len(eng.inboxChildrenCache)
	eng.inboxCacheMu.RUnlock()
	if childrenCount > maxInboxChildrenCacheEntries {
		t.Fatalf("inboxChildrenCache size = %d, exceeds cap %d", childrenCount, maxInboxChildrenCacheEntries)
	}

	// 3. deleted_no_video prunes cache & RollbackRun invalidates cache.
	db2 := newTestDB(t)
	ms2 := newMockStorage(config.BackendCD2)
	ms2.strictMissingDirs = true
	cnIn2 := ms2.ensurePath("/inbox/cn")
	ms2.ensurePath("/library/cn")
	ms2.ensurePath("/inbox/jav")
	ms2.ensurePath("/library/jav")
	noVidDir := ms2.addDir(cnIn2, "只有广告无正片", 100)
	ms2.addFile(noVidDir, "最新网址.txt", 64, 100)
	ms2.addFile(noVidDir, "宣传视频.mp4", 2<<20, 100)

	saveEngineTestConfig(t, db2, ms2, func(c *config.AppConfig) {
		c.Backend = config.BackendCD2
		c.CnInbox = "/inbox/cn"
		c.CnLibrary = "/library/cn"
		c.Engine.DryRun = false
		c.Engine.MinVideoMB = 50
		c.Engine.ProtectUnknownFiles = false
	})
	eng2 := New(db2, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms2, nil }),
		WithNowFunc(func() time.Time { return time.Unix(1700000000, 0) }),
		WithOpDelayOverride(0, 0),
	)
	preList, err := eng2.ListInboxEntriesWithOptions(ctx, "all", InboxListOptions{ForceRefresh: true})
	if err != nil || len(preList.Items) != 1 {
		t.Fatalf("preList = (%+v, %v)", preList, err)
	}
	dryRun := false
	if _, err := eng2.RunOnce(ctx, &dryRun, "manual"); err != nil {
		t.Fatalf("RunOnce(deleted_no_video): %v", err)
	}
	postCache, err := eng2.ListInboxEntriesWithOptions(ctx, "all", InboxListOptions{CacheOnly: true})
	if err != nil || len(postCache.Items) != 0 {
		t.Fatalf("deleted_no_video must prune item from inbox cache, got %+v err=%v", postCache.Items, err)
	}

	// 4. RollbackRun invalidates inbox cache so restored items are not hidden behind stale cache.
	goodDir := ms2.addDir(cnIn2, "可回滚测试作品", 100)
	ms2.addFile(goodDir, "可回滚测试作品.mp4", 100<<20, 100)
	if _, err := eng2.ListInboxEntriesWithOptions(ctx, "all", InboxListOptions{ForceRefresh: true}); err != nil {
		t.Fatal(err)
	}
	runRec, err := eng2.RunOnce(ctx, &dryRun, "manual")
	if err != nil || runRec.CnCount != 1 {
		t.Fatalf("RunOnce(rollback setup) = (%+v, %v)", runRec, err)
	}
	// Populate cache while inbox is empty.
	emptySnap, err := eng2.ListInboxEntriesWithOptions(ctx, "all", InboxListOptions{ForceRefresh: true})
	if err != nil || len(emptySnap.Items) != 0 {
		t.Fatalf("expected empty inbox before rollback, got %+v err=%v", emptySnap.Items, err)
	}
	rb, err := eng2.RollbackRun(ctx, runRec.ID)
	if err != nil || rb.Reverted == 0 {
		t.Fatalf("RollbackRun = (%+v, %v)", rb, err)
	}
	afterRB, err := eng2.ListInboxEntriesWithOptions(ctx, "all", InboxListOptions{CacheOnly: true})
	if err != nil || afterRB.Cached {
		t.Fatalf("RollbackRun must invalidate inbox cache, got cached=%v items=%d", afterRB.Cached, len(afterRB.Items))
	}
}

func TestV214_RescrapePreservesReasonsNonTerminalAndAtomicPlanID(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := context.Background()
	now := time.Unix(1736000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	cnInbox := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/cn")

	blockedDir := ms.addDir(cnInbox, "[屏蔽站] 测试作品", settled)
	ms.addFile(blockedDir, "main.mp4", 200*mb, settled)

	dupDir := ms.addDir(cnInbox, "重复测试作品", settled)
	ms.addFile(dupDir, "dup.mp4", 200*mb, settled)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.CnInbox = "/inbox/cn"
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.DuplicateIntercept = true
	cfg.Engine.BlockedSourcePolicy = config.BlockedPolicyReview
	cfg.Words.BlockedSources = []string{"屏蔽站"}
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	// Seed an already ingested record matching "重复测试作品".
	if err := database.InsertHistory(ctx, &db.HistoryItem{
		RunID:        1,
		Ts:           settled,
		MediaType:    "cn",
		Action:       "ingested",
		OriginalName: "重复测试作品",
		JavTitle:     "重复测试作品",
		TargetDir:    "/library/cn/重复测试作品",
		Fingerprint:  "cn:重复测试作品",
	}); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// Prepare both items.
	prep, err := eng.PrepareInboxItems(ctx, []InboxTargetItem{
		{InboxRef: "/inbox/cn", SourceID: blockedDir, SourceName: "[屏蔽站] 测试作品", IsDir: true, RouteHint: "cn"},
		{InboxRef: "/inbox/cn", SourceID: dupDir, SourceName: "重复测试作品", IsDir: true, RouteHint: "cn"},
	}, false)
	if err != nil || prep.Prepared != 2 {
		t.Fatalf("PrepareInboxItems = (%+v, %v)", prep, err)
	}
	blockedItem := prep.Items[0]
	dupItem := prep.Items[1]

	// Transition blockedItem to non-terminal "edited" status -> Rescrape MUST still succeed AND preserve blocked-source reason!
	if err := database.UpdateReviewItemStatus(ctx, blockedItem.ID, "edited"); err != nil {
		t.Fatal(err)
	}
	rescrapedBlocked, err := eng.RescrapeReviewItemDetailed(ctx, blockedItem.ID, ReviewRescrapeOptions{
		PlanID:      blockedItem.PlanID,
		MediaType:   "cn",
		ManualTitle: "改名后的屏蔽站作品",
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed on 'edited' status failed: %v", err)
	}
	if !strings.Contains(rescrapedBlocked.Reason, "命中屏蔽来源") {
		t.Fatalf("expected blocked-source reason preserved, got %q", rescrapedBlocked.Reason)
	}
	if rescrapedBlocked.PlanID <= blockedItem.PlanID {
		t.Fatalf("expected new PlanID > %d, got %d", blockedItem.PlanID, rescrapedBlocked.PlanID)
	}

	// Rescrape on duplicate item keeping same title preserves duplicate reason; changing title clears it.
	// Note: computePlanFingerprint uses CN title fingerprint; verify rescrape preserves it when fingerprint matches.
	if err := database.UpdateHistoryRewash(ctx, 1, "重复测试作品", "/library/cn/重复测试作品", []string{"dup.mp4"}, "/library/cn/重复测试作品", "/library/cn/重复测试作品/dup.mp4", computePlanFingerprint("重复测试作品", &resourcePlan{MediaType: "cn", CleanTitle: "重复测试作品"})); err != nil {
		t.Fatal(err)
	}
	rescrapedDup, err := eng.RescrapeReviewItemDetailed(ctx, dupItem.ID, ReviewRescrapeOptions{
		PlanID:      dupItem.PlanID,
		MediaType:   "cn",
		ManualTitle: "重复测试作品",
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(dup): %v", err)
	}
	if !strings.Contains(rescrapedDup.Reason, "命中库内疑似重复") {
		t.Fatalf("expected duplicate reason preserved on rescrape, got %q", rescrapedDup.Reason)
	}
	rescrapedUnique, err := eng.RescrapeReviewItemDetailed(ctx, dupItem.ID, ReviewRescrapeOptions{
		PlanID:      rescrapedDup.PlanID,
		MediaType:   "cn",
		ManualTitle: "全新不重复标题",
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(unique): %v", err)
	}
	if strings.Contains(rescrapedUnique.Reason, "命中库内疑似重复") {
		t.Fatalf("expected duplicate reason cleared after changing title, got %q", rescrapedUnique.Reason)
	}

	// Offline draft (PlanID == 0, !verified) preserves original offline draft reason.
	offlineDraft := &db.ReviewItem{
		SourceKey:  "cd2:cn:/inbox/cn/离线草稿作品",
		SourceDir:  "/inbox/cn",
		SourceID:   "/inbox/cn/离线草稿作品",
		SourceName: "离线草稿作品",
		IsDir:      true,
		RouteHint:  "cn",
		FilesJSON:  `[{"id":"/inbox/cn/离线草稿作品/a.mp4","name":"a.mp4","is_dir":false,"size":104857600}]`,
		Status:     "needs_review",
		Reason:     "离线草稿：等待重新扫描",
	}
	if err := database.UpsertReviewItem(ctx, offlineDraft); err != nil {
		t.Fatal(err)
	}
	rescrapedDraft, err := eng.RescrapeReviewItemDetailed(ctx, offlineDraft.ID, ReviewRescrapeOptions{
		MediaType:   "cn",
		ManualTitle: "离线草稿修订标题",
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(offline draft): %v", err)
	}
	if rescrapedDraft.Reason != "离线草稿：等待重新扫描" {
		t.Fatalf("expected offline draft reason preserved, got %q", rescrapedDraft.Reason)
	}
	if rescrapedDraft.PlanStatus != planStatusDraft {
		t.Fatalf("expected draft status for unverified item, got %q", rescrapedDraft.PlanStatus)
	}

	// If source disappears before publish, Rescrape fails AND MUST NOT wipe existing PlanID to 0!
	prevPlanID := rescrapedUnique.PlanID
	_ = ms.Delete(ctx, []string{dupDir}, nil, "test")
	if _, err := eng.RescrapeReviewItemDetailed(ctx, dupItem.ID, ReviewRescrapeOptions{
		PlanID:      prevPlanID,
		MediaType:   "cn",
		ManualTitle: "尝试更新已删条目",
	}); err == nil {
		t.Fatal("expected RescrapeReviewItemDetailed to fail when source disappeared")
	}
	afterErr, err := database.GetReviewItem(ctx, dupItem.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterErr.PlanID != prevPlanID {
		t.Fatalf("failed RescrapeReviewItemDetailed wiped PlanID: got %d, want %d", afterErr.PlanID, prevPlanID)
	}
	_ = slices.Contains([]string{"ok"}, "ok")
}

func TestV214_SnapshotRestoresTotalVideoFileSizeForSerialAndMultiPart(t *testing.T) {
	const mb = int64(1024 * 1024)

	// 1. Direct unit test of buildResourcePlanFromSnapshot & sumMovedVideoFileSize.
	snap := &organizePlanSnapshot{
		CategoryID:   "cn",
		MediaType:    "cn",
		OrganizeMode: config.OrganizeModeMove,
		SourceName:   "连载合集",
		RelDir:       "连载合集",
		TargetDir:    "/library/cn/连载合集",
		Moves: []fileMovePlan{
			{Source: storage.Entry{ID: "/inbox/cn/连载合集/01.mp4", Name: "01.mp4", Size: 200 * mb}, TargetName: "连载合集 01.mp4"},
			{Source: storage.Entry{ID: "/inbox/cn/连载合集/02.mkv", Name: "02.mkv", Size: 350 * mb}, TargetName: "连载合集 02.mkv"},
			{Source: storage.Entry{ID: "/inbox/cn/连载合集/03.mp4", Name: "03.mp4", Size: 150 * mb}, TargetName: "连载合集 03.mp4"},
			{Source: storage.Entry{ID: "/inbox/cn/连载合集/01.chs.srt", Name: "01.chs.srt", Size: 16384}, TargetName: "连载合集 01.chs.srt"},
		},
	}
	plan := buildResourcePlanFromSnapshot(snap)
	wantTotal := (200 + 350 + 150) * mb
	if plan == nil || plan.FileSize != wantTotal {
		t.Fatalf("buildResourcePlanFromSnapshot FileSize = %d, want total video size %d (excluding subtitle)", plan.FileSize, wantTotal)
	}
	if !plan.HasLocalSub {
		t.Fatal("expected plan.HasLocalSub = true")
	}

	// Fallback to moves[0].Source.Size when moves contains no video file.
	subOnlySnap := &organizePlanSnapshot{
		CategoryID: "cn",
		SourceName: "仅字幕",
		Moves: []fileMovePlan{
			{Source: storage.Entry{ID: "/a.srt", Name: "a.srt", Size: 4096}, TargetName: "a.srt"},
			{Source: storage.Entry{ID: "/b.srt", Name: "b.srt", Size: 8192}, TargetName: "b.srt"},
		},
	}
	if got := buildResourcePlanFromSnapshot(subOnlySnap).FileSize; got != 4096 {
		t.Fatalf("non-video fallback FileSize = %d, want 4096", got)
	}
	if got := sumMovedVideoFileSize(nil); got != 0 {
		t.Fatalf("empty moves sumMovedVideoFileSize = %d, want 0", got)
	}

	// 2. End-to-end PreviewBeforeLive -> ApproveOrganizePlan preserves full serial video size in history.
	ctx := context.Background()
	stamp := time.Unix(1736000000, 0)
	now := stamp.Add(time.Hour)
	root := t.TempDir()
	srcDir := filepath.Join(root, "inbox", "cn", "连载审批体积测试")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "library", "cn"), 0o755); err != nil {
		t.Fatal(err)
	}
	writePart := func(name string, sz int64) {
		t.Helper()
		p := filepath.Join(srcDir, name)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(sz); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
		_ = os.Chtimes(p, stamp, stamp)
	}
	writePart("01.mp4", 2*mb)
	writePart("02.mp4", 3*mb)
	if err := os.WriteFile(filepath.Join(srcDir, "01.chs.srt"), []byte("1\n00:00:01,000 --> 00:00:02,000\nhi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(filepath.Join(srcDir, "01.chs.srt"), stamp, stamp)
	_ = os.Chtimes(srcDir, stamp, stamp)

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
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.PreviewBeforeLive = true
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	dryRun := false
	if _, err := eng.RunOnce(ctx, &dryRun, "manual"); err != nil {
		t.Fatalf("RunOnce(PreviewBeforeLive) error = %v", err)
	}
	reviews, err := database.ListReviewItems(ctx, "pending")
	if err != nil || len(reviews) != 1 || reviews[0].PlanID == 0 {
		t.Fatalf("expected 1 preview review item with PlanID, got %+v err=%v", reviews, err)
	}
	hist, err := eng.ApproveOrganizePlan(ctx, reviews[0].PlanID)
	if err != nil {
		t.Fatalf("ApproveOrganizePlan error = %v", err)
	}
	if hist.FileSize != 5*mb {
		t.Fatalf("approved history.FileSize = %d, want summed video size %d", hist.FileSize, 5*mb)
	}
}

func TestV214_RescrapeOfflineUnlockSyncsFieldTraceLocks(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.JavInbox = "/inbox/jav"
	cfg.JavLibrary = "/library/jav"
	cfg.Scraper.Enabled = false
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	existingMovie := &metadata.Movie{
		Number:       "SSIS-001",
		Title:        "旧标题",
		Actors:       []string{"演员A"},
		Summary:      "旧简介",
		Maker:        "旧片商",
		LockedFields: []string{"title", "actors", "summary"},
		FieldTraces: []metadata.FieldTrace{
			{Field: "title", Provider: "FANZA", Locked: true},
			{Field: "actors", Provider: "FANZA", Locked: true},
			{Field: "summary", Provider: "FANZA", Locked: true},
			{Field: "maker", Provider: "FANZA", Locked: false},
		},
	}
	item := &db.ReviewItem{
		SourceKey:      "cd2:jav:/inbox/jav/SSIS-001",
		SourceDir:      "/inbox/jav",
		SourceID:       "/inbox/jav/SSIS-001",
		SourceName:     "SSIS-001",
		IsDir:          true,
		RouteHint:      "jav",
		DetectedNumber: "SSIS-001",
		FilesJSON:      `[{"id":"/inbox/jav/SSIS-001/SSIS-001.mp4","name":"SSIS-001.mp4","is_dir":false,"size":209715200}]`,
		ScrapedJSON:    marshalScrapedPayload(existingMovie, nil),
		Status:         "pending",
	}
	if err := database.UpsertReviewItem(ctx, item); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(), WithOpDelayOverride(0, 0))

	// 1. Unlock all (explicit empty slice) when scraper is disabled -> LockedFields cleared AND all FieldTraces[i].Locked == false.
	resAllUnlocked, err := eng.RescrapeReviewItemDetailed(ctx, item.ID, ReviewRescrapeOptions{
		MediaType:    "jav",
		Number:       "SSIS-001",
		LockedFields: []string{},
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(unlock all) error = %v", err)
	}
	mAll, _ := unmarshalScrapedPayload(resAllUnlocked.ScrapedJSON)
	if mAll == nil {
		t.Fatal("expected non-nil Movie after offline rescrape")
	}
	if len(mAll.LockedFields) != 0 {
		t.Fatalf("expected empty LockedFields after unlock all, got %v", mAll.LockedFields)
	}
	for _, tr := range mAll.FieldTraces {
		if tr.Locked {
			t.Fatalf("stale FieldTrace still has Locked=true after unlock all: %+v", tr)
		}
	}

	// 2. Partial lock with alias ("plot" -> "summary", "actors") -> only summary & actors traces locked.
	resPartial, err := eng.RescrapeReviewItemDetailed(ctx, item.ID, ReviewRescrapeOptions{
		MediaType:    "jav",
		Number:       "SSIS-001",
		LockedFields: []string{"plot", "actors"},
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(partial lock) error = %v", err)
	}
	mPartial, _ := unmarshalScrapedPayload(resPartial.ScrapedJSON)
	if mPartial == nil {
		t.Fatal("expected non-nil Movie after partial lock rescrape")
	}
	gotByField := make(map[string]bool, len(mPartial.FieldTraces))
	for _, tr := range mPartial.FieldTraces {
		gotByField[tr.Field] = tr.Locked
	}
	if gotByField["title"] || !gotByField["actors"] || !gotByField["summary"] || gotByField["maker"] {
		t.Fatalf("unexpected FieldTrace locks after partial lock: %+v", gotByField)
	}

	// 3. Omitted LockedFields (nil) preserves current locks and traces.
	resKeep, err := eng.RescrapeReviewItemDetailed(ctx, item.ID, ReviewRescrapeOptions{
		MediaType: "jav",
		Number:    "SSIS-001",
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(omit LockedFields) error = %v", err)
	}
	mKeep, _ := unmarshalScrapedPayload(resKeep.ScrapedJSON)
	if mKeep == nil || len(mKeep.LockedFields) != 2 {
		t.Fatalf("expected preserved LockedFields when opts.LockedFields==nil, got %+v", mKeep)
	}
}
