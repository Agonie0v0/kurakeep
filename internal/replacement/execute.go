package replacement

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

var nowFunc = time.Now

// MoveEntry records one completed storage move for recovery, rollback and restore.
type MoveEntry struct {
	Kind       string `json:"kind"`                  // video | asset
	Action     string `json:"action"`                // recycle | install | restore_aside | restore
	Name       string `json:"name"`                  // file name
	OrigPath   string `json:"orig_path"`             // path before move
	OrigDir    string `json:"orig_dir"`              // parent directory before move
	OrigFileID string `json:"orig_file_id"`          // file ID before move
	DestPath   string `json:"dest_path"`             // path after move
	DestDir    string `json:"dest_dir"`              // destination directory path
	DestDirID  string `json:"dest_dir_id,omitempty"` // destination directory ID
	MovedID    string `json:"moved_id"`              // file ID after move
}

// Manifest is serialized as JSON into db.ReplacementRecord.Reason for full recovery.
type Manifest struct {
	Version    int         `json:"version"`
	Number     string      `json:"number"`
	Summary    string      `json:"summary"`
	RecycleDir string      `json:"recycle_dir"`
	TargetDir  string      `json:"target_dir"`
	Reasons    []string    `json:"reasons,omitempty"`
	Warnings   []string    `json:"warnings,omitempty"`
	Moves      []MoveEntry `json:"moves"`
	KeptAssets []string    `json:"kept_assets,omitempty"`
}

// Result is returned by Service.Execute.
type Result struct {
	RecordID   int64                 `json:"record_id"`
	Decision   string                `json:"decision"`
	RecycleDir string                `json:"recycle_dir,omitempty"`
	Moves      []MoveEntry           `json:"moves,omitempty"`
	Record     *db.ReplacementRecord `json:"record,omitempty"`
}

// RestoreResult is returned by Service.Restore.
type RestoreResult struct {
	RecordID            int64       `json:"record_id"`
	RestoredMoves       []MoveEntry `json:"restored_moves"`
	MovedAsideToRecycle []MoveEntry `json:"moved_aside_to_recycle,omitempty"`
	Status              string      `json:"status"`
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

	var recycleSteps, installSteps []Step
	var keptAssets []string
	for _, st := range plan.Steps {
		switch st.Action {
		case ActionRecycle:
			recycleSteps = append(recycleSteps, st)
		case ActionInstall:
			installSteps = append(installSteps, st)
		case ActionKeep:
			if st.Kind == KindAsset {
				keptAssets = append(keptAssets, st.FromPath)
			}
		}
	}
	if len(recycleSteps) == 0 && len(installSteps) == 0 {
		return nil, errors.New("replacement plan has no file moves to execute")
	}

	now := nowFunc().UTC()
	recycleRoot := plan.RecycleRoot
	if recycleRoot == "" {
		recycleRoot = s.recycleRoot(plan.Existing, "")
	}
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
	for _, st := range recycleSteps {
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

		mv, merr := s.moveFile(ctx, st.Kind, ActionRecycle, st.FromPath, st.FileID, destDir, destDirID)
		if merr != nil {
			return failWithRollback(fmt.Sprintf("回收旧文件失败 (%s)", st.Name), merr)
		}
		performed = append(performed, mv)
	}

	for _, st := range installSteps {
		targetDir := cleanPath(st.ToDir)
		if targetDir == "" {
			targetDir = plan.Existing.Dir
		}
		targetDirID, derr := ensureDirPath(ctx, s.client, targetDir, s.Pacer)
		if derr != nil {
			return failWithRollback(fmt.Sprintf("准备目标目录失败 (%s)", targetDir), derr)
		}
		mv, merr := s.moveFile(ctx, st.Kind, ActionInstall, st.FromPath, st.FileID, targetDir, targetDirID)
		if merr != nil {
			return failWithRollback(fmt.Sprintf("移入新文件失败 (%s)", st.Name), merr)
		}
		performed = append(performed, mv)
	}

	manifest := Manifest{
		Version:    1,
		Number:     plan.Number,
		Summary:    strings.Join(plan.Reasons, "; "),
		RecycleDir: runDir,
		TargetDir:  plan.Existing.Dir,
		Reasons:    plan.Reasons,
		Warnings:   plan.Warnings,
		Moves:      performed,
		KeptAssets: keptAssets,
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		return failWithRollback("序列化恢复清单失败", err)
	}

	oldPath, oldFileID := primaryOldVideo(plan.Existing)
	newPath, newFileID := primaryNewVideo(plan.Incoming, performed)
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

	return &Result{
		RecordID:   rec.ID,
		Decision:   plan.Decision,
		RecycleDir: runDir,
		Moves:      performed,
		Record:     rec,
	}, nil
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

	// Move installed new-version files aside to recycle first so they don't occupy the target paths.
	for _, m := range installMoves {
		destDirID := m.DestDirID
		if destDirID == "" {
			destDirID, _ = s.client.ResolveDir(ctx, m.DestDir)
		}
		if destDirID == "" {
			continue
		}
		entries, lerr := s.client.ListDir(ctx, destDirID)
		if lerr != nil {
			continue
		}
		entry, ok := findEntry(entries, m.MovedID, m.Name)
		if !ok {
			continue
		}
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

		mv, merr := s.moveFile(ctx, m.Kind, "restore_aside", m.DestPath, entry.ID, targetAsideDir, targetAsideDirID)
		if merr != nil {
			return failWithRollback(fmt.Sprintf("移开新版本文件失败 (%s)", m.Name), merr)
		}
		performed = append(performed, mv)
		asideMoves = append(asideMoves, mv)
	}

	var restoredMoves []MoveEntry
	for _, m := range recycleMoves {
		origDirID, derr := ensureDirPath(ctx, s.client, m.OrigDir, s.Pacer)
		if derr != nil {
			return failWithRollback(fmt.Sprintf("准备恢复目标目录失败 (%s)", m.OrigDir), derr)
		}
		srcID := firstNonEmpty(m.MovedID, m.DestPath)
		recycleDirRef := firstNonEmpty(m.DestDirID, m.DestDir)
		if recycleDirRef != "" {
			if entries, lerr := s.client.ListDir(ctx, recycleDirRef); lerr == nil {
				if entry, ok := findEntry(entries, m.MovedID, m.Name); ok {
					srcID = entry.ID
				} else {
					return failWithRollback("回收站中找不到原文件", fmt.Errorf("%s 不存在于 %s", m.Name, m.DestDir))
				}
			}
		}
		mv, merr := s.moveFile(ctx, m.Kind, "restore", m.DestPath, srcID, m.OrigDir, origDirID)
		if merr != nil {
			return failWithRollback(fmt.Sprintf("恢复原文件失败 (%s)", m.Name), merr)
		}
		performed = append(performed, mv)
		restoredMoves = append(restoredMoves, mv)
	}

	if err := s.store.MarkReplacementRestored(ctx, recordID); err != nil {
		return failWithRollback("更新替换记录状态失败", err)
	}

	return &RestoreResult{
		RecordID:            recordID,
		RestoredMoves:       restoredMoves,
		MovedAsideToRecycle: asideMoves,
		Status:              StatusRestored,
	}, nil
}

// --- storage move & rollback helpers ---

func (s *Service) moveFile(ctx context.Context, kind, action, fromPath, fileID, destDirPath, destDirID string) (MoveEntry, error) {
	fromPath = cleanPath(fromPath)
	destDirPath = cleanPath(destDirPath)
	name := path.Base(fromPath)
	if fileID == "" {
		fileID = fromPath
	}
	if err := s.client.Move(ctx, fileID, destDirID, s.Pacer); err != nil {
		return MoveEntry{}, err
	}
	destPath := joinStoragePath(destDirPath, name)
	movedID := movedFileID(s.client, fileID, destPath)
	return MoveEntry{
		Kind:       kind,
		Action:     action,
		Name:       name,
		OrigPath:   fromPath,
		OrigDir:    path.Dir(fromPath),
		OrigFileID: fileID,
		DestPath:   destPath,
		DestDir:    destDirPath,
		DestDirID:  destDirID,
		MovedID:    movedID,
	}, nil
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
		if _, collision := findEntry(entries, "", fileName); !collision {
			return id, nil
		}
	}
	return "", fmt.Errorf("无法为 %s 找到空闲的恢复暂存目录", fileName)
}

func findEntry(entries []storage.Entry, id, name string) (storage.Entry, bool) {
	for _, e := range entries {
		if e.IsDir {
			continue
		}
		if id != "" && e.ID == id {
			return e, true
		}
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
