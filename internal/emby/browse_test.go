package emby

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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
				{
					"Id":             "item-series",
					"ServerId":       "srv-1",
					"Name":           "精选系列合集",
					"Type":           "Series",
					"ChildCount":     12,
					"ProductionYear": 2025,
					"ImageTags":      map[string]string{"Primary": "ser1"},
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
		!strings.Contains(gotQuery, "IncludeItemTypes=Movie%2CVideo%2CSeries") {
		t.Fatalf("unexpected Emby query params: %s", gotQuery)
	}
	if res.Total != 42 || len(res.Items) != 5 {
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
	series := res.Items[4]
	if series.ID != "item-series" || series.Type != "Series" || !series.IsFolder || series.ChildCount != 12 || !series.HasPrimary {
		t.Fatalf("series item mismatch: %+v", series)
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

func TestBrowseFoldersAndRichMetadataFilters(t *testing.T) {
	const apiKey = "emby-v2-key"
	var seenQueries []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/Library/MediaFolders":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Items": []map[string]any{
					{"Id": "view-1", "Name": "精选电影", "CollectionType": "movies"},
					{"Id": "view-2", "Name": "私有视频", "CollectionType": "homevideos"},
				},
			})
		case "/Items":
			seenQueries = append(seenQueries, r.URL.RawQuery)
			if r.URL.Query().Get("Recursive") == "false" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"TotalRecordCount": 2,
					"Items": []map[string]any{
						{
							"Id":         "fld-1",
							"ParentId":   "view-1",
							"Name":       "Studio A",
							"Type":       "Folder",
							"IsFolder":   true,
							"ChildCount": 14,
						},
						{
							"Id":           "mov-1",
							"ParentId":     "view-1",
							"Name":         "Sample Clip",
							"Type":         "Movie",
							"Overview":     "Test overview",
							"PremiereDate": "2024-05-01T00:00:00Z",
							"RunTimeTicks": 27000000000, // 45 min
							"Container":    "mkv",
							"Studios":      []any{map[string]any{"Name": "Brazzers"}, "Vixen"},
							"People": []map[string]any{
								{"Id": "p-1", "Name": "Jane Doe", "Role": "Lead", "Type": "Actor"},
							},
							"MediaSources": []map[string]any{
								{
									"Size": 1024,
									"MediaStreams": []map[string]any{
										{"Type": "Video", "Codec": "hevc", "Width": 1920, "Height": 1080},
									},
								},
							},
							"UserData": map[string]any{
								"Played":           false,
								"IsFavorite":       true,
								"PlayedPercentage": 62.5,
							},
						},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"TotalRecordCount": 0, "Items": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})

	// 1. Folders root lists views without hitting /Items
	rootRes, err := c.BrowseItems(context.Background(), BrowseQuery{Mode: "folders", SearchTerm: "电影"})
	if err != nil {
		t.Fatalf("BrowseItems(folders root) error: %v", err)
	}
	if rootRes.Total != 1 || len(rootRes.Items) != 1 || !rootRes.Items[0].IsFolder || rootRes.Items[0].ID != "view-1" {
		t.Fatalf("unexpected root folder browse result: %+v", rootRes)
	}

	// 2. Folders inside view-1: Recursive=false, no IncludeItemTypes restriction, rich fields mapped
	childRes, err := c.BrowseItems(context.Background(), BrowseQuery{
		Mode:      "folders",
		ParentID:  "view-1",
		SortBy:    "PremiereDate",
		SortOrder: "Descending",
	})
	if err != nil {
		t.Fatalf("BrowseItems(folders child) error: %v", err)
	}
	if len(childRes.Items) != 2 || !childRes.Items[0].IsFolder || childRes.Items[0].ChildCount != 14 {
		t.Fatalf("unexpected child folder result: %+v", childRes)
	}
	mov := childRes.Items[1]
	if mov.Overview != "Test overview" ||
		mov.RuntimeMinutes != 45 ||
		!slices.Equal(mov.Studios, []string{"Brazzers", "Vixen"}) ||
		mov.PremiereDate != "2024-05-01T00:00:00Z" ||
		!mov.IsFavorite ||
		mov.PlaybackPct != 62.5 ||
		mov.VideoCodec != "HEVC" ||
		mov.Container != "mkv" ||
		mov.ParentID != "view-1" ||
		len(mov.People) != 1 || mov.People[0].ID != "p-1" || mov.People[0].Role != "Lead" {
		t.Fatalf("rich metadata mismatch: %+v", mov)
	}
	q0 := seenQueries[0]
	if !strings.Contains(q0, "Recursive=false") ||
		!strings.Contains(q0, "ParentId=view-1") ||
		strings.Contains(q0, "IncludeItemTypes=") ||
		!strings.Contains(q0, "SortBy=IsFolder%2CPremiereDate%2CSortName") ||
		!strings.Contains(q0, "SortOrder=Descending") {
		t.Fatalf("unexpected folders child query: %s", q0)
	}

	// 3. Movies filter & index query params
	_, err = c.BrowseItems(context.Background(), BrowseQuery{
		Mode:           "movies",
		Filter:         "favorite",
		Genre:          "Drama",
		Person:         "Jane Doe",
		NameStartsWith: "#",
		SortBy:         "CommunityRating",
	})
	if err != nil {
		t.Fatalf("BrowseItems(movies filtered) error: %v", err)
	}
	q1 := seenQueries[1]
	if !strings.Contains(q1, "IncludeItemTypes=Movie%2CVideo%2CSeries") ||
		!strings.Contains(q1, "Filters=IsFavorite") ||
		!strings.Contains(q1, "Genres=Drama") ||
		!strings.Contains(q1, "Person=Jane+Doe") ||
		!strings.Contains(q1, "NameLessThan=A") ||
		!strings.Contains(q1, "SortBy=CommunityRating%2CSortName") {
		t.Fatalf("unexpected movies filtered query: %s", q1)
	}

	// Unplayed + letter NameStartsWith
	_, err = c.BrowseItems(context.Background(), BrowseQuery{
		Filter:         "unplayed",
		NameStartsWith: "S",
		SortBy:         "InvalidSortIgnored",
	})
	if err != nil {
		t.Fatalf("BrowseItems(unplayed) error: %v", err)
	}
	q2 := seenQueries[2]
	if !strings.Contains(q2, "Filters=IsUnplayed") ||
		!strings.Contains(q2, "NameStartsWith=S") ||
		!strings.Contains(q2, "SortBy=DateCreated%2CSortName") {
		t.Fatalf("unexpected unplayed/letter query: %s", q2)
	}
}

func TestGetItemDetailGenresAndImageWidth(t *testing.T) {
	const apiKey = "emby-detail-key"
	var sawImgQuery string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/Items":
			if r.URL.Query().Get("Ids") == "fallback-2" {
				_ = json.NewEncoder(w).Encode(map[string]any{"Items": []any{}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Items": []map[string]any{
					{"Id": "item-1", "Name": "Detail Item", "Type": "Movie", "RunTimeTicks": 12000000000},
				},
			})
		case "/Items/item-1/Ancestors":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": "fld-parent", "Name": "Parent Folder", "Type": "Folder"},
				{"Id": "view-root", "Name": "Movies", "Type": "CollectionFolder"},
			})
		case "/Users":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"Id": "u-1"}})
		case "/Users/u-1/Items/fallback-2":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id": "fallback-2", "Name": "User Scoped Item", "Type": "Video",
			})
		case "/Items/fallback-2/Ancestors":
			http.NotFound(w, r)
		case "/Genres":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Items": []map[string]any{
					{"Name": "Thriller"},
					{"Name": "Action"},
					{"Name": "action"},
					{"Name": "Comedy"},
				},
			})
		case "/Items/item-1/Images/Primary":
			sawImgQuery = r.URL.RawQuery
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xD9})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})

	// Invalid itemID rejected
	if _, err := c.GetItemDetail(context.Background(), "../secret"); !errors.Is(err, ErrInvalidImageParam) {
		t.Fatalf("expected ErrInvalidImageParam, got %v", err)
	}

	// Primary detail + ancestors
	det, err := c.GetItemDetail(context.Background(), "item-1")
	if err != nil {
		t.Fatalf("GetItemDetail error: %v", err)
	}
	if !det.Configured || det.Item.Name != "Detail Item" || det.Item.RuntimeMinutes != 20 || len(det.Ancestors) != 2 {
		t.Fatalf("unexpected GetItemDetail result: %+v", det)
	}

	// User fallback + 404 ancestors graceful degradation
	det2, err := c.GetItemDetail(context.Background(), "fallback-2")
	if err != nil {
		t.Fatalf("GetItemDetail(fallback) error: %v", err)
	}
	if det2.Item.Name != "User Scoped Item" || det2.Ancestors == nil || len(det2.Ancestors) != 0 {
		t.Fatalf("unexpected fallback detail: %+v", det2)
	}

	// Genres deduplicated & sorted
	genres, err := c.ListGenres(context.Background(), "view-root")
	if err != nil {
		t.Fatalf("ListGenres error: %v", err)
	}
	if !slices.Equal(genres, []string{"Action", "Comedy", "Thriller"}) {
		t.Fatalf("genres = %v, want [Action Comedy Thriller]", genres)
	}

	// FetchImageWithWidth custom & clamped widths
	if _, _, err := c.FetchImageWithWidth(context.Background(), "item-1", "Primary", 420); err != nil {
		t.Fatalf("FetchImageWithWidth(420) error: %v", err)
	}
	if sawImgQuery != "maxWidth=420&quality=90" {
		t.Fatalf("sawImgQuery(420) = %q, want maxWidth=420&quality=90", sawImgQuery)
	}
	if _, _, err := c.FetchImageWithWidth(context.Background(), "item-1", "Primary", 5000); err != nil {
		t.Fatalf("FetchImageWithWidth(5000) error: %v", err)
	}
	if sawImgQuery != "maxWidth=2000&quality=90" {
		t.Fatalf("sawImgQuery(5000) = %q, want maxWidth=2000&quality=90", sawImgQuery)
	}
}

func TestBrowseItemsAdminUserPreferenceCachingAndActorsMode(t *testing.T) {
	const apiKey = "emby-actors-key"
	var (
		usersCalls   atomic.Int32
		lastItemsUID string
		personsQuery string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/Users":
			usersCalls.Add(1)
			// First user is a restricted kid account; second is a disabled admin; third is an active administrator!
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"Id":   "user-kid",
					"Name": "Kids",
					"Policy": map[string]any{
						"IsAdministrator":  false,
						"IsDisabled":       false,
						"EnableAllFolders": false,
					},
				},
				{
					"Id":   "user-disabled-admin",
					"Name": "OldAdmin",
					"Policy": map[string]any{
						"IsAdministrator": true,
						"IsDisabled":      true,
					},
				},
				{
					"Id":   "user-real-admin",
					"Name": "MasterAdmin",
					"Policy": map[string]any{
						"IsAdministrator":  true,
						"IsDisabled":       false,
						"EnableAllFolders": true,
					},
				},
			})
		case "/Items":
			lastItemsUID = r.URL.Query().Get("UserId")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"TotalRecordCount": 1,
				"Items": []map[string]any{
					{"Id": "m-1", "Name": "Played Movie", "Type": "Movie", "UserData": map[string]any{"Played": true}},
				},
			})
		case "/Persons":
			personsQuery = r.URL.RawQuery
			_ = json.NewEncoder(w).Encode(map[string]any{
				"TotalRecordCount": 86,
				"Items": []map[string]any{
					{
						"Id":         "person-yua",
						"ServerId":   "srv-9",
						"Name":       "三上悠亚",
						"Type":       "Person",
						"MovieCount": 28,
						"ImageTags":  map[string]string{"Primary": "ptag1"},
						"UserData":   map[string]any{"IsFavorite": true},
					},
					{
						"Id":         "person-arata",
						"ServerId":   "srv-9",
						"Name":       "新有菜",
						"ChildCount": 19,
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})

	// 1. Movies browse selects active administrator UserId (skipping first restricted account and disabled admin)
	movRes, err := c.BrowseItems(context.Background(), BrowseQuery{
		Mode:   "movies",
		Filter: "played",
		SortBy: "dateplayed",
	})
	if err != nil {
		t.Fatalf("BrowseItems(movies) error: %v", err)
	}
	if lastItemsUID != "user-real-admin" {
		t.Fatalf("UserId on /Items = %q, want user-real-admin", lastItemsUID)
	}
	if len(movRes.Items) != 1 || !movRes.Items[0].Watched {
		t.Fatalf("unexpected movies result: %+v", movRes)
	}

	// 2. Actors browse reuses cached admin UserId (no extra /Users call) and returns paginated real Person IDs!
	actRes, err := c.BrowseItems(context.Background(), BrowseQuery{
		Mode:       "actors",
		ParentID:   "view-jav",
		SearchTerm: "三上",
		Limit:      24,
		StartIndex: 24,
	})
	if err != nil {
		t.Fatalf("BrowseItems(actors) error: %v", err)
	}
	if usersCalls.Load() != 1 {
		t.Fatalf("expected /Users to be cached per Client (1 call), got %d", usersCalls.Load())
	}
	if !strings.Contains(personsQuery, "UserId=user-real-admin") ||
		!strings.Contains(personsQuery, "ParentId=view-jav") ||
		!strings.Contains(personsQuery, "PersonTypes=Actor") ||
		!strings.Contains(personsQuery, "Limit=24") ||
		!strings.Contains(personsQuery, "StartIndex=24") {
		t.Fatalf("unexpected /Persons query: %s", personsQuery)
	}
	if actRes.Total != 86 || len(actRes.Items) != 2 {
		t.Fatalf("unexpected actors result: %+v", actRes)
	}
	if actRes.Items[0].ID != "person-yua" || !actRes.Items[0].HasPrimary || actRes.Items[0].ChildCount != 28 || !actRes.Items[0].IsFavorite || actRes.Items[0].IsFolder {
		t.Fatalf("actor[0] mismatch: %+v", actRes.Items[0])
	}
	if actRes.Items[1].ID != "person-arata" || actRes.Items[1].Type != "Person" || actRes.Items[1].ChildCount != 19 {
		t.Fatalf("actor[1] mismatch: %+v", actRes.Items[1])
	}
}

func TestBrowseHome(t *testing.T) {
	const apiKey = "emby-home-key"

	t.Run("aggregates views resume and ordered non-empty sections", func(t *testing.T) {
		var resumeQuery string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != apiKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/Library/MediaFolders":
				http.NotFound(w, r)
			case "/Users":
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{
						"Id":   "user-admin",
						"Name": "Admin",
						"Policy": map[string]any{
							"IsAdministrator": true,
							"IsDisabled":      false,
						},
					},
				})
			case "/Users/user-admin/Views":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"Items": []map[string]any{
						{
							"Id":                "view-cn",
							"Name":              "国产",
							"CollectionType":    "movies",
							"ImageTags":         map[string]string{"Primary": "vtag-cn"},
							"BackdropImageTags": []string{"vbd-cn"},
						},
						{
							"Id":             "view-empty",
							"Name":           "空片库",
							"CollectionType": "homevideos",
						},
						{
							"Id":                "view-jp",
							"Name":              "日区",
							"CollectionType":    "tvshows",
							"BackdropImageTags": []string{"vbd-jp"},
						},
					},
				})
			case "/Users/user-admin/Items/Resume":
				resumeQuery = r.URL.RawQuery
				_ = json.NewEncoder(w).Encode(map[string]any{
					"TotalRecordCount": 2,
					"Items": []map[string]any{
						{
							"Id":                "ep-1",
							"Name":              "番外篇 第 12 集",
							"Type":              "Episode",
							"SeriesName":        "一起同过窗",
							"ParentIndexNumber": 1,
							"IndexNumber":       12,
							"RunTimeTicks":      27000000000,
							"BackdropImageTags": []string{"bd-ep1"},
							"UserData": map[string]any{
								"Played":           false,
								"PlayedPercentage": 48.5,
							},
						},
						{
							"Id":             "mov-resume",
							"Name":           "流浪地球2",
							"Type":           "Movie",
							"ProductionYear": 2023,
							"ImageTags":      map[string]string{"Primary": "p-mov"},
							"UserData": map[string]any{
								"PlayedPercentage": 73.2,
							},
						},
					},
				})
			case "/Users/user-admin/Items":
				parentID := r.URL.Query().Get("ParentId")
				switch parentID {
				case "view-cn":
					// Deliberately delay view-cn slightly longer than view-jp to verify deterministic order.
					time.Sleep(25 * time.Millisecond)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"TotalRecordCount": 166,
						"Items": []map[string]any{
							{
								"Id":             "cn-1",
								"Name":           "国产精选",
								"Type":           "Movie",
								"ProductionYear": 2025,
								"Width":          3840,
								"Height":         2160,
								"ImageTags":      map[string]string{"Primary": "p-cn1"},
							},
						},
					})
				case "view-empty":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"TotalRecordCount": 0,
						"Items":            []any{},
					})
				case "view-jp":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"TotalRecordCount": 42,
						"Items": []map[string]any{
							{
								"Id":                "jp-1",
								"Name":              "日剧新番",
								"Type":              "Series",
								"SeriesName":        "日剧新番",
								"ParentIndexNumber": 2,
								"IndexNumber":       3,
								"CommunityRating":   9.1,
								"ImageTags":         map[string]string{"Primary": "p-jp1"},
							},
						},
					})
				default:
					http.NotFound(w, r)
				}
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		res, err := c.BrowseHome(context.Background())
		if err != nil {
			t.Fatalf("BrowseHome error: %v", err)
		}

		if !strings.Contains(resumeQuery, "Recursive=true") || !strings.Contains(resumeQuery, "Limit=12") {
			t.Fatalf("unexpected resume query: %s", resumeQuery)
		}

		// Views retain all 3 libraries (including empty) with has_primary, has_backdrop, and item_count populated.
		if len(res.Views) != 3 {
			t.Fatalf("len(Views) = %d, want 3", len(res.Views))
		}
		if !res.Views[0].HasPrimary || !res.Views[0].HasBackdrop || res.Views[0].ItemCount != 166 {
			t.Fatalf("view[0] mismatch: %+v", res.Views[0])
		}
		if res.Views[1].ID != "view-empty" || res.Views[1].HasPrimary || res.Views[1].HasBackdrop || res.Views[1].ItemCount != 0 {
			t.Fatalf("view[1] mismatch: %+v", res.Views[1])
		}
		if res.Views[2].HasPrimary || !res.Views[2].HasBackdrop || res.Views[2].ItemCount != 42 {
			t.Fatalf("view[2] mismatch: %+v", res.Views[2])
		}

		// Resume items map playback_pct, series_name, season_number, episode_number.
		if len(res.Resume) != 2 {
			t.Fatalf("len(Resume) = %d, want 2", len(res.Resume))
		}
		ep := res.Resume[0]
		if ep.ID != "ep-1" || ep.SeriesName != "一起同过窗" || ep.SeasonNumber != 1 || ep.EpisodeNumber != 12 || ep.PlaybackPct != 48.5 || !ep.HasBackdrop {
			t.Fatalf("resume[0] mismatch: %+v", ep)
		}
		if res.Resume[1].PlaybackPct != 73.2 || !res.Resume[1].HasPrimary {
			t.Fatalf("resume[1] mismatch: %+v", res.Resume[1])
		}

		// Empty section filtered out while preserving view order (view-cn before view-jp).
		if len(res.Sections) != 2 {
			t.Fatalf("len(Sections) = %d, want 2: %+v", len(res.Sections), res.Sections)
		}
		if res.Sections[0].ViewID != "view-cn" || res.Sections[0].Total != 166 || len(res.Sections[0].Items) != 1 || res.Sections[0].Items[0].QualityTier != "4K" {
			t.Fatalf("section[0] mismatch: %+v", res.Sections[0])
		}
		if res.Sections[1].ViewID != "view-jp" || res.Sections[1].Total != 42 || res.Sections[1].Items[0].SeasonNumber != 2 || res.Sections[1].Items[0].EpisodeNumber != 3 {
			t.Fatalf("section[1] mismatch: %+v", res.Sections[1])
		}
	})

	t.Run("degrades gracefully when Resume endpoint fails", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != apiKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/Users":
				_ = json.NewEncoder(w).Encode([]map[string]any{{"Id": "u-1", "Name": "admin"}})
			case "/Library/MediaFolders":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"Items": []map[string]any{
						{"Id": "v-1", "Name": "电影", "CollectionType": "movies"},
					},
				})
			case "/Users/u-1/Items/Resume":
				w.WriteHeader(http.StatusInternalServerError)
			case "/Users/u-1/Items":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"TotalRecordCount": 5,
					"Items": []map[string]any{
						{"Id": "m-1", "Name": "影片 A", "Type": "Movie"},
					},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		res, err := c.BrowseHome(context.Background())
		if err != nil {
			t.Fatalf("BrowseHome should not fail when Resume fails, got: %v", err)
		}
		if res.Resume == nil || len(res.Resume) != 0 {
			t.Fatalf("expected non-nil empty Resume slice, got: %#v", res.Resume)
		}
		if len(res.Sections) != 1 || res.Sections[0].Total != 5 || res.Views[0].ItemCount != 5 {
			t.Fatalf("unexpected sections/views on resume degradation: %+v", res)
		}
	})
}
