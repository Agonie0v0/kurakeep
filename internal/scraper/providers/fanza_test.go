package providers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const fanzaSearchHTML = `<html><body><ul id="list">
<li><a href="https://www.dmm.co.jp/digital/videoa/-/detail/=/cid=ssis00001/"><img src="https://pics.dmm.co.jp/digital/video/ssis00001/ssis00001ps.jpg" alt="Title One"></a></li>
<li><a href="/digital/videoa/-/detail/=/cid=ssis00002/"><img src="//pics.dmm.co.jp/digital/video/ssis00002/ssis00002ps.jpg" alt="Title Two"></a></li>
<li><a href="/digital/videoa/-/detail/=/cid=ssis00001/"><span class="txt">dup</span></a></li>
</ul></body></html>`

const fanzaDetailHTML = `<html><head><meta property="og:description" content="meta desc"></head><body>
<h1 id="title" class="item">SSIS-001 Test Title</h1>
<div class="mg-b20 lh4"><p class="mg-b20">This is the summary.</p></div>
<table class="mg-b20">
<tr><td class="nw">出演者：</td><td><span id="performer"><a href="/a/1">Actor A</a><a href="/a/2">Actor B</a></span></td></tr>
<tr><td>監督：</td><td>----</td></tr>
<tr><td>シリーズ：</td><td><a href="/s/1">Series X</a></td></tr>
<tr><td>メーカー：</td><td><a href="/m/1">Maker M</a></td></tr>
<tr><td>レーベル：</td><td><a href="/l/1">Label L</a></td></tr>
<tr><td>ジャンル：</td><td><a href="/g/1">Genre1</a><a href="/g/2">Genre2</a></td></tr>
<tr><td>配信開始日：</td><td>2021/02/19</td></tr>
<tr><td>商品発売日：</td><td>2021/02/20</td></tr>
<tr><td>収録時間：</td><td>120分</td></tr>
<tr><td>品番：</td><td>ssis00001</td></tr>
</table>
<div id="sample-image-block">
<a><img src="https://pics.dmm.co.jp/digital/video/ssis00001/ssis00001-1.jpg"></a>
<a><img src="https://pics.dmm.co.jp/digital/video/ssis00001/ssis00001-2.jpg"></a>
</div></body></html>`

const fanzaAPIJSON = `{"result":{"status":200,"result_count":1,"items":[{
"content_id":"ssis00001","product_id":"ssis00001","title":"SSIS-001 API Title","URL":"https://www.dmm.co.jp/digital/videoa/-/detail/=/cid=ssis00001/",
"imageURL":{"list":"https://pics.dmm.co.jp/digital/video/ssis00001/ssis00001pt.jpg","small":"https://pics.dmm.co.jp/digital/video/ssis00001/ssis00001ps.jpg","large":"https://pics.dmm.co.jp/digital/video/ssis00001/ssis00001pl.jpg"},
"sampleImageURL":{"sample_l":{"image":["https://pics.dmm.co.jp/digital/video/ssis00001/ssis00001jp-1.jpg"]}},
"sampleMovieURL":{"size_476_306":"https://x/476.mp4","size_720_480":"https://x/720.mp4"},
"volume":"120","date":"2021-02-19 10:00:11","review":{"count":3,"average":"4.50"},
"iteminfo":{"actress":[{"id":1,"name":"Actor A"}],"genre":[{"id":1,"name":"G1"},{"id":2,"name":"G2"}],"maker":[{"name":"Maker M"}],"label":[{"name":"Label L"}],"series":[{"name":"Series X"}],"director":[{"name":"Dir D"}]}
}]}}`

type fanzaSrv struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []*http.Request
}

func (s *fanzaSrv) last() *http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.reqs) == 0 {
		return nil
	}
	return s.reqs[len(s.reqs)-1]
}

func fanzaNewServer(t *testing.T, h http.HandlerFunc) *fanzaSrv {
	t.Helper()
	s := &fanzaSrv{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Clone(r.Context()))
		s.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func fanzaSiteHandler(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasPrefix(r.URL.Path, "/search/"):
		if strings.Contains(r.URL.Path, "NOPE") {
			w.Write([]byte("<html><body>no hits</body></html>"))
			return
		}
		w.Write([]byte(fanzaSearchHTML))
	case strings.Contains(r.URL.Path, "cid=ssis00001"):
		w.Write([]byte(fanzaDetailHTML))
	default:
		http.NotFound(w, r)
	}
}

func TestFanzaRegistered(t *testing.T) {
	p, ok := New("fanza", Options{})
	if !ok || p.Name() != "FANZA" {
		t.Fatalf("not registered: %v %v", p, ok)
	}
	if _, ok := p.(URLProvider); !ok {
		t.Fatal("FANZA must implement URLProvider")
	}
}

func TestFanzaSearchScrape(t *testing.T) {
	s := fanzaNewServer(t, fanzaSiteHandler)
	p := NewFanza(Options{BaseURL: s.URL, UserAgent: "UA-Test", Cookie: "foo=bar"})
	q := Query{Number: "SSIS-001", Identity: metadata.NumberIdentity{QueryAliases: metadata.ExtractQueryAliases("SSIS-001")}}
	c, err := p.Search(context.Background(), q)
	if err != nil || len(c) != 2 {
		t.Fatalf("got %v %v", c, err)
	}
	if c[0].ID != "ssis00001" || c[0].Number != "SSIS-001" || c[0].Provider != "FANZA" || c[0].Title != "Title One" {
		t.Fatalf("bad candidate %+v", c[0])
	}
	if !strings.HasPrefix(c[1].ThumbURL, "http") || !strings.Contains(c[1].ThumbURL, "//pics.dmm.co.jp/") {
		t.Fatalf("thumb not absolute: %s", c[1].ThumbURL)
	}
	r := s.last()
	if r.Header.Get("User-Agent") != "UA-Test" {
		t.Fatalf("UA %q", r.Header.Get("User-Agent"))
	}
	ck := r.Header.Get("Cookie")
	if !strings.Contains(ck, "age_check_done=1") || !strings.Contains(ck, "foo=bar") {
		t.Fatalf("cookie %q", ck)
	}
}

func TestFanzaSearchNoResult(t *testing.T) {
	s := fanzaNewServer(t, fanzaSiteHandler)
	p := NewFanza(Options{BaseURL: s.URL})
	c, err := p.Search(context.Background(), Query{Number: "NOPE-999"})
	if err != nil || c != nil {
		t.Fatalf("want nil,nil got %v %v", c, err)
	}
}

func TestFanzaSearchDirectCidProbe(t *testing.T) {
	s := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/search/") {
			w.Write([]byte("<html></html>"))
			return
		}
		fanzaSiteHandler(w, r)
	})
	p := NewFanza(Options{BaseURL: s.URL})
	c, err := p.Search(context.Background(), Query{Number: "SSIS-001"})
	if err != nil || len(c) != 1 || c[0].ID != "ssis00001" {
		t.Fatalf("got %v %v", c, err)
	}
}

func TestFanzaGetMovieScrape(t *testing.T) {
	s := fanzaNewServer(t, fanzaSiteHandler)
	p := NewFanza(Options{BaseURL: s.URL})
	m, err := p.GetMovie(context.Background(), "ssis00001")
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "ssis00001" || m.Number != "SSIS-001" || m.OriginalNumber != "ssis00001" || m.Title != "Test Title" {
		t.Fatalf("id/number/title: %+v", m)
	}
	if m.Summary != "This is the summary." || m.OriginalSummary != m.Summary {
		t.Fatalf("summary %q", m.Summary)
	}
	if strings.Join(m.Actors, ",") != "Actor A,Actor B" || m.Director != "" {
		t.Fatalf("actors %v dir %q", m.Actors, m.Director)
	}
	if m.Maker != "Maker M" || m.Label != "Label L" || m.Series != "Series X" {
		t.Fatalf("maker/label/series %+v", m)
	}
	if strings.Join(m.Genres, ",") != "Genre1,Genre2" || len(m.Tags) != 2 {
		t.Fatalf("genres %v", m.Genres)
	}
	if m.ReleaseDate != "2021-02-19" || m.Runtime != 120 {
		t.Fatalf("date/runtime %q %d", m.ReleaseDate, m.Runtime)
	}
	if m.BigCoverURL != "https://pics.dmm.co.jp/digital/video/ssis00001/ssis00001pl.jpg" || !strings.HasSuffix(m.ThumbURL, "ssis00001ps.jpg") || m.HDPosterURL != m.BigCoverURL {
		t.Fatalf("images %+v", m)
	}
	if len(m.ExtraFanart) != 2 || !strings.HasSuffix(m.ExtraFanart[0], "ssis00001jp-1.jpg") {
		t.Fatalf("fanart %v", m.ExtraFanart)
	}
	if m.SourceIDs["FANZA"] != "ssis00001" || m.Provider != "FANZA" || !strings.Contains(m.Homepage, "cid=ssis00001") {
		t.Fatalf("meta %+v", m)
	}
	if _, err := p.GetMovie(context.Background(), s.URL+"/digital/videoa/-/detail/=/cid=ssis00001/"); err != nil {
		t.Fatalf("GetMovie by url: %v", err)
	}
}

func TestFanzaNotFoundAndBlocked(t *testing.T) {
	s := fanzaNewServer(t, fanzaSiteHandler)
	p := NewFanza(Options{BaseURL: s.URL})
	_, err := p.GetMovie(context.Background(), "zzzz00000")
	if !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("want ErrNotFound got %v", err)
	}
	b := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "denied", 403) })
	pb := NewFanza(Options{BaseURL: b.URL})
	if _, err := pb.GetMovie(context.Background(), "ssis00001"); !IsBlocked(err) {
		t.Fatalf("want blocked got %v", err)
	}
	if _, err := pb.Search(context.Background(), Query{Number: "SSIS-001"}); !IsBlocked(err) {
		t.Fatalf("search want blocked got %v", err)
	}
}

func TestFanzaMatchURL(t *testing.T) {
	p := NewFanza(Options{})
	cases := map[string]string{
		"https://www.dmm.co.jp/digital/videoa/-/detail/=/cid=ssis00001/": "ssis00001",
		"https://www.dmm.co.jp/mono/dvd/-/detail/=/cid=h_1234abc00001/":  "h_1234abc00001",
		"https://video.dmm.co.jp/av/content/?id=ssis00002":               "ssis00002",
	}
	for raw, want := range cases {
		if got, ok := p.MatchURL(raw); !ok || got != want {
			t.Errorf("%s => %q %v", raw, got, ok)
		}
	}
	for _, raw := range []string{"https://example.com/cid=abc/", "not a url", "https://www.dmm.co.jp/top/"} {
		if _, ok := p.MatchURL(raw); ok {
			t.Errorf("%s should not match", raw)
		}
	}
}

func TestFanzaCidToNumber(t *testing.T) {
	cases := map[string]string{"ssis00001": "SSIS-001", "h_1234abc00012": "ABC-012", "1start00123": "START-123", "abp01234": "ABP-1234"}
	for in, want := range cases {
		if got := fanzaCidToNumber(in); got != want {
			t.Errorf("%s => %s want %s", in, got, want)
		}
	}
}

func TestFanzaAPI(t *testing.T) {
	s := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/affiliate/v3/ItemList" {
			http.NotFound(w, r)
			return
		}
		qv := r.URL.Query()
		if qv.Get("api_id") != "AID" || qv.Get("affiliate_id") != "AFF-990" || qv.Get("floor") != "videoa" || qv.Get("site") != "FANZA" {
			http.Error(w, "bad params", 400)
			return
		}
		if kw := qv.Get("keyword"); kw == "NOPE-999" {
			w.Write([]byte(`{"result":{"status":200,"result_count":0,"items":[]}}`))
			return
		}
		if cid := qv.Get("cid"); cid != "" && cid != "ssis00001" {
			w.Write([]byte(`{"result":{"status":200,"result_count":0,"items":[]}}`))
			return
		}
		w.Write([]byte(fanzaAPIJSON))
	})
	p := NewFanza(Options{APIKey: "AID", APISecret: "AFF-990", Extra: map[string]string{"api_base": s.URL}})
	c, err := p.Search(context.Background(), Query{Number: "SSIS-001"})
	if err != nil || len(c) != 1 || c[0].ID != "ssis00001" || c[0].Number != "SSIS-001" || c[0].ReleaseDate != "2021-02-19" || c[0].Actors[0] != "Actor A" {
		t.Fatalf("search %+v %v", c, err)
	}
	if c, err := p.Search(context.Background(), Query{Number: "NOPE-999"}); err != nil || c != nil {
		t.Fatalf("no-result %v %v", c, err)
	}
	m, err := p.GetMovie(context.Background(), "ssis00001")
	if err != nil {
		t.Fatal(err)
	}
	if m.Title != "API Title" || m.Director != "Dir D" || m.Maker != "Maker M" || m.Runtime != 120 || m.Score != 4.5 || m.ReleaseDate != "2021-02-19" {
		t.Fatalf("%+v", m)
	}
	if m.TrailerURL != "https://x/720.mp4" || len(m.ExtraFanart) != 1 || !strings.HasSuffix(m.BigCoverURL, "pl.jpg") || len(m.Genres) != 2 {
		t.Fatalf("%+v", m)
	}
	if _, err := p.GetMovie(context.Background(), "other"); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("want not found %v", err)
	}
}

func TestFanzaSearchRejectsErrorPageWithLinkAndErrorTitledCandidates(t *testing.T) {
	// 1. Search page with error heading + same-number link must fail (not extract candidate).
	srvErrPage := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><head><title>Service unavailable</title></head><body><h1>Service unavailable</h1><a href="/digital/videoa/-/detail/=/cid=ssis00001/">SSIS-001 Real Title</a></body></html>`))
	})
	p1 := NewFanza(Options{BaseURL: srvErrPage.URL})
	if c, err := p1.Search(context.Background(), Query{Number: "SSIS-001"}); !IsBlocked(err) || len(c) != 0 {
		t.Fatalf("expected blocked error and 0 candidates on HTTP 200 error page with link, got c=%+v err=%v", c, err)
	}

	// 2. Search page with error-titled link text is flagged by checkHTMLBodyError as blocked (0 candidates).
	srvErrLinkText := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/search/") {
			_, _ = w.Write([]byte(`<html><body><ul><li><a href="/digital/videoa/-/detail/=/cid=ssis00001/">Service unavailable</a></li></ul></body></html>`))
			return
		}
		_, _ = w.Write([]byte(`<html><body><h1>指定されたページが見つかりません</h1></body></html>`))
	})
	p2 := NewFanza(Options{BaseURL: srvErrLinkText.URL})
	if c, err := p2.Search(context.Background(), Query{Number: "SSIS-001"}); !IsBlocked(err) || len(c) != 0 {
		t.Fatalf("expected blocked error and 0 candidates, got c=%+v err=%v", c, err)
	}

	// 3. Search page with error-titled img alt attribute is discarded in parseSearch.
	srvErrAlt := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/search/") {
			_, _ = w.Write([]byte(`<html><body><ul><li><a href="/digital/videoa/-/detail/=/cid=ssis00001/"><img alt="Service unavailable"></a></li></ul></body></html>`))
			return
		}
		_, _ = w.Write([]byte(`<html><body><h1>指定されたページが見つかりません</h1></body></html>`))
	})
	p3 := NewFanza(Options{BaseURL: srvErrAlt.URL})
	if c, err := p3.Search(context.Background(), Query{Number: "SSIS-001"}); err != nil || len(c) != 0 {
		t.Fatalf("expected error-titled candidate to be discarded, got c=%+v err=%v", c, err)
	}
}

func TestFanzaParseDetailFiltersMaleActorsAndSupportsActressLinks(t *testing.T) {
	t.Run("prefers article=actress and /actress/ links over non-actress links and text", func(t *testing.T) {
		html := `<html><body>
<h1 id="title">SSIS-009 Actress Filter Test</h1>
<table>
<tr><td>出演者：</td><td><span id="performer">
  <a href="/digital/videoa/-/list/=/article=actress/id=101/">三上悠亜</a>
  <a href="/digital/videoa/-/list/=/ARTICLE=ACTRESS/id=102/">白峰ミウ</a>
  <a href="/av/list/actress/103/">楓カレン</a>
  <a href="/digital/videoa/-/list/=/article=actor/id=901/">無名男優A</a>
  <a href="/digital/videoa/-/list/=/article=keyword/id=902/">▼すべて表示する</a>
  無リンク男優B
</span></td></tr>
<tr><td>配信開始日：</td><td>2024/05/01</td></tr>
<tr><td>品番：</td><td>ssis00009</td></tr>
</table></body></html>`
		s := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(html))
		})
		p := NewFanza(Options{BaseURL: s.URL})
		m, err := p.GetMovie(context.Background(), "ssis00009")
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(m.Actors, ","); got != "三上悠亜,白峰ミウ,楓カレン" {
			t.Fatalf("Actors = %v, want [三上悠亜 白峰ミウ 楓カレン]", m.Actors)
		}
	})

	t.Run("falls back to legacy links or plain text and filters known male actors", func(t *testing.T) {
		html := `<html><body>
<h1 id="title">SSIS-010 Legacy Actors</h1>
<table>
<tr><td>出演者：</td><td><span id="performer"><a href="/a/1">篠田ゆう</a><a href="/a/2">貞松大輔</a><a href="/a/3">杉浦ボッ樹</a></span></td></tr>
<tr><td>配信開始日：</td><td>2024/05/02</td></tr>
<tr><td>品番：</td><td>ssis00010</td></tr>
</table></body></html>`
		s := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(html))
		})
		p := NewFanza(Options{BaseURL: s.URL})
		m, err := p.GetMovie(context.Background(), "ssis00010")
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(m.Actors, ","); got != "篠田ゆう" {
			t.Fatalf("Actors = %v, want [篠田ゆう]", m.Actors)
		}
	})
}
