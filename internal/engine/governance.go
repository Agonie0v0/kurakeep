package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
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
	rows, err := e.db.ListIngestedForFingerprint(ctx)
	if err != nil {
		return 0, err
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

	groups := 0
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
			return groups, err
		}
		groups++
	}
	return groups, nil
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

	allHist, err := e.db.ListAllHistoryForExport(ctx, db.HistoryFilter{})
	if err != nil {
		return 0, nil, err
	}
	byID := make(map[int64]db.HistoryItem, len(allHist))
	for _, h := range allHist {
		byID[h.ID] = h
	}

	keptDirIDs := make(map[string]struct{}, len(keepSet))
	keptDirs := make(map[string]struct{}, len(keepSet))
	for id := range keepSet {
		if rec, ok := byID[id]; ok {
			if d := strings.TrimSpace(rec.TargetDirID); d != "" {
				keptDirIDs[d] = struct{}{}
			}
			if p := normalizeDisplaySlash(rec.TargetDir); p != "" {
				keptDirs[p] = struct{}{}
			}
		}
	}

	var toDelete []db.HistoryItem
	for _, id := range grp.HistoryIDs {
		if _, kept := keepSet[id]; kept {
			continue
		}
		if rec, ok := byID[id]; ok && rec.Action == "ingested" && !rec.DryRun {
			toDelete = append(toDelete, rec)
		}
	}
	if len(toDelete) == 0 {
		if err := e.db.UpdateDuplicateGroupStatus(ctx, groupID, "resolved"); err != nil {
			return 0, nil, err
		}
		return 0, nil, nil
	}

	deleted := 0
	errs := make([]string, 0)
	lockErr := e.WithMaintenanceLock(func() error {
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
		isCD2 := strings.EqualFold(client.BackendName(), config.BackendCD2)
		protectedDirs := e.resolveReservedDirs(ctx, client, cfg)

		for _, rec := range toDelete {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			dirID := strings.TrimSpace(rec.TargetDirID)
			dirPath := normalizeDisplaySlash(rec.TargetDir)
			_, sharedByID := keptDirIDs[dirID]
			_, sharedByPath := keptDirs[dirPath]
			_, isRoot := protectedDirs[normalizeReservedID(dirID, isCD2)]
			canDeleteDir := dirID != "" && !sharedByID && !sharedByPath && !isRoot

			var delErr error
			if canDeleteDir {
				delErr = client.Delete(ctx, []string{dirID}, pacer, "重复版本清理目录: "+rec.OriginalName)
			} else if strings.TrimSpace(rec.PrimaryFileID) != "" {
				delErr = client.Delete(ctx, []string{rec.PrimaryFileID}, pacer, "重复版本清理文件: "+rec.OriginalName)
			}
			if delErr != nil && !isNotFoundError(delErr) {
				errs = append(errs, fmt.Sprintf("#%d 删除失败: %v", rec.ID, delErr))
				if isStopRunError(delErr) {
					e.recordRiskBackoffOutcome(ctx, cfg, true)
					return delErr
				}
				continue
			}

			if canDeleteDir && cfg.Cover.LocalStrmRoot != "" {
				removeLocalStrmForHistory(cfg, rec)
			}
			_ = e.db.UpdateHistoryAction(ctx, rec.ID, "deleted_dup", "重复版本清理已删除")
			deleted++
		}
		return nil
	})
	if lockErr != nil && !isStopRunError(lockErr) {
		return deleted, errs, lockErr
	}
	if len(errs) == 0 {
		_ = e.db.UpdateDuplicateGroupStatus(ctx, groupID, "resolved")
	}
	return deleted, errs, nil
}

// RewashPreview computes a dry-run rename plan for existing ingested CN items using current word rules and aliases.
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

	rows, err := e.db.ListRecentIngestedCN(ctx, 5000)
	if err != nil {
		return nil, err
	}

	normRef := normalizeDisplaySlash(dirRef)
	cnLib := normalizeDisplaySlash(cfg.CnLibrary)

	filtered := make([]db.HistoryItem, 0, len(rows))
	existingDirs := make(map[string]int64, len(rows))
	for _, r := range rows {
		normTarget := normalizeDisplaySlash(r.TargetDir)
		existingDirs[strings.ToLower(normTarget)] = r.ID
		if normRef != "" && !matchesDirPrefix(normTarget, cnLib, normRef) {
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

// RewashExecute renames selected CN directories in cloud storage, local STRM mirror, and SQLite history.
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

	allRows, err := e.db.ListRecentIngestedCN(ctx, 5000)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]db.HistoryItem, len(allRows))
	for _, r := range allRows {
		byID[r.ID] = r
	}

	lockErr := e.WithMaintenanceLock(func() error {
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
		isCD2 := strings.EqualFold(client.BackendName(), config.BackendCD2)
		cnLib := normalizeDisplaySlash(cfg.CnLibrary)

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
			oldDir := strings.TrimSpace(it.OldDir)
			if oldDir == "" {
				oldDir = hist.TargetDir
			}
			newDir := strings.TrimSpace(it.NewDir)
			newBase := pathBaseDisplay(newDir)
			if newBase == "" || normalizeDisplaySlash(oldDir) == normalizeDisplaySlash(newDir) {
				res.Skipped++
				continue
			}

			dirID := strings.TrimSpace(it.DirID)
			if dirID == "" {
				dirID = strings.TrimSpace(hist.TargetDirID)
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
			if isCD2 && strings.HasPrefix(dirID, "/") {
				newDirID = joinDisplayPath(pathDirDisplay(dirID), newBase)
				if strings.HasPrefix(hist.PrimaryFileID, dirID+"/") {
					newPrimaryFileID = newDirID + strings.TrimPrefix(hist.PrimaryFileID, dirID)
				}
			}

			if e.coverSvc != nil && strings.TrimSpace(cfg.Cover.LocalStrmRoot) != "" {
				oldRel := relPathUnderLib(oldDir, cnLib)
				newRel := relPathUnderLib(newDir, cnLib)
				if oldRel != "" && newRel != "" {
					if strmErr := e.coverSvc.RenameLocalStrmDir(cfg.Cover.LocalStrmRoot, oldRel, newRel); strmErr != nil {
						e.logf("WARN", "rewash", 0, "重命名本地 STRM 目录失败 (%s -> %s): %v", oldRel, newRel, strmErr)
					}
				}
			}

			fp := cleaner.ComputeCNFingerprint(hist.OriginalName, newBase)
			if updErr := e.db.UpdateHistoryRewash(ctx, hist.ID, newBase, newDir, hist.KeptFiles, newDirID, newPrimaryFileID, fp); updErr != nil {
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

	lockErr := e.WithMaintenanceLock(func() error {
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
			if strings.TrimSpace(item.TargetDirID) != "" {
				entries, lErr := client.ListDir(ctx, item.TargetDirID)
				if lErr != nil {
					if isStopRunError(lErr) {
						res.StoppedEarly = true
						res.Message = "触发风控限制，巡检已提前安全停止"
						e.recordRiskBackoffOutcome(ctx, cfg, true)
						return nil
					}
					linkStatus = "missing"
				} else if strings.TrimSpace(item.PrimaryFileID) != "" {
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
				}
			} else if strings.TrimSpace(item.TargetDir) != "" {
				if _, rErr := client.ResolveDir(ctx, item.TargetDir); rErr != nil {
					if isStopRunError(rErr) {
						res.StoppedEarly = true
						res.Message = "触发风控限制，巡检已提前安全停止"
						e.recordRiskBackoffOutcome(ctx, cfg, true)
						return nil
					}
					linkStatus = "missing"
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
	target, err := e.db.GetHistory(ctx, historyID)
	if err != nil {
		return err
	}
	if cfg, cfgErr := e.db.LoadConfig(ctx); cfgErr == nil && cfg.Cover.LocalStrmRoot != "" {
		removeLocalStrmForHistory(cfg, *target)
	}
	return e.db.UpdateHistoryAction(ctx, historyID, "deleted_deadlink", "死链记录已清理")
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

	lockErr := e.WithMaintenanceLock(func() error {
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
		isCD2 := strings.EqualFold(client.BackendName(), config.BackendCD2)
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

		for i := len(actions) - 1; i >= 0; i-- {
			act := actions[i]
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if strings.EqualFold(act.Status, "reverted") {
				continue
			}
			if act.HistoryID > 0 {
				historyTouched[act.HistoryID] = true
			}

			var opErr error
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
					opErr = errors.New("missing rename rollback metadata")
				} else {
					opErr = client.Rename(ctx, targetID, act.OldName, pacer)
				}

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
					opErr = errors.New("missing move rollback metadata")
				} else {
					if isCD2 && strings.HasPrefix(restoreParent, "/") {
						if _, rErr := client.ResolveDir(ctx, restoreParent); rErr != nil && isNotFoundError(rErr) {
							parentBase := pathDirDisplay(restoreParent)
							leafName := pathBaseDisplay(restoreParent)
							if parentBase != "" && leafName != "" {
								_, _ = client.Mkdir(ctx, parentBase, leafName, pacer)
							}
						}
					} else if _, lErr := client.ListDir(ctx, restoreParent); lErr != nil && fallbackInboxID != "" {
						restoreParent = fallbackInboxID
					}

					opErr = client.Move(ctx, fileID, restoreParent, pacer)
					if opErr == nil && isCD2 && strings.HasPrefix(restoreParent, "/") {
						baseName := pathBaseDisplay(fileID)
						if baseName == "" {
							baseName = strings.TrimSpace(act.OldName)
						}
						if baseName != "" {
							remappedID[fileID] = joinDisplayPath(restoreParent, baseName)
						}
					}
				}

			case "mkdir":
				dirID := strings.TrimSpace(act.DstID)
				if dirID == "" {
					opErr = errors.New("missing mkdir rollback metadata")
				} else if _, isRoot := libRoots[normalizeReservedID(dirID, isCD2)]; isRoot {
					opErr = errors.New("refusing to delete library root directory")
				} else {
					if actErr := pacer.Act(ctx, "rollback_list_dir:"+dirID); actErr != nil {
						opErr = actErr
					} else {
						entries, listErr := client.ListDir(ctx, dirID)
						if listErr != nil {
							if isNotFoundError(listErr) {
								opErr = nil
							} else {
								opErr = listErr
							}
						} else {
							hasNonArtifact := false
							var sidecarIDs []string
							for _, ent := range entries {
								if ent.IsDir || !isGeneratedSidecarFile(ent.Name) {
									hasNonArtifact = true
									break
								}
								sidecarIDs = append(sidecarIDs, ent.ID)
							}
							if hasNonArtifact {
								opErr = fmt.Errorf("目录 %s 仍含非侧车文件，跳过删除", dirID)
							} else {
								if len(sidecarIDs) > 0 {
									_ = client.Delete(ctx, sidecarIDs, pacer, "回滚清理侧车文件")
								}
								opErr = client.Delete(ctx, []string{dirID}, pacer, "回滚删除新建目录")
								if isNotFoundError(opErr) {
									opErr = nil
								}
							}
						}
					}
				}

			default:
				opErr = fmt.Errorf("unsupported rollback action_type: %s", act.ActionType)
			}

			if opErr != nil {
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

		for histID := range historyTouched {
			if historyHasFailure[histID] {
				continue
			}
			if h, hErr := e.db.GetHistory(ctx, histID); hErr == nil && h != nil && cfg.Cover.LocalStrmRoot != "" {
				removeLocalStrmForHistory(cfg, *h)
			}
			_ = e.db.UpdateHistoryAction(ctx, histID, "rolled_back", "已执行运行回滚")
		}
		return nil
	})
	if lockErr != nil && !isStopRunError(lockErr) {
		return nil, lockErr
	}
	return res, nil
}

func removeLocalStrmForHistory(cfg config.AppConfig, rec db.HistoryItem) {
	root := strings.TrimSpace(cfg.Cover.LocalStrmRoot)
	if root == "" {
		return
	}
	lib := strings.TrimSpace(cfg.CategoryLibraryDir(rec.MediaType))
	if lib == "" {
		if rec.MediaType == mediaTypeJAV {
			lib = cfg.JavLibrary
		} else {
			lib = cfg.CnLibrary
		}
	}
	relDir := relPathUnderLib(rec.TargetDir, lib)
	if relDir == "" {
		return
	}
	target := filepath.Join(root, filepath.FromSlash(relDir))
	cleanRoot := filepath.Clean(root)
	cleanTarget := filepath.Clean(target)
	if cleanTarget == cleanRoot || !strings.HasPrefix(cleanTarget, cleanRoot+string(filepath.Separator)) {
		return
	}
	_ = os.RemoveAll(cleanTarget)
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
		strings.Contains(msg, "no such file") ||
		strings.Contains(msg, "不存在") ||
		strings.Contains(msg, "404") ||
		strings.Contains(msg, "enoent")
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
	hasCover bool,
	client storage.Client,
	pacer *storage.Pacer,
) {
	if e.coverSvc == nil || hist == nil {
		return
	}
	premiered, _ := cleaner.ExtractDate(originalName)
	nfoBytes, err := cover.RenderCNNFO(cover.CNMovieNFO{
		Title:         cleanTitle,
		OriginalTitle: originalName,
		Premiered:     premiered,
		DateAdded:     e.nowFn().Format("2006-01-02"),
		HasPoster:     hasCover,
		HasFanart:     hasCover,
	})
	if err != nil {
		e.logf("WARN", "nfo", runID, "生成国产 movie.nfo 失败 (%s): %v", relDir, err)
		return
	}
	delivered, warns := e.coverSvc.DeliverNFO(ctx, cfg.Cover, relDir, targetDirID, nfoBytes, client, pacer)
	for _, w := range warns {
		e.logf("WARN", "nfo", runID, "写入 movie.nfo 警告 (%s): %s", relDir, w)
	}
	if len(delivered) > 0 {
		hasNFO := false
		for _, kf := range hist.KeptFiles {
			if strings.EqualFold(kf, "movie.nfo") {
				hasNFO = true
				break
			}
		}
		if !hasNFO {
			hist.KeptFiles = append(hist.KeptFiles, "movie.nfo")
		}
	}
}

func (e *Engine) recordRunActions(ctx context.Context, runID, historyID int64, backend string, actions []db.RunAction) {
	if e.db == nil || runID <= 0 || len(actions) == 0 {
		return
	}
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
		_ = e.db.InsertRunAction(context.Background(), &act)
	}
}
