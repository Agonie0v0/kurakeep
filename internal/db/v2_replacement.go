package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ReplacementRecord records an old-to-new media version upgrade and recycle retention info.
type ReplacementRecord struct {
	ID          int64  `json:"id"`
	MediaItemID int64  `json:"media_item_id"`
	Number      string `json:"number"`
	OldPath     string `json:"old_path"`
	OldFileID   string `json:"old_file_id"`
	OldSize     int64  `json:"old_size"`
	OldQuality  string `json:"old_quality"`
	NewPath     string `json:"new_path"`
	NewFileID   string `json:"new_file_id"`
	NewSize     int64  `json:"new_size"`
	NewQuality  string `json:"new_quality"`
	RecyclePath string `json:"recycle_path"`
	Reason      string `json:"reason"`
	Status      string `json:"status"` // replaced | restored | purged
	ExpiresAt   int64  `json:"expires_at"`
	RestoredAt  int64  `json:"restored_at"`
	CreatedAt   int64  `json:"created_at"`
}

// InsertReplacementRecord inserts a replacement record and populates ID and CreatedAt.
func (d *DB) InsertReplacementRecord(ctx context.Context, rec *ReplacementRecord) error {
	if rec == nil {
		return errors.New("replacement record is nil")
	}
	if strings.TrimSpace(rec.Status) == "" {
		rec.Status = "replaced"
	}
	now := time.Now().Unix()

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	err = sqlDB.QueryRowContext(
		ctx,
		`INSERT INTO replacement_records (
			media_item_id, number, old_path, old_file_id, old_size, old_quality,
			new_path, new_file_id, new_size, new_quality, recycle_path, reason,
			status, expires_at, restored_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING id, created_at`,
		rec.MediaItemID, strings.TrimSpace(rec.Number), strings.TrimSpace(rec.OldPath),
		strings.TrimSpace(rec.OldFileID), rec.OldSize, strings.TrimSpace(rec.OldQuality),
		strings.TrimSpace(rec.NewPath), strings.TrimSpace(rec.NewFileID), rec.NewSize,
		strings.TrimSpace(rec.NewQuality), strings.TrimSpace(rec.RecyclePath),
		strings.TrimSpace(rec.Reason), strings.ToLower(strings.TrimSpace(rec.Status)),
		rec.ExpiresAt, rec.RestoredAt, now,
	).Scan(&rec.ID, &rec.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert replacement record: %w", err)
	}
	return nil
}

// GetReplacementRecord fetches a ReplacementRecord by ID.
func (d *DB) GetReplacementRecord(ctx context.Context, id int64) (*ReplacementRecord, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	row := sqlDB.QueryRowContext(
		ctx,
		`SELECT id, media_item_id, number, old_path, old_file_id, old_size, old_quality,
			new_path, new_file_id, new_size, new_quality, recycle_path, reason,
			status, expires_at, restored_at, created_at
		FROM replacement_records WHERE id = ?`,
		id,
	)
	rec, err := scanReplacementRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get replacement record %d: %w", id, err)
	}
	return &rec, nil
}

// ListReplacementRecords lists replacement records optionally filtered by status and mediaItemID.
func (d *DB) ListReplacementRecords(ctx context.Context, status string, mediaItemID int64, limit int) ([]ReplacementRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	clauses := make([]string, 0, 2)
	args := make([]any, 0, 3)
	if st := strings.ToLower(strings.TrimSpace(status)); st != "" && st != "all" {
		clauses = append(clauses, `status = ?`)
		args = append(args, st)
	}
	if mediaItemID > 0 {
		clauses = append(clauses, `media_item_id = ?`)
		args = append(args, mediaItemID)
	}
	q := `SELECT id, media_item_id, number, old_path, old_file_id, old_size, old_quality,
		new_path, new_file_id, new_size, new_quality, recycle_path, reason,
		status, expires_at, restored_at, created_at
	FROM replacement_records`
	if len(clauses) > 0 {
		q += ` WHERE ` + strings.Join(clauses, ` AND `)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list replacement records: %w", err)
	}
	defer rows.Close()

	out := make([]ReplacementRecord, 0)
	for rows.Next() {
		rec, err := scanReplacementRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan replacement record: %w", err)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// MarkReplacementRestored marks a replacement record as restored and sets restored_at.
func (d *DB) MarkReplacementRestored(ctx context.Context, id int64) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE replacement_records SET status = 'restored', restored_at = ? WHERE id = ?`,
		time.Now().Unix(), id,
	)
	if err != nil {
		return fmt.Errorf("mark replacement restored %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// MarkReplacementPurged marks a replacement record as purged after recycle cleanup.
func (d *DB) MarkReplacementPurged(ctx context.Context, id int64) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(ctx, `UPDATE replacement_records SET status = 'purged' WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("mark replacement purged %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ListExpiredReplacementsAfter returns active 'replaced' records with expires_at <= nowUnix strictly after (afterExpiresAt, afterID).
func (d *DB) ListExpiredReplacementsAfter(ctx context.Context, nowUnix, afterExpiresAt, afterID int64, limit int) ([]ReplacementRecord, error) {
	if nowUnix <= 0 {
		nowUnix = time.Now().Unix()
	}
	if limit <= 0 {
		limit = 100
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT id, media_item_id, number, old_path, old_file_id, old_size, old_quality,
			new_path, new_file_id, new_size, new_quality, recycle_path, reason,
			status, expires_at, restored_at, created_at
		FROM replacement_records
		WHERE status = 'replaced' AND expires_at > 0 AND expires_at <= ?
			AND (expires_at > ? OR (expires_at = ? AND id > ?))
		ORDER BY expires_at ASC, id ASC LIMIT ?`,
		nowUnix, afterExpiresAt, afterExpiresAt, afterID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list expired replacements after: %w", err)
	}
	defer rows.Close()

	out := make([]ReplacementRecord, 0)
	for rows.Next() {
		rec, err := scanReplacementRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan expired replacement: %w", err)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// ListExpiredReplacements returns active 'replaced' records whose expires_at <= nowUnix.
func (d *DB) ListExpiredReplacements(ctx context.Context, nowUnix int64, limit int) ([]ReplacementRecord, error) {
	if nowUnix <= 0 {
		nowUnix = time.Now().Unix()
	}
	if limit <= 0 {
		limit = 100
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT id, media_item_id, number, old_path, old_file_id, old_size, old_quality,
			new_path, new_file_id, new_size, new_quality, recycle_path, reason,
			status, expires_at, restored_at, created_at
		FROM replacement_records
		WHERE status = 'replaced' AND expires_at > 0 AND expires_at <= ?
		ORDER BY expires_at ASC, id ASC LIMIT ?`,
		nowUnix, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list expired replacements: %w", err)
	}
	defer rows.Close()

	out := make([]ReplacementRecord, 0)
	for rows.Next() {
		rec, err := scanReplacementRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan expired replacement: %w", err)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func scanReplacementRow(s rowScanner) (ReplacementRecord, error) {
	var r ReplacementRecord
	err := s.Scan(
		&r.ID, &r.MediaItemID, &r.Number, &r.OldPath, &r.OldFileID, &r.OldSize, &r.OldQuality,
		&r.NewPath, &r.NewFileID, &r.NewSize, &r.NewQuality, &r.RecyclePath, &r.Reason,
		&r.Status, &r.ExpiresAt, &r.RestoredAt, &r.CreatedAt,
	)
	return r, err
}

// ListActiveRecyclePaths returns distinct non-empty recycle_path values for replacement records that have not been purged.
func (d *DB) ListActiveRecyclePaths(ctx context.Context) ([]string, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT DISTINCT TRIM(recycle_path)
		 FROM replacement_records
		 WHERE LOWER(TRIM(status)) != 'purged' AND TRIM(recycle_path) != ''
		 ORDER BY TRIM(recycle_path) ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list active recycle paths: %w", err)
	}
	defer rows.Close()

	out := make([]string, 0)
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, fmt.Errorf("scan active recycle path: %w", err)
		}
		if p != "" {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}
