package providers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const fc2TestPage = `<!DOCTYPE html><html><head>
<meta property="og:title" content="素人テスト作品 - FC2コンテンツマーケット">
<meta property="og:image" content="//contents-thumbnail2.fc2.com/w600/storage/1234567/cover.jpg">
<meta property="og:description" content="これは説明です。">
</head><body>
<section class="items_article_header"><div class="items_article_headerInfo">
<h3>素人テスト作品 【無修正】</h3>
<ul><li>販売者: <a href="/users/seller01/">テスト販売者</a></li></ul>
</div></section>
<div class="items_article_MainitemThumb"><p class="items_article_info">01:02:35</p></div>
<div class="items_article_Releasedate"><p>販売日 : 2023/05/01</p></div>
<section class="items_article_TagArea"><a class="tag">素人</a><a class="tag">ハメ撮り</a><a class="tag">素人</a></section>
<div class="items_article_SampleImagesArea"><ul>
<li><a href="//contents-thumbnail2.fc2.com/s/1.jpg"><img src="//contents-thumbnail2.fc2.com/s/1_s.jpg"></a></li>
<li><a href="/img/2.jpg"><img src="/img/2_s.jpg"></a></li>
</ul></div></body></html>`

func fc2TestServer(t *testing.T, seen *http.Request) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			*seen = *r.Clone(r.Context())
		}
		if r.URL.Path == "/article/1234567/" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(fc2TestPage))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFC2SearchAndGetMovie(t *testing.T) {
	var seen http.Request
	srv := fc2TestServer(t, &seen)
	p := NewFC2(Options{BaseURL: srv.URL, UserAgent: "UA-test", Headers: map[string]string{"X-Test": "yes"}})
	if p.Name() != "FC2" {
		t.Fatalf("name = %s", p.Name())
	}
	cands, err := p.Search(context.Background(), Query{Number: "FC2-PPV-1234567"})
	if err != nil || len(cands) != 1 {
		t.Fatalf("search: %v %v", cands, err)
	}
	c := cands[0]
	if c.ID != "1234567" || c.Provider != "FC2" || c.Number != "FC2-PPV-1234567" || c.ReleaseDate != "2023-05-01" {
		t.Fatalf("candidate = %+v", c)
	}
	if !strings.HasPrefix(c.CoverURL, "http://contents-thumbnail2.fc2.com/") {
		t.Fatalf("cover = %s", c.CoverURL)
	}
	if got := seen.Header.Get("Cookie"); !strings.Contains(got, "wei6H=1") {
		t.Fatalf("cookie = %q", got)
	}
	if seen.Header.Get("User-Agent") != "UA-test" || seen.Header.Get("X-Test") != "yes" {
		t.Fatalf("headers not forwarded: %v", seen.Header)
	}

	m, err := p.GetMovie(context.Background(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.Title != "素人テスト作品 【無修正】" || m.Maker != "テスト販売者" || m.Runtime != 63 {
		t.Fatalf("movie = %+v", m)
	}
	if len(m.Genres) != 2 || m.Genres[0] != "素人" || m.Summary != "これは説明です。" {
		t.Fatalf("genres/summary = %v %q", m.Genres, m.Summary)
	}
	if len(m.ExtraFanart) != 2 || m.ExtraFanart[0] != "http://contents-thumbnail2.fc2.com/s/1.jpg" || m.ExtraFanart[1] != srv.URL+"/img/2.jpg" {
		t.Fatalf("fanart = %v", m.ExtraFanart)
	}
	if m.SourceIDs["FC2"] != "1234567" || m.Homepage != srv.URL+"/article/1234567/" {
		t.Fatalf("ids/homepage = %v %s", m.SourceIDs, m.Homepage)
	}
}

func TestFC2NumberVariants(t *testing.T) {
	srv := fc2TestServer(t, nil)
	p := NewFC2(Options{BaseURL: srv.URL})
	for _, n := range []string{"FC2-1234567", "fc2ppv 1234567", "FC2_PPV_1234567"} {
		cands, err := p.Search(context.Background(), Query{Number: n})
		if err != nil || len(cands) != 1 {
			t.Fatalf("%s: %v %v", n, cands, err)
		}
	}
}

func TestFC2NoResultAndNotFound(t *testing.T) {
	srv := fc2TestServer(t, nil)
	p := NewFC2(Options{BaseURL: srv.URL})
	cands, err := p.Search(context.Background(), Query{Number: "SSIS-001"})
	if err != nil || cands != nil {
		t.Fatalf("non-fc2 number: %v %v", cands, err)
	}
	cands, err = p.Search(context.Background(), Query{Number: "FC2-PPV-9999999"})
	if err != nil || cands != nil {
		t.Fatalf("missing article: %v %v", cands, err)
	}
	if _, err = p.GetMovie(context.Background(), "9999999"); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestFC2EmptyPageIsNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><body><p>お探しの商品は見つかりませんでした</p></body></html>`))
	}))
	defer srv.Close()
	p := NewFC2(Options{BaseURL: srv.URL})
	if _, err := p.GetMovie(context.Background(), "1234567"); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestFC2MatchURL(t *testing.T) {
	p := NewFC2(Options{})
	id, ok := p.MatchURL("https://adult.contents.fc2.com/article/1234567/")
	if !ok || id != "1234567" {
		t.Fatalf("got %q %v", id, ok)
	}
	if _, ok := p.MatchURL("https://example.com/article/1234567/"); ok {
		t.Fatal("foreign host must not match")
	}
	if _, ok := p.MatchURL("https://adult.contents.fc2.com/users/x/"); ok {
		t.Fatal("non-article must not match")
	}
	var _ URLProvider = p
}

func TestFC2Registered(t *testing.T) {
	p, ok := New("fc2", Options{})
	if !ok || p.Name() != "FC2" {
		t.Fatalf("registry: %v %v", p, ok)
	}
}
