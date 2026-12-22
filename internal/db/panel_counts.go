package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

// PanelStats adds bounded recent entries and navigation badges to the chart.
type PanelStats struct {
	DashboardStats
	Recent      []HistoryItem `json:"recent"`
	Counts      PanelCounts   `json:"counts"`
	TotalBytes  int64         `json:"total_bytes"`
	Count4K     int           `json:"count_4k"`
	TotalVideos int           `json:"total_videos"`
}

type PanelCounts struct {
	Pending    int `json:"pending"`
	Duplicates int `json:"duplicates"`
	Deadlinks  int `json:"deadlinks"`
	Emby       int `json:"emby"`
	Learn      int `json:"learn"`
}

type panelHistoryStats struct {
	deadlinks     int
	emby          int
	totalBytes    int64
	count4K       int
	historyVideos int
}

var panelVideoExtensions = map[string]struct{}{
	".mp4":  {},
	".mkv":  {},
	".avi":  {},
	".mov":  {},
	".wmv":  {},
	".flv":  {},
	".ts":   {},
	".m2ts": {},
	".webm": {},
	".rmvb": {},
	".m4v":  {},
	".mpg":  {},
	".mpeg": {},
	".vob":  {},
	".iso":  {},
}

func isPanelVideoFile(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return false
	}
	ext := strings.ToLower(path.Ext(strings.ReplaceAll(trimmed, `\`, "/")))
	_, ok := panelVideoExtensions[ext]
	return ok
}

func countHistoryKeptVideos(keptJSON string) int {
	trimmed := strings.TrimSpace(keptJSON)
	if trimmed == "" || trimmed == "[]" {
		return 1
	}
	var files []string
	if err := json.Unmarshal([]byte(trimmed), &files); err != nil {
		return 1
	}
	count := 0
	for _, f := range files {
		if isPanelVideoFile(f) {
			count++
		}
	}
	if count == 0 {
		return 1
	}
	return count
}

// Match the governance and library views in one scan of the covering index.
// Emby includes both pending and missing records, and unknown sizes count as zero.
func queryPanelHistory(ctx context.Context, tx *sql.Tx) (panelHistoryStats, error) {
	var stats panelHistoryStats
	err := tx.QueryRowContext(ctx, `SELECT
		COUNT(*) FILTER (WHERE link_status = 'missing' COLLATE NOCASE),
		COUNT(*) FILTER (WHERE TRIM(emby_status) <> 'synced' COLLATE NOCASE),
		COALESCE(SUM(file_size) FILTER (WHERE file_size > 0), 0),
		COUNT(*) FILTER (WHERE TRIM(quality_tier) = '4K' COLLATE NOCASE)
		FROM history WHERE dry_run = 0 AND action = 'ingested'`).Scan(
		&stats.deadlinks, &stats.emby, &stats.totalBytes, &stats.count4K,
	)
	if err != nil {
		return stats, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT kept_files FROM history WHERE dry_run = 0 AND action = 'ingested'`)
	if err != nil {
		return stats, err
	}
	defer rows.Close()
	for rows.Next() {
		var keptJSON string
		if err := rows.Scan(&keptJSON); err != nil {
			return stats, err
		}
		stats.historyVideos += countHistoryKeptVideos(keptJSON)
	}
	if err := rows.Err(); err != nil {
		return stats, err
	}
	return stats, nil
}

// queryMediaFileVideos counts video files linked to valid media_items outside the
// history-revision cache so library scans and media deletions reflect immediately.
func queryMediaFileVideos(ctx context.Context, tx *sql.Tx) (int, error) {
	var count int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*)
		FROM media_files mf
		INNER JOIN media_items mi ON mi.id = mf.media_item_id
		WHERE LOWER(TRIM(mf.kind)) = 'video'`).Scan(&count)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, nil
	}
	return count, nil
}

// GetPanelStats reads local statistics and config in one SQLite snapshot. Keep
// the private config separate from PanelStats, which is serialized by the API.
func (d *DB) GetPanelStats(ctx context.Context) (PanelStats, config.AppConfig, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return PanelStats{}, config.AppConfig{}, err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return PanelStats{}, config.AppConfig{}, err
	}
	defer tx.Rollback()
	stats, err := d.dashboardStatsLocked(ctx, tx)
	if err != nil {
		return PanelStats{}, config.AppConfig{}, err
	}
	history, err := cached(ctx, tx, &d.panelHistory, func(tx *sql.Tx) (panelHistoryStats, error) {
		return queryPanelHistory(ctx, tx)
	})
	if err != nil {
		return PanelStats{}, config.AppConfig{}, fmt.Errorf("query panel history: %w", err)
	}
	mediaFileVideos, err := queryMediaFileVideos(ctx, tx)
	if err != nil {
		return PanelStats{}, config.AppConfig{}, fmt.Errorf("query media file videos: %w", err)
	}
	panel := PanelStats{
		DashboardStats: stats,
		TotalBytes:     history.totalBytes,
		Count4K:        history.count4K,
		TotalVideos:    max(history.historyVideos, mediaFileVideos, stats.Totals.TotalIngested),
		Counts: PanelCounts{
			Pending:   stats.Totals.PendingReview,
			Deadlinks: history.deadlinks,
			Emby:      history.emby,
		},
	}
	var rawConfig string
	err = tx.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM duplicate_groups WHERE status = 'pending'),
		(SELECT COUNT(*) FROM learn_candidates WHERE status = 'pending'),
		COALESCE((SELECT v FROM kv WHERE k = ?), '')`, configKVKey).Scan(
		&panel.Counts.Duplicates, &panel.Counts.Learn, &rawConfig,
	)
	if err != nil {
		return PanelStats{}, config.AppConfig{}, fmt.Errorf("query panel counts and config: %w", err)
	}

	// This fixed-size feed does not need QueryHistory's extra pagination count.
	panel.Recent, err = scanHistoryRows(ctx, tx, `SELECT`+historySelectCols+`
		FROM history WHERE dry_run = 0 AND action = 'ingested'
		ORDER BY ts DESC, id DESC LIMIT 10`)
	if err != nil {
		return PanelStats{}, config.AppConfig{}, err
	}
	cfg, err := decodeConfig(rawConfig)
	if err != nil {
		return PanelStats{}, config.AppConfig{}, err
	}
	return panel, cfg, nil
}
