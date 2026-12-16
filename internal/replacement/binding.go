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
	if item.StorageScope != scope || cleanPath(item.TargetDir) != target || (item.Number != "" && !metadata.SameNumber(item.Number, number)) {
		return errors.New("洗版作品的存储、目录或番号已变更，请重新核对")
	}
	return nil
}

func (s *Service) verifyPlanBinding(ctx context.Context, plan *Plan, itemID int64) error {
	if plan.MediaItemID != itemID || plan.TargetDir == "" || plan.TargetDir != plan.Existing.Dir || plan.RecycleRoot != s.recycleRoot(plan.Existing, plan.LibraryRoot) {
		return errors.New("洗版计划的作品、目标或回收目录已变更，请重新预览")
	}
	if err := s.verifyTarget(ctx, itemID, plan.Number, plan.TargetDir, plan.StorageScope); err != nil {
		return err
	}
	if err := s.verifyIndexedFiles(ctx, itemID, plan.Existing); err != nil {
		return err
	}
	for _, step := range plan.Steps {
		if step.Action == ActionInstall && step.ToDir != plan.TargetDir {
			return errors.New("洗版步骤与预览的目标目录不一致")
		}
		if step.Action == ActionRecycle && step.Kind == KindVideo && path.Dir(step.FromPath) != plan.TargetDir {
			return errors.New("洗版回收视频位于预览目标之外")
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
	if m.Version != 2 || rec.MediaItemID != m.MediaItemID || m.Number != rec.Number || m.TargetDir == "" || m.RecycleDir != rec.RecyclePath || path.Dir(m.RecycleDir) != m.RecycleRoot || m.RecycleRoot != s.recycleRoot(Version{Dir: m.TargetDir}, m.LibraryRoot) {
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
