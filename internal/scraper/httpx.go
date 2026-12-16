package scraper

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
)

// ErrCoolingDown is returned (fast) while a provider's circuit breaker is open.
var ErrCoolingDown = errors.New("scraper: provider cooling down after repeated failures")

// ---- singleflight ---------------------------------------------------------------------

type flightCall struct {
	wg  sync.WaitGroup
	val any
	err error
}

// flightGroup deduplicates concurrent calls sharing a key.
type flightGroup struct {
	mu sync.Mutex
	m  map[string]*flightCall
}

// Do runs fn once per in-flight key; followers receive the leader's result (shared=true).
func (g *flightGroup) Do(key string, fn func() (any, error)) (v any, err error, shared bool) {
	g.mu.Lock()
	if g.m == nil {
		g.m = map[string]*flightCall{}
	}
	if c, ok := g.m[key]; ok {
		g.mu.Unlock()
		c.wg.Wait()
		return c.val, c.err, true
	}
	c := &flightCall{}
	c.wg.Add(1)
	g.m[key] = c
	g.mu.Unlock()

	c.val, c.err = fn()
	c.wg.Done()
	g.mu.Lock()
	delete(g.m, key)
	g.mu.Unlock()
	return c.val, c.err, false
}

// ---- circuit breaker --------------------------------------------------------------------

type breaker struct {
	mu        sync.Mutex
	threshold int
	cooldown  time.Duration
	fails     int
	openUntil time.Time
	probing   bool
	now       func() time.Time
}

func (b *breaker) clock() time.Time {
	if b.now != nil {
		return b.now()
	}
	return time.Now()
}

// allow reports whether a call may proceed (half-open lets a single probe through).
func (b *breaker) allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.openUntil.IsZero() {
		return true
	}
	if b.clock().Before(b.openUntil) {
		return false
	}
	if b.probing {
		return false
	}
	b.probing = true
	return true
}

func (b *breaker) success() {
	b.mu.Lock()
	b.fails, b.openUntil, b.probing = 0, time.Time{}, false
	b.mu.Unlock()
}

func (b *breaker) failure() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fails++
	b.probing = false
	if b.fails >= b.threshold {
		b.openUntil = b.clock().Add(b.cooldown)
	}
}

// remaining returns the cooldown time left (0 when closed).
func (b *breaker) remaining() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.openUntil.IsZero() {
		return 0
	}
	if d := b.openUntil.Sub(b.clock()); d > 0 {
		return d
	}
	return 0
}

// countsAsFailure decides whether err should trip the breaker (infrastructure problems only).
func countsAsFailure(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	if errors.Is(err, metadata.ErrNotFound) || errors.Is(err, providers.ErrProviderSkipped) || errors.Is(err, context.Canceled) || errors.Is(err, ErrCoolingDown) {
		return false
	}
	return true
}

// ---- governed HTTP doer --------------------------------------------------------------------

const maxSharedBody = 16 << 20

type sharedResp struct {
	status int
	header http.Header
	body   []byte
	url    *url.URL
}

type rateLimiter struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

type rateLimiterKey struct {
	provider string
	baseURL  string
	rps      float64
}

var (
	sharedLimitersMu sync.Mutex
	sharedLimiters   = map[rateLimiterKey]*rateLimiter{}
)

func normalizeLimiterBaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.TrimRight(trimmed, "/")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String()
}

func sharedRateLimiter(provider, baseURL string, rps float64) *rateLimiter {
	if rps <= 0 || math.IsNaN(rps) || math.IsInf(rps, 0) {
		return nil
	}
	key := rateLimiterKey{
		provider: strings.ToUpper(strings.TrimSpace(provider)),
		baseURL:  normalizeLimiterBaseURL(baseURL),
		rps:      rps,
	}
	sharedLimitersMu.Lock()
	defer sharedLimitersMu.Unlock()
	if rl, ok := sharedLimiters[key]; ok {
		return rl
	}
	rl := newRateLimiter(rps)
	sharedLimiters[key] = rl
	return rl
}

func newRateLimiter(rps float64) *rateLimiter {
	if rps <= 0 || math.IsNaN(rps) || math.IsInf(rps, 0) {
		return nil
	}
	iv := time.Duration(float64(time.Second) / rps)
	if iv <= 0 {
		iv = time.Nanosecond
	}
	return &rateLimiter{interval: iv}
}

func (r *rateLimiter) wait(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	now := time.Now()
	if r.next.IsZero() || !now.Before(r.next) {
		r.next = now.Add(r.interval)
		r.mu.Unlock()
		return nil
	}
	waitFor := r.next.Sub(now)
	r.next = r.next.Add(r.interval)
	r.mu.Unlock()

	t := time.NewTimer(waitFor)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// govDoer is the providers.Doer handed to every provider: per-provider concurrency limiter,
// per-provider rate limiter, singleflight de-duplication of identical GETs and proxy-aware transport.
type govDoer struct {
	name    string
	client  *http.Client
	lim     chan struct{}
	rate    *rateLimiter
	flight  *flightGroup
	timeout time.Duration
}

var _ providers.Doer = (*govDoer)(nil)

func (g *govDoer) Do(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	if req.Method != http.MethodGet || req.Body != nil {
		if err := g.acquire(ctx); err != nil {
			return nil, err
		}
		defer g.release()
		if err := g.rate.wait(ctx); err != nil {
			return nil, err
		}
		return g.client.Do(req)
	}
	key := g.name + "\x00" + flightKey(req)
	v, err, _ := g.flight.Do(key, func() (any, error) {
		// Shared request must not die with one caller's context.
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), g.timeout)
		defer cancel()
		if err := g.acquire(sctx); err != nil {
			return nil, err
		}
		defer g.release()
		if err := g.rate.wait(sctx); err != nil {
			return nil, err
		}
		r2 := req.Clone(sctx)
		resp, err := g.client.Do(r2)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxSharedBody))
		if err != nil {
			return nil, err
		}
		return &sharedResp{status: resp.StatusCode, header: resp.Header.Clone(), body: body, url: resp.Request.URL}, nil
	})
	if err != nil {
		return nil, err
	}
	sr := v.(*sharedResp)
	if cerr := ctx.Err(); cerr != nil {
		return nil, cerr
	}
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", sr.status, http.StatusText(sr.status)),
		StatusCode:    sr.status,
		Header:        sr.header.Clone(),
		Body:          io.NopCloser(bytes.NewReader(sr.body)),
		ContentLength: int64(len(sr.body)),
		Request:       &http.Request{URL: sr.url, Method: req.Method},
	}, nil
}

func (g *govDoer) acquire(ctx context.Context) error {
	select {
	case g.lim <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *govDoer) release() { <-g.lim }

func flightKey(req *http.Request) string {
	var b strings.Builder
	b.WriteString(req.Method)
	b.WriteByte(' ')
	b.WriteString(req.URL.String())
	keys := make([]string, 0, len(req.Header))
	for k := range req.Header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b.WriteByte('|')
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(strings.Join(req.Header[k], ","))
	}
	return b.String()
}

// ---- transports ---------------------------------------------------------------------------------

func baseTransport() *http.Transport {
	if t, ok := http.DefaultTransport.(*http.Transport); ok && t != nil {
		return t.Clone()
	}
	return &http.Transport{}
}

func validateProxy(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("scraper: invalid proxy url: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("scraper: unsupported proxy scheme %q (use http, https, socks5)", u.Scheme)
	}
	if u.Hostname() == "" {
		return nil, errors.New("scraper: proxy url has no host")
	}
	return u, nil
}

func newTransport(proxyRaw string) (*http.Transport, error) {
	tr := baseTransport()
	pu, err := validateProxy(proxyRaw)
	if err != nil {
		return nil, err
	}
	if pu != nil {
		tr.Proxy = http.ProxyURL(pu)
	}
	return tr, nil
}

// redactProxy removes credentials from error text.
func redactProxy(s, proxy string) string {
	if proxy == "" {
		return s
	}
	if u, err := url.Parse(proxy); err == nil && u.User != nil {
		if pw, ok := u.User.Password(); ok && pw != "" {
			s = strings.ReplaceAll(s, pw, "***")
		}
	}
	return s
}
