package replacement

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

var nowFunc = time.Now

// ErrNoContentIdentity is returned by Execute (before any move) when Plan.RequireContentIdentity is set and a file
// cannot be verified by a full-content SHA-256 hash.
var ErrNoContentIdentity = errors.New("文件无法通过内容哈希确认身份，拒绝自动洗版")

// MoveEntry records one completed storage move for recovery, rollback and restore.
type MoveEntry struct {
	Kind        string `json:"kind"`                  // video | asset
	Action      string `json:"action"`                // recycle | install | restore_aside | restore
	Name        string `json:"name"`                  // file name
	OrigPath    string `json:"orig_path"`             // path before move
	OrigDir     string `json:"orig_dir"`              // parent directory before move
	OrigFileID  string `json:"orig_file_id"`          // file ID before move
	DestPath    string `json:"dest_path"`             // path after move
	DestDir     string `json:"dest_dir"`              // destination directory path
	DestDirID   string `json:"dest_dir_id,omitempty"` // destination directory ID
	MovedID     string `json:"moved_id"`              // file ID after move
	Size        int64  `json:"size,omitempty"`
	Mtime       int64  `json:"mtime,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// Manifest is serialized as JSON into db.ReplacementRecord.Reason for full recovery.
type Manifest struct {
	StorageScope string      `json:"storage_scope"`
	MediaItemID  int64       `json:"media_item_id"`
	LibraryRoot  string      `json:"library_root,omitempty"`
	RecycleRoot  string      `json:"recycle_root"`
	Version      int         `json:"version"`
	Number       string      `json:"number"`
	Summary      string      `json:"summary"`
	RecycleDir   string      `json:"recycle_dir"`
	TargetDir    string      `json:"target_dir"`
	Reasons      []string    `json:"reasons,omitempty"`
	Warnings     []string    `json:"warnings,omitempty"`
	Moves        []MoveEntry `json:"moves"`
	KeptAssets   []string    `json:"kept_assets,omitempty"`
	// PreviousMedia snapshots media_items/media_files before the replacement so Restore can revert the index.
	PreviousMedia *MediaSnapshot `json:"previous_media,omitempty"`
}

// InstalledFile is one incoming file present in the library after Execute (moved in or already in place).
type InstalledFile struct {
	Kind        string `json:"kind"` // video | asset
	Name        string `json:"name"`
	Path        string `json:"path"`
	FileID      string `json:"file_id"`
	Size        int64  `json:"size"`
	Mtime       int64  `json:"mtime,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Part        int    `json:"part"`
}

// Result is returned by Service.Execute.
type Result struct {
	RecordID   int64                 `json:"record_id"`
	Decision   string                `json:"decision"`
	RecycleDir string                `json:"recycle_dir,omitempty"`
	Moves      []MoveEntry           `json:"moves,omitempty"`
	Record     *db.ReplacementRecord `json:"record,omitempty"`
	// InstalledFiles lists every incoming file now in the library (videos first, ordered by part: CD1, CD2...).
	InstalledFiles []InstalledFile `json:"installed_files,omitempty"`
	// KeptFiles are the base names of ALL installed video files (for history KeptFiles).
	KeptFiles []string `json:"kept_files,omitempty"`
	// MediaSynced reports that media_items/media_files were updated to the installed files.
	MediaSynced bool `json:"media_synced"`
	// MediaSyncError is set when the file moves succeeded but the media index could not be updated.
	MediaSyncError string `json:"media_sync_error,omitempty"`
}

// RestoreResult is returned by Service.Restore.
type RestoreResult struct {
	RecordID            int64       `json:"record_id"`
	RestoredMoves       []MoveEntry `json:"restored_moves"`
	MovedAsideToRecycle []MoveEntry `json:"moved_aside_to_recycle,omitempty"`
	Status              string      `json:"status"`
	// MediaSynced reports that media_items/media_files were reverted to the restored files.
	MediaSynced bool `json:"media_synced"`
	// MediaSyncError is set when the restore moves succeeded but the media index could not be updated.
	MediaSyncError string `json:"media_sync_error,omitempty"`
}

type mediaLeaseStore interface {
	AcquireMediaItemLease(itemID int64) func()
	AcquireMediaDirLease(scope, dir string) func()
}

func (s *Service) acquireMediaLeases(itemID int64, scope, targetDir string) func() {
	if s == nil || s.store == nil {
		return func() {}
	}
	ls, ok := s.store.(mediaLeaseStore)
	if !ok || ls == nil {
		return func() {}
	}
	var relItem, relDir func()
	if itemID > 0 {
		relItem = ls.AcquireMediaItemLease(itemID)
	}
	if strings.TrimSpace(targetDir) != "" {
		relDir = ls.AcquireMediaDirLease(scope, targetDir)
	}
	return func() {
		if relDir != nil {
			relDir()
		}
		if relItem != nil {
			relItem()
		}
	}
}

// Execute applies a replace Plan: moves old files and exclusive assets to RecycleDir/<ts>_<number>/...,
// moves incoming files and non-shared assets into place, and persists a full recovery manifest.
// On any mid-way failure (including DB persistence failure), all completed moves are rolled back.
func (s *Service) Execute(ctx context.Context, plan *Plan, mediaItemID int64) (*Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil || s.client == nil {
		return nil, errors.New("replacement storage client is nil")
	}
	if s.store == nil {
		return nil, errors.New("replacement store is nil")
	}
	if plan == nil {
		return nil, errors.New("replacement plan is nil")
	}
	if plan.Decision != DecisionReplace {
		return nil, fmt.Errorf("replacement plan decision is %q, expected %q", plan.Decision, DecisionReplace)
	}

	if err := s.verifyPlanBinding(ctx, plan, mediaItemID); err != nil {
		return nil, err
	}
	releaseLeases := s.acquireMediaLeases(mediaItemID, firstNonEmpty(plan.StorageScope, s.storageScope), firstNonEmpty(plan.TargetDir, plan.Existing.Dir))
	defer releaseLeases()

	// Re-check sharing in case an additional work was indexed after preview.
	steps := s.protectSharedAssets(ctx, slices.Clone(plan.Steps), plan.Existing, plan.Incoming, plan.Number, mediaItemID)
	var recycleSteps, installSteps, keepSteps []Step
	var keptAssets []string
	for _, st := range steps {
		switch st.Action {
		case ActionRecycle:
			recycleSteps = append(recycleSteps, st)
		case ActionInstall:
			installSteps = append(installSteps, st)
		case ActionKeep:
			keepSteps = append(keepSteps, st)
			if st.Kind == KindAsset {
				keptAssets = append(keptAssets, st.FromPath)
			}
		}
	}
	if len(recycleSteps) == 0 && len(installSteps) == 0 {
		return nil, errors.New("replacement plan has no file moves to execute")
	}

	verifiedRecycle, verifiedInstall, verifiedKeep, err := s.verifyExecuteSteps(ctx, plan, recycleSteps, installSteps, keepSteps)
	if err != nil {
		return nil, err
	}
	for idx, id := range verifiedKeep {
		keepSteps[idx].FileID = id.ID
		keepSteps[idx].Size = id.Size
		keepSteps[idx].Mtime = id.Mtime
		keepSteps[idx].Fingerprint = id.Fingerprint
	}
	if plan.RequireContentIdentity {
		for i, st := range recycleSteps {
			id := verifiedRecycle[i]
			if !storage.IsContentHash(st.Fingerprint) || !storage.IsContentHash(id.Fingerprint) || id.Fingerprint != st.Fingerprint {
				return nil, fmt.Errorf("%w: %s", ErrNoContentIdentity, st.FromPath)
			}
		}
		for i, st := range installSteps {
			if !storage.IsContentHash(verifiedInstall[i].Fingerprint) {
				return nil, fmt.Errorf("%w: %s", ErrNoContentIdentity, st.FromPath)
			}
		}
		for idx, id := range verifiedKeep {
			if !storage.IsContentHash(id.Fingerprint) {
				return nil, fmt.Errorf("%w: %s", ErrNoContentIdentity, keepSteps[idx].FromPath)
			}
		}
	}
	snapshot := s.snapshotMedia(ctx, mediaItemID)

	now := nowFunc().UTC()
	recycleRoot := plan.RecycleRoot
	runDir, runDirID, err := s.createRunRecycleDir(ctx, recycleRoot, firstNonEmpty(plan.Number, plan.Existing.Number, "work"), now)
	if err != nil {
		return nil, fmt.Errorf("创建回收目录失败: %w", err)
	}

	var performed []MoveEntry
	failWithRollback := func(stage string, cause error) (*Result, error) {
		rbErr := s.rollbackMoves(ctx, performed)
		if rbErr != nil {
			return nil, fmt.Errorf("%s: %w (回滚部分失败: %v)", stage, cause, rbErr)
		}
		return nil, fmt.Errorf("%s（已回滚 %d 项移动）: %w", stage, len(performed), cause)
	}

	usedRecycleNames := map[string]bool{}
	dupSeq := 0
	for i, st := range recycleSteps {
		destDir := runDir
		destDirID := runDirID
		nameKey := strings.ToLower(st.Name)
		if usedRecycleNames[nameKey] {
			dupSeq++
			destDir = joinStoragePath(runDir, fmt.Sprintf("dup_%d", dupSeq))
			var derr error
			destDirID, derr = ensureDirPath(ctx, s.client, destDir, s.Pacer)
			if derr != nil {
				return failWithRollback("创建去重回收子目录失败", derr)
			}
		}
		usedRecycleNames[nameKey] = true

		idInfo := verifiedRecycle[i]
		mv, merr := s.moveFileWithIdentity(ctx, st.Kind, ActionRecycle, st.FromPath, idInfo.ID, destDir, destDirID, idInfo)
		if merr != nil {
			return failWithRollback(fmt.Sprintf("回收旧文件失败 (%s)", st.Name), merr)
		}
		performed = append(performed, mv)
	}

	var libraryDirID string
	for i, st := range installSteps {
		targetDir := cleanPath(st.ToDir)
		if targetDir == "" {
			targetDir = plan.Existing.Dir
		}
		targetDirID, derr := ensureDirPath(ctx, s.client, targetDir, s.Pacer)
		if derr != nil {
			return failWithRollback(fmt.Sprintf("准备目标目录失败 (%s)", targetDir), derr)
		}
		if pathKey(targetDir) == pathKey(plan.Existing.Dir) {
			libraryDirID = targetDirID
		}
		idInfo := verifiedInstall[i]
		mv, merr := s.moveFileWithIdentity(ctx, st.Kind, ActionInstall, st.FromPath, idInfo.ID, targetDir, targetDirID, idInfo)
		if merr != nil {
			return failWithRollback(fmt.Sprintf("移入新文件失败 (%s)", st.Name), merr)
		}
		performed = append(performed, mv)
	}

	manifest := Manifest{
		Version:       2,
		StorageScope:  plan.StorageScope,
		MediaItemID:   mediaItemID,
		LibraryRoot:   plan.LibraryRoot,
		RecycleRoot:   recycleRoot,
		Number:        plan.Number,
		Summary:       strings.Join(plan.Reasons, "; "),
		RecycleDir:    runDir,
		TargetDir:     plan.Existing.Dir,
		Reasons:       plan.Reasons,
		Warnings:      plan.Warnings,
		Moves:         performed,
		KeptAssets:    keptAssets,
		PreviousMedia: snapshot,
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		return failWithRollback("序列化恢复清单失败", err)
	}

	installed := installedFiles(plan, performed, keepSteps)
	oldPath, oldFileID := primaryOldVideo(plan.Existing)
	newPath, newFileID := primaryNewVideo(plan.Incoming, performed)
	if len(installed) > 0 && installed[0].Kind == KindVideo {
		newPath, newFileID = installed[0].Path, installed[0].FileID
	}
	var expiresAt int64
	if s.cfg.RetentionDays > 0 {
		expiresAt = now.Add(time.Duration(s.cfg.RetentionDays) * 24 * time.Hour).Unix()
	}

	rec := &db.ReplacementRecord{
		MediaItemID: mediaItemID,
		Number:      plan.Number,
		OldPath:     oldPath,
		OldFileID:   oldFileID,
		OldSize:     plan.ExistingScore.Size,
		OldQuality:  plan.ExistingScore.Quality,
		NewPath:     newPath,
		NewFileID:   newFileID,
		NewSize:     plan.IncomingScore.Size,
		NewQuality:  plan.IncomingScore.Quality,
		RecyclePath: runDir,
		Reason:      string(manifestJSON),
		Status:      StatusReplaced,
		ExpiresAt:   expiresAt,
	}
	if err := s.store.InsertReplacementRecord(ctx, rec); err != nil {
		return failWithRollback("写入替换记录失败", err)
	}

	res := &Result{
		RecordID:       rec.ID,
		Decision:       plan.Decision,
		RecycleDir:     runDir,
		Moves:          performed,
		Record:         rec,
		InstalledFiles: installed,
	}
	for _, f := range installed {
		if f.Kind == KindVideo {
			res.KeptFiles = append(res.KeptFiles, f.Name)
		}
	}
	// Files and record are consistent at this point; an index sync failure is reported, not rolled back.
	synced, syncErr := s.syncMediaAfterExecute(ctx, mediaItemID, plan, snapshot, performed, installed, libraryDirID)
	res.MediaSynced = synced
	if syncErr != nil {
		res.MediaSyncError = syncErr.Error()
	}
	return res, nil
}

// Restore parses the recovery manifest of recordID, moves any occupying installed files aside to the
// recycle folder, moves the recycled files back to their original paths, and marks the record restored.
func (s *Service) Restore(ctx context.Context, recordID int64) (*RestoreResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil || s.client == nil {
		return nil, errors.New("replacement storage client is nil")
	}
	if s.store == nil {
		return nil, errors.New("replacement store is nil")
	}
	if recordID <= 0 {
		return nil, fmt.Errorf("invalid replacement record id: %d", recordID)
	}

	rec, err := s.store.GetReplacementRecord(ctx, recordID)
	if err != nil {
		return nil, err
	}
	if strings.ToLower(strings.TrimSpace(rec.Status)) != StatusReplaced {
		return nil, fmt.Errorf("替换记录 %d 当前状态为 %q，无法恢复", recordID, rec.Status)
	}

	var manifest Manifest
	if err := json.Unmarshal([]byte(rec.Reason), &manifest); err != nil {
		return nil, fmt.Errorf("解析替换记录 %d 的恢复清单失败: %w", recordID, err)
	}
	if err := s.verifyManifestBinding(ctx, &manifest, rec); err != nil {
		return nil, err
	}
	releaseLeases := s.acquireMediaLeases(manifest.MediaItemID, firstNonEmpty(manifest.StorageScope, s.storageScope), manifest.TargetDir)
	defer releaseLeases()
	if len(manifest.Moves) == 0 {
		return nil, fmt.Errorf("替换记录 %d 的恢复清单为空", recordID)
	}

	var installMoves, recycleMoves []MoveEntry
	for _, m := range manifest.Moves {
		switch m.Action {
		case ActionInstall:
			installMoves = append(installMoves, m)
		case ActionRecycle:
			recycleMoves = append(recycleMoves, m)
		}
	}
	if len(recycleMoves) == 0 {
		return nil, fmt.Errorf("替换记录 %d 没有可恢复的已回收文件", recordID)
	}

	verifiedInstallEntries, verifiedRecycleEntries, err := s.verifyRestoreEntries(ctx, installMoves, recycleMoves)
	if err != nil {
		return nil, err
	}

	var performed []MoveEntry
	failWithRollback := func(stage string, cause error) (*RestoreResult, error) {
		rbErr := s.rollbackMoves(ctx, performed)
		if rbErr != nil {
			return nil, fmt.Errorf("%s: %w (恢复回滚部分失败: %v)", stage, cause, rbErr)
		}
		return nil, fmt.Errorf("%s（已回滚 %d 项移动）: %w", stage, len(performed), cause)
	}

	recycleBase := firstNonEmpty(manifest.RecycleDir, rec.RecyclePath)
	asideBase := joinStoragePath(recycleBase, "restored_aside")
	var asideMoves []MoveEntry
	usedAsideNames := map[string]bool{}
	asideIdx := 0

	// Move verified installed new-version files aside to recycle first so they don't occupy the target paths.
	for i, m := range installMoves {
		idInfo := verifiedInstallEntries[i]
		targetAsideDir := asideBase
		if usedAsideNames[strings.ToLower(m.Name)] {
			asideIdx++
			targetAsideDir = joinStoragePath(recycleBase, fmt.Sprintf("restored_aside_%d", asideIdx))
		}
		targetAsideDirID, serr := ensureFreeAsideDir(ctx, s.client, targetAsideDir, m.Name, s.Pacer)
		if serr != nil {
			return failWithRollback("创建恢复暂存目录失败", serr)
		}
		usedAsideNames[strings.ToLower(m.Name)] = true

		mv, merr := s.moveFileWithIdentity(ctx, m.Kind, "restore_aside", m.DestPath, idInfo.ID, targetAsideDir, targetAsideDirID, idInfo)
		if merr != nil {
			return failWithRollback(fmt.Sprintf("移开新版本文件失败 (%s)", m.Name), merr)
		}
		performed = append(performed, mv)
		asideMoves = append(asideMoves, mv)
	}

	var restoredMoves []MoveEntry
	for i, m := range recycleMoves {
		origDirID, derr := ensureDirPath(ctx, s.client, m.OrigDir, s.Pacer)
		if derr != nil {
			return failWithRollback(fmt.Sprintf("准备恢复目标目录失败 (%s)", m.OrigDir), derr)
		}
		idInfo := verifiedRecycleEntries[i]
		mv, merr := s.moveFileWithIdentity(ctx, m.Kind, "restore", m.DestPath, idInfo.ID, m.OrigDir, origDirID, idInfo)
		if merr != nil {
			return failWithRollback(fmt.Sprintf("恢复原文件失败 (%s)", m.Name), merr)
		}
		performed = append(performed, mv)
		restoredMoves = append(restoredMoves, mv)
	}

	if err := s.store.MarkReplacementRestored(ctx, recordID); err != nil {
		return failWithRollback("更新替换记录状态失败", err)
	}

	out := &RestoreResult{
		RecordID:            recordID,
		RestoredMoves:       restoredMoves,
		MovedAsideToRecycle: asideMoves,
		Status:              StatusRestored,
	}
	synced, syncErr := s.syncMediaAfterRestore(ctx, rec, &manifest, restoredMoves, asideMoves)
	out.MediaSynced = synced
	if syncErr != nil {
		out.MediaSyncError = syncErr.Error()
	}
	return out, nil
}

// --- storage move & rollback helpers ---

func (s *Service) moveFile(ctx context.Context, kind, action, fromPath, fileID, destDirPath, destDirID string) (MoveEntry, error) {
	return s.moveFileWithIdentity(ctx, kind, action, fromPath, fileID, destDirPath, destDirID, fileIdentity{})
}

func (s *Service) moveFileWithIdentity(ctx context.Context, kind, action, fromPath, fileID, destDirPath, destDirID string, idInfo fileIdentity) (MoveEntry, error) {
	fromPath = cleanPath(fromPath)
	destDirPath = cleanPath(destDirPath)
	name := path.Base(fromPath)
	if fileID == "" {
		fileID = firstNonEmpty(idInfo.ID, fromPath)
	}
	if err := s.Pacer.Act(ctx, "洗版移动: "+name); err != nil {
		return MoveEntry{}, err
	}
	if s.Pacer != nil && s.Pacer.DryRun {
		return MoveEntry{}, errors.New("洗版预演不能执行移动")
	}
	if idInfo.ID != "" {
		ent, ok := s.lookupLiveStepEntry(ctx, make(map[string][]storage.Entry), fromPath, fileID, path.Dir(fromPath))
		if !ok || ent.ID != idInfo.ID {
			return MoveEntry{}, fmt.Errorf("移动前目标已变化: %s", fromPath)
		}
		if _, err := s.verifyLiveEntryIdentity(ctx, ent, idInfo.Size, idInfo.Mtime, idInfo.Fingerprint, fromPath); err != nil {
			return MoveEntry{}, err
		}
	}
	if err := s.client.Move(ctx, fileID, destDirID, nil); err != nil {
		return MoveEntry{}, err
	}
	destPath := joinStoragePath(destDirPath, name)
	movedID := movedFileID(s.client, fileID, destPath)
	return MoveEntry{
		Kind:        kind,
		Action:      action,
		Name:        name,
		OrigPath:    fromPath,
		OrigDir:     path.Dir(fromPath),
		OrigFileID:  fileID,
		DestPath:    destPath,
		DestDir:     destDirPath,
		DestDirID:   destDirID,
		MovedID:     movedID,
		Size:        idInfo.Size,
		Mtime:       idInfo.Mtime,
		Fingerprint: idInfo.Fingerprint,
	}, nil
}

func (s *Service) verifyExecuteSteps(ctx context.Context, plan *Plan, recycleSteps, installSteps, keepSteps []Step) ([]fileIdentity, []fileIdentity, map[int]fileIdentity, error) {
	expectedByKey := make(map[string]fileIdentity, len(plan.Existing.Files)+len(plan.Incoming.Files))
	addExpected := func(f VideoFile) {
		id := fileIdentity{
			ID:          f.FileID,
			Size:        f.Size,
			Mtime:       f.Mtime,
			Fingerprint: f.Fingerprint,
		}
		if f.Path != "" {
			expectedByKey[pathKey(f.Path)] = id
		}
		if f.FileID != "" {
			expectedByKey["id:"+f.FileID] = id
		}
	}
	for _, f := range plan.Existing.Files {
		addExpected(f)
	}
	for _, f := range plan.Incoming.Files {
		addExpected(f)
	}
	var dbAssets map[string]AssetIdentity
	if plan.MediaItemID > 0 {
		var err error
		dbAssets, err = s.loadIndexedAssetMeta(ctx, plan.MediaItemID)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	incomingVideoPaths := make(map[string]bool, len(plan.Incoming.Files))
	for _, f := range plan.Incoming.Files {
		incomingVideoPaths[pathKey(f.Path)] = true
	}

	dirCache := make(map[string][]storage.Entry)
	verifyStep := func(st Step, versionDir string, isExistingAsset bool) (fileIdentity, error) {
		ent, ok := s.lookupLiveStepEntry(ctx, dirCache, st.FromPath, st.FileID, versionDir)
		if !ok {
			return fileIdentity{}, fmt.Errorf("执行前校验失败，文件不存在或ID已失效: %s", st.FromPath)
		}
		expSize, expMtime, expFP := st.Size, st.Mtime, st.Fingerprint
		if vf, found := expectedByKey[pathKey(st.FromPath)]; found {
			if vf.Size > 0 {
				expSize = vf.Size
			}
			if vf.Mtime > 0 {
				expMtime = vf.Mtime
			}
			if vf.Fingerprint != "" {
				expFP = vf.Fingerprint
			}
		} else if vf, found := expectedByKey["id:"+st.FileID]; found {
			if vf.Size > 0 {
				expSize = vf.Size
			}
			if vf.Mtime > 0 {
				expMtime = vf.Mtime
			}
			if vf.Fingerprint != "" {
				expFP = vf.Fingerprint
			}
		}
		if isExistingAsset {
			mergeAssetExpect := func(meta AssetIdentity) {
				if expSize == 0 && meta.Size > 0 {
					expSize = meta.Size
				}
				if expMtime == 0 && meta.Mtime != 0 {
					expMtime = meta.Mtime
				}
				if !storage.IsContentHash(expFP) && storage.IsContentHash(meta.Fingerprint) {
					expFP = meta.Fingerprint
				}
			}
			if meta, ok := plan.Existing.assetMeta(st.FromPath); ok {
				mergeAssetExpect(meta)
			}
			if meta, ok := dbAssets[pathKey(st.FromPath)]; ok {
				mergeAssetExpect(meta)
			}
		}
		liveFP, err := s.verifyLiveEntryIdentity(ctx, ent, expSize, expMtime, expFP, st.FromPath)
		if err != nil {
			return fileIdentity{}, err
		}
		return fileIdentity{
			ID:          ent.ID,
			Size:        ent.Size,
			Mtime:       ent.Mtime,
			Fingerprint: liveFP,
		}, nil
	}

	verifiedRecycle := make([]fileIdentity, len(recycleSteps))
	for i, st := range recycleSteps {
		idInfo, err := verifyStep(st, plan.Existing.Dir, st.Kind == KindAsset)
		if err != nil {
			return nil, nil, nil, err
		}
		verifiedRecycle[i] = idInfo
	}
	verifiedInstall := make([]fileIdentity, len(installSteps))
	for i, st := range installSteps {
		idInfo, err := verifyStep(st, plan.Incoming.Dir, false)
		if err != nil {
			return nil, nil, nil, err
		}
		verifiedInstall[i] = idInfo
	}
	verifiedKeep := make(map[int]fileIdentity)
	for i, st := range keepSteps {
		isIncomingVideo := st.Kind == KindVideo && incomingVideoPaths[pathKey(st.FromPath)]
		isIncomingAsset := st.Kind == KindAsset && st.Note == "已位于目标目录"
		if !isIncomingVideo && !isIncomingAsset {
			continue
		}
		idInfo, err := verifyStep(st, firstNonEmpty(plan.Incoming.Dir, plan.Existing.Dir), false)
		if err != nil {
			return nil, nil, nil, err
		}
		verifiedKeep[i] = idInfo
	}
	return verifiedRecycle, verifiedInstall, verifiedKeep, nil
}

func (s *Service) lookupLiveStepEntry(ctx context.Context, dirCache map[string][]storage.Entry, filePath, fileID, versionDir string) (storage.Entry, bool) {
	parentDir := cleanPath(path.Dir(filePath))
	if parentDir == "" {
		parentDir = cleanPath(versionDir)
	}
	if parentDir == "" {
		return storage.Entry{}, false
	}
	entries, ok := dirCache[parentDir]
	if !ok {
		dirID, err := s.client.ResolveDir(ctx, parentDir)
		if err != nil {
			dirCache[parentDir] = nil
			return storage.Entry{}, false
		}
		listed, lerr := s.client.ListDir(ctx, dirID)
		if lerr != nil {
			dirCache[parentDir] = nil
			return storage.Entry{}, false
		}
		entries = listed
		dirCache[parentDir] = entries
	}
	if len(entries) == 0 {
		return storage.Entry{}, false
	}
	if fileID != "" {
		if ent, found := findEntryStrict(entries, fileID, ""); found {
			return ent, true
		}
		if isPathBasedClient(s.client) {
			return findEntryStrict(entries, filePath, "")
		}
		return storage.Entry{}, false
	}
	return findEntryStrict(entries, "", path.Base(filePath))
}

func (s *Service) verifyRestoreEntries(ctx context.Context, installMoves, recycleMoves []MoveEntry) ([]fileIdentity, []fileIdentity, error) {
	dirCache := make(map[string][]storage.Entry)
	listDirCached := func(dirID, dirPath string) ([]storage.Entry, error) {
		key := firstNonEmpty(dirID, dirPath)
		if cached, ok := dirCache[key]; ok {
			return cached, nil
		}
		resolved := dirID
		if resolved == "" && dirPath != "" {
			r, rerr := s.client.ResolveDir(ctx, dirPath)
			if rerr != nil {
				return nil, rerr
			}
			resolved = r
		}
		if resolved == "" {
			return nil, errors.New("directory reference is empty")
		}
		entries, lerr := s.client.ListDir(ctx, resolved)
		if lerr != nil && dirPath != "" && dirID != "" && dirID != dirPath {
			if r, rerr := s.client.ResolveDir(ctx, dirPath); rerr == nil && r != "" {
				if entries2, lerr2 := s.client.ListDir(ctx, r); lerr2 == nil {
					entries, lerr = entries2, nil
				}
			}
		}
		if lerr != nil {
			return nil, lerr
		}
		dirCache[key] = entries
		return entries, nil
	}

	verifiedInstalls := make([]fileIdentity, len(installMoves))
	for i, m := range installMoves {
		entries, err := listDirCached(m.DestDirID, m.DestDir)
		if err != nil {
			return nil, nil, fmt.Errorf("恢复前校验失败，目标目录不可访问 (%s): %w", m.DestDir, err)
		}
		var ent storage.Entry
		var ok bool
		if m.MovedID != "" {
			ent, ok = findEntryStrict(entries, m.MovedID, "")
		} else {
			ent, ok = findEntryStrict(entries, m.DestPath, m.Name)
		}
		if !ok {
			return nil, nil, fmt.Errorf("恢复前校验失败，目标位置文件不存在或已被替换 (%s)", m.DestPath)
		}
		liveFP, err := s.verifyLiveEntryIdentity(ctx, ent, m.Size, m.Mtime, m.Fingerprint, m.DestPath)
		if err != nil {
			return nil, nil, err
		}
		verifiedInstalls[i] = fileIdentity{
			ID:          ent.ID,
			Size:        ent.Size,
			Mtime:       ent.Mtime,
			Fingerprint: liveFP,
		}
	}

	verifiedRecycles := make([]fileIdentity, len(recycleMoves))
	for i, m := range recycleMoves {
		entries, err := listDirCached(m.DestDirID, m.DestDir)
		if err != nil {
			return nil, nil, fmt.Errorf("恢复前校验失败，回收目录不可访问 (%s): %w", m.DestDir, err)
		}
		var ent storage.Entry
		var ok bool
		if m.MovedID != "" {
			ent, ok = findEntryStrict(entries, m.MovedID, "")
		} else {
			ent, ok = findEntryStrict(entries, m.DestPath, m.Name)
		}
		if !ok {
			return nil, nil, fmt.Errorf("恢复前校验失败，回收站中找不到原文件或ID已变化 (%s)", m.DestPath)
		}
		liveFP, err := s.verifyLiveEntryIdentity(ctx, ent, m.Size, m.Mtime, m.Fingerprint, m.DestPath)
		if err != nil {
			return nil, nil, err
		}
		verifiedRecycles[i] = fileIdentity{
			ID:          ent.ID,
			Size:        ent.Size,
			Mtime:       ent.Mtime,
			Fingerprint: liveFP,
		}
	}

	return verifiedInstalls, verifiedRecycles, nil
}

func (s *Service) verifyLiveEntryIdentity(ctx context.Context, ent storage.Entry, expSize, expMtime int64, expFP, label string) (string, error) {
	if expSize > 0 && ent.Size != expSize {
		return "", fmt.Errorf("文件大小与记录不一致 (%s): 期望=%d 当前=%d", label, expSize, ent.Size)
	}
	if expMtime > 0 && ent.Mtime != expMtime {
		return "", fmt.Errorf("文件修改时间与记录不一致 (%s): 期望=%d 当前=%d", label, expMtime, ent.Mtime)
	}
	expFP = strings.TrimSpace(expFP)
	switch {
	case storage.IsContentHash(expFP):
		liveFP, err := contentHash(ctx, s.client, ent.ID)
		if err != nil {
			return "", fmt.Errorf("无法校验文件内容哈希 (%s): %w", label, err)
		}
		if liveFP != expFP {
			return "", fmt.Errorf("文件内容指纹与记录不一致 (%s)", label)
		}
		return liveFP, nil
	case isLegacyQuickFingerprint(expFP):
		// Manifest written before v2.0.2: verify with the legacy head/tail fingerprint it recorded.
		if legacy := legacyQuickFingerprint(ctx, s.client, ent.ID, ent.Size); legacy == "" || legacy != expFP {
			return "", fmt.Errorf("文件内容指纹与记录不一致 (%s)", label)
		}
	}
	// Anything else (empty, or a work dedup key such as "jav:ssis-001") is not a file identity and is ignored.
	return contentHashOrEmpty(ctx, s.client, ent.ID), nil
}

func (s *Service) rollbackMoves(ctx context.Context, performed []MoveEntry) error {
	if len(performed) == 0 {
		return nil
	}
	rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
	defer cancel()

	var errs []error
	for i := len(performed) - 1; i >= 0; i-- {
		m := performed[i]
		origDirID, err := ensureDirPath(rbCtx, s.client, m.OrigDir, nil)
		if err != nil {
			errs = append(errs, fmt.Errorf("rollback dir %s: %w", m.OrigDir, err))
			continue
		}
		live, ok := s.lookupLiveStepEntry(rbCtx, make(map[string][]storage.Entry), m.DestPath, m.MovedID, m.DestDir)
		if !ok || live.ID != m.MovedID {
			errs = append(errs, fmt.Errorf("补偿移动时文件已变更: %s", m.DestPath))
			continue
		}
		if _, err := s.verifyLiveEntryIdentity(rbCtx, live, m.Size, m.Mtime, m.Fingerprint, m.DestPath); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := s.client.Move(rbCtx, m.MovedID, origDirID, nil); err != nil {
			errs = append(errs, fmt.Errorf("rollback move %s -> %s: %w", m.MovedID, m.OrigDir, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) createRunRecycleDir(ctx context.Context, recycleRoot, number string, now time.Time) (dirPath, dirID string, err error) {
	base := fmt.Sprintf("%s_%s", now.Format("20060102T150405Z"), sanitizeDirName(number))
	rootNorm, err := normalizeStorageDirPath(ctx, s.client, recycleRoot)
	if err != nil {
		return "", "", err
	}
	for i := 0; i < 100; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s_%d", base, i)
		}
		cand := joinStoragePath(rootNorm, name)
		exists, eerr := dirOrPathExists(ctx, s.client, cand)
		if eerr != nil {
			return "", "", eerr
		}
		if !exists {
			id, merr := ensureDirPath(ctx, s.client, cand, s.Pacer)
			if merr != nil {
				return "", "", merr
			}
			return cand, id, nil
		}
	}
	return "", "", fmt.Errorf("无法在 %s 下生成唯一回收目录", recycleRoot)
}

func sanitizeDirName(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "work"
	}
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func joinStoragePath(dir, name string) string {
	dir = cleanPath(dir)
	name = strings.TrimLeft(cleanPath(name), "/")
	if dir == "" || dir == "/" {
		return "/" + name
	}
	return strings.TrimRight(dir, "/") + "/" + name
}

func movedFileID(c storage.Client, oldID, destPath string) string {
	if strings.HasPrefix(oldID, "/") ||
		strings.EqualFold(c.BackendName(), config.BackendLocal) ||
		strings.EqualFold(c.BackendName(), config.BackendCD2) {
		return destPath
	}
	return oldID
}

func normalizeStorageDirPath(ctx context.Context, c storage.Client, dirPath string) (string, error) {
	cleaned := cleanPath(dirPath)
	if cleaned == "" {
		cleaned = "/"
	}
	if resolved, err := c.ResolveDir(ctx, cleaned); err == nil && strings.HasPrefix(resolved, "/") {
		return resolved, nil
	}
	if !strings.HasPrefix(cleaned, "/") && !isAbsStoragePath(cleaned) {
		return "/" + cleaned, nil
	}
	return cleaned, nil
}

func dirOrPathExists(ctx context.Context, c storage.Client, dirPath string) (bool, error) {
	id, err := c.ResolveDir(ctx, dirPath)
	if err != nil {
		return false, nil
	}
	if _, lerr := c.ListDir(ctx, id); lerr == nil {
		return true, nil
	}
	return false, nil
}

// ensureDirPath ensures dirPath exists on any storage.Client (path-ID or opaque-ID backends).
func ensureDirPath(ctx context.Context, c storage.Client, dirPath string, pacer *storage.Pacer) (string, error) {
	if c == nil {
		return "", errors.New("storage client is nil")
	}
	cleaned := cleanPath(dirPath)
	if cleaned == "" || cleaned == "/" {
		return c.ResolveDir(ctx, "/")
	}

	// Fast path: already exists and can be listed directly (works for Local, CD2, 115 IDs or existing paths).
	if id, err := c.ResolveDir(ctx, cleaned); err == nil {
		if _, lerr := c.ListDir(ctx, id); lerr == nil {
			return id, nil
		}
		if strings.HasPrefix(id, "/") {
			cleaned = id
		}
	}

	if !strings.HasPrefix(cleaned, "/") {
		// Opaque dir ID that couldn't be listed yet; trust ResolveDir if it succeeded.
		return c.ResolveDir(ctx, cleaned)
	}

	// Find deepest existing ancestor, then create missing tail segments via storage.EnsureDir.
	cur := cleaned
	var missing []string
	var ancestorID string
	for {
		if id, err := c.ResolveDir(ctx, cur); err == nil {
			if _, lerr := c.ListDir(ctx, id); lerr == nil {
				ancestorID = id
				break
			}
		}
		if cur == "/" {
			id, err := c.ResolveDir(ctx, "/")
			if err != nil {
				return "", err
			}
			ancestorID = id
			break
		}
		missing = append(missing, path.Base(cur))
		cur = path.Dir(cur)
	}
	if len(missing) == 0 {
		return ancestorID, nil
	}
	// Reverse missing segments from top to bottom.
	for i, j := 0, len(missing)-1; i < j; i, j = i+1, j-1 {
		missing[i], missing[j] = missing[j], missing[i]
	}
	return storage.EnsureDir(ctx, c, ancestorID, strings.Join(missing, "/"), pacer)
}

func ensureFreeAsideDir(ctx context.Context, c storage.Client, baseAsideDir, fileName string, pacer *storage.Pacer) (string, error) {
	for i := 0; i < 50; i++ {
		cand := baseAsideDir
		if i > 0 {
			cand = fmt.Sprintf("%s_%d", baseAsideDir, i)
		}
		id, err := ensureDirPath(ctx, c, cand, pacer)
		if err != nil {
			return "", err
		}
		entries, lerr := c.ListDir(ctx, id)
		if lerr != nil {
			return id, nil
		}
		if _, collision := findEntryStrict(entries, "", fileName); !collision {
			return id, nil
		}
	}
	return "", fmt.Errorf("无法为 %s 找到空闲的恢复暂存目录", fileName)
}

func findEntryStrict(entries []storage.Entry, id, name string) (storage.Entry, bool) {
	if id != "" {
		for _, e := range entries {
			if e.IsDir {
				continue
			}
			if e.ID == id {
				return e, true
			}
		}
		return storage.Entry{}, false
	}
	for _, e := range entries {
		if e.IsDir {
			continue
		}
		if name != "" && strings.EqualFold(e.Name, name) {
			return e, true
		}
	}
	return storage.Entry{}, false
}

func primaryOldVideo(v Version) (string, string) {
	if len(v.Files) == 0 {
		return "", ""
	}
	return v.Files[0].Path, v.Files[0].FileID
}

func primaryNewVideo(v Version, moves []MoveEntry) (string, string) {
	if len(v.Files) == 0 {
		return "", ""
	}
	first := v.Files[0]
	for _, m := range moves {
		if m.Action == ActionInstall && m.Kind == KindVideo && pathKey(m.OrigPath) == pathKey(first.Path) {
			return m.DestPath, m.MovedID
		}
	}
	return first.Path, first.FileID
}
