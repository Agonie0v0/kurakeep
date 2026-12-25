package providers

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const javbusSearchHTML = `<html><body><div class="container-fluid pt-10"><div id="waterfall">
<div class="item"><a class="movie-box" href="%ROOT%/SSIS-002">
<div class="photo-frame"><img src="/pics/thumb/2abc.jpg" title="Other Title"></div>
<div class="photo-info"><span>Other Title<br><date>SSIS-002</date> / <date>2021-03-01</date></span></div></a></div>
<div class="item"><a class="movie-box" href="%ROOT%/SSIS-001">
<div class="photo-frame"><img src="/pics/thumb/1abc.jpg" title="Test Title"></div>
<div class="photo-info"><span>Test Title<br><date>SSIS-001</date> / <date>2021-02-19</date></span></div></a></div>
</div></div></body></html>`

const javbusDetailHTML = `<html><body><div class="container">
<h3>SSIS-001 測試標題</h3>
<div class="row movie"><div class="col-md-9 screencap"><a class="bigImage" href="/pics/cover/1abc_b.jpg"><img src="/pics/cover/1abc_b.jpg" title="SSIS-001 測試標題"></a></div>
<div class="col-md-3 info">
<p><span class="header">識別碼:</span> <span style="color:#CC0000;">SSIS-001</span></p>
<p><span class="header">發行日期:</span> 2021-02-19</p>
<p><span class="header">長度:</span> 120分鐘</p>
<p><span class="header">導演:</span> <a href="/director/1">Dir D</a></p>
<p><span class="header">製作商:</span> <a href="/studio/1">Maker M</a></p>
<p><span class="header">發行商:</span> <a href="/label/1">Label L</a></p>
<p><span class="header">系列:</span> <a href="/series/1">Series X</a></p>
<p class="header">類別:</p>
<p><span class="genre"><label><input type="checkbox" name="gr_sel" value="1"><a href="/genre/1">Genre1</a></label></span>
<span class="genre"><label><input type="checkbox" name="gr_sel" value="2"><a href="/genre/2">Genre2</a></label></span></p>
<p class="star-show"><span class="header">演員</span></p>
<p><span class="genre"><a href="/star/a1">Actress A</a></span></p>
</div></div>
<div id="sample-waterfall">
<a class="sample-box" href="/pics/sample/1abc_1.jpg"><div class="photo-frame"><img src="/pics/sample/1abc_1_t.jpg"></div></a>
<a class="sample-box" href="https://img.example.com/sample/1abc_2.jpg"><div class="photo-frame"><img src="x"></div></a>
</div>
<ul><li><div class="star-name"><a href="/star/a1" title="Actress A">Actress A</a></div></li>
<li><div class="star-name"><a href="/star/a2" title="Actress B">Actress B</a></div></li></ul>
</div></body></html>`

func javbusHandler(root func() string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search/SSIS-001":
			w.Write([]byte(strings.ReplaceAll(javbusSearchHTML, "%ROOT%", root())))
		case "/uncensored/search/UNC-1":
			w.Write([]byte(strings.ReplaceAll(javbusSearchHTML, "%ROOT%", root())))
		case "/SSIS-001":
			if r.Header.Get("Cookie") == "" {
				http.Error(w, "age", 403)
				return
			}
			w.Write([]byte(javbusDetailHTML))
		default:
			http.NotFound(w, r)
		}
	}
}

func javbusServer(t *testing.T) *fanzaSrv {
	var s *fanzaSrv
	s = fanzaNewServer(t, javbusHandler(func() string { return s.URL }))
	return s
}

func TestJavbusRegistered(t *testing.T) {
	p, ok := New("JavBus", Options{})
	if !ok || p.Name() != "JAVBUS" {
		t.Fatal("not registered")
	}
	if _, ok := p.(URLProvider); !ok {
		t.Fatal("URLProvider missing")
	}
}

func TestJavbusSearch(t *testing.T) {
	s := javbusServer(t)
	p := NewJavbus(Options{BaseURL: s.URL, UserAgent: "UA-JB", Cookie: "bus=1"})
	c, err := p.Search(context.Background(), Query{Number: "SSIS-001"})
	if err != nil || len(c) != 2 {
		t.Fatalf("%v %v", c, err)
	}
	if c[0].ID != "SSIS-001" || c[0].Number != "SSIS-001" || c[0].ReleaseDate != "2021-02-19" || c[0].Title != "Test Title" || c[0].Provider != "JAVBUS" {
		t.Fatalf("%+v", c[0])
	}
	if c[0].CoverURL != s.URL+"/pics/thumb/1abc.jpg" {
		t.Fatalf("cover %s", c[0].CoverURL)
	}
	r := s.last()
	cookie := r.Header.Get("Cookie")
	if r.Header.Get("User-Agent") != "UA-JB" || !strings.Contains(cookie, "bus=1") || !strings.Contains(cookie, "existmag=all") || !strings.Contains(cookie, "age=verified") || !strings.Contains(cookie, "dv=1") {
		t.Fatalf("headers %v", r.Header)
	}
}

func TestJavbusCustomCookieOverridesWithoutDuplicateKeys(t *testing.T) {
	s := javbusServer(t)
	p := NewJavbus(Options{BaseURL: s.URL, Cookie: "age=custom; bus=1; mypage=0"})
	if _, err := p.Search(context.Background(), Query{Number: "SSIS-001"}); err != nil {
		t.Fatalf("search failed: %v", err)
	}
	cookie := s.last().Header.Get("Cookie")
	if !strings.Contains(cookie, "age=custom") || strings.Contains(cookie, "age=verified") {
		t.Fatalf("expected user age=custom override without age=verified, got %q", cookie)
	}
	for _, want := range []string{"bus=1", "mypage=0", "existmag=all", "dv=1"} {
		if !strings.Contains(cookie, want) {
			t.Fatalf("expected %q in cookie %q", want, cookie)
		}
	}
}

func TestJavbusSearchUncensoredFallbackAndNoResult(t *testing.T) {
	s := javbusServer(t)
	p := NewJavbus(Options{BaseURL: s.URL})
	c, err := p.Search(context.Background(), Query{Number: "UNC-1"})
	if err != nil || len(c) != 2 {
		t.Fatalf("%v %v", c, err)
	}
	c, err = p.Search(context.Background(), Query{Number: "NOPE-999"})
	if c != nil || err != nil {
		t.Fatalf("%v %v", c, err)
	}
}

func TestJavbusGetMovie(t *testing.T) {
	s := javbusServer(t)
	p := NewJavbus(Options{BaseURL: s.URL})
	m, err := p.GetMovie(context.Background(), "SSIS-001")
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "SSIS-001" || m.Number != "SSIS-001" || m.Title != "測試標題" || m.ReleaseDate != "2021-02-19" || m.Runtime != 120 {
		t.Fatalf("%+v", m)
	}
	if m.Director != "Dir D" || m.Maker != "Maker M" || m.Label != "Label L" || m.Series != "Series X" {
		t.Fatalf("%+v", m)
	}
	if strings.Join(m.Genres, ",") != "Genre1,Genre2" || strings.Join(m.Actors, ",") != "Actress A,Actress B" {
		t.Fatalf("genres %v actors %v", m.Genres, m.Actors)
	}
	if m.BigCoverURL != s.URL+"/pics/cover/1abc_b.jpg" || m.ThumbURL != s.URL+"/pics/thumb/1abc.jpg" {
		t.Fatalf("images %q %q", m.BigCoverURL, m.ThumbURL)
	}
	if len(m.ExtraFanart) != 2 || m.ExtraFanart[0] != s.URL+"/pics/sample/1abc_1.jpg" || m.ExtraFanart[1] != "https://img.example.com/sample/1abc_2.jpg" {
		t.Fatalf("samples %v", m.ExtraFanart)
	}
	if m.SourceIDs["JAVBUS"] != "SSIS-001" || m.Homepage != s.URL+"/SSIS-001" {
		t.Fatalf("%+v", m)
	}
	if r := s.last(); !strings.Contains(r.Header.Get("Cookie"), "existmag=all") || !strings.Contains(r.Header.Get("Cookie"), "age=verified") || !strings.Contains(r.Header.Get("Cookie"), "dv=1") {
		t.Fatalf("cookie %v", r.Header)
	}
}

func TestJavbusNotFoundBlocked(t *testing.T) {
	s := javbusServer(t)
	p := NewJavbus(Options{BaseURL: s.URL})
	if _, err := p.GetMovie(context.Background(), "ZZZ-999"); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("%v", err)
	}
	b := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", 403) })
	pb := NewJavbus(Options{BaseURL: b.URL})
	if _, err := pb.GetMovie(context.Background(), "SSIS-001"); !IsBlocked(err) {
		t.Fatalf("%v", err)
	}
	if _, err := pb.Search(context.Background(), Query{Number: "SSIS-001"}); !IsBlocked(err) {
		t.Fatalf("%v", err)
	}
	cf := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<html><head><title>Just a moment...</title></head></html>`))
	})
	if _, err := NewJavbus(Options{BaseURL: cf.URL}).GetMovie(context.Background(), "SSIS-001"); !IsBlocked(err) {
		t.Fatalf("%v", err)
	}
}

func TestJavbusMatchURL(t *testing.T) {
	p := NewJavbus(Options{})
	for raw, want := range map[string]string{
		"https://www.javbus.com/SSIS-001":    "SSIS-001",
		"https://www.javbus.com/ja/SSIS-001": "SSIS-001",
		"https://www.busjav.blog/abc_123/":   "abc_123",
	} {
		if id, ok := p.MatchURL(raw); !ok || id != want {
			t.Errorf("%s => %q %v", raw, id, ok)
		}
	}
	for _, raw := range []string{"https://www.javbus.com/", "https://www.javbus.com/search/abc", "https://www.javbus.com/star/xyz", "https://example.com/SSIS-001"} {
		if _, ok := p.MatchURL(raw); ok {
			t.Errorf("%s matched", raw)
		}
	}
}

func TestJavbusGetMovieActorAvatarsAndPlaceholderFilter(t *testing.T) {
	const avatarHTML = `<html><body><div class="container">
<h3>SSIS-888 測試標題</h3>
<div class="row movie"><div class="col-md-9 screencap"><a class="bigImage" href="/pics/cover/8abc_b.jpg"><img src="/pics/cover/8abc_b.jpg"></a></div>
<div class="col-md-3 info">
<p><span class="header">識別碼:</span> <span>SSIS-888</span></p>
</div></div>
<div id="avatar-waterfall">
  <a class="avatar-box" href="/star/1"><div class="photo-frame"><img src="/pics/actress/yua.jpg" title="三上悠亜"></div><span>三上悠亜</span></a>
  <a class="avatar-box" href="/star/2"><div class="photo-frame"><img src="/pics/actress/nowprinting.gif" title="無頭像演員"></div><span>無頭像演員</span></a>
  <a class="avatar-box" href="/star/3"><div class="photo-frame"><img src="https://cdn.example.com/noimage.png" title="占位演員"></div><span>占位演員</span></a>
  <a class="avatar-box" href="/star/4"><div class="photo-frame"><img src="https://cdn.example.com/default_avatar.jpg" title="默認演員"></div><span>默認演員</span></a>
  <a class="avatar-box" href="/star/5"><div class="photo-frame"><img src="https://cdn.example.com/saika.jpg" title="河北彩花"></div><span>河北彩花</span></a>
</div>
</div></body></html>`

	s := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/SSIS-888" {
			_, _ = w.Write([]byte(avatarHTML))
			return
		}
		http.NotFound(w, r)
	})
	p := NewJavbus(Options{BaseURL: s.URL})
	m, err := p.GetMovie(context.Background(), "SSIS-888")
	if err != nil {
		t.Fatalf("GetMovie: %v", err)
	}
	if len(m.Actors) != 5 {
		t.Fatalf("expected 5 actors, got %v", m.Actors)
	}
	if len(m.ActorAvatars) != 2 {
		t.Fatalf("expected 2 non-placeholder avatars, got %+v", m.ActorAvatars)
	}
	if got := m.ActorAvatars["三上悠亜"]; got != s.URL+"/pics/actress/yua.jpg" {
		t.Fatalf("三上悠亜 avatar = %q, want %q", got, s.URL+"/pics/actress/yua.jpg")
	}
	if got := m.ActorAvatars["河北彩花"]; got != "https://cdn.example.com/saika.jpg" {
		t.Fatalf("河北彩花 avatar = %q", got)
	}
	for _, blocked := range []string{"無頭像演員", "占位演員", "默認演員"} {
		if _, ok := m.ActorAvatars[blocked]; ok {
			t.Fatalf("placeholder avatar for %q should be filtered: %+v", blocked, m.ActorAvatars)
		}
	}
}
