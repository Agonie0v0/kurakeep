package subtitle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNumberVariants(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"SSIS-001", []string{"SSIS-001", "SSIS001"}},
		{"ssis-001-C", []string{"SSIS-001", "SSIS001"}},
		{"SSIS-001-UC", []string{"SSIS-001", "SSIS001"}},
		{"FC2-PPV-1234567", []string{"FC2-PPV-1234567", "FC2-1234567", "1234567"}},
		{"FC2-1234567", []string{"FC2-PPV-1234567", "FC2-1234567", "1234567"}},
		{"012345-678", []string{"012345-678", "012345_678"}},
		{"012345_678", []string{"012345-678", "012345_678"}},
		{"200GANA-1234", []string{"GANA-1234", "GANA1234", "200GANA-1234"}},
		{"Spirited Away", []string{"Spirited Away"}},
		{"   ", nil},
	}
	for _, tc := range cases {
		got := NumberVariants(tc.in)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("NumberVariants(%q)=%v, want %v", tc.in, got, tc.want)
		}
	}
	if got := (Query{Number: "SSIS-001"}).NumberVariants(); !reflect.DeepEqual(got, []string{"SSIS-001", "SSIS001"}) {
		t.Errorf("Query.NumberVariants=%v", got)
	}
	if got := (Query{Title: "012345_678"}).NumberVariants(); !reflect.DeepEqual(got, []string{"012345-678", "012345_678"}) {
		t.Errorf("Query.NumberVariants(Title)=%v", got)
	}
}

func TestRegistryProvidersFilter(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&fakeProvider{name: "alpha", res: []Result{{ID: "1", Score: 80}}})
	reg.Register(&fakeProvider{name: "Beta", res: []Result{{ID: "2", Score: 90}}})
	reg.Register(&fakeProvider{name: "gamma", res: []Result{{ID: "3", Score: 70}}})

	// 大小写不敏感筛选
	res, errs := reg.SearchAll(context.Background(), Query{Number: "SSIS-001", Providers: []string{"ALPHA", "beta"}})
	if len(errs) != 0 || len(res) != 2 {
		t.Fatalf("filtered res=%+v errs=%v", res, errs)
	}
	for _, r := range res {
		if r.Provider == "gamma" {
			t.Errorf("gamma should be excluded: %+v", res)
		}
	}
	// 空列表全搜
	resAll, _ := reg.SearchAll(context.Background(), Query{Number: "SSIS-001"})
	if len(resAll) != 3 {
		t.Errorf("empty Providers should search all, got %d", len(resAll))
	}
}

func TestSubtitleCatUpgraded(t *testing.T) {
	var (
		searchQueries []string
		translated    atomic.Bool
		gotBrowserUA  atomic.Bool
		gotAcceptLang atomic.Bool
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/index.php", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("User-Agent"), "Mozilla/5.0") {
			gotBrowserUA.Store(true)
		}
		if r.Header.Get("Accept-Language") != "" {
			gotAcceptLang.Store(true)
		}
		q := r.URL.Query().Get("search")
		searchQueries = append(searchQueries, q)
		if q == "SSIS-001" {
			// 首轮无结果，触发变体 SSIS001 回退
			io.WriteString(w, `<html><body><table></table></body></html>`)
			return
		}
		if q == "SSIS001" {
			io.WriteString(w, `<html><body><a href="/subs/42/SSIS-001.html">SSIS-001 Demo</a> 88 downloads</body></html>`)
			return
		}
		http.Error(w, "unexpected query "+q, 400)
	})
	mux.HandleFunc("/subs/42/SSIS-001.html", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<html><head><title>SSIS-001</title></head><body>
		<p>Translated from Japanese</p>
		<a id="download_ja" href="/subs/42/SSIS-001-ja.ass">Download ASS</a>
		<a id="download_en" href="/subs/42/SSIS-001-en.vtt">Download VTT</a>
		<button onclick="translate_from_server('zh-CN', '/subs/42/SSIS-001-ja.srt', 'download_zh-CN')">Translate</button>
		<button onclick="translate_from_server('zh-TW', '/subs/42/SSIS-001-ja.srt', 'download_zh-TW')">Translate</button>
		</body></html>`)
	})
	mux.HandleFunc("/subs/42/SSIS-001-zh-CN.srt", func(w http.ResponseWriter, r *http.Request) {
		if !translated.Load() {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, sampleSRT)
	})
	mux.HandleFunc("/translate_from_server.php", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method", 405)
			return
		}
		_ = r.ParseForm()
		if r.FormValue("lang") != "zh-CN" || r.FormValue("url") != "/subs/42/SSIS-001-ja.srt" {
			http.Error(w, "bad form "+r.Form.Encode(), 400)
			return
		}
		translated.Store(true)
		io.WriteString(w, `{"url":"/subs/42/SSIS-001-zh-CN.srt"}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	p := NewSubtitleCatProvider(srv.URL)
	res, err := p.Search(context.Background(), Query{Number: "SSIS-001"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if !gotBrowserUA.Load() || !gotAcceptLang.Load() {
		t.Errorf("expected browser UA & Accept-Language headers")
	}
	if !reflect.DeepEqual(searchQueries, []string{"SSIS-001", "SSIS001"}) {
		t.Errorf("variant fallback queries=%v", searchQueries)
	}
	var gotAss, gotVtt, gotTransZh Result
	for _, r := range res {
		switch {
		case r.Format == "ass" && r.Lang == "ja":
			gotAss = r
		case r.Format == "vtt" && r.Lang == "en":
			gotVtt = r
		case r.IsTranslated && r.Lang == "zh-Hans":
			gotTransZh = r
		}
	}
	if gotAss.ID == "" || gotVtt.ID == "" {
		t.Fatalf("expected .ass and .vtt results, got %+v", res)
	}
	if gotTransZh.ID == "" || !gotTransZh.IsTranslated || gotTransZh.SourceLang != "ja" || gotTransZh.Format != "srt" {
		t.Fatalf("bad translated result: %+v", gotTransZh)
	}

	// 下载按需翻译项：先 404 -> POST /translate_from_server.php -> 再 GET 成功
	data, name, err := p.Download(context.Background(), gotTransZh)
	if err != nil || string(data) != sampleSRT || name != "SSIS-001-zh-CN.srt" {
		t.Fatalf("on-demand download failed: err=%v name=%q data=%q", err, name, string(data))
	}
}

func TestAssrtProvider(t *testing.T) {
	zipData := buildTestZip(t, map[string][]byte{
		"SSIS-001.chs.srt": []byte(sampleSRT),
	})
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/sub/search", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != "SECRET" {
			http.Error(w, "unauthorized", 401)
			return
		}
		if r.URL.Query().Get("q") == "SSIS-001" {
			fmt.Fprint(w, `{"status":0,"sub":{"subs":[
				{"id":101,"native_name":"SSIS-001 简体中字","videoname":"SSIS-001","subtype":"SRT","down_count":250,"lang":{"desc":"简","langlist":{"langchs":true}}},
				{"id":102,"native_name":"XYZ-999 其他作品","videoname":"XYZ-999","subtype":"SRT","down_count":999},
				{"id":103,"native_name":"SSIS-001 打包","videoname":"SSIS-001","subtype":"ASS","down_count":80,"lang":{"desc":"繁"}}
			]}}`)
			return
		}
		fmt.Fprint(w, `{"status":0,"sub":{"subs":[]}}`)
	})
	mux.HandleFunc("/v1/sub/detail", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("id") {
		case "101":
			fmt.Fprintf(w, `{"status":0,"sub":{"subs":[{"id":101,"native_name":"SSIS-001 简体中字","filename":"SSIS-001.zip","url":"%s/files/101.zip","down_count":250,"lang":{"langlist":{"langchs":true}},"filelist":[{"f":"SSIS-001.chs.srt","url":"%s/files/101.srt"}]}]}}`, srv.URL, srv.URL)
		case "103":
			fmt.Fprintf(w, `{"status":0,"sub":{"subs":[{"id":103,"native_name":"SSIS-001 打包","filename":"SSIS-001-pack.zip","url":"%s/files/103.zip","down_count":80,"lang":{"desc":"繁体"}}]}}`, srv.URL)
		case "102":
			t.Error("must not fetch unrelated detail 102")
		}
	})
	mux.HandleFunc("/files/101.srt", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, sampleSRT) })
	mux.HandleFunc("/files/103.zip", func(w http.ResponseWriter, r *http.Request) { w.Write(zipData) })
	srv = httptest.NewServer(mux)
	defer srv.Close()

	// 无 token 报错
	if _, err := NewAssrtProvider("", srv.URL+"/v1").Search(context.Background(), Query{Number: "SSIS-001"}); err == nil || !strings.Contains(err.Error(), "token not configured") {
		t.Fatalf("want token error, got %v", err)
	}

	p := NewAssrtProvider("SECRET", srv.URL+"/v1")
	res, err := p.Search(context.Background(), Query{Number: "SSIS-001"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(res) != 2 {
		t.Fatalf("want 2 results, got %+v", res)
	}

	// 通过 Registry.Fetch 验证 zip 自动解压
	reg := NewRegistry()
	reg.Register(p)
	var zipRes Result
	for _, r := range res {
		if r.Format == "zip" {
			zipRes = r
		}
	}
	if zipRes.ID == "" {
		t.Fatalf("expected zip result in %+v", res)
	}
	data, name, err := reg.Fetch(context.Background(), "assrt", zipRes)
	if err != nil || string(data) != sampleSRT || name != "SSIS-001.chs.srt" {
		t.Fatalf("Registry.Fetch assrt zip: err=%v name=%q", err, name)
	}
}

func TestSubHDProvider(t *testing.T) {
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/search/SSIS-001", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<html><body>
			<a href="/a/111">SSIS-001 简繁字幕</a>
			<a href="/a/222">SSIS-001 直链版</a>
			<a href="/a/999">XYZ-999 其他</a>
		</body></html>`)
	})
	mux.HandleFunc("/search/CAPTCHA-001", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<html><body><div class="cf-turnstile">请输入验证码继续</div></body></html>`)
	})
	mux.HandleFunc("/a/111", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<html><body><h1>SSIS-001 简体中文 SRT</h1><p>下载次数: 345</p>
			<button id="down" data-sid="111" data-dtoken="tok9">下载</button>
			<script>$.post('/ajax/down_ajax', {sub_id: '111'});</script>
		</body></html>`)
	})
	mux.HandleFunc("/a/222", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<html><body><h1>SSIS-001 繁体版</h1><a href="/down/SSIS-001.cht.srt">直接下载</a></body></html>`)
	})
	mux.HandleFunc("/a/999", func(w http.ResponseWriter, r *http.Request) {
		t.Error("must not fetch unrelated detail /a/999")
	})
	mux.HandleFunc("/ajax/down_ajax", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch r.FormValue("sub_id") {
		case "111":
			if r.FormValue("dtoken") != "tok9" {
				http.Error(w, "missing dtoken", 400)
				return
			}
			fmt.Fprintf(w, `{"success":true,"url":"%s/files/111.srt"}`, srv.URL)
		case "blocked":
			fmt.Fprint(w, `{"success":false,"pass":false,"msg":"需要验证码验证"}`)
		default:
			http.Error(w, "bad", 400)
		}
	})
	mux.HandleFunc("/files/111.srt", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, sampleSRT) })
	mux.HandleFunc("/down/SSIS-001.cht.srt", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, sampleSRT) })
	srv = httptest.NewServer(mux)
	defer srv.Close()

	p := NewSubHDProvider(srv.URL)
	res, err := p.Search(context.Background(), Query{Number: "SSIS-001"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(res) != 2 {
		t.Fatalf("want 2 results, got %+v", res)
	}
	for _, r := range res {
		data, _, derr := p.Download(context.Background(), r)
		if derr != nil || string(data) != sampleSRT {
			t.Errorf("Download %s failed: %v", r.ID, derr)
		}
	}

	// 反爬/验证码页直接返回 ErrChallengeRequired
	if _, err := p.Search(context.Background(), Query{Number: "CAPTCHA-001"}); !errors.Is(err, ErrChallengeRequired) {
		t.Errorf("want ErrChallengeRequired on search captcha, got %v", err)
	}
	// ajax 返回验证码要求时直接报错
	if _, _, err := p.Download(context.Background(), Result{
		ID:          "blocked",
		DownloadURL: srv.URL + "/ajax/down_ajax?sub_id=blocked",
	}); !errors.Is(err, ErrChallengeRequired) {
		t.Errorf("want ErrChallengeRequired on ajax captcha, got %v", err)
	}
}

func TestZimukuProvider(t *testing.T) {
	zipData := buildTestZip(t, map[string][]byte{"SSIS-001.chs.ass": []byte(sampleASS)})
	var gotReferer atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "SSIS-001" {
			http.Error(w, "bad", 400)
			return
		}
		io.WriteString(w, `<html><body>
			<a href="/detail/5001.html">SSIS-001 简日双语特效字幕</a>
			<a href="/detail/9999.html">ABC-999 其他</a>
		</body></html>`)
	})
	mux.HandleFunc("/detail/5001.html", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<html><body>
			<h1>SSIS-001 简日双语 ASS</h1>
			<img alt="简体中文" src="/img/cn.png"/>
			<span>下载次数: 1.5万</span>
			<a id="down1" href="/dld/5001.html">下载字幕</a>
		</body></html>`)
	})
	mux.HandleFunc("/detail/9999.html", func(w http.ResponseWriter, r *http.Request) {
		t.Error("must not fetch unrelated detail 9999")
	})
	mux.HandleFunc("/dld/5001.html", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<html><body>
			<a href="/download/5001-bad">电信线路1</a>
			<a href="/download/5001-good">联通高速下载</a>
		</body></html>`)
	})
	mux.HandleFunc("/download/5001-bad", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "mirror busy", 503)
	})
	mux.HandleFunc("/download/5001-good", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Referer"), "/dld/5001.html") {
			gotReferer.Store(true)
		}
		w.Header().Set("Content-Disposition", `attachment; filename="SSIS-001.zip"`)
		w.Write(zipData)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	p := NewZimukuProvider(srv.URL)
	res, err := p.Search(context.Background(), Query{Number: "SSIS-001"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(res) != 1 || res[0].Downloads != 15000 || res[0].Lang != "zh-Hans+ja" || res[0].Format != "ass" {
		t.Fatalf("unexpected zimuku result: %+v", res)
	}

	reg := NewRegistry()
	reg.Register(p)
	data, name, err := reg.Fetch(context.Background(), "zimuku", res[0])
	if err != nil {
		t.Fatalf("Fetch zimuku: %v", err)
	}
	if !gotReferer.Load() {
		t.Error("expected Referer header pointing to /dld/5001.html")
	}
	if name != "SSIS-001.chs.ass" || string(data) != sampleASS {
		t.Errorf("got name=%q data=%q", name, string(data))
	}
}

func TestGitHubRepoProvider(t *testing.T) {
	var treeHits atomic.Int32
	apiMux := http.NewServeMux()
	apiMux.HandleFunc("/repos/suborg/jav-zh-subs", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"default_branch":"main"}`)
	})
	apiMux.HandleFunc("/repos/suborg/jav-zh-subs/git/trees/main", func(w http.ResponseWriter, r *http.Request) {
		treeHits.Add(1)
		fmt.Fprint(w, `{"truncated":false,"tree":[
			{"path":"SSIS/SSIS-001/chs.srt","type":"blob","size":100},
			{"path":"FC2/FC2-PPV-1234567.ass","type":"blob","size":200},
			{"path":"README.md","type":"blob","size":50}
		]}`)
	})
	// 截断仓库：触发 Code Search 降级
	apiMux.HandleFunc("/repos/bigorg/huge-subs/git/trees/main", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"truncated":true,"tree":[]}`)
	})
	apiMux.HandleFunc("/search/code", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer PAT123" {
			http.Error(w, "no token", 401)
			return
		}
		if !strings.Contains(r.URL.Query().Get("q"), "ABP-123") {
			fmt.Fprint(w, `{"items":[]}`)
			return
		}
		fmt.Fprint(w, `{"items":[{"name":"ABP-123.chs.srt","path":"subs/ABP-123.chs.srt","repository":{"default_branch":"main"}}]}`)
	})
	apiSrv := httptest.NewServer(apiMux)
	defer apiSrv.Close()

	// 独立的 Raw 服务器（不同端口），验证两个内部 httpConfig 的 SSRF 信任与隔离
	rawMux := http.NewServeMux()
	rawMux.HandleFunc("/suborg/jav-zh-subs/main/SSIS/SSIS-001/chs.srt", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, sampleSRT)
	})
	rawMux.HandleFunc("/bigorg/huge-subs/main/subs/ABP-123.chs.srt", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, sampleSRT)
	})
	rawSrv := httptest.NewServer(rawMux)
	defer rawSrv.Close()

	p := NewGitHubRepoProvider([]string{"suborg/jav-zh-subs", "bigorg/huge-subs@main"}, "PAT123")
	p.APIBaseURL = apiSrv.URL
	p.RawBaseURL = rawSrv.URL
	p.CacheTTL = time.Minute

	// 并发搜索验证无数据竞争且缓存生效
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := p.Search(context.Background(), Query{Number: "SSIS-001"})
			if err != nil || len(res) != 1 {
				t.Errorf("concurrent search: err=%v res=%+v", err, res)
			}
		}()
	}
	wg.Wait()

	// 再次搜索命中缓存（treeHits 不应再增加）
	hitsBefore := treeHits.Load()
	res, err := p.Search(context.Background(), Query{Number: "FC2-1234567"})
	if err != nil || len(res) != 1 || res[0].Lang != "zh" || res[0].Format != "ass" {
		t.Fatalf("FC2 cached search: err=%v res=%+v", err, res)
	}
	if treeHits.Load() != hitsBefore {
		t.Errorf("expected cache hit without new tree request: before=%d after=%d", hitsBefore, treeHits.Load())
	}

	// ClearCache 后重新拉取
	p.ClearCache()
	res, err = p.Search(context.Background(), Query{Number: "SSIS-001"})
	if err != nil || len(res) != 1 || res[0].Lang != "zh-Hans" {
		t.Fatalf("after ClearCache: err=%v res=%+v", err, res)
	}
	if treeHits.Load() <= hitsBefore {
		t.Error("expected new tree fetch after ClearCache")
	}

	// 下载 Raw 字幕
	data, name, err := p.Download(context.Background(), res[0])
	if err != nil || string(data) != sampleSRT || name != "chs.srt" {
		t.Fatalf("Download raw: err=%v name=%q", err, name)
	}

	// truncated 仓库降级 Code Search 命中
	fbRes, err := p.Search(context.Background(), Query{Number: "ABP-123"})
	if err != nil || len(fbRes) != 1 || fbRes[0].Filename != "ABP-123.chs.srt" {
		t.Fatalf("code search fallback: err=%v res=%+v", err, fbRes)
	}

	// SSRF 拒绝非 RawBaseURL 的本地回环地址
	if _, _, err := p.Download(context.Background(), Result{DownloadURL: "http://127.0.0.1:1/evil.srt"}); !errors.Is(err, ErrBlockedHost) {
		t.Errorf("expected SSRF block, got %v", err)
	}
}

func TestLocalDirProvider(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	// 准备普通字幕与压缩包内字幕
	subDir := filepath.Join(root, "SSIS")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	directFile := filepath.Join(subDir, "SSIS-001.chs.srt")
	if err := os.WriteFile(directFile, []byte(sampleSRT), 0o644); err != nil {
		t.Fatal(err)
	}
	zipFile := filepath.Join(root, "FC2-PPV-1234567.zip")
	if err := os.WriteFile(zipFile, buildTestZip(t, map[string][]byte{
		"inner/zh-TW.ass":             []byte(sampleASS),
		"__MACOSX/._ignored.srt":      []byte(sampleSRT),
		"readme.txt":                  []byte("hello"),
	}), 0o644); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(outside, "secret.srt")
	if err := os.WriteFile(secretFile, []byte(sampleSRT), 0o644); err != nil {
		t.Fatal(err)
	}

	p := NewLocalDirProvider([]string{root})
	p.CacheTTL = time.Minute

	// 搜索普通字幕
	res, err := p.Search(context.Background(), Query{Number: "SSIS-001"})
	if err != nil || len(res) != 1 || res[0].Lang != "zh-Hans" || res[0].Format != "srt" {
		t.Fatalf("local direct search: err=%v res=%+v", err, res)
	}
	data, name, err := p.Download(context.Background(), res[0])
	if err != nil || string(data) != sampleSRT || name != "SSIS-001.chs.srt" {
		t.Fatalf("local direct download: err=%v name=%q", err, name)
	}

	// 搜索并读取一层 ZIP 内字幕
	zres, err := p.Search(context.Background(), Query{Number: "FC2-1234567"})
	if err != nil || len(zres) != 1 || zres[0].Lang != "zh-Hant" || zres[0].Format != "ass" {
		t.Fatalf("local zip search: err=%v res=%+v", err, zres)
	}
	zdata, zname, err := p.Download(context.Background(), zres[0])
	if err != nil || string(zdata) != sampleASS || zname != "zh-TW.ass" {
		t.Fatalf("local zip download: err=%v name=%q", err, zname)
	}

	// 新增文件后 ClearCache 可立即索引到
	newFile := filepath.Join(root, "ABP-888.ja.srt")
	if err := os.WriteFile(newFile, []byte(sampleSRT), 0o644); err != nil {
		t.Fatal(err)
	}
	if r0, _ := p.Search(context.Background(), Query{Number: "ABP-888"}); len(r0) != 0 {
		t.Errorf("cached index should not see new file before ClearCache")
	}
	p.ClearCache()
	if r1, err := p.Search(context.Background(), Query{Number: "ABP-888"}); err != nil || len(r1) != 1 {
		t.Errorf("after ClearCache should find ABP-888: err=%v res=%+v", err, r1)
	}

	// 路径穿越防护：../ 逃逸及目录外绝对路径必须拒绝
	traversal := filepath.Join(root, "..", filepath.Base(outside), "secret.srt")
	for _, bad := range []string{secretFile, traversal, secretFile + "::a.srt"} {
		if _, _, err := p.Download(context.Background(), Result{DownloadURL: bad}); !errors.Is(err, ErrPathOutsideRoot) {
			t.Errorf("path %q must be rejected with ErrPathOutsideRoot, got %v", bad, err)
		}
	}

	// 超大文件拦截
	bigFile := filepath.Join(root, "BIG-001.srt")
	if err := os.WriteFile(bigFile, make([]byte, MaxSubtitleBytes+10), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.Download(context.Background(), Result{DownloadURL: bigFile}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("oversized file must return ErrTooLarge, got %v", err)
	}

	// 确保 Result 新字段在 JSON 序列化时向后兼容（omitempty）
	raw, _ := json.Marshal(Result{Provider: "local_dir", ID: "1"})
	if strings.Contains(string(raw), "Format") || strings.Contains(string(raw), "IsTranslated") || strings.Contains(string(raw), "SourceLang") {
		t.Errorf("zero optional fields should be omitted in JSON: %s", string(raw))
	}
}
