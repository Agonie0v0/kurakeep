package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/emby"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/go-chi/chi/v5"
)

func mountMediaEmbyTestServer(t *testing.T, env *testEnv) *httptest.Server {
	t.Helper()
	return env.httpTS
}

func doTestRequest(t *testing.T, client *http.Client, method, fullURL string, body any) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, fullURL, rdr)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		req.Header.Set("X-Requested-With", "KuraKeep")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s error = %v", method, fullURL, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, raw
}

func TestMediaEmbyAuthGuards(t *testing.T) {
	env := setupTestEnv(t, "secret")
	ts := mountMediaEmbyTestServer(t, env)

	for _, ep := range [][2]string{
		{http.MethodPatch, "/api/history/1/meta"},
		{http.MethodGet, "/api/history/1/stream"},
		{http.MethodGet, "/api/emby/library"},
		{http.MethodGet, "/api/emby/items/item-1/image/Primary"},
		{http.MethodGet, "/api/emby/items/item-1/stream"},
	} {
		resp, _ := doTestRequest(t, env.client, ep[0], ts.URL+ep[1], nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s without auth status = %d, want 401", ep[0], ep[1], resp.StatusCode)
		}
	}
}

func TestUpdateHistoryMetaAndFilterAndSummary(t *testing.T) {
	env := setupTestEnv(t, "secret")
	ts := mountMediaEmbyTestServer(t, env)
	if resp, raw := doTestRequest(t, env.client, http.MethodPost, ts.URL+"/api/auth/login", map[string]string{
		"username": "admin",
		"password": "secret",
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("login status=%d body=%s", resp.StatusCode, raw)
	}

	ctx := context.Background()
	h1 := &db.HistoryItem{
		Ts: 1700000010, MediaType: "jav", Action: "ingested",
		OriginalName: "SSIS-001.mp4", JavNumber: "SSIS-001", JavProvider: "FANZA", JavID: "ssis001",
		JavActors: []string{"三上悠亚"}, QualityTier: "4K", FileSize: 5000,
	}
	h2 := &db.HistoryItem{
		Ts: 1700000020, MediaType: "cn", Action: "ingested",
		OriginalName: "cn.mp4", JavTitle: "国产片", QualityTier: "1080p", FileSize: 3000,
	}
	if err := env.db.InsertHistory(ctx, h1); err != nil {
		t.Fatalf("InsertHistory(1): %v", err)
	}
	if err := env.db.InsertHistory(ctx, h2); err != nil {
		t.Fatalf("InsertHistory(2): %v", err)
	}

	// Bad inputs -> 400
	if resp, _ := doTestRequest(t, env.client, http.MethodPatch, ts.URL+"/api/history/abc/meta", map[string]any{"user_rating": 3}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid id status = %d, want 400", resp.StatusCode)
	}
	if resp, _ := doTestRequest(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/history/%d/meta", ts.URL, h1.ID), map[string]any{}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty payload status = %d, want 400", resp.StatusCode)
	}
	if resp, _ := doTestRequest(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/history/%d/meta", ts.URL, h1.ID), map[string]any{"user_rating": 6}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("rating=6 status = %d, want 400", resp.StatusCode)
	}

	// Missing id -> 404
	if resp, _ := doTestRequest(t, env.client, http.MethodPatch, ts.URL+"/api/history/99999/meta", map[string]any{"user_rating": 4}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing id status = %d, want 404", resp.StatusCode)
	}

	// Valid update -> 200
	resp, raw := doTestRequest(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/history/%d/meta", ts.URL, h1.ID), map[string]any{
		"user_rating": 5,
		"user_tags":   []string{" 精选 ", "", "中字", "精选"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH meta status=%d body=%s", resp.StatusCode, raw)
	}
	var patchResp struct {
		OK   bool           `json:"ok"`
		Item db.HistoryItem `json:"item"`
	}
	if err := json.Unmarshal(raw, &patchResp); err != nil {
		t.Fatalf("decode patch response: %v", err)
	}
	if !patchResp.OK || patchResp.Item.UserRating != 5 || !slices.Equal(patchResp.Item.UserTags, []string{"精选", "中字"}) {
		t.Fatalf("unexpected patch response: %+v", patchResp)
	}

	// Query /api/history with min_rating & tag
	resp, raw = doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/history?min_rating=5&tag=精选", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/history status=%d body=%s", resp.StatusCode, raw)
	}
	if total := int(decodeMap(t, raw)["total"].(float64)); total != 1 {
		t.Fatalf("filtered total = %d, want 1", total)
	}
	resp, raw = doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/history?tag=精", nil)
	if total := int(decodeMap(t, raw)["total"].(float64)); total != 0 {
		t.Fatalf("partial tag match total = %d, want 0", total)
	}

	// Library summary includes total_bytes, actor_stats, storage_ledger, tags
	resp, raw = doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/library/summary", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/library/summary status=%d body=%s", resp.StatusCode, raw)
	}
	var sum db.LibrarySummary
	if err := json.Unmarshal(raw, &sum); err != nil {
		t.Fatalf("decode summary: %v", err)
	}
	if sum.TotalBytes != 8000 || len(sum.ActorStats) != 1 || sum.ActorStats[0].AvgRating != 5 || len(sum.StorageLedger) != 4 || len(sum.Tags) != 2 {
		t.Fatalf("unexpected summary payload: %+v", sum)
	}

	// Clear tags to [] via PATCH
	resp, raw = doTestRequest(t, env.client, http.MethodPatch, fmt.Sprintf("%s/api/history/%d/meta", ts.URL, h1.ID), map[string]any{
		"user_tags": []string{},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH clear tags status=%d body=%s", resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &patchResp); err != nil || patchResp.Item.UserRating != 5 || len(patchResp.Item.UserTags) != 0 {
		t.Fatalf("expected rating preserved (5) and empty tags, got %+v err=%v", patchResp, err)
	}
}

func TestEmbyLibraryBrowseImageProxyAndVerifyWriteback(t *testing.T) {
	env := setupTestEnv(t, "secret")
	ts := mountMediaEmbyTestServer(t, env)
	if resp, raw := doTestRequest(t, env.client, http.MethodPost, ts.URL+"/api/auth/login", map[string]string{
		"username": "admin",
		"password": "secret",
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("login status=%d body=%s", resp.StatusCode, raw)
	}

	// 1. Unconfigured Emby gracefully returns HTTP 200 {configured:false, views:[], items:[], total:0}
	resp, raw := doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/library", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unconfigured library status=%d body=%s", resp.StatusCode, raw)
	}
	unconf := decodeMap(t, raw)
	if unconf["configured"] != false || int(unconf["total"].(float64)) != 0 {
		t.Fatalf("unexpected unconfigured payload: %s", raw)
	}
	if views, ok := unconf["views"].([]any); !ok || len(views) != 0 {
		t.Fatalf("views must be []: %s", raw)
	}
	if items, ok := unconf["items"].([]any); !ok || len(items) != 0 {
		t.Fatalf("items must be []: %s", raw)
	}
	if resp, _ := doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/items/item-1/image/Primary", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unconfigured image proxy status=%d, want 400", resp.StatusCode)
	}

	// 2. Configure mock Emby server
	const embyToken = "SECRET_EMBY_API_KEY_XYZ"
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != embyToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/Library/MediaFolders":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Items": []map[string]any{
					{"Id": "view-1", "Name": "日区电影", "CollectionType": "movies"},
				},
			})
		case r.URL.Path == "/Items" && r.URL.Query().Get("IncludeItemTypes") != "":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"TotalRecordCount": 1,
				"Items": []map[string]any{
					{
						"Id":              "emby-99",
						"ServerId":        "srv-emby",
						"Name":            "SSIS-001",
						"OriginalTitle":   "SSIS-001",
						"Type":            "Movie",
						"ProductionYear":  2025,
						"Path":            "/emby/jav/SSIS-001/SSIS-001.strm",
						"CommunityRating": 9.1,
						"People":          []map[string]any{{"Name": "三上悠亚", "Type": "Actor"}},
						"Tags":            []string{"4K"},
						"MediaSources":    []map[string]any{{"Size": 4096, "MediaStreams": []map[string]any{{"Type": "Video", "Width": 3840, "Height": 2160}}}},
						"UserData":        map[string]any{"Rating": 5.0, "Played": true},
						"ImageTags":       map[string]string{"Primary": "p1"},
					},
				},
			})
		case r.URL.Path == "/Items":
			// Used by VerifyItemVisible
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"TotalRecordCount": 1,
				"Items": []map[string]any{
					{"Id": "emby-item-777", "Name": "SSIS-001", "Path": "/emby/jav/SSIS-001/SSIS-001.strm", "Type": "Movie"},
				},
			})
		case r.URL.Path == "/Items/emby-99/Images/Primary":
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("X-Emby-Token", "SHOULD_NOT_LEAK")
			_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xD9})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(embySrv.Close)

	if resp, raw := doTestRequest(t, env.client, http.MethodPut, ts.URL+"/api/config", map[string]any{
		"emby": map[string]any{
			"enabled":  true,
			"base_url": embySrv.URL,
			"api_key":  embyToken,
			"path_mappings": []map[string]string{
				{"cloud_prefix": "/jav", "emby_prefix": "/emby/jav"},
			},
		},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config status=%d body=%s", resp.StatusCode, raw)
	}

	// 3. Browse Emby library
	resp, raw = doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/library?parent_id=view-1&q=SSIS&limit=20&start=0", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/emby/library status=%d body=%s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), embyToken) {
		t.Fatalf("Emby API token leaked in browse response: %s", raw)
	}
	var browseResp struct {
		Configured bool               `json:"configured"`
		ServerURL  string             `json:"server_url"`
		Views      []emby.LibraryView `json:"views"`
		Items      []emby.BrowseItem  `json:"items"`
		Total      int                `json:"total"`
	}
	if err := json.Unmarshal(raw, &browseResp); err != nil {
		t.Fatalf("decode browse response: %v", err)
	}
	if !browseResp.Configured || browseResp.ServerURL != embySrv.URL || len(browseResp.Views) != 1 || len(browseResp.Items) != 1 || browseResp.Total != 1 {
		t.Fatalf("unexpected browse response: %+v", browseResp)
	}
	if browseResp.Items[0].QualityTier != "4K" || !browseResp.Items[0].Watched || !browseResp.Items[0].HasPrimary {
		t.Fatalf("unexpected browse item: %+v", browseResp.Items[0])
	}

	// 4. Image proxy validation, 404, and safe caching/header handling
	if resp, _ := doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/items/bad$id/image/Primary", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid item id status=%d, want 400", resp.StatusCode)
	}
	if resp, _ := doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/items/emby-99/image/Banner", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid image kind status=%d, want 400", resp.StatusCode)
	}
	if resp, _ := doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/items/missing-1/image/Primary", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing image status=%d, want 404", resp.StatusCode)
	}

	imgResp, imgBytes := doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/items/emby-99/image/Primary", nil)
	if imgResp.StatusCode != http.StatusOK {
		t.Fatalf("image proxy status=%d", imgResp.StatusCode)
	}
	if imgResp.Header.Get("Content-Type") != "image/jpeg" ||
		imgResp.Header.Get("Cache-Control") != "private, max-age=3600" ||
		imgResp.Header.Get("X-Emby-Token") != "" ||
		len(imgBytes) != 4 {
		t.Fatalf("unexpected image response headers=%v len=%d", imgResp.Header, len(imgBytes))
	}

	// 5. VerifyEmbyItems writes back history.emby_item_id when Found==true and ItemID!=""
	h := &db.HistoryItem{
		Ts: 1700000030, MediaType: "jav", Action: "ingested",
		OriginalName: "SSIS-001.mp4", JavNumber: "SSIS-001", TargetDir: "/jav/SSIS-001",
	}
	if err := env.db.InsertHistory(context.Background(), h); err != nil {
		t.Fatalf("InsertHistory(verify): %v", err)
	}
	resp, raw = doTestRequest(t, env.client, http.MethodPost, ts.URL+"/api/emby/verify", map[string]any{
		"history_ids": []int64{h.ID},
		"refresh":     false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/emby/verify status=%d body=%s", resp.StatusCode, raw)
	}
	updated, err := env.db.GetHistory(context.Background(), h.ID)
	if err != nil {
		t.Fatalf("GetHistory after verify: %v", err)
	}
	if updated.EmbyStatus != "synced" || updated.EmbyItemID != "emby-item-777" {
		t.Fatalf("expected emby_status=synced and emby_item_id=emby-item-777, got %+v", updated)
	}
}

func TestEmbyBrowseFoldersDetailGenresAndMaxWidth(t *testing.T) {
	env := setupTestEnv(t, "secret")
	ts := mountMediaEmbyTestServer(t, env)

	// 1. Auth guards on new endpoints
	for _, path := range []string{"/api/emby/items/emby-1", "/api/emby/genres"} {
		resp, _ := doTestRequest(t, env.client, http.MethodGet, ts.URL+path, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("GET %s without auth status = %d, want 401", path, resp.StatusCode)
		}
	}

	env.login(t, "secret")

	// 2. Unconfigured graceful responses
	resp, raw := doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/items/emby-1", nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["configured"] != false {
		t.Fatalf("unconfigured detail = status %d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/genres", nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["configured"] != false {
		t.Fatalf("unconfigured genres = status %d body=%s", resp.StatusCode, raw)
	}

	// 3. Configure mock Emby with folders, filters, item detail, ancestors, genres, and maxWidth images
	var (
		lastFolderQuery string
		lastMovieQuery  string
		lastImgMaxWidth string
	)
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "emby-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/Library/MediaFolders":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Items": []map[string]any{
					{"Id": "view-1", "Name": "日区电影", "CollectionType": "movies"},
					{"Id": "view-2", "Name": "欧美精选", "CollectionType": "movies"},
				},
			})
		case "/Items":
			q := r.URL.Query()
			if q.Get("Ids") == "emby-99" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"TotalRecordCount": 1,
					"Items": []map[string]any{
						{
							"Id":           "emby-99",
							"ParentId":     "folder-1",
							"Name":         "Feature Movie",
							"Type":         "Movie",
							"Overview":     "Full plot summary",
							"RunTimeTicks": 54000000000,
							"Container":    "mp4",
							"PremiereDate": "2024-05-01T00:00:00Z",
							"Studios":      []map[string]any{{"Name": "S1"}},
							"People":       []map[string]any{{"Id": "p1", "Name": "ActorA", "Role": "Lead", "Type": "Actor"}},
							"MediaSources": []map[string]any{{"Size": 1024, "MediaStreams": []map[string]any{{"Type": "Video", "Codec": "hevc", "Width": 3840, "Height": 2160}}}},
							"UserData":     map[string]any{"IsFavorite": true, "PlayedPercentage": 66.5},
							"ImageTags":    map[string]string{"Primary": "p1"},
						},
					},
				})
				return
			}
			if q.Get("Ids") == "missing-999" {
				_ = json.NewEncoder(w).Encode(map[string]any{"TotalRecordCount": 0, "Items": []any{}})
				return
			}
			if q.Get("Recursive") == "false" {
				lastFolderQuery = r.URL.RawQuery
				_ = json.NewEncoder(w).Encode(map[string]any{
					"TotalRecordCount": 2,
					"Items": []map[string]any{
						{"Id": "folder-1", "Name": "2024", "Type": "Folder", "IsFolder": true, "ChildCount": 3},
						{"Id": "emby-99", "Name": "Feature Movie", "Type": "Movie", "IsFolder": false},
					},
				})
				return
			}
			lastMovieQuery = r.URL.RawQuery
			_ = json.NewEncoder(w).Encode(map[string]any{
				"TotalRecordCount": 1,
				"Items": []map[string]any{
					{"Id": "emby-99", "Name": "Feature Movie", "Type": "Movie"},
				},
			})
		case "/Items/emby-99/Ancestors":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": "folder-1", "Name": "2024", "Type": "Folder"},
				{"Id": "view-1", "Name": "日区电影", "Type": "CollectionFolder"},
			})
		case "/Genres":
			if r.URL.Query().Get("ParentId") != "view-1" {
				t.Fatalf("Genres ParentId = %q, want view-1", r.URL.Query().Get("ParentId"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Items": []map[string]any{{"Name": "Drama"}, {"Name": "Action"}},
			})
		case "/Items/emby-99/Images/Primary":
			lastImgMaxWidth = r.URL.Query().Get("maxWidth")
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xD9})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(embySrv.Close)

	if resp, raw := doTestRequest(t, env.client, http.MethodPut, ts.URL+"/api/config", map[string]any{
		"emby": map[string]any{
			"enabled":  true,
			"base_url": embySrv.URL,
			"api_key":  "emby-tok",
		},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config status=%d body=%s", resp.StatusCode, raw)
	}

	// 4. mode=folders root & child folder browse
	resp, raw = doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/library?mode=folders", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("folders root status=%d body=%s", resp.StatusCode, raw)
	}
	var rootBrowse struct {
		Items []emby.BrowseItem `json:"items"`
		Total int               `json:"total"`
	}
	_ = json.Unmarshal(raw, &rootBrowse)
	if rootBrowse.Total != 2 || !rootBrowse.Items[0].IsFolder || rootBrowse.Items[0].ID != "view-1" {
		t.Fatalf("unexpected folders root: %+v", rootBrowse)
	}

	resp, raw = doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/library?mode=folders&parent_id=view-1", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(lastFolderQuery, "ParentId=view-1") {
		t.Fatalf("folders child status=%d query=%q body=%s", resp.StatusCode, lastFolderQuery, raw)
	}
	var childBrowse struct {
		Items []emby.BrowseItem `json:"items"`
	}
	_ = json.Unmarshal(raw, &childBrowse)
	if len(childBrowse.Items) != 2 || !childBrowse.Items[0].IsFolder || childBrowse.Items[0].ChildCount != 3 {
		t.Fatalf("unexpected folders child: %+v", childBrowse)
	}

	// 5. mode=movies filter/sort/genre/person/name_starts_with forwarding
	resp, _ = doTestRequest(t, env.client, http.MethodGet,
		ts.URL+"/api/emby/library?mode=movies&sort_by=CommunityRating&sort_order=Ascending&filter=favorite&genre=Drama&name_starts_with=F&person=ActorA", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("filtered movies status=%d", resp.StatusCode)
	}
	for _, wantParam := range []string{"Filters=IsFavorite", "Genres=Drama", "NameStartsWith=F", "Person=ActorA", "SortBy=CommunityRating", "SortOrder=Ascending"} {
		if !strings.Contains(lastMovieQuery, wantParam) {
			t.Fatalf("movie query %q missing %q", lastMovieQuery, wantParam)
		}
	}

	// 6. GET /api/emby/items/{id}
	resp, raw = doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/items/emby-99", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET item detail status=%d body=%s", resp.StatusCode, raw)
	}
	var detail emby.ItemDetailResult
	if err := json.Unmarshal(raw, &detail); err != nil {
		t.Fatalf("unmarshal detail: %v", err)
	}
	if !detail.Configured || detail.Item.RuntimeMinutes != 90 || detail.Item.VideoCodec != "HEVC" || !detail.Item.IsFavorite || len(detail.Ancestors) != 2 {
		t.Fatalf("unexpected item detail: %+v", detail)
	}
	if resp, _ := doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/items/bad$id", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad id status = %d, want 400", resp.StatusCode)
	}
	if resp, _ := doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/items/missing-999", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing id status = %d, want 404", resp.StatusCode)
	}

	// 7. GET /api/emby/genres
	resp, raw = doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/genres?parent_id=view-1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET genres status=%d body=%s", resp.StatusCode, raw)
	}
	var genresResp struct {
		Configured bool     `json:"configured"`
		Items      []string `json:"items"`
	}
	_ = json.Unmarshal(raw, &genresResp)
	if !genresResp.Configured || !slices.Equal(genresResp.Items, []string{"Action", "Drama"}) {
		t.Fatalf("unexpected genres response: %+v", genresResp)
	}

	// 8. GET /api/emby/items/{id}/image/{kind}?maxWidth=...
	for _, badW := range []string{"0", "-10", "2001", "abc"} {
		if resp, _ := doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/items/emby-99/image/Primary?maxWidth="+badW, nil); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("maxWidth=%s status=%d, want 400", badW, resp.StatusCode)
		}
	}
	resp, imgBytes := doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/items/emby-99/image/Primary?maxWidth=420", nil)
	if resp.StatusCode != http.StatusOK || lastImgMaxWidth != "420" || len(imgBytes) != 4 {
		t.Fatalf("maxWidth=420 image status=%d maxWidth=%q len=%d", resp.StatusCode, lastImgMaxWidth, len(imgBytes))
	}
	if resp, _ := doTestRequest(t, env.client, http.MethodGet, ts.URL+"/api/emby/items/missing-999/image/Primary?maxWidth=420", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing image with maxWidth status=%d, want 404", resp.StatusCode)
	}
}

func mountEmbyActionTestRouter(t *testing.T, srv *Server) *httptest.Server {
	t.Helper()
	r := chi.NewRouter()
	r.Post("/api/emby/refresh", srv.handleRefreshEmbyLibrary)
	r.Post("/api/emby/items/{id}/played", srv.handleSetEmbyItemPlayed)
	r.Post("/api/emby/items/{id}/favorite", srv.handleSetEmbyItemFavorite)
	r.Post("/api/emby/items/{id}/refresh", srv.handleRefreshEmbyItem)
	r.Delete("/api/emby/items/{id}", srv.handleDeleteEmbyItem)
	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)
	return ts
}

func TestEmbyNativeActionHandlers(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	actionTS := mountEmbyActionTestRouter(t, env.srv)

	// 1. Unconfigured Emby returns 400 cleanly.
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/emby/refresh", nil},
		{http.MethodPost, "/api/emby/items/item-1/played", map[string]any{"played": true}},
		{http.MethodPost, "/api/emby/items/item-1/favorite", map[string]any{"favorite": true}},
		{http.MethodPost, "/api/emby/items/item-1/refresh", nil},
		{http.MethodDelete, "/api/emby/items/item-1", nil},
	} {
		resp, raw := doTestRequest(t, env.client, tc.method, actionTS.URL+tc.path, tc.body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("unconfigured %s %s status=%d body=%s, want 400", tc.method, tc.path, resp.StatusCode, raw)
		}
	}

	// 2. Setup mock Emby server tracking all action calls.
	const embyTok = "emby-action-token"
	var recorded []string
	var lastRefreshItemQuery string
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != embyTok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/Users":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": "u-admin", "Name": "Admin", "Policy": map[string]any{"IsAdministrator": true}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/Library/Refresh":
			recorded = append(recorded, "POST /Library/Refresh")
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/Items/view-jav/Refresh":
			recorded = append(recorded, "POST /Items/view-jav/Refresh?"+r.URL.RawQuery)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/Items/item-10/Refresh":
			lastRefreshItemQuery = r.URL.RawQuery
			recorded = append(recorded, "POST /Items/item-10/Refresh")
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/Users/u-admin/PlayedItems/item-10":
			recorded = append(recorded, r.Method+" /Users/u-admin/PlayedItems/item-10")
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/Users/u-admin/FavoriteItems/item-10":
			recorded = append(recorded, r.Method+" /Users/u-admin/FavoriteItems/item-10")
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/Items" && r.URL.Query().Get("Ids") == "item-del-ok":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"TotalRecordCount": 1,
				"Items": []map[string]any{{
					"Id":   "item-del-ok",
					"Name": "SSIS-001",
					"Type": "Movie",
					"Path": "/emby/jav/SSIS-001/SSIS-001.strm",
				}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/Items" && r.URL.Query().Get("Ids") == "item-del-root":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"TotalRecordCount": 1,
				"Items": []map[string]any{{
					"Id":       "item-del-root",
					"Name":     "JAV Root",
					"Type":     "Folder",
					"IsFolder": true,
					"Path":     "/emby/jav",
				}},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/Items/item-del-ok":
			recorded = append(recorded, "DELETE /Items/item-del-ok")
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/Items/item-del-root":
			recorded = append(recorded, "DELETE /Items/item-del-root")
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/Items/item-forbid":
			w.WriteHeader(http.StatusForbidden)
		case r.Method == http.MethodDelete && r.URL.Path == "/Items/item-ro":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("Read-only file system"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(embySrv.Close)

	strmRoot := t.TempDir()
	if resp, raw := doTestRequest(t, env.client, http.MethodPut, env.httpTS.URL+"/api/config", map[string]any{
		"jav_library": "/jav",
		"emby": map[string]any{
			"enabled":  true,
			"base_url": embySrv.URL,
			"api_key":  embyTok,
			"path_mappings": []map[string]string{
				{"cloud_prefix": "/jav", "emby_prefix": "/emby/jav"},
			},
		},
		"strm": map[string]any{
			"enabled":     true,
			"output_root": strmRoot,
			"layout_mode": "preserve_category",
		},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config status=%d body=%s", resp.StatusCode, raw)
	}

	// 3. POST /api/emby/refresh (full + specific library)
	resp, raw := doTestRequest(t, env.client, http.MethodPost, actionTS.URL+"/api/emby/refresh", nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true {
		t.Fatalf("POST /api/emby/refresh(full) status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doTestRequest(t, env.client, http.MethodPost, actionTS.URL+"/api/emby/refresh", map[string]any{"library_id": "view-jav"})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true {
		t.Fatalf("POST /api/emby/refresh(view-jav) status=%d body=%s", resp.StatusCode, raw)
	}

	// 4. POST /api/emby/items/{id}/played
	resp, raw = doTestRequest(t, env.client, http.MethodPost, actionTS.URL+"/api/emby/items/item-10/played", map[string]any{"played": true})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["played"] != true {
		t.Fatalf("played=true status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doTestRequest(t, env.client, http.MethodPost, actionTS.URL+"/api/emby/items/item-10/played", map[string]any{"played": false})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["played"] != false {
		t.Fatalf("played=false status=%d body=%s", resp.StatusCode, raw)
	}

	// 5. POST /api/emby/items/{id}/favorite
	resp, raw = doTestRequest(t, env.client, http.MethodPost, actionTS.URL+"/api/emby/items/item-10/favorite", map[string]any{"favorite": true})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["favorite"] != true {
		t.Fatalf("favorite=true status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doTestRequest(t, env.client, http.MethodPost, actionTS.URL+"/api/emby/items/item-10/favorite", map[string]any{"favorite": false})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["favorite"] != false {
		t.Fatalf("favorite=false status=%d body=%s", resp.StatusCode, raw)
	}

	// 6. POST /api/emby/items/{id}/refresh
	resp, raw = doTestRequest(t, env.client, http.MethodPost, actionTS.URL+"/api/emby/items/item-10/refresh", map[string]any{
		"replace_metadata": true,
		"replace_images":   true,
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["item_id"] != "item-10" {
		t.Fatalf("refresh item status=%d body=%s", resp.StatusCode, raw)
	}
	if !strings.Contains(lastRefreshItemQuery, "ReplaceAllMetadata=true") || !strings.Contains(lastRefreshItemQuery, "ReplaceAllImages=true") {
		t.Fatalf("unexpected refresh item query: %q", lastRefreshItemQuery)
	}

	// 7. DELETE /api/emby/items/{id} error paths (403 forbidden & 502 read-only)
	resp, raw = doTestRequest(t, env.client, http.MethodDelete, actionTS.URL+"/api/emby/items/item-forbid", nil)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(raw), "允许删除媒体") {
		t.Fatalf("forbidden delete status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = doTestRequest(t, env.client, http.MethodDelete, actionTS.URL+"/api/emby/items/item-ro", nil)
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(raw), "挂载目录写权限") {
		t.Fatalf("read-only delete status=%d body=%s", resp.StatusCode, raw)
	}

	// 8. DELETE /api/emby/items/{id} full联动: Emby + KuraKeep history/media_items + local .strm + cloud source
	ctx := context.Background()
	cloudDir := env.ms.ensurePath("/jav/SSIS-001")
	env.ms.addFile(cloudDir, "SSIS-001.mp4", 4096, 1700000000)

	h := &db.HistoryItem{
		Ts: 1700000100, MediaType: "jav", Action: "ingested",
		OriginalName: "SSIS-001.mp4", JavNumber: "SSIS-001",
		TargetDir: "/jav/SSIS-001", TargetDirID: cloudDir,
		KeptFiles: []string{"SSIS-001.mp4"}, EmbyItemID: "item-del-ok",
	}
	if err := env.db.InsertHistory(ctx, h); err != nil {
		t.Fatalf("InsertHistory: %v", err)
	}
	existingItems, err := env.db.FindMediaItemsByTargetDir(ctx, "/jav/SSIS-001")
	if err != nil {
		t.Fatalf("FindMediaItemsByTargetDir: %v", err)
	}
	var miID int64
	if len(existingItems) > 0 {
		miID = existingItems[0].ID
	} else {
		mi := &db.MediaItem{
			ItemKey:     "jav:/jav/SSIS-001",
			CategoryID:  "jav",
			Title:       "SSIS-001",
			Number:      "SSIS-001",
			TargetDir:   "/jav/SSIS-001",
			TargetDirID: cloudDir,
			HistoryID:   h.ID,
			EmbyItemID:  "item-del-ok",
		}
		if err := env.db.UpsertMediaItem(ctx, mi); err != nil {
			t.Fatalf("UpsertMediaItem: %v", err)
		}
		miID = mi.ID
	}

	// Create corresponding local .strm file under strmRoot
	localStrmDir := filepath.Join(strmRoot, "jav", "SSIS-001")
	if err := os.MkdirAll(localStrmDir, 0o755); err != nil {
		t.Fatalf("MkdirAll strm: %v", err)
	}
	localStrmPath := filepath.Join(localStrmDir, "SSIS-001.strm")
	if err := os.WriteFile(localStrmPath, []byte("http://example/play"), 0o644); err != nil {
		t.Fatalf("WriteFile strm: %v", err)
	}

	resp, raw = doTestRequest(t, env.client, http.MethodDelete, actionTS.URL+"/api/emby/items/item-del-ok", map[string]any{
		"clean_kurakeep":      true,
		"delete_cloud_source": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE item-del-ok status=%d body=%s", resp.StatusCode, raw)
	}
	var delResp struct {
		OK              bool     `json:"ok"`
		ItemID          string   `json:"item_id"`
		EmbyDeleted     bool     `json:"emby_deleted"`
		KuraKeepCleaned int      `json:"kurakeep_cleaned"`
		CloudDeleted    bool     `json:"cloud_deleted"`
		Warnings        []string `json:"warnings"`
	}
	if err := json.Unmarshal(raw, &delResp); err != nil {
		t.Fatalf("decode delete response: %v", err)
	}
	if !delResp.OK || delResp.ItemID != "item-del-ok" || !delResp.EmbyDeleted || delResp.KuraKeepCleaned != 2 || !delResp.CloudDeleted {
		t.Fatalf("unexpected delete response: %+v", delResp)
	}

	// Verify history marked deleted_emby, media_item deleted, local .strm removed, cloud dir removed.
	gotHist, err := env.db.GetHistory(ctx, h.ID)
	if err != nil || gotHist.Action != "deleted_emby" {
		t.Fatalf("expected history action=deleted_emby, got %+v err=%v", gotHist, err)
	}
	if _, err := env.db.GetMediaItem(ctx, miID); err == nil {
		t.Fatalf("expected media_item #%d to be deleted", miID)
	}
	if _, err := os.Stat(localStrmPath); !os.IsNotExist(err) {
		t.Fatalf("expected local strm %s to be deleted, stat err=%v", localStrmPath, err)
	}
	if entries, _ := env.ms.ListDir(ctx, "/jav"); len(entries) != 0 {
		t.Fatalf("expected cloud dir /jav/SSIS-001 to be deleted, remaining=%+v", entries)
	}

	// 9. Safety guard: attempting delete_cloud_source on library root (/jav) is blocked with warning!
	env.ms.ensurePath("/jav")
	resp, raw = doTestRequest(t, env.client, http.MethodDelete, actionTS.URL+"/api/emby/items/item-del-root?clean_kurakeep=false&delete_cloud_source=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE item-del-root status=%d body=%s", resp.StatusCode, raw)
	}
	delResp = struct {
		OK              bool     `json:"ok"`
		ItemID          string   `json:"item_id"`
		EmbyDeleted     bool     `json:"emby_deleted"`
		KuraKeepCleaned int      `json:"kurakeep_cleaned"`
		CloudDeleted    bool     `json:"cloud_deleted"`
		Warnings        []string `json:"warnings"`
	}{}
	if err := json.Unmarshal(raw, &delResp); err != nil {
		t.Fatalf("decode root delete response: %v", err)
	}
	if !delResp.OK || !delResp.EmbyDeleted || delResp.CloudDeleted || len(delResp.Warnings) == 0 {
		t.Fatalf("expected protected root cloud delete to be blocked with warning, got %+v", delResp)
	}
	if !strings.Contains(strings.Join(delResp.Warnings, ";"), "安全防护") {
		t.Fatalf("expected safety warning, got %v", delResp.Warnings)
	}

	// Verify expected Emby API requests were issued.
	for _, want := range []string{
		"POST /Library/Refresh",
		"POST /Users/u-admin/PlayedItems/item-10",
		"DELETE /Users/u-admin/PlayedItems/item-10",
		"POST /Users/u-admin/FavoriteItems/item-10",
		"DELETE /Users/u-admin/FavoriteItems/item-10",
		"POST /Items/item-10/Refresh",
		"DELETE /Items/item-del-ok",
	} {
		if !slices.Contains(recorded, want) {
			t.Fatalf("expected Emby call %q in %v", want, recorded)
		}
	}
}

func TestEmbyDeleteContainersGuardrailsAndSharedDirSafety(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	actionTS := mountEmbyActionTestRouter(t, env.srv)

	const embyTok = "emby-container-del-token"
	strmRoot := t.TempDir()

	var deletedEmbyIDs []string
	itemDetails := map[string]map[string]any{
		"view-root-cn": {
			"Id":       "view-root-cn",
			"Name":     "国产",
			"Type":     "CollectionFolder",
			"IsFolder": true,
			"Path":     "/emby/国产",
		},
		"user-view-all": {
			"Id":       "user-view-all",
			"Name":     "全部电影",
			"Type":     "UserView",
			"IsFolder": true,
			"Path":     "/emby",
		},
		"fld-91tims": {
			"Id":       "fld-91tims",
			"Name":     "91Tims原版福利",
			"Type":     "Folder",
			"IsFolder": true,
			"Path":     "/emby/国产/91Tims原版福利",
		},
		"series-s1": {
			"Id":       "series-s1",
			"Name":     "某合集剧集",
			"Type":     "Series",
			"IsFolder": false, // verify isEmbyContainerType detects Series even when IsFolder is false
			"Path":     "/emby/国产/某合集剧集",
		},
		"fld-cat-root": {
			"Id":       "fld-cat-root",
			"Name":     "国产分类根",
			"Type":     "Folder",
			"IsFolder": true,
			"Path":     "/emby/国产",
		},
		"fld-local-strm-root": {
			"Id":       "fld-local-strm-root",
			"Name":     "STRM根目录",
			"Type":     "Folder",
			"IsFolder": true,
			"Path":     strmRoot,
		},
		"fld-local-cat-root": {
			"Id":       "fld-local-cat-root",
			"Name":     "本地国产根",
			"Type":     "Folder",
			"IsFolder": true,
			"Path":     filepath.Join(strmRoot, "国产"),
		},
		"ep-shared-1": {
			"Id":       "ep-shared-1",
			"Name":     "EP01",
			"Type":     "Episode",
			"IsFolder": false,
			"Path":     "/emby/国产/共享剧集S01/EP01.strm",
		},
	}

	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != embyTok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/Items":
			id := r.URL.Query().Get("Ids")
			w.Header().Set("Content-Type", "application/json")
			if dto, ok := itemDetails[id]; ok {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"TotalRecordCount": 1,
					"Items":            []any{dto},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"TotalRecordCount": 0, "Items": []any{}})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/Items/"):
			id := strings.TrimPrefix(r.URL.Path, "/Items/")
			deletedEmbyIDs = append(deletedEmbyIDs, id)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(embySrv.Close)

	if resp, raw := doTestRequest(t, env.client, http.MethodPut, env.httpTS.URL+"/api/config", map[string]any{
		"cn_library": "/115open/kurakeep/media/国产",
		"emby": map[string]any{
			"enabled":  true,
			"base_url": embySrv.URL,
			"api_key":  embyTok,
			"path_mappings": []map[string]string{
				{"cloud_prefix": "/115open/kurakeep/media/国产", "emby_prefix": "/emby/国产"},
			},
		},
		"strm": map[string]any{
			"enabled":     true,
			"output_root": strmRoot,
			"layout_mode": "preserve_category",
		},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config status=%d body=%s", resp.StatusCode, raw)
	}

	// 1. Deleting CollectionFolder or UserView is blocked with HTTP 400 and NEVER calls Emby DELETE.
	for _, viewID := range []string{"view-root-cn", "user-view-all"} {
		resp, raw := doTestRequest(t, env.client, http.MethodDelete, actionTS.URL+"/api/emby/items/"+viewID, map[string]any{
			"clean_kurakeep":      true,
			"delete_cloud_source": true,
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("DELETE %s status=%d body=%s, want 400", viewID, resp.StatusCode, raw)
		}
		if !strings.Contains(string(raw), "顶层媒体分库") {
			t.Fatalf("DELETE %s expected top-level library guard message, body=%s", viewID, raw)
		}
	}
	if len(deletedEmbyIDs) != 0 {
		t.Fatalf("Emby DELETE must not be called for CollectionFolder/UserView, got %v", deletedEmbyIDs)
	}

	// 2. Deleting a Folder (91Tims原版福利 with nested 288VIP) cascades KuraKeep DB, local STRM subtree, and cloud dir,
	//    while leaving sibling 91Tims原版福利2 completely untouched!
	ctx := context.Background()
	cnRoot := "/115open/kurakeep/media/国产"
	dirParent := env.ms.ensurePath(cnRoot + "/91Tims原版福利")
	dirChild := env.ms.ensurePath(cnRoot + "/91Tims原版福利/288VIP")
	dirSibling := env.ms.ensurePath(cnRoot + "/91Tims原版福利2")
	env.ms.addFile(dirParent, "root_clip.mp4", 1024, 1700000000)
	env.ms.addFile(dirChild, "vip_clip.mp4", 2048, 1700000001)
	env.ms.addFile(dirSibling, "sibling_clip.mp4", 3072, 1700000002)

	hParent := &db.HistoryItem{
		Ts: 1700001001, MediaType: "cn", Action: "ingested",
		OriginalName: "root_clip.mp4", TargetDir: cnRoot + "/91Tims原版福利", TargetDirID: dirParent,
		KeptFiles: []string{"root_clip.mp4"},
	}
	hChild := &db.HistoryItem{
		Ts: 1700001002, MediaType: "cn", Action: "ingested",
		OriginalName: "vip_clip.mp4", TargetDir: cnRoot + "/91Tims原版福利/288VIP", TargetDirID: dirChild,
		KeptFiles: []string{"vip_clip.mp4"},
	}
	hSibling := &db.HistoryItem{
		Ts: 1700001003, MediaType: "cn", Action: "ingested",
		OriginalName: "sibling_clip.mp4", TargetDir: cnRoot + "/91Tims原版福利2", TargetDirID: dirSibling,
		KeptFiles: []string{"sibling_clip.mp4"},
	}
	for _, h := range []*db.HistoryItem{hParent, hChild, hSibling} {
		if err := env.db.InsertHistory(ctx, h); err != nil {
			t.Fatalf("InsertHistory(%s): %v", h.OriginalName, err)
		}
	}

	resolveMediaItemForDir := func(targetDir, fallbackKey, title, dirID string, histID int64, embyID string) int64 {
		t.Helper()
		if existing, err := env.db.FindMediaItemsByTargetDir(ctx, targetDir); err == nil {
			for _, it := range existing {
				if (histID > 0 && it.HistoryID == histID) || (embyID != "" && it.EmbyItemID == embyID) {
					return it.ID
				}
			}
			if len(existing) == 1 && embyID == "" {
				return existing[0].ID
			}
		}
		mi := &db.MediaItem{
			ItemKey:     fallbackKey,
			CategoryID:  "cn",
			Title:       title,
			TargetDir:   targetDir,
			TargetDirID: dirID,
			HistoryID:   histID,
			EmbyItemID:  embyID,
		}
		if err := env.db.UpsertMediaItem(ctx, mi); err != nil {
			t.Fatalf("UpsertMediaItem(%s): %v", mi.ItemKey, err)
		}
		return mi.ID
	}

	miParentID := resolveMediaItemForDir(cnRoot+"/91Tims原版福利", "cn:91tims:root", "root_clip", dirParent, hParent.ID, "")
	miChildID := resolveMediaItemForDir(cnRoot+"/91Tims原版福利/288VIP", "cn:91tims:vip", "vip_clip", dirChild, hChild.ID, "")
	miSiblingID := resolveMediaItemForDir(cnRoot+"/91Tims原版福利2", "cn:91tims2:sib", "sibling_clip", dirSibling, hSibling.ID, "")

	// Build local STRM tree under strmRoot/国产/...
	strmParentDir := filepath.Join(strmRoot, "国产", "91Tims原版福利")
	strmChildDir := filepath.Join(strmParentDir, "288VIP")
	strmSiblingDir := filepath.Join(strmRoot, "国产", "91Tims原版福利2")
	for _, d := range []string{strmChildDir, strmSiblingDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", d, err)
		}
	}
	for _, f := range []string{
		filepath.Join(strmParentDir, "root_clip.strm"),
		filepath.Join(strmParentDir, "poster.jpg"),
		filepath.Join(strmChildDir, "vip_clip.strm"),
		filepath.Join(strmChildDir, "vip_clip.nfo"),
		filepath.Join(strmSiblingDir, "sibling_clip.strm"),
	} {
		if err := os.WriteFile(f, []byte("test"), 0o644); err != nil {
			t.Fatalf("WriteFile %s: %v", f, err)
		}
	}

	resp, raw := doTestRequest(t, env.client, http.MethodDelete, actionTS.URL+"/api/emby/items/fld-91tims", map[string]any{
		"clean_kurakeep":      true,
		"delete_cloud_source": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE fld-91tims status=%d body=%s", resp.StatusCode, raw)
	}
	var delResp struct {
		OK              bool     `json:"ok"`
		EmbyDeleted     bool     `json:"emby_deleted"`
		KuraKeepCleaned int      `json:"kurakeep_cleaned"`
		CloudDeleted    bool     `json:"cloud_deleted"`
		Warnings        []string `json:"warnings"`
	}
	if err := json.Unmarshal(raw, &delResp); err != nil {
		t.Fatalf("decode fld-91tims resp: %v", err)
	}
	if !delResp.OK || !delResp.EmbyDeleted || !delResp.CloudDeleted || delResp.KuraKeepCleaned < 4 || len(delResp.Warnings) != 0 {
		t.Fatalf("unexpected fld-91tims delete response: %+v", delResp)
	}

	// Verify parent + child KuraKeep records cleaned; sibling untouched.
	for _, hid := range []int64{hParent.ID, hChild.ID} {
		h, err := env.db.GetHistory(ctx, hid)
		if err != nil || h.Action != "deleted_emby" {
			t.Fatalf("expected history #%d deleted_emby, got %+v err=%v", hid, h, err)
		}
	}
	if hSib, err := env.db.GetHistory(ctx, hSibling.ID); err != nil || hSib.Action != "ingested" {
		t.Fatalf("sibling history must stay ingested, got %+v err=%v", hSib, err)
	}
	for _, mid := range []int64{miParentID, miChildID} {
		if _, err := env.db.GetMediaItem(ctx, mid); err == nil {
			t.Fatalf("expected media_item #%d to be deleted", mid)
		}
	}
	if _, err := env.db.GetMediaItem(ctx, miSiblingID); err != nil {
		t.Fatalf("sibling media_item must remain intact, err=%v", err)
	}

	// Verify local STRM subtree removed completely; sibling and category root intact.
	if _, err := os.Stat(strmParentDir); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed, stat err=%v", strmParentDir, err)
	}
	if _, err := os.Stat(filepath.Join(strmSiblingDir, "sibling_clip.strm")); err != nil {
		t.Fatalf("sibling local strm must remain intact, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(strmRoot, "国产")); err != nil {
		t.Fatalf("category root local strm dir must remain intact, err=%v", err)
	}

	// Verify cloud parent folder removed cleanly (no empty shell left); sibling cloud folder untouched.
	cloudEntries, err := env.ms.ListDir(ctx, cnRoot)
	if err != nil {
		t.Fatalf("ListDir %s: %v", cnRoot, err)
	}
	if len(cloudEntries) != 1 || cloudEntries[0].Name != "91Tims原版福利2" {
		t.Fatalf("expected only sibling cloud dir remaining, got %+v", cloudEntries)
	}

	// 3. Deleting a Series container (even if IsFolder=false) cascades Season/nested records, STRM, and cloud dir.
	seriesDir := env.ms.ensurePath(cnRoot + "/某合集剧集")
	season1Dir := env.ms.ensurePath(cnRoot + "/某合集剧集/Season 01")
	env.ms.addFile(season1Dir, "S01E01.mp4", 2048, 1700000010)
	hSeries := &db.HistoryItem{
		Ts: 1700002001, MediaType: "cn", Action: "ingested",
		OriginalName: "S01E01.mp4", TargetDir: cnRoot + "/某合集剧集/Season 01", TargetDirID: season1Dir,
		KeptFiles: []string{"S01E01.mp4"},
	}
	if err := env.db.InsertHistory(ctx, hSeries); err != nil {
		t.Fatalf("InsertHistory series: %v", err)
	}
	miSeriesID := resolveMediaItemForDir(cnRoot+"/某合集剧集/Season 01", "cn:series:s01e01", "S01E01", season1Dir, hSeries.ID, "")
	strmSeriesDir := filepath.Join(strmRoot, "国产", "某合集剧集")
	if err := os.MkdirAll(filepath.Join(strmSeriesDir, "Season 01"), 0o755); err != nil {
		t.Fatalf("MkdirAll series strm: %v", err)
	}
	if err := os.WriteFile(filepath.Join(strmSeriesDir, "Season 01", "S01E01.strm"), []byte("play"), 0o644); err != nil {
		t.Fatalf("WriteFile series strm: %v", err)
	}
	_ = seriesDir

	resp, raw = doTestRequest(t, env.client, http.MethodDelete, actionTS.URL+"/api/emby/items/series-s1", map[string]any{
		"clean_kurakeep":      true,
		"delete_cloud_source": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE series-s1 status=%d body=%s", resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &delResp); err != nil || !delResp.OK || !delResp.CloudDeleted || delResp.KuraKeepCleaned < 2 {
		t.Fatalf("unexpected series-s1 delete resp: %+v err=%v", delResp, err)
	}
	if _, err := os.Stat(strmSeriesDir); !os.IsNotExist(err) {
		t.Fatalf("expected series local strm dir %s removed, stat err=%v", strmSeriesDir, err)
	}
	if _, err := env.db.GetMediaItem(ctx, miSeriesID); err == nil {
		t.Fatalf("expected series media_item deleted")
	}
	if entries, err := env.ms.ListDir(ctx, cnRoot); err != nil || len(entries) != 1 || entries[0].Name != "91Tims原版福利2" {
		t.Fatalf("expected cloud series dir %s to be deleted, remaining=%+v err=%v", cnRoot+"/某合集剧集", entries, err)
	}

	// 4. Protected category roots & STRM OutputRoot cannot be deleted on either local STRM or cloud storage.
	for _, tc := range []struct {
		itemID      string
		deleteCloud bool
	}{
		{itemID: "fld-cat-root", deleteCloud: true},
		{itemID: "fld-local-strm-root", deleteCloud: false},
		{itemID: "fld-local-cat-root", deleteCloud: false},
	} {
		resp, raw = doTestRequest(t, env.client, http.MethodDelete, actionTS.URL+"/api/emby/items/"+tc.itemID, map[string]any{
			"clean_kurakeep":      true,
			"delete_cloud_source": tc.deleteCloud,
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("DELETE %s status=%d body=%s", tc.itemID, resp.StatusCode, raw)
		}
		delResp = struct {
			OK              bool     `json:"ok"`
			EmbyDeleted     bool     `json:"emby_deleted"`
			KuraKeepCleaned int      `json:"kurakeep_cleaned"`
			CloudDeleted    bool     `json:"cloud_deleted"`
			Warnings        []string `json:"warnings"`
		}{}
		if err := json.Unmarshal(raw, &delResp); err != nil {
			t.Fatalf("decode %s resp: %v", tc.itemID, err)
		}
		if delResp.CloudDeleted || !strings.Contains(strings.Join(delResp.Warnings, ";"), "安全防护") {
			t.Fatalf("expected %s to be blocked by safety guardrail, got %+v", tc.itemID, delResp)
		}
	}
	if _, err := os.Stat(filepath.Join(strmSiblingDir, "sibling_clip.strm")); err != nil {
		t.Fatalf("protected root guard failed: sibling strm missing, err=%v", err)
	}
	if entries, err := env.ms.ListDir(ctx, cnRoot); err != nil || len(entries) != 1 || entries[0].Name != "91Tims原版福利2" {
		t.Fatalf("protected cloud root guard failed: entries=%+v err=%v", entries, err)
	}

	// 5. Deleting a single Episode in a multi-episode shared directory removes ONLY that episode across DB/STRM/cloud.
	sharedCloudDir := env.ms.ensurePath(cnRoot + "/共享剧集S01")
	env.ms.addFile(sharedCloudDir, "EP01.mp4", 1024, 1700000100)
	env.ms.addFile(sharedCloudDir, "EP02.mp4", 2048, 1700000101)

	hEp1 := &db.HistoryItem{
		Ts: 1700003001, MediaType: "cn", Action: "ingested",
		OriginalName: "EP01.mp4", TargetDir: cnRoot + "/共享剧集S01", TargetDirID: sharedCloudDir,
		KeptFiles: []string{"EP01.mp4"}, EmbyItemID: "ep-shared-1",
	}
	hEp2 := &db.HistoryItem{
		Ts: 1700003002, MediaType: "cn", Action: "ingested",
		OriginalName: "EP02.mp4", TargetDir: cnRoot + "/共享剧集S01", TargetDirID: sharedCloudDir,
		KeptFiles: []string{"EP02.mp4"}, EmbyItemID: "ep-shared-2",
	}
	for _, h := range []*db.HistoryItem{hEp1, hEp2} {
		if err := env.db.InsertHistory(ctx, h); err != nil {
			t.Fatalf("InsertHistory(%s): %v", h.OriginalName, err)
		}
	}
	miEp1ID := resolveMediaItemForDir(cnRoot+"/共享剧集S01", "cn:shared:ep01", "EP01", sharedCloudDir, hEp1.ID, "ep-shared-1")
	miEp2ID := resolveMediaItemForDir(cnRoot+"/共享剧集S01", "cn:shared:ep02", "EP02", sharedCloudDir, hEp2.ID, "ep-shared-2")
	if err := env.db.UpsertMediaFile(ctx, &db.MediaFile{MediaItemID: miEp1ID, Kind: "video", FileName: "EP01.mp4", FilePath: cnRoot + "/共享剧集S01/EP01.mp4"}); err != nil {
		t.Fatalf("UpsertMediaFile ep1: %v", err)
	}
	if err := env.db.UpsertMediaFile(ctx, &db.MediaFile{MediaItemID: miEp2ID, Kind: "video", FileName: "EP02.mp4", FilePath: cnRoot + "/共享剧集S01/EP02.mp4"}); err != nil {
		t.Fatalf("UpsertMediaFile ep2: %v", err)
	}

	sharedStrmDir := filepath.Join(strmRoot, "国产", "共享剧集S01")
	if err := os.MkdirAll(sharedStrmDir, 0o755); err != nil {
		t.Fatalf("MkdirAll sharedStrmDir: %v", err)
	}
	ep1Strm := filepath.Join(sharedStrmDir, "EP01.strm")
	ep2Strm := filepath.Join(sharedStrmDir, "EP02.strm")
	if err := os.WriteFile(ep1Strm, []byte("ep1"), 0o644); err != nil {
		t.Fatalf("WriteFile ep1Strm: %v", err)
	}
	if err := os.WriteFile(ep2Strm, []byte("ep2"), 0o644); err != nil {
		t.Fatalf("WriteFile ep2Strm: %v", err)
	}

	resp, raw = doTestRequest(t, env.client, http.MethodDelete, actionTS.URL+"/api/emby/items/ep-shared-1", map[string]any{
		"clean_kurakeep":      true,
		"delete_cloud_source": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE ep-shared-1 status=%d body=%s", resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &delResp); err != nil || !delResp.OK || !delResp.CloudDeleted {
		t.Fatalf("unexpected ep-shared-1 delete resp: %+v err=%v", delResp, err)
	}

	// EP01 removed across DB, STRM, and cloud; EP02 completely intact across DB, STRM, and cloud!
	if _, err := env.db.GetMediaItem(ctx, miEp1ID); err == nil {
		t.Fatalf("expected miEp1 deleted")
	}
	if _, err := env.db.GetMediaItem(ctx, miEp2ID); err != nil {
		t.Fatalf("expected miEp2 intact, err=%v", err)
	}
	if gotH1, err := env.db.GetHistory(ctx, hEp1.ID); err != nil || gotH1.Action != "deleted_emby" {
		t.Fatalf("expected hEp1 deleted_emby, got %+v err=%v", gotH1, err)
	}
	if gotH2, err := env.db.GetHistory(ctx, hEp2.ID); err != nil || gotH2.Action != "ingested" {
		t.Fatalf("expected hEp2 still ingested, got %+v err=%v", gotH2, err)
	}
	if _, err := os.Stat(ep1Strm); !os.IsNotExist(err) {
		t.Fatalf("expected ep1Strm deleted, stat err=%v", err)
	}
	if _, err := os.Stat(ep2Strm); err != nil {
		t.Fatalf("expected ep2Strm intact, err=%v", err)
	}
	remShared, err := env.ms.ListDir(ctx, sharedCloudDir)
	if err != nil {
		t.Fatalf("ListDir sharedCloudDir: %v", err)
	}
	if len(remShared) != 1 || remShared[0].Name != "EP02.mp4" {
		t.Fatalf("expected only EP02.mp4 remaining in shared cloud dir, got %+v", remShared)
	}
}

func TestIsProtectedLocalStrmDir(t *testing.T) {
	root := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.JavLibrary = "/115/日区"
	cfg.CnLibrary = "/115/国产"
	cfg.Strm.OutputRoot = root
	cfg.Strm.LayoutMode = config.StrmLayoutPreserveCategory
	cfg.Strm.ExtraSyncDirs = []config.StrmExtraSyncDir{
		{ID: "e1", Name: "Extra", CloudDir: "/115/extra", LocalSubdir: "special/extra", Enabled: true},
	}
	cfg.Strm.PrefixRules = []config.StrmPrefixRule{
		{CloudPrefix: "/115/vip", LocalSubdir: "vip_root"},
	}
	cfg.Normalize()

	// Protected: output root itself, outside paths, category roots, top-level depth<2, extra/prefix roots & ancestors.
	for _, p := range []string{
		root,
		filepath.Dir(root),
		filepath.Join(root, "国产"),
		filepath.Join(root, "日区"),
		filepath.Join(root, "jav"),
		filepath.Join(root, "cn"),
		filepath.Join(root, "unconfigured_top_level"),
		filepath.Join(root, "special"),
		filepath.Join(root, "special", "extra"),
		filepath.Join(root, "vip_root"),
	} {
		if !isProtectedLocalStrmDir(cfg, root, p) {
			t.Fatalf("expected %q to be protected under %q", p, root)
		}
	}

	// Allowed: concrete collection/series subdirs at depth >= 2 outside protected roots.
	for _, p := range []string{
		filepath.Join(root, "国产", "91Tims原版福利"),
		filepath.Join(root, "国产", "91Tims原版福利", "288VIP"),
		filepath.Join(root, "special", "extra", "CollectionA"),
		filepath.Join(root, "vip_root", "SeriesB"),
	} {
		if isProtectedLocalStrmDir(cfg, root, p) {
			t.Fatalf("expected %q NOT to be protected under %q", p, root)
		}
	}

	// flat_legacy still blocks configured category roots while allowing non-root leaf dirs.
	flatCfg := cfg.Clone()
	flatCfg.Strm.LayoutMode = config.StrmLayoutFlatLegacy
	if !isProtectedLocalStrmDir(flatCfg, root, filepath.Join(root, "国产")) {
		t.Fatalf("expected category root to remain protected in flat_legacy")
	}
	if isProtectedLocalStrmDir(flatCfg, root, filepath.Join(root, "91Tims原版福利")) {
		t.Fatalf("expected concrete folder to be allowed in flat_legacy")
	}
}

func TestEmbyDeleteFallbackManagedClosureAndCrossMountTail(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	actionTS := mountEmbyActionTestRouter(t, env.srv)

	const embyTok = "emby-fallback-del-token"
	strmRoot := t.TempDir()
	cnRoot := "/115open/kurakeep/media/国产"

	var (
		deleteAttempts  []string
		mediaUpdatedReq []map[string]string
		refreshCalls    []string
	)
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != embyTok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/Items":
			id := r.URL.Query().Get("Ids")
			w.Header().Set("Content-Type", "application/json")
			switch id {
			case "fld-sizu":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"TotalRecordCount": 1,
					"Items": []map[string]any{{
						"Id":       "fld-sizu",
						"ParentId": "parent-cn-folder",
						"Name":     "丝足玩家",
						"Type":     "Folder",
						"IsFolder": true,
						"Path":     "/media/国产/丝足玩家",
					}},
				})
			case "fld-unmatched":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"TotalRecordCount": 1,
					"Items": []map[string]any{{
						"Id":       "fld-unmatched",
						"ParentId": "parent-cn-folder",
						"Name":     "不存在的目录",
						"Type":     "Folder",
						"IsFolder": true,
						"Path":     "/other/unknown/不存在的目录",
					}},
				})
			case "fld-cat-root-nomap":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"TotalRecordCount": 1,
					"Items": []map[string]any{{
						"Id":       "fld-cat-root-nomap",
						"ParentId": "view-cn",
						"Name":     "国产",
						"Type":     "Folder",
						"IsFolder": true,
						"Path":     "/media/国产",
					}},
				})
			case "item-single-tail":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"TotalRecordCount": 1,
					"Items": []map[string]any{{
						"Id":       "item-single-tail",
						"ParentId": "broken-parent",
						"Name":     "单集测试",
						"Type":     "Movie",
						"IsFolder": false,
						"Path":     "/media/国产/保留合集/keep.strm",
					}},
				})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"TotalRecordCount": 0, "Items": []any{}})
			}
		case r.Method == http.MethodGet && r.URL.Path == "/Items/fld-sizu/Ancestors":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": "parent-cn-folder", "Name": "国产", "Type": "Folder"},
				{"Id": "view-cn", "Name": "国产影视", "Type": "CollectionFolder"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/Items/item-single-tail/Ancestors":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": "broken-parent", "Name": "保留合集", "Type": "Folder"},
				{"Id": "view-cn", "Name": "国产影视", "Type": "CollectionFolder"},
			})
		case (r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/Items")) ||
			(r.Method == http.MethodPost && r.URL.Path == "/Items/Delete"):
			deleteAttempts = append(deleteAttempts, r.Method+" "+r.URL.RequestURI())
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("Value cannot be null. (Parameter 'user')"))
		case r.Method == http.MethodPost && r.URL.Path == "/Library/Media/Updated":
			var body struct {
				Updates []map[string]string `json:"Updates"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mediaUpdatedReq = append(mediaUpdatedReq, body.Updates...)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/Items/broken-parent/Refresh":
			refreshCalls = append(refreshCalls, r.URL.Path+"(404)")
			http.NotFound(w, r)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/Refresh"):
			refreshCalls = append(refreshCalls, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(embySrv.Close)

	// Intentionally leave emby.path_mappings EMPTY to verify cross-mount tail resolution & cloud inference.
	if resp, raw := doTestRequest(t, env.client, http.MethodPut, env.httpTS.URL+"/api/config", map[string]any{
		"cn_library": cnRoot,
		"emby": map[string]any{
			"enabled":       true,
			"base_url":      embySrv.URL,
			"api_key":       embyTok,
			"path_mappings": []map[string]string{},
		},
		"strm": map[string]any{
			"enabled":     true,
			"output_root": strmRoot,
			"layout_mode": "preserve_category",
		},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config status=%d body=%s", resp.StatusCode, raw)
	}

	ctx := context.Background()
	sizuCloudDir := env.ms.ensurePath(cnRoot + "/丝足玩家")
	keepCloudDir := env.ms.ensurePath(cnRoot + "/保留合集")
	env.ms.addFile(sizuCloudDir, "01.mp4", 4096, 1700000000)
	env.ms.addFile(keepCloudDir, "keep.mp4", 2048, 1700000001)

	hSizu := &db.HistoryItem{
		Ts: 1700004001, MediaType: "cn", Action: "ingested",
		OriginalName: "01.mp4", TargetDir: cnRoot + "/丝足玩家", TargetDirID: sizuCloudDir,
		KeptFiles: []string{"01.mp4"},
	}
	if err := env.db.InsertHistory(ctx, hSizu); err != nil {
		t.Fatalf("InsertHistory sizu: %v", err)
	}
	var miSizuID int64
	if existing, err := env.db.FindMediaItemsByTargetDir(ctx, cnRoot+"/丝足玩家"); err == nil && len(existing) > 0 {
		miSizuID = existing[0].ID
	} else {
		mi := &db.MediaItem{
			ItemKey:     "cn:sizu:01",
			CategoryID:  "cn",
			Title:       "丝足玩家",
			TargetDir:   cnRoot + "/丝足玩家",
			TargetDirID: sizuCloudDir,
			HistoryID:   hSizu.ID,
		}
		if err := env.db.UpsertMediaItem(ctx, mi); err != nil {
			t.Fatalf("UpsertMediaItem sizu: %v", err)
		}
		miSizuID = mi.ID
	}

	strmSizuDir := filepath.Join(strmRoot, "国产", "丝足玩家")
	strmKeepDir := filepath.Join(strmRoot, "国产", "保留合集")
	for _, d := range []string{strmSizuDir, strmKeepDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", d, err)
		}
	}
	if err := os.WriteFile(filepath.Join(strmSizuDir, "01.strm"), []byte("http://play/01"), 0o644); err != nil {
		t.Fatalf("WriteFile 01.strm: %v", err)
	}
	if err := os.WriteFile(filepath.Join(strmKeepDir, "keep.strm"), []byte("http://play/keep"), 0o644); err != nil {
		t.Fatalf("WriteFile keep.strm: %v", err)
	}

	// 1. Reproduce user screenshot scenario: Emby 400 user-context error -> KuraKeep managed fallback succeeds!
	resp, raw := doTestRequest(t, env.client, http.MethodDelete, actionTS.URL+"/api/emby/items/fld-sizu", map[string]any{
		"clean_kurakeep":      true,
		"delete_cloud_source": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE fld-sizu fallback status=%d body=%s", resp.StatusCode, raw)
	}
	var fbResp struct {
		OK                   bool     `json:"ok"`
		ItemID               string   `json:"item_id"`
		EmbyDeleted          bool     `json:"emby_deleted"`
		EmbyRefreshTriggered bool     `json:"emby_refresh_triggered"`
		StrmDeleted          int      `json:"strm_deleted"`
		KuraKeepCleaned      int      `json:"kurakeep_cleaned"`
		CloudDeleted         bool     `json:"cloud_deleted"`
		Warnings             []string `json:"warnings"`
	}
	if err := json.Unmarshal(raw, &fbResp); err != nil {
		t.Fatalf("decode fallback response: %v", err)
	}
	if !fbResp.OK || fbResp.ItemID != "fld-sizu" || fbResp.EmbyDeleted || !fbResp.EmbyRefreshTriggered ||
		fbResp.StrmDeleted <= 0 || fbResp.KuraKeepCleaned < 2 || !fbResp.CloudDeleted {
		t.Fatalf("unexpected fallback delete response: %+v", fbResp)
	}
	if len(fbResp.Warnings) == 0 || !strings.Contains(fbResp.Warnings[0], "Emby 原生删除受限") || strings.Contains(fbResp.Warnings[0], "Value cannot be null") {
		t.Fatalf("expected concise fallback warning note without raw English error, got %v", fbResp.Warnings)
	}
	if len(deleteAttempts) != 3 {
		t.Fatalf("expected 3 Emby delete fallback attempts, got %v", deleteAttempts)
	}
	if len(mediaUpdatedReq) == 0 || mediaUpdatedReq[0]["Path"] != "/media/国产/丝足玩家" || mediaUpdatedReq[0]["UpdateType"] != "Deleted" {
		t.Fatalf("expected /Library/Media/Updated Deleted notification, got %+v", mediaUpdatedReq)
	}
	if !slices.Contains(refreshCalls, "/Items/parent-cn-folder/Refresh") {
		t.Fatalf("expected scoped parent refresh call, got %v", refreshCalls)
	}
	if _, err := os.Stat(strmSizuDir); !os.IsNotExist(err) {
		t.Fatalf("expected local STRM dir %s removed, stat err=%v", strmSizuDir, err)
	}
	if _, err := os.Stat(filepath.Join(strmKeepDir, "keep.strm")); err != nil {
		t.Fatalf("sibling local STRM must stay intact, err=%v", err)
	}
	if entries, err := env.ms.ListDir(ctx, cnRoot); err != nil || len(entries) != 1 || entries[0].Name != "保留合集" {
		t.Fatalf("expected cloud dir 丝足玩家 deleted and 保留合集 kept, got %+v err=%v", entries, err)
	}
	if gotH, err := env.db.GetHistory(ctx, hSizu.ID); err != nil || gotH.Action != "deleted_emby" {
		t.Fatalf("expected history marked deleted_emby, got %+v err=%v", gotH, err)
	}
	if _, err := env.db.GetMediaItem(ctx, miSizuID); err == nil {
		t.Fatalf("expected media_item #%d removed", miSizuID)
	}

	// 2a. Emby 400 with clean_kurakeep=false & delete_cloud_source=false returns error directly (no fake success).
	resp, raw = doTestRequest(t, env.client, http.MethodDelete, actionTS.URL+"/api/emby/items/fld-unmatched", map[string]any{
		"clean_kurakeep":      false,
		"delete_cloud_source": false,
	})
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("no-fallback delete status=%d body=%s, want 502", resp.StatusCode, raw)
	}
	if !strings.Contains(string(raw), "Value cannot be null. (Parameter 'user')") {
		t.Fatalf("expected Emby raw error in response, body=%s", raw)
	}

	// 2b. Emby 400 with fallback enabled but nothing matched on local STRM / cloud must fail and keep DB intact.
	hUnmatched := &db.HistoryItem{
		Ts: 1700004009, MediaType: "cn", Action: "ingested",
		OriginalName: "orphan.mp4", TargetDir: cnRoot + "/保留合集", TargetDirID: keepCloudDir,
		KeptFiles: []string{"orphan.mp4"}, EmbyItemID: "fld-unmatched",
	}
	if err := env.db.InsertHistory(ctx, hUnmatched); err != nil {
		t.Fatalf("InsertHistory unmatched: %v", err)
	}
	resp, raw = doTestRequest(t, env.client, http.MethodDelete, actionTS.URL+"/api/emby/items/fld-unmatched", map[string]any{
		"clean_kurakeep":      true,
		"delete_cloud_source": false,
	})
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("unmatched fallback status=%d body=%s, want 502", resp.StatusCode, raw)
	}
	if !strings.Contains(string(raw), "未匹配到可删除的本地 STRM 或云盘源路径") {
		t.Fatalf("expected unmatched closure hint in error, body=%s", raw)
	}
	if gotH, err := env.db.GetHistory(ctx, hUnmatched.ID); err != nil || gotH.Action != "ingested" {
		t.Fatalf("DB history must NOT be wiped when fallback deleted nothing, got %+v err=%v", gotH, err)
	}

	// 3. Cross-mount tail protection: without PathMappings, /media/国产 MUST be rejected as a protected category root!
	resp, raw = doTestRequest(t, env.client, http.MethodDelete, actionTS.URL+"/api/emby/items/fld-cat-root-nomap", map[string]any{
		"clean_kurakeep":      true,
		"delete_cloud_source": true,
	})
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("category root fallback delete status=%d body=%s, want 502", resp.StatusCode, raw)
	}
	if !strings.Contains(string(raw), "安全防护") {
		t.Fatalf("expected safety guardrail detail in error for /media/国产, body=%s", raw)
	}
	if _, err := os.Stat(filepath.Join(strmKeepDir, "keep.strm")); err != nil {
		t.Fatalf("category root guard failed: keep.strm missing, err=%v", err)
	}
	if entries, err := env.ms.ListDir(ctx, cnRoot); err != nil || len(entries) != 1 || entries[0].Name != "保留合集" {
		t.Fatalf("category root cloud guard failed: entries=%+v err=%v", entries, err)
	}

	// 4. Single .strm file cross-mount fallback + parent refresh 404 falling back to CollectionFolder refresh.
	refreshCalls = nil
	resp, raw = doTestRequest(t, env.client, http.MethodDelete, actionTS.URL+"/api/emby/items/item-single-tail", map[string]any{
		"clean_kurakeep":      true,
		"delete_cloud_source": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("single-file fallback delete status=%d body=%s", resp.StatusCode, raw)
	}
	fbResp = struct {
		OK                   bool     `json:"ok"`
		ItemID               string   `json:"item_id"`
		EmbyDeleted          bool     `json:"emby_deleted"`
		EmbyRefreshTriggered bool     `json:"emby_refresh_triggered"`
		StrmDeleted          int      `json:"strm_deleted"`
		KuraKeepCleaned      int      `json:"kurakeep_cleaned"`
		CloudDeleted         bool     `json:"cloud_deleted"`
		Warnings             []string `json:"warnings"`
	}{}
	if err := json.Unmarshal(raw, &fbResp); err != nil {
		t.Fatalf("decode single-file fallback resp: %v", err)
	}
	if !fbResp.OK || fbResp.EmbyDeleted || !fbResp.EmbyRefreshTriggered || fbResp.StrmDeleted != 1 || fbResp.CloudDeleted {
		t.Fatalf("unexpected single-file fallback resp: %+v", fbResp)
	}
	if _, err := os.Stat(filepath.Join(strmKeepDir, "keep.strm")); !os.IsNotExist(err) {
		t.Fatalf("expected keep.strm removed via cross-mount tail, stat err=%v", err)
	}
	if !slices.Contains(refreshCalls, "/Items/broken-parent/Refresh(404)") || !slices.Contains(refreshCalls, "/Items/view-cn/Refresh") {
		t.Fatalf("expected parent refresh fallback to CollectionFolder view-cn, got %v", refreshCalls)
	}
}

func TestResolveLocalStrmAndInferCloudByEmbyTail(t *testing.T) {
	root := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.CnLibrary = "/115open/kurakeep/media/国产"
	cfg.Strm.Enabled = true
	cfg.Strm.OutputRoot = root
	cfg.Strm.LayoutMode = config.StrmLayoutPreserveCategory
	cfg.Normalize()

	sizuDir := filepath.Join(root, "国产", "丝足玩家")
	if err := os.MkdirAll(sizuDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	sizuStrm := filepath.Join(sizuDir, "01.strm")
	if err := os.WriteFile(sizuStrm, []byte("http://play/01"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// 1. Cross-mount folder and single .strm file resolve cleanly.
	gotDir, ok := resolveLocalStrmPathByEmbyTail(cfg, root, "/media/国产/丝足玩家")
	if !ok || filepath.Clean(gotDir) != filepath.Clean(sizuDir) {
		t.Fatalf("resolveLocalStrmPathByEmbyTail folder = (%q, %v), want (%q, true)", gotDir, ok, sizuDir)
	}
	gotFile, ok := resolveLocalStrmPathByEmbyTail(cfg, root, "/media/国产/丝足玩家/01.strm")
	if !ok || filepath.Clean(gotFile) != filepath.Clean(sizuStrm) {
		t.Fatalf("resolveLocalStrmPathByEmbyTail file = (%q, %v), want (%q, true)", gotFile, ok, sizuStrm)
	}

	// 2. Category root (/media/国产) is strictly refused by both local STRM tail resolver and cloud inference.
	if gotRoot, ok := resolveLocalStrmPathByEmbyTail(cfg, root, "/media/国产"); ok {
		t.Fatalf("expected /media/国产 refused, got %q", gotRoot)
	}
	if _, ok := matchProtectedLocalStrmRootByEmbyTail(cfg, root, "/media/国产"); !ok {
		t.Fatalf("expected /media/国产 detected as protected root")
	}
	if gotCloud, ok := inferCloudPathByEmbyTail(cfg, "/media/国产"); ok {
		t.Fatalf("expected inferCloudPathByEmbyTail(/media/国产) refused, got %q", gotCloud)
	}

	// 3. Valid subfolder infers full cloud path accurately without PathMappings.
	gotCloud, ok := inferCloudPathByEmbyTail(cfg, "/media/国产/丝足玩家")
	if !ok || gotCloud != "/115open/kurakeep/media/国产/丝足玩家" {
		t.Fatalf("inferCloudPathByEmbyTail = (%q, %v), want (/115open/kurakeep/media/国产/丝足玩家, true)", gotCloud, ok)
	}
}

func TestEmbyAndHistoryStreamEndpoints(t *testing.T) {
	ctx := context.Background()
	localRoot := t.TempDir()
	videoDir := filepath.Join(localRoot, "jav", "SSIS-888")
	if err := os.MkdirAll(videoDir, 0o755); err != nil {
		t.Fatalf("MkdirAll videoDir: %v", err)
	}
	const localPayload = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	localVideoPath := filepath.Join(videoDir, "SSIS-888.mp4")
	if err := os.WriteFile(localVideoPath, []byte(localPayload), 0o644); err != nil {
		t.Fatalf("WriteFile localVideoPath: %v", err)
	}

	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(cfg config.AppConfig) (storage.Client, error) {
			return storage.NewLocalClient(localRoot)
		}),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(srv.Close)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	env := &testEnv{db: database, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")

	const embyTok = "emby-stream-test-token"
	const embyDirectPayload = "EMBY-NATIVE-VIDEO-STREAM-PAYLOAD"
	var (
		embyStreamCalls    []string
		lastStreamRange    string
		lastTranscodeQuery string
	)
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != embyTok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/Items":
			id := r.URL.Query().Get("Ids")
			w.Header().Set("Content-Type", "application/json")
			switch id {
			case "emby-folder-1":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"TotalRecordCount": 1,
					"Items": []map[string]any{{
						"Id":       "emby-folder-1",
						"Name":     "文件夹合集",
						"Type":     "Folder",
						"IsFolder": true,
						"Path":     "/emby/jav/合集",
					}},
				})
			case "emby-remote-1":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"TotalRecordCount": 1,
					"Items": []map[string]any{{
						"Id":       "emby-remote-1",
						"Name":     "Remote Only Movie",
						"Type":     "Movie",
						"IsFolder": false,
						"Path":     "/emby/other/remote.mp4",
					}},
				})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"TotalRecordCount": 0, "Items": []any{}})
			}
		case r.Method == http.MethodGet && r.URL.Path == "/Videos/emby-remote-1/stream":
			embyStreamCalls = append(embyStreamCalls, r.URL.RequestURI())
			lastStreamRange = r.Header.Get("Range")
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("X-Emby-Token", "MUST-NOT-LEAK")
			if lastStreamRange == "bytes=0-3" {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-3/%d", len(embyDirectPayload)))
				w.Header().Set("Content-Length", "4")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write([]byte(embyDirectPayload[:4]))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(embyDirectPayload))
		case r.Method == http.MethodGet && r.URL.Path == "/Videos/emby-remote-1/stream.mp4":
			embyStreamCalls = append(embyStreamCalls, r.URL.RequestURI())
			lastTranscodeQuery = r.URL.RawQuery
			w.Header().Set("Content-Type", "video/mp4")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("EMBY-TRANSCODED-DATA"))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/Videos/"):
			embyStreamCalls = append(embyStreamCalls, r.URL.RequestURI())
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(embySrv.Close)

	if resp, raw := doTestRequest(t, env.client, http.MethodPut, ts.URL+"/api/config", map[string]any{
		"backend":     config.BackendLocal,
		"local_root":  localRoot,
		"jav_library": filepath.Join(localRoot, "jav"),
		"emby": map[string]any{
			"enabled":  true,
			"base_url": embySrv.URL,
			"api_key":  embyTok,
		},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config status=%d body=%s", resp.StatusCode, raw)
	}

	cfg, err := database.LoadConfig(ctx)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	localCli, err := storage.NewLocalClient(localRoot)
	if err != nil {
		t.Fatalf("NewLocalClient: %v", err)
	}
	scope := storage.InstanceID(cfg, localCli)
	root := &db.LibraryRoot{
		Name:         "LocalJAV",
		CategoryID:   "jav",
		Backend:      config.BackendLocal,
		RootKind:     "library",
		RootPath:     filepath.Join(localRoot, "jav"),
		StorageScope: scope,
	}
	if err := database.UpsertLibraryRoot(ctx, root); err != nil {
		t.Fatalf("UpsertLibraryRoot: %v", err)
	}

	hLocal := &db.HistoryItem{
		Ts: 1700009001, MediaType: "jav", Action: "ingested",
		OriginalName: "SSIS-888.mp4", JavNumber: "SSIS-888",
		TargetDir: videoDir, TargetDirID: videoDir,
		KeptFiles: []string{"SSIS-888.mp4"}, EmbyItemID: "emby-local-1",
	}
	if err := database.InsertHistory(ctx, hLocal); err != nil {
		t.Fatalf("InsertHistory(local): %v", err)
	}

	item := &db.MediaItem{
		RootID:        root.ID,
		CategoryID:    "jav",
		StorageScope:  scope,
		ItemKey:       "local:ssis-888",
		Number:        "SSIS-888",
		Title:         "SSIS-888",
		TargetDir:     videoDir,
		TargetDirID:   videoDir,
		PrimaryFileID: localVideoPath,
		FileSize:      int64(len(localPayload)),
		HistoryID:     hLocal.ID,
		EmbyItemID:    "emby-local-1",
	}
	if existing, fErr := database.FindMediaItemByHistoryID(ctx, hLocal.ID); fErr == nil && existing != nil {
		item.ID = existing.ID
		item.ItemKey = existing.ItemKey
	}
	if err := database.SaveLibraryIndex(ctx, root, item, []db.MediaFile{{
		Kind:          "video",
		FileName:      "SSIS-888.mp4",
		FilePath:      localVideoPath,
		StorageFileID: localVideoPath,
		Size:          int64(len(localPayload)),
	}}, nil); err != nil {
		t.Fatalf("SaveLibraryIndex: %v", err)
	}

	// Verify FindMediaItemByHistoryID resolves the indexed item cleanly.
	if foundByHist, fErr := database.FindMediaItemByHistoryID(ctx, hLocal.ID); fErr != nil || foundByHist == nil || foundByHist.ID != item.ID {
		t.Fatalf("FindMediaItemByHistoryID(%d) = (%+v, %v), want id=%d", hLocal.ID, foundByHist, fErr, item.ID)
	}

	doRangeGET := func(urlPath, rangeHeader string) (*http.Response, []byte) {
		t.Helper()
		req, reqErr := http.NewRequest(http.MethodGet, ts.URL+urlPath, nil)
		if reqErr != nil {
			t.Fatalf("NewRequest: %v", reqErr)
		}
		if rangeHeader != "" {
			req.Header.Set("Range", rangeHeader)
		}
		resp, doErr := env.client.Do(req)
		if doErr != nil {
			t.Fatalf("GET %s error = %v", urlPath, doErr)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp, body
	}

	// 1. GET /api/emby/items/{id}/stream hits local media_item directly with Range 206 (zero Emby stream calls).
	resp, body := doRangeGET("/api/emby/items/emby-local-1/stream", "bytes=0-9")
	if resp.StatusCode != http.StatusPartialContent || string(body) != localPayload[:10] {
		t.Fatalf("emby local stream status=%d body=%q, want 206 %q", resp.StatusCode, body, localPayload[:10])
	}
	if len(embyStreamCalls) != 0 {
		t.Fatalf("local media_item hit must not call Emby /Videos, got %v", embyStreamCalls)
	}

	// 2a. GET /api/emby/items/{id}/stream proxies Emby /Videos/{id}/stream?static=true with Range 206 & X-Emby-Token.
	resp, body = doRangeGET("/api/emby/items/emby-remote-1/stream", "bytes=0-3")
	if resp.StatusCode != http.StatusPartialContent || string(body) != embyDirectPayload[:4] {
		t.Fatalf("emby proxy direct stream status=%d body=%q, want 206 %q", resp.StatusCode, body, embyDirectPayload[:4])
	}
	if lastStreamRange != "bytes=0-3" {
		t.Fatalf("Range header not forwarded to Emby: got %q", lastStreamRange)
	}
	if resp.Header.Get("Cache-Control") != "private, no-store" || resp.Header.Get("X-Emby-Token") != "" {
		t.Fatalf("unexpected proxy headers: cache=%q token=%q", resp.Header.Get("Cache-Control"), resp.Header.Get("X-Emby-Token"))
	}
	if !slices.Contains(embyStreamCalls, "/Videos/emby-remote-1/stream?static=true") {
		t.Fatalf("expected /Videos/emby-remote-1/stream?static=true in %v", embyStreamCalls)
	}

	// 2b. GET /api/emby/items/{id}/stream?transcode=1&seek=30 proxies Emby /Videos/{id}/stream.mp4 with StartTimeTicks=300000000.
	resp, body = doRangeGET("/api/emby/items/emby-remote-1/stream?transcode=1&seek=30", "")
	if resp.StatusCode != http.StatusOK || string(body) != "EMBY-TRANSCODED-DATA" {
		t.Fatalf("emby proxy transcode status=%d body=%q", resp.StatusCode, body)
	}
	for _, want := range []string{"VideoCodec=h264", "AudioCodec=aac", "AudioBitrate=192000", "VideoBitrate=6000000", "StartTimeTicks=300000000"} {
		if !strings.Contains(lastTranscodeQuery, want) {
			t.Fatalf("transcode query %q missing %q", lastTranscodeQuery, want)
		}
	}

	// 3. GET /api/emby/items/{id}/stream rejects Folder container with 400.
	resp, body = doRangeGET("/api/emby/items/emby-folder-1/stream", "")
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "文件夹或剧集容器") {
		t.Fatalf("folder stream status=%d body=%s, want 400", resp.StatusCode, body)
	}

	// 4a. GET /api/history/{id}/stream serves linked local media_item directly with Range 206.
	resp, body = doRangeGET(fmt.Sprintf("/api/history/%d/stream", hLocal.ID), "bytes=10-15")
	if resp.StatusCode != http.StatusPartialContent || string(body) != localPayload[10:16] {
		t.Fatalf("history local stream status=%d body=%q, want 206 %q", resp.StatusCode, body, localPayload[10:16])
	}

	// 4b. GET /api/history/{id}/stream falls back to Emby video stream when only emby_item_id is present.
	hEmbyOnly := &db.HistoryItem{
		Ts: 1700009002, MediaType: "jav", Action: "ingested",
		OriginalName: "remote.mp4", EmbyItemID: "emby-remote-1",
	}
	if err := database.InsertHistory(ctx, hEmbyOnly); err != nil {
		t.Fatalf("InsertHistory(embyOnly): %v", err)
	}
	resp, body = doRangeGET(fmt.Sprintf("/api/history/%d/stream", hEmbyOnly.ID), "bytes=0-3")
	if resp.StatusCode != http.StatusPartialContent || string(body) != embyDirectPayload[:4] {
		t.Fatalf("history emby fallback stream status=%d body=%q, want 206 %q", resp.StatusCode, body, embyDirectPayload[:4])
	}

	// 4c. GET /api/history/{id}/stream returns 404 when no playable media source exists or history missing.
	hUnplayable := &db.HistoryItem{
		Ts: 1700009003, MediaType: "jav", Action: "ingested",
		OriginalName: "orphan.mp4", TargetDir: "/nonexistent/dir",
	}
	if err := database.InsertHistory(ctx, hUnplayable); err != nil {
		t.Fatalf("InsertHistory(unplayable): %v", err)
	}
	resp, body = doRangeGET(fmt.Sprintf("/api/history/%d/stream", hUnplayable.ID), "")
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(body), "暂无可播放的媒体源") {
		t.Fatalf("unplayable history stream status=%d body=%s, want 404", resp.StatusCode, body)
	}
	resp, body = doRangeGET("/api/history/999999/stream", "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing history stream status=%d body=%s, want 404", resp.StatusCode, body)
	}
}
