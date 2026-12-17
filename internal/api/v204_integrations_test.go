package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
)

func TestV204FanzaVotesImagesAndTimeouts(t *testing.T) {
	for _, tc := range []struct {
		name              string
		omitImages        bool
		reviewCount       any
		wantVotes         float64
		translateEnabled  bool
		translateDelay    time.Duration
		metadataDelay     time.Duration
		wantStatus        int
		wantPosterNil     bool
		wantCoverNil      bool
		wantTitle         string
		wantTranslateWarn bool
	}{
		{
			name:          "cover and thumb without independent poster returns null poster and numeric votes",
			reviewCount:   42,
			wantVotes:     42,
			wantStatus:    http.StatusOK,
			wantPosterNil: true,
			wantCoverNil:  false,
			wantTitle:     "Movie A",
		},
		{
			name:          "omitted imageURL returns null images without guessed pl/ps and parses string votes",
			omitImages:    true,
			reviewCount:   "128",
			wantVotes:     128,
			wantStatus:    http.StatusOK,
			wantPosterNil: true,
			wantCoverNil:  true,
			wantTitle:     "Movie A",
		},
		{
			name:              "translation timeout degrades gracefully to HTTP 200 with original title and warning",
			reviewCount:       42,
			wantVotes:         42,
			translateEnabled:  true,
			translateDelay:    1500 * time.Millisecond,
			wantStatus:        http.StatusOK,
			wantPosterNil:     true,
			wantCoverNil:      false,
			wantTitle:         "Movie A",
			wantTranslateWarn: true,
		},
		{
			name:          "metadata fetch timeout still returns HTTP 504",
			reviewCount:   42,
			metadataDelay: 1500 * time.Millisecond,
			wantStatus:    http.StatusGatewayTimeout,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var translateCalls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/translate") {
					translateCalls.Add(1)
					select {
					case <-r.Context().Done():
						return
					case <-time.After(tc.translateDelay):
						_ = json.NewEncoder(w).Encode(map[string]any{"data": "翻译标题"})
						return
					}
				}
				if r.URL.Path != "/affiliate/v3/ItemList" {
					http.NotFound(w, r)
					return
				}
				if tc.metadataDelay > 0 {
					select {
					case <-r.Context().Done():
						return
					case <-time.After(tc.metadataDelay):
					}
				}
				item := map[string]any{
					"content_id": "ssis00001",
					"title":      "SSIS-001 Movie A",
					"date":       "2024-01-02",
					"review":     map[string]any{"average": 4.5, "count": tc.reviewCount},
				}
				if !tc.omitImages {
					item["imageURL"] = map[string]string{
						"large": "https://img.example/cover.jpg",
						"small": "https://img.example/thumb.jpg",
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"result": map[string]any{"status": 200, "items": []any{item}},
				})
			}))
			defer upstream.Close()

			database, err := db.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()

			cfg := config.DefaultConfig()
			cfg.OpenAPI.Enabled = true
			cfg.Scraper.Enabled = true
			cfg.Scraper.ProviderPriority = []string{"FANZA"}
			for k, p := range cfg.Scraper.Providers {
				p.Enabled = k == "FANZA"
				cfg.Scraper.Providers[k] = p
			}
			p := cfg.Scraper.Providers["FANZA"]
			p.Enabled = true
			p.BaseURL = upstream.URL
			p.APIKey = "test"
			p.Token = "test"
			p.Extra = map[string]string{"api_base": upstream.URL}
			cfg.Scraper.Providers["FANZA"] = p

			if tc.translateEnabled || tc.metadataDelay > 0 {
				cfg.Scraper.TimeoutSec = 1
			}
			cfg.Translator.Enabled = tc.translateEnabled
			cfg.Translator.Provider = config.TranslatorDeepLX
			cfg.Translator.TranslateTitle = true
			cfg.Translator.BaseURL = upstream.URL + "/translate"
			cfg.Translator.TimeoutSec = 5

			if err := database.SaveConfig(t.Context(), cfg); err != nil {
				t.Fatal(err)
			}
			eng := engine.New(database, engine.NewHub())
			srv, err := NewServer(database, eng, WithInitialPassword("v204-test-pass"))
			if err != nil {
				t.Fatal(err)
			}
			ts := httptest.NewServer(srv)
			defer ts.Close()

			key, err := database.CreateAPIKey(t.Context(), "v204-metadata", []string{"metadata"}, nil, 80, 0)
			if err != nil {
				t.Fatal(err)
			}

			resp, raw := doAPIKeyRequest(
				t, ts.Client(), ts.URL+"/api/integrations/metadata/scrape",
				http.MethodPost, key.PlaintextToken, true,
				map[string]any{"number": "SSIS-001", "translate": tc.translateEnabled},
			)
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("HTTP status=%d want %d body=%s", resp.StatusCode, tc.wantStatus, raw)
			}
			body := decodeMap(t, raw)
			if tc.wantStatus != http.StatusOK {
				if body["code"] != "timeout" {
					t.Fatalf("expected code=timeout, got %s", raw)
				}
				return
			}

			meta := body["metadata"].(map[string]any)
			images := body["images"].(map[string]any)
			warnings, _ := body["warnings"].([]any)

			if meta["title"] != tc.wantTitle {
				t.Fatalf("title=%v want %q", meta["title"], tc.wantTitle)
			}
			if meta["votes"] != tc.wantVotes {
				t.Fatalf("votes=%v want %v", meta["votes"], tc.wantVotes)
			}
			if (images["poster"] == nil) != tc.wantPosterNil {
				t.Fatalf("images.poster=%v wantNil=%v", images["poster"], tc.wantPosterNil)
			}
			if (images["cover"] == nil) != tc.wantCoverNil {
				t.Fatalf("images.cover=%v wantNil=%v", images["cover"], tc.wantCoverNil)
			}
			if tc.wantTranslateWarn && (translateCalls.Load() == 0 || len(warnings) == 0) {
				t.Fatalf("expected translation attempt and warning, calls=%d warnings=%v", translateCalls.Load(), warnings)
			}
		})
	}
}
