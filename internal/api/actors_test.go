package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/db"
)

func TestActorsCRUDConflictsMergeAvatarAndEmbySync(t *testing.T) {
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
	if csp := resp.Header.Get("Content-Security-Policy"); csp != "default-src 'none'; sandbox" {
		t.Fatalf("actor avatar CSP = %q, want default-src 'none'; sandbox", csp)
	}

	// Non-raster avatar payloads (HTML / SVG) MUST be rejected on both local cache and remote URL.
	if err := os.WriteFile(avatarAbs, []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if resp, _ = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/actors/%d/avatar", primaryID), nil); resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("SVG local cached avatar status = %d, want 415", resp.StatusCode)
	}
	_ = os.Remove(avatarAbs)

	// Remote avatar URL returning HTML/SVG MUST be rejected with 415; valid PNG succeeds with CSP sandbox.
	avatarCDN := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bad.svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
		case "/bad.html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><script>alert(1)</script></html>`))
		case "/ok.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n', 0, 0, 0, 13})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(avatarCDN.Close)
	origLookup := remoteImageLookupNetIP
	origDial := remoteImageDialTarget
	t.Cleanup(func() {
		remoteImageLookupNetIP = origLookup
		remoteImageDialTarget = origDial
	})
	remoteImageLookupNetIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	cdnAddr := avatarCDN.Listener.Addr().String()
	remoteImageDialTarget = func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, cdnAddr)
	}
	for _, badRemote := range []string{"http://cdn.public.example/bad.svg", "http://cdn.public.example/bad.html"} {
		resp, _ = env.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/actors/%d", primaryID), map[string]any{"avatar_url": badRemote})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("patch actor avatar_url status=%d", resp.StatusCode)
		}
		if resp, _ = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/actors/%d/avatar", primaryID), nil); resp.StatusCode != http.StatusUnsupportedMediaType {
			t.Fatalf("remote non-raster avatar %q status=%d, want 415", badRemote, resp.StatusCode)
		}
	}
	_, _ = env.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/actors/%d", primaryID), map[string]any{"avatar_url": "http://cdn.public.example/ok.png"})
	resp, _ = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/actors/%d/avatar", primaryID), nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" || resp.Header.Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Fatalf("remote valid png avatar status=%d ct=%q csp=%q", resp.StatusCode, resp.Header.Get("Content-Type"), resp.Header.Get("Content-Security-Policy"))
	}
	_ = os.WriteFile(avatarAbs, []byte{0xFF, 0xD8, 0xFF, 0xD9}, 0o644)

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
