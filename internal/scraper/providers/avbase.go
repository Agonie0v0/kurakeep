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

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const avbaseDefaultRoot = "https://www.avbase.net"

// Avbase scrapes AVBASE (a Next.js site: data comes from the __NEXT_DATA__ JSON blob, HTML anchors are a fallback).
type Avbase struct{ *Base }

// NewAvbase builds the AVBASE provider.
func NewAvbase(opts Options) *Avbase { return &Avbase{NewBase("AVBASE", avbaseDefaultRoot, opts)} }

func init() { Register("AVBASE", func(o Options) Provider { return NewAvbase(o) }) }

var avbaseNumberLikeRe = regexp.MustCompile(`^[A-Za-z0-9]{1,12}[-_]?\d{2,6}[A-Za-z]?$`)

// ---- liberal JSON getters ----------------------------------------------------------------

func avbaseStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		case json.Number:
			return v.String()
		}
	}
	return ""
}

func avbaseMap(v any) map[string]any { m, _ := v.(map[string]any); return m }

func avbaseArr(v any) []any { a, _ := v.([]any); return a }

// avbaseName reads a string, or the name of an object ({"name": ...} or {"actor": {"name": ...}}).
func avbaseName(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case map[string]any:
		if s := avbaseStr(x, "name", "title"); s != "" {
			return s
		}
		if actor := avbaseMap(x["actor"]); actor != nil {
			return avbaseStr(actor, "name", "title")
		}
	case []any:
		if len(x) > 0 {
			return avbaseName(x[0])
		}
	}
	return ""
}

func avbaseMapIsMale(m map[string]any) bool {
	if m == nil {
		return false
	}
	if isMale, ok := m["is_male"].(bool); ok && isMale {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(avbaseStr(m, "gender", "sex"))) {
	case "male", "m", "man", "男":
		return true
	}
	return false
}

func avbaseCastIsMale(m map[string]any) bool {
	if m == nil {
		return false
	}
	if avbaseMapIsMale(m) {
		return true
	}
	return avbaseMapIsMale(avbaseMap(m["actor"]))
}

func (p *Avbase) collectCastAvatars(v any, dst map[string]string) {
	for _, e := range avbaseArr(v) {
		c := avbaseMap(e)
		if c == nil || avbaseCastIsMale(c) {
			continue
		}
		actorObj := avbaseMap(c["actor"])
		name := avbaseStr(c, "name", "title")
		if name == "" && actorObj != nil {
			name = avbaseStr(actorObj, "name", "title")
		}
		if name == "" || metadata.IsKnownJAVMaleActor(name) {
			continue
		}
		if _, exists := dst[name]; exists {
			continue
		}
		rawImg := avbaseStr(c, "image_url", "thumb", "avatar_url", "image")
		if rawImg == "" && actorObj != nil {
			rawImg = avbaseStr(actorObj, "image_url", "thumb", "avatar_url", "image")
		}
		absImg := p.Abs(rawImg)
		if !isPlaceholderActorAvatar(absImg) {
			dst[name] = absImg
		}
	}
}

func avbaseNames(v any) []string {
	var out []string
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if obj := avbaseMap(e); obj != nil && avbaseCastIsMale(obj) {
				continue
			}
			if n := avbaseName(e); n != "" {
				out = append(out, n)
			}
		}
	case string:
		out = SplitNames(x)
	}
	return metadata.UniqueStrings(out)
}

// avbaseImages flattens strings / {l,url,src} objects.
func avbaseImages(v any) []string {
	var out []string
	for _, e := range avbaseArr(v) {
		switch x := e.(type) {
		case string:
			out = append(out, x)
		case map[string]any:
			if s := avbaseStr(x, "l", "large", "url", "src", "image_url", "s"); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func avbasePageProps(body []byte) map[string]any {
	doc, err := ParseHTML(body)
	if err != nil {
		return nil
	}
	raw := ScriptByID(doc, "__NEXT_DATA__")
	if raw == "" {
		return nil
	}
	var root map[string]any
	if err := json.Unmarshal([]byte(raw), &root); err != nil {
		return nil
	}
	return avbaseMap(avbaseMap(root["props"])["pageProps"])
}

func avbaseWorkID(w map[string]any) string { return avbaseStr(w, "work_id", "id", "slug") }

// MatchURL implements URLProvider.
func (p *Avbase) MatchURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", false
	}
	rootU, _ := url.Parse(p.Root)
	host := strings.ToLower(u.Hostname())
	if !(strings.Contains(host, "avbase") || (rootU != nil && host == strings.ToLower(rootU.Hostname()))) {
		return "", false
	}
	path := u.EscapedPath()
	i := strings.Index(path, "/works/")
	if i < 0 {
		return "", false
	}
	rest := strings.Trim(path[i+len("/works/"):], "/")
	if rest == "" || strings.Contains(rest, "/") {
		return "", false
	}
	id, err := url.PathUnescape(rest)
	if err != nil {
		return "", false
	}
	return id, true
}

// Search implements Provider.
func (p *Avbase) Search(ctx context.Context, q Query) ([]metadata.SearchCandidate, error) {
	terms := q.Terms()
	for _, t := range terms {
		searchURL := p.QueryURL("/works", url.Values{"q": {t}})
		body, err := p.Get(ctx, searchURL, nil)
		if err != nil {
			if errors.Is(err, metadata.ErrNotFound) {
				continue
			}
			return nil, err
		}
		cands := p.parseSearch(body)
		if len(cands) == 0 {
			if err := checkHTMLBodyError(body, searchURL); err != nil {
				if errors.Is(err, metadata.ErrNotFound) {
					continue
				}
				return nil, err
			}
			continue
		}
		sort.SliceStable(cands, func(i, j int) bool {
			return avbaseTier(cands[i].Number, terms) > avbaseTier(cands[j].Number, terms)
		})
		return cands, nil
	}
	return nil, nil
}

func avbaseTier(n string, terms []string) int {
	best := 0
	for _, t := range terms {
		if v := metadata.NumberMatchTier(n, t); v > best {
			best = v
		}
	}
	return best
}

func (p *Avbase) parseSearch(body []byte) []metadata.SearchCandidate {
	var out []metadata.SearchCandidate
	if props := avbasePageProps(body); props != nil {
		for _, e := range avbaseArr(props["works"]) {
			w := avbaseMap(e)
			id := avbaseWorkID(w)
			if w == nil || id == "" {
				continue
			}
			number := avbaseStr(w, "prefix", "number", "display_id")
			if number == "" && avbaseNumberLikeRe.MatchString(id) {
				number = strings.ToUpper(id)
			}
			var thumb string
			for _, pr := range avbaseArr(w["products"]) {
				if t := avbaseStr(avbaseMap(pr), "image_url", "thumbnail_url"); t != "" {
					thumb = p.Abs(t)
					break
				}
			}
			actors := metadata.FilterKnownJAVMaleActors(avbaseNames(w["casts"]))
			if actors == nil {
				actors = []string{}
			}
			out = append(out, metadata.SearchCandidate{
				ID: id, Number: number, Title: StripTitleNumber(avbaseStr(w, "title"), number), Provider: p.Name(),
				Homepage: p.URL("/works/" + url.PathEscape(id)), ThumbURL: thumb, CoverURL: thumb,
				Actors: actors, ReleaseDate: NormDate(avbaseStr(w, "min_date", "release_date", "date")),
			})
		}
		if len(out) > 0 {
			return out
		}
	}
	doc, err := ParseHTML(body)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	for _, a := range FindAll(doc, Tag("a"), AttrContains("href", "/works/")) {
		id, ok := p.MatchURL(p.Abs(Attr(a, "href")))
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		number := ""
		if avbaseNumberLikeRe.MatchString(id) {
			number = strings.ToUpper(id)
		}
		img := Find(a, Tag("img"))
		cover := p.Abs(FirstNonEmpty(Attr(img, "data-src"), Attr(img, "src")))
		out = append(out, metadata.SearchCandidate{
			ID: id, Number: number, Title: StripTitleNumber(FirstNonEmpty(Text(a), Attr(img, "alt")), number), Provider: p.Name(),
			Homepage: p.URL("/works/" + url.PathEscape(id)), ThumbURL: cover, CoverURL: cover, Actors: []string{},
		})
	}
	return out
}

// GetMovie implements Provider.
func (p *Avbase) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	if m, ok := p.MatchURL(id); ok {
		id = m
	}
	id = strings.Trim(strings.TrimSpace(id), "/")
	if id == "" {
		return nil, fmt.Errorf("AVBASE: empty id: %w", metadata.ErrNotFound)
	}
	body, err := p.Get(ctx, p.URL("/works/"+url.PathEscape(id)), nil)
	if err != nil {
		return nil, err
	}
	home := p.URL("/works/" + url.PathEscape(id))
	if props := avbasePageProps(body); props != nil {
		if w := avbaseMap(props["work"]); w != nil {
			return p.movieFromWork(id, home, w), nil
		}
	}
	// HTML fallback
	doc, err := ParseHTML(body)
	if err != nil {
		return nil, err
	}
	if err := checkHTMLDocError(doc, home); err != nil {
		return nil, err
	}
	title := FirstNonEmpty(Text(Find(doc, Tag("h1"))), Meta(doc, "og:title"))
	if title == "" {
		return nil, fmt.Errorf("AVBASE %s: %w", id, metadata.ErrNotFound)
	}
	number := ""
	if avbaseNumberLikeRe.MatchString(id) {
		number = strings.ToUpper(id)
	}
	cover := p.Abs(Meta(doc, "og:image"))
	sum := Meta(doc, "og:description")
	return &metadata.Movie{
		ID: id, Number: number, OriginalNumber: number, Title: StripTitleNumber(title, number), OriginalTitle: StripTitleNumber(title, number),
		Summary: sum, OriginalSummary: sum, Provider: p.Name(), Homepage: home,
		Actors: []string{}, Genres: []string{}, ThumbURL: cover, CoverURL: cover, BigCoverURL: cover,
		SourceIDs: map[string]string{p.Name(): id},
	}, nil
}

func (p *Avbase) movieFromWork(id, home string, w map[string]any) *metadata.Movie {
	number := avbaseStr(w, "prefix", "number", "display_id")
	if number == "" && avbaseNumberLikeRe.MatchString(id) {
		number = strings.ToUpper(id)
	}
	title := avbaseStr(w, "title")
	m := &metadata.Movie{
		ID: id, Number: number, OriginalNumber: number, Provider: p.Name(), Homepage: home,
		ReleaseDate: NormDate(avbaseStr(w, "min_date", "release_date", "date")),
		Actors:      metadata.FilterKnownJAVMaleActors(avbaseNames(w["casts"])), Genres: avbaseNames(w["genres"]),
		Director: avbaseName(w["director"]), Maker: avbaseName(w["maker"]), Label: avbaseName(w["label"]), Series: avbaseName(w["series"]),
	}
	actorAvatars := make(map[string]string)
	p.collectCastAvatars(w["casts"], actorAvatars)

	var samples, genres []string
	for _, e := range avbaseArr(w["products"]) {
		pr := avbaseMap(e)
		if pr == nil {
			continue
		}
		p.collectCastAvatars(pr["casts"], actorAvatars)
		if title == "" {
			title = avbaseStr(pr, "title")
		}
		if img := avbaseStr(pr, "image_url", "cover_url"); img != "" && m.CoverURL == "" {
			m.CoverURL = p.Abs(img)
		}
		if img := avbaseStr(pr, "thumbnail_url", "thumb_url"); img != "" && m.ThumbURL == "" {
			m.ThumbURL = p.Abs(img)
		}
		for _, s := range avbaseImages(pr["sample_image_urls"]) {
			samples = append(samples, p.Abs(s))
		}
		if m.Maker == "" {
			m.Maker = avbaseName(pr["maker"])
		}
		if m.Label == "" {
			m.Label = avbaseName(pr["label"])
		}
		if m.Series == "" {
			m.Series = avbaseName(pr["series"])
		}
		if m.Director == "" {
			m.Director = avbaseName(pr["director"])
		}
		if m.Summary == "" {
			m.Summary = avbaseStr(pr, "description", "summary", "comment", "synopsis")
		}
		if m.Runtime == 0 {
			m.Runtime = ParseMinutes(avbaseStr(pr, "volume", "runtime", "duration"))
		}
		if m.ReleaseDate == "" {
			m.ReleaseDate = NormDate(avbaseStr(pr, "date", "release_date"))
		}
		if m.TrailerURL == "" {
			m.TrailerURL = p.Abs(avbaseStr(pr, "sample_movie_url", "trailer_url"))
		}
		genres = append(genres, avbaseNames(pr["genres"])...)
		if info := avbaseMap(pr["iteminfo"]); info != nil {
			genres = append(genres, avbaseNames(info["genre"])...)
		}
	}
	if m.Summary == "" {
		m.Summary = avbaseStr(w, "description", "summary")
	}
	if m.Runtime == 0 {
		m.Runtime = ParseMinutes(avbaseStr(w, "volume", "runtime"))
	}
	m.Genres = metadata.UniqueStrings(append(m.Genres, genres...))
	if m.Genres == nil {
		m.Genres = []string{}
	}
	m.Tags = append([]string(nil), m.Genres...)
	if m.Actors == nil {
		m.Actors = []string{}
	}
	if len(actorAvatars) > 0 {
		m.ActorAvatars = actorAvatars
	}
	if m.ThumbURL == "" {
		m.ThumbURL = m.CoverURL
	}
	m.BigCoverURL, m.BigThumbURL = m.CoverURL, m.CoverURL
	m.ExtraFanart = metadata.UniqueStrings(samples)
	m.Title = StripTitleNumber(title, number)
	m.OriginalTitle = m.Title
	m.OriginalSummary = m.Summary
	m.SourceIDs = map[string]string{p.Name(): m.ID}
	return m
}
