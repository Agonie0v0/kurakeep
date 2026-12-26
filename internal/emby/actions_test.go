package emby

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTriggerLibraryRefresh(t *testing.T) {
	const apiKey = "emby-refresh-secret"

	t.Run("full library refresh when libraryID empty", func(t *testing.T) {
		var gotMethod, gotPath, gotQuery string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != apiKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			gotMethod = r.Method
			gotPath = r.URL.Path
			gotQuery = r.URL.RawQuery
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		if err := c.TriggerLibraryRefresh(context.Background(), "   "); err != nil {
			t.Fatalf("TriggerLibraryRefresh(all) error = %v", err)
		}
		if gotMethod != http.MethodPost || gotPath != "/Library/Refresh" || gotQuery != "" {
			t.Fatalf("unexpected request: %s %s?%s", gotMethod, gotPath, gotQuery)
		}
	})

	t.Run("specific library refresh with query params", func(t *testing.T) {
		var gotMethod, gotPath, gotQuery string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != apiKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			gotMethod = r.Method
			gotPath = r.URL.Path
			gotQuery = r.URL.RawQuery
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		if err := c.TriggerLibraryRefresh(context.Background(), "lib-42"); err != nil {
			t.Fatalf("TriggerLibraryRefresh(lib-42) error = %v", err)
		}
		if gotMethod != http.MethodPost || gotPath != "/Items/lib-42/Refresh" {
			t.Fatalf("unexpected request: %s %s", gotMethod, gotPath)
		}
		for _, want := range []string{"Recursive=true", "MetadataRefreshMode=Default", "ImageRefreshMode=Default"} {
			if !strings.Contains(gotQuery, want) {
				t.Fatalf("query %q missing %q", gotQuery, want)
			}
		}
	})

	t.Run("invalid libraryID rejected", func(t *testing.T) {
		c := NewClient(Options{Enabled: true, BaseURL: "http://127.0.0.1:8096", APIKey: apiKey})
		err := c.TriggerLibraryRefresh(context.Background(), "../bad")
		if !errors.Is(err, ErrInvalidImageParam) {
			t.Fatalf("expected ErrInvalidImageParam, got %v", err)
		}
	})

	t.Run("specific library 404 returns ErrItemNotFound", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		err := c.TriggerLibraryRefresh(context.Background(), "missing-lib")
		if !errors.Is(err, ErrItemNotFound) {
			t.Fatalf("expected ErrItemNotFound, got %v", err)
		}
	})
}

func TestSetItemPlayedAndFavorite(t *testing.T) {
	const apiKey = "emby-user-action-secret"
	var calls []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/Users":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": "user-norm", "Name": "Guest", "Policy": map[string]any{"IsAdministrator": false, "IsDisabled": false}},
				{"Id": "user-admin", "Name": "Admin", "Policy": map[string]any{"IsAdministrator": true, "IsDisabled": false}},
			})
		case "/Users/user-admin/PlayedItems/item-100",
			"/Users/user-admin/FavoriteItems/item-100":
			calls = append(calls, r.Method+" "+r.URL.Path)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"Played":true}`))
		case "/Users/user-admin/PlayedItems/missing-item",
			"/Users/user-admin/FavoriteItems/missing-item":
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})

	if err := c.SetItemPlayed(context.Background(), "item-100", true); err != nil {
		t.Fatalf("SetItemPlayed(true) error = %v", err)
	}
	if err := c.SetItemPlayed(context.Background(), "item-100", false); err != nil {
		t.Fatalf("SetItemPlayed(false) error = %v", err)
	}
	if err := c.SetItemFavorite(context.Background(), "item-100", true); err != nil {
		t.Fatalf("SetItemFavorite(true) error = %v", err)
	}
	if err := c.SetItemFavorite(context.Background(), "item-100", false); err != nil {
		t.Fatalf("SetItemFavorite(false) error = %v", err)
	}

	wantCalls := []string{
		"POST /Users/user-admin/PlayedItems/item-100",
		"DELETE /Users/user-admin/PlayedItems/item-100",
		"POST /Users/user-admin/FavoriteItems/item-100",
		"DELETE /Users/user-admin/FavoriteItems/item-100",
	}
	if len(calls) != len(wantCalls) {
		t.Fatalf("calls = %v, want %v", calls, wantCalls)
	}
	for i := range wantCalls {
		if calls[i] != wantCalls[i] {
			t.Fatalf("call[%d] = %q, want %q", i, calls[i], wantCalls[i])
		}
	}

	if err := c.SetItemPlayed(context.Background(), "bad/id", true); !errors.Is(err, ErrInvalidImageParam) {
		t.Fatalf("SetItemPlayed invalid id = %v, want ErrInvalidImageParam", err)
	}
	if err := c.SetItemFavorite(context.Background(), "bad$id", true); !errors.Is(err, ErrInvalidImageParam) {
		t.Fatalf("SetItemFavorite invalid id = %v, want ErrInvalidImageParam", err)
	}
	if err := c.SetItemPlayed(context.Background(), "missing-item", true); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("SetItemPlayed missing = %v, want ErrItemNotFound", err)
	}
	if err := c.SetItemFavorite(context.Background(), "missing-item", false); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("SetItemFavorite missing = %v, want ErrItemNotFound", err)
	}
}

func TestDeleteItem(t *testing.T) {
	const apiKey = "emby-delete-secret"

	t.Run("204 no content succeeds", func(t *testing.T) {
		var gotMethod, gotPath string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != apiKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			gotMethod = r.Method
			gotPath = r.URL.Path
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		if err := c.DeleteItem(context.Background(), "item-del-1"); err != nil {
			t.Fatalf("DeleteItem error = %v", err)
		}
		if gotMethod != http.MethodDelete || gotPath != "/Items/item-del-1" {
			t.Fatalf("unexpected request: %s %s", gotMethod, gotPath)
		}
	})

	t.Run("401 and 403 return permission error", func(t *testing.T) {
		for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(code)
			}))
			c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
			err := c.DeleteItem(context.Background(), "item-forbid")
			srv.Close()
			if !errors.Is(err, ErrDeleteForbidden) {
				t.Fatalf("status %d: expected ErrDeleteForbidden, got %v", code, err)
			}
			if !strings.Contains(err.Error(), "允许删除媒体") {
				t.Fatalf("status %d: unexpected error text: %v", code, err)
			}
		}
	})

	t.Run("404 returns not found error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.NotFound(w, nil)
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		err := c.DeleteItem(context.Background(), "item-404")
		if !errors.Is(err, ErrItemNotFound) || err.Error() != "未找到对应的 Emby 条目" {
			t.Fatalf("expected ErrItemNotFound, got %v", err)
		}
	})

	t.Run("500 and read-only mount error provide mount write permission hint", func(t *testing.T) {
		cases := []struct {
			name string
			code int
			body string
		}{
			{name: "500 internal error", code: http.StatusInternalServerError, body: "Internal Server Error"},
			{name: "read-only filesystem body", code: http.StatusBadRequest, body: "System.IO.IOException: Read-only file system"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(tc.code)
					_, _ = w.Write([]byte(tc.body))
				}))
				defer srv.Close()

				c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
				err := c.DeleteItem(context.Background(), "item-ro")
				if !errors.Is(err, ErrDeleteReadOnly) {
					t.Fatalf("expected ErrDeleteReadOnly, got %v", err)
				}
				if !strings.Contains(err.Error(), "挂载目录写权限") {
					t.Fatalf("expected mount write permission hint, got %v", err)
				}
			})
		}
	})

	t.Run("invalid itemID rejected", func(t *testing.T) {
		c := NewClient(Options{Enabled: true, BaseURL: "http://127.0.0.1:8096", APIKey: apiKey})
		if err := c.DeleteItem(context.Background(), "bad id!"); !errors.Is(err, ErrInvalidImageParam) {
			t.Fatalf("expected ErrInvalidImageParam, got %v", err)
		}
	})

	t.Run("fallback to DELETE /Items?Ids= when /Items/{id} returns 400", func(t *testing.T) {
		var calls []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != apiKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			calls = append(calls, r.Method+" "+r.URL.RequestURI())
			if r.Method == http.MethodDelete && r.URL.Path == "/Items/item-fb-1" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte("Bad Request"))
				return
			}
			if r.Method == http.MethodDelete && r.URL.Path == "/Items" && r.URL.Query().Get("Ids") == "item-fb-1" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		if err := c.DeleteItem(context.Background(), "item-fb-1"); err != nil {
			t.Fatalf("DeleteItem fallback 1 error = %v", err)
		}
		want := []string{
			"DELETE /Items/item-fb-1",
			"DELETE /Items?Ids=item-fb-1",
		}
		if strings.Join(calls, ",") != strings.Join(want, ",") {
			t.Fatalf("calls = %v, want %v", calls, want)
		}
	})

	t.Run("fallback to POST /Items/Delete?Ids= when first two return 400/405", func(t *testing.T) {
		var calls []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != apiKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			calls = append(calls, r.Method+" "+r.URL.RequestURI())
			switch {
			case r.Method == http.MethodDelete && r.URL.Path == "/Items/item-fb-2":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte("unsupported single delete"))
			case r.Method == http.MethodDelete && r.URL.Path == "/Items" && r.URL.Query().Get("Ids") == "item-fb-2":
				w.WriteHeader(http.StatusMethodNotAllowed)
			case r.Method == http.MethodPost && r.URL.Path == "/Items/Delete" && r.URL.Query().Get("Ids") == "item-fb-2":
				w.WriteHeader(http.StatusNoContent)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		if err := c.DeleteItem(context.Background(), "item-fb-2"); err != nil {
			t.Fatalf("DeleteItem fallback 2 error = %v", err)
		}
		want := []string{
			"DELETE /Items/item-fb-2",
			"DELETE /Items?Ids=item-fb-2",
			"POST /Items/Delete?Ids=item-fb-2",
		}
		if strings.Join(calls, ",") != strings.Join(want, ",") {
			t.Fatalf("calls = %v, want %v", calls, want)
		}
	})

	t.Run("all three endpoints 400 missing user context returns ErrDeleteRequiresUserContext with raw snippet", func(t *testing.T) {
		var calls []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls = append(calls, r.Method+" "+r.URL.RequestURI())
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("Value cannot be null. (Parameter 'user')"))
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		err := c.DeleteItem(context.Background(), "item-user-ctx")
		if !errors.Is(err, ErrDeleteRequiresUserContext) {
			t.Fatalf("expected ErrDeleteRequiresUserContext, got %v", err)
		}
		if !strings.Contains(err.Error(), "Value cannot be null. (Parameter 'user')") {
			t.Fatalf("expected raw Emby message preserved, got %v", err)
		}
		if len(calls) != 3 {
			t.Fatalf("expected 3 fallback attempts, got %d (%v)", len(calls), calls)
		}
	})

	t.Run("primary 400 user context preserved even if fallback routes return 404 or 405", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete && r.URL.Path == "/Items/item-user-404" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte("Value cannot be null. (Parameter 'user')"))
				return
			}
			if r.Method == http.MethodDelete && r.URL.Path == "/Items" {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		err := c.DeleteItem(context.Background(), "item-user-404")
		if !errors.Is(err, ErrDeleteRequiresUserContext) {
			t.Fatalf("expected ErrDeleteRequiresUserContext, got %v", err)
		}
		if errors.Is(err, ErrItemNotFound) {
			t.Fatalf("must not misclassify fallback 404 as ErrItemNotFound: %v", err)
		}
	})

	t.Run("plain 400 preserves sanitized Emby response body and strips HTML", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("  <p>Invalid   request\nfor token=" + apiKey + "   on item</p>  "))
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		err := c.DeleteItem(context.Background(), "item-plain-400")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if errors.Is(err, ErrDeleteRequiresUserContext) || errors.Is(err, ErrDeleteReadOnly) {
			t.Fatalf("unexpected sentinel error: %v", err)
		}
		if strings.Contains(err.Error(), apiKey) {
			t.Fatalf("API key leaked in error: %v", err)
		}
		if !strings.Contains(err.Error(), "Invalid request for token=*** on item") {
			t.Fatalf("expected sanitized body in error, got %v", err)
		}
	})

	t.Run("HTML document error page is ignored by snippet formatter", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("<!DOCTYPE html><html><head><title>400</title></head><body><h1>Bad Request</h1></body></html>"))
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		err := c.DeleteItem(context.Background(), "item-html-400")
		if err == nil || err.Error() != "Emby 删除条目失败 (HTTP 400)" {
			t.Fatalf("expected clean HTTP 400 without HTML page, got %v", err)
		}
	})
}

func TestNotifyMediaUpdated(t *testing.T) {
	const apiKey = "emby-notify-secret"
	var gotBody mediaUpdatedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != apiKey || r.Method != http.MethodPost || r.URL.Path != "/Library/Media/Updated" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
	if err := c.NotifyMediaUpdated(context.Background(), "/media/国产/丝足玩家", "Deleted"); err != nil {
		t.Fatalf("NotifyMediaUpdated error = %v", err)
	}
	if len(gotBody.Updates) != 2 ||
		gotBody.Updates[0].Path != "/media/国产/丝足玩家" || gotBody.Updates[0].UpdateType != "Deleted" ||
		gotBody.Updates[1].Path != "/media/国产" || gotBody.Updates[1].UpdateType != "Modified" {
		t.Fatalf("unexpected media updates payload: %+v", gotBody.Updates)
	}
}

func TestFormatEmbyRespSnippetHTMLUnescape(t *testing.T) {
	const apiKey = "secret-emby-key-42"
	c := NewClient(Options{Enabled: true, BaseURL: "http://127.0.0.1:8096", APIKey: apiKey})

	got := c.formatEmbyRespSnippet("<p>Value cannot be null. (Parameter &#39;user&#39;) &amp; key=" + apiKey + "</p>")
	want := "Value cannot be null. (Parameter 'user') & key=***"
	if got != want {
		t.Fatalf("formatEmbyRespSnippet = %q, want %q", got, want)
	}

	// Verify DeleteItem also decodes &#39;user&#39; and classifies ErrDeleteRequiresUserContext cleanly.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("Value cannot be null. (Parameter &#39;user&#39;)"))
	}))
	defer srv.Close()

	c2 := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
	err := c2.DeleteItem(context.Background(), "item-entity-400")
	if !errors.Is(err, ErrDeleteRequiresUserContext) {
		t.Fatalf("expected ErrDeleteRequiresUserContext, got %v", err)
	}
	if strings.Contains(err.Error(), "&#39;") || !strings.Contains(err.Error(), "Parameter 'user'") {
		t.Fatalf("expected decoded single quotes in error, got %v", err)
	}
}

func TestOpenVideoStream(t *testing.T) {
	const apiKey = "emby-stream-secret"

	t.Run("direct stream forwards token, Range, and If-Range", func(t *testing.T) {
		var gotPath, gotQuery, gotToken, gotRange, gotIfRange string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotQuery = r.URL.RawQuery
			gotToken = r.Header.Get("X-Emby-Token")
			gotRange = r.Header.Get("Range")
			gotIfRange = r.Header.Get("If-Range")
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Content-Range", "bytes 0-3/10")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("0123"))
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		resp, err := c.OpenVideoStream(context.Background(), "vid-101", false, 0, "bytes=0-3", `"etag-1"`)
		if err != nil {
			t.Fatalf("OpenVideoStream(direct) error = %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)

		if resp.StatusCode != http.StatusPartialContent || string(body) != "0123" {
			t.Fatalf("unexpected response: status=%d body=%q", resp.StatusCode, body)
		}
		if gotPath != "/Videos/vid-101/stream" || gotQuery != "static=true" {
			t.Fatalf("unexpected request URL: %s?%s", gotPath, gotQuery)
		}
		if gotToken != apiKey || gotRange != "bytes=0-3" || gotIfRange != `"etag-1"` {
			t.Fatalf("unexpected headers: token=%q range=%q ifRange=%q", gotToken, gotRange, gotIfRange)
		}
	})

	t.Run("transcode stream sets codecs, StartTimeTicks, and omits Range", func(t *testing.T) {
		var gotPath, gotQuery, gotRange string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Emby-Token") != apiKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			gotPath = r.URL.Path
			gotQuery = r.URL.RawQuery
			gotRange = r.Header.Get("Range")
			w.Header().Set("Content-Type", "video/mp4")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("TRANSCODED"))
		}))
		defer srv.Close()

		c := NewClient(Options{Enabled: true, BaseURL: srv.URL, APIKey: apiKey})
		resp, err := c.OpenVideoStream(context.Background(), "vid-202", true, 30, "bytes=0-10", "")
		if err != nil {
			t.Fatalf("OpenVideoStream(transcode) error = %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)

		if resp.StatusCode != http.StatusOK || string(body) != "TRANSCODED" {
			t.Fatalf("unexpected response: status=%d body=%q", resp.StatusCode, body)
		}
		if gotPath != "/Videos/vid-202/stream.mp4" {
			t.Fatalf("got path %q, want /Videos/vid-202/stream.mp4", gotPath)
		}
		for _, want := range []string{"VideoCodec=h264", "AudioCodec=aac", "AudioBitrate=192000", "VideoBitrate=6000000", "StartTimeTicks=300000000"} {
			if !strings.Contains(gotQuery, want) {
				t.Fatalf("query %q missing %q", gotQuery, want)
			}
		}
		if gotRange != "" {
			t.Fatalf("transcode request must not send Range header, got %q", gotRange)
		}
	})

	t.Run("invalid itemID rejected", func(t *testing.T) {
		c := NewClient(Options{Enabled: true, BaseURL: "http://127.0.0.1:8096", APIKey: apiKey})
		if _, err := c.OpenVideoStream(context.Background(), "../bad", false, 0, "", ""); !errors.Is(err, ErrInvalidImageParam) {
			t.Fatalf("expected ErrInvalidImageParam, got %v", err)
		}
	})
}
