package providers

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const mgsDetailHTML = `<html><head><meta property="og:image" content="https://image.mgstage.com/images/prestigepremium/200gana/2845/pb_e_200gana-2845.jpg"></head><body>
<div class="common_detail_cover"><h1 class="tag">【初撮り】ネットでAV応募→AV体験撮影 2845</h1>
<div class="detail_left"><div class="detail_photo"><h2>
<a id="EnlargeImage" href="https://image.mgstage.com/images/nanpatv/200gana/2845/pb_e_200gana-2845.jpg"><img class="enlarge_image" src="https://image.mgstage.com/images/nanpatv/200gana/2845/pf_o1_200gana-2845.jpg"></a></h2></div>
<a id="sample-movie-btn" href="/sampleplayer/sampleplayer.html/e6f5a0b2-aaaa-bbbb-cccc-0123456789ab">sample</a>
</div>
<div class="detail_data"><table>
<tr><th>出演：</th><td><a href="/search/cSearch.php?actor=1">Girl A</a></td></tr>
<tr><th>メーカー：</th><td><a href="/search/m">Maker M</a></td></tr>
<tr><th>収録時間：</th><td>62min</td></tr>
<tr><th>品番：</th><td>200GANA-2845</td></tr>
<tr><th>配信開始日：</th><td>2023/05/01</td></tr>
<tr><th>シリーズ：</th><td><a href="/s">Series X</a></td></tr>
<tr><th>レーベル：</th><td><a href="/l">Label L</a></td></tr>
<tr><th>ジャンル：</th><td><a href="/g1">素人</a><a href="/g2">ナンパ</a></td></tr>
<tr><th>評価：</th><td><span class="star_45"></span>&nbsp;4.50&nbsp;&nbsp;12件</td></tr>
</table></div>
<div id="introduction"><p class="txt introduction">Introduction text here.</p></div>
<div class="sample_image_wrapper">
<a class="sample_image" href="https://image.mgstage.com/images/nanpatv/200gana/2845/cap_e_1_200gana-2845.jpg"><img src="x"></a>
<a class="sample_image" href="https://image.mgstage.com/images/nanpatv/200gana/2845/cap_e_2_200gana-2845.jpg"><img src="y"></a></div>
</div></body></html>`

const mgsSearchHTML = `<html><body><div class="rank_list"><ul>
<li><h5><a href="/product/product_detail/SIRO-9999/"><img src="https://image.mgstage.com/siro9999.jpg" alt="Siro Title"></a></h5></li>
<li><h5><a href="/product/product_detail/SIRO-9998/"><img src="//image.mgstage.com/siro9998.jpg" alt="Other"></a></h5></li>
<li><a href="/product/product_detail/SIRO-9999/">dup</a></li>
</ul></div></body></html>`

func mgsHandler(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/product/product_detail/200GANA-2845/":
		if !strings.Contains(r.Header.Get("Cookie"), "adc=1") {
			http.Redirect(w, r, "/agecheck/index", 302)
			return
		}
		w.Write([]byte(mgsDetailHTML))
	case r.URL.Path == "/sampleplayer/sampleRespons.php":
		if r.URL.Query().Get("pid") != "e6f5a0b2-aaaa-bbbb-cccc-0123456789ab" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"url":"https://sample.mgstage.com/sample/x.ism/request?uid=1&pid=2"}`))
	case r.URL.Path == "/search/cSearch.php":
		if r.URL.Query().Get("search_word") == "SIRO-9999" {
			w.Write([]byte(mgsSearchHTML))
			return
		}
		w.Write([]byte(`<html><body><div class="rank_list"></div></body></html>`))
	default:
		http.NotFound(w, r)
	}
}

func TestMgsRegistered(t *testing.T) {
	p, ok := New("mgs", Options{})
	if !ok || p.Name() != "MGS" {
		t.Fatal("not registered")
	}
	if _, ok := p.(URLProvider); !ok {
		t.Fatal("URLProvider missing")
	}
}

func TestMgsCodes(t *testing.T) {
	got := mgsCodes(metadata.ExtractQueryAliases("GANA-2845"))
	if len(got) == 0 || got[0] != "200GANA-2845" {
		t.Fatalf("%v", got)
	}
	got = mgsCodes([]string{"200GANA-2845", "GANA-2845", "GANA2845"})
	if strings.Join(got, ",") != "200GANA-2845,GANA-2845" {
		t.Fatalf("%v", got)
	}
	if got := mgsCodes([]string{"SIRO-4000"}); strings.Join(got, ",") != "SIRO-4000" {
		t.Fatalf("%v", got)
	}
	if got := mgsCodes([]string{"1234567", "free text"}); len(got) != 0 {
		t.Fatalf("%v", got)
	}
	if got := mgsCodes([]string{"LUXU-1234"}); got[0] != "259LUXU-1234" {
		t.Fatalf("%v", got)
	}
}

func TestMgsSearchDirectProbe(t *testing.T) {
	s := fanzaNewServer(t, mgsHandler)
	p := NewMgs(Options{BaseURL: s.URL, UserAgent: "UA-MGS", Cookie: "x=y"})
	q := Query{Number: "GANA-2845", Identity: metadata.NumberIdentity{QueryAliases: metadata.ExtractQueryAliases("GANA-2845")}}
	c, err := p.Search(context.Background(), q)
	if err != nil || len(c) != 1 {
		t.Fatalf("%v %v", c, err)
	}
	if c[0].ID != "200GANA-2845" || c[0].Number != "200GANA-2845" || c[0].Provider != "MGS" || c[0].ReleaseDate != "2023-05-01" {
		t.Fatalf("%+v", c[0])
	}
	if metadata.NumberMatchTier(c[0].Number, "GANA-2845") < 2 {
		t.Fatal("number must match query tier>=2")
	}
	// the last detail probe carried the cookie / UA
	var found bool
	s.mu.Lock()
	for _, r := range s.reqs {
		if strings.Contains(r.URL.Path, "200GANA-2845") {
			found = true
			ck := r.Header.Get("Cookie")
			if !strings.Contains(ck, "adc=1") || !strings.Contains(ck, "x=y") || r.Header.Get("User-Agent") != "UA-MGS" {
				t.Fatalf("headers %v", r.Header)
			}
		}
	}
	s.mu.Unlock()
	if !found {
		t.Fatal("no detail probe")
	}
}

func TestMgsSearchPageAndNoResult(t *testing.T) {
	s := fanzaNewServer(t, mgsHandler)
	p := NewMgs(Options{BaseURL: s.URL})
	c, err := p.Search(context.Background(), Query{Number: "SIRO-9999"})
	if err != nil || len(c) != 2 {
		t.Fatalf("%v %v", c, err)
	}
	if c[0].ID != "SIRO-9999" || c[0].Number != "SIRO-9999" || c[0].Title != "Siro Title" || !strings.HasPrefix(c[1].ThumbURL, "http") {
		t.Fatalf("%+v", c)
	}
	c, err = p.Search(context.Background(), Query{Number: "NOPE-999"})
	if c != nil || err != nil {
		t.Fatalf("%v %v", c, err)
	}
}

func TestMgsGetMovie(t *testing.T) {
	s := fanzaNewServer(t, mgsHandler)
	p := NewMgs(Options{BaseURL: s.URL})
	m, err := p.GetMovie(context.Background(), "200GANA-2845")
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "200GANA-2845" || m.Number != "200GANA-2845" || m.OriginalNumber != "200GANA-2845" || !strings.HasPrefix(m.Title, "【初撮り】") {
		t.Fatalf("%+v", m)
	}
	if m.ReleaseDate != "2023-05-01" || m.Runtime != 62 || m.Score != 4.5 || m.Maker != "Maker M" || m.Label != "Label L" || m.Series != "Series X" {
		t.Fatalf("%+v", m)
	}
	if strings.Join(m.Actors, ",") != "Girl A" || strings.Join(m.Genres, ",") != "素人,ナンパ" || len(m.Tags) != 2 {
		t.Fatalf("%v %v", m.Actors, m.Genres)
	}
	if m.Summary != "Introduction text here." || m.OriginalSummary != m.Summary {
		t.Fatalf("summary %q", m.Summary)
	}
	if !strings.HasSuffix(m.BigCoverURL, "pb_e_200gana-2845.jpg") || !strings.HasSuffix(m.ThumbURL, "pf_o1_200gana-2845.jpg") {
		t.Fatalf("%q %q", m.BigCoverURL, m.ThumbURL)
	}
	if len(m.ExtraFanart) != 2 || !strings.Contains(m.ExtraFanart[0], "cap_e_1_") {
		t.Fatalf("%v", m.ExtraFanart)
	}
	if !strings.Contains(m.TrailerURL, "sample.mgstage.com") {
		t.Fatalf("trailer %q", m.TrailerURL)
	}
	if m.SourceIDs["MGS"] != "200GANA-2845" || m.Homepage != s.URL+"/product/product_detail/200GANA-2845/" {
		t.Fatalf("%+v", m)
	}
}

func TestMgsNotFoundBlocked(t *testing.T) {
	s := fanzaNewServer(t, mgsHandler)
	p := NewMgs(Options{BaseURL: s.URL})
	if _, err := p.GetMovie(context.Background(), "ZZZ-000"); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("%v", err)
	}
	b := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", 403) })
	pb := NewMgs(Options{BaseURL: b.URL})
	if _, err := pb.GetMovie(context.Background(), "200GANA-2845"); !IsBlocked(err) {
		t.Fatalf("%v", err)
	}
	if _, err := pb.Search(context.Background(), Query{Number: "GANA-2845"}); !IsBlocked(err) {
		t.Fatalf("%v", err)
	}
}

func TestMgsMatchURL(t *testing.T) {
	p := NewMgs(Options{})
	if id, ok := p.MatchURL("https://www.mgstage.com/product/product_detail/200GANA-2845/"); !ok || id != "200GANA-2845" {
		t.Fatalf("%q %v", id, ok)
	}
	for _, raw := range []string{"https://www.mgstage.com/search/cSearch.php", "https://example.com/product/product_detail/X-1/", "junk"} {
		if _, ok := p.MatchURL(raw); ok {
			t.Errorf("%s matched", raw)
		}
	}
}
