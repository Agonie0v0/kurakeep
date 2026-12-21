package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
)

const rollbackSafetyNote = "仅对本轮保留并移动的文件和目录执行有限回滚，已删除的冗余文件不会从云盘回收站恢复。"

// DuplicateGroupWithRecords pairs a DuplicateGroup row with its hydrated HistoryItem records.
type DuplicateGroupWithRecords struct {
	db.DuplicateGroup
	Records []db.HistoryItem `json:"records"`
}

// RewashPreviewItem describes one proposed CN directory rename.
type RewashPreviewItem struct {
	HistoryID int64  `json:"history_id"`
	DirID     string `json:"dir_id"`
	OldDir    string `json:"old_dir"`
	NewDir    string `json:"new_dir"`
	OldVideo  string `json:"old_video"`
	NewVideo  string `json:"new_video"`
	Conflict  bool   `json:"conflict"`
	Reason    string `json:"reason"`
}

// RewashPreviewResult matches POST /api/library/rewash/preview.
type RewashPreviewResult struct {
	DirRef     string              `json:"dir_ref"`
	Total      int                 `json:"total"`
	WillRename int                 `json:"will_rename"`
	Conflicts  int                 `json:"conflicts"`
	Items      []RewashPreviewItem `json:"items"`
}

// RewashExecuteItem is a single item requested for rename in POST /api/library/rewash/execute.
type RewashExecuteItem struct {
	HistoryID int64  `json:"history_id"`
	DirID     string `json:"dir_id"`
	OldDir    string `json:"old_dir"`
	NewDir    string `json:"new_dir"`
}

// RewashExecuteResult matches POST /api/library/rewash/execute.
type RewashExecuteResult struct {
	OK      bool     `json:"ok"`
	Renamed int      `json:"renamed"`
	Skipped int      `json:"skipped"`
	Errors  []string `json:"errors"`
}

// DeadlinksOverviewResult matches GET /api/deadlinks.
type DeadlinksOverviewResult struct {
	Items         []db.HistoryItem `json:"items"`
	CheckedCount  int              `json:"checked_count"`
	TotalIngested int              `json:"total_ingested"`
}

// DeadlinksScanResult matches POST /api/deadlinks/scan.
type DeadlinksScanResult struct {
	OK           bool   `json:"ok"`
	Checked      int    `json:"checked"`
	Missing      int    `json:"missing"`
	StoppedEarly bool   `json:"stopped_early"`
	Message      string `json:"message"`
}

// RunRollbackResult matches POST /api/runs/{id}/rollback.
type RunRollbackResult struct {
	OK       bool     `json:"ok"`
	Reverted int      `json:"reverted"`
	Skipped  int      `json:"skipped"`
	Failed   int      `json:"failed"`
	Errors   []string `json:"errors"`
	Note     string   `json:"note"`
}

func isStopRunError(err error) bool {
	if err == nil {
		return false
	}
	var stopErr *storage.StopRunError
	return errors.As(err, &stopErr)
}

// ScanDuplicates backfills empty fingerprints on ingested history and upserts duplicate groups.
func (e *Engine) ScanDuplicates(ctx context.Context) (int, error) {
	if e.db == nil {
		return 0, errors.New("database is nil")
	}
	var groups int
	err := e.WithMaintenanceTask(ctx, "scanning", "重复扫描", true, func(ctx context.Context) error {
		rows, err := e.db.ListIngestedForFingerprint(ctx)
		if err != nil {
			return err
		}

		grouped := make(map[string][]db.HistoryItem)
		for _, row := range rows {
			fp := strings.TrimSpace(row.Fingerprint)
			if fp == "" {
				if num := strings.ToUpper(strings.TrimSpace(row.JavNumber)); num != "" && (row.MediaType == mediaTypeJAV || (row.JavProvider != "" && row.MediaType != "")) {
					fp = strings.ToLower(strings.TrimSpace(row.MediaType)) + ":" + num
				} else {
					title := strings.TrimSpace(row.JavTitle)
					if title == "" {
						title = pathBaseDisplay(row.TargetDir)
					}
					fp = cleaner.ComputeCNFingerprint(row.OriginalName, title)
				}
				if fp != "" {
					_ = e.db.UpdateHistoryFingerprint(ctx, row.ID, fp)
					row.Fingerprint = fp
				}
			}
			if fp == "" {
				continue
			}
			grouped[fp] = append(grouped[fp], row)
		}

		for fp, members := range grouped {
			if len(members) < 2 {
				continue
			}
			sort.SliceStable(members, func(i, j int) bool {
				ri := cleaner.QualityRank(members[i].QualityTier)
				rj := cleaner.QualityRank(members[j].QualityTier)
				if ri != rj {
					return ri > rj
				}
				if members[i].FileSize != members[j].FileSize {
					return members[i].FileSize > members[j].FileSize
				}
				return members[i].ID > members[j].ID
			})
			historyIDs := make([]int64, len(members))
			for i, m := range members {
				historyIDs[i] = m.ID
			}
			grp := &db.DuplicateGroup{
				Fingerprint:   fp,
				MediaType:     members[0].MediaType,
				RecommendedID: members[0].ID,
				HistoryIDs:    historyIDs,
				Status:        "pending",
			}
			if err := e.db.UpsertDuplicateGroup(ctx, grp); err != nil {
				return err
			}
			groups++
		}

		if pendingGroups, pErr := e.db.ListDuplicateGroups(ctx, "pending"); pErr == nil {
			for _, pg := range pendingGroups {
				if len(grouped[strings.TrimSpace(pg.Fingerprint)]) < 2 {
					_ = e.db.UpdateDuplicateGroupStatus(ctx, pg.ID, "resolved")
				}
			}
		}
		return nil
	})
	return groups, err
}

// ListDuplicateGroups returns duplicate groups filtered by status alongside hydrated HistoryItem records.
func (e *Engine) ListDuplicateGroups(ctx context.Context, status string) ([]DuplicateGroupWithRecords, error) {
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	groups, err := e.db.ListDuplicateGroups(ctx, status)
	if err != nil {
		return nil, err
	}
	allHist, err := e.db.ListAllHistoryForExport(ctx, db.HistoryFilter{})
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]db.HistoryItem, len(allHist))
	for _, h := range allHist {
		byID[h.ID] = h
	}

	out := make([]DuplicateGroupWithRecords, 0, len(groups))
	for _, grp := range groups {
		records := make([]db.HistoryItem, 0, len(grp.HistoryIDs))
		for _, id := range grp.HistoryIDs {
			if rec, ok := byID[id]; ok {
				records = append(records, rec)
			}
		}
		out = append(out, DuplicateGroupWithRecords{
			DuplicateGroup: grp,
			Records:        records,
		})
	}
	return out, nil
}

// ResolveDuplicateGroup keeps either all copies or deletes unkept copies safely (strictly enforcing >=1 kept copy).
func (e *Engine) ResolveDuplicateGroup(ctx context.Context, groupID int64, action string, keepIDs []int64) (int, []string, error) {
	if e.db == nil {
		return 0, nil, errors.New("database is nil")
	}
	grp, err := e.db.GetDuplicateGroup(ctx, groupID)
	if err != nil {
		return 0, nil, err
	}
	action = strings.TrimSpace(action)
	if action == "keep_all" {
		if err := e.db.UpdateDuplicateGroupStatus(ctx, groupID, "keep_all"); err != nil {
			return 0, nil, err
		}
		return 0, nil, nil
	}
	if action != "keep_selected" {
		return 0, nil, fmt.Errorf("不支持的重复组处理方式: %s", action)
	}
	if len(keepIDs) == 0 {
		return 0, nil, errors.New("至少需要保留 1 条记录，不能清空全部版本")
	}

	memberSet := make(map[int64]struct{}, len(grp.HistoryIDs))
	for _, id := range grp.HistoryIDs {
		memberSet[id] = struct{}{}
	}
	keepSet := make(map[int64]struct{}, len(keepIDs))
	for _, id := range keepIDs {
		if _, ok := memberSet[id]; !ok {
			return 0, nil, fmt.Errorf("保留记录 #%d 不属于重复组 #%d", id, groupID)
		}
		keepSet[id] = struct{}{}
	}

	deleted := 0
	var errs []string
	err = e.WithMaintenanceTask(ctx, "cleaning", "重复文件清理", false, func(ctx context.Context) error {
		cfg, err := e.db.LoadConfig(ctx)
		if err != nil {
			return err
		}
		client, err := e.storageFactory(cfg)
		if err != nil {
			return err
		}
		defer closeIfCloser(client)
		scope := storageInstanceID(cfg, client)
		pacer := e.newPacerWithBackoff(ctx, cfg, false, nil)
		reserved := e.resolveReservedDirs(ctx, client, cfg)
		var retained, discarded []duplicateVersion
		for _, id := range grp.HistoryIDs {
			item, err := e.db.GetHistory(ctx, id)
			if err != nil {
				return err
			}
			_, keep := keepSet[id]
			if !keep && item.Action == "deleted_dup" {
				continue
			}
			version, err := e.planDuplicateVersion(ctx, client, scope, item)
			if err != nil {
				errs = append(errs, fmt.Sprintf("#%d 无法核验版本，已保留整组文件：%v", id, err))
				return nil
			}
			if keep {
				retained = append(retained, version)
			} else {
				discarded = append(discarded, version)
			}
		}
		for _, version := range discarded {
			if err := e.deleteDuplicateVersion(ctx, client, pacer, scope, version, retained); err != nil {
				errs = append(errs, fmt.Sprintf("#%d 清理中止：%v", version.item.ID, err))
				if isStopRunError(err) {
					e.recordRiskBackoffOutcome(ctx, cfg, true)
				}
				return nil
			}
			e.removeDuplicateVersionStrms(cfg, version, retained)
			deleted++
			dir := version.item.TargetDirID
			if dir != "" && dir != "/" && dir != "0" && !isReservedDirEntry(dir, true, reserved, isPathBasedBackend(client.BackendName())) {
				if err := rollbackDeleteEmptyDir(ctx, client, dir, pacer, "清理重复版本空目录"); err != nil && !errors.Is(err, storage.ErrDirNotEmpty) && !errors.Is(err, errRollbackDirSkipped) {
					errs = append(errs, fmt.Sprintf("#%d 已保留源目录：%v", version.item.ID, err))
					return nil
				}
			}
		}
		return e.db.UpdateDuplicateGroupStatus(ctx, groupID, "resolved")
	})
	return deleted, errs, err
}

// RewashPreview computes a dry-run rename plan for existing ingested clean-pipeline items using current word rules and aliases.
func (e *Engine) RewashPreview(ctx context.Context, dirRef string) (*RewashPreviewResult, error) {
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	aliases := e.loadTitleAliases(ctx)
	maxLen := cfg.Jav.MaxTitleLen
	if maxLen <= 0 {
		maxLen = 60
	}

	rows, err := e.db.ListIngestedByMediaTypes(ctx, cleanPipelineMediaTypes(cfg), 0)
	if err != nil {
		return nil, err
	}

	normRef := normalizeDisplaySlash(dirRef)

	filtered := make([]db.HistoryItem, 0, len(rows))
	existingDirs := make(map[string]int64, len(rows))
	for _, r := range rows {
		normTarget := normalizeDisplaySlash(r.TargetDir)
		existingDirs[strings.ToLower(normTarget)] = r.ID
		libDir := normalizeDisplaySlash(categoryLibraryDirForHistory(cfg, r.MediaType))
		if normRef != "" && !matchesDirPrefix(normTarget, libDir, normRef) {
			continue
		}
		filtered = append(filtered, r)
	}

	res := &RewashPreviewResult{
		DirRef: normRef,
		Total:  len(filtered),
		Items:  make([]RewashPreviewItem, 0),
	}

	targetOwner := make(map[string]int, len(filtered))
	for _, r := range filtered {
		oldDir := strings.TrimSpace(r.TargetDir)
		oldTitle := strings.TrimSpace(r.JavTitle)
		if oldTitle == "" {
			oldTitle = pathBaseDisplay(oldDir)
		}
		rawSrc := strings.TrimSpace(r.OriginalName)
		if rawSrc == "" {
			rawSrc = oldTitle
		}
		newTitle := sanitizeCNTitle(cleanCNTitleWithAliases(rawSrc, maxLen, cfg.Words, aliases, false, nil), maxLen)
		if newTitle == "" {
			newTitle = "未命名视频"
		}
		parentDir := pathDirDisplay(oldDir)
		newDir := joinDisplayPath(parentDir, newTitle)
		if normalizeDisplaySlash(newDir) == normalizeDisplaySlash(oldDir) {
			continue
		}

		oldVideo := firstVideoFileName(r.KeptFiles, oldTitle+".mp4")
		newVideo := newTitle + filepathExtLower(oldVideo)

		item := RewashPreviewItem{
			HistoryID: r.ID,
			DirID:     r.TargetDirID,
			OldDir:    oldDir,
			NewDir:    newDir,
			OldVideo:  oldVideo,
			NewVideo:  newVideo,
		}

		normNewLower := strings.ToLower(normalizeDisplaySlash(newDir))
		if strings.TrimSpace(r.TargetDirID) == "" {
			item.Conflict = true
			item.Reason = "缺少云盘目录 ID (target_dir_id)"
		} else if ownerID, exists := existingDirs[normNewLower]; exists && ownerID != r.ID {
			item.Conflict = true
			item.Reason = "目标目录已存在同名入库记录"
		} else if prevIdx, dup := targetOwner[normNewLower]; dup {
			item.Conflict = true
			item.Reason = "与其他待回洗目录目标重名"
			if !res.Items[prevIdx].Conflict {
				res.Items[prevIdx].Conflict = true
				res.Items[prevIdx].Reason = "与其他待回洗目录目标重名"
				res.Conflicts++
				res.WillRename--
			}
		} else {
			targetOwner[normNewLower] = len(res.Items)
		}

		if item.Conflict {
			res.Conflicts++
		} else {
			res.WillRename++
		}
		res.Items = append(res.Items, item)
	}
	return res, nil
}

// RewashExecute renames selected clean-pipeline directories and inner primary/sidecar files in cloud storage, local STRM mirror, and SQLite history.
func (e *Engine) RewashExecute(ctx context.Context, dirRef string, items []RewashExecuteItem) (*RewashExecuteResult, error) {
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	res := &RewashExecuteResult{
		OK:     true,
		Errors: make([]string, 0),
	}
	if len(items) == 0 {
		return res, nil
	}

	lockErr := e.WithMaintenanceTask(ctx, "organizing", "批量重洗命名", true, func(ctx context.Context) error {
		cfg, err := e.db.LoadConfig(ctx)
		if err != nil {
			return err
		}
		maxLen := cfg.Jav.MaxTitleLen
		if maxLen <= 0 {
			maxLen = 60
		}
		allRows, err := e.db.ListIngestedByMediaTypes(ctx, cleanPipelineMediaTypes(cfg), 0)
		if err != nil {
			return err
		}
		byID := make(map[int64]db.HistoryItem, len(allRows))
		for _, r := range allRows {
			byID[r.ID] = r
		}

		client, err := e.storageFactory(cfg)
		if err != nil {
			return err
		}
		defer closeIfCloser(client)

		pacer := e.newPacerWithBackoff(ctx, cfg, false, nil)
		isPathBased := isPathBasedBackend(client.BackendName())

		for _, it := range items {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			hist, ok := byID[it.HistoryID]
			if !ok {
				res.Skipped++
				res.Errors = append(res.Errors, fmt.Sprintf("#%d 未找到对应入库记录", it.HistoryID))
				continue
			}
			oldDir := strings.TrimSpace(hist.TargetDir)
			if oldDir == "" {
				oldDir = strings.TrimSpace(it.OldDir)
			}
			newBase := sanitizeCNTitle(pathBaseDisplay(it.NewDir), maxLen)
			if newBase == "" {
				res.Skipped++
				continue
			}
			newDir := joinDisplayPath(pathDirDisplay(oldDir), newBase)
			if normalizeDisplaySlash(oldDir) == normalizeDisplaySlash(newDir) {
				res.Skipped++
				continue
			}

			dirID := strings.TrimSpace(hist.TargetDirID)
			if dirID == "" {
				dirID = strings.TrimSpace(it.DirID)
			}
			if dirID == "" {
				res.Skipped++
				res.Errors = append(res.Errors, fmt.Sprintf("#%d 缺少目录 ID", hist.ID))
				continue
			}

			if renErr := client.Rename(ctx, dirID, newBase, pacer); renErr != nil {
				res.OK = false
				res.Errors = append(res.Errors, fmt.Sprintf("#%d 重命名失败: %v", hist.ID, renErr))
				if isStopRunError(renErr) {
					e.recordRiskBackoffOutcome(ctx, cfg, true)
					return renErr
				}
				continue
			}

			newDirID := dirID
			newPrimaryFileID := hist.PrimaryFileID
			if isPathBased && strings.HasPrefix(dirID, "/") {
				newDirID = joinCD2ChildPath(pathDirDisplay(dirID), newBase)
				if strings.HasPrefix(hist.PrimaryFileID, dirID+"/") {
					newPrimaryFileID = newDirID + strings.TrimPrefix(hist.PrimaryFileID, dirID)
				}
			}

			oldTitle := firstNonEmpty(strings.TrimSpace(hist.JavTitle), pathBaseDisplay(oldDir))
			expectedOldVideo := firstVideoFileName(hist.KeptFiles, oldTitle+".mp4")
			oldVideoStem := strings.TrimSuffix(expectedOldVideo, filepathExtLower(expectedOldVideo))
			updatedKeptFiles := append([]string(nil), hist.KeptFiles...)
			renamedMap := make(map[string]string)
			var oldVideoNames []string
			if expectedOldVideo != "" {
				oldVideoNames = append(oldVideoNames, expectedOldVideo)
			}
			var newVideos []strm.SyncVideoInput
			var subRenames []strm.SubtitleRenamePair

			if entries, lErr := client.ListDir(ctx, newDirID); lErr == nil && len(entries) > 0 {
				var primaryEntry *storage.Entry
				var videoEntries []storage.Entry
				for i := range entries {
					ent := entries[i]
					if ent.IsDir || !cleaner.IsVideo(ent.Name) {
						continue
					}
					videoEntries = append(videoEntries, ent)
					if newPrimaryFileID != "" && ent.ID == newPrimaryFileID && primaryEntry == nil {
						vCopy := entries[i]
						primaryEntry = &vCopy
					}
				}
				if primaryEntry == nil {
					for i := range entries {
						if !entries[i].IsDir && cleaner.IsVideo(entries[i].Name) && strings.EqualFold(entries[i].Name, expectedOldVideo) {
							vCopy := entries[i]
							primaryEntry = &vCopy
							break
						}
					}
				}
				if primaryEntry == nil && len(videoEntries) == 1 {
					vCopy := videoEntries[0]
					primaryEntry = &vCopy
				}

				if primaryEntry != nil {
					if !strings.EqualFold(primaryEntry.Name, expectedOldVideo) {
						oldVideoNames = append(oldVideoNames, primaryEntry.Name)
					}
					oldExt := filepathExtLower(primaryEntry.Name)
					actualOldStem := strings.TrimSuffix(primaryEntry.Name, oldExt)
					if actualOldStem != "" {
						oldVideoStem = actualOldStem
					}
					newVideoName := newBase + oldExt
					postVideoName := primaryEntry.Name
					if primaryEntry.Name != newVideoName {
						if vErr := client.Rename(ctx, primaryEntry.ID, newVideoName, pacer); vErr != nil {
							e.logf("WARN", "rewash", 0, "重命名目录内视频文件失败 (#%d %s -> %s): %v", hist.ID, primaryEntry.Name, newVideoName, vErr)
							if isStopRunError(vErr) && !isNotFoundError(vErr) {
								res.OK = false
								res.Errors = append(res.Errors, fmt.Sprintf("#%d 视频重命名触发风控: %v", hist.ID, vErr))
								e.recordRiskBackoffOutcome(ctx, cfg, true)
								_ = e.db.UpdateHistoryRewash(ctx, hist.ID, newBase, newDir, updatedKeptFiles, newDirID, newPrimaryFileID, cleaner.ComputeCNFingerprint(hist.OriginalName, newBase))
								return vErr
							}
						} else {
							renamedMap[strings.ToLower(primaryEntry.Name)] = newVideoName
							renamedMap[strings.ToLower(expectedOldVideo)] = newVideoName
							postVideoName = newVideoName
							if isPathBased && strings.HasPrefix(newDirID, "/") {
								newPrimaryFileID = joinCD2ChildPath(newDirID, newVideoName)
							} else {
								newPrimaryFileID = primaryEntry.ID
							}
						}
					} else if newPrimaryFileID == "" {
						newPrimaryFileID = primaryEntry.ID
					}

					newVideos = append(newVideos, strm.SyncVideoInput{
						CloudFilePath: joinBackendChildPath(newDir, postVideoName),
						FileID:        firstNonEmpty(newPrimaryFileID, primaryEntry.ID),
						PickCode:      primaryEntry.PickCode,
						FileName:      postVideoName,
						Size:          primaryEntry.Size,
						Mtime:         primaryEntry.Mtime,
					})
					for _, ve := range videoEntries {
						if ve.ID == primaryEntry.ID {
							continue
						}
						newVideos = append(newVideos, strm.SyncVideoInput{
							CloudFilePath: joinBackendChildPath(newDir, ve.Name),
							FileID:        ve.ID,
							PickCode:      ve.PickCode,
							FileName:      ve.Name,
							Size:          ve.Size,
							Mtime:         ve.Mtime,
						})
					}

					// Rename matching-stem subtitle sidecars inside cloud folder if present.
					if oldVideoStem != "" {
						for _, ent := range entries {
							if ent.IsDir || ent.ID == primaryEntry.ID || isGeneratedSidecarFile(ent.Name) {
								continue
							}
							if newSubName, ok := replaceMatchingFileStem(ent.Name, oldVideoStem, newBase); ok && newSubName != ent.Name {
								if sErr := client.Rename(ctx, ent.ID, newSubName, pacer); sErr == nil {
									renamedMap[strings.ToLower(ent.Name)] = newSubName
									if strm.IsSubtitle(newSubName) {
										subRenames = append(subRenames, strm.SubtitleRenamePair{
											OldName: ent.Name,
											NewName: newSubName,
										})
									}
								}
							}
						}
					}
				}
			}

			if len(renamedMap) > 0 {
				for i, kf := range updatedKeptFiles {
					if mapped, ok := renamedMap[strings.ToLower(strings.TrimSpace(kf))]; ok {
						updatedKeptFiles[i] = mapped
					}
				}
			}

			libDir := normalizeDisplaySlash(categoryLibraryDirForHistory(cfg, hist.MediaType))
			oldRel := relPathUnderLib(oldDir, libDir)
			newRel := relPathUnderLib(newDir, libDir)
			if cfg.Strm.Enabled {
				e.syncRewashStrm(ctx, cfg, client, hist.MediaType, oldDir, oldRel, newDir, newRel, oldVideoStem, newBase, oldVideoNames, newVideos, subRenames)
			} else if e.coverSvc != nil && strings.TrimSpace(cfg.Cover.LocalStrmRoot) != "" {
				if oldRel != "" && newRel != "" {
					if strmErr := e.coverSvc.RenameLocalStrmDir(cfg.Cover.LocalStrmRoot, oldRel, newRel); strmErr != nil {
						e.logf("WARN", "rewash", 0, "重命名本地 STRM 目录失败 (%s -> %s): %v", oldRel, newRel, strmErr)
					} else {
						renameLocalStrmInnerFiles(cfg.Cover.LocalStrmRoot, newRel, oldVideoStem, newBase)
					}
				}
			}

			fp := cleaner.ComputeCNFingerprint(hist.OriginalName, newBase)
			if updErr := e.db.UpdateHistoryRewash(ctx, hist.ID, newBase, newDir, updatedKeptFiles, newDirID, newPrimaryFileID, fp); updErr != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("#%d 更新数据库失败: %v", hist.ID, updErr))
				res.OK = false
				continue
			}
			res.Renamed++
		}
		return nil
	})
	if lockErr != nil {
		if isStopRunError(lockErr) {
			res.OK = false
			return res, nil
		}
		return nil, lockErr
	}
	return res, nil
}

// GetDeadlinksOverview returns current missing-link records plus check progress counts.
func (e *Engine) GetDeadlinksOverview(ctx context.Context) (*DeadlinksOverviewResult, error) {
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	all, err := e.db.ListAllHistoryForExport(ctx, db.HistoryFilter{
		Action: "ingested",
	})
	if err != nil {
		return nil, err
	}
	res := &DeadlinksOverviewResult{
		Items: make([]db.HistoryItem, 0),
	}
	for _, item := range all {
		if item.DryRun {
			continue
		}
		res.TotalIngested++
		if item.LastCheckedAt > 0 {
			res.CheckedCount++
		}
		if strings.EqualFold(item.LinkStatus, "missing") {
			res.Items = append(res.Items, item)
		}
	}
	return res, nil
}

// ScanDeadLinks checks a batch of ingested records against cloud storage via cursor order, stopping cleanly on risk limits.
func (e *Engine) ScanDeadLinks(ctx context.Context, limit int) (*DeadlinksScanResult, error) {
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	if limit <= 0 {
		limit = 50
	}
	res := &DeadlinksScanResult{
		OK:      true,
		Message: "巡检完成",
	}

	lockErr := e.WithMaintenanceTask(ctx, "scanning", "死链巡检", true, func(ctx context.Context) error {
		cfg, err := e.db.LoadConfig(ctx)
		if err != nil {
			return err
		}
		targets, err := e.db.ListHistoryForLinkCheck(ctx, limit)
		if err != nil {
			return err
		}
		if len(targets) == 0 {
			res.Message = "暂无需要巡检的入库记录"
			return nil
		}

		client, err := e.storageFactory(cfg)
		if err != nil {
			return err
		}
		defer closeIfCloser(client)

		pacer := e.newPacerWithBackoff(ctx, cfg, false, nil)
		isPathBased := isPathBasedBackend(client.BackendName())

		for _, item := range targets {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if actErr := pacer.Act(ctx, "deadlink_check:"+item.OriginalName); actErr != nil {
				if isStopRunError(actErr) {
					res.StoppedEarly = true
					res.Message = "触发风控限制，巡检已提前安全停止"
					e.recordRiskBackoffOutcome(ctx, cfg, true)
					return nil
				}
				return actErr
			}

			linkStatus := "ok"
			checkEntries := func(entries []storage.Entry) {
				if strings.TrimSpace(item.PrimaryFileID) != "" {
					foundPrimary := false
					for _, ent := range entries {
						if ent.ID == item.PrimaryFileID {
							foundPrimary = true
							break
						}
					}
					if !foundPrimary {
						linkStatus = "missing"
					}
					return
				}
				if wantVideo := firstVideoFileName(item.KeptFiles, ""); wantVideo != "" {
					foundVideo := false
					for _, ent := range entries {
						if !ent.IsDir && strings.EqualFold(ent.Name, wantVideo) {
							foundVideo = true
							break
						}
					}
					if !foundVideo {
						linkStatus = "missing"
					}
				}
			}

			if strings.TrimSpace(item.TargetDirID) != "" {
				entries, lErr := client.ListDir(ctx, item.TargetDirID)
				if lErr != nil {
					if isNotFoundError(lErr) {
						linkStatus = "missing"
					} else if isStopRunError(lErr) {
						res.StoppedEarly = true
						res.Message = "触发风控限制，巡检已提前安全停止"
						e.recordRiskBackoffOutcome(ctx, cfg, true)
						return nil
					} else {
						linkStatus = "missing"
					}
				} else {
					checkEntries(entries)
				}
			} else if strings.TrimSpace(item.TargetDir) != "" {
				dirToCheck := strings.TrimSpace(item.TargetDir)
				if isPathBased {
					dirToCheck = normalizeReservedID(dirToCheck, true)
				} else {
					resolvedID, rErr := client.ResolveDir(ctx, dirToCheck)
					if rErr != nil {
						if isNotFoundError(rErr) {
							linkStatus = "missing"
						} else if isStopRunError(rErr) {
							res.StoppedEarly = true
							res.Message = "触发风控限制，巡检已提前安全停止"
							e.recordRiskBackoffOutcome(ctx, cfg, true)
							return nil
						} else {
							linkStatus = "missing"
						}
						dirToCheck = ""
					} else {
						dirToCheck = resolvedID
					}
				}
				if dirToCheck != "" {
					entries, lErr := client.ListDir(ctx, dirToCheck)
					if lErr != nil {
						if isNotFoundError(lErr) {
							linkStatus = "missing"
						} else if isStopRunError(lErr) {
							res.StoppedEarly = true
							res.Message = "触发风控限制，巡检已提前安全停止"
							e.recordRiskBackoffOutcome(ctx, cfg, true)
							return nil
						} else {
							linkStatus = "missing"
						}
					} else {
						checkEntries(entries)
					}
				}
			}

			res.Checked++
			if linkStatus == "missing" {
				res.Missing++
			}
			_ = e.db.UpdateHistoryLinkCheck(ctx, item.ID, e.nowFn().Unix(), linkStatus)
		}
		if !res.StoppedEarly {
			res.Message = fmt.Sprintf("巡检完成，共检查 %d 条，发现缺失 %d 条", res.Checked, res.Missing)
		}
		return nil
	})
	if lockErr != nil {
		return nil, lockErr
	}
	return res, nil
}

// CleanDeadLink marks a deadlink history record as deleted_deadlink and cleans local STRM files if present.
func (e *Engine) CleanDeadLink(ctx context.Context, historyID int64) error {
	if e.db == nil {
		return errors.New("database is nil")
	}
	return e.WithMaintenanceLock(func() error {
		target, err := e.db.GetHistory(ctx, historyID)
		if err != nil {
			return err
		}
		if cfg, cfgErr := e.db.LoadConfig(ctx); cfgErr == nil {
			removeLocalStrmForHistory(cfg, *target)
		}
		return e.db.UpdateHistoryAction(ctx, historyID, "deleted_deadlink", "死链记录已清理")
	})
}

// RollbackRun replays non-deleted actions for runID in reverse sequence order.
func (e *Engine) RollbackRun(ctx context.Context, runID int64) (*RunRollbackResult, error) {
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	if runID <= 0 {
		return nil, errors.New("invalid run_id")
	}
	res := &RunRollbackResult{
		OK:     true,
		Errors: make([]string, 0),
		Note:   rollbackSafetyNote,
	}

	actions, err := e.db.ListRunActions(ctx, runID)
	if err != nil {
		return nil, err
	}
	if len(actions) == 0 {
		return res, nil
	}

	lockErr := e.WithMaintenanceTask(ctx, "rollback", "运行回滚", false, func(ctx context.Context) error {
		cfg, err := e.db.LoadConfig(ctx)
		if err != nil {
			return err
		}
		client, err := e.storageFactory(cfg)
		if err != nil {
			return err
		}
		defer closeIfCloser(client)

		pacer := e.newPacerWithBackoff(ctx, cfg, false, nil)
		isPathBased := isPathBasedBackend(client.BackendName())
		libRoots := e.resolveReservedDirs(ctx, client, cfg)

		fallbackInboxID := ""
		fallbackRefs := []string{cfg.MixedInbox, cfg.CnInbox, cfg.JavInbox}
		for _, cat := range cfg.EnabledCategories() {
			fallbackRefs = append(fallbackRefs, cat.InboxDir)
		}
		for _, ref := range fallbackRefs {
			if strings.TrimSpace(ref) == "" {
				continue
			}
			if id, rErr := client.ResolveDir(ctx, ref); rErr == nil && id != "" {
				fallbackInboxID = id
				break
			}
		}

		historyHasFailure := make(map[int64]bool)
		historyTouched := make(map[int64]bool)
		remappedID := make(map[string]string)
		curInstance := storageInstanceID(cfg, client)

		for i := len(actions) - 1; i >= 0; i-- {
			act := actions[i]
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if strings.EqualFold(act.Status, "reverted") || strings.EqualFold(act.Status, "skipped") {
				continue
			}
			if act.HistoryID > 0 {
				historyTouched[act.HistoryID] = true
			}

			meta, hasMeta, metaErr := parseRunActionMeta(act.MetaJSON)
			var want *fileIdentity
			if hasMeta && meta.IdentityCaptured {
				w := meta.identity(act.DstID)
				want = &w
			}

			opErr := func() error {
				if metaErr != nil {
					return metaErr
				}
				if hasMeta && meta.UnconfirmedTarget {
					return errors.New(firstNonEmpty(meta.UnconfirmedReason, fmt.Sprintf("目标位置 %s 在执行时发生冲突或未确认实际路径，拒绝自动回滚，请人工核对", firstNonEmpty(act.DstID, act.NewName))))
				}
				// Storage binding: never replay an action recorded on another storage root/account.
				if !hasMeta || meta.StorageInstanceID == "" || !meta.IdentityCaptured || act.DstID == "" {
					return fmt.Errorf("%s 缺少原始存储或对象身份，请人工核对", act.DstID)
				}
				if meta.StorageInstanceID != curInstance {
					return fmt.Errorf("动作记录于存储实例 %q，当前存储实例为 %q，拒绝跨存储回滚", meta.StorageInstanceID, curInstance)
				}
				if act.ActionType == "artifact" {
					return rollbackArtifact(ctx, cfg, client, meta, act.DstID, pacer)
				}
				if meta.IsDir != (act.ActionType == "mkdir") {
					return errors.New("动作类型与记录的对象身份不一致")
				}
				if !isPathBased {
					if meta.OpaqueID != act.DstID {
						return errors.New("缺少可核对的云盘对象 ID，请人工核对")
					}
					want = nil // The object ID itself is stable across 115 moves and renames.
				} else if _, local := client.(storage.OSPathResolver); local && !meta.IsDir && !storage.IsContentHash(meta.Fingerprint) {
					return fmt.Errorf("%s 缺少原始文件哈希，请人工核对", act.DstID)
				}
				switch act.ActionType {
				case "rename":
					targetID := strings.TrimSpace(act.DstID)
					if targetID == "" {
						targetID = strings.TrimSpace(act.SrcID)
					}
					if mapped, ok := remappedID[targetID]; ok {
						targetID = mapped
					}
					if targetID == "" || strings.TrimSpace(act.OldName) == "" {
						return errors.New("missing rename rollback metadata")
					}
					if err := pacer.Act(ctx, "回滚重命名: "+act.OldName); err != nil {
						return err
					}
					if want != nil {
						if err := verifyFileIdentity(ctx, client, targetID, *want); err != nil {
							return fmt.Errorf("重命名回滚前身份校验失败: %w", err)
						}
					}
					if err := client.Rename(ctx, targetID, act.OldName, nil); err != nil {
						return err
					}
					if isPathBased && strings.HasPrefix(targetID, "/") {
						revertedPath := joinBackendChildPath(pathDirDisplay(targetID), act.OldName)
						remappedID[targetID] = revertedPath
						if src := strings.TrimSpace(act.SrcID); src != "" {
							remappedID[src] = revertedPath
						}
					}
					return nil

				case "move":
					fileID := strings.TrimSpace(act.DstID)
					if fileID == "" {
						fileID = strings.TrimSpace(act.SrcID)
					}
					if mapped, ok := remappedID[fileID]; ok {
						fileID = mapped
					}
					restoreParent := strings.TrimSpace(act.ParentID)
					if restoreParent == "" {
						restoreParent = fallbackInboxID
					}
					if fileID == "" || restoreParent == "" {
						return errors.New("missing move rollback metadata")
					}
					if want != nil {
						if err := verifyFileIdentity(ctx, client, fileID, *want); err != nil {
							return fmt.Errorf("移动回滚前身份校验失败: %w", err)
						}
					}
					if isPathBased && strings.HasPrefix(restoreParent, "/") {
						restoreParent = normalizeReservedID(restoreParent, true)
						if err := ensureCD2DirExistsForRollback(ctx, client, restoreParent, pacer); err != nil {
							return err
						}
					} else if _, lErr := client.ListDir(ctx, restoreParent); lErr != nil {
						if !storage.IsNotFoundError(lErr) || fallbackInboxID == "" {
							return lErr
						}
						restoreParent = fallbackInboxID
					}
					if err := pacer.Act(ctx, "回滚移动: "+fileID); err != nil {
						return err
					}
					if want != nil {
						if err := verifyFileIdentity(ctx, client, fileID, *want); err != nil {
							return fmt.Errorf("移动回滚前身份校验失败: %w", err)
						}
					}
					if err := client.Move(ctx, fileID, restoreParent, nil); err != nil {
						return err
					}
					if isPathBased && strings.HasPrefix(restoreParent, "/") {
						baseName := pathBaseDisplay(fileID)
						if baseName == "" {
							baseName = strings.TrimSpace(act.OldName)
						}
						if baseName != "" {
							restoredPath := joinBackendChildPath(restoreParent, baseName)
							if preMoveSrc := strings.TrimSpace(act.SrcID); preMoveSrc != "" {
								remappedID[preMoveSrc] = restoredPath
							}
							remappedID[fileID] = restoredPath
						}
					}
					return nil

				case "copy", "hardlink", "symlink":
					targetID := strings.TrimSpace(act.DstID)
					if targetID == "" {
						return fmt.Errorf("missing %s rollback metadata", act.ActionType)
					}
					if norm := normalizeReservedID(targetID, isPathBased); norm == "/" {
						return errors.New("refusing to delete root directory")
					} else if _, isRoot := libRoots[norm]; isRoot {
						return errors.New("refusing to delete library root directory")
					}
					if err := verifySourceForCopyRollback(ctx, client, act, meta, isPathBased); err != nil {
						return fmt.Errorf("拒绝删除 %s 目标副本 %s：%w", act.ActionType, targetID, err)
					}
					return rollbackDeleteFile(ctx, client, targetID, want, pacer, "回滚删除 "+act.ActionType+" 目标文件")

				case "mkdir":
					dirID := strings.TrimSpace(act.DstID)
					if dirID == "" {
						return errors.New("missing mkdir rollback metadata")
					}
					if norm := normalizeReservedID(dirID, isPathBased); norm == "/" {
						return errors.New("refusing to delete root directory")
					} else if _, isRoot := libRoots[norm]; isRoot {
						return errors.New("refusing to delete library root directory")
					}
					if want != nil {
						return rollbackCreatedDir(ctx, client, dirID, meta, pacer)
					}
					if dErr := rollbackDeleteEmptyDir(ctx, client, dirID, pacer, "回滚删除新建目录"); dErr != nil {
						if errors.Is(dErr, storage.ErrDirNotEmpty) {
							return &rollbackDirKeptError{msg: fmt.Sprintf("目录 %s 仍含其他文件，已保留", dirID)}
						}
						return dErr
					}
					return nil

				default:
					return fmt.Errorf("unsupported rollback action_type: %s", act.ActionType)
				}
			}()

			if opErr != nil {
				if errors.Is(opErr, errRollbackDirSkipped) {
					res.Skipped++
					res.Errors = append(res.Errors, fmt.Sprintf("action #%d (%s): %v", act.ID, act.ActionType, opErr))
					_ = e.db.UpdateRunActionStatus(ctx, act.ID, "skipped")
					continue
				}
				if isRollbackDirKeptError(opErr) {
					res.OK = false
					res.Errors = append(res.Errors, fmt.Sprintf("action #%d (%s): %v", act.ID, act.ActionType, opErr))
					continue
				}
				res.OK = false
				res.Failed++
				if act.HistoryID > 0 {
					historyHasFailure[act.HistoryID] = true
				}
				res.Errors = append(res.Errors, fmt.Sprintf("action #%d (%s): %v", act.ID, act.ActionType, opErr))
				if isStopRunError(opErr) {
					e.recordRiskBackoffOutcome(ctx, cfg, true)
					return opErr
				}
				continue
			}

			res.Reverted++
			_ = e.db.UpdateRunActionStatus(ctx, act.ID, "reverted")
		}
		if res.Skipped > 0 {
			res.Note = fmt.Sprintf("%s；%d 项空目录清理因当前存储无法安全验证空目录而跳过", res.Note, res.Skipped)
		}

		for histID := range historyTouched {
			if historyHasFailure[histID] {
				continue
			}
			if uErr := e.db.UpdateHistoryAction(ctx, histID, "rolled_back", "已执行运行回滚"); uErr != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("history #%d 标记回滚失败: %v", histID, uErr))
				continue
			}
			if dErr := e.db.DeleteMediaItemsByHistoryID(ctx, histID); dErr != nil {
				res.OK = false
				res.Errors = append(res.Errors, fmt.Sprintf("history #%d 清理媒体库索引失败: %v", histID, dErr))
			}
		}
		if res.Reverted > 0 {
			e.InvalidateInboxCache()
		}
		return nil
	})
	if lockErr != nil && !isStopRunError(lockErr) {
		return nil, lockErr
	}
	return res, nil
}

func removeLocalStrmForHistory(cfg config.AppConfig, rec db.HistoryItem) {
	lib := strings.TrimSpace(cfg.CategoryLibraryDir(rec.MediaType))
	if lib == "" {
		if rec.MediaType == mediaTypeJAV {
			lib = cfg.JavLibrary
		} else {
			lib = cfg.CnLibrary
		}
	}
	relDir := relPathUnderLib(rec.TargetDir, lib)
	if cfg.Strm.Enabled {
		if cfg.Strm.SyncOnLifecycle && strings.TrimSpace(cfg.EffectiveStrmOutputRoot()) != "" {
			svc := &strm.Service{}
			_, _ = svc.RemoveStrmsForDir(cfg, rec.MediaType, rec.TargetDir, relDir, false)
		}
		return
	}
	root := strings.TrimSpace(cfg.Cover.LocalStrmRoot)
	if root == "" {
		return
	}
	if relDir == "" {
		return
	}
	target := filepath.Join(root, filepath.FromSlash(relDir))
	cleanRoot := filepath.Clean(root)
	cleanTarget := filepath.Clean(target)
	if cleanTarget == cleanRoot || !strings.HasPrefix(cleanTarget, cleanRoot+string(filepath.Separator)) {
		return
	}
	if st, err := os.Lstat(cleanTarget); err == nil && st.IsDir() {
		_ = os.Remove(cleanTarget)
	}
}

func normalizeDisplaySlash(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	if s == "" {
		return ""
	}
	if s != "/" {
		s = strings.TrimRight(s, "/")
	}
	return s
}

func pathDirDisplay(p string) string {
	s := normalizeDisplaySlash(p)
	if s == "" || s == "/" {
		return ""
	}
	idx := strings.LastIndex(s, "/")
	if idx < 0 {
		return ""
	}
	if idx == 0 {
		return "/"
	}
	return s[:idx]
}

func relPathUnderLib(targetDir, libPath string) string {
	normTarget := normalizeDisplaySlash(targetDir)
	normLib := normalizeDisplaySlash(libPath)
	if normTarget == "" {
		return ""
	}
	if normLib != "" && (strings.HasPrefix(normTarget, normLib+"/") || normTarget == normLib) {
		rel := strings.TrimPrefix(normTarget, normLib)
		return strings.TrimLeft(rel, "/")
	}
	return strings.TrimLeft(normTarget, "/")
}

func matchesDirPrefix(targetDir, cnLib, dirRef string) bool {
	if targetDir == dirRef || strings.HasPrefix(targetDir, dirRef+"/") {
		return true
	}
	rel := relPathUnderLib(targetDir, cnLib)
	trimmedRef := strings.Trim(dirRef, "/")
	if rel != "" && trimmedRef != "" {
		return rel == trimmedRef || strings.HasPrefix(rel, trimmedRef+"/")
	}
	return false
}

func firstVideoFileName(keptFiles []string, fallback string) string {
	for _, f := range keptFiles {
		if cleaner.IsVideo(f) {
			return f
		}
	}
	if len(keptFiles) > 0 {
		return keptFiles[0]
	}
	return fallback
}

func isGeneratedSidecarFile(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "poster.jpg", "fanart.jpg", "thumb.jpg", "landscape.jpg", "banner.jpg", "movie.nfo", "folder.jpg":
		return true
	default:
		return strings.HasSuffix(lower, ".nfo") || strings.HasSuffix(lower, "-poster.jpg") || strings.HasSuffix(lower, "-fanart.jpg")
	}
}

func isNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found") ||
		strings.Contains(msg, "not exist") ||
		strings.Contains(msg, "does not exist") ||
		strings.Contains(msg, "no such") ||
		strings.Contains(msg, "missing id") ||
		strings.Contains(msg, "不存在") ||
		strings.Contains(msg, "未找到") ||
		strings.Contains(msg, "404") ||
		strings.Contains(msg, "enoent")
}

func categoryLibraryDirForHistory(cfg config.AppConfig, mediaType string) string {
	if cat, ok := cfg.CategoryByID(mediaType); ok {
		if d := categoryLibraryDirFallback(cfg, cat); strings.TrimSpace(d) != "" {
			return d
		}
	}
	if strings.EqualFold(strings.TrimSpace(mediaType), mediaTypeJAV) {
		return cfg.JavLibrary
	}
	return cfg.CnLibrary
}

func replaceMatchingFileStem(fileName, oldStem, newStem string) (string, bool) {
	if oldStem == "" || newStem == "" {
		return "", false
	}
	if len(fileName) <= len(oldStem) || !strings.EqualFold(fileName[:len(oldStem)], oldStem) {
		return "", false
	}
	rest := fileName[len(oldStem):]
	if !strings.HasPrefix(rest, ".") {
		return "", false
	}
	return newStem + rest, true
}

func renameLocalStrmInnerFiles(localStrmRoot, relDir, oldStem, newBase string) {
	if strings.TrimSpace(localStrmRoot) == "" || strings.TrimSpace(relDir) == "" || oldStem == "" || newBase == "" {
		return
	}
	destDir, err := cover.ResolveLocalStrmDir(localStrmRoot, relDir)
	if err != nil {
		return
	}
	entries, err := os.ReadDir(destDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || isGeneratedSidecarFile(entry.Name()) {
			continue
		}
		if newName, ok := replaceMatchingFileStem(entry.Name(), oldStem, newBase); ok && newName != entry.Name() {
			_ = os.Rename(filepath.Join(destDir, entry.Name()), filepath.Join(destDir, newName))
		}
	}
}

func ensureCD2DirExistsForRollback(ctx context.Context, client storage.Client, dirPath string, pacer *storage.Pacer) error {
	norm := normalizeReservedID(dirPath, true)
	if norm == "" || norm == "/" {
		return nil
	}
	if _, err := client.ListDir(ctx, norm); err == nil {
		return nil
	} else if !isNotFoundError(err) {
		return err
	}

	var missing []string
	cur := norm
	existingBase := "/"
	for cur != "" && cur != "/" {
		missing = append(missing, pathBaseDisplay(cur))
		parent := pathDirDisplay(cur)
		if parent == "" || parent == "/" {
			existingBase = "/"
			break
		}
		if _, err := client.ListDir(ctx, parent); err == nil {
			existingBase = parent
			break
		} else if !isNotFoundError(err) {
			return err
		}
		cur = parent
	}

	for i := len(missing) - 1; i >= 0; i-- {
		seg := missing[i]
		if seg == "" {
			continue
		}
		nextID, err := client.Mkdir(ctx, existingBase, seg, pacer)
		if err != nil {
			return err
		}
		if strings.TrimSpace(nextID) != "" {
			existingBase = nextID
		} else {
			existingBase = joinCD2ChildPath(existingBase, seg)
		}
	}
	return nil
}

func trimNonEmpty(s string) string {
	return strings.TrimSpace(s)
}

func mergeProbeIntoHistory(hist *db.HistoryItem, baseQuality cleaner.QualityInfo, probe *cover.MediaProbeInfo) {
	if hist == nil || probe == nil {
		return
	}
	q := baseQuality
	q.Width = probe.Width
	q.Height = probe.Height
	q.Codec = probe.Codec
	q.Bitrate = probe.Bitrate
	q.Duration = probe.Duration
	if probe.Height > 0 {
		q.Tier = cleaner.TierFromHeight(probe.Height)
	}
	q.Source = "ffprobe"
	hist.QualityTier = q.Tier
	hist.QualityJSON = cleaner.MarshalQualityJSON(q)
}

func (e *Engine) deliverCNMetadataNFO(
	ctx context.Context,
	runID int64,
	cfg config.AppConfig,
	hist *db.HistoryItem,
	originalName string,
	cleanTitle string,
	relDir string,
	targetDirID string,
	hasPoster bool,
	hasFanart bool,
	client storage.Client,
	pacer *storage.Pacer,
) error {
	_, _, err := e.deliverCNMetadataNFODetailed(ctx, runID, cfg, hist, originalName, cleanTitle, relDir, targetDirID, hasPoster, hasFanart, client, pacer)
	return err
}

func (e *Engine) deliverCNMetadataNFODetailed(
	ctx context.Context,
	runID int64,
	cfg config.AppConfig,
	hist *db.HistoryItem,
	originalName string,
	cleanTitle string,
	relDir string,
	targetDirID string,
	hasPoster bool,
	hasFanart bool,
	client storage.Client,
	pacer *storage.Pacer,
) ([]string, []byte, error) {
	return e.deliverCNNamedNFODetailed(ctx, runID, cfg, hist, "movie.nfo", originalName, "", cleanTitle, relDir, targetDirID, hasPoster, "", hasFanart, client, pacer)
}

func (e *Engine) deliverCNNamedNFODetailed(
	ctx context.Context,
	runID int64,
	cfg config.AppConfig,
	hist *db.HistoryItem,
	fileName string,
	originalName string,
	fallbackDateSource string,
	title string,
	relDir string,
	targetDirID string,
	hasPoster bool,
	thumbFile string,
	hasFanart bool,
	client storage.Client,
	pacer *storage.Pacer,
) ([]string, []byte, error) {
	if e.coverSvc == nil || hist == nil {
		return nil, nil, nil
	}
	nfoFileName := strings.TrimSpace(fileName)
	if nfoFileName == "" {
		nfoFileName = "movie.nfo"
	}
	premiered, _ := cleaner.ExtractDate(originalName)
	if premiered == "" && fallbackDateSource != "" {
		premiered, _ = cleaner.ExtractDate(fallbackDateSource)
	}
	meta := cover.CNMovieNFO{
		Title:         title,
		OriginalTitle: originalName,
		Premiered:     premiered,
		DateAdded:     e.nowFn().Format("2006-01-02"),
		HasPoster:     hasPoster,
		HasFanart:     hasFanart,
	}
	if hasPoster && strings.TrimSpace(thumbFile) != "" {
		meta.ThumbFile = thumbFile
	}
	nfoBytes, err := cover.RenderCNNFO(meta)
	if err != nil {
		e.logf("WARN", "nfo", runID, "生成国产 %s 失败 (%s): %v", nfoFileName, relDir, err)
		return nil, nil, nil
	}
	delivered, warns, fatalErr := e.coverSvc.DeliverNamedNFOWithError(ctx, effectiveCoverConfigForLocalStrm(cfg), relDir, targetDirID, nfoFileName, nfoBytes, client, pacer)
	for _, w := range warns {
		e.logf("WARN", "nfo", runID, "写入 %s 警告 (%s): %s", nfoFileName, relDir, w)
	}
	if len(delivered) > 0 {
		hist.KeptFiles, _ = appendKeptFileIfMissing(hist.KeptFiles, nfoFileName)
	}
	return delivered, nfoBytes, fatalErr
}

// recordRunActions persists actions with a storage-bound identity snapshot (MetaJSON). It must be called after
// all sidecars (cover/NFO/artwork) of the run have been delivered so mkdir actions capture generated_sidecars.
func (e *Engine) recordRunActions(ctx context.Context, cfg config.AppConfig, client storage.Client, runID, historyID int64, actions []db.RunAction) {
	if e.db == nil || runID <= 0 {
		return
	}
	backend := ""
	if client != nil {
		backend = client.BackendName()
	}
	baseCtx := ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	created := cover.CreatedArtifacts(baseCtx)
	byDir, separate := groupCreatedArtifacts(actions, created)
	for _, artifact := range separate {
		m := runActionMeta{StorageInstanceID: storageInstanceID(cfg, client), ArtifactScope: artifact.LocalScope, IdentityCaptured: true, Size: artifact.Size, Fingerprint: artifact.Fingerprint, RecordedCreation: true}
		if artifact.LocalScope == "" && !strings.HasPrefix(strings.TrimSpace(artifact.ID), "/") {
			m.OpaqueID = strings.TrimSpace(artifact.ID)
		}
		raw, _ := json.Marshal(m)
		actions = append(actions, db.RunAction{Seq: len(actions) + 1, ActionType: "artifact", DstID: artifact.ID, MetaJSON: string(raw)})
	}
	metaCtx, metaCancel := context.WithTimeout(context.WithoutCancel(baseCtx), 30*time.Second)
	defer metaCancel()
	metas := buildRunActionMetas(metaCtx, cfg, client, actions, byDir)
	for i := range actions {
		act := actions[i]
		act.RunID = runID
		act.HistoryID = historyID
		if act.Backend == "" {
			act.Backend = backend
		}
		if act.Status == "" {
			act.Status = "applied"
		}
		if strings.TrimSpace(act.MetaJSON) == "" {
			act.MetaJSON = metas[i]
		}
		_ = e.db.InsertRunAction(context.Background(), &act)
	}
}

// runActionMeta is persisted in db.RunAction.MetaJSON and binds an action to its storage instance and the
// live identity of DstID right after the run, so rollback can refuse anything that changed meanwhile.
type runActionMeta struct {
	StorageInstanceID string         `json:"storage_instance_id"`
	IdentityCaptured  bool           `json:"identity_captured"`
	IsDir             bool           `json:"is_dir"`
	Size              int64          `json:"size"`
	Mtime             int64          `json:"mtime"`
	SrcMtime          int64          `json:"src_mtime,omitempty"`
	Fingerprint       string         `json:"fingerprint,omitempty"`
	OpaqueID          string         `json:"opaque_id,omitempty"`
	RecordedCreation  bool           `json:"recorded_creation,omitempty"`
	ArtifactScope     string         `json:"artifact_scope,omitempty"`
	GeneratedSidecars []fileIdentity `json:"generated_sidecars,omitempty"`
	GeneratedDirs     []string       `json:"generated_dirs,omitempty"`
	UnconfirmedTarget bool           `json:"unconfirmed_target,omitempty"`
	UnconfirmedReason string         `json:"unconfirmed_reason,omitempty"`
}

type rollbackDirKeptError struct {
	msg string
}

func (e *rollbackDirKeptError) Error() string { return e.msg }
func (e *rollbackDirKeptError) Is(target error) bool {
	return target == storage.ErrDirNotEmpty
}

func isRollbackDirKeptError(err error) bool {
	var kept *rollbackDirKeptError
	return errors.As(err, &kept)
}

func verifySourceForCopyRollback(ctx context.Context, client storage.Client, act db.RunAction, meta runActionMeta, isPathBased bool) error {
	srcID := strings.TrimSpace(act.SrcID)
	if srcID == "" {
		return errors.New("缺少源文件记录，无法确认源片仍存在")
	}
	if isPathBased {
		if _, local := client.(storage.OSPathResolver); local && !storage.IsContentHash(meta.Fingerprint) {
			return errors.New("源文件缺少内容哈希，无法确认内容一致")
		}
		wantSrc := fileIdentity{
			Path:        srcID,
			IsDir:       false,
			Size:        meta.Size,
			Mtime:       meta.SrcMtime,
			Fingerprint: meta.Fingerprint,
		}
		if err := verifyFileIdentity(ctx, client, srcID, wantSrc); err != nil {
			if errors.Is(err, errIdentityNotFound) {
				return fmt.Errorf("源文件 %s 已不存在或已被清理，已保留目标副本", srcID)
			}
			return fmt.Errorf("源文件 %s 状态或内容已变化（%w），已保留目标副本", srcID, err)
		}
		return nil
	}
	parentID := strings.TrimSpace(act.ParentID)
	if parentID == "" {
		return fmt.Errorf("源文件 %s 缺少原目录记录，已保留目标副本", srcID)
	}
	entries, err := client.ListDir(ctx, parentID)
	if err != nil {
		return fmt.Errorf("无法检查源文件 %s 原目录: %w", srcID, err)
	}
	for _, ent := range entries {
		if ent.ID == srcID && !ent.IsDir && (meta.Size <= 0 || ent.Size == meta.Size) {
			return nil
		}
	}
	return fmt.Errorf("源文件 %s 已不在原目录或大小已变化，已保留目标副本", srcID)
}

func (m runActionMeta) identity(p string) fileIdentity {
	return fileIdentity{Path: p, IsDir: m.IsDir, Size: m.Size, Mtime: m.Mtime, Fingerprint: m.Fingerprint}
}

// parseRunActionMeta returns hasMeta=false for legacy actions; corrupt meta is an error (never silently legacy).
func parseRunActionMeta(raw string) (runActionMeta, bool, error) {
	var m runActionMeta
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return m, false, nil
	}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return runActionMeta{}, false, fmt.Errorf("回滚元数据损坏，拒绝回滚: %w", err)
	}
	return m, true, nil
}

// rollbackKey normalizes path-like IDs for comparison; opaque IDs are returned trimmed.
func rollbackKey(id string) string {
	id = strings.TrimSpace(id)
	if strings.HasPrefix(id, "/") {
		return normalizeReservedID(id, true)
	}
	return id
}

type cachedParentListing struct {
	entries  []storage.Entry
	notFound bool
}

func buildRunActionMetas(ctx context.Context, cfg config.AppConfig, client storage.Client, actions []db.RunAction, byDir map[string][]fileIdentity) []string {
	instance := storageInstanceID(cfg, client)
	out := make([]string, len(actions))
	bySrc := make(map[string]fileIdentity)
	var dirCache map[string]cachedParentListing
	if client != nil && isPathBasedBackend(client.BackendName()) {
		dirCache = make(map[string]cachedParentListing)
	}
	captureIdentity := func(id string) (fileIdentity, bool) {
		if client == nil || !isPathBasedBackend(client.BackendName()) || strings.TrimSpace(id) == "" {
			return fileIdentity{}, false
		}
		norm := normalizeReservedID(id, true)
		if norm == "" || norm == "/" {
			return fileIdentity{}, false
		}
		parent := path.Dir(norm)
		base := path.Base(norm)
		cached, hit := dirCache[parent]
		if !hit {
			entries, err := client.ListDir(ctx, parent)
			if err != nil {
				if isNotFoundError(err) {
					dirCache[parent] = cachedParentListing{notFound: true}
				}
				return fileIdentity{}, false
			}
			cached = cachedParentListing{entries: entries}
			dirCache[parent] = cached
		}
		if cached.notFound {
			return fileIdentity{}, false
		}
		for _, ent := range cached.entries {
			if ent.Name == base || normalizeReservedID(ent.ID, true) == norm {
				ident := fileIdentity{
					Path:  norm,
					IsDir: ent.IsDir,
					Size:  ent.Size,
					Mtime: ent.Mtime,
				}
				if !ent.IsDir {
					ident.Fingerprint = contentHashIfCheap(ctx, client, id)
				}
				return ident, true
			}
		}
		return fileIdentity{}, false
	}
	// Reverse order: a rename whose result was moved afterwards inherits the move's identity (same file).
	for i := len(actions) - 1; i >= 0; i-- {
		a := actions[i]
		if a.MetaJSON != "" {
			continue
		}
		m := runActionMeta{StorageInstanceID: instance}
		if strings.TrimSpace(a.DstID) == "" {
			raw, _ := json.Marshal(m)
			out[i] = string(raw)
			continue
		}
		if client != nil && client.BackendName() == config.Backend115 && a.DstID != "" {
			m.OpaqueID = a.DstID
			m.IdentityCaptured = true
			m.IsDir = a.ActionType == "mkdir"
		}
		// A later move is stronger evidence than a new occupant at the old name.
		ident, ok := bySrc[rollbackKey(a.DstID)]
		if !ok {
			ident, ok = captureIdentity(a.DstID)
		}
		if ok {
			m.IdentityCaptured = true
			m.IsDir, m.Size, m.Mtime, m.Fingerprint = ident.IsDir, ident.Size, ident.Mtime, ident.Fingerprint
			if a.ActionType != "mkdir" {
				if src := rollbackKey(a.SrcID); src != "" {
					bySrc[src] = ident
				}
			}
			if a.ActionType == "copy" || a.ActionType == "hardlink" || a.ActionType == "symlink" {
				if srcIdent, srcOK := captureIdentity(a.SrcID); srcOK && !srcIdent.IsDir {
					m.SrcMtime = srcIdent.Mtime
				}
			}
		}
		if a.ActionType == "mkdir" && ok && ident.IsDir {
			dir := rollbackKey(a.DstID)
			m.RecordedCreation = true
			m.GeneratedSidecars = byDir[dir]
			m.GeneratedDirs = artifactParents(dir, m.GeneratedSidecars)
		}
		raw, _ := json.Marshal(m)
		out[i] = string(raw)
	}
	return out
}

// Only a successful creation reported by the writer establishes ownership.
func groupCreatedArtifacts(actions []db.RunAction, created []cover.Artifact) (map[string][]fileIdentity, []cover.Artifact) {
	byDir := make(map[string][]fileIdentity)
	for _, action := range actions {
		if action.ActionType == "mkdir" {
			byDir[rollbackKey(action.DstID)] = nil
		}
	}
	var separate []cover.Artifact
	for _, a := range created {
		id := strings.TrimSpace(a.ID)
		if id == "" || !storage.IsContentHash(a.Fingerprint) {
			continue
		}
		if !strings.HasPrefix(id, "/") || a.LocalScope != "" {
			a.ID = id
			separate = append(separate, a)
			continue
		}
		parent := path.Dir(id)
		for parent != "/" {
			if _, ok := byDir[parent]; ok {
				break
			}
			parent = path.Dir(parent)
		}
		if parent == "/" {
			separate = append(separate, a)
			continue
		}
		byDir[parent] = append(byDir[parent], fileIdentity{Path: id, Size: a.Size, Fingerprint: a.Fingerprint})
	}
	return byDir, separate
}

func artifactParents(root string, files []fileIdentity) []string {
	seen := make(map[string]bool)
	var dirs []string
	for _, f := range files {
		for dir := path.Dir(f.Path); dir != "/" && dir != "." && dir != root && !seen[dir]; dir = path.Dir(dir) {
			dirs = append(dirs, dir)
			seen[dir] = true
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
	return dirs
}

func rollbackArtifact(ctx context.Context, cfg config.AppConfig, client storage.Client, meta runActionMeta, id string, pacer *storage.Pacer) error {
	if !meta.RecordedCreation || !storage.IsContentHash(meta.Fingerprint) {
		return errors.New("附件缺少创建凭据，已保留")
	}
	if meta.ArtifactScope != "" {
		if !strings.HasPrefix(id, "/") || path.Clean(id) != id {
			return errors.New("附件缺少创建凭据，已保留")
		}
		var local *storage.LocalClient
		for _, root := range []string{cfg.Strm.OutputRoot, cfg.EffectiveStrmOutputRoot(), cfg.Cover.LocalStrmRoot, cfg.Artwork.MetadataRoot} {
			if strings.TrimSpace(root) == "" {
				continue
			}
			candidate, err := storage.NewLocalClient(root)
			if err == nil && candidate.StorageInstanceID() == meta.ArtifactScope {
				local = candidate
				break
			}
		}
		if local == nil {
			return fmt.Errorf("附件 %s 原存储根已变更，请人工核对", id)
		}
		client = local
	} else if client == nil || isPathBasedBackend(client.BackendName()) {
		if !strings.HasPrefix(id, "/") || path.Clean(id) != id {
			return errors.New("附件缺少创建凭据，已保留")
		}
	} else {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" || trimmed == "/" || trimmed == "0" || strings.Contains(trimmed, "/") || strings.Contains(trimmed, "..") {
			return errors.New("附件缺少创建凭据，已保留")
		}
		if meta.OpaqueID != "" && meta.OpaqueID != trimmed {
			return errors.New("附件对象 ID 与创建记录不一致，已保留")
		}
		id = trimmed
	}
	want := meta.identity(id)
	if err := rollbackDeleteFile(ctx, client, id, &want, pacer, "回滚清理生成附件"); err != nil {
		return err
	}
	for parent := path.Dir(id); meta.ArtifactScope != "" && parent != "/" && parent != "."; parent = path.Dir(parent) {
		if err := rollbackDeleteEmptyDir(ctx, client, parent, pacer, "回滚清理空附件目录"); err != nil {
			if errors.Is(err, storage.ErrDirNotEmpty) || errors.Is(err, errRollbackDirSkipped) {
				break
			}
			return err
		}
	}
	return nil
}

func rollbackDeleteFile(ctx context.Context, client storage.Client, id string, want *fileIdentity, pacer *storage.Pacer, what string) error {
	if want == nil || want.IsDir {
		return fmt.Errorf("目标 %s 缺少有效文件身份，拒绝删除", id)
	}
	if _, local := client.(storage.OSPathResolver); local && !storage.IsContentHash(want.Fingerprint) {
		return fmt.Errorf("目标 %s 缺少内容哈希，拒绝删除", id)
	}
	err := storage.DeleteFileChecked(ctx, client, id, pacer, what, func() error { return verifyFileIdentity(ctx, client, id, *want) })
	if errors.Is(err, errIdentityNotFound) || (err != nil && isNotFoundError(err)) {
		return nil
	}
	return err
}

var errRollbackDirSkipped = errors.New("当前存储后端不支持安全删空目录，已跳过清理")

// rollbackDeleteEmptyDir removes a directory only when it is empty (never recursive). Absent dirs succeed;
// non-empty dirs return an error wrapping storage.ErrDirNotEmpty; backends without SafeDeleteClient return
// errRollbackDirSkipped so callers never report a false "reverted" status.
func rollbackDeleteEmptyDir(ctx context.Context, client storage.Client, id string, pacer *storage.Pacer, what string) error {
	sd, ok := client.(storage.SafeDeleteClient)
	if !ok || sd == nil {
		return errRollbackDirSkipped
	}
	err := sd.DeleteEmptyDir(ctx, id, pacer, what)
	if err != nil && !isNotFoundError(err) {
		return err
	}
	return nil
}

// rollbackCreatedDir undoes a recorded mkdir: deletes only the sidecars this run generated (identity-verified),
// then removes generated subdirectories and the directory itself only if empty. Anything else is preserved.
func rollbackCreatedDir(ctx context.Context, client storage.Client, dirID string, meta runActionMeta, pacer *storage.Pacer) error {
	ent, err := statEntry(ctx, client, dirID)
	if errors.Is(err, errIdentityNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !ent.IsDir {
		return fmt.Errorf("目录 %s 已被替换为文件，拒绝删除", dirID)
	}
	if !meta.RecordedCreation {
		// Previous releases inferred ownership by listing the directory.
		meta.GeneratedSidecars = nil
		meta.GeneratedDirs = nil
	}
	prefix := rollbackKey(dirID) + "/"
	var hardProblems []string
	var keptNotices []string
	for _, sc := range meta.GeneratedSidecars {
		if !strings.HasPrefix(rollbackKey(sc.Path), prefix) {
			hardProblems = append(hardProblems, fmt.Sprintf("侧车 %s 不在目录 %s 内，已忽略", sc.Path, dirID))
			continue
		}
		w := sc
		w.IsDir = false
		if dErr := rollbackDeleteFile(ctx, client, sc.Path, &w, pacer, "回滚清理生成侧车: "+pathBaseDisplay(sc.Path)); dErr != nil {
			if isStopRunError(dErr) {
				return dErr
			}
			hardProblems = append(hardProblems, dErr.Error())
		}
	}
	var skippedDir bool
	for _, d := range meta.GeneratedDirs {
		if !strings.HasPrefix(rollbackKey(d), prefix) {
			continue
		}
		if dErr := rollbackDeleteEmptyDir(ctx, client, d, pacer, "回滚删除生成子目录"); dErr != nil {
			if isStopRunError(dErr) {
				return dErr
			}
			if errors.Is(dErr, storage.ErrDirNotEmpty) {
				keptNotices = append(keptNotices, fmt.Sprintf("子目录 %s 仍含非本轮生成的文件，已保留", d))
			} else if errors.Is(dErr, errRollbackDirSkipped) {
				skippedDir = true
			} else {
				hardProblems = append(hardProblems, dErr.Error())
			}
		}
	}
	if dErr := rollbackDeleteEmptyDir(ctx, client, dirID, pacer, "回滚删除新建目录"); dErr != nil {
		if isStopRunError(dErr) {
			return dErr
		}
		if errors.Is(dErr, storage.ErrDirNotEmpty) {
			keptNotices = append(keptNotices, fmt.Sprintf("目录 %s 仍含非本轮生成的文件，已保留", dirID))
		} else if errors.Is(dErr, errRollbackDirSkipped) {
			skippedDir = true
		} else {
			hardProblems = append(hardProblems, dErr.Error())
		}
	}
	if len(hardProblems) > 0 {
		return errors.New(strings.Join(append(hardProblems, keptNotices...), "; "))
	}
	if len(keptNotices) > 0 {
		return &rollbackDirKeptError{msg: strings.Join(keptNotices, "; ")}
	}
	if skippedDir {
		return fmt.Errorf("%w: %s", errRollbackDirSkipped, dirID)
	}
	return nil
}
