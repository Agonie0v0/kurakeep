package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/replacement"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
)

const (
	kvStrmLastSyncJSON = "strm_last_sync_json"
	kvStrmSchedLastAt  = "strm_sched_last_at"

	minStrmScheduleMinutes = 10

	strmReadScanDelayMin = 300 * time.Millisecond
	strmReadScanDelayMax = 800 * time.Millisecond
)

// StrmSyncRequest configures an explicit or scheduled STRM synchronization run.
type StrmSyncRequest struct {
	Source       string `json:"source"`        // "index" (default) | "storage"
	DryRun       bool   `json:"dry_run"`
	CleanOrphans bool   `json:"clean_orphans"`
	TargetDir    string `json:"target_dir"`
	CategoryID   string `json:"category_id"`
	ExtraDirID   string `json:"extra_dir_id"`
}

// StrmLastSyncSummary records the outcome and timestamp of the latest non-dry-run STRM sync.
type StrmLastSyncSummary struct {
	Source     string `json:"source"`
	FinishedAt int64  `json:"finished_at"`
	Created    int    `json:"created"`
	Updated    int    `json:"updated"`
	Unchanged  int    `json:"unchanged"`
	Removed    int    `json:"removed"`
	Collisions int    `json:"collisions"`
	Errors     int    `json:"errors"`
	DurationMs int64  `json:"duration_ms"`
	Incomplete bool   `json:"incomplete,omitempty"`
	Error      string `json:"error,omitempty"`
}

// StrmWebhookItem represents one file payload sent to the OpenAPI STRM webhook.
type StrmWebhookItem struct {
	Path     string `json:"path"`
	FileName string `json:"file_name"`
	FileID   string `json:"file_id"`
	PickCode string `json:"pick_code"`
	Size     int64  `json:"size"`
	Mtime    int64  `json:"mtime"`
}

// StrmWebhookRequest represents the incoming payload of POST /api/integrations/strm/webhook.
type StrmWebhookRequest struct {
	Action        string            `json:"action"` // "file" | "batch_files" | "directory_scan"
	Path          string            `json:"path"`
	FileName      string            `json:"file_name"`
	FileID        string            `json:"file_id"`
	PickCode      string            `json:"pick_code"`
	Size          int64             `json:"size"`
	Mtime         int64             `json:"mtime"`
	Items         []StrmWebhookItem `json:"items"`
	DirectoryPath string            `json:"directory_path"`
	DryRun        bool              `json:"dry_run"`
}

// StrmWebhookItemResult summarizes processing outcome for one item or preview target.
type StrmWebhookItemResult struct {
	CloudPath      string `json:"cloud_path"`
	LocalStrmPath  string `json:"local_strm_path,omitempty"`
	Action         string `json:"action,omitempty"`
	Skipped        bool   `json:"skipped,omitempty"`
	Warning        string `json:"warning,omitempty"`
}

// StrmWebhookResult is returned by TriggerStrmWebhook and POST /api/integrations/strm/webhook.
type StrmWebhookResult struct {
	OK          bool                    `json:"ok"`
	Action      string                  `json:"action"`
	DryRun      bool                    `json:"dry_run"`
	Created     int                     `json:"created"`
	Updated     int                     `json:"updated"`
	Unchanged   int                     `json:"unchanged"`
	Collisions  int                     `json:"collisions"`
	Errors      int                     `json:"errors"`
	Warnings    []string                `json:"warnings,omitempty"`
	Items       []StrmWebhookItemResult `json:"items,omitempty"`
	SyncResult  *strm.SyncResult        `json:"sync_result,omitempty"`
	EmbyRefresh []string                `json:"emby_refresh_dirs,omitempty"`
}

// StrmService returns the Engine's initialized STRM service instance.
func (e *Engine) StrmService() *strm.Service {
	if e != nil && e.strmSvc != nil {
		return e.strmSvc
	}
	return &strm.Service{
		EntryPickCode: func(ent storage.Entry) string { return ent.PickCode },
	}
}

func (e *Engine) cloneStrmService(onArtifact strm.ArtifactCallback, onProgress func(strm.SyncProgress)) *strm.Service {
	base := e.StrmService()
	cp := *base
	if cp.EntryPickCode == nil {
		cp.EntryPickCode = func(ent storage.Entry) string { return ent.PickCode }
	}
	cp.OnArtifact = onArtifact
	cp.OnProgress = onProgress
	return &cp
}

func effectiveCoverConfigForLocalStrm(cfg config.AppConfig) config.CoverConfig {
	cov := cfg.Cover
	if cfg.Strm.Enabled {
		cov.LocalStrmRoot = strings.TrimSpace(cfg.EffectiveStrmOutputRoot())
	}
	return cov
}

func resolveEngineLocalStrmRelDir(cfg config.AppConfig, categoryID, targetDir, relDir string) string {
	if !cfg.Strm.Enabled {
		return relDir
	}
	if resolved, err := strm.ResolveCloudTargetRelDir(cfg, categoryID, targetDir, relDir); err == nil && strings.TrimSpace(resolved) != "" {
		return resolved
	}
	return relDir
}

// GetStrmLastSync loads the latest persisted non-dry-run STRM sync summary from KV, or returns nil.
func (e *Engine) GetStrmLastSync(ctx context.Context) *StrmLastSyncSummary {
	if e == nil || e.db == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	raw, found, err := e.db.GetKV(ctx, kvStrmLastSyncJSON)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return nil
	}
	var out StrmLastSyncSummary
	if uErr := json.Unmarshal([]byte(raw), &out); uErr != nil {
		return nil
	}
	return &out
}

func (e *Engine) saveStrmLastSync(ctx context.Context, sum StrmLastSyncSummary) {
	if e == nil || e.db == nil {
		return
	}
	data, err := json.Marshal(sum)
	if err != nil {
		return
	}
	_ = e.db.SetKV(context.Background(), kvStrmLastSyncJSON, string(data))
}

// newStrmReadScanPacer builds an uncapped, read-only pacer for STRM directory traversal.
// Read-only ResolveDir/ListDir scanning must not inherit write-oriented OpDelay (3s-8s)
// or write-failure CrossRunBackoff multipliers (up to 3x -> 9s-24s per directory).
func (e *Engine) newStrmReadScanPacer(cfg config.AppConfig, dryRun bool) *storage.Pacer {
	if dryRun || strings.EqualFold(strings.TrimSpace(cfg.Backend), config.BackendLocal) {
		return storage.NewPacer(0, 0, 0, dryRun, nil)
	}
	if e != nil && e.delayOverride {
		return storage.NewPacer(e.delayMin, e.delayMax, 0, dryRun, nil)
	}

	minD := strmReadScanDelayMin
	maxD := strmReadScanDelayMax

	cfgMin := time.Duration(cfg.Engine.OpDelayMinSec) * time.Second
	cfgMax := time.Duration(cfg.Engine.OpDelayMaxSec) * time.Second
	if cfgMin < 0 {
		cfgMin = 0
	}
	if cfgMax < cfgMin {
		cfgMax = cfgMin
	}
	if cfgMin < minD {
		minD = cfgMin
	}
	if cfgMax < maxD {
		maxD = cfgMax
	}
	if maxD < minD {
		maxD = minD
	}
	return storage.NewPacer(minD, maxD, 0, false, nil)
}

func formatStrmSyncScope(req StrmSyncRequest) string {
	var parts []string
	if v := strings.TrimSpace(req.CategoryID); v != "" {
		parts = append(parts, "category="+v)
	}
	if v := strings.TrimSpace(req.ExtraDirID); v != "" {
		parts = append(parts, "extra_dir="+v)
	}
	if v := strings.TrimSpace(req.TargetDir); v != "" {
		parts = append(parts, "target_dir="+v)
	}
	if len(parts) == 0 {
		return "all"
	}
	return strings.Join(parts, ",")
}

// StartSyncStrmAsync validates and launches STRM synchronization asynchronously in the background.
func (e *Engine) StartSyncStrmAsync(req StrmSyncRequest) (*BgTaskSnapshot, error) {
	if e == nil || e.db == nil {
		return nil, errors.New("database is nil")
	}
	source := strings.ToLower(strings.TrimSpace(req.Source))
	if source == "" {
		source = "index"
	}
	if source != "index" && source != "storage" {
		return nil, fmt.Errorf("不支持的 STRM 同步数据源: %q (仅支持 index 或 storage)", req.Source)
	}
	cfg, err := e.db.LoadConfig(e.effectiveCtx())
	if err != nil {
		return nil, err
	}
	if !cfg.Strm.Enabled {
		return nil, errors.New("STRM 功能未启用")
	}
	if source == "storage" && !strmStorageAuthConfigured(cfg) {
		return nil, ErrNotConfigured
	}
	if e.IsEngineBusy() {
		return nil, e.busyError(ErrMaintenanceBusy)
	}

	reqCopy := req
	reqCopy.Source = source
	title := "STRM 同步"
	if reqCopy.DryRun {
		title = "STRM 同步试运行"
	} else if source == "storage" {
		if strings.TrimSpace(reqCopy.TargetDir) != "" || strings.TrimSpace(reqCopy.CategoryID) != "" || strings.TrimSpace(reqCopy.ExtraDirID) != "" {
			title = "STRM 云端定向同步"
		} else {
			title = "STRM 云端全量同步"
		}
	}

	taskCtx, cancel := context.WithCancel(e.effectiveCtx())
	snap, ok := e.bgTasks.Begin(BgKindStrmSync, title, 0, 0, true, cancel, map[string]any{
		"dry_run": reqCopy.DryRun,
		"source":  source,
	})
	if !ok {
		cancel()
		return nil, ErrMaintenanceBusy
	}

	e.RunBgTracked(func(_ context.Context) {
		defer cancel()
		res, syncErr := e.SyncStrm(taskCtx, reqCopy)
		status := BgTaskDone
		var errs []string
		msg := ""
		switch {
		case isCancelError(taskCtx, syncErr):
			status = BgTaskCancelled
			msg = "STRM 同步已手动停止"
		case syncErr != nil:
			status = BgTaskFailed
			errs = append(errs, syncErr.Error())
			msg = fmt.Sprintf("STRM 同步失败：%v", syncErr)
		case res != nil:
			prefix := "STRM 同步完成"
			if reqCopy.DryRun {
				prefix = "STRM 试运行完成"
			}
			msg = fmt.Sprintf("%s：新增 %d，更新 %d，未变 %d，清理 %d",
				prefix,
				res.Stats.Created,
				res.Stats.Updated,
				res.Stats.Unchanged,
				res.Stats.OrphansRemoved,
			)
			if res.Incomplete {
				msg += "（部分目录未完整扫描）"
			}
			if res.Stats.Errors > 0 {
				msg += fmt.Sprintf("，错误 %d", res.Stats.Errors)
			}
		default:
			msg = "STRM 同步完成"
		}
		e.bgTasks.Finish(BgKindStrmSync, status, msg, errs, func(s *BgTaskSnapshot) {
			if res != nil {
				s.Total = res.Stats.TotalVideos
				s.Done = res.Stats.TotalVideos
				s.Succeeded = res.Stats.Created + res.Stats.Updated + res.Stats.Unchanged
				s.Failed = res.Stats.Errors
				s.Skipped = res.Stats.SkippedCollisions
				if s.Meta == nil {
					s.Meta = make(map[string]any)
				}
				s.Meta["dry_run"] = reqCopy.DryRun
				s.Meta["source"] = source
				s.Meta["created"] = res.Stats.Created
				s.Meta["updated"] = res.Stats.Updated
				s.Meta["unchanged"] = res.Stats.Unchanged
				s.Meta["orphans_removed"] = res.Stats.OrphansRemoved
				s.Meta["incomplete"] = res.Incomplete
				s.Meta["total_videos"] = res.Stats.TotalVideos
			}
			s.Current = ""
		})
	})

	return &snap, nil
}

// SyncStrm runs a manual or scheduled STRM synchronization from local media DB index ("index")
// or remote/local storage scan ("storage"), serialized via WithMaintenanceLock and broadcasting SSE progress.
func (e *Engine) SyncStrm(ctx context.Context, req StrmSyncRequest) (*strm.SyncResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e == nil || e.db == nil {
		return nil, errors.New("database is nil")
	}

	source := strings.ToLower(strings.TrimSpace(req.Source))
	if source == "" {
		source = "index"
	}
	scope := formatStrmSyncScope(req)
	if source != "index" && source != "storage" {
		err := fmt.Errorf("不支持的 STRM 同步数据源: %q (仅支持 index 或 storage)", req.Source)
		e.logf("WARN", "strm", 0, "STRM 同步失败: source=%s dry_run=%t clean_orphans=%t scope=%s err=%v", source, req.DryRun, req.CleanOrphans, scope, err)
		return nil, err
	}

	var out *strm.SyncResult
	lockErr := e.WithMaintenanceTask(ctx, "strm_sync", "STRM 同步", true, func(ctx context.Context) error {
		cfg, err := e.db.LoadConfig(ctx)
		if err != nil {
			e.logf("ERROR", "strm", 0, "STRM 同步失败: source=%s dry_run=%t clean_orphans=%t scope=%s err=加载配置失败: %v", source, req.DryRun, req.CleanOrphans, scope, err)
			return err
		}
		if !cfg.Strm.Enabled {
			e.logf("WARN", "strm", 0, "STRM 同步跳过: source=%s dry_run=%t clean_orphans=%t scope=%s reason=STRM 功能未启用", source, req.DryRun, req.CleanOrphans, scope)
			return errors.New("STRM 功能未启用")
		}
		if source == "storage" && !strmStorageAuthConfigured(cfg) {
			e.logf("WARN", "strm", 0, "STRM 同步跳过: source=%s dry_run=%t clean_orphans=%t scope=%s reason=存储后端未配置完整", source, req.DryRun, req.CleanOrphans, scope)
			return ErrNotConfigured
		}

		started := time.Now()
		e.logf("INFO", "strm", 0, "开始 STRM 同步: source=%s dry_run=%t clean_orphans=%t scope=%s", source, req.DryRun, req.CleanOrphans, scope)

		var lastStatusPush time.Time
		lastProgressPhase := ""
		lastProgressCurrent := -1
		lastProgressTotal := -1
		svc := e.cloneStrmService(nil, func(p strm.SyncProgress) {
			if e.hub != nil {
				e.hub.Publish("strm_sync", p)
			}
			detail := strings.TrimSpace(p.Message)
			if detail == "" && strings.TrimSpace(p.Target) != "" {
				detail = "正在同步: " + strings.TrimSpace(p.Target)
			}
			if detail == "" {
				detail = "正在执行 STRM 同步 (" + source + ")"
			}
			e.bgTasks.Update(BgKindStrmSync, func(s *BgTaskSnapshot) {
				s.Total = p.Total
				s.Done = p.Current
				s.Current = strings.TrimSpace(p.Target)
				s.Message = detail
			})
			now := time.Now()
			scanTargetChanged := p.Phase == "scan" && (p.Current != lastProgressCurrent || p.Total != lastProgressTotal)
			if p.Phase != lastProgressPhase || scanTargetChanged || now.Sub(lastStatusPush) >= 250*time.Millisecond {
				lastProgressPhase = p.Phase
				lastProgressCurrent = p.Current
				lastProgressTotal = p.Total
				lastStatusPush = now
				stepCur, stepTotal := p.Current, p.Total
				if p.Phase == "scan" && stepTotal > 0 && stepCur > 0 {
					// Scan emits 1-based target index upon entering a root; report completed
					// roots so SystemStatus does not jump to 100% while traversing the last root.
					stepCur--
				}
				e.updateStepProgress("strm_sync", detail, stepCur, stepTotal)
			}
		})
		e.bgTasks.Update(BgKindStrmSync, func(s *BgTaskSnapshot) {
			s.Message = "开始 STRM 同步 (" + source + ")"
		})
		e.updateStepProgress("strm_sync", "开始 STRM 同步 ("+source+")", 0, 0)
		if e.hub != nil {
			e.hub.Publish("strm_sync", strm.SyncProgress{
				Phase:   "start",
				Current: 0,
				Total:   0,
				Message: "开始 STRM 同步 (" + source + ")",
			})
		}

		var (
			syncRes *strm.SyncResult
			syncErr error
		)
		if source == "index" {
			provider := &dbStrmIndexProvider{
				db:         e.db,
				cfg:        cfg,
				categoryID: strings.TrimSpace(req.CategoryID),
				targetDir:  strings.TrimSpace(req.TargetDir),
			}
			syncRes, syncErr = svc.SyncFromIndex(ctx, cfg, provider, req.DryRun)
			if syncErr == nil && syncRes != nil && req.CleanOrphans && !syncRes.Incomplete && ctx.Err() == nil {
				cleanIndexOrphanStrms(ctx, cfg, syncRes, provider.lastItems, req, req.DryRun)
			}
		} else {
			client, cErr := e.NewStorageClient(cfg)
			if cErr != nil {
				syncErr = cErr
			} else {
				defer closeIfCloser(client)
				pacer := e.newStrmReadScanPacer(cfg, req.DryRun)
				cleanOpt := req.CleanOrphans
				syncRes, syncErr = svc.SyncFromStorage(ctx, cfg, client, pacer, strm.SyncStorageOptions{
					TargetDir:    strings.TrimSpace(req.TargetDir),
					CategoryID:   strings.TrimSpace(req.CategoryID),
					ExtraDirID:   strings.TrimSpace(req.ExtraDirID),
					CleanOrphans: &cleanOpt,
				}, req.DryRun)
			}
		}

		durMs := time.Since(started).Milliseconds()
		if syncErr == nil && ctx.Err() != nil {
			syncErr = ctx.Err()
		}
		if syncErr != nil {
			if isCancelError(ctx, syncErr) {
				e.logf("WARN", "strm", 0, "STRM 同步已手动中止: source=%s dry_run=%t clean_orphans=%t scope=%s duration_ms=%d", source, req.DryRun, req.CleanOrphans, scope, durMs)
				if e.hub != nil {
					e.hub.Publish("strm_sync", strm.SyncProgress{
						Phase:   "cancelled",
						Message: "STRM 同步已手动中止",
					})
				}
				return context.Canceled
			}
			e.logf("ERROR", "strm", 0, "STRM 同步失败: source=%s dry_run=%t clean_orphans=%t scope=%s duration_ms=%d err=%v", source, req.DryRun, req.CleanOrphans, scope, durMs, syncErr)
			if e.hub != nil {
				e.hub.Publish("strm_sync", strm.SyncProgress{
					Phase:   "error",
					Message: syncErr.Error(),
				})
			}
			if !req.DryRun {
				e.saveStrmLastSync(ctx, StrmLastSyncSummary{
					Source:     source,
					FinishedAt: e.nowFn().Unix(),
					DurationMs: durMs,
					Error:      syncErr.Error(),
				})
			}
			return syncErr
		}

		out = syncRes
		e.logf(
			"INFO",
			"strm",
			0,
			"STRM 同步完成: source=%s dry_run=%t clean_orphans=%t scope=%s total=%d created=%d updated=%d unchanged=%d removed=%d collisions=%d errors=%d incomplete=%t duration_ms=%d",
			source,
			req.DryRun,
			req.CleanOrphans,
			scope,
			syncRes.Stats.TotalVideos,
			syncRes.Stats.Created,
			syncRes.Stats.Updated,
			syncRes.Stats.Unchanged,
			syncRes.Stats.OrphansRemoved,
			syncRes.Stats.SkippedCollisions,
			syncRes.Stats.Errors,
			syncRes.Incomplete,
			durMs,
		)
		if e.hub != nil {
			e.hub.Publish("strm_sync", strm.SyncProgress{
				Phase:   "done",
				Current: syncRes.Stats.TotalVideos,
				Total:   syncRes.Stats.TotalVideos,
				Message: fmt.Sprintf("同步完成: 新增 %d, 更新 %d, 未变 %d, 清理 %d", syncRes.Stats.Created, syncRes.Stats.Updated, syncRes.Stats.Unchanged, syncRes.Stats.OrphansRemoved),
			})
		}
		if !req.DryRun {
			e.saveStrmLastSync(ctx, StrmLastSyncSummary{
				Source:     source,
				FinishedAt: e.nowFn().Unix(),
				Created:    syncRes.Stats.Created,
				Updated:    syncRes.Stats.Updated,
				Unchanged:  syncRes.Stats.Unchanged,
				Removed:    syncRes.Stats.OrphansRemoved,
				Collisions: syncRes.Stats.SkippedCollisions,
				Errors:     syncRes.Stats.Errors,
				DurationMs: durMs,
				Incomplete: syncRes.Incomplete,
			})
		}
		return nil
	})
	if lockErr != nil {
		if errors.Is(lockErr, ErrMaintenanceBusy) {
			e.logf("WARN", "strm", 0, "STRM 同步跳过: source=%s dry_run=%t clean_orphans=%t scope=%s err=%v", source, req.DryRun, req.CleanOrphans, scope, lockErr)
		}
		return nil, lockErr
	}
	return out, nil
}

type dbStrmIndexProvider struct {
	db         *db.DB
	cfg        config.AppConfig
	categoryID string
	targetDir  string

	lastItems []strm.IndexItemRecord
}

func (p *dbStrmIndexProvider) ListIndexItems(ctx context.Context) ([]strm.IndexItemRecord, error) {
	if p == nil || p.db == nil {
		return nil, errors.New("database is nil")
	}
	roots, rErr := p.db.ListLibraryRoots(ctx, "", "")
	if rErr != nil {
		return nil, rErr
	}
	rootsByID := make(map[int64]db.LibraryRoot, len(roots))
	for _, rt := range roots {
		rootsByID[rt.ID] = rt
	}

	normFilterDir := normalizeDisplaySlash(p.targetDir)
	catFilter := strings.ToLower(strings.TrimSpace(p.categoryID))

	const pageSize = 200
	var records []strm.IndexItemRecord
	fetched := 0
	for page := 1; ; page++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		items, total, qErr := p.db.QueryMediaItems(ctx, db.MediaFilter{
			CategoryID: catFilter,
			Page:       page,
			PageSize:   pageSize,
		})
		if qErr != nil {
			return nil, qErr
		}
		if len(items) == 0 {
			break
		}
		fetched += len(items)
		for _, item := range items {
			catID := strings.TrimSpace(item.CategoryID)
			if catFilter != "" && !strings.EqualFold(catID, catFilter) {
				continue
			}
			if storage.HasVirtualSearchPathSegment(item.TargetDir) {
				continue
			}
			normTarget := normalizeDisplaySlash(item.TargetDir)
			if normFilterDir != "" && normFilterDir != "/" {
				if normTarget != normFilterDir && !strings.HasPrefix(normTarget, normFilterDir+"/") {
					continue
				}
			}

			backend := p.cfg.Backend
			relDir := deriveCategoryMatchedRelDir(p.cfg, catID, item.TargetDir)
			if rt, ok := rootsByID[item.RootID]; ok {
				if strings.TrimSpace(rt.Backend) != "" {
					backend = rt.Backend
				}
				if relDir == "" && strings.TrimSpace(rt.RootPath) != "" {
					relDir = relPathUnderLib(item.TargetDir, rt.RootPath)
				}
			}
			if relDir == "" {
				relDir = deriveMediaItemRelDir(p.cfg, catID, item.TargetDir)
			}

			files, fErr := p.db.ListMediaFiles(ctx, item.ID)
			if fErr != nil || len(files) == 0 {
				continue
			}
			var subOrder []string
			bySub := make(map[string][]strm.SyncVideoInput)
			for _, f := range files {
				normName := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(f.FileName), `\`, "/"), "/")
				if f.Kind == "strm" || strings.EqualFold(path.Ext(normName), ".strm") {
					continue
				}
				if f.Kind != "video" && !cleaner.IsVideo(normName) {
					continue
				}
				sub := ""
				baseName := normName
				if slash := strings.LastIndex(normName, "/"); slash >= 0 {
					sub = cleanMoveSubDir(normName[:slash])
					baseName = normName[slash+1:]
				}
				if baseName == "" {
					continue
				}
				cloudPath := firstNonEmpty(f.FilePath, joinBackendChildPath(item.TargetDir, normName))
				if _, exists := bySub[sub]; !exists {
					subOrder = append(subOrder, sub)
				}
				bySub[sub] = append(bySub[sub], strm.SyncVideoInput{
					CloudFilePath: cloudPath,
					FileID:        firstNonEmpty(f.StorageFileID, cloudPath),
					PickCode:      f.PickCode,
					FileName:      baseName,
					Size:          f.Size,
					Mtime:         f.Mtime,
				})
			}
			for _, sub := range subOrder {
				vids := bySub[sub]
				if len(vids) == 0 {
					continue
				}
				recCloudDir := item.TargetDir
				recRelDir := relDir
				if sub != "" {
					recCloudDir = joinDisplayPath(item.TargetDir, sub)
					recRelDir = joinRelSubDir(relDir, sub)
				}
				records = append(records, strm.IndexItemRecord{
					ItemID:         item.ID,
					CategoryID:     catID,
					CloudTargetDir: recCloudDir,
					RelDir:         recRelDir,
					Backend:        backend,
					Videos:         vids,
				})
			}
		}
		if fetched >= total {
			break
		}
	}
	p.lastItems = records
	return records, nil
}

func deriveCategoryMatchedRelDir(cfg config.AppConfig, categoryID, targetDir string) string {
	libRaw := strings.TrimSpace(cfg.CategoryLibraryDir(categoryID))
	if libRaw == "" {
		switch strings.ToLower(strings.TrimSpace(categoryID)) {
		case mediaTypeCN:
			libRaw = cfg.CnLibrary
		case mediaTypeJAV:
			libRaw = cfg.JavLibrary
		}
	}
	if libRaw != "" {
		normLib := normalizeDisplaySlash(libRaw)
		normTarget := normalizeDisplaySlash(targetDir)
		if normLib != "" && strings.HasPrefix(normTarget, normLib+"/") {
			return strings.Trim(strings.TrimPrefix(normTarget, normLib+"/"), "/")
		}
	}
	return ""
}

func deriveMediaItemRelDir(cfg config.AppConfig, categoryID, targetDir string) string {
	if matched := deriveCategoryMatchedRelDir(cfg, categoryID, targetDir); matched != "" {
		return matched
	}
	normTarget := normalizeDisplaySlash(targetDir)
	if normTarget != "" && normTarget != "/" {
		return path.Base(normTarget)
	}
	return ""
}

func cleanIndexOrphanStrms(ctx context.Context, cfg config.AppConfig, res *strm.SyncResult, items []strm.IndexItemRecord, req StrmSyncRequest, dryRun bool) {
	if res == nil {
		return
	}
	outputRoot := strings.TrimSpace(res.OutputRoot)
	if outputRoot == "" {
		var err error
		outputRoot, err = strm.ResolveOutputRoot(cfg)
		if err != nil {
			return
		}
	}

	var cands []strm.VideoCandidate
	for _, it := range items {
		localDir, err := strm.ResolveLocalDir(cfg, it.CategoryID, it.CloudTargetDir, it.RelDir)
		if err != nil {
			continue
		}
		for _, v := range it.Videos {
			name := strm.StrmFileNameForVideo(v.FileName)
			if name == "" {
				continue
			}
			cands = append(cands, strm.VideoCandidate{
				CategoryID:     it.CategoryID,
				CloudTargetDir: it.CloudTargetDir,
				RelDir:         it.RelDir,
				CloudFilePath:  v.CloudFilePath,
				FileID:         v.FileID,
				PickCode:       v.PickCode,
				FileName:       v.FileName,
				Size:           v.Size,
				Mtime:          v.Mtime,
				Backend:        it.Backend,
				LocalDir:       localDir,
				TargetStrmPath: filepath.Join(localDir, name),
			})
		}
	}
	winners, _ := strm.ResolveStrmCollisions(cands)
	expected := make(map[string]struct{}, len(winners))
	for _, w := range winners {
		expected[normalizeStrmFSKey(w.TargetStrmPath)] = struct{}{}
	}

	var scopeDirs []string
	seenScope := make(map[string]struct{})
	addScope := func(d string) {
		trimmed := strings.TrimSpace(d)
		if trimmed == "" {
			return
		}
		k := normalizeStrmFSKey(trimmed)
		if _, ok := seenScope[k]; !ok {
			seenScope[k] = struct{}{}
			scopeDirs = append(scopeDirs, trimmed)
		}
	}

	switch {
	case strings.TrimSpace(req.TargetDir) != "":
		matched := matchCloudTargetMeta(cfg, req.TargetDir)
		if matched.isExtra {
			addScope(matched.localDir(outputRoot))
		} else if d, err := strm.ResolveLocalDir(cfg, matched.categoryID, req.TargetDir, matched.relDir); err == nil {
			addScope(d)
		}
	case strings.TrimSpace(req.CategoryID) != "":
		if cat, ok := cfg.CategoryByID(req.CategoryID); ok && strings.TrimSpace(cat.LibraryDir) != "" {
			if d, err := strm.ResolveLocalDir(cfg, cat.ID, cat.LibraryDir, ""); err == nil {
				addScope(d)
			}
		}
	default:
		for _, cat := range cfg.EnabledCategories() {
			if strings.TrimSpace(cat.LibraryDir) == "" {
				continue
			}
			if d, err := strm.ResolveLocalDir(cfg, cat.ID, cat.LibraryDir, ""); err == nil {
				addScope(d)
			}
		}
		if len(scopeDirs) == 0 && len(cfg.Strm.ExtraSyncDirs) == 0 {
			addScope(outputRoot)
		}
	}

	absOut, err := filepath.Abs(outputRoot)
	if err != nil {
		return
	}
	absOut = filepath.Clean(absOut)

	// Protect all configured ExtraSyncDirs so index-based orphan cleanup never deletes
	// .strm files managed by extra cloud sync directories.
	var protectedExtraDirs []string
	for _, extra := range cfg.Strm.ExtraSyncDirs {
		sub := strings.TrimSpace(extra.LocalSubdir)
		if sub == "" && strings.TrimSpace(extra.CloudDir) != "" {
			normCloud := normalizeDisplaySlash(extra.CloudDir)
			if normCloud != "" && normCloud != "/" {
				sub = path.Base(normCloud)
			}
		}
		if sub == "" {
			continue
		}
		if extraDir, dErr := strm.ResolveExtraDirLocalPath(outputRoot, sub, ""); dErr == nil && strings.TrimSpace(extraDir) != "" {
			protectedExtraDirs = append(protectedExtraDirs, filepath.Clean(extraDir))
		}
	}
	isProtectedExtraPath := func(p string) bool {
		if len(protectedExtraDirs) == 0 {
			return false
		}
		key := normalizeStrmFSKey(p)
		for _, extraDir := range protectedExtraDirs {
			if key == normalizeStrmFSKey(extraDir) || isPathStrictlyInside(extraDir, p) {
				return true
			}
		}
		return false
	}

	if len(scopeDirs) == 0 && strings.TrimSpace(req.TargetDir) == "" && strings.TrimSpace(req.CategoryID) == "" {
		addScope(outputRoot)
	}

	for _, scopeDir := range scopeDirs {
		if ctx.Err() != nil {
			res.Incomplete = true
			return
		}
		if isProtectedExtraPath(scopeDir) {
			continue
		}
		st, statErr := os.Stat(scopeDir)
		if statErr != nil || !st.IsDir() {
			continue
		}
		var subdirs []string
		_ = filepath.WalkDir(scopeDir, func(p string, d fs.DirEntry, wErr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if wErr != nil {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if isProtectedExtraPath(p) {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				if normalizeStrmFSKey(p) != normalizeStrmFSKey(absOut) && normalizeStrmFSKey(p) != normalizeStrmFSKey(scopeDir) && isPathStrictlyInside(absOut, p) {
					subdirs = append(subdirs, p)
				}
				return nil
			}
			if !strings.EqualFold(filepath.Ext(d.Name()), ".strm") {
				return nil
			}
			if _, ok := expected[normalizeStrmFSKey(p)]; ok {
				return nil
			}
			if dryRun {
				res.Stats.OrphansRemoved++
				return nil
			}
			if rmErr := os.Remove(p); rmErr == nil {
				res.Stats.OrphansRemoved++
			}
			return nil
		})
		if !dryRun && len(subdirs) > 0 {
			sort.Slice(subdirs, func(i, j int) bool { return len(subdirs[i]) > len(subdirs[j]) })
			for _, dir := range subdirs {
				if !isPathStrictlyInside(absOut, dir) || isProtectedExtraPath(dir) {
					continue
				}
				if os.Remove(dir) == nil {
					res.Stats.EmptyDirsRemoved++
				}
			}
		}
	}
}

type cloudTargetMatch struct {
	isExtra     bool
	categoryID  string
	relDir      string
	extraSubdir string
	extraSuffix string
}

func (m cloudTargetMatch) localDir(outputRoot string) string {
	if !m.isExtra {
		return ""
	}
	d, err := strm.ResolveExtraDirLocalPath(outputRoot, m.extraSubdir, m.extraSuffix)
	if err != nil {
		return ""
	}
	return d
}

func matchCloudTargetMeta(cfg config.AppConfig, cloudDir string) cloudTargetMatch {
	normDir := normalizeDisplaySlash(cloudDir)
	if normDir == "" {
		return cloudTargetMatch{}
	}

	var (
		bestCat       *config.CategoryConfig
		bestCatPrefix string
		bestCatSuffix string
	)
	for _, cat := range cfg.EffectiveCategories() {
		lib := normalizeDisplaySlash(cat.LibraryDir)
		if lib == "" {
			continue
		}
		if suffix, ok := matchNormalizedCloudPrefix(normDir, lib); ok {
			if bestCat == nil || len(lib) > len(bestCatPrefix) {
				c := cat
				bestCat = &c
				bestCatPrefix = lib
				bestCatSuffix = suffix
			}
		}
	}

	var (
		bestExtra       *config.StrmExtraSyncDir
		bestExtraPrefix string
		bestExtraSuffix string
	)
	for _, extra := range cfg.Strm.ExtraSyncDirs {
		if !extra.Enabled || strings.TrimSpace(extra.CloudDir) == "" {
			continue
		}
		normExtra := normalizeDisplaySlash(extra.CloudDir)
		if normExtra == "" {
			continue
		}
		if suffix, ok := matchNormalizedCloudPrefix(normDir, normExtra); ok {
			if bestExtra == nil || len(normExtra) > len(bestExtraPrefix) {
				ex := extra
				bestExtra = &ex
				bestExtraPrefix = normExtra
				bestExtraSuffix = suffix
			}
		}
	}

	if bestExtra != nil && (bestCat == nil || len(bestExtraPrefix) > len(bestCatPrefix)) {
		sub := strings.TrimSpace(bestExtra.LocalSubdir)
		if sub == "" {
			sub = path.Base(bestExtraPrefix)
		}
		return cloudTargetMatch{
			isExtra:     true,
			extraSubdir: sub,
			extraSuffix: bestExtraSuffix,
		}
	}
	if bestCat != nil {
		return cloudTargetMatch{
			categoryID: bestCat.ID,
			relDir:     bestCatSuffix,
		}
	}
	return cloudTargetMatch{
		relDir: strings.TrimLeft(normDir, "/"),
	}
}

func matchNormalizedCloudPrefix(fullPath, prefix string) (string, bool) {
	if fullPath == "" || prefix == "" {
		return "", false
	}
	if prefix == "/" {
		if strings.HasPrefix(fullPath, "/") {
			return strings.TrimPrefix(fullPath, "/"), true
		}
		return "", false
	}
	if fullPath == prefix {
		return "", true
	}
	if strings.HasPrefix(fullPath, prefix+"/") {
		return strings.TrimPrefix(fullPath, prefix+"/"), true
	}
	return "", false
}

// TriggerStrmWebhook processes incremental OpenAPI STRM notifications for file, batch_files, or directory_scan.
func (e *Engine) TriggerStrmWebhook(ctx context.Context, req StrmWebhookRequest) (*StrmWebhookResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e == nil || e.db == nil {
		return nil, errors.New("database is nil")
	}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		switch {
		case len(req.Items) > 0:
			action = "batch_files"
		case strings.TrimSpace(req.DirectoryPath) != "":
			action = "directory_scan"
		default:
			action = "file"
		}
	}

	switch action {
	case "directory_scan":
		dirPath := strings.TrimSpace(req.DirectoryPath)
		if dirPath == "" {
			dirPath = strings.TrimSpace(req.Path)
		}
		if dirPath == "" {
			return nil, errors.New("directory_scan 必须提供 directory_path")
		}
		cfg, err := e.db.LoadConfig(ctx)
		if err != nil {
			return nil, err
		}
		matched := matchCloudTargetMeta(cfg, dirPath)
		syncRes, err := e.SyncStrm(ctx, StrmSyncRequest{
			Source:       "storage",
			DryRun:       req.DryRun,
			CleanOrphans: false,
			TargetDir:    dirPath,
			CategoryID:   matched.categoryID,
		})
		if err != nil {
			return nil, err
		}
		out := &StrmWebhookResult{
			OK:         syncRes.Stats.Errors == 0 && !syncRes.Incomplete,
			Action:     action,
			DryRun:     req.DryRun,
			Created:    syncRes.Stats.Created,
			Updated:    syncRes.Stats.Updated,
			Unchanged:  syncRes.Stats.Unchanged,
			Collisions: syncRes.Stats.SkippedCollisions,
			Errors:     syncRes.Stats.Errors,
			Warnings:   syncRes.Warnings,
			SyncResult: syncRes,
		}
		if !req.DryRun && (syncRes.Stats.Created > 0 || syncRes.Stats.Updated > 0) {
			out.EmbyRefresh = []string{dirPath}
			e.scheduleEmbyPathRefresh(cfg, out.EmbyRefresh)
		}
		return out, nil

	case "file", "batch_files":
		rawItems := req.Items
		if action == "file" {
			rawItems = []StrmWebhookItem{{
				Path:     req.Path,
				FileName: req.FileName,
				FileID:   req.FileID,
				PickCode: req.PickCode,
				Size:     req.Size,
				Mtime:    req.Mtime,
			}}
		}
		if len(rawItems) == 0 {
			return nil, errors.New("Webhook 文件列表不能为空")
		}

		var (
			out         *StrmWebhookResult
			cfgCopy     config.AppConfig
			refreshDirs []string
		)
		lockErr := e.WithMaintenanceLock(func() error {
			cfg, err := e.db.LoadConfig(ctx)
			if err != nil {
				return err
			}
			if !cfg.Strm.Enabled {
				return errors.New("STRM 功能未启用")
			}
			cfgCopy = cfg

			type groupKey struct {
				dir string
			}
			type webhookGroup struct {
				cloudDir string
				matched  cloudTargetMatch
				videos   []strm.SyncVideoInput
				subs     []strm.SubtitleCandidate
			}
			var order []string
			groups := make(map[string]*webhookGroup)
			res := &StrmWebhookResult{
				OK:     true,
				Action: action,
				DryRun: req.DryRun,
			}

			for _, item := range rawItems {
				cloudFilePath, cloudDir, fileName := splitWebhookItemPath(item.Path, item.FileName)
				if cloudFilePath == "" || fileName == "" {
					res.Errors++
					res.Warnings = append(res.Warnings, "跳过缺少路径或文件名的 Webhook 条目")
					continue
				}
				if cleaner.IsVideo(fileName) {
					key := normalizeDisplaySlash(cloudDir)
					grp, ok := groups[key]
					if !ok {
						grp = &webhookGroup{
							cloudDir: cloudDir,
							matched:  matchCloudTargetMeta(cfg, cloudDir),
						}
						groups[key] = grp
						order = append(order, key)
					}
					grp.videos = append(grp.videos, strm.SyncVideoInput{
						CloudFilePath: cloudFilePath,
						FileID:        firstNonEmpty(item.FileID, cloudFilePath),
						PickCode:      strings.TrimSpace(item.PickCode),
						FileName:      fileName,
						Size:          item.Size,
						Mtime:         item.Mtime,
					})
				} else if strm.IsSubtitle(fileName) {
					key := normalizeDisplaySlash(cloudDir)
					grp, ok := groups[key]
					if !ok {
						grp = &webhookGroup{
							cloudDir: cloudDir,
							matched:  matchCloudTargetMeta(cfg, cloudDir),
						}
						groups[key] = grp
						order = append(order, key)
					}
					grp.subs = append(grp.subs, strm.SubtitleCandidate{
						FileID:   firstNonEmpty(item.FileID, cloudFilePath),
						FileName: fileName,
						Size:     item.Size,
						Mtime:    item.Mtime,
					})
				} else {
					res.Items = append(res.Items, StrmWebhookItemResult{
						CloudPath: cloudFilePath,
						Skipped:   true,
						Warning:   "非视频/字幕文件已忽略",
					})
				}
			}

			var client storage.Client
			hasSubtitles := false
			for _, key := range order {
				if len(groups[key].subs) > 0 {
					hasSubtitles = true
					break
				}
			}
			if cfg.Strm.SyncSubtitles && hasSubtitles {
				c, cErr := e.NewStorageClient(cfg)
				if cErr != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("初始化存储客户端失败，字幕同步已跳过: %v", cErr))
				} else {
					client = c
					defer closeIfCloser(client)
				}
			}

			svc := e.cloneStrmService(nil, nil)
			seenRefresh := make(map[string]struct{})
			for _, key := range order {
				grp := groups[key]
				if len(grp.videos) == 0 && !(cfg.Strm.SyncSubtitles && len(grp.subs) > 0) {
					continue
				}
				relDir := grp.matched.relDir
				categoryID := grp.matched.categoryID
				if grp.matched.isExtra {
					categoryID = ""
					if grp.matched.extraSuffix != "" {
						relDir = grp.matched.extraSubdir + "/" + grp.matched.extraSuffix
					} else {
						relDir = grp.matched.extraSubdir
					}
				}
				syncRes, sErr := svc.SyncItem(ctx, cfg, client, strm.SyncItemInput{
					CategoryID:     categoryID,
					CloudTargetDir: grp.cloudDir,
					RelDir:         relDir,
					Backend:        cfg.Backend,
					Videos:         grp.videos,
					Subtitles:      grp.subs,
				}, req.DryRun)
				if sErr != nil {
					res.Errors++
					res.OK = false
					res.Warnings = append(res.Warnings, fmt.Sprintf("目录 %s STRM 处理失败: %v", grp.cloudDir, sErr))
					continue
				}
				res.Created += syncRes.Stats.Created
				res.Updated += syncRes.Stats.Updated
				res.Unchanged += syncRes.Stats.Unchanged
				res.Collisions += syncRes.Stats.SkippedCollisions
				res.Errors += syncRes.Stats.Errors
				res.Warnings = append(res.Warnings, syncRes.Warnings...)

				for _, v := range grp.videos {
					prevReq := strm.PreviewRequest{
						CategoryID:     categoryID,
						CloudTargetDir: grp.cloudDir,
						RelDir:         relDir,
						Backend:        cfg.Backend,
						CloudFilePath:  v.CloudFilePath,
						FileID:         v.FileID,
						PickCode:       v.PickCode,
						FileName:       v.FileName,
					}
					if grp.matched.isExtra {
						prevReq.ExtraSubdir = grp.matched.extraSubdir
						prevReq.ExtraRelSubDir = grp.matched.extraSuffix
					}
					prev, _ := strm.Preview(cfg, prevReq)
					localPath := ""
					if prev != nil {
						localPath = prev.TargetStrmPath
					}
					res.Items = append(res.Items, StrmWebhookItemResult{
						CloudPath:     v.CloudFilePath,
						LocalStrmPath: localPath,
					})
				}

				if !req.DryRun && (syncRes.Stats.Created > 0 || syncRes.Stats.Updated > 0) {
					if _, seen := seenRefresh[key]; !seen {
						seenRefresh[key] = struct{}{}
						refreshDirs = append(refreshDirs, grp.cloudDir)
					}
				}
			}
			if res.Errors > 0 {
				res.OK = false
			}
			out = res
			return nil
		})
		if lockErr != nil {
			return nil, lockErr
		}
		if !req.DryRun && len(refreshDirs) > 0 {
			out.EmbyRefresh = refreshDirs
			e.scheduleEmbyPathRefresh(cfgCopy, refreshDirs)
		}
		return out, nil

	default:
		return nil, fmt.Errorf("不支持的 STRM webhook action: %q", req.Action)
	}
}

func splitWebhookItemPath(rawPath, rawName string) (cloudFilePath, cloudDir, fileName string) {
	p := normalizeDisplaySlash(rawPath)
	n := strings.TrimSpace(rawName)
	switch {
	case p == "" && n == "":
		return "", "", ""
	case p == "":
		return n, "", n
	case n == "":
		dir := path.Dir(p)
		if dir == "." {
			dir = ""
		}
		return p, dir, path.Base(p)
	default:
		if strings.EqualFold(path.Base(p), n) {
			dir := path.Dir(p)
			if dir == "." {
				dir = ""
			}
			return p, dir, n
		}
		return joinBackendChildPath(p, n), p, n
	}
}

// strmSyncLoop periodically checks whether a scheduled STRM sync is due.
func (e *Engine) strmSyncLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.maybeRunScheduledStrmSync(ctx)
		}
	}
}

func strmStorageAuthConfigured(cfg config.AppConfig) bool {
	backend := strings.ToLower(strings.TrimSpace(cfg.Backend))
	if backend == "" {
		backend = config.BackendCD2
	}
	switch backend {
	case config.Backend115:
		return strings.TrimSpace(cfg.Cookies115) != ""
	case config.BackendCD2:
		return strings.TrimSpace(cfg.Cd2Address) != "" && strings.TrimSpace(cfg.Cd2Token) != ""
	case config.BackendLocal:
		return strings.TrimSpace(cfg.LocalRoot) != ""
	default:
		return false
	}
}

func (e *Engine) maybeRunScheduledStrmSync(ctx context.Context) {
	if e == nil || e.db == nil || ctx.Err() != nil {
		return
	}
	cfg, err := e.db.LoadConfig(ctx)
	if err != nil || !cfg.Strm.Enabled || !cfg.Strm.ScheduleEnabled || e.IsRunning() {
		return
	}
	source := strings.ToLower(strings.TrimSpace(cfg.Strm.ScheduleSource))
	if source != config.StrmScheduleSourceStorage {
		source = config.StrmScheduleSourceIndex
	}
	if source == config.StrmScheduleSourceStorage && !strmStorageAuthConfigured(cfg) {
		return
	}

	now := e.nowFn()
	e.stateMu.RLock()
	lastErrAt := e.lastStrmSyncErrAt
	e.stateMu.RUnlock()
	if !lastErrAt.IsZero() && now.Sub(lastErrAt) < bgErrorCooldown {
		return
	}

	intervalMin := cfg.Strm.ScheduleMinutes
	if intervalMin < minStrmScheduleMinutes {
		intervalMin = minStrmScheduleMinutes
	}
	if rawLast, found, kErr := e.db.GetKV(ctx, kvStrmSchedLastAt); kErr == nil && found && strings.TrimSpace(rawLast) != "" {
		if sec, pErr := strconv.ParseInt(strings.TrimSpace(rawLast), 10, 64); pErr == nil && sec > 0 {
			if now.Sub(time.Unix(sec, 0)) < time.Duration(intervalMin)*time.Minute {
				return
			}
		}
	}

	req := StrmSyncRequest{
		Source:       source,
		DryRun:       false,
		CleanOrphans: cfg.Strm.CleanOrphans,
	}
	if source == config.StrmScheduleSourceStorage {
		req.TargetDir = strings.TrimSpace(cfg.Strm.ScheduleTargetDir)
	}
	res, syncErr := e.SyncStrm(ctx, req)
	if syncErr != nil {
		if errors.Is(syncErr, ErrMaintenanceBusy) {
			return
		}
		nowDone := e.nowFn()
		e.stateMu.Lock()
		e.lastStrmSyncErrAt = nowDone
		e.stateMu.Unlock()
		if errors.Is(syncErr, context.Canceled) {
			// Skip the remainder of the current schedule period so manual cancel does not re-trigger shortly after.
			_ = e.db.SetKV(context.Background(), kvStrmSchedLastAt, strconv.FormatInt(nowDone.Unix(), 10))
			e.logf("INFO", "strm", 0, "定时 STRM 同步已手动中止，将在下个周期再执行")
			return
		}
		e.logf("WARN", "strm", 0, "定时 STRM 同步失败: %v", syncErr)
		return
	}
	e.stateMu.Lock()
	e.lastStrmSyncErrAt = time.Time{}
	e.stateMu.Unlock()
	_ = e.db.SetKV(ctx, kvStrmSchedLastAt, strconv.FormatInt(e.nowFn().Unix(), 10))
	if res != nil {
		e.logf("INFO", "strm", 0, "定时 STRM 同步完成 (%s): 新增 %d, 更新 %d, 未变 %d, 清理 %d", source, res.Stats.Created, res.Stats.Updated, res.Stats.Unchanged, res.Stats.OrphansRemoved)
	}
}

func (e *Engine) syncIngestedStrm(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	plan *resourcePlan,
	execRes execStorageResult,
	hist *db.HistoryItem,
	runID int64,
) {
	if e == nil || plan == nil || hist == nil || hist.DryRun {
		return
	}
	if !cfg.Strm.Enabled || !cfg.Strm.SyncOnIngest {
		return
	}
	if strings.TrimSpace(cfg.EffectiveStrmOutputRoot()) == "" {
		return
	}

	type strmSubGroup struct {
		subDir string
		videos []strm.SyncVideoInput
		subs   []strm.SubtitleCandidate
	}
	var groupOrder []string
	groups := make(map[string]*strmSubGroup)
	for i, m := range plan.Moves {
		name := strings.TrimSpace(m.TargetName)
		if name == "" {
			name = strings.TrimSpace(m.Source.Name)
		}
		if name == "" {
			continue
		}
		sub := cleanMoveSubDir(m.SubDir)
		g := groups[sub]
		if g == nil {
			g = &strmSubGroup{subDir: sub}
			groups[sub] = g
			groupOrder = append(groupOrder, sub)
		}
		postID := ""
		if execRes.MovedFileIDs != nil {
			postID = execRes.MovedFileIDs[i]
		}
		fileID := firstNonEmpty(postID, m.Source.ID)
		cloudDir := plan.TargetDir
		if sub != "" {
			cloudDir = joinDisplayPath(plan.TargetDir, sub)
		}
		if cleaner.IsVideo(name) {
			g.videos = append(g.videos, strm.SyncVideoInput{
				CloudFilePath: joinBackendChildPath(cloudDir, name),
				FileID:        fileID,
				PickCode:      m.Source.PickCode,
				FileName:      name,
				Size:          m.Source.Size,
				Mtime:         m.Source.Mtime,
			})
		} else if strm.IsSubtitle(name) {
			g.subs = append(g.subs, strm.SubtitleCandidate{
				FileID:   fileID,
				FileName: name,
				Size:     m.Source.Size,
				Mtime:    m.Source.Mtime,
			})
		}
	}

	svc := e.cloneStrmService(func(root, targetPath string, data []byte) {
		cover.RecordLocalArtifact(ctx, root, targetPath, data)
	}, nil)

	backend := effectiveBackendName(cfg, client)
	var totalCreated, totalUpdated, totalSubs int
	for _, sub := range groupOrder {
		g := groups[sub]
		if len(g.videos) == 0 {
			continue
		}
		cloudDir := plan.TargetDir
		relDir := plan.RelDir
		if sub != "" {
			cloudDir = joinDisplayPath(plan.TargetDir, sub)
			relDir = joinRelSubDir(plan.RelDir, sub)
		}
		res, err := svc.SyncItem(ctx, cfg, client, strm.SyncItemInput{
			CategoryID:     plan.MediaType,
			CloudTargetDir: cloudDir,
			RelDir:         relDir,
			Backend:        backend,
			Videos:         g.videos,
			Subtitles:      g.subs,
		}, false)
		if err != nil {
			e.logf("WARN", "strm", runID, "入库自动生成 STRM 失败 (%s): %v", relDir, err)
			continue
		}
		for _, w := range res.Warnings {
			e.logf("WARN", "strm", runID, "STRM (%s): %s", relDir, w)
		}
		totalCreated += res.Stats.Created
		totalUpdated += res.Stats.Updated
		totalSubs += res.Stats.SubtitlesCreated
	}
	if totalCreated > 0 || totalUpdated > 0 || totalSubs > 0 {
		e.logf("INFO", "strm", runID, "入库 STRM 同步完成 (%s): 新增 %d, 更新 %d, 字幕 %d", plan.RelDir, totalCreated, totalUpdated, totalSubs)
	}
}

func (e *Engine) syncStrmAfterReplacementExecute(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	categoryID, targetDir string,
	res *replacement.Result,
) {
	if e == nil || res == nil || !cfg.Strm.Enabled || !cfg.Strm.SyncOnLifecycle {
		return
	}
	if strings.TrimSpace(cfg.EffectiveStrmOutputRoot()) == "" {
		return
	}

	var oldVideoNames []string
	var oldSubNames []string
	for _, m := range res.Moves {
		if m.Action != replacement.ActionRecycle {
			continue
		}
		if m.Kind == replacement.KindVideo || cleaner.IsVideo(m.Name) {
			oldVideoNames = append(oldVideoNames, firstNonEmpty(m.OrigName, m.Name))
		} else if strm.IsSubtitle(m.Name) {
			oldSubNames = append(oldSubNames, firstNonEmpty(m.OrigName, m.Name))
		}
	}
	var newVideos []strm.SyncVideoInput
	var newSubs []strm.SubtitleCandidate
	for _, f := range res.InstalledFiles {
		if f.Kind == replacement.KindVideo || cleaner.IsVideo(f.Name) {
			newVideos = append(newVideos, strm.SyncVideoInput{
				CloudFilePath: firstNonEmpty(f.Path, joinBackendChildPath(targetDir, f.Name)),
				FileID:        firstNonEmpty(f.FileID, f.Path),
				PickCode:      f.PickCode,
				FileName:      f.Name,
				Size:          f.Size,
				Mtime:         f.Mtime,
			})
		} else if strm.IsSubtitle(f.Name) {
			newSubs = append(newSubs, strm.SubtitleCandidate{
				FileID:   firstNonEmpty(f.FileID, f.Path),
				FileName: f.Name,
				Size:     f.Size,
				Mtime:    f.Mtime,
			})
		}
	}
	if len(oldVideoNames) == 0 && len(newVideos) == 0 {
		return
	}
	_ = oldSubNames

	relDir := deriveMediaItemRelDir(cfg, categoryID, targetDir)
	svc := e.cloneStrmService(nil, nil)
	if _, err := svc.RenameOrRewriteItem(ctx, cfg, client, strm.RenameItemInput{
		CategoryID:    categoryID,
		OldCloudDir:   targetDir,
		OldRelDir:     relDir,
		NewCloudDir:   targetDir,
		NewRelDir:     relDir,
		Backend:       effectiveBackendName(cfg, client),
		OldVideoNames: oldVideoNames,
		NewVideos:     newVideos,
		Subtitles:     newSubs,
	}, false); err != nil {
		e.logf("WARN", "strm", 0, "洗版更新 STRM 失败 (%s): %v", targetDir, err)
	}
}

func (e *Engine) syncStrmAfterReplacementRestore(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	categoryID, targetDir string,
	manifest *replacement.Manifest,
	res *replacement.RestoreResult,
) {
	if e == nil || res == nil || !cfg.Strm.Enabled || !cfg.Strm.SyncOnLifecycle {
		return
	}
	if strings.TrimSpace(cfg.EffectiveStrmOutputRoot()) == "" {
		return
	}

	pickByPath := make(map[string]string)
	pickByID := make(map[string]string)
	if manifest != nil && manifest.PreviousMedia != nil {
		for _, pf := range manifest.PreviousMedia.Files {
			if pf.PickCode != "" {
				if pf.FilePath != "" {
					pickByPath[strings.ToLower(normalizeDisplaySlash(pf.FilePath))] = pf.PickCode
				}
				if pf.StorageFileID != "" {
					pickByID[pf.StorageFileID] = pf.PickCode
				}
			}
		}
	}

	var oldVideoNames []string
	for _, m := range res.MovedAsideToRecycle {
		if m.Kind == replacement.KindVideo || cleaner.IsVideo(m.Name) {
			oldVideoNames = append(oldVideoNames, firstNonEmpty(m.OrigName, m.Name))
		}
	}

	var newVideos []strm.SyncVideoInput
	var newSubs []strm.SubtitleCandidate
	for _, m := range res.RestoredMoves {
		if m.Kind == replacement.KindVideo || cleaner.IsVideo(m.Name) {
			destPath := firstNonEmpty(m.DestPath, joinBackendChildPath(targetDir, m.Name))
			pc := firstNonEmpty(m.PickCode, pickByID[m.MovedID], pickByID[m.OrigFileID], pickByPath[strings.ToLower(normalizeDisplaySlash(destPath))])
			newVideos = append(newVideos, strm.SyncVideoInput{
				CloudFilePath: destPath,
				FileID:        firstNonEmpty(m.MovedID, destPath),
				PickCode:      pc,
				FileName:      m.Name,
				Size:          m.Size,
				Mtime:         m.Mtime,
			})
		} else if strm.IsSubtitle(m.Name) {
			newSubs = append(newSubs, strm.SubtitleCandidate{
				FileID:   firstNonEmpty(m.MovedID, m.DestPath),
				FileName: m.Name,
				Size:     m.Size,
				Mtime:    m.Mtime,
			})
		}
	}
	if len(oldVideoNames) == 0 && len(newVideos) == 0 {
		return
	}

	relDir := deriveMediaItemRelDir(cfg, categoryID, targetDir)
	svc := e.cloneStrmService(nil, nil)
	if _, err := svc.RenameOrRewriteItem(ctx, cfg, client, strm.RenameItemInput{
		CategoryID:    categoryID,
		OldCloudDir:   targetDir,
		OldRelDir:     relDir,
		NewCloudDir:   targetDir,
		NewRelDir:     relDir,
		Backend:       effectiveBackendName(cfg, client),
		OldVideoNames: oldVideoNames,
		NewVideos:     newVideos,
		Subtitles:     newSubs,
	}, false); err != nil {
		e.logf("WARN", "strm", 0, "洗版恢复 STRM 失败 (%s): %v", targetDir, err)
	}
}

func (e *Engine) removeDuplicateVersionStrms(cfg config.AppConfig, version duplicateVersion, retained []duplicateVersion) {
	if !cfg.Strm.Enabled || !cfg.Strm.SyncOnLifecycle || version.item == nil {
		return
	}
	outputRoot, err := strm.ResolveOutputRoot(cfg)
	if err != nil {
		return
	}
	relDir := deriveCategoryRelDir(version.item, cfg)
	localDir, err := strm.ResolveLocalDir(cfg, version.item.MediaType, version.item.TargetDir, relDir)
	if err != nil {
		return
	}
	// Do not touch .strm files owned by a retained sibling in the exact same directory.
	keepStrms := make(map[string]struct{})
	for _, r := range retained {
		if r.item == nil {
			continue
		}
		rRel := deriveCategoryRelDir(r.item, cfg)
		rLocalDir, lErr := strm.ResolveLocalDir(cfg, r.item.MediaType, r.item.TargetDir, rRel)
		if lErr != nil || normalizeStrmFSKey(rLocalDir) != normalizeStrmFSKey(localDir) {
			continue
		}
		for _, rf := range r.files {
			if strmName := strm.StrmFileNameForVideo(rf.name); strmName != "" {
				keepStrms[strings.ToLower(strmName)] = struct{}{}
			}
		}
		for _, kf := range r.item.KeptFiles {
			if cleaner.IsVideo(kf) {
				if strmName := strm.StrmFileNameForVideo(kf); strmName != "" {
					keepStrms[strings.ToLower(strmName)] = struct{}{}
				}
			}
		}
	}

	absOut, absErr := filepath.Abs(outputRoot)
	if absErr != nil {
		return
	}
	absOut = filepath.Clean(absOut)

	for _, vf := range version.files {
		strmName := strm.StrmFileNameForVideo(vf.name)
		if strmName == "" {
			continue
		}
		if _, keep := keepStrms[strings.ToLower(strmName)]; keep {
			continue
		}
		targetPath := filepath.Join(localDir, strmName)
		if !isPathStrictlyInside(absOut, targetPath) {
			continue
		}
		st, statErr := os.Lstat(targetPath)
		if statErr != nil || st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			continue
		}
		_ = os.Remove(targetPath)
	}

	cur := filepath.Clean(localDir)
	for cur != "" && cur != "." && isPathStrictlyInside(absOut, cur) {
		if os.Remove(cur) != nil {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
}

func (e *Engine) syncRewashLocalDirMove(
	cfg config.AppConfig,
	categoryID, oldDir, oldRel, newDir, newRel string,
	dirChanged bool,
) bool {
	if !dirChanged || e.coverSvc == nil {
		return false
	}
	if cfg.Strm.Enabled {
		effRoot := strings.TrimSpace(cfg.EffectiveStrmOutputRoot())
		oldEffRel := resolveEngineLocalStrmRelDir(cfg, categoryID, oldDir, oldRel)
		newEffRel := resolveEngineLocalStrmRelDir(cfg, categoryID, newDir, newRel)
		if effRoot != "" && oldEffRel != "" && newEffRel != "" && oldEffRel != newEffRel {
			if strmErr := e.coverSvc.RenameLocalStrmDir(effRoot, oldEffRel, newEffRel); strmErr != nil {
				e.logf("WARN", "rewash", 0, "重命名本地 STRM 目录失败 (%s -> %s): %v", oldEffRel, newEffRel, strmErr)
				return false
			}
			return true
		}
		return false
	}
	if strings.TrimSpace(cfg.Cover.LocalStrmRoot) != "" && oldRel != "" && newRel != "" && oldRel != newRel {
		if strmErr := e.coverSvc.RenameLocalStrmDir(cfg.Cover.LocalStrmRoot, oldRel, newRel); strmErr != nil {
			e.logf("WARN", "rewash", 0, "重命名本地 STRM 目录失败 (%s -> %s): %v", oldRel, newRel, strmErr)
			return false
		}
		return true
	}
	return false
}

func (e *Engine) syncRewashSubDir(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	categoryID, oldDir, oldRel, newDir, newRel string,
	dirChanged, dirMoved bool,
	sub rewashSubDirSync,
) {
	// Whenever native STRM is enabled, explicit rewash must rewrite .strm content (never leave
	// stale cloud paths inside a renamed .strm file, even if SyncOnLifecycle is disabled).
	useStrmService := cfg.Strm.Enabled && strings.TrimSpace(cfg.EffectiveStrmOutputRoot()) != ""
	var svc *strm.Service
	if useStrmService {
		svc = e.cloneStrmService(nil, nil)
	}
	renameStrmDirectly := !useStrmService

	subOldCloudDir := oldDir
	subNewCloudDir := newDir
	if sub.relSubDir != "" {
		subOldCloudDir = joinDisplayPath(oldDir, sub.relSubDir)
		subNewCloudDir = joinDisplayPath(newDir, sub.relSubDir)
	}
	subOldRel := joinRelSubDir(oldRel, sub.relSubDir)
	subNewRel := joinRelSubDir(newRel, sub.relSubDir)

	var localSubDir string
	if cfg.Strm.Enabled {
		if d, err := strm.ResolveLocalDir(cfg, categoryID, subNewCloudDir, subNewRel); err == nil {
			localSubDir = d
		}
	} else if strings.TrimSpace(cfg.Cover.LocalStrmRoot) != "" && subNewRel != "" {
		if d, err := cover.ResolveLocalStrmDir(cfg.Cover.LocalStrmRoot, subNewRel); err == nil {
			localSubDir = d
		}
	}

	if localSubDir != "" {
		var deferredSubs map[string]struct{}
		if !renameStrmDirectly && len(sub.subRenames) > 0 {
			deferredSubs = make(map[string]struct{}, len(sub.subRenames))
			for _, sr := range sub.subRenames {
				deferredSubs[strings.ToLower(strings.TrimSpace(sr.OldName))] = struct{}{}
			}
		}
		for _, pair := range sub.stemPairs {
			renameLocalDirSidecarsAndUpdateNFO(localSubDir, pair.oldStem, pair.newStem, sub.dirTitle, renameStrmDirectly, deferredSubs)
		}
		if dirChanged && sub.relSubDir == "" {
			movieNFO := filepath.Join(localSubDir, "movie.nfo")
			if st, err := os.Stat(movieNFO); err == nil && !st.IsDir() {
				updateLocalNFOTitle(movieNFO, sub.dirTitle, "", "")
			} else if len(sub.stemPairs) == 0 {
				var candidateStem string
				if len(sub.newVideos) == 1 {
					candidateStem = videoStem(sub.newVideos[0].FileName)
				} else if len(sub.oldVideoNames) == 1 {
					candidateStem = videoStem(sub.oldVideoNames[0])
				}
				if candidateStem != "" {
					vidNFO := filepath.Join(localSubDir, candidateStem+".nfo")
					if st, err := os.Stat(vidNFO); err == nil && !st.IsDir() {
						updateLocalNFOTitle(vidNFO, sub.dirTitle, "", "")
					}
				}
			}
		}
	}

	if svc == nil {
		return
	}
	if len(sub.newVideos) == 0 && len(sub.oldVideoNames) == 0 && len(sub.subRenames) == 0 {
		return
	}
	oldCloudForStrm := subOldCloudDir
	oldRelForStrm := subOldRel
	if dirMoved || !dirChanged {
		// When the parent directory was already renamed locally (or stayed unchanged),
		// stale .strm and subtitle files live inside subNewCloudDir / subNewRel.
		oldCloudForStrm = subNewCloudDir
		oldRelForStrm = subNewRel
	}
	if _, err := svc.RenameOrRewriteItem(ctx, cfg, client, strm.RenameItemInput{
		CategoryID:      categoryID,
		OldCloudDir:     oldCloudForStrm,
		OldRelDir:       oldRelForStrm,
		NewCloudDir:     subNewCloudDir,
		NewRelDir:       subNewRel,
		Backend:         effectiveBackendName(cfg, client),
		OldVideoNames:   sub.oldVideoNames,
		NewVideos:       sub.newVideos,
		SubtitleRenames: sub.subRenames,
	}, false); err != nil {
		e.logf("WARN", "rewash", 0, "重写二次洗版 STRM 失败 (%s -> %s): %v", subOldCloudDir, subNewCloudDir, err)
	}
}

func (e *Engine) syncRewashStrmTree(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	categoryID, oldDir, oldRel, newDir, newRel string,
	dirChanged bool,
	subSyncs []rewashSubDirSync,
) {
	dirMoved := e.syncRewashLocalDirMove(cfg, categoryID, oldDir, oldRel, newDir, newRel, dirChanged)
	for _, sub := range subSyncs {
		e.syncRewashSubDir(ctx, cfg, client, categoryID, oldDir, oldRel, newDir, newRel, dirChanged, dirMoved, sub)
	}
}

func isPathStrictlyInside(parentDir, targetPath string) bool {
	absParent, errP := filepath.Abs(parentDir)
	absTarget, errT := filepath.Abs(targetPath)
	if errP != nil || errT != nil {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(absParent), filepath.Clean(absTarget))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func normalizeStrmFSKey(p string) string {
	cleaned := filepath.ToSlash(filepath.Clean(strings.TrimSpace(p)))
	if filepath.Separator == '\\' {
		return strings.ToLower(cleaned)
	}
	return cleaned
}
