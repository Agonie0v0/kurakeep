package scraper

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
)

// Search previews may differ from the actual fields returned by GetMovie.
type previewSource struct {
	*richFakeProvider
	preview metadata.SearchCandidate
}

func (s *previewSource) Search(context.Context, providers.Query) ([]metadata.SearchCandidate, error) {
	return []metadata.SearchCandidate{s.preview}, nil
}

func TestDetailRecheckedAgainstEpisodeAndPart(t *testing.T) {
	for _, tc := range []struct{ query, preview, detail string }{
		{"Western Film Part 1", "Western Film Part 1", "Western Film Part 10"},
		{"Western Film Episode 1 Part 2", "Western Film Episode 2 Part 1", "Western Film Episode 2 Part 1"},
		{"Western Film Episode 1 Part 2", "Western Film Episode 1 Part 2", "Western Film Episode 2 Part 1"},
	} {
		provider := &previewSource{richFakeProvider: &richFakeProvider{name: "STASHDB", movie: metadata.Movie{ID: "work", Title: tc.detail}}, preview: metadata.SearchCandidate{ID: "work", Title: tc.preview}}
		eng := newEngine(t, Config{ProviderPriority: []string{"STASHDB"}}, provider)
		result, err := eng.ScrapeFilename(context.Background(), tc.query+".mp4", nil)
		if err != nil || !result.Conflict || result.ConflictReason == "" {
			t.Fatalf("%+v: err=%v result=%+v", tc, err, result)
		}
	}
}

func TestCoverPriorityUsesDetailsAcrossGraceWindows(t *testing.T) {
	for _, grace := range []time.Duration{25 * time.Millisecond, 200 * time.Millisecond} {
		movie := metadata.Movie{ID: "ssis00001", Number: "SSIS-001", Title: "A movie", ReleaseDate: "2024-01-01"}
		preview := movie.ToCandidate()
		preview.CoverURL = "https://fanza.invalid/preview.jpg"
		fanza := &previewSource{richFakeProvider: &richFakeProvider{name: "FANZA", movie: movie}, preview: preview}
		javdb := &richFakeProvider{name: "JAVDB", movie: movie}
		javdb.movie.CoverURL = "https://javdb.invalid/cover.jpg"
		avbase := &richFakeProvider{name: "AVBASE", movie: movie, delay: 80 * time.Millisecond}
		avbase.movie.CoverURL = "https://avbase.invalid/cover.jpg"
		eng := newEngine(t, Config{ProviderPriority: []string{"FANZA", "JAVDB", "AVBASE"}, FieldPriorities: map[string][]string{"cover": {"FANZA", "AVBASE"}}, FastWinGrace: grace}, fanza, javdb, avbase)
		result, err := eng.ScrapeByNumber(context.Background(), movie.Number, nil)
		if err != nil || result.Conflict || result.Movie.CoverURL != avbase.movie.CoverURL {
			t.Fatalf("grace=%v err=%v result=%+v", grace, err, result)
		}
	}
}

type fingerprintSource struct{ searches atomic.Int32 }

func (s *fingerprintSource) Name() string { return "STASHDB" }
func (s *fingerprintSource) Search(_ context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
	s.searches.Add(1)
	id := fmt.Sprintf("os=%s,ph=%s", q.Oshash, q.Phash)
	return []metadata.SearchCandidate{{ID: id, Title: id, FingerprintMatched: true}}, nil
}
func (s *fingerprintSource) GetMovie(_ context.Context, id string) (*metadata.Movie, error) {
	return &metadata.Movie{ID: id, Title: id}, nil
}
func TestFingerprintCacheIncludesBothTypeAndValue(t *testing.T) {
	p := &fingerprintSource{}
	eng := newEngine(t, Config{ProviderPriority: []string{"STASHDB"}, Cache: &MemoryCache{}, CacheTTL: time.Hour}, p)
	for _, q := range []ScrapeOptions{{Oshash: "a"}, {Oshash: "b"}, {Phash: "b"}, {Oshash: "a", Phash: "b"}, {Oshash: "a"}} {
		res, err := eng.ScrapeFilename(context.Background(), "0001.mp4", &q)
		want := fmt.Sprintf("os=%s,ph=%s", q.Oshash, q.Phash)
		if err != nil || res.Conflict || res.Movie.ID != want {
			t.Fatalf("want %q got %+v err=%v", want, res, err)
		}
	}
	if p.searches.Load() != 4 {
		t.Fatalf("unexpected number of provider calls: %d", p.searches.Load())
	}
}
