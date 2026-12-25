package providers

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const javdbSearchHTML = `<html><body><div class="movie-list h cols-4 vcols-8">
<div class="item"><a href="/v/AbC12" class="box" title="Other">
<div class="cover"><img loading="lazy" src="https://c0.jdbstatic.com/covers/ab/AbC12.jpg"></div>
<div class="video-title"><strong>SSIS-002</strong> Other Title</div>
<div class="score"><span class="value"><span class="stars"></span>4.1分, 由10人評價</span></div>
<div class="meta">2021-03-01</div></a></div>
<div class="item"><a href="/v/Zx9Qw" class="box" title="Test">
<div class="cover"><img loading="lazy" src="//c0.jdbstatic.com/covers/zx/Zx9Qw.jpg"></div>
<div class="video-title"><strong>SSIS-001</strong> Test Title</div>
<div class="score"><span class="value"><span class="stars"></span>4.45分, 由1234人評價</span></div>
<div class="meta">2021-02-19</div></a></div>
</div></body></html>`

const javdbDetailHTML = `<html><body><section class="section"><div class="container">
<h2 class="title is-4"><strong>SSIS-001 </strong><strong class="current-title">測試標題</strong><span class="origin-title">テストタイトル</span></h2>
<div class="video-detail"><div class="columns"><div class="column column-video-cover">
<a href="#"><img src="https://c0.jdbstatic.com/covers/zx/Zx9Qw.jpg" class="video-cover"></a></div>
<div class="column"><nav class="panel movie-panel-info">
<div class="panel-block first-block"><strong>番號:</strong>&nbsp;<span class="value"><a href="/video_codes/SSIS">SSIS</a>-001</span></div>
<div class="panel-block"><strong>日期:</strong>&nbsp;<span class="value">2021-02-19</span></div>
<div class="panel-block"><strong>時長:</strong>&nbsp;<span class="value">120 分鍾</span></div>
<div class="panel-block"><strong>導演:</strong>&nbsp;<span class="value"><a href="/directors/1">Dir D</a></span></div>
<div class="panel-block"><strong>片商:</strong>&nbsp;<span class="value"><a href="/makers/1">Maker M</a></span></div>
<div class="panel-block"><strong>發行:</strong>&nbsp;<span class="value"><a href="/publishers/1">Label L</a></span></div>
<div class="panel-block"><strong>系列:</strong>&nbsp;<span class="value"><a href="/series/1">Series X</a></span></div>
<div class="panel-block"><strong>評分:</strong>&nbsp;<span class="value">4.45分, 由1234人評價</span></div>
<div class="panel-block"><strong>類別:</strong>&nbsp;<span class="value"><a href="/tags?c=1">Genre1</a>, <a href="/tags?c=2">Genre2</a></span></div>
<div class="panel-block"><strong>演員:</strong>&nbsp;<span class="value"><a href="/actors/a">Actress A</a><strong class="symbol female">♀</strong>&nbsp;<a href="/actors/b">Actor B</a><strong class="symbol male">♂</strong></span></div>
</nav></div></div></div>
<div class="columns"><article class="message video-panel"><div class="message-body">
<div class="tile-images preview-images">
<a class="tile-item" href="https://c0.jdbstatic.com/samples/zx/Zx9Qw_0.jpg"><img src="https://c0.jdbstatic.com/thumbs/zx/Zx9Qw_0.jpg"></a>
<a class="tile-item" href="//c0.jdbstatic.com/samples/zx/Zx9Qw_1.jpg"><img src="x"></a>
<a class="preview-video-container" href="#preview-video"><video id="preview-video"><source src="//v.jdbstatic.com/preview.mp4" type="video/mp4"></video></a>
</div></div></article></div></div></section></body></html>`

func javdbHandler(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/search":
		if r.URL.Query().Get("q") == "NOPE-999" {
			w.Write([]byte(`<html><body><div class="empty-message">no</div></body></html>`))
			return
		}
		w.Write([]byte(javdbSearchHTML))
	case r.URL.Path == "/v/Zx9Qw":
		w.Write([]byte(javdbDetailHTML))
	default:
		http.NotFound(w, r)
	}
}

func TestJavdbRegistered(t *testing.T) {
	p, ok := New("javdb", Options{})
	if !ok || p.Name() != "JAVDB" {
		t.Fatal("not registered")
	}
	if _, ok := p.(URLProvider); !ok {
		t.Fatal("URLProvider missing")
	}
}

func TestJavdbSearch(t *testing.T) {
	s := fanzaNewServer(t, javdbHandler)
	p := NewJavdb(Options{BaseURL: s.URL, UserAgent: "UA-JD", Cookie: "_jdb_session=abc"})
	q := Query{Number: "SSIS-001", Identity: metadata.NumberIdentity{QueryAliases: metadata.ExtractQueryAliases("SSIS-001")}}
	c, err := p.Search(context.Background(), q)
	if err != nil || len(c) != 2 {
		t.Fatalf("%v %v", c, err)
	}
	if c[0].ID != "Zx9Qw" || c[0].Number != "SSIS-001" || c[0].Title != "Test Title" || c[0].ReleaseDate != "2021-02-19" || c[0].Score != 4.45 {
		t.Fatalf("%+v", c[0])
	}
	if !strings.HasPrefix(c[0].CoverURL, "http") || !strings.Contains(c[0].CoverURL, "//c0.jdbstatic.com/") {
		t.Fatalf("cover %s", c[0].CoverURL)
	}
	r := s.last()
	if r.URL.Query().Get("f") != "all" || r.Header.Get("User-Agent") != "UA-JD" || r.Header.Get("Cookie") != "_jdb_session=abc" {
		t.Fatalf("request %v %v", r.URL, r.Header)
	}
}

func TestJavdbSearchNoResult(t *testing.T) {
	s := fanzaNewServer(t, javdbHandler)
	c, err := NewJavdb(Options{BaseURL: s.URL}).Search(context.Background(), Query{Number: "NOPE-999"})
	if c != nil || err != nil {
		t.Fatalf("%v %v", c, err)
	}
}

func TestJavdbGetMovie(t *testing.T) {
	s := fanzaNewServer(t, javdbHandler)
	p := NewJavdb(Options{BaseURL: s.URL})
	for _, id := range []string{"Zx9Qw", "/v/Zx9Qw", s.URL + "/v/Zx9Qw"} {
		m, err := p.GetMovie(context.Background(), id)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if m.ID != "Zx9Qw" {
			t.Fatalf("id %q", m.ID)
		}
	}
	m, _ := p.GetMovie(context.Background(), "Zx9Qw")
	if m.Number != "SSIS-001" || m.OriginalNumber != "SSIS-001" || m.Title != "測試標題" || m.OriginalTitle != "テストタイトル" {
		t.Fatalf("%+v", m)
	}
	if m.ReleaseDate != "2021-02-19" || m.Runtime != 120 || m.Director != "Dir D" || m.Maker != "Maker M" || m.Label != "Label L" || m.Series != "Series X" || m.Score != 4.45 {
		t.Fatalf("%+v", m)
	}
	if strings.Join(m.Actors, ",") != "Actress A" || strings.Join(m.Genres, ",") != "Genre1,Genre2" || len(m.Tags) != 2 {
		t.Fatalf("actors %v genres %v", m.Actors, m.Genres)
	}
	if !strings.HasSuffix(m.BigCoverURL, "Zx9Qw.jpg") || len(m.ExtraFanart) != 2 || !strings.HasPrefix(m.ExtraFanart[1], "http") {
		t.Fatalf("images %+v", m)
	}
	if !strings.HasSuffix(m.TrailerURL, "preview.mp4") || !strings.HasPrefix(m.TrailerURL, "http") {
		t.Fatalf("trailer %q", m.TrailerURL)
	}
	if m.SourceIDs["JAVDB"] != "Zx9Qw" || m.Provider != "JAVDB" || m.Homepage != s.URL+"/v/Zx9Qw" {
		t.Fatalf("%+v", m)
	}
}

func TestJavdbNotFoundBlocked(t *testing.T) {
	s := fanzaNewServer(t, javdbHandler)
	p := NewJavdb(Options{BaseURL: s.URL})
	if _, err := p.GetMovie(context.Background(), "nope"); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("%v", err)
	}
	b := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "forbidden", 403) })
	pb := NewJavdb(Options{BaseURL: b.URL})
	if _, err := pb.GetMovie(context.Background(), "x"); !IsBlocked(err) {
		t.Fatalf("%v", err)
	}
	if _, err := pb.Search(context.Background(), Query{Number: "SSIS-001"}); !IsBlocked(err) {
		t.Fatalf("%v", err)
	}
	cf := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<html><head><title>Just a moment...</title></head><body>cf</body></html>`))
	})
	pc := NewJavdb(Options{BaseURL: cf.URL})
	if _, err := pc.Search(context.Background(), Query{Number: "SSIS-001"}); !IsBlocked(err) {
		t.Fatalf("cloudflare page: %v", err)
	}
	lg := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			w.Write([]byte("<html><title>login</title></html>"))
			return
		}
		http.Redirect(w, r, "/login", http.StatusFound)
	})
	if _, err := NewJavdb(Options{BaseURL: lg.URL}).GetMovie(context.Background(), "x"); !IsBlocked(err) {
		t.Fatalf("login wall: %v", err)
	}
}

func TestJavdbMatchURL(t *testing.T) {
	p := NewJavdb(Options{})
	if id, ok := p.MatchURL("https://javdb.com/v/Zx9Qw"); !ok || id != "Zx9Qw" {
		t.Fatalf("%q %v", id, ok)
	}
	if id, ok := p.MatchURL("https://javdb36.com/v/Zx9Qw?locale=zh"); !ok || id != "Zx9Qw" {
		t.Fatalf("%q %v", id, ok)
	}
	for _, raw := range []string{"https://javdb.com/search?q=x", "https://example.com/v/abc", "junk"} {
		if _, ok := p.MatchURL(raw); ok {
			t.Errorf("%s matched", raw)
		}
	}
}

func TestJavdbFiltersMaleActors(t *testing.T) {
	const maleOnlyHTML = `<html><body><section class="section"><div class="container">
<h2 class="title is-4"><strong>SSIS-777 </strong><strong class="current-title">男優のみ</strong></h2>
<div class="video-detail"><nav class="panel movie-panel-info">
<div class="panel-block"><strong>番號:</strong><span class="value">SSIS-777</span></div>
<div class="panel-block"><strong>演員:</strong><span class="value"><a href="/actors/m1">貞松大輔</a><strong class="symbol male">♂</strong>&nbsp;<a href="/actors/m2">UnknownMale</a><strong class="symbol male">♂</strong></span></div>
</nav></div></div></section></body></html>`

	const mixedHTML = `<html><body><section class="section"><div class="container">
<h2 class="title is-4"><strong>SSIS-778 </strong><strong class="current-title">男女混合</strong></h2>
<div class="video-detail"><nav class="panel movie-panel-info">
<div class="panel-block"><strong>番號:</strong><span class="value">SSIS-778</span></div>
<div class="panel-block"><strong>演員:</strong><span class="value"><a href="/actors/f1">白峰ミウ</a><strong class="symbol female">♀</strong>&nbsp;<a href="/actors/m1">結城結弦</a><strong class="symbol male">♂</strong>&nbsp;<a href="/actors/f2">北野未奈</a><strong class="symbol female">♀</strong></span></div>
</nav></div></div></section></body></html>`

	const unlabeledHTML = `<html><body><section class="section"><div class="container">
<h2 class="title is-4"><strong>SSIS-779 </strong><strong class="current-title">性別タグなし</strong></h2>
<div class="video-detail"><nav class="panel movie-panel-info">
<div class="panel-block"><strong>番號:</strong><span class="value">SSIS-779</span></div>
<div class="panel-block"><strong>演員:</strong><span class="value"><a href="/actors/f1">石川澪</a>&nbsp;<a href="/actors/m1">小田切ジュン</a></span></div>
</nav></div></div></section></body></html>`

	s := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v/maleonly":
			_, _ = w.Write([]byte(maleOnlyHTML))
		case "/v/mixed":
			_, _ = w.Write([]byte(mixedHTML))
		case "/v/unlabeled":
			_, _ = w.Write([]byte(unlabeledHTML))
		default:
			http.NotFound(w, r)
		}
	})
	p := NewJavdb(Options{BaseURL: s.URL})

	mOnly, err := p.GetMovie(context.Background(), "maleonly")
	if err != nil {
		t.Fatalf("maleonly GetMovie: %v", err)
	}
	if len(mOnly.Actors) != 0 {
		t.Fatalf("expected empty actors when page has only strong.male, got %v", mOnly.Actors)
	}

	mMixed, err := p.GetMovie(context.Background(), "mixed")
	if err != nil {
		t.Fatalf("mixed GetMovie: %v", err)
	}
	if strings.Join(mMixed.Actors, ",") != "白峰ミウ,北野未奈" {
		t.Fatalf("expected only female actors, got %v", mMixed.Actors)
	}

	mUnlabeled, err := p.GetMovie(context.Background(), "unlabeled")
	if err != nil {
		t.Fatalf("unlabeled GetMovie: %v", err)
	}
	if strings.Join(mUnlabeled.Actors, ",") != "石川澪" {
		t.Fatalf("expected known male actor filtered from unlabeled list, got %v", mUnlabeled.Actors)
	}
}
