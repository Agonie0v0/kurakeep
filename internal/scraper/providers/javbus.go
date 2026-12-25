package providers

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const javbusDefaultRoot = "https://www.javbus.com"

// Javbus scrapes JavBus.
type Javbus struct{ *Base }

// NewJavbus builds the JAVBUS provider.
func NewJavbus(opts Options) *Javbus { return &Javbus{NewBase("JAVBUS", javbusDefaultRoot, opts)} }

func init() { Register("JAVBUS", func(o Options) Provider { return NewJavbus(o) }) }

var (
	javbusLangRe  = regexp.MustCompile(`^/(?:ja|en|ko|zh|cn|tw)(?:/|$)`)
	javbusIDRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_\-.]*$`)
	javbusReserve = map[string]bool{"search": true, "uncensored": true, "star": true, "genre": true, "studio": true, "label": true, "director": true, "series": true, "actresses": true, "forum": true, "doc": true, "page": true}
)

var javbusDefaultCookies = []struct {
	key  string
	pair string
}{
	{key: "existmag", pair: "existmag=all"},
	{key: "age", pair: "age=verified"},
	{key: "dv", pair: "dv=1"},
}

func (p *Javbus) headers() map[string]string {
	parts := make([]string, 0, 4)
	seen := make(map[string]bool)
	for _, seg := range strings.Split(p.Opts.Cookie, ";") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		parts = append(parts, seg)
		if k, _, ok := strings.Cut(seg, "="); ok {
			seen[strings.ToLower(strings.TrimSpace(k))] = true
		}
	}
	for _, def := range javbusDefaultCookies {
		if !seen[def.key] {
			parts = append(parts, def.pair)
		}
	}
	return map[string]string{"Cookie": strings.Join(parts, "; ")}
}

// javbusIDFromPath extracts the detail id ("SSIS-001") from a URL path, or "".
func javbusIDFromPath(path string) string {
	path = javbusLangRe.ReplaceAllString(path, "/")
	path = strings.Trim(path, "/")
	if path == "" || strings.Contains(path, "/") || javbusReserve[strings.ToLower(path)] || !javbusIDRe.MatchString(path) {
		return ""
	}
	return path
}

// MatchURL implements URLProvider.
func (p *Javbus) MatchURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", false
	}
	rootU, _ := url.Parse(p.Root)
	host := strings.ToLower(u.Hostname())
	if !(strings.Contains(host, "javbus") || strings.Contains(host, "busjav") || strings.Contains(host, "buscdn") || (rootU != nil && host == strings.ToLower(rootU.Hostname()))) {
		return "", false
	}
	if id := javbusIDFromPath(u.Path); id != "" {
		return id, true
	}
	return "", false
}

func javbusCheck(resp *Response) error {
	head := strings.ToLower(string(resp.Body[:min(len(resp.Body), 2048)]))
	if strings.Contains(head, "<title>just a moment") || strings.Contains(head, "<title>attention required") {
		return &HTTPError{Status: 403, URL: resp.URL, Snippet: "JAVBUS Cloudflare challenge"}
	}
	if strings.Contains(head, "driver-verify") && strings.Contains(head, "age") {
		return &HTTPError{Status: 403, URL: resp.URL, Snippet: "JAVBUS age verification wall"}
	}
	if doc, err := ParseHTML(resp.Body); err == nil {
		if err := checkHTMLDocError(doc, resp.URL, Text(Find(doc, Tag("h3")))); err != nil {
			return err
		}
	}
	return nil
}

func (p *Javbus) fetchPage(ctx context.Context, u string) ([]byte, error) {
	resp, err := p.Fetch(ctx, "GET", u, nil, p.headers())
	if err != nil {
		return nil, err
	}
	if err := javbusCheck(resp); err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// Search implements Provider.
func (p *Javbus) Search(ctx context.Context, q Query) ([]metadata.SearchCandidate, error) {
	terms := q.Terms()
	for _, t := range terms {
		for _, prefix := range []string{"/search/", "/uncensored/search/"} {
			body, err := p.fetchPage(ctx, p.URL(prefix+url.PathEscape(t)))
			if err != nil {
				if errors.Is(err, metadata.ErrNotFound) {
					continue // javbus answers 404 for an empty result set
				}
				return nil, err
			}
			cands := p.parseSearch(body)
			if len(cands) == 0 {
				continue
			}
			sort.SliceStable(cands, func(i, j int) bool {
				return javbusTier(cands[i].Number, terms) > javbusTier(cands[j].Number, terms)
			})
			return cands, nil
		}
	}
	return nil, nil
}

func javbusTier(n string, terms []string) int {
	best := 0
	for _, t := range terms {
		if v := metadata.NumberMatchTier(n, t); v > best {
			best = v
		}
	}
	return best
}

func (p *Javbus) parseSearch(body []byte) []metadata.SearchCandidate {
	doc, err := ParseHTML(body)
	if err != nil {
		return nil
	}
	var out []metadata.SearchCandidate
	for _, a := range FindAll(doc, Tag("a"), Class("movie-box")) {
		href := p.Abs(Attr(a, "href"))
		u, err := url.Parse(href)
		if err != nil {
			continue
		}
		id := javbusIDFromPath(u.Path)
		if id == "" {
			// uncensored detail pages share the "/<id>" form; use the last segment
			segs := strings.Split(strings.Trim(u.Path, "/"), "/")
			id = segs[len(segs)-1]
		}
		if id == "" {
			continue
		}
		img := Find(a, Tag("img"))
		dates := FindAll(a, Tag("date"))
		number, date := id, ""
		if len(dates) > 0 {
			number = FirstNonEmpty(Text(dates[0]), id)
		}
		if len(dates) > 1 {
			date = NormDate(Text(dates[1]))
		}
		cover := p.Abs(Attr(img, "src"))
		out = append(out, metadata.SearchCandidate{
			ID: id, Number: number, Title: StripTitleNumber(FirstNonEmpty(Attr(img, "title"), Text(Find(a, Tag("span")))), number),
			Provider: p.Name(), Homepage: href, ThumbURL: cover, CoverURL: cover, ReleaseDate: date, Actors: []string{},
		})
	}
	return out
}

// GetMovie implements Provider.
func (p *Javbus) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	if m, ok := p.MatchURL(id); ok {
		id = m
	}
	id = strings.Trim(strings.TrimSpace(id), "/")
	if id == "" {
		return nil, fmt.Errorf("JAVBUS: empty id: %w", metadata.ErrNotFound)
	}
	body, err := p.fetchPage(ctx, p.URL("/"+url.PathEscape(id)))
	if err != nil {
		return nil, err
	}
	doc, err := ParseHTML(body)
	if err != nil {
		return nil, err
	}
	h3 := Text(Find(doc, Tag("h3")))
	if h3 == "" {
		return nil, fmt.Errorf("JAVBUS %s: %w", id, metadata.ErrNotFound)
	}
	m := &metadata.Movie{
		ID: id, Provider: p.Name(), Homepage: p.URL("/" + id),
		Actors: []string{}, Genres: []string{}, SourceIDs: map[string]string{p.Name(): id},
	}
	info := Find(doc, Class("info"))
	if info != nil {
		for _, row := range FindAll(info, Tag("p")) {
			hd := Find(row, Class("header"))
			if hd == nil || row.Data != "p" {
				continue
			}
			label := strings.TrimRight(Text(hd), ":： ")
			val := strings.TrimSpace(strings.TrimPrefix(Text(row), Text(hd)))
			switch label {
			case "識別碼", "识别码", "品番", "ID":
				m.Number = val
			case "發行日期", "发行日期", "発売日", "Release Date":
				m.ReleaseDate = NormDate(val)
			case "長度", "长度", "収録時間", "Length":
				m.Runtime = ParseMinutes(val)
			case "導演", "导演", "監督", "Director":
				m.Director = val
			case "製作商", "制作商", "メーカー", "Studio":
				m.Maker = val
			case "發行商", "发行商", "レーベル", "Label":
				m.Label = val
			case "系列", "シリーズ", "Series":
				m.Series = val
			}
		}
	}
	var genres []string
	for _, a := range FindAll(doc, Tag("span"), Class("genre")) {
		if Find(a, Tag("label")) != nil {
			if t := Text(Find(a, Tag("a"))); t != "" {
				genres = append(genres, t)
			}
		}
	}
	m.Genres = metadata.UniqueStrings(genres)
	if m.Genres == nil {
		m.Genres = []string{}
	}
	m.Tags = append([]string(nil), m.Genres...)
	var actors []string
	actorAvatars := make(map[string]string)
	for _, a := range FindAll(doc, Class("star-name")) {
		if t := FirstNonEmpty(Attr(Find(a, Tag("a")), "title"), Text(a)); t != "" {
			actors = append(actors, t)
		}
	}
	for _, box := range FindAll(doc, Class("avatar-box")) {
		img := Find(box, Tag("img"))
		name := FirstNonEmpty(Text(Find(box, Tag("span"))), Attr(img, "title"), Attr(img, "alt"), Text(box))
		if name == "" {
			continue
		}
		actors = append(actors, name)
		rawSrc := FirstNonEmpty(Attr(img, "src"), Attr(img, "data-src"))
		absSrc := p.Abs(rawSrc)
		if !isPlaceholderActorAvatar(absSrc) {
			if _, exists := actorAvatars[name]; !exists {
				actorAvatars[name] = absSrc
			}
		}
	}
	m.Actors = metadata.UniqueStrings(actors)
	if m.Actors == nil {
		m.Actors = []string{}
	}
	if len(actorAvatars) > 0 {
		m.ActorAvatars = actorAvatars
	}
	if m.Number == "" {
		m.Number = id
	}
	m.OriginalNumber = m.Number
	m.Title = StripTitleNumber(h3, m.Number)
	m.OriginalTitle = m.Title
	if big := Find(doc, Tag("a"), Class("bigImage")); big != nil {
		img := Find(big, Tag("img"))
		cover := p.Abs(FirstNonEmpty(Attr(img, "src"), Attr(big, "href")))
		m.CoverURL, m.BigCoverURL = cover, cover
		m.BigThumbURL = cover
		m.ThumbURL = javbusThumb(cover)
		if m.ThumbURL == "" {
			m.ThumbURL = cover
		}
	}
	var samples []string
	if wf := Find(doc, ID("sample-waterfall")); wf != nil {
		for _, a := range FindAll(wf, Tag("a"), Class("sample-box")) {
			if h := Attr(a, "href"); h != "" {
				samples = append(samples, p.Abs(h))
			}
		}
	}
	m.ExtraFanart = metadata.UniqueStrings(samples)
	return m, nil
}

var javbusCoverRe = regexp.MustCompile(`^(.*)/pics/cover/([^/]+)_b\.jpg$`)

// javbusThumb derives the portrait thumb (/pics/thumb/<x>.jpg) from the landscape cover (/pics/cover/<x>_b.jpg).
func javbusThumb(cover string) string {
	if m := javbusCoverRe.FindStringSubmatch(cover); m != nil {
		return m[1] + "/pics/thumb/" + m[2] + ".jpg"
	}
	return ""
}

func isPlaceholderActorAvatar(rawURL string) bool {
	u := strings.ToLower(strings.TrimSpace(rawURL))
	if u == "" {
		return true
	}
	if strings.Contains(u, "nowprinting") ||
		strings.Contains(u, "noimage") ||
		strings.Contains(u, "no_image") ||
		strings.Contains(u, "no-image") ||
		strings.Contains(u, "noavatar") ||
		strings.Contains(u, "no_avatar") ||
		strings.Contains(u, "no-avatar") {
		return true
	}
	base := u
	if parsed, err := url.Parse(u); err == nil && parsed.Path != "" {
		if idx := strings.LastIndex(parsed.Path, "/"); idx >= 0 {
			base = strings.ToLower(parsed.Path[idx+1:])
		}
	}
	return strings.HasPrefix(base, "default.") ||
		strings.HasPrefix(base, "default_") ||
		strings.HasPrefix(base, "default-") ||
		strings.Contains(base, "_default") ||
		strings.Contains(base, "-default")
}
