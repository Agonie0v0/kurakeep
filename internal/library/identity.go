package library

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

var ErrIdentityConflict = errors.New("文件身份冲突，请人工核对")

type fileIdentity struct {
	name, id    string
	size, mtime int64
	fp          string
}

func indexedIdentity(f db.MediaFile) fileIdentity {
	return fileIdentity{f.FileName, f.StorageFileID, f.Size, f.Mtime, f.Fingerprint}
}

func isLocalStorage(client storage.Client) bool {
	_, ok := client.(storage.OSPathResolver)
	return ok || strings.EqualFold(client.BackendName(), config.BackendLocal)
}

// verify always re-lists the source directory. For local storage a path is
// reusable, so require a whole-file digest as well as the directory entry.
func (f fileIdentity) verify(ctx context.Context, client storage.Client, parent string) (storage.Entry, error) {
	entries, err := client.ListDir(ctx, parent)
	if err != nil {
		return storage.Entry{}, err
	}
	for _, live := range entries {
		if live.IsDir || live.Name != f.name {
			continue
		}
		if live.ID == "" || live.ID != f.id || live.Size != f.size || f.mtime <= 0 || live.Mtime != f.mtime {
			return live, fmt.Errorf("%w: %s id/size/mtime mismatch", ErrIdentityConflict, f.name)
		}
		if isLocalStorage(client) || f.fp != "" {
			if !storage.IsContentHash(f.fp) {
				return live, fmt.Errorf("%w: %s 缺少整文件哈希，请先手动扫描", ErrIdentityConflict, f.name)
			}
			actual, err := storage.ComputeFileSHA256(ctx, client, live.ID)
			if err != nil {
				return live, fmt.Errorf("%w: %s fingerprint check failed: %v", ErrIdentityConflict, f.name, err)
			}
			if !strings.EqualFold(actual, f.fp) {
				return live, fmt.Errorf("%w: %s fingerprint mismatch", ErrIdentityConflict, f.name)
			}
		}
		return live, nil
	}
	return storage.Entry{}, fmt.Errorf("%w: %s 已移动或缺失", ErrIdentityConflict, f.name)
}
