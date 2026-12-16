package providers

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

// fc2Name is the registry name of the FC2 provider.
const fc2Name = "FC2"

const fc2DefaultRoot = "https://adult.contents.fc2.com"

var (
	fc2NumberRe  = regexp.MustCompile(`(?i)FC2[-_\s]*(?:PPV)?[-_\s]*(\d{5,9})`)
	fc2DigitsRe  = regexp.MustCompile(`^\d{6,9}$`)
	fc2ArticleRe = regexp.MustCompile(`^/article/(\d+)/?$`)
	fc2HMSRe     = regexp.MustCompile(`\b(\d{1,2}):(\d{2}):(\d{2})\b`)
	fc2MSRe      = regexp.MustCompile(`\b(\d{1,3}):(\d{2})\b`)
	fc2ReleaseRe = regexp.MustCompile(`販売日\s*[:：]?\s*((?:19|20)\d{2}\s*[-/.年]\s*\d{1,2}\s*[-/.月]\s*\d{1,2})`)
	fc2SiteSuff  = regexp.MustCompile(`\s*[-|｜]\s*FC2.*$`)
)

func init() {
	Register(fc2Name, func(opts Options) Provider { return NewFC2(opts) })
}

// FC2 scrapes FC2 content market (adult.contents.fc2.com) article pages.
type FC2 struct{ *Base }

// NewFC2 builds the FC2 provider.
func NewFC2(opts Options) *FC2 {
	return &FC2{Base: NewBase(fc2Name, fc2DefaultRoot, opts)}
}

// fc2ExtractID returns the FC2 article id found in s ("FC2-PPV-1234567", "FC2-1234567", "1234567").
func fc2ExtractID(s string) string {
	s = strings.TrimSpace(s)
	if m := fc2NumberRe.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	if fc2DigitsRe.MatchString(s) {
		return s
	}
	return ""
}

// MatchURL implements URLProvider.
func (p *FC2) MatchURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", false
	}
	rootHost := ""
	if r, err := url.Parse(p.Root); err == nil {
		rootHost = strings.ToLower(r.Host)
	}
	h := strings.ToLower(u.Host)
	if !strings.HasSuffix(h, "fc2.com") && h != rootHost {
		return "", false
	}
	if m := fc2ArticleRe.FindStringSubmatch(u.Path); m != nil {
		return m[1], true
	}
	return "", false
}

func (p *FC2) articleURL(id string) string { return p.URL("/article/" + id + "/") }

func (p *FC2) cookie() string {
	if c := strings.TrimSpace(p.Opts.Cookie); c != "" {
		if strings.Contains(c, "wei6H=") {
			return c
		}
		return strings.TrimRight(c, "; ") + "; wei6H=1"
	}
	return "wei6H=1"
}

// Search resolves the number straight to the article page (no listing available).
func (p *FC2) Search(ctx context.Context, q Query) ([]metadata.SearchCandidate, error) {
	var id string
	for _, t := range q.Terms() {
		if id = fc2ExtractID(t); id != "" {
			break
		}
	}
	if id == "" {
		return nil, nil
	}
	m, err := p.GetMovie(ctx, id)
	if err != nil {
		if errors.Is(err, metadata.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if m == nil {
		return nil, nil
	}
	c := m.ToCandidate()
	return []metadata.SearchCandidate{c}, nil
}

// GetMovie fetches and parses the article page.
func (p *FC2) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	aid := fc2ExtractID(id)
	if aid == "" {
		return nil, fmt.Errorf("FC2: invalid id %q: %w", id, metadata.ErrNotFound)
	}
	u := p.articleURL(aid)
	body, err := p.Get(ctx, u, map[string]string{"Cookie": p.cookie()})
	if err != nil {
		return nil, err
	}
	m, err := fc2ParseDetail(body, aid, p.Root, u)
	if err != nil {
		return nil, err
	}
	return m, nil
}

// fc2ParseDetail extracts a Movie from an article page.
func fc2ParseDetail(body []byte, id, root, pageURL string) (*metadata.Movie, error) {
	doc, err := ParseHTML(body)
	if err != nil {
		return nil, err
	}
	var h3Title string
	if h := Find(doc, Tag("h3")); h != nil {
		h3Title = Text(h)
	}
	if err := checkHTMLDocError(doc, pageURL, h3Title); err != nil {
		return nil, err
	}
	title := h3Title
	if title == "" {
		title = fc2SiteSuff.ReplaceAllString(Meta(doc, "og:title"), "")
	}
	title = CleanText(title)
	if title == "" {
		return nil, fmt.Errorf("FC2 article %s: %w", id, metadata.ErrNotFound)
	}
	number := "FC2-PPV-" + id
	m := &metadata.Movie{
		ID:             id,
		Number:         number,
		OriginalNumber: number,
		Title:          title,
		OriginalTitle:  title,
		Provider:       fc2Name,
		Homepage:       pageURL,
		Actors:         []string{},
		Genres:         []string{},
		SourceIDs:      map[string]string{fc2Name: id},
	}
	text := Text(doc)

	// seller -> maker
	if n := Find(doc, Class("items_article_headerInfo")); n != nil {
		if a := Find(n, Tag("a"), AttrContains("href", "/users/")); a != nil {
			m.Maker = Text(a)
		}
	}
	if m.Maker == "" {
		if a := Find(doc, Tag("a"), AttrContains("href", "/users/")); a != nil {
			m.Maker = Text(a)
		}
	}
	m.Label = m.Maker

	// release date
	if r := fc2ReleaseRe.FindStringSubmatch(text); r != nil {
		m.ReleaseDate = NormDate(r[1])
	}
	if m.ReleaseDate == "" {
		m.ReleaseDate = NormDate(Meta(doc, "article:published_time"))
	}

	// duration
	var durText string
	if n := Find(doc, Class("items_article_MainitemThumb")); n != nil {
		durText = Text(n)
	}
	if hm := fc2HMSRe.FindStringSubmatch(durText); hm != nil {
		h, _ := strconv.Atoi(hm[1])
		mi, _ := strconv.Atoi(hm[2])
		s, _ := strconv.Atoi(hm[3])
		m.Runtime = h*60 + mi
		if s >= 30 {
			m.Runtime++
		}
	} else if mm := fc2MSRe.FindStringSubmatch(durText); mm != nil {
		mi, _ := strconv.Atoi(mm[1])
		m.Runtime = mi
	}

	// tags
	if n := Find(doc, Class("items_article_TagArea")); n != nil {
		for _, a := range FindAll(n, Tag("a")) {
			if t := CleanText(Text(a)); t != "" {
				m.Genres = append(m.Genres, t)
			}
		}
		m.Genres = metadata.UniqueStrings(m.Genres)
		m.Tags = append([]string(nil), m.Genres...)
	}

	// summary
	m.Summary = CleanText(Meta(doc, "og:description"))
	if m.Summary == "" {
		m.Summary = CleanText(Meta(doc, "description"))
	}
	m.OriginalSummary = m.Summary

	// images
	cover := AbsURL(root, Meta(doc, "og:image"))
	m.CoverURL, m.ThumbURL, m.BigCoverURL, m.BigThumbURL = cover, cover, cover, cover
	if area := Find(doc, Class("items_article_SampleImagesArea")); area != nil {
		seen := map[string]bool{}
		for _, img := range FindAll(area, Tag("img")) {
			src := FirstNonEmpty(Attr(img, "data-src"), Attr(img, "src"))
			if par := img.Parent; par != nil && par.Data == "a" {
				src = FirstNonEmpty(Attr(par, "href"), src)
			}
			src = AbsURL(root, src)
			if src != "" && !seen[src] {
				seen[src] = true
				m.ExtraFanart = append(m.ExtraFanart, src)
			}
		}
		if cover == "" && len(m.ExtraFanart) > 0 {
			m.CoverURL, m.ThumbURL, m.BigCoverURL, m.BigThumbURL = m.ExtraFanart[0], m.ExtraFanart[0], m.ExtraFanart[0], m.ExtraFanart[0]
		}
	}
	if v := Find(doc, Tag("video"), HasAttr("src")); v != nil {
		m.TrailerURL = AbsURL(root, Attr(v, "src"))
	}
	return m, nil
}
