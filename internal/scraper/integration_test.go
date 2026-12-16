package scraper

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper/plugins"
)

// Real built-in FC2 provider, driven through the engine's governed HTTP client against a fixture server.
func TestEngineBuiltinProviderOverHTTPFixture(t *testing.T) {
	var hits, sawCookie, sawUA atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if strings.Contains(r.Header.Get("Cookie"), "wei6H=1") {
			sawCookie.Add(1)
		}
		if r.Header.Get("User-Agent") == "engine-ua" {
			sawUA.Add(1)
		}
		if r.URL.Path != "/article/1234567/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<html><head><meta property="og:title" content="素人テスト作品 - FC2コンテンツマーケット">
<meta property="og:image" content="https://img.example/cover.jpg"></head><body>
<div class="items_article_headerInfo"><h3>素人テスト作品 【無修正】</h3><ul><li>販売者: <a href="/users/s/">テスト販売者</a></li></ul></div>
<div class="items_article_Releasedate"><p>販売日 : 2023/05/01</p></div>
<section class="items_article_TagArea"><a>素人</a><a>ハメ撮り</a></section></body></html>`)
	}))
	defer srv.Close()

	cache := &MemoryCache{}
	e := newEngine(t, Config{
		ProviderPriority: []string{"FC2"}, UserAgent: "engine-ua", Cache: cache, CacheTTL: time.Hour,
		Providers: map[string]ProviderSettings{"FC2": {Enabled: true, BaseURL: srv.URL}},
	})
	res, err := e.ScrapeFilename(context.Background(), "FC2PPV-1234567.mp4", nil)
	if err != nil || res.Conflict {
		t.Fatalf("scrape: err=%v res=%+v", err, res)
	}
	m := res.Movie
	if m.Number != "FC2-PPV-1234567" || m.Provider != "FC2" || m.ReleaseDate != "2023-05-01" || m.Maker == "" && len(m.Genres) == 0 {
		t.Fatalf("movie: %+v", m)
	}
	if sawCookie.Load() == 0 || sawUA.Load() == 0 {
		t.Fatalf("cookie/UA not forwarded (cookie=%d ua=%d)", sawCookie.Load(), sawUA.Load())
	}
	before := hits.Load()
	if _, err := e.ScrapeFilename(context.Background(), "FC2PPV-1234567.mp4", nil); err != nil || hits.Load() != before {
		t.Fatalf("second scrape should be served from scrape_cache (hits %d -> %d, err=%v)", before, hits.Load(), err)
	}
	// a 404 article is a clean miss
	if _, err := e.ScrapeByNumber(context.Background(), "FC2-PPV-7654321", nil); err != metadata.ErrNotFound && !strings.Contains(fmt.Sprint(err), "not found") {
		t.Fatalf("404 article: %v", err)
	}
	// built-in provider test probe
	if tr := e.TestProvider(context.Background(), "FC2", "FC2-PPV-1234567"); !tr.OK || tr.Title == "" {
		t.Fatalf("TestProvider: %+v", tr)
	}
}

func TestEngineLocalNFOProvider(t *testing.T) {
	dir := t.TempDir()
	nfo := `<?xml version="1.0" encoding="utf-8"?>
<movie><title>本地标题 SSIS-001</title><originaltitle>ローカルタイトル</originaltitle><num>SSIS-001</num><plot>剧情</plot>
<premiered>2021-03-05</premiered><runtime>120</runtime><studio>エスワン</studio><actor><name>三上悠亜</name></actor><genre>单体作品</genre></movie>`
	if err := os.WriteFile(filepath.Join(dir, "movie.nfo"), []byte(nfo), 0o644); err != nil {
		t.Fatal(err)
	}
	e := newEngine(t, Config{ProviderPriority: []string{"LOCAL_NFO"}})
	res, err := e.ScrapeByNumber(context.Background(), "SSIS-001", &ScrapeOptions{Dir: dir})
	if err != nil || res.Conflict {
		t.Fatalf("local nfo scrape: %v %+v", err, res)
	}
	if res.Movie.Number != "SSIS-001" || res.Movie.Provider != "LOCAL_NFO" || res.Movie.ReleaseDate != "2021-03-05" || res.Movie.Actors[0] != "三上悠亜" {
		t.Fatalf("movie: %+v", res.Movie)
	}
	// wrong number in the same directory must not be accepted
	if _, err := e.ScrapeByNumber(context.Background(), "ABP-123", &ScrapeOptions{Dir: dir}); err == nil {
		t.Fatal("nfo of another work must not match")
	}
}

func TestEngineCustomJSONPlugin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/s":
			fmt.Fprint(w, `{"data":{"items":[{"id":"42","num":"SSIS-001","title":"插件标题","cover":"https://img.example/c.jpg","date":"2021-03-05","cast":[{"name":"三上悠亜"}]}]}}`)
		case r.URL.Path == "/d/42":
			fmt.Fprint(w, `{"title":"插件标题","num":"SSIS-001","date":"2021-03-05","info":{"studio":"s1","runtime":120},"cast":[{"name":"三上悠亜"}],"tags":["单体作品"],"cover":"https://img.example/c.jpg"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	host = strings.Split(host, ":")[0]
	pc := plugins.Config{
		ID: "mysite", Name: "My Site", Type: plugins.TypeJSONRule, Enabled: true,
		AllowedDomains: []string{host}, AllowPrivateHosts: true,
		SearchURL: srv.URL + "/s?q={{number}}", DetailURL: srv.URL + "/d/{{id}}", ResultsPath: "data.items",
		SearchRules: map[string]string{"id": "json:id", "number": "json:num", "title": "json:title", "cover_url": "json:cover", "release_date": "json:date"},
		Rules:       map[string]string{"number": "json:num", "title": "json:title", "release_date": "json:date", "maker": "json:info.studio", "runtime": "json:info.runtime", "actors": "json:cast[*].name", "genres": "json:tags", "cover_url": "json:cover"},
	}
	e := newEngine(t, Config{ProviderPriority: []string{"FANZA"}, CustomPlugins: []plugins.Config{pc}})
	res, err := e.ScrapeByNumber(context.Background(), "SSIS-001", &ScrapeOptions{Providers: []string{"MYSITE"}})
	if err != nil || res.Conflict {
		t.Fatalf("plugin scrape: %v %+v", err, res)
	}
	if res.Movie.Provider != "MYSITE" || res.Movie.Title != "插件标题" || res.Movie.Runtime != 120 || res.Movie.Maker != "s1" {
		t.Fatalf("movie: %+v", res.Movie)
	}
	// plugin is also picked up automatically (custom plugin IDs are appended to the priority list)
	if names := e.selectProviders("standard", nil, false); len(names) < 2 || names[len(names)-1] != "MYSITE" {
		t.Fatalf("plugin not routed: %v", names)
	}
	// invalid plugin config surfaces as a provider error, not a panic
	bad := newEngine(t, Config{CustomPlugins: []plugins.Config{{ID: "broken", Type: "lua", Enabled: true}}})
	if tr := bad.TestProvider(context.Background(), "BROKEN", ""); tr.OK || tr.Message == "" {
		t.Fatalf("broken plugin must fail cleanly: %+v", tr)
	}
}
