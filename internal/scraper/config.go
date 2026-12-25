// Package scraper is the self-contained multi-source scraping engine.
//
// It is decoupled from internal/config and internal/db: callers pass a plain Config
// and (optionally) a CacheStore backed by the scrape_cache table.
//
//	providers/ built-in providers (FANZA, JAVDB, JAVBUS, AVBASE, FC2, MGS, UNCENSORED, TPDB, STASHDB, LOCAL_NFO)
//	plugins/   sandboxed custom json_rule / script_rule providers
//	merger/    identity verification + per-field priority merge + translation
package scraper

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/scraper/merger"
	"github.com/Agonie0v0/kurakeep/internal/scraper/plugins"
)

// ProviderSettings is the per-provider override block (key = upper-case provider name).
type ProviderSettings struct {
	// Enabled false disables the provider. A provider without an entry in Config.Providers is enabled.
	Enabled        bool
	BaseURL        string
	APIKey         string
	APISecret      string
	UserAgent      string
	Cookie         string
	ProxyURL       string
	Headers        map[string]string
	Language       string
	TimeoutSec     int
	MaxConcurrency int
	CooldownSec    int
	RateLimitRPS   float64
	Extra          map[string]string
}

// CacheStore persists provider search/detail payloads (scrape_cache table).
type CacheStore interface {
	// Get returns the cached payload for (provider, key); ok=false when missing or expired.
	Get(ctx context.Context, provider, key string) (payload []byte, ok bool, err error)
	// Set stores payload for (provider, key) for ttl.
	Set(ctx context.Context, provider, key string, payload []byte, ttl time.Duration) error
}

// Config configures an Engine. Zero values get sane defaults in New.
type Config struct {
	TimeoutSec     int               // per provider operation timeout (default 15)
	ProxyURL       string            // global http/https/socks5 proxy
	UserAgent      string            // global UA override
	Cookie         string            // global Cookie header
	Headers        map[string]string // global extra headers
	CacheTTL       time.Duration     // 0 disables caching even when Cache is set
	MaxConcurrency int               // per-provider concurrent HTTP requests (default 2)
	CooldownSec    int               // circuit-breaker cooldown (default 60)
	FailThreshold  int               // consecutive failures before cooldown (default 3)
	FastWinGrace   time.Duration     // grace after the first valid hit before cancelling slow providers (default 2.5s)
	MaxSources     int               // max providers whose detail is fetched & merged (default 3)

	ProviderPriority []string            // ordered provider names (default: built-in default order)
	FieldPriorities  map[string][]string // per-field provider order
	Providers        map[string]ProviderSettings
	CustomPlugins    []plugins.Config

	ActorAliasMap  map[string]string
	ActorBlacklist []string
	TagAliasMap    map[string]string
	TagBlacklist   []string
	ActressChecker func(string) bool // optional local actress whitelist checker (no network I/O)
	actressSlot    *actressCheckerSlot

	Translator       merger.Translator // optional
	TranslateTimeout time.Duration     // per translation call timeout inside merger (0 = merger default)
	Cache            CacheStore        // optional

	// HTTPClient overrides the base client used for all providers (tests).
	HTTPClient *http.Client
	// AllowPrivateImageHosts disables the SSRF private-address block in FetchImage. Tests / self-hosted only.
	AllowPrivateImageHosts bool
	// ImageMaxBytes caps FetchImage downloads (default 20 MiB).
	ImageMaxBytes int64
}

// DefaultProviderPriority is used when Config.ProviderPriority is empty.
var DefaultProviderPriority = []string{
	"LOCAL_NFO", "JAVDB", "JAVBUS", "AVBASE", "FC2",
	"UNCENSORED", "1PONDO", "CARIBBEANCOM", "HEYZO",
	"FANZA", "MGS", "TPDB", "STASHDB",
}

func (c Config) withDefaults() Config {
	if c.TimeoutSec <= 0 {
		c.TimeoutSec = 15
	}
	if c.MaxConcurrency <= 0 {
		c.MaxConcurrency = 2
	}
	if c.CooldownSec <= 0 {
		c.CooldownSec = 60
	}
	if c.FailThreshold <= 0 {
		c.FailThreshold = 3
	}
	if c.FastWinGrace <= 0 {
		c.FastWinGrace = 2500 * time.Millisecond
	}
	if c.MaxSources <= 0 {
		c.MaxSources = 3
	}
	if c.ImageMaxBytes <= 0 {
		c.ImageMaxBytes = 20 << 20
	}
	if len(c.ProviderPriority) == 0 {
		c.ProviderPriority = append([]string(nil), DefaultProviderPriority...)
	}
	c.actressSlot = &actressCheckerSlot{fn: c.ActressChecker}
	return c
}

type actressCheckerSlot struct {
	mu sync.RWMutex
	fn func(string) bool
}

func (s *actressCheckerSlot) set(fn func(string) bool) {
	s.mu.Lock()
	s.fn = fn
	s.mu.Unlock()
}

func (s *actressCheckerSlot) get() func(string) bool {
	s.mu.RLock()
	fn := s.fn
	s.mu.RUnlock()
	return fn
}

func (c Config) settings(name string) (ProviderSettings, bool) {
	s, ok := c.Providers[strings.ToUpper(name)]
	if !ok {
		for k, v := range c.Providers {
			if strings.EqualFold(k, name) {
				return v, true
			}
		}
	}
	return s, ok
}

// MemoryCache is an in-memory CacheStore (tests, or when no database is wired).
type MemoryCache struct {
	mu    sync.Mutex
	items map[string]memItem
	Now   func() time.Time
}

type memItem struct {
	payload []byte
	expires time.Time
}

func (m *MemoryCache) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// Get implements CacheStore.
func (m *MemoryCache) Get(_ context.Context, provider, key string) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[provider+"\x00"+key]
	if !ok || (!it.expires.IsZero() && m.now().After(it.expires)) {
		return nil, false, nil
	}
	return append([]byte(nil), it.payload...), true, nil
}

// Set implements CacheStore.
func (m *MemoryCache) Set(_ context.Context, provider, key string, payload []byte, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items == nil {
		m.items = map[string]memItem{}
	}
	it := memItem{payload: append([]byte(nil), payload...)}
	if ttl > 0 {
		it.expires = m.now().Add(ttl)
	}
	m.items[provider+"\x00"+key] = it
	return nil
}

// Len reports the number of stored entries (tests).
func (m *MemoryCache) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.items)
}
