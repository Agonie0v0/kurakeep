package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/artwork"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/replacement"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/scraper/merger"
	"github.com/Agonie0v0/kurakeep/internal/scraper/plugins"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
	"github.com/Agonie0v0/kurakeep/internal/translator"
)

// WithScraperFactory overrides how the Engine constructs *scraper.Engine (primarily for tests).
func WithScraperFactory(fn func(config.AppConfig) (*scraper.Engine, error)) Option {
	return func(e *Engine) {
		if fn != nil {
			e.scraperFactory = fn
		}
	}
}

// WithArtworkDownloader overrides the HTTP artwork downloader (primarily for tests).
func WithArtworkDownloader(dl *artwork.Downloader) Option {
	return func(e *Engine) {
		if dl != nil {
			e.artworkDownloader = dl
		}
	}
}

// WithSubtitleRegistry overrides the online subtitle provider registry (primarily for tests).
func WithSubtitleRegistry(reg *subtitle.Registry) Option {
	return func(e *Engine) {
		if reg != nil {
			e.subtitleRegistry = reg
		}
	}
}

type dbScrapeCache struct {
	db *db.DB
}

func (c dbScrapeCache) Get(ctx context.Context, provider, key string) ([]byte, bool, error) {
	if c.db == nil {
		return nil, false, nil
	}
	entry, ok, err := c.db.GetScrapeCache(ctx, provider, key)
	if err != nil || !ok || entry == nil || !entry.Found {
		return nil, false, err
	}
	return []byte(entry.PayloadJSON), true, nil
}

func (c dbScrapeCache) Set(ctx context.Context, provider, key string, payload []byte, ttl time.Duration) error {
	if c.db == nil {
		return nil
	}
	return c.db.SetScrapeCache(ctx, provider, key, string(payload), true, ttl)
}

func buildTranslatorFromConfig(cfg config.AppConfig) *translator.Translator {
	tc := cfg.Translator
	if !tc.Enabled {
		return nil
	}
	return translator.New(translator.Options{
		Enabled:          tc.Enabled,
		Provider:         tc.Provider,
		BaseURL:          tc.BaseURL,
		APIKey:           tc.APIKey,
		Model:            tc.Model,
		TargetLang:       tc.TargetLang,
		TranslateTitle:   tc.TranslateTitle,
		TranslateSummary: tc.TranslateSummary,
		TimeoutSec:       tc.TimeoutSec,
		ProxyURL:         cfg.Scraper.ProxyURL,
		PreserveActors:   tc.PreserveActors,
		Glossary:         tc.Glossary,
	})
}

func mapCustomPlugins(in []config.CustomPluginConfig) []plugins.Config {
	if len(in) == 0 {
		return nil
	}
	out := make([]plugins.Config, 0, len(in))
	for _, pc := range in {
		searchURL := strings.TrimSpace(pc.URLTemplate)
		if searchURL != "" && pc.BaseURL != "" && !strings.HasPrefix(searchURL, "http://") && !strings.HasPrefix(searchURL, "https://") {
			searchURL = strings.TrimRight(strings.TrimSpace(pc.BaseURL), "/") + "/" + strings.TrimLeft(searchURL, "/")
		}
		detailURL := ""
		resultsPath := ""
		if pc.Rules != nil {
			if u := strings.TrimSpace(pc.Rules["search_url"]); u != "" {
				searchURL = u
			}
			if u := strings.TrimSpace(pc.Rules["detail_url"]); u != "" {
				detailURL = u
			}
			resultsPath = strings.TrimSpace(pc.Rules["results_path"])
		}
		out = append(out, plugins.Config{
			ID:             pc.ID,
			Name:           pc.Name,
			Type:           pc.Kind,
			Enabled:        pc.Enabled,
			AllowedDomains: append([]string(nil), pc.AllowedDomains...),
			SearchURL:      searchURL,
			DetailURL:      detailURL,
			Headers:        pc.Headers,
			Rules:          pc.Rules,
			ResultsPath:    resultsPath,
			Script:         pc.Script,
			TimeoutSec:     pc.TimeoutSec,
			MaxBytes:       pc.MaxBytes,
		})
	}
	return out
}

// NewScraperEngine builds a KuraKeep 2.0 *scraper.Engine from AppConfig, wired with
// the SQLite scrape_cache and translator.Translator.
func (e *Engine) NewScraperEngine(cfg config.AppConfig) (*scraper.Engine, error) {
	if e != nil && e.scraperFactory != nil {
		return e.scraperFactory(cfg)
	}
	sc := cfg.Scraper
	provs := make(map[string]scraper.ProviderSettings, len(sc.Providers)+1)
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
		provs[up] = scraper.ProviderSettings{
			Enabled:      p.Enabled,
			BaseURL:      p.BaseURL,
			APIKey:       apiKey,
			APISecret:    apiSecret,
			UserAgent:    sc.UserAgent,
			Cookie:       p.Cookie,
			TimeoutSec:   p.TimeoutSec,
			RateLimitRPS: p.RateLimitRPS,
			Headers:      p.Headers,
			Extra:        p.Extra,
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

	var cache scraper.CacheStore
	if e != nil && e.db != nil {
		cache = dbScrapeCache{db: e.db}
	}
	tr := buildTranslatorFromConfig(cfg)
	var trIface merger.Translator
	if tr != nil {
		trIface = tr
	}

	return scraper.New(scraper.Config{
		TimeoutSec:       sc.TimeoutSec,
		ProxyURL:         sc.ProxyURL,
		UserAgent:        sc.UserAgent,
		CacheTTL:         time.Duration(sc.CacheTTLHours) * time.Hour,
		MaxConcurrency:   sc.MaxConcurrency,
		CooldownSec:      sc.CooldownSec,
		ProviderPriority: sc.ProviderPriority,
		FieldPriorities:  sc.FieldPriorities,
		Providers:        provs,
		CustomPlugins:    mapCustomPlugins(sc.CustomPlugins),
		ActorAliasMap:    sc.ActorAliasMap,
		TagAliasMap:      sc.TagAliasMap,
		TagBlacklist:     sc.TagBlacklist,
		Translator:       trIface,
		Cache:            cache,
	})
}

func countEnabledProviders(cfg config.AppConfig) int {
	seen := make(map[string]bool)
	provs := cfg.Scraper.Providers
	if len(provs) == 0 {
		provs = config.DefaultBuiltinProviders()
	}
	for k, p := range provs {
		if p.Enabled {
			seen[strings.ToUpper(strings.TrimSpace(k))] = true
		}
	}
	for _, cp := range cfg.Scraper.CustomPlugins {
		if cp.Enabled {
			seen[strings.ToUpper(strings.TrimSpace(cp.ID))] = true
		}
	}
	return len(seen)
}

func (e *Engine) buildSubtitleRegistry(cfg config.AppConfig) *subtitle.Registry {
	if e != nil && e.subtitleRegistry != nil {
		return e.subtitleRegistry
	}
	reg := subtitle.NewRegistry()
	provs := cfg.Subtitle.OnlineProviders
	if len(provs) == 0 {
		provs = []string{"opensubtitles", "subtitlecat"}
	}
	for _, p := range provs {
		switch strings.ToLower(strings.TrimSpace(p)) {
		case "opensubtitles":
			reg.Register(subtitle.NewOpenSubtitlesProvider(cfg.Subtitle.OpenSubtitlesAPIKey, ""))
		case "subtitlecat":
			reg.Register(subtitle.NewSubtitleCatProvider(""))
		}
	}
	return reg
}

// NewReplacementService constructs a replacement.Service backed by the Engine's DB store.
func (e *Engine) NewReplacementService(client storage.Client, cfg config.ReplacementConfig) *replacement.Service {
	var store replacement.Store
	if e != nil && e.db != nil {
		store = e.db
	}
	return replacement.New(client, store, cfg)
}

// PreviewReplacement evaluates whether an incoming version should replace an existing library version.
func (e *Engine) PreviewReplacement(ctx context.Context, req replacement.PreviewRequest) (*replacement.Plan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	var client storage.Client
	if cfg.Configured() && e.storageFactory != nil {
		if c, cErr := e.storageFactory(cfg); cErr == nil {
			client = c
			defer closeIfCloser(client)
		}
	}
	svc := e.NewReplacementService(client, cfg.Replacement).WithStorageConfig(cfg)
	return svc.Preview(ctx, req)
}

// ExecuteReplacement moves the replaced version into recycle_dir, installs the incoming version, and persists the recovery manifest.
func (e *Engine) ExecuteReplacement(ctx context.Context, plan *replacement.Plan, mediaItemID int64) (*replacement.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	var out *replacement.Result
	err := e.WithMaintenanceLock(func() error {
		cfg, err := e.db.LoadConfig(ctx)
		if err != nil {
			return err
		}
		if !cfg.Configured() {
			return ErrNotConfigured
		}
		client, err := e.storageFactory(cfg)
		if err != nil {
			return err
		}
		defer closeIfCloser(client)

		svc := e.NewReplacementService(client, cfg.Replacement).WithStorageConfig(cfg)
		svc.Pacer = e.newPacerWithBackoff(ctx, cfg, false, nil)
		res, execErr := svc.Execute(ctx, plan, mediaItemID)
		if execErr != nil {
			return execErr
		}
		out = res
		return nil
	})
	return out, err
}

// RestoreReplacement restores a previously replaced version from recycle_dir using its persisted manifest.
func (e *Engine) RestoreReplacement(ctx context.Context, recordID int64) (*replacement.RestoreResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	var out *replacement.RestoreResult
	err := e.WithMaintenanceLock(func() error {
		cfg, err := e.db.LoadConfig(ctx)
		if err != nil {
			return err
		}
		if !cfg.Configured() {
			return ErrNotConfigured
		}
		client, err := e.storageFactory(cfg)
		if err != nil {
			return err
		}
		defer closeIfCloser(client)

		svc := e.NewReplacementService(client, cfg.Replacement).WithStorageConfig(cfg)
		svc.Pacer = e.newPacerWithBackoff(ctx, cfg, false, nil)
		res, restErr := svc.Restore(ctx, recordID)
		if restErr != nil {
			return restErr
		}
		out = res
		return nil
	})
	return out, err
}

// ListReplacements lists replacement records from the database.
func (e *Engine) ListReplacements(ctx context.Context, status string, mediaItemID int64, limit int) ([]db.ReplacementRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	return e.db.ListReplacementRecords(ctx, status, mediaItemID, limit)
}

// ListOrganizePlans lists persisted organize preview/execution snapshots.
func (e *Engine) ListOrganizePlans(ctx context.Context, runID int64, sourceKey string, limit int) ([]db.OrganizePlanRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	return e.db.ListOrganizePlans(ctx, runID, sourceKey, limit)
}

// ListScrapeJobs lists per-work scrape & asset delivery jobs.
func (e *Engine) ListScrapeJobs(ctx context.Context, status string, limit int) ([]db.ScrapeJob, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	return e.db.ListScrapeJobs(ctx, status, limit)
}

// IsStopRunError reports whether err is a *storage.StopRunError (exported helper for callers).
func IsStopRunError(err error) bool {
	return isStopRunError(err)
}

// FormatScraperInitError wraps scraper engine construction errors cleanly.
func formatScraperInitError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("初始化刮削引擎失败: %w", err)
}
