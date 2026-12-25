package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const (
	stashName        = "STASHDB"
	stashDefaultRoot = "https://stashdb.org"
	stashPerPage     = 10
)

var stashErrNoKey = errors.New("StashDB API Key 未配置")

const stashSceneFields = `id title details date release_date duration director code
urls { url }
studio { id name parent { id name } }
performers { performer { id name disambiguation gender aliases } }
tags { id name }
images { id url width height }`

const (
	stashQueryByFingerprint = `query FindScenesBySceneFingerprints($fingerprints: [[FingerprintQueryInput!]!]!) {
  findScenesBySceneFingerprints(fingerprints: $fingerprints) { ` + stashSceneFields + ` }
}`
	stashQueryByText = `query QueryScenes($input: SceneQueryInput!) {
  queryScenes(input: $input) { count scenes { ` + stashSceneFields + ` } }
}`
	stashQueryByTerm = `query SearchScene($term: String!) {
  searchScene(term: $term) { ` + stashSceneFields + ` }
}`
	stashQueryByID = `query FindScene($id: ID!) {
  findScene(id: $id) { ` + stashSceneFields + ` }
}`
)

func init() {
	Register(stashName, func(opts Options) Provider { return NewStashDB(opts) })
}

// StashDB queries the StashDB GraphQL API.
type StashDB struct{ *Base }

// normalizeStashBase trims trailing slashes and an optional trailing /graphql
// segment so both root URLs and /graphql endpoints work without duplication.
func normalizeStashBase(raw string) string {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if strings.HasSuffix(strings.ToLower(u), "/graphql") {
		u = strings.TrimRight(u[:len(u)-len("/graphql")], "/")
	}
	return u
}

// NewStashDB builds the StashDB provider.
func NewStashDB(opts Options) *StashDB {
	opts.BaseURL = normalizeStashBase(opts.BaseURL)
	return &StashDB{Base: NewBase(stashName, stashDefaultRoot, opts)}
}

func (p *StashDB) graphqlURL() string {
	if base := normalizeStashBase(p.Root); base != "" {
		return base + "/graphql"
	}
	return p.URL("/graphql")
}

type stashScene struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Details     string `json:"details"`
	Date        string `json:"date"`
	ReleaseDate string `json:"release_date"`
	Duration    *int   `json:"duration"`
	Director    string `json:"director"`
	Code        string `json:"code"`
	URLs        []struct {
		URL string `json:"url"`
	} `json:"urls"`
	Studio *struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Parent *struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"parent"`
	} `json:"studio"`
	Performers []struct {
		Performer struct {
			ID             string   `json:"id"`
			Name           string   `json:"name"`
			Disambiguation string   `json:"disambiguation"`
			Gender         string   `json:"gender"`
			Aliases        []string `json:"aliases"`
		} `json:"performer"`
	} `json:"performers"`
	Tags []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"tags"`
	Images []struct {
		ID     string `json:"id"`
		URL    string `json:"url"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	} `json:"images"`
}

type stashFingerprint struct {
	Hash      string `json:"hash"`
	Algorithm string `json:"algorithm"`
}

type stashGraphQLError struct {
	Message string `json:"message"`
}

// stashGraphQL posts a query and decodes response.data into out.
func (p *StashDB) stashGraphQL(ctx context.Context, query string, vars map[string]any, out any) error {
	if strings.TrimSpace(p.Opts.APIKey) == "" {
		return stashErrNoKey
	}
	payload, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}
	resp, err := p.Fetch(ctx, http.MethodPost, p.graphqlURL(), payload, map[string]string{
		"Content-Type": "application/json",
		"Accept":       "application/json",
		"ApiKey":       strings.TrimSpace(p.Opts.APIKey),
	})
	if err != nil {
		var he *HTTPError
		if errors.As(err, &he) && (he.Status == http.StatusUnauthorized || he.Status == http.StatusForbidden) {
			return fmt.Errorf("StashDB API Key 无效或无权限 (HTTP %d)", he.Status)
		}
		return err
	}
	var env struct {
		Data   json.RawMessage     `json:"data"`
		Errors []stashGraphQLError `json:"errors"`
	}
	if err := json.Unmarshal(resp.Body, &env); err != nil {
		return fmt.Errorf("StashDB 响应解析失败: %w", err)
	}
	if len(env.Errors) > 0 {
		msgs := make([]string, 0, len(env.Errors))
		for _, e := range env.Errors {
			msgs = append(msgs, e.Message)
		}
		return fmt.Errorf("StashDB GraphQL error: %s", strings.Join(msgs, "; "))
	}
	if out == nil || len(env.Data) == 0 || string(env.Data) == "null" {
		return nil
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return fmt.Errorf("StashDB 数据解析失败: %w", err)
	}
	return nil
}

// Search looks scenes up by fingerprint (Oshash/Phash) or by text.
func (p *StashDB) Search(ctx context.Context, q Query) ([]metadata.SearchCandidate, error) {
	if strings.TrimSpace(p.Opts.APIKey) == "" {
		return nil, stashErrNoKey
	}
	var scenes []stashScene
	var err error
	fpMatched := false
	if fps := stashFingerprints(q); len(fps) > 0 {
		scenes, err = p.byFingerprint(ctx, fps)
		if err != nil {
			return nil, err
		}
		fpMatched = len(scenes) > 0
	}
	if len(scenes) == 0 {
		text := strings.TrimSpace(q.Text)
		if text == "" {
			text = strings.TrimSpace(q.Number)
		}
		if text != "" {
			scenes, err = p.byText(ctx, text)
			if err != nil {
				return nil, err
			}
		}
	}
	if len(scenes) == 0 {
		return nil, nil
	}
	out := make([]metadata.SearchCandidate, 0, len(scenes))
	seen := map[string]bool{}
	for _, s := range scenes {
		if s.ID == "" || seen[s.ID] {
			continue
		}
		seen[s.ID] = true
		cand := p.stashMovie(s).ToCandidate()
		cand.FingerprintMatched = fpMatched
		out = append(out, cand)
	}
	return out, nil
}

func stashFingerprints(q Query) []stashFingerprint {
	var fps []stashFingerprint
	if h := strings.TrimSpace(q.Oshash); h != "" {
		fps = append(fps, stashFingerprint{Hash: h, Algorithm: "OSHASH"})
	}
	if h := strings.TrimSpace(q.Phash); h != "" {
		fps = append(fps, stashFingerprint{Hash: h, Algorithm: "PHASH"})
	}
	return fps
}

func (p *StashDB) byFingerprint(ctx context.Context, fps []stashFingerprint) ([]stashScene, error) {
	// one batch entry holding every fingerprint of the file; the API returns one scene list per entry
	var data struct {
		Found [][]stashScene `json:"findScenesBySceneFingerprints"`
	}
	vars := map[string]any{"fingerprints": [][]stashFingerprint{fps}}
	if err := p.stashGraphQL(ctx, stashQueryByFingerprint, vars, &data); err != nil {
		return nil, err
	}
	var out []stashScene
	for _, l := range data.Found {
		out = append(out, l...)
	}
	return out, nil
}

func (p *StashDB) byText(ctx context.Context, text string) ([]stashScene, error) {
	var data struct {
		Query struct {
			Scenes []stashScene `json:"scenes"`
		} `json:"queryScenes"`
	}
	vars := map[string]any{"input": map[string]any{"text": text, "per_page": stashPerPage}}
	err := p.stashGraphQL(ctx, stashQueryByText, vars, &data)
	if err == nil && len(data.Query.Scenes) > 0 {
		return data.Query.Scenes, nil
	}
	if err != nil && (errors.Is(err, stashErrNoKey) || ctx.Err() != nil) {
		return nil, err
	}
	// fallback: searchScene(term:)
	var data2 struct {
		Scenes []stashScene `json:"searchScene"`
	}
	if err2 := p.stashGraphQL(ctx, stashQueryByTerm, map[string]any{"term": text}, &data2); err2 != nil {
		if err != nil {
			return nil, err
		}
		return nil, err2
	}
	if err != nil && len(data2.Scenes) == 0 {
		return nil, err
	}
	return data2.Scenes, nil
}

// GetMovie fetches a scene by its StashDB id.
func (p *StashDB) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	id = strings.TrimSpace(id)
	if strings.TrimSpace(p.Opts.APIKey) == "" {
		return nil, stashErrNoKey
	}
	if id == "" {
		return nil, fmt.Errorf("StashDB: empty id: %w", metadata.ErrNotFound)
	}
	var data struct {
		Scene *stashScene `json:"findScene"`
	}
	if err := p.stashGraphQL(ctx, stashQueryByID, map[string]any{"id": id}, &data); err != nil {
		return nil, err
	}
	if data.Scene == nil || data.Scene.ID == "" {
		return nil, fmt.Errorf("StashDB scene %s: %w", id, metadata.ErrNotFound)
	}
	m := p.stashMovie(*data.Scene)
	return &m, nil
}

// stashMovie maps a GraphQL scene onto metadata.Movie.
func (p *StashDB) stashMovie(s stashScene) metadata.Movie {
	title := CleanText(s.Title)
	number := strings.TrimSpace(s.Code)
	if number == "" {
		number = s.ID
	}
	m := metadata.Movie{
		ID:              s.ID,
		Number:          number,
		OriginalNumber:  number,
		Title:           title,
		OriginalTitle:   title,
		Summary:         strings.TrimSpace(s.Details),
		OriginalSummary: strings.TrimSpace(s.Details),
		Provider:        stashName,
		Homepage:        p.Root + "/scenes/" + s.ID,
		Director:        strings.TrimSpace(s.Director),
		ReleaseDate:     NormDate(FirstNonEmpty(s.ReleaseDate, s.Date)),
		Actors:          []string{},
		Genres:          []string{},
		SourceIDs:       map[string]string{stashName: s.ID},
	}
	if s.Duration != nil && *s.Duration > 0 {
		m.Runtime = int(math.Round(float64(*s.Duration) / 60.0))
		if m.Runtime == 0 {
			m.Runtime = 1
		}
	}
	if s.Studio != nil {
		m.Label = strings.TrimSpace(s.Studio.Name)
		m.Maker = m.Label
		if s.Studio.Parent != nil && strings.TrimSpace(s.Studio.Parent.Name) != "" {
			m.Maker = strings.TrimSpace(s.Studio.Parent.Name)
		}
	}
	for _, pf := range s.Performers {
		switch strings.ToUpper(strings.TrimSpace(pf.Performer.Gender)) {
		case "MALE", "TRANSGENDER_MALE", "INTERSEX":
			continue
		}
		if n := strings.TrimSpace(pf.Performer.Name); n != "" {
			m.Actors = append(m.Actors, n)
		}
	}
	m.Actors = metadata.FilterKnownJAVMaleActors(metadata.UniqueStrings(m.Actors))
	if m.Actors == nil {
		m.Actors = []string{}
	}
	for _, t := range s.Tags {
		if n := strings.TrimSpace(t.Name); n != "" {
			m.Genres = append(m.Genres, n)
		}
	}
	m.Genres = metadata.UniqueStrings(m.Genres)
	if len(m.Genres) > 0 {
		m.Tags = append([]string(nil), m.Genres...)
	}

	// images: landscape -> cover family, portrait -> poster
	type img struct {
		url  string
		w, h int
	}
	var land, port []img
	for _, i := range s.Images {
		u := strings.TrimSpace(i.URL)
		if u == "" {
			continue
		}
		if i.Height > i.Width && i.Width > 0 {
			port = append(port, img{u, i.Width, i.Height})
		} else {
			land = append(land, img{u, i.Width, i.Height})
		}
	}
	widest := func(l []img) []img {
		c := append([]img(nil), l...)
		sort.SliceStable(c, func(a, b int) bool { return c[a].w > c[b].w })
		return c
	}
	if len(land) > 0 {
		w := widest(land)
		m.CoverURL = land[0].url
		m.ThumbURL = land[0].url
		m.BigCoverURL = w[0].url
		m.BigThumbURL = w[0].url
		for _, i := range land {
			if i.url != land[0].url {
				m.ExtraFanart = append(m.ExtraFanart, i.url)
			}
		}
	}
	if len(port) > 0 {
		w := widest(port)
		m.PosterURL = w[0].url
		if w[0].h >= 1000 {
			m.HDPosterURL = w[0].url
		}
		if m.CoverURL == "" {
			m.CoverURL, m.ThumbURL, m.BigCoverURL, m.BigThumbURL = w[0].url, w[0].url, w[0].url, w[0].url
		}
	}
	return m
}
