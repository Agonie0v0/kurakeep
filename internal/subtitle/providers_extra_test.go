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

func TestXunleiProvider(t *testing.T) {
	var (
		srv            *httptest.Server
		searchQueries  []string
		gotAcceptJSON  atomic.Bool
		gotBrowserUA   atomic.Bool
		downloadHits   atomic.Int32
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/oracle/subtitle", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") == "application/json" {
			gotAcceptJSON.Store(true)
		}
		if strings.Contains(r.Header.Get("User-Agent"), "Mozilla/5.0") {
			gotBrowserUA.Store(true)
		}
		name := r.URL.Query().Get("name")
		searchQueries = append(searchQueries, name)
		switch name {
		case "SSIS-001":
			// 主词返回 0 条，触发番号变体 SSIS001 回退
			fmt.Fprint(w, `{"code":0,"result":"ok","data":[]}`)
		case "SSIS001":
			fmt.Fprintf(w, `{"code":0,"result":"ok","data":[
				{
					"gcid":"g1","cid":"c1","url":"%s/dl/c1.srt","ext":"srt",
					"name":"SSIS-001.chs","simple_name":"SSIS-001 精校中字",
					"duration":8433000,"languages":["简体"],"score":4.5
				},
				{
					"gcid":"g1dup","cid":"c1","url":"%s/dl/c1-dup.srt","ext":"srt",
					"name":"SSIS-001.dup.srt","simple_name":"SSIS-001 重复CID",
					"duration":8433000,"languages":["简体"],"score":1.0
				},
				{
					"gcid":"g2","cid":"c2","url":"%s/dl/c2.ass","ext":"ass",
					"name":"SSIS-001.bi.ass","simple_name":"SSIS-001 简日双语版",
					"duration":7200000,"languages":["简体","日语"],"score":99.0
				},
				{
					"gcid":"g3","cid":"c3","url":"%s/dl/c3","ext":"",
					"name":"SSIS-001 繁体中字","simple_name":"SSIS-001 繁体",
					"duration":0,"languages":[],"score":0
				},
				{
					"gcid":"g4","cid":"c4","url":"%s/dl/c4.srt","ext":"srt",
					"name":"SSIS-001 双语字幕.srt","simple_name":"SSIS-001 双语",
					"duration":3661000,"languages":[],"score":2.0
				},
				{
					"gcid":"g5","cid":"c5","url":"%s/dl/other.srt","ext":"srt",
					"name":"XYZ-999.chs.srt","simple_name":"XYZ-999 无关番号",
					"duration":5000000,"languages":["简体"],"score":5.0
				},
				{
					"gcid":"g6","cid":"c6","url":"%s/dl/c6.rar","ext":"rar",
					"name":"SSIS-001.rar","simple_name":"SSIS-001 RAR包",
					"duration":5000000,"languages":["简体"],"score":5.0
				},
				{
					"gcid":"g7","cid":"c7","url":"http://127.0.0.1:1/evil.srt","ext":"srt",
					"name":"SSIS-001.evil.srt","simple_name":"SSIS-001 SSRF",
					"duration":5000000,"languages":["简体"],"score":5.0
				},
				{
					"gcid":"g8","cid":"c8","url":"%s/dl/c1.srt","ext":"srt",
					"name":"SSIS-001.url-dup.srt","simple_name":"SSIS-001 重复URL",
					"duration":5000000,"languages":["简体"],"score":1.0
				}
			]}`, srv.URL, srv.URL, srv.URL, srv.URL, srv.URL, srv.URL, srv.URL, srv.URL)
		default:
			fmt.Fprint(w, `{"code":0,"result":"ok","data":[]}`)
		}
	})
	mux.HandleFunc("/dl/c1.srt", func(w http.ResponseWriter, r *http.Request) {
		downloadHits.Add(1)
		io.WriteString(w, sampleSRT)
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()

	p := NewXunleiProvider(srv.URL)
	if p.Name() != "xunlei" {
		t.Fatalf("Name=%q", p.Name())
	}

	// 空查询报错
	if _, err := p.Search(context.Background(), Query{}); err == nil {
		t.Error("empty query must return error")
	}

	res, err := p.Search(context.Background(), Query{Number: "SSIS-001"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if !gotAcceptJSON.Load() || !gotBrowserUA.Load() {
		t.Error("expected Accept: application/json and browser User-Agent")
	}
	if !reflect.DeepEqual(searchQueries, []string{"SSIS-001", "SSIS001"}) {
		t.Errorf("variant fallback queries=%v", searchQueries)
	}
	// 期望仅保留 c1, c2, c3, c4（过滤重复 cid/url、无关番号 XYZ-999、不支持扩展名 rar、SSRF 链接）
	if len(res) != 4 {
		t.Fatalf("want 4 results, got %d: %+v", len(res), res)
	}
	byID := map[string]Result{}
	for _, r := range res {
		byID[r.ID] = r
	}

	r1 := byID["c1"]
	if r1.Lang != "zh-Hans" || r1.Filename != "SSIS-001.chs.srt" || r1.Format != "srt" || !strings.HasSuffix(r1.Title, " · 02:20:33") {
		t.Errorf("unexpected c1: %+v", r1)
	}
	r2 := byID["c2"]
	if r2.Lang != "zh-Hans+ja" || r2.Format != "ass" || !strings.HasSuffix(r2.Title, " · 02:00:00") {
		t.Errorf("unexpected c2: %+v", r2)
	}
	// c2 的 score=99 应截断加权上限 +5，不至于比 c1(4.5) 高出超过 0.5
	if diff := r2.Score - r1.Score; diff < 0.4 || diff > 0.6 {
		t.Errorf("expected score bonus cap +5: c1=%v c2=%v diff=%v", r1.Score, r2.Score, diff)
	}
	r3 := byID["c3"]
	if r3.Lang != "zh-Hant" || r3.Format != "srt" || !strings.HasSuffix(r3.Filename, ".srt") || strings.Contains(r3.Title, " · ") {
		t.Errorf("unexpected c3: %+v", r3)
	}
	r4 := byID["c4"]
	if r4.Lang != "zh" || !strings.HasSuffix(r4.Title, " · 01:01:01") {
		t.Errorf("unexpected c4: %+v", r4)
	}

	// 语言过滤
	jaOnly, err := p.Search(context.Background(), Query{Number: "SSIS-001", Langs: []string{"ja"}})
	if err != nil || len(jaOnly) != 1 || jaOnly[0].ID != "c2" {
		t.Errorf("ja lang filter failed: err=%v res=%+v", err, jaOnly)
	}

	// 直链下载
	data, fname, err := p.Download(context.Background(), r1)
	if err != nil || string(data) != sampleSRT || fname != "SSIS-001.chs.srt" || downloadHits.Load() != 1 {
		t.Fatalf("Download failed: err=%v fname=%q hits=%d", err, fname, downloadHits.Load())
	}

	// SSRF 拦截
	for _, bad := range []string{"http://127.0.0.1:1/x.srt", "http://169.254.169.254/latest", "file:///etc/passwd"} {
		if _, _, err := p.Download(context.Background(), Result{ID: "evil", DownloadURL: bad}); err == nil || !(errors.Is(err, ErrBlockedHost) || errors.Is(err, ErrBadURL)) {
			t.Errorf("Download SSRF %q not blocked: %v", bad, err)
		}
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
