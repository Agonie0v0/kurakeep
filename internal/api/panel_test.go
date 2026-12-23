package api

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
)

func TestPanelLocalDataAndConnectionCache(t *testing.T) {
	st := &countingDiagStorage{apiMockStorage: newAPIMockStorage()}
	var scraperHits atomic.Int32
	env, _ := setupDiagTestEnv(t, st, func(w http.ResponseWriter, _ *http.Request) {
		scraperHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	for _, path := range []string{"/api/panel", "/api/panel/connections"} {
		if resp, _ := env.doJSON(t, http.MethodGet, path, nil); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s returned %d", path, resp.StatusCode)
		}
	}
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"cd2_token": "private-storage",
		"scraper": map[string]any{
			"enabled": true,
			"providers": map[string]any{
				"FANZA": map[string]any{"enabled": true, "token": "private-scraper"},
			},
		},
		"emby": map[string]any{"enabled": true, "api_key": "private-emby"},
	})
	resp, raw := env.doJSON(t, http.MethodGet, "/api/panel", nil)
	var panel panelResponse
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &panel) != nil || bytes.Contains(raw, []byte("private-")) {
		t.Fatalf("expected successful panel response with public fields only, got status %d", resp.StatusCode)
	}
	if panel.Recent == nil || len(panel.Recent) != 0 || len(panel.Daily14d) != 14 || panel.Counts != (db.PanelCounts{}) {
		t.Fatalf("unexpected empty panel: %+v", panel)
	}
	if panel.Backend != "cd2" || !panel.StorageConfigured || !panel.ScraperEnabled || panel.ProvidersCount == 0 || !panel.EmbyEnabled || len(panel.Categories) == 0 {
		t.Fatalf("unexpected panel config: %+v", panel)
	}
	if st.testCalls.Load() != 0 || scraperHits.Load() != 0 {
		t.Fatal("local panel requested a live probe")
	}
	for _, path := range []string{"/api/panel/connections", "/api/dashboard", "/api/panel/connections"} {
		resp, raw := env.doJSON(t, http.MethodGet, path, nil)
		var result panelConnections
		if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &result) != nil || !result.StorageOK || !result.ScraperOK {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, raw)
		}
	}
	if st.testCalls.Load() != 1 || scraperHits.Load() != 0 {
		t.Fatalf("expected one shared storage probe and zero external scraper hits, got storage %d, scraper %d", st.testCalls.Load(), scraperHits.Load())
	}
}

func Test115PanelReadsOnlyCachedConnections(t *testing.T) {
	st := &countingDiagStorage{apiMockStorage: newAPIMockStorage()}
	env, _ := setupDiagTestEnv(t, st, http.NotFound)
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"backend": "115", "cookies_115": "UID=1001_A1_1; CID=c1; SEID=s1",
		"scraper": map[string]any{"enabled": false},
	})
	for _, path := range []string{"/api/panel", "/api/panel/connections", "/api/dashboard", "/api/diagnostics", "/api/offline/tasks"} {
		resp, raw := env.doJSON(t, http.MethodGet, path, nil)
		if resp.StatusCode != http.StatusOK || st.testCalls.Load() != 0 {
			t.Fatalf("%s: %d, probes=%d", path, resp.StatusCode, st.testCalls.Load())
		}
		if path == "/api/panel" && decodeMap(t, raw)["storage_configured"] != true {
			t.Fatal("panel did not recognize configured 115 credentials")
		}
		if (path == "/api/panel/connections" || path == "/api/dashboard") && decodeMap(t, raw)["storage_ok"] != true {
			t.Fatalf("%s falsely reported configured 115 storage offline: %s", path, raw)
		}
	}
	env.srv.diagMu.Lock()
	hasDashProbeCache := env.srv.dashProbeCache != nil
	env.srv.diagMu.Unlock()
	if hasDashProbeCache {
		t.Fatal("expected Backend115 passive load not to populate dashProbeCache")
	}
	resp, _ := env.doJSON(t, http.MethodPost, "/api/diagnostics/check", nil)
	if resp.StatusCode != http.StatusOK || st.testCalls.Load() != 1 {
		t.Fatal("explicit diagnostic did not check storage")
	}
	resp, raw := env.doJSON(t, http.MethodGet, "/api/panel/connections", nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["storage_ok"] != true || st.testCalls.Load() != 1 {
		t.Fatal("panel did not reuse explicit diagnostic")
	}
}

func TestPanelCountsAndRecentIngests(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	ctx := t.Context()
	for _, status := range []string{"pending", "dismissed"} {
		if err := env.db.UpsertReviewItem(ctx, &db.ReviewItem{SourceKey: status, Status: status}); err != nil {
			t.Fatal(err)
		}
		if err := env.db.UpsertDuplicateGroup(ctx, &db.DuplicateGroup{Fingerprint: status, Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	if err := env.db.UpsertLearnCandidate(ctx, "sample", "noise", "sample name"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 14; i++ {
		item := db.HistoryItem{Action: "ingested", Ts: 100, MediaType: "cn", EmbyStatus: " SYNCED ", FileSize: 1 << 30}
		if i%2 == 0 {
			item.QualityTier = " 4k "
		}
		if i == 1 {
			item.FileSize = -1
		}
		switch i {
		case 1, 2:
			item.EmbyStatus = ""
		case 3, 4:
			item.EmbyStatus = "pending"
		case 5, 6:
			item.LinkStatus, item.EmbyStatus = "MISSING", "missing"
		case 13:
			item.DryRun, item.LinkStatus, item.EmbyStatus = true, "missing", "missing"
		case 14:
			item.Action, item.LinkStatus, item.EmbyStatus = "skipped", "missing", "pending"
		}
		if err := env.db.InsertHistory(ctx, &item); err != nil {
			t.Fatal(err)
		}
	}
	resp, raw := env.doJSON(t, http.MethodGet, "/api/panel", nil)
	var panel panelResponse
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &panel) != nil {
		t.Fatalf("GET /api/panel: %d %s", resp.StatusCode, raw)
	}
	want := db.PanelCounts{Pending: 1, Duplicates: 1, Deadlinks: 2, Emby: 6, Learn: 1}
	if panel.Counts != want || panel.Totals.PendingReview != want.Pending || panel.Totals.TotalIngested != 12 {
		t.Fatalf("unexpected counts %+v, totals %+v", panel.Counts, panel.Totals)
	}
	if len(panel.Recent) != 10 || panel.Recent[0].ID != 12 || panel.Recent[9].ID != 3 {
		t.Fatalf("unexpected recent entries: %+v", panel.Recent)
	}
	if panel.Count4K != 6 || panel.TotalBytes != 11<<30 {
		t.Fatalf("unexpected storage totals 4K=%d bytes=%d", panel.Count4K, panel.TotalBytes)
	}
	if err := env.db.UpdateReviewItemStatus(ctx, 1, "dismissed"); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpdateDuplicateGroupStatus(ctx, 1, "resolved"); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpdateLearnCandidateStatus(ctx, 1, "rejected"); err != nil {
		t.Fatal(err)
	}
	updated, _, err := env.db.GetPanelStats(ctx)
	if err != nil || updated.Counts != (db.PanelCounts{Deadlinks: 2, Emby: 6}) {
		t.Fatalf("queue counts after edit: %+v, err=%v", updated.Counts, err)
	}
	if err := env.db.UpdateHistoryAction(ctx, 6, "skipped", ""); err != nil {
		t.Fatal(err)
	}
	updated, _, err = env.db.GetPanelStats(ctx)
	if err != nil || updated.Count4K != 5 || updated.TotalBytes != 10<<30 || updated.Counts.Deadlinks != 1 || updated.Counts.Emby != 5 {
		t.Fatalf("stale panel after history edit: %+v, err=%v", updated, err)
	}
}

func TestPanelUsesOneConfigAndHistorySnapshot(t *testing.T) {
	env := setupTestEnv(t, "secret")
	ctx := t.Context()
	if err := env.db.SaveConfig(ctx, config.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	if err := env.db.InsertHistory(ctx, &db.HistoryItem{Action: "ingested", FileSize: 1}); err != nil {
		t.Fatal(err)
	}
	// An independent writer atomically toggles storage settings and file size.
	// Every response must see one complete version including the status fields.
	writer, err := sql.Open("sqlite", env.db.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	finished := make(chan error, 1)
	go func() {
		for i := range 50 {
			backend, size := "115", 2
			if i%2 == 1 {
				backend, size = "cd2", 1
			}
			_, err := writer.ExecContext(ctx, `BEGIN;
				UPDATE kv SET v = json_set(v, '$.backend', ?1) WHERE k = 'app_config';
				UPDATE history SET file_size = ?2;
				COMMIT;`, backend, size)
			if err != nil {
				finished <- err
				return
			}
		}
		finished <- nil
	}()
	for range 30 {
		w := httptest.NewRecorder()
		env.srv.handleGetPanel(w, httptest.NewRequest(http.MethodGet, "/api/panel", nil))
		var panel panelResponse
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &panel) != nil {
			t.Fatalf("panel response %d: %s", w.Code, w.Body)
		}
		if panel.Status.Backend != panel.Backend || (panel.Backend == "cd2") != (panel.TotalBytes == 1) {
			t.Fatalf("mixed snapshot: status=%q panel=%q size=%d", panel.Status.Backend, panel.Backend, panel.TotalBytes)
		}
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
}

func TestReviewLimit(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	for i := 1; i <= 32; i++ {
		item := db.ReviewItem{SourceKey: strconv.Itoa(i), Status: "pending"}
		if i == 32 {
			item.Status = "dismissed"
		}
		if err := env.db.UpsertReviewItem(t.Context(), &item); err != nil {
			t.Fatal(err)
		}
	}
	for path, count := range map[string]int{
		"/api/review":                         31,
		"/api/review?limit=3":                 3,
		"/api/review?status=pending&limit=30": 30,
	} {
		var result struct{ Items []db.ReviewItem }
		resp, raw := env.doJSON(t, http.MethodGet, path, nil)
		if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &result) != nil || len(result.Items) != count || result.Items[0].ID != 31 {
			t.Fatalf("unexpected review result at %s, status %d, count %d", path, resp.StatusCode, len(result.Items))
		}
	}
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/review?limit=-1", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unexpected invalid limit status %d", resp.StatusCode)
	}
}

func TestSetupWizardStatePersistence(t *testing.T) {
	env := setupTestEnv(t, "secret")

	// Unauthenticated POST /api/setup/state must return 401.
	resp, _ := env.doJSON(t, http.MethodPost, "/api/setup/state", map[string]any{"dismissed": true})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /api/setup/state status = %d, want 401", resp.StatusCode)
	}

	env.login(t, "secret")

	// Default GET /api/panel returns setup_dismissed = false.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/panel", nil)
	var panel panelResponse
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &panel) != nil {
		t.Fatalf("GET /api/panel: status=%d body=%s", resp.StatusCode, raw)
	}
	if panel.SetupDismissed {
		t.Fatalf("expected default setup_dismissed=false, got true")
	}

	// Invalid JSON returns 400.
	req, err := http.NewRequest(http.MethodPost, env.httpTS.URL+"/api/setup/state", bytes.NewBufferString("{invalid-json"))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	badResp, err := env.client.Do(req)
	if err != nil {
		t.Fatalf("Do invalid JSON: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid JSON status = %d, want 400", badResp.StatusCode)
	}

	// Set dismissed = true -> returns 200 {"setup_dismissed": true} and persists in GET /api/panel.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/setup/state", map[string]any{"dismissed": true})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["setup_dismissed"] != true {
		t.Fatalf("POST /api/setup/state true: status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/panel", nil)
	panel = panelResponse{}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &panel) != nil || !panel.SetupDismissed {
		t.Fatalf("GET /api/panel after dismiss: status=%d setup_dismissed=%v body=%s", resp.StatusCode, panel.SetupDismissed, raw)
	}

	// Set dismissed = false -> returns 200 {"setup_dismissed": false} and persists in GET /api/panel.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/setup/state", map[string]any{"dismissed": false})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["setup_dismissed"] != false {
		t.Fatalf("POST /api/setup/state false: status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/panel", nil)
	panel = panelResponse{}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &panel) != nil || panel.SetupDismissed {
		t.Fatalf("GET /api/panel after reset: status=%d setup_dismissed=%v body=%s", resp.StatusCode, panel.SetupDismissed, raw)
	}

	// Also verify "true" (case-insensitive with whitespace) in kv resolves to true.
	if err := env.db.SetKV(t.Context(), kvSetupWizardDismissed, " True "); err != nil {
		t.Fatalf("SetKV: %v", err)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/panel", nil)
	panel = panelResponse{}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &panel) != nil || !panel.SetupDismissed {
		t.Fatalf("GET /api/panel with kv=' True ': status=%d setup_dismissed=%v body=%s", resp.StatusCode, panel.SetupDismissed, raw)
	}
}
