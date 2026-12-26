package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ScrapeCacheEntry stores a cached scraper response keyed by (provider, query_key).
type ScrapeCacheEntry struct {
	ID          int64  `json:"id"`
	Provider    string `json:"provider"`
	QueryKey    string `json:"query_key"`
	PayloadJSON string `json:"payload_json"`
	Found       bool   `json:"found"`
	ExpiresAt   int64  `json:"expires_at"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

// ScrapeJob tracks multi-step scraping & asset-delivery progress for a work.
type ScrapeJob struct {
	ID          int64  `json:"id"`
	JobKey      string `json:"job_key"`
	MediaItemID int64  `json:"media_item_id"`
	SourceKey   string `json:"source_key"`
	Number      string `json:"number"`
	ItemTitle   string `json:"item_title,omitempty"`
	TargetDir   string `json:"target_dir,omitempty"`
	CategoryID  string `json:"category_id"`
	Status      string `json:"status"` // pending | running | done | partial_assets | failed | needs_review
	Step        string `json:"step"`
	FailedStep  string `json:"failed_step"`
	Attempts    int    `json:"attempts"`
	MaxAttempts int    `json:"max_attempts"`
	ErrorMsg    string `json:"error_msg"`
	TracesJSON  string `json:"traces_json"`
	ResultJSON  string `json:"result_json"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
	FinishedAt  int64  `json:"finished_at"`
}

// OrganizePlanRecord stores a persisted organize preview/execution snapshot.
type OrganizePlanRecord struct {
	ReviewID     int64  `json:"-"` // Set when appending a workbench revision.
	ID           int64  `json:"id"`
	RunID        int64  `json:"run_id"`
	SourceKey    string `json:"source_key"`
	RootID       int64  `json:"root_id"`
	CategoryID   string `json:"category_id"`
	OrganizeMode string `json:"organize_mode"`
	Status       string `json:"status"` // draft | planned | superseded | stale | dismissed | executing | applied | failed
	SourcePath   string `json:"source_path"`
	TargetDir    string `json:"target_dir"`
	PlanJSON     string `json:"plan_json"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

// --- scrape_cache ---

// GetScrapeCache returns a non-expired cache entry for (provider, queryKey).
func (d *DB) GetScrapeCache(ctx context.Context, provider, queryKey string) (*ScrapeCacheEntry, bool, error) {
	prov := strings.ToUpper(strings.TrimSpace(provider))
	qk := strings.TrimSpace(queryKey)
	if prov == "" || qk == "" {
		return nil, false, nil
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, false, err
	}
	defer d.connMu.RUnlock()

	var (
		e        ScrapeCacheEntry
		foundInt int
	)
	err = sqlDB.QueryRowContext(
		ctx,
		`SELECT id, provider, query_key, payload_json, found, expires_at, created_at, updated_at
		FROM scrape_cache WHERE provider = ? AND query_key = ?`,
		prov, qk,
	).Scan(&e.ID, &e.Provider, &e.QueryKey, &e.PayloadJSON, &foundInt, &e.ExpiresAt, &e.CreatedAt, &e.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("get scrape cache (%s, %s): %w", prov, qk, err)
	}
	if e.ExpiresAt > 0 && e.ExpiresAt <= time.Now().Unix() {
		return nil, false, nil
	}
	e.Found = foundInt != 0
	return &e, true, nil
}

// SetScrapeCache upserts a scrape cache entry with optional TTL expiration.
func (d *DB) SetScrapeCache(ctx context.Context, provider, queryKey, payloadJSON string, found bool, ttl time.Duration) error {
	prov := strings.ToUpper(strings.TrimSpace(provider))
	qk := strings.TrimSpace(queryKey)
	if prov == "" || qk == "" {
		return errors.New("provider and query_key are required")
	}
	payload := strings.TrimSpace(payloadJSON)
	if payload == "" {
		payload = "{}"
	}
	now := time.Now().Unix()
	var expiresAt int64
	if ttl > 0 {
		expiresAt = now + int64(ttl.Seconds())
		if expiresAt == now {
			expiresAt = now + 1
		}
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	_, err = sqlDB.ExecContext(
		ctx,
		`INSERT INTO scrape_cache (provider, query_key, payload_json, found, expires_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(provider, query_key) DO UPDATE SET
			payload_json = excluded.payload_json,
			found = excluded.found,
			expires_at = excluded.expires_at,
			updated_at = excluded.updated_at`,
		prov, qk, payload, boolToInt(found), expiresAt, now, now,
	)
	if err != nil {
		return fmt.Errorf("set scrape cache (%s, %s): %w", prov, qk, err)
	}
	return nil
}

// DeleteScrapeCache removes a single scrape cache entry.
func (d *DB) DeleteScrapeCache(ctx context.Context, provider, queryKey string) error {
	prov := strings.ToUpper(strings.TrimSpace(provider))
	qk := strings.TrimSpace(queryKey)
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	_, err = sqlDB.ExecContext(ctx, `DELETE FROM scrape_cache WHERE provider = ? AND query_key = ?`, prov, qk)
	return err
}

// ClearScrapeCache clears cached entries for provider (or all providers when empty).
func (d *DB) ClearScrapeCache(ctx context.Context, provider string) (int64, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return 0, err
	}
	defer d.connMu.RUnlock()

	prov := strings.ToUpper(strings.TrimSpace(provider))
	var res sql.Result
	if prov == "" {
		res, err = sqlDB.ExecContext(ctx, `DELETE FROM scrape_cache`)
	} else {
		res, err = sqlDB.ExecContext(ctx, `DELETE FROM scrape_cache WHERE provider = ?`, prov)
	}
	if err != nil {
		return 0, fmt.Errorf("clear scrape cache: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// PruneExpiredScrapeCache removes all expired entries from scrape_cache.
func (d *DB) PruneExpiredScrapeCache(ctx context.Context) (int64, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return 0, err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(ctx, `DELETE FROM scrape_cache WHERE expires_at > 0 AND expires_at <= ?`, time.Now().Unix())
	if err != nil {
		return 0, fmt.Errorf("prune scrape cache: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// --- scrape_jobs ---

// CreateScrapeJob persists a new ScrapeJob and populates ID and timestamps.
func (d *DB) CreateScrapeJob(ctx context.Context, j *ScrapeJob) error {
	if j == nil {
		return errors.New("scrape job is nil")
	}
	if strings.TrimSpace(j.Status) == "" {
		j.Status = "pending"
	}
	if j.MaxAttempts <= 0 {
		j.MaxAttempts = 3
	}
	if strings.TrimSpace(j.TracesJSON) == "" || !json.Valid([]byte(j.TracesJSON)) {
		j.TracesJSON = "[]"
	}
	if strings.TrimSpace(j.ResultJSON) == "" || !json.Valid([]byte(j.ResultJSON)) {
		j.ResultJSON = "{}"
	}
	now := time.Now().Unix()

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	err = sqlDB.QueryRowContext(
		ctx,
		`INSERT INTO scrape_jobs (
			job_key, media_item_id, source_key, number, category_id,
			status, step, failed_step, attempts, max_attempts, error_msg,
			traces_json, result_json, created_at, updated_at, finished_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING id, created_at, updated_at`,
		strings.TrimSpace(j.JobKey), j.MediaItemID, strings.TrimSpace(j.SourceKey),
		strings.TrimSpace(j.Number), strings.ToLower(strings.TrimSpace(j.CategoryID)),
		strings.ToLower(strings.TrimSpace(j.Status)), strings.TrimSpace(j.Step), strings.TrimSpace(j.FailedStep),
		j.Attempts, j.MaxAttempts, j.ErrorMsg, j.TracesJSON, j.ResultJSON, now, now, j.FinishedAt,
	).Scan(&j.ID, &j.CreatedAt, &j.UpdatedAt)
	if err != nil {
		return fmt.Errorf("create scrape job: %w", err)
	}
	return nil
}

// GetScrapeJob fetches a ScrapeJob by ID.
func (d *DB) GetScrapeJob(ctx context.Context, id int64) (*ScrapeJob, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	row := sqlDB.QueryRowContext(
		ctx,
		`SELECT sj.id, sj.job_key, sj.media_item_id, sj.source_key, sj.number,
			COALESCE(mi.title, ''), COALESCE(mi.target_dir, ''),
			sj.category_id, sj.status, sj.step, sj.failed_step, sj.attempts, sj.max_attempts,
			sj.error_msg, sj.traces_json, sj.result_json, sj.created_at, sj.updated_at, sj.finished_at
		FROM scrape_jobs sj
		LEFT JOIN media_items mi ON mi.id = sj.media_item_id
		WHERE sj.id = ?`,
		id,
	)
	j, err := scanScrapeJobRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get scrape job %d: %w", id, err)
	}
	return &j, nil
}

// UpdateScrapeJobProgress updates status, current step, failed_step, error, traces, and result JSON.
func (d *DB) UpdateScrapeJobProgress(ctx context.Context, id int64, status, step, failedStep, errMsg, tracesJSON, resultJSON string) error {
	st := strings.ToLower(strings.TrimSpace(status))
	now := time.Now().Unix()
	var finishedAt int64
	switch st {
	case "done", "partial_assets", "failed", "needs_review":
		finishedAt = now
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE scrape_jobs SET
			status = COALESCE(NULLIF(?, ''), status),
			step = ?,
			failed_step = ?,
			error_msg = ?,
			traces_json = CASE WHEN ? != '' THEN ? ELSE traces_json END,
			result_json = CASE WHEN ? != '' THEN ? ELSE result_json END,
			updated_at = ?,
			finished_at = CASE WHEN ? > 0 THEN ? ELSE finished_at END
		WHERE id = ?`,
		st, strings.TrimSpace(step), strings.TrimSpace(failedStep), errMsg,
		strings.TrimSpace(tracesJSON), strings.TrimSpace(tracesJSON),
		strings.TrimSpace(resultJSON), strings.TrimSpace(resultJSON),
		now, finishedAt, finishedAt, id,
	)
	if err != nil {
		return fmt.Errorf("update scrape job %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// IncrementScrapeJobAttempt increments attempts by 1 and marks the job running.
func (d *DB) IncrementScrapeJobAttempt(ctx context.Context, id int64) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE scrape_jobs SET attempts = attempts + 1, status = 'running', updated_at = ? WHERE id = ?`,
		time.Now().Unix(), id,
	)
	if err != nil {
		return fmt.Errorf("increment scrape job attempt %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ListScrapeJobs returns scrape jobs optionally filtered by status, ordered newest-first.
func (d *DB) ListScrapeJobs(ctx context.Context, status string, limit int) ([]ScrapeJob, error) {
	if limit <= 0 {
		limit = 50
	}
	var (
		q    string
		args []any
	)
	st := strings.ToLower(strings.TrimSpace(status))
	if st == "" || st == "all" {
		q = `SELECT sj.id, sj.job_key, sj.media_item_id, sj.source_key, sj.number,
			COALESCE(mi.title, ''), COALESCE(mi.target_dir, ''),
			sj.category_id, sj.status, sj.step, sj.failed_step, sj.attempts, sj.max_attempts,
			sj.error_msg, sj.traces_json, sj.result_json, sj.created_at, sj.updated_at, sj.finished_at
		FROM scrape_jobs sj
		LEFT JOIN media_items mi ON mi.id = sj.media_item_id
		ORDER BY sj.updated_at DESC, sj.id DESC LIMIT ?`
		args = []any{limit}
	} else {
		q = `SELECT sj.id, sj.job_key, sj.media_item_id, sj.source_key, sj.number,
			COALESCE(mi.title, ''), COALESCE(mi.target_dir, ''),
			sj.category_id, sj.status, sj.step, sj.failed_step, sj.attempts, sj.max_attempts,
			sj.error_msg, sj.traces_json, sj.result_json, sj.created_at, sj.updated_at, sj.finished_at
		FROM scrape_jobs sj
		LEFT JOIN media_items mi ON mi.id = sj.media_item_id
		WHERE sj.status = ? ORDER BY sj.updated_at DESC, sj.id DESC LIMIT ?`
		args = []any{st, limit}
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list scrape jobs: %w", err)
	}
	defer rows.Close()

	out := make([]ScrapeJob, 0)
	for rows.Next() {
		j, err := scanScrapeJobRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan scrape job: %w", err)
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// ListRetryableScrapeJobs returns failed or partial_assets jobs whose attempts < max_attempts.
func (d *DB) ListRetryableScrapeJobs(ctx context.Context, limit int) ([]ScrapeJob, error) {
	if limit <= 0 {
		limit = 50
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT sj.id, sj.job_key, sj.media_item_id, sj.source_key, sj.number,
			COALESCE(mi.title, ''), COALESCE(mi.target_dir, ''),
			sj.category_id, sj.status, sj.step, sj.failed_step, sj.attempts, sj.max_attempts,
			sj.error_msg, sj.traces_json, sj.result_json, sj.created_at, sj.updated_at, sj.finished_at
		FROM scrape_jobs sj
		LEFT JOIN media_items mi ON mi.id = sj.media_item_id
		WHERE sj.status IN ('failed', 'partial_assets') AND sj.attempts < sj.max_attempts
		ORDER BY sj.updated_at ASC, sj.id ASC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list retryable scrape jobs: %w", err)
	}
	defer rows.Close()

	out := make([]ScrapeJob, 0)
	for rows.Next() {
		j, err := scanScrapeJobRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan retryable scrape job: %w", err)
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// ClearScrapeJobs deletes non-running scrape_jobs optionally filtered by status.
func (d *DB) ClearScrapeJobs(ctx context.Context, status string) (int64, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return 0, err
	}
	defer d.connMu.RUnlock()

	st := strings.ToLower(strings.TrimSpace(status))
	var (
		res sql.Result
	)
	if st == "" || st == "all" {
		res, err = sqlDB.ExecContext(ctx, `DELETE FROM scrape_jobs WHERE status <> 'running'`)
	} else if st == "running" {
		return 0, nil
	} else {
		res, err = sqlDB.ExecContext(ctx, `DELETE FROM scrape_jobs WHERE status = ? AND status <> 'running'`, st)
	}
	if err != nil {
		return 0, fmt.Errorf("clear scrape jobs: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func scanScrapeJobRow(s rowScanner) (ScrapeJob, error) {
	var j ScrapeJob
	err := s.Scan(
		&j.ID, &j.JobKey, &j.MediaItemID, &j.SourceKey, &j.Number,
		&j.ItemTitle, &j.TargetDir, &j.CategoryID,
		&j.Status, &j.Step, &j.FailedStep, &j.Attempts, &j.MaxAttempts, &j.ErrorMsg,
		&j.TracesJSON, &j.ResultJSON, &j.CreatedAt, &j.UpdatedAt, &j.FinishedAt,
	)
	return j, err
}

// --- organize_plans ---

// SaveOrganizePlan appends a version and retires previous unexecuted plans for this source.
func (d *DB) SaveOrganizePlan(ctx context.Context, p *OrganizePlanRecord) error {
	if p == nil {
		return errors.New("organize plan is nil")
	}
	p.SourceKey = strings.TrimSpace(p.SourceKey)
	p.CategoryID = strings.ToLower(strings.TrimSpace(p.CategoryID))
	p.OrganizeMode = strings.ToLower(strings.TrimSpace(p.OrganizeMode))
	if p.OrganizeMode == "" {
		p.OrganizeMode = "move"
	}
	p.Status = strings.ToLower(strings.TrimSpace(p.Status))
	if p.Status == "" {
		p.Status = "planned"
	}
	if strings.TrimSpace(p.PlanJSON) == "" || !json.Valid([]byte(p.PlanJSON)) {
		p.PlanJSON = "{}"
	}
	now := time.Now().Unix()

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Each preview has a unique ID, including workbench revisions with run_id = 0.
	// Retire the previous revision atomically so an old confirmation can never
	// point at a newly generated plan.
	if p.SourceKey != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE organize_plans SET status = 'superseded', updated_at = ?
			WHERE source_key = ? AND status IN ('planned', 'draft')`, now, p.SourceKey); err != nil {
			return fmt.Errorf("supersede organize plans: %w", err)
		}
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO organize_plans (
		run_id, source_key, root_id, category_id, organize_mode, status,
		source_path, target_dir, plan_json, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	RETURNING id, created_at, updated_at`,
		p.RunID, p.SourceKey, p.RootID, p.CategoryID, p.OrganizeMode, p.Status,
		strings.TrimSpace(p.SourcePath), strings.TrimSpace(p.TargetDir), p.PlanJSON, now, now,
	).Scan(&p.ID, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return fmt.Errorf("save organize plan: %w", err)
	}
	if p.ReviewID > 0 {
		// Attaching the exact revision avoids aliasing a dry-run or background
		// execution which happens to use the same source key.
		res, err := tx.ExecContext(ctx, `UPDATE review_queue SET plan_id = ?
			WHERE id = ? AND source_key = ? AND `+nonTerminalReviewStatusesSQL, p.ID, p.ReviewID, p.SourceKey)
		if err != nil {
			return fmt.Errorf("bind review plan: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return fmt.Errorf("review #%d is no longer pending", p.ReviewID)
		}
	}
	return tx.Commit()
}

// UpdateReviewItemScrapeWithPlan atomically saves a new organize_plans revision and updates the
// review_queue scrape fields + plan_id in a single transaction. If either step fails, the old
// plan_id and review state remain intact.
func (d *DB) UpdateReviewItemScrapeWithPlan(ctx context.Context, id int64, upd ReviewScrapeUpdate, p *OrganizePlanRecord) error {
	if id <= 0 {
		return errors.New("review item id must be positive")
	}
	if p == nil {
		return errors.New("organize plan is nil")
	}
	p.SourceKey = strings.TrimSpace(p.SourceKey)
	if p.SourceKey == "" {
		return errors.New("organize plan source_key is required")
	}
	p.OrganizeMode = strings.ToLower(strings.TrimSpace(p.OrganizeMode))
	if p.OrganizeMode == "" {
		p.OrganizeMode = "move"
	}
	p.Status = strings.ToLower(strings.TrimSpace(p.Status))
	if p.Status == "" {
		p.Status = "planned"
	}
	if strings.TrimSpace(p.PlanJSON) == "" || !json.Valid([]byte(p.PlanJSON)) {
		p.PlanJSON = "{}"
	}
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
	now := time.Now().Unix()

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin update review scrape with plan tx: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `UPDATE organize_plans SET status = 'superseded', updated_at = ?
		WHERE source_key = ? AND status IN ('planned', 'draft')`, now, p.SourceKey); err != nil {
		return fmt.Errorf("supersede organize plans: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `INSERT INTO organize_plans (
		run_id, source_key, root_id, category_id, organize_mode, status,
		source_path, target_dir, plan_json, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	RETURNING id, created_at, updated_at`,
		p.RunID, p.SourceKey, p.RootID, p.CategoryID, p.OrganizeMode, p.Status,
		strings.TrimSpace(p.SourcePath), strings.TrimSpace(p.TargetDir), p.PlanJSON, now, now,
	).Scan(&p.ID, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return fmt.Errorf("save organize plan: %w", err)
	}

	res, err := tx.ExecContext(
		ctx,
		`UPDATE review_queue SET
			plan_id = ?,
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
		WHERE id = ? AND source_key = ? AND `+nonTerminalReviewStatusesSQL,
		p.ID,
		upd.ManualNumber, upd.ManualType, upd.ManualTitle,
		upd.ManualTargetDir, upd.ManualTargetDirMode,
		upd.JavSuffix, upd.Reason,
		scraped, upd.PreviewTargetDir, previewFiles, deletedFiles,
		now, id, p.SourceKey,
	)
	if err != nil {
		return fmt.Errorf("update review item scrape with plan %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("review #%d is no longer pending", id)
	}
	return tx.Commit()
}

// PendingReviewReservation describes a pending review entry and all physical file IDs/paths it reserves.
type PendingReviewReservation struct {
	ReviewID       int64
	PlanID         int64
	SourceKey      string
	SourceDir      string
	SourceID       string
	IsDir          bool
	StorageScope   string
	PlanSourcePath string
	FileIDs        []string
	FilePaths      []string
	Explicit       bool
}

// ListPendingReviewReservations returns pending review reservations joined with non-applied organize plans.
func (d *DB) ListPendingReviewReservations(ctx context.Context, backend string, includeAllPending bool) ([]PendingReviewReservation, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	b := strings.ToLower(strings.TrimSpace(backend))
	query := `SELECT
		q.id, q.plan_id, q.source_key, q.source_dir, q.source_id, q.is_dir, q.source_name, q.files_json,
		COALESCE(q.manual_target_dir, ''), COALESCE(p.source_path, ''), COALESCE(p.plan_json, '')
	FROM review_queue q
	LEFT JOIN organize_plans p ON p.id = q.plan_id
	WHERE `+nonTerminalReviewStatusesSQLAliasQ+`
	  AND (q.plan_id = 0 OR p.id IS NULL OR LOWER(TRIM(p.status)) != 'applied')`
	var args []any
	if b != "" {
		query += ` AND LOWER(q.source_key) LIKE ? ESCAPE '\'`
		args = append(args, escapeLike(b)+":%")
	}
	query += ` ORDER BY q.id ASC`

	rows, err := sqlDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list pending review reservations: %w", err)
	}
	defer rows.Close()

	type reservationEntry struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	type reservationMove struct {
		Source reservationEntry `json:"source"`
	}
	type reservationPlan struct {
		SourceDir          string            `json:"source_dir"`
		SourceName         string            `json:"source_name"`
		Files              []reservationEntry `json:"files"`
		Moves              []reservationMove  `json:"moves"`
		Junk               []reservationEntry `json:"junk"`
		ProtectedFiles     []reservationEntry `json:"protected_files"`
		StorageInstanceID  string            `json:"storage_instance_id"`
		ExplicitMode       string            `json:"explicit_mode"`
		ExplicitTargetDir  string            `json:"explicit_target_dir"`
		ExplicitCategoryID string            `json:"explicit_category_id"`
		TaskKind           string            `json:"task_kind"`
	}

	joinPath := func(base, rel string) string {
		b := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(base), `\`, "/"), "/")
		r := strings.Trim(strings.ReplaceAll(strings.TrimSpace(rel), `\`, "/"), "/")
		if b == "" {
			return r
		}
		if r == "" {
			return b
		}
		return b + "/" + r
	}

	out := make([]PendingReviewReservation, 0)
	for rows.Next() {
		var (
			res                       PendingReviewReservation
			isDirInt                  int
			sourceName, filesJSON     string
			manualTargetDir           string
			planSourcePath, planJSON  string
		)
		if err := rows.Scan(
			&res.ReviewID, &res.PlanID, &res.SourceKey, &res.SourceDir, &res.SourceID,
			&isDirInt, &sourceName, &filesJSON, &manualTargetDir, &planSourcePath, &planJSON,
		); err != nil {
			return nil, fmt.Errorf("scan pending review reservation: %w", err)
		}
		res.IsDir = isDirInt != 0

		var snap reservationPlan
		if strings.TrimSpace(planJSON) != "" && strings.TrimSpace(planJSON) != "{}" {
			_ = json.Unmarshal([]byte(planJSON), &snap)
		}
		isScopedTargetDir := strings.TrimSpace(snap.ExplicitTargetDir) != "" && strings.TrimSpace(manualTargetDir) == ""
		res.Explicit = strings.TrimSpace(snap.ExplicitMode) != "" ||
			isScopedTargetDir ||
			strings.TrimSpace(snap.ExplicitCategoryID) != "" ||
			snap.TaskKind == "replacement" ||
			snap.TaskKind == "replacement_pending_target"
		if !includeAllPending && !res.Explicit {
			continue
		}

		res.StorageScope = NormalizeStorageScope(snap.StorageInstanceID)
		res.PlanSourcePath = strings.TrimSpace(planSourcePath)
		if res.PlanSourcePath == "" {
			srcDir := strings.TrimSpace(snap.SourceDir)
			if srcDir == "" {
				srcDir = strings.TrimSpace(res.SourceDir)
			}
			srcName := strings.TrimSpace(snap.SourceName)
			if srcName == "" {
				srcName = strings.TrimSpace(sourceName)
			}
			if srcDir != "" || srcName != "" {
				res.PlanSourcePath = joinPath(srcDir, srcName)
			}
		}

		var queuedFiles []reservationEntry
		if strings.TrimSpace(filesJSON) != "" && strings.TrimSpace(filesJSON) != "[]" {
			_ = json.Unmarshal([]byte(filesJSON), &queuedFiles)
		}

		seenIDs := make(map[string]struct{})
		seenPaths := make(map[string]struct{})
		addID := func(id string) {
			id = strings.TrimSpace(id)
			if id == "" {
				return
			}
			if _, ok := seenIDs[id]; !ok {
				seenIDs[id] = struct{}{}
				res.FileIDs = append(res.FileIDs, id)
			}
		}
		addPath := func(p string) {
			p = strings.TrimSpace(p)
			if p == "" {
				return
			}
			if _, ok := seenPaths[p]; !ok {
				seenPaths[p] = struct{}{}
				res.FilePaths = append(res.FilePaths, p)
			}
		}

		var baseDir string
		if res.IsDir {
			baseDir = res.PlanSourcePath
			if baseDir == "" {
				baseDir = joinPath(res.SourceDir, sourceName)
			}
		} else {
			baseDir = strings.TrimSpace(snap.SourceDir)
			if baseDir == "" {
				baseDir = strings.TrimSpace(res.SourceDir)
			}
			if res.PlanSourcePath != "" {
				addPath(res.PlanSourcePath)
			}
			if res.SourceID != "" {
				addID(res.SourceID)
				if strings.HasPrefix(strings.ReplaceAll(strings.TrimSpace(res.SourceID), `\`, "/"), "/") {
					addPath(normalizeMigrationPath(res.SourceID))
				}
			}
		}

		collectEntry := func(e reservationEntry) {
			addID(e.ID)
			if idNorm := strings.ReplaceAll(strings.TrimSpace(e.ID), `\`, "/"); strings.HasPrefix(idNorm, "/") {
				addPath(normalizeMigrationPath(idNorm))
			}
			if strings.TrimSpace(e.Name) != "" && baseDir != "" {
				addPath(joinPath(baseDir, e.Name))
			}
		}

		for _, e := range queuedFiles {
			collectEntry(e)
		}
		for _, e := range snap.Files {
			collectEntry(e)
		}
		for _, m := range snap.Moves {
			collectEntry(m.Source)
		}
		for _, e := range snap.Junk {
			collectEntry(e)
		}
		for _, e := range snap.ProtectedFiles {
			collectEntry(e)
		}

		out = append(out, res)
	}
	return out, rows.Err()
}

// PendingReviewSources returns the physical sources reserved by scoped requests
// or replacement reviews. A new inbox route can change the source key, so look
// up the original source ID independently of the current route.
func (d *DB) PendingReviewSources(ctx context.Context, backend string, includeAmbiguous bool) (map[string]int64, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()
	rows, err := sqlDB.QueryContext(ctx, `SELECT q.source_id, q.plan_id FROM review_queue q
		JOIN organize_plans p ON p.id = q.plan_id
		WHERE `+nonTerminalReviewStatusesSQLAliasQ+` AND q.source_key LIKE ? AND p.status != 'applied'
		AND (json_extract(p.plan_json, '$.explicit_mode') IS NOT NULL
			OR (json_extract(p.plan_json, '$.explicit_target_dir') IS NOT NULL AND TRIM(COALESCE(q.manual_target_dir, '')) = '')
			OR json_extract(p.plan_json, '$.explicit_category_id') IS NOT NULL
			OR json_extract(p.plan_json, '$.task_kind') = 'replacement'
			OR (? AND json_extract(p.plan_json, '$.task_kind') = 'replacement_pending_target'))`,
		backend+":%", includeAmbiguous)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reserved := make(map[string]int64)
	for rows.Next() {
		var source string
		var planID int64
		if err := rows.Scan(&source, &planID); err != nil {
			return nil, err
		}
		reserved[source] = planID
	}
	return reserved, rows.Err()
}

// GetOrganizePlan fetches a persisted organize plan snapshot by ID.
func (d *DB) GetOrganizePlan(ctx context.Context, id int64) (*OrganizePlanRecord, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	row := sqlDB.QueryRowContext(
		ctx,
		`SELECT id, run_id, source_key, root_id, category_id, organize_mode, status,
			source_path, target_dir, plan_json, created_at, updated_at
		FROM organize_plans WHERE id = ?`,
		id,
	)
	var p OrganizePlanRecord
	err = row.Scan(
		&p.ID, &p.RunID, &p.SourceKey, &p.RootID, &p.CategoryID, &p.OrganizeMode,
		&p.Status, &p.SourcePath, &p.TargetDir, &p.PlanJSON, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get organize plan %d: %w", id, err)
	}
	return &p, nil
}

// GetOrganizePlanByRunSource loads an organize plan snapshot by (run_id, source_key).
func (d *DB) GetOrganizePlanByRunSource(ctx context.Context, runID int64, sourceKey string) (*OrganizePlanRecord, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	row := sqlDB.QueryRowContext(
		ctx,
		`SELECT id, run_id, source_key, root_id, category_id, organize_mode, status,
			source_path, target_dir, plan_json, created_at, updated_at
		FROM organize_plans WHERE run_id = ? AND source_key = ? ORDER BY id DESC LIMIT 1`,
		runID, strings.TrimSpace(sourceKey),
	)
	var p OrganizePlanRecord
	err = row.Scan(
		&p.ID, &p.RunID, &p.SourceKey, &p.RootID, &p.CategoryID, &p.OrganizeMode,
		&p.Status, &p.SourcePath, &p.TargetDir, &p.PlanJSON, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get organize plan (%d, %q): %w", runID, sourceKey, err)
	}
	return &p, nil
}

// ListOrganizePlans lists organize plan snapshots filtered by optional runID (>0) and/or sourceKey.
func (d *DB) ListOrganizePlans(ctx context.Context, runID int64, sourceKey string, limit int) ([]OrganizePlanRecord, error) {
	if limit <= 0 {
		limit = 100
	}
	clauses := make([]string, 0, 2)
	args := make([]any, 0, 3)
	if runID > 0 {
		clauses = append(clauses, `run_id = ?`)
		args = append(args, runID)
	}
	if sk := strings.TrimSpace(sourceKey); sk != "" {
		clauses = append(clauses, `source_key = ?`)
		args = append(args, sk)
	}
	q := `SELECT id, run_id, source_key, root_id, category_id, organize_mode, status,
		source_path, target_dir, plan_json, created_at, updated_at
	FROM organize_plans`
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
		return nil, fmt.Errorf("list organize plans: %w", err)
	}
	defer rows.Close()

	out := make([]OrganizePlanRecord, 0)
	for rows.Next() {
		var p OrganizePlanRecord
		if err := rows.Scan(
			&p.ID, &p.RunID, &p.SourceKey, &p.RootID, &p.CategoryID, &p.OrganizeMode,
			&p.Status, &p.SourcePath, &p.TargetDir, &p.PlanJSON, &p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan organize plan: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// UpdateOrganizePlanStatus updates the status of an organize plan snapshot.
func (d *DB) UpdateOrganizePlanStatus(ctx context.Context, id int64, status string) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE organize_plans SET status = ?, updated_at = ? WHERE id = ?`,
		strings.ToLower(strings.TrimSpace(status)), time.Now().Unix(), id,
	)
	if err != nil {
		return fmt.Errorf("update organize plan status %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
