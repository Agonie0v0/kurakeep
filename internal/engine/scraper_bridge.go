package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/artwork"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/replacement"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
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
	return scraper.SharedTranslatorForConfig(cfg)
}

// NewScraperEngine returns a shared cached *scraper.Engine from AppConfig, wired with
// the SQLite scrape_cache and cached translator.Translator.
func (e *Engine) NewScraperEngine(cfg config.AppConfig) (*scraper.Engine, error) {
	if e != nil && e.scraperFactory != nil {
		return e.scraperFactory(cfg)
	}
	var cache scraper.CacheStore
	if e != nil && e.db != nil && cfg.Scraper.CacheTTLHours > 0 {
		cache = dbScrapeCache{db: e.db}
	}
	return scraper.SharedEngineForConfig(cfg, cache)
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
			op := subtitle.NewOpenSubtitlesProvider(cfg.Subtitle.OpenSubtitlesAPIKey, "")
			op.ProxyURL = cfg.Scraper.ProxyURL
			reg.Register(op)
		case "subtitlecat":
			sc := subtitle.NewSubtitleCatProvider("")
			sc.ProxyURL = cfg.Scraper.ProxyURL
			reg.Register(sc)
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
	var (
		out         *replacement.Result
		refreshCfg  config.AppConfig
		refreshPath string
	)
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
		refreshCfg = cfg
		catID := ""
		if mediaItemID > 0 {
			if mi, gErr := e.db.GetMediaItem(ctx, mediaItemID); gErr == nil && mi != nil {
				catID = strings.TrimSpace(mi.CategoryID)
				if strings.TrimSpace(mi.TargetDir) != "" {
					refreshPath = strings.TrimSpace(mi.TargetDir)
				}
			}
		}
		if refreshPath == "" && plan != nil {
			refreshPath = strings.TrimSpace(plan.TargetDir)
		}
		if cfg.Strm.Enabled && cfg.Strm.SyncOnLifecycle && refreshPath != "" {
			e.syncStrmAfterReplacementExecute(ctx, cfg, client, catID, refreshPath, res)
		}
		return nil
	})
	if err == nil && refreshPath != "" {
		e.scheduleEmbyPathRefresh(refreshCfg, []string{refreshPath})
	}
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
	var (
		out         *replacement.RestoreResult
		refreshCfg  config.AppConfig
		refreshPath string
	)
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

		var manifest replacement.Manifest
		var catID, targetDir string
		if rec, rErr := e.db.GetReplacementRecord(ctx, recordID); rErr == nil && rec != nil {
			_ = json.Unmarshal([]byte(rec.Reason), &manifest)
			targetDir = strings.TrimSpace(manifest.TargetDir)
			if rec.MediaItemID > 0 {
				if mi, gErr := e.db.GetMediaItem(ctx, rec.MediaItemID); gErr == nil && mi != nil {
					catID = strings.TrimSpace(mi.CategoryID)
					if targetDir == "" {
						targetDir = strings.TrimSpace(mi.TargetDir)
					}
				}
			}
		}

		svc := e.NewReplacementService(client, cfg.Replacement).WithStorageConfig(cfg)
		svc.Pacer = e.newPacerWithBackoff(ctx, cfg, false, nil)
		res, restErr := svc.Restore(ctx, recordID)
		if restErr != nil {
			return restErr
		}
		if cfg.Strm.Enabled && cfg.Strm.SyncOnLifecycle && targetDir != "" {
			e.syncStrmAfterReplacementRestore(ctx, cfg, client, catID, targetDir, &manifest, res)
		}
		refreshCfg = cfg
		refreshPath = targetDir
		out = res
		return nil
	})
	if err == nil && refreshPath != "" {
		e.scheduleEmbyPathRefresh(refreshCfg, []string{refreshPath})
	}
	return out, err
}

// PurgeExpiredReplacements removes expired recycle directories for replaced records under retention policy.
func (e *Engine) PurgeExpiredReplacements(ctx context.Context, limit int) (*replacement.PurgeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	var out *replacement.PurgeResult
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
		res, pErr := svc.PurgeExpired(ctx, limit)
		if pErr != nil {
			return pErr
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
