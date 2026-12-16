package subtitle

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
)

const (
	userAgent      = "KuraKeep v2.0"
	defaultTimeout = 15 * time.Second
)

var (
	ErrBlockedHost = errors.New("subtitle: host is blocked (private/loopback/link-local)")
	ErrBadURL      = errors.New("subtitle: invalid URL (only http/https allowed)")
)

func hostPortOf(u *url.URL) string {
	p := u.Port()
	if p == "" {
		if u.Scheme == "https" {
			p = "443"
		} else {
			p = "80"
		}
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), p)
}

func baseHostPort(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return ""
	}
	return hostPortOf(u)
}

func isBlockedIP(ip net.IP) bool {
	if ip4 := ip.To4(); ip4 != nil && (ip4[0] == 0 || (ip4[0] == 100 && ip4[1]&0xC0 == 64)) {
		return true // 0.0.0.0/8, CGNAT 100.64.0.0/10
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified()
}

// checkURL 校验 URL：仅 http/https；除非 host:port 与 allowed 完全一致，否则拒绝
// localhost / 私网 / 回环 / 链路本地 IP 字面量。
func checkURL(raw, allowed string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, fmt.Errorf("%w: %q", ErrBadURL, raw)
	}
	if allowed != "" && hostPortOf(u) == allowed {
		return u, nil
	}
	h := strings.ToLower(u.Hostname())
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") {
		return nil, fmt.Errorf("%w: %s", ErrBlockedHost, h)
	}
	if ip := net.ParseIP(h); ip != nil && isBlockedIP(ip) {
		return nil, fmt.Errorf("%w: %s", ErrBlockedHost, h)
	}
	return u, nil
}

// safeHTTPClient 返回带 SSRF 防护的客户端：DialContext 在解析后的 IP 上拒绝
// 回环/私网/链路本地地址，除非 host:port 与 baseURL（或环境代理）一致。
// 重定向同样经过 checkURL，最多 5 次。
func safeHTTPClient(baseURL string, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	allowed := baseHostPort(baseURL)
	trusted := map[string]bool{}
	if allowed != "" {
		trusted[allowed] = true
	}
	for _, s := range []string{"http://example.com", "https://example.com"} {
		if req, err := http.NewRequest(http.MethodGet, s, nil); err == nil {
			if pu, _ := http.ProxyFromEnvironment(req); pu != nil {
				trusted[hostPortOf(pu)] = true
			}
		}
	}
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if trusted[net.JoinHostPort(strings.ToLower(host), port)] {
				return d.DialContext(ctx, network, addr)
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("subtitle: no address for %s", host)
			}
			for _, ip := range ips {
				if isBlockedIP(ip.IP) {
					return nil, fmt.Errorf("%w: %s -> %s", ErrBlockedHost, host, ip.IP)
				}
			}
			var lastErr error
			for _, ip := range ips {
				c, derr := d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
				if derr == nil {
					return c, nil
				}
				lastErr = derr
			}
			return nil, lastErr
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          8,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("subtitle: too many redirects")
			}
			_, err := checkURL(req.URL.String(), allowed)
			return err
		},
	}
}

// httpConfig 为各 Provider 共用的网络配置。
type httpConfig struct {
	Client   *http.Client  // 注入的客户端；nil 时使用 safeHTTPClient
	BaseURL  string        // 站点/API 基地址
	MaxBytes int64         // 单次响应最大字节数，默认 MaxSubtitleBytes
	Timeout  time.Duration // 单次请求超时，默认 15s

	mu   sync.Mutex
	safe *http.Client
}

func (c *httpConfig) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return defaultTimeout
}

func (c *httpConfig) maxBytes() int64 {
	if c.MaxBytes > 0 {
		return c.MaxBytes
	}
	return MaxSubtitleBytes
}

func (c *httpConfig) client() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.safe == nil {
		c.safe = safeHTTPClient(c.BaseURL, c.timeout())
	}
	return c.safe
}

// resolve 将相对链接解析到 base 之上，并做 SSRF 校验。
func (c *httpConfig) resolve(base, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", ErrBadURL
	}
	bu, err := url.Parse(base)
	if err != nil {
		return "", ErrBadURL
	}
	ru, err := bu.Parse(ref)
	if err != nil {
		return "", ErrBadURL
	}
	if _, err := checkURL(ru.String(), baseHostPort(c.BaseURL)); err != nil {
		return "", err
	}
	return ru.String(), nil
}

// do 发起请求并返回受限大小的响应体。
func (c *httpConfig) do(ctx context.Context, method, rawURL string, body []byte, headers map[string]string) ([]byte, http.Header, error) {
	u, err := checkURL(rawURL, baseHostPort(c.BaseURL))
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return nil, nil, fmt.Errorf("subtitle: %s %s: HTTP %d: %s", method, u.Host, resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	limit := c.maxBytes()
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) > limit {
		return nil, nil, ErrTooLarge
	}
	return data, resp.Header, nil
}

// filenameFrom 依次从 Content-Disposition、fallback、URL 路径推断文件名。
func filenameFrom(h http.Header, fallback, rawURL string) string {
	if h != nil {
		if _, params, err := mime.ParseMediaType(h.Get("Content-Disposition")); err == nil && params["filename"] != "" {
			return path.Base(strings.ReplaceAll(params["filename"], `\`, "/"))
		}
	}
	if fallback != "" {
		return fallback
	}
	if u, err := url.Parse(rawURL); err == nil {
		if b := path.Base(u.Path); b != "." && b != "/" {
			return b
		}
	}
	return "subtitle.srt"
}
