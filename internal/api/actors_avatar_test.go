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
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/actor"
	"github.com/Agonie0v0/kurakeep/internal/db"
)

func TestActorAvatarScrapeRoutesAuthSingleBatchConflictAndMediaActors(t *testing.T) {
	testJPG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0xFF, 0xD9}

	var blockBatch atomic.Bool
	batchStarted := make(chan struct{})
	releaseBatch := make(chan struct{})
	var batchOnce sync.Once

	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Filetree.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Content": map[string]any{
					"S1": map[string]string{
						"三上悠亜.jpg": "AI-Fix-三上悠亜.jpg?t=1700000100",
						"河北彩花.jpg": "AI-Fix-河北彩花.jpg?t=1700000200",
					},
				},
			})
		case "/Content/S1/AI-Fix-三上悠亜.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(testJPG)
		case "/Content/S1/AI-Fix-河北彩花.jpg":
			if blockBatch.Load() {
				batchOnce.Do(func() { close(batchStarted) })
				<-releaseBatch
			}
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(testJPG)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mockSrv.Close)

	env := setupTestEnv(t, "secret")
	env.srv.actors.SetAvatarScraperEndpoints(actor.AvatarScraperEndpoints{
		GfriendsTreeURL:    mockSrv.URL + "/Filetree.json",
		GfriendsContentURL: mockSrv.URL + "/Content",
		AVBASEBaseURL:      mockSrv.URL,
		JAVBUSBaseURL:      mockSrv.URL,
		AllowLoopback:      true,
	})

	// 1. All 4 new routes MUST require authentication (401 when unauthenticated).
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/actors/avatar-scrape"},
		{http.MethodGet, "/api/actors/avatar-scrape/status"},
		{http.MethodPost, "/api/actors/avatar-scrape/cancel"},
		{http.MethodPost, "/api/actors/1/scrape-avatar"},
	} {
		resp, _ := env.doJSON(t, tc.method, tc.path, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s = %d, want 401", tc.method, tc.path, resp.StatusCode)
		}
	}

	env.login(t, "secret")

	// Seed media item with 2 actors + sync actors.
	ctx := context.Background()
	item := &db.MediaItem{
		ItemKey: "test:ssis-avatar-001",
		Number:  "SSIS-001",
		Title:   "Test Movie",
		Actors:  []string{"三上悠亜", "河北彩花"},
	}
	if err := env.db.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	resp, raw := env.doJSON(t, http.MethodPost, "/api/actors/sync", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("actors/sync status=%d body=%s", resp.StatusCode, raw)
	}

	yua, err := env.db.GetActorByName(ctx, "三上悠亜")
	if err != nil {
		t.Fatal(err)
	}
	missActor, err := env.srv.actors.UpsertActor(ctx, actor.ActorInput{Name: "未知演员XYZ"})
	if err != nil {
		t.Fatal(err)
	}

	// 2. Single actor scrape: hit, miss (200 Matched=false), and non-existent ID (404).
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/actors/%d/scrape-avatar", yua.ID), map[string]any{
		"providers": []string{"gfriends"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scrape-avatar hit status=%d body=%s", resp.StatusCode, raw)
	}
	m := decodeMap(t, raw)
	if m["matched"] != true || m["provider"] != "gfriends" || !strings.Contains(m["avatar_url"].(string), "AI-Fix-") {
		t.Fatalf("unexpected scrape-avatar response: %s", raw)
	}

	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/actors/%d/scrape-avatar", missActor.ID), map[string]any{
		"providers": []string{"gfriends"},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["matched"] != false {
		t.Fatalf("scrape-avatar miss status=%d body=%s", resp.StatusCode, raw)
	}

	resp, _ = env.doJSON(t, http.MethodPost, "/api/actors/999999/scrape-avatar", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("scrape-avatar unknown actor status=%d, want 404", resp.StatusCode)
	}

	// 3. Verify GET /api/media/items/{id} includes avatar_url and avatar_cache in actors!
	resp, raw = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items/%d", item.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get media item status=%d body=%s", resp.StatusCode, raw)
	}
	itemDetail := decodeMap(t, raw)
	actorsArr, ok := itemDetail["actors"].([]any)
	if !ok || len(actorsArr) != 2 {
		t.Fatalf("expected 2 actors in media item detail, got %s", raw)
	}
	firstActor := actorsArr[0].(map[string]any)
	if firstActor["name"] != "三上悠亜" || firstActor["avatar_url"] == "" || firstActor["avatar_cache"] == "" {
		t.Fatalf("expected avatar_url and avatar_cache on MediaActorLink, got %+v", firstActor)
	}

	// 4. Batch avatar scrape + concurrent 409 + status + cancel.
	blockBatch.Store(true)
	resp, raw = env.doJSON(t, http.MethodPost, "/api/actors/avatar-scrape", map[string]any{
		"only_missing": true,
		"providers":    []string{"gfriends"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start avatar-scrape status=%d body=%s", resp.StatusCode, raw)
	}
	<-batchStarted

	// Concurrent trigger must return 409 Conflict.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/actors/avatar-scrape", map[string]any{
		"only_missing": true,
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("concurrent avatar-scrape status=%d body=%s, want 409", resp.StatusCode, raw)
	}

	resp, raw = env.doJSON(t, http.MethodGet, "/api/actors/avatar-scrape/status", nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["running"] != true {
		t.Fatalf("status while running=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/actors/avatar-scrape/cancel", nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true {
		t.Fatalf("cancel status=%d body=%s", resp.StatusCode, raw)
	}
	close(releaseBatch)
	_ = env.srv.actors.WaitAvatarScrape(ctx)

	resp, raw = env.doJSON(t, http.MethodGet, "/api/actors/avatar-scrape/status", nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["running"] != false {
		t.Fatalf("status after wait=%d body=%s", resp.StatusCode, raw)
	}
}

func TestActorAvatarRemoteFallbackWritesLocalCache(t *testing.T) {
	testPNG := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n', 0, 0, 0, 13}
	var hits atomic.Int32
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(testPNG)
	}))
	t.Cleanup(cdn.Close)

	origLookup := remoteImageLookupNetIP
	origDial := remoteImageDialTarget
	t.Cleanup(func() {
		remoteImageLookupNetIP = origLookup
		remoteImageDialTarget = origDial
	})
	remoteImageLookupNetIP = func(_ context.Context, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	cdnAddr := cdn.Listener.Addr().String()
	remoteImageDialTarget = func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, cdnAddr)
	}

	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	resp, raw := env.doJSON(t, http.MethodPost, "/api/actors", map[string]any{
		"name":       "CacheTestActor",
		"avatar_url": "http://cdn.public.example/avatar.png",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create actor status=%d body=%s", resp.StatusCode, raw)
	}
	actorID := int64(decodeMap(t, raw)["id"].(float64))

	// First GET fetches from remote CDN and persists local cache.
	resp, body := env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/actors/%d/avatar", actorID), nil)
	if resp.StatusCode != http.StatusOK || len(body) != len(testPNG) {
		t.Fatalf("first avatar GET status=%d len=%d", resp.StatusCode, len(body))
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 CDN hit, got %d", hits.Load())
	}
	cachePath := env.srv.actors.ResolveAvatarPath(actorID, "")
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("expected cached avatar on disk at %s: %v", cachePath, err)
	}

	// Second GET must serve directly from local cache without hitting CDN again.
	resp, body = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/actors/%d/avatar", actorID), nil)
	if resp.StatusCode != http.StatusOK || len(body) != len(testPNG) {
		t.Fatalf("second avatar GET status=%d len=%d", resp.StatusCode, len(body))
	}
	if hits.Load() != 1 {
		t.Fatalf("expected second GET served from local cache (still 1 CDN hit), got %d", hits.Load())
	}
}
