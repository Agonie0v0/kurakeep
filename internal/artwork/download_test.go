package artwork

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func pngBytes(t testing.TB, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, gradient(w, h)); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func testDownloader(srv *httptest.Server, extra ...*httptest.Server) *Downloader {
	d := NewDownloader()
	d.AllowHosts = []string{mustHost(srv)}
	for _, e := range extra {
		d.AllowHosts = append(d.AllowHosts, mustHost(e))
	}
	return d
}

func mustHost(s *httptest.Server) string {
	u, _ := url.Parse(s.URL)
	return u.Host
}

func TestDownloadImageOK(t *testing.T) {
	data := pngBytes(t, 100, 150)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(data)
	}))
	defer srv.Close()
	img, raw, err := testDownloader(srv).DownloadImage(context.Background(), srv.URL+"/a.png")
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 100 || b.Dy() != 150 || !bytes.Equal(raw, data) {
		t.Fatalf("bounds %v", b)
	}
}

func TestDownloadImageRejects(t *testing.T) {
	big := pngBytes(t, 300, 300)
	wide := pngBytes(t, 12001, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/big":
			w.Write(big)
		case "/chunked":
			w.(http.Flusher).Flush() // 无 Content-Length
			w.Write(big)
		case "/html":
			w.Header().Set("Content-Type", "image/png")
			w.Write([]byte("<html><body>not an image</body></html>"))
		case "/wide":
			w.Write(wide)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	d := testDownloader(srv)
	d.MaxImageBytes = 100
	for _, p := range []string{"/big", "/chunked"} {
		if _, _, err := d.DownloadImage(context.Background(), srv.URL+p); err == nil || !strings.Contains(err.Error(), "too large") {
			t.Errorf("%s: want too large, got %v", p, err)
		}
	}
	d.MaxImageBytes = 1 << 20
	for _, p := range []string{"/html", "/wide", "/missing"} {
		if _, _, err := d.DownloadImage(context.Background(), srv.URL+p); err == nil {
			t.Errorf("%s: expected error", p)
		}
	}
}

func TestSSRFBlocked(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Write(pngBytes(t, 10, 10))
	}))
	defer srv.Close()
	d := NewDownloader() // 无 AllowHosts
	if _, _, err := d.DownloadImage(context.Background(), srv.URL+"/x.png"); err == nil {
		t.Fatal("127.0.0.1 must be blocked")
	}
	if atomic.LoadInt32(&hits) != 0 {
		t.Fatal("server was reached")
	}
	for _, u := range []string{
		"file:///etc/passwd", "ftp://example.com/a.png", "http://user:pw@example.com/a.png",
		"http://localhost/a.png", "http://foo.localhost:8080/a", "http://[::1]/a.png", "http://10.0.0.5/a.png",
		"http://192.168.1.1/a", "http://169.254.169.254/latest", "http://0.0.0.0/a", "http://[::ffff:127.0.0.1]/a",
		"http://224.0.0.1/a", "", "http:///nohost",
	} {
		if _, _, err := d.DownloadImage(context.Background(), u); err == nil {
			t.Errorf("%q should be rejected", u)
		}
	}
	// AllowHosts 仅放行精确 host:port
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(pngBytes(t, 10, 10)) }))
	defer other.Close()
	d.AllowHosts = []string{mustHost(srv)}
	if _, _, err := d.DownloadImage(context.Background(), other.URL); err == nil {
		t.Error("other port on 127.0.0.1 must stay blocked")
	}
	if _, _, err := d.DownloadImage(context.Background(), srv.URL); err != nil {
		t.Errorf("allowed host failed: %v", err)
	}
}

func TestRedirects(t *testing.T) {
	var targetHits int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&targetHits, 1)
		w.Write(pngBytes(t, 10, 10))
	}))
	defer target.Close()
	var self *httptest.Server
	self = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/to-private":
			http.Redirect(w, r, target.URL+"/x.png", http.StatusFound) // 未放行的 127.0.0.1:port
		case "/to-literal":
			http.Redirect(w, r, "http://10.1.2.3/x.png", http.StatusFound)
		case "/to-file":
			http.Redirect(w, r, "file:///etc/passwd", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/ok-redirect":
			http.Redirect(w, r, "/img.png", http.StatusFound)
		case "/img.png":
			w.Write(pngBytes(t, 20, 20))
		}
	}))
	defer self.Close()
	d := testDownloader(self)
	for _, p := range []string{"/to-private", "/to-literal", "/to-file", "/loop"} {
		if _, _, err := d.DownloadImage(context.Background(), self.URL+p); err == nil {
			t.Errorf("%s: expected redirect error", p)
		}
	}
	if atomic.LoadInt32(&targetHits) != 0 {
		t.Error("redirect target was reached")
	}
	if _, _, err := d.DownloadImage(context.Background(), self.URL+"/ok-redirect"); err != nil {
		t.Errorf("same-host redirect failed: %v", err)
	}
}

func TestDownloadExtraFanart(t *testing.T) {
	var jpg bytes.Buffer
	jpeg.Encode(&jpg, gradient(300, 200), nil)
	small := pngBytes(t, 20, 20)
	var hits sync32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.add(r.URL.Path)
		switch {
		case strings.HasPrefix(r.URL.Path, "/ok"):
			w.Write(pngBytes(t, 300, 200))
		case r.URL.Path == "/jpg":
			w.Write(jpg.Bytes())
		case r.URL.Path == "/small":
			w.Write(small)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	d := testDownloader(srv)
	u := func(p string) string { return srv.URL + p }
	urls := []string{u("/ok1"), u("/ok1"), u("/missing"), u("/small"), u("/jpg"), u("/ok2"), u("/ok3"), " ", u("/ok4")}
	got, errs := d.DownloadExtraFanart(context.Background(), urls, 3, 100, 100)
	if len(got) != 3 {
		t.Fatalf("got %d images", len(got))
	}
	wantSrc := []string{u("/ok1"), u("/jpg"), u("/ok2")}
	for i, g := range got {
		if g.Name != fmt.Sprintf("extrafanart-%d.jpg", i+1) || g.SourceURL != wantSrc[i] || g.Width != 300 || g.Height != 200 {
			t.Errorf("image %d: %+v", i, g)
		}
		if cfg, err := jpeg.DecodeConfig(bytes.NewReader(g.Data)); err != nil || cfg.Width != 300 {
			t.Errorf("image %d not jpeg: %v", i, err)
		}
	}
	if len(errs) != 2 { // missing + small
		t.Errorf("errs: %v", errs)
	}
	if hits.count("/ok1") != 1 {
		t.Error("duplicate URL downloaded twice")
	}
	if hits.count("/ok4") != 0 {
		t.Error("downloaded beyond max")
	}
	if got, _ := d.DownloadExtraFanart(context.Background(), urls, 0, 0, 0); len(got) != 0 {
		t.Error("max=0 should return nothing")
	}
}

func TestDownloadTrailer(t *testing.T) {
	mp4 := append([]byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 2, 0, 'i', 's', 'o', 'm'}, bytes.Repeat([]byte{1}, 500)...)
	webm := append([]byte{0x1A, 0x45, 0xDF, 0xA3, 0x84, 0x42, 0x82, 0x84, 'w', 'e', 'b', 'm'}, bytes.Repeat([]byte{2}, 500)...)
	mkv := append([]byte{0x1A, 0x45, 0xDF, 0xA3, 0x8F, 0x42, 0x82, 0x88, 'm', 'a', 't', 'r', 'o', 's', 'k', 'a'}, bytes.Repeat([]byte{3}, 500)...)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			w.Write(mp4)
		case "/a.webm":
			w.Header().Set("Content-Type", "video/webm")
			w.Write(webm)
		case "/a.mkv":
			w.Header().Set("Content-Type", "video/x-matroska")
			w.Write(mkv)
		case "/octet.mp4":
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(mp4)
		case "/octet":
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(mp4)
		case "/fake.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			w.Write([]byte("<html>this is not a video at all, just text padding...</html>"))
		case "/html.mp4":
			w.Header().Set("Content-Type", "text/html")
			w.Write(mp4)
		case "/list.m3u8":
			w.Header().Set("Content-Type", "video/mp4")
			w.Write(mp4)
		}
	}))
	defer srv.Close()
	d := testDownloader(srv)
	ctx := context.Background()
	for p, want := range map[string]string{"/a.mp4": ".mp4", "/a.webm": ".webm", "/a.mkv": ".mkv", "/octet.mp4": ".mp4"} {
		data, ext, err := d.DownloadTrailer(ctx, srv.URL+p, 0)
		if err != nil || ext != want || len(data) < 500 {
			t.Errorf("%s: ext=%q len=%d err=%v", p, ext, len(data), err)
		}
	}
	for _, p := range []string{"/octet", "/fake.mp4", "/html.mp4", "/list.m3u8", "/nope"} {
		if _, _, err := d.DownloadTrailer(ctx, srv.URL+p, 0); err == nil {
			t.Errorf("%s: expected error", p)
		}
	}
	// 字节上限（Content-Length 预检）
	if _, _, err := d.DownloadTrailer(ctx, srv.URL+"/a.mp4", 100); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("limit: %v", err)
	}
	// 无 Content-Length 的流式响应也必须受限
	chunked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		w.(http.Flusher).Flush()
		w.Write(mp4)
	}))
	defer chunked.Close()
	if _, _, err := testDownloader(chunked).DownloadTrailer(ctx, chunked.URL+"/x.mp4", 300); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("streamed limit: %v", err)
	}
	// SSRF
	if _, _, err := NewDownloader().DownloadTrailer(ctx, srv.URL+"/a.mp4", 0); err == nil {
		t.Error("trailer SSRF must be blocked")
	}
}

func TestBlockedIP(t *testing.T) {
	for _, s := range []string{
		"127.0.0.1", "10.0.0.1", "10.0.0.5", "172.16.5.5", "192.168.0.1", "192.168.1.1",
		"169.254.1.1", "169.254.169.254", "0.0.0.0", "::", "::1", "fe80::1", "fc00::1",
		"224.0.0.1", "ff02::1", "100.64.0.1", "192.0.0.1", "240.0.0.1",
	} {
		if !blockedIP(mustIP(s)) {
			t.Errorf("%s should be blocked", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111", "198.18.0.12", "198.19.255.254"} {
		if blockedIP(mustIP(s)) {
			t.Errorf("%s should be allowed", s)
		}
	}
	_ = color.White
	_ = image.Pt
}

func TestArtworkRefererForURL(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"https://www.javbus.com/pics/cover/abc_b.jpg", "https://www.javbus.com/"},
		{"https://img.javbus.org/cover/1.jpg", "https://www.javbus.com/"},
		{"https://c0.jdbstatic.com/covers/ab/abc.jpg", "https://javdb.com/"},
		{"https://javdb.com/assets/poster.jpg", "https://javdb.com/"},
		{"https://pics.dmm.co.jp/mono/movie/adult/abc/abcpl.jpg", "https://www.dmm.co.jp/"},
		{"https://pics.dmm.com/mono/movie/abc.jpg", "https://www.dmm.co.jp/"},
		{"https://image.mgstage.com/images/test/abc.jpg", "https://www.mgstage.com/"},
		{"https://img.avbase.net/cover/abc.jpg", "https://www.avbase.net/"},
		{"https://storage.contents.fc2.com/file/abc.jpg", "https://adult.contents.fc2.com/"},
		{"https://cdn.example.com/posters/1.jpg", "https://cdn.example.com/"},
		{"http://img.example.org:8080/a.jpg", "http://img.example.org:8080/"},
	}
	for _, tc := range cases {
		u, err := url.Parse(tc.raw)
		if err != nil {
			t.Fatalf("parse %q: %v", tc.raw, err)
		}
		if got := artworkRefererForURL(u); got != tc.want {
			t.Errorf("artworkRefererForURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
	if got := artworkRefererForURL(nil); got != "" {
		t.Errorf("artworkRefererForURL(nil) = %q, want empty", got)
	}
}

func TestDownloadImageRequestHeaders(t *testing.T) {
	data := pngBytes(t, 40, 40)
	var gotUA, gotAccept, gotReferer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotAccept = r.Header.Get("Accept")
		gotReferer = r.Header.Get("Referer")
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	if _, _, err := testDownloader(srv).DownloadImage(context.Background(), srv.URL+"/cover.png"); err != nil {
		t.Fatalf("DownloadImage failed: %v", err)
	}
	if gotUA != artworkBrowserUserAgent {
		t.Errorf("User-Agent = %q, want %q", gotUA, artworkBrowserUserAgent)
	}
	wantAccept := "image/avif,image/webp,image/apng,image/*,*/*;q=0.8"
	if gotAccept != wantAccept {
		t.Errorf("Accept = %q, want %q", gotAccept, wantAccept)
	}
	wantReferer := srv.URL + "/"
	if gotReferer != wantReferer {
		t.Errorf("Referer = %q, want %q", gotReferer, wantReferer)
	}
}

func TestNewDownloaderWithProxyAndSSRF(t *testing.T) {
	imgBytes := pngBytes(t, 40, 40)
	var sawProxyHit atomic.Int32
	var lastUA, lastAccept, lastReferer string
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawProxyHit.Add(1)
		lastUA = r.Header.Get("User-Agent")
		lastAccept = r.Header.Get("Accept")
		lastReferer = r.Header.Get("Referer")
		if strings.Contains(r.URL.Path, "redirect-private") {
			http.Redirect(w, r, "http://10.0.0.1/secret.png", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(imgBytes)
	}))
	defer proxySrv.Close()

	origLookup := lookupArtworkIP
	t.Cleanup(func() { lookupArtworkIP = origLookup })
	lookupArtworkIP = func(_ context.Context, host string) ([]net.IPAddr, error) {
		switch host {
		case "cdn.public.example":
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		case "c0.jdbstatic.com":
			return []net.IPAddr{{IP: net.ParseIP("198.18.0.12")}}, nil
		case "rebind.public.example":
			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		default:
			return nil, fmt.Errorf("unknown host %s", host)
		}
	}

	dl := NewDownloaderWithProxy(proxySrv.URL)
	img, raw, err := dl.DownloadImage(context.Background(), "http://cdn.public.example/poster.png")
	if err != nil || img == nil || len(raw) == 0 || sawProxyHit.Load() != 1 {
		t.Fatalf("proxied public download failed: err=%v hits=%d", err, sawProxyHit.Load())
	}

	// Fake-IP (198.18.0.0/15) 经代理下载不应被 SSRF 误拦，且携带浏览器 UA 与站点 Referer
	img, raw, err = dl.DownloadImage(context.Background(), "http://c0.jdbstatic.com/covers/ab/abc.png")
	if err != nil || img == nil || len(raw) == 0 || sawProxyHit.Load() != 2 {
		t.Fatalf("proxied fake-ip download failed: err=%v hits=%d", err, sawProxyHit.Load())
	}
	if lastUA != artworkBrowserUserAgent {
		t.Errorf("proxied User-Agent = %q, want %q", lastUA, artworkBrowserUserAgent)
	}
	if lastAccept != "image/avif,image/webp,image/apng,image/*,*/*;q=0.8" {
		t.Errorf("proxied Accept = %q", lastAccept)
	}
	if lastReferer != "https://javdb.com/" {
		t.Errorf("proxied Referer = %q, want %q", lastReferer, "https://javdb.com/")
	}

	for _, bad := range []string{
		"http://127.0.0.1/a.png",
		"http://localhost/a.png",
		"http://svc.internal/a.png",
		"http://10.0.0.5/a.png",
		"http://192.168.1.1/a.png",
		"http://172.16.5.5/a.png",
		"http://169.254.169.254/latest",
		"http://100.64.0.1/a.png",
		"http://0.0.0.0/a.png",
		"http://[::1]/a.png",
		"http://[fe80::1]/a.png",
		"http://[fc00::1]/a.png",
		"http://rebind.public.example/a.png",
		"http://cdn.public.example/redirect-private",
	} {
		if _, _, err := dl.DownloadImage(context.Background(), bad); err == nil {
			t.Errorf("proxied SSRF target %q should be rejected", bad)
		}
	}

	badProxyDL := NewDownloaderWithProxy("ftp://127.0.0.1:21")
	if _, _, err := badProxyDL.DownloadImage(context.Background(), "http://cdn.public.example/poster.png"); err == nil {
		t.Fatal("invalid proxy scheme must fail closed")
	}
}
