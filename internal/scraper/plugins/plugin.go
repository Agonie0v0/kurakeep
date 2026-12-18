package plugins

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
)

var (
	_ providers.Provider    = (*provider)(nil)
	_ providers.URLProvider = (*provider)(nil)
)

type provider struct {
	c        *compiled
	name     string
	box      *sandbox
	baseVars map[string]string // api_key / api_secret
}

// New validates cfg and builds a sandboxed provider. Name() is strings.ToUpper(cfg.ID).
// HTTP goes through opts.HTTP (a *http.Client is copied so its redirect policy can be
// replaced by the sandbox's); nil builds a private-address-guarded default client.
func New(cfg Config, opts providers.Options) (providers.Provider, error) {
	c, err := compile(cfg, opts)
	if err != nil {
		return nil, err
	}
	vars := map[string]string{"api_key": opts.APIKey, "api_secret": opts.APISecret}
	return &provider{c: c, name: strings.ToUpper(c.id), box: newSandbox(c, opts, vars), baseVars: vars}, nil
}

func (p *provider) Name() string { return p.name }

// CloseIdleConnections releases idle HTTP connections held by the sandbox client.
func (p *provider) CloseIdleConnections() {
	if p != nil && p.box != nil {
		p.box.CloseIdleConnections()
	}
}

// MatchURL implements providers.URLProvider using the detail_url template.
func (p *provider) MatchURL(raw string) (string, bool) {
	if p.c.detailRe == nil {
		return "", false
	}
	m := p.c.detailRe.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil || m[1] == "" {
		return "", false
	}
	var id string
	var err error
	if p.c.idInQuery {
		id, err = url.QueryUnescape(m[1])
	} else {
		id, err = url.PathUnescape(m[1])
	}
	if err != nil || id == "" {
		return "", false
	}
	return id, true
}

func (p *provider) vars(extra map[string]string) map[string]string {
	m := map[string]string{}
	for k, v := range p.baseVars {
		m[k] = v
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}

func queryVars(q providers.Query) map[string]string {
	number := firstNonEmpty(q.Number, q.Identity.Canonical, q.Identity.Original, q.Text)
	canonical := firstNonEmpty(q.Identity.Canonical, number)
	var alias string
	if len(q.Identity.QueryAliases) > 0 {
		alias = q.Identity.QueryAliases[0]
	}
	return map[string]string{
		"number": number, "canonical": canonical,
		"alias": firstNonEmpty(alias, canonical), "text": firstNonEmpty(q.Text, number),
	}
}

// homepage returns the public detail URL unless the template carries secrets.
func (p *provider) homepage(id string) string {
	t := p.c.cfg.DetailURL
	if t == "" || templateUses(t, "api_key") || templateUses(t, "api_secret") {
		return ""
	}
	return renderURL(t, map[string]string{"id": id})
}

// ---- Search -----------------------------------------------------------------

func (p *provider) Search(ctx context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
	qv := queryVars(q)
	if qv["number"] == "" {
		return nil, nil
	}
	se := p.box.newSession(ctx)
	defer se.close()
	if p.c.script != nil {
		return p.scriptSearch(se, q, qv)
	}
	return p.jsonSearch(se, q, qv)
}

func (p *provider) jsonSearch(se *session, q providers.Query, qv map[string]string) ([]metadata.SearchCandidate, error) {
	cfg := p.c.cfg
	if strings.TrimSpace(cfg.SearchURL) == "" {
		id := firstNonEmpty(qv["canonical"], qv["number"])
		return []metadata.SearchCandidate{{ID: id, Number: qv["number"], Provider: p.name, Homepage: p.homepage(id)}}, nil
	}
	variants := []map[string]string{p.vars(qv)}
	if templateUses(cfg.SearchURL, "alias") || templateUses(cfg.Body, "alias") {
		variants = nil
		for _, a := range metadata.UniqueStrings(append([]string{}, q.Identity.QueryAliases...)) {
			if len(variants) >= 3 {
				break
			}
			v := p.vars(qv)
			v["alias"] = a
			variants = append(variants, v)
		}
		if len(variants) == 0 {
			variants = []map[string]string{p.vars(qv)}
		}
	}
	var lastErr error
	succeeded := false
	for _, vars := range variants {
		resp, err := se.do(p.c.method, renderURL(cfg.SearchURL, vars), renderForm(cfg.Body, vars))
		if err != nil {
			if errors.Is(err, metadata.ErrNotFound) {
				succeeded = true
				continue
			}
			lastErr = err
			if errors.Is(err, ErrRequestLimit) || se.ctx.Err() != nil {
				break
			}
			continue
		}
		cands, err := p.parseHits(resp, vars)
		if err != nil {
			lastErr = err
			continue
		}
		succeeded = true
		if len(cands) > 0 {
			return cands, nil
		}
	}
	if !succeeded && lastErr != nil {
		return nil, lastErr
	}
	return nil, nil
}

func (p *provider) parseHits(resp *response, vars map[string]string) ([]metadata.SearchCandidate, error) {
	c := &evalCtx{raw: string(resp.Body), vars: vars}
	var hits []*evalCtx
	doc, derr := c.doc()
	switch {
	case len(p.c.resultsPath) > 0:
		if derr != nil {
			return nil, derr
		}
		res := evalPath(doc, p.c.resultsPath)
		if len(res) == 1 {
			if arr, ok := res[0].([]any); ok {
				res = arr
			}
		}
		for _, r := range res {
			if r != nil {
				hits = append(hits, hitCtx(r, vars))
			}
		}
	case derr == nil:
		if arr, ok := doc.([]any); ok {
			for _, r := range arr {
				hits = append(hits, hitCtx(r, vars))
			}
		} else {
			hits = append(hits, hitCtx(doc, vars))
		}
	default:
		hits = append(hits, &evalCtx{raw: c.raw, vars: vars})
	}
	var out []metadata.SearchCandidate
	for _, h := range hits {
		if len(out) >= maxSearchHits {
			break
		}
		vals, err := p.c.searchRules.eval(h)
		if err != nil {
			return nil, err
		}
		if cand, ok := p.candidate(vals, resp.URL); ok {
			out = append(out, cand)
		}
	}
	return out, nil
}

func hitCtx(hit any, vars map[string]string) *evalCtx {
	return &evalCtx{raw: marshalString(hit), parsed: true, docV: hit, vars: vars}
}

func joinVals(v []string) string { return strings.Join(v, ", ") }

func absList(base string, vals []string) []string {
	var out []string
	for _, v := range vals {
		if u := absURL(base, v); u != "" {
			out = append(out, u)
		}
	}
	return out
}

func (p *provider) candidate(v map[string][]string, base string) (metadata.SearchCandidate, bool) {
	id := joinVals(v["id"])
	if id == "" {
		return metadata.SearchCandidate{}, false
	}
	cand := metadata.SearchCandidate{
		ID: id, Number: joinVals(v["number"]), Title: joinVals(v["title"]), Provider: p.name,
		Homepage:    firstNonEmpty(absURL(base, joinVals(v["homepage"])), p.homepage(id)),
		ThumbURL:    absURL(base, joinVals(v["thumb_url"])),
		CoverURL:    absURL(base, joinVals(v["cover_url"])),
		PosterURL:   absURL(base, joinVals(v["poster_url"])),
		Score:       parseScore(joinVals(v["score"])),
		Actors:      append([]string{}, v["actors"]...),
		ReleaseDate: normalizeDate(joinVals(v["release_date"])),
	}
	return cand, true
}

func (p *provider) scriptSearch(se *session, q providers.Query, qv map[string]string) ([]metadata.SearchCandidate, error) {
	aliases := []any{}
	for _, a := range q.Identity.QueryAliases {
		aliases = append(aliases, a)
	}
	res, err := p.c.script.run(se, "search", map[string]any{
		"number": qv["number"], "canonical": qv["canonical"], "alias": qv["alias"],
		"text": qv["text"], "aliases": aliases,
	})
	if err != nil {
		return nil, err
	}
	var out []metadata.SearchCandidate
	for _, v := range res.candidates {
		if cand, ok := p.candidate(v, res.baseURL); ok {
			out = append(out, cand)
		}
	}
	return out, nil
}

// ---- GetMovie ---------------------------------------------------------------

func (p *provider) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("plugin: empty id")
	}
	se := p.box.newSession(ctx)
	defer se.close()
	var (
		vals map[string][]string
		base string
	)
	if p.c.script != nil {
		res, err := p.c.script.run(se, "detail", map[string]any{"id": id})
		if err != nil {
			return nil, err
		}
		vals, base = res.movie, res.baseURL
	} else {
		vars := p.vars(map[string]string{"id": id})
		resp, err := se.do(p.c.method, renderURL(p.c.cfg.DetailURL, vars), renderForm(p.c.cfg.Body, vars))
		if err != nil {
			return nil, err
		}
		vals, err = p.c.detailRules.eval(&evalCtx{raw: string(resp.Body), vars: vars})
		if err != nil {
			return nil, err
		}
		base = resp.URL
	}
	m := p.movie(id, vals, base)
	if m.Title == "" {
		return nil, fmt.Errorf("plugin %s: no title extracted for %q: %w", p.name, id, metadata.ErrNotFound)
	}
	return m, nil
}

func (p *provider) movie(id string, v map[string][]string, base string) *metadata.Movie {
	str := func(f string) string { return joinVals(v[f]) }
	u := func(f string) string { return absURL(base, str(f)) }
	mid := firstNonEmpty(str("id"), id)
	m := &metadata.Movie{
		ID: mid, Number: str("number"), Title: str("title"), Summary: str("summary"), Provider: p.name,
		Homepage: firstNonEmpty(u("homepage"), p.homepage(mid)), Director: str("director"),
		Actors: append([]string{}, v["actors"]...), Maker: str("maker"), Label: str("label"), Series: str("series"),
		Genres: append([]string{}, v["genres"]...), Tags: v["tags"],
		Score: parseScore(str("score")), Runtime: parseRuntime(str("runtime")),
		ReleaseDate: normalizeDate(str("release_date")),
		CoverURL:    u("cover_url"), ThumbURL: u("thumb_url"), PosterURL: u("poster_url"),
		ExtraFanart: absList(base, v["extra_fanart"]), TrailerURL: u("trailer_url"),
		SourceIDs: map[string]string{p.name: mid},
	}
	return m
}
