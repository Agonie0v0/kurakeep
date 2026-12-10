package emby

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestListViewsPrimaryAndFallbacks(t *testing.T) {
	const apiKey = "emby-views-key"

	t.Run("primary MediaFolders", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != apiKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.URL.Path != "/Library/MediaFolders" {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Items": []map[string]any{
					{"Id": "lib-1", "Name": "电影", "CollectionType": "movies"},
					{"Id": "lib-2", "Name": "私有视频", "CollectionType": "homevideos"},
					{"Id": "lib-1", "Name": "重复应去重", "CollectionType": "movies"},
				},
			})
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		views, err := c.ListViews(context.Background())
		if err != nil {
			t.Fatalf("ListViews error: %v", err)
		}
		if len(views) != 2 || views[0].ID != "lib-1" || views[0].CollectionType != "movies" || views[1].ID != "lib-2" {
			t.Fatalf("unexpected views: %+v", views)
		}
	})

	t.Run("fallback to Users Views when MediaFolders 404", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != apiKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			switch r.URL.Path {
			case "/Library/MediaFolders":
				http.NotFound(w, r)
			case "/Users":
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"Id": "user-7", "Name": "admin"},
				})
			case "/Users/user-7/Views":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"Items": []map[string]any{
						{"Id": "v-1", "Name": "日区", "CollectionType": "movies"},
					},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		views, err := c.ListViews(context.Background())
		if err != nil {
			t.Fatalf("ListViews fallback error: %v", err)
		}
		if len(views) != 1 || views[0].ID != "v-1" || views[0].Name != "日区" {
			t.Fatalf("unexpected fallback views: %+v", views)
		}
	})

	t.Run("auth error fails fast without leaking key", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv.Close()

		badKey := "SUPER_SECRET_BAD_KEY"
		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: badKey})
		_, err := c.ListViews(context.Background())
		if err == nil || strings.Contains(err.Error(), badKey) || !strings.Contains(err.Error(), "认证失败") {
			t.Fatalf("unexpected auth error: %v", err)
		}
	})
}

func TestBrowseItemsParsingAndQualityTiers(t *testing.T) {
	const apiKey = "emby-browse-key"
	var gotQuery string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/Items" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-Emby-Token") != apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		gotQuery = r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(map[string]any{
			"TotalRecordCount": 42,
			"Items": []map[string]any{
				{
					"Id":              "item-4k",
					"ServerId":        "srv-1",
					"Name":            "SSIS-001 4K 标题",
					"OriginalTitle":   "SSIS-001",
					"Type":            "Movie",
					"ProductionYear":  2024,
					"Path":            "/emby/jav/SSIS-001/SSIS-001.strm",
					"DateCreated":     "2026-12-01T10:00:00Z",
					"CommunityRating": 8.6,
					"People": []map[string]any{
						{"Name": "三上悠亚", "Type": "Actor"},
						{"Name": "某导演", "Type": "Director"},
						{"Name": "三上悠亚", "Type": "Actor"},
					},
					"Tags":   []string{"中字", "精选"},
					"Genres": []string{"剧情", "中字"},
					"MediaSources": []map[string]any{
						{
							"Size": 8589934592,
							"MediaStreams": []map[string]any{
								{"Type": "Audio", "Width": 0, "Height": 0},
								{"Type": "Video", "Width": 3840, "Height": 2100},
							},
						},
					},
					"UserData": map[string]any{
						"Rating": 9.5,
						"Played": true,
					},
					"ImageTags":         map[string]string{"Primary": "tag1"},
					"BackdropImageTags": []string{"bd1"},
				},
				{
					"Id":     "item-1080",
					"Name":   "国产 1080p",
					"Type":   "Video",
					"Width":  1920,
					"Height": 1080,
				},
				{
					"Id":     "item-720",
					"Name":   "测试 720p",
					"Type":   "Video",
					"Width":  1280,
					"Height": 720,
				},
				{
					"Id":     "item-sd",
					"Name":   "测试 SD",
					"Type":   "Video",
					"Width":  640,
					"Height": 480,
				},
			},
		})
	}))
	defer srv.Close()

	c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
	res, err := c.BrowseItems(context.Background(), BrowseQuery{
		ParentID:   "lib-1",
		SearchTerm: "SSIS",
		Limit:      24,
		StartIndex: 10,
	})
	if err != nil {
		t.Fatalf("BrowseItems error: %v", err)
	}
	if !strings.Contains(gotQuery, "ParentId=lib-1") ||
		!strings.Contains(gotQuery, "SearchTerm=SSIS") ||
		!strings.Contains(gotQuery, "Limit=24") ||
		!strings.Contains(gotQuery, "StartIndex=10") ||
		!strings.Contains(gotQuery, "IncludeItemTypes=Movie%2CVideo") {
		t.Fatalf("unexpected Emby query params: %s", gotQuery)
	}
	if res.Total != 42 || len(res.Items) != 4 {
		t.Fatalf("res = %+v", res)
	}

	first := res.Items[0]
	if first.ID != "item-4k" ||
		first.OriginalTitle != "SSIS-001" ||
		first.ProductionYear != 2024 ||
		first.Path != "/emby/jav/SSIS-001/SSIS-001.strm" ||
		first.Size != 8589934592 ||
		first.Width != 3840 || first.Height != 2100 ||
		first.QualityTier != "4K" ||
		!slices.Equal(first.Actors, []string{"三上悠亚"}) ||
		!slices.Equal(first.Tags, []string{"中字", "精选", "剧情"}) ||
		first.CommunityRating != 8.6 ||
		first.UserRating != 9.5 ||
		!first.Watched ||
		!first.HasPrimary || !first.HasBackdrop ||
		first.DateCreated != "2026-12-01T10:00:00Z" ||
		first.WebURL != srv.URL+"/web/index.html#!/item?id=item-4k&serverId=srv-1" {
		t.Fatalf("first BrowseItem mismatch: %+v", first)
	}

	if res.Items[1].QualityTier != "1080p" || res.Items[2].QualityTier != "720p" || res.Items[3].QualityTier != "SD" {
		t.Fatalf("quality tiers = [%s, %s, %s]", res.Items[1].QualityTier, res.Items[2].QualityTier, res.Items[3].QualityTier)
	}
	if res.Items[1].Actors == nil || res.Items[1].Tags == nil {
		t.Fatalf("Actors/Tags slices must be non-nil: %+v", res.Items[1])
	}
}

func TestFetchImageValidationAndProxy(t *testing.T) {
	const apiKey = "emby-secret-token"
	var sawToken string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawToken = r.Header.Get("X-Emby-Token")
		if sawToken != apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/Items/item_123-abc/Images/Primary" && r.URL.Query().Get("maxWidth") == "800" {
			w.Header().Set("Content-Type", "image/jpeg; charset=binary")
			_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xD9})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})

	// Reject invalid itemID and kind
	for _, badID := range []string{"", "../etc", "a/b", "id?x=1", "bad space"} {
		if _, _, err := c.FetchImage(context.Background(), badID, "Primary"); !errors.Is(err, ErrInvalidImageParam) {
			t.Fatalf("FetchImage(%q, Primary) err = %v, want ErrInvalidImageParam", badID, err)
		}
	}
	for _, badKind := range []string{"", "Logo", "Banner", "../Primary"} {
		if _, _, err := c.FetchImage(context.Background(), "item_123", badKind); !errors.Is(err, ErrInvalidImageParam) {
			t.Fatalf("FetchImage(item_123, %q) err = %v, want ErrInvalidImageParam", badKind, err)
		}
	}

	// Valid fetch
	data, ct, err := c.FetchImage(context.Background(), "item_123-abc", "Primary")
	if err != nil {
		t.Fatalf("FetchImage error: %v", err)
	}
	if sawToken != apiKey || ct != "image/jpeg" || len(data) != 4 {
		t.Fatalf("FetchImage got token=%q ct=%q len=%d", sawToken, ct, len(data))
	}

	// 404 maps to ErrImageNotFound
	if _, _, err := c.FetchImage(context.Background(), "missing_99", "Backdrop"); !errors.Is(err, ErrImageNotFound) {
		t.Fatalf("FetchImage(missing) err = %v, want ErrImageNotFound", err)
	}
}
