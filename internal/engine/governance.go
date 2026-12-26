package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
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

// RewashPreviewFile describes one inner video file rename planned during a CN rewash.
type RewashPreviewFile struct {
	RelSubDir string `json:"rel_sub_dir,omitempty"`
	OldName   string `json:"old_name"`
	NewName   string `json:"new_name"`
}

// RewashPreviewItem describes one proposed CN directory / inner-video rewash.
type RewashPreviewItem struct {
	HistoryID         int64               `json:"history_id"`
	DirID             string              `json:"dir_id"`
	OldDir            string              `json:"old_dir"`
	NewDir            string              `json:"new_dir"`
	OldVideo          string              `json:"old_video"`
	NewVideo          string              `json:"new_video"`
	InnerVideoChanges int                 `json:"inner_video_changes,omitempty"`
	Files             []RewashPreviewFile `json:"files,omitempty"`
	Conflict          bool                `json:"conflict"`
	Reason            string              `json:"reason"`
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

const (
	rewashMaxTreeDepth     = 8
	rewashBatchRenameChunk = 50
)

type rewashStemPair struct {
	oldStem string
	newStem string
}

type rewashSubDirSync struct {
	relSubDir     string
	dirTitle      string
	stemPairs     []rewashStemPair
	oldVideoNames []string
	newVideos     []strm.SyncVideoInput
	subRenames    []strm.SubtitleRenamePair
}

type rewashDirNode struct {
	relSubDir string
	dirID     string
	dirTitle  string
	entries   []storage.Entry
}

type rewashPlannedVideoRename struct {
	entry      storage.Entry
	oldStem    string
	newStem    string
	targetName string
}

func splitRewashKeptRel(raw string) (relSubDir, fileName string) {
	norm := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/"), "/")
	if norm == "" {
		return "", ""
	}
	dir := path.Dir(norm)
	if dir == "." || dir == "/" {
		dir = ""
	}
	return dir, path.Base(norm)
}

func formatRewashKeptRel(relSubDir, fileName string) string {
	if strings.TrimSpace(relSubDir) == "" {
		return fileName
	}
	return strings.Trim(strings.ReplaceAll(relSubDir, `\`, "/"), "/") + "/" + fileName
}

func deduplicateRewashFileName(name string, occupied map[string]struct{}) string {
	if _, exists := occupied[strings.ToLower(name)]; !exists {
		return name
	}
	ext := filepathExtLower(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s (%d)%s", stem, i, ext)
		if _, exists := occupied[strings.ToLower(cand)]; !exists {
			return cand
		}
	}
}

// planRewashDirVideoRenames computes deterministic, collision-safe pure-keyword target filenames
// for all non-serial videos inside one directory of a multi-video collection.
func planRewashDirVideoRenames(
	entries []storage.Entry,
	dirTitle string,
	maxLen int,
	cfg config.AppConfig,
	aliases []cleaner.TitleAlias,
) []rewashPlannedVideoRename {
	occupied := make(map[string]struct{}, len(entries))
	type candidate struct {
		entry     storage.Entry
		ext       string
		oldStem   string
		cleanStem string
	}
	var cands []candidate

	for _, ent := range entries {
		if ent.IsDir {
			continue
		}
		if !cleaner.IsVideo(ent.Name) {
			occupied[strings.ToLower(ent.Name)] = struct{}{}
			continue
		}
		if cleaner.ParseSerialVideoWithOptions(ent.Name, cfg.Words, cfg.Words.NormalizeSimplified).IsSerial {
			occupied[strings.ToLower(ent.Name)] = struct{}{}
			continue
		}
		ext := filepathExtLower(ent.Name)
		oldStem := strings.TrimSuffix(ent.Name, ext)
		rawStem := cleanCNVideoNameWithAliases(ent.Name, maxLen, cfg.Words, aliases, false, nil)
		rawStem = stripRedundantFolderPrefix(rawStem, dirTitle)
		cleanStem := sanitizeCNTitle(rawStem, maxLen)
		if cleanStem == "" || cleanStem+ext == ent.Name {
			occupied[strings.ToLower(ent.Name)] = struct{}{}
			continue
		}
		cands = append(cands, candidate{
			entry:     ent,
			ext:       ext,
			oldStem:   oldStem,
			cleanStem: cleanStem,
		})
	}

	if len(cands) == 0 {
		return nil
	}

	out := make([]rewashPlannedVideoRename, 0, len(cands))
	for _, c := range cands {
		targetName := deduplicateRewashFileName(c.cleanStem+c.ext, occupied)
		occupied[strings.ToLower(targetName)] = struct{}{}
		if targetName == c.entry.Name {
			continue
		}
		out = append(out, rewashPlannedVideoRename{
			entry:      c.entry,
			oldStem:    c.oldStem,
			newStem:    strings.TrimSuffix(targetName, c.ext),
			targetName: targetName,
		})
	}
	return out
}

func hasInDirRenameCollision(renames []rewashPlannedVideoRename) bool {
	if len(renames) < 2 {
		return false
	}
	srcSet := make(map[string]struct{}, len(renames))
	for _, r := range renames {
		srcSet[strings.ToLower(r.entry.Name)] = struct{}{}
	}
	for _, r := range renames {
		if strings.EqualFold(r.entry.Name, r.targetName) {
			continue
		}
		if _, hitsSrc := srcSet[strings.ToLower(r.targetName)]; hitsSrc {
			return true
		}
	}
	return false
}

func isDirLevelSidecarFile(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "poster.jpg", "fanart.jpg", "thumb.jpg", "landscape.jpg", "banner.jpg", "movie.nfo", "folder.jpg":
		return true
	default:
		return false
	}
}

func replaceMatchingSidecarStem(fileName, oldStem, newStem string) (string, bool) {
	if oldStem == "" || newStem == "" || len(fileName) <= len(oldStem) {
		return "", false
	}
	if !strings.EqualFold(fileName[:len(oldStem)], oldStem) {
		return "", false
	}
	rest := fileName[len(oldStem):]
	if strings.HasPrefix(rest, ".") {
		return newStem + rest, true
	}
	lowerRest := strings.ToLower(rest)
	for _, suf := range []string{"-poster.", "-fanart.", "-thumb.", "-landscape.", "-banner.", "-clearlogo."} {
		if strings.HasPrefix(lowerRest, suf) {
			return newStem + rest, true
		}
	}
	return "", false
}

func collectRewashDirTree(
	ctx context.Context,
	client storage.Client,
	rootDirID string,
	rootTitle string,
	maxDepth int,
) ([]rewashDirNode, int, bool, error) {
	var nodes []rewashDirNode
	totalVideos := 0
	hasVideoSubdirs := false

	var walk func(relSubDir, dirID, dirTitle string, depth int) error
	walk = func(relSubDir, dirID, dirTitle string, depth int) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		entries, err := client.ListDir(ctx, dirID)
		if err != nil {
			if isStopRunError(err) {
				return err
			}
			return nil
		}
		var files []storage.Entry
		var subdirs []storage.Entry
		dirVideos := 0
		for _, ent := range entries {
			if ent.IsDir {
				name := strings.TrimSpace(ent.Name)
				if name == "" || strings.HasPrefix(name, ".") || strings.EqualFold(name, "@eaDir") {
					continue
				}
				subdirs = append(subdirs, ent)
				continue
			}
			files = append(files, ent)
			if cleaner.IsVideo(ent.Name) {
				dirVideos++
			}
		}
		totalVideos += dirVideos
		if relSubDir != "" && dirVideos > 0 {
			hasVideoSubdirs = true
		}
		nodes = append(nodes, rewashDirNode{
			relSubDir: relSubDir,
			dirID:     dirID,
			dirTitle:  dirTitle,
			entries:   files,
		})

		if depth >= maxDepth || len(subdirs) == 0 {
			return nil
		}
		sort.SliceStable(subdirs, func(i, j int) bool {
			return naturalNameLess(subdirs[i].Name, subdirs[j].Name)
		})
		for _, sub := range subdirs {
			if err := walk(joinRelSubDir(relSubDir, sub.Name), sub.ID, sub.Name, depth+1); err != nil {
				return err
			}
		}
		return nil
	}

	if err := walk("", rootDirID, rootTitle, 0); err != nil {
		return nodes, totalVideos, hasVideoSubdirs, err
	}
	return nodes, totalVideos, hasVideoSubdirs, nil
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
		dirChanged := normalizeDisplaySlash(newDir) != normalizeDisplaySlash(oldDir)

		// Inspect KeptFiles (zero extra cloud API calls) to detect inner-video cleanups
		// for both single-video works and multi-video / nested collections.
		type keptDirGroup struct {
			relSubDir string
			entries   []storage.Entry
		}
		dirOrder := make([]string, 0, 4)
		dirGroups := make(map[string]*keptDirGroup)
		videoCount := 0
		hasNestedVideo := false
		var singleVideoRel, singleVideoName string

		for _, kf := range r.KeptFiles {
			relSub, fileName := splitRewashKeptRel(kf)
			if fileName == "" {
				continue
			}
			grp := dirGroups[relSub]
			if grp == nil {
				grp = &keptDirGroup{relSubDir: relSub}
				dirGroups[relSub] = grp
				dirOrder = append(dirOrder, relSub)
			}
			grp.entries = append(grp.entries, storage.Entry{Name: fileName})
			if cleaner.IsVideo(fileName) {
				videoCount++
				if relSub != "" {
					hasNestedVideo = true
				}
				if videoCount == 1 {
					singleVideoRel = relSub
					singleVideoName = fileName
				}
			}
		}

		sort.SliceStable(dirOrder, func(i, j int) bool {
			if dirOrder[i] == "" {
				return dirOrder[j] != ""
			}
			if dirOrder[j] == "" {
				return false
			}
			return naturalNameLess(dirOrder[i], dirOrder[j])
		})

		innerChanges := 0
		sampleOldVideo := ""
		sampleNewVideo := ""
		var previewFiles []RewashPreviewFile

		if videoCount >= 2 || hasNestedVideo {
			for _, relSub := range dirOrder {
				grp := dirGroups[relSub]
				dirTitle := newTitle
				if relSub != "" {
					dirTitle = pathBaseDisplay(relSub)
				}
				planned := planRewashDirVideoRenames(grp.entries, dirTitle, maxLen, cfg, aliases)
				innerChanges += len(planned)
				for _, p := range planned {
					previewFiles = append(previewFiles, RewashPreviewFile{
						RelSubDir: relSub,
						OldName:   p.entry.Name,
						NewName:   p.targetName,
					})
				}
				if sampleOldVideo == "" && len(planned) > 0 {
					sampleOldVideo = formatRewashKeptRel(relSub, planned[0].entry.Name)
					sampleNewVideo = formatRewashKeptRel(relSub, planned[0].targetName)
				}
			}
		} else if videoCount == 1 {
			ext := filepathExtLower(singleVideoName)
			if !dirChanged {
				cleanStem := sanitizeCNTitle(cleanCNVideoNameWithAliases(singleVideoName, maxLen, cfg.Words, aliases, false, nil), maxLen)
				if cleanStem == "" {
					cleanStem = newTitle
				}
				if targetName := cleanStem + ext; cleanStem != "" && targetName != singleVideoName {
					innerChanges = 1
					sampleOldVideo = formatRewashKeptRel(singleVideoRel, singleVideoName)
					sampleNewVideo = formatRewashKeptRel(singleVideoRel, targetName)
					previewFiles = append(previewFiles, RewashPreviewFile{
						RelSubDir: singleVideoRel,
						OldName:   singleVideoName,
						NewName:   targetName,
					})
				}
			} else {
				targetName := newTitle + ext
				if singleVideoName != targetName {
					previewFiles = append(previewFiles, RewashPreviewFile{
						RelSubDir: singleVideoRel,
						OldName:   singleVideoName,
						NewName:   targetName,
					})
				}
			}
		}

		if !dirChanged && innerChanges == 0 {
			continue
		}

		oldVideo := firstVideoFileName(r.KeptFiles, oldTitle+".mp4")
		newVideo := newTitle + filepathExtLower(oldVideo)
		if sampleOldVideo != "" {
			oldVideo = sampleOldVideo
			newVideo = sampleNewVideo
		}

		item := RewashPreviewItem{
			HistoryID:         r.ID,
			DirID:             r.TargetDirID,
			OldDir:            oldDir,
			NewDir:            newDir,
			OldVideo:          oldVideo,
			NewVideo:          newVideo,
			InnerVideoChanges: innerChanges,
			Files:             previewFiles,
		}

		normNewLower := strings.ToLower(normalizeDisplaySlash(newDir))
		if strings.TrimSpace(r.TargetDirID) == "" {
			item.Conflict = true
			item.Reason = "缺少云盘目录 ID (target_dir_id)"
		} else if dirChanged {
			if ownerID, exists := existingDirs[normNewLower]; exists && ownerID != r.ID {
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

func estimateRewashItemFiles(
	hist db.HistoryItem,
	it RewashExecuteItem,
	maxLen int,
	cfg config.AppConfig,
	aliases []cleaner.TitleAlias,
) int {
	oldDir := strings.TrimSpace(hist.TargetDir)
	if oldDir == "" {
		oldDir = strings.TrimSpace(it.OldDir)
	}
	newBase := sanitizeCNTitle(pathBaseDisplay(firstNonEmpty(strings.TrimSpace(it.NewDir), oldDir)), maxLen)
	if newBase == "" {
		return 0
	}
	newDir := joinDisplayPath(pathDirDisplay(oldDir), newBase)
	dirChanged := normalizeDisplaySlash(oldDir) != normalizeDisplaySlash(newDir)

	type keptDirGroup struct {
		entries []storage.Entry
	}
	dirOrder := make([]string, 0, 4)
	dirGroups := make(map[string]*keptDirGroup)
	videoCount := 0
	hasNestedVideo := false
	var singleVideoName string

	for _, kf := range hist.KeptFiles {
		relSub, fileName := splitRewashKeptRel(kf)
		if fileName == "" {
			continue
		}
		grp := dirGroups[relSub]
		if grp == nil {
			grp = &keptDirGroup{}
			dirGroups[relSub] = grp
			dirOrder = append(dirOrder, relSub)
		}
		grp.entries = append(grp.entries, storage.Entry{Name: fileName})
		if cleaner.IsVideo(fileName) {
			videoCount++
			if relSub != "" {
				hasNestedVideo = true
			}
			if videoCount == 1 {
				singleVideoName = fileName
			}
		}
	}

	est := 0
	if dirChanged {
		est++
	}
	if videoCount >= 2 || hasNestedVideo {
		for _, relSub := range dirOrder {
			dirTitle := newBase
			if relSub != "" {
				dirTitle = pathBaseDisplay(relSub)
			}
			est += len(planRewashDirVideoRenames(dirGroups[relSub].entries, dirTitle, maxLen, cfg, aliases))
		}
	} else if videoCount == 1 {
		ext := filepathExtLower(singleVideoName)
		if !dirChanged {
			cleanStem := sanitizeCNTitle(cleanCNVideoNameWithAliases(singleVideoName, maxLen, cfg.Words, aliases, false, nil), maxLen)
			if cleanStem == "" {
				cleanStem = newBase
			}
			if cleanStem != "" && cleanStem+ext != singleVideoName {
				est++
			}
		} else if newBase+ext != singleVideoName {
			est++
		}
	}
	return est
}

// RewashExecute renames selected clean-pipeline directories and inner primary/multi-video/sidecar files
// in cloud storage, local STRM/NFO mirror, and SQLite history + media index.
func (e *Engine) RewashExecute(ctx context.Context, dirRef string, items []RewashExecuteItem) (*RewashExecuteResult, error) {
	res, _, err := e.rewashExecuteInternal(ctx, dirRef, items)
	if err != nil {
		if isStopRunError(err) {
			if res != nil {
				res.OK = false
			}
			return res, nil
		}
		return nil, err
	}
	return res, nil
}

// StartRewashAsync validates and launches CN directory/file rewash asynchronously in the background.
func (e *Engine) StartRewashAsync(dirRef string, items []RewashExecuteItem) (*BgTaskSnapshot, error) {
	if e == nil || e.db == nil {
		return nil, errors.New("database is nil")
	}
	if len(items) == 0 {
		return nil, errors.New("请选择至少一条待重洗记录")
	}
	if e.IsEngineBusy() {
		return nil, e.busyError(ErrMaintenanceBusy)
	}

	itemsCopy := append([]RewashExecuteItem(nil), items...)
	estimatedFiles := 0
	if cfg, err := e.db.LoadConfig(e.effectiveCtx()); err == nil {
		aliases := e.loadTitleAliases(e.effectiveCtx())
		maxLen := cfg.Jav.MaxTitleLen
		if maxLen <= 0 {
			maxLen = 60
		}
		if allRows, rErr := e.db.ListIngestedByMediaTypes(e.effectiveCtx(), cleanPipelineMediaTypes(cfg), 0); rErr == nil {
			byID := make(map[int64]db.HistoryItem, len(allRows))
			for _, r := range allRows {
				byID[r.ID] = r
			}
			for _, it := range itemsCopy {
				if hist, ok := byID[it.HistoryID]; ok {
					estimatedFiles += estimateRewashItemFiles(hist, it, maxLen, cfg, aliases)
				}
			}
		}
	}

	taskCtx, cancel := context.WithCancel(e.effectiveCtx())
	snap, ok := e.bgTasks.Begin(BgKindRewash, "批量重洗命名", estimatedFiles, len(itemsCopy), true, cancel, map[string]any{
		"dir_ref":       dirRef,
		"renamed_files": 0,
	})
	if !ok {
		cancel()
		return nil, ErrMaintenanceBusy
	}

	e.RunBgTracked(func(_ context.Context) {
		defer cancel()
		res, renamedFiles, err := e.rewashExecuteInternal(taskCtx, dirRef, itemsCopy)
		status := BgTaskDone
		var errs []string
		renamedDirs := 0
		skippedDirs := 0
		if res != nil {
			renamedDirs = res.Renamed
			skippedDirs = res.Skipped
			errs = append(errs, res.Errors...)
		}
		if err != nil && !errors.Is(err, context.Canceled) && !isStopRunError(err) {
			errs = append(errs, err.Error())
		}
		summaryMsg := ""
		switch {
		case taskCtx.Err() != nil || errors.Is(err, context.Canceled):
			status = BgTaskCancelled
			summaryMsg = fmt.Sprintf("重洗已停止：已完成 %d/%d 个目录，重命名 %d 个文件", renamedDirs, len(itemsCopy), renamedFiles)
		case err != nil || (res != nil && !res.OK && renamedDirs == 0):
			status = BgTaskFailed
			summaryMsg = fmt.Sprintf("重洗失败：处理 %d 个目录，重命名 %d 个文件，错误 %d 项", renamedDirs, renamedFiles, len(errs))
		default:
			if skippedDirs > 0 {
				summaryMsg = fmt.Sprintf("重洗完成：处理 %d 个目录，重命名 %d 个文件，跳过 %d 个", renamedDirs, renamedFiles, skippedDirs)
			} else {
				summaryMsg = fmt.Sprintf("重洗完成：处理 %d 个目录，重命名 %d 个文件", renamedDirs, renamedFiles)
			}
		}
		e.bgTasks.Finish(BgKindRewash, status, summaryMsg, errs, func(s *BgTaskSnapshot) {
			s.SubTotal = len(itemsCopy)
			if status == BgTaskDone {
				s.SubDone = len(itemsCopy)
				if s.Done > s.Total {
					s.Total = s.Done
				} else if s.Done < s.Total {
					s.Total = s.Done
				}
			}
			s.Succeeded = renamedDirs
			s.Skipped = skippedDirs
			s.Failed = len(errs)
			s.Current = ""
			if s.Meta == nil {
				s.Meta = make(map[string]any)
			}
			s.Meta["dir_ref"] = dirRef
			s.Meta["renamed_files"] = renamedFiles
		})
	})

	return &snap, nil
}

func (e *Engine) rewashExecuteInternal(ctx context.Context, dirRef string, items []RewashExecuteItem) (*RewashExecuteResult, int, error) {
	if e.db == nil {
		return nil, 0, errors.New("database is nil")
	}
	res := &RewashExecuteResult{
		OK:     true,
		Errors: make([]string, 0),
	}
	if len(items) == 0 {
		return res, 0, nil
	}

	totalRenamedFiles := 0
	lockErr := e.WithMaintenanceTask(ctx, "organizing", "批量重洗命名", true, func(ctx context.Context) error {
		cfg, err := e.db.LoadConfig(ctx)
		if err != nil {
			return err
		}
		aliases := e.loadTitleAliases(ctx)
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

		totalDirs := len(items)
		estByItem := make([]int, totalDirs)
		totalFiles := 0
		for i, it := range items {
			if hist, ok := byID[it.HistoryID]; ok {
				est := estimateRewashItemFiles(hist, it, maxLen, cfg, aliases)
				estByItem[i] = est
				totalFiles += est
			}
		}
		doneFiles := 0
		dirDoneCount := 0

		updateProgress := func(current, msg string) {
			if doneFiles > totalFiles {
				totalFiles = doneFiles
			}
			e.bgTasks.Update(BgKindRewash, func(s *BgTaskSnapshot) {
				s.Total = totalFiles
				s.Done = doneFiles
				s.SubTotal = totalDirs
				s.SubDone = dirDoneCount
				s.Succeeded = res.Renamed
				s.Skipped = res.Skipped
				s.Failed = len(res.Errors)
				s.Current = current
				s.Message = msg
				if s.Meta == nil {
					s.Meta = make(map[string]any)
				}
				s.Meta["renamed_files"] = totalRenamedFiles
			})
			e.updateStepProgress("organizing", msg, doneFiles, totalFiles)
		}

		client, err := e.storageFactory(cfg)
		if err != nil {
			return err
		}
		defer closeIfCloser(client)

		var embyRefreshPaths []string
		embyRefreshSeen := make(map[string]struct{})
		addEmbyRefreshPath := func(p string) {
			norm := normalizeDisplaySlash(p)
			if norm == "" || norm == "/" {
				return
			}
			key := strings.ToLower(norm)
			if _, exists := embyRefreshSeen[key]; exists {
				return
			}
			embyRefreshSeen[key] = struct{}{}
			embyRefreshPaths = append(embyRefreshPaths, norm)
		}
		defer func() {
			if len(embyRefreshPaths) > 0 {
				e.scheduleEmbyPathRefresh(cfg, embyRefreshPaths)
			}
		}()

		pacer := e.newPacerWithBackoff(ctx, cfg, false, nil)
		isPathBased := isPathBasedBackend(client.BackendName())
		scope := storageInstanceID(cfg, client)
		brc, supportsBatchRename := client.(storage.FileBatchRenameClient)

		for dirIdx, it := range items {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			hist, ok := byID[it.HistoryID]
			if !ok {
				res.Skipped++
				res.Errors = append(res.Errors, fmt.Sprintf("#%d 未找到对应入库记录", it.HistoryID))
				dirDoneCount++
				updateProgress(it.OldDir, fmt.Sprintf("跳过记录 (%d/%d): #%d 未找到", dirIdx+1, totalDirs, it.HistoryID))
				continue
			}
			oldDir := strings.TrimSpace(hist.TargetDir)
			if oldDir == "" {
				oldDir = strings.TrimSpace(it.OldDir)
			}
			newBase := sanitizeCNTitle(pathBaseDisplay(firstNonEmpty(strings.TrimSpace(it.NewDir), oldDir)), maxLen)
			if newBase == "" {
				res.Skipped++
				dirDoneCount++
				updateProgress(oldDir, fmt.Sprintf("跳过目录 (%d/%d): 目标名称为空", dirIdx+1, totalDirs))
				continue
			}
			newDir := joinDisplayPath(pathDirDisplay(oldDir), newBase)
			dirChanged := normalizeDisplaySlash(oldDir) != normalizeDisplaySlash(newDir)

			dirID := strings.TrimSpace(hist.TargetDirID)
			if dirID == "" {
				dirID = strings.TrimSpace(it.DirID)
			}
			if dirID == "" {
				res.Skipped++
				res.Errors = append(res.Errors, fmt.Sprintf("#%d 缺少目录 ID", hist.ID))
				dirDoneCount++
				updateProgress(oldDir, fmt.Sprintf("跳过目录 (%d/%d): 缺少目录 ID", dirIdx+1, totalDirs))
				continue
			}

			updateProgress(oldDir, fmt.Sprintf("正在扫描目录 (%d/%d): %s", dirIdx+1, totalDirs, newBase))

			libDir := normalizeDisplaySlash(categoryLibraryDirForHistory(cfg, hist.MediaType))
			oldRel := relPathUnderLib(oldDir, libDir)
			newRel := relPathUnderLib(newDir, libDir)
			localDirMoved := false

			newDirID := dirID
			newPrimaryFileID := hist.PrimaryFileID
			if dirChanged {
				if renErr := client.Rename(ctx, dirID, newBase, pacer); renErr != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					res.OK = false
					res.Errors = append(res.Errors, fmt.Sprintf("#%d 重命名失败: %v", hist.ID, renErr))
					if isStopRunError(renErr) {
						e.recordRiskBackoffOutcome(ctx, cfg, true)
						return renErr
					}
					dirDoneCount++
					updateProgress(oldDir, fmt.Sprintf("目录重命名失败 (%d/%d): %s", dirIdx+1, totalDirs, newBase))
					continue
				}
				doneFiles++
				if isPathBased && strings.HasPrefix(dirID, "/") {
					newDirID = joinCD2ChildPath(pathDirDisplay(dirID), newBase)
					if strings.HasPrefix(hist.PrimaryFileID, dirID+"/") {
						newPrimaryFileID = newDirID + strings.TrimPrefix(hist.PrimaryFileID, dirID)
					}
				}
				localDirMoved = e.syncRewashLocalDirMove(cfg, hist.MediaType, oldDir, oldRel, newDir, newRel, true)
				addEmbyRefreshPath(newDir)
				if parentOld := pathDirDisplay(oldDir); parentOld != "" && parentOld != "/" {
					addEmbyRefreshPath(parentOld)
				}
				updateProgress(newBase, fmt.Sprintf("正在重洗 (%d/%d 文件): %s", doneFiles, totalFiles, newBase))
			} else {
				newDir = oldDir
			}

			oldTitle := firstNonEmpty(strings.TrimSpace(hist.JavTitle), pathBaseDisplay(oldDir))
			updatedKeptFiles := append([]string(nil), hist.KeptFiles...)
			renamedByRel := make(map[string]string)   // lower(relPath) -> newRelPath
			renamedByBase := make(map[string]string)  // lower(rootBaseName) -> newBaseName (fallback for legacy flat kept_files)
			renamedStorageID := make(map[string]string)
			var subSyncs []rewashSubDirSync
			innerRenamedCount := 0

			applyKeptRenames := func() []string {
				out := append([]string(nil), updatedKeptFiles...)
				if len(renamedByRel) == 0 && len(renamedByBase) == 0 {
					return out
				}
				for i, kf := range out {
					relSub, fileName := splitRewashKeptRel(kf)
					if fileName == "" {
						continue
					}
					normRel := formatRewashKeptRel(relSub, fileName)
					if mapped, ok := renamedByRel[strings.ToLower(normRel)]; ok {
						out[i] = mapped
						continue
					}
					if relSub == "" {
						if mapped, ok := renamedByBase[strings.ToLower(fileName)]; ok {
							out[i] = mapped
						}
					}
				}
				return out
			}

			detachedOpCtx := func() (context.Context, context.CancelFunc) {
				base := ctx
				if base == nil {
					base = context.Background()
				}
				return context.WithTimeout(context.WithoutCancel(base), 15*time.Second)
			}

			persistItemState := func(syncLocal bool) error {
				pCtx := ctx
				var pCancel context.CancelFunc
				if pCtx == nil || pCtx.Err() != nil {
					pCtx, pCancel = detachedOpCtx()
					defer pCancel()
				}
				finalKept := applyKeptRenames()
				if syncLocal {
					if dirChanged && !localDirMoved {
						localDirMoved = e.syncRewashLocalDirMove(cfg, hist.MediaType, oldDir, oldRel, newDir, newRel, true)
					}
					for _, sub := range subSyncs {
						e.syncRewashSubDir(pCtx, cfg, client, hist.MediaType, oldDir, oldRel, newDir, newRel, dirChanged, localDirMoved, sub)
					}
				}
				fp := cleaner.ComputeCNFingerprint(hist.OriginalName, newBase)
				if updErr := e.db.UpdateHistoryRewash(pCtx, hist.ID, newBase, newDir, finalKept, newDirID, newPrimaryFileID, fp); updErr != nil {
					return updErr
				}
				e.syncRewashMediaIndex(pCtx, hist, scope, newBase, newDir, newDirID, newPrimaryFileID, dirChanged, isPathBased, renamedByRel, renamedStorageID)
				return nil
			}

			treeNodes, totalVideos, hasVideoSubdirs, walkErr := collectRewashDirTree(ctx, client, newDirID, newBase, rewashMaxTreeDepth)
			if walkErr != nil {
				if isStopRunError(walkErr) {
					res.OK = false
					res.Errors = append(res.Errors, fmt.Sprintf("#%d 扫描目录触发风控: %v", hist.ID, walkErr))
					e.recordRiskBackoffOutcome(ctx, cfg, true)
				}
				if dirChanged {
					_ = persistItemState(true)
				}
				return walkErr
			}

			isMultiCollection := totalVideos >= 2 || hasVideoSubdirs
			if !isMultiCollection {
				// Traditional single-video work (also supports !dirChanged when the lone video carries noisy tags).
				expectedOldVideo := firstVideoFileName(hist.KeptFiles, oldTitle+".mp4")
				oldVideoStem := strings.TrimSuffix(expectedOldVideo, filepathExtLower(expectedOldVideo))
				var oldVideoNames []string
				if expectedOldVideo != "" {
					oldVideoNames = append(oldVideoNames, expectedOldVideo)
				}
				var newVideos []strm.SyncVideoInput
				var subRenames []strm.SubtitleRenamePair
				var stemPairs []rewashStemPair

				var rootEntries []storage.Entry
				if len(treeNodes) > 0 {
					rootEntries = treeNodes[0].entries
				}
				var primaryEntry *storage.Entry
				var videoEntries []storage.Entry
				for i := range rootEntries {
					ent := rootEntries[i]
					if ent.IsDir || !cleaner.IsVideo(ent.Name) {
						continue
					}
					videoEntries = append(videoEntries, ent)
					if newPrimaryFileID != "" && ent.ID == newPrimaryFileID && primaryEntry == nil {
						vCopy := rootEntries[i]
						primaryEntry = &vCopy
					}
				}
				if primaryEntry == nil {
					for i := range rootEntries {
						if !rootEntries[i].IsDir && cleaner.IsVideo(rootEntries[i].Name) && strings.EqualFold(rootEntries[i].Name, expectedOldVideo) {
							vCopy := rootEntries[i]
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
					targetStem := newBase
					if !dirChanged {
						cleaned := sanitizeCNTitle(cleanCNVideoNameWithAliases(primaryEntry.Name, maxLen, cfg.Words, aliases, false, nil), maxLen)
						if cleaned != "" {
							targetStem = cleaned
						} else {
							targetStem = actualOldStem
						}
					}
					newVideoName := targetStem + oldExt
					actualForItem := 0
					if dirChanged {
						actualForItem++
					}
					if primaryEntry.Name != newVideoName {
						actualForItem++
					}
					if actualForItem > estByItem[dirIdx] {
						totalFiles += actualForItem - estByItem[dirIdx]
					}
					postVideoName := primaryEntry.Name
					postFileID := primaryEntry.ID
					if primaryEntry.Name != newVideoName {
						if ctx.Err() != nil {
							if dirChanged {
								_ = persistItemState(true)
							}
							return ctx.Err()
						}
						if vErr := client.Rename(ctx, primaryEntry.ID, newVideoName, pacer); vErr != nil {
							if ctx.Err() != nil {
								if dirChanged {
									_ = persistItemState(true)
								}
								return ctx.Err()
							}
							e.logf("WARN", "rewash", 0, "重命名目录内视频文件失败 (#%d %s -> %s): %v", hist.ID, primaryEntry.Name, newVideoName, vErr)
							if isStopRunError(vErr) && !isNotFoundError(vErr) {
								res.OK = false
								res.Errors = append(res.Errors, fmt.Sprintf("#%d 视频重命名触发风控: %v", hist.ID, vErr))
								e.recordRiskBackoffOutcome(ctx, cfg, true)
								if dirChanged {
									_ = persistItemState(true)
								}
								return vErr
							}
							doneFiles++
							currentLabel := newBase + " / " + primaryEntry.Name
							updateProgress(currentLabel, fmt.Sprintf("正在重洗 (%d/%d 文件): %s", doneFiles, totalFiles, currentLabel))
						} else {
							innerRenamedCount++
							totalRenamedFiles++
							doneFiles++
							renamedByRel[strings.ToLower(primaryEntry.Name)] = newVideoName
							renamedByBase[strings.ToLower(primaryEntry.Name)] = newVideoName
							if expectedOldVideo != "" {
								renamedByRel[strings.ToLower(expectedOldVideo)] = newVideoName
								renamedByBase[strings.ToLower(expectedOldVideo)] = newVideoName
							}
							postVideoName = newVideoName
							if isPathBased && strings.HasPrefix(newDirID, "/") {
								postFileID = joinCD2ChildPath(newDirID, newVideoName)
							}
							renamedStorageID[strings.ToLower(primaryEntry.Name)] = postFileID
							newPrimaryFileID = postFileID
							if oldVideoStem != "" && targetStem != "" && oldVideoStem != targetStem {
								stemPairs = append(stemPairs, rewashStemPair{oldStem: oldVideoStem, newStem: targetStem})
							}
							currentLabel := newBase + " / " + newVideoName
							updateProgress(currentLabel, fmt.Sprintf("正在重洗 (%d/%d 文件): %s", doneFiles, totalFiles, currentLabel))
						}
					} else {
						if newPrimaryFileID == "" {
							newPrimaryFileID = primaryEntry.ID
						}
						if dirChanged && oldVideoStem != "" && targetStem != "" && oldVideoStem != targetStem {
							stemPairs = append(stemPairs, rewashStemPair{oldStem: oldVideoStem, newStem: targetStem})
						}
					}

					newVideos = append(newVideos, strm.SyncVideoInput{
						CloudFilePath: joinBackendChildPath(newDir, postVideoName),
						FileID:        firstNonEmpty(newPrimaryFileID, postFileID),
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

					// Rename matching-stem sidecars inside cloud folder if present.
					if oldVideoStem != "" && targetStem != "" && oldVideoStem != targetStem {
						for _, ent := range rootEntries {
							if ent.IsDir || ent.ID == primaryEntry.ID || isDirLevelSidecarFile(ent.Name) {
								continue
							}
							if newSubName, ok := replaceMatchingSidecarStem(ent.Name, oldVideoStem, targetStem); ok && newSubName != ent.Name {
								if sErr := client.Rename(ctx, ent.ID, newSubName, pacer); sErr == nil {
									renamedByRel[strings.ToLower(ent.Name)] = newSubName
									renamedByBase[strings.ToLower(ent.Name)] = newSubName
									if isPathBased && strings.HasPrefix(newDirID, "/") {
										renamedStorageID[strings.ToLower(ent.Name)] = joinCD2ChildPath(newDirID, newSubName)
									} else {
										renamedStorageID[strings.ToLower(ent.Name)] = ent.ID
									}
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
				} else if dirChanged && oldVideoStem != "" && oldVideoStem != newBase {
					stemPairs = append(stemPairs, rewashStemPair{oldStem: oldVideoStem, newStem: newBase})
				}

				if dirChanged || innerRenamedCount > 0 {
					addEmbyRefreshPath(newDir)
					subSyncs = append(subSyncs, rewashSubDirSync{
						relSubDir:     "",
						dirTitle:      newBase,
						stemPairs:     stemPairs,
						oldVideoNames: oldVideoNames,
						newVideos:     newVideos,
						subRenames:    subRenames,
					})
				}
			} else {
				// Multi-video / nested collection: pre-plan all subdirs so totalFiles grows monotonically before renaming.
				plannedByNode := make([][]rewashPlannedVideoRename, len(treeNodes))
				dirVideosByNode := make([][]storage.Entry, len(treeNodes))
				actualForItem := 0
				if dirChanged {
					actualForItem++
				}
				for ni, node := range treeNodes {
					var dirVideoEntries []storage.Entry
					for _, ent := range node.entries {
						if !ent.IsDir && cleaner.IsVideo(ent.Name) {
							dirVideoEntries = append(dirVideoEntries, ent)
						}
					}
					dirVideosByNode[ni] = dirVideoEntries
					if len(dirVideoEntries) == 0 {
						continue
					}
					planned := planRewashDirVideoRenames(node.entries, node.dirTitle, maxLen, cfg, aliases)
					plannedByNode[ni] = planned
					actualForItem += len(planned)
				}
				if actualForItem > estByItem[dirIdx] {
					totalFiles += actualForItem - estByItem[dirIdx]
				}
				updateProgress(newBase, fmt.Sprintf("正在重洗目录 (%d/%d): %s（待改名 %d 个文件）", dirIdx+1, totalDirs, newBase, actualForItem))

				// Recursively rewash each directory's non-serial videos & sidecars.
				var stopErr error
				for ni, node := range treeNodes {
					if ctx.Err() != nil {
						stopErr = ctx.Err()
						break
					}
					dirVideoEntries := dirVideosByNode[ni]
					if len(dirVideoEntries) == 0 {
						continue
					}

					planned := plannedByNode[ni]
					subNewCloudDir := newDir
					if node.relSubDir != "" {
						subNewCloudDir = joinDisplayPath(newDir, node.relSubDir)
					}

					// Track successfully renamed videos in this directory (keyed by original entry ID).
					type doneVideo struct {
						planned    rewashPlannedVideoRename
						postFileID string
					}
					doneByID := make(map[string]doneVideo, len(planned))
					var doneList []doneVideo

					recordVideoDone := func(p rewashPlannedVideoRename) doneVideo {
						postID := p.entry.ID
						if isPathBased && strings.HasPrefix(node.dirID, "/") {
							postID = joinCD2ChildPath(node.dirID, p.targetName)
						}
						dv := doneVideo{planned: p, postFileID: postID}
						doneByID[p.entry.ID] = dv
						doneList = append(doneList, dv)
						innerRenamedCount++
						totalRenamedFiles++

						oldRelPath := formatRewashKeptRel(node.relSubDir, p.entry.Name)
						newRelPath := formatRewashKeptRel(node.relSubDir, p.targetName)
						renamedByRel[strings.ToLower(oldRelPath)] = newRelPath
						if node.relSubDir == "" {
							renamedByBase[strings.ToLower(p.entry.Name)] = p.targetName
						}
						renamedStorageID[strings.ToLower(oldRelPath)] = postID
						if newPrimaryFileID != "" && newPrimaryFileID == p.entry.ID {
							newPrimaryFileID = postID
						}
						return dv
					}

					// Immediately reflect renamed cloud videos to local .strm / -poster.jpg / .nfo / <title>
					// so progress is visible on disk right away and survives mid-folder cancellation or crashes.
					syncBatchLocal := func(batch []doneVideo) {
						if len(batch) == 0 {
							return
						}
						stemPairs := make([]rewashStemPair, 0, len(batch))
						oldVideoNames := make([]string, 0, len(batch))
						newVideos := make([]strm.SyncVideoInput, 0, len(batch))
						for _, dv := range batch {
							oldVideoNames = append(oldVideoNames, dv.planned.entry.Name)
							if dv.planned.oldStem != "" && dv.planned.newStem != "" && dv.planned.oldStem != dv.planned.newStem {
								stemPairs = append(stemPairs, rewashStemPair{
									oldStem: dv.planned.oldStem,
									newStem: dv.planned.newStem,
								})
							}
							newVideos = append(newVideos, strm.SyncVideoInput{
								CloudFilePath: joinBackendChildPath(subNewCloudDir, dv.planned.targetName),
								FileID:        dv.postFileID,
								PickCode:      dv.planned.entry.PickCode,
								FileName:      dv.planned.targetName,
								Size:          dv.planned.entry.Size,
								Mtime:         dv.planned.entry.Mtime,
							})
						}
						sCtx, sCancel := detachedOpCtx()
						defer sCancel()
						e.syncRewashSubDir(sCtx, cfg, client, hist.MediaType, oldDir, oldRel, newDir, newRel, dirChanged, localDirMoved, rewashSubDirSync{
							relSubDir:     node.relSubDir,
							dirTitle:      node.dirTitle,
							stemPairs:     stemPairs,
							oldVideoNames: oldVideoNames,
							newVideos:     newVideos,
						})
						addEmbyRefreshPath(subNewCloudDir)
					}

					fileLabel := func(name string) string {
						return newBase + " / " + formatRewashKeptRel(node.relSubDir, name)
					}

					useBatch := supportsBatchRename && brc != nil && len(planned) >= 2 && !hasInDirRenameCollision(planned)
					if useBatch {
						for start := 0; start < len(planned); start += rewashBatchRenameChunk {
							if ctx.Err() != nil {
								stopErr = ctx.Err()
								break
							}
							end := start + rewashBatchRenameChunk
							if end > len(planned) {
								end = len(planned)
							}
							chunk := planned[start:end]
							renameMap := make(map[string]string, len(chunk))
							for _, p := range chunk {
								renameMap[p.entry.ID] = p.targetName
							}
							if bErr := brc.BatchRename(ctx, renameMap, pacer); bErr != nil {
								if isStopRunError(bErr) || ctx.Err() != nil {
									stopErr = bErr
									if ctx.Err() != nil {
										stopErr = ctx.Err()
									}
									break
								}
								e.logf("WARN", "rewash", 0, "批量重命名目录内视频失败，回退逐个执行 (#%d %s): %v", hist.ID, node.relSubDir, bErr)
								for _, p := range chunk {
									if ctx.Err() != nil {
										stopErr = ctx.Err()
										break
									}
									if rErr := client.Rename(ctx, p.entry.ID, p.targetName, pacer); rErr != nil {
										if isStopRunError(rErr) || ctx.Err() != nil {
											stopErr = rErr
											if ctx.Err() != nil {
												stopErr = ctx.Err()
											}
											break
										}
										e.logf("WARN", "rewash", 0, "重命名视频失败 (#%d %s -> %s): %v", hist.ID, p.entry.Name, p.targetName, rErr)
										doneFiles++
										curLabel := fileLabel(p.entry.Name)
										updateProgress(curLabel, fmt.Sprintf("正在重洗 (%d/%d 文件): %s", doneFiles, totalFiles, curLabel))
										continue
									}
									dv := recordVideoDone(p)
									syncBatchLocal([]doneVideo{dv})
									doneFiles++
									curLabel := fileLabel(p.targetName)
									updateProgress(curLabel, fmt.Sprintf("正在重洗 (%d/%d 文件): %s", doneFiles, totalFiles, curLabel))
								}
								if stopErr != nil {
									break
								}
								continue
							}
							chunkDone := make([]doneVideo, 0, len(chunk))
							for _, p := range chunk {
								chunkDone = append(chunkDone, recordVideoDone(p))
							}
							syncBatchLocal(chunkDone)
							doneFiles += len(chunk)
							curLabel := fileLabel(chunk[len(chunk)-1].targetName)
							updateProgress(curLabel, fmt.Sprintf("正在重洗 (%d/%d 文件): %s", doneFiles, totalFiles, curLabel))
						}
					} else {
						for _, p := range planned {
							if ctx.Err() != nil {
								stopErr = ctx.Err()
								break
							}
							if rErr := client.Rename(ctx, p.entry.ID, p.targetName, pacer); rErr != nil {
								if isStopRunError(rErr) || ctx.Err() != nil {
									stopErr = rErr
									if ctx.Err() != nil {
										stopErr = ctx.Err()
									}
									break
								}
								e.logf("WARN", "rewash", 0, "重命名视频失败 (#%d %s -> %s): %v", hist.ID, p.entry.Name, p.targetName, rErr)
								doneFiles++
								curLabel := fileLabel(p.entry.Name)
								updateProgress(curLabel, fmt.Sprintf("正在重洗 (%d/%d 文件): %s", doneFiles, totalFiles, curLabel))
								continue
							}
							dv := recordVideoDone(p)
							syncBatchLocal([]doneVideo{dv})
							doneFiles++
							curLabel := fileLabel(p.targetName)
							updateProgress(curLabel, fmt.Sprintf("正在重洗 (%d/%d 文件): %s", doneFiles, totalFiles, curLabel))
						}
					}

					// Rename matching-stem cloud sidecars (subtitles, NFO, posters) for every video renamed in this dir.
					var subRenames []strm.SubtitleRenamePair
					if len(doneList) > 0 && stopErr == nil {
						type sidecarRename struct {
							entry   storage.Entry
							newName string
						}
						var sidecars []sidecarRename
						sidecarSeen := make(map[string]struct{})
						for _, dv := range doneList {
							if dv.planned.oldStem == "" || dv.planned.newStem == "" || dv.planned.oldStem == dv.planned.newStem {
								continue
							}
							for _, ent := range node.entries {
								if ent.IsDir || cleaner.IsVideo(ent.Name) || isDirLevelSidecarFile(ent.Name) {
									continue
								}
								if _, used := sidecarSeen[ent.ID]; used {
									continue
								}
								if newSubName, ok := replaceMatchingSidecarStem(ent.Name, dv.planned.oldStem, dv.planned.newStem); ok && newSubName != ent.Name {
									sidecarSeen[ent.ID] = struct{}{}
									sidecars = append(sidecars, sidecarRename{entry: ent, newName: newSubName})
								}
							}
						}

						recordSidecarDone := func(sc sidecarRename) {
							oldRelPath := formatRewashKeptRel(node.relSubDir, sc.entry.Name)
							newRelPath := formatRewashKeptRel(node.relSubDir, sc.newName)
							renamedByRel[strings.ToLower(oldRelPath)] = newRelPath
							if node.relSubDir == "" {
								renamedByBase[strings.ToLower(sc.entry.Name)] = sc.newName
							}
							postID := sc.entry.ID
							if isPathBased && strings.HasPrefix(node.dirID, "/") {
								postID = joinCD2ChildPath(node.dirID, sc.newName)
							}
							renamedStorageID[strings.ToLower(oldRelPath)] = postID
							if strm.IsSubtitle(sc.newName) {
								subRenames = append(subRenames, strm.SubtitleRenamePair{
									OldName: sc.entry.Name,
									NewName: sc.newName,
								})
							}
						}

						if supportsBatchRename && brc != nil && len(sidecars) >= 2 {
							for start := 0; start < len(sidecars); start += rewashBatchRenameChunk {
								if ctx.Err() != nil {
									stopErr = ctx.Err()
									break
								}
								end := start + rewashBatchRenameChunk
								if end > len(sidecars) {
									end = len(sidecars)
								}
								chunk := sidecars[start:end]
								sMap := make(map[string]string, len(chunk))
								for _, sc := range chunk {
									sMap[sc.entry.ID] = sc.newName
								}
								if bErr := brc.BatchRename(ctx, sMap, pacer); bErr != nil {
									if isStopRunError(bErr) || ctx.Err() != nil {
										stopErr = bErr
										if ctx.Err() != nil {
											stopErr = ctx.Err()
										}
										break
									}
									for _, sc := range chunk {
										if ctx.Err() != nil {
											stopErr = ctx.Err()
											break
										}
										if sErr := client.Rename(ctx, sc.entry.ID, sc.newName, pacer); sErr == nil {
											recordSidecarDone(sc)
										} else if isStopRunError(sErr) || ctx.Err() != nil {
											stopErr = sErr
											if ctx.Err() != nil {
												stopErr = ctx.Err()
											}
											break
										}
									}
									if stopErr != nil {
										break
									}
									continue
								}
								for _, sc := range chunk {
									recordSidecarDone(sc)
								}
							}
						} else {
							for _, sc := range sidecars {
								if ctx.Err() != nil {
									stopErr = ctx.Err()
									break
								}
								if sErr := client.Rename(ctx, sc.entry.ID, sc.newName, pacer); sErr != nil {
									if isStopRunError(sErr) || ctx.Err() != nil {
										stopErr = sErr
										if ctx.Err() != nil {
											stopErr = ctx.Err()
										}
										break
									}
									continue
								}
								recordSidecarDone(sc)
							}
						}
					}

					// Sync any cloud-renamed subtitles and, when top-level dir changed, rewrite .strm URLs
					// for unchanged sibling videos in this directory so they point to newDir.
					var unchangedNewVideos []strm.SyncVideoInput
					if dirChanged {
						for _, ve := range dirVideoEntries {
							if _, alreadySynced := doneByID[ve.ID]; alreadySynced {
								continue
							}
							unchangedNewVideos = append(unchangedNewVideos, strm.SyncVideoInput{
								CloudFilePath: joinBackendChildPath(subNewCloudDir, ve.Name),
								FileID:        ve.ID,
								PickCode:      ve.PickCode,
								FileName:      ve.Name,
								Size:          ve.Size,
								Mtime:         ve.Mtime,
							})
						}
					}
					if len(subRenames) > 0 || len(unchangedNewVideos) > 0 {
						sCtx, sCancel := detachedOpCtx()
						e.syncRewashSubDir(sCtx, cfg, client, hist.MediaType, oldDir, oldRel, newDir, newRel, dirChanged, localDirMoved, rewashSubDirSync{
							relSubDir:  node.relSubDir,
							dirTitle:   node.dirTitle,
							newVideos:  unchangedNewVideos,
							subRenames: subRenames,
						})
						sCancel()
						addEmbyRefreshPath(subNewCloudDir)
					}

					if len(doneList) > 0 {
						// Persist DB progress per subdirectory so history & media_files stay aligned even on crash.
						_ = persistItemState(false)
					}

					if stopErr != nil {
						break
					}
				}

				if stopErr != nil {
					if !errors.Is(stopErr, context.Canceled) {
						res.OK = false
						res.Errors = append(res.Errors, fmt.Sprintf("#%d 批量重洗触发风控/中止，已保存当前进度: %v", hist.ID, stopErr))
					}
					if isStopRunError(stopErr) {
						e.recordRiskBackoffOutcome(ctx, cfg, true)
					}
					if dirChanged || innerRenamedCount > 0 {
						_ = persistItemState(false)
					}
					return stopErr
				}
			}

			if !dirChanged && innerRenamedCount == 0 {
				res.Skipped++
				dirDoneCount++
				updateProgress(newBase, fmt.Sprintf("目录无需变更 (%d/%d): %s", dirIdx+1, totalDirs, newBase))
				continue
			}

			if updErr := persistItemState(!isMultiCollection); updErr != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("#%d 更新数据库失败: %v", hist.ID, updErr))
				res.OK = false
				dirDoneCount++
				updateProgress(newBase, fmt.Sprintf("保存记录失败 (%d/%d): %s", dirIdx+1, totalDirs, newBase))
				continue
			}
			res.Renamed++
			dirDoneCount++
			updateProgress(newBase, fmt.Sprintf("已完成目录 (%d/%d): %s", dirDoneCount, totalDirs, newBase))
		}
		return nil
	})
	return res, totalRenamedFiles, lockErr
}

func (e *Engine) syncRewashMediaIndex(
	ctx context.Context,
	hist db.HistoryItem,
	scope string,
	newBase, newDir, newDirID, newPrimaryFileID string,
	dirChanged, isPathBased bool,
	renamedByRel map[string]string,
	renamedStorageID map[string]string,
) {
	if e.db == nil || hist.ID <= 0 {
		return
	}
	mediaID, err := e.db.MediaItemIDForHistory(ctx, hist.ID, scope)
	if err != nil || mediaID <= 0 {
		items, fErr := e.db.FindMediaItemsByTargetDir(ctx, hist.TargetDir)
		if fErr == nil {
			for _, candidate := range items {
				if candidate.HistoryID == hist.ID {
					mediaID = candidate.ID
					break
				}
			}
		}
	}
	if mediaID <= 0 {
		return
	}
	mi, err := e.db.GetMediaItem(ctx, mediaID)
	if err != nil || mi == nil {
		return
	}
	if dirChanged {
		mi.Title = newBase
		mi.TranslatedTitle = newBase
		mi.TargetDir = newDir
		mi.TargetDirID = newDirID
		if newKey := db.CanonicalMediaItemKeyForScope(mi.StorageScope, newDir, ""); newKey != "" && newKey != mi.ItemKey {
			if adoptErr := e.db.AdoptMediaItemKey(ctx, mi.ID, newKey); adoptErr == nil {
				mi.ItemKey = newKey
			}
		}
	}
	if newPrimaryFileID != "" {
		mi.PrimaryFileID = newPrimaryFileID
	}
	if err := e.db.UpsertMediaItem(ctx, mi); err != nil {
		e.logf("WARN", "rewash", 0, "同步媒体库条目 #%d 失败: %v", mi.ID, err)
	}

	files, err := e.db.ListMediaFiles(ctx, mediaID)
	if err != nil || len(files) == 0 {
		return
	}
	oldNormDir := normalizeDisplaySlash(hist.TargetDir)
	newNormDir := normalizeDisplaySlash(newDir)
	changed := false
	for i := range files {
		mf := &files[i]
		relSub, baseName := splitRewashKeptRel(mf.FileName)
		normRel := formatRewashKeptRel(relSub, baseName)
		// Also derive rel path from FilePath if FileName was stored as a bare basename inside a subdir.
		if relSub == "" && oldNormDir != "" {
			fpNorm := normalizeDisplaySlash(mf.FilePath)
			if strings.HasPrefix(strings.ToLower(fpNorm), strings.ToLower(oldNormDir)+"/") {
				relFromPath := strings.TrimLeft(fpNorm[len(oldNormDir):], "/")
				if relFromPath != "" {
					normRel = relFromPath
				}
			}
		}
		if mapped, ok := renamedByRel[strings.ToLower(normRel)]; ok {
			mf.FileName = mapped
			mf.FilePath = joinDisplayPath(newNormDir, mapped)
			mf.FileKey = ""
			if sid, ok := renamedStorageID[strings.ToLower(normRel)]; ok && sid != "" {
				mf.StorageFileID = sid
			} else if isPathBased && strings.HasPrefix(newDirID, "/") {
				mf.StorageFileID = joinCD2ChildPath(newDirID, mapped)
			}
			changed = true
			continue
		}
		if dirChanged && oldNormDir != "" && newNormDir != "" {
			fpNorm := normalizeDisplaySlash(mf.FilePath)
			if strings.HasPrefix(strings.ToLower(fpNorm), strings.ToLower(oldNormDir)+"/") {
				mf.FilePath = newNormDir + fpNorm[len(oldNormDir):]
				changed = true
			}
			if isPathBased && strings.HasPrefix(hist.TargetDirID, "/") && strings.HasPrefix(mf.StorageFileID, hist.TargetDirID+"/") {
				mf.StorageFileID = newDirID + strings.TrimPrefix(mf.StorageFileID, hist.TargetDirID)
				changed = true
			}
		}
	}
	if changed {
		if err := e.db.ReplaceMediaFilesForItem(ctx, mediaID, files); err != nil {
			e.logf("WARN", "rewash", 0, "同步媒体库文件列表 #%d 失败: %v", mediaID, err)
		}
	}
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

func normalizeDeadlinksScope(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "unchecked":
		return "unchecked"
	case "all":
		return "all"
	default:
		return "batch"
	}
}

// ScanDeadLinks checks a batch of ingested records against cloud storage via cursor order, stopping cleanly on risk limits.
func (e *Engine) ScanDeadLinks(ctx context.Context, limit int) (*DeadlinksScanResult, error) {
	return e.ScanDeadLinksWithScope(ctx, limit, "batch")
}

// ScanDeadLinksWithScope checks ingested records against cloud storage for the requested scope ("batch", "unchecked", or "all").
func (e *Engine) ScanDeadLinksWithScope(ctx context.Context, limit int, scope string) (*DeadlinksScanResult, error) {
	res, err := e.scanDeadLinksInternal(ctx, limit, scope)
	if err != nil {
		return nil, err
	}
	return res, nil
}

// StartDeadlinksScanAsync validates and launches deadlink inspection asynchronously in the background.
func (e *Engine) StartDeadlinksScanAsync(limit int) (*BgTaskSnapshot, error) {
	return e.StartDeadlinksScanAsyncWithScope(limit, "batch")
}

// StartDeadlinksScanAsyncWithScope validates and launches deadlink inspection asynchronously for the given scope.
func (e *Engine) StartDeadlinksScanAsyncWithScope(limit int, scope string) (*BgTaskSnapshot, error) {
	if e == nil || e.db == nil {
		return nil, errors.New("database is nil")
	}
	if e.IsEngineBusy() {
		return nil, e.busyError(ErrMaintenanceBusy)
	}
	normScope := normalizeDeadlinksScope(scope)
	if normScope == "batch" && limit <= 0 {
		limit = 50
	}

	taskCtx, cancel := context.WithCancel(e.effectiveCtx())
	snap, ok := e.bgTasks.Begin(BgKindDeadlinks, "失效文件巡检", 0, 0, true, cancel, map[string]any{
		"limit": limit,
		"scope": normScope,
	})
	if !ok {
		cancel()
		return nil, ErrMaintenanceBusy
	}

	e.RunBgTracked(func(_ context.Context) {
		defer cancel()
		res, err := e.scanDeadLinksInternal(taskCtx, limit, normScope)
		status := BgTaskDone
		var errs []string
		checked, missing := 0, 0
		stoppedEarly := false
		msg := ""
		if res != nil {
			checked = res.Checked
			missing = res.Missing
			stoppedEarly = res.StoppedEarly
			msg = res.Message
		}
		switch {
		case taskCtx.Err() != nil || errors.Is(err, context.Canceled):
			status = BgTaskCancelled
			msg = fmt.Sprintf("巡检已停止：已检查 %d 条，发现失效 %d 条", checked, missing)
		case err != nil:
			status = BgTaskFailed
			errs = append(errs, err.Error())
			msg = fmt.Sprintf("巡检失败：%v", err)
		default:
			if msg == "" {
				msg = fmt.Sprintf("巡检完成，共检查 %d 条，发现缺失 %d 条", checked, missing)
			}
		}
		e.bgTasks.Finish(BgKindDeadlinks, status, msg, errs, func(s *BgTaskSnapshot) {
			if status == BgTaskDone {
				if s.Total < checked {
					s.Total = checked
				} else if checked == 0 {
					s.Total = 0
				}
			}
			s.Done = checked
			s.Succeeded = checked
			s.Failed = missing
			s.Current = ""
			if s.Meta == nil {
				s.Meta = make(map[string]any)
			}
			s.Meta["checked"] = checked
			s.Meta["missing"] = missing
			s.Meta["stopped_early"] = stoppedEarly
			s.Meta["scope"] = normScope
		})
	})

	return &snap, nil
}

func (e *Engine) scanDeadLinksInternal(ctx context.Context, limit int, scope string) (*DeadlinksScanResult, error) {
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	normScope := normalizeDeadlinksScope(scope)
	if normScope == "batch" && limit <= 0 {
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
		targets, err := e.db.ListHistoryForLinkCheckByScope(ctx, normScope, limit)
		if err != nil {
			return err
		}
		if len(targets) == 0 {
			if normScope == "unchecked" {
				res.Message = "全部入库记录均已巡检过，暂无未检查条目"
			} else {
				res.Message = "暂无需要巡检的入库记录"
			}
			return nil
		}

		e.bgTasks.Update(BgKindDeadlinks, func(s *BgTaskSnapshot) {
			s.Total = len(targets)
			s.Done = 0
			s.Message = fmt.Sprintf("准备巡检 %d 条入库记录…", len(targets))
		})
		e.updateStepProgress("scanning", fmt.Sprintf("准备巡检 %d 条入库记录…", len(targets)), 0, len(targets))

		client, err := e.storageFactory(cfg)
		if err != nil {
			return err
		}
		defer closeIfCloser(client)

		pacer := e.newPacerWithBackoff(ctx, cfg, false, nil)
		isPathBased := isPathBasedBackend(client.BackendName())

		for idx, item := range targets {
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

			currentLabel := firstNonEmpty(strings.TrimSpace(item.JavTitle), strings.TrimSpace(item.OriginalName), pathBaseDisplay(item.TargetDir))
			progressMsg := fmt.Sprintf("已检查 %d / %d 条，发现失效 %d 条", res.Checked, len(targets), res.Missing)
			e.bgTasks.Update(BgKindDeadlinks, func(s *BgTaskSnapshot) {
				s.Total = len(targets)
				s.Done = idx + 1
				s.Succeeded = res.Checked
				s.Failed = res.Missing
				s.Current = currentLabel
				s.Message = progressMsg
			})
			e.updateStepProgress("scanning", progressMsg, idx+1, len(targets))
		}
		if !res.StoppedEarly {
			res.Message = fmt.Sprintf("巡检完成，共检查 %d 条，发现缺失 %d 条", res.Checked, res.Missing)
		}
		return nil
	})
	return res, lockErr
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

// StartRollbackRunAsync validates and launches a non-cancellable run rollback asynchronously in the background.
func (e *Engine) StartRollbackRunAsync(runID int64) (*BgTaskSnapshot, error) {
	if e == nil || e.db == nil {
		return nil, errors.New("database is nil")
	}
	if runID <= 0 {
		return nil, errors.New("invalid run_id")
	}
	if e.IsEngineBusy() {
		return nil, e.busyError(ErrMaintenanceBusy)
	}

	snap, ok := e.bgTasks.Begin(BgKindRollback, fmt.Sprintf("撤销批次 #%d", runID), 0, 0, false, nil, map[string]any{
		"run_id": runID,
	})
	if !ok {
		return nil, ErrMaintenanceBusy
	}

	e.RunBgTracked(func(bgCtx context.Context) {
		res, err := e.RollbackRun(bgCtx, runID)
		status := BgTaskDone
		var errs []string
		reverted, skipped, failed := 0, 0, 0
		note := rollbackSafetyNote
		if res != nil {
			reverted = res.Reverted
			skipped = res.Skipped
			failed = res.Failed
			note = res.Note
			errs = append(errs, res.Errors...)
		}
		if err != nil {
			status = BgTaskFailed
			errs = append(errs, err.Error())
		} else if res != nil && !res.OK && reverted == 0 && failed > 0 {
			status = BgTaskFailed
		}
		msg := ""
		switch {
		case err != nil:
			msg = fmt.Sprintf("撤销批次 #%d 失败：%v", runID, err)
		case failed > 0:
			msg = fmt.Sprintf("批次 #%d 回滚完成：已撤销 %d 项，失败 %d 项，跳过 %d 项", runID, reverted, failed, skipped)
		case skipped > 0:
			msg = fmt.Sprintf("批次 #%d 回滚完成：已撤销 %d 项，跳过 %d 项", runID, reverted, skipped)
		default:
			msg = fmt.Sprintf("批次 #%d 回滚完成：已撤销 %d 项", runID, reverted)
		}
		e.bgTasks.Finish(BgKindRollback, status, msg, errs, func(s *BgTaskSnapshot) {
			if s.Total == 0 {
				s.Total = reverted + failed + skipped
			}
			if status == BgTaskDone && s.Done < s.Total {
				s.Done = s.Total
			}
			s.Succeeded = reverted
			s.Failed = failed
			s.Skipped = skipped
			s.Current = ""
			if s.Meta == nil {
				s.Meta = make(map[string]any)
			}
			s.Meta["run_id"] = runID
			s.Meta["reverted"] = reverted
			s.Meta["skipped"] = skipped
			s.Meta["failed"] = failed
			s.Meta["note"] = note
		})
	})

	return &snap, nil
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
		totalActions := len(actions)
		e.bgTasks.Update(BgKindRollback, func(s *BgTaskSnapshot) {
			s.Total = totalActions
			s.Done = 0
			s.Message = fmt.Sprintf("准备撤销 %d 项操作…", totalActions)
		})
		e.updateStepProgress("rollback", fmt.Sprintf("准备撤销 %d 项操作…", totalActions), 0, totalActions)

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

		reportActionProgress := func(done int, act db.RunAction) {
			curLabel := firstNonEmpty(strings.TrimSpace(act.OldName), strings.TrimSpace(act.NewName), strings.TrimSpace(act.DstID), act.ActionType)
			msg := fmt.Sprintf("正在回滚 (%d/%d): %s", done, totalActions, curLabel)
			e.bgTasks.Update(BgKindRollback, func(s *BgTaskSnapshot) {
				s.Total = totalActions
				s.Done = done
				s.Succeeded = res.Reverted
				s.Failed = res.Failed
				s.Skipped = res.Skipped
				s.Current = curLabel
				s.Message = msg
			})
			e.updateStepProgress("rollback", msg, done, totalActions)
		}

		for i, idx := len(actions)-1, 0; i >= 0; i, idx = i-1, idx+1 {
			act := actions[i]
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if strings.EqualFold(act.Status, "reverted") || strings.EqualFold(act.Status, "skipped") {
				reportActionProgress(idx+1, act)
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
					reportActionProgress(idx+1, act)
					continue
				}
				if isRollbackDirKeptError(opErr) {
					res.OK = false
					res.Errors = append(res.Errors, fmt.Sprintf("action #%d (%s): %v", act.ID, act.ActionType, opErr))
					reportActionProgress(idx+1, act)
					continue
				}
				res.OK = false
				res.Failed++
				if act.HistoryID > 0 {
					historyHasFailure[act.HistoryID] = true
				}
				res.Errors = append(res.Errors, fmt.Sprintf("action #%d (%s): %v", act.ID, act.ActionType, opErr))
				reportActionProgress(idx+1, act)
				if isStopRunError(opErr) {
					e.recordRiskBackoffOutcome(ctx, cfg, true)
					return opErr
				}
				continue
			}

			res.Reverted++
			_ = e.db.UpdateRunActionStatus(ctx, act.ID, "reverted")
			reportActionProgress(idx+1, act)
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
	renameLocalDirSidecarsAndUpdateNFO(destDir, oldStem, newBase, newBase, true, nil)
}

func renameLocalDirSidecarsAndUpdateNFO(
	destDir, oldStem, newStem, dirTitle string,
	renameStrm bool,
	deferredSubtitles map[string]struct{},
) {
	if strings.TrimSpace(destDir) == "" || oldStem == "" || newStem == "" {
		return
	}
	entries, err := os.ReadDir(destDir)
	if err != nil {
		return
	}
	nfoTarget := ""
	for _, entry := range entries {
		if entry.IsDir() || isDirLevelSidecarFile(entry.Name()) {
			continue
		}
		lowerName := strings.ToLower(entry.Name())
		if !renameStrm && strings.HasSuffix(lowerName, ".strm") {
			continue
		}
		if deferredSubtitles != nil {
			if _, deferSub := deferredSubtitles[lowerName]; deferSub {
				continue
			}
		}
		newName, ok := replaceMatchingSidecarStem(entry.Name(), oldStem, newStem)
		if !ok || newName == entry.Name() {
			continue
		}
		oldPath := filepath.Join(destDir, entry.Name())
		newPath := filepath.Join(destDir, newName)
		if err := os.Rename(oldPath, newPath); err == nil {
			if strings.HasSuffix(strings.ToLower(newName), ".nfo") {
				nfoTarget = newPath
			}
		}
	}
	if nfoTarget == "" {
		cand := filepath.Join(destDir, newStem+".nfo")
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			nfoTarget = cand
		}
	}
	if nfoTarget != "" {
		cleanNFOTitle := formatMultiVideoNFOTitle(dirTitle, newStem)
		updateLocalNFOTitle(nfoTarget, cleanNFOTitle, oldStem, newStem)
	}
}

func escapeXMLText(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func updateLocalNFOTitle(nfoPath, cleanTitle, oldStem, newStem string) {
	if strings.TrimSpace(nfoPath) == "" || strings.TrimSpace(cleanTitle) == "" {
		return
	}
	raw, err := os.ReadFile(nfoPath)
	if err != nil || len(raw) == 0 {
		return
	}
	content := string(raw)
	lower := strings.ToLower(content)
	if !strings.Contains(lower, "<movie") {
		return
	}
	if strings.Contains(strings.ReplaceAll(lower, " ", ""), "<lockdata>true</lockdata>") {
		return
	}
	openIdx := strings.Index(lower, "<title>")
	if openIdx < 0 {
		return
	}
	valStart := openIdx + len("<title>")
	closeRel := strings.Index(lower[valStart:], "</title>")
	if closeRel < 0 {
		return
	}
	valEnd := valStart + closeRel
	escapedTitle := escapeXMLText(strings.TrimSpace(cleanTitle))
	updated := content[:valStart] + escapedTitle + content[valEnd:]

	if oldStem != "" && newStem != "" && oldStem != newStem {
		oldThumb := "<thumb>" + escapeXMLText(oldStem+"-poster.jpg") + "</thumb>"
		newThumb := "<thumb>" + escapeXMLText(newStem+"-poster.jpg") + "</thumb>"
		if strings.Contains(updated, oldThumb) {
			updated = strings.Replace(updated, oldThumb, newThumb, 1)
		}
	}
	if updated == content {
		return
	}
	_ = os.WriteFile(nfoPath, []byte(updated), 0o644)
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
