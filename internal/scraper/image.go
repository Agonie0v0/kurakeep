package scraper

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
)

// lookupIP resolves a host for the SSRF dial guard (replaceable in tests).
var lookupIP = func(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func isAlwaysBlockedIP(a netip.Addr) bool {
	if !a.IsValid() {
		return true
	}
	a = a.Unmap()
	return a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsMulticast() || a.IsUnspecified()
}

func isBlockedIP(a netip.Addr) bool {
	if isAlwaysBlockedIP(a) {
		return true
	}
	a = a.Unmap()
	return a.IsLoopback() || a.IsPrivate()
}

func isLocalHostName(h string) bool {
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	return h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") ||
		strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".localdomain")
}

// checkImageURL validates scheme / host shape of a prospective image URL.
func (e *Engine) checkImageURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\\\r\n\t\x00") {
		return nil, errors.New("scraper: invalid image url")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil {
		return nil, errors.New("scraper: invalid image url")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("scraper: image url scheme %q not allowed", u.Scheme)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return nil, errors.New("scraper: image url has no host")
	}
	if e.cfg.AllowPrivateImageHosts {
		return u, nil
	}
	if a, perr := netip.ParseAddr(host); perr == nil {
		if isBlockedIP(a) {
			return nil, fmt.Errorf("scraper: image host %s is a private/loopback/link-local address", host)
		}
	} else if isLocalHostName(host) {
		return nil, fmt.Errorf("scraper: image host %s is a local name", host)
	}
	return u, nil
}

func dialSafeContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	if a, perr := netip.ParseAddr(host); perr == nil {
		if isBlockedIP(a) {
			return nil, fmt.Errorf("scraper: blocked image address %s", a.Unmap())
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(a.Unmap().String(), port))
	}
	if isLocalHostName(host) {
		return nil, fmt.Errorf("scraper: blocked image host %s", host)
	}
	ips, err := lookupIP(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("scraper: %s resolved to no address", host)
	}
	for _, ip := range ips {
		if isBlockedIP(ip) {
			return nil, fmt.Errorf("scraper: %s resolves to blocked address %s", host, ip.Unmap())
		}
	}
	var last error
	for _, ip := range ips {
		c, derr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if derr == nil {
			return c, nil
		}
		last = derr
	}
	return nil, last
}

// envProxy decides whether an image request goes through an environment proxy (replaceable in tests).
var envProxy = http.ProxyFromEnvironment

// imageRT routes a request through the proxy transport when a proxy applies (explicit config or
// environment); direct connections use a dial-time SSRF guard. A LAN proxy therefore keeps working.
type imageRT struct {
	proxyFn func(*http.Request) (*url.URL, error)
	proxied http.RoundTripper
	direct  http.RoundTripper
}

func (r *imageRT) RoundTrip(req *http.Request) (*http.Response, error) {
	if u, err := r.proxyFn(req); err == nil && u != nil {
		return r.proxied.RoundTrip(req)
	}
	return r.direct.RoundTrip(req)
}

func (e *Engine) imageClient() *http.Client {
	timeout := time.Duration(e.cfg.TimeoutSec) * time.Second
	if timeout < 10*time.Second {
		timeout = 10 * time.Second
	}
	var tr http.RoundTripper
	if e.cfg.HTTPClient != nil && e.cfg.HTTPClient.Transport != nil && e.cfg.AllowPrivateImageHosts {
		tr = e.cfg.HTTPClient.Transport
	} else {
		proxied, err := newTransport(e.cfg.ProxyURL)
		if err != nil {
			proxied = baseTransport()
		}
		direct := baseTransport()
		direct.Proxy = nil
		if !e.cfg.AllowPrivateImageHosts {
			direct.DialContext = dialSafeContext
		}
		proxyFn := envProxy
		if pu, _ := validateProxy(e.cfg.ProxyURL); pu != nil {
			proxyFn = http.ProxyURL(pu)
		}
		tr = &imageRT{proxyFn: proxyFn, proxied: proxied, direct: direct}
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("scraper: too many image redirects")
			}
			if _, err := e.checkImageURL(r.URL.String()); err != nil {
				return fmt.Errorf("scraper: redirect blocked: %w", err)
			}
			return nil
		},
	}
}

// FetchImage downloads an image with SSRF protection: only http(s); loopback, private and
// link-local targets are rejected both literally and after DNS resolution (rebinding-safe dial),
// redirects are re-validated, the body is size capped and must be an image.
func (e *Engine) FetchImage(ctx context.Context, rawURL string) ([]byte, string, error) {
	u, err := e.checkImageURL(rawURL)
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", err
	}
	ua := e.cfg.UserAgent
	if ua == "" {
		ua = providers.DefaultUserAgent
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "image/*,*/*;q=0.5")
	resp, err := e.imageClient().Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("scraper: fetch image: %s", redactProxy(err.Error(), e.cfg.ProxyURL))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("scraper: image HTTP %d", resp.StatusCode)
	}
	limit := e.cfg.ImageMaxBytes
	if resp.ContentLength > limit {
		return nil, "", fmt.Errorf("scraper: image exceeds %d bytes", limit)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > limit {
		return nil, "", fmt.Errorf("scraper: image exceeds %d bytes", limit)
	}
	ct := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	if !strings.HasPrefix(strings.ToLower(ct), "image/") {
		sniff := http.DetectContentType(data)
		if !strings.HasPrefix(sniff, "image/") {
			return nil, "", fmt.Errorf("scraper: response is not an image (%s)", firstNonEmpty(ct, sniff))
		}
		ct = sniff
	}
	return data, ct, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
