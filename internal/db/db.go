package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	_ "modernc.org/sqlite"
)

const (
	configKVKey        = "app_config"
	defaultMaxLogs     = 10000
	defaultRunsLimit   = 30
	defaultLogsLimit   = 200
	defaultPageSize    = 25
	maxHistoryPageSize = 500
)

// DB wraps the SQLite database connection and provides domain persistence methods.
type DB struct {
	sqlDB    *sql.DB
	path     string
	maxLogs  int64
	logCount atomic.Int64
	pruneMu  sync.Mutex
}

// RunRecord represents a single organizer execution run stored in the runs table.
type RunRecord struct {
	ID           int64  `json:"id"`
	Mode         string `json:"mode"`
	Trigger      string `json:"trigger"`
	Status       string `json:"status"`
	StartedAt    int64  `json:"started_at"`
	FinishedAt   int64  `json:"finished_at"`
	EntriesTotal int    `json:"entries_total"`
	JavCount     int    `json:"jav_count"`
	CnCount      int    `json:"cn_count"`
	SkippedCount int    `json:"skipped_count"`
	ReviewCount  int    `json:"review_count"`
	DeletedCount int    `json:"deleted_count"`
	OpsUsed      int    `json:"ops_used"`
	AiCalls      int    `json:"ai_calls"`
	AiFailures   int    `json:"ai_failures"`
	ErrorMsg     string `json:"error_msg"`
}

// HistoryItem represents a single media processing record stored in the history table.
type HistoryItem struct {
	ID           int64    `json:"id"`
	RunID        int64    `json:"run_id"`
	Ts           int64    `json:"ts"`
	DryRun       bool     `json:"dry_run"`
	MediaType    string   `json:"media_type"`
	Action       string   `json:"action"`
	OriginalName string   `json:"original_name"`
	SourcePath   string   `json:"source_path"`
	JavNumber    string   `json:"jav_number"`
	JavProvider  string   `json:"jav_provider"`
	JavID        string   `json:"jav_id"`
	JavTitle     string   `json:"jav_title"`
	JavActors    []string `json:"jav_actors"`
	JavCoverURL  string   `json:"jav_cover_url"`
	JavSuffix    string   `json:"jav_suffix"`
	TargetDir     string   `json:"target_dir"`
	KeptFiles     []string `json:"kept_files"`
	DeletedFiles  []string `json:"deleted_files"`
	AiUsed        bool     `json:"ai_used"`
	Message       string   `json:"message"`
	CoverFile     string   `json:"cover_file"`
	CoverSource   string   `json:"cover_source"`
	TargetDirID   string   `json:"target_dir_id"`
	PrimaryFileID string   `json:"primary_file_id"`
}

// HistoryFilter filters and paginates history queries.
type HistoryFilter struct {
	Page      int    `json:"page"`
	PageSize  int    `json:"page_size"`
	MediaType string `json:"media_type"`
	Action    string `json:"action"`
	Query     string `json:"q"`
	OnlyLive  bool   `json:"only_live"`
	// Actor does a substring match against the jav_actors JSON text.
	Actor string `json:"actor"`
	// Provider matches jav_provider exactly, ignoring case.
	Provider string `json:"provider"`
	// Suffix matches records whose jav_suffix contains the flag (e.g. "C" matches -C and -UC).
	Suffix string `json:"suffix"`
}

// NameCount is a name with its occurrence count.
type NameCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// LibrarySummary aggregates the successfully ingested library for filter chips and overview cards.
type LibrarySummary struct {
	Actors       []NameCount    `json:"actors"`
	Providers    []NameCount    `json:"providers"`
	SuffixCounts map[string]int `json:"suffix_counts"`
	Totals       Totals         `json:"totals"`
}

// Totals contains aggregate dashboard counters.
type Totals struct {
	TotalIngested int `json:"total_ingested"`
	JavIngested   int `json:"jav_ingested"`
	CnIngested    int `json:"cn_ingested"`
	PendingReview int `json:"pending_review"`
	DeletedJunk   int `json:"deleted_junk"`
}

// DailyStat contains per-day aggregated counts for the 14-day dashboard chart.
type DailyStat struct {
	Date   string `json:"date"`
	Jav    int    `json:"jav"`
	Cn     int    `json:"cn"`
	Review int    `json:"review"`
}

// DashboardStats bundles overview totals and the 14-day daily series.
type DashboardStats struct {
	Totals   Totals      `json:"totals"`
	Daily14d []DailyStat `json:"daily_14d"`
}

// ReviewItem represents an entry waiting for manual confirmation or re-scraping in review_queue.
type ReviewItem struct {
	ID               int64  `json:"id"`
	SourceKey        string `json:"source_key"`
	SourceDir        string `json:"source_dir"`
	SourceID         string `json:"source_id"`
	SourceName       string `json:"source_name"`
	IsDir            bool   `json:"is_dir"`
	RouteHint        string `json:"route_hint"`
	FilesJSON        string `json:"files_json"`
	DetectedType     string `json:"detected_type"`
	DetectedNumber   string `json:"detected_number"`
	JavSuffix        string `json:"jav_suffix"`
	Reason           string `json:"reason"`
	Status           string `json:"status"`
	ManualNumber     string `json:"manual_number"`
	ManualType       string `json:"manual_type"`
	ScrapedJSON      string `json:"scraped_json"`
	PreviewTargetDir string `json:"preview_target_dir"`
	PreviewFilesJSON string `json:"preview_files_json"`
	DeletedFilesJSON string `json:"deleted_files_json"`
	CreatedAt        int64  `json:"created_at"`
	UpdatedAt        int64  `json:"updated_at"`
}

// ReviewScrapeUpdate updates manual scrape metadata and preview fields for a review item.
type ReviewScrapeUpdate struct {
	ManualNumber     string
	ManualType       string
	JavSuffix        string
	Reason           string
	ScrapedJSON      string
	PreviewTargetDir string
	PreviewFilesJSON string
	DeletedFilesJSON string
}

// LogEntry represents an application log line stored in the logs table.
type LogEntry struct {
	ID      int64  `json:"id"`
	Ts      int64  `json:"ts"`
	Level   string `json:"level"`
	Module  string `json:"module"`
	RunID   int64  `json:"run_id"`
	Message string `json:"message"`
}

// Open opens (or creates) {dataDir}/kurakeep.db, configures SQLite PRAGMAs, and initializes all tables.
func Open(dataDir string) (*DB, error) {
	trimmed := strings.TrimSpace(dataDir)
	if trimmed == "" {
		trimmed = "./data"
	}

	var dsn string
	if trimmed == ":memory:" {
		dsn = ":memory:"
	} else {
		if err := os.MkdirAll(trimmed, 0o755); err != nil {
			return nil, fmt.Errorf("create data dir %q: %w", trimmed, err)
		}
		dsn = filepath.Join(trimmed, "kurakeep.db")
	}

	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", dsn, err)
	}
	// Single-connection pool prevents intra-process SQLITE_BUSY under modernc.org/sqlite.
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)

	d := &DB{
		sqlDB:   sqlDB,
		path:    dsn,
		maxLogs: defaultMaxLogs,
	}

	if err := d.init(context.Background()); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return d, nil
}

// Path returns the resolved SQLite database file path.
func (d *DB) Path() string {
	return d.path
}

// Close closes the underlying SQLite connection.
func (d *DB) Close() error {
	if d == nil || d.sqlDB == nil {
		return nil
	}
	return d.sqlDB.Close()
}

func (d *DB) init(ctx context.Context) error {
	pragmas := []string{
		`PRAGMA journal_mode=WAL;`,
		`PRAGMA synchronous=NORMAL;`,
		`PRAGMA busy_timeout=5000;`,
		`PRAGMA foreign_keys=ON;`,
	}
	for _, stmt := range pragmas {
		if _, err := d.sqlDB.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("exec pragma %q: %w", stmt, err)
		}
	}

	schema := `
CREATE TABLE IF NOT EXISTS kv (
	k TEXT PRIMARY KEY,
	v TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS runs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	mode TEXT NOT NULL DEFAULT '',
	trigger TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT '',
	started_at INTEGER NOT NULL DEFAULT 0,
	finished_at INTEGER NOT NULL DEFAULT 0,
	entries_total INTEGER NOT NULL DEFAULT 0,
	jav_count INTEGER NOT NULL DEFAULT 0,
	cn_count INTEGER NOT NULL DEFAULT 0,
	skipped_count INTEGER NOT NULL DEFAULT 0,
	review_count INTEGER NOT NULL DEFAULT 0,
	deleted_count INTEGER NOT NULL DEFAULT 0,
	ops_used INTEGER NOT NULL DEFAULT 0,
	ai_calls INTEGER NOT NULL DEFAULT 0,
	ai_failures INTEGER NOT NULL DEFAULT 0,
	error_msg TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS history (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	run_id INTEGER NOT NULL DEFAULT 0,
	ts INTEGER NOT NULL DEFAULT 0,
	dry_run INTEGER NOT NULL DEFAULT 0,
	media_type TEXT NOT NULL DEFAULT '',
	action TEXT NOT NULL DEFAULT '',
	original_name TEXT NOT NULL DEFAULT '',
	source_path TEXT NOT NULL DEFAULT '',
	jav_number TEXT NOT NULL DEFAULT '',
	jav_provider TEXT NOT NULL DEFAULT '',
	jav_id TEXT NOT NULL DEFAULT '',
	jav_title TEXT NOT NULL DEFAULT '',
	jav_actors TEXT NOT NULL DEFAULT '[]',
	jav_cover_url TEXT NOT NULL DEFAULT '',
	jav_suffix TEXT NOT NULL DEFAULT '',
	target_dir TEXT NOT NULL DEFAULT '',
	kept_files TEXT NOT NULL DEFAULT '[]',
	deleted_files TEXT NOT NULL DEFAULT '[]',
	ai_used INTEGER NOT NULL DEFAULT 0,
	message TEXT NOT NULL DEFAULT '',
	cover_file TEXT NOT NULL DEFAULT '',
	cover_source TEXT NOT NULL DEFAULT '',
	target_dir_id TEXT NOT NULL DEFAULT '',
	primary_file_id TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_history_ts ON history(ts DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_history_stats ON history(dry_run, action, media_type, ts);

CREATE TABLE IF NOT EXISTS review_queue (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	source_key TEXT UNIQUE NOT NULL,
	source_dir TEXT NOT NULL DEFAULT '',
	source_id TEXT NOT NULL DEFAULT '',
	source_name TEXT NOT NULL DEFAULT '',
	is_dir INTEGER NOT NULL DEFAULT 0,
	route_hint TEXT NOT NULL DEFAULT '',
	files_json TEXT NOT NULL DEFAULT '[]',
	detected_type TEXT NOT NULL DEFAULT '',
	detected_number TEXT NOT NULL DEFAULT '',
	jav_suffix TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending',
	manual_number TEXT NOT NULL DEFAULT '',
	manual_type TEXT NOT NULL DEFAULT '',
	scraped_json TEXT NOT NULL DEFAULT '{}',
	preview_target_dir TEXT NOT NULL DEFAULT '',
	preview_files_json TEXT NOT NULL DEFAULT '[]',
	deleted_files_json TEXT NOT NULL DEFAULT '[]',
	created_at INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_review_status ON review_queue(status, updated_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ts INTEGER NOT NULL DEFAULT 0,
	level TEXT NOT NULL DEFAULT 'INFO',
	module TEXT NOT NULL DEFAULT '',
	run_id INTEGER NOT NULL DEFAULT 0,
	message TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_logs_id ON logs(id DESC);
`
	if _, err := d.sqlDB.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("init schema: %w", err)
	}

	migrations := []struct {
		table  string
		column string
		def    string
	}{
		{"history", "cover_file", "TEXT NOT NULL DEFAULT ''"},
		{"history", "cover_source", "TEXT NOT NULL DEFAULT ''"},
		{"history", "target_dir_id", "TEXT NOT NULL DEFAULT ''"},
		{"history", "primary_file_id", "TEXT NOT NULL DEFAULT ''"},
	}
	for _, mig := range migrations {
		if err := d.ensureColumn(ctx, mig.table, mig.column, mig.def); err != nil {
			return fmt.Errorf("migrate column %s.%s: %w", mig.table, mig.column, err)
		}
	}

	var count int64
	if err := d.sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM logs`).Scan(&count); err != nil {
		return fmt.Errorf("count logs: %w", err)
	}
	d.logCount.Store(count)
	return nil
}

// GetKV reads a raw value from the kv table.
func (d *DB) GetKV(ctx context.Context, key string) (string, bool, error) {
	var val string
	err := d.sqlDB.QueryRowContext(ctx, `SELECT v FROM kv WHERE k = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("get kv %q: %w", key, err)
	}
	return val, true, nil
}

// SetKV upserts a key-value pair in the kv table.
func (d *DB) SetKV(ctx context.Context, key, val string) error {
	now := time.Now().Unix()
	_, err := d.sqlDB.ExecContext(
		ctx,
		`INSERT INTO kv (k, v, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(k) DO UPDATE SET v = excluded.v, updated_at = excluded.updated_at`,
		key, val, now,
	)
	if err != nil {
		return fmt.Errorf("set kv %q: %w", key, err)
	}
	return nil
}

// LoadConfig loads AppConfig from SQLite kv storage and normalizes defaults.
func (d *DB) LoadConfig(ctx context.Context) (config.AppConfig, error) {
	cfg := config.DefaultConfig()
	raw, ok, err := d.GetKV(ctx, configKVKey)
	if err != nil {
		return cfg, err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		cfg.Normalize()
		return cfg, nil
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return cfg, fmt.Errorf("unmarshal app_config: %w", err)
	}
	cfg.Normalize()
	return cfg, nil
}

// SaveConfig normalizes and persists AppConfig to SQLite kv storage.
func (d *DB) SaveConfig(ctx context.Context, cfg config.AppConfig) error {
	normalized := cfg.Clone()
	normalized.Normalize()
	data, err := json.Marshal(normalized)
	if err != nil {
		return fmt.Errorf("marshal app_config: %w", err)
	}
	return d.SetKV(ctx, configKVKey, string(data))
}

// CreateRun inserts a new run record and populates r.ID.
func (d *DB) CreateRun(ctx context.Context, r *RunRecord) error {
	if r == nil {
		return errors.New("run record is nil")
	}
	if r.StartedAt == 0 {
		r.StartedAt = time.Now().Unix()
	}
	res, err := d.sqlDB.ExecContext(
		ctx,
		`INSERT INTO runs (
			mode, trigger, status, started_at, finished_at,
			entries_total, jav_count, cn_count, skipped_count, review_count,
			deleted_count, ops_used, ai_calls, ai_failures, error_msg
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Mode, r.Trigger, r.Status, r.StartedAt, r.FinishedAt,
		r.EntriesTotal, r.JavCount, r.CnCount, r.SkippedCount, r.ReviewCount,
		r.DeletedCount, r.OpsUsed, r.AiCalls, r.AiFailures, r.ErrorMsg,
	)
	if err != nil {
		return fmt.Errorf("create run: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("run last insert id: %w", err)
	}
	r.ID = id
	return nil
}

// UpdateRun updates all mutable fields of an existing run record by ID.
func (d *DB) UpdateRun(ctx context.Context, r *RunRecord) error {
	if r == nil {
		return errors.New("run record is nil")
	}
	res, err := d.sqlDB.ExecContext(
		ctx,
		`UPDATE runs SET
			mode = ?, trigger = ?, status = ?, started_at = ?, finished_at = ?,
			entries_total = ?, jav_count = ?, cn_count = ?, skipped_count = ?, review_count = ?,
			deleted_count = ?, ops_used = ?, ai_calls = ?, ai_failures = ?, error_msg = ?
		WHERE id = ?`,
		r.Mode, r.Trigger, r.Status, r.StartedAt, r.FinishedAt,
		r.EntriesTotal, r.JavCount, r.CnCount, r.SkippedCount, r.ReviewCount,
		r.DeletedCount, r.OpsUsed, r.AiCalls, r.AiFailures, r.ErrorMsg,
		r.ID,
	)
	if err != nil {
		return fmt.Errorf("update run %d: %w", r.ID, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// GetRun returns a single run record by ID.
func (d *DB) GetRun(ctx context.Context, id int64) (*RunRecord, error) {
	row := d.sqlDB.QueryRowContext(
		ctx,
		`SELECT id, mode, trigger, status, started_at, finished_at,
			entries_total, jav_count, cn_count, skipped_count, review_count,
			deleted_count, ops_used, ai_calls, ai_failures, error_msg
		FROM runs WHERE id = ?`,
		id,
	)
	var r RunRecord
	err := row.Scan(
		&r.ID, &r.Mode, &r.Trigger, &r.Status, &r.StartedAt, &r.FinishedAt,
		&r.EntriesTotal, &r.JavCount, &r.CnCount, &r.SkippedCount, &r.ReviewCount,
		&r.DeletedCount, &r.OpsUsed, &r.AiCalls, &r.AiFailures, &r.ErrorMsg,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get run %d: %w", id, err)
	}
	return &r, nil
}

// ListRuns returns the most recent runs ordered newest-first.
func (d *DB) ListRuns(ctx context.Context, limit int) ([]RunRecord, error) {
	if limit <= 0 {
		limit = defaultRunsLimit
	}
	rows, err := d.sqlDB.QueryContext(
		ctx,
		`SELECT id, mode, trigger, status, started_at, finished_at,
			entries_total, jav_count, cn_count, skipped_count, review_count,
			deleted_count, ops_used, ai_calls, ai_failures, error_msg
		FROM runs ORDER BY id DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	defer rows.Close()

	out := make([]RunRecord, 0)
	for rows.Next() {
		var r RunRecord
		if err := rows.Scan(
			&r.ID, &r.Mode, &r.Trigger, &r.Status, &r.StartedAt, &r.FinishedAt,
			&r.EntriesTotal, &r.JavCount, &r.CnCount, &r.SkippedCount, &r.ReviewCount,
			&r.DeletedCount, &r.OpsUsed, &r.AiCalls, &r.AiFailures, &r.ErrorMsg,
		); err != nil {
			return nil, fmt.Errorf("scan run: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate runs: %w", err)
	}
	return out, nil
}

// InsertHistory inserts a history record and populates item.ID and item.Ts.
func (d *DB) InsertHistory(ctx context.Context, item *HistoryItem) error {
	if item == nil {
		return errors.New("history item is nil")
	}
	if item.Ts == 0 {
		item.Ts = time.Now().Unix()
	}
	if item.JavActors == nil {
		item.JavActors = []string{}
	}
	if item.KeptFiles == nil {
		item.KeptFiles = []string{}
	}
	if item.DeletedFiles == nil {
		item.DeletedFiles = []string{}
	}

	actorsJSON, err := marshalStringSlice(item.JavActors)
	if err != nil {
		return fmt.Errorf("marshal jav_actors: %w", err)
	}
	keptJSON, err := marshalStringSlice(item.KeptFiles)
	if err != nil {
		return fmt.Errorf("marshal kept_files: %w", err)
	}
	deletedJSON, err := marshalStringSlice(item.DeletedFiles)
	if err != nil {
		return fmt.Errorf("marshal deleted_files: %w", err)
	}

	res, err := d.sqlDB.ExecContext(
		ctx,
		`INSERT INTO history (
			run_id, ts, dry_run, media_type, action, original_name, source_path,
			jav_number, jav_provider, jav_id, jav_title, jav_actors, jav_cover_url,
			jav_suffix, target_dir, kept_files, deleted_files, ai_used, message,
			cover_file, cover_source, target_dir_id, primary_file_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		item.RunID, item.Ts, boolToInt(item.DryRun), item.MediaType, item.Action,
		item.OriginalName, item.SourcePath, item.JavNumber, item.JavProvider,
		item.JavID, item.JavTitle, actorsJSON, item.JavCoverURL, item.JavSuffix,
		item.TargetDir, keptJSON, deletedJSON, boolToInt(item.AiUsed), item.Message,
		item.CoverFile, item.CoverSource, item.TargetDirID, item.PrimaryFileID,
	)
	if err != nil {
		return fmt.Errorf("insert history: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("history last insert id: %w", err)
	}
	item.ID = id
	return nil
}

// QueryHistory returns paginated history items and the total matching row count.
func (d *DB) QueryHistory(ctx context.Context, f HistoryFilter) ([]HistoryItem, int, error) {
	page := f.Page
	if page <= 0 {
		page = 1
	}
	pageSize := f.PageSize
	if pageSize <= 0 {
		pageSize = defaultPageSize
	}
	if pageSize > maxHistoryPageSize {
		pageSize = maxHistoryPageSize
	}

	whereSQL, args := buildHistoryWhere(f)

	var total int
	countQuery := `SELECT COUNT(*) FROM history ` + whereSQL
	if err := d.sqlDB.QueryRowContext(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count history: %w", err)
	}

	offset := (page - 1) * pageSize
	selectQuery := `SELECT
		id, run_id, ts, dry_run, media_type, action, original_name, source_path,
		jav_number, jav_provider, jav_id, jav_title, jav_actors, jav_cover_url,
		jav_suffix, target_dir, kept_files, deleted_files, ai_used, message,
		cover_file, cover_source, target_dir_id, primary_file_id
	FROM history ` + whereSQL + ` ORDER BY ts DESC, id DESC LIMIT ? OFFSET ?`

	queryArgs := append(append([]any{}, args...), pageSize, offset)
	items, err := d.scanHistoryRows(ctx, selectQuery, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// GetHistory fetches a single history record by ID.
func (d *DB) GetHistory(ctx context.Context, id int64) (*HistoryItem, error) {
	items, err := d.scanHistoryRows(
		ctx,
		`SELECT
			id, run_id, ts, dry_run, media_type, action, original_name, source_path,
			jav_number, jav_provider, jav_id, jav_title, jav_actors, jav_cover_url,
			jav_suffix, target_dir, kept_files, deleted_files, ai_used, message,
			cover_file, cover_source, target_dir_id, primary_file_id
		FROM history WHERE id = ?`,
		id,
	)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, sql.ErrNoRows
	}
	return &items[0], nil
}

// UpdateHistoryCover updates cover_file and cover_source on an existing history record.
func (d *DB) UpdateHistoryCover(ctx context.Context, id int64, coverFile, coverSource string) error {
	res, err := d.sqlDB.ExecContext(
		ctx,
		`UPDATE history SET cover_file = ?, cover_source = ? WHERE id = ?`,
		coverFile, coverSource, id,
	)
	if err != nil {
		return fmt.Errorf("update history cover %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ListAllHistoryForExport returns all matching history items without pagination.
func (d *DB) ListAllHistoryForExport(ctx context.Context, f HistoryFilter) ([]HistoryItem, error) {
	whereSQL, args := buildHistoryWhere(f)
	selectQuery := `SELECT
		id, run_id, ts, dry_run, media_type, action, original_name, source_path,
		jav_number, jav_provider, jav_id, jav_title, jav_actors, jav_cover_url,
		jav_suffix, target_dir, kept_files, deleted_files, ai_used, message,
		cover_file, cover_source, target_dir_id, primary_file_id
	FROM history ` + whereSQL + ` ORDER BY ts DESC, id DESC`

	return d.scanHistoryRows(ctx, selectQuery, args...)
}

func (d *DB) scanHistoryRows(ctx context.Context, query string, args ...any) ([]HistoryItem, error) {
	rows, err := d.sqlDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query history: %w", err)
	}
	defer rows.Close()

	items := make([]HistoryItem, 0)
	for rows.Next() {
		var (
			item        HistoryItem
			dryRunInt   int
			aiUsedInt   int
			actorsJSON  string
			keptJSON    string
			deletedJSON string
		)
		if err := rows.Scan(
			&item.ID, &item.RunID, &item.Ts, &dryRunInt, &item.MediaType, &item.Action,
			&item.OriginalName, &item.SourcePath, &item.JavNumber, &item.JavProvider,
			&item.JavID, &item.JavTitle, &actorsJSON, &item.JavCoverURL, &item.JavSuffix,
			&item.TargetDir, &keptJSON, &deletedJSON, &aiUsedInt, &item.Message,
			&item.CoverFile, &item.CoverSource, &item.TargetDirID, &item.PrimaryFileID,
		); err != nil {
			return nil, fmt.Errorf("scan history: %w", err)
		}
		item.DryRun = dryRunInt != 0
		item.AiUsed = aiUsedInt != 0
		item.JavActors = unmarshalStringSlice(actorsJSON)
		item.KeptFiles = unmarshalStringSlice(keptJSON)
		item.DeletedFiles = unmarshalStringSlice(deletedJSON)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate history: %w", err)
	}
	return items, nil
}

// GetDashboardStats computes live-run totals and the trailing 14-day daily chart series.
func (d *DB) GetDashboardStats(ctx context.Context) (DashboardStats, error) {
	var stats DashboardStats

	err := d.sqlDB.QueryRowContext(
		ctx,
		`SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN media_type = 'jav' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN media_type = 'cn' THEN 1 ELSE 0 END), 0)
		FROM history
		WHERE dry_run = 0 AND action = 'ingested'`,
	).Scan(&stats.Totals.TotalIngested, &stats.Totals.JavIngested, &stats.Totals.CnIngested)
	if err != nil {
		return stats, fmt.Errorf("query ingested totals: %w", err)
	}

	if err := d.sqlDB.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM review_queue WHERE status = 'pending'`,
	).Scan(&stats.Totals.PendingReview); err != nil {
		return stats, fmt.Errorf("query pending review total: %w", err)
	}

	delRows, err := d.sqlDB.QueryContext(
		ctx,
		`SELECT deleted_files FROM history WHERE dry_run = 0 AND deleted_files != '' AND deleted_files != '[]'`,
	)
	if err != nil {
		return stats, fmt.Errorf("query deleted files: %w", err)
	}
	deletedTotal := 0
	for delRows.Next() {
		var raw string
		if err := delRows.Scan(&raw); err != nil {
			delRows.Close()
			return stats, fmt.Errorf("scan deleted files: %w", err)
		}
		deletedTotal += len(unmarshalStringSlice(raw))
	}
	if err := delRows.Err(); err != nil {
		delRows.Close()
		return stats, fmt.Errorf("iterate deleted files: %w", err)
	}
	delRows.Close()
	stats.Totals.DeletedJunk = deletedTotal

	now := time.Now().In(time.Local)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	start := today.AddDate(0, 0, -13)

	daily := make([]DailyStat, 14)
	indexByDate := make(map[string]int, 14)
	for i := 0; i < 14; i++ {
		dateStr := start.AddDate(0, 0, i).Format("2006-01-02")
		daily[i] = DailyStat{Date: dateStr}
		indexByDate[dateStr] = i
	}

	histRows, err := d.sqlDB.QueryContext(
		ctx,
		`SELECT ts, media_type, action FROM history WHERE dry_run = 0 AND ts >= ?`,
		start.Unix(),
	)
	if err != nil {
		return stats, fmt.Errorf("query daily stats: %w", err)
	}
	defer histRows.Close()

	for histRows.Next() {
		var (
			ts        int64
			mediaType string
			action    string
		)
		if err := histRows.Scan(&ts, &mediaType, &action); err != nil {
			return stats, fmt.Errorf("scan daily stat: %w", err)
		}
		dateStr := time.Unix(ts, 0).In(time.Local).Format("2006-01-02")
		idx, ok := indexByDate[dateStr]
		if !ok {
			continue
		}
		switch action {
		case "ingested":
			switch mediaType {
			case "jav":
				daily[idx].Jav++
			case "cn":
				daily[idx].Cn++
			}
		case "review":
			daily[idx].Review++
		}
	}
	if err := histRows.Err(); err != nil {
		return stats, fmt.Errorf("iterate daily stats: %w", err)
	}

	stats.Daily14d = daily
	return stats, nil
}

// UpsertReviewItem inserts or updates a review_queue record keyed by SourceKey.
func (d *DB) UpsertReviewItem(ctx context.Context, item *ReviewItem) error {
	if item == nil {
		return errors.New("review item is nil")
	}
	if strings.TrimSpace(item.SourceKey) == "" {
		return errors.New("review item source_key is required")
	}
	now := time.Now().Unix()
	if item.CreatedAt == 0 {
		item.CreatedAt = now
	}
	item.UpdatedAt = now
	if strings.TrimSpace(item.Status) == "" {
		item.Status = "pending"
	}
	if item.FilesJSON == "" {
		item.FilesJSON = "[]"
	}
	if item.ScrapedJSON == "" {
		item.ScrapedJSON = "{}"
	}
	if item.PreviewFilesJSON == "" {
		item.PreviewFilesJSON = "[]"
	}
	if item.DeletedFilesJSON == "" {
		item.DeletedFilesJSON = "[]"
	}

	row := d.sqlDB.QueryRowContext(
		ctx,
		`INSERT INTO review_queue (
			source_key, source_dir, source_id, source_name, is_dir, route_hint,
			files_json, detected_type, detected_number, jav_suffix, reason, status,
			manual_number, manual_type, scraped_json, preview_target_dir,
			preview_files_json, deleted_files_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(source_key) DO UPDATE SET
			source_dir = excluded.source_dir,
			source_id = excluded.source_id,
			source_name = excluded.source_name,
			is_dir = excluded.is_dir,
			route_hint = excluded.route_hint,
			files_json = excluded.files_json,
			detected_type = excluded.detected_type,
			detected_number = excluded.detected_number,
			jav_suffix = excluded.jav_suffix,
			reason = excluded.reason,
			status = CASE WHEN excluded.status != '' THEN excluded.status ELSE review_queue.status END,
			manual_number = CASE WHEN excluded.manual_number != '' THEN excluded.manual_number ELSE review_queue.manual_number END,
			manual_type = CASE WHEN excluded.manual_type != '' THEN excluded.manual_type ELSE review_queue.manual_type END,
			scraped_json = excluded.scraped_json,
			preview_target_dir = excluded.preview_target_dir,
			preview_files_json = excluded.preview_files_json,
			deleted_files_json = excluded.deleted_files_json,
			updated_at = excluded.updated_at
		RETURNING id, created_at, updated_at, status, manual_number, manual_type`,
		item.SourceKey, item.SourceDir, item.SourceID, item.SourceName, boolToInt(item.IsDir),
		item.RouteHint, item.FilesJSON, item.DetectedType, item.DetectedNumber,
		item.JavSuffix, item.Reason, item.Status, item.ManualNumber, item.ManualType,
		item.ScrapedJSON, item.PreviewTargetDir, item.PreviewFilesJSON,
		item.DeletedFilesJSON, item.CreatedAt, item.UpdatedAt,
	)
	if err := row.Scan(
		&item.ID, &item.CreatedAt, &item.UpdatedAt,
		&item.Status, &item.ManualNumber, &item.ManualType,
	); err != nil {
		return fmt.Errorf("upsert review item %q: %w", item.SourceKey, err)
	}
	return nil
}

// GetReviewItem fetches a single review item by ID.
func (d *DB) GetReviewItem(ctx context.Context, id int64) (*ReviewItem, error) {
	row := d.sqlDB.QueryRowContext(
		ctx,
		`SELECT
			id, source_key, source_dir, source_id, source_name, is_dir, route_hint,
			files_json, detected_type, detected_number, jav_suffix, reason, status,
			manual_number, manual_type, scraped_json, preview_target_dir,
			preview_files_json, deleted_files_json, created_at, updated_at
		FROM review_queue WHERE id = ?`,
		id,
	)
	item, err := scanReviewRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get review item %d: %w", id, err)
	}
	return &item, nil
}

// GetReviewItemBySourceKey fetches a single review item by its unique source_key.
func (d *DB) GetReviewItemBySourceKey(ctx context.Context, sourceKey string) (*ReviewItem, error) {
	row := d.sqlDB.QueryRowContext(
		ctx,
		`SELECT
			id, source_key, source_dir, source_id, source_name, is_dir, route_hint,
			files_json, detected_type, detected_number, jav_suffix, reason, status,
			manual_number, manual_type, scraped_json, preview_target_dir,
			preview_files_json, deleted_files_json, created_at, updated_at
		FROM review_queue WHERE source_key = ?`,
		sourceKey,
	)
	item, err := scanReviewRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get review item by source_key %q: %w", sourceKey, err)
	}
	return &item, nil
}

// ListReviewItems returns review items filtered by status (empty or "all" returns all items).
func (d *DB) ListReviewItems(ctx context.Context, status string) ([]ReviewItem, error) {
	status = strings.TrimSpace(status)
	var (
		query string
		args  []any
	)
	if status == "" || strings.EqualFold(status, "all") {
		query = `SELECT
			id, source_key, source_dir, source_id, source_name, is_dir, route_hint,
			files_json, detected_type, detected_number, jav_suffix, reason, status,
			manual_number, manual_type, scraped_json, preview_target_dir,
			preview_files_json, deleted_files_json, created_at, updated_at
		FROM review_queue ORDER BY updated_at DESC, id DESC`
	} else {
		query = `SELECT
			id, source_key, source_dir, source_id, source_name, is_dir, route_hint,
			files_json, detected_type, detected_number, jav_suffix, reason, status,
			manual_number, manual_type, scraped_json, preview_target_dir,
			preview_files_json, deleted_files_json, created_at, updated_at
		FROM review_queue WHERE status = ? ORDER BY updated_at DESC, id DESC`
		args = append(args, status)
	}

	rows, err := d.sqlDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list review items: %w", err)
	}
	defer rows.Close()

	out := make([]ReviewItem, 0)
	for rows.Next() {
		item, err := scanReviewRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan review item: %w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate review items: %w", err)
	}
	return out, nil
}

// UpdateReviewItemStatus updates the status and updated_at timestamp of a review item.
func (d *DB) UpdateReviewItemStatus(ctx context.Context, id int64, status string) error {
	res, err := d.sqlDB.ExecContext(
		ctx,
		`UPDATE review_queue SET status = ?, updated_at = ? WHERE id = ?`,
		status, time.Now().Unix(), id,
	)
	if err != nil {
		return fmt.Errorf("update review item status %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// UpdateReviewItemScrape updates manual scrape inputs and generated preview metadata for a review item.
func (d *DB) UpdateReviewItemScrape(ctx context.Context, id int64, upd ReviewScrapeUpdate) error {
	scraped := upd.ScrapedJSON
	if scraped == "" {
		scraped = "{}"
	}
	previewFiles := upd.PreviewFilesJSON
	if previewFiles == "" {
		previewFiles = "[]"
	}
	deletedFiles := upd.DeletedFilesJSON
	if deletedFiles == "" {
		deletedFiles = "[]"
	}

	res, err := d.sqlDB.ExecContext(
		ctx,
		`UPDATE review_queue SET
			manual_number = ?,
			manual_type = ?,
			jav_suffix = ?,
			reason = ?,
			scraped_json = ?,
			preview_target_dir = ?,
			preview_files_json = ?,
			deleted_files_json = ?,
			updated_at = ?
		WHERE id = ?`,
		upd.ManualNumber, upd.ManualType, upd.JavSuffix, upd.Reason,
		scraped, upd.PreviewTargetDir, previewFiles, deletedFiles,
		time.Now().Unix(), id,
	)
	if err != nil {
		return fmt.Errorf("update review item scrape %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// InsertLog inserts a log entry and prunes old rows when exceeding the retention cap (10,000 rows).
func (d *DB) InsertLog(ctx context.Context, entry *LogEntry) error {
	if entry == nil {
		return errors.New("log entry is nil")
	}
	if entry.Ts == 0 {
		entry.Ts = time.Now().Unix()
	}
	if entry.Level == "" {
		entry.Level = "INFO"
	}

	res, err := d.sqlDB.ExecContext(
		ctx,
		`INSERT INTO logs (ts, level, module, run_id, message) VALUES (?, ?, ?, ?, ?)`,
		entry.Ts, entry.Level, entry.Module, entry.RunID, entry.Message,
	)
	if err != nil {
		return fmt.Errorf("insert log: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("log last insert id: %w", err)
	}
	entry.ID = id

	maxLogs := d.maxLogs
	if maxLogs <= 0 {
		maxLogs = defaultMaxLogs
	}
	if d.logCount.Add(1) > maxLogs {
		if err := d.pruneLogsLocked(ctx, maxLogs); err != nil {
			return err
		}
	}
	return nil
}

func (d *DB) pruneLogsLocked(ctx context.Context, keep int64) error {
	d.pruneMu.Lock()
	defer d.pruneMu.Unlock()

	if d.logCount.Load() <= keep {
		return nil
	}
	res, err := d.sqlDB.ExecContext(
		ctx,
		`DELETE FROM logs WHERE id <= (SELECT id FROM logs ORDER BY id DESC LIMIT 1 OFFSET ?)`,
		keep,
	)
	if err != nil {
		return fmt.Errorf("prune logs: %w", err)
	}
	affected, err := res.RowsAffected()
	if err == nil && affected > 0 {
		newCount := d.logCount.Add(-affected)
		if newCount < 0 {
			d.logCount.Store(keep)
		}
		return nil
	}

	var exact int64
	if err := d.sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM logs`).Scan(&exact); err == nil {
		d.logCount.Store(exact)
	}
	return nil
}

// QueryLogs returns the most recent logs matching level and substring query, ordered newest-first.
func (d *DB) QueryLogs(ctx context.Context, limit int, level, query string) ([]LogEntry, error) {
	if limit <= 0 {
		limit = defaultLogsLimit
	}
	clauses := make([]string, 0, 2)
	args := make([]any, 0, 4)

	if lvl := strings.TrimSpace(level); lvl != "" {
		clauses = append(clauses, `UPPER(level) = UPPER(?)`)
		args = append(args, lvl)
	}
	if q := strings.TrimSpace(query); q != "" {
		pat := "%" + escapeLike(q) + "%"
		clauses = append(clauses, `(message LIKE ? ESCAPE '\' OR module LIKE ? ESCAPE '\')`)
		args = append(args, pat, pat)
	}

	whereSQL := ""
	if len(clauses) > 0 {
		whereSQL = "WHERE " + strings.Join(clauses, " AND ")
	}
	args = append(args, limit)

	rows, err := d.sqlDB.QueryContext(
		ctx,
		`SELECT id, ts, level, module, run_id, message FROM logs `+whereSQL+` ORDER BY id DESC LIMIT ?`,
		args...,
	)
	if err != nil {
		return nil, fmt.Errorf("query logs: %w", err)
	}
	defer rows.Close()

	out := make([]LogEntry, 0)
	for rows.Next() {
		var item LogEntry
		if err := rows.Scan(&item.ID, &item.Ts, &item.Level, &item.Module, &item.RunID, &item.Message); err != nil {
			return nil, fmt.Errorf("scan log: %w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate logs: %w", err)
	}
	return out, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanReviewRow(s rowScanner) (ReviewItem, error) {
	var (
		item     ReviewItem
		isDirInt int
	)
	err := s.Scan(
		&item.ID, &item.SourceKey, &item.SourceDir, &item.SourceID, &item.SourceName,
		&isDirInt, &item.RouteHint, &item.FilesJSON, &item.DetectedType,
		&item.DetectedNumber, &item.JavSuffix, &item.Reason, &item.Status,
		&item.ManualNumber, &item.ManualType, &item.ScrapedJSON, &item.PreviewTargetDir,
		&item.PreviewFilesJSON, &item.DeletedFilesJSON, &item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		return item, err
	}
	item.IsDir = isDirInt != 0
	return item, nil
}

func buildHistoryWhere(f HistoryFilter) (string, []any) {
	clauses := make([]string, 0, 4)
	args := make([]any, 0, 7)

	if mt := strings.TrimSpace(f.MediaType); mt != "" {
		clauses = append(clauses, `media_type = ?`)
		args = append(args, mt)
	}
	if act := strings.TrimSpace(f.Action); act != "" {
		clauses = append(clauses, `action = ?`)
		args = append(args, act)
	}
	if f.OnlyLive {
		clauses = append(clauses, `dry_run = 0`)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		pat := "%" + escapeLike(q) + "%"
		clauses = append(clauses, `(original_name LIKE ? ESCAPE '\' OR jav_number LIKE ? ESCAPE '\' OR jav_title LIKE ? ESCAPE '\' OR target_dir LIKE ? ESCAPE '\')`)
		args = append(args, pat, pat, pat, pat)
	}

	if actor := strings.TrimSpace(f.Actor); actor != "" {
		// jav_actors is stored via json.Marshal, so encode the needle the same way before LIKE.
		needle := actor
		if b, err := json.Marshal(actor); err == nil && len(b) >= 2 {
			needle = string(b[1 : len(b)-1])
		}
		clauses = append(clauses, `jav_actors LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(needle)+"%")
	}
	if prov := strings.TrimSpace(f.Provider); prov != "" {
		clauses = append(clauses, `jav_provider = ? COLLATE NOCASE`)
		args = append(args, prov)
	}
	if suf := strings.ToUpper(strings.Trim(strings.TrimSpace(f.Suffix), "-")); suf != "" {
		clauses = append(clauses, `UPPER(jav_suffix) LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(suf)+"%")
	}

	if len(clauses) == 0 {
		return "", args
	}
	return "WHERE " + strings.Join(clauses, " AND "), args
}

// GetLibrarySummary aggregates live (non dry-run) successfully ingested records:
// top 20 actors, providers, C/U suffix counts and the dashboard totals.
func (d *DB) GetLibrarySummary(ctx context.Context) (LibrarySummary, error) {
	sum := LibrarySummary{
		Actors:       []NameCount{},
		Providers:    []NameCount{},
		SuffixCounts: map[string]int{"C": 0, "U": 0, "UC": 0, "none": 0},
	}

	stats, err := d.GetDashboardStats(ctx)
	if err != nil {
		return sum, err
	}
	sum.Totals = stats.Totals

	rows, err := d.sqlDB.QueryContext(
		ctx,
		`SELECT jav_actors, jav_provider, jav_suffix FROM history WHERE dry_run = 0 AND action = 'ingested'`,
	)
	if err != nil {
		return sum, fmt.Errorf("query library summary: %w", err)
	}
	defer rows.Close()

	actorCounts := map[string]int{}
	providerCounts := map[string]int{}
	for rows.Next() {
		var actorsJSON, provider, suffix string
		if err := rows.Scan(&actorsJSON, &provider, &suffix); err != nil {
			return sum, fmt.Errorf("scan library summary: %w", err)
		}
		seen := map[string]struct{}{}
		for _, a := range unmarshalStringSlice(actorsJSON) {
			a = strings.TrimSpace(a)
			if a == "" {
				continue
			}
			if _, dup := seen[a]; dup {
				continue
			}
			seen[a] = struct{}{}
			actorCounts[a]++
		}
		if p := strings.TrimSpace(provider); p != "" {
			providerCounts[p]++
		}
		suf := strings.ToUpper(suffix)
		hasC, hasU := strings.Contains(suf, "C"), strings.Contains(suf, "U")
		if hasC {
			sum.SuffixCounts["C"]++
		}
		if hasU {
			sum.SuffixCounts["U"]++
		}
		switch {
		case hasC && hasU:
			sum.SuffixCounts["UC"]++
		case !hasC && !hasU:
			sum.SuffixCounts["none"]++
		}
	}
	if err := rows.Err(); err != nil {
		return sum, fmt.Errorf("iterate library summary: %w", err)
	}

	sum.Actors = topNameCounts(actorCounts, 20)
	sum.Providers = topNameCounts(providerCounts, 0)
	return sum, nil
}

// topNameCounts sorts by count desc then name asc; limit <= 0 keeps everything.
func topNameCounts(m map[string]int, limit int) []NameCount {
	out := make([]NameCount, 0, len(m))
	for name, c := range m {
		out = append(out, NameCount{Name: name, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func escapeLike(s string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(s)
}

func marshalStringSlice(in []string) (string, error) {
	if in == nil {
		return "[]", nil
	}
	b, err := json.Marshal(in)
	if err != nil {
		return "[]", err
	}
	return string(b), nil
}

func unmarshalStringSlice(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (d *DB) ensureColumn(ctx context.Context, table, colName, colDef string) error {
	rows, err := d.sqlDB.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			cid        int
			name       string
			typ        string
			notNull    int
			defaultVal sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultVal, &pk); err != nil {
			return err
		}
		if strings.EqualFold(name, colName) {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	_, err = d.sqlDB.ExecContext(ctx, fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, colName, colDef))
	return err
}
