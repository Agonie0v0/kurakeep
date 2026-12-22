package engine

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/ai"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestBuildResourcePlan_ClassifiesByIntermediateSubfolderName(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()

	cfg := config.DefaultConfig()
	cfg.JavLibrary = "/library/jav"
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 50
	for _, p := range config.CategoryPresets() {
		p.Enabled = true
		p.LibraryDir = "/library/" + p.ID
		cfg.Categories = append(cfg.Categories, p)
	}

	t.Run("western_via_OnlyFans_subfolder_with_explicit_and_path_reldirs", func(t *testing.T) {
		entry := storage.Entry{ID: "dir-20261222", Name: "20261222", IsDir: true}
		files := []storage.Entry{
			{ID: "vid-1", Name: "01.mp4", Size: 200 * mb},
		}
		plan, err := buildResourcePlan(ctx, entry, files, "mixed", cfg, nil, nil, planOptions{
			FileRelDirs: map[string]string{"vid-1": "OnlyFans"},
		})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if plan.NeedsReview || plan.MediaType != "western" {
			t.Fatalf("expected MediaType=western NeedsReview=false, got media=%q review=%v reason=%q", plan.MediaType, plan.NeedsReview, plan.Reason)
		}

		// Also verify custom onlyfans keyword category with path-inferred relDir (no explicit FileRelDirs).
		cfgOF := cfg
		cfgOF.Categories = append([]config.CategoryConfig{{
			ID:         "onlyfans",
			Name:       "OnlyFans",
			Enabled:    true,
			Pipeline:   config.PipelineClean,
			LibraryDir: "/library/onlyfans",
			MatchRules: config.CategoryMatchRule{Keywords: []string{"onlyfans"}},
		}}, cfg.Categories...)
		cd2Entry := storage.Entry{ID: "/inbox/mixed/20261222", Name: "20261222", IsDir: true}
		cd2Files := []storage.Entry{
			{ID: "/inbox/mixed/20261222/OnlyFans/01.mp4", Name: "01.mp4", Size: 200 * mb},
		}
		planOF, err := buildResourcePlan(ctx, cd2Entry, cd2Files, "mixed", cfgOF, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan(onlyfans) error = %v", err)
		}
		if planOF.NeedsReview || planOF.MediaType != "onlyfans" {
			t.Fatalf("expected MediaType=onlyfans, got media=%q review=%v reason=%q", planOF.MediaType, planOF.NeedsReview, planOF.Reason)
		}
	})

	t.Run("jav_via_SSIS-001_subfolder_and_novideo_branch", func(t *testing.T) {
		entry := storage.Entry{ID: "dir-jav", Name: "20261222", IsDir: true}
		files := []storage.Entry{
			{ID: "vid-jav", Name: "01.mp4", Size: 300 * mb},
		}
		plan, err := buildResourcePlan(ctx, entry, files, "mixed", cfg, nil, nil, planOptions{
			FileRelDirs: map[string]string{"vid-jav": "SSIS-001"},
		})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if plan.MediaType != "jav" || plan.Number != "SSIS-001" {
			t.Fatalf("expected MediaType=jav Number=SSIS-001, got media=%q number=%q", plan.MediaType, plan.Number)
		}

		// NoVideo branch should also classify via intermediate subfolder name.
		tinyFiles := []storage.Entry{
			{ID: "tiny-jav", Name: "sample.mp4", Size: 5 * mb},
		}
		noVidPlan, err := buildResourcePlan(ctx, entry, tinyFiles, "mixed", cfg, nil, nil, planOptions{
			FileRelDirs: map[string]string{"tiny-jav": "SSIS-001"},
		})
		if err != nil {
			t.Fatalf("buildResourcePlan(noVideo) error = %v", err)
		}
		if !noVidPlan.NoVideo || noVidPlan.MediaType != "jav" || noVidPlan.Number != "SSIS-001" {
			t.Fatalf("expected NoVideo=true MediaType=jav Number=SSIS-001, got %+v", noVidPlan)
		}
	})

	t.Run("kr_via_korean_bj_subfolder", func(t *testing.T) {
		entry := storage.Entry{ID: "/inbox/mixed/20261222", Name: "20261222", IsDir: true}
		files := []storage.Entry{
			{ID: "/inbox/mixed/20261222/韩国BJ/01.mp4", Name: "01.mp4", Size: 200 * mb},
		}
		plan, err := buildResourcePlan(ctx, entry, files, "mixed", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if plan.NeedsReview || plan.MediaType != "kr" {
			t.Fatalf("expected MediaType=kr NeedsReview=false, got media=%q review=%v reason=%q", plan.MediaType, plan.NeedsReview, plan.Reason)
		}
	})
}

func TestCNHierarchy_WeakSubdirInferredFromInternalVideos(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.ProtectUnknownFiles = true

	entry := storage.Entry{ID: "/inbox/cn/Nana合集", Name: "Nana合集", IsDir: true}
	files := []storage.Entry{
		// Weak numeric subfolder -> inferred as "娜娜 旗袍"
		{ID: "/inbox/cn/Nana合集/001/娜娜 旗袍_01.mp4", Name: "娜娜 旗袍_01.mp4", Size: 180 * mb},
		{ID: "/inbox/cn/Nana合集/001/娜娜 旗袍_02.mp4", Name: "娜娜 旗袍_02.mp4", Size: 190 * mb},
		// Weak random hex subfolder -> inferred as "海边约拍"
		{ID: "/inbox/cn/Nana合集/a8f92d1c/海边约拍 (AI增强4K).mp4", Name: "海边约拍 (AI增强4K).mp4", Size: 220 * mb},
		// Weak date-only subfolder -> inferred as "温泉夜"
		{ID: "/inbox/cn/Nana合集/2026-12-22/温泉夜_1.mp4", Name: "温泉夜_1.mp4", Size: 200 * mb},
		{ID: "/inbox/cn/Nana合集/2026-12-22/温泉夜_2.mp4", Name: "温泉夜_2.mp4", Size: 210 * mb},
		// Meaningful existing subfolder -> NEVER overwritten!
		{ID: "/inbox/cn/Nana合集/睡衣特辑/01.mp4", Name: "01.mp4", Size: 170 * mb},
		{ID: "/inbox/cn/Nana合集/睡衣特辑/02.mp4", Name: "02.mp4", Size: 175 * mb},
	}

	plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
	if err != nil {
		t.Fatalf("buildResourcePlan error = %v", err)
	}
	if plan.NeedsReview {
		t.Fatalf("unexpected NeedsReview: %q", plan.Reason)
	}

	gotRel := make(map[string]string, len(plan.Moves))
	for _, m := range plan.Moves {
		gotRel[m.Source.ID] = m.TargetRelPath()
	}
	wantRel := map[string]string{
		"/inbox/cn/Nana合集/001/娜娜 旗袍_01.mp4":        "娜娜 旗袍/01.mp4",
		"/inbox/cn/Nana合集/001/娜娜 旗袍_02.mp4":        "娜娜 旗袍/02.mp4",
		"/inbox/cn/Nana合集/a8f92d1c/海边约拍 (AI增强4K).mp4": "海边约拍/海边约拍 (AI增强4K).mp4",
		"/inbox/cn/Nana合集/2026-12-22/温泉夜_1.mp4":    "温泉夜/01.mp4",
		"/inbox/cn/Nana合集/2026-12-22/温泉夜_2.mp4":    "温泉夜/02.mp4",
		"/inbox/cn/Nana合集/睡衣特辑/01.mp4":             "睡衣特辑/01.mp4",
		"/inbox/cn/Nana合集/睡衣特辑/02.mp4":             "睡衣特辑/02.mp4",
	}
	for id, want := range wantRel {
		if gotRel[id] != want {
			t.Errorf("%s -> %q, want %q", id, gotRel[id], want)
		}
	}
}

func TestCNHierarchy_DuplicateTopicSubdirsMerged(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.ProtectUnknownFiles = true

	entry := storage.Entry{ID: "/inbox/cn/某博主合集", Name: "某博主合集", IsDir: true}
	files := []storage.Entry{
		{ID: "/inbox/cn/某博主合集/睡衣特辑/01.mp4", Name: "01.mp4", Size: 180 * mb},
		{ID: "/inbox/cn/某博主合集/睡衣特辑/02.mp4", Name: "02.mp4", Size: 185 * mb},
		{ID: "/inbox/cn/某博主合集/001/睡衣特辑_03.mp4", Name: "睡衣特辑_03.mp4", Size: 190 * mb},
		{ID: "/inbox/cn/某博主合集/001/睡衣特辑_04.mp4", Name: "睡衣特辑_04.mp4", Size: 195 * mb},
		{ID: "/inbox/cn/某博主合集/[91porn.com] 温泉夜/01.mp4", Name: "01.mp4", Size: 200 * mb},
		{ID: "/inbox/cn/某博主合集/【最新首发】温泉夜/02.mp4", Name: "02.mp4", Size: 205 * mb},
	}

	plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
	if err != nil {
		t.Fatalf("buildResourcePlan error = %v", err)
	}

	gotRel := make(map[string]string, len(plan.Moves))
	subDirs := make(map[string]int)
	for _, m := range plan.Moves {
		gotRel[m.Source.ID] = m.TargetRelPath()
		subDirs[m.SubDir]++
	}
	if len(subDirs) != 2 || subDirs["睡衣特辑"] != 4 || subDirs["温泉夜"] != 2 {
		t.Fatalf("expected merged subdirs {睡衣特辑:4, 温泉夜:2}, got %+v", subDirs)
	}
	wantRel := map[string]string{
		"/inbox/cn/某博主合集/睡衣特辑/01.mp4":          "睡衣特辑/01.mp4",
		"/inbox/cn/某博主合集/睡衣特辑/02.mp4":          "睡衣特辑/02.mp4",
		"/inbox/cn/某博主合集/001/睡衣特辑_03.mp4":      "睡衣特辑/03.mp4",
		"/inbox/cn/某博主合集/001/睡衣特辑_04.mp4":      "睡衣特辑/04.mp4",
		"/inbox/cn/某博主合集/[91porn.com] 温泉夜/01.mp4": "温泉夜/01.mp4",
		"/inbox/cn/某博主合集/【最新首发】温泉夜/02.mp4":     "温泉夜/02.mp4",
	}
	for id, want := range wantRel {
		if gotRel[id] != want {
			t.Errorf("%s -> %q, want %q", id, gotRel[id], want)
		}
	}
}

func TestCNHierarchy_RootLooseVideosMergedIntoSameSeriesSubfolder_PlanSandboxAndExec(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.ProtectUnknownFiles = true

	entry := storage.Entry{ID: "/inbox/cn/Nana taipei", Name: "Nana taipei", IsDir: true}
	files := []storage.Entry{
		// Pre-existing subfolders
		{ID: "/inbox/cn/Nana taipei/睡衣特辑/01.mp4", Name: "01.mp4", Size: 180 * mb},
		{ID: "/inbox/cn/Nana taipei/睡衣特辑/02.mp4", Name: "02.mp4", Size: 185 * mb},
		{ID: "/inbox/cn/Nana taipei/温泉夜/温泉夜_1.mp4", Name: "温泉夜_1.mp4", Size: 190 * mb},
		{ID: "/inbox/cn/Nana taipei/老师/老师_1.mp4", Name: "老师_1.mp4", Size: 195 * mb},
		// Root loose videos matching existing subfolders (+ subtitle)
		{ID: "/inbox/cn/Nana taipei/睡衣特辑_03.mp4", Name: "睡衣特辑_03.mp4", Size: 200 * mb},
		{ID: "/inbox/cn/Nana taipei/睡衣特辑_03.chs.srt", Name: "睡衣特辑_03.chs.srt", Size: 4096},
		{ID: "/inbox/cn/Nana taipei/娜娜 睡衣特辑 下.mp4", Name: "娜娜 睡衣特辑 下.mp4", Size: 205 * mb},
		{ID: "/inbox/cn/Nana taipei/温泉夜_2.mp4", Name: "温泉夜_2.mp4", Size: 210 * mb},
		{ID: "/inbox/cn/Nana taipei/《老师》3.mp4", Name: "《老师》3.mp4", Size: 215 * mb},
		// Root unrelated videos -> MUST stay in parent bucket "Nana taipei/"
		{ID: "/inbox/cn/Nana taipei/0h22jsrt.mp4", Name: "0h22jsrt.mp4", Size: 220 * mb},
		{ID: "/inbox/cn/Nana taipei/娜娜 七夕节快乐 (AI增强4K).mp4", Name: "娜娜 七夕节快乐 (AI增强4K).mp4", Size: 230 * mb},
	}

	// 1. Verify buildResourcePlan
	plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
	if err != nil {
		t.Fatalf("buildResourcePlan error = %v", err)
	}
	if plan.NeedsReview || len(plan.ProtectedFiles) != 0 {
		t.Fatalf("unexpected review/protected: review=%v reason=%q protected=%+v", plan.NeedsReview, plan.Reason, plan.ProtectedFiles)
	}

	gotRel := make(map[string]string, len(plan.Moves))
	for _, m := range plan.Moves {
		if strings.TrimSpace(m.SubDir) == "" {
			t.Fatalf("expected ZERO loose files at root, got empty SubDir for %+v", m)
		}
		gotRel[m.Source.Name] = m.TargetRelPath()
	}

	wantRel := map[string]string{
		"01.mp4":                   "睡衣特辑/01.mp4",
		"02.mp4":                   "睡衣特辑/02.mp4",
		"睡衣特辑_03.mp4":              "睡衣特辑/03.mp4",
		"睡衣特辑_03.chs.srt":          "睡衣特辑/03.chs.srt",
		"娜娜 睡衣特辑 下.mp4":            "睡衣特辑/04.mp4",
		"温泉夜_1.mp4":                "温泉夜/01.mp4",
		"温泉夜_2.mp4":                "温泉夜/02.mp4",
		"老师_1.mp4":                 "老师/01.mp4",
		"《老师》3.mp4":                "老师/02.mp4",
		"0h22jsrt.mp4":             "Nana taipei/01.mp4",
		"娜娜 七夕节快乐 (AI增强4K).mp4":    "Nana taipei/娜娜 七夕节快乐 (AI增强4K).mp4",
	}
	if len(gotRel) != len(wantRel) {
		t.Fatalf("moved count = %d, want %d\ngot=%+v", len(gotRel), len(wantRel), gotRel)
	}
	for src, want := range wantRel {
		if gotRel[src] != want {
			t.Errorf("plan %q -> %q, want %q", src, gotRel[src], want)
		}
	}

	// 2. Verify TestSandbox matches buildCleanPlan
	sbDB := newTestDB(t)
	if err := sbDB.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	sbEng := New(sbDB, NewHub())
	sbRes, err := sbEng.TestSandbox(ctx, []string{
		"Nana taipei/睡衣特辑/01.mp4",
		"Nana taipei/睡衣特辑/02.mp4",
		"Nana taipei/温泉夜/温泉夜_1.mp4",
		"Nana taipei/老师/老师_1.mp4",
		"Nana taipei/睡衣特辑_03.mp4",
		"Nana taipei/娜娜 睡衣特辑 下.mp4",
		"Nana taipei/温泉夜_2.mp4",
		"Nana taipei/《老师》3.mp4",
		"Nana taipei/0h22jsrt.mp4",
		"Nana taipei/娜娜 七夕节快乐 (AI增强4K).mp4",
	}, "cn", false)
	if err != nil {
		t.Fatalf("TestSandbox error = %v", err)
	}
	sbWant := map[string]string{
		"Nana taipei/睡衣特辑/01.mp4":                "/library/cn/Nana taipei/睡衣特辑/01.mp4",
		"Nana taipei/睡衣特辑/02.mp4":                "/library/cn/Nana taipei/睡衣特辑/02.mp4",
		"Nana taipei/睡衣特辑_03.mp4":                "/library/cn/Nana taipei/睡衣特辑/03.mp4",
		"Nana taipei/娜娜 睡衣特辑 下.mp4":              "/library/cn/Nana taipei/睡衣特辑/04.mp4",
		"Nana taipei/温泉夜/温泉夜_1.mp4":              "/library/cn/Nana taipei/温泉夜/01.mp4",
		"Nana taipei/温泉夜_2.mp4":                  "/library/cn/Nana taipei/温泉夜/02.mp4",
		"Nana taipei/老师/老师_1.mp4":                "/library/cn/Nana taipei/老师/01.mp4",
		"Nana taipei/《老师》3.mp4":                  "/library/cn/Nana taipei/老师/02.mp4",
		"Nana taipei/0h22jsrt.mp4":               "/library/cn/Nana taipei/Nana taipei/01.mp4",
		"Nana taipei/娜娜 七夕节快乐 (AI增强4K).mp4":      "/library/cn/Nana taipei/Nana taipei/娜娜 七夕节快乐 (AI增强4K).mp4",
	}
	for _, r := range sbRes {
		if want, ok := sbWant[r.Input]; ok && r.TargetPath != want {
			t.Errorf("Sandbox(%q) = %q, want %q", r.Input, r.TargetPath, want)
		}
	}

	// 3. Verify execution + rollback on both mock CD2 and mock 115
	now := time.Unix(1735000000, 0)
	settled := now.Add(-2 * time.Hour).Unix()
	for _, backend := range []string{config.BackendCD2, config.Backend115} {
		t.Run(backend, func(t *testing.T) {
			database := newTestDB(t)
			ms := newBatchMockStorage(backend)
			ms.strictMissingDirs = true
			cnInbox := ms.ensurePath("/inbox/cn")
			ms.ensurePath("/library/cn")

			packDir := ms.addDir(cnInbox, "Nana taipei", settled)
			pajamaDir := ms.addDir(packDir, "睡衣特辑", settled)
			onsenDir := ms.addDir(packDir, "温泉夜", settled)
			teacherDir := ms.addDir(packDir, "老师", settled)

			idP1 := ms.addFile(pajamaDir, "01.mp4", 180*mb, settled)
			idP2 := ms.addFile(pajamaDir, "02.mp4", 185*mb, settled)
			idO1 := ms.addFile(onsenDir, "温泉夜_1.mp4", 190*mb, settled)
			idT1 := ms.addFile(teacherDir, "老师_1.mp4", 195*mb, settled)

			idP3 := ms.addFile(packDir, "睡衣特辑_03.mp4", 200*mb, settled)
			idP3Sub := ms.addFile(packDir, "睡衣特辑_03.chs.srt", 4096, settled)
			idP4 := ms.addFile(packDir, "娜娜 睡衣特辑 下.mp4", 205*mb, settled)
			idO2 := ms.addFile(packDir, "温泉夜_2.mp4", 210*mb, settled)
			idT2 := ms.addFile(packDir, "《老师》3.mp4", 215*mb, settled)
			idHash := ms.addFile(packDir, "0h22jsrt.mp4", 220*mb, settled)
			idSolo := ms.addFile(packDir, "娜娜 七夕节快乐 (AI增强4K).mp4", 230*mb, settled)

			runCfg := config.DefaultConfig()
			runCfg.Backend = backend
			runCfg.CnInbox = "/inbox/cn"
			runCfg.CnLibrary = "/library/cn"
			runCfg.Cover.Enabled = false
			runCfg.Engine.DryRun = false
			runCfg.Engine.MinVideoMB = 50
			runCfg.Engine.SettleMinutes = 10
			runCfg.Engine.MaxOpsPerRun = 200
			runCfg.Engine.ProtectUnknownFiles = true
			if backend == config.Backend115 {
				runCfg.Cookies115 = "UID=1001_A1_1; CID=2; SEID=3; KID=4"
			} else {
				runCfg.Cd2Address = "127.0.0.1:19798"
				runCfg.Cd2Token = "tok"
			}
			if err := database.SaveConfig(ctx, runCfg); err != nil {
				t.Fatal(err)
			}

			eng := New(database, NewHub(),
				WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
				WithNowFunc(func() time.Time { return now }),
				WithOpDelayOverride(0, 0),
			)
			rec, err := eng.RunOnce(ctx, nil, "manual")
			if err != nil {
				t.Fatalf("RunOnce(%s) error = %v", backend, err)
			}
			if rec.CnCount != 1 || rec.ReviewCount != 0 {
				t.Fatalf("RunOnce(%s) expected CnCount=1 ReviewCount=0, got %+v", backend, rec)
			}

			rootChildren := ms.listChildrenByPath("/library/cn/Nana taipei")
			var rootDirs, rootFiles []string
			for _, ch := range rootChildren {
				if ch.isDir {
					rootDirs = append(rootDirs, ch.name)
				} else {
					rootFiles = append(rootFiles, ch.name)
				}
			}
			if len(rootFiles) != 0 {
				t.Fatalf("%s expected ZERO loose files at root, got %v", backend, rootFiles)
			}
			slices.Sort(rootDirs)
			if !slices.Equal(rootDirs, []string{"Nana taipei", "温泉夜", "睡衣特辑", "老师"}) {
				t.Fatalf("%s root dirs = %v", backend, rootDirs)
			}

			if got := testNames(ms.listChildrenByPath("/library/cn/Nana taipei/睡衣特辑")); !slices.Equal(got, []string{"01.mp4", "02.mp4", "03.chs.srt", "03.mp4", "04.mp4"}) {
				t.Fatalf("%s 睡衣特辑 = %v", backend, got)
			}
			if got := testNames(ms.listChildrenByPath("/library/cn/Nana taipei/温泉夜")); !slices.Equal(got, []string{"01.mp4", "02.mp4"}) {
				t.Fatalf("%s 温泉夜 = %v", backend, got)
			}
			if got := testNames(ms.listChildrenByPath("/library/cn/Nana taipei/老师")); !slices.Equal(got, []string{"01.mp4", "02.mp4"}) {
				t.Fatalf("%s 老师 = %v", backend, got)
			}
			if got := testNames(ms.listChildrenByPath("/library/cn/Nana taipei/Nana taipei")); !slices.Equal(got, []string{"01.mp4", "娜娜 七夕节快乐 (AI增强4K).mp4"}) {
				t.Fatalf("%s Nana taipei bucket = %v", backend, got)
			}

			// Rollback restores original names and folders cleanly.
			rb, err := eng.RollbackRun(ctx, rec.ID)
			if err != nil || !rb.OK {
				t.Fatalf("%s RollbackRun = (%+v, %v)", backend, rb, err)
			}
			if backend == config.Backend115 {
				ms.mu.Lock()
				gotNames := []string{
					ms.nodes[idP1].name, ms.nodes[idP2].name, ms.nodes[idO1].name, ms.nodes[idT1].name,
					ms.nodes[idP3].name, ms.nodes[idP3Sub].name, ms.nodes[idP4].name,
					ms.nodes[idO2].name, ms.nodes[idT2].name, ms.nodes[idHash].name, ms.nodes[idSolo].name,
				}
				ms.mu.Unlock()
				wantOrig := []string{
					"01.mp4", "02.mp4", "温泉夜_1.mp4", "老师_1.mp4",
					"睡衣特辑_03.mp4", "睡衣特辑_03.chs.srt", "娜娜 睡衣特辑 下.mp4",
					"温泉夜_2.mp4", "《老师》3.mp4", "0h22jsrt.mp4", "娜娜 七夕节快乐 (AI增强4K).mp4",
				}
				if !slices.Equal(gotNames, wantOrig) {
					t.Fatalf("115 rollback names = %v, want %v", gotNames, wantOrig)
				}
			} else {
				restoredRoot := testNames(ms.listChildrenByPath("/inbox/cn/Nana taipei"))
				for _, want := range []string{"睡衣特辑_03.mp4", "睡衣特辑_03.chs.srt", "娜娜 睡衣特辑 下.mp4", "温泉夜_2.mp4", "《老师》3.mp4", "0h22jsrt.mp4", "娜娜 七夕节快乐 (AI增强4K).mp4"} {
					if !slices.Contains(restoredRoot, want) {
						t.Fatalf("CD2 rollback root missing %q in %v", want, restoredRoot)
					}
				}
				if got := testNames(ms.listChildrenByPath("/inbox/cn/Nana taipei/睡衣特辑")); !slices.Equal(got, []string{"01.mp4", "02.mp4"}) {
					t.Fatalf("CD2 rollback 睡衣特辑 = %v", got)
				}
			}
		})
	}
}

func TestCNHierarchy_RootSimilarGroupMergesIntoExistingSubfolderWithoutDuplicateDir(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.ProtectUnknownFiles = true

	t.Run("root_pair_merges_into_existing_child_without_dup_dir", func(t *testing.T) {
		entry := storage.Entry{ID: "/inbox/cn/某博主", Name: "某博主", IsDir: true}
		files := []storage.Entry{
			{ID: "/inbox/cn/某博主/睡衣特辑/01.mp4", Name: "01.mp4", Size: 180 * mb},
			{ID: "/inbox/cn/某博主/睡衣特辑_02.mp4", Name: "睡衣特辑_02.mp4", Size: 190 * mb},
			{ID: "/inbox/cn/某博主/睡衣特辑_03.mp4", Name: "睡衣特辑_03.mp4", Size: 200 * mb},
		}
		plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		gotRel := make(map[string]string, len(plan.Moves))
		for _, m := range plan.Moves {
			if m.SubDir != "睡衣特辑" {
				t.Fatalf("expected all videos in ONE 睡衣特辑 dir (no duplicate dir), got SubDir=%q for %q", m.SubDir, m.Source.Name)
			}
			gotRel[m.Source.Name] = m.TargetRelPath()
		}
		want := map[string]string{
			"01.mp4":      "睡衣特辑/01.mp4",
			"睡衣特辑_02.mp4": "睡衣特辑/02.mp4",
			"睡衣特辑_03.mp4": "睡衣特辑/03.mp4",
		}
		for k, w := range want {
			if gotRel[k] != w {
				t.Errorf("%q -> %q, want %q", k, gotRel[k], w)
			}
		}
	})

	t.Run("bonus_description_inside_series_folder_is_preserved", func(t *testing.T) {
		entry := storage.Entry{ID: "/inbox/cn/某博主", Name: "某博主", IsDir: true}
		files := []storage.Entry{
			{ID: "/inbox/cn/某博主/睡衣特辑/01.mp4", Name: "01.mp4", Size: 180 * mb},
			{ID: "/inbox/cn/某博主/睡衣特辑/睡衣特辑 拍摄花絮 (AI增强4K).mp4", Name: "睡衣特辑 拍摄花絮 (AI增强4K).mp4", Size: 190 * mb},
			{ID: "/inbox/cn/某博主/睡衣特辑_02.mp4", Name: "睡衣特辑_02.mp4", Size: 200 * mb},
		}
		plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		gotRel := make(map[string]string, len(plan.Moves))
		for _, m := range plan.Moves {
			gotRel[m.Source.Name] = m.TargetRelPath()
		}
		if gotRel["01.mp4"] != "睡衣特辑/01.mp4" ||
			gotRel["睡衣特辑_02.mp4"] != "睡衣特辑/02.mp4" ||
			gotRel["睡衣特辑 拍摄花絮 (AI增强4K).mp4"] != "睡衣特辑/睡衣特辑 拍摄花絮 (AI增强4K).mp4" {
			t.Fatalf("unexpected targets: %+v", gotRel)
		}
	})
}

func TestCNHierarchy_AmbiguousOrCreatorOnlyPrefixNeverFalseMerges(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.ProtectUnknownFiles = true

	t.Run("creator_only_prefix_stays_in_parent_bucket", func(t *testing.T) {
		entry := storage.Entry{ID: "/inbox/cn/娜娜合集", Name: "娜娜合集", IsDir: true}
		files := []storage.Entry{
			{ID: "/inbox/cn/娜娜合集/娜娜 旗袍/01.mp4", Name: "01.mp4", Size: 180 * mb},
			{ID: "/inbox/cn/娜娜合集/娜娜 睡衣/01.mp4", Name: "01.mp4", Size: 185 * mb},
			{ID: "/inbox/cn/娜娜合集/娜娜 温泉/01.mp4", Name: "01.mp4", Size: 190 * mb},
			{ID: "/inbox/cn/娜娜合集/娜娜 七夕.mp4", Name: "娜娜 七夕.mp4", Size: 200 * mb},
		}
		plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		for _, m := range plan.Moves {
			if m.Source.Name == "娜娜 七夕.mp4" {
				if m.SubDir != "娜娜合集" || m.TargetName != "娜娜 七夕.mp4" {
					t.Fatalf("娜娜 七夕.mp4 was falsely merged: got SubDir=%q TargetName=%q, want SubDir=娜娜合集", m.SubDir, m.TargetName)
				}
			}
		}
	})

	t.Run("ambiguous_multi_child_match_does_not_merge", func(t *testing.T) {
		entry := storage.Entry{ID: "/inbox/cn/合集测试", Name: "合集测试", IsDir: true}
		files := []storage.Entry{
			{ID: "/inbox/cn/合集测试/特别篇/温泉夜_1.mp4", Name: "温泉夜_1.mp4", Size: 180 * mb},
			{ID: "/inbox/cn/合集测试/特别篇/温泉夜_2.mp4", Name: "温泉夜_2.mp4", Size: 185 * mb},
			{ID: "/inbox/cn/合集测试/温泉夜/01.mp4", Name: "01.mp4", Size: 190 * mb},
			{ID: "/inbox/cn/合集测试/温泉夜_3.mp4", Name: "温泉夜_3.mp4", Size: 200 * mb},
		}
		plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		for _, m := range plan.Moves {
			if m.Source.Name == "温泉夜_3.mp4" {
				if m.SubDir != "合集测试" {
					t.Fatalf("ambiguous 温泉夜_3.mp4 must stay in parent bucket 合集测试, got SubDir=%q", m.SubDir)
				}
			}
		}
	})
}

func TestBuildCleanPlan_ExplicitShortDirNameNeverOverwrittenByAI(t *testing.T) {
	const mb = int64(1024 * 1024)
	const gb = int64(1024) * mb
	ctx := t.Context()

	var aiCalls atomic.Int32
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aiCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": `{"ok":true,"title":"日常聊天直播"}`}},
			},
		})
	}))
	defer aiSrv.Close()

	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 50
	cfg.Ai = config.AiConfig{
		Enabled: true,
		BaseURL: aiSrv.URL,
		APIKey:  "sk-test",
		Model:   "gpt-4o-mini",
	}
	advisor := ai.NewAdvisorFromConfig(cfg.Ai)
	if !advisor.Enabled() {
		t.Fatal("expected test AI advisor to be enabled")
	}

	// Verify weak-dir classifier distinguishes explicit creator names from generic/numeric/hash placeholders.
	for _, meaningful := range []string{"玩偶", "娜娜", "柚子猫", "糖心", "Nana_taipei"} {
		if isWeakCNSubdirName(meaningful, cfg.Words, cfg.Words.NormalizeSimplified) {
			t.Errorf("isWeakCNSubdirName(%q) = true, want false", meaningful)
		}
	}
	for _, weak := range []string{"新建文件夹", "001", "20261222", "a8f92d1c"} {
		if !isWeakCNSubdirName(weak, cfg.Words, cfg.Words.NormalizeSimplified) {
			t.Errorf("isWeakCNSubdirName(%q) = false, want true", weak)
		}
	}

	t.Run("explicit_2char_dir_玩偶_never_overwritten", func(t *testing.T) {
		aiCalls.Store(0)
		entry := storage.Entry{ID: "/inbox/cn/玩偶", Name: "玩偶", IsDir: true}
		files := []storage.Entry{
			{ID: "/inbox/cn/玩偶/日常聊天直播.mp4", Name: "日常聊天直播.mp4", Size: 3 * gb},
			{ID: "/inbox/cn/玩偶/香港玩偶_01.mp4", Name: "香港玩偶_01.mp4", Size: 500 * mb},
		}
		plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, advisor, planOptions{AllowAI: true})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if plan.CleanTitle != "玩偶" || plan.RelDir != "玩偶" {
			t.Fatalf("expected CleanTitle=玩偶 RelDir=玩偶, got CleanTitle=%q RelDir=%q", plan.CleanTitle, plan.RelDir)
		}
		if plan.AiUsed {
			t.Fatalf("expected plan.AiUsed=false for explicit dir 玩偶, got true")
		}
		if got := aiCalls.Load(); got != 0 {
			t.Fatalf("expected aiCalls=0 for explicit dir 玩偶, got %d", got)
		}
	})

	t.Run("explicit_3char_dir_柚子猫_never_overwritten", func(t *testing.T) {
		aiCalls.Store(0)
		entry := storage.Entry{ID: "/inbox/cn/柚子猫", Name: "柚子猫", IsDir: true}
		files := []storage.Entry{
			{ID: "/inbox/cn/柚子猫/日常聊天直播.mp4", Name: "日常聊天直播.mp4", Size: 2 * gb},
		}
		plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, advisor, planOptions{AllowAI: true})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if plan.CleanTitle != "柚子猫" || plan.RelDir != "柚子猫" {
			t.Fatalf("expected CleanTitle=柚子猫 RelDir=柚子猫, got CleanTitle=%q RelDir=%q", plan.CleanTitle, plan.RelDir)
		}
		if plan.AiUsed {
			t.Fatalf("expected plan.AiUsed=false for explicit dir 柚子猫, got true")
		}
		if got := aiCalls.Load(); got != 0 {
			t.Fatalf("expected aiCalls=0 for explicit dir 柚子猫, got %d", got)
		}
	})

	t.Run("generic_or_weak_dir_still_uses_AI_RefineTitle", func(t *testing.T) {
		for _, dirName := range []string{"新建文件夹", "001"} {
			t.Run(dirName, func(t *testing.T) {
				aiCalls.Store(0)
				entry := storage.Entry{ID: "/inbox/cn/" + dirName, Name: dirName, IsDir: true}
				files := []storage.Entry{
					{ID: "/inbox/cn/" + dirName + "/ab.mp4", Name: "ab.mp4", Size: 200 * mb},
				}
				plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, advisor, planOptions{AllowAI: true})
				if err != nil {
					t.Fatalf("buildResourcePlan(%s) error = %v", dirName, err)
				}
				if got := aiCalls.Load(); got < 1 {
					t.Fatalf("expected aiCalls >= 1 for weak/generic dir %q, got %d", dirName, got)
				}
				if !plan.AiUsed || plan.CleanTitle != "日常聊天直播" || plan.RelDir != "日常聊天直播" {
					t.Fatalf("expected AI refined title 日常聊天直播 for %q, got AiUsed=%v CleanTitle=%q RelDir=%q", dirName, plan.AiUsed, plan.CleanTitle, plan.RelDir)
				}
			})
		}
	})
}
