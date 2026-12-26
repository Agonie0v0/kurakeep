package emby

import (
	"context"
	"encoding/json"
	"errors"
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
}
