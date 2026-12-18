package providers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"golang.org/x/text/encoding/japanese"
)

const uncTestPondoJSON = `{"MovieID":"010120_001","Title":"テスト一本道","Desc":"一本道の説明","Actor":"山田 花子","ActressesJa":["山田 花子","鈴木 愛"],
"UCNAME":["巨乳","美少女","巨乳"],"Release":"2020-01-01","Duration":3630,"ThumbHigh":"/assets/sample/010120_001/str.jpg","ThumbMed":"https://img.example/med.jpg",
"MovieThumb":"/assets/thumb.jpg","Series":"テストシリーズ","AvgRating":4.5,"SampleFiles":[{"URL":"/s/1.jpg"}]}`

const uncTestCaribPage = `<html><head><meta charset="euc-jp"></head><body>
<div class="heading"><h1 itemprop="name">カリビアンテスト</h1></div>
<div class="movie-info"><ul>
<li class="movie-spec"><span class="spec-title">出演</span><span class="spec-content"><a class="spec-item">佐藤 ゆき</a><a class="spec-item">田中 みお</a></span></li>
<li class="movie-spec"><span class="spec-title">配信日</span><span class="spec-content">2020/02/02</span></li>
<li class="movie-spec"><span class="spec-title">再生時間</span><span class="spec-content">01:05:00</span></li>
<li class="movie-spec"><span class="spec-title">シリーズ</span><span class="spec-content"><a>カリブシリーズ</a></span></li>
<li class="movie-spec"><span class="spec-title">タグ</span><span class="spec-content"><a class="spec-item">美乳</a><a class="spec-item">中出し</a></span></li>
</ul></div>
<p class="movie-comment">カリビアンの説明文</p>
<div class="movie-gallery"><a href="/moviepages/020220-002/images/gallery/01.jpg"><img src="/moviepages/020220-002/images/gallery/thumb/01.jpg"></a>
<a href="/moviepages/020220-002/images/gallery/02.jpg">x</a></div>
</body></html>`

const uncTestHeyzoPage = `<html><head><meta charset="utf-8"><title>x</title></head><body>
<div id="movie"><h1>ヘイゾーテスト</h1></div>
<table class="movieInfo">
<tr class="table-release-day"><td>公開日</td><td>2021-03-04</td></tr>
<tr class="table-actor"><td>出演</td><td><a class="actor"><span>高橋 りな</span></a></td></tr>
<tr class="table-series"><td>シリーズ</td><td>ヘイゾーシリーズ</td></tr>
<tr class="table-tag"><td>タグ</td><td><a>素人</a><a>制服</a></td></tr>
</table>
<p class="memo">ヘイゾーの説明</p>
<a href="/contents/3000/0123/gallery/001.jpg">g1</a>
</body></html>`

type uncTestState struct {
	calls []string
	hdr   http.Header
}

func uncTestServer(t *testing.T, st *uncTestState) *httptest.Server {
	t.Helper()
	enc := japanese.EUCJP.NewEncoder()
	caribEUC, err := enc.String(uncTestCaribPage)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if st != nil {
			st.calls = append(st.calls, r.URL.Path)
			st.hdr = r.Header.Clone()
		}
		switch r.URL.Path {
		case "/dyn/phpauto/movie_details/movie_id/010120_001.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(uncTestPondoJSON))
		case "/moviepages/020220-002/index.html":
			w.Header().Set("Content-Type", "text/html; charset=EUC-JP")
			_, _ = w.Write([]byte(caribEUC))
		case "/moviepages/0123/index.html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(uncTestHeyzoPage))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestUncensoredPondo(t *testing.T) {
	st := &uncTestState{}
	srv := uncTestServer(t, st)
	p := NewUncensored(Options{BaseURL: srv.URL, UserAgent: "UA-unc"})
	cands, err := p.Search(context.Background(), Query{Number: "010120-001"})
	if err != nil || len(cands) != 1 {
		t.Fatalf("search: %v %v", cands, err)
	}
	c := cands[0]
	if c.ID != "1pondo:010120_001" || c.Number != "010120-001" || c.Provider != "UNCENSORED" || c.ReleaseDate != "2020-01-01" {
		t.Fatalf("candidate = %+v", c)
	}
	if st.hdr.Get("User-Agent") != "UA-unc" {
		t.Fatalf("UA not forwarded: %v", st.hdr)
	}
	m, err := p.GetMovie(context.Background(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.Title != "テスト一本道" || m.Summary != "一本道の説明" || m.Runtime != 61 || m.Series != "テストシリーズ" || m.Score != 4.5 {
		t.Fatalf("movie = %+v", m)
	}
	if len(m.Actors) != 2 || len(m.Genres) != 2 || m.Maker != "一本道" {
		t.Fatalf("actors/genres/maker = %v %v %s", m.Actors, m.Genres, m.Maker)
	}
	if m.CoverURL != srv.URL+"/assets/sample/010120_001/str.jpg" || m.ThumbURL != "https://img.example/med.jpg" {
		t.Fatalf("images = %s %s", m.CoverURL, m.ThumbURL)
	}
	if len(m.ExtraFanart) != 1 || m.SourceIDs["UNCENSORED"] != c.ID || m.Homepage != srv.URL+"/movies/010120_001/" {
		t.Fatalf("misc = %v %v %s", m.ExtraFanart, m.SourceIDs, m.Homepage)
	}
	// underscore spelling routes the same
	if cs, err := p.Search(context.Background(), Query{Number: "010120_001"}); err != nil || len(cs) != 1 {
		t.Fatalf("underscore: %v %v", cs, err)
	}
}

func TestUncensoredCaribFallbackAndEUCJP(t *testing.T) {
	st := &uncTestState{}
	srv := uncTestServer(t, st)
	p := NewUncensored(Options{BaseURL: srv.URL})
	cands, err := p.Search(context.Background(), Query{Number: "020220-002"})
	if err != nil || len(cands) != 1 {
		t.Fatalf("search: %v %v", cands, err)
	}
	// 1pondo is tried first (404) and Caribbeancom answers
	if len(st.calls) != 2 || !strings.Contains(st.calls[0], "movie_details") {
		t.Fatalf("calls = %v", st.calls)
	}
	c := cands[0]
	if c.ID != "caribbeancom:020220-002" || c.Number != "020220-002" || c.Title != "カリビアンテスト" {
		t.Fatalf("candidate = %+v", c)
	}
	m, err := p.GetMovie(context.Background(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.ReleaseDate != "2020-02-02" || m.Runtime != 65 || m.Series != "カリブシリーズ" || m.Summary != "カリビアンの説明文" {
		t.Fatalf("movie = %+v", m)
	}
	if len(m.Actors) != 2 || m.Actors[0] != "佐藤 ゆき" || len(m.Genres) != 2 || m.Maker != "カリビアンコム" {
		t.Fatalf("actors/genres = %v %v %s", m.Actors, m.Genres, m.Maker)
	}
	if m.CoverURL != srv.URL+"/moviepages/020220-002/images/l_l.jpg" {
		t.Fatalf("cover = %s", m.CoverURL)
	}
	if len(m.ExtraFanart) != 2 || m.ExtraFanart[0] != srv.URL+"/moviepages/020220-002/images/gallery/01.jpg" {
		t.Fatalf("fanart = %v", m.ExtraFanart)
	}
}

func TestUncensoredHeyzo(t *testing.T) {
	srv := uncTestServer(t, nil)
	for _, n := range []string{"HEYZO-0123", "heyzo 123", "HEYZO0123"} {
		p := NewUncensored(Options{BaseURL: srv.URL})
		cands, err := p.Search(context.Background(), Query{Number: n})
		if err != nil || len(cands) != 1 {
			t.Fatalf("%s: %v %v", n, cands, err)
		}
		if cands[0].ID != "heyzo:0123" || cands[0].Number != "HEYZO-0123" {
			t.Fatalf("candidate = %+v", cands[0])
		}
	}
	p := NewUncensored(Options{BaseURL: srv.URL})
	m, err := p.GetMovie(context.Background(), "heyzo:0123")
	if err != nil {
		t.Fatal(err)
	}
	if m.Title != "ヘイゾーテスト" || m.ReleaseDate != "2021-03-04" || len(m.Actors) != 1 || m.Actors[0] != "高橋 りな" {
		t.Fatalf("movie = %+v", m)
	}
	if m.Series != "ヘイゾーシリーズ" || len(m.Genres) != 2 || m.Summary != "ヘイゾーの説明" {
		t.Fatalf("movie = %+v", m)
	}
	if m.CoverURL != srv.URL+"/contents/3000/0123/images/player_thumbnail.jpg" || len(m.ExtraFanart) != 1 {
		t.Fatalf("images = %s %v", m.CoverURL, m.ExtraFanart)
	}
}

func TestUncensoredAliasesAndSiteHint(t *testing.T) {
	srv := uncTestServer(t, nil)
	for _, name := range []string{"1PONDO", "CARIBBEANCOM", "HEYZO", "10MUSUME", "PACOPACOMAMA", "UNCENSORED"} {
		p, ok := New(name, Options{BaseURL: srv.URL})
		if !ok || p.Name() != name {
			t.Fatalf("alias %s: %v %v", name, p, ok)
		}
	}
	// 1PONDO alias only tries 1pondo
	st := &uncTestState{}
	srv2 := uncTestServer(t, st)
	p, _ := New("1PONDO", Options{BaseURL: srv2.URL})
	cands, err := p.Search(context.Background(), Query{Number: "020220-002"})
	if err != nil || cands != nil || len(st.calls) != 1 {
		t.Fatalf("pondo hint: %v %v %v", cands, err, st.calls)
	}
	// Caribbeancom alias goes straight to caribbeancom
	st.calls = nil
	p, _ = New("CARIBBEANCOM", Options{BaseURL: srv2.URL})
	cands, err = p.Search(context.Background(), Query{Number: "020220-002"})
	if err != nil || len(cands) != 1 || cands[0].Provider != "CARIBBEANCOM" || len(st.calls) != 1 {
		t.Fatalf("carib hint: %v %v %v", cands, err, st.calls)
	}
	// Extra["site"] forces a site on the generic provider
	st.calls = nil
	pu := NewUncensored(Options{BaseURL: srv2.URL, Extra: map[string]string{"site": "caribbeancom"}})
	cands, err = pu.Search(context.Background(), Query{Number: "020220-002"})
	if err != nil || len(cands) != 1 || len(st.calls) != 1 {
		t.Fatalf("extra site: %v %v %v", cands, err, st.calls)
	}
	// HEYZO alias ignores date codes
	ph, _ := New("HEYZO", Options{BaseURL: srv2.URL})
	if cs, err := ph.Search(context.Background(), Query{Number: "010120-001"}); err != nil || cs != nil {
		t.Fatalf("heyzo hint with date code: %v %v", cs, err)
	}
}

func TestUncensoredNoResultAndNotFound(t *testing.T) {
	srv := uncTestServer(t, nil)
	p := NewUncensored(Options{BaseURL: srv.URL})
	for _, n := range []string{"SSIS-001", "", "030330-003", "HEYZO-9999"} {
		cands, err := p.Search(context.Background(), Query{Number: n})
		if err != nil || cands != nil {
			t.Fatalf("%q: %v %v", n, cands, err)
		}
	}
	if _, err := p.GetMovie(context.Background(), "1pondo:030330_003"); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if _, err := p.GetMovie(context.Background(), "garbage"); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestUncensoredServerErrorPropagates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "blocked", http.StatusForbidden)
	}))
	defer srv.Close()
	p := NewUncensored(Options{BaseURL: srv.URL})
	_, err := p.Search(context.Background(), Query{Number: "010120-001"})
	if err == nil || !IsBlocked(err) {
		t.Fatalf("want blocked error, got %v", err)
	}
}

func TestUncensoredMatchURL(t *testing.T) {
	p := NewUncensored(Options{})
	cases := map[string]string{
		"https://www.1pondo.tv/movies/010120_001/":                      "1pondo:010120_001",
		"https://www.caribbeancom.com/moviepages/020220-002/index.html": "caribbeancom:020220-002",
		"https://www.heyzo.com/moviepages/0123/index.html":              "heyzo:0123",
		"https://www.10musume.com/movies/010120_01/":                    "10musume:010120_01",
		"https://www.pacopacomama.com/movies/010120_001/":               "pacopacomama:010120_001",
	}
	for raw, want := range cases {
		if got, ok := p.MatchURL(raw); !ok || got != want {
			t.Fatalf("%s -> %q %v, want %q", raw, got, ok, want)
		}
	}
	if _, ok := p.MatchURL("https://example.com/movies/010120_001/"); ok {
		t.Fatal("foreign host must not match")
	}
	if _, ok := p.MatchURL("https://evil1pondo.tv/movies/010120_001/"); ok {
		t.Fatal("lookalike domain must not match")
	}
	// Site-pinned providers must only match their own host.
	pondoRaw, _ := New("1PONDO", Options{})
	pondo, ok := pondoRaw.(URLProvider)
	if !ok {
		t.Fatal("1PONDO does not implement URLProvider")
	}
	if id, ok := pondo.MatchURL("https://www.1pondo.tv/movies/010120_001/"); !ok || id != "1pondo:010120_001" {
		t.Fatalf("1PONDO should match 1pondo.tv, got %q %v", id, ok)
	}
	for _, other := range []string{
		"https://www.caribbeancom.com/moviepages/020220-002/index.html",
		"https://www.heyzo.com/moviepages/0123/index.html",
		"https://www.10musume.com/movies/010120_01/",
		"https://www.pacopacomama.com/movies/010120_001/",
	} {
		if id, ok := pondo.MatchURL(other); ok {
			t.Fatalf("1PONDO must not steal %s (got %q)", other, id)
		}
	}
	caribRaw, _ := New("CARIBBEANCOM", Options{})
	carib, ok := caribRaw.(URLProvider)
	if !ok {
		t.Fatal("CARIBBEANCOM does not implement URLProvider")
	}
	if _, ok := carib.MatchURL("https://www.1pondo.tv/movies/010120_001/"); ok {
		t.Fatal("CARIBBEANCOM must not match 1pondo.tv")
	}
	heyzoRaw, _ := New("HEYZO", Options{})
	heyzo, ok := heyzoRaw.(URLProvider)
	if !ok {
		t.Fatal("HEYZO does not implement URLProvider")
	}
	if id, ok := heyzo.MatchURL("https://www.heyzo.com/moviepages/0123/index.html"); !ok || id != "heyzo:0123" {
		t.Fatalf("HEYZO should match heyzo.com, got %q %v", id, ok)
	}
	if _, ok := heyzo.MatchURL("https://www.caribbeancom.com/moviepages/020220-002/index.html"); ok {
		t.Fatal("HEYZO must not match caribbeancom.com")
	}
	var _ URLProvider = p
}
