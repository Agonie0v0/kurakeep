// Package merger verifies that several provider results describe the same work and
// merges them into one metadata.Movie with full per-field provenance.
package merger

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

// Translator is the subset of translator.Translator used by the merger.
type Translator interface {
	Enabled() bool
	TranslateTitle(ctx context.Context, text string, actors []string) (string, error)
	TranslateSummary(ctx context.Context, text string, actors []string) (string, error)
}

// Config controls merging behaviour.
type Config struct {
	// ProviderPriority is the default provider order (upper-case names) used when a field has no explicit order.
	ProviderPriority []string
	// FieldPriorities maps a field (or field group: cover/poster/thumb/tags) to an ordered provider list.
	FieldPriorities map[string][]string
	// ActorAliasMap maps an alias to the canonical actor name.
	ActorAliasMap map[string]string
	// ActorBlacklist removes matching actor names (normalized case/width/space/punctuation match).
	ActorBlacklist []string
	// ActressChecker is an optional local actress whitelist checker (no network I/O) used to
	// cross-filter genderless sources (AVBASE / MGS / LOCAL_NFO).
	ActressChecker func(name string) bool
	// TagAliasMap maps a tag alias to its canonical tag.
	TagAliasMap map[string]string
	// TagBlacklist removes tags / genres (case-insensitive exact match).
	TagBlacklist []string
	// LockedFields are never overwritten when Input.Existing holds a value.
	LockedFields []string
	// Translator is optional; nil disables translation.
	Translator Translator
	// MaxExtraFanart caps the merged extra_fanart list (default 20).
	MaxExtraFanart int
	// MaxDateSkewDays is the largest tolerated release-date difference between sources (default 400).
	MaxDateSkewDays int
	// MinTitleSimilarity is the bigram similarity below which two same-script titles conflict (default 0.12).
	MinTitleSimilarity float64
	// TranslateTimeout bounds each translation call (default 8s).
	TranslateTimeout time.Duration
}

// Source is one provider's detail result.
type Source struct {
	Provider string
	Movie    metadata.Movie
}

// Input is the merge request.
type Input struct {
	Identity metadata.NumberIdentity
	Sources  []Source
	Existing *metadata.Movie // optional: previously saved metadata (for locked fields)
}

// Result is the merge outcome.
type Result struct {
	Movie          metadata.Movie
	Conflict       bool
	ConflictReason string
	Warnings       []string
	Used           []string // providers that contributed
	Dropped        []string // providers dropped by identity verification
}

// Merge verifies and merges sources. On a conflict it does NOT blend: Movie is the best single source
// (highest priority) with Conflict=true so that callers can route it to manual review.
func Merge(ctx context.Context, cfg Config, in Input) Result {
	cfg = withDefaults(cfg)
	var res Result
	sources := slices.Clone(in.Sources)
	if len(sources) == 0 {
		res.Conflict = true
		res.ConflictReason = "no sources to merge"
		return res
	}

	// 1. number verification
	structured := in.Identity.Canonical != ""
	if structured {
		kept := sources[:0:0]
		for _, s := range sources {
			if tier := metadata.BestTier(s.Movie.Number, in.Identity); tier >= 2 {
				kept = append(kept, s)
			} else {
				res.Dropped = append(res.Dropped, s.Provider)
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s: number %q does not match %s (tier %d), dropped", s.Provider, s.Movie.Number, in.Identity.Canonical, tier))
			}
		}
		sources = kept
		if len(sources) == 0 {
			res.Conflict = true
			res.ConflictReason = fmt.Sprintf("no provider result matches number %s", in.Identity.Canonical)
			return res
		}
	}
	sortByPriority(sources, cfg.ProviderPriority)

	// 2. cross-source consistency
	if reason := crossCheck(cfg, sources, &res.Warnings); reason != "" {
		res.Conflict = true
		res.ConflictReason = reason
		best := sources[0]
		res.Movie = best.Movie
		res.Movie.Provider = best.Provider
		res.Used = []string{best.Provider}
		res.Warnings = append(res.Warnings, "sources conflict; returned top-priority source unmerged")
		return res
	}

	// 3. merge fields
	m := newMerge(ctx, cfg, in, sources)
	m.run(ctx)
	res.Movie = m.out
	res.Warnings = append(res.Warnings, m.warnings...)
	res.Used = m.used
	return res
}

func withDefaults(cfg Config) Config {
	if cfg.MaxExtraFanart <= 0 {
		cfg.MaxExtraFanart = 20
	}
	if cfg.MaxDateSkewDays <= 0 {
		cfg.MaxDateSkewDays = 400
	}
	if cfg.MinTitleSimilarity <= 0 {
		cfg.MinTitleSimilarity = 0.12
	}
	if cfg.TranslateTimeout <= 0 {
		cfg.TranslateTimeout = 8 * time.Second
	}
	return cfg
}

func rankOf(list []string, provider string) int {
	p := strings.ToUpper(strings.TrimSpace(provider))
	for i, n := range list {
		if strings.ToUpper(strings.TrimSpace(n)) == p {
			return i
		}
	}
	return len(list) + 1000
}

func sortByPriority(src []Source, priority []string) {
	sort.SliceStable(src, func(i, j int) bool {
		return rankOf(priority, src[i].Provider) < rankOf(priority, src[j].Provider)
	})
}

// ---- consistency checks -------------------------------------------------------------

func crossCheck(cfg Config, src []Source, warnings *[]string) string {
	for i := 0; i < len(src); i++ {
		for j := i + 1; j < len(src); j++ {
			a, b := src[i], src[j]
			if da, db := parseDate(a.Movie.ReleaseDate), parseDate(b.Movie.ReleaseDate); !da.IsZero() && !db.IsZero() {
				diff := int(math.Abs(da.Sub(db).Hours() / 24))
				if diff > cfg.MaxDateSkewDays {
					return fmt.Sprintf("release date mismatch: %s=%s vs %s=%s", a.Provider, a.Movie.ReleaseDate, b.Provider, b.Movie.ReleaseDate)
				}
				if diff > 45 {
					*warnings = append(*warnings, fmt.Sprintf("release date differs by %d days between %s and %s", diff, a.Provider, b.Provider))
				}
			}
			ta, tb := normTitle(a.Movie.Number, a.Movie.Title), normTitle(b.Movie.Number, b.Movie.Title)
			if len([]rune(ta)) >= 6 && len([]rune(tb)) >= 6 && scriptClass(ta) == scriptClass(tb) {
				if sim := Similarity(ta, tb); sim < cfg.MinTitleSimilarity {
					return fmt.Sprintf("title mismatch (similarity %.2f): %s=%q vs %s=%q", sim, a.Provider, a.Movie.Title, b.Provider, b.Movie.Title)
				}
			}
			if len(a.Movie.Actors) > 0 && len(b.Movie.Actors) > 0 && !actorsOverlap(cfg, a.Movie.Actors, b.Movie.Actors) {
				*warnings = append(*warnings, fmt.Sprintf("actors differ between %s and %s", a.Provider, b.Provider))
			}
		}
	}
	return ""
}

func parseDate(s string) time.Time {
	s = strings.TrimSpace(s)
	if len(s) >= 10 {
		if t, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return t
		}
	}
	if len(s) >= 4 {
		if t, err := time.Parse("2006", s[:4]); err == nil {
			return t
		}
	}
	return time.Time{}
}

func actorsOverlap(cfg Config, a, b []string) bool {
	set := map[string]struct{}{}
	for _, n := range a {
		set[strings.ToLower(applyAlias(cfg.ActorAliasMap, n))] = struct{}{}
	}
	for _, n := range b {
		if _, ok := set[strings.ToLower(applyAlias(cfg.ActorAliasMap, n))]; ok {
			return true
		}
	}
	return false
}

// normTitle lowercases and strips the number, punctuation and whitespace.
func normTitle(number, title string) string {
	t := strings.TrimSpace(title)
	if number != "" && len(t) >= len(number) && strings.EqualFold(t[:len(number)], number) {
		t = t[len(number):]
	}
	var b strings.Builder
	for _, r := range strings.ToLower(t) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// scriptClass buckets text into "kana" (has hiragana/katakana), "han" (CJK ideographs only), "latin", "other".
func scriptClass(s string) string {
	han, latin := false, false
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r):
			return "kana"
		case unicode.Is(unicode.Han, r):
			han = true
		case unicode.Is(unicode.Latin, r):
			latin = true
		}
	}
	switch {
	case han:
		return "han"
	case latin:
		return "latin"
	}
	return "other"
}

// Similarity is the Sørensen–Dice coefficient over rune bigrams (0..1).
func Similarity(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 || len(rb) == 0 {
		return 0
	}
	if string(ra) == string(rb) {
		return 1
	}
	bigrams := func(r []rune) map[string]int {
		m := map[string]int{}
		if len(r) == 1 {
			m[string(r)]++
			return m
		}
		for i := 0; i+1 < len(r); i++ {
			m[string(r[i:i+2])]++
		}
		return m
	}
	ma, mb := bigrams(ra), bigrams(rb)
	inter, total := 0, 0
	for k, va := range ma {
		total += va
		if vb, ok := mb[k]; ok {
			inter += min(va, vb)
		}
	}
	for _, vb := range mb {
		total += vb
	}
	if total == 0 {
		return 0
	}
	return 2 * float64(inter) / float64(total)
}

// TitleSimilarity compares two titles after stripping the number and punctuation.
func TitleSimilarity(numberA, titleA, numberB, titleB string) float64 {
	return Similarity(normTitle(numberA, titleA), normTitle(numberB, titleB))
}

func applyAlias(m map[string]string, name string) string {
	n := strings.TrimSpace(name)
	if len(m) == 0 {
		return n
	}
	if v, ok := m[n]; ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	ln := strings.ToLower(n)
	for k, v := range m {
		if strings.ToLower(strings.TrimSpace(k)) == ln && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return n
}
