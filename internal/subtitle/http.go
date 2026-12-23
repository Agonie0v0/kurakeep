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
	"net/netip"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http/httpproxy"
)

const (
	userAgent             = "KuraKeep v2.0"
	browserUserAgent      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	defaultAcceptLanguage = "zh-CN,zh;q=0.9,en;q=0.8,ja;q=0.7"
	defaultTimeout        = 15 * time.Second
)

var (
	ErrBlockedHost       = errors.New("subtitle: host is blocked (private/loopback/link-local)")
	ErrBadURL            = errors.New("subtitle: invalid URL (only http/https allowed)")
	ErrChallengeRequired = errors.New("subtitle: blocked by anti-bot challenge or captcha")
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
	if ip == nil {
		return true
	}
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	return isBlockedAddr(a)
}

func isBlockedAddr(a netip.Addr) bool {
	if !a.IsValid() || a.Zone() != "" {
		return true
	}
	a = a.Unmap()
	if a.Is4() {
		b := a.As4()
		if b[0] == 0 || b[0] >= 240 || (b[0] == 100 && b[1]&0xC0 == 64) {
			return true // 0.0.0.0/8, CGNAT 100.64.0.0/10, reserved 240.0.0.0/4
		}
	}
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsMulticast() || a.IsUnspecified()
}

var lookupSubtitleIP = net.DefaultResolver.LookupIPAddr

func isLocalSubtitleHost(h string) bool {
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	if h == "" || !strings.Contains(h, ".") {
		return true
	}
	return h == "localhost" || strings.HasSuffix(h, ".localhost") ||
		strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") ||
		strings.HasSuffix(h, ".localdomain") || strings.HasSuffix(h, ".lan") ||
		strings.HasSuffix(h, ".home.arpa")
}

// checkURL 校验 URL：仅 http/https；除非 host:port 与 allowed 完全一致，否则拒绝
// localhost / 私网 / 回环 / 链路本地 / 带 zone 的 IP / 单标签内网主机名。
func checkURL(raw, allowed string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, fmt.Errorf("%w: %q", ErrBadURL, raw)
	}
	if allowed != "" && hostPortOf(u) == allowed {
		return u, nil
	}
	h := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if addr, perr := netip.ParseAddr(h); perr == nil {
		if isBlockedAddr(addr) {
			return nil, fmt.Errorf("%w: %s", ErrBlockedHost, h)
		}
		return u, nil
	}
	if isLocalSubtitleHost(h) {
		return nil, fmt.Errorf("%w: %s", ErrBlockedHost, h)
	}
	return u, nil
}

func checkURLWithDNS(ctx context.Context, raw, allowed string) (*url.URL, error) {
	u, err := checkURL(raw, allowed)
	if err != nil {
		return nil, err
	}
	if allowed != "" && hostPortOf(u) == allowed {
		return u, nil
	}
	h := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if _, perr := netip.ParseAddr(h); perr != nil {
		ips, lerr := lookupSubtitleIP(ctx, h)
		if lerr != nil {
			return nil, fmt.Errorf("%w: dns lookup failed for %s: %v", ErrBlockedHost, h, lerr)
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("%w: %s resolved to no address", ErrBlockedHost, h)
		}
		for _, ia := range ips {
			if isBlockedIP(ia.IP) {
				return nil, fmt.Errorf("%w: %s -> %s", ErrBlockedHost, h, ia.IP)
			}
		}
	}
	return u, nil
}

func validateSubtitleProxy(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("subtitle: invalid proxy url: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("subtitle: unsupported proxy scheme %q", u.Scheme)
	}
	if u.Hostname() == "" {
		return nil, errors.New("subtitle: proxy url has no host")
	}
	return u, nil
}

func redactProxyURLString(msg string, pu *url.URL) string {
	if pu == nil || pu.User == nil {
		return msg
	}
	msg = strings.ReplaceAll(msg, pu.String(), pu.Redacted())
	msg = strings.ReplaceAll(msg, pu.User.String()+"@", "***@")
	if pw, ok := pu.User.Password(); ok && pw != "" {
		msg = strings.ReplaceAll(msg, pw, "***")
		msg = strings.ReplaceAll(msg, url.QueryEscape(pw), "***")
	}
	return msg
}

func subtitleEnvProxyFunc() func(*http.Request) (*url.URL, error) {
	fn := httpproxy.FromEnvironment().ProxyFunc()
	return func(req *http.Request) (*url.URL, error) {
		if req == nil || req.URL == nil {
			return nil, nil
		}
		return fn(req.URL)
	}
}

func redactSubtitleProxyErr(msg, proxyURL string, reqURL *url.URL) string {
	if proxyURL != "" {
		if pu, err := url.Parse(proxyURL); err == nil {
			msg = redactProxyURLString(msg, pu)
		}
	} else if reqURL != nil {
		if req, err := http.NewRequest(http.MethodGet, reqURL.String(), nil); err == nil {
			if pu, err := subtitleEnvProxyFunc()(req); err == nil && pu != nil {
				msg = redactProxyURLString(msg, pu)
			}
		}
	}
	return msg
}

type subtitleProxyGuardRT struct {
	base    http.RoundTripper
	proxyFn func(*http.Request) (*url.URL, error)
	allowed string
}

func (rt *subtitleProxyGuardRT) RoundTrip(req *http.Request) (*http.Response, error) {
	if rt.proxyFn != nil {
		pu, err := rt.proxyFn(req)
		if err != nil {
			return nil, err
		}
		if pu != nil {
			if _, err := checkURLWithDNS(req.Context(), req.URL.String(), rt.allowed); err != nil {
				return nil, err
			}
		}
	}
	return rt.base.RoundTrip(req)
}

func (rt *subtitleProxyGuardRT) CloseIdleConnections() {
	if c, ok := rt.base.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// safeHTTPClient 返回带 SSRF 防护的客户端：DialContext 在解析后的 IP 上拒绝
// 回环/私网/链路本地地址，除非 host:port 与 baseURL（或环境代理）一致；走代理（显式或环境变量）时在发送前及重定向时强制执行 fail-closed DNS 校验。
func safeHTTPClient(baseURL string, timeout time.Duration) *http.Client {
	c, _ := safeHTTPClientWithProxy(baseURL, "", timeout)
	return c
}

func safeHTTPClientWithProxy(baseURL, proxyURL string, timeout time.Duration) (*http.Client, error) {
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	allowed := baseHostPort(baseURL)
	trusted := map[string]bool{}
	if allowed != "" {
		trusted[allowed] = true
	}
	envProxy := subtitleEnvProxyFunc()
	proxyFn := envProxy
	if strings.TrimSpace(proxyURL) != "" {
		pu, err := validateSubtitleProxy(proxyURL)
		if err != nil {
			return nil, err
		}
		if pu != nil {
			proxyFn = http.ProxyURL(pu)
			trusted[hostPortOf(pu)] = true
		}
	} else {
		for _, s := range []string{"http://example.com", "https://example.com"} {
			if req, err := http.NewRequest(http.MethodGet, s, nil); err == nil {
				if pu, _ := envProxy(req); pu != nil {
					trusted[hostPortOf(pu)] = true
				}
			}
		}
	}
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy: proxyFn,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			hostTrim := strings.ToLower(strings.TrimSuffix(host, "."))
			if trusted[net.JoinHostPort(hostTrim, port)] {
				return d.DialContext(ctx, network, addr)
			}
			if addrIP, perr := netip.ParseAddr(hostTrim); perr == nil {
				if isBlockedAddr(addrIP) {
					return nil, fmt.Errorf("%w: %s", ErrBlockedHost, hostTrim)
				}
				return d.DialContext(ctx, network, net.JoinHostPort(addrIP.Unmap().String(), port))
			}
			if isLocalSubtitleHost(hostTrim) {
				return nil, fmt.Errorf("%w: %s", ErrBlockedHost, hostTrim)
			}
			ips, err := lookupSubtitleIP(ctx, hostTrim)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("subtitle: no address for %s", hostTrim)
			}
			for _, ip := range ips {
				if isBlockedIP(ip.IP) {
					return nil, fmt.Errorf("%w: %s -> %s", ErrBlockedHost, hostTrim, ip.IP)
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
	guardedRT := &subtitleProxyGuardRT{
		base:    tr,
		proxyFn: proxyFn,
		allowed: allowed,
	}
	return &http.Client{
		Transport: guardedRT,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("subtitle: too many redirects")
			}
			if pu, perr := proxyFn(req); perr != nil {
				return perr
			} else if pu != nil {
				_, err := checkURLWithDNS(req.Context(), req.URL.String(), allowed)
				return err
			}
			_, err := checkURL(req.URL.String(), allowed)
			return err
		},
	}, nil
}

// httpConfig 为各 Provider 共用的网络配置。
type httpConfig struct {
	Client   *http.Client  // 注入的客户端；nil 时使用 safeHTTPClient
	BaseURL  string        // 站点/API 基地址
	ProxyURL string        // 可选代理地址（http/https/socks5）
	MaxBytes int64         // 单次响应最大字节数，默认 MaxSubtitleBytes
	Timeout  time.Duration // 单次请求超时，默认 15s

	mu        sync.Mutex
	safe      *http.Client
	safeProxy string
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

func (c *httpConfig) client() (*http.Client, error) {
	if c.Client != nil {
		return c.Client, nil
	}
	proxy := strings.TrimSpace(c.ProxyURL)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.safe == nil || c.safeProxy != proxy {
		cl, err := safeHTTPClientWithProxy(c.BaseURL, proxy, c.timeout())
		if err != nil {
			return nil, err
		}
		c.safe = cl
		c.safeProxy = proxy
	}
	return c.safe, nil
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

type redactedSentinelErr struct {
	msg    string
	target error
}

func (e redactedSentinelErr) Error() string { return e.msg }
func (e redactedSentinelErr) Unwrap() error { return e.target }

// do 发起请求并返回受限大小的响应体。
func (c *httpConfig) do(ctx context.Context, method, rawURL string, body []byte, headers map[string]string) ([]byte, http.Header, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	var (
		u   *url.URL
		err error
	)
	if strings.TrimSpace(c.ProxyURL) != "" {
		u, err = checkURLWithDNS(ctx, rawURL, baseHostPort(c.BaseURL))
	} else {
		u, err = checkURL(rawURL, baseHostPort(c.BaseURL))
	}
	if err != nil {
		return nil, nil, err
	}
	cl, err := c.client()
	if err != nil {
		return nil, nil, err
	}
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
	resp, err := cl.Do(req)
	if err != nil {
		msg := redactSubtitleProxyErr(err.Error(), c.ProxyURL, u)
		if errors.Is(err, ErrBlockedHost) {
			return nil, nil, redactedSentinelErr{msg: msg, target: ErrBlockedHost}
		}
		return nil, nil, errors.New(msg)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		if detectAntiBotChallenge(snippet) != nil {
			return nil, nil, fmt.Errorf("subtitle: %s %s: HTTP %d: %w", method, u.Host, resp.StatusCode, ErrChallengeRequired)
		}
		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		low := strings.ToLower(strings.TrimSpace(string(snippet)))
		if strings.Contains(ct, "text/html") ||
			strings.HasPrefix(low, "<!doctype") ||
			strings.Contains(low, "<!doctype") ||
			strings.Contains(low, "<html") ||
			strings.Contains(low, "<head") ||
			strings.Contains(low, "<body") ||
			strings.Contains(low, "<script") {
			return nil, nil, fmt.Errorf("subtitle: %s %s: HTTP %d（站点返回错误或拦截页面，请检查网络/代理或站点镜像地址）", method, u.Host, resp.StatusCode)
		}
		summary := strings.TrimSpace(string(snippet))
		if r := []rune(summary); len(r) > 200 {
			summary = string(r[:200]) + "..."
		}
		if summary == "" {
			return nil, nil, fmt.Errorf("subtitle: %s %s: HTTP %d", method, u.Host, resp.StatusCode)
		}
		return nil, nil, fmt.Errorf("subtitle: %s %s: HTTP %d: %s", method, u.Host, resp.StatusCode, summary)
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

// formatFromName 从文件名或 URL 中提取规范格式名（srt / ass / ssa / vtt / zip）。
func formatFromName(name string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		return ""
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	ext := extOf(baseName(s))
	switch ext {
	case ".srt", ".ass", ".ssa", ".vtt", ".zip":
		return strings.TrimPrefix(ext, ".")
	}
	return ""
}

// browserHeaders 返回爬虫类字幕源使用的常规浏览器请求头。
func browserHeaders(referer string) map[string]string {
	h := map[string]string{
		"User-Agent":      browserUserAgent,
		"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Accept-Language": defaultAcceptLanguage,
	}
	if referer != "" {
		h["Referer"] = referer
	}
	return h
}

// detectAntiBotChallenge 检测响应是否包含明确的反爬/验证码拦截页面特征。
// 命中后直接返回 ErrChallengeRequired，绝不尝试绕过。
func detectAntiBotChallenge(body []byte) error {
	if len(body) == 0 {
		return nil
	}
	sample := body
	if len(sample) > 16384 {
		sample = sample[:16384]
	}
	low := strings.ToLower(string(sample))
	markers := []string{
		"cf-challenge",
		"challenge-platform",
		"cf-turnstile",
		"g-recaptcha",
		"h-captcha",
		"hcaptcha.com",
		"verify you are human",
		"checking your browser",
		"just a moment",
		"请输入验证码",
		"人机验证",
		"验证您是人类",
		"请完成安全验证",
		"点击验证",
	}
	for _, m := range markers {
		if strings.Contains(low, m) {
			return ErrChallengeRequired
		}
	}
	return nil
}
