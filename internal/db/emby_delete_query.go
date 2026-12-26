package db

import (
	"context"
	"fmt"
	"strings"
)

func normalizeUnderTargetDirPrefix(targetDir string) string {
	normDir := normalizeMigrationPath(targetDir)
	if normDir == "" {
		return ""
	}
	trimmedDir := strings.TrimRight(strings.ToLower(normDir), "/")
	if trimmedDir == "" || trimmedDir == "/" {
		return ""
	}
	return trimmedDir
}

// FindMediaItemsUnderTargetDir returns all MediaItems whose normalized target_dir equals
// targetDir or is strictly inside targetDir (path-segment boundary enforced), ordered by id ASC.
// Returns an empty slice when targetDir normalizes to empty or "/" to prevent full-library scans.
func (d *DB) FindMediaItemsUnderTargetDir(ctx context.Context, targetDir string) ([]MediaItem, error) {
	trimmedDir := normalizeUnderTargetDirPrefix(targetDir)
	if trimmedDir == "" {
		return []MediaItem{}, nil
	}
	likePattern := escapeLike(trimmedDir) + "/%"

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT`+mediaItemSelectCols+` FROM media_items m
		WHERE (
			LOWER(RTRIM(REPLACE(TRIM(m.target_dir), '\', '/'), '/')) = ? OR
			LOWER(RTRIM(REPLACE(TRIM(m.target_dir), '\', '/'), '/')) LIKE ? ESCAPE '\'
		)
		ORDER BY m.id ASC`,
		trimmedDir,
		likePattern,
	)
	if err != nil {
		return nil, fmt.Errorf("find media items under target_dir %q: %w", targetDir, err)
	}
	defer rows.Close()

	out := make([]MediaItem, 0)
	for rows.Next() {
		it, scanErr := scanMediaItemRow(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan media item under target_dir: %w", scanErr)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate media items under target_dir: %w", err)
	}
	return out, nil
}

// FindHistoryUnderTargetDir returns non-dry-run HistoryItems whose normalized target_dir equals
// targetDir or is strictly inside targetDir (path-segment boundary enforced), ordered by id DESC.
// Returns an empty slice when targetDir normalizes to empty or "/" to prevent full-library scans.
func (d *DB) FindHistoryUnderTargetDir(ctx context.Context, targetDir string) ([]HistoryItem, error) {
	trimmedDir := normalizeUnderTargetDirPrefix(targetDir)
	if trimmedDir == "" {
		return []HistoryItem{}, nil
	}
	likePattern := escapeLike(trimmedDir) + "/%"

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	return scanHistoryRows(
		ctx,
		sqlDB,
		`SELECT`+historySelectCols+`
		FROM history
		WHERE dry_run = 0 AND (
			LOWER(RTRIM(REPLACE(TRIM(target_dir), '\', '/'), '/')) = ? OR
			LOWER(RTRIM(REPLACE(TRIM(target_dir), '\', '/'), '/')) LIKE ? ESCAPE '\'
		)
		ORDER BY id DESC`,
		trimmedDir,
		likePattern,
	)
}
