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
	"slices"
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

func TestActorBatchDeleteMaleCandidateAndDefaultProvidersAPI(t *testing.T) {
	env := setupTestEnv(t, "secret")

	// Unauthenticated request to batch-delete must return 401.
	resp, _ := env.doJSON(t, http.MethodPost, "/api/actors/batch-delete", map[string]any{"ids": []int64{1}})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated batch-delete status=%d, want 401", resp.StatusCode)
	}

	env.login(t, "secret")

	// Empty ids must return 400.
	resp, _ = env.doJSON(t, http.MethodPost, "/api/actors/batch-delete", map[string]any{"ids": []int64{}})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty ids batch-delete status=%d, want 400", resp.StatusCode)
	}

	ctx := context.Background()
	actress, err := env.srv.actors.UpsertActor(ctx, actor.ActorInput{Name: "白峰ミウ"})
	if err != nil {
		t.Fatal(err)
	}
	male, err := env.srv.actors.UpsertActor(ctx, actor.ActorInput{Name: "貞松大輔"})
	if err != nil {
		t.Fatal(err)
	}

	item := &db.MediaItem{
		ItemKey: "test:api-batch-delete-001",
		Number:  "SSIS-901",
		Title:   "API Batch Delete Movie",
		Actors:  []string{"白峰ミウ", "貞松大輔"},
	}
	if err := env.db.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := env.db.SetMediaActors(ctx, item.ID, []db.MediaActorLink{
		{ActorID: actress.ID, Name: "白峰ミウ", SortOrder: 0},
		{ActorID: male.ID, Name: "貞松大輔", SortOrder: 1},
	}); err != nil {
		t.Fatal(err)
	}

	// Verify GET /api/actors returns is_male_candidate=true for male and false/omitted for actress.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/actors", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list actors status=%d body=%s", resp.StatusCode, raw)
	}
	listResp := decodeMap(t, raw)
	items := listResp["items"].([]any)
	foundMaleFlag := false
	foundActress := false
	for _, it := range items {
		row := it.(map[string]any)
		switch row["name"] {
		case "貞松大輔":
			if row["is_male_candidate"] == true {
				foundMaleFlag = true
			}
		case "白峰ミウ":
			foundActress = true
			if row["is_male_candidate"] == true {
				t.Fatalf("actress 白峰ミウ must not be marked is_male_candidate: %+v", row)
			}
		}
	}
	if !foundMaleFlag || !foundActress {
		t.Fatalf("expected is_male_candidate for 貞松大輔 and actress 白峰ミウ in list: %s", raw)
	}

	// Verify default avatar-scrape providers are [gfriends, javbus] (without avbase).
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Filetree.json" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Content":{}}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(mockSrv.Close)
	env.srv.actors.SetAvatarScraperEndpoints(actor.AvatarScraperEndpoints{
		GfriendsTreeURL:    mockSrv.URL + "/Filetree.json",
		GfriendsContentURL: mockSrv.URL + "/Content",
		AVBASEBaseURL:      mockSrv.URL,
		JAVBUSBaseURL:      mockSrv.URL,
		AllowLoopback:      true,
	})
	resp, raw = env.doJSON(t, http.MethodPost, "/api/actors/avatar-scrape", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default avatar-scrape status=%d body=%s", resp.StatusCode, raw)
	}
	scrapeSt := decodeMap(t, raw)
	provArr := scrapeSt["providers"].([]any)
	if len(provArr) != 2 || provArr[0] != "gfriends" || provArr[1] != "javbus" {
		t.Fatalf("expected default providers [gfriends javbus], got %v", provArr)
	}
	if int(scrapeSt["total"].(float64)) != 1 {
		t.Fatalf("expected total=1 (skipping male actor 貞松大輔), got %v", scrapeSt["total"])
	}
	_ = env.srv.actors.WaitAvatarScrape(ctx)

	// POST /api/actors/batch-delete with omitted remove_from_media (defaults to true).
	resp, raw = env.doJSON(t, http.MethodPost, "/api/actors/batch-delete", map[string]any{
		"ids": []int64{male.ID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("batch-delete status=%d body=%s", resp.StatusCode, raw)
	}
	delRes := decodeMap(t, raw)
	if int(delRes["deleted"].(float64)) != 1 || int(delRes["affected_movies"].(float64)) != 1 {
		t.Fatalf("unexpected batch-delete response: %s", raw)
	}

	reloadedItem, err := env.db.GetMediaItem(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(reloadedItem.Actors, ",") != "白峰ミウ" {
		t.Fatalf("expected media_items actors=[白峰ミウ], got %v", reloadedItem.Actors)
	}

	// Sync again must not resurrect 貞松大輔.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/actors/sync", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("actors/sync status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/actors/%d", male.ID), nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted male actor should remain 404 after sync, got %d body=%s", resp.StatusCode, raw)
	}
}

func TestActorDeleteAndBatchDeleteBlacklistAndSingleScrapePushToEmbyAPI(t *testing.T) {
	testJPG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0xFF, 0xD9}

	var embyUploadHits atomic.Int32
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/Persons/"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":   "ep-push-1",
				"Name": "三上悠亜",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/Items/ep-push-1/Images/Primary":
			embyUploadHits.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(embySrv.Close)

	avatarSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Filetree.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Content":{"S1":{"三上悠亜.jpg":"AI-Fix-三上悠亜.jpg?t=10"}}}`))
		case "/Content/S1/AI-Fix-三上悠亜.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(testJPG)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(avatarSrv.Close)

	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"emby": map[string]any{
			"enabled":  true,
			"base_url": embySrv.URL,
			"api_key":  "emby-push-key",
		},
	})
	env.srv.actors.SetAvatarScraperEndpoints(actor.AvatarScraperEndpoints{
		GfriendsTreeURL:    avatarSrv.URL + "/Filetree.json",
		GfriendsContentURL: avatarSrv.URL + "/Content",
		AllowLoopback:      true,
	})

	ctx := context.Background()
	yua, err := env.srv.actors.UpsertActor(ctx, actor.ActorInput{Name: "三上悠亜"})
	if err != nil {
		t.Fatal(err)
	}
	singleDel, err := env.srv.actors.UpsertActor(ctx, actor.ActorInput{Name: "单删拉黑演员"})
	if err != nil {
		t.Fatal(err)
	}
	batchDel, err := env.srv.actors.UpsertActor(ctx, actor.ActorInput{Name: "批删拉黑演员"})
	if err != nil {
		t.Fatal(err)
	}
	plainDel, err := env.srv.actors.UpsertActor(ctx, actor.ActorInput{Name: "普通删除演员"})
	if err != nil {
		t.Fatal(err)
	}

	item := &db.MediaItem{
		ItemKey: "test:api-del-bl-001",
		Number:  "SSIS-902",
		Title:   "Delete Blacklist Movie",
		Actors:  []string{"三上悠亜", "单删拉黑演员", "批删拉黑演员"},
	}
	if err := env.db.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := env.db.SetMediaActors(ctx, item.ID, []db.MediaActorLink{
		{ActorID: yua.ID, Name: "三上悠亜", SortOrder: 0},
		{ActorID: singleDel.ID, Name: "单删拉黑演员", SortOrder: 1},
		{ActorID: batchDel.ID, Name: "批删拉黑演员", SortOrder: 2},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. POST /api/actors/{id}/scrape-avatar with push_to_emby=true pushes scraped portrait to Emby.
	resp, raw := env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/actors/%d/scrape-avatar", yua.ID), map[string]any{
		"providers":    []string{"gfriends"},
		"push_to_emby": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scrape-avatar push_to_emby status=%d body=%s", resp.StatusCode, raw)
	}
	scrapeRes := decodeMap(t, raw)
	if scrapeRes["matched"] != true || scrapeRes["emby_pushed"] != true || embyUploadHits.Load() != 1 {
		t.Fatalf("expected matched=true emby_pushed=true uploadHits=1, body=%s hits=%d", raw, embyUploadHits.Load())
	}

	// 2. DELETE /api/actors/{id}?remove_from_media=1&add_to_blacklist=1
	resp, raw = env.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/actors/%d?remove_from_media=1&add_to_blacklist=1", singleDel.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("single delete with blacklist status=%d body=%s", resp.StatusCode, raw)
	}
	delSingle := decodeMap(t, raw)
	if delSingle["ok"] != true || int(delSingle["deleted"].(float64)) != 1 || int(delSingle["affected_movies"].(float64)) != 1 || int(delSingle["blacklisted"].(float64)) != 1 {
		t.Fatalf("unexpected single delete with blacklist response: %s", raw)
	}

	// 3. POST /api/actors/batch-delete with add_to_blacklist=true
	resp, raw = env.doJSON(t, http.MethodPost, "/api/actors/batch-delete", map[string]any{
		"ids":               []int64{batchDel.ID},
		"remove_from_media": true,
		"add_to_blacklist":  true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("batch-delete with blacklist status=%d body=%s", resp.StatusCode, raw)
	}
	delBatch := decodeMap(t, raw)
	if int(delBatch["deleted"].(float64)) != 1 || int(delBatch["blacklisted"].(float64)) != 1 {
		t.Fatalf("unexpected batch-delete with blacklist response: %s", raw)
	}

	// 4. Plain DELETE /api/actors/{id} keeps legacy behavior (does not add to blacklist).
	resp, raw = env.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/actors/%d", plainDel.ID), nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true {
		t.Fatalf("plain delete status=%d body=%s", resp.StatusCode, raw)
	}

	// Verify persisted blacklist & media item actors.
	cfg, err := env.db.LoadConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cfg.Scraper.ActorBlacklist, "单删拉黑演员") || !slices.Contains(cfg.Scraper.ActorBlacklist, "批删拉黑演员") {
		t.Fatalf("expected both blacklisted actors persisted, got %v", cfg.Scraper.ActorBlacklist)
	}
	if slices.Contains(cfg.Scraper.ActorBlacklist, "普通删除演员") {
		t.Fatalf("plain DELETE must not add to blacklist: %v", cfg.Scraper.ActorBlacklist)
	}
	reloaded, err := env.db.GetMediaItem(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(reloaded.Actors, []string{"三上悠亜"}) {
		t.Fatalf("expected remaining actors [三上悠亜], got %v", reloaded.Actors)
	}
}
