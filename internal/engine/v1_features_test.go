package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func saveEngineTestConfig(t *testing.T, database *db.DB, ms *mockStorage, modify func(*config.AppConfig)) config.AppConfig {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.Backend = ms.backend
	if ms.backend == config.Backend115 {
		cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
	} else {
		cfg.Cd2Address = "http://127.0.0.1:19798"
		cfg.Cd2Token = "tok"
	}
	cfg.CnInbox = "/inbox/cn"
	cfg.CnLibrary = "/library/cn"
	cfg.JavInbox = "/inbox/jav"
	cfg.JavLibrary = "/library/jav"
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.SettleMinutes = 0
	cfg.Cover.Enabled = false
	if modify != nil {
		modify(&cfg)
	}
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}
	return cfg
}

func TestV1_TradToSimpAliasesAndQuality(t *testing.T) {
	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	inboxID := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/cn")
	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Words.NormalizeSimplified = true
	})

	if _, err := database.UpsertTitleAlias(context.Background(), "國產精選", "国产精品"); err != nil {
		t.Fatalf("UpsertTitleAlias error = %v", err)
	}

	const mb = 1024 * 1024
	ms.addFile(inboxID, "國產精選 第01集 1080p HEVC.mp4", 42*mb, 100)

	now := time.Unix(1700000000, 0)
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// 1. Sandbox reflects traditional->simplified + alias
	sb, err := eng.TestSandbox(context.Background(), []string{"國產精選 1080p.mp4"}, "cn", false)
	if err != nil || len(sb) != 1 {
		t.Fatalf("TestSandbox err=%v len=%d", err, len(sb))
	}
	if sb[0].CleanTitle != "国产精品" {
		t.Fatalf("sandbox clean_title = %q, want 国产精品", sb[0].CleanTitle)
	}

	// 2. Live RunOnce ingests with normalized title, increments alias hits, and stores size/quality/fingerprint
	dry := false
	rec, err := eng.RunOnce(context.Background(), &dry, "manual")
	if err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if rec.CnCount != 1 {
		t.Fatalf("CnCount = %d, want 1", rec.CnCount)
	}

	items, _, err := database.QueryHistory(context.Background(), db.HistoryFilter{MediaType: "cn", Action: "ingested"})
	if err != nil || len(items) != 1 {
		t.Fatalf("QueryHistory err=%v len=%d", err, len(items))
	}
	got := items[0]
	if got.FileSize != 42*mb {
		t.Fatalf("FileSize = %d, want %d", got.FileSize, 42*mb)
	}
	if got.QualityTier != "1080p" {
		t.Fatalf("QualityTier = %q, want 1080p", got.QualityTier)
	}
	if got.Fingerprint == "" {
		t.Fatalf("expected non-empty Fingerprint")
	}
	q := cleaner.UnmarshalQualityJSON(got.QualityJSON)
	if !strings.EqualFold(q.Codec, "hevc") || q.Tier != "1080p" {
		t.Fatalf("unexpected QualityJSON: %+v", q)
	}

	aliases, err := database.ListTitleAliases(context.Background())
	if err != nil || len(aliases) != 1 || aliases[0].Hits < 1 {
		t.Fatalf("expected alias hits >= 1, got %+v (err=%v)", aliases, err)
	}
}

func TestV1_BlockedSourcePoliciesAndBlockReviewSource(t *testing.T) {
	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	inboxID := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/cn")
	const mb = 1024 * 1024
	fSkip := ms.addFile(inboxID, "[BlockedTag] 跳过测试 720p.mp4", 10*mb, 100)

	now := time.Unix(1700000000, 0)
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// Policy = skip -> history skipped, review queue empty, file stays in inbox
	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Words.BlockedSources = []string{"BlockedTag"}
		c.Engine.BlockedSourcePolicy = config.BlockedPolicySkip
	})
	dry := false
	rec, err := eng.RunOnce(context.Background(), &dry, "manual")
	if err != nil {
		t.Fatalf("RunOnce(skip) error = %v", err)
	}
	if rec.SkippedCount != 1 || rec.ReviewCount != 0 || !ms.exists(fSkip) {
		t.Fatalf("expected skip policy to leave file untouched: rec=%+v exists=%v", rec, ms.exists(fSkip))
	}

	// Policy = review -> ScanToWorkbench routes to review_queue
	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Words.BlockedSources = []string{"BlockedTag"}
		c.Engine.BlockedSourcePolicy = config.BlockedPolicyReview
	})
	scanned, pending, err := eng.ScanToWorkbench(context.Background())
	if err != nil || scanned != 1 || len(pending) != 1 {
		t.Fatalf("ScanToWorkbench err=%v scanned=%d pending=%d", err, scanned, len(pending))
	}
	if !strings.Contains(pending[0].Reason, "命中屏蔽来源") {
		t.Fatalf("unexpected review reason: %q", pending[0].Reason)
	}

	// Insert another review item with explicit domain tag and test BlockReviewSource
	ms.addFile(inboxID, "[newgroup.com] 拉黑测试 1080p.mp4", 15*mb, 100)
	_, pending, err = eng.ScanToWorkbench(context.Background())
	if err != nil {
		t.Fatalf("ScanToWorkbench #2 error = %v", err)
	}
	var targetID int64
	for _, p := range pending {
		if strings.Contains(p.SourceName, "newgroup.com") {
			targetID = p.ID
			break
		}
	}
	if targetID == 0 {
		t.Fatalf("expected pending item for newgroup.com")
	}

	src, blocked, err := eng.BlockReviewSource(context.Background(), targetID, "")
	if err != nil {
		t.Fatalf("BlockReviewSource error = %v", err)
	}
	if src != "newgroup.com" {
		t.Fatalf("extracted source = %q, want newgroup.com", src)
	}
	if len(blocked) != 2 {
		t.Fatalf("blocked sources = %v, want 2 entries", blocked)
	}
	gotRev, _ := database.GetReviewItem(context.Background(), targetID)
	if gotRev.Status != "dismissed" {
		t.Fatalf("expected dismissed review status, got %q", gotRev.Status)
	}
}

func TestV1_CNManualTitleLearnReplayAndNFO(t *testing.T) {
	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	inboxID := ms.ensurePath("/inbox/cn")
	ms.ensurePath("/library/cn")
	strmRoot := filepath.Join(t.TempDir(), "strm")

	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Cover.GenerateNfo = true
		c.Cover.LocalStrmRoot = strmRoot
	})

	const mb = 1024 * 1024
	vidID := ms.addFile(inboxID, "[广告站] 原始标题 [水印词] 2024-05-01 1080p.mp4", 20*mb, 100)

	now := time.Unix(1700000000, 0)
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	_, pending, err := eng.ScanToWorkbench(context.Background())
	if err != nil || len(pending) != 1 {
		t.Fatalf("ScanToWorkbench err=%v len=%d", err, len(pending))
	}

	// Rescrape with manual title on CN item -> saves ManualTitle + triggers LearnEvent + LearnCandidate
	updated, err := eng.RescrapeReviewItemWithOptions(context.Background(), pending[0].ID, "", "cn", "", "", "精准人工标题")
	if err != nil {
		t.Fatalf("RescrapeReviewItemWithOptions error = %v", err)
	}
	if updated.ManualTitle != "精准人工标题" {
		t.Fatalf("ManualTitle = %q, want 精准人工标题", updated.ManualTitle)
	}
	if !strings.HasSuffix(updated.PreviewTargetDir, "/精准人工标题") {
		t.Fatalf("PreviewTargetDir = %q", updated.PreviewTargetDir)
	}

	events, err := database.ListLearnEvents(context.Background(), 10)
	if err != nil || len(events) != 1 {
		t.Fatalf("ListLearnEvents err=%v len=%d", err, len(events))
	}
	cands, err := database.ListLearnCandidates(context.Background(), "pending", 1)
	if err != nil || len(cands) == 0 {
		t.Fatalf("expected non-empty LearnCandidates, err=%v", err)
	}

	// Approve live -> uses manual title & generates CN movie.nfo
	hist, err := eng.ApproveReviewItem(context.Background(), updated.ID, false)
	if err != nil {
		t.Fatalf("ApproveReviewItem error = %v", err)
	}
	if ms.exists(vidID) {
		t.Fatalf("expected source video moved out of inbox")
	}
	if hist.JavTitle != "精准人工标题" {
		t.Fatalf("hist.JavTitle = %q, want 精准人工标题", hist.JavTitle)
	}
	hasNFO := false
	for _, kf := range hist.KeptFiles {
		if kf == "movie.nfo" {
			hasNFO = true
			break
		}
	}
	if !hasNFO {
		t.Fatalf("expected movie.nfo in KeptFiles, got %v", hist.KeptFiles)
	}
	if _, err := os.Stat(filepath.Join(strmRoot, "精准人工标题", "movie.nfo")); err != nil {
		t.Fatalf("expected local STRM movie.nfo: %v", err)
	}

	// Replay CN words with draft word list -> reports change
	draft := config.DefaultWords()
	draft.AdWords = append(draft.AdWords, "原始")
	replay, err := eng.ReplayCNWords(context.Background(), 50, &draft)
	if err != nil {
		t.Fatalf("ReplayCNWords error = %v", err)
	}
	if replay.Total != 1 || replay.Changed != 1 {
		t.Fatalf("unexpected replay summary: %+v", replay)
	}

	// Accept & Reject learn candidates
	if err := eng.AcceptLearnCandidate(context.Background(), cands[0].ID); err != nil {
		t.Fatalf("AcceptLearnCandidate error = %v", err)
	}
	if len(cands) > 1 {
		if err := eng.RejectLearnCandidate(context.Background(), cands[1].ID); err != nil {
			t.Fatalf("RejectLearnCandidate error = %v", err)
		}
	}
	afterCfg, _ := database.LoadConfig(context.Background())
	foundToken := false
	for _, w := range append(append([]string(nil), afterCfg.Words.AdWords...), afterCfg.Words.BracketHints...) {
		if strings.EqualFold(w, cands[0].Token) {
			foundToken = true
			break
		}
	}
	if !foundToken {
		t.Fatalf("accepted candidate %q not persisted to words", cands[0].Token)
	}
}

func TestV1_DuplicatesScanResolveAndIntercept(t *testing.T) {
	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	inboxID := ms.ensurePath("/inbox/cn")
	libID := ms.ensurePath("/library/cn")
	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Engine.DuplicateIntercept = true
	})

	dir720 := ms.addDir(libID, "蜜桃影像 720", 100)
	f720 := ms.addFile(dir720, "蜜桃影像.mp4", 100*1024*1024, 100)
	dir1080 := ms.addDir(libID, "蜜桃影像 1080", 100)
	f1080 := ms.addFile(dir1080, "蜜桃影像.mp4", 500*1024*1024, 100)

	h720 := &db.HistoryItem{
		RunID: 1, Ts: 100, MediaType: "cn", Action: "ingested",
		OriginalName: "蜜桃影像 720p.mp4", JavTitle: "蜜桃影像",
		TargetDir: "/library/cn/蜜桃影像 720", TargetDirID: dir720, PrimaryFileID: f720,
		FileSize: 100 * 1024 * 1024, QualityTier: "720p", Fingerprint: "cn:蜜桃影像:",
	}
	h1080 := &db.HistoryItem{
		RunID: 2, Ts: 200, MediaType: "cn", Action: "ingested",
		OriginalName: "蜜桃影像 1080p.mp4", JavTitle: "蜜桃影像",
		TargetDir: "/library/cn/蜜桃影像 1080", TargetDirID: dir1080, PrimaryFileID: f1080,
		FileSize: 500 * 1024 * 1024, QualityTier: "1080p", Fingerprint: "cn:蜜桃影像:",
	}
	for _, h := range []*db.HistoryItem{h720, h1080} {
		h.KeptFiles = []string{"蜜桃影像.mp4"}
		seedDuplicateHistory(t, database, ms, h)
	}

	now := time.Unix(1700000000, 0)
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	cnt, err := eng.ScanDuplicates(context.Background())
	if err != nil || cnt != 1 {
		t.Fatalf("ScanDuplicates err=%v cnt=%d", err, cnt)
	}
	groups, err := eng.ListDuplicateGroups(context.Background(), "pending")
	if err != nil || len(groups) != 1 {
		t.Fatalf("ListDuplicateGroups err=%v len=%d", err, len(groups))
	}
	grp := groups[0]
	if grp.RecommendedID != h1080.ID || len(grp.Records) != 2 {
		t.Fatalf("unexpected recommended=%d records=%d", grp.RecommendedID, len(grp.Records))
	}

	// Guard: cannot delete all versions
	if _, _, err := eng.ResolveDuplicateGroup(context.Background(), grp.ID, "keep_selected", nil); err == nil {
		t.Fatalf("expected error when keep_ids is empty")
	}
	if _, _, err := eng.ResolveDuplicateGroup(context.Background(), grp.ID, "keep_selected", []int64{999999}); err == nil {
		t.Fatalf("expected error for foreign keep_id")
	}

	// Keep 1080p -> deletes 720p
	deleted, errs, err := eng.ResolveDuplicateGroup(context.Background(), grp.ID, "keep_selected", []int64{h1080.ID})
	if err != nil || len(errs) != 0 || deleted != 1 {
		t.Fatalf("ResolveDuplicateGroup err=%v errs=%v deleted=%d", err, errs, deleted)
	}
	if ms.exists(dir720) || !ms.exists(dir1080) {
		t.Fatalf("expected dir720 deleted and dir1080 preserved")
	}
	got720, _ := database.GetHistory(context.Background(), h720.ID)
	if got720.Action != "deleted_dup" {
		t.Fatalf("expected h720 action=deleted_dup, got %q", got720.Action)
	}

	// Pre-ingest duplicate intercept when matching 1080p arrives in inbox
	const mb = 1024 * 1024
	ms.addFile(inboxID, "蜜桃影像.mp4", 50*mb, 300)
	dry := false
	rec, err := eng.RunOnce(context.Background(), &dry, "manual")
	if err != nil {
		t.Fatalf("RunOnce duplicate intercept error = %v", err)
	}
	if rec.ReviewCount != 1 || rec.CnCount != 0 {
		t.Fatalf("expected duplicate intercept to enqueue review: %+v", rec)
	}
	pending, _ := database.ListReviewItems(context.Background(), "pending")
	if len(pending) != 1 || !strings.Contains(pending[0].Reason, "命中库内疑似重复") {
		t.Fatalf("unexpected intercept review item: %+v", pending)
	}
}

func TestV1_RewashAndRollbackBothBackends(t *testing.T) {
	for _, backend := range []string{config.BackendCD2, config.Backend115} {
		t.Run(backend, func(t *testing.T) {
			database := newTestDB(t)
			ms := newMockStorage(backend)
			ms.strictMissingDirs = true
			inboxID := ms.ensurePath("/inbox/cn")
			ms.ensurePath("/library/cn")
			ms.ensurePath("/inbox/jav")
			ms.ensurePath("/library/jav")
			strmRoot := filepath.Join(t.TempDir(), "strm")

			saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
				c.Cover.LocalStrmRoot = strmRoot
				c.Words.AdWords = []string{"广告词"}
			})

			const mb = 1024 * 1024
			srcDirID := ms.addDir(inboxID, "[广告词] 测试影片 1080p", 100)
			vidID := ms.addFile(srcDirID, "raw_movie.mp4", 30*mb, 100)

			now := time.Unix(1700000000, 0)
			eng := New(database, NewHub(),
				WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
				WithNowFunc(func() time.Time { return now }),
				WithOpDelayOverride(0, 0),
			)

			dry := false
			rec, err := eng.RunOnce(context.Background(), &dry, "manual")
			if err != nil || rec.CnCount != 1 {
				t.Fatalf("RunOnce(%s) err=%v rec=%+v", backend, err, rec)
			}

			actions, err := database.ListRunActions(context.Background(), rec.ID)
			if err != nil || len(actions) < 3 {
				t.Fatalf("expected >= 3 run_actions (mkdir,rename,move), got %d err=%v", len(actions), err)
			}

			// Rewash preview after adding alias rule
			_, _ = database.UpsertTitleAlias(context.Background(), "测试影片", "标准影片")
			prev, err := eng.RewashPreview(context.Background(), "")
			if err != nil || prev.WillRename != 1 || len(prev.Items) != 1 {
				t.Fatalf("RewashPreview(%s) err=%v prev=%+v", backend, err, prev)
			}

			// Create dummy local STRM file to verify RenameLocalStrmDir
			oldStrmDir := filepath.Join(strmRoot, "测试影片")
			_ = os.MkdirAll(oldStrmDir, 0o755)
			_ = os.WriteFile(filepath.Join(oldStrmDir, "测试影片.strm"), []byte("x"), 0o644)

			execRes, err := eng.RewashExecute(context.Background(), "", []RewashExecuteItem{{
				HistoryID: prev.Items[0].HistoryID,
				DirID:     prev.Items[0].DirID,
				OldDir:    prev.Items[0].OldDir,
				NewDir:    prev.Items[0].NewDir,
			}})
			if err != nil || !execRes.OK || execRes.Renamed != 1 {
				t.Fatalf("RewashExecute(%s) err=%v res=%+v", backend, err, execRes)
			}
			if _, statErr := os.Stat(filepath.Join(strmRoot, "标准影片", "标准影片.strm")); statErr != nil {
				t.Fatalf("expected STRM dir and inner .strm renamed: %v", statErr)
			}
			childrenAfterRewash := ms.listChildrenByPath("/library/cn/标准影片")
			if len(childrenAfterRewash) != 1 || childrenAfterRewash[0].name != "标准影片.mp4" {
				t.Fatalf("expected cloud inner video renamed to 标准影片.mp4, got %+v", childrenAfterRewash)
			}

			// Now test Rollback on a fresh live run
			freshDir := ms.addDir(inboxID, "待回滚影片", 200)
			freshVid := ms.addFile(freshDir, "origin_name.mp4", 25*mb, 200)
			_ = vidID
			rec2, err := eng.RunOnce(context.Background(), &dry, "manual")
			if err != nil || rec2.CnCount != 1 {
				t.Fatalf("RunOnce #2 (%s) err=%v rec=%+v", backend, err, rec2)
			}
			if ms.exists(freshVid) && backend == config.BackendCD2 {
				t.Fatalf("expected fresh CD2 file moved out of inbox")
			}

			rb, err := eng.RollbackRun(context.Background(), rec2.ID)
			if err != nil {
				t.Fatalf("RollbackRun(%s) err=%v", backend, err)
			}
			if !rb.OK || rb.Reverted == 0 || rb.Note == "" {
				t.Fatalf("unexpected rollback result(%s): %+v", backend, rb)
			}
			if !ms.exists("/inbox/cn/待回滚影片/origin_name.mp4") && backend == config.BackendCD2 {
				t.Fatalf("expected CD2 file restored to /inbox/cn/待回滚影片/origin_name.mp4")
			}
			if backend == config.Backend115 {
				ms.mu.Lock()
				n := ms.nodes[freshVid]
				ms.mu.Unlock()
				if n == nil || n.name != "origin_name.mp4" {
					t.Fatalf("expected 115 node renamed back to origin_name.mp4, got %+v", n)
				}
			}

			// Re-running RollbackRun must be idempotent
			rb2, err := eng.RollbackRun(context.Background(), rec2.ID)
			if err != nil || rb2.Reverted != 0 {
				t.Fatalf("second RollbackRun should revert 0, got %+v err=%v", rb2, err)
			}
		})
	}
}

func TestV1_DeadlinksEmbyNotifyBackoffAndTgPoller(t *testing.T) {
	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	libID := ms.ensurePath("/library/cn")
	ms.ensurePath("/inbox/cn")
	strmRoot := filepath.Join(t.TempDir(), "strm")

	// Mock Emby + Notify + Telegram Poller HTTP servers
	var (
		refreshCalls atomic.Int32
		webhookCalls atomic.Int32
		approveCalls atomic.Int32
	)
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "/System/Info"):
			_, _ = w.Write([]byte(`{"ServerName":"TestEmby","Version":"4.8.0"}`))
		case strings.Contains(r.URL.Path, "/Library/Media/Updated"):
			refreshCalls.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case strings.Contains(r.URL.Path, "/Items"):
			_, _ = w.Write([]byte(`{"Items":[{"Id":"e1","Name":"在库影片","Path":"/emby/cn/在库影片/在库影片.mp4"}]}`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(embySrv.Close)

	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			if approveCalls.CompareAndSwap(0, 1) {
				_, _ = w.Write([]byte(`{"ok":true,"result":[{"update_id":10,"message":{"message_id":2,"chat":{"id":12345},"text":"/dismiss 999"}}]}`))
			} else {
				time.Sleep(15 * time.Millisecond)
				_, _ = w.Write([]byte(`{"ok":true,"result":[]}`))
			}
		case strings.HasSuffix(r.URL.Path, "/webhook"):
			webhookCalls.Add(1)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	t.Cleanup(tgSrv.Close)

	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Cover.LocalStrmRoot = strmRoot
		c.Engine.CrossRunBackoff = true
		c.Engine.BackoffMaxMultiplier = 4
		c.Emby.Enabled = true
		c.Emby.BaseURL = embySrv.URL
		c.Emby.APIKey = "emby-key"
		c.Emby.PathMappings = []config.PathMapping{{CloudPrefix: "/library/cn", EmbyPrefix: "/emby/cn"}}
		c.Emby.RefreshDelaySec = 0
		c.Emby.VerifyDelayMin = 0
		c.Notify.Enabled = true
		c.Notify.NotifyOnSuccess = true
		c.Notify.NotifyOnError = true
		c.Notify.WebhookEnabled = true
		c.Notify.WebhookURL = tgSrv.URL + "/webhook"
		c.Notify.TelegramEnabled = true
		c.Notify.TelegramBotToken = "bot-tok"
		c.Notify.TelegramChatID = "12345"
		c.Notify.TelegramBaseURL = tgSrv.URL
		c.Notify.TelegramPollingEnabled = true
		c.Notify.TelegramAllowedChatIDs = []string{"12345"}
	})

	dirOK := ms.addDir(libID, "在库影片", 100)
	fOK := ms.addFile(dirOK, "在库影片.mp4", 1024, 100)
	dirMiss := ms.addDir(libID, "失联影片", 100)
	_ = os.MkdirAll(filepath.Join(strmRoot, "失联影片"), 0o755)
	hOK := &db.HistoryItem{RunID: 1, Ts: 100, MediaType: "cn", Action: "ingested", OriginalName: "在库影片.mp4", JavTitle: "在库影片", TargetDir: "/library/cn/在库影片", TargetDirID: dirOK, PrimaryFileID: fOK}
	hMiss := &db.HistoryItem{RunID: 1, Ts: 101, MediaType: "cn", Action: "ingested", OriginalName: "失联影片.mp4", JavTitle: "失联影片", TargetDir: "/library/cn/失联影片", TargetDirID: dirMiss, PrimaryFileID: "/library/cn/失联影片/deleted.mp4"}
	_ = database.InsertHistory(context.Background(), hOK)
	_ = database.InsertHistory(context.Background(), hMiss)

	now := time.Unix(1700000000, 0)
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// Start/Stop lifecycle + tgPoller
	eng.Start(context.Background())
	time.Sleep(50 * time.Millisecond)
	eng.NotifyConfigChanged()
	eng.Stop()

	// Deadlink scan + overview + clean
	scanRes, err := eng.ScanDeadLinks(context.Background(), 10)
	if err != nil || scanRes.Checked != 2 || scanRes.Missing != 1 {
		t.Fatalf("ScanDeadLinks err=%v res=%+v", err, scanRes)
	}
	ov, err := eng.GetDeadlinksOverview(context.Background())
	if err != nil || ov.CheckedCount != 2 || len(ov.Items) != 1 || ov.Items[0].ID != hMiss.ID {
		t.Fatalf("GetDeadlinksOverview err=%v ov=%+v", err, ov)
	}
	if err := eng.CleanDeadLink(context.Background(), hMiss.ID); err != nil {
		t.Fatalf("CleanDeadLink error = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(strmRoot, "失联影片")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected deadlink local STRM removed, statErr=%v", statErr)
	}

	// Emby Test + Verify
	ok, name, ver, _ := eng.TestEmby(context.Background())
	if !ok || name != "TestEmby" || ver != "4.8.0" {
		t.Fatalf("TestEmby got ok=%v name=%q ver=%q", ok, name, ver)
	}
	vRes, err := eng.VerifyEmbyItems(context.Background(), []int64{hOK.ID}, true)
	if err != nil || vRes.Checked != 1 || vRes.Synced != 1 || refreshCalls.Load() < 1 {
		t.Fatalf("VerifyEmbyItems err=%v res=%+v refresh=%d", err, vRes, refreshCalls.Load())
	}
	st, err := eng.GetEmbyStatus(context.Background())
	if err != nil || !st.Configured || st.Synced != 1 {
		t.Fatalf("GetEmbyStatus err=%v st=%+v", err, st)
	}

	// Verify missing items ARE re-checked when VerifyEmbyItems is called with empty historyIDs
	// (no more "检查 0 条"), and multi-video collections match via STRM tail + kept video stems even without PathMappings.
	hMissing := &db.HistoryItem{
		Ts:           now.Unix() + 10,
		Action:       "ingested",
		MediaType:    "onlyfans",
		OriginalName: "玩偶",
		JavTitle:     "玩偶",
		TargetDir:    "/115open/kurakeep/media/OnlyFans/玩偶",
		KeptFiles:    []string{"01.mp4", "睡衣特辑/日理万机女房东.mp4"},
		EmbyStatus:   "missing",
	}
	if err := database.InsertHistory(context.Background(), hMissing); err != nil {
		t.Fatalf("InsertHistory missing item: %v", err)
	}
	embyRecheckSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/Items" && r.URL.Query().Get("SearchTerm") == "日理万机女房东" {
			_, _ = w.Write([]byte(`{"Items":[{"Id":"emby-recheck-1","Name":"日理万机女房东","Type":"Movie","Path":"/strm/OnlyFans/玩偶/睡衣特辑/日理万机女房东.strm"}],"TotalRecordCount":1}`))
			return
		}
		_, _ = w.Write([]byte(`{"Items":[],"TotalRecordCount":0}`))
	}))
	defer embyRecheckSrv.Close()

	cfgRecheck, _ := database.LoadConfig(context.Background())
	cfgRecheck.Categories = append(cfgRecheck.Categories, config.CategoryConfig{
		ID:         "onlyfans",
		Name:       "OnlyFans",
		Enabled:    true,
		Pipeline:   config.PipelineClean,
		InboxDir:   "/115open/kurakeep/download/OnlyFans",
		LibraryDir: "/115open/kurakeep/media/OnlyFans",
	})
	cfgRecheck.Emby.BaseURL = embyRecheckSrv.URL
	cfgRecheck.Emby.PathMappings = nil // Deliberately omit PathMappings
	if err := database.SaveConfig(context.Background(), cfgRecheck); err != nil {
		t.Fatalf("SaveConfig recheck: %v", err)
	}

	vRes2, err := eng.VerifyEmbyItems(context.Background(), nil, false)
	if err != nil || vRes2.Checked != 1 || vRes2.Synced != 1 || vRes2.Missing != 0 {
		t.Fatalf("expected missing item re-checked & synced without PathMappings, got res=%+v err=%v", vRes2, err)
	}
	updatedMissing, err := database.GetHistory(context.Background(), hMissing.ID)
	if err != nil || updatedMissing.EmbyStatus != "synced" || updatedMissing.EmbyItemID != "emby-recheck-1" {
		t.Fatalf("expected history updated to synced/emby-recheck-1, got %+v err=%v", updatedMissing, err)
	}

	// Verify JAV item whose Emby Name comes from movie.nfo <title> (without JAV number) matches cleanly.
	const javNfoTitle = "昏●ドラッグを飲まされ裸で助けを求めてきた社長の娘を追撃レ×プ 桃尻かなめ"
	hJavMissing := &db.HistoryItem{
		Ts:           now.Unix() + 20,
		Action:       "ingested",
		MediaType:    "jav",
		OriginalName: "fsdss-281_LTX_A2.mp4",
		JavNumber:    "FSDSS-281",
		JavTitle:     javNfoTitle,
		TargetDir:    "/115open/kurakeep/media/日区/多人/FSDSS-281 " + javNfoTitle,
		KeptFiles:    []string{"FSDSS-281.mp4"},
		EmbyStatus:   "missing",
	}
	if err := database.InsertHistory(context.Background(), hJavMissing); err != nil {
		t.Fatalf("InsertHistory jav missing item: %v", err)
	}
	embyJavSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/Items" && r.URL.Query().Get("SearchTerm") == javNfoTitle {
			_, _ = w.Write([]byte(`{"Items":[{"Id":"emby-jav-281","Name":"` + javNfoTitle + `","Type":"Movie","Path":"/strm/日区/多人/FSDSS-281 ` + javNfoTitle + `/FSDSS-281.strm"}],"TotalRecordCount":1}`))
			return
		}
		_, _ = w.Write([]byte(`{"Items":[],"TotalRecordCount":0}`))
	}))
	defer embyJavSrv.Close()

	cfgJav, _ := database.LoadConfig(context.Background())
	cfgJav.Emby.BaseURL = embyJavSrv.URL
	cfgJav.Emby.PathMappings = []config.PathMapping{{CloudPrefix: "/115open/kurakeep/media", EmbyPrefix: "/strm"}}
	if err := database.SaveConfig(context.Background(), cfgJav); err != nil {
		t.Fatalf("SaveConfig jav recheck: %v", err)
	}
	vRes3, err := eng.VerifyEmbyItems(context.Background(), nil, false)
	if err != nil || vRes3.Checked != 1 || vRes3.Synced != 1 || vRes3.Missing != 0 {
		t.Fatalf("expected JAV NFO title item synced, got res=%+v err=%v", vRes3, err)
	}
	updatedJav, err := database.GetHistory(context.Background(), hJavMissing.ID)
	if err != nil || updatedJav.EmbyStatus != "synced" || updatedJav.EmbyItemID != "emby-jav-281" {
		t.Fatalf("expected jav history updated to synced/emby-jav-281, got %+v err=%v", updatedJav, err)
	}

	// TestNotify + Cross-run Risk Backoff + MaintenanceLock
	nOK, nRes, err := eng.TestNotify(context.Background())
	if err != nil || !nOK || len(nRes) == 0 || webhookCalls.Load() < 1 {
		t.Fatalf("TestNotify err=%v ok=%v res=%+v hooks=%d", err, nOK, nRes, webhookCalls.Load())
	}

	cfg, _ := database.LoadConfig(context.Background())
	if mult := eng.loadRiskBackoffMultiplier(context.Background(), cfg); mult != 1 {
		t.Fatalf("initial multiplier = %v, want 1", mult)
	}
	eng.recordRiskBackoffOutcome(context.Background(), cfg, true)
	if mult := eng.loadRiskBackoffMultiplier(context.Background(), cfg); mult != 2 {
		t.Fatalf("streak 1 multiplier = %v, want 2", mult)
	}
	eng.recordRiskBackoffOutcome(context.Background(), cfg, false)
	if mult := eng.loadRiskBackoffMultiplier(context.Background(), cfg); mult != 1 {
		t.Fatalf("reset multiplier = %v, want 1", mult)
	}

	eng.stateMu.Lock()
	eng.running = true
	eng.stateMu.Unlock()
	if err := eng.WithMaintenanceLock(func() error { return nil }); !errors.Is(err, ErrMaintenanceBusy) {
		t.Fatalf("expected ErrMaintenanceBusy while running, got %v", err)
	}
	eng.stateMu.Lock()
	eng.running = false
	eng.stateMu.Unlock()

	// Probe quality merge helper verification
	hProbe := &db.HistoryItem{}
	mergeProbeIntoHistory(hProbe, cleaner.QualityInfo{Codec: "H264"}, &cover.MediaProbeInfo{Width: 3840, Height: 2160, Codec: "hevc", Bitrate: 8000000, Duration: 120})
	if hProbe.QualityTier != "4K" {
		t.Fatalf("expected 4K tier from 2160p probe, got %q", hProbe.QualityTier)
	}
	var pj map[string]any
	_ = json.Unmarshal([]byte(hProbe.QualityJSON), &pj)
	if pj["source"] != "ffprobe" {
		t.Fatalf("expected ffprobe source in quality_json, got %s", hProbe.QualityJSON)
	}
}

type stopRunStorage struct {
	storage.Client
}

func (s *stopRunStorage) ListDir(ctx context.Context, dirID string) ([]storage.Entry, error) {
	return nil, &storage.StopRunError{Message: "风控限流停机"}
}

func TestV1_DeadlinkEarlyStopAndBackoff(t *testing.T) {
	database := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	saveEngineTestConfig(t, database, ms, func(c *config.AppConfig) {
		c.Engine.CrossRunBackoff = true
		c.Engine.BackoffMaxMultiplier = 4
	})
	_ = database.InsertHistory(context.Background(), &db.HistoryItem{
		RunID: 1, Ts: 100, MediaType: "cn", Action: "ingested",
		OriginalName: "v.mp4", JavTitle: "v", TargetDir: "/library/cn/v", TargetDirID: "/library/cn/v",
	})
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) {
			return &stopRunStorage{Client: ms}, nil
		}),
		WithOpDelayOverride(0, 0),
	)
	scanRes, err := eng.ScanDeadLinks(context.Background(), 10)
	if err != nil {
		t.Fatalf("ScanDeadLinks risk stop error = %v", err)
	}
	if !scanRes.StoppedEarly || scanRes.Checked != 0 {
		t.Fatalf("expected StoppedEarly=true, Checked=0; got %+v", scanRes)
	}
	cfg, _ := database.LoadConfig(context.Background())
	if mult := eng.loadRiskBackoffMultiplier(context.Background(), cfg); mult != 2 {
		t.Fatalf("expected backoff multiplier 2 after risk stop, got %v", mult)
	}
}
