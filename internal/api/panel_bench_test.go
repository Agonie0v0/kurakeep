package api

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
)

// BenchmarkPanelBootstrap measures parallel handler work including JSON encoding.
// Both paths use the same local SQLite library with external probes disabled.
// PostWrite includes one metadata edit so application-level aggregates rebuild.
func BenchmarkPanelBootstrap(b *testing.B) {
	database, err := db.Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer database.Close()
	cfg := config.DefaultConfig()
	cfg.MetaTube.Enabled = false
	if err := database.SaveConfig(b.Context(), cfg); err != nil {
		b.Fatal(err)
	}
	seed, err := sql.Open("sqlite", database.Path())
	if err != nil {
		b.Fatal(err)
	}
	defer seed.Close()
	_, err = seed.Exec(`WITH RECURSIVE seq(i) AS (
		VALUES (1) UNION ALL SELECT i+1 FROM seq WHERE i<10000
	)
	INSERT INTO history(ts, media_type, action, original_name, kept_files, file_size, link_status, emby_status)
	SELECT unixepoch() - i*900, 'cn', 'ingested', '影片-' || i, '["video.mp4"]', 2147483648,
		CASE WHEN i%100 = 0 THEN 'missing' ELSE 'ok' END,
		CASE WHEN i%10 = 0 THEN 'pending' ELSE 'synced' END
	FROM seq`)
	if err != nil {
		b.Fatal(err)
	}
	s := &Server{db: database, engine: engine.New(database, nil)}
	measure := func(b *testing.B, postWrite bool, handlers ...http.HandlerFunc) {
		b.ReportAllocs()
		var bodyBytes int64
		responses := make([]*httptest.ResponseRecorder, len(handlers))
		quality := "4K"
		for b.Loop() {
			if postWrite {
				if err := database.UpdateHistoryQuality(b.Context(), 1, quality, ""); err != nil {
					b.Fatal(err)
				}
				if quality == "4K" {
					quality = "1080p"
				} else {
					quality = "4K"
				}
			}
			var wg sync.WaitGroup
			for i, handler := range handlers {
				wg.Add(1)
				go func() {
					defer wg.Done()
					responses[i] = httptest.NewRecorder()
					handler(responses[i], httptest.NewRequest(http.MethodGet, "/", nil))
				}()
			}
			wg.Wait()
			for _, res := range responses {
				if res.Code != http.StatusOK {
					b.Fatalf("status %d: %s", res.Code, res.Body.String())
				}
				bodyBytes += int64(res.Body.Len())
			}
		}
		b.ReportMetric(float64(bodyBytes)/float64(b.N), "json-bytes/op")
	}
	for _, mode := range []string{"PostWrite", "Repeat"} {
		b.Run(mode+"/lists", func(b *testing.B) {
			measure(b, mode == "PostWrite", s.handleGetStatus, s.handleGetDashboard, s.handleGetConfig, s.handleListReview,
				s.handleListDuplicates, s.handleGetDeadlinks, s.handleGetEmbyStatus, s.handleListLearnCandidates)
		})
		b.Run(mode+"/panel", func(b *testing.B) {
			measure(b, mode == "PostWrite", s.handleGetPanel, s.handleGetPanelConnections)
		})
	}
}
