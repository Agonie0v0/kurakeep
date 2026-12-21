package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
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
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

type mockOfflineUploadStorage struct {
	*mockStorage
	offlineMu        sync.Mutex
	offlineTasks     []storage.OfflineTask
	listOfflineCalls int
	uploaded         map[string][]byte
	uploadOrder      []string
	uploadErrByFile  map[string]error
}

func newMockOfflineUploadStorage(backend string) *mockOfflineUploadStorage {
	return &mockOfflineUploadStorage{
		mockStorage: newMockStorage(backend),
		uploaded:    make(map[string][]byte),
	}
}

func (m *mockOfflineUploadStorage) setOfflineTasks(tasks []storage.OfflineTask) {
	m.offlineMu.Lock()
	defer m.offlineMu.Unlock()
	m.offlineTasks = append([]storage.OfflineTask(nil), tasks...)
}

func (m *mockOfflineUploadStorage) ListOfflineTasks(ctx context.Context) (storage.OfflineListResult, error) {
	m.offlineMu.Lock()
	defer m.offlineMu.Unlock()
	m.listOfflineCalls++
	return storage.OfflineListResult{
		Tasks:   append([]storage.OfflineTask(nil), m.offlineTasks...),
		Backend: m.BackendName(),
	}, nil
}

func (m *mockOfflineUploadStorage) listOfflineCount() int {
	m.offlineMu.Lock()
	defer m.offlineMu.Unlock()
	return m.listOfflineCalls
}

func (m *mockOfflineUploadStorage) resetListOfflineCount() {
	m.offlineMu.Lock()
	defer m.offlineMu.Unlock()
	m.listOfflineCalls = 0
}

func (m *mockOfflineUploadStorage) AddOfflineURLs(ctx context.Context, urls []string, targetDirRef string) ([]string, error) {
	return nil, nil
}

func (m *mockOfflineUploadStorage) DeleteOfflineTasks(ctx context.Context, hashes []string, deleteFiles bool) error {
	return nil
}

func (m *mockOfflineUploadStorage) ClearOfflineTasks(ctx context.Context, scope string) error {
	return nil
}

func (m *mockOfflineUploadStorage) UploadFile(ctx context.Context, parentDirID, fileName string, data []byte, pacer *storage.Pacer) (string, error) {
	if err := pacer.Act(ctx, "upload:"+fileName); err != nil {
		return "", err
	}
	m.offlineMu.Lock()
	var injectedErr error
	if m.uploadErrByFile != nil {
		injectedErr = m.uploadErrByFile[fileName]
	}
	m.offlineMu.Unlock()
	if injectedErr != nil {
		return "", injectedErr
	}
	id := m.addFile(parentDirID, fileName, int64(len(data)), 100)
	m.offlineMu.Lock()
	m.uploaded[parentDirID+"/"+fileName] = append([]byte(nil), data...)
	m.uploadOrder = append(m.uploadOrder, fileName)
	m.offlineMu.Unlock()
	return id, nil
}

func (m *mockOfflineUploadStorage) GetDownloadSource(ctx context.Context, fileID string, opts storage.DownloadOptions) (*storage.DownloadSource, error) {
	return nil, errors.New("no stream in unit test")
}

func (m *mockOfflineUploadStorage) DownloadBytes(ctx context.Context, fileID string, maxBytes int64, opts storage.DownloadOptions) ([]byte, error) {
	m.mu.Lock()
	_, ok := m.nodes[fileID]
	m.mu.Unlock()
	if !ok {
		return nil, errors.New("file not found")
	}
	img := image.NewRGBA(image.Rect(0, 0, 800, 600))
	for y := 0; y < 600; y++ {
		for x := 0; x < 800; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8((x * 37) % 255), G: uint8((y * 53) % 255), B: uint8(((x + y) * 19) % 255), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func TestAudit_ScanDeadLinksNotFoundStopRunAndEmptyTargetDirID(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	ms.strictMissingDirs = true
	ms.ensurePath("/inbox/cn")
	libID := ms.ensurePath("/library/cn")
	aliveDir := ms.addDir(libID, "存活影片", 100)
	aliveFile := ms.addFile(aliveDir, "存活影片.mp4", 1024, 100)

	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Engine.CrossRunBackoff = true
	})

	hAlive := &db.HistoryItem{
		RunID: 1, Ts: 100, MediaType: "cn", Action: "ingested",
		OriginalName: "存活影片", TargetDir: "/library/cn/存活影片",
		TargetDirID: aliveDir, PrimaryFileID: aliveFile, KeptFiles: []string{"存活影片.mp4"},
	}
	// Missing TargetDirID where ListDir returns *storage.StopRunError{"dir not found: ..."}
	hMissingByID := &db.HistoryItem{
		RunID: 1, Ts: 101, MediaType: "cn", Action: "ingested",
		OriginalName: "缺失ID影片", TargetDir: "/library/cn/缺失ID影片",
		TargetDirID: "/library/cn/缺失ID影片", PrimaryFileID: "/library/cn/缺失ID影片/缺失ID影片.mp4",
	}
	// Empty TargetDirID on CD2 where ResolveDir is a local no-op, must be caught via ListDir!
	hMissingEmptyDirID := &db.HistoryItem{
		RunID: 1, Ts: 102, MediaType: "cn", Action: "ingested",
		OriginalName: "无DirID缺失影片", TargetDir: "/library/cn/无DirID缺失影片",
		TargetDirID: "", KeptFiles: []string{"无DirID缺失影片.mp4"},
	}
	for _, h := range []*db.HistoryItem{hAlive, hMissingByID, hMissingEmptyDirID} {
		if err := database.InsertHistory(ctx, h); err != nil {
			t.Fatalf("InsertHistory: %v", err)
		}
	}

	now := time.Unix(1700001000, 0)
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	res, err := eng.ScanDeadLinks(ctx, 10)
	if err != nil {
		t.Fatalf("ScanDeadLinks err = %v", err)
	}
	if res.StoppedEarly || res.Checked != 3 || res.Missing != 2 {
		t.Fatalf("unexpected ScanDeadLinks result: %+v", res)
	}

	if streak, found, _ := database.GetKV(ctx, kvRiskBackoffStreak); found && streak != "0" && streak != "" {
		t.Fatalf("not-found errors must NOT trigger risk backoff, got streak=%q", streak)
	}

	for _, id := range []int64{hMissingByID.ID, hMissingEmptyDirID.ID} {
		got, gErr := database.GetHistory(ctx, id)
		if gErr != nil {
			t.Fatalf("GetHistory(%d): %v", id, gErr)
		}
		if got.LinkStatus != "missing" || got.LastCheckedAt != now.Unix() {
			t.Fatalf("record #%d expected missing & cursor advanced, got status=%q checked_at=%d", id, got.LinkStatus, got.LastCheckedAt)
		}
	}
}

func TestAudit_RewashHijackDefenseInnerFilesAndMultiCategory(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	ms.strictMissingDirs = true
	ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/cn")
	krLib := ms.ensurePath("/library/kr")
	strmRoot := filepath.Join(t.TempDir(), "strm")

	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Cover.LocalStrmRoot = strmRoot
		c.Categories = append(c.EffectiveCategories(), config.CategoryConfig{
			ID:         "kr",
			Name:       "韩区",
			Enabled:    true,
			Pipeline:   config.PipelineClean,
			InboxDir:   "/inbox/kr",
			LibraryDir: "/library/kr",
		})
	})
	ms.ensurePath("/inbox/kr")

	krOldDir := ms.addDir(krLib, "旧韩区标题", 100)
	ms.addFile(krOldDir, "旧韩区标题.mp4", 50*1024*1024, 100)
	ms.addFile(krOldDir, "旧韩区标题.zh.srt", 4096, 100)

	hist := &db.HistoryItem{
		RunID:         1,
		Ts:            100,
		MediaType:     "kr",
		Action:        "ingested",
		OriginalName:  "旧韩区标题 1080p",
		JavTitle:      "旧韩区标题",
		TargetDir:     "/library/kr/旧韩区标题",
		TargetDirID:   krOldDir,
		PrimaryFileID: "/library/kr/旧韩区标题/旧韩区标题.mp4",
		KeptFiles:     []string{"旧韩区标题.mp4", "旧韩区标题.zh.srt", "movie.nfo"},
	}
	if err := database.InsertHistory(ctx, hist); err != nil {
		t.Fatalf("InsertHistory: %v", err)
	}

	localOldDir := filepath.Join(strmRoot, "旧韩区标题")
	_ = os.MkdirAll(localOldDir, 0o755)
	_ = os.WriteFile(filepath.Join(localOldDir, "旧韩区标题.strm"), []byte("/library/kr/旧韩区标题/旧韩区标题.mp4"), 0o644)
	_ = os.WriteFile(filepath.Join(localOldDir, "旧韩区标题.zh.srt"), []byte("sub"), 0o644)
	_ = os.WriteFile(filepath.Join(localOldDir, "movie.nfo"), []byte("<movie/>"), 0o644)

	_, _ = database.UpsertTitleAlias(ctx, "旧韩区标题", "新韩区标准名")

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)

	replay, err := eng.ReplayCNWords(ctx, 50, nil)
	if err != nil || replay.Total != 1 || replay.Changed != 1 {
		t.Fatalf("ReplayCNWords should include clean-pipeline kr category: res=%+v err=%v", replay, err)
	}

	prev, err := eng.RewashPreview(ctx, "/library/kr")
	if err != nil || prev.WillRename != 1 || len(prev.Items) != 1 {
		t.Fatalf("RewashPreview(kr) failed: prev=%+v err=%v", prev, err)
	}
	if prev.Items[0].NewVideo != "新韩区标准名.mp4" {
		t.Fatalf("expected NewVideo=新韩区标准名.mp4, got %q", prev.Items[0].NewVideo)
	}

	// Attempt parent directory hijack via NewDir="/hijacked_parent/新韩区标准名"
	execRes, err := eng.RewashExecute(ctx, "", []RewashExecuteItem{{
		HistoryID: hist.ID,
		DirID:     hist.TargetDirID,
		OldDir:    "/hijacked_old/旧韩区标题",
		NewDir:    "/hijacked_parent/新韩区标准名",
	}})
	if err != nil || !execRes.OK || execRes.Renamed != 1 {
		t.Fatalf("RewashExecute failed: res=%+v err=%v", execRes, err)
	}

	updated, err := database.GetHistory(ctx, hist.ID)
	if err != nil {
		t.Fatalf("GetHistory: %v", err)
	}
	if updated.TargetDir != "/library/kr/新韩区标准名" {
		t.Fatalf("parent directory hijack NOT blocked: TargetDir = %q", updated.TargetDir)
	}
	if updated.PrimaryFileID != "/library/kr/新韩区标准名/新韩区标准名.mp4" {
		t.Fatalf("PrimaryFileID not updated: %q", updated.PrimaryFileID)
	}
	wantKept := []string{"新韩区标准名.mp4", "新韩区标准名.zh.srt", "movie.nfo"}
	if !slices.Equal(updated.KeptFiles, wantKept) {
		t.Fatalf("KeptFiles = %v, want %v", updated.KeptFiles, wantKept)
	}

	cloudChildren := ms.listChildrenByPath("/library/kr/新韩区标准名")
	var cloudNames []string
	for _, c := range cloudChildren {
		cloudNames = append(cloudNames, c.name)
	}
	if !slices.Equal(cloudNames, []string{"新韩区标准名.mp4", "新韩区标准名.zh.srt"}) {
		t.Fatalf("cloud inner files = %v", cloudNames)
	}
	for _, f := range []string{"新韩区标准名.strm", "新韩区标准名.zh.srt", "movie.nfo"} {
		if _, err := os.Stat(filepath.Join(strmRoot, "新韩区标准名", f)); err != nil {
			t.Fatalf("expected local STRM file %s: %v", f, err)
		}
	}
}

func TestAudit_RollbackPreExistingDirsNestedSourceAndRemappedID(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	ms.strictMissingDirs = true
	javInbox := ms.ensurePath("/inbox/jav")
	ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/cn")
	javLib := ms.ensurePath("/library/jav")

	// Pre-create actor directory /library/jav/三上悠亜 BEFORE the run!
	preExistingActorDir := ms.addDir(javLib, "三上悠亜", 50)
	preExistingOtherMovie := ms.addDir(preExistingActorDir, "SSIS-000", 50)
	ms.addFile(preExistingOtherMovie, "SSIS-000.mp4", 100*1024*1024, 50)

	// Nested source folder /inbox/jav/合集包/CD1/raw_disc1.mp4
	packDir := ms.addDir(javInbox, "SSIS-001 合集包", 100)
	cd1Dir := ms.addDir(packDir, "CD1", 100)
	ms.addFile(cd1Dir, "raw_disc1.mp4", 100*1024*1024, 100)

	scraperFactory := func(c config.AppConfig) (*scraper.Engine, error) {
		sc, err := scraper.New(scraper.Config{
			ProviderPriority: []string{"JAVBUS"},
			MaxSources:       1,
			FastWinGrace:     50 * time.Millisecond,
			Providers:        disabledBuiltinProviderMap("JAVBUS"),
		})
		if err != nil {
			return nil, err
		}
		sc.Register(&mockScraperProvider{
			name: "JAVBUS",
			search: func(context.Context, providers.Query) ([]metadata.SearchCandidate, error) {
				return []metadata.SearchCandidate{{ID: "SSIS-001", Number: "SSIS-001", Provider: "JAVBUS", Title: "Title1", Score: 9.0}}, nil
			},
			movie: func(context.Context, string) (*metadata.Movie, error) {
				return &metadata.Movie{ID: "SSIS-001", Number: "SSIS-001", Provider: "JAVBUS", Title: "Title1", Actors: []string{"三上悠亜"}}, nil
			},
		})
		return sc, nil
	}

	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Scraper.Enabled = true
		c.Translator.Enabled = false
		c.Jav.DirTemplate = "{actor}/{number}"
		c.Jav.FileTemplate = "{number}"
		for i := range c.Categories {
			if c.Categories[i].ID == "jav" {
				c.Categories[i].DirTemplate = "{actor}/{number}"
				c.Categories[i].FileTemplate = "{number}"
			}
		}
	})

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return time.Unix(1700005000, 0) }),
		WithOpDelayOverride(0, 0),
	)

	dry := false
	rec, err := eng.RunOnce(ctx, &dry, "manual")
	if err != nil || rec.JavCount != 1 {
		t.Fatalf("RunOnce err=%v rec=%+v", err, rec)
	}

	actions, err := database.ListRunActions(ctx, rec.ID)
	if err != nil {
		t.Fatalf("ListRunActions: %v", err)
	}
	var mkdirTargets []string
	for _, act := range actions {
		if act.ActionType == "mkdir" {
			mkdirTargets = append(mkdirTargets, act.DstID)
		}
	}
	if !slices.Equal(mkdirTargets, []string{"/library/jav/三上悠亜/SSIS-001"}) {
		t.Fatalf("expected mkdir recorded ONLY for newly created leaf dir, got %v", mkdirTargets)
	}

	rb, err := eng.RollbackRun(ctx, rec.ID)
	if err != nil || !rb.OK || rb.Failed != 0 {
		t.Fatalf("RollbackRun failed: rb=%+v err=%v", rb, err)
	}
	if !ms.exists("/inbox/jav/SSIS-001 合集包/CD1/raw_disc1.mp4") {
		t.Fatalf("expected nested file restored & renamed back to /inbox/jav/SSIS-001 合集包/CD1/raw_disc1.mp4")
	}
	if ms.exists("/library/jav/三上悠亜/SSIS-001") {
		t.Fatalf("expected newly created /library/jav/三上悠亜/SSIS-001 deleted on rollback")
	}
	if !ms.exists(preExistingActorDir) || !ms.exists(preExistingOtherMovie) {
		t.Fatalf("pre-existing actor directory and sibling movie MUST NOT be deleted on rollback")
	}
}

func TestAudit_DuplicatesSharedDirEmptyIDsAndAutoResolve(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	ms.strictMissingDirs = true
	ms.ensurePath("/inbox/cn")
	ms.ensurePath("/inbox/jav")
	ms.ensurePath("/library/cn")
	javLib := ms.ensurePath("/library/jav")
	sharedActorDir := ms.addDir(javLib, "SharedActor", 100)
	f1 := ms.addFile(sharedActorDir, "ABP-100-4K.mp4", 80*1024*1024, 100)
	f2 := ms.addFile(sharedActorDir, "ABP-100-720P.mp4", 30*1024*1024, 100)
	fOther := ms.addFile(sharedActorDir, "ABP-200.mp4", 60*1024*1024, 100)

	saveEngineTestConfig(t, database, ms, nil)

	h1 := &db.HistoryItem{
		RunID: 1, Ts: 100, MediaType: "jav", Action: "ingested", JavNumber: "ABP-100",
		OriginalName: "ABP-100-4K", TargetDir: "/library/jav/SharedActor", TargetDirID: sharedActorDir,
		PrimaryFileID: f1, KeptFiles: []string{"ABP-100-4K.mp4"}, QualityTier: "4K", FileSize: 80, Fingerprint: "jav:ABP-100",
	}
	h2 := &db.HistoryItem{
		RunID: 1, Ts: 101, MediaType: "jav", Action: "ingested", JavNumber: "ABP-100",
		OriginalName: "ABP-100-720P", TargetDir: "/library/jav/SharedActor", TargetDirID: sharedActorDir,
		PrimaryFileID: f2, KeptFiles: []string{"ABP-100-720P.mp4"}, QualityTier: "720P", FileSize: 30, Fingerprint: "jav:ABP-100",
	}
	hSibling := &db.HistoryItem{
		RunID: 1, Ts: 102, MediaType: "jav", Action: "ingested", JavNumber: "ABP-200",
		OriginalName: "ABP-200", TargetDir: "/library/jav/SharedActor", TargetDirID: sharedActorDir,
		PrimaryFileID: fOther, KeptFiles: []string{"ABP-200.mp4"}, QualityTier: "1080P", FileSize: 60, Fingerprint: "jav:ABP-200",
	}
	// Empty IDs duplicate group
	hEmpty1 := &db.HistoryItem{
		RunID: 2, Ts: 200, MediaType: "cn", Action: "ingested",
		OriginalName: "无ID影片A", TargetDir: "/library/cn/无ID影片", Fingerprint: "cn:emptyid",
	}
	hEmpty2 := &db.HistoryItem{
		RunID: 2, Ts: 201, MediaType: "cn", Action: "ingested",
		OriginalName: "无ID影片B", TargetDir: "/library/cn/无ID影片2", Fingerprint: "cn:emptyid",
	}
	for _, h := range []*db.HistoryItem{h1, h2, hSibling} {
		h.FileSize *= 1024 * 1024
		seedDuplicateHistory(t, database, ms, h)
	}
	for _, h := range []*db.HistoryItem{hEmpty1, hEmpty2} {
		if err := database.InsertHistory(ctx, h); err != nil {
			t.Fatalf("InsertHistory: %v", err)
		}
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)

	cnt, err := eng.ScanDuplicates(ctx)
	if err != nil || cnt != 2 {
		t.Fatalf("ScanDuplicates cnt=%d err=%v", cnt, err)
	}

	groups, err := eng.ListDuplicateGroups(ctx, "pending")
	if err != nil || len(groups) != 2 {
		t.Fatalf("ListDuplicateGroups len=%d err=%v", len(groups), err)
	}

	var sharedGrpID, emptyGrpID int64
	for _, g := range groups {
		switch g.Fingerprint {
		case "jav:ABP-100":
			sharedGrpID = g.ID
		case "cn:emptyid":
			emptyGrpID = g.ID
		}
	}

	// 1. Resolving shared directory deletes ONLY f2, leaving sharedActorDir, f1, and fOther intact.
	deleted, errs, err := eng.ResolveDuplicateGroup(ctx, sharedGrpID, "keep_selected", []int64{h1.ID})
	if err != nil || deleted != 1 || len(errs) != 0 {
		t.Fatalf("ResolveDuplicateGroup(shared) deleted=%d errs=%v err=%v", deleted, errs, err)
	}
	if ms.exists(f2) {
		t.Fatalf("expected duplicate file f2 deleted")
	}
	if !ms.exists(sharedActorDir) || !ms.exists(f1) || !ms.exists(fOther) {
		t.Fatalf("shared directory and sibling files MUST survive duplicate cleanup")
	}
	itemID, err := database.MediaItemIDForHistory(ctx, h1.ID, h1.StorageScope)
	if err != nil {
		t.Fatal(err)
	}
	item, err := database.GetMediaItem(ctx, itemID)
	if err != nil || item.PrimaryFileID != f1 || item.QualityTier != "4K" {
		t.Fatalf("retained item: %+v %v", item, err)
	}
	files, err := database.ListMediaFiles(ctx, itemID)
	if err != nil || len(files) != 1 || files[0].StorageFileID != f1 {
		t.Fatalf("retained files: %+v %v", files, err)
	}

	// 2. Resolving record with empty TargetDirID & PrimaryFileID must fail with error instead of fake-marking deleted_dup.
	deletedEmpty, errsEmpty, err := eng.ResolveDuplicateGroup(ctx, emptyGrpID, "keep_selected", []int64{hEmpty1.ID})
	if err != nil {
		t.Fatalf("ResolveDuplicateGroup(empty) unexpected fatal err=%v", err)
	}
	if deletedEmpty != 0 || len(errsEmpty) != 1 {
		t.Fatalf("expected 0 deleted and 1 error for empty IDs, got deleted=%d errs=%v", deletedEmpty, errsEmpty)
	}
	checkEmpty2, _ := database.GetHistory(ctx, hEmpty2.ID)
	if checkEmpty2.Action != "ingested" {
		t.Fatalf("empty-ID record must NOT be fake-marked deleted_dup, got %q", checkEmpty2.Action)
	}

	// 3. Once hEmpty2 is cleaned via deadlink cleanup (<2 active members), ScanDuplicates marks emptyGrpID resolved.
	_ = database.UpdateHistoryAction(ctx, hEmpty2.ID, "deleted_deadlink", "cleaned")
	if _, err := eng.ScanDuplicates(ctx); err != nil {
		t.Fatalf("second ScanDuplicates: %v", err)
	}
	stillPending, _ := eng.ListDuplicateGroups(ctx, "pending")
	if len(stillPending) != 0 {
		t.Fatalf("expected <2 member pending group auto-resolved, still pending: %+v", stillPending)
	}
}

func TestAudit_DryRunIsolationAndOrganizeInboxNoGhostReview(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	mixedInbox := ms.ensurePath("/inbox/mixed")
	cnInbox := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/inbox/jav")
	ms.ensurePath("/library/cn")
	ms.ensurePath("/library/jav")

	// Ambiguous item in mixed inbox + normal CN item in CN inbox
	ms.addFile(mixedInbox, "123456.mp4", 50*1024*1024, 100)
	cnFile := ms.addFile(cnInbox, "干跑测试国产片.mp4", 50*1024*1024, 100)

	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.MixedInbox = "/inbox/mixed"
		c.Engine.CrossRunBackoff = true
	})
	_ = database.SetKV(ctx, kvRiskBackoffStreak, "3")

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return time.Unix(1700010000, 0) }),
		WithOpDelayOverride(0, 0),
	)

	dry := true
	rec, err := eng.RunOnce(ctx, &dry, "manual")
	if err != nil {
		t.Fatalf("RunOnce(dry) error = %v", err)
	}
	if rec.ReviewCount != 1 || rec.CnCount != 1 {
		t.Fatalf("unexpected dry-run counts: %+v", rec)
	}

	revs, err := database.ListReviewItems(ctx, "all")
	if err != nil || len(revs) != 0 {
		t.Fatalf("dry-run RunOnce MUST NOT write to review_queue, got %d items: %+v", len(revs), revs)
	}
	streak, _, _ := database.GetKV(ctx, kvRiskBackoffStreak)
	if streak != "3" {
		t.Fatalf("dry-run RunOnce MUST NOT reset risk_backoff_streak, got %q", streak)
	}

	// OrganizeInboxItems(dryRun=true) on unprepared item must also leave 0 ghost rows in review_queue.
	orgRes, err := eng.OrganizeInboxItems(ctx, []InboxTargetItem{{
		SourceID:   cnFile,
		SourceName: "干跑测试国产片.mp4",
		InboxRef:   "/inbox/cn",
		RouteHint:  "cn",
		IsDir:      false,
		Size:       50 * 1024 * 1024,
	}}, true, false)
	if err != nil || !orgRes.OK || orgRes.Approved != 1 {
		t.Fatalf("OrganizeInboxItems(dry) failed: res=%+v err=%v", orgRes, err)
	}
	revsAfter, _ := database.ListReviewItems(ctx, "all")
	if len(revsAfter) != 0 {
		t.Fatalf("OrganizeInboxItems(dryRun=true) left %d ghost review_queue items: %+v", len(revsAfter), revsAfter)
	}
}

func TestAudit_SourceDirSafety115NestedLibraryAndNewArrivedEpisode(t *testing.T) {
	ctx := context.Background()

	// Part A: 115 mode inbox folder containing a nested reserved library directory + small junk file (NoVideo).
	{
		database := newTestDB(t)
		ms := newMockStorage(config.Backend115)
		inboxID := ms.ensurePath("/inbox/cn")
		ms.ensurePath("/inbox/jav")
		ms.ensurePath("/library/jav")
		containerDir := ms.addDir(inboxID, "嵌套容器目录", 100)
		nestedCnLib := ms.addDir(containerDir, "国产目标库", 100)
		existingMovie := ms.addFile(nestedCnLib, "库内珍藏.mp4", 80*1024*1024, 100)
		smallTxt := ms.addFile(containerDir, "promo.url", 128, 100)

		saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
			c.CnLibrary = nestedCnLib
			for i := range c.Categories {
				if c.Categories[i].ID == "cn" {
					c.Categories[i].LibraryDir = nestedCnLib
				}
			}
		})

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithNowFunc(func() time.Time { return time.Unix(1700020000, 0) }),
			WithOpDelayOverride(0, 0),
		)

		dry := false
		if _, err := eng.RunOnce(ctx, &dry, "manual"); err != nil {
			t.Fatalf("115 RunOnce err = %v", err)
		}
		if ms.exists(smallTxt) {
			t.Fatalf("expected non-reserved junk leaf promo.url cleaned")
		}
		if !ms.exists(containerDir) || !ms.exists(nestedCnLib) || !ms.exists(existingMovie) {
			t.Fatalf("115 nested library and its parent container MUST NOT be deleted!")
		}
	}

	// Part B: Newly arrived episode added into source dir AFTER ScanToWorkbench FilesJSON snapshot, plus manual approve rollback.
	{
		database := newTestDB(t)
		ms := newMockStorage(config.BackendCD2)
		ms.strictMissingDirs = true
		cnInbox := ms.ensurePath("/inbox/cn")
		ms.ensurePath("/inbox/jav")
		ms.ensurePath("/library/cn")
		ms.ensurePath("/library/jav")

		seriesDir := ms.addDir(cnInbox, "连载国产剧集", 100)
		ms.addFile(seriesDir, "第一集.mp4", 60*1024*1024, 100)

		saveEngineTestConfig(t, database, ms, nil)
		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithNowFunc(func() time.Time { return time.Unix(1700020000, 0) }),
			WithOpDelayOverride(0, 0),
		)

		_, pending, err := eng.ScanToWorkbench(ctx)
		if err != nil || len(pending) != 1 {
			t.Fatalf("ScanToWorkbench err=%v len=%d", err, len(pending))
		}

		// Simulate episode 2 finishing download AFTER FilesJSON snapshot was captured.
		ep2ID := ms.addFile(seriesDir, "第二集.mp4", 65*1024*1024, 150)

		hist, err := eng.ApproveReviewItem(ctx, pending[0].ID, false)
		if err != nil {
			t.Fatalf("ApproveReviewItem err = %v", err)
		}
		if !ms.exists(seriesDir) || !ms.exists(ep2ID) {
			t.Fatalf("source directory with newly arrived episode MUST NOT be deleted!")
		}
		if hist.RunID <= 0 {
			t.Fatalf("expected ApproveReviewItem to create a rollbackable RunRecord, got RunID=%d", hist.RunID)
		}

		rb, err := eng.RollbackRun(ctx, hist.RunID)
		if err != nil || !rb.OK || rb.Reverted == 0 {
			t.Fatalf("RollbackRun on manual ApproveReviewItem failed: rb=%+v err=%v", rb, err)
		}
		if !ms.exists("/inbox/cn/连载国产剧集/第一集.mp4") {
			t.Fatalf("expected episode 1 rolled back into /inbox/cn/连载国产剧集/第一集.mp4")
		}
	}
}

func TestAudit_ReviewStatusGuardsCD2DismissMtimeAndOrganizePolicies(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	ms.strictMissingDirs = true
	cnInbox := ms.ensurePath("/inbox/cn")
	mixedInbox := ms.ensurePath("/inbox/mixed")
	ms.ensurePath("/inbox/jav")
	ms.ensurePath("/library/cn")
	ms.ensurePath("/library/jav")

	approvedSrc := ms.addFile(cnInbox, "已批准影片.mp4", 50*1024*1024, 100)
	blockedSrc := ms.addFile(cnInbox, "[黑名单组] 测试片.mp4", 50*1024*1024, 100)
	dupSrc := ms.addFile(cnInbox, "已批准影片.mkv", 55*1024*1024, 100)
	ambigDir := ms.addDir(mixedInbox, "998877", 500)
	ambigFile := ms.addFile(ambigDir, "998877.mp4", 50*1024*1024, 500)

	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.MixedInbox = "/inbox/mixed"
		c.Words.BlockedSources = []string{"黑名单组"}
		c.Engine.BlockedSourcePolicy = config.BlockedPolicyReview
		c.Engine.DuplicateIntercept = true
	})

	nowUnix := int64(1000)
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return time.Unix(nowUnix, 0) }),
		WithOpDelayOverride(0, 0),
	)

	prep, err := eng.PrepareInboxItems(ctx, []InboxTargetItem{{
		SourceID: approvedSrc, SourceName: "已批准影片.mp4", InboxRef: "/inbox/cn", RouteHint: "cn", Size: 50 * 1024 * 1024,
	}}, false)
	if err != nil || len(prep.Items) != 1 {
		t.Fatalf("PrepareInboxItems: %v", err)
	}
	revID := prep.Items[0].ID
	if _, err := eng.ApproveReviewItem(ctx, revID, false); err != nil {
		t.Fatalf("ApproveReviewItem: %v", err)
	}

	// Approved item MUST reject DismissReviewItem, RestoreReviewItem, and DismissInboxItems!
	if err := eng.DismissReviewItem(ctx, revID); !errors.Is(err, ErrReviewAlreadyApproved) {
		t.Fatalf("DismissReviewItem on approved item err = %v, want ErrReviewAlreadyApproved", err)
	}
	if err := eng.RestoreReviewItem(ctx, revID); !errors.Is(err, ErrReviewAlreadyApproved) {
		t.Fatalf("RestoreReviewItem on approved item err = %v, want ErrReviewAlreadyApproved", err)
	}
	if _, err := eng.DismissInboxItems(ctx, []InboxTargetItem{{
		SourceID: approvedSrc, SourceName: "已批准影片.mp4", InboxRef: "/inbox/cn", RouteHint: "cn",
	}}); !errors.Is(err, ErrReviewAlreadyApproved) {
		t.Fatalf("DismissInboxItems on approved item err = %v, want ErrReviewAlreadyApproved", err)
	}

	// OrganizeInboxItems on unreviewed items MUST enforce BlockedSources & DuplicateIntercept!
	polRes, err := eng.OrganizeInboxItems(ctx, []InboxTargetItem{
		{SourceID: blockedSrc, SourceName: "[黑名单组] 测试片.mp4", InboxRef: "/inbox/cn", RouteHint: "cn", Size: 50 * 1024 * 1024},
		{SourceID: dupSrc, SourceName: "已批准影片.mkv", InboxRef: "/inbox/cn", RouteHint: "cn", Size: 55 * 1024 * 1024},
	}, false, false)
	if err != nil {
		t.Fatalf("OrganizeInboxItems(policies) err = %v", err)
	}
	if polRes.Approved != 0 || polRes.Failed != 2 {
		t.Fatalf("expected both blocked & duplicate items intercepted, got %+v", polRes)
	}

	// CD2 dismissed review item: skipped when Mtime <= UpdatedAt, re-activated when Mtime > UpdatedAt!
	if _, err := eng.DismissInboxItems(ctx, []InboxTargetItem{{
		SourceID: ambigDir, SourceName: "998877", InboxRef: "/inbox/mixed", RouteHint: "mixed", IsDir: true,
	}}); err != nil {
		t.Fatalf("DismissInboxItems(ambigDir): %v", err)
	}
	disRev, err := database.GetReviewItemBySourceKey(ctx, "cd2:mixed:"+ambigDir)
	if err != nil {
		t.Fatalf("GetReviewItemBySourceKey: %v", err)
	}

	// Mtime (500) <= UpdatedAt -> skipped on ScanToWorkbench
	scanned1, _, err := eng.ScanToWorkbench(ctx)
	if err != nil {
		t.Fatalf("ScanToWorkbench #1: %v", err)
	}
	_ = scanned1
	chk1, _ := database.GetReviewItem(ctx, disRev.ID)
	if chk1.Status != "dismissed" {
		t.Fatalf("expected dismissed item with older Mtime to remain dismissed, got %q", chk1.Status)
	}

	// Bump CD2 folder & file Mtime > disRev.UpdatedAt -> re-activated into pending!
	ms.mu.Lock()
	ms.nodes[ambigDir].mtime = disRev.UpdatedAt + 120
	ms.nodes[ambigFile].mtime = disRev.UpdatedAt + 120
	ms.mu.Unlock()

	if _, _, err := eng.ScanToWorkbench(ctx); err != nil {
		t.Fatalf("ScanToWorkbench #2: %v", err)
	}
	chk2, _ := database.GetReviewItem(ctx, disRev.ID)
	if chk2.Status != "pending" {
		t.Fatalf("expected modified CD2 path (Mtime > UpdatedAt) to re-enter pending, got %q", chk2.Status)
	}
}

func TestAudit_TelegramReviewPromptAndCoverBeforeNFO(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	ms := newMockOfflineUploadStorage(config.BackendCD2)
	ms.strictMissingDirs = true
	cnInbox := ms.ensurePath("/inbox/cn")
	mixedInbox := ms.ensurePath("/inbox/mixed")
	ms.ensurePath("/inbox/jav")
	ms.ensurePath("/library/cn")
	ms.ensurePath("/library/jav")

	// 1. CN folder with bundled cover image + NFO enabled in cloud mode
	cnDir := ms.addDir(cnInbox, "带封面国产大片", 100)
	ms.addFile(cnDir, "带封面国产大片.mp4", 60*1024*1024, 100)
	ms.addFile(cnDir, "cover.jpg", 80*1024, 100)

	// 2. Ambiguous item in mixed inbox to trigger newly pending ReviewItem -> Telegram prompt
	ms.addFile(mixedInbox, "776655.mp4", 60*1024*1024, 100)

	var (
		tgMu       sync.Mutex
		tgPayloads []string
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			tgMu.Lock()
			tgPayloads = append(tgPayloads, string(body))
			tgMu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	t.Cleanup(tgSrv.Close)

	saveEngineTestConfig(t, database, ms.mockStorage, func(c *config.AppConfig) {
		c.MixedInbox = "/inbox/mixed"
		c.Cover.Enabled = true
		c.Cover.GenerateNfo = true
		c.Cover.PreferBundledImage = true
		c.Cover.GenerateFanart = true
		c.Cover.Mode = config.CoverModeCloud
		c.Notify.Enabled = true
		c.Notify.NotifyOnSuccess = false
		c.Notify.TelegramEnabled = true
		c.Notify.TelegramBotToken = "test-bot-token"
		c.Notify.TelegramChatID = "12345"
		c.Notify.TelegramBaseURL = tgSrv.URL
	})

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return time.Unix(1700030000, 0) }),
		WithOpDelayOverride(0, 0),
	)

	dry := false
	rec, err := eng.RunOnce(ctx, &dry, "manual")
	if err != nil {
		t.Fatalf("RunOnce err = %v", err)
	}
	if rec.CnCount != 1 || rec.ReviewCount != 1 {
		t.Fatalf("unexpected counts: %+v", rec)
	}
	// Wait for async Telegram prompt goroutine via Stop().
	eng.Stop()

	// Verify cover delivered BEFORE movie.nfo, movie.nfo contains <poster>poster.jpg</poster>, and KeptFiles includes poster.jpg & fanart.jpg.
	ms.offlineMu.Lock()
	order := append([]string(nil), ms.uploadOrder...)
	nfoRaw := string(ms.uploaded["/library/cn/带封面国产大片/movie.nfo"])
	ms.offlineMu.Unlock()

	if !slices.Equal(order, []string{"poster.jpg", "fanart.jpg", "movie.nfo"}) {
		t.Fatalf("expected upload order [poster.jpg fanart.jpg movie.nfo], got %v", order)
	}
	if !strings.Contains(nfoRaw, "<thumb>poster.jpg</thumb>") || !strings.Contains(nfoRaw, "<thumb>fanart.jpg</thumb>") {
		t.Fatalf("expected movie.nfo to reflect delivered poster.jpg & fanart.jpg, got:\n%s", nfoRaw)
	}

	hists, err := database.ListAllHistoryForExport(ctx, db.HistoryFilter{MediaType: "cn", Action: "ingested"})
	if err != nil || len(hists) != 1 {
		t.Fatalf("ListAllHistoryForExport: len=%d err=%v", len(hists), err)
	}
	for _, wantSidecar := range []string{"poster.jpg", "fanart.jpg", "movie.nfo"} {
		if !slices.Contains(hists[0].KeptFiles, wantSidecar) {
			t.Fatalf("expected %s in KeptFiles, got %v", wantSidecar, hists[0].KeptFiles)
		}
	}

	tgMu.Lock()
	sentCount := len(tgPayloads)
	firstPayload := ""
	if sentCount > 0 {
		firstPayload = tgPayloads[0]
	}
	tgMu.Unlock()

	if sentCount != 1 || !strings.Contains(firstPayload, "kk:approve:") {
		t.Fatalf("expected 1 Telegram interactive review prompt with kk:approve callback, got count=%d payload=%s", sentCount, firstPayload)
	}
}

func TestAudit_OfflineAutoOrganizeAndSkipActiveOfflineTask(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	ms := newMockOfflineUploadStorage(config.BackendCD2)
	ms.strictMissingDirs = true
	cnInbox := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/inbox/jav")
	ms.ensurePath("/library/cn")
	ms.ensurePath("/library/jav")

	now := time.Unix(1700040000, 0)
	// Recent Mtime (within 10-min SettleMinutes!) for both tasks
	doneFile := ms.addFile(cnInbox, "秒传完成国产片.mp4", 60*1024*1024, now.Unix()-5)
	halfDir := ms.addDir(cnInbox, "正在下载多文件包", now.Unix()-5)
	halfFile := ms.addFile(halfDir, "part1.mp4", 60*1024*1024, now.Unix()-5)

	const doneHash = "0123456789abcdef0123456789abcdef01234567"
	const activeHash = "fedcba9876543210fedcba9876543210fedcba98"

	ms.setOfflineTasks([]storage.OfflineTask{
		{
			InfoHash:   doneHash,
			Name:       "秒传完成国产片.mp4",
			SavePath:   "/inbox/cn",
			StatusText: storage.OfflineStatusDone,
			Percent:    100,
		},
		{
			InfoHash:   activeHash,
			Name:       "正在下载多文件包",
			SavePath:   "/inbox/cn",
			StatusText: storage.OfflineStatusRunning,
			Percent:    45,
		},
	})

	saveEngineTestConfig(t, database, ms.mockStorage, func(c *config.AppConfig) {
		c.Engine.DryRun = false
		c.Engine.AutoOrganizeOffline = true
		c.Engine.SettleMinutes = 10
	})

	trackedJSON, _ := json.Marshal([]string{strings.ToUpper(doneHash)})
	if err := database.SetKV(ctx, KVOfflineTrackedHashes, string(trackedJSON)); err != nil {
		t.Fatalf("SetKV tracked: %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	eng.maybeTriggerOfflineAutoOrganize(ctx)
	for range 200 {
		if !eng.IsRunning() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	eng.Stop()

	if ms.exists(doneFile) {
		t.Fatalf("expected done offline task file organized out of inbox even within SettleMinutes")
	}
	if !ms.exists(halfDir) || !ms.exists(halfFile) {
		t.Fatalf("active running offline task folder MUST be skipped and left untouched")
	}

	organizedHashes := eng.readKVHashList(ctx, KVOfflineOrganizedHashes)
	if !slices.Contains(organizedHashes, doneHash) {
		t.Fatalf("expected doneHash persisted in %s, got %v", KVOfflineOrganizedHashes, organizedHashes)
	}

	runsBefore, _ := database.ListRuns(ctx, 10)
	if len(runsBefore) != 1 || runsBefore[0].Trigger != "offline_auto" {
		t.Fatalf("expected 1 offline_auto run, got %+v", runsBefore)
	}

	// Simulate restart: new Engine instance with same DB must NOT re-trigger already-organized hash
	// and must make 0 ListOfflineTasks calls.
	_ = database.SetKV(ctx, KVOfflineTrackedHashes, string(trackedJSON))
	ms.resetListOfflineCount()
	eng2 := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	eng2.maybeTriggerOfflineAutoOrganize(ctx)
	eng2.Stop()

	runsAfter, _ := database.ListRuns(ctx, 10)
	if len(runsAfter) != 1 {
		t.Fatalf("already organized hash MUST NOT re-trigger across restarts, got %d runs", len(runsAfter))
	}
	if got := ms.listOfflineCount(); got != 0 {
		t.Fatalf("expected 0 ListOfflineTasks calls for already-organized hash, got %d", got)
	}
}

func TestAudit_ZeroOfflinePollLeakOnIdleWatchAndRegularRunOnce(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	ms := newMockOfflineUploadStorage(config.BackendCD2)
	ms.strictMissingDirs = true
	cnInbox := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/inbox/jav")
	ms.ensurePath("/library/cn")
	ms.ensurePath("/library/jav")

	now := time.Unix(1700045000, 0)
	ms.addFile(cnInbox, "常规整理国产片.mp4", 60*1024*1024, now.Unix()-3600)

	ms.setOfflineTasks([]storage.OfflineTask{
		{
			InfoHash:   "1111111111111111111111111111111111111111",
			Name:       "常规整理国产片.mp4",
			SavePath:   "/inbox/cn",
			StatusText: storage.OfflineStatusRunning,
			Percent:    30,
		},
	})

	saveEngineTestConfig(t, database, ms.mockStorage, func(c *config.AppConfig) {
		c.Engine.DryRun = false
		c.Engine.AutoOrganizeOffline = true
		c.Engine.SettleMinutes = 10
	})

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// 1. No tracked or active offline hashes -> maybeTriggerOfflineAutoOrganize makes 0 ListOfflineTasks calls.
	eng.maybeTriggerOfflineAutoOrganize(ctx)
	if got := ms.listOfflineCount(); got != 0 {
		t.Fatalf("expected 0 ListOfflineTasks calls in maybeTriggerOfflineAutoOrganize without tracked hashes, got %d", got)
	}

	// 2. Regular RunOnce ("manual" and "auto") with AutoOrganizeOffline=true but no tracked/active hashes
	// must skip loadOfflineTaskSnapshot (0 ListOfflineTasks calls).
	dry := true
	if _, err := eng.RunOnce(ctx, &dry, "manual"); err != nil {
		t.Fatalf("RunOnce(manual) err = %v", err)
	}
	if _, err := eng.RunOnce(ctx, &dry, "auto"); err != nil {
		t.Fatalf("RunOnce(auto) err = %v", err)
	}
	if got := ms.listOfflineCount(); got != 0 {
		t.Fatalf("expected 0 ListOfflineTasks calls in regular RunOnce(manual/auto), got %d", got)
	}

	// 3. Once a tracked hash exists, RunOnce(manual) queries ListOfflineTasks and skips the active download.
	trackedJSON, _ := json.Marshal([]string{"1111111111111111111111111111111111111111"})
	if err := database.SetKV(ctx, KVOfflineTrackedHashes, string(trackedJSON)); err != nil {
		t.Fatalf("SetKV tracked: %v", err)
	}
	rec, err := eng.RunOnce(ctx, &dry, "manual")
	if err != nil {
		t.Fatalf("RunOnce(manual with tracked) err = %v", err)
	}
	if got := ms.listOfflineCount(); got != 1 {
		t.Fatalf("expected 1 ListOfflineTasks call when tracked hash exists, got %d", got)
	}
	if rec.SkippedCount != 1 {
		t.Fatalf("expected active offline task skipped, got rec=%+v", rec)
	}
}

func TestAudit_LifecycleSchedulerDeadlineMaintenanceGuardsAndMultiCategoryStats(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	ms.strictMissingDirs = true
	ms.ensurePath("/inbox/cn")
	ms.ensurePath("/inbox/jav")
	ms.ensurePath("/library/cn")
	ms.ensurePath("/library/jav")
	krInbox := ms.ensurePath("/inbox/kr")
	ms.ensurePath("/library/kr")
	ms.addFile(krInbox, "韩流测试直播片.mp4", 60*1024*1024, 100)

	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Engine.SchedulerEnabled = true
		c.Engine.PollSeconds = 600
		c.Categories = append(c.EffectiveCategories(), config.CategoryConfig{
			ID:         "kr",
			Name:       "韩区",
			Enabled:    true,
			Pipeline:   config.PipelineClean,
			InboxDir:   "/inbox/kr",
			LibraryDir: "/library/kr",
		})
	})

	var nowMu sync.Mutex
	curNow := time.Unix(1700050000, 0)
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			return curNow
		}),
		WithOpDelayOverride(0, 0),
	)

	// 1. Scheduler deadline preservation on unrelated NotifyConfigChanged
	eng.Start(ctx)
	var firstNext int64
	for range 50 {
		if st := eng.Status(); st.NextRunAt != nil {
			firstNext = *st.NextRunAt
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if firstNext == 0 {
		eng.Stop()
		t.Fatalf("expected NextRunAt populated when scheduler starts")
	}

	nowMu.Lock()
	curNow = curNow.Add(120 * time.Second)
	nowMu.Unlock()

	eng.NotifyConfigChanged()
	time.Sleep(20 * time.Millisecond)
	stAfter := eng.Status()
	if stAfter.NextRunAt == nil || *stAfter.NextRunAt != firstNext {
		eng.Stop()
		t.Fatalf("unrelated NotifyConfigChanged MUST NOT reset scheduler deadline: want %d, got %v", firstNext, stAfter.NextRunAt)
	}
	eng.Stop()

	// 2. Maintenance lock guards all 6 exclusive operations while runMu is held
	eng.runMu.Lock()
	if _, _, err := eng.ScanToWorkbench(ctx); !errors.Is(err, ErrMaintenanceBusy) {
		t.Errorf("ScanToWorkbench expected ErrMaintenanceBusy, got %v", err)
	}
	if _, err := eng.PrepareInboxItems(ctx, []InboxTargetItem{{SourceID: "/inbox/cn/x.mp4", SourceName: "x.mp4"}}, false); !errors.Is(err, ErrMaintenanceBusy) {
		t.Errorf("PrepareInboxItems expected ErrMaintenanceBusy, got %v", err)
	}
	if _, err := eng.ScanDuplicates(ctx); !errors.Is(err, ErrMaintenanceBusy) {
		t.Errorf("ScanDuplicates expected ErrMaintenanceBusy, got %v", err)
	}
	if err := eng.CleanDeadLink(ctx, 1); !errors.Is(err, ErrMaintenanceBusy) {
		t.Errorf("CleanDeadLink expected ErrMaintenanceBusy, got %v", err)
	}
	if _, err := eng.RecaptureHistoryCover(ctx, 1, nil); !errors.Is(err, ErrMaintenanceBusy) {
		t.Errorf("RecaptureHistoryCover expected ErrMaintenanceBusy, got %v", err)
	}
	if _, err := eng.UploadHistoryCover(ctx, 1, []byte("x")); !errors.Is(err, ErrMaintenanceBusy) {
		t.Errorf("UploadHistoryCover expected ErrMaintenanceBusy, got %v", err)
	}
	eng.runMu.Unlock()

	// 3. Multi-category run counters: kr increments IngestedCount & CategoryCounts["kr"], NOT CnCount or JavCount!
	dry := false
	rec, err := eng.RunOnce(ctx, &dry, "manual")
	if err != nil {
		t.Fatalf("RunOnce(kr) err = %v", err)
	}
	if rec.IngestedCount != 1 || rec.CategoryCounts["kr"] != 1 || rec.CnCount != 0 || rec.JavCount != 0 {
		t.Fatalf("expected kr counted in IngestedCount=1 & CategoryCounts[kr]=1 without polluting CnCount/JavCount, got %+v", rec)
	}
	storedRun, err := database.GetRun(ctx, rec.ID)
	if err != nil || storedRun.IngestedCount != 1 || storedRun.CategoryCounts["kr"] != 1 {
		t.Fatalf("expected persisted RunRecord to preserve IngestedCount & CategoryCounts, got %+v err=%v", storedRun, err)
	}
}

func TestAudit_DeepNestedFolderDoesNotBlockSubsequentItems(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	ms.strictMissingDirs = true
	cnInbox := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/inbox/jav")
	ms.ensurePath("/library/cn")
	ms.ensurePath("/library/jav")

	// 7-level nested folder sorting BEFORE normal item ("00_超深嵌套包" < "01_正常后续国产片")
	deepRoot := ms.addDir(cnInbox, "00_超深嵌套包", 100)
	cur := deepRoot
	for _, seg := range []string{"d1", "d2", "d3", "d4", "d5", "d6", "d7"} {
		cur = ms.addDir(cur, seg, 100)
	}
	ms.addFile(cur, "deep.mp4", 60*1024*1024, 100)

	normalDir := ms.addDir(cnInbox, "正常后续国产片", 100)
	ms.addFile(normalDir, "正常后续国产片.mp4", 60*1024*1024, 100)

	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Engine.DryRun = false
	})

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return time.Unix(1700060000, 0) }),
		WithOpDelayOverride(0, 0),
	)

	// 1. ScanToWorkbench must NOT abort on 00_超深嵌套包; both items are surfaced in pending review queue.
	scanned, pending, err := eng.ScanToWorkbench(ctx)
	if err != nil {
		t.Fatalf("ScanToWorkbench should not abort on >6 depth folder, got err=%v", err)
	}
	if scanned != 2 || len(pending) != 2 {
		t.Fatalf("expected scanned=2 pending=2, got scanned=%d pending=%+v", scanned, pending)
	}
	deepRev, err := database.GetReviewItemBySourceKey(ctx, "cd2:cn:"+deepRoot)
	if err != nil {
		t.Fatalf("GetReviewItemBySourceKey(deepRoot): %v", err)
	}
	if deepRev.FilesJSON != "[]" || !strings.Contains(deepRev.Reason, "最大深度") {
		t.Fatalf("expected deep folder FilesJSON='[]' and depth reason, got FilesJSON=%q Reason=%q", deepRev.FilesJSON, deepRev.Reason)
	}

	// 2. RunOnce must hold 00_超深嵌套包 in review_queue AND still organize 01_正常后续国产片!
	dry := false
	rec, err := eng.RunOnce(ctx, &dry, "manual")
	if err != nil {
		t.Fatalf("RunOnce should continue past >6 depth folder, got err=%v", err)
	}
	if rec.Status != "completed" || rec.ReviewCount != 1 || rec.CnCount != 1 {
		t.Fatalf("expected Status=completed ReviewCount=1 CnCount=1, got %+v", rec)
	}
	if !ms.exists(deepRoot) {
		t.Fatalf("deep folder held in review must remain untouched in inbox")
	}
	if !ms.exists("/library/cn/正常后续国产片/正常后续国产片.mp4") {
		t.Fatalf("subsequent normal item must be organized to /library/cn/正常后续国产片/正常后续国产片.mp4")
	}
}

func TestAudit_FatalStopRunOnCloudCoverOrNFOUploadPersistsHistoryAndHalts(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	ms := newMockOfflineUploadStorage(config.BackendCD2)
	ms.strictMissingDirs = true
	cnInbox := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/inbox/jav")
	ms.ensurePath("/library/cn")
	ms.ensurePath("/library/jav")

	d1 := ms.addDir(cnInbox, "01_首部封面风控片", 100)
	ms.addFile(d1, "首部封面风控片.mp4", 60*1024*1024, 100)
	ms.addFile(d1, "cover.jpg", 80*1024, 100)

	d2 := ms.addDir(cnInbox, "02_次部待中止片", 100)
	d2Vid := ms.addFile(d2, "次部待中止片.mp4", 60*1024*1024, 100)

	ms.uploadErrByFile = map[string]error{
		"poster.jpg": &storage.StopRunError{Message: "cloud upload rate-limited on poster.jpg"},
	}

	saveEngineTestConfig(t, database, ms.mockStorage, func(c *config.AppConfig) {
		c.Engine.DryRun = false
		c.Engine.CrossRunBackoff = true
		c.Cover.Enabled = true
		c.Cover.GenerateNfo = true
		c.Cover.PreferBundledImage = true
		c.Cover.GenerateFanart = true
		c.Cover.Mode = config.CoverModeCloud
	})

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return time.Unix(1700070000, 0) }),
		WithOpDelayOverride(0, 0),
	)

	dry := false
	rec, runErr := eng.RunOnce(ctx, &dry, "manual")
	if runErr == nil || !isStopRunError(runErr) {
		t.Fatalf("expected StopRunError from cloud poster upload, got %v", runErr)
	}
	if rec.Status != "failed" || rec.IngestedCount != 1 || rec.CnCount != 1 {
		t.Fatalf("expected failed run with IngestedCount=1 for already-moved item, got %+v", rec)
	}

	// Remaining NFO/fanart uploads and second inbox item MUST be skipped!
	ms.offlineMu.Lock()
	uploadedCount := len(ms.uploadOrder)
	ms.offlineMu.Unlock()
	if uploadedCount != 0 {
		t.Fatalf("expected fanart.jpg & movie.nfo skipped after poster.jpg StopRunError, got uploadOrder=%v", ms.uploadOrder)
	}
	if !ms.exists(d2) || !ms.exists(d2Vid) {
		t.Fatalf("second item MUST remain untouched after StopRunError halt")
	}

	// Already-moved first item MUST have its HistoryItem & RunActions persisted, and risk backoff incremented!
	hists, err := database.ListAllHistoryForExport(ctx, db.HistoryFilter{MediaType: "cn", Action: "ingested"})
	if err != nil || len(hists) != 1 {
		t.Fatalf("expected 1 persisted ingested history row for already-moved video, got len=%d err=%v", len(hists), err)
	}
	actions, err := database.ListRunActions(ctx, rec.ID)
	if err != nil || len(actions) == 0 || actions[0].HistoryID != hists[0].ID {
		t.Fatalf("expected run_actions persisted with HistoryID=%d, got %+v err=%v", hists[0].ID, actions, err)
	}
	streak, _, _ := database.GetKV(ctx, kvRiskBackoffStreak)
	if streak != "1" {
		t.Fatalf("expected risk_backoff_streak incremented to 1, got %q", streak)
	}
}
