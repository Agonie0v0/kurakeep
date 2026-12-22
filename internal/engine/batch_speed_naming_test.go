package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// batchMockStorage wraps mockStorage with FileBatchRenameClient (on 115) and FileBatchMoveClient (on 115 & CD2)
// and tracks ListDir/BatchRename/BatchMove call counts for speed & safety assertions.
type batchMockStorage struct {
	*mockStorage
	batchRenameCalls []map[string]string
	batchMoveCalls   [][]string
	listDirCounts    map[string]int
	cd2ReturnPaths   bool
	onBeforeListDir  func(dirID string)
}

func newBatchMockStorage(backend string) *batchMockStorage {
	return &batchMockStorage{
		mockStorage:   newMockStorage(backend),
		listDirCounts: make(map[string]int),
	}
}

func (b *batchMockStorage) ListDir(ctx context.Context, dirID string) ([]storage.Entry, error) {
	b.mu.Lock()
	b.listDirCounts[dirID]++
	hook := b.onBeforeListDir
	b.mu.Unlock()
	if hook != nil {
		hook(dirID)
	}
	return b.mockStorage.ListDir(ctx, dirID)
}

func (b *batchMockStorage) BatchRename(ctx context.Context, renames map[string]string, pacer *storage.Pacer) error {
	if err := pacer.Act(ctx, fmt.Sprintf("批量重命名 %d 个文件", len(renames))); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	cp := make(map[string]string, len(renames))
	for k, v := range renames {
		cp[k] = v
	}
	b.batchRenameCalls = append(b.batchRenameCalls, cp)
	if pacer != nil && pacer.DryRun {
		return nil
	}
	for id, newName := range renames {
		n, ok := b.nodes[id]
		if !ok {
			return &storage.StopRunError{Message: "batch rename missing id: " + id}
		}
		n.name = newName
		if b.backend == config.BackendCD2 {
			newID := joinCD2ChildPath(n.parentID, newName)
			delete(b.nodes, id)
			n.id = newID
			b.nodes[newID] = n
		}
	}
	return nil
}

func (b *batchMockStorage) BatchMove(ctx context.Context, ids []string, targetDirID string, pacer *storage.Pacer) (map[string]string, error) {
	if err := pacer.Act(ctx, fmt.Sprintf("批量移动 %d 个文件 -> %s", len(ids), targetDirID)); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.batchMoveCalls = append(b.batchMoveCalls, slices.Clone(ids))
	res := make(map[string]string, len(ids))
	if pacer != nil && pacer.DryRun {
		if b.backend == config.Backend115 {
			for _, id := range ids {
				res[id] = id
			}
		}
		return res, nil
	}
	if targetNode, ok := b.nodes[targetDirID]; !ok || !targetNode.isDir {
		return nil, &storage.StopRunError{Message: "batch move target dir not found: " + targetDirID}
	}
	for _, id := range ids {
		n, ok := b.nodes[id]
		if !ok {
			return nil, &storage.StopRunError{Message: "batch move missing id: " + id}
		}
		n.parentID = targetDirID
		if b.backend == config.BackendCD2 {
			newID := joinCD2ChildPath(targetDirID, n.name)
			delete(b.nodes, id)
			n.id = newID
			b.nodes[newID] = n
			if b.cd2ReturnPaths {
				res[id] = newID
			}
		} else {
			res[id] = id
		}
	}
	return res, nil
}

// cd2BatchOnlyStorage mimics real Cd2Client: implements FileBatchMoveClient + FileMovePathClient, NOT FileBatchRenameClient.
type cd2BatchOnlyStorage struct {
	*mockStorage
	batchMoveCalls [][]string
	listDirCounts  map[string]int
	returnPaths    bool
}

func newCD2BatchOnlyStorage(returnPaths bool) *cd2BatchOnlyStorage {
	return &cd2BatchOnlyStorage{
		mockStorage:   newMockStorage(config.BackendCD2),
		listDirCounts: make(map[string]int),
		returnPaths:   returnPaths,
	}
}

func (c *cd2BatchOnlyStorage) ListDir(ctx context.Context, dirID string) ([]storage.Entry, error) {
	c.mu.Lock()
	c.listDirCounts[dirID]++
	c.mu.Unlock()
	return c.mockStorage.ListDir(ctx, dirID)
}

func (c *cd2BatchOnlyStorage) BatchMove(ctx context.Context, ids []string, targetDirID string, pacer *storage.Pacer) (map[string]string, error) {
	if err := pacer.Act(ctx, fmt.Sprintf("批量移动 %d 个文件 -> %s", len(ids), targetDirID)); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.batchMoveCalls = append(c.batchMoveCalls, slices.Clone(ids))
	if len(ids) >= 2 {
		firstParent := path.Dir(ids[0])
		for _, id := range ids[1:] {
			if path.Dir(id) != firstParent {
				return nil, &storage.StopRunError{Message: "CD2 批量移动失败: are not in the same parent"}
			}
		}
	}
	res := make(map[string]string, len(ids))
	if pacer != nil && pacer.DryRun {
		return res, nil
	}
	for _, id := range ids {
		n, ok := c.nodes[id]
		if !ok {
			return nil, &storage.StopRunError{Message: "batch move missing id: " + id}
		}
		n.parentID = targetDirID
		newID := joinCD2ChildPath(targetDirID, n.name)
		delete(c.nodes, id)
		n.id = newID
		c.nodes[newID] = n
		if c.returnPaths {
			res[id] = newID
		}
	}
	return res, nil
}

func TestCNSequentialNaming_100PlusSingleSubAndSandbox(t *testing.T) {
	const mb = int64(1024 * 1024)
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.ProtectUnknownFiles = true

	t.Run("100_plus_serial_uses_3_digit_padding", func(t *testing.T) {
		entry := storage.Entry{ID: "/inbox/cn/百集大合集", Name: "百集大合集", IsDir: true}
		files := make([]storage.Entry, 0, 102)
		for i := 1; i <= 100; i++ {
			files = append(files, storage.Entry{
				ID:   fmt.Sprintf("v-%03d", i),
				Name: fmt.Sprintf("EP%03d.mp4", i+10),
				Size: 100 * mb,
			})
		}
		files = append(files, storage.Entry{ID: "bonus", Name: "花絮.mkv", Size: 80 * mb})
		plan, err := buildResourcePlan(t.Context(), entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if len(plan.Moves) != 101 {
			t.Fatalf("len(Moves) = %d, want 101", len(plan.Moves))
		}
		if plan.Moves[0].TargetName != "001.mp4" || plan.Moves[99].TargetName != "100.mp4" || plan.Moves[100].TargetName != "花絮.mkv" {
			t.Fatalf("unexpected 3-digit targets: first=%q 100th=%q last=%q", plan.Moves[0].TargetName, plan.Moves[99].TargetName, plan.Moves[100].TargetName)
		}
	})

	t.Run("mixed_creator_folder_keeps_keywords_with_tech_tags_and_numbers_hashes_serials", func(t *testing.T) {
		entry := storage.Entry{ID: "/inbox/cn/OnlyFans博主合集", Name: "OnlyFans博主合集", IsDir: true}
		files := []storage.Entry{
			{ID: "h1", Name: "0h22jsrtbpem31p3ht7a7_source_3840x2160_ahq-12.mp4", Size: 200 * mb},
			{ID: "h2", Name: "0hg3k0d30fernzdzuquiq_source.mp4", Size: 210 * mb},
			{ID: "n1", Name: "1.mp4", Size: 180 * mb},
			{ID: "kw1", Name: "1被吃 绑架强制.mp4", Size: 220 * mb},
			{ID: "kw2", Name: "2.8私信 萝卜插入双洞（AI增强4K）.mp4", Size: 260 * mb},
			{ID: "sub_kw2", Name: "2.8私信 萝卜插入双洞（AI增强4K）.chs.srt", Size: 4096},
		}
		plan, err := buildResourcePlan(t.Context(), entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if plan.NeedsReview || len(plan.ProtectedFiles) != 0 || len(plan.Moves) != 6 {
			t.Fatalf("unexpected plan: needsReview=%v moves=%+v protected=%+v", plan.NeedsReview, plan.Moves, plan.ProtectedFiles)
		}
		byID := make(map[string]string, len(plan.Moves))
		subByID := make(map[string]string, len(plan.Moves))
		for _, m := range plan.Moves {
			byID[m.Source.ID] = m.TargetName
			subByID[m.Source.ID] = m.SubDir
		}
		// Flat folder with NO pre-existing subdirs and NO similar-title cluster: stays FLAT (SubDir == "").
		for id, sd := range subByID {
			if sd != "" {
				t.Fatalf("expected flat folder (SubDir == \"\") for %q, got SubDir=%q", id, sd)
			}
		}
		if byID["h1"] != "01.mp4" || byID["h2"] != "02.mp4" || byID["n1"] != "03.mp4" {
			t.Fatalf("expected hash/serial files numbered 01..03, got h1=%q h2=%q n1=%q", byID["h1"], byID["h2"], byID["n1"])
		}
		if byID["kw1"] != "1被吃 绑架强制.mp4" {
			t.Fatalf("kw1 = %q, want 1被吃 绑架强制.mp4", byID["kw1"])
		}
		if byID["kw2"] != "2.8私信 萝卜插入双洞 (AI增强4K).mp4" {
			t.Fatalf("kw2 = %q, want 2.8私信 萝卜插入双洞 (AI增强4K).mp4", byID["kw2"])
		}
		if byID["sub_kw2"] != "2.8私信 萝卜插入双洞 (AI增强4K).chs.srt" {
			t.Fatalf("sub_kw2 = %q, want matching keyword subtitle", byID["sub_kw2"])
		}
	})

	t.Run("pad_width_uses_serial_count_not_total_count", func(t *testing.T) {
		entry := storage.Entry{ID: "/inbox/cn/百片混合合集", Name: "百片混合合集", IsDir: true}
		files := make([]storage.Entry, 0, 103)
		for i := 1; i <= 100; i++ {
			files = append(files, storage.Entry{
				ID:   fmt.Sprintf("kw-%03d", i),
				Name: fmt.Sprintf("独特主题%03d剧情实录.mp4", i),
				Size: 100 * mb,
			})
		}
		files = append(files,
			storage.Entry{ID: "h1", Name: "0h22jsrtbpem31p3ht7a7_source.mp4", Size: 100 * mb},
			storage.Entry{ID: "h2", Name: "0hg3k0d30fernzdzuquiq_source.mp4", Size: 100 * mb},
		)
		plan, err := buildResourcePlan(t.Context(), entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		byID := make(map[string]string, len(plan.Moves))
		for _, m := range plan.Moves {
			byID[m.Source.ID] = m.TargetName
		}
		// Total videos = 102, but only 2 need numbering -> 2-digit width 01.mp4 / 02.mp4!
		if byID["h1"] != "01.mp4" || byID["h2"] != "02.mp4" {
			t.Fatalf("expected 2-digit serial width for 2 hash files, got h1=%q h2=%q", byID["h1"], byID["h2"])
		}
		if byID["kw-001"] != "独特主题001剧情实录.mp4" {
			t.Fatalf("expected keyword file preserved, got %q", byID["kw-001"])
		}
	})

	t.Run("single_video_cn_with_subtitle", func(t *testing.T) {
		entry := storage.Entry{ID: "/inbox/cn/单集测试片", Name: "[91porn.com] 单集测试片 1080p", IsDir: true}
		files := []storage.Entry{
			{ID: "v1", Name: "raw_video.mp4", Size: 200 * mb},
			{ID: "s1", Name: "raw_video.chs.srt", Size: 4096},
			{ID: "ad", Name: "最新地址.txt", Size: 64},
		}
		plan, err := buildResourcePlan(t.Context(), entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if plan.NeedsReview || plan.CleanTitle != "单集测试片" || plan.TargetDir != "/library/cn/单集测试片" {
			t.Fatalf("unexpected plan header: %+v", plan)
		}
		byID := make(map[string]string, len(plan.Moves))
		for _, m := range plan.Moves {
			byID[m.Source.ID] = m.TargetName
		}
		if byID["v1"] != "单集测试片 1080p.mp4" || byID["s1"] != "单集测试片 1080p.chs.srt" || !plan.HasLocalSub {
			t.Fatalf("unexpected single-video CN moves: %+v hasSub=%v", byID, plan.HasLocalSub)
		}
		if len(plan.Junk) != 1 || plan.Junk[0].ID != "ad" {
			t.Fatalf("expected promo txt in Junk, got %+v", plan.Junk)
		}
	})

	t.Run("sandbox_orders_serial_ascending_and_handles_standalone", func(t *testing.T) {
		database := newTestDB(t)
		sbCfg := config.DefaultConfig()
		sbCfg.CnLibrary = "/media/cn"
		sbCfg.JavLibrary = "/media/jav"
		if err := database.SaveConfig(t.Context(), sbCfg); err != nil {
			t.Fatal(err)
		}
		eng := New(database, NewHub())
		results, err := eng.TestSandbox(t.Context(), []string{
			"迷人的猫老师 写真合集/055.mp4",
			"迷人的猫老师 写真合集/044.mp4",
			"迷人的猫老师 写真合集/花絮.mkv",
			"单独国产影片 1080p.mp4",
		}, "cn", false)
		if err != nil {
			t.Fatalf("TestSandbox error = %v", err)
		}
		if len(results) != 4 {
			t.Fatalf("len(results) = %d, want 4", len(results))
		}
		if results[0].TargetPath != "/media/cn/迷人的猫老师 写真合集/02.mp4" {
			t.Fatalf("results[0] (055.mp4) = %q, want .../02.mp4", results[0].TargetPath)
		}
		if results[1].TargetPath != "/media/cn/迷人的猫老师 写真合集/01.mp4" {
			t.Fatalf("results[1] (044.mp4) = %q, want .../01.mp4", results[1].TargetPath)
		}
		if results[2].TargetPath != "/media/cn/迷人的猫老师 写真合集/花絮.mkv" {
			t.Fatalf("results[2] (花絮.mkv) = %q, want .../花絮.mkv", results[2].TargetPath)
		}
		if results[3].TargetPath != "/media/cn/单独国产影片/单独国产影片 1080p.mp4" {
			t.Fatalf("results[3] (standalone) = %q, want /media/cn/单独国产影片/单独国产影片 1080p.mp4", results[3].TargetPath)
		}

		prefixedResults, err := eng.TestSandbox(t.Context(), []string{
			"职场清冷御姐/JJ-10.mp4",
			"职场清冷御姐/JJ-2.mp4",
			"职场清冷御姐/JJ-1.mp4",
		}, "cn", false)
		if err != nil {
			t.Fatalf("TestSandbox(prefixed) error = %v", err)
		}
		if len(prefixedResults) != 3 ||
			prefixedResults[0].TargetPath != "/media/cn/职场清冷御姐/03.mp4" ||
			prefixedResults[1].TargetPath != "/media/cn/职场清冷御姐/02.mp4" ||
			prefixedResults[2].TargetPath != "/media/cn/职场清冷御姐/01.mp4" {
			t.Fatalf("unexpected natural-order sandbox results: %+v", prefixedResults)
		}
	})
}

func TestExecuteStoragePlan_P115BatchRenameMoveCleanupAndRollback(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	now := time.Unix(1736000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	ms := newBatchMockStorage(config.Backend115)
	ms.strictMissingDirs = true
	cnInbox := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/cn")

	dir := ms.addDir(cnInbox, "极速批量整理测试合集", settled)
	v44 := ms.addFile(dir, "044.mp4", 200*mb, settled)
	v46 := ms.addFile(dir, "046.mp4", 220*mb, settled)
	v55 := ms.addFile(dir, "055.mp4", 240*mb, settled)
	vComp := ms.addFile(dir, "花絮.mkv", 120*mb, settled)
	ms.addFile(dir, "最新网址.txt", 64, settled)
	ms.addFile(dir, "聚合全网 H直播.html", 128, settled)
	ms.addFile(dir, "社区最新情报.mp4", 5*mb, settled)

	cfg := config.DefaultConfig()
	cfg.Backend = config.Backend115
	cfg.Cookies115 = "UID=1001_A1_1; CID=c; SEID=s"
	cfg.CnInbox = "/inbox/cn"
	cfg.CnLibrary = "/library/cn"
	cfg.Cover.Enabled = false
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.ProtectUnknownFiles = true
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
		t.Fatalf("RunOnce error = %v", err)
	}
	if rec.CnCount != 1 || rec.DeletedCount != 3 {
		t.Fatalf("unexpected RunRecord: %+v", rec)
	}

	// Verify batch ops were used: 1 BatchRename of the 3 serial files (花絮.mkv keeps its keyword name!),
	// 0 single Renames, 1 BatchMove of all 4 files, 0 single Moves, 1 Batch Delete!
	if len(ms.batchRenameCalls) != 1 || len(ms.batchRenameCalls[0]) != 3 {
		t.Fatalf("expected 1 BatchRename of 3 renamed files, got %+v", ms.batchRenameCalls)
	}
	if len(ms.renameCalls) != 0 {
		t.Fatalf("expected 0 sequential Rename calls, got %v", ms.renameCalls)
	}
	if len(ms.batchMoveCalls) != 1 || len(ms.batchMoveCalls[0]) != 4 {
		t.Fatalf("expected 1 BatchMove of 4 files, got %+v", ms.batchMoveCalls)
	}
	if len(ms.moveCalls) != 0 {
		t.Fatalf("expected 0 sequential Move calls, got %v", ms.moveCalls)
	}
	// Expect 1 batch Delete of 3 junk files + 1 DeleteEmptyDir on dir (which also appends to deleteCalls).
	foundBatchDel := false
	for _, dc := range ms.deleteCalls {
		if len(dc) == 3 {
			foundBatchDel = true
		}
	}
	if !foundBatchDel {
		t.Fatalf("expected 1 batch Delete call with 3 junk IDs, got %+v", ms.deleteCalls)
	}
	// Total paced ops: 1 mkdir + 1 batch rename + 1 batch move + 1 batch delete + 1 delete empty dir = 5!
	if rec.OpsUsed != 5 {
		t.Fatalf("expected 5 total paced ops (vs 14 sequential), got %d", rec.OpsUsed)
	}

	gotFiles := testNames(ms.listChildrenByPath("/library/cn/极速批量整理测试合集"))
	wantFiles := []string{"01.mp4", "02.mp4", "03.mp4", "花絮.mkv"}
	if !slices.Equal(gotFiles, wantFiles) {
		t.Fatalf("target files = %v, want %v", gotFiles, wantFiles)
	}

	// Verify individual RunActions were recorded for rollback AND RollbackRun restores every file!
	actions, err := database.ListRunActions(ctx, rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	renameActs, moveActs := 0, 0
	for _, a := range actions {
		switch a.ActionType {
		case "rename":
			renameActs++
		case "move":
			moveActs++
		}
	}
	if renameActs != 3 || moveActs != 4 {
		t.Fatalf("expected 3 rename + 4 move RunActions for rollback (花絮.mkv kept unchanged), got rename=%d move=%d", renameActs, moveActs)
	}

	// Re-create original source dir (since DeleteEmptyDir removed it) or let rollback fall back to inbox.
	rb, err := eng.RollbackRun(ctx, rec.ID)
	if err != nil || !rb.OK {
		t.Fatalf("RollbackRun = (%+v, %v)", rb, err)
	}
	// Verify all 4 files have their original filenames restored!
	ms.mu.Lock()
	restoredNames := []string{ms.nodes[v44].name, ms.nodes[v46].name, ms.nodes[v55].name, ms.nodes[vComp].name}
	ms.mu.Unlock()
	if !slices.Equal(restoredNames, []string{"044.mp4", "046.mp4", "055.mp4", "花絮.mkv"}) {
		t.Fatalf("rollback did not restore original names: %v", restoredNames)
	}
}

func TestExecuteStoragePlan_BatchRenameCollisionFallbackAndNoOpSkip(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()

	t.Run("same_parent_collision_falls_back_to_sequential_rename", func(t *testing.T) {
		database := newTestDB(t)
		ms := newBatchMockStorage(config.Backend115)
		srcDir := ms.ensurePath("/inbox/cn/冲突回退测试")
		libDir := ms.ensurePath("/library/cn")

		// 02.mp4 -> 01.mp4, 03.mp4 -> 02.mp4: "02.mp4" is both a source and another file's target!
		f2 := ms.addFile(srcDir, "02.mp4", 200*mb, 100)
		f3 := ms.addFile(srcDir, "03.mp4", 210*mb, 100)

		cfg := config.DefaultConfig()
		cfg.Backend = config.Backend115
		cfg.Cookies115 = "UID=1001_A1_1; CID=c; SEID=s"
		cfg.CnLibrary = "/library/cn"
		eng := New(database, NewHub(), WithOpDelayOverride(0, 0))

		plan := &resourcePlan{
			MediaType:    "cn",
			RelDir:       "冲突回退测试",
			TargetDir:    "/library/cn/冲突回退测试",
			OrganizeMode: config.OrganizeModeMove,
			Moves: []fileMovePlan{
				{Source: storage.Entry{ID: f2, Name: "02.mp4", Size: 200 * mb, Mtime: 100}, TargetName: "01.mp4"},
				{Source: storage.Entry{ID: f3, Name: "03.mp4", Size: 210 * mb, Mtime: 100}, TargetName: "02.mp4"},
			},
		}
		pacer := storage.NewPacer(0, 0, 20, false, nil)
		res, err := eng.executeStoragePlan(ctx, cfg, ms, pacer, storage.Entry{ID: srcDir, Name: "冲突回退测试", IsDir: true}, libDir, plan, 1, nil)
		if err != nil {
			t.Fatalf("executeStoragePlan error = %v", err)
		}
		if len(ms.batchRenameCalls) != 0 {
			t.Fatalf("collision must fall back to sequential rename, got batchRenameCalls=%+v", ms.batchRenameCalls)
		}
		if len(ms.renameCalls) != 2 {
			t.Fatalf("expected 2 sequential Rename calls, got %v", ms.renameCalls)
		}
		if len(ms.batchMoveCalls) != 1 {
			t.Fatalf("expected 1 BatchMove call after sequential rename, got %+v", ms.batchMoveCalls)
		}
		if res.PrimaryFileID != f2 || res.MovedFileIDs[0] != f2 || res.MovedFileIDs[1] != f3 {
			t.Fatalf("unexpected MovedFileIDs: primary=%q map=%+v", res.PrimaryFileID, res.MovedFileIDs)
		}
	})

	t.Run("already_named_01_02_skips_rename_completely", func(t *testing.T) {
		database := newTestDB(t)
		ms := newBatchMockStorage(config.Backend115)
		srcDir := ms.ensurePath("/inbox/cn/无需重命名测试")
		libDir := ms.ensurePath("/library/cn")

		f1 := ms.addFile(srcDir, "01.mp4", 200*mb, 100)
		f2 := ms.addFile(srcDir, "02.mp4", 210*mb, 100)

		cfg := config.DefaultConfig()
		cfg.Backend = config.Backend115
		cfg.Cookies115 = "UID=1001_A1_1; CID=c; SEID=s"
		cfg.CnLibrary = "/library/cn"
		eng := New(database, NewHub(), WithOpDelayOverride(0, 0))

		plan := &resourcePlan{
			MediaType:    "cn",
			RelDir:       "无需重命名测试",
			TargetDir:    "/library/cn/无需重命名测试",
			OrganizeMode: config.OrganizeModeMove,
			Moves: []fileMovePlan{
				{Source: storage.Entry{ID: f1, Name: "01.mp4", Size: 200 * mb, Mtime: 100}, TargetName: "01.mp4"},
				{Source: storage.Entry{ID: f2, Name: "02.mp4", Size: 210 * mb, Mtime: 100}, TargetName: "02.mp4"},
			},
		}
		pacer := storage.NewPacer(0, 0, 20, false, nil)
		res, err := eng.executeStoragePlan(ctx, cfg, ms, pacer, storage.Entry{ID: srcDir, Name: "无需重命名测试", IsDir: true}, libDir, plan, 1, nil)
		if err != nil {
			t.Fatalf("executeStoragePlan error = %v", err)
		}
		if len(ms.batchRenameCalls) != 0 || len(ms.renameCalls) != 0 {
			t.Fatalf("expected 0 rename calls when Source.Name == TargetName, got batch=%v seq=%v", ms.batchRenameCalls, ms.renameCalls)
		}
		if len(ms.batchMoveCalls) != 1 || res.MovedFileIDs[0] != f1 || res.MovedFileIDs[1] != f2 {
			t.Fatalf("unexpected BatchMove result: calls=%v moved=%+v", ms.batchMoveCalls, res.MovedFileIDs)
		}
	})
}

func TestExecuteStoragePlan_CD2BatchMoveSingleListDirConfirmationAndRollback(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	now := time.Unix(1736000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	for _, returnPaths := range []bool{false, true} {
		name := "without_result_paths"
		if returnPaths {
			name = "with_result_paths"
		}
		t.Run(name, func(t *testing.T) {
			database := newTestDB(t)
			ms := newCD2BatchOnlyStorage(returnPaths)
			ms.strictMissingDirs = true
			cnInbox := ms.ensurePath("/inbox/cn")
			ms.ensurePath("/library/cn")

			dir := ms.addDir(cnInbox, "CD2批量移动测试", settled)
			ms.addFile(dir, "044.mp4", 200*mb, settled)
			ms.addFile(dir, "046.mp4", 220*mb, settled)
			ms.addFile(dir, "055.mp4", 240*mb, settled)

			cfg := config.DefaultConfig()
			cfg.Backend = config.BackendCD2
			cfg.Cd2Address = "127.0.0.1:19798"
			cfg.Cd2Token = "tok"
			cfg.CnInbox = "/inbox/cn"
			cfg.CnLibrary = "/library/cn"
			cfg.Cover.Enabled = false
			cfg.Engine.DryRun = false
			cfg.Engine.MinVideoMB = 50
			if err := database.SaveConfig(ctx, cfg); err != nil {
				t.Fatal(err)
			}

			eng := New(database, NewHub(),
				WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
				WithNowFunc(func() time.Time { return now }),
				WithOpDelayOverride(0, 0),
			)

			// Verify executeStoragePlan directly to inspect MovedFileIDs and targetDir ListDir count.
			entry := storage.Entry{ID: dir, Name: "CD2批量移动测试", IsDir: true, Mtime: settled}
			files, _, err := storage.CollectResourceExcludingWithParents(ctx, ms, entry, 6, nil)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
			if err != nil {
				t.Fatal(err)
			}

			pacer := storage.NewPacer(0, 0, 50, false, nil)
			execRes, err := eng.executeStoragePlan(ctx, cfg, ms, pacer, entry, "/library/cn", plan, 1, nil)
			if err != nil {
				t.Fatalf("executeStoragePlan error = %v", err)
			}
			if len(ms.batchMoveCalls) != 1 || len(ms.moveCalls) != 0 {
				t.Fatalf("expected 1 BatchMove and 0 single Move, got batch=%d seq=%d", len(ms.batchMoveCalls), len(ms.moveCalls))
			}
			// Must confirm ALL 3 destinations with AT MOST 1 ListDir on targetDirID (not 3)!
			targetDir := "/library/cn/CD2批量移动测试"
			if got := ms.listDirCounts[targetDir]; got != 1 {
				t.Fatalf("ListDir(%s) calls = %d, want 1 (single batch confirmation)", targetDir, got)
			}
			if execRes.PrimaryFileID != targetDir+"/01.mp4" {
				t.Fatalf("PrimaryFileID = %q, want %q", execRes.PrimaryFileID, targetDir+"/01.mp4")
			}
			for i, want := range []string{"01.mp4", "02.mp4", "03.mp4"} {
				if execRes.MovedFileIDs[i] != path.Join(targetDir, want) {
					t.Fatalf("MovedFileIDs[%d] = %q, want %q", i, execRes.MovedFileIDs[i], path.Join(targetDir, want))
				}
			}

			// Record actions and verify full rollback restores all 3 files with original names!
			runRec := &db.RunRecord{Mode: "live", Trigger: "manual", Status: "completed", StartedAt: now.Unix()}
			if err := database.CreateRun(ctx, runRec); err != nil {
				t.Fatal(err)
			}
			eng.recordRunActions(ctx, cfg, ms, runRec.ID, 0, execRes.Actions)
			rb, err := eng.RollbackRun(ctx, runRec.ID)
			if err != nil || !rb.OK {
				t.Fatalf("RollbackRun = (%+v, %v)", rb, err)
			}
			restored := testNames(ms.listChildrenByPath(dir))
			if !slices.Equal(restored, []string{"044.mp4", "046.mp4", "055.mp4"}) {
				t.Fatalf("rollback restored files = %v, want [044.mp4 046.mp4 055.mp4]", restored)
			}
		})
	}
}

func TestExecuteStoragePlan_CrossParentMergedMoveRespectsSameParentBatchMove(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	now := time.Unix(1736000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	ms := newCD2BatchOnlyStorage(true)
	ms.strictMissingDirs = true
	inboxRoot := ms.ensurePath("/inbox")
	libRoot := ms.ensurePath("/lib/OnlyFans")

	dir := ms.addDir(inboxRoot, "玩偶", settled)
	subDir := ms.addDir(dir, "2024-08-18", settled)
	fA := ms.addFile(subDir, "a.mp4", 200*mb, settled)
	fB := ms.addFile(dir, "b.mp4", 210*mb, settled)
	fC := ms.addFile(dir, "c.mp4", 220*mb, settled)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.CnInbox = "/inbox"
	cfg.CnLibrary = "/lib/OnlyFans"
	cfg.Cover.Enabled = false
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 50
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	entry := storage.Entry{ID: dir, Name: "玩偶", IsDir: true, Mtime: settled}
	plan := &resourcePlan{
		MediaType:    "cn",
		RelDir:       "玩偶",
		TargetDir:    "/lib/OnlyFans/玩偶",
		OrganizeMode: config.OrganizeModeMove,
		Moves: []fileMovePlan{
			{Source: storage.Entry{ID: fA, Name: "a.mp4", Size: 200 * mb, Mtime: settled}, TargetName: "01.mp4", SubDir: "HongKongDoll"},
			{Source: storage.Entry{ID: fB, Name: "b.mp4", Size: 210 * mb, Mtime: settled}, TargetName: "02.mp4", SubDir: "HongKongDoll"},
			{Source: storage.Entry{ID: fC, Name: "c.mp4", Size: 220 * mb, Mtime: settled}, TargetName: "03.mp4", SubDir: "HongKongDoll"},
		},
	}

	pacer := storage.NewPacer(0, 0, 50, false, nil)
	execRes, err := eng.executeStoragePlan(ctx, cfg, ms, pacer, entry, libRoot, plan, 1, nil)
	if err != nil {
		t.Fatalf("executeStoragePlan error = %v", err)
	}

	// Strict CD2 assertion: BatchMove receives ONLY the 2 same-parent root files; single Move handles the 1 subfolder file.
	if len(ms.batchMoveCalls) != 1 {
		t.Fatalf("expected exactly 1 BatchMove call, got %d (%+v)", len(ms.batchMoveCalls), ms.batchMoveCalls)
	}
	if !slices.Equal(ms.batchMoveCalls[0], []string{"/inbox/玩偶/b.mp4", "/inbox/玩偶/c.mp4"}) {
		t.Fatalf("BatchMove args = %v, want [/inbox/玩偶/b.mp4 /inbox/玩偶/c.mp4]", ms.batchMoveCalls[0])
	}
	if len(ms.moveCalls) != 1 || ms.moveCalls[0] != "/inbox/玩偶/2024-08-18/a.mp4->/lib/OnlyFans/玩偶/HongKongDoll" {
		t.Fatalf("single Move calls = %v, want [/inbox/玩偶/2024-08-18/a.mp4->/lib/OnlyFans/玩偶/HongKongDoll]", ms.moveCalls)
	}

	targetSubDir := "/lib/OnlyFans/玩偶/HongKongDoll"
	gotFiles := testNames(ms.listChildrenByPath(targetSubDir))
	wantFiles := []string{"01.mp4", "02.mp4", "03.mp4"}
	if !slices.Equal(gotFiles, wantFiles) {
		t.Fatalf("target files = %v, want %v", gotFiles, wantFiles)
	}
	for i, wantName := range wantFiles {
		if execRes.MovedFileIDs[i] != path.Join(targetSubDir, wantName) {
			t.Fatalf("MovedFileIDs[%d] = %q, want %q", i, execRes.MovedFileIDs[i], path.Join(targetSubDir, wantName))
		}
	}

	// Record actions and verify RollbackRun cleanly restores all 3 files to their original parent directories.
	runRec := &db.RunRecord{Mode: "live", Trigger: "manual", Status: "completed", StartedAt: now.Unix()}
	if err := database.CreateRun(ctx, runRec); err != nil {
		t.Fatal(err)
	}
	eng.recordRunActions(ctx, cfg, ms, runRec.ID, 0, execRes.Actions)
	rb, err := eng.RollbackRun(ctx, runRec.ID)
	if err != nil || !rb.OK {
		t.Fatalf("RollbackRun = (%+v, %v)", rb, err)
	}

	if gotSub := testNames(ms.listChildrenByPath(subDir)); !slices.Equal(gotSub, []string{"a.mp4"}) {
		t.Fatalf("rollback subfolder files = %v, want [a.mp4]", gotSub)
	}
	if gotRoot := testNames(ms.listChildrenByPath(dir)); !slices.Equal(gotRoot, []string{"2024-08-18", "b.mp4", "c.mp4"}) {
		t.Fatalf("rollback root dir children = %v, want [2024-08-18 b.mp4 c.mp4]", gotRoot)
	}
	if gotRemaining := testNames(ms.listChildrenByPath(targetSubDir)); len(gotRemaining) != 0 {
		t.Fatalf("target subdir should be empty after rollback, got %v", gotRemaining)
	}
}

func TestCloudBatchJunkCleanupVerifiesIdentityAndAbortsOnTamper(t *testing.T) {
	ctx := t.Context()

	for _, backend := range []string{config.Backend115, config.BackendCD2} {
		t.Run(backend+"_batch_delete_happy_and_tamper_abort", func(t *testing.T) {
			ms := newBatchMockStorage(backend)
			dir := ms.ensurePath("/inbox/junk_test")
			j1 := ms.addFile(dir, "ad1.txt", 100, 1000)
			j2 := ms.addFile(dir, "ad2.html", 200, 1000)
			j3 := ms.addFile(dir, "ad3.url", 300, 1000)

			files, err := ms.ListDir(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}

			// 1. Tamper with j2's Size during pacing -> MUST abort and delete ZERO files!
			cleanupTamper := prepareSourceCleanup(ctx, ms, files)
			pacerTamper := storage.NewPacer(0, 0, 10, false, func(_, _ int, _ string, _ bool) {
				ms.mu.Lock()
				ms.nodes[j2].size = 9999
				ms.mu.Unlock()
			})
			err = cleanupTamper.execute(ctx, ms, pacerTamper, dir, nil, false, "清理垃圾: ")
			if err == nil {
				t.Fatalf("expected error when junk file size changed during pacing")
			}
			if len(ms.deleteCalls) != 0 {
				t.Fatalf("tampered batch must delete ZERO files, got %+v", ms.deleteCalls)
			}
			if !ms.exists(j1) || !ms.exists(j2) || !ms.exists(j3) {
				t.Fatalf("all 3 files must survive aborted batch delete")
			}

			// 2. Restore original size -> 1 pacer op, 1 ListDir (during batch), 1 Delete with all 3 IDs!
			ms.mu.Lock()
			ms.nodes[j2].size = 200
			ms.listDirCounts[dir] = 0
			ms.mu.Unlock()

			pacerOK := storage.NewPacer(0, 0, 10, false, nil)
			if err := cleanupTamper.execute(ctx, ms, pacerOK, dir, nil, false, "清理垃圾: "); err != nil {
				t.Fatalf("batch cleanup error = %v", err)
			}
			if pacerOK.Ops() != 1 {
				t.Fatalf("cloud batch cleanup spent %d pacer ops, want 1", pacerOK.Ops())
			}
			if len(ms.deleteCalls) != 1 || len(ms.deleteCalls[0]) != 3 {
				t.Fatalf("expected 1 batch Delete of 3 IDs, got %+v", ms.deleteCalls)
			}
			if ms.exists(j1) || ms.exists(j2) || ms.exists(j3) {
				t.Fatalf("expected all 3 verified junk files deleted")
			}
		})
	}
}

func TestManualOrganizeAndReviewApproveProgressDetailAndLogs(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	now := time.Unix(1736000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	hub := NewHub()
	ch, unsub := hub.Subscribe()
	defer unsub()

	ms := newBatchMockStorage(config.Backend115)
	cnInbox := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/cn")

	d1 := ms.addDir(cnInbox, "手动整理进度测试", settled)
	ms.addFile(d1, "044.mp4", 150*mb, settled)
	ms.addFile(d1, "046.mp4", 160*mb, settled)

	d2 := ms.addDir(cnInbox, "待确认审批日志测试", settled)
	ms.addFile(d2, "clip.mp4", 180*mb, settled)

	cfg := config.DefaultConfig()
	cfg.Backend = config.Backend115
	cfg.Cookies115 = "UID=1001_A1_1; CID=c; SEID=s"
	cfg.CnInbox = "/inbox/cn"
	cfg.CnLibrary = "/library/cn"
	cfg.Cover.Enabled = false
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 50
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, hub,
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// 1. OrganizeInboxItems emits detailed status updates + INFO/DEBUG logs.
	orgRes, err := eng.OrganizeInboxItems(ctx, []InboxTargetItem{{
		SourceID:   d1,
		SourceName: "手动整理进度测试",
		InboxRef:   "/inbox/cn",
		RouteHint:  "cn",
		IsDir:      true,
	}}, false, false)
	if err != nil || !orgRes.OK || orgRes.Approved != 1 {
		t.Fatalf("OrganizeInboxItems = (%+v, %v)", orgRes, err)
	}

	// Drain SSE events and verify status detail & log events appeared.
	var statusDetails []string
	var logModules []string
	var sawBatchLog bool
	for {
		select {
		case ev := <-ch:
			switch ev.Type {
			case "status":
				var st SystemStatus
				if json.Unmarshal(ev.Data, &st) == nil && st.Detail != "" {
					statusDetails = append(statusDetails, st.Detail)
				}
			case "log":
				var le db.LogEntry
				if json.Unmarshal(ev.Data, &le) == nil {
					logModules = append(logModules, le.Module)
					if strings.Contains(le.Message, "批量重命名") || strings.Contains(le.Message, "批量移动") {
						sawBatchLog = true
					}
				}
			}
		default:
			goto drained1
		}
	}
drained1:
	if len(statusDetails) == 0 {
		t.Fatalf("expected non-empty SystemStatus.Detail SSE updates during OrganizeInboxItems")
	}
	if !sawBatchLog {
		t.Fatalf("expected batch rename/move INFO log during OrganizeInboxItems")
	}
	if !slices.Contains(logModules, "workbench") || !slices.Contains(logModules, "pacer") {
		t.Fatalf("expected both workbench and pacer SSE logs, got modules=%v", logModules)
	}
	for _, d := range statusDetails {
		if strings.Contains(d, "限速冷却") {
			t.Fatalf("unexpected misleading cooldown suffix in normal status detail: %q", d)
		}
	}
	finalStatus := eng.Status()
	if finalStatus.Running || finalStatus.Detail != "" || finalStatus.StepCurrent != 0 || finalStatus.StepTotal != 0 {
		t.Fatalf("expected progress fields cleared after finish, got %+v", finalStatus)
	}

	// 2. PrepareInboxItems + ApproveReviewItemVersion emit comprehensive logs.
	prep, err := eng.PrepareInboxItems(ctx, []InboxTargetItem{{
		SourceID:   d2,
		SourceName: "待确认审批日志测试",
		InboxRef:   "/inbox/cn",
		RouteHint:  "cn",
		IsDir:      true,
	}}, false)
	if err != nil || !prep.OK || len(prep.Items) != 1 {
		t.Fatalf("PrepareInboxItems = (%+v, %v)", prep, err)
	}
	rev := prep.Items[0]
	hist, err := eng.ApproveReviewItemVersion(ctx, rev.ID, false, rev.PlanID)
	if err != nil || hist == nil {
		t.Fatalf("ApproveReviewItemVersion = (%+v, %v)", hist, err)
	}

	dbLogs, err := database.QueryLogs(ctx, 200, "", "")
	if err != nil {
		t.Fatal(err)
	}
	var hasPrepareStart, hasApproveStart, hasApproveDone, hasOrganizeDone bool
	for _, l := range dbLogs {
		if strings.Contains(l.Message, "开始预处理收件箱条目") {
			hasPrepareStart = true
		}
		if strings.Contains(l.Message, "开始批准待确认条目") {
			hasApproveStart = true
		}
		if strings.Contains(l.Message, "批准待确认条目") && strings.Contains(l.Message, "完成") {
			hasApproveDone = true
		}
		if strings.Contains(l.Message, "手动整理结束") {
			hasOrganizeDone = true
		}
	}
	if !hasPrepareStart || !hasApproveStart || !hasApproveDone || !hasOrganizeDone {
		t.Fatalf("missing expected persisted logs: prepare=%v approveStart=%v approveDone=%v organizeDone=%v",
			hasPrepareStart, hasApproveStart, hasApproveDone, hasOrganizeDone)
	}
}

func TestTrackedPacer_LogLevelAndRiskBackoffSuffix(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(filepath.Join(t.TempDir(), "pacer_logs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	eng := New(database, nil)
	eng.delayOverride = true
	eng.delayMin = time.Millisecond
	eng.delayMax = time.Millisecond

	cfg := config.DefaultConfig()
	cfg.Engine.MaxOpsPerRun = 500
	cfg.Engine.CrossRunBackoff = true
	cfg.Engine.BackoffMaxMultiplier = 4

	// 1. Live mode with normal delay (no active risk backoff): INFO level, no misleading cooldown suffix.
	livePacer := eng.newTrackedPacer(ctx, cfg, false, 11)
	if err := livePacer.Act(ctx, "重命名: a.mp4 -> 01.mp4"); err != nil {
		t.Fatalf("livePacer.Act failed: %v", err)
	}
	if detail := eng.Status().Detail; detail != "重命名: a.mp4 -> 01.mp4" {
		t.Fatalf("live normal status detail = %q, want clean detail without cooldown suffix", detail)
	}

	// 2. Live mode with active cross-run risk backoff (streak=1 -> x2): INFO level with explicit backoff suffix.
	eng.recordRiskBackoffOutcome(ctx, cfg, true)
	backoffPacer := eng.newTrackedPacer(ctx, cfg, false, 12)
	if err := backoffPacer.Act(ctx, "移动: 01.mp4 -> /lib/01.mp4"); err != nil {
		t.Fatalf("backoffPacer.Act failed: %v", err)
	}
	if detail := eng.Status().Detail; detail != "移动: 01.mp4 -> /lib/01.mp4 (风控退避 x2)" {
		t.Fatalf("live backoff status detail = %q, want explicit backoff suffix", detail)
	}

	// 3. Dry-run mode: DEBUG level and no backoff suffix even when backoff streak is non-zero.
	dryPacer := eng.newTrackedPacer(ctx, cfg, true, 13)
	if err := dryPacer.Act(ctx, "重命名: b.mp4 -> 02.mp4"); err != nil {
		t.Fatalf("dryPacer.Act failed: %v", err)
	}

	logs, err := database.QueryLogs(ctx, 20, "", "pacer")
	if err != nil {
		t.Fatal(err)
	}
	byRun := make(map[int64]db.LogEntry, len(logs))
	for _, l := range logs {
		byRun[l.RunID] = l
	}

	l11, ok := byRun[11]
	if !ok {
		t.Fatalf("missing pacer log for run 11: %+v", logs)
	}
	if l11.Level != "INFO" || l11.Message != "[1/500] 重命名: a.mp4 -> 01.mp4" {
		t.Fatalf("run 11 log = (%s, %q), want (INFO, %q)", l11.Level, l11.Message, "[1/500] 重命名: a.mp4 -> 01.mp4")
	}

	l12, ok := byRun[12]
	if !ok {
		t.Fatalf("missing pacer log for run 12: %+v", logs)
	}
	if l12.Level != "INFO" || l12.Message != "[1/500] 移动: 01.mp4 -> /lib/01.mp4 (风控退避 x2)" {
		t.Fatalf("run 12 log = (%s, %q), want (INFO, %q)", l12.Level, l12.Message, "[1/500] 移动: 01.mp4 -> /lib/01.mp4 (风控退避 x2)")
	}

	l13, ok := byRun[13]
	if !ok {
		t.Fatalf("missing pacer log for run 13: %+v", logs)
	}
	if l13.Level != "DEBUG" || l13.Message != "[1/500] 重命名: b.mp4 -> 02.mp4" {
		t.Fatalf("run 13 log = (%s, %q), want (DEBUG, %q)", l13.Level, l13.Message, "[1/500] 重命名: b.mp4 -> 02.mp4")
	}
}
