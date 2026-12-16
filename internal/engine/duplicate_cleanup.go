package engine

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// A media item can contain files from several histories. Only the original
// actions of this history can authorize removing a particular version.
type duplicateVersion struct {
	item  *db.HistoryItem
	files []duplicateVideo
}

type duplicateVideo struct {
	fileIdentity
	name string
}

func (e *Engine) planDuplicateVersion(ctx context.Context, client storage.Client, scope string, item *db.HistoryItem) (duplicateVersion, error) {
	version := duplicateVersion{item: item}
	if scope == "" || item.Action != "ingested" || item.DryRun || item.TargetDirID == "" || item.PrimaryFileID == "" {
		return version, errors.New("缺少有效的入库记录或存储身份")
	}
	actions, err := e.db.ListRunActions(ctx, item.RunID)
	if err != nil {
		return version, err
	}
	want := map[string]runActionMeta{}
	for _, a := range actions {
		if a.HistoryID != item.ID || a.Status != "applied" {
			continue
		}
		switch a.ActionType {
		case "move", "copy", "hardlink", "symlink", "rename":
			m, ok, err := parseRunActionMeta(a.MetaJSON)
			if err != nil {
				return version, err
			}
			if !ok || !m.IdentityCaptured || m.IsDir || m.StorageInstanceID != scope {
				return version, fmt.Errorf("%s 缺少原始身份或存储已更改", a.DstID)
			}
			want[a.DstID] = m
		}
	}
	entries, err := client.ListDir(ctx, item.TargetDirID)
	if err != nil {
		return version, err
	}
	live := map[string]storage.Entry{}
	for _, ent := range entries {
		if !ent.IsDir {
			live[ent.Name] = ent
		}
	}
	primaryIndex := -1
	for _, name := range item.KeptFiles {
		if !cleaner.IsVideo(name) && !strings.EqualFold(path.Ext(name), ".strm") {
			continue
		}
		ent, found := live[name]
		m, ok := want[ent.ID]
		if !found || !ok || ent.ID == "" {
			return version, fmt.Errorf("%s 缺少原始文件凭据，请人工核对", name)
		}
		if isPathBasedBackend(client.BackendName()) {
			if ent.ID != joinBackendChildPath(item.TargetDirID, name) || m.Size <= 0 || (m.Mtime == 0 && !storage.IsContentHash(m.Fingerprint)) {
				return version, fmt.Errorf("%s 文件身份不完整", name)
			}
			if _, local := client.(storage.OSPathResolver); local && !storage.IsContentHash(m.Fingerprint) {
				return version, fmt.Errorf("%s 缺少原始内容哈希", name)
			}
		} else if m.OpaqueID != ent.ID {
			return version, fmt.Errorf("%s 原始文件 ID 不匹配", name)
		}
		if ent.ID == item.PrimaryFileID {
			primaryIndex = len(version.files)
		}
		version.files = append(version.files, duplicateVideo{fileIdentity: m.identity(ent.ID), name: name})
	}
	if primaryIndex < 0 {
		return version, errors.New("无法核对原始主文件，请人工确认")
	}
	// Leave the primary in place until the other parts have been removed.
	last := len(version.files) - 1
	version.files[primaryIndex], version.files[last] = version.files[last], version.files[primaryIndex]
	return version, version.verify(ctx, client)
}

func (v duplicateVersion) verify(ctx context.Context, client storage.Client) error {
	for _, f := range v.files {
		if err := v.verifyFile(ctx, client, f); err != nil {
			return err
		}
	}
	return nil
}

func (v duplicateVersion) verifyFile(ctx context.Context, client storage.Client, f duplicateVideo) error {
	if isPathBasedBackend(client.BackendName()) {
		return verifyFileIdentity(ctx, client, f.Path, f.fileIdentity)
	}
	entries, err := client.ListDir(ctx, v.item.TargetDirID)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if !ent.IsDir && ent.ID == f.Path && ent.Name == f.name {
			return nil
		}
	}
	return fmt.Errorf("%s 已离开原目录", f.Path)
}

func (e *Engine) deleteDuplicateVersion(ctx context.Context, client storage.Client, pacer *storage.Pacer, scope string, v duplicateVersion, kept []duplicateVersion) error {
	if len(kept) == 0 {
		return errors.New("至少需要一个可核对的保留版本")
	}
	var survivor *db.HistoryItem
	for _, k := range kept {
		if k.item.TargetDirID == v.item.TargetDirID {
			survivor = k.item
		}
		for _, f := range v.files {
			for _, preserved := range k.files {
				if f.Path == preserved.Path {
					return fmt.Errorf("%s 也由保留版本使用", f.Path)
				}
			}
		}
	}
	removed := make(map[string]string, len(v.files))
	for _, file := range v.files {
		err := storage.DeleteFileChecked(ctx, client, file.Path, pacer, "清理重复版本视频: "+file.Path, func() error {
			for _, k := range kept {
				if err := k.verify(ctx, client); err != nil {
					return fmt.Errorf("保留版本 #%d 已变化: %w", k.item.ID, err)
				}
			}
			return v.verifyFile(ctx, client, file)
		})
		if err != nil {
			if len(removed) > 0 {
				return errors.Join(err, e.db.FinishDuplicateCleanup(context.WithoutCancel(ctx), scope, v.item, removed, survivor))
			}
			return err
		}
		removed[file.name] = file.Path
	}
	return e.db.FinishDuplicateCleanup(context.WithoutCancel(ctx), scope, v.item, removed, survivor)
}
