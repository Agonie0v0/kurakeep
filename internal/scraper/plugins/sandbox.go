package plugins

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
	"syscall"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
)

// Sentinel errors (wrapped with %w, test with errors.Is).
var (
	ErrNotAllowed   = errors.New("plugins: request not allowed by sandbox")
	ErrRequestLimit = errors.New("plugins: request limit exceeded")
	ErrTooLarge     = errors.New("plugins: response too large")
	ErrStepLimit    = errors.New("plugins: script step limit exceeded")
)

const maxRedirects = 3

// safeError carries an already scrubbed message.
type safeError struct {
	msg string
	err error
}

func (e *safeError) Error() string { return e.msg }
func (e *safeError) Unwrap() error { return e.err }

// ---- allowlist --------------------------------------------------------------

type allowlist struct {
	domains      []string
	allowPrivate bool
}

func notAllowed(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrNotAllowed, fmt.Sprintf(format, a...))
}

func isLocalName(host string) bool {
	if !strings.Contains(host, ".") {
		return true // localhost, intranet single-label names
	}
	for _, s := range []string{".localhost", ".local", ".internal", ".localdomain", ".lan", ".home.arpa"} {
		if strings.HasSuffix(host, s) {
			return true
		}
	}
	return false
}

// lookupIP resolves a host for proxy DNS preflight / custom dial checks (replaceable in tests).
var lookupIP = func(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func isPrivateAddr(a netip.Addr) bool {
	if !a.IsValid() || a.Zone() != "" {
		return true
	}
	a = a.Unmap()
	if a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsInterfaceLocalMulticast() || a.IsMulticast() || a.IsUnspecified() {
		return true
	}
	if a.Is4() {
		b := a.As4()
		if b[0] == 0 || b[0] >= 240 || (b[0] == 100 && b[1]&0xC0 == 64) {
			return true
		}
	}
	return false
}

func isPrivateIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	return isPrivateAddr(a)
}

func newAllowlist(domains []string, allowPrivate bool) (*allowlist, error) {
	if len(domains) == 0 {
		return nil, errors.New("allowed_domains must not be empty")
	}
	a := &allowlist{allowPrivate: allowPrivate}
	for _, raw := range domains {
		d := strings.ToLower(strings.TrimSpace(raw))
		d = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(d, "*."), "."), ".")
		if d == "" {
			return nil, errors.New("allowed_domains contains an empty entry")
		}
		if ip := net.ParseIP(d); ip != nil {
			if isPrivateIP(ip) && !allowPrivate {
				return nil, fmt.Errorf("allowed domain %q is a private address (requires allow_private_hosts)", raw)
			}
		} else {
			if strings.ContainsAny(d, "/:@?#\\ \t*") {
				return nil, fmt.Errorf("allowed domain %q must be a bare host name", raw)
			}
			if isLocalName(d) {
				if !allowPrivate {
					return nil, fmt.Errorf("allowed domain %q is a local name (requires allow_private_hosts)", raw)
				}
			} else {
				labels := strings.Split(d, ".")
				last := labels[len(labels)-1]
				if strings.Trim(last, "0123456789") == "" {
					return nil, fmt.Errorf("allowed domain %q is not a valid host", raw)
				}
			}
		}
		a.domains = append(a.domains, d)
	}
	return a, nil
}

func (a *allowlist) isLiteralMatch(host string) bool {
	if a == nil {
		return false
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, d := range a.domains {
		if host == d {
			return true
		}
	}
	return false
}

// check validates a URL against the sandbox policy. Messages never contain the query string.
func (a *allowlist) check(u *url.URL) error {
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return notAllowed("scheme %q (only http/https)", u.Scheme)
	}
	if u.User != nil {
		return notAllowed("userinfo in URL")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return notAllowed("empty host")
	}
	ip := net.ParseIP(host)
	literal, matched := false, false
	for _, d := range a.domains {
		if host == d {
			literal, matched = true, true
			break
		}
		if ip == nil && strings.HasSuffix(host, "."+d) {
			matched = true
		}
	}
	if !matched {
		return notAllowed("host %q is not in allowed_domains", host)
	}
	private := false
	if ip != nil {
		private = isPrivateIP(ip)
	} else {
		private = isLocalName(host)
	}
	if private && !(a.allowPrivate && literal) {
		return notAllowed("private/local host %q", host)
	}
	return nil
}

func redirectPolicy(a *allowlist) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects {
			return fmt.Errorf("%w: too many redirects (max %d)", ErrNotAllowed, maxRedirects)
		}
		return a.check(req.URL)
	}
}

func validateProxy(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy url: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q (use http, https, socks5)", u.Scheme)
	}
	if u.Hostname() == "" {
		return nil, errors.New("proxy url has no host")
	}
	return u, nil
}

func safeDialControl(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	a, err := netip.ParseAddr(strings.TrimSuffix(host, "."))
	if err != nil || isPrivateAddr(a) {
		return fmt.Errorf("%w: host resolves to a private address", ErrNotAllowed)
	}
	return nil
}

func checkTargetPreflight(ctx context.Context, al *allowlist, u *url.URL) error {
	if u == nil {
		return notAllowed("empty URL")
	}
	if al != nil {
		if err := al.check(u); err != nil {
			return err
		}
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return notAllowed("empty host")
	}
	if al != nil && al.allowPrivate && al.isLiteralMatch(host) {
		return nil
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if isPrivateAddr(a) {
			return notAllowed("private/local host %q", host)
		}
		return nil
	}
	if isLocalName(host) {
		return notAllowed("private/local host %q", host)
	}
	ips, err := lookupIP(ctx, host)
	if err != nil {
		return notAllowed("dns lookup failed for %q: %v", host, err)
	}
	if len(ips) == 0 {
		return notAllowed("host %q resolved to no addresses", host)
	}
	for _, ip := range ips {
		if isPrivateAddr(ip) {
			return notAllowed("host %q resolves to private address %s", host, ip.Unmap())
		}
	}
	return nil
}

func guardedDialContext(al *allowlist, base func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		host = strings.ToLower(strings.TrimSuffix(host, "."))
		if al != nil && al.allowPrivate && al.isLiteralMatch(host) {
			return base(ctx, network, address)
		}
		if a, perr := netip.ParseAddr(host); perr == nil {
			if isPrivateAddr(a) {
				return nil, fmt.Errorf("%w: host resolves to a private address", ErrNotAllowed)
			}
		} else {
			if isLocalName(host) {
				return nil, fmt.Errorf("%w: local host %q", ErrNotAllowed, host)
			}
			ips, lerr := lookupIP(ctx, host)
			if lerr != nil {
				return nil, lerr
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("%w: host %q resolved to no addresses", ErrNotAllowed, host)
			}
			for _, ip := range ips {
				if isPrivateAddr(ip) {
					return nil, fmt.Errorf("%w: host %q resolves to private address %s", ErrNotAllowed, host, ip.Unmap())
				}
			}
		}
		return base(ctx, network, address)
	}
}

type sandboxRT struct {
	al      *allowlist
	proxyFn func(*http.Request) (*url.URL, error)
	proxied http.RoundTripper
	direct  http.RoundTripper
	custom  http.RoundTripper
}

func (rt *sandboxRT) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := rt.al.check(req.URL); err != nil {
		return nil, err
	}
	if rt.custom != nil {
		if err := checkTargetPreflight(req.Context(), rt.al, req.URL); err != nil {
			return nil, err
		}
		return rt.custom.RoundTrip(req)
	}
	if rt.proxyFn != nil {
		pu, err := rt.proxyFn(req)
		if err != nil {
			return nil, err
		}
		if pu != nil {
			if err := checkTargetPreflight(req.Context(), rt.al, req.URL); err != nil {
				return nil, err
			}
			return rt.proxied.RoundTrip(req)
		}
	}
	return rt.direct.RoundTrip(req)
}

func (rt *sandboxRT) CloseIdleConnections() {
	for _, sub := range []http.RoundTripper{rt.proxied, rt.direct, rt.custom} {
		if c, ok := sub.(interface{ CloseIdleConnections() }); ok {
			c.CloseIdleConnections()
		}
	}
}

func cloneProtectedDirectTransport(al *allowlist, base *http.Transport) *http.Transport {
	var tr *http.Transport
	if base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{
			TLSHandshakeTimeout: 10 * time.Second,
			MaxIdleConnsPerHost: 2,
			IdleConnTimeout:     30 * time.Second,
			ForceAttemptHTTP2:   true,
		}
	}
	tr.Proxy = nil
	if tr.DialContext != nil {
		tr.DialContext = guardedDialContext(al, tr.DialContext)
	} else if tr.Dial != nil {
		origDial := tr.Dial
		tr.Dial = nil
		tr.DialContext = guardedDialContext(al, func(_ context.Context, network, addr string) (net.Conn, error) {
			return origDial(network, addr)
		})
	} else if al != nil && al.allowPrivate {
		tr.DialContext = guardedDialContext(al, (&net.Dialer{Timeout: 10 * time.Second}).DialContext)
	} else {
		tr.DialContext = (&net.Dialer{Timeout: 10 * time.Second, Control: safeDialControl}).DialContext
	}
	if tr.DialTLSContext != nil {
		tr.DialTLSContext = guardedDialContext(al, tr.DialTLSContext)
	} else if tr.DialTLS != nil {
		origTLS := tr.DialTLS
		tr.DialTLS = nil
		tr.DialTLSContext = guardedDialContext(al, func(_ context.Context, network, addr string) (net.Conn, error) {
			return origTLS(network, addr)
		})
	}
	return tr
}

func controlledTransport(al *allowlist, base http.RoundTripper, proxyRaw string) http.RoundTripper {
	pu, _ := validateProxy(proxyRaw)
	if base == nil {
		direct := cloneProtectedDirectTransport(al, nil)
		if pu == nil {
			return direct
		}
		proxied := cloneProtectedDirectTransport(al, nil)
		proxied.DialContext = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
		proxied.Proxy = http.ProxyURL(pu)
		return &sandboxRT{al: al, proxyFn: proxied.Proxy, proxied: proxied, direct: direct}
	}
	if tr, ok := base.(*http.Transport); ok && tr != nil {
		direct := cloneProtectedDirectTransport(al, tr)
		proxyFn := tr.Proxy
		if pu != nil {
			proxyFn = http.ProxyURL(pu)
		}
		if proxyFn == nil {
			return direct
		}
		proxied := tr.Clone()
		proxied.Proxy = proxyFn
		return &sandboxRT{al: al, proxyFn: proxyFn, proxied: proxied, direct: direct}
	}
	return &sandboxRT{al: al, custom: base}
}

func defaultClient(al *allowlist, proxyRaw string) *http.Client {
	return &http.Client{Transport: controlledTransport(al, nil, proxyRaw)}
}

// ---- sandbox / session ------------------------------------------------------

type secretPair struct {
	target string
	repl   string
}

type sandbox struct {
	al        *allowlist
	doer      providers.Doer
	gov       providers.RequestGate
	closeIdle func()
	timeout   time.Duration
	total     time.Duration
	maxBytes  int64
	maxReq    int
	method    string
	headers   map[string]string
	ua        string
	secrets   []secretPair
}

func newSandbox(c *compiled, opts providers.Options, vars map[string]string) *sandbox {
	sb := &sandbox{
		al:       c.al,
		gov:      opts.Governor,
		timeout:  c.timeout,
		total:    min(2*c.timeout, MaxTimeoutSec*time.Second),
		maxBytes: c.maxBytes,
		maxReq:   c.maxReq,
		method:   c.method,
	}
	switch d := opts.HTTP.(type) {
	case nil:
		cl := defaultClient(c.al, opts.ProxyURL)
		cl.CheckRedirect = redirectPolicy(c.al)
		sb.doer = cl
		sb.closeIdle = cl.CloseIdleConnections
	case *http.Client:
		cp := *d // never mutate a client shared with the engine
		cp.CheckRedirect = redirectPolicy(c.al)
		cp.Transport = controlledTransport(c.al, d.Transport, opts.ProxyURL)
		sb.doer = &cp
		sb.closeIdle = cp.CloseIdleConnections
	default:
		sb.doer = d // final URL is re-checked after the call
	}
	if pu, err := validateProxy(opts.ProxyURL); err == nil && pu != nil && pu.User != nil {
		sb.addReplacement(pu.String(), pu.Redacted())
		sb.addReplacement(pu.User.String()+"@", "***@")
		if pw, ok := pu.User.Password(); ok && pw != "" {
			sb.addReplacement(pw, "***")
			sb.addReplacement(url.QueryEscape(pw), "***")
		}
	}
	sb.ua = opts.UserAgent
	if sb.ua == "" {
		sb.ua = providers.DefaultUserAgent
	}
	sb.headers = map[string]string{}
	for k, v := range opts.Headers {
		sb.headers[k] = v
		sb.addSecret(v)
	}
	if opts.Cookie != "" {
		sb.headers["Cookie"] = opts.Cookie
		sb.addSecret(opts.Cookie)
	}
	for k, v := range c.cfg.Headers {
		v = renderRaw(v, vars)
		sb.headers[k] = v
		sb.addSecret(v)
	}
	sb.addSecret(opts.APIKey)
	sb.addSecret(opts.APISecret)
	return sb
}

func (sb *sandbox) CloseIdleConnections() {
	if sb != nil && sb.closeIdle != nil {
		sb.closeIdle()
	}
}

func (sb *sandbox) addReplacement(target, repl string) {
	if target != "" {
		sb.secrets = append(sb.secrets, secretPair{target: target, repl: repl})
	}
}

func (sb *sandbox) addSecret(s string) {
	if len(s) >= 3 {
		sb.addReplacement(s, "***")
		if esc := url.QueryEscape(s); esc != "" && esc != s {
			sb.addReplacement(esc, "***")
		}
	}
}

func (sb *sandbox) scrub(s string) string {
	for _, sec := range sb.secrets {
		s = strings.ReplaceAll(s, sec.target, sec.repl)
	}
	return s
}

func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "<url>"
	}
	return u.Scheme + "://" + u.Host + u.Path
}

type session struct {
	sb      *sandbox
	ctx     context.Context
	cancel  context.CancelFunc
	n       int
	lastURL string
}

func (sb *sandbox) newSession(ctx context.Context) *session {
	cctx, cancel := context.WithTimeout(ctx, sb.total)
	return &session{sb: sb, ctx: cctx, cancel: cancel}
}

func (se *session) close() { se.cancel() }

type response struct {
	Status int
	URL    string
	Body   []byte
}

func (se *session) fail(op, rawURL string, err error) error {
	sb := se.sb
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		err = fmt.Errorf("timed out: %w", context.DeadlineExceeded)
	}
	return &safeError{msg: sb.scrub(fmt.Sprintf("%s %s: %v", op, redactURL(rawURL), err)), err: err}
}

// do performs one sandboxed request.
func (se *session) do(method, rawURL, body string) (*response, error) {
	sb := se.sb
	if se.n >= sb.maxReq {
		return nil, fmt.Errorf("%w (max %d)", ErrRequestLimit, sb.maxReq)
	}
	se.n++
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid URL %s", redactURL(rawURL))
	}
	if err := sb.al.check(u); err != nil {
		return nil, err
	}
	rctx, cancel := context.WithTimeout(se.ctx, sb.timeout)
	defer cancel()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(rctx, method, rawURL, rd)
	if err != nil {
		return nil, se.fail(method, rawURL, err)
	}
	req.Header.Set("User-Agent", sb.ua)
	req.Header.Set("Accept", "application/json, text/html;q=0.9, */*;q=0.8")
	for k, v := range sb.headers {
		req.Header.Set(k, v)
	}
	if body != "" && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if sb.gov != nil {
		rel, gerr := sb.gov.Acquire(rctx)
		if gerr != nil {
			return nil, se.fail(method, rawURL, gerr)
		}
		defer rel()
	}
	resp, err := sb.doer.Do(req)
	if err != nil {
		return nil, se.fail(method, rawURL, err)
	}
	defer resp.Body.Close()
	final := rawURL
	if resp.Request != nil && resp.Request.URL != nil {
		if err := sb.al.check(resp.Request.URL); err != nil {
			return nil, err
		}
		final = resp.Request.URL.String()
	}
	if resp.ContentLength > sb.maxBytes {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrTooLarge, redactURL(rawURL), sb.maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, sb.maxBytes+1))
	if err != nil {
		return nil, se.fail(method, rawURL, err)
	}
	if int64(len(data)) > sb.maxBytes {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrTooLarge, redactURL(rawURL), sb.maxBytes)
	}
	se.lastURL = final
	out := &response{Status: resp.StatusCode, URL: final, Body: data}
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return out, &safeError{msg: fmt.Sprintf("%s: HTTP %d", redactURL(rawURL), resp.StatusCode), err: metadata.ErrNotFound}
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		snip := strings.TrimSpace(string(data))
		if len(snip) > 160 {
			snip = snip[:160]
		}
		return out, &providers.HTTPError{Status: resp.StatusCode, URL: redactURL(rawURL), Snippet: sb.scrub(snip)}
	}
	return out, nil
}
