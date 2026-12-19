package engine

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// Snapshot the entire deletion set before the first paced operation. Directory
// listings during cleanup can disqualify an entry, but never add one.
type sourceCleanup struct {
	files  []storage.Entry
	hashes map[string]string
}

func prepareSourceCleanup(ctx context.Context, client storage.Client, files []storage.Entry) sourceCleanup {
	c := sourceCleanup{files: files}
	if _, local := client.(storage.OSPathResolver); local && len(files) > 0 {
		c.hashes = make(map[string]string, len(files))
		for _, f := range files {
			if !f.IsDir {
				c.hashes[f.ID] = contentHashIfCheap(ctx, client, f.ID)
			}
		}
	}
	return c
}

func (c sourceCleanup) requireHashes(approved map[string]string) {
	if c.hashes == nil || approved == nil {
		return
	}
	for _, f := range c.files {
		h, ok := approved[f.ID]
		if !ok {
			h = approved[strings.TrimSpace(f.ID)]
		}
		c.hashes[f.ID] = h
	}
}

func (c sourceCleanup) execute(ctx context.Context, client storage.Client, pacer *storage.Pacer, root string, reserved map[string]struct{}, removeRoot bool, label string) error {
	byPath := isPathBasedBackend(client.BackendName())
	_, isLocal := client.(storage.OSPathResolver)
	var parents map[string]string
	if !byPath && len(c.files) > 0 {
		parents = mapSubtreeFileParents(ctx, client, root, reserved, false)
	}

	deleteOneChecked := func(file storage.Entry) error {
		return storage.DeleteFileChecked(ctx, client, file.ID, pacer, label+file.Name, func() error {
			if byPath {
				hash := c.hashes[file.ID]
				if c.hashes != nil && !storage.IsContentHash(hash) {
					return fmt.Errorf("文件 %s 缺少原始内容校验，已保留", file.Name)
				}
				return verifyFileIdentity(ctx, client, file.ID, fileIdentity{Path: file.ID, Size: file.Size, Mtime: file.Mtime, Fingerprint: hash})
			}
			parent, ok := parents[file.ID]
			if !ok {
				return fmt.Errorf("文件 %s 已离开原目录，跳过清理", file.Name)
			}
			live, err := client.ListDir(ctx, parent)
			if err != nil {
				return err
			}
			for _, entry := range live {
				if entry == file {
					return nil
				}
			}
			return fmt.Errorf("文件 %s 身份已变化，跳过清理", file.Name)
		})
	}

	if c.hashes != nil || isLocal {
		for _, file := range c.files {
			if file.IsDir || file.ID == "" {
				return fmt.Errorf("清理计划包含无效文件 %q", file.Name)
			}
			if err := deleteOneChecked(file); err != nil {
				return err
			}
		}
	} else if len(c.files) > 0 {
		var parentOrder []string
		groups := make(map[string][]storage.Entry)
		var fallbackSingle []storage.Entry

		for _, file := range c.files {
			if file.IsDir || file.ID == "" {
				return fmt.Errorf("清理计划包含无效文件 %q", file.Name)
			}
			var parent string
			if byPath {
				norm := normalizeReservedID(file.ID, true)
				if norm == "" || norm == "/" {
					return fmt.Errorf("清理计划包含无效路径 %q", file.ID)
				}
				parent = path.Dir(norm)
			} else {
				p, ok := parents[file.ID]
				if !ok {
					return fmt.Errorf("文件 %s 已离开原目录，跳过清理", file.Name)
				}
				parent = p
			}
			if parent == "" {
				fallbackSingle = append(fallbackSingle, file)
				continue
			}
			if _, exists := groups[parent]; !exists {
				parentOrder = append(parentOrder, parent)
			}
			groups[parent] = append(groups[parent], file)
		}

		for _, parent := range parentOrder {
			group := groups[parent]
			if len(group) == 1 {
				if err := deleteOneChecked(group[0]); err != nil {
					return err
				}
				continue
			}
			batchLabel := fmt.Sprintf("%s%d 个文件", label, len(group))
			if err := pacer.Act(ctx, batchLabel); err != nil {
				return err
			}
			if pacer != nil && pacer.DryRun {
				continue
			}
			live, err := client.ListDir(ctx, parent)
			if err != nil {
				return err
			}
			ids := make([]string, 0, len(group))
			seenIDs := make(map[string]struct{}, len(group))
			for _, file := range group {
				if err := verifyCloudBatchEntry(file, live, byPath); err != nil {
					return err
				}
				if _, dup := seenIDs[file.ID]; dup {
					continue
				}
				seenIDs[file.ID] = struct{}{}
				ids = append(ids, file.ID)
			}
			if err := client.Delete(ctx, ids, nil, batchLabel); err != nil {
				return err
			}
		}

		for _, file := range fallbackSingle {
			if err := deleteOneChecked(file); err != nil {
				return err
			}
		}
	}

	if removeRoot {
		return deleteEmptySourceDirs(ctx, client, pacer, root, reserved, byPath, 0)
	}
	return nil
}

func verifyCloudBatchEntry(want storage.Entry, live []storage.Entry, byPath bool) error {
	if want.ID == "" || want.ID == "/" || want.ID == "0" {
		return fmt.Errorf("拒绝清理无效或根目录目标 %q", want.Name)
	}
	wantNorm := ""
	if byPath {
		wantNorm = normalizeReservedID(want.ID, true)
	}
	for _, entry := range live {
		matched := false
		if byPath {
			if entry.Name == want.Name || (wantNorm != "" && normalizeReservedID(entry.ID, true) == wantNorm) {
				matched = true
			}
		} else if entry.ID == want.ID {
			matched = true
		}
		if !matched {
			continue
		}
		if entry.IsDir {
			return fmt.Errorf("目标 %s 已被替换为目录，拒绝清理", want.Name)
		}
		if entry.Name != want.Name {
			return fmt.Errorf("文件 %s 名称已变化 (%s)，跳过清理", want.Name, entry.Name)
		}
		if entry.Size != want.Size {
			return fmt.Errorf("文件 %s 大小已变化 (%d -> %d)，跳过清理", want.Name, want.Size, entry.Size)
		}
		if entry.Mtime != want.Mtime {
			return fmt.Errorf("文件 %s 修改时间已变化 (%d -> %d)，跳过清理", want.Name, want.Mtime, entry.Mtime)
		}
		return nil
	}
	return fmt.Errorf("文件 %s 已不存在或身份已变化，跳过清理", want.Name)
}

// Never emulate rmdir with a list followed by a recursive delete. A downloader
// may create a file during the backend's operation delay.
func deleteEmptySourceDirs(ctx context.Context, client storage.Client, pacer *storage.Pacer, dir string, reserved map[string]struct{}, byPath bool, depth int) error {
	sd, ok := client.(storage.SafeDeleteClient)
	if !ok || dir == "" || dir == "/" || depth > storage.DefaultMaxCollectDepth || isReservedDirEntry(dir, true, reserved, byPath) {
		return nil
	}
	children, err := client.ListDir(ctx, dir)
	if err != nil {
		if isNotFoundError(err) {
			return nil
		}
		return err
	}
	for _, child := range children {
		if !child.IsDir || isReservedDirEntry(child.ID, true, reserved, byPath) {
			return nil
		}
		if err := deleteEmptySourceDirs(ctx, client, pacer, child.ID, reserved, byPath, depth+1); err != nil {
			return err
		}
	}
	err = sd.DeleteEmptyDir(ctx, dir, pacer, "清理空源目录: "+dir)
	if err != nil && (errors.Is(err, storage.ErrDirNotEmpty) || errors.Is(err, storage.ErrNotDirectory) || isNotFoundError(err)) {
		return nil
	}
	return err
}
