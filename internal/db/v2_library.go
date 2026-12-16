package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// v2.0.2 used the raw CD2 endpoint and the placeholder 115:default. Only
// endpoint spelling is recoverable. An unverified account needs a new claim.
func (d *DB) migrateLibraryScopes(ctx context.Context) error {
	tx, err := d.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT storage_scope FROM media_items WHERE storage_scope LIKE 'cd2:%' OR storage_scope='115:default'`)
	if err != nil {
		return err
	}
	changes := map[string]string{}
	for rows.Next() {
		var old string
		if err := rows.Scan(&old); err != nil {
			rows.Close()
			return err
		}
		scope := NormalizeStorageScope(old)
		if scope == "115:default" || scope == "cd2:default" {
			scope = ""
		}
		if old != scope {
			changes[old] = scope
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for old, scope := range changes {
		if _, err := tx.ExecContext(ctx, `UPDATE media_items SET storage_scope=? WHERE storage_scope=?`, scope, old); err != nil {
			return err
		}
		if scope == "" {
			continue
		}
		// In case of existing duplicates keep both rows. A scan can reconcile
		// the keys and automatic replacement must still see both candidates.
		prefix := "scope:" + old + "::"
		if _, err := tx.ExecContext(ctx, `UPDATE OR IGNORE media_items SET item_key=? || substr(item_key,length(?)+1) WHERE storage_scope=? AND substr(item_key,1,length(?))=?`, "scope:"+scope+"::", prefix, scope, prefix, prefix); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RootScanItem records the generation before the first storage listing. A scan
// may prune only rows still belonging to this generation at completion.
type RootScanItem struct {
	Key, TargetDir, Scope string
	Revision              int64
	WeakIdentity          bool
}

func (d *DB) RootScanSnapshot(ctx context.Context, rootID int64) (map[int64]RootScanItem, error) {
	conn, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()
	rows, err := conn.QueryContext(ctx, `SELECT id,item_key,target_dir,storage_scope,scan_revision,
 (storage_scope='' OR EXISTS(SELECT 1 FROM media_files f WHERE f.media_item_id=m.id AND f.kind IN ('video','strm')
   AND (f.mtime<=0 OR f.storage_file_id='' OR (m.storage_scope LIKE 'local:%' AND f.fingerprint NOT LIKE 'sha256:%'))))
 FROM media_items m WHERE root_id=?`, rootID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	prior := map[int64]RootScanItem{}
	for rows.Next() {
		var id int64
		var item RootScanItem
		if err := rows.Scan(&id, &item.Key, &item.TargetDir, &item.Scope, &item.Revision, &item.WeakIdentity); err != nil {
			return nil, err
		}
		prior[id] = item
	}
	return prior, rows.Err()
}

// BindLibraryRoot fills an unbound root only when its path is still current.
func (d *DB) BindLibraryRoot(ctx context.Context, r *LibraryRoot, scope string) error {
	if scope == "" {
		return errors.New("无法确认存储实例")
	}
	conn, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()
	res, err := conn.ExecContext(ctx, `UPDATE library_roots SET storage_scope=? WHERE id=? AND backend=? AND root_path=? AND root_kind=? AND (storage_scope='' OR storage_scope=?)
 AND NOT EXISTS(SELECT 1 FROM media_items WHERE root_id=? AND storage_scope<>'' AND storage_scope<>?)`, scope, r.ID, r.Backend, r.RootPath, r.RootKind, scope, r.ID, scope)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("媒体库 %d 路径或存储实例已更改，请核对后重试", r.ID)
	}
	r.StorageScope = scope
	return nil
}

// FinishRootScan reads the counts and updates the same root in one statement.
// A new ingest or a path change cannot interleave with a paginated recount.
func (d *DB) FinishRootScan(ctx context.Context, r *LibraryRoot, scannedAt int64) (int, int64, error) {
	conn, err := d.rlockDB()
	if err != nil {
		return 0, 0, err
	}
	defer d.connMu.RUnlock()
	var count int
	var size int64
	err = conn.QueryRowContext(ctx, `UPDATE library_roots
 SET (item_count, total_bytes) = (SELECT COUNT(*), COALESCE(SUM(file_size),0) FROM media_items WHERE root_id=?),
     last_scanned_at=?,updated_at=?,status='online',offline_reason=''
 WHERE id=? AND backend=? AND root_kind=? AND root_path=? AND storage_scope=?
 RETURNING item_count, total_bytes`, r.ID, scannedAt, time.Now().Unix(), r.ID, r.Backend, r.RootKind, r.RootPath, r.StorageScope).Scan(&count, &size)
	if err != nil {
		return 0, 0, fmt.Errorf("更新媒体库 %d 扫描统计失败: %w", r.ID, err)
	}
	return count, size, nil
}

type mediaWriter interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// SaveLibraryIndex commits a complete work, its files and discovered assets
// in one transaction. Revalidate the root and row read before filesystem I/O.
func (d *DB) SaveLibraryIndex(ctx context.Context, root *LibraryRoot, item *MediaItem, files []MediaFile, assets []MediaAsset) error {
	return d.SaveLibraryIndexWithArtifacts(ctx, root, item, files, assets, nil)
}

// ArtifactMove updates the existing creation record after verified local delivery.
type ArtifactMove struct {
	ActionID int64
	From, To string
}

func (d *DB) SaveLibraryIndexWithArtifacts(ctx context.Context, root *LibraryRoot, item *MediaItem, files []MediaFile, assets []MediaAsset, moves []ArtifactMove) error {
	var prevRootID int64
	if item != nil {
		prevRootID = item.RootID
	}
	return d.saveLibraryIndexWithArtifacts(ctx, prevRootID, root, item, files, assets, moves)
}

// SaveLibraryIndexTransfer commits a reorganized work (potentially moving from prevRootID to root.ID)
// atomically in one transaction while validating scan_revision and storage_scope.
func (d *DB) SaveLibraryIndexTransfer(ctx context.Context, prevRootID int64, root *LibraryRoot, item *MediaItem, files []MediaFile, assets []MediaAsset, moves []ArtifactMove) error {
	return d.saveLibraryIndexWithArtifacts(ctx, prevRootID, root, item, files, assets, moves)
}

func (d *DB) saveLibraryIndexWithArtifacts(ctx context.Context, prevRootID int64, root *LibraryRoot, item *MediaItem, files []MediaFile, assets []MediaAsset, moves []ArtifactMove) error {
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
	if root != nil {
		var current bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM library_roots WHERE id=? AND backend=? AND root_kind=? AND root_path=? AND storage_scope=?)`, root.ID, root.Backend, root.RootKind, root.RootPath, item.StorageScope).Scan(&current)
		if err != nil {
			return err
		}
		if !current || root.ID != item.RootID {
			return errors.New("媒体库已变更，请重试")
		}
	}
	if item.ID > 0 {
		res, err := tx.ExecContext(ctx, `UPDATE media_items SET item_key=? WHERE id=? AND scan_revision=? AND (root_id=0 OR root_id=? OR root_id=?) AND (storage_scope='' OR storage_scope=?)`, item.ItemKey, item.ID, item.ScanRevision, item.RootID, prevRootID, item.StorageScope)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return fmt.Errorf("作品 %d 已变更，请重试", item.ID)
		}
	} else {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM media_items WHERE item_key=?)`, item.ItemKey).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("作品 %q 已被其他任务创建，请重试", item.ItemKey)
		}
	}
	if err := upsertMediaItem(ctx, tx, item); err != nil {
		return err
	}
	keys := make(map[string]struct{}, len(files))
	for i := range files {
		f := &files[i]
		f.MediaItemID = item.ID
		kind := "file"
		switch f.Kind {
		case "video", "strm":
			kind = "video"
		case "subtitle":
			kind = "sub"
		case "nfo":
			kind = "nfo"
		}
		f.FileKey = fmt.Sprintf("item:%d:%s:%s", item.ID, kind, strings.ToLower(f.FileName))
		if _, dup := keys[f.FileKey]; dup {
			return fmt.Errorf("重复的文件名 %q", f.FileName)
		}
		keys[f.FileKey] = struct{}{}
		if err := upsertMediaFile(ctx, tx, f); err != nil {
			return err
		}
	}
	for i := range assets {
		a := &assets[i]
		a.MediaItemID = item.ID
		if err := upsertMediaAsset(ctx, tx, a); err != nil {
			return err
		}
	}
	if err := pruneStaleMediaFiles(ctx, tx, item.ID, keys); err != nil {
		return err
	}
	for _, m := range moves {
		res, err := tx.ExecContext(ctx, `UPDATE run_actions SET dst_id=? WHERE id=? AND history_id=? AND action_type='artifact' AND status='applied' AND dst_id=?`, m.To, m.ActionID, item.HistoryID, m.From)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return fmt.Errorf("本地附件 %s 的创建记录已改变", m.From)
		}
	}
	var revision int64
	if err := tx.QueryRowContext(ctx, `SELECT scan_revision FROM media_items WHERE id=?`, item.ID).Scan(&revision); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	item.ScanRevision = revision
	return nil
}
