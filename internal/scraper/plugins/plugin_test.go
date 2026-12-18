package plugins

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
)

const detailJSON = `{"id":"x1","num":"ABC-123","title":"  Hello World ","info":{"studio":"stu","runtime":"120 min"},
"cast":[{"name":"A"},{"name":"B"},{"name":"A"}],"tags":["t1","t2"],"date":"2024-03-05T00:00:00Z",
"cover":"/c.jpg","score":"4.5","extra":["/e1.jpg","javascript:alert(1)","http://img.example.org/e2.jpg"]}`

func testServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/s", func(w http.ResponseWriter, r *http.Request) {
		if k := r.Header.Get("X-Key"); k != "" && k != "sekret" {
			http.Error(w, "bad key", 401)
			return
		}
		if r.URL.Query().Get("q") == "NONE-000" {
			fmt.Fprint(w, `{"data":{"items":[]}}`)
			return
		}
		fmt.Fprint(w, `{"data":{"items":[{"id":"x1","title":"T1","cover":"/img/1.jpg","date":"2024/3/5","cast":[{"name":"A"}]},{"id":"x2","title":"T2"},{"title":"no id"}]}}`)
	})
	mux.HandleFunc("/d/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/d/missing" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, detailJSON)
	})
	mux.HandleFunc("/html", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html><title>Foo Bar</title><span class="d">2023.12.01</span><a>G1</a><a>G2</a></html>`)
	})
	mux.HandleFunc("/redir-out", func(w http.ResponseWriter, r *http.Request) {
		_, port, _ := strings.Cut(r.Host, ":")
		http.Redirect(w, r, "http://localhost:"+port+"/d/x1", http.StatusFound)
	})
	mux.HandleFunc("/redir-in", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/d/x1", http.StatusFound)
	})
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/loop", http.StatusFound)
	})
	mux.HandleFunc("/big", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(strings.Repeat("x", 2<<20)))
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(3 * time.Second):
		case <-r.Context().Done():
		}
		fmt.Fprint(w, "{}")
	})
	mux.HandleFunc("/boom", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "internal error token="+r.Header.Get("X-Key"), 500)
	})
	mux.HandleFunc("/post", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		fmt.Fprintf(w, `{"title":"posted %s","m":%q}`, r.PostForm.Get("q"), r.Method)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func newProv(t *testing.T, srv *httptest.Server, cfg Config, opts providers.Options) *provider {
	t.Helper()
	cfg.ID = "demo"
	cfg.AllowedDomains = []string{"127.0.0.1"}
	cfg.AllowPrivateHosts = true
	if opts.HTTP == nil {
		opts.HTTP = srv.Client()
	}
	p, err := New(cfg, opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return p.(*provider)
}

func jsonCfg(srv *httptest.Server) Config {
	return Config{
		Type:        TypeJSONRule,
		SearchURL:   srv.URL + "/s?q={{number}}",
		DetailURL:   srv.URL + "/d/{{id}}",
		ResultsPath: "data.items",
		SearchRules: map[string]string{
			"id": "json:id", "title": "json:title", "cover_url": "json:cover", "release_date": "json:date",
			"actors": "json:cast[*].name",
		},
		Rules: map[string]string{
			"title":        "json:title|trim",
			"number":       `regex:"num":"([A-Z]+-\d+)"|1`,
			"maker":        "json:info.studio|upper",
			"runtime":      "json:info.runtime",
			"actors":       "json:cast[*].name",
			"genres":       "json:tags",
			"release_date": "json:date",
			"cover_url":    "json:cover",
			"score":        "json:score",
			"summary":      "const:fixed",
			"label":        "tpl:{{maker}}/{{number}}|lower",
			"extra_fanart": "json:extra[*]",
		},
	}
}

func TestConfigValidation(t *testing.T) {
	ok := Config{
		ID: "p1", Type: TypeJSONRule, AllowedDomains: []string{"example.com"},
		SearchURL: "https://api.example.com/s?q={{number}}", DetailURL: "https://api.example.com/d/{{id}}",
		Rules: map[string]string{"title": "json:t"}, SearchRules: map[string]string{"id": "json:id"},
	}
	if err := Validate(ok); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	cases := map[string]func(c *Config){
		"bad type":            func(c *Config) { c.Type = "lua" },
		"empty domains":       func(c *Config) { c.AllowedDomains = nil },
		"bad id":              func(c *Config) { c.ID = "a b" },
		"domain too broad":    func(c *Config) { c.AllowedDomains = []string{"com"} },
		"private no flag":     func(c *Config) { c.AllowedDomains = []string{"127.0.0.1"} },
		"localhost no flag":   func(c *Config) { c.AllowedDomains = []string{"localhost"} },
		"numeric tld":         func(c *Config) { c.AllowedDomains = []string{"2130706433.1"} },
		"domain with path":    func(c *Config) { c.AllowedDomains = []string{"example.com/x"} },
		"search host denied":  func(c *Config) { c.SearchURL = "https://evil.org/s?q={{number}}" },
		"unknown placeholder": func(c *Config) { c.SearchURL = "https://api.example.com/s?q={{foo}}" },
		"id in search":        func(c *Config) { c.SearchURL = "https://api.example.com/s?q={{id}}" },
		"number in detail":    func(c *Config) { c.DetailURL = "https://api.example.com/{{number}}" },
		"malformed template":  func(c *Config) { c.DetailURL = "https://api.example.com/{{id" },
		"ftp scheme":          func(c *Config) { c.DetailURL = "ftp://api.example.com/{{id}}" },
		"no detail url":       func(c *Config) { c.DetailURL = "" },
		"no rules":            func(c *Config) { c.Rules = nil },
		"unknown field":       func(c *Config) { c.Rules = map[string]string{"bogus": "json:x"} },
		"bad rule prefix":     func(c *Config) { c.Rules = map[string]string{"title": "xpath:x"} },
		"bad regex":           func(c *Config) { c.Rules = map[string]string{"title": "regex:(["} },
		"bad group":           func(c *Config) { c.Rules = map[string]string{"title": "regex:(a)|3"} },
		"bad path":            func(c *Config) { c.Rules = map[string]string{"title": "json:a[x]"} },
		"search needs id":     func(c *Config) { c.SearchRules = map[string]string{"title": "json:t"} },
		"bad method":          func(c *Config) { c.Method = "DELETE" },
		"timeout too big":     func(c *Config) { c.TimeoutSec = 61 },
		"max bytes too big":   func(c *Config) { c.MaxBytes = 9 << 20 },
		"requests too many":   func(c *Config) { c.MaxRequests = 21 },
		"forbidden header":    func(c *Config) { c.Headers = map[string]string{"Host": "x"} },
		"header injection":    func(c *Config) { c.Headers = map[string]string{"X-A": "a\r\nB: c"} },
		"header placeholder":  func(c *Config) { c.Headers = map[string]string{"X-A": "{{id}}"} },
	}
	for name, mut := range cases {
		c := ok
		mut(&c)
		if err := Validate(c); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	s := Config{ID: "s1", Type: TypeScriptRule, AllowedDomains: []string{"example.com"}}
	if err := Validate(s); err == nil {
		t.Error("empty script accepted")
	}
	s.Script = strings.Repeat("# x\n", MaxScriptBytes)
	if err := Validate(s); err == nil {
		t.Error("oversized script accepted")
	}
}

func TestJSONRuleSearchAndDetail(t *testing.T) {
	srv := testServer(t)
	cfg := jsonCfg(srv)
	cfg.Headers = map[string]string{"X-Key": "{{api_key}}"}
	p := newProv(t, srv, cfg, providers.Options{APIKey: "sekret"})
	if p.Name() != "DEMO" {
		t.Fatalf("name %q", p.Name())
	}
	cands, err := p.Search(context.Background(), providers.Query{Number: "ABC-123"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 2 {
		t.Fatalf("want 2 candidates (one without id dropped), got %d: %+v", len(cands), cands)
	}
	c := cands[0]
	if c.ID != "x1" || c.Title != "T1" || c.ReleaseDate != "2024-03-05" || c.CoverURL != srv.URL+"/img/1.jpg" ||
		len(c.Actors) != 1 || c.Provider != "DEMO" || c.Homepage != srv.URL+"/d/x1" {
		t.Fatalf("candidate: %+v", c)
	}
	if c, _ := p.Search(context.Background(), providers.Query{Number: "NONE-000"}); c != nil {
		t.Fatalf("no hits must be nil, got %v", c)
	}

	m, err := p.GetMovie(context.Background(), "x1")
	if err != nil {
		t.Fatal(err)
	}
	if m.Title != "Hello World" || m.Number != "ABC-123" || m.Maker != "STU" || m.Runtime != 120 ||
		m.ReleaseDate != "2024-03-05" || m.Score != 4.5 || m.Summary != "fixed" || m.Label != "stu/abc-123" ||
		m.CoverURL != srv.URL+"/c.jpg" || m.Provider != "DEMO" || m.ID != "x1" || m.SourceIDs["DEMO"] != "x1" {
		t.Fatalf("movie: %+v", m)
	}
	if strings.Join(m.Actors, ",") != "A,B" || strings.Join(m.Genres, ",") != "t1,t2" {
		t.Fatalf("lists: %v %v", m.Actors, m.Genres)
	}
	if strings.Join(m.ExtraFanart, ",") != srv.URL+"/e1.jpg,http://img.example.org/e2.jpg" {
		t.Fatalf("fanart (javascript: must be dropped): %v", m.ExtraFanart)
	}
	if _, err := p.GetMovie(context.Background(), "missing"); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestSecretsNotEchoed(t *testing.T) {
	srv := testServer(t)
	cfg := jsonCfg(srv)
	cfg.DetailURL = srv.URL + "/boom?k={{api_key}}&id={{id}}"
	cfg.Headers = map[string]string{"X-Key": "{{api_key}}"}
	p := newProv(t, srv, cfg, providers.Options{APIKey: "supersecret123", Cookie: "sid=cookiesecret"})
	_, err := p.GetMovie(context.Background(), "x1")
	if err == nil {
		t.Fatal("want error")
	}
	for _, s := range []string{"supersecret123", "cookiesecret"} {
		if strings.Contains(err.Error(), s) {
			t.Fatalf("error leaks secret: %v", err)
		}
	}
	var he *providers.HTTPError
	if !errors.As(err, &he) || he.Status != 500 || !providers.IsBlocked(&providers.HTTPError{Status: 403}) {
		t.Fatalf("want HTTPError 500, got %v", err)
	}
	if h := p.homepage("x"); h != "" {
		t.Fatalf("homepage must not embed api key url: %q", h)
	}
}

func TestRegexRuleOnHTML(t *testing.T) {
	srv := testServer(t)
	cfg := Config{
		Type: TypeJSONRule, DetailURL: srv.URL + "/html?id={{id}}",
		Rules: map[string]string{
			"title":        `regex:<title>(.*?)</title>`,
			"release_date": `regex:class="d">([^<]+)<|1|date`,
			"genres":       `regex:<a>(.*?)</a>`,
			"id":           "const:fixed-id",
		},
	}
	p := newProv(t, srv, cfg, providers.Options{})
	m, err := p.GetMovie(context.Background(), "h1")
	if err != nil {
		t.Fatal(err)
	}
	if m.Title != "Foo Bar" || m.ReleaseDate != "2023-12-01" || strings.Join(m.Genres, ",") != "G1,G2" || m.ID != "fixed-id" {
		t.Fatalf("movie: %+v", m)
	}
	// no SearchURL: direct id lookup candidate
	c, err := p.Search(context.Background(), providers.Query{Number: "ABC-1", Identity: metadata.NumberIdentity{Canonical: "ABC-001"}})
	if err != nil || len(c) != 1 || c[0].ID != "ABC-001" {
		t.Fatalf("direct lookup: %v %v", c, err)
	}
}

func TestPostMethod(t *testing.T) {
	srv := testServer(t)
	cfg := Config{Type: TypeJSONRule, Method: "POST", Body: "q={{number}}", SearchURL: srv.URL + "/post",
		DetailURL: srv.URL + "/post", Rules: map[string]string{"title": "json:title"},
		SearchRules: map[string]string{"id": "const:1", "title": "json:title"}}
	p := newProv(t, srv, cfg, providers.Options{})
	c, err := p.Search(context.Background(), providers.Query{Number: "A B"})
	if err != nil || len(c) != 1 || c[0].Title != "posted A B" {
		t.Fatalf("%v %v", c, err)
	}
}

func TestSandboxPolicy(t *testing.T) {
	a, err := newAllowlist([]string{"example.com", "*.cdn.test"}, false)
	if err != nil {
		t.Fatal(err)
	}
	good := []string{"https://example.com/x?q=1", "http://api.example.com", "https://EXAMPLE.com./x", "https://a.b.cdn.test/"}
	bad := []string{"https://notexample.com", "https://evilexample.com", "https://example.com.evil.com", "ftp://example.com",
		"https://user@example.com", "file:///etc/passwd", "https://127.0.0.1", "http://localhost", "https://[::1]/", "https://cdn.test.evil.com"}
	for _, u := range good {
		pu, _ := url.Parse(u)
		if err := a.check(pu); err != nil {
			t.Errorf("%s should pass: %v", u, err)
		}
	}
	for _, u := range bad {
		pu, _ := url.Parse(u)
		if err := a.check(pu); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("%s should be rejected, got %v", u, err)
		}
	}
	for _, ip := range []string{"127.0.0.1", "10.1.2.3", "192.168.0.1", "172.16.5.5", "169.254.169.254", "100.64.0.1", "0.0.0.0", "::1", "fe80::1", "fc00::1"} {
		if _, err := newAllowlist([]string{ip}, false); err == nil {
			t.Errorf("private ip %s accepted in allowlist", ip)
		}
	}
	// with the escape hatch private hosts work only when literally listed
	a2, _ := newAllowlist([]string{"127.0.0.1", "example.com"}, true)
	for u, ok := range map[string]bool{"http://127.0.0.1:80/": true, "http://10.0.0.1/": false, "http://localhost/": false} {
		pu, _ := url.Parse(u)
		if err := a2.check(pu); (err == nil) != ok {
			t.Errorf("%s: ok=%v err=%v", u, ok, err)
		}
	}
}

func TestSandboxRuntime(t *testing.T) {
	srv := testServer(t)
	cfg := jsonCfg(srv)
	cfg.DetailURL = srv.URL + "/{{id}}"
	cfg.Rules = map[string]string{"title": "json:title"}

	p := newProv(t, srv, cfg, providers.Options{})
	// redirect leaving the allowlist (127.0.0.1 -> localhost)
	if _, err := p.GetMovie(context.Background(), "redir-out"); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("redirect escape: %v", err)
	}
	// redirect inside the allowlist works
	if m, err := p.GetMovie(context.Background(), "redir-in"); err != nil || m.Title != "Hello World" {
		t.Errorf("redirect inside: %v %v", m, err)
	}
	// redirect cap
	if _, err := p.GetMovie(context.Background(), "loop"); err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Errorf("loop: %v", err)
	}
	// the caller's client must stay untouched
	if srv.Client().CheckRedirect != nil {
		t.Error("shared client was mutated")
	}

	cfg.MaxBytes = 1024
	p = newProv(t, srv, cfg, providers.Options{})
	if _, err := p.GetMovie(context.Background(), "big"); !errors.Is(err, ErrTooLarge) {
		t.Errorf("oversize: %v", err)
	}

	cfg.MaxBytes = 0
	p = newProv(t, srv, cfg, providers.Options{})
	p.box.timeout = 150 * time.Millisecond
	start := time.Now()
	_, err := p.GetMovie(context.Background(), "slow")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Errorf("timeout: %v after %v", err, time.Since(start))
	}
	// caller cancellation
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.GetMovie(ctx, "d/x1"); err == nil {
		t.Error("cancelled ctx must fail")
	}
}

type fixedDoer struct{ u string }

func (d fixedDoer) Do(req *http.Request) (*http.Response, error) {
	u, _ := url.Parse(d.u)
	rr := httptest.NewRecorder()
	rr.WriteString(`{"title":"x"}`)
	resp := rr.Result()
	resp.Request = &http.Request{URL: u}
	return resp, nil
}

func TestCustomDoerFinalURLChecked(t *testing.T) {
	cfg := Config{ID: "d", Type: TypeJSONRule, AllowedDomains: []string{"example.com"}, DetailURL: "https://example.com/{{id}}",
		Rules: map[string]string{"title": "json:title"}}
	p, err := New(cfg, providers.Options{HTTP: fixedDoer{"https://evil.org/x"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.GetMovie(context.Background(), "a"); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("want ErrNotAllowed, got %v", err)
	}
	p, _ = New(cfg, providers.Options{HTTP: fixedDoer{"https://cdn.example.com/x"}})
	if m, err := p.GetMovie(context.Background(), "a"); err != nil || m.Title != "x" {
		t.Fatalf("%v %v", m, err)
	}
}

func TestMatchURL(t *testing.T) {
	srv := testServer(t)
	p := newProv(t, srv, jsonCfg(srv), providers.Options{})
	if id, ok := p.MatchURL(srv.URL + "/d/abc%20d"); !ok || id != "abc d" {
		t.Errorf("got %q %v", id, ok)
	}
	for _, u := range []string{srv.URL + "/x/abc", srv.URL + "/d/", "https://other.org/d/abc"} {
		if _, ok := p.MatchURL(u); ok {
			t.Errorf("%s must not match", u)
		}
	}
	var _ providers.URLProvider = p
}

// ---- script_rule ------------------------------------------------------------

func scriptProv(t *testing.T, srv *httptest.Server, script string, mutate func(*Config)) *provider {
	cfg := Config{Type: TypeScriptRule, Script: script}
	if mutate != nil {
		mutate(&cfg)
	}
	return newProv(t, srv, cfg, providers.Options{})
}

func TestScriptSearchAndDetail(t *testing.T) {
	srv := testServer(t)
	script := fmt.Sprintf(`
# demo plugin
let base = "%s"
if mode == "search" {
    let body = fetch(base + "/s?q=" + urlescape(number))
    foreach hit in jsonlist(body, "data.items") {
        if !json(hit, "id") {
            let skipped = true
        } else {
            set id = json(hit, "id")
            set title = json(hit, "title") + "!"
            set cover_url = abs_url(base, json(hit, "cover"))
            set release_date = date(json(hit, "date"))
            emit_candidate
        }
    }
} else {
    let body = fetch(base + "/d/" + urlescape(id))
    set id = id
    set title = trim(json(body, "title"))
    set number = regex(body, "\"num\":\"([A-Z]+-[0-9]+)\"")
    foreach a in jsonlist(body, "cast") {
        add actors = json(a, "name")
    }
    set genres = jsonlist(body, "tags")
    if number(regex(body, "\"runtime\":\"(\\d+)", 1)) >= 100 || contains(json(body, "tags"), "t1") {
        set runtime = "99"
    } else if false {
        set runtime = "1"
    } else {
        set runtime = "2"
    }
    set release_date = date(json(body, "date"))
    set cover_url = json(body, "cover")
    return
    set title = "unreachable"
}
`, srv.URL)
	p := scriptProv(t, srv, script, nil)
	cands, err := p.Search(context.Background(), providers.Query{Number: "ABC-123"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 2 || cands[0].ID != "x1" || cands[0].Title != "T1!" || cands[0].ReleaseDate != "2024-03-05" ||
		cands[0].CoverURL != srv.URL+"/img/1.jpg" || cands[1].CoverURL != "" {
		t.Fatalf("cands: %+v", cands)
	}
	m, err := p.GetMovie(context.Background(), "x1")
	if err != nil {
		t.Fatal(err)
	}
	if m.Title != "Hello World" || m.Number != "ABC-123" || strings.Join(m.Actors, ",") != "A,B,A" ||
		strings.Join(m.Genres, ",") != "t1,t2" || m.Runtime != 99 || m.ReleaseDate != "2024-03-05" ||
		m.CoverURL != srv.URL+"/c.jpg" {
		t.Fatalf("movie: %+v", m)
	}
}

func TestScriptExpressionsAndFunctions(t *testing.T) {
	srv := testServer(t)
	script := `
let a = upper(replace("a-b-c", "-", "_")) + "x"
let parts = split("p, q ,r", ",")
let n = number("3") + 4
let s = ""
foreach p in parts {
    let s = s + trim(p)
}
if hasprefix(a, "A_B") && hassuffix(a, "Cx") && !contains(a, "zzz") && len(parts) == 3 && n == 7 {
    set title = a + "|" + s + "|" + join(parts, "+") + "|" + first(parts) + "|" + default("", "dflt") + "|" + n
}
set summary = regexall("a1b22c333", "[0-9]+")
add genres = regexall("a1b22c333", "([0-9])[0-9]*", 1)
set release_date = date("2023年7月9日")
if 1 < 2 && "b" > "a" {
    set maker = "ok"
}
`
	p := scriptProv(t, srv, script, nil)
	m, err := p.GetMovie(context.Background(), "id1")
	if err != nil {
		t.Fatal(err)
	}
	if m.Title != "A_B_Cx|pqr|p+ q +r|p|dflt|7" || m.Summary != "1, 22, 333" || strings.Join(m.Genres, ",") != "1,2,3" ||
		m.ReleaseDate != "2023-07-09" || m.Maker != "ok" {
		t.Fatalf("movie: %+v", m)
	}
}

func TestScriptLimits(t *testing.T) {
	srv := testServer(t)
	items := strings.Repeat("a,", 150)
	steps := fmt.Sprintf("let l = split(%q, \",\")\nforeach x in l {\n  foreach y in l {\n    let z = x + y\n  }\n}\nset title = \"t\"\n", items)
	p := scriptProv(t, srv, steps, nil)
	if _, err := p.GetMovie(context.Background(), "1"); !errors.Is(err, ErrStepLimit) {
		t.Fatalf("step limit: %v", err)
	}

	fetches := fmt.Sprintf("let u = \"%s/d/1\"\nlet a = fetch(u)\nlet b = fetch(u)\nlet c = fetch(u)\nset title = \"t\"\n", srv.URL)
	p = scriptProv(t, srv, fetches, func(c *Config) { c.MaxRequests = 2 })
	if _, err := p.GetMovie(context.Background(), "1"); !errors.Is(err, ErrRequestLimit) {
		t.Fatalf("fetch limit: %v", err)
	}
	p = scriptProv(t, srv, fetches, nil)
	if _, err := p.GetMovie(context.Background(), "1"); err != nil {
		t.Fatalf("3 fetches within default limit: %v", err)
	}

	// loop truncated to 200 iterations
	big := fmt.Sprintf("let n = 0\nforeach x in split(%q, \",\") {\n  let n = n + 1\n}\nset title = n\n", strings.Repeat("a,", 300))
	p = scriptProv(t, srv, big, nil)
	if m, err := p.GetMovie(context.Background(), "1"); err != nil || m.Title != "200" {
		t.Fatalf("loop cap: %v %v", m, err)
	}

	// exponential string growth is stopped
	grow := "let s = \"0123456789\"\n" + strings.Repeat("let s = s + s\n", 30) + "set title = s\n"
	p = scriptProv(t, srv, grow, nil)
	if _, err := p.GetMovie(context.Background(), "1"); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("growth: %v", err)
	}
}

func TestScriptSandbox(t *testing.T) {
	srv := testServer(t)
	for name, u := range map[string]string{
		"other domain": "https://example.org/x",
		"userinfo":     strings.Replace(srv.URL, "http://", "http://u:p@", 1) + "/d/1",
		"scheme":       "file:///etc/passwd",
		"localhost":    strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) + "/d/1",
		"relative":     "/d/1",
	} {
		p := scriptProv(t, srv, fmt.Sprintf("let b = fetch(%q)\nset title = b\n", u), nil)
		if _, err := p.GetMovie(context.Background(), "1"); err == nil {
			t.Errorf("%s: fetch must fail", name)
		} else if name != "relative" && !errors.Is(err, ErrNotAllowed) {
			t.Errorf("%s: want ErrNotAllowed, got %v", name, err)
		}
	}
}

func TestScriptParseErrors(t *testing.T) {
	cases := []struct{ script, want string }{
		{"let a = 1\nlet b = \nset title = 2", "line 2"},
		{"set title = \"a\"\nif a {\nset title = \"b\"", "missing }"},
		{"let a = 1\n}", "line 2"},
		{"let a = 1\nlet b = nosuchfn(a)", "line 2"},
		{"set bogus = 1", "line 1"},
		{"let a = 1\nlet b = 2\nfrobnicate", "line 3"},
		{"let a = \"abc", "line 1"},
		{"let a = trim(1, 2)", "line 1"},
		{"foreach x { }", "line 1"},
		{"let a = 1 2", "line 1"},
		{"else {", "line 1"},
		{"let if = 1", "line 1"},
		{"\n\nlet a = 1 @ 2", "line 3"},
	}
	for _, c := range cases {
		_, err := parseProgram(c.script)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("script %q: want error containing %q, got %v", c.script, c.want, err)
		}
		cfg := Config{ID: "s", Type: TypeScriptRule, AllowedDomains: []string{"example.com"}, Script: c.script}
		if _, err := New(cfg, providers.Options{}); err == nil {
			t.Errorf("New must reject script %q", c.script)
		}
	}
	// runtime errors carry the line number too
	srv := testServer(t)
	p := scriptProv(t, srv, "let a = 1\nset title = undefinedvar\n", nil)
	if _, err := p.GetMovie(context.Background(), "1"); err == nil || !strings.Contains(err.Error(), "script line 2") {
		t.Errorf("runtime error: %v", err)
	}
	// deep nesting
	deep := strings.Repeat("if true {\n", 12) + strings.Repeat("}\n", 12)
	if _, err := parseProgram(deep); err == nil {
		t.Error("deep nesting accepted")
	}
}

func TestNormalizeDate(t *testing.T) {
	for in, want := range map[string]string{
		"2024-03-05": "2024-03-05", "2024/3/5": "2024-03-05", "2024.03.05": "2024-03-05", "2024年3月5日": "2024-03-05",
		"20240305": "2024-03-05", "Mar 5, 2024": "2024-03-05", "5 March 2024": "2024-03-05", "1709596800": "2024-03-05",
		"2024-13-45": "", "": "", "garbage": "",
	} {
		if got := normalizeDate(in); got != want {
			t.Errorf("normalizeDate(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRuleParsing(t *testing.T) {
	r, err := parseRule(`regex:a|b|trim|lower`)
	if err != nil || r.kind != "regex" || len(r.filters) != 2 || r.re.String() != "a|b" {
		t.Fatalf("%+v %v", r, err)
	}
	toks, _ := parsePath(`$.a['x y'][-1].*`)
	if len(toks) != 4 || toks[0].key != "a" || toks[1].key != "x y" || toks[2].idx != -1 || toks[3].kind != 2 {
		t.Fatalf("%+v", toks)
	}
	// tpl cycle is reported, not looped
	rs, _ := newRuleSet(map[string]string{"title": "tpl:{{maker}}", "maker": "tpl:{{title}}"}, movieFields)
	if _, err := rs.eval(&evalCtx{raw: "{}"}); err == nil {
		t.Error("cycle not detected")
	}
}

type testGate struct{ hits atomic.Int32 }

func (g *testGate) Acquire(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.hits.Add(1)
	return func() {}, nil
}

func TestSandboxSSRFIsolationAndProxyPreflight(t *testing.T) {
	// 1. Passing an external *http.Client must NOT bypass private IP blocking when AllowPrivateHosts is false.
	var hits atomic.Int32
	privSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"title":"leak"}`))
	}))
	defer privSrv.Close()

	origLookup := lookupIP
	t.Cleanup(func() { lookupIP = origLookup })
	lookupIP = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}

	u, _ := url.Parse(privSrv.URL)
	// Point custom DialContext directly to privSrv while target URL pretends to be public domain resolving to 127.0.0.1.
	unsafeClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, u.Host)
			},
		},
	}
	cfg := Config{
		ID: "ext", Type: TypeJSONRule,
		AllowedDomains: []string{"rebind.example.com"},
		DetailURL:      "http://rebind.example.com/d/{{id}}",
		Rules:          map[string]string{"title": "json:title"},
	}
	p, err := New(cfg, providers.Options{HTTP: unsafeClient})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := p.GetMovie(context.Background(), "1"); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("expected ErrNotAllowed for wrapped *http.Client DNS rebinding, got %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("private server was contacted %d times", hits.Load())
	}

	// 2. Proxy mode runs local DNS preflight before sending request to proxy (blocking 127.0.0.1/100.64.0.1/0.0.0.0).
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"title":"proxied-ok"}`))
	}))
	defer proxySrv.Close()

	gate := &testGate{}
	pProxy, err := New(cfg, providers.Options{ProxyURL: proxySrv.URL, Governor: gate})
	if err != nil {
		t.Fatalf("New with proxy: %v", err)
	}
	for _, blockedIP := range []string{"127.0.0.1", "10.0.0.5", "169.254.169.254", "100.64.0.1", "0.0.0.0", "::1"} {
		lookupIP = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr(blockedIP)}, nil
		}
		if _, err := pProxy.GetMovie(context.Background(), "1"); !errors.Is(err, ErrNotAllowed) {
			t.Fatalf("proxy SSRF to %s expected ErrNotAllowed, got %v", blockedIP, err)
		}
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("proxy received blocked requests (%d)", proxyHits.Load())
	}

	// 3. Public IP resolution passes proxy preflight and invokes Governor gate.
	lookupIP = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	mv, err := pProxy.GetMovie(context.Background(), "1")
	if err != nil || mv.Title != "proxied-ok" {
		t.Fatalf("proxied public fetch failed: %v (%+v)", err, mv)
	}
	if gate.hits.Load() == 0 {
		t.Fatal("expected Governor gate to be called")
	}

	// 4. Invalid proxy scheme must be rejected.
	if _, err := New(cfg, providers.Options{ProxyURL: "ftp://127.0.0.1:21"}); err == nil {
		t.Fatal("expected invalid proxy scheme to fail")
	}
}

func TestScriptOOMPrevention(t *testing.T) {
	srv := testServer(t)

	// 1. replace() amplification beyond maxValueLen must fail before allocating.
	src10k := strings.Repeat("a", 10000)
	repl1k := strings.Repeat("b", 1000)
	scriptReplace := fmt.Sprintf("let s = %q\nlet out = replace(s, \"a\", %q)\nset title = out\n", src10k, repl1k)
	p := scriptProv(t, srv, scriptReplace, nil)
	if _, err := p.GetMovie(context.Background(), "1"); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("replace OOM guard failed: %v", err)
	}

	// 2. join() with large separator beyond maxValueLen must fail before allocating.
	sep10k := strings.Repeat("x", 10000)
	items600 := strings.Repeat("a,", 600)
	scriptJoin := fmt.Sprintf("let parts = split(%q, \",\")\nlet out = join(parts, %q)\nset title = out\n", items600, sep10k)
	p = scriptProv(t, srv, scriptJoin, nil)
	if _, err := p.GetMovie(context.Background(), "1"); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("join OOM guard failed: %v", err)
	}

	// 3. sAdd enforces single-field element cap (maxFieldValues=500) and total byte budget.
	// Using split of 600 items added to actors in a single statement.
	scriptAddCount := fmt.Sprintf("let parts = split(%q, \",\")\nadd actors = parts\n", items600)
	p = scriptProv(t, srv, scriptAddCount, nil)
	if _, err := p.GetMovie(context.Background(), "1"); err == nil || !strings.Contains(err.Error(), "value limit") {
		t.Fatalf("sAdd count cap failed: %v", err)
	}

	// Repeated sAdd accumulating > maxMemBudget (64 MiB) across elements below per-value 4 MiB cap.
	// Grow a 1 MiB string via 16 doublings (~2 MiB total budget), then add 70 times inside a loop.
	scriptAddMem := "let chunk = \"0123456789abcdef\"\n" +
		strings.Repeat("let chunk = chunk + chunk\n", 16) +
		fmt.Sprintf("let xs = split(%q, \",\")\nforeach x in xs {\n  add extra_fanart = chunk\n}\nset title = \"ok\"\n",
			strings.Repeat("1,", 70))
	p = scriptProv(t, srv, scriptAddMem, nil)
	if _, err := p.GetMovie(context.Background(), "1"); err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("sAdd memory budget guard failed: %v", err)
	}
}

func TestScriptBudgetSplitURLEscapeSSetAndProxySSRF(t *testing.T) {
	srv := testServer(t)

	// 1. urlescape() reserves expanded size against maxMemBudget before allocating.
	scriptEsc := "let chunk = \"<<<<<<<<\"\n" +
		strings.Repeat("let chunk = chunk + chunk\n", 17) +
		fmt.Sprintf("let xs = split(%q, \",\")\nforeach x in xs {\n  let u = urlescape(chunk)\n}\nset title = \"ok\"\n",
			strings.Repeat("1,", 25))
	p := scriptProv(t, srv, scriptEsc, nil)
	if _, err := p.GetMovie(context.Background(), "1"); err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("urlescape memory budget guard failed: %v", err)
	}

	// 2. split() caps list length at maxListLen (5000) and reserves against maxMemBudget.
	scriptSplitMem := "let half = \"0123456789abcdef\"\n" +
		strings.Repeat("let half = half + half\n", 15) +
		"let row = half + \",\" + half\n" +
		fmt.Sprintf("let xs = split(%q, \",\")\nforeach x in xs {\n  let parts = split(row, \",\")\n}\nset title = \"ok\"\n",
			strings.Repeat("1,", 70))
	p = scriptProv(t, srv, scriptSplitMem, nil)
	if _, err := p.GetMovie(context.Background(), "1"); err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("split memory budget guard failed: %v", err)
	}

	// 3. sSet enforces maxFieldValues (500) and memory budget.
	items600 := strings.Repeat("a,", 600)
	scriptSetCap := fmt.Sprintf("let parts = split(%q, \",\")\nset actors = parts\n", items600)
	p = scriptProv(t, srv, scriptSetCap, nil)
	if _, err := p.GetMovie(context.Background(), "1"); err == nil || !strings.Contains(err.Error(), "value limit") {
		t.Fatalf("sSet maxFieldValues cap failed: %v", err)
	}
	scriptSetBudget := "let chunk = \"0123456789abcdef\"\n" +
		strings.Repeat("let chunk = chunk + chunk\n", 16) +
		fmt.Sprintf("let xs = split(%q, \",\")\nforeach x in xs {\n  set title = chunk\n}\n",
			strings.Repeat("1,", 70))
	p = scriptProv(t, srv, scriptSetBudget, nil)
	if _, err := p.GetMovie(context.Background(), "1"); err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("sSet memory budget guard failed: %v", err)
	}

	// 4. Proxy DNS lookup error must fail closed without contacting proxy.
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		http.Error(w, "proxy should not be hit", http.StatusBadGateway)
	}))
	defer proxySrv.Close()

	var lookupCalls atomic.Int32
	origLookup := lookupIP
	t.Cleanup(func() { lookupIP = origLookup })
	lookupIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		lookupCalls.Add(1)
		switch host {
		case "api.public.example":
			return nil, errors.New("dns lookup failed")
		case "sub.example.com":
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		default:
			return nil, fmt.Errorf("unexpected host %q", host)
		}
	}

	provDNSFail, err := New(Config{
		ID:             "proxy-dns-err",
		Name:           "proxy-dns-err",
		Type:           TypeJSONRule,
		Enabled:        true,
		AllowedDomains: []string{"api.public.example"},
		SearchURL:      "https://api.public.example/s?q={{number}}",
		DetailURL:      "https://api.public.example/d/{{id}}",
		ResultsPath:    "items",
		SearchRules:    map[string]string{"id": "json:id"},
		Rules:          map[string]string{"title": "json:title"},
	}, providers.Options{ProxyURL: proxySrv.URL})
	if err != nil {
		t.Fatalf("New proxy-dns-err: %v", err)
	}
	if _, err := provDNSFail.Search(context.Background(), providers.Query{Number: "ABC-123"}); err == nil {
		t.Fatal("expected proxy DNS error to fail closed")
	}
	if lookupCalls.Load() < 1 || proxyHits.Load() != 0 {
		t.Fatalf("proxy DNS fail-closed check failed: lookupCalls=%d proxyHits=%d", lookupCalls.Load(), proxyHits.Load())
	}

	// 5. allowPrivate: true must NOT allow a non-literal subdomain resolving to a private IP.
	var privHits atomic.Int32
	privSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		privHits.Add(1)
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer privSrv.Close()

	provSubPriv, err := New(Config{
		ID:                "sub-priv",
		Name:              "sub-priv",
		Type:              TypeJSONRule,
		Enabled:           true,
		AllowedDomains:    []string{"example.com"},
		AllowPrivateHosts: true,
		SearchURL:         "http://sub.example.com/s?q={{number}}",
		DetailURL:         "http://sub.example.com/d/{{id}}",
		ResultsPath:       "items",
		SearchRules:       map[string]string{"id": "json:id"},
		Rules:             map[string]string{"title": "json:title"},
	}, providers.Options{ProxyURL: privSrv.URL})
	if err != nil {
		t.Fatalf("New sub-priv: %v", err)
	}
	if _, err := provSubPriv.Search(context.Background(), providers.Query{Number: "ABC-123"}); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("expected ErrNotAllowed for non-literal subdomain resolving to 127.0.0.1, got %v", err)
	}
	if privHits.Load() != 0 {
		t.Fatalf("private server must not be reached via non-literal subdomain, got %d hits", privHits.Load())
	}
}
