package plugins

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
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

func isPrivateIP(ip net.IP) bool {
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 0 || ip4[0] >= 240 || (ip4[0] == 100 && ip4[1]&0xC0 == 64) {
			return true
		}
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified()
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

func defaultClient(allowPrivate bool) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second}
	if !allowPrivate {
		d.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			if ip := net.ParseIP(host); ip != nil && isPrivateIP(ip) {
				return fmt.Errorf("%w: host resolves to a private address", ErrNotAllowed)
			}
			return nil
		}
	}
	tr := &http.Transport{
		DialContext:         d.DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		MaxIdleConnsPerHost: 2,
		IdleConnTimeout:     30 * time.Second,
		ForceAttemptHTTP2:   true,
	}
	return &http.Client{Transport: tr}
}

// ---- sandbox / session ------------------------------------------------------

type sandbox struct {
	al       *allowlist
	doer     providers.Doer
	timeout  time.Duration
	total    time.Duration
	maxBytes int64
	maxReq   int
	method   string
	headers  map[string]string
	ua       string
	secrets  []string
}

func newSandbox(c *compiled, opts providers.Options, vars map[string]string) *sandbox {
	sb := &sandbox{al: c.al, timeout: c.timeout, maxBytes: c.maxBytes, maxReq: c.maxReq, method: c.method}
	sb.total = min(2*c.timeout, MaxTimeoutSec*time.Second)
	switch d := opts.HTTP.(type) {
	case nil:
		cl := defaultClient(c.al.allowPrivate)
		cl.CheckRedirect = redirectPolicy(c.al)
		sb.doer = cl
	case *http.Client:
		cp := *d // never mutate a client shared with the engine
		cp.CheckRedirect = redirectPolicy(c.al)
		sb.doer = &cp
	default:
		sb.doer = d // final URL is re-checked after the call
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

func (sb *sandbox) addSecret(s string) {
	if len(s) >= 3 {
		sb.secrets = append(sb.secrets, s)
	}
}

func (sb *sandbox) scrub(s string) string {
	for _, sec := range sb.secrets {
		s = strings.ReplaceAll(s, sec, "***")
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
