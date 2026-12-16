package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestReplacementPreviewExecuteRecordsAndRestore(t *testing.T) {
	localRoot := t.TempDir()
	existingDir := filepath.Join(localRoot, "library", "SSIS-001")
	incomingDir := filepath.Join(localRoot, "inbox", "SSIS-001-4K")
	if err := os.MkdirAll(existingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(incomingDir, 0o755); err != nil {
		t.Fatal(err)
	}

	oldVideo := filepath.Join(existingDir, "SSIS-001-1080p.mp4")
	newVideo := filepath.Join(incomingDir, "SSIS-001-4K-C.mp4")
	if err := os.WriteFile(oldVideo, []byte("old-1080p"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newVideo, []byte("new-4k-subtitled-content"), 0o644); err != nil {
		t.Fatal(err)
	}

	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	eng := engine.New(database, engine.NewHub(), engine.WithOpDelayOverride(0, 0))
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	env := &testEnv{db: database, srv: srv, httpTS: ts, client: &http.Client{Jar: jar, Timeout: 5 * time.Second}}
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"backend":     "local",
		"local_root":  localRoot,
		"mixed_inbox": "/inbox",
		"jav_library": "/library",
		"cn_library":  "/library",
		"engine": map[string]any{
			"op_delay_min_sec": 0,
			"op_delay_max_sec": 0,
		},
		"replacement": map[string]any{
			"enabled":         true,
			"prefer_subtitle": true,
			"recycle_dir":     ".kurakeep_recycle",
		},
	})

	// 1. Mismatched number -> reject
	resp, raw := env.doJSON(t, http.MethodPost, "/api/replacement/preview", map[string]any{
		"existing": map[string]any{
			"number": "SSIS-001",
			"dir":    "/library/SSIS-001",
			"files":  []map[string]any{{"path": "/library/SSIS-001/SSIS-001-1080p.mp4", "size": 9, "quality": "1080p"}},
		},
		"incoming": map[string]any{
			"number": "ABC-999",
			"dir":    "/inbox/ABC-999",
			"files":  []map[string]any{{"path": "/inbox/ABC-999/ABC-999.mp4", "size": 20, "quality": "4K"}},
		},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["decision"] != "reject" {
		t.Fatalf("expected reject for mismatched number: status=%d body=%s", resp.StatusCode, raw)
	}

	// 2. Valid upgrade preview (1080p -> 4K + subtitle) -> replace
	resp, raw = env.doJSON(t, http.MethodPost, "/api/replacement/preview", map[string]any{
		"library_root": "/library",
		"existing": map[string]any{
			"number": "SSIS-001",
			"dir":    "/library/SSIS-001",
			"files":  []map[string]any{{"path": "/library/SSIS-001/SSIS-001-1080p.mp4", "size": 9, "quality": "1080p"}},
		},
		"incoming": map[string]any{
			"number": "SSIS-001",
			"dir":    "/inbox/SSIS-001-4K",
			"files":  []map[string]any{{"path": "/inbox/SSIS-001-4K/SSIS-001-4K-C.mp4", "size": 24, "quality": "4K", "has_subtitle": true}},
		},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["decision"] != "replace" {
		t.Fatalf("expected replace decision: status=%d body=%s", resp.StatusCode, raw)
	}
	plan := decodeMap(t, raw)

	// 3. Execute replacement -> old moved to recycle (not deleted), new installed in /library/SSIS-001
	resp, raw = env.doJSON(t, http.MethodPost, "/api/replacement/execute", map[string]any{
		"plan":          plan,
		"media_item_id": 0,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("execute replacement status=%d body=%s", resp.StatusCode, raw)
	}
	execRes := decodeMap(t, raw)
	recordID := int64(execRes["record_id"].(float64))

	if _, err := os.Stat(filepath.Join(existingDir, "SSIS-001-4K-C.mp4")); err != nil {
		t.Fatalf("expected incoming 4K video installed at target: %v", err)
	}
	if _, err := os.Stat(oldVideo); !os.IsNotExist(err) {
		t.Fatalf("expected old video moved out of target dir")
	}

	// 4. List replacement records
	resp, raw = env.doJSON(t, http.MethodGet, "/api/replacement/records?status=replaced", nil)
	if resp.StatusCode != http.StatusOK || len(decodeMap(t, raw)["items"].([]any)) != 1 {
		t.Fatalf("list replacement records failed: status=%d body=%s", resp.StatusCode, raw)
	}

	// 5. Restore replacement -> old video returns to original location
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/replacement/records/%d/restore", recordID), nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["status"] != "restored" {
		t.Fatalf("restore replacement status=%d body=%s", resp.StatusCode, raw)
	}
	if _, err := os.Stat(oldVideo); err != nil {
		t.Fatalf("expected old video restored to %s: %v", oldVideo, err)
	}
}

func TestReplacementAPI_RejectsSwappedSourceAndSwappedRestoreTarget(t *testing.T) {
	localRoot := t.TempDir()
	existingDir := filepath.Join(localRoot, "library", "SSIS-001")
	incomingDir := filepath.Join(localRoot, "inbox", "SSIS-001-4K")
	if err := os.MkdirAll(existingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(incomingDir, 0o755); err != nil {
		t.Fatal(err)
	}

	oldVideo := filepath.Join(existingDir, "SSIS-001-1080p.mp4")
	newVideo := filepath.Join(incomingDir, "SSIS-001-4K-C.mp4")
	if err := os.WriteFile(oldVideo, []byte("old-1080p"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newVideo, []byte("new-4k-subtitled-v1"), 0o644); err != nil {
		t.Fatal(err)
	}

	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	eng := engine.New(database, engine.NewHub(), engine.WithOpDelayOverride(0, 0))
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	env := &testEnv{db: database, srv: srv, httpTS: ts, client: &http.Client{Jar: jar, Timeout: 5 * time.Second}}
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"backend":     "local",
		"local_root":  localRoot,
		"mixed_inbox": "/inbox",
		"jav_library": "/library",
		"cn_library":  "/library",
		"engine": map[string]any{
			"op_delay_min_sec": 0,
			"op_delay_max_sec": 0,
		},
		"replacement": map[string]any{
			"enabled":         true,
			"prefer_subtitle": true,
			"recycle_dir":     ".kurakeep_recycle",
		},
	})

	resp, raw := env.doJSON(t, http.MethodPost, "/api/replacement/preview", map[string]any{
		"library_root": "/library",
		"existing": map[string]any{
			"number": "SSIS-001",
			"dir":    "/library/SSIS-001",
			"files":  []map[string]any{{"path": "/library/SSIS-001/SSIS-001-1080p.mp4", "size": 9, "quality": "1080p"}},
		},
		"incoming": map[string]any{
			"number": "SSIS-001",
			"dir":    "/inbox/SSIS-001-4K",
			"files":  []map[string]any{{"path": "/inbox/SSIS-001-4K/SSIS-001-4K-C.mp4", "size": 19, "quality": "4K", "has_subtitle": true}},
		},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["decision"] != "replace" {
		t.Fatalf("preview status=%d body=%s", resp.StatusCode, raw)
	}
	plan := decodeMap(t, raw)

	// Swap source file on disk -> execute MUST reject and leave files untouched.
	if err := os.WriteFile(newVideo, []byte("new-4k-subtitled-v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/replacement/execute", map[string]any{
		"plan":          plan,
		"media_item_id": 0,
	})
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("expected execute to reject swapped source file, got 200: %s", raw)
	}
	if _, err := os.Stat(oldVideo); err != nil {
		t.Fatalf("expected old video untouched after rejected execute: %v", err)
	}
	if _, err := os.Stat(newVideo); err != nil {
		t.Fatalf("expected incoming video untouched after rejected execute: %v", err)
	}

	// Re-preview after swap -> execute succeeds.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/replacement/preview", map[string]any{
		"library_root": "/library",
		"existing": map[string]any{
			"number": "SSIS-001",
			"dir":    "/library/SSIS-001",
			"files":  []map[string]any{{"path": "/library/SSIS-001/SSIS-001-1080p.mp4", "size": 9, "quality": "1080p"}},
		},
		"incoming": map[string]any{
			"number": "SSIS-001",
			"dir":    "/inbox/SSIS-001-4K",
			"files":  []map[string]any{{"path": "/inbox/SSIS-001-4K/SSIS-001-4K-C.mp4", "size": 19, "quality": "4K", "has_subtitle": true}},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-preview failed: %d %s", resp.StatusCode, raw)
	}
	plan = decodeMap(t, raw)
	resp, raw = env.doJSON(t, http.MethodPost, "/api/replacement/execute", map[string]any{
		"plan":          plan,
		"media_item_id": 0,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("execute after re-preview failed: %d %s", resp.StatusCode, raw)
	}
	recordID := int64(decodeMap(t, raw)["record_id"].(float64))

	// Swap installed target with a 3rd file -> restore MUST reject!
	installed := filepath.Join(existingDir, "SSIS-001-4K-C.mp4")
	if err := os.WriteFile(installed, []byte("third-party-file-XX"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/replacement/records/%d/restore", recordID), nil)
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("expected restore to reject swapped 3rd file at target, got 200: %s", raw)
	}
	got, _ := os.ReadFile(installed)
	if string(got) != "third-party-file-XX" {
		t.Fatalf("3rd file must not be moved away on failed restore, got %q", string(got))
	}
}

// v2.0.2: API preview hydrated from a media item whose media_files.fingerprint holds a work dedup key; execute
// syncs media_items/media_files to the installed version and API restore reverts them to the original files.
func TestReplacementAPI_MediaItemSyncOnExecuteAndRestore(t *testing.T) {
	localRoot := t.TempDir()
	existingDir := filepath.Join(localRoot, "library", "SSIS-201")
	incomingDir := filepath.Join(localRoot, "inbox", "SSIS-201-4K")
	for _, d := range []string{existingDir, incomingDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldVideo := filepath.Join(existingDir, "SSIS-201.mp4")
	if err := os.WriteFile(oldVideo, []byte("old-1080p"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(incomingDir, "SSIS-201-4K.mp4"), []byte("new-4k-content"), 0o644); err != nil {
		t.Fatal(err)
	}

	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	eng := engine.New(database, engine.NewHub(), engine.WithOpDelayOverride(0, 0))
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	env := &testEnv{db: database, srv: srv, httpTS: ts, client: &http.Client{Jar: jar, Timeout: 5 * time.Second}}
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"backend":     "local",
		"local_root":  localRoot,
		"mixed_inbox": "/inbox",
		"jav_library": "/library",
		"cn_library":  "/library",
		"engine":      map[string]any{"op_delay_min_sec": 0, "op_delay_max_sec": 0},
		"replacement": map[string]any{"enabled": true, "recycle_dir": ".kurakeep_recycle"},
	})

	ctx := t.Context()
	lc, err := storage.NewLocalClient(localRoot)
	if err != nil {
		t.Fatal(err)
	}
	mi := &db.MediaItem{StorageScope: lc.StorageInstanceID(), Number: "SSIS-201", CategoryID: "jav", TargetDir: "/library/SSIS-201", QualityTier: "1080p", FileSize: 9, PrimaryFileID: "/library/SSIS-201/SSIS-201.mp4"}
	if err := database.UpsertMediaItem(ctx, mi); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertMediaFile(ctx, &db.MediaFile{MediaItemID: mi.ID, Kind: "video", FileName: "SSIS-201.mp4", FilePath: "/library/SSIS-201/SSIS-201.mp4", StorageFileID: "/library/SSIS-201/SSIS-201.mp4", Size: 9, Fingerprint: "jav:ssis-201"}); err != nil {
		t.Fatal(err)
	}

	resp, raw := env.doJSON(t, http.MethodPost, "/api/replacement/preview", map[string]any{
		"media_item_id": mi.ID,
		"library_root":  "/library",
		"incoming": map[string]any{
			"number": "SSIS-201",
			"dir":    "/inbox/SSIS-201-4K",
			"files":  []map[string]any{{"path": "/inbox/SSIS-201-4K/SSIS-201-4K.mp4", "quality": "4K"}},
		},
	})
	plan := decodeMap(t, raw)
	if resp.StatusCode != http.StatusOK || plan["decision"] != "replace" || plan["identity_confidence"] != "content_sha256" {
		t.Fatalf("preview status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/replacement/execute", map[string]any{"plan": plan, "media_item_id": mi.ID})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("execute status=%d body=%s", resp.StatusCode, raw)
	}
	execRes := decodeMap(t, raw)
	if execRes["media_synced"] != true {
		t.Fatalf("execute did not sync media index: %s", raw)
	}
	item, err := database.GetMediaItem(ctx, mi.ID)
	if err != nil {
		t.Fatal(err)
	}
	if item.QualityTier != "4K" || item.PrimaryFileID != "/library/SSIS-201/SSIS-201-4K.mp4" || item.FileSize != int64(len("new-4k-content")) {
		t.Fatalf("media item after execute: tier=%q primary=%q size=%d", item.QualityTier, item.PrimaryFileID, item.FileSize)
	}

	recordID := int64(execRes["record_id"].(float64))
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/replacement/records/%d/restore", recordID), nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["media_synced"] != true {
		t.Fatalf("restore status=%d body=%s", resp.StatusCode, raw)
	}
	item, err = database.GetMediaItem(ctx, mi.ID)
	if err != nil {
		t.Fatal(err)
	}
	if item.QualityTier != "1080p" || item.PrimaryFileID != "/library/SSIS-201/SSIS-201.mp4" || item.FileSize != 9 {
		t.Fatalf("media item after restore: tier=%q primary=%q size=%d", item.QualityTier, item.PrimaryFileID, item.FileSize)
	}
	files, err := database.ListMediaFiles(ctx, mi.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].FilePath != "/library/SSIS-201/SSIS-201.mp4" || files[0].Fingerprint == "jav:ssis-201" {
		t.Fatalf("media files after restore = %+v", files)
	}
}

func TestV204_ReplacementAPI_SameDirValidationNewArtworkAndSyncErrorPropagation(t *testing.T) {
	localRoot := t.TempDir()
	libDir := filepath.Join(localRoot, "library", "SSIS-204")
	inDir := filepath.Join(localRoot, "inbox", "SSIS-204-4K")
	for _, d := range []string{libDir, inDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldVideo := filepath.Join(libDir, "SSIS-204-720p.mp4")
	sameDirNew := filepath.Join(libDir, "SSIS-204-4K.mp4")
	inPoster := filepath.Join(inDir, "poster.jpg")
	inNew := filepath.Join(inDir, "SSIS-204-4K.mp4")
	if err := os.WriteFile(oldVideo, []byte("old-720p"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sameDirNew, []byte("same-dir-4k-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inPoster, []byte("poster-payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inNew, []byte("other-dir-4k"), 0o644); err != nil {
		t.Fatal(err)
	}

	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	eng := engine.New(database, engine.NewHub(), engine.WithOpDelayOverride(0, 0))
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	env := &testEnv{db: database, srv: srv, httpTS: ts, client: &http.Client{Jar: jar, Timeout: 5 * time.Second}}
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"backend":     "local",
		"local_root":  localRoot,
		"mixed_inbox": "/inbox",
		"jav_library": "/library",
		"cn_library":  "/library",
		"engine":      map[string]any{"op_delay_min_sec": 0, "op_delay_max_sec": 0},
		"replacement": map[string]any{"enabled": true, "recycle_dir": ".kurakeep_recycle"},
	})

	ctx := t.Context()
	lc, err := storage.NewLocalClient(localRoot)
	if err != nil {
		t.Fatal(err)
	}
	oldFP, _ := storage.ComputeFileSHA256(ctx, lc, "/library/SSIS-204/SSIS-204-720p.mp4")
	mi := &db.MediaItem{
		StorageScope: lc.StorageInstanceID(), Number: "SSIS-204", CategoryID: "jav",
		TargetDir: "/library/SSIS-204", QualityTier: "720p", FileSize: 8,
		PrimaryFileID: "/library/SSIS-204/SSIS-204-720p.mp4",
	}
	if err := database.UpsertMediaItem(ctx, mi); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertMediaFile(ctx, &db.MediaFile{
		MediaItemID: mi.ID, Kind: "video", FileName: "SSIS-204-720p.mp4",
		FilePath: "/library/SSIS-204/SSIS-204-720p.mp4", StorageFileID: "/library/SSIS-204/SSIS-204-720p.mp4",
		Size: 8, Fingerprint: oldFP,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Same-dir incoming altered after Preview -> Execute returns HTTP 400 and leaves 720p untouched.
	resp, raw := env.doJSON(t, http.MethodPost, "/api/replacement/preview", map[string]any{
		"media_item_id": mi.ID,
		"library_root":  "/library",
		"incoming": map[string]any{
			"number": "SSIS-204",
			"dir":    "/library/SSIS-204",
			"files":  []map[string]any{{"path": "/library/SSIS-204/SSIS-204-4K.mp4", "quality": "4K"}},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("same-dir preview status=%d body=%s", resp.StatusCode, raw)
	}
	sameDirPlan := decodeMap(t, raw)
	if err := os.WriteFile(sameDirNew, []byte("same-dir-4k-v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/replacement/execute", map[string]any{"plan": sameDirPlan, "media_item_id": mi.ID})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 for mutated same-dir incoming video, got %d body=%s", resp.StatusCode, raw)
	}
	if _, err := os.Stat(oldVideo); err != nil {
		t.Fatalf("old 720p must not be recycled when same-dir incoming changed: %v", err)
	}
	// Remove sameDirNew before testing vanished same-dir incoming and inbox install.
	if err := os.Remove(sameDirNew); err != nil {
		t.Fatal(err)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/replacement/execute", map[string]any{"plan": sameDirPlan, "media_item_id": mi.ID})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 for vanished same-dir incoming video, got %d body=%s", resp.StatusCode, raw)
	}
	if _, err := os.Stat(oldVideo); err != nil {
		t.Fatalf("old 720p must not be recycled when same-dir incoming vanished: %v", err)
	}

	// 2. Execute with new incoming poster.jpg -> media_assets records poster present.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/replacement/preview", map[string]any{
		"media_item_id": mi.ID,
		"library_root":  "/library",
		"incoming": map[string]any{
			"number": "SSIS-204",
			"dir":    "/inbox/SSIS-204-4K",
			"files":  []map[string]any{{"path": "/inbox/SSIS-204-4K/SSIS-204-4K.mp4", "quality": "4K"}},
			"assets": []string{"/inbox/SSIS-204-4K/poster.jpg"},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("artwork preview status=%d body=%s", resp.StatusCode, raw)
	}
	artPlan := decodeMap(t, raw)
	resp, raw = env.doJSON(t, http.MethodPost, "/api/replacement/execute", map[string]any{"plan": artPlan, "media_item_id": mi.ID})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("artwork execute status=%d body=%s", resp.StatusCode, raw)
	}
	execRes := decodeMap(t, raw)
	recordID := int64(execRes["record_id"].(float64))
	assets, err := database.ListMediaAssets(ctx, mi.ID)
	if err != nil || len(assets) != 1 || assets[0].Kind != "poster" || assets[0].Status != "present" || assets[0].LocalPath != "/library/SSIS-204/poster.jpg" {
		t.Fatalf("expected installed poster indexed in media_assets, got %+v err=%v", assets, err)
	}

	// 3. Restore succeeds and explicitly propagates media_synced=true.
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/replacement/records/%d/restore", recordID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("restore status=%d body=%s", resp.StatusCode, raw)
	}
	restRes := decodeMap(t, raw)
	if restRes["media_synced"] != true {
		t.Fatalf("expected media_synced=true on restore, got %s", raw)
	}
}

type deleteItemOnMoveClient struct {
	*storage.LocalClient
	onMove func()
}

func (c *deleteItemOnMoveClient) Move(ctx context.Context, id, dir string, pacer *storage.Pacer) error {
	if err := c.LocalClient.Move(ctx, id, dir, pacer); err != nil {
		return err
	}
	if c.onMove != nil {
		fn := c.onMove
		c.onMove = nil
		fn()
	}
	return nil
}

func TestV204_ReplacementAPI_PropagatesMediaSyncErrorWhenItemMissing(t *testing.T) {
	localRoot := t.TempDir()
	libDir := filepath.Join(localRoot, "library", "SSIS-205")
	inDir := filepath.Join(localRoot, "inbox", "SSIS-205-4K")
	for _, d := range []string{libDir, inDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(libDir, "SSIS-205-720p.mp4"), []byte("old-720p"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inDir, "SSIS-205-4K.mp4"), []byte("new-4k"), 0o644); err != nil {
		t.Fatal(err)
	}

	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ctx := t.Context()
	lc, err := storage.NewLocalClient(localRoot)
	if err != nil {
		t.Fatal(err)
	}
	oldFP, _ := storage.ComputeFileSHA256(ctx, lc, "/library/SSIS-205/SSIS-205-720p.mp4")
	mi := &db.MediaItem{
		StorageScope: lc.StorageInstanceID(), Number: "SSIS-205", CategoryID: "jav",
		TargetDir: "/library/SSIS-205", QualityTier: "720p", FileSize: 8,
		PrimaryFileID: "/library/SSIS-205/SSIS-205-720p.mp4",
	}
	if err := database.UpsertMediaItem(ctx, mi); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertMediaFile(ctx, &db.MediaFile{
		MediaItemID: mi.ID, Kind: "video", FileName: "SSIS-205-720p.mp4",
		FilePath: "/library/SSIS-205/SSIS-205-720p.mp4", StorageFileID: "/library/SSIS-205/SSIS-205-720p.mp4",
		Size: 8, Fingerprint: oldFP,
	}); err != nil {
		t.Fatal(err)
	}

	wrapped := &deleteItemOnMoveClient{
		LocalClient: lc,
		onMove: func() {
			_ = database.DeleteMediaItem(ctx, mi.ID)
		},
	}
	eng := engine.New(database, engine.NewHub(),
		engine.WithOpDelayOverride(0, 0),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return wrapped, nil }),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	env := &testEnv{db: database, srv: srv, httpTS: ts, client: &http.Client{Jar: jar, Timeout: 5 * time.Second}}
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"backend":     "local",
		"local_root":  localRoot,
		"mixed_inbox": "/inbox",
		"jav_library": "/library",
		"cn_library":  "/library",
		"engine":      map[string]any{"op_delay_min_sec": 0, "op_delay_max_sec": 0},
		"replacement": map[string]any{"enabled": true, "recycle_dir": ".kurakeep_recycle"},
	})

	resp, raw := env.doJSON(t, http.MethodPost, "/api/replacement/preview", map[string]any{
		"media_item_id": mi.ID,
		"library_root":  "/library",
		"incoming": map[string]any{
			"number": "SSIS-205",
			"dir":    "/inbox/SSIS-205-4K",
			"files":  []map[string]any{{"path": "/inbox/SSIS-205-4K/SSIS-205-4K.mp4", "quality": "4K"}},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preview status=%d body=%s", resp.StatusCode, raw)
	}
	plan := decodeMap(t, raw)

	resp, raw = env.doJSON(t, http.MethodPost, "/api/replacement/execute", map[string]any{"plan": plan, "media_item_id": mi.ID})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("execute status=%d body=%s", resp.StatusCode, raw)
	}
	execRes := decodeMap(t, raw)
	syncErr, _ := execRes["media_sync_error"].(string)
	if execRes["media_synced"] != false || strings.TrimSpace(syncErr) == "" {
		t.Fatalf("expected media_synced=false with non-empty media_sync_error, got %s", raw)
	}
}
