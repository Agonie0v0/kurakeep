package engine

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// Capture content from the source before the transfer. Reopening the destination
// after artwork delivery could attribute a subsequent occupant to this run.
type transferIdentity struct {
	client storage.Client
	meta   runActionMeta
}

func newTransferIdentity(cfg config.AppConfig, client storage.Client, src storage.Entry, approved map[string]string, dry bool) *transferIdentity {
	if _, local := client.(storage.OSPathResolver); !local || dry {
		return nil
	}
	return &transferIdentity{client: client, meta: runActionMeta{
		StorageInstanceID: storageInstanceID(cfg, client),
		Size:              src.Size, Mtime: src.Mtime,
		Fingerprint: approved[normalizeSourceID(client.BackendName(), src.ID)],
	}}
}

// Spend the operation budget before verifying, including between rename and move.
func (t *transferIdentity) before(ctx context.Context, id string, pacer *storage.Pacer, operation string) (*storage.Pacer, error) {
	if t == nil {
		return pacer, nil
	}
	if err := pacer.Act(ctx, operation+"文件: "+id); err != nil {
		return nil, err
	}
	live, ok := captureFileIdentity(ctx, t.client, id)
	if !ok || live.IsDir || live.Size != t.meta.Size || (t.meta.Mtime != 0 && live.Mtime != t.meta.Mtime) || !storage.IsContentHash(live.Fingerprint) || (t.meta.Fingerprint != "" && live.Fingerprint != t.meta.Fingerprint) {
		return nil, fmt.Errorf("%w，%s前源文件身份已变化或无法核对: %s", ErrPlanStale, operation, id)
	}
	t.meta.Fingerprint = live.Fingerprint
	t.meta.SrcMtime = live.Mtime
	t.meta.Mtime = live.Mtime
	t.meta.IdentityCaptured = true
	return nil, nil
}

func (t *transferIdentity) metadata(ctx context.Context, id string) string {
	if t == nil {
		return ""
	}
	m := t.meta
	// Copy and link creation can assign a different timestamp. Keep the original
	// hash and size even if another writer has already replaced the destination.
	if live, err := statEntry(ctx, t.client, id); err == nil && !live.IsDir && live.Size == m.Size {
		m.Mtime = live.Mtime
	}
	raw, _ := json.Marshal(m)
	return string(raw)
}
