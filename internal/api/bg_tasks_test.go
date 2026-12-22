package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
)

func waitBgTaskDone(t *testing.T, env *testEnv, kind string) engine.BgTaskSnapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, raw := env.doJSON(t, http.MethodGet, "/api/tasks/bg?kind="+kind, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/tasks/bg?kind=%s status=%d body=%s", kind, resp.StatusCode, raw)
		}
		var snap engine.BgTaskSnapshot
		if err := json.Unmarshal(raw, &snap); err != nil {
			t.Fatalf("decode snap: %v", err)
		}
		if !snap.Running && snap.Status != engine.BgTaskIdle {
			return snap
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for bg task %q to finish", kind)
	return engine.BgTaskSnapshot{}
}

func TestBgTasksAPI_RewashPreviewFilesAndAsyncLifecycle(t *testing.T) {
	env := setupTestEnv(t, "pass123")
	env.login(t, "pass123")
	ctx := context.Background()

	// Seed a multi-video CN history record with unchanged folder name & noisy inner videos.
	cfg, err := env.db.LoadConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend = config.BackendLocal
	cfg.Categories = []config.CategoryConfig{{
		ID:         "onlyfans",
		Name:       "OnlyFans",
		Enabled:    true,
		Pipeline:   config.PipelineClean,
		InboxDir:   t.TempDir(),
		LibraryDir: "/lib/OnlyFans",
	}}
	if err := env.db.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	hist := &db.HistoryItem{
		Ts:           time.Now().Unix(),
		Action:       "ingested",
		MediaType:    "onlyfans",
		OriginalName: "Nana taipei",
		JavTitle:     "Nana taipei",
		TargetDir:    "/lib/OnlyFans/Nana taipei",
		TargetDirID:  "/lib/OnlyFans/Nana taipei",
		KeptFiles: []string{
			"足_3840x2160_ghq-5.mp4",
			"我想你啦_3840x2160_chf-12.mp4",
			"01.mp4",
		},
	}
	if err := env.db.InsertHistory(ctx, hist); err != nil {
		t.Fatal(err)
	}

	// 1. RewashPreview returns full per-file rename details in `files`.
	resp, raw := env.doJSON(t, http.MethodPost, "/api/library/rewash/preview", map[string]any{
		"dir_ref": "/lib/OnlyFans",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rewash preview status=%d body=%s", resp.StatusCode, raw)
	}
	var preview engine.RewashPreviewResult
	if err := json.Unmarshal(raw, &preview); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if len(preview.Items) != 1 || preview.Items[0].InnerVideoChanges != 2 || len(preview.Items[0].Files) != 2 {
		t.Fatalf("expected 1 preview item with 2 files, got %+v", preview)
	}

	// 2. Idle task status check + list endpoint.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/tasks/bg?kind=rewash", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/tasks/bg?kind=rewash status=%d body=%s", resp.StatusCode, raw)
	}
	var idleSnap engine.BgTaskSnapshot
	if err := json.Unmarshal(raw, &idleSnap); err != nil || idleSnap.Status != engine.BgTaskIdle {
		t.Fatalf("expected idle snapshot, got %+v err=%v", idleSnap, err)
	}

	// 3. Deadlinks async scan returns 202 and finishes cleanly, then dismiss resets to idle.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/deadlinks/scan/start", map[string]any{"limit": 10})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /api/deadlinks/scan/start status=%d body=%s", resp.StatusCode, raw)
	}
	doneSnap := waitBgTaskDone(t, env, engine.BgKindDeadlinks)
	if doneSnap.Running || doneSnap.Status == engine.BgTaskIdle {
		t.Fatalf("expected finished deadlinks snapshot, got %+v", doneSnap)
	}

	resp, raw = env.doJSON(t, http.MethodGet, "/api/tasks/bg", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/tasks/bg status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = env.doJSON(t, http.MethodDelete, "/api/tasks/bg/deadlinks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /api/tasks/bg/deadlinks status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/tasks/bg?kind=deadlinks", nil)
	_ = json.Unmarshal(raw, &idleSnap)
	if idleSnap.Status != engine.BgTaskIdle {
		t.Fatalf("expected idle after dismiss, got %+v", idleSnap)
	}

	// 4. Verify validation guards on all newly wired start endpoints.
	for _, tc := range []struct {
		path string
		body any
		want int
	}{
		{"/api/library/rewash/start", map[string]any{"items": []any{}}, http.StatusBadRequest},
		{"/api/runs/1/rollback/start", map[string]any{"confirm": false}, http.StatusBadRequest},
		{"/api/inbox/organize/start", map[string]any{"items": []any{}}, http.StatusBadRequest},
		{"/api/review/approve-batch/start", map[string]any{"ids": []int64{}}, http.StatusBadRequest},
		{"/api/media/batch/purge/start", map[string]any{"item_ids": []int64{1}, "confirm": false}, http.StatusBadRequest},
		{"/api/media/batch/rescrape/start", map[string]any{"item_ids": []int64{}}, http.StatusBadRequest},
		{"/api/media/batch/probe/start", map[string]any{"item_ids": []int64{}}, http.StatusBadRequest},
	} {
		r, b := env.doJSON(t, http.MethodPost, tc.path, tc.body)
		if r.StatusCode != tc.want {
			t.Errorf("POST %s status=%d want=%d body=%s", tc.path, r.StatusCode, tc.want, b)
		}
	}
}
