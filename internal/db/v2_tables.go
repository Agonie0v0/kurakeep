package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/jav"
)

const v2HistoryBackfillDoneKVKey = "v2_history_backfill_done"

const v2SchemaSQL = `
CREATE TABLE IF NOT EXISTS library_roots (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	storage_scope TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL DEFAULT '',
	category_id TEXT NOT NULL DEFAULT '',
	backend TEXT NOT NULL DEFAULT '',
	root_kind TEXT NOT NULL DEFAULT 'library',
	root_path TEXT NOT NULL DEFAULT '',
	organize_mode TEXT NOT NULL DEFAULT 'move',
	status TEXT NOT NULL DEFAULT 'online',
	offline_reason TEXT NOT NULL DEFAULT '',
	watch_enabled INTEGER NOT NULL DEFAULT 0,
	watch_interval_sec INTEGER NOT NULL DEFAULT 0,
	last_scanned_at INTEGER NOT NULL DEFAULT 0,
	item_count INTEGER NOT NULL DEFAULT 0,
	total_bytes INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL DEFAULT 0,
	UNIQUE(backend, root_kind, root_path)
);
CREATE INDEX IF NOT EXISTS idx_library_roots_cat ON library_roots(category_id, backend);
CREATE INDEX IF NOT EXISTS idx_library_roots_status ON library_roots(status, last_scanned_at);

CREATE TABLE IF NOT EXISTS media_items (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	scan_revision INTEGER NOT NULL DEFAULT 0,
	revision INTEGER NOT NULL DEFAULT 0,
	history_id INTEGER NOT NULL DEFAULT 0,
	root_id INTEGER NOT NULL DEFAULT 0,
	item_key TEXT UNIQUE NOT NULL,
	category_id TEXT NOT NULL DEFAULT '',
	number TEXT NOT NULL DEFAULT '',
	original_number TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	original_title TEXT NOT NULL DEFAULT '',
	translated_title TEXT NOT NULL DEFAULT '',
	summary TEXT NOT NULL DEFAULT '',
	original_summary TEXT NOT NULL DEFAULT '',
	translated_summary TEXT NOT NULL DEFAULT '',
	provider TEXT NOT NULL DEFAULT '',
	provider_id TEXT NOT NULL DEFAULT '',
	homepage TEXT NOT NULL DEFAULT '',
	release_date TEXT NOT NULL DEFAULT '',
	year INTEGER NOT NULL DEFAULT 0,
	runtime INTEGER NOT NULL DEFAULT 0,
	director TEXT NOT NULL DEFAULT '',
	maker TEXT NOT NULL DEFAULT '',
	label TEXT NOT NULL DEFAULT '',
	series TEXT NOT NULL DEFAULT '',
	genres_json TEXT NOT NULL DEFAULT '[]',
	tags_json TEXT NOT NULL DEFAULT '[]',
	actors_json TEXT NOT NULL DEFAULT '[]',
	user_rating INTEGER NOT NULL DEFAULT 0,
	user_tags_json TEXT NOT NULL DEFAULT '[]',
	suffix TEXT NOT NULL DEFAULT '',
	quality_tier TEXT NOT NULL DEFAULT '',
	has_subtitle INTEGER NOT NULL DEFAULT 0,
	is_uncensored INTEGER NOT NULL DEFAULT 0,
	is_vr INTEGER NOT NULL DEFAULT 0,
	is_hdr INTEGER NOT NULL DEFAULT 0,
	target_dir TEXT NOT NULL DEFAULT '',
	target_dir_id TEXT NOT NULL DEFAULT '',
	primary_file_id TEXT NOT NULL DEFAULT '',
	file_size INTEGER NOT NULL DEFAULT 0,
	nfo_xml TEXT NOT NULL DEFAULT '',
	nfo_updated_at INTEGER NOT NULL DEFAULT 0,
	locked_fields_json TEXT NOT NULL DEFAULT '[]',
	field_traces_json TEXT NOT NULL DEFAULT '{}',
	emby_item_id TEXT NOT NULL DEFAULT '',
	emby_status TEXT NOT NULL DEFAULT '',
	link_status TEXT NOT NULL DEFAULT '',
	storage_scope TEXT NOT NULL DEFAULT '',
	ingested_at INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_media_items_history_id ON media_items(history_id) WHERE history_id > 0;
CREATE INDEX IF NOT EXISTS idx_media_items_root_cat ON media_items(root_id, category_id, ingested_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_media_items_number ON media_items(number COLLATE NOCASE);
CREATE INDEX IF NOT EXISTS idx_media_items_quality ON media_items(quality_tier COLLATE NOCASE, has_subtitle);

CREATE TABLE IF NOT EXISTS media_versions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	media_item_id INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
	version_key TEXT NOT NULL DEFAULT '',
	label TEXT NOT NULL DEFAULT '',
	quality_tier TEXT NOT NULL DEFAULT '',
	resolution TEXT NOT NULL DEFAULT '',
	codec TEXT NOT NULL DEFAULT '',
	has_subtitle INTEGER NOT NULL DEFAULT 0,
	is_uncensored INTEGER NOT NULL DEFAULT 0,
	is_primary INTEGER NOT NULL DEFAULT 0,
	total_size INTEGER NOT NULL DEFAULT 0,
	target_dir TEXT NOT NULL DEFAULT '',
	fingerprint TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL DEFAULT 0,
	UNIQUE(media_item_id, version_key)
);
CREATE INDEX IF NOT EXISTS idx_media_versions_item ON media_versions(media_item_id, is_primary DESC, id ASC);

CREATE TABLE IF NOT EXISTS media_files (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	media_item_id INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
	version_id INTEGER NOT NULL DEFAULT 0,
	file_key TEXT UNIQUE NOT NULL,
	kind TEXT NOT NULL DEFAULT 'video',
	file_name TEXT NOT NULL DEFAULT '',
	file_path TEXT NOT NULL DEFAULT '',
	storage_file_id TEXT NOT NULL DEFAULT '',
	pick_code TEXT NOT NULL DEFAULT '',
	size INTEGER NOT NULL DEFAULT 0,
	mtime INTEGER NOT NULL DEFAULT 0,
	part INTEGER NOT NULL DEFAULT 0,
	lang TEXT NOT NULL DEFAULT '',
	fingerprint TEXT NOT NULL DEFAULT '',
	quality_json TEXT NOT NULL DEFAULT '{}',
	created_at INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_media_files_item ON media_files(media_item_id, kind, part, id);

CREATE TABLE IF NOT EXISTS media_assets (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	media_item_id INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
	kind TEXT NOT NULL,
	asset_key TEXT NOT NULL DEFAULT '',
	source_url TEXT NOT NULL DEFAULT '',
	local_path TEXT NOT NULL DEFAULT '',
	cloud_file_id TEXT NOT NULL DEFAULT '',
	cache_file TEXT NOT NULL DEFAULT '',
	width INTEGER NOT NULL DEFAULT 0,
	height INTEGER NOT NULL DEFAULT 0,
	size INTEGER NOT NULL DEFAULT 0,
	mtime INTEGER NOT NULL DEFAULT 0,
	fingerprint TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'present',
	provider TEXT NOT NULL DEFAULT '',
	error_msg TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL DEFAULT 0,
	UNIQUE(media_item_id, kind, asset_key)
);
CREATE INDEX IF NOT EXISTS idx_media_assets_kind_status ON media_assets(kind, status, media_item_id);

CREATE TABLE IF NOT EXISTS scrape_cache (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	provider TEXT NOT NULL,
	query_key TEXT NOT NULL,
	payload_json TEXT NOT NULL DEFAULT '{}',
	found INTEGER NOT NULL DEFAULT 1,
	expires_at INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL DEFAULT 0,
	UNIQUE(provider, query_key)
);
CREATE INDEX IF NOT EXISTS idx_scrape_cache_expires ON scrape_cache(expires_at);

CREATE TABLE IF NOT EXISTS scrape_jobs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	job_key TEXT NOT NULL DEFAULT '',
	media_item_id INTEGER NOT NULL DEFAULT 0,
	source_key TEXT NOT NULL DEFAULT '',
	number TEXT NOT NULL DEFAULT '',
	category_id TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending',
	step TEXT NOT NULL DEFAULT '',
	failed_step TEXT NOT NULL DEFAULT '',
	attempts INTEGER NOT NULL DEFAULT 0,
	max_attempts INTEGER NOT NULL DEFAULT 3,
	error_msg TEXT NOT NULL DEFAULT '',
	traces_json TEXT NOT NULL DEFAULT '[]',
	result_json TEXT NOT NULL DEFAULT '{}',
	created_at INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL DEFAULT 0,
	finished_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_scrape_jobs_status ON scrape_jobs(status, updated_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_scrape_jobs_number ON scrape_jobs(number COLLATE NOCASE);

CREATE TABLE IF NOT EXISTS actors (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	normalized_name TEXT UNIQUE NOT NULL,
	aliases_json TEXT NOT NULL DEFAULT '[]',
	avatar_url TEXT NOT NULL DEFAULT '',
	avatar_cache TEXT NOT NULL DEFAULT '',
	bio TEXT NOT NULL DEFAULT '',
	emby_person_id TEXT NOT NULL DEFAULT '',
	emby_sync_status TEXT NOT NULL DEFAULT '',
	emby_synced_at INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_actors_sync ON actors(emby_sync_status, updated_at DESC);

CREATE TABLE IF NOT EXISTS actor_aliases (
	normalized_alias TEXT NOT NULL,
	actor_id INTEGER NOT NULL REFERENCES actors(id) ON DELETE CASCADE,
	PRIMARY KEY(normalized_alias, actor_id)
);
CREATE INDEX IF NOT EXISTS idx_actor_aliases_actor ON actor_aliases(actor_id);

CREATE TABLE IF NOT EXISTS media_actors (
	media_item_id INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
	actor_id INTEGER NOT NULL REFERENCES actors(id) ON DELETE CASCADE,
	role_name TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY(media_item_id, actor_id)
);
CREATE INDEX IF NOT EXISTS idx_media_actors_actor ON media_actors(actor_id, media_item_id);

CREATE TABLE IF NOT EXISTS organize_plans (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	run_id INTEGER NOT NULL DEFAULT 0,
	source_key TEXT NOT NULL DEFAULT '',
	root_id INTEGER NOT NULL DEFAULT 0,
	category_id TEXT NOT NULL DEFAULT '',
	organize_mode TEXT NOT NULL DEFAULT 'move',
	status TEXT NOT NULL DEFAULT 'planned',
	source_path TEXT NOT NULL DEFAULT '',
	target_dir TEXT NOT NULL DEFAULT '',
	plan_json TEXT NOT NULL DEFAULT '{}',
	created_at INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL DEFAULT 0
);
DROP INDEX IF EXISTS idx_organize_plans_run_source;
CREATE INDEX IF NOT EXISTS idx_organize_plans_source_id ON organize_plans(source_key, id DESC);
CREATE INDEX IF NOT EXISTS idx_organize_plans_run ON organize_plans(run_id, id DESC);

CREATE TABLE IF NOT EXISTS replacement_records (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	media_item_id INTEGER NOT NULL DEFAULT 0,
	number TEXT NOT NULL DEFAULT '',
	old_path TEXT NOT NULL DEFAULT '',
	old_file_id TEXT NOT NULL DEFAULT '',
	old_size INTEGER NOT NULL DEFAULT 0,
	old_quality TEXT NOT NULL DEFAULT '',
	new_path TEXT NOT NULL DEFAULT '',
	new_file_id TEXT NOT NULL DEFAULT '',
	new_size INTEGER NOT NULL DEFAULT 0,
	new_quality TEXT NOT NULL DEFAULT '',
	recycle_path TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'replaced',
	expires_at INTEGER NOT NULL DEFAULT 0,
	restored_at INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_replacement_records_status ON replacement_records(status, expires_at, id DESC);
CREATE INDEX IF NOT EXISTS idx_replacement_records_item ON replacement_records(media_item_id, id DESC);

CREATE TABLE IF NOT EXISTS api_keys (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	token_hash TEXT UNIQUE NOT NULL,
	token_prefix TEXT NOT NULL DEFAULT '',
	token_masked TEXT NOT NULL DEFAULT '',
	scopes_json TEXT NOT NULL DEFAULT '[]',
	allowed_dirs_json TEXT NOT NULL DEFAULT '[]',
	rate_limit_rpm INTEGER NOT NULL DEFAULT 60,
	enabled INTEGER NOT NULL DEFAULT 1,
	last_used_at INTEGER NOT NULL DEFAULT 0,
	expires_at INTEGER NOT NULL DEFAULT 0,
	revoked_at INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_api_keys_enabled ON api_keys(enabled, revoked_at, id DESC);

CREATE TABLE IF NOT EXISTS deleted_history_index (
	history_id INTEGER PRIMARY KEY,
	deleted_at INTEGER NOT NULL DEFAULT 0
);
`

// initV2Tables creates the version 2 tables and their indexes.
// Caller must own initialization (Open or connMu.Lock in ReplaceFromFile).
func (d *DB) initV2Tables(ctx context.Context) error {
	if _, err := d.sqlDB.ExecContext(ctx, v2SchemaSQL); err != nil {
		return fmt.Errorf("init v2 tables: %w", err)
	}
	v2Migrations := []struct {
		table  string
		column string
		def    string
	}{
		{"library_roots", "storage_scope", "TEXT NOT NULL DEFAULT ''"},
		{"media_items", "storage_scope", "TEXT NOT NULL DEFAULT ''"},
		{"media_items", "scan_revision", "INTEGER NOT NULL DEFAULT 0"},
		{"media_items", "revision", "INTEGER NOT NULL DEFAULT 0"},
		{"media_files", "mtime", "INTEGER NOT NULL DEFAULT 0"},
		{"media_files", "pick_code", "TEXT NOT NULL DEFAULT ''"},
		{"media_assets", "mtime", "INTEGER NOT NULL DEFAULT 0"},
		{"media_assets", "fingerprint", "TEXT NOT NULL DEFAULT ''"},
	}
	for _, mig := range v2Migrations {
		if err := d.ensureColumn(ctx, mig.table, mig.column, mig.def); err != nil {
			return fmt.Errorf("migrate v2 column %s.%s: %w", mig.table, mig.column, err)
		}
	}
	if _, err := d.sqlDB.ExecContext(ctx, `CREATE TRIGGER IF NOT EXISTS media_items_scan_revision
		AFTER UPDATE ON media_items WHEN NEW.scan_revision = OLD.scan_revision
		BEGIN UPDATE media_items SET scan_revision=OLD.scan_revision+1 WHERE id=NEW.id; END;`); err != nil {
		return fmt.Errorf("create scan revision trigger: %w", err)
	}
	if _, err := d.sqlDB.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_media_items_storage_scope ON media_items(storage_scope, root_id);`); err != nil {
		return fmt.Errorf("create index idx_media_items_storage_scope: %w", err)
	}
	if err := d.migrateLibraryScopes(ctx); err != nil {
		return fmt.Errorf("migrate library storage scopes: %w", err)
	}
	// Purge legacy non-content work dedup keys (e.g. "jav:ssis-001", "cn:...", "stem:...") from media_files.fingerprint.
	if _, err := d.sqlDB.ExecContext(ctx, `UPDATE media_files SET fingerprint = '' WHERE fingerprint LIKE 'jav:%' OR fingerprint LIKE 'cn:%' OR fingerprint LIKE 'stem:%'`); err != nil {
		return fmt.Errorf("sanitize legacy media_files.fingerprint: %w", err)
	}
	if err := d.backfillActorAliases(ctx); err != nil {
		return fmt.Errorf("backfill actor aliases: %w", err)
	}
	return nil
}

// migrateV1ToV2 idempotently backfills live ingested history rows into media_items,
// media_files, actors, and media_actors. Safe to run on every Open and ReplaceFromFile.
func (d *DB) migrateV1ToV2(ctx context.Context) error {
	tx, err := d.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin v1->v2 migration tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var backfillDone string
	if err := tx.QueryRowContext(ctx, `SELECT v FROM kv WHERE k = ?`, v2HistoryBackfillDoneKVKey).Scan(&backfillDone); err == nil && strings.TrimSpace(backfillDone) != "" {
		return tx.Commit()
	}

	rows, err := tx.QueryContext(
		ctx,
		`SELECT`+historySelectCols+`
		FROM history
		WHERE dry_run = 0 AND action IN ('ingested', 'replaced')
		  AND id NOT IN (SELECT history_id FROM deleted_history_index)
		ORDER BY id ASC`,
	)
	if err != nil {
		return fmt.Errorf("query v1 ingested history: %w", err)
	}

	var pending []HistoryItem
	for rows.Next() {
		var (
			it           HistoryItem
			dryRunInt    int
			aiUsedInt    int
			actorsJSON   string
			keptJSON     string
			deletedJSON  string
			userTagsJSON string
		)
		if scanErr := rows.Scan(
			&it.ID, &it.RunID, &it.Ts, &dryRunInt, &it.MediaType, &it.Action,
			&it.OriginalName, &it.SourcePath, &it.JavNumber, &it.JavProvider,
			&it.JavID, &it.JavTitle, &actorsJSON, &it.JavCoverURL, &it.JavSuffix,
			&it.TargetDir, &keptJSON, &deletedJSON, &aiUsedInt, &it.Message,
			&it.CoverFile, &it.CoverSource, &it.TargetDirID, &it.PrimaryFileID,
			&it.FileSize, &it.QualityTier, &it.QualityJSON, &it.Fingerprint, &it.SuspectReason,
			&it.LastCheckedAt, &it.LinkStatus, &it.EmbyStatus,
			&it.UserRating, &userTagsJSON, &it.EmbyItemID,
		); scanErr != nil {
			rows.Close()
			return fmt.Errorf("scan history for v2 migration: %w", scanErr)
		}
		it.DryRun = dryRunInt != 0
		it.AiUsed = aiUsedInt != 0
		it.JavActors = unmarshalStringSlice(actorsJSON)
		it.KeptFiles = unmarshalStringSlice(keptJSON)
		it.DeletedFiles = unmarshalStringSlice(deletedJSON)
		it.UserTags = unmarshalStringSlice(userTagsJSON)
		pending = append(pending, it)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("iterate history for v2 migration: %w", err)
	}
	rows.Close()

	now := time.Now().Unix()
	if len(pending) == 0 {
		var hasIngested int
		if qerr := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM history WHERE dry_run = 0 AND action IN ('ingested', 'replaced'))`).Scan(&hasIngested); qerr == nil && hasIngested != 0 {
			if _, kerr := tx.ExecContext(ctx, `INSERT INTO kv (k, v, updated_at) VALUES (?, '1', ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v, updated_at = excluded.updated_at`, v2HistoryBackfillDoneKVKey, now); kerr != nil {
				return fmt.Errorf("mark v2 history backfill done: %w", kerr)
			}
		}
		return tx.Commit()
	}

	for _, h := range pending {
		if err := syncHistoryItemToV2Tx(ctx, tx, h, now, false); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO kv (k, v, updated_at) VALUES (?, '1', ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v, updated_at = excluded.updated_at`, v2HistoryBackfillDoneKVKey, now); err != nil {
		return fmt.Errorf("mark v2 history backfill done: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit v1->v2 migration tx: %w", err)
	}
	return nil
}

func historyWorkKey(h HistoryItem) string {
	num := strings.TrimSpace(h.JavNumber)
	if len(h.KeptFiles) > 0 {
		groups := jav.GroupFilesByWork(h.KeptFiles)
		for _, g := range groups {
			if len(g.Videos) == 0 {
				continue
			}
			if g.IsJAV {
				return g.WorkKey
			}
			if num != "" {
				return "jav:" + strings.ToUpper(num)
			}
			return g.WorkKey
		}
	}
	if num != "" {
		return "jav:" + strings.ToUpper(num)
	}
	if orig := strings.TrimSpace(h.OriginalName); orig != "" {
		for _, cand := range []string{orig, orig + ".mp4"} {
			groups := jav.GroupFilesByWork([]string{cand})
			for _, g := range groups {
				if len(g.Videos) > 0 && g.WorkKey != "" {
					return g.WorkKey
				}
			}
		}
		return "stem:" + strings.ToLower(orig)
	}
	if title := strings.TrimSpace(h.JavTitle); title != "" {
		return "stem:" + strings.ToLower(title)
	}
	return ""
}

func findOwningRootIDTx(ctx context.Context, tx *sql.Tx, normDir, scope string) int64 {
	if normDir == "" {
		return 0
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, root_path FROM library_roots WHERE storage_scope = ?`, scope)
	if err != nil {
		return 0
	}
	defer rows.Close()

	lowerDir := strings.ToLower(normDir)
	caseSensitive := localCaseSensitive(scope)
	if caseSensitive {
		lowerDir = normDir
	}
	var bestID int64
	bestLen := -1
	for rows.Next() {
		var (
			id       int64
			rootPath string
		)
		if rows.Scan(&id, &rootPath) != nil {
			continue
		}
		normRoot := normalizeMigrationPath(rootPath)
		if normRoot == "" {
			continue
		}
		lowerRoot := strings.ToLower(normRoot)
		if caseSensitive {
			lowerRoot = normRoot
		}
		matched := lowerDir == lowerRoot ||
			(lowerRoot == "/" && strings.HasPrefix(lowerDir, "/")) ||
			strings.HasPrefix(lowerDir, strings.TrimRight(lowerRoot, "/")+"/")
		if matched && len(lowerRoot) > bestLen {
			bestLen = len(lowerRoot)
			bestID = id
		}
	}
	return bestID
}

type migrationCandidate struct {
	id             int64
	historyID      int64
	rootID         int64
	itemKey        string
	number         string
	originalNumber string
	title          string
}

func findExistingMediaItemForHistoryTx(
	ctx context.Context,
	tx *sql.Tx,
	h HistoryItem,
	normDir string,
	workKey string,
	canonicalKey string,
) (migrationCandidate, bool, error) {
	if h.ID > 0 {
		var c migrationCandidate
		err := tx.QueryRowContext(
			ctx,
			`SELECT id, history_id, root_id, item_key, number, original_number, title FROM media_items WHERE history_id = ?`,
			h.ID,
		).Scan(&c.id, &c.historyID, &c.rootID, &c.itemKey, &c.number, &c.originalNumber, &c.title)
		if err == nil {
			return c, true, nil
		}
		if err != sql.ErrNoRows {
			return c, false, fmt.Errorf("check migrated history_id %d: %w", h.ID, err)
		}
	}

	if canonicalKey != "" {
		var c migrationCandidate
		err := tx.QueryRowContext(
			ctx,
			`SELECT id, history_id, root_id, item_key, number, original_number, title FROM media_items WHERE item_key = ? AND storage_scope = ?`,
			canonicalKey, h.StorageScope,
		).Scan(&c.id, &c.historyID, &c.rootID, &c.itemKey, &c.number, &c.originalNumber, &c.title)
		if err == nil {
			return c, true, nil
		}
		if err != sql.ErrNoRows {
			return c, false, fmt.Errorf("check migrated item_key %q: %w", canonicalKey, err)
		}
	}

	if normDir == "" {
		return migrationCandidate{}, false, nil
	}

	lowerDir := strings.ToLower(normDir)
	trimmedDir := strings.TrimRight(lowerDir, "/")
	if trimmedDir == "" {
		trimmedDir = "/"
	}
	rows, err := tx.QueryContext(
		ctx,
		`SELECT id, history_id, root_id, item_key, number, original_number, title, target_dir
		FROM media_items
		WHERE storage_scope = ? AND (
			(LOWER(REPLACE(TRIM(target_dir), '\', '/')) = '/' AND ? = '/') OR
			(LOWER(RTRIM(REPLACE(TRIM(target_dir), '\', '/'), '/')) = ?)
		)
		ORDER BY id ASC`,
		h.StorageScope, lowerDir, trimmedDir,
	)
	if err != nil {
		return migrationCandidate{}, false, fmt.Errorf("query media_items in target_dir %q: %w", normDir, err)
	}
	var cands []migrationCandidate
	for rows.Next() {
		var c migrationCandidate
		var directory string
		if scanErr := rows.Scan(&c.id, &c.historyID, &c.rootID, &c.itemKey, &c.number, &c.originalNumber, &c.title, &directory); scanErr != nil {
			rows.Close()
			return migrationCandidate{}, false, scanErr
		}
		if localCaseSensitive(h.StorageScope) && normalizeMigrationPath(directory) != normDir {
			continue
		}
		cands = append(cands, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return migrationCandidate{}, false, err
	}
	rows.Close()

	lowerWork := strings.ToLower(strings.TrimSpace(workKey))
	wkNum := strings.TrimSpace(h.JavNumber)
	if wkNum == "" && strings.HasPrefix(lowerWork, "jav:") {
		wkNum = strings.TrimSpace(workKey[4:])
	}

	for _, c := range cands {
		if lowerWork != "" && (strings.HasSuffix(strings.ToLower(c.itemKey), "::"+lowerWork) || strings.HasSuffix(strings.ToLower(c.itemKey), ":"+lowerWork)) {
			return c, true, nil
		}
		if wkNum != "" && (strings.EqualFold(strings.TrimSpace(c.number), wkNum) || strings.EqualFold(strings.TrimSpace(c.originalNumber), wkNum)) {
			return c, true, nil
		}
	}

	for _, c := range cands {
		if !isLegacyDirItemKey(c.itemKey) {
			continue
		}
		fRows, ferr := tx.QueryContext(ctx, `SELECT file_name FROM media_files WHERE media_item_id = ? AND kind IN ('video', 'strm', 'file')`, c.id)
		if ferr == nil {
			var fnames []string
			for fRows.Next() {
				var fn string
				if fRows.Scan(&fn) == nil && strings.TrimSpace(fn) != "" {
					fnames = append(fnames, fn)
				}
			}
			fRows.Close()
			if len(fnames) > 0 {
				for _, g := range jav.GroupFilesByWork(fnames) {
					if len(g.Videos) > 0 && strings.EqualFold(g.WorkKey, workKey) {
						return c, true, nil
					}
				}
				continue
			}
		}
		if wkNum == "" && strings.TrimSpace(c.number) == "" {
			if derived := WorkKeyFromMediaItem(&MediaItem{Number: c.number, OriginalNumber: c.originalNumber, Title: c.title}); derived != "" && strings.EqualFold(derived, workKey) {
				return c, true, nil
			}
		}
	}
	return migrationCandidate{}, false, nil
}

func syncHistoryItemToV2Tx(ctx context.Context, tx *sql.Tx, h HistoryItem, now int64, overwriteExisting bool) error {
	catID := strings.ToLower(strings.TrimSpace(h.MediaType))
	if catID == "" {
		catID = "other"
	}
	normDir := normalizeMigrationPath(h.TargetDir)
	workKey := historyWorkKey(h)

	var canonicalKey string
	if normDir != "" {
		canonicalKey = CanonicalMediaItemKeyForScope(h.StorageScope, normDir, workKey)
	} else if h.ID > 0 {
		canonicalKey = fmt.Sprintf("hist:%d", h.ID)
	} else {
		return nil
	}

	matchedRootID := findOwningRootIDTx(ctx, tx, normDir, h.StorageScope)
	existing, found, err := findExistingMediaItemForHistoryTx(ctx, tx, h, normDir, workKey, canonicalKey)
	if err != nil {
		return err
	}

	title := strings.TrimSpace(h.JavTitle)
	if title == "" {
		title = strings.TrimSpace(h.OriginalName)
	}
	hasSub := hasChineseSubMarker(h.JavSuffix, h.KeptFiles)
	isUncen := strings.Contains(strings.ToUpper(h.JavSuffix), "U")
	actorsJSON, _ := marshalStringSlice(h.JavActors)
	userTagsJSON, _ := marshalStringSlice(h.UserTags)
	ingestedAt := h.Ts
	if ingestedAt == 0 {
		ingestedAt = now
	}

	var mediaItemID int64
	if found {
		mediaItemID = existing.id
		if canonicalKey != "" && existing.itemKey != canonicalKey && isLegacyDirItemKey(existing.itemKey) {
			var conflictID int64
			if cerr := tx.QueryRowContext(ctx, `SELECT id FROM media_items WHERE item_key = ?`, canonicalKey).Scan(&conflictID); cerr == sql.ErrNoRows {
				if _, uerr := tx.ExecContext(ctx, `UPDATE media_items SET item_key = ?, updated_at = ? WHERE id = ?`, canonicalKey, now, mediaItemID); uerr != nil {
					return fmt.Errorf("adopt canonical key %q on media_item %d: %w", canonicalKey, mediaItemID, uerr)
				}
			}
		}
		if overwriteExisting {
			targetRootID := matchedRootID
			if targetRootID == 0 {
				targetRootID = existing.rootID
			}
			if _, err := tx.ExecContext(
				ctx,
				`UPDATE media_items SET
					history_id = CASE WHEN ? > 0 THEN ? ELSE history_id END,
					root_id = CASE WHEN ? > 0 THEN ? ELSE root_id END,
					category_id = CASE WHEN ? != '' THEN ? ELSE category_id END,
					number = CASE WHEN ? != '' THEN ? ELSE number END,
					original_number = CASE WHEN original_number = '' AND ? != '' THEN ? ELSE original_number END,
					title = CASE WHEN ? != '' THEN ? ELSE title END,
					original_title = CASE WHEN original_title = '' AND ? != '' THEN ? ELSE original_title END,
					translated_title = CASE WHEN ? != '' THEN ? ELSE translated_title END,
					provider = CASE WHEN ? != '' THEN ? ELSE provider END,
					provider_id = CASE WHEN ? != '' THEN ? ELSE provider_id END,
					actors_json = CASE WHEN ? != '[]' THEN ? ELSE actors_json END,
					user_rating = CASE WHEN ? > 0 THEN ? ELSE user_rating END,
					user_tags_json = CASE WHEN ? != '[]' THEN ? ELSE user_tags_json END,
					suffix = CASE WHEN ? != '' THEN ? ELSE suffix END,
					quality_tier = CASE WHEN ? != '' THEN ? ELSE quality_tier END,
					has_subtitle = CASE WHEN ? != 0 THEN 1 ELSE has_subtitle END,
					is_uncensored = CASE WHEN ? != 0 THEN 1 ELSE is_uncensored END,
					target_dir = CASE WHEN ? != '' THEN ? ELSE target_dir END,
					target_dir_id = CASE WHEN ? != '' THEN ? ELSE target_dir_id END,
					primary_file_id = CASE WHEN ? != '' THEN ? ELSE primary_file_id END,
					file_size = CASE WHEN ? > 0 THEN ? ELSE file_size END,
					emby_item_id = CASE WHEN ? != '' THEN ? ELSE emby_item_id END,
					emby_status = CASE WHEN ? != '' THEN ? ELSE emby_status END,
					link_status = CASE WHEN ? != '' THEN ? ELSE link_status END,
					ingested_at = CASE WHEN ? > 0 THEN ? ELSE ingested_at END,
					updated_at = ?
				WHERE id = ?`,
				h.ID, h.ID,
				targetRootID, targetRootID,
				catID, catID,
				strings.TrimSpace(h.JavNumber), strings.TrimSpace(h.JavNumber),
				strings.TrimSpace(h.JavNumber), strings.TrimSpace(h.JavNumber),
				title, title,
				title, title,
				title, title,
				strings.TrimSpace(h.JavProvider), strings.TrimSpace(h.JavProvider),
				strings.TrimSpace(h.JavID), strings.TrimSpace(h.JavID),
				actorsJSON, actorsJSON,
				h.UserRating, h.UserRating,
				userTagsJSON, userTagsJSON,
				strings.TrimSpace(h.JavSuffix), strings.TrimSpace(h.JavSuffix),
				strings.TrimSpace(h.QualityTier), strings.TrimSpace(h.QualityTier),
				boolToInt(hasSub),
				boolToInt(isUncen),
				strings.TrimSpace(h.TargetDir), strings.TrimSpace(h.TargetDir),
				strings.TrimSpace(h.TargetDirID), strings.TrimSpace(h.TargetDirID),
				strings.TrimSpace(h.PrimaryFileID), strings.TrimSpace(h.PrimaryFileID),
				h.FileSize, h.FileSize,
				strings.TrimSpace(h.EmbyItemID), strings.TrimSpace(h.EmbyItemID),
				strings.TrimSpace(h.EmbyStatus), strings.TrimSpace(h.EmbyStatus),
				strings.TrimSpace(h.LinkStatus), strings.TrimSpace(h.LinkStatus),
				ingestedAt, ingestedAt,
				now,
				mediaItemID,
			); err != nil {
				return fmt.Errorf("update media_item %d from history %d: %w", mediaItemID, h.ID, err)
			}
		} else {
			if existing.historyID == 0 && h.ID > 0 {
				_, _ = tx.ExecContext(ctx, `UPDATE media_items SET history_id = ?, updated_at = ? WHERE id = ? AND history_id = 0`, h.ID, now, mediaItemID)
			}
			if existing.rootID == 0 && matchedRootID > 0 {
				_, _ = tx.ExecContext(ctx, `UPDATE media_items SET root_id = ?, updated_at = ? WHERE id = ? AND root_id = 0`, matchedRootID, now, mediaItemID)
			}
		}
	} else {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO media_items (
				history_id, root_id, item_key, category_id, number, original_number,
				title, original_title, translated_title, provider, provider_id,
				actors_json, user_rating, user_tags_json, suffix, quality_tier,
				has_subtitle, is_uncensored, target_dir, target_dir_id, primary_file_id,
				file_size, emby_item_id, emby_status, link_status,
				ingested_at, created_at, updated_at, storage_scope
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			h.ID, matchedRootID, canonicalKey, catID, strings.TrimSpace(h.JavNumber), strings.TrimSpace(h.JavNumber),
			title, title, title, strings.TrimSpace(h.JavProvider), strings.TrimSpace(h.JavID),
			actorsJSON, h.UserRating, userTagsJSON, strings.TrimSpace(h.JavSuffix), strings.TrimSpace(h.QualityTier),
			boolToInt(hasSub), boolToInt(isUncen), strings.TrimSpace(h.TargetDir), strings.TrimSpace(h.TargetDirID),
			strings.TrimSpace(h.PrimaryFileID), h.FileSize, strings.TrimSpace(h.EmbyItemID),
			strings.TrimSpace(h.EmbyStatus), strings.TrimSpace(h.LinkStatus),
			ingestedAt, now, now, h.StorageScope,
		)
		if err != nil {
			return fmt.Errorf("insert migrated media_item for history %d: %w", h.ID, err)
		}
		mediaItemID, err = res.LastInsertId()
		if err != nil {
			return fmt.Errorf("media_item last insert id for history %d: %w", h.ID, err)
		}
	}

	// Seed/sync media_files idempotently from kept_files.
	kept := h.KeptFiles
	if len(kept) == 0 && strings.TrimSpace(h.OriginalName) != "" {
		kept = []string{strings.TrimSpace(h.OriginalName)}
	}
	qualityJSON := strings.TrimSpace(h.QualityJSON)
	if qualityJSON == "" || !json.Valid([]byte(qualityJSON)) {
		qualityJSON = "{}"
	}
	if overwriteExisting && strings.EqualFold(h.Action, "replaced") && len(kept) > 0 {
		keptLower := make(map[string]bool, len(kept))
		for _, k := range kept {
			if cn := strings.TrimSpace(k); cn != "" {
				keptLower[strings.ToLower(cn)] = true
			}
		}
		if fRows, ferr := tx.QueryContext(ctx, `SELECT id, file_name FROM media_files WHERE media_item_id = ? AND kind IN ('video', 'strm')`, mediaItemID); ferr == nil {
			var staleIDs []int64
			for fRows.Next() {
				var fid int64
				var fn string
				if fRows.Scan(&fid, &fn) == nil && !keptLower[strings.ToLower(strings.TrimSpace(fn))] {
					staleIDs = append(staleIDs, fid)
				}
			}
			fRows.Close()
			for _, sid := range staleIDs {
				_, _ = tx.ExecContext(ctx, `DELETE FROM media_files WHERE id = ?`, sid)
			}
		}
	}

	for idx, fileName := range kept {
		cleanName := strings.TrimSpace(fileName)
		if cleanName == "" {
			continue
		}
		kind := classifyMigratedFileKind(cleanName)
		if kind == "other" {
			continue
		}
		filePath := cleanName
		if normDir != "" {
			filePath = path.Clean(normDir + "/" + strings.TrimLeft(strings.ReplaceAll(cleanName, `\`, "/"), "/"))
		}
		var fileKey string
		switch kind {
		case "video", "strm":
			fileKey = fmt.Sprintf("item:%d:video:%s", mediaItemID, strings.ToLower(cleanName))
		case "subtitle":
			fileKey = fmt.Sprintf("item:%d:sub:%s", mediaItemID, strings.ToLower(cleanName))
		case "nfo":
			fileKey = fmt.Sprintf("item:%d:nfo:%s", mediaItemID, strings.ToLower(cleanName))
		default:
			fileKey = fmt.Sprintf("item:%d:file:%s", mediaItemID, strings.ToLower(cleanName))
		}
		storageID := ""
		var fSize int64
		fp := ""
		if idx == 0 && (kind == "video" || kind == "strm") {
			storageID = strings.TrimSpace(h.PrimaryFileID)
			fSize = h.FileSize
			if candFP := strings.TrimSpace(h.Fingerprint); isContentFingerprint(candFP) {
				fp = candFP
			}
		}
		// Adopt legacy "item:<id>:file:<name>" key if present.
		var legacyFileID int64
		var legacyFileKey string
		if ferr := tx.QueryRowContext(
			ctx,
			`SELECT id, file_key FROM media_files WHERE media_item_id = ? AND LOWER(file_name) = LOWER(?) LIMIT 1`,
			mediaItemID, cleanName,
		).Scan(&legacyFileID, &legacyFileKey); ferr == nil && legacyFileID > 0 && legacyFileKey != fileKey {
			var conflictID int64
			if cerr := tx.QueryRowContext(ctx, `SELECT id FROM media_files WHERE file_key = ?`, fileKey).Scan(&conflictID); cerr == sql.ErrNoRows {
				_, _ = tx.ExecContext(ctx, `UPDATE media_files SET file_key = ? WHERE id = ?`, fileKey, legacyFileID)
			}
		}

		if overwriteExisting {
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO media_files (
					media_item_id, version_id, file_key, kind, file_name, file_path,
					storage_file_id, size, part, lang, fingerprint, quality_json, created_at, updated_at
				) VALUES (?, 0, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?, ?)
				ON CONFLICT(file_key) DO UPDATE SET
					kind = excluded.kind,
					file_name = excluded.file_name,
					file_path = excluded.file_path,
					storage_file_id = CASE WHEN excluded.storage_file_id != '' THEN excluded.storage_file_id ELSE media_files.storage_file_id END,
					size = CASE WHEN excluded.size > 0 THEN excluded.size ELSE media_files.size END,
					part = excluded.part,
					fingerprint = CASE WHEN excluded.fingerprint != '' THEN excluded.fingerprint ELSE media_files.fingerprint END,
					quality_json = CASE WHEN excluded.quality_json != '{}' THEN excluded.quality_json ELSE media_files.quality_json END,
					updated_at = excluded.updated_at`,
				mediaItemID, fileKey, kind, cleanName, filePath,
				storageID, fSize, idx+1, fp, qualityJSON, now, now,
			); err != nil {
				return fmt.Errorf("upsert media_file (%d, %q): %w", mediaItemID, cleanName, err)
			}
		} else {
			if _, err := tx.ExecContext(
				ctx,
				`INSERT OR IGNORE INTO media_files (
					media_item_id, version_id, file_key, kind, file_name, file_path,
					storage_file_id, size, part, lang, fingerprint, quality_json, created_at, updated_at
				) VALUES (?, 0, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?, ?)`,
				mediaItemID, fileKey, kind, cleanName, filePath,
				storageID, fSize, idx+1, fp, qualityJSON, now, now,
			); err != nil {
				return fmt.Errorf("insert migrated media_file (%d, %q): %w", mediaItemID, cleanName, err)
			}
		}
	}

	// Seed poster asset if v1 captured or stored a cover.
	if strings.TrimSpace(h.CoverFile) != "" || strings.TrimSpace(h.JavCoverURL) != "" {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT OR IGNORE INTO media_assets (
				media_item_id, kind, asset_key, source_url, cache_file, status, provider, updated_at
			) VALUES (?, 'poster', 'poster', ?, ?, 'present', ?, ?)`,
			mediaItemID, strings.TrimSpace(h.JavCoverURL), strings.TrimSpace(h.CoverFile),
			strings.TrimSpace(h.JavProvider), now,
		); err != nil {
			return fmt.Errorf("insert migrated poster asset (%d): %w", mediaItemID, err)
		}
	}

	// Seed actors & media_actors idempotently (matching primary name or normalized aliases).
	resolvedActors := make([]string, 0, len(h.JavActors))
	seenActorID := make(map[int64]struct{}, len(h.JavActors))
	for _, rawActor := range h.JavActors {
		actorID, canonicalName, aerr := resolveOrCreateActorTx(ctx, tx, rawActor, now)
		if aerr != nil {
			return fmt.Errorf("resolve migrated actor %q: %w", rawActor, aerr)
		}
		if actorID <= 0 {
			continue
		}
		if _, dup := seenActorID[actorID]; dup {
			continue
		}
		seenActorID[actorID] = struct{}{}
		if _, err := tx.ExecContext(
			ctx,
			`INSERT OR IGNORE INTO media_actors (media_item_id, actor_id, role_name, sort_order)
			 VALUES (?, ?, '', ?)`,
			mediaItemID, actorID, len(resolvedActors),
		); err != nil {
			return fmt.Errorf("link migrated media_actor (%d, %d): %w", mediaItemID, actorID, err)
		}
		if canonicalName != "" {
			resolvedActors = append(resolvedActors, canonicalName)
		}
	}
	if len(resolvedActors) > 0 {
		resolvedJSON, _ := marshalStringSlice(resolvedActors)
		if resolvedJSON != actorsJSON {
			if _, err := tx.ExecContext(
				ctx,
				`UPDATE media_items SET actors_json = ?, updated_at = ? WHERE id = ? AND (actors_json = ? OR actors_json = '[]')`,
				resolvedJSON, now, mediaItemID, actorsJSON,
			); err != nil {
				return fmt.Errorf("sync resolved actors_json (%d): %w", mediaItemID, err)
			}
		}
	}
	return nil
}

func normalizeMigrationPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, `\`, "/")
	cleaned := path.Clean(s)
	if cleaned == "." {
		return ""
	}
	return cleaned
}

func classifyMigratedFileKind(name string) string {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
	switch ext {
	case ".srt", ".ass", ".ssa", ".vtt", ".sub", ".idx":
		return "subtitle"
	case ".nfo":
		return "nfo"
	case ".strm":
		return "strm"
	case ".jpg", ".jpeg", ".png", ".webp", ".bmp", ".gif":
		return "other"
	default:
		return "video"
	}
}

func isContentFingerprint(fp string) bool {
	fp = strings.TrimSpace(fp)
	if !strings.HasPrefix(fp, "sha256:") || len(fp) != len("sha256:")+64 {
		return false
	}
	for _, ch := range fp[len("sha256:"):] {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return false
		}
	}
	return true
}

func hasChineseSubMarker(suffix string, kept []string) bool {
	if strings.Contains(strings.ToUpper(suffix), "C") {
		return true
	}
	for _, f := range kept {
		if classifyMigratedFileKind(f) == "subtitle" {
			return true
		}
	}
	return false
}
