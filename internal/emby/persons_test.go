package emby

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestListPersonsPrimaryFallbackAndFilter(t *testing.T) {
	const apiKey = "person-secret-key"

	t.Run("primary /Persons with MissingImageOnly", func(t *testing.T) {
		var gotPath, gotQuery string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != apiKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			gotPath = r.URL.Path
			gotQuery = r.URL.RawQuery
			_ = json.NewEncoder(w).Encode(map[string]any{
				"TotalRecordCount": 2,
				"Items": []map[string]any{
					{
						"Id":          "p-1",
						"Name":        "三上悠亜",
						"Overview":    "bio 1",
						"ProviderIds": map[string]string{"Tmdb": "12345"},
						"ImageTags":   map[string]string{"Primary": "tag-1"},
						"MovieCount":  12,
					},
					{
						"Id":         "p-2",
						"Name":       "河北彩花",
						"ChildCount": 8,
					},
				},
			})
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		res, err := c.ListPersons(context.Background(), PersonQuery{
			SearchTerm:       "彩",
			Limit:            20,
			StartIndex:       5,
			MissingImageOnly: true,
		})
		if err != nil {
			t.Fatalf("ListPersons error: %v", err)
		}
		if gotPath != "/Persons" {
			t.Fatalf("expected /Persons, got %q", gotPath)
		}
		if !strings.Contains(gotQuery, "HasPrimaryImage=false") || !strings.Contains(gotQuery, "Limit=20") || !strings.Contains(gotQuery, "StartIndex=5") {
			t.Fatalf("unexpected query params: %q", gotQuery)
		}
		if len(res.Items) != 1 || res.Items[0].ID != "p-2" || res.Items[0].MovieCount != 8 || res.Items[0].HasPrimaryImage {
			t.Fatalf("unexpected filtered persons: %+v", res.Items)
		}
	})

	t.Run("fallback to /Items?IncludeItemTypes=Person on 404", func(t *testing.T) {
		var gotFallbackQuery string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != apiKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			switch r.URL.Path {
			case "/Persons":
				http.NotFound(w, r)
			case "/Items":
				gotFallbackQuery = r.URL.RawQuery
				_ = json.NewEncoder(w).Encode(map[string]any{
					"TotalRecordCount": 1,
					"Items": []map[string]any{
						{
							"Id":          "p-9",
							"Name":        "枫可怜",
							"ProviderIds": map[string]string{"Tmdb": "999"},
							"ImageTags":   map[string]string{"Primary": "img-9"},
						},
					},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		res, err := c.ListPersons(context.Background(), PersonQuery{})
		if err != nil {
			t.Fatalf("ListPersons fallback error: %v", err)
		}
		if !strings.Contains(gotFallbackQuery, "IncludeItemTypes=Person") {
			t.Fatalf("expected IncludeItemTypes=Person in fallback query, got %q", gotFallbackQuery)
		}
		if len(res.Items) != 1 || res.Items[0].ProviderIDs["Tmdb"] != "999" || res.Items[0].PrimaryImageTag != "img-9" {
			t.Fatalf("unexpected fallback result: %+v", res)
		}
	})

	t.Run("auth failure", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: "secret-bad-key"})
		_, err := c.ListPersons(context.Background(), PersonQuery{})
		if err == nil || strings.Contains(err.Error(), "secret-bad-key") || !strings.Contains(err.Error(), "认证失败") {
			t.Fatalf("unexpected auth error: %v", err)
		}
	})
}

func TestGetAndFindPersonByName(t *testing.T) {
	const apiKey = "emby-person-lookup"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/Users":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"Id": "u-1", "Name": "admin"}})
		case "/Users/u-1/Items/p-100":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":          "p-100",
				"Name":        "Yua Mikami",
				"Overview":    "Overview text",
				"ProviderIds": map[string]string{"Tmdb": "1001"},
				"ImageTags":   map[string]string{"Primary": "t-100"},
				"MovieCount":  5,
			})
		case "/Users/u-1/Items/p-404":
			http.NotFound(w, r)
		case "/Items":
			if r.URL.Query().Get("Ids") == "p-404" {
				_ = json.NewEncoder(w).Encode(map[string]any{"Items": []any{}})
				return
			}
			http.NotFound(w, r)
		case "/Items/p-404":
			http.NotFound(w, r)
		case "/Persons/Yua Mikami":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":       "p-100",
				"Name":     "Yua Mikami",
				"Overview": "Found by name",
			})
		case "/Persons/Unknown":
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})

	if _, err := c.GetPerson(context.Background(), "../bad"); !errors.Is(err, ErrInvalidImageParam) {
		t.Fatalf("expected ErrInvalidImageParam for bad id, got %v", err)
	}

	p, err := c.GetPerson(context.Background(), "p-100")
	if err != nil {
		t.Fatalf("GetPerson error: %v", err)
	}
	if p.ID != "p-100" || p.Name != "Yua Mikami" || !p.HasPrimaryImage || p.ProviderIDs["Tmdb"] != "1001" {
		t.Fatalf("unexpected person: %+v", p)
	}

	if _, err := c.GetPerson(context.Background(), "p-404"); !errors.Is(err, ErrPersonNotFound) {
		t.Fatalf("expected ErrPersonNotFound, got %v", err)
	}

	found, err := c.FindPersonByName(context.Background(), "Yua Mikami")
	if err != nil || found == nil || found.ID != "p-100" || found.Overview != "Found by name" {
		t.Fatalf("unexpected FindPersonByName result: found=%+v err=%v", found, err)
	}

	missing, err := c.FindPersonByName(context.Background(), "Unknown")
	if err != nil || missing != nil {
		t.Fatalf("expected (nil, nil) on 404, got person=%+v err=%v", missing, err)
	}
}

func TestFindPersonByNameFallbackSearchTermAndExactMatch(t *testing.T) {
	const apiKey = "emby-fallback-key"
	var searchTerms []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/Persons/") {
			// Simulate Emby returning 404 on path-based /Persons/{name} lookup (e.g. Japanese names / reverse proxies).
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/Persons" {
			term := r.URL.Query().Get("SearchTerm")
			searchTerms = append(searchTerms, term)
			switch term {
			case "三上悠亜":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"TotalRecordCount": 2,
					"Items": []map[string]any{
						{"Id": "p-partial", "Name": "三上悠亜（旧）"},
						{"Id": "p-jp-exact", "Name": "三上悠亜", "ImageTags": map[string]string{"Primary": "tag-jp"}},
					},
				})
			case "Yua Mikami":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"TotalRecordCount": 2,
					"Items": []map[string]any{
						{"Id": "p-sub", "Name": "Yua Mikami Official"},
						{"Id": "p-ci-exact", "Name": "  yua   mikami "},
					},
				})
			case "三上":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"TotalRecordCount": 1,
					"Items": []map[string]any{
						{"Id": "p-jp-exact", "Name": "三上悠亜"},
					},
				})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"TotalRecordCount": 0, "Items": []any{}})
			}
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})

	// 1. Japanese name 404 on /Persons/{name} falls back to SearchTerm and picks exact match (not substring).
	jp, err := c.FindPersonByName(context.Background(), "三上悠亜")
	if err != nil || jp == nil || jp.ID != "p-jp-exact" || !jp.HasPrimaryImage {
		t.Fatalf("expected Japanese fallback exact match p-jp-exact, got person=%+v err=%v", jp, err)
	}

	// 2. Normalized whitespace / case-insensitive exact match works.
	ci, err := c.FindPersonByName(context.Background(), "Yua Mikami")
	if err != nil || ci == nil || ci.ID != "p-ci-exact" {
		t.Fatalf("expected case-insensitive normalized exact match p-ci-exact, got person=%+v err=%v", ci, err)
	}

	// 3. Partial substring result MUST NOT be treated as an exact match.
	partial, err := c.FindPersonByName(context.Background(), "三上")
	if err != nil || partial != nil {
		t.Fatalf("expected partial substring to return (nil, nil), got person=%+v err=%v", partial, err)
	}

	if len(searchTerms) != 3 {
		t.Fatalf("expected 3 fallback SearchTerm calls, got %v", searchTerms)
	}
}

func TestUpdatePersonMetadataPreservesUnknownFields(t *testing.T) {
	const apiKey = "emby-update-key"
	var postedBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/Users":
			http.NotFound(w, r)
		case r.Method == http.MethodGet && r.URL.Path == "/Items":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Items": []map[string]any{
					{
						"Id":          "p-55",
						"Name":        "Old Name",
						"Overview":    "Old Bio",
						"SortName":    "old-sort",
						"LockData":    true,
						"CustomField": map[string]any{"nested": "keep-me"},
						"ProviderIds": map[string]any{"Imdb": "nm123", "OldKey": "remove-me"},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/Items/p-55":
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &postedBody)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
	newName := "New Name"
	newBio := "Updated Bio"
	err := c.UpdatePersonMetadata(context.Background(), "p-55", PersonMetadataUpdate{
		Name:        &newName,
		Overview:    &newBio,
		ProviderIDs: map[string]string{"Tmdb": "7788", "OldKey": ""},
	})
	if err != nil {
		t.Fatalf("UpdatePersonMetadata error: %v", err)
	}
	if postedBody["Name"] != "New Name" || postedBody["Overview"] != "Updated Bio" {
		t.Fatalf("updated fields missing: %+v", postedBody)
	}
	if postedBody["SortName"] != "old-sort" || postedBody["LockData"] != true {
		t.Fatalf("unknown fields were not preserved: %+v", postedBody)
	}
	custom, _ := postedBody["CustomField"].(map[string]any)
	if custom["nested"] != "keep-me" {
		t.Fatalf("nested unknown field lost: %+v", postedBody)
	}
	pids, _ := postedBody["ProviderIds"].(map[string]any)
	if pids["Imdb"] != "nm123" || pids["Tmdb"] != "7788" {
		t.Fatalf("unexpected merged ProviderIds: %+v", pids)
	}
	if _, exists := pids["OldKey"]; exists {
		t.Fatalf("expected OldKey to be deleted: %+v", pids)
	}
}

func TestUploadPersonImageAndWebhookAndRefresh(t *testing.T) {
	const apiKey = "emby-upload-refresh-key"
	var (
		gotImageCT   string
		gotImageBody string
		gotRefreshQ  string
		gotRefreshID string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/Items/p-10/Images/Primary":
			gotImageCT = r.Header.Get("Content-Type")
			b, _ := io.ReadAll(r.Body)
			gotImageBody = string(b)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/Refresh"):
			gotRefreshID = r.URL.Path
			gotRefreshQ = r.URL.RawQuery
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})

	rawImg := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 1, 2, 3}
	if err := c.UploadPersonImage(context.Background(), "p-10", "primary", rawImg, "image/png; charset=binary"); err != nil {
		t.Fatalf("UploadPersonImage error: %v", err)
	}
	if gotImageCT != "image/png" {
		t.Fatalf("expected image/png content-type, got %q", gotImageCT)
	}
	if gotImageBody != base64.StdEncoding.EncodeToString(rawImg) {
		t.Fatalf("expected base64 payload, got %q", gotImageBody)
	}

	if err := c.UploadPersonImage(context.Background(), "p-10", "Primary", rawImg, "text/plain"); err == nil {
		t.Fatal("expected non-image content-type rejection")
	}
	if err := c.UploadPersonImage(context.Background(), "p-10", "Banner", rawImg, "image/png"); !errors.Is(err, ErrInvalidImageParam) {
		t.Fatalf("expected ErrInvalidImageParam for unsupported kind, got %v", err)
	}
	tooBig := make([]byte, maxEmbyImageBytes+1)
	if err := c.UploadPersonImage(context.Background(), "p-10", "Primary", tooBig, "image/png"); err == nil {
		t.Fatal("expected size cap error")
	}

	// Webhook ignored event
	if id, err := c.HandleWebhookItemAdded(context.Background(), []byte(`{"Event":"playback.start","Item":{"Id":"m-1"}}`)); err != nil || id != "" {
		t.Fatalf("expected ignored webhook to return (\"\", nil), got (%q, %v)", id, err)
	}
	// Webhook missing ID
	if _, err := c.HandleWebhookItemAdded(context.Background(), []byte(`{"Event":"library.new"}`)); err == nil {
		t.Fatal("expected error for missing item id")
	}
	// Webhook library.new triggers refresh
	id, err := c.HandleWebhookItemAdded(context.Background(), []byte(`{"Event":"library.new","Item":{"Id":"item-99"}}`))
	if err != nil || id != "item-99" {
		t.Fatalf("HandleWebhookItemAdded error: id=%q err=%v", id, err)
	}
	if gotRefreshID != "/Items/item-99/Refresh" || !strings.Contains(gotRefreshQ, "MetadataRefreshMode=FullRefresh") || !strings.Contains(gotRefreshQ, "Recursive=true") {
		t.Fatalf("unexpected refresh call: path=%q query=%q", gotRefreshID, gotRefreshQ)
	}

	// Explicit TriggerRefreshByID with replace flags
	if err := c.TriggerRefreshByID(context.Background(), "item-88", true, true); err != nil {
		t.Fatalf("TriggerRefreshByID error: %v", err)
	}
	if !strings.Contains(gotRefreshQ, "ReplaceAllMetadata=true") || !strings.Contains(gotRefreshQ, "ReplaceAllImages=true") {
		t.Fatalf("expected ReplaceAll flags, got %q", gotRefreshQ)
	}

	// Secret redaction check on closed server
	closedSrv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := closedSrv.URL
	closedSrv.Close()

	secretKey := "TOP_SECRET_PERSON_KEY"
	cClosed := NewClient(Options{Enabled: true, BaseURL: closedURL, APIKey: secretKey})
	for _, callErr := range []error{
		func() error { _, e := cClosed.ListPersons(context.Background(), PersonQuery{}); return e }(),
		func() error { _, e := cClosed.FindPersonByName(context.Background(), "abc"); return e }(),
		func() error { _, e := cClosed.GetItemPeople(context.Background(), "m-1"); return e }(),
		cClosed.UploadPersonImage(context.Background(), "p-1", "Primary", rawImg, "image/png"),
		cClosed.TriggerRefreshByID(context.Background(), "p-1", false, false),
	} {
		if callErr == nil || strings.Contains(callErr.Error(), secretKey) {
			t.Fatalf("expected sanitized network error without key, got %v", callErr)
		}
	}
}

func TestGetItemPeople(t *testing.T) {
	const apiKey = "emby-item-people-key"
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/Items" {
			gotQuery = r.URL.RawQuery
			switch r.URL.Query().Get("Ids") {
			case "item-1":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"Items": []map[string]any{
						{
							"Id": "item-1",
							"People": []map[string]any{
								{"Id": "p-1", "Name": "三上悠亚", "Type": "Actor", "Role": "Lead"},
								{"Id": "p-2", "Name": "Director X", "Type": "Director"},
							},
						},
					},
				})
			case "empty-1":
				_ = json.NewEncoder(w).Encode(map[string]any{"Items": []any{}})
			default:
				http.NotFound(w, r)
			}
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})

	if _, err := c.GetItemPeople(context.Background(), "../bad"); !errors.Is(err, ErrInvalidImageParam) {
		t.Fatalf("expected ErrInvalidImageParam for bad id, got %v", err)
	}

	people, err := c.GetItemPeople(context.Background(), "item-1")
	if err != nil {
		t.Fatalf("GetItemPeople error: %v", err)
	}
	if !strings.Contains(gotQuery, "Ids=item-1") || !strings.Contains(gotQuery, "Fields=People") {
		t.Fatalf("unexpected query %q", gotQuery)
	}
	if len(people) != 2 || people[0].ID != "p-1" || people[0].Name != "三上悠亚" || people[0].Role != "Lead" || people[1].Type != "Director" {
		t.Fatalf("unexpected people: %+v", people)
	}

	empty, err := c.GetItemPeople(context.Background(), "empty-1")
	if err != nil || len(empty) != 0 {
		t.Fatalf("expected empty people slice for missing item, got (%+v, %v)", empty, err)
	}
}

func TestParseWebhookEvent(t *testing.T) {
	// 1. library.deleted file payload with whitespace trimming
	ev, err := ParseWebhookEvent([]byte(`{
		"Event": " library.deleted ",
		"Title": " Deleted Movie ",
		"Item": {
			"Id": " 12345 ",
			"Name": " ABC-123 ",
			"Type": " Movie ",
			"Path": " /media/strm/jav/ABC-123/ABC-123.strm ",
			"IsFolder": false
		}
	}`))
	if err != nil {
		t.Fatalf("ParseWebhookEvent file payload error: %v", err)
	}
	if ev.Event != "library.deleted" || ev.Title != "Deleted Movie" || ev.Item == nil {
		t.Fatalf("unexpected parsed event: %+v", ev)
	}
	if ev.Item.ID != "12345" || ev.Item.Name != "ABC-123" || ev.Item.Type != "Movie" || ev.Item.Path != "/media/strm/jav/ABC-123/ABC-123.strm" || ev.Item.IsFolder {
		t.Fatalf("unexpected parsed file item: %+v", ev.Item)
	}

	// 2. library.deleted folder payload
	evFolder, err := ParseWebhookEvent([]byte(`{
		"Event": "library.deleted",
		"Item": {
			"Id": "folder-9",
			"Name": "ABC-123",
			"Type": "Folder",
			"Path": "/media/strm/jav/ABC-123",
			"IsFolder": true
		}
	}`))
	if err != nil {
		t.Fatalf("ParseWebhookEvent folder payload error: %v", err)
	}
	if evFolder.Item == nil || !evFolder.Item.IsFolder || evFolder.Item.Type != "Folder" || evFolder.Item.Path != "/media/strm/jav/ABC-123" {
		t.Fatalf("unexpected parsed folder item: %+v", evFolder.Item)
	}

	// 3. library.new payload
	evNew, err := ParseWebhookEvent([]byte(`{"Event":"library.new","Item":{"Id":"item-1","Name":"New"}}`))
	if err != nil {
		t.Fatalf("ParseWebhookEvent library.new error: %v", err)
	}
	if evNew.Event != "library.new" || evNew.Item == nil || evNew.Item.ID != "item-1" {
		t.Fatalf("unexpected library.new event: %+v", evNew)
	}

	// 4. Empty payload
	if _, err := ParseWebhookEvent(nil); err == nil || err.Error() != "Emby Webhook 内容为空" {
		t.Fatalf("expected empty webhook error, got %v", err)
	}

	// 5. Oversized payload (> 1MB)
	oversized := make([]byte, maxWebhookPayloadBytes+1)
	if _, err := ParseWebhookEvent(oversized); err == nil || err.Error() != "Emby Webhook 内容超过 1MB 上限" {
		t.Fatalf("expected oversized webhook error, got %v", err)
	}

	// 6. Invalid JSON
	if _, err := ParseWebhookEvent([]byte(`{bad json`)); err == nil || err.Error() != "解析 Emby Webhook 内容失败" {
		t.Fatalf("expected invalid JSON error, got %v", err)
	}
}

func TestListPersonsFallbackOn500(t *testing.T) {
	const apiKey = "emby-list-500-key"
	var hitPersons, hitItems bool
	var gotItemsQuery string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/Persons":
			hitPersons = true
			w.WriteHeader(http.StatusInternalServerError)
		case "/Items":
			hitItems = true
			gotItemsQuery = r.URL.RawQuery
			_ = json.NewEncoder(w).Encode(map[string]any{
				"TotalRecordCount": 1,
				"Items": []map[string]any{
					{"Id": "p-fallback-500", "Name": "松島かえで"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
	res, err := c.ListPersons(context.Background(), PersonQuery{SearchTerm: "松島かえで", Limit: 20})
	if err != nil {
		t.Fatalf("expected ListPersons to fall back on 500, got err=%v", err)
	}
	if !hitPersons || !hitItems || !strings.Contains(gotItemsQuery, "IncludeItemTypes=Person") {
		t.Fatalf("expected /Persons 500 -> /Items?IncludeItemTypes=Person fallback, hitPersons=%v hitItems=%v query=%q",
			hitPersons, hitItems, gotItemsQuery)
	}
	if len(res.Items) != 1 || res.Items[0].ID != "p-fallback-500" {
		t.Fatalf("unexpected fallback result: %+v", res)
	}
}

func TestFindPersonByNameFallbackOn500And400(t *testing.T) {
	const apiKey = "emby-find-500-key"

	t.Run("500 on /Persons/{name} falls back to exact match and nil on miss", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != apiKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/Persons/") {
				if strings.HasSuffix(r.URL.Path, "BadReq") {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			if r.URL.Path == "/Persons" {
				switch r.URL.Query().Get("SearchTerm") {
				case "松島かえで":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"TotalRecordCount": 2,
						"Items": []map[string]any{
							{"Id": "p-other", "Name": "松島かえで（別）"},
							{"Id": "p-exact", "Name": "松島かえで"},
						},
					})
				case "BadReq":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"TotalRecordCount": 1,
						"Items": []map[string]any{
							{"Id": "p-badreq", "Name": "BadReq"},
						},
					})
				default:
					_ = json.NewEncoder(w).Encode(map[string]any{
						"TotalRecordCount": 0,
						"Items":            []any{},
					})
				}
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})

		matched, err := c.FindPersonByName(context.Background(), "松島かえで")
		if err != nil || matched == nil || matched.ID != "p-exact" {
			t.Fatalf("expected fallback exact match p-exact on 500, got person=%+v err=%v", matched, err)
		}

		badReqMatched, err := c.FindPersonByName(context.Background(), "BadReq")
		if err != nil || badReqMatched == nil || badReqMatched.ID != "p-badreq" {
			t.Fatalf("expected fallback exact match p-badreq on 400, got person=%+v err=%v", badReqMatched, err)
		}

		missing, err := c.FindPersonByName(context.Background(), "不存在的演员")
		if err != nil || missing != nil {
			t.Fatalf("expected (nil, nil) when fallback has no match, got person=%+v err=%v", missing, err)
		}
	})

	t.Run("all endpoints 500 returns server status error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != apiKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		p, err := c.FindPersonByName(context.Background(), "松島かえで")
		if err == nil || p != nil {
			t.Fatalf("expected error when all endpoints return 500, got person=%+v err=%v", p, err)
		}
		if !IsServerStatusError(err) {
			t.Fatalf("expected IsServerStatusError(err)==true, got %v", err)
		}
	})
}

func TestGetPersonEmptyItemsListReturnsNotFoundWithoutDirectCall(t *testing.T) {
	const apiKey = "emby-getperson-empty-key"
	var hitDirectItem bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/Users":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"Id": "u-1", "Name": "admin"}})
		case "/Users/u-1/Items/stale-id":
			w.WriteHeader(http.StatusInternalServerError)
		case "/Items":
			if r.URL.Query().Get("Ids") == "stale-id" {
				_ = json.NewEncoder(w).Encode(map[string]any{"Items": []any{}})
				return
			}
			http.NotFound(w, r)
		case "/Items/stale-id":
			hitDirectItem = true
			w.WriteHeader(http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
	_, err := c.GetPerson(context.Background(), "stale-id")
	if !errors.Is(err, ErrPersonNotFound) {
		t.Fatalf("expected ErrPersonNotFound when /Items?Ids returns empty list, got %v", err)
	}
	if hitDirectItem {
		t.Fatal("must NOT call /Items/{id} when /Items?Ids={id} already returned 200 with empty Items")
	}
}
