package engine

import (
	"context"
	"errors"
	"fmt"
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
	var parents map[string]string
	if !byPath && len(c.files) > 0 {
		parents = mapSubtreeFileParents(ctx, client, root, reserved, false)
	}
	for _, file := range c.files {
		if file.IsDir || file.ID == "" {
			return fmt.Errorf("清理计划包含无效文件 %q", file.Name)
		}
		err := storage.DeleteFileChecked(ctx, client, file.ID, pacer, label+file.Name, func() error {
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
		if err != nil {
			return err
		}
	}
	if removeRoot {
		return deleteEmptySourceDirs(ctx, client, pacer, root, reserved, byPath, 0)
	}
	return nil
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
