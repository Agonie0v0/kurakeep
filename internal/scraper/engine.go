package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/netguard"
	"github.com/Agonie0v0/kurakeep/internal/scraper/plugins"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
	"github.com/Agonie0v0/kurakeep/internal/scraper/ratelimit"
	"github.com/Agonie0v0/kurakeep/internal/tpdb"
)

// ErrAllProvidersFailed is returned (wrapped) when every queried provider failed (as opposed to "not found").
var ErrAllProvidersFailed = errors.New("scraper: all providers failed")

// ErrNoProviders means the active sources cannot handle this query.
var ErrNoProviders = errors.New("scraper: no applicable providers configured")

// ErrNoURLProvider is returned by ScrapeURL when no provider recognises the URL.
var ErrNoURLProvider = errors.New("scraper: no provider recognises this url")

// ErrUnknownProvider is returned for a provider name that is neither built-in, plugin nor injected.
var ErrUnknownProvider = errors.New("scraper: unknown provider")

// ScrapeOptions tunes a single scrape call (nil is allowed everywhere).
type ScrapeOptions struct {
	Providers    []string        // explicit provider list (overrides Config.ProviderPriority)
	Force        bool            // with Providers: skip the applicability routing
	Dir          string          // media directory (LOCAL_NFO)
	Existing     *metadata.Movie // previously saved metadata (locked fields are preserved)
	LockedFields []string
	Oshash       string // StashDB fingerprints
	Phash        string
	NoCache      bool
	OnlineOnly   bool // exclude local filesystem lookups for the number-only HTTP API
}

func (o *ScrapeOptions) get() ScrapeOptions {
	if o == nil {
		return ScrapeOptions{}
	}
	return *o
}

// Engine is the multi-source scraper. Safe for concurrent use.
type Engine struct {
	cfg    Config
	flight flightGroup
	opFlt  flightGroup

	mu       sync.Mutex
	states   map[string]*pstate
	injected map[string]*pstate
	trs      map[string]http.RoundTripper
}

type pstate struct {
	name    string
	prov    providers.Provider
	br      *breaker
	timeout time.Duration
	// ttlOverride etc. could go here
}

// New builds an Engine. Provider construction is lazy; invalid proxy settings fail fast.
func New(cfg Config) (*Engine, error) {
	cfg = cfg.withDefaults()
	if _, err := validateProxy(cfg.ProxyURL); err != nil {
		return nil, err
	}
	for name, s := range cfg.Providers {
		if _, err := validateProxy(s.ProxyURL); err != nil {
			return nil, fmt.Errorf("provider %s: %w", name, err)
		}
	}
	return &Engine{cfg: cfg, states: map[string]*pstate{}, injected: map[string]*pstate{}, trs: map[string]http.RoundTripper{}}, nil
}

// Register injects a ready-made provider (tests, embedders). It takes part in routing like a plugin.
func (e *Engine) Register(p providers.Provider) {
	name := strings.ToUpper(p.Name())
	st := &pstate{name: name, prov: p, br: e.newBreaker(name), timeout: e.timeoutFor(name)}
	e.mu.Lock()
	e.injected[name] = st
	delete(e.states, name)
	e.mu.Unlock()
}

// Config returns a copy of the effective configuration.
func (e *Engine) Config() Config { return e.cfg }

// CloseIdleConnections closes idle HTTP connections held by the engine's transports.
func (e *Engine) CloseIdleConnections() {
	if e == nil {
		return
	}
	e.mu.Lock()
	trs := make([]http.RoundTripper, 0, len(e.trs))
	for _, tr := range e.trs {
		if tr != nil {
			trs = append(trs, tr)
		}
	}
	states := make([]*pstate, 0, len(e.states)+len(e.injected))
	for _, st := range e.states {
		if st != nil {
			states = append(states, st)
		}
	}
	for _, st := range e.injected {
		if st != nil {
			states = append(states, st)
		}
	}
	e.mu.Unlock()

	for _, tr := range trs {
		if ci, ok := tr.(interface{ CloseIdleConnections() }); ok {
			ci.CloseIdleConnections()
		}
	}
	if e.cfg.HTTPClient != nil {
		e.cfg.HTTPClient.CloseIdleConnections()
	}
	for _, st := range states {
		if c, ok := st.prov.(interface{ CloseIdleConnections() }); ok {
			c.CloseIdleConnections()
		}
	}
}

// ProviderNames lists every provider the engine can instantiate (built-ins, plugins, injected).
func (e *Engine) ProviderNames() []string {
	set := map[string]bool{}
	for _, n := range providers.Names() {
		set[n] = true
	}
	for _, p := range e.cfg.CustomPlugins {
		set[strings.ToUpper(p.ID)] = true
	}
	e.mu.Lock()
	for n := range e.injected {
		set[n] = true
	}
	e.mu.Unlock()
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sortStrings(out)
	return out
}

// Cooldown returns the remaining circuit-breaker cooldown of a provider (0 = healthy).
func (e *Engine) Cooldown(name string) time.Duration {
	e.mu.Lock()
	st := e.states[strings.ToUpper(name)]
	if st == nil {
		st = e.injected[strings.ToUpper(name)]
	}
	e.mu.Unlock()
	if st == nil {
		return 0
	}
	return st.br.remaining()
}

func (e *Engine) newBreaker(name string) *breaker {
	cd := e.cfg.CooldownSec
	if s, ok := e.cfg.settings(name); ok && s.CooldownSec > 0 {
		cd = s.CooldownSec
	}
	return &breaker{threshold: e.cfg.FailThreshold, cooldown: time.Duration(cd) * time.Second}
}

func (e *Engine) timeoutFor(name string) time.Duration {
	t := e.cfg.TimeoutSec
	if s, ok := e.cfg.settings(name); ok && s.TimeoutSec > 0 {
		t = s.TimeoutSec
	}
	return time.Duration(t) * time.Second
}

func (e *Engine) transportFor(proxy string) (http.RoundTripper, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t, ok := e.trs[proxy]; ok {
		return t, nil
	}
	t, err := newTransport(proxy)
	if err != nil {
		return nil, err
	}
	e.trs[proxy] = t
	return t, nil
}

func (e *Engine) optionsFor(name string) (providers.Options, error) {
	s, _ := e.cfg.settings(name)
	timeout := e.timeoutFor(name)
	proxy := firstNonEmpty(s.ProxyURL, e.cfg.ProxyURL)
	var client *http.Client
	if e.cfg.HTTPClient != nil && s.ProxyURL == "" {
		client = e.cfg.HTTPClient
	} else {
		tr, err := e.transportFor(proxy)
		if err != nil {
			return providers.Options{}, err
		}
		client = &http.Client{
			Transport:     tr,
			Timeout:       timeout,
			CheckRedirect: netguard.CheckNoCloudMetadataRedirect(5),
		}
	}
	conc := e.cfg.MaxConcurrency
	if s.MaxConcurrency > 0 {
		conc = s.MaxConcurrency
	}
	headers := map[string]string{}
	for k, v := range e.cfg.Headers {
		headers[k] = v
	}
	for k, v := range s.Headers {
		headers[k] = v
	}
	up := strings.ToUpper(strings.TrimSpace(name))
	if up == tpdb.ProviderName && strings.TrimSpace(s.BaseURL) == "" {
		s.BaseURL = tpdb.DefaultBaseURL
	}
	return providers.Options{
		BaseURL:   s.BaseURL,
		HTTP:      &govDoer{name: up, client: client, lim: make(chan struct{}, conc), rate: ratelimit.Shared(up, s.BaseURL, s.RateLimitRPS), flight: &e.flight, timeout: timeout, proxy: proxy},
		ProxyURL:  proxy,
		UserAgent: firstNonEmpty(s.UserAgent, e.cfg.UserAgent),
		Cookie:    firstNonEmpty(s.Cookie, e.cfg.Cookie),
		Headers:   headers,
		APIKey:    s.APIKey,
		APISecret: s.APISecret,
		Language:  s.Language,
		Extra:     s.Extra,
	}, nil
}

// state returns (building on first use) the runtime state of a provider.
func (e *Engine) state(name string) (*pstate, error) {
	up := strings.ToUpper(strings.TrimSpace(name))
	e.mu.Lock()
	if st, ok := e.injected[up]; ok {
		e.mu.Unlock()
		return st, nil
	}
	if st, ok := e.states[up]; ok {
		e.mu.Unlock()
		return st, nil
	}
	e.mu.Unlock()

	opts, err := e.optionsFor(up)
	if err != nil {
		return nil, err
	}
	var prov providers.Provider
	for _, pc := range e.cfg.CustomPlugins {
		if strings.EqualFold(pc.ID, up) {
			popts := opts
			s, _ := e.cfg.settings(up)
			popts.Governor, _ = opts.HTTP.(providers.RequestGate)
			popts.ProxyURL = firstNonEmpty(s.ProxyURL, e.cfg.ProxyURL)
			popts.TimeoutSec = int(e.timeoutFor(up).Seconds())
			popts.HTTP = nil
			if e.cfg.HTTPClient != nil && s.ProxyURL == "" {
				popts.HTTP = e.cfg.HTTPClient
			}
			p, perr := plugins.New(pc, popts)
			if perr != nil {
				return nil, fmt.Errorf("plugin %s: %w", up, perr)
			}
			prov = p
			break
		}
	}
	if prov == nil {
		p, ok := providers.New(up, opts)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnknownProvider, up)
		}
		prov = p
	}
	st := &pstate{name: up, prov: prov, br: e.newBreaker(up), timeout: e.timeoutFor(up)}
	e.mu.Lock()
	if existing, ok := e.states[up]; ok {
		st = existing
	} else {
		e.states[up] = st
	}
	e.mu.Unlock()
	return st, nil
}

// ---- guarded provider calls (breaker, cache, singleflight, timeout) -----------------------------

func (e *Engine) cacheEnabled(noCache bool, name string) bool {
	return e.cfg.Cache != nil && e.cfg.CacheTTL > 0 && !noCache && name != "LOCAL_NFO"
}

const cacheKeyPrefix = "v202:"

func validCachedCandidates(cands []metadata.SearchCandidate) bool {
	if len(cands) == 0 {
		return false
	}
	for _, c := range cands {
		if strings.TrimSpace(c.ID) == "" && strings.TrimSpace(c.Title) == "" {
			return false
		}
		if providers.LooksLikeErrorPage(c.Title, "") != nil {
			return false
		}
	}
	return true
}

func validCachedMovie(provider string, m metadata.Movie) bool {
	if strings.TrimSpace(m.Title) == "" {
		return false
	}
	if providers.LooksLikeErrorPage(m.Title, m.Summary) != nil {
		return false
	}
	if providers.LooksLikeErrorPage(m.OriginalTitle, m.OriginalSummary) != nil {
		return false
	}
	if strings.EqualFold(provider, "FANZA") || strings.EqualFold(m.Provider, "FANZA") {
		return providers.HasFanzaProductEvidence(m)
	}
	return true
}

func (e *Engine) callSearch(ctx context.Context, st *pstate, q providers.Query, cacheKey string, noCache bool) (cands []metadata.SearchCandidate, cached bool, err error) {
	if !st.br.allow() {
		return nil, false, fmt.Errorf("%w (%s, %s left)", ErrCoolingDown, st.name, st.br.remaining().Round(time.Second))
	}
	settled := false
	defer func() {
		if !settled {
			st.br.cancelProbe()
		}
	}()
	// A filename is not a content identity. Keep both fingerprint types distinct
	// in the persistent cache and the in-flight request key, including empty slots.
	if q.Oshash != "" || q.Phash != "" {
		cacheKey = fmt.Sprintf("fingerprint:%q:%q:%q", cacheKey, q.Oshash, q.Phash)
	}
	storageKey := cacheKeyPrefix + cacheKey
	if e.cacheEnabled(noCache, st.name) {
		if raw, ok, cerr := e.cfg.Cache.Get(ctx, st.name, storageKey); cerr == nil && ok {
			var c []metadata.SearchCandidate
			if json.Unmarshal(raw, &c) == nil && validCachedCandidates(c) {
				st.br.success()
				settled = true
				return c, true, nil
			}
		}
	}
	v, ferr, _ := e.opFlt.Do(st.name+"\x00s\x00"+cacheKey+"\x00"+q.Dir, func() (any, error) {
		octx, cancel := context.WithTimeout(context.WithoutCancel(ctx), st.timeout)
		defer cancel()
		return st.prov.Search(octx, q)
	})
	if ferr != nil {
		if countsAsFailure(ctx, ferr) {
			st.br.failure()
			settled = true
		} else if ctx.Err() == nil {
			st.br.success() // clean "not found" still proves the provider is alive
			settled = true
		}
		return nil, false, ferr
	}
	st.br.success()
	settled = true
	cands, _ = v.([]metadata.SearchCandidate)
	cands = normaliseCandidates(cands, st.name)
	if len(cands) > 0 && e.cacheEnabled(noCache, st.name) && validCachedCandidates(cands) {
		if raw, merr := json.Marshal(cands); merr == nil {
			_ = e.cfg.Cache.Set(ctx, st.name, storageKey, raw, e.cfg.CacheTTL)
		}
	}
	return cands, false, nil
}

func (e *Engine) callDetail(ctx context.Context, st *pstate, id string, noCache bool) (*metadata.Movie, error) {
	if !st.br.allow() {
		return nil, fmt.Errorf("%w (%s, %s left)", ErrCoolingDown, st.name, st.br.remaining().Round(time.Second))
	}
	settled := false
	defer func() {
		if !settled {
			st.br.cancelProbe()
		}
	}()
	key := cacheKeyPrefix + "movie:" + id
	if e.cacheEnabled(noCache, st.name) {
		if raw, ok, cerr := e.cfg.Cache.Get(ctx, st.name, key); cerr == nil && ok {
			var m metadata.Movie
			if json.Unmarshal(raw, &m) == nil && validCachedMovie(st.name, m) {
				st.br.success()
				settled = true
				return &m, nil
			}
		}
	}
	v, ferr, _ := e.opFlt.Do(st.name+"\x00d\x00"+id, func() (any, error) {
		octx, cancel := context.WithTimeout(context.WithoutCancel(ctx), st.timeout)
		defer cancel()
		return st.prov.GetMovie(octx, id)
	})
	if ferr != nil {
		if countsAsFailure(ctx, ferr) {
			st.br.failure()
			settled = true
		} else if ctx.Err() == nil {
			st.br.success()
			settled = true
		}
		return nil, ferr
	}
	mv, _ := v.(*metadata.Movie)
	if mv == nil {
		st.br.success()
		settled = true
		return nil, fmt.Errorf("%s: %w", st.name, metadata.ErrNotFound)
	}
	st.br.success()
	settled = true
	cp := *mv
	if cp.Provider == "" {
		cp.Provider = st.name
	}
	if cp.ID == "" {
		cp.ID = id
	}
	if e.cacheEnabled(noCache, st.name) && validCachedMovie(st.name, cp) {
		if raw, merr := json.Marshal(cp); merr == nil {
			_ = e.cfg.Cache.Set(ctx, st.name, key, raw, e.cfg.CacheTTL)
		}
	}
	return &cp, nil
}

func normaliseCandidates(in []metadata.SearchCandidate, provider string) []metadata.SearchCandidate {
	out := make([]metadata.SearchCandidate, 0, len(in))
	seen := map[string]bool{}
	for _, c := range in {
		if strings.TrimSpace(c.Provider) == "" {
			c.Provider = provider
		}
		key := strings.ToUpper(c.Provider) + "::" + strings.TrimSpace(c.ID)
		if c.ID != "" && seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, c)
	}
	return out
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
