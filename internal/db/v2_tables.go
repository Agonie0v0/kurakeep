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
)

const v2SchemaSQL = `
CREATE TABLE IF NOT EXISTS library_roots (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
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
	size INTEGER NOT NULL DEFAULT 0,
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
CREATE UNIQUE INDEX IF NOT EXISTS idx_organize_plans_run_source ON organize_plans(run_id, source_key) WHERE source_key != '';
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
`

// initV2Tables creates all 12 KuraKeep 2.0 tables and their indexes.
// Caller must own initialization (Open or connMu.Lock in ReplaceFromFile).
func (d *DB) initV2Tables(ctx context.Context) error {
	if _, err := d.sqlDB.ExecContext(ctx, v2SchemaSQL); err != nil {
		return fmt.Errorf("init v2 tables: %w", err)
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

	rows, err := tx.QueryContext(
		ctx,
		`SELECT`+historySelectCols+`
		FROM history
		WHERE dry_run = 0 AND action = 'ingested'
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

	if len(pending) == 0 {
		return tx.Commit()
	}

	now := time.Now().Unix()
	for _, h := range pending {
		var existingID int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM media_items WHERE history_id = ?`, h.ID).Scan(&existingID)
		if err != nil && err != sql.ErrNoRows {
			return fmt.Errorf("check migrated history_id %d: %w", h.ID, err)
		}
		if existingID > 0 {
			continue
		}

		catID := strings.ToLower(strings.TrimSpace(h.MediaType))
		if catID == "" {
			catID = "other"
		}
		normDir := normalizeMigrationPath(h.TargetDir)
		var itemKey string
		if normDir != "" {
			itemKey = fmt.Sprintf("dir:%s:%s", catID, strings.ToLower(normDir))
		} else {
			itemKey = fmt.Sprintf("hist:%d", h.ID)
		}

		// Also check if another history row already populated the same normalized target_dir key.
		err = tx.QueryRowContext(ctx, `SELECT id FROM media_items WHERE item_key = ?`, itemKey).Scan(&existingID)
		if err != nil && err != sql.ErrNoRows {
			return fmt.Errorf("check migrated item_key %q: %w", itemKey, err)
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
		if existingID > 0 {
			mediaItemID = existingID
		} else {
			res, err := tx.ExecContext(
				ctx,
				`INSERT INTO media_items (
					history_id, root_id, item_key, category_id, number, original_number,
					title, original_title, translated_title, provider, provider_id,
					actors_json, user_rating, user_tags_json, suffix, quality_tier,
					has_subtitle, is_uncensored, target_dir, target_dir_id, primary_file_id,
					file_size, emby_item_id, emby_status, link_status,
					ingested_at, created_at, updated_at
				) VALUES (?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				h.ID, itemKey, catID, strings.TrimSpace(h.JavNumber), strings.TrimSpace(h.JavNumber),
				title, title, title, strings.TrimSpace(h.JavProvider), strings.TrimSpace(h.JavID),
				actorsJSON, h.UserRating, userTagsJSON, strings.TrimSpace(h.JavSuffix), strings.TrimSpace(h.QualityTier),
				boolToInt(hasSub), boolToInt(isUncen), strings.TrimSpace(h.TargetDir), strings.TrimSpace(h.TargetDirID),
				strings.TrimSpace(h.PrimaryFileID), h.FileSize, strings.TrimSpace(h.EmbyItemID),
				strings.TrimSpace(h.EmbyStatus), strings.TrimSpace(h.LinkStatus),
				ingestedAt, now, now,
			)
			if err != nil {
				return fmt.Errorf("insert migrated media_item for history %d: %w", h.ID, err)
			}
			mediaItemID, err = res.LastInsertId()
			if err != nil {
				return fmt.Errorf("media_item last insert id for history %d: %w", h.ID, err)
			}
		}

		// Seed media_files idempotently from kept_files.
		kept := h.KeptFiles
		if len(kept) == 0 && strings.TrimSpace(h.OriginalName) != "" {
			kept = []string{strings.TrimSpace(h.OriginalName)}
		}
		qualityJSON := strings.TrimSpace(h.QualityJSON)
		if qualityJSON == "" || !json.Valid([]byte(qualityJSON)) {
			qualityJSON = "{}"
		}
		for idx, fileName := range kept {
			cleanName := strings.TrimSpace(fileName)
			if cleanName == "" {
				continue
			}
			filePath := cleanName
			if normDir != "" {
				filePath = path.Clean(normDir + "/" + strings.TrimLeft(strings.ReplaceAll(cleanName, `\`, "/"), "/"))
			}
			fileKey := fmt.Sprintf("item:%d:file:%s", mediaItemID, strings.ToLower(cleanName))
			kind := classifyMigratedFileKind(cleanName)
			storageID := ""
			var fSize int64
			fp := ""
			if idx == 0 && kind == "video" {
				storageID = strings.TrimSpace(h.PrimaryFileID)
				fSize = h.FileSize
				fp = strings.TrimSpace(h.Fingerprint)
			}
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

		// Seed actors & media_actors idempotently.
		for orderIdx, rawActor := range h.JavActors {
			actorName := strings.TrimSpace(rawActor)
			normActor := NormalizeActorName(actorName)
			if normActor == "" {
				continue
			}
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO actors (name, normalized_name, aliases_json, created_at, updated_at)
				 VALUES (?, ?, '[]', ?, ?)
				 ON CONFLICT(normalized_name) DO NOTHING`,
				actorName, normActor, now, now,
			); err != nil {
				return fmt.Errorf("insert migrated actor %q: %w", actorName, err)
			}
			var actorID int64
			if err := tx.QueryRowContext(
				ctx,
				`SELECT id FROM actors WHERE normalized_name = ?`,
				normActor,
			).Scan(&actorID); err != nil {
				return fmt.Errorf("lookup migrated actor %q: %w", actorName, err)
			}
			if _, err := tx.ExecContext(
				ctx,
				`INSERT OR IGNORE INTO media_actors (media_item_id, actor_id, role_name, sort_order)
				 VALUES (?, ?, '', ?)`,
				mediaItemID, actorID, orderIdx,
			); err != nil {
				return fmt.Errorf("link migrated media_actor (%d, %d): %w", mediaItemID, actorID, err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit v1->v2 migration tx: %w", err)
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
	default:
		return "video"
	}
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
