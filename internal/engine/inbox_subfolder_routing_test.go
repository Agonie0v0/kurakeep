package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func buildMixedSubfolderTestConfig(backend string) config.AppConfig {
	cfg := config.DefaultConfig()
	cfg.Backend = backend
	cfg.MixedInbox = "/inbox"
	cfg.JavLibrary = "/library/jav"
	cfg.CnLibrary = "/library/cn"
	cfg.Categories = append(cfg.Categories, config.CategoryConfig{
		ID:           "onlyfans",
		Name:         "OnlyFans",
		Enabled:      true,
		Pipeline:     config.PipelineClean,
		Scraper:      config.ScraperNone,
		LibraryDir:   "/library/onlyfans",
		OrganizeMode: config.OrganizeModeMove,
		MatchRules: config.CategoryMatchRule{
			Keywords: []string{"onlyfans"},
		},
	})
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Cover.Enabled = false
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.SettleMinutes = 10
	cfg.Engine.MaxOpsPerRun = 200
	cfg.Engine.ProtectUnknownFiles = true
	if backend == config.Backend115 {
		cfg.Cookies115 = "UID=1001_A1_1; CID=2; SEID=3; KID=4"
	} else {
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
	}
	return cfg
}

func TestMixedInbox_CrossCategorySubfoldersRoutedSeparately_CD2And115(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	now := time.Unix(1735000000, 0)
	settled := now.Add(-2 * time.Hour).Unix()

	for _, backend := range []string{config.BackendCD2, config.Backend115} {
		t.Run(backend, func(t *testing.T) {
			database := newTestDB(t)
			scraperFactory, _ := newMockScraperFactory(t, nil, nil)
			ms := newBatchMockStorage(backend)
			ms.strictMissingDirs = true

			inbox := ms.ensurePath("/inbox")
			ms.ensurePath("/library/jav")
			ms.ensurePath("/library/cn")
			ms.ensurePath("/library/onlyfans")

			packDir := ms.addDir(inbox, "打包资源", settled)
			sub1 := ms.addDir(packDir, "文件夹1", settled)
			v1 := ms.addFile(sub1, "SSIS-001.mp4", 300*mb, settled)

			sub2 := ms.addDir(packDir, "文件夹2", settled)
			v2 := ms.addFile(sub2, "某国产约拍.mp4", 220*mb, settled)

			sub3 := ms.addDir(packDir, "文件夹3", settled)
			v3 := ms.addFile(sub3, "OnlyFans_Nana.mp4", 240*mb, settled)

			cfg := buildMixedSubfolderTestConfig(backend)
			if err := database.SaveConfig(ctx, cfg); err != nil {
				t.Fatalf("SaveConfig error = %v", err)
			}

			eng := New(database, NewHub(),
				WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
				WithScraperFactory(scraperFactory),
				WithNowFunc(func() time.Time { return now }),
				WithOpDelayOverride(0, 0),
			)

			rec, err := eng.RunOnce(ctx, nil, "manual")
			if err != nil {
				t.Fatalf("RunOnce error = %v", err)
			}
			if rec.IngestedCount != 3 || rec.JavCount != 1 || rec.CnCount != 1 || rec.ReviewCount != 0 {
				t.Fatalf("unexpected run stats: %+v", rec)
			}
			if rec.CategoryCounts["onlyfans"] != 1 {
				t.Fatalf("expected CategoryCounts[onlyfans]=1, got %+v", rec.CategoryCounts)
			}

			// 1. Assert each subfolder routed to its exact target category library with preserved folder identity.
			if got := testNames(ms.listChildrenByPath("/library/jav/三上悠亚/SSIS-001 日本語タイトル")); !slices.Equal(got, []string{"SSIS-001.mp4"}) {
				t.Fatalf("jav target mismatch: got %v", got)
			}
			cnDirs := testNames(ms.listChildrenByPath("/library/cn"))
			if !slices.Equal(cnDirs, []string{"文件夹2"}) {
				t.Fatalf("expected preserved CN folder 文件夹2 in /library/cn, got %v", cnDirs)
			}
			if got := testNames(ms.listChildrenByPath("/library/cn/文件夹2")); len(got) != 1 {
				t.Fatalf("expected 1 video in /library/cn/文件夹2, got %v", got)
			}
			ofDirs := testNames(ms.listChildrenByPath("/library/onlyfans"))
			if !slices.Equal(ofDirs, []string{"文件夹3"}) {
				t.Fatalf("expected preserved OnlyFans folder 文件夹3 in /library/onlyfans, got %v", ofDirs)
			}
			if got := testNames(ms.listChildrenByPath("/library/onlyfans/文件夹3")); len(got) != 1 {
				t.Fatalf("expected 1 video in /library/onlyfans/文件夹3, got %v", got)
			}

			// 2. Assert emptied child dirs AND emptied outer container dir were cleaned up.
			for _, removed := range []string{sub1, sub2, sub3, packDir} {
				if ms.exists(removed) {
					t.Fatalf("expected emptied source dir %q to be deleted", removed)
				}
			}
			if rem := ms.listChildrenByPath("/inbox"); len(rem) != 0 {
				t.Fatalf("expected /inbox empty after split ingest, got %+v", rem)
			}

			// 3. Assert RollbackRun cleanly restores everything.
			rb, err := eng.RollbackRun(ctx, rec.ID)
			if err != nil || !rb.OK || rb.Failed != 0 {
				t.Fatalf("RollbackRun = (%+v, %v)", rb, err)
			}
			if backend == config.Backend115 {
				ms.mu.Lock()
				gotNames := []string{ms.nodes[v1].name, ms.nodes[v2].name, ms.nodes[v3].name}
				ms.mu.Unlock()
				wantOrig := []string{"SSIS-001.mp4", "某国产约拍.mp4", "OnlyFans_Nana.mp4"}
				if !slices.Equal(gotNames, wantOrig) {
					t.Fatalf("115 rollback did not restore original names: got %v, want %v", gotNames, wantOrig)
				}
			} else {
				if got := testNames(ms.listChildrenByPath("/inbox/打包资源/文件夹1")); !slices.Equal(got, []string{"SSIS-001.mp4"}) {
					t.Fatalf("CD2 rollback 文件夹1 = %v", got)
				}
				if got := testNames(ms.listChildrenByPath("/inbox/打包资源/文件夹2")); !slices.Equal(got, []string{"某国产约拍.mp4"}) {
					t.Fatalf("CD2 rollback 文件夹2 = %v", got)
				}
				if got := testNames(ms.listChildrenByPath("/inbox/打包资源/文件夹3")); !slices.Equal(got, []string{"OnlyFans_Nana.mp4"}) {
					t.Fatalf("CD2 rollback 文件夹3 = %v", got)
				}
			}
		})
	}
}

func TestMixedInbox_SameCategoryCreatorPackNotSplit(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	cfg := buildMixedSubfolderTestConfig(config.BackendCD2)

	cases := []struct {
		name  string
		files []storage.Entry
		rels  map[string]string
	}{
		{
			name: "serial_videos_in_subfolders",
			files: []storage.Entry{
				{ID: "/inbox/Nana taipei/睡衣特辑/01.mp4", Name: "01.mp4", Size: 200 * mb},
				{ID: "/inbox/Nana taipei/温泉合集/02.mp4", Name: "02.mp4", Size: 210 * mb},
			},
			rels: map[string]string{
				"/inbox/Nana taipei/睡衣特辑/01.mp4": "睡衣特辑",
				"/inbox/Nana taipei/温泉合集/02.mp4": "温泉合集",
			},
		},
		{
			name: "titled_videos_in_subfolders",
			files: []storage.Entry{
				{ID: "/inbox/Nana taipei/睡衣特辑/海边约拍.mp4", Name: "海边约拍.mp4", Size: 200 * mb},
				{ID: "/inbox/Nana taipei/温泉合集/温泉夜.mp4", Name: "温泉夜.mp4", Size: 210 * mb},
			},
			rels: map[string]string{
				"/inbox/Nana taipei/睡衣特辑/海边约拍.mp4": "睡衣特辑",
				"/inbox/Nana taipei/温泉合集/温泉夜.mp4":  "温泉合集",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item := inboxWorkItem{
				entry:     storage.Entry{ID: "/inbox/Nana taipei", Name: "Nana taipei", IsDir: true},
				inboxRef:  "/inbox",
				inboxID:   "/inbox",
				routeHint: "mixed",
			}
			units, wasSplit := splitWorkUnitsIfMultiWork(ctx, nil, item, tc.files, nil, tc.rels, cfg)
			if wasSplit || len(units) != 1 || units[0].entry.ID != item.entry.ID {
				t.Fatalf("expected creator pack NOT split, got wasSplit=%v units=%+v", wasSplit, units)
			}
		})
	}
}

func TestDedicatedInbox_NeverSplitsSubfolders(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	cfg := buildMixedSubfolderTestConfig(config.BackendCD2)

	files := []storage.Entry{
		{ID: "/inbox/sub/文件夹1/SSIS-001.mp4", Name: "SSIS-001.mp4", Size: 200 * mb},
		{ID: "/inbox/sub/文件夹2/某国产约拍.mp4", Name: "某国产约拍.mp4", Size: 210 * mb},
		{ID: "/inbox/sub/文件夹3/OnlyFans_Nana.mp4", Name: "OnlyFans_Nana.mp4", Size: 220 * mb},
	}
	rels := map[string]string{
		"/inbox/sub/文件夹1/SSIS-001.mp4":      "文件夹1",
		"/inbox/sub/文件夹2/某国产约拍.mp4":         "文件夹2",
		"/inbox/sub/文件夹3/OnlyFans_Nana.mp4": "文件夹3",
	}

	for _, route := range []string{"onlyfans", "cn"} {
		t.Run(route, func(t *testing.T) {
			item := inboxWorkItem{
				entry:     storage.Entry{ID: "/inbox/sub", Name: "博主资源合集", IsDir: true},
				inboxRef:  "/inbox",
				inboxID:   "/inbox",
				routeHint: route,
			}
			units, wasSplit := splitWorkUnitsIfMultiWork(ctx, nil, item, files, nil, rels, cfg)
			if wasSplit || len(units) != 1 || units[0].entry.ID != item.entry.ID {
				t.Fatalf("dedicated route %q must NOT split subfolders, got wasSplit=%v units=%+v", route, wasSplit, units)
			}
		})
	}
}

func TestMixedInbox_NestedSubdirsInsideSplitChildDirReRooted(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	now := time.Unix(1735000000, 0)
	settled := now.Add(-2 * time.Hour).Unix()

	for _, backend := range []string{config.BackendCD2, config.Backend115} {
		t.Run(backend, func(t *testing.T) {
			database := newTestDB(t)
			scraperFactory, _ := newMockScraperFactory(t, nil, nil)
			ms := newBatchMockStorage(backend)
			ms.strictMissingDirs = true

			inbox := ms.ensurePath("/inbox")
			ms.ensurePath("/library/jav")
			ms.ensurePath("/library/cn")

			packDir := ms.addDir(inbox, "打包资源", settled)
			sub1 := ms.addDir(packDir, "文件夹1", settled)
			ms.addFile(sub1, "SSIS-001.mp4", 300*mb, settled)

			cnDir := ms.addDir(packDir, "国产合集", settled)
			nestedDir := ms.addDir(cnDir, "子专辑", settled)
			nestedV1 := ms.addFile(nestedDir, "01.mp4", 200*mb, settled)
			nestedV2 := ms.addFile(nestedDir, "02.mp4", 210*mb, settled)

			cfg := buildMixedSubfolderTestConfig(backend)

			// 1. Unit-level check on splitWorkUnitsIfMultiWork re-rooted fileRelDirs.
			packEntry := storage.Entry{ID: packDir, Name: "打包资源", IsDir: true, Mtime: settled}
			files, fileParents, fileRelDirs, err := storage.CollectResourceExcludingWithMeta(ctx, ms, packEntry, storage.DefaultMaxCollectDepth, nil)
			if err != nil {
				t.Fatalf("CollectResourceExcludingWithMeta err = %v", err)
			}
			units, wasSplit := splitWorkUnitsIfMultiWork(ctx, ms, inboxWorkItem{
				entry:     packEntry,
				inboxRef:  "/inbox",
				inboxID:   inbox,
				routeHint: "mixed",
			}, files, fileParents, fileRelDirs, cfg)
			if !wasSplit || len(units) != 2 {
				t.Fatalf("expected 2 split units, got wasSplit=%v units=%+v", wasSplit, units)
			}
			var cnUnit *splitWorkUnit
			for i := range units {
				if units[i].entry.Name == "国产合集" {
					cnUnit = &units[i]
					break
				}
			}
			if cnUnit == nil || !cnUnit.entry.IsDir {
				t.Fatalf("expected IsDir=true split unit for 国产合集, got %+v", units)
			}
			if got := cnUnit.fileRelDirs[nestedV1]; got != "子专辑" {
				t.Fatalf("re-rooted fileRelDirs[01.mp4] = %q, want %q", got, "子专辑")
			}
			if got := cnUnit.fileRelDirs[nestedV2]; got != "子专辑" {
				t.Fatalf("re-rooted fileRelDirs[02.mp4] = %q, want %q", got, "子专辑")
			}

			// 2. End-to-end RunOnce check: must NOT double-nest 国产合集/国产合集/子专辑!
			if err := database.SaveConfig(ctx, cfg); err != nil {
				t.Fatalf("SaveConfig error = %v", err)
			}
			eng := New(database, NewHub(),
				WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
				WithScraperFactory(scraperFactory),
				WithNowFunc(func() time.Time { return now }),
				WithOpDelayOverride(0, 0),
			)
			rec, err := eng.RunOnce(ctx, nil, "manual")
			if err != nil {
				t.Fatalf("RunOnce error = %v", err)
			}
			if rec.JavCount != 1 || rec.CnCount != 1 || rec.ReviewCount != 0 {
				t.Fatalf("unexpected run stats: %+v", rec)
			}
			if got := testNames(ms.listChildrenByPath("/library/cn/国产合集")); !slices.Equal(got, []string{"子专辑"}) {
				t.Fatalf("expected /library/cn/国产合集 to contain only [子专辑] (no double-nesting), got %v", got)
			}
			if got := testNames(ms.listChildrenByPath("/library/cn/国产合集/子专辑")); !slices.Equal(got, []string{"01.mp4", "02.mp4"}) {
				t.Fatalf("expected /library/cn/国产合集/子专辑 to contain [01.mp4 02.mp4], got %v", got)
			}
		})
	}
}

func TestMixedInbox_CrossCategoryWithRootLooseVideoAndProtectedLeftover(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	now := time.Unix(1735000000, 0)
	settled := now.Add(-2 * time.Hour).Unix()

	for _, backend := range []string{config.BackendCD2, config.Backend115} {
		t.Run(backend, func(t *testing.T) {
			database := newTestDB(t)
			scraperFactory, _ := newMockScraperFactory(t, nil, nil)
			ms := newBatchMockStorage(backend)
			ms.strictMissingDirs = true

			inbox := ms.ensurePath("/inbox")
			ms.ensurePath("/library/jav")
			ms.ensurePath("/library/cn")

			packDir := ms.addDir(inbox, "打包资源", settled)
			sub1 := ms.addDir(packDir, "文件夹1", settled)
			ms.addFile(sub1, "SSIS-001.mp4", 300*mb, settled)
			ms.addFile(packDir, "国产独立.mp4", 220*mb, settled)
			protectedNote := ms.addFile(packDir, "notes.txt", 256, settled)

			cfg := buildMixedSubfolderTestConfig(backend)
			if err := database.SaveConfig(ctx, cfg); err != nil {
				t.Fatalf("SaveConfig error = %v", err)
			}

			eng := New(database, NewHub(),
				WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
				WithScraperFactory(scraperFactory),
				WithNowFunc(func() time.Time { return now }),
				WithOpDelayOverride(0, 0),
			)

			rec, err := eng.RunOnce(ctx, nil, "manual")
			if err != nil {
				t.Fatalf("RunOnce error = %v", err)
			}
			if rec.JavCount != 1 || rec.CnCount != 1 || rec.ReviewCount != 0 {
				t.Fatalf("unexpected run stats: %+v", rec)
			}

			// Both works routed to their respective libraries.
			if got := testNames(ms.listChildrenByPath("/library/jav/三上悠亚/SSIS-001 日本語タイトル")); !slices.Equal(got, []string{"SSIS-001.mp4"}) {
				t.Fatalf("jav target mismatch: got %v", got)
			}
			if got := testNames(ms.listChildrenByPath("/library/cn/国产独立")); !slices.Equal(got, []string{"国产独立.mp4"}) {
				t.Fatalf("cn target mismatch: got %v", got)
			}

			// Emptied child dir cleaned up, while outer container and protected notes.txt are preserved!
			if ms.exists(sub1) {
				t.Fatalf("expected emptied child dir %q cleaned up", sub1)
			}
			if !ms.exists(packDir) || !ms.exists(protectedNote) {
				t.Fatalf("expected outer container %q and protected file %q preserved", packDir, protectedNote)
			}
		})
	}
}

func TestMixedInbox_ScrapeMultiSubdirsGenericWrapperAndSingleSubdirGuard(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	cfg := buildMixedSubfolderTestConfig(config.BackendCD2)

	t.Run("multi_subfolder_scrape_works_split_preserving_dirs", func(t *testing.T) {
		item := inboxWorkItem{
			entry:     storage.Entry{ID: "/inbox/打包", Name: "打包", IsDir: true},
			inboxRef:  "/inbox",
			inboxID:   "/inbox",
			routeHint: "mixed",
		}
		files := []storage.Entry{
			{ID: "/inbox/打包/SSIS-001/SSIS-001.mp4", Name: "SSIS-001.mp4", Size: 300 * mb},
			{ID: "/inbox/打包/HEYZO-3120/HEYZO-3120.mp4", Name: "HEYZO-3120.mp4", Size: 300 * mb},
		}
		rels := map[string]string{
			"/inbox/打包/SSIS-001/SSIS-001.mp4":     "SSIS-001",
			"/inbox/打包/HEYZO-3120/HEYZO-3120.mp4": "HEYZO-3120",
		}
		units, wasSplit := splitWorkUnitsIfMultiWork(ctx, nil, item, files, nil, rels, cfg)
		if !wasSplit || len(units) != 2 {
			t.Fatalf("expected 2 subfolder units, got wasSplit=%v units=%+v", wasSplit, units)
		}
		if !units[0].entry.IsDir || !units[1].entry.IsDir {
			t.Fatalf("expected IsDir=true units, got %+v", units)
		}
	})

	t.Run("generic_wrapper_with_multiple_cn_subfolders_splits_preserving_dirs", func(t *testing.T) {
		item := inboxWorkItem{
			entry:     storage.Entry{ID: "/inbox/新建文件夹", Name: "新建文件夹", IsDir: true},
			inboxRef:  "/inbox",
			inboxID:   "/inbox",
			routeHint: "mixed",
		}
		files := []storage.Entry{
			{ID: "/inbox/新建文件夹/专题1/01.mp4", Name: "01.mp4", Size: 200 * mb},
			{ID: "/inbox/新建文件夹/专题2/02.mp4", Name: "02.mp4", Size: 210 * mb},
		}
		rels := map[string]string{
			"/inbox/新建文件夹/专题1/01.mp4": "专题1",
			"/inbox/新建文件夹/专题2/02.mp4": "专题2",
		}
		units, wasSplit := splitWorkUnitsIfMultiWork(ctx, nil, item, files, nil, rels, cfg)
		if !wasSplit || len(units) != 2 || !units[0].entry.IsDir || !units[1].entry.IsDir {
			t.Fatalf("expected 2 IsDir=true units for generic wrapper, got wasSplit=%v units=%+v", wasSplit, units)
		}
	})

	t.Run("single_subfolder_container_not_split", func(t *testing.T) {
		item := inboxWorkItem{
			entry:     storage.Entry{ID: "/inbox/20261222", Name: "20261222", IsDir: true},
			inboxRef:  "/inbox",
			inboxID:   "/inbox",
			routeHint: "mixed",
		}
		files := []storage.Entry{
			{ID: "/inbox/20261222/OnlyFans/01.mp4", Name: "01.mp4", Size: 200 * mb},
		}
		rels := map[string]string{
			"/inbox/20261222/OnlyFans/01.mp4": "OnlyFans",
		}
		units, wasSplit := splitWorkUnitsIfMultiWork(ctx, nil, item, files, nil, rels, cfg)
		if wasSplit || len(units) != 1 || units[0].entry.ID != item.entry.ID {
			t.Fatalf("single subfolder container must NOT split, got wasSplit=%v units=%+v", wasSplit, units)
		}
	})
}
