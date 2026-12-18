package subtitle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOpenSubtitlesProvider(t *testing.T) {
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/subtitles", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Api-Key") != "KEY" || r.Header.Get("User-Agent") != "KuraKeep v2.0" {
			http.Error(w, "bad headers", 401)
			return
		}
		if r.URL.Query().Get("query") != "ABC-123" || r.URL.Query().Get("languages") != "zh-cn,zh-tw,ja,en" {
			http.Error(w, "bad query "+r.URL.RawQuery, 400)
			return
		}
		fmt.Fprint(w, `{"data":[
		 {"id":"1","attributes":{"language":"ja","download_count":10,"release":"ABC-123 1080p","files":[{"file_id":111,"file_name":"ABC-123.ja.srt"}]}},
		 {"id":"2","attributes":{"language":"zh-CN","download_count":500,"release":"ABC-123","files":[{"file_id":222,"file_name":"ABC-123.zh-cn.srt"}]}},
		 {"id":"3","attributes":{"language":"zh-TW","download_count":5,"release":"XYZ-999","files":[{"file_id":333,"file_name":"XYZ-999.srt"}]}},
		 {"id":"4","attributes":{"language":"en","files":[]}}
		]}`)
	})
	mux.HandleFunc("/api/v1/login", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		if b["username"] != "u" || b["password"] != "p" {
			http.Error(w, "no", 401)
			return
		}
		fmt.Fprint(w, `{"token":"TOK"}`)
	})
	mux.HandleFunc("/api/v1/download", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]int
		json.NewDecoder(r.Body).Decode(&b)
		if r.Header.Get("Authorization") != "Bearer TOK" || r.Header.Get("Api-Key") != "KEY" || b["file_id"] != 222 {
			http.Error(w, "unauthorized", 401)
			return
		}
		fmt.Fprintf(w, `{"link":"%s/files/222.srt","file_name":"ABC-123.zh-cn.srt","remaining":9}`, srv.URL)
	})
	mux.HandleFunc("/files/222.srt", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, sampleSRT) })
	srv = httptest.NewServer(mux)
	defer srv.Close()

	p := NewOpenSubtitlesProvider("KEY", srv.URL+"/api/v1")
	p.Username, p.Password = "u", "p"
	res, err := p.Search(context.Background(), Query{Number: "ABC-123"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 {
		t.Fatalf("want 2 results (other work + empty files dropped), got %+v", res)
	}
	var zh Result
	for _, r := range res {
		if r.ID == "222" {
			zh = r
		}
	}
	if zh.Lang != "zh-Hans" || zh.Downloads != 500 || zh.Provider != "opensubtitles" || zh.Filename != "ABC-123.zh-cn.srt" {
		t.Errorf("bad result %+v", zh)
	}
	for _, r := range res {
		if r.ID == "111" && r.Score >= zh.Score {
			t.Errorf("zh should outrank ja: %v vs %v", zh.Score, r.Score)
		}
	}
	data, name, err := p.Download(context.Background(), zh)
	if err != nil || string(data) != sampleSRT || name != "ABC-123.zh-cn.srt" {
		t.Fatalf("download: %v %q %q", err, name, data)
	}
	// 缺少 API key
	if _, err := NewOpenSubtitlesProvider("", srv.URL+"/api/v1").Search(context.Background(), Query{Number: "ABC-123"}); err == nil {
		t.Error("want error without key")
	}
	// 语言映射
	if got := osLanguages(Query{Langs: []string{"chs", "zh-Hant", "jpn"}}); got != "zh-cn,zh-tw,ja" {
		t.Errorf("osLanguages=%q", got)
	}
}

const catSearchHTML = `<html><body><table>
<tr><td><a href="subs/1/ABC-123.html">ABC-123 Some Title</a></td><td>321 downloads</td></tr>
<tr><td><a href="subs/2/XYZ-999.html">XYZ-999 Other</a></td><td>9 downloads</td></tr>
</table></body></html>`

const catDetailHTML = `<html><head><title>ABC-123 - Subtitle Cat</title></head><body>
<a id="download_zh-CN" href="/subs/1/ABC-123-zh-CN.srt">Download</a>
<a id="download_ja" href="/subs/1/ABC-123-ja.srt">Download</a>
<a id="download_en" href="/subs/1/ABC-123-en.srt">Download</a>
</body></html>`

func TestSubtitleCatProvider(t *testing.T) {
	var detailHits int
	mux := http.NewServeMux()
	mux.HandleFunc("/index.php", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("search") != "ABC-123" {
			http.Error(w, "bad", 400)
			return
		}
		io.WriteString(w, catSearchHTML)
	})
	mux.HandleFunc("/subs/1/ABC-123.html", func(w http.ResponseWriter, r *http.Request) { detailHits++; io.WriteString(w, catDetailHTML) })
	mux.HandleFunc("/subs/2/XYZ-999.html", func(w http.ResponseWriter, r *http.Request) { t.Error("must not fetch other work's page") })
	mux.HandleFunc("/subs/1/ABC-123-zh-CN.srt", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, sampleSRT) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	p := NewSubtitleCatProvider(srv.URL)
	res, err := p.Search(context.Background(), Query{Number: "ABC-123"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 3 || detailHits != 1 {
		t.Fatalf("results=%+v hits=%d", res, detailHits)
	}
	best := res[0]
	for _, r := range res {
		if r.Score > best.Score {
			best = r
		}
	}
	if best.Lang != "zh-Hans" || best.Filename != "ABC-123-zh-CN.srt" || best.Downloads != 321 || !strings.HasPrefix(best.DownloadURL, srv.URL+"/subs/1/") {
		t.Errorf("best=%+v", best)
	}
	// 语言过滤
	res, err = p.Search(context.Background(), Query{Number: "ABC-123", Langs: []string{"ja"}})
	if err != nil || len(res) != 1 || res[0].Lang != "ja" {
		t.Errorf("lang filter: %+v %v", res, err)
	}
	data, name, err := p.Download(context.Background(), best)
	if err != nil || string(data) != sampleSRT || name != "ABC-123-zh-CN.srt" {
		t.Errorf("download: %v %q %q", err, name, data)
	}
}

func TestCustomProvider(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Token") != "t" || r.URL.Query().Get("q") != "ABC-123" {
			http.Error(w, "bad", 400)
			return
		}
		fmt.Fprint(w, `{"data":{"items":[
		 {"sid":7,"name":"ABC-123 chs","language":"chs","file":"/dl/7.srt","dl":50,"fn":"ABC-123.chs.srt"},
		 {"sid":8,"name":"evil","language":"en","file":"http://169.254.169.254/latest","dl":1},
		 {"sid":9,"name":"evil2","language":"en","file":"file:///etc/passwd","dl":1}
		]}}`)
	})
	mux.HandleFunc("/dl/7.srt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="real.srt"`)
		io.WriteString(w, sampleSRT)
	})
	mux.HandleFunc("/direct/ABC-123.srt", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, sampleSRT) })
	mux.HandleFunc("/direct/bad", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "<html>nope</html>") })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	p := NewCustomProvider("mycustom", srv.URL+"/api?q={number}")
	p.Headers = map[string]string{"X-Token": "t"}
	p.ListPath = "data.items"
	p.Fields = CustomFields{ID: "sid", Title: "name", Lang: "language", URL: "file", Downloads: "dl", Filename: "fn"}
	if p.Name() != "mycustom" {
		t.Error("name")
	}
	res, err := p.Search(context.Background(), Query{Number: "ABC-123"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].ID != "7" || res[0].Lang != "zh-Hans" || res[0].Downloads != 50 || res[0].DownloadURL != srv.URL+"/dl/7.srt" {
		t.Fatalf("res=%+v", res)
	}
	data, name, err := p.Download(context.Background(), res[0])
	if err != nil || string(data) != sampleSRT || name != "real.srt" {
		t.Errorf("download: %v %q %q", err, name, data)
	}

	d := NewCustomProvider("", srv.URL+"/direct/{number}.srt")
	res, err = d.Search(context.Background(), Query{Number: "ABC-123"})
	if err != nil || len(res) != 1 || res[0].Filename != "ABC-123.srt" {
		t.Fatalf("direct: %+v %v", res, err)
	}
	if data, _, err := d.Download(context.Background(), res[0]); err != nil || string(data) != sampleSRT {
		t.Errorf("direct download: %v", err)
	}
	if _, err := NewCustomProvider("", srv.URL+"/direct/bad?{number}").Search(context.Background(), Query{Number: "ABC-123"}); err == nil {
		t.Error("html direct response must be rejected")
	}
}

func TestSSRFBlocked(t *testing.T) {
	// 恶意下载链接：不同端口的回环 / 元数据地址 / file 协议
	for _, link := range []string{"http://127.0.0.1:1/x.srt", "http://169.254.169.254/latest/meta-data", "http://localhost/x", "http://[::1]/x", "http://10.0.0.5/x", "file:///etc/passwd", "ftp://example.com/x.srt"} {
		link := link
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/download") {
				fmt.Fprintf(w, `{"link":%q}`, link)
			}
		}))
		p := NewOpenSubtitlesProvider("K", srv.URL)
		p.Token = "T"
		_, _, err := p.Download(context.Background(), Result{ID: "1"})
		srv.Close()
		if err == nil || !(errors.Is(err, ErrBlockedHost) || errors.Is(err, ErrBadURL)) {
			t.Errorf("link %q not blocked: %v", link, err)
		}
	}
	// 同 host:port 的回环可用
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer ok.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "secret") }))
	defer other.Close()

	c := safeHTTPClient(ok.URL, time.Second*5)
	resp, err := c.Get(ok.URL)
	if err != nil {
		t.Fatalf("allowed base must work: %v", err)
	}
	resp.Body.Close()
	if resp, err := c.Get(other.URL); err == nil {
		resp.Body.Close()
		t.Error("dial to other loopback port must be blocked")
	} else if !errors.Is(err, ErrBlockedHost) {
		t.Errorf("want ErrBlockedHost, got %v", err)
	}
	// 重定向到非允许的回环端口也被拦截
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, 302) }))
	defer redir.Close()
	c2 := safeHTTPClient(redir.URL, time.Second*5)
	if resp, err := c2.Get(redir.URL); err == nil {
		resp.Body.Close()
		t.Error("redirect to blocked host must fail")
	}

	for ip, want := range map[string]bool{"127.0.0.1": true, "::1": true, "10.1.2.3": true, "172.16.0.1": true, "192.168.1.1": true,
		"169.254.1.1": true, "100.64.0.1": true, "0.0.0.0": true, "fe80::1": true, "fc00::1": true, "8.8.8.8": false, "1.1.1.1": false} {
		if got := isBlockedIP(net.ParseIP(ip)); got != want {
			t.Errorf("isBlockedIP(%s)=%v", ip, got)
		}
	}
}

func TestMaxBytes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, strings.Repeat("x", 2000))
	}))
	defer srv.Close()
	p := NewCustomProvider("c", srv.URL+"/{number}")
	p.MaxBytes = 1000
	if _, err := p.Search(context.Background(), Query{Number: "ABC-123"}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("want ErrTooLarge, got %v", err)
	}
}

type fakeProvider struct {
	name  string
	res   []Result
	err   error
	delay time.Duration
	data  []byte
}

func (f *fakeProvider) Name() string { return f.name }
func (f *fakeProvider) Search(ctx context.Context, q Query) ([]Result, error) {
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.res, f.err
}
func (f *fakeProvider) Download(ctx context.Context, r Result) ([]byte, string, error) {
	return f.data, "x.srt", nil
}

func TestRegistry(t *testing.T) {
	reg := NewRegistry()
	reg.Timeout = 200 * time.Millisecond
	reg.Register(&fakeProvider{name: "a", res: []Result{
		{ID: "1", Score: 50, Downloads: 5}, {ID: "2", Score: 90, Downloads: 1}, {ID: "1", Score: 50, Downloads: 5},
	}})
	reg.Register(&fakeProvider{name: "b", res: []Result{{Provider: "b", ID: "1", Score: 90, Downloads: 100}}})
	reg.Register(&fakeProvider{name: "c", err: errors.New("boom")})
	reg.Register(&fakeProvider{name: "slow", delay: 5 * time.Second})
	reg.Register(&fakeProvider{name: "good", data: []byte(sampleSRT)})
	reg.Register(&fakeProvider{name: "html", data: []byte("<html><body>403</body></html>")})
	reg.Register(&fakeProvider{name: "a", res: []Result{ // 同名替换
		{ID: "1", Score: 50, Downloads: 5}, {ID: "2", Score: 90, Downloads: 1}, {ID: "1", Score: 50, Downloads: 5},
	}})
	if len(reg.Names()) != 6 {
		t.Fatalf("names=%v", reg.Names())
	}
	start := time.Now()
	res, errs := reg.SearchAll(context.Background(), Query{Number: "ABC-123"})
	if time.Since(start) > 2*time.Second {
		t.Error("per-provider timeout not enforced")
	}
	if len(errs) != 2 {
		t.Errorf("errs=%v", errs)
	}
	var order []string
	for _, r := range res {
		order = append(order, r.Provider+":"+r.ID)
	}
	if strings.Join(order, ",") != "b:1,a:2,a:1" {
		t.Errorf("order=%v", order)
	}
	if _, _, err := reg.Fetch(context.Background(), "nope", Result{}); err == nil {
		t.Error("unknown provider")
	}
	if data, name, err := reg.Fetch(context.Background(), "good", Result{}); err != nil || string(data) != sampleSRT || name != "x.srt" {
		t.Errorf("fetch good: %v", err)
	}
	if _, _, err := reg.Fetch(context.Background(), "html", Result{}); !errors.Is(err, ErrHTMLContent) {
		t.Errorf("fetch html: %v", err)
	}
}

func TestSubtitleProxyAndSSRF(t *testing.T) {
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		if strings.Contains(r.URL.Path, "redirect-private") {
			http.Redirect(w, r, "http://127.0.0.1/secret.srt", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, sampleSRT)
	}))
	defer proxySrv.Close()

	origLookup := lookupSubtitleIP
	t.Cleanup(func() { lookupSubtitleIP = origLookup })
	lookupSubtitleIP = func(_ context.Context, host string) ([]net.IPAddr, error) {
		switch host {
		case "subs.public.example":
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		case "rebind.public.example":
			return []net.IPAddr{{IP: net.ParseIP("10.0.0.8")}}, nil
		default:
			return nil, fmt.Errorf("unknown host %s", host)
		}
	}

	p := NewCustomProvider("proxy-sub", "http://subs.public.example/sub/{number}.srt")
	p.ProxyURL = proxySrv.URL
	data, _, err := p.Download(context.Background(), Result{DownloadURL: "http://subs.public.example/sub/ABC-123.srt"})
	if err != nil || !strings.Contains(string(data), "你好，世界") || proxyHits.Load() != 1 {
		t.Fatalf("proxied subtitle download failed: err=%v hits=%d data=%q", err, proxyHits.Load(), string(data))
	}

	for _, bad := range []string{
		"http://127.0.0.1/a.srt",
		"http://localhost/a.srt",
		"http://svc.internal/a.srt",
		"http://rebind.public.example/a.srt",
		"http://subs.public.example/redirect-private",
	} {
		if _, _, err := p.Download(context.Background(), Result{DownloadURL: bad}); err == nil {
			t.Errorf("proxied subtitle SSRF target %q should be blocked", bad)
		}
	}

	p.ProxyURL = "ftp://127.0.0.1:21"
	if _, _, err := p.Download(context.Background(), Result{DownloadURL: "http://subs.public.example/sub/ABC-123.srt"}); err == nil {
		t.Fatal("invalid proxy scheme must fail closed")
	}
}

func TestSubtitleEnvProxyDNSGuard(t *testing.T) {
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		_, _ = io.WriteString(w, sampleSRT)
	}))
	defer proxySrv.Close()

	t.Setenv("HTTP_PROXY", proxySrv.URL)
	t.Setenv("HTTPS_PROXY", proxySrv.URL)
	t.Setenv("NO_PROXY", "")

	var lookupCalls atomic.Int32
	origLookup := lookupSubtitleIP
	t.Cleanup(func() { lookupSubtitleIP = origLookup })
	lookupSubtitleIP = func(_ context.Context, host string) ([]net.IPAddr, error) {
		lookupCalls.Add(1)
		switch host {
		case "rebind.public.example":
			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		case "unknown.public.example":
			return nil, errors.New("dns down")
		case "good.public.example":
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		default:
			return nil, fmt.Errorf("unexpected lookup host %q", host)
		}
	}

	p := NewCustomProvider("env-sub", "")
	if _, _, err := p.Download(context.Background(), Result{DownloadURL: "http://rebind.public.example/sub/ABC-123.srt"}); !errors.Is(err, ErrBlockedHost) {
		t.Fatalf("expected ErrBlockedHost for private-resolving host under env proxy, got %v", err)
	}
	if _, _, err := p.Download(context.Background(), Result{DownloadURL: "http://unknown.public.example/sub/ABC-123.srt"}); err == nil {
		t.Fatal("expected DNS error under env proxy to fail closed")
	}
	if lookupCalls.Load() < 2 {
		t.Fatalf("expected fail-closed DNS preflight checks to run, got %d calls", lookupCalls.Load())
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("env proxy must never be contacted for blocked/unresolvable hosts, got %d hits", proxyHits.Load())
	}

	data, _, err := p.Download(context.Background(), Result{DownloadURL: "http://good.public.example/sub/ABC-123.srt"})
	if err != nil || string(data) != sampleSRT {
		t.Fatalf("expected good host through env proxy to succeed, got err=%v data=%q", err, data)
	}
	if proxyHits.Load() != 1 {
		t.Fatalf("expected env proxy HTTP_PROXY to actually serve public host once, got %d hits", proxyHits.Load())
	}
}
