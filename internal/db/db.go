package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	_ "modernc.org/sqlite"
)

const (
	configKVKey            = "app_config"
	defaultMaxLogs         = 10000
	defaultRunsLimit       = 30
	defaultLogsLimit       = 200
	defaultPageSize        = 25
	maxHistoryPageSize     = 500
	defaultRecentCNLimit   = 200
	defaultLinkCheckLimit  = 50
	defaultDeadLinkLimit   = 200
	defaultEmbyVerifyLimit = 50
	sqliteHeaderMagic      = "SQLite format 3\x00"

	historySelectCols = `
		id, run_id, ts, dry_run, media_type, action, original_name, source_path,
		jav_number, jav_provider, jav_id, jav_title, jav_actors, jav_cover_url,
		jav_suffix, target_dir, kept_files, deleted_files, ai_used, message,
		cover_file, cover_source, target_dir_id, primary_file_id,
		file_size, quality_tier, quality_json, fingerprint, suspect_reason,
		last_checked_at, link_status, emby_status,
		user_rating, user_tags, emby_item_id`

	reviewSelectCols = `
		id, source_key, source_dir, source_id, source_name, is_dir, route_hint,
		files_json, detected_type, detected_number, jav_suffix, reason, status,
		manual_number, manual_type, manual_title, manual_target_dir, manual_target_dir_mode,
		scraped_json, preview_target_dir,
		preview_files_json, deleted_files_json, created_at, updated_at,
		plan_id,
		COALESCE((SELECT p.organize_mode FROM organize_plans p WHERE p.id = review_queue.plan_id), ''),
		COALESCE((SELECT p.status FROM organize_plans p WHERE p.id = review_queue.plan_id), ''),
		COALESCE((SELECT p.plan_json FROM organize_plans p WHERE p.id = review_queue.plan_id), '')`
)

var (
	backupNameRegex = regexp.MustCompile(`^kurakeep-[0-9]{8}-[0-9]{6}(-[a-z0-9_-]+)?\.db$`)
	backupTagRegex  = regexp.MustCompile(`[^a-z0-9_-]+`)
)

// DB wraps the SQLite database connection and provides domain persistence methods.
type DB struct {
	connMu     sync.RWMutex
	backupMu   sync.Mutex
	leaseMu    sync.Mutex
	sqlDB      *sql.DB
	dataDir    string
	path       string
	maxLogs    int64
	logCount   atomic.Int64
	pruneMu    sync.Mutex
	logSinksMu sync.RWMutex
	logSinks   []func(LogEntry)
	itemLeases map[int64]int
	dirLeases  map[string]int

	dashboard    summaryCache[DashboardStats]
	library      summaryCache[LibrarySummary]
	panelHistory summaryCache[panelHistoryStats]
	ingested     summaryCache[int]
}

func normalizeMediaDirLeaseKey(scope, dir string) string {
	cleanDir := normalizeMigrationPath(dir)
	if strings.TrimSpace(dir) == "" || cleanDir == "" {
		return ""
	}
	return NormalizeStorageScope(scope) + "::" + strings.ToLower(cleanDir)
}

// AcquireMediaItemLease acquires an in-process refcounted lease protecting itemID from scan pruning.
func (d *DB) AcquireMediaItemLease(itemID int64) func() {
	if d == nil || itemID <= 0 {
		return func() {}
	}
	d.leaseMu.Lock()
	if d.itemLeases == nil {
		d.itemLeases = make(map[int64]int)
	}
	d.itemLeases[itemID]++
	d.leaseMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			d.leaseMu.Lock()
			defer d.leaseMu.Unlock()
			if d.itemLeases == nil {
				return
			}
			if n := d.itemLeases[itemID]; n <= 1 {
				delete(d.itemLeases, itemID)
			} else {
				d.itemLeases[itemID] = n - 1
			}
		})
	}
}

// AcquireMediaDirLease acquires an in-process refcounted lease protecting (scope, dir) from scan pruning.
func (d *DB) AcquireMediaDirLease(scope, dir string) func() {
	if d == nil || strings.TrimSpace(dir) == "" {
		return func() {}
	}
	key := normalizeMediaDirLeaseKey(scope, dir)
	if key == "" {
		return func() {}
	}
	d.leaseMu.Lock()
	if d.dirLeases == nil {
		d.dirLeases = make(map[string]int)
	}
	d.dirLeases[key]++
	d.leaseMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			d.leaseMu.Lock()
			defer d.leaseMu.Unlock()
			if d.dirLeases == nil {
				return
			}
			if n := d.dirLeases[key]; n <= 1 {
				delete(d.dirLeases, key)
			} else {
				d.dirLeases[key] = n - 1
			}
		})
	}
}

// IsMediaItemLocked reports whether itemID currently holds at least one active in-process lease.
func (d *DB) IsMediaItemLocked(itemID int64) bool {
	if d == nil || itemID <= 0 {
		return false
	}
	d.leaseMu.Lock()
	defer d.leaseMu.Unlock()
	return d.itemLeases[itemID] > 0
}

// IsMediaDirLocked reports whether (scope, dir) currently holds at least one active in-process lease.
func (d *DB) IsMediaDirLocked(scope, dir string) bool {
	if d == nil || strings.TrimSpace(dir) == "" {
		return false
	}
	key := normalizeMediaDirLeaseKey(scope, dir)
	if key == "" {
		return false
	}
	d.leaseMu.Lock()
	defer d.leaseMu.Unlock()
	return d.dirLeases[key] > 0
}

// BackupInfo describes a persisted SQLite backup file in BackupDir.
type BackupInfo struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"created_at"`
}

// RunRecord represents a single organizer execution run stored in the runs table.
type RunRecord struct {
	ID             int64          `json:"id"`
	Mode           string         `json:"mode"`
	Trigger        string         `json:"trigger"`
	Status         string         `json:"status"`
	StartedAt      int64          `json:"started_at"`
	FinishedAt     int64          `json:"finished_at"`
	EntriesTotal   int            `json:"entries_total"`
	IngestedCount  int            `json:"ingested_count"`
	CategoryCounts map[string]int `json:"category_counts,omitempty"`
	JavCount       int            `json:"jav_count"`
	CnCount        int            `json:"cn_count"`
	SkippedCount   int            `json:"skipped_count"`
	ReviewCount    int            `json:"review_count"`
	DeletedCount   int            `json:"deleted_count"`
	OpsUsed        int            `json:"ops_used"`
	AiCalls        int            `json:"ai_calls"`
	AiFailures     int            `json:"ai_failures"`
	ErrorMsg       string         `json:"error_msg"`
}

// HistoryItem represents a single media processing record stored in the history table.
type HistoryItem struct {
	// StorageScope binds the synchronous index write to the storage that performed the ingest.
	StorageScope  string   `json:"-"`
	ID            int64    `json:"id"`
	RunID         int64    `json:"run_id"`
	Ts            int64    `json:"ts"`
	DryRun        bool     `json:"dry_run"`
	MediaType     string   `json:"media_type"`
	Action        string   `json:"action"`
	OriginalName  string   `json:"original_name"`
	SourcePath    string   `json:"source_path"`
	JavNumber     string   `json:"jav_number"`
	JavProvider   string   `json:"jav_provider"`
	JavID         string   `json:"jav_id"`
	JavTitle      string   `json:"jav_title"`
	JavActors     []string `json:"jav_actors"`
	JavCoverURL   string   `json:"jav_cover_url"`
	JavSuffix     string   `json:"jav_suffix"`
	TargetDir     string   `json:"target_dir"`
	KeptFiles     []string `json:"kept_files"`
	DeletedFiles  []string `json:"deleted_files"`
	AiUsed        bool     `json:"ai_used"`
	Message       string   `json:"message"`
	CoverFile     string   `json:"cover_file"`
	CoverSource   string   `json:"cover_source"`
	TargetDirID   string   `json:"target_dir_id"`
	PrimaryFileID string   `json:"primary_file_id"`
	FileSize      int64    `json:"file_size"`
	QualityTier   string   `json:"quality_tier"`
	QualityJSON   string   `json:"quality_json"`
	Fingerprint   string   `json:"fingerprint"`
	SuspectReason string   `json:"suspect_reason"`
	LastCheckedAt int64    `json:"last_checked_at"`
	LinkStatus    string   `json:"link_status"`
	EmbyStatus    string   `json:"emby_status"`
	UserRating    int      `json:"user_rating"`
	UserTags      []string `json:"user_tags"`
	EmbyItemID    string   `json:"emby_item_id"`
}

// HistoryFilter filters and paginates history queries.
type HistoryFilter struct {
	RunID     int64  `json:"run_id,omitempty"`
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
	Suffix      string `json:"suffix"`
	Quality     string `json:"quality"`
	LinkStatus  string `json:"link_status"`
	EmbyStatus  string `json:"emby_status"`
	SuspectOnly bool   `json:"suspect_only"`
	MinRating   int    `json:"min_rating"`
	Tag         string `json:"tag"`
	Sort        string `json:"sort,omitempty"`
}

// NameCount is a name with its occurrence count.
type NameCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// LibrarySummary aggregates the successfully ingested library for filter chips and overview cards.
type LibrarySummary struct {
	Actors        []NameCount     `json:"actors"`
	Providers     []NameCount     `json:"providers"`
	SuffixCounts  map[string]int  `json:"suffix_counts"`
	QualityCounts map[string]int  `json:"quality_counts"`
	Totals        Totals          `json:"totals"`
	TotalBytes    int64           `json:"total_bytes"`
	ActorStats    []ActorStat     `json:"actor_stats"`
	StorageLedger []StorageBucket `json:"storage_ledger"`
	Tags          []NameCount     `json:"tags"`
}

// Totals contains aggregate dashboard counters.
type Totals struct {
	TotalIngested int            `json:"total_ingested"`
	JavIngested   int            `json:"jav_ingested"`
	CnIngested    int            `json:"cn_ingested"`
	ByCategory    map[string]int `json:"by_category"`
	PendingReview int            `json:"pending_review"`
	DeletedJunk   int            `json:"deleted_junk"`
}

// DailyStat contains per-day aggregated counts for the 14-day dashboard chart.
type DailyStat struct {
	Date       string         `json:"date"`
	Jav        int            `json:"jav"`
	Cn         int            `json:"cn"`
	ByCategory map[string]int `json:"by_category"`
	Review     int            `json:"review"`
}

// DashboardStats bundles overview totals and the 14-day daily series.
type DashboardStats struct {
	Totals   Totals      `json:"totals"`
	Daily14d []DailyStat `json:"daily_14d"`
}

// ReviewItem represents an entry waiting for manual confirmation or re-scraping in review_queue.
type ReviewItem struct {
	ID               int64  `json:"id"`
	PlanID           int64  `json:"plan_id"`
	OrganizeMode     string `json:"organize_mode,omitempty"`
	PlanStatus       string `json:"plan_status,omitempty"`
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
	ManualNumber        string `json:"manual_number"`
	ManualType          string `json:"manual_type"`
	ManualTitle         string `json:"manual_title"`
	ManualTargetDir     string `json:"manual_target_dir"`
	ManualTargetDirMode string `json:"manual_target_dir_mode"`
	ScrapedJSON         string `json:"scraped_json"`
	PreviewTargetDir   string `json:"preview_target_dir"`
	PreviewFilesJSON   string `json:"preview_files_json"`
	DeletedFilesJSON   string `json:"deleted_files_json"`
	ProtectedFilesJSON string `json:"protected_files_json,omitempty"`
	CreatedAt          int64  `json:"created_at"`
	UpdatedAt          int64  `json:"updated_at"`
}

// ReviewScrapeUpdate updates manual scrape metadata and preview fields for a review item.
type ReviewScrapeUpdate struct {
	ManualNumber        string
	ManualType          string
	ManualTitle         string
	ManualTargetDir     string
	ManualTargetDirMode string
	JavSuffix           string
	Reason              string
	ScrapedJSON         string
	PreviewTargetDir    string
	PreviewFilesJSON    string
	DeletedFilesJSON    string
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

// LogFilter specifies query filters for logs retrieval.
type LogFilter struct {
	Limit    int
	Level    string
	Module   string
	Query    string
	RunID    *int64
	BeforeID int64
}

// Open opens (or creates) {dataDir}/kurakeep.db, configures SQLite PRAGMAs, and initializes all tables.
func Open(dataDir string) (*DB, error) {
	trimmed := strings.TrimSpace(dataDir)
	if trimmed == "" {
		trimmed = "./data"
	}

	var (
		dbPath      string
		resolvedDir string
	)
	if trimmed == ":memory:" {
		dbPath = ":memory:"
	} else {
		if err := os.MkdirAll(trimmed, 0o755); err != nil {
			return nil, fmt.Errorf("create data dir %q: %w", trimmed, err)
		}
		resolvedDir = filepath.Clean(trimmed)
		dbPath = filepath.Join(resolvedDir, "kurakeep.db")
	}

	sqlDB, err := openSingleConnSQLite(dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", dbPath, err)
	}

	d := &DB{
		sqlDB:   sqlDB,
		dataDir: resolvedDir,
		path:    dbPath,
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
	if d == nil {
		return nil
	}
	d.connMu.Lock()
	defer d.connMu.Unlock()
	if d.sqlDB == nil {
		return nil
	}
	err := d.sqlDB.Close()
	d.sqlDB = nil
	return err
}

func (d *DB) rlockDB() (*sql.DB, error) {
	d.connMu.RLock()
	if d.sqlDB == nil {
		d.connMu.RUnlock()
		return nil, errors.New("database is closed")
	}
	return d.sqlDB, nil
}

func (d *DB) init(ctx context.Context) error {
	// Restore can replace the file with a different library at the same revision.
	d.dashboard.entry.Store(nil)
	d.library.entry.Store(nil)
	d.panelHistory.entry.Store(nil)
	d.ingested.entry.Store(nil)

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
	ingested_count INTEGER NOT NULL DEFAULT 0,
	category_counts TEXT NOT NULL DEFAULT '{}',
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
	primary_file_id TEXT NOT NULL DEFAULT '',
	file_size INTEGER NOT NULL DEFAULT 0,
	quality_tier TEXT NOT NULL DEFAULT '',
	quality_json TEXT NOT NULL DEFAULT '',
	fingerprint TEXT NOT NULL DEFAULT '',
	suspect_reason TEXT NOT NULL DEFAULT '',
	last_checked_at INTEGER NOT NULL DEFAULT 0,
	link_status TEXT NOT NULL DEFAULT '',
	emby_status TEXT NOT NULL DEFAULT '',
	user_rating INTEGER NOT NULL DEFAULT 0,
	user_tags TEXT NOT NULL DEFAULT '[]',
	emby_item_id TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_history_ts ON history(ts DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_history_run_ts ON history(run_id, ts DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_history_stats ON history(dry_run, action, media_type, ts);

CREATE TABLE IF NOT EXISTS review_queue (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	plan_id INTEGER NOT NULL DEFAULT 0,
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
	manual_title TEXT NOT NULL DEFAULT '',
	manual_target_dir TEXT NOT NULL DEFAULT '',
	manual_target_dir_mode TEXT NOT NULL DEFAULT '',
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
CREATE INDEX IF NOT EXISTS idx_logs_run_id ON logs(run_id, id DESC);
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
		{"history", "file_size", "INTEGER NOT NULL DEFAULT 0"},
		{"history", "quality_tier", "TEXT NOT NULL DEFAULT ''"},
		{"history", "quality_json", "TEXT NOT NULL DEFAULT ''"},
		{"history", "fingerprint", "TEXT NOT NULL DEFAULT ''"},
		{"history", "suspect_reason", "TEXT NOT NULL DEFAULT ''"},
		{"history", "last_checked_at", "INTEGER NOT NULL DEFAULT 0"},
		{"history", "link_status", "TEXT NOT NULL DEFAULT ''"},
		{"history", "emby_status", "TEXT NOT NULL DEFAULT ''"},
		{"history", "user_rating", "INTEGER NOT NULL DEFAULT 0"},
		{"history", "user_tags", "TEXT NOT NULL DEFAULT '[]'"},
		{"history", "emby_item_id", "TEXT NOT NULL DEFAULT ''"},
		{"review_queue", "manual_title", "TEXT NOT NULL DEFAULT ''"},
		{"review_queue", "manual_target_dir", "TEXT NOT NULL DEFAULT ''"},
		{"review_queue", "manual_target_dir_mode", "TEXT NOT NULL DEFAULT ''"},
		{"review_queue", "plan_id", "INTEGER NOT NULL DEFAULT 0"},
		{"runs", "ingested_count", "INTEGER NOT NULL DEFAULT 0"},
		{"runs", "category_counts", "TEXT NOT NULL DEFAULT '{}'"},
	}
	for _, mig := range migrations {
		if err := d.ensureColumn(ctx, mig.table, mig.column, mig.def); err != nil {
			return fmt.Errorf("migrate column %s.%s: %w", mig.table, mig.column, err)
		}
	}

	postMigrationIndexes := []string{
		`CREATE INDEX IF NOT EXISTS idx_history_quality ON history(quality_tier);`,
		`CREATE INDEX IF NOT EXISTS idx_history_fingerprint ON history(fingerprint);`,
		`CREATE INDEX IF NOT EXISTS idx_history_checked ON history(last_checked_at);`,
		`CREATE INDEX IF NOT EXISTS idx_history_feed ON history(dry_run, action, ts DESC, id DESC, media_type);`,
		`CREATE INDEX IF NOT EXISTS idx_history_panel_status ON history(dry_run, action, link_status COLLATE NOCASE, emby_status, file_size, quality_tier)
			WHERE dry_run = 0 AND action = 'ingested';`,
		`CREATE INDEX IF NOT EXISTS idx_history_deleted ON history(dry_run, deleted_files)
			WHERE dry_run = 0 AND deleted_files != '' AND deleted_files != '[]';`,
	}
	for _, idxStmt := range postMigrationIndexes {
		if _, err := d.sqlDB.ExecContext(ctx, idxStmt); err != nil {
			return fmt.Errorf("create index %q: %w", idxStmt, err)
		}
	}
	if _, err := d.sqlDB.ExecContext(ctx, summaryRevisionSchema); err != nil {
		return fmt.Errorf("init summary revision: %w", err)
	}

	if err := d.initV1Tables(ctx); err != nil {
		return err
	}
	if err := d.initV2Tables(ctx); err != nil {
		return err
	}
	if err := d.migrateV1ToV2(ctx); err != nil {
		return err
	}

	if _, err := d.deduplicatePendingReviewItemsLocked(ctx, d.sqlDB); err != nil {
		return fmt.Errorf("deduplicate pending review items: %w", err)
	}

	nowUnix := time.Now().Unix()
	if _, err := d.sqlDB.ExecContext(
		ctx,
		`UPDATE runs
		 SET status = 'failed',
		     error_msg = '进程重启，未完成任务已中止',
		     finished_at = CASE WHEN finished_at <= 0 THEN ? ELSE finished_at END
		 WHERE status = 'running'`,
		nowUnix,
	); err != nil {
		return fmt.Errorf("abort stale running runs: %w", err)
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
	sqlDB, err := d.rlockDB()
	if err != nil {
		return "", false, err
	}
	defer d.connMu.RUnlock()

	var val string
	err = sqlDB.QueryRowContext(ctx, `SELECT v FROM kv WHERE k = ?`, key).Scan(&val)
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
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	now := time.Now().Unix()
	_, err = sqlDB.ExecContext(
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
	raw, _, err := d.GetKV(ctx, configKVKey)
	if err != nil {
		return config.DefaultConfig(), err
	}
	return decodeConfig(raw)
}

func decodeConfig(raw string) (config.AppConfig, error) {
	cfg := config.DefaultConfig()
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return cfg, fmt.Errorf("unmarshal app_config: %w", err)
		}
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
	normalizeRunCounters(r)
	catJSON := marshalCategoryCounts(r.CategoryCounts)

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`INSERT INTO runs (
			mode, trigger, status, started_at, finished_at,
			entries_total, ingested_count, category_counts, jav_count, cn_count,
			skipped_count, review_count, deleted_count, ops_used, ai_calls, ai_failures, error_msg
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Mode, r.Trigger, r.Status, r.StartedAt, r.FinishedAt,
		r.EntriesTotal, r.IngestedCount, catJSON, r.JavCount, r.CnCount,
		r.SkippedCount, r.ReviewCount, r.DeletedCount, r.OpsUsed, r.AiCalls, r.AiFailures, r.ErrorMsg,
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
	normalizeRunCounters(r)
	catJSON := marshalCategoryCounts(r.CategoryCounts)

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE runs SET
			mode = ?, trigger = ?, status = ?, started_at = ?, finished_at = ?,
			entries_total = ?, ingested_count = ?, category_counts = ?, jav_count = ?, cn_count = ?,
			skipped_count = ?, review_count = ?, deleted_count = ?, ops_used = ?, ai_calls = ?, ai_failures = ?, error_msg = ?
		WHERE id = ?`,
		r.Mode, r.Trigger, r.Status, r.StartedAt, r.FinishedAt,
		r.EntriesTotal, r.IngestedCount, catJSON, r.JavCount, r.CnCount,
		r.SkippedCount, r.ReviewCount, r.DeletedCount, r.OpsUsed, r.AiCalls, r.AiFailures, r.ErrorMsg,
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
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	row := sqlDB.QueryRowContext(
		ctx,
		`SELECT id, mode, trigger, status, started_at, finished_at,
			entries_total, ingested_count, category_counts, jav_count, cn_count,
			skipped_count, review_count, deleted_count, ops_used, ai_calls, ai_failures, error_msg
		FROM runs WHERE id = ?`,
		id,
	)
	r, err := scanRunRow(row)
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

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT id, mode, trigger, status, started_at, finished_at,
			entries_total, ingested_count, category_counts, jav_count, cn_count,
			skipped_count, review_count, deleted_count, ops_used, ai_calls, ai_failures, error_msg
		FROM runs ORDER BY id DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	defer rows.Close()

	out := make([]RunRecord, 0)
	for rows.Next() {
		r, err := scanRunRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan run: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate runs: %w", err)
	}
	return out, nil
}

func normalizeRunCounters(r *RunRecord) {
	if r == nil {
		return
	}
	sumCats := 0
	for _, c := range r.CategoryCounts {
		if c > 0 {
			sumCats += c
		}
	}
	legacySum := max(0, r.JavCount) + max(0, r.CnCount)
	if r.IngestedCount < sumCats {
		r.IngestedCount = sumCats
	}
	if r.IngestedCount < legacySum {
		r.IngestedCount = legacySum
	}
}

func marshalCategoryCounts(m map[string]int) string {
	if len(m) == 0 {
		return "{}"
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func scanRunRow(s rowScanner) (RunRecord, error) {
	var (
		r       RunRecord
		catJSON string
	)
	if err := s.Scan(
		&r.ID, &r.Mode, &r.Trigger, &r.Status, &r.StartedAt, &r.FinishedAt,
		&r.EntriesTotal, &r.IngestedCount, &catJSON, &r.JavCount, &r.CnCount,
		&r.SkippedCount, &r.ReviewCount, &r.DeletedCount, &r.OpsUsed, &r.AiCalls, &r.AiFailures, &r.ErrorMsg,
	); err != nil {
		return r, err
	}
	if strings.TrimSpace(catJSON) != "" && strings.TrimSpace(catJSON) != "{}" {
		var m map[string]int
		if err := json.Unmarshal([]byte(catJSON), &m); err == nil && len(m) > 0 {
			r.CategoryCounts = m
		}
	}
	normalizeRunCounters(&r)
	return r, nil
}

// InsertHistory inserts a history record and populates item.ID and item.Ts.
func (d *DB) InsertHistory(ctx context.Context, item *HistoryItem) error {
	return d.insertHistory(ctx, item, true)
}

// AppendReplacementHistory preserves the exact file list and identity already synced by the replacement service.
func (d *DB) AppendReplacementHistory(ctx context.Context, item *HistoryItem) error {
	return d.insertHistory(ctx, item, false)
}

func (d *DB) insertHistory(ctx context.Context, item *HistoryItem, syncIndex bool) error {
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
	item.UserTags = normalizeUserTags(item.UserTags)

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
	userTagsJSON, err := marshalStringSlice(item.UserTags)
	if err != nil {
		return fmt.Errorf("marshal user_tags: %w", err)
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	act := strings.ToLower(strings.TrimSpace(item.Action))
	shouldSyncV2 := syncIndex && !item.DryRun && (act == "ingested" || act == "replaced")
	execHistoryInsert := func(exec interface {
		ExecContext(context.Context, string, ...any) (sql.Result, error)
	}) (int64, error) {
		res, execErr := exec.ExecContext(
			ctx,
			`INSERT INTO history (
				run_id, ts, dry_run, media_type, action, original_name, source_path,
				jav_number, jav_provider, jav_id, jav_title, jav_actors, jav_cover_url,
				jav_suffix, target_dir, kept_files, deleted_files, ai_used, message,
				cover_file, cover_source, target_dir_id, primary_file_id,
				file_size, quality_tier, quality_json, fingerprint, suspect_reason,
				last_checked_at, link_status, emby_status,
				user_rating, user_tags, emby_item_id
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			item.RunID, item.Ts, boolToInt(item.DryRun), item.MediaType, item.Action,
			item.OriginalName, item.SourcePath, item.JavNumber, item.JavProvider,
			item.JavID, item.JavTitle, actorsJSON, item.JavCoverURL, item.JavSuffix,
			item.TargetDir, keptJSON, deletedJSON, boolToInt(item.AiUsed), item.Message,
			item.CoverFile, item.CoverSource, item.TargetDirID, item.PrimaryFileID,
			item.FileSize, item.QualityTier, item.QualityJSON, item.Fingerprint, item.SuspectReason,
			item.LastCheckedAt, item.LinkStatus, item.EmbyStatus,
			item.UserRating, userTagsJSON, strings.TrimSpace(item.EmbyItemID),
		)
		if execErr != nil {
			return 0, fmt.Errorf("insert history: %w", execErr)
		}
		id, idErr := res.LastInsertId()
		if idErr != nil {
			return 0, fmt.Errorf("history last insert id: %w", idErr)
		}
		return id, nil
	}

	if !shouldSyncV2 && syncIndex {
		id, err := execHistoryInsert(sqlDB)
		if err != nil {
			return err
		}
		item.ID = id
		return nil
	}

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin insert history tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	id, err := execHistoryInsert(tx)
	if err != nil {
		return err
	}
	item.ID = id

	nowUnix := time.Now().Unix()
	if shouldSyncV2 {
		if err := syncHistoryItemToV2Tx(ctx, tx, *item, nowUnix, true); err != nil {
			return fmt.Errorf("sync history %d to v2 media: %w", id, err)
		}
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO kv (k, v, updated_at) VALUES (?, '1', ?)
		 ON CONFLICT(k) DO UPDATE SET v = excluded.v, updated_at = excluded.updated_at`,
		v2HistoryBackfillDoneKVKey, nowUnix,
	); err != nil {
		return fmt.Errorf("mark v2 history backfill done: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit insert history tx: %w", err)
	}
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

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, 0, err
	}
	defer d.connMu.RUnlock()

	// Keep the total and rows in the same snapshot during concurrent ingestion.
	tx, err := sqlDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	count := func(tx *sql.Tx) (int, error) {
		var total int
		err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM history `+whereSQL, args...).Scan(&total)
		return total, err
	}
	var total int
	// The default library view has one shared count across all pages.
	sortOrder := strings.TrimSpace(f.Sort)
	f.Page, f.PageSize, f.Sort = 0, 0, ""
	if f == (HistoryFilter{OnlyLive: true, Action: "ingested"}) {
		total, err = cached(ctx, tx, &d.ingested, count)
	} else {
		total, err = count(tx)
	}
	if err != nil {
		return nil, 0, fmt.Errorf("count history: %w", err)
	}
	if total == 0 || page-1 > (total-1)/pageSize {
		return []HistoryItem{}, total, nil
	}

	offset := (page - 1) * pageSize
	orderBy := ` ORDER BY ts DESC, id DESC`
	if strings.EqualFold(sortOrder, "random") {
		orderBy = ` ORDER BY CASE WHEN TRIM(COALESCE(cover_file, '')) <> '' OR TRIM(COALESCE(jav_number, '')) <> '' THEN 0 ELSE 1 END, RANDOM()`
	}
	selectQuery := `SELECT` + historySelectCols + `
	FROM history ` + whereSQL + orderBy + ` LIMIT ? OFFSET ?`

	queryArgs := append(append([]any{}, args...), pageSize, offset)
	items, err := scanHistoryRows(ctx, tx, selectQuery, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// GetHistory fetches a single history record by ID.
func (d *DB) GetHistory(ctx context.Context, id int64) (*HistoryItem, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	items, err := scanHistoryRows(
		ctx,
		sqlDB,
		`SELECT`+historySelectCols+` FROM history WHERE id = ?`,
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
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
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

// UpdateHistoryKeptFiles updates kept_files on an existing history record.
func (d *DB) UpdateHistoryKeptFiles(ctx context.Context, id int64, keptFiles []string) error {
	keptJSON, err := marshalStringSlice(keptFiles)
	if err != nil {
		return fmt.Errorf("marshal kept_files: %w", err)
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE history SET kept_files = ? WHERE id = ?`,
		keptJSON, id,
	)
	if err != nil {
		return fmt.Errorf("update history kept_files %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// UpdateHistoryQuality updates quality_tier and quality_json on an existing history record.
func (d *DB) UpdateHistoryQuality(ctx context.Context, id int64, qualityTier, qualityJSON string) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE history SET quality_tier = ?, quality_json = ? WHERE id = ?`,
		qualityTier, qualityJSON, id,
	)
	if err != nil {
		return fmt.Errorf("update history quality %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// UpdateHistorySuspect updates suspect_reason on an existing history record.
func (d *DB) UpdateHistorySuspect(ctx context.Context, id int64, reason string) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE history SET suspect_reason = ? WHERE id = ?`,
		reason, id,
	)
	if err != nil {
		return fmt.Errorf("update history suspect %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// UpdateHistoryFingerprint updates fingerprint on an existing history record.
func (d *DB) UpdateHistoryFingerprint(ctx context.Context, id int64, fp string) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE history SET fingerprint = ? WHERE id = ?`,
		fp, id,
	)
	if err != nil {
		return fmt.Errorf("update history fingerprint %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// UpdateHistoryRewash updates title, directory, kept files, cloud IDs, and fingerprint after stock rewash.
func (d *DB) UpdateHistoryRewash(
	ctx context.Context,
	id int64,
	newTitle, newTargetDir string,
	keptFiles []string,
	targetDirID, primaryFileID, fingerprint string,
) error {
	keptJSON, err := marshalStringSlice(keptFiles)
	if err != nil {
		return fmt.Errorf("marshal kept_files: %w", err)
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE history SET
			jav_title = ?,
			target_dir = ?,
			kept_files = ?,
			target_dir_id = ?,
			primary_file_id = ?,
			fingerprint = ?
		WHERE id = ?`,
		newTitle, newTargetDir, keptJSON, targetDirID, primaryFileID, fingerprint, id,
	)
	if err != nil {
		return fmt.Errorf("update history rewash %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// UpdateHistoryAction updates action and message on an existing history record.
func (d *DB) UpdateHistoryAction(ctx context.Context, id int64, action, message string) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE history SET action = ?, message = ? WHERE id = ?`,
		action, message, id,
	)
	if err != nil {
		return fmt.Errorf("update history action %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// UpdateHistoryLinkCheck updates last_checked_at and link_status on an existing history record.
func (d *DB) UpdateHistoryLinkCheck(ctx context.Context, id int64, checkedAt int64, linkStatus string) error {
	if checkedAt == 0 {
		checkedAt = time.Now().Unix()
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE history SET last_checked_at = ?, link_status = ? WHERE id = ?`,
		checkedAt, linkStatus, id,
	)
	if err != nil {
		return fmt.Errorf("update history link check %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// UpdateHistoryEmbyStatus updates emby_status on an existing history record.
func (d *DB) UpdateHistoryEmbyStatus(ctx context.Context, id int64, embyStatus string) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE history SET emby_status = ? WHERE id = ?`,
		embyStatus, id,
	)
	if err != nil {
		return fmt.Errorf("update history emby status %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ListRecentIngestedCN returns recent live-ingested CN history items ordered newest-first.
func (d *DB) ListRecentIngestedCN(ctx context.Context, limit int) ([]HistoryItem, error) {
	if limit <= 0 {
		limit = defaultRecentCNLimit
	}
	return d.ListIngestedByMediaTypes(ctx, []string{"cn"}, limit)
}

// ListIngestedByMediaTypes returns live-ingested history items matching any of mediaTypes ordered newest-first.
// When limit <= 0, all matching records are returned without truncation.
func (d *DB) ListIngestedByMediaTypes(ctx context.Context, mediaTypes []string, limit int) ([]HistoryItem, error) {
	seen := make(map[string]struct{}, len(mediaTypes))
	normTypes := make([]string, 0, len(mediaTypes))
	for _, mt := range mediaTypes {
		t := strings.ToLower(strings.TrimSpace(mt))
		if t == "" {
			continue
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		normTypes = append(normTypes, t)
	}
	if len(normTypes) == 0 {
		normTypes = []string{"cn"}
	}

	placeholders := make([]string, len(normTypes))
	args := make([]any, 0, len(normTypes)+1)
	for i, mt := range normTypes {
		placeholders[i] = "?"
		args = append(args, mt)
	}

	query := `SELECT` + historySelectCols + `
		FROM history
		WHERE dry_run = 0 AND action = 'ingested' AND LOWER(TRIM(media_type)) IN (` + strings.Join(placeholders, ", ") + `)
		ORDER BY ts DESC, id DESC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	return scanHistoryRows(ctx, sqlDB, query, args...)
}

// ListIngestedForFingerprint returns all live-ingested history records for fingerprint indexing/dedup scans.
func (d *DB) ListIngestedForFingerprint(ctx context.Context) ([]HistoryItem, error) {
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
		WHERE dry_run = 0 AND action = 'ingested'
		ORDER BY id ASC`,
	)
}

// FindIngestedByFingerprint returns all live-ingested history records matching fingerprint fp.
func (d *DB) FindIngestedByFingerprint(ctx context.Context, fp string) ([]HistoryItem, error) {
	fp = strings.TrimSpace(fp)
	if fp == "" {
		return []HistoryItem{}, nil
	}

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
		WHERE dry_run = 0 AND action = 'ingested' AND fingerprint = ?
		ORDER BY ts DESC, id DESC`,
		fp,
	)
}

// FindHistoryByTargetDir returns non-dry-run history records matching normalized targetDir, ordered by id DESC.
func (d *DB) FindHistoryByTargetDir(ctx context.Context, targetDir string) ([]HistoryItem, error) {
	normDir := normalizeMigrationPath(targetDir)
	if normDir == "" {
		return []HistoryItem{}, nil
	}
	lowerDir := strings.ToLower(normDir)
	trimmedDir := strings.TrimRight(lowerDir, "/")
	if trimmedDir == "" {
		trimmedDir = "/"
	}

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
			(LOWER(REPLACE(TRIM(target_dir), '\', '/')) = '/' AND ? = '/') OR
			LOWER(RTRIM(REPLACE(TRIM(target_dir), '\', '/'), '/')) = ?
		)
		ORDER BY id DESC`,
		lowerDir,
		trimmedDir,
	)
}

// ListHistoryForLinkCheck returns live-ingested items ordered least-recently checked first.
func (d *DB) ListHistoryForLinkCheck(ctx context.Context, limit int) ([]HistoryItem, error) {
	if limit <= 0 {
		limit = defaultLinkCheckLimit
	}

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
		WHERE dry_run = 0 AND action = 'ingested'
		ORDER BY last_checked_at ASC, id ASC LIMIT ?`,
		limit,
	)
}

// ListHistoryForLinkCheckByScope returns live-ingested items for link checking according to scope:
//   - "unchecked": WHERE dry_run = 0 AND action = 'ingested' AND last_checked_at = 0 ORDER BY id ASC (no limit when limit <= 0)
//   - "all": WHERE dry_run = 0 AND action = 'ingested' ORDER BY last_checked_at ASC, id ASC (no limit when limit <= 0)
//   - "" / "batch" / other: delegates to ListHistoryForLinkCheck(ctx, limit)
func (d *DB) ListHistoryForLinkCheckByScope(ctx context.Context, scope string, limit int) ([]HistoryItem, error) {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "unchecked":
		sqlDB, err := d.rlockDB()
		if err != nil {
			return nil, err
		}
		defer d.connMu.RUnlock()

		query := `SELECT` + historySelectCols + `
		FROM history
		WHERE dry_run = 0 AND action = 'ingested' AND last_checked_at = 0
		ORDER BY id ASC`
		if limit > 0 {
			return scanHistoryRows(ctx, sqlDB, query+` LIMIT ?`, limit)
		}
		return scanHistoryRows(ctx, sqlDB, query)
	case "all":
		sqlDB, err := d.rlockDB()
		if err != nil {
			return nil, err
		}
		defer d.connMu.RUnlock()

		query := `SELECT` + historySelectCols + `
		FROM history
		WHERE dry_run = 0 AND action = 'ingested'
		ORDER BY last_checked_at ASC, id ASC`
		if limit > 0 {
			return scanHistoryRows(ctx, sqlDB, query+` LIMIT ?`, limit)
		}
		return scanHistoryRows(ctx, sqlDB, query)
	default:
		return d.ListHistoryForLinkCheck(ctx, limit)
	}
}

// ListDeadLinkHistory returns live-ingested items whose link_status is 'missing'.
func (d *DB) ListDeadLinkHistory(ctx context.Context, limit int) ([]HistoryItem, error) {
	if limit <= 0 {
		limit = defaultDeadLinkLimit
	}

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
		WHERE dry_run = 0 AND action = 'ingested' AND link_status = 'missing'
		ORDER BY last_checked_at DESC, id DESC LIMIT ?`,
		limit,
	)
}

// ListHistoryForEmbyVerify returns live-ingested items pending Emby visibility verification.
func (d *DB) ListHistoryForEmbyVerify(ctx context.Context, limit int) ([]HistoryItem, error) {
	if limit <= 0 {
		limit = defaultEmbyVerifyLimit
	}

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
		WHERE dry_run = 0 AND action = 'ingested' AND (emby_status = '' OR emby_status = 'pending')
		ORDER BY ts DESC, id DESC LIMIT ?`,
		limit,
	)
}

// ListHistoryUnsyncedForEmbyVerify returns all live-ingested items whose Emby status is not "synced"
// (both pending and missing), prioritizing pending items first.
func (d *DB) ListHistoryUnsyncedForEmbyVerify(ctx context.Context, limit int) ([]HistoryItem, error) {
	if limit <= 0 {
		limit = defaultEmbyVerifyLimit
	}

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
		WHERE dry_run = 0 AND action = 'ingested' AND LOWER(TRIM(emby_status)) <> 'synced'
		ORDER BY CASE WHEN LOWER(TRIM(emby_status)) IN ('', 'pending') THEN 0 ELSE 1 END, ts DESC, id DESC LIMIT ?`,
		limit,
	)
}

// ListAllHistoryForExport returns all matching history items without pagination.
func (d *DB) ListAllHistoryForExport(ctx context.Context, f HistoryFilter) ([]HistoryItem, error) {
	whereSQL, args := buildHistoryWhere(f)
	selectQuery := `SELECT` + historySelectCols + `
	FROM history ` + whereSQL + ` ORDER BY ts DESC, id DESC`

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	return scanHistoryRows(ctx, sqlDB, selectQuery, args...)
}

type historyReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func scanHistoryRows(ctx context.Context, sqlDB historyReader, query string, args ...any) ([]HistoryItem, error) {
	rows, err := sqlDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query history: %w", err)
	}
	defer rows.Close()

	items := make([]HistoryItem, 0)
	for rows.Next() {
		var (
			item         HistoryItem
			dryRunInt    int
			aiUsedInt    int
			actorsJSON   string
			keptJSON     string
			deletedJSON  string
			userTagsJSON string
		)
		if err := rows.Scan(
			&item.ID, &item.RunID, &item.Ts, &dryRunInt, &item.MediaType, &item.Action,
			&item.OriginalName, &item.SourcePath, &item.JavNumber, &item.JavProvider,
			&item.JavID, &item.JavTitle, &actorsJSON, &item.JavCoverURL, &item.JavSuffix,
			&item.TargetDir, &keptJSON, &deletedJSON, &aiUsedInt, &item.Message,
			&item.CoverFile, &item.CoverSource, &item.TargetDirID, &item.PrimaryFileID,
			&item.FileSize, &item.QualityTier, &item.QualityJSON, &item.Fingerprint, &item.SuspectReason,
			&item.LastCheckedAt, &item.LinkStatus, &item.EmbyStatus,
			&item.UserRating, &userTagsJSON, &item.EmbyItemID,
		); err != nil {
			return nil, fmt.Errorf("scan history: %w", err)
		}
		item.DryRun = dryRunInt != 0
		item.AiUsed = aiUsedInt != 0
		item.JavActors = unmarshalStringSlice(actorsJSON)
		item.KeptFiles = unmarshalStringSlice(keptJSON)
		item.DeletedFiles = unmarshalStringSlice(deletedJSON)
		item.UserTags = unmarshalStringSlice(userTagsJSON)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate history: %w", err)
	}
	return items, nil
}

// GetDashboardStats computes live-run totals and the trailing 14-day daily chart series.
func (d *DB) GetDashboardStats(ctx context.Context) (DashboardStats, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return DashboardStats{}, err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return DashboardStats{}, err
	}
	defer tx.Rollback()
	return d.dashboardStatsLocked(ctx, tx)
}

func (d *DB) dashboardStatsLocked(ctx context.Context, tx *sql.Tx) (DashboardStats, error) {
	stats, err := cached(ctx, tx, &d.dashboard, func(tx *sql.Tx) (DashboardStats, error) {
		return queryDashboardHistory(ctx, tx)
	})
	if err != nil {
		return DashboardStats{}, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM review_queue WHERE `+nonTerminalReviewStatusesSQL).Scan(&stats.Totals.PendingReview); err != nil {
		return DashboardStats{}, fmt.Errorf("query pending review total: %w", err)
	}
	return stats.clone(), nil
}

func queryDashboardHistory(ctx context.Context, sqlDB *sql.Tx) (DashboardStats, error) {
	var stats DashboardStats
	stats.Totals.ByCategory = map[string]int{}

	catRows, err := sqlDB.QueryContext(
		ctx,
		`SELECT LOWER(TRIM(media_type)), COUNT(*)
		FROM history
		WHERE dry_run = 0 AND action = 'ingested'
		GROUP BY media_type`,
	)
	if err != nil {
		return stats, fmt.Errorf("query ingested totals: %w", err)
	}
	for catRows.Next() {
		var (
			mt  string
			cnt int
		)
		if err := catRows.Scan(&mt, &cnt); err != nil {
			catRows.Close()
			return stats, fmt.Errorf("scan ingested totals: %w", err)
		}
		stats.Totals.TotalIngested += cnt
		if mt != "" {
			stats.Totals.ByCategory[mt] += cnt
		}
		switch mt {
		case "jav":
			stats.Totals.JavIngested += cnt
		case "cn":
			stats.Totals.CnIngested += cnt
		}
	}
	if err := catRows.Err(); err != nil {
		catRows.Close()
		return stats, fmt.Errorf("iterate ingested totals: %w", err)
	}
	catRows.Close()

	delRows, err := sqlDB.QueryContext(
		ctx,
		`SELECT deleted_files, COUNT(*) FROM history
		 WHERE dry_run = 0 AND deleted_files != '' AND deleted_files != '[]'
		 GROUP BY deleted_files`,
	)
	if err != nil {
		return stats, fmt.Errorf("query deleted files: %w", err)
	}
	deletedTotal := 0
	for delRows.Next() {
		var raw string
		var count int
		if err := delRows.Scan(&raw, &count); err != nil {
			delRows.Close()
			return stats, fmt.Errorf("scan deleted files: %w", err)
		}
		deletedTotal += count * len(unmarshalStringSlice(raw))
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
		daily[i] = DailyStat{
			Date:       dateStr,
			ByCategory: map[string]int{},
		}
		indexByDate[dateStr] = i
	}

	histRows, err := sqlDB.QueryContext(
		ctx,
		`SELECT ts, media_type, action FROM history
		 WHERE dry_run = 0 AND action IN ('ingested', 'review') AND ts >= ? AND ts < ?`,
		start.Unix(), today.AddDate(0, 0, 1).Unix(),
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
		mt := strings.ToLower(strings.TrimSpace(mediaType))
		switch action {
		case "ingested":
			if mt != "" {
				daily[idx].ByCategory[mt]++
			}
			switch mt {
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

const (
	nonTerminalReviewStatusesSQL       = `LOWER(TRIM(status)) IN ('pending', 'matched', 'needs_review', 'edited')`
	nonTerminalReviewStatusesSQLAliasQ = `LOWER(TRIM(q.status)) IN ('pending', 'matched', 'needs_review', 'edited')`
)

// IsNonTerminalReviewStatus reports whether status represents an active (non-terminal) review_queue state.
func IsNonTerminalReviewStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "pending", "matched", "needs_review", "edited":
		return true
	default:
		return false
	}
}

// UpsertReviewItem inserts or updates a review_queue record keyed by SourceKey,
// enforcing physical uniqueness per (backend, normalized_source_id) for non-terminal items.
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

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin upsert review item tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	backend, keyRoute, keyID := parseReviewSourceKey(item.SourceKey)
	normID := normalizeDBSourceID(backend, item.SourceID, keyID)
	newRoute := normalizeDBRouteHint(item.RouteHint, keyRoute)
	newSpecific := newRoute != "mixed"

	if backend != "" && normID != "" {
		conflicts, err := listConflictingReviewRowsTx(ctx, tx, backend, normID)
		if err != nil {
			return fmt.Errorf("check review conflicts %q: %w", item.SourceKey, err)
		}
		if len(conflicts) > 0 {
			sort.SliceStable(conflicts, func(i, j int) bool {
				return reviewPriorityHigher(conflicts[i], conflicts[j])
			})
			survivor := conflicts[0]
			for _, c := range conflicts {
				if c.SourceKey == item.SourceKey && reviewRouteRank(c) >= reviewRouteRank(survivor) {
					survivor = c
					break
				}
			}
			for _, c := range conflicts {
				if c.ID != survivor.ID {
					mergeReviewFields(&survivor, c)
					if _, delErr := tx.ExecContext(ctx, `DELETE FROM review_queue WHERE id = ?`, c.ID); delErr != nil {
						return fmt.Errorf("delete duplicate review item %d: %w", c.ID, delErr)
					}
				}
			}

			survivorRouteRank := reviewRouteRank(survivor)
			if survivor.SourceKey != item.SourceKey && survivorRouteRank > 0 && !newSpecific {
				// Never overwrite a specific route (jav/cn) with mixed.
				if strings.EqualFold(item.Status, "dismissed") {
					if _, err := tx.ExecContext(ctx, `UPDATE review_queue SET status = ?, updated_at = ? WHERE id = ?`, "dismissed", item.UpdatedAt, survivor.ID); err != nil {
						return fmt.Errorf("dismiss existing review item %d: %w", survivor.ID, err)
					}
					survivor.Status = "dismissed"
					survivor.UpdatedAt = item.UpdatedAt
				}
				*item = survivor
				if err := tx.Commit(); err != nil {
					return fmt.Errorf("commit upsert review item %q: %w", item.SourceKey, err)
				}
				return nil
			}

			if survivor.SourceKey != item.SourceKey {
				if _, delErr := tx.ExecContext(ctx, `DELETE FROM review_queue WHERE source_key = ? AND id != ?`, item.SourceKey, survivor.ID); delErr != nil {
					return fmt.Errorf("delete stale review key %q: %w", item.SourceKey, delErr)
				}
			}

			merged := *item
			merged.ID = survivor.ID
			merged.CreatedAt = survivor.CreatedAt
			if merged.ManualNumber == "" {
				merged.ManualNumber = survivor.ManualNumber
			}
			if merged.ManualType == "" {
				merged.ManualType = survivor.ManualType
			}
			if merged.ManualTitle == "" {
				merged.ManualTitle = survivor.ManualTitle
			}
			if merged.ManualTargetDir == "" {
				merged.ManualTargetDir = survivor.ManualTargetDir
				merged.ManualTargetDirMode = survivor.ManualTargetDirMode
			}
			if strings.TrimSpace(merged.Status) == "" {
				merged.Status = survivor.Status
			}
			if strings.EqualFold(merged.Status, "dismissed") {
				if merged.FilesJSON == "[]" && survivor.FilesJSON != "" && survivor.FilesJSON != "[]" {
					merged.FilesJSON = survivor.FilesJSON
				}
				if merged.ScrapedJSON == "{}" && survivor.ScrapedJSON != "" && survivor.ScrapedJSON != "{}" {
					merged.ScrapedJSON = survivor.ScrapedJSON
				}
				if merged.PreviewTargetDir == "" && survivor.PreviewTargetDir != "" {
					merged.PreviewTargetDir = survivor.PreviewTargetDir
				}
				if merged.PreviewFilesJSON == "[]" && survivor.PreviewFilesJSON != "" && survivor.PreviewFilesJSON != "[]" {
					merged.PreviewFilesJSON = survivor.PreviewFilesJSON
				}
				if merged.DeletedFilesJSON == "[]" && survivor.DeletedFilesJSON != "" && survivor.DeletedFilesJSON != "[]" {
					merged.DeletedFilesJSON = survivor.DeletedFilesJSON
				}
			}

			if _, err := tx.ExecContext(
				ctx,
				`UPDATE review_queue SET
					plan_id = 0,
					source_key = ?, source_dir = ?, source_id = ?, source_name = ?, is_dir = ?, route_hint = ?,
					files_json = ?, detected_type = ?, detected_number = ?, jav_suffix = ?, reason = ?, status = ?,
					manual_number = ?, manual_type = ?, manual_title = ?, manual_target_dir = ?, manual_target_dir_mode = ?,
					scraped_json = ?, preview_target_dir = ?,
					preview_files_json = ?, deleted_files_json = ?, updated_at = ?
				WHERE id = ?`,
				merged.SourceKey, merged.SourceDir, merged.SourceID, merged.SourceName, boolToInt(merged.IsDir),
				merged.RouteHint, merged.FilesJSON, merged.DetectedType, merged.DetectedNumber,
				merged.JavSuffix, merged.Reason, merged.Status, merged.ManualNumber, merged.ManualType, merged.ManualTitle,
				merged.ManualTargetDir, merged.ManualTargetDirMode,
				merged.ScrapedJSON, merged.PreviewTargetDir, merged.PreviewFilesJSON, merged.DeletedFilesJSON,
				merged.UpdatedAt, merged.ID,
			); err != nil {
				return fmt.Errorf("update review item %q: %w", item.SourceKey, err)
			}
			*item = merged
			if err := tx.Commit(); err != nil {
				return fmt.Errorf("commit upsert review item %q: %w", item.SourceKey, err)
			}
			return nil
		}
	}

	row := tx.QueryRowContext(
		ctx,
		`INSERT INTO review_queue (
			source_key, source_dir, source_id, source_name, is_dir, route_hint,
			files_json, detected_type, detected_number, jav_suffix, reason, status,
			manual_number, manual_type, manual_title, manual_target_dir, manual_target_dir_mode,
			scraped_json, preview_target_dir,
			preview_files_json, deleted_files_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(source_key) DO UPDATE SET
			plan_id = 0,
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
			manual_number = CASE
				WHEN LOWER(TRIM(review_queue.status)) IN ('approved', 'dismissed')
				     AND LOWER(TRIM(excluded.status)) NOT IN ('', 'approved', 'dismissed')
				THEN excluded.manual_number
				WHEN excluded.manual_number != '' THEN excluded.manual_number
				ELSE review_queue.manual_number
			END,
			manual_type = CASE
				WHEN LOWER(TRIM(review_queue.status)) IN ('approved', 'dismissed')
				     AND LOWER(TRIM(excluded.status)) NOT IN ('', 'approved', 'dismissed')
				THEN excluded.manual_type
				WHEN excluded.manual_type != '' THEN excluded.manual_type
				ELSE review_queue.manual_type
			END,
			manual_title = CASE
				WHEN LOWER(TRIM(review_queue.status)) IN ('approved', 'dismissed')
				     AND LOWER(TRIM(excluded.status)) NOT IN ('', 'approved', 'dismissed')
				THEN excluded.manual_title
				WHEN excluded.manual_title != '' THEN excluded.manual_title
				ELSE review_queue.manual_title
			END,
			manual_target_dir = CASE
				WHEN LOWER(TRIM(review_queue.status)) IN ('approved', 'dismissed')
				     AND LOWER(TRIM(excluded.status)) NOT IN ('', 'approved', 'dismissed')
				THEN excluded.manual_target_dir
				WHEN excluded.manual_target_dir != '' THEN excluded.manual_target_dir
				ELSE review_queue.manual_target_dir
			END,
			manual_target_dir_mode = CASE
				WHEN LOWER(TRIM(review_queue.status)) IN ('approved', 'dismissed')
				     AND LOWER(TRIM(excluded.status)) NOT IN ('', 'approved', 'dismissed')
				THEN excluded.manual_target_dir_mode
				WHEN excluded.manual_target_dir != '' THEN excluded.manual_target_dir_mode
				ELSE review_queue.manual_target_dir_mode
			END,
			scraped_json = excluded.scraped_json,
			preview_target_dir = excluded.preview_target_dir,
			preview_files_json = excluded.preview_files_json,
			deleted_files_json = excluded.deleted_files_json,
			updated_at = excluded.updated_at
		RETURNING id, created_at, updated_at, status, manual_number, manual_type, manual_title, manual_target_dir, manual_target_dir_mode`,
		item.SourceKey, item.SourceDir, item.SourceID, item.SourceName, boolToInt(item.IsDir),
		item.RouteHint, item.FilesJSON, item.DetectedType, item.DetectedNumber,
		item.JavSuffix, item.Reason, item.Status, item.ManualNumber, item.ManualType, item.ManualTitle,
		item.ManualTargetDir, item.ManualTargetDirMode,
		item.ScrapedJSON, item.PreviewTargetDir, item.PreviewFilesJSON,
		item.DeletedFilesJSON, item.CreatedAt, item.UpdatedAt,
	)
	if err := row.Scan(
		&item.ID, &item.CreatedAt, &item.UpdatedAt,
		&item.Status, &item.ManualNumber, &item.ManualType, &item.ManualTitle,
		&item.ManualTargetDir, &item.ManualTargetDirMode,
	); err != nil {
		return fmt.Errorf("upsert review item %q: %w", item.SourceKey, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit upsert review item %q: %w", item.SourceKey, err)
	}
	return nil
}

// DeduplicatePendingReviewItems merges and deletes duplicate non-terminal review_queue records
// sharing the same physical (backend, normalized_source_id), keeping non-mixed > edited > newest.
func (d *DB) DeduplicatePendingReviewItems(ctx context.Context) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return 0, err
	}
	defer d.connMu.RUnlock()

	return d.deduplicatePendingReviewItemsLocked(ctx, sqlDB)
}

func (d *DB) deduplicatePendingReviewItemsLocked(ctx context.Context, sqlDB *sql.DB) (int, error) {
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin deduplicate review tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(
		ctx,
		`SELECT`+reviewSelectCols+` FROM review_queue WHERE `+nonTerminalReviewStatusesSQL+` ORDER BY updated_at DESC, id DESC`,
	)
	if err != nil {
		return 0, fmt.Errorf("query pending reviews for dedup: %w", err)
	}

	type groupKey struct {
		backend string
		normID  string
	}
	groups := make(map[groupKey][]ReviewItem)
	var order []groupKey

	for rows.Next() {
		item, scanErr := scanReviewRow(rows)
		if scanErr != nil {
			rows.Close()
			return 0, fmt.Errorf("scan review for dedup: %w", scanErr)
		}
		backend, _, keyID := parseReviewSourceKey(item.SourceKey)
		normID := normalizeDBSourceID(backend, item.SourceID, keyID)
		if backend == "" || normID == "" {
			continue
		}
		k := groupKey{backend: backend, normID: normID}
		if _, exists := groups[k]; !exists {
			order = append(order, k)
		}
		groups[k] = append(groups[k], item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("iterate pending reviews for dedup: %w", err)
	}
	rows.Close()

	removed := 0
	for _, k := range order {
		grp := groups[k]
		if len(grp) <= 1 {
			continue
		}
		sort.SliceStable(grp, func(i, j int) bool {
			return reviewPriorityHigher(grp[i], grp[j])
		})
		winner := grp[0]
		changed := false
		for _, loser := range grp[1:] {
			if mergeReviewFields(&winner, loser) {
				changed = true
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM review_queue WHERE id = ?`, loser.ID); err != nil {
				return removed, fmt.Errorf("delete duplicate review item %d: %w", loser.ID, err)
			}
			removed++
		}
		if changed {
			if _, err := tx.ExecContext(
				ctx,
				`UPDATE review_queue SET
					manual_number = ?, manual_type = ?, manual_title = ?,
					manual_target_dir = ?, manual_target_dir_mode = ?,
					scraped_json = ?,
					preview_target_dir = ?, preview_files_json = ?, deleted_files_json = ?,
					files_json = ?, created_at = ?
				WHERE id = ?`,
				winner.ManualNumber, winner.ManualType, winner.ManualTitle,
				winner.ManualTargetDir, winner.ManualTargetDirMode,
				winner.ScrapedJSON,
				winner.PreviewTargetDir, winner.PreviewFilesJSON, winner.DeletedFilesJSON,
				winner.FilesJSON, winner.CreatedAt, winner.ID,
			); err != nil {
				return removed, fmt.Errorf("update surviving review item %d: %w", winner.ID, err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return removed, fmt.Errorf("commit deduplicate review tx: %w", err)
	}
	return removed, nil
}

func listConflictingReviewRowsTx(ctx context.Context, tx *sql.Tx, backend, normID string) ([]ReviewItem, error) {
	rows, err := tx.QueryContext(
		ctx,
		`SELECT`+reviewSelectCols+` FROM review_queue WHERE `+nonTerminalReviewStatusesSQL+` AND LOWER(source_key) LIKE ? ESCAPE '\' ORDER BY updated_at DESC, id DESC`,
		escapeLike(strings.ToLower(backend))+":%",
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ReviewItem
	for rows.Next() {
		row, err := scanReviewRow(rows)
		if err != nil {
			return nil, err
		}
		rowBackend, _, rowKeyID := parseReviewSourceKey(row.SourceKey)
		rowNormID := normalizeDBSourceID(rowBackend, row.SourceID, rowKeyID)
		if rowBackend == backend && rowNormID == normID {
			out = append(out, row)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func mergeReviewFields(dst *ReviewItem, src ReviewItem) bool {
	changed := false
	if strings.TrimSpace(dst.ManualNumber) == "" && strings.TrimSpace(src.ManualNumber) != "" {
		dst.ManualNumber = src.ManualNumber
		changed = true
	}
	if strings.TrimSpace(dst.ManualType) == "" && strings.TrimSpace(src.ManualType) != "" {
		dst.ManualType = src.ManualType
		changed = true
	}
	if strings.TrimSpace(dst.ManualTitle) == "" && strings.TrimSpace(src.ManualTitle) != "" {
		dst.ManualTitle = src.ManualTitle
		changed = true
	}
	if strings.TrimSpace(dst.ManualTargetDir) == "" && strings.TrimSpace(src.ManualTargetDir) != "" {
		dst.ManualTargetDir = src.ManualTargetDir
		dst.ManualTargetDirMode = src.ManualTargetDirMode
		changed = true
	}
	if (strings.TrimSpace(dst.ScrapedJSON) == "" || strings.TrimSpace(dst.ScrapedJSON) == "{}") &&
		strings.TrimSpace(src.ScrapedJSON) != "" && strings.TrimSpace(src.ScrapedJSON) != "{}" {
		dst.ScrapedJSON = src.ScrapedJSON
		changed = true
	}
	if strings.TrimSpace(dst.PreviewTargetDir) == "" && strings.TrimSpace(src.PreviewTargetDir) != "" {
		dst.PreviewTargetDir = src.PreviewTargetDir
		changed = true
		if (strings.TrimSpace(dst.PreviewFilesJSON) == "" || strings.TrimSpace(dst.PreviewFilesJSON) == "[]") &&
			strings.TrimSpace(src.PreviewFilesJSON) != "" && strings.TrimSpace(src.PreviewFilesJSON) != "[]" {
			dst.PreviewFilesJSON = src.PreviewFilesJSON
		}
		if (strings.TrimSpace(dst.DeletedFilesJSON) == "" || strings.TrimSpace(dst.DeletedFilesJSON) == "[]") &&
			strings.TrimSpace(src.DeletedFilesJSON) != "" && strings.TrimSpace(src.DeletedFilesJSON) != "[]" {
			dst.DeletedFilesJSON = src.DeletedFilesJSON
		}
	}
	if (strings.TrimSpace(dst.FilesJSON) == "" || strings.TrimSpace(dst.FilesJSON) == "[]") &&
		strings.TrimSpace(src.FilesJSON) != "" && strings.TrimSpace(src.FilesJSON) != "[]" {
		dst.FilesJSON = src.FilesJSON
		changed = true
	}
	if src.CreatedAt > 0 && (dst.CreatedAt == 0 || src.CreatedAt < dst.CreatedAt) {
		dst.CreatedAt = src.CreatedAt
		changed = true
	}
	return changed
}

func parseReviewSourceKey(sourceKey string) (backend, route, id string) {
	parts := strings.SplitN(strings.TrimSpace(sourceKey), ":", 3)
	if len(parts) < 3 {
		return "", "", ""
	}
	return strings.ToLower(strings.TrimSpace(parts[0])), strings.ToLower(strings.TrimSpace(parts[1])), parts[2]
}

func normalizeDBSourceID(backend, sourceID, fallbackKeyID string) string {
	id := strings.TrimSpace(sourceID)
	if id == "" {
		id = strings.TrimSpace(fallbackKeyID)
	}
	if id == "" {
		return ""
	}
	b := strings.ToLower(strings.TrimSpace(backend))
	if b != config.BackendCD2 && b != config.BackendLocal {
		return id
	}
	s := strings.ReplaceAll(id, `\`, "/")
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	cleaned := path.Clean(s)
	if cleaned == "." {
		return "/"
	}
	return cleaned
}

func normalizeDBRouteHint(routeHint, keyRoute string) string {
	r := strings.ToLower(strings.TrimSpace(routeHint))
	if r == "" {
		r = strings.ToLower(strings.TrimSpace(keyRoute))
	}
	if r == "" || r == "mixed" {
		return "mixed"
	}
	return r
}

func reviewRouteRank(item ReviewItem) int {
	_, keyRoute, _ := parseReviewSourceKey(item.SourceKey)
	if normalizeDBRouteHint(item.RouteHint, keyRoute) != "mixed" {
		return 1
	}
	return 0
}

func reviewEditedRank(item ReviewItem) int {
	if strings.EqualFold(strings.TrimSpace(item.Status), "edited") {
		return 2
	}
	if strings.TrimSpace(item.ManualNumber) != "" ||
		strings.TrimSpace(item.ManualType) != "" ||
		strings.TrimSpace(item.ManualTitle) != "" ||
		strings.TrimSpace(item.ManualTargetDir) != "" {
		return 1
	}
	return 0
}

func reviewPriorityHigher(a, b ReviewItem) bool {
	ra, rb := reviewRouteRank(a), reviewRouteRank(b)
	if ra != rb {
		return ra > rb
	}
	ea, eb := reviewEditedRank(a), reviewEditedRank(b)
	if ea != eb {
		return ea > eb
	}
	if a.UpdatedAt != b.UpdatedAt {
		return a.UpdatedAt > b.UpdatedAt
	}
	if a.CreatedAt != b.CreatedAt {
		return a.CreatedAt > b.CreatedAt
	}
	return a.ID > b.ID
}

// GetReviewItem fetches a single review item by ID.
func (d *DB) GetReviewItem(ctx context.Context, id int64) (*ReviewItem, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	row := sqlDB.QueryRowContext(
		ctx,
		`SELECT`+reviewSelectCols+` FROM review_queue WHERE id = ?`,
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
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	row := sqlDB.QueryRowContext(
		ctx,
		`SELECT`+reviewSelectCols+` FROM review_queue WHERE source_key = ?`,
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

// FindPendingReviewBySource locates an active pending/non-terminal review item matching sourceKey or same-backend sourceID.
// Returns (nil, nil) when no matching pending review exists.
func (d *DB) FindPendingReviewBySource(ctx context.Context, backend, sourceKey, sourceID string) (*ReviewItem, error) {
	b := strings.ToLower(strings.TrimSpace(backend))
	sk := strings.TrimSpace(sourceKey)
	sid := strings.TrimSpace(sourceID)
	keyBackend, _, keyID := parseReviewSourceKey(sk)
	if b == "" {
		b = keyBackend
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	if sk != "" {
		row := sqlDB.QueryRowContext(
			ctx,
			`SELECT`+reviewSelectCols+` FROM review_queue WHERE source_key = ? AND `+nonTerminalReviewStatusesSQL,
			sk,
		)
		item, scanErr := scanReviewRow(row)
		if scanErr == nil {
			return &item, nil
		}
		if !errors.Is(scanErr, sql.ErrNoRows) {
			return nil, fmt.Errorf("find pending review by source_key %q: %w", sk, scanErr)
		}
	}

	normID := normalizeDBSourceID(b, sid, keyID)
	if b == "" || normID == "" {
		return nil, nil
	}

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT`+reviewSelectCols+` FROM review_queue WHERE `+nonTerminalReviewStatusesSQL+` AND LOWER(source_key) LIKE ? ESCAPE '\' ORDER BY updated_at DESC, id DESC`,
		escapeLike(b)+":%",
	)
	if err != nil {
		return nil, fmt.Errorf("find pending review by source %q: %w", normID, err)
	}
	defer rows.Close()

	var matches []ReviewItem
	for rows.Next() {
		item, scanErr := scanReviewRow(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan pending review by source: %w", scanErr)
		}
		rowBackend, _, rowKeyID := parseReviewSourceKey(item.SourceKey)
		rowNormID := normalizeDBSourceID(rowBackend, item.SourceID, rowKeyID)
		if rowBackend == b && rowNormID == normID {
			matches = append(matches, item)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending review by source: %w", err)
	}
	if len(matches) == 0 {
		return nil, nil
	}
	sort.SliceStable(matches, func(i, j int) bool {
		return reviewPriorityHigher(matches[i], matches[j])
	})
	winner := matches[0]
	return &winner, nil
}

// ListReviewItems returns review items filtered by status (empty or "all" returns all items).
func (d *DB) ListReviewItems(ctx context.Context, status string) ([]ReviewItem, error) {
	return d.ListReviewItemsLimited(ctx, status, 0)
}

// ListReviewItemsLimited optionally restricts the result to the newest entries.
func (d *DB) ListReviewItemsLimited(ctx context.Context, status string, limit int) ([]ReviewItem, error) {
	normStatus := strings.ToLower(strings.TrimSpace(status))
	var (
		query string
		args  []any
	)
	switch normStatus {
	case "", "all":
		query = `SELECT` + reviewSelectCols + ` FROM review_queue ORDER BY updated_at DESC, id DESC`
	case "pending":
		query = `SELECT` + reviewSelectCols + ` FROM review_queue WHERE ` + nonTerminalReviewStatusesSQL + ` ORDER BY updated_at DESC, id DESC`
	default:
		query = `SELECT` + reviewSelectCols + ` FROM review_queue WHERE LOWER(TRIM(status)) = ? ORDER BY updated_at DESC, id DESC`
		args = append(args, normStatus)
	}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(ctx, query, args...)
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
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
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

// DeleteReviewItem removes a non-terminal review_queue row by ID without marking it dismissed.
func (d *DB) DeleteReviewItem(ctx context.Context, id int64) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`DELETE FROM review_queue WHERE id = ? AND `+nonTerminalReviewStatusesSQL,
		id,
	)
	if err != nil {
		return fmt.Errorf("delete review item %d: %w", id, err)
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

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE review_queue SET
			plan_id = 0,
			manual_number = ?,
			manual_type = ?,
			manual_title = ?,
			manual_target_dir = ?,
			manual_target_dir_mode = ?,
			jav_suffix = ?,
			reason = ?,
			scraped_json = ?,
			preview_target_dir = ?,
			preview_files_json = ?,
			deleted_files_json = ?,
			updated_at = ?
		WHERE id = ?`,
		upd.ManualNumber, upd.ManualType, upd.ManualTitle,
		upd.ManualTargetDir, upd.ManualTargetDirMode,
		upd.JavSuffix, upd.Reason,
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

// AddLogSink registers a thread-safe callback invoked with a copy of each persisted LogEntry after InsertLog succeeds.
func (d *DB) AddLogSink(fn func(LogEntry)) {
	if d == nil || fn == nil {
		return
	}
	d.logSinksMu.Lock()
	d.logSinks = append(d.logSinks, fn)
	d.logSinksMu.Unlock()
}

func (d *DB) emitLogSinks(entry LogEntry) {
	d.logSinksMu.RLock()
	if len(d.logSinks) == 0 {
		d.logSinksMu.RUnlock()
		return
	}
	sinks := make([]func(LogEntry), len(d.logSinks))
	copy(sinks, d.logSinks)
	d.logSinksMu.RUnlock()

	for _, sink := range sinks {
		sink(entry)
	}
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

	if err := d.insertLogLocked(ctx, entry); err != nil {
		return err
	}

	d.emitLogSinks(*entry)
	return nil
}

func (d *DB) insertLogLocked(ctx context.Context, entry *LogEntry) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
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
		if err := d.pruneLogsLocked(ctx, sqlDB, maxLogs); err != nil {
			return err
		}
	}
	return nil
}

func (d *DB) pruneLogsLocked(ctx context.Context, sqlDB *sql.DB, keep int64) error {
	d.pruneMu.Lock()
	defer d.pruneMu.Unlock()

	if d.logCount.Load() <= keep {
		return nil
	}
	res, err := sqlDB.ExecContext(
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
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM logs`).Scan(&exact); err == nil {
		d.logCount.Store(exact)
	}
	return nil
}

// QueryLogs returns the most recent logs matching level and substring query, ordered newest-first.
func (d *DB) QueryLogs(ctx context.Context, limit int, level, query string) ([]LogEntry, error) {
	return d.QueryLogsByFilter(ctx, LogFilter{
		Limit: limit,
		Level: level,
		Query: query,
	})
}

// QueryLogsForRun returns the most recent logs matching level, substring query, and positive runID, ordered newest-first.
func (d *DB) QueryLogsForRun(ctx context.Context, limit int, level, query string, runID int64) ([]LogEntry, error) {
	f := LogFilter{
		Limit: limit,
		Level: level,
		Query: query,
	}
	if runID > 0 {
		f.RunID = &runID
	}
	return d.QueryLogsByFilter(ctx, f)
}

// QueryLogsByFilter returns the most recent logs matching f, ordered newest-first.
func (d *DB) QueryLogsByFilter(ctx context.Context, f LogFilter) ([]LogEntry, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = defaultLogsLimit
	}
	clauses := make([]string, 0, 5)
	args := make([]any, 0, 7)

	if f.RunID != nil {
		clauses = append(clauses, `run_id = ?`)
		args = append(args, *f.RunID)
	}
	if f.BeforeID > 0 {
		clauses = append(clauses, `id < ?`)
		args = append(args, f.BeforeID)
	}
	if lvl := strings.TrimSpace(f.Level); lvl != "" && !strings.EqualFold(lvl, "all") {
		clauses = append(clauses, `UPPER(level) = UPPER(?)`)
		args = append(args, lvl)
	}
	if mod := strings.TrimSpace(f.Module); mod != "" && !strings.EqualFold(mod, "all") {
		clauses = append(clauses, `LOWER(module) = LOWER(?)`)
		args = append(args, mod)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		pat := "%" + escapeLike(q) + "%"
		clauses = append(clauses, `(message LIKE ? ESCAPE '\' OR module LIKE ? ESCAPE '\')`)
		args = append(args, pat, pat)
	}

	whereSQL := ""
	if len(clauses) > 0 {
		whereSQL = "WHERE " + strings.Join(clauses, " AND ")
	}
	args = append(args, limit)

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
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

func extractProtectedFilesJSON(planJSON string) string {
	trimmed := strings.TrimSpace(planJSON)
	if trimmed == "" {
		return ""
	}
	var snap struct {
		ProtectedFiles []json.RawMessage `json:"protected_files"`
	}
	if err := json.Unmarshal([]byte(trimmed), &snap); err != nil {
		return ""
	}
	if len(snap.ProtectedFiles) == 0 {
		return "[]"
	}
	b, err := json.Marshal(snap.ProtectedFiles)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func scanReviewRow(s rowScanner) (ReviewItem, error) {
	var (
		item     ReviewItem
		isDirInt int
		planJSON string
	)
	err := s.Scan(
		&item.ID, &item.SourceKey, &item.SourceDir, &item.SourceID, &item.SourceName,
		&isDirInt, &item.RouteHint, &item.FilesJSON, &item.DetectedType,
		&item.DetectedNumber, &item.JavSuffix, &item.Reason, &item.Status,
		&item.ManualNumber, &item.ManualType, &item.ManualTitle,
		&item.ManualTargetDir, &item.ManualTargetDirMode,
		&item.ScrapedJSON,
		&item.PreviewTargetDir, &item.PreviewFilesJSON, &item.DeletedFilesJSON,
		&item.CreatedAt, &item.UpdatedAt, &item.PlanID, &item.OrganizeMode, &item.PlanStatus,
		&planJSON,
	)
	if err != nil {
		return item, err
	}
	item.IsDir = isDirInt != 0
	item.ProtectedFilesJSON = extractProtectedFilesJSON(planJSON)
	return item, nil
}

func buildHistoryWhere(f HistoryFilter) (string, []any) {
	clauses := make([]string, 0, 8)
	args := make([]any, 0, 11)

	if f.RunID != 0 {
		clauses = append(clauses, `run_id = ?`)
		args = append(args, f.RunID)
	}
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
		// Prefer exact JSON array member match, falling back to escaped substring match for legacy rows.
		needle := actor
		if b, err := json.Marshal(actor); err == nil && len(b) >= 2 {
			needle = string(b[1 : len(b)-1])
		}
		clauses = append(clauses, `((json_valid(jav_actors) AND EXISTS (SELECT 1 FROM json_each(jav_actors) WHERE json_each.value = ?)) OR jav_actors LIKE ? ESCAPE '\')`)
		args = append(args, actor, "%"+escapeLike(needle)+"%")
	}
	if prov := strings.TrimSpace(f.Provider); prov != "" {
		clauses = append(clauses, `jav_provider = ? COLLATE NOCASE`)
		args = append(args, prov)
	}
	if suf := strings.ToUpper(strings.Trim(strings.TrimSpace(f.Suffix), "-")); suf != "" {
		clauses = append(clauses, `UPPER(jav_suffix) LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(suf)+"%")
	}
	if qual := strings.TrimSpace(f.Quality); qual != "" {
		if strings.EqualFold(qual, "unknown") || strings.EqualFold(qual, "none") {
			clauses = append(clauses, `quality_tier = ''`)
		} else {
			clauses = append(clauses, `quality_tier = ? COLLATE NOCASE`)
			args = append(args, qual)
		}
	}
	if ls := strings.TrimSpace(f.LinkStatus); ls != "" {
		if strings.EqualFold(ls, "unchecked") || strings.EqualFold(ls, "none") {
			clauses = append(clauses, `link_status = ''`)
		} else {
			clauses = append(clauses, `link_status = ? COLLATE NOCASE`)
			args = append(args, ls)
		}
	}
	if es := strings.TrimSpace(f.EmbyStatus); es != "" {
		if strings.EqualFold(es, "unchecked") || strings.EqualFold(es, "none") {
			clauses = append(clauses, `emby_status = ''`)
		} else {
			clauses = append(clauses, `emby_status = ? COLLATE NOCASE`)
			args = append(args, es)
		}
	}
	if f.SuspectOnly {
		clauses = append(clauses, `suspect_reason != ''`)
	}
	if f.MinRating > 0 {
		clauses = append(clauses, `user_rating >= ?`)
		args = append(args, f.MinRating)
	}
	if tag := strings.TrimSpace(f.Tag); tag != "" {
		clauses = append(clauses, `json_valid(user_tags) AND EXISTS (SELECT 1 FROM json_each(user_tags) WHERE json_each.value = ?)`)
		args = append(args, tag)
	}

	if len(clauses) == 0 {
		return "", args
	}
	return "WHERE " + strings.Join(clauses, " AND "), args
}

// GetLibrarySummary aggregates live (non dry-run) successfully ingested records:
// top 20 actors, rich actor stats, storage ledger, user tags, providers, C/U suffix counts, quality tier counts, and dashboard totals.
func (d *DB) GetLibrarySummary(ctx context.Context) (LibrarySummary, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return LibrarySummary{}, err
	}
	defer d.connMu.RUnlock()
	tx, err := sqlDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return LibrarySummary{}, err
	}
	defer tx.Rollback()

	stats, err := d.dashboardStatsLocked(ctx, tx)
	if err != nil {
		return LibrarySummary{}, err
	}
	sum, err := cached(ctx, tx, &d.library, func(tx *sql.Tx) (LibrarySummary, error) {
		return queryLibrarySummary(ctx, tx)
	})
	if err != nil {
		return LibrarySummary{}, err
	}
	sum = sum.clone()
	sum.Totals = stats.Totals
	return sum, nil
}

func queryLibrarySummary(ctx context.Context, tx *sql.Tx) (LibrarySummary, error) {
	sum := LibrarySummary{
		Actors:        []NameCount{},
		Providers:     []NameCount{},
		SuffixCounts:  map[string]int{"C": 0, "U": 0, "UC": 0, "none": 0},
		QualityCounts: map[string]int{"4K": 0, "1080p": 0, "720p": 0, "SD": 0, "unknown": 0},
		ActorStats:    []ActorStat{},
		StorageLedger: defaultStorageLedger(),
		Tags:          []NameCount{},
	}

	if err := populateLibrarySummaryLocked(ctx, tx, &sum); err != nil {
		return sum, err
	}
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
	if raw == "[]" || strings.TrimSpace(raw) == "" {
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

// --- Safe SQLite Backup & Restore ---

// BackupDir returns the directory used to store database backups, or "" for in-memory DBs.
func (d *DB) BackupDir() string {
	if d == nil || d.path == ":memory:" || strings.TrimSpace(d.dataDir) == "" {
		return ""
	}
	return filepath.Join(d.dataDir, "backups")
}

// ValidateBackupName strictly validates backup filenames to prevent path traversal or invalid names.
func ValidateBackupName(name string) error {
	if !backupNameRegex.MatchString(name) {
		return fmt.Errorf("无效的备份文件名: %q", name)
	}
	return nil
}

// BackupFilePath validates name and returns its full path inside BackupDir.
func (d *DB) BackupFilePath(name string) (string, error) {
	if err := ValidateBackupName(name); err != nil {
		return "", err
	}
	dir := d.BackupDir()
	if dir == "" {
		return "", errors.New("内存数据库不支持备份操作")
	}
	return filepath.Join(dir, name), nil
}

// CreateBackup creates a consistent point-in-time SQLite snapshot using VACUUM INTO
// followed by an atomic rename into BackupDir. When WAL mode is active, it opens
// a dedicated short-lived connection for VACUUM INTO so the primary single-connection
// pool stays unblocked for concurrent HTTP and scheduler reads/writes.
func (d *DB) CreateBackup(ctx context.Context, tag string) (BackupInfo, error) {
	var info BackupInfo
	dir := d.BackupDir()
	if dir == "" {
		return info, errors.New("内存数据库不支持备份操作")
	}

	d.backupMu.Lock()
	defer d.backupMu.Unlock()

	sqlDB, err := d.rlockDB()
	if err != nil {
		return info, err
	}
	defer d.connMu.RUnlock()

	var journalMode string
	_ = sqlDB.QueryRowContext(ctx, `PRAGMA journal_mode;`).Scan(&journalMode)
	if strings.EqualFold(strings.TrimSpace(journalMode), "wal") && d.path != "" && d.path != ":memory:" {
		backupConn, openErr := openSingleConnSQLite(d.path)
		if openErr != nil {
			return info, fmt.Errorf("打开独立备份连接失败: %w", openErr)
		}
		defer func() {
			_ = backupConn.Close()
		}()
		return d.createBackupWithConn(ctx, backupConn, dir, tag)
	}

	return d.createBackupWithConn(ctx, sqlDB, dir, tag)
}

func (d *DB) createBackupWithConn(ctx context.Context, sqlDB *sql.DB, dir, tag string) (BackupInfo, error) {
	var info BackupInfo
	if sqlDB == nil {
		return info, errors.New("database is closed")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return info, fmt.Errorf("创建备份目录失败: %w", err)
	}

	now := time.Now()
	cleanTag := sanitizeBackupTag(tag)
	baseStamp := now.Format("20060102-150405")

	name := buildUniqueBackupName(dir, baseStamp, cleanTag)
	if err := ValidateBackupName(name); err != nil {
		return info, err
	}
	finalPath := filepath.Join(dir, name)
	tmpPath := filepath.Join(dir, fmt.Sprintf(".tmp-%s-%d.db", baseStamp, now.UnixNano()))
	_ = os.Remove(tmpPath)

	if _, execErr := sqlDB.ExecContext(ctx, `VACUUM INTO ?`, tmpPath); execErr != nil {
		_ = os.Remove(tmpPath)
		return info, fmt.Errorf("执行 SQLite VACUUM INTO 备份失败: %w", execErr)
	}

	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return info, fmt.Errorf("写入备份文件失败: %w", err)
	}

	st, err := os.Stat(finalPath)
	if err != nil {
		return info, fmt.Errorf("读取备份文件信息失败: %w", err)
	}
	return BackupInfo{
		Name:      name,
		Size:      st.Size(),
		CreatedAt: st.ModTime().Unix(),
	}, nil
}

// ListBackups lists valid backup files in BackupDir ordered newest-first.
func (d *DB) ListBackups() ([]BackupInfo, error) {
	dir := d.BackupDir()
	if dir == "" {
		return []BackupInfo{}, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []BackupInfo{}, nil
		}
		return nil, fmt.Errorf("读取备份目录失败: %w", err)
	}

	type backupEntry struct {
		info    BackupInfo
		modTime time.Time
	}
	items := make([]backupEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if ValidateBackupName(name) != nil {
			continue
		}
		st, err := entry.Info()
		if err != nil {
			continue
		}
		items = append(items, backupEntry{
			info: BackupInfo{
				Name:      name,
				Size:      st.Size(),
				CreatedAt: st.ModTime().Unix(),
			},
			modTime: st.ModTime(),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].modTime.Equal(items[j].modTime) {
			return items[i].modTime.After(items[j].modTime)
		}
		return strings.TrimSuffix(items[i].info.Name, ".db") > strings.TrimSuffix(items[j].info.Name, ".db")
	})
	list := make([]BackupInfo, len(items))
	for i, it := range items {
		list[i] = it.info
	}
	return list, nil
}

// PruneBackups retains the newest `keep` regular backups while preserving at least
// the latest pre-restore safety backup.
func (d *DB) PruneBackups(keep int) error {
	if keep < 1 {
		keep = 1
	}
	dir := d.BackupDir()
	if dir == "" {
		return nil
	}

	d.backupMu.Lock()
	defer d.backupMu.Unlock()

	backups, err := d.ListBackups()
	if err != nil {
		return err
	}

	regular := make([]BackupInfo, 0, len(backups))
	preRestore := make([]BackupInfo, 0, len(backups))
	for _, b := range backups {
		if isPreRestoreBackup(b.Name) {
			preRestore = append(preRestore, b)
		} else {
			regular = append(regular, b)
		}
	}

	var firstErr error
	for i := keep; i < len(regular); i++ {
		if err := os.Remove(filepath.Join(dir, regular[i].Name)); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
			firstErr = fmt.Errorf("清理旧备份 %s 失败: %w", regular[i].Name, err)
		}
	}
	for i := 1; i < len(preRestore); i++ {
		if err := os.Remove(filepath.Join(dir, preRestore[i].Name)); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
			firstErr = fmt.Errorf("清理旧恢复前备份 %s 失败: %w", preRestore[i].Name, err)
		}
	}
	return firstErr
}

// DeleteBackup validates and deletes a backup file from BackupDir.
func (d *DB) DeleteBackup(name string) error {
	targetPath, err := d.BackupFilePath(name)
	if err != nil {
		return err
	}

	d.backupMu.Lock()
	defer d.backupMu.Unlock()

	if err := os.Remove(targetPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("备份文件不存在 (%s): %w", name, err)
		}
		return fmt.Errorf("删除备份文件 %s 失败: %w", name, err)
	}
	return nil
}

// ReplaceFromFile safely validates srcPath, takes a pre-restore safety backup under exclusive lock,
// swaps the underlying SQLite file without prematurely deleting -wal/-shm before rename succeeds,
// and reopens + initializes the connection using a non-canceling background context.
func (d *DB) ReplaceFromFile(ctx context.Context, srcPath string) error {
	if d == nil || d.path == ":memory:" || strings.TrimSpace(d.dataDir) == "" {
		return errors.New("内存数据库不支持恢复操作")
	}
	srcPath = strings.TrimSpace(srcPath)
	if srcPath == "" {
		return errors.New("未指定待恢复的数据库文件路径")
	}
	if absSrc, err1 := filepath.Abs(srcPath); err1 == nil {
		if absDst, err2 := filepath.Abs(d.path); err2 == nil && strings.EqualFold(absSrc, absDst) {
			return errors.New("不能使用当前活动数据库文件覆盖自身")
		}
	}

	if err := validateSQLiteBackupFile(ctx, srcPath); err != nil {
		return err
	}

	tmpTarget := filepath.Join(filepath.Dir(d.path), fmt.Sprintf(".restore-%d.db.tmp", time.Now().UnixNano()))
	if err := copyFileSynced(srcPath, tmpTarget); err != nil {
		_ = os.Remove(tmpTarget)
		return fmt.Errorf("准备恢复临时文件失败: %w", err)
	}

	// Lock order matches CreateBackup (backupMu -> connMu) so concurrent backup/restore calls never deadlock,
	// and holding connMu.Lock() across pre-restore backup + swap prevents any writes from slipping in between.
	d.backupMu.Lock()
	defer d.backupMu.Unlock()

	d.connMu.Lock()
	defer d.connMu.Unlock()

	if _, err := d.createBackupWithConn(ctx, d.sqlDB, d.BackupDir(), "pre-restore"); err != nil {
		_ = os.Remove(tmpTarget)
		return fmt.Errorf("恢复前创建自动备份失败: %w", err)
	}

	if d.sqlDB != nil {
		if err := d.sqlDB.Close(); err != nil {
			_ = os.Remove(tmpTarget)
			return fmt.Errorf("关闭当前数据库连接失败: %w", err)
		}
		d.sqlDB = nil
	}

	reopenWithBackgroundInit := func() {
		if reopened, openErr := openSingleConnSQLite(d.path); openErr == nil {
			d.sqlDB = reopened
			initCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			_ = d.init(initCtx)
		}
	}

	walPath, shmPath := d.path+"-wal", d.path+"-shm"
	walBak, shmBak := tmpTarget+"-wal.bak", tmpTarget+"-shm.bak"
	walMoved, shmMoved := false, false
	restoreSidecars := func() {
		if walMoved {
			_ = os.Rename(walBak, walPath)
		}
		if shmMoved {
			_ = os.Rename(shmBak, shmPath)
		}
	}

	if err := stashOptionalFile(walPath, walBak, &walMoved); err != nil {
		_ = os.Remove(tmpTarget)
		reopenWithBackgroundInit()
		return fmt.Errorf("暂存原数据库 WAL 文件失败: %w", err)
	}
	if err := stashOptionalFile(shmPath, shmBak, &shmMoved); err != nil {
		_ = os.Remove(tmpTarget)
		restoreSidecars()
		reopenWithBackgroundInit()
		return fmt.Errorf("暂存原数据库 SHM 文件失败: %w", err)
	}

	if err := os.Rename(tmpTarget, d.path); err != nil {
		_ = os.Remove(tmpTarget)
		restoreSidecars()
		reopenWithBackgroundInit()
		return fmt.Errorf("替换数据库文件失败: %w", err)
	}

	if walMoved {
		_ = os.Remove(walBak)
	}
	if shmMoved {
		_ = os.Remove(shmBak)
	}
	_ = os.Remove(walPath)
	_ = os.Remove(shmPath)

	newSQLDB, err := openSingleConnSQLite(d.path)
	if err != nil {
		return fmt.Errorf("重新打开恢复后的数据库失败: %w", err)
	}
	d.sqlDB = newSQLDB

	// Always run post-swap schema initialization against a non-canceling background context
	// so client HTTP disconnect/timeout never leaves d.sqlDB closed.
	initCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := d.init(initCtx); err != nil {
		_ = d.sqlDB.Close()
		d.sqlDB = nil
		return fmt.Errorf("初始化恢复后的数据库架构失败: %w", err)
	}
	return nil
}

func stashOptionalFile(src, dst string, moved *bool) error {
	if _, err := os.Stat(src); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	_ = os.Remove(dst)
	if err := os.Rename(src, dst); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if moved != nil {
		*moved = true
	}
	return nil
}

func sqliteDriverDSN(dbPath string) string {
	trimmed := strings.TrimSpace(dbPath)
	if trimmed == "" || trimmed == ":memory:" {
		return ":memory:"
	}
	const pragmaParams = "_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
	if strings.Contains(trimmed, "?") {
		if strings.Contains(trimmed, "busy_timeout") {
			return trimmed
		}
		return trimmed + "&" + pragmaParams
	}
	return trimmed + "?" + pragmaParams
}

func openSingleConnSQLite(dbPath string) (*sql.DB, error) {
	sqlDB, err := sql.Open("sqlite", sqliteDriverDSN(dbPath))
	if err != nil {
		return nil, err
	}
	// Single-connection pool prevents intra-process SQLITE_BUSY under modernc.org/sqlite.
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	return sqlDB, nil
}

func validateSQLiteBackupFile(ctx context.Context, srcPath string) error {
	st, err := os.Stat(srcPath)
	if err != nil {
		return fmt.Errorf("无法读取待恢复文件: %w", err)
	}
	if st.IsDir() || st.Size() < int64(len(sqliteHeaderMagic)) {
		return errors.New("备份文件无效或已损坏")
	}

	f, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("无法打开待恢复文件: %w", err)
	}
	header := make([]byte, len(sqliteHeaderMagic))
	n, readErr := io.ReadFull(f, header)
	_ = f.Close()
	if readErr != nil || n != len(sqliteHeaderMagic) || string(header) != sqliteHeaderMagic {
		return errors.New("文件不是有效的 SQLite 3 数据库")
	}

	tmpDB, err := openSingleConnSQLite(srcPath)
	if err != nil {
		return fmt.Errorf("无法加载待恢复 SQLite 文件: %w", err)
	}
	defer tmpDB.Close()

	var checkRes string
	if err := tmpDB.QueryRowContext(ctx, `PRAGMA quick_check;`).Scan(&checkRes); err != nil {
		return fmt.Errorf("数据库完整性校验失败: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(checkRes), "ok") {
		return fmt.Errorf("数据库完整性校验未通过: %s", checkRes)
	}

	for _, tbl := range []string{"kv", "history", "review_queue"} {
		var found string
		err := tmpDB.QueryRowContext(
			ctx,
			`SELECT name FROM sqlite_master WHERE type='table' AND name = ?`,
			tbl,
		).Scan(&found)
		if err != nil || found != tbl {
			return fmt.Errorf("待恢复数据库缺少必要数据表: %s", tbl)
		}
	}
	return nil
}

func copyFileSynced(srcPath, dstPath string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func sanitizeBackupTag(tag string) string {
	s := strings.ToLower(strings.TrimSpace(tag))
	if s == "" {
		return ""
	}
	s = backupTagRegex.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-_")
	if len(s) > 32 {
		s = strings.TrimRight(s[:32], "-_")
	}
	return s
}

func buildUniqueBackupName(dir, baseStamp, cleanTag string) string {
	candidate := func(seq int) string {
		suffix := ""
		if cleanTag != "" {
			suffix = "-" + cleanTag
		}
		if seq > 0 {
			suffix += fmt.Sprintf("-%02d", seq)
		}
		return fmt.Sprintf("kurakeep-%s%s.db", baseStamp, suffix)
	}
	for seq := 0; seq < 1000; seq++ {
		name := candidate(seq)
		if _, err := os.Stat(filepath.Join(dir, name)); errors.Is(err, os.ErrNotExist) {
			return name
		}
	}
	return candidate(int(time.Now().UnixNano() % 100000))
}

func isPreRestoreBackup(name string) bool {
	return strings.Contains(name, "-pre-restore")
}
