package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestStripRedundantFolderPrefix(t *testing.T) {
	cases := []struct {
		name   string
		stem   string
		folder string
		want   string
	}{
		{
			name:   "full_folder_prefix_adjacent_cjk",
			stem:   "nana taipei娜娜 正片SM调教系列我的主人是舅妈",
			folder: "Nana taipei",
			want:   "娜娜 正片SM调教系列我的主人是舅妈",
		},
		{
			name:   "full_folder_prefix_underscore_variant",
			stem:   "nana_taipei - 睡衣自拍特辑",
			folder: "Nana taipei",
			want:   "睡衣自拍特辑",
		},
		{
			name:   "first_word_space_sep",
			stem:   "nana 日理万机女房东",
			folder: "Nana taipei",
			want:   "日理万机女房东",
		},
		{
			name:   "first_word_hyphen_sep",
			stem:   "nana-我的老师第二部",
			folder: "Nana taipei",
			want:   "我的老师第二部",
		},
		{
			name:   "first_word_adjacent_cjk",
			stem:   "Nana这一次是大屁屁的猛烈撞击",
			folder: "Nana taipei",
			want:   "这一次是大屁屁的猛烈撞击",
		},
		{
			name:   "no_false_strip_on_substring_word_banana",
			stem:   "Banana 吃播日常",
			folder: "Ban taipei",
			want:   "Banana 吃播日常",
		},
		{
			name:   "no_false_strip_on_longer_latin_word",
			stem:   "Nanami 我的作品",
			folder: "Nana taipei",
			want:   "Nanami 我的作品",
		},
		{
			name:   "no_false_strip_english_stopword",
			stem:   "The 精彩大片",
			folder: "The Collection",
			want:   "The 精彩大片",
		},
		{
			name:   "floor_guard_numeric_only_remainder",
			stem:   "Nana 1",
			folder: "Nana taipei",
			want:   "Nana 1",
		},
		{
			name:   "floor_guard_full_folder_numeric_only_never_degrades",
			stem:   "Nana taipei 1",
			folder: "Nana taipei",
			want:   "Nana taipei 1",
		},
		{
			name:   "floor_guard_single_char_remainder",
			stem:   "Nana a",
			folder: "Nana taipei",
			want:   "Nana a",
		},
		{
			name:   "single_cjk_title_untouched",
			stem:   "足",
			folder: "Nana taipei",
			want:   "足",
		},
		{
			name:   "cjk_folder_prefix_with_space",
			stem:   "睡衣特辑 拍摄花絮",
			folder: "睡衣特辑",
			want:   "拍摄花絮",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripRedundantFolderPrefix(tc.stem, tc.folder); got != tc.want {
				t.Fatalf("stripRedundantFolderPrefix(%q, %q) = %q, want %q", tc.stem, tc.folder, got, tc.want)
			}
		})
	}
}

func TestRewashMultiVideoAndNestedSubdirs(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()

	for _, backend := range []string{config.BackendCD2, config.Backend115} {
		t.Run(backend, func(t *testing.T) {
			database := newTestDB(t)
			ms := newBatchMockStorage(backend)
			ms.strictMissingDirs = true
			ms.ensurePath("/inbox/OnlyFans")
			libRootID := ms.ensurePath("/lib/OnlyFans")
			dirID := ms.addDir(libRootID, "Nana taipei", 100)
			subDirID := ms.addDir(dirID, "睡衣特辑", 100)

			v1Name := "www.98T.la@nana_taipei娜娜2024-02-19Onlyfans正片SM调教系列我的主人是舅妈(1).mp4"
			v2Name := "足_3840x2160_ghq-5.mp4"
			v3Name := "我想你啦_3840x2160_chf-12.mp4"
			v4Name := "www.98T.la@nana-20240311-[日理万机女房东].mp4"
			v5Name := "01.mp4"
			subVName := "2.8私信 萝卜插入双洞 (AI增强4K).mp4"

			v1ID := ms.addFileWithPickCode(dirID, v1Name, 300*mb, 101, "pc_v1")
			ms.addFileWithPickCode(dirID, v2Name, 220*mb, 102, "pc_v2")
			ms.addFileWithPickCode(dirID, "足_3840x2160_ghq-5.srt", 4096, 102, "pc_v2_srt")
			ms.addFileWithPickCode(dirID, v3Name, 240*mb, 103, "pc_v3")
			ms.addFileWithPickCode(dirID, v4Name, 250*mb, 104, "pc_v4")
			ms.addFileWithPickCode(dirID, v5Name, 180*mb, 105, "pc_v5")
			ms.addFileWithPickCode(subDirID, subVName, 260*mb, 106, "pc_sub1")

			strmRoot := t.TempDir()
			secret := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

			cfg := config.DefaultConfig()
			cfg.Backend = backend
			if backend == config.Backend115 {
				cfg.Cookies115 = "UID=2001_A1_1; CID=2; SEID=3; KID=4"
			} else {
				cfg.Cd2Address = "127.0.0.1:19798"
				cfg.Cd2Token = "tok"
			}
			cfg.Categories = []config.CategoryConfig{{
				ID:         "onlyfans",
				Name:       "OnlyFans",
				Enabled:    true,
				Pipeline:   config.PipelineClean,
				InboxDir:   "/inbox/OnlyFans",
				LibraryDir: "/lib/OnlyFans",
			}}
			cfg.Strm = config.DefaultStrmConfig()
			cfg.Strm.Enabled = true
			cfg.Strm.OutputRoot = strmRoot
			cfg.Strm.LayoutMode = config.StrmLayoutPreserveCategory
			cfg.Strm.ContentMode = config.StrmContentKuraKeep302
			cfg.Strm.PlaybackBaseURL = "http://127.0.0.1:8686"
			cfg.Strm.SignSecret = secret
			cfg.Strm.SyncOnLifecycle = true
			cfg.Strm.SyncSubtitles = true
			if err := database.SaveConfig(ctx, cfg); err != nil {
				t.Fatal(err)
			}

			// Seed local STRM, poster, NFO (including old noisy <title>), subtitle, and a locked NFO for safety check.
			// With StrmLayoutPreserveCategory and LibraryDir="/lib/OnlyFans", strm.ResolveLocalDir maps to "OnlyFans/Nana taipei".
			localRootDir := filepath.Join(strmRoot, "OnlyFans", "Nana taipei")
			localSubDir := filepath.Join(localRootDir, "睡衣特辑")
			if err := os.MkdirAll(localSubDir, 0o755); err != nil {
				t.Fatal(err)
			}
			writeLocal := func(dir, name, content string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			writeLocal(localRootDir, "足_3840x2160_ghq-5.strm", "http://old/v2")
			writeLocal(localRootDir, "足_3840x2160_ghq-5-poster.jpg", "jpg-bytes")
			writeLocal(localRootDir, "足_3840x2160_ghq-5.nfo", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<movie>
  <title>Nana taipei 足 3840x2160 ghq-5</title>
  <thumb>足_3840x2160_ghq-5-poster.jpg</thumb>
</movie>
`)
			writeLocal(localRootDir, "足_3840x2160_ghq-5.srt", "1\n00:00:01,000 --> 00:00:02,000\nhi\n")
			writeLocal(localRootDir, "我想你啦_3840x2160_chf-12.strm", "http://old/v3")
			writeLocal(localRootDir, "我想你啦_3840x2160_chf-12.nfo", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<movie>
  <lockdata>true</lockdata>
  <title>用户手动锁定标题</title>
</movie>
`)
			writeLocal(localRootDir, "01.strm", "http://old/v5")
			writeLocal(localSubDir, "2.8私信 萝卜插入双洞 (AI增强4K).strm", "http://old/sub1")
			writeLocal(localSubDir, "2.8私信 萝卜插入双洞 (AI增强4K).nfo", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<movie>
  <title>睡衣特辑 2.8私信 萝卜插入双洞 (AI增强4K)</title>
</movie>
`)

			histItem := &db.HistoryItem{
				Ts:            time.Unix(1735000000, 0).Unix(),
				Action:        "ingested",
				MediaType:     "onlyfans",
				OriginalName:  "Nana taipei",
				JavTitle:      "Nana taipei",
				TargetDir:     "/lib/OnlyFans/Nana taipei",
				TargetDirID:   dirID,
				PrimaryFileID: v1ID,
				StorageScope:  storageInstanceID(cfg, ms),
				KeptFiles: []string{
					v1Name,
					v2Name,
					"足_3840x2160_ghq-5.srt",
					v3Name,
					v4Name,
					v5Name,
					"睡衣特辑/" + subVName,
				},
			}
			if err := database.InsertHistory(ctx, histItem); err != nil {
				t.Fatal(err)
			}

			eng := New(database, NewHub(),
				WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
				WithOpDelayOverride(0, 0),
			)

			// 1. RewashPreview must match this unchanged-dir multi-video collection with 5 inner changes & no conflict.
			preview, err := eng.RewashPreview(ctx, "/lib/OnlyFans")
			if err != nil {
				t.Fatalf("RewashPreview error = %v", err)
			}
			if preview.WillRename != 1 || preview.Conflicts != 0 || len(preview.Items) != 1 {
				t.Fatalf("unexpected preview: %+v", preview)
			}
			pit := preview.Items[0]
			if pit.OldDir != "/lib/OnlyFans/Nana taipei" || pit.NewDir != "/lib/OnlyFans/Nana taipei" {
				t.Fatalf("expected unchanged dir path, got old=%q new=%q", pit.OldDir, pit.NewDir)
			}
			if pit.Conflict || pit.InnerVideoChanges != 5 {
				t.Fatalf("expected conflict=false inner_video_changes=5, got %+v", pit)
			}
			wantPreviewFiles := []RewashPreviewFile{
				{RelSubDir: "", OldName: v1Name, NewName: "娜娜 正片SM调教系列我的主人是舅妈.mp4"},
				{RelSubDir: "", OldName: v2Name, NewName: "足.mp4"},
				{RelSubDir: "", OldName: v3Name, NewName: "我想你啦.mp4"},
				{RelSubDir: "", OldName: v4Name, NewName: "日理万机女房东.mp4"},
				{RelSubDir: "睡衣特辑", OldName: subVName, NewName: "2.8私信 萝卜插入双洞.mp4"},
			}
			if !slices.Equal(pit.Files, wantPreviewFiles) {
				t.Fatalf("pit.Files = %+v, want %+v", pit.Files, wantPreviewFiles)
			}

			// 2. RewashExecute renames only inner videos & sidecars, never renaming top-level dir.
			execRes, err := eng.RewashExecute(ctx, "/lib/OnlyFans", []RewashExecuteItem{{
				HistoryID: pit.HistoryID,
				DirID:     pit.DirID,
				OldDir:    pit.OldDir,
				NewDir:    pit.NewDir,
			}})
			if err != nil || !execRes.OK || execRes.Renamed != 1 || execRes.Skipped != 0 {
				t.Fatalf("RewashExecute = (%+v, %v)", execRes, err)
			}

			// Top-level dir must NOT have been unnecessarily renamed.
			for _, rc := range ms.renameCalls {
				if rc == dirID+"->Nana taipei" {
					t.Fatalf("top-level dir should NOT be renamed when old_dir == new_dir, got renameCalls=%v", ms.renameCalls)
				}
			}

			// Verify cloud filenames in root & nested subfolder.
			gotRootCloud := testNames(ms.listChildrenByPath("/lib/OnlyFans/Nana taipei"))
			wantRootCloud := []string{
				"01.mp4",
				"娜娜 正片SM调教系列我的主人是舅妈.mp4",
				"我想你啦.mp4",
				"日理万机女房东.mp4",
				"睡衣特辑",
				"足.mp4",
				"足.srt",
			}
			if !slices.Equal(gotRootCloud, wantRootCloud) {
				t.Fatalf("%s root cloud files = %v, want %v", backend, gotRootCloud, wantRootCloud)
			}
			gotSubCloud := testNames(ms.listChildrenByPath("/lib/OnlyFans/Nana taipei/睡衣特辑"))
			wantSubCloud := []string{"2.8私信 萝卜插入双洞.mp4"}
			if !slices.Equal(gotSubCloud, wantSubCloud) {
				t.Fatalf("%s sub cloud files = %v, want %v", backend, gotSubCloud, wantSubCloud)
			}

			// Verify local STRM, poster, subtitle, and NFO <title> updates.
			for _, mustAbsent := range []string{
				filepath.Join(localRootDir, "足_3840x2160_ghq-5.strm"),
				filepath.Join(localRootDir, "足_3840x2160_ghq-5-poster.jpg"),
				filepath.Join(localRootDir, "足_3840x2160_ghq-5.nfo"),
				filepath.Join(localRootDir, "足_3840x2160_ghq-5.srt"),
				filepath.Join(localSubDir, "2.8私信 萝卜插入双洞 (AI增强4K).strm"),
			} {
				if _, statErr := os.Stat(mustAbsent); !os.IsNotExist(statErr) {
					t.Fatalf("expected stale local file removed/renamed: %s (err=%v)", mustAbsent, statErr)
				}
			}

			for _, mustExist := range []string{
				filepath.Join(localRootDir, "足.strm"),
				filepath.Join(localRootDir, "足-poster.jpg"),
				filepath.Join(localRootDir, "足.nfo"),
				filepath.Join(localRootDir, "足.srt"),
				filepath.Join(localRootDir, "我想你啦.strm"),
				filepath.Join(localRootDir, "我想你啦.nfo"),
				filepath.Join(localRootDir, "日理万机女房东.strm"),
				filepath.Join(localRootDir, "娜娜 正片SM调教系列我的主人是舅妈.strm"),
				filepath.Join(localRootDir, "01.strm"),
				filepath.Join(localSubDir, "2.8私信 萝卜插入双洞.strm"),
				filepath.Join(localSubDir, "2.8私信 萝卜插入双洞.nfo"),
			} {
				if _, statErr := os.Stat(mustExist); statErr != nil {
					t.Fatalf("expected local file %s: %v", mustExist, statErr)
				}
			}

			// Check NFO title updated cleanly (and locked NFO untouched).
			zuNFO, err := os.ReadFile(filepath.Join(localRootDir, "足.nfo"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(zuNFO), "<title>Nana taipei 足</title>") || strings.Contains(string(zuNFO), "3840x2160") || strings.Contains(string(zuNFO), "ghq-5") {
				t.Fatalf("unexpected 足.nfo content:\n%s", string(zuNFO))
			}
			if !strings.Contains(string(zuNFO), "<thumb>足-poster.jpg</thumb>") {
				t.Fatalf("expected <thumb> updated in 足.nfo:\n%s", string(zuNFO))
			}

			lockedNFO, err := os.ReadFile(filepath.Join(localRootDir, "我想你啦.nfo"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(lockedNFO), "<title>用户手动锁定标题</title>") {
				t.Fatalf("locked NFO title must not be overwritten:\n%s", string(lockedNFO))
			}

			subNFO, err := os.ReadFile(filepath.Join(localSubDir, "2.8私信 萝卜插入双洞.nfo"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(subNFO), "<title>睡衣特辑 2.8私信 萝卜插入双洞</title>") {
				t.Fatalf("unexpected nested NFO content:\n%s", string(subNFO))
			}

			// Verify new .strm content points to the rewritten cloud path/file.
			strmBytes, err := os.ReadFile(filepath.Join(localRootDir, "足.strm"))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(strmBytes), "http://old/") || !strings.HasPrefix(string(strmBytes), "http://127.0.0.1:8686/") {
				t.Fatalf("expected rewritten 302 .strm URL, got %q", string(strmBytes))
			}

			// Verify SQLite history.kept_files and media_files synced.
			updatedHist, err := database.GetHistory(ctx, histItem.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantKept := []string{
				"娜娜 正片SM调教系列我的主人是舅妈.mp4",
				"足.mp4",
				"足.srt",
				"我想你啦.mp4",
				"日理万机女房东.mp4",
				"01.mp4",
				"睡衣特辑/2.8私信 萝卜插入双洞.mp4",
			}
			if !slices.Equal(updatedHist.KeptFiles, wantKept) {
				t.Fatalf("history.KeptFiles = %v, want %v", updatedHist.KeptFiles, wantKept)
			}

			mediaID, err := database.MediaItemIDForHistory(ctx, histItem.ID, storageInstanceID(cfg, ms))
			if err == nil && mediaID > 0 {
				mfs, mErr := database.ListMediaFiles(ctx, mediaID)
				if mErr != nil {
					t.Fatal(mErr)
				}
				var mfNames []string
				for _, mf := range mfs {
					mfNames = append(mfNames, mf.FileName)
				}
				if !slices.Contains(mfNames, "足.mp4") || !slices.Contains(mfNames, "睡衣特辑/2.8私信 萝卜插入双洞.mp4") {
					t.Fatalf("media_files not synced after rewash: %v", mfNames)
				}
			}

			// 3. Second RewashPreview MUST return 0 items (strict idempotency!).
			preview2, err := eng.RewashPreview(ctx, "/lib/OnlyFans")
			if err != nil {
				t.Fatalf("second RewashPreview error = %v", err)
			}
			if preview2.WillRename != 0 || len(preview2.Items) != 0 {
				t.Fatalf("expected 0 pending items after rewash (idempotent), got %+v", preview2)
			}
		})
	}
}

func TestRewashSingleVideoDirRenameCompatibility(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	ms.strictMissingDirs = true
	libRoot := ms.ensurePath("/library/cn")
	oldDirID := ms.addDir(libRoot, "旧片名", 100)
	vidID := ms.addFile(oldDirID, "旧片名.mp4", 150*mb, 100)
	ms.addFile(oldDirID, "旧片名.chs.srt", 4096, 100)

	strmRoot := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.CnLibrary = "/library/cn"
	cfg.Cover.LocalStrmRoot = strmRoot
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := database.UpsertTitleAlias(ctx, "旧片名", "新规范片名"); err != nil {
		t.Fatal(err)
	}

	oldLocalDir := filepath.Join(strmRoot, "旧片名")
	if err := os.MkdirAll(oldLocalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(oldLocalDir, "旧片名.strm"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(oldLocalDir, "旧片名.chs.srt"), []byte("sub"), 0o644)
	_ = os.WriteFile(filepath.Join(oldLocalDir, "movie.nfo"), []byte("<movie><title>旧片名</title></movie>"), 0o644)

	hist := &db.HistoryItem{
		Ts:            time.Unix(1735000000, 0).Unix(),
		Action:        "ingested",
		MediaType:     "cn",
		OriginalName:  "旧片名",
		JavTitle:      "旧片名",
		TargetDir:     "/library/cn/旧片名",
		TargetDirID:   oldDirID,
		PrimaryFileID: vidID,
		StorageScope:  storageInstanceID(cfg, ms),
		KeptFiles:     []string{"旧片名.mp4", "旧片名.chs.srt"},
	}
	if err := database.InsertHistory(ctx, hist); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)

	prev, err := eng.RewashPreview(ctx, "")
	if err != nil || prev.WillRename != 1 || len(prev.Items) != 1 {
		t.Fatalf("RewashPreview = (%+v, %v)", prev, err)
	}
	if prev.Items[0].NewDir != "/library/cn/新规范片名" || prev.Items[0].NewVideo != "新规范片名.mp4" {
		t.Fatalf("unexpected single-video preview item: %+v", prev.Items[0])
	}

	execRes, err := eng.RewashExecute(ctx, "", []RewashExecuteItem{{
		HistoryID: prev.Items[0].HistoryID,
		DirID:     prev.Items[0].DirID,
		OldDir:    prev.Items[0].OldDir,
		NewDir:    prev.Items[0].NewDir,
	}})
	if err != nil || !execRes.OK || execRes.Renamed != 1 {
		t.Fatalf("RewashExecute = (%+v, %v)", execRes, err)
	}

	if got := testNames(ms.listChildrenByPath("/library/cn/新规范片名")); !slices.Equal(got, []string{"新规范片名.chs.srt", "新规范片名.mp4"}) {
		t.Fatalf("cloud files after single-video rewash = %v", got)
	}
	for _, p := range []string{
		filepath.Join(strmRoot, "新规范片名", "新规范片名.strm"),
		filepath.Join(strmRoot, "新规范片名", "新规范片名.chs.srt"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected renamed local file %s: %v", p, err)
		}
	}
	nfoBytes, err := os.ReadFile(filepath.Join(strmRoot, "新规范片名", "movie.nfo"))
	if err != nil || !strings.Contains(string(nfoBytes), "<title>新规范片名</title>") {
		t.Fatalf("expected movie.nfo title updated, got %q (err=%v)", string(nfoBytes), err)
	}
}

func TestRewashBatchRenameAndCollisionDedup(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()

	database := newTestDB(t)
	ms := newBatchMockStorage(config.Backend115)
	ms.strictMissingDirs = true
	libRoot := ms.ensurePath("/lib/OnlyFans")
	dirID := ms.addDir(libRoot, "Nana taipei", 100)

	f1 := ms.addFile(dirID, "www.98T.la@足_3840x2160_ghq-5.mp4", 200*mb, 100)
	f2 := ms.addFile(dirID, "sis001.com@足_1080p.mp4", 210*mb, 101)
	f3 := ms.addFile(dirID, "我想你啦_4K60帧.mp4", 220*mb, 102)
	_ = f2
	_ = f3

	cfg := config.DefaultConfig()
	cfg.Backend = config.Backend115
	cfg.Cookies115 = "UID=3001_A1_1; CID=2; SEID=3; KID=4"
	cfg.Categories = []config.CategoryConfig{{
		ID:         "onlyfans",
		Name:       "OnlyFans",
		Enabled:    true,
		Pipeline:   config.PipelineClean,
		InboxDir:   "/inbox/OnlyFans",
		LibraryDir: "/lib/OnlyFans",
	}}
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	hist := &db.HistoryItem{
		Ts:            time.Unix(1735000000, 0).Unix(),
		Action:        "ingested",
		MediaType:     "onlyfans",
		OriginalName:  "Nana taipei",
		JavTitle:      "Nana taipei",
		TargetDir:     "/lib/OnlyFans/Nana taipei",
		TargetDirID:   dirID,
		PrimaryFileID: f1,
		StorageScope:  storageInstanceID(cfg, ms),
		KeptFiles: []string{
			"www.98T.la@足_3840x2160_ghq-5.mp4",
			"sis001.com@足_1080p.mp4",
			"我想你啦_4K60帧.mp4",
		},
	}
	if err := database.InsertHistory(ctx, hist); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)

	prev, err := eng.RewashPreview(ctx, "/lib/OnlyFans")
	if err != nil || prev.WillRename != 1 || len(prev.Items) != 1 || prev.Items[0].InnerVideoChanges != 3 {
		t.Fatalf("unexpected preview: %+v (err=%v)", prev, err)
	}

	execRes, err := eng.RewashExecute(ctx, "/lib/OnlyFans", []RewashExecuteItem{{
		HistoryID: prev.Items[0].HistoryID,
		DirID:     prev.Items[0].DirID,
		OldDir:    prev.Items[0].OldDir,
		NewDir:    prev.Items[0].NewDir,
	}})
	if err != nil || !execRes.OK || execRes.Renamed != 1 {
		t.Fatalf("RewashExecute = (%+v, %v)", execRes, err)
	}

	// Must have used 115 BatchRename (1 batch call covering all 3 renamed files).
	if len(ms.batchRenameCalls) != 1 || len(ms.batchRenameCalls[0]) != 3 {
		t.Fatalf("expected 1 BatchRename call for 3 files, got batchRenameCalls=%+v renameCalls=%+v", ms.batchRenameCalls, ms.renameCalls)
	}

	gotCloud := testNames(ms.listChildrenByPath("/lib/OnlyFans/Nana taipei"))
	wantCloud := []string{"我想你啦.mp4", "足 (2).mp4", "足.mp4"}
	if !slices.Equal(gotCloud, wantCloud) {
		t.Fatalf("cloud files = %v, want %v", gotCloud, wantCloud)
	}

	// Verify idempotency after collision dedup: "足 (2).mp4" must not keep churning.
	updatedHist, err := database.GetHistory(ctx, hist.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(updatedHist.KeptFiles, "足.mp4") || !slices.Contains(updatedHist.KeptFiles, "足 (2).mp4") {
		t.Fatalf("unexpected kept_files after dedup: %v", updatedHist.KeptFiles)
	}
	prev2, err := eng.RewashPreview(ctx, "/lib/OnlyFans")
	if err != nil {
		t.Fatalf("second RewashPreview after dedup error = %v", err)
	}
	if prev2.WillRename != 0 || len(prev2.Items) != 0 {
		t.Fatalf("expected 0 pending rewash items after collision dedup (idempotent), got %+v", prev2)
	}
}

func TestStartRewashAsync_ProgressAndCompletion(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()

	database := newTestDB(t)
	ms := newBatchMockStorage(config.Backend115)
	ms.strictMissingDirs = true
	ms.ensurePath("/inbox/OnlyFans")
	libRootID := ms.ensurePath("/lib/OnlyFans")
	dirID := ms.addDir(libRootID, "Nana taipei", 100)
	subDirID := ms.addDir(dirID, "睡衣特辑", 100)

	v1Name := "www.98T.la@nana_taipei娜娜2024-02-19Onlyfans正片SM调教系列我的主人是舅妈(1).mp4"
	v2Name := "足_3840x2160_ghq-5.mp4"
	v3Name := "我想你啦_3840x2160_chf-12.mp4"
	v4Name := "www.98T.la@nana-20240311-[日理万机女房东].mp4"
	v5Name := "01.mp4"
	subVName := "2.8私信 萝卜插入双洞 (AI增强4K).mp4"

	v1ID := ms.addFileWithPickCode(dirID, v1Name, 300*mb, 101, "pc_v1")
	ms.addFileWithPickCode(dirID, v2Name, 220*mb, 102, "pc_v2")
	ms.addFileWithPickCode(dirID, v3Name, 240*mb, 103, "pc_v3")
	ms.addFileWithPickCode(dirID, v4Name, 250*mb, 104, "pc_v4")
	ms.addFileWithPickCode(dirID, v5Name, 180*mb, 105, "pc_v5")
	ms.addFileWithPickCode(subDirID, subVName, 260*mb, 106, "pc_sub1")

	cfg := config.DefaultConfig()
	cfg.Backend = config.Backend115
	cfg.Cookies115 = "UID=4001_A1_1; CID=2; SEID=3; KID=4"
	cfg.Categories = []config.CategoryConfig{{
		ID:         "onlyfans",
		Name:       "OnlyFans",
		Enabled:    true,
		Pipeline:   config.PipelineClean,
		InboxDir:   "/inbox/OnlyFans",
		LibraryDir: "/lib/OnlyFans",
	}}
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	histItem := &db.HistoryItem{
		Ts:            time.Unix(1735000000, 0).Unix(),
		Action:        "ingested",
		MediaType:     "onlyfans",
		OriginalName:  "Nana taipei",
		JavTitle:      "Nana taipei",
		TargetDir:     "/lib/OnlyFans/Nana taipei",
		TargetDirID:   dirID,
		PrimaryFileID: v1ID,
		StorageScope:  storageInstanceID(cfg, ms),
		KeptFiles: []string{
			v1Name,
			v2Name,
			v3Name,
			v4Name,
			v5Name,
			"睡衣特辑/" + subVName,
		},
	}
	if err := database.InsertHistory(ctx, histItem); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)

	prev, err := eng.RewashPreview(ctx, "/lib/OnlyFans")
	if err != nil || len(prev.Items) != 1 {
		t.Fatalf("RewashPreview = (%+v, %v)", prev, err)
	}
	pit := prev.Items[0]

	snap, err := eng.StartRewashAsync("/lib/OnlyFans", []RewashExecuteItem{{
		HistoryID: pit.HistoryID,
		DirID:     pit.DirID,
		OldDir:    pit.OldDir,
		NewDir:    pit.NewDir,
	}})
	if err != nil {
		t.Fatalf("StartRewashAsync error = %v", err)
	}
	if snap == nil || !snap.Running || snap.Status != BgTaskRunning {
		t.Fatalf("expected initial snapshot running=true status=running, got %+v", snap)
	}

	deadline := time.Now().Add(5 * time.Second)
	var finalSnap BgTaskSnapshot
	for {
		finalSnap = eng.BgTasks().Get(BgKindRewash)
		if !finalSnap.Running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for async rewash completion, last snapshot=%+v", finalSnap)
		}
		time.Sleep(15 * time.Millisecond)
	}

	if finalSnap.Status != BgTaskDone {
		t.Fatalf("expected final status=done, got %+v", finalSnap)
	}
	if finalSnap.Total < 5 || finalSnap.Done != finalSnap.Total {
		t.Fatalf("expected total>=5 and done==total, got total=%d done=%d (snap=%+v)", finalSnap.Total, finalSnap.Done, finalSnap)
	}
	if finalSnap.SubTotal != 1 || finalSnap.SubDone != 1 || finalSnap.Succeeded != 1 {
		t.Fatalf("expected sub_total=1 sub_done=1 succeeded=1, got %+v", finalSnap)
	}
	if rf, ok := finalSnap.Meta["renamed_files"].(int); !ok || rf != 5 {
		t.Fatalf("expected meta[renamed_files]=5, got %#v", finalSnap.Meta["renamed_files"])
	}

	gotRootCloud := testNames(ms.listChildrenByPath("/lib/OnlyFans/Nana taipei"))
	wantRootCloud := []string{
		"01.mp4",
		"娜娜 正片SM调教系列我的主人是舅妈.mp4",
		"我想你啦.mp4",
		"日理万机女房东.mp4",
		"睡衣特辑",
		"足.mp4",
	}
	if !slices.Equal(gotRootCloud, wantRootCloud) {
		t.Fatalf("root cloud files = %v, want %v", gotRootCloud, wantRootCloud)
	}
	gotSubCloud := testNames(ms.listChildrenByPath("/lib/OnlyFans/Nana taipei/睡衣特辑"))
	wantSubCloud := []string{"2.8私信 萝卜插入双洞.mp4"}
	if !slices.Equal(gotSubCloud, wantSubCloud) {
		t.Fatalf("sub cloud files = %v, want %v", gotSubCloud, wantSubCloud)
	}
}

type hookRenameStorage struct {
	*mockStorage
	onRename func(id, newName string) error
}

func (h *hookRenameStorage) Rename(ctx context.Context, id, newName string, pacer *storage.Pacer) error {
	if h.onRename != nil {
		if err := h.onRename(id, newName); err != nil {
			return err
		}
	}
	return h.mockStorage.Rename(ctx, id, newName, pacer)
}

func TestRewashImmediatePerFileStrmSync_SyncOnLifecycleOffAndEmbyRefresh(t *testing.T) {
	const mb = int64(1024 * 1024)
	ctx := t.Context()

	var embyMu sync.Mutex
	var embyUpdatedPaths []string
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Library/Media/Updated" && r.Method == http.MethodPost {
			var body struct {
				Updates []struct {
					Path       string `json:"Path"`
					UpdateType string `json:"UpdateType"`
				} `json:"Updates"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			embyMu.Lock()
			for _, u := range body.Updates {
				embyUpdatedPaths = append(embyUpdatedPaths, u.Path)
			}
			embyMu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer embySrv.Close()

	database := newTestDB(t)
	baseMS := newMockStorage(config.BackendCD2)
	baseMS.strictMissingDirs = true
	baseMS.ensurePath("/inbox/OnlyFans")
	libRoot := baseMS.ensurePath("/lib/OnlyFans")
	dirID := baseMS.addDir(libRoot, "Nana taipei", 100)

	// Note: ListDir sorts lexicographically, and '我' (U+6211) < '足' (U+8DB3),
	// so v1 ("我想你啦_...") is renamed first and v2 ("足_...") is renamed second.
	v1Name := "我想你啦_3840x2160_chf-12.mp4"
	v2Name := "足_3840x2160_ghq-5.mp4"
	v1ID := baseMS.addFileWithPickCode(dirID, v1Name, 200*mb, 101, "pc_imm_1")
	baseMS.addFileWithPickCode(dirID, v2Name, 210*mb, 102, "pc_imm_2")

	strmRoot := t.TempDir()
	localDir := filepath.Join(strmRoot, "OnlyFans", "Nana taipei")
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeLocal := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(localDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeLocal("我想你啦_3840x2160_chf-12.strm", "/mnt/old/我想你啦_3840x2160_chf-12.mp4\n")
	writeLocal("我想你啦_3840x2160_chf-12-poster.jpg", "poster1")
	writeLocal("我想你啦_3840x2160_chf-12.nfo", "<movie><title>Nana taipei 我想你啦 3840x2160 chf-12</title></movie>")
	writeLocal("足_3840x2160_ghq-5.strm", "/mnt/old/足_3840x2160_ghq-5.mp4\n")

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.Categories = []config.CategoryConfig{{
		ID:         "onlyfans",
		Name:       "OnlyFans",
		Enabled:    true,
		Pipeline:   config.PipelineClean,
		InboxDir:   "/inbox/OnlyFans",
		LibraryDir: "/lib/OnlyFans",
	}}
	cfg.Strm = config.DefaultStrmConfig()
	cfg.Strm.Enabled = true
	cfg.Strm.OutputRoot = strmRoot
	cfg.Strm.LayoutMode = config.StrmLayoutPreserveCategory
	cfg.Strm.ContentMode = config.StrmContentPathReplace
	cfg.Strm.PathReplaceFrom = "/lib"
	cfg.Strm.PathReplaceTo = "/mnt/cloud"
	// Deliberately disable SyncOnLifecycle to prove explicit rewash still rewrites .strm content cleanly.
	cfg.Strm.SyncOnLifecycle = false
	cfg.Emby.Enabled = true
	cfg.Emby.BaseURL = embySrv.URL
	cfg.Emby.APIKey = "test-emby-key"
	cfg.Emby.RefreshDelaySec = 0
	cfg.Emby.PathMappings = []config.PathMapping{{
		CloudPrefix: "/lib/OnlyFans",
		EmbyPrefix:  "/emby/OnlyFans",
	}}
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	histItem := &db.HistoryItem{
		Ts:            time.Unix(1735000000, 0).Unix(),
		Action:        "ingested",
		MediaType:     "onlyfans",
		OriginalName:  "Nana taipei",
		JavTitle:      "Nana taipei",
		TargetDir:     "/lib/OnlyFans/Nana taipei",
		TargetDirID:   dirID,
		PrimaryFileID: v1ID,
		StorageScope:  storageInstanceID(cfg, baseMS),
		KeptFiles:     []string{v1Name, v2Name},
	}
	if err := database.InsertHistory(ctx, histItem); err != nil {
		t.Fatal(err)
	}

	renameCount := 0
	firstSyncedBeforeSecond := false
	diagMsg := ""
	wrapped := &hookRenameStorage{
		mockStorage: baseMS,
		onRename: func(id, newName string) error {
			renameCount++
			if renameCount == 2 {
				// Before the 2nd video even renames, the 1st video's local .strm, poster & NFO MUST already be updated!
				_, oldErr := os.Stat(filepath.Join(localDir, "我想你啦_3840x2160_chf-12.strm"))
				newBytes, newErr := os.ReadFile(filepath.Join(localDir, "我想你啦.strm"))
				_, posterErr := os.Stat(filepath.Join(localDir, "我想你啦-poster.jpg"))
				nfoBytes, nfoErr := os.ReadFile(filepath.Join(localDir, "我想你啦.nfo"))
				if os.IsNotExist(oldErr) && newErr == nil && posterErr == nil && nfoErr == nil &&
					strings.Contains(string(newBytes), "/mnt/cloud/OnlyFans/Nana taipei/我想你啦.mp4") &&
					strings.Contains(string(nfoBytes), "<title>Nana taipei 我想你啦</title>") {
					firstSyncedBeforeSecond = true
				} else {
					diagMsg = fmt.Sprintf("oldErr=%v newErr=%v newStrm=%q posterErr=%v nfoErr=%v nfo=%q",
						oldErr, newErr, string(newBytes), posterErr, nfoErr, string(nfoBytes))
				}
				return context.Canceled
			}
			return nil
		},
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return wrapped, nil }),
		WithOpDelayOverride(0, 0),
	)

	_, _ = eng.RewashExecute(ctx, "/lib/OnlyFans", []RewashExecuteItem{{
		HistoryID: histItem.ID,
		DirID:     dirID,
		OldDir:    "/lib/OnlyFans/Nana taipei",
		NewDir:    "/lib/OnlyFans/Nana taipei",
	}})

	if !firstSyncedBeforeSecond {
		t.Fatalf("expected 1st video local .strm (with rewritten path), poster, and NFO title to sync IMMEDIATELY before 2nd video renamed; diag=%s", diagMsg)
	}

	if _, err := os.Stat(filepath.Join(localDir, "足_3840x2160_ghq-5.strm")); err != nil {
		t.Fatalf("expected untouched 2nd video .strm to remain intact: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	notified := false
	for time.Now().Before(deadline) {
		embyMu.Lock()
		if slices.Contains(embyUpdatedPaths, "/emby/OnlyFans/Nana taipei") {
			notified = true
		}
		embyMu.Unlock()
		if notified {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !notified {
		embyMu.Lock()
		got := append([]string(nil), embyUpdatedPaths...)
		embyMu.Unlock()
		t.Fatalf("expected Emby /Library/Media/Updated for /emby/OnlyFans/Nana taipei, got %v", got)
	}
}
