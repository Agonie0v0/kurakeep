package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

const defaultLearnEventsLimit = 100

// LearnEvent records a user's manual title correction for future analysis.
type LearnEvent struct {
	ID         int64  `json:"id"`
	ReviewID   int64  `json:"review_id"`
	Kind       string `json:"kind"`
	RawName    string `json:"raw_name"`
	AutoTitle  string `json:"auto_title"`
	FixedTitle string `json:"fixed_title"`
	CreatedAt  int64  `json:"created_at"`
}

// LearnCandidate tracks candidate ad words or bracket hints discovered from user corrections.
type LearnCandidate struct {
	ID         int64  `json:"id"`
	Token      string `json:"token"`
	TargetList string `json:"target_list"`
	Hits       int    `json:"hits"`
	SampleRaw  string `json:"sample_raw"`
	Status     string `json:"status"`
	UpdatedAt  int64  `json:"updated_at"`
}

// TitleAlias maps a recurring noisy title pattern to its canonical replacement.
type TitleAlias struct {
	ID        int64  `json:"id"`
	Pattern   string `json:"pattern"`
	Canonical string `json:"canonical"`
	Hits      int    `json:"hits"`
	CreatedAt int64  `json:"created_at"`
}

// DuplicateGroup represents a set of ingested history items sharing the same content fingerprint.
type DuplicateGroup struct {
	ID            int64   `json:"id"`
	Fingerprint   string  `json:"fingerprint"`
	MediaType     string  `json:"media_type"`
	Status        string  `json:"status"`
	HistoryIDs    []int64 `json:"history_ids"`
	RecommendedID int64   `json:"recommended_id"`
	UpdatedAt     int64   `json:"updated_at"`
}

// RunAction logs an atomic cloud storage mutation within a run to support undo/rollback.
type RunAction struct {
	ID         int64  `json:"id"`
	RunID      int64  `json:"run_id"`
	HistoryID  int64  `json:"history_id"`
	Seq        int    `json:"seq"`
	ActionType string `json:"action_type"`
	Backend    string `json:"backend"`
	SrcID      string `json:"src_id"`
	DstID      string `json:"dst_id"`
	OldName    string `json:"old_name"`
	NewName    string `json:"new_name"`
	ParentID   string `json:"parent_id"`
	Status     string `json:"status"`
	MetaJSON   string `json:"meta_json,omitempty"`
	CreatedAt  int64  `json:"created_at"`
}

// initV1Tables creates all v1.0.0 feature tables and indexes.
// Caller must own initialization (Open or connMu.Lock in ReplaceFromFile).
func (d *DB) initV1Tables(ctx context.Context) error {
	schema := `
CREATE TABLE IF NOT EXISTS learn_events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	review_id INTEGER NOT NULL DEFAULT 0,
	kind TEXT NOT NULL DEFAULT '',
	raw_name TEXT NOT NULL DEFAULT '',
	auto_title TEXT NOT NULL DEFAULT '',
	fixed_title TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_learn_events_created ON learn_events(created_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS learn_candidates (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	token TEXT NOT NULL,
	target_list TEXT NOT NULL,
	hits INTEGER NOT NULL DEFAULT 1,
	sample_raw TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending',
	updated_at INTEGER NOT NULL DEFAULT 0,
	UNIQUE(token, target_list)
);

CREATE INDEX IF NOT EXISTS idx_learn_candidates_status ON learn_candidates(status, hits DESC, updated_at DESC);

CREATE TABLE IF NOT EXISTS title_aliases (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	pattern TEXT UNIQUE NOT NULL,
	canonical TEXT NOT NULL,
	hits INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS duplicate_groups (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	fingerprint TEXT UNIQUE NOT NULL,
	media_type TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending',
	history_ids_json TEXT NOT NULL DEFAULT '[]',
	recommended_id INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_duplicate_groups_status ON duplicate_groups(status, updated_at DESC);

CREATE TABLE IF NOT EXISTS run_actions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	run_id INTEGER NOT NULL DEFAULT 0,
	history_id INTEGER NOT NULL DEFAULT 0,
	seq INTEGER NOT NULL DEFAULT 0,
	action_type TEXT NOT NULL DEFAULT '',
	backend TEXT NOT NULL DEFAULT '',
	src_id TEXT NOT NULL DEFAULT '',
	dst_id TEXT NOT NULL DEFAULT '',
	old_name TEXT NOT NULL DEFAULT '',
	new_name TEXT NOT NULL DEFAULT '',
	parent_id TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'done',
	meta_json TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_run_actions_run_seq ON run_actions(run_id, seq);
`
	if _, err := d.sqlDB.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("init v1 tables: %w", err)
	}
	if err := d.ensureColumn(ctx, "run_actions", "meta_json", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return fmt.Errorf("migrate column run_actions.meta_json: %w", err)
	}
	return nil
}

// --- 1. learn_events ---

// InsertLearnEvent persists a learning event and populates ev.ID and ev.CreatedAt.
func (d *DB) InsertLearnEvent(ctx context.Context, ev *LearnEvent) error {
	if ev == nil {
		return errors.New("learn event is nil")
	}
	if ev.CreatedAt == 0 {
		ev.CreatedAt = time.Now().Unix()
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`INSERT INTO learn_events (review_id, kind, raw_name, auto_title, fixed_title, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		ev.ReviewID, ev.Kind, ev.RawName, ev.AutoTitle, ev.FixedTitle, ev.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert learn event: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("learn event last insert id: %w", err)
	}
	ev.ID = id
	return nil
}

// ListLearnEvents returns recent learning events ordered newest-first.
func (d *DB) ListLearnEvents(ctx context.Context, limit int) ([]LearnEvent, error) {
	if limit <= 0 {
		limit = defaultLearnEventsLimit
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT id, review_id, kind, raw_name, auto_title, fixed_title, created_at
		 FROM learn_events ORDER BY id DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list learn events: %w", err)
	}
	defer rows.Close()

	out := make([]LearnEvent, 0)
	for rows.Next() {
		var ev LearnEvent
		if err := rows.Scan(
			&ev.ID, &ev.ReviewID, &ev.Kind, &ev.RawName,
			&ev.AutoTitle, &ev.FixedTitle, &ev.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan learn event: %w", err)
		}
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate learn events: %w", err)
	}
	return out, nil
}

// --- 2. learn_candidates ---

// UpsertLearnCandidate inserts a pending candidate with hits=1, or increments hits if an
// existing candidate is still pending. Rejected or accepted candidates are left untouched.
func (d *DB) UpsertLearnCandidate(ctx context.Context, token, targetList, sampleRaw string) error {
	token = strings.TrimSpace(token)
	targetList = strings.TrimSpace(targetList)
	if token == "" || targetList == "" {
		return errors.New("token and target_list are required")
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	now := time.Now().Unix()
	_, err = sqlDB.ExecContext(
		ctx,
		`INSERT INTO learn_candidates (token, target_list, hits, sample_raw, status, updated_at)
		 VALUES (?, ?, 1, ?, 'pending', ?)
		 ON CONFLICT(token, target_list) DO UPDATE SET
			hits = CASE WHEN learn_candidates.status = 'pending' THEN learn_candidates.hits + 1 ELSE learn_candidates.hits END,
			sample_raw = CASE WHEN learn_candidates.status = 'pending' AND excluded.sample_raw != '' THEN excluded.sample_raw ELSE learn_candidates.sample_raw END,
			updated_at = CASE WHEN learn_candidates.status = 'pending' THEN excluded.updated_at ELSE learn_candidates.updated_at END`,
		token, targetList, strings.TrimSpace(sampleRaw), now,
	)
	if err != nil {
		return fmt.Errorf("upsert learn candidate (%q, %q): %w", token, targetList, err)
	}
	return nil
}

// ListLearnCandidates returns learning candidates filtered by optional status and minimum hit count.
func (d *DB) ListLearnCandidates(ctx context.Context, status string, minHits int) ([]LearnCandidate, error) {
	status = strings.TrimSpace(status)
	clauses := make([]string, 0, 2)
	args := make([]any, 0, 2)
	if status != "" && !strings.EqualFold(status, "all") {
		clauses = append(clauses, `status = ?`)
		args = append(args, status)
	}
	if minHits > 0 {
		clauses = append(clauses, `hits >= ?`)
		args = append(args, minHits)
	}

	query := `SELECT id, token, target_list, hits, sample_raw, status, updated_at FROM learn_candidates`
	if len(clauses) > 0 {
		query += " WHERE " + strings.Join(clauses, " AND ")
	}
	query += ` ORDER BY hits DESC, updated_at DESC, id DESC`

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list learn candidates: %w", err)
	}
	defer rows.Close()

	out := make([]LearnCandidate, 0)
	for rows.Next() {
		var c LearnCandidate
		if err := rows.Scan(&c.ID, &c.Token, &c.TargetList, &c.Hits, &c.SampleRaw, &c.Status, &c.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan learn candidate: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate learn candidates: %w", err)
	}
	return out, nil
}

// GetLearnCandidate fetches a single learning candidate by ID.
func (d *DB) GetLearnCandidate(ctx context.Context, id int64) (*LearnCandidate, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	var c LearnCandidate
	err = sqlDB.QueryRowContext(
		ctx,
		`SELECT id, token, target_list, hits, sample_raw, status, updated_at FROM learn_candidates WHERE id = ?`,
		id,
	).Scan(&c.ID, &c.Token, &c.TargetList, &c.Hits, &c.SampleRaw, &c.Status, &c.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get learn candidate %d: %w", id, err)
	}
	return &c, nil
}

// UpdateLearnCandidateStatus updates the status and updated_at timestamp of a learning candidate.
func (d *DB) UpdateLearnCandidateStatus(ctx context.Context, id int64, status string) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE learn_candidates SET status = ?, updated_at = ? WHERE id = ?`,
		strings.TrimSpace(status), time.Now().Unix(), id,
	)
	if err != nil {
		return fmt.Errorf("update learn candidate status %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// --- 3. title_aliases ---

// ListTitleAliases returns all configured title aliases ordered by hits desc then id desc.
func (d *DB) ListTitleAliases(ctx context.Context) ([]TitleAlias, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT id, pattern, canonical, hits, created_at FROM title_aliases ORDER BY hits DESC, id DESC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list title aliases: %w", err)
	}
	defer rows.Close()

	out := make([]TitleAlias, 0)
	for rows.Next() {
		var a TitleAlias
		if err := rows.Scan(&a.ID, &a.Pattern, &a.Canonical, &a.Hits, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan title alias: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate title aliases: %w", err)
	}
	return out, nil
}

// UpsertTitleAlias inserts a new alias or updates the canonical replacement for an existing pattern.
func (d *DB) UpsertTitleAlias(ctx context.Context, pattern, canonical string) (*TitleAlias, error) {
	pattern = strings.TrimSpace(pattern)
	canonical = strings.TrimSpace(canonical)
	if pattern == "" || canonical == "" {
		return nil, errors.New("别名的匹配词和规范词均不能为空")
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	now := time.Now().Unix()
	var a TitleAlias
	err = sqlDB.QueryRowContext(
		ctx,
		`INSERT INTO title_aliases (pattern, canonical, hits, created_at)
		 VALUES (?, ?, 0, ?)
		 ON CONFLICT(pattern) DO UPDATE SET
			canonical = excluded.canonical
		 RETURNING id, pattern, canonical, hits, created_at`,
		pattern, canonical, now,
	).Scan(&a.ID, &a.Pattern, &a.Canonical, &a.Hits, &a.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("upsert title alias %q: %w", pattern, err)
	}
	return &a, nil
}

// DeleteTitleAlias deletes a title alias by ID.
func (d *DB) DeleteTitleAlias(ctx context.Context, id int64) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(ctx, `DELETE FROM title_aliases WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete title alias %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// IncrementAliasHits increments the hit counter of the alias matching pattern.
func (d *DB) IncrementAliasHits(ctx context.Context, pattern string) error {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return nil
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	_, err = sqlDB.ExecContext(
		ctx,
		`UPDATE title_aliases SET hits = hits + 1 WHERE pattern = ?`,
		pattern,
	)
	if err != nil {
		return fmt.Errorf("increment alias hits %q: %w", pattern, err)
	}
	return nil
}

// --- 4. duplicate_groups ---

// UpsertDuplicateGroup inserts or updates a duplicate group keyed by Fingerprint.
// When an existing group has status='keep_all' and the exact same sorted set of HistoryIDs,
// its 'keep_all' status is preserved instead of being reset.
func (d *DB) UpsertDuplicateGroup(ctx context.Context, g *DuplicateGroup) error {
	if g == nil {
		return errors.New("duplicate group is nil")
	}
	g.Fingerprint = strings.TrimSpace(g.Fingerprint)
	if g.Fingerprint == "" {
		return errors.New("duplicate group fingerprint is required")
	}
	if strings.TrimSpace(g.Status) == "" {
		g.Status = "pending"
	}

	normalizedIDs := normalizeInt64Slice(g.HistoryIDs)
	g.HistoryIDs = normalizedIDs
	idsJSON, err := marshalInt64Slice(normalizedIDs)
	if err != nil {
		return fmt.Errorf("marshal duplicate history_ids: %w", err)
	}
	now := time.Now().Unix()

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	err = sqlDB.QueryRowContext(
		ctx,
		`INSERT INTO duplicate_groups (fingerprint, media_type, status, history_ids_json, recommended_id, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(fingerprint) DO UPDATE SET
			media_type = excluded.media_type,
			status = CASE
				WHEN duplicate_groups.status = 'keep_all' AND duplicate_groups.history_ids_json = excluded.history_ids_json
				THEN 'keep_all'
				ELSE excluded.status
			END,
			history_ids_json = excluded.history_ids_json,
			recommended_id = excluded.recommended_id,
			updated_at = excluded.updated_at
		 RETURNING id, status, updated_at`,
		g.Fingerprint, g.MediaType, g.Status, idsJSON, g.RecommendedID, now,
	).Scan(&g.ID, &g.Status, &g.UpdatedAt)
	if err != nil {
		return fmt.Errorf("upsert duplicate group %q: %w", g.Fingerprint, err)
	}
	return nil
}

// ListDuplicateGroups returns duplicate groups filtered by status (empty or "all" returns all).
func (d *DB) ListDuplicateGroups(ctx context.Context, status string) ([]DuplicateGroup, error) {
	status = strings.TrimSpace(status)
	var (
		query string
		args  []any
	)
	if status == "" || strings.EqualFold(status, "all") {
		query = `SELECT id, fingerprint, media_type, status, history_ids_json, recommended_id, updated_at
			FROM duplicate_groups ORDER BY updated_at DESC, id DESC`
	} else {
		query = `SELECT id, fingerprint, media_type, status, history_ids_json, recommended_id, updated_at
			FROM duplicate_groups WHERE status = ? ORDER BY updated_at DESC, id DESC`
		args = append(args, status)
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list duplicate groups: %w", err)
	}
	defer rows.Close()

	out := make([]DuplicateGroup, 0)
	for rows.Next() {
		g, err := scanDuplicateGroupRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan duplicate group: %w", err)
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate duplicate groups: %w", err)
	}
	return out, nil
}

// GetDuplicateGroup fetches a single duplicate group by ID.
func (d *DB) GetDuplicateGroup(ctx context.Context, id int64) (*DuplicateGroup, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	row := sqlDB.QueryRowContext(
		ctx,
		`SELECT id, fingerprint, media_type, status, history_ids_json, recommended_id, updated_at
		 FROM duplicate_groups WHERE id = ?`,
		id,
	)
	g, err := scanDuplicateGroupRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get duplicate group %d: %w", id, err)
	}
	return &g, nil
}

// GetDuplicateGroupByFingerprint fetches a single duplicate group by unique fingerprint.
func (d *DB) GetDuplicateGroupByFingerprint(ctx context.Context, fp string) (*DuplicateGroup, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	row := sqlDB.QueryRowContext(
		ctx,
		`SELECT id, fingerprint, media_type, status, history_ids_json, recommended_id, updated_at
		 FROM duplicate_groups WHERE fingerprint = ?`,
		strings.TrimSpace(fp),
	)
	g, err := scanDuplicateGroupRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get duplicate group by fingerprint %q: %w", fp, err)
	}
	return &g, nil
}

// UpdateDuplicateGroupStatus updates the status and updated_at timestamp of a duplicate group.
func (d *DB) UpdateDuplicateGroupStatus(ctx context.Context, id int64, status string) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE duplicate_groups SET status = ?, updated_at = ? WHERE id = ?`,
		strings.TrimSpace(status), time.Now().Unix(), id,
	)
	if err != nil {
		return fmt.Errorf("update duplicate group status %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func scanDuplicateGroupRow(s rowScanner) (DuplicateGroup, error) {
	var (
		g       DuplicateGroup
		idsJSON string
	)
	if err := s.Scan(
		&g.ID, &g.Fingerprint, &g.MediaType, &g.Status,
		&idsJSON, &g.RecommendedID, &g.UpdatedAt,
	); err != nil {
		return g, err
	}
	g.HistoryIDs = unmarshalInt64Slice(idsJSON)
	return g, nil
}

// --- 5. run_actions ---

// InsertRunAction appends an action record for a run and populates act.ID and act.CreatedAt.
func (d *DB) InsertRunAction(ctx context.Context, act *RunAction) error {
	if act == nil {
		return errors.New("run action is nil")
	}
	if strings.TrimSpace(act.Status) == "" {
		act.Status = "done"
	}
	if act.CreatedAt == 0 {
		act.CreatedAt = time.Now().Unix()
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`INSERT INTO run_actions (
			run_id, history_id, seq, action_type, backend,
			src_id, dst_id, old_name, new_name, parent_id, status, meta_json, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		act.RunID, act.HistoryID, act.Seq, act.ActionType, act.Backend,
		act.SrcID, act.DstID, act.OldName, act.NewName, act.ParentID, act.Status, act.MetaJSON, act.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert run action: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("run action last insert id: %w", err)
	}
	act.ID = id
	return nil
}

// ListRunActions returns all action records for runID ordered by seq ASC, id ASC.
func (d *DB) ListRunActions(ctx context.Context, runID int64) ([]RunAction, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT id, run_id, history_id, seq, action_type, backend,
			src_id, dst_id, old_name, new_name, parent_id, status, meta_json, created_at
		 FROM run_actions WHERE run_id = ? ORDER BY seq ASC, id ASC`,
		runID,
	)
	if err != nil {
		return nil, fmt.Errorf("list run actions for run %d: %w", runID, err)
	}
	defer rows.Close()

	out := make([]RunAction, 0)
	for rows.Next() {
		var a RunAction
		if err := rows.Scan(
			&a.ID, &a.RunID, &a.HistoryID, &a.Seq, &a.ActionType, &a.Backend,
			&a.SrcID, &a.DstID, &a.OldName, &a.NewName, &a.ParentID, &a.Status, &a.MetaJSON, &a.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan run action: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate run actions: %w", err)
	}
	return out, nil
}

// UpdateRunActionStatus updates the status of a recorded run action.
func (d *DB) UpdateRunActionStatus(ctx context.Context, id int64, status string) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE run_actions SET status = ? WHERE id = ?`,
		strings.TrimSpace(status), id,
	)
	if err != nil {
		return fmt.Errorf("update run action status %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// --- helpers ---

func normalizeInt64Slice(in []int64) []int64 {
	if len(in) == 0 {
		return []int64{}
	}
	cp := slices.Clone(in)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	return slices.Compact(cp)
}

func marshalInt64Slice(in []int64) (string, error) {
	if len(in) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(in)
	if err != nil {
		return "[]", err
	}
	return string(b), nil
}

func unmarshalInt64Slice(raw string) []int64 {
	if strings.TrimSpace(raw) == "" {
		return []int64{}
	}
	var out []int64
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []int64{}
	}
	return out
}
