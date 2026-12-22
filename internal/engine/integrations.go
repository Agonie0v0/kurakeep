package engine

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/emby"
	"github.com/Agonie0v0/kurakeep/internal/notify"
	"github.com/Agonie0v0/kurakeep/internal/replacement"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
)

const (
	kvAutoBackupLastDate = "auto_backup_last_date"
	kvDeadLinkLastScan   = "deadlink_last_scan_at"
	kvRiskBackoffStreak  = "risk_backoff_streak"
	kvReplPurgeLastAt    = "repl_purge_last_at"

	bgErrorCooldown          = 30 * time.Minute
	maxTelegramReviewPrompts = 10
)

// ErrMaintenanceBusy is returned when restore/import or exclusive maintenance cannot run while a task is active.
var ErrMaintenanceBusy = errors.New("当前有任务正在运行，请停止或等待完成后再执行此操作")

// ErrReviewAlreadyApproved is returned when attempting to dismiss or restore an already approved review item.
var ErrReviewAlreadyApproved = errors.New("该项目已批准入库，无法修改审核状态")

// EmbyStatusResult matches GET /api/emby/status response payload.
type EmbyStatusResult struct {
	Configured bool             `json:"configured"`
	Synced     int              `json:"synced"`
	Missing    int              `json:"missing"`
	Pending    int              `json:"pending"`
	Items      []db.HistoryItem `json:"items"`
}

// EmbyVerifyResult matches POST /api/emby/verify response payload.
type EmbyVerifyResult struct {
	OK      bool `json:"ok"`
	Checked int  `json:"checked"`
	Synced  int  `json:"synced"`
	Missing int  `json:"missing"`
}

func newNotifierFromConfig(cfg config.AppConfig) *notify.Notifier {
	return notify.New(notifyOptionsFromConfig(cfg))
}

func notifyOptionsFromConfig(cfg config.AppConfig) notify.Options {
	return notify.Options{
		Enabled:          cfg.Notify.Enabled,
		NotifyOnSuccess:  cfg.Notify.NotifyOnSuccess,
		NotifyOnError:    cfg.Notify.NotifyOnError,
		SkipEmptyRun:     cfg.Notify.SkipEmptyRun,
		SkipDryRun:       cfg.Notify.SkipDryRun,
		ProxyURL:         strings.TrimSpace(cfg.Notify.ProxyURL),
		TelegramEnabled:  cfg.Notify.TelegramEnabled,
		TelegramBotToken: strings.TrimSpace(cfg.Notify.TelegramBotToken),
		TelegramChatID:   strings.TrimSpace(cfg.Notify.TelegramChatID),
		TelegramBaseURL:  strings.TrimSpace(cfg.Notify.TelegramBaseURL),
		BarkEnabled:      cfg.Notify.BarkEnabled,
		BarkURL:          strings.TrimSpace(cfg.Notify.BarkURL),
		BarkKey:          strings.TrimSpace(cfg.Notify.BarkKey),
		WebhookEnabled:   cfg.Notify.WebhookEnabled,
		WebhookURL:       strings.TrimSpace(cfg.Notify.WebhookURL),
		WebhookSecret:    strings.TrimSpace(cfg.Notify.WebhookSecret),
	}
}

func newEmbyClientFromConfig(cfg config.AppConfig) *emby.Client {
	mappings := make([]emby.PathMapping, 0, len(cfg.Emby.PathMappings))
	for _, m := range cfg.Emby.PathMappings {
		mappings = append(mappings, emby.PathMapping{
			CloudPrefix: m.CloudPrefix,
			EmbyPrefix:  m.EmbyPrefix,
		})
	}
	return emby.NewClient(emby.Options{
		Enabled:      cfg.Emby.Enabled,
		BaseURL:      strings.TrimSpace(cfg.Emby.BaseURL),
		APIKey:       strings.TrimSpace(cfg.Emby.APIKey),
		PathMappings: mappings,
		TimeoutSec:   15,
	})
}

func (e *Engine) effectiveCtx() context.Context {
	e.stateMu.RLock()
	ctx := e.baseCtx
	e.stateMu.RUnlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

// IsRunning reports whether a pipeline run currently owns the active state.
func (e *Engine) IsRunning() bool {
	e.stateMu.RLock()
	running := e.running
	e.stateMu.RUnlock()
	return running
}

// WithMaintenanceLock prevents DB restore / full config import / governance writes from colliding with active task runs.
func (e *Engine) WithMaintenanceLock(fn func() error) error {
	if fn == nil {
		return nil
	}
	return e.WithMaintenanceTask(e.effectiveCtx(), "maintenance", "后台维护", false, func(context.Context) error {
		return fn()
	})
}

// WithMaintenanceTask runs fn under the exclusive run lock while broadcasting active task status
// over SSE (phase, active_task, detail, cancellable). When cancellable is true, CancelCurrentRun
// cancels taskCtx so background tasks such as STRM sync can be stopped gracefully from the UI.
func (e *Engine) WithMaintenanceTask(
	ctx context.Context,
	phase string,
	taskLabel string,
	cancellable bool,
	fn func(taskCtx context.Context) error,
) error {
	if fn == nil {
		return nil
	}
	if e.IsRunning() {
		return e.busyError(ErrMaintenanceBusy)
	}
	if !e.runMu.TryLock() {
		return e.busyError(ErrMaintenanceBusy)
	}
	defer e.runMu.Unlock()
	if e.IsRunning() {
		return e.busyError(ErrMaintenanceBusy)
	}

	phase = strings.TrimSpace(phase)
	if phase == "" {
		phase = "maintenance"
	}
	taskLabel = strings.TrimSpace(taskLabel)
	if taskLabel == "" {
		taskLabel = "后台维护"
	}
	if ctx == nil {
		ctx = e.effectiveCtx()
	}

	taskCtx := ctx
	var taskCancel context.CancelFunc
	if cancellable {
		taskCtx, taskCancel = context.WithCancel(ctx)
		defer taskCancel()
	}

	e.stateMu.Lock()
	e.running = true
	e.phase = phase
	e.activeTask = taskLabel
	e.cancellable = cancellable
	e.detail = "正在执行 " + taskLabel
	e.stepCurrent = 0
	e.stepTotal = 0
	e.currentRunID = 0
	e.processed = 0
	e.total = 0
	e.opsUsed = 0
	e.cancelCurrent = taskCancel
	e.stateMu.Unlock()
	if e.hub != nil {
		e.hub.PublishStatus(e.Status())
	}

	// Declared AFTER defer e.runMu.Unlock() so idle state is always restored BEFORE releasing runMu.
	defer func() {
		e.stateMu.Lock()
		e.running = false
		e.phase = "idle"
		e.activeTask = ""
		e.cancellable = false
		e.detail = ""
		e.stepCurrent = 0
		e.stepTotal = 0
		e.cancelCurrent = nil
		e.stateMu.Unlock()
		if e.hub != nil {
			e.hub.PublishStatus(e.Status())
		}
	}()

	return fn(taskCtx)
}

// ReloadConfigAndNotify reloads config from DB and synchronizes background integrations and scheduler state.
func (e *Engine) ReloadConfigAndNotify(ctx context.Context) error {
	if e.db == nil {
		return nil
	}
	if ctx == nil {
		ctx = e.effectiveCtx()
	}
	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return err
	}
	e.syncIntegrations(cfg)
	return nil
}

func pollerFingerprint(cfg config.AppConfig, want bool) string {
	return strings.Join([]string{
		strconv.FormatBool(want),
		strings.TrimSpace(cfg.Notify.TelegramBotToken),
		strings.TrimSpace(cfg.Notify.TelegramChatID),
		strings.TrimSpace(cfg.Notify.TelegramBaseURL),
		strings.TrimSpace(cfg.Notify.ProxyURL),
		strings.Join(cfg.Notify.TelegramAllowedChatIDs, ","),
	}, "|")
}

func (e *Engine) syncIntegrations(cfg config.AppConfig) {
	notifier := newNotifierFromConfig(cfg)
	embyCli := newEmbyClientFromConfig(cfg)

	wantPoller := cfg.Notify.Enabled &&
		cfg.Notify.TelegramEnabled &&
		cfg.Notify.TelegramPollingEnabled &&
		strings.TrimSpace(cfg.Notify.TelegramBotToken) != ""
	key := pollerFingerprint(cfg, wantPoller)

	e.integMu.Lock()
	e.notifier = notifier
	e.embyClient = embyCli

	e.stateMu.RLock()
	engineStarted := e.schedCancel != nil && e.baseCtx != nil && e.baseCtx.Err() == nil
	baseCtx := e.baseCtx
	e.stateMu.RUnlock()
	if !engineStarted {
		wantPoller = false
	}

	if e.pollerKey == key && ((wantPoller && e.pollerCancel != nil) || (!wantPoller && e.pollerCancel == nil)) {
		e.integMu.Unlock()
		return
	}

	oldCancel := e.pollerCancel
	oldDone := e.pollerDone
	e.pollerCancel = nil
	e.pollerDone = nil
	e.pollerKey = ""
	e.integMu.Unlock()

	if oldCancel != nil {
		oldCancel()
		if oldDone != nil {
			<-oldDone
		}
	}

	if !wantPoller {
		return
	}

	e.integMu.Lock()
	e.stateMu.RLock()
	stillStarted := e.schedCancel != nil && e.baseCtx != nil && e.baseCtx.Err() == nil
	baseCtx = e.baseCtx
	e.stateMu.RUnlock()
	if !stillStarted {
		e.integMu.Unlock()
		return
	}

	pCtx, pCancel := context.WithCancel(baseCtx)
	done := make(chan struct{})
	e.pollerCancel = pCancel
	e.pollerDone = done
	e.pollerKey = key
	e.integMu.Unlock()

	opts := notifyOptionsFromConfig(cfg)
	poller := notify.NewTelegramPoller(opts, cfg.Notify.TelegramAllowedChatIDs, notify.PollerCallbacks{
		OnApprovePreview: func(ctx context.Context, reviewID, planID int64) (string, error) {
			if planID <= 0 {
				return "", ErrNoValidSnapshot
			}
			curCfg := cfg
			if e.db != nil {
				if loaded, lErr := e.db.LoadConfig(ctx); lErr == nil {
					curCfg = loaded
				}
			}
			dryRun := curCfg.Engine.DryRun
			hist, err := e.ApproveReviewItemVersion(ctx, reviewID, dryRun, planID)
			if err != nil {
				return "", err
			}
			title := strings.TrimSpace(hist.JavTitle)
			if title == "" {
				title = strings.TrimSpace(hist.JavNumber)
			}
			if title == "" {
				title = hist.OriginalName
			}
			statusAfter := "approved"
			if dryRun {
				statusAfter = "pending"
			}
			e.hub.Publish("review", map[string]any{"id": reviewID, "status": statusAfter, "dry_run": dryRun})
			e.hub.PublishStatus(e.Status())
			if dryRun {
				return fmt.Sprintf("待确认项 #%d 预演通过（Dry-Run 未改动云盘）：%s", reviewID, title), nil
			}
			return fmt.Sprintf("待确认项 #%d 已入库完成：%s", reviewID, title), nil
		},
		OnDismiss: func(ctx context.Context, reviewID int64) error {
			if err := e.DismissReviewItem(ctx, reviewID); err != nil {
				return err
			}
			e.logf("INFO", "tg_poller", 0, "已通过 Telegram 忽略待确认项 #%d", reviewID)
			e.hub.Publish("review", map[string]any{"id": reviewID, "status": "dismissed"})
			e.hub.PublishStatus(e.Status())
			return nil
		},
		OnLog: func(level, msg string) {
			e.logf(level, "tg_poller", 0, "%s", msg)
		},
	})

	go func() {
		defer close(done)
		poller.Run(pCtx)
	}()
}

func (e *Engine) stopPoller() {
	e.integMu.Lock()
	cancel := e.pollerCancel
	done := e.pollerDone
	e.pollerCancel = nil
	e.pollerDone = nil
	e.pollerKey = ""
	e.integMu.Unlock()

	if cancel != nil {
		cancel()
		if done != nil {
			<-done
		}
	}
}

func (e *Engine) currentNotifier(cfg config.AppConfig) *notify.Notifier {
	e.integMu.Lock()
	n := e.notifier
	e.integMu.Unlock()
	if n != nil {
		return n
	}
	return newNotifierFromConfig(cfg)
}

func (e *Engine) currentEmbyClient(cfg config.AppConfig) *emby.Client {
	e.integMu.Lock()
	c := e.embyClient
	e.integMu.Unlock()
	if c != nil {
		return c
	}
	return newEmbyClientFromConfig(cfg)
}

func (e *Engine) backupLoop(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.maybeRunAutoBackup(ctx)
		}
	}
}

func (e *Engine) maybeRunAutoBackup(ctx context.Context) {
	if e.db == nil {
		return
	}
	cfg, err := e.db.LoadConfig(ctx)
	if err != nil || !cfg.Backup.Enabled {
		return
	}
	now := e.nowFn()
	if now.Hour() < cfg.Backup.Hour {
		return
	}
	e.stateMu.RLock()
	lastErrAt := e.lastBackupErrAt
	e.stateMu.RUnlock()
	if !lastErrAt.IsZero() && now.Sub(lastErrAt) < bgErrorCooldown {
		return
	}
	today := now.Format("2006-01-02")
	last, found, err := e.db.GetKV(ctx, kvAutoBackupLastDate)
	if err == nil && found && strings.TrimSpace(last) == today {
		return
	}
	if e.IsRunning() {
		return
	}
	lockErr := e.WithMaintenanceLock(func() error {
		info, err := e.db.CreateBackup(ctx, "auto")
		if err != nil {
			e.logf("WARN", "backup", 0, "自动备份失败: %v", err)
			return err
		}
		if cfg.Backup.KeepCount > 0 {
			if pruneErr := e.db.PruneBackups(cfg.Backup.KeepCount); pruneErr != nil {
				e.logf("WARN", "backup", 0, "自动清理旧备份失败: %v", pruneErr)
			}
		}
		_ = e.db.SetKV(ctx, kvAutoBackupLastDate, today)
		e.logf("INFO", "backup", 0, "自动每日备份完成: %s (%d bytes)", info.Name, info.Size)
		return nil
	})
	if lockErr != nil && !errors.Is(lockErr, ErrMaintenanceBusy) {
		e.stateMu.Lock()
		e.lastBackupErrAt = now
		e.stateMu.Unlock()
	} else if lockErr == nil {
		e.stateMu.Lock()
		e.lastBackupErrAt = time.Time{}
		e.stateMu.Unlock()
	}
}

func (e *Engine) deadlinkLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.maybeRunScheduledDeadlinkScan(ctx)
		}
	}
}

func (e *Engine) maybeRunScheduledDeadlinkScan(ctx context.Context) {
	if e.db == nil {
		return
	}
	cfg, err := e.db.LoadConfig(ctx)
	if err != nil || !cfg.DeadLink.Enabled {
		return
	}
	if e.IsRunning() {
		return
	}
	now := e.nowFn()
	e.stateMu.RLock()
	lastErrAt := e.lastDeadlinkErrAt
	e.stateMu.RUnlock()
	if !lastErrAt.IsZero() && now.Sub(lastErrAt) < bgErrorCooldown {
		return
	}
	intervalDays := cfg.DeadLink.IntervalDays
	if intervalDays <= 0 {
		intervalDays = 7
	}
	if rawLast, found, err := e.db.GetKV(ctx, kvDeadLinkLastScan); err == nil && found && strings.TrimSpace(rawLast) != "" {
		if sec, parseErr := strconv.ParseInt(strings.TrimSpace(rawLast), 10, 64); parseErr == nil && sec > 0 {
			if now.Sub(time.Unix(sec, 0)) < time.Duration(intervalDays)*24*time.Hour {
				return
			}
		}
	}

	res, scanErr := e.ScanDeadLinks(ctx, cfg.DeadLink.BatchLimit)
	if scanErr != nil {
		if !errors.Is(scanErr, ErrMaintenanceBusy) {
			e.stateMu.Lock()
			e.lastDeadlinkErrAt = now
			e.stateMu.Unlock()
			e.logf("WARN", "deadlink", 0, "定时死链巡检未完成: %v", scanErr)
		}
		return
	}
	if res != nil && res.StoppedEarly {
		e.stateMu.Lock()
		e.lastDeadlinkErrAt = now
		e.stateMu.Unlock()
		e.logf("WARN", "deadlink", 0, "定时死链巡检触发风控提前停止 (已检查 %d 条，缺失 %d 条)，将在冷却后继续", res.Checked, res.Missing)
		return
	}
	e.stateMu.Lock()
	e.lastDeadlinkErrAt = time.Time{}
	e.stateMu.Unlock()
	_ = e.db.SetKV(ctx, kvDeadLinkLastScan, strconv.FormatInt(e.nowFn().Unix(), 10))
	e.logf("INFO", "deadlink", 0, "定时死链巡检完成: 检查 %d 条，发现缺失 %d 条", res.Checked, res.Missing)
}

func (e *Engine) replacementPurgeLoop(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.maybeRunReplacementPurge(ctx)
		}
	}
}

func (e *Engine) maybeRunReplacementPurge(ctx context.Context) {
	if e.db == nil || ctx.Err() != nil {
		return
	}
	cfg, err := e.db.LoadConfig(ctx)
	if err != nil || !cfg.Configured() || cfg.Replacement.RetentionDays <= 0 || e.IsRunning() {
		return
	}
	now := e.nowFn()
	e.stateMu.RLock()
	lastErrAt := e.lastReplPurgeErrAt
	e.stateMu.RUnlock()
	if !lastErrAt.IsZero() && now.Sub(lastErrAt) < bgErrorCooldown {
		return
	}
	if rawLast, found, err := e.db.GetKV(ctx, kvReplPurgeLastAt); err == nil && found && strings.TrimSpace(rawLast) != "" {
		if sec, parseErr := strconv.ParseInt(strings.TrimSpace(rawLast), 10, 64); parseErr == nil && sec > 0 {
			if now.Sub(time.Unix(sec, 0)) < time.Hour {
				return
			}
		}
	}

	expired, err := e.db.ListExpiredReplacements(ctx, now.Unix(), 1)
	if err != nil {
		return
	}
	if len(expired) == 0 {
		_ = e.db.SetKV(ctx, kvReplPurgeLastAt, strconv.FormatInt(now.Unix(), 10))
		return
	}

	var res *replacement.PurgeResult
	lockErr := e.WithMaintenanceLock(func() error {
		client, cErr := e.storageFactory(cfg)
		if cErr != nil {
			return cErr
		}
		defer closeIfCloser(client)

		svc := e.NewReplacementService(client, cfg.Replacement).WithStorageConfig(cfg)
		svc.Pacer = e.newPacerWithBackoff(ctx, cfg, false, nil)
		r, pErr := svc.PurgeExpired(ctx, 50)
		res = r
		return pErr
	})
	if lockErr != nil {
		if !errors.Is(lockErr, ErrMaintenanceBusy) {
			e.stateMu.Lock()
			e.lastReplPurgeErrAt = now
			e.stateMu.Unlock()
			e.logf("WARN", "replacement", 0, "自动清理过期洗版回收站失败: %v", lockErr)
		}
		return
	}
	e.stateMu.Lock()
	e.lastReplPurgeErrAt = time.Time{}
	e.stateMu.Unlock()
	_ = e.db.SetKV(ctx, kvReplPurgeLastAt, strconv.FormatInt(now.Unix(), 10))
	if res != nil && (res.Purged > 0 || len(res.Errors) > 0) {
		e.logf("INFO", "replacement", 0, "过期洗版回收站清理完成: 检查 %d 条，已清理 %d 条，跳过 %d 条，错误 %d 条", res.Checked, res.Purged, res.Skipped, len(res.Errors))
	}
}

func telegramReviewPromptConfigured(cfg config.AppConfig) bool {
	if !cfg.Notify.TelegramEnabled {
		return false
	}
	if !cfg.Notify.Enabled && !cfg.Notify.TelegramPollingEnabled {
		return false
	}
	return strings.TrimSpace(cfg.Notify.TelegramBotToken) != "" && strings.TrimSpace(cfg.Notify.TelegramChatID) != ""
}

func formatTelegramReviewPromptText(item *db.ReviewItem) string {
	var lines []string
	lines = append(lines, fmt.Sprintf("KuraKeep 待确认项 #%d", item.ID))
	lines = append(lines, fmt.Sprintf("名称: %s", item.SourceName))
	if effType := effectiveReviewMediaType(item); effType != "" {
		lines = append(lines, fmt.Sprintf("分类: %s", effType))
	}
	if num := firstNonEmpty(item.ManualNumber, item.DetectedNumber); num != "" {
		lines = append(lines, fmt.Sprintf("番号: %s%s", num, item.JavSuffix))
	}
	if strings.TrimSpace(item.PreviewTargetDir) != "" {
		lines = append(lines, fmt.Sprintf("整理模式: %s", item.OrganizeMode))
		lines = append(lines, fmt.Sprintf("目标目录: %s", item.PreviewTargetDir))
	}
	if strings.TrimSpace(item.Reason) != "" {
		lines = append(lines, fmt.Sprintf("原因: %s", item.Reason))
	}
	return strings.Join(lines, "\n")
}

func (e *Engine) maybeSendTelegramReviewPromptAsync(cfg config.AppConfig, item *db.ReviewItem, runID int64) {
	if e == nil || item == nil || item.ID <= 0 {
		return
	}
	if !db.IsNonTerminalReviewStatus(item.Status) {
		return
	}
	if !telegramReviewPromptConfigured(cfg) {
		return
	}
	notifier := e.currentNotifier(cfg)
	if notifier == nil {
		return
	}
	reviewID := item.ID
	planID := item.PlanID
	summaryText := formatTelegramReviewPromptText(item)

	e.bgWG.Add(1)
	go func() {
		defer e.bgWG.Done()
		ctx, cancel := context.WithTimeout(e.effectiveCtx(), 15*time.Second)
		defer cancel()
		if err := notifier.SendTelegramReviewPreview(ctx, reviewID, planID, summaryText); err != nil {
			e.logf("WARN", "notify", runID, "发送 Telegram 待确认交互通知失败 (#%d): %v", reviewID, err)
		}
	}()
}

// TestNotify dispatches a test message through all enabled notification channels.
func (e *Engine) TestNotify(ctx context.Context) (bool, []notify.ChannelResult, error) {
	if e.db == nil {
		return false, nil, errors.New("database is nil")
	}
	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return false, nil, err
	}
	notifier := newNotifierFromConfig(cfg)
	results := notifier.SendTest(ctx)
	if len(results) == 0 {
		return false, []notify.ChannelResult{}, nil
	}
	allOK := true
	for _, r := range results {
		if !r.OK {
			allOK = false
			break
		}
	}
	return allOK, results, nil
}

func (e *Engine) notifyRunCompletedAsync(cfg config.AppConfig, rec *db.RunRecord, dryRun bool) {
	if rec == nil || e.db == nil {
		return
	}
	notifier := e.currentNotifier(cfg)
	sum := notify.RunSummary{
		RunID:        rec.ID,
		Mode:         rec.Mode,
		Trigger:      rec.Trigger,
		Status:       rec.Status,
		DryRun:       dryRun,
		EntriesTotal: rec.EntriesTotal,
		JavCount:     rec.JavCount,
		CnCount:      rec.CnCount,
		SkippedCount: rec.SkippedCount,
		ReviewCount:  rec.ReviewCount,
		DeletedCount: rec.DeletedCount,
		OpsUsed:      rec.OpsUsed,
		ErrorMsg:     rec.ErrorMsg,
	}

	e.bgWG.Add(1)
	go func() {
		defer e.bgWG.Done()
		ctx, cancel := context.WithTimeout(e.effectiveCtx(), 20*time.Second)
		defer cancel()
		results := notifier.NotifyRunCompleted(ctx, sum)
		for _, r := range results {
			if !r.OK {
				e.logf("WARN", "notify", rec.ID, "运行完成通知发送失败 [%s]: %s", r.Channel, r.Message)
			}
		}
	}()
}

func (e *Engine) notifyRunErrorAsync(cfg config.AppConfig, rec *db.RunRecord, errMsg string) {
	if rec == nil || e.db == nil {
		return
	}
	notifier := e.currentNotifier(cfg)
	sum := notify.RunSummary{
		RunID:        rec.ID,
		Mode:         rec.Mode,
		Trigger:      rec.Trigger,
		Status:       rec.Status,
		DryRun:       strings.EqualFold(rec.Mode, "dry_run"),
		EntriesTotal: rec.EntriesTotal,
		JavCount:     rec.JavCount,
		CnCount:      rec.CnCount,
		SkippedCount: rec.SkippedCount,
		ReviewCount:  rec.ReviewCount,
		DeletedCount: rec.DeletedCount,
		OpsUsed:      rec.OpsUsed,
		ErrorMsg:     errMsg,
	}

	e.bgWG.Add(1)
	go func() {
		defer e.bgWG.Done()
		ctx, cancel := context.WithTimeout(e.effectiveCtx(), 20*time.Second)
		defer cancel()
		results := notifier.NotifyRunError(ctx, sum, errMsg)
		for _, r := range results {
			if !r.OK {
				e.logf("WARN", "notify", rec.ID, "异常告警通知发送失败 [%s]: %s", r.Channel, r.Message)
			}
		}
	}()
}

// TestEmby tests connectivity against the configured Emby server.
func (e *Engine) TestEmby(ctx context.Context) (ok bool, serverName string, version string, msg string) {
	if e.db == nil {
		return false, "", "", "database is nil"
	}
	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return false, "", "", err.Error()
	}
	cli := newEmbyClientFromConfig(cfg)
	if !cli.Configured() {
		return false, "", "", "Emby 未启用或未配置地址与 API Key"
	}
	name, ver, err := cli.TestConnection(ctx)
	if err != nil {
		return false, "", "", err.Error()
	}
	return true, name, ver, fmt.Sprintf("连接成功：%s (v%s)", name, ver)
}

// GetEmbyStatus returns Emby verification counts and pending/missing items.
func (e *Engine) GetEmbyStatus(ctx context.Context) (*EmbyStatusResult, error) {
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	configured := newEmbyClientFromConfig(cfg).Configured()

	all, err := e.db.ListAllHistoryForExport(ctx, db.HistoryFilter{
		Action: "ingested",
	})
	if err != nil {
		return nil, err
	}

	res := &EmbyStatusResult{
		Configured: configured,
		Items:      make([]db.HistoryItem, 0),
	}
	for _, item := range all {
		if item.DryRun {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(item.EmbyStatus)) {
		case "synced":
			res.Synced++
		case "missing":
			res.Missing++
			res.Items = append(res.Items, item)
		default:
			res.Pending++
			res.Items = append(res.Items, item)
		}
	}
	return res, nil
}

// VerifyEmbyItems optionally triggers an Emby path refresh and verifies item visibility via Emby API.
func (e *Engine) VerifyEmbyItems(ctx context.Context, historyIDs []int64, refresh bool) (*EmbyVerifyResult, error) {
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	cli := newEmbyClientFromConfig(cfg)
	if !cli.Configured() {
		return nil, errors.New("Emby 未启用或未配置地址与 API Key")
	}

	var targets []db.HistoryItem
	if len(historyIDs) > 0 {
		for _, id := range historyIDs {
			item, getErr := e.db.GetHistory(ctx, id)
			if getErr == nil && item != nil && !item.DryRun && item.Action == "ingested" {
				targets = append(targets, *item)
			}
		}
	} else {
		targets, err = e.db.ListHistoryUnsyncedForEmbyVerify(ctx, 100)
		if err != nil {
			return nil, err
		}
	}

	if refresh && len(targets) > 0 {
		paths := make([]string, 0, len(targets))
		for _, item := range targets {
			if p := strings.TrimSpace(item.TargetDir); p != "" {
				paths = append(paths, p)
			}
		}
		if len(paths) > 0 {
			if err := cli.RefreshPaths(ctx, paths); err != nil {
				e.logf("WARN", "emby", 0, "触发 Emby 路径刷新失败: %v", err)
			}
		}
	}

	res := &EmbyVerifyResult{OK: true}
	for _, item := range targets {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		vOpts := embyVerifyOptionsForHistory(cfg, item)
		vr, err := cli.VerifyItemVisibleWithOptions(ctx, item.TargetDir, vOpts)
		if err != nil {
			e.logf("WARN", "emby", 0, "校验 Emby 入库状态失败 (#%d %s): %v", item.ID, vOpts.SearchHint, err)
			res.OK = false
			continue
		}
		res.Checked++
		if vr.Found {
			res.Synced++
			_ = e.db.UpdateHistoryEmbyStatus(ctx, item.ID, "synced")
			if strings.TrimSpace(vr.ItemID) != "" {
				_ = e.db.UpdateHistoryEmbyItemID(ctx, item.ID, vr.ItemID)
			}
		} else {
			res.Missing++
			_ = e.db.UpdateHistoryEmbyStatus(ctx, item.ID, "missing")
			e.logf("INFO", "emby", 0, "Emby 核验未匹配 (#%d %s): emby_path=%s reason=%s", item.ID, vOpts.SearchHint, vr.EmbyPath, vr.Reason)
		}
	}
	return res, nil
}

func embySearchHint(item db.HistoryItem) string {
	if item.MediaType == mediaTypeJAV && strings.TrimSpace(item.JavNumber) != "" {
		return strings.TrimSpace(item.JavNumber)
	}
	if strings.TrimSpace(item.JavTitle) != "" {
		return strings.TrimSpace(item.JavTitle)
	}
	if strings.TrimSpace(item.JavNumber) != "" {
		return strings.TrimSpace(item.JavNumber)
	}
	return pathBaseDisplay(item.TargetDir)
}

func embyVerifyOptionsForHistory(cfg config.AppConfig, item db.HistoryItem) emby.VerifyOptions {
	opts := emby.VerifyOptions{
		SearchHint:         embySearchHint(item),
		FallbackRecentScan: true,
	}

	var extraTerms []string
	extraSeen := make(map[string]struct{}, 6)
	addExtraTerm := func(t string) {
		t = strings.TrimSpace(t)
		if utf8.RuneCountInString(t) < 2 {
			return
		}
		key := strings.ToLower(t)
		if _, dup := extraSeen[key]; dup {
			return
		}
		extraSeen[key] = struct{}{}
		extraTerms = append(extraTerms, t)
	}
	if title := strings.TrimSpace(item.JavTitle); title != "" {
		addExtraTerm(title)
		if num := strings.TrimSpace(item.JavNumber); num != "" && len(title) > len(num) && strings.EqualFold(title[:len(num)], num) {
			addExtraTerm(strings.TrimLeft(title[len(num):], " \t-_—–·."))
		}
		if fields := strings.Fields(title); len(fields) >= 2 && utf8.RuneCountInString(fields[0]) >= 4 {
			addExtraTerm(fields[0])
		}
	}

	var alts []string
	altSeen := make(map[string]struct{}, 3)
	addAlt := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		key := strings.ToLower(strings.ReplaceAll(p, `\`, "/"))
		if _, dup := altSeen[key]; dup {
			return
		}
		altSeen[key] = struct{}{}
		alts = append(alts, p)
	}

	libDir := normalizeDisplaySlash(categoryLibraryDirForHistory(cfg, item.MediaType))
	relDir := relPathUnderLib(item.TargetDir, libDir)
	if cfg.Strm.Enabled {
		if rel, err := strm.ResolveCategoryRelDir(cfg, item.MediaType, item.TargetDir, relDir); err == nil && rel != "" {
			addAlt(rel)
		}
		if localDir, err := strm.ResolveLocalDir(cfg, item.MediaType, item.TargetDir, relDir); err == nil && localDir != "" {
			addAlt(localDir)
		}
	}
	if libDir != "" && relDir != "" {
		catBase := pathBaseDisplay(libDir)
		if catBase != "" && !strings.EqualFold(catBase, relDir) && !strings.HasPrefix(strings.ToLower(relDir), strings.ToLower(catBase)+"/") {
			addAlt(catBase + "/" + relDir)
		}
	}
	opts.AltMatchPaths = alts

	var stems []string
	stemSeen := make(map[string]struct{}, len(item.KeptFiles))
	for _, kf := range item.KeptFiles {
		norm := strings.TrimSpace(strings.ReplaceAll(kf, `\`, "/"))
		if norm == "" {
			continue
		}
		base := path.Base(norm)
		if !cleaner.IsVideo(base) {
			continue
		}
		if cleaner.ParseSerialVideoWithOptions(base, cfg.Words, cfg.Words.NormalizeSimplified).IsSerial {
			continue
		}
		ext := filepathExtLower(base)
		stem := strings.TrimSpace(strings.TrimSuffix(base, ext))
		if utf8.RuneCountInString(stem) < 2 {
			continue
		}
		key := strings.ToLower(stem)
		if _, dup := stemSeen[key]; dup {
			continue
		}
		stemSeen[key] = struct{}{}
		stems = append(stems, stem)
	}
	if len(stems) > 0 {
		sort.SliceStable(stems, func(i, j int) bool {
			ri := utf8.RuneCountInString(stems[i])
			rj := utf8.RuneCountInString(stems[j])
			scoreI := ri
			if ri > 24 {
				scoreI = 24 - (ri-24)/4
			}
			scoreJ := rj
			if rj > 24 {
				scoreJ = 24 - (rj-24)/4
			}
			return scoreI > scoreJ
		})
		if len(stems) > 3 {
			stems = stems[:3]
		}
		for _, s := range stems {
			addExtraTerm(s)
		}
	}
	if len(extraTerms) > 0 {
		opts.ExtraTerms = extraTerms
	}
	return opts
}

func (e *Engine) scheduleEmbyPostIngest(cfg config.AppConfig, items []db.HistoryItem) {
	if e.db == nil || len(items) == 0 {
		return
	}
	cli := e.currentEmbyClient(cfg)
	if !cli.Configured() {
		return
	}

	liveItems := make([]db.HistoryItem, 0, len(items))
	paths := make([]string, 0, len(items))
	for _, item := range items {
		if item.DryRun || item.ID <= 0 {
			continue
		}
		_ = e.db.UpdateHistoryEmbyStatus(context.Background(), item.ID, "pending")
		liveItems = append(liveItems, item)
		if p := strings.TrimSpace(item.TargetDir); p != "" {
			paths = append(paths, p)
		}
	}
	if len(liveItems) == 0 {
		return
	}

	refreshDelay := time.Duration(max(0, cfg.Emby.RefreshDelaySec)) * time.Second
	verifyDelay := time.Duration(max(0, cfg.Emby.VerifyDelayMin)) * time.Minute

	e.bgWG.Add(1)
	go func() {
		defer e.bgWG.Done()
		ctx := e.effectiveCtx()

		if refreshDelay > 0 {
			timer := time.NewTimer(refreshDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}

		if len(paths) > 0 {
			rCtx, rCancel := context.WithTimeout(ctx, 20*time.Second)
			if err := cli.RefreshPaths(rCtx, paths); err != nil {
				e.logf("WARN", "emby", 0, "入库后通知 Emby 刷新路径失败: %v", err)
			} else {
				e.logf("INFO", "emby", 0, "已通知 Emby 刷新 %d 个入库路径", len(paths))
			}
			rCancel()
		}

		if verifyDelay <= 0 {
			return
		}
		vTimer := time.NewTimer(verifyDelay)
		select {
		case <-ctx.Done():
			vTimer.Stop()
			return
		case <-vTimer.C:
		}

		vCtx, vCancel := context.WithTimeout(ctx, 45*time.Second)
		defer vCancel()
		for _, item := range liveItems {
			if vCtx.Err() != nil {
				return
			}
			vr, err := cli.VerifyItemVisibleWithOptions(vCtx, item.TargetDir, embyVerifyOptionsForHistory(cfg, item))
			if err != nil {
				e.logf("WARN", "emby", 0, "自动校验 Emby 入库失败 (#%d): %v", item.ID, err)
				continue
			}
			status := "missing"
			if vr.Found {
				status = "synced"
				if strings.TrimSpace(vr.ItemID) != "" {
					_ = e.db.UpdateHistoryEmbyItemID(vCtx, item.ID, vr.ItemID)
				}
			}
			_ = e.db.UpdateHistoryEmbyStatus(vCtx, item.ID, status)
		}
	}()
}

func (e *Engine) scheduleEmbyPathRefresh(cfg config.AppConfig, paths []string) {
	cli := e.currentEmbyClient(cfg)
	if !cli.Configured() || len(paths) == 0 {
		return
	}
	cleanPaths := make([]string, 0, len(paths))
	for _, p := range paths {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			cleanPaths = append(cleanPaths, trimmed)
		}
	}
	if len(cleanPaths) == 0 {
		return
	}
	refreshDelay := time.Duration(max(0, cfg.Emby.RefreshDelaySec)) * time.Second
	e.bgWG.Add(1)
	go func() {
		defer e.bgWG.Done()
		ctx := e.effectiveCtx()
		if refreshDelay > 0 {
			timer := time.NewTimer(refreshDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		rCtx, rCancel := context.WithTimeout(ctx, 20*time.Second)
		defer rCancel()
		if err := cli.RefreshPaths(rCtx, cleanPaths); err != nil {
			e.logf("WARN", "emby", 0, "洗版后通知 Emby 刷新路径失败: %v", err)
		} else {
			e.logf("INFO", "emby", 0, "洗版后已通知 Emby 刷新 %d 个路径", len(cleanPaths))
		}
	}()
}

func (e *Engine) loadRiskBackoffMultiplier(ctx context.Context, cfg config.AppConfig) float64 {
	if e.db == nil || !cfg.Engine.CrossRunBackoff {
		return 1
	}
	raw, found, err := e.db.GetKV(ctx, kvRiskBackoffStreak)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return 1
	}
	streak, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || streak <= 0 {
		return 1
	}
	if streak > 6 {
		streak = 6
	}
	mult := float64(int(1) << streak)
	maxMult := cfg.Engine.BackoffMaxMultiplier
	if maxMult <= 1 {
		maxMult = 4
	}
	if mult > maxMult {
		mult = maxMult
	}
	return mult
}

func (e *Engine) recordRiskBackoffOutcome(ctx context.Context, cfg config.AppConfig, hitRisk bool) {
	if e.db == nil {
		return
	}
	if !hitRisk {
		_ = e.db.SetKV(ctx, kvRiskBackoffStreak, "0")
		return
	}
	if !cfg.Engine.CrossRunBackoff {
		return
	}
	streak := 0
	if raw, found, err := e.db.GetKV(ctx, kvRiskBackoffStreak); err == nil && found {
		if parsed, convErr := strconv.Atoi(strings.TrimSpace(raw)); convErr == nil && parsed > 0 {
			streak = parsed
		}
	}
	_ = e.db.SetKV(ctx, kvRiskBackoffStreak, strconv.Itoa(streak+1))
}

func (e *Engine) newPacerWithBackoff(ctx context.Context, cfg config.AppConfig, dryRun bool, onOp func(ops, maxOps int, what string, sleeping bool)) *storage.Pacer {
	p := e.newPacer(cfg.Engine, dryRun, onOp)
	if dryRun {
		return p
	}
	mult := e.loadRiskBackoffMultiplier(ctx, cfg)
	if mult > 1 {
		p.DelayMin = time.Duration(float64(p.DelayMin) * mult)
		p.DelayMax = time.Duration(float64(p.DelayMax) * mult)
	}
	return p
}
