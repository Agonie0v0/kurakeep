package engine

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/replacement"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
)

func mustValidBundledCoverJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 800, 600))
	var seed uint32 = 0x9e3779b9
	for y := 0; y < 600; y++ {
		for x := 0; x < 800; x++ {
			seed = seed*1664525 + 1013904223
			r := uint8(((seed >> 16) + uint32(x*13)) & 0xff)
			g := uint8(((seed >> 8) + uint32(y*17)) & 0xff)
			b := uint8((seed + uint32((x^y)*29)) & 0xff)
			img.Set(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	if buf.Len() < cover.MinBundledBytes {
		t.Fatalf("generated JPEG %d bytes < cover.MinBundledBytes (%d)", buf.Len(), cover.MinBundledBytes)
	}
	return buf.Bytes()
}

func assertValid302StrmContent(t *testing.T, strmPath, secret, wantBackend, wantRef, wantFileName string) {
	t.Helper()
	raw, err := os.ReadFile(strmPath)
	if err != nil {
		t.Fatalf("read %s: %v", strmPath, err)
	}
	line := strings.TrimSpace(string(raw))
	u, err := url.Parse(line)
	if err != nil {
		t.Fatalf("invalid strm url %q: %v", line, err)
	}
	expectedPrefix := "/strm/play/"
	if !strings.Contains(u.EscapedPath(), expectedPrefix) {
		t.Fatalf("unexpected strm URL path %q", line)
	}
	sig := u.Query().Get("sig")
	if !strm.VerifySignature(secret, wantBackend, wantRef, wantFileName, sig) {
		t.Fatalf("VerifySignature failed for content=%q (backend=%s ref=%s name=%s)", line, wantBackend, wantRef, wantFileName)
	}
}

func TestStrmLifecycle_IngestUnifiedDirPickCodeAndRollback(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	ms := newMockStorage(config.Backend115)
	ms.strictMissingDirs = true
	cnInboxID := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/cn")
	ms.ensurePath("/inbox/jav")
	ms.ensurePath("/library/jav")

	strmRoot := t.TempDir()
	secret := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Backend = config.Backend115
		c.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
		c.Cover.Enabled = true
		c.Cover.GenerateNfo = true
		c.Cover.Mode = config.CoverModeLocalStrm
		c.Cover.PreferBundledImage = true
		c.Words.AdWords = []string{"广告站"}
		c.Strm = config.DefaultStrmConfig()
		c.Strm.Enabled = true
		c.Strm.OutputRoot = strmRoot
		c.Strm.LayoutMode = config.StrmLayoutPreserveCategory
		c.Strm.ContentMode = config.StrmContentKuraKeep302
		c.Strm.PlaybackBaseURL = "http://127.0.0.1:8686"
		c.Strm.SignSecret = secret
		c.Strm.SyncSubtitles = true
		c.Strm.SyncOnIngest = true
		c.Strm.SyncOnLifecycle = true
	})

	const mb = 1024 * 1024
	subData := []byte("1\n00:00:01,000 --> 00:00:02,000\n你好\n")
	imgData := mustValidBundledCoverJPEG(t)
	workDirID := ms.addDir(cnInboxID, "[广告站] 国产多段 测试作品 1080p", 100)
	ms.addFileWithPickCode(workDirID, "movie_CD1.mp4", 20*mb, 101, "pc_cd1_xyz")
	ms.addFileWithPickCode(workDirID, "movie_CD2.mp4", 22*mb, 102, "pc_cd2_xyz")
	subID := ms.addFileWithPickCode(workDirID, "movie_CD1.srt", int64(len(subData)), 103, "pc_sub_xyz")
	ms.setBlob(subID, subData)
	imgID := ms.addFile(workDirID, "poster.jpg", int64(len(imgData)), 104)
	ms.setBlob(imgID, imgData)

	now := time.Unix(1700000000, 0)
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	dryRun := false
	runRec, err := eng.RunOnce(ctx, &dryRun, "test")
	if err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if runRec.CnCount != 1 {
		t.Fatalf("RunOnce CnCount = %d, rec=%+v", runRec.CnCount, runRec)
	}
	runID := runRec.ID

	// Preserve category layout puts CN category ("cn") files under <strmRoot>/cn/<cleanTitle>/...
	unifiedDir := filepath.Join(strmRoot, "cn", "国产多段 测试作品")
	cd1Strm := filepath.Join(unifiedDir, "01.strm")
	cd2Strm := filepath.Join(unifiedDir, "02.strm")
	cd1Sub := filepath.Join(unifiedDir, "01.srt")
	posterPath := filepath.Join(unifiedDir, "poster.jpg")
	cd1Poster := filepath.Join(unifiedDir, "01-poster.jpg")
	cd2Poster := filepath.Join(unifiedDir, "02-poster.jpg")
	cd1Nfo := filepath.Join(unifiedDir, "01.nfo")
	cd2Nfo := filepath.Join(unifiedDir, "02.nfo")

	for _, p := range []string{cd1Strm, cd2Strm, cd1Sub, posterPath, cd1Poster, cd2Poster, cd1Nfo, cd2Nfo} {
		if _, statErr := os.Stat(p); statErr != nil {
			t.Fatalf("expected unified artifact %s: %v", p, statErr)
		}
	}
	assertValid302StrmContent(t, cd1Strm, secret, "115", "pc_cd1_xyz", "01.mp4")
	assertValid302StrmContent(t, cd2Strm, secret, "115", "pc_cd2_xyz", "02.mp4")

	// Verify PickCode propagated into DB media_files.
	items, _, err := database.QueryMediaItems(ctx, db.MediaFilter{Page: 1, PageSize: 20})
	if err != nil || len(items) != 1 {
		t.Fatalf("QueryMediaItems = (%+v, %v)", items, err)
	}
	files, err := database.ListMediaFiles(ctx, items[0].ID)
	if err != nil {
		t.Fatalf("ListMediaFiles error = %v", err)
	}
	gotPickCodes := map[string]string{}
	for _, f := range files {
		gotPickCodes[f.FileName] = f.PickCode
	}
	if gotPickCodes["01.mp4"] != "pc_cd1_xyz" || gotPickCodes["02.mp4"] != "pc_cd2_xyz" {
		t.Fatalf("unexpected media_files PickCodes: %+v", gotPickCodes)
	}

	// Add an unrelated user-owned file into unifiedDir; RollbackRun MUST preserve it while removing generated .strm & sub & cover & nfo.
	personalFile := filepath.Join(unifiedDir, "personal.txt")
	if err := os.WriteFile(personalFile, []byte("keep-me"), 0o644); err != nil {
		t.Fatal(err)
	}

	rbRes, err := eng.RollbackRun(ctx, runID)
	if err != nil || !rbRes.OK {
		t.Fatalf("RollbackRun = (%+v, %v)", rbRes, err)
	}

	for _, removedPath := range []string{cd1Strm, cd2Strm, cd1Sub, posterPath, cd1Poster, cd2Poster, cd1Nfo, cd2Nfo} {
		if _, statErr := os.Stat(removedPath); !os.IsNotExist(statErr) {
			t.Fatalf("expected artifact %s removed on rollback, statErr=%v", removedPath, statErr)
		}
	}
	if data, rErr := os.ReadFile(personalFile); rErr != nil || string(data) != "keep-me" {
		t.Fatalf("personal.txt must be preserved on rollback, got data=%q err=%v", data, rErr)
	}
}

func TestStrmLifecycle_RewashRenamesAndRewritesStrmAndSubtitle(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	ms := newMockStorage(config.Backend115)
	ms.strictMissingDirs = true
	cnInboxID := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/cn")
	ms.ensurePath("/inbox/jav")
	ms.ensurePath("/library/jav")

	strmRoot := t.TempDir()
	secret := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Backend = config.Backend115
		c.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
		c.Cover.Enabled = true
		c.Strm = config.DefaultStrmConfig()
		c.Strm.Enabled = true
		c.Strm.OutputRoot = strmRoot
		c.Strm.LayoutMode = config.StrmLayoutPreserveCategory
		c.Strm.ContentMode = config.StrmContentKuraKeep302
		c.Strm.PlaybackBaseURL = "http://127.0.0.1:8686"
		c.Strm.SignSecret = secret
		c.Strm.SyncSubtitles = true
		c.Strm.SyncOnIngest = true
		c.Strm.SyncOnLifecycle = true
	})

	const mb = 1024 * 1024
	dirID := ms.addDir(cnInboxID, "原始旧名称 1080p", 100)
	ms.addFileWithPickCode(dirID, "原始旧名称 1080p.mp4", 20*mb, 101, "pc_rewash_1")

	now := time.Unix(1700000000, 0)
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	dryRun := false
	rec, err := eng.RunOnce(ctx, &dryRun, "test")
	if err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if rec.CnCount != 1 {
		t.Fatalf("RunOnce CnCount = %d, rec=%+v", rec.CnCount, rec)
	}
	oldStrm := filepath.Join(strmRoot, "cn", "原始旧名称", "原始旧名称.strm")
	if _, err := os.Stat(oldStrm); err != nil {
		t.Fatalf("expected old strm %s: %v", oldStrm, err)
	}
	// Attach matching-stem subtitle to the ingested cloud directory & local STRM dir before Rewash.
	ingestedCloudDir := ms.ensurePath("/library/cn/原始旧名称")
	subData := []byte("sub")
	subID := ms.addFileWithPickCode(ingestedCloudDir, "原始旧名称.srt", int64(len(subData)), 102, "pc_rewash_sub")
	ms.setBlob(subID, subData)
	oldSub := filepath.Join(strmRoot, "cn", "原始旧名称", "原始旧名称.srt")
	if err := os.WriteFile(oldSub, subData, 0o644); err != nil {
		t.Fatal(err)
	}

	// Add alias so Rewash proposes renaming 原始旧名称 -> 规范新标题.
	if _, err := database.UpsertTitleAlias(ctx, "原始旧名称", "规范新标题"); err != nil {
		t.Fatal(err)
	}
	preview, err := eng.RewashPreview(ctx, "")
	if err != nil || len(preview.Items) != 1 {
		t.Fatalf("RewashPreview = (%+v, %v)", preview, err)
	}
	execItems := make([]RewashExecuteItem, 0, len(preview.Items))
	for _, it := range preview.Items {
		execItems = append(execItems, RewashExecuteItem{
			HistoryID: it.HistoryID,
			DirID:     it.DirID,
			OldDir:    it.OldDir,
			NewDir:    it.NewDir,
		})
	}
	execRes, err := eng.RewashExecute(ctx, "", execItems)
	if err != nil || execRes.Renamed != 1 {
		t.Fatalf("RewashExecute = (%+v, %v)", execRes, err)
	}

	if _, err := os.Stat(oldStrm); !os.IsNotExist(err) {
		t.Fatalf("expected old strm %s removed after rewash", oldStrm)
	}
	if _, err := os.Stat(oldSub); !os.IsNotExist(err) {
		t.Fatalf("expected old sub %s removed after rewash", oldSub)
	}

	newStrm := filepath.Join(strmRoot, "cn", "规范新标题", "规范新标题.strm")
	newSub := filepath.Join(strmRoot, "cn", "规范新标题", "规范新标题.srt")
	if _, err := os.Stat(newStrm); err != nil {
		t.Fatalf("expected new strm %s: %v", newStrm, err)
	}
	if _, err := os.Stat(newSub); err != nil {
		t.Fatalf("expected renamed sub %s: %v", newSub, err)
	}
	assertValid302StrmContent(t, newStrm, secret, "115", "pc_rewash_1", "规范新标题.mp4")
}

func TestStrmLifecycle_SmartReplacementExecuteAndRestore(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	root := t.TempDir()
	localClient, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	strmRoot := t.TempDir()
	secret := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	libRel := "/library/jav/SSIS-001"
	inRel := "/inbox/jav/SSIS-001-4K"
	libDir := filepath.Join(root, filepath.FromSlash(libRel))
	inDir := filepath.Join(root, filepath.FromSlash(inRel))
	_ = os.MkdirAll(libDir, 0o755)
	_ = os.MkdirAll(inDir, 0o755)
	oldVideoPath := filepath.Join(libDir, "SSIS-001.mp4")
	newVideoPath := filepath.Join(inDir, "SSIS-001-4K-C.mp4")
	_ = os.WriteFile(oldVideoPath, []byte("OLD-1080P"), 0o644)
	_ = os.WriteFile(newVideoPath, []byte("NEW-4K-SUBBED-DATA"), 0o644)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = root
	cfg.JavLibrary = "/library/jav"
	cfg.JavInbox = "/inbox/jav"
	cfg.Replacement.Enabled = true
	cfg.Replacement.RecycleDir = ".kurakeep_recycle"
	cfg.Strm = config.DefaultStrmConfig()
	cfg.Strm.Enabled = true
	cfg.Strm.OutputRoot = strmRoot
	cfg.Strm.LayoutMode = config.StrmLayoutPreserveCategory
	cfg.Strm.ContentMode = config.StrmContentPathReplace
	cfg.Strm.PathReplaceFrom = "/library/jav"
	cfg.Strm.PathReplaceTo = "/mnt/media/jav"
	cfg.Strm.SignSecret = secret
	cfg.Strm.SyncOnIngest = true
	cfg.Strm.SyncOnLifecycle = true
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	// Seed existing indexed media item & initial STRM file.
	scope := storage.InstanceID(cfg, localClient)
	libRoot := &db.LibraryRoot{Name: "JAV", CategoryID: "jav", Backend: config.BackendLocal, RootKind: "library", RootPath: "/library/jav", StorageScope: scope}
	_ = database.UpsertLibraryRoot(ctx, libRoot)
	scope = libRoot.StorageScope
	mi := &db.MediaItem{
		RootID:        libRoot.ID,
		CategoryID:    "jav",
		StorageScope:  scope,
		ItemKey:       db.CanonicalMediaItemKeyForScope(scope, libRel, "SSIS-001"),
		Number:        "SSIS-001",
		Title:         "Old Work",
		TargetDir:     libRel,
		TargetDirID:   libRel,
		PrimaryFileID: libRel + "/SSIS-001.mp4",
		FileSize:      9,
		QualityTier:   "1080p",
	}
	if err := database.SaveLibraryIndex(ctx, libRoot, mi, []db.MediaFile{{
		Kind:          "video",
		FileName:      "SSIS-001.mp4",
		FilePath:      libRel + "/SSIS-001.mp4",
		StorageFileID: libRel + "/SSIS-001.mp4",
		Size:          9,
	}}, nil); err != nil {
		t.Fatal(err)
	}

	oldStrm := filepath.Join(strmRoot, "jav", "SSIS-001", "SSIS-001.strm")
	_ = os.MkdirAll(filepath.Dir(oldStrm), 0o755)
	_ = os.WriteFile(oldStrm, []byte("/mnt/media/jav/SSIS-001/SSIS-001.mp4"), 0o644)

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return localClient, nil }),
		WithOpDelayOverride(0, 0),
	)

	plan, err := eng.PreviewReplacement(ctx, replacement.PreviewRequest{
		MediaItemID: mi.ID,
		LibraryRoot: "/library/jav",
		Existing: replacement.Version{
			Number: "SSIS-001",
			Dir:    libRel,
			Files:  []replacement.VideoFile{{Path: libRel + "/SSIS-001.mp4", FileID: libRel + "/SSIS-001.mp4", Size: 9, Quality: "1080P"}},
		},
		Incoming: replacement.Version{
			Number: "SSIS-001",
			Dir:    inRel,
			Files:  []replacement.VideoFile{{Path: inRel + "/SSIS-001-4K-C.mp4", FileID: inRel + "/SSIS-001-4K-C.mp4", Size: 18, Quality: "4K", HasSubtitle: true}},
		},
	})
	if err != nil || plan.Decision != replacement.DecisionReplace {
		t.Fatalf("PreviewReplacement = (%+v, %v)", plan, err)
	}

	execRes, err := eng.ExecuteReplacement(ctx, plan, mi.ID)
	if err != nil {
		t.Fatalf("ExecuteReplacement error = %v", err)
	}

	if _, err := os.Stat(oldStrm); !os.IsNotExist(err) {
		t.Fatalf("expected old strm %s removed after replacement execute", oldStrm)
	}
	newStrm := filepath.Join(strmRoot, "jav", "SSIS-001", "SSIS-001-4K-C.strm")
	gotNew, err := os.ReadFile(newStrm)
	if err != nil || strings.TrimSpace(string(gotNew)) != "/mnt/media/jav/SSIS-001/SSIS-001-4K-C.mp4" {
		t.Fatalf("unexpected new strm content %q err=%v", gotNew, err)
	}

	// Restore replacement -> new .strm removed, old .strm restored.
	if _, err := eng.RestoreReplacement(ctx, execRes.RecordID); err != nil {
		t.Fatalf("RestoreReplacement error = %v", err)
	}
	if _, err := os.Stat(newStrm); !os.IsNotExist(err) {
		t.Fatalf("expected new strm %s removed after replacement restore", newStrm)
	}
	gotOld, err := os.ReadFile(oldStrm)
	if err != nil || strings.TrimSpace(string(gotOld)) != "/mnt/media/jav/SSIS-001/SSIS-001.mp4" {
		t.Fatalf("expected restored old strm content, got %q err=%v", gotOld, err)
	}
}

func TestStrmLifecycle_DuplicateCleanupAndDeadlinkAndDisabledRegression(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	cnInboxID := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/cn")
	ms.ensurePath("/inbox/jav")
	ms.ensurePath("/library/jav")

	strmRoot := t.TempDir()
	cfg := saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Backend = config.BackendCD2
		c.Cover.Enabled = false
		c.Strm = config.DefaultStrmConfig()
		c.Strm.Enabled = true
		c.Strm.OutputRoot = strmRoot
		c.Strm.LayoutMode = config.StrmLayoutPreserveCategory
		c.Strm.ContentMode = config.StrmContentPathReplace
		c.Strm.PathReplaceFrom = "/library/cn"
		c.Strm.PathReplaceTo = "/media/cn"
		c.Strm.SyncOnIngest = true
		c.Strm.SyncOnLifecycle = true
	})

	const mb = 1024 * 1024
	scope := storage.InstanceID(cfg, ms)
	// Shared dir duplicate scenario: survivor "Keep.mp4" and discarded "Discard.mp4" in same cloud folder.
	sharedCloudDir := ms.ensurePath("/library/cn/SharedTitle")
	sharedKeepID := ms.addFile(sharedCloudDir, "Keep.mp4", 40*mb, 200)
	sharedDropID := ms.addFile(sharedCloudDir, "Discard.mp4", 10*mb, 100)
	keepHist := &db.HistoryItem{
		RunID: 1, Ts: 200, MediaType: "cn", Action: "ingested", StorageScope: scope,
		OriginalName: "Keep.mp4", JavTitle: "SharedTitle", TargetDir: "/library/cn/SharedTitle", TargetDirID: sharedCloudDir, PrimaryFileID: sharedKeepID, KeptFiles: []string{"Keep.mp4"},
	}
	dropHist := &db.HistoryItem{
		RunID: 2, Ts: 100, MediaType: "cn", Action: "ingested", StorageScope: scope,
		OriginalName: "Discard.mp4", JavTitle: "SharedTitle", TargetDir: "/library/cn/SharedTitle", TargetDirID: sharedCloudDir, PrimaryFileID: sharedDropID, KeptFiles: []string{"Discard.mp4"},
	}
	_ = database.InsertHistory(ctx, keepHist)
	_ = database.InsertHistory(ctx, dropHist)
	// Record valid applied run_actions for both keepHist & dropHist so ResolveDuplicateGroup verifies both cleanly.
	_ = database.InsertRunAction(ctx, &db.RunAction{
		RunID: 1, HistoryID: keepHist.ID, Seq: 1, ActionType: "move", Backend: config.BackendCD2,
		SrcID: "/inbox/cn/Keep.mp4", DstID: sharedKeepID, Status: "applied",
		MetaJSON: `{"storage_instance_id":"` + scope + `","size":41943040,"mtime":200,"identity_captured":true}`,
	})
	_ = database.InsertRunAction(ctx, &db.RunAction{
		RunID: 2, HistoryID: dropHist.ID, Seq: 1, ActionType: "move", Backend: config.BackendCD2,
		SrcID: "/inbox/cn/Discard.mp4", DstID: sharedDropID, Status: "applied",
		MetaJSON: `{"storage_instance_id":"` + scope + `","size":10485760,"mtime":100,"identity_captured":true}`,
	})

	sharedLocalDir := filepath.Join(strmRoot, "cn", "SharedTitle")
	_ = os.MkdirAll(sharedLocalDir, 0o755)
	keepStrm := filepath.Join(sharedLocalDir, "Keep.strm")
	dropStrm := filepath.Join(sharedLocalDir, "Discard.strm")
	_ = os.WriteFile(keepStrm, []byte("/media/cn/SharedTitle/Keep.mp4"), 0o644)
	_ = os.WriteFile(dropStrm, []byte("/media/cn/SharedTitle/Discard.mp4"), 0o644)

	dupGrp := &db.DuplicateGroup{
		Fingerprint:   "title:shared",
		MediaType:     "cn",
		Status:        "pending",
		HistoryIDs:    []int64{keepHist.ID, dropHist.ID},
		RecommendedID: keepHist.ID,
	}
	if err := database.UpsertDuplicateGroup(ctx, dupGrp); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)
	deleted, errs, err := eng.ResolveDuplicateGroup(ctx, dupGrp.ID, "keep_selected", []int64{keepHist.ID})
	if err != nil || len(errs) > 0 || deleted != 1 {
		t.Fatalf("ResolveDuplicateGroup deleted=%d errs=%v err=%v", deleted, errs, err)
	}
	if _, statErr := os.Stat(dropStrm); !os.IsNotExist(statErr) {
		t.Fatalf("expected discarded strm %s removed", dropStrm)
	}
	if _, statErr := os.Stat(keepStrm); statErr != nil {
		t.Fatalf("survivor strm %s MUST NOT be deleted in shared dir: %v", keepStrm, statErr)
	}

	// Deadlink cleanup removes only .strm and keeps unrelated personal.txt.
	deadHist := &db.HistoryItem{
		RunID: 3, Ts: 300, MediaType: "cn", Action: "ingested", StorageScope: keepHist.StorageScope,
		OriginalName: "Gone.mp4", JavTitle: "DeadMovie", TargetDir: "/library/cn/DeadMovie", TargetDirID: "/library/cn/DeadMovie", KeptFiles: []string{"Gone.mp4"},
	}
	_ = database.InsertHistory(ctx, deadHist)
	deadLocalDir := filepath.Join(strmRoot, "cn", "DeadMovie")
	_ = os.MkdirAll(deadLocalDir, 0o755)
	deadStrm := filepath.Join(deadLocalDir, "Gone.strm")
	deadKeep := filepath.Join(deadLocalDir, "note.txt")
	_ = os.WriteFile(deadStrm, []byte("x"), 0o644)
	_ = os.WriteFile(deadKeep, []byte("user"), 0o644)
	if err := eng.CleanDeadLink(ctx, deadHist.ID); err != nil {
		t.Fatalf("CleanDeadLink error = %v", err)
	}
	if _, statErr := os.Stat(deadStrm); !os.IsNotExist(statErr) {
		t.Fatalf("expected deadlink strm removed")
	}
	if _, statErr := os.Stat(deadKeep); statErr != nil {
		t.Fatalf("non-strm file %s must be kept on deadlink cleanup: %v", deadKeep, statErr)
	}

	// Disabled STRM preserves 100% legacy directory layout without category subdir or .strm generation.
	legacyRoot := t.TempDir()
	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Backend = config.BackendCD2
		c.Cover.Enabled = true
		c.Cover.Mode = config.CoverModeLocalStrm
		c.Cover.LocalStrmRoot = legacyRoot
		c.Cover.PreferBundledImage = true
		c.Strm.Enabled = false
	})
	legImgBytes := mustValidBundledCoverJPEG(t)
	legDir := ms.addDir(cnInboxID, "LegacyNoStrm", 400)
	ms.addFile(legDir, "LegacyNoStrm.mp4", 20*mb, 401)
	legImg := ms.addFile(legDir, "poster.jpg", int64(len(legImgBytes)), 402)
	ms.setBlob(legImg, legImgBytes)
	dryRun := false
	legRec, err := eng.RunOnce(ctx, &dryRun, "test")
	if err != nil {
		t.Fatalf("legacy RunOnce error = %v", err)
	}
	if legRec.CnCount != 1 {
		t.Fatalf("legacy RunOnce CnCount = %d, rec=%+v", legRec.CnCount, legRec)
	}
	if _, statErr := os.Stat(filepath.Join(legacyRoot, "LegacyNoStrm", "poster.jpg")); statErr != nil {
		t.Fatalf("expected legacy poster at root/LegacyNoStrm/poster.jpg: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(legacyRoot, "LegacyNoStrm", "LegacyNoStrm.strm")); !os.IsNotExist(statErr) {
		t.Fatalf("disabled STRM must NOT generate .strm files")
	}
}
