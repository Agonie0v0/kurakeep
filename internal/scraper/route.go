package scraper

import (
	"path/filepath"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

// providerApplies reports whether a provider is worth querying for a number of the given kind
// ("fc2","heyzo","datecode","tokyohot","amateur","standard" or "" for free text).
// It uses provider-specific routing so studio-specific sources never see
// numbers that cannot exist there, which avoids wasted slow queries and false positives.
func providerApplies(name, kind string, fingerprints bool) bool {
	switch strings.ToUpper(name) {
	case "LOCAL_NFO":
		return true
	case "FC2":
		return kind == "fc2"
	case "HEYZO":
		return kind == "heyzo"
	case "1PONDO", "CARIBBEANCOM", "10MUSUME", "PACOPACOMAMA":
		return kind == "datecode"
	case "UNCENSORED":
		return kind == "datecode" || kind == "heyzo" || kind == "tokyohot"
	case "TPDB":
		return kind == ""
	case "STASHDB":
		return kind == "" || fingerprints
	case "FANZA", "MGS", "AVBASE":
		return kind == "standard" || kind == "amateur"
	case "JAVBUS", "JAVDB":
		return kind == "standard" || kind == "amateur" || kind == "fc2" || kind == "heyzo" || kind == "datecode"
	}
	return true // custom plugins and injected providers decide for themselves
}

func hasLocalNFORoots(s ProviderSettings) bool {
	for _, r := range filepath.SplitList(strings.TrimSpace(s.Extra["roots"])) {
		if strings.TrimSpace(r) != "" {
			return true
		}
	}
	return false
}

func (e *Engine) isProviderEnabled(up string) bool {
	if s, ok := e.cfg.settings(up); ok {
		return s.Enabled
	}
	for _, pc := range e.cfg.CustomPlugins {
		if strings.EqualFold(pc.ID, up) {
			return pc.Enabled
		}
	}
	return true
}

// selectProviders returns the ordered, de-duplicated, enabled, applicable provider list.
func (e *Engine) selectProviders(kind string, opts *ScrapeOptions, fingerprints bool) []string {
	var base []string
	explicit := opts != nil && len(opts.Providers) > 0
	if explicit {
		base = opts.Providers
	} else {
		base = append(base, e.cfg.ProviderPriority...)
		for _, p := range e.cfg.CustomPlugins {
			if p.Enabled {
				base = append(base, p.ID)
			}
		}
		e.mu.Lock()
		for n := range e.injected {
			base = append(base, n)
		}
		e.mu.Unlock()
	}
	seen := map[string]bool{}
	var out []string
	for _, n := range base {
		up := strings.ToUpper(strings.TrimSpace(n))
		if up == "" || seen[up] {
			continue
		}
		seen[up] = true
		if up == "LOCAL_NFO" && opts != nil && opts.OnlineOnly {
			continue
		}
		if !e.isProviderEnabled(up) {
			continue
		}
		if !providerApplies(up, kind, fingerprints) && !(explicit && opts.Force) {
			continue
		}
		if up == "LOCAL_NFO" && !(explicit && opts != nil && opts.Force) {
			dir := ""
			if opts != nil {
				dir = strings.TrimSpace(opts.Dir)
			}
			s, _ := e.cfg.settings(up)
			if dir == "" && !hasLocalNFORoots(s) {
				continue
			}
		}
		out = append(out, up)
	}
	return out
}

func tierOf(c metadata.SearchCandidate, id metadata.NumberIdentity) int {
	return metadata.BestTier(c.Number, id)
}

func confidenceFor(tier int, structured bool) float64 {
	if !structured {
		return 0.5
	}
	switch tier {
	case 3:
		return 0.95
	case 2:
		return 0.85
	case 1:
		return 0.35
	}
	return 0.1
}
