package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/db"
)

func TestProActorsCRUDConflictsMergeAvatarAndEmbySync(t *testing.T) {
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/Persons/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":          "p-100",
				"Name":        "三上悠亚",
				"Overview":    "Emby bio",
				"ProviderIds": map[string]string{"Tmdb": "9988"},
				"ImageTags":   map[string]string{"Primary": "tag1"},
			})
		case strings.Contains(r.URL.Path, "/Images/Primary"):
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xD9})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(embySrv.Close)

	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"emby": map[string]any{"enabled": true, "base_url": embySrv.URL, "api_key": "emby-k"},
	})

	// Seed a media item with actors and sync actors from library.
	ctx := context.Background()
	_ = env.db.UpsertMediaItem(ctx, &db.MediaItem{
		ItemKey: "test:ssis001",
		Number:  "SSIS-001",
		Title:   "Movie 1",
		Actors:  []string{"三上悠亚", "Yua Mikami"},
	})

	resp, raw := env.doJSON(t, http.MethodPost, "/api/actors/sync", nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["actors_total"].(float64) < 2 {
		t.Fatalf("actors/sync status=%d body=%s", resp.StatusCode, raw)
	}

	// Create/upsert actor & list & get & partial PATCH
	resp, raw = env.doJSON(t, http.MethodPost, "/api/actors", map[string]any{
		"name":    "YuaMikami",
		"aliases": []string{"鬼頭桃菜"},
		"bio":     "Secondary bio",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upsert actor status=%d body=%s", resp.StatusCode, raw)
	}
	dupID := int64(decodeMap(t, raw)["id"].(float64))

	resp, raw = env.doJSON(t, http.MethodGet, "/api/actors?q=三上悠亚", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list actors status=%d body=%s", resp.StatusCode, raw)
	}
	items := decodeMap(t, raw)["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected 1 actor matching 三上悠亚, got %s", raw)
	}
	primaryID := int64(items[0].(map[string]any)["id"].(float64))

	resp, raw = env.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/actors/%d", primaryID), map[string]any{
		"tmdb_id": "12345",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["name"] != "三上悠亚" || decodeMap(t, raw)["tmdb_id"] != "12345" {
		t.Fatalf("patch actor failed: %d %s", resp.StatusCode, raw)
	}

	// Conflicts & Merge Preview & Merge
	resp, raw = env.doJSON(t, http.MethodGet, "/api/actors/conflicts", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("conflicts status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/actors/merge/preview", map[string]any{
		"target_id":  primaryID,
		"source_ids": []int64{dupID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("merge/preview status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/actors/merge", map[string]any{
		"target_id":  primaryID,
		"source_ids": []int64{dupID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("merge status=%d body=%s", resp.StatusCode, raw)
	}
	if resp, _ = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/actors/%d", dupID), nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("merged source actor should return 404, got %d", resp.StatusCode)
	}

	// Local cached avatar serving
	avatarAbs := env.srv.actors.ResolveAvatarPath(primaryID, "")
	if err := os.MkdirAll(filepath.Dir(avatarAbs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(avatarAbs, []byte{0xFF, 0xD8, 0xFF, 0xD9}, 0o644); err != nil {
		t.Fatal(err)
	}
	resp, avatarBytes := env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/actors/%d/avatar", primaryID), nil)
	if resp.StatusCode != http.StatusOK || len(avatarBytes) != 4 {
		t.Fatalf("get actor avatar status=%d len=%d", resp.StatusCode, len(avatarBytes))
	}

	// Emby sync start, status, cancel
	resp, raw = env.doJSON(t, http.MethodPost, "/api/actors/emby-sync", map[string]any{"only_missing": false})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("actors/emby-sync status=%d body=%s", resp.StatusCode, raw)
	}
	_ = env.srv.actors.WaitEmbyBackfill(ctx)

	resp, raw = env.doJSON(t, http.MethodGet, "/api/actors/emby-sync/status", nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["running"] != false {
		t.Fatalf("actors/emby-sync/status=%d body=%s", resp.StatusCode, raw)
	}
	resp, _ = env.doJSON(t, http.MethodPost, "/api/actors/emby-sync/cancel", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("actors/emby-sync/cancel status=%d", resp.StatusCode)
	}

	// Delete actor
	resp, _ = env.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/actors/%d", primaryID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete actor status=%d", resp.StatusCode)
	}
}
