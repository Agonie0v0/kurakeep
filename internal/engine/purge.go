package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/emby"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
)

const (
	maxBatchPurgeItems     = 20
	purgeCloudDeleteChunk  = 50
	selfDeletedPathTTL     = 120 * time.Second
	webhookDeleteDedupTTL  = 10 * time.Second
	webhookCircuitWindow   = 10 * time.Minute
	webhookCircuitAlertTTL = 10 * time.Minute
	defaultWebhookMaxOps   = 10
	purgeRecycleDirName    = ".kurakeep_recycle"
)

var (
	// ErrPurgeConfirmRequired is returned when a destructive purge is called without confirm=true.
	ErrPurgeConfirmRequired = errors.New("彻底删除需要显式确认 (confirm=true)")
	// ErrPurgeItemNotFound is returned when the target media_items record does not exist.
	ErrPurgeItemNotFound = errors.New("媒体条目不存在")
	// ErrPurgeStorageMismatch is returned when the item's storage_scope does not match the active storage client.
	ErrPurgeStorageMismatch = errors.New("媒体条目的存储范围与当前存储后端不匹配，已拒绝删除")
	// ErrPurgeRootProtected is returned when attempting to delete a protected root directory or recycle bin.
	ErrPurgeRootProtected = errors.New("目标目录为受保护根目录，禁止删除")
	// ErrPurgeBatchLimitExceeded is returned when batch purge receives more than 20 distinct items.
	ErrPurgeBatchLimitExceeded = errors.New("单次批量彻底删除最多支持 20 个作品")
)

// PurgeMediaRequest configures a single or batch media full purge operation.
type PurgeMediaRequest struct {
	Confirm         bool `json:"confirm"`
	DeleteLocalStrm bool `json:"delete_local_strm"`
	NotifyEmby      bool `json:"notify_emby"`
}

// PurgeMediaResult reports the cloud, local, and Emby side effects of PurgeMediaItem.
type PurgeMediaResult struct {
	OK                bool     `json:"ok"`
	ItemID            int64    `json:"item_id"`
	TargetDir         string   `json:"target_dir"`
	CloudDeletedFiles int      `json:"cloud_deleted_files"`
	CloudDeletedDirs  int      `json:"cloud_deleted_dirs"`
	LocalDeletedFiles int      `json:"local_deleted_files"`
	LocalDeletedDirs  int      `json:"local_deleted_dirs"`
	EmbyNotified      bool     `json:"emby_notified"`
	Warnings          []string `json:"warnings,omitempty"`
}

// BatchPurgeItemResult reports the per-item outcome of BatchPurgeMediaItems.
type BatchPurgeItemResult struct {
	ItemID            int64    `json:"item_id"`
	OK                bool     `json:"ok"`
	TargetDir         string   `json:"target_dir,omitempty"`
	CloudDeletedFiles int      `json:"cloud_deleted_files,omitempty"`
	LocalDeletedFiles int      `json:"local_deleted_files,omitempty"`
	EmbyNotified      bool     `json:"emby_notified,omitempty"`
	Error             string   `json:"error,omitempty"`
	Warnings          []string `json:"warnings,omitempty"`
}

// BatchPurgeMediaResult aggregates results across all items in BatchPurgeMediaItems.
type BatchPurgeMediaResult struct {
	OK                bool                   `json:"ok"`
	Total             int                    `json:"total"`
	Succeeded         int                    `json:"succeeded"`
	Failed            int                    `json:"failed"`
	CloudDeletedFiles int                    `json:"cloud_deleted_files"`
	LocalDeletedFiles int                    `json:"local_deleted_files"`
	Items             []BatchPurgeItemResult `json:"items"`
}

// EmbyDeleteWebhookStatus reports the immediate synchronous decision for an Emby library.deleted webhook.
type EmbyDeleteWebhookStatus struct {
	Queued        bool   `json:"delete_queued"`
	SkippedReason string `json:"delete_skipped_reason,omitempty"`
	CircuitOpen   bool   `json:"circuit_open,omitempty"`
	TargetPath    string `json:"-"`
}

type purgeExecutionOptions struct {
	DeleteLocalStrm   bool
	NotifyEmby        bool
	HistoryAction     string
	HistoryMessage    string
	RecordSelfDeleted bool
	LogModule         string
}

type localCleanupTarget struct {
	rootDir  string
	localDir string
}

// WaitBackground waits for all asynchronous background tasks (Emby refreshes, webhook deletes, notifications) to finish.
func (e *Engine) WaitBackground() {
	if e != nil {
		e.bgWG.Wait()
	}
}

// PurgeMediaItem completely removes a media item's cloud files/sidecars/empty dir, optional local STRM/sidecar/cache
// files, database record, history status, root statistics, and optional Emby deletion notification.
func (e *Engine) PurgeMediaItem(ctx context.Context, itemID int64, req PurgeMediaRequest) (*PurgeMediaResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e == nil || e.db == nil {
		return nil, errors.New("database is nil")
	}
	if !req.Confirm {
		return nil, ErrPurgeConfirmRequired
	}
	if itemID <= 0 {
		return nil, ErrPurgeItemNotFound
	}

	var result *PurgeMediaResult
	err := e.WithMaintenanceTask(ctx, "purge", "彻底删除", false, func(ctx context.Context) error {
		cfg, err := e.db.LoadConfig(ctx)
		if err != nil {
			return err
		}
		item, err := e.db.GetMediaItem(ctx, itemID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrPurgeItemNotFound
			}
			return err
		}
		client, err := e.storageFactory(cfg)
		if err != nil {
			return err
		}
		defer closeIfCloser(client)

		res, err := e.purgeMediaItemLocked(ctx, cfg, client, item, purgeExecutionOptions{
			DeleteLocalStrm:   req.DeleteLocalStrm,
			NotifyEmby:        req.NotifyEmby,
			HistoryAction:     "deleted_manual",
			HistoryMessage:    "媒体库手动彻底删除",
			RecordSelfDeleted: true,
			LogModule:         "library",
		})
		if err != nil {
			return err
		}
		result = res
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// BatchPurgeMediaItems sequentially purges up to 20 unique media items, aggregating results and continuing past
// non-fatal per-item failures.
func (e *Engine) BatchPurgeMediaItems(ctx context.Context, itemIDs []int64, req PurgeMediaRequest) (*BatchPurgeMediaResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e == nil || e.db == nil {
		return nil, errors.New("database is nil")
	}
	if !req.Confirm {
		return nil, ErrPurgeConfirmRequired
	}
	if len(itemIDs) == 0 {
		return nil, errors.New("item_ids 不能为空")
	}

	deduped := make([]int64, 0, len(itemIDs))
	seen := make(map[int64]struct{}, len(itemIDs))
	for _, id := range itemIDs {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		deduped = append(deduped, id)
	}
	if len(deduped) == 0 {
		return nil, errors.New("item_ids 不能为空")
	}
	if len(deduped) > maxBatchPurgeItems {
		return nil, ErrPurgeBatchLimitExceeded
	}

	out := &BatchPurgeMediaResult{
		Total: len(deduped),
		Items: make([]BatchPurgeItemResult, 0, len(deduped)),
	}
	for i, id := range deduped {
		if ctxErr := ctx.Err(); ctxErr != nil {
			for j := i; j < len(deduped); j++ {
				out.Items = append(out.Items, BatchPurgeItemResult{
					ItemID: deduped[j],
					OK:     false,
					Error:  ctxErr.Error(),
				})
				out.Failed++
			}
			e.bgTasks.Update(BgKindMediaPurge, func(s *BgTaskSnapshot) {
				s.Total = len(deduped)
				s.Done = out.Succeeded + out.Failed
				s.Succeeded = out.Succeeded
				s.Failed = out.Failed
			})
			break
		}
		label := fmt.Sprintf("#%d", id)
		if e.bgTasks != nil && e.bgTasks.Get(BgKindMediaPurge).Running {
			if it, gErr := e.db.GetMediaItem(ctx, id); gErr == nil && it != nil {
				label = firstNonEmpty(it.Title, it.Number, it.TargetDir, label)
			}
		}
		e.bgTasks.Update(BgKindMediaPurge, func(s *BgTaskSnapshot) {
			s.Total = len(deduped)
			s.Done = i
			s.Succeeded = out.Succeeded
			s.Failed = out.Failed
			s.Current = label
			s.Message = fmt.Sprintf("正在彻底删除 (%d/%d)", i+1, len(deduped))
		})
		itemRes, err := e.PurgeMediaItem(ctx, id, req)
		if err != nil {
			out.Items = append(out.Items, BatchPurgeItemResult{
				ItemID: id,
				OK:     false,
				Error:  err.Error(),
			})
			out.Failed++
			e.bgTasks.Update(BgKindMediaPurge, func(s *BgTaskSnapshot) {
				s.Total = len(deduped)
				s.Done = i + 1
				s.Succeeded = out.Succeeded
				s.Failed = out.Failed
				s.Current = label
			})
			var stopErr *storage.StopRunError
			if errors.As(err, &stopErr) || ctx.Err() != nil {
				for j := i + 1; j < len(deduped); j++ {
					out.Items = append(out.Items, BatchPurgeItemResult{
						ItemID: deduped[j],
						OK:     false,
						Error:  err.Error(),
					})
					out.Failed++
				}
				e.bgTasks.Update(BgKindMediaPurge, func(s *BgTaskSnapshot) {
					s.Total = len(deduped)
					s.Done = out.Succeeded + out.Failed
					s.Succeeded = out.Succeeded
					s.Failed = out.Failed
				})
				break
			}
			continue
		}
		out.Items = append(out.Items, BatchPurgeItemResult{
			ItemID:            id,
			OK:                true,
			TargetDir:         itemRes.TargetDir,
			CloudDeletedFiles: itemRes.CloudDeletedFiles,
			LocalDeletedFiles: itemRes.LocalDeletedFiles,
			EmbyNotified:      itemRes.EmbyNotified,
			Warnings:          itemRes.Warnings,
		})
		out.Succeeded++
		out.CloudDeletedFiles += itemRes.CloudDeletedFiles
		out.LocalDeletedFiles += itemRes.LocalDeletedFiles
		doneLabel := label
		if doneLabel == fmt.Sprintf("#%d", id) && strings.TrimSpace(itemRes.TargetDir) != "" {
			doneLabel = itemRes.TargetDir
		}
		e.bgTasks.Update(BgKindMediaPurge, func(s *BgTaskSnapshot) {
			s.Total = len(deduped)
			s.Done = i + 1
			s.Succeeded = out.Succeeded
			s.Failed = out.Failed
			s.Current = doneLabel
		})
	}
	out.OK = out.Failed == 0
	return out, nil
}

// StartBatchPurgeAsync validates and launches batch media purging asynchronously in the background.
func (e *Engine) StartBatchPurgeAsync(itemIDs []int64, req PurgeMediaRequest) (*BgTaskSnapshot, error) {
	if e == nil || e.db == nil {
		return nil, errors.New("database is nil")
	}
	if !req.Confirm {
		return nil, ErrPurgeConfirmRequired
	}
	if len(itemIDs) == 0 {
		return nil, errors.New("item_ids 不能为空")
	}

	deduped := make([]int64, 0, len(itemIDs))
	seen := make(map[int64]struct{}, len(itemIDs))
	for _, id := range itemIDs {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		deduped = append(deduped, id)
	}
	if len(deduped) == 0 {
		return nil, errors.New("item_ids 不能为空")
	}
	if len(deduped) > maxBatchPurgeItems {
		return nil, ErrPurgeBatchLimitExceeded
	}
	if e.IsEngineBusy() {
		return nil, ErrMaintenanceBusy
	}

	taskCtx, cancel := context.WithCancel(e.effectiveCtx())
	snap, ok := e.bgTasks.Begin(BgKindMediaPurge, "批量彻底删除", len(deduped), 0, true, cancel, nil)
	if !ok {
		cancel()
		return nil, ErrMaintenanceBusy
	}

	reqCopy := req
	e.RunBgTracked(func(_ context.Context) {
		defer cancel()
		res, err := e.BatchPurgeMediaItems(taskCtx, deduped, reqCopy)
		if err != nil {
			status := BgTaskFailed
			msg := err.Error()
			if taskCtx.Err() != nil {
				status = BgTaskCancelled
				msg = "批量彻底删除已停止"
			}
			e.bgTasks.Finish(BgKindMediaPurge, status, msg, []string{err.Error()}, func(s *BgTaskSnapshot) {
				s.Current = ""
			})
			return
		}

		deletedIDs := make([]int64, 0, res.Succeeded)
		var errs []string
		for _, item := range res.Items {
			if item.OK {
				deletedIDs = append(deletedIDs, item.ItemID)
			} else if strings.TrimSpace(item.Error) != "" {
				errs = append(errs, fmt.Sprintf("#%d: %s", item.ItemID, item.Error))
			}
		}

		status := BgTaskDone
		fileSummary := fmt.Sprintf("云端删除 %d 个文件 · 本地清理 %d 个文件", res.CloudDeletedFiles, res.LocalDeletedFiles)
		msg := ""
		if taskCtx.Err() != nil {
			status = BgTaskCancelled
			msg = fmt.Sprintf("已停止：成功 %d，失败 %d · %s", res.Succeeded, res.Failed, fileSummary)
		} else if res.Failed > 0 && res.Succeeded == 0 {
			status = BgTaskFailed
			msg = fmt.Sprintf("批量彻底删除失败：%d 项未完成", res.Failed)
		} else if res.Failed > 0 {
			msg = fmt.Sprintf("部分完成（成功 %d / 失败 %d）：%s", res.Succeeded, res.Failed, fileSummary)
		} else {
			msg = fmt.Sprintf("批量彻底删除完成（%d 项）：%s", res.Succeeded, fileSummary)
		}

		e.bgTasks.Finish(BgKindMediaPurge, status, msg, errs, func(s *BgTaskSnapshot) {
			s.Total = res.Total
			s.Done = res.Succeeded + res.Failed
			s.Succeeded = res.Succeeded
			s.Failed = res.Failed
			s.Current = ""
			if s.Meta == nil {
				s.Meta = make(map[string]any)
			}
			s.Meta["deleted_ids"] = deletedIDs
			s.Meta["cloud_deleted_files"] = res.CloudDeletedFiles
			s.Meta["local_deleted_files"] = res.LocalDeletedFiles
		})
	})

	return &snap, nil
}

func (e *Engine) purgeMediaItemLocked(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	item *db.MediaItem,
	opts purgeExecutionOptions,
) (*PurgeMediaResult, error) {
	if item == nil {
		return nil, ErrPurgeItemNotFound
	}
	liveScope := storageInstanceID(cfg, client)
	if strings.TrimSpace(item.StorageScope) != "" &&
		db.NormalizeStorageScope(item.StorageScope) != db.NormalizeStorageScope(liveScope) {
		return nil, ErrPurgeStorageMismatch
	}

	roots, err := e.db.ListLibraryRoots(ctx, "", "")
	if err != nil {
		return nil, err
	}
	otherItems, err := e.db.CountOtherMediaItemsInDir(ctx, item.ID, item.TargetDir, item.TargetDirID)
	if err != nil {
		return nil, err
	}

	// Hard traversal, root & recycle bin protection.
	if hasUnsafePathSegment(item.TargetDir) || isRecyclePath(cfg, item.TargetDir) || isRootSlashOrDrive(item.TargetDir) {
		return nil, ErrPurgeRootProtected
	}
	isProtectedRoot := isProtectedRootDir(cfg, roots, item.TargetDir)
	if isProtectedRoot && otherItems == 0 {
		return nil, ErrPurgeRootProtected
	}

	files, err := e.db.ListMediaFiles(ctx, item.ID)
	if err != nil {
		return nil, err
	}
	assets, err := e.db.ListMediaAssets(ctx, item.ID)
	if err != nil {
		return nil, err
	}

	res := &PurgeMediaResult{
		OK:        true,
		ItemID:    item.ID,
		TargetDir: item.TargetDir,
	}
	pacer := e.newPacerWithBackoff(ctx, cfg, false, nil)
	videoStems := collectItemVideoStems(files, item)
	relDir := derivePurgeItemRelDir(cfg, roots, item)
	localTargets := resolvePurgeLocalTargets(cfg, item.CategoryID, item.TargetDir, relDir)

	// 1. Inspect target directory first (read-only) to detect unindexed live sibling videos and compute sharedDir.
	targetDirID, liveEntries, dirMissing, resolveErr := resolvePurgeTargetDir(ctx, client, item.TargetDir, item.TargetDirID)
	if resolveErr != nil {
		return nil, resolveErr
	}

	sharedDir := otherItems > 0
	var (
		deleteIDs         []string
		extrafanartDir    *storage.Entry
		otherSiblingStems map[string]struct{}
	)

	if !dirMissing && targetDirID != "" {
		byPath := isPathBasedBackend(client.BackendName())
		byID := make(map[string]storage.Entry, len(liveEntries))
		byNormID := make(map[string]storage.Entry, len(liveEntries))
		byLowerName := make(map[string]storage.Entry, len(liveEntries))

		for i := range liveEntries {
			ent := liveEntries[i]
			if isRecycleEntryName(cfg, ent.Name) || isRecyclePath(cfg, joinBackendChildPath(item.TargetDir, ent.Name)) {
				continue
			}
			if ent.IsDir {
				if strings.EqualFold(strings.TrimSpace(ent.Name), "extrafanart") {
					cp := ent
					extrafanartDir = &cp
				}
				continue
			}
			byID[ent.ID] = ent
			if byPath {
				byNormID[strings.ToLower(normalizeDisplaySlash(ent.ID))] = ent
			}
			byLowerName[strings.ToLower(ent.Name)] = ent
		}

		seenDelete := make(map[string]struct{})
		deleteIDs = make([]string, 0, len(files)+len(assets))
		addDeleteEntry := func(ent storage.Entry) {
			if ent.IsDir || strings.TrimSpace(ent.ID) == "" || isRecycleEntryName(cfg, ent.Name) {
				return
			}
			if _, dup := seenDelete[ent.ID]; dup {
				return
			}
			seenDelete[ent.ID] = struct{}{}
			deleteIDs = append(deleteIDs, ent.ID)
		}

		// 1a. Tracked media_files belonging to this item.
		for _, f := range files {
			if ent, ok := matchLiveEntry(byID, byNormID, byLowerName, byPath, f.StorageFileID, f.FilePath, f.FileName); ok {
				addDeleteEntry(ent)
			}
		}

		// Detect any unindexed live sibling video files in the same directory so we never wipe their sidecars or .strm.
		otherLiveVideos := 0
		for _, ent := range liveEntries {
			if ent.IsDir || isRecycleEntryName(cfg, ent.Name) {
				continue
			}
			if _, owned := seenDelete[ent.ID]; owned {
				continue
			}
			if cleaner.IsVideo(ent.Name) && !isTrailerFileName(ent.Name) {
				otherLiveVideos++
				if st := strings.ToLower(videoStem(ent.Name)); st != "" {
					if otherSiblingStems == nil {
						otherSiblingStems = make(map[string]struct{})
					}
					otherSiblingStems[st] = struct{}{}
				}
			}
		}
		if otherLiveVideos > 0 {
			sharedDir = true
		}

		// 1b. Tracked cloud media_assets.
		for _, a := range assets {
			if strings.EqualFold(strings.TrimSpace(a.Status), "missing") {
				continue
			}
			candName := assetBaseName(a)
			if sharedDir {
				if candName == "" || !isItemSpecificSidecarNameExcluding(candName, videoStems, otherSiblingStems) {
					continue
				}
				if strings.TrimSpace(a.LocalPath) != "" {
					if refCnt, rErr := e.db.CountMediaAssetReferences(ctx, a.LocalPath, item.ID); rErr != nil || refCnt > 0 {
						continue
					}
				}
				if strings.TrimSpace(a.CloudFileID) != "" && a.CloudFileID != a.LocalPath {
					if refCnt, rErr := e.db.CountMediaAssetReferences(ctx, a.CloudFileID, item.ID); rErr != nil || refCnt > 0 {
						continue
					}
				}
			}
			if ent, ok := matchLiveEntry(byID, byNormID, byLowerName, byPath, a.CloudFileID, a.LocalPath, candName); ok {
				addDeleteEntry(ent)
			}
		}

		// 1c. Dedicated directory sidecars (only when !sharedDir).
		if !sharedDir {
			for _, ent := range liveEntries {
				if ent.IsDir || isRecycleEntryName(cfg, ent.Name) {
					continue
				}
				if isKuraKeepSidecarFile(ent.Name, videoStems, true) {
					addDeleteEntry(ent)
				}
			}
			if extrafanartDir != nil {
				efEntries, efErr := client.ListDir(ctx, extrafanartDir.ID)
				if efErr != nil {
					if !isNotFoundError(efErr) {
						return nil, efErr
					}
				} else {
					for _, ef := range efEntries {
						if ef.IsDir || isRecycleEntryName(cfg, ef.Name) {
							continue
						}
						if isImageFileName(ef.Name) {
							addDeleteEntry(ef)
						}
					}
				}
			}
		}
	}

	// Record self-deleted paths BEFORE any cloud/local deletion so realtime Emby watchers cannot race echo webhooks.
	if opts.RecordSelfDeleted {
		e.recordSelfDeletedPaths(cfg, item, files, localTargets, !sharedDir)
	}

	// Execute cloud / source deletion.
	if dirMissing {
		res.Warnings = append(res.Warnings, "云盘目录已不存在，已继续清理本地与索引记录")
	} else if targetDirID != "" {
		if len(deleteIDs) > 0 {
			deletedCount, delErr := deleteCloudFileBatches(ctx, client, deleteIDs, pacer, fmt.Sprintf("彻底删除作品 #%d", item.ID))
			res.CloudDeletedFiles += deletedCount
			if delErr != nil {
				return nil, delErr
			}
		}

		// 1d. Empty directory cleanup (ONLY when !sharedDir and NOT protected root).
		if !sharedDir && !isProtectedRoot && !isRecyclePath(cfg, item.TargetDir) {
			if extrafanartDir != nil {
				removed, dErr := deleteCloudEmptyDir(ctx, client, pacer, extrafanartDir.ID, "清理空 extrafanart 目录")
				if dErr != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("清理云端 extrafanart 空目录失败: %v", dErr))
				} else if removed {
					res.CloudDeletedDirs++
				}
			}
			removed, dErr := deleteCloudEmptyDir(ctx, client, pacer, targetDirID, "清理空作品目录: "+item.TargetDir)
			if dErr != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("清理云端空作品目录失败: %v", dErr))
			} else if removed {
				res.CloudDeletedDirs++
			}
		}
	}

	// 2. Local STRM / sidecars / metadata_dir / cover cache cleanup.
	if opts.DeleteLocalStrm {
		for _, lt := range localTargets {
			lf, ld, warns := cleanLocalMediaDir(cfg, lt.rootDir, lt.localDir, videoStems, otherSiblingStems, sharedDir)
			res.LocalDeletedFiles += lf
			res.LocalDeletedDirs += ld
			res.Warnings = append(res.Warnings, warns...)
		}
		cacheDeleted := e.cleanWebUICoverCache(ctx, item, assets, sharedDir)
		res.LocalDeletedFiles += cacheDeleted
	}

	// 4. Database cleanup.
	if err := e.db.DeleteMediaItem(ctx, item.ID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if opts.HistoryAction != "" {
		if item.HistoryID > 0 {
			_ = e.db.UpdateHistoryAction(ctx, item.HistoryID, opts.HistoryAction, opts.HistoryMessage)
		} else if !sharedDir {
			if hists, hErr := e.db.FindHistoryByTargetDir(ctx, item.TargetDir); hErr == nil {
				active := filterActiveIngestedHistory(hists)
				if len(active) == 1 {
					_ = e.db.UpdateHistoryAction(ctx, active[0].ID, opts.HistoryAction, opts.HistoryMessage)
				}
			}
		}
	}
	if item.RootID > 0 {
		_ = e.db.RefreshLibraryRootStats(ctx, item.RootID)
	}

	// 5. Emby refresh notification (async, immediate).
	if opts.NotifyEmby {
		embyPaths := buildEmbyDeletedNotifyPaths(cfg, item, files, sharedDir)
		if e.scheduleEmbyDeletedRefresh(cfg, embyPaths) {
			res.EmbyNotified = true
		}
	}

	mod := strings.TrimSpace(opts.LogModule)
	if mod == "" {
		mod = "library"
	}
	e.logf(
		"INFO",
		mod,
		0,
		"彻底删除作品 #%d (%s): 云盘删除 %d 文件/%d 目录，本地清理 %d 文件/%d 目录",
		item.ID,
		item.TargetDir,
		res.CloudDeletedFiles,
		res.CloudDeletedDirs,
		res.LocalDeletedFiles,
		res.LocalDeletedDirs,
	)
	return res, nil
}

// HandleEmbyDeletedWebhook evaluates an Emby library.deleted event synchronously (feature flag, self-delete echo
// suppression, duplicate dedup, reverse path mapping, protected root check, and sliding-window circuit breaker)
// and queues the actual deletion asynchronously when approved.
func (e *Engine) HandleEmbyDeletedWebhook(ctx context.Context, cfg config.AppConfig, ev *emby.WebhookEvent) EmbyDeleteWebhookStatus {
	if ctx == nil {
		ctx = context.Background()
	}
	if e == nil || e.db == nil {
		return EmbyDeleteWebhookStatus{SkippedReason: "unavailable"}
	}
	if ev == nil || ev.Item == nil || strings.TrimSpace(ev.Item.Path) == "" {
		return EmbyDeleteWebhookStatus{SkippedReason: "empty_path"}
	}

	embyPath := strings.TrimSpace(ev.Item.Path)
	if !cfg.Emby.WebhookDeleteEnabled {
		e.logf("INFO", "emby", 0, "收到 Emby 删除事件但未启用联动删除开关，已跳过: %s", embyPath)
		return EmbyDeleteWebhookStatus{SkippedReason: "disabled"}
	}
	if hasUnsafePathSegment(embyPath) {
		e.logf("WARN", "emby", 0, "Emby 删除事件包含非法路径穿越段，已拒绝删除: %s", embyPath)
		return EmbyDeleteWebhookStatus{SkippedReason: "unmapped_path"}
	}
	if storage.HasVirtualSearchPathSegment(embyPath) {
		e.logf("WARN", "emby", 0, "Emby 删除事件命中 CD2 虚拟搜索目录，已拒绝联动删除网盘: %s", embyPath)
		return EmbyDeleteWebhookStatus{SkippedReason: "virtual_search_path"}
	}

	// 1. Self-delete echo suppression (Emby path).
	if e.isSelfDeletedPath(embyPath) {
		e.logf("DEBUG", "emby", 0, "忽略 KuraKeep 自身删除触发的 Emby 回声事件: %s", embyPath)
		return EmbyDeleteWebhookStatus{SkippedReason: "self_deleted"}
	}

	// 2. Reverse map embyPath -> cloudPath.
	cli := newEmbyClientFromConfig(cfg)
	cloudPath, mapped := e.reverseMapEmbyDeletePath(ctx, cfg, cli, embyPath)
	if !mapped || strings.TrimSpace(cloudPath) == "" || hasUnsafePathSegment(cloudPath) {
		// If embyPath itself is the STRM output root, report protected_root instead of unmapped_path.
		if !hasUnsafePathSegment(embyPath) {
			if strmRoot := strings.TrimSpace(cfg.EffectiveStrmOutputRoot()); strmRoot != "" && samePathKey(embyPath, strmRoot) {
				e.logf("WARN", "emby", 0, "Emby 删除事件命中受保护根目录，已拒绝删除: %s", embyPath)
				return EmbyDeleteWebhookStatus{SkippedReason: "protected_root"}
			}
		}
		e.logf("WARN", "emby", 0, "Emby 删除事件路径未命中任何目录映射，已拒绝删除: %s", embyPath)
		return EmbyDeleteWebhookStatus{SkippedReason: "unmapped_path"}
	}

	if storage.HasVirtualSearchPathSegment(cloudPath) {
		e.logf("WARN", "emby", 0, "Emby 删除事件反向映射命中 CD2 虚拟搜索目录，已拒绝联动删除网盘: %s (emby=%s)", cloudPath, embyPath)
		return EmbyDeleteWebhookStatus{SkippedReason: "virtual_search_path", TargetPath: cloudPath}
	}

	// 3. Self-delete echo suppression (reverse-mapped cloud path).
	if e.isSelfDeletedPath(cloudPath) {
		e.logf("DEBUG", "emby", 0, "忽略 KuraKeep 自身删除触发的 Emby 回声事件 (cloud=%s): %s", cloudPath, embyPath)
		return EmbyDeleteWebhookStatus{SkippedReason: "self_deleted", TargetPath: cloudPath}
	}

	// 4. Hard root & recycle protection check (fail-closed if library roots query fails).
	roots, rErr := e.db.ListLibraryRoots(ctx, "", "")
	if rErr != nil {
		e.logf("WARN", "emby", 0, "Emby 删除事件读取媒体库根目录列表失败，已安全中止 (%s): %v", cloudPath, rErr)
		return EmbyDeleteWebhookStatus{SkippedReason: "db_error", TargetPath: cloudPath}
	}
	if isRecyclePath(cfg, cloudPath) || isRootSlashOrDrive(cloudPath) || isProtectedRootDir(cfg, roots, cloudPath) {
		e.logf("WARN", "emby", 0, "Emby 删除事件命中受保护根目录或回收站，已拒绝删除: %s (emby=%s)", cloudPath, embyPath)
		return EmbyDeleteWebhookStatus{SkippedReason: "protected_root", TargetPath: cloudPath}
	}

	// 5 & 6. Atomic duplicate dedup (10s) + sliding-window circuit breaker (10 minutes).
	maxOps := cfg.Emby.WebhookDeleteMaxOps
	if maxOps <= 0 {
		maxOps = defaultWebhookMaxOps
	}
	dup, circuitOpen, shouldAlert := e.checkAndReserveWebhookDelete(cloudPath, maxOps)
	if dup {
		e.logf("DEBUG", "emby", 0, "忽略 10 秒内重复的 Emby 删除事件: %s", embyPath)
		return EmbyDeleteWebhookStatus{SkippedReason: "duplicate", TargetPath: cloudPath}
	}
	if circuitOpen {
		e.logf("ERROR", "emby", 0, "Emby 删除联动已触发安全熔断（10 分钟内已达上限 %d 次），已拦截删除: %s", maxOps, cloudPath)
		if shouldAlert {
			e.notifyWebhookCircuitOpenAsync(cfg, maxOps, embyPath, cloudPath)
		}
		return EmbyDeleteWebhookStatus{
			CircuitOpen:   true,
			SkippedReason: "circuit_open",
			TargetPath:    cloudPath,
		}
	}

	// 7. Queue asynchronous deletion.
	evCopy := *ev
	itemCopy := *ev.Item
	evCopy.Item = &itemCopy
	cfgCopy := cfg.Clone()

	e.bgWG.Add(1)
	go func() {
		defer e.bgWG.Done()
		bgCtx, cancel := context.WithTimeout(context.WithoutCancel(e.effectiveCtx()), 60*time.Second)
		defer cancel()
		e.runEmbyLinkedDeleteWithLock(bgCtx, cfgCopy, &evCopy, embyPath, cloudPath)
	}()

	return EmbyDeleteWebhookStatus{
		Queued:     true,
		TargetPath: cloudPath,
	}
}

func (e *Engine) runEmbyLinkedDeleteWithLock(ctx context.Context, cfg config.AppConfig, ev *emby.WebhookEvent, embyPath, cloudPath string) {
	deadline := time.Now().Add(15 * time.Second)
	for {
		err := e.WithMaintenanceTask(ctx, "purge", "Emby 联动删除", false, func(ctx context.Context) error {
			e.executeEmbyLinkedDelete(ctx, cfg, ev, embyPath, cloudPath)
			return nil
		})
		if err == nil {
			return
		}
		if !errors.Is(err, ErrMaintenanceBusy) {
			e.logf("WARN", "emby", 0, "Emby 联动删除执行失败 (%s): %v", cloudPath, err)
			return
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			e.logf("WARN", "emby", 0, "Emby 联动删除等待任务锁超时，已跳过 (%s)", cloudPath)
			return
		}
		timer := time.NewTimer(40 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (e *Engine) executeEmbyLinkedDelete(ctx context.Context, cfg config.AppConfig, ev *emby.WebhookEvent, embyPath, cloudPath string) {
	if ev == nil || ev.Item == nil {
		return
	}
	client, err := e.storageFactory(cfg)
	if err != nil {
		e.logf("WARN", "emby", 0, "Emby 联动删除初始化存储客户端失败 (%s): %v", cloudPath, err)
		return
	}
	defer closeIfCloser(client)

	liveScope := storageInstanceID(cfg, client)
	roots, rErr := e.db.ListLibraryRoots(ctx, "", "")
	if rErr != nil {
		e.logf("WARN", "emby", 0, "Emby 联动删除读取媒体库根目录列表失败，已安全中止 (%s): %v", cloudPath, rErr)
		return
	}

	isFolder := ev.Item.IsFolder ||
		strings.EqualFold(ev.Item.Type, "Folder") ||
		strings.EqualFold(ev.Item.Type, "Series") ||
		(!strings.HasSuffix(strings.ToLower(cloudPath), ".strm") && !cleaner.IsVideo(cloudPath) && path.Ext(cloudPath) == "")

	if isFolder {
		e.executeEmbyFolderDeleteLocked(ctx, cfg, client, roots, ev, embyPath, cloudPath)
		return
	}
	e.executeEmbySingleFileDeleteLocked(ctx, cfg, client, roots, liveScope, ev, embyPath, cloudPath)
}

func (e *Engine) executeEmbyFolderDeleteLocked(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	roots []db.LibraryRoot,
	ev *emby.WebhookEvent,
	embyPath, cloudPath string,
) {
	items, err := e.db.FindMediaItemsByTargetDir(ctx, cloudPath)
	if err != nil {
		e.logf("WARN", "emby", 0, "Emby 整目录删除查询媒体索引失败 (%s): %v", cloudPath, err)
		return
	}
	if len(items) == 0 && strings.TrimSpace(ev.Item.ID) != "" {
		if byEmby, bErr := e.db.FindMediaItemByEmbyItemID(ctx, ev.Item.ID); bErr == nil && byEmby != nil && samePathKey(byEmby.TargetDir, cloudPath) {
			items = []db.MediaItem{*byEmby}
		}
	}

	if len(items) > 1 {
		e.logf("WARN", "emby", 0, "Emby 整目录删除命中共享多作品目录 (%d 个作品)，已拒绝删除: %s", len(items), cloudPath)
		return
	}
	if len(items) == 1 {
		res, pErr := e.purgeMediaItemLocked(ctx, cfg, client, &items[0], purgeExecutionOptions{
			DeleteLocalStrm:   true,
			NotifyEmby:        false,
			HistoryAction:     "deleted_emby",
			HistoryMessage:    "Emby 联动删除",
			RecordSelfDeleted: false,
			LogModule:         "emby",
		})
		if pErr != nil {
			e.logf("WARN", "emby", 0, "Emby 联动整目录删除失败 (%s): %v", cloudPath, pErr)
			return
		}
		e.notifyEmbyDeleteSuccess(ctx, cfg, fmt.Sprintf("Emby 已联动删除作品目录 %s（云盘 %d 文件/%d 目录，本地 %d 文件/%d 目录）", cloudPath, res.CloudDeletedFiles, res.CloudDeletedDirs, res.LocalDeletedFiles, res.LocalDeletedDirs), map[string]any{
			"mode":                "folder",
			"cloud_path":          cloudPath,
			"emby_path":           embyPath,
			"cloud_deleted_files": res.CloudDeletedFiles,
			"cloud_deleted_dirs":  res.CloudDeletedDirs,
			"local_deleted_files": res.LocalDeletedFiles,
			"local_deleted_dirs":  res.LocalDeletedDirs,
		})
		return
	}

	// Fallback to active history record if strictly inside a configured library dir.
	hists, _ := e.db.FindHistoryByTargetDir(ctx, cloudPath)
	activeHists := filterActiveIngestedHistory(hists)
	if len(activeHists) != 1 || !isStrictlyInsideConfiguredLibrary(cfg, roots, cloudPath) {
		e.logf("WARN", "emby", 0, "跳过未索引目录的整文件夹删除请求: %s", cloudPath)
		return
	}

	hist := activeHists[0]
	cloudFiles, cloudDirs, localFiles, localDirs, err := e.purgeHistoryFolderLocked(ctx, cfg, client, roots, &hist, cloudPath)
	if err != nil {
		e.logf("WARN", "emby", 0, "Emby 联动删除历史记录目录失败 (%s): %v", cloudPath, err)
		return
	}
	e.logf("INFO", "emby", 0, "Emby 联动删除历史目录 %s: 云盘 %d 文件/%d 目录，本地 %d 文件/%d 目录", cloudPath, cloudFiles, cloudDirs, localFiles, localDirs)
	e.notifyEmbyDeleteSuccess(ctx, cfg, fmt.Sprintf("Emby 已联动删除目录 %s（云盘 %d 文件/%d 目录，本地 %d 文件/%d 目录）", cloudPath, cloudFiles, cloudDirs, localFiles, localDirs), map[string]any{
		"mode":                "history_folder",
		"cloud_path":          cloudPath,
		"emby_path":           embyPath,
		"cloud_deleted_files": cloudFiles,
		"cloud_deleted_dirs":  cloudDirs,
		"local_deleted_files": localFiles,
		"local_deleted_dirs":  localDirs,
	})
}

func (e *Engine) purgeHistoryFolderLocked(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	roots []db.LibraryRoot,
	hist *db.HistoryItem,
	cloudPath string,
) (cloudFiles, cloudDirs, localFiles, localDirs int, err error) {
	if hasUnsafePathSegment(cloudPath) || isProtectedRootDir(cfg, roots, cloudPath) || isRecyclePath(cfg, cloudPath) {
		return 0, 0, 0, 0, ErrPurgeRootProtected
	}
	pacer := e.newPacerWithBackoff(ctx, cfg, false, nil)
	videoStems := make(map[string]struct{})
	for _, kf := range hist.KeptFiles {
		if cleaner.IsVideo(kf) {
			if st := strings.ToLower(videoStem(kf)); st != "" {
				videoStems[st] = struct{}{}
			}
		}
	}

	targetDirID, liveEntries, dirMissing, rErr := resolvePurgeTargetDir(ctx, client, cloudPath, hist.TargetDirID)
	if rErr != nil {
		return 0, 0, 0, 0, rErr
	}
	if !dirMissing && targetDirID != "" {
		keptLower := make(map[string]struct{}, len(hist.KeptFiles))
		for _, kf := range hist.KeptFiles {
			keptLower[strings.ToLower(strings.TrimSpace(kf))] = struct{}{}
		}
		var deleteIDs []string
		seen := make(map[string]struct{})
		addID := func(ent storage.Entry) {
			if ent.IsDir || ent.ID == "" || strings.EqualFold(ent.Name, purgeRecycleDirName) {
				return
			}
			if _, dup := seen[ent.ID]; dup {
				return
			}
			seen[ent.ID] = struct{}{}
			deleteIDs = append(deleteIDs, ent.ID)
		}
		var extrafanartDir *storage.Entry
		for i := range liveEntries {
			ent := liveEntries[i]
			if strings.EqualFold(ent.Name, purgeRecycleDirName) {
				continue
			}
			if ent.IsDir {
				if strings.EqualFold(ent.Name, "extrafanart") {
					cp := ent
					extrafanartDir = &cp
				}
				continue
			}
			if _, ok := keptLower[strings.ToLower(ent.Name)]; ok || isKuraKeepSidecarFile(ent.Name, videoStems, true) {
				addID(ent)
			}
		}
		if extrafanartDir != nil {
			if efEntries, efErr := client.ListDir(ctx, extrafanartDir.ID); efErr == nil {
				for _, ef := range efEntries {
					if !ef.IsDir && isImageFileName(ef.Name) {
						addID(ef)
					}
				}
			}
		}
		if len(deleteIDs) > 0 {
			cDel, dErr := deleteCloudFileBatches(ctx, client, deleteIDs, pacer, "Emby 联动删除历史目录文件")
			cloudFiles += cDel
			if dErr != nil {
				return cloudFiles, cloudDirs, localFiles, localDirs, dErr
			}
		}
		if extrafanartDir != nil {
			if removed, dErr := deleteCloudEmptyDir(ctx, client, pacer, extrafanartDir.ID, "Emby 联动清理空 extrafanart"); dErr == nil && removed {
				cloudDirs++
			}
		}
		if removed, dErr := deleteCloudEmptyDir(ctx, client, pacer, targetDirID, "Emby 联动清理空目录"); dErr == nil && removed {
			cloudDirs++
		}
	}

	relDir := deriveMediaItemRelDir(cfg, hist.MediaType, cloudPath)
	for _, lt := range resolvePurgeLocalTargets(cfg, hist.MediaType, cloudPath, relDir) {
		lf, ld, _ := cleanLocalMediaDir(cfg, lt.rootDir, lt.localDir, videoStems, nil, false)
		localFiles += lf
		localDirs += ld
	}
	localFiles += e.removeHistoryCoverCache(hist.ID)
	_ = e.db.UpdateHistoryAction(ctx, hist.ID, "deleted_emby", "Emby 联动删除")
	return cloudFiles, cloudDirs, localFiles, localDirs, nil
}

func (e *Engine) executeEmbySingleFileDeleteLocked(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	roots []db.LibraryRoot,
	liveScope string,
	ev *emby.WebhookEvent,
	embyPath, cloudPath string,
) {
	if hasUnsafePathSegment(cloudPath) || hasUnsafePathSegment(embyPath) {
		e.logf("WARN", "emby", 0, "Emby 单文件删除包含非法路径穿越段，已拒绝: %s", cloudPath)
		return
	}
	cloudDir := pathDirDisplay(cloudPath)
	baseName := path.Base(normalizeDisplaySlash(cloudPath))
	if cloudDir == "" || baseName == "" || baseName == "." || baseName == ".." || baseName == "/" {
		e.logf("WARN", "emby", 0, "Emby 单文件删除路径无效，已跳过: %s", cloudPath)
		return
	}
	if isRecyclePath(cfg, cloudPath) || isRecyclePath(cfg, cloudDir) || isRecycleEntryName(cfg, baseName) {
		e.logf("WARN", "emby", 0, "Emby 删除路径位于回收站内，已拒绝: %s", cloudPath)
		return
	}

	isStrm := strings.EqualFold(path.Ext(baseName), ".strm")
	wantStem := strings.ToLower(videoStem(baseName))
	if wantStem == "" {
		e.logf("WARN", "emby", 0, "无法解析 Emby 删除文件名主干，已跳过: %s", cloudPath)
		return
	}

	items, err := e.db.FindMediaItemsByTargetDir(ctx, cloudDir)
	if err != nil {
		e.logf("WARN", "emby", 0, "Emby 单文件删除查询媒体索引失败 (%s): %v", cloudDir, err)
		return
	}
	if len(items) == 0 && strings.TrimSpace(ev.Item.ID) != "" {
		if byEmby, bErr := e.db.FindMediaItemByEmbyItemID(ctx, ev.Item.ID); bErr == nil && byEmby != nil && samePathKey(byEmby.TargetDir, cloudDir) {
			items = []db.MediaItem{*byEmby}
		}
	}

	// Subcase 2a: Match against indexed MediaItems in cloudDir.
	type matchedItemFile struct {
		item       db.MediaItem
		file       db.MediaFile
		allFiles   []db.MediaFile
		videoFiles []db.MediaFile
	}
	var matches []matchedItemFile
	for _, it := range items {
		files, fErr := e.db.ListMediaFiles(ctx, it.ID)
		if fErr != nil {
			continue
		}
		videoFiles := filterItemVideoMediaFiles(files)
		for _, vf := range videoFiles {
			if matchesTargetFileName(vf.FileName, baseName, wantStem, isStrm) {
				matches = append(matches, matchedItemFile{
					item:       it,
					file:       vf,
					allFiles:   files,
					videoFiles: videoFiles,
				})
			}
		}
	}

	if len(matches) > 1 {
		e.logf("WARN", "emby", 0, "同目录存在多个同名不同扩展名视频，已拒绝歧义删除: %s", cloudPath)
		return
	}

	if len(matches) == 1 {
		m := matches[0]
		if len(m.videoFiles) <= 1 {
			// Single-video movie OR the LAST remaining video of a multi-video CN collection: purge whole work!
			res, pErr := e.purgeMediaItemLocked(ctx, cfg, client, &m.item, purgeExecutionOptions{
				DeleteLocalStrm:   true,
				NotifyEmby:        false,
				HistoryAction:     "deleted_emby",
				HistoryMessage:    "Emby 联动删除",
				RecordSelfDeleted: false,
				LogModule:         "emby",
			})
			if pErr != nil {
				e.logf("WARN", "emby", 0, "Emby 联动彻底删除作品失败 (%s): %v", cloudPath, pErr)
				return
			}
			e.notifyEmbyDeleteSuccess(ctx, cfg, fmt.Sprintf("Emby 已联动删除作品 %s（云盘 %d 文件/%d 目录，本地 %d 文件/%d 目录）", m.item.TargetDir, res.CloudDeletedFiles, res.CloudDeletedDirs, res.LocalDeletedFiles, res.LocalDeletedDirs), map[string]any{
				"mode":                "item_full",
				"item_id":             m.item.ID,
				"cloud_path":          cloudPath,
				"emby_path":           embyPath,
				"cloud_deleted_files": res.CloudDeletedFiles,
				"cloud_deleted_dirs":  res.CloudDeletedDirs,
				"local_deleted_files": res.LocalDeletedFiles,
				"local_deleted_dirs":  res.LocalDeletedDirs,
			})
			return
		}

		// Multi-video folder: delete ONLY this 1 video + its stem sidecars/subtitles!
		if strings.TrimSpace(m.item.StorageScope) != "" &&
			db.NormalizeStorageScope(m.item.StorageScope) != db.NormalizeStorageScope(liveScope) {
			e.logf("WARN", "emby", 0, "Emby 联动删除单视频被拒绝：存储范围不匹配 (%s)", cloudPath)
			return
		}

		pacer := e.newPacerWithBackoff(ctx, cfg, false, nil)
		stemSet := map[string]struct{}{wantStem: {}}
		otherSiblingStems := make(map[string]struct{})
		for _, vf := range m.videoFiles {
			if vf.ID == m.file.ID {
				continue
			}
			if st := strings.ToLower(videoStem(vf.FileName)); st != "" && st != wantStem {
				otherSiblingStems[st] = struct{}{}
			}
		}
		cloudDeleted := 0

		targetDirID, liveEntries, dirMissing, rErr := resolvePurgeTargetDir(ctx, client, m.item.TargetDir, m.item.TargetDirID)
		if rErr != nil {
			e.logf("WARN", "emby", 0, "Emby 联动删除单视频列举目录失败 (%s): %v", cloudDir, rErr)
			return
		}
		if !dirMissing && targetDirID != "" {
			byPath := isPathBasedBackend(client.BackendName())
			byID := make(map[string]storage.Entry, len(liveEntries))
			byNormID := make(map[string]storage.Entry, len(liveEntries))
			byLowerName := make(map[string]storage.Entry, len(liveEntries))
			for _, ent := range liveEntries {
				if ent.IsDir || isRecycleEntryName(cfg, ent.Name) {
					continue
				}
				byID[ent.ID] = ent
				if byPath {
					byNormID[strings.ToLower(normalizeDisplaySlash(ent.ID))] = ent
				}
				byLowerName[strings.ToLower(ent.Name)] = ent
				if cleaner.IsVideo(ent.Name) && !isTrailerFileName(ent.Name) {
					if st := strings.ToLower(videoStem(ent.Name)); st != "" && st != wantStem {
						otherSiblingStems[st] = struct{}{}
					}
				}
			}

			seen := make(map[string]struct{})
			deleteIDs := make([]string, 0, 4)
			addEntry := func(ent storage.Entry) {
				if ent.IsDir || ent.ID == "" || isRecycleEntryName(cfg, ent.Name) {
					return
				}
				if _, dup := seen[ent.ID]; dup {
					return
				}
				seen[ent.ID] = struct{}{}
				deleteIDs = append(deleteIDs, ent.ID)
			}

			if ent, ok := matchLiveEntry(byID, byNormID, byLowerName, byPath, m.file.StorageFileID, m.file.FilePath, m.file.FileName); ok {
				addEntry(ent)
			}
			for _, ent := range liveEntries {
				if ent.IsDir || isRecycleEntryName(cfg, ent.Name) {
					continue
				}
				if isItemSpecificSidecarNameExcluding(ent.Name, stemSet, otherSiblingStems) {
					addEntry(ent)
				}
			}

			if len(deleteIDs) > 0 {
				cnt, dErr := deleteCloudFileBatches(ctx, client, deleteIDs, pacer, "Emby 联动删除合集单视频: "+m.file.FileName)
				if dErr != nil {
					e.logf("WARN", "emby", 0, "Emby 联动删除云盘单视频失败 (%s): %v", cloudPath, dErr)
					return
				}
				cloudDeleted = cnt
			}
		}

		// Clean ONLY local stem files (.strm, <stem>-poster.*, <stem>.nfo, matching subtitles).
		relDir := derivePurgeItemRelDir(cfg, roots, &m.item)
		localTargets := resolvePurgeLocalTargetsWithEmbyHint(cfg, m.item.CategoryID, m.item.TargetDir, relDir, embyPath)
		localDeleted := 0
		for _, lt := range localTargets {
			lf, _, _ := cleanLocalMediaDir(cfg, lt.rootDir, lt.localDir, stemSet, otherSiblingStems, true)
			localDeleted += lf
		}

		// Update DB: delete the matched video file and any matching subtitle media_files rows.
		if err := e.db.DeleteMediaFile(ctx, m.file.ID); err != nil && !errors.Is(err, sql.ErrNoRows) {
			e.logf("WARN", "emby", 0, "Emby 联动删除更新媒体文件索引失败 (file #%d): %v", m.file.ID, err)
		}
		for _, f := range m.allFiles {
			if f.ID == m.file.ID {
				continue
			}
			if (strings.EqualFold(f.Kind, "subtitle") || strm.IsSubtitle(f.FileName)) && matchesSubtitleForStemExcluding(f.FileName, wantStem, otherSiblingStems) {
				_ = e.db.DeleteMediaFile(ctx, f.ID)
			}
		}

		remainingVideos := len(m.videoFiles) - 1
		e.logf("INFO", "emby", 0, "Emby 联动删除合集单视频: %s/%s（目录剩余 %d 个视频已保留）", cloudDir, m.file.FileName, remainingVideos)
		e.notifyEmbyDeleteSuccess(ctx, cfg, fmt.Sprintf("Emby 已联动删除合集单视频 %s/%s（云盘删除 %d 文件，本地删除 %d 文件，剩余 %d 个视频已保留）", cloudDir, m.file.FileName, cloudDeleted, localDeleted, remainingVideos), map[string]any{
			"mode":                "single_video",
			"item_id":             m.item.ID,
			"cloud_path":          cloudPath,
			"emby_path":           embyPath,
			"cloud_deleted_files": cloudDeleted,
			"local_deleted_files": localDeleted,
			"remaining_videos":    remainingVideos,
		})
		return
	}

	// Subcase 2b: Not matched in media_items — fallback to history / unique stem match inside configured LibraryDir/ExtraSyncDir.
	if !isStrictlyInsideConfiguredLibrary(cfg, roots, cloudDir) {
		e.logf("WARN", "emby", 0, "Emby 未索引文件不在已配置媒体库子目录内，已拒绝删除: %s", cloudPath)
		return
	}

	dirID, liveEntries, dirMissing, rErr := resolvePurgeTargetDir(ctx, client, cloudDir, "")
	if rErr != nil {
		e.logf("WARN", "emby", 0, "Emby 联动删除列举云盘目录失败 (%s): %v", cloudDir, rErr)
		return
	}
	if dirMissing || dirID == "" {
		e.logf("INFO", "emby", 0, "云盘文件已不存在，跳过: %s", cloudPath)
		return
	}

	var matchedVideos []storage.Entry
	var otherLiveVideos int
	otherFallbackStems := make(map[string]struct{})
	for _, ent := range liveEntries {
		if ent.IsDir || isRecycleEntryName(cfg, ent.Name) {
			continue
		}
		if !cleaner.IsVideo(ent.Name) || isTrailerFileName(ent.Name) {
			continue
		}
		if matchesTargetFileName(ent.Name, baseName, wantStem, isStrm) {
			matchedVideos = append(matchedVideos, ent)
		} else {
			otherLiveVideos++
			if st := strings.ToLower(videoStem(ent.Name)); st != "" && st != wantStem {
				otherFallbackStems[st] = struct{}{}
			}
		}
	}
	if len(matchedVideos) == 0 {
		e.logf("INFO", "emby", 0, "云盘文件已不存在，跳过: %s", cloudPath)
		return
	}
	if len(matchedVideos) > 1 {
		e.logf("WARN", "emby", 0, "同目录存在多个同名不同扩展名视频，已拒绝歧义删除: %s", cloudPath)
		return
	}

	targetVideo := matchedVideos[0]
	hists, _ := e.db.FindHistoryByTargetDir(ctx, cloudDir)
	activeHists := filterActiveIngestedHistory(hists)
	cleanWholeFolder := otherLiveVideos == 0 && len(activeHists) == 1 && !isProtectedRootDir(cfg, roots, cloudDir)

	pacer := e.newPacerWithBackoff(ctx, cfg, false, nil)
	stemSet := map[string]struct{}{wantStem: {}}
	seen := make(map[string]struct{})
	deleteIDs := make([]string, 0, 8)
	addEntry := func(ent storage.Entry) {
		if ent.IsDir || ent.ID == "" || isRecycleEntryName(cfg, ent.Name) {
			return
		}
		if _, dup := seen[ent.ID]; dup {
			return
		}
		seen[ent.ID] = struct{}{}
		deleteIDs = append(deleteIDs, ent.ID)
	}
	addEntry(targetVideo)

	var extrafanartDir *storage.Entry
	for i := range liveEntries {
		ent := liveEntries[i]
		if isRecycleEntryName(cfg, ent.Name) {
			continue
		}
		if ent.IsDir {
			if cleanWholeFolder && strings.EqualFold(ent.Name, "extrafanart") {
				cp := ent
				extrafanartDir = &cp
			}
			continue
		}
		if isItemSpecificSidecarNameExcluding(ent.Name, stemSet, otherFallbackStems) {
			addEntry(ent)
		} else if cleanWholeFolder && isKuraKeepSidecarFile(ent.Name, stemSet, true) {
			addEntry(ent)
		}
	}
	if extrafanartDir != nil {
		if efEntries, efErr := client.ListDir(ctx, extrafanartDir.ID); efErr == nil {
			for _, ef := range efEntries {
				if !ef.IsDir && isImageFileName(ef.Name) {
					addEntry(ef)
				}
			}
		}
	}

	cloudDeleted, dErr := deleteCloudFileBatches(ctx, client, deleteIDs, pacer, "Emby 联动删除文件: "+targetVideo.Name)
	if dErr != nil {
		e.logf("WARN", "emby", 0, "Emby 联动删除云盘文件失败 (%s): %v", cloudPath, dErr)
		return
	}

	cloudDirs := 0
	if cleanWholeFolder {
		if extrafanartDir != nil {
			if removed, eErr := deleteCloudEmptyDir(ctx, client, pacer, extrafanartDir.ID, "Emby 联动清理空 extrafanart"); eErr == nil && removed {
				cloudDirs++
			}
		}
		if removed, eErr := deleteCloudEmptyDir(ctx, client, pacer, dirID, "Emby 联动清理空目录"); eErr == nil && removed {
			cloudDirs++
		}
	}

	matchedMeta := matchCloudTargetMeta(cfg, cloudDir)
	localTargets := resolvePurgeLocalTargetsWithEmbyHint(cfg, matchedMeta.categoryID, cloudDir, matchedMeta.relDir, embyPath)
	localDeleted := 0
	localDirs := 0
	for _, lt := range localTargets {
		lf, ld, _ := cleanLocalMediaDir(cfg, lt.rootDir, lt.localDir, stemSet, otherFallbackStems, !cleanWholeFolder)
		localDeleted += lf
		localDirs += ld
	}
	if cleanWholeFolder {
		localDeleted += e.removeHistoryCoverCache(activeHists[0].ID)
		_ = e.db.UpdateHistoryAction(ctx, activeHists[0].ID, "deleted_emby", "Emby 联动删除")
	}

	e.logf("INFO", "emby", 0, "Emby 联动删除完成: %s/%s (云盘 %d 文件/%d 目录，本地 %d 文件/%d 目录)", cloudDir, targetVideo.Name, cloudDeleted, cloudDirs, localDeleted, localDirs)
	e.notifyEmbyDeleteSuccess(ctx, cfg, fmt.Sprintf("Emby 已联动删除 %s/%s（云盘 %d 文件/%d 目录，本地 %d 文件/%d 目录）", cloudDir, targetVideo.Name, cloudDeleted, cloudDirs, localDeleted, localDirs), map[string]any{
		"mode":                "fallback_file",
		"cloud_path":          cloudPath,
		"emby_path":           embyPath,
		"cloud_deleted_files": cloudDeleted,
		"cloud_deleted_dirs":  cloudDirs,
		"local_deleted_files": localDeleted,
		"local_deleted_dirs":  localDirs,
	})
}

// --- Self-Delete Suppression, Dedup, and Circuit Breaker State ---

func (e *Engine) recordSelfDeletedPaths(
	cfg config.AppConfig,
	item *db.MediaItem,
	files []db.MediaFile,
	localTargets []localCleanupTarget,
	recordWholeFolder bool,
) {
	if e == nil || item == nil {
		return
	}
	cli := newEmbyClientFromConfig(cfg)
	now := e.nowFn()
	exp := now.Add(selfDeletedPathTTL)

	var exactKeys []string
	var dirKeys []string
	addExact := func(p string) {
		if k := normalizePathKey(p); k != "" {
			exactKeys = append(exactKeys, k)
		}
	}
	addDir := func(p string) {
		if k := normalizePathKey(p); k != "" {
			exactKeys = append(exactKeys, k)
			dirKeys = append(dirKeys, "dir:"+k)
		}
	}

	if recordWholeFolder && strings.TrimSpace(item.TargetDir) != "" {
		addDir(item.TargetDir)
		if mapped := cli.MapCloudPath(item.TargetDir); mapped != "" {
			addDir(mapped)
		}
		for _, lt := range localTargets {
			addDir(lt.localDir)
		}
	}

	for _, f := range files {
		if f.Kind != "video" && f.Kind != "strm" && !cleaner.IsVideo(f.FileName) && !strings.EqualFold(path.Ext(f.FileName), ".strm") {
			continue
		}
		cloudFile := joinBackendChildPath(item.TargetDir, f.FileName)
		addExact(cloudFile)
		if mapped := cli.MapCloudPath(cloudFile); mapped != "" {
			addExact(mapped)
		}
		if strings.TrimSpace(f.FilePath) != "" {
			addExact(f.FilePath)
			if mapped := cli.MapCloudPath(f.FilePath); mapped != "" {
				addExact(mapped)
			}
		}
		if strmName := strm.StrmFileNameForVideo(f.FileName); strmName != "" {
			cloudStrm := joinBackendChildPath(item.TargetDir, strmName)
			addExact(cloudStrm)
			if mapped := cli.MapCloudPath(cloudStrm); mapped != "" {
				addExact(mapped)
			}
			for _, lt := range localTargets {
				addExact(filepath.Join(lt.localDir, strmName))
			}
		}
	}

	e.purgeMu.Lock()
	defer e.purgeMu.Unlock()
	if e.selfDeletedPaths == nil {
		e.selfDeletedPaths = make(map[string]time.Time)
	}
	for k, t := range e.selfDeletedPaths {
		if now.After(t) {
			delete(e.selfDeletedPaths, k)
		}
	}
	for _, k := range exactKeys {
		e.selfDeletedPaths[k] = exp
	}
	for _, k := range dirKeys {
		e.selfDeletedPaths[k] = exp
	}
}

func (e *Engine) isSelfDeletedPath(rawPath string) bool {
	if e == nil {
		return false
	}
	k := normalizePathKey(rawPath)
	if k == "" {
		return false
	}
	now := e.nowFn()

	e.purgeMu.Lock()
	defer e.purgeMu.Unlock()
	if len(e.selfDeletedPaths) == 0 {
		return false
	}
	for key, exp := range e.selfDeletedPaths {
		if now.After(exp) {
			delete(e.selfDeletedPaths, key)
		}
	}
	if exp, ok := e.selfDeletedPaths[k]; ok && !now.After(exp) {
		return true
	}
	if exp, ok := e.selfDeletedPaths["dir:"+k]; ok && !now.After(exp) {
		return true
	}
	// Check parent directory match for folder-level purges (e.g. Purged folder /a/b, webhook reports /a/b/video.strm).
	if parent := parentOfNormalizedPathKey(k); parent != "" {
		if exp, ok := e.selfDeletedPaths["dir:"+parent]; ok && !now.After(exp) {
			return true
		}
	}
	return false
}

func (e *Engine) checkAndReserveWebhookDelete(rawPath string, maxOps int) (duplicate bool, circuitOpen bool, shouldAlert bool) {
	k := normalizePathKey(rawPath)
	now := e.nowFn()
	cutoff := now.Add(-webhookCircuitWindow)

	e.purgeMu.Lock()
	defer e.purgeMu.Unlock()

	if e.webhookDedup == nil {
		e.webhookDedup = make(map[string]time.Time)
	}
	for key, exp := range e.webhookDedup {
		if now.After(exp) {
			delete(e.webhookDedup, key)
		}
	}
	if k != "" {
		if exp, ok := e.webhookDedup[k]; ok && !now.After(exp) {
			return true, false, false
		}
	}

	kept := e.webhookDeleteTimes[:0]
	for _, ts := range e.webhookDeleteTimes {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}
	e.webhookDeleteTimes = kept

	if len(e.webhookDeleteTimes) >= maxOps {
		if e.webhookCircuitAlertAt.IsZero() || now.Sub(e.webhookCircuitAlertAt) >= webhookCircuitAlertTTL {
			e.webhookCircuitAlertAt = now
			shouldAlert = true
		}
		return false, true, shouldAlert
	}

	e.webhookDeleteTimes = append(e.webhookDeleteTimes, now)
	if k != "" {
		e.webhookDedup[k] = now.Add(webhookDeleteDedupTTL)
	}
	return false, false, false
}

// --- Emby Notifications ---

func (e *Engine) scheduleEmbyDeletedRefresh(cfg config.AppConfig, cloudPaths []string) bool {
	cli := newEmbyClientFromConfig(cfg)
	if !cli.Configured() || len(cloudPaths) == 0 {
		return false
	}
	cleanPaths := make([]string, 0, len(cloudPaths))
	seen := make(map[string]struct{}, len(cloudPaths))
	for _, p := range cloudPaths {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		k := normalizePathKey(trimmed)
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		cleanPaths = append(cleanPaths, trimmed)
	}
	if len(cleanPaths) == 0 {
		return false
	}

	e.bgWG.Add(1)
	go func() {
		defer e.bgWG.Done()
		rCtx, rCancel := context.WithTimeout(context.WithoutCancel(e.effectiveCtx()), 15*time.Second)
		defer rCancel()
		if err := cli.RefreshDeletedPaths(rCtx, cleanPaths); err != nil {
			e.logf("WARN", "emby", 0, "彻底删除后通知 Emby 刷新失败: %v", err)
		} else {
			e.logf("INFO", "emby", 0, "已通知 Emby 刷新 %d 个已删除路径", len(cleanPaths))
		}
	}()
	return true
}

func buildEmbyDeletedNotifyPaths(cfg config.AppConfig, item *db.MediaItem, files []db.MediaFile, sharedDir bool) []string {
	if item == nil || strings.TrimSpace(item.TargetDir) == "" {
		return nil
	}
	if !sharedDir {
		return []string{item.TargetDir}
	}
	paths := make([]string, 0, len(files))
	for _, f := range files {
		if f.Kind != "video" && f.Kind != "strm" && !cleaner.IsVideo(f.FileName) {
			continue
		}
		if cfg.Strm.Enabled {
			if strmName := strm.StrmFileNameForVideo(f.FileName); strmName != "" {
				paths = append(paths, joinBackendChildPath(item.TargetDir, strmName))
				continue
			}
		}
		paths = append(paths, firstNonEmpty(f.FilePath, joinBackendChildPath(item.TargetDir, f.FileName)))
	}
	return paths
}

func (e *Engine) notifyWebhookCircuitOpenAsync(cfg config.AppConfig, maxOps int, embyPath, cloudPath string) {
	if !cfg.Notify.Enabled {
		return
	}
	notifier := newNotifierFromConfig(cfg)
	if notifier == nil || len(notifier.ConfiguredChannels()) == 0 {
		return
	}
	e.bgWG.Add(1)
	go func() {
		defer e.bgWG.Done()
		nCtx, cancel := context.WithTimeout(context.WithoutCancel(e.effectiveCtx()), 15*time.Second)
		defer cancel()
		body := fmt.Sprintf("10 分钟内 Emby 删除联动已达安全上限 (%d 次)，已自动拦截后续删除：%s", maxOps, cloudPath)
		results := notifier.SendMessage(nCtx, "emby.delete_circuit_open", "KuraKeep Emby 删除联动安全熔断", body, map[string]any{
			"max_ops":    maxOps,
			"cloud_path": cloudPath,
			"emby_path":  embyPath,
		})
		for _, r := range results {
			if !r.OK {
				e.logf("WARN", "notify", 0, "发送 Emby 删除熔断告警失败 [%s]: %s", r.Channel, r.Message)
			}
		}
	}()
}

func (e *Engine) notifyEmbyDeleteSuccess(ctx context.Context, cfg config.AppConfig, message string, extra any) {
	if !cfg.Notify.Enabled || !cfg.Notify.NotifyOnSuccess {
		return
	}
	notifier := newNotifierFromConfig(cfg)
	if notifier == nil || len(notifier.ConfiguredChannels()) == 0 {
		return
	}
	nCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	results := notifier.SendMessage(nCtx, "emby.deleted", "KuraKeep Emby 联动删除完成", message, extra)
	for _, r := range results {
		if !r.OK {
			e.logf("WARN", "notify", 0, "发送 Emby 删除通知失败 [%s]: %s", r.Channel, r.Message)
		}
	}
}

// --- Reverse Mapping & Root Protection ---

func (e *Engine) reverseMapEmbyDeletePath(ctx context.Context, cfg config.AppConfig, cli *emby.Client, embyPath string) (string, bool) {
	if cli != nil {
		if cloudPath, ok := cli.ReverseMapEmbyPath(embyPath); ok && strings.TrimSpace(cloudPath) != "" {
			return normalizeDisplaySlash(cloudPath), true
		}
	}
	if !cfg.Strm.Enabled {
		return "", false
	}
	outputRoot := strings.TrimSpace(cfg.EffectiveStrmOutputRoot())
	if outputRoot == "" {
		return "", false
	}
	rel, ok := extractRelPathStrictlyUnder(outputRoot, embyPath)
	if !ok || rel == "" {
		return "", false
	}

	// 1. Check ExtraSyncDirs (longest LocalSubdir match wins).
	var (
		bestExtraCloud string
		bestExtraLen   int
	)
	for _, extra := range cfg.Strm.ExtraSyncDirs {
		if !extra.Enabled || strings.TrimSpace(extra.CloudDir) == "" {
			continue
		}
		sub := strings.Trim(strings.ReplaceAll(strings.TrimSpace(extra.LocalSubdir), `\`, "/"), "/")
		if sub == "" {
			normCloud := normalizeDisplaySlash(extra.CloudDir)
			if normCloud != "" && normCloud != "/" {
				sub = path.Base(normCloud)
			}
		}
		if sub == "" {
			continue
		}
		if suffix, matched := matchCaseInsensitiveRelPrefix(rel, sub); matched && len(sub) > bestExtraLen {
			bestExtraLen = len(sub)
			if suffix == "" {
				bestExtraCloud = normalizeDisplaySlash(extra.CloudDir)
			} else {
				bestExtraCloud = joinBackendChildPath(extra.CloudDir, suffix)
			}
		}
	}
	if bestExtraCloud != "" {
		return normalizeDisplaySlash(bestExtraCloud), true
	}

	layout := strings.ToLower(strings.TrimSpace(cfg.Strm.LayoutMode))
	if layout == "" {
		layout = config.StrmLayoutPreserveCategory
	}

	// 2. Check prefix_map rules when configured.
	if layout == config.StrmLayoutPrefixMap {
		var (
			bestRuleCloud string
			bestRuleLen   int
		)
		for _, rule := range cfg.Strm.PrefixRules {
			sub := strings.Trim(strings.ReplaceAll(strings.TrimSpace(rule.LocalSubdir), `\`, "/"), "/")
			cp := normalizeDisplaySlash(rule.CloudPrefix)
			if sub == "" || cp == "" {
				continue
			}
			if suffix, matched := matchCaseInsensitiveRelPrefix(rel, sub); matched && len(sub) > bestRuleLen {
				bestRuleLen = len(sub)
				if suffix == "" {
					bestRuleCloud = cp
				} else {
					bestRuleCloud = joinBackendChildPath(cp, suffix)
				}
			}
		}
		if bestRuleCloud != "" {
			return normalizeDisplaySlash(bestRuleCloud), true
		}
	}

	// 3. Match enabled categories according to layout mode.
	cats := cfg.EnabledCategories()
	if layout == config.StrmLayoutFlatLegacy {
		var withLib []config.CategoryConfig
		for _, cat := range cats {
			if strings.TrimSpace(cat.LibraryDir) != "" {
				withLib = append(withLib, cat)
			}
		}
		if len(withLib) == 1 {
			return normalizeDisplaySlash(joinBackendChildPath(withLib[0].LibraryDir, rel)), true
		}
		// Multiple categories under flat_legacy: probe media_items by parent dir or folder dir.
		relDir := rel
		if path.Ext(rel) != "" {
			relDir = path.Dir(rel)
			if relDir == "." {
				relDir = ""
			}
		}
		for _, cat := range withLib {
			candDir := normalizeDisplaySlash(cat.LibraryDir)
			if relDir != "" {
				candDir = normalizeDisplaySlash(joinBackendChildPath(cat.LibraryDir, relDir))
			}
			if items, err := e.db.FindMediaItemsByTargetDir(ctx, candDir); err == nil && len(items) > 0 {
				return normalizeDisplaySlash(joinBackendChildPath(cat.LibraryDir, rel)), true
			}
		}
		return "", false
	}

	// preserve_category (and prefix_map fallback).
	for _, cat := range cats {
		if strings.TrimSpace(cat.LibraryDir) == "" {
			continue
		}
		sub := purgeCategorySubdirName(cat)
		if sub == "" {
			continue
		}
		if suffix, matched := matchCaseInsensitiveRelPrefix(rel, sub); matched {
			if suffix == "" {
				return normalizeDisplaySlash(cat.LibraryDir), true
			}
			return normalizeDisplaySlash(joinBackendChildPath(cat.LibraryDir, suffix)), true
		}
	}
	return "", false
}

func purgeCategorySubdirName(cat config.CategoryConfig) string {
	candidates := make([]string, 0, 3)
	if lib := normalizeDisplaySlash(cat.LibraryDir); lib != "" && lib != "/" {
		base := strings.TrimSpace(path.Base(lib))
		if base != "" && base != "/" && base != "." && base != ".." {
			candidates = append(candidates, base)
		}
	}
	if name := strings.TrimSpace(cat.Name); name != "" {
		candidates = append(candidates, name)
	}
	if id := strings.TrimSpace(cat.ID); id != "" {
		candidates = append(candidates, id)
	}
	for _, raw := range candidates {
		cleaned := strings.TrimSpace(strings.NewReplacer("/", "_", `\`, "_", ":", "_", "\x00", "").Replace(raw))
		if cleaned != "" && cleaned != "." && cleaned != ".." {
			return cleaned
		}
	}
	return ""
}

func isProtectedRootDir(cfg config.AppConfig, roots []db.LibraryRoot, targetPath string) bool {
	if hasUnsafePathSegment(targetPath) {
		return true
	}
	cand := normalizePathKey(targetPath)
	if cand == "" || cand == "/" || isRootSlashOrDrive(targetPath) || isRecyclePath(cfg, targetPath) {
		return true
	}
	protected := collectProtectedRootKeys(cfg, roots)
	_, isProt := protected[cand]
	return isProt
}

func collectProtectedRootKeys(cfg config.AppConfig, roots []db.LibraryRoot) map[string]struct{} {
	out := map[string]struct{}{
		"/": {},
	}
	add := func(p string) {
		if k := normalizePathKey(p); k != "" {
			out[k] = struct{}{}
		}
	}
	add(cfg.LocalRoot)
	add(cfg.JavLibrary)
	add(cfg.CnLibrary)
	add(cfg.MixedInbox)
	add(cfg.JavInbox)
	add(cfg.CnInbox)
	add(cfg.Replacement.RecycleDir)
	add(cfg.EffectiveStrmOutputRoot())
	add(cfg.Cover.LocalStrmRoot)
	add(cfg.Cover.LocalMountPrefix)
	add(cfg.Artwork.MetadataRoot)
	for _, cat := range cfg.EffectiveCategories() {
		add(cat.LibraryDir)
		add(cat.InboxDir)
	}
	for _, extra := range cfg.Strm.ExtraSyncDirs {
		add(extra.CloudDir)
	}
	for _, pm := range cfg.Emby.PathMappings {
		add(pm.CloudPrefix)
	}
	for _, rt := range roots {
		add(rt.RootPath)
	}
	return out
}

func isStrictlyInsideConfiguredLibrary(cfg config.AppConfig, roots []db.LibraryRoot, dirPath string) bool {
	if hasUnsafePathSegment(dirPath) {
		return false
	}
	cand := normalizePathKey(dirPath)
	if cand == "" || cand == "/" || isRecyclePath(cfg, dirPath) || isProtectedRootDir(cfg, roots, dirPath) {
		return false
	}
	var libRoots []string
	addRoot := func(p string) {
		if k := normalizePathKey(p); k != "" && k != "/" && !isRootSlashOrDrive(p) {
			libRoots = append(libRoots, k)
		}
	}
	for _, cat := range cfg.EnabledCategories() {
		addRoot(cat.LibraryDir)
	}
	addRoot(cfg.JavLibrary)
	addRoot(cfg.CnLibrary)
	for _, extra := range cfg.Strm.ExtraSyncDirs {
		if extra.Enabled {
			addRoot(extra.CloudDir)
		}
	}
	for _, rt := range roots {
		if strings.EqualFold(rt.RootKind, "library") {
			addRoot(rt.RootPath)
		}
	}
	for _, lr := range libRoots {
		if cand != lr && strings.HasPrefix(cand, lr+"/") {
			return true
		}
	}
	return false
}

// --- Cloud Helpers ---

func resolvePurgeTargetDir(ctx context.Context, client storage.Client, targetDir, targetDirID string) (dirID string, entries []storage.Entry, missing bool, err error) {
	if client == nil {
		return "", nil, false, errors.New("storage client is nil")
	}
	id := strings.TrimSpace(targetDirID)
	normTarget := normalizeDisplaySlash(targetDir)

	if id != "" {
		list, lErr := client.ListDir(ctx, id)
		if lErr == nil {
			return id, list, false, nil
		}
		if !isNotFoundError(lErr) {
			return "", nil, false, lErr
		}
		// Fallback to ResolveDir if TargetDirID differed from TargetDir path.
		if normTarget == "" || strings.EqualFold(normalizeDisplaySlash(id), normTarget) {
			return "", nil, true, nil
		}
	}

	if normTarget == "" {
		return "", nil, true, nil
	}
	resolved, rErr := client.ResolveDir(ctx, normTarget)
	if rErr != nil {
		if isNotFoundError(rErr) {
			return "", nil, true, nil
		}
		return "", nil, false, rErr
	}
	list, lErr := client.ListDir(ctx, resolved)
	if lErr != nil {
		if isNotFoundError(lErr) {
			return "", nil, true, nil
		}
		return "", nil, false, lErr
	}
	return resolved, list, false, nil
}

func deleteCloudFileBatches(ctx context.Context, client storage.Client, ids []string, pacer *storage.Pacer, label string) (int, error) {
	deleted := 0
	for start := 0; start < len(ids); start += purgeCloudDeleteChunk {
		end := min(start+purgeCloudDeleteChunk, len(ids))
		chunk := ids[start:end]
		if err := client.Delete(ctx, chunk, pacer, fmt.Sprintf("%s (%d 个文件)", label, len(chunk))); err != nil {
			return deleted, err
		}
		deleted += len(chunk)
	}
	return deleted, nil
}

func deleteCloudEmptyDir(ctx context.Context, client storage.Client, pacer *storage.Pacer, dirID, label string) (bool, error) {
	if strings.TrimSpace(dirID) == "" || dirID == "/" || dirID == "0" {
		return false, nil
	}
	remaining, err := client.ListDir(ctx, dirID)
	if err != nil {
		if isNotFoundError(err) {
			return false, nil
		}
		return false, err
	}
	if len(remaining) > 0 {
		return false, nil
	}
	if sd, ok := client.(storage.SafeDeleteClient); ok {
		err = sd.DeleteEmptyDir(ctx, dirID, pacer, label)
		if err != nil {
			if errors.Is(err, storage.ErrDirNotEmpty) || errors.Is(err, storage.ErrNotDirectory) || isNotFoundError(err) {
				return false, nil
			}
			return false, err
		}
		return true, nil
	}
	if err := client.Delete(ctx, []string{dirID}, pacer, label); err != nil {
		if isNotFoundError(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func matchLiveEntry(
	byID map[string]storage.Entry,
	byNormID map[string]storage.Entry,
	byLowerName map[string]storage.Entry,
	byPath bool,
	fileID, filePath, fileName string,
) (storage.Entry, bool) {
	if id := strings.TrimSpace(fileID); id != "" {
		if ent, ok := byID[id]; ok {
			return ent, true
		}
		if byPath {
			if ent, ok := byNormID[strings.ToLower(normalizeDisplaySlash(id))]; ok {
				return ent, true
			}
		}
	}
	if fp := strings.TrimSpace(filePath); fp != "" && byPath {
		if ent, ok := byNormID[strings.ToLower(normalizeDisplaySlash(fp))]; ok {
			return ent, true
		}
	}
	if fn := strings.TrimSpace(fileName); fn != "" {
		base := path.Base(strings.ReplaceAll(fn, `\`, "/"))
		if ent, ok := byLowerName[strings.ToLower(base)]; ok {
			return ent, true
		}
	}
	return storage.Entry{}, false
}

// --- Local STRM / Sidecar / Cover Cache Cleanup ---

func derivePurgeItemRelDir(cfg config.AppConfig, roots []db.LibraryRoot, item *db.MediaItem) string {
	if item == nil {
		return ""
	}
	if item.RootID > 0 {
		for _, rt := range roots {
			if rt.ID == item.RootID && strings.TrimSpace(rt.RootPath) != "" {
				if rel := relPathUnderLib(item.TargetDir, rt.RootPath); rel != "" {
					return rel
				}
				break
			}
		}
	}
	return deriveMediaItemRelDir(cfg, item.CategoryID, item.TargetDir)
}

func resolvePurgeLocalTargets(cfg config.AppConfig, categoryID, targetDir, relDir string) []localCleanupTarget {
	var targets []localCleanupTarget
	seen := make(map[string]struct{})
	add := func(rootDir, localDir string) {
		r := strings.TrimSpace(rootDir)
		d := strings.TrimSpace(localDir)
		if r == "" || d == "" {
			return
		}
		absRoot, errR := filepath.Abs(r)
		absDir, errD := filepath.Abs(d)
		if errR != nil || errD != nil {
			return
		}
		absRoot = filepath.Clean(absRoot)
		absDir = filepath.Clean(absDir)
		if !isPathStrictlyInside(absRoot, absDir) {
			return
		}
		key := normalizeStrmFSKey(absRoot) + "::" + normalizeStrmFSKey(absDir)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		targets = append(targets, localCleanupTarget{rootDir: absRoot, localDir: absDir})
	}

	strmRelDir := resolveEngineLocalStrmRelDir(cfg, categoryID, targetDir, relDir)
	if cfg.Strm.Enabled {
		if outRoot, err := strm.ResolveOutputRoot(cfg); err == nil && outRoot != "" {
			matched := matchCloudTargetMeta(cfg, targetDir)
			if matched.isExtra {
				if d, dErr := strm.ResolveExtraDirLocalPath(outRoot, matched.extraSubdir, matched.extraSuffix); dErr == nil {
					add(outRoot, d)
				}
			} else if d, dErr := strm.ResolveLocalDir(cfg, categoryID, targetDir, relDir); dErr == nil {
				add(outRoot, d)
			}
		}
	}

	if covRoot := strings.TrimSpace(cfg.Cover.LocalStrmRoot); covRoot != "" {
		if relDir != "" {
			if d, err := cover.ResolveLocalStrmDir(covRoot, relDir); err == nil {
				add(covRoot, d)
			}
		}
		if strmRelDir != "" && strmRelDir != relDir {
			if d, err := cover.ResolveLocalStrmDir(covRoot, strmRelDir); err == nil {
				add(covRoot, d)
			}
		}
	}

	if metaRoot := strings.TrimSpace(cfg.Artwork.MetadataRoot); metaRoot != "" {
		if relDir != "" {
			if d, err := cover.ResolveLocalStrmDir(metaRoot, relDir); err == nil {
				add(metaRoot, d)
			}
		}
		if strmRelDir != "" && strmRelDir != relDir {
			if d, err := cover.ResolveLocalStrmDir(metaRoot, strmRelDir); err == nil {
				add(metaRoot, d)
			}
		}
	}

	return targets
}

func resolvePurgeLocalTargetsWithEmbyHint(cfg config.AppConfig, categoryID, targetDir, relDir, embyPath string) []localCleanupTarget {
	targets := resolvePurgeLocalTargets(cfg, categoryID, targetDir, relDir)
	if outRoot := strings.TrimSpace(cfg.EffectiveStrmOutputRoot()); outRoot != "" && strings.TrimSpace(embyPath) != "" && !hasUnsafePathSegment(embyPath) {
		candDir := filepath.Dir(filepath.FromSlash(strings.ReplaceAll(strings.TrimSpace(embyPath), `\`, "/")))
		if absRoot, errR := filepath.Abs(outRoot); errR == nil {
			if absDir, errD := filepath.Abs(candDir); errD == nil && isPathStrictlyInside(absRoot, absDir) {
				exists := false
				wantKey := normalizeStrmFSKey(absRoot) + "::" + normalizeStrmFSKey(absDir)
				for _, t := range targets {
					if normalizeStrmFSKey(t.rootDir)+"::"+normalizeStrmFSKey(t.localDir) == wantKey {
						exists = true
						break
					}
				}
				if !exists {
					targets = append(targets, localCleanupTarget{rootDir: filepath.Clean(absRoot), localDir: filepath.Clean(absDir)})
				}
			}
		}
	}
	return targets
}

func collectProtectedLocalSubdirRoots(cfg config.AppConfig, rootDir string) map[string]struct{} {
	protected := map[string]struct{}{
		normalizeStrmFSKey(rootDir): {},
	}
	addSub := func(sub string) {
		cleanSub := strings.Trim(strings.ReplaceAll(strings.TrimSpace(sub), `\`, "/"), "/")
		if cleanSub == "" || hasUnsafePathSegment(cleanSub) {
			return
		}
		joined := filepath.Join(rootDir, filepath.FromSlash(cleanSub))
		if absJoined, err := filepath.Abs(joined); err == nil && isPathStrictlyInside(rootDir, absJoined) {
			protected[normalizeStrmFSKey(absJoined)] = struct{}{}
		}
	}

	strmRoot := strings.TrimSpace(cfg.EffectiveStrmOutputRoot())
	covRoot := strings.TrimSpace(cfg.Cover.LocalStrmRoot)
	isStrmOrCovRoot := false
	for _, candidate := range []string{strmRoot, covRoot} {
		if candidate == "" {
			continue
		}
		if absCand, err := filepath.Abs(candidate); err == nil && normalizeStrmFSKey(absCand) == normalizeStrmFSKey(rootDir) {
			isStrmOrCovRoot = true
			break
		}
	}
	if !isStrmOrCovRoot {
		return protected
	}

	layout := strings.ToLower(strings.TrimSpace(cfg.Strm.LayoutMode))
	if layout == "" {
		layout = config.StrmLayoutPreserveCategory
	}
	if layout == config.StrmLayoutPreserveCategory || layout == config.StrmLayoutPrefixMap {
		for _, cat := range cfg.EffectiveCategories() {
			addSub(purgeCategorySubdirName(cat))
		}
	}
	for _, rule := range cfg.Strm.PrefixRules {
		addSub(rule.LocalSubdir)
	}
	for _, extra := range cfg.Strm.ExtraSyncDirs {
		sub := strings.TrimSpace(extra.LocalSubdir)
		if sub == "" && strings.TrimSpace(extra.CloudDir) != "" {
			normCloud := normalizeDisplaySlash(extra.CloudDir)
			if normCloud != "" && normCloud != "/" {
				sub = path.Base(normCloud)
			}
		}
		addSub(sub)
	}
	return protected
}

func cleanLocalMediaDir(
	cfg config.AppConfig,
	rootDir, localDir string,
	videoStems map[string]struct{},
	otherSiblingStems map[string]struct{},
	sharedDir bool,
) (deletedFiles int, deletedDirs int, warnings []string) {
	if !isPathStrictlyInside(rootDir, localDir) {
		return 0, 0, nil
	}
	if err := ensureLocalDirSafeInside(rootDir, localDir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, 0, nil
		}
		return 0, 0, []string{fmt.Sprintf("跳过不安全的本地目录 %s: %v", localDir, err)}
	}

	overlapsRealStorage := overlapsLocalStorageDir(cfg, localDir)
	entries, err := os.ReadDir(localDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, 0, nil
		}
		return 0, 0, []string{fmt.Sprintf("读取本地目录 %s 失败: %v", localDir, err)}
	}

	// Merge any sibling .strm stems present on disk when operating in sharedDir mode so dotted prefixes (02 vs 02.1) stay safe.
	effectiveOtherStems := otherSiblingStems
	clonedOtherStems := false
	if sharedDir {
		for _, ent := range entries {
			if ent.IsDir() || !strings.EqualFold(filepath.Ext(ent.Name()), ".strm") {
				continue
			}
			st := strings.ToLower(videoStem(ent.Name()))
			if st == "" {
				continue
			}
			if _, owned := videoStems[st]; !owned {
				if !clonedOtherStems {
					cp := make(map[string]struct{}, len(otherSiblingStems)+1)
					for k := range otherSiblingStems {
						cp[k] = struct{}{}
					}
					effectiveOtherStems = cp
					clonedOtherStems = true
				}
				effectiveOtherStems[st] = struct{}{}
			}
		}
	}

	removeSafeFile := func(fullPath string) bool {
		if !isPathStrictlyInside(rootDir, fullPath) {
			return false
		}
		st, lErr := os.Lstat(fullPath)
		if lErr != nil || st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return false
		}
		if rmErr := os.Remove(fullPath); rmErr == nil {
			return true
		}
		return false
	}

	for _, ent := range entries {
		name := ent.Name()
		if isRecycleEntryName(cfg, name) {
			continue
		}
		fullPath := filepath.Join(localDir, name)
		st, lErr := os.Lstat(fullPath)
		if lErr != nil || st.Mode()&os.ModeSymlink != 0 {
			continue
		}

		if st.IsDir() {
			if !sharedDir && strings.EqualFold(name, "extrafanart") {
				if err := ensureLocalDirSafeInside(rootDir, fullPath); err != nil {
					continue
				}
				efEntries, efErr := os.ReadDir(fullPath)
				if efErr == nil {
					for _, ef := range efEntries {
						if ef.IsDir() || !isImageFileName(ef.Name()) {
							continue
						}
						if removeSafeFile(filepath.Join(fullPath, ef.Name())) {
							deletedFiles++
						}
					}
					if os.Remove(fullPath) == nil {
						deletedDirs++
					}
				}
			}
			continue
		}

		// Never delete real video files if localDir somehow overlaps with a real storage dir.
		if cleaner.IsVideo(name) {
			if overlapsRealStorage || sharedDir || !isTrailerFileName(name) {
				continue
			}
		}

		shouldDelete := false
		if sharedDir {
			if strings.EqualFold(filepath.Ext(name), ".strm") {
				_, shouldDelete = videoStems[strings.ToLower(videoStem(name))]
			} else if isItemSpecificSidecarNameExcluding(name, videoStems, effectiveOtherStems) {
				shouldDelete = true
			}
		} else {
			switch {
			case strings.EqualFold(filepath.Ext(name), ".strm"):
				shouldDelete = true
			case strm.IsSubtitle(name):
				shouldDelete = true
			case isKuraKeepSidecarFile(name, videoStems, true):
				shouldDelete = true
			}
		}

		if shouldDelete && removeSafeFile(fullPath) {
			deletedFiles++
		}
	}

	// Prune empty directories strictly upward inside rootDir, stopping at category / ExtraSyncDir roots (only when !sharedDir).
	if !sharedDir {
		protectedLocal := collectProtectedLocalSubdirRoots(cfg, rootDir)
		cur := filepath.Clean(localDir)
		for cur != "" && cur != "." && isPathStrictlyInside(rootDir, cur) {
			if _, stop := protectedLocal[normalizeStrmFSKey(cur)]; stop {
				break
			}
			if err := ensureLocalDirSafeInside(rootDir, cur); err != nil {
				break
			}
			if os.Remove(cur) != nil {
				break
			}
			deletedDirs++
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}

	return deletedFiles, deletedDirs, warnings
}

func ensureLocalDirSafeInside(rootDir, targetDir string) error {
	st, err := os.Lstat(targetDir)
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return errors.New("拒绝操作符号链接目录")
	}
	if !st.IsDir() {
		return errors.New("目标不是目录")
	}
	realRoot, errR := filepath.EvalSymlinks(rootDir)
	if errR != nil {
		return errR
	}
	realTarget, errT := filepath.EvalSymlinks(targetDir)
	if errT != nil {
		return errT
	}
	if !isPathStrictlyInside(realRoot, realTarget) {
		return errors.New("符号链接解析后越出根目录")
	}
	return nil
}

func overlapsLocalStorageDir(cfg config.AppConfig, localDir string) bool {
	absLocal, err := filepath.Abs(localDir)
	if err != nil {
		return false
	}
	absLocal = filepath.Clean(absLocal)
	for _, raw := range []string{cfg.LocalRoot, cfg.Cover.LocalMountPrefix} {
		other := strings.TrimSpace(raw)
		if other == "" {
			continue
		}
		absOther, oErr := filepath.Abs(other)
		if oErr != nil {
			continue
		}
		absOther = filepath.Clean(absOther)
		if normalizeStrmFSKey(absLocal) == normalizeStrmFSKey(absOther) ||
			isPathStrictlyInside(absOther, absLocal) ||
			isPathStrictlyInside(absLocal, absOther) {
			return true
		}
	}
	return false
}

func (e *Engine) coversCacheDir() string {
	if e != nil && e.db != nil {
		p := strings.TrimSpace(e.db.Path())
		if p != "" && p != ":memory:" {
			return filepath.Join(filepath.Dir(p), "covers")
		}
	}
	return filepath.Join(os.TempDir(), "kurakeep-covers", "covers")
}

func (e *Engine) cleanWebUICoverCache(ctx context.Context, item *db.MediaItem, assets []db.MediaAsset, sharedDir bool) int {
	if e == nil || item == nil {
		return 0
	}
	deleted := 0
	if item.HistoryID > 0 {
		deleted += e.removeHistoryCoverCache(item.HistoryID)
	}
	cacheDir := e.coversCacheDir()
	seen := make(map[string]struct{})
	for _, a := range assets {
		cf := strings.TrimSpace(a.CacheFile)
		if cf == "" || !isSafeFlatCacheFileName(cf) {
			continue
		}
		lower := strings.ToLower(cf)
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		if sharedDir {
			if strings.TrimSpace(a.LocalPath) == "" {
				continue
			}
			if refCnt, err := e.db.CountMediaAssetReferences(ctx, a.LocalPath, item.ID); err != nil || refCnt > 0 {
				continue
			}
		}
		if removeSafeFlatFile(cacheDir, cf) {
			deleted++
		}
	}
	return deleted
}

func (e *Engine) removeHistoryCoverCache(historyID int64) int {
	if historyID <= 0 {
		return 0
	}
	cacheDir := e.coversCacheDir()
	deleted := 0
	for _, name := range []string{
		cover.CachePosterName(historyID),
		fmt.Sprintf("h_%d_fanart.jpg", historyID),
	} {
		if removeSafeFlatFile(cacheDir, name) {
			deleted++
		}
	}
	return deleted
}

func isSafeFlatCacheFileName(name string) bool {
	s := strings.TrimSpace(name)
	if s == "" || s == "." || s == ".." || strings.ContainsAny(s, `/\\`+"\x00") {
		return false
	}
	return filepath.Base(s) == s
}

func removeSafeFlatFile(dir, fileName string) bool {
	if !isSafeFlatCacheFileName(fileName) {
		return false
	}
	fullPath := filepath.Join(dir, fileName)
	if !isPathStrictlyInside(dir, fullPath) {
		return false
	}
	st, err := os.Lstat(fullPath)
	if err != nil || st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return false
	}
	return os.Remove(fullPath) == nil
}

// --- Sidecar / Video / Path Matching Helpers ---

func collectItemVideoStems(files []db.MediaFile, item *db.MediaItem) map[string]struct{} {
	stems := make(map[string]struct{})
	for _, f := range files {
		if f.Kind == "video" || f.Kind == "strm" || cleaner.IsVideo(f.FileName) || strings.EqualFold(path.Ext(f.FileName), ".strm") {
			if st := strings.ToLower(videoStem(f.FileName)); st != "" {
				stems[st] = struct{}{}
			}
		}
	}
	if len(stems) == 0 && item != nil {
		if num := strings.TrimSpace(item.Number); num != "" {
			stems[strings.ToLower(num)] = struct{}{}
		}
	}
	return stems
}

func filterItemVideoMediaFiles(files []db.MediaFile) []db.MediaFile {
	var videos []db.MediaFile
	var strms []db.MediaFile
	for _, f := range files {
		switch strings.ToLower(strings.TrimSpace(f.Kind)) {
		case "video":
			videos = append(videos, f)
		case "strm":
			strms = append(strms, f)
		case "subtitle", "nfo":
		default:
			if cleaner.IsVideo(f.FileName) {
				videos = append(videos, f)
			}
		}
	}
	if len(videos) > 0 {
		return videos
	}
	return strms
}

func filterActiveIngestedHistory(hists []db.HistoryItem) []db.HistoryItem {
	out := make([]db.HistoryItem, 0, len(hists))
	for _, h := range hists {
		if !h.DryRun && strings.EqualFold(strings.TrimSpace(h.Action), "ingested") {
			out = append(out, h)
		}
	}
	return out
}

func matchesTargetFileName(candidateName, baseName, wantStem string, isStrm bool) bool {
	if !isStrm {
		return strings.EqualFold(strings.TrimSpace(candidateName), strings.TrimSpace(baseName))
	}
	return strings.EqualFold(videoStem(strings.TrimSpace(candidateName)), wantStem)
}

func isImageFileName(name string) bool {
	switch strings.ToLower(path.Ext(strings.TrimSpace(name))) {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif":
		return true
	default:
		return false
	}
}

func isTrailerFileName(name string) bool {
	trimmed := strings.TrimSpace(name)
	if !cleaner.IsVideo(trimmed) {
		return false
	}
	return strings.EqualFold(videoStem(trimmed), "trailer")
}

func matchesSubtitleForStem(fileName, stem string) bool {
	if !strm.IsSubtitle(fileName) || stem == "" {
		return false
	}
	subStem := strings.ToLower(videoStem(strings.TrimSpace(fileName)))
	want := strings.ToLower(stem)
	return subStem == want || strings.HasPrefix(subStem, want+".")
}

func matchesSubtitleForStemExcluding(fileName, stem string, otherVideoStems map[string]struct{}) bool {
	if !matchesSubtitleForStem(fileName, stem) {
		return false
	}
	if len(otherVideoStems) == 0 {
		return true
	}
	wantLen := len(strings.ToLower(stem))
	for other := range otherVideoStems {
		if len(other) > wantLen && matchesSubtitleForStem(fileName, other) {
			return false
		}
	}
	return true
}

func isItemSpecificSidecarName(name string, videoStems map[string]struct{}) bool {
	return isItemSpecificSidecarNameExcluding(name, videoStems, nil)
}

func isItemSpecificSidecarNameExcluding(name string, videoStems map[string]struct{}, otherVideoStems map[string]struct{}) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len(videoStems) == 0 {
		return false
	}
	lower := strings.ToLower(trimmed)
	ext := strings.ToLower(path.Ext(lower))
	if ext == ".nfo" {
		stem := strings.TrimSuffix(lower, ext)
		if stem == "movie" {
			return false
		}
		_, ok := videoStems[stem]
		return ok
	}
	if isImageFileName(lower) {
		stem := strings.TrimSuffix(lower, ext)
		for _, suffix := range []string{"-poster", "-fanart", "-thumb", "-clearlogo"} {
			if strings.HasSuffix(stem, suffix) {
				base := strings.TrimSuffix(stem, suffix)
				if _, ok := videoStems[base]; ok {
					return true
				}
			}
		}
		return false
	}
	if strm.IsSubtitle(lower) {
		for st := range videoStems {
			if matchesSubtitleForStemExcluding(lower, st, otherVideoStems) {
				return true
			}
		}
	}
	return false
}

func isKuraKeepSidecarFile(name string, videoStems map[string]struct{}, allowShared bool) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return false
	}
	if isItemSpecificSidecarName(trimmed, videoStems) {
		return true
	}
	if !allowShared {
		return false
	}
	lower := strings.ToLower(trimmed)
	ext := strings.ToLower(path.Ext(lower))
	if lower == "movie.nfo" {
		return true
	}
	if isTrailerFileName(lower) {
		return true
	}
	if isImageFileName(lower) {
		base := strings.TrimSuffix(lower, ext)
		switch base {
		case "poster", "fanart", "thumb", "clearlogo", "landscape", "banner", "folder":
			return true
		}
	}
	if strm.IsSubtitle(lower) {
		return true
	}
	return false
}

func assetBaseName(a db.MediaAsset) string {
	for _, raw := range []string{a.LocalPath, a.AssetKey, a.CloudFileID} {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		base := path.Base(strings.ReplaceAll(s, `\`, "/"))
		if base != "" && base != "." && base != "/" {
			return base
		}
	}
	return ""
}

func hasUnsafePathSegment(p string) bool {
	if strings.ContainsRune(p, '\x00') {
		return true
	}
	s := strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	for _, seg := range strings.Split(s, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

func containsRecycleSegment(p string) bool {
	s := strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	for _, seg := range strings.Split(s, "/") {
		if strings.EqualFold(strings.TrimSpace(seg), purgeRecycleDirName) {
			return true
		}
	}
	return false
}

func isRecycleEntryName(cfg config.AppConfig, name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return false
	}
	if strings.EqualFold(trimmed, purgeRecycleDirName) {
		return true
	}
	rec := strings.TrimSpace(cfg.Replacement.RecycleDir)
	if rec != "" && !strings.ContainsAny(rec, `/\`) && !strings.Contains(rec, ":") {
		return strings.EqualFold(trimmed, rec)
	}
	return false
}

func isRecyclePath(cfg config.AppConfig, p string) bool {
	if containsRecycleSegment(p) {
		return true
	}
	rec := strings.TrimSpace(cfg.Replacement.RecycleDir)
	if rec == "" {
		return false
	}
	if !strings.ContainsAny(rec, `/\`) && !strings.Contains(rec, ":") {
		s := strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
		for _, seg := range strings.Split(s, "/") {
			if strings.EqualFold(strings.TrimSpace(seg), rec) {
				return true
			}
		}
		return false
	}
	recKey := normalizePathKey(rec)
	candKey := normalizePathKey(p)
	if recKey == "" || candKey == "" {
		return false
	}
	return candKey == recKey || strings.HasPrefix(candKey, recKey+"/")
}

func isRootSlashOrDrive(p string) bool {
	s := strings.TrimSpace(p)
	if s == "" {
		return true
	}
	norm := strings.ReplaceAll(s, `\`, "/")
	for strings.Contains(norm, "//") && !strings.HasPrefix(norm, "//") {
		norm = strings.ReplaceAll(norm, "//", "/")
	}
	if norm == "/" || norm == "." || norm == ".." {
		return true
	}
	if len(norm) == 2 && norm[1] == ':' {
		return true
	}
	if len(norm) == 3 && norm[1] == ':' && norm[2] == '/' {
		return true
	}
	return false
}

func normalizePathKey(p string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	isUNC := (strings.HasPrefix(s, `\\`) && !strings.HasPrefix(s, `\\\`)) ||
		(strings.HasPrefix(s, "//") && !strings.HasPrefix(s, "///"))
	s = strings.ReplaceAll(s, `\`, "/")
	for strings.Contains(s, "//") {
		s = strings.ReplaceAll(s, "//", "/")
	}
	if isUNC {
		s = "/" + s
		if len(s) > 2 {
			s = strings.TrimRight(s, "/")
		}
		return strings.ToLower(s)
	}
	if len(s) >= 2 && s[1] == ':' && ((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z')) {
		if len(s) == 2 {
			return strings.ToLower(s) + "/"
		}
		rest := strings.TrimRight(s[2:], "/")
		if rest == "" {
			return strings.ToLower(s[:2]) + "/"
		}
		return strings.ToLower(s[:2] + rest)
	}
	if len(s) > 1 {
		s = strings.TrimRight(s, "/")
	}
	return strings.ToLower(s)
}

func samePathKey(a, b string) bool {
	ka := normalizePathKey(a)
	kb := normalizePathKey(b)
	return ka != "" && ka == kb
}

func parentOfNormalizedPathKey(k string) string {
	if k == "" || k == "/" {
		return ""
	}
	idx := strings.LastIndex(k, "/")
	if idx <= 0 {
		return ""
	}
	parent := k[:idx]
	if len(parent) == 2 && parent[1] == ':' {
		return parent + "/"
	}
	return parent
}

func extractRelPathStrictlyUnder(root, fullPath string) (string, bool) {
	if hasUnsafePathSegment(root) || hasUnsafePathSegment(fullPath) {
		return "", false
	}
	normRoot := normalizePathKey(root)
	if normRoot == "" {
		return "", false
	}
	// Preserve original casing of suffix while comparing prefix case-insensitively.
	rawFull := strings.ReplaceAll(strings.TrimSpace(fullPath), `\`, "/")
	for strings.Contains(rawFull, "//") && !strings.HasPrefix(rawFull, "//") {
		rawFull = strings.ReplaceAll(rawFull, "//", "/")
	}
	if len(rawFull) > 1 {
		rawFull = strings.TrimRight(rawFull, "/")
	}
	normFull := normalizePathKey(rawFull)
	if normFull == "" || normFull == normRoot {
		return "", false
	}
	prefix := normRoot
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	if !strings.HasPrefix(normFull, prefix) {
		return "", false
	}
	if normRoot == "/" {
		return strings.TrimLeft(rawFull, "/"), true
	}
	// Slice original rawFull from matching segment count to preserve original casing.
	rootSegs := strings.Split(strings.Trim(normRoot, "/"), "/")
	rawSegs := strings.Split(strings.Trim(rawFull, "/"), "/")
	if len(rawSegs) <= len(rootSegs) {
		return "", false
	}
	return strings.Join(rawSegs[len(rootSegs):], "/"), true
}

func matchCaseInsensitiveRelPrefix(rel, prefix string) (suffix string, matched bool) {
	r := strings.Trim(strings.ReplaceAll(strings.TrimSpace(rel), `\`, "/"), "/")
	p := strings.Trim(strings.ReplaceAll(strings.TrimSpace(prefix), `\`, "/"), "/")
	if r == "" || p == "" {
		return "", false
	}
	rl := strings.ToLower(r)
	pl := strings.ToLower(p)
	if rl == pl {
		return "", true
	}
	if strings.HasPrefix(rl, pl+"/") {
		pSegs := strings.Split(p, "/")
		rSegs := strings.Split(r, "/")
		if len(rSegs) <= len(pSegs) {
			return "", true
		}
		return strings.Join(rSegs[len(pSegs):], "/"), true
	}
	return "", false
}
