package scraper

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/scraper/merger"
	"github.com/Agonie0v0/kurakeep/internal/scraper/plugins"
	"github.com/Agonie0v0/kurakeep/internal/translator"
)

// Cache aliases CacheStore for shared engine construction helpers.
type Cache = CacheStore

// Option customizes a Config constructed by BuildEngineFromConfig.
type Option func(*Config)

// WithCache sets the CacheStore on the constructed Config.
func WithCache(c Cache) Option {
	return func(cfg *Config) {
		cfg.Cache = c
	}
}

// WithHTTPClient overrides the HTTPClient on the constructed Config.
func WithHTTPClient(hc *http.Client) Option {
	return func(cfg *Config) {
		if hc != nil {
			cfg.HTTPClient = hc
		}
	}
}

// WithTranslator overrides the Translator on the constructed Config.
func WithTranslator(tr merger.Translator) Option {
	return func(cfg *Config) {
		cfg.Translator = tr
	}
}

// WithAllowPrivateImageHosts configures AllowPrivateImageHosts on the constructed Config.
func WithAllowPrivateImageHosts(allow bool) Option {
	return func(cfg *Config) {
		cfg.AllowPrivateImageHosts = allow
	}
}

func extractProviderSettings(cfg config.AppConfig) map[string]ProviderSettings {
	sc := cfg.Scraper
	provs := make(map[string]ProviderSettings, len(sc.Providers)+1)
	for k, p := range sc.Providers {
		up := strings.ToUpper(strings.TrimSpace(k))
		if up == "" {
			continue
		}
		apiSecret := strings.TrimSpace(p.Token)
		if p.Extra != nil {
			if s := strings.TrimSpace(p.Extra["api_secret"]); s != "" {
				apiSecret = s
			}
		}
		apiKey := strings.TrimSpace(p.APIKey)
		if apiKey == "" && up != "FANZA" {
			apiKey = strings.TrimSpace(p.Token)
		}
		provs[up] = ProviderSettings{
			Enabled:      p.Enabled,
			BaseURL:      p.BaseURL,
			APIKey:       apiKey,
			APISecret:    apiSecret,
			UserAgent:    sc.UserAgent,
			Cookie:       p.Cookie,
			TimeoutSec:   p.TimeoutSec,
			RateLimitRPS: p.RateLimitRPS,
			Headers:      maps.Clone(p.Headers),
			Extra:        maps.Clone(p.Extra),
		}
	}
	// Keep TPDB provider synced even if caller mutated cfg.TPDB without re-normalizing.
	if cfg.TPDB.Enabled || strings.TrimSpace(cfg.TPDB.APIKey) != "" {
		tp := provs["TPDB"]
		if !tp.Enabled && cfg.TPDB.Enabled {
			tp.Enabled = true
		}
		if strings.TrimSpace(cfg.TPDB.BaseURL) != "" && (tp.BaseURL == "" || tp.BaseURL == "https://api.theporndb.net") {
			tp.BaseURL = cfg.TPDB.BaseURL
		}
		if strings.TrimSpace(cfg.TPDB.APIKey) != "" && tp.APIKey == "" {
			tp.APIKey = cfg.TPDB.APIKey
		}
		if cfg.TPDB.TimeoutSec > 0 && tp.TimeoutSec <= 0 {
			tp.TimeoutSec = cfg.TPDB.TimeoutSec
		}
		provs["TPDB"] = tp
	}
	return provs
}

func mapCustomPluginsFromConfig(in []config.CustomPluginConfig) []plugins.Config {
	if len(in) == 0 {
		return nil
	}
	out := make([]plugins.Config, 0, len(in))
	for _, pc := range in {
		baseURL := strings.TrimRight(strings.TrimSpace(pc.BaseURL), "/")
		resolveURL := func(raw string) string {
			u := strings.TrimSpace(raw)
			if u != "" && baseURL != "" && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
				return baseURL + "/" + strings.TrimLeft(u, "/")
			}
			return u
		}
		searchURL := resolveURL(pc.URLTemplate)
		detailURL := ""
		resultsPath := ""
		var rules map[string]string
		if len(pc.Rules) > 0 {
			rules = maps.Clone(pc.Rules)
			if u := strings.TrimSpace(rules["search_url"]); u != "" {
				searchURL = resolveURL(u)
			}
			if u := strings.TrimSpace(rules["detail_url"]); u != "" {
				detailURL = resolveURL(u)
			}
			resultsPath = strings.TrimSpace(rules["results_path"])
			delete(rules, "search_url")
			delete(rules, "detail_url")
			delete(rules, "results_path")
			if len(rules) == 0 {
				rules = nil
			}
		}
		out = append(out, plugins.Config{
			ID:             pc.ID,
			Name:           pc.Name,
			Type:           pc.Kind,
			Enabled:        pc.Enabled,
			AllowedDomains: slices.Clone(pc.AllowedDomains),
			SearchURL:      searchURL,
			DetailURL:      detailURL,
			Headers:        maps.Clone(pc.Headers),
			Rules:          rules,
			ResultsPath:    resultsPath,
			Script:         pc.Script,
			TimeoutSec:     pc.TimeoutSec,
			MaxBytes:       pc.MaxBytes,
		})
	}
	return out
}

func cloneFieldPriorities(in map[string][]string) map[string][]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string][]string, len(in))
	for k, v := range in {
		out[k] = slices.Clone(v)
	}
	return out
}

func buildTranslatorWithClient(cfg config.AppConfig, httpClient *http.Client) *translator.Translator {
	tc := cfg.Translator
	if !tc.Enabled {
		return nil
	}
	return translator.New(translator.Options{
		Enabled:            tc.Enabled,
		Provider:           tc.Provider,
		BaseURL:            tc.BaseURL,
		APIKey:             tc.APIKey,
		Model:              tc.Model,
		TargetLang:         tc.TargetLang,
		TranslateTitle:     tc.TranslateTitle,
		TranslateSummary:   tc.TranslateSummary,
		TimeoutSec:         tc.TimeoutSec,
		ProxyURL:           cfg.Scraper.ProxyURL,
		PreserveActors:     tc.PreserveActors,
		Glossary:           maps.Clone(tc.Glossary),
		CustomMethod:       tc.CustomMethod,
		CustomHeaders:      maps.Clone(tc.CustomHeaders),
		CustomBodyTemplate: tc.CustomBodyTemplate,
		CustomResponsePath: tc.CustomResponsePath,
		HTTPClient:         httpClient,
	})
}

// BuildEngineFromConfig builds a *scraper.Engine from AppConfig with optional overrides.
func BuildEngineFromConfig(cfg config.AppConfig, extra ...Option) (*Engine, error) {
	sc := cfg.Scraper
	sCfg := Config{
		TimeoutSec:       sc.TimeoutSec,
		ProxyURL:         sc.ProxyURL,
		UserAgent:        sc.UserAgent,
		CacheTTL:         time.Duration(sc.CacheTTLHours) * time.Hour,
		MaxConcurrency:   sc.MaxConcurrency,
		CooldownSec:      sc.CooldownSec,
		ProviderPriority: slices.Clone(sc.ProviderPriority),
		FieldPriorities:  cloneFieldPriorities(sc.FieldPriorities),
		Providers:        extractProviderSettings(cfg),
		CustomPlugins:    mapCustomPluginsFromConfig(sc.CustomPlugins),
		ActorAliasMap:    maps.Clone(sc.ActorAliasMap),
		ActorBlacklist:   slices.Clone(sc.ActorBlacklist),
		TagAliasMap:      maps.Clone(sc.TagAliasMap),
		TagBlacklist:     slices.Clone(sc.TagBlacklist),
	}
	if cfg.Translator.TimeoutSec > 0 {
		sCfg.TranslateTimeout = time.Duration(cfg.Translator.TimeoutSec) * time.Second
	}
	for _, opt := range extra {
		if opt != nil {
			opt(&sCfg)
		}
	}
	if sCfg.Translator == nil && cfg.Translator.Enabled {
		if sCfg.HTTPClient != nil {
			sCfg.Translator = buildTranslatorWithClient(cfg, sCfg.HTTPClient)
		} else {
			sCfg.Translator = SharedTranslatorForConfig(cfg)
		}
	}
	return New(sCfg)
}

// ---- shared cached factories -------------------------------------------------------------------

const (
	maxSharedEngineEntries     = 32
	maxSharedTranslatorEntries = 32
)

type cacheIdentityKey struct {
	isNil bool
	val   any
}

func cacheKeyFor(cache Cache) (cacheIdentityKey, bool) {
	if cache == nil {
		return cacheIdentityKey{isNil: true}, true
	}
	t := reflect.TypeOf(cache)
	if t == nil || !t.Comparable() {
		return cacheIdentityKey{}, false
	}
	return cacheIdentityKey{val: cache}, true
}

type sharedEngineEntry struct {
	key  cacheIdentityKey
	hash string
	eng  *Engine
	elem *list.Element
}

var sharedEngineStore = struct {
	mu      sync.Mutex
	flight  flightGroup
	entries map[cacheIdentityKey]*sharedEngineEntry
	lru     *list.List
}{
	entries: make(map[cacheIdentityKey]*sharedEngineEntry),
	lru:     list.New(),
}

// SharedEngineForConfig returns a cached *Engine for (cfg, cache), rebuilding and closing idle
// connections on the superseded instance whenever the scraper/translator configuration changes.
func SharedEngineForConfig(cfg config.AppConfig, cache Cache) (*Engine, error) {
	cfgHash := hashScraperFactoryConfig(cfg)
	ck, comparable := cacheKeyFor(cache)
	if !comparable {
		return BuildEngineFromConfig(cfg, WithCache(cache))
	}

	sharedEngineStore.mu.Lock()
	if ent, ok := sharedEngineStore.entries[ck]; ok && ent.hash == cfgHash {
		sharedEngineStore.lru.MoveToFront(ent.elem)
		eng := ent.eng
		sharedEngineStore.mu.Unlock()
		return eng, nil
	}
	sharedEngineStore.mu.Unlock()

	fKey := "nil:" + cfgHash
	if !ck.isNil {
		fKey = fmt.Sprintf("%T:%#v:%s", cache, cache, cfgHash)
	}
	v, err, _ := sharedEngineStore.flight.Do(fKey, func() (any, error) {
		sharedEngineStore.mu.Lock()
		if ent, ok := sharedEngineStore.entries[ck]; ok && ent.hash == cfgHash {
			sharedEngineStore.lru.MoveToFront(ent.elem)
			eng := ent.eng
			sharedEngineStore.mu.Unlock()
			return eng, nil
		}
		sharedEngineStore.mu.Unlock()

		eng, err := BuildEngineFromConfig(cfg, WithCache(cache))
		if err != nil {
			return nil, err
		}

		var toClose []*Engine
		sharedEngineStore.mu.Lock()
		if ent, ok := sharedEngineStore.entries[ck]; ok {
			if ent.hash == cfgHash {
				sharedEngineStore.lru.MoveToFront(ent.elem)
				existing := ent.eng
				sharedEngineStore.mu.Unlock()
				eng.CloseIdleConnections()
				return existing, nil
			}
			if ent.eng != nil {
				toClose = append(toClose, ent.eng)
			}
			ent.hash = cfgHash
			ent.eng = eng
			sharedEngineStore.lru.MoveToFront(ent.elem)
		} else {
			ent := &sharedEngineEntry{key: ck, hash: cfgHash, eng: eng}
			ent.elem = sharedEngineStore.lru.PushFront(ent)
			sharedEngineStore.entries[ck] = ent
			for len(sharedEngineStore.entries) > maxSharedEngineEntries {
				back := sharedEngineStore.lru.Back()
				if back == nil {
					break
				}
				old := back.Value.(*sharedEngineEntry)
				sharedEngineStore.lru.Remove(back)
				delete(sharedEngineStore.entries, old.key)
				if old.eng != nil {
					toClose = append(toClose, old.eng)
				}
			}
		}
		sharedEngineStore.mu.Unlock()

		for _, old := range toClose {
			old.CloseIdleConnections()
		}
		return eng, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*Engine), nil
}

type sharedTranslatorEntry struct {
	hash string
	tr   *translator.Translator
	elem *list.Element
}

var sharedTranslatorStore = struct {
	mu      sync.Mutex
	entries map[string]*sharedTranslatorEntry
	lru     *list.List
}{
	entries: make(map[string]*sharedTranslatorEntry),
	lru:     list.New(),
}

// SharedTranslatorForConfig returns a cached *translator.Translator keyed by translator and proxy config hash.
// Returns nil when translation is disabled.
func SharedTranslatorForConfig(cfg config.AppConfig) *translator.Translator {
	if !cfg.Translator.Enabled {
		return nil
	}
	hash := hashTranslatorFactoryConfig(cfg)

	sharedTranslatorStore.mu.Lock()
	if ent, ok := sharedTranslatorStore.entries[hash]; ok {
		sharedTranslatorStore.lru.MoveToFront(ent.elem)
		tr := ent.tr
		sharedTranslatorStore.mu.Unlock()
		return tr
	}
	sharedTranslatorStore.mu.Unlock()

	tr := buildTranslatorWithClient(cfg, nil)

	sharedTranslatorStore.mu.Lock()
	if ent, ok := sharedTranslatorStore.entries[hash]; ok {
		sharedTranslatorStore.lru.MoveToFront(ent.elem)
		existing := ent.tr
		sharedTranslatorStore.mu.Unlock()
		return existing
	}
	ent := &sharedTranslatorEntry{hash: hash, tr: tr}
	ent.elem = sharedTranslatorStore.lru.PushFront(ent)
	sharedTranslatorStore.entries[hash] = ent
	for len(sharedTranslatorStore.entries) > maxSharedTranslatorEntries {
		back := sharedTranslatorStore.lru.Back()
		if back == nil {
			break
		}
		old := back.Value.(*sharedTranslatorEntry)
		sharedTranslatorStore.lru.Remove(back)
		delete(sharedTranslatorStore.entries, old.keyOrHash())
	}
	sharedTranslatorStore.mu.Unlock()
	return tr
}

func (e *sharedTranslatorEntry) keyOrHash() string { return e.hash }

func normSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	return in
}

func normMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	return in
}

func hashTranslatorFactoryConfig(cfg config.AppConfig) string {
	tc := cfg.Translator
	if !tc.Enabled {
		return ""
	}
	snap := struct {
		Enabled            bool              `json:"enabled"`
		Provider           string            `json:"provider"`
		BaseURL            string            `json:"base_url"`
		APIKey             string            `json:"api_key"`
		Model              string            `json:"model"`
		TargetLang         string            `json:"target_lang"`
		TranslateTitle     bool              `json:"translate_title"`
		TranslateSummary   bool              `json:"translate_summary"`
		TimeoutSec         int               `json:"timeout_sec"`
		ProxyURL           string            `json:"proxy_url"`
		PreserveActors     bool              `json:"preserve_actors"`
		Glossary           map[string]string `json:"glossary,omitempty"`
		CustomMethod       string            `json:"custom_method,omitempty"`
		CustomHeaders      map[string]string `json:"custom_headers,omitempty"`
		CustomBodyTemplate string            `json:"custom_body_template,omitempty"`
		CustomResponsePath string            `json:"custom_response_path,omitempty"`
	}{
		Enabled:            tc.Enabled,
		Provider:           tc.Provider,
		BaseURL:            tc.BaseURL,
		APIKey:             tc.APIKey,
		Model:              tc.Model,
		TargetLang:         tc.TargetLang,
		TranslateTitle:     tc.TranslateTitle,
		TranslateSummary:   tc.TranslateSummary,
		TimeoutSec:         tc.TimeoutSec,
		ProxyURL:           cfg.Scraper.ProxyURL,
		PreserveActors:     tc.PreserveActors,
		Glossary:           normMap(tc.Glossary),
		CustomMethod:       tc.CustomMethod,
		CustomHeaders:      normMap(tc.CustomHeaders),
		CustomBodyTemplate: tc.CustomBodyTemplate,
		CustomResponsePath: tc.CustomResponsePath,
	}
	raw, _ := json.Marshal(snap)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func hashScraperFactoryConfig(cfg config.AppConfig) string {
	sc := cfg.Scraper
	snap := struct {
		TimeoutSec       int                         `json:"timeout_sec"`
		ProxyURL         string                      `json:"proxy_url"`
		UserAgent        string                      `json:"user_agent"`
		CacheTTLHours    int                         `json:"cache_ttl_hours"`
		MaxConcurrency   int                         `json:"max_concurrency"`
		CooldownSec      int                         `json:"cooldown_sec"`
		ProviderPriority []string                    `json:"provider_priority,omitempty"`
		FieldPriorities  map[string][]string         `json:"field_priorities,omitempty"`
		Providers        map[string]ProviderSettings `json:"providers,omitempty"`
		CustomPlugins    []plugins.Config            `json:"custom_plugins,omitempty"`
		ActorAliasMap    map[string]string           `json:"actor_alias_map,omitempty"`
		ActorBlacklist   []string                    `json:"actor_blacklist,omitempty"`
		TagAliasMap      map[string]string           `json:"tag_alias_map,omitempty"`
		TagBlacklist     []string                    `json:"tag_blacklist,omitempty"`
		TranslatorHash   string                      `json:"translator_hash"`
	}{
		TimeoutSec:       sc.TimeoutSec,
		ProxyURL:         sc.ProxyURL,
		UserAgent:        sc.UserAgent,
		CacheTTLHours:    sc.CacheTTLHours,
		MaxConcurrency:   sc.MaxConcurrency,
		CooldownSec:      sc.CooldownSec,
		ProviderPriority: normSlice(sc.ProviderPriority),
		FieldPriorities:  cloneFieldPriorities(sc.FieldPriorities),
		Providers:        extractProviderSettings(cfg),
		CustomPlugins:    mapCustomPluginsFromConfig(sc.CustomPlugins),
		ActorAliasMap:    normMap(sc.ActorAliasMap),
		ActorBlacklist:   normSlice(sc.ActorBlacklist),
		TagAliasMap:      normMap(sc.TagAliasMap),
		TagBlacklist:     normSlice(sc.TagBlacklist),
		TranslatorHash:   hashTranslatorFactoryConfig(cfg),
	}
	raw, _ := json.Marshal(snap)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
