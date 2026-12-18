package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// A transfer references either a media file or a tracked asset. Sidecars are
// never inferred from everything that happens to be present in a directory.
type workTransfer struct {
	srcParent          string
	src                fileIdentity
	dstParent, dstName string
	extra              bool
	copyOnly           bool
	file               *db.MediaFile
	asset              *db.MediaAsset
	local              *storage.LocalClient
	actionID           int64
}

func isSharedArtworkAsset(kind, name string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "poster", "thumb", "fanart":
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "poster.jpg", "poster.jpeg", "poster.png",
		"thumb.jpg", "thumb.jpeg", "thumb.png",
		"fanart.jpg", "fanart.jpeg", "fanart.png":
		return true
	}
	return false
}

func (s *Service) planSidecars(ctx context.Context, ic *itemContext, entries []storage.Entry, assets []db.MediaAsset, multiWork bool, stems map[string]bool) ([]workTransfer, []string, error) {
	var plans []workTransfer
	var warnings []string
	var extraID string
	for _, entry := range entries {
		if entry.IsDir && strings.EqualFold(entry.Name, "extrafanart") {
			extraID = entry.ID
			break
		}
	}
	for i := range assets {
		a := &assets[i]
		if a.Kind == "subtitle" || a.Status != "present" {
			continue
		}
		if a.Kind == "nfo" && (a.SourceURL == "local_strm" || a.SourceURL == "metadata_dir") {
			continue
		}
		extra := a.Kind == "extrafanart"
		name := path.Base(cleanSlash(a.LocalPath))
		owned := isOwnedItemSidecar(name, ic.item, stems)
		copyShared := false
		if multiWork && (!owned || extra) {
			if !extra && isSharedArtworkAsset(a.Kind, name) {
				copyShared = true
			} else {
				continue
			}
		}
		if !extra && !owned && !isSidecarAssetName(name) {
			continue
		}
		if refs, err := s.db.CountMediaAssetReferences(ctx, a.LocalPath, ic.item.ID); err != nil {
			return nil, nil, err
		} else if refs > 0 {
			if !extra && isSharedArtworkAsset(a.Kind, name) {
				copyShared = true
			} else {
				continue
			}
		}
		if copyShared {
			if _, canCopy := ic.client.(storage.FileCopyClient); !canCopy {
				warnings = append(warnings, fmt.Sprintf("共享图片 %s 在当前存储不支持复制，已保留在原目录", name))
				continue
			}
		}
		parent := ic.item.TargetDirID
		if extra {
			parent = extraID
		}
		if parent == "" || a.CloudFileID == "" || a.Mtime <= 0 || isLocalStorage(ic.client) && !storage.IsContentHash(a.Fingerprint) {
			warnings = append(warnings, fmt.Sprintf("附件 %s 缺少原始身份，已保留在原处，请重新扫描", name))
			continue
		}
		plans = append(plans, workTransfer{srcParent: parent, src: fileIdentity{name, a.CloudFileID, a.Size, a.Mtime, a.Fingerprint}, dstName: name, asset: a, extra: extra, copyOnly: copyShared})
	}
	return plans, warnings, nil
}

func resolveWorkDestination(ctx context.Context, ic *itemContext, mode, base, rel string, pacer *storage.Pacer) (string, error) {
	if mode == config.OrganizeModeInplace {
		return ic.item.TargetDirID, nil
	}
	root, err := ic.client.ResolveDir(ctx, base)
	if err != nil {
		return "", err
	}
	if ic.client.BackendName() == config.BackendLocal {
		// Use one EnsureDir call so dry-run can simulate a missing base and all its children.
		return storage.EnsureDir(ctx, ic.client, "/", joinSlash(root, rel), pacer)
	}
	return storage.EnsureDir(ctx, ic.client, root, rel, pacer)
}

func checkTransferTarget(ctx context.Context, client storage.Client, parent, name, exceptID string, dry bool) error {
	if dry && strings.HasPrefix(parent, "dry-run:") {
		return nil
	}
	entries, err := client.ListDir(ctx, parent)
	if err != nil {
		if dry && (errors.Is(err, os.ErrNotExist) || strings.Contains(strings.ToLower(err.Error()), "not found")) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		if exceptID != "" && entry.ID == exceptID {
			continue
		}
		if strings.EqualFold(entry.Name, name) {
			return fmt.Errorf("%w: %s", storage.ErrAlreadyExists, name)
		}
	}
	return nil
}

func isMoveMode(mode string) bool {
	return mode == config.OrganizeModeMove || mode == config.OrganizeModeReorganize || mode == config.OrganizeModeInplace
}

// Reserve both final names and the temporary names used between Move and
// Rename. A collision on any part aborts the group before the first transfer.
func preflightWork(ctx context.Context, client storage.Client, work []workTransfer, mode, dest string, pacer *storage.Pacer) error {
	var extra string
	reserved := map[string]bool{}
	for i := range work {
		op := &work[i]
		op.dstParent = dest
		if op.extra {
			if extra == "" {
				var err error
				extra, err = storage.EnsureDir(ctx, client, dest, "extrafanart", pacer)
				if err != nil {
					if !pacer.DryRun || !errors.Is(err, os.ErrNotExist) {
						return err
					}
					extra = joinSlash(dest, "extrafanart")
				}
			}
			op.dstParent = extra
		}
		names := []string{op.dstName}
		exceptID := ""
		if op.dstParent == op.srcParent {
			exceptID = op.src.id
		} else if isMoveMode(mode) && !op.copyOnly && !strings.EqualFold(op.src.name, op.dstName) {
			names = append(names, op.src.name)
		}
		for _, name := range names {
			key := strings.ToLower(joinSlash(op.dstParent, name))
			if reserved[key] {
				return fmt.Errorf("%w: %s", storage.ErrAlreadyExists, name)
			}
			reserved[key] = true
			if err := checkTransferTarget(ctx, client, op.dstParent, name, exceptID, pacer.DryRun); err != nil {
				return err
			}
		}
	}
	return nil
}

// Each completed mutation contributes an inverse, including the temporary
// move before a rename. Rollback rechecks the affected objects independently.
type undoTransfer func(context.Context) error

func relocatedID(id, parent, name string) string {
	if strings.HasPrefix(id, "/") {
		return joinSlash(parent, name)
	}
	return id
}

func verifyCreatedCopyIdentity(ctx context.Context, client storage.Client, parent string, f *fileIdentity) error {
	entries, err := client.ListDir(ctx, parent)
	if err != nil {
		return err
	}
	for _, live := range entries {
		if live.IsDir || live.Name != f.name || live.ID != f.id {
			continue
		}
		if live.Size != f.size {
			return fmt.Errorf("%w: %s size mismatch", ErrIdentityConflict, f.name)
		}
		if isLocalStorage(client) || f.fp != "" {
			if !storage.IsContentHash(f.fp) {
				return fmt.Errorf("%w: %s 缺少整文件哈希", ErrIdentityConflict, f.name)
			}
			actual, err := storage.ComputeFileSHA256(ctx, client, live.ID)
			if err != nil {
				return fmt.Errorf("%w: %s fingerprint check failed: %v", ErrIdentityConflict, f.name, err)
			}
			if !strings.EqualFold(actual, f.fp) {
				return fmt.Errorf("%w: %s fingerprint mismatch", ErrIdentityConflict, f.name)
			}
		}
		return nil
	}
	return fmt.Errorf("%w: %s 已移动或缺失", ErrIdentityConflict, f.name)
}

func (op workTransfer) apply(ctx context.Context, client storage.Client, mode string, pacer *storage.Pacer, undo *[]undoTransfer) (fileIdentity, error) {
	current := op.src
	if op.srcParent == op.dstParent && current.name == op.dstName {
		return current, nil
	}
	effectiveMode := mode
	if op.copyOnly {
		effectiveMode = config.OrganizeModeCopy
	}
	spendAndVerify := func(parent, name string) error {
		if err := pacer.Act(ctx, "重整文件 "+current.name); err != nil {
			return err
		}
		except := ""
		if parent == op.dstParent {
			except = current.id
		}
		if err := checkTransferTarget(ctx, client, op.dstParent, name, except, false); err != nil {
			return err
		}
		_, err := current.verify(ctx, client, parent)
		return err
	}
	if !isMoveMode(effectiveMode) {
		if err := spendAndVerify(op.srcParent, op.dstName); err != nil {
			return current, err
		}
		var id string
		var err error
		if effectiveMode == config.OrganizeModeCopy {
			id, err = client.(storage.FileCopyClient).CopyFile(ctx, current.id, op.dstParent, op.dstName, nil)
		} else {
			link := storage.LinkHard
			if effectiveMode == config.OrganizeModeSymlink {
				link = storage.LinkSoft
			}
			id, err = client.(storage.FileLinkClient).LinkFile(ctx, current.id, op.dstParent, op.dstName, link, nil)
		}
		if err != nil {
			return current, err
		}
		if strings.TrimSpace(id) == "" {
			return current, fmt.Errorf("创建副本 %s 失败: 返回空文件 ID", op.dstName)
		}
		created := &fileIdentity{
			name: op.dstName,
			id:   id,
			size: current.size,
			fp:   current.fp,
		}
		// Register copy/link cleanup BEFORE ListDir readback so transient ListDir failures
		// roll back the newly created copy cleanly without stranding duplicates.
		*undo = append(*undo, func(ctx context.Context) error {
			return storage.DeleteFileChecked(ctx, client, created.id, nil, "撤销重整副本", func() error {
				if created.mtime > 0 {
					_, err := created.verify(ctx, client, op.dstParent)
					return err
				}
				return verifyCreatedCopyIdentity(ctx, client, op.dstParent, created)
			})
		})
		current.id, current.name = id, op.dstName
		// A copy or symlink can have its own modification time. Its bytes must match.
		entries, err := client.ListDir(ctx, op.dstParent)
		if err != nil {
			return current, fmt.Errorf("已创建 %s，读取新文件失败，请人工核对: %w", id, err)
		}
		for _, e := range entries {
			if e.ID == id && !e.IsDir {
				current.mtime = e.Mtime
				created.mtime = e.Mtime
				break
			}
		}
		return current, nil
	}
	if op.srcParent != op.dstParent {
		if err := spendAndVerify(op.srcParent, current.name); err != nil {
			return current, err
		}
		if err := client.Move(ctx, current.id, op.dstParent, nil); err != nil {
			return current, err
		}
		current.id = relocatedID(current.id, op.dstParent, current.name)
		moved := current
		*undo = append(*undo, func(ctx context.Context) error {
			if err := checkTransferTarget(ctx, client, op.srcParent, moved.name, "", false); err != nil {
				return err
			}
			if _, err := moved.verify(ctx, client, op.dstParent); err != nil {
				return err
			}
			return client.Move(ctx, moved.id, op.srcParent, nil)
		})
	}
	if current.name != op.dstName {
		if err := spendAndVerify(op.dstParent, op.dstName); err != nil {
			return current, err
		}
		if err := client.Rename(ctx, current.id, op.dstName, nil); err != nil {
			return current, err
		}
		current.name = op.dstName
		current.id = relocatedID(current.id, op.dstParent, op.dstName)
		*undo = append(*undo, func(ctx context.Context) error {
			if err := checkTransferTarget(ctx, client, op.dstParent, op.src.name, current.id, false); err != nil {
				return err
			}
			if _, err := current.verify(ctx, client, op.dstParent); err != nil {
				return err
			}
			return client.Rename(ctx, current.id, op.src.name, nil)
		})
	}
	return current, nil
}

func (s *Service) applyWork(ctx context.Context, prevRootID int64, ic *itemContext, work []workTransfer, assets []db.MediaAsset, mode string, pacer *storage.Pacer) (err error) {
	var undo []undoTransfer
	defer func() {
		if err == nil {
			return
		}
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		for i := len(undo) - 1; i >= 0; i-- {
			if undoErr := undo[i](rollbackCtx); undoErr != nil {
				err = errors.Join(err, fmt.Errorf("撤销重整失败，请核对文件: %w", undoErr))
			}
		}
	}()
	var files []db.MediaFile
	ic.item.PrimaryFileID = ""
	var subtitles []db.MediaAsset
	var moves []db.ArtifactMove
	for _, op := range work {
		client := ic.client
		if op.local != nil {
			client = op.local
		}
		current, err := op.apply(ctx, client, mode, pacer, &undo)
		if err != nil {
			return err
		}
		if _, err := current.verify(ctx, client, op.dstParent); err != nil {
			return err
		}
		if op.local != nil {
			moves = append(moves, db.ArtifactMove{ActionID: op.actionID, From: op.src.id, To: current.id})
			continue
		}
		parent := ic.item.TargetDir
		if op.extra {
			parent = joinSlash(parent, "extrafanart")
		}
		target := joinSlash(parent, current.name)
		if op.file != nil {
			f := *op.file
			f.FileName, f.FilePath, f.StorageFileID, f.Mtime = current.name, target, current.id, current.mtime
			files = append(files, f)
			if f.Kind == "subtitle" {
				a := db.MediaAsset{Kind: "subtitle", AssetKey: current.name, Status: "present"}
				for _, old := range assets {
					if old.Kind == "subtitle" && old.AssetKey == op.src.name {
						a = old
						break
					}
				}
				a.AssetKey, a.LocalPath, a.CloudFileID = current.name, target, current.id
				a.Mtime, a.Size, a.Fingerprint = current.mtime, current.size, current.fp
				subtitles = append(subtitles, a)
			} else if ic.item.PrimaryFileID == "" || f.Part == 1 {
				ic.item.PrimaryFileID = current.id
			}
		}
		if op.asset != nil {
			op.asset.LocalPath, op.asset.CloudFileID, op.asset.Mtime = target, current.id, current.mtime
		}
	}
	ic.item.ItemKey = db.CanonicalMediaItemKeyForScope(ic.item.StorageScope, ic.item.TargetDir, workKeyForReorganizedItem(ic.item, files))
	return s.db.SaveLibraryIndexTransfer(ctx, prevRootID, ic.root, ic.item, files, append(assets, subtitles...), moves)
}

// A configured STRM directory may contain user-owned files. Only relocate
// files with matching creation records, original roots and exact contents.
func (s *Service) planLocalArtifacts(ctx context.Context, ic *itemContext, targetCatID, targetCloudDir, newDir string, pacer *storage.Pacer, out *ReorganizeResult) ([]workTransfer, error) {
	root, srcRelDir := resolveLibraryLocalStrm(ic.cfg, ic.item.CategoryID, ic.item.TargetDir, ic.relDir)
	_, dstRelDir := resolveLibraryLocalStrm(ic.cfg, targetCatID, targetCloudDir, newDir)
	if !ic.cfg.Strm.Enabled {
		root = ic.cfg.Cover.LocalStrmRoot
		srcRelDir = ic.relDir
		dstRelDir = newDir
	}
	if root == "" {
		return nil, nil
	}
	client, err := storage.NewLocalClient(root)
	if err != nil {
		out.Warnings = append(out.Warnings, "本地 STRM 根不可用，附件已保留在原处")
		return nil, nil
	}
	source := path.Join("/", srcRelDir)
	dest := path.Join("/", dstRelDir)
	if source == "/" || dest == source || client.StorageInstanceID() == ic.item.StorageScope {
		return nil, nil
	}
	var actions []db.RunAction
	if ic.item.HistoryID > 0 {
		h, err := s.db.GetHistory(ctx, ic.item.HistoryID)
		if err != nil && !isNoRows(err) {
			return nil, err
		}
		if h != nil {
			actions, err = s.db.ListRunActions(ctx, h.RunID)
			if err != nil {
				return nil, err
			}
		}
	}
	var plans []workTransfer
	known := map[string]bool{}
	for _, a := range actions {
		if a.HistoryID != ic.item.HistoryID || a.ActionType != "artifact" || a.Status != "applied" || !strings.HasPrefix(a.DstID, source+"/") || path.Clean(a.DstID) != a.DstID {
			continue
		}
		var record struct {
			Scope       string `json:"storage_instance_id"`
			Local       string `json:"artifact_scope"`
			Created     bool   `json:"recorded_creation"`
			Fingerprint string `json:"fingerprint"`
			Size        int64  `json:"size"`
		}
		if json.Unmarshal([]byte(a.MetaJSON), &record) != nil || record.Local == "" {
			continue
		}
		if record.Local != client.StorageInstanceID() || record.Scope != ic.item.StorageScope || !record.Created || !storage.IsContentHash(record.Fingerprint) {
			out.Warnings = append(out.Warnings, fmt.Sprintf("本地 STRM 附件 %s 的存储或创建记录不匹配，已保留", a.DstID))
			continue
		}
		parent, name := path.Dir(a.DstID), path.Base(a.DstID)
		entries, err := client.ListDir(ctx, parent)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		src := fileIdentity{name: name, id: a.DstID, size: record.Size, fp: record.Fingerprint}
		for _, e := range entries {
			if e.ID == a.DstID {
				src.mtime = e.Mtime
				break
			}
		}
		if _, err := src.verify(ctx, client, parent); err != nil {
			out.Warnings = append(out.Warnings, fmt.Sprintf("本地 STRM 附件 %s 已缺失或内容有变，跳过移动", a.DstID))
			continue
		}
		destParent, err := storage.EnsureDir(ctx, client, "/", path.Join(dest, strings.TrimPrefix(parent, source)), pacer)
		if err != nil {
			return nil, err
		}
		if err := checkTransferTarget(ctx, client, destParent, name, "", pacer.DryRun); err != nil {
			return nil, err
		}
		known[a.DstID] = true
		out.Operations = append(out.Operations, fmt.Sprintf("本地 STRM 附件 %s -> %s", a.DstID, destParent))
		plans = append(plans, workTransfer{local: client, actionID: a.ID, src: src, srcParent: parent, dstParent: destParent, dstName: name})
	}
	if entries, err := client.ListDir(ctx, source); err == nil {
		for _, e := range entries {
			if !e.IsDir && !known[e.ID] {
				out.Warnings = append(out.Warnings, fmt.Sprintf("本地 STRM 文件 %s 无可核验的创建记录，已保留在原处", e.ID))
			}
		}
	}
	return plans, nil
}
