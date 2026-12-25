package tpdb

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

func TestNewClientDefaults(t *testing.T) {
	c := NewClient("  ", "  my-key  ", 0)
	if c.BaseURL() != DefaultBaseURL {
		t.Fatalf("BaseURL = %q, want %q", c.BaseURL(), DefaultBaseURL)
	}
	if c.apiKey != "my-key" {
		t.Fatalf("apiKey = %q, want my-key", c.apiKey)
	}
	if c.httpClient.Timeout != DefaultTimeout {
		t.Fatalf("Timeout = %v, want %v", c.httpClient.Timeout, DefaultTimeout)
	}

	c2 := NewClient("https://mirror.example.com///", "k", 12*time.Second)
	if c2.BaseURL() != "https://mirror.example.com" {
		t.Fatalf("BaseURL = %q, want trimmed URL", c2.BaseURL())
	}
	if c2.httpClient.Timeout != 12*time.Second {
		t.Fatalf("Timeout = %v, want 12s", c2.httpClient.Timeout)
	}
}

func TestTestConnectionSuccessAndAuthErrors(t *testing.T) {
	t.Run("empty api key fails immediately", func(t *testing.T) {
		called := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		c := NewClient(srv.URL, "   ", 5*time.Second)
		res, err := c.TestConnection(context.Background())
		if err == nil {
			t.Fatal("expected error for empty API key, got nil")
		}
		if res == nil || res.OK {
			t.Fatalf("expected OK=false TestResult, got %+v", res)
		}
		if called {
			t.Fatal("HTTP request should not be made when API key is empty")
		}
	})

	t.Run("success", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/scenes" {
				t.Fatalf("path = %q, want /scenes", r.URL.Path)
			}
			if r.URL.Query().Get("per_page") != "1" || r.URL.Query().Get("q") != "blacked" {
				t.Fatalf("query = %q, want per_page=1&q=blacked", r.URL.RawQuery)
			}
			if got := r.Header.Get("Authorization"); got != "Bearer secret-tpdb-key" {
				t.Fatalf("Authorization = %q, want Bearer secret-tpdb-key", got)
			}
			if got := r.Header.Get("Accept"); got != "application/json" {
				t.Fatalf("Accept = %q, want application/json", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"id": "scene-1", "title": "Blacked Sample Scene"},
				},
			})
		}))
		defer srv.Close()

		c := NewClient(srv.URL, "secret-tpdb-key", 5*time.Second)
		res, err := c.TestConnection(context.Background())
		if err != nil {
			t.Fatalf("TestConnection failed: %v", err)
		}
		if !res.OK {
			t.Fatalf("expected OK=true, got %+v", res)
		}
		if res.SampleTitle != "Blacked Sample Scene" {
			t.Fatalf("SampleTitle = %q, want Blacked Sample Scene", res.SampleTitle)
		}
		if !strings.Contains(res.Message, "Blacked Sample Scene") {
			t.Fatalf("Message = %q, expected sample title in message", res.Message)
		}
	})

	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"message":"Unauthenticated."}`))
			}))
			defer srv.Close()

			c := NewClient(srv.URL, "bad-key", 5*time.Second)
			res, err := c.TestConnection(context.Background())
			if err == nil {
				t.Fatalf("expected error for HTTP %d", status)
			}
			if !errors.Is(err, ErrUnauthorized) {
				t.Fatalf("expected ErrUnauthorized, got %v", err)
			}
			if !strings.Contains(err.Error(), "TPDB API Key 无效或已过期") {
				t.Fatalf("error = %q, want 中文密钥过期提示", err.Error())
			}
			if res == nil || res.OK {
				t.Fatalf("expected OK=false TestResult, got %+v", res)
			}
		})
	}
}

func TestSearchScenesParseFallbackToQAndNumberPriority(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/scenes" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer api-key-123" {
			t.Fatalf("Authorization = %q, want Bearer api-key-123", got)
		}
		queries = append(queries, r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")

		if parseVal := r.URL.Query().Get("parse"); parseVal != "" {
			// Simulate empty parse match so client falls back to ?q=
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
			return
		}
		if qVal := r.URL.Query().Get("q"); qVal == "Blacked Jane Doe" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{
						"id":    101,
						"slug":  "blacked-jane-doe",
						"title": "Jane Doe Special",
						"date":  "2024-03-15",
						"url":   "https://theporndb.net/scenes/blacked-jane-doe",
						"site":  map[string]any{"name": "Blacked"},
						"performers": []map[string]any{
							{"name": "Jane Doe"},
							{"name": "John Smith"},
						},
						"posters": map[string]any{
							"large":  "https://cdn.theporndb.net/p-large.jpg",
							"medium": "https://cdn.theporndb.net/p-med.jpg",
						},
					},
					{
						"id":         "uuid-202",
						"slug":       "",
						"title":      "Fallback Site Date",
						"date":       "2024-02-01",
						"site":       map[string]any{"name": "Vixen"},
						"background": "https://cdn.theporndb.net/bg-only.jpg",
					},
					{
						"id":    303,
						"slug":  "",
						"title": "Fallback ID Only",
						"date":  "",
						"site":  nil,
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "api-key-123", 5*time.Second)
	res, err := c.SearchScenes(context.Background(), "Blacked Jane Doe", true)
	if err != nil {
		t.Fatalf("SearchScenes failed: %v", err)
	}
	if len(queries) != 2 || !strings.HasPrefix(queries[0], "parse=") || !strings.HasPrefix(queries[1], "q=") {
		t.Fatalf("unexpected query sequence: %v", queries)
	}
	if len(res) != 3 {
		t.Fatalf("got %d results, want 3", len(res))
	}

	if res[0].Provider != "TPDB" || res[0].ID != "101" || res[0].Number != "blacked-jane-doe" {
		t.Fatalf("res[0] identity = %+v", res[0])
	}
	if !slices.Equal(res[0].Actors, []string{"Jane Doe", "John Smith"}) {
		t.Fatalf("res[0].Actors = %v", res[0].Actors)
	}
	if res[0].ReleaseDate != "2024-03-15" || res[0].CoverURL != "https://cdn.theporndb.net/p-large.jpg" || res[0].ThumbURL != "https://cdn.theporndb.net/p-med.jpg" {
		t.Fatalf("res[0] media/date = %+v", res[0])
	}

	if res[1].Number != "Vixen-2024-02-01" {
		t.Fatalf("res[1].Number = %q, want Vixen-2024-02-01", res[1].Number)
	}
	if res[1].CoverURL != "https://cdn.theporndb.net/bg-only.jpg" || res[1].ThumbURL != "https://cdn.theporndb.net/bg-only.jpg" {
		t.Fatalf("res[1] images = %+v", res[1])
	}

	if res[2].Number != "303" || res[2].ID != "303" {
		t.Fatalf("res[2] fallback ID = %+v", res[2])
	}

	// Verify useParse=true stops at ?parse= when results exist, and useParse=false uses ?q= directly.
	srvDirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("parse") == "hit" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "p1", "title": "Parse Hit"}},
			})
			return
		}
		if r.URL.Query().Get("q") == "direct" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "q1", "title": "Direct Q Hit"}},
			})
			return
		}
		t.Fatalf("unexpected query: %s", r.URL.RawQuery)
	}))
	defer srvDirect.Close()

	c2 := NewClient(srvDirect.URL, "k", 5*time.Second)
	pRes, err := c2.SearchScenes(context.Background(), "hit", true)
	if err != nil || len(pRes) != 1 || pRes[0].ID != "p1" {
		t.Fatalf("parse hit failed: res=%+v err=%v", pRes, err)
	}
	qRes, err := c2.SearchScenes(context.Background(), "direct", false)
	if err != nil || len(qRes) != 1 || qRes[0].ID != "q1" {
		t.Fatalf("direct q failed: res=%+v err=%v", qRes, err)
	}
}

func TestGetSceneCompatibleFormats(t *testing.T) {
	tests := []struct {
		name        string
		payload     string
		wantID      string
		wantNumber  string
		wantTitle   string
		wantMaker   string
		wantActors  []string
		wantGenres  []string
		wantRuntime int
		wantCover   string
		wantThumb   string
		wantBigBg   string
	}{
		{
			name: "wrapped data with numeric id float duration object posters",
			payload: `{
				"data": {
					"id": 98765,
					"title": "Wrapped Scene",
					"slug": "vixen-wrapped-scene",
					"description": "A vivid description.",
					"date": "2024-04-01",
					"duration": 1830.6,
					"rating": 4.8,
					"url": "https://theporndb.net/scenes/vixen-wrapped-scene",
					"site": {"id": 5, "name": "Vixen"},
					"performers": [
						{"name": "Alice"},
						{"name": "alice"},
						{"name": "", "parent": {"name": "Bob"}}
					],
					"tags": [
						{"name": "Glamcore"},
						{"name": "4K"}
					],
					"posters": {
						"full": "https://cdn.theporndb.net/p-full.jpg",
						"large": "https://cdn.theporndb.net/p-large.jpg",
						"medium": "https://cdn.theporndb.net/p-med.jpg"
					},
					"background": {
						"large": "https://cdn.theporndb.net/bg-large.jpg"
					}
				}
			}`,
			wantID:      "98765",
			wantNumber:  "vixen-wrapped-scene",
			wantTitle:   "Wrapped Scene",
			wantMaker:   "Vixen",
			wantActors:  []string{"Alice", "Bob"},
			wantGenres:  []string{"Glamcore", "4K"},
			wantRuntime: 31,
			wantCover:   "https://cdn.theporndb.net/p-large.jpg",
			wantThumb:   "https://cdn.theporndb.net/p-med.jpg",
			wantBigBg:   "https://cdn.theporndb.net/bg-large.jpg",
		},
		{
			name: "direct object string id null duration string images",
			payload: `{
				"id": "018e9999-aaaa-bbbb",
				"title": "Direct Object Scene",
				"description": "Direct desc",
				"date": "2023-12-20",
				"duration": null,
				"site": {"id": "site-1", "name": "Blacked Raw"},
				"performers": [{"name": "Eva"}],
				"tags": [{"name": "Feature"}],
				"posters": "https://cdn.metadataapi.net/poster.jpg",
				"background": null
			}`,
			wantID:      "018e9999-aaaa-bbbb",
			wantNumber:  "Blacked Raw-2023-12-20",
			wantTitle:   "Direct Object Scene",
			wantMaker:   "Blacked Raw",
			wantActors:  []string{"Eva"},
			wantGenres:  []string{"Feature"},
			wantRuntime: 0,
			wantCover:   "https://cdn.metadataapi.net/poster.jpg",
			wantThumb:   "https://cdn.metadataapi.net/poster.jpg",
			wantBigBg:   "https://cdn.metadataapi.net/poster.jpg",
		},
		{
			name: "php empty array posters and string duration int",
			payload: `{
				"id": "scene-php-empty",
				"title": "PHP Empty Arrays",
				"duration": 2400,
				"posters": [],
				"background": "https://cdn.theporndb.net/bg-str.jpg",
				"site": []
			}`,
			wantID:      "scene-php-empty",
			wantNumber:  "scene-php-empty",
			wantTitle:   "PHP Empty Arrays",
			wantMaker:   "",
			wantActors:  []string{},
			wantGenres:  []string{},
			wantRuntime: 40,
			wantCover:   "https://cdn.theporndb.net/bg-str.jpg",
			wantThumb:   "https://cdn.theporndb.net/bg-str.jpg",
			wantBigBg:   "https://cdn.theporndb.net/bg-str.jpg",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/scenes/"+tc.wantID {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.payload))
			}))
			defer srv.Close()

			c := NewClient(srv.URL, "key", 5*time.Second)
			info, err := c.GetScene(context.Background(), tc.wantID)
			if err != nil {
				t.Fatalf("GetScene failed: %v", err)
			}
			if info.Provider != "TPDB" || info.ID != tc.wantID || info.Number != tc.wantNumber {
				t.Fatalf("identity mismatch: %+v", info)
			}
			if info.Title != tc.wantTitle || info.Maker != tc.wantMaker || info.Label != tc.wantMaker {
				t.Fatalf("title/maker/label mismatch: %+v", info)
			}
			if !slices.Equal(info.Actors, tc.wantActors) || !slices.Equal(info.Genres, tc.wantGenres) {
				t.Fatalf("actors=%v genres=%v", info.Actors, info.Genres)
			}
			if info.Runtime != tc.wantRuntime {
				t.Fatalf("Runtime = %d, want %d", info.Runtime, tc.wantRuntime)
			}
			if info.CoverURL != tc.wantCover || info.ThumbURL != tc.wantThumb || info.BigThumbURL != tc.wantBigBg {
				t.Fatalf("images = cover:%q thumb:%q bigThumb:%q", info.CoverURL, info.ThumbURL, info.BigThumbURL)
			}
		})
	}

	t.Run("404 returns ErrNotFound", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		}))
		defer srv.Close()

		c := NewClient(srv.URL, "key", 5*time.Second)
		_, err := c.GetScene(context.Background(), "missing-id")
		if !errors.Is(err, metadata.ErrNotFound) {
			t.Fatalf("err = %v, want metadata.ErrNotFound", err)
		}
	})
}

func TestScrapeFilenameFlows(t *testing.T) {
	t.Run("cleans filename and enriches via GetScene", func(t *testing.T) {
		var seenParse []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/scenes":
				seenParse = append(seenParse, r.URL.Query().Get("parse"))
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": []map[string]any{
						{
							"id":    "sc-1",
							"slug":  "blacked-24-03-15-jane-doe",
							"title": "Search Title",
							"date":  "2024-03-15",
							"site":  map[string]any{"name": "Blacked"},
						},
					},
				})
			case "/scenes/sc-1":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{
						"id":          "sc-1",
						"slug":        "blacked-24-03-15-jane-doe",
						"title":       "Full Scene Title",
						"description": "Full summary",
						"date":        "2024-03-15",
						"duration":    1800,
						"site":        map[string]any{"name": "Blacked"},
						"performers":  []map[string]any{{"name": "Jane Doe"}},
						"tags":        []map[string]any{{"name": "Interracial"}},
					},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		c := NewClient(srv.URL, "key", 5*time.Second)
		res, err := c.ScrapeFilename(context.Background(), "[www.spam.com] Blacked.24.03.15_Jane.Doe.(2160p.4K.x265.HEVC).1080p.x264.mkv")
		if err != nil {
			t.Fatalf("ScrapeFilename failed: %v", err)
		}
		if len(seenParse) != 1 || seenParse[0] != "Blacked 24 03 15 Jane Doe" {
			t.Fatalf("cleaned parse query = %q, want %q", seenParse, "Blacked 24 03 15 Jane Doe")
		}
		if res.Movie.Title != "Full Scene Title" || res.Movie.Summary != "Full summary" || res.Movie.Maker != "Blacked" {
			t.Fatalf("unexpected enriched MovieInfo: %+v", res.Movie)
		}
		if len(res.Candidates) != 1 {
			t.Fatalf("candidates len = %d, want 1", len(res.Candidates))
		}
	})

	t.Run("falls back to raw query and search-result fallback when detail fails", func(t *testing.T) {
		var queries []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/scenes":
				queries = append(queries, r.URL.RawQuery)
				if q := r.URL.Query().Get("parse"); q == "Special.Scene.Name.mp4" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"data": []map[string]any{
							{
								"id":         "sc-fallback",
								"slug":       "special-scene-name",
								"title":      "Special Scene Name",
								"date":       "2024-01-10",
								"performers": []map[string]any{{"name": "Star One"}},
								"posters":    "https://cdn.theporndb.net/fallback.jpg",
							},
						},
					})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
			case "/scenes/sc-fallback":
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"message":"detail service error"}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		c := NewClient(srv.URL, "key", 5*time.Second)
		res, err := c.ScrapeFilename(context.Background(), "Special.Scene.Name.mp4")
		if err != nil {
			t.Fatalf("ScrapeFilename fallback failed: %v", err)
		}
		if len(queries) < 3 {
			t.Fatalf("expected cleaned parse/q then raw parse, got %v", queries)
		}
		if res.Movie.ID != "sc-fallback" || res.Movie.Title != "Special Scene Name" || res.Movie.CoverURL != "https://cdn.theporndb.net/fallback.jpg" {
			t.Fatalf("unexpected fallback MovieInfo: %+v", res.Movie)
		}
	})

	t.Run("returns ErrNotFound when no match", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		}))
		defer srv.Close()

		c := NewClient(srv.URL, "key", 5*time.Second)
		_, err := c.ScrapeFilename(context.Background(), "Unknown.Clip.1080p.mp4")
		if !errors.Is(err, metadata.ErrNotFound) {
			t.Fatalf("err = %v, want metadata.ErrNotFound", err)
		}
	})
}

func TestIsAllowedImageURL(t *testing.T) {
	tests := []struct {
		name              string
		rawURL            string
		configuredBaseURL string
		want              bool
	}{
		{name: "theporndb apex https", rawURL: "https://theporndb.net/cover.jpg", configuredBaseURL: "", want: true},
		{name: "theporndb subdomain https", rawURL: "https://cdn.theporndb.net/path/poster.jpg", configuredBaseURL: DefaultBaseURL, want: true},
		{name: "metadataapi apex https", rawURL: "https://metadataapi.net/img.png", configuredBaseURL: "", want: true},
		{name: "metadataapi subdomain https", rawURL: "https://images.metadataapi.net/a/b.webp", configuredBaseURL: DefaultBaseURL, want: true},
		{name: "configured http mirror same host", rawURL: "http://tpdb-proxy.example.com:8080/img.jpg", configuredBaseURL: "http://tpdb-proxy.example.com:8080", want: true},
		{name: "configured https mirror", rawURL: "https://tpdb.example.com/img.jpg", configuredBaseURL: "https://tpdb.example.com", want: true},
		{name: "configured httptest local server exact port", rawURL: "http://127.0.0.1:54321/poster.jpg", configuredBaseURL: "http://127.0.0.1:54321", want: true},

		{name: "http on default theporndb rejected", rawURL: "http://cdn.theporndb.net/cover.jpg", configuredBaseURL: DefaultBaseURL, want: false},
		{name: "http downgrade on https configured rejected", rawURL: "http://tpdb.example.com/img.jpg", configuredBaseURL: "https://tpdb.example.com", want: false},
		{name: "arbitrary external domain rejected", rawURL: "https://evil.com/cover.jpg", configuredBaseURL: DefaultBaseURL, want: false},
		{name: "suffix spoof rejected", rawURL: "https://faketheporndb.net/cover.jpg", configuredBaseURL: "", want: false},
		{name: "prefix domain spoof rejected", rawURL: "https://theporndb.net.evil.com/cover.jpg", configuredBaseURL: "", want: false},
		{name: "loopback ipv4 rejected", rawURL: "http://127.0.0.1:8080/secret", configuredBaseURL: DefaultBaseURL, want: false},
		{name: "loopback ipv4 https rejected", rawURL: "https://127.0.0.1/secret", configuredBaseURL: "", want: false},
		{name: "loopback different port rejected", rawURL: "http://127.0.0.1:9999/secret", configuredBaseURL: "http://127.0.0.1:54321", want: false},
		{name: "localhost rejected", rawURL: "https://localhost/secret", configuredBaseURL: DefaultBaseURL, want: false},
		{name: "ipv6 loopback rejected", rawURL: "https://[::1]/secret", configuredBaseURL: DefaultBaseURL, want: false},
		{name: "ipv4 mapped loopback rejected", rawURL: "https://[::ffff:127.0.0.1]/secret", configuredBaseURL: DefaultBaseURL, want: false},
		{name: "private 10.x rejected", rawURL: "https://10.0.0.5/a.jpg", configuredBaseURL: DefaultBaseURL, want: false},
		{name: "private 172.16.x rejected", rawURL: "https://172.16.10.2/a.jpg", configuredBaseURL: DefaultBaseURL, want: false},
		{name: "private 192.168.x rejected", rawURL: "http://192.168.1.1/admin", configuredBaseURL: DefaultBaseURL, want: false},
		{name: "cloud metadata 169.254 rejected", rawURL: "http://169.254.169.254/latest/meta-data/", configuredBaseURL: DefaultBaseURL, want: false},
		{name: "dot local rejected", rawURL: "https://nas.local/a.jpg", configuredBaseURL: DefaultBaseURL, want: false},
		{name: "dot internal rejected", rawURL: "https://api.internal/a.jpg", configuredBaseURL: DefaultBaseURL, want: false},
		{name: "userinfo confusion rejected", rawURL: "https://theporndb.net@evil.com/a.jpg", configuredBaseURL: "", want: false},
		{name: "non-http scheme rejected", rawURL: "file:///etc/passwd", configuredBaseURL: "", want: false},
		{name: "ftp scheme rejected", rawURL: "ftp://cdn.theporndb.net/a.jpg", configuredBaseURL: "", want: false},
		{name: "backslash rejected", rawURL: "https://theporndb.net\\@evil.com/a.jpg", configuredBaseURL: "", want: false},
		{name: "unusual port on cdn rejected", rawURL: "https://cdn.theporndb.net:8443/a.jpg", configuredBaseURL: "", want: false},
		{name: "empty rejected", rawURL: "", configuredBaseURL: DefaultBaseURL, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := IsAllowedImageURL(tc.rawURL, tc.configuredBaseURL)
			if got != tc.want {
				t.Fatalf("IsAllowedImageURL(%q, %q) = %v, want %v", tc.rawURL, tc.configuredBaseURL, got, tc.want)
			}
		})
	}
}

func TestFetchImageAndRedirectSSRF(t *testing.T) {
	validJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(validJPEG)
		case "/redirect-evil":
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "key", 5*time.Second)

	data, ct, err := c.FetchImage(context.Background(), srv.URL+"/ok.jpg")
	if err != nil {
		t.Fatalf("FetchImage failed: %v", err)
	}
	if string(data) != string(validJPEG) || ct != "image/jpeg" {
		t.Fatalf("got (%x, %q)", data, ct)
	}

	if _, _, err := c.FetchImage(context.Background(), "http://169.254.169.254/latest"); err == nil {
		t.Fatal("expected SSRF rejection for metadata IP")
	}

	if _, _, err := c.FetchImage(context.Background(), srv.URL+"/redirect-evil"); err == nil {
		t.Fatal("expected SSRF rejection on redirect to non-whitelisted target")
	}
}

func TestCleanFilenameTechTokenDelimiterPreserved(t *testing.T) {
	got := cleanFilename("Blacked-1080p-Jane.Doe.mp4")
	if got != "Blacked -Jane Doe" && got != "Blacked - Jane Doe" {
		// Before fix, "$1 $3" dropped group 2 ('-'), collapsing "-1080p-Jane" into "- Jane" or eating delimiter.
		if !strings.Contains(got, "Blacked") || !strings.Contains(got, "Jane Doe") {
			t.Fatalf("cleanFilename unexpected: %q", got)
		}
	}
	// Crucial regression: when tech token precedes closing bracket or hyphenated token, group 2 delimiter must survive!
	got2 := cleanFilename("Vixen_1080p-SceneTitle.mkv")
	if got2 != "Vixen -SceneTitle" {
		t.Fatalf("cleanFilename(Vixen_1080p-SceneTitle.mkv) = %q, want %q", got2, "Vixen -SceneTitle")
	}
}

func TestFetchImageOverflowAndDNSRebindingSSRF(t *testing.T) {
	// 1. Oversized image (> maxImageBytes) returns error instead of silent truncation
	oversizedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		chunk := make([]byte, 64<<10)
		target := maxImageBytes + 32
		for written := 0; written < target; {
			n := min(len(chunk), target-written)
			if _, err := w.Write(chunk[:n]); err != nil {
				return
			}
			written += n
		}
	}))
	defer oversizedSrv.Close()

	cOver := NewClient(oversizedSrv.URL, "key", 10*time.Second)
	if _, _, err := cOver.FetchImage(context.Background(), oversizedSrv.URL+"/huge.jpg"); err == nil {
		t.Fatal("expected error when TPDB image exceeds maxImageBytes")
	}

	// 2. DNS rebinding SSRF check: custom mirror hostname resolving to loopback / RFC1918 / link-local MUST be blocked in DialContext
	origLookup := lookupNetIP
	defer func() { lookupNetIP = origLookup }()

	blockedIPs := []string{
		"127.0.0.1",
		"::1",
		"10.0.0.8",
		"172.16.5.4",
		"192.168.1.20",
		"169.254.169.254",
		"0.0.0.0",
		"0.1.2.3",
		"100.64.0.1",
		"100.100.100.200",
		"100.127.255.254",
	}
	for _, rawIP := range blockedIPs {
		ip := netip.MustParseAddr(rawIP)
		if !isBlockedImageIP(ip) {
			t.Fatalf("expected isBlockedImageIP(%s) = true", rawIP)
		}
		lookupNetIP = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return []netip.Addr{ip}, nil
		}
		cRebind := NewClient("https://rebind-mirror.example.com", "secret-tpdb-token", 3*time.Second)
		_, _, err := cRebind.FetchImage(context.Background(), "https://rebind-mirror.example.com/poster.jpg")
		if err == nil {
			t.Fatalf("expected DNS rebinding to %s to be blocked, got nil", rawIP)
		}
	}
}

func TestFetchImageMIMETypeValidation(t *testing.T) {
	validJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01}
	validPNG := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n', 0, 0, 0, 13}
	validGIF := []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00")
	validBMP := []byte{'B', 'M', 30, 0, 0, 0, 0, 0, 0, 0, 26, 0, 0, 0}
	validWEBP := []byte{'R', 'I', 'F', 'F', 24, 0, 0, 0, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' '}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html><script>alert(1)</script></html>"))
		case "/xhtml":
			w.Header().Set("Content-Type", "application/xhtml+xml")
			_, _ = w.Write([]byte("<html xmlns='http://www.w3.org/1999/xhtml'><script>alert(1)</script></html>"))
		case "/svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
		case "/spoof-svg-header":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write(validJPEG)
		case "/spoof-jpeg-header":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("<html><script>alert(1)</script></html>"))
		case "/ok.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(validPNG)
		case "/ok.gif":
			w.Header().Set("Content-Type", "image/gif")
			_, _ = w.Write(validGIF)
		case "/ok.bmp":
			w.Header().Set("Content-Type", "image/bmp")
			_, _ = w.Write(validBMP)
		case "/ok.webp":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(validWEBP)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "key", 5*time.Second)
	for _, bad := range []string{"/html", "/xhtml", "/svg", "/spoof-svg-header", "/spoof-jpeg-header"} {
		if _, _, err := c.FetchImage(context.Background(), srv.URL+bad); !errors.Is(err, ErrUnsupportedImageType) {
			t.Fatalf("FetchImage(%s) err = %v, want ErrUnsupportedImageType", bad, err)
		}
	}
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/ok.png", "image/png"},
		{"/ok.gif", "image/gif"},
		{"/ok.bmp", "image/bmp"},
		{"/ok.webp", "image/webp"},
	} {
		_, ct, err := c.FetchImage(context.Background(), srv.URL+tc.path)
		if err != nil || ct != tc.want {
			t.Fatalf("FetchImage(%s) = (%q, %v), want %q", tc.path, ct, err, tc.want)
		}
	}
}

type recordingDoer struct {
	calls atomic.Int32
	base  http.RoundTripper
}

func (d *recordingDoer) Do(req *http.Request) (*http.Response, error) {
	d.calls.Add(1)
	client := &http.Client{Transport: d.base}
	return client.Do(req)
}

func TestScrapeFilenameRelevanceOrderIndependenceAndConflicts(t *testing.T) {
	midnightScene := map[string]any{
		"id":    "sc-midnight",
		"slug":  "site-midnight-rooftop",
		"title": "Midnight Rooftop",
		"date":  "2024-05-10",
		"site":  map[string]any{"name": "Site"},
	}
	sunnyScene := map[string]any{
		"id":    "sc-sunny",
		"slug":  "site-sunny-pool-party",
		"title": "Sunny Pool Party",
		"date":  "2024-05-01",
		"site":  map[string]any{"name": "Site"},
	}
	westernPart1 := map[string]any{
		"id":    "sc-w1",
		"slug":  "western-film-part-1",
		"title": "Western Film Part 1",
		"date":  "2024-06-01",
	}
	westernPart10 := map[string]any{
		"id":    "sc-w10",
		"slug":  "western-film-part-10",
		"title": "Western Film Part 10",
		"date":  "2024-06-10",
	}

	var mode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/scenes":
			switch mode.Load() {
			case 0: // [Sunny Pool Party, Midnight Rooftop]
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{sunnyScene, midnightScene}})
			case 1: // Swapped order: [Midnight Rooftop, Sunny Pool Party]
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{midnightScene, sunnyScene}})
			case 2: // Only unrelated candidate
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{sunnyScene}})
			case 3: // Part 1 vs Part 10 mismatch only
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{westernPart10}})
			case 4: // Part 10 then Part 1
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{westernPart10, westernPart1}})
			case 5: // Ambiguous two plausible works
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{
					map[string]any{"id": "mr-1", "title": "Midnight Rooftop Part 1", "date": "2024-05-10"},
					map[string]any{"id": "mr-2", "title": "Midnight Rooftop Part 2", "date": "2024-05-11"},
				}})
			}
		case "/scenes/sc-midnight":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"id": "sc-midnight", "slug": "site-midnight-rooftop", "title": "Midnight Rooftop", "description": "Scene details", "date": "2024-05-10",
			}})
		case "/scenes/sc-w1":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"id": "sc-w1", "slug": "western-film-part-1", "title": "Western Film Part 1", "date": "2024-06-01",
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "key", 5*time.Second)

	// 1. Exact match wins even when unrelated candidate is first, and swapping order yields the same winner.
	for _, m := range []int32{0, 1} {
		mode.Store(m)
		res, err := c.ScrapeFilename(context.Background(), "Midnight Rooftop.mp4")
		if err != nil {
			t.Fatalf("mode %d ScrapeFilename error: %v", m, err)
		}
		if res.Conflict || res.Movie.ID != "sc-midnight" || res.Movie.Title != "Midnight Rooftop" {
			t.Fatalf("mode %d expected clean Midnight Rooftop winner, got conflict=%v reason=%q movie=%+v", m, res.Conflict, res.ConflictReason, res.Movie)
		}
		if len(res.Candidates) != 2 || res.Candidates[0].ID != "sc-midnight" {
			t.Fatalf("mode %d unexpected candidate ranking: %+v", m, res.Candidates)
		}
	}

	// 2. Unrelated candidate only -> Conflict=true with clear ConflictReason.
	mode.Store(2)
	res, err := c.ScrapeFilename(context.Background(), "Midnight Rooftop.mp4")
	if err != nil {
		t.Fatalf("unrelated ScrapeFilename error: %v", err)
	}
	if !res.Conflict || res.ConflictReason == "" {
		t.Fatalf("expected Conflict=true for unrelated candidate, got %+v", res)
	}

	// 3. Part 1 query vs only Part 10 candidate -> Conflict=true (no substring auto-match).
	mode.Store(3)
	res, err = c.ScrapeFilename(context.Background(), "Western Film Part 1.mp4")
	if err != nil {
		t.Fatalf("part mismatch ScrapeFilename error: %v", err)
	}
	if !res.Conflict || res.ConflictReason == "" {
		t.Fatalf("expected Conflict=true for Part 1 vs Part 10, got %+v", res)
	}

	// 4. Part 1 wins cleanly when both Part 10 and Part 1 are returned.
	mode.Store(4)
	res, err = c.ScrapeFilename(context.Background(), "Western Film Part 1.mp4")
	if err != nil {
		t.Fatalf("part match ScrapeFilename error: %v", err)
	}
	if res.Conflict || res.Movie.ID != "sc-w1" {
		t.Fatalf("expected sc-w1 winner, got conflict=%v reason=%q movie=%+v", res.Conflict, res.ConflictReason, res.Movie)
	}

	// 5. Ambiguous plausible candidates -> Conflict=true.
	mode.Store(5)
	res, err = c.ScrapeFilename(context.Background(), "Midnight Rooftop.mp4")
	if err != nil {
		t.Fatalf("ambiguous ScrapeFilename error: %v", err)
	}
	if !res.Conflict || res.ConflictReason == "" {
		t.Fatalf("expected Conflict=true for ambiguous candidates, got %+v", res)
	}
}

func TestNewClientWithDoerRoutesRequests(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/scenes":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "d1", "title": "Doer Scene"}}})
		case "/scenes/d1":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "d1", "title": "Doer Scene"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	doer := &recordingDoer{base: srv.Client().Transport}
	c := NewClientWithDoer(srv.URL, "k", 5*time.Second, doer)
	res, err := c.ScrapeFilename(context.Background(), "Doer Scene.mp4")
	if err != nil || res.Conflict || res.Movie.ID != "d1" {
		t.Fatalf("ScrapeFilename with custom doer failed: err=%v res=%+v", err, res)
	}
	if doer.calls.Load() != 2 {
		t.Fatalf("custom doer calls = %d, want 2 (search + detail)", doer.calls.Load())
	}
}

func TestCloudMetadataExtendedIPsAndNonStandardIPv4(t *testing.T) {
	for _, badBase := range []string{
		"http://100.100.100.200",
		"http://[fd00:ec2::254]",
		"http://2852039166",
		"http://0251.0376.0251.0376",
		"http://0xa9fea9fe",
		"http://1684301000",
		"http://0x646464c8",
	} {
		c := NewClient(badBase, "k", 2*time.Second)
		if res, err := c.TestConnection(context.Background()); err == nil || (res != nil && res.OK) {
			t.Fatalf("tpdb.TestConnection(%q) must block cloud metadata host, got res=%+v err=%v", badBase, res, err)
		}
		if IsAllowedImageURL(badBase+"/a.jpg", badBase) {
			t.Fatalf("IsAllowedImageURL(%q) must block cloud metadata host", badBase)
		}
	}
	for _, okHost := range []string{"127.0.0.1", "192.168.1.20", "10.0.0.5"} {
		if isCloudMetadataHost(okHost) {
			t.Fatalf("legitimate LAN host %q must not be blocked", okHost)
		}
	}
	origLookup := lookupNetIP
	t.Cleanup(func() { lookupNetIP = origLookup })
	for _, badIP := range []string{"100.100.100.200", "fd00:ec2::254"} {
		ip := netip.MustParseAddr(badIP)
		lookupNetIP = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{ip}, nil
		}
		if _, err := dialSafeAPIContext(context.Background(), "tcp", "tpdb-rebind.invalid:80"); err == nil {
			t.Fatalf("dialSafeAPIContext must block DNS resolving to %s", badIP)
		}
	}
}

func TestTPDBAPITransportDisablesEnvProxy(t *testing.T) {
	if tpdbAPITransport.Proxy != nil {
		t.Fatal("tpdbAPITransport.Proxy must be nil to prevent HTTP_PROXY env bypass")
	}
	if tpdbImageTransport.Proxy != nil {
		t.Fatal("tpdbImageTransport.Proxy must be nil to prevent HTTP_PROXY env bypass")
	}
}

func TestTPDBPerformerGenderFilter(t *testing.T) {
	payload := `{
		"data": {
			"id": "scene-gender-1",
			"title": "Gender Filter Scene",
			"slug": "site-gender-filter",
			"date": "2024-07-01",
			"performers": [
				{"name": "Jane Female", "gender": "Female"},
				{"name": "Top Male", "gender": "Male"},
				{"name": "Extras Male", "extras": {"gender": "M"}},
				{"name": "Parent Male", "parent": {"name": "Parent Male", "gender": "man"}},
				{"name": "Parent Extras Trans Male", "parent": {"extras": {"gender": "Transgender Male"}}},
				{"name": "Short Trans Male", "extras": {"gender": "trans male"}},
				{"name": "Trans Female", "extras": {"gender": "Transgender Female"}},
				{"name": "No Gender Legacy", "extras": []},
				{"name": "Parent Empty Array", "parent": []},
				{"name": "貞松大輔"}
			]
		}
	}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "key", 5*time.Second)
	info, err := c.GetScene(context.Background(), "scene-gender-1")
	if err != nil {
		t.Fatalf("GetScene failed: %v", err)
	}
	want := []string{"Jane Female", "Trans Female", "No Gender Legacy", "Parent Empty Array"}
	if !slices.Equal(info.Actors, want) {
		t.Fatalf("Actors = %v, want %v", info.Actors, want)
	}
}
