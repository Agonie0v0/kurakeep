// Package ratelimit coordinates provider request budgets across scraper instances.
package ratelimit

import (
	"context"
	"math"
	"net/url"
	"strings"
	"sync"
	"time"
)

type Limiter struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

type key struct {
	provider string
	baseURL  string
	rps      float64
}

var (
	sharedLimitersMu sync.Mutex
	sharedLimiters   = map[key]*Limiter{}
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

// Shared returns the same limiter for matching provider, endpoint and rate.
// A nil limiter allows requests without waiting.
func Shared(provider, baseURL string, rps float64) *Limiter {
	if rps <= 0 || math.IsNaN(rps) || math.IsInf(rps, 0) {
		return nil
	}
	key := key{
		provider: strings.ToUpper(strings.TrimSpace(provider)),
		baseURL:  normalizeLimiterBaseURL(baseURL),
		rps:      rps,
	}
	sharedLimitersMu.Lock()
	defer sharedLimitersMu.Unlock()
	if rl, ok := sharedLimiters[key]; ok {
		return rl
	}
	rl := newLimiter(rps)
	sharedLimiters[key] = rl
	return rl
}

func newLimiter(rps float64) *Limiter {
	if rps <= 0 || math.IsNaN(rps) || math.IsInf(rps, 0) {
		return nil
	}
	iv := time.Duration(float64(time.Second) / rps)
	if iv <= 0 {
		iv = time.Nanosecond
	}
	return &Limiter{interval: iv}
}

func (r *Limiter) Wait(ctx context.Context) error {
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
