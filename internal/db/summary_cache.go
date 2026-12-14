package db

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"sync/atomic"
	"time"
)

// SQLite advances the revision in the same transaction as the write, including
// edits made by another process. Check BEFORE writes because SQLite REPLACE
// can silently delete a live row when inserting a dry run with the same ID.
// Review counts are fetched separately on every read.
const summaryRevisionSchema = `
CREATE TABLE IF NOT EXISTS summary_revision (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	revision INTEGER NOT NULL
);
INSERT OR IGNORE INTO summary_revision VALUES (1, 0);
CREATE TRIGGER IF NOT EXISTS summary_history_insert BEFORE INSERT ON history
WHEN NEW.dry_run = 0 OR EXISTS (SELECT 1 FROM history WHERE id = NEW.id AND dry_run = 0) BEGIN
	UPDATE summary_revision SET revision = revision + 1;
END;
CREATE TRIGGER IF NOT EXISTS summary_history_update BEFORE UPDATE ON history
WHEN NEW.dry_run = 0 OR OLD.dry_run = 0 OR NEW.id <> OLD.id BEGIN
	UPDATE summary_revision SET revision = revision + 1;
END;
CREATE TRIGGER IF NOT EXISTS summary_history_delete AFTER DELETE ON history
WHEN OLD.dry_run = 0 BEGIN
	UPDATE summary_revision SET revision = revision + 1;
END;
CREATE TRIGGER IF NOT EXISTS summary_config_insert AFTER INSERT ON kv
WHEN NEW.k = 'app_config' BEGIN
	UPDATE summary_revision SET revision = revision + 1;
END;
CREATE TRIGGER IF NOT EXISTS summary_config_update AFTER UPDATE ON kv
WHEN NEW.k = 'app_config' OR OLD.k = 'app_config' BEGIN
	UPDATE summary_revision SET revision = revision + 1;
END;
CREATE TRIGGER IF NOT EXISTS summary_config_delete AFTER DELETE ON kv
WHEN OLD.k = 'app_config' BEGIN
	UPDATE summary_revision SET revision = revision + 1;
END;`

type summaryEntry[T any] struct {
	revision int64
	day      time.Time
	value    T
}

type summaryCache[T any] struct {
	entry atomic.Pointer[summaryEntry[T]]
}

// The revision and aggregate share the caller's SQLite snapshot. The single
// connection serializes builds. A canceled transaction can release that
// connection early, so publish only complete, immutable entries atomically.
func cached[T any](ctx context.Context, tx *sql.Tx, cache *summaryCache[T], build func(*sql.Tx) (T, error)) (T, error) {
	var revision int64
	if err := tx.QueryRowContext(ctx, `SELECT revision FROM summary_revision WHERE id = 1`).Scan(&revision); err != nil {
		var zero T
		return zero, fmt.Errorf("read summary revision: %w", err)
	}
	now := time.Now()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	if entry := cache.entry.Load(); entry != nil && entry.revision == revision && entry.day == day {
		return entry.value, nil
	}
	value, err := build(tx)
	if err == nil && ctx.Err() == nil {
		cache.entry.Store(&summaryEntry[T]{revision: revision, day: day, value: value})
	}
	return value, err
}

func (stats DashboardStats) clone() DashboardStats {
	stats.Totals.ByCategory = maps.Clone(stats.Totals.ByCategory)
	stats.Daily14d = slices.Clone(stats.Daily14d)
	for i := range stats.Daily14d {
		stats.Daily14d[i].ByCategory = maps.Clone(stats.Daily14d[i].ByCategory)
	}
	return stats
}

func (sum LibrarySummary) clone() LibrarySummary {
	sum.Actors = slices.Clone(sum.Actors)
	sum.Providers = slices.Clone(sum.Providers)
	sum.SuffixCounts = maps.Clone(sum.SuffixCounts)
	sum.QualityCounts = maps.Clone(sum.QualityCounts)
	sum.Totals.ByCategory = maps.Clone(sum.Totals.ByCategory)
	sum.StorageLedger = slices.Clone(sum.StorageLedger)
	sum.Tags = slices.Clone(sum.Tags)
	sum.ActorStats = slices.Clone(sum.ActorStats)
	for i := range sum.ActorStats {
		sum.ActorStats[i].SampleCodes = slices.Clone(sum.ActorStats[i].SampleCodes)
	}
	return sum
}
