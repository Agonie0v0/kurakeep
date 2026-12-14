package db

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

// PanelStats adds bounded recent entries and navigation badges to the chart.
type PanelStats struct {
	DashboardStats
	Recent     []HistoryItem `json:"recent"`
	Counts     PanelCounts   `json:"counts"`
	TotalBytes int64         `json:"total_bytes"`
	Count4K    int           `json:"count_4k"`
}

type PanelCounts struct {
	Pending    int `json:"pending"`
	Duplicates int `json:"duplicates"`
	Deadlinks  int `json:"deadlinks"`
	Emby       int `json:"emby"`
	Learn      int `json:"learn"`
}

type panelHistoryStats struct {
	deadlinks  int
	emby       int
	totalBytes int64
	count4K    int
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
	return stats, err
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
	panel := PanelStats{
		DashboardStats: stats,
		TotalBytes:     history.totalBytes,
		Count4K:        history.count4K,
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
