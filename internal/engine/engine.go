package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/ai"
	"github.com/Agonie0v0/kurakeep/internal/artwork"
	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/emby"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/notify"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
	"github.com/Agonie0v0/kurakeep/internal/tpdb"
)

func isPathBasedBackend(backend string) bool {
	b := strings.ToLower(strings.TrimSpace(backend))
	return b == config.BackendCD2 || b == config.BackendLocal
}

func isCloudStorageBackend(cfg config.AppConfig, client storage.Client) bool {
	b := ""
	if client != nil {
		b = strings.ToLower(strings.TrimSpace(client.BackendName()))
	}
	if b == "" {
		b = strings.ToLower(strings.TrimSpace(effectiveBackendName(cfg, client)))
	}
	return b == config.Backend115 || b == config.BackendCD2
}

func joinBackendChildPath(parentDir, name string) string {
	return joinCD2ChildPath(parentDir, name)
}

func resolveSourceOSDir(client storage.Client, entry storage.Entry, sourceParentID string) string {
	var dirRef string
	switch {
	case entry.IsDir && strings.TrimSpace(entry.ID) != "":
		dirRef = entry.ID
	case strings.TrimSpace(sourceParentID) != "":
		dirRef = sourceParentID
	case strings.HasPrefix(strings.TrimSpace(entry.ID), "/"):
		dirRef = path.Dir(strings.TrimSpace(entry.ID))
	}
	if dirRef == "" {
		return ""
	}
	if client != nil {
		if resolver, ok := client.(storage.OSPathResolver); ok && resolver != nil {
			if osPath, resolved := resolver.ResolveOSPath(dirRef); resolved && osPath != "" {
				return osPath
			}
		}
	}
	if filepath.IsAbs(dirRef) {
		if st, err := os.Stat(dirRef); err == nil && st.IsDir() {
			return dirRef
		}
	}
	return ""
}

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
	ActiveTask       string `json:"active_task,omitempty"`
	Cancellable      bool   `json:"cancellable,omitempty"`
	Detail           string `json:"detail,omitempty"`
	StepCurrent      int    `json:"step_current,omitempty"`
	StepTotal        int    `json:"step_total,omitempty"`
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
	ScraperEnabled   bool   `json:"scraper_enabled"`
	ProvidersCount   int    `json:"providers_count"`
}

// SandboxResultItem mirrors frontend/src/types/api.ts SandboxResultItem.
type SandboxResultItem struct {
	Input           string                     `json:"input"`
	MediaType       string                     `json:"media_type"`
	Number          string                     `json:"number,omitempty"`
	Suffix          string                     `json:"suffix,omitempty"`
	Part            string                     `json:"part,omitempty"`
	HasChineseSub   bool                       `json:"has_chinese_sub,omitempty"`
	IsUncensored    bool                       `json:"is_uncensored,omitempty"`
	ResolutionTag   string                     `json:"resolution_tag,omitempty"`
	CustomSuffixes  []string                   `json:"custom_suffixes,omitempty"`
	Confidence      string                     `json:"confidence,omitempty"`
	CleanTitle      string                     `json:"clean_title,omitempty"`
	ScrapedTitle    string                     `json:"scraped_title,omitempty"`
	OriginalTitle   string                     `json:"original_title,omitempty"`
	TranslatedTitle string                     `json:"translated_title,omitempty"`
	Actors          []string                   `json:"actors,omitempty"`
	Provider        string                     `json:"provider,omitempty"`
	MovieID         string                     `json:"movie_id,omitempty"`
	ScrapeError     string                     `json:"scrape_error,omitempty"`
	TargetDir       string                     `json:"target_dir,omitempty"`
	TargetFile      string                     `json:"target_file,omitempty"`
	TargetPath      string                     `json:"target_path,omitempty"`
	Message         string                     `json:"message,omitempty"`
	Movie           *metadata.Movie            `json:"movie,omitempty"`
	FieldTraces     []metadata.FieldTrace      `json:"field_traces,omitempty"`
	Warnings        []string                   `json:"warnings,omitempty"`
	ProviderTraces  []metadata.ProviderTrace   `json:"provider_traces,omitempty"`
	Candidates      []metadata.SearchCandidate `json:"candidates,omitempty"`
}

// ReviewRescrapeOptions configures review item re-scraping (number, URL, candidate, or field locking).
type ReviewRescrapeOptions struct {
	PlanID        int64    `json:"plan_id,omitempty"`
	Number        string   `json:"number,omitempty"`
	MediaType     string   `json:"media_type,omitempty"`
	Provider      string   `json:"provider,omitempty"`
	MovieID       string   `json:"movie_id,omitempty"`
	ManualTitle   string   `json:"manual_title,omitempty"`
	URL           string   `json:"url,omitempty"`
	Providers     []string `json:"providers,omitempty"`
	LockedFields  []string `json:"locked_fields,omitempty"`
	TargetDir     *string  `json:"target_dir,omitempty"`
	TargetDirMode *string  `json:"target_dir_mode,omitempty"`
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
	db                *db.DB
	hub               *Hub
	coverSvc          *cover.Service
	strmSvc           *strm.Service
	storageFactory    func(config.AppConfig) (storage.Client, error)
	scraperFactory    func(config.AppConfig) (*scraper.Engine, error)
	artworkDownloader *artwork.Downloader
	subtitleRegistry  *subtitle.Registry
	actorAvatarHook   func(ctx context.Context, names []string, hints map[string]string) map[string]string
	actressChecker    func(string) bool
	nowFn             func() time.Time
	delayOverride     bool
	delayMin          time.Duration
	delayMax          time.Duration

	runMu   sync.Mutex
	stateMu sync.RWMutex
	// Accessed under runMu. Previews never consume the next live batch.
	articleCursor, previewCursor, workbenchCursor articleScanCursor

	running       bool
	phase         string
	activeTask    string
	cancellable   bool
	detail        string
	stepCurrent   int
	stepTotal     int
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
	runWG       sync.WaitGroup

	offlineWake         chan struct{}
	offlinePollInterval time.Duration
	offlineMu           sync.Mutex
	offlineActiveSeen   map[string]struct{}

	inboxCacheMu       sync.RWMutex
	inboxCacheSig      string
	inboxMutationSeq   uint64
	inboxChildrenSeq   uint64
	inboxCache         map[string]*inboxCacheEntry
	inboxChildrenCache map[string]*inboxChildrenCacheEntry

	lastBackupErrAt    time.Time
	lastDeadlinkErrAt  time.Time
	lastOfflineErrAt   time.Time
	lastReplPurgeErrAt time.Time
	lastStrmSyncErrAt  time.Time

	integMu      sync.Mutex
	notifier     *notify.Notifier
	embyClient   *emby.Client
	pollerCancel context.CancelFunc
	pollerDone   chan struct{}
	pollerKey    string
	bgWG         sync.WaitGroup

	purgeMu               sync.Mutex
	selfDeletedPaths      map[string]time.Time
	webhookDedup          map[string]time.Time
	webhookDeleteTimes    []time.Time
	webhookCircuitAlertAt time.Time

	bgTasks *BgTaskRegistry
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
		db:                database,
		hub:               hub,
		coverSvc:          cover.NewService(coverDir),
		strmSvc:           &strm.Service{EntryPickCode: func(ent storage.Entry) string { return ent.PickCode }},
		storageFactory:    storage.NewClientFactory(),
		nowFn:             time.Now,
		phase:             "idle",
		baseCtx:           context.Background(),
		schedWake:         make(chan struct{}, 1),
		offlineWake:       make(chan struct{}, 1),
		offlineActiveSeen: make(map[string]struct{}),
		selfDeletedPaths:  make(map[string]time.Time),
		webhookDedup:      make(map[string]time.Time),
		bgTasks:           NewBgTaskRegistry(),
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

// SetActorAvatarHook registers an optional callback that ensures scraped actors have cached avatars
// and returns normalized actor name -> avatar_url mappings for NFO rendering.
func (e *Engine) SetActorAvatarHook(fn func(ctx context.Context, names []string, hints map[string]string) map[string]string) {
	if e == nil {
		return
	}
	e.stateMu.Lock()
	e.actorAvatarHook = fn
	e.stateMu.Unlock()
}

func (e *Engine) getActorAvatarHook() func(ctx context.Context, names []string, hints map[string]string) map[string]string {
	if e == nil {
		return nil
	}
	e.stateMu.RLock()
	fn := e.actorAvatarHook
	e.stateMu.RUnlock()
	return fn
}

// SetActressChecker registers an optional local actress whitelist checker passed into scraped merges.
func (e *Engine) SetActressChecker(fn func(string) bool) {
	if e == nil {
		return
	}
	e.stateMu.Lock()
	e.actressChecker = fn
	e.stateMu.Unlock()
}

func (e *Engine) getActressChecker() func(string) bool {
	if e == nil {
		return nil
	}
	e.stateMu.RLock()
	fn := e.actressChecker
	e.stateMu.RUnlock()
	return fn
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

	e.schedWG.Add(7)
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
	go func() {
		defer e.schedWG.Done()
		e.offlineWatchLoop(bgCtx)
	}()
	go func() {
		defer e.schedWG.Done()
		e.replacementPurgeLoop(bgCtx)
	}()
	go func() {
		defer e.schedWG.Done()
		e.strmSyncLoop(bgCtx)
	}()
	if e.db != nil {
		if cfg, err := e.db.LoadConfig(bgCtx); err == nil {
			e.syncIntegrations(cfg)
			if cfg.Engine.AutoOrganizeOffline {
				select {
				case e.offlineWake <- struct{}{}:
				default:
				}
			}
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
	e.runWG.Wait()
	e.bgWG.Wait()
}

// NotifyConfigChanged wakes the scheduler to recompute nextRunAt, refreshes integrations, and broadcasts updated status.
func (e *Engine) NotifyConfigChanged() {
	_ = e.ReloadConfigAndNotify(e.effectiveCtx())
	select {
	case e.schedWake <- struct{}{}:
	default:
	}
	select {
	case e.offlineWake <- struct{}{}:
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
	return e.StatusWithConfig(cfg)
}

// StatusWithConfig combines live progress with the caller's config snapshot.
func (e *Engine) StatusWithConfig(cfg config.AppConfig) SystemStatus {
	e.stateMu.RLock()
	st := SystemStatus{
		Running:          e.running,
		Phase:            e.phase,
		ActiveTask:       e.activeTask,
		Cancellable:      e.cancellable,
		Detail:           e.detail,
		StepCurrent:      e.stepCurrent,
		StepTotal:        e.stepTotal,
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
		ScraperEnabled:   cfg.Scraper.Enabled,
		ProvidersCount:   countEnabledProviders(cfg),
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

// CancelCurrentRun signals any running organizer or cancellable maintenance task to stop gracefully.
func (e *Engine) CancelCurrentRun() bool {
	e.stateMu.Lock()
	if !e.running || !e.cancellable || e.cancelCurrent == nil {
		e.stateMu.Unlock()
		return false
	}
	cancel := e.cancelCurrent
	e.phase = "cancelling"
	e.stateMu.Unlock()

	cancel()
	if e.hub != nil {
		e.hub.PublishStatus(e.Status())
	}
	return true
}

func runTriggerTaskLabel(trigger string, dryRun bool) string {
	if dryRun {
		return "预览整理"
	}
	switch strings.ToLower(strings.TrimSpace(trigger)) {
	case "scheduler", "schedule":
		return "定时整理"
	case "offline_auto":
		return "离线自动整理"
	case "inbox_organize":
		return "手动整理"
	case "review_approve", "review_batch":
		return "待确认批准"
	case "scoped":
		return "指定目录整理"
	case "telegram":
		return "Telegram 整理"
	default:
		return "整理收件箱"
	}
}

func (e *Engine) busyError(sentinel error) error {
	e.stateMu.RLock()
	task := strings.TrimSpace(e.activeTask)
	e.stateMu.RUnlock()
	if task == "" {
		return sentinel
	}
	return fmt.Errorf("%w（当前正在执行：%s）", sentinel, task)
}

// StartRun validates configuration, creates a RunRecord, and executes the run asynchronously.
func (e *Engine) StartRun(dryRunOverride *bool, trigger string) (int64, error) {
	if !e.runMu.TryLock() {
		return 0, e.busyError(ErrAlreadyRunning)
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

	e.runWG.Add(1)
	go func() {
		defer e.runWG.Done()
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
		return nil, e.busyError(ErrAlreadyRunning)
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
	e.activeTask = runTriggerTaskLabel(trigger, dryRun)
	e.cancellable = true
	e.detail = ""
	e.stepCurrent = 0
	e.stepTotal = 0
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

func (e *Engine) updateStepProgress(phase, detail string, stepCur, stepTotal int) {
	e.stateMu.Lock()
	if phase != "" && e.phase != "cancelling" {
		e.phase = phase
	}
	e.detail = detail
	if stepCur >= 0 {
		e.stepCurrent = stepCur
	}
	if stepTotal >= 0 {
		e.stepTotal = stepTotal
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

func (e *Engine) updateOpsWithDetail(ops, maxOps int, detail string) {
	e.stateMu.Lock()
	e.opsUsed = ops
	if maxOps > 0 {
		e.maxOps = maxOps
	}
	if trimmed := strings.TrimSpace(detail); trimmed != "" {
		e.detail = trimmed
	}
	e.stateMu.Unlock()
	e.hub.PublishStatus(e.Status())
}

func (e *Engine) newTrackedPacer(ctx context.Context, cfg config.AppConfig, dryRun bool, runID int64) *storage.Pacer {
	mult := 1.0
	if !dryRun {
		mult = e.loadRiskBackoffMultiplier(ctx, cfg)
	}
	level := "INFO"
	if dryRun {
		level = "DEBUG"
	}
	backoffSuffix := ""
	if !dryRun && mult > 1 {
		backoffSuffix = fmt.Sprintf(" (风控退避 x%s)", strconv.FormatFloat(mult, 'f', -1, 64))
	}
	return e.newPacerWithBackoff(ctx, cfg, dryRun, func(ops, maxOps int, what string, _ bool) {
		detail := strings.TrimSpace(what)
		if detail != "" && backoffSuffix != "" {
			detail += backoffSuffix
		}
		e.updateOpsWithDetail(ops, maxOps, detail)
		if maxOps > 0 {
			e.logf(level, "pacer", runID, "[%d/%d] %s%s", ops, maxOps, what, backoffSuffix)
		} else {
			e.logf(level, "pacer", runID, "[%d] %s%s", ops, what, backoffSuffix)
		}
	})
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
	rec.FinishedAt = nowUnix
	// Persist the terminal state before publishing the in-memory idle state.
	// Callers use Running=false as the signal that the run record is readable.
	_ = e.db.UpdateRun(context.Background(), rec)

	e.stateMu.Lock()
	e.running = false
	e.phase = "idle"
	e.activeTask = ""
	e.cancellable = false
	e.detail = ""
	e.stepCurrent = 0
	e.stepTotal = 0
	e.currentRunID = 0
	e.cancelCurrent = nil
	e.lastRunAt = &nowUnix
	if errMsg != "" {
		e.lastError = errMsg
	}
	e.stateMu.Unlock()
	e.hub.PublishStatus(e.Status())
}

type inboxWorkItem struct {
	entry        storage.Entry
	inboxRef     string
	inboxID      string
	routeHint    string
	article      *articleSource
	groupedFiles []storage.Entry
	groupTitle   string
}

func (e *Engine) executeRun(ctx context.Context, rec *db.RunRecord, cfg config.AppConfig, dryRun bool) error {
	return e.executeRunWithScope(ctx, rec, cfg, dryRun, nil)
}

func (e *Engine) executeRunWithScope(ctx context.Context, rec *db.RunRecord, cfg config.AppConfig, dryRun bool, scope *ScopedOrganizeRequest) error {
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

	advisor := ai.NewAdvisorFromConfig(cfg.Ai)
	aliases := e.loadTitleAliases(ctx)
	var liveIngested []db.HistoryItem
	pacer := e.newTrackedPacer(ctx, cfg, dryRun, rec.ID)

	scraperEng, err := e.NewScraperEngine(cfg)
	if err != nil {
		return e.abortRun(ctx, rec, pacer, advisor, dryRun, formatScraperInitError(err))
	}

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

	dismissedMap := e.loadDismissedUpdatedAtMap(ctx)
	var (
		workItems []inboxWorkItem
		reserved  map[string]struct{}
	)
	if scope != nil {
		workItems, reserved, err = e.collectScopedSourceItems(ctx, client, cfg, *scope)
		if err != nil {
			return e.abortRun(ctx, rec, pacer, advisor, dryRun, err)
		}
	} else {
		cursor := &e.articleCursor
		if dryRun {
			cursor = &e.previewCursor
		}
		skipPending := rec.Trigger == "scheduler" && !dryRun
		workItems, reserved, err = e.collectInboxBatchWithOptions(ctx, client, cfg, cfg.Engine.MaxItemsPerRun, cursor, dismissedMap, !cfg.Replacement.Enabled, skipPending)
		if err != nil {
			return e.abortRun(ctx, rec, pacer, advisor, dryRun, err)
		}
		if !dryRun {
			e.previewCursor = e.articleCursor
		}
	}

	backend := effectiveBackendName(cfg, client)
	isPathBased := isPathBasedBackend(client.BackendName())
	var resMatcher *pendingReservationMatcher
	if scope == nil {
		resMatcher, err = e.newPendingReservationMatcher(ctx, client, cfg, backend, false, !cfg.Replacement.Enabled)
		if err != nil {
			return e.abortRun(ctx, rec, pacer, advisor, dryRun, err)
		}
	}
	var offlineSnap offlineTaskSnapshot
	var hasArticle bool
	for _, item := range workItems {
		if item.article != nil {
			hasArticle = true
			break
		}
	}
	if hasArticle || rec.Trigger == "offline_auto" || (cfg.Engine.AutoOrganizeOffline && e.hasTrackedOrActiveOfflineTasks(ctx)) {
		offlineSnap, err = loadOfflineTaskSnapshotForBatch(ctx, client, cfg, hasArticle)
		if err != nil && hasArticle {
			return e.abortRun(ctx, rec, pacer, advisor, dryRun, fmt.Errorf("Article 任务状态查询失败，已暂停本轮整理: %w", err))
		}
	}
	tgPromptsSent := 0
	reviewInput := planSnapshotInput{Client: client}
	reviewInput.applyScope(scope)

	cleanMatcher := newCleanTargetMatcher(client, cfg, aliases)
	looseNames := make([]string, 0, len(workItems))
	for _, wi := range workItems {
		if !wi.entry.IsDir && len(wi.groupedFiles) == 0 && cleaner.IsVideo(wi.entry.Name) {
			looseNames = append(looseNames, wi.entry.Name)
		}
	}
	cleanMatcher.Precluster(looseNames)

	rec.EntriesTotal = len(workItems)
	e.updateRunProgress("scanning", 0, len(workItems))
	e.logf("INFO", "engine", rec.ID, "扫描完成，共发现 %d 个待处理条目", len(workItems))

	for idx, item := range workItems {
		if ctx.Err() != nil {
			finalErr = e.abortRun(ctx, rec, pacer, advisor, dryRun, &storage.StopRunError{Message: "任务已取消", Err: ctx.Err()})
			return finalErr
		}

		e.updateRunProgress("scanning", idx, len(workItems))
		if resMatcher != nil && resMatcher.isEntryFullyReserved(ctx, client, cfg, item.routeHint, item.article, item.inboxID, item.inboxRef, item.entry, reserved) {
			rec.SkippedCount++
			continue
		}
		if msg := offlineSnap.skipReasonForItem(backend, item); msg != "" {
			rec.SkippedCount++
			_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
				RunID:        rec.ID,
				Ts:           e.nowFn().Unix(),
				DryRun:       dryRun,
				MediaType:    item.routeHint,
				Action:       "skipped",
				OriginalName: item.entry.Name,
				SourcePath:   joinDisplayPath(item.inboxRef, item.entry.Name),
				Message:      msg,
			})
			e.logf("INFO", "offline", rec.ID, "%s: %s", msg, item.entry.Name)
			e.updateRunProgress("scanning", idx+1, len(workItems))
			continue
		}

		files, fileParents, fileRelDirs, err := collectWorkItemFiles(ctx, client, item, reserved)
		if err != nil {
			if isStopRunError(err) || ctx.Err() != nil {
				return e.abortRun(ctx, rec, pacer, advisor, dryRun, err)
			}
			if isNotFoundError(err) {
				rec.SkippedCount++
				e.logf("INFO", "engine", rec.ID, "扫描时源条目已不存在，跳过: %s (%v)", item.entry.Name, err)
				e.updateRunProgress("scanning", idx+1, len(workItems))
				continue
			}
			enqueued, upErr := e.enqueueOrSimulateReview(
				ctx,
				rec,
				cfg,
				dryRun,
				backend,
				reviewInput,
				item,
				[]storage.Entry{},
				&resourcePlan{NeedsReview: true, Reason: err.Error()},
				err.Error(),
				"",
				"转入待确认队列: "+err.Error(),
				dismissedMap,
				&tgPromptsSent,
			)
			if upErr != nil {
				return e.abortRun(ctx, rec, pacer, advisor, dryRun, upErr)
			}
			if enqueued {
				e.logf("WARN", "engine", rec.ID, "收集目录资源受限 (%v)，已转入待确认队列并继续后续任务: %s", err, item.entry.Name)
			}
			e.updateRunProgress("scanning", idx+1, len(workItems))
			continue
		}

		if item.article != nil && articleIncomplete(item.entry, files) {
			rec.SkippedCount++
			e.logf("INFO", "article", rec.ID, "存在下载临时文件，保留原处: %s", joinDisplayPath(item.inboxRef, item.entry.Name))
			e.updateRunProgress("scanning", idx+1, len(workItems))
			continue
		}
		bypassSettling := item.article == nil && rec.Trigger == "offline_auto" && offlineSnap.matchesDoneTask(backend, item)
		if !bypassSettling {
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
		}

		var initialHashes map[string]string
		if !dryRun {
			initialHashes = captureInitialLocalCleanableHashes(ctx, client, cfg, files)
		}

		units, wasSplit := splitWorkUnitsIfMultiWork(ctx, client, item, files, fileParents, fileRelDirs, cfg)
		var splitCleanup splitSourceCleanup
		splitCatID := item.routeHint
		if scope != nil && scope.CategoryID != "" {
			splitCatID = scope.CategoryID
		}
		splitCleanBelowMin := strings.EqualFold(cfg.CategoryPipeline(splitCatID), config.PipelineClean)
		if wasSplit {
			rec.EntriesTotal += len(units) - 1
			if !dryRun {
				splitCleanup = prepareSplitSourceCleanup(ctx, client, cfg, files, initialHashes, splitCleanBelowMin)
			}
		}
		splitAllHandled := true
		splitAllDestructive := true
		splitAllClean := true

		for _, unit := range units {
			unitEntry := unit.entry
			if resMatcher != nil && resMatcher.isUnitReserved(item.inboxRef, unit) {
				splitAllHandled = false
				rec.SkippedCount++
				continue
			}
			unitFiles := unit.files
			unitRelDirs := fileRelDirs
			if wasSplit || unit.fileRelDirs != nil {
				unitRelDirs = unit.fileRelDirs
			}
			unitItem := item
			unitItem.entry = unitEntry
			if unit.sourceParentID != "" {
				unitItem.inboxID = unit.sourceParentID
			}

			if scope == nil && e.db != nil {
				unitNormID := normalizeSourceID(backend, unitEntry.ID)
				unitEffectiveRoute := resolveEffectiveRoute(cfg, backend, unitNormID, item.routeHint)
				unitSourceKey := fmt.Sprintf("%s:%s:%s", backend, unitEffectiveRoute, unitNormID)
				existingRev, findErr := e.db.FindPendingReviewBySource(ctx, backend, unitSourceKey, unitNormID)
				if findErr == nil && existingRev != nil &&
					(strings.TrimSpace(existingRev.ManualType) != "" ||
						strings.TrimSpace(existingRev.ManualNumber) != "" ||
						strings.TrimSpace(existingRev.ManualTitle) != "" ||
						strings.TrimSpace(existingRev.ManualTargetDir) != "") {
					rec.SkippedCount++
					splitAllHandled = false
					e.logf("INFO", "engine", rec.ID, "条目在待确认队列中存在人工修订，跳过自动整理以避免覆盖: %s", unitEntry.Name)
					continue
				}
			}

			if item.routeHint == "mixed" || strings.EqualFold(cfg.CategoryPipeline(item.routeHint), config.PipelineScrape) {
				e.updateRunProgress("scraping", idx, len(workItems))
			} else {
				e.updateRunProgress("organizing", idx, len(workItems))
			}

			overrideType := ""
			if scope != nil && scope.CategoryID != "" {
				overrideType = scope.CategoryID
			}
			plan, err := buildResourcePlan(ctx, unitEntry, unitFiles, item.routeHint, cfg, scraperEng, advisor, planOptions{
				Article:        item.article,
				OverrideType:   overrideType,
				LiveScrape:     true,
				AllowAI:        true,
				Aliases:        aliases,
				TrackAliasHits: !dryRun,
				IncrementHit: func(pattern string) {
					if e.db != nil {
						_ = e.db.IncrementAliasHits(context.Background(), pattern)
					}
				},
				SourceParentID:   unitItem.inboxID,
				SourceDirPath:    resolveSourceOSDir(client, unitEntry, unitItem.inboxID),
				FileRelDirs:      unitRelDirs,
				GroupFolderTitle: item.groupTitle,
				CleanMatcher:     cleanMatcher,
			})
			if err != nil {
				return e.abortRun(ctx, rec, pacer, advisor, dryRun, err)
			}
			if !dryRun && initialHashes != nil {
				plan.SourceHashes = initialHashes
			}
			plan.FileParents = unitFileParents(unitFiles, fileParents, unitItem.inboxID)
			if len(unitRelDirs) > 0 {
				plan.FileRelDirs = unitRelDirs
			}
			reviewInput.applyOverrides(plan)
			if !isDestructiveOrganizeMode(plan.OrganizeMode) {
				splitAllDestructive = false
			}
			if !strings.EqualFold(cfg.CategoryPipeline(plan.MediaType), config.PipelineClean) {
				splitAllClean = false
			}

			if item.article != nil && plan.NoVideo {
				rec.SkippedCount++
				e.logf("INFO", "article", rec.ID, "无合格视频，保留原处: %s", joinDisplayPath(item.inboxRef, unitEntry.Name))
				splitAllHandled = false
				continue
			}

			// Hold ambiguous mixed-inbox entries, conflicts, or protected-file conflicts for manual confirmation.
			if plan.NeedsReview {
				enqueued, upErr := e.enqueueOrSimulateReview(ctx, rec, cfg, dryRun, backend, reviewInput, unitItem, unitFiles, plan, plan.Reason, plan.MediaType, "转入待确认队列: "+plan.Reason, dismissedMap, &tgPromptsSent)
				if upErr != nil {
					return e.abortRun(ctx, rec, pacer, advisor, dryRun, upErr)
				}
				if enqueued {
					e.logf("WARN", "mixed", rec.ID, "%s，转入待确认队列: %s", plan.Reason, unitEntry.Name)
				}
				splitAllHandled = false
				continue
			}

			// Defer creating a scoped destination until all review checks have passed.
			var targetLibID string
			if reviewInput.ExplicitTargetDir == "" && strings.TrimSpace(plan.MediaType) != "" && plan.OrganizeMode != config.OrganizeModeInplace {
				targetLibID, err = resolveCategoryLibID(plan.MediaType)
				if err != nil {
					return e.abortRun(ctx, rec, pacer, advisor, dryRun, err)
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
						OriginalName: unitEntry.Name,
						SourcePath:   joinDisplayPath(item.inboxRef, unitEntry.Name),
						JavNumber:    plan.Number,
						JavSuffix:    plan.Suffix,
						Message:      msg,
					})
					e.logf("INFO", "engine", rec.ID, "%s: %s", msg, unitEntry.Name)
					splitAllHandled = false
					continue
				}
			}

			// No qualifying video >= MinVideoMB -> safely handle without blind deletion.
			if plan.NoVideo {
				if cfg.Engine.PreviewBeforeLive && !dryRun && rec.Trigger != "review_approve" {
					rec.SkippedCount++
					_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
						RunID:        rec.ID,
						Ts:           e.nowFn().Unix(),
						DryRun:       dryRun,
						MediaType:    plan.MediaType,
						Action:       "skipped",
						OriginalName: unitEntry.Name,
						SourcePath:   joinDisplayPath(item.inboxRef, unitEntry.Name),
						Message:      "已开启执行前预览，跳过清理无合格视频条目",
					})
					e.logf("INFO", "engine", rec.ID, "开启执行前预览，保留无合格视频条目: %s", unitEntry.Name)
					splitAllHandled = false
					continue
				}
				if strings.TrimSpace(plan.MediaType) == "" || strings.TrimSpace(plan.OrganizeMode) == "" || !isDestructiveOrganizeMode(plan.OrganizeMode) {
					rec.SkippedCount++
					keepMsg := fmt.Sprintf("非破坏性整理模式 (%s)，保留无合格视频条目", plan.OrganizeMode)
					if strings.TrimSpace(plan.MediaType) == "" || strings.TrimSpace(plan.OrganizeMode) == "" {
						keepMsg = "未识别分类或整理模式，保留无合格视频条目"
					}
					_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
						RunID:        rec.ID,
						Ts:           e.nowFn().Unix(),
						DryRun:       dryRun,
						MediaType:    plan.MediaType,
						Action:       "skipped",
						OriginalName: unitEntry.Name,
						SourcePath:   joinDisplayPath(item.inboxRef, unitEntry.Name),
						Message:      keepMsg,
					})
					e.logf("INFO", "engine", rec.ID, "非破坏性整理模式 (%s)，保留无合格视频条目: %s", plan.OrganizeMode, unitEntry.Name)
					splitAllHandled = false
					continue
				}

				e.updateRunProgress("cleaning", idx, len(workItems))
				minVideoBytes := int64(cfg.Engine.MinVideoMB) * 1024 * 1024
				if minVideoBytes < 0 {
					minVideoBytes = 0
				}
				delNames := collectEntryNames(unitFiles, unitEntry.Name)

				if !unitEntry.IsDir {
					if isProtectedNoVideoEntry(unitEntry, cfg.Engine.ProtectUnknownFiles, minVideoBytes) {
						rec.SkippedCount++
						_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
							RunID:        rec.ID,
							Ts:           e.nowFn().Unix(),
							DryRun:       dryRun,
							MediaType:    plan.MediaType,
							Action:       "skipped",
							OriginalName: unitEntry.Name,
							SourcePath:   joinDisplayPath(item.inboxRef, unitEntry.Name),
							Message:      "受保护文件或未知文件，跳过删除",
						})
						e.logf("INFO", "engine", rec.ID, "受保护文件，保留无合格视频条目: %s", unitEntry.Name)
						splitAllHandled = false
						continue
					}
				} else {
					if isReservedDirEntry(unitEntry.ID, true, reserved, isPathBased) {
						rec.SkippedCount++
						splitAllHandled = false
						continue
					}
					if hasProtectedNoVideoFiles(unitFiles, cfg.Engine.ProtectUnknownFiles, minVideoBytes) {
						rec.SkippedCount++
						_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
							RunID:        rec.ID,
							Ts:           e.nowFn().Unix(),
							DryRun:       dryRun,
							MediaType:    plan.MediaType,
							Action:       "skipped",
							OriginalName: unitEntry.Name,
							SourcePath:   joinDisplayPath(item.inboxRef, unitEntry.Name),
							Message:      "目录包含受保护文件，保留原目录",
						})
						e.logf("INFO", "engine", rec.ID, "目录包含受保护文件，跳过清理源目录: %s", unitEntry.Name)
						splitAllHandled = false
						continue
					}
					if !dryRun {
						canDeleteRoot, hasNewQualifyingVideo, hasProtected, leafFileIDs, inspErr := inspectNoVideoSourceDir(ctx, client, unitEntry.ID, reserved, isPathBased, minVideoBytes, cfg.Engine.ProtectUnknownFiles)
						if inspErr != nil {
							return e.abortRun(ctx, rec, pacer, advisor, dryRun, inspErr)
						}
						if hasNewQualifyingVideo {
							rec.SkippedCount++
							e.logf("INFO", "engine", rec.ID, "检测到目录内新到达合格视频，跳过清理源目录: %s", unitEntry.Name)
							splitAllHandled = false
							continue
						}
						if hasProtected || (!canDeleteRoot && len(leafFileIDs) == 0) {
							rec.SkippedCount++
							_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
								RunID:        rec.ID,
								Ts:           e.nowFn().Unix(),
								DryRun:       dryRun,
								MediaType:    plan.MediaType,
								Action:       "skipped",
								OriginalName: unitEntry.Name,
								SourcePath:   joinDisplayPath(item.inboxRef, unitEntry.Name),
								Message:      "源目录包含受保护文件或受保护子目录，跳过删除",
							})
							e.logf("INFO", "engine", rec.ID, "源目录包含受保护文件或受保护子目录，跳过删除: %s", unitEntry.Name)
							splitAllHandled = false
							continue
						}
					}
				}

				parent := unitItem.inboxID
				if unitEntry.IsDir {
					parent = unitEntry.ID
				}
				if !dryRun {
					cleanup := prepareSourceCleanup(ctx, client, unitFiles)
					cleanup.requireHashes(initialHashes)
					if err := cleanup.execute(ctx, client, pacer, parent, reserved, unitEntry.IsDir, "删除无合格视频条目: "); err != nil {
						return e.abortRun(ctx, rec, pacer, advisor, dryRun, err)
					}
					if !wasSplit {
						e.pruneInboxCache(cfg, item.entry.ID)
					} else {
						e.pruneInboxCache(cfg, unitEntry.ID)
					}
				}
				rec.DeletedCount += len(delNames)
				_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
					RunID:        rec.ID,
					Ts:           e.nowFn().Unix(),
					DryRun:       dryRun,
					MediaType:    plan.MediaType,
					Action:       "deleted_no_video",
					OriginalName: unitEntry.Name,
					SourcePath:   joinDisplayPath(item.inboxRef, unitEntry.Name),
					DeletedFiles: delNames,
					Message:      fmt.Sprintf("无 >= %dMB 的合格视频，已删除", cfg.Engine.MinVideoMB),
				})
				e.logf("INFO", "engine", rec.ID, "清理无合格视频条目: %s", unitEntry.Name)
				continue
			}

			catCfg, catExists := cfg.CategoryByID(plan.MediaType)
			if !catExists {
				catCfg = synthesizeFallbackCategory(plan.MediaType, cfg)
			}

			// Handle blocked source policy on clean-pipeline categories before touching cloud storage.
			if strings.EqualFold(catCfg.Pipeline, config.PipelineClean) {
				if rule := cleaner.MatchBlockedSource([]string{unitEntry.Name, item.inboxRef}, cfg.Words.BlockedSources); rule != "" {
					blockReason := "命中屏蔽来源: " + rule
					if cfg.Engine.BlockedSourcePolicy == config.BlockedPolicySkip {
						rec.SkippedCount++
						_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
							RunID:        rec.ID,
							Ts:           e.nowFn().Unix(),
							DryRun:       dryRun,
							MediaType:    plan.MediaType,
							Action:       "skipped",
							OriginalName: unitEntry.Name,
							SourcePath:   joinDisplayPath(item.inboxRef, unitEntry.Name),
							Message:      blockReason,
						})
						e.logf("INFO", plan.MediaType, rec.ID, "%s，按策略跳过: %s", blockReason, unitEntry.Name)
					} else {
						enqueued, upErr := e.enqueueOrSimulateReview(ctx, rec, cfg, dryRun, backend, reviewInput, unitItem, unitFiles, plan, blockReason, plan.MediaType, blockReason, dismissedMap, &tgPromptsSent)
						if upErr != nil {
							return e.abortRun(ctx, rec, pacer, advisor, dryRun, upErr)
						}
						if enqueued {
							e.logf("WARN", plan.MediaType, rec.ID, "%s，转入待确认队列: %s", blockReason, unitEntry.Name)
						}
					}
					splitAllHandled = false
					continue
				}
			}

			// Handle scrape unavailability/failure policy on scrape-pipeline categories (skip when TPDB is unconfigured and fell back to clean).
			isTPDBCleanFallback := strings.EqualFold(catCfg.Scraper, config.ScraperTPDB) &&
				(!cfg.TPDB.Enabled || strings.TrimSpace(cfg.TPDB.APIKey) == "")
			if strings.EqualFold(catCfg.Pipeline, config.PipelineScrape) && !isTPDBCleanFallback && plan.Movie == nil {
				handled, err := e.handleJavScrapeUnavailable(ctx, rec, cfg, dryRun, backend, reviewInput, unitItem, unitFiles, plan, dismissedMap, &tgPromptsSent)
				if err != nil {
					return e.abortRun(ctx, rec, pacer, advisor, dryRun, err)
				}
				if handled {
					splitAllHandled = false
					continue
				}
			}

			// Replacement engine evaluation when incoming movie matches an indexed media_item.
			if cfg.Replacement.Enabled {
				libRef := categoryLibraryDirFallback(cfg, catCfg)
				if scope != nil && scope.TargetDir != "" {
					libRef = scope.TargetDir
				}
				handled, replHandledAll, replErr := e.tryAutoReplaceOnIngest(ctx, rec, cfg, client, pacer, backend, unitItem, unitFiles, plan, libRef, dryRun, reserved, isPathBased, dismissedMap, &tgPromptsSent, scope)
				if replErr != nil {
					return e.abortRun(ctx, rec, pacer, advisor, dryRun, replErr)
				}
				if handled {
					if !replHandledAll {
						splitAllHandled = false
					}
					continue
				}
			}

			// Pre-ingest duplicate intercept when enabled.
			if cfg.Engine.DuplicateIntercept {
				if fp := computePlanFingerprint(unitEntry.Name, plan); fp != "" {
					if dupHits, dupErr := e.db.FindIngestedByFingerprint(ctx, fp); dupErr == nil && len(dupHits) > 0 {
						dupTitle := firstNonEmpty(dupHits[0].JavTitle, dupHits[0].JavNumber, dupHits[0].OriginalName)
						dupReason := "命中库内疑似重复: " + dupTitle
						enqueued, upErr := e.enqueueOrSimulateReview(ctx, rec, cfg, dryRun, backend, reviewInput, unitItem, unitFiles, plan, dupReason, plan.MediaType, dupReason, dismissedMap, &tgPromptsSent)
						if upErr != nil {
							return e.abortRun(ctx, rec, pacer, advisor, dryRun, upErr)
						}
						if enqueued {
							e.logf("WARN", plan.MediaType, rec.ID, "%s，拦截并转入待确认队列: %s", dupReason, unitEntry.Name)
						}
						splitAllHandled = false
						continue
					}
				}
			}

			// If PreviewBeforeLive is enabled in live mode, persist preview snapshot + review item instead of moving immediately.
			if cfg.Engine.PreviewBeforeLive && !dryRun && rec.Trigger != "review_approve" {
				previewReason := "已生成整理预览快照，等待确认执行"
				if _, upErr := e.enqueueOrSimulateReview(ctx, rec, cfg, false, backend, reviewInput, unitItem, unitFiles, plan, previewReason, plan.MediaType, previewReason, dismissedMap, &tgPromptsSent); upErr != nil {
					return e.abortRun(ctx, rec, pacer, advisor, dryRun, upErr)
				}
				splitAllHandled = false
				continue
			}

			e.updateRunProgress("organizing", idx, len(workItems))
			if reviewInput.ExplicitTargetDir != "" && plan.OrganizeMode != config.OrganizeModeInplace {
				targetLibID, err = resolveScopedTargetLibID(ctx, client, reviewInput.ExplicitTargetDir, pacer, rec.ID, backend)
				if err != nil {
					return e.abortRun(ctx, rec, pacer, advisor, dryRun, err)
				}
			}
			hist, execErr := e.executeIngestWithCover(ctx, cfg, client, pacer, unitEntry, targetLibID, joinDisplayPath(item.inboxRef, unitEntry.Name), unitEntry.Name, plan, rec.ID, dryRun, "", reserved, 0)
			if hist != nil && hist.Action == "ingested" {
				if !dryRun {
					liveIngested = append(liveIngested, *hist)
					if !wasSplit {
						e.pruneInboxCache(cfg, item.entry.ID)
					} else {
						e.pruneInboxCache(cfg, unitEntry.ID)
						if !unitEntry.IsDir && execErr == nil && isDestructiveOrganizeMode(plan.OrganizeMode) && len(plan.Junk) > 0 {
							splitCleanup.addDeletable(ctx, client, plan.Junk, initialHashes)
						}
					}
				}
				junkDeleted := 0
				if unitEntry.IsDir && isDestructiveOrganizeMode(plan.OrganizeMode) {
					junkDeleted = len(plan.Junk)
				}
				recordIngestedRunStats(rec, plan.MediaType, junkDeleted)
			}
			if execErr != nil {
				if !dryRun && len(liveIngested) > 0 {
					e.scheduleEmbyPostIngest(cfg, liveIngested)
				}
				return e.abortRun(ctx, rec, pacer, advisor, dryRun, execErr)
			}

			e.logf("INFO", plan.MediaType, rec.ID, "入库完成 [%s] %s -> %s (cover=%s)", plan.MediaType, unitEntry.Name, hist.TargetDir, hist.CoverSource)
		}

		if wasSplit && splitAllHandled && splitAllDestructive && !dryRun {
			if splitAllClean && !splitCleanBelowMin {
				minBytes := int64(max(0, cfg.Engine.MinVideoMB)) * 1024 * 1024
				if minBytes > 0 {
					var extra []storage.Entry
					for f, del := range splitCleanup.deletable {
						if !del && f.Size < minBytes && filepathExtLower(f.Name) != ".strm" {
							extra = append(extra, f)
						}
					}
					splitCleanup.addDeletable(ctx, client, extra, initialHashes)
				}
			}
			deletedJunk, cErr := splitCleanup.execute(ctx, client, pacer, item.entry, reserved, isPathBased)
			if cErr != nil {
				return e.abortRun(ctx, rec, pacer, advisor, dryRun, cErr)
			}
			rec.DeletedCount += deletedJunk
			e.pruneInboxCache(cfg, item.entry.ID)
		}
		e.updateRunProgress("organizing", idx+1, len(workItems))
	}

	rec.OpsUsed = pacer.Ops()
	rec.AiCalls = advisor.Calls()
	rec.AiFailures = advisor.Failures()
	rec.Status = "completed"
	e.logf("INFO", "engine", rec.ID, "整理完成: 总计=%d 入库=%d (日区=%d 国产=%d) 跳过=%d 待确认=%d 删除=%d 操作=%d",
		rec.EntriesTotal, rec.IngestedCount, rec.JavCount, rec.CnCount, rec.SkippedCount, rec.ReviewCount, rec.DeletedCount, rec.OpsUsed)
	e.finishRunState(rec, "")
	if !dryRun {
		e.recordRiskBackoffOutcome(ctx, cfg, false)
	}
	if !dryRun && len(liveIngested) > 0 {
		e.scheduleEmbyPostIngest(cfg, liveIngested)
	}
	e.notifyRunCompletedAsync(cfg, rec, dryRun)
	return nil
}

func recordIngestedRunStats(rec *db.RunRecord, mediaType string, deletedJunkCount int) {
	if rec == nil {
		return
	}
	mt := strings.ToLower(strings.TrimSpace(mediaType))
	rec.IngestedCount++
	if rec.CategoryCounts == nil {
		rec.CategoryCounts = make(map[string]int)
	}
	if mt != "" {
		rec.CategoryCounts[mt]++
	}
	switch mt {
	case mediaTypeJAV:
		rec.JavCount++
	case mediaTypeCN:
		rec.CnCount++
	}
	if deletedJunkCount > 0 {
		rec.DeletedCount += deletedJunkCount
	}
}

func maxEntryMtime(entry storage.Entry, files []storage.Entry) int64 {
	latest := entry.Mtime
	for _, f := range files {
		if f.Mtime > latest {
			latest = f.Mtime
		}
	}
	return latest
}

func (e *Engine) enqueueOrSimulateReview(
	ctx context.Context,
	rec *db.RunRecord,
	cfg config.AppConfig,
	dryRun bool,
	backend string,
	reviewInput planSnapshotInput,
	item inboxWorkItem,
	files []storage.Entry,
	plan *resourcePlan,
	reason string,
	histMediaType string,
	histMsg string,
	dismissedMap map[string]int64,
	tgPromptsSent *int,
) (bool, error) {
	normID := normalizeSourceID(backend, item.entry.ID)
	effectiveRoute := resolveEffectiveRoute(cfg, backend, normID, item.routeHint)
	sourceKey := fmt.Sprintf("%s:%s:%s", backend, effectiveRoute, normID)
	if isDismissedMatchAt(dismissedMap, sourceKey, backend, normID, maxEntryMtime(item.entry, files)) {
		rec.SkippedCount++
		return false, nil
	}

	if !dryRun {
		rev := buildReviewItemFromPlan(backend, item.inboxRef, item.entry, effectiveRoute, files, plan, reason)
		if reviewInput.ReplacementPlan != nil {
			rev.PreviewTargetDir = reviewInput.ReplacementPlan.Existing.Dir
		}
		if reviewInput.TaskKind == snapshotTaskAmbiguousReplacement {
			rev.PreviewTargetDir = ""
			rev.PreviewFilesJSON = "[]"
		}
		prev, prevErr := e.db.GetReviewItemBySourceKey(ctx, rev.SourceKey)
		wasPending := prevErr == nil && prev != nil && db.IsNonTerminalReviewStatus(prev.Status)
		if err := e.db.UpsertReviewItem(ctx, rev); err != nil {
			return false, err
		}
		reviewInput.Cfg, reviewInput.Backend = cfg, backend
		reviewInput.Review = rev
		reviewInput.SourceDir = item.inboxRef
		reviewInput.SourcePath = joinDisplayPath(item.inboxRef, item.entry.Name)
		reviewInput.Entry, reviewInput.Files, reviewInput.Plan = item.entry, files, plan
		reviewInput.FileParents = plan.FileParents
		rev.PlanID = e.persistReviewSnapshot(ctx, rec.ID, rev.SourceKey, reviewInput)
		if rev.PlanID == 0 {
			return false, ErrNoValidSnapshot
		}
		if !wasPending && tgPromptsSent != nil && *tgPromptsSent < maxTelegramReviewPrompts {
			*tgPromptsSent++
			e.maybeSendTelegramReviewPromptAsync(cfg, rev, rec.ID)
		}
	}

	rec.ReviewCount++
	_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
		RunID:        rec.ID,
		Ts:           e.nowFn().Unix(),
		DryRun:       dryRun,
		MediaType:    histMediaType,
		Action:       "review",
		OriginalName: item.entry.Name,
		SourcePath:   joinDisplayPath(item.inboxRef, item.entry.Name),
		JavNumber:    plan.Number,
		JavSuffix:    plan.Suffix,
		Message:      histMsg,
	})
	return true, nil
}

func (e *Engine) abortRun(ctx context.Context, rec *db.RunRecord, pacer *storage.Pacer, advisor *ai.Advisor, dryRun bool, err error) error {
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
			if !dryRun && isStopRunError(err) {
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
	backend string,
	reviewInput planSnapshotInput,
	item inboxWorkItem,
	files []storage.Entry,
	plan *resourcePlan,
	dismissedMap map[string]int64,
	tgPromptsSent *int,
) (bool, error) {
	reason := plan.ScrapeErr
	if reason == "" {
		reason = "未能获取元数据"
	}

	mediaType := strings.TrimSpace(plan.MediaType)
	if mediaType == "" {
		mediaType = mediaTypeJAV
	}
	isJav := isJavScrapeCategory(cfg, mediaType)

	policy := cfg.Scraper.OnScrapeFail
	if plan.Conflict || (isJav && plan.Number == "" && policy == config.OnScrapeFailFallbackNumber) {
		// Never auto-fallback on conflicting matches or missing number.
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
		enqueued, err := e.enqueueOrSimulateReview(ctx, rec, cfg, dryRun, backend, reviewInput, item, files, plan, reason, mediaType, "转入待确认队列: "+reason, dismissedMap, tgPromptsSent)
		if err != nil {
			return true, err
		}
		if !enqueued {
			e.logf("INFO", mediaType, rec.ID, "该待确认条目已被人工忽略，跳过重复入队: %s", item.entry.Name)
			return true, nil
		}
		e.logf("WARN", mediaType, rec.ID, "刮削失败已写入待确认队列（保留源目录）: %s (%s)", item.entry.Name, reason)
		return true, nil
	}
}

type execStorageResult struct {
	TargetDirID     string
	TargetSubDirIDs map[string]string
	PrimaryFileID   string
	MovedFileIDs    map[int]string
	Actions         []db.RunAction
}

func (e *Engine) executeStoragePlan(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	pacer *storage.Pacer,
	entry storage.Entry,
	libDirID string,
	plan *resourcePlan,
	runID int64,
	reserved map[string]struct{},
) (execStorageResult, error) {
	res := execStorageResult{
		MovedFileIDs: make(map[int]string, len(plan.Moves)),
	}
	backend := client.BackendName()
	isPathBased := isPathBasedBackend(backend)
	_, isLocal := client.(storage.OSPathResolver)
	isDry := pacer != nil && pacer.DryRun
	logMod := firstNonEmpty(plan.MediaType, "engine")

	mode := strings.ToLower(strings.TrimSpace(plan.OrganizeMode))
	if mode == "" {
		mode = config.OrganizeModeMove
	}

	if len(reserved) == 0 && !isDry {
		reserved = e.resolveReservedDirs(ctx, client, cfg)
	}

	cleanupSource := !isDry && entry.IsDir && (mode == config.OrganizeModeMove || mode == config.OrganizeModeReorganize)
	var cleanup sourceCleanup
	if cleanupSource {
		cleanup = prepareSourceCleanup(ctx, client, plan.Junk)
		cleanup.requireHashes(plan.SourceHashes)
	}
	origParentID := strings.TrimSpace(plan.SourceParentID)
	if entry.IsDir {
		origParentID = entry.ID
	} else if origParentID == "" && isPathBased && strings.HasPrefix(entry.ID, "/") {
		origParentID = path.Dir(entry.ID)
	}

	var (
		targetDirID      string
		targetDirCreated bool
		seq              = 1
	)
	dirCache := newTargetDirCache()
	if mode == config.OrganizeModeInplace {
		targetDirID = origParentID
		if targetDirID == "" && len(plan.Moves) > 0 && isPathBased && strings.HasPrefix(plan.Moves[0].Source.ID, "/") {
			targetDirID = path.Dir(plan.Moves[0].Source.ID)
		}
		if targetDirID == "" {
			targetDirID = libDirID
		}
		res.TargetDirID = targetDirID
		// Inplace keeps files where they are: record the real source directory, never the unused library path.
		plan.InplaceSourceIsDir = entry.IsDir
		if isPathBased && strings.HasPrefix(targetDirID, "/") {
			plan.TargetDir = targetDirID
			plan.InplaceDir = targetDirID
		}
	} else {
		e.updateStepProgress("organizing", fmt.Sprintf("准备目标目录: %s", plan.RelDir), 0, len(plan.Moves))
		var createdActions []db.RunAction
		var err error
		targetDirID, createdActions, seq, err = ensureTargetDirWithCache(ctx, client, libDirID, plan.RelDir, pacer, runID, backend, 1, dirCache)
		if err != nil {
			res.Actions = append(res.Actions, createdActions...)
			return res, err
		}
		res.TargetDirID = targetDirID
		res.Actions = append(res.Actions, createdActions...)
		targetDirCreated = len(createdActions) > 0
		if targetDirCreated {
			dirCache.created[targetDirID] = true
			e.logf("INFO", logMod, runID, "已创建目标目录: %s (%d 级)", plan.TargetDir, len(createdActions))
		}
	}

	// Pre-create any nested target subdirectories requested by plan.Moves (e.g. CN hierarchical bucketing).
	subDirCreated := make(map[string]bool)
	if targetDirCreated {
		subDirCreated[targetDirID] = true
	}
	if mode != config.OrganizeModeInplace && hasNonEmptyMoveSubDir(plan.Moves) {
		res.TargetSubDirIDs = make(map[string]string)
		seenSubs := make(map[string]struct{})
		var uniqueSubs []string
		for _, m := range plan.Moves {
			sub := cleanMoveSubDir(m.SubDir)
			if sub == "" {
				continue
			}
			key := strings.ToLower(sub)
			if _, ok := seenSubs[key]; ok {
				continue
			}
			seenSubs[key] = struct{}{}
			uniqueSubs = append(uniqueSubs, sub)
		}
		for _, sub := range uniqueSubs {
			subID, subActs, nextSeq, err := ensureTargetDirWithCache(ctx, client, targetDirID, sub, pacer, runID, backend, seq, dirCache)
			if err != nil {
				res.Actions = append(res.Actions, subActs...)
				return res, err
			}
			seq = nextSeq
			res.Actions = append(res.Actions, subActs...)
			res.TargetSubDirIDs[sub] = subID
			if len(subActs) > 0 || dirCache.created[subID] {
				subDirCreated[subID] = true
			}
		}
	}

	destDirIDForMove := func(m fileMovePlan) string {
		if mode != config.OrganizeModeInplace {
			if sub := cleanMoveSubDir(m.SubDir); sub != "" && res.TargetSubDirIDs != nil {
				if id := strings.TrimSpace(res.TargetSubDirIDs[sub]); id != "" {
					return id
				}
			}
		}
		return targetDirID
	}
	destDirPathForMove := func(m fileMovePlan) string {
		if mode != config.OrganizeModeInplace {
			if sub := cleanMoveSubDir(m.SubDir); sub != "" {
				return joinDisplayPath(plan.TargetDir, sub)
			}
		}
		return plan.TargetDir
	}

	var copyClient storage.FileCopyClient
	var linkClient storage.FileLinkClient
	switch mode {
	case config.OrganizeModeCopy:
		cc, ok := client.(storage.FileCopyClient)
		if !ok || cc == nil {
			return res, fmt.Errorf("存储后端 %s 不支持复制整理模式 (copy)", backend)
		}
		copyClient = cc
	case config.OrganizeModeHardlink:
		lc, ok := client.(storage.FileLinkClient)
		if !ok || lc == nil {
			return res, fmt.Errorf("存储后端 %s 不支持硬链接整理模式 (hardlink)", backend)
		}
		linkClient = lc
	case config.OrganizeModeSymlink:
		lc, ok := client.(storage.FileLinkClient)
		if !ok || lc == nil {
			return res, fmt.Errorf("存储后端 %s 不支持软链接整理模式 (symlink)", backend)
		}
		linkClient = lc
	}

	var fileParents map[string]string
	if entry.IsDir && !isPathBased && !isDry {
		fileParents = mapSubtreeFileParents(ctx, client, entry.ID, reserved, isPathBased)
	}

	isMoveOrInplace := mode != config.OrganizeModeCopy && mode != config.OrganizeModeHardlink && mode != config.OrganizeModeSymlink
	if !isLocal && isMoveOrInplace && len(plan.Moves) >= 2 {
		items := make([]moveExecItem, len(plan.Moves))
		needRename := make([]int, 0, len(plan.Moves))
		for i, m := range plan.Moves {
			curID := m.Source.ID
			fileOrigParentID := origParentID
			if isPathBased && strings.HasPrefix(curID, "/") {
				fileOrigParentID = path.Dir(curID)
			} else if plan.FileParents != nil {
				if pID := strings.TrimSpace(firstNonEmpty(plan.FileParents[curID], plan.FileParents[normalizeSourceID(backend, curID)])); pID != "" {
					fileOrigParentID = pID
				}
			} else if fileParents != nil {
				if pID := strings.TrimSpace(fileParents[curID]); pID != "" {
					fileOrigParentID = pID
				}
			}
			items[i] = moveExecItem{
				idx:          i,
				move:         m,
				curID:        curID,
				origParentID: fileOrigParentID,
				dstDirID:     destDirIDForMove(m),
				dstDirPath:   destDirPathForMove(m),
				finalID:      curID,
			}
			if m.Source.Name != m.TargetName {
				needRename = append(needRename, i)
			}
		}

		// When files from the same source directory are split into different target subdirectories
		// (e.g. two clusters both renaming their first video to "01.mp4"), moving BEFORE renaming
		// avoids same-source-directory filename collisions while keeping BatchMove + BatchRename fast
		// and preserving exact RollbackRun reversibility.
		moveFirst := false
		if mode != config.OrganizeModeInplace && hasNonEmptyMoveSubDir(plan.Moves) && len(needRename) > 0 {
			canMoveFirst := true
			srcNamesByDst := make(map[string]map[string]bool)
			for _, it := range items {
				if it.origParentID == it.dstDirID {
					continue
				}
				lower := strings.ToLower(strings.TrimSpace(it.move.Source.Name))
				if srcNamesByDst[it.dstDirID] == nil {
					srcNamesByDst[it.dstDirID] = make(map[string]bool)
				}
				if srcNamesByDst[it.dstDirID][lower] {
					canMoveFirst = false
					break
				}
				srcNamesByDst[it.dstDirID][lower] = true
			}
			if canMoveFirst && !isDry {
				for dstID, wantNames := range srcNamesByDst {
					if subDirCreated[dstID] {
						continue
					}
					existing, lErr := client.ListDir(ctx, dstID)
					if lErr != nil {
						canMoveFirst = false
						break
					}
					for _, ent := range existing {
						if !ent.IsDir && wantNames[strings.ToLower(strings.TrimSpace(ent.Name))] {
							canMoveFirst = false
							break
						}
					}
					if !canMoveFirst {
						break
					}
				}
			}
			moveFirst = canMoveFirst
		}

		runRenamePhase := func(inTargetDirs bool) error {
			if len(needRename) == 0 {
				return nil
			}
			brc, supportsBatchRename := client.(storage.FileBatchRenameClient)
			useBatchRename := supportsBatchRename && brc != nil && len(needRename) >= 2
			if useBatchRename {
				if inTargetDirs {
					if hasTargetDirBatchRenameCollision(items, needRename) {
						useBatchRename = false
						e.logf("INFO", logMod, runID, "检测到目标目录命名冲突，回退为逐个重命名 %d 个文件: %s", len(needRename), entry.Name)
					}
				} else if hasBatchRenameCollision(items, needRename, plan, fileParents, origParentID, backend, isPathBased) {
					useBatchRename = false
					e.logf("INFO", logMod, runID, "检测到同目录命名冲突，回退为逐个重命名 %d 个文件: %s", len(needRename), entry.Name)
				}
			}
			if useBatchRename {
				e.updateStepProgress("organizing", fmt.Sprintf("批量重命名 %d 个文件", len(needRename)), 0, len(plan.Moves))
				e.logf("INFO", logMod, runID, "批量重命名 %d 个文件: %s", len(needRename), entry.Name)
				renameMap := make(map[string]string, len(needRename))
				for _, idx := range needRename {
					renameMap[items[idx].curID] = items[idx].move.TargetName
				}
				if err := brc.BatchRename(ctx, renameMap, pacer); err != nil {
					return err
				}
				for _, idx := range needRename {
					preID := items[idx].curID
					m := items[idx].move
					if isPathBased && strings.HasPrefix(items[idx].curID, "/") {
						items[idx].curID = joinBackendChildPath(path.Dir(items[idx].curID), m.TargetName)
					}
					items[idx].finalID = items[idx].curID
					parentID := items[idx].origParentID
					if inTargetDirs {
						parentID = items[idx].dstDirID
					}
					res.Actions = append(res.Actions, db.RunAction{
						RunID:      runID,
						Seq:        seq,
						ActionType: "rename",
						Backend:    backend,
						SrcID:      preID,
						DstID:      items[idx].curID,
						OldName:    m.Source.Name,
						NewName:    m.TargetName,
						ParentID:   parentID,
						Status:     "applied",
					})
					seq++
				}
			} else {
				for k, idx := range needRename {
					m := items[idx].move
					preID := items[idx].curID
					e.updateStepProgress("organizing", fmt.Sprintf("重命名 %s (%d/%d)", m.TargetName, k+1, len(needRename)), k+1, len(needRename))
					if err := client.Rename(ctx, preID, m.TargetName, pacer); err != nil {
						return err
					}
					if isPathBased && strings.HasPrefix(items[idx].curID, "/") {
						items[idx].curID = joinBackendChildPath(path.Dir(items[idx].curID), m.TargetName)
					}
					items[idx].finalID = items[idx].curID
					parentID := items[idx].origParentID
					if inTargetDirs {
						parentID = items[idx].dstDirID
					}
					res.Actions = append(res.Actions, db.RunAction{
						RunID:      runID,
						Seq:        seq,
						ActionType: "rename",
						Backend:    backend,
						SrcID:      preID,
						DstID:      items[idx].curID,
						OldName:    m.Source.Name,
						NewName:    m.TargetName,
						ParentID:   parentID,
						Status:     "applied",
					})
					seq++
				}
			}
			return nil
		}

		runMovePhase := func(beforeRename bool) error {
			if mode == config.OrganizeModeInplace {
				return nil
			}
			type moveGroupKey struct {
				dstID     string
				srcParent string
			}
			var groupOrder []moveGroupKey
			byGroup := make(map[moveGroupKey][]int)
			totalNeedMove := 0
			for i := range items {
				if items[i].origParentID != items[i].dstDirID {
					var srcParentKey string
					if isPathBased && strings.HasPrefix(items[i].curID, "/") {
						srcParentKey = normalizeReservedID(path.Dir(items[i].curID), true)
					} else {
						srcParentKey = strings.TrimSpace(items[i].origParentID)
					}
					key := moveGroupKey{
						dstID:     items[i].dstDirID,
						srcParent: srcParentKey,
					}
					if _, exists := byGroup[key]; !exists {
						groupOrder = append(groupOrder, key)
					}
					byGroup[key] = append(byGroup[key], i)
					totalNeedMove++
				}
			}
			if totalNeedMove == 0 {
				return nil
			}
			bmc, supportsBatchMove := client.(storage.FileBatchMoveClient)
			movedSoFar := 0
			for _, key := range groupOrder {
				dstID := key.dstID
				group := byGroup[key]
				dstDisplay := items[group[0]].dstDirPath
				if supportsBatchMove && bmc != nil && len(group) >= 2 {
					e.updateStepProgress("organizing", fmt.Sprintf("批量移动 %d 个文件 -> %s", len(group), dstDisplay), movedSoFar, totalNeedMove)
					e.logf("INFO", logMod, runID, "批量移动 %d 个文件 -> %s", len(group), dstDisplay)
					moveIDs := make([]string, len(group))
					for k, idx := range group {
						moveIDs[k] = items[idx].curID
					}
					dstMap, err := bmc.BatchMove(ctx, moveIDs, dstID, pacer)
					if err != nil {
						return err
					}
					var (
						targetEntries []storage.Entry
						targetListErr error
					)
					if !isDry && isPathBased && strings.HasPrefix(dstID, "/") {
						targetEntries, targetListErr = client.ListDir(ctx, dstID)
					}
					for _, idx := range group {
						m := items[idx].move
						curName := m.TargetName
						if beforeRename {
							curName = m.Source.Name
						}
						preMoveID := items[idx].curID
						postMoveID := preMoveID
						var moveMetaJSON string
						if isPathBased && strings.HasPrefix(dstID, "/") {
							if isDry {
								postMoveID = ""
								moveMetaJSON = buildUnconfirmedMoveMeta(cfg, client, "预演模式未实际移动文件")
							} else {
								actualMoveDst := ""
								if dstMap != nil {
									actualMoveDst = strings.TrimSpace(dstMap[preMoveID])
									if actualMoveDst == "" {
										actualMoveDst = strings.TrimSpace(dstMap[normalizeReservedID(preMoveID, true)])
									}
								}
								expectedDst := joinBackendChildPath(dstID, curName)
								confirmedDst, reason := verifyBatchMovedDestination(ctx, client, dstID, actualMoveDst, expectedDst, m.Source, targetEntries, targetListErr)
								postMoveID = confirmedDst
								if confirmedDst == "" {
									moveMetaJSON = buildUnconfirmedMoveMeta(cfg, client, reason)
								}
							}
						} else if dstMap != nil {
							if mapped := strings.TrimSpace(dstMap[preMoveID]); mapped != "" {
								postMoveID = mapped
							}
						}
						nextCurID := postMoveID
						if isDry && isPathBased && strings.HasPrefix(dstID, "/") {
							nextCurID = joinBackendChildPath(dstID, curName)
						}
						items[idx].curID = nextCurID
						items[idx].finalID = postMoveID
						res.Actions = append(res.Actions, db.RunAction{
							RunID:      runID,
							Seq:        seq,
							ActionType: "move",
							Backend:    backend,
							SrcID:      preMoveID,
							DstID:      postMoveID,
							MetaJSON:   moveMetaJSON,
							OldName:    curName,
							NewName:    dstDisplay,
							ParentID:   items[idx].origParentID,
							Status:     "applied",
						})
						seq++
					}
					movedSoFar += len(group)
				} else {
					for _, idx := range group {
						movedSoFar++
						m := items[idx].move
						curName := m.TargetName
						if beforeRename {
							curName = m.Source.Name
						}
						preMoveID := items[idx].curID
						e.updateStepProgress("organizing", fmt.Sprintf("移动 %s (%d/%d)", curName, movedSoFar, totalNeedMove), movedSoFar, totalNeedMove)
						var (
							actualMoveDst string
							err           error
						)
						if mpc, ok := client.(storage.FileMovePathClient); ok && mpc != nil {
							actualMoveDst, err = mpc.MoveWithResult(ctx, preMoveID, dstID, pacer)
						} else {
							err = client.Move(ctx, preMoveID, dstID, pacer)
						}
						if err != nil {
							return err
						}
						postMoveID := preMoveID
						var moveMetaJSON string
						if isPathBased && strings.HasPrefix(dstID, "/") {
							if isDry {
								postMoveID = ""
								moveMetaJSON = buildUnconfirmedMoveMeta(cfg, client, "预演模式未实际移动文件")
							} else {
								expectedDst := joinBackendChildPath(dstID, curName)
								confirmedDst, reason := verifyMovedDestination(ctx, client, actualMoveDst, expectedDst, m.Source)
								postMoveID = confirmedDst
								if confirmedDst == "" {
									moveMetaJSON = buildUnconfirmedMoveMeta(cfg, client, reason)
								}
							}
						}
						nextCurID := postMoveID
						if isDry && isPathBased && strings.HasPrefix(dstID, "/") {
							nextCurID = joinBackendChildPath(dstID, curName)
						}
						items[idx].curID = nextCurID
						items[idx].finalID = postMoveID
						res.Actions = append(res.Actions, db.RunAction{
							RunID:      runID,
							Seq:        seq,
							ActionType: "move",
							Backend:    backend,
							SrcID:      preMoveID,
							DstID:      postMoveID,
							MetaJSON:   moveMetaJSON,
							OldName:    curName,
							NewName:    dstDisplay,
							ParentID:   items[idx].origParentID,
							Status:     "applied",
						})
						seq++
					}
				}
			}
			return nil
		}

		if moveFirst {
			if err := runMovePhase(true); err != nil {
				return res, err
			}
			if err := runRenamePhase(true); err != nil {
				return res, err
			}
		} else {
			if err := runRenamePhase(false); err != nil {
				return res, err
			}
			if err := runMovePhase(false); err != nil {
				return res, err
			}
		}

		for i, it := range items {
			if it.finalID != "" {
				res.MovedFileIDs[i] = it.finalID
			}
			if i == 0 {
				res.PrimaryFileID = it.finalID
			}
		}
	} else {
		for i, m := range plan.Moves {
			curID := m.Source.ID
			fileOrigParentID := origParentID
			dstDirID := destDirIDForMove(m)
			dstDirPath := destDirPathForMove(m)
			transfer := newTransferIdentity(cfg, client, m.Source, plan.SourceHashes, isDry)
			if isPathBased && strings.HasPrefix(curID, "/") {
				fileOrigParentID = path.Dir(curID)
			} else if plan.FileParents != nil {
				if pID := strings.TrimSpace(firstNonEmpty(plan.FileParents[curID], plan.FileParents[normalizeSourceID(backend, curID)])); pID != "" {
					fileOrigParentID = pID
				}
			} else if fileParents != nil {
				if pID := strings.TrimSpace(fileParents[curID]); pID != "" {
					fileOrigParentID = pID
				}
			}

			switch mode {
			case config.OrganizeModeCopy:
				e.updateStepProgress("organizing", fmt.Sprintf("复制 %s (%d/%d)", m.TargetName, i+1, len(plan.Moves)), i+1, len(plan.Moves))
				opPacer, err := transfer.before(ctx, curID, pacer, "复制")
				if err != nil {
					return res, err
				}
				dstID, err := copyClient.CopyFile(ctx, curID, dstDirID, m.TargetName, opPacer)
				if err != nil {
					return res, err
				}
				res.Actions = append(res.Actions, db.RunAction{
					RunID:      runID,
					Seq:        seq,
					ActionType: "copy",
					Backend:    backend,
					SrcID:      curID,
					DstID:      dstID,
					MetaJSON:   transfer.metadata(ctx, dstID),
					OldName:    m.Source.Name,
					NewName:    m.TargetName,
					ParentID:   fileOrigParentID,
					Status:     "applied",
				})
				seq++
				if dstID != "" {
					res.MovedFileIDs[i] = dstID
				}
				if i == 0 {
					res.PrimaryFileID = dstID
				}

			case config.OrganizeModeHardlink, config.OrganizeModeSymlink:
				e.updateStepProgress("organizing", fmt.Sprintf("创建链接 %s (%d/%d)", m.TargetName, i+1, len(plan.Moves)), i+1, len(plan.Moves))
				lmode := storage.LinkHard
				if mode == config.OrganizeModeSymlink {
					lmode = storage.LinkSoft
				}
				opPacer, err := transfer.before(ctx, curID, pacer, "创建链接")
				if err != nil {
					return res, err
				}
				dstID, err := linkClient.LinkFile(ctx, curID, dstDirID, m.TargetName, lmode, opPacer)
				if err != nil {
					return res, err
				}
				res.Actions = append(res.Actions, db.RunAction{
					RunID:      runID,
					Seq:        seq,
					ActionType: mode,
					Backend:    backend,
					SrcID:      curID,
					DstID:      dstID,
					MetaJSON:   transfer.metadata(ctx, dstID),
					OldName:    m.Source.Name,
					NewName:    m.TargetName,
					ParentID:   fileOrigParentID,
					Status:     "applied",
				})
				seq++
				if dstID != "" {
					res.MovedFileIDs[i] = dstID
				}
				if i == 0 {
					res.PrimaryFileID = dstID
				}

			default: // move, reorganize, inplace
				moveBeforeRename := mode != config.OrganizeModeInplace &&
					cleanMoveSubDir(m.SubDir) != "" &&
					fileOrigParentID != dstDirID &&
					m.Source.Name != m.TargetName &&
					subDirCreated[dstDirID]

				if moveBeforeRename {
					e.updateStepProgress("organizing", fmt.Sprintf("移动 %s (%d/%d)", m.Source.Name, i+1, len(plan.Moves)), i+1, len(plan.Moves))
					preMoveID := curID
					opPacer, err := transfer.before(ctx, curID, pacer, "移动")
					if err != nil {
						return res, err
					}
					var actualMoveDst string
					if mpc, ok := client.(storage.FileMovePathClient); ok && mpc != nil {
						actualMoveDst, err = mpc.MoveWithResult(ctx, curID, dstDirID, opPacer)
					} else {
						err = client.Move(ctx, curID, dstDirID, opPacer)
					}
					if err != nil {
						return res, err
					}
					postMoveID := curID
					var moveMetaJSON string
					if isPathBased && strings.HasPrefix(dstDirID, "/") {
						if isDry {
							postMoveID = ""
							moveMetaJSON = buildUnconfirmedMoveMeta(cfg, client, "预演模式未实际移动文件")
						} else {
							expectedDst := joinBackendChildPath(dstDirID, m.Source.Name)
							confirmedDst, reason := verifyMovedDestination(ctx, client, actualMoveDst, expectedDst, m.Source)
							postMoveID = confirmedDst
							if confirmedDst == "" {
								moveMetaJSON = buildUnconfirmedMoveMeta(cfg, client, reason)
							}
						}
					}
					if moveMetaJSON == "" && postMoveID != "" {
						moveMetaJSON = transfer.metadata(ctx, postMoveID)
					}
					res.Actions = append(res.Actions, db.RunAction{
						RunID:      runID,
						Seq:        seq,
						ActionType: "move",
						Backend:    backend,
						SrcID:      preMoveID,
						DstID:      postMoveID,
						MetaJSON:   moveMetaJSON,
						OldName:    m.Source.Name,
						NewName:    dstDirPath,
						ParentID:   fileOrigParentID,
						Status:     "applied",
					})
					seq++

					curID = postMoveID
					if isDry && isPathBased && strings.HasPrefix(dstDirID, "/") {
						curID = joinBackendChildPath(dstDirID, m.Source.Name)
					}
					e.updateStepProgress("organizing", fmt.Sprintf("重命名 %s (%d/%d)", m.TargetName, i+1, len(plan.Moves)), i+1, len(plan.Moves))
					preRenID := curID
					opPacer, err = transfer.before(ctx, curID, pacer, "重命名")
					if err != nil {
						return res, err
					}
					if err := client.Rename(ctx, curID, m.TargetName, opPacer); err != nil {
						return res, err
					}
					if isPathBased && strings.HasPrefix(curID, "/") {
						curID = joinBackendChildPath(path.Dir(curID), m.TargetName)
					}
					res.Actions = append(res.Actions, db.RunAction{
						RunID:      runID,
						Seq:        seq,
						ActionType: "rename",
						Backend:    backend,
						SrcID:      preRenID,
						DstID:      curID,
						MetaJSON:   transfer.metadata(ctx, curID),
						OldName:    m.Source.Name,
						NewName:    m.TargetName,
						ParentID:   dstDirID,
						Status:     "applied",
					})
					seq++
					if curID != "" {
						res.MovedFileIDs[i] = curID
					}
					if i == 0 {
						res.PrimaryFileID = curID
					}
					continue
				}

				if m.Source.Name != m.TargetName {
					e.updateStepProgress("organizing", fmt.Sprintf("重命名 %s (%d/%d)", m.TargetName, i+1, len(plan.Moves)), i+1, len(plan.Moves))
					preID := curID
					opPacer, err := transfer.before(ctx, curID, pacer, "重命名")
					if err != nil {
						return res, err
					}
					if err := client.Rename(ctx, curID, m.TargetName, opPacer); err != nil {
						return res, err
					}
					if isPathBased && strings.HasPrefix(curID, "/") {
						curID = joinBackendChildPath(path.Dir(curID), m.TargetName)
					}
					res.Actions = append(res.Actions, db.RunAction{
						RunID:      runID,
						Seq:        seq,
						ActionType: "rename",
						Backend:    backend,
						SrcID:      preID,
						DstID:      curID,
						MetaJSON:   transfer.metadata(ctx, curID),
						OldName:    m.Source.Name,
						NewName:    m.TargetName,
						ParentID:   fileOrigParentID,
						Status:     "applied",
					})
					seq++
				}
				postMoveID := curID
				if mode != config.OrganizeModeInplace && fileOrigParentID != dstDirID {
					e.updateStepProgress("organizing", fmt.Sprintf("移动 %s (%d/%d)", m.TargetName, i+1, len(plan.Moves)), i+1, len(plan.Moves))
					preMoveID := curID
					opPacer, err := transfer.before(ctx, curID, pacer, "移动")
					if err != nil {
						return res, err
					}
					var actualMoveDst string
					if mpc, ok := client.(storage.FileMovePathClient); ok && mpc != nil {
						actualMoveDst, err = mpc.MoveWithResult(ctx, curID, dstDirID, opPacer)
					} else {
						err = client.Move(ctx, curID, dstDirID, opPacer)
					}
					if err != nil {
						return res, err
					}
					var moveMetaJSON string
					if isPathBased && strings.HasPrefix(dstDirID, "/") {
						if isDry {
							postMoveID = ""
							moveMetaJSON = buildUnconfirmedMoveMeta(cfg, client, "预演模式未实际移动文件")
						} else {
							expectedDst := joinBackendChildPath(dstDirID, m.TargetName)
							confirmedDst, reason := verifyMovedDestination(ctx, client, actualMoveDst, expectedDst, m.Source)
							postMoveID = confirmedDst
							if confirmedDst == "" {
								moveMetaJSON = buildUnconfirmedMoveMeta(cfg, client, reason)
							}
						}
					}
					if moveMetaJSON == "" && postMoveID != "" {
						moveMetaJSON = transfer.metadata(ctx, postMoveID)
					}
					res.Actions = append(res.Actions, db.RunAction{
						RunID:      runID,
						Seq:        seq,
						ActionType: "move",
						Backend:    backend,
						SrcID:      preMoveID,
						DstID:      postMoveID,
						MetaJSON:   moveMetaJSON,
						OldName:    m.TargetName,
						NewName:    dstDirPath,
						ParentID:   fileOrigParentID,
						Status:     "applied",
					})
					seq++
				}
				if postMoveID != "" {
					res.MovedFileIDs[i] = postMoveID
				}
				if i == 0 {
					res.PrimaryFileID = postMoveID
				}
			}
		}
	}

	if cleanupSource {
		e.updateStepProgress("cleaning", fmt.Sprintf("清理源目录垃圾 (%d 个文件)", len(plan.Junk)), 0, len(plan.Junk))
		if len(plan.Junk) > 0 {
			e.logf("INFO", logMod, runID, "清理源目录垃圾: %s (%d 个文件)", entry.Name, len(plan.Junk))
		}
		if err := cleanup.execute(ctx, client, pacer, entry.ID, reserved, entry.ID != targetDirID, "清理垃圾文件: "); err != nil {
			return res, err
		}
	}

	e.logf("INFO", logMod, runID, "已执行云端归档 (mode=%s): %s -> %s (%d 个保留文件, %d 个垃圾)",
		mode, entry.Name, plan.TargetDir, len(plan.Moves), len(plan.Junk))
	return res, nil
}

type moveExecItem struct {
	idx          int
	move         fileMovePlan
	curID        string
	origParentID string
	dstDirID     string
	dstDirPath   string
	finalID      string
}

func hasTargetDirBatchRenameCollision(items []moveExecItem, needRename []int) bool {
	currentByDst := make(map[string]map[string][]string)
	for _, it := range items {
		lower := strings.ToLower(strings.TrimSpace(it.move.Source.Name))
		if lower == "" {
			continue
		}
		if currentByDst[it.dstDirID] == nil {
			currentByDst[it.dstDirID] = make(map[string][]string)
		}
		currentByDst[it.dstDirID][lower] = append(currentByDst[it.dstDirID][lower], it.move.Source.ID)
	}
	targetsByDst := make(map[string]map[string]bool)
	for _, idx := range needRename {
		it := items[idx]
		tgtLower := strings.ToLower(strings.TrimSpace(it.move.TargetName))
		if tgtLower == "" {
			return true
		}
		if targetsByDst[it.dstDirID] == nil {
			targetsByDst[it.dstDirID] = make(map[string]bool)
		}
		if targetsByDst[it.dstDirID][tgtLower] {
			return true
		}
		targetsByDst[it.dstDirID][tgtLower] = true
		for _, existingID := range currentByDst[it.dstDirID][tgtLower] {
			if existingID != it.move.Source.ID {
				return true
			}
		}
	}
	return false
}

func hasBatchRenameCollision(
	items []moveExecItem,
	needRename []int,
	plan *resourcePlan,
	fileParents map[string]string,
	origParentID string,
	backend string,
	isPathBased bool,
) bool {
	resolveParent := func(f storage.Entry) string {
		if isPathBased && strings.HasPrefix(f.ID, "/") {
			return path.Dir(f.ID)
		}
		if plan.FileParents != nil {
			if pID := strings.TrimSpace(firstNonEmpty(plan.FileParents[f.ID], plan.FileParents[normalizeSourceID(backend, f.ID)])); pID != "" {
				return pID
			}
		}
		if fileParents != nil {
			if pID := strings.TrimSpace(fileParents[f.ID]); pID != "" {
				return pID
			}
		}
		return origParentID
	}

	currentByParent := make(map[string]map[string][]string)
	addCurrent := func(parent, name, id string) {
		lower := strings.ToLower(strings.TrimSpace(name))
		if lower == "" {
			return
		}
		if currentByParent[parent] == nil {
			currentByParent[parent] = make(map[string][]string)
		}
		currentByParent[parent][lower] = append(currentByParent[parent][lower], id)
	}

	for _, it := range items {
		addCurrent(it.origParentID, it.move.Source.Name, it.move.Source.ID)
	}
	for _, jf := range plan.Junk {
		if !jf.IsDir {
			addCurrent(resolveParent(jf), jf.Name, jf.ID)
		}
	}
	for _, pf := range plan.ProtectedFiles {
		if !pf.IsDir {
			addCurrent(resolveParent(pf), pf.Name, pf.ID)
		}
	}

	targetsByParent := make(map[string]map[string]bool)
	for _, idx := range needRename {
		it := items[idx]
		p := it.origParentID
		tgtLower := strings.ToLower(strings.TrimSpace(it.move.TargetName))
		if tgtLower == "" {
			return true
		}
		if targetsByParent[p] == nil {
			targetsByParent[p] = make(map[string]bool)
		}
		if targetsByParent[p][tgtLower] {
			return true
		}
		targetsByParent[p][tgtLower] = true
		for _, existingID := range currentByParent[p][tgtLower] {
			if existingID != it.move.Source.ID {
				return true
			}
		}
	}
	return false
}

func verifyBatchMovedDestination(
	ctx context.Context,
	client storage.Client,
	targetDirID string,
	actualDst string,
	expectedDst string,
	src storage.Entry,
	targetEntries []storage.Entry,
	targetListErr error,
) (string, string) {
	normTargetDir := normalizeReservedID(targetDirID, true)
	findInListing := func(normPath string) (storage.Entry, bool) {
		base := path.Base(normPath)
		for _, ent := range targetEntries {
			if normalizeReservedID(ent.ID, true) == normPath || ent.Name == base {
				return ent, true
			}
		}
		return storage.Entry{}, false
	}

	if trimmed := strings.TrimSpace(actualDst); trimmed != "" {
		normActual := normalizeReservedID(trimmed, true)
		if path.Dir(normActual) != normTargetDir || targetListErr != nil {
			return verifyMovedDestination(ctx, client, normActual, expectedDst, src)
		}
		ent, ok := findInListing(normActual)
		if !ok {
			return "", fmt.Sprintf("服务端返回移动目标路径 %s 但无法核实文件存在，拒绝自动回滚，请人工核对", normActual)
		}
		if ent.IsDir {
			return "", fmt.Sprintf("服务端返回移动目标路径 %s 为目录而非文件，拒绝自动回滚，请人工核对", normActual)
		}
		if src.Size > 0 && ent.Size != src.Size {
			return "", fmt.Sprintf("移动目标 %s 大小 (%d) 与源文件 (%d) 不一致，拒绝自动回滚，请人工核对", normActual, ent.Size, src.Size)
		}
		return normActual, ""
	}

	normExpected := normalizeReservedID(expectedDst, true)
	if targetListErr != nil {
		return "", fmt.Sprintf("未确认移动后的实际目标路径且 %s 不存在，拒绝自动回滚，请人工核对", normExpected)
	}
	ent, ok := findInListing(normExpected)
	if !ok {
		return "", fmt.Sprintf("未确认移动后的实际目标路径且 %s 不存在，拒绝自动回滚，请人工核对", normExpected)
	}
	if ent.IsDir {
		return "", fmt.Sprintf("目标位置 %s 为目录而非文件，拒绝自动回滚，请人工核对", normExpected)
	}
	if src.Size > 0 && ent.Size != src.Size {
		return "", fmt.Sprintf("目标位置 %s 文件大小 (%d) 与已移动源文件 (%d) 不一致，疑似重名冲突并已自动改名，拒绝自动回滚以免误移旧文件，请人工核对", normExpected, ent.Size, src.Size)
	}
	if src.Mtime > 0 && ent.Mtime > 0 && ent.Mtime != src.Mtime {
		return "", fmt.Sprintf("目标位置 %s 修改时间 (%d) 与已移动源文件 (%d) 不一致，无法确认是否为本轮移动文件，拒绝自动回滚，请人工核对", normExpected, ent.Mtime, src.Mtime)
	}
	return normExpected, ""
}

type targetDirCache struct {
	children map[string]string
	listed   map[string]bool
	created  map[string]bool
}

func newTargetDirCache() *targetDirCache {
	return &targetDirCache{
		children: make(map[string]string),
		listed:   make(map[string]bool),
		created:  make(map[string]bool),
	}
}

func ensureTargetDirWithActions(
	ctx context.Context,
	client storage.Client,
	parentID string,
	relPath string,
	pacer *storage.Pacer,
	runID int64,
	backend string,
	startSeq int,
) (string, []db.RunAction, int, error) {
	return ensureTargetDirWithCache(ctx, client, parentID, relPath, pacer, runID, backend, startSeq, nil)
}

func ensureTargetDirWithCache(
	ctx context.Context,
	client storage.Client,
	parentID string,
	relPath string,
	pacer *storage.Pacer,
	runID int64,
	backend string,
	startSeq int,
	cache *targetDirCache,
) (string, []db.RunAction, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if client == nil {
		return "", nil, startSeq, &storage.StopRunError{Message: "storage client is nil"}
	}
	cleaned := path.Clean(strings.ReplaceAll(strings.TrimSpace(relPath), `\`, "/"))
	cleaned = strings.Trim(cleaned, "/")
	if cleaned == "" || cleaned == "." {
		return parentID, nil, startSeq, nil
	}

	curID := parentID
	seq := startSeq
	newlyCreated := cache != nil && cache.created[curID]
	var actions []db.RunAction

	for _, seg := range strings.Split(cleaned, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		childKey := curID + "\x00" + seg
		if cache != nil {
			if cachedID, ok := cache.children[childKey]; ok && cachedID != "" {
				curID = cachedID
				newlyCreated = cache.created[curID]
				continue
			}
		}
		skipList := newlyCreated || (cache != nil && (cache.created[curID] || cache.listed[curID]))
		if !skipList {
			entries, err := client.ListDir(ctx, curID)
			if err != nil {
				var stopErr *storage.StopRunError
				if errors.As(err, &stopErr) {
					return "", actions, seq, err
				}
				return "", actions, seq, &storage.StopRunError{Message: "检查目标目录失败: " + seg, Err: err}
			}
			if cache != nil {
				cache.listed[curID] = true
			}
			foundID := ""
			for _, ent := range entries {
				if ent.IsDir {
					if cache != nil && ent.Name != "" && ent.ID != "" {
						cache.children[curID+"\x00"+ent.Name] = ent.ID
					}
					if foundID == "" && ent.Name == seg {
						foundID = ent.ID
					}
				}
			}
			if foundID != "" {
				curID = foundID
				newlyCreated = cache != nil && cache.created[curID]
				continue
			}
		}
		parentBefore := curID
		nextID, err := client.Mkdir(ctx, curID, seg, pacer)
		if err != nil {
			return "", actions, seq, err
		}
		actions = append(actions, db.RunAction{
			RunID:      runID,
			Seq:        seq,
			ActionType: "mkdir",
			Backend:    backend,
			DstID:      nextID,
			NewName:    seg,
			ParentID:   parentBefore,
			Status:     "applied",
		})
		seq++
		if cache != nil {
			cache.children[childKey] = nextID
			cache.created[nextID] = true
		}
		curID = nextID
		newlyCreated = true
	}
	return curID, actions, seq, nil
}

func mapSubtreeFileParents(ctx context.Context, client storage.Client, rootDirID string, reserved map[string]struct{}, isCD2 bool) map[string]string {
	parents := make(map[string]string)
	var walk func(dirID string, depth int)
	walk = func(dirID string, depth int) {
		if depth > storage.DefaultMaxCollectDepth || ctx.Err() != nil {
			return
		}
		children, err := client.ListDir(ctx, dirID)
		if err != nil {
			return
		}
		for _, child := range children {
			if child.IsDir {
				if isReservedDirEntry(child.ID, true, reserved, isCD2) {
					continue
				}
				walk(child.ID, depth+1)
				continue
			}
			parents[child.ID] = dirID
		}
	}
	walk(rootDirID, 0)
	return parents
}

func isProtectedNoVideoEntry(f storage.Entry, protectUnknown bool, minVideoBytes int64) bool {
	if f.IsDir {
		return false
	}
	if cleaner.IsVideo(f.Name) && f.Size >= minVideoBytes {
		return true
	}
	if isAlwaysProtectedFile(f.Name) {
		return true
	}
	if protectUnknown && !isKnownJunkFile(f, minVideoBytes) {
		return true
	}
	return false
}

func hasProtectedNoVideoFiles(files []storage.Entry, protectUnknown bool, minVideoBytes int64) bool {
	for _, f := range files {
		if isProtectedNoVideoEntry(f, protectUnknown, minVideoBytes) {
			return true
		}
	}
	return false
}

func inspectNoVideoSourceDir(
	ctx context.Context,
	client storage.Client,
	rootDirID string,
	reserved map[string]struct{},
	isPathBased bool,
	minVideoBytes int64,
	protectUnknown bool,
) (canDeleteRoot bool, hasNewQualifyingVideo bool, hasProtected bool, leafFileIDs []string, err error) {
	if isReservedDirEntry(rootDirID, true, reserved, isPathBased) {
		return false, false, true, nil, nil
	}
	canDeleteRoot = true
	var walk func(dirID string, depth int) error
	walk = func(dirID string, depth int) error {
		if err := ctx.Err(); err != nil {
			return &storage.StopRunError{Message: "检查源目录已取消", Err: err}
		}
		if depth > storage.DefaultMaxCollectDepth {
			canDeleteRoot = false
			hasProtected = true
			return nil
		}
		children, lErr := client.ListDir(ctx, dirID)
		if lErr != nil {
			if isNotFoundError(lErr) {
				if depth == 0 {
					canDeleteRoot = false
				}
				return nil
			}
			return lErr
		}
		for _, child := range children {
			if child.IsDir {
				if isReservedDirEntry(child.ID, true, reserved, isPathBased) {
					canDeleteRoot = false
					continue
				}
				if wErr := walk(child.ID, depth+1); wErr != nil {
					return wErr
				}
				if hasNewQualifyingVideo {
					return nil
				}
				continue
			}
			if cleaner.IsVideo(child.Name) && child.Size >= minVideoBytes {
				hasNewQualifyingVideo = true
				canDeleteRoot = false
				return nil
			}
			if isProtectedNoVideoEntry(child, protectUnknown, minVideoBytes) {
				hasProtected = true
				canDeleteRoot = false
				continue
			}
			leafFileIDs = append(leafFileIDs, child.ID)
		}
		return nil
	}
	if wErr := walk(rootDirID, 0); wErr != nil {
		return false, false, false, nil, wErr
	}
	return canDeleteRoot, hasNewQualifyingVideo, hasProtected, leafFileIDs, nil
}

func (e *Engine) resolveReservedDirs(ctx context.Context, client storage.Client, cfg config.AppConfig) map[string]struct{} {
	reserved, _ := e.resolveReservedDirsWithNonMixed(ctx, client, cfg)
	if cfg.Article.Inbox != "" {
		if id, err := client.ResolveDir(ctx, cfg.Article.Inbox); err == nil {
			reserved[normalizeReservedID(id, isPathBasedBackend(client.BackendName()))] = struct{}{}
		}
	}
	return reserved
}

func (e *Engine) resolveReservedDirsWithNonMixed(ctx context.Context, client storage.Client, cfg config.AppConfig) (map[string]struct{}, map[string]struct{}) {
	reserved := make(map[string]struct{})
	nonMixed := make(map[string]struct{})
	isPathBased := isPathBasedBackend(client.BackendName())

	addRef := func(ref string, isNonMixed bool) {
		trimmed := strings.TrimSpace(ref)
		if trimmed == "" {
			return
		}
		if id, err := client.ResolveDir(ctx, trimmed); err == nil && strings.TrimSpace(id) != "" {
			norm := normalizeReservedID(id, isPathBased)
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
	return e.collectInboxBatch(ctx, client, cfg, maxItems, &e.workbenchCursor, nil)
}

func (e *Engine) collectInboxBatch(ctx context.Context, client storage.Client, cfg config.AppConfig, maxItems int, cursor *articleScanCursor, dismissed map[string]int64) ([]inboxWorkItem, map[string]struct{}, error) {
	return e.collectInboxBatchWithOptions(ctx, client, cfg, maxItems, cursor, dismissed, true, false)
}

func (e *Engine) collectInboxBatchWithOptions(ctx context.Context, client storage.Client, cfg config.AppConfig, maxItems int, cursor *articleScanCursor, dismissed map[string]int64, includeAmbiguous bool, skipPendingUnchanged bool) ([]inboxWorkItem, map[string]struct{}, error) {
	routes := configuredInboxRoutes(cfg, "all")
	backend := effectiveBackendName(cfg, client)
	isCD2 := isPathBasedBackend(client.BackendName())
	reserved, nonMixedReserved := e.resolveReservedDirsWithNonMixed(ctx, client, cfg)
	batch := cfg.Article.Inbox != "" && maxItems > 0
	articleRoutes, nextSection, err := articleInboxPage(ctx, client, cfg, reserved, cursor.section, batch)
	if err != nil {
		return nil, reserved, err
	}
	routes = append(routes, articleRoutes...)
	var pending map[string]int64
	if (len(articleRoutes) > 0 || skipPendingUnchanged) && e.db != nil {
		reviews, err := e.db.ListReviewItems(ctx, "pending")
		if err != nil {
			return nil, reserved, err
		}
		pending = make(map[string]int64, len(reviews))
		for _, rev := range reviews {
			if strings.HasPrefix(rev.SourceKey, backend+":") {
				normID := normalizeSourceID(backend, rev.SourceID)
				if prev, ok := pending[normID]; !ok || rev.UpdatedAt > prev {
					pending[normID] = rev.UpdatedAt
				}
			}
		}
	}
	var resMatcher *pendingReservationMatcher
	if e.db != nil {
		resMatcher, err = e.newPendingReservationMatcher(ctx, client, cfg, backend, false, includeAmbiguous)
		if err != nil {
			return nil, reserved, err
		}
	}

	if batch && cursor.route != "" {
		for i, r := range routes {
			if r.scanKey() == cursor.route {
				routes = routes[i:]
				break
			}
		}
	}
	seenInboxes := make(map[string]struct{}, len(routes))
	seenEntries := make(map[string]struct{})
	var items []inboxWorkItem
	remaining := articleDirectoryBatch

	for i, r := range routes {
		routeKey := r.scanKey()
		if batch && r.article != nil {
			if remaining == 0 {
				*cursor = articleScanCursor{section: cursor.section, route: routeKey}
				return items, reserved, nil
			}
			remaining--
		}
		inboxID, err := r.resolveID(ctx, client)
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
			if r.article != nil && !isStopRunError(err) && isNotFoundError(err) {
				continue
			}
			return nil, reserved, err
		}
		if batch {
			sortArticleEntries(entries)
		}
		eligible := make([]storage.Entry, 0, len(entries))
		origIndexByID := make(map[string]int, len(entries))
		for j, entry := range entries {
			if batch && routeKey == cursor.route && cursor.after != "" && articleEntryKey(entry) <= cursor.after {
				continue
			}
			normEntryID := normalizeSourceID(backend, entry.ID)
			if r.skipEntry(entry, normInboxID, reserved, nonMixedReserved, isCD2) {
				continue
			}
			if r.article != nil {
				if !entry.IsDir && entry.Size < int64(cfg.Engine.MinVideoMB)<<20 {
					continue
				}
				if _, held := pending[normEntryID]; held || isDismissedMatchAt(dismissed, backend+":mixed:"+normEntryID, backend, normEntryID, entry.Mtime) {
					continue
				}
			} else if skipPendingUnchanged {
				if pendingUpdatedAt, held := pending[normEntryID]; held {
					if !(isPathBasedBackend(backend) && entry.Mtime > 0 && pendingUpdatedAt > 0 && entry.Mtime > pendingUpdatedAt) {
						continue
					}
				}
			}
			if _, dup := seenEntries[normEntryID]; dup {
				continue
			}

			entryCopy := entry
			entryCopy.ID = normEntryID
			effectiveRoute := resolveEffectiveRoute(cfg, backend, normEntryID, r.routeHint)
			if resMatcher != nil && resMatcher.isEntryFullyReserved(ctx, client, cfg, effectiveRoute, r.article, inboxID, r.ref, entryCopy, reserved) {
				continue
			}
			seenEntries[normEntryID] = struct{}{}
			origIndexByID[normEntryID] = j
			eligible = append(eligible, entryCopy)
		}

		grouped := groupDirectoryEntries(eligible, cfg, backend, r.ref, inboxID, r.routeHint, r.article)
		highWaterIdx := -1
		for _, gw := range grouped {
			if origIdx, ok := origIndexByID[gw.item.entry.ID]; ok && origIdx > highWaterIdx {
				highWaterIdx = origIdx
			}
			for _, gf := range gw.item.groupedFiles {
				if origIdx, ok := origIndexByID[gf.ID]; ok && origIdx > highWaterIdx {
					highWaterIdx = origIdx
				}
			}
			items = append(items, gw.item)
			if maxItems > 0 && len(items) >= maxItems {
				if batch {
					switch {
					case highWaterIdx+1 < len(entries):
						*cursor = articleScanCursor{section: cursor.section, route: routeKey, after: articleEntryKey(entries[highWaterIdx])}
					case i+1 < len(routes):
						*cursor = articleScanCursor{section: cursor.section, route: routes[i+1].scanKey()}
					default:
						*cursor = articleScanCursor{section: nextSection}
					}
				}
				return items, reserved, nil
			}
		}
	}
	*cursor = articleScanCursor{section: nextSection}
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
	scanned, _, pending, err := e.ScanToWorkbenchDetailed(ctx)
	return scanned, pending, err
}

// ScanToWorkbenchDetailed performs a read-only scan across configured inboxes, prunes ghost pending
// review items whose cloud sources have been deleted, and writes preview plans into review_queue.
func (e *Engine) ScanToWorkbenchDetailed(ctx context.Context) (int, int, []db.ReviewItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		scanned int
		pruned  int
		pending []db.ReviewItem
	)
	lockErr := e.WithMaintenanceTask(ctx, "scanning", "扫描收件箱", true, func(ctx context.Context) error {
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

		scraperEng, err := e.NewScraperEngine(cfg)
		if err != nil {
			return formatScraperInitError(err)
		}
		advisor := ai.NewAdvisorFromConfig(cfg.Ai)
		aliases := e.loadTitleAliases(ctx)

		dismissedMap := e.loadDismissedUpdatedAtMap(ctx)
		workItems, reserved, err := e.collectInboxBatchWithOptions(ctx, client, cfg, cfg.Engine.MaxItemsPerRun, &e.workbenchCursor, dismissedMap, true, false)
		if err != nil {
			return err
		}

		backend := effectiveBackendName(cfg, client)
		isCD2 := isPathBasedBackend(client.BackendName())
		var offlineSnap offlineTaskSnapshot
		if cfg.Article.Inbox != "" {
			offlineSnap, err = loadOfflineTaskSnapshot(ctx, client, cfg)
			if err != nil {
				return fmt.Errorf("Article 任务状态查询失败: %w", err)
			}
		}
		existingPendingKeys := make(map[string]struct{})
		if existingPending, listErr := e.db.ListReviewItems(ctx, "pending"); listErr == nil {
			var prunedCount int
			prunedCount, existingPendingKeys = e.pruneMissingPendingReviews(ctx, client, cfg, backend, isCD2, existingPending, reserved)
			pruned += prunedCount
		}
		resMatcher, err := e.newPendingReservationMatcher(ctx, client, cfg, backend, false, true)
		if err != nil {
			return err
		}
		if _, dedupErr := e.db.DeduplicatePendingReviewItems(ctx); dedupErr != nil {
			return dedupErr
		}
		cleanMatcher := newCleanTargetMatcher(client, cfg, aliases)
		looseNames := make([]string, 0, len(workItems))
		for _, wi := range workItems {
			if !wi.entry.IsDir && len(wi.groupedFiles) == 0 && cleaner.IsVideo(wi.entry.Name) {
				looseNames = append(looseNames, wi.entry.Name)
			}
		}
		cleanMatcher.Precluster(looseNames)
		tgPromptsSent := 0

		for _, item := range workItems {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			normID := normalizeSourceID(backend, item.entry.ID)
			if resMatcher != nil && resMatcher.isEntryFullyReserved(ctx, client, cfg, item.routeHint, item.article, item.inboxID, item.inboxRef, item.entry, reserved) {
				continue
			}
			effectiveRoute := resolveEffectiveRoute(cfg, backend, normID, item.routeHint)
			sourceKey := fmt.Sprintf("%s:%s:%s", backend, effectiveRoute, normID)
			if _, held := existingPendingKeys[sourceKey]; item.article != nil && (held || offlineSnap.skipReasonForItem(backend, item) != "") {
				continue
			}
			if isDismissedMatchAt(dismissedMap, sourceKey, backend, normID, item.entry.Mtime) {
				continue
			}
			files, fileParents, fileRelDirs, err := collectWorkItemFiles(ctx, client, item, reserved)
			if err != nil {
				if isStopRunError(err) || ctx.Err() != nil {
					return err
				}
				if isNotFoundError(err) {
					continue
				}
				rev := buildReviewItemFromPlan(backend, item.inboxRef, item.entry, effectiveRoute, []storage.Entry{}, &resourcePlan{
					NeedsReview: true,
					Reason:      err.Error(),
				}, err.Error())
				_, wasPending := existingPendingKeys[rev.SourceKey]
				if upErr := e.db.UpsertReviewItem(ctx, rev); upErr != nil {
					return upErr
				}
				existingPendingKeys[rev.SourceKey] = struct{}{}
				if !wasPending && tgPromptsSent < maxTelegramReviewPrompts {
					tgPromptsSent++
					e.maybeSendTelegramReviewPromptAsync(cfg, rev, 0)
				}
				scanned++
				continue
			}
			if item.article != nil {
				if settled, _ := e.checkSettling(item.entry, files, cfg.Engine.SettleMinutes); !settled || articleIncomplete(item.entry, files) {
					continue
				}
			}
			if isDismissedMatchAt(dismissedMap, sourceKey, backend, normID, maxEntryMtime(item.entry, files)) {
				continue
			}
			units, wasSplit := splitWorkUnitsIfMultiWork(ctx, client, item, files, fileParents, fileRelDirs, cfg)
			for _, unit := range units {
				if resMatcher != nil && resMatcher.isUnitReserved(item.inboxRef, unit) {
					continue
				}
				unitRelDirs := fileRelDirs
				if wasSplit || unit.fileRelDirs != nil {
					unitRelDirs = unit.fileRelDirs
				}
				parentID := firstNonEmpty(unit.sourceParentID, item.inboxID)
				unitNormID := normalizeSourceID(backend, unit.entry.ID)
				unitEffectiveRoute := resolveEffectiveRoute(cfg, backend, unitNormID, effectiveRoute)
				unitSourceKey := fmt.Sprintf("%s:%s:%s", backend, unitEffectiveRoute, unitNormID)
				existingRev, findErr := e.db.FindPendingReviewBySource(ctx, backend, unitSourceKey, unitNormID)
				if findErr != nil {
					return findErr
				}
				planOpts := planOptions{
					Article:          item.article,
					LiveScrape:       true,
					AllowAI:          true,
					Aliases:          aliases,
					SourceParentID:   parentID,
					SourceDirPath:    resolveSourceOSDir(client, unit.entry, parentID),
					FileRelDirs:      unitRelDirs,
					GroupFolderTitle: item.groupTitle,
					CleanMatcher:     cleanMatcher,
				}
				var manualConflictReason string
				var preservedManualNum, preservedManualTitle, preservedManualType string
				if existingRev != nil && item.article == nil {
					preservedManualNum, preservedManualTitle, preservedManualType, manualConflictReason = applyPreservedManualReviewOptions(cfg, existingRev, &planOpts)
				}
				plan, err := buildResourcePlan(ctx, unit.entry, unit.files, effectiveRoute, cfg, scraperEng, advisor, planOpts)
				if err != nil {
					return err
				}
				plan.FileParents = unitFileParents(unit.files, fileParents, parentID)
				if len(unitRelDirs) > 0 {
					plan.FileRelDirs = unitRelDirs
				}
				if manualConflictReason != "" {
					plan.Conflict = true
					plan.NeedsReview = true
					plan.Reason = manualConflictReason
				} else if preservedManualNum != "" && plan.Movie != nil && !metadata.SameNumber(plan.Movie.Number, preservedManualNum) {
					plan.Conflict = true
					plan.NeedsReview = true
					plan.Reason = fmt.Sprintf("手动指定番号 %s 与刮削详情番号 %s 不一致，请重新核对", preservedManualNum, plan.Movie.Number)
				}
				if plan.NoVideo {
					continue
				}
				effectiveTargetDir, effectiveTargetDirMode := normalizeManualTargetDir(planOpts.OverrideTargetDir, planOpts.OverrideTargetDirMode)
				if !plan.NeedsReview && strings.TrimSpace(plan.MediaType) != "" && plan.OrganizeMode != config.OrganizeModeInplace && effectiveTargetDir == "" {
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
					if rule := cleaner.MatchBlockedSource([]string{unit.entry.Name, item.inboxRef}, cfg.Words.BlockedSources); rule != "" {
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
				if reason == "" && isJavScrapeCategory(cfg, plan.MediaType) && plan.Parsed.Confidence == "low" {
					reason = "低置信度番号，请人工复核"
				}
				rev := buildReviewItemFromPlan(backend, item.inboxRef, unit.entry, effectiveRoute, unit.files, plan, reason)
				if existingRev != nil {
					if rev.ManualNumber == "" {
						rev.ManualNumber = preservedManualNum
					}
					if rev.ManualType == "" {
						rev.ManualType = preservedManualType
					}
					if rev.ManualTitle == "" {
						rev.ManualTitle = preservedManualTitle
					}
				}
				if effectiveTargetDir != "" {
					rev.ManualTargetDir = effectiveTargetDir
					rev.ManualTargetDirMode = effectiveTargetDirMode
				}
				_, wasPending := existingPendingKeys[rev.SourceKey]
				if err := e.db.UpsertReviewItem(ctx, rev); err != nil {
					return err
				}
				snapIn := planSnapshotInput{
					Review:                rev,
					Cfg:                   cfg,
					Backend:               backend,
					SourceDir:             item.inboxRef,
					Entry:                 unit.entry,
					Files:                 unit.files,
					Plan:                  plan,
					SourcePath:            joinDisplayPath(item.inboxRef, unit.entry.Name),
					Client:                client,
					FileParents:           plan.FileParents,
					ExplicitTargetDir:     effectiveTargetDir,
					ExplicitTargetDirMode: effectiveTargetDirMode,
				}
				if effectiveTargetDir != "" {
					snapIn.LibDir = effectiveTargetDir
				}
				rev.PlanID = e.persistReviewSnapshot(ctx, 0, rev.SourceKey, snapIn)
				if rev.PlanID == 0 {
					return ErrNoValidSnapshot
				}
				existingPendingKeys[rev.SourceKey] = struct{}{}
				if !wasPending && tgPromptsSent < maxTelegramReviewPrompts {
					tgPromptsSent++
					e.maybeSendTelegramReviewPromptAsync(cfg, rev, 0)
				}
				scanned++
			}
		}

		pending, err = e.db.ListReviewItems(ctx, "pending")
		if err != nil {
			return err
		}
		e.logf("INFO", "workbench", 0, "工作台只读扫描完成，共预览/更新 %d 项", scanned)
		return nil
	})
	return scanned, pruned, pending, lockErr
}

// pruneMissingPendingReviews batch-verifies active pending review items grouped by parent directory
// and removes ghost items whose cloud sources have been deleted. Transient storage errors are skipped conservatively.
func (e *Engine) pruneMissingPendingReviews(
	ctx context.Context,
	client storage.Client,
	cfg config.AppConfig,
	backend string,
	isPathBased bool,
	existingPending []db.ReviewItem,
	reserved map[string]struct{},
) (int, map[string]struct{}) {
	existingPendingKeys := make(map[string]struct{}, len(existingPending))
	backendPrefix := strings.ToLower(strings.TrimSpace(backend)) + ":"

	type resolvedDirEntry struct {
		id  string
		err error
	}
	type listedDirEntry struct {
		entries  map[string]storage.Entry
		notFound bool
		err      error
	}

	resolvedDirCache := make(map[string]resolvedDirEntry)
	dirEntriesCache := make(map[string]listedDirEntry)

	resolveDirCached := func(ref string) (string, error) {
		key := strings.TrimSpace(ref)
		if cached, ok := resolvedDirCache[key]; ok {
			return cached.id, cached.err
		}
		id, err := resolveSourceParent(ctx, client, cfg, key)
		id = strings.TrimSpace(id)
		resolvedDirCache[key] = resolvedDirEntry{id: id, err: err}
		return id, err
	}

	listDirCached := func(dirID string) listedDirEntry {
		key := strings.TrimSpace(dirID)
		if cached, ok := dirEntriesCache[key]; ok {
			return cached
		}
		list, err := client.ListDir(ctx, key)
		if err != nil {
			if isNotFoundError(err) {
				ent := listedDirEntry{notFound: true}
				dirEntriesCache[key] = ent
				return ent
			}
			ent := listedDirEntry{err: err}
			dirEntriesCache[key] = ent
			return ent
		}
		m := make(map[string]storage.Entry, len(list))
		for _, item := range list {
			m[normalizeSourceID(backend, item.ID)] = item
		}
		ent := listedDirEntry{entries: m}
		dirEntriesCache[key] = ent
		return ent
	}

	pruned := 0
	for _, rev := range existingPending {
		if isReservedDirEntry(rev.SourceID, rev.IsDir, reserved, isPathBased) {
			_ = e.db.UpdateReviewItemStatus(ctx, rev.ID, "dismissed")
			continue
		}
		if ctx.Err() != nil {
			existingPendingKeys[rev.SourceKey] = struct{}{}
			continue
		}
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(rev.SourceKey)), backendPrefix) {
			existingPendingKeys[rev.SourceKey] = struct{}{}
			continue
		}

		normID := normalizeSourceID(backend, rev.SourceID)
		if normID == "" {
			existingPendingKeys[rev.SourceKey] = struct{}{}
			continue
		}

		parentID := ""
		confirmedDeleted := false

		if isPathBased {
			if strings.HasPrefix(normID, "/") && normID != "/" {
				parentID = path.Dir(normID)
			}
		} else {
			if rev.PlanID > 0 {
				if planRec, pErr := e.db.GetOrganizePlan(ctx, rev.PlanID); pErr == nil && planRec != nil {
					var snap organizePlanSnapshot
					if json.Unmarshal([]byte(planRec.PlanJSON), &snap) == nil {
						if !rev.IsDir && snap.FileParents != nil {
							parentID = strings.TrimSpace(firstNonEmpty(snap.FileParents[normID], snap.FileParents[rev.SourceID]))
						}
						if parentID == "" {
							parentID = strings.TrimSpace(snap.SourceParentID)
						}
					}
				}
			}
			if parentID == "" && strings.TrimSpace(rev.SourceDir) != "" {
				resolvedID, rErr := resolveDirCached(rev.SourceDir)
				if rErr != nil {
					if isNotFoundError(rErr) {
						confirmedDeleted = true
					} else {
						// Conservative skip on network/timeout/rate-limit/duplicate errors.
						existingPendingKeys[rev.SourceKey] = struct{}{}
						continue
					}
				} else {
					parentID = resolvedID
				}
			}
		}

		if !confirmedDeleted {
			if parentID != "" {
				listed := listDirCached(parentID)
				if listed.err != nil {
					existingPendingKeys[rev.SourceKey] = struct{}{}
					continue
				}
				if listed.notFound {
					confirmedDeleted = true
				} else if _, exists := listed.entries[normID]; !exists {
					confirmedDeleted = true
				}
			} else if rev.IsDir {
				if isPathBased && normID == "/" {
					existingPendingKeys[rev.SourceKey] = struct{}{}
					continue
				}
				listed := listDirCached(normID)
				if listed.err != nil {
					existingPendingKeys[rev.SourceKey] = struct{}{}
					continue
				}
				if listed.notFound {
					confirmedDeleted = true
				}
			} else {
				// Cannot resolve parent directory reliably: skip conservatively.
				existingPendingKeys[rev.SourceKey] = struct{}{}
				continue
			}
		}

		if !confirmedDeleted {
			existingPendingKeys[rev.SourceKey] = struct{}{}
			continue
		}

		e.markOrganizePlansForSource(ctx, rev.SourceKey, planStatusStale, -1)
		if delErr := e.db.DeleteReviewItem(ctx, rev.ID); delErr == nil {
			pruned++
		}
	}

	if pruned > 0 {
		e.logf("INFO", "workbench", 0, "已清理 %d 条源文件不存在的待确认记录", pruned)
	}
	return pruned, existingPendingKeys
}

// RescrapeReviewItem updates a review item's number/type or switches its candidate and recalculates preview paths.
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
	return e.RescrapeReviewItemDetailed(ctx, id, ReviewRescrapeOptions{
		Number:      number,
		MediaType:   mediaType,
		Provider:    provider,
		MovieID:     movieID,
		ManualTitle: manualTitle,
	})
}

// RescrapeReviewItemDetailed updates a review item via number, direct URL, candidate selection, or locked fields.
func (e *Engine) RescrapeReviewItemDetailed(
	ctx context.Context,
	id int64,
	opts ReviewRescrapeOptions,
) (*db.ReviewItem, error) {
	return e.rescrapeReviewItemWithMatcher(ctx, id, opts, nil)
}

func (e *Engine) rescrapeReviewItemWithMatcher(
	ctx context.Context,
	id int64,
	opts ReviewRescrapeOptions,
	sharedMatcher *cleanTargetMatcher,
) (*db.ReviewItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !e.runMu.TryLock() {
		return nil, e.busyError(ErrAlreadyRunning)
	}
	defer e.runMu.Unlock()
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

	number := strings.TrimSpace(opts.Number)
	provider := strings.TrimSpace(opts.Provider)
	movieID := strings.TrimSpace(opts.MovieID)
	manualTitle := strings.TrimSpace(opts.ManualTitle)
	scrapeURL := strings.TrimSpace(opts.URL)

	targetType := strings.ToLower(strings.TrimSpace(opts.MediaType))
	if targetType != "" {
		cat, ok := cfg.CategoryByID(targetType)
		if !ok {
			return nil, fmt.Errorf("未知分类: %s", opts.MediaType)
		}
		targetType = cat.ID
	} else {
		if m := strings.ToLower(strings.TrimSpace(item.ManualType)); m != "" {
			targetType = m
		} else if d := strings.ToLower(strings.TrimSpace(item.DetectedType)); d != "" {
			targetType = d
		} else if number != "" || scrapeURL != "" {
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

	// Storage client (optional) resolves the local media dir for LOCAL_NFO and enables snapshot hashing.
	var client storage.Client
	if cfg.Configured() && e.storageFactory != nil {
		if c, cErr := e.storageFactory(cfg); cErr == nil && c != nil {
			client = c
			defer closeIfCloser(client)
		}
	}
	localMediaDir := resolveSourceOSDir(client, entry, "")
	var sourceParentID string
	if !entry.IsDir {
		if isPathBasedBackend(effectiveBackendName(cfg, client)) && strings.HasPrefix(entry.ID, "/") {
			sourceParentID = path.Dir(entry.ID)
		} else if client != nil && strings.TrimSpace(item.SourceDir) != "" {
			sourceParentID, _ = resolveSourceParent(ctx, client, cfg, item.SourceDir)
		}
	}

	if opts.PlanID != 0 && opts.PlanID != item.PlanID {
		return nil, ErrPlanStale
	}
	if !db.IsNonTerminalReviewStatus(item.Status) {
		return nil, ErrNoValidSnapshot
	}
	var prior organizePlanSnapshot
	verified := false
	if item.PlanID > 0 {
		previous, err := e.db.GetOrganizePlan(ctx, item.PlanID)
		if err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(previous.PlanJSON), &prior) != nil || prior.SourceID != entry.ID || prior.IsDir != entry.IsDir || prior.SourceName != entry.Name {
			return nil, ErrPlanStale
		}
		if prior.TaskKind == snapshotTaskReplacement || prior.TaskKind == snapshotTaskAmbiguousReplacement {
			return nil, fmt.Errorf("%w，请先核对库中洗版目标，再重新提交洗版任务", ErrNoValidSnapshot)
		}
		isScopedLock := prior.ExplicitTargetDir != "" || prior.ExplicitMode != ""
		if isScopedLock && prior.ExplicitCategoryID != "" && prior.ExplicitCategoryID != targetType {
			return nil, fmt.Errorf("当前任务已指定分类 %s，请按新分类重新提交任务", prior.ExplicitCategoryID)
		}
		if prior.StorageInstanceID != "" {
			if !prior.matchesStorage(cfg, client) {
				return nil, ErrPlanStale
			}
			reserved := e.resolveReservedDirs(ctx, client, cfg)
			if err := e.verifySnapshotSource(ctx, client, &prior, reserved, false); err != nil {
				if !errors.Is(err, ErrPlanStale) {
					return nil, err
				}
				if healErr := e.refreshStaleSnapshotForRescrape(ctx, cfg, client, item, &entry, &prior, &sourceParentID, reserved); healErr != nil {
					return nil, healErr
				}
			}
			verified = true
		}
		files = prior.Files
		sourceParentID = firstNonEmpty(prior.SourceParentID, sourceParentID)
	}

	scraperEng, err := e.NewScraperEngine(cfg)
	if err != nil {
		return nil, formatScraperInitError(err)
	}
	advisor := ai.NewAdvisorFromConfig(cfg.Ai)
	aliases := e.loadTitleAliases(ctx)
	effectiveRoute := resolveEffectiveRoute(cfg, effectiveBackendName(cfg, nil), item.SourceID, item.RouteHint)

	maxLen := cfg.Jav.MaxTitleLen
	if maxLen <= 0 {
		maxLen = 60
	}

	effectiveTargetDir, effectiveTargetDirMode := normalizeManualTargetDir(item.ManualTargetDir, item.ManualTargetDirMode)
	legacyScopedTargetDir := false
	if effectiveTargetDir == "" && strings.TrimSpace(prior.ExplicitTargetDir) != "" {
		effectiveTargetDir = strings.TrimSpace(prior.ExplicitTargetDir)
		if strings.TrimSpace(prior.ExplicitTargetDirMode) != "" {
			effectiveTargetDir, effectiveTargetDirMode = normalizeManualTargetDir(effectiveTargetDir, prior.ExplicitTargetDirMode)
		} else {
			legacyScopedTargetDir = true
		}
	}
	if opts.TargetDir != nil {
		rawDir := strings.TrimSpace(*opts.TargetDir)
		legacyScopedTargetDir = false
		if rawDir == "" {
			effectiveTargetDir = ""
			effectiveTargetDirMode = ""
		} else {
			mode := effectiveTargetDirMode
			if opts.TargetDirMode != nil {
				mode = *opts.TargetDirMode
			}
			effectiveTargetDir, effectiveTargetDirMode = normalizeManualTargetDir(rawDir, mode)
		}
	} else if opts.TargetDirMode != nil && effectiveTargetDir != "" {
		legacyScopedTargetDir = false
		effectiveTargetDir, effectiveTargetDirMode = normalizeManualTargetDir(effectiveTargetDir, *opts.TargetDirMode)
	}
	planOverrideTargetDir := effectiveTargetDir
	planOverrideTargetDirMode := effectiveTargetDirMode
	if legacyScopedTargetDir {
		planOverrideTargetDirMode = targetDirModeNested
	}
	savedManualTargetDir := effectiveTargetDir
	savedManualTargetDirMode := effectiveTargetDirMode
	if legacyScopedTargetDir {
		savedManualTargetDir = ""
		savedManualTargetDirMode = ""
	}

	var (
		plan *resourcePlan
		upd  db.ReviewScrapeUpdate
	)

	switch {
	case !strings.EqualFold(catCfg.Pipeline, config.PipelineScrape):
		effectiveManualTitle := manualTitle
		if strings.EqualFold(catCfg.Pipeline, config.PipelineClean) && effectiveManualTitle != "" &&
			isRawSourceTitleOverride(effectiveManualTitle, entry.Name, entry.IsDir, maxLen) {
			effectiveManualTitle = ""
		}
		var autoTitle string
		if strings.EqualFold(catCfg.Pipeline, config.PipelineClean) && effectiveManualTitle != "" {
			if autoPlan, aErr := buildResourcePlan(ctx, entry, files, effectiveRoute, cfg, scraperEng, advisor, planOptions{
				OverrideType: targetType,
				AllowAI:      false,
				Aliases:      aliases,
			}); aErr == nil && autoPlan != nil {
				autoTitle = autoPlan.CleanTitle
			}
		}

		cleanMatcher := sharedMatcher
		if cleanMatcher == nil && strings.EqualFold(catCfg.Pipeline, config.PipelineClean) {
			cleanMatcher = newCleanTargetMatcher(client, cfg, aliases)
		}

		plan, err = buildResourcePlan(ctx, entry, files, effectiveRoute, cfg, scraperEng, advisor, planOptions{
			OverrideType:          targetType,
			OverrideTitle:         effectiveManualTitle,
			OverrideTargetDir:     planOverrideTargetDir,
			OverrideTargetDirMode: planOverrideTargetDirMode,
			LiveScrape:            true,
			AllowAI:               true,
			Aliases:               aliases,
			SourceParentID:        sourceParentID,
			SourceDirPath:         localMediaDir,
			FileRelDirs:           prior.FileRelDirs,
			CleanMatcher:          cleanMatcher,
		})
		if err != nil {
			return nil, err
		}
		if len(prior.FileRelDirs) > 0 {
			plan.FileRelDirs = prior.FileRelDirs
		}
		sanitizedManual := sanitizeCNTitle(effectiveManualTitle, maxLen)
		if strings.EqualFold(catCfg.Pipeline, config.PipelineClean) && sanitizedManual != "" {
			e.recordCNLearnCorrection(ctx, id, item.SourceName, autoTitle, plan.CleanTitle)
		}
		upd = db.ReviewScrapeUpdate{
			ManualNumber:        number,
			ManualType:          targetType,
			ManualTitle:         sanitizedManual,
			ManualTargetDir:     savedManualTargetDir,
			ManualTargetDirMode: savedManualTargetDirMode,
			JavSuffix:           "",
			Reason:              strings.TrimSpace(plan.Reason),
			ScrapedJSON:         "{}",
			PreviewTargetDir:    plan.TargetDir,
			PreviewFilesJSON:    marshalMoveTargets(plan.Moves),
			DeletedFilesJSON:    marshalEntryNames(plan.Junk),
		}

	case (strings.EqualFold(catCfg.Scraper, config.ScraperTPDB) || strings.EqualFold(provider, tpdb.ProviderName)) && scrapeURL == "" && len(opts.Providers) == 0:
		existingMovie, existingCands := unmarshalScrapedPayload(item.ScrapedJSON)
		lockedFields := resolveRescrapeLockedFields(opts.LockedFields, existingMovie)
		var selectedMovie *metadata.Movie
		var conflictNote string

		tpdbReady := cfg.TPDB.Enabled && strings.TrimSpace(cfg.TPDB.APIKey) != ""
		if strings.EqualFold(provider, tpdb.ProviderName) && movieID != "" {
			if !tpdbReady {
				return nil, errors.New("TPDB 未启用或未配置 API Key")
			}
			tpdbClient := newTPDBClient(cfg)
			info, scrapeErr := tpdbClient.GetScene(ctx, movieID)
			if scrapeErr != nil {
				return nil, fmt.Errorf("切换 TPDB 候选失败 (%s): %w", movieID, scrapeErr)
			}
			if cfg.Translator.Enabled {
				applyTranslatorToMovieRespectingLocks(ctx, buildTranslatorFromConfig(cfg), info, existingMovie, lockedFields)
			}
			preserveLockedMovieFields(existingMovie, info, lockedFields)
			selectedMovie = info
		} else if tpdbReady {
			query := firstNonEmpty(number, manualTitle, strings.TrimSpace(item.ManualNumber), strings.TrimSpace(item.DetectedNumber), strings.TrimSpace(item.ManualTitle), item.SourceName)
			tpdbClient := newTPDBClient(cfg)
			res, scrapeErr := tpdbClient.ScrapeFilename(ctx, query)
			if scrapeErr != nil {
				return nil, fmt.Errorf("TPDB 刮削 %q 失败: %w", query, scrapeErr)
			}
			if res != nil && res.Conflict {
				conflictNote = firstNonEmpty(res.ConflictReason, "TPDB 候选存在冲突，请人工核对")
				existingCands = res.Candidates
			} else if res != nil {
				m := res.Movie
				if cfg.Translator.Enabled {
					applyTranslatorToMovieRespectingLocks(ctx, buildTranslatorFromConfig(cfg), &m, existingMovie, lockedFields)
				}
				preserveLockedMovieFields(existingMovie, &m, lockedFields)
				selectedMovie = &m
				existingCands = res.Candidates
			}
		}
		if selectedMovie != nil {
			if len(lockedFields) > 0 {
				selectedMovie.LockedFields = metadata.UniqueStrings(lockedFields)
			} else {
				selectedMovie.LockedFields = nil
			}
			if opts.LockedFields != nil {
				syncMovieFieldTraceLocks(selectedMovie, lockedFields)
			}
		}

		plan, err = buildResourcePlan(ctx, entry, files, effectiveRoute, cfg, scraperEng, advisor, planOptions{
			OverrideType:          targetType,
			OverrideNumber:        number,
			OverrideTitle:         manualTitle,
			OverrideTargetDir:     planOverrideTargetDir,
			OverrideTargetDirMode: planOverrideTargetDirMode,
			ExistingMovie:         selectedMovie,
			ExistingCands:         existingCands,
			LockedFields:          lockedFields,
			LiveScrape:            false,
			Aliases:               aliases,
			SourceParentID:        sourceParentID,
			SourceDirPath:         localMediaDir,
		})
		if err != nil {
			return nil, err
		}
		if conflictNote != "" {
			plan.Conflict = true
			plan.NeedsReview = true
			plan.Reason = conflictNote
		}
		sanitizedManual := sanitizeCNTitle(manualTitle, maxLen)
		upd = db.ReviewScrapeUpdate{
			ManualNumber:        plan.Number,
			ManualType:          targetType,
			ManualTitle:         sanitizedManual,
			ManualTargetDir:     savedManualTargetDir,
			ManualTargetDirMode: savedManualTargetDirMode,
			JavSuffix:           plan.Suffix,
			Reason:              strings.TrimSpace(plan.Reason),
			ScrapedJSON:         marshalScrapedPayload(plan.Movie, plan.Candidates),
			PreviewTargetDir:    plan.TargetDir,
			PreviewFilesJSON:    marshalMoveTargets(plan.Moves),
			DeletedFilesJSON:    marshalEntryNames(plan.Junk),
		}

	default:
		existingMovie, existingCands := unmarshalScrapedPayload(item.ScrapedJSON)
		lockedFields := resolveRescrapeLockedFields(opts.LockedFields, existingMovie)
		var (
			selectedMovie *metadata.Movie
			conflictNote  string
		)

		scOpts := &scraper.ScrapeOptions{
			Providers:    opts.Providers,
			Force:        len(opts.Providers) > 0,
			Dir:          localMediaDir,
			Existing:     existingMovie,
			LockedFields: lockedFields,
		}
		switch {
		case scrapeURL != "":
			scOpts.NoCache = true
			res, scrapeErr := scraperEng.ScrapeURL(ctx, scrapeURL, scOpts)
			if scrapeErr != nil {
				return nil, fmt.Errorf("URL 刮削失败 (%s): %w", scrapeURL, scrapeErr)
			}
			m := res.Movie
			selectedMovie = &m
			existingCands = res.Candidates
			if res.Conflict {
				conflictNote = res.ConflictReason
			}
			if number == "" {
				number = m.Number
			}

		case provider != "" && movieID != "":
			info, scrapeErr := scraperEng.GetMovie(ctx, provider, movieID, scOpts)
			if scrapeErr != nil {
				return nil, fmt.Errorf("切换候选失败 (%s/%s): %w", provider, movieID, scrapeErr)
			}
			selectedMovie = info
			if number == "" {
				number = info.Number
			}

		default:
			if number == "" {
				number = strings.TrimSpace(item.ManualNumber)
			}
			if number == "" {
				number = strings.TrimSpace(item.DetectedNumber)
			}
			if number == "" {
				return nil, errors.New("请输入有效的日区番号")
			}
			scrapeNum := number
			if np := jav.ParseName(number); np.IsJAV && np.Number != "" {
				scrapeNum = np.Number
			}
			if cfg.Scraper.Enabled || len(opts.Providers) > 0 {
				if len(scOpts.Providers) == 0 && len(catCfg.ScraperProviders) > 0 {
					scOpts.Providers = catCfg.ScraperProviders
				}
				res, scrapeErr := scraperEng.ScrapeByNumber(ctx, scrapeNum, scOpts)
				if scrapeErr != nil {
					return nil, fmt.Errorf("刮削番号 %s 失败: %w", scrapeNum, scrapeErr)
				}
				m := res.Movie
				selectedMovie = &m
				existingCands = res.Candidates
				if res.Conflict {
					conflictNote = res.ConflictReason
				}
			} else if existingMovie != nil && metadata.SameNumber(existingMovie.Number, scrapeNum) {
				cp := *existingMovie
				selectedMovie = &cp
			}
		}
		if selectedMovie != nil {
			if len(lockedFields) > 0 {
				selectedMovie.LockedFields = metadata.UniqueStrings(lockedFields)
			} else {
				selectedMovie.LockedFields = nil
			}
			if opts.LockedFields != nil {
				syncMovieFieldTraceLocks(selectedMovie, lockedFields)
			}
		}

		sanitizedManual := sanitizeCNTitle(manualTitle, maxLen)
		plan, err = buildResourcePlan(ctx, entry, files, effectiveRoute, cfg, scraperEng, advisor, planOptions{
			OverrideType:          targetType,
			OverrideNumber:        number,
			OverrideTitle:         sanitizedManual,
			OverrideTargetDir:     planOverrideTargetDir,
			OverrideTargetDirMode: planOverrideTargetDirMode,
			ExistingMovie:         selectedMovie,
			ExistingCands:         existingCands,
			LockedFields:          lockedFields,
			LiveScrape:            false,
			Aliases:               aliases,
			SourceParentID:        sourceParentID,
			SourceDirPath:         localMediaDir,
		})
		if err != nil {
			return nil, err
		}
		if conflictNote != "" {
			plan.Conflict = true
		}
		upd = db.ReviewScrapeUpdate{
			ManualNumber:        plan.Number,
			ManualType:          targetType,
			ManualTitle:         sanitizedManual,
			ManualTargetDir:     savedManualTargetDir,
			ManualTargetDirMode: savedManualTargetDirMode,
			JavSuffix:           plan.Suffix,
			Reason:              firstNonEmpty(conflictNote, strings.TrimSpace(plan.Reason)),
			ScrapedJSON:         marshalScrapedPayload(plan.Movie, plan.Candidates),
			PreviewTargetDir:    plan.TargetDir,
			PreviewFilesJSON:    marshalMoveTargets(plan.Moves),
			DeletedFilesJSON:    marshalEntryNames(plan.Junk),
		}
	}

	if plan == nil {
		return nil, ErrNoValidSnapshot
	}
	snapIn := planSnapshotInput{
		Review:      item,
		Cfg:         cfg,
		Backend:     effectiveBackendName(cfg, client),
		SourceDir:   item.SourceDir,
		Entry:       entry,
		Files:       files,
		Plan:        plan,
		SourcePath:  joinDisplayPath(item.SourceDir, item.SourceName),
		Client:      client,
		FileParents: prior.FileParents,
	}
	explicitCatID := ""
	if prior.ExplicitTargetDir != "" || prior.ExplicitMode != "" {
		explicitCatID = prior.ExplicitCategoryID
	}
	snapIn.ExplicitMode = strings.ToLower(strings.TrimSpace(prior.ExplicitMode))
	snapIn.ExplicitCategoryID = strings.ToLower(strings.TrimSpace(explicitCatID))
	snapIn.ExplicitTargetDir = effectiveTargetDir
	snapIn.ExplicitTargetDirMode = effectiveTargetDirMode
	if snapIn.ExplicitTargetDir != "" {
		snapIn.LibDir = snapIn.ExplicitTargetDir
	}
	snapIn.applyOverrides(plan)
	upd.PreviewTargetDir = plan.TargetDir
	if !isDestructiveOrganizeMode(plan.OrganizeMode) {
		upd.DeletedFilesJSON = "[]"
	}
	// Re-evaluate blocked-source and duplicate-intercept warnings on the updated plan
	// so rescrape/manual edits do not silently clear active guardrails.
	if strings.EqualFold(catCfg.Pipeline, config.PipelineClean) && upd.Reason == "" {
		if rule := cleaner.MatchBlockedSource([]string{entry.Name, item.SourceDir}, cfg.Words.BlockedSources); rule != "" {
			upd.Reason = "命中屏蔽来源: " + rule
		}
	}
	if cfg.Engine.DuplicateIntercept && upd.Reason == "" {
		if fp := computePlanFingerprint(entry.Name, plan); fp != "" {
			if dupHits, dupErr := e.db.FindIngestedByFingerprint(ctx, fp); dupErr == nil && len(dupHits) > 0 {
				dupTitle := firstNonEmpty(dupHits[0].JavTitle, dupHits[0].JavNumber, dupHits[0].OriginalName)
				upd.Reason = "命中库内疑似重复: " + dupTitle
			}
		}
	}
	if !verified {
		// Preserve offline metadata edits as a draft until the user scans the actual source.
		snapIn.Client = nil
		plan.NeedsReview = true
		if upd.Reason == "" {
			if origReason := strings.TrimSpace(item.Reason); origReason != "" {
				upd.Reason = origReason
			} else {
				upd.Reason = "离线草稿尚未校验源文件，请刷新收件箱重新扫描后再执行整理"
			}
		}
	} else {
		// Scraping can take a while. Check the original identity again before publishing the new plan.
		if err := e.verifySnapshotSource(ctx, client, &prior, e.resolveReservedDirs(ctx, client, cfg), false); err != nil {
			return nil, err
		}
	}
	planRec, ok := e.buildReviewSnapshotRecord(ctx, 0, item.SourceKey, snapIn)
	if !ok || planRec == nil {
		return nil, ErrNoValidSnapshot
	}
	if err := e.db.UpdateReviewItemScrapeWithPlan(ctx, id, upd, planRec); err != nil {
		return nil, err
	}
	return e.db.GetReviewItem(ctx, id)
}

func (e *Engine) beginInteractiveSession(
	ctx context.Context,
	cfg config.AppConfig,
	dryRun bool,
	trigger string,
	total int,
) (context.Context, *db.RunRecord, func(pacer *storage.Pacer, status string, errMsg string), error) {
	runCtx, runCancel := context.WithCancel(ctx)
	var rec *db.RunRecord
	if !dryRun && e.db != nil {
		var err error
		rec, err = e.initRunState(cfg, false, trigger)
		if err != nil {
			runCancel()
			return nil, nil, nil, err
		}
		rec.EntriesTotal = total
	}
	e.stateMu.Lock()
	e.running = true
	e.phase = "organizing"
	e.activeTask = runTriggerTaskLabel(trigger, dryRun)
	e.cancellable = true
	e.detail = ""
	e.stepCurrent = 0
	e.stepTotal = 0
	if rec != nil {
		e.currentRunID = rec.ID
	} else {
		e.currentRunID = 0
	}
	e.processed = 0
	e.total = total
	e.opsUsed = 0
	e.maxOps = cfg.Engine.MaxOpsPerRun
	e.cancelCurrent = runCancel
	e.stateMu.Unlock()
	e.hub.PublishStatus(e.Status())

	finish := func(pacer *storage.Pacer, status string, errMsg string) {
		defer runCancel()
		if rec != nil {
			if pacer != nil {
				rec.OpsUsed = pacer.Ops()
			}
			rec.Status = status
			rec.ErrorMsg = errMsg
			e.finishRunState(rec, errMsg)
			return
		}
		e.stateMu.Lock()
		e.running = false
		e.phase = "idle"
		e.activeTask = ""
		e.cancellable = false
		e.detail = ""
		e.stepCurrent = 0
		e.stepTotal = 0
		e.currentRunID = 0
		e.cancelCurrent = nil
		e.stateMu.Unlock()
		e.hub.PublishStatus(e.Status())
	}
	return runCtx, rec, finish, nil
}

// ApproveReviewItem executes the confirmed plan for a single review item and writes history.
// When dryRun is true, storage writes are simulated and the item remains pending.
func (e *Engine) ApproveReviewItem(ctx context.Context, id int64, dryRun bool) (*db.HistoryItem, error) {
	return e.ApproveReviewItemVersion(ctx, id, dryRun, 0)
}

// ApproveReviewItemVersion binds a browser confirmation to its displayed revision.
func (e *Engine) ApproveReviewItemVersion(ctx context.Context, id int64, dryRun bool, planID int64) (*db.HistoryItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !e.runMu.TryLock() {
		return nil, e.busyError(ErrAlreadyRunning)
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

	runCtx, rec, finish, err := e.beginInteractiveSession(ctx, cfg, dryRun, "review_approve", 1)
	if err != nil {
		return nil, err
	}
	var runID int64
	if rec != nil {
		runID = rec.ID
	}
	startTime := time.Now()
	pacer := e.newTrackedPacer(runCtx, cfg, dryRun, runID)
	var reserved map[string]struct{}
	if !dryRun {
		reserved = e.resolveReservedDirs(runCtx, client, cfg)
	}

	e.updateStepProgress("organizing", fmt.Sprintf("正在批准待确认条目 #%d", id), 0, 1)
	e.logf("INFO", "workbench", runID, "开始批准待确认条目 #%d (dry_run=%v, plan_id=%d, backend=%s)", id, dryRun, planID, effectiveBackendName(cfg, client))

	hist, err := e.approveOneWithDeps(runCtx, id, dryRun, cfg, client, pacer, runID, reserved, planID)
	if err != nil {
		if isCancelError(runCtx, err) {
			e.logf("WARN", "workbench", runID, "批准待确认条目 #%d 已中止 (ops=%d, 耗时=%s): %v", id, pacer.Ops(), time.Since(startTime).Round(time.Millisecond), err)
			finish(pacer, "cancelled", "用户手动中止")
		} else {
			e.logf("ERROR", "workbench", runID, "批准待确认条目 #%d 失败 (ops=%d, 耗时=%s): %v", id, pacer.Ops(), time.Since(startTime).Round(time.Millisecond), err)
			if !dryRun && isStopRunError(err) {
				e.recordRiskBackoffOutcome(context.Background(), cfg, true)
			}
			finish(pacer, "failed", err.Error())
		}
		return nil, err
	}
	if rec != nil && hist != nil {
		recordIngestedRunStats(rec, hist.MediaType, len(hist.DeletedFiles))
	}
	e.updateRunProgress("organizing", 1, 1)
	if !dryRun {
		e.recordRiskBackoffOutcome(context.Background(), cfg, false)
	}
	e.logf("INFO", "workbench", runID, "批准待确认条目 #%d 完成: %s -> %s (ops=%d, 耗时=%s)", id, hist.OriginalName, hist.TargetDir, pacer.Ops(), time.Since(startTime).Round(time.Millisecond))
	finish(pacer, "completed", "")
	return hist, nil
}

// StartBatchAssignReviewAsync validates and launches an asynchronous background task
// that assigns a target category (and optional manual title) to multiple pending review items
// and regenerates executable preview plans.
func (e *Engine) StartBatchAssignReviewAsync(ids []int64, mediaType string, manualTitle string) (BgTaskSnapshot, error) {
	return e.startBatchReviewPlanAsync(ids, mediaType, manualTitle, false)
}

// StartBatchReplanReviewAsync recalculates organize plan snapshots for already-classified
// pending review items using the latest naming, series-clustering, and library-matching rules.
func (e *Engine) StartBatchReplanReviewAsync(ids []int64) (BgTaskSnapshot, error) {
	return e.startBatchReviewPlanAsync(ids, "", "", true)
}

func (e *Engine) startBatchReviewPlanAsync(ids []int64, mediaType string, manualTitle string, replan bool) (BgTaskSnapshot, error) {
	if e == nil || e.db == nil {
		return BgTaskSnapshot{}, errors.New("database is nil")
	}
	seen := make(map[int64]struct{}, len(ids))
	uniqueIDs := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		return BgTaskSnapshot{}, errors.New("ids 不能为空")
	}

	cfg, err := e.db.LoadConfig(e.effectiveCtx())
	if err != nil {
		return BgTaskSnapshot{}, err
	}

	var (
		fixedCat  config.CategoryConfig
		taskTitle string
		taskMeta  map[string]any
		catLabel  string
	)
	if replan {
		taskTitle = "按最新规则重算待确认计划"
		taskMeta = map[string]any{"mode": "replan"}
	} else {
		mediaType = strings.ToLower(strings.TrimSpace(mediaType))
		if mediaType == "" {
			return BgTaskSnapshot{}, errors.New("分类 type 不能为空")
		}
		cat, ok := cfg.CategoryByID(mediaType)
		if !ok {
			return BgTaskSnapshot{}, fmt.Errorf("未知分类: %s", mediaType)
		}
		if !cat.Enabled {
			return BgTaskSnapshot{}, fmt.Errorf("分类「%s」已禁用", firstNonEmpty(cat.Name, cat.ID))
		}
		fixedCat = cat
		catLabel = firstNonEmpty(strings.TrimSpace(cat.Name), cat.ID)
		taskTitle = fmt.Sprintf("批量设为「%s」并生成计划", catLabel)
		taskMeta = map[string]any{
			"type":          cat.ID,
			"category_name": catLabel,
		}
	}
	if e.IsEngineBusy() {
		return BgTaskSnapshot{}, e.busyError(ErrAlreadyRunning)
	}

	taskCtx, cancel := context.WithCancel(e.effectiveCtx())
	snap, started := e.bgTasks.Begin(
		BgKindReviewBatchAssign,
		taskTitle,
		len(uniqueIDs),
		0,
		true,
		cancel,
		taskMeta,
	)
	if !started {
		cancel()
		return BgTaskSnapshot{}, ErrAlreadyRunning
	}

	e.RunBgTracked(func(_ context.Context) {
		defer cancel()
		var (
			succeeded int
			failed    int
			skipped   int
			errs      []string
		)
		total := len(uniqueIDs)
		if replan {
			e.logf("INFO", "workbench", 0, "开始按最新规则重算待确认计划: 共 %d 项", total)
		} else {
			e.logf("INFO", "workbench", 0, "开始批量设置待确认分类为「%s」(%s): 共 %d 项", catLabel, fixedCat.ID, total)
		}

		var sharedMatcher *cleanTargetMatcher
		needSharedMatcher := replan || (strings.EqualFold(fixedCat.Pipeline, config.PipelineClean) && strings.TrimSpace(manualTitle) == "")
		if needSharedMatcher {
			var batchClient storage.Client
			if cfg.Configured() && e.storageFactory != nil {
				if c, cErr := e.storageFactory(cfg); cErr == nil && c != nil {
					batchClient = c
					defer closeIfCloser(batchClient)
				}
			}
			sharedMatcher = newCleanTargetMatcher(batchClient, cfg, e.loadTitleAliases(taskCtx))
			looseNames := make([]string, 0, len(uniqueIDs))
			for _, id := range uniqueIDs {
				if it, gErr := e.db.GetReviewItem(taskCtx, id); gErr == nil && it != nil && db.IsNonTerminalReviewStatus(it.Status) && !it.IsDir && cleaner.IsVideo(it.SourceName) {
					if replan {
						effType := firstNonEmpty(strings.TrimSpace(it.ManualType), strings.TrimSpace(it.DetectedType))
						if effType == "" || !strings.EqualFold(cfg.CategoryPipeline(effType), config.PipelineClean) {
							continue
						}
					}
					looseNames = append(looseNames, it.SourceName)
				}
			}
			sharedMatcher.Precluster(looseNames)
		}

		for idx, id := range uniqueIDs {
			if taskCtx.Err() != nil {
				break
			}
			item, getErr := e.db.GetReviewItem(taskCtx, id)
			if getErr != nil {
				if taskCtx.Err() != nil {
					break
				}
				if errors.Is(getErr, sql.ErrNoRows) {
					skipped++
				} else {
					failed++
					errs = append(errs, fmt.Sprintf("#%d: %v", id, getErr))
				}
				e.bgTasks.Update(BgKindReviewBatchAssign, func(s *BgTaskSnapshot) {
					s.Done = idx + 1
					s.Succeeded = succeeded
					s.Failed = failed
					s.Skipped = skipped
					s.Errors = append([]string(nil), errs...)
				})
				continue
			}
			if !db.IsNonTerminalReviewStatus(item.Status) {
				skipped++
				e.bgTasks.Update(BgKindReviewBatchAssign, func(s *BgTaskSnapshot) {
					s.Done = idx + 1
					s.Succeeded = succeeded
					s.Failed = failed
					s.Skipped = skipped
					s.Current = firstNonEmpty(item.SourceName, fmt.Sprintf("#%d", id))
					s.Message = fmt.Sprintf("跳过非待确认条目 (%d/%d)", idx+1, total)
				})
				continue
			}

			label := firstNonEmpty(item.SourceName, fmt.Sprintf("#%d", id))
			targetCatID := fixedCat.ID
			opts := ReviewRescrapeOptions{
				PlanID:      item.PlanID,
				MediaType:   targetCatID,
				ManualTitle: manualTitle,
			}
			if replan {
				effType := strings.ToLower(strings.TrimSpace(firstNonEmpty(item.ManualType, item.DetectedType)))
				if effType == "" {
					skipped++
					e.bgTasks.Update(BgKindReviewBatchAssign, func(s *BgTaskSnapshot) {
						s.Done = idx + 1
						s.Succeeded = succeeded
						s.Failed = failed
						s.Skipped = skipped
						s.Current = label
						s.Message = fmt.Sprintf("跳过未分类条目 (%d/%d): %s", idx+1, total, label)
					})
					continue
				}
				itemCat, ok := cfg.CategoryByID(effType)
				if !ok || !itemCat.Enabled {
					skipped++
					e.bgTasks.Update(BgKindReviewBatchAssign, func(s *BgTaskSnapshot) {
						s.Done = idx + 1
						s.Succeeded = succeeded
						s.Failed = failed
						s.Skipped = skipped
						s.Current = label
						s.Message = fmt.Sprintf("跳过不可用分类条目 (%d/%d): %s", idx+1, total, label)
					})
					continue
				}
				targetCatID = itemCat.ID
				opts.MediaType = targetCatID
				opts.ManualTitle = strings.TrimSpace(item.ManualTitle)
				opts.Number = strings.TrimSpace(item.ManualNumber)
			}

			e.bgTasks.Update(BgKindReviewBatchAssign, func(s *BgTaskSnapshot) {
				s.Done = idx
				s.Succeeded = succeeded
				s.Failed = failed
				s.Skipped = skipped
				s.Current = label
				if replan {
					s.Message = fmt.Sprintf("正在重算计划 (%d/%d): %s", idx+1, total, label)
				} else {
					s.Message = fmt.Sprintf("正在生成计划 (%d/%d): %s", idx+1, total, label)
				}
			})

			_, resErr := e.rescrapeReviewItemWithMatcher(taskCtx, id, opts, sharedMatcher)
			if resErr != nil {
				if taskCtx.Err() != nil {
					break
				}
				failed++
				errs = append(errs, fmt.Sprintf("#%d (%s): %v", id, label, resErr))
				if replan {
					e.logf("WARN", "workbench", 0, "重算计划 #%d (%s) 失败: %v", id, label, resErr)
				} else {
					e.logf("WARN", "workbench", 0, "批量设置分类 #%d (%s) 失败: %v", id, label, resErr)
				}
			} else {
				succeeded++
			}
			e.bgTasks.Update(BgKindReviewBatchAssign, func(s *BgTaskSnapshot) {
				s.Done = idx + 1
				s.Succeeded = succeeded
				s.Failed = failed
				s.Skipped = skipped
				s.Errors = append([]string(nil), errs...)
			})
		}

		e.InvalidateInboxCache()
		doneCount := succeeded + failed + skipped
		status := BgTaskDone
		msg := ""
		actionName := fmt.Sprintf("批量设为「%s」", catLabel)
		if replan {
			actionName = "按最新规则重算计划"
		}
		if taskCtx.Err() != nil {
			status = BgTaskCancelled
			msg = fmt.Sprintf("已停止：成功 %d，失败 %d，跳过 %d", succeeded, failed, skipped)
		} else if failed > 0 && succeeded == 0 {
			status = BgTaskFailed
			msg = fmt.Sprintf("%s失败：%d 项失败，%d 项跳过", actionName, failed, skipped)
		} else if failed > 0 {
			msg = fmt.Sprintf("部分完成：成功 %d，失败 %d，跳过 %d", succeeded, failed, skipped)
		} else if skipped > 0 {
			msg = fmt.Sprintf("%s完成：成功 %d，跳过 %d", actionName, succeeded, skipped)
		} else {
			msg = fmt.Sprintf("%s完成：共更新 %d 项", actionName, succeeded)
		}
		if replan {
			e.logf("INFO", "workbench", 0, "重算待确认计划结束: 成功=%d 失败=%d 跳过=%d (status=%s)", succeeded, failed, skipped, status)
		} else {
			e.logf("INFO", "workbench", 0, "批量设置分类结束 (%s): 成功=%d 失败=%d 跳过=%d (status=%s)", fixedCat.ID, succeeded, failed, skipped, status)
		}
		e.bgTasks.Finish(BgKindReviewBatchAssign, status, msg, errs, func(s *BgTaskSnapshot) {
			s.Done = doneCount
			s.Succeeded = succeeded
			s.Failed = failed
			s.Skipped = skipped
			s.Current = ""
		})
	})

	return snap, nil
}

// ApproveReviewBatch approves multiple review items sequentially using a shared Pacer and client.
func (e *Engine) ApproveReviewBatch(ctx context.Context, ids []int64, dryRun bool) (approved int, failed int, errs []string) {
	return e.ApproveReviewBatchVersions(ctx, ids, dryRun, nil)
}

func (e *Engine) ApproveReviewBatchVersions(ctx context.Context, ids []int64, dryRun bool, planIDs map[int64]int64) (approved int, failed int, errs []string) {
	if ctx == nil {
		ctx = context.Background()
	}
	errs = make([]string, 0)
	if len(ids) == 0 {
		return 0, 0, errs
	}
	if !e.runMu.TryLock() {
		return 0, len(ids), []string{e.busyError(ErrAlreadyRunning).Error()}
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

	runCtx, rec, finish, err := e.beginInteractiveSession(ctx, cfg, dryRun, "review_batch", len(ids))
	if err != nil {
		return 0, len(ids), []string{err.Error()}
	}
	var runID int64
	if rec != nil {
		runID = rec.ID
	}
	startTime := time.Now()
	pacer := e.newTrackedPacer(runCtx, cfg, dryRun, runID)
	var reserved map[string]struct{}
	if !dryRun {
		reserved = e.resolveReservedDirs(runCtx, client, cfg)
	}

	e.logf("INFO", "workbench", runID, "开始批量批准待确认条目: 共 %d 项 (dry_run=%v, backend=%s)", len(ids), dryRun, effectiveBackendName(cfg, client))

	hitRisk := false
	skipped := 0
	for idx, id := range ids {
		e.updateRunProgress("organizing", idx, len(ids))
		e.updateStepProgress("organizing", fmt.Sprintf("正在批准 (%d/%d): #%d", idx+1, len(ids), id), 0, 0)
		e.bgTasks.Update(BgKindReviewApprove, func(s *BgTaskSnapshot) {
			s.Total = len(ids)
			s.Done = idx
			s.Succeeded = approved
			s.Failed = failed
			s.Skipped = skipped
			s.Current = fmt.Sprintf("待确认条目 #%d", id)
			s.Message = fmt.Sprintf("正在处理 (%d/%d)", idx+1, len(ids))
		})
		if runCtx.Err() != nil {
			failed++
			errs = append(errs, fmt.Sprintf("#%d: 已取消", id))
			e.logf("WARN", "workbench", runID, "批量批准已中止 (%d/%d): #%d", idx+1, len(ids), id)
			continue
		}
		if planIDs != nil && planIDs[id] <= 0 {
			failed++
			errs = append(errs, fmt.Sprintf("#%d: %v", id, ErrNoValidSnapshot))
			e.logf("WARN", "workbench", runID, "批量批准跳过 #%d: %v", id, ErrNoValidSnapshot)
			continue
		}
		hist, err := e.approveOneWithDeps(runCtx, id, dryRun, cfg, client, pacer, runID, reserved, planIDs[id])
		if err != nil {
			if !dryRun && (errors.Is(err, ErrPlanAlreadyApplied) || errors.Is(err, ErrReviewAlreadyApproved)) {
				skipped++
				e.logf("INFO", "workbench", runID, "批量批准自动跳过已执行条目 #%d: %v", id, err)
				e.updateRunProgress("organizing", idx+1, len(ids))
				e.bgTasks.Update(BgKindReviewApprove, func(s *BgTaskSnapshot) {
					s.Done = idx + 1
					s.Succeeded = approved
					s.Failed = failed
					s.Skipped = skipped
				})
				continue
			}
			failed++
			errs = append(errs, fmt.Sprintf("#%d: %v", id, err))
			e.logf("ERROR", "workbench", runID, "批量批准条目 #%d 失败: %v", id, err)
			var stopErr *storage.StopRunError
			if errors.As(err, &stopErr) {
				if !isCancelError(runCtx, err) {
					hitRisk = true
				}
				// Halt further storage calls on fatal / rate-limit errors.
				remaining := len(ids) - approved - failed - skipped
				if remaining > 0 {
					failed += remaining
					if isCancelError(runCtx, err) {
						errs = append(errs, fmt.Sprintf("任务已取消，剩余 %d 项中止", remaining))
					} else {
						errs = append(errs, fmt.Sprintf("触发风控停机，剩余 %d 项中止", remaining))
					}
				}
				break
			}
			continue
		}
		approved++
		if rec != nil && hist != nil {
			recordIngestedRunStats(rec, hist.MediaType, len(hist.DeletedFiles))
		}
		e.updateRunProgress("organizing", idx+1, len(ids))
		e.bgTasks.Update(BgKindReviewApprove, func(s *BgTaskSnapshot) {
			s.Done = idx + 1
			s.Succeeded = approved
			s.Failed = failed
			s.Skipped = skipped
		})
	}

	if !dryRun {
		if hitRisk {
			e.recordRiskBackoffOutcome(context.Background(), cfg, true)
		} else if failed == 0 {
			e.recordRiskBackoffOutcome(context.Background(), cfg, false)
		}
	}
	status := "completed"
	errMsg := ""
	if runCtx.Err() != nil {
		status = "cancelled"
		errMsg = "用户手动中止"
	} else if failed > 0 && approved == 0 {
		status = "failed"
		if len(errs) > 0 {
			errMsg = errs[0]
		}
	}
	if skipped > 0 {
		e.logf("INFO", "workbench", runID, "批量批准结束: 成功=%d 跳过=%d 失败=%d 操作=%d 耗时=%s (status=%s)", approved, skipped, failed, pacer.Ops(), time.Since(startTime).Round(time.Millisecond), status)
	} else {
		e.logf("INFO", "workbench", runID, "批量批准结束: 成功=%d 失败=%d 操作=%d 耗时=%s (status=%s)", approved, failed, pacer.Ops(), time.Since(startTime).Round(time.Millisecond), status)
	}
	finish(pacer, status, errMsg)
	return approved, failed, errs
}

func (e *Engine) approveOneWithDeps(
	ctx context.Context,
	id int64,
	dryRun bool,
	cfg config.AppConfig,
	client storage.Client,
	pacer *storage.Pacer,
	runID int64,
	reserved map[string]struct{},
	expectedPlanID int64,
) (*db.HistoryItem, error) {
	item, err := e.db.GetReviewItem(ctx, id)
	if err != nil {
		return nil, err
	}
	if !dryRun && strings.EqualFold(item.Status, "approved") {
		return nil, ErrReviewAlreadyApproved
	}
	if strings.EqualFold(strings.TrimSpace(item.Status), "dismissed") {
		return nil, ErrReviewDismissed
	}

	if expectedPlanID != 0 && expectedPlanID != item.PlanID {
		return nil, ErrPlanStale
	}
	if item.PlanID <= 0 {
		return nil, ErrNoValidSnapshot
	}
	latest, err := e.db.GetOrganizePlan(ctx, item.PlanID)
	if err != nil {
		return nil, err
	}
	hist, err := e.approveSnapshot(ctx, latest, dryRun, cfg, client, pacer, runID, reserved)
	if err != nil {
		return nil, err
	}
	if !dryRun {
		if err := e.db.UpdateReviewItemStatus(ctx, item.ID, "approved"); err != nil {
			return nil, err
		}
	}
	e.logf("INFO", "workbench", runID, "%s #%d (%s -> %s)", hist.Message, item.ID, item.SourceName, firstNonEmpty(hist.TargetDir, latest.TargetDir))
	return hist, nil
}

func (e *Engine) approveSnapshot(ctx context.Context, latest *db.OrganizePlanRecord, dryRun bool, cfg config.AppConfig,
	client storage.Client, pacer *storage.Pacer, runID int64, reserved map[string]struct{},
) (*db.HistoryItem, error) {
	snap, err := e.validateOrganizePlanSnapshot(ctx, cfg, client, latest, reserved, dryRun)
	if err != nil {
		return nil, err
	}
	customMsg := "工作台手动批准入库"
	if dryRun {
		customMsg = "工作台预演确认"
	}
	hist, err := e.executeValidatedSnapshot(ctx, cfg, client, pacer, latest, snap, runID, dryRun, reserved, customMsg)
	if err != nil {
		if !dryRun {
			e.updateOrganizePlanSnapshotStatus(ctx, latest.ID, "failed")
		}
		return nil, err
	}
	if !dryRun {
		e.updateOrganizePlanSnapshotStatus(ctx, latest.ID, planStatusApplied)
		e.pruneInboxCache(cfg, snap.SourceID)
		if hist != nil && (hist.Action == "ingested" || hist.Action == "replaced") {
			e.scheduleEmbyPostIngest(cfg, []db.HistoryItem{*hist})
		}
	}
	return hist, nil
}

// DismissReviewItem marks a review item as dismissed without touching cloud files.
func (e *Engine) DismissReviewItem(ctx context.Context, id int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.db == nil {
		return errors.New("database is nil")
	}
	item, err := e.db.GetReviewItem(ctx, id)
	if err != nil {
		return err
	}
	if strings.EqualFold(strings.TrimSpace(item.Status), "approved") {
		return ErrReviewAlreadyApproved
	}
	if err := e.db.UpdateReviewItemStatus(ctx, id, "dismissed"); err != nil {
		return err
	}
	e.markOrganizePlansForSource(ctx, item.SourceKey, planStatusDismissed, -1)
	return nil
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

// TestSandbox evaluates input filenames or "folder/file" paths offline or against the scraper without touching storage.
func (e *Engine) TestSandbox(ctx context.Context, inputs []string, routeMode string, liveScrape bool) ([]SandboxResultItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	scraperEng, err := e.NewScraperEngine(cfg)
	if err != nil {
		return nil, formatScraperInitError(err)
	}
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
		tpdbClient = newTPDBClient(cfg)
	}

	// Pre-classify entries and compute deterministic target directories/filenames
	// for PipelineClean inputs grouped by top-level directory (sharing planCleanDirectoryTree with buildCleanPlan).
	classifications := make([]ClassificationResult, len(entries))
	cleanDirGroups := make(map[string][]int)
	cnTargetFileByIdx := make(map[int]string, len(entries))
	cnTargetSubDirByIdx := make(map[int]string, len(entries))
	cnRootCleanTitleByIdx := make(map[int]string, len(entries))
	cnOrigTitleByIdx := make(map[int]string, len(entries))
	cnTransTitleByIdx := make(map[int]string, len(entries))
	cnTransWarnByIdx := make(map[int]string, len(entries))

	splitTopAndRelDir := func(dirPart string) (topDir, relSubDir string) {
		norm := strings.Trim(strings.ReplaceAll(strings.TrimSpace(dirPart), `\`, "/"), "/")
		if norm == "" {
			return "", ""
		}
		if slash := strings.Index(norm, "/"); slash >= 0 {
			return strings.TrimSpace(norm[:slash]), cleanMoveSubDir(norm[slash+1:])
		}
		return norm, ""
	}

	sandboxMatcher := newCleanTargetMatcher(nil, cfg, aliases)
	sandboxLoose := make([]string, 0, len(entries))
	for _, ent := range entries {
		topDir, _ := splitTopAndRelDir(ent.dirPart)
		if topDir == "" && cleaner.IsVideo(ent.baseName) {
			sandboxLoose = append(sandboxLoose, ent.baseName)
		}
	}
	sandboxMatcher.Precluster(sandboxLoose)

	for i, ent := range entries {
		topDir, _ := splitTopAndRelDir(ent.dirPart)
		classifyName := ent.baseName
		if topDir != "" {
			classifyName = topDir
		} else if ent.dirPart != "" {
			classifyName = ent.dirPart
		}
		clf := ClassifyEntry(ctx, classifyName, []storage.Entry{{Name: ent.baseName}}, mode, "", cfg, nil, false)
		classifications[i] = clf
		if clf.Ambiguous || strings.TrimSpace(clf.CategoryID) == "" {
			continue
		}
		cat, ok := cfg.CategoryByID(clf.CategoryID)
		if !ok {
			cat = synthesizeFallbackCategory(clf.CategoryID, cfg)
		}
		pipeline := strings.ToLower(strings.TrimSpace(cat.Pipeline))
		isClean := pipeline == config.PipelineClean ||
			(pipeline == config.PipelineScrape && strings.EqualFold(cat.Scraper, config.ScraperTPDB) && len(cat.ScraperProviders) == 0 && !tpdbReady)
		if !isClean || filepathExtLower(ent.baseName) == "" {
			continue
		}
		if topDir != "" {
			cleanDirGroups[topDir] = append(cleanDirGroups[topDir], i)
		} else {
			cleanTitle := ""
			titleTranslated := false
			if liveScrape && shouldTranslateCleanCategory(cfg, cat) {
				if trTitle, origClean, didTr, trErr := translateCleanTitle(ctx, cfg, cat, ent.baseName, maxLen, aliases); trErr == nil && didTr && trTitle != "" {
					cleanTitle = trTitle
					titleTranslated = true
					cnOrigTitleByIdx[i] = origClean
					cnTransTitleByIdx[i] = trTitle
				} else if trErr != nil {
					cnTransWarnByIdx[i] = "标题翻译失败，已保留清洗原标题: " + trErr.Error()
				}
			}
			if cleanTitle == "" {
				cleanTitle = sanitizeCNTitle(cleanCNTitleWithAliases(ent.baseName, maxLen, cfg.Words, aliases, false, nil), maxLen)
			}
			if cleanTitle == "" {
				cleanTitle = "未命名视频"
			}
			if !titleTranslated {
				if matchedDir, matchedFile, ok := sandboxMatcher.ResolveCleanSingleFileTarget(ctx, "", ent.baseName, cleanTitle, maxLen); ok && matchedDir != "" && matchedFile != "" {
					cnRootCleanTitleByIdx[i] = matchedDir
					cnTargetFileByIdx[i] = matchedFile
					continue
				}
			}
			targets := planCleanVideoTargetNames(
				[]cleanVideoSpec{{name: ent.baseName, serial: ent.serial}},
				ent.baseName,
				false,
				cleanTitle,
				normalizeCompactFold(cleanTitle),
				"",
				titleTranslated,
				0,
				maxLen,
				cfg,
				aliases,
				false,
				nil,
			)
			cnRootCleanTitleByIdx[i] = cleanTitle
			if len(targets) == 1 {
				cnTargetFileByIdx[i] = targets[0]
			}
		}
	}

	for topDir, idxs := range cleanDirGroups {
		firstName := entries[idxs[0]].baseName
		titleSrc := cleaner.ChooseTitleSource(topDir, firstName)
		firstClf := classifications[idxs[0]]
		groupCat, ok := cfg.CategoryByID(firstClf.CategoryID)
		if !ok {
			groupCat = synthesizeFallbackCategory(firstClf.CategoryID, cfg)
		}
		folderTitle := ""
		titleTranslated := false
		groupOrigClean := ""
		groupTransTitle := ""
		groupTransWarn := ""
		if liveScrape && shouldTranslateCleanCategory(cfg, groupCat) {
			if trTitle, origClean, didTr, trErr := translateCleanTitle(ctx, cfg, groupCat, titleSrc, maxLen, aliases); trErr == nil && didTr && trTitle != "" {
				folderTitle = trTitle
				titleTranslated = true
				groupOrigClean = origClean
				groupTransTitle = trTitle
			} else if trErr != nil {
				groupTransWarn = "标题翻译失败，已保留清洗原标题: " + trErr.Error()
			}
		}
		if folderTitle == "" {
			folderTitle = sanitizeCNTitle(cleanCNTitleWithAliases(titleSrc, maxLen, cfg.Words, aliases, false, nil), maxLen)
		}
		if folderTitle == "" {
			folderTitle = "未命名视频"
		}

		treeInputs := make([]cleanTreeVideoInput, len(idxs))
		for pos, entryIdx := range idxs {
			_, relSub := splitTopAndRelDir(entries[entryIdx].dirPart)
			treeInputs[pos] = cleanTreeVideoInput{
				idx: entryIdx,
				entry: storage.Entry{
					ID:   fmt.Sprintf("sb-%d", entryIdx),
					Name: entries[entryIdx].baseName,
				},
				relDir: relSub,
			}
		}
		vidTargets, _ := planCleanDirectoryTree(treeInputs, nil, cleanTreePlanOptions{
			rootRawName:     topDir,
			rootIsDir:       true,
			rootCleanTitle:  folderTitle,
			preferRootTitle: titleTranslated,
			allowSubDirs:    true,
			maxLen:          maxLen,
			cfg:             cfg,
			aliases:         aliases,
		})
		for _, vt := range vidTargets {
			cnRootCleanTitleByIdx[vt.idx] = folderTitle
			cnTargetSubDirByIdx[vt.idx] = vt.subDir
			cnTargetFileByIdx[vt.idx] = vt.targetName
			if groupOrigClean != "" {
				cnOrigTitleByIdx[vt.idx] = groupOrigClean
			}
			if groupTransTitle != "" {
				cnTransTitleByIdx[vt.idx] = groupTransTitle
			}
			if groupTransWarn != "" {
				cnTransWarnByIdx[vt.idx] = groupTransWarn
			}
		}
	}

	results := make([]SandboxResultItem, 0, len(entries))
	for entIdx, ent := range entries {
		clf := classifications[entIdx]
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
			cleanTitle := cnRootCleanTitleByIdx[entIdx]
			if cleanTitle == "" {
				topDir, _ := splitTopAndRelDir(ent.dirPart)
				titleSrc := ent.baseName
				if topDir != "" {
					titleSrc = cleaner.ChooseTitleSource(topDir, ent.baseName)
				}
				cleanTitle = sanitizeCNTitle(cleanCNTitleWithAliases(titleSrc, maxLen, cfg.Words, aliases, false, nil), maxLen)
				if cleanTitle == "" {
					cleanTitle = "未命名视频"
				}
			}
			relDir := joinRelSubDir(cleanTitle, cnTargetSubDirByIdx[entIdx])
			targetDir := joinDisplayPath(libDir, relDir)
			targetFile := ""
			if ext != "" {
				targetFile = cnTargetFileByIdx[entIdx]
				if targetFile == "" {
					targetFile = "01" + ext
				}
			}
			resItem.CleanTitle = cleanTitle
			if orig := cnOrigTitleByIdx[entIdx]; orig != "" {
				resItem.OriginalTitle = orig
			}
			if trans := cnTransTitleByIdx[entIdx]; trans != "" {
				resItem.TranslatedTitle = trans
			}
			if warn := cnTransWarnByIdx[entIdx]; warn != "" {
				resItem.Warnings = append(resItem.Warnings, warn)
			}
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
			if strings.EqualFold(cat.Scraper, config.ScraperTPDB) && len(cat.ScraperProviders) == 0 {
				if !tpdbReady {
					runCleanSandbox("TPDB 未配置，已按清洗模式处理")
					break
				}
				var movie *metadata.Movie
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
					} else if scrapeRes != nil && scrapeRes.Conflict {
						resItem.ScrapeError = scrapeRes.ConflictReason
						resItem.Warnings = scrapeRes.Warnings
						resItem.Candidates = scrapeRes.Candidates
					} else if scrapeRes != nil {
						m := scrapeRes.Movie
						if cfg.Translator.Enabled {
							applyTranslatorToMovie(ctx, buildTranslatorFromConfig(cfg), &m)
						}
						movie = &m
						resItem.Movie = movie
						resItem.ScrapedTitle = m.Title
						resItem.OriginalTitle = m.OriginalTitle
						resItem.TranslatedTitle = m.TranslatedTitle
						resItem.Actors = m.Actors
						resItem.Provider = m.Provider
						resItem.MovieID = m.ID
						resItem.FieldTraces = m.FieldTraces
						resItem.Warnings = append([]string(nil), scrapeRes.Warnings...)
						resItem.Candidates = scrapeRes.Candidates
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

			// Multi-source scraper sandbox path
			parsed := ent.parsed
			if dirParsed := jav.ParseName(ent.dirPart); dirParsed.ResolutionTag != "" {
				parsed.ResolutionTag = jav.MergeResolutionTag(parsed.ResolutionTag, dirParsed.ResolutionTag)
			}
			parsed.CustomSuffixes = jav.MatchCustomSuffixes(cfg.Jav.CustomSuffixTokens, ent.raw, ent.baseName, ent.dirPart)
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
			resItem.ResolutionTag = parsed.ResolutionTag
			resItem.CustomSuffixes = parsed.CustomSuffixes
			resItem.Confidence = parsed.Confidence

			var movie *metadata.Movie
			if liveScrape {
				if !cfg.Scraper.Enabled {
					resItem.ScrapeError = "刮削引擎已禁用"
				} else if parsed.Number == "" && !strings.EqualFold(cat.Scraper, config.ScraperStashDB) {
					resItem.ScrapeError = "未识别到可用番号，跳过刮削"
				} else {
					scOpts := scraper.ScrapeOptions{
						Providers: cat.ScraperProviders,
						Force:     len(cat.ScraperProviders) > 0 || strings.EqualFold(cat.Scraper, config.ScraperStashDB),
					}
					if strings.EqualFold(cat.Scraper, config.ScraperStashDB) && len(scOpts.Providers) == 0 {
						scOpts.Providers = []string{"STASHDB"}
					}
					var (
						scrapeRes *metadata.ScrapeResult
						scrapeErr error
					)
					if parsed.Number != "" {
						scrapeRes, scrapeErr = scraperEng.ScrapeByNumber(ctx, parsed.Number, &scOpts)
					} else {
						scrapeRes, scrapeErr = scraperEng.ScrapeFilename(ctx, ent.baseName, &scOpts)
					}
					if scrapeRes != nil {
						resItem.ProviderTraces = scrapeRes.Traces
						resItem.Candidates = scrapeRes.Candidates
						resItem.Warnings = append([]string(nil), scrapeRes.Warnings...)
					}
					if scrapeErr != nil {
						resItem.ScrapeError = scrapeErr.Error()
					} else if scrapeRes != nil {
						m := scrapeRes.Movie
						movie = &m
						resItem.Movie = movie
						resItem.ScrapedTitle = m.Title
						resItem.OriginalTitle = m.OriginalTitle
						resItem.TranslatedTitle = m.TranslatedTitle
						resItem.Actors = m.Actors
						resItem.Provider = m.Provider
						resItem.MovieID = m.ID
						resItem.FieldTraces = m.FieldTraces
						if len(m.Warnings) > 0 {
							resItem.Warnings = metadata.UniqueStrings(append(resItem.Warnings, m.Warnings...))
						}
						if scrapeRes.Conflict {
							resItem.Message = firstNonEmpty(scrapeRes.ConflictReason, "多源刮削存在冲突，请核对")
						}
					}
				}
			}

			if isUnidentifiedNumberScrape(cat, parsed.Number, movie) {
				if resItem.ScrapeError == "" {
					resItem.ScrapeError = "未识别出日区番号"
				}
				if resItem.Message == "" {
					resItem.Message = "未识别出日区番号，请补充番号或切换至清洗分类（如日区素人）"
				}
				break
			}

			meta := buildJavMeta(parsed.Number, suffix, movie)
			meta.Resolution = parsed.ResolutionTag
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
	var (
		activePollSec int
		deadline      time.Time
	)
	for {
		cfg, err := e.db.LoadConfig(ctx)
		if err != nil || !cfg.Engine.SchedulerEnabled || !cfg.Configured() {
			activePollSec = 0
			deadline = time.Time{}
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
		now := e.nowFn()
		if deadline.IsZero() || pollSec != activePollSec {
			maxJitterSec := pollSec / 10
			if maxJitterSec > 60 {
				maxJitterSec = 60
			}
			var jitter time.Duration
			if maxJitterSec > 0 {
				jitter = time.Duration(rand.IntN(maxJitterSec+1)) * time.Second
			}
			waitDur := time.Duration(pollSec)*time.Second + jitter
			activePollSec = pollSec
			deadline = now.Add(waitDur)
			nextAt := deadline.Unix()
			e.setNextRunAt(&nextAt)
		}

		rem := deadline.Sub(now)
		if rem <= 0 {
			activePollSec = 0
			deadline = time.Time{}
			e.setNextRunAt(nil)
			_, _ = e.RunOnce(ctx, nil, "scheduler")
			continue
		}

		timer := time.NewTimer(rem)
		select {
		case <-ctx.Done():
			timer.Stop()
			e.setNextRunAt(nil)
			return
		case <-e.schedWake:
			timer.Stop()
			continue
		case <-timer.C:
			activePollSec = 0
			deadline = time.Time{}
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
	if files == nil {
		files = []storage.Entry{}
	}
	if plan == nil {
		plan = &resourcePlan{}
	}
	filesJSON, _ := json.Marshal(files)
	deleted := "[]"
	if isDestructiveOrganizeMode(plan.OrganizeMode) {
		deleted = marshalEntryNames(plan.Junk)
	}
	return &db.ReviewItem{
		SourceKey:          fmt.Sprintf("%s:%s:%s", backend, routeHint, entry.ID),
		SourceDir:          sourceDir,
		SourceID:           entry.ID,
		SourceName:         entry.Name,
		IsDir:              entry.IsDir,
		RouteHint:          routeHint,
		FilesJSON:          string(filesJSON),
		DetectedType:       plan.MediaType,
		DetectedNumber:     plan.Number,
		JavSuffix:          plan.Suffix,
		Reason:             reason,
		Status:             "pending",
		ScrapedJSON:        marshalScrapedPayload(plan.Movie, plan.Candidates),
		PreviewTargetDir:   plan.TargetDir,
		PreviewFilesJSON:   marshalMoveTargets(plan.Moves),
		DeletedFilesJSON:   deleted,
		ProtectedFilesJSON: marshalEntriesJSON(plan.ProtectedFiles),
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
	var deleted []string
	if isDestructiveOrganizeMode(plan.OrganizeMode) {
		deleted = extractEntryNames(plan.Junk)
	}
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
		DeletedFiles: deleted,
		AiUsed:       plan.AiUsed,
		FileSize:     plan.FileSize,
		QualityTier:  plan.Quality.Tier,
		QualityJSON:  cleaner.MarshalQualityJSON(plan.Quality),
		Fingerprint:  computePlanFingerprint(originalName, plan),
	}
	if strings.EqualFold(strings.TrimSpace(plan.OrganizeMode), config.OrganizeModeInplace) {
		switch {
		case strings.TrimSpace(plan.InplaceDir) != "":
			item.TargetDir = plan.InplaceDir
		case plan.InplaceSourceIsDir:
			item.TargetDir = sourcePath
		case strings.TrimSpace(sourcePath) != "":
			item.TargetDir = pathDirDisplay(sourcePath)
		}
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
		out[i] = m.TargetRelPath()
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

func marshalEntriesJSON(entries []storage.Entry) string {
	if entries == nil {
		entries = []storage.Entry{}
	}
	b, err := json.Marshal(entries)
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

func (e *Engine) loadDismissedUpdatedAtMap(ctx context.Context) map[string]int64 {
	items, err := e.db.ListReviewItems(ctx, "dismissed")
	if err != nil || len(items) == 0 {
		return nil
	}
	keys := make(map[string]int64, len(items)*2)
	putMax := func(k string, ts int64) {
		if prev, exists := keys[k]; !exists || ts > prev {
			keys[k] = ts
		}
	}
	for _, it := range items {
		putMax(it.SourceKey, it.UpdatedAt)
		parts := strings.SplitN(strings.TrimSpace(it.SourceKey), ":", 3)
		if len(parts) == 3 {
			backend := strings.ToLower(strings.TrimSpace(parts[0]))
			rawID := strings.TrimSpace(it.SourceID)
			if rawID == "" {
				rawID = parts[2]
			}
			if normID := normalizeSourceID(backend, rawID); backend != "" && normID != "" {
				putMax(backend+"::"+normID, it.UpdatedAt)
			}
		}
	}
	return keys
}

func isDismissedMatchAt(dismissedMap map[string]int64, sourceKey, backend, normID string, entryMtime int64) bool {
	if len(dismissedMap) == 0 {
		return false
	}
	updatedAt, ok := dismissedMap[sourceKey]
	if !ok {
		b := strings.ToLower(strings.TrimSpace(backend))
		if b != "" && normID != "" {
			updatedAt, ok = dismissedMap[b+"::"+normID]
		}
	}
	if !ok {
		return false
	}
	if isPathBasedBackend(backend) && entryMtime > 0 && updatedAt > 0 && entryMtime > updatedAt {
		return false
	}
	return true
}

func (e *Engine) isReviewDismissed(ctx context.Context, sourceKey string) bool {
	m := e.loadDismissedUpdatedAtMap(ctx)
	_, ok := m[sourceKey]
	return ok
}

func (e *Engine) isReviewDismissedEntry(ctx context.Context, sourceKey, backend, normID string) bool {
	return isDismissedMatchAt(e.loadDismissedUpdatedAtMap(ctx), sourceKey, backend, normID, 0)
}

func closeIfCloser(v any) {
	if c, ok := v.(io.Closer); ok && c != nil {
		_ = c.Close()
	}
}

type splitWorkUnit struct {
	entry          storage.Entry
	files          []storage.Entry
	fileRelDirs    map[string]string
	sourceParentID string
}

type rootWorkGroup struct {
	primary  storage.Entry
	videos   []storage.Entry
	allFiles []storage.Entry
	maxMtime int64
}

func splitFirstRelSegment(rel string) (string, string) {
	norm := cleanMoveSubDir(rel)
	if norm == "" {
		return "", ""
	}
	if idx := strings.IndexByte(norm, '/'); idx >= 0 {
		return strings.TrimSpace(norm[:idx]), cleanMoveSubDir(norm[idx+1:])
	}
	return norm, ""
}

func groupFilesIntoWorkEntries(files []storage.Entry, minBytes int64) []rootWorkGroup {
	pathToEntry := make(map[string]storage.Entry, len(files))
	var paths []string
	for _, f := range files {
		if f.IsDir {
			continue
		}
		isQualVid := cleaner.IsVideo(f.Name) && f.Size >= minBytes
		isSub := jav.ParseSubtitle(f.Name).IsSub
		if !isQualVid && !isSub {
			continue
		}
		p := f.ID + "/" + f.Name
		paths = append(paths, p)
		pathToEntry[p] = f
	}
	if len(paths) == 0 {
		return nil
	}
	groups := jav.GroupFilesByWork(paths)
	out := make([]rootWorkGroup, 0, len(groups))
	for _, g := range groups {
		if len(g.Videos) == 0 {
			continue
		}
		var rg rootWorkGroup
		for i, vf := range g.Videos {
			if ent, ok := pathToEntry[vf.Path]; ok {
				rg.videos = append(rg.videos, ent)
				rg.allFiles = append(rg.allFiles, ent)
				if i == 0 {
					rg.primary = ent
				}
				if ent.Mtime > rg.maxMtime {
					rg.maxMtime = ent.Mtime
				}
			}
		}
		for _, sf := range g.Subtitles {
			if ent, ok := pathToEntry[sf.Path]; ok {
				rg.allFiles = append(rg.allFiles, ent)
				if ent.Mtime > rg.maxMtime {
					rg.maxMtime = ent.Mtime
				}
			}
		}
		if len(rg.videos) > 0 && rg.primary.ID != "" {
			out = append(out, rg)
		}
	}
	return out
}

func trySplitMixedSubDirs(
	ctx context.Context,
	client storage.Client,
	item inboxWorkItem,
	files []storage.Entry,
	fileParents map[string]string,
	fileRelDirs map[string]string,
	minBytes int64,
	cfg config.AppConfig,
) ([]splitWorkUnit, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	type subDirBucket struct {
		name       string
		files      []storage.Entry
		qualVideos []storage.Entry
		relDirs    map[string]string
		maxMtime   int64
	}
	subMap := make(map[string]*subDirBucket)
	var (
		rootFiles      []storage.Entry
		rootQualVideos []storage.Entry
	)
	for _, f := range files {
		if f.IsDir {
			continue
		}
		firstSeg, restRel := splitFirstRelSegment(fileRelDirs[f.ID])
		isQualVid := cleaner.IsVideo(f.Name) && f.Size >= minBytes
		if firstSeg == "" {
			rootFiles = append(rootFiles, f)
			if isQualVid {
				rootQualVideos = append(rootQualVideos, f)
			}
			continue
		}
		b, ok := subMap[firstSeg]
		if !ok {
			b = &subDirBucket{name: firstSeg}
			subMap[firstSeg] = b
		}
		b.files = append(b.files, f)
		if f.Mtime > b.maxMtime {
			b.maxMtime = f.Mtime
		}
		if isQualVid {
			b.qualVideos = append(b.qualVideos, f)
		}
		if restRel != "" {
			if b.relDirs == nil {
				b.relDirs = make(map[string]string)
			}
			b.relDirs[f.ID] = restRel
		}
	}

	videoSubDirs := make([]*subDirBucket, 0, len(subMap))
	for _, b := range subMap {
		if len(b.qualVideos) > 0 {
			videoSubDirs = append(videoSubDirs, b)
		}
	}
	if len(videoSubDirs) == 0 {
		return nil, false
	}
	sort.Slice(videoSubDirs, func(i, j int) bool {
		if cmp := naturalCompareStrings(videoSubDirs[i].name, videoSubDirs[j].name); cmp != 0 {
			return cmp < 0
		}
		return videoSubDirs[i].name < videoSubDirs[j].name
	})

	distinctCats := make(map[string]struct{})
	hasScrapeSubDir := false
	for _, sub := range videoSubDirs {
		sort.SliceStable(sub.qualVideos, func(i, j int) bool {
			if sub.qualVideos[i].Size != sub.qualVideos[j].Size {
				return sub.qualVideos[i].Size > sub.qualVideos[j].Size
			}
			return sub.qualVideos[i].Name < sub.qualVideos[j].Name
		})
		clf := ClassifyEntryWithRelDirs(ctx, sub.name, sub.qualVideos, sub.relDirs, "mixed", "", cfg, nil, false)
		if catID := strings.ToLower(strings.TrimSpace(clf.CategoryID)); catID != "" {
			distinctCats[catID] = struct{}{}
			cat, ok := cfg.CategoryByID(catID)
			if !ok {
				cat = synthesizeFallbackCategory(catID, cfg)
			}
			if strings.EqualFold(strings.TrimSpace(cat.Pipeline), config.PipelineScrape) {
				hasScrapeSubDir = true
			}
		}
	}

	var rootGroups []rootWorkGroup
	if len(rootQualVideos) > 0 {
		rootGroups = groupFilesIntoWorkEntries(rootFiles, minBytes)
		for _, rg := range rootGroups {
			clf := ClassifyEntryWithRelDirs(ctx, "", rg.videos, nil, "mixed", "", cfg, nil, false)
			if catID := strings.ToLower(strings.TrimSpace(clf.CategoryID)); catID != "" {
				distinctCats[catID] = struct{}{}
			}
		}
	}

	isGenericRoot := cleaner.IsGenericDirName(item.entry.Name)
	if len(distinctCats) <= 1 && !hasScrapeSubDir && !isGenericRoot {
		return nil, false
	}

	shouldSplitBySubDir := len(distinctCats) >= 2 ||
		(len(videoSubDirs) >= 2 && hasScrapeSubDir) ||
		(len(videoSubDirs) >= 2 && len(rootQualVideos) == 0 && isGenericRoot)
	if !shouldSplitBySubDir {
		return nil, false
	}

	var childDirsByName map[string]storage.Entry
	if client != nil {
		if children, err := client.ListDir(ctx, item.entry.ID); err == nil {
			childDirsByName = make(map[string]storage.Entry, len(children))
			for _, ch := range children {
				if !ch.IsDir {
					continue
				}
				childDirsByName[ch.Name] = ch
				normName := strings.Trim(strings.ReplaceAll(strings.TrimSpace(ch.Name), `\`, "/"), "/")
				if normName != "" {
					if _, exists := childDirsByName[normName]; !exists {
						childDirsByName[normName] = ch
					}
				}
			}
		}
	}

	units := make([]splitWorkUnit, 0, len(videoSubDirs)+len(rootGroups))
	for _, sub := range videoSubDirs {
		var childDir storage.Entry
		found := false
		if childDirsByName != nil {
			if ch, ok := childDirsByName[sub.name]; ok && strings.TrimSpace(ch.ID) != "" {
				childDir = ch
				found = true
			}
		}
		if !found && fileParents != nil {
			for _, f := range sub.files {
				if sub.relDirs != nil && sub.relDirs[f.ID] != "" {
					continue
				}
				if pid := strings.TrimSpace(fileParents[f.ID]); pid != "" && pid != item.entry.ID {
					childDir = storage.Entry{
						ID:    pid,
						Name:  sub.name,
						IsDir: true,
					}
					found = true
					break
				}
			}
		}
		if !found && strings.HasPrefix(strings.TrimSpace(item.entry.ID), "/") {
			childDir = storage.Entry{
				ID:    joinBackendChildPath(strings.TrimSpace(item.entry.ID), sub.name),
				Name:  sub.name,
				IsDir: true,
			}
			found = true
		}
		if !found || strings.TrimSpace(childDir.ID) == "" {
			return nil, false
		}
		mtime := childDir.Mtime
		if sub.maxMtime > mtime {
			mtime = sub.maxMtime
		}
		units = append(units, splitWorkUnit{
			entry: storage.Entry{
				ID:    childDir.ID,
				Name:  firstNonEmpty(childDir.Name, sub.name),
				IsDir: true,
				Mtime: mtime,
			},
			files:          sub.files,
			fileRelDirs:    sub.relDirs,
			sourceParentID: item.entry.ID,
		})
	}

	for _, rg := range rootGroups {
		if len(rg.allFiles) == 0 || rg.primary.ID == "" {
			continue
		}
		units = append(units, splitWorkUnit{
			entry: storage.Entry{
				ID:    rg.primary.ID,
				Name:  rg.primary.Name,
				IsDir: false,
				Size:  rg.primary.Size,
				Mtime: rg.maxMtime,
			},
			files:          rg.allFiles,
			fileRelDirs:    nil,
			sourceParentID: item.entry.ID,
		})
	}

	if len(units) < 2 {
		return nil, false
	}
	return units, true
}

func splitWorkUnitsIfMultiWork(
	ctx context.Context,
	client storage.Client,
	item inboxWorkItem,
	files []storage.Entry,
	fileParents map[string]string,
	fileRelDirs map[string]string,
	cfg config.AppConfig,
) ([]splitWorkUnit, bool) {
	defaultUnit := []splitWorkUnit{{
		entry:          item.entry,
		files:          files,
		fileRelDirs:    fileRelDirs,
		sourceParentID: item.inboxID,
	}}
	if item.article != nil || !item.entry.IsDir {
		return defaultUnit, false
	}
	minBytes := int64(cfg.Engine.MinVideoMB) * 1024 * 1024
	if minBytes < 0 {
		minBytes = 0
	}
	normRoute := strings.ToLower(strings.TrimSpace(item.routeHint))
	if (normRoute == "" || normRoute == "mixed") && len(fileRelDirs) > 0 {
		if subUnits, ok := trySplitMixedSubDirs(ctx, client, item, files, fileParents, fileRelDirs, minBytes, cfg); ok {
			return subUnits, true
		}
	}
	if item.routeHint != "" && item.routeHint != "mixed" {
		if cat, ok := cfg.CategoryByID(item.routeHint); ok {
			if strings.EqualFold(cat.Pipeline, config.PipelineArchive) {
				return defaultUnit, false
			}
			if !cleaner.IsGenericDirName(item.entry.Name) && strings.EqualFold(cat.Pipeline, config.PipelineClean) {
				return defaultUnit, false
			}
		}
	}
	if !cleaner.IsGenericDirName(item.entry.Name) {
		serialCount := 0
		qualCount := 0
		hasJAVCompanion := false
		for _, f := range files {
			if !f.IsDir && cleaner.IsVideo(f.Name) && f.Size >= minBytes {
				qualCount++
				if cleaner.ParseSerialVideoWithOptions(f.Name, cfg.Words, cfg.Words.NormalizeSimplified).IsSerial {
					serialCount++
				} else if jav.ParseName(f.Name).IsJAV {
					hasJAVCompanion = true
				}
			}
		}
		if qualCount >= 2 && serialCount >= 2 && !hasJAVCompanion {
			return defaultUnit, false
		}
	}
	// GroupFilesByWork uses path.Base, so use unique relative path prefix <id>/<name>.
	pathToEntry := make(map[string]storage.Entry, len(files))
	var paths []string
	for _, f := range files {
		if f.IsDir {
			continue
		}
		isQualVid := cleaner.IsVideo(f.Name) && f.Size >= minBytes
		isSub := jav.ParseSubtitle(f.Name).IsSub
		if !isQualVid && !isSub {
			continue
		}
		p := f.ID + "/" + f.Name
		paths = append(paths, p)
		pathToEntry[p] = f
	}
	if len(paths) < 2 {
		return defaultUnit, false
	}
	groups := jav.GroupFilesByWork(paths)
	javCount := 0
	vidGroups := 0
	for _, g := range groups {
		if len(g.Videos) > 0 {
			vidGroups++
			if g.IsJAV {
				javCount++
			}
		}
	}
	if vidGroups < 2 || (javCount == 1 && isJavScrapeCategory(cfg, item.routeHint)) || (!cleaner.IsGenericDirName(item.entry.Name) && javCount == 0) {
		return defaultUnit, false
	}

	units := make([]splitWorkUnit, 0, vidGroups)
	for _, g := range groups {
		if len(g.Videos) == 0 {
			continue
		}
		var uFiles []storage.Entry
		var primary storage.Entry
		var maxMtime int64
		for i, vf := range g.Videos {
			if ent, ok := pathToEntry[vf.Path]; ok {
				uFiles = append(uFiles, ent)
				if i == 0 {
					primary = ent
				}
				if ent.Mtime > maxMtime {
					maxMtime = ent.Mtime
				}
			}
		}
		for _, sf := range g.Subtitles {
			if ent, ok := pathToEntry[sf.Path]; ok {
				uFiles = append(uFiles, ent)
			}
		}
		if len(uFiles) == 0 || primary.ID == "" {
			continue
		}
		unitParentID := ""
		if fileParents != nil {
			unitParentID = strings.TrimSpace(fileParents[primary.ID])
		}
		if unitParentID == "" && strings.HasPrefix(strings.TrimSpace(primary.ID), "/") {
			unitParentID = path.Dir(strings.TrimSpace(primary.ID))
		}
		if unitParentID == "" {
			unitParentID = item.entry.ID
		}
		units = append(units, splitWorkUnit{
			entry: storage.Entry{
				ID:    primary.ID,
				Name:  primary.Name,
				IsDir: false,
				Size:  primary.Size,
				Mtime: maxMtime,
			},
			files:          uFiles,
			sourceParentID: unitParentID,
		})
	}
	if len(units) < 2 {
		return defaultUnit, false
	}
	return units, true
}

// Only known leftovers may remain after the split. Videos and subtitles must
// have moved, and protected files can stay but must never become cleanup targets.
type splitSourceCleanup struct {
	deletable map[storage.Entry]bool
	hashes    map[string]string
}

func applyPreservedManualReviewOptions(cfg config.AppConfig, existingRev *db.ReviewItem, planOpts *planOptions) (preservedManualNum, preservedManualTitle, preservedManualType, manualConflictReason string) {
	if existingRev == nil || planOpts == nil {
		return "", "", "", ""
	}
	preservedManualNum = strings.TrimSpace(existingRev.ManualNumber)
	preservedManualTitle = strings.TrimSpace(existingRev.ManualTitle)
	preservedManualType = strings.ToLower(strings.TrimSpace(existingRev.ManualType))
	preservedTargetDir, preservedTargetDirMode := normalizeManualTargetDir(existingRev.ManualTargetDir, existingRev.ManualTargetDirMode)
	if strings.TrimSpace(planOpts.OverrideTargetDir) == "" && preservedTargetDir != "" {
		planOpts.OverrideTargetDir = preservedTargetDir
		planOpts.OverrideTargetDirMode = preservedTargetDirMode
	}
	hasTargetDir := strings.TrimSpace(planOpts.OverrideTargetDir) != "" || preservedTargetDir != ""
	existingMovie, existingCands := unmarshalScrapedPayload(existingRev.ScrapedJSON)
	if preservedManualType != "" {
		cat, catOK := cfg.CategoryByID(preservedManualType)
		if !catOK || !cat.Enabled {
			manualConflictReason = fmt.Sprintf("手动指定分类 %q 不可用，请重新核对", preservedManualType)
		} else if !hasTargetDir && strings.TrimSpace(categoryLibraryDirFallback(cfg, cat)) == "" && !strings.EqualFold(strings.TrimSpace(cat.OrganizeMode), config.OrganizeModeInplace) {
			manualConflictReason = fmt.Sprintf("手动指定分类 %q 缺少目标库目录，请重新核对", cat.Name)
		} else {
			planOpts.OverrideType = cat.ID
		}
	}
	if preservedManualNum != "" {
		planOpts.OverrideNumber = preservedManualNum
		if existingMovie != nil && !metadata.SameNumber(existingMovie.Number, preservedManualNum) {
			existingMovie = nil
			existingCands = nil
		}
	}
	if preservedManualTitle != "" {
		planOpts.OverrideTitle = preservedManualTitle
	}
	if preservedManualNum != "" || preservedManualTitle != "" || preservedManualType != "" || preservedTargetDir != "" {
		if existingMovie != nil {
			planOpts.ExistingMovie = existingMovie
			planOpts.LockedFields = existingMovie.LockedFields
		}
		if len(existingCands) > 0 {
			planOpts.ExistingCands = existingCands
		}
	}
	return preservedManualNum, preservedManualTitle, preservedManualType, manualConflictReason
}

func prepareSplitSourceCleanup(ctx context.Context, client storage.Client, cfg config.AppConfig, files []storage.Entry, initialHashes map[string]string, cleanBelowMinSize bool) splitSourceCleanup {
	minBytes := int64(max(0, cfg.Engine.MinVideoMB)) * 1024 * 1024
	deletable := make(map[storage.Entry]bool)
	var junk []storage.Entry
	for _, f := range files {
		if f.IsDir || (cleaner.IsVideo(f.Name) && f.Size >= minBytes) || jav.ParseSubtitle(f.Name).IsSub || subtitle.ParseSubtitleFile(f.Name).IsSubtitle {
			continue
		}
		if cleanBelowMinSize && minBytes > 0 && f.Size < minBytes && filepathExtLower(f.Name) != ".strm" {
			deletable[f] = true
		} else {
			deletable[f] = !isProtectedNoVideoEntry(f, cfg.Engine.ProtectUnknownFiles, minBytes)
		}
		if deletable[f] {
			junk = append(junk, f)
		}
	}
	c := prepareSourceCleanup(ctx, client, junk)
	c.requireHashes(initialHashes)
	return splitSourceCleanup{deletable: deletable, hashes: c.hashes}
}

func (c *splitSourceCleanup) addDeletable(ctx context.Context, client storage.Client, entries []storage.Entry, initialHashes map[string]string) {
	if c == nil || len(entries) == 0 {
		return
	}
	if c.deletable == nil {
		c.deletable = make(map[storage.Entry]bool, len(entries))
	}
	var added []storage.Entry
	for _, f := range entries {
		if f.IsDir || f.ID == "" {
			continue
		}
		if !c.deletable[f] {
			c.deletable[f] = true
			added = append(added, f)
		}
	}
	if len(added) == 0 {
		return
	}
	extra := prepareSourceCleanup(ctx, client, added)
	extra.requireHashes(initialHashes)
	if extra.hashes != nil {
		if c.hashes == nil {
			c.hashes = make(map[string]string, len(extra.hashes))
		}
		for k, v := range extra.hashes {
			c.hashes[k] = v
		}
	}
}

func (c splitSourceCleanup) execute(
	ctx context.Context,
	client storage.Client,
	pacer *storage.Pacer,
	dirEntry storage.Entry,
	reserved map[string]struct{},
	isPathBased bool,
) (int, error) {
	if !dirEntry.IsDir || isReservedDirEntry(dirEntry.ID, true, reserved, isPathBased) {
		return 0, nil
	}
	children, err := client.ListDir(ctx, dirEntry.ID)
	if err != nil {
		if isNotFoundError(err) {
			return 0, nil
		}
		return 0, err
	}
	// The final listing can narrow the original plan, never expand it.
	cleanup := sourceCleanup{hashes: c.hashes}
	for _, ch := range children {
		deletable, known := c.deletable[ch]
		if !known {
			return 0, nil
		}
		if deletable {
			cleanup.files = append(cleanup.files, ch)
		}
	}
	if err := cleanup.execute(ctx, client, pacer, dirEntry.ID, reserved, true, "清理已拆分目录残留垃圾文件: "); err != nil {
		return 0, err
	}
	return len(cleanup.files), nil
}

// resolveRescrapeLockedFields distinguishes omitted LockedFields (nil -> inherit existing)
// from an explicitly supplied slice (including empty []string{} -> unlock all fields).
// When optsLocked is non-nil, existing.LockedFields is updated in place so downstream
// merger / lock-preservation helpers never re-lock fields that were explicitly unlocked.
func resolveRescrapeLockedFields(optsLocked []string, existing *metadata.Movie) []string {
	if optsLocked != nil {
		cleaned := metadata.UniqueStrings(optsLocked)
		if len(cleaned) == 0 {
			if existing != nil {
				existing.LockedFields = nil
			}
			return nil
		}
		if existing != nil {
			existing.LockedFields = cleaned
		}
		return cleaned
	}
	if existing != nil && len(existing.LockedFields) > 0 {
		return metadata.UniqueStrings(existing.LockedFields)
	}
	return nil
}

func syncMovieFieldTraceLocks(movie *metadata.Movie, lockedFields []string) {
	if movie == nil || len(movie.FieldTraces) == 0 {
		return
	}
	lockedSet := metadata.NormalizeLockedFields(lockedFields)
	traces := make([]metadata.FieldTrace, len(movie.FieldTraces))
	copy(traces, movie.FieldTraces)
	for i := range traces {
		if len(lockedSet) == 0 {
			traces[i].Locked = false
			continue
		}
		canon := metadata.NormalizeLockedField(traces[i].Field)
		traces[i].Locked = lockedSet[canon] || lockedSet[traces[i].Field]
	}
	movie.FieldTraces = traces
}

func preserveLockedMovieFields(existing, incoming *metadata.Movie, locked []string) {
	if existing == nil || incoming == nil {
		return
	}
	combined := append([]string(nil), locked...)
	combined = append(combined, existing.LockedFields...)
	if len(combined) == 0 {
		return
	}
	set := metadata.NormalizeLockedFields(combined)
	if len(set) == 0 {
		return
	}
	if set["title"] {
		if existing.Title != "" {
			incoming.Title = existing.Title
		}
		if existing.TranslatedTitle != "" {
			incoming.TranslatedTitle = existing.TranslatedTitle
		}
	}
	if set["original_title"] && existing.OriginalTitle != "" {
		incoming.OriginalTitle = existing.OriginalTitle
	}
	if set["summary"] {
		if existing.Summary != "" {
			incoming.Summary = existing.Summary
		}
		if existing.OriginalSummary != "" {
			incoming.OriginalSummary = existing.OriginalSummary
		}
		if existing.TranslatedSummary != "" {
			incoming.TranslatedSummary = existing.TranslatedSummary
		}
	}
	if set["actors"] && len(existing.Actors) > 0 {
		incoming.Actors = append([]string(nil), existing.Actors...)
	}
	if set["genres"] && len(existing.Genres) > 0 {
		incoming.Genres = append([]string(nil), existing.Genres...)
	}
	if set["tags"] && len(existing.Tags) > 0 {
		incoming.Tags = append([]string(nil), existing.Tags...)
	}
	if set["director"] && existing.Director != "" {
		incoming.Director = existing.Director
	}
	if set["maker"] && existing.Maker != "" {
		incoming.Maker = existing.Maker
	}
	if set["label"] && existing.Label != "" {
		incoming.Label = existing.Label
	}
	if set["series"] && existing.Series != "" {
		incoming.Series = existing.Series
	}
	if set["release_date"] && existing.ReleaseDate != "" {
		incoming.ReleaseDate = existing.ReleaseDate
	} else if set["year"] {
		if y := yearPrefix4(existing.ReleaseDate); y != "" {
			if len(strings.TrimSpace(incoming.ReleaseDate)) >= 4 {
				incoming.ReleaseDate = y + strings.TrimSpace(incoming.ReleaseDate)[4:]
			} else {
				incoming.ReleaseDate = y
			}
		}
	}
	if set["number"] && existing.Number != "" {
		incoming.Number = existing.Number
		if existing.OriginalNumber != "" {
			incoming.OriginalNumber = existing.OriginalNumber
		}
	}
	if set["runtime"] && existing.Runtime > 0 {
		incoming.Runtime = existing.Runtime
	}
	if set["score"] && existing.Score > 0 {
		incoming.Score = existing.Score
	}
	if set["votes"] && existing.Votes > 0 {
		incoming.Votes = existing.Votes
	}
	if set["homepage"] && existing.Homepage != "" {
		incoming.Homepage = existing.Homepage
	}
	if set["trailer"] && existing.TrailerURL != "" {
		incoming.TrailerURL = existing.TrailerURL
	}
	if set["cover"] {
		if existing.CoverURL != "" {
			incoming.CoverURL = existing.CoverURL
		}
		if existing.BigCoverURL != "" {
			incoming.BigCoverURL = existing.BigCoverURL
		}
	}
	if set["poster"] {
		if existing.PosterURL != "" {
			incoming.PosterURL = existing.PosterURL
		}
		if existing.HDPosterURL != "" {
			incoming.HDPosterURL = existing.HDPosterURL
		}
	}
	if set["thumb"] {
		if existing.ThumbURL != "" {
			incoming.ThumbURL = existing.ThumbURL
		}
		if existing.BigThumbURL != "" {
			incoming.BigThumbURL = existing.BigThumbURL
		}
	}
	if set["extra_fanart"] && len(existing.ExtraFanart) > 0 {
		incoming.ExtraFanart = append([]string(nil), existing.ExtraFanart...)
	}
}

func yearPrefix4(releaseDate string) string {
	s := strings.TrimSpace(releaseDate)
	if len(s) < 4 {
		return ""
	}
	y := s[:4]
	for i := 0; i < 4; i++ {
		if y[i] < '0' || y[i] > '9' {
			return ""
		}
	}
	return y
}
