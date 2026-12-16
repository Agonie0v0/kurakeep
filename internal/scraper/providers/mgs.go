package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/html"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const mgsDefaultRoot = "https://www.mgstage.com"

// Mgs scrapes MGS動画 (mgstage.com). Product codes keep their numeric studio prefix (200GANA-2845).
type Mgs struct{ *Base }

// NewMgs builds the MGS provider.
func NewMgs(opts Options) *Mgs { return &Mgs{NewBase("MGS", mgsDefaultRoot, opts)} }

func init() { Register("MGS", func(o Options) Provider { return NewMgs(o) }) }

// mgsPrefixes maps amateur label letters to the numeric prefix used in MGS product codes.
// SIRO (and any unknown label) stays without prefix.
var mgsPrefixes = map[string]string{
	"GANA": "200", "LUXU": "259", "MIUM": "300", "MAAN": "300", "NTK": "300",
	"ARA": "261", "DCV": "277", "SCUTE": "229", "KNB": "230", "ORETD": "230", "OREC": "230",
	"KBI": "336", "REIW": "383", "JNT": "390", "JAC": "390", "SIMM": "345", "NMCH": "348",
}

var (
	mgsTermRe   = regexp.MustCompile(`^(\d{3})?([A-Za-z]{2,10})[-_ ]?(\d{2,5})$`)
	mgsCodePath = regexp.MustCompile(`/product/product_detail/([^/?#]+)`)
	mgsPidRe    = regexp.MustCompile(`(?:pid=|sampleplayer\.html/)([A-Za-z0-9_\-]+)`)
)

func (p *Mgs) headers() map[string]string {
	c := "adc=1"
	if p.Opts.Cookie != "" {
		c += "; " + p.Opts.Cookie
	}
	return map[string]string{"Cookie": c}
}

func mgsDetailURL(root, code string) string {
	return root + "/product/product_detail/" + url.PathEscape(code) + "/"
}

// mgsCodes derives the candidate MGS product codes for the query terms (most likely first, at most 6).
func mgsCodes(terms []string) []string {
	var out []string
	for _, t := range terms {
		m := mgsTermRe.FindStringSubmatch(strings.TrimSpace(t))
		if m == nil {
			continue
		}
		pre, letters, digits := m[1], strings.ToUpper(m[2]), m[3]
		switch {
		case pre != "":
			out = append(out, pre+letters+"-"+digits)
		case mgsPrefixes[letters] != "":
			out = append(out, mgsPrefixes[letters]+letters+"-"+digits, letters+"-"+digits)
		default:
			out = append(out, letters+"-"+digits)
		}
	}
	out = metadata.UniqueStrings(out)
	if len(out) > 6 {
		out = out[:6]
	}
	return out
}

// MatchURL implements URLProvider.
func (p *Mgs) MatchURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", false
	}
	rootU, _ := url.Parse(p.Root)
	host := strings.ToLower(u.Hostname())
	if !(strings.Contains(host, "mgstage.com") || (rootU != nil && host == strings.ToLower(rootU.Hostname()))) {
		return "", false
	}
	if m := mgsCodePath.FindStringSubmatch(u.EscapedPath()); m != nil {
		if id, err := url.PathUnescape(m[1]); err == nil && id != "" {
			return id, true
		}
	}
	return "", false
}

func (p *Mgs) fetchDetailPage(ctx context.Context, code string) (*Response, error) {
	resp, err := p.Fetch(ctx, "GET", mgsDetailURL(p.Root, code), nil, p.headers())
	if err != nil {
		return nil, err
	}
	if strings.Contains(resp.URL, "age_check") || strings.Contains(resp.URL, "/agecheck") {
		return nil, &HTTPError{Status: 403, URL: resp.URL, Snippet: "MGS age check wall"}
	}
	if err := checkHTMLBodyError(resp.Body, resp.URL); err != nil {
		return nil, err
	}
	return resp, nil
}

// Search implements Provider.
func (p *Mgs) Search(ctx context.Context, q Query) ([]metadata.SearchCandidate, error) {
	terms := q.Terms()
	var firstErr error
	note := func(err error) error {
		if errors.Is(err, metadata.ErrNotFound) {
			return nil
		}
		if IsBlocked(err) {
			return err
		}
		if firstErr == nil {
			firstErr = err
		}
		return nil
	}
	for _, code := range mgsCodes(terms) {
		resp, err := p.fetchDetailPage(ctx, code)
		if err != nil {
			if e := note(err); e != nil {
				return nil, e
			}
			continue
		}
		m, err := p.parseDetail(ctx, resp.Body, code, false)
		if err != nil {
			if e := note(err); e != nil {
				return nil, e
			}
			continue
		}
		return []metadata.SearchCandidate{m.ToCandidate()}, nil
	}
	for i, t := range terms {
		if i >= 3 {
			break
		}
		searchURL := p.QueryURL("/search/cSearch.php", url.Values{"search_word": {t}, "type": {"top"}})
		body, err := p.Get(ctx, searchURL, p.headers())
		if err != nil {
			if e := note(err); e != nil {
				return nil, e
			}
			continue
		}
		if c := p.parseSearch(body); len(c) > 0 {
			return c, nil
		}
		if err := checkHTMLBodyError(body, searchURL); err != nil {
			if e := note(err); e != nil {
				return nil, e
			}
		}
	}
	return nil, firstErr
}

func (p *Mgs) parseSearch(body []byte) []metadata.SearchCandidate {
	doc, err := ParseHTML(body)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []metadata.SearchCandidate
	for _, a := range FindAll(doc, Tag("a"), AttrContains("href", "/product/product_detail/")) {
		code, ok := p.MatchURL(p.Abs(Attr(a, "href")))
		if !ok || seen[code] {
			continue
		}
		img := Find(a, Tag("img"))
		if img == nil && Text(a) == "" {
			continue
		}
		seen[code] = true
		cover := p.Abs(FirstNonEmpty(Attr(img, "data-src"), Attr(img, "src")))
		// the title usually lives in a sibling <h5>/<p> of the card
		title := FirstNonEmpty(Text(a), Attr(img, "alt"))
		for par := a.Parent; par != nil && title == Attr(img, "alt") && par.Data != "body"; par = par.Parent {
			if h := Find(par, Tag("h5")); h != nil && Text(h) != "" {
				title = Text(h)
				break
			}
			if par.Data == "li" {
				break
			}
		}
		out = append(out, metadata.SearchCandidate{
			ID: code, Number: code, Title: StripTitleNumber(title, code), Provider: p.Name(),
			Homepage: mgsDetailURL(p.Root, code), ThumbURL: cover, CoverURL: cover, Actors: []string{},
		})
	}
	return out
}

// GetMovie implements Provider.
func (p *Mgs) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	if m, ok := p.MatchURL(id); ok {
		id = m
	}
	id = strings.Trim(strings.TrimSpace(id), "/")
	if id == "" {
		return nil, fmt.Errorf("MGS: empty id: %w", metadata.ErrNotFound)
	}
	resp, err := p.fetchDetailPage(ctx, id)
	if err != nil {
		return nil, err
	}
	return p.parseDetail(ctx, resp.Body, id, true)
}

func (p *Mgs) parseDetail(ctx context.Context, body []byte, code string, withTrailer bool) (*metadata.Movie, error) {
	doc, err := ParseHTML(body)
	if err != nil {
		return nil, err
	}
	h1Tag := Text(Find(doc, Tag("h1"), Class("tag")))
	if err := checkHTMLDocError(doc, mgsDetailURL(p.Root, code), h1Tag); err != nil {
		return nil, err
	}
	title := h1Tag
	if title == "" {
		return nil, fmt.Errorf("MGS %s: %w", code, metadata.ErrNotFound)
	}
	rows := map[string]*html.Node{}
	for _, tr := range FindAll(doc, Tag("tr")) {
		th, td := Find(tr, Tag("th")), Find(tr, Tag("td"))
		if th == nil || td == nil {
			continue
		}
		label := strings.TrimRight(Text(th), "：: ")
		if _, ok := rows[label]; !ok {
			rows[label] = td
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
			if t := Text(a); t != "" {
				out = append(out, t)
			}
		}
		if len(out) == 0 {
			if t := Text(n); t != "" && t != "----" {
				out = SplitNames(t)
			}
		}
		return metadata.UniqueStrings(out)
	}
	one := func(n *html.Node) string {
		if v := names(n); len(v) > 0 {
			return v[0]
		}
		return ""
	}
	number := FirstNonEmpty(Text(get("品番")), code)
	genres := names(get("ジャンル"))
	summary := FirstNonEmpty(Text(Find(doc, Class("introduction"))), Meta(doc, "og:description"), Meta(doc, "description"))
	m := &metadata.Movie{
		ID: code, Number: number, OriginalNumber: number, Provider: p.Name(), Homepage: mgsDetailURL(p.Root, code),
		Title: StripTitleNumber(title, number), Summary: summary, OriginalSummary: summary,
		Actors: names(get("出演")), Maker: one(get("メーカー")), Label: one(get("レーベル")), Series: one(get("シリーズ")),
		Director: one(get("監督")), Genres: genres, Tags: append([]string(nil), genres...),
		ReleaseDate: NormDate(Text(get("配信開始日", "商品発売日", "発売日"))),
		Runtime:     ParseMinutes(Text(get("収録時間"))), Score: ParseScore(Text(get("評価"))),
		SourceIDs: map[string]string{p.Name(): code},
	}
	m.OriginalTitle = m.Title
	if m.Actors == nil {
		m.Actors = []string{}
	}
	if m.Genres == nil {
		m.Genres = []string{}
	}
	var cover, thumb string
	if enl := Find(doc, ID("EnlargeImage")); enl != nil {
		cover = p.Abs(Attr(enl, "href"))
		thumb = p.Abs(FirstNonEmpty(Attr(Find(enl, Tag("img")), "src")))
	}
	if cover == "" {
		if im := Find(doc, Tag("img"), Class("enlarge_image")); im != nil {
			thumb = p.Abs(Attr(im, "src"))
			if a := im.Parent; a != nil && a.Data == "a" {
				cover = p.Abs(Attr(a, "href"))
			}
		}
	}
	if cover == "" {
		cover = p.Abs(Meta(doc, "og:image"))
	}
	if thumb == "" {
		thumb = cover
	}
	m.CoverURL, m.BigCoverURL, m.BigThumbURL, m.ThumbURL = cover, cover, cover, thumb
	var samples []string
	for _, a := range FindAll(doc, Tag("a"), Class("sample_image")) {
		if h := Attr(a, "href"); h != "" {
			samples = append(samples, p.Abs(h))
		}
	}
	m.ExtraFanart = metadata.UniqueStrings(samples)
	if withTrailer {
		m.TrailerURL = p.fetchTrailer(ctx, doc)
	}
	return m, nil
}

// fetchTrailer resolves the sample movie through sampleplayer/sampleRespons.php (best effort, errors ignored).
func (p *Mgs) fetchTrailer(ctx context.Context, doc *html.Node) string {
	var href string
	if a := Find(doc, Tag("a"), ID("sample-movie-btn")); a != nil {
		href = Attr(a, "href")
	}
	if href == "" {
		if a := Find(doc, Tag("a"), AttrContains("href", "sampleRespons.php")); a != nil {
			href = Attr(a, "href")
		}
	}
	m := mgsPidRe.FindStringSubmatch(href)
	if m == nil {
		return ""
	}
	h := p.headers()
	h["Referer"] = p.Root + "/"
	body, err := p.Get(ctx, p.QueryURL("/sampleplayer/sampleRespons.php", url.Values{"pid": {m[1]}}), h)
	if err != nil {
		return ""
	}
	var r struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(body, &r) != nil {
		return ""
	}
	return strings.TrimSpace(r.URL)
}
