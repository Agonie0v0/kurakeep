package providers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const tpdbTestList = `{"data":[{"id":"abc-123","title":"Test Scene","slug":"site-test-scene","date":"2022-03-04","url":"https://theporndb.net/scenes/site-test-scene",
"performers":[{"name":"Jane Doe"}],"site":{"name":"Test Site"},"posters":{"large":"https://cdn.theporndb.net/p.jpg","medium":"https://cdn.theporndb.net/pm.jpg"}}]}`

const tpdbTestScene = `{"data":{"id":"abc-123","title":"Test Scene","slug":"site-test-scene","description":"A description","date":"2022-03-04","duration":1800,"rating":4.2,
"url":"https://theporndb.net/scenes/site-test-scene","performers":[{"name":"Jane Doe"},{"name":"John Roe"}],"tags":[{"name":"tagA"}],"directors":[{"name":"Dir X"}],
"site":{"name":"Test Site"},"posters":{"large":"https://cdn.theporndb.net/p.jpg","full":"https://cdn.theporndb.net/pf.jpg","medium":"https://cdn.theporndb.net/pm.jpg"}}}`

type tpdbTestState struct {
	paths []string
	auth  string
}

func tpdbTestServer(t *testing.T, st *tpdbTestState) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if st != nil {
			st.paths = append(st.paths, r.URL.RequestURI())
			st.auth = r.Header.Get("Authorization")
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/scenes" && r.URL.Query().Get("parse") == "site test":
			_, _ = w.Write([]byte(tpdbTestList))
		case r.URL.Path == "/scenes":
			_, _ = w.Write([]byte(`{"data":[]}`))
		case r.URL.Path == "/scenes/abc-123":
			_, _ = w.Write([]byte(tpdbTestScene))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTPDBSearchAndGetMovie(t *testing.T) {
	st := &tpdbTestState{}
	srv := tpdbTestServer(t, st)
	p := NewTPDB(Options{BaseURL: srv.URL, APIKey: "secret-key", Extra: map[string]string{"timeout_sec": "5"}})
	if p.Name() != "TPDB" {
		t.Fatalf("name = %s", p.Name())
	}
	cands, err := p.Search(context.Background(), Query{Text: "site test", Number: "ignored"})
	if err != nil || len(cands) != 1 {
		t.Fatalf("search: %v %v", cands, err)
	}
	if cands[0].ID != "abc-123" || cands[0].Provider != "TPDB" || cands[0].ReleaseDate != "2022-03-04" {
		t.Fatalf("candidate = %+v", cands[0])
	}
	if st.auth != "Bearer secret-key" || !strings.Contains(st.paths[0], "parse=site+test") {
		t.Fatalf("request = %v auth=%q", st.paths, st.auth)
	}
	m, err := p.GetMovie(context.Background(), cands[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.Title != "Test Scene" || m.Runtime != 30 || m.Maker != "Test Site" || m.Director != "Dir X" || len(m.Actors) != 2 || m.Score != 4.2 {
		t.Fatalf("movie = %+v", m)
	}
	if m.Provider != "TPDB" || m.SourceIDs["TPDB"] != "abc-123" {
		t.Fatalf("provider/source ids = %s %v", m.Provider, m.SourceIDs)
	}
}

func TestTPDBSearchFallsBackToNumber(t *testing.T) {
	st := &tpdbTestState{}
	srv := tpdbTestServer(t, st)
	p := NewTPDB(Options{BaseURL: srv.URL, APIKey: "k"})
	cands, err := p.Search(context.Background(), Query{Number: "site test"})
	if err != nil || len(cands) != 1 {
		t.Fatalf("search by number: %v %v", cands, err)
	}
}

func TestTPDBNoResultAndNotFound(t *testing.T) {
	srv := tpdbTestServer(t, nil)
	p := NewTPDB(Options{BaseURL: srv.URL, APIKey: "k"})
	cands, err := p.Search(context.Background(), Query{Text: "nothing here"})
	if err != nil || cands != nil {
		t.Fatalf("no-result: %v %v", cands, err)
	}
	if cands, err := p.Search(context.Background(), Query{}); err != nil || cands != nil {
		t.Fatalf("empty query: %v %v", cands, err)
	}
	if _, err := p.GetMovie(context.Background(), "missing"); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestTPDBMissingAPIKey(t *testing.T) {
	srv := tpdbTestServer(t, nil)
	p := NewTPDB(Options{BaseURL: srv.URL})
	_, err := p.Search(context.Background(), Query{Text: "site test"})
	if err == nil || !strings.Contains(err.Error(), "TPDB API Key 未配置") {
		t.Fatalf("want missing key error, got %v", err)
	}
	if _, err := p.GetMovie(context.Background(), "abc-123"); err == nil {
		t.Fatal("GetMovie without key must fail")
	}
}

func TestTPDBUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Unauthenticated"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()
	p := NewTPDB(Options{BaseURL: srv.URL, APIKey: "bad"})
	if _, err := p.Search(context.Background(), Query{Text: "x"}); err == nil {
		t.Fatal("expected unauthorized error")
	}
}

func TestTPDBFetchImageDelegates(t *testing.T) {
	p := NewTPDB(Options{APIKey: "k"})
	// host outside the whitelist is rejected by the client before any network access
	if _, _, err := p.FetchImage(context.Background(), "https://evil.example.com/a.jpg"); err == nil {
		t.Fatal("expected whitelist rejection")
	}
}

func TestTPDBRegistered(t *testing.T) {
	p, ok := New("tpdb", Options{APIKey: "k"})
	if !ok || p.Name() != "TPDB" {
		t.Fatalf("registry: %v %v", p, ok)
	}
	if _, ok := p.(interface {
		FetchImage(ctx context.Context, url string) ([]byte, string, error)
	}); !ok {
		t.Fatal("FetchImage not exposed")
	}
}

type stubDoer struct {
	calls atomic.Int32
	base  *http.Client
}

func (d *stubDoer) Do(req *http.Request) (*http.Response, error) {
	d.calls.Add(1)
	return d.base.Do(req)
}

func TestTPDBUsesOptionsHTTPDoer(t *testing.T) {
	srv := tpdbTestServer(t, nil)
	doer := &stubDoer{base: srv.Client()}
	p := NewTPDB(Options{BaseURL: srv.URL, APIKey: "k", HTTP: doer})
	if _, err := p.Search(context.Background(), Query{Text: "site test"}); err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if _, err := p.GetMovie(context.Background(), "abc-123"); err != nil {
		t.Fatalf("GetMovie failed: %v", err)
	}
	if doer.calls.Load() != 2 {
		t.Fatalf("TPDB bypassed opts.HTTP doer: calls=%d, want 2", doer.calls.Load())
	}
}
