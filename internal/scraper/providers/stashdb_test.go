package providers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const stashTestScene = `{"id":"scene-1","title":"Stash Test Scene","details":"Some details","date":"2021-05-06","release_date":"2021-05-07","duration":1805,
"director":"Dir Y","code":"ST-001","urls":[{"url":"https://example.com/s"}],
"studio":{"id":"s1","name":"Child Studio","parent":{"id":"s0","name":"Parent Network"}},
"performers":[{"performer":{"id":"p1","name":"Alice","disambiguation":"x","aliases":["Al"]}},{"performer":{"id":"p2","name":"Bob","disambiguation":"","aliases":[]}}],
"tags":[{"id":"t1","name":"tag one"},{"id":"t2","name":"tag two"}],
"images":[{"id":"i1","url":"https://cdn.stashdb.org/small.jpg","width":640,"height":360},
{"id":"i2","url":"https://cdn.stashdb.org/portrait.jpg","width":800,"height":1200},
{"id":"i3","url":"https://cdn.stashdb.org/big.jpg","width":1920,"height":1080}]}`

type stashTestRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

type stashTestState struct {
	reqs   []stashTestRequest
	apiKey string
	method string
	path   string
}

func stashTestServer(t *testing.T, st *stashTestState) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var req stashTestRequest
		_ = json.Unmarshal(b, &req)
		if st != nil {
			st.reqs = append(st.reqs, req)
			st.apiKey = r.Header.Get("ApiKey")
			st.method = r.Method
			st.path = r.URL.Path
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "findScenesBySceneFingerprints("):
			fp, _ := json.Marshal(req.Variables["fingerprints"])
			if strings.Contains(string(fp), "abcd1234") {
				_, _ = w.Write([]byte(`{"data":{"findScenesBySceneFingerprints":[[` + stashTestScene + `]]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"findScenesBySceneFingerprints":[[]]}}`))
		case strings.Contains(req.Query, "queryScenes("):
			in, _ := req.Variables["input"].(map[string]any)
			switch in["text"] {
			case "ST-001":
				_, _ = w.Write([]byte(`{"data":{"queryScenes":{"count":1,"scenes":[` + stashTestScene + `]}}}`))
			case "gql-error":
				_, _ = w.Write([]byte(`{"errors":[{"message":"boom"}],"data":null}`))
			default:
				_, _ = w.Write([]byte(`{"data":{"queryScenes":{"count":0,"scenes":[]}}}`))
			}
		case strings.Contains(req.Query, "searchScene("):
			if req.Variables["term"] == "fallback-term" {
				_, _ = w.Write([]byte(`{"data":{"searchScene":[` + stashTestScene + `]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"searchScene":[]}}`))
		case strings.Contains(req.Query, "findScene("):
			if req.Variables["id"] == "scene-1" {
				_, _ = w.Write([]byte(`{"data":{"findScene":` + stashTestScene + `}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"findScene":null}}`))
		default:
			http.Error(w, "bad query", 400)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestStashDBSearchText(t *testing.T) {
	st := &stashTestState{}
	srv := stashTestServer(t, st)
	p := NewStashDB(Options{BaseURL: srv.URL, APIKey: "stash-key"})
	if p.Name() != "STASHDB" {
		t.Fatalf("name = %s", p.Name())
	}
	cands, err := p.Search(context.Background(), Query{Number: "ST-001"})
	if err != nil || len(cands) != 1 {
		t.Fatalf("search: %v %v", cands, err)
	}
	c := cands[0]
	if c.ID != "scene-1" || c.Number != "ST-001" || c.Provider != "STASHDB" || c.ReleaseDate != "2021-05-07" {
		t.Fatalf("candidate = %+v", c)
	}
	if c.PosterURL != "https://cdn.stashdb.org/portrait.jpg" || c.CoverURL != "https://cdn.stashdb.org/small.jpg" {
		t.Fatalf("images = %s %s", c.PosterURL, c.CoverURL)
	}
	if st.apiKey != "stash-key" || st.method != "POST" || st.path != "/graphql" {
		t.Fatalf("request = %+v", st)
	}
	in, _ := st.reqs[0].Variables["input"].(map[string]any)
	if in["text"] != "ST-001" || in["per_page"].(float64) != 10 {
		t.Fatalf("input = %v", in)
	}
}

func TestStashDBSearchFingerprint(t *testing.T) {
	st := &stashTestState{}
	srv := stashTestServer(t, st)
	p := NewStashDB(Options{BaseURL: srv.URL, APIKey: "k"})
	cands, err := p.Search(context.Background(), Query{Oshash: "abcd1234", Phash: "ffff0000", Text: "ignored"})
	if err != nil || len(cands) != 1 || cands[0].ID != "scene-1" {
		t.Fatalf("fingerprint search: %v %v", cands, err)
	}
	if len(st.reqs) != 1 {
		t.Fatalf("expected a single fingerprint request, got %d", len(st.reqs))
	}
	raw, _ := json.Marshal(st.reqs[0].Variables["fingerprints"])
	if string(raw) != `[[{"algorithm":"OSHASH","hash":"abcd1234"},{"algorithm":"PHASH","hash":"ffff0000"}]]` {
		t.Fatalf("fingerprints = %s", raw)
	}
}

func TestStashDBFingerprintMissFallsBackToText(t *testing.T) {
	st := &stashTestState{}
	srv := stashTestServer(t, st)
	p := NewStashDB(Options{BaseURL: srv.URL, APIKey: "k"})
	cands, err := p.Search(context.Background(), Query{Phash: "deadbeef", Number: "ST-001"})
	if err != nil || len(cands) != 1 || len(st.reqs) != 2 {
		t.Fatalf("got %v %v reqs=%d", cands, err, len(st.reqs))
	}
}

func TestStashDBSearchTermFallback(t *testing.T) {
	st := &stashTestState{}
	srv := stashTestServer(t, st)
	p := NewStashDB(Options{BaseURL: srv.URL, APIKey: "k"})
	cands, err := p.Search(context.Background(), Query{Text: "fallback-term"})
	if err != nil || len(cands) != 1 || len(st.reqs) != 2 {
		t.Fatalf("got %v %v reqs=%d", cands, err, len(st.reqs))
	}
}

func TestStashDBNoResult(t *testing.T) {
	srv := stashTestServer(t, nil)
	p := NewStashDB(Options{BaseURL: srv.URL, APIKey: "k"})
	cands, err := p.Search(context.Background(), Query{Text: "nothing"})
	if err != nil || cands != nil {
		t.Fatalf("no-result: %v %v", cands, err)
	}
	if cands, err := p.Search(context.Background(), Query{}); err != nil || cands != nil {
		t.Fatalf("empty: %v %v", cands, err)
	}
}

func TestStashDBGetMovie(t *testing.T) {
	srv := stashTestServer(t, nil)
	p := NewStashDB(Options{BaseURL: srv.URL, APIKey: "k"})
	m, err := p.GetMovie(context.Background(), "scene-1")
	if err != nil {
		t.Fatal(err)
	}
	if m.Title != "Stash Test Scene" || m.Summary != "Some details" || m.Number != "ST-001" || m.Director != "Dir Y" || m.Runtime != 30 {
		t.Fatalf("movie = %+v", m)
	}
	if m.ReleaseDate != "2021-05-07" || m.Maker != "Parent Network" || m.Label != "Child Studio" {
		t.Fatalf("date/studio = %s %s %s", m.ReleaseDate, m.Maker, m.Label)
	}
	if len(m.Actors) != 2 || m.Actors[0] != "Alice" || len(m.Genres) != 2 || len(m.Tags) != 2 {
		t.Fatalf("actors/genres = %v %v", m.Actors, m.Genres)
	}
	if m.CoverURL != "https://cdn.stashdb.org/small.jpg" || m.BigCoverURL != "https://cdn.stashdb.org/big.jpg" ||
		m.PosterURL != "https://cdn.stashdb.org/portrait.jpg" || m.HDPosterURL != m.PosterURL {
		t.Fatalf("images = %s %s %s", m.CoverURL, m.BigCoverURL, m.PosterURL)
	}
	if len(m.ExtraFanart) != 1 || m.SourceIDs["STASHDB"] != "scene-1" || m.Homepage != srv.URL+"/scenes/scene-1" {
		t.Fatalf("misc = %v %v %s", m.ExtraFanart, m.SourceIDs, m.Homepage)
	}
}

func TestStashDBNotFound(t *testing.T) {
	srv := stashTestServer(t, nil)
	p := NewStashDB(Options{BaseURL: srv.URL, APIKey: "k"})
	if _, err := p.GetMovie(context.Background(), "nope"); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestStashDBMissingAPIKey(t *testing.T) {
	srv := stashTestServer(t, nil)
	p := NewStashDB(Options{BaseURL: srv.URL})
	if _, err := p.Search(context.Background(), Query{Text: "x"}); err == nil || !strings.Contains(err.Error(), "StashDB API Key 未配置") {
		t.Fatalf("search err = %v", err)
	}
	if _, err := p.GetMovie(context.Background(), "scene-1"); err == nil || !strings.Contains(err.Error(), "StashDB API Key 未配置") {
		t.Fatalf("getmovie err = %v", err)
	}
}

func TestStashDBGraphQLErrors(t *testing.T) {
	srv := stashTestServer(t, nil)
	p := NewStashDB(Options{BaseURL: srv.URL, APIKey: "k"})
	_, err := p.Search(context.Background(), Query{Text: "gql-error"})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("want graphql error, got %v", err)
	}
}

func TestStashDBUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusUnauthorized)
	}))
	defer srv.Close()
	p := NewStashDB(Options{BaseURL: srv.URL, APIKey: "bad"})
	if _, err := p.GetMovie(context.Background(), "scene-1"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("want 401 error, got %v", err)
	}
}

func TestStashDBRegistered(t *testing.T) {
	p, ok := New("stashdb", Options{})
	if !ok || p.Name() != "STASHDB" {
		t.Fatalf("registry: %v %v", p, ok)
	}
}

func TestStashDBPerformerGenderFilter(t *testing.T) {
	const genderScene = `{"id":"scene-gender","title":"Gender Filter Scene","date":"2024-05-01","code":"GF-001",
"performers":[
  {"performer":{"id":"p1","name":"Alice","gender":"FEMALE"}},
  {"performer":{"id":"p2","name":"Bob","gender":"MALE"}},
  {"performer":{"id":"p3","name":"Charlie","gender":"transgender_male"}},
  {"performer":{"id":"p4","name":"Dana","gender":"INTERSEX"}},
  {"performer":{"id":"p5","name":"Eva","gender":"TRANSGENDER_FEMALE"}},
  {"performer":{"id":"p6","name":"Fay","gender":""}},
  {"performer":{"id":"p7","name":"貞松大輔","gender":""}}
]}`
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var req stashTestRequest
		_ = json.Unmarshal(b, &req)
		gotQuery = req.Query
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"findScene":` + genderScene + `}}`))
	}))
	defer srv.Close()

	p := NewStashDB(Options{BaseURL: srv.URL, APIKey: "k"})
	m, err := p.GetMovie(context.Background(), "scene-gender")
	if err != nil {
		t.Fatalf("GetMovie failed: %v", err)
	}
	if !strings.Contains(gotQuery, "gender") {
		t.Fatalf("GraphQL query must request performer gender, got: %s", gotQuery)
	}
	want := "Alice,Eva,Fay"
	if got := strings.Join(m.Actors, ","); got != want {
		t.Fatalf("Actors = %v, want [%s]", m.Actors, want)
	}
}
