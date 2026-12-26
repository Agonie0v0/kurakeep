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

	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/emby"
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
		{http.MethodGet, "/api/emby/library"},
		{http.MethodGet, "/api/emby/items/item-1/image/Primary"},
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
