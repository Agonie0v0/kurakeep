package cover

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// Artifact describes bytes successfully created by this delivery. LocalScope
// identifies a separate STRM/metadata store. Empty denotes the media backend.
type Artifact struct {
	LocalScope, ID, Fingerprint string
	Size                        int64
}

type artifactLog struct {
	mu      sync.Mutex
	created []Artifact
}
type artifactLogKey struct{}

func TrackArtifacts(ctx context.Context) context.Context {
	return context.WithValue(ctx, artifactLogKey{}, &artifactLog{})
}

func CreatedArtifacts(ctx context.Context) []Artifact {
	log, ok := ctx.Value(artifactLogKey{}).(*artifactLog)
	if !ok {
		return nil
	}
	log.mu.Lock()
	defer log.mu.Unlock()
	return append([]Artifact(nil), log.created...)
}

func recordArtifact(ctx context.Context, scope, id string, data []byte) {
	if ctx == nil || id == "" {
		return
	}
	log, ok := ctx.Value(artifactLogKey{}).(*artifactLog)
	if !ok {
		return
	}
	a := Artifact{LocalScope: scope, ID: id, Size: int64(len(data)), Fingerprint: fmt.Sprintf("%s%x", storage.ContentHashPrefix, sha256.Sum256(data))}
	log.mu.Lock()
	log.created = append(log.created, a)
	log.mu.Unlock()
}

// RecordLocalArtifact records a newly created file at targetPath under root into the
// active TrackArtifacts context so RollbackRun can safely delete it on batch rollback.
func RecordLocalArtifact(ctx context.Context, root, targetPath string, data []byte) {
	if ctx == nil || strings.TrimSpace(root) == "" || strings.TrimSpace(targetPath) == "" {
		return
	}
	if _, ok := ctx.Value(artifactLogKey{}).(*artifactLog); !ok {
		return
	}
	absRoot, err := filepath.Abs(strings.TrimSpace(root))
	if err != nil {
		return
	}
	absTarget, err := filepath.Abs(strings.TrimSpace(targetPath))
	if err != nil {
		return
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil || rel == "" || rel == "." || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return
	}
	client, err := storage.NewLocalClient(absRoot)
	if err != nil {
		return
	}
	recordArtifact(ctx, client.StorageInstanceID(), "/"+filepath.ToSlash(rel), data)
}

// Use the same overwrite policy and creation result for local and cloud assets.
func writeLocalFile(ctx context.Context, root, target string, data []byte, policy storage.OverwritePolicy) error {
	root, err := filepath.Abs(strings.TrimSpace(root))
	if err != nil {
		return err
	}
	parent, err := filepath.Rel(root, filepath.Dir(target))
	if err != nil {
		return err
	}
	client, err := storage.NewLocalClient(root)
	if err != nil {
		return err
	}
	result, err := client.ReplaceFile(ctx, "/"+filepath.ToSlash(parent), filepath.Base(target), data, policy, nil)
	if err == nil && result.Action == storage.ReplaceActionCreated {
		recordArtifact(ctx, client.StorageInstanceID(), result.ID, data)
	}
	return err
}
