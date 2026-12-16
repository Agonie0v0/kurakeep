package db

import (
	"context"
	"errors"
	"time"
)

// FinishDuplicateCleanup only prunes videos removed from the original directory.
// A shared item may contain another version with its own history and attachments.
func (d *DB) FinishDuplicateCleanup(ctx context.Context, scope string, item *HistoryItem, removed map[string]string, survivor *HistoryItem) error {
	conn, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	complete := false
	for name, id := range removed {
		if id == item.PrimaryFileID {
			complete = true
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM media_files WHERE kind IN ('video','strm')
			AND file_name=? AND (storage_file_id=? OR (storage_file_id='' AND file_path=?))
			AND media_item_id IN (SELECT id FROM media_items WHERE storage_scope=? AND target_dir=?)`, name, id, id, scope, item.TargetDir); err != nil {
			return err
		}
	}
	if !complete {
		// A later part changed or the operation stopped. Keep the primary
		// and the remaining parts pending for a subsequent inspection.
		var remaining []string
		for _, name := range item.KeptFiles {
			if _, deleted := removed[name]; !deleted {
				remaining = append(remaining, name)
			}
		}
		encoded, err := marshalStringSlice(remaining)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE history SET kept_files=? WHERE id=? AND action='ingested' AND primary_file_id=?`, encoded, item.ID, item.PrimaryFileID); err != nil {
			return err
		}
		return tx.Commit()
	}
	if survivor != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE media_items SET history_id=?,primary_file_id=?,quality_tier=?,file_size=?
   WHERE storage_scope=? AND history_id=? AND target_dir=? AND primary_file_id=?
   AND EXISTS(SELECT 1 FROM media_files WHERE media_item_id=media_items.id AND storage_file_id=?)`,
			survivor.ID, survivor.PrimaryFileID, survivor.QualityTier, survivor.FileSize, scope, item.ID, item.TargetDir, item.PrimaryFileID, survivor.PrimaryFileID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM media_items WHERE history_id=? AND storage_scope=? AND target_dir=?
  AND NOT EXISTS(SELECT 1 FROM media_files WHERE media_item_id=media_items.id AND kind IN ('video','strm'))`, item.ID, scope, item.TargetDir); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO deleted_history_index(history_id,deleted_at) VALUES (?,?)`, item.ID, time.Now().Unix()); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE history SET action='deleted_dup',message='已清理重复版本视频' WHERE id=? AND action='ingested' AND primary_file_id=?`, item.ID, item.PrimaryFileID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("入库历史已变化，请重新扫描")
	}
	return tx.Commit()
}
