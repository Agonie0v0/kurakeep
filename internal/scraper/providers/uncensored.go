package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// Site keys of the UNCENSORED family.
const (
	uncSitePondo  = "1pondo"
	uncSiteCarib  = "caribbeancom"
	uncSite10Mu   = "10musume"
	uncSitePaco   = "pacopacomama"
	uncSiteHeyzo  = "heyzo"
	uncNameFamily = "UNCENSORED"
)

var uncDefaultRoots = map[string]string{
	uncSitePondo: "https://www.1pondo.tv",
	uncSiteCarib: "https://www.caribbeancom.com",
	uncSite10Mu:  "https://www.10musume.com",
	uncSitePaco:  "https://www.pacopacomama.com",
	uncSiteHeyzo: "https://www.heyzo.com",
}

var uncSiteMaker = map[string]string{
	uncSitePondo: "一本道",
	uncSiteCarib: "カリビアンコム",
	uncSite10Mu:  "天然むすめ",
	uncSitePaco:  "パコパコママ",
	uncSiteHeyzo: "HEYZO",
}

var (
	uncDateCodeRe = regexp.MustCompile(`(?:^|\D)(\d{6})[-_](\d{2,3})(?:\D|$)`)
	uncHeyzoRe    = regexp.MustCompile(`(?i)HEYZO[-_\s]*(\d{3,4})`)
	uncDigitsRe   = regexp.MustCompile(`^\d{3,4}$`)
	uncHMSRe      = regexp.MustCompile(`(\d{1,2}):(\d{2}):(\d{2})`)
	uncHeyzoURLRe = regexp.MustCompile(`^/moviepages/(\d{3,4})/`)
	uncMovieURLRe = regexp.MustCompile(`^/movies/(\d{6}[-_]\d{2,3})/?`)
	uncCaribURLRe = regexp.MustCompile(`^/moviepages/(\d{6}[-_]\d{2,3})/`)
)

func init() {
	Register(uncNameFamily, func(o Options) Provider { return NewUncensored(o) })
	for _, s := range []struct{ name, site string }{
		{"1PONDO", uncSitePondo},
		{"CARIBBEANCOM", uncSiteCarib},
		{"HEYZO", uncSiteHeyzo},
		{"10MUSUME", uncSite10Mu},
		{"PACOPACOMAMA", uncSitePaco},
	} {
		name, site := s.name, s.site
		Register(name, func(o Options) Provider { return NewUncensoredSite(name, site, o) })
	}
}

// Uncensored scrapes 1Pondo / Caribbeancom / 10musume / Pacopacomama / HEYZO.
type Uncensored struct {
	*Base
	site string // forced site ("" = route by number shape)
}

// NewUncensored builds the routing provider (Name "UNCENSORED").
func NewUncensored(opts Options) *Uncensored { return NewUncensoredSite(uncNameFamily, "", opts) }

// NewUncensoredSite builds a family member under name pinned to site ("" = auto).
// Options.Extra["site"] overrides site.
func NewUncensoredSite(name, site string, opts Options) *Uncensored {
	if s := uncNormSite(opts.Extra["site"]); s != "" {
		site = s
	}
	return &Uncensored{Base: NewBase(name, uncDefaultRoots[uncSitePondo], opts), site: site}
}

func uncNormSite(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "1pondo", "ippondo", "pondo":
		return uncSitePondo
	case "caribbeancom", "carib", "caribbean":
		return uncSiteCarib
	case "10musume", "musume":
		return uncSite10Mu
	case "pacopacomama", "paco":
		return uncSitePaco
	case "heyzo":
		return uncSiteHeyzo
	}
	return ""
}

func (p *Uncensored) siteRoot(site string) string {
	if strings.TrimSpace(p.Opts.BaseURL) != "" {
		return p.Root
	}
	return uncDefaultRoots[site]
}

// uncCode normalises raw code for the site.
func uncCode(site, a, b string) string {
	switch site {
	case uncSiteCarib:
		return a + "-" + b
	case uncSiteHeyzo:
		for len(a) < 4 {
			a = "0" + a
		}
		return a
	}
	return a + "_" + b
}

// uncDisplayNumber renders the Number returned to callers.
func uncDisplayNumber(site, code string) string {
	if site == uncSiteHeyzo {
		return "HEYZO-" + code
	}
	return strings.ReplaceAll(code, "_", "-")
}

type uncTarget struct{ site, code string }

// uncPlan lists the (site, code) pairs to try for the query terms.
func (p *Uncensored) uncPlan(terms []string) []uncTarget {
	for _, t := range terms {
		t = strings.TrimSpace(t)
		if m := uncHeyzoRe.FindStringSubmatch(t); m != nil {
			if p.site == "" || p.site == uncSiteHeyzo {
				return []uncTarget{{uncSiteHeyzo, uncCode(uncSiteHeyzo, m[1], "")}}
			}
			continue
		}
		if m := uncDateCodeRe.FindStringSubmatch(t); m != nil {
			switch p.site {
			case "":
				return []uncTarget{
					{uncSitePondo, uncCode(uncSitePondo, m[1], m[2])},
					{uncSiteCarib, uncCode(uncSiteCarib, m[1], m[2])},
				}
			case uncSiteHeyzo:
				continue
			default:
				return []uncTarget{{p.site, uncCode(p.site, m[1], m[2])}}
			}
		}
		if p.site == uncSiteHeyzo && uncDigitsRe.MatchString(t) {
			return []uncTarget{{uncSiteHeyzo, uncCode(uncSiteHeyzo, t, "")}}
		}
	}
	return nil
}

// Search routes by number shape and returns the first site that knows the work.
func (p *Uncensored) Search(ctx context.Context, q Query) ([]metadata.SearchCandidate, error) {
	plan := p.uncPlan(q.Terms())
	var firstErr error
	for _, tg := range plan {
		m, err := p.fetch(ctx, tg.site, tg.code)
		if err != nil {
			if errors.Is(err, metadata.ErrNotFound) {
				continue
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		return []metadata.SearchCandidate{m.ToCandidate()}, nil
	}
	return nil, firstErr
}

// GetMovie fetches "site:code" ids (a bare code is routed by shape).
func (p *Uncensored) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	id = strings.TrimSpace(id)
	if i := strings.Index(id, ":"); i > 0 {
		site := uncNormSite(id[:i])
		code := strings.TrimSpace(id[i+1:])
		if site == "" || code == "" {
			return nil, fmt.Errorf("%s: invalid id %q: %w", p.Name(), id, metadata.ErrNotFound)
		}
		return p.fetch(ctx, site, code)
	}
	plan := p.uncPlan([]string{id})
	if len(plan) == 0 {
		return nil, fmt.Errorf("%s: invalid id %q: %w", p.Name(), id, metadata.ErrNotFound)
	}
	var lastErr error
	for _, tg := range plan {
		m, err := p.fetch(ctx, tg.site, tg.code)
		if err == nil {
			return m, nil
		}
		lastErr = err
		if !errors.Is(err, metadata.ErrNotFound) {
			return nil, err
		}
	}
	return nil, lastErr
}

func hostMatchesDomain(host, domain string) bool {
	return host == domain || strings.HasSuffix(host, "."+domain)
}

// MatchURL implements URLProvider.
func (p *Uncensored) MatchURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", false
	}
	h := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	var site, id string
	switch {
	case hostMatchesDomain(h, "1pondo.tv"):
		if m := uncMovieURLRe.FindStringSubmatch(u.Path); m != nil {
			site, id = uncSitePondo, uncSitePondo+":"+strings.ReplaceAll(m[1], "-", "_")
		}
	case hostMatchesDomain(h, "10musume.com"):
		if m := uncMovieURLRe.FindStringSubmatch(u.Path); m != nil {
			site, id = uncSite10Mu, uncSite10Mu+":"+strings.ReplaceAll(m[1], "-", "_")
		}
	case hostMatchesDomain(h, "pacopacomama.com"):
		if m := uncMovieURLRe.FindStringSubmatch(u.Path); m != nil {
			site, id = uncSitePaco, uncSitePaco+":"+strings.ReplaceAll(m[1], "-", "_")
		}
	case hostMatchesDomain(h, "caribbeancom.com"):
		if m := uncCaribURLRe.FindStringSubmatch(u.Path); m != nil {
			site, id = uncSiteCarib, uncSiteCarib+":"+strings.ReplaceAll(m[1], "_", "-")
		}
	case hostMatchesDomain(h, "heyzo.com"):
		if m := uncHeyzoURLRe.FindStringSubmatch(u.Path); m != nil {
			site, id = uncSiteHeyzo, uncSiteHeyzo+":"+uncCode(uncSiteHeyzo, m[1], "")
		}
	}
	if site == "" || (p.site != "" && p.site != site) {
		return "", false
	}
	return id, true
}

func (p *Uncensored) fetch(ctx context.Context, site, code string) (*metadata.Movie, error) {
	root := p.siteRoot(site)
	if root == "" {
		return nil, fmt.Errorf("%s: unknown site %q: %w", p.Name(), site, metadata.ErrNotFound)
	}
	var m *metadata.Movie
	var err error
	switch site {
	case uncSitePondo, uncSite10Mu, uncSitePaco:
		code = strings.ReplaceAll(code, "-", "_")
		m, err = p.fetchJSON(ctx, site, code, root)
	case uncSiteCarib:
		code = strings.ReplaceAll(code, "_", "-")
		m, err = p.fetchCarib(ctx, code, root)
	case uncSiteHeyzo:
		m, err = p.fetchHeyzo(ctx, code, root)
	default:
		return nil, fmt.Errorf("%s: unknown site %q: %w", p.Name(), site, metadata.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	id := site + ":" + code
	m.ID = id
	m.Number = uncDisplayNumber(site, code)
	m.OriginalNumber = m.Number
	m.Provider = p.Name()
	m.SourceIDs = map[string]string{p.Name(): id}
	if m.Maker == "" {
		m.Maker = uncSiteMaker[site]
	}
	if m.Label == "" {
		m.Label = m.Maker
	}
	if m.OriginalTitle == "" {
		m.OriginalTitle = m.Title
	}
	if m.OriginalSummary == "" {
		m.OriginalSummary = m.Summary
	}
	if m.Actors == nil {
		m.Actors = []string{}
	}
	if m.Genres == nil {
		m.Genres = []string{}
	}
	if len(m.Genres) > 0 && len(m.Tags) == 0 {
		m.Tags = append([]string(nil), m.Genres...)
	}
	return m, nil
}

// ---- 1Pondo / 10musume / Pacopacomama JSON ---------------------------------------

type uncJSON struct {
	Title       string   `json:"Title"`
	Desc        string   `json:"Desc"`
	Actor       string   `json:"Actor"`
	ActressesJa []string `json:"ActressesJa"`
	UCNAME      []string `json:"UCNAME"`
	Release     string   `json:"Release"`
	Duration    any      `json:"Duration"`
	ThumbHigh   string   `json:"ThumbHigh"`
	ThumbMed    string   `json:"ThumbMed"`
	ThumbUltra  string   `json:"ThumbUltra"`
	MovieThumb  string   `json:"MovieThumb"`
	Series      string   `json:"Series"`
	Rating      any      `json:"Rating"`
	AvgRating   any      `json:"AvgRating"`
	SampleFiles []struct {
		URL string `json:"URL"`
	} `json:"SampleFiles"`
}

func uncAnyFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	}
	return 0
}

func (p *Uncensored) fetchJSON(ctx context.Context, site, code, root string) (*metadata.Movie, error) {
	jsonURL := root + "/dyn/phpauto/movie_details/movie_id/" + code + ".json"
	body, err := p.Get(ctx, jsonURL, map[string]string{"Accept": "application/json"})
	if err != nil {
		return nil, err
	}
	var j uncJSON
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(body, []byte("\xef\xbb\xbf")))
	if err := json.Unmarshal(trimmed, &j); err != nil {
		if bytes.HasPrefix(trimmed, []byte("<")) {
			if herr := checkHTMLBodyError(trimmed, jsonURL); herr != nil {
				return nil, herr
			}
		}
		return nil, fmt.Errorf("%s: parse json %s: %w", p.Name(), code, err)
	}
	if strings.TrimSpace(j.Title) == "" {
		return nil, fmt.Errorf("%s %s:%s: %w", p.Name(), site, code, metadata.ErrNotFound)
	}
	m := &metadata.Movie{
		Title:       CleanText(j.Title),
		Summary:     CleanText(j.Desc),
		ReleaseDate: NormDate(j.Release),
		Series:      CleanText(j.Series),
		Score:       uncAnyFloat(firstAny(j.AvgRating, j.Rating)),
	}
	m.Homepage = root + "/movies/" + code + "/"
	actors := j.ActressesJa
	if len(actors) == 0 {
		actors = SplitNames(j.Actor)
	}
	m.Actors = metadata.UniqueStrings(actors)
	m.Genres = metadata.UniqueStrings(j.UCNAME)
	if d := uncAnyFloat(j.Duration); d > 0 {
		m.Runtime = int(d+30) / 60
	}
	m.CoverURL = AbsURL(root, FirstNonEmpty(j.ThumbHigh, j.ThumbUltra, j.MovieThumb, j.ThumbMed))
	m.ThumbURL = AbsURL(root, FirstNonEmpty(j.ThumbMed, j.MovieThumb, j.ThumbHigh))
	m.BigCoverURL = AbsURL(root, FirstNonEmpty(j.ThumbUltra, j.ThumbHigh, j.MovieThumb))
	m.BigThumbURL = m.BigCoverURL
	for _, s := range j.SampleFiles {
		if u := AbsURL(root, s.URL); u != "" {
			m.ExtraFanart = append(m.ExtraFanart, u)
		}
	}
	return m, nil
}

func firstAny(vals ...any) any {
	for _, v := range vals {
		if uncAnyFloat(v) > 0 {
			return v
		}
	}
	return nil
}

// ---- HTML helpers ---------------------------------------------------------------

func uncDecode(r *Response) []byte {
	if utf8.Valid(r.Body) {
		return r.Body
	}
	rd, err := charset.NewReader(bytes.NewReader(r.Body), r.Header.Get("Content-Type"))
	if err != nil {
		return r.Body
	}
	out, err := io.ReadAll(rd)
	if err != nil {
		return r.Body
	}
	return out
}

func uncDurationMinutes(s string) int {
	if m := uncHMSRe.FindStringSubmatch(s); m != nil {
		h, _ := strconv.Atoi(m[1])
		mi, _ := strconv.Atoi(m[2])
		sec, _ := strconv.Atoi(m[3])
		n := h*60 + mi
		if sec >= 30 {
			n++
		}
		return n
	}
	return ParseMinutes(s)
}

func uncLinkTexts(n *html.Node) []string {
	var out []string
	for _, a := range FindAll(n, Tag("a")) {
		if t := CleanText(Text(a)); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func uncCollectImages(doc *html.Node, root, sub string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(u string) {
		u = AbsURL(root, u)
		if u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	for _, a := range FindAll(doc, Tag("a"), AttrContains("href", sub)) {
		add(Attr(a, "href"))
	}
	if len(out) == 0 {
		for _, img := range FindAll(doc, Tag("img")) {
			if s := FirstNonEmpty(Attr(img, "data-src"), Attr(img, "src")); strings.Contains(s, sub) {
				add(s)
			}
		}
	}
	return out
}

// ---- Caribbeancom ---------------------------------------------------------------

func (p *Uncensored) fetchCarib(ctx context.Context, code, root string) (*metadata.Movie, error) {
	page := root + "/moviepages/" + code + "/index.html"
	resp, err := p.Fetch(ctx, "GET", page, nil, nil)
	if err != nil {
		return nil, err
	}
	m, err := uncParseCarib(uncDecode(resp), code, root)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", p.Name(), page, err)
	}
	m.Homepage = page
	return m, nil
}

func uncParseCarib(body []byte, code, root string) (*metadata.Movie, error) {
	doc, err := ParseHTML(body)
	if err != nil {
		return nil, err
	}
	if err := checkHTMLDocError(doc, root+"/moviepages/"+code+"/index.html"); err != nil {
		return nil, err
	}
	title := ""
	if h := Find(doc, Tag("h1")); h != nil {
		title = CleanText(Text(h))
	}
	if title == "" {
		title = CleanText(Meta(doc, "og:title"))
	}
	if title == "" {
		return nil, metadata.ErrNotFound
	}
	m := &metadata.Movie{Title: title}
	if info := Find(doc, Class("movie-info")); info != nil {
		for _, li := range FindAll(info, Tag("li")) {
			var label, val string
			var content *html.Node
			if t := Find(li, Class("spec-title")); t != nil {
				label = CleanText(Text(t))
				content = Find(li, Class("spec-content"))
				val = CleanText(Text(content))
			} else {
				full := CleanText(Text(li))
				if i := strings.IndexAny(full, " :："); i > 0 {
					label, val = full[:i], strings.TrimLeft(full[i:], " :：")
				}
				content = li
			}
			switch {
			case strings.Contains(label, "出演"):
				if names := uncLinkTexts(content); len(names) > 0 {
					m.Actors = append(m.Actors, names...)
				} else {
					m.Actors = append(m.Actors, SplitNames(val)...)
				}
			case strings.Contains(label, "配信日") || strings.Contains(label, "公開日"):
				m.ReleaseDate = NormDate(val)
			case strings.Contains(label, "再生時間"):
				m.Runtime = uncDurationMinutes(val)
			case strings.Contains(label, "タグ"):
				if names := uncLinkTexts(content); len(names) > 0 {
					m.Genres = append(m.Genres, names...)
				} else {
					m.Genres = append(m.Genres, SplitNames(val)...)
				}
			case strings.Contains(label, "シリーズ"):
				m.Series = val
			case strings.Contains(label, "スタジオ"):
				m.Maker = val
			}
		}
	}
	m.Actors = metadata.UniqueStrings(m.Actors)
	m.Genres = metadata.UniqueStrings(m.Genres)
	if c := Find(doc, Class("movie-comment")); c != nil {
		m.Summary = CleanText(Text(c))
	} else {
		m.Summary = CleanText(Meta(doc, "og:description"))
	}
	base := "/moviepages/" + code + "/images/"
	m.CoverURL = AbsURL(root, base+"l_l.jpg")
	m.BigCoverURL = m.CoverURL
	m.ThumbURL = m.CoverURL
	m.BigThumbURL = m.CoverURL
	m.PosterURL = ""
	m.ExtraFanart = uncCollectImages(doc, root, base+"gallery/")
	return m, nil
}

// ---- HEYZO ----------------------------------------------------------------------

func (p *Uncensored) fetchHeyzo(ctx context.Context, code, root string) (*metadata.Movie, error) {
	page := root + "/moviepages/" + code + "/index.html"
	resp, err := p.Fetch(ctx, "GET", page, nil, nil)
	if err != nil {
		return nil, err
	}
	m, err := uncParseHeyzo(uncDecode(resp), code, root)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", p.Name(), page, err)
	}
	m.Homepage = page
	return m, nil
}

func uncParseHeyzo(body []byte, code, root string) (*metadata.Movie, error) {
	doc, err := ParseHTML(body)
	if err != nil {
		return nil, err
	}
	var movieH1 string
	if mv := Find(doc, ID("movie")); mv != nil {
		if h := Find(mv, Tag("h1")); h != nil {
			movieH1 = CleanText(Text(h))
		}
	}
	if err := checkHTMLDocError(doc, root+"/moviepages/"+code+"/index.html", movieH1); err != nil {
		return nil, err
	}
	title := ""
	if mv := Find(doc, ID("movie")); mv != nil {
		if h := Find(mv, Tag("h1")); h != nil {
			title = CleanText(Text(h))
		}
	}
	if title == "" {
		if h := Find(doc, Tag("h1")); h != nil {
			title = CleanText(Text(h))
		}
	}
	if title == "" {
		title = CleanText(Meta(doc, "og:title"))
	}
	if title == "" {
		return nil, metadata.ErrNotFound
	}
	// strip the trailing "- HEYZO-0123" some titles carry
	title = strings.TrimSpace(regexp.MustCompile(`(?i)\s*[-–]\s*HEYZO[-\s]*\d+\s*$`).ReplaceAllString(title, ""))
	m := &metadata.Movie{Title: title}
	for _, tr := range FindAll(doc, Tag("tr")) {
		cells := uncCells(tr)
		if len(cells) < 2 {
			continue
		}
		label := CleanText(Text(cells[0]))
		val := CleanText(Text(cells[1]))
		switch {
		case strings.Contains(label, "出演"):
			if names := uncLinkTexts(cells[1]); len(names) > 0 {
				m.Actors = append(m.Actors, names...)
			} else {
				m.Actors = append(m.Actors, SplitNames(val)...)
			}
		case strings.Contains(label, "公開日") || strings.Contains(label, "配信日"):
			m.ReleaseDate = NormDate(val)
		case strings.Contains(label, "シリーズ"):
			m.Series = val
		case strings.Contains(label, "タグ") || strings.Contains(label, "キーワード"):
			if names := uncLinkTexts(cells[1]); len(names) > 0 {
				m.Genres = append(m.Genres, names...)
			} else {
				m.Genres = append(m.Genres, SplitNames(val)...)
			}
		case strings.Contains(label, "コメント") || strings.Contains(label, "紹介"):
			m.Summary = val
		case strings.Contains(label, "再生時間") || strings.Contains(label, "時間"):
			m.Runtime = uncDurationMinutes(val)
		case strings.Contains(label, "評価"):
			m.Score = ParseScore(val)
		}
	}
	m.Actors = metadata.UniqueStrings(m.Actors)
	m.Genres = metadata.UniqueStrings(m.Genres)
	if m.Summary == "" {
		if c := Find(doc, Class("memo")); c != nil {
			m.Summary = CleanText(Text(c))
		} else {
			m.Summary = CleanText(Meta(doc, "og:description"))
		}
	}
	if m.ReleaseDate == "" {
		m.ReleaseDate = NormDate(Meta(doc, "article:published_time"))
	}
	base := "/contents/3000/" + code + "/"
	m.CoverURL = AbsURL(root, base+"images/player_thumbnail.jpg")
	m.BigCoverURL = m.CoverURL
	m.ThumbURL = m.CoverURL
	m.BigThumbURL = m.CoverURL
	m.ExtraFanart = uncCollectImages(doc, root, base+"gallery/")
	return m, nil
}

// uncCells returns the th/td children of a table row.
func uncCells(tr *html.Node) []*html.Node {
	var out []*html.Node
	for c := tr.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && (c.Data == "td" || c.Data == "th") {
			out = append(out, c)
		}
	}
	return out
}
