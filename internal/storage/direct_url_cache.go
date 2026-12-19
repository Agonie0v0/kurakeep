package storage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultDirectURLCacheMaxEntries = 2048
	defaultDirectURLTTL             = 30 * time.Minute
	minDirectURLTTL                 = 60 * time.Second
	directURLExpiryMargin           = 5 * time.Minute
	directURLHardExpiryBuffer       = 5 * time.Second
	defaultDirectURLLoadTimeout     = 30 * time.Second
)

// DirectURLCacheKey uniquely scopes cached direct URLs by backend, storage instance,
// file identifier, and trimmed User-Agent.
type DirectURLCacheKey struct {
	Backend   string
	Scope     string
	Key       string
	UserAgent string
}

func normalizeDirectURLCacheKey(key DirectURLCacheKey) DirectURLCacheKey {
	return DirectURLCacheKey{
		Backend:   strings.ToLower(strings.TrimSpace(key.Backend)),
		Scope:     strings.TrimSpace(key.Scope),
		Key:       strings.TrimSpace(key.Key),
		UserAgent: strings.TrimSpace(key.UserAgent),
	}
}

// DirectURLCacheStats reports hit/miss counters and active cached entry count.
type DirectURLCacheStats struct {
	Hits   int64 `json:"hits"`
	Misses int64 `json:"misses"`
	Size   int   `json:"size"`
}

type directURLCacheEntry struct {
	result    *DirectURLResult
	expiresAt time.Time
	seq       uint64
}

type directURLInflightCall struct {
	done        chan struct{}
	res         *DirectURLResult
	err         error
	invalidated bool
}

// DirectURLCache provides thread-safe in-memory caching with singleflight deduplication
// for short-lived cloud storage direct download URLs.
type DirectURLCache struct {
	mu           sync.Mutex
	entries      map[DirectURLCacheKey]directURLCacheEntry
	inflight     map[DirectURLCacheKey]*directURLInflightCall
	maxEntries   int
	defaultTTL   time.Duration
	minTTL       time.Duration
	expiryMargin time.Duration
	hits         int64
	misses       int64
	seq          uint64
	now          func() time.Time
}

// NewDirectURLCache constructs a DirectURLCache with production defaults (2048 entries, 30m TTL, 60s min TTL, 5m safety margin).
func NewDirectURLCache() *DirectURLCache {
	return NewDirectURLCacheWithOptions(
		defaultDirectURLCacheMaxEntries,
		defaultDirectURLTTL,
		minDirectURLTTL,
		directURLExpiryMargin,
	)
}

// NewDirectURLCacheWithOptions constructs a DirectURLCache with custom capacity and TTL bounds.
func NewDirectURLCacheWithOptions(maxEntries int, defaultTTL, minTTL, expiryMargin time.Duration) *DirectURLCache {
	if maxEntries <= 0 {
		maxEntries = defaultDirectURLCacheMaxEntries
	}
	if minTTL <= 0 {
		minTTL = minDirectURLTTL
	}
	if defaultTTL <= 0 {
		defaultTTL = defaultDirectURLTTL
	}
	if defaultTTL < minTTL {
		defaultTTL = minTTL
	}
	if expiryMargin < 0 {
		expiryMargin = 0
	}
	return &DirectURLCache{
		entries:      make(map[DirectURLCacheKey]directURLCacheEntry),
		inflight:     make(map[DirectURLCacheKey]*directURLInflightCall),
		maxEntries:   maxEntries,
		defaultTTL:   defaultTTL,
		minTTL:       minTTL,
		expiryMargin: expiryMargin,
		now:          time.Now,
	}
}

func (c *DirectURLCache) currentTime() time.Time {
	if c != nil && c.now != nil {
		return c.now()
	}
	return time.Now()
}

// Resolve returns a cached DirectURLResult or deduplicates concurrent upstream resolution via singleflight.
func (c *DirectURLCache) Resolve(
	ctx context.Context,
	key DirectURLCacheKey,
	loader func(context.Context) (*DirectURLResult, error),
) (*DirectURLResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if loader == nil {
		return nil, errors.New("direct url loader is nil")
	}
	if c == nil {
		res, err := loader(ctx)
		if err != nil {
			return nil, err
		}
		if res == nil || strings.TrimSpace(res.URL) == "" {
			return nil, errors.New("直链解析结果为空")
		}
		return cloneDirectURLResult(res, false), nil
	}

	normKey := normalizeDirectURLCacheKey(key)

	c.mu.Lock()
	now := c.currentTime()
	if entry, ok := c.entries[normKey]; ok {
		if now.Before(entry.expiresAt) {
			c.hits++
			res := cloneDirectURLResult(entry.result, true)
			c.mu.Unlock()
			return res, nil
		}
		delete(c.entries, normKey)
	}

	if call, ok := c.inflight[normKey]; ok {
		c.mu.Unlock()
		select {
		case <-call.done:
			if call.err != nil {
				return nil, call.err
			}
			c.mu.Lock()
			c.hits++
			c.mu.Unlock()
			return cloneDirectURLResult(call.res, true), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	call := &directURLInflightCall{done: make(chan struct{})}
	c.inflight[normKey] = call
	c.misses++
	c.mu.Unlock()

	loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultDirectURLLoadTimeout)
	go func() {
		defer cancel()
		completed := false
		defer func() {
			if r := recover(); r != nil {
				panicErr := fmt.Errorf("direct url loader panic: %v", r)
				c.mu.Lock()
				if c.inflight[normKey] == call {
					delete(c.inflight, normKey)
				}
				call.err = panicErr
				c.mu.Unlock()
				close(call.done)
				return
			}
			if !completed {
				c.mu.Lock()
				if c.inflight[normKey] == call {
					delete(c.inflight, normKey)
				}
				if call.err == nil {
					call.err = errors.New("direct url loader aborted")
				}
				c.mu.Unlock()
				close(call.done)
			}
		}()

		resolved, loadErr := loader(loadCtx)
		if loadErr == nil && (resolved == nil || strings.TrimSpace(resolved.URL) == "") {
			loadErr = errors.New("直链解析结果为空")
		}

		if loadErr != nil {
			c.mu.Lock()
			if c.inflight[normKey] == call {
				delete(c.inflight, normKey)
			}
			call.err = loadErr
			c.mu.Unlock()
			completed = true
			close(call.done)
			return
		}

		stored := cloneDirectURLResult(resolved, false)
		c.mu.Lock()
		storeNow := c.currentTime()
		expiresAt := computeDirectURLExpiry(
			stored.URL,
			stored.ExpiresAt,
			storeNow,
			c.defaultTTL,
			c.minTTL,
			c.expiryMargin,
		)
		if expiresAt.After(storeNow) {
			stored.ExpiresAt = expiresAt.Unix()
		} else {
			stored.ExpiresAt = 0
		}

		if c.inflight[normKey] == call {
			delete(c.inflight, normKey)
		}
		if !call.invalidated && expiresAt.After(storeNow) {
			c.evictIfNeededLocked(storeNow, normKey)
			c.seq++
			c.entries[normKey] = directURLCacheEntry{
				result:    stored,
				expiresAt: expiresAt,
				seq:       c.seq,
			}
		}
		call.res = stored
		c.mu.Unlock()

		completed = true
		close(call.done)
	}()

	select {
	case <-call.done:
		if call.err != nil {
			return nil, call.err
		}
		return cloneDirectURLResult(call.res, false), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// evictIfNeededLocked prunes expired entries and evicts the oldest entry when at capacity.
func (c *DirectURLCache) evictIfNeededLocked(now time.Time, incoming DirectURLCacheKey) {
	c.pruneExpiredLocked(now)
	if _, exists := c.entries[incoming]; exists {
		return
	}
	for len(c.entries) >= c.maxEntries {
		var oldestKey DirectURLCacheKey
		var oldestSeq uint64
		first := true
		for k, e := range c.entries {
			if first || e.seq < oldestSeq {
				oldestKey = k
				oldestSeq = e.seq
				first = false
			}
		}
		if first {
			break
		}
		delete(c.entries, oldestKey)
	}
}

func (c *DirectURLCache) pruneExpiredLocked(now time.Time) {
	for k, e := range c.entries {
		if !now.Before(e.expiresAt) {
			delete(c.entries, k)
		}
	}
}

// Stats returns cache hit/miss counters and the current number of non-expired entries.
func (c *DirectURLCache) Stats() DirectURLCacheStats {
	if c == nil {
		return DirectURLCacheStats{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneExpiredLocked(c.currentTime())
	return DirectURLCacheStats{
		Hits:   c.hits,
		Misses: c.misses,
		Size:   len(c.entries),
	}
}

// InvalidateKey removes a single cached entry and prevents any matching in-flight call from populating it.
func (c *DirectURLCache) InvalidateKey(key DirectURLCacheKey) {
	if c == nil {
		return
	}
	normKey := normalizeDirectURLCacheKey(key)
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, normKey)
	if call, ok := c.inflight[normKey]; ok {
		call.invalidated = true
		delete(c.inflight, normKey)
	}
}

// Invalidate clears all cached entries while preserving hit/miss counters.
func (c *DirectURLCache) Invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.entries)
	for k, call := range c.inflight {
		call.invalidated = true
		delete(c.inflight, k)
	}
}

// Reset clears all cached entries and resets hit/miss counters to zero.
func (c *DirectURLCache) Reset() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.entries)
	for k, call := range c.inflight {
		call.invalidated = true
		delete(c.inflight, k)
	}
	c.hits = 0
	c.misses = 0
}

func parseDirectURLExpiryUnix(raw string) (int64, bool) {
	ts, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, false
	}
	// Accept 10-digit Unix seconds [2001-09-09, 2286-11-20)
	if ts >= 1_000_000_000 && ts < 10_000_000_000 {
		return ts, true
	}
	// Convert 13-digit Unix milliseconds to seconds
	if ts >= 1_000_000_000_000 && ts < 10_000_000_000_000 {
		return ts / 1000, true
	}
	return 0, false
}

func computeDirectURLExpiry(
	rawURL string,
	explicitExpiresAt int64,
	now time.Time,
	defaultTTL, minTTL, margin time.Duration,
) time.Time {
	if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil {
		if rawT := strings.TrimSpace(u.Query().Get("t")); rawT != "" {
			if ts, ok := parseDirectURLExpiryUnix(rawT); ok {
				return clampDirectURLExpiry(time.Unix(ts, 0), now, minTTL, margin)
			}
		}
	}
	if explicitExpiresAt > 0 {
		return clampDirectURLExpiry(time.Unix(explicitExpiresAt, 0), now, minTTL, margin)
	}
	ttl := defaultTTL
	if ttl < minTTL {
		ttl = minTTL
	}
	return now.Add(ttl)
}

func clampDirectURLExpiry(realExpiry, now time.Time, minTTL, margin time.Duration) time.Time {
	hardCap := realExpiry.Add(-directURLHardExpiryBuffer)
	if !hardCap.After(now) {
		return hardCap
	}
	target := realExpiry.Add(-margin)
	if minAt := now.Add(minTTL); target.Before(minAt) {
		target = minAt
	}
	if target.After(hardCap) {
		return hardCap
	}
	return target
}

func cloneDirectURLResult(src *DirectURLResult, cached bool) *DirectURLResult {
	if src == nil {
		return nil
	}
	cp := *src
	cp.Cached = cached
	if src.Headers != nil {
		cp.Headers = maps.Clone(src.Headers)
	}
	return &cp
}
