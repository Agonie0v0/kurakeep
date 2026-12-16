package scraper

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper/merger"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
)

type searchOutcome struct {
	idx    int
	name   string
	cands  []metadata.SearchCandidate
	err    error
	dur    time.Duration
	cached bool
}

func (e *Engine) mergerConfig(names []string, opts ScrapeOptions) merger.Config {
	return merger.Config{
		ProviderPriority: names,
		FieldPriorities:  upperKeys(e.cfg.FieldPriorities),
		ActorAliasMap:    e.cfg.ActorAliasMap,
		TagAliasMap:      e.cfg.TagAliasMap,
		TagBlacklist:     e.cfg.TagBlacklist,
		LockedFields:     opts.LockedFields,
		Translator:       e.cfg.Translator,
	}
}

func upperKeys(m map[string][]string) map[string][]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string][]string, len(m))
	for k, v := range m {
		out[strings.ToLower(k)] = v
	}
	return out
}

func (e *Engine) fieldPriorityProviders() map[string]bool {
	if len(e.cfg.FieldPriorities) == 0 {
		return nil
	}
	out := map[string]bool{}
	for _, list := range e.cfg.FieldPriorities {
		for _, p := range list {
			if up := strings.ToUpper(strings.TrimSpace(p)); up != "" {
				out[up] = true
			}
		}
	}
	return out
}

func searchCandidateSatisfiesField(field string, c metadata.SearchCandidate) bool {
	switch strings.ToLower(strings.TrimSpace(field)) {
	case "title":
		return strings.TrimSpace(c.Title) != ""
	case "actors":
		return len(c.Actors) > 0
	case "release_date":
		return strings.TrimSpace(c.ReleaseDate) != ""
	case "homepage":
		return strings.TrimSpace(c.Homepage) != ""
	case "score":
		return c.Score > 0
	case "cover", "cover_url":
		return strings.TrimSpace(c.CoverURL) != ""
	case "thumb", "thumb_url":
		return strings.TrimSpace(c.ThumbURL) != ""
	case "poster", "poster_url":
		return strings.TrimSpace(c.PosterURL) != ""
	default:
		// Fields not populated on SearchCandidate (summary/plot, genres/tags,
		// original_title, director, maker, label, series, runtime, trailer_url,
		// extra_fanart, hd_poster_url, big_cover_url, big_thumb_url) cannot be
		// verified as non-empty from search hits alone.
		return false
	}
}

func (e *Engine) hasPendingFieldPrioritySource(names []string, done map[int]searchOutcome, valid func([]metadata.SearchCandidate) bool) bool {
	if len(e.cfg.FieldPriorities) == 0 {
		return false
	}
	inNames := make(map[string]int, len(names))
	for i, n := range names {
		inNames[strings.ToUpper(n)] = i
	}
	for field, list := range e.cfg.FieldPriorities {
		for _, prov := range list {
			up := strings.ToUpper(strings.TrimSpace(prov))
			idx, ok := inNames[up]
			if !ok {
				continue
			}
			oc, finished := done[idx]
			if !finished {
				return true
			}
			if oc.err == nil {
				satisfied := false
				for _, c := range oc.cands {
					if valid([]metadata.SearchCandidate{c}) && searchCandidateSatisfiesField(field, c) {
						satisfied = true
						break
					}
				}
				if satisfied {
					break
				}
			}
		}
	}
	return false
}

// searchAll queries providers in parallel. After the first valid hit it waits FastWinGrace for the
// remaining providers (so a dead / geo-blocked source can never stall scraping) and then cancels them,
// unless a provider explicitly needed as a top field-priority source is still running within timeout.
func (e *Engine) searchAll(ctx context.Context, names []string, q providers.Query, cacheKey string, noCache bool, valid func([]metadata.SearchCandidate) bool) []searchOutcome {
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch := make(chan searchOutcome, len(names))
	for i, n := range names {
		go func(i int, n string) {
			start := time.Now()
			st, err := e.state(n)
			if err != nil {
				ch <- searchOutcome{idx: i, name: n, err: err, dur: time.Since(start)}
				return
			}
			c, cached, err := e.callSearch(sctx, st, q, cacheKey, noCache)
			ch <- searchOutcome{idx: i, name: n, cands: c, err: err, dur: time.Since(start), cached: cached}
		}(i, n)
	}
	out := make([]searchOutcome, 0, len(names))
	doneMap := make(map[int]searchOutcome, len(names))
	var graceCh <-chan time.Time
	var timer *time.Timer
	graceExpired := false
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
loop:
	for len(out) < len(names) {
		select {
		case r := <-ch:
			out = append(out, r)
			doneMap[r.idx] = r
			if r.err == nil && valid(r.cands) && timer == nil {
				timer = time.NewTimer(e.cfg.FastWinGrace)
				graceCh = timer.C
			}
			if graceExpired && !e.hasPendingFieldPrioritySource(names, doneMap, valid) {
				break loop
			}
		case <-graceCh:
			graceExpired = true
			graceCh = nil
			if !e.hasPendingFieldPrioritySource(names, doneMap, valid) {
				break loop
			}
		case <-ctx.Done():
			break loop
		}
	}
	cancel()
	for {
		select {
		case r := <-ch:
			out = append(out, r)
		default:
			sort.Slice(out, func(i, j int) bool { return out[i].idx < out[j].idx })
			// providers cut off by fast-win / cancel are reported as skipped
			done := map[int]bool{}
			for _, o := range out {
				done[o.idx] = true
			}
			for i, n := range names {
				if !done[i] {
					out = append(out, searchOutcome{idx: i, name: n, err: errors.New("skipped: cancelled by fast-win")})
				}
			}
			sort.Slice(out, func(i, j int) bool { return out[i].idx < out[j].idx })
			return out
		}
	}
}

type pick struct {
	idx       int
	name      string
	cand      metadata.SearchCandidate
	tier      int
	rel       float64
	ambiguous []metadata.SearchCandidate
}

const (
	minFreeTextRelevance    = 0.25
	strongFreeTextRelevance = 0.75
)

func normFreeText(s string) string {
	s = norm.NFKC.String(s)
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := true
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
		} else if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func uniqueTokens(normStr string) []string {
	if normStr == "" {
		return nil
	}
	fields := strings.Fields(normStr)
	out := make([]string, 0, len(fields))
	seen := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		if _, ok := seen[f]; !ok {
			seen[f] = struct{}{}
			out = append(out, f)
		}
	}
	return out
}

func tokenOverlapStats(queryToks, candToks []string) (cov, jaccard float64, overlap int) {
	if len(queryToks) == 0 || len(candToks) == 0 {
		return 0, 0, 0
	}
	set := make(map[string]struct{}, len(candToks))
	for _, t := range candToks {
		set[t] = struct{}{}
	}
	for _, t := range queryToks {
		if _, ok := set[t]; ok {
			overlap++
		}
	}
	if overlap == 0 {
		return 0, 0, 0
	}
	cov = float64(overlap) / float64(len(queryToks))
	union := len(queryToks) + len(candToks) - overlap
	if union > 0 {
		jaccard = float64(overlap) / float64(union)
	}
	return cov, jaccard, overlap
}

func containsTokenPhrase(haystack, needle string) bool {
	if haystack == "" || needle == "" {
		return false
	}
	if haystack == needle {
		return true
	}
	return strings.Contains(" "+haystack+" ", " "+needle+" ")
}

type numericID struct {
	label string
	num   string
}

var (
	cjkPartRe    = regexp.MustCompile(`第\s*0*(\d+)\s*[部集话話卷巻回期篇]`)
	dateTripleRe = regexp.MustCompile(`(?:^|[^\p{L}\p{N}])(?:19|20)?(\d{2})[-./\s]+(\d{1,2})[-./\s]+(\d{1,2})(?:$|[^\p{L}\p{N}])`)
)

func canonPartLabel(s string) string {
	switch s {
	case "part", "pt":
		return "part"
	case "vol", "volume":
		return "vol"
	case "ep", "episode":
		return "ep"
	default:
		return ""
	}
}

func trimLeadingZeros(s string) string {
	out := strings.TrimLeft(s, "0")
	if out == "" {
		return "0"
	}
	return out
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func extractNumericIDs(raw string) []numericID {
	s := norm.NFKC.String(strings.ToLower(raw))
	var toks []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			toks = append(toks, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		switch {
		case r == '#':
			flush()
			toks = append(toks, "#")
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			cur.WriteRune(r)
		default:
			flush()
		}
	}
	flush()

	var ids []numericID
	for i := 0; i < len(toks); i++ {
		tok := toks[i]
		if tok == "#" {
			if i+1 < len(toks) && isASCIIDigits(toks[i+1]) {
				ids = append(ids, numericID{label: "#", num: trimLeadingZeros(toks[i+1])})
				i++
			}
			continue
		}
		if isASCIIDigits(tok) {
			lbl := ""
			if i > 0 {
				lbl = canonPartLabel(toks[i-1])
			}
			ids = append(ids, numericID{label: lbl, num: trimLeadingZeros(tok)})
			continue
		}
		splitIdx := -1
		for k := 0; k < len(tok); k++ {
			if tok[k] >= '0' && tok[k] <= '9' {
				splitIdx = k
				break
			}
			if tok[k] < 'a' || tok[k] > 'z' {
				splitIdx = -1
				break
			}
		}
		if splitIdx > 0 && isASCIIDigits(tok[splitIdx:]) {
			if lbl := canonPartLabel(tok[:splitIdx]); lbl != "" {
				ids = append(ids, numericID{label: lbl, num: trimLeadingZeros(tok[splitIdx:])})
			}
		}
	}
	for _, m := range cjkPartRe.FindAllStringSubmatch(s, -1) {
		ids = append(ids, numericID{label: "part", num: trimLeadingZeros(m[1])})
	}
	return ids
}

func numericSetsEqual(a, b map[string]struct{}) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

func numericIdentifiersConflict(queryText string, cand metadata.SearchCandidate) bool {
	qIDs := extractNumericIDs(queryText)
	tIDs := extractNumericIDs(cand.Title)
	if len(qIDs) == 0 || len(tIDs) == 0 {
		return false
	}
	qLabeled := map[string]struct{}{}
	tLabeled := map[string]struct{}{}
	qAll := map[string]struct{}{}
	tAll := map[string]struct{}{}
	for _, id := range qIDs {
		qAll[id.num] = struct{}{}
		if id.label != "" {
			qLabeled[id.num] = struct{}{}
		}
	}
	hasFourDigitTitle := false
	for _, id := range tIDs {
		tAll[id.num] = struct{}{}
		if len(id.num) == 4 {
			hasFourDigitTitle = true
		}
		if id.label != "" {
			tLabeled[id.num] = struct{}{}
		}
	}
	if len(qLabeled) > 0 && len(tLabeled) > 0 {
		if !numericSetsEqual(qLabeled, tLabeled) {
			return true
		}
		for n := range tAll {
			if _, ok := qAll[n]; !ok {
				return true
			}
		}
		return false
	}
	if !hasFourDigitTitle {
		qn := normFreeText(queryText)
		if m := dateTripleRe.FindStringSubmatch(qn); m != nil {
			mo, _ := strconv.Atoi(m[2])
			da, _ := strconv.Atoi(m[3])
			if mo >= 1 && mo <= 12 && da >= 1 && da <= 31 {
				dateParts := map[string]struct{}{
					trimLeadingZeros(m[1]): {},
					trimLeadingZeros(m[2]): {},
					trimLeadingZeros(m[3]): {},
				}
				if len(m[1]) == 4 {
					dateParts[trimLeadingZeros(m[1][2:])] = struct{}{}
				}
				filtered := map[string]struct{}{}
				for _, id := range qIDs {
					if id.label != "" {
						filtered[id.num] = struct{}{}
						continue
					}
					if _, isDate := dateParts[id.num]; !isDate {
						filtered[id.num] = struct{}{}
					}
				}
				if len(filtered) > 0 {
					qAll = filtered
				}
			}
		}
	}
	return !numericSetsEqual(qAll, tAll)
}

func hasExplicitPartMarker(raw string) bool {
	for _, id := range extractNumericIDs(raw) {
		if id.label != "" {
			return true
		}
	}
	return false
}

// freeTextRelevance computes normalized [0, 1] relevance between free-text query and candidate.
func freeTextRelevance(queryText string, cand metadata.SearchCandidate) float64 {
	if strings.TrimSpace(queryText) == "" {
		return 1.0
	}
	nq := normFreeText(queryText)
	if nq == "" {
		return 1.0
	}
	nt := normFreeText(cand.Title)
	nn := normFreeText(cand.Number)
	if nt == "" && nn == "" {
		return 0
	}
	numConflict := numericIdentifiersConflict(queryText, cand)
	if nt == nq && !numConflict {
		return 1.0
	}
	if !numConflict && nn != "" && metadata.NormalizeAlnum(queryText) == metadata.NormalizeAlnum(cand.Number) {
		return 0.95
	}

	qToks := uniqueTokens(nq)
	tToks := uniqueTokens(nt)
	tCov, tJac, _ := tokenOverlapStats(qToks, tToks)
	compactQ := strings.ReplaceAll(nq, " ", "")
	compactT := strings.ReplaceAll(nt, " ", "")
	titleSim := merger.Similarity(compactQ, compactT)

	score := 0.0
	switch {
	case nt != "" && containsTokenPhrase(nt, nq):
		ratio := float64(len([]rune(nq))) / float64(max(1, len([]rune(nt))))
		score = 0.70 + 0.25*ratio
	case nt != "" && len([]rune(nt)) >= 3 && containsTokenPhrase(nq, nt):
		score = 0.45 + 0.40*tCov
	default:
		score = 0.55*tCov + 0.30*tJac
		if len(qToks) <= 1 && len(tToks) <= 1 && titleSim > score {
			score = titleSim
		}
	}

	combined := normFreeText(cand.Title + " " + cand.Number + " " + strings.Join(cand.Actors, " "))
	cToks := uniqueTokens(combined)
	cCov, cJac, cOverlap := tokenOverlapStats(qToks, cToks)
	if cOverlap == 0 && titleSim < 0.35 {
		return 0
	}
	if combScore := 0.50*cCov + 0.25*cJac; combScore > score {
		if combScore > 0.78 {
			combScore = 0.78
		}
		score = combScore
	}
	if numConflict {
		if score > 0.45 {
			score = 0.45
		} else if score >= minFreeTextRelevance {
			score = max(minFreeTextRelevance, score*0.75)
		}
	} else if hasExplicitPartMarker(queryText) && len(extractNumericIDs(cand.Title)) == 0 &&
		(nn == "" || metadata.NormalizeAlnum(queryText) != metadata.NormalizeAlnum(cand.Number)) {
		if score > 0.65 {
			score = 0.65
		}
	}
	if score > 1.0 {
		score = 1.0
	}
	return score
}

func isDecisiveFreeTextWinner(topRel, otherRel float64) bool {
	if topRel >= 0.98 && otherRel < 0.95 {
		return true
	}
	return topRel >= strongFreeTextRelevance && (topRel-otherRel) >= 0.20
}

var punctRe = regexp.MustCompile(`[\s\p{P}\p{S}]+`)

func sameWork(a, b metadata.SearchCandidate) bool {
	if a.ID != "" && a.ID == b.ID {
		return true
	}
	sim := merger.TitleSimilarity(a.Number, a.Title, b.Number, b.Title)
	if sim >= 0.6 {
		return true
	}
	return a.ReleaseDate != "" && a.ReleaseDate == b.ReleaseDate && sim >= 0.3
}

func (e *Engine) scrapeCore(ctx context.Context, id metadata.NumberIdentity, text string, opts ScrapeOptions) (*metadata.ScrapeResult, error) {
	structured := id.Canonical != "" && metadata.IsStructuredNumber(id.Canonical)
	kind := ""
	if structured {
		kind = metadata.NumberKind(id.Canonical)
	}
	if !structured && strings.TrimSpace(text) == "" {
		text = strings.TrimSpace(id.Original)
	}
	if !structured && text == "" && opts.Oshash == "" && opts.Phash == "" {
		return nil, metadata.ErrNotFound
	}
	fp := opts.Oshash != "" || opts.Phash != ""
	names := e.selectProviders(kind, &opts, fp)
	res := &metadata.ScrapeResult{Identity: id}
	if len(names) == 0 {
		return nil, metadata.ErrNotFound
	}

	q := providers.Query{Number: id.Original, Identity: id, Text: text, Dir: opts.Dir, Oshash: opts.Oshash, Phash: opts.Phash}
	if !structured {
		q.Number = text
	}
	cacheKey := "search:" + strings.ToLower(firstNonEmpty(id.Canonical, text, opts.Oshash, opts.Phash))
	if structured && opts.Dir != "" {
		cacheKey += "|dir"
	}

	isValid := func(c metadata.SearchCandidate) bool {
		if providers.LooksLikeErrorPage(c.Title, "") != nil {
			return false
		}
		if structured {
			return tierOf(c, id) >= 2
		}
		if strings.TrimSpace(c.ID) == "" && strings.TrimSpace(c.Title) == "" {
			return false
		}
		if !fp && strings.TrimSpace(text) != "" {
			return freeTextRelevance(text, c) >= minFreeTextRelevance
		}
		return true
	}
	validAny := func(cs []metadata.SearchCandidate) bool {
		for _, c := range cs {
			if isValid(c) {
				return true
			}
		}
		return false
	}

	outcomes := e.searchAll(ctx, names, q, cacheKey, opts.NoCache, validAny)

	var allCands []metadata.SearchCandidate
	var errMsgs []string
	success := 0
	picks := make([]pick, 0, len(outcomes))
	for _, o := range outcomes {
		tr := metadata.ProviderTrace{Provider: o.name, Query: cacheKey[len("search:"):], OK: o.err == nil, LatencyMs: o.dur.Milliseconds(), CandidateCount: len(o.cands)}
		if o.err != nil {
			tr.Error = o.err.Error()
			switch {
			case errors.Is(o.err, providers.ErrProviderSkipped):
				// Skipped provider (e.g. LOCAL_NFO with no Dir/roots): do not count as success or failure.
			case errors.Is(o.err, metadata.ErrNotFound):
				tr.OK = true
				if o.name != "LOCAL_NFO" {
					success++
				}
			default:
				errMsgs = append(errMsgs, fmt.Sprintf("%s: %v", o.name, o.err))
			}
			res.Traces = append(res.Traces, tr)
			continue
		}
		res.Traces = append(res.Traces, tr)
		allCands = append(allCands, o.cands...)

		var valid []metadata.SearchCandidate
		for _, c := range o.cands {
			if isValid(c) {
				valid = append(valid, c)
			}
		}
		// LOCAL_NFO finding nothing on disk is passive and must not mask remote 5xx failures as ErrNotFound.
		if o.name != "LOCAL_NFO" || len(valid) > 0 {
			success++
		}
		if len(valid) == 0 {
			continue
		}
		sort.SliceStable(valid, func(i, j int) bool {
			if structured {
				ti, tj := tierOf(valid[i], id), tierOf(valid[j], id)
				if ti != tj {
					return ti > tj
				}
			} else if !fp && strings.TrimSpace(text) != "" {
				ri, rj := freeTextRelevance(text, valid[i]), freeTextRelevance(text, valid[j])
				if ri != rj {
					return ri > rj
				}
			}
			if valid[i].Score != valid[j].Score {
				return valid[i].Score > valid[j].Score
			}
			ti, tj := strings.ToLower(strings.TrimSpace(valid[i].Title)), strings.ToLower(strings.TrimSpace(valid[j].Title))
			if ti != tj {
				return ti < tj
			}
			if valid[i].Number != valid[j].Number {
				return valid[i].Number < valid[j].Number
			}
			return valid[i].ID < valid[j].ID
		})
		p := pick{idx: o.idx, name: o.name, cand: valid[0], rel: 1.0}
		if structured {
			p.tier = tierOf(valid[0], id)
			for _, other := range valid[1:] {
				if tierOf(other, id) == p.tier && !sameWork(valid[0], other) {
					p.ambiguous = append(p.ambiguous, other)
				}
			}
		} else {
			if !fp && strings.TrimSpace(text) != "" {
				p.rel = freeTextRelevance(text, valid[0])
			}
			for _, other := range valid[1:] {
				distinct := !sameWork(valid[0], other)
				if valid[0].ID != "" && other.ID != "" {
					distinct = valid[0].ID != other.ID
				}
				if !distinct {
					continue
				}
				if fp {
					p.ambiguous = append(p.ambiguous, other)
					continue
				}
				otherRel := freeTextRelevance(text, other)
				if !isDecisiveFreeTextWinner(p.rel, otherRel) {
					p.ambiguous = append(p.ambiguous, other)
				}
			}
		}
		picks = append(picks, p)
	}
	res.Candidates = e.rankCandidates(allCands, id, structured, names, text, fp)

	if len(picks) == 0 {
		if success == 0 && len(errMsgs) > 0 {
			if len(errMsgs) > 3 {
				errMsgs = append(errMsgs[:3], fmt.Sprintf("...共 %d 个数据源异常", len(errMsgs)))
			}
			return res, fmt.Errorf("%w (%s)；若 NAS 无外网请为刮削配置代理 proxy_url", ErrAllProvidersFailed, strings.Join(errMsgs, "; "))
		}
		return res, metadata.ErrNotFound
	}

	if !structured && !fp && strings.TrimSpace(text) != "" {
		var strong []pick
		for _, p := range picks {
			if p.rel >= strongFreeTextRelevance {
				strong = append(strong, p)
			}
		}
		if len(strong) > 0 {
			picks = strong
		}
	}

	// Ambiguity inside one provider: same number (or free-text query) maps to several plausible works -> never auto pick.
	for _, p := range picks {
		if len(p.ambiguous) > 0 {
			res.Conflict = true
			if structured {
				res.ConflictReason = fmt.Sprintf("%s returned %d different works for number %s", p.name, len(p.ambiguous)+1, id.Canonical)
			} else {
				res.ConflictReason = fmt.Sprintf("%s returned %d plausible works for query %q", p.name, len(p.ambiguous)+1, text)
			}
			res.Movie = p.cand.ToMovie()
			res.Warnings = append(res.Warnings, res.ConflictReason)
			return res, nil
		}
	}

	if !structured && !fp && strings.TrimSpace(text) != "" {
		sort.SliceStable(picks, func(i, j int) bool {
			if picks[i].rel != picks[j].rel {
				return picks[i].rel > picks[j].rel
			}
			return picks[i].idx < picks[j].idx
		})
		if picks[0].rel < strongFreeTextRelevance {
			res.Conflict = true
			res.ConflictReason = fmt.Sprintf("%s free-text match %q has weak relevance (%.2f) for %q", picks[0].name, picks[0].cand.Title, picks[0].rel, text)
			res.Movie = picks[0].cand.ToMovie()
			res.Warnings = append(res.Warnings, res.ConflictReason)
			return res, nil
		}
	}

	// Fetch details of the best candidate of up to MaxSources providers (priority order),
	// always retaining any matched provider configured in FieldPriorities.
	sort.SliceStable(picks, func(i, j int) bool { return picks[i].idx < picks[j].idx })
	if len(picks) > e.cfg.MaxSources {
		fpProvs := e.fieldPriorityProviders()
		kept := make([]pick, 0, len(picks))
		for i, p := range picks {
			if i < e.cfg.MaxSources || fpProvs[strings.ToUpper(p.name)] {
				kept = append(kept, p)
			}
		}
		picks = kept
	}
	type detail struct {
		src   merger.Source
		trace metadata.ProviderTrace
		warn  string
		ok    bool
	}
	details := make([]detail, len(picks))
	var wg sync.WaitGroup
	for i, p := range picks {
		wg.Add(1)
		go func(i int, p pick) {
			defer wg.Done()
			start := time.Now()
			d := detail{trace: metadata.ProviderTrace{Provider: p.name, Query: "detail:" + p.cand.ID}}
			st, err := e.state(p.name)
			var mv *metadata.Movie
			if err == nil {
				mv, err = e.callDetail(ctx, st, p.cand.ID, opts.NoCache)
			}
			d.trace.LatencyMs = time.Since(start).Milliseconds()
			switch {
			case err == nil && mv != nil:
				d.trace.OK, d.trace.CandidateCount = true, 1
				if mv.Number == "" {
					mv.Number = p.cand.Number
				}
				d.src, d.ok = merger.Source{Provider: p.name, Movie: *mv}, true
			case allowSearchResultFallback(p.cand, err):
				d.trace.Error = err.Error()
				fb := p.cand.ToMovie()
				if fb.Provider == "" {
					fb.Provider = p.name
				}
				d.src, d.ok = merger.Source{Provider: p.name, Movie: fb}, true
				d.warn = fmt.Sprintf("%s detail fetch failed (%v); used search result", p.name, err)
			default:
				if err != nil {
					d.trace.Error = err.Error()
					d.warn = fmt.Sprintf("%s detail fetch failed: %v", p.name, err)
				} else {
					d.trace.Error = "empty movie detail"
					d.warn = fmt.Sprintf("%s detail fetch failed: empty movie detail", p.name)
				}
			}
			details[i] = d
		}(i, p)
	}
	wg.Wait()
	var sources []merger.Source
	for _, d := range details {
		res.Traces = append(res.Traces, d.trace)
		if d.warn != "" {
			res.Warnings = append(res.Warnings, d.warn)
		}
		if d.ok {
			sources = append(sources, d.src)
		}
	}
	if len(sources) == 0 {
		return res, fmt.Errorf("%w: all detail fetches failed", ErrAllProvidersFailed)
	}

	mid := metadata.NumberIdentity{}
	if structured {
		mid = id
	}
	mr := merger.Merge(ctx, e.mergerConfig(names, opts), merger.Input{Identity: mid, Sources: sources, Existing: opts.Existing})
	res.Movie = mr.Movie
	res.Conflict = mr.Conflict
	res.ConflictReason = mr.ConflictReason
	res.Warnings = metadata.UniqueStrings(append(res.Warnings, mr.Warnings...))
	if mr.Conflict && mr.Movie.Number == "" && mr.Movie.Title == "" {
		// nothing usable (e.g. every detail contradicted the requested number)
		return res, metadata.ErrNotFound
	}
	return res, nil
}

// rankCandidates scores and orders candidates: number tier (or free-text relevance), provider priority, provider score.
func (e *Engine) rankCandidates(in []metadata.SearchCandidate, id metadata.NumberIdentity, structured bool, names []string, queryText string, fp bool) []metadata.SearchCandidate {
	out := make([]metadata.SearchCandidate, 0, len(in))
	seen := map[string]bool{}
	rank := map[string]int{}
	for i, n := range names {
		rank[strings.ToUpper(n)] = i
	}
	tiers := map[int]int{}
	rels := map[int]float64{}
	useRel := !structured && !fp && strings.TrimSpace(queryText) != ""
	for _, c := range in {
		k := strings.ToUpper(c.Provider) + "::" + c.ID
		if c.ID != "" && seen[k] {
			continue
		}
		seen[k] = true
		t := 0
		if structured {
			t = tierOf(c, id)
			c.Confidence = confidenceFor(t, true)
		} else if useRel {
			rel := freeTextRelevance(queryText, c)
			c.Confidence = rel
			rels[len(out)] = rel
		} else {
			c.Confidence = confidenceFor(0, false)
		}
		tiers[len(out)] = t
		out = append(out, c)
	}
	idx := make([]int, len(out))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		ia, ib := idx[a], idx[b]
		if structured {
			if tiers[ia] != tiers[ib] {
				return tiers[ia] > tiers[ib]
			}
		} else if useRel {
			if rels[ia] != rels[ib] {
				return rels[ia] > rels[ib]
			}
			if out[ia].Score != out[ib].Score {
				return out[ia].Score > out[ib].Score
			}
		}
		ra, rb := rank[strings.ToUpper(out[ia].Provider)], rank[strings.ToUpper(out[ib].Provider)]
		if ra != rb {
			return ra < rb
		}
		if out[ia].Score != out[ib].Score {
			return out[ia].Score > out[ib].Score
		}
		ti, tj := strings.ToLower(strings.TrimSpace(out[ia].Title)), strings.ToLower(strings.TrimSpace(out[ib].Title))
		if ti != tj {
			return ti < tj
		}
		if out[ia].Number != out[ib].Number {
			return out[ia].Number < out[ib].Number
		}
		return out[ia].ID < out[ib].ID
	})
	sorted := make([]metadata.SearchCandidate, len(out))
	for i, j := range idx {
		sorted[i] = out[j]
	}
	return sorted
}

func allowSearchResultFallback(cand metadata.SearchCandidate, err error) bool {
	if strings.TrimSpace(cand.Title) == "" {
		return false
	}
	if providers.LooksLikeErrorPage(cand.Title, "") != nil {
		return false
	}
	if err == nil {
		return false
	}
	if providers.IsBlocked(err) || errors.Is(err, metadata.ErrNotFound) {
		return false
	}
	var he *providers.HTTPError
	if errors.As(err, &he) && he.Status >= 500 {
		return false
	}
	if providers.LooksLikeErrorPage("", err.Error()) != nil {
		return false
	}
	return true
}

// ---- public API ---------------------------------------------------------------------------------

// ScrapeByNumber scrapes a work by catalogue number across all applicable providers and merges the
// verified results. Conflicting or unverifiable results come back with Conflict=true (never auto-merged).
// A clean miss returns metadata.ErrNotFound; total provider failure wraps ErrAllProvidersFailed.
func (e *Engine) ScrapeByNumber(ctx context.Context, number string, opts *ScrapeOptions) (*metadata.ScrapeResult, error) {
	number = strings.TrimSpace(number)
	if number == "" {
		return nil, metadata.ErrNotFound
	}
	id := metadata.ParseIdentity(number)
	if id.Canonical == "" {
		id = metadata.NewIdentity(number)
	}
	return e.scrapeCore(ctx, id, "", opts.get())
}

var noiseTokenRe = regexp.MustCompile(`(?i)\b(?:480p|720p|1080p|2160p|4k|8k|x26[45]|h\.?26[45]|hevc|aac|web-?dl|bluray|hdrip|webrip)\b`)

// CleanFilenameText turns a media filename into a search phrase (extension, tech tokens, URLs removed).
func CleanFilenameText(name string) string {
	s := strings.TrimSpace(name)
	if i := strings.LastIndex(s, "."); i > 0 && len(s)-i <= 6 {
		s = s[:i]
	}
	s = regexp.MustCompile(`(?i)https?://\S+|www\.\S+`).ReplaceAllString(s, " ")
	s = strings.NewReplacer("[", " ", "]", " ", "(", " ", ")", " ", "_", " ", ".", " ").Replace(s)
	s = noiseTokenRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(regexp.MustCompile(`\s+`).ReplaceAllString(s, " "))
}

// ScrapeFilename extracts the number from a filename and scrapes it. When no catalogue number is found
// it falls back to free-text providers (TPDB / StashDB / plugins) using the cleaned filename.
func (e *Engine) ScrapeFilename(ctx context.Context, filename string, opts *ScrapeOptions) (*metadata.ScrapeResult, error) {
	o := opts.get()
	id := metadata.ParseIdentity(filename)
	if id.Canonical != "" {
		return e.scrapeCore(ctx, id, "", o)
	}
	text := CleanFilenameText(filename)
	if text == "" && o.Oshash == "" && o.Phash == "" {
		return nil, metadata.ErrNotFound
	}
	id = metadata.NumberIdentity{Original: text, HasChineseSub: false}
	return e.scrapeCore(ctx, id, text, o)
}

// Search returns ranked candidates (all tiers) from every applicable provider plus per-provider traces.
func (e *Engine) Search(ctx context.Context, query string, opts *ScrapeOptions) ([]metadata.SearchCandidate, []metadata.ProviderTrace, error) {
	o := opts.get()
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil, metadata.ErrNotFound
	}
	id := metadata.ParseIdentity(query)
	if id.Canonical == "" {
		id = metadata.NewIdentity(query)
	}
	structured := metadata.IsStructuredNumber(id.Canonical)
	kind := ""
	text := ""
	if structured {
		kind = metadata.NumberKind(id.Canonical)
	} else {
		text = query
	}
	names := e.selectProviders(kind, &o, o.Oshash != "" || o.Phash != "")
	q := providers.Query{Number: firstNonEmpty(id.Original, query), Identity: id, Text: text, Dir: o.Dir, Oshash: o.Oshash, Phash: o.Phash}
	cacheKey := "search:" + strings.ToLower(firstNonEmpty(id.Canonical, query))
	outcomes := e.searchAll(ctx, names, q, cacheKey, o.NoCache, func(c []metadata.SearchCandidate) bool { return len(c) > 0 })
	var all []metadata.SearchCandidate
	var traces []metadata.ProviderTrace
	var errMsgs []string
	ok := 0
	for _, oc := range outcomes {
		tr := metadata.ProviderTrace{Provider: oc.name, Query: query, OK: oc.err == nil, LatencyMs: oc.dur.Milliseconds(), CandidateCount: len(oc.cands)}
		if oc.err != nil {
			tr.Error = oc.err.Error()
			switch {
			case errors.Is(oc.err, providers.ErrProviderSkipped):
			case errors.Is(oc.err, metadata.ErrNotFound):
				tr.OK = true
				if oc.name != "LOCAL_NFO" {
					ok++
				}
			default:
				errMsgs = append(errMsgs, oc.name+": "+oc.err.Error())
			}
		} else {
			if oc.name != "LOCAL_NFO" || len(oc.cands) > 0 {
				ok++
			}
			all = append(all, oc.cands...)
		}
		traces = append(traces, tr)
	}
	if len(all) == 0 && ok == 0 && len(errMsgs) > 0 {
		return nil, traces, fmt.Errorf("%w (%s)", ErrAllProvidersFailed, strings.Join(errMsgs, "; "))
	}
	return e.rankCandidates(all, id, structured, names, firstNonEmpty(text, id.Original), o.Oshash != "" || o.Phash != ""), traces, nil
}

// GetMovie fetches one provider record by id (manual candidate switching) and passes it through the
// merger so aliasing, blacklist, translation and locked fields apply consistently.
func (e *Engine) GetMovie(ctx context.Context, provider, id string, opts *ScrapeOptions) (*metadata.Movie, error) {
	o := opts.get()
	st, err := e.state(provider)
	if err != nil {
		return nil, err
	}
	mv, err := e.callDetail(ctx, st, id, o.NoCache)
	if err != nil {
		return nil, err
	}
	mr := merger.Merge(ctx, e.mergerConfig([]string{st.name}, o), merger.Input{Sources: []merger.Source{{Provider: st.name, Movie: *mv}}, Existing: o.Existing})
	out := mr.Movie
	return &out, nil
}

// ScrapeURL scrapes a direct detail-page URL using the provider that recognises it.
func (e *Engine) ScrapeURL(ctx context.Context, rawURL string, opts *ScrapeOptions) (*metadata.ScrapeResult, error) {
	o := opts.get()
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, ErrNoURLProvider
	}
	names := e.selectProviders("", &ScrapeOptions{Providers: o.Providers, Force: true}, false)
	if len(o.Providers) == 0 {
		names = e.selectProviders("standard", &o, false)
		for _, n := range e.selectProviders("fc2", &o, false) {
			names = append(names, n)
		}
		for _, n := range e.selectProviders("datecode", &o, false) {
			names = append(names, n)
		}
		for _, n := range e.selectProviders("", &o, false) {
			names = append(names, n)
		}
		names = metadata.UniqueStrings(names)
	}
	for _, n := range names {
		st, err := e.state(n)
		if err != nil {
			continue
		}
		up, ok := st.prov.(providers.URLProvider)
		if !ok {
			continue
		}
		id, ok := up.MatchURL(rawURL)
		if !ok {
			continue
		}
		start := time.Now()
		mv, err := e.callDetail(ctx, st, id, o.NoCache)
		tr := metadata.ProviderTrace{Provider: st.name, Query: "url:" + rawURL, OK: err == nil, LatencyMs: time.Since(start).Milliseconds(), CandidateCount: 1}
		if err != nil {
			tr.Error, tr.CandidateCount = err.Error(), 0
			return &metadata.ScrapeResult{Traces: []metadata.ProviderTrace{tr}}, err
		}
		mr := merger.Merge(ctx, e.mergerConfig([]string{st.name}, o), merger.Input{Sources: []merger.Source{{Provider: st.name, Movie: *mv}}, Existing: o.Existing})
		id2 := metadata.ParseIdentity(mr.Movie.Number)
		return &metadata.ScrapeResult{
			Movie:          mr.Movie,
			Candidates:     []metadata.SearchCandidate{mr.Movie.ToCandidate()},
			Warnings:       mr.Warnings,
			Traces:         []metadata.ProviderTrace{tr},
			Conflict:       mr.Conflict,
			ConflictReason: mr.ConflictReason,
			Identity:       id2,
		}, nil
	}
	return nil, ErrNoURLProvider
}

// ProviderTestResult is returned by TestProvider.
type ProviderTestResult struct {
	Provider   string `json:"provider"`
	OK         bool   `json:"ok"`
	Message    string `json:"message"`
	LatencyMs  int64  `json:"latency_ms"`
	Candidates int    `json:"candidates"`
	SampleNum  string `json:"sample_number,omitempty"`
	Title      string `json:"title,omitempty"`
}

var testSamples = map[string]string{
	"FC2": "FC2-PPV-1234567", "HEYZO": "HEYZO-0123", "1PONDO": "010120_001", "CARIBBEANCOM": "010120-001",
	"UNCENSORED": "010120_001", "TPDB": "Blacked Jane Doe", "STASHDB": "Blacked Jane Doe", "MGS": "200GANA-2845",
}

// TestProvider runs a live (or injected) probe of one provider: search for sample (or a default sample
// number) and fetch the first candidate's detail. A clean "no result" still counts as reachable.
func (e *Engine) TestProvider(ctx context.Context, name, sample string) ProviderTestResult {
	up := strings.ToUpper(strings.TrimSpace(name))
	res := ProviderTestResult{Provider: up}
	if sample == "" {
		sample = testSamples[up]
	}
	if sample == "" {
		sample = "SSIS-001"
	}
	res.SampleNum = sample
	st, err := e.state(up)
	if err != nil {
		res.Message = err.Error()
		return res
	}
	pctx, cancel := context.WithTimeout(ctx, st.timeout)
	defer cancel()
	start := time.Now()
	id := metadata.ParseIdentity(sample)
	if id.Canonical == "" {
		id = metadata.NewIdentity(sample)
	}
	q := providers.Query{Number: id.Original, Identity: id}
	if !metadata.IsStructuredNumber(id.Canonical) {
		q.Text = sample
	}
	cands, err := st.prov.Search(pctx, q)
	res.LatencyMs = time.Since(start).Milliseconds()
	if errors.Is(err, providers.ErrProviderSkipped) {
		res.OK = true
		res.Message = "数据源可访问，未指定目录/根目录"
		return res
	}
	if err != nil && !errors.Is(err, metadata.ErrNotFound) {
		res.Message = redactProxy(err.Error(), e.cfg.ProxyURL)
		return res
	}
	res.Candidates = len(cands)
	if len(cands) == 0 {
		res.OK = true
		res.Message = "数据源可访问，但示例番号未返回结果"
		return res
	}
	mv, derr := st.prov.GetMovie(pctx, cands[0].ID)
	res.LatencyMs = time.Since(start).Milliseconds()
	if derr != nil {
		res.OK = true
		res.Message = "搜索正常，详情获取失败: " + derr.Error()
		res.Title = cands[0].Title
		return res
	}
	res.OK, res.Title = true, mv.Title
	res.Message = "数据源正常"
	return res
}
