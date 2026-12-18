package engine

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// spyStorage wraps mockStorage to count ResolveDir / ListDir calls and inject per-path errors.
type spyStorage struct {
	*mockStorage
	spyMu           sync.Mutex
	listDirCalls    []string
	resolveDirCalls []string
	failResolveRefs map[string]error
	failListDirs    map[string]error
}

func newSpyStorage(backend string) *spyStorage {
	return &spyStorage{
		mockStorage:     newMockStorage(backend),
		failResolveRefs: make(map[string]error),
		failListDirs:    make(map[string]error),
	}
}

func (s *spyStorage) ResolveDir(ctx context.Context, ref string) (string, error) {
	s.spyMu.Lock()
	s.resolveDirCalls = append(s.resolveDirCalls, ref)
	err := s.failResolveRefs[ref]
	s.spyMu.Unlock()
	if err != nil {
		return "", err
	}
	return s.mockStorage.ResolveDir(ctx, ref)
}

func (s *spyStorage) ListDir(ctx context.Context, dirID string) ([]storage.Entry, error) {
	s.spyMu.Lock()
	s.listDirCalls = append(s.listDirCalls, dirID)
	err := s.failListDirs[dirID]
	s.spyMu.Unlock()
	if err != nil {
		return nil, err
	}
	return s.mockStorage.ListDir(ctx, dirID)
}

func (s *spyStorage) listDirCount() int {
	s.spyMu.Lock()
	defer s.spyMu.Unlock()
	return len(s.listDirCalls)
}

func (s *spyStorage) listDirHistory() []string {
	s.spyMu.Lock()
	defer s.spyMu.Unlock()
	return slices.Clone(s.listDirCalls)
}

func (s *spyStorage) resetListDirHistory() {
	s.spyMu.Lock()
	defer s.spyMu.Unlock()
	s.listDirCalls = nil
}

func TestListInboxEntriesUnconfigured(t *testing.T) {
	database := newTestDB(t)
	factoryCalls := 0
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) {
			factoryCalls++
			return newSpyStorage(config.BackendCD2), nil
		}),
		WithNowFunc(func() time.Time { return time.Unix(1733630000, 0) }),
	)

	res, err := eng.ListInboxEntries(context.Background(), "")
	if err != nil {
		t.Fatalf("ListInboxEntries error = %v", err)
	}
	if res.Configured {
		t.Fatalf("expected Configured=false")
	}
	if res.RefreshedAt != 1733630000 {
		t.Fatalf("RefreshedAt = %d, want 1733630000", res.RefreshedAt)
	}
	if len(res.Inboxes) != 0 || len(res.Items) != 0 {
		t.Fatalf("expected empty inboxes/items, got %+v", res)
	}
	if factoryCalls != 0 {
		t.Fatalf("expected 0 storage factory calls when unconfigured, got %d", factoryCalls)
	}
}

func TestListInboxEntriesShallowZeroNetworkAndReservedSkipping(t *testing.T) {
	now := time.Unix(1733630000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()
	settlingMtime := now.Add(-2 * time.Minute).Unix()

	database := newTestDB(t)
	spy := newSpyStorage(config.BackendCD2)

	mixedID := spy.ensurePath("/dl")
	javID := spy.addDir(mixedID, "日区", settledMtime)
	spy.ensurePath("/dl/媒体库/日区")
	spy.ensurePath("/media/cn")

	// Child dir inside /dl should NEVER be recursed into during ListInboxEntries.
	ipzzDir := spy.addDir(mixedID, "IPZZ-938-U", settledMtime)
	spy.addFile(ipzzDir, "video.mp4", 300*1024*1024, settledMtime)
	ipzzExtra := spy.addDir(ipzzDir, "extra", settledMtime)
	spy.addFile(ipzzExtra, "bonus.mp4", 100*1024*1024, settledMtime)

	cnDir := spy.addDir(mixedID, "[91porn.com] 2025-02-14 测试国产 1080p", settlingMtime)
	spy.addFile(cnDir, "clip.mp4", 250*1024*1024, settlingMtime)

	ssisFile := spy.addFile(mixedID, "SSIS-001-C.mp4", 500*1024*1024, settledMtime)
	spy.addFile(javID, "HEYZO-3120-UC.mp4", 400*1024*1024, settledMtime)

	// Pre-seed a review item for SSIS-001-C.mp4.
	if err := database.UpsertReviewItem(context.Background(), &db.ReviewItem{
		SourceKey:      "cd2:mixed:" + ssisFile,
		SourceDir:      "/dl",
		SourceID:       ssisFile,
		SourceName:     "SSIS-001-C.mp4",
		IsDir:          false,
		RouteHint:      "mixed",
		DetectedType:   "jav",
		DetectedNumber: "SSIS-001",
		Status:         "pending",
	}); err != nil {
		t.Fatalf("seed review item: %v", err)
	}

	var scHits atomic.Int32
	scraperFactory, _ := newMockScraperFactory(t, nil, &scHits)

	var aiHits atomic.Int32
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aiHits.Add(1)
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))
	defer aiSrv.Close()

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/dl"
	cfg.JavInbox = "/dl/日区"
	cfg.CnInbox = "/dl/日区" // intentionally duplicates jav_inbox ID to test inboxID deduplication
	cfg.JavLibrary = "/dl/媒体库/日区"
	cfg.CnLibrary = "/media/cn"
	cfg.Scraper.Enabled = true
	cfg.Ai.Enabled = true
	cfg.Ai.BaseURL = aiSrv.URL
	cfg.Ai.APIKey = "sk-test"
	cfg.Ai.Model = "gpt-4o-mini"
	cfg.Ai.AssistJavNumber = true
	cfg.Engine.SettleMinutes = 10
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	res, err := eng.ListInboxEntries(context.Background(), "")
	if err != nil {
		t.Fatalf("ListInboxEntries error = %v", err)
	}
	if !res.Configured || res.Backend != config.BackendCD2 {
		t.Fatalf("unexpected header: %+v", res)
	}
	// Specific category inboxes are scanned before mixed; /dl/日区 and /dl listed once each; CnInbox deduplicated; child dirs NEVER listed.
	if got := spy.listDirHistory(); !slices.Equal(got, []string{"/dl/日区", "/dl"}) {
		t.Fatalf("ListDir calls = %v, want [/dl/日区 /dl]", got)
	}
	if scHits.Load() != 0 || aiHits.Load() != 0 {
		t.Fatalf("expected 0 scraper & 0 AI calls, got sc=%d ai=%d", scHits.Load(), aiHits.Load())
	}
	if len(res.Inboxes) != 2 {
		t.Fatalf("expected 2 deduplicated inboxes, got %+v", res.Inboxes)
	}
	if res.Inboxes[0].Count != 1 || res.Inboxes[1].Count != 3 {
		t.Fatalf("unexpected inbox counts (reserved dirs should be excluded): %+v", res.Inboxes)
	}
	if len(res.Items) != 4 {
		t.Fatalf("expected 4 items, got %d: %+v", len(res.Items), res.Items)
	}

	byKey := make(map[string]InboxEntry, len(res.Items))
	for _, it := range res.Items {
		if it.SourceName == "日区" || it.SourceName == "媒体库" {
			t.Fatalf("reserved dir %q leaked into inbox items", it.SourceName)
		}
		byKey[it.SourceKey] = it
	}

	ipzzItem, ok := byKey["cd2:mixed:"+ipzzDir]
	if !ok {
		t.Fatalf("missing IPZZ-938-U entry")
	}
	if ipzzItem.GuessType != "jav" || ipzzItem.GuessNumber != "IPZZ-938" || ipzzItem.GuessSuffix != "-U" || ipzzItem.GuessCleanTitle != "" || ipzzItem.Settling {
		t.Fatalf("unexpected IPZZ guesses: %+v", ipzzItem)
	}
	if ipzzItem.ReviewID != 0 || ipzzItem.ReviewStatus != "" || ipzzItem.Review != nil {
		t.Fatalf("unexpected review info on unseeded item: %+v", ipzzItem)
	}

	cnItem, ok := byKey["cd2:mixed:"+cnDir]
	if !ok {
		t.Fatalf("missing CN entry")
	}
	if cnItem.GuessType != "cn" || cnItem.GuessNumber != "" || cnItem.GuessSuffix != "" || cnItem.GuessCleanTitle != "测试国产" || !cnItem.Settling {
		t.Fatalf("unexpected CN guesses/settling: %+v", cnItem)
	}

	ssisItem, ok := byKey["cd2:mixed:"+ssisFile]
	if !ok {
		t.Fatalf("missing SSIS-001-C.mp4 entry")
	}
	if ssisItem.ReviewID == 0 || ssisItem.ReviewStatus != "pending" || ssisItem.Review == nil || ssisItem.Review.SourceKey != ssisItem.SourceKey {
		t.Fatalf("expected seeded review attached, got %+v", ssisItem)
	}

	heyzoItem, ok := byKey["cd2:jav:"+javID+"/HEYZO-3120-UC.mp4"]
	if !ok {
		t.Fatalf("missing HEYZO item")
	}
	if heyzoItem.GuessType != "jav" || heyzoItem.GuessNumber != "HEYZO-3120" || heyzoItem.GuessSuffix != "-UC" {
		t.Fatalf("unexpected HEYZO guesses: %+v", heyzoItem)
	}

	// Route filtering: ?route=jav should list ONLY /dl/日区.
	spy.resetListDirHistory()
	javOnly, err := eng.ListInboxEntries(context.Background(), "jav")
	if err != nil {
		t.Fatalf("ListInboxEntries(jav) error = %v", err)
	}
	if got := spy.listDirHistory(); !slices.Equal(got, []string{"/dl/日区"}) {
		t.Fatalf("route=jav ListDir calls = %v, want [/dl/日区]", got)
	}
	if len(javOnly.Inboxes) != 1 || len(javOnly.Items) != 1 || javOnly.Items[0].RouteHint != "jav" {
		t.Fatalf("unexpected route=jav response: %+v", javOnly)
	}
}

func TestListInboxEntriesPerInboxErrorIsolation(t *testing.T) {
	now := time.Unix(1733630000, 0)
	database := newTestDB(t)
	spy := newSpyStorage(config.BackendCD2)

	okInbox := spy.ensurePath("/dl/ok")
	spy.addFile(okInbox, "SSIS-001.mp4", 200*1024*1024, now.Add(-time.Hour).Unix())
	spy.ensurePath("/dl/broken")
	spy.ensurePath("/media/jav")
	spy.failListDirs["/dl/broken"] = errors.New("cd2 list timeout")

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/dl/ok"
	cfg.JavInbox = "/dl/broken"
	cfg.JavLibrary = "/media/jav"
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
		WithNowFunc(func() time.Time { return now }),
	)

	res, err := eng.ListInboxEntries(context.Background(), "")
	if err != nil {
		t.Fatalf("ListInboxEntries error = %v", err)
	}
	if len(res.Inboxes) != 2 {
		t.Fatalf("expected 2 inboxes, got %+v", res.Inboxes)
	}
	if res.Inboxes[0].Error == "" || res.Inboxes[0].Count != 0 {
		t.Fatalf("broken inbox should carry error without failing whole request: %+v", res.Inboxes[0])
	}
	if res.Inboxes[1].Error != "" || res.Inboxes[1].Count != 1 {
		t.Fatalf("healthy inbox unexpected: %+v", res.Inboxes[1])
	}
	if len(res.Items) != 1 || res.Items[0].SourceName != "SSIS-001.mp4" {
		t.Fatalf("expected healthy inbox item preserved, got %+v", res.Items)
	}
}

func TestListInboxChildrenDepth1ClassificationAndSorting(t *testing.T) {
	database := newTestDB(t)
	spy := newSpyStorage(config.BackendCD2)

	folder := spy.ensurePath("/dl/pack")
	subA := spy.addDir(folder, "a_sub", 0)
	spy.addFile(subA, "nested_a.mp4", 100, 0)
	subZ := spy.addDir(folder, "z_sub", 0)
	spy.addFile(subZ, "nested_z.mp4", 100, 0)
	spy.addFile(folder, "b.mkv", 200, 0)
	spy.addFile(folder, "a.mp4", 300, 0)
	spy.addFile(folder, "c.srt", 10, 0)
	spy.addFile(folder, "a.jpg", 20, 0)
	spy.addFile(folder, "readme.nfo", 5, 0)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
	)

	res, err := eng.ListInboxChildren(context.Background(), folder)
	if err != nil {
		t.Fatalf("ListInboxChildren error = %v", err)
	}
	if res.Ref != "/dl/pack" {
		t.Fatalf("Ref = %q, want /dl/pack", res.Ref)
	}
	if got := spy.listDirHistory(); !slices.Equal(got, []string{"/dl/pack"}) {
		t.Fatalf("expected exactly 1 shallow ListDir call on /dl/pack, got %v", got)
	}
	if len(res.Items) != 7 {
		t.Fatalf("expected 7 children, got %d", len(res.Items))
	}

	gotNames := make([]string, len(res.Items))
	gotKinds := make([]string, len(res.Items))
	for i, it := range res.Items {
		gotNames[i] = it.Name
		gotKinds[i] = it.Kind
	}
	wantNames := []string{"a_sub", "z_sub", "a.mp4", "b.mkv", "a.jpg", "c.srt", "readme.nfo"}
	wantKinds := []string{"dir", "dir", "video", "video", "image", "subtitle", "other"}
	if !slices.Equal(gotNames, wantNames) {
		t.Fatalf("sorted names = %v, want %v", gotNames, wantNames)
	}
	if !slices.Equal(gotKinds, wantKinds) {
		t.Fatalf("kinds = %v, want %v", gotKinds, wantKinds)
	}
}

func TestPrepareInboxItemsSelectiveNoVideoRestoreAndStopRun(t *testing.T) {
	now := time.Unix(1733630000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)
	spy := newSpyStorage(config.BackendCD2)

	mixed := spy.ensurePath("/dl")
	spy.ensurePath("/media/jav")
	spy.ensurePath("/media/cn")

	dJav := spy.addDir(mixed, "SSIS-001-C", settledMtime)
	spy.addFile(dJav, "movie.mp4", 300*1024*1024, settledMtime)

	dNoVid := spy.addDir(mixed, "EMPTY-DIR", settledMtime)
	spy.addFile(dNoVid, "readme.txt", 1024, settledMtime)

	dSibling := spy.addDir(mixed, "SIBLING-UNTOUCHED", settledMtime)
	spy.addFile(dSibling, "other.mp4", 300*1024*1024, settledMtime)

	// Pre-seed SSIS-001-C as dismissed to verify Prepare restores it back to pending.
	if err := database.UpsertReviewItem(context.Background(), &db.ReviewItem{
		SourceKey:  "cd2:mixed:" + dJav,
		SourceDir:  "/dl",
		SourceID:   dJav,
		SourceName: "SSIS-001-C",
		IsDir:      true,
		RouteHint:  "mixed",
		Status:     "dismissed",
		Reason:     "手动忽略",
	}); err != nil {
		t.Fatalf("seed dismissed row: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/dl"
	cfg.JavLibrary = "/media/jav"
	cfg.CnLibrary = "/media/cn"
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Translator.TranslateTitle = false
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	res, err := eng.PrepareInboxItems(context.Background(), []InboxTargetItem{
		{SourceID: dJav, SourceName: "SSIS-001-C", InboxRef: "/dl", RouteHint: "mixed", IsDir: true},
		{SourceID: dNoVid, SourceName: "EMPTY-DIR", InboxRef: "/dl", RouteHint: "mixed", IsDir: true},
	}, true)
	if err != nil {
		t.Fatalf("PrepareInboxItems error = %v", err)
	}
	if res.OK || res.Prepared != 1 || res.Failed != 1 || len(res.Items) != 1 || len(res.Errors) != 1 {
		t.Fatalf("unexpected prepare result: %+v", res)
	}
	if res.Items[0].Status != "pending" || res.Items[0].PreviewTargetDir == "" {
		t.Fatalf("expected dismissed item restored to pending with preview, got %+v", res.Items[0])
	}
	if !spy.exists(dNoVid) || len(spy.deleteCalls) != 0 {
		t.Fatalf("PrepareInboxItems must never delete NoVideo directory")
	}
	if slices.Contains(spy.listDirHistory(), dSibling) {
		t.Fatalf("untouched sibling %s must never be collected", dSibling)
	}

	// Test missing CnLibrary config error for CN item.
	dCn := spy.addDir(mixed, "测试国产标题", settledMtime)
	spy.addFile(dCn, "cn.mp4", 300*1024*1024, settledMtime)
	cfg.CnLibrary = ""
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}
	cnRes, err := eng.PrepareInboxItems(context.Background(), []InboxTargetItem{
		{SourceID: dCn, SourceName: "测试国产标题", InboxRef: "/dl", RouteHint: "mixed", IsDir: true},
	}, false)
	if err != nil {
		t.Fatalf("PrepareInboxItems(no cn_library) error = %v", err)
	}
	if cnRes.OK || cnRes.Failed != 1 || len(cnRes.Errors) == 0 {
		t.Fatalf("expected missing cn_library error, got %+v", cnRes)
	}

	// Test StopRunError halts remaining targets immediately.
	cfg.CnLibrary = "/media/cn"
	_ = database.SaveConfig(context.Background(), cfg)
	spy.resetListDirHistory()
	spy.failListDirs[dJav] = &storage.StopRunError{Message: "rate limited"}
	stopRes, err := eng.PrepareInboxItems(context.Background(), []InboxTargetItem{
		{SourceID: dJav, SourceName: "SSIS-001-C", InboxRef: "/dl", RouteHint: "mixed", IsDir: true},
		{SourceID: dSibling, SourceName: "SIBLING-UNTOUCHED", InboxRef: "/dl", RouteHint: "mixed", IsDir: true},
	}, false)
	if err != nil {
		t.Fatalf("PrepareInboxItems(stop) error = %v", err)
	}
	if stopRes.OK || stopRes.Prepared != 0 || stopRes.Failed != 2 {
		t.Fatalf("expected immediate halt on StopRunError (failed=2), got %+v", stopRes)
	}
	if slices.Contains(spy.listDirHistory(), dSibling) {
		t.Fatalf("sibling after StopRunError must not be collected")
	}
}

func TestOrganizeInboxItemsReusePreparedScrapeFailDryRunLiveAndBusy(t *testing.T) {
	now := time.Unix(1733630000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	var scSearchHits atomic.Int32
	scraperFactory := func(c config.AppConfig) (*scraper.Engine, error) {
		sc, err := scraper.New(scraper.Config{
			ProviderPriority: []string{"FANZA"},
			MaxSources:       1,
			FastWinGrace:     50 * time.Millisecond,
			Providers:        disabledBuiltinProviderMap("FANZA"),
		})
		if err != nil {
			return nil, err
		}
		sc.Register(&mockScraperProvider{
			name: "FANZA",
			search: func(ctx context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
				scSearchHits.Add(1)
				if strings.EqualFold(q.Identity.Canonical, "SSIS-001") {
					return []metadata.SearchCandidate{{ID: "ssis001", Number: "SSIS-001", Title: "Prepared Title", Provider: "FANZA", Score: 9.8}}, nil
				}
				return nil, nil
			},
			movie: func(ctx context.Context, id string) (*metadata.Movie, error) {
				if id == "ssis001" {
					return &metadata.Movie{ID: "ssis001", Number: "SSIS-001", Title: "Prepared Title", Provider: "FANZA", Actors: []string{"三上悠亜"}}, nil
				}
				return nil, metadata.ErrNotFound
			},
		})
		return sc, nil
	}

	spy := newSpyStorage(config.BackendCD2)
	mixed := spy.ensurePath("/dl")
	spy.ensurePath("/media/jav")
	spy.ensurePath("/media/cn")

	dJav := spy.addDir(mixed, "SSIS-001-C", settledMtime)
	fJav := spy.addFile(dJav, "movie.mp4", 300*1024*1024, settledMtime)

	dCn := spy.addDir(mixed, "国产测试片", settledMtime)
	fCn := spy.addFile(dCn, "clip.mp4", 250*1024*1024, settledMtime)

	dFail := spy.addDir(mixed, "WRONG-999", settledMtime)
	spy.addFile(dFail, "bad.mp4", 200*1024*1024, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/dl"
	cfg.JavLibrary = "/media/jav"
	cfg.CnLibrary = "/media/cn"
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Translator.TranslateTitle = false
	cfg.Scraper.OnScrapeFail = config.OnScrapeFailReview
	cfg.Cover.Enabled = false
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// 1. Busy check -> ErrAlreadyRunning when runMu held.
	eng.runMu.Lock()
	_, busyErr := eng.OrganizeInboxItems(context.Background(), []InboxTargetItem{{SourceID: dJav, SourceName: "SSIS-001-C"}}, true, true)
	eng.runMu.Unlock()
	if !errors.Is(busyErr, ErrAlreadyRunning) {
		t.Fatalf("expected ErrAlreadyRunning, got %v", busyErr)
	}

	// 2. Prepare SSIS-001-C and CN item first.
	prepRes, err := eng.PrepareInboxItems(context.Background(), []InboxTargetItem{
		{SourceID: dJav, SourceName: "SSIS-001-C", InboxRef: "/dl", RouteHint: "mixed", IsDir: true},
		{SourceID: dCn, SourceName: "国产测试片", InboxRef: "/dl", RouteHint: "mixed", IsDir: true},
	}, true)
	if err != nil || !prepRes.OK {
		t.Fatalf("PrepareInboxItems failed: res=%+v err=%v", prepRes, err)
	}

	// 3. Dry-run organize reusing prepared items: must NOT re-scrape or re-list /dl/SSIS-001-C or /dl/国产测试片!
	spy.resetListDirHistory()
	scBefore := scSearchHits.Load()
	dryRes, err := eng.OrganizeInboxItems(context.Background(), []InboxTargetItem{
		{SourceID: dJav, SourceName: "SSIS-001-C", InboxRef: "/dl", RouteHint: "mixed", IsDir: true},
		{SourceID: dCn, SourceName: "国产测试片", InboxRef: "/dl", RouteHint: "mixed", IsDir: true},
	}, true, true)
	if err != nil {
		t.Fatalf("OrganizeInboxItems(dry) error = %v", err)
	}
	if !dryRes.OK || dryRes.Approved != 2 || dryRes.Failed != 0 || len(dryRes.Records) != 2 {
		t.Fatalf("unexpected dry-run organize result: %+v", dryRes)
	}
	if scSearchHits.Load() != scBefore {
		t.Fatalf("prepared JAV item should be reused without re-scraping")
	}
	for _, listed := range spy.listDirHistory() {
		if listed == dJav || listed == dCn {
			t.Fatalf("prepared item %s should not be re-collected on organize", listed)
		}
	}
	if !spy.exists(fJav) || !spy.exists(fCn) {
		t.Fatalf("dry-run organize must preserve source files")
	}

	// 4. Organize WRONG-999 with OnScrapeFailReview -> stays pending, records error, not moved blindly.
	failRes, err := eng.OrganizeInboxItems(context.Background(), []InboxTargetItem{
		{SourceID: dFail, SourceName: "WRONG-999", InboxRef: "/dl", RouteHint: "mixed", IsDir: true},
	}, false, true)
	if err != nil {
		t.Fatalf("OrganizeInboxItems(scrape fail) error = %v", err)
	}
	if failRes.OK || failRes.Approved != 0 || failRes.Failed != 1 || len(failRes.Errors) != 1 || failRes.Errors[0] != "WRONG-999: 刮削失败，已转入待确认队列" {
		t.Fatalf("expected scrape fail held in review, got %+v", failRes)
	}
	if !spy.exists(dFail) {
		t.Fatalf("WRONG-999 must not be moved/deleted on scrape failure")
	}
	revFail, err := database.GetReviewItemBySourceKey(context.Background(), "cd2:mixed:"+dFail)
	if err != nil || revFail.Status != "pending" {
		t.Fatalf("expected WRONG-999 pending in review_queue, got rev=%+v err=%v", revFail, err)
	}

	// 5. Live organize on prepared SSIS-001-C and 国产测试片 -> moves to library and marks approved.
	liveRes, err := eng.OrganizeInboxItems(context.Background(), []InboxTargetItem{
		{SourceID: dJav, SourceName: "SSIS-001-C", InboxRef: "/dl", RouteHint: "mixed", IsDir: true},
		{SourceID: dCn, SourceName: "国产测试片", InboxRef: "/dl", RouteHint: "mixed", IsDir: true},
	}, false, true)
	if err != nil {
		t.Fatalf("OrganizeInboxItems(live) error = %v", err)
	}
	if !liveRes.OK || liveRes.Approved != 2 || len(liveRes.Records) != 2 {
		t.Fatalf("unexpected live organize result: %+v", liveRes)
	}
	if spy.exists(dJav) || spy.exists(dCn) {
		t.Fatalf("source dirs should be removed after live organize")
	}
	javGot := testNames(spy.listChildrenByPath("/media/jav/三上悠亜/SSIS-001 Prepared Title"))
	if !slices.Equal(javGot, []string{"SSIS-001-C.mp4"}) {
		t.Fatalf("jav target files = %v, want [SSIS-001-C.mp4]", javGot)
	}
	cnGot := testNames(spy.listChildrenByPath("/media/cn/国产测试片"))
	if !slices.Equal(cnGot, []string{"国产测试片.mp4"}) {
		t.Fatalf("cn target files = %v, want [国产测试片.mp4]", cnGot)
	}
	revJav, _ := database.GetReviewItemBySourceKey(context.Background(), "cd2:mixed:"+dJav)
	if revJav.Status != "approved" {
		t.Fatalf("expected SSIS-001-C review status approved, got %q", revJav.Status)
	}

	// 6. StopRunError halts remaining items immediately.
	d1 := spy.addDir(mixed, "国产停机一", settledMtime)
	spy.addFile(d1, "v1.mp4", 200*1024*1024, settledMtime)
	d2 := spy.addDir(mixed, "国产停机二", settledMtime)
	spy.addFile(d2, "v2.mp4", 200*1024*1024, settledMtime)
	cfg.Engine.MaxOpsPerRun = 1
	_ = database.SaveConfig(context.Background(), cfg)

	spy.resetListDirHistory()
	stopOrg, err := eng.OrganizeInboxItems(context.Background(), []InboxTargetItem{
		{SourceID: d1, SourceName: "国产停机一", InboxRef: "/dl", RouteHint: "mixed", IsDir: true},
		{SourceID: d2, SourceName: "国产停机二", InboxRef: "/dl", RouteHint: "mixed", IsDir: true},
	}, false, false)
	if err != nil {
		t.Fatalf("OrganizeInboxItems(stop) error = %v", err)
	}
	if stopOrg.OK || stopOrg.Approved != 0 || stopOrg.Failed != 2 {
		t.Fatalf("expected immediate StopRunError halt (failed=2), got %+v", stopOrg)
	}
	if slices.Contains(spy.listDirHistory(), d2) {
		t.Fatalf("second item %s must not be collected after StopRunError halt", d2)
	}
}

func TestDismissInboxItemsAndRestoreReviewItem(t *testing.T) {
	now := time.Unix(1733630000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	spy := newSpyStorage(config.BackendCD2)
	mixed := spy.ensurePath("/dl")
	spy.ensurePath("/media/cn")

	d1 := spy.addDir(mixed, "国产忽略一", settledMtime)
	spy.addFile(d1, "v1.mp4", 200*1024*1024, settledMtime)
	d2 := spy.addDir(mixed, "国产忽略二", settledMtime)
	spy.addFile(d2, "v2.mp4", 200*1024*1024, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/dl"
	cfg.CnLibrary = "/media/cn"
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// Prepare d2 first so it has preview metadata.
	prep, err := eng.PrepareInboxItems(context.Background(), []InboxTargetItem{
		{SourceID: d2, SourceName: "国产忽略二", InboxRef: "/dl", RouteHint: "mixed", IsDir: true},
	}, false)
	if err != nil || !prep.OK {
		t.Fatalf("PrepareInboxItems error=%v res=%+v", err, prep)
	}

	// Dismiss both d1 (no existing row -> lightweight) and d2 (existing row -> preserve preview).
	n, err := eng.DismissInboxItems(context.Background(), []InboxTargetItem{
		{SourceID: d1, SourceName: "国产忽略一", InboxRef: "/dl", RouteHint: "mixed", IsDir: true},
		{SourceID: d2, SourceName: "国产忽略二", InboxRef: "/dl", RouteHint: "mixed", IsDir: true},
	})
	if err != nil {
		t.Fatalf("DismissInboxItems error = %v", err)
	}
	if n != 2 {
		t.Fatalf("dismissed = %d, want 2", n)
	}

	rev1, err := database.GetReviewItemBySourceKey(context.Background(), "cd2:mixed:"+d1)
	if err != nil || rev1.Status != "dismissed" || rev1.Reason != "手动忽略" {
		t.Fatalf("unexpected lightweight dismissed row: rev=%+v err=%v", rev1, err)
	}
	rev2, err := database.GetReviewItemBySourceKey(context.Background(), "cd2:mixed:"+d2)
	if err != nil || rev2.Status != "dismissed" || rev2.PreviewTargetDir == "" {
		t.Fatalf("dismissed prepared row should preserve preview_target_dir: rev=%+v err=%v", rev2, err)
	}

	// Restore rev2 back to pending.
	if err := eng.RestoreReviewItem(context.Background(), rev2.ID); err != nil {
		t.Fatalf("RestoreReviewItem error = %v", err)
	}
	restored, err := database.GetReviewItem(context.Background(), rev2.ID)
	if err != nil || restored.Status != "pending" || restored.PreviewTargetDir != rev2.PreviewTargetDir {
		t.Fatalf("unexpected restored row: %+v err=%v", restored, err)
	}
}

func TestListInboxEntries115ImmutableIDs(t *testing.T) {
	now := time.Unix(1733630000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	spy := newSpyStorage(config.Backend115)
	mixedID := spy.ensurePath("/dl")
	javID := spy.addDir(mixedID, "jav", settledMtime)
	spy.ensurePath("/media/jav")

	movieDir := spy.addDir(mixedID, "IPZZ-938-C", settledMtime)
	spy.addFile(movieDir, "video.mp4", 300*1024*1024, settledMtime)
	spy.addFile(javID, "SSIS-001.mp4", 300*1024*1024, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.Backend115
	cfg.Cookies115 = "UID=1_1_1; CID=2; SEID=3"
	cfg.MixedInbox = "/dl"
	cfg.JavInbox = "/dl/jav"
	cfg.JavLibrary = "/media/jav"
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
		WithNowFunc(func() time.Time { return now }),
	)

	res, err := eng.ListInboxEntries(context.Background(), "")
	if err != nil {
		t.Fatalf("ListInboxEntries(115) error = %v", err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("expected 2 items (nested jav dir skipped), got %+v", res.Items)
	}
	if got := spy.listDirHistory(); !slices.Equal(got, []string{javID, mixedID}) {
		t.Fatalf("ListDir calls = %v, want [%s %s]", got, javID, mixedID)
	}

	children, err := eng.ListInboxChildren(context.Background(), movieDir)
	if err != nil {
		t.Fatalf("ListInboxChildren(115) error = %v", err)
	}
	if children.Ref != movieDir || len(children.Items) != 1 || children.Items[0].Kind != "video" {
		t.Fatalf("unexpected 115 children: %+v", children)
	}
}

func TestNestedCD2InboxDeduplicationAndEffectiveRoute(t *testing.T) {
	now := time.Unix(1733630000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	spy := newSpyStorage(config.BackendCD2)

	mixedID := spy.ensurePath("/115open/dl")
	cnID := spy.addDir(mixedID, "国产", settledMtime)
	javID := spy.addDir(mixedID, "日区", settledMtime)
	spy.ensurePath("/115open/media/jav")
	spy.ensurePath("/115open/media/cn")

	cnFile := spy.addFile(cnID, "a.mp4", 300*1024*1024, settledMtime)
	javFile := spy.addFile(javID, "SSIS-001.mp4", 400*1024*1024, settledMtime)
	mixedFile := spy.addFile(mixedID, "MIXED-CLIP.mp4", 250*1024*1024, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/115open/dl"
	cfg.CnInbox = "/115open/dl/国产"
	cfg.JavInbox = "/115open/dl/日区"
	cfg.JavLibrary = "/115open/media/jav"
	cfg.CnLibrary = "/115open/media/cn"
	cfg.Scraper.Enabled = false
	cfg.Scraper.OnScrapeFail = config.OnScrapeFailReview
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// 1. CollectResourceExcluding skips nested reserved dirs when collecting /115open/dl.
	collected, err := storage.CollectResourceExcluding(
		context.Background(),
		spy,
		storage.Entry{ID: mixedID, Name: "dl", IsDir: true},
		storage.DefaultMaxCollectDepth,
		map[string]struct{}{
			"/115open/dl/国产/":    {},
			"/115open/dl/日区":     {},
			"/115open/media/jav": {},
			"/115open/media/cn":  {},
		},
	)
	if err != nil {
		t.Fatalf("CollectResourceExcluding error = %v", err)
	}
	if len(collected) != 1 || collected[0].ID != mixedFile {
		t.Fatalf("CollectResourceExcluding = %+v, want only %s", collected, mixedFile)
	}

	// 2. ListInboxEntries(all) returns each item once with canonical route_hint.
	listed, err := eng.ListInboxEntries(context.Background(), "all")
	if err != nil {
		t.Fatalf("ListInboxEntries(all) error = %v", err)
	}
	if len(listed.Items) != 3 {
		t.Fatalf("expected 3 deduplicated inbox items, got %d: %+v", len(listed.Items), listed.Items)
	}
	bySourceID := make(map[string]InboxEntry, len(listed.Items))
	for _, it := range listed.Items {
		bySourceID[it.SourceID] = it
	}
	if it, ok := bySourceID[cnFile]; !ok || it.RouteHint != "cn" || it.SourceKey != "cd2:cn:"+cnFile {
		t.Fatalf("unexpected cn item in ListInboxEntries: %+v", bySourceID[cnFile])
	}
	if it, ok := bySourceID[javFile]; !ok || it.RouteHint != "jav" || it.SourceKey != "cd2:jav:"+javFile {
		t.Fatalf("unexpected jav item in ListInboxEntries: %+v", bySourceID[javFile])
	}
	if it, ok := bySourceID[mixedFile]; !ok || it.RouteHint != "mixed" || it.SourceKey != "cd2:mixed:"+mixedFile {
		t.Fatalf("unexpected mixed item in ListInboxEntries: %+v", bySourceID[mixedFile])
	}

	// ListInboxEntries(mixed) excludes items under cn_inbox/jav_inbox.
	mixedOnly, err := eng.ListInboxEntries(context.Background(), "mixed")
	if err != nil {
		t.Fatalf("ListInboxEntries(mixed) error = %v", err)
	}
	if len(mixedOnly.Items) != 1 || mixedOnly.Items[0].SourceID != mixedFile {
		t.Fatalf("expected only %s in route=mixed, got %+v", mixedFile, mixedOnly.Items)
	}

	// 3. Manually triggering PrepareInboxItems (prepareTargetReview) with route_hint="mixed"
	// pointing to "/115open/dl/国产/a.mp4" (even without Size) must resolve effective route to "cn".
	prepRes, err := eng.PrepareInboxItems(context.Background(), []InboxTargetItem{
		{
			SourceID:   "/115open/dl//国产/a.mp4/",
			SourceName: "a.mp4",
			InboxRef:   "/115open/dl",
			RouteHint:  "mixed",
			IsDir:      false,
		},
	}, false)
	if err != nil {
		t.Fatalf("PrepareInboxItems error = %v", err)
	}
	if !prepRes.OK || prepRes.Prepared != 1 || len(prepRes.Items) != 1 {
		t.Fatalf("unexpected prepare result: %+v", prepRes)
	}
	if prepRes.Items[0].RouteHint != "cn" || prepRes.Items[0].SourceKey != "cd2:cn:"+cnFile {
		t.Fatalf("expected prepared item route=cn key=%q, got route=%q key=%q", "cd2:cn:"+cnFile, prepRes.Items[0].RouteHint, prepRes.Items[0].SourceKey)
	}

	// Attempting to upsert the same physical file as mixed must NOT insert a second row or downgrade cn.
	if err := database.UpsertReviewItem(context.Background(), &db.ReviewItem{
		SourceKey:  "cd2:mixed:" + cnFile,
		SourceDir:  "/115open/dl",
		SourceID:   cnFile,
		SourceName: "a.mp4",
		RouteHint:  "mixed",
		Status:     "pending",
	}); err != nil {
		t.Fatalf("UpsertReviewItem(mixed) error = %v", err)
	}

	// 4. ScanToWorkbench also keeps only 1 cn row for a.mp4.
	_, pending, err := eng.ScanToWorkbench(context.Background())
	if err != nil {
		t.Fatalf("ScanToWorkbench error = %v", err)
	}
	cnMatches := 0
	for _, rev := range pending {
		if rev.SourceID == cnFile {
			cnMatches++
			if rev.RouteHint != "cn" || rev.SourceKey != "cd2:cn:"+cnFile {
				t.Fatalf("unexpected review entry for %s: %+v", cnFile, rev)
			}
		}
	}
	if cnMatches != 1 {
		t.Fatalf("expected exactly 1 review row for %s, got %d (pending=%+v)", cnFile, cnMatches, pending)
	}

	// 5. OrganizeInboxItems with route_hint="mixed" pointing to "/115open/dl/国产/a.mp4" reuses the cn item and routes as cn.
	orgRes, err := eng.OrganizeInboxItems(context.Background(), []InboxTargetItem{
		{
			SourceID:   "/115open/dl/国产/a.mp4",
			SourceName: "a.mp4",
			InboxRef:   "/115open/dl",
			RouteHint:  "mixed",
			IsDir:      false,
		},
	}, true, false)
	if err != nil {
		t.Fatalf("OrganizeInboxItems error = %v", err)
	}
	if !orgRes.OK || orgRes.Approved != 1 || len(orgRes.Records) != 1 || orgRes.Records[0].MediaType != "cn" {
		t.Fatalf("expected dry-run OrganizeInboxItems to reuse cn item, got %+v", orgRes)
	}
}

func TestReviewQueueDeduplicatesPreseededMixedAndCN(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1733630000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	dir := t.TempDir()
	database, err := db.Open(dir)
	if err != nil {
		t.Fatalf("db.Open error = %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	spy := newSpyStorage(config.BackendCD2)
	mixedID := spy.ensurePath("/115open/dl")
	cnID := spy.addDir(mixedID, "国产", settledMtime)
	spy.ensurePath("/115open/dl/日区")
	spy.ensurePath("/115open/media/jav")
	spy.ensurePath("/115open/media/cn")
	cnFile := spy.addFile(cnID, "a.mp4", 300*1024*1024, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/115open/dl"
	cfg.CnInbox = "/115open/dl/国产"
	cfg.JavInbox = "/115open/dl/日区"
	cfg.JavLibrary = "/115open/media/jav"
	cfg.CnLibrary = "/115open/media/cn"
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	insertLegacyDuplicates := func() {
		rawDB, openErr := sql.Open("sqlite", database.Path())
		if openErr != nil {
			t.Fatalf("raw sql.Open error = %v", openErr)
		}
		defer rawDB.Close()
		if _, err := rawDB.Exec(`PRAGMA busy_timeout=5000;`); err != nil {
			t.Fatalf("pragma error = %v", err)
		}
		if _, err := rawDB.Exec(`DELETE FROM review_queue;`); err != nil {
			t.Fatalf("clear review_queue error = %v", err)
		}
		// Seed newer edited mixed duplicate and older pending cn record.
		_, err = rawDB.Exec(
			`INSERT INTO review_queue (source_key, source_dir, source_id, source_name, is_dir, route_hint, status, manual_title, created_at, updated_at)
			 VALUES (?, ?, ?, ?, 0, ?, ?, ?, ?, ?)`,
			"cd2:mixed:"+cnFile, "/115open/dl", cnFile, "a.mp4", "mixed", "edited", "保留自定义标题", 100, 200,
		)
		if err != nil {
			t.Fatalf("insert mixed duplicate error = %v", err)
		}
		_, err = rawDB.Exec(
			`INSERT INTO review_queue (source_key, source_dir, source_id, source_name, is_dir, route_hint, status, manual_title, created_at, updated_at)
			 VALUES (?, ?, ?, ?, 0, ?, ?, ?, ?, ?)`,
			"cd2:cn:"+cnFile, "/115open/dl/国产", cnFile, "a.mp4", "cn", "pending", "", 90, 150,
		)
		if err != nil {
			t.Fatalf("insert cn duplicate error = %v", err)
		}
	}

	// 1. Direct DeduplicatePendingReviewItems keeps only 1 cd2:cn:... row and merges manual_title.
	insertLegacyDuplicates()
	before, err := database.ListReviewItems(ctx, "all")
	if err != nil || len(before) != 2 {
		t.Fatalf("expected 2 pre-seeded duplicate rows, got %d err=%v", len(before), err)
	}
	removed, err := database.DeduplicatePendingReviewItems(ctx)
	if err != nil {
		t.Fatalf("DeduplicatePendingReviewItems error = %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	after, err := database.ListReviewItems(ctx, "all")
	if err != nil || len(after) != 1 {
		t.Fatalf("expected 1 row after dedup, got %d err=%v (%+v)", len(after), err, after)
	}
	if after[0].SourceKey != "cd2:cn:"+cnFile || after[0].RouteHint != "cn" || after[0].ManualTitle != "保留自定义标题" {
		t.Fatalf("unexpected surviving row after dedup: %+v", after[0])
	}

	// 2. ScanToWorkbench also deduplicates legacy mixed+cn pairs in DB down to 1 cd2:cn:... row.
	if err := database.UpdateReviewItemStatus(ctx, after[0].ID, "approved"); err != nil {
		t.Fatalf("mark approved error = %v", err)
	}
	insertLegacyDuplicates()

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	_, pending, err := eng.ScanToWorkbench(ctx)
	if err != nil {
		t.Fatalf("ScanToWorkbench error = %v", err)
	}
	if len(pending) != 1 || pending[0].SourceKey != "cd2:cn:"+cnFile || pending[0].RouteHint != "cn" {
		t.Fatalf("expected 1 cd2:cn row after ScanToWorkbench, got %+v", pending)
	}

	// 3. Re-opening DB via db.Open runs deduplication during init migration.
	if err := database.UpdateReviewItemStatus(ctx, pending[0].ID, "approved"); err != nil {
		t.Fatalf("mark approved error = %v", err)
	}
	insertLegacyDuplicates()
	if err := database.Close(); err != nil {
		t.Fatalf("Close error = %v", err)
	}
	reopened, err := db.Open(dir)
	if err != nil {
		t.Fatalf("reopen db.Open error = %v", err)
	}
	database = reopened
	migratedPending, err := database.ListReviewItems(ctx, "pending")
	if err != nil {
		t.Fatalf("ListReviewItems after reopen error = %v", err)
	}
	if len(migratedPending) != 1 || migratedPending[0].SourceKey != "cd2:cn:"+cnFile {
		t.Fatalf("expected db.Open migration to keep 1 cd2:cn row, got %+v", migratedPending)
	}
}

func TestForceRouteOverrideAndArbitraryDirPreservesInboxRef(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1733630000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	// Part 1: CD2 ForceRoute overrides directory prefix matching and re-plans mismatched prepared pending review.
	{
		database := newTestDB(t)
		spy := newSpyStorage(config.BackendCD2)
		mixedID := spy.ensurePath("/dl")
		javID := spy.addDir(mixedID, "日区", settledMtime)
		cnID := spy.addDir(mixedID, "国产", settledMtime)
		spy.ensurePath("/media/jav")
		spy.ensurePath("/media/cn")

		// File inside /dl/日区 with a JAV number name, forced to cn.
		forcedFile := spy.addFile(javID, "SSIS-001 强制国产.mp4", 300*1024*1024, settledMtime)
		// Another file in /dl/国产 that gets pre-prepared as cn, then has ManualType edited to jav,
		// and finally organized with ForceRoute=true, RouteHint="cn".
		replannedFile := spy.addFile(cnID, "重规划测试片.mp4", 260*1024*1024, settledMtime)

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.MixedInbox = "/dl"
		cfg.JavInbox = "/dl/日区"
		cfg.CnInbox = "/dl/国产"
		cfg.JavLibrary = "/media/jav"
		cfg.CnLibrary = "/media/cn"
		cfg.Scraper.Enabled = false
		cfg.Cover.Enabled = false
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatalf("SaveConfig error = %v", err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		// PrepareInboxItems with ForceRoute=true, RouteHint="cn" on file in /dl/日区:
		// must override /dl/日区 prefix match and preserve InboxRef="/dl/日区".
		prepRes, err := eng.PrepareInboxItems(ctx, []InboxTargetItem{{
			SourceID:   forcedFile,
			SourceName: "SSIS-001 强制国产.mp4",
			InboxRef:   "/dl/日区",
			RouteHint:  "cn",
			ForceRoute: true,
			IsDir:      false,
		}}, false)
		if err != nil || !prepRes.OK || len(prepRes.Items) != 1 {
			t.Fatalf("PrepareInboxItems(ForceRoute) failed: res=%+v err=%v", prepRes, err)
		}
		if prepRes.Items[0].RouteHint != "cn" || prepRes.Items[0].DetectedType != "cn" || prepRes.Items[0].SourceDir != "/dl/日区" {
			t.Fatalf("unexpected forced prepare item: %+v", prepRes.Items[0])
		}

		// Pre-seed a prepared pending review item whose SourceKey is cd2:cn:... but ManualType was changed to "jav".
		if err := database.UpsertReviewItem(ctx, &db.ReviewItem{
			SourceKey:        "cd2:cn:" + replannedFile,
			SourceDir:        "/dl/国产",
			SourceID:         replannedFile,
			SourceName:       "重规划测试片.mp4",
			IsDir:            false,
			RouteHint:        "cn",
			DetectedType:     "cn",
			ManualType:       "jav",
			ScrapedJSON:      `{"movie":{"id":"FAKE-1","number":"FAKE-1","title":"Wrong JAV"}}`,
			PreviewTargetDir: "/media/jav/FAKE-1",
			Status:           "pending",
		}); err != nil {
			t.Fatalf("seed mismatched prepared review: %v", err)
		}

		// OrganizeInboxItems with ForceRoute=true, RouteHint="cn" must NOT take shortcut approve as "jav";
		// it must re-plan via planTargetReview and ingest as "cn".
		orgRes, err := eng.OrganizeInboxItems(ctx, []InboxTargetItem{{
			SourceID:   replannedFile,
			SourceName: "重规划测试片.mp4",
			InboxRef:   "/dl/国产",
			RouteHint:  "cn",
			ForceRoute: true,
			IsDir:      false,
		}}, false, false)
		if err != nil || !orgRes.OK || orgRes.Approved != 1 || len(orgRes.Records) != 1 {
			t.Fatalf("OrganizeInboxItems(ForceRoute re-plan) failed: res=%+v err=%v", orgRes, err)
		}
		if orgRes.Records[0].MediaType != "cn" {
			t.Fatalf("expected re-planned MediaType=cn, got %q (%+v)", orgRes.Records[0].MediaType, orgRes.Records[0])
		}
		if !spy.exists("/media/cn/重规划测试片/重规划测试片.mp4") {
			t.Fatalf("expected file ingested to /media/cn/重规划测试片/重规划测试片.mp4")
		}
	}

	// Part 2: 115 backend arbitrary directory & mixed inbox with ForceRoute=true preserve InboxRef for sourceParentID.
	{
		database := newTestDB(t)
		spy := newSpyStorage(config.Backend115)
		mixedID := spy.ensurePath("/dl")
		spy.ensurePath("/dl/cn")
		customDirID := spy.ensurePath("/custom/archive")
		spy.ensurePath("/media/cn")
		spy.ensurePath("/media/jav")

		// Single file inside /custom/archive AND single file inside /dl (MixedInbox), passed with Size=0
		// so planTargetReview must resolve InboxRef (NOT cfg.CategoryInboxDir("cn")=/dl/cn) to hydrate Size and sourceParentID.
		customFile := spy.addFile(customDirID, "任意目录国产片.mp4", 220*1024*1024, settledMtime)
		mixedFile := spy.addFile(mixedID, "混合目录强制国产片.mp4", 240*1024*1024, settledMtime)

		cfg := config.DefaultConfig()
		cfg.Backend = config.Backend115
		cfg.Cookies115 = "UID=1_1_1; CID=2; SEID=3"
		cfg.MixedInbox = "/dl"
		cfg.CnInbox = "/dl/cn"
		cfg.CnLibrary = "/media/cn"
		cfg.JavLibrary = "/media/jav"
		cfg.Cover.Enabled = false
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatalf("SaveConfig error = %v", err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		prepCustom, err := eng.PrepareInboxItems(ctx, []InboxTargetItem{
			{
				SourceID:   customFile,
				SourceName: "任意目录国产片.mp4",
				InboxRef:   "/custom/archive",
				RouteHint:  "cn",
				ForceRoute: true,
				IsDir:      false,
			},
			{
				SourceID:   mixedFile,
				SourceName: "混合目录强制国产片.mp4",
				InboxRef:   "/dl",
				RouteHint:  "cn",
				ForceRoute: true,
				IsDir:      false,
			},
		}, false)
		if err != nil || !prepCustom.OK || prepCustom.Prepared != 2 || len(prepCustom.Items) != 2 {
			t.Fatalf("115 PrepareInboxItems(ForceRoute) failed: res=%+v err=%v", prepCustom, err)
		}
		if prepCustom.Items[0].SourceDir != "/custom/archive" {
			t.Fatalf("expected custom SourceDir preserved as /custom/archive, got %q", prepCustom.Items[0].SourceDir)
		}
		if prepCustom.Items[1].SourceDir != "/dl" {
			t.Fatalf("expected ForceRoute to preserve MixedInbox InboxRef /dl instead of replacing with /dl/cn, got %q", prepCustom.Items[1].SourceDir)
		}

		// Live Organize from arbitrary dir (without prior prepare) must move file cleanly out of /custom/archive.
		customFile2 := spy.addFile(customDirID, "任意目录直入库.mp4", 210*1024*1024, settledMtime)
		orgCustom, err := eng.OrganizeInboxItems(ctx, []InboxTargetItem{{
			SourceID:   customFile2,
			SourceName: "任意目录直入库.mp4",
			InboxRef:   "/custom/archive",
			RouteHint:  "cn",
			ForceRoute: true,
			IsDir:      false,
		}}, false, false)
		if err != nil || !orgCustom.OK || orgCustom.Approved != 1 {
			t.Fatalf("115 OrganizeInboxItems(arbitrary dir, ForceRoute) failed: res=%+v err=%v", orgCustom, err)
		}
		gotCN := testNames(spy.listChildrenByPath("/media/cn/任意目录直入库"))
		if !slices.Equal(gotCN, []string{"任意目录直入库.mp4"}) {
			t.Fatalf("expected arbitrary dir file ingested to /media/cn/任意目录直入库, got %v", gotCN)
		}
	}
}

func TestInboxAndChildrenCacheReusePruneAndConfigInvalidation(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1733630000, 0)
	settlingMtime := now.Add(-2 * time.Minute).Unix()
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	spy := newSpyStorage(config.BackendCD2)

	mixedID := spy.ensurePath("/dl")
	javID := spy.ensurePath("/dl/jav")
	spy.ensurePath("/media/jav")
	spy.ensurePath("/media/cn")

	dCn := spy.addDir(mixedID, "测试国产缓存片", settlingMtime)
	spy.addFile(dCn, "movie.mp4", 300*1024*1024, settlingMtime)
	dJav := spy.addDir(javID, "SSIS-816", settledMtime)
	spy.addFile(dJav, "SSIS-816.mp4", 300*1024*1024, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/dl"
	cfg.JavInbox = "/dl/jav"
	cfg.JavLibrary = "/media/jav"
	cfg.CnLibrary = "/media/cn"
	cfg.Engine.DryRun = false
	cfg.Engine.SettleMinutes = 10
	cfg.Scraper.Enabled = false
	cfg.Translator.Enabled = false
	cfg.Cover.Enabled = false
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// 1. Before any live fetch, CacheOnly returns empty cache state with 0 cloud calls.
	spy.resetListDirHistory()
	emptyCache, err := eng.ListInboxEntriesWithOptions(ctx, "", InboxListOptions{CacheOnly: true})
	if err != nil {
		t.Fatalf("CacheOnly(empty) error = %v", err)
	}
	if emptyCache.Cached || emptyCache.RefreshedAt != 0 || len(emptyCache.Items) != 0 || spy.listDirCount() != 0 {
		t.Fatalf("expected cache miss with 0 storage calls, got %+v calls=%d", emptyCache, spy.listDirCount())
	}

	// 2. Live fetch populates cache.
	live, err := eng.ListInboxEntries(ctx, "")
	if err != nil {
		t.Fatalf("ListInboxEntries error = %v", err)
	}
	if live.Cached || len(live.Items) != 2 || spy.listDirCount() == 0 {
		t.Fatalf("unexpected live fetch: cached=%v len=%d calls=%d", live.Cached, len(live.Items), spy.listDirCount())
	}

	// 3. Subsequent CacheOnly read hits cache with 0 cloud calls, merges new SQLite reviews,
	//    and recomputes Settling when clock advances past SettleMinutes.
	if _, err := eng.DismissInboxItems(ctx, []InboxTargetItem{{
		SourceID:   dJav,
		SourceName: "SSIS-816",
		InboxRef:   "/dl/jav",
		RouteHint:  "jav",
		IsDir:      true,
	}}); err != nil {
		t.Fatalf("DismissInboxItems error = %v", err)
	}
	now = now.Add(15 * time.Minute)
	spy.resetListDirHistory()

	cachedAll, err := eng.ListInboxEntriesWithOptions(ctx, "", InboxListOptions{CacheOnly: true})
	if err != nil {
		t.Fatalf("CacheOnly(hit) error = %v", err)
	}
	if !cachedAll.Cached || len(cachedAll.Items) != 2 || spy.listDirCount() != 0 {
		t.Fatalf("expected cache hit with 0 calls, got cached=%v len=%d calls=%d", cachedAll.Cached, len(cachedAll.Items), spy.listDirCount())
	}
	for _, it := range cachedAll.Items {
		if it.SourceID == dCn && it.Settling {
			t.Fatalf("expected Settling recomputed to false after advancing clock, got %+v", it)
		}
		if it.SourceID == dJav && it.ReviewStatus != "dismissed" {
			t.Fatalf("expected fresh dismissed review attached on cached read, got %+v", it)
		}
	}

	// 4. Route-filtered cache read slices the cached "all" snapshot with 0 cloud calls.
	cachedJav, err := eng.ListInboxEntriesWithOptions(ctx, "jav", InboxListOptions{CacheOnly: true})
	if err != nil || !cachedJav.Cached || len(cachedJav.Items) != 1 || cachedJav.Items[0].SourceID != dJav || spy.listDirCount() != 0 {
		t.Fatalf("unexpected route cache hit: res=%+v err=%v calls=%d", cachedJav, err, spy.listDirCount())
	}

	// 5. Children cache reuses listing on second PreferCache call with 0 cloud calls.
	ch1, err := eng.ListInboxChildrenWithOptions(ctx, dCn, InboxListOptions{PreferCache: true})
	if err != nil || ch1.Cached || len(ch1.Items) != 1 {
		t.Fatalf("first children fetch failed: res=%+v err=%v", ch1, err)
	}
	spy.resetListDirHistory()
	ch2, err := eng.ListInboxChildrenWithOptions(ctx, dCn, InboxListOptions{PreferCache: true})
	if err != nil || !ch2.Cached || len(ch2.Items) != 1 || spy.listDirCount() != 0 {
		t.Fatalf("expected cached children with 0 calls, got res=%+v err=%v calls=%d", ch2, err, spy.listDirCount())
	}

	// 6. Live Organize prunes the organized source_id from inbox cache and returns ApprovedSourceIDs.
	orgRes, err := eng.OrganizeInboxItems(ctx, []InboxTargetItem{{
		SourceID:   dCn,
		SourceName: "测试国产缓存片",
		InboxRef:   "/dl",
		RouteHint:  "mixed",
		IsDir:      true,
		Mtime:      settlingMtime,
	}}, false, false)
	if err != nil || !orgRes.OK || orgRes.Approved != 1 || !slices.Equal(orgRes.ApprovedSourceIDs, []string{dCn}) {
		t.Fatalf("OrganizeInboxItems failed: res=%+v err=%v", orgRes, err)
	}
	spy.resetListDirHistory()
	afterPrune, err := eng.ListInboxEntriesWithOptions(ctx, "", InboxListOptions{CacheOnly: true})
	if err != nil || !afterPrune.Cached || len(afterPrune.Items) != 1 || afterPrune.Items[0].SourceID != dJav || spy.listDirCount() != 0 {
		t.Fatalf("expected organized item pruned from cache, got res=%+v err=%v calls=%d", afterPrune, err, spy.listDirCount())
	}

	// 7. Changing inbox configuration automatically invalidates cache.
	cfg.MixedInbox = "/dl-new"
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig(changed) error = %v", err)
	}
	afterCfgChange, err := eng.ListInboxEntriesWithOptions(ctx, "", InboxListOptions{CacheOnly: true})
	if err != nil || afterCfgChange.Cached || afterCfgChange.RefreshedAt != 0 || spy.listDirCount() != 0 {
		t.Fatalf("expected cache invalidated after config change, got res=%+v err=%v calls=%d", afterCfgChange, err, spy.listDirCount())
	}
}
