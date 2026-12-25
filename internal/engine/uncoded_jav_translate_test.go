package engine

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestUncodedJavGuardAndCleanCategoryTranslation(t *testing.T) {
	now := time.Unix(1700000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	var (
		translateCalls atomic.Int32
		failTranslate  atomic.Bool
		mu             sync.Mutex
		seenUserTexts  []string
	)
	trSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		translateCalls.Add(1)
		if failTranslate.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"upstream failed"}`))
			return
		}
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		userMsg := ""
		for _, m := range req.Messages {
			if m.Role == "user" {
				userMsg = m.Content
			}
		}
		mu.Lock()
		seenUserTexts = append(seenUserTexts, userMsg)
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": "在某次酒会上认识的辣妹姐姐",
					},
				},
			},
		})
	}))
	t.Cleanup(trSrv.Close)

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	javInbox := ms.ensurePath("/downloads/jav")
	cnInbox := ms.ensurePath("/downloads/cn")
	amateurInbox := ms.ensurePath("/downloads/jav_amateur")
	ms.ensurePath("/media/jav")
	ms.ensurePath("/media/cn")
	ms.ensurePath("/media/jav_amateur")

	rawName := "www.98T.la@119[240126]とある飲み会で知り合ったギャルのお姉さんと後日会ってそのままセックスした時の動画です.mp4"
	uncodedID := ms.addFile(javInbox, rawName, 400*1024*1024, settledMtime)
	cnID := ms.addFile(cnInbox, "www.98T.la@糖心Vlog 小猫咪的日常 (4K60帧).mp4", 300*1024*1024, settledMtime)
	amateurAutoID := ms.addFile(amateurInbox, "www.98T.la@[240126]ギャルのお姉さんの動画.mp4", 350*1024*1024, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.JavInbox = "/downloads/jav"
	cfg.CnInbox = "/downloads/cn"
	cfg.JavLibrary = "/media/jav"
	cfg.CnLibrary = "/media/cn"
	cfg.Cover.Enabled = false
	cfg.Engine.DryRun = false
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = true
	cfg.Translator.Provider = config.TranslatorOpenAI
	cfg.Translator.BaseURL = trSrv.URL
	cfg.Translator.APIKey = "sk-test"
	cfg.Translator.Model = "gpt-test"
	cfg.Translator.TargetLang = "zh-CN"
	cfg.Translator.TranslateTitle = true
	cfg.Words.NormalizeSimplified = true

	var amateurPreset config.CategoryConfig
	for _, p := range config.CategoryPresets() {
		if p.ID == "jav_amateur" {
			amateurPreset = p
			break
		}
	}
	if amateurPreset.ID != "jav_amateur" {
		t.Fatal("expected jav_amateur preset in CategoryPresets()")
	}
	amateurPreset.InboxDir = "/downloads/jav_amateur"
	amateurPreset.LibraryDir = "/media/jav_amateur"
	cfg.Categories = append(cfg.Categories, amateurPreset)
	if err := database.SaveConfig(t.Context(), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// 1. Preparing an uncoded JAV file must NOT generate /未知女优/video.mp4 and must reject direct approval.
	prep, err := eng.PrepareInboxItems(t.Context(), []InboxTargetItem{
		{
			SourceID:   uncodedID,
			SourceName: rawName,
			InboxRef:   "/downloads/jav",
			RouteHint:  "jav",
			ForceRoute: true,
			Size:       400 * 1024 * 1024,
			Mtime:      settledMtime,
		},
	}, true)
	if err != nil {
		t.Fatalf("PrepareInboxItems: %v", err)
	}
	if len(prep.Items) != 1 {
		t.Fatalf("expected 1 prepared review item, got %d (errors=%v)", len(prep.Items), prep.Errors)
	}
	rev := prep.Items[0]
	if rev.PreviewTargetDir != "" || strings.Contains(rev.PreviewFilesJSON, "video.mp4") {
		t.Fatalf("uncoded JAV must not preview 未知女优/video.mp4: dir=%q files=%s", rev.PreviewTargetDir, rev.PreviewFilesJSON)
	}
	if _, err := eng.ApproveReviewItemVersion(t.Context(), rev.ID, false, rev.PlanID); err == nil {
		t.Fatal("expected ApproveReviewItemVersion to block unidentified JAV item")
	} else if !strings.Contains(err.Error(), "未识别出日区番号") && !strings.Contains(err.Error(), ErrNoValidSnapshot.Error()) {
		t.Fatalf("unexpected block error: %v", err)
	}
	if !ms.exists(uncodedID) {
		t.Fatal("blocked uncoded JAV source file should remain untouched")
	}

	// 2. Converting the pending uncoded JAV item to jav_amateur cleans & translates title without losing kana/kanji before translation.
	converted, err := eng.RescrapeReviewItemDetailed(t.Context(), rev.ID, ReviewRescrapeOptions{
		MediaType:   "jav_amateur",
		ManualTitle: "",
		PlanID:      rev.PlanID,
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(jav_amateur): %v", err)
	}
	if converted.PreviewTargetDir != "/media/jav_amateur/在某次酒会上认识的辣妹姐姐" {
		t.Fatalf("converted PreviewTargetDir = %q, want /media/jav_amateur/在某次酒会上认识的辣妹姐姐", converted.PreviewTargetDir)
	}
	if !strings.Contains(converted.PreviewFilesJSON, "在某次酒会上认识的辣妹姐姐.mp4") {
		t.Fatalf("converted PreviewFilesJSON = %s, want translated filename", converted.PreviewFilesJSON)
	}
	if translateCalls.Load() != 1 {
		t.Fatalf("expected 1 translation API call, got %d", translateCalls.Load())
	}
	mu.Lock()
	firstPrompt := seenUserTexts[0]
	mu.Unlock()
	if strings.Contains(strings.ToLower(firstPrompt), "98t.la") || strings.Contains(firstPrompt, "240126") {
		t.Fatalf("ad/date noise leaked into translator prompt: %q", firstPrompt)
	}
	if !strings.Contains(firstPrompt, "動画") {
		t.Fatalf("expected original Japanese kanji 動画 preserved before translation, got: %q", firstPrompt)
	}

	// 3. Manual title override on jav_amateur must bypass translation API completely.
	beforeManualCalls := translateCalls.Load()
	manualRes, err := eng.RescrapeReviewItemDetailed(t.Context(), converted.ID, ReviewRescrapeOptions{
		MediaType:   "jav_amateur",
		ManualTitle: "手工定制标题",
		PlanID:      converted.PlanID,
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(manual title): %v", err)
	}
	if translateCalls.Load() != beforeManualCalls {
		t.Fatalf("manual title override should not call translator (calls=%d -> %d)", beforeManualCalls, translateCalls.Load())
	}
	if manualRes.PreviewTargetDir != "/media/jav_amateur/手工定制标题" {
		t.Fatalf("manual PreviewTargetDir = %q", manualRes.PreviewTargetDir)
	}

	// Switch back to automatic translation and approve to move into /media/jav_amateur.
	reTranslated, err := eng.RescrapeReviewItemDetailed(t.Context(), manualRes.ID, ReviewRescrapeOptions{
		MediaType:   "jav_amateur",
		ManualTitle: "",
		PlanID:      manualRes.PlanID,
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(re-translate): %v", err)
	}
	hist, err := eng.ApproveReviewItemVersion(t.Context(), reTranslated.ID, false, reTranslated.PlanID)
	if err != nil {
		t.Fatalf("ApproveReviewItemVersion(jav_amateur): %v", err)
	}
	if hist.TargetDir != "/media/jav_amateur/在某次酒会上认识的辣妹姐姐" {
		t.Fatalf("approved TargetDir = %q", hist.TargetDir)
	}
	gotFiles := testNames(ms.listChildrenByPath("/media/jav_amateur/在某次酒会上认识的辣妹姐姐"))
	if len(gotFiles) != 1 || gotFiles[0] != "在某次酒会上认识的辣妹姐姐.mp4" {
		t.Fatalf("approved files = %v, want [在某次酒会上认识的辣妹姐姐.mp4]", gotFiles)
	}

	// 4. Chinese clean-category titles must skip translator (zero extra calls).
	callsBeforeCN := translateCalls.Load()
	cnPlan, err := buildResourcePlan(t.Context(),
		storage.Entry{ID: cnID, Name: "www.98T.la@糖心Vlog 小猫咪的日常 (4K60帧).mp4", Size: 300 * 1024 * 1024},
		[]storage.Entry{{ID: cnID, Name: "www.98T.la@糖心Vlog 小猫咪的日常 (4K60帧).mp4", Size: 300 * 1024 * 1024}},
		"cn", cfg, nil, nil, planOptions{LiveScrape: true},
	)
	if err != nil {
		t.Fatalf("buildResourcePlan(cn): %v", err)
	}
	if translateCalls.Load() != callsBeforeCN {
		t.Fatalf("Chinese clean title should not invoke translator (calls %d -> %d)", callsBeforeCN, translateCalls.Load())
	}
	if cnPlan.CleanTitle == "" || strings.Contains(strings.ToLower(cnPlan.CleanTitle), "98t") {
		t.Fatalf("unexpected CN CleanTitle: %q", cnPlan.CleanTitle)
	}

	// 5. Translator failure on clean category gracefully degrades to cleaned original title with warning.
	failTranslate.Store(true)
	degradedPlan, err := buildResourcePlan(t.Context(),
		storage.Entry{ID: amateurAutoID, Name: "www.98T.la@[240126]ギャルのお姉さんの動画.mp4", Size: 350 * 1024 * 1024},
		[]storage.Entry{{ID: amateurAutoID, Name: "www.98T.la@[240126]ギャルのお姉さんの動画.mp4", Size: 350 * 1024 * 1024}},
		"jav_amateur", cfg, nil, nil, planOptions{LiveScrape: true},
	)
	if err != nil {
		t.Fatalf("buildResourcePlan(degraded): %v", err)
	}
	if degradedPlan.CleanTitle == "" || strings.Contains(strings.ToLower(degradedPlan.CleanTitle), "98t") {
		t.Fatalf("degraded CleanTitle = %q", degradedPlan.CleanTitle)
	}
	if len(degradedPlan.Warnings) == 0 || !strings.Contains(degradedPlan.Warnings[0], "标题翻译失败") {
		t.Fatalf("expected translation warning on failure, got %v", degradedPlan.Warnings)
	}

	// 6. TestSandbox reflects both uncoded JAV guard and jav_amateur translation.
	failTranslate.Store(false)
	sbJav, err := eng.TestSandbox(t.Context(), []string{rawName}, "jav", true)
	if err != nil {
		t.Fatalf("TestSandbox(jav): %v", err)
	}
	if len(sbJav) != 1 || sbJav[0].TargetPath != "" || !strings.Contains(sbJav[0].ScrapeError, "未识别") {
		t.Fatalf("unexpected sandbox uncoded JAV result: %+v", sbJav)
	}
	sbAmateur, err := eng.TestSandbox(t.Context(), []string{"www.98T.la@[240126]ギャルのお姉さんの動画.mp4"}, "jav_amateur", true)
	if err != nil {
		t.Fatalf("TestSandbox(jav_amateur): %v", err)
	}
	if len(sbAmateur) != 1 || sbAmateur[0].TranslatedTitle != "在某次酒会上认识的辣妹姐姐" || sbAmateur[0].TargetPath != "/media/jav_amateur/在某次酒会上认识的辣妹姐姐/在某次酒会上认识的辣妹姐姐.mp4" {
		t.Fatalf("unexpected sandbox jav_amateur result: %+v", sbAmateur)
	}

	// 7. Legacy snapshot compatibility: a pre-upgrade snapshot that wrote explicit_category_id="jav"
	// with target /media/jav/未知女优/video.mp4 is still blocked from direct approval AND can be converted to jav_amateur.
	legacyID := ms.addFile(javInbox, "www.98T.la@[240127]ギャルのお姉さんの動画.mp4", 320*1024*1024, settledMtime)
	legacyEntry := storage.Entry{ID: legacyID, Name: "www.98T.la@[240127]ギャルのお姉さんの動画.mp4", Size: 320 * 1024 * 1024, Mtime: settledMtime}
	legacyRev := &db.ReviewItem{
		SourceKey:        "cd2:" + legacyID,
		SourceID:         legacyID,
		SourceName:       legacyEntry.Name,
		SourceDir:        "/downloads/jav",
		RouteHint:        "jav",
		DetectedType:     "jav",
		ManualType:       "jav",
		FilesJSON:        mustJSON([]storage.Entry{legacyEntry}),
		PreviewTargetDir: "/media/jav/未知女优",
		PreviewFilesJSON: `["video.mp4"]`,
		Status:           "pending",
	}
	if err := database.UpsertReviewItem(t.Context(), legacyRev); err != nil {
		t.Fatalf("UpsertReviewItem(legacy): %v", err)
	}
	legacySnap := organizePlanSnapshot{
		Version:            planSnapshotVersion,
		TaskKind:           snapshotTaskOrganize,
		Backend:            config.BackendCD2,
		StorageInstanceID:  storageInstanceID(cfg, ms),
		ReviewID:           legacyRev.ID,
		SourceID:           legacyID,
		SourceName:         legacyEntry.Name,
		SourceDir:          "/downloads/jav",
		SourceParentID:     javInbox,
		Files:              []storage.Entry{legacyEntry},
		MediaType:          "jav",
		CategoryID:         "jav",
		ExplicitCategoryID: "jav",
		OrganizeMode:       config.OrganizeModeMove,
		LibDir:             "/media/jav",
		RelDir:             "未知女优",
		TargetDir:          "/media/jav/未知女优",
		Moves:              []fileMovePlan{{Source: legacyEntry, TargetName: "video.mp4"}},
		RulesHash:          computePlanRulesHash(cfg, "jav", "", ""),
	}
	legacySnapRaw, _ := json.Marshal(legacySnap)
	legacyPlanRec := &db.OrganizePlanRecord{
		SourceKey:    legacyRev.SourceKey,
		ReviewID:     legacyRev.ID,
		CategoryID:   "jav",
		OrganizeMode: config.OrganizeModeMove,
		SourcePath:   "/downloads/jav/" + legacyEntry.Name,
		TargetDir:    "/media/jav/未知女优",
		Status:       planStatusPlanned,
		PlanJSON:     string(legacySnapRaw),
	}
	if err := database.SaveOrganizePlan(t.Context(), legacyPlanRec); err != nil {
		t.Fatalf("SaveOrganizePlan(legacy): %v", err)
	}
	if _, err := eng.ApproveReviewItemVersion(t.Context(), legacyRev.ID, false, legacyPlanRec.ID); err == nil {
		t.Fatal("expected legacy uncoded JAV snapshot approval to be blocked")
	}
	legacyConverted, err := eng.RescrapeReviewItemDetailed(t.Context(), legacyRev.ID, ReviewRescrapeOptions{
		MediaType:   "jav_amateur",
		ManualTitle: "",
		PlanID:      legacyPlanRec.ID,
	})
	if err != nil {
		t.Fatalf("expected legacy review item to convert cleanly to jav_amateur, got error: %v", err)
	}
	if legacyConverted.PreviewTargetDir != "/media/jav_amateur/在某次酒会上认识的辣妹姐姐" {
		t.Fatalf("legacyConverted PreviewTargetDir = %q", legacyConverted.PreviewTargetDir)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestSchedulerSkipsUnchangedPendingReview(t *testing.T) {
	now := time.Unix(1700000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	javInbox := ms.ensurePath("/downloads/jav")
	ms.ensurePath("/media/jav")

	rawName := "www.98T.la@119[240126]とある飲み会で知り合ったギャルのお姉さんの動画.restored_iris3.mp4"
	fileID := ms.addFile(javInbox, rawName, 400*1024*1024, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.JavInbox = "/downloads/jav"
	cfg.JavLibrary = "/media/jav"
	cfg.Cover.Enabled = false
	cfg.Engine.DryRun = false
	cfg.Scraper.Enabled = true
	if err := database.SaveConfig(t.Context(), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// 1st scheduled run queues the unidentified item once.
	run1, err := eng.RunOnce(t.Context(), nil, "scheduler")
	if err != nil {
		t.Fatalf("1st scheduler run error: %v", err)
	}
	if run1.EntriesTotal != 1 || run1.ReviewCount != 1 {
		t.Fatalf("1st scheduler run = %+v, want EntriesTotal=1 ReviewCount=1", run1)
	}

	// 2nd scheduled run with unchanged mtime skips the already-pending review item (no repeated churn/warnings).
	now = now.Add(10 * time.Minute)
	run2, err := eng.RunOnce(t.Context(), nil, "scheduler")
	if err != nil {
		t.Fatalf("2nd scheduler run error: %v", err)
	}
	if run2.EntriesTotal != 0 || run2.ReviewCount != 0 {
		t.Fatalf("2nd scheduler run should skip unchanged pending item, got %+v", run2)
	}

	// Manual run still scans pending items so user-triggered retries remain available.
	runManual, err := eng.RunOnce(t.Context(), nil, "manual")
	if err != nil {
		t.Fatalf("manual run error: %v", err)
	}
	if runManual.EntriesTotal != 1 || runManual.ReviewCount != 1 {
		t.Fatalf("manual run should still inspect pending item, got %+v", runManual)
	}

	// Updating source file mtime beyond review UpdatedAt causes scheduler to pick it up again.
	pendingItems, err := database.ListReviewItems(t.Context(), "pending")
	if err != nil || len(pendingItems) != 1 {
		t.Fatalf("ListReviewItems(pending) = (%+v, %v)", pendingItems, err)
	}
	newerMtime := max(now.Add(10*time.Minute).Unix(), pendingItems[0].UpdatedAt+300)
	now = time.Unix(newerMtime+900, 0)
	ms.nodes[fileID].mtime = newerMtime
	run3, err := eng.RunOnce(t.Context(), nil, "scheduler")
	if err != nil {
		t.Fatalf("3rd scheduler run error: %v", err)
	}
	if run3.EntriesTotal != 1 || run3.ReviewCount != 1 {
		t.Fatalf("3rd scheduler run after file mtime bump should rescan, got %+v", run3)
	}
}
