package scraper

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper/merger"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
)

const (
	maxStructuredCandidates         = 12
	maxStructuredFallbackCandidates = 6
	maxFreeTextCandidates           = 12
)

type searchOutcome struct {
	idx    int
	name   string
	cands  []metadata.SearchCandidate
	err    error
	dur    time.Duration
	cached bool
}

// SetActressChecker registers or updates an optional local actress whitelist checker on this engine.
func (e *Engine) SetActressChecker(fn func(string) bool) {
	if e == nil {
		return
	}
	if e.cfg.actressSlot != nil {
		e.cfg.actressSlot.set(fn)
		return
	}
	e.mu.Lock()
	e.cfg.ActressChecker = fn
	e.mu.Unlock()
}

func (e *Engine) getActressChecker() func(string) bool {
	if e == nil {
		return nil
	}
	if e.cfg.actressSlot != nil {
		if fn := e.cfg.actressSlot.get(); fn != nil {
			return fn
		}
		return nil
	}
	e.mu.Lock()
	fn := e.cfg.ActressChecker
	e.mu.Unlock()
	return fn
}

func (e *Engine) mergerConfig(names []string, opts ScrapeOptions) merger.Config {
	return merger.Config{
		ProviderPriority: names,
		FieldPriorities:  upperKeys(e.cfg.FieldPriorities),
		ActorAliasMap:    e.cfg.ActorAliasMap,
		ActorBlacklist:   e.cfg.ActorBlacklist,
		ActressChecker:   e.getActressChecker(),
		TagAliasMap:      e.cfg.TagAliasMap,
		TagBlacklist:     e.cfg.TagBlacklist,
		LockedFields:     opts.LockedFields,
		Translator:       e.cfg.Translator,
		TranslateTimeout: e.cfg.TranslateTimeout,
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

type fieldPriorityOrder struct {
	field    string
	explicit map[string]bool
	ord      []string
}

type priorityTracker struct {
	global      []string
	fieldOrders []fieldPriorityOrder
}

func (e *Engine) newPriorityTracker(names []string) priorityTracker {
	global := make([]string, len(names))
	inGlobal := make(map[string]bool, len(names))
	for i, n := range names {
		up := strings.ToUpper(strings.TrimSpace(n))
		global[i] = up
		if up != "" {
			inGlobal[up] = true
		}
	}
	pt := priorityTracker{
		global:      global,
		fieldOrders: make([]fieldPriorityOrder, 0, len(e.cfg.FieldPriorities)),
	}
	for field, list := range e.cfg.FieldPriorities {
		if len(list) == 0 {
			continue
		}
		ord := make([]string, 0, len(global))
		seen := make(map[string]bool, len(global))
		exp := make(map[string]bool, len(list))
		for _, raw := range list {
			up := strings.ToUpper(strings.TrimSpace(raw))
			if up != "" && inGlobal[up] && !seen[up] {
				seen[up] = true
				exp[up] = true
				ord = append(ord, up)
			}
		}
		if len(exp) == 0 {
			continue
		}
		for _, g := range global {
			if g != "" && !seen[g] {
				seen[g] = true
				ord = append(ord, g)
			}
		}
		pt.fieldOrders = append(pt.fieldOrders, fieldPriorityOrder{
			field:    metadata.NormalizeLockedField(field),
			explicit: exp,
			ord:      ord,
		})
	}
	return pt
}

func isCandidateObservableField(normField string) bool {
	switch normField {
	case "title", "release_date", "actors", "score", "votes", "homepage", "cover", "thumb", "poster":
		return true
	}
	return false
}

func isAuthoritativeCandidateField(normField string) bool {
	switch normField {
	case "title", "release_date", "actors", "score", "votes", "homepage":
		return true
	}
	return false
}

func candidateHasField(cands []metadata.SearchCandidate, normField string) bool {
	for _, c := range cands {
		switch normField {
		case "title":
			if strings.TrimSpace(c.Title) != "" {
				return true
			}
		case "release_date":
			if strings.TrimSpace(c.ReleaseDate) != "" {
				return true
			}
		case "actors":
			if len(c.Actors) > 0 {
				return true
			}
		case "score":
			if c.Score > 0 {
				return true
			}
		case "votes":
			if c.Votes > 0 {
				return true
			}
		case "homepage":
			if strings.TrimSpace(c.Homepage) != "" {
				return true
			}
		case "cover":
			if strings.TrimSpace(c.CoverURL) != "" {
				return true
			}
		case "thumb":
			if strings.TrimSpace(c.ThumbURL) != "" {
				return true
			}
		case "poster":
			if strings.TrimSpace(c.PosterURL) != "" {
				return true
			}
		}
	}
	return false
}

func (pt priorityTracker) pending(done map[string]searchOutcome, valid func([]metadata.SearchCandidate) bool) (pendingMissing, pendingHigher bool) {
	// 1. Global priority order: wait if a higher-priority source than any settled hit is still pending.
	worstGlobal := -1
	for pos, name := range pt.global {
		if oc, ok := done[name]; ok && oc.err == nil && valid(oc.cands) {
			worstGlobal = pos
		}
	}
	for pos := 0; pos < worstGlobal; pos++ {
		if _, ok := done[pt.global[pos]]; !ok {
			pendingHigher = true
			break
		}
	}

	// 2. Per-field expert orders: wait only if (a) a currently missing observable field has a pending expert
	//    or (b) an expert strictly higher than a settled source for that field is still pending.
	for _, fo := range pt.fieldOrders {
		observable := isCandidateObservableField(fo.field)
		authoritative := isAuthoritativeCandidateField(fo.field)
		anyHasVal := false
		bestWithValPos := -1
		worstValidPos := -1
		for pos, name := range fo.ord {
			oc, ok := done[name]
			if !ok || oc.err != nil || !valid(oc.cands) {
				continue
			}
			worstValidPos = pos
			if observable && candidateHasField(oc.cands, fo.field) {
				anyHasVal = true
				if bestWithValPos < 0 {
					bestWithValPos = pos
				}
			}
		}
		if observable && !anyHasVal {
			for expName := range fo.explicit {
				if _, ok := done[expName]; !ok {
					pendingMissing = true
					break
				}
			}
		}
		limitPos := worstValidPos
		if authoritative && bestWithValPos >= 0 && bestWithValPos < limitPos {
			limitPos = bestWithValPos
		}
		if limitPos > 0 {
			for pos := 0; pos < limitPos; pos++ {
				if _, ok := done[fo.ord[pos]]; !ok && fo.explicit[fo.ord[pos]] {
					pendingHigher = true
					break
				}
			}
		}
	}
	return pendingMissing, pendingHigher
}

// searchAll queries providers in parallel. After the first valid hit it waits FastWinGrace for the
// remaining providers (so a dead / geo-blocked source can never stall scraping) and then cancels
// lower-priority lagging sources while keeping higher-ranked global or field fallback sources open.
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
	pt := e.newPriorityTracker(names)
	doneMap := make(map[string]searchOutcome, len(names))
	var graceCh <-chan time.Time
	var timer *time.Timer
	graceExpired := false
	var extraCh <-chan time.Time
	var extraTimer *time.Timer
	extraExpired := false
	defer func() {
		if timer != nil {
			timer.Stop()
		}
		if extraTimer != nil {
			extraTimer.Stop()
		}
	}()
	shouldContinue := func() bool {
		pendMissing, pendHigh := pt.pending(doneMap, valid)
		if !pendMissing && !pendHigh {
			return false
		}
		if extraExpired {
			return false
		}
		if extraTimer == nil {
			extraTimer = time.NewTimer(max(e.cfg.FastWinGrace, 750*time.Millisecond))
			extraCh = extraTimer.C
		}
		return true
	}
loop:
	for len(out) < len(names) {
		select {
		case r := <-ch:
			out = append(out, r)
			doneMap[strings.ToUpper(strings.TrimSpace(r.name))] = r
			if r.err == nil && valid(r.cands) && timer == nil {
				timer = time.NewTimer(e.cfg.FastWinGrace)
				graceCh = timer.C
			}
			if graceExpired && !shouldContinue() {
				break loop
			}
		case <-graceCh:
			graceExpired = true
			graceCh = nil
			if !shouldContinue() {
				break loop
			}
		case <-extraCh:
			extraExpired = true
			extraCh = nil
			if !shouldContinue() {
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
		if opts.OnlineOnly {
			return nil, ErrNoProviders
		}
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
		if !c.FingerprintMatched && strings.TrimSpace(text) != "" {
			return merger.FreeTextRelevance(text, c) >= merger.MinFreeTextRelevance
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
	if err := ctx.Err(); err != nil {
		return res, err
	}

	var allCands []metadata.SearchCandidate
	var validCands []metadata.SearchCandidate
	var errMsgs []string
	var timedOut bool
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
				timedOut = timedOut || providerTimedOut(o.err)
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
		validCands = append(validCands, valid...)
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
			} else if strings.TrimSpace(text) != "" {
				if valid[i].FingerprintMatched != valid[j].FingerprintMatched {
					return valid[i].FingerprintMatched
				}
				if !valid[i].FingerprintMatched {
					ri, rj := merger.FreeTextRelevance(text, valid[i]), merger.FreeTextRelevance(text, valid[j])
					if ri != rj {
						return ri > rj
					}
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
			if !valid[0].FingerprintMatched && strings.TrimSpace(text) != "" {
				p.rel = merger.FreeTextRelevance(text, valid[0])
			}
			for _, other := range valid[1:] {
				distinct := !sameWork(valid[0], other)
				if valid[0].ID != "" && other.ID != "" {
					distinct = valid[0].ID != other.ID
				}
				if !distinct {
					continue
				}
				if valid[0].FingerprintMatched {
					p.ambiguous = append(p.ambiguous, other)
					continue
				}
				otherRel := merger.FreeTextRelevance(text, other)
				if !merger.IsDecisiveFreeTextWinner(p.rel, otherRel) {
					p.ambiguous = append(p.ambiguous, other)
				}
			}
		}
		picks = append(picks, p)
	}
	if structured {
		if len(validCands) > 0 {
			ranked := e.rankCandidates(validCands, id, structured, names, text)
			if len(ranked) > maxStructuredCandidates {
				ranked = ranked[:maxStructuredCandidates]
			}
			res.Candidates = ranked
		} else {
			fallback := make([]metadata.SearchCandidate, 0, len(allCands))
			for _, c := range allCands {
				if providers.LooksLikeErrorPage(c.Title, "") != nil {
					continue
				}
				fallback = append(fallback, c)
			}
			ranked := e.rankCandidates(fallback, id, structured, names, text)
			if len(ranked) > maxStructuredFallbackCandidates {
				ranked = ranked[:maxStructuredFallbackCandidates]
			}
			res.Candidates = ranked
		}
	} else {
		ranked := e.rankCandidates(allCands, id, structured, names, text)
		if len(ranked) > maxFreeTextCandidates {
			ranked = ranked[:maxFreeTextCandidates]
		}
		res.Candidates = ranked
	}

	if len(picks) == 0 {
		if timedOut {
			return res, fmt.Errorf("%w: %w (%s)", ErrAllProvidersFailed, context.DeadlineExceeded, strings.Join(errMsgs, "; "))
		}
		if success == 0 && len(errMsgs) > 0 {
			if len(errMsgs) > 3 {
				errMsgs = append(errMsgs[:3], fmt.Sprintf("...共 %d 个数据源异常", len(errMsgs)))
			}
			return res, fmt.Errorf("%w (%s)；若 NAS 无外网请为刮削配置代理 proxy_url", ErrAllProvidersFailed, strings.Join(errMsgs, "; "))
		}
		return res, metadata.ErrNotFound
	}

	if !structured && strings.TrimSpace(text) != "" {
		var strong []pick
		for _, p := range picks {
			if p.cand.FingerprintMatched || p.rel >= merger.StrongFreeTextRelevance {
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

	if !structured && strings.TrimSpace(text) != "" {
		sort.SliceStable(picks, func(i, j int) bool {
			if picks[i].cand.FingerprintMatched != picks[j].cand.FingerprintMatched {
				return picks[i].cand.FingerprintMatched
			}
			if picks[i].rel != picks[j].rel {
				return picks[i].rel > picks[j].rel
			}
			return picks[i].idx < picks[j].idx
		})
		if !picks[0].cand.FingerprintMatched && picks[0].rel < merger.StrongFreeTextRelevance {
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
		index     int
		fpMatched bool
		src       merger.Source
		trace     metadata.ProviderTrace
		warn      string
		ok        bool
		timedOut  bool
	}
	details := make([]detail, len(picks))
	// Shared provider requests can outlive an individual caller's deadline.
	// Buffer each result so the caller can stop waiting without blocking the workers.
	completed := make(chan detail, len(picks))
	for i, p := range picks {
		go func(i int, p pick) {
			start := time.Now()
			d := detail{index: i, fpMatched: p.cand.FingerprintMatched, trace: metadata.ProviderTrace{Provider: p.name, Query: "detail:" + p.cand.ID}}
			st, err := e.state(p.name)
			var mv *metadata.Movie
			if err == nil {
				mv, err = e.callDetail(ctx, st, p.cand.ID, opts.NoCache)
			}
			d.trace.LatencyMs = time.Since(start).Milliseconds()
			d.timedOut = providerTimedOut(err)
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
			completed <- d
		}(i, p)
	}
	for range picks {
		select {
		case d := <-completed:
			details[d.index] = d
		case <-ctx.Done():
			return res, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	var sources []merger.Source
	for _, d := range details {
		timedOut = timedOut || d.timedOut
		res.Traces = append(res.Traces, d.trace)
		if d.warn != "" {
			res.Warnings = append(res.Warnings, d.warn)
		}
		if d.ok {
			if !structured && !d.fpMatched && strings.TrimSpace(text) != "" && merger.FreeTextRelevance(text, d.src.Movie.ToCandidate()) < merger.StrongFreeTextRelevance {
				res.Conflict = true
				res.ConflictReason = fmt.Sprintf("%s detail %q does not match query %q", d.src.Provider, d.src.Movie.Title, text)
				res.Warnings = append(res.Warnings, res.ConflictReason)
				return res, nil
			}
			sources = append(sources, d.src)
		}
	}
	if len(sources) == 0 {
		if timedOut {
			return res, fmt.Errorf("%w: %w", ErrAllProvidersFailed, context.DeadlineExceeded)
		}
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
func (e *Engine) rankCandidates(in []metadata.SearchCandidate, id metadata.NumberIdentity, structured bool, names []string, queryText string) []metadata.SearchCandidate {
	out := make([]metadata.SearchCandidate, 0, len(in))
	seen := map[string]bool{}
	rank := map[string]int{}
	for i, n := range names {
		rank[strings.ToUpper(n)] = i
	}
	tiers := map[int]int{}
	rels := map[int]float64{}
	useRel := !structured && strings.TrimSpace(queryText) != ""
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
			if c.FingerprintMatched {
				c.Confidence = 1.0
				rels[len(out)] = 1.0
			} else {
				rel := merger.FreeTextRelevance(queryText, c)
				c.Confidence = rel
				rels[len(out)] = rel
			}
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
			if out[ia].FingerprintMatched != out[ib].FingerprintMatched {
				return out[ia].FingerprintMatched
			}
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

func providerTimedOut(err error) bool {
	var networkErr net.Error
	var httpErr *providers.HTTPError
	return errors.Is(err, context.DeadlineExceeded) ||
		(errors.As(err, &networkErr) && networkErr.Timeout()) ||
		(errors.As(err, &httpErr) && (httpErr.Status == http.StatusRequestTimeout || httpErr.Status == http.StatusGatewayTimeout))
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
	if providers.IsBlocked(err) || errors.Is(err, metadata.ErrNotFound) || providerTimedOut(err) || errors.Is(err, context.Canceled) {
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
	return e.rankCandidates(all, id, structured, names, firstNonEmpty(text, id.Original)), traces, nil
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
	names := e.selectProviders("", &ScrapeOptions{Providers: o.Providers, Force: true, OnlineOnly: o.OnlineOnly, Dir: o.Dir}, false)
	if len(o.Providers) == 0 {
		names = nil
		for _, kind := range []string{"standard", "fc2", "heyzo", "datecode", "tokyohot", "amateur", ""} {
			names = append(names, e.selectProviders(kind, &o, false)...)
		}
		for _, n := range providers.Names() {
			up := strings.ToUpper(strings.TrimSpace(n))
			if up == "" || !e.isProviderEnabled(up) {
				continue
			}
			if up == "LOCAL_NFO" {
				if o.OnlineOnly {
					continue
				}
				s, _ := e.cfg.settings(up)
				if strings.TrimSpace(o.Dir) == "" && !hasLocalNFORoots(s) {
					continue
				}
			}
			if up == "UNCENSORED" {
				if _, explicitUncCfg := e.cfg.settings(up); !explicitUncCfg && e.uncensoredSubsiteConfiguredForURL(rawURL) {
					continue
				}
			}
			names = append(names, up)
		}
		names = metadata.UniqueStrings(names)
	}
	var traces []metadata.ProviderTrace
	var lastErr error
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
			traces = append(traces, tr)
			lastErr = err
			continue
		}
		traces = append(traces, tr)
		mr := merger.Merge(ctx, e.mergerConfig([]string{st.name}, o), merger.Input{Sources: []merger.Source{{Provider: st.name, Movie: *mv}}, Existing: o.Existing})
		id2 := metadata.ParseIdentity(mr.Movie.Number)
		return &metadata.ScrapeResult{
			Movie:          mr.Movie,
			Candidates:     []metadata.SearchCandidate{mr.Movie.ToCandidate()},
			Warnings:       mr.Warnings,
			Traces:         traces,
			Conflict:       mr.Conflict,
			ConflictReason: mr.ConflictReason,
			Identity:       id2,
		}, nil
	}
	if len(traces) > 0 {
		return &metadata.ScrapeResult{Traces: traces}, lastErr
	}
	return nil, ErrNoURLProvider
}

func (e *Engine) uncensoredSubsiteConfiguredForURL(rawURL string) bool {
	for _, sub := range []string{"1PONDO", "CARIBBEANCOM", "HEYZO", "10MUSUME", "PACOPACOMAMA"} {
		if _, configured := e.cfg.settings(sub); !configured {
			continue
		}
		p, ok := providers.New(sub, providers.Options{})
		if !ok {
			continue
		}
		if up, ok := p.(providers.URLProvider); ok {
			if _, matched := up.MatchURL(rawURL); matched {
				return true
			}
		}
	}
	return false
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
