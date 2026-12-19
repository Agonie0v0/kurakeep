package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultDNSLookupTimeout = 3 * time.Second
	defaultMaxRedirects     = 5
)

// LookupNetIP resolves host to IP addresses; overridden in tests to inject deterministic DNS responses.
var LookupNetIP = func(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

var (
	aliyunMetadataIP  = netip.MustParseAddr("100.100.100.200")
	awsIPv6MetadataIP = netip.MustParseAddr("fd00:ec2::254")
)

func lookupIPs(ctx context.Context, host string) ([]netip.Addr, error) {
	fn := LookupNetIP
	if fn == nil {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}
	return fn(ctx, host)
}

// IsCloudMetadataIP reports whether addr is a cloud metadata endpoint, link-local
// unicast/multicast address, unspecified address (0.0.0.0 / ::), or invalid IP.
// Loopback (127.0.0.1 / ::1) and RFC1918 private LAN addresses are explicitly allowed.
func IsCloudMetadataIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	unmapped := addr.Unmap().WithZone("")
	return unmapped.IsLinkLocalUnicast() ||
		unmapped.IsLinkLocalMulticast() ||
		unmapped.IsUnspecified() ||
		unmapped == aliyunMetadataIP ||
		unmapped == awsIPv6MetadataIP
}

func parseIPv4NumberPart(part string) (uint64, bool) {
	if part == "" {
		return 0, false
	}
	base := 10
	digits := part
	if len(part) >= 2 && part[0] == '0' && (part[1] == 'x' || part[1] == 'X') {
		base = 16
		digits = part[2:]
	} else if len(part) > 1 && part[0] == '0' {
		base = 8
		digits = part[1:]
	}
	if digits == "" {
		return 0, false
	}
	for i := 0; i < len(digits); i++ {
		c := digits[i]
		switch base {
		case 8:
			if c < '0' || c > '7' {
				return 0, false
			}
		case 10:
			if c < '0' || c > '9' {
				return 0, false
			}
		case 16:
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return 0, false
			}
		}
	}
	v, err := strconv.ParseUint(digits, base, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// ParseNonStandardIPv4 parses 1/2/3/4-part decimal, octal, or hexadecimal inet_aton IPv4 literals.
func ParseNonStandardIPv4(host string) (netip.Addr, bool) {
	host = strings.TrimSpace(host)
	if host == "" {
		return netip.Addr{}, false
	}
	parts := strings.Split(host, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	vals := make([]uint64, len(parts))
	for i, part := range parts {
		v, ok := parseIPv4NumberPart(part)
		if !ok {
			return netip.Addr{}, false
		}
		vals[i] = v
	}
	var ip32 uint32
	switch len(vals) {
	case 1:
		if vals[0] > 0xFFFFFFFF {
			return netip.Addr{}, false
		}
		ip32 = uint32(vals[0])
	case 2:
		if vals[0] > 0xFF || vals[1] > 0xFFFFFF {
			return netip.Addr{}, false
		}
		ip32 = uint32((vals[0] << 24) | vals[1])
	case 3:
		if vals[0] > 0xFF || vals[1] > 0xFF || vals[2] > 0xFFFF {
			return netip.Addr{}, false
		}
		ip32 = uint32((vals[0] << 24) | (vals[1] << 16) | vals[2])
	case 4:
		if vals[0] > 0xFF || vals[1] > 0xFF || vals[2] > 0xFF || vals[3] > 0xFF {
			return netip.Addr{}, false
		}
		ip32 = uint32((vals[0] << 24) | (vals[1] << 16) | (vals[2] << 8) | vals[3])
	}
	return netip.AddrFrom4([4]byte{
		byte(ip32 >> 24),
		byte(ip32 >> 16),
		byte(ip32 >> 8),
		byte(ip32),
	}), true
}

func normalizeHost(host string) string {
	clean := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if strings.HasPrefix(clean, "[") && strings.HasSuffix(clean, "]") {
		clean = strings.TrimSpace(clean[1 : len(clean)-1])
	}
	return clean
}

// IsCloudMetadataHost reports whether host is a known cloud metadata hostname,
// literal cloud metadata/link-local/unspecified IP, or non-standard IPv4 encoding of one.
func IsCloudMetadataHost(host string) bool {
	clean := normalizeHost(host)
	if clean == "" {
		return false
	}
	if clean == "metadata.google.internal" || strings.HasSuffix(clean, ".metadata.google.internal") {
		return true
	}
	if ip, err := netip.ParseAddr(clean); err == nil {
		return IsCloudMetadataIP(ip)
	}
	if ip, ok := ParseNonStandardIPv4(clean); ok {
		return IsCloudMetadataIP(ip)
	}
	return false
}

// ValidateNoCloudMetadataURL validates that raw is either empty or an http(s) URL
// whose host is not a cloud metadata, link-local, or unspecified address.
func ValidateNoCloudMetadataURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || u == nil {
		return errors.New("目标地址格式无效")
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if (scheme != "http" && scheme != "https") || strings.TrimSpace(u.Hostname()) == "" {
		return errors.New("目标地址无效，需以 http:// 或 https:// 开头并包含主机名")
	}
	if IsCloudMetadataHost(u.Hostname()) {
		return fmt.Errorf("禁止访问云元数据或链路本地地址 (%s)", normalizeHost(u.Hostname()))
	}
	return nil
}

// ValidateNoCloudMetadataURLWithDNS validates raw via ValidateNoCloudMetadataURL and,
// for non-literal domain names, performs a short-timeout DNS preflight check, rejecting
// the URL immediately if any resolved IP matches IsCloudMetadataIP.
func ValidateNoCloudMetadataURLWithDNS(ctx context.Context, raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if err := ValidateNoCloudMetadataURL(trimmed); err != nil {
		return err
	}
	u, err := url.Parse(trimmed)
	if err != nil || u == nil {
		return errors.New("目标地址格式无效")
	}
	cleanHost := normalizeHost(u.Hostname())
	if cleanHost == "" {
		return errors.New("目标地址无效，需以 http:// 或 https:// 开头并包含主机名")
	}
	if _, err := netip.ParseAddr(cleanHost); err == nil {
		return nil
	}
	if _, ok := ParseNonStandardIPv4(cleanHost); ok {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	lookupCtx, cancel := context.WithTimeout(ctx, defaultDNSLookupTimeout)
	defer cancel()
	ips, err := lookupIPs(lookupCtx, cleanHost)
	for _, ip := range ips {
		if IsCloudMetadataIP(ip) {
			return fmt.Errorf("拒绝 DNS 解析至云元数据或链路本地地址 (%s -> %s)", cleanHost, ip.Unmap().WithZone(""))
		}
	}
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

// DialNoCloudMetadataContext resolves address, rejects any cloud metadata/link-local/unspecified
// destination IP before dialing, and pins the connection to the validated IP(s).
func DialNoCloudMetadataContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("无效的目标地址: %w", err)
	}
	cleanHost := normalizeHost(host)
	if cleanHost == "" {
		return nil, errors.New("目标主机名为空")
	}
	if IsCloudMetadataHost(cleanHost) {
		return nil, fmt.Errorf("禁止访问云元数据或链路本地地址 (%s)", cleanHost)
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	if literalIP, parseErr := netip.ParseAddr(cleanHost); parseErr == nil {
		unmapped := literalIP.Unmap()
		if IsCloudMetadataIP(unmapped) {
			return nil, fmt.Errorf("禁止访问云元数据或链路本地地址 (%s)", unmapped)
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(unmapped.String(), port))
	}
	if nonStdIP, ok := ParseNonStandardIPv4(cleanHost); ok {
		if IsCloudMetadataIP(nonStdIP) {
			return nil, fmt.Errorf("禁止访问云元数据或链路本地地址 (%s)", nonStdIP)
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(nonStdIP.String(), port))
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ips, err := lookupIPs(ctx, cleanHost)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("域名未解析出有效 IP (%s)", cleanHost)
	}
	for _, ip := range ips {
		unmapped := ip.Unmap()
		if IsCloudMetadataIP(unmapped) {
			return nil, fmt.Errorf("拒绝 DNS 解析至云元数据或链路本地地址 (%s -> %s)", cleanHost, unmapped.WithZone(""))
		}
	}
	var lastErr error
	for _, ip := range ips {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	return nil, lastErr
}

// CheckNoCloudMetadataRedirect returns an http.Client CheckRedirect callback that caps
// redirects (default 5), blocks redirects to cloud metadata endpoints, and strips sensitive
// headers on cross-host redirects (or HTTPS->HTTP downgrades).
func CheckNoCloudMetadataRedirect(maxRedirects int, stripHeaders ...string) func(req *http.Request, via []*http.Request) error {
	if maxRedirects <= 0 {
		maxRedirects = defaultMaxRedirects
	}
	extra := make([]string, 0, len(stripHeaders))
	for _, h := range stripHeaders {
		if trimmed := strings.TrimSpace(h); trimmed != "" {
			extra = append(extra, trimmed)
		}
	}
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errors.New("重定向次数过多")
		}
		if req == nil || req.URL == nil || strings.TrimSpace(req.URL.String()) == "" {
			return errors.New("重定向目标地址无效")
		}
		if err := ValidateNoCloudMetadataURL(req.URL.String()); err != nil {
			return err
		}
		if len(via) > 0 && via[len(via)-1] != nil && via[len(via)-1].URL != nil {
			prevURL := via[len(via)-1].URL
			crossHost := !strings.EqualFold(prevURL.Host, req.URL.Host)
			schemeDowngrade := strings.EqualFold(prevURL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https")
			if crossHost || schemeDowngrade {
				req.Header.Del("Authorization")
				req.Header.Del("Cookie")
				req.Header.Del("Proxy-Authorization")
				for _, h := range extra {
					req.Header.Del(h)
				}
			}
		}
		return nil
	}
}

type proxyMetadataGuardTransport struct {
	base http.RoundTripper
}

// WrapProxyMetadataGuard wraps a RoundTripper (typically one configured with an HTTP/SOCKS proxy)
// so requests targeting literal/non-standard cloud metadata hosts or domains resolving locally
// to cloud metadata IPs are blocked before being forwarded to the proxy.
func WrapProxyMetadataGuard(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &proxyMetadataGuardTransport{base: base}
}

func (t *proxyMetadataGuardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil || strings.TrimSpace(req.URL.String()) == "" {
		return nil, errors.New("目标地址无效")
	}
	if err := ValidateNoCloudMetadataURLWithDNS(req.Context(), req.URL.String()); err != nil {
		return nil, err
	}
	return t.base.RoundTrip(req)
}

func (t *proxyMetadataGuardTransport) CloseIdleConnections() {
	if ci, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		ci.CloseIdleConnections()
	}
}
