package db

import (
	"context"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

// ReplacementCandidates reads a narrow projection in a single snapshot. LIKE
// on a raw number misses aliases such as SSIS001 and SSIS-001 across pages.
func (d *DB) ReplacementCandidates(ctx context.Context, category, number, providerID, scope string) ([]MediaItem, error) {
	conn, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()
	backend, _, _ := strings.Cut(scope, ":")
	rows, err := conn.QueryContext(ctx, `SELECT id,root_id,number,provider_id,storage_scope,target_dir,target_dir_id FROM media_items
		WHERE (?='' OR category_id=? COLLATE NOCASE) AND (storage_scope IN ('',?,?) OR ?='')`,
		category, category, scope, backend+":default", scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hits []MediaItem
	for rows.Next() {
		var it MediaItem
		if err := rows.Scan(&it.ID, &it.RootID, &it.Number, &it.ProviderID, &it.StorageScope, &it.TargetDir, &it.TargetDirID); err != nil {
			return nil, err
		}
		if number != "" {
			if !metadata.SameNumber(it.Number, number) {
				continue
			}
		} else if providerID == "" || !strings.EqualFold(strings.TrimSpace(it.ProviderID), providerID) {
			continue
		}
		hits = append(hits, it)
	}
	return hits, rows.Err()
}

func (d *DB) MediaItemIDForHistory(ctx context.Context, historyID int64, scope string) (int64, error) {
	conn, err := d.rlockDB()
	if err != nil {
		return 0, err
	}
	defer d.connMu.RUnlock()
	var id int64
	err = conn.QueryRowContext(ctx, `SELECT id FROM media_items WHERE history_id=? AND storage_scope=?`, historyID, scope).Scan(&id)
	return id, err
}
