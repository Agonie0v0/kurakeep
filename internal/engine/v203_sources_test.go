package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestTPDBLiveRateAndManualConflict(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var arrivals []time.Time
	titles := map[string]string{
		"pool":    "Sunny Pool Party",
		"roof":    "Midnight Rooftop Lights",
		"ocean":   "Ocean Breeze Sunset",
		"part":    "Western Film Part 1",
		"episode": "Western Film Episode 2 Part 1",
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		arrivals = append(arrivals, time.Now())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		id := strings.TrimPrefix(r.URL.Path, "/scenes/")
		search := r.URL.Path == "/scenes"
		if search {
			query := r.URL.Query().Get("parse")
			for key, title := range titles {
				if strings.Contains(query, title) {
					id = key
				}
			}
			if strings.Contains(query, "Episode") {
				id = "episode"
			}
		}
		title, ok := titles[id]
		if !ok {
			t.Errorf("unexpected query %s", r.URL)
			http.NotFound(w, r)
			return
		}
		if id == "part" && !search {
			title = "Western Film Part 10"
		}
		scene := map[string]any{"id": id, "title": title, "date": "2024-01-02", "site": map[string]any{"id": 1, "name": "Brazzers"}}
		var data any = scene
		if search {
			data = []any{scene}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer server.Close()
	db := newTestDB(t)
	ms := newMockStorage(config.BackendCD2)
	inbox := ms.ensurePath("/dl")
	ms.ensurePath("/media/western")
	western := presetByID(t, "western")
	western.LibraryDir = "/media/western"
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "token"
	cfg.MixedInbox = "/dl"
	cfg.Categories = append(config.DefaultCategories(), western)
	cfg.Scraper.Enabled = false
	cfg.TPDB = config.TPDBConfig{Enabled: true, BaseURL: server.URL, APIKey: "key", TimeoutSec: 5}
	provider := cfg.Scraper.Providers["TPDB"]
	provider.RateLimitRPS = 5
	cfg.Scraper.Providers["TPDB"] = provider
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.SettleMinutes = 0
	cfg.Engine.DuplicateIntercept = false
	cfg.Replacement.Enabled = false
	if err := db.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1735000000, 0)
	add := func(title string) string {
		return ms.addFile(inbox, "Brazzers - "+title+".mp4", 200<<20, now.Add(-time.Hour).Unix())
	}
	for _, key := range []string{"pool", "roof", "ocean"} {
		add(titles[key])
	}
	eng := New(db, NewHub(), WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }), WithNowFunc(func() time.Time { return now }), WithOpDelayOverride(0, 0))
	run, err := eng.RunOnce(ctx, nil, "manual")
	if err != nil || run.IngestedCount != 3 {
		pending, _ := db.ListReviewItems(ctx, "pending")
		t.Fatalf("initial ingest %+v err=%v reviews=%+v", run, err, pending)
	}
	mu.Lock()
	firstRun := append([]time.Time(nil), arrivals...)
	mu.Unlock()
	if len(firstRun) != 6 || firstRun[5].Sub(firstRun[0]) < 850*time.Millisecond {
		t.Fatalf("5 RPS not shared across jobs: %v", firstRun)
	}

	partID := add(titles["part"])
	episodeID := add("Western Film Episode 1 Part 2")
	run, err = eng.RunOnce(ctx, nil, "manual")
	if err != nil || run.ReviewCount != 2 || run.IngestedCount != 0 || !ms.exists(partID) || !ms.exists(episodeID) {
		t.Fatalf("conflicting entries must remain in inbox: %+v err=%v", run, err)
	}
	reviews, err := db.ListReviewItems(ctx, "pending")
	if err != nil || len(reviews) != 2 {
		t.Fatalf("reviews=%+v err=%v", reviews, err)
	}
	for _, item := range reviews {
		refreshed, err := eng.RescrapeReviewItemWithOptions(ctx, item.ID, "", "western", "", "", "")
		if err != nil {
			t.Fatalf("refresh failed %v", err)
		}
		movie, candidates := unmarshalScrapedPayload(refreshed.ScrapedJSON)
		if refreshed.Reason == "" || len(candidates) == 0 || movie != nil || strings.Contains(refreshed.PreviewTargetDir, "Part 10") {
			t.Fatalf("conflict not preserved: %+v", refreshed)
		}
		if _, err := eng.ApproveReviewItem(ctx, item.ID, false); err == nil || !ms.exists(item.SourceID) {
			t.Fatalf("unresolved conflict approved: %+v", item)
		}
	}
}
