package engine

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// storageInstanceID returns a stable identity of the storage namespace the client operates on.
// local: "local:<real root>", cd2: "cd2:<host:port>", 115: "115:<uid>". Empty when unknown.
func storageInstanceID(cfg config.AppConfig, client storage.Client) string {
	if client != nil {
		if p, ok := client.(storage.InstanceIDProvider); ok {
			if id := strings.TrimSpace(p.StorageInstanceID()); id != "" {
				return id
			}
		}
	}
	backend := strings.ToLower(strings.TrimSpace(cfg.Backend))
	if backend == "" && client != nil {
		backend = strings.ToLower(strings.TrimSpace(client.BackendName()))
	}
	switch backend {
	case config.BackendLocal:
		root := strings.TrimSpace(cfg.LocalRoot)
		if root == "" {
			return ""
		}
		return "local:" + strings.ReplaceAll(root, `\`, "/")
	case config.Backend115:
		cred, err := storage.Parse115Cookie(cfg.Cookies115)
		if err != nil || cred == nil {
			return ""
		}
		uid := cred.UID
		if i := strings.IndexByte(uid, '_'); i > 0 {
			uid = uid[:i]
		}
		return "115:" + uid
	case config.BackendCD2, "":
		target, _ := storage.NormalizeCd2Address(cfg.Cd2Address)
		if target == "" {
			return ""
		}
		return "cd2:" + strings.ToLower(target)
	}
	return backend + ":"
}

// fileIdentity captures the live identity of a storage entry for later verification.
type fileIdentity struct {
	Path        string `json:"path"`
	IsDir       bool   `json:"is_dir,omitempty"`
	Size        int64  `json:"size"`
	Mtime       int64  `json:"mtime"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

var errIdentityNotFound = errors.New("entry not found")

// statEntry looks up a path-based entry by listing its parent directory. Returns errIdentityNotFound when absent.
func statEntry(ctx context.Context, client storage.Client, id string) (storage.Entry, error) {
	if client == nil {
		return storage.Entry{}, errors.New("storage client is nil")
	}
	norm := normalizeReservedID(id, true)
	if norm == "" || norm == "/" {
		return storage.Entry{}, fmt.Errorf("invalid entry id: %q", id)
	}
	parent := path.Dir(norm)
	base := path.Base(norm)
	entries, err := client.ListDir(ctx, parent)
	if err != nil {
		if isNotFoundError(err) {
			return storage.Entry{}, errIdentityNotFound
		}
		return storage.Entry{}, err
	}
	for _, ent := range entries {
		if ent.Name == base || normalizeReservedID(ent.ID, true) == norm {
			return ent, nil
		}
	}
	return storage.Entry{}, errIdentityNotFound
}

// captureFileIdentity stats id and (for files on hash-capable backends) computes the full SHA-256 content hash.
// Only supported for path-based backends; returns ok=false otherwise.
func captureFileIdentity(ctx context.Context, client storage.Client, id string) (fileIdentity, bool) {
	if client == nil || !isPathBasedBackend(client.BackendName()) || strings.TrimSpace(id) == "" {
		return fileIdentity{}, false
	}
	ent, err := statEntry(ctx, client, id)
	if err != nil {
		return fileIdentity{}, false
	}
	ident := fileIdentity{Path: normalizeReservedID(id, true), IsDir: ent.IsDir, Size: ent.Size, Mtime: ent.Mtime}
	if !ent.IsDir {
		ident.Fingerprint = contentHashIfCheap(ctx, client, id)
	}
	return ident, true
}

// contentHashIfCheap computes a full content hash only for local-filesystem-backed clients
// (OSPathResolver); remote backends would require downloading the entire file.
func contentHashIfCheap(ctx context.Context, client storage.Client, id string) string {
	if _, ok := client.(storage.OSPathResolver); !ok {
		return ""
	}
	h, err := storage.ComputeFileSHA256(ctx, client, id)
	if err != nil {
		return ""
	}
	return h
}

// verifyFileIdentity checks that the live entry at want.Path still matches the recorded identity.
// Fingerprint is compared only when recorded. Returns a descriptive error on mismatch.
func verifyFileIdentity(ctx context.Context, client storage.Client, id string, want fileIdentity) error {
	ent, err := statEntry(ctx, client, id)
	if err != nil {
		return err
	}
	if ent.IsDir != want.IsDir {
		if ent.IsDir {
			return fmt.Errorf("目标 %s 已被替换为目录，拒绝操作", id)
		}
		return fmt.Errorf("目标 %s 已不再是目录，拒绝操作", id)
	}
	if ent.IsDir {
		return nil
	}
	if ent.Size != want.Size {
		return fmt.Errorf("目标 %s 大小已变化 (%d -> %d)，拒绝操作", id, want.Size, ent.Size)
	}
	if want.Mtime != 0 && ent.Mtime != want.Mtime {
		return fmt.Errorf("目标 %s 修改时间已变化，拒绝操作", id)
	}
	if storage.IsContentHash(want.Fingerprint) {
		got, hErr := storage.ComputeFileSHA256(ctx, client, id)
		if hErr != nil {
			return fmt.Errorf("目标 %s 无法校验内容哈希: %w", id, hErr)
		}
		if got != want.Fingerprint {
			return fmt.Errorf("目标 %s 内容哈希已变化，拒绝操作", id)
		}
	}
	return nil
}
