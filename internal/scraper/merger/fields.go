package merger

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

type accessor struct {
	s func(*metadata.Movie) *string
	l func(*metadata.Movie) *[]string
	i func(*metadata.Movie) *int
	f func(*metadata.Movie) *float64
}

// field -> priority group (explicit FieldPriorities entries for the group apply to every member).
var fieldGroup = map[string]string{
	"cover_url": "cover", "big_cover_url": "cover",
	"poster_url": "poster", "hd_poster_url": "poster",
	"thumb_url": "thumb", "big_thumb_url": "thumb",
	"genres": "tags", "tags": "tags",
}

var accessors = map[string]accessor{
	"title":          {s: func(m *metadata.Movie) *string { return &m.Title }},
	"original_title": {s: func(m *metadata.Movie) *string { return &m.OriginalTitle }},
	"summary":        {s: func(m *metadata.Movie) *string { return &m.Summary }},
	"director":      {s: func(m *metadata.Movie) *string { return &m.Director }},
	"maker":         {s: func(m *metadata.Movie) *string { return &m.Maker }},
	"label":         {s: func(m *metadata.Movie) *string { return &m.Label }},
	"series":        {s: func(m *metadata.Movie) *string { return &m.Series }},
	"release_date":  {s: func(m *metadata.Movie) *string { return &m.ReleaseDate }},
	"homepage":      {s: func(m *metadata.Movie) *string { return &m.Homepage }},
	"trailer_url":   {s: func(m *metadata.Movie) *string { return &m.TrailerURL }},
	"cover_url":     {s: func(m *metadata.Movie) *string { return &m.CoverURL }},
	"big_cover_url": {s: func(m *metadata.Movie) *string { return &m.BigCoverURL }},
	"thumb_url":     {s: func(m *metadata.Movie) *string { return &m.ThumbURL }},
	"big_thumb_url": {s: func(m *metadata.Movie) *string { return &m.BigThumbURL }},
	"poster_url":    {s: func(m *metadata.Movie) *string { return &m.PosterURL }},
	"hd_poster_url": {s: func(m *metadata.Movie) *string { return &m.HDPosterURL }},
	"actors":        {l: func(m *metadata.Movie) *[]string { return &m.Actors }},
	"genres":        {l: func(m *metadata.Movie) *[]string { return &m.Genres }},
	"tags":          {l: func(m *metadata.Movie) *[]string { return &m.Tags }},
	"extra_fanart":  {l: func(m *metadata.Movie) *[]string { return &m.ExtraFanart }},
	"runtime":       {i: func(m *metadata.Movie) *int { return &m.Runtime }},
	"score":         {f: func(m *metadata.Movie) *float64 { return &m.Score }},
	"votes":         {i: func(m *metadata.Movie) *int { return &m.Votes }},
}

// plainStringFields are merged with the simple "first non-empty by priority" rule.
var plainStringFields = []string{
	"director", "maker", "label", "series", "release_date", "homepage", "trailer_url",
	"cover_url", "big_cover_url", "thumb_url", "big_thumb_url", "poster_url", "hd_poster_url",
}

// LockableFields lists every field name that can appear in Movie.LockedFields.
func LockableFields() []string {
	out := make([]string, 0, len(accessors)+1)
	for k := range accessors {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func copyField(name string, dst, src *metadata.Movie) {
	a, ok := accessors[name]
	if !ok {
		return
	}
	switch {
	case a.s != nil:
		*a.s(dst) = *a.s(src)
	case a.l != nil:
		*a.l(dst) = slices.Clone(*a.l(src))
	case a.i != nil:
		*a.i(dst) = *a.i(src)
	case a.f != nil:
		*a.f(dst) = *a.f(src)
	}
}

func fieldString(name string, m *metadata.Movie) string {
	a := accessors[name]
	switch {
	case a.s != nil:
		return strings.TrimSpace(*a.s(m))
	case a.l != nil:
		return strings.Join(*a.l(m), ", ")
	case a.i != nil:
		if v := *a.i(m); v != 0 {
			return strconv.Itoa(v)
		}
	case a.f != nil:
		if v := *a.f(m); v != 0 {
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
	}
	return ""
}

type mergeState struct {
	cfg               Config
	in                Input
	src               []Source
	out               metadata.Movie
	warnings          []string
	used              []string
	locked            map[string]bool
	actorBlacklistSet map[string]struct{}
	transDeadline     time.Time
}

func newMerge(ctx context.Context, cfg Config, in Input, src []Source) *mergeState {
	m := &mergeState{
		cfg:               cfg,
		in:                in,
		src:               src,
		locked:            map[string]bool{},
		actorBlacklistSet: metadata.BuildActorBlacklistSet(cfg.ActorBlacklist),
	}
	if d, ok := ctx.Deadline(); ok {
		rem := time.Until(d)
		reserve := min(250*time.Millisecond, max(0, rem/4))
		if rem > 60*time.Millisecond && reserve < 60*time.Millisecond {
			reserve = 60 * time.Millisecond
		}
		if avail := rem - reserve; avail > 0 {
			m.transDeadline = time.Now().Add(avail)
		} else {
			m.transDeadline = time.Now().Add(time.Millisecond)
		}
	}
	for _, f := range cfg.LockedFields {
		if canon := metadata.NormalizeLockedField(f); canon != "" {
			m.locked[canon] = true
		}
	}
	if in.Existing != nil {
		for _, f := range in.Existing.LockedFields {
			if canon := metadata.NormalizeLockedField(f); canon != "" {
				m.locked[canon] = true
			}
		}
	}
	return m
}

// ordered returns sources ordered for the first configured field (or its priority group),
// falling back to the global priority order when none are configured.
func (m *mergeState) ordered(fields ...string) []Source {
	var list []string
	for _, field := range fields {
		f := strings.ToLower(strings.TrimSpace(field))
		if f == "" {
			continue
		}
		if l := m.cfg.FieldPriorities[f]; len(l) > 0 {
			list = l
			break
		}
		if g := fieldGroup[f]; g != "" {
			if l := m.cfg.FieldPriorities[g]; len(l) > 0 {
				list = l
				break
			}
		}
	}
	if len(list) == 0 {
		return m.src
	}
	out := slices.Clone(m.src)
	sort.SliceStable(out, func(i, j int) bool { return rankOf(list, out[i].Provider) < rankOf(list, out[j].Provider) })
	return out
}

func (m *mergeState) trace(t metadata.FieldTrace) { m.out.FieldTraces = append(m.out.FieldTraces, t) }

// applyLock returns true when the field is locked and an existing value was kept.
func (m *mergeState) applyLock(field string) bool {
	canon := metadata.NormalizeLockedField(field)
	if !m.locked[canon] && !m.locked[field] {
		return false
	}
	if m.in.Existing == nil {
		return false // nothing to preserve
	}
	copyField(field, &m.out, m.in.Existing)
	m.trace(metadata.FieldTrace{
		Field:         field,
		Provider:      m.in.Existing.Provider,
		OriginalValue: fieldString(field, m.in.Existing),
		Locked:        true,
		Reason:        "locked by user; existing value preserved",
	})
	return true
}

func (m *mergeState) run(ctx context.Context) {
	cfg := m.cfg
	top := m.src[0]
	seenUsed := map[string]bool{}
	m.out.Provider = top.Provider
	m.out.ID = top.Movie.ID
	m.out.SourceIDs = map[string]string{}
	for _, s := range m.src {
		if !seenUsed[s.Provider] {
			seenUsed[s.Provider] = true
			m.used = append(m.used, s.Provider)
		}
		if s.Movie.ID != "" {
			m.out.SourceIDs[s.Provider] = s.Movie.ID
		}
		for k, v := range s.Movie.SourceIDs {
			if _, ok := m.out.SourceIDs[k]; !ok {
				m.out.SourceIDs[k] = v
			}
		}
		m.warnings = append(m.warnings, s.Movie.Warnings...)
	}
	if len(m.out.SourceIDs) == 0 {
		m.out.SourceIDs = nil
	}

	// number
	if m.locked["number"] && m.in.Existing != nil && strings.TrimSpace(m.in.Existing.Number) != "" {
		m.out.Number = strings.TrimSpace(m.in.Existing.Number)
		m.out.OriginalNumber = firstNonEmpty(m.in.Existing.OriginalNumber, m.out.Number)
		m.trace(metadata.FieldTrace{
			Field:         "number",
			Provider:      m.in.Existing.Provider,
			OriginalValue: m.out.Number,
			Locked:        true,
			Reason:        "locked by user; existing value preserved",
		})
	} else {
		m.out.Number = top.Movie.Number
		m.out.OriginalNumber = top.Movie.OriginalNumber
		reason := "top-priority source number"
		if m.in.Identity.Canonical != "" {
			m.out.Number = m.in.Identity.Canonical
			m.out.OriginalNumber = m.in.Identity.Original
			reason = "canonical form of parsed number; verified against " + top.Provider
		} else if m.out.OriginalNumber == "" {
			m.out.OriginalNumber = top.Movie.Number
		}
		var numCands []metadata.FieldCandidate
		for _, s := range m.src {
			numCands = append(numCands, metadata.FieldCandidate{Provider: s.Provider, Value: s.Movie.Number, Score: float64(metadata.BestTier(s.Movie.Number, m.in.Identity))})
		}
		m.trace(metadata.FieldTrace{Field: "number", Provider: top.Provider, SourceURL: top.Movie.Homepage, OriginalValue: m.in.Identity.Original, Reason: reason, Candidates: numCands})
	}

	m.mergeTitle(ctx)
	m.mergeOriginalTitle()
	m.mergeSummary(ctx)
	for _, f := range plainStringFields {
		m.mergeString(f)
	}
	if !m.locked["release_date"] && m.locked["year"] && m.in.Existing != nil {
		if existingYear := yearPrefix4(m.in.Existing.ReleaseDate); existingYear != "" {
			if len(strings.TrimSpace(m.out.ReleaseDate)) >= 4 {
				m.out.ReleaseDate = existingYear + strings.TrimSpace(m.out.ReleaseDate)[4:]
			} else {
				m.out.ReleaseDate = existingYear
			}
			m.trace(metadata.FieldTrace{
				Field:         "year",
				Provider:      m.in.Existing.Provider,
				OriginalValue: existingYear,
				Locked:        true,
				Reason:        "locked by user; existing year preserved",
			})
		}
	}
	m.mergeInt("runtime")
	m.mergeFloat("score")
	m.mergeInt("votes")
	m.mergeActors()
	m.mergeActorAvatars()
	m.mergeTags()
	m.mergeFanart()
	if m.out.Actors == nil {
		m.out.Actors = []string{}
	}
	if m.out.Genres == nil {
		m.out.Genres = []string{}
	}
	if m.out.CoverURL == "" {
		m.out.CoverURL = firstNonEmpty(m.out.BigCoverURL, m.out.ThumbURL)
	}
	if m.out.ThumbURL == "" {
		m.out.ThumbURL = firstNonEmpty(m.out.CoverURL, m.out.BigThumbURL)
	}
	if m.out.Homepage == "" {
		m.out.Homepage = top.Movie.Homepage
	}

	locked := make([]string, 0, len(m.locked))
	for f := range m.locked {
		locked = append(locked, f)
	}
	sort.Strings(locked)
	m.out.LockedFields = locked
	m.out.Warnings = metadata.UniqueStrings(m.warnings)
	_ = cfg
}

func yearPrefix4(releaseDate string) string {
	s := strings.TrimSpace(releaseDate)
	if len(s) < 4 {
		return ""
	}
	y := s[:4]
	for i := 0; i < 4; i++ {
		if y[i] < '0' || y[i] > '9' {
			return ""
		}
	}
	return y
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// ---- individual fields --------------------------------------------------------------

func (m *mergeState) mergeString(field string) {
	if m.applyLock(field) {
		return
	}
	a := accessors[field]
	var cands []metadata.FieldCandidate
	var chosen *Source
	orderedSrc := m.ordered(field)
	for i, s := range orderedSrc {
		mv := s.Movie
		v := strings.TrimSpace(*a.s(&mv))
		if v == "" {
			continue
		}
		cands = append(cands, metadata.FieldCandidate{Provider: s.Provider, Value: v, Score: float64(len(m.src) - i)})
		if chosen == nil {
			c := orderedSrc[i]
			chosen = &c
		}
	}
	if chosen == nil {
		return
	}
	cm := chosen.Movie
	v := strings.TrimSpace(*a.s(&cm))
	*a.s(&m.out) = v
	reason := "highest-priority non-empty value"
	if len(cands) == 1 {
		reason = "only source with a value"
	}
	m.trace(metadata.FieldTrace{Field: field, Provider: chosen.Provider, SourceURL: chosen.Movie.Homepage, OriginalValue: v, Reason: reason, Candidates: cands})
}

func (m *mergeState) mergeInt(field string) {
	if m.applyLock(field) {
		return
	}
	a := accessors[field]
	var cands []metadata.FieldCandidate
	chosen := -1
	for i, s := range m.ordered(field) {
		mv := s.Movie
		v := *a.i(&mv)
		if v <= 0 {
			continue
		}
		cands = append(cands, metadata.FieldCandidate{Provider: s.Provider, Value: strconv.Itoa(v)})
		if chosen < 0 {
			chosen = i
			*a.i(&m.out) = v
			m.trace(metadata.FieldTrace{Field: field, Provider: s.Provider, SourceURL: s.Movie.Homepage, OriginalValue: strconv.Itoa(v), Reason: "highest-priority non-empty value"})
		}
	}
	if chosen >= 0 {
		m.out.FieldTraces[len(m.out.FieldTraces)-1].Candidates = cands
	}
}

func (m *mergeState) mergeFloat(field string) {
	if m.applyLock(field) {
		return
	}
	a := accessors[field]
	var cands []metadata.FieldCandidate
	chosen := false
	for _, s := range m.ordered(field) {
		mv := s.Movie
		v := *a.f(&mv)
		if v <= 0 {
			continue
		}
		cands = append(cands, metadata.FieldCandidate{Provider: s.Provider, Value: strconv.FormatFloat(v, 'f', -1, 64)})
		if !chosen {
			chosen = true
			*a.f(&m.out) = v
			m.trace(metadata.FieldTrace{Field: field, Provider: s.Provider, SourceURL: s.Movie.Homepage, OriginalValue: strconv.FormatFloat(v, 'f', -1, 64), Reason: "highest-priority non-empty value"})
		}
	}
	if chosen {
		m.out.FieldTraces[len(m.out.FieldTraces)-1].Candidates = cands
	}
}

func (m *mergeState) translateCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := m.cfg.TranslateTimeout
	if !m.transDeadline.IsZero() {
		rem := time.Until(m.transDeadline)
		if rem <= 0 {
			rem = time.Millisecond
		}
		if rem < timeout {
			timeout = rem
		}
	}
	return context.WithTimeout(ctx, timeout)
}

func (m *mergeState) mergeTitle(ctx context.Context) {
	if m.applyLock("title") {
		if m.in.Existing != nil {
			m.out.TranslatedTitle = m.in.Existing.TranslatedTitle
			if strings.TrimSpace(m.out.Title) == "" && strings.TrimSpace(m.out.TranslatedTitle) != "" {
				m.out.Title = m.out.TranslatedTitle
			}
		}
		return
	}
	var cands []metadata.FieldCandidate
	var chosen *Source
	for _, s := range m.ordered("title") {
		s := s
		t := firstNonEmpty(s.Movie.Title, s.Movie.OriginalTitle)
		if t == "" {
			continue
		}
		cands = append(cands, metadata.FieldCandidate{Provider: s.Provider, Value: t})
		if chosen == nil {
			chosen = &s
		}
	}
	if chosen == nil {
		return
	}
	titleVal := firstNonEmpty(chosen.Movie.Title, chosen.Movie.OriginalTitle)
	tr := metadata.FieldTrace{Field: "title", Provider: chosen.Provider, SourceURL: chosen.Movie.Homepage, OriginalValue: titleVal, Reason: "highest-priority non-empty value", Candidates: cands}
	m.out.Title = titleVal
	if chosen.Movie.TranslatedTitle != "" {
		m.out.TranslatedTitle = chosen.Movie.TranslatedTitle
		m.out.Title = chosen.Movie.TranslatedTitle
		tr.TranslatedValue = chosen.Movie.TranslatedTitle
		tr.Reason += "; translation supplied by source"
	} else if m.cfg.Translator != nil && m.cfg.Translator.Enabled() {
		translateInput := firstNonEmpty(chosen.Movie.OriginalTitle, chosen.Movie.Title)
		tctx, cancel := m.translateCtx(ctx)
		translated, err := m.cfg.Translator.TranslateTitle(tctx, translateInput, m.in.actorsHint(m.src))
		cancel()
		switch {
		case err != nil:
			m.warnings = append(m.warnings, "title translation failed: "+err.Error())
		case strings.TrimSpace(translated) != "" && translated != translateInput:
			m.out.TranslatedTitle = strings.TrimSpace(translated)
			m.out.Title = m.out.TranslatedTitle
			tr.TranslatedValue = m.out.TranslatedTitle
			tr.Reason += "; translated"
		}
	}
	m.trace(tr)
}

func (m *mergeState) mergeOriginalTitle() {
	if m.applyLock("original_title") {
		return
	}
	var cands []metadata.FieldCandidate
	var chosen *Source
	for _, s := range m.ordered("original_title", "title") {
		s := s
		t := firstNonEmpty(s.Movie.OriginalTitle, s.Movie.Title)
		if t == "" {
			continue
		}
		cands = append(cands, metadata.FieldCandidate{Provider: s.Provider, Value: t})
		if chosen == nil {
			chosen = &s
		}
	}
	if chosen == nil {
		return
	}
	orig := firstNonEmpty(chosen.Movie.OriginalTitle, chosen.Movie.Title)
	m.out.OriginalTitle = orig
	reason := "highest-priority non-empty value"
	if len(cands) == 1 {
		reason = "only source with a value"
	}
	m.trace(metadata.FieldTrace{Field: "original_title", Provider: chosen.Provider, SourceURL: chosen.Movie.Homepage, OriginalValue: orig, Reason: reason, Candidates: cands})
}

func (m *mergeState) mergeSummary(ctx context.Context) {
	if m.applyLock("summary") {
		if m.in.Existing != nil {
			m.out.OriginalSummary = firstNonEmpty(m.in.Existing.OriginalSummary, m.in.Existing.Summary)
			m.out.TranslatedSummary = m.in.Existing.TranslatedSummary
			if strings.TrimSpace(m.out.Summary) == "" && strings.TrimSpace(m.out.TranslatedSummary) != "" {
				m.out.Summary = m.out.TranslatedSummary
			}
		}
		return
	}
	var cands []metadata.FieldCandidate
	var chosen *Source
	for _, s := range m.ordered("summary", "plot") {
		s := s
		t := firstNonEmpty(s.Movie.OriginalSummary, s.Movie.Summary)
		if t == "" {
			continue
		}
		cands = append(cands, metadata.FieldCandidate{Provider: s.Provider, Value: t})
		if chosen == nil {
			chosen = &s
		}
	}
	if chosen == nil {
		return
	}
	original := firstNonEmpty(chosen.Movie.OriginalSummary, chosen.Movie.Summary)
	tr := metadata.FieldTrace{Field: "summary", Provider: chosen.Provider, SourceURL: chosen.Movie.Homepage, OriginalValue: original, Reason: "highest-priority non-empty value", Candidates: cands}
	m.out.OriginalSummary = original
	m.out.Summary = original
	if chosen.Movie.TranslatedSummary != "" {
		m.out.TranslatedSummary = chosen.Movie.TranslatedSummary
		m.out.Summary = chosen.Movie.TranslatedSummary
		tr.TranslatedValue = chosen.Movie.TranslatedSummary
	} else if m.cfg.Translator != nil && m.cfg.Translator.Enabled() {
		tctx, cancel := m.translateCtx(ctx)
		translated, err := m.cfg.Translator.TranslateSummary(tctx, original, m.in.actorsHint(m.src))
		cancel()
		switch {
		case err != nil:
			m.warnings = append(m.warnings, "summary translation failed: "+err.Error())
		case strings.TrimSpace(translated) != "" && translated != original:
			m.out.TranslatedSummary = strings.TrimSpace(translated)
			m.out.Summary = m.out.TranslatedSummary
			tr.TranslatedValue = m.out.TranslatedSummary
			tr.Reason += "; translated"
		}
	}
	m.trace(tr)
}

// actorsHint returns the alias-mapped actor names of the best source for translation protection.
func (in Input) actorsHint(src []Source) []string {
	var out []string
	for _, s := range src {
		out = append(out, s.Movie.Actors...)
	}
	return metadata.FilterKnownJAVMaleActors(metadata.UniqueStrings(out))
}

func (m *mergeState) isBlockedActor(name string) bool {
	return metadata.IsKnownJAVMaleActor(name) || metadata.IsActorBlacklisted(name, m.actorBlacklistSet)
}

func isGenderlessActorProvider(provider string) bool {
	switch strings.ToUpper(strings.TrimSpace(provider)) {
	case "AVBASE", "MGS", "LOCAL_NFO":
		return true
	default:
		return false
	}
}

func (m *mergeState) filterAndAliasActors(raw []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, a := range raw {
		if m.isBlockedActor(a) {
			continue
		}
		n := applyAlias(m.cfg.ActorAliasMap, a)
		if n == "" || m.isBlockedActor(n) || seen[strings.ToLower(n)] {
			continue
		}
		seen[strings.ToLower(n)] = true
		out = append(out, n)
	}
	return out
}

func (m *mergeState) filterActorsForProvider(provider string, raw []string) []string {
	filtered := m.filterAndAliasActors(raw)
	if m.cfg.ActressChecker == nil || len(filtered) < 2 || !isGenderlessActorProvider(provider) {
		return filtered
	}
	matched := make([]string, 0, len(filtered))
	for _, name := range filtered {
		if m.cfg.ActressChecker(name) {
			matched = append(matched, name)
		}
	}
	if len(matched) == 0 {
		return filtered
	}
	return matched
}

func (m *mergeState) mergeActors() {
	if m.applyLock("actors") {
		return
	}
	var cands []metadata.FieldCandidate
	var chosen *Source
	var chosenActors []string
	for _, s := range m.ordered("actors") {
		s := s
		filtered := m.filterActorsForProvider(s.Provider, s.Movie.Actors)
		if len(filtered) == 0 {
			continue
		}
		cands = append(cands, metadata.FieldCandidate{Provider: s.Provider, Value: strings.Join(filtered, ", ")})
		if chosen == nil {
			chosen = &s
			chosenActors = filtered
		}
	}
	if chosen == nil {
		return
	}
	m.out.Actors = chosenActors
	reason := "highest-priority non-empty actor list"
	if len(m.cfg.ActorAliasMap) > 0 {
		reason += "; actor aliases applied"
	}
	m.trace(metadata.FieldTrace{Field: "actors", Provider: chosen.Provider, SourceURL: chosen.Movie.Homepage, OriginalValue: strings.Join(chosen.Movie.Actors, ", "), Reason: reason, Candidates: cands})
}

func (m *mergeState) mergeActorAvatars() {
	out := make(map[string]string)
	seen := make(map[string]bool)
	add := func(rawName, rawURL string) {
		u := strings.TrimSpace(rawURL)
		if u == "" {
			return
		}
		if m.isBlockedActor(rawName) {
			return
		}
		name := applyAlias(m.cfg.ActorAliasMap, rawName)
		if name == "" || m.isBlockedActor(name) {
			return
		}
		key := strings.ToLower(name)
		if seen[key] {
			return
		}
		seen[key] = true
		out[name] = u
	}

	if m.locked["actors"] && m.in.Existing != nil && len(m.in.Existing.ActorAvatars) > 0 {
		keys := make([]string, 0, len(m.in.Existing.ActorAvatars))
		for k := range m.in.Existing.ActorAvatars {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			add(k, m.in.Existing.ActorAvatars[k])
		}
	}

	for _, s := range m.ordered("actors") {
		if len(s.Movie.ActorAvatars) == 0 {
			continue
		}
		keys := make([]string, 0, len(s.Movie.ActorAvatars))
		for k := range s.Movie.ActorAvatars {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			add(k, s.Movie.ActorAvatars[k])
		}
	}
	if len(out) > 0 {
		m.out.ActorAvatars = out
	}
}

func (m *mergeState) mergeTags() {
	lockedG, lockedT := m.locked["genres"], m.locked["tags"]
	if lockedG {
		m.applyLock("genres")
	}
	if lockedT {
		m.applyLock("tags")
	}
	if lockedG && lockedT && m.in.Existing != nil {
		return
	}
	black := map[string]bool{}
	for _, t := range m.cfg.TagBlacklist {
		black[strings.ToLower(strings.TrimSpace(t))] = true
	}
	var cands []metadata.FieldCandidate
	seen := map[string]bool{}
	var out []string
	var firstProvider, firstURL string
	for _, s := range m.ordered("genres", "tags") {
		var raw []string
		raw = append(raw, s.Movie.Genres...)
		raw = append(raw, s.Movie.Tags...)
		if len(raw) == 0 {
			continue
		}
		cands = append(cands, metadata.FieldCandidate{Provider: s.Provider, Value: strings.Join(raw, ", ")})
		if firstProvider == "" {
			firstProvider, firstURL = s.Provider, s.Movie.Homepage
		}
		for _, t := range raw {
			n := applyAlias(m.cfg.TagAliasMap, t)
			k := strings.ToLower(n)
			if n == "" || black[k] || black[strings.ToLower(strings.TrimSpace(t))] || seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, n)
		}
	}
	if len(cands) == 0 {
		return
	}
	if !(lockedG && m.in.Existing != nil) {
		m.out.Genres = slices.Clone(out)
		m.trace(metadata.FieldTrace{Field: "genres", Provider: firstProvider, SourceURL: firstURL, Reason: fmt.Sprintf("union of %d sources; tag aliases/blacklist applied", len(cands)), Candidates: cands})
	}
	if !(lockedT && m.in.Existing != nil) {
		m.out.Tags = slices.Clone(out)
		m.trace(metadata.FieldTrace{Field: "tags", Provider: firstProvider, SourceURL: firstURL, Reason: "same filtered union as genres"})
	}
}

func (m *mergeState) mergeFanart() {
	if m.applyLock("extra_fanart") {
		return
	}
	seen := map[string]bool{}
	var out []string
	var cands []metadata.FieldCandidate
	first := ""
	for _, s := range m.ordered("extra_fanart", "fanart") {
		if len(s.Movie.ExtraFanart) == 0 {
			continue
		}
		if first == "" {
			first = s.Provider
		}
		cands = append(cands, metadata.FieldCandidate{Provider: s.Provider, Value: fmt.Sprintf("%d images", len(s.Movie.ExtraFanart))})
		for _, u := range s.Movie.ExtraFanart {
			u = strings.TrimSpace(u)
			if u == "" || seen[u] || len(out) >= m.cfg.MaxExtraFanart {
				continue
			}
			seen[u] = true
			out = append(out, u)
		}
	}
	if len(out) == 0 {
		return
	}
	m.out.ExtraFanart = out
	m.trace(metadata.FieldTrace{Field: "extra_fanart", Provider: first, Reason: fmt.Sprintf("union of %d sources, capped at %d", len(cands), m.cfg.MaxExtraFanart), Candidates: cands})
}
