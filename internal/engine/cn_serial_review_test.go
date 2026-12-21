package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestCNSerialCollectionIncludesCompanionVideosAndExcludesPromoJunk(t *testing.T) {
	const (
		mb = int64(1024 * 1024)
	)
	folderName := "♦ 极品颜值尤物【迷人的猫老师】淫靡神态勾走众生魂魄 潮红娇躯犹如崩坏边缘11(4V)"
	companionName := "489155.com@" + folderName + ".mp4"
	serialNames := []struct {
		name string
		size int64
	}{
		{"044.mp4", 596 * mb},
		{"046.mp4", 850 * mb},
		{"047.mp4", 1024 * mb},
		{"049.mp4", 1200 * mb},
		{"050.mp4", 1500 * mb},
		{"051.mp4", 1800 * mb},
		{"052.mp4", 2100 * mb},
		{"053.mp4", 2500 * mb},
		{"055.mp4", 2900 * mb},
	}
	promoFiles := []storage.Entry{
		{ID: "p1", Name: "台湾uu美少女直播 20年信誉保证服务全球.mp4", Size: 13*mb + 200*1024, Mtime: 100},
		{ID: "p2", Name: "最 新 位 址 獲 取: 489155.com 收藏不迷路.txt", Size: 136, Mtime: 100},
		{ID: "p3", Name: "社 區 最 新 情 報.mp4", Size: 14*mb + 400*1024, Mtime: 100},
		{ID: "p4", Name: "聚 合 全 網 H 直 播.html", Size: 145, Mtime: 100},
	}

	files := make([]storage.Entry, 0, len(serialNames)+1+len(promoFiles))
	for _, s := range serialNames {
		files = append(files, storage.Entry{ID: "ser:" + s.name, Name: s.name, Size: s.size, Mtime: 100})
	}
	files = append(files, storage.Entry{ID: "comp:main", Name: companionName, Size: 794 * mb, Mtime: 100})
	files = append(files, promoFiles...)

	entry := storage.Entry{ID: "/inbox/" + folderName, Name: folderName, IsDir: true, Mtime: 100}

	for _, tc := range []struct {
		name      string
		routeHint string
		article   *articleSource
	}{
		{name: "cn_inbox", routeHint: "cn", article: nil},
		{name: "article_cn", routeHint: "mixed", article: &articleSource{section: "国产原创区", category: "国产原创"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.CnLibrary = "/library/cn"
			cfg.Engine.MinVideoMB = 50
			cfg.Engine.ProtectUnknownFiles = true

			plan, err := buildResourcePlan(context.Background(), entry, files, tc.routeHint, cfg, nil, nil, planOptions{
				Article: tc.article,
			})
			if err != nil {
				t.Fatalf("buildResourcePlan error = %v", err)
			}
			if plan.NeedsReview || plan.Reason != "" {
				t.Fatalf("expected clean eligible plan, got NeedsReview=%v Reason=%q", plan.NeedsReview, plan.Reason)
			}
			if plan.MediaType != "cn" {
				t.Fatalf("MediaType = %q, want cn", plan.MediaType)
			}
			if len(plan.Moves) != 10 {
				t.Fatalf("len(Moves) = %d, want 10 (9 serial + 1 companion): %+v", len(plan.Moves), plan.Moves)
			}
			if len(plan.Junk) != 4 {
				t.Fatalf("len(Junk) = %d, want 4 promo files: %+v", len(plan.Junk), plan.Junk)
			}
			if len(plan.ProtectedFiles) != 0 {
				t.Fatalf("len(ProtectedFiles) = %d, want 0: %+v", len(plan.ProtectedFiles), plan.ProtectedFiles)
			}

			folderTitle := plan.CleanTitle
			if folderTitle == "" || strings.Contains(folderTitle, "489155.com") {
				t.Fatalf("unexpected folderTitle = %q", folderTitle)
			}
			targetsBySource := make(map[string]string, len(plan.Moves))
			for _, m := range plan.Moves {
				targetsBySource[m.Source.ID] = m.TargetName
			}
			if got := targetsBySource["ser:044.mp4"]; got != "01.mp4" {
				t.Fatalf("044.mp4 target = %q, want %q", got, "01.mp4")
			}
			if got := targetsBySource["ser:046.mp4"]; got != "02.mp4" {
				t.Fatalf("046.mp4 target = %q, want %q", got, "02.mp4")
			}
			if got := targetsBySource["ser:055.mp4"]; got != "09.mp4" {
				t.Fatalf("055.mp4 target = %q, want %q", got, "09.mp4")
			}
			if got := targetsBySource["comp:main"]; got != "10.mp4" {
				t.Fatalf("companion target = %q, want %q", got, "10.mp4")
			}

			junkNames := extractEntryNames(plan.Junk)
			for _, pf := range promoFiles {
				if !slices.Contains(junkNames, pf.Name) {
					t.Fatalf("expected promo file %q in plan.Junk, got %v", pf.Name, junkNames)
				}
			}
		})
	}

	// End-to-end RunOnce on cn_inbox must NOT split the 9 serial + 1 companion folder into 10 separate works.
	t.Run("run_once_cn_inbox_no_split", func(t *testing.T) {
		now := time.Unix(1736000000, 0)
		settled := now.Add(-30 * time.Minute).Unix()
		database := newTestDB(t)
		ms := newMockStorage(config.BackendCD2)
		cnInbox := ms.ensurePath("/downloads/cn")
		ms.ensurePath("/media/cn")

		dir := ms.addDir(cnInbox, folderName, settled)
		for _, f := range files {
			ms.addFile(dir, f.Name, f.Size, settled)
		}

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.CnInbox = "/downloads/cn"
		cfg.CnLibrary = "/media/cn"
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 50
		cfg.Engine.ProtectUnknownFiles = true
		if err := database.SaveConfig(context.Background(), cfg); err != nil {
			t.Fatalf("SaveConfig: %v", err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec, err := eng.RunOnce(context.Background(), nil, "manual")
		if err != nil {
			t.Fatalf("RunOnce error = %v", err)
		}
		if rec.IngestedCount != 1 || rec.CnCount != 1 || rec.ReviewCount != 0 || rec.DeletedCount != 4 {
			t.Fatalf("unexpected RunRecord: %+v", rec)
		}
		if ms.exists(dir) {
			t.Fatalf("expected source directory %q removed after full ingest", dir)
		}
		libDirs := ms.listChildrenByPath("/media/cn")
		if len(libDirs) != 1 {
			t.Fatalf("expected 1 target directory in /media/cn, got %d", len(libDirs))
		}
		gotFiles := testNames(ms.listChildrenByPath(libDirs[0].id))
		if len(gotFiles) != 10 {
			t.Fatalf("expected 10 videos in target dir %q, got %d: %v", libDirs[0].name, len(gotFiles), gotFiles)
		}
	})
}

func TestCNSerialCompanionSubtitlesAndGuards(t *testing.T) {
	const mb = int64(1024 * 1024)
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.ProtectUnknownFiles = true

	t.Run("distinct_subtitles_and_overlapping_dedup", func(t *testing.T) {
		entry := storage.Entry{ID: "/inbox/dir", Name: "迷人的猫老师 写真合集", IsDir: true}
		files := []storage.Entry{
			{ID: "s1", Name: "01.mp4", Size: 200 * mb},
			{ID: "s2", Name: "02.mp4", Size: 210 * mb},
			{ID: "c1", Name: "花絮.mp4", Size: 120 * mb},
			{ID: "c2", Name: "彩蛋.MKV", Size: 90 * mb},
			{ID: "c3", Name: "迷人的猫老师 写真合集.mp4", Size: 300 * mb},
			{ID: "c4", Name: "489155.com@迷人的猫老师 写真合集.mp4", Size: 280 * mb},
		}
		plan, err := buildResourcePlan(context.Background(), entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if plan.NeedsReview || len(plan.ProtectedFiles) != 0 || len(plan.Moves) != 6 {
			t.Fatalf("unexpected plan: needsReview=%v moves=%+v protected=%+v", plan.NeedsReview, plan.Moves, plan.ProtectedFiles)
		}
		byID := make(map[string]string, len(plan.Moves))
		for _, m := range plan.Moves {
			byID[m.Source.ID] = m.TargetName
		}
		if byID["s1"] != "01.mp4" || byID["s2"] != "02.mp4" {
			t.Fatalf("serial targets = (%q, %q), want (01.mp4, 02.mp4)", byID["s1"], byID["s2"])
		}
		if byID["c4"] != "03.mp4" {
			t.Fatalf("c4 target = %q, want 03.mp4", byID["c4"])
		}
		if byID["c2"] != "彩蛋.mkv" {
			t.Fatalf("c2 target = %q, want 彩蛋.mkv", byID["c2"])
		}
		if byID["c1"] != "花絮.mp4" {
			t.Fatalf("c1 target = %q, want 花絮.mp4", byID["c1"])
		}
		if byID["c3"] != "04.mp4" {
			t.Fatalf("c3 target = %q, want 04.mp4", byID["c3"])
		}
	})

	t.Run("all_qualifying_videos_numbered_and_small_videos_cleaned", func(t *testing.T) {
		entry := storage.Entry{ID: "/inbox/dir2", Name: "【ynf66.cc】JJ 10-17 职场清冷御姐", IsDir: true}
		files := []storage.Entry{
			{ID: "jj10", Name: "JJ-10.mp4", Size: 200 * mb},
			{ID: "jj2", Name: "JJ-2.mp4", Size: 210 * mb},
			{ID: "jj1", Name: "JJ-1.mp4", Size: 190 * mb},
			{ID: "ad_big", Name: "台湾uu美少女直播 20年信誉保证服务全球.mp4", Size: 100 * mb},
			{ID: "small_non_ad", Name: "sample.mp4", Size: 5 * mb},
		}
		plan, err := buildResourcePlan(context.Background(), entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if plan.NeedsReview || len(plan.ProtectedFiles) != 0 || len(plan.Moves) != 4 {
			t.Fatalf("all qualifying CN videos must be numbered without protection: needsReview=%v reason=%q moves=%+v protected=%+v", plan.NeedsReview, plan.Reason, plan.Moves, plan.ProtectedFiles)
		}
		byID := make(map[string]string, len(plan.Moves))
		for _, m := range plan.Moves {
			byID[m.Source.ID] = m.TargetName
		}
		if byID["jj1"] != "01.mp4" || byID["jj2"] != "02.mp4" || byID["jj10"] != "03.mp4" || byID["ad_big"] != "台湾uu美少女直播 20年信誉保证服务全球.mp4" {
			t.Fatalf("unexpected targets: %+v", byID)
		}
		if len(plan.Junk) != 1 || plan.Junk[0].ID != "small_non_ad" {
			t.Fatalf("expected small non-ad video queued directly in Junk even with ProtectUnknownFiles=true, got %+v", plan.Junk)
		}
	})

	t.Run("irregular_and_cjk_part_videos_numbered_sequentially", func(t *testing.T) {
		entry := storage.Entry{ID: "/inbox/dir3", Name: "普通双视频合集", IsDir: true}
		files := []storage.Entry{
			{ID: "v1", Name: "01.mp4", Size: 200 * mb},
			{ID: "v2", Name: "完整正片.mp4", Size: 300 * mb},
		}
		plan, err := buildResourcePlan(context.Background(), entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if plan.NeedsReview || len(plan.Moves) != 2 || len(plan.ProtectedFiles) != 0 {
			t.Fatalf("expected CN multi-video numbered cleanly without protection, got needsReview=%v moves=%+v protected=%+v", plan.NeedsReview, plan.Moves, plan.ProtectedFiles)
		}
		byID := make(map[string]string, len(plan.Moves))
		for _, m := range plan.Moves {
			byID[m.Source.ID] = m.TargetName
		}
		if byID["v1"] != "01.mp4" || byID["v2"] != "完整正片.mp4" {
			t.Fatalf("unexpected targets: %+v", byID)
		}

		artPlan, err := buildResourcePlan(context.Background(), entry, files, "mixed", cfg, nil, nil, planOptions{
			Article: &articleSource{section: "国产原创区", category: "国产原创"},
		})
		if err != nil {
			t.Fatalf("buildResourcePlan(article) error = %v", err)
		}
		if artPlan.NeedsReview || len(artPlan.Moves) != 2 || len(artPlan.ProtectedFiles) != 0 {
			t.Fatalf("expected Article CN multi-video numbered cleanly, got %+v", artPlan)
		}

		// Irregular Chinese names ordered naturally without protection.
		irrEntry := storage.Entry{ID: "/inbox/irr", Name: "无规律合集", IsDir: true}
		irrFiles := []storage.Entry{
			{ID: "sunset", Name: "日落.mp4", Size: 180 * mb},
			{ID: "dawn", Name: "清晨.mp4", Size: 190 * mb},
		}
		irrPlan, err := buildResourcePlan(context.Background(), irrEntry, irrFiles, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan(irregular) error = %v", err)
		}
		if irrPlan.NeedsReview || len(irrPlan.ProtectedFiles) != 0 || len(irrPlan.Moves) != 2 {
			t.Fatalf("unexpected irregular plan: %+v", irrPlan)
		}
		if irrPlan.Moves[0].Source.ID != "sunset" || irrPlan.Moves[0].TargetName != "日落.mp4" ||
			irrPlan.Moves[1].Source.ID != "dawn" || irrPlan.Moves[1].TargetName != "清晨.mp4" {
			t.Fatalf("unexpected irregular keyword naming: %+v", irrPlan.Moves)
		}

		// CJK part suffixes (上/中/下) ordered logically as 01/02/03.
		cjkEntry := storage.Entry{ID: "/inbox/cjk", Name: "三部曲", IsDir: true}
		cjkFiles := []storage.Entry{
			{ID: "xia", Name: "JJ-下.mp4", Size: 150 * mb},
			{ID: "zhong", Name: "JJ-中.mp4", Size: 160 * mb},
			{ID: "shang", Name: "JJ-上.mp4", Size: 170 * mb},
		}
		cjkPlan, err := buildResourcePlan(context.Background(), cjkEntry, cjkFiles, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan(cjk parts) error = %v", err)
		}
		if cjkPlan.NeedsReview || len(cjkPlan.ProtectedFiles) != 0 || len(cjkPlan.Moves) != 3 {
			t.Fatalf("unexpected cjk part plan: %+v", cjkPlan)
		}
		if cjkPlan.Moves[0].Source.ID != "shang" || cjkPlan.Moves[0].TargetName != "01.mp4" ||
			cjkPlan.Moves[1].Source.ID != "zhong" || cjkPlan.Moves[1].TargetName != "02.mp4" ||
			cjkPlan.Moves[2].Source.ID != "xia" || cjkPlan.Moves[2].TargetName != "03.mp4" {
			t.Fatalf("unexpected cjk part ordering: %+v", cjkPlan.Moves)
		}
	})
}

func TestIsPromotionalAdNameExported(t *testing.T) {
	promo := []string{
		"台湾uu美少女直播 20年信誉保证服务全球.mp4",
		"社 區 最 新 情 報.mp4",
		"最 新 位 址 獲 取: 489155.com 收藏不迷路.txt",
		"聚 合 全 網 H 直 播.html",
	}
	for _, name := range promo {
		if !IsPromotionalAdName(name) {
			t.Errorf("IsPromotionalAdName(%q) = false, want true", name)
		}
	}
	normal := []string{
		"044.mp4",
		"489155.com@♦ 极品颜值尤物【迷人的猫老师】.mp4",
		"花絮.mp4",
		"SSIS-001.mp4",
	}
	for _, name := range normal {
		if IsPromotionalAdName(name) {
			t.Errorf("IsPromotionalAdName(%q) = true, want false", name)
		}
	}
}

func TestReviewProtectedFilesJSONAndRescrapePreservesPlanReason(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := context.Background()
	now := time.Unix(1736000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	cnInbox := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/cn")
	ms.ensurePath("/library/archive")

	// Folder with 2 serial qualifying videos + 1 unmatched subtitle -> unmatched subtitle protected, NeedsReview=true with plan.Reason.
	dir := ms.addDir(cnInbox, "普通双视频包", settledMtime)
	ms.addFile(dir, "01.mp4", 794*mb, settledMtime)
	ms.addFile(dir, "02.mp4", 596*mb, settledMtime)
	extraID := ms.addFile(dir, "99.chs.srt", 4096, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.CnInbox = "/inbox/cn"
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.ProtectUnknownFiles = true
	cfg.Categories = append(cfg.EffectiveCategories(), config.CategoryConfig{
		ID:         "arch",
		Name:       "只归档",
		Enabled:    true,
		Pipeline:   config.PipelineArchive,
		Scraper:    config.ScraperNone,
		LibraryDir: "/library/archive",
	})
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	// Verify buildReviewItemFromPlan sets explicit "[]" when empty and exact entries when non-empty.
	emptyRev := buildReviewItemFromPlan(config.BackendCD2, "/inbox/cn", storage.Entry{ID: dir, Name: "普通双视频包", IsDir: true}, "cn", nil, &resourcePlan{}, "")
	if emptyRev.ProtectedFilesJSON != "[]" {
		t.Fatalf("buildReviewItemFromPlan empty ProtectedFilesJSON = %q, want []", emptyRev.ProtectedFilesJSON)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	prep, err := eng.PrepareInboxItems(ctx, []InboxTargetItem{{
		InboxRef:   "/inbox/cn",
		SourceID:   dir,
		SourceName: "普通双视频包",
		IsDir:      true,
		RouteHint:  "cn",
	}}, false)
	if err != nil {
		t.Fatalf("PrepareInboxItems error = %v", err)
	}
	if prep.Prepared != 1 || len(prep.Items) != 1 {
		t.Fatalf("expected 1 prepared item, got %+v", prep)
	}
	initial := prep.Items[0]
	if initial.Reason == "" {
		t.Fatalf("expected non-empty initial reason for multi-video CN folder")
	}

	parseProtected := func(t *testing.T, raw string) []storage.Entry {
		t.Helper()
		var out []storage.Entry
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("unmarshal ProtectedFilesJSON (%q): %v", raw, err)
		}
		return out
	}

	// Verify both in-memory returned item and DB-reloaded item expose exact protected_files_json.
	protMem := parseProtected(t, initial.ProtectedFilesJSON)
	if len(protMem) != 1 || protMem[0].ID != extraID || protMem[0].Name != "99.chs.srt" || protMem[0].Size != 4096 {
		t.Fatalf("unexpected in-memory ProtectedFilesJSON = %+v", protMem)
	}
	loaded, err := database.GetReviewItem(ctx, initial.ID)
	if err != nil {
		t.Fatalf("GetReviewItem error = %v", err)
	}
	protBefore := parseProtected(t, loaded.ProtectedFilesJSON)
	if len(protBefore) != 1 || protBefore[0].ID != extraID || protBefore[0].Name != "99.chs.srt" || protBefore[0].Size != 4096 {
		t.Fatalf("unexpected DB-hydrated ProtectedFilesJSON = %+v", protBefore)
	}

	// Rescrape on non-scrape clean category with manual title MUST retain plan.Reason AND accurate ProtectedFilesJSON.
	rescrapedCN, err := eng.RescrapeReviewItemDetailed(ctx, loaded.ID, ReviewRescrapeOptions{
		PlanID:      loaded.PlanID,
		MediaType:   "cn",
		ManualTitle: "修订后的标题",
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(cn) error = %v", err)
	}
	if rescrapedCN.Reason == "" || !strings.Contains(rescrapedCN.Reason, "未配对字幕") {
		t.Fatalf("RescrapeReviewItemDetailed(cn) swallowed plan.Reason, got %q", rescrapedCN.Reason)
	}
	protAfterCN := parseProtected(t, rescrapedCN.ProtectedFilesJSON)
	if len(protAfterCN) != 1 || protAfterCN[0].ID != extraID || protAfterCN[0].Name != "99.chs.srt" {
		t.Fatalf("unexpected ProtectedFilesJSON after CN rescrape: %+v", protAfterCN)
	}

	// Switching to archive pipeline moves both qualifying videos -> ProtectedFilesJSON becomes explicit "[]" and Reason clears.
	rescrapedArch, err := eng.RescrapeReviewItemDetailed(ctx, rescrapedCN.ID, ReviewRescrapeOptions{
		PlanID:    rescrapedCN.PlanID,
		MediaType: "arch",
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(arch) error = %v", err)
	}
	if rescrapedArch.ProtectedFilesJSON != "[]" {
		t.Fatalf("expected explicit [] ProtectedFilesJSON after archive rescrape, got %q", rescrapedArch.ProtectedFilesJSON)
	}
	if rescrapedArch.Reason != "" {
		t.Fatalf("expected empty Reason after archive rescrape, got %q", rescrapedArch.Reason)
	}
}

func TestCNSerialKeywordFolderManualOverrideAndDuplicateSubtitles(t *testing.T) {
	const mb = int64(1024 * 1024)
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.ProtectUnknownFiles = true

	t.Run("folder_containing_companion_keyword_keeps_companion_suffix", func(t *testing.T) {
		entry := storage.Entry{ID: "/inbox/dir_kw", Name: "迷人的猫老师 幕后花絮合集", IsDir: true}
		files := []storage.Entry{
			{ID: "s1", Name: "01.mp4", Size: 200 * mb},
			{ID: "s2", Name: "02.mp4", Size: 210 * mb},
			{ID: "c_huaxu", Name: "花絮.mp4", Size: 120 * mb},
			{ID: "c_muhou", Name: "幕后.mp4", Size: 110 * mb},
			{ID: "c_sp", Name: "SP01.mkv", Size: 95 * mb},
			{ID: "c_exact", Name: "迷人的猫老师 幕后花絮合集.mp4", Size: 300 * mb},
		}
		plan, err := buildResourcePlan(context.Background(), entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if plan.NeedsReview || len(plan.ProtectedFiles) != 0 || len(plan.Moves) != 6 {
			t.Fatalf("unexpected plan: needsReview=%v moves=%+v protected=%+v", plan.NeedsReview, plan.Moves, plan.ProtectedFiles)
		}
		byID := make(map[string]string, len(plan.Moves))
		for _, m := range plan.Moves {
			byID[m.Source.ID] = m.TargetName
		}
		if byID["s1"] != "01.mp4" || byID["s2"] != "02.mp4" {
			t.Fatalf("serial targets = (%q, %q), want (01.mp4, 02.mp4)", byID["s1"], byID["s2"])
		}
		if byID["c_sp"] != "03.mkv" {
			t.Fatalf("c_sp target = %q, want 03.mkv", byID["c_sp"])
		}
		if byID["c_muhou"] != "幕后.mp4" {
			t.Fatalf("c_muhou target = %q, want 幕后.mp4", byID["c_muhou"])
		}
		if byID["c_huaxu"] != "花絮.mp4" {
			t.Fatalf("c_huaxu target = %q, want 花絮.mp4", byID["c_huaxu"])
		}
		if byID["c_exact"] != "04.mp4" {
			t.Fatalf("c_exact target = %q, want 04.mp4", byID["c_exact"])
		}
	})

	t.Run("manual_override_replaces_old_folder_prefix_in_companions", func(t *testing.T) {
		entry := storage.Entry{ID: "/inbox/dir_manual", Name: "迷人的猫老师 写真合集", IsDir: true}
		files := []storage.Entry{
			{ID: "s1", Name: "01.mp4", Size: 200 * mb},
			{ID: "s2", Name: "02.mp4", Size: 210 * mb},
			{ID: "c_prefixed", Name: "迷人的猫老师 写真合集 幕后花絮.mp4", Size: 150 * mb},
			{ID: "c_exact", Name: "489155.com@迷人的猫老师 写真合集.mp4", Size: 280 * mb},
			{ID: "c_short", Name: "花絮.mp4", Size: 100 * mb},
		}
		plan, err := buildResourcePlan(context.Background(), entry, files, "cn", cfg, nil, nil, planOptions{
			OverrideTitle: "全新精选合集",
		})
		if err != nil {
			t.Fatalf("buildResourcePlan(manualOverride) error = %v", err)
		}
		if plan.NeedsReview || len(plan.ProtectedFiles) != 0 || len(plan.Moves) != 5 {
			t.Fatalf("unexpected plan: needsReview=%v moves=%+v protected=%+v", plan.NeedsReview, plan.Moves, plan.ProtectedFiles)
		}
		if plan.CleanTitle != "全新精选合集" || plan.TargetDir != "/library/cn/全新精选合集" {
			t.Fatalf("unexpected override folder: CleanTitle=%q TargetDir=%q", plan.CleanTitle, plan.TargetDir)
		}
		byID := make(map[string]string, len(plan.Moves))
		for _, m := range plan.Moves {
			byID[m.Source.ID] = m.TargetName
		}
		if byID["s1"] != "01.mp4" || byID["s2"] != "02.mp4" {
			t.Fatalf("serial targets = (%q, %q), want (01.mp4, 02.mp4)", byID["s1"], byID["s2"])
		}
		if byID["c_exact"] != "03.mp4" {
			t.Fatalf("c_exact target = %q, want 03.mp4", byID["c_exact"])
		}
		if byID["c_short"] != "花絮.mp4" {
			t.Fatalf("c_short target = %q, want 花絮.mp4", byID["c_short"])
		}
		if byID["c_prefixed"] != "迷人的猫老师 写真合集 幕后花絮.mp4" {
			t.Fatalf("c_prefixed target = %q, want 迷人的猫老师 写真合集 幕后花絮.mp4", byID["c_prefixed"])
		}
	})

	t.Run("duplicate_same_language_subtitles_do_not_trigger_review", func(t *testing.T) {
		entry := storage.Entry{ID: "/inbox/dir_subs", Name: "迷人的猫老师 写真合集", IsDir: true}
		files := []storage.Entry{
			{ID: "s1", Name: "01.mp4", Size: 200 * mb},
			{ID: "s2", Name: "02.mp4", Size: 210 * mb},
			{ID: "sub1_big", Name: "01.chs.srt", Size: 16384},
			{ID: "sub1_small", Name: "01.sc.srt", Size: 8192},
			{ID: "sub2", Name: "02.zh.srt", Size: 10240},
		}
		for _, tc := range []struct {
			name      string
			routeHint string
			article   *articleSource
		}{
			{name: "cn_inbox", routeHint: "cn"},
			{name: "article_cn", routeHint: "mixed", article: &articleSource{section: "国产原创区", category: "国产原创"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				plan, err := buildResourcePlan(context.Background(), entry, files, tc.routeHint, cfg, nil, nil, planOptions{
					Article: tc.article,
				})
				if err != nil {
					t.Fatalf("buildResourcePlan error = %v", err)
				}
				if plan.NeedsReview || plan.Reason != "" {
					t.Fatalf("duplicate same-language subtitle must not trigger NeedsReview: needsReview=%v reason=%q", plan.NeedsReview, plan.Reason)
				}
				if len(plan.ProtectedFiles) != 0 {
					t.Fatalf("expected no protected files for superseded duplicate subtitle: protected=%+v", plan.ProtectedFiles)
				}
				if len(plan.Junk) != 1 || plan.Junk[0].ID != "sub1_small" {
					t.Fatalf("expected superseded smaller duplicate subtitle queued in plan.Junk, got junk=%+v", plan.Junk)
				}
				byID := make(map[string]string, len(plan.Moves))
				for _, m := range plan.Moves {
					byID[m.Source.ID] = m.TargetName
				}
				if byID["sub1_big"] != "01.chs.srt" {
					t.Fatalf("expected larger subtitle kept, got %q", byID["sub1_big"])
				}
				if _, movedSmall := byID["sub1_small"]; movedSmall {
					t.Fatalf("smaller duplicate subtitle must not be moved alongside larger one")
				}
				if byID["sub2"] != "02.zh.srt" {
					t.Fatalf("sub2 target = %q", byID["sub2"])
				}
			})
		}

		// Truly unmatched subtitle MUST still trigger NeedsReview and stay in ProtectedFiles.
		filesWithUnmatched := append(slices.Clone(files), storage.Entry{ID: "sub_orphan", Name: "99.chs.srt", Size: 4096})
		planOrphan, err := buildResourcePlan(context.Background(), entry, filesWithUnmatched, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan(orphan sub) error = %v", err)
		}
		if !planOrphan.NeedsReview || len(planOrphan.ProtectedFiles) != 1 || planOrphan.ProtectedFiles[0].ID != "sub_orphan" {
			t.Fatalf("truly unmatched subtitle must still trigger NeedsReview: needsReview=%v reason=%q protected=%+v", planOrphan.NeedsReview, planOrphan.Reason, planOrphan.ProtectedFiles)
		}
	})
}

func TestCNSerialDuplicateSubtitlesMoveDeletesSourceDirCleanly(t *testing.T) {
	ctx := context.Background()
	stamp := time.Unix(1736000000, 0)
	now := stamp.Add(time.Hour)

	writeSizedFile := func(t *testing.T, p string, size int64, body []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if len(body) > 0 {
			if err := os.WriteFile(p, body, 0o644); err != nil {
				t.Fatal(err)
			}
		} else {
			f, err := os.Create(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.Truncate(size); err != nil {
				_ = f.Close()
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chtimes(p, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("move_deletes_superseded_sub_and_removes_source_dir", func(t *testing.T) {
		root := t.TempDir()
		srcDir := filepath.Join(root, "inbox", "cn", "迷人的猫老师 写真合集")
		libRoot := filepath.Join(root, "library", "cn")
		if err := os.MkdirAll(libRoot, 0o755); err != nil {
			t.Fatal(err)
		}
		writeSizedFile(t, filepath.Join(srcDir, "01.mp4"), 2<<20, nil)
		writeSizedFile(t, filepath.Join(srcDir, "02.mp4"), 3<<20, nil)
		bigSub := []byte("1\n00:00:01,000 --> 00:00:03,000\n" + strings.Repeat("大字幕内容", 40) + "\n")
		smallSub := []byte("1\n00:00:01,000 --> 00:00:03,000\n小字幕\n")
		sub2 := []byte("1\n00:00:01,000 --> 00:00:03,000\n第二集字幕\n")
		writeSizedFile(t, filepath.Join(srcDir, "01.chs.srt"), 0, bigSub)
		writeSizedFile(t, filepath.Join(srcDir, "01.sc.srt"), 0, smallSub)
		writeSizedFile(t, filepath.Join(srcDir, "02.zh.srt"), 0, sub2)
		if err := os.Chtimes(srcDir, stamp, stamp); err != nil {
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
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 1
		cfg.Engine.ProtectUnknownFiles = true
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		dryRun := false
		rec, err := eng.RunOnce(ctx, &dryRun, "manual")
		if err != nil {
			t.Fatalf("RunOnce(move) error = %v", err)
		}
		if rec.CnCount != 1 || rec.ReviewCount != 0 {
			t.Fatalf("unexpected run stats: %+v", rec)
		}

		targetDir := filepath.Join(libRoot, "迷人的猫老师 写真合集")
		gotBig, err := os.ReadFile(filepath.Join(targetDir, "01.chs.srt"))
		if err != nil || string(gotBig) != string(bigSub) {
			t.Fatalf("expected larger subtitle moved into target library: got=%q err=%v", gotBig, err)
		}
		if _, err := os.Stat(filepath.Join(targetDir, "02.zh.srt")); err != nil {
			t.Fatalf("expected ep2 subtitle moved into target library: %v", err)
		}
		if _, err := os.Stat(filepath.Join(srcDir, "01.sc.srt")); !os.IsNotExist(err) {
			t.Fatalf("expected smaller duplicate subtitle 01.sc.srt deleted, stat err=%v", err)
		}
		if _, err := os.Stat(srcDir); !os.IsNotExist(err) {
			t.Fatalf("expected source dir completely removed, stat err=%v", err)
		}

		// Subsequent scan must find no residual empty directory and must NOT pollute review_queue.
		rec2, err := eng.RunOnce(ctx, &dryRun, "manual")
		if err != nil {
			t.Fatalf("second RunOnce error = %v", err)
		}
		if rec2.EntriesTotal != 0 || rec2.ReviewCount != 0 {
			t.Fatalf("second scan should see 0 entries and 0 reviews, got %+v", rec2)
		}
		reviews, err := database.ListReviewItems(ctx, "pending")
		if err != nil {
			t.Fatal(err)
		}
		if len(reviews) != 0 {
			t.Fatalf("expected clean review_queue, got %+v", reviews)
		}
	})

	t.Run("copy_mode_preserves_superseded_sub_and_source_dir", func(t *testing.T) {
		root := t.TempDir()
		srcDir := filepath.Join(root, "inbox", "cn", "迷人的猫老师 写真合集")
		libRoot := filepath.Join(root, "library", "cn")
		if err := os.MkdirAll(libRoot, 0o755); err != nil {
			t.Fatal(err)
		}
		writeSizedFile(t, filepath.Join(srcDir, "01.mp4"), 2<<20, nil)
		writeSizedFile(t, filepath.Join(srcDir, "02.mp4"), 3<<20, nil)
		bigSub := []byte("1\n00:00:01,000 --> 00:00:03,000\n" + strings.Repeat("大字幕内容", 40) + "\n")
		smallSub := []byte("1\n00:00:01,000 --> 00:00:03,000\n小字幕\n")
		writeSizedFile(t, filepath.Join(srcDir, "01.chs.srt"), 0, bigSub)
		writeSizedFile(t, filepath.Join(srcDir, "01.sc.srt"), 0, smallSub)
		if err := os.Chtimes(srcDir, stamp, stamp); err != nil {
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
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 1
		cfg.Engine.ProtectUnknownFiles = true
		cfg.Normalize()
		for i := range cfg.Categories {
			if cfg.Categories[i].ID == "cn" {
				cfg.Categories[i].OrganizeMode = config.OrganizeModeCopy
			}
		}
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		dryRun := false
		rec, err := eng.RunOnce(ctx, &dryRun, "manual")
		if err != nil || rec.CnCount != 1 {
			t.Fatalf("RunOnce(copy) = (%+v, %v)", rec, err)
		}
		if _, err := os.Stat(filepath.Join(srcDir, "01.sc.srt")); err != nil {
			t.Fatalf("copy mode must preserve 01.sc.srt in source dir, err=%v", err)
		}
		if _, err := os.Stat(filepath.Join(libRoot, "迷人的猫老师 写真合集", "01.chs.srt")); err != nil {
			t.Fatalf("copy mode must copy larger subtitle to target library, err=%v", err)
		}
	})

	t.Run("split_mode_move_cleans_superseded_sub_and_parent_dir", func(t *testing.T) {
		root := t.TempDir()
		packDir := filepath.Join(root, "inbox", "jav", "多部合集包")
		libRoot := filepath.Join(root, "library", "jav")
		if err := os.MkdirAll(libRoot, 0o755); err != nil {
			t.Fatal(err)
		}
		writeSizedFile(t, filepath.Join(packDir, "SSIS-001.mp4"), 2<<20, nil)
		writeSizedFile(t, filepath.Join(packDir, "SSIS-002.mp4"), 2<<20, nil)
		bigSub := []byte("1\n00:00:01,000 --> 00:00:03,000\n" + strings.Repeat("大字幕", 40) + "\n")
		smallSub := []byte("1\n00:00:01,000 --> 00:00:03,000\n小\n")
		writeSizedFile(t, filepath.Join(packDir, "SSIS-001.chs.srt"), 0, bigSub)
		writeSizedFile(t, filepath.Join(packDir, "SSIS-001.sc.srt"), 0, smallSub)
		if err := os.Chtimes(packDir, stamp, stamp); err != nil {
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
		cfg.JavInbox = "/inbox/jav"
		cfg.JavLibrary = "/library/jav"
		cfg.Scraper.Enabled = false
		cfg.Scraper.OnScrapeFail = config.OnScrapeFailFallbackNumber
		cfg.Cover.Enabled = false
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 1
		cfg.Engine.ProtectUnknownFiles = true
		cfg.Jav.KeepSubtitles = true
		cfg.Jav.DirTemplate = "{number}"
		cfg.Jav.FileTemplate = "{number}"
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		dryRun := false
		rec, err := eng.RunOnce(ctx, &dryRun, "manual")
		if err != nil {
			t.Fatalf("RunOnce(split move) error = %v", err)
		}
		if rec.JavCount != 2 || rec.ReviewCount != 0 {
			t.Fatalf("expected both split works ingested with 0 reviews, got %+v", rec)
		}
		gotBig, err := os.ReadFile(filepath.Join(libRoot, "SSIS-001", "SSIS-001.chs.srt"))
		if err != nil || string(gotBig) != string(bigSub) {
			t.Fatalf("expected larger subtitle moved into SSIS-001 dir: got=%q err=%v", gotBig, err)
		}
		if _, err := os.Stat(filepath.Join(packDir, "SSIS-001.sc.srt")); !os.IsNotExist(err) {
			t.Fatalf("expected superseded SSIS-001.sc.srt cleaned in split mode, stat err=%v", err)
		}
		if _, err := os.Stat(packDir); !os.IsNotExist(err) {
			t.Fatalf("expected split parent dir completely deleted, stat err=%v", err)
		}
	})
}
