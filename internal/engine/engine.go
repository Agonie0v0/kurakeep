package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/ai"
	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/emby"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/metatube"
	"github.com/Agonie0v0/kurakeep/internal/notify"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/tpdb"
)

var (
	// ErrAlreadyRunning is returned when triggering an organize run or batch approve while a run is active.
	ErrAlreadyRunning = errors.New("任务正在运行中")
	// ErrNotConfigured is returned when storage credentials or directory routes are incomplete.
	ErrNotConfigured = errors.New("存储后端或收件箱/目标库目录尚未配置完整")
)

// SystemStatus mirrors frontend/src/types/api.ts SystemStatus.
type SystemStatus struct {
	Running          bool   `json:"running"`
	Phase            string `json:"phase"`
	CurrentRunID     int64  `json:"current_run_id"`
	Processed        int    `json:"processed"`
	Total            int    `json:"total"`
	OpsUsed          int    `json:"ops_used"`
	MaxOps           int    `json:"max_ops"`
	DryRun           bool   `json:"dry_run"`
	SchedulerEnabled bool   `json:"scheduler_enabled"`
	NextRunAt        *int64 `json:"next_run_at"`
	LastRunAt        *int64 `json:"last_run_at"`
	LastError        string `json:"last_error"`
	Backend          string `json:"backend"`
	Configured       bool   `json:"configured"`
	MetatubeEnabled  bool   `json:"metatube_enabled"`
}

// SandboxResultItem mirrors frontend/src/types/api.ts SandboxResultItem.
type SandboxResultItem struct {
	Input         string              `json:"input"`
	MediaType     string              `json:"media_type"`
	Number        string              `json:"number,omitempty"`
	Suffix        string              `json:"suffix,omitempty"`
	Part          string              `json:"part,omitempty"`
	HasChineseSub bool                `json:"has_chinese_sub,omitempty"`
	IsUncensored  bool                `json:"is_uncensored,omitempty"`
	Confidence    string              `json:"confidence,omitempty"`
	CleanTitle    string              `json:"clean_title,omitempty"`
	ScrapedTitle  string              `json:"scraped_title,omitempty"`
	Actors        []string            `json:"actors,omitempty"`
	Provider      string              `json:"provider,omitempty"`
	MovieID       string              `json:"movie_id,omitempty"`
	ScrapeError   string              `json:"scrape_error,omitempty"`
	TargetDir     string              `json:"target_dir,omitempty"`
	TargetFile    string              `json:"target_file,omitempty"`
	TargetPath    string              `json:"target_path,omitempty"`
	Message       string              `json:"message,omitempty"`
	Movie         *metatube.MovieInfo `json:"movie,omitempty"`
}

// Option customizes Engine dependencies for testing or embedding.
type Option func(*Engine)

// WithStorageFactory overrides how the Engine constructs storage clients.
func WithStorageFactory(fn func(config.AppConfig) (storage.Client, error)) Option {
	return func(e *Engine) {
		if fn != nil {
			e.storageFactory = fn
		}
	}
}

// WithNowFunc overrides time.Now for deterministic tests.
func WithNowFunc(fn func() time.Time) Option {
	return func(e *Engine) {
		if fn != nil {
			e.nowFn = fn
		}
	}
}

// WithOpDelayOverride overrides the Pacer op delay bounds (primarily for fast deterministic tests).
func WithOpDelayOverride(minDelay, maxDelay time.Duration) Option {
	return func(e *Engine) {
		e.delayOverride = true
		e.delayMin = minDelay
		e.delayMax = maxDelay
	}
}

// WithCoverService overrides the cover generation and cache service.
func WithCoverService(svc *cover.Service) Option {
	return func(e *Engine) {
		if svc != nil {
			e.coverSvc = svc
		}
	}
}

// Engine coordinates inbox scanning, classification, scraping, file organization, review workbench, and scheduling.
type Engine struct {
	db             *db.DB
	hub            *Hub
	coverSvc       *cover.Service
	storageFactory func(config.AppConfig) (storage.Client, error)
	nowFn          func() time.Time
	delayOverride  bool
	delayMin       time.Duration
	delayMax       time.Duration

	runMu   sync.Mutex
	stateMu sync.RWMutex

	running       bool
	phase         string
	currentRunID  int64
	processed     int
	total         int
	opsUsed       int
	maxOps        int
	lastRunAt     *int64
	lastError     string
	nextRunAt     *int64
	cancelCurrent context.CancelFunc

	baseCtx     context.Context
	schedCancel context.CancelFunc
	schedWake   chan struct{}
	schedWG     sync.WaitGroup

	integMu      sync.Mutex
	notifier     *notify.Notifier
	embyClient   *emby.Client
	pollerCancel context.CancelFunc
	pollerDone   chan struct{}
	pollerKey    string
	bgWG         sync.WaitGroup
}

// New constructs an Engine backed by database and SSE hub.
func New(database *db.DB, hub *Hub, opts ...Option) *Engine {
	if hub == nil {
		hub = NewHub()
	}
	coverDir := "./data"
	if database != nil && database.Path() != "" && database.Path() != ":memory:" {
		coverDir = filepath.Dir(database.Path())
	} else {
		coverDir = filepath.Join(os.TempDir(), "kurakeep-covers")
	}
	e := &Engine{
		db:             database,
		hub:            hub,
		coverSvc:       cover.NewService(coverDir),
		storageFactory: storage.NewClientFromConfig,
		nowFn:          time.Now,
		phase:          "idle",
		baseCtx:        context.Background(),
		schedWake:      make(chan struct{}, 1),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(e)
		}
	}
	return e
}

// Hub returns the Engine's SSE event hub.
func (e *Engine) Hub() *Hub {
	return e.hub
}

// CoverService returns the Engine's CN cover service.
func (e *Engine) CoverService() *cover.Service {
	return e.coverSvc
}

// NewStorageClient builds a storage client using the Engine's configured factory.
func (e *Engine) NewStorageClient(cfg config.AppConfig) (storage.Client, error) {
	return e.storageFactory(cfg)
}

// Start launches the background scheduler and SSE heartbeat goroutines.
func (e *Engine) Start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	e.stateMu.Lock()
	if e.schedCancel != nil {
		e.stateMu.Unlock()
		return
	}
	bgCtx, cancel := context.WithCancel(ctx)
	e.baseCtx = bgCtx
	e.schedCancel = cancel
	e.stateMu.Unlock()

	e.schedWG.Add(4)
	go func() {
		defer e.schedWG.Done()
		e.hub.RunHeartbeat(bgCtx, defaultPingInterval)
	}()
	go func() {
		defer e.schedWG.Done()
		e.schedulerLoop(bgCtx)
	}()
	go func() {
		defer e.schedWG.Done()
		e.backupLoop(bgCtx)
	}()
	go func() {
		defer e.schedWG.Done()
		e.deadlinkLoop(bgCtx)
	}()
	if e.db != nil {
		if cfg, err := e.db.LoadConfig(bgCtx); err == nil {
			e.syncIntegrations(cfg)
		}
	}
}

// Stop cancels the scheduler and any in-flight run, waiting for background loops to exit.
func (e *Engine) Stop() {
	e.CancelCurrentRun()
	e.stopPoller()

	e.stateMu.Lock()
	cancel := e.schedCancel
	e.schedCancel = nil
	e.stateMu.Unlock()

	if cancel != nil {
		cancel()
	}
	e.schedWG.Wait()
	e.bgWG.Wait()
}

// NotifyConfigChanged wakes the scheduler to recompute nextRunAt, refreshes integrations, and broadcasts updated status.
func (e *Engine) NotifyConfigChanged() {
	_ = e.ReloadConfigAndNotify(e.effectiveCtx())
	select {
	case e.schedWake <- struct{}{}:
	default:
	}
	e.hub.PublishStatus(e.Status())
}

// Status returns a snapshot of the current engine state combined with persisted config flags.
func (e *Engine) Status() SystemStatus {
	cfg := config.DefaultConfig()
	if e.db != nil {
		if loaded, err := e.db.LoadConfig(context.Background()); err == nil {
			cfg = loaded
		}
	}

	e.stateMu.RLock()
	st := SystemStatus{
		Running:          e.running,
		Phase:            e.phase,
		CurrentRunID:     e.currentRunID,
		Processed:        e.processed,
		Total:            e.total,
		OpsUsed:          e.opsUsed,
		MaxOps:           e.maxOps,
		DryRun:           cfg.Engine.DryRun,
		SchedulerEnabled: cfg.Engine.SchedulerEnabled,
		LastError:        e.lastError,
		Backend:          cfg.Backend,
		Configured:       cfg.Configured(),
		MetatubeEnabled:  cfg.MetaTube.Enabled,
	}
	if e.nextRunAt != nil {
		v := *e.nextRunAt
		st.NextRunAt = &v
	}
	if e.lastRunAt != nil {
		v := *e.lastRunAt
		st.LastRunAt = &v
	}
	if !st.Running && st.MaxOps <= 0 {
		st.MaxOps = cfg.Engine.MaxOpsPerRun
	}
	e.stateMu.RUnlock()

	if st.Phase == "" {
		st.Phase = "idle"
	}
	return st
}

// CancelCurrentRun signals any running organizer task to stop gracefully.
func (e *Engine) CancelCurrentRun() bool {
	e.stateMu.Lock()
	if !e.running || e.cancelCurrent == nil {
		e.stateMu.Unlock()
		return false
	}
	cancel := e.cancelCurrent
	e.phase = "cancelling"
	e.stateMu.Unlock()

	cancel()
	e.hub.PublishStatus(e.Status())
	return true
}

// StartRun validates configuration, creates a RunRecord, and executes the run asynchronously.
func (e *Engine) StartRun(dryRunOverride *bool, trigger string) (int64, error) {
	if !e.runMu.TryLock() {
		return 0, ErrAlreadyRunning
	}

	cfg, err := e.db.LoadConfig(context.Background())
	if err != nil {
		e.runMu.Unlock()
		return 0, err
	}
	if !cfg.Configured() {
		e.runMu.Unlock()
		return 0, ErrNotConfigured
	}

	dryRun := cfg.Engine.DryRun
	if dryRunOverride != nil {
		dryRun = *dryRunOverride
	}
	if strings.TrimSpace(trigger) == "" {
		trigger = "manual"
	}

	rec, err := e.initRunState(cfg, dryRun, trigger)
	if err != nil {
		e.runMu.Unlock()
		return 0, err
	}

	e.stateMu.RLock()
	baseCtx := e.baseCtx
	e.stateMu.RUnlock()
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	runCtx, runCancel := context.WithCancel(baseCtx)
	e.setCancelFunc(runCancel)
	e.hub.PublishStatus(e.Status())

	go func() {
		defer e.runMu.Unlock()
		defer runCancel()
		_ = e.executeRun(runCtx, rec, cfg, dryRun)
	}()

	return rec.ID, nil
}

// RunOnce executes a single organizer pass synchronously and returns the completed RunRecord.
func (e *Engine) RunOnce(ctx context.Context, dryRunOverride *bool, trigger string) (*db.RunRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !e.runMu.TryLock() {
		return nil, ErrAlreadyRunning
	}
	defer e.runMu.Unlock()

	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	if !cfg.Configured() {
		return nil, ErrNotConfigured
	}

	dryRun := cfg.Engine.DryRun
	if dryRunOverride != nil {
		dryRun = *dryRunOverride
	}
	if strings.TrimSpace(trigger) == "" {
		trigger = "manual"
	}

	rec, err := e.initRunState(cfg, dryRun, trigger)
	if err != nil {
		return nil, err
	}

	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()
	e.setCancelFunc(runCancel)
	e.hub.PublishStatus(e.Status())

	runErr := e.executeRun(runCtx, rec, cfg, dryRun)
	return rec, runErr
}

func (e *Engine) initRunState(cfg config.AppConfig, dryRun bool, trigger string) (*db.RunRecord, error) {
	mode := "live"
	if dryRun {
		mode = "dry_run"
	}
	rec := &db.RunRecord{
		Mode:      mode,
		Trigger:   trigger,
		Status:    "running",
		StartedAt: e.nowFn().Unix(),
	}
	if err := e.db.CreateRun(context.Background(), rec); err != nil {
		return nil, err
	}

	e.stateMu.Lock()
	e.running = true
	e.phase = "scanning"
	e.currentRunID = rec.ID
	e.processed = 0
	e.total = 0
	e.opsUsed = 0
	e.maxOps = cfg.Engine.MaxOpsPerRun
	e.lastError = ""
	e.stateMu.Unlock()

	return rec, nil
}

func (e *Engine) setCancelFunc(cancel context.CancelFunc) {
	e.stateMu.Lock()
	e.cancelCurrent = cancel
	e.stateMu.Unlock()
}

func (e *Engine) updateRunProgress(phase string, processed, total int) {
	e.stateMu.Lock()
	if phase != "" && e.phase != "cancelling" {
		e.phase = phase
	}
	if processed >= 0 {
		e.processed = processed
	}
	if total >= 0 {
		e.total = total
	}
	e.stateMu.Unlock()
	e.hub.PublishStatus(e.Status())
}

func (e *Engine) updateOps(ops, maxOps int) {
	e.stateMu.Lock()
	e.opsUsed = ops
	if maxOps > 0 {
		e.maxOps = maxOps
	}
	e.stateMu.Unlock()
	e.hub.PublishStatus(e.Status())
}

func (e *Engine) newPacer(cfg config.EngineConfig, dryRun bool, onOp func(ops, maxOps int, what string, sleeping bool)) *storage.Pacer {
	p := storage.NewPacerFromConfig(cfg, dryRun, onOp)
	if e.delayOverride {
		p.DelayMin = e.delayMin
		p.DelayMax = e.delayMax
	}
	return p
}

func (e *Engine) finishRunState(rec *db.RunRecord, errMsg string) {
	nowUnix := e.nowFn().Unix()
	e.stateMu.Lock()
	e.running = false
	e.phase = "idle"
	e.currentRunID = 0
	e.cancelCurrent = nil
	e.lastRunAt = &nowUnix
	if errMsg != "" {
		e.lastError = errMsg
	}
	e.stateMu.Unlock()

	rec.FinishedAt = nowUnix
	_ = e.db.UpdateRun(context.Background(), rec)
	e.hub.PublishStatus(e.Status())
}

type inboxWorkItem struct {
	entry     storage.Entry
	inboxRef  string
	inboxID   string
	routeHint string
}

func (e *Engine) executeRun(ctx context.Context, rec *db.RunRecord, cfg config.AppConfig, dryRun bool) error {
	var finalErr error
	var errMsg string

	e.logf("INFO", "engine", rec.ID, "开始执行整理任务 (mode=%s, trigger=%s, backend=%s)", rec.Mode, rec.Trigger, cfg.Backend)

	client, err := e.storageFactory(cfg)
	if err != nil {
		errMsg = err.Error()
		rec.Status = "failed"
		rec.ErrorMsg = errMsg
		e.logf("ERROR", "engine", rec.ID, "初始化存储客户端失败: %s", errMsg)
		e.finishRunState(rec, errMsg)
		e.notifyRunErrorAsync(cfg, rec, errMsg)
		return err
	}
	defer closeIfCloser(client)

	mtClient := metatube.NewClientFromConfig(cfg.MetaTube)
	advisor := ai.NewAdvisorFromConfig(cfg.Ai)
	aliases := e.loadTitleAliases(ctx)
	var liveIngested []db.HistoryItem
	pacer := e.newPacerWithBackoff(ctx, cfg, dryRun, func(ops, maxOps int, what string, sleeping bool) {
		e.updateOps(ops, maxOps)
		if sleeping {
			e.logf("DEBUG", "pacer", rec.ID, "[%d/%d] %s (限速冷却)", ops, maxOps, what)
		} else {
			e.logf("DEBUG", "pacer", rec.ID, "[%d/%d] %s", ops, maxOps, what)
		}
	})

	libDirIDs := make(map[string]string)
	libDirErrs := make(map[string]error)
	resolveCategoryLibID := func(mediaType string) (string, error) {
		norm := strings.ToLower(strings.TrimSpace(mediaType))
		if norm == "" {
			return "", nil
		}
		if id, ok := libDirIDs[norm]; ok {
			return id, nil
		}
		if cachedErr, ok := libDirErrs[norm]; ok {
			return "", cachedErr
		}
		cat, ok := cfg.CategoryByID(norm)
		if !ok {
			cat = synthesizeFallbackCategory(norm, cfg)
		}
		ref := categoryLibraryDirFallback(cfg, cat)
		if ref == "" {
			libDirIDs[norm] = ""
			return "", nil
		}
		id, resolveErr := client.ResolveDir(ctx, ref)
		if resolveErr != nil {
			libDirErrs[norm] = resolveErr
			return "", resolveErr
		}
		libDirIDs[norm] = id
		return id, nil
	}

	workItems, reserved, err := e.collectInboxWorkItemsWithReserved(ctx, client, cfg, cfg.Engine.MaxItemsPerRun)
	if err != nil {
		return e.abortRun(ctx, rec, pacer, advisor, err)
	}

	backend := effectiveBackendName(cfg, client)
	rec.EntriesTotal = len(workItems)
	e.updateRunProgress("scanning", 0, len(workItems))
	e.logf("INFO", "engine", rec.ID, "扫描完成，共发现 %d 个待处理条目", len(workItems))

	for idx, item := range workItems {
		if ctx.Err() != nil {
			finalErr = e.abortRun(ctx, rec, pacer, advisor, &storage.StopRunError{Message: "任务已取消", Err: ctx.Err()})
			return finalErr
		}

		e.updateRunProgress("scanning", idx, len(workItems))
		files, err := storage.CollectResourceExcluding(ctx, client, item.entry, storage.DefaultMaxCollectDepth, reserved)
		if err != nil {
			return e.abortRun(ctx, rec, pacer, advisor, err)
		}

		if settled, msg := e.checkSettling(item.entry, files, cfg.Engine.SettleMinutes); !settled {
			rec.SkippedCount++
			_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
				RunID:        rec.ID,
				Ts:           e.nowFn().Unix(),
				DryRun:       dryRun,
				MediaType:    item.routeHint,
				Action:       "skipped_settling",
				OriginalName: item.entry.Name,
				SourcePath:   joinDisplayPath(item.inboxRef, item.entry.Name),
				Message:      msg,
			})
			e.logf("INFO", "engine", rec.ID, "%s: %s", msg, item.entry.Name)
			e.updateRunProgress("scanning", idx+1, len(workItems))
			continue
		}

		if item.routeHint == "mixed" || strings.EqualFold(cfg.CategoryPipeline(item.routeHint), config.PipelineScrape) {
			e.updateRunProgress("scraping", idx, len(workItems))
		} else {
			e.updateRunProgress("organizing", idx, len(workItems))
		}

		plan, err := buildResourcePlan(ctx, item.entry, files, item.routeHint, cfg, mtClient, advisor, planOptions{
			LiveScrape:     true,
			AllowAI:        true,
			Aliases:        aliases,
			TrackAliasHits: !dryRun,
			IncrementHit: func(pattern string) {
				if e.db != nil {
					_ = e.db.IncrementAliasHits(context.Background(), pattern)
				}
			},
			SourceParentID: item.inboxID,
		})
		if err != nil {
			return e.abortRun(ctx, rec, pacer, advisor, err)
		}

		// Hold ambiguous mixed-inbox entries for manual category assignment in workbench.
		if plan.NeedsReview {
			normID := normalizeSourceID(backend, item.entry.ID)
			effectiveRoute := resolveEffectiveRoute(cfg, backend, normID, item.routeHint)
			sourceKey := fmt.Sprintf("%s:%s:%s", backend, effectiveRoute, normID)
			if e.isReviewDismissedEntry(ctx, sourceKey, backend, normID) {
				rec.SkippedCount++
			} else {
				rev := buildReviewItemFromPlan(backend, item.inboxRef, item.entry, effectiveRoute, files, plan, plan.Reason)
				if upErr := e.db.UpsertReviewItem(ctx, rev); upErr != nil {
					return e.abortRun(ctx, rec, pacer, advisor, upErr)
				}
				rec.ReviewCount++
				_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
					RunID:        rec.ID,
					Ts:           e.nowFn().Unix(),
					DryRun:       dryRun,
					MediaType:    "",
					Action:       "review",
					OriginalName: item.entry.Name,
					SourcePath:   joinDisplayPath(item.inboxRef, item.entry.Name),
					Message:      "转入待确认队列: " + plan.Reason,
				})
				e.logf("WARN", "mixed", rec.ID, "%s，转入待确认队列: %s", plan.Reason, item.entry.Name)
			}
			e.updateRunProgress("scanning", idx+1, len(workItems))
			continue
		}

		// Resolve and check target library dir for identified non-empty categories.
		var targetLibID string
		if strings.TrimSpace(plan.MediaType) != "" {
			targetLibID, err = resolveCategoryLibID(plan.MediaType)
			if err != nil {
				return e.abortRun(ctx, rec, pacer, advisor, err)
			}
			if targetLibID == "" {
				rec.SkippedCount++
				msg := fmt.Sprintf("目标库 (%s) 未配置，跳过", plan.MediaType)
				_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
					RunID:        rec.ID,
					Ts:           e.nowFn().Unix(),
					DryRun:       dryRun,
					MediaType:    plan.MediaType,
					Action:       "skipped",
					OriginalName: item.entry.Name,
					SourcePath:   joinDisplayPath(item.inboxRef, item.entry.Name),
					JavNumber:    plan.Number,
					JavSuffix:    plan.Suffix,
					Message:      msg,
				})
				e.logf("INFO", "engine", rec.ID, "%s: %s", msg, item.entry.Name)
				e.updateRunProgress("scanning", idx+1, len(workItems))
				continue
			}
		}

		// No qualifying video >= MinVideoMB -> delete source entry and record deleted_no_video.
		if plan.NoVideo {
			e.updateRunProgress("cleaning", idx, len(workItems))
			if err := client.Delete(ctx, []string{item.entry.ID}, pacer, "删除无合格视频条目: "+item.entry.Name); err != nil {
				return e.abortRun(ctx, rec, pacer, advisor, err)
			}
			delNames := collectEntryNames(files, item.entry.Name)
			rec.DeletedCount += len(delNames)
			_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
				RunID:        rec.ID,
				Ts:           e.nowFn().Unix(),
				DryRun:       dryRun,
				MediaType:    plan.MediaType,
				Action:       "deleted_no_video",
				OriginalName: item.entry.Name,
				SourcePath:   joinDisplayPath(item.inboxRef, item.entry.Name),
				DeletedFiles: delNames,
				Message:      fmt.Sprintf("无 >= %dMB 的合格视频，已删除", cfg.Engine.MinVideoMB),
			})
			e.logf("INFO", "engine", rec.ID, "清理无合格视频条目: %s", item.entry.Name)
			e.updateRunProgress("cleaning", idx+1, len(workItems))
			continue
		}

		catCfg, catExists := cfg.CategoryByID(plan.MediaType)
		if !catExists {
			catCfg = synthesizeFallbackCategory(plan.MediaType, cfg)
		}

		// Handle blocked source policy on clean-pipeline categories before touching cloud storage.
		if strings.EqualFold(catCfg.Pipeline, config.PipelineClean) {
			if rule := cleaner.MatchBlockedSource([]string{item.entry.Name, item.inboxRef}, cfg.Words.BlockedSources); rule != "" {
				blockReason := "命中屏蔽来源: " + rule
				if cfg.Engine.BlockedSourcePolicy == config.BlockedPolicySkip {
					rec.SkippedCount++
					_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
						RunID:        rec.ID,
						Ts:           e.nowFn().Unix(),
						DryRun:       dryRun,
						MediaType:    plan.MediaType,
						Action:       "skipped",
						OriginalName: item.entry.Name,
						SourcePath:   joinDisplayPath(item.inboxRef, item.entry.Name),
						Message:      blockReason,
					})
					e.logf("INFO", plan.MediaType, rec.ID, "%s，按策略跳过: %s", blockReason, item.entry.Name)
				} else {
					normID := normalizeSourceID(backend, item.entry.ID)
					effectiveRoute := resolveEffectiveRoute(cfg, backend, normID, item.routeHint)
					sourceKey := fmt.Sprintf("%s:%s:%s", backend, effectiveRoute, normID)
					if e.isReviewDismissedEntry(ctx, sourceKey, backend, normID) {
						rec.SkippedCount++
					} else {
						rev := buildReviewItemFromPlan(backend, item.inboxRef, item.entry, effectiveRoute, files, plan, blockReason)
						if upErr := e.db.UpsertReviewItem(ctx, rev); upErr != nil {
							return e.abortRun(ctx, rec, pacer, advisor, upErr)
						}
						rec.ReviewCount++
						_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
							RunID:        rec.ID,
							Ts:           e.nowFn().Unix(),
							DryRun:       dryRun,
							MediaType:    plan.MediaType,
							Action:       "review",
							OriginalName: item.entry.Name,
							SourcePath:   joinDisplayPath(item.inboxRef, item.entry.Name),
							Message:      blockReason,
						})
						e.logf("WARN", plan.MediaType, rec.ID, "%s，转入待确认队列: %s", blockReason, item.entry.Name)
					}
				}
				e.updateRunProgress("scanning", idx+1, len(workItems))
				continue
			}
		}

		// Handle scrape unavailability/failure policy on scrape-pipeline categories (skip when TPDB is unconfigured and fell back to clean).
		isTPDBCleanFallback := strings.EqualFold(catCfg.Scraper, config.ScraperTPDB) &&
			(!cfg.TPDB.Enabled || strings.TrimSpace(cfg.TPDB.APIKey) == "")
		if strings.EqualFold(catCfg.Pipeline, config.PipelineScrape) && !isTPDBCleanFallback && plan.Movie == nil {
			handled, err := e.handleJavScrapeUnavailable(ctx, rec, cfg, dryRun, item, files, plan)
			if err != nil {
				return e.abortRun(ctx, rec, pacer, advisor, err)
			}
			if handled {
				e.updateRunProgress("scraping", idx+1, len(workItems))
				continue
			}
		}

		// Pre-ingest duplicate intercept when enabled.
		if cfg.Engine.DuplicateIntercept {
			if fp := computePlanFingerprint(item.entry.Name, plan); fp != "" {
				if dupHits, dupErr := e.db.FindIngestedByFingerprint(ctx, fp); dupErr == nil && len(dupHits) > 0 {
					dupTitle := strings.TrimSpace(dupHits[0].JavTitle)
					if dupTitle == "" {
						dupTitle = strings.TrimSpace(dupHits[0].JavNumber)
					}
					if dupTitle == "" {
						dupTitle = dupHits[0].OriginalName
					}
					dupReason := "命中库内疑似重复: " + dupTitle
					normID := normalizeSourceID(backend, item.entry.ID)
					effectiveRoute := resolveEffectiveRoute(cfg, backend, normID, item.routeHint)
					sourceKey := fmt.Sprintf("%s:%s:%s", backend, effectiveRoute, normID)
					if e.isReviewDismissedEntry(ctx, sourceKey, backend, normID) {
						rec.SkippedCount++
					} else {
						rev := buildReviewItemFromPlan(backend, item.inboxRef, item.entry, effectiveRoute, files, plan, dupReason)
						if upErr := e.db.UpsertReviewItem(ctx, rev); upErr != nil {
							return e.abortRun(ctx, rec, pacer, advisor, upErr)
						}
						rec.ReviewCount++
						_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
							RunID:        rec.ID,
							Ts:           e.nowFn().Unix(),
							DryRun:       dryRun,
							MediaType:    plan.MediaType,
							Action:       "review",
							OriginalName: item.entry.Name,
							SourcePath:   joinDisplayPath(item.inboxRef, item.entry.Name),
							JavNumber:    plan.Number,
							JavSuffix:    plan.Suffix,
							Message:      dupReason,
						})
						e.logf("WARN", plan.MediaType, rec.ID, "%s，拦截并转入待确认队列: %s", dupReason, item.entry.Name)
					}
					e.updateRunProgress("organizing", idx+1, len(workItems))
					continue
				}
			}
		}

		e.updateRunProgress("organizing", idx, len(workItems))
		hist, execErr := e.executeIngestWithCover(ctx, cfg, client, pacer, item.entry, targetLibID, joinDisplayPath(item.inboxRef, item.entry.Name), item.entry.Name, plan, rec.ID, dryRun, "")
		if execErr != nil {
			return e.abortRun(ctx, rec, pacer, advisor, execErr)
		}
		if !dryRun && hist != nil && hist.Action == "ingested" {
			liveIngested = append(liveIngested, *hist)
		}

		if plan.MediaType == mediaTypeJAV {
			rec.JavCount++
		} else {
			rec.CnCount++
		}
		rec.DeletedCount += len(plan.Junk)

		e.logf("INFO", plan.MediaType, rec.ID, "入库完成 [%s] %s -> %s (cover=%s)", plan.MediaType, item.entry.Name, hist.TargetDir, hist.CoverSource)
		e.updateRunProgress("organizing", idx+1, len(workItems))
	}

	rec.OpsUsed = pacer.Ops()
	rec.AiCalls = advisor.Calls()
	rec.AiFailures = advisor.Failures()
	rec.Status = "completed"
	e.logf("INFO", "engine", rec.ID, "整理完成: 总计=%d 日区=%d 国产=%d 跳过=%d 待确认=%d 删除=%d 操作=%d",
		rec.EntriesTotal, rec.JavCount, rec.CnCount, rec.SkippedCount, rec.ReviewCount, rec.DeletedCount, rec.OpsUsed)
	e.finishRunState(rec, "")
	e.recordRiskBackoffOutcome(ctx, cfg, false)
	if !dryRun && len(liveIngested) > 0 {
		e.scheduleEmbyPostIngest(cfg, liveIngested)
	}
	e.notifyRunCompletedAsync(cfg, rec, dryRun)
	return nil
}

func (e *Engine) abortRun(ctx context.Context, rec *db.RunRecord, pacer *storage.Pacer, advisor *ai.Advisor, err error) error {
	rec.OpsUsed = pacer.Ops()
	rec.AiCalls = advisor.Calls()
	rec.AiFailures = advisor.Failures()

	if isCancelError(ctx, err) {
		rec.Status = "cancelled"
		rec.ErrorMsg = "用户手动中止"
		e.logf("WARN", "engine", rec.ID, "任务已中止 (ops=%d)", rec.OpsUsed)
		e.finishRunState(rec, "")
		return err
	}

	rec.Status = "failed"
	rec.ErrorMsg = err.Error()
	e.logf("ERROR", "engine", rec.ID, "任务异常停机: %s", err.Error())
	e.finishRunState(rec, err.Error())
	if e.db != nil {
		if cfg, cfgErr := e.db.LoadConfig(context.Background()); cfgErr == nil {
			if isStopRunError(err) {
				e.recordRiskBackoffOutcome(context.Background(), cfg, true)
			}
			e.notifyRunErrorAsync(cfg, rec, err.Error())
		}
	}
	return err
}

func (e *Engine) handleJavScrapeUnavailable(
	ctx context.Context,
	rec *db.RunRecord,
	cfg config.AppConfig,
	dryRun bool,
	item inboxWorkItem,
	files []storage.Entry,
	plan *resourcePlan,
) (bool, error) {
	reason := plan.ScrapeErr
	if reason == "" {
		reason = "未能获取元数据"
	}

	mediaType := strings.TrimSpace(plan.MediaType)
	if mediaType == "" {
		mediaType = mediaTypeJAV
	}
	isMetaTube := isMetaTubeScrapeCategory(cfg, mediaType)

	policy := cfg.MetaTube.OnScrapeFail
	if isMetaTube && plan.Number == "" && policy == config.OnScrapeFailFallbackNumber {
		// Cannot fallback to number when no number was extracted at all.
		policy = config.OnScrapeFailReview
	}

	switch policy {
	case config.OnScrapeFailSkip:
		rec.SkippedCount++
		_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
			RunID:        rec.ID,
			Ts:           e.nowFn().Unix(),
			DryRun:       dryRun,
			MediaType:    mediaType,
			Action:       "skipped",
			OriginalName: item.entry.Name,
			SourcePath:   joinDisplayPath(item.inboxRef, item.entry.Name),
			JavNumber:    plan.Number,
			JavSuffix:    plan.Suffix,
			Message:      "刮削失败跳过: " + reason,
		})
		e.logf("WARN", mediaType, rec.ID, "刮削失败，按策略跳过并保留源目录: %s (%s)", item.entry.Name, reason)
		return true, nil

	case config.OnScrapeFailFallbackNumber:
		e.logf("WARN", mediaType, rec.ID, "刮削失败，使用标题/番号 %s 兜底归档: %s (%s)", firstNonEmpty(plan.Number, plan.CleanTitle), item.entry.Name, reason)
		return false, nil

	default: // config.OnScrapeFailReview
		backend := effectiveBackendName(cfg, nil)
		normID := normalizeSourceID(backend, item.entry.ID)
		effectiveRoute := resolveEffectiveRoute(cfg, backend, normID, item.routeHint)
		sourceKey := fmt.Sprintf("%s:%s:%s", backend, effectiveRoute, normID)
		if e.isReviewDismissedEntry(ctx, sourceKey, backend, normID) {
			rec.SkippedCount++
			e.logf("INFO", mediaType, rec.ID, "该待确认条目已被人工忽略，跳过重复入队: %s", item.entry.Name)
			return true, nil
		}
		rev := buildReviewItemFromPlan(backend, item.inboxRef, item.entry, effectiveRoute, files, plan, reason)
		if err := e.db.UpsertReviewItem(ctx, rev); err != nil {
			return true, err
		}
		rec.ReviewCount++
		_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
			RunID:        rec.ID,
			Ts:           e.nowFn().Unix(),
			DryRun:       dryRun,
			MediaType:    mediaType,
			Action:       "review",
			OriginalName: item.entry.Name,
			SourcePath:   joinDisplayPath(item.inboxRef, item.entry.Name),
			JavNumber:    plan.Number,
			JavSuffix:    plan.Suffix,
			Message:      "转入待确认队列: " + reason,
		})
		e.logf("WARN", mediaType, rec.ID, "刮削失败已写入待确认队列（保留源目录）: %s (%s)", item.entry.Name, reason)
		return true, nil
	}
}

type execStorageResult struct {
	TargetDirID   string
	PrimaryFileID string
	Actions       []db.RunAction
}

func (e *Engine) executeStoragePlan(
	ctx context.Context,
	client storage.Client,
	pacer *storage.Pacer,
	entry storage.Entry,
	libDirID string,
	plan *resourcePlan,
	runID int64,
) (execStorageResult, error) {
	var res execStorageResult
	targetDirID, err := storage.EnsureDir(ctx, client, libDirID, plan.RelDir, pacer)
	if err != nil {
		return res, err
	}
	res.TargetDirID = targetDirID

	backend := client.BackendName()
	isCD2 := strings.EqualFold(backend, config.BackendCD2)
	seq := 1
	res.Actions = append(res.Actions, db.RunAction{
		RunID:      runID,
		Seq:        seq,
		ActionType: "mkdir",
		Backend:    backend,
		DstID:      targetDirID,
		NewName:    plan.RelDir,
		ParentID:   libDirID,
		Status:     "applied",
	})
	seq++

	origParentID := strings.TrimSpace(plan.SourceParentID)
	if entry.IsDir {
		origParentID = entry.ID
	} else if origParentID == "" && isCD2 && strings.HasPrefix(entry.ID, "/") {
		origParentID = path.Dir(entry.ID)
	}

	for i, m := range plan.Moves {
		curID := m.Source.ID
		if m.Source.Name != m.TargetName {
			preID := curID
			if err := client.Rename(ctx, curID, m.TargetName, pacer); err != nil {
				return res, err
			}
			if isCD2 && strings.HasPrefix(curID, "/") {
				curID = joinCD2ChildPath(path.Dir(curID), m.TargetName)
			}
			res.Actions = append(res.Actions, db.RunAction{
				RunID:      runID,
				Seq:        seq,
				ActionType: "rename",
				Backend:    backend,
				SrcID:      preID,
				DstID:      curID,
				OldName:    m.Source.Name,
				NewName:    m.TargetName,
				ParentID:   origParentID,
				Status:     "applied",
			})
			seq++
		}
		preMoveID := curID
		if err := client.Move(ctx, curID, targetDirID, pacer); err != nil {
			return res, err
		}
		postMoveID := curID
		if isCD2 && strings.HasPrefix(targetDirID, "/") {
			postMoveID = joinCD2ChildPath(targetDirID, m.TargetName)
		}
		res.Actions = append(res.Actions, db.RunAction{
			RunID:      runID,
			Seq:        seq,
			ActionType: "move",
			Backend:    backend,
			SrcID:      preMoveID,
			DstID:      postMoveID,
			OldName:    m.TargetName,
			NewName:    plan.TargetDir,
			ParentID:   origParentID,
			Status:     "applied",
		})
		seq++

		if i == 0 {
			res.PrimaryFileID = postMoveID
		}
	}

	if entry.IsDir {
		e.updateRunProgress("cleaning", -1, -1)
		if len(plan.Junk) > 0 {
			junkIDs := make([]string, 0, len(plan.Junk))
			for _, j := range plan.Junk {
				junkIDs = append(junkIDs, j.ID)
			}
			if err := client.Delete(ctx, junkIDs, pacer, "清理垃圾文件: "+entry.Name); err != nil {
				return res, err
			}
		}
		if err := client.Delete(ctx, []string{entry.ID}, pacer, "清理空源目录: "+entry.Name); err != nil {
			return res, err
		}
	}

	if runID > 0 {
		e.logf("DEBUG", plan.MediaType, runID, "已执行云端归档: %s -> %s (%d 个保留文件, %d 个垃圾)",
			entry.Name, plan.TargetDir, len(plan.Moves), len(plan.Junk))
	}
	return res, nil
}

func (e *Engine) resolveReservedDirs(ctx context.Context, client storage.Client, cfg config.AppConfig) map[string]struct{} {
	reserved, _ := e.resolveReservedDirsWithNonMixed(ctx, client, cfg)
	return reserved
}

func (e *Engine) resolveReservedDirsWithNonMixed(ctx context.Context, client storage.Client, cfg config.AppConfig) (map[string]struct{}, map[string]struct{}) {
	reserved := make(map[string]struct{})
	nonMixed := make(map[string]struct{})
	isCD2 := strings.EqualFold(client.BackendName(), config.BackendCD2)

	addRef := func(ref string, isNonMixed bool) {
		trimmed := strings.TrimSpace(ref)
		if trimmed == "" {
			return
		}
		if id, err := client.ResolveDir(ctx, trimmed); err == nil && strings.TrimSpace(id) != "" {
			norm := normalizeReservedID(id, isCD2)
			reserved[norm] = struct{}{}
			if isNonMixed {
				nonMixed[norm] = struct{}{}
			}
		}
	}

	addRef(cfg.MixedInbox, false)
	for _, cat := range cfg.EnabledCategories() {
		addRef(cat.InboxDir, true)
		addRef(cat.LibraryDir, true)
	}
	addRef(cfg.JavInbox, true)
	addRef(cfg.CnInbox, true)
	addRef(cfg.JavLibrary, true)
	addRef(cfg.CnLibrary, true)
	return reserved, nonMixed
}

func normalizeReservedID(id string, isCD2 bool) string {
	s := strings.TrimSpace(id)
	if !isCD2 {
		return s
	}
	s = strings.ReplaceAll(s, `\`, "/")
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	cleaned := path.Clean(s)
	if cleaned == "." {
		return "/"
	}
	return cleaned
}

func isReservedDirEntry(entryID string, isDir bool, reserved map[string]struct{}, isCD2 bool) bool {
	if !isDir || len(reserved) == 0 {
		return false
	}
	normEntry := normalizeReservedID(entryID, isCD2)
	if _, exact := reserved[normEntry]; exact {
		return true
	}
	if isCD2 && normEntry != "/" {
		prefix := normEntry + "/"
		for resID := range reserved {
			if strings.HasPrefix(resID, prefix) {
				return true
			}
		}
	}
	return false
}

func (e *Engine) collectInboxWorkItems(ctx context.Context, client storage.Client, cfg config.AppConfig, maxItems int) ([]inboxWorkItem, error) {
	items, _, err := e.collectInboxWorkItemsWithReserved(ctx, client, cfg, maxItems)
	return items, err
}

func (e *Engine) collectInboxWorkItemsWithReserved(ctx context.Context, client storage.Client, cfg config.AppConfig, maxItems int) ([]inboxWorkItem, map[string]struct{}, error) {
	routes := configuredInboxRoutes(cfg, "all")
	backend := effectiveBackendName(cfg, client)
	isCD2 := strings.EqualFold(client.BackendName(), config.BackendCD2)
	reserved, nonMixedReserved := e.resolveReservedDirsWithNonMixed(ctx, client, cfg)

	seenInboxes := make(map[string]struct{}, len(routes))
	seenEntries := make(map[string]struct{})
	var items []inboxWorkItem

	for _, r := range routes {
		inboxID, err := client.ResolveDir(ctx, r.ref)
		if err != nil {
			return nil, reserved, err
		}
		normInboxID := normalizeReservedID(inboxID, isCD2)
		if _, dup := seenInboxes[normInboxID]; dup {
			continue
		}
		seenInboxes[normInboxID] = struct{}{}

		entries, err := client.ListDir(ctx, inboxID)
		if err != nil {
			return nil, reserved, err
		}
		for _, entry := range entries {
			normEntryID := normalizeSourceID(backend, entry.ID)
			if isReservedDirEntry(normEntryID, entry.IsDir, reserved, isCD2) {
				continue
			}
			if r.routeHint == "mixed" && isMixedSkippedEntry(normEntryID, normInboxID, nonMixedReserved, isCD2) {
				continue
			}
			if _, dup := seenEntries[normEntryID]; dup {
				continue
			}
			seenEntries[normEntryID] = struct{}{}

			entryCopy := entry
			entryCopy.ID = normEntryID
			effectiveRoute := resolveEffectiveRoute(cfg, backend, normEntryID, r.routeHint)

			items = append(items, inboxWorkItem{
				entry:     entryCopy,
				inboxRef:  r.ref,
				inboxID:   inboxID,
				routeHint: effectiveRoute,
			})
			if maxItems > 0 && len(items) >= maxItems {
				return items, reserved, nil
			}
		}
	}
	return items, reserved, nil
}

func (e *Engine) checkSettling(entry storage.Entry, files []storage.Entry, settleMinutes int) (bool, string) {
	if settleMinutes <= 0 {
		return true, ""
	}
	latest := entry.Mtime
	for _, f := range files {
		if f.Mtime > latest {
			latest = f.Mtime
		}
	}
	if latest <= 0 {
		return true, ""
	}
	cutoff := e.nowFn().Unix() - int64(settleMinutes)*60
	if latest > cutoff {
		return false, fmt.Sprintf("资源仍在 %d 分钟静置期内", settleMinutes)
	}
	return true, ""
}

// ScanToWorkbench performs a read-only scan across configured inboxes and writes preview plans into review_queue.
func (e *Engine) ScanToWorkbench(ctx context.Context) (int, []db.ReviewItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return 0, nil, err
	}
	if !cfg.Configured() {
		return 0, nil, ErrNotConfigured
	}

	client, err := e.storageFactory(cfg)
	if err != nil {
		return 0, nil, err
	}
	defer closeIfCloser(client)

	mtClient := metatube.NewClientFromConfig(cfg.MetaTube)
	advisor := ai.NewAdvisorFromConfig(cfg.Ai)
	aliases := e.loadTitleAliases(ctx)

	workItems, reserved, err := e.collectInboxWorkItemsWithReserved(ctx, client, cfg, cfg.Engine.MaxItemsPerRun)
	if err != nil {
		return 0, nil, err
	}

	backend := effectiveBackendName(cfg, client)
	isCD2 := strings.EqualFold(client.BackendName(), config.BackendCD2)
	if existingPending, listErr := e.db.ListReviewItems(ctx, "pending"); listErr == nil {
		for _, rev := range existingPending {
			if isReservedDirEntry(rev.SourceID, rev.IsDir, reserved, isCD2) {
				_ = e.db.UpdateReviewItemStatus(ctx, rev.ID, "dismissed")
			}
		}
	}
	if _, dedupErr := e.db.DeduplicatePendingReviewItems(ctx); dedupErr != nil {
		return 0, nil, dedupErr
	}
	dismissedKeys := e.loadDismissedSourceKeys(ctx)

	scanned := 0
	for _, item := range workItems {
		if ctx.Err() != nil {
			return scanned, nil, ctx.Err()
		}
		normID := normalizeSourceID(backend, item.entry.ID)
		effectiveRoute := resolveEffectiveRoute(cfg, backend, normID, item.routeHint)
		sourceKey := fmt.Sprintf("%s:%s:%s", backend, effectiveRoute, normID)
		if isDismissedMatch(dismissedKeys, sourceKey, backend, normID) {
			continue
		}
		files, err := storage.CollectResourceExcluding(ctx, client, item.entry, storage.DefaultMaxCollectDepth, reserved)
		if err != nil {
			return scanned, nil, err
		}
		plan, err := buildResourcePlan(ctx, item.entry, files, effectiveRoute, cfg, mtClient, advisor, planOptions{
			LiveScrape: true,
			AllowAI:    true,
			Aliases:    aliases,
		})
		if err != nil {
			return scanned, nil, err
		}
		if plan.NoVideo {
			continue
		}
		if !plan.NeedsReview && strings.TrimSpace(plan.MediaType) != "" {
			cat, ok := cfg.CategoryByID(plan.MediaType)
			if !ok {
				cat = synthesizeFallbackCategory(plan.MediaType, cfg)
			}
			if strings.TrimSpace(categoryLibraryDirFallback(cfg, cat)) == "" {
				continue
			}
		}

		reason := strings.TrimSpace(plan.ScrapeErr)
		if !plan.NeedsReview && strings.EqualFold(cfg.CategoryPipeline(plan.MediaType), config.PipelineClean) {
			if rule := cleaner.MatchBlockedSource([]string{item.entry.Name, item.inboxRef}, cfg.Words.BlockedSources); rule != "" {
				if cfg.Engine.BlockedSourcePolicy == config.BlockedPolicySkip {
					continue
				}
				if reason == "" {
					reason = "命中屏蔽来源: " + rule
				}
			}
		}
		if reason == "" {
			reason = strings.TrimSpace(plan.Reason)
		}
		if reason == "" && isMetaTubeScrapeCategory(cfg, plan.MediaType) && plan.Parsed.Confidence == "low" {
			reason = "低置信度番号，请人工复核"
		}
		rev := buildReviewItemFromPlan(backend, item.inboxRef, item.entry, effectiveRoute, files, plan, reason)
		if err := e.db.UpsertReviewItem(ctx, rev); err != nil {
			return scanned, nil, err
		}
		scanned++
	}

	pending, err := e.db.ListReviewItems(ctx, "pending")
	if err != nil {
		return scanned, nil, err
	}
	e.logf("INFO", "workbench", 0, "工作台只读扫描完成，共预览/更新 %d 项", scanned)
	return scanned, pending, nil
}

// RescrapeReviewItem updates a review item's number/type or switches its MetaTube candidate and recalculates preview paths.
func (e *Engine) RescrapeReviewItem(
	ctx context.Context,
	id int64,
	number string,
	mediaType string,
	provider string,
	movieID string,
) (*db.ReviewItem, error) {
	return e.RescrapeReviewItemWithOptions(ctx, id, number, mediaType, provider, movieID, "")
}

// RescrapeReviewItemWithOptions extends RescrapeReviewItem with an optional CN manual title override and learning hook.
func (e *Engine) RescrapeReviewItemWithOptions(
	ctx context.Context,
	id int64,
	number string,
	mediaType string,
	provider string,
	movieID string,
	manualTitle string,
) (*db.ReviewItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	item, err := e.db.GetReviewItem(ctx, id)
	if err != nil {
		return nil, err
	}
	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}

	var files []storage.Entry
	if strings.TrimSpace(item.FilesJSON) != "" {
		_ = json.Unmarshal([]byte(item.FilesJSON), &files)
	}
	entry := storage.Entry{
		ID:    item.SourceID,
		Name:  item.SourceName,
		IsDir: item.IsDir,
	}
	if len(files) == 0 && !entry.IsDir {
		files = []storage.Entry{entry}
	}

	number = strings.TrimSpace(number)
	provider = strings.TrimSpace(provider)
	movieID = strings.TrimSpace(movieID)
	manualTitle = strings.TrimSpace(manualTitle)

	targetType := strings.ToLower(strings.TrimSpace(mediaType))
	if targetType != "" {
		cat, ok := cfg.CategoryByID(targetType)
		if !ok {
			return nil, fmt.Errorf("未知分类: %s", mediaType)
		}
		targetType = cat.ID
	} else {
		if m := strings.ToLower(strings.TrimSpace(item.ManualType)); m != "" {
			targetType = m
		} else if d := strings.ToLower(strings.TrimSpace(item.DetectedType)); d != "" {
			targetType = d
		} else if number != "" {
			targetType = mediaTypeJAV
		} else if manualTitle != "" {
			targetType = mediaTypeCN
		} else {
			targetType = mediaTypeJAV
		}
	}

	catCfg, catExists := cfg.CategoryByID(targetType)
	if !catExists {
		catCfg = synthesizeFallbackCategory(targetType, cfg)
	}

	mtClient := metatube.NewClientFromConfig(cfg.MetaTube)
	advisor := ai.NewAdvisorFromConfig(cfg.Ai)
	aliases := e.loadTitleAliases(ctx)
	effectiveRoute := resolveEffectiveRoute(cfg, effectiveBackendName(cfg, nil), item.SourceID, item.RouteHint)

	maxLen := cfg.Jav.MaxTitleLen
	if maxLen <= 0 {
		maxLen = 60
	}

	var (
		plan *resourcePlan
		upd  db.ReviewScrapeUpdate
	)

	switch {
	case !strings.EqualFold(catCfg.Pipeline, config.PipelineScrape):
		var autoTitle string
		if strings.EqualFold(catCfg.Pipeline, config.PipelineClean) && manualTitle != "" {
			if autoPlan, aErr := buildResourcePlan(ctx, entry, files, effectiveRoute, cfg, mtClient, advisor, planOptions{
				OverrideType: targetType,
				AllowAI:      false,
				Aliases:      aliases,
			}); aErr == nil && autoPlan != nil {
				autoTitle = autoPlan.CleanTitle
			}
		}

		plan, err = buildResourcePlan(ctx, entry, files, effectiveRoute, cfg, mtClient, advisor, planOptions{
			OverrideType:  targetType,
			OverrideTitle: manualTitle,
			AllowAI:       true,
			Aliases:       aliases,
		})
		if err != nil {
			return nil, err
		}
		sanitizedManual := sanitizeCNTitle(manualTitle, maxLen)
		if strings.EqualFold(catCfg.Pipeline, config.PipelineClean) && sanitizedManual != "" {
			e.recordCNLearnCorrection(ctx, id, item.SourceName, autoTitle, plan.CleanTitle)
		}
		upd = db.ReviewScrapeUpdate{
			ManualNumber:     number,
			ManualType:       targetType,
			ManualTitle:      sanitizedManual,
			JavSuffix:        "",
			Reason:           "",
			ScrapedJSON:      "{}",
			PreviewTargetDir: plan.TargetDir,
			PreviewFilesJSON: marshalMoveTargets(plan.Moves),
			DeletedFilesJSON: marshalEntryNames(plan.Junk),
		}

	case strings.EqualFold(catCfg.Scraper, config.ScraperTPDB) || strings.EqualFold(provider, tpdb.ProviderName):
		_, existingCands := unmarshalScrapedPayload(item.ScrapedJSON)
		var selectedMovie *metatube.MovieInfo

		tpdbReady := cfg.TPDB.Enabled && strings.TrimSpace(cfg.TPDB.APIKey) != ""
		if strings.EqualFold(provider, tpdb.ProviderName) && movieID != "" {
			if !tpdbReady {
				return nil, errors.New("TPDB 未启用或未配置 API Key")
			}
			tpdbClient := tpdb.NewClient(cfg.TPDB.BaseURL, cfg.TPDB.APIKey, time.Duration(cfg.TPDB.TimeoutSec)*time.Second)
			info, scrapeErr := tpdbClient.GetScene(ctx, movieID)
			if scrapeErr != nil {
				return nil, fmt.Errorf("切换 TPDB 候选失败 (%s): %w", movieID, scrapeErr)
			}
			selectedMovie = info
		} else if tpdbReady {
			query := firstNonEmpty(number, manualTitle, strings.TrimSpace(item.ManualNumber), strings.TrimSpace(item.DetectedNumber), strings.TrimSpace(item.ManualTitle), item.SourceName)
			tpdbClient := tpdb.NewClient(cfg.TPDB.BaseURL, cfg.TPDB.APIKey, time.Duration(cfg.TPDB.TimeoutSec)*time.Second)
			res, scrapeErr := tpdbClient.ScrapeFilename(ctx, query)
			if scrapeErr != nil {
				return nil, fmt.Errorf("TPDB 刮削 %q 失败: %w", query, scrapeErr)
			}
			if res != nil {
				m := res.Movie
				selectedMovie = &m
				existingCands = res.Candidates
			}
		}

		plan, err = buildResourcePlan(ctx, entry, files, effectiveRoute, cfg, mtClient, advisor, planOptions{
			OverrideType:   targetType,
			OverrideNumber: number,
			OverrideTitle:  manualTitle,
			ExistingMovie:  selectedMovie,
			ExistingCands:  existingCands,
			LiveScrape:     false,
			Aliases:        aliases,
		})
		if err != nil {
			return nil, err
		}
		sanitizedManual := sanitizeCNTitle(manualTitle, maxLen)
		upd = db.ReviewScrapeUpdate{
			ManualNumber:     plan.Number,
			ManualType:       targetType,
			ManualTitle:      sanitizedManual,
			JavSuffix:        plan.Suffix,
			Reason:           strings.TrimSpace(plan.Reason),
			ScrapedJSON:      marshalScrapedPayload(plan.Movie, plan.Candidates),
			PreviewTargetDir: plan.TargetDir,
			PreviewFilesJSON: marshalMoveTargets(plan.Moves),
			DeletedFilesJSON: marshalEntryNames(plan.Junk),
		}

	default:
		_, existingCands := unmarshalScrapedPayload(item.ScrapedJSON)
		var selectedMovie *metatube.MovieInfo

		if provider != "" && movieID != "" {
			info, scrapeErr := mtClient.ScrapeSpecific(ctx, provider, movieID, cfg.MetaTube)
			if scrapeErr != nil {
				return nil, fmt.Errorf("切换候选失败 (%s/%s): %w", provider, movieID, scrapeErr)
			}
			selectedMovie = info
			if number == "" {
				number = info.Number
			}
		} else {
			if number == "" {
				number = strings.TrimSpace(item.ManualNumber)
			}
			if number == "" {
				number = strings.TrimSpace(item.DetectedNumber)
			}
			if number == "" {
				return nil, errors.New("请输入有效的日区番号")
			}
			if cfg.MetaTube.Enabled {
				res, scrapeErr := mtClient.ScrapeByNumber(ctx, number, cfg.MetaTube)
				if scrapeErr != nil {
					return nil, fmt.Errorf("刮削番号 %s 失败: %w", number, scrapeErr)
				}
				selectedMovie = &res.Movie
				existingCands = res.Candidates
			}
		}

		plan, err = buildResourcePlan(ctx, entry, files, effectiveRoute, cfg, mtClient, advisor, planOptions{
			OverrideType:   targetType,
			OverrideNumber: number,
			ExistingMovie:  selectedMovie,
			ExistingCands:  existingCands,
			LiveScrape:     false,
			Aliases:        aliases,
		})
		if err != nil {
			return nil, err
		}
		upd = db.ReviewScrapeUpdate{
			ManualNumber:     plan.Number,
			ManualType:       targetType,
			ManualTitle:      "",
			JavSuffix:        plan.Suffix,
			Reason:           "",
			ScrapedJSON:      marshalScrapedPayload(plan.Movie, plan.Candidates),
			PreviewTargetDir: plan.TargetDir,
			PreviewFilesJSON: marshalMoveTargets(plan.Moves),
			DeletedFilesJSON: marshalEntryNames(plan.Junk),
		}
	}

	if err := e.db.UpdateReviewItemScrape(ctx, id, upd); err != nil {
		return nil, err
	}
	return e.db.GetReviewItem(ctx, id)
}

// ApproveReviewItem executes the confirmed plan for a single review item and writes history.
// When dryRun is true, storage writes are simulated and the item remains pending.
func (e *Engine) ApproveReviewItem(ctx context.Context, id int64, dryRun bool) (*db.HistoryItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !e.runMu.TryLock() {
		return nil, ErrAlreadyRunning
	}
	defer e.runMu.Unlock()

	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	if !cfg.Configured() {
		return nil, ErrNotConfigured
	}
	client, err := e.storageFactory(cfg)
	if err != nil {
		return nil, err
	}
	defer closeIfCloser(client)

	pacer := e.newPacer(cfg.Engine, dryRun, nil)
	return e.approveOneWithDeps(ctx, id, dryRun, cfg, client, pacer)
}

// ApproveReviewBatch approves multiple review items sequentially using a shared Pacer and client.
func (e *Engine) ApproveReviewBatch(ctx context.Context, ids []int64, dryRun bool) (approved int, failed int, errs []string) {
	if ctx == nil {
		ctx = context.Background()
	}
	errs = make([]string, 0)
	if len(ids) == 0 {
		return 0, 0, errs
	}
	if !e.runMu.TryLock() {
		return 0, len(ids), []string{ErrAlreadyRunning.Error()}
	}
	defer e.runMu.Unlock()

	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return 0, len(ids), []string{err.Error()}
	}
	if !cfg.Configured() {
		return 0, len(ids), []string{ErrNotConfigured.Error()}
	}
	client, err := e.storageFactory(cfg)
	if err != nil {
		return 0, len(ids), []string{err.Error()}
	}
	defer closeIfCloser(client)

	pacer := e.newPacer(cfg.Engine, dryRun, nil)
	for _, id := range ids {
		if ctx.Err() != nil {
			failed++
			errs = append(errs, fmt.Sprintf("#%d: 已取消", id))
			continue
		}
		if _, err := e.approveOneWithDeps(ctx, id, dryRun, cfg, client, pacer); err != nil {
			failed++
			errs = append(errs, fmt.Sprintf("#%d: %v", id, err))
			var stopErr *storage.StopRunError
			if errors.As(err, &stopErr) {
				// Halt further storage calls on fatal / rate-limit errors.
				remaining := len(ids) - approved - failed
				if remaining > 0 {
					failed += remaining
					errs = append(errs, fmt.Sprintf("触发风控停机，剩余 %d 项中止", remaining))
				}
				break
			}
			continue
		}
		approved++
	}
	return approved, failed, errs
}

func (e *Engine) approveOneWithDeps(
	ctx context.Context,
	id int64,
	dryRun bool,
	cfg config.AppConfig,
	client storage.Client,
	pacer *storage.Pacer,
) (*db.HistoryItem, error) {
	item, err := e.db.GetReviewItem(ctx, id)
	if err != nil {
		return nil, err
	}
	if !dryRun && strings.EqualFold(item.Status, "approved") {
		return nil, errors.New("该项目已批准入库")
	}

	var files []storage.Entry
	if strings.TrimSpace(item.FilesJSON) != "" {
		_ = json.Unmarshal([]byte(item.FilesJSON), &files)
	}
	entry := storage.Entry{
		ID:    item.SourceID,
		Name:  item.SourceName,
		IsDir: item.IsDir,
	}
	if len(files) == 0 && !entry.IsDir {
		files = []storage.Entry{entry}
	}

	effectiveType := effectiveReviewMediaType(item)
	if effectiveType == "" {
		return nil, errors.New("尚未识别分类，请先在工作台指定目标分类后再入库")
	}
	effectiveNumber := strings.TrimSpace(item.ManualNumber)
	if effectiveNumber == "" {
		effectiveNumber = strings.TrimSpace(item.DetectedNumber)
	}

	catCfg, catExists := cfg.CategoryByID(effectiveType)
	if !catExists {
		catCfg = synthesizeFallbackCategory(effectiveType, cfg)
	}

	existingMovie, existingCands := unmarshalScrapedPayload(item.ScrapedJSON)
	if strings.EqualFold(catCfg.Pipeline, config.PipelineScrape) && !strings.EqualFold(catCfg.Scraper, config.ScraperTPDB) && effectiveNumber == "" && existingMovie == nil {
		return nil, errors.New("缺少有效番号，请先填写番号或切换分类后再入库")
	}

	mtClient := metatube.NewClientFromConfig(cfg.MetaTube)
	advisor := ai.NewAdvisorFromConfig(cfg.Ai)
	aliases := e.loadTitleAliases(ctx)
	effectiveRoute := resolveEffectiveRoute(cfg, effectiveBackendName(cfg, client), item.SourceID, item.RouteHint)
	plan, err := buildResourcePlan(ctx, entry, files, effectiveRoute, cfg, mtClient, advisor, planOptions{
		OverrideType:   effectiveType,
		OverrideNumber: effectiveNumber,
		OverrideTitle:  strings.TrimSpace(item.ManualTitle),
		ExistingMovie:  existingMovie,
		ExistingCands:  existingCands,
		LiveScrape:     false,
		Aliases:        aliases,
		TrackAliasHits: !dryRun,
		IncrementHit: func(pattern string) {
			if e.db != nil {
				_ = e.db.IncrementAliasHits(context.Background(), pattern)
			}
		},
	})
	if err != nil {
		return nil, err
	}
	if plan.NoVideo {
		return nil, errors.New("未找到合格视频文件，无法执行入库")
	}

	libRef := categoryLibraryDirFallback(cfg, catCfg)
	if strings.TrimSpace(libRef) == "" {
		return nil, fmt.Errorf("目标库 (%s) 未配置", plan.MediaType)
	}
	libDirID, err := client.ResolveDir(ctx, libRef)
	if err != nil {
		return nil, err
	}

	customMsg := "工作台手动批准入库"
	if dryRun {
		customMsg = "工作台预演确认"
	}
	hist, err := e.executeIngestWithCover(ctx, cfg, client, pacer, entry, libDirID, joinDisplayPath(item.SourceDir, item.SourceName), item.SourceName, plan, 0, dryRun, customMsg)
	if err != nil {
		return nil, err
	}

	if !dryRun {
		if err := e.db.UpdateReviewItemStatus(ctx, item.ID, "approved"); err != nil {
			return nil, err
		}
		if strings.EqualFold(catCfg.Pipeline, config.PipelineClean) && strings.TrimSpace(item.ManualTitle) != "" {
			if autoPlan, aErr := buildResourcePlan(ctx, entry, files, effectiveRoute, cfg, mtClient, advisor, planOptions{
				OverrideType: effectiveType,
				AllowAI:      false,
				Aliases:      aliases,
			}); aErr == nil && autoPlan != nil {
				e.recordCNLearnCorrection(ctx, item.ID, item.SourceName, autoPlan.CleanTitle, plan.CleanTitle)
			}
		}
		e.scheduleEmbyPostIngest(cfg, []db.HistoryItem{*hist})
	}
	e.logf("INFO", "workbench", 0, "%s #%d (%s -> %s)", hist.Message, item.ID, item.SourceName, plan.TargetDir)
	return hist, nil
}

// DismissReviewItem marks a review item as dismissed without touching cloud files.
func (e *Engine) DismissReviewItem(ctx context.Context, id int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return e.db.UpdateReviewItemStatus(ctx, id, "dismissed")
}

// splitSandboxInput splits optional "folder/file" (or "folder\file") input while keeping pure filenames intact.
func splitSandboxInput(raw string) (dirPart string, baseName string) {
	normPath := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	normPath = strings.Trim(normPath, "/")
	idx := strings.LastIndex(normPath, "/")
	if idx < 0 {
		return "", normPath
	}
	return strings.TrimSpace(normPath[:idx]), strings.TrimSpace(normPath[idx+1:])
}

// TestSandbox evaluates input filenames or "folder/file" paths offline or against MetaTube without touching cloud storage.
func (e *Engine) TestSandbox(ctx context.Context, inputs []string, routeMode string, liveScrape bool) ([]SandboxResultItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	mtClient := metatube.NewClientFromConfig(cfg.MetaTube)
	aliases := e.loadTitleAliases(ctx)
	mode := strings.ToLower(strings.TrimSpace(routeMode))
	if mode == "" {
		mode = "mixed"
	} else if mode != "mixed" {
		if cat, ok := cfg.CategoryByID(mode); ok {
			mode = cat.ID
		} else {
			mode = "mixed"
		}
	}

	type sandboxEntry struct {
		raw      string
		dirPart  string
		baseName string
		parsed   jav.ParseResult
		serial   cleaner.SerialInfo
	}

	entries := make([]sandboxEntry, 0, len(inputs))
	groupedJavNames := make(map[string][]string)
	cnMaxOrderByDir := make(map[string]int)

	for _, raw := range inputs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		dirPart, baseName := splitSandboxInput(trimmed)
		p := jav.ParseName(baseName)
		if dirPart != "" {
			dp := jav.ParseName(dirPart)
			if javMatchRank(dp, false) > javMatchRank(p, true) {
				p = dp
			}
			// Merge suffix flags between directory and file names.
			baseParsed := jav.ParseName(baseName)
			if dp.HasChineseSub || baseParsed.HasChineseSub {
				p.HasChineseSub = true
			}
			if dp.IsUncensored || baseParsed.IsUncensored {
				p.IsUncensored = true
			}
		}

		var si cleaner.SerialInfo
		if dirPart != "" && !cleaner.IsGenericDirName(dirPart) {
			si = cleaner.ParseSerialVideoWithOptions(baseName, cfg.Words, cfg.Words.NormalizeSimplified)
			if si.IsSerial && !si.CustomLabel && si.Order > cnMaxOrderByDir[dirPart] {
				cnMaxOrderByDir[dirPart] = si.Order
			}
		}

		entries = append(entries, sandboxEntry{
			raw:      trimmed,
			dirPart:  dirPart,
			baseName: baseName,
			parsed:   p,
			serial:   si,
		})

		if p.IsJAV {
			groupKey := p.Number
			if dirPart != "" {
				groupKey = "dir:" + dirPart
			}
			if groupKey != "" {
				groupedJavNames[groupKey] = append(groupedJavNames[groupKey], baseName)
			}
		}
	}

	partsByGroup := make(map[string]map[string]int, len(groupedJavNames))
	for key, groupInputs := range groupedJavNames {
		if len(groupInputs) > 1 {
			partsByGroup[key] = jav.DetectFolderParts(groupInputs)
		}
	}

	maxLen := cfg.Jav.MaxTitleLen
	if maxLen <= 0 {
		maxLen = 60
	}

	var tpdbClient *tpdb.Client
	tpdbReady := cfg.TPDB.Enabled && strings.TrimSpace(cfg.TPDB.APIKey) != ""
	if liveScrape && tpdbReady {
		tpdbClient = tpdb.NewClient(cfg.TPDB.BaseURL, cfg.TPDB.APIKey, time.Duration(cfg.TPDB.TimeoutSec)*time.Second)
	}

	results := make([]SandboxResultItem, 0, len(entries))
	for _, ent := range entries {
		classifyName := ent.baseName
		if ent.dirPart != "" {
			classifyName = ent.dirPart
		}
		clf := ClassifyEntry(ctx, classifyName, []storage.Entry{{Name: ent.baseName}}, mode, "", cfg, nil, false)
		if clf.Ambiguous || strings.TrimSpace(clf.CategoryID) == "" {
			results = append(results, SandboxResultItem{
				Input:     ent.raw,
				MediaType: "",
				Message:   "未能自动识别分类",
			})
			continue
		}

		cat, ok := cfg.CategoryByID(clf.CategoryID)
		if !ok {
			cat = synthesizeFallbackCategory(clf.CategoryID, cfg)
		}
		libDir := categoryLibraryDirFallback(cfg, cat)

		resItem := SandboxResultItem{
			Input:     ent.raw,
			MediaType: cat.ID,
		}
		ext := filepathExtLower(ent.baseName)

		runCleanSandbox := func(note string) {
			titleSrc := ent.baseName
			if ent.dirPart != "" {
				titleSrc = cleaner.ChooseTitleSource(ent.dirPart, ent.baseName)
			}
			cleanTitle := cleanCNTitleWithAliases(titleSrc, maxLen, cfg.Words, aliases, false, nil)
			cleanTitle = sanitizeCNTitle(cleanTitle, maxLen)
			if cleanTitle == "" {
				cleanTitle = "未命名视频"
			}
			targetDir := joinDisplayPath(libDir, cleanTitle)
			targetFile := ""
			if ext != "" {
				if ent.serial.IsSerial {
					padWidth := 2
					if cnMaxOrderByDir[ent.dirPart] >= 100 {
						padWidth = 3
					}
					label := cleaner.FormatSerialLabel(ent.serial, padWidth)
					fileStem := sanitizeCNTitle(cleanTitle+" "+label, maxLen+len([]rune(label))+1)
					targetFile = fileStem + ext
				} else {
					targetFile = cleanTitle + ext
				}
			}
			resItem.CleanTitle = cleanTitle
			resItem.TargetDir = targetDir
			resItem.TargetFile = targetFile
			resItem.TargetPath = joinDisplayPath(targetDir, targetFile)
			resItem.Message = note
		}

		switch strings.ToLower(strings.TrimSpace(cat.Pipeline)) {
		case config.PipelineClean:
			runCleanSandbox("")

		case config.PipelineArchive:
			titleSrc := strings.TrimSuffix(ent.baseName, ext)
			if ent.dirPart != "" && !cleaner.IsGenericDirName(ent.dirPart) {
				titleSrc = ent.dirPart
			}
			archiveTitle := cleanArchiveName(titleSrc, cfg.Words, maxLen)
			if archiveTitle == "" {
				archiveTitle = sanitizeCNTitle(titleSrc, maxLen)
			}
			if archiveTitle == "" {
				archiveTitle = "未命名归档"
			}
			targetDir := joinDisplayPath(libDir, archiveTitle)
			targetFile := ""
			if ext != "" {
				fileStem := cleanArchiveName(strings.TrimSuffix(ent.baseName, ext), cfg.Words, maxLen)
				if fileStem == "" {
					fileStem = archiveTitle
				}
				targetFile = fileStem + ext
			}
			resItem.CleanTitle = archiveTitle
			resItem.TargetDir = targetDir
			resItem.TargetFile = targetFile
			resItem.TargetPath = joinDisplayPath(targetDir, targetFile)

		case config.PipelineScrape:
			if strings.EqualFold(cat.Scraper, config.ScraperTPDB) {
				if !tpdbReady {
					runCleanSandbox("TPDB 未配置，已按清洗模式处理")
					break
				}
				var movie *metatube.MovieInfo
				if liveScrape && tpdbClient != nil {
					q := ent.baseName
					if ent.dirPart != "" && !cleaner.IsGenericDirName(ent.dirPart) {
						q = ent.dirPart
					}
					scrapeRes, scrapeErr := tpdbClient.ScrapeFilename(ctx, q)
					if scrapeErr != nil && ctx.Err() == nil && q != ent.baseName && ent.baseName != "" {
						if res2, err2 := tpdbClient.ScrapeFilename(ctx, ent.baseName); err2 == nil {
							scrapeRes = res2
							scrapeErr = nil
						}
					}
					if scrapeErr != nil {
						resItem.ScrapeError = scrapeErr.Error()
					} else if scrapeRes != nil {
						m := scrapeRes.Movie
						movie = &m
						resItem.Movie = movie
						resItem.ScrapedTitle = m.Title
						resItem.Actors = m.Actors
						resItem.Provider = m.Provider
						resItem.MovieID = m.ID
					}
				}

				fallbackTitle := sanitizeCNTitle(cleanCNTitleWithAliases(firstNonEmpty(ent.dirPart, ent.baseName), maxLen, cfg.Words, aliases, false, nil), maxLen)
				if fallbackTitle == "" {
					fallbackTitle = sanitizeCNTitle(strings.TrimSuffix(ent.baseName, ext), maxLen)
				}
				var meta jav.Meta
				if movie != nil {
					meta = buildJavMeta(firstNonEmpty(movie.Number, movie.ID), "", movie)
					resItem.Number = firstNonEmpty(strings.TrimSpace(movie.Number), strings.TrimSpace(movie.ID))
					resItem.CleanTitle = strings.TrimSpace(movie.Title)
				} else {
					meta = jav.Meta{Title: fallbackTitle}
					resItem.CleanTitle = fallbackTitle
				}

				dirTpl := strings.TrimSpace(cat.DirTemplate)
				if dirTpl == "" {
					dirTpl = "{studio}/{date} {title}"
				}
				fileTpl := strings.TrimSpace(cat.FileTemplate)
				if fileTpl == "" {
					fileTpl = "{studio} - {date} - {title}"
				}
				relDir := jav.RenderDir(dirTpl, meta, cfg.Jav)
				targetDir := joinDisplayPath(libDir, relDir)
				fileExt := ext
				if fileExt == "" {
					fileExt = ".mp4"
				}
				targetFile := jav.RenderFile(fileTpl, meta, fileExt, cfg.Jav)
				resItem.TargetDir = targetDir
				resItem.TargetFile = targetFile
				resItem.TargetPath = joinDisplayPath(targetDir, targetFile)
				break
			}

			// MetaTube / JAV sandbox path
			parsed := ent.parsed
			partNum := parsed.Part
			if cfg.Jav.KeepMultiParts {
				groupKey := parsed.Number
				if ent.dirPart != "" {
					groupKey = "dir:" + ent.dirPart
				}
				if gp, ok := partsByGroup[groupKey]; ok {
					if p, exists := gp[ent.baseName]; exists {
						partNum = p
					}
				}
			}
			suffix := jav.BuildSuffix(parsed, cfg.Jav)
			partStr := jav.FormatPart(partNum, cfg.Jav)

			resItem.Number = parsed.Number
			resItem.Suffix = suffix
			resItem.Part = partStr
			resItem.HasChineseSub = parsed.HasChineseSub
			resItem.IsUncensored = parsed.IsUncensored
			resItem.Confidence = parsed.Confidence

			var movie *metatube.MovieInfo
			if liveScrape {
				if !cfg.MetaTube.Enabled {
					resItem.ScrapeError = "MetaTube 未启用"
				} else if parsed.Number == "" {
					resItem.ScrapeError = "未识别到可用番号，跳过刮削"
				} else {
					scrapeRes, scrapeErr := mtClient.ScrapeByNumber(ctx, parsed.Number, cfg.MetaTube)
					if scrapeErr != nil {
						resItem.ScrapeError = scrapeErr.Error()
					} else if scrapeRes != nil {
						m := scrapeRes.Movie
						movie = &m
						resItem.Movie = movie
						resItem.ScrapedTitle = m.Title
						resItem.Actors = m.Actors
						resItem.Provider = m.Provider
						resItem.MovieID = m.ID
					}
				}
			}

			meta := buildJavMeta(parsed.Number, suffix, movie)
			meta.Part = partStr
			dirTpl := strings.TrimSpace(cat.DirTemplate)
			if dirTpl == "" {
				dirTpl = cfg.Jav.DirTemplate
			}
			fileTpl := strings.TrimSpace(cat.FileTemplate)
			if fileTpl == "" {
				fileTpl = cfg.Jav.FileTemplate
			}
			relDir := jav.RenderDir(dirTpl, meta, cfg.Jav)
			targetDir := joinDisplayPath(libDir, relDir)
			fileExt := ext
			if fileExt == "" {
				fileExt = ".mp4"
			}
			targetFile := jav.RenderFile(fileTpl, meta, fileExt, cfg.Jav)
			resItem.TargetDir = targetDir
			resItem.TargetFile = targetFile
			resItem.TargetPath = joinDisplayPath(targetDir, targetFile)
		}

		results = append(results, resItem)
	}

	return results, nil
}

func (e *Engine) schedulerLoop(ctx context.Context) {
	for {
		cfg, err := e.db.LoadConfig(ctx)
		if err != nil || !cfg.Engine.SchedulerEnabled || !cfg.Configured() {
			e.setNextRunAt(nil)
			select {
			case <-ctx.Done():
				return
			case <-e.schedWake:
				continue
			}
		}

		pollSec := cfg.Engine.PollSeconds
		if pollSec <= 0 {
			pollSec = 1800
		}
		maxJitterSec := pollSec / 10
		if maxJitterSec > 60 {
			maxJitterSec = 60
		}
		var jitter time.Duration
		if maxJitterSec > 0 {
			jitter = time.Duration(rand.IntN(maxJitterSec+1)) * time.Second
		}
		waitDur := time.Duration(pollSec)*time.Second + jitter
		nextAt := e.nowFn().Add(waitDur).Unix()
		e.setNextRunAt(&nextAt)

		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			e.setNextRunAt(nil)
			return
		case <-e.schedWake:
			timer.Stop()
			continue
		case <-timer.C:
			e.setNextRunAt(nil)
			_, _ = e.RunOnce(ctx, nil, "scheduler")
		}
	}
}

func (e *Engine) setNextRunAt(ts *int64) {
	e.stateMu.Lock()
	if ts == nil {
		e.nextRunAt = nil
	} else {
		v := *ts
		e.nextRunAt = &v
	}
	e.stateMu.Unlock()
	e.hub.PublishStatus(e.Status())
}

func (e *Engine) logf(level, module string, runID int64, format string, args ...any) {
	if e.db == nil {
		return
	}
	entry := &db.LogEntry{
		Ts:      e.nowFn().Unix(),
		Level:   level,
		Module:  module,
		RunID:   runID,
		Message: fmt.Sprintf(format, args...),
	}
	if err := e.db.InsertLog(context.Background(), entry); err == nil {
		e.hub.PublishLog(*entry)
	}
}

func buildReviewItemFromPlan(
	backend string,
	sourceDir string,
	entry storage.Entry,
	routeHint string,
	files []storage.Entry,
	plan *resourcePlan,
	reason string,
) *db.ReviewItem {
	filesJSON, _ := json.Marshal(files)
	return &db.ReviewItem{
		SourceKey:        fmt.Sprintf("%s:%s:%s", backend, routeHint, entry.ID),
		SourceDir:        sourceDir,
		SourceID:         entry.ID,
		SourceName:       entry.Name,
		IsDir:            entry.IsDir,
		RouteHint:        routeHint,
		FilesJSON:        string(filesJSON),
		DetectedType:     plan.MediaType,
		DetectedNumber:   plan.Number,
		JavSuffix:        plan.Suffix,
		Reason:           reason,
		Status:           "pending",
		ScrapedJSON:      marshalScrapedPayload(plan.Movie, plan.Candidates),
		PreviewTargetDir: plan.TargetDir,
		PreviewFilesJSON: marshalMoveTargets(plan.Moves),
		DeletedFilesJSON: marshalEntryNames(plan.Junk),
	}
}

func buildHistoryFromPlan(
	runID int64,
	ts int64,
	dryRun bool,
	sourcePath string,
	originalName string,
	plan *resourcePlan,
) *db.HistoryItem {
	item := &db.HistoryItem{
		RunID:        runID,
		Ts:           ts,
		DryRun:       dryRun,
		MediaType:    plan.MediaType,
		Action:       "ingested",
		OriginalName: originalName,
		SourcePath:   sourcePath,
		JavNumber:    plan.Number,
		JavSuffix:    plan.Suffix,
		TargetDir:    plan.TargetDir,
		KeptFiles:    extractMoveTargetNames(plan.Moves),
		DeletedFiles: extractEntryNames(plan.Junk),
		AiUsed:       plan.AiUsed,
		FileSize:     plan.FileSize,
		QualityTier:  plan.Quality.Tier,
		QualityJSON:  cleaner.MarshalQualityJSON(plan.Quality),
		Fingerprint:  computePlanFingerprint(originalName, plan),
	}
	if plan.Movie != nil {
		item.JavProvider = plan.Movie.Provider
		item.JavID = plan.Movie.ID
		item.JavTitle = plan.Movie.Title
		item.JavActors = plan.Movie.Actors
		if plan.Movie.CoverURL != "" {
			item.JavCoverURL = plan.Movie.CoverURL
		} else {
			item.JavCoverURL = plan.Movie.ThumbURL
		}
	} else if strings.TrimSpace(plan.CleanTitle) != "" {
		item.JavTitle = plan.CleanTitle
	}
	return item
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func extractMoveTargetNames(moves []fileMovePlan) []string {
	out := make([]string, len(moves))
	for i, m := range moves {
		out[i] = m.TargetName
	}
	return out
}

func marshalMoveTargets(moves []fileMovePlan) string {
	b, err := json.Marshal(extractMoveTargetNames(moves))
	if err != nil {
		return "[]"
	}
	return string(b)
}

func extractEntryNames(entries []storage.Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name
	}
	return out
}

func marshalEntryNames(entries []storage.Entry) string {
	b, err := json.Marshal(extractEntryNames(entries))
	if err != nil {
		return "[]"
	}
	return string(b)
}

func collectEntryNames(files []storage.Entry, fallbackName string) []string {
	if len(files) == 0 {
		if fallbackName == "" {
			return []string{}
		}
		return []string{fallbackName}
	}
	return extractEntryNames(files)
}

func (e *Engine) loadDismissedSourceKeys(ctx context.Context) map[string]struct{} {
	items, err := e.db.ListReviewItems(ctx, "dismissed")
	if err != nil || len(items) == 0 {
		return nil
	}
	keys := make(map[string]struct{}, len(items)*2)
	for _, it := range items {
		keys[it.SourceKey] = struct{}{}
		parts := strings.SplitN(strings.TrimSpace(it.SourceKey), ":", 3)
		if len(parts) == 3 {
			backend := strings.ToLower(strings.TrimSpace(parts[0]))
			rawID := strings.TrimSpace(it.SourceID)
			if rawID == "" {
				rawID = parts[2]
			}
			if normID := normalizeSourceID(backend, rawID); backend != "" && normID != "" {
				keys[backend+"::"+normID] = struct{}{}
			}
		}
	}
	return keys
}

func isDismissedMatch(dismissedKeys map[string]struct{}, sourceKey, backend, normID string) bool {
	if len(dismissedKeys) == 0 {
		return false
	}
	if _, ok := dismissedKeys[sourceKey]; ok {
		return true
	}
	b := strings.ToLower(strings.TrimSpace(backend))
	if b != "" && normID != "" {
		_, ok := dismissedKeys[b+"::"+normID]
		return ok
	}
	return false
}

func (e *Engine) isReviewDismissed(ctx context.Context, sourceKey string) bool {
	keys := e.loadDismissedSourceKeys(ctx)
	_, ok := keys[sourceKey]
	return ok
}

func (e *Engine) isReviewDismissedEntry(ctx context.Context, sourceKey, backend, normID string) bool {
	return isDismissedMatch(e.loadDismissedSourceKeys(ctx), sourceKey, backend, normID)
}

func closeIfCloser(v any) {
	if c, ok := v.(io.Closer); ok && c != nil {
		_ = c.Close()
	}
}
