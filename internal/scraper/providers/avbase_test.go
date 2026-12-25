package providers

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const avbaseSearchNext = `<html><head></head><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"works":[
{"work_id":"ssis-002","prefix":"SSIS-002","title":"SSIS-002 Other","min_date":"2021-03-01T00:00:00Z","casts":[{"name":"Cast B"}],"products":[{"image_url":"https://img.example.com/b.jpg"}]},
{"work_id":"ssis-001","prefix":"SSIS-001","title":"SSIS-001 Test Title","min_date":"2021-02-19","casts":[{"name":"Cast A"},{"name":"Cast C"}],"products":[{"image_url":"/img/a.jpg"}]}
]}},"page":"/works"}</script></body></html>`

const avbaseSearchHTMLOnly = `<html><body><div class="works">
<a href="/works/abp-123"><img src="/t/abp.jpg" alt="ABP-123 Anchor Title"></a>
<a href="/works/abp-123">dup</a><a href="/works/MGS%3A200GANA-2845">MGS item</a></div></body></html>`

const avbaseDetailNext = `<html><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"work":{
"work_id":"ssis-001","prefix":"SSIS-001","title":"SSIS-001 Test Title","min_date":"2021-02-19",
"casts":[{"name":"Cast A"},{"name":"Cast C"}],"genres":[{"name":"Genre1"},{"name":"Genre2"}],
"products":[
{"id":"dmm:ssis00001","title":"SSIS-001 Product","source":"dmm","image_url":"https://img.example.com/ssis00001pl.jpg","thumbnail_url":"https://img.example.com/ssis00001ps.jpg",
 "maker":{"name":"Maker M"},"label":{"name":"Label L"},"series":"Series X","volume":"120分","description":"Summary text",
 "sample_image_urls":[{"s":"https://img.example.com/s1.jpg","l":"https://img.example.com/l1.jpg"},"https://img.example.com/l2.jpg"],
 "iteminfo":{"genre":[{"name":"Genre2"},{"name":"Genre3"}]}}
]}}}}</script></body></html>`

func avbaseHandler(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/works" && r.URL.Query().Get("q") == "SSIS-001":
		w.Write([]byte(avbaseSearchNext))
	case r.URL.Path == "/works" && r.URL.Query().Get("q") == "ABP-123":
		w.Write([]byte(avbaseSearchHTMLOnly))
	case r.URL.Path == "/works":
		w.Write([]byte(`<html><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"works":[]}}}</script></body></html>`))
	case r.URL.Path == "/works/ssis-001":
		w.Write([]byte(avbaseDetailNext))
	case r.URL.Path == "/works/plain-001":
		w.Write([]byte(`<html><head><meta property="og:title" content="PLAIN-001 Plain"><meta property="og:image" content="/p.jpg"></head><body><h1>PLAIN-001 Plain</h1></body></html>`))
	default:
		http.NotFound(w, r)
	}
}

func TestAvbaseRegistered(t *testing.T) {
	p, ok := New("avbase", Options{})
	if !ok || p.Name() != "AVBASE" {
		t.Fatal("not registered")
	}
	if _, ok := p.(URLProvider); !ok {
		t.Fatal("URLProvider missing")
	}
}

func TestAvbaseSearchNextData(t *testing.T) {
	s := fanzaNewServer(t, avbaseHandler)
	p := NewAvbase(Options{BaseURL: s.URL, UserAgent: "UA-AB", Cookie: "k=v"})
	q := Query{Number: "SSIS-001", Identity: metadata.NumberIdentity{QueryAliases: metadata.ExtractQueryAliases("SSIS-001")}}
	c, err := p.Search(context.Background(), q)
	if err != nil || len(c) != 2 {
		t.Fatalf("%v %v", c, err)
	}
	if c[0].ID != "ssis-001" || c[0].Number != "SSIS-001" || c[0].Title != "Test Title" || c[0].ReleaseDate != "2021-02-19" || strings.Join(c[0].Actors, ",") != "Cast A,Cast C" {
		t.Fatalf("%+v", c[0])
	}
	if c[0].CoverURL != s.URL+"/img/a.jpg" || c[1].ReleaseDate != "2021-03-01" || c[1].CoverURL != "https://img.example.com/b.jpg" {
		t.Fatalf("%+v %+v", c[0], c[1])
	}
	r := s.last()
	if r.Header.Get("User-Agent") != "UA-AB" || r.Header.Get("Cookie") != "k=v" || r.URL.Query().Get("q") != "SSIS-001" {
		t.Fatalf("%v", r)
	}
}

func TestAvbaseSearchHTMLFallbackAndNoResult(t *testing.T) {
	s := fanzaNewServer(t, avbaseHandler)
	p := NewAvbase(Options{BaseURL: s.URL})
	c, err := p.Search(context.Background(), Query{Number: "ABP-123"})
	if err != nil || len(c) != 2 {
		t.Fatalf("%v %v", c, err)
	}
	if c[0].ID != "abp-123" || c[0].Number != "ABP-123" || c[0].Title != "Anchor Title" || c[0].ThumbURL != s.URL+"/t/abp.jpg" {
		t.Fatalf("%+v", c[0])
	}
	if c[1].ID != "MGS:200GANA-2845" {
		t.Fatalf("%+v", c[1])
	}
	c, err = p.Search(context.Background(), Query{Number: "NOPE-999"})
	if c != nil || err != nil {
		t.Fatalf("%v %v", c, err)
	}
}

func TestAvbaseGetMovie(t *testing.T) {
	s := fanzaNewServer(t, avbaseHandler)
	p := NewAvbase(Options{BaseURL: s.URL})
	m, err := p.GetMovie(context.Background(), "ssis-001")
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "ssis-001" || m.Number != "SSIS-001" || m.Title != "Test Title" || m.OriginalTitle != "Test Title" || m.ReleaseDate != "2021-02-19" {
		t.Fatalf("%+v", m)
	}
	if m.Maker != "Maker M" || m.Label != "Label L" || m.Series != "Series X" || m.Runtime != 120 || m.Summary != "Summary text" {
		t.Fatalf("%+v", m)
	}
	if strings.Join(m.Actors, ",") != "Cast A,Cast C" || strings.Join(m.Genres, ",") != "Genre1,Genre2,Genre3" || len(m.Tags) != 3 {
		t.Fatalf("%v %v", m.Actors, m.Genres)
	}
	if m.CoverURL != "https://img.example.com/ssis00001pl.jpg" || m.BigCoverURL != m.CoverURL || !strings.HasSuffix(m.ThumbURL, "ps.jpg") {
		t.Fatalf("%+v", m)
	}
	if len(m.ExtraFanart) != 2 || m.ExtraFanart[0] != "https://img.example.com/l1.jpg" {
		t.Fatalf("%v", m.ExtraFanart)
	}
	if m.SourceIDs["AVBASE"] != "ssis-001" || m.Provider != "AVBASE" || m.Homepage != s.URL+"/works/ssis-001" {
		t.Fatalf("%+v", m)
	}
	// HTML fallback
	m, err = p.GetMovie(context.Background(), "plain-001")
	if err != nil || m.Title != "Plain" || m.Number != "PLAIN-001" || m.CoverURL != s.URL+"/p.jpg" {
		t.Fatalf("%+v %v", m, err)
	}
}

func TestAvbaseNotFoundBlocked(t *testing.T) {
	s := fanzaNewServer(t, avbaseHandler)
	p := NewAvbase(Options{BaseURL: s.URL})
	if _, err := p.GetMovie(context.Background(), "zzz-000"); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("%v", err)
	}
	b := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "rate", 429) })
	pb := NewAvbase(Options{BaseURL: b.URL})
	if _, err := pb.GetMovie(context.Background(), "ssis-001"); !IsBlocked(err) {
		t.Fatalf("%v", err)
	}
	if _, err := pb.Search(context.Background(), Query{Number: "SSIS-001"}); !IsBlocked(err) {
		t.Fatalf("%v", err)
	}
}

func TestAvbaseMatchURL(t *testing.T) {
	p := NewAvbase(Options{})
	for raw, want := range map[string]string{
		"https://www.avbase.net/works/ssis-001":         "ssis-001",
		"https://www.avbase.net/works/MGS%3A200GANA-28": "MGS:200GANA-28",
		"https://avbase.net/works/abc-1?x=1":            "abc-1",
	} {
		if id, ok := p.MatchURL(raw); !ok || id != want {
			t.Errorf("%s => %q %v", raw, id, ok)
		}
	}
	for _, raw := range []string{"https://www.avbase.net/works", "https://www.avbase.net/talents/1", "https://example.com/works/abc"} {
		if _, ok := p.MatchURL(raw); ok {
			t.Errorf("%s matched", raw)
		}
	}
}

func TestAvbaseGetMovieActorAvatars(t *testing.T) {
	const detailWithAvatars = `<html><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"work":{
"work_id":"ssis-900","prefix":"SSIS-900","title":"SSIS-900 Avatar Test","min_date":"2024-05-01",
"casts":[
  {"name":"三上悠亜","image_url":"/talents/yua.jpg"},
  {"actor":{"name":"河北彩花","image_url":"https://img.example.com/saika.jpg"}},
  {"name":"橋本ありな"},
  {"name":"PlaceholderCast","thumb":"/img/noimage.jpg"}
],
"products":[
  {"id":"dmm:ssis00900","image_url":"https://img.example.com/cover.jpg",
   "casts":[
     {"name":"三上悠亜","avatar_url":"https://img.example.com/should-not-override.jpg"},
     {"name":"橋本ありな","avatar_url":"https://img.example.com/arina.jpg"}
   ]}
]
}}}}</script></body></html>`

	s := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/works/ssis-900" {
			_, _ = w.Write([]byte(detailWithAvatars))
			return
		}
		http.NotFound(w, r)
	})
	p := NewAvbase(Options{BaseURL: s.URL})
	m, err := p.GetMovie(context.Background(), "ssis-900")
	if err != nil {
		t.Fatalf("GetMovie: %v", err)
	}
	if len(m.ActorAvatars) != 3 {
		t.Fatalf("expected 3 actor avatars, got %+v", m.ActorAvatars)
	}
	if got := m.ActorAvatars["三上悠亜"]; got != s.URL+"/talents/yua.jpg" {
		t.Fatalf("三上悠亜 avatar = %q, want %q", got, s.URL+"/talents/yua.jpg")
	}
	if got := m.ActorAvatars["河北彩花"]; got != "https://img.example.com/saika.jpg" {
		t.Fatalf("河北彩花 avatar = %q", got)
	}
	if got := m.ActorAvatars["橋本ありな"]; got != "https://img.example.com/arina.jpg" {
		t.Fatalf("橋本ありな avatar (from products.casts fallback) = %q", got)
	}
	if _, ok := m.ActorAvatars["PlaceholderCast"]; ok {
		t.Fatalf("placeholder avatar should be filtered: %+v", m.ActorAvatars)
	}
}

func TestAvbaseFiltersMaleActorsByGenderAndKnownList(t *testing.T) {
	const searchWithMales = `<html><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"works":[
{"work_id":"ssis-888","prefix":"SSIS-888","title":"SSIS-888 Male Filter","min_date":"2024-06-01",
 "casts":[
   {"name":"白峰ミウ","gender":"female"},
   {"name":"GenderMale","gender":"male"},
   {"name":"SexM","sex":"m"},
   {"name":"SexMan","sex":"man"},
   {"name":"GenderCN","gender":"男"},
   {"name":"BoolMale","is_male":true},
   {"actor":{"name":"NestedMale","gender":"male"}},
   {"name":"貞松大輔"},
   {"name":"結城結弦"}
 ],
 "products":[{"image_url":"https://img.example.com/c.jpg"}]}
]}}}</script></body></html>`

	const detailWithMales = `<html><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"work":{
"work_id":"ssis-888","prefix":"SSIS-888","title":"SSIS-888 Male Filter","min_date":"2024-06-01",
"casts":[
  {"name":"白峰ミウ","gender":"female","image_url":"https://img.example.com/miu.jpg"},
  {"name":"GenderMale","gender":"male","image_url":"https://img.example.com/gm.jpg"},
  {"name":"SexCN","sex":"男","image_url":"https://img.example.com/cn.jpg"},
  {"name":"BoolMale","is_male":true,"image_url":"https://img.example.com/bm.jpg"},
  {"actor":{"name":"NestedMale","is_male":true,"image_url":"https://img.example.com/nm.jpg"}},
  {"name":"貞松大輔","image_url":"https://img.example.com/sadamatsu.jpg"}
],
"products":[
  {"id":"dmm:ssis00888","image_url":"https://img.example.com/cover.jpg",
   "casts":[
     {"name":"小田切ジュン","avatar_url":"https://img.example.com/odagiri.jpg"},
     {"name":"三上悠亜","avatar_url":"https://img.example.com/yua.jpg"}
   ]}
]
}}}}</script></body></html>`

	s := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/works":
			_, _ = w.Write([]byte(searchWithMales))
		case r.URL.Path == "/works/ssis-888":
			_, _ = w.Write([]byte(detailWithMales))
		default:
			http.NotFound(w, r)
		}
	})
	p := NewAvbase(Options{BaseURL: s.URL})

	cands, err := p.Search(context.Background(), Query{Number: "SSIS-888"})
	if err != nil || len(cands) != 1 {
		t.Fatalf("Search: cands=%v err=%v", cands, err)
	}
	if strings.Join(cands[0].Actors, ",") != "白峰ミウ" {
		t.Fatalf("Search actors should filter males, got %v", cands[0].Actors)
	}

	m, err := p.GetMovie(context.Background(), "ssis-888")
	if err != nil {
		t.Fatalf("GetMovie: %v", err)
	}
	if strings.Join(m.Actors, ",") != "白峰ミウ" {
		t.Fatalf("GetMovie actors should filter males, got %v", m.Actors)
	}
	if len(m.ActorAvatars) != 2 || m.ActorAvatars["白峰ミウ"] == "" || m.ActorAvatars["三上悠亜"] == "" {
		t.Fatalf("GetMovie ActorAvatars should exclude all males, got %+v", m.ActorAvatars)
	}
	for _, male := range []string{"GenderMale", "SexCN", "BoolMale", "NestedMale", "貞松大輔", "小田切ジュン"} {
		if _, ok := m.ActorAvatars[male]; ok {
			t.Fatalf("male actor %q leaked into ActorAvatars: %+v", male, m.ActorAvatars)
		}
	}
}
