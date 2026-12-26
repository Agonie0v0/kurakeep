package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestCNHierarchicalPack_NoLooseFilesAtRoot_PlanAndSandbox(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.ProtectUnknownFiles = true

	entry := storage.Entry{ID: "/inbox/cn/【91porn.com】OnlyFans某博主", Name: "【91porn.com】OnlyFans某博主", IsDir: true}
	files := []storage.Entry{
		// Pre-existing subfolder 1 (only garbled videos -> stays flat inside cleaned subfolder "睡衣特辑")
		{ID: "/inbox/cn/【91porn.com】OnlyFans某博主/[91porn.com] 睡衣特辑/0h11aaaa11bb22cc_source.mp4", Name: "0h11aaaa11bb22cc_source.mp4", Size: 180 * mb},
		{ID: "/inbox/cn/【91porn.com】OnlyFans某博主/[91porn.com] 睡衣特辑/0h99dddd88ee77ff_source.mp4", Name: "0h99dddd88ee77ff_source.mp4", Size: 190 * mb},
		// Pre-existing subfolder 2 (mix of similar-title cluster + standalone video -> recursively bucketed!)
		{ID: "/inbox/cn/【91porn.com】OnlyFans某博主/【最新首发】温泉合集/温泉夜_1.mp4", Name: "温泉夜_1.mp4", Size: 200 * mb},
		{ID: "/inbox/cn/【91porn.com】OnlyFans某博主/【最新首发】温泉合集/温泉夜_2.mp4", Name: "温泉夜_2.mp4", Size: 210 * mb},
		{ID: "/inbox/cn/【91porn.com】OnlyFans某博主/【最新首发】温泉合集/独立花絮 (AI增强4K).mp4", Name: "独立花絮 (AI增强4K).mp4", Size: 160 * mb},
		// Root similar-title cluster + subtitle
		{ID: "/inbox/cn/【91porn.com】OnlyFans某博主/海边约拍_0h22jsrt.mp4", Name: "海边约拍_0h22jsrt.mp4", Size: 240 * mb},
		{ID: "/inbox/cn/【91porn.com】OnlyFans某博主/海边约拍_9k3a1p8z (AI增强4K).mp4", Name: "海边约拍_9k3a1p8z (AI增强4K).mp4", Size: 260 * mb},
		{ID: "/inbox/cn/【91porn.com】OnlyFans某博主/海边约拍_0h22jsrt.chs.srt", Name: "海边约拍_0h22jsrt.chs.srt", Size: 4096},
		// Root pure random hashes & bare serial
		{ID: "/inbox/cn/【91porn.com】OnlyFans某博主/0h22jsrtbpem31p3ht7a7_source_3840x2160_ahq-12.mp4", Name: "0h22jsrtbpem31p3ht7a7_source_3840x2160_ahq-12.mp4", Size: 300 * mb},
		{ID: "/inbox/cn/【91porn.com】OnlyFans某博主/0hg3k0d30fernzdzuquiq_source.mp4", Name: "0hg3k0d30fernzdzuquiq_source.mp4", Size: 280 * mb},
		{ID: "/inbox/cn/【91porn.com】OnlyFans某博主/1.mp4", Name: "1.mp4", Size: 250 * mb},
		// Root standalone titled video + subtitle
		{ID: "/inbox/cn/【91porn.com】OnlyFans某博主/2.8私信 萝卜插入双洞（AI增强4K）.mp4", Name: "2.8私信 萝卜插入双洞（AI增强4K）.mp4", Size: 310 * mb},
		{ID: "/inbox/cn/【91porn.com】OnlyFans某博主/2.8私信 萝卜插入双洞（AI增强4K）.chs.srt", Name: "2.8私信 萝卜插入双洞（AI增强4K）.chs.srt", Size: 4096},
		// Junk-only subfolder + tiny clip -> must NOT create a folder and must go to Junk
		{ID: "/inbox/cn/【91porn.com】OnlyFans某博主/广告目录/最新地址.txt", Name: "最新地址.txt", Size: 128},
		{ID: "/inbox/cn/【91porn.com】OnlyFans某博主/preview.mp4", Name: "preview.mp4", Size: 5 * mb},
	}

	plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
	if err != nil {
		t.Fatalf("buildResourcePlan error = %v", err)
	}
	if plan.NeedsReview || len(plan.ProtectedFiles) != 0 {
		t.Fatalf("unexpected review/protected: needsReview=%v reason=%q protected=%+v", plan.NeedsReview, plan.Reason, plan.ProtectedFiles)
	}
	if plan.CleanTitle != "某博主" || plan.TargetDir != "/library/cn/某博主" {
		t.Fatalf("unexpected root target: cleanTitle=%q targetDir=%q", plan.CleanTitle, plan.TargetDir)
	}

	gotRel := make(map[string]string, len(plan.Moves))
	for _, m := range plan.Moves {
		if strings.TrimSpace(m.SubDir) == "" {
			t.Fatalf("expected ZERO loose files at root of 某博主, got %+v", m)
		}
		gotRel[m.Source.Name] = m.TargetRelPath()
	}

	wantRel := map[string]string{
		"0h11aaaa11bb22cc_source.mp4":                       "睡衣特辑/01.mp4",
		"0h99dddd88ee77ff_source.mp4":                       "睡衣特辑/02.mp4",
		"温泉夜_1.mp4":                                         "温泉合集/温泉夜/01.mp4",
		"温泉夜_2.mp4":                                         "温泉合集/温泉夜/02.mp4",
		"独立花絮 (AI增强4K).mp4":                                 "温泉合集/温泉合集/独立花絮.mp4",
		"海边约拍_0h22jsrt.mp4":                                 "海边约拍/01.mp4",
		"海边约拍_9k3a1p8z (AI增强4K).mp4":                        "海边约拍/02.mp4",
		"海边约拍_0h22jsrt.chs.srt":                             "海边约拍/01.chs.srt",
		"0h22jsrtbpem31p3ht7a7_source_3840x2160_ahq-12.mp4": "某博主/01.mp4",
		"0hg3k0d30fernzdzuquiq_source.mp4":                  "某博主/02.mp4",
		"1.mp4":                                             "某博主/03.mp4",
		"2.8私信 萝卜插入双洞（AI增强4K）.mp4":                          "某博主/2.8私信 萝卜插入双洞.mp4",
		"2.8私信 萝卜插入双洞（AI增强4K）.chs.srt":                      "某博主/2.8私信 萝卜插入双洞.chs.srt",
	}
	if len(gotRel) != len(wantRel) {
		t.Fatalf("moved count = %d, want %d\ngot=%+v", len(gotRel), len(wantRel), gotRel)
	}
	for src, want := range wantRel {
		if gotRel[src] != want {
			t.Errorf("source %q -> %q, want %q", src, gotRel[src], want)
		}
	}
	for _, m := range plan.Moves {
		if strings.Contains(m.SubDir, "2.8私信") {
			t.Fatalf("must NOT create standalone single-video folder, got SubDir=%q", m.SubDir)
		}
	}
	if len(plan.Junk) != 2 {
		t.Fatalf("expected 2 junk files (最新地址.txt + preview.mp4), got %+v", plan.Junk)
	}

	// Verify TestSandbox produces identical hierarchical paths.
	database := newTestDB(t)
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	eng := New(database, NewHub())
	sbRes, err := eng.TestSandbox(ctx, []string{
		"【91porn.com】OnlyFans某博主/[91porn.com] 睡衣特辑/0h11aaaa11bb22cc_source.mp4",
		"【91porn.com】OnlyFans某博主/[91porn.com] 睡衣特辑/0h99dddd88ee77ff_source.mp4",
		"【91porn.com】OnlyFans某博主/海边约拍_0h22jsrt.mp4",
		"【91porn.com】OnlyFans某博主/海边约拍_9k3a1p8z (AI增强4K).mp4",
		"【91porn.com】OnlyFans某博主/0h22jsrtbpem31p3ht7a7_source_3840x2160_ahq-12.mp4",
		"【91porn.com】OnlyFans某博主/2.8私信 萝卜插入双洞（AI增强4K）.mp4",
	}, "cn", false)
	if err != nil {
		t.Fatalf("TestSandbox error = %v", err)
	}
	sbWant := map[string]string{
		"【91porn.com】OnlyFans某博主/[91porn.com] 睡衣特辑/0h11aaaa11bb22cc_source.mp4":     "/library/cn/某博主/睡衣特辑/01.mp4",
		"【91porn.com】OnlyFans某博主/海边约拍_0h22jsrt.mp4":                                 "/library/cn/某博主/海边约拍/01.mp4",
		"【91porn.com】OnlyFans某博主/海边约拍_9k3a1p8z (AI增强4K).mp4":                        "/library/cn/某博主/海边约拍/02.mp4",
		"【91porn.com】OnlyFans某博主/0h22jsrtbpem31p3ht7a7_source_3840x2160_ahq-12.mp4": "/library/cn/某博主/某博主/01.mp4",
		"【91porn.com】OnlyFans某博主/2.8私信 萝卜插入双洞（AI增强4K）.mp4":                          "/library/cn/某博主/某博主/2.8私信 萝卜插入双洞.mp4",
	}
	for _, r := range sbRes {
		if want, ok := sbWant[r.Input]; ok && r.TargetPath != want {
			t.Errorf("Sandbox(%q) = %q, want %q", r.Input, r.TargetPath, want)
		}
	}
}

func TestCNHierarchicalPack_P115AndCD2_ExecuteRollbackStrmCover(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	now := time.Unix(1735000000, 0)
	settled := now.Add(-2 * time.Hour).Unix()

	for _, backend := range []string{config.Backend115, config.BackendCD2} {
		t.Run(backend, func(t *testing.T) {
			database := newTestDB(t)
			ms := newBatchMockStorage(backend)
			ms.strictMissingDirs = true
			cnInbox := ms.ensurePath("/inbox/cn")
			ms.ensurePath("/library/cn")

			// Big pack with pre-existing subfolder + root similar-title pair + root garbled pair + standalone video + bundled cover.
			packDir := ms.addDir(cnInbox, "【91porn.com】某博主", settled)
			subDir := ms.addDir(packDir, "[91porn.com] 睡衣特辑", settled)
			subV1 := ms.addFile(subDir, "0h11aaaa11bb22cc_source.mp4", 180*mb, settled)
			subV2 := ms.addFile(subDir, "0h99dddd88ee77ff_source.mp4", 190*mb, settled)

			simV1 := ms.addFile(packDir, "海边约拍_0h22jsrt.mp4", 220*mb, settled)
			simV2 := ms.addFile(packDir, "海边约拍_9k3a1p8z.mp4", 230*mb, settled)
			simSub := ms.addFile(packDir, "海边约拍_0h22jsrt.chs.srt", 4096, settled)

			hashV1 := ms.addFile(packDir, "0h22jsrtbpem31p3ht7a7_source.mp4", 250*mb, settled)
			hashV2 := ms.addFile(packDir, "0hg3k0d30fernzdzuquiq_source.mp4", 260*mb, settled)

			soloV := ms.addFile(packDir, "2.8私信 萝卜插入双洞 (AI增强4K).mp4", 300*mb, settled)
			posterID := ms.addFile(packDir, "poster.jpg", 64*1024, settled)
			ms.setBlob(posterID, makeEngineTestJPEG(t, 640, 960))

			strmRoot := t.TempDir()
			cfg := config.DefaultConfig()
			cfg.Backend = backend
			cfg.CnInbox = cnInbox
			cfg.CnLibrary = "/library/cn"
			cfg.Engine.DryRun = false
			cfg.Engine.MinVideoMB = 50
			cfg.Engine.SettleMinutes = 10
			cfg.Engine.MaxOpsPerRun = 200
			cfg.Engine.ProtectUnknownFiles = true
			cfg.Cover = config.CoverConfig{
				Enabled:            true,
				Mode:               config.CoverModeLocalStrm,
				LocalStrmRoot:      strmRoot,
				PreferBundledImage: true,
				CaptureEnabled:     false,
				GenerateFanart:     true,
				GenerateNfo:        true,
			}
			cfg.Strm = config.StrmConfig{
				Enabled:         true,
				OutputRoot:      strmRoot,
				LayoutMode:      config.StrmLayoutPreserveCategory,
				ContentMode:     config.StrmContentKuraKeep302,
				PlaybackBaseURL: "http://127.0.0.1:18218",
				PlaybackMode:    config.StrmPlaybackRedirect,
				SignSecret:      "test-secret-0123456789abcdef",
				SyncOnIngest:    true,
				SyncSubtitles:   false,
			}
			if backend == config.Backend115 {
				cfg.Cookies115 = "UID=1001_A1_1; CID=2; SEID=3; KID=4"
				cfg.CnInbox = "/inbox/cn"
				cfg.CnLibrary = "/library/cn"
			} else {
				cfg.Cd2Address = "127.0.0.1:19798"
				cfg.Cd2Token = "tok"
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
				t.Fatalf("RunOnce error = %v", err)
			}
			if rec.CnCount != 1 || rec.ReviewCount != 0 {
				t.Fatalf("expected CnCount=1 ReviewCount=0, got %+v", rec)
			}

			// 1. Cloud root "/library/cn/某博主" must have ONLY subdirectories (ZERO loose files!).
			rootChildren := ms.listChildrenByPath("/library/cn/某博主")
			var rootDirs, rootFiles []string
			for _, ch := range rootChildren {
				if ch.isDir {
					rootDirs = append(rootDirs, ch.name)
				} else {
					rootFiles = append(rootFiles, ch.name)
				}
			}
			if len(rootFiles) != 0 {
				t.Fatalf("expected ZERO loose files at /library/cn/某博主 root, got files=%v dirs=%v", rootFiles, rootDirs)
			}
			wantDirs := []string{"某博主", "海边约拍", "睡衣特辑"}
			slices.Sort(rootDirs)
			if !slices.Equal(rootDirs, wantDirs) {
				t.Fatalf("root subdirs = %v, want %v", rootDirs, wantDirs)
			}

			// Verify exact filenames inside every subfolder.
			if got := testNames(ms.listChildrenByPath("/library/cn/某博主/睡衣特辑")); !slices.Equal(got, []string{"01.mp4", "02.mp4"}) {
				t.Fatalf("睡衣特辑 files = %v, want [01.mp4 02.mp4]", got)
			}
			if got := testNames(ms.listChildrenByPath("/library/cn/某博主/海边约拍")); !slices.Equal(got, []string{"01.chs.srt", "01.mp4", "02.mp4"}) {
				t.Fatalf("海边约拍 files = %v, want [01.chs.srt 01.mp4 02.mp4]", got)
			}
			if got := testNames(ms.listChildrenByPath("/library/cn/某博主/某博主")); !slices.Equal(got, []string{"01.mp4", "02.mp4", "2.8私信 萝卜插入双洞.mp4"}) {
				t.Fatalf("某博主 files = %v, want [01.mp4 02.mp4 2.8私信 萝卜插入双洞.mp4]", got)
			}

			// 2. Verify local STRM + covers + NFO were generated in matching nested local subdirectories!
			localChecks := []string{
				filepath.Join(strmRoot, "cn", "某博主", "poster.jpg"),
				filepath.Join(strmRoot, "cn", "某博主", "睡衣特辑", "poster.jpg"),
				filepath.Join(strmRoot, "cn", "某博主", "睡衣特辑", "01.strm"),
				filepath.Join(strmRoot, "cn", "某博主", "睡衣特辑", "01-poster.jpg"),
				filepath.Join(strmRoot, "cn", "某博主", "睡衣特辑", "01.nfo"),
				filepath.Join(strmRoot, "cn", "某博主", "睡衣特辑", "02.strm"),
				filepath.Join(strmRoot, "cn", "某博主", "海边约拍", "poster.jpg"),
				filepath.Join(strmRoot, "cn", "某博主", "海边约拍", "01.strm"),
				filepath.Join(strmRoot, "cn", "某博主", "海边约拍", "02.strm"),
				filepath.Join(strmRoot, "cn", "某博主", "某博主", "poster.jpg"),
				filepath.Join(strmRoot, "cn", "某博主", "某博主", "01.strm"),
				filepath.Join(strmRoot, "cn", "某博主", "某博主", "02.strm"),
				filepath.Join(strmRoot, "cn", "某博主", "某博主", "2.8私信 萝卜插入双洞.strm"),
				filepath.Join(strmRoot, "cn", "某博主", "某博主", "2.8私信 萝卜插入双洞-poster.jpg"),
				filepath.Join(strmRoot, "cn", "某博主", "某博主", "2.8私信 萝卜插入双洞.nfo"),
			}
			for _, p := range localChecks {
				if _, err := os.Stat(p); err != nil {
					t.Errorf("expected local artifact at %s: %v", p, err)
				}
			}

			// 3. Verify manual SyncFromIndex (with CleanOrphans=true) matches the exact nested STRM layout with 0 collisions and 0 orphans!
			syncRes, err := eng.SyncStrm(ctx, StrmSyncRequest{Source: "index", CleanOrphans: true})
			if err != nil {
				t.Fatalf("SyncStrm(index) error = %v", err)
			}
			if syncRes.Stats.SkippedCollisions != 0 || syncRes.Stats.OrphansRemoved != 0 || syncRes.Stats.Unchanged != 7 {
				t.Fatalf("expected 7 unchanged nested .strm with 0 collisions and 0 orphans, got %+v", syncRes.Stats)
			}

			// 4. Verify RollbackRun restores every video and subtitle cleanly on both 115 and CD2!
			rb, err := eng.RollbackRun(ctx, rec.ID)
			if err != nil || !rb.OK {
				t.Fatalf("RollbackRun = (%+v, %v)", rb, err)
			}
			if backend == config.Backend115 {
				ms.mu.Lock()
				gotNames := []string{
					ms.nodes[subV1].name, ms.nodes[subV2].name,
					ms.nodes[simV1].name, ms.nodes[simV2].name, ms.nodes[simSub].name,
					ms.nodes[hashV1].name, ms.nodes[hashV2].name, ms.nodes[soloV].name,
				}
				ms.mu.Unlock()
				wantOrig := []string{
					"0h11aaaa11bb22cc_source.mp4", "0h99dddd88ee77ff_source.mp4",
					"海边约拍_0h22jsrt.mp4", "海边约拍_9k3a1p8z.mp4", "海边约拍_0h22jsrt.chs.srt",
					"0h22jsrtbpem31p3ht7a7_source.mp4", "0hg3k0d30fernzdzuquiq_source.mp4", "2.8私信 萝卜插入双洞 (AI增强4K).mp4",
				}
				if !slices.Equal(gotNames, wantOrig) {
					t.Fatalf("115 rollback did not restore original names:\ngot:  %v\nwant: %v", gotNames, wantOrig)
				}
			} else {
				restoredRoot := testNames(ms.listChildrenByPath("/inbox/cn/【91porn.com】某博主"))
				for _, want := range []string{"海边约拍_0h22jsrt.mp4", "海边约拍_9k3a1p8z.mp4", "0h22jsrtbpem31p3ht7a7_source.mp4", "2.8私信 萝卜插入双洞 (AI增强4K).mp4"} {
					if !slices.Contains(restoredRoot, want) {
						t.Fatalf("CD2 rollback missing %q in %v", want, restoredRoot)
					}
				}
				restoredSub := testNames(ms.listChildrenByPath("/inbox/cn/【91porn.com】某博主/[91porn.com] 睡衣特辑"))
				if !slices.Equal(restoredSub, []string{"0h11aaaa11bb22cc_source.mp4", "0h99dddd88ee77ff_source.mp4"}) {
					t.Fatalf("CD2 rollback subfolder = %v", restoredSub)
				}
			}
		})
	}
}

func TestCNInboxRootLooseFiles_GroupingAndDuplicateSafety(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	now := time.Unix(1735000000, 0)
	settled := now.Add(-2 * time.Hour).Unix()

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	ofInbox := ms.ensurePath("/download/OnlyFans")
	ms.ensurePath("/media/OnlyFans")

	// 1. Loose similar-title pair + subtitle -> grouped into /media/OnlyFans/温泉旅行/{01.mp4, 02.mp4, 01.chs.srt}
	ms.addFile(ofInbox, "温泉旅行_0h22jsrt.mp4", 200*mb, settled)
	ms.addFile(ofInbox, "温泉旅行_9k3a1p8z (AI增强4K).mp4", 210*mb, settled)
	ms.addFile(ofInbox, "温泉旅行_0h22jsrt.chs.srt", 4096, settled)

	// 2. Loose pure-hash pair -> grouped into /media/OnlyFans/OnlyFans/{01.mp4, 02.mp4}
	ms.addFile(ofInbox, "0h22jsrtbpem31p3ht7a7_source.mp4", 220*mb, settled)
	ms.addFile(ofInbox, "0hg3k0d30fernzdzuquiq_source.mp4", 230*mb, settled)

	// 3. Loose unique titled video -> /media/OnlyFans/2.8私信 萝卜插入双洞/2.8私信 萝卜插入双洞 (AI增强4K).mp4
	ms.addFile(ofInbox, "2.8私信 萝卜插入双洞 (AI增强4K).mp4", 260*mb, settled)

	// 4. Identical-stem format pair -> MUST NOT be falsely merged into one multi-part work!
	ms.addFile(ofInbox, "同名测试.mp4", 180*mb, settled)
	ms.addFile(ofInbox, "同名测试.mkv", 190*mb, settled)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.SettleMinutes = 10
	cfg.Engine.DuplicateIntercept = true
	cfg.Categories = []config.CategoryConfig{{
		ID:         "onlyfans",
		Name:       "OnlyFans",
		Enabled:    true,
		Pipeline:   config.PipelineClean,
		InboxDir:   "/download/OnlyFans",
		LibraryDir: "/media/OnlyFans",
	}}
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
	// Expected: 温泉旅行 (1) + OnlyFans (1) + 2.8私信 (1) + 同名测试.mp4 (1) = 4 ingested, 同名测试.mkv = 1 duplicate review!
	if rec.IngestedCount != 4 || rec.CategoryCounts["onlyfans"] != 4 || rec.ReviewCount != 1 {
		t.Fatalf("expected 4 onlyfans ingested + 1 duplicate review, got %+v", rec)
	}

	if got := testNames(ms.listChildrenByPath("/media/OnlyFans/温泉旅行")); !slices.Equal(got, []string{"01.chs.srt", "01.mp4", "02.mp4"}) {
		t.Fatalf("温泉旅行 files = %v, want [01.chs.srt 01.mp4 02.mp4]", got)
	}
	if got := testNames(ms.listChildrenByPath("/media/OnlyFans/OnlyFans")); !slices.Equal(got, []string{"01.mp4", "02.mp4"}) {
		t.Fatalf("OnlyFans parent-bucket files = %v, want [01.mp4 02.mp4]", got)
	}
	if got := testNames(ms.listChildrenByPath("/media/OnlyFans/2.8私信 萝卜插入双洞")); !slices.Equal(got, []string{"2.8私信 萝卜插入双洞.mp4"}) {
		t.Fatalf("standalone video files = %v", got)
	}

	revs, err := database.ListReviewItems(ctx, "pending")
	if err != nil || len(revs) != 1 || !strings.Contains(revs[0].SourceName, "同名测试") {
		t.Fatalf("expected identical-stem format duplicate in pending review, got %+v (err=%v)", revs, err)
	}
}

func TestCNLeafFolderAndWrapperCollapse_NoUnnecessaryNesting(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 50

	t.Run("pure_hash_only_folder_stays_flat", func(t *testing.T) {
		entry := storage.Entry{ID: "/inbox/cn/纯乱码合集", Name: "纯乱码合集", IsDir: true}
		files := []storage.Entry{
			{ID: "/inbox/cn/纯乱码合集/0h22jsrtbpem31p3ht7a7_source.mp4", Name: "0h22jsrtbpem31p3ht7a7_source.mp4", Size: 200 * mb},
			{ID: "/inbox/cn/纯乱码合集/0hg3k0d30fernzdzuquiq_source.mp4", Name: "0hg3k0d30fernzdzuquiq_source.mp4", Size: 210 * mb},
		}
		plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range plan.Moves {
			if m.SubDir != "" {
				t.Fatalf("expected flat folder with no redundant nesting, got %+v", plan.Moves)
			}
		}
	})

	t.Run("generic_or_same_name_single_wrapper_collapses", func(t *testing.T) {
		for _, childName := range []string{"新建文件夹", "大合集"} {
			entry := storage.Entry{ID: "/inbox/cn/大合集", Name: "大合集", IsDir: true}
			files := []storage.Entry{
				{ID: "/inbox/cn/大合集/" + childName + "/01.mp4", Name: "01.mp4", Size: 200 * mb},
				{ID: "/inbox/cn/大合集/" + childName + "/02.mp4", Name: "02.mp4", Size: 210 * mb},
			}
			plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range plan.Moves {
				if m.SubDir != "" {
					t.Fatalf("wrapper %q should collapse to flat root, got %+v", childName, plan.Moves)
				}
			}
		}
	})

	t.Run("distinct_single_subfolder_is_preserved_and_cleaned", func(t *testing.T) {
		entry := storage.Entry{ID: "/inbox/cn/大合集", Name: "大合集", IsDir: true}
		files := []storage.Entry{
			{ID: "/inbox/cn/大合集/[91porn.com] 睡衣特辑/01.mp4", Name: "01.mp4", Size: 200 * mb},
			{ID: "/inbox/cn/大合集/[91porn.com] 睡衣特辑/02.mp4", Name: "02.mp4", Size: 210 * mb},
		}
		plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatal(err)
		}
		got := extractMoveTargetNames(plan.Moves)
		if !slices.Equal(got, []string{"睡衣特辑/01.mp4", "睡衣特辑/02.mp4"}) {
			t.Fatalf("expected preserved cleaned subfolder, got %v", got)
		}
	})

	// Unused import guard check
	_ = db.HistoryFilter{}
}

func TestCNHierarchicalPack_NoFolderExplosionForManyUniqueVideos(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()

	t.Run("flat_mixed_folder_stays_flat_with_zero_subfolders", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.CnLibrary = "/library/cn"
		cfg.Engine.MinVideoMB = 50
		cfg.Engine.ProtectUnknownFiles = true

		entry := storage.Entry{ID: "/inbox/cn/Nana taipei", Name: "Nana taipei", IsDir: true}
		files := make([]storage.Entry, 0, 103)
		for i := 1; i <= 100; i++ {
			name := fmt.Sprintf("独特主题%03d剧情实录.mp4", i)
			if i == 1 {
				name = "独特主题001剧情实录（AI增强4K）.mp4"
			}
			files = append(files, storage.Entry{
				ID:   fmt.Sprintf("/inbox/cn/Nana taipei/%s", name),
				Name: name,
				Size: 150 * mb,
			})
		}
		hashFiles := []string{
			"0h22jsrtbpem31p3ht7a7_source.mp4",
			"0hg3k0d30fernzdzuquiq_source.mp4",
			"0hz9m1x4p8k2v7q6n3w5_source.mp4",
		}
		for _, hf := range hashFiles {
			files = append(files, storage.Entry{
				ID:   "/inbox/cn/Nana taipei/" + hf,
				Name: hf,
				Size: 160 * mb,
			})
		}

		plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if len(plan.Moves) != 103 {
			t.Fatalf("len(Moves) = %d, want 103", len(plan.Moves))
		}

		bySrc := make(map[string]fileMovePlan, len(plan.Moves))
		for _, m := range plan.Moves {
			if m.SubDir != "" {
				t.Fatalf("expected ZERO subfolders for flat mixed folder, got SubDir=%q for %q", m.SubDir, m.Source.Name)
			}
			bySrc[m.Source.Name] = m
		}
		if bySrc[hashFiles[0]].TargetName != "01.mp4" ||
			bySrc[hashFiles[1]].TargetName != "02.mp4" ||
			bySrc[hashFiles[2]].TargetName != "03.mp4" {
			t.Fatalf("expected 3 hash files numbered 01..03, got %q, %q, %q",
				bySrc[hashFiles[0]].TargetName, bySrc[hashFiles[1]].TargetName, bySrc[hashFiles[2]].TargetName)
		}
		if got := bySrc["独特主题001剧情实录（AI增强4K）.mp4"].TargetName; got != "独特主题001剧情实录.mp4" {
			t.Fatalf("first titled video = %q, want 独特主题001剧情实录.mp4", got)
		}
		for i := 2; i <= 100; i++ {
			name := fmt.Sprintf("独特主题%03d剧情实录.mp4", i)
			if got := bySrc[name].TargetName; got != name {
				t.Fatalf("titled video %q -> %q, want unchanged cleaned name", name, got)
			}
		}
	})

	t.Run("bucketed_folder_merges_100_unique_and_3_hashes_into_one_parent_subdir", func(t *testing.T) {
		now := time.Unix(1735000000, 0)
		settled := now.Add(-2 * time.Hour).Unix()

		hashFiles := []string{
			"0h22jsrtbpem31p3ht7a7_source.mp4",
			"0hg3k0d30fernzdzuquiq_source.mp4",
			"0hz9m1x4p8k2v7q6n3w5_source.mp4",
		}

		// 1. Plan-level verification: zero loose files at root, ONLY 2 unique target SubDirs.
		planCfg := config.DefaultConfig()
		planCfg.CnLibrary = "/library/cn"
		planCfg.Engine.MinVideoMB = 50
		planCfg.Engine.ProtectUnknownFiles = true

		entry := storage.Entry{ID: "/inbox/cn/【91porn.com】Nana taipei", Name: "【91porn.com】Nana taipei", IsDir: true}
		files := make([]storage.Entry, 0, 105)
		files = append(files,
			storage.Entry{ID: "/inbox/cn/【91porn.com】Nana taipei/[91porn.com] 特典/0h11aaaa11bb22cc_source.mp4", Name: "0h11aaaa11bb22cc_source.mp4", Size: 180 * mb},
			storage.Entry{ID: "/inbox/cn/【91porn.com】Nana taipei/[91porn.com] 特典/0h99dddd88ee77ff_source.mp4", Name: "0h99dddd88ee77ff_source.mp4", Size: 190 * mb},
		)
		for i := 1; i <= 100; i++ {
			name := fmt.Sprintf("独特主题%03d剧情实录.mp4", i)
			if i == 1 {
				name = "独特主题001剧情实录（AI增强4K）.mp4"
			}
			files = append(files, storage.Entry{
				ID:   "/inbox/cn/【91porn.com】Nana taipei/" + name,
				Name: name,
				Size: 150 * mb,
			})
		}
		for _, hf := range hashFiles {
			files = append(files, storage.Entry{
				ID:   "/inbox/cn/【91porn.com】Nana taipei/" + hf,
				Name: hf,
				Size: 160 * mb,
			})
		}

		plan, err := buildResourcePlan(ctx, entry, files, "cn", planCfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if len(plan.Moves) != 105 {
			t.Fatalf("len(Moves) = %d, want 105", len(plan.Moves))
		}

		subDirSet := make(map[string]int)
		bySrc := make(map[string]fileMovePlan, len(plan.Moves))
		for _, m := range plan.Moves {
			if strings.TrimSpace(m.SubDir) == "" {
				t.Fatalf("expected ZERO loose files at root, got empty SubDir for %q", m.Source.Name)
			}
			subDirSet[m.SubDir]++
			bySrc[m.Source.Name] = m
		}
		if len(subDirSet) != 2 || subDirSet["特典"] != 2 || subDirSet["Nana taipei"] != 103 {
			t.Fatalf("expected ONLY 2 unique target SubDirs (特典=2, Nana taipei=103), got %+v", subDirSet)
		}
		if bySrc[hashFiles[0]].TargetName != "01.mp4" ||
			bySrc[hashFiles[1]].TargetName != "02.mp4" ||
			bySrc[hashFiles[2]].TargetName != "03.mp4" {
			t.Fatalf("expected 3 hash files numbered 01..03, got %q, %q, %q",
				bySrc[hashFiles[0]].TargetName, bySrc[hashFiles[1]].TargetName, bySrc[hashFiles[2]].TargetName)
		}
		if got := bySrc["独特主题001剧情实录（AI增强4K）.mp4"].TargetName; got != "独特主题001剧情实录.mp4" {
			t.Fatalf("first titled video = %q, want 独特主题001剧情实录.mp4", got)
		}
		for i := 2; i <= 100; i++ {
			name := fmt.Sprintf("独特主题%03d剧情实录.mp4", i)
			if got := bySrc[name].TargetName; got != name || bySrc[name].SubDir != "Nana taipei" {
				t.Fatalf("titled video %q -> (%q, %q), want (Nana taipei, %q)", name, bySrc[name].SubDir, got, name)
			}
		}

		// 2. Execution verification on both mock CD2 and mock 115: <= 5 mkdir calls total (NOT 100+!).
		for _, backend := range []string{config.BackendCD2, config.Backend115} {
			t.Run(backend, func(t *testing.T) {
				database := newTestDB(t)
				ms := newBatchMockStorage(backend)
				ms.strictMissingDirs = true
				cnInbox := ms.ensurePath("/inbox/cn")
				ms.ensurePath("/library/cn")

				packDir := ms.addDir(cnInbox, "【91porn.com】Nana taipei", settled)
				bonusDir := ms.addDir(packDir, "[91porn.com] 特典", settled)
				ms.addFile(bonusDir, "0h11aaaa11bb22cc_source.mp4", 180*mb, settled)
				ms.addFile(bonusDir, "0h99dddd88ee77ff_source.mp4", 190*mb, settled)
				for i := 1; i <= 100; i++ {
					name := fmt.Sprintf("独特主题%03d剧情实录.mp4", i)
					if i == 1 {
						name = "独特主题001剧情实录（AI增强4K）.mp4"
					}
					ms.addFile(packDir, name, 150*mb, settled)
				}
				for _, hf := range hashFiles {
					ms.addFile(packDir, hf, 160*mb, settled)
				}

				cfg := config.DefaultConfig()
				cfg.Backend = backend
				cfg.CnInbox = "/inbox/cn"
				cfg.CnLibrary = "/library/cn"
				cfg.Cover.Enabled = false
				cfg.Engine.DryRun = false
				cfg.Engine.MinVideoMB = 50
				cfg.Engine.SettleMinutes = 10
				cfg.Engine.MaxOpsPerRun = 500
				cfg.Engine.ProtectUnknownFiles = true
				if backend == config.Backend115 {
					cfg.Cookies115 = "UID=1001_A1_1; CID=2; SEID=3; KID=4"
				} else {
					cfg.Cd2Address = "127.0.0.1:19798"
					cfg.Cd2Token = "tok"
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
					t.Fatalf("RunOnce(%s) error = %v", backend, err)
				}
				if rec.CnCount != 1 || rec.ReviewCount != 0 {
					t.Fatalf("RunOnce(%s) expected CnCount=1 ReviewCount=0, got %+v", backend, rec)
				}
				if len(ms.mkdirCalls) > 5 {
					t.Fatalf("%s performed %d mkdir calls (expected <= 5, no folder explosion): %v", backend, len(ms.mkdirCalls), ms.mkdirCalls)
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
				if !slices.Equal(rootDirs, []string{"Nana taipei", "特典"}) {
					t.Fatalf("%s root subdirs = %v, want [Nana taipei 特典]", backend, rootDirs)
				}
				if got := testNames(ms.listChildrenByPath("/library/cn/Nana taipei/特典")); !slices.Equal(got, []string{"01.mp4", "02.mp4"}) {
					t.Fatalf("%s 特典 files = %v, want [01.mp4 02.mp4]", backend, got)
				}
				parentBucketFiles := testNames(ms.listChildrenByPath("/library/cn/Nana taipei/Nana taipei"))
				if len(parentBucketFiles) != 103 {
					t.Fatalf("%s parent bucket file count = %d, want 103", backend, len(parentBucketFiles))
				}
				for _, want := range []string{"01.mp4", "02.mp4", "03.mp4", "独特主题001剧情实录.mp4", "独特主题100剧情实录.mp4"} {
					if !slices.Contains(parentBucketFiles, want) {
						t.Fatalf("%s parent bucket missing %q", backend, want)
					}
				}
			})
		}
	})
}

func TestCNHierarchicalPack_MediaMetaTags_SeriesOrder_And_SafeShellCollapse(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/library/cn"
	cfg.Engine.MinVideoMB = 50
	cfg.Engine.ProtectUnknownFiles = true

	t.Run("real_user_case_91Tims_and_288VIP_shell_collapse", func(t *testing.T) {
		entry := storage.Entry{
			ID:    "/inbox/cn/www.98T.la@91Tims原版福利",
			Name:  "www.98T.la@91Tims原版福利",
			IsDir: true,
		}
		// Deliberately place 91Tims episodes out of order (146, 90, 109, 16) to verify
		// true numeric episode ordering (16 -> 90 -> 109 -> 146) rather than input or lexical order.
		files := []storage.Entry{
			{
				ID:   "/inbox/cn/www.98T.la@91Tims原版福利/288米自购窗台啦啦加91未流出视频福利合集/288VIP/01.mp4",
				Name: "01.mp4",
				Size: 180 * mb,
			},
			{
				ID:   "/inbox/cn/www.98T.la@91Tims原版福利/288米自购窗台啦啦加91未流出视频福利合集/288VIP/02.mp4",
				Name: "02.mp4",
				Size: 190 * mb,
			},
			{
				ID:   "/inbox/cn/www.98T.la@91Tims原版福利/288米自购窗台啦啦加91未流出视频福利合集/288VIP/顶级巨乳女神 奶妹 288元VIP群站内未发.mp4",
				Name: "顶级巨乳女神 奶妹 288元VIP群站内未发.mp4",
				Size: 220 * mb,
			},
			{
				ID:   "/inbox/cn/www.98T.la@91Tims原版福利/91Tims 146 58分02秒 466.65MB.mp4",
				Name: "91Tims 146 58分02秒 466.65MB.mp4",
				Size: 466 * mb,
			},
			{
				ID:   "/inbox/cn/www.98T.la@91Tims原版福利/91Tims 90 2小时58分03秒 1.41GB.mp4",
				Name: "91Tims 90 2小时58分03秒 1.41GB.mp4",
				Size: 1410 * mb,
			},
			{
				ID:   "/inbox/cn/www.98T.la@91Tims原版福利/91Tims 109 1小时10分02秒 898.92MB.mp4",
				Name: "91Tims 109 1小时10分02秒 898.92MB.mp4",
				Size: 898 * mb,
			},
			{
				ID:   "/inbox/cn/www.98T.la@91Tims原版福利/91Tims 16 04分59秒 109.12MB.mov",
				Name: "91Tims 16 04分59秒 109.12MB.mov",
				Size: 109 * mb,
			},
		}

		plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}
		if plan.NeedsReview || len(plan.ProtectedFiles) != 0 {
			t.Fatalf("unexpected review/protected: needsReview=%v reason=%q protected=%+v", plan.NeedsReview, plan.Reason, plan.ProtectedFiles)
		}

		gotRel := make(map[string]string, len(plan.Moves))
		for _, m := range plan.Moves {
			gotRel[m.Source.Name] = m.TargetRelPath()
		}

		wantRel := map[string]string{
			"01.mp4":                             "288VIP/01.mp4",
			"02.mp4":                             "288VIP/02.mp4",
			"顶级巨乳女神 奶妹 288元VIP群站内未发.mp4":         "288VIP/顶级巨乳女神 奶妹 288元VIP群站内未发.mp4",
			"91Tims 16 04分59秒 109.12MB.mov":      "91Tims/01.mov",
			"91Tims 90 2小时58分03秒 1.41GB.mp4":     "91Tims/02.mp4",
			"91Tims 109 1小时10分02秒 898.92MB.mp4":  "91Tims/03.mp4",
			"91Tims 146 58分02秒 466.65MB.mp4":     "91Tims/04.mp4",
		}
		if len(gotRel) != len(wantRel) {
			t.Fatalf("moved count = %d, want %d\ngot=%+v", len(gotRel), len(wantRel), gotRel)
		}
		for src, want := range wantRel {
			if gotRel[src] != want {
				t.Errorf("source %q -> %q, want %q", src, gotRel[src], want)
			}
		}
	})

	t.Run("distinct_short_semantic_nested_dirs_not_collapsed_and_weak_shells_collapsed", func(t *testing.T) {
		entry := storage.Entry{
			ID:    "/inbox/cn/综合精选",
			Name:  "综合精选",
			IsDir: true,
		}
		files := []storage.Entry{
			// Case 4: short semantic two-level directory -> must stay intact.
			{ID: "/inbox/cn/综合精选/娜娜/睡衣特辑/01.mp4", Name: "01.mp4", Size: 180 * mb},
			{ID: "/inbox/cn/综合精选/娜娜/睡衣特辑/02.mp4", Name: "02.mp4", Size: 190 * mb},
			// Case 1: weak outer wrapper -> promote inner folder.
			{ID: "/inbox/cn/综合精选/新建文件夹/温泉特辑/01.mp4", Name: "01.mp4", Size: 200 * mb},
			// Case 2: weak inner wrapper -> keep outer folder name.
			{ID: "/inbox/cn/综合精选/海边约拍/新建文件夹/01.mp4", Name: "01.mp4", Size: 210 * mb},
			// Case 2: same normalized cleaned name wrapper -> collapse duplicate nesting.
			{ID: "/inbox/cn/综合精选/[91porn.com] 泳装特辑/泳装特辑/01.mp4", Name: "01.mp4", Size: 220 * mb},
		}

		plan, err := buildResourcePlan(ctx, entry, files, "cn", cfg, nil, nil, planOptions{})
		if err != nil {
			t.Fatalf("buildResourcePlan error = %v", err)
		}

		gotByID := make(map[string]string, len(plan.Moves))
		for _, m := range plan.Moves {
			gotByID[m.Source.ID] = m.TargetRelPath()
		}

		wantByID := map[string]string{
			"/inbox/cn/综合精选/娜娜/睡衣特辑/01.mp4":                "娜娜/睡衣特辑/01.mp4",
			"/inbox/cn/综合精选/娜娜/睡衣特辑/02.mp4":                "娜娜/睡衣特辑/02.mp4",
			"/inbox/cn/综合精选/新建文件夹/温泉特辑/01.mp4":             "温泉特辑/温泉特辑.mp4",
			"/inbox/cn/综合精选/海边约拍/新建文件夹/01.mp4":             "海边约拍/海边约拍.mp4",
			"/inbox/cn/综合精选/[91porn.com] 泳装特辑/泳装特辑/01.mp4": "泳装特辑/泳装特辑.mp4",
		}
		for id, want := range wantByID {
			if gotByID[id] != want {
				t.Errorf("file %q -> %q, want %q", id, gotByID[id], want)
			}
		}
	})
}

type trackingBatchStorage struct {
	*batchMockStorage
	listedDirs   []string
	renamedIDs   []string
	createdPairs []string
	ops          []string
}

func (s *trackingBatchStorage) ListDir(ctx context.Context, dirID string) ([]storage.Entry, error) {
	s.listedDirs = append(s.listedDirs, dirID)
	s.ops = append(s.ops, "list:"+dirID)
	return s.batchMockStorage.ListDir(ctx, dirID)
}

func (s *trackingBatchStorage) Mkdir(ctx context.Context, parentID, name string, pacer *storage.Pacer) (string, error) {
	s.createdPairs = append(s.createdPairs, parentID+"|"+name)
	s.ops = append(s.ops, "mkdir:"+parentID+"|"+name)
	return s.batchMockStorage.Mkdir(ctx, parentID, name, pacer)
}

func (s *trackingBatchStorage) Rename(ctx context.Context, id, newName string, pacer *storage.Pacer) error {
	s.renamedIDs = append(s.renamedIDs, id)
	s.ops = append(s.ops, "rename:"+id)
	return s.batchMockStorage.Rename(ctx, id, newName, pacer)
}

func TestCNHierarchicalPack_DryRunAndFreshDir_CD2AndP115(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()
	now := time.Unix(1735000000, 0)
	settled := now.Add(-2 * time.Hour).Unix()

	for _, backend := range []string{config.BackendCD2, config.Backend115} {
		for _, dryRun := range []bool{true, false} {
			modeName := "real"
			if dryRun {
				modeName = "dry_run"
			}
			t.Run(backend+"_"+modeName, func(t *testing.T) {
				database := newTestDB(t)
				base := newBatchMockStorage(backend)
				base.strictMissingDirs = true
				ts := &trackingBatchStorage{batchMockStorage: base}

				cnInbox := base.ensurePath("/inbox/cn")
				base.ensurePath("/library/cn")

				// Reproduce the exact #227 multi-subdir pack: www.98T.la@91Tims原版福利
				// containing collapsed 288VIP + 91Tims series + nested shared prefix dirs.
				packDir := base.addDir(cnInbox, "www.98T.la@91Tims原版福利", settled)
				promoShell := base.addDir(packDir, "288米自购窗台啦啦加91未流出视频福利合集", settled)
				vipDir := base.addDir(promoShell, "288VIP", settled)
				base.addFile(vipDir, "01.mp4", 180*mb, settled)
				base.addFile(vipDir, "02.mp4", 190*mb, settled)

				seriesDir := base.addDir(packDir, "91Tims原版福利", settled)
				base.addFile(seriesDir, "91Tims 16 04分59秒 109.12MB.mov", 109*mb, settled)
				base.addFile(seriesDir, "91Tims 27 06分59秒 159.66MB.mp4", 159*mb, settled)

				// Two distinct leaf dirs sharing the same intermediate folder "花絮" to verify
				// no duplicate mkdir action is emitted for "花絮".
				sharedParent := base.addDir(packDir, "花絮", settled)
				subA := base.addDir(sharedParent, "彩蛋A", settled)
				base.addFile(subA, "a.mp4", 120*mb, settled)
				subB := base.addDir(sharedParent, "彩蛋B", settled)
				base.addFile(subB, "b.mp4", 130*mb, settled)

				cfg := config.DefaultConfig()
				cfg.Backend = backend
				cfg.CnInbox = "/inbox/cn"
				cfg.CnLibrary = "/library/cn"
				cfg.Engine.DryRun = dryRun
				cfg.Engine.MinVideoMB = 50
				cfg.Engine.SettleMinutes = 10
				cfg.Engine.MaxOpsPerRun = 200
				cfg.Cover.Enabled = false
				cfg.Strm.Enabled = false
				if backend == config.Backend115 {
					cfg.Cookies115 = "UID=1001_A1_1; CID=2; SEID=3; KID=4"
				} else {
					cfg.Cd2Address = "127.0.0.1:19798"
					cfg.Cd2Token = "tok"
				}
				if err := database.SaveConfig(ctx, cfg); err != nil {
					t.Fatal(err)
				}

				eng := New(database, NewHub(),
					WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ts, nil }),
					WithNowFunc(func() time.Time { return now }),
					WithOpDelayOverride(0, 0),
				)

				rec, err := eng.RunOnce(ctx, nil, "manual")
				if err != nil {
					t.Fatalf("RunOnce(%s, %s) error = %v", backend, modeName, err)
				}
				if rec.CnCount != 1 || rec.ReviewCount != 0 {
					t.Fatalf("expected CnCount=1 ReviewCount=0, got %+v", rec)
				}

				// Ensure ListDir was NEVER invoked on a freshly created target directory
				// during directory preparation (nor at all in dry-run).
				firstMkdirIdx, lastMkdirIdx := -1, -1
				for i, op := range ts.ops {
					if strings.HasPrefix(op, "mkdir:") {
						if firstMkdirIdx == -1 {
							firstMkdirIdx = i
						}
						lastMkdirIdx = i
					}
				}
				if firstMkdirIdx == -1 {
					t.Fatalf("expected mkdir ops, got none (ops=%v)", ts.ops)
				}
				for i := firstMkdirIdx; i <= lastMkdirIdx; i++ {
					if strings.HasPrefix(ts.ops[i], "list:") {
						t.Fatalf("ListDir must not be called on freshly created target dirs during mkdir phase: op=%q (window=%v)", ts.ops[i], ts.ops[firstMkdirIdx:lastMkdirIdx+1])
					}
				}
				if dryRun {
					for _, d := range ts.listedDirs {
						if strings.Contains(d, "91Tims原版福利") && strings.Contains(d, "/library/cn/") {
							t.Fatalf("dry-run must never ListDir non-existent target dir %q (all listed: %v)", d, ts.listedDirs)
						}
						if strings.HasPrefix(d, "dry-run:") {
							t.Fatalf("ListDir must not be called on virtual dry-run dir %q", d)
						}
					}
				}
				// Ensure Rename was never called with an empty source ID (e.g. in moveFirst dry-run).
				for _, id := range ts.renamedIDs {
					if strings.TrimSpace(id) == "" {
						t.Fatalf("Rename called with empty ID: %v", ts.renamedIDs)
					}
				}
				// Ensure shared intermediate folder "花絮" was only created once.
				huaxuCreates := 0
				for _, pair := range ts.createdPairs {
					if strings.HasSuffix(pair, "|花絮") {
						huaxuCreates++
					}
				}
				if huaxuCreates != 1 {
					t.Fatalf("expected exactly 1 mkdir for shared parent 花絮, got %d (all: %v)", huaxuCreates, ts.createdPairs)
				}

				if dryRun {
					// Dry-run must not mutate real storage at all.
					if got := base.listChildrenByPath("/library/cn"); len(got) != 0 {
						t.Fatalf("dry-run mutated /library/cn: %+v", got)
					}
				} else {
					// Real run must land files in collapsed subdirectories cleanly.
					if got := base.listChildrenByPath("/library/cn/91Tims原版福利/288VIP"); len(got) != 2 {
						t.Fatalf("expected 2 videos in 288VIP, got %+v", got)
					}
					if got := base.listChildrenByPath("/library/cn/91Tims原版福利/91Tims原版福利"); len(got) != 2 {
						t.Fatalf("expected 2 videos in 91Tims原版福利, got %+v", got)
					}
				}
			})
		}
	}
}
