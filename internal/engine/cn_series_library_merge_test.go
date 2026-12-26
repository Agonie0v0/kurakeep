package engine

import (
	"context"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestCNSeriesSingleFile_ExactUserNamingRules(t *testing.T) {
	ctx := t.Context()
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 10

	cases := []struct {
		rawName    string
		wantDir    string
		wantFile   string
		withSub    string
		wantSub    string
	}{
		{
			rawName:  "www.98T.la@丝足玩家V86.mp4",
			wantDir:  "/library/cn/丝足玩家",
			wantFile: "86.mp4",
			withSub:  "www.98T.la@丝足玩家V86.chs.srt",
			wantSub:  "86.chs.srt",
		},
		{
			rawName:  "www.98T.la@丝足玩家V85.mp4",
			wantDir:  "/library/cn/丝足玩家",
			wantFile: "85.mp4",
		},
		{
			rawName:  "www.98T.la@丝足玩家V6.MP4",
			wantDir:  "/library/cn/丝足玩家",
			wantFile: "06.mp4",
		},
		{
			rawName:  "www.98T.la@丝足玩家V9.MP4",
			wantDir:  "/library/cn/丝足玩家",
			wantFile: "09.mp4",
		},
		{
			rawName:  "www.98T.la@丝足玩家V77瑜伽人妻日常，锻炼后换上丝袜让主人玩弄.mp4",
			wantDir:  "/library/cn/丝足玩家",
			wantFile: "瑜伽人妻日常 锻炼后换上丝袜让主人玩弄.mp4",
		},
		{
			rawName:  "www.98T.la@丝足玩家V5这算不算顶级蜜大腿，你们喜欢嘛.mp4",
			wantDir:  "/library/cn/丝足玩家",
			wantFile: "这算不算顶级蜜大腿 你们喜欢嘛.mp4",
		},
	}

	for _, tc := range cases {
		t.Run(tc.rawName, func(t *testing.T) {
			entry := storage.Entry{ID: "/inbox/cn/" + tc.rawName, Name: tc.rawName, IsDir: false, Size: 120 << 20}
			files := []storage.Entry{entry}
			if tc.withSub != "" {
				files = append(files, storage.Entry{ID: "/inbox/cn/" + tc.withSub, Name: tc.withSub, IsDir: false, Size: 10 << 10})
			}

			plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
			if err != nil {
				t.Fatalf("buildResourcePlan(%s) error = %v", tc.rawName, err)
			}
			if plan.TargetDir != tc.wantDir {
				t.Fatalf("TargetDir = %q, want %q", plan.TargetDir, tc.wantDir)
			}
			if plan.CleanTitle != "丝足玩家" {
				t.Fatalf("CleanTitle = %q, want 丝足玩家", plan.CleanTitle)
			}
			var gotFiles []string
			for _, mv := range plan.Moves {
				gotFiles = append(gotFiles, mv.TargetRelPath())
			}
			wantFiles := []string{tc.wantFile}
			if tc.wantSub != "" {
				wantFiles = append(wantFiles, tc.wantSub)
			}
			if !slices.Equal(gotFiles, wantFiles) {
				t.Fatalf("Moves = %v, want %v", gotFiles, wantFiles)
			}
		})
	}
}

type listDirCountingClient struct {
	storage.Client
	listDirCalls map[string]int
}

func (c *listDirCountingClient) ListDir(ctx context.Context, dirID string) ([]storage.Entry, error) {
	if c.listDirCalls == nil {
		c.listDirCalls = make(map[string]int)
	}
	c.listDirCalls[dirID]++
	return c.Client.ListDir(ctx, dirID)
}

func TestCNLibraryMatch_ExistingFoldersPrefixAndCollisionGuard(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1737000000, 0).Unix()

	ms := newMockStorage(config.BackendCD2)
	libRoot := ms.ensurePath("/library/cn")
	sizuDir := ms.addDir(libRoot, "丝足玩家", now)
	ms.addFile(sizuDir, "01.mp4", 100<<20, now)
	ms.addFile(sizuDir, "86.mp4", 100<<20, now)
	ms.addDir(libRoot, "丝足玩家V84", now) // Legacy single-episode folder: must NEVER accept V85!
	ms.addDir(libRoot, "学妹", now)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 10

	counter := &listDirCountingClient{Client: ms}
	matcher := newCleanTargetMatcher(counter, cfg, nil)

	planOne := func(rawName string) *resourcePlan {
		t.Helper()
		ent := storage.Entry{ID: "/inbox/cn/" + rawName, Name: rawName, IsDir: false, Size: 120 << 20}
		p, err := buildResourcePlan(ctx, ent, []storage.Entry{ent}, "cn", cfg, nil, nil, planOptions{
			CleanMatcher: matcher,
		})
		if err != nil {
			t.Fatalf("buildResourcePlan(%s) error = %v", rawName, err)
		}
		return p
	}

	// 1. Existing folder prefix + independent keyword -> /library/cn/丝足玩家/黑丝自拍.mp4
	p1 := planOne("丝足玩家 黑丝自拍.mp4")
	if p1.TargetDir != "/library/cn/丝足玩家" || len(p1.Moves) != 1 || p1.Moves[0].TargetName != "黑丝自拍.mp4" {
		t.Fatalf("case 1 got dir=%q moves=%+v, want /library/cn/丝足玩家 / 黑丝自拍.mp4", p1.TargetDir, p1.Moves)
	}

	// 2. Same title without episode number -> /library/cn/丝足玩家/02.mp4 (skips existing 01.mp4)
	p2 := planOne("丝足玩家.mp4")
	if p2.TargetDir != "/library/cn/丝足玩家" || len(p2.Moves) != 1 || p2.Moves[0].TargetName != "02.mp4" {
		t.Fatalf("case 2 got dir=%q moves=%+v, want /library/cn/丝足玩家 / 02.mp4", p2.TargetDir, p2.Moves)
	}

	// 2b. Second untitled same-folder video in same batch -> 03.mp4 (skips batch-reserved 02.mp4)
	p2b := planOne("絲足玩家.mp4")
	if p2b.TargetDir != "/library/cn/丝足玩家" || len(p2b.Moves) != 1 || p2b.Moves[0].TargetName != "03.mp4" {
		t.Fatalf("case 2b got dir=%q moves=%+v, want /library/cn/丝足玩家 / 03.mp4", p2b.TargetDir, p2b.Moves)
	}

	// 3. Explicit episode V85 -> /library/cn/丝足玩家/85.mp4 (NEVER merged into legacy 丝足玩家V84)
	p3 := planOne("丝足玩家V85.mp4")
	if p3.TargetDir != "/library/cn/丝足玩家" || len(p3.Moves) != 1 || p3.Moves[0].TargetName != "85.mp4" {
		t.Fatalf("case 3 got dir=%q moves=%+v, want /library/cn/丝足玩家 / 85.mp4", p3.TargetDir, p3.Moves)
	}

	// 4. Substring "学妹" inside title -> NEVER falsely merged into /library/cn/学妹
	p4 := planOne("糖心Vlog 梓怡学妹 圣诞特辑.mp4")
	if p4.TargetDir == "/library/cn/学妹" {
		t.Fatalf("case 4 falsely merged into /library/cn/学妹: dir=%q moves=%+v", p4.TargetDir, p4.Moves)
	}

	// 5. Prefix "学妹" followed by separator -> merges into existing /library/cn/学妹/卧室自拍.mp4
	p5 := planOne("学妹 卧室自拍.mp4")
	if p5.TargetDir != "/library/cn/学妹" || len(p5.Moves) != 1 || p5.Moves[0].TargetName != "卧室自拍.mp4" {
		t.Fatalf("case 5 got dir=%q moves=%+v, want /library/cn/学妹 / 卧室自拍.mp4", p5.TargetDir, p5.Moves)
	}

	// Verify library root was listed at most ONCE across the whole batch (quota protection).
	if got := counter.listDirCalls["/library/cn"]; got != 1 {
		t.Fatalf("ListDir(/library/cn) called %d times, want 1", got)
	}
	if got := counter.listDirCalls["/library/cn/丝足玩家"]; got != 1 {
		t.Fatalf("ListDir(/library/cn/丝足玩家) called %d times, want 1", got)
	}
}

func TestCNBatchPrecluster_BrandClusterAndGenericPrefixGuard(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1737000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	ms := newMockStorage(config.BackendCD2)
	cnInbox := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/cn")

	f1 := ms.addFile(cnInbox, "www.98T.la@糖心Vlog【萌宅卡】12.24新作【圣诞特辑】测试A.mp4", 120<<20, settled)
	f2 := ms.addFile(cnInbox, "www.98T.la@糖心Vlog【梓怡学妹】12.24新作【圣诞特辑】测试B.mp4", 125<<20, settled)
	f3 := ms.addFile(cnInbox, "极品 身材热舞.mp4", 130<<20, settled)
	f4 := ms.addFile(cnInbox, "极品 黑丝诱惑.mp4", 135<<20, settled)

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
		c.Engine.DuplicateIntercept = true
	})

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	targets := []InboxTargetItem{
		{SourceID: f1, SourceName: path.Base(f1), InboxRef: "/inbox/cn", RouteHint: "cn", Size: 120 << 20, Mtime: settled},
		{SourceID: f2, SourceName: path.Base(f2), InboxRef: "/inbox/cn", RouteHint: "cn", Size: 125 << 20, Mtime: settled},
		{SourceID: f3, SourceName: path.Base(f3), InboxRef: "/inbox/cn", RouteHint: "cn", Size: 130 << 20, Mtime: settled},
		{SourceID: f4, SourceName: path.Base(f4), InboxRef: "/inbox/cn", RouteHint: "cn", Size: 135 << 20, Mtime: settled},
	}

	res, err := eng.OrganizeInboxItems(ctx, targets, false, false)
	if err != nil {
		t.Fatalf("OrganizeInboxItems error = %v", err)
	}
	if !res.OK || res.Approved != 4 || res.Failed != 0 {
		t.Fatalf("OrganizeInboxItems = (ok=%v approved=%d failed=%d errs=%v), want 4 approved", res.OK, res.Approved, res.Failed, res.Errors)
	}

	// Brand cluster: both 糖心Vlog videos must land in /library/cn/糖心Vlog with independent keyword filenames.
	tangxinFiles := testNames(ms.listChildrenByPath("/library/cn/糖心Vlog"))
	if len(tangxinFiles) != 2 {
		t.Fatalf("/library/cn/糖心Vlog files = %v, want 2 files", tangxinFiles)
	}
	var hasA, hasB bool
	for _, name := range tangxinFiles {
		if strings.Contains(name, "萌宅卡") && strings.Contains(name, "测试A") && !strings.Contains(name, "糖心Vlog") {
			hasA = true
		}
		if strings.Contains(name, "梓怡学妹") && strings.Contains(name, "测试B") && !strings.Contains(name, "糖心Vlog") {
			hasB = true
		}
	}
	if !hasA || !hasB {
		t.Fatalf("expected stripped independent keyword filenames inside /library/cn/糖心Vlog, got %v", tangxinFiles)
	}

	// Generic adjective prefix "极品": must NEVER be merged into /library/cn/极品!
	if got := testNames(ms.listChildrenByPath("/library/cn/极品")); len(got) != 0 {
		t.Fatalf("generic prefix 极品 must NOT become a merge folder, got files %v", got)
	}
	libDirs := testNames(ms.listChildrenByPath("/library/cn"))
	if !slices.Contains(libDirs, "极品 身材热舞") || !slices.Contains(libDirs, "极品 黑丝诱惑") {
		t.Fatalf("expected independent folders for 极品 videos, got /library/cn dirs = %v", libDirs)
	}
}

func TestCNSeriesArticleBatchAssignAndApprove_WithDuplicateIntercept(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1737000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	ms := newMockOfflineUploadStorage(config.Backend115)
	articleRoot := ms.ensurePath("/Article")
	section := ms.addDir(articleRoot, "国产原创", settled)
	leaf := ms.addDir(section, "未分类目录", settled)
	ms.ensurePath("/library/cn")

	rawNames := []string{
		"www.98T.la@丝足玩家V60.mp4",
		"www.98T.la@丝足玩家V61.mp4",
		"www.98T.la@丝足玩家V84.mp4",
		"www.98T.la@丝足玩家V85.mp4",
		"www.98T.la@丝足玩家V86.mp4",
		"www.98T.la@丝足玩家V77瑜伽人妻日常，锻炼后换上丝袜让主人玩弄.mp4",
	}
	for i, name := range rawNames {
		ms.addFile(leaf, name, int64(120+i)<<20, settled)
	}

	database := newTestDB(t)
	saveEngineTestConfig(t, database, ms.mockStorage, func(c *config.AppConfig) {
		c.Backend = config.Backend115
		c.CnInbox, c.JavInbox, c.JavLibrary = "", "", ""
		c.CnLibrary = "/library/cn"
		c.Article.Inbox = articleRoot
		c.Article.Rules = nil // Unmapped -> scans into review queue as unclassified draft
		c.Cover.Enabled = false
		c.Engine.DryRun = false
		c.Engine.MinVideoMB = 10
		c.Engine.MaxItemsPerRun = 20
		c.Engine.DuplicateIntercept = true
	})

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	scanned, _, pending, err := eng.ScanToWorkbenchDetailed(ctx)
	if err != nil || scanned != 6 || len(pending) != 6 {
		t.Fatalf("ScanToWorkbenchDetailed = (scanned=%d, pending=%d, err=%v), want 6", scanned, len(pending), err)
	}

	ids := make([]int64, 0, len(pending))
	for _, it := range pending {
		ids = append(ids, it.ID)
	}

	// Batch assign all 6 items to "cn".
	if _, err := eng.StartBatchAssignReviewAsync(ids, "cn", ""); err != nil {
		t.Fatalf("StartBatchAssignReviewAsync error = %v", err)
	}
	doneSnap := waitBgTaskDone(t, eng, BgKindReviewBatchAssign, 10*time.Second)
	if doneSnap.Status != BgTaskDone || doneSnap.Succeeded != 6 || doneSnap.Failed != 0 {
		t.Fatalf("batch assign finished = %+v, want 6 succeeded", doneSnap)
	}

	updated, err := database.ListReviewItems(ctx, "pending")
	if err != nil || len(updated) != 6 {
		t.Fatalf("ListReviewItems after batch assign = (%d, %v)", len(updated), err)
	}
	planIDs := make(map[int64]int64, len(updated))
	for _, it := range updated {
		if it.PreviewTargetDir != "/library/cn/丝足玩家" {
			t.Fatalf("item %q PreviewTargetDir = %q, want /library/cn/丝足玩家", it.SourceName, it.PreviewTargetDir)
		}
		if strings.Contains(it.Reason, "重复") {
			t.Fatalf("distinct episode %q should not trigger duplicate warning: %q", it.SourceName, it.Reason)
		}
		planIDs[it.ID] = it.PlanID
	}

	// Batch approve all 6 items -> all land in ONE /library/cn/丝足玩家 folder without false duplicate blocks.
	approved, failed, errs := eng.ApproveReviewBatchVersions(ctx, ids, false, planIDs)
	if approved != 6 || failed != 0 || len(errs) != 0 {
		t.Fatalf("ApproveReviewBatchVersions = (approved=%d, failed=%d, errs=%v), want 6 approved", approved, failed, errs)
	}

	libDirs := testNames(ms.listChildrenByPath("/library/cn"))
	if !slices.Equal(libDirs, []string{"丝足玩家"}) {
		t.Fatalf("/library/cn dirs = %v, want single folder [丝足玩家]", libDirs)
	}
	gotSeriesFiles := testNames(ms.listChildrenByPath("/library/cn/丝足玩家"))
	wantSeriesFiles := []string{
		"60.mp4",
		"61.mp4",
		"84.mp4",
		"85.mp4",
		"86.mp4",
		"瑜伽人妻日常 锻炼后换上丝袜让主人玩弄.mp4",
	}
	slices.Sort(wantSeriesFiles)
	if !slices.Equal(gotSeriesFiles, wantSeriesFiles) {
		t.Fatalf("/library/cn/丝足玩家 files = %v, want %v", gotSeriesFiles, wantSeriesFiles)
	}

	// Re-deliver duplicate V86 AND a brand-new episode V87: V86 must be intercepted as duplicate, V87 must NOT.
	dupV86ID := ms.addFile(leaf, "www.98T.la@丝足玩家V86.mp4", 125<<20, settled)
	newV87ID := ms.addFile(leaf, "www.98T.la@丝足玩家V87.mp4", 126<<20, settled)
	_, _, pending2, err := eng.ScanToWorkbenchDetailed(ctx)
	if err != nil || len(pending2) != 2 {
		t.Fatalf("Scan #2 = (pending=%d, err=%v), want 2", len(pending2), err)
	}

	var dupRevID, newRevID int64
	for _, it := range pending2 {
		switch it.SourceID {
		case dupV86ID:
			dupRevID = it.ID
		case newV87ID:
			newRevID = it.ID
		}
	}
	if dupRevID == 0 || newRevID == 0 {
		t.Fatalf("missing rescanned items: pending2=%+v", pending2)
	}

	if _, err := eng.StartBatchAssignReviewAsync([]int64{dupRevID, newRevID}, "cn", ""); err != nil {
		t.Fatalf("StartBatchAssignReviewAsync #2 error = %v", err)
	}
	doneSnap2 := waitBgTaskDone(t, eng, BgKindReviewBatchAssign, 10*time.Second)
	if doneSnap2.Status != BgTaskDone || doneSnap2.Succeeded != 2 {
		t.Fatalf("batch assign #2 finished = %+v", doneSnap2)
	}

	dupItem, err := database.GetReviewItem(ctx, dupRevID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dupItem.Reason, "命中库内疑似重复") {
		t.Fatalf("duplicate V86 should be intercepted by DuplicateIntercept, got Reason=%q", dupItem.Reason)
	}

	newItem, err := database.GetReviewItem(ctx, newRevID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(newItem.Reason, "命中库内疑似重复") {
		t.Fatalf("new episode V87 must NOT be intercepted as duplicate, got Reason=%q", newItem.Reason)
	}
	if newItem.PreviewTargetDir != "/library/cn/丝足玩家" || !strings.Contains(newItem.PreviewFilesJSON, "87.mp4") {
		t.Fatalf("new episode V87 preview = dir:%q files:%s, want /library/cn/丝足玩家 + 87.mp4", newItem.PreviewTargetDir, newItem.PreviewFilesJSON)
	}
}

func TestCNMultiVideoFolder_MixedPureEpisodeAndSubtitleKeywords(t *testing.T) {
	ctx := t.Context()
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 10

	entry := storage.Entry{ID: "/inbox/cn/丝足玩家", Name: "丝足玩家", IsDir: true}
	files := []storage.Entry{
		{ID: "/inbox/cn/丝足玩家/www.98T.la@丝足玩家V86.mp4", Name: "www.98T.la@丝足玩家V86.mp4", Size: 120 << 20},
		{ID: "/inbox/cn/丝足玩家/www.98T.la@丝足玩家V85.mp4", Name: "www.98T.la@丝足玩家V85.mp4", Size: 110 << 20},
		{ID: "/inbox/cn/丝足玩家/www.98T.la@丝足玩家V77瑜伽人妻日常.mp4", Name: "www.98T.la@丝足玩家V77瑜伽人妻日常.mp4", Size: 130 << 20},
	}

	plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
	if err != nil {
		t.Fatalf("buildResourcePlan error = %v", err)
	}
	if plan.TargetDir != "/library/cn/丝足玩家" {
		t.Fatalf("TargetDir = %q, want /library/cn/丝足玩家", plan.TargetDir)
	}

	gotBySrc := make(map[string]string, len(plan.Moves))
	for _, mv := range plan.Moves {
		gotBySrc[mv.Source.Name] = mv.TargetRelPath()
	}
	if gotBySrc["www.98T.la@丝足玩家V85.mp4"] != "01.mp4" {
		t.Fatalf("V85 target = %q, want 01.mp4 (all=%v)", gotBySrc["www.98T.la@丝足玩家V85.mp4"], gotBySrc)
	}
	if gotBySrc["www.98T.la@丝足玩家V86.mp4"] != "02.mp4" {
		t.Fatalf("V86 target = %q, want 02.mp4 (all=%v)", gotBySrc["www.98T.la@丝足玩家V86.mp4"], gotBySrc)
	}
	if gotBySrc["www.98T.la@丝足玩家V77瑜伽人妻日常.mp4"] != "瑜伽人妻日常.mp4" {
		t.Fatalf("V77 subtitle target = %q, want 瑜伽人妻日常.mp4 (all=%v)", gotBySrc["www.98T.la@丝足玩家V77瑜伽人妻日常.mp4"], gotBySrc)
	}
}

func TestDanglingChineseParticleGuard_BunnyUmiAndAllowlist(t *testing.T) {
	ctx := t.Context()

	t.Run("particle_classifier", func(t *testing.T) {
		shouldBlock := []string{
			"的白虎小穴被 MaximoGarcia 的巨屌撑爆了",
			"与国外网黄 Danipapiparejo 8.29号的合拍",
			"與國外網黃合拍",
			"和 ASIAXXXTOUR 9.17号的合拍",
			"和闺蜜一起自拍",
			"跟榜一大哥酒店约会",
			"被黑人狂操",
			"把主人伺候得很舒服",
			"遭强行内射",
			"给粉丝的福利",
			"讓主人玩弄",
			"替闺蜜还债",
			"向主人求饶",
			"之夜特别篇",
		}
		for _, s := range shouldBlock {
			if !startsWithDanglingChineseParticle(s) {
				t.Errorf("startsWithDanglingChineseParticle(%q) = false, want true", s)
			}
		}

		shouldAllow := []string{
			"和服少女写真",
			"和平精英cos",
			"和风温泉旅馆",
			"我的老师第二部",
			"这一次是大屁屁的猛烈撞击",
			"糖心Vlog 圣诞特辑",
			"萌宅卡 圣诞特辑",
			"卧室自拍",
			"向日葵女孩",
			"瑜伽人妻日常 锻炼后换上丝袜让主人玩弄",
		}
		for _, s := range shouldAllow {
			if startsWithDanglingChineseParticle(s) {
				t.Errorf("startsWithDanglingChineseParticle(%q) = true, want false", s)
			}
		}
	})

	t.Run("loose_batch_precluster_bunnyumi_samples", func(t *testing.T) {
		now := time.Unix(1737000000, 0)
		settled := now.Add(-30 * time.Minute).Unix()

		ms := newMockStorage(config.BackendCD2)
		cnInbox := ms.ensurePath("/inbox/cn")
		ms.ensurePath("/library/cn")

		rawNames := []string{
			"www.98T.la@BunnyUmi-与国外网黄【Danipapiparejo】8.29号的合拍.mp4",
			"www.98T.la@BunnyUmi-和【ASIAXXXTOUR】9.17号的合拍.mp4",
			"www.98T.la@BunnyUmi-4k的白虎小穴被【MaximoGarcia】的巨屌撑爆了.mp4",
			"www.98T.la@BunnyUmi-和服少女温泉自拍.mp4",
		}
		var targets []InboxTargetItem
		for i, name := range rawNames {
			id := ms.addFile(cnInbox, name, int64(120+i)<<20, settled)
			targets = append(targets, InboxTargetItem{
				SourceID:   id,
				SourceName: name,
				InboxRef:   "/inbox/cn",
				RouteHint:  "cn",
				Size:       int64(120+i) << 20,
				Mtime:      settled,
			})
		}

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

		res, err := eng.OrganizeInboxItems(ctx, targets, false, false)
		if err != nil {
			t.Fatalf("OrganizeInboxItems error = %v", err)
		}
		if !res.OK || res.Approved != 4 || res.Failed != 0 {
			t.Fatalf("OrganizeInboxItems = (ok=%v approved=%d failed=%d errs=%v), want 4 approved", res.OK, res.Approved, res.Failed, res.Errors)
		}

		gotFiles := testNames(ms.listChildrenByPath("/library/cn/BunnyUmi"))
		if len(gotFiles) != 4 {
			t.Fatalf("/library/cn/BunnyUmi files = %v, want 4 files", gotFiles)
		}
		var hasYu, hasHe, hasDe, hasKimono bool
		for _, f := range gotFiles {
			switch {
			case strings.Contains(f, "Danipapiparejo"):
				if !strings.HasPrefix(f, "BunnyUmi") {
					t.Fatalf("expected BunnyUmi prefix preserved for 与-particle sample, got %q", f)
				}
				hasYu = true
			case strings.Contains(f, "ASIAXXXTOUR"):
				if !strings.HasPrefix(f, "BunnyUmi") {
					t.Fatalf("expected BunnyUmi prefix preserved for 和-particle sample, got %q", f)
				}
				hasHe = true
			case strings.Contains(f, "MaximoGarcia"):
				if !strings.HasPrefix(f, "BunnyUmi") {
					t.Fatalf("expected BunnyUmi prefix preserved for 的-particle sample, got %q", f)
				}
				hasDe = true
			case strings.Contains(f, "和服少女"):
				if strings.HasPrefix(f, "BunnyUmi") {
					t.Fatalf("expected normal lexical word 和服少女 to strip BunnyUmi prefix, got %q", f)
				}
				hasKimono = true
			}
		}
		if !hasYu || !hasHe || !hasDe || !hasKimono {
			t.Fatalf("missing expected files in /library/cn/BunnyUmi: %v", gotFiles)
		}
	})

	t.Run("multi_video_folder_strip_prefix_guard", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.CnLibrary = "/library/cn"
		cfg.Engine.MinVideoMB = 10

		entry := storage.Entry{ID: "/inbox/cn/BunnyUmi", Name: "BunnyUmi", IsDir: true}
		files := []storage.Entry{
			{ID: "/inbox/cn/BunnyUmi/1.mp4", Name: "www.98T.la@BunnyUmi-与国外网黄【Danipapiparejo】8.29号的合拍.mp4", Size: 120 << 20},
			{ID: "/inbox/cn/BunnyUmi/2.mp4", Name: "www.98T.la@BunnyUmi-和【ASIAXXXTOUR】9.17号的合拍.mp4", Size: 121 << 20},
			{ID: "/inbox/cn/BunnyUmi/3.mp4", Name: "www.98T.la@BunnyUmi-4k的白虎小穴被【MaximoGarcia】的巨屌撑爆了.mp4", Size: 122 << 20},
			{ID: "/inbox/cn/BunnyUmi/4.mp4", Name: "www.98T.la@BunnyUmi-和服少女温泉自拍.mp4", Size: 123 << 20},
			{ID: "/inbox/cn/BunnyUmi/5.mp4", Name: "www.98T.la@BunnyUmi-我的老师第二部.mp4", Size: 124 << 20},
		}

		plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if plan.TargetDir != "/library/cn/BunnyUmi" {
			t.Fatalf("TargetDir = %q, want /library/cn/BunnyUmi", plan.TargetDir)
		}

		gotByID := make(map[string]string, len(plan.Moves))
		for _, mv := range plan.Moves {
			gotByID[mv.Source.ID] = mv.TargetName
		}
		for _, id := range []string{"/inbox/cn/BunnyUmi/1.mp4", "/inbox/cn/BunnyUmi/2.mp4", "/inbox/cn/BunnyUmi/3.mp4"} {
			if !strings.HasPrefix(gotByID[id], "BunnyUmi") {
				t.Fatalf("file %s target = %q, want BunnyUmi prefix preserved", id, gotByID[id])
			}
		}
		if gotByID["/inbox/cn/BunnyUmi/4.mp4"] != "和服少女温泉自拍.mp4" {
			t.Fatalf("和服少女 target = %q, want 和服少女温泉自拍.mp4", gotByID["/inbox/cn/BunnyUmi/4.mp4"])
		}
		if gotByID["/inbox/cn/BunnyUmi/5.mp4"] != "我的老师第二部.mp4" {
			t.Fatalf("我的老师第二部 target = %q, want 我的老师第二部.mp4", gotByID["/inbox/cn/BunnyUmi/5.mp4"])
		}
	})
}
