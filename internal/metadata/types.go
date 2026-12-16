// Package metadata defines the shared KuraKeep 2.0 movie metadata model and
// the number normalization / matching helpers used by the scraper engine.
// It replaces the types formerly defined in internal/metatube and is
// intentionally free of any dependency on internal/config or internal/db.
package metadata

import (
	"errors"
	"slices"
	"strings"
)

// ErrNotFound is returned when no matching movie could be found.
var ErrNotFound = errors.New("metadata: movie not found")

// NumberIdentity describes a parsed work number and all of its query variants.
type NumberIdentity struct {
	Original      string   `json:"original"`
	Canonical     string   `json:"canonical"`
	QueryAliases  []string `json:"query_aliases"`
	ProductID     string   `json:"product_id,omitempty"`
	Part          int      `json:"part,omitempty"`
	HasChineseSub bool     `json:"has_chinese_sub,omitempty"`
	IsUncensored  bool     `json:"is_uncensored,omitempty"`
	ResolutionTag string   `json:"resolution_tag,omitempty"`
	// Confidence is "high", "medium" or "" (no number found) when produced by ParseIdentity.
	Confidence string `json:"confidence,omitempty"`
}

// FieldCandidate is one provider-supplied value for a merged field.
type FieldCandidate struct {
	Provider string  `json:"provider"`
	Value    string  `json:"value"`
	Score    float64 `json:"score,omitempty"`
	Reason   string  `json:"reason,omitempty"`
}

// FieldTrace documents where the final value of a field came from.
type FieldTrace struct {
	Field           string           `json:"field"`
	Provider        string           `json:"provider"`
	SourceURL       string           `json:"source_url,omitempty"`
	OriginalValue   string           `json:"original_value,omitempty"`
	TranslatedValue string           `json:"translated_value,omitempty"`
	Locked          bool             `json:"locked,omitempty"`
	Reason          string           `json:"reason,omitempty"`
	Candidates      []FieldCandidate `json:"candidates,omitempty"`
}

// ImageAsset describes a candidate image (poster, thumb, fanart, ...).
type ImageAsset struct {
	URL      string `json:"url"`
	Provider string `json:"provider,omitempty"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	Kind     string `json:"kind,omitempty"` // poster | thumb | cover | fanart | sample
	IsHD     bool   `json:"is_hd,omitempty"`
}

// ProviderTrace records the outcome of one provider query.
type ProviderTrace struct {
	Provider       string `json:"provider"`
	Query          string `json:"query"`
	OK             bool   `json:"ok"`
	LatencyMs      int64  `json:"latency_ms"`
	CandidateCount int    `json:"candidate_count"`
	Error          string `json:"error,omitempty"`
}

// Movie is the full scraped metadata record. The first block of JSON tags is
// compatible with the legacy metatube.MovieInfo payload.
type Movie struct {
	ID          string   `json:"id"`
	Number      string   `json:"number"`
	Title       string   `json:"title"`
	Summary     string   `json:"summary"`
	Provider    string   `json:"provider"`
	Homepage    string   `json:"homepage"`
	Director    string   `json:"director"`
	Actors      []string `json:"actors"`
	ThumbURL    string   `json:"thumb_url"`
	BigThumbURL string   `json:"big_thumb_url"`
	CoverURL    string   `json:"cover_url"`
	BigCoverURL string   `json:"big_cover_url"`
	Maker       string   `json:"maker"`
	Label       string   `json:"label"`
	Series      string   `json:"series"`
	Genres      []string `json:"genres"`
	Score       float64  `json:"score"`
	Votes       int      `json:"votes,omitempty"`
	Runtime     int      `json:"runtime"`
	ReleaseDate string   `json:"release_date"`

	// KuraKeep 2.0 extensions.
	OriginalNumber    string            `json:"original_number,omitempty"`
	OriginalTitle     string            `json:"original_title,omitempty"`
	TranslatedTitle   string            `json:"translated_title,omitempty"`
	OriginalSummary   string            `json:"original_summary,omitempty"`
	TranslatedSummary string            `json:"translated_summary,omitempty"`
	Tags              []string          `json:"tags,omitempty"`
	PosterURL         string            `json:"poster_url,omitempty"`
	HDPosterURL       string            `json:"hd_poster_url,omitempty"`
	ExtraFanart       []string          `json:"extra_fanart,omitempty"`
	TrailerURL        string            `json:"trailer_url,omitempty"`
	SourceIDs         map[string]string `json:"source_ids,omitempty"`
	FieldTraces       []FieldTrace      `json:"field_traces,omitempty"`
	LockedFields      []string          `json:"locked_fields,omitempty"`
	Warnings          []string          `json:"warnings,omitempty"`
}

// SearchCandidate is one search hit returned by a provider.
type SearchCandidate struct {
	ID          string   `json:"id"`
	Number      string   `json:"number"`
	Title       string   `json:"title"`
	Provider    string   `json:"provider"`
	Homepage    string   `json:"homepage"`
	ThumbURL    string   `json:"thumb_url"`
	CoverURL    string   `json:"cover_url"`
	Score       float64  `json:"score"`
	Votes       int      `json:"votes,omitempty"`
	Actors      []string `json:"actors"`
	ReleaseDate string   `json:"release_date"`
	PosterURL          string   `json:"poster_url,omitempty"`
	Confidence         float64  `json:"confidence,omitempty"`
	FingerprintMatched bool     `json:"fingerprint_matched,omitempty"`
}

// ScrapeResult holds the selected Movie plus ranked candidates and diagnostics.
type ScrapeResult struct {
	Movie          Movie             `json:"movie"`
	Candidates     []SearchCandidate `json:"candidates"`
	Warnings       []string          `json:"warnings,omitempty"`
	Traces         []ProviderTrace   `json:"traces,omitempty"`
	Conflict       bool              `json:"conflict"`
	ConflictReason string            `json:"conflict_reason,omitempty"`
	// Identity is the parsed number identity the scrape was run for (flags such as part / Chinese subtitle).
	Identity NumberIdentity `json:"identity"`
}

// ToCandidate converts a movie into a search candidate (used for fallback / dedup).
func (m Movie) ToCandidate() SearchCandidate {
	return SearchCandidate{
		ID:          m.ID,
		Number:      m.Number,
		Title:       m.Title,
		Provider:    m.Provider,
		Homepage:    m.Homepage,
		ThumbURL:    m.ThumbURL,
		CoverURL:    m.CoverURL,
		Score:       m.Score,
		Actors:      slices.Clone(m.Actors),
		ReleaseDate: m.ReleaseDate,
		PosterURL:   m.PosterURL,
	}
}

// ToMovie converts a search candidate into a minimal Movie (fallback when detail fetch fails).
func (c SearchCandidate) ToMovie() Movie {
	actors := slices.Clone(c.Actors)
	if actors == nil {
		actors = []string{}
	}
	cover := firstNonEmpty(c.CoverURL, c.ThumbURL)
	thumb := firstNonEmpty(c.ThumbURL, c.CoverURL)
	return Movie{
		ID:          strings.TrimSpace(c.ID),
		Number:      strings.TrimSpace(c.Number),
		Title:       strings.TrimSpace(c.Title),
		Provider:    strings.TrimSpace(c.Provider),
		Homepage:    strings.TrimSpace(c.Homepage),
		Actors:      actors,
		ThumbURL:    thumb,
		CoverURL:    cover,
		PosterURL:   c.PosterURL,
		Genres:      []string{},
		Score:       c.Score,
		ReleaseDate: strings.TrimSpace(c.ReleaseDate),
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
