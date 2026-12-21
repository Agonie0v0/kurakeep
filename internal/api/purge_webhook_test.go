package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
)

func (m *apiMockStorage) exists(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.nodes[id]
	return ok
}

func TestMediaPurgeAndBatchPurgeAPI(t *testing.T) {
	ctx := context.Background()

	var (
		embyMu      sync.Mutex
		embyUpdated []map[string]any
	)
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/Library/Media/Updated" {
			b, _ := io.ReadAll(r.Body)
			var payload struct {
				Updates []map[string]any `json:"Updates"`
			}
			_ = json.Unmarshal(b, &payload)
			embyMu.Lock()
			embyUpdated = append(embyUpdated, payload.Updates...)
			embyMu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(embySrv.Close)

	strmRoot := t.TempDir()
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	configureStorage(t, env, map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
		"jav_library": "/115/JAV",
		"cn_library":  "/115/国产",
		"strm": map[string]any{
			"enabled":     true,
			"output_root": strmRoot,
			"layout_mode": config.StrmLayoutPreserveCategory,
		},
		"emby": map[string]any{
			"enabled":  true,
			"base_url": embySrv.URL,
			"api_key":  "emby-api-key",
			"path_mappings": []map[string]string{
				{"cloud_prefix": "/115/JAV", "emby_prefix": "/media/jav"},
				{"cloud_prefix": "/115/国产", "emby_prefix": "/media/strm/国产"},
			},
		},
	})

	// 1. Verify DELETE /api/media/items/{id} remains index-only (cloud files untouched!).
	idxOnlyDir := env.ms.ensurePath("/115/JAV/INDEX-ONLY")
	idxOnlyFile := env.ms.addFile(idxOnlyDir, "INDEX-ONLY.mp4", 1000, 100)
	idxOnlyItem := &db.MediaItem{
		ItemKey:     "api-idx-only",
		CategoryID:  "jav",
		Number:      "INDEX-ONLY",
		TargetDir:   "/115/JAV/INDEX-ONLY",
		TargetDirID: idxOnlyDir,
		FileSize:    1000,
	}
	if err := env.db.UpsertMediaItem(ctx, idxOnlyItem); err != nil {
		t.Fatal(err)
	}
	resp, raw := env.doJSON(t, http.MethodDelete, "/api/media/items/"+itoa(idxOnlyItem.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /api/media/items/{id} status=%d body=%s", resp.StatusCode, raw)
	}
	if !env.ms.exists(idxOnlyFile) {
		t.Fatalf("DELETE /api/media/items/{id} must stay index-only and preserve cloud file")
	}
	if _, err := env.db.GetMediaItem(ctx, idxOnlyItem.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected index-only item deleted from DB")
	}

	// 2. Seed item for full purge + error status mapping checks.
	workDir := env.ms.ensurePath("/115/JAV/SSIS-001")
	workVid := env.ms.addFile(workDir, "SSIS-001.mp4", 2048, 100)
	workPoster := env.ms.addFile(workDir, "poster.jpg", 256, 100)
	localDir := filepath.Join(strmRoot, "JAV", "SSIS-001")
	_ = os.MkdirAll(localDir, 0o755)
	_ = os.WriteFile(filepath.Join(localDir, "SSIS-001.strm"), []byte("strm"), 0o644)
	_ = os.WriteFile(filepath.Join(localDir, "poster.jpg"), []byte("img"), 0o644)

	hist := &db.HistoryItem{
		DryRun:    false,
		MediaType: "jav",
		Action:    "ingested",
		JavNumber: "SSIS-001",
		TargetDir: "/115/JAV/SSIS-001",
	}
	if err := env.db.AppendReplacementHistory(ctx, hist); err != nil {
		t.Fatal(err)
	}
	item := &db.MediaItem{
		HistoryID:    hist.ID,
		ItemKey:      "api-purge-1",
		CategoryID:   "jav",
		Number:       "SSIS-001",
		TargetDir:    "/115/JAV/SSIS-001",
		TargetDirID:  workDir,
		FileSize:     2048,
		StorageScope: "cd2:127.0.0.1:19798",
	}
	if err := env.db.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	_ = env.db.UpsertMediaFile(ctx, &db.MediaFile{
		MediaItemID:   item.ID,
		FileKey:       "v1",
		Kind:          "video",
		FileName:      "SSIS-001.mp4",
		FilePath:      workVid,
		StorageFileID: workVid,
		Size:          2048,
	})

	// confirm=false -> 400
	resp, _ = env.doJSON(t, http.MethodPost, "/api/media/items/"+itoa(item.ID)+"/purge", map[string]any{"confirm": false})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("confirm=false status=%d, want 400", resp.StatusCode)
	}
	// Missing item -> 404
	resp, _ = env.doJSON(t, http.MethodPost, "/api/media/items/999999/purge", map[string]any{"confirm": true})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing item purge status=%d, want 404", resp.StatusCode)
	}
	// Storage scope mismatch -> 409
	mismatchItem := &db.MediaItem{
		ItemKey:      "api-mismatch",
		CategoryID:   "jav",
		Number:       "MM-001",
		TargetDir:    "/115/JAV/MM-001",
		StorageScope: "cd2:10.0.0.9:19798",
	}
	_ = env.db.UpsertMediaItem(ctx, mismatchItem)
	resp, _ = env.doJSON(t, http.MethodPost, "/api/media/items/"+itoa(mismatchItem.ID)+"/purge", map[string]any{"confirm": true})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("storage mismatch purge status=%d, want 409", resp.StatusCode)
	}

	// Protected root -> 409
	rootItem := &db.MediaItem{
		ItemKey:    "api-root",
		CategoryID: "jav",
		Number:     "ROOT-1",
		TargetDir:  "/115/JAV",
	}
	_ = env.db.UpsertMediaItem(ctx, rootItem)
	resp, _ = env.doJSON(t, http.MethodPost, "/api/media/items/"+itoa(rootItem.ID)+"/purge", map[string]any{"confirm": true})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("protected root purge status=%d, want 409", resp.StatusCode)
	}

	// Valid purge (omit delete_local_strm & notify_emby -> both default true)
	resp, raw = env.doJSON(t, http.MethodPost, "/api/media/items/"+itoa(item.ID)+"/purge", map[string]any{"confirm": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid purge status=%d body=%s", resp.StatusCode, raw)
	}
	env.srv.engine.WaitBackground()

	m := decodeMap(t, raw)
	if m["ok"] != true || m["cloud_deleted_files"].(float64) != 2 || m["cloud_deleted_dirs"].(float64) != 1 || m["local_deleted_files"].(float64) != 2 || m["emby_notified"] != true {
		t.Fatalf("unexpected purge response: %s", raw)
	}
	if env.ms.exists(workVid) || env.ms.exists(workPoster) || env.ms.exists(workDir) {
		t.Fatalf("expected cloud files and dir removed")
	}
	if _, err := os.Stat(localDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected local STRM dir removed, err=%v", err)
	}
	embyMu.Lock()
	gotUpdates := len(embyUpdated)
	embyMu.Unlock()
	if gotUpdates == 0 {
		t.Fatalf("expected Emby /Library/Media/Updated notification")
	}

	// 3. Batch purge validation & execution.
	resp, _ = env.doJSON(t, http.MethodPost, "/api/media/batch/purge", map[string]any{"item_ids": []int64{}, "confirm": true})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty batch status=%d, want 400", resp.StatusCode)
	}
	resp, _ = env.doJSON(t, http.MethodPost, "/api/media/batch/purge", map[string]any{"item_ids": []int64{1}, "confirm": false})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unconfirmed batch status=%d, want 400", resp.StatusCode)
	}
	tooMany := make([]int64, 21)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	resp, _ = env.doJSON(t, http.MethodPost, "/api/media/batch/purge", map[string]any{"item_ids": tooMany, "confirm": true})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf(">20 batch status=%d, want 400", resp.StatusCode)
	}

	var batchIDs []int64
	for i := 1; i <= 2; i++ {
		num := fmt.Sprintf("BP-00%d", i)
		d := env.ms.ensurePath("/115/JAV/" + num)
		v := env.ms.addFile(d, num+".mp4", 1000, 100)
		it := &db.MediaItem{ItemKey: "bp-" + num, CategoryID: "jav", Number: num, TargetDir: "/115/JAV/" + num, TargetDirID: d, FileSize: 1000}
		if err := env.db.UpsertMediaItem(ctx, it); err != nil {
			t.Fatal(err)
		}
		if err := env.db.UpsertMediaFile(ctx, &db.MediaFile{MediaItemID: it.ID, Kind: "video", FileName: num + ".mp4", FilePath: v, StorageFileID: v, Size: 1000}); err != nil {
			t.Fatal(err)
		}
		batchIDs = append(batchIDs, it.ID)
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/media/batch/purge", map[string]any{
		"item_ids":          batchIDs,
		"confirm":           true,
		"delete_local_strm": true,
		"notify_emby":       false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("batch purge status=%d body=%s", resp.StatusCode, raw)
	}
	bm := decodeMap(t, raw)
	if bm["ok"] != true || bm["total"].(float64) != 2 || bm["succeeded"].(float64) != 2 || bm["failed"].(float64) != 0 || bm["cloud_deleted_files"].(float64) != 2 {
		t.Fatalf("unexpected batch purge response: %s", raw)
	}
}

func TestEmbyWebhookDeletedAndExistingLibraryNewAPI(t *testing.T) {
	ctx := context.Background()

	var (
		mu              sync.Mutex
		refreshedNewURL string
	)
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/Refresh") {
			mu.Lock()
			refreshedNewURL = r.URL.Path
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/Library/Media/Updated" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(embySrv.Close)

	strmRoot := t.TempDir()
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	configureStorage(t, env, map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
		"jav_library": "/115/JAV",
		"cn_library":  "/115/国产",
		"strm": map[string]any{
			"enabled":     true,
			"output_root": strmRoot,
			"layout_mode": config.StrmLayoutPreserveCategory,
		},
		"emby": map[string]any{
			"enabled":                true,
			"base_url":               embySrv.URL,
			"api_key":                "emby-key-1",
			"webhook_delete_enabled": false,
			"webhook_delete_max_ops": 2,
			"path_mappings": []map[string]string{
				{"cloud_prefix": "/115/JAV", "emby_prefix": "/media/jav"},
				{"cloud_prefix": "/115/国产", "emby_prefix": "/media/strm/国产"},
			},
		},
		"openapi": map[string]any{
			"webhook_secret": "hook-secret-xyz",
		},
	})

	// Seed multi-video CN folder + 2 JAV works for circuit breaker + 1 JAV work for self-delete echo.
	cnDir := env.ms.ensurePath("/115/国产/某合集")
	cnV1 := env.ms.addFile(cnDir, "01.mp4", 1000, 100)
	cnV2 := env.ms.addFile(cnDir, "02.mp4", 1000, 100)
	cnV3 := env.ms.addFile(cnDir, "03.mp4", 1000, 100)
	cnPoster := env.ms.addFile(cnDir, "poster.jpg", 100, 100)
	cnItem := &db.MediaItem{ItemKey: "wh-cn-1", CategoryID: "cn", Title: "某合集", TargetDir: "/115/国产/某合集", TargetDirID: cnDir, FileSize: 3000}
	_ = env.db.UpsertMediaItem(ctx, cnItem)
	_ = env.db.UpsertMediaFile(ctx, &db.MediaFile{MediaItemID: cnItem.ID, FileKey: "1", Kind: "video", FileName: "01.mp4", FilePath: cnV1, StorageFileID: cnV1, Size: 1000})
	_ = env.db.UpsertMediaFile(ctx, &db.MediaFile{MediaItemID: cnItem.ID, FileKey: "2", Kind: "video", FileName: "02.mp4", FilePath: cnV2, StorageFileID: cnV2, Size: 1000})
	_ = env.db.UpsertMediaFile(ctx, &db.MediaFile{MediaItemID: cnItem.ID, FileKey: "3", Kind: "video", FileName: "03.mp4", FilePath: cnV3, StorageFileID: cnV3, Size: 1000})

	localCNDir := filepath.Join(strmRoot, "国产", "某合集")
	_ = os.MkdirAll(localCNDir, 0o755)
	_ = os.WriteFile(filepath.Join(localCNDir, "01.strm"), []byte("1"), 0o644)
	_ = os.WriteFile(filepath.Join(localCNDir, "02.strm"), []byte("2"), 0o644)
	_ = os.WriteFile(filepath.Join(localCNDir, "03.strm"), []byte("3"), 0o644)
	_ = os.WriteFile(filepath.Join(localCNDir, "poster.jpg"), []byte("p"), 0o644)

	makeJav := func(num string) (*db.MediaItem, string) {
		d := env.ms.ensurePath("/115/JAV/" + num)
		v := env.ms.addFile(d, num+".mp4", 1000, 100)
		it := &db.MediaItem{ItemKey: "wh-" + num, CategoryID: "jav", Number: num, TargetDir: "/115/JAV/" + num, TargetDirID: d, FileSize: 1000}
		if err := env.db.UpsertMediaItem(ctx, it); err != nil {
			t.Fatal(err)
		}
		if err := env.db.UpsertMediaFile(ctx, &db.MediaFile{MediaItemID: it.ID, Kind: "video", FileName: num + ".mp4", FilePath: v, StorageFileID: v, Size: 1000}); err != nil {
			t.Fatal(err)
		}
		return it, v
	}
	selfItem, _ := makeJav("SELF-001")
	_, javV1 := makeJav("CB-001")
	_, javV2 := makeJav("CB-002")

	// 1. Unauthorized webhook -> 401
	resp, _ := env.doJSON(t, http.MethodPost, "/api/webhooks/emby?token=wrong", map[string]any{
		"Event": "library.deleted",
		"Item":  map[string]any{"Id": "x1", "Path": "/media/strm/国产/某合集/02.strm"},
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong webhook token status=%d, want 401", resp.StatusCode)
	}

	// 2. webhook_delete_enabled == false -> 200 OK with delete_skipped_reason="disabled"
	resp, raw := env.doJSON(t, http.MethodPost, "/api/webhooks/emby?token=hook-secret-xyz", map[string]any{
		"Event": "library.deleted",
		"Item":  map[string]any{"Id": "x1", "Type": "Movie", "Path": "/media/strm/国产/某合集/02.strm"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disabled library.deleted status=%d body=%s", resp.StatusCode, raw)
	}
	m := decodeMap(t, raw)
	if m["ok"] != true || m["delete_queued"] != false || m["delete_skipped_reason"] != "disabled" || m["circuit_open"] != false {
		t.Fatalf("unexpected disabled response: %s", raw)
	}
	if !env.ms.exists(cnV2) {
		t.Fatalf("cloud file must remain untouched when webhook_delete_enabled=false")
	}

	// 3. Enable webhook_delete_enabled!
	configureStorage(t, env, map[string]any{
		"emby": map[string]any{
			"webhook_delete_enabled": true,
			"webhook_delete_max_ops": 2,
		},
	})

	// 4. UI purge SELF-001 -> immediate echo webhook suppressed ("self_deleted") and does NOT burn circuit breaker!
	resp, raw = env.doJSON(t, http.MethodPost, "/api/media/items/"+itoa(selfItem.ID)+"/purge", map[string]any{"confirm": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("purge selfItem status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/webhooks/emby?token=hook-secret-xyz", map[string]any{
		"Event": "library.deleted",
		"Item":  map[string]any{"Id": "e-self", "Type": "Movie", "Path": "/media/jav/SELF-001/SELF-001.strm"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("echo webhook status=%d body=%s", resp.StatusCode, raw)
	}
	mEcho := decodeMap(t, raw)
	if mEcho["delete_queued"] != false || mEcho["delete_skipped_reason"] != "self_deleted" {
		t.Fatalf("expected self_deleted echo suppression, got %s", raw)
	}

	// 5. Protected root path -> protected_root
	resp, raw = env.doJSON(t, http.MethodPost, "/api/webhooks/emby?token=hook-secret-xyz", map[string]any{
		"Event": "library.deleted",
		"Item":  map[string]any{"Id": "e-root", "Type": "Folder", "IsFolder": true, "Path": "/media/strm/国产"},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["delete_skipped_reason"] != "protected_root" {
		t.Fatalf("expected protected_root, got status=%d body=%s", resp.StatusCode, raw)
	}

	// 6. Slot 1/2: Delete ONLY 02.strm from multi-video CN folder
	resp, raw = env.doJSON(t, http.MethodPost, "/api/webhooks/emby?token=hook-secret-xyz", map[string]any{
		"Event": "library.deleted",
		"Item":  map[string]any{"Id": "e-cn02", "Type": "Movie", "Path": "/media/strm/国产/某合集/02.strm"},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["delete_queued"] != true {
		t.Fatalf("expected 02.strm queued, got status=%d body=%s", resp.StatusCode, raw)
	}

	// 7. Slot 2/2: Delete CB-001.strm
	resp, raw = env.doJSON(t, http.MethodPost, "/api/webhooks/emby?token=hook-secret-xyz", map[string]any{
		"Event": "library.deleted",
		"Item":  map[string]any{"Id": "e-cb1", "Type": "Movie", "Path": "/media/jav/CB-001/CB-001.strm"},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["delete_queued"] != true {
		t.Fatalf("expected CB-001 queued, got status=%d body=%s", resp.StatusCode, raw)
	}

	// 8. 3rd delete within 10 min -> circuit_open!
	resp, raw = env.doJSON(t, http.MethodPost, "/api/webhooks/emby?token=hook-secret-xyz", map[string]any{
		"Event": "library.deleted",
		"Item":  map[string]any{"Id": "e-cb2", "Type": "Movie", "Path": "/media/jav/CB-002/CB-002.strm"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("circuit open webhook status=%d body=%s", resp.StatusCode, raw)
	}
	mCB := decodeMap(t, raw)
	if mCB["delete_queued"] != false || mCB["circuit_open"] != true || mCB["delete_skipped_reason"] != "circuit_open" {
		t.Fatalf("expected circuit_open, got %s", raw)
	}

	env.srv.engine.WaitBackground()

	// Verify side effects
	if env.ms.exists(cnV2) {
		t.Fatalf("expected 02.mp4 deleted")
	}
	if !env.ms.exists(cnV1) || !env.ms.exists(cnV3) || !env.ms.exists(cnPoster) || !env.ms.exists(cnDir) {
		t.Fatalf("expected sibling videos and folder sidecars preserved")
	}
	if _, err := os.Stat(filepath.Join(localCNDir, "02.strm")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected local 02.strm deleted")
	}
	if _, err := os.Stat(filepath.Join(localCNDir, "01.strm")); err != nil {
		t.Fatalf("expected local 01.strm preserved")
	}
	if env.ms.exists(javV1) {
		t.Fatalf("expected CB-001.mp4 deleted")
	}
	if !env.ms.exists(javV2) {
		t.Fatalf("CB-002.mp4 MUST remain untouched after circuit_open")
	}

	// 9. Existing library.new webhook still works identically!
	resp, raw = env.doJSON(t, http.MethodPost, "/api/webhooks/emby?token=hook-secret-xyz", map[string]any{
		"Event": "library.new",
		"Item":  map[string]any{"Id": "new-item-42"},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["item_id"] != "new-item-42" {
		t.Fatalf("library.new webhook regressed: status=%d body=%s", resp.StatusCode, raw)
	}
	mu.Lock()
	gotNew := refreshedNewURL
	mu.Unlock()
	if !strings.Contains(gotNew, "/Items/new-item-42/Refresh") {
		t.Fatalf("expected Emby Refresh call for library.new, got %q", gotNew)
	}
}
