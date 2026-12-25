package providers

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/net/html"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const javdbDefaultRoot = "https://javdb.com"

// Javdb scrapes JavDB (Cloudflare / login walls surface as a 403 HTTPError, see IsBlocked).
type Javdb struct{ *Base }

// NewJavdb builds the JAVDB provider.
func NewJavdb(opts Options) *Javdb { return &Javdb{NewBase("JAVDB", javdbDefaultRoot, opts)} }

func init() { Register("JAVDB", func(o Options) Provider { return NewJavdb(o) }) }

var javdbPathRe = regexp.MustCompile(`^/v/([A-Za-z0-9_\-]+)/?$`)

// javdbID normalizes "/v/abc", "v/abc", "abc" and full URLs into "abc".
func (p *Javdb) javdbID(s string) string {
	s = strings.TrimSpace(s)
	if id, ok := p.MatchURL(s); ok {
		return id
	}
	s = strings.Trim(s, "/")
	s = strings.TrimPrefix(s, "v/")
	return s
}

// MatchURL implements URLProvider.
func (p *Javdb) MatchURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", false
	}
	rootU, _ := url.Parse(p.Root)
	host := strings.ToLower(u.Hostname())
	if !(strings.Contains(host, "javdb") || (rootU != nil && host == strings.ToLower(rootU.Hostname()))) {
		return "", false
	}
	if m := javdbPathRe.FindStringSubmatch(u.Path); m != nil {
		return m[1], true
	}
	return "", false
}

// javdbCheck turns Cloudflare challenge / login wall responses into a 403 HTTPError.
func javdbCheck(resp *Response, body []byte) error {
	if strings.Contains(resp.URL, "/login") {
		return &HTTPError{Status: 403, URL: resp.URL, Snippet: "JAVDB login required"}
	}
	head := string(body)
	if len(head) > 2048 {
		head = head[:2048]
	}
	lower := strings.ToLower(head)
	if strings.Contains(lower, "<title>just a moment") || strings.Contains(lower, "<title>attention required") {
		return &HTTPError{Status: 403, URL: resp.URL, Snippet: "JAVDB Cloudflare challenge"}
	}
	if doc, err := ParseHTML(body); err == nil {
		if err := checkHTMLDocError(doc, resp.URL, Text(Find(doc, Tag("h2"), Class("title")))); err != nil {
			return err
		}
	}
	return nil
}

func (p *Javdb) fetchPage(ctx context.Context, u string) ([]byte, error) {
	resp, err := p.Fetch(ctx, "GET", u, nil, nil)
	if err != nil {
		return nil, err
	}
	if err := javdbCheck(resp, resp.Body); err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// Search implements Provider.
func (p *Javdb) Search(ctx context.Context, q Query) ([]metadata.SearchCandidate, error) {
	terms := q.Terms()
	for _, t := range terms {
		body, err := p.fetchPage(ctx, p.QueryURL("/search", url.Values{"q": {t}, "f": {"all"}}))
		if err != nil {
			if errors.Is(err, metadata.ErrNotFound) {
				continue
			}
			return nil, err
		}
		cands := p.parseSearch(body)
		if len(cands) == 0 {
			continue
		}
		sort.SliceStable(cands, func(i, j int) bool {
			return javdbTier(cands[i].Number, terms) > javdbTier(cands[j].Number, terms)
		})
		return cands, nil
	}
	return nil, nil
}

func javdbTier(n string, terms []string) int {
	best := 0
	for _, t := range terms {
		if v := metadata.NumberMatchTier(n, t); v > best {
			best = v
		}
	}
	return best
}

func (p *Javdb) parseSearch(body []byte) []metadata.SearchCandidate {
	doc, err := ParseHTML(body)
	if err != nil {
		return nil
	}
	var out []metadata.SearchCandidate
	for _, item := range FindAll(doc, Tag("div"), Class("item")) {
		a := Find(item, Tag("a"), AttrContains("href", "/v/"))
		if a == nil {
			continue
		}
		m := javdbPathRe.FindStringSubmatch(strings.SplitN(Attr(a, "href"), "?", 2)[0])
		if m == nil {
			continue
		}
		vt := Find(a, Class("video-title"))
		number := Text(Find(vt, Tag("strong")))
		title := Text(vt)
		if number != "" {
			title = StripTitleNumber(title, number)
		}
		img := Find(a, Tag("img"))
		cover := p.Abs(FirstNonEmpty(Attr(img, "data-src"), Attr(img, "src")))
		out = append(out, metadata.SearchCandidate{
			ID: m[1], Number: number, Title: title, Provider: p.Name(),
			Homepage: p.URL("/v/" + m[1]), ThumbURL: cover, CoverURL: cover,
			Score: ParseScore(Text(Find(a, Class("value")))), ReleaseDate: NormDate(Text(Find(a, Class("meta")))),
			Actors: []string{},
		})
	}
	return out
}

func javdbLabelIs(label string, keys ...string) bool {
	l := strings.ToLower(strings.TrimRight(strings.TrimSpace(label), ":：  "))
	for _, k := range keys {
		if l == strings.ToLower(k) {
			return true
		}
	}
	return false
}

// GetMovie implements Provider.
func (p *Javdb) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	id = p.javdbID(id)
	if id == "" {
		return nil, fmt.Errorf("JAVDB: empty id: %w", metadata.ErrNotFound)
	}
	body, err := p.fetchPage(ctx, p.URL("/v/"+url.PathEscape(id)))
	if err != nil {
		return nil, err
	}
	doc, err := ParseHTML(body)
	if err != nil {
		return nil, err
	}
	titleNode := Find(doc, Tag("h2"), Class("title"))
	if titleNode == nil {
		return nil, fmt.Errorf("JAVDB %s: %w", id, metadata.ErrNotFound)
	}
	m := &metadata.Movie{
		ID: id, Provider: p.Name(), Homepage: p.URL("/v/" + id),
		Actors: []string{}, Genres: []string{}, SourceIDs: map[string]string{p.Name(): id},
	}
	var femaleSeen, nonMaleActors []string
	for _, blk := range FindAll(doc, Tag("div"), Class("panel-block")) {
		st := Find(blk, Tag("strong"))
		if st == nil {
			continue
		}
		label := Text(st)
		val := Find(blk, Tag("span"), Class("value"))
		if val == nil {
			continue
		}
		vtext := Text(val)
		links := func() []string {
			var o []string
			for _, a := range FindAll(val, Tag("a")) {
				if t := Text(a); t != "" {
					o = append(o, t)
				}
			}
			return o
		}
		switch {
		case javdbLabelIs(label, "番號", "番号", "ID"):
			m.Number = strings.Join(strings.Fields(vtext), "")
		case javdbLabelIs(label, "日期", "Released Date", "發行日期", "发行日期"):
			m.ReleaseDate = NormDate(vtext)
		case javdbLabelIs(label, "時長", "时长", "Duration"):
			m.Runtime = ParseMinutes(vtext)
		case javdbLabelIs(label, "導演", "导演", "Director"):
			m.Director = Text(Find(val, Tag("a")))
			if m.Director == "" {
				m.Director = vtext
			}
		case javdbLabelIs(label, "片商", "Maker"):
			m.Maker = FirstNonEmpty(Text(Find(val, Tag("a"))), vtext)
		case javdbLabelIs(label, "發行", "发行", "Publisher"):
			m.Label = FirstNonEmpty(Text(Find(val, Tag("a"))), vtext)
		case javdbLabelIs(label, "系列", "Series"):
			m.Series = FirstNonEmpty(Text(Find(val, Tag("a"))), vtext)
		case javdbLabelIs(label, "評分", "评分", "Rating"):
			m.Score = ParseScore(vtext)
		case javdbLabelIs(label, "類別", "类别", "Tags"):
			m.Genres = links()
		case javdbLabelIs(label, "演員", "演员", "Actor(s)", "Actors", "Actor"):
			for n := val.FirstChild; n != nil; n = n.NextSibling {
				if n.Type != html.ElementNode || n.Data != "a" {
					continue
				}
				name := Text(n)
				if name == "" {
					continue
				}
				isFemale := false
				isMale := false
				for s := n.NextSibling; s != nil; s = s.NextSibling {
					if s.Type == html.TextNode && strings.TrimSpace(s.Data) == "" {
						continue
					}
					if s.Type == html.ElementNode && s.Data == "strong" {
						if HasClass(s, "female") {
							isFemale = true
						}
						if HasClass(s, "male") {
							isMale = true
						}
					}
					break
				}
				if isFemale {
					femaleSeen = append(femaleSeen, name)
				}
				if !isMale {
					nonMaleActors = append(nonMaleActors, name)
				}
			}
		}
	}
	m.Actors = metadata.FilterKnownJAVMaleActors(metadata.UniqueStrings(femaleSeen))
	if len(m.Actors) == 0 {
		m.Actors = metadata.FilterKnownJAVMaleActors(metadata.UniqueStrings(nonMaleActors))
	}
	if m.Actors == nil {
		m.Actors = []string{}
	}
	if m.Genres == nil {
		m.Genres = []string{}
	}
	m.Tags = append([]string(nil), m.Genres...)
	if m.Number == "" {
		m.Number = Text(Find(titleNode, Tag("strong")))
	}
	m.OriginalNumber = m.Number
	cur := Text(Find(titleNode, Class("current-title")))
	orig := Text(Find(titleNode, Class("origin-title")))
	if cur == "" {
		cur = StripTitleNumber(Text(titleNode), m.Number)
	}
	m.Title = StripTitleNumber(cur, m.Number)
	m.OriginalTitle = FirstNonEmpty(StripTitleNumber(orig, m.Number), m.Title)
	if img := Find(doc, Class("column-video-cover")); img != nil {
		if im := Find(img, Tag("img")); im != nil {
			c := p.Abs(FirstNonEmpty(Attr(im, "src"), Attr(im, "data-src")))
			m.CoverURL, m.BigCoverURL, m.ThumbURL, m.BigThumbURL = c, c, c, c
		}
	}
	if pi := Find(doc, Class("preview-images")); pi != nil {
		for _, a := range FindAll(pi, Tag("a"), Class("tile-item")) {
			if href := Attr(a, "href"); href != "" && !strings.HasPrefix(href, "#") {
				m.ExtraFanart = append(m.ExtraFanart, p.Abs(href))
			}
		}
		m.ExtraFanart = metadata.UniqueStrings(m.ExtraFanart)
	}
	if pv := Find(doc, ID("preview-video")); pv != nil {
		if s := Find(pv, Tag("source")); s != nil {
			m.TrailerURL = p.Abs(Attr(s, "src"))
		}
	}
	return m, nil
}
