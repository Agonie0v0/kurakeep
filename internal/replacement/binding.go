package replacement

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func (s *Service) verifyTarget(ctx context.Context, itemID int64, number, target, scope string) error {
	if scope == "" || scope != s.storageScope {
		return errors.New("洗版存储实例缺失或已变更，请核对后重新预览")
	}
	if p, ok := s.client.(storage.InstanceIDProvider); ok && p.StorageInstanceID() != scope {
		return errors.New("当前存储实例已变更")
	}
	if itemID == 0 {
		return nil
	}
	ms := s.mediaIndex()
	if ms == nil || itemID < 0 {
		return errors.New("无法核对洗版作品 ID")
	}
	item, err := ms.GetMediaItem(ctx, itemID)
	if err != nil {
		return fmt.Errorf("读取洗版目标 %d 失败: %w", itemID, err)
	}
	itemTarget := cleanPath(firstNonEmpty(item.TargetDir, item.TargetDirID))
	if item.StorageScope != scope || (itemTarget != target && item.TargetDirID != target) || (item.Number != "" && !metadata.SameNumber(item.Number, number)) {
		return errors.New("洗版作品的存储、目录或番号已变更，请重新核对")
	}
	return nil
}

func (s *Service) verifyPlanBinding(ctx context.Context, plan *Plan, itemID int64) error {
	expectedRecycleRoot, _ := s.resolveRecycleRoot(plan.Existing, plan.LibraryRoot, plan.LibraryRootID)
	if plan.MediaItemID != itemID || plan.TargetDir == "" || plan.TargetDir != plan.Existing.Dir || plan.RecycleRoot != expectedRecycleRoot {
		return errors.New("洗版计划的作品、目标或回收目录已变更，请重新预览")
	}
	if err := s.verifyTarget(ctx, itemID, plan.Number, plan.TargetDir, plan.StorageScope); err != nil {
		return err
	}
	if err := s.verifyIndexedFiles(ctx, itemID, plan.Existing); err != nil {
		return err
	}
	if err := s.verifyIndexedAssets(ctx, itemID, plan.Existing, plan.Steps); err != nil {
		return err
	}
	for _, step := range plan.Steps {
		if step.Action == ActionInstall && step.ToDir != plan.TargetDir {
			return errors.New("洗版步骤与预览的目标目录不一致")
		}
		sameDir := path.Dir(step.FromPath) == plan.TargetDir ||
			(step.ParentDirID != "" && plan.TargetDirID != "" && step.ParentDirID == plan.TargetDirID)
		if step.Action == ActionRecycle && step.Kind == KindVideo && !sameDir {
			return errors.New("洗版回收视频位于预览目标之外")
		}
		sameDirCI := pathKey(path.Dir(step.FromPath)) == pathKey(plan.TargetDir) ||
			(step.ParentDirID != "" && plan.TargetDirID != "" && step.ParentDirID == plan.TargetDirID)
		if step.Action == ActionKeep && step.Kind == KindVideo && !sameDirCI {
			return errors.New("洗版同目录视频与预览目标不一致")
		}
	}
	return nil
}

// loadIndexedAssetMeta loads pre-stored asset identities from media_files (subtitle/nfo)
// and media_assets (present rows) keyed by normalized pathKey.
func (s *Service) loadIndexedAssetMeta(ctx context.Context, id int64) (map[string]AssetIdentity, error) {
	ms := s.mediaIndex()
	if ms == nil || id <= 0 {
		return nil, nil
	}
	out := make(map[string]AssetIdentity)
	add := func(p, storageID string, size, mtime int64, fp string) error {
		cleaned := cleanPath(p)
		if cleaned == "" {
			return nil
		}
		key := pathKey(cleaned)
		src := AssetIdentity{
			ID:          strings.TrimSpace(storageID),
			Size:        size,
			Mtime:       mtime,
			Fingerprint: contentFingerprint(fp),
		}
		cur := out[key]
		if err := mergeAssetIdentity(&cur, src); err != nil {
			return fmt.Errorf("%s (%s)", err.Error(), cleaned)
		}
		out[key] = cur
		return nil
	}
	files, err := ms.ListMediaFiles(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, row := range files {
		if row.Kind != "subtitle" && row.Kind != "nfo" {
			continue
		}
		if err := add(row.FilePath, row.StorageFileID, row.Size, row.Mtime, row.Fingerprint); err != nil {
			return nil, err
		}
	}
	if as, ok := s.store.(mediaAssetsStore); ok {
		assets, aErr := as.ListMediaAssets(ctx, id)
		if aErr != nil {
			return nil, aErr
		}
		for _, a := range assets {
			if !strings.EqualFold(strings.TrimSpace(a.Status), "present") || cleanPath(a.LocalPath) == "" {
				continue
			}
			if err := add(a.LocalPath, a.CloudFileID, a.Size, a.Mtime, a.Fingerprint); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func (s *Service) verifyIndexedAssets(ctx context.Context, id int64, existing Version, steps []Step) error {
	if id <= 0 || s.mediaIndex() == nil {
		return nil
	}
	dbAssets, err := s.loadIndexedAssetMeta(ctx, id)
	if err != nil {
		return err
	}
	checkMeta := func(st Step, meta AssetIdentity) error {
		if (meta.ID != "" && st.FileID != "" && meta.ID != st.FileID) ||
			(meta.Size > 0 && st.Size > 0 && meta.Size != st.Size) ||
			(meta.Mtime != 0 && st.Mtime != 0 && meta.Mtime != st.Mtime) ||
			(storage.IsContentHash(meta.Fingerprint) && meta.Fingerprint != st.Fingerprint) {
			return fmt.Errorf("旧版附件与索引不一致，请核对 %s", st.FromPath)
		}
		return nil
	}
	for _, st := range steps {
		if st.Action != ActionRecycle || st.Kind != KindAsset {
			continue
		}
		if exMeta, ok := existing.assetMeta(st.FromPath); ok {
			if err := checkMeta(st, exMeta); err != nil {
				return err
			}
		}
		if dbMeta, ok := dbAssets[pathKey(st.FromPath)]; ok {
			if err := checkMeta(st, dbMeta); err != nil {
				return err
			}
		}
	}
	return nil
}

// Check the index independently of file metadata supplied by the UI.
func (s *Service) verifyIndexedFiles(ctx context.Context, id int64, existing Version) error {
	if id == 0 {
		return nil
	}
	files, err := s.mediaIndex().ListMediaFiles(ctx, id)
	if err != nil {
		return err
	}
	byPath := make(map[string]VideoFile, len(existing.Files))
	for _, f := range existing.Files {
		byPath[f.Path] = f
	}
	for _, row := range files {
		if row.Kind != "video" && row.Kind != "strm" {
			continue
		}
		file, ok := byPath[cleanPath(row.FilePath)]
		if !ok || (row.StorageFileID != "" && row.StorageFileID != file.FileID) || (row.Size > 0 && row.Size != file.Size) || (row.Mtime != 0 && row.Mtime != file.Mtime) || (storage.IsContentHash(row.Fingerprint) && row.Fingerprint != file.Fingerprint) {
			return fmt.Errorf("旧版文件与索引不一致，请核对 %s", row.FilePath)
		}
	}
	return nil
}

func (s *Service) verifyManifestBinding(ctx context.Context, m *Manifest, rec *db.ReplacementRecord) error {
	expectedRoot, _ := s.resolveRecycleRoot(Version{Dir: m.TargetDir, DirID: m.TargetDirID, LibraryRootID: m.LibraryRootID}, m.LibraryRoot, m.LibraryRootID)
	if m.Version != 2 || rec.MediaItemID != m.MediaItemID || m.Number != rec.Number || m.TargetDir == "" || m.RecycleDir != rec.RecyclePath || path.Dir(m.RecycleDir) != m.RecycleRoot || m.RecycleRoot != expectedRoot {
		return errors.New("恢复清单缺少原始身份或回收目录已变更，请人工核对")
	}
	if err := s.verifyTarget(ctx, m.MediaItemID, m.Number, m.TargetDir, m.StorageScope); err != nil {
		return err
	}
	for _, move := range m.Moves {
		if move.Action == ActionInstall && move.DestDir != m.TargetDir {
			return errors.New("恢复目标目录不一致")
		}
		if move.Action == ActionRecycle && !strings.HasPrefix(cleanPath(move.DestPath), m.RecycleDir+"/") {
			return errors.New("恢复文件与回收目录不一致")
		}
	}
	return nil
}
