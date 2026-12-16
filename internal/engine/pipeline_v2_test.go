package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

func newMockTPDBServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/scenes", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer tpdb-key" {
			http.Error(w, `{"message":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{
					"id":    "scene-1",
					"title": "Sunny Pool Party",
					"date":  "2024-05-01",
					"site":  map[string]any{"id": 10, "name": "Brazzers"},
					"performers": []map[string]any{
						{"name": "Jane Doe"},
					},
				},
				{
					"id":    "scene-2",
					"title": "Midnight Rooftop",
					"date":  "2024-06-15",
					"site":  map[string]any{"id": 11, "name": "Vixen"},
					"performers": []map[string]any{
						{"name": "Alex Smith"},
					},
				},
			},
		})
	})
	mux.HandleFunc("/scenes/scene-1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"id":    "scene-1",
				"title": "Sunny Pool Party",
				"date":  "2024-05-01",
				"site":  map[string]any{"id": 10, "name": "Brazzers"},
				"performers": []map[string]any{
					{"name": "Jane Doe"},
				},
			},
		})
	})
	mux.HandleFunc("/scenes/scene-2", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"id":    "scene-2",
				"title": "Midnight Rooftop",
				"date":  "2024-06-15",
				"site":  map[string]any{"id": 11, "name": "Vixen"},
				"performers": []map[string]any{
					{"name": "Alex Smith"},
				},
			},
		})
	})
	return httptest.NewServer(mux)
}

func presetByID(t *testing.T, id string) config.CategoryConfig {
	t.Helper()
	for _, cat := range config.CategoryPresets() {
		if cat.ID == id {
			return cat
		}
	}
	t.Fatalf("missing preset category %q", id)
	return config.CategoryConfig{}
}

func TestRunOnceWesternTPDBLiveAndRescrapeApprove(t *testing.T) {
	now := time.Unix(1733630000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	tpdbSrv := newMockTPDBServer(t)
	defer tpdbSrv.Close()

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	mixedInbox := ms.ensurePath("/dl")
	ms.ensurePath("/media/jav")
	ms.ensurePath("/media/cn")
	ms.ensurePath("/media/western")

	ms.addFile(mixedInbox, "Brazzers - Sunny Pool Party.mp4", 400*1024*1024, settledMtime)

	western := presetByID(t, "western")
	western.LibraryDir = "/media/western"

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/dl"
	cfg.JavLibrary = "/media/jav"
	cfg.CnLibrary = "/media/cn"
	cfg.Categories = append(config.DefaultCategories(), western)
	cfg.Scraper.Enabled = false
	cfg.TPDB = config.TPDBConfig{
		Enabled:    true,
		BaseURL:    tpdbSrv.URL,
		APIKey:     "tpdb-key",
		TimeoutSec: 10,
	}
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.SettleMinutes = 0
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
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
	if rec.EntriesTotal != 1 || rec.ReviewCount != 0 {
		t.Fatalf("unexpected run summary: %+v", rec)
	}

	wantDir := "/media/western/Brazzers/2024-05-01 Sunny Pool Party"
	files := testNames(ms.listChildrenByPath(wantDir))
	wantFiles := []string{"Brazzers - 2024-05-01 - Sunny Pool Party.mp4"}
	if !slices.Equal(files, wantFiles) {
		t.Fatalf("western target files = %v, want %v", files, wantFiles)
	}

	hist, _, err := database.QueryHistory(context.Background(), db.HistoryFilter{MediaType: "western", Action: "ingested"})
	if err != nil || len(hist) != 1 {
		t.Fatalf("expected 1 western history row, got len=%d err=%v", len(hist), err)
	}
	if hist[0].JavProvider != "TPDB" || hist[0].JavTitle != "Sunny Pool Party" || strings.Contains(hist[0].TargetDir, "未知女优") {
		t.Fatalf("unexpected western history metadata: %+v", hist[0])
	}

	// Verify RescrapeReviewItemWithOptions switches TPDB scene candidate and ApproveReviewItem moves it cleanly.
	ms.addFile(mixedInbox, "Vixen.24.06.15.Scene.mp4", 350*1024*1024, settledMtime)
	listed, err := eng.ListInboxEntries(context.Background(), "mixed")
	if err != nil || len(listed.Items) != 1 {
		t.Fatalf("ListInboxEntries unexpected: %+v err=%v", listed, err)
	}
	prep, err := eng.PrepareInboxItems(context.Background(), []InboxTargetItem{
		{
			SourceID:   listed.Items[0].SourceID,
			SourceName: listed.Items[0].SourceName,
			InboxRef:   "/dl",
			RouteHint:  "mixed",
		},
	}, true)
	if err != nil || len(prep.Items) != 1 {
		t.Fatalf("PrepareInboxItems error = %v res = %+v", err, prep)
	}

	rescraped, err := eng.RescrapeReviewItemWithOptions(context.Background(), prep.Items[0].ID, "", "western", "TPDB", "scene-2", "")
	if err != nil {
		t.Fatalf("RescrapeReviewItemWithOptions(TPDB) error = %v", err)
	}
	wantPreview := "/media/western/Vixen/2024-06-15 Midnight Rooftop"
	if rescraped.PreviewTargetDir != wantPreview {
		t.Fatalf("rescraped PreviewTargetDir = %q, want %q", rescraped.PreviewTargetDir, wantPreview)
	}

	approvedHist, err := eng.ApproveReviewItem(context.Background(), prep.Items[0].ID, false)
	if err != nil {
		t.Fatalf("ApproveReviewItem(western) error = %v", err)
	}
	if approvedHist.MediaType != "western" || approvedHist.TargetDir != wantPreview {
		t.Fatalf("unexpected approved western history: %+v", approvedHist)
	}
}

func TestWesternTPDBUnconfiguredCleanFallback(t *testing.T) {
	now := time.Unix(1733630000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	mixedInbox := ms.ensurePath("/dl")
	ms.ensurePath("/media/western")
	ms.addFile(mixedInbox, "Brazzers - Beach Fun 1080p.mp4", 300*1024*1024, settledMtime)

	western := presetByID(t, "western")
	western.LibraryDir = "/media/western"

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/dl"
	cfg.Categories = append(config.DefaultCategories(), western)
	cfg.TPDB.Enabled = false
	cfg.TPDB.APIKey = ""
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.SettleMinutes = 0
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// ScanToWorkbench should compute clean preview with TPDB fallback notice.
	scanned, pending, err := eng.ScanToWorkbench(context.Background())
	if err != nil || scanned != 1 || len(pending) != 1 {
		t.Fatalf("ScanToWorkbench = (%d, %d, %v)", scanned, len(pending), err)
	}
	if pending[0].DetectedType != "western" || pending[0].Reason != "TPDB 未配置，已按清洗模式处理" || pending[0].PreviewTargetDir == "" {
		t.Fatalf("unexpected western fallback pending row: %+v", pending[0])
	}

	// RunOnce smoothly ingests via clean fallback without entering review.
	rec, err := eng.RunOnce(context.Background(), nil, "manual")
	if err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if rec.ReviewCount != 0 {
		t.Fatalf("expected unconfigured TPDB to ingest smoothly without review, got %+v", rec)
	}
	hist, _, err := database.QueryHistory(context.Background(), db.HistoryFilter{MediaType: "western", Action: "ingested"})
	if err != nil || len(hist) != 1 {
		t.Fatalf("expected 1 western history row after fallback ingest, got %d err=%v", len(hist), err)
	}
}

func TestKoreanAnimeCleanAndCoverTogglePolicy(t *testing.T) {
	now := time.Unix(1733630000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	mixedInbox := ms.ensurePath("/dl")
	ms.ensurePath("/media/jav")
	ms.ensurePath("/media/kr")
	ms.ensurePath("/media/anime")

	krDir := ms.addDir(mixedInbox, "[AfreecaTV] 김지현 1080p", settledMtime)
	ms.addFile(krDir, "main.mp4", 300*1024*1024, settledMtime)
	krPoster := ms.addFile(krDir, "poster.jpg", 90*1024, settledMtime)
	ms.setBlob(krPoster, makeEngineTestJPEG(t, 800, 600))

	animeDir := ms.addDir(mixedInbox, "[BunnyWalker] Episode 01", settledMtime)
	ms.addFile(animeDir, "ep01.mp4", 300*1024*1024, settledMtime)
	animePoster := ms.addFile(animeDir, "poster.jpg", 90*1024, settledMtime)
	ms.setBlob(animePoster, makeEngineTestJPEG(t, 800, 600))

	kr := presetByID(t, "kr")
	kr.LibraryDir = "/media/kr"

	anime := presetByID(t, "anime")
	anime.LibraryDir = "/media/anime"
	coverFalse := false
	anime.CoverEnabled = &coverFalse

	strmRoot := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/dl"
	cfg.JavLibrary = "/media/jav"
	cfg.Categories = append(config.DefaultCategories(), kr, anime)
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.SettleMinutes = 0
	cfg.Cover = config.CoverConfig{
		Enabled:            true,
		Mode:               config.CoverModeLocalStrm,
		LocalStrmRoot:      strmRoot,
		PreferBundledImage: true,
		CaptureEnabled:     false,
		CapturePercents:    []int{15, 30, 50},
	}
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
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
	if rec.EntriesTotal != 2 {
		t.Fatalf("expected 2 processed entries, got %+v", rec)
	}

	krHist, _, err := database.QueryHistory(context.Background(), db.HistoryFilter{MediaType: "kr", Action: "ingested"})
	if err != nil || len(krHist) != 1 || krHist[0].CoverSource != "bundled" {
		t.Fatalf("expected kr bundled cover, got %+v err=%v", krHist, err)
	}
	relKR := deriveCategoryRelDir(&krHist[0], cfg)
	if _, err := os.Stat(filepath.Join(strmRoot, filepath.FromSlash(relKR), "poster.jpg")); err != nil {
		t.Fatalf("expected local kr poster.jpg: %v", err)
	}

	animeHist, _, err := database.QueryHistory(context.Background(), db.HistoryFilter{MediaType: "anime", Action: "ingested"})
	if err != nil || len(animeHist) != 1 || animeHist[0].CoverSource != "" {
		t.Fatalf("expected anime cover disabled via CoverEnabled=false, got %+v err=%v", animeHist, err)
	}

	// UploadHistoryCover works on clean categories (kr / anime) and rejects scrape categories.
	uploaded, err := eng.UploadHistoryCover(context.Background(), animeHist[0].ID, makeEngineTestJPEG(t, 640, 480))
	if err != nil || uploaded.CoverSource != "manual" {
		t.Fatalf("expected UploadHistoryCover to succeed on anime, got %+v err=%v", uploaded, err)
	}

	javHist := &db.HistoryItem{RunID: 1, Ts: now.Unix(), MediaType: "jav", Action: "ingested", OriginalName: "SSIS-001.mp4", TargetDir: "/media/jav/SSIS-001"}
	if err := database.InsertHistory(context.Background(), javHist); err != nil {
		t.Fatalf("InsertHistory(jav) error = %v", err)
	}
	if _, err := eng.UploadHistoryCover(context.Background(), javHist.ID, makeEngineTestJPEG(t, 640, 480)); err == nil {
		t.Fatalf("expected UploadHistoryCover on jav scrape category to be rejected")
	}
}

func TestArchivePipelineAndOptionalCover(t *testing.T) {
	now := time.Unix(1733630000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	archiveInbox := ms.ensurePath("/dl/rawpack")
	ms.ensurePath("/media/rawpack")

	packDir := ms.addDir(archiveInbox, "[98T.la][最新地址] Raw Clip Pack", settledMtime)
	ms.addFile(packDir, "01 - Bonus Scene.mp4", 200*1024*1024, settledMtime)
	ms.addFile(packDir, "02 - Extra Clip [独家发布].mp4", 180*1024*1024, settledMtime)
	ms.addFile(packDir, "01 - Bonus Scene.zh.srt", 1024, settledMtime)
	ms.addFile(packDir, "readme.txt", 128, settledMtime)
	ms.addFile(packDir, "promo.url", 64, settledMtime)
	ms.addFile(packDir, "index.html", 256, settledMtime)
	imgID := ms.addFile(packDir, "poster.jpg", 80*1024, settledMtime)
	ms.setBlob(imgID, makeEngineTestJPEG(t, 800, 600))

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.Categories = append(config.DefaultCategories(), config.CategoryConfig{
		ID:         "rawpack",
		Name:       "原始归档",
		Enabled:    true,
		Pipeline:   config.PipelineArchive,
		Scraper:    config.ScraperNone,
		InboxDir:   "/dl/rawpack",
		LibraryDir: "/media/rawpack",
	})
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.SettleMinutes = 0
	cfg.Cover.Enabled = true
	cfg.Cover.Mode = config.CoverModeLocalStrm
	cfg.Cover.LocalStrmRoot = t.TempDir()
	cfg.Cover.PreferBundledImage = true
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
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
	if rec.EntriesTotal != 1 || rec.DeletedCount < 2 {
		t.Fatalf("unexpected archive run summary: %+v", rec)
	}
	if !ms.exists("/dl/rawpack/[98T.la][最新地址] Raw Clip Pack/readme.txt") || !ms.exists("/dl/rawpack/[98T.la][最新地址] Raw Clip Pack/poster.jpg") {
		t.Fatalf("expected readme.txt and poster.jpg preserved when ProtectUnknownFiles=true")
	}

	wantDir := "/media/rawpack/Raw Clip Pack"
	files := testNames(ms.listChildrenByPath(wantDir))
	wantFiles := []string{"01 - Bonus Scene.mp4", "01 - Bonus Scene.zh.srt", "02 - Extra Clip.mp4"}
	if !slices.Equal(files, wantFiles) {
		t.Fatalf("archive files = %v, want %v", files, wantFiles)
	}

	hist, _, err := database.QueryHistory(context.Background(), db.HistoryFilter{MediaType: "rawpack", Action: "ingested"})
	if err != nil || len(hist) != 1 {
		t.Fatalf("expected 1 archive history row, got %d err=%v", len(hist), err)
	}
	if hist[0].CoverSource != "" {
		t.Fatalf("expected archive cover skipped by default when CoverEnabled==nil, got %q", hist[0].CoverSource)
	}
}

func TestMixedInboxAmbiguousHeldForReviewAndManualAssign(t *testing.T) {
	now := time.Unix(1733630000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	mixedInbox := ms.ensurePath("/dl")
	ms.ensurePath("/media/jav")
	ms.ensurePath("/media/cn")

	rawFile := ms.addFile(mixedInbox, "123456.mp4", 300*1024*1024, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/dl"
	cfg.JavLibrary = "/media/jav"
	cfg.CnLibrary = "/media/cn"
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.SettleMinutes = 0
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// RunOnce must hold ambiguous file for review instead of guessing CN.
	rec, err := eng.RunOnce(context.Background(), nil, "manual")
	if err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if rec.ReviewCount != 1 || rec.CnCount != 0 || rec.JavCount != 0 {
		t.Fatalf("expected ReviewCount=1, got %+v", rec)
	}
	if !ms.exists(rawFile) {
		t.Fatalf("expected ambiguous file %s to remain untouched in inbox", rawFile)
	}

	pending, err := database.ListReviewItems(context.Background(), "pending")
	if err != nil || len(pending) != 1 {
		t.Fatalf("expected 1 pending review row, got %d err=%v", len(pending), err)
	}
	rev := pending[0]
	if rev.DetectedType != "" || rev.ManualType != "" || !strings.Contains(rev.Reason, "混合收件箱未能自动识别分类") {
		t.Fatalf("unexpected ambiguous review item: %+v", rev)
	}

	// Approving before assigning a category must fail.
	if _, err := eng.ApproveReviewItem(context.Background(), rev.ID, false); err == nil {
		t.Fatalf("expected ApproveReviewItem without category to fail")
	}

	// Assign category + manual title via RescrapeReviewItemWithOptions and approve cleanly.
	updated, err := eng.RescrapeReviewItemWithOptions(context.Background(), rev.ID, "", "cn", "", "", "手工命名")
	if err != nil {
		t.Fatalf("RescrapeReviewItemWithOptions(cn) error = %v", err)
	}
	if updated.ManualType != "cn" || updated.PreviewTargetDir != "/media/cn/手工命名" {
		t.Fatalf("unexpected rescraped row: %+v", updated)
	}

	hist, err := eng.ApproveReviewItem(context.Background(), rev.ID, false)
	if err != nil {
		t.Fatalf("ApproveReviewItem after manual assign failed: %v", err)
	}
	if hist.MediaType != "cn" || hist.TargetDir != "/media/cn/手工命名" {
		t.Fatalf("unexpected approved history: %+v", hist)
	}
}

func TestNestedDynamicCategoryInboxes115AndCD2Deduplication(t *testing.T) {
	now := time.Unix(1733630000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	// Part A: 115 backend where western InboxDir shares MixedInbox ("/dl") and jav is nested ("/dl/jav").
	db115 := newTestDB(t)
	spy115 := newSpyStorage(config.Backend115)
	dlID := spy115.ensurePath("/dl")
	javID := spy115.addDir(dlID, "jav", settledMtime)
	spy115.ensurePath("/media/jav")
	spy115.ensurePath("/media/western")

	spy115.addFile(dlID, "shared_file.mp4", 300*1024*1024, settledMtime)
	spy115.addFile(javID, "SSIS-001.mp4", 350*1024*1024, settledMtime)

	western := presetByID(t, "western")
	western.InboxDir = "/dl"
	western.LibraryDir = "/media/western"

	cfg115 := config.DefaultConfig()
	cfg115.Backend = config.Backend115
	cfg115.Cookies115 = "UID=1_1_1; CID=2; SEID=3"
	cfg115.MixedInbox = "/dl"
	cfg115.JavInbox = "/dl/jav"
	cfg115.JavLibrary = "/media/jav"
	cfg115.Categories = append(config.DefaultCategories(), western)
	if err := db115.SaveConfig(context.Background(), cfg115); err != nil {
		t.Fatalf("SaveConfig(115) error = %v", err)
	}

	eng115 := New(db115, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy115, nil }),
		WithNowFunc(func() time.Time { return now }),
	)

	res115, err := eng115.ListInboxEntries(context.Background(), "all")
	if err != nil {
		t.Fatalf("ListInboxEntries(115) error = %v", err)
	}
	if got := spy115.listDirHistory(); !slices.Equal(got, []string{javID, dlID}) {
		t.Fatalf("115 ListDir calls = %v, want [%s %s] (specific before mixed, zero extra calls)", got, javID, dlID)
	}
	if len(res115.Items) != 2 {
		t.Fatalf("expected 2 deduplicated items on 115, got %+v", res115.Items)
	}
	byName := make(map[string]InboxEntry, len(res115.Items))
	for _, it := range res115.Items {
		byName[it.SourceName] = it
	}
	if byName["shared_file.mp4"].RouteHint != "western" || byName["SSIS-001.mp4"].RouteHint != "jav" {
		t.Fatalf("unexpected 115 effective routes: %+v", byName)
	}

	// Part B: CD2 backend with mixed wrapping 4 nested category inboxes -> zero duplicates across ListInboxEntries & ScanToWorkbench.
	dbCD2 := newTestDB(t)
	spyCD2 := newSpyStorage(config.BackendCD2)
	mixedCD2 := spyCD2.ensurePath("/dl")
	javCD2 := spyCD2.addDir(mixedCD2, "jav", settledMtime)
	cnCD2 := spyCD2.addDir(mixedCD2, "cn", settledMtime)
	westCD2 := spyCD2.addDir(mixedCD2, "western", settledMtime)
	krCD2 := spyCD2.addDir(mixedCD2, "kr", settledMtime)
	for _, lib := range []string{"/media/jav", "/media/cn", "/media/western", "/media/kr"} {
		spyCD2.ensurePath(lib)
	}

	spyCD2.addFile(javCD2, "ABP-888.mp4", 300*1024*1024, settledMtime)
	spyCD2.addFile(cnCD2, "clip.mp4", 300*1024*1024, settledMtime)
	spyCD2.addFile(westCD2, "scene.mp4", 300*1024*1024, settledMtime)
	spyCD2.addFile(krCD2, "bj.mp4", 300*1024*1024, settledMtime)

	wCD2 := presetByID(t, "western")
	wCD2.InboxDir = "/dl/western"
	wCD2.LibraryDir = "/media/western"
	krPreset := presetByID(t, "kr")
	krPreset.InboxDir = "/dl/kr"
	krPreset.LibraryDir = "/media/kr"

	cfgCD2 := config.DefaultConfig()
	cfgCD2.Backend = config.BackendCD2
	cfgCD2.Cd2Address = "127.0.0.1:19798"
	cfgCD2.Cd2Token = "tok"
	cfgCD2.MixedInbox = "/dl"
	cfgCD2.JavInbox = "/dl/jav"
	cfgCD2.JavLibrary = "/media/jav"
	cfgCD2.CnInbox = "/dl/cn"
	cfgCD2.CnLibrary = "/media/cn"
	cfgCD2.Categories = append(config.DefaultCategories(), wCD2, krPreset)
	cfgCD2.Scraper.Enabled = false
	if err := dbCD2.SaveConfig(context.Background(), cfgCD2); err != nil {
		t.Fatalf("SaveConfig(CD2) error = %v", err)
	}

	engCD2 := New(dbCD2, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spyCD2, nil }),
		WithNowFunc(func() time.Time { return now }),
	)

	resCD2, err := engCD2.ListInboxEntries(context.Background(), "all")
	if err != nil {
		t.Fatalf("ListInboxEntries(CD2) error = %v", err)
	}
	if len(resCD2.Items) != 4 {
		t.Fatalf("expected 4 items across nested categories, got %d: %+v", len(resCD2.Items), resCD2.Items)
	}
	mixedOnly, err := engCD2.ListInboxEntries(context.Background(), "mixed")
	if err != nil {
		t.Fatalf("ListInboxEntries(mixed) error = %v", err)
	}
	if len(mixedOnly.Items) != 0 {
		t.Fatalf("expected 0 items in mixed when all nested category inboxes skipped, got %+v", mixedOnly.Items)
	}
	scanned, pending, err := engCD2.ScanToWorkbench(context.Background())
	if err != nil || scanned != 4 || len(pending) != 4 {
		t.Fatalf("ScanToWorkbench = (%d, %d, %v)", scanned, len(pending), err)
	}
}

func TestSandboxDynamicMultiCategoryAndTPDB(t *testing.T) {
	tpdbSrv := newMockTPDBServer(t)
	defer tpdbSrv.Close()

	database := newTestDB(t)
	cfg := config.DefaultConfig()
	cfg.JavLibrary = "/media/jav"
	cfg.CnLibrary = "/media/cn"

	w := presetByID(t, "western")
	w.LibraryDir = "/media/western"
	kr := presetByID(t, "kr")
	kr.LibraryDir = "/media/kr"
	anime := presetByID(t, "anime")
	anime.LibraryDir = "/media/anime"
	archive := config.CategoryConfig{
		ID:         "rawpack",
		Name:       "归档",
		Enabled:    true,
		Pipeline:   config.PipelineArchive,
		LibraryDir: "/media/archive",
		MatchRules: config.CategoryMatchRule{
			Keywords: []string{"RAWARCHIVE"},
		},
	}

	cfg.Categories = append(config.DefaultCategories(), archive, w, kr, anime)
	cfg.Scraper.Enabled = false
	cfg.TPDB = config.TPDBConfig{
		Enabled:    true,
		BaseURL:    tpdbSrv.URL,
		APIKey:     "tpdb-key",
		TimeoutSec: 10,
	}
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub())
	results, err := eng.TestSandbox(context.Background(), []string{
		"SSIS-001.mp4",
		"Brazzers - Sunny Pool Party.mp4",
		"[AfreecaTV] 김지현.mp4",
		"[BunnyWalker] Episode 01.mp4",
		"RAWARCHIVE/[最新地址] Clip [独家发布].mp4",
		"[91porn.com] 深圳约拍 1080p.mp4",
		"123456.mp4",
	}, "mixed", true)
	if err != nil {
		t.Fatalf("TestSandbox error = %v", err)
	}
	if len(results) != 7 {
		t.Fatalf("expected 7 sandbox results, got %d", len(results))
	}

	if results[0].MediaType != "jav" || results[0].Number != "SSIS-001" {
		t.Fatalf("sandbox[0] unexpected: %+v", results[0])
	}
	if results[1].MediaType != "western" || results[1].Provider != "TPDB" || results[1].TargetDir != "/media/western/Brazzers/2024-05-01 Sunny Pool Party" {
		t.Fatalf("sandbox[1] TPDB unexpected: %+v", results[1])
	}
	if results[2].MediaType != "kr" || !strings.HasPrefix(results[2].TargetDir, "/media/kr/") {
		t.Fatalf("sandbox[2] kr unexpected: %+v", results[2])
	}
	if results[3].MediaType != "anime" || !strings.HasPrefix(results[3].TargetDir, "/media/anime/") {
		t.Fatalf("sandbox[3] anime unexpected: %+v", results[3])
	}
	if results[4].MediaType != "rawpack" || results[4].TargetPath != "/media/archive/RAWARCHIVE/Clip.mp4" {
		t.Fatalf("sandbox[4] archive unexpected: %+v", results[4])
	}
	if results[5].MediaType != "cn" || results[5].TargetDir != "/media/cn/深圳约拍" {
		t.Fatalf("sandbox[5] cn unexpected: %+v", results[5])
	}
	if results[6].MediaType != "" || results[6].Message == "" {
		t.Fatalf("sandbox[6] ambiguous unexpected: %+v", results[6])
	}
}
