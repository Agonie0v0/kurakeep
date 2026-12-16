package api

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
)

func TestV1API_AuthRequiredOnAllNewRoutes(t *testing.T) {
	env := setupTestEnv(t, "pass123")

	endpoints := [][2]string{
		{http.MethodPost, "/api/review/1/block-source"},
		{http.MethodPost, "/api/sandbox/replay"},
		{http.MethodGet, "/api/learn/candidates"},
		{http.MethodPost, "/api/learn/candidates/1/accept"},
		{http.MethodPost, "/api/learn/candidates/1/reject"},
		{http.MethodGet, "/api/aliases"},
		{http.MethodPost, "/api/aliases"},
		{http.MethodDelete, "/api/aliases/1"},
		{http.MethodPost, "/api/duplicates/scan"},
		{http.MethodGet, "/api/duplicates"},
		{http.MethodPost, "/api/duplicates/1/resolve"},
		{http.MethodPost, "/api/library/rewash/preview"},
		{http.MethodPost, "/api/library/rewash/execute"},
		{http.MethodGet, "/api/deadlinks"},
		{http.MethodPost, "/api/deadlinks/scan"},
		{http.MethodPost, "/api/deadlinks/1/clean"},
		{http.MethodPost, "/api/test/emby"},
		{http.MethodGet, "/api/emby/status"},
		{http.MethodPost, "/api/emby/verify"},
		{http.MethodPost, "/api/test/notify"},
		{http.MethodGet, "/api/runs/1/actions"},
		{http.MethodPost, "/api/runs/1/rollback"},
		{http.MethodGet, "/api/system/backups"},
		{http.MethodPost, "/api/system/backups"},
		{http.MethodGet, "/api/system/backups/test.db/download"},
		{http.MethodPost, "/api/system/backups/test.db/restore"},
		{http.MethodDelete, "/api/system/backups/test.db"},
		{http.MethodGet, "/api/config/export"},
		{http.MethodPost, "/api/config/import"},
	}

	for _, ep := range endpoints {
		resp, _ := env.doJSON(t, ep[0], ep[1], nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s without auth status = %d, want 401", ep[0], ep[1], resp.StatusCode)
		}
	}
}

func TestV1API_HistoryFiltersCSVExportAndSummary(t *testing.T) {
	env := setupTestEnv(t, "pass123")
	env.login(t, "pass123")

	_ = env.db.InsertHistory(context.Background(), &db.HistoryItem{
		RunID: 1, Ts: 100, MediaType: "jav", Action: "ingested",
		OriginalName: "=CMD|'/C calc'!A0.mp4", JavNumber: "SSIS-001", JavSuffix: "-C",
		JavTitle: "+FormulaTitle", TargetDir: "/lib/jav/SSIS-001",
		FileSize: 1024, QualityTier: "1080p", LinkStatus: "missing", EmbyStatus: "synced",
		SuspectReason: "疑似黑屏",
	})
	_ = env.db.InsertHistory(context.Background(), &db.HistoryItem{
		RunID: 2, Ts: 200, MediaType: "cn", Action: "ingested",
		OriginalName: "normal.mp4", JavTitle: "正常影片", TargetDir: "/lib/cn/正常影片",
		FileSize: 512, QualityTier: "720p", LinkStatus: "ok", EmbyStatus: "pending",
	})

	// Query filters
	resp, raw := env.doJSON(t, http.MethodGet, "/api/history?quality=1080p&link_status=missing&emby_status=synced&suspect_only=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("history filter status=%d body=%s", resp.StatusCode, raw)
	}
	var hRes struct {
		Items []db.HistoryItem `json:"items"`
		Total int              `json:"total"`
	}
	_ = json.Unmarshal(raw, &hRes)
	if hRes.Total != 1 || len(hRes.Items) != 1 || hRes.Items[0].JavNumber != "SSIS-001" {
		t.Fatalf("unexpected filtered history: %+v", hRes)
	}

	// Summary includes quality_counts
	resp, raw = env.doJSON(t, http.MethodGet, "/api/library/summary", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("library summary status=%d", resp.StatusCode)
	}
	var sum db.LibrarySummary
	_ = json.Unmarshal(raw, &sum)
	if sum.QualityCounts["1080p"] != 1 || sum.QualityCounts["720p"] != 1 {
		t.Fatalf("unexpected quality_counts: %+v", sum.QualityCounts)
	}

	// CSV export: verify new columns + formula escaping (while JavSuffix remains "-C")
	req, _ := http.NewRequest(http.MethodGet, env.httpTS.URL+"/api/history/export?format=csv", nil)
	csvResp, err := env.client.Do(req)
	if err != nil {
		t.Fatalf("csv export err=%v", err)
	}
	defer csvResp.Body.Close()
	body, _ := io.ReadAll(csvResp.Body)
	body = bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF})
	rows, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
	if err != nil || len(rows) != 3 {
		t.Fatalf("csv read err=%v rows=%d", err, len(rows))
	}
	header := rows[0]
	idxMap := make(map[string]int, len(header))
	for i, col := range header {
		idxMap[col] = i
	}
	for _, wantCol := range []string{"quality_tier", "file_size", "link_status", "emby_status", "suspect_reason"} {
		if _, ok := idxMap[wantCol]; !ok {
			t.Fatalf("missing CSV column %q in %v", wantCol, header)
		}
	}
	// Query returns newest or oldest depending on order; find the SSIS-001 row
	var ssisRow []string
	for _, r := range rows[1:] {
		if r[idxMap["jav_number"]] == "SSIS-001" {
			ssisRow = r
			break
		}
	}
	if ssisRow == nil {
		t.Fatalf("missing SSIS-001 row in CSV")
	}
	if ssisRow[idxMap["original_name"]] != "'=CMD|'/C calc'!A0.mp4" {
		t.Fatalf("formula injection not escaped in original_name: %q", ssisRow[idxMap["original_name"]])
	}
	if ssisRow[idxMap["jav_title"]] != "'+FormulaTitle" {
		t.Fatalf("formula injection not escaped in jav_title: %q", ssisRow[idxMap["jav_title"]])
	}
	if ssisRow[idxMap["jav_suffix"]] != "-C" {
		t.Fatalf("jav_suffix mutated: %q, want -C", ssisRow[idxMap["jav_suffix"]])
	}
	if ssisRow[idxMap["quality_tier"]] != "1080p" || ssisRow[idxMap["suspect_reason"]] != "疑似黑屏" {
		t.Fatalf("unexpected CSV metadata columns: %v", ssisRow)
	}
}

func TestV1API_ConfigBridgeWordsPatchAndConcurrentSave(t *testing.T) {
	env := setupTestEnv(t, "pass123")
	env.login(t, "pass123")

	// Update notify.telegram_allowed_chat_ids using comma string (frontend format)
	resp, raw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"notify": map[string]any{
			"enabled":                   true,
			"telegram_enabled":          true,
			"telegram_allowed_chat_ids": "111, 222; 333",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config string allowed_ids status=%d body=%s", resp.StatusCode, raw)
	}
	var pub struct {
		Notify struct {
			TelegramAllowedChatIDs string `json:"telegram_allowed_chat_ids"`
		} `json:"notify"`
	}
	_ = json.Unmarshal(raw, &pub)
	if pub.Notify.TelegramAllowedChatIDs != "111, 222, 333" {
		t.Fatalf("got telegram_allowed_chat_ids=%q, want '111, 222, 333'", pub.Notify.TelegramAllowedChatIDs)
	}

	// Also accepts array format
	resp, raw = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"notify": map[string]any{
			"telegram_allowed_chat_ids": []string{"444", "555"},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config array allowed_ids status=%d body=%s", resp.StatusCode, raw)
	}
	_ = json.Unmarshal(raw, &pub)
	if pub.Notify.TelegramAllowedChatIDs != "444, 555" {
		t.Fatalf("got telegram_allowed_chat_ids=%q, want '444, 555'", pub.Notify.TelegramAllowedChatIDs)
	}

	// WordsConfigPatch preserves ad_words when updating normalize_simplified
	resp, raw = env.doJSON(t, http.MethodPut, "/api/words", map[string]any{
		"ad_words": []string{"测试广告词"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/words #1 status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodPut, "/api/words", map[string]any{
		"normalize_simplified": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/words #2 status=%d body=%s", resp.StatusCode, raw)
	}
	var gotWords config.WordsConfig
	_ = json.Unmarshal(raw, &gotWords)
	if !gotWords.NormalizeSimplified || len(gotWords.AdWords) != 1 || gotWords.AdWords[0] != "测试广告词" {
		t.Fatalf("partial PUT /api/words failed to preserve AdWords: %+v", gotWords)
	}

	// Concurrent config + words updates must not clobber one another
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		r, b := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
			"jav": map[string]any{"max_title_len": 77},
		})
		if r.StatusCode != http.StatusOK {
			t.Errorf("concurrent PUT /api/config status=%d body=%s", r.StatusCode, b)
		}
	}()
	go func() {
		defer wg.Done()
		r, b := env.doJSON(t, http.MethodPut, "/api/words", map[string]any{
			"blocked_sources": []string{"bad.com"},
		})
		if r.StatusCode != http.StatusOK {
			t.Errorf("concurrent PUT /api/words status=%d body=%s", r.StatusCode, b)
		}
	}()
	wg.Wait()

	finalCfg, _ := env.db.LoadConfig(context.Background())
	if finalCfg.Jav.MaxTitleLen != 77 || len(finalCfg.Words.BlockedSources) != 1 || finalCfg.Words.BlockedSources[0] != "bad.com" {
		t.Fatalf("concurrent update lost changes: MaxTitleLen=%d Blocked=%v", finalCfg.Jav.MaxTitleLen, finalCfg.Words.BlockedSources)
	}
}

func TestV1API_ReviewBlockSourceLearnAliasesAndReplay(t *testing.T) {
	env := setupTestEnv(t, "pass123")
	env.login(t, "pass123")

	env.ms.ensurePath("/inbox/cn")
	env.ms.ensurePath("/library/cn")
	_, _ = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"backend":    "cd2",
		"cn_inbox":   "/inbox/cn",
		"cn_library": "/library/cn",
	})

	rev1 := &db.ReviewItem{
		SourceKey:    "cd2:cn:/inbox/cn/bad",
		SourceDir:    "/inbox/cn",
		SourceID:     "/inbox/cn/bad.mp4",
		SourceName:   "[spamsrc.net] 学习测试 [水印站] 1080p.mp4",
		FilesJSON:    `[{"id":"/inbox/cn/bad.mp4","name":"[spamsrc.net] 学习测试 [水印站] 1080p.mp4","size":209715200}]`,
		RouteHint:    "cn",
		DetectedType: "cn",
		Status:       "pending",
	}
	rev2 := &db.ReviewItem{
		SourceKey:    "cd2:cn:/inbox/cn/blk",
		SourceDir:    "/inbox/cn",
		SourceID:     "/inbox/cn/blk.mp4",
		SourceName:   "[blocked.org] 屏蔽测试.mp4",
		RouteHint:    "cn",
		DetectedType: "cn",
		Status:       "pending",
	}
	_ = env.db.UpsertReviewItem(context.Background(), rev1)
	_ = env.db.UpsertReviewItem(context.Background(), rev2)

	// Rescrape rev1 with manual CN title -> creates learn candidate
	resp, raw := env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/review/%d/rescrape", rev1.ID), map[string]any{
		"type":  "cn",
		"title": "人工标题",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rescrape CN status=%d body=%s", resp.StatusCode, raw)
	}
	var updated db.ReviewItem
	_ = json.Unmarshal(raw, &updated)
	if updated.ManualTitle != "人工标题" {
		t.Fatalf("expected manual_title='人工标题', got %q", updated.ManualTitle)
	}

	// List & Accept/Reject learn candidates
	resp, raw = env.doJSON(t, http.MethodGet, "/api/learn/candidates?status=pending", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET candidates status=%d", resp.StatusCode)
	}
	var candsResp struct {
		Items []db.LearnCandidate `json:"items"`
	}
	_ = json.Unmarshal(raw, &candsResp)
	if len(candsResp.Items) == 0 {
		t.Fatalf("expected learn candidates, got 0")
	}
	resp, _ = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/learn/candidates/%d/accept", candsResp.Items[0].ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("accept candidate status=%d", resp.StatusCode)
	}
	if len(candsResp.Items) > 1 {
		resp, _ = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/learn/candidates/%d/reject", candsResp.Items[1].ID), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("reject candidate status=%d", resp.StatusCode)
		}
	}

	// Block source on rev2
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/review/%d/block-source", rev2.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("block-source status=%d body=%s", resp.StatusCode, raw)
	}
	var blkResp struct {
		OK             bool     `json:"ok"`
		Source         string   `json:"source"`
		BlockedSources []string `json:"blocked_sources"`
	}
	_ = json.Unmarshal(raw, &blkResp)
	if !blkResp.OK || blkResp.Source != "blocked.org" || len(blkResp.BlockedSources) != 1 {
		t.Fatalf("unexpected block-source response: %s", raw)
	}

	// Aliases CRUD
	resp, raw = env.doJSON(t, http.MethodPost, "/api/aliases", map[string]string{
		"pattern":   "旧名称",
		"canonical": "新名称",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/aliases status=%d body=%s", resp.StatusCode, raw)
	}
	var aliasCreate struct {
		Item db.TitleAlias `json:"item"`
	}
	_ = json.Unmarshal(raw, &aliasCreate)
	resp, raw = env.doJSON(t, http.MethodGet, "/api/aliases", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "旧名称") {
		t.Fatalf("GET /api/aliases status=%d body=%s", resp.StatusCode, raw)
	}

	// Sandbox replay on CN history
	_ = env.db.InsertHistory(context.Background(), &db.HistoryItem{
		RunID: 1, Ts: 100, MediaType: "cn", Action: "ingested",
		OriginalName: "旧名称 1080p.mp4", JavTitle: "旧名称", TargetDir: "/library/cn/旧名称",
	})
	resp, raw = env.doJSON(t, http.MethodPost, "/api/sandbox/replay", map[string]any{"limit": 50})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/sandbox/replay status=%d body=%s", resp.StatusCode, raw)
	}
	var replay struct {
		Total   int `json:"total"`
		Changed int `json:"changed"`
		Items   []struct {
			ID       int64  `json:"id"`
			OldTitle string `json:"old_title"`
			NewTitle string `json:"new_title"`
			Changed  bool   `json:"changed"`
		} `json:"items"`
	}
	_ = json.Unmarshal(raw, &replay)
	if replay.Total != 1 || replay.Changed != 1 || replay.Items[0].NewTitle != "新名称" {
		t.Fatalf("unexpected replay result: %+v", replay)
	}

	resp, _ = env.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/aliases/%d", aliasCreate.Item.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /api/aliases status=%d", resp.StatusCode)
	}
}

func TestV1API_GovernanceDuplicatesRewashDeadlinksEmby(t *testing.T) {
	env := setupTestEnv(t, "pass123")
	env.login(t, "pass123")

	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "/System/Info"):
			_, _ = w.Write([]byte(`{"ServerName":"MockEmby","Version":"4.8.1"}`))
		case strings.Contains(r.URL.Path, "/Library/Media/Updated"):
			w.WriteHeader(http.StatusNoContent)
		case strings.Contains(r.URL.Path, "/Items"):
			_, _ = w.Write([]byte(`{"Items":[{"Id":"e1","Name":"测试剧情","Path":"/emby/cn/测试剧情/测试剧情.mp4"}]}`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(embySrv.Close)

	env.ms.ensurePath("/inbox/cn")
	libID := env.ms.ensurePath("/library/cn")
	_, _ = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cn_inbox":    "/inbox/cn",
		"cn_library":  "/library/cn",
		"words":       map[string]any{"ad_words": []string{"旧水印"}},
		"emby": map[string]any{
			"enabled":       true,
			"base_url":      embySrv.URL,
			"api_key":       "k1",
			"path_mappings": []map[string]string{{"cloud_prefix": "/library/cn", "emby_prefix": "/emby/cn"}},
		},
	})

	d1 := env.ms.addDir(libID, "旧水印 测试剧情", 100)
	f1 := env.ms.addFile(d1, "旧水印 测试剧情.mp4", 1000, 100)
	d2 := env.ms.addDir(libID, "测试剧情_dup", 100)
	f2 := env.ms.addFile(d2, "测试剧情.mp4", 500, 100)

	h1 := &db.HistoryItem{
		RunID: 1, Ts: 100, MediaType: "cn", Action: "ingested",
		OriginalName: "旧水印 测试剧情 1080p.mp4", JavTitle: "旧水印 测试剧情",
		TargetDir: "/library/cn/旧水印 测试剧情", TargetDirID: d1, PrimaryFileID: f1,
		KeptFiles: []string{"旧水印 测试剧情.mp4"}, FileSize: 1000, QualityTier: "1080p", Fingerprint: "cn:测试剧情:",
	}
	h2 := &db.HistoryItem{
		RunID: 2, Ts: 101, MediaType: "cn", Action: "ingested",
		OriginalName: "测试剧情 720p.mp4", JavTitle: "测试剧情",
		TargetDir: "/library/cn/测试剧情_dup", TargetDirID: d2, PrimaryFileID: f2,
		KeptFiles: []string{"测试剧情.mp4"}, FileSize: 500, QualityTier: "720p", Fingerprint: "cn:测试剧情:",
	}
	for _, h := range []*db.HistoryItem{h1, h2} {
		h.StorageScope = "cd2:127.0.0.1:19798"
		if err := env.db.InsertHistory(t.Context(), h); err != nil {
			t.Fatal(err)
		}
		meta, err := json.Marshal(map[string]any{"storage_instance_id": h.StorageScope, "identity_captured": true, "size": h.FileSize, "mtime": 100})
		if err != nil {
			t.Fatal(err)
		}
		if err := env.db.InsertRunAction(t.Context(), &db.RunAction{RunID: h.RunID, HistoryID: h.ID, ActionType: "move", DstID: h.PrimaryFileID, Status: "applied", MetaJSON: string(meta)}); err != nil {
			t.Fatal(err)
		}
	}

	// Duplicates scan, guard, resolve
	resp, raw := env.doJSON(t, http.MethodPost, "/api/duplicates/scan", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"groups":1`) {
		t.Fatalf("duplicates scan status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/duplicates?status=pending", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET duplicates status=%d", resp.StatusCode)
	}
	var dups struct {
		Items []struct {
			ID            int64            `json:"id"`
			RecommendedID int64            `json:"recommended_id"`
			Records       []db.HistoryItem `json:"records"`
		} `json:"items"`
	}
	_ = json.Unmarshal(raw, &dups)
	if len(dups.Items) != 1 || len(dups.Items[0].Records) != 2 || dups.Items[0].RecommendedID != h1.ID {
		t.Fatalf("unexpected duplicates list: %s", raw)
	}
	grpID := dups.Items[0].ID

	// Guard: empty keep_ids returns 400
	resp, _ = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/duplicates/%d/resolve", grpID), map[string]any{
		"action":   "keep_selected",
		"keep_ids": []int64{},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty keep_ids status=%d, want 400", resp.StatusCode)
	}

	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/duplicates/%d/resolve", grpID), map[string]any{
		"action":   "keep_selected",
		"keep_ids": []int64{h1.ID},
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"deleted":1`) {
		t.Fatalf("resolve duplicates status=%d body=%s", resp.StatusCode, raw)
	}

	// Rewash preview & execute
	resp, raw = env.doJSON(t, http.MethodPost, "/api/library/rewash/preview", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rewash preview status=%d body=%s", resp.StatusCode, raw)
	}
	var rwPrev struct {
		WillRename int `json:"will_rename"`
		Items      []struct {
			HistoryID int64  `json:"history_id"`
			DirID     string `json:"dir_id"`
			OldDir    string `json:"old_dir"`
			NewDir    string `json:"new_dir"`
		} `json:"items"`
	}
	_ = json.Unmarshal(raw, &rwPrev)
	if rwPrev.WillRename != 1 || rwPrev.Items[0].NewDir != "/library/cn/测试剧情" {
		t.Fatalf("unexpected rewash preview: %s", raw)
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/library/rewash/execute", map[string]any{
		"items": rwPrev.Items,
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"renamed":1`) {
		t.Fatalf("rewash execute status=%d body=%s", resp.StatusCode, raw)
	}

	// Deadlinks
	resp, raw = env.doJSON(t, http.MethodPost, "/api/deadlinks/scan", map[string]any{"limit": 10})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deadlinks scan status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/deadlinks", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"checked_count":1`) {
		t.Fatalf("GET deadlinks status=%d body=%s", resp.StatusCode, raw)
	}
	resp, _ = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/deadlinks/%d/clean", h1.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clean deadlink status=%d", resp.StatusCode)
	}

	// Emby endpoints
	resp, raw = env.doJSON(t, http.MethodPost, "/api/test/emby", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "MockEmby") {
		t.Fatalf("test emby status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/emby/status", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"configured":true`) {
		t.Fatalf("emby status code=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/emby/verify", map[string]any{"refresh": true})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"ok":true`) {
		t.Fatalf("emby verify status=%d body=%s", resp.StatusCode, raw)
	}
}

func TestV1API_RollbackBackupsConfigExportImportAndDiagnostics(t *testing.T) {
	env := setupTestEnv(t, "pass123")
	env.login(t, "pass123")

	// Mock notify webhook for /api/test/notify & diagnostics
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(hookSrv.Close)

	env.ms.ensurePath("/inbox/cn")
	env.ms.ensurePath("/library/cn")
	_, _ = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"backend":     "cd2",
		"cd2_address": "http://127.0.0.1:19798",
		"cd2_token":   "secret-cd2-tok",
		"cn_inbox":    "/inbox/cn",
		"cn_library":  "/library/cn",
		"scraper":     map[string]any{"enabled": false},
		"engine":      map[string]any{"min_video_mb": 1},
		"notify": map[string]any{
			"enabled":         true,
			"webhook_enabled": true,
			"webhook_url":     hookSrv.URL,
		},
	})

	// Test notify & diagnostics
	resp, raw := env.doJSON(t, http.MethodPost, "/api/test/notify", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"ok":true`) {
		t.Fatalf("test notify status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/diagnostics/check", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"notify":`) || !strings.Contains(string(raw), `"emby":`) {
		t.Fatalf("diagnostics status=%d body=%s", resp.StatusCode, raw)
	}

	// Config export redacted vs include_secrets
	resp, raw = env.doJSON(t, http.MethodGet, "/api/config/export?scope=all&include_secrets=false", nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(raw), "secret-cd2-tok") {
		t.Fatalf("redacted export leaked secret or failed: %d", resp.StatusCode)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/config/export?scope=all&include_secrets=true", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "secret-cd2-tok") {
		t.Fatalf("secret export missing secret or failed: %d", resp.StatusCode)
	}
	resp, _ = env.doJSON(t, http.MethodGet, "/api/config/export?scope=words", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("words export status=%d", resp.StatusCode)
	}

	// Config import words_only creates pre-import backup
	resp, raw = env.doJSON(t, http.MethodPost, "/api/config/import", map[string]any{
		"mode": "words_only",
		"data": map[string]any{
			"ad_words":             []string{"导入词"},
			"normalize_simplified": true,
		},
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"pre_import_backup"`) {
		t.Fatalf("config import words_only status=%d body=%s", resp.StatusCode, raw)
	}

	// Run + Actions + Rollback
	dir := env.ms.addDir("/inbox/cn", "回滚测试片", 100)
	env.ms.addFile(dir, "raw.mp4", 5*1024*1024, 100)
	dry := false
	runRec, err := env.srv.engine.RunOnce(context.Background(), &dry, "manual")
	if err != nil || runRec.CnCount != 1 {
		t.Fatalf("RunOnce err=%v rec=%+v", err, runRec)
	}
	resp, raw = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/runs/%d/actions", runRec.ID), nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"action_type":"move"`) {
		t.Fatalf("run actions status=%d body=%s", resp.StatusCode, raw)
	}
	// Rollback requires confirm: true
	resp, _ = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/runs/%d/rollback", runRec.ID), map[string]any{"confirm": false})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("rollback confirm=false status=%d, want 400", resp.StatusCode)
	}
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/runs/%d/rollback", runRec.ID), map[string]any{"confirm": true})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"ok":true`) || !strings.Contains(string(raw), "回收站") {
		t.Fatalf("rollback confirm=true status=%d body=%s", resp.StatusCode, raw)
	}

	// Backup create, list, download, restore (with AuthManager.ReloadSecret), delete
	resp, raw = env.doJSON(t, http.MethodPost, "/api/system/backups", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create backup status=%d body=%s", resp.StatusCode, raw)
	}
	var bCreate struct {
		OK   bool          `json:"ok"`
		Item db.BackupInfo `json:"item"`
	}
	_ = json.Unmarshal(raw, &bCreate)
	backupName := bCreate.Item.Name

	resp, _ = env.doJSON(t, http.MethodGet, "/api/system/backups", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list backups status=%d", resp.StatusCode)
	}
	resp, _ = env.doJSON(t, http.MethodGet, "/api/system/backups/"+backupName+"/download", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download backup status=%d", resp.StatusCode)
	}

	// Change username & password AFTER backup
	resp, raw = env.doJSON(t, http.MethodPost, "/api/auth/password", map[string]string{
		"old_password": "pass123",
		"new_password": "newpass456",
		"username":     "tempadmin",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("change password status=%d body=%s", resp.StatusCode, raw)
	}

	// Restore requires confirm: true
	resp, _ = env.doJSON(t, http.MethodPost, "/api/system/backups/"+backupName+"/restore", map[string]any{"confirm": false})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("restore confirm=false status=%d, want 400", resp.StatusCode)
	}

	// Restore backup -> pre-restore backup created + AuthManager.ReloadSecret reverts username/password/secret back to admin/pass123!
	resp, raw = env.doJSON(t, http.MethodPost, "/api/system/backups/"+backupName+"/restore", map[string]any{"confirm": true})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"pre_restore_backup"`) {
		t.Fatalf("restore backup status=%d body=%s", resp.StatusCode, raw)
	}

	// Modified credentials must fail, original "admin" + "pass123" must succeed (proves DB + ReloadSecret succeeded)
	resp, _ = env.doJSON(t, http.MethodPost, "/api/auth/login", map[string]string{"username": "tempadmin", "password": "newpass456"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("login with pre-restore modified credentials status=%d, want 401", resp.StatusCode)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/auth/login", map[string]string{"username": "admin", "password": "pass123"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login with restored password status=%d body=%s", resp.StatusCode, raw)
	}

	// Delete backup
	resp, _ = env.doJSON(t, http.MethodDelete, "/api/system/backups/"+backupName, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete backup status=%d", resp.StatusCode)
	}
}
