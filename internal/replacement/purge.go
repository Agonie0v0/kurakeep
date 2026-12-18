package replacement

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

const maxRecyclePurgeDepth = 2

// PurgeStore is the persistence subset used by PurgeExpired. *db.DB satisfies it.
type PurgeStore interface {
	ListExpiredReplacements(ctx context.Context, nowUnix int64, limit int) ([]db.ReplacementRecord, error)
	MarkReplacementPurged(ctx context.Context, id int64) error
}

// PurgeCursorStore is an optional extension of PurgeStore supporting keyset pagination
// so non-matching storage scopes cannot starve active expired records.
type PurgeCursorStore interface {
	ListExpiredReplacementsAfter(ctx context.Context, nowUnix, afterExpiresAt, afterID int64, limit int) ([]db.ReplacementRecord, error)
}

var (
	_ PurgeStore       = (*db.DB)(nil)
	_ PurgeCursorStore = (*db.DB)(nil)
)

// PurgeResult summarizes one PurgeExpired pass over expired replacement records.
type PurgeResult struct {
	Checked int      `json:"checked"`
	Purged  int      `json:"purged"`
	Skipped int      `json:"skipped"`
	Errors  []string `json:"errors,omitempty"`
}

// PurgeExpired removes recycle directories of expired replaced records and marks them purged.
// Records belonging to another StorageScope are skipped (neither deleted nor marked purged), and
// manifests that fail recycle-boundary safety checks are rejected without deleting anything.
func (s *Service) PurgeExpired(ctx context.Context, limit int) (*PurgeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil || s.client == nil {
		return nil, errors.New("replacement storage client is nil")
	}
	ps, ok := s.store.(PurgeStore)
	if !ok || ps == nil {
		return nil, errors.New("replacement store does not support purge")
	}
	if limit <= 0 {
		limit = 50
	}

	nowUnix := nowFunc().Unix()
	res := &PurgeResult{}
	cs, hasCursor := s.store.(PurgeCursorStore)
	maxChecked := max(limit*20, 1000)
	const batchSize = 50

	processRecord := func(rec db.ReplacementRecord) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		res.Checked++

		var manifest Manifest
		if uErr := json.Unmarshal([]byte(rec.Reason), &manifest); uErr != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("记录 #%d 清单解析失败: %v", rec.ID, uErr))
			return nil
		}
		if !s.scopeMatchesManifest(&manifest) {
			res.Skipped++
			return nil
		}
		if vErr := verifyRecyclePurgeBoundary(&manifest, rec); vErr != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("记录 #%d 安全校验未通过: %v", rec.ID, vErr))
			return nil
		}

		runDirID, entries, gone, fatalErr, lErr := s.resolveRecycleDirForPurge(ctx, &manifest)
		if fatalErr != nil {
			return fatalErr
		}
		if lErr != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("记录 #%d 检查回收目录失败: %v", rec.ID, lErr))
			return nil
		}
		if !gone {
			fatalErr, dErr := s.purgeDirContents(ctx, runDirID, entries, 0)
			if fatalErr != nil {
				return fatalErr
			}
			if dErr != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("记录 #%d 清理回收目录失败: %v", rec.ID, dErr))
				return nil
			}
		}
		if mErr := ps.MarkReplacementPurged(ctx, rec.ID); mErr != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("记录 #%d 更新清理状态失败: %v", rec.ID, mErr))
			return nil
		}
		res.Purged++
		return nil
	}

	if !hasCursor || cs == nil {
		records, err := ps.ListExpiredReplacements(ctx, nowUnix, limit)
		if err != nil {
			return nil, err
		}
		for _, rec := range records {
			if err := processRecord(rec); err != nil {
				return res, err
			}
		}
		return res, nil
	}

	var afterExpiresAt, afterID int64
	for res.Purged < limit && res.Checked < maxChecked {
		pageLimit := min(batchSize, maxChecked-res.Checked)
		records, err := cs.ListExpiredReplacementsAfter(ctx, nowUnix, afterExpiresAt, afterID, pageLimit)
		if err != nil {
			return res, err
		}
		if len(records) == 0 {
			break
		}
		for _, rec := range records {
			afterExpiresAt, afterID = rec.ExpiresAt, rec.ID
			if err := processRecord(rec); err != nil {
				return res, err
			}
			if res.Purged >= limit || res.Checked >= maxChecked {
				break
			}
		}
		if len(records) < pageLimit {
			break
		}
	}
	return res, nil
}

func (s *Service) scopeMatchesManifest(m *Manifest) bool {
	if m == nil || m.Version != 2 || strings.TrimSpace(m.StorageScope) == "" || m.StorageScope != s.storageScope {
		return false
	}
	if p, ok := s.client.(storage.InstanceIDProvider); ok && p != nil && p.StorageInstanceID() != m.StorageScope {
		return false
	}
	return true
}

func verifyRecyclePurgeBoundary(m *Manifest, rec db.ReplacementRecord) error {
	if m == nil {
		return errors.New("manifest is nil")
	}
	recDir := cleanPath(m.RecycleDir)
	recRoot := cleanPath(m.RecycleRoot)
	recPath := cleanPath(rec.RecyclePath)
	if recDir == "" || recRoot == "" || recDir != recPath {
		return errors.New("回收目录路径与记录不一致")
	}
	if path.Dir(recDir) != recRoot {
		return fmt.Errorf("回收目录 %q 不位于回收根目录 %q 下", recDir, recRoot)
	}
	if recDir == "/" || recDir == "0" || recRoot == "/" || recRoot == "0" {
		return errors.New("拒绝清理根目录")
	}
	if target := cleanPath(m.TargetDir); target != "" && (recDir == target || recRoot == target) {
		return errors.New("拒绝清理媒体库目标目录")
	}
	if lib := cleanPath(m.LibraryRoot); lib != "" && (recDir == lib || recRoot == lib) {
		return errors.New("拒绝清理媒体库根目录")
	}
	dirID := strings.TrimSpace(m.RecycleDirID)
	if dirID == "0" || dirID == "/" {
		return errors.New("拒绝清理根存储 ID")
	}
	if dirID != "" && ((m.TargetDirID != "" && dirID == m.TargetDirID) || (m.LibraryRootID != "" && dirID == m.LibraryRootID)) {
		return errors.New("回收目录 ID 与媒体库目录冲突")
	}
	return nil
}

func isPurgeFatalErr(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var stopErr *storage.StopRunError
	return errors.As(err, &stopErr)
}

func (s *Service) resolveRecycleDirForPurge(ctx context.Context, m *Manifest) (dirID string, entries []storage.Entry, gone bool, fatalErr error, err error) {
	if id := strings.TrimSpace(m.RecycleDirID); id != "" {
		list, lErr := s.client.ListDir(ctx, id)
		if lErr == nil {
			return id, list, false, nil, nil
		}
		if !storage.IsNotFoundError(lErr) {
			if isPurgeFatalErr(ctx, lErr) {
				return "", nil, false, lErr, nil
			}
			return "", nil, false, nil, lErr
		}
		// Double-check by path or RecycleRootID if RecycleDirID is absent/stale.
	}

	if isPathBasedClient(s.client) {
		resolved, rErr := s.client.ResolveDir(ctx, m.RecycleDir)
		if rErr != nil {
			if storage.IsNotFoundError(rErr) {
				return "", nil, true, nil, nil
			}
			if isPurgeFatalErr(ctx, rErr) {
				return "", nil, false, rErr, nil
			}
			return "", nil, false, nil, rErr
		}
		list, lErr := s.client.ListDir(ctx, resolved)
		if lErr != nil {
			if storage.IsNotFoundError(lErr) {
				return "", nil, true, nil, nil
			}
			if isPurgeFatalErr(ctx, lErr) {
				return "", nil, false, lErr, nil
			}
			return "", nil, false, nil, lErr
		}
		return resolved, list, false, nil, nil
	}

	// Non-path backend (e.g. 115): look up run dir inside RecycleRootID if available.
	if rootID := strings.TrimSpace(m.RecycleRootID); rootID != "" {
		rootEntries, rErr := s.client.ListDir(ctx, rootID)
		if rErr != nil {
			if storage.IsNotFoundError(rErr) {
				return "", nil, true, nil, nil
			}
			if isPurgeFatalErr(ctx, rErr) {
				return "", nil, false, rErr, nil
			}
			return "", nil, false, nil, rErr
		}
		wantName := path.Base(cleanPath(m.RecycleDir))
		for _, e := range rootEntries {
			if e.IsDir && strings.EqualFold(e.Name, wantName) {
				list, lErr := s.client.ListDir(ctx, e.ID)
				if lErr != nil {
					if storage.IsNotFoundError(lErr) {
						return "", nil, true, nil, nil
					}
					if isPurgeFatalErr(ctx, lErr) {
						return "", nil, false, lErr, nil
					}
					return "", nil, false, nil, lErr
				}
				return e.ID, list, false, nil, nil
			}
		}
		return "", nil, true, nil, nil
	}

	resolved, rErr := s.client.ResolveDir(ctx, m.RecycleDir)
	if rErr != nil {
		if storage.IsNotFoundError(rErr) {
			return "", nil, true, nil, nil
		}
		if isPurgeFatalErr(ctx, rErr) {
			return "", nil, false, rErr, nil
		}
		return "", nil, false, nil, rErr
	}
	list, lErr := s.client.ListDir(ctx, resolved)
	if lErr != nil {
		if storage.IsNotFoundError(lErr) {
			return "", nil, true, nil, nil
		}
		if isPurgeFatalErr(ctx, lErr) {
			return "", nil, false, lErr, nil
		}
		return "", nil, false, nil, lErr
	}
	return resolved, list, false, nil, nil
}

func (s *Service) deletePurgeTarget(ctx context.Context, id string, isDir bool, what string) (fatalErr error, err error) {
	if sd, ok := s.client.(storage.SafeDeleteClient); ok && sd != nil {
		if isDir {
			err = sd.DeleteEmptyDir(ctx, id, s.Pacer, what)
		} else {
			err = sd.DeleteFile(ctx, id, s.Pacer, what)
		}
	} else {
		err = s.client.Delete(ctx, []string{id}, s.Pacer, what)
	}
	if err == nil || storage.IsNotFoundError(err) {
		return nil, nil
	}
	if isPurgeFatalErr(ctx, err) {
		return err, nil
	}
	return nil, err
}

func (s *Service) purgeDirContents(ctx context.Context, dirID string, entries []storage.Entry, depth int) (fatalErr error, err error) {
	if depth > maxRecyclePurgeDepth {
		return nil, fmt.Errorf("回收目录层级超过限制 (%d)", maxRecyclePurgeDepth)
	}
	if entries == nil {
		listed, lErr := s.client.ListDir(ctx, dirID)
		if lErr != nil {
			if storage.IsNotFoundError(lErr) {
				return nil, nil
			}
			if isPurgeFatalErr(ctx, lErr) {
				return lErr, nil
			}
			return nil, lErr
		}
		entries = listed
	}

	for _, ent := range entries {
		if ent.IsDir {
			continue
		}
		if fErr, dErr := s.deletePurgeTarget(ctx, ent.ID, false, "清理过期回收文件: "+ent.Name); fErr != nil || dErr != nil {
			return fErr, dErr
		}
	}
	for _, ent := range entries {
		if !ent.IsDir {
			continue
		}
		if fErr, dErr := s.purgeDirContents(ctx, ent.ID, nil, depth+1); fErr != nil || dErr != nil {
			return fErr, dErr
		}
	}
	return s.deletePurgeTarget(ctx, dirID, true, "清理过期回收目录")
}
