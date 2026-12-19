package netguard

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

func TestIsCloudMetadataIP(t *testing.T) {
	blocked := []string{
		"169.254.169.254",
		"169.254.0.1",
		"169.254.170.2",
		"::ffff:169.254.169.254",
		"100.100.100.200",
		"::ffff:100.100.100.200",
		"fd00:ec2::254",
		"fd00:ec2::254%eth0",
		"fe80::1",
		"fe80::1%eth0",
		"224.0.0.1",
		"ff02::1",
		"0.0.0.0",
		"::ffff:0.0.0.0",
		"::",
	}
	for _, raw := range blocked {
		ip, err := netip.ParseAddr(raw)
		if err != nil {
			t.Fatalf("ParseAddr(%q) failed: %v", raw, err)
		}
		if !IsCloudMetadataIP(ip) {
			t.Errorf("IsCloudMetadataIP(%q) = false, want true", raw)
		}
	}
	if !IsCloudMetadataIP(netip.Addr{}) {
		t.Errorf("IsCloudMetadataIP(invalid) = false, want true")
	}

	allowed := []string{
		"127.0.0.1",
		"::ffff:127.0.0.1",
		"::1",
		"192.168.1.10",
		"10.0.0.1",
		"172.16.0.1",
		"100.64.0.1",
		"8.8.8.8",
		"2606:4700:4700::1111",
	}
	for _, raw := range allowed {
		ip, err := netip.ParseAddr(raw)
		if err != nil {
			t.Fatalf("ParseAddr(%q) failed: %v", raw, err)
		}
		if IsCloudMetadataIP(ip) {
			t.Errorf("IsCloudMetadataIP(%q) = true, want false", raw)
		}
	}
}

func TestParseNonStandardIPv4(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"2852039166", "169.254.169.254", true},
		{"0xa9fea9fe", "169.254.169.254", true},
		{"0XA9.0XFE.0XA9.0XFE", "169.254.169.254", true},
		{"0251.0376.0251.0376", "169.254.169.254", true},
		{"169.254.43518", "169.254.169.254", true},
		{"169.16689662", "169.254.169.254", true},
		{"1684301000", "100.100.100.200", true},
		{"0", "0.0.0.0", true},
		{"0x0", "0.0.0.0", true},
		{"0177.0.0.1", "127.0.0.1", true},
		{"2130706433", "127.0.0.1", true},
		{"08.0.0.1", "", false},
		{"256.0.0.1", "", false},
		{"1.2.3.4.5", "", false},
		{"example.com", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := ParseNonStandardIPv4(tc.in)
		if ok != tc.ok {
			t.Errorf("ParseNonStandardIPv4(%q) ok = %v, want %v (got=%v)", tc.in, ok, tc.ok, got)
			continue
		}
		if ok && got.String() != tc.want {
			t.Errorf("ParseNonStandardIPv4(%q) = %s, want %s", tc.in, got.String(), tc.want)
		}
	}
}

func TestIsCloudMetadataHostAndValidateURL(t *testing.T) {
	blockedURLs := []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://100.100.100.200/latest/meta-data/",
		"http://[fd00:ec2::254]/latest/meta-data/",
		"http://[fe80::1]/",
		"http://[fe80::1%25eth0]/",
		"http://[::ffff:169.254.169.254]/",
		"http://0.0.0.0/",
		"http://[::]/",
		"http://0/",
		"http://2852039166/latest/meta-data/",
		"http://0251.0376.0251.0376/",
		"http://0xa9fea9fe/",
		"http://169.254.43518/",
		"http://1684301000/",
		"http://metadata.google.internal/computeMetadata/v1/",
		"https://sub.METADATA.GOOGLE.INTERNAL./",
		"ftp://example.com/file",
		"file:///etc/passwd",
	}
	for _, raw := range blockedURLs {
		if err := ValidateNoCloudMetadataURL(raw); err == nil {
			t.Errorf("ValidateNoCloudMetadataURL(%q) = nil, want error", raw)
		}
	}

	allowedURLs := []string{
		"",
		"http://127.0.0.1:8096/emby",
		"http://[::1]:11434/api/tags",
		"http://192.168.1.50:19798",
		"http://10.0.0.2:8080/media.mp4",
		"http://172.16.0.10/video.mkv",
		"https://cdn.example.com/movie.mp4",
	}
	for _, raw := range allowedURLs {
		if err := ValidateNoCloudMetadataURL(raw); err != nil {
			t.Errorf("ValidateNoCloudMetadataURL(%q) = %v, want nil", raw, err)
		}
	}
}

func TestValidateNoCloudMetadataURLWithDNS(t *testing.T) {
	orig := LookupNetIP
	t.Cleanup(func() { LookupNetIP = orig })

	LookupNetIP = func(ctx context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "169.254.169.254.nip.io":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "dual.evil.test":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("100.100.100.200")}, nil
		case "aws6.evil.test":
			return []netip.Addr{netip.MustParseAddr("fd00:ec2::254")}, nil
		case "lan.home.test":
			return []netip.Addr{netip.MustParseAddr("192.168.1.20")}, nil
		case "unreachable-dns.test":
			return nil, errors.New("dns timeout")
		default:
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
	}

	for _, raw := range []string{
		"http://169.254.169.254.nip.io/latest/meta-data/",
		"http://dual.evil.test/video.mp4",
		"https://aws6.evil.test/latest/",
	} {
		if err := ValidateNoCloudMetadataURLWithDNS(context.Background(), raw); err == nil {
			t.Errorf("ValidateNoCloudMetadataURLWithDNS(%q) = nil, want error", raw)
		}
	}

	for _, raw := range []string{
		"http://lan.home.test/video.mp4",
		"https://public.example.com/movie.mp4",
		"https://unreachable-dns.test/path",
		"http://127.0.0.1:8080/local",
	} {
		if err := ValidateNoCloudMetadataURLWithDNS(context.Background(), raw); err != nil {
			t.Errorf("ValidateNoCloudMetadataURLWithDNS(%q) = %v, want nil", raw, err)
		}
	}
}

func TestDialNoCloudMetadataContext(t *testing.T) {
	orig := LookupNetIP
	t.Cleanup(func() { LookupNetIP = orig })

	LookupNetIP = func(ctx context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "rebind.test":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "local.test":
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		default:
			return nil, errors.New("nxdomain")
		}
	}

	for _, addr := range []string{
		"169.254.169.254:80",
		"100.100.100.200:80",
		"[fd00:ec2::254]:80",
		"0.0.0.0:80",
		"2852039166:80",
		"metadata.google.internal:80",
		"rebind.test:80",
	} {
		if conn, err := DialNoCloudMetadataContext(context.Background(), "tcp", addr); err == nil {
			_ = conn.Close()
			t.Errorf("DialNoCloudMetadataContext(%q) succeeded, want error", addr)
		}
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close()
	go func() {
		if c, aerr := ln.Accept(); aerr == nil {
			_ = c.Close()
		}
	}()

	_, port, _ := net.SplitHostPort(ln.Addr().String())
	conn, err := DialNoCloudMetadataContext(context.Background(), "tcp", net.JoinHostPort("local.test", port))
	if err != nil {
		t.Fatalf("DialNoCloudMetadataContext(local.test) = %v, want nil", err)
	}
	_ = conn.Close()
}

func TestCheckNoCloudMetadataRedirect(t *testing.T) {
	check := CheckNoCloudMetadataRedirect(2, "X-Emby-Token", "X-Custom-Secret")

	prevReq, _ := http.NewRequest(http.MethodGet, "https://a.example.com/start", nil)
	nextReq, _ := http.NewRequest(http.MethodGet, "https://b.example.com/next", nil)
	nextReq.Header.Set("Authorization", "Bearer topsecret")
	nextReq.Header.Set("Cookie", "sid=123")
	nextReq.Header.Set("Proxy-Authorization", "Basic abc")
	nextReq.Header.Set("X-Emby-Token", "emby-secret")
	nextReq.Header.Set("X-Custom-Secret", "custom-secret")
	nextReq.Header.Set("User-Agent", "kurakeep")

	if err := check(nextReq, []*http.Request{prevReq}); err != nil {
		t.Fatalf("cross-host safe redirect err = %v", err)
	}
	for _, h := range []string{"Authorization", "Cookie", "Proxy-Authorization", "X-Emby-Token", "X-Custom-Secret"} {
		if got := nextReq.Header.Get(h); got != "" {
			t.Errorf("header %s was not stripped on cross-host redirect: %q", h, got)
		}
	}
	if got := nextReq.Header.Get("User-Agent"); got != "kurakeep" {
		t.Errorf("User-Agent = %q, want kurakeep", got)
	}

	// Same host preserves headers.
	sameReq, _ := http.NewRequest(http.MethodGet, "https://a.example.com/next", nil)
	sameReq.Header.Set("Authorization", "Bearer keep")
	sameReq.Header.Set("X-Emby-Token", "keep-emby")
	if err := check(sameReq, []*http.Request{prevReq}); err != nil {
		t.Fatalf("same-host redirect err = %v", err)
	}
	if sameReq.Header.Get("Authorization") == "" || sameReq.Header.Get("X-Emby-Token") == "" {
		t.Errorf("same-host redirect unexpectedly stripped headers")
	}

	// Metadata redirect blocked.
	metaReq, _ := http.NewRequest(http.MethodGet, "http://169.254.169.254/latest/meta-data/", nil)
	if err := check(metaReq, []*http.Request{prevReq}); err == nil {
		t.Errorf("metadata redirect allowed, want error")
	}

	// Max redirects enforced.
	if err := check(sameReq, []*http.Request{prevReq, prevReq}); err == nil {
		t.Errorf("exceeding maxRedirects allowed, want error")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWrapProxyMetadataGuard(t *testing.T) {
	orig := LookupNetIP
	t.Cleanup(func() { LookupNetIP = orig })

	LookupNetIP = func(ctx context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "169.254.169.254.nip.io":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "gfw-blocked.example.org":
			return nil, errors.New("dns timeout")
		default:
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
	}

	called := 0
	base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		called++
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("ok")),
			Header:     make(http.Header),
			Request:    r,
		}, nil
	})
	rt := WrapProxyMetadataGuard(base)

	for _, blocked := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://100.100.100.200/latest/",
		"http://[fd00:ec2::254]/",
		"http://2852039166/",
		"http://metadata.google.internal/",
		"http://169.254.169.254.nip.io/",
	} {
		req, _ := http.NewRequest(http.MethodGet, blocked, nil)
		if _, err := rt.RoundTrip(req); err == nil {
			t.Errorf("WrapProxyMetadataGuard allowed %q, want error", blocked)
		}
	}
	if called != 0 {
		t.Fatalf("base RoundTrip called %d times for blocked URLs, want 0", called)
	}

	// Public host and DNS-unreachable host (delegated to proxy) are allowed.
	for _, okURL := range []string{
		"https://public.example.com/api",
		"https://gfw-blocked.example.org/api",
		"http://127.0.0.1:8080/local",
	} {
		req, _ := http.NewRequest(http.MethodGet, okURL, nil)
		resp, err := rt.RoundTrip(req)
		if err != nil {
			t.Errorf("WrapProxyMetadataGuard(%q) err = %v, want nil", okURL, err)
			continue
		}
		_ = resp.Body.Close()
	}
	if called != 3 {
		t.Fatalf("base RoundTrip called %d times, want 3", called)
	}

	// Malformed / nil URL rejected.
	if _, err := rt.RoundTrip(&http.Request{URL: &url.URL{}}); err == nil {
		t.Errorf("empty URL allowed, want error")
	}
}
