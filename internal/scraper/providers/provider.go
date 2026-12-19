// Package providers contains the Provider interface of the scraper
// engine, shared HTTP/HTML helpers, a registry, and the built-in providers
// (FANZA, JAVDB, JAVBUS, AVBASE, FC2, MGS, UNCENSORED, TPDB, STASHDB, LOCAL_NFO).
//
// This package must NOT import internal/scraper (the engine imports it) nor
// internal/config / internal/db.
package providers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/netguard"
)

// DefaultUserAgent is used when Options.UserAgent is empty.
const DefaultUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"

// DefaultMaxBytes caps every response body read by Base.
const DefaultMaxBytes int64 = 4 << 20

// Query carries everything a provider may need to look a work up.
type Query struct {
	Number   string                  // primary number text (as typed / parsed)
	Identity metadata.NumberIdentity // parsed identity (aliases, product id, flags)
	Text     string                  // free text / cleaned filename (TPDB, StashDB)
	Dir      string                  // directory of the media file (LOCAL_NFO)
	Oshash   string                  // StashDB fingerprints
	Phash    string
}

// Terms returns the ordered list of search terms (aliases first, then Number/Text).
func (q Query) Terms() []string {
	var out []string
	out = append(out, q.Identity.QueryAliases...)
	if q.Number != "" {
		out = append(out, q.Number)
	}
	if q.Text != "" {
		out = append(out, q.Text)
	}
	return metadata.UniqueStrings(out)
}

// Doer is the minimal HTTP client contract (satisfied by *http.Client and by the engine's governed client).
type Doer interface {
	Do(req *http.Request) (*http.Response, error)
}

// RequestGate optionally paces/limits outgoing HTTP requests inside a sandboxed provider.
type RequestGate interface {
	Acquire(ctx context.Context) (release func(), err error)
}

// Options configures a provider instance. Every provider honours BaseURL and HTTP so that
// tests can point it at an httptest.Server serving fixtures.
type Options struct {
	BaseURL    string            // overrides the provider default site root
	HTTP       Doer              // nil -> http.Client with 20s timeout
	Governor   RequestGate       // optional concurrency/rate-limit gate inherited from engine
	ProxyURL   string            // optional http/https/socks5 proxy URL
	TimeoutSec int               // optional per-request timeout hint
	UserAgent  string            // overrides DefaultUserAgent
	Cookie     string            // raw Cookie header
	Headers    map[string]string // extra static headers
	APIKey     string            // API key / token (DMM api_id, TPDB, StashDB, ...)
	APISecret  string            // secondary secret (e.g. DMM affiliate_id)
	Language   string            // preferred language hint (ja, zh, en)
	MaxBytes   int64             // response cap; <=0 -> DefaultMaxBytes
	Extra      map[string]string // provider specific knobs
}

// Provider is one scraping source.
type Provider interface {
	// Name is the canonical upper-case provider id (e.g. "FANZA").
	Name() string
	// Search returns candidates for the query. No result must yield (nil, nil), not an error.
	Search(ctx context.Context, q Query) ([]metadata.SearchCandidate, error)
	// GetMovie fetches full metadata for a candidate ID previously returned by Search.
	GetMovie(ctx context.Context, id string) (*metadata.Movie, error)
}

// URLProvider is implemented by providers able to scrape a detail page URL directly.
type URLProvider interface {
	// MatchURL reports whether raw is a detail URL of this provider and returns the id to pass to GetMovie.
	MatchURL(raw string) (id string, ok bool)
}

// ErrProviderSkipped is returned by a provider when it is not applicable to the current
// call context (for example LOCAL_NFO with neither Dir nor configured roots), so callers
// do not treat it as a successful miss or a remote failure.
var ErrProviderSkipped = errors.New("provider skipped")

// HTTPError is returned for non-2xx responses.
type HTTPError struct {
	Status  int
	URL     string
	Snippet string
}

func (e *HTTPError) Error() string {
	if e.Snippet != "" {
		return fmt.Sprintf("HTTP %d %s: %s", e.Status, e.URL, e.Snippet)
	}
	return fmt.Sprintf("HTTP %d %s", e.Status, e.URL)
}

// IsBlocked reports whether err looks like a block / rate limit / geo wall (403/429/451/503).
func IsBlocked(err error) bool {
	var he *HTTPError
	if errors.As(err, &he) {
		return he.Status == 403 || he.Status == 429 || he.Status == 451 || he.Status == 503
	}
	return false
}

// LooksLikeErrorPage inspects a page title/heading and body text for HTTP 200 error,
// maintenance, 404/missing, geo-block, access-denied, or age-gate pages.
func LooksLikeErrorPage(title, bodyText string) error {
	t := strings.ToLower(CleanText(title))
	b := strings.ToLower(CleanText(bodyText))
	if t == "" && b == "" {
		return nil
	}
	snip := FirstNonEmpty(CleanText(title), CleanText(bodyText))
	if len([]rune(snip)) > 120 {
		snip = string([]rune(snip)[:120])
	}

	containsAny := func(s string, subs ...string) bool {
		for _, sub := range subs {
			if strings.Contains(s, sub) {
				return true
			}
		}
		return false
	}

	classify := func(s string, isTitle bool) error {
		if s == "" {
			return nil
		}
		norm := strings.Trim(s, " .!！?？:：-|｜")

		// 1. Service unavailable / maintenance / server errors (503)
		if containsAny(s, "service unavailable", "temporarily unavailable", "503 service", "502 bad gateway", "504 gateway",
			"internal server error", "under maintenance", "site maintenance", "maintenance mode",
			"ただいまメンテナンス", "メンテナンス中", "アクセスが集中", "現在混み合って", "一時的に利用", "しばらくたってから",
			"an error occurred", "unexpected error", "システムエラー", "エラーが発生しました") {
			return &HTTPError{Status: http.StatusServiceUnavailable, Snippet: snip}
		}
		if isTitle {
			switch norm {
			case "maintenance", "error", "server error", "application error", "エラー", "500", "502", "503", "504":
				return &HTTPError{Status: http.StatusServiceUnavailable, Snippet: snip}
			}
			if strings.HasPrefix(norm, "error:") || strings.HasPrefix(norm, "error ") ||
				strings.HasPrefix(norm, "503 ") || strings.HasPrefix(norm, "502 ") || strings.HasPrefix(norm, "504 ") {
				return &HTTPError{Status: http.StatusServiceUnavailable, Snippet: snip}
			}
		}

		// 2. Access denied / geo-block / age-gate (403)
		if containsAny(s, "access denied", "403 forbidden", "just a moment...", "attention required!", "verify you are human",
			"利用いただけません", "お住まいの地域", "日本国内からのみ", "not available in your country", "not available in your region",
			"age verification", "年齢確認", "あなたは18歳以上", "18歳以上ですか") {
			return &HTTPError{Status: http.StatusForbidden, Snippet: snip}
		}
		if isTitle {
			if containsAny(s, "just a moment", "attention required", "age check") {
				return &HTTPError{Status: http.StatusForbidden, Snippet: snip}
			}
			switch norm {
			case "forbidden", "403", "access denied", "age check":
				return &HTTPError{Status: http.StatusForbidden, Snippet: snip}
			}
		}

		// 3. 404 / missing pages
		if containsAny(s, "404 not found", "404 error", "page not found", "file not found", "the requested url was not found",
			"指定されたページが見つかりません", "お探しのページが見つかりません", "お探しのページは", "ページが見つかりません", "お探しの商品") {
			return fmt.Errorf("%s: %w", snip, metadata.ErrNotFound)
		}
		if isTitle {
			switch norm {
			case "404", "not found", "見つかりません", "ページが見つかりません":
				return fmt.Errorf("%s: %w", snip, metadata.ErrNotFound)
			}
			if strings.HasPrefix(norm, "404 ") || strings.HasSuffix(norm, " 404") || strings.Contains(norm, "not found") {
				return fmt.Errorf("%s: %w", snip, metadata.ErrNotFound)
			}
		}
		return nil
	}

	if err := classify(t, true); err != nil {
		return err
	}
	if err := classify(b, false); err != nil {
		return err
	}

	// 4. Japanese generic apology pages ("申し訳ございません")
	if containsAny(t, "申し訳ございません") || containsAny(b, "申し訳ございません") {
		if containsAny(b, "見つかりません", "お探し", "存在しません", "削除") || containsAny(t, "見つかりません", "お探し") {
			return fmt.Errorf("%s: %w", snip, metadata.ErrNotFound)
		}
		if containsAny(b, "利用", "地域", "アクセス") || containsAny(t, "利用", "地域", "アクセス") {
			return &HTTPError{Status: http.StatusForbidden, Snippet: snip}
		}
		return &HTTPError{Status: http.StatusServiceUnavailable, Snippet: snip}
	}

	return nil
}

// Response is a fully buffered HTTP response.
type Response struct {
	Status int
	URL    string // final URL after redirects
	Header http.Header
	Body   []byte
}

// Base provides HTTP plumbing shared by providers.
type Base struct {
	ProviderName string
	Root         string // resolved site root without trailing slash
	Opts         Options
}

// NewBase builds a Base with BaseURL override applied.
func NewBase(name, defaultRoot string, opts Options) *Base {
	root := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if root == "" {
		root = strings.TrimRight(defaultRoot, "/")
	}
	if opts.HTTP == nil {
		var tr *http.Transport
		if dt, ok := http.DefaultTransport.(*http.Transport); ok && dt != nil {
			tr = dt.Clone()
		} else {
			tr = &http.Transport{}
		}
		tr.Proxy = nil
		tr.DialContext = netguard.DialNoCloudMetadataContext
		opts.HTTP = &http.Client{
			Timeout:       20 * time.Second,
			Transport:     tr,
			CheckRedirect: netguard.CheckNoCloudMetadataRedirect(5),
		}
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = DefaultMaxBytes
	}
	return &Base{ProviderName: name, Root: root, Opts: opts}
}

// Name implements Provider.Name.
func (b *Base) Name() string { return b.ProviderName }

// URL joins the site root with a path (or returns an absolute URL untouched).
func (b *Base) URL(pathOrURL string) string {
	if strings.HasPrefix(pathOrURL, "http://") || strings.HasPrefix(pathOrURL, "https://") {
		return pathOrURL
	}
	if !strings.HasPrefix(pathOrURL, "/") {
		pathOrURL = "/" + pathOrURL
	}
	return b.Root + pathOrURL
}

// Abs resolves ref (possibly relative or protocol-relative) against the site root.
func (b *Base) Abs(ref string) string { return AbsURL(b.Root, ref) }

func redactRequestURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "<url>"
	}
	return u.Scheme + "://" + u.Host + u.Path
}

func (b *Base) scrubSecretString(s string) string {
	if s == "" {
		return s
	}
	for _, secret := range []string{b.Opts.APIKey, b.Opts.APISecret, b.Opts.Cookie} {
		if len(secret) >= 3 {
			s = strings.ReplaceAll(s, secret, "***")
			if esc := url.QueryEscape(secret); esc != "" && esc != secret {
				s = strings.ReplaceAll(s, esc, "***")
			}
		}
	}
	if p := strings.TrimSpace(b.Opts.ProxyURL); p != "" {
		if pu, err := url.Parse(p); err == nil && pu.User != nil {
			s = strings.ReplaceAll(s, pu.String(), pu.Redacted())
			s = strings.ReplaceAll(s, pu.User.String()+"@", "***@")
			if pw, ok := pu.User.Password(); ok && pw != "" {
				s = strings.ReplaceAll(s, pw, "***")
				s = strings.ReplaceAll(s, url.QueryEscape(pw), "***")
			}
		}
	}
	return s
}

// Fetch performs a request with provider defaults (UA, cookie, headers) applied.
func (b *Base) Fetch(ctx context.Context, method, rawURL string, body []byte, headers map[string]string) (*Response, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, rd)
	if err != nil {
		return nil, errors.New(b.scrubSecretString(err.Error()))
	}
	ua := b.Opts.UserAgent
	if ua == "" {
		ua = DefaultUserAgent
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/json;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "ja,zh-CN;q=0.9,en;q=0.8")
	if b.Opts.Cookie != "" {
		req.Header.Set("Cookie", b.Opts.Cookie)
	}
	for k, v := range b.Opts.Headers {
		req.Header.Set(k, v)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	safeRawURL := b.scrubSecretString(redactRequestURL(rawURL))
	resp, err := b.Opts.HTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			return nil, fmt.Errorf("%s %s: %s", b.ProviderName, safeRawURL, b.scrubSecretString(ue.Err.Error()))
		}
		return nil, errors.New(b.scrubSecretString(err.Error()))
	}
	defer resp.Body.Close()
	limit := b.Opts.MaxBytes
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s: response exceeds %d bytes", b.ProviderName, limit)
	}
	final := rawURL
	if resp.Request != nil && resp.Request.URL != nil {
		final = resp.Request.URL.String()
	}
	out := &Response{Status: resp.StatusCode, URL: final, Header: resp.Header, Body: data}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return out, fmt.Errorf("%s %s: %w", b.ProviderName, safeRawURL, metadata.ErrNotFound)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snip := strings.TrimSpace(string(data))
		if len(snip) > 160 {
			snip = snip[:160]
		}
		return out, &HTTPError{Status: resp.StatusCode, URL: safeRawURL, Snippet: b.scrubSecretString(snip)}
	}
	return out, nil
}

// Get fetches rawURL and returns the body.
func (b *Base) Get(ctx context.Context, rawURL string, headers map[string]string) ([]byte, error) {
	r, err := b.Fetch(ctx, http.MethodGet, rawURL, nil, headers)
	if err != nil {
		return nil, err
	}
	return r.Body, nil
}

// QueryURL builds root+path with the given query parameters.
func (b *Base) QueryURL(path string, params url.Values) string {
	u := b.URL(path)
	if len(params) == 0 {
		return u
	}
	sep := "?"
	if strings.Contains(u, "?") {
		sep = "&"
	}
	return u + sep + params.Encode()
}

// ---- registry ----------------------------------------------------------------

// Factory builds a provider from options.
type Factory func(opts Options) Provider

var (
	regMu    sync.RWMutex
	registry = map[string]Factory{}
)

// Register adds (or replaces) a provider factory under an upper-cased name. Call from init().
func Register(name string, f Factory) {
	regMu.Lock()
	defer regMu.Unlock()
	registry[strings.ToUpper(strings.TrimSpace(name))] = f
}

// New instantiates a registered provider by (case-insensitive) name.
func New(name string, opts Options) (Provider, bool) {
	regMu.RLock()
	f, ok := registry[strings.ToUpper(strings.TrimSpace(name))]
	regMu.RUnlock()
	if !ok {
		return nil, false
	}
	return f(opts), true
}

// Names lists registered provider names in sorted order.
func Names() []string {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]string, 0, len(registry))
	for k := range registry {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
