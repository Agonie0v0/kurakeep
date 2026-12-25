package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const fanzaDefaultRoot = "https://www.dmm.co.jp"
const fanzaDefaultAPIBase = "https://api.dmm.com"
const fanzaPicsRoot = "https://pics.dmm.co.jp/digital/video"

// Fanza scrapes FANZA (DMM) either through the Affiliate API v3 (Options.APIKey=api_id,
// Options.APISecret=affiliate_id) or through the public site pages.
type Fanza struct{ *Base }

// NewFanza builds the FANZA provider.
func NewFanza(opts Options) *Fanza { return &Fanza{NewBase("FANZA", fanzaDefaultRoot, opts)} }

func init() { Register("FANZA", func(o Options) Provider { return NewFanza(o) }) }

var (
	fanzaCidRe    = regexp.MustCompile(`cid=([A-Za-z0-9_]+)`)
	fanzaNumberRe = regexp.MustCompile(`^(?:h_\d+|\d+)?([a-z]+)0*(\d+)([a-z]?)$`)
	fanzaSampleRe = regexp.MustCompile(`^(.*/)([A-Za-z0-9_]+?)-(\d+)\.jpg$`)
)

func (p *Fanza) useAPI() bool { return p.Opts.APIKey != "" && p.Opts.APISecret != "" }

func (p *Fanza) apiBase() string {
	if v := strings.TrimRight(strings.TrimSpace(p.Opts.Extra["api_base"]), "/"); v != "" {
		return v
	}
	return fanzaDefaultAPIBase
}

func (p *Fanza) headers() map[string]string {
	c := "age_check_done=1"
	if p.Opts.Cookie != "" {
		c += "; " + p.Opts.Cookie
	}
	return map[string]string{"Cookie": c}
}

func fanzaDetailURL(root, cid string) string {
	return root + "/digital/videoa/-/detail/=/cid=" + url.PathEscape(cid) + "/"
}

// MatchURL implements URLProvider.
func (p *Fanza) MatchURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", false
	}
	rootU, _ := url.Parse(p.Root)
	host := strings.ToLower(u.Hostname())
	if !(strings.HasSuffix(host, "dmm.co.jp") || (rootU != nil && host == strings.ToLower(rootU.Hostname()))) {
		return "", false
	}
	if m := fanzaCidRe.FindStringSubmatch(u.Path + "?" + u.RawQuery); m != nil {
		return m[1], true
	}
	if id := u.Query().Get("id"); id != "" && strings.HasPrefix(host, "video.") {
		return id, true
	}
	return "", false
}

// fanzaCidToNumber converts a DMM content id (ssis00001, h_1234abc00012) to a display number (SSIS-001).
func fanzaCidToNumber(cid string) string {
	c := strings.ToLower(strings.TrimSpace(cid))
	m := fanzaNumberRe.FindStringSubmatch(c)
	if m == nil {
		return strings.ToUpper(c)
	}
	d := strings.TrimLeft(m[2], "0")
	for len(d) < 3 {
		d = "0" + d
	}
	return strings.ToUpper(m[1]) + "-" + d + strings.ToUpper(m[3])
}

func fanzaPics(cid, suffix string) string {
	return fanzaPicsRoot + "/" + cid + "/" + cid + suffix + ".jpg"
}

func fanzaTermCids(q Query) []string {
	var out []string
	for _, t := range q.Terms() {
		if cid := metadata.ProductID(t); cid != "" {
			out = append(out, cid)
		}
	}
	out = metadata.UniqueStrings(out)
	if len(out) > 2 {
		out = out[:2]
	}
	return out
}

// Search implements Provider.
func (p *Fanza) Search(ctx context.Context, q Query) ([]metadata.SearchCandidate, error) {
	terms := q.Terms()
	if len(terms) == 0 {
		return nil, nil
	}
	if p.useAPI() {
		for _, t := range terms {
			items, err := p.apiItems(ctx, url.Values{"keyword": {t}, "hits": {"10"}})
			if err != nil {
				return nil, err
			}
			if len(items) == 0 {
				continue
			}
			out := make([]metadata.SearchCandidate, 0, len(items))
			for _, it := range items {
				out = append(out, p.apiCandidate(it))
			}
			return fanzaSort(out, terms), nil
		}
		return nil, nil
	}
	var firstErr error
	for _, t := range terms {
		searchURL := p.URL("/search/=/searchstr=" + url.PathEscape(t) + "/")
		body, err := p.Get(ctx, searchURL, p.headers())
		if err != nil {
			if errors.Is(err, metadata.ErrNotFound) {
				continue
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if err := checkHTMLBodyError(body, searchURL); err != nil {
			if errors.Is(err, metadata.ErrNotFound) {
				continue
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if cands := p.parseSearch(body); len(cands) > 0 {
			return fanzaSort(cands, terms), nil
		}
	}
	// direct cid probes
	for _, cid := range fanzaTermCids(q) {
		m, err := p.getScrape(ctx, cid)
		if err != nil {
			if errors.Is(err, metadata.ErrNotFound) {
				continue
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		c := m.ToCandidate()
		return []metadata.SearchCandidate{c}, nil
	}
	return nil, firstErr
}

func fanzaSort(c []metadata.SearchCandidate, terms []string) []metadata.SearchCandidate {
	tier := func(n string) int {
		best := 0
		for _, t := range terms {
			if v := metadata.NumberMatchTier(n, t); v > best {
				best = v
			}
		}
		return best
	}
	sort.SliceStable(c, func(i, j int) bool { return tier(c[i].Number) > tier(c[j].Number) })
	return c
}

func (p *Fanza) parseSearch(body []byte) []metadata.SearchCandidate {
	doc, err := ParseHTML(body)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []metadata.SearchCandidate
	for _, a := range FindAll(doc, Tag("a"), AttrContains("href", "cid=")) {
		m := fanzaCidRe.FindStringSubmatch(Attr(a, "href"))
		if m == nil || seen[m[1]] {
			continue
		}
		cid := m[1]
		img := Find(a, Tag("img"))
		title := FirstNonEmpty(Attr(img, "alt"), Text(Find(a, Class("txt"))), Text(a))
		if LooksLikeErrorPage(title, "") != nil {
			continue
		}
		seen[cid] = true
		thumb := p.Abs(FirstNonEmpty(Attr(img, "data-src"), Attr(img, "src")))
		out = append(out, metadata.SearchCandidate{
			ID: cid, Number: fanzaCidToNumber(cid), Title: title, Provider: p.Name(),
			Homepage: fanzaDetailURL(p.Root, cid), ThumbURL: thumb, CoverURL: fanzaPics(cid, "pl"),
			Actors: []string{},
		})
	}
	return out
}

// GetMovie implements Provider.
func (p *Fanza) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	if m, ok := p.MatchURL(id); ok {
		id = m
	}
	id = strings.Trim(strings.TrimSpace(id), "/")
	if id == "" {
		return nil, fmt.Errorf("FANZA: empty id: %w", metadata.ErrNotFound)
	}
	if p.useAPI() {
		items, err := p.apiItems(ctx, url.Values{"cid": {id}, "hits": {"1"}})
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			return nil, fmt.Errorf("FANZA %s: %w", id, metadata.ErrNotFound)
		}
		return p.apiMovie(items[0]), nil
	}
	return p.getScrape(ctx, id)
}

// ---- scrape ----------------------------------------------------------------------------

func (p *Fanza) getScrape(ctx context.Context, cid string) (*metadata.Movie, error) {
	resp, err := p.Fetch(ctx, "GET", fanzaDetailURL(p.Root, cid), nil, p.headers())
	if err != nil {
		return nil, err
	}
	if strings.Contains(resp.URL, "age_check") {
		return nil, &HTTPError{Status: 403, URL: resp.URL, Snippet: "FANZA age check wall"}
	}
	m, err := p.parseDetail(resp.Body, cid)
	if err != nil {
		return nil, err
	}
	return m, nil
}

func (p *Fanza) parseDetail(body []byte, cid string) (*metadata.Movie, error) {
	doc, err := ParseHTML(body)
	if err != nil {
		return nil, err
	}
	pageURL := fanzaDetailURL(p.Root, cid)
	h1IDTitle := Text(Find(doc, Tag("h1"), ID("title")))
	h1Title := Text(Find(doc, Tag("h1")))
	if err := checkHTMLDocError(doc, pageURL, h1IDTitle, h1Title); err != nil {
		return nil, err
	}
	title := FirstNonEmpty(h1IDTitle, h1Title, Meta(doc, "og:title"))
	if title == "" {
		return nil, fmt.Errorf("FANZA %s: %w", cid, metadata.ErrNotFound)
	}
	title = strings.TrimSpace(strings.TrimSuffix(title, " - FANZA"))
	rows := map[string]*html.Node{}
	for _, tr := range FindAll(doc, Tag("tr")) {
		cells := FindAll(tr, func(n *html.Node) bool { return n.Data == "td" || n.Data == "th" })
		if len(cells) < 2 {
			continue
		}
		label := strings.TrimRight(Text(cells[0]), "：: ")
		if _, ok := rows[label]; !ok {
			rows[label] = cells[1]
		}
	}
	get := func(labels ...string) *html.Node {
		for _, l := range labels {
			if n, ok := rows[l]; ok {
				return n
			}
		}
		return nil
	}
	names := func(n *html.Node) []string {
		if n == nil {
			return nil
		}
		var out []string
		for _, a := range FindAll(n, Tag("a")) {
			if t := Text(a); t != "" && t != "---" && t != "▼すべて表示する" {
				out = append(out, t)
			}
		}
		if len(out) == 0 {
			if t := Text(n); t != "" && t != "----" && t != "---" && t != "-" {
				out = SplitNames(t)
			}
		}
		return metadata.UniqueStrings(out)
	}
	one := func(n *html.Node) string {
		v := names(n)
		if len(v) == 0 {
			return ""
		}
		return v[0]
	}
	extractActors := func(n *html.Node) []string {
		if n == nil {
			return nil
		}
		var actressLinks []string
		hasActressLink := false
		for _, a := range FindAll(n, Tag("a")) {
			href := strings.ToLower(strings.TrimSpace(Attr(a, "href")))
			if !strings.Contains(href, "article=actress") && !strings.Contains(href, "/actress/") {
				continue
			}
			hasActressLink = true
			if t := Text(a); t != "" && t != "---" && t != "▼すべて表示する" {
				actressLinks = append(actressLinks, t)
			}
		}
		var raw []string
		if hasActressLink {
			raw = metadata.UniqueStrings(actressLinks)
		} else {
			raw = names(n)
		}
		return metadata.FilterKnownJAVMaleActors(raw)
	}
	rawNo := strings.TrimSpace(Text(get("品番")))
	if rawNo == "-" || rawNo == "---" || rawNo == "----" {
		rawNo = ""
	}
	number := fanzaCidToNumber(FirstNonEmpty(rawNo, cid))
	genres := names(get("ジャンル"))
	summary := FirstNonEmpty(Text(Find(doc, Tag("div"), Class("lh4"))), Text(Find(doc, Tag("p"), Class("mg-b20"))), Meta(doc, "og:description"), Meta(doc, "description"))
	date := NormDate(Text(get("配信開始日", "商品発売日", "発売日")))
	actors := extractActors(get("出演者"))
	maker := one(get("メーカー"))
	label := one(get("レーベル"))
	series := one(get("シリーズ"))
	runtime := ParseMinutes(Text(get("収録時間")))

	// sample images
	var samples []string
	sampleBlock := Find(doc, ID("sample-image-block"))
	block := sampleBlock
	if block == nil {
		block = doc
	}
	for _, img := range FindAll(block, Tag("img")) {
		src := FirstNonEmpty(Attr(img, "data-lazy"), Attr(img, "src"))
		if sm := fanzaSampleRe.FindStringSubmatch(src); sm != nil && strings.EqualFold(sm[2], cid) {
			samples = append(samples, p.Abs(sm[1]+sm[2]+"jp-"+sm[3]+".jpg"))
		}
	}
	samples = metadata.UniqueStrings(samples)

	m := &metadata.Movie{
		ID: cid, Number: number, OriginalNumber: FirstNonEmpty(rawNo, cid),
		Provider: p.Name(), Homepage: pageURL,
		Director: one(get("監督")), Actors: actors,
		Maker: maker, Label: label, Series: series,
		Genres: genres, Tags: append([]string(nil), genres...),
		Runtime: runtime, ReleaseDate: date,
		Summary: summary, OriginalSummary: summary,
		SourceIDs:   map[string]string{p.Name(): cid},
		ExtraFanart: samples,
	}
	// Require genuine product evidence so non-product HTTP 200 HTML never backfills cid into a fake movie.
	if rawNo == "" && !HasFanzaProductEvidence(*m) {
		return nil, fmt.Errorf("FANZA %s: no product evidence: %w", cid, metadata.ErrNotFound)
	}
	m.Title = StripTitleNumber(title, number)
	m.OriginalTitle = m.Title
	if m.Actors == nil {
		m.Actors = []string{}
	}
	if m.Genres == nil {
		m.Genres = []string{}
	}
	m.ThumbURL = fanzaPics(cid, "ps")
	m.CoverURL = fanzaPics(cid, "pl")
	m.BigCoverURL = m.CoverURL
	m.BigThumbURL = m.CoverURL
	m.HDPosterURL = m.CoverURL
	if sc := Text(Find(doc, Class("d-review__average"))); sc != "" {
		m.Score = ParseScore(sc)
	}
	return m, nil
}

// ---- affiliate API ---------------------------------------------------------------------

type fanzaAPIName struct {
	Name string `json:"name"`
}

type fanzaAPIItem struct {
	ContentID string `json:"content_id"`
	ProductID string `json:"product_id"`
	Title     string `json:"title"`
	URL       string `json:"URL"`
	Date      string `json:"date"`
	Volume    any    `json:"volume"`
	ImageURL  struct {
		List  string `json:"list"`
		Small string `json:"small"`
		Large string `json:"large"`
	} `json:"imageURL"`
	SampleImageURL struct {
		SampleL struct {
			Image []string `json:"image"`
		} `json:"sample_l"`
		SampleS struct {
			Image []string `json:"image"`
		} `json:"sample_s"`
	} `json:"sampleImageURL"`
	SampleMovieURL map[string]string `json:"sampleMovieURL"`
	ItemInfo       struct {
		Actress  []fanzaAPIName `json:"actress"`
		Genre    []fanzaAPIName `json:"genre"`
		Maker    []fanzaAPIName `json:"maker"`
		Label    []fanzaAPIName `json:"label"`
		Series   []fanzaAPIName `json:"series"`
		Director []fanzaAPIName `json:"director"`
	} `json:"iteminfo"`
	Review struct {
		Average any `json:"average"`
		Count   any `json:"count"`
	} `json:"review"`
}

// HasFanzaProductEvidence reports whether a FANZA Movie carries enough genuine
// product fields (samples, trailer, or at least two distinct metadata attributes)
// to rule out generic HTTP 200 HTML pages and weak legacy cache records.
func HasFanzaProductEvidence(m metadata.Movie) bool {
	if len(m.ExtraFanart) > 0 || strings.TrimSpace(m.TrailerURL) != "" {
		return true
	}
	evidence := 0
	if strings.TrimSpace(m.ReleaseDate) != "" {
		evidence++
	}
	if len(m.Actors) > 0 {
		evidence++
	}
	if len(m.Genres) > 0 || len(m.Tags) > 0 {
		evidence++
	}
	if strings.TrimSpace(m.Maker) != "" || strings.TrimSpace(m.Label) != "" || strings.TrimSpace(m.Series) != "" {
		evidence++
	}
	if m.Runtime > 0 {
		evidence++
	}
	if strings.TrimSpace(m.Director) != "" {
		evidence++
	}
	return evidence >= 2
}

func fanzaParseVotes(v any) int {
	switch x := v.(type) {
	case nil:
		return 0
	case float64:
		if x > 0 {
			return int(x)
		}
		return 0
	case int:
		if x > 0 {
			return x
		}
		return 0
	case json.Number:
		if n, err := x.Int64(); err == nil && n > 0 {
			return int(n)
		}
		if f, err := x.Float64(); err == nil && f > 0 {
			return int(f)
		}
		return 0
	default:
		s := strings.ReplaceAll(strings.TrimSpace(fmt.Sprint(v)), ",", "")
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			return n
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && f > 0 {
			return int(f)
		}
		return 0
	}
}

func (p *Fanza) apiItems(ctx context.Context, extra url.Values) ([]fanzaAPIItem, error) {
	v := url.Values{
		"api_id": {p.Opts.APIKey}, "affiliate_id": {p.Opts.APISecret},
		"site": {"FANZA"}, "service": {"digital"}, "floor": {"videoa"}, "output": {"json"},
	}
	for k, vals := range extra {
		v[k] = vals
	}
	body, err := p.Get(ctx, p.apiBase()+"/affiliate/v3/ItemList?"+v.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var r struct {
		Result struct {
			Status  any            `json:"status"`
			Message string         `json:"message"`
			Items   []fanzaAPIItem `json:"items"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("FANZA API: bad json: %w", err)
	}
	if st := fmt.Sprint(r.Result.Status); r.Result.Status != nil && st != "200" {
		return nil, &HTTPError{Status: fanzaAtoiOr(st, 400), URL: p.apiBase(), Snippet: "FANZA API: " + r.Result.Message}
	}
	return r.Result.Items, nil
}

func fanzaAtoiOr(s string, def int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}

func fanzaNames(v []fanzaAPIName) []string {
	out := make([]string, 0, len(v))
	for _, n := range v {
		out = append(out, strings.TrimSpace(n.Name))
	}
	return metadata.UniqueStrings(out)
}

func (p *Fanza) apiCandidate(it fanzaAPIItem) metadata.SearchCandidate {
	return metadata.SearchCandidate{
		ID: it.ContentID, Number: fanzaCidToNumber(it.ContentID), Title: it.Title, Provider: p.Name(),
		Homepage: it.URL, ThumbURL: FirstNonEmpty(it.ImageURL.Small, it.ImageURL.List),
		CoverURL: FirstNonEmpty(it.ImageURL.Large, it.ImageURL.List), Score: ParseScore(fmt.Sprint(fanzaNilToEmpty(it.Review.Average))),
		Actors: fanzaNames(it.ItemInfo.Actress), ReleaseDate: NormDate(it.Date),
	}
}

func fanzaNilToEmpty(v any) any {
	if v == nil {
		return ""
	}
	return v
}

func (p *Fanza) apiMovie(it fanzaAPIItem) *metadata.Movie {
	number := fanzaCidToNumber(it.ContentID)
	first := func(v []fanzaAPIName) string {
		if n := fanzaNames(v); len(n) > 0 {
			return n[0]
		}
		return ""
	}
	genres := fanzaNames(it.ItemInfo.Genre)
	cover := FirstNonEmpty(it.ImageURL.Large, it.ImageURL.List)
	thumb := FirstNonEmpty(it.ImageURL.Small, it.ImageURL.List)
	m := &metadata.Movie{
		ID: it.ContentID, Number: number, OriginalNumber: FirstNonEmpty(it.ProductID, it.ContentID),
		Title: StripTitleNumber(it.Title, number), Provider: p.Name(), Homepage: it.URL,
		Director: first(it.ItemInfo.Director), Actors: fanzaNames(it.ItemInfo.Actress),
		Maker: first(it.ItemInfo.Maker), Label: first(it.ItemInfo.Label), Series: first(it.ItemInfo.Series),
		Genres: genres, Tags: append([]string(nil), genres...),
		Score:       ParseScore(fmt.Sprint(fanzaNilToEmpty(it.Review.Average))),
		Votes:       fanzaParseVotes(it.Review.Count),
		Runtime:     ParseMinutes(fmt.Sprint(fanzaNilToEmpty(it.Volume))),
		ReleaseDate: NormDate(it.Date),
		ThumbURL:    thumb, CoverURL: cover, BigCoverURL: cover, BigThumbURL: cover,
		HDPosterURL: cover,
		SourceIDs:   map[string]string{p.Name(): it.ContentID},
	}
	m.OriginalTitle = m.Title
	if m.Homepage == "" {
		m.Homepage = fanzaDetailURL(p.Root, it.ContentID)
	}
	m.ExtraFanart = it.SampleImageURL.SampleL.Image
	if len(m.ExtraFanart) == 0 {
		m.ExtraFanart = it.SampleImageURL.SampleS.Image
	}
	for _, k := range []string{"size_720_480", "size_644_414", "size_560_360", "size_476_306"} {
		if v := it.SampleMovieURL[k]; v != "" {
			m.TrailerURL = v
			break
		}
	}
	if m.Actors == nil {
		m.Actors = []string{}
	}
	return m
}
