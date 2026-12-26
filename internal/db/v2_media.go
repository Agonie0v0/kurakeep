package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// LibraryRoot describes a watched or indexed storage root (inbox or library).
type LibraryRoot struct {
	ID               int64  `json:"id"`
	Name             string `json:"name"`
	CategoryID       string `json:"category_id"`
	Backend          string `json:"backend"`
	RootKind         string `json:"root_kind"` // library | inbox | mixed
	RootPath         string `json:"root_path"`
	StorageScope     string `json:"storage_scope"`
	OrganizeMode     string `json:"organize_mode"`
	Status           string `json:"status"` // online | offline | error
	OfflineReason    string `json:"offline_reason"`
	WatchEnabled     bool   `json:"watch_enabled"`
	WatchIntervalSec int    `json:"watch_interval_sec"`
	LastScannedAt    int64  `json:"last_scanned_at"`
	ItemCount        int    `json:"item_count"`
	TotalBytes       int64  `json:"total_bytes"`
	CreatedAt        int64  `json:"created_at"`
	UpdatedAt        int64  `json:"updated_at"`
}

// MediaItem represents a canonical indexed media entry in media_items.
type MediaItem struct {
	ID                int64    `json:"id"`
	ScanRevision      int64    `json:"-"`
	Revision          int64    `json:"-"`
	HistoryID         int64    `json:"history_id"`
	RootID            int64    `json:"root_id"`
	ItemKey           string   `json:"item_key"`
	CategoryID        string   `json:"category_id"`
	Number            string   `json:"number"`
	OriginalNumber    string   `json:"original_number"`
	Title             string   `json:"title"`
	OriginalTitle     string   `json:"original_title"`
	TranslatedTitle   string   `json:"translated_title"`
	Summary           string   `json:"summary"`
	OriginalSummary   string   `json:"original_summary"`
	TranslatedSummary string   `json:"translated_summary"`
	Provider          string   `json:"provider"`
	ProviderID        string   `json:"provider_id"`
	Homepage          string   `json:"homepage"`
	ReleaseDate       string   `json:"release_date"`
	Year              int      `json:"year"`
	Runtime           int      `json:"runtime"`
	Director          string   `json:"director"`
	Maker             string   `json:"maker"`
	Label             string   `json:"label"`
	Series            string   `json:"series"`
	Genres            []string `json:"genres"`
	Tags              []string `json:"tags"`
	Actors            []string `json:"actors"`
	UserRating        int      `json:"user_rating"`
	UserTags          []string `json:"user_tags"`
	Suffix            string   `json:"suffix"`
	QualityTier       string   `json:"quality_tier"`
	HasSubtitle       bool     `json:"has_subtitle"`
	IsUncensored      bool     `json:"is_uncensored"`
	IsVR              bool     `json:"is_vr"`
	IsHDR             bool     `json:"is_hdr"`
	TargetDir         string   `json:"target_dir"`
	TargetDirID       string   `json:"target_dir_id"`
	PrimaryFileID     string   `json:"primary_file_id"`
	FileSize          int64    `json:"file_size"`
	NFOXML            string   `json:"nfo_xml,omitempty"`
	NFOUpdatedAt      int64    `json:"nfo_updated_at"`
	LockedFields      []string `json:"locked_fields"`
	FieldTracesJSON   string   `json:"field_traces_json"`
	EmbyItemID        string   `json:"emby_item_id"`
	EmbyStatus        string   `json:"emby_status"`
	LinkStatus        string   `json:"link_status"`
	StorageScope      string   `json:"storage_scope"`
	IngestedAt        int64    `json:"ingested_at"`
	CreatedAt         int64    `json:"created_at"`
	UpdatedAt         int64    `json:"updated_at"`
}

// MediaVersion represents a distinct quality/edition version of a MediaItem.
type MediaVersion struct {
	ID           int64  `json:"id"`
	MediaItemID  int64  `json:"media_item_id"`
	VersionKey   string `json:"version_key"`
	Label        string `json:"label"`
	QualityTier  string `json:"quality_tier"`
	Resolution   string `json:"resolution"`
	Codec        string `json:"codec"`
	HasSubtitle  bool   `json:"has_subtitle"`
	IsUncensored bool   `json:"is_uncensored"`
	IsPrimary    bool   `json:"is_primary"`
	TotalSize    int64  `json:"total_size"`
	TargetDir    string `json:"target_dir"`
	Fingerprint  string `json:"fingerprint"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

// MediaFile represents an individual video/subtitle/NFO file belonging to a MediaItem.
type MediaFile struct {
	ID            int64  `json:"id"`
	MediaItemID   int64  `json:"media_item_id"`
	VersionID     int64  `json:"version_id"`
	FileKey       string `json:"file_key"`
	Kind          string `json:"kind"` // video | subtitle | nfo | strm | other
	FileName      string `json:"file_name"`
	FilePath      string `json:"file_path"`
	StorageFileID string `json:"storage_file_id"`
	PickCode      string `json:"pick_code,omitempty"`
	Size          int64  `json:"size"`
	Mtime         int64  `json:"mtime"`
	Part          int    `json:"part"`
	Lang          string `json:"lang"`
	Fingerprint   string `json:"fingerprint"`
	QualityJSON   string `json:"quality_json"`
	CreatedAt     int64  `json:"created_at"`
	UpdatedAt     int64  `json:"updated_at"`
}

// MediaAsset tracks artwork/NFO/trailer/subtitle asset state for a MediaItem.
type MediaAsset struct {
	ID          int64  `json:"id"`
	MediaItemID int64  `json:"media_item_id"`
	Kind        string `json:"kind"` // poster | thumb | fanart | extrafanart | trailer | nfo | subtitle
	AssetKey    string `json:"asset_key"`
	SourceURL   string `json:"source_url"`
	LocalPath   string `json:"local_path"`
	CloudFileID string `json:"cloud_file_id"`
	CacheFile   string `json:"cache_file"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Size        int64  `json:"size"`
	Mtime       int64  `json:"mtime"`
	Fingerprint string `json:"fingerprint"`
	Status      string `json:"status"` // present | missing | failed
	Provider    string `json:"provider"`
	ErrorMsg    string `json:"error_msg"`
	UpdatedAt   int64  `json:"updated_at"`
}

// MediaFilter filters and paginates media_items queries.
type MediaFilter struct {
	Page              int      `json:"page"`
	PageSize          int      `json:"page_size"`
	RootID            int64    `json:"root_id"`
	CategoryID        string   `json:"category_id"`
	Folder            string   `json:"folder"`
	FolderRecursive   bool     `json:"folder_recursive,omitempty"`
	Query             string   `json:"q"`
	Actor             string   `json:"actor"`
	Tag               string   `json:"tag"`
	Quality           string   `json:"quality"`
	MissingAssetKind  string   `json:"missing_asset_kind"`
	MissingAssetKinds []string `json:"missing_asset_kinds"`
	MinRating         float64  `json:"min_rating"`
	HasSubtitle       *bool    `json:"has_subtitle"`
	Sort              string   `json:"sort,omitempty"`
	ExcludeFolders    bool     `json:"exclude_folders,omitempty"`
}

// MediaFolderSummary summarizes media items grouped by normalized target_dir.
type MediaFolderSummary struct {
	Path       string `json:"path"`
	Name       string `json:"name"`
	CategoryID string `json:"category_id,omitempty"`
	Count      int    `json:"count"`
}

// MediaFolderPreviewItem represents a representative media item used for folder cover collages.
type MediaFolderPreviewItem struct {
	ID         int64  `json:"id"`
	HistoryID  int64  `json:"history_id,omitempty"`
	EmbyItemID string `json:"emby_item_id,omitempty"`
}

// MediaFolderNode represents a directory node in the hierarchical folder browser.
type MediaFolderNode struct {
	Path             string                   `json:"path"`
	Name             string                   `json:"name"`
	CategoryID       string                   `json:"category_id,omitempty"`
	Count            int                      `json:"count"`
	DirectCount      int                      `json:"direct_count"`
	ChildFolderCount int                      `json:"child_folder_count"`
	HasChildren      bool                     `json:"has_children"`
	PreviewItems     []MediaFolderPreviewItem `json:"preview_items,omitempty"`
}

// MediaFolderBreadcrumb represents a navigable ancestor directory segment.
type MediaFolderBreadcrumb struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// MediaFolderTreeResult is the response model for hierarchical folder browsing.
type MediaFolderTreeResult struct {
	Items           []MediaFolderNode       `json:"items"`
	Parent          string                  `json:"parent"`
	Breadcrumbs     []MediaFolderBreadcrumb `json:"breadcrumbs"`
	DirectItemCount int                     `json:"direct_item_count"`
}

// MissingAssetSummary aggregates counts of items missing each asset kind.
type MissingAssetSummary struct {
	TotalItems       int            `json:"total_items"`
	ItemsMissingCore int            `json:"items_missing_core"`
	MissingByKind    map[string]int `json:"missing_by_kind"`
}

const mediaItemSelectCols = `
	m.id, m.history_id, m.root_id, m.item_key, m.category_id, m.number, m.original_number,
	m.title, m.original_title, m.translated_title, m.summary, m.original_summary, m.translated_summary,
	m.provider, m.provider_id, m.homepage, m.release_date, m.year, m.runtime,
	m.director, m.maker, m.label, m.series, m.genres_json, m.tags_json, m.actors_json,
	m.user_rating, m.user_tags_json, m.suffix, m.quality_tier, m.has_subtitle,
	m.is_uncensored, m.is_vr, m.is_hdr, m.target_dir, m.target_dir_id, m.primary_file_id,
	m.file_size, m.nfo_xml, m.nfo_updated_at, m.locked_fields_json, m.field_traces_json,
	m.emby_item_id, m.emby_status, m.link_status, m.storage_scope, m.ingested_at, m.created_at, m.updated_at, m.scan_revision, m.revision`

// --- Library Roots ---

// UpsertLibraryRoot creates or updates a library root keyed by (backend, root_kind, root_path).
func (d *DB) UpsertLibraryRoot(ctx context.Context, r *LibraryRoot) error {
	if r == nil {
		return errors.New("library root is nil")
	}
	r.Backend = strings.ToLower(strings.TrimSpace(r.Backend))
	if r.Backend == "" {
		return errors.New("library root backend is required")
	}
	r.RootKind = strings.ToLower(strings.TrimSpace(r.RootKind))
	if r.RootKind == "" {
		r.RootKind = "library"
	}
	r.RootPath = normalizeMigrationPath(r.RootPath)
	if r.RootPath == "" {
		return errors.New("library root path is required")
	}
	r.CategoryID = strings.ToLower(strings.TrimSpace(r.CategoryID))
	r.StorageScope = NormalizeStorageScope(r.StorageScope)
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" {
		r.Name = r.RootPath
	}
	r.OrganizeMode = strings.ToLower(strings.TrimSpace(r.OrganizeMode))
	if r.OrganizeMode == "" {
		r.OrganizeMode = "move"
	}
	r.Status = strings.ToLower(strings.TrimSpace(r.Status))
	if r.Status == "" {
		r.Status = "online"
	}
	if r.WatchIntervalSec < 0 {
		r.WatchIntervalSec = 0
	}
	now := time.Now().Unix()

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	if r.ID > 0 {
		tx, err := sqlDB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var backend, kind, rootPath, boundScope string
		if err := tx.QueryRowContext(ctx, `SELECT backend, root_kind, root_path, storage_scope FROM library_roots WHERE id = ?`, r.ID).Scan(&backend, &kind, &rootPath, &boundScope); err != nil {
			return err
		}
		if backend != r.Backend || kind != r.RootKind || rootPath != r.RootPath {
			if _, err := tx.ExecContext(ctx, `UPDATE media_items SET root_id = 0, updated_at = ? WHERE root_id = ?`, now, r.ID); err != nil {
				return fmt.Errorf("detach old library root: %w", err)
			}
			r.LastScannedAt, r.ItemCount, r.TotalBytes = 0, 0, 0
			r.Status, r.OfflineReason = "online", ""
		} else {
			r.StorageScope = boundScope
		}
		err = tx.QueryRowContext(
			ctx,
			`UPDATE library_roots SET
				name = ?,
				category_id = ?,
				backend = ?,
				root_kind = ?,
				root_path = ?,
				storage_scope = ?,
				organize_mode = ?,
				status = ?,
				offline_reason = ?,
				watch_enabled = ?,
				watch_interval_sec = ?,
				last_scanned_at = ?,
				item_count = ?,
				total_bytes = ?,
				updated_at = ?
			WHERE id = ?
			RETURNING id, created_at, updated_at`,
			r.Name, r.CategoryID, r.Backend, r.RootKind, r.RootPath, r.StorageScope, r.OrganizeMode, r.Status,
			strings.TrimSpace(r.OfflineReason), boolToInt(r.WatchEnabled), r.WatchIntervalSec,
			r.LastScannedAt, r.ItemCount, r.TotalBytes, now, r.ID,
		).Scan(&r.ID, &r.CreatedAt, &r.UpdatedAt)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return sql.ErrNoRows
			}
			return fmt.Errorf("update library root %d (%q): %w", r.ID, r.RootPath, err)
		}
		return tx.Commit()
	}

	err = sqlDB.QueryRowContext(
		ctx,
		`INSERT INTO library_roots (
			name, category_id, backend, root_kind, root_path, storage_scope, organize_mode, status, offline_reason,
			watch_enabled, watch_interval_sec, last_scanned_at, item_count, total_bytes, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(backend, root_kind, root_path) DO UPDATE SET
			name = excluded.name,
			category_id = excluded.category_id,
			organize_mode = excluded.organize_mode,
			status = excluded.status,
			offline_reason = excluded.offline_reason,
			watch_enabled = excluded.watch_enabled,
			watch_interval_sec = excluded.watch_interval_sec,
			updated_at = excluded.updated_at
		RETURNING id, created_at, updated_at, storage_scope`,
		r.Name, r.CategoryID, r.Backend, r.RootKind, r.RootPath, r.StorageScope, r.OrganizeMode, r.Status,
		strings.TrimSpace(r.OfflineReason), boolToInt(r.WatchEnabled), r.WatchIntervalSec,
		r.LastScannedAt, r.ItemCount, r.TotalBytes, now, now,
	).Scan(&r.ID, &r.CreatedAt, &r.UpdatedAt, &r.StorageScope)
	if err != nil {
		return fmt.Errorf("upsert library root %q: %w", r.RootPath, err)
	}
	return nil
}

// GetLibraryRoot fetches a single library root by ID.
func (d *DB) GetLibraryRoot(ctx context.Context, id int64) (*LibraryRoot, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	row := sqlDB.QueryRowContext(
		ctx,
		`SELECT id, name, category_id, backend, root_kind, root_path, storage_scope, organize_mode, status, offline_reason,
			watch_enabled, watch_interval_sec, last_scanned_at, item_count, total_bytes, created_at, updated_at
		FROM library_roots WHERE id = ?`,
		id,
	)
	r, err := scanLibraryRootRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get library root %d: %w", id, err)
	}
	return &r, nil
}

// ListLibraryRoots lists library roots optionally filtered by categoryID and backend.
func (d *DB) ListLibraryRoots(ctx context.Context, categoryID, backend string) ([]LibraryRoot, error) {
	clauses := make([]string, 0, 2)
	args := make([]any, 0, 2)
	if c := strings.ToLower(strings.TrimSpace(categoryID)); c != "" {
		clauses = append(clauses, `category_id = ?`)
		args = append(args, c)
	}
	if b := strings.ToLower(strings.TrimSpace(backend)); b != "" {
		clauses = append(clauses, `backend = ?`)
		args = append(args, b)
	}
	query := `SELECT id, name, category_id, backend, root_kind, root_path, storage_scope, organize_mode, status, offline_reason,
		watch_enabled, watch_interval_sec, last_scanned_at, item_count, total_bytes, created_at, updated_at
	FROM library_roots`
	if len(clauses) > 0 {
		query += ` WHERE ` + strings.Join(clauses, ` AND `)
	}
	query += ` ORDER BY id ASC`

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list library roots: %w", err)
	}
	defer rows.Close()

	out := make([]LibraryRoot, 0)
	for rows.Next() {
		r, err := scanLibraryRootRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan library root: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate library roots: %w", err)
	}
	return out, nil
}

// UpdateLibraryRootStatus updates the online/offline status and offline_reason of a library root.
func (d *DB) UpdateLibraryRootStatus(ctx context.Context, id int64, status, offlineReason string) error {
	status = strings.ToLower(strings.TrimSpace(status))
	if status == "" {
		status = "online"
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE library_roots SET status = ?, offline_reason = ?, updated_at = ? WHERE id = ?`,
		status, strings.TrimSpace(offlineReason), time.Now().Unix(), id,
	)
	if err != nil {
		return fmt.Errorf("update library root status %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// TouchLibraryRootScanned updates last_scanned_at, item_count, and total_bytes for a root.
func (d *DB) TouchLibraryRootScanned(ctx context.Context, id int64, scannedAt int64, itemCount int, totalBytes int64) error {
	if scannedAt <= 0 {
		scannedAt = time.Now().Unix()
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE library_roots SET last_scanned_at = ?, item_count = ?, total_bytes = ?, updated_at = ? WHERE id = ?`,
		scannedAt, itemCount, totalBytes, time.Now().Unix(), id,
	)
	if err != nil {
		return fmt.Errorf("touch library root scanned %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// RefreshLibraryRootStats recomputes item_count and total_bytes for rootID from media_items.
func (d *DB) RefreshLibraryRootStats(ctx context.Context, rootID int64) error {
	if rootID <= 0 {
		return nil
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	return refreshLibraryRootStats(ctx, sqlDB, rootID, time.Now().Unix())
}

func refreshLibraryRootStats(ctx context.Context, w mediaWriter, rootID, now int64) error {
	if rootID <= 0 {
		return nil
	}
	if _, err := w.ExecContext(
		ctx,
		`UPDATE library_roots
		 SET (item_count, total_bytes) = (
			SELECT COUNT(*), COALESCE(SUM(file_size), 0) FROM media_items WHERE root_id = ?
		 ),
		     updated_at = ?
		 WHERE id = ?`,
		rootID, now, rootID,
	); err != nil {
		return fmt.Errorf("refresh library root stats %d: %w", rootID, err)
	}
	return nil
}

// DeleteLibraryRoot removes a root; when deleteItems is false, associated media_items are detached (root_id = 0) instead of deleted.
func (d *DB) DeleteLibraryRoot(ctx context.Context, id int64, deleteItems bool) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if deleteItems {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO deleted_history_index (history_id, deleted_at)
			 SELECT history_id, ? FROM media_items WHERE root_id = ? AND history_id > 0
			 ON CONFLICT(history_id) DO UPDATE SET deleted_at = excluded.deleted_at`,
			time.Now().Unix(), id,
		); err != nil {
			return fmt.Errorf("record deleted root history ids %d: %w", id, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM media_items WHERE root_id = ?`, id); err != nil {
			return fmt.Errorf("delete root media items %d: %w", id, err)
		}
	} else {
		if _, err := tx.ExecContext(ctx, `UPDATE media_items SET root_id = 0, updated_at = ? WHERE root_id = ?`, time.Now().Unix(), id); err != nil {
			return fmt.Errorf("detach root media items %d: %w", id, err)
		}
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM library_roots WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete library root %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

func scanLibraryRootRow(s rowScanner) (LibraryRoot, error) {
	var (
		r     LibraryRoot
		watch int
	)
	err := s.Scan(
		&r.ID, &r.Name, &r.CategoryID, &r.Backend, &r.RootKind, &r.RootPath, &r.StorageScope,
		&r.OrganizeMode, &r.Status, &r.OfflineReason, &watch, &r.WatchIntervalSec,
		&r.LastScannedAt, &r.ItemCount, &r.TotalBytes, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return r, err
	}
	r.WatchEnabled = watch != 0
	return r, nil
}

// --- Media Items, Versions, Files, Assets ---

// CanonicalMediaItemKey builds the unified canonical media_items.item_key from
// targetDir and workKey ("work:<normDir>::<lowerWorkKey>"), independent of 1-work vs N-work counts.
func CanonicalMediaItemKey(targetDir, workKey string) string {
	return mediaItemKey(strings.ToLower(normalizeMigrationPath(targetDir)), workKey)
}

func mediaItemKey(normDir, workKey string) string {
	normWork := strings.ToLower(strings.TrimSpace(workKey))
	if normDir == "" && normWork == "" {
		return ""
	}
	if normDir == "" {
		return "work:::" + normWork
	}
	if normWork == "" {
		return "work:" + normDir
	}
	return "work:" + normDir + "::" + normWork
}

// NormalizeStorageScope normalizes a storage instance scope identifier for comparison and key scoping.
func NormalizeStorageScope(scope string) string {
	s := strings.TrimSpace(scope)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, `\`, "/")
	if strings.HasPrefix(strings.ToLower(s), "cd2:") {
		target, _ := storage.NormalizeCd2Address(s[len("cd2:"):])
		if target == "" {
			return ""
		}
		return "cd2:" + strings.ToLower(target)
	}
	if runtime.GOOS != "windows" && strings.HasPrefix(strings.ToLower(s), "local:") {
		return "local:" + s[len("local:"):]
	}
	return strings.ToLower(s)
}

// CanonicalMediaItemKeyForScope builds a storage-scoped canonical media_items.item_key.
// When scope is empty, it returns the unscoped CanonicalMediaItemKey for backwards compatibility.
func CanonicalMediaItemKeyForScope(scope, targetDir, workKey string) string {
	normScope := NormalizeStorageScope(scope)
	base := CanonicalMediaItemKey(targetDir, workKey)
	if localCaseSensitive(normScope) {
		base = mediaItemKey(normalizeMigrationPath(targetDir), workKey)
	}
	if base == "" {
		return ""
	}
	if normScope == "" {
		return base
	}
	return "scope:" + normScope + "::" + base
}

func localCaseSensitive(scope string) bool {
	return runtime.GOOS != "windows" && strings.HasPrefix(scope, "local:")
}

// WorkKeyFromMediaItem derives a canonical workKey (jav:<NUMBER> or stem:<stem>) from a MediaItem.
func WorkKeyFromMediaItem(it *MediaItem) string {
	if it == nil {
		return ""
	}
	if num := strings.TrimSpace(it.Number); num != "" {
		return "jav:" + strings.ToUpper(num)
	}
	if orig := strings.TrimSpace(it.OriginalNumber); orig != "" {
		return "jav:" + strings.ToUpper(orig)
	}
	if title := strings.TrimSpace(it.Title); title != "" {
		groups := jav.GroupFilesByWork([]string{title + ".mp4"})
		for _, g := range groups {
			if len(g.Videos) > 0 && g.WorkKey != "" {
				return g.WorkKey
			}
		}
		return "stem:" + strings.ToLower(title)
	}
	return ""
}

func isLegacyDirItemKey(k string) bool {
	lk := strings.ToLower(strings.TrimSpace(k))
	if strings.HasPrefix(lk, "dir:") {
		return true
	}
	if strings.HasPrefix(lk, "root:") && strings.Contains(lk, ":dir:") {
		return !strings.Contains(lk, ":jav:") && !strings.Contains(lk, ":stem:")
	}
	return false
}

// UpsertMediaItem inserts or updates a MediaItem keyed by ItemKey.
func (d *DB) UpsertMediaItem(ctx context.Context, item *MediaItem) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()
	return upsertMediaItem(ctx, sqlDB, item)
}

func upsertMediaItem(ctx context.Context, sqlDB mediaWriter, item *MediaItem) error {
	if item == nil {
		return errors.New("media item is nil")
	}
	item.CategoryID = strings.ToLower(strings.TrimSpace(item.CategoryID))
	item.StorageScope = NormalizeStorageScope(item.StorageScope)
	item.ItemKey = strings.TrimSpace(item.ItemKey)
	if item.ItemKey == "" {
		if normDir := normalizeMigrationPath(item.TargetDir); normDir != "" {
			item.ItemKey = CanonicalMediaItemKeyForScope(item.StorageScope, normDir, WorkKeyFromMediaItem(item))
		} else if item.Number != "" {
			if normScope := NormalizeStorageScope(item.StorageScope); normScope != "" {
				item.ItemKey = fmt.Sprintf("scope:%s::num:%s:%s", normScope, item.CategoryID, strings.ToUpper(strings.TrimSpace(item.Number)))
			} else {
				item.ItemKey = fmt.Sprintf("num:%s:%s", item.CategoryID, strings.ToUpper(strings.TrimSpace(item.Number)))
			}
		} else {
			return errors.New("media item_key is required")
		}
	}
	now := time.Now().Unix()
	if item.IngestedAt == 0 {
		item.IngestedAt = now
	}
	genresJSON, _ := marshalStringSlice(normalizeUserTags(item.Genres))
	tagsJSON, _ := marshalStringSlice(normalizeUserTags(item.Tags))
	actorsJSON, _ := marshalStringSlice(normalizeUserTags(item.Actors))
	userTagsJSON, _ := marshalStringSlice(normalizeUserTags(item.UserTags))
	lockedJSON, _ := marshalStringSlice(normalizeUserTags(item.LockedFields))
	tracesJSON := strings.TrimSpace(item.FieldTracesJSON)
	if tracesJSON == "" || !json.Valid([]byte(tracesJSON)) {
		tracesJSON = "{}"
	}
	nfoUpdated := item.NFOUpdatedAt
	if strings.TrimSpace(item.NFOXML) != "" && nfoUpdated == 0 {
		nfoUpdated = now
	}

	err := sqlDB.QueryRowContext(
		ctx,
		`INSERT INTO media_items (
			history_id, root_id, item_key, category_id, number, original_number,
			title, original_title, translated_title, summary, original_summary, translated_summary,
			provider, provider_id, homepage, release_date, year, runtime,
			director, maker, label, series, genres_json, tags_json, actors_json,
			user_rating, user_tags_json, suffix, quality_tier, has_subtitle,
			is_uncensored, is_vr, is_hdr, target_dir, target_dir_id, primary_file_id,
			file_size, nfo_xml, nfo_updated_at, locked_fields_json, field_traces_json,
			emby_item_id, emby_status, link_status, storage_scope, ingested_at, created_at, updated_at
		) VALUES (
			?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
		)
		ON CONFLICT(item_key) DO UPDATE SET
			history_id = CASE WHEN excluded.history_id > 0 THEN excluded.history_id ELSE media_items.history_id END,
			root_id = excluded.root_id,
			category_id = excluded.category_id,
			number = excluded.number,
			original_number = excluded.original_number,
			title = excluded.title,
			original_title = excluded.original_title,
			translated_title = excluded.translated_title,
			summary = excluded.summary,
			original_summary = excluded.original_summary,
			translated_summary = excluded.translated_summary,
			provider = excluded.provider,
			provider_id = excluded.provider_id,
			homepage = excluded.homepage,
			release_date = excluded.release_date,
			year = excluded.year,
			runtime = excluded.runtime,
			director = excluded.director,
			maker = excluded.maker,
			label = excluded.label,
			series = excluded.series,
			genres_json = excluded.genres_json,
			tags_json = excluded.tags_json,
			actors_json = excluded.actors_json,
			user_rating = excluded.user_rating,
			user_tags_json = excluded.user_tags_json,
			suffix = excluded.suffix,
			quality_tier = excluded.quality_tier,
			has_subtitle = excluded.has_subtitle,
			is_uncensored = excluded.is_uncensored,
			is_vr = excluded.is_vr,
			is_hdr = excluded.is_hdr,
			target_dir = excluded.target_dir,
			target_dir_id = excluded.target_dir_id,
			primary_file_id = excluded.primary_file_id,
			file_size = excluded.file_size,
			nfo_xml = CASE WHEN excluded.nfo_xml != '' THEN excluded.nfo_xml ELSE media_items.nfo_xml END,
			nfo_updated_at = CASE WHEN excluded.nfo_xml != '' THEN excluded.nfo_updated_at ELSE media_items.nfo_updated_at END,
			revision = CASE WHEN excluded.nfo_xml != '' AND excluded.nfo_xml != media_items.nfo_xml THEN media_items.revision + 1 ELSE media_items.revision END,
			locked_fields_json = CASE WHEN excluded.locked_fields_json != '[]' THEN excluded.locked_fields_json ELSE media_items.locked_fields_json END,
			field_traces_json = CASE WHEN excluded.field_traces_json != '{}' THEN excluded.field_traces_json ELSE media_items.field_traces_json END,
			emby_item_id = excluded.emby_item_id,
			emby_status = excluded.emby_status,
			link_status = excluded.link_status,
			storage_scope = CASE WHEN excluded.storage_scope != '' THEN excluded.storage_scope ELSE media_items.storage_scope END,
			ingested_at = excluded.ingested_at,
			updated_at = excluded.updated_at
		RETURNING id, created_at, updated_at`,
		item.HistoryID, item.RootID, item.ItemKey, item.CategoryID, strings.TrimSpace(item.Number), strings.TrimSpace(item.OriginalNumber),
		strings.TrimSpace(item.Title), strings.TrimSpace(item.OriginalTitle), strings.TrimSpace(item.TranslatedTitle),
		strings.TrimSpace(item.Summary), strings.TrimSpace(item.OriginalSummary), strings.TrimSpace(item.TranslatedSummary),
		strings.TrimSpace(item.Provider), strings.TrimSpace(item.ProviderID), strings.TrimSpace(item.Homepage),
		strings.TrimSpace(item.ReleaseDate), item.Year, item.Runtime,
		strings.TrimSpace(item.Director), strings.TrimSpace(item.Maker), strings.TrimSpace(item.Label), strings.TrimSpace(item.Series),
		genresJSON, tagsJSON, actorsJSON, item.UserRating, userTagsJSON,
		strings.TrimSpace(item.Suffix), strings.TrimSpace(item.QualityTier), boolToInt(item.HasSubtitle),
		boolToInt(item.IsUncensored), boolToInt(item.IsVR), boolToInt(item.IsHDR),
		strings.TrimSpace(item.TargetDir), strings.TrimSpace(item.TargetDirID), strings.TrimSpace(item.PrimaryFileID),
		item.FileSize, item.NFOXML, nfoUpdated, lockedJSON, tracesJSON,
		strings.TrimSpace(item.EmbyItemID), strings.TrimSpace(item.EmbyStatus), strings.TrimSpace(item.LinkStatus),
		item.StorageScope, item.IngestedAt, now, now,
	).Scan(&item.ID, &item.CreatedAt, &item.UpdatedAt)
	if err != nil {
		return fmt.Errorf("upsert media item %q: %w", item.ItemKey, err)
	}
	return nil
}

// GetMediaItem fetches a MediaItem by ID.
func (d *DB) GetMediaItem(ctx context.Context, id int64) (*MediaItem, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	row := sqlDB.QueryRowContext(ctx, `SELECT`+mediaItemSelectCols+` FROM media_items m WHERE m.id = ?`, id)
	item, err := scanMediaItemRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get media item %d: %w", id, err)
	}
	return &item, nil
}

// GetMediaItemByKey fetches a MediaItem by its unique ItemKey.
func (d *DB) GetMediaItemByKey(ctx context.Context, key string) (*MediaItem, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	row := sqlDB.QueryRowContext(ctx, `SELECT`+mediaItemSelectCols+` FROM media_items m WHERE m.item_key = ?`, strings.TrimSpace(key))
	item, err := scanMediaItemRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get media item by key %q: %w", key, err)
	}
	return &item, nil
}

// AdoptMediaItemKey updates a MediaItem's item_key in-place when migrating legacy keys to canonical keys.
func (d *DB) AdoptMediaItemKey(ctx context.Context, id int64, newItemKey string) error {
	newItemKey = strings.TrimSpace(newItemKey)
	if id <= 0 || newItemKey == "" {
		return errors.New("valid media item id and new item_key are required")
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	var ownerID int64
	err = sqlDB.QueryRowContext(ctx, `SELECT id FROM media_items WHERE item_key = ?`, newItemKey).Scan(&ownerID)
	if err == nil {
		if ownerID == id {
			return nil
		}
		return fmt.Errorf("item_key %q already owned by media item %d", newItemKey, ownerID)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check item_key %q: %w", newItemKey, err)
	}
	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE media_items SET item_key = ?, updated_at = ? WHERE id = ?`,
		newItemKey, time.Now().Unix(), id,
	)
	if err != nil {
		return fmt.Errorf("adopt media item key %d -> %q: %w", id, newItemKey, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// FindMediaItemForDirWork locates an existing MediaItem for (targetDir, workKey/number),
// matching canonical keys as well as legacy root:<id>:dir:... and dir:<cat>:... keys.
func (d *DB) FindMediaItemForDirWork(ctx context.Context, rootID int64, targetDir, workKey, number string) (*MediaItem, error) {
	return d.FindMediaItemForScopeDirWork(ctx, rootID, "", targetDir, workKey, number)
}

// FindMediaItemsByTargetDir returns all MediaItems matching normalized targetDir, ordered by id ASC.
func (d *DB) FindMediaItemsByTargetDir(ctx context.Context, targetDir string) ([]MediaItem, error) {
	normDir := normalizeMigrationPath(targetDir)
	if normDir == "" {
		return []MediaItem{}, nil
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

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT`+mediaItemSelectCols+` FROM media_items m
		WHERE (
			(LOWER(REPLACE(TRIM(m.target_dir), '\', '/')) = '/' AND ? = '/') OR
			LOWER(RTRIM(REPLACE(TRIM(m.target_dir), '\', '/'), '/')) = ?
		)
		ORDER BY m.id ASC`,
		lowerDir, trimmedDir,
	)
	if err != nil {
		return nil, fmt.Errorf("find media items by target_dir %q: %w", targetDir, err)
	}
	defer rows.Close()

	out := make([]MediaItem, 0)
	for rows.Next() {
		it, scanErr := scanMediaItemRow(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan media item by target_dir: %w", scanErr)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate media items by target_dir: %w", err)
	}
	return out, nil
}

// FindMediaItemByEmbyItemID looks up a MediaItem by its emby_item_id.
// Returns sql.ErrNoRows if embyItemID is empty or no matching row exists.
func (d *DB) FindMediaItemByEmbyItemID(ctx context.Context, embyItemID string) (*MediaItem, error) {
	id := strings.TrimSpace(embyItemID)
	if id == "" {
		return nil, sql.ErrNoRows
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	row := sqlDB.QueryRowContext(
		ctx,
		`SELECT`+mediaItemSelectCols+` FROM media_items m WHERE m.emby_item_id = ? ORDER BY m.id ASC LIMIT 1`,
		id,
	)
	item, err := scanMediaItemRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("find media item by emby_item_id %q: %w", id, err)
	}
	return &item, nil
}

// FindMediaItemForScopeDirWork locates an existing MediaItem within storageScope (or unscoped legacy rows)
// for (targetDir, workKey/number), never crossing into a different non-empty storage_scope or root_id.
func (d *DB) FindMediaItemForScopeDirWork(ctx context.Context, rootID int64, storageScope, targetDir, workKey, number string) (*MediaItem, error) {
	normScope := NormalizeStorageScope(storageScope)
	scopedKey := CanonicalMediaItemKeyForScope(normScope, targetDir, workKey)
	matchesDir := func(it *MediaItem) bool {
		return !localCaseSensitive(normScope) || normalizeMigrationPath(it.TargetDir) == normalizeMigrationPath(targetDir)
	}
	if scopedKey != "" {
		it, err := d.GetMediaItemByKey(ctx, scopedKey)
		if err == nil && matchesDir(it) && (normScope == "" || NormalizeStorageScope(it.StorageScope) == normScope) && (rootID == 0 || it.RootID == 0 || it.RootID == rootID) {
			return it, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	if normScope != "" {
		unscopedKey := CanonicalMediaItemKey(targetDir, workKey)
		if unscopedKey != "" && unscopedKey != scopedKey {
			it, err := d.GetMediaItemByKey(ctx, unscopedKey)
			if err == nil {
				itScope := NormalizeStorageScope(it.StorageScope)
				if matchesDir(it) && (itScope == "" || itScope == normScope) && (rootID == 0 || it.RootID == 0 || it.RootID == rootID) {
					return it, nil
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}
	}

	normDir := normalizeMigrationPath(targetDir)
	if normDir == "" {
		return nil, sql.ErrNoRows
	}
	lowerDir := strings.ToLower(normDir)
	trimmedDir := strings.TrimRight(lowerDir, "/")
	if trimmedDir == "" {
		trimmedDir = "/"
	}
	lowerWork := strings.ToLower(strings.TrimSpace(workKey))
	legacyMultiKey := ""
	if rootID > 0 && lowerWork != "" {
		legacyMultiKey = fmt.Sprintf("root:%d:dir:%s:%s", rootID, lowerDir, lowerWork)
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	query := `SELECT` + mediaItemSelectCols + ` FROM media_items m
		WHERE (
			(LOWER(REPLACE(TRIM(m.target_dir), '\', '/')) = '/' AND ? = '/') OR
			(LOWER(RTRIM(REPLACE(TRIM(m.target_dir), '\', '/'), '/')) = ?) OR
			m.item_key = ?
		)`
	args := []any{lowerDir, trimmedDir, legacyMultiKey}
	if normScope != "" {
		query += ` AND (m.storage_scope = '' OR m.storage_scope = ?)`
		args = append(args, normScope)
	}
	if rootID > 0 {
		query += ` AND (m.root_id = 0 OR m.root_id = ?)`
		args = append(args, rootID)
	}
	query += ` ORDER BY m.id ASC`

	rows, err := sqlDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("find media item for dir work: %w", err)
	}

	candidates := make([]MediaItem, 0, 4)
	for rows.Next() {
		it, scanErr := scanMediaItemRow(rows)
		if scanErr != nil {
			rows.Close()
			return nil, fmt.Errorf("scan candidate media item: %w", scanErr)
		}
		if matchesDir(&it) {
			candidates = append(candidates, it)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	if len(candidates) == 0 {
		return nil, sql.ErrNoRows
	}

	wkNum := strings.TrimSpace(number)
	if wkNum == "" && strings.HasPrefix(lowerWork, "jav:") {
		wkNum = strings.TrimSpace(workKey[4:])
	}

	for i := range candidates {
		c := &candidates[i]
		if legacyMultiKey != "" && strings.EqualFold(c.ItemKey, legacyMultiKey) {
			return c, nil
		}
		if lowerWork != "" && (strings.HasSuffix(strings.ToLower(c.ItemKey), "::"+lowerWork) || strings.HasSuffix(strings.ToLower(c.ItemKey), ":"+lowerWork)) {
			return c, nil
		}
		if wkNum != "" && (strings.EqualFold(strings.TrimSpace(c.Number), wkNum) || strings.EqualFold(strings.TrimSpace(c.OriginalNumber), wkNum)) {
			return c, nil
		}
	}

	// Fallback for legacy single-dir keys whose number was empty or derived from filenames.
	for i := range candidates {
		c := &candidates[i]
		if !isLegacyDirItemKey(c.ItemKey) {
			continue
		}
		if fRows, ferr := sqlDB.QueryContext(ctx, `SELECT file_name FROM media_files WHERE media_item_id = ? AND kind IN ('video', 'strm', 'file')`, c.ID); ferr == nil {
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
						return c, nil
					}
				}
				continue
			}
		}
		if wkNum == "" && strings.TrimSpace(c.Number) == "" {
			if derived := WorkKeyFromMediaItem(c); derived != "" && strings.EqualFold(derived, workKey) {
				return c, nil
			}
		}
	}
	return nil, sql.ErrNoRows
}

// CountOtherMediaItemsInDir returns how many other media_items (id != excludeID) share targetDir or targetDirID.
func (d *DB) CountOtherMediaItemsInDir(ctx context.Context, excludeID int64, targetDir, targetDirID string) (int, error) {
	normDir := strings.ToLower(normalizeMigrationPath(targetDir))
	trimmedDir := strings.TrimRight(normDir, "/")
	if trimmedDir == "" && normDir == "/" {
		trimmedDir = "/"
	}
	dirID := strings.TrimSpace(targetDirID)
	if trimmedDir == "" && dirID == "" {
		return 0, nil
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return 0, err
	}
	defer d.connMu.RUnlock()

	var excludeScope string
	if excludeID > 0 {
		_ = sqlDB.QueryRowContext(ctx, `SELECT storage_scope FROM media_items WHERE id = ?`, excludeID).Scan(&excludeScope)
		excludeScope = NormalizeStorageScope(excludeScope)
	}
	scopeClause := ""
	var scopeArgs []any
	if excludeScope != "" {
		scopeClause = ` AND (storage_scope = '' OR storage_scope = ?)`
		scopeArgs = []any{excludeScope}
	}

	var cnt int
	switch {
	case trimmedDir != "" && dirID != "":
		qArgs := append([]any{excludeID, normDir, trimmedDir, dirID}, scopeArgs...)
		err = sqlDB.QueryRowContext(
			ctx,
			`SELECT COUNT(*) FROM media_items
			WHERE id != ? AND (
				(LOWER(REPLACE(TRIM(target_dir), '\', '/')) = '/' AND ? = '/') OR
				LOWER(RTRIM(REPLACE(TRIM(target_dir), '\', '/'), '/')) = ? OR
				target_dir_id = ?
			)`+scopeClause,
			qArgs...,
		).Scan(&cnt)
	case trimmedDir != "":
		qArgs := append([]any{excludeID, normDir, trimmedDir}, scopeArgs...)
		err = sqlDB.QueryRowContext(
			ctx,
			`SELECT COUNT(*) FROM media_items
			WHERE id != ? AND (
				(LOWER(REPLACE(TRIM(target_dir), '\', '/')) = '/' AND ? = '/') OR
				LOWER(RTRIM(REPLACE(TRIM(target_dir), '\', '/'), '/')) = ?
			)`+scopeClause,
			qArgs...,
		).Scan(&cnt)
	default:
		qArgs := append([]any{excludeID, dirID}, scopeArgs...)
		err = sqlDB.QueryRowContext(
			ctx,
			`SELECT COUNT(*) FROM media_items WHERE id != ? AND target_dir_id = ?`+scopeClause,
			qArgs...,
		).Scan(&cnt)
	}
	if err != nil {
		return 0, fmt.Errorf("count other media items in dir: %w", err)
	}
	return cnt, nil
}

// QueryMediaItems returns paginated MediaItems matching f and the total count.
func (d *DB) QueryMediaItems(ctx context.Context, f MediaFilter) ([]MediaItem, int, error) {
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

	whereSQL, args := buildMediaWhere(f)

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, 0, err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()

	var total int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_items m `+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count media_items: %w", err)
	}
	if total == 0 || page-1 > (total-1)/pageSize {
		return []MediaItem{}, total, nil
	}

	offset := (page - 1) * pageSize
	orderBy := ` ORDER BY m.ingested_at DESC, m.id DESC`
	if strings.EqualFold(strings.TrimSpace(f.Sort), "random") {
		orderBy = ` ORDER BY CASE WHEN (
			EXISTS (
				SELECT 1 FROM media_assets ma
				WHERE ma.media_item_id = m.id
				  AND LOWER(TRIM(ma.kind)) IN ('poster', 'thumb', 'fanart')
				  AND LOWER(TRIM(ma.status)) = 'present'
			)
			OR TRIM(m.emby_item_id) != ''
			OR EXISTS (
				SELECT 1 FROM history h
				WHERE h.id = m.history_id
				  AND (TRIM(h.cover_file) != '' OR TRIM(h.jav_cover_url) != '' OR TRIM(h.jav_id) != '')
			)
		) THEN 0 ELSE 1 END, RANDOM()`
	}
	queryArgs := append(append([]any{}, args...), pageSize, offset)
	rows, err := tx.QueryContext(
		ctx,
		`SELECT`+mediaItemSelectCols+` FROM media_items m `+whereSQL+orderBy+` LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("query media_items: %w", err)
	}
	defer rows.Close()

	out := make([]MediaItem, 0)
	for rows.Next() {
		it, err := scanMediaItemRow(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan media_item: %w", err)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate media_items: %w", err)
	}
	return out, total, nil
}

func buildMediaWhere(f MediaFilter) (string, []any) {
	clauses := make([]string, 0, 8)
	args := make([]any, 0, 14)

	if f.RootID > 0 {
		clauses = append(clauses, `m.root_id = ?`)
		args = append(args, f.RootID)
	}
	if cat := strings.ToLower(strings.TrimSpace(f.CategoryID)); cat != "" {
		clauses = append(clauses, `m.category_id = ?`)
		args = append(args, cat)
	}
	if folder := normalizeMigrationPath(f.Folder); folder != "" {
		lowerDir := strings.ToLower(folder)
		trimmedDir := strings.TrimRight(lowerDir, "/")
		if trimmedDir == "" {
			trimmedDir = "/"
		}
		if f.FolderRecursive {
			if trimmedDir == "/" {
				clauses = append(clauses, `REPLACE(TRIM(m.target_dir), '\', '/') LIKE '/%'`)
			} else {
				clauses = append(clauses, `(
					LOWER(RTRIM(REPLACE(TRIM(m.target_dir), '\', '/'), '/')) = ? OR
					LOWER(RTRIM(REPLACE(TRIM(m.target_dir), '\', '/'), '/')) LIKE ? ESCAPE '\'
				)`)
				args = append(args, trimmedDir, escapeLike(trimmedDir)+"/%")
			}
		} else {
			clauses = append(clauses, `(
				(LOWER(REPLACE(TRIM(m.target_dir), '\', '/')) = '/' AND ? = '/') OR
				LOWER(RTRIM(REPLACE(TRIM(m.target_dir), '\', '/'), '/')) = ?
			)`)
			args = append(args, lowerDir, trimmedDir)
		}
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		pat := "%" + escapeLike(q) + "%"
		clauses = append(clauses, `(m.number LIKE ? ESCAPE '\' OR m.original_number LIKE ? ESCAPE '\' OR m.title LIKE ? ESCAPE '\' OR m.original_title LIKE ? ESCAPE '\' OR m.translated_title LIKE ? ESCAPE '\' OR m.target_dir LIKE ? ESCAPE '\')`)
		args = append(args, pat, pat, pat, pat, pat, pat)
	}
	if actor := strings.TrimSpace(f.Actor); actor != "" {
		norm := NormalizeActorName(actor)
		clauses = append(clauses, `(
			EXISTS (
				SELECT 1 FROM media_actors ma
				JOIN actors a ON a.id = ma.actor_id
				WHERE ma.media_item_id = m.id
				  AND (a.name = ? OR a.normalized_name = ? OR (json_valid(a.aliases_json) AND EXISTS (SELECT 1 FROM json_each(a.aliases_json) WHERE json_each.value = ?)))
			) OR (json_valid(m.actors_json) AND EXISTS (SELECT 1 FROM json_each(m.actors_json) WHERE json_each.value = ?))
		)`)
		args = append(args, actor, norm, actor, actor)
	}
	if tag := strings.TrimSpace(f.Tag); tag != "" {
		clauses = append(clauses, `(
			(json_valid(m.tags_json) AND EXISTS (SELECT 1 FROM json_each(m.tags_json) WHERE json_each.value = ?)) OR
			(json_valid(m.user_tags_json) AND EXISTS (SELECT 1 FROM json_each(m.user_tags_json) WHERE json_each.value = ?))
		)`)
		args = append(args, tag, tag)
	}
	if qual := strings.TrimSpace(f.Quality); qual != "" {
		if strings.EqualFold(qual, "unknown") || strings.EqualFold(qual, "none") {
			clauses = append(clauses, `m.quality_tier = ''`)
		} else {
			clauses = append(clauses, `m.quality_tier = ? COLLATE NOCASE`)
			args = append(args, qual)
		}
	}
	if missing := strings.ToLower(strings.TrimSpace(f.MissingAssetKind)); missing != "" {
		if missing == "any" {
			clauses = append(clauses, `(
				EXISTS (SELECT 1 FROM media_assets ma WHERE ma.media_item_id = m.id AND ma.status = 'missing') OR
				NOT EXISTS (SELECT 1 FROM media_assets ma WHERE ma.media_item_id = m.id AND ma.kind = 'poster' AND ma.status = 'present') OR
				NOT EXISTS (SELECT 1 FROM media_assets ma WHERE ma.media_item_id = m.id AND ma.kind = 'nfo' AND ma.status = 'present')
			)`)
		} else {
			clauses = append(clauses, `NOT EXISTS (SELECT 1 FROM media_assets ma WHERE ma.media_item_id = m.id AND LOWER(ma.kind) = ? AND ma.status = 'present')`)
			args = append(args, missing)
		}
	}
	if len(f.MissingAssetKinds) > 0 {
		seenKinds := make(map[string]struct{}, len(f.MissingAssetKinds))
		orParts := make([]string, 0, len(f.MissingAssetKinds))
		for _, raw := range f.MissingAssetKinds {
			k := strings.ToLower(strings.TrimSpace(raw))
			if k == "" {
				continue
			}
			if _, dup := seenKinds[k]; dup {
				continue
			}
			seenKinds[k] = struct{}{}
			if k == "any" {
				orParts = append(orParts, `(
					EXISTS (SELECT 1 FROM media_assets ma WHERE ma.media_item_id = m.id AND ma.status = 'missing') OR
					NOT EXISTS (SELECT 1 FROM media_assets ma WHERE ma.media_item_id = m.id AND ma.kind = 'poster' AND ma.status = 'present') OR
					NOT EXISTS (SELECT 1 FROM media_assets ma WHERE ma.media_item_id = m.id AND ma.kind = 'nfo' AND ma.status = 'present')
				)`)
			} else {
				orParts = append(orParts, `NOT EXISTS (SELECT 1 FROM media_assets ma WHERE ma.media_item_id = m.id AND LOWER(ma.kind) = ? AND ma.status = 'present')`)
				args = append(args, k)
			}
		}
		if len(orParts) > 0 {
			clauses = append(clauses, `(`+strings.Join(orParts, ` OR `)+`)`)
		}
	}
	if f.MinRating > 0 {
		clauses = append(clauses, `m.user_rating >= ?`)
		args = append(args, f.MinRating)
	}
	if f.HasSubtitle != nil {
		if *f.HasSubtitle {
			clauses = append(clauses, `m.has_subtitle = 1`)
		} else {
			clauses = append(clauses, `m.has_subtitle = 0`)
		}
	}
	if f.ExcludeFolders {
		clauses = append(clauses, `NOT (
			TRIM(m.number) = ''
			AND (
				(SELECT COUNT(*) FROM media_files mf
				 WHERE mf.media_item_id = m.id
				   AND LOWER(TRIM(mf.kind)) IN ('video', 'strm')) > 1
				OR EXISTS (
					SELECT 1 FROM media_files mf
					WHERE mf.media_item_id = m.id
					  AND LOWER(TRIM(mf.kind)) IN ('video', 'strm')
					  AND INSTR(REPLACE(TRIM(mf.file_name), '\', '/'), '/') > 0
				)
				OR (
					TRIM(m.primary_file_id) = ''
					AND NOT EXISTS (
						SELECT 1 FROM media_files mf
						WHERE mf.media_item_id = m.id
						  AND LOWER(TRIM(mf.kind)) IN ('video', 'strm')
					)
				)
			)
		)`)
	}

	if len(clauses) == 0 {
		return "", args
	}
	return "WHERE " + strings.Join(clauses, " AND "), args
}

// ListMediaFolders groups indexed media_items by normalized target_dir with optional category_id and root_id filters.
func (d *DB) ListMediaFolders(ctx context.Context, categoryID string, rootID int64) ([]MediaFolderSummary, error) {
	clauses := []string{`TRIM(m.target_dir) <> ''`}
	args := make([]any, 0, 2)
	if cat := strings.ToLower(strings.TrimSpace(categoryID)); cat != "" {
		clauses = append(clauses, `m.category_id = ?`)
		args = append(args, cat)
	}
	if rootID > 0 {
		clauses = append(clauses, `m.root_id = ?`)
		args = append(args, rootID)
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT m.target_dir, m.category_id, COUNT(*)
		FROM media_items m
		WHERE `+strings.Join(clauses, ` AND `)+`
		GROUP BY m.target_dir, m.category_id`,
		args...,
	)
	if err != nil {
		return nil, fmt.Errorf("list media folders: %w", err)
	}
	defer rows.Close()

	type folderAgg struct {
		summary  MediaFolderSummary
		mixedCat bool
	}
	byKey := make(map[string]*folderAgg)
	for rows.Next() {
		var (
			rawDir string
			cat    string
			cnt    int
		)
		if err := rows.Scan(&rawDir, &cat, &cnt); err != nil {
			return nil, fmt.Errorf("scan media folder: %w", err)
		}
		normDir := normalizeMigrationPath(rawDir)
		if normDir == "" {
			continue
		}
		if normDir != "/" {
			normDir = strings.TrimRight(normDir, "/")
		}
		key := strings.ToLower(normDir)
		cat = strings.ToLower(strings.TrimSpace(cat))
		if agg, ok := byKey[key]; ok {
			agg.summary.Count += cnt
			if !agg.mixedCat && agg.summary.CategoryID != cat {
				agg.mixedCat = true
				agg.summary.CategoryID = ""
			}
			continue
		}
		name := normDir
		if normDir != "/" {
			name = path.Base(normDir)
		}
		byKey[key] = &folderAgg{
			summary: MediaFolderSummary{
				Path:       normDir,
				Name:       name,
				CategoryID: cat,
				Count:      cnt,
			},
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate media folders: %w", err)
	}

	out := make([]MediaFolderSummary, 0, len(byKey))
	for _, agg := range byKey {
		out = append(out, agg.summary)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Path < out[j].Path
	})
	return out, nil
}

type folderTreeItemRec struct {
	id         int64
	historyID  int64
	embyItemID string
	categoryID string
	normDir    string
}

type folderTrieNode struct {
	key             string
	path            string
	name            string
	parent          *folderTrieNode
	children        map[string]*folderTrieNode
	directCount     int
	totalCount      int
	categoryID      string
	mixedCat        bool
	hasCat          bool
	priorityPreview []MediaFolderPreviewItem
	fallbackPreview []MediaFolderPreviewItem
}

func (n *folderTrieNode) addItem(rec folderTreeItemRec) {
	n.totalCount++
	if !n.hasCat {
		n.hasCat = true
		n.categoryID = rec.categoryID
	} else if !n.mixedCat && n.categoryID != rec.categoryID {
		n.mixedCat = true
		n.categoryID = ""
	}
	preview := MediaFolderPreviewItem{
		ID:         rec.id,
		HistoryID:  rec.historyID,
		EmbyItemID: rec.embyItemID,
	}
	if rec.embyItemID != "" || rec.historyID > 0 {
		if len(n.priorityPreview) < 4 {
			n.priorityPreview = append(n.priorityPreview, preview)
		}
	} else {
		if len(n.fallbackPreview) < 4 {
			n.fallbackPreview = append(n.fallbackPreview, preview)
		}
	}
}

func (n *folderTrieNode) previewItems() []MediaFolderPreviewItem {
	total := len(n.priorityPreview) + len(n.fallbackPreview)
	if total == 0 {
		return nil
	}
	if total > 4 {
		total = 4
	}
	out := make([]MediaFolderPreviewItem, 0, total)
	out = append(out, n.priorityPreview...)
	if rem := 4 - len(out); rem > 0 && len(n.fallbackPreview) > 0 {
		if rem > len(n.fallbackPreview) {
			rem = len(n.fallbackPreview)
		}
		out = append(out, n.fallbackPreview[:rem]...)
	}
	return out
}

func normalizeFolderTreePath(raw string) string {
	norm := normalizeMigrationPath(raw)
	if norm == "" {
		return ""
	}
	if norm != "/" {
		norm = strings.TrimRight(norm, "/")
		if norm == "" {
			norm = "/"
		}
	}
	return norm
}

func splitFolderTreeSegments(normPath string) []string {
	if normPath == "" {
		return nil
	}
	if normPath == "/" {
		return []string{"/"}
	}
	if strings.HasPrefix(normPath, "/") {
		parts := strings.Split(normPath[1:], "/")
		segs := make([]string, 0, len(parts)+1)
		segs = append(segs, "/")
		for _, p := range parts {
			if p != "" {
				segs = append(segs, p)
			}
		}
		return segs
	}
	parts := strings.Split(normPath, "/")
	segs := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			segs = append(segs, p)
		}
	}
	return segs
}

func joinFolderTreeChildPath(parentPath, seg string) string {
	switch parentPath {
	case "":
		return seg
	case "/":
		return "/" + seg
	default:
		return parentPath + "/" + seg
	}
}

func normalizeFolderAnchorDirs(anchorDirs []string) []string {
	if len(anchorDirs) == 0 {
		return nil
	}
	out := make([]string, 0, len(anchorDirs))
	seen := make(map[string]struct{}, len(anchorDirs))
	for _, raw := range anchorDirs {
		norm := normalizeFolderTreePath(raw)
		if norm == "" {
			continue
		}
		key := strings.ToLower(norm)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, norm)
	}
	return out
}

func resolveFolderTreeBaseRoot(
	virtualRoot *folderTrieNode,
	nodesByKey map[string]*folderTrieNode,
	catFilter string,
	rootID int64,
	anchors []string,
) *folderTrieNode {
	if catFilter != "" || rootID > 0 {
		for _, a := range anchors {
			if a == "/" {
				continue
			}
			if node, ok := nodesByKey[strings.ToLower(a)]; ok && node != nil {
				return node
			}
		}
	}

	anchorSet := make(map[string]struct{}, len(anchors))
	for _, a := range anchors {
		if a != "/" {
			anchorSet[strings.ToLower(a)] = struct{}{}
		}
	}

	cur := virtualRoot
	for cur.directCount == 0 && len(cur.children) == 1 {
		if cur != virtualRoot {
			if _, isAnchor := anchorSet[strings.ToLower(cur.path)]; isAnchor {
				break
			}
		}
		var onlyChild *folderTrieNode
		for _, ch := range cur.children {
			onlyChild = ch
		}
		// Never skip a pure leaf folder so it stays visible as a folder card.
		if len(onlyChild.children) == 0 {
			break
		}
		cur = onlyChild
	}
	return cur
}

func buildFolderChildNodes(parent *folderTrieNode) []MediaFolderNode {
	if parent == nil || len(parent.children) == 0 {
		return []MediaFolderNode{}
	}
	out := make([]MediaFolderNode, 0, len(parent.children))
	for _, ch := range parent.children {
		childCnt := len(ch.children)
		out = append(out, MediaFolderNode{
			Path:             ch.path,
			Name:             ch.name,
			CategoryID:       ch.categoryID,
			Count:            ch.totalCount,
			DirectCount:      ch.directCount,
			ChildFolderCount: childCnt,
			HasChildren:      childCnt > 0,
			PreviewItems:     ch.previewItems(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Path < out[j].Path
	})
	return out
}

func buildFolderBreadcrumbsForNode(target, baseRoot, virtualRoot *folderTrieNode) []MediaFolderBreadcrumb {
	if target == nil || target == virtualRoot || target == baseRoot {
		return []MediaFolderBreadcrumb{}
	}

	// Collect upward until reaching baseRoot (if target is under baseRoot) or virtualRoot.
	chain := make([]*folderTrieNode, 0, 8)
	reachedBase := false
	for cur := target; cur != nil && cur != virtualRoot; cur = cur.parent {
		if cur == baseRoot {
			reachedBase = true
			break
		}
		chain = append(chain, cur)
	}
	if !reachedBase && len(chain) > 1 && chain[len(chain)-1].path == "/" {
		chain = chain[:len(chain)-1]
	}

	crumbs := make([]MediaFolderBreadcrumb, 0, len(chain))
	for i := len(chain) - 1; i >= 0; i-- {
		crumbs = append(crumbs, MediaFolderBreadcrumb{
			Path: chain[i].path,
			Name: chain[i].name,
		})
	}
	return crumbs
}

func buildFolderBreadcrumbsForMissingPath(normParent string, baseRoot *folderTrieNode) []MediaFolderBreadcrumb {
	segs := splitFolderTreeSegments(normParent)
	if len(segs) == 0 {
		return []MediaFolderBreadcrumb{}
	}

	startIdx := 0
	curPath := ""
	if baseRoot != nil && baseRoot.path != "" {
		baseSegs := splitFolderTreeSegments(baseRoot.path)
		if len(baseSegs) > 0 && len(segs) >= len(baseSegs) {
			matchesBase := true
			for i := range baseSegs {
				if !strings.EqualFold(segs[i], baseSegs[i]) {
					matchesBase = false
					break
				}
			}
			if matchesBase {
				if len(segs) == len(baseSegs) {
					return []MediaFolderBreadcrumb{}
				}
				startIdx = len(baseSegs)
				curPath = baseRoot.path
			}
		}
	}

	if startIdx == 0 && len(segs) > 1 && segs[0] == "/" {
		curPath = "/"
		startIdx = 1
	}

	crumbs := make([]MediaFolderBreadcrumb, 0, len(segs)-startIdx)
	for i := startIdx; i < len(segs); i++ {
		curPath = joinFolderTreeChildPath(curPath, segs[i])
		crumbs = append(crumbs, MediaFolderBreadcrumb{
			Path: curPath,
			Name: segs[i],
		})
	}
	return crumbs
}

// ListMediaFolderTree builds an Emby-style hierarchical folder listing under parent
// (or an automatically derived top-level base root when parent is empty).
func (d *DB) ListMediaFolderTree(ctx context.Context, categoryID string, rootID int64, parent string, anchorDirs []string) (MediaFolderTreeResult, error) {
	normParent := normalizeFolderTreePath(parent)
	res := MediaFolderTreeResult{
		Items:       []MediaFolderNode{},
		Parent:      normParent,
		Breadcrumbs: []MediaFolderBreadcrumb{},
	}

	clauses := []string{`TRIM(m.target_dir) <> ''`}
	args := make([]any, 0, 2)
	catFilter := strings.ToLower(strings.TrimSpace(categoryID))
	if catFilter != "" {
		clauses = append(clauses, `m.category_id = ?`)
		args = append(args, catFilter)
	}
	if rootID > 0 {
		clauses = append(clauses, `m.root_id = ?`)
		args = append(args, rootID)
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return res, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT m.id, m.history_id, m.emby_item_id, m.target_dir, m.category_id
		FROM media_items m
		WHERE `+strings.Join(clauses, ` AND `)+`
		ORDER BY m.ingested_at DESC, m.id DESC`,
		args...,
	)
	if err != nil {
		return res, fmt.Errorf("list media folder tree: %w", err)
	}
	defer rows.Close()

	virtualRoot := &folderTrieNode{
		children: make(map[string]*folderTrieNode),
	}
	nodesByKey := make(map[string]*folderTrieNode)
	recordCount := 0

	for rows.Next() {
		var (
			rec    folderTreeItemRec
			rawDir string
		)
		if err := rows.Scan(&rec.id, &rec.historyID, &rec.embyItemID, &rawDir, &rec.categoryID); err != nil {
			return res, fmt.Errorf("scan media folder tree row: %w", err)
		}
		rec.normDir = normalizeFolderTreePath(rawDir)
		if rec.normDir == "" {
			continue
		}
		rec.embyItemID = strings.TrimSpace(rec.embyItemID)
		rec.categoryID = strings.ToLower(strings.TrimSpace(rec.categoryID))

		segs := splitFolderTreeSegments(rec.normDir)
		if len(segs) == 0 {
			continue
		}
		recordCount++

		cur := virtualRoot
		for _, seg := range segs {
			segKey := strings.ToLower(seg)
			next, ok := cur.children[segKey]
			if !ok {
				nodePath := joinFolderTreeChildPath(cur.path, seg)
				next = &folderTrieNode{
					key:      segKey,
					path:     nodePath,
					name:     seg,
					parent:   cur,
					children: make(map[string]*folderTrieNode),
				}
				cur.children[segKey] = next
				nodesByKey[strings.ToLower(nodePath)] = next
			}
			next.addItem(rec)
			cur = next
		}
		cur.directCount++
	}
	if err := rows.Err(); err != nil {
		return res, fmt.Errorf("iterate media folder tree rows: %w", err)
	}

	if recordCount == 0 {
		if normParent != "" {
			res.Breadcrumbs = buildFolderBreadcrumbsForMissingPath(normParent, nil)
		}
		return res, nil
	}

	normAnchors := normalizeFolderAnchorDirs(anchorDirs)
	baseRoot := resolveFolderTreeBaseRoot(virtualRoot, nodesByKey, catFilter, rootID, normAnchors)

	if normParent == "" {
		res.Parent = baseRoot.path
		res.DirectItemCount = baseRoot.directCount
		res.Items = buildFolderChildNodes(baseRoot)
		res.Breadcrumbs = []MediaFolderBreadcrumb{}
		return res, nil
	}

	targetNode, ok := nodesByKey[strings.ToLower(normParent)]
	if !ok || targetNode == nil {
		res.Parent = normParent
		res.DirectItemCount = 0
		res.Items = []MediaFolderNode{}
		res.Breadcrumbs = buildFolderBreadcrumbsForMissingPath(normParent, baseRoot)
		return res, nil
	}

	res.Parent = targetNode.path
	res.DirectItemCount = targetNode.directCount
	res.Items = buildFolderChildNodes(targetNode)
	res.Breadcrumbs = buildFolderBreadcrumbsForNode(targetNode, baseRoot, virtualRoot)
	return res, nil
}

// UpdateMediaLockedFields updates locked_fields_json on a MediaItem.
func (d *DB) UpdateMediaLockedFields(ctx context.Context, id int64, lockedFields []string) error {
	payload, err := marshalStringSlice(normalizeUserTags(lockedFields))
	if err != nil {
		return err
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE media_items SET locked_fields_json = ?, updated_at = ? WHERE id = ?`,
		payload, time.Now().Unix(), id,
	)
	if err != nil {
		return fmt.Errorf("update locked fields %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// UpdateMediaFieldTraces updates field_traces_json on a MediaItem.
func (d *DB) UpdateMediaFieldTraces(ctx context.Context, id int64, tracesJSON string) error {
	trimmed := strings.TrimSpace(tracesJSON)
	if trimmed == "" {
		trimmed = "{}"
	}
	if !json.Valid([]byte(trimmed)) {
		return errors.New("field_traces_json must be valid JSON")
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE media_items SET field_traces_json = ?, updated_at = ? WHERE id = ?`,
		trimmed, time.Now().Unix(), id,
	)
	if err != nil {
		return fmt.Errorf("update field traces %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// UpdateMediaNFOCache persists the latest generated or parsed movie.nfo XML on a MediaItem.
func (d *DB) UpdateMediaNFOCache(ctx context.Context, id int64, nfoXML string) error {
	now := time.Now().Unix()
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(
		ctx,
		`UPDATE media_items SET nfo_xml = ?, nfo_updated_at = ?, revision = revision + 1, updated_at = ? WHERE id = ?`,
		nfoXML, now, now, id,
	)
	if err != nil {
		return fmt.Errorf("update nfo cache %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// BeginMediaNFOSave atomically updates media_items (including NFOXML, NFOUpdatedAt, incremented revision)
// and upserts the item's nfo asset in status='pending_sync' within a single SQLite transaction.
func (d *DB) BeginMediaNFOSave(ctx context.Context, item *MediaItem, xmlText, fingerprint string) (int64, error) {
	if item == nil || item.ID <= 0 {
		return 0, errors.New("media item id must be positive")
	}
	now := time.Now().Unix()
	item.NFOXML = xmlText
	item.NFOUpdatedAt = now

	sqlDB, err := d.rlockDB()
	if err != nil {
		return 0, err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	if strings.TrimSpace(item.ItemKey) != "" {
		if err := upsertMediaItem(ctx, tx, item); err != nil {
			return 0, err
		}
	}
	var newRev, newScanRev int64
	err = tx.QueryRowContext(
		ctx,
		`UPDATE media_items
		 SET nfo_xml = ?, nfo_updated_at = ?, revision = revision + 1, updated_at = ?
		 WHERE id = ?
		 RETURNING revision, scan_revision`,
		xmlText, now, now, item.ID,
	).Scan(&newRev, &newScanRev)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, sql.ErrNoRows
		}
		return 0, fmt.Errorf("begin media nfo save %d: %w", item.ID, err)
	}
	item.Revision = newRev
	item.ScanRevision = newScanRev

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO media_assets (
			media_item_id, kind, asset_key, source_url, local_path, cloud_file_id,
			cache_file, width, height, size, mtime, fingerprint, status, provider, error_msg, updated_at
		) VALUES (?, 'nfo', 'nfo', '', '', '', '', 0, 0, 0, 0, ?, 'pending_sync', ?, '', ?)
		ON CONFLICT(media_item_id, kind, asset_key) DO UPDATE SET
			fingerprint = excluded.fingerprint,
			status = 'pending_sync',
			provider = CASE WHEN excluded.provider != '' THEN excluded.provider ELSE media_assets.provider END,
			error_msg = '',
			updated_at = excluded.updated_at`,
		item.ID, strings.TrimSpace(fingerprint), strings.TrimSpace(item.Provider), now,
	); err != nil {
		return 0, fmt.Errorf("mark nfo pending_sync %d: %w", item.ID, err)
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return newRev, nil
}

// CompleteMediaNFODelivery conditionally updates the item's nfo asset only if media_items.revision == expectedRevision.
func (d *DB) CompleteMediaNFODelivery(ctx context.Context, itemID, expectedRevision int64, asset *MediaAsset) (bool, error) {
	if itemID <= 0 {
		return false, errors.New("media item id must be positive")
	}
	if asset == nil {
		return false, errors.New("media asset is nil")
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return false, err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	var curRev int64
	if err := tx.QueryRowContext(ctx, `SELECT revision FROM media_items WHERE id = ?`, itemID).Scan(&curRev); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("check media item revision %d: %w", itemID, err)
	}
	if curRev != expectedRevision {
		return false, nil
	}

	cp := *asset
	cp.MediaItemID = itemID
	cp.Kind = "nfo"
	cp.AssetKey = "nfo"
	if err := upsertMediaAsset(ctx, tx, &cp); err != nil {
		return false, err
	}
	*asset = cp

	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// DetachMediaItemFromRoot unlinks a MediaItem from its LibraryRoot (root_id = 0) without deleting it.
func (d *DB) DetachMediaItemFromRoot(ctx context.Context, id int64) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	res, err := sqlDB.ExecContext(ctx, `UPDATE media_items SET root_id = 0, updated_at = ? WHERE id = ?`, time.Now().Unix(), id)
	if err != nil {
		return fmt.Errorf("detach media item %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DetachRootMediaItems unlinks all MediaItems belonging to rootID (setting root_id = 0) without deleting them.
func (d *DB) DetachRootMediaItems(ctx context.Context, rootID int64) error {
	if rootID <= 0 {
		return nil
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	if _, err := sqlDB.ExecContext(ctx, `UPDATE media_items SET root_id = 0, updated_at = ? WHERE root_id = ?`, time.Now().Unix(), rootID); err != nil {
		return fmt.Errorf("detach root %d media items: %w", rootID, err)
	}
	return nil
}

// RecordHistoryDeletedFromIndex marks historyID as intentionally removed from media_items
// so subsequent DB reopen/v2 backfill passes never resurrect it.
func (d *DB) RecordHistoryDeletedFromIndex(ctx context.Context, historyID int64) error {
	if historyID <= 0 {
		return nil
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	_, err = sqlDB.ExecContext(
		ctx,
		`INSERT INTO deleted_history_index (history_id, deleted_at) VALUES (?, ?)
		 ON CONFLICT(history_id) DO UPDATE SET deleted_at = excluded.deleted_at`,
		historyID, time.Now().Unix(),
	)
	if err != nil {
		return fmt.Errorf("record deleted history index %d: %w", historyID, err)
	}
	return nil
}

// DeleteMediaItemsByHistoryID removes any media_items linked to historyID and marks historyID
// deleted from the index so it cannot resurrect on DB reopen.
func (d *DB) DeleteMediaItemsByHistoryID(ctx context.Context, historyID int64) error {
	if historyID <= 0 {
		return nil
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO deleted_history_index (history_id, deleted_at) VALUES (?, ?)
		 ON CONFLICT(history_id) DO UPDATE SET deleted_at = excluded.deleted_at`,
		historyID, time.Now().Unix(),
	); err != nil {
		return fmt.Errorf("record deleted history %d: %w", historyID, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM media_items WHERE history_id = ?`, historyID); err != nil {
		return fmt.Errorf("delete media items by history %d: %w", historyID, err)
	}
	return tx.Commit()
}

// PruneMissingRootItems deletes media_items under rootID whose item_key is absent from seenItemKeys,
// recording any linked history_id so removed items do not resurrect on DB reopen.
func (d *DB) PruneMissingRootItems(ctx context.Context, rootID int64, seenItemKeys map[string]struct{}) (int, error) {
	snapshot, err := d.RootScanSnapshot(ctx, rootID)
	if err != nil {
		return 0, err
	}
	return d.PruneRootScan(ctx, rootID, seenItemKeys, snapshot)
}

func (d *DB) PruneRootScan(ctx context.Context, rootID int64, seenItemKeys map[string]struct{}, snapshot map[int64]RootScanItem) (int, error) {
	if rootID <= 0 {
		return 0, nil
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return 0, err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `SELECT id, history_id, item_key, scan_revision, storage_scope, target_dir FROM media_items m
  WHERE root_id = ? AND NOT (m.nfo_xml <> '' AND EXISTS (
   SELECT 1 FROM media_assets a WHERE a.media_item_id=m.id AND a.kind='nfo'
    AND a.status IN ('pending_sync', 'failed', 'partial', 'cached_only')
  ))`, rootID)
	if err != nil {
		return 0, fmt.Errorf("query root media items %d: %w", rootID, err)
	}
	type staleItem struct {
		id        int64
		historyID int64
	}
	var toDelete []staleItem
	for rows.Next() {
		var id, histID, revision int64
		var key, storageScope, targetDir string
		if scanErr := rows.Scan(&id, &histID, &key, &revision, &storageScope, &targetDir); scanErr != nil {
			rows.Close()
			return 0, fmt.Errorf("scan root media item %d: %w", rootID, scanErr)
		}
		if d.IsMediaItemLocked(id) || d.IsMediaDirLocked(storageScope, targetDir) {
			continue
		}
		first, ok := snapshot[id]
		if !ok || first.Key != key || first.Revision != revision {
			continue
		}
		if _, ok := seenItemKeys[key]; !ok {
			toDelete = append(toDelete, staleItem{id: id, historyID: histID})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	now := time.Now().Unix()
	for _, st := range toDelete {
		if st.historyID > 0 {
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO deleted_history_index (history_id, deleted_at) VALUES (?, ?)
				 ON CONFLICT(history_id) DO UPDATE SET deleted_at = excluded.deleted_at`,
				st.historyID, now,
			); err != nil {
				return 0, fmt.Errorf("record pruned history %d: %w", st.historyID, err)
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM media_items WHERE id = ?`, st.id); err != nil {
			return 0, fmt.Errorf("delete missing root item %d: %w", st.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(toDelete), nil
}

// DeleteMediaItem permanently deletes a MediaItem and cascades to versions, files, assets, and actor links,
// recording its history_id so it never resurrects on DB reopen.
func (d *DB) DeleteMediaItem(ctx context.Context, id int64) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var historyID int64
	if err := tx.QueryRowContext(ctx, `SELECT history_id FROM media_items WHERE id = ?`, id).Scan(&historyID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return sql.ErrNoRows
		}
		return fmt.Errorf("lookup media item history %d: %w", id, err)
	}
	if historyID > 0 {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO deleted_history_index (history_id, deleted_at) VALUES (?, ?)
			 ON CONFLICT(history_id) DO UPDATE SET deleted_at = excluded.deleted_at`,
			historyID, time.Now().Unix(),
		); err != nil {
			return fmt.Errorf("record deleted history %d: %w", historyID, err)
		}
	}

	res, err := tx.ExecContext(ctx, `DELETE FROM media_items WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete media item %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

// ReconcileDeletedRootTracking removes DB rows (media_files, media_assets, and now-empty media_items)
// for files already deleted from disk during a partial/interrupted root deletion, keeping untouched items
// intact and updating library_roots item_count and total_bytes. Returns the remaining item count under rootID.
func (d *DB) ReconcileDeletedRootTracking(ctx context.Context, rootID int64, deletedFileIDs, deletedAssetIDs []int64) (int, error) {
	if rootID <= 0 || (len(deletedFileIDs) == 0 && len(deletedAssetIDs) == 0) {
		return 0, nil
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return 0, err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	affectedItems := make(map[int64]struct{})
	for _, fid := range deletedFileIDs {
		if fid <= 0 {
			continue
		}
		var itemID int64
		var kind, fileName string
		if qerr := tx.QueryRowContext(ctx, `SELECT media_item_id, kind, file_name FROM media_files WHERE id = ?`, fid).Scan(&itemID, &kind, &fileName); qerr == nil && itemID > 0 {
			affectedItems[itemID] = struct{}{}
			if strings.EqualFold(kind, "subtitle") && strings.TrimSpace(fileName) != "" {
				_, _ = tx.ExecContext(ctx, `DELETE FROM media_assets WHERE media_item_id = ? AND kind = 'subtitle' AND LOWER(asset_key) = LOWER(?)`, itemID, strings.TrimSpace(fileName))
			}
		}
		if _, derr := tx.ExecContext(ctx, `DELETE FROM media_files WHERE id = ?`, fid); derr != nil {
			return 0, fmt.Errorf("delete reconciled media_file %d: %w", fid, derr)
		}
	}

	for _, aid := range deletedAssetIDs {
		if aid <= 0 {
			continue
		}
		var itemID int64
		if qerr := tx.QueryRowContext(ctx, `SELECT media_item_id FROM media_assets WHERE id = ?`, aid).Scan(&itemID); qerr == nil && itemID > 0 {
			affectedItems[itemID] = struct{}{}
		}
		if _, derr := tx.ExecContext(ctx, `DELETE FROM media_assets WHERE id = ?`, aid); derr != nil {
			return 0, fmt.Errorf("delete reconciled media_asset %d: %w", aid, derr)
		}
	}

	now := time.Now().Unix()
	for itemID := range affectedItems {
		var remFiles, remPresentAssets int
		var remBytes int64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN kind IN ('video', 'strm') THEN size ELSE 0 END), 0) FROM media_files WHERE media_item_id = ?`, itemID).Scan(&remFiles, &remBytes); err != nil {
			return 0, err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_assets WHERE media_item_id = ? AND status = 'present'`, itemID).Scan(&remPresentAssets); err != nil {
			return 0, err
		}
		if remFiles == 0 && remPresentAssets == 0 {
			var historyID int64
			if err := tx.QueryRowContext(ctx, `SELECT history_id FROM media_items WHERE id = ? AND root_id = ?`, itemID, rootID).Scan(&historyID); err == nil {
				if historyID > 0 {
					if _, ierr := tx.ExecContext(
						ctx,
						`INSERT INTO deleted_history_index (history_id, deleted_at) VALUES (?, ?)
						 ON CONFLICT(history_id) DO UPDATE SET deleted_at = excluded.deleted_at`,
						historyID, now,
					); ierr != nil {
						return 0, fmt.Errorf("record reconciled history %d: %w", historyID, ierr)
					}
				}
				if _, derr := tx.ExecContext(ctx, `DELETE FROM media_items WHERE id = ? AND root_id = ?`, itemID, rootID); derr != nil {
					return 0, fmt.Errorf("delete empty media_item %d: %w", itemID, derr)
				}
			}
		} else {
			if _, uerr := tx.ExecContext(ctx, `UPDATE media_items SET file_size = ?, updated_at = ? WHERE id = ? AND root_id = ?`, remBytes, now, itemID, rootID); uerr != nil {
				return 0, fmt.Errorf("update remaining media_item size %d: %w", itemID, uerr)
			}
		}
	}

	var remainingCount int
	var remainingBytes int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(file_size), 0) FROM media_items WHERE root_id = ?`, rootID).Scan(&remainingCount, &remainingBytes); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE library_roots SET item_count = ?, total_bytes = ?, updated_at = ? WHERE id = ?`, remainingCount, remainingBytes, now, rootID); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return remainingCount, nil
}

// UpsertMediaVersion creates or updates a MediaVersion keyed by (media_item_id, version_key).
func (d *DB) UpsertMediaVersion(ctx context.Context, v *MediaVersion) error {
	if v == nil || v.MediaItemID <= 0 {
		return errors.New("media version requires positive media_item_id")
	}
	v.VersionKey = strings.TrimSpace(v.VersionKey)
	if v.VersionKey == "" {
		v.VersionKey = "default"
	}
	now := time.Now().Unix()

	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	err = sqlDB.QueryRowContext(
		ctx,
		`INSERT INTO media_versions (
			media_item_id, version_key, label, quality_tier, resolution, codec,
			has_subtitle, is_uncensored, is_primary, total_size, target_dir, fingerprint,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(media_item_id, version_key) DO UPDATE SET
			label = excluded.label,
			quality_tier = excluded.quality_tier,
			resolution = excluded.resolution,
			codec = excluded.codec,
			has_subtitle = excluded.has_subtitle,
			is_uncensored = excluded.is_uncensored,
			is_primary = excluded.is_primary,
			total_size = excluded.total_size,
			target_dir = excluded.target_dir,
			fingerprint = excluded.fingerprint,
			updated_at = excluded.updated_at
		RETURNING id, created_at, updated_at`,
		v.MediaItemID, v.VersionKey, strings.TrimSpace(v.Label), strings.TrimSpace(v.QualityTier),
		strings.TrimSpace(v.Resolution), strings.TrimSpace(v.Codec), boolToInt(v.HasSubtitle),
		boolToInt(v.IsUncensored), boolToInt(v.IsPrimary), v.TotalSize,
		strings.TrimSpace(v.TargetDir), strings.TrimSpace(v.Fingerprint), now, now,
	).Scan(&v.ID, &v.CreatedAt, &v.UpdatedAt)
	if err != nil {
		return fmt.Errorf("upsert media version: %w", err)
	}
	return nil
}

// ListMediaVersions returns all versions attached to mediaItemID.
func (d *DB) ListMediaVersions(ctx context.Context, mediaItemID int64) ([]MediaVersion, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT id, media_item_id, version_key, label, quality_tier, resolution, codec,
			has_subtitle, is_uncensored, is_primary, total_size, target_dir, fingerprint,
			created_at, updated_at
		FROM media_versions WHERE media_item_id = ? ORDER BY is_primary DESC, id ASC`,
		mediaItemID,
	)
	if err != nil {
		return nil, fmt.Errorf("list media versions: %w", err)
	}
	defer rows.Close()

	out := make([]MediaVersion, 0)
	for rows.Next() {
		var (
			v                                 MediaVersion
			hasSubInt, isUncenInt, primaryInt int
		)
		if err := rows.Scan(
			&v.ID, &v.MediaItemID, &v.VersionKey, &v.Label, &v.QualityTier, &v.Resolution, &v.Codec,
			&hasSubInt, &isUncenInt, &primaryInt, &v.TotalSize, &v.TargetDir, &v.Fingerprint,
			&v.CreatedAt, &v.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan media version: %w", err)
		}
		v.HasSubtitle = hasSubInt != 0
		v.IsUncensored = isUncenInt != 0
		v.IsPrimary = primaryInt != 0
		out = append(out, v)
	}
	return out, rows.Err()
}

// UpsertMediaFile inserts or updates a MediaFile keyed by FileKey.
func (d *DB) UpsertMediaFile(ctx context.Context, f *MediaFile) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()
	return upsertMediaFile(ctx, sqlDB, f)
}

func upsertMediaFile(ctx context.Context, sqlDB mediaWriter, f *MediaFile) error {
	if f == nil || f.MediaItemID <= 0 {
		return errors.New("media file requires positive media_item_id")
	}
	f.FileKey = strings.TrimSpace(f.FileKey)
	if f.FileKey == "" {
		f.FileKey = fmt.Sprintf("item:%d:file:%s", f.MediaItemID, strings.ToLower(strings.TrimSpace(f.FileName)))
	}
	if strings.TrimSpace(f.Kind) == "" {
		f.Kind = "video"
	}
	qJSON := strings.TrimSpace(f.QualityJSON)
	if qJSON == "" || !json.Valid([]byte(qJSON)) {
		qJSON = "{}"
	}
	now := time.Now().Unix()

	// Adopt an existing file row for the same (media_item_id, file_name) whose legacy file_key differs
	// (e.g. "item:<id>:file:<name>" from v1 migration vs "item:<id>:video:<name>" from ScanRoot).
	if cleanName := strings.TrimSpace(f.FileName); cleanName != "" {
		var existingID int64
		var existingKey string
		findErr := sqlDB.QueryRowContext(
			ctx,
			`SELECT id, file_key FROM media_files WHERE media_item_id = ? AND LOWER(file_name) = LOWER(?) LIMIT 1`,
			f.MediaItemID, cleanName,
		).Scan(&existingID, &existingKey)
		if findErr == nil && existingID > 0 && existingKey != f.FileKey {
			var conflictID int64
			if cerr := sqlDB.QueryRowContext(ctx, `SELECT id FROM media_files WHERE file_key = ?`, f.FileKey).Scan(&conflictID); cerr == sql.ErrNoRows {
				if _, uerr := sqlDB.ExecContext(ctx, `UPDATE media_files SET file_key = ? WHERE id = ?`, f.FileKey, existingID); uerr != nil {
					return fmt.Errorf("adopt media file key %q -> %q: %w", existingKey, f.FileKey, uerr)
				}
			}
		}
	}

	err := sqlDB.QueryRowContext(
		ctx,
		`INSERT INTO media_files (
			media_item_id, version_id, file_key, kind, file_name, file_path,
			storage_file_id, pick_code, size, mtime, part, lang, fingerprint, quality_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(file_key) DO UPDATE SET
			media_item_id = excluded.media_item_id,
			version_id = excluded.version_id,
			kind = excluded.kind,
			file_name = excluded.file_name,
			file_path = excluded.file_path,
			storage_file_id = excluded.storage_file_id,
			pick_code = CASE
				WHEN excluded.pick_code != '' THEN excluded.pick_code
				WHEN excluded.storage_file_id != '' AND excluded.storage_file_id != media_files.storage_file_id THEN ''
				ELSE media_files.pick_code
			END,
			size = excluded.size,
			mtime = excluded.mtime,
			part = excluded.part,
			lang = excluded.lang,
			fingerprint = excluded.fingerprint,
			quality_json = excluded.quality_json,
			updated_at = excluded.updated_at
		RETURNING id, created_at, updated_at`,
		f.MediaItemID, f.VersionID, f.FileKey, strings.ToLower(strings.TrimSpace(f.Kind)),
		strings.TrimSpace(f.FileName), strings.TrimSpace(f.FilePath), strings.TrimSpace(f.StorageFileID),
		strings.TrimSpace(f.PickCode), f.Size, f.Mtime, f.Part, strings.TrimSpace(f.Lang), strings.TrimSpace(f.Fingerprint), qJSON, now, now,
	).Scan(&f.ID, &f.CreatedAt, &f.UpdatedAt)
	if err != nil {
		return fmt.Errorf("upsert media file %q: %w", f.FileKey, err)
	}
	return nil
}

// ReplaceMediaFilesForItem atomically replaces all media_files attached to mediaItemID.
func (d *DB) ReplaceMediaFilesForItem(ctx context.Context, mediaItemID int64, files []MediaFile) error {
	if mediaItemID <= 0 {
		return errors.New("media_item_id must be positive")
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM media_files WHERE media_item_id = ?`, mediaItemID); err != nil {
		return fmt.Errorf("clear media files for item %d: %w", mediaItemID, err)
	}

	now := time.Now().Unix()
	for i := range files {
		f := &files[i]
		f.MediaItemID = mediaItemID
		kind := strings.ToLower(strings.TrimSpace(f.Kind))
		if kind == "" {
			kind = "video"
		}
		f.Kind = kind
		f.FileKey = strings.TrimSpace(f.FileKey)
		if f.FileKey == "" {
			keyKind := kind
			switch kind {
			case "strm":
				keyKind = "video"
			case "subtitle":
				keyKind = "sub"
			}
			f.FileKey = fmt.Sprintf("item:%d:%s:%s", mediaItemID, keyKind, strings.ToLower(strings.TrimSpace(f.FileName)))
		}
		qJSON := strings.TrimSpace(f.QualityJSON)
		if qJSON == "" || !json.Valid([]byte(qJSON)) {
			qJSON = "{}"
		}
		if err := tx.QueryRowContext(
			ctx,
			`INSERT INTO media_files (
				media_item_id, version_id, file_key, kind, file_name, file_path,
				storage_file_id, pick_code, size, mtime, part, lang, fingerprint, quality_json, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(file_key) DO UPDATE SET
				media_item_id = excluded.media_item_id,
				version_id = excluded.version_id,
				kind = excluded.kind,
				file_name = excluded.file_name,
				file_path = excluded.file_path,
				storage_file_id = excluded.storage_file_id,
				pick_code = CASE
					WHEN excluded.pick_code != '' THEN excluded.pick_code
					WHEN excluded.storage_file_id != '' AND excluded.storage_file_id != media_files.storage_file_id THEN ''
					ELSE media_files.pick_code
				END,
				size = excluded.size,
				mtime = excluded.mtime,
				part = excluded.part,
				lang = excluded.lang,
				fingerprint = excluded.fingerprint,
				quality_json = excluded.quality_json,
				updated_at = excluded.updated_at
			RETURNING id, created_at, updated_at`,
			f.MediaItemID, f.VersionID, f.FileKey, f.Kind,
			strings.TrimSpace(f.FileName), strings.TrimSpace(f.FilePath), strings.TrimSpace(f.StorageFileID),
			strings.TrimSpace(f.PickCode), f.Size, f.Mtime, f.Part, strings.TrimSpace(f.Lang), strings.TrimSpace(f.Fingerprint), qJSON, now, now,
		).Scan(&f.ID, &f.CreatedAt, &f.UpdatedAt); err != nil {
			return fmt.Errorf("insert replacement media file %q: %w", f.FileKey, err)
		}
	}
	return tx.Commit()
}

// PruneStaleMediaFiles deletes media_files (and orphaned subtitle media_assets) on mediaItemID whose file_key is not in keepFileKeys.
func (d *DB) PruneStaleMediaFiles(ctx context.Context, mediaItemID int64, keepFileKeys map[string]struct{}) error {
	if mediaItemID <= 0 {
		return nil
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := pruneStaleMediaFiles(ctx, tx, mediaItemID, keepFileKeys); err != nil {
		return err
	}
	return tx.Commit()
}

func pruneStaleMediaFiles(ctx context.Context, tx *sql.Tx, mediaItemID int64, keepFileKeys map[string]struct{}) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, file_key, kind, file_name FROM media_files WHERE media_item_id = ?`, mediaItemID)
	if err != nil {
		return fmt.Errorf("list media files for prune (%d): %w", mediaItemID, err)
	}
	var staleIDs []int64
	keptSubNames := map[string]struct{}{}
	for rows.Next() {
		var (
			id        int64
			fk, k, fn string
		)
		if scanErr := rows.Scan(&id, &fk, &k, &fn); scanErr != nil {
			rows.Close()
			return scanErr
		}
		if _, ok := keepFileKeys[fk]; !ok {
			staleIDs = append(staleIDs, id)
		} else if strings.EqualFold(k, "subtitle") && strings.TrimSpace(fn) != "" {
			keptSubNames[strings.ToLower(strings.TrimSpace(fn))] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, sid := range staleIDs {
		if _, err := tx.ExecContext(ctx, `DELETE FROM media_files WHERE id = ?`, sid); err != nil {
			return fmt.Errorf("delete stale media file %d: %w", sid, err)
		}
	}

	aRows, err := tx.QueryContext(ctx, `SELECT id, asset_key FROM media_assets WHERE media_item_id = ? AND kind = 'subtitle' AND status != 'missing'`, mediaItemID)
	if err != nil {
		return fmt.Errorf("list subtitle assets for prune (%d): %w", mediaItemID, err)
	}
	var staleAssetIDs []int64
	for aRows.Next() {
		var id int64
		var ak string
		if scanErr := aRows.Scan(&id, &ak); scanErr != nil {
			aRows.Close()
			return scanErr
		}
		normKey := strings.ToLower(strings.TrimSpace(ak))
		if normKey == "" || normKey == "subtitle" {
			continue
		}
		subFileKey := fmt.Sprintf("item:%d:sub:%s", mediaItemID, normKey)
		_, keptByFileKey := keepFileKeys[subFileKey]
		_, keptByName := keptSubNames[normKey]
		if !keptByFileKey && !keptByName {
			staleAssetIDs = append(staleAssetIDs, id)
		}
	}
	if err := aRows.Err(); err != nil {
		aRows.Close()
		return err
	}
	aRows.Close()

	for _, aid := range staleAssetIDs {
		if _, err := tx.ExecContext(ctx, `DELETE FROM media_assets WHERE id = ?`, aid); err != nil {
			return fmt.Errorf("delete stale subtitle asset %d: %w", aid, err)
		}
	}
	return nil
}

// DeleteMediaFile removes a media_files row by ID, cleans up matching subtitle assets when applicable,
// recomputes the parent media_item's file_size, and refreshes its library_root stats if root_id > 0.
func (d *DB) DeleteMediaFile(ctx context.Context, fileID int64) error {
	if fileID <= 0 {
		return sql.ErrNoRows
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var (
		mediaItemID int64
		kind        string
		fileName    string
	)
	if err := tx.QueryRowContext(
		ctx,
		`SELECT media_item_id, kind, file_name FROM media_files WHERE id = ?`,
		fileID,
	).Scan(&mediaItemID, &kind, &fileName); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return sql.ErrNoRows
		}
		return fmt.Errorf("lookup media file %d: %w", fileID, err)
	}

	if strings.EqualFold(kind, "subtitle") && strings.TrimSpace(fileName) != "" {
		if _, err := tx.ExecContext(
			ctx,
			`DELETE FROM media_assets WHERE media_item_id = ? AND kind = 'subtitle' AND LOWER(asset_key) = LOWER(?)`,
			mediaItemID, strings.TrimSpace(fileName),
		); err != nil {
			return fmt.Errorf("delete subtitle asset for media file %d: %w", fileID, err)
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM media_files WHERE id = ?`, fileID); err != nil {
		return fmt.Errorf("delete media file %d: %w", fileID, err)
	}

	var (
		videoCount int
		videoBytes int64
		totalBytes int64
	)
	if err := tx.QueryRowContext(
		ctx,
		`SELECT
			COALESCE(SUM(CASE WHEN kind IN ('video', 'strm') THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN kind IN ('video', 'strm') THEN size ELSE 0 END), 0),
			COALESCE(SUM(size), 0)
		FROM media_files WHERE media_item_id = ?`,
		mediaItemID,
	).Scan(&videoCount, &videoBytes, &totalBytes); err != nil {
		return fmt.Errorf("recompute media item %d file size: %w", mediaItemID, err)
	}
	newSize := totalBytes
	if videoCount > 0 {
		newSize = videoBytes
	}

	now := time.Now().Unix()
	if _, err := tx.ExecContext(
		ctx,
		`UPDATE media_items SET file_size = ?, updated_at = ? WHERE id = ?`,
		newSize, now, mediaItemID,
	); err != nil {
		return fmt.Errorf("update media item %d file size: %w", mediaItemID, err)
	}

	var rootID int64
	if err := tx.QueryRowContext(ctx, `SELECT root_id FROM media_items WHERE id = ?`, mediaItemID).Scan(&rootID); err == nil && rootID > 0 {
		if err := refreshLibraryRootStats(ctx, tx, rootID, now); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// ListMediaFiles returns all files attached to mediaItemID.
func (d *DB) ListMediaFiles(ctx context.Context, mediaItemID int64) ([]MediaFile, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT id, media_item_id, version_id, file_key, kind, file_name, file_path,
			storage_file_id, pick_code, size, mtime, part, lang, fingerprint, quality_json, created_at, updated_at
		FROM media_files WHERE media_item_id = ? ORDER BY kind ASC, part ASC, id ASC`,
		mediaItemID,
	)
	if err != nil {
		return nil, fmt.Errorf("list media files: %w", err)
	}
	defer rows.Close()

	out := make([]MediaFile, 0)
	for rows.Next() {
		var f MediaFile
		if err := rows.Scan(
			&f.ID, &f.MediaItemID, &f.VersionID, &f.FileKey, &f.Kind, &f.FileName, &f.FilePath,
			&f.StorageFileID, &f.PickCode, &f.Size, &f.Mtime, &f.Part, &f.Lang, &f.Fingerprint, &f.QualityJSON,
			&f.CreatedAt, &f.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan media file: %w", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// UpsertMediaAsset creates or updates a MediaAsset keyed by (media_item_id, kind, asset_key).
func (d *DB) UpsertMediaAsset(ctx context.Context, a *MediaAsset) error {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return err
	}
	defer d.connMu.RUnlock()
	return upsertMediaAsset(ctx, sqlDB, a)
}

func upsertMediaAsset(ctx context.Context, sqlDB mediaWriter, a *MediaAsset) error {
	if a == nil || a.MediaItemID <= 0 {
		return errors.New("media asset requires positive media_item_id")
	}
	a.Kind = strings.ToLower(strings.TrimSpace(a.Kind))
	if a.Kind == "" {
		return errors.New("media asset kind is required")
	}
	a.AssetKey = strings.TrimSpace(a.AssetKey)
	if a.AssetKey == "" {
		a.AssetKey = a.Kind
	}
	a.Status = strings.ToLower(strings.TrimSpace(a.Status))
	if a.Status == "" {
		a.Status = "present"
	}
	now := time.Now().Unix()

	err := sqlDB.QueryRowContext(
		ctx,
		`INSERT INTO media_assets (
			media_item_id, kind, asset_key, source_url, local_path, cloud_file_id,
			cache_file, width, height, size, mtime, fingerprint, status, provider, error_msg, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(media_item_id, kind, asset_key) DO UPDATE SET
			source_url = excluded.source_url,
			local_path = excluded.local_path,
			cloud_file_id = excluded.cloud_file_id,
			cache_file = excluded.cache_file,
			width = excluded.width,
			height = excluded.height,
			size = excluded.size,
			mtime = excluded.mtime,
			fingerprint = excluded.fingerprint,
			status = excluded.status,
			provider = excluded.provider,
			error_msg = excluded.error_msg,
			updated_at = excluded.updated_at
		RETURNING id, updated_at`,
		a.MediaItemID, a.Kind, a.AssetKey, strings.TrimSpace(a.SourceURL), strings.TrimSpace(a.LocalPath),
		strings.TrimSpace(a.CloudFileID), strings.TrimSpace(a.CacheFile), a.Width, a.Height, a.Size,
		a.Mtime, strings.TrimSpace(a.Fingerprint), a.Status, strings.TrimSpace(a.Provider), strings.TrimSpace(a.ErrorMsg), now,
	).Scan(&a.ID, &a.UpdatedAt)
	if err != nil {
		return fmt.Errorf("upsert media asset: %w", err)
	}
	return nil
}

// ListMediaAssets returns all assets recorded for mediaItemID.
func (d *DB) ListMediaAssets(ctx context.Context, mediaItemID int64) ([]MediaAsset, error) {
	sqlDB, err := d.rlockDB()
	if err != nil {
		return nil, err
	}
	defer d.connMu.RUnlock()

	rows, err := sqlDB.QueryContext(
		ctx,
		`SELECT id, media_item_id, kind, asset_key, source_url, local_path, cloud_file_id,
			cache_file, width, height, size, mtime, fingerprint, status, provider, error_msg, updated_at
		FROM media_assets WHERE media_item_id = ? ORDER BY kind ASC, asset_key ASC, id ASC`,
		mediaItemID,
	)
	if err != nil {
		return nil, fmt.Errorf("list media assets: %w", err)
	}
	defer rows.Close()

	out := make([]MediaAsset, 0)
	for rows.Next() {
		var a MediaAsset
		if err := rows.Scan(
			&a.ID, &a.MediaItemID, &a.Kind, &a.AssetKey, &a.SourceURL, &a.LocalPath,
			&a.CloudFileID, &a.CacheFile, &a.Width, &a.Height, &a.Size, &a.Mtime, &a.Fingerprint, &a.Status,
			&a.Provider, &a.ErrorMsg, &a.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan media asset: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// CountMediaAssetReferences returns how many other media_items (id != excludeMediaItemID) reference localPath
// via media_assets or media_files within a compatible storage_scope.
func (d *DB) CountMediaAssetReferences(ctx context.Context, localPath string, excludeMediaItemID int64) (int, error) {
	normPath := strings.ToLower(normalizeMigrationPath(localPath))
	if normPath == "" {
		return 0, nil
	}
	sqlDB, err := d.rlockDB()
	if err != nil {
		return 0, err
	}
	defer d.connMu.RUnlock()

	var excludeScope string
	if excludeMediaItemID > 0 {
		_ = sqlDB.QueryRowContext(ctx, `SELECT storage_scope FROM media_items WHERE id = ?`, excludeMediaItemID).Scan(&excludeScope)
		excludeScope = NormalizeStorageScope(excludeScope)
	}
	scopeJoin := ""
	var args []any
	if excludeScope != "" {
		scopeJoin = ` AND (m.storage_scope = '' OR m.storage_scope = ?)`
		args = []any{excludeMediaItemID, normPath, normPath, excludeScope, excludeMediaItemID, normPath, excludeScope}
	} else {
		args = []any{excludeMediaItemID, normPath, normPath, excludeMediaItemID, normPath}
	}

	var cnt int
	err = sqlDB.QueryRowContext(
		ctx,
		`SELECT COUNT(DISTINCT media_item_id) FROM (
			SELECT ma.media_item_id AS media_item_id
			FROM media_assets ma
			JOIN media_items m ON m.id = ma.media_item_id
			WHERE ma.media_item_id != ? AND ma.status != 'missing'
			  AND (
				LOWER(REPLACE(TRIM(ma.local_path), '\', '/')) = ? OR
				(ma.cloud_file_id != '' AND LOWER(REPLACE(TRIM(ma.cloud_file_id), '\', '/')) = ?)
			  )`+scopeJoin+`
			UNION
			SELECT mf.media_item_id AS media_item_id
			FROM media_files mf
			JOIN media_items m ON m.id = mf.media_item_id
			WHERE mf.media_item_id != ?
			  AND LOWER(REPLACE(TRIM(mf.file_path), '\', '/')) = ?`+scopeJoin+`
		)`,
		args...,
	).Scan(&cnt)
	if err != nil {
		return 0, fmt.Errorf("count media asset references %q: %w", localPath, err)
	}
	return cnt, nil
}

// GetMissingAssetsSummary returns counts of media items missing each standard asset kind for backfill dashboards.
func (d *DB) GetMissingAssetsSummary(ctx context.Context, rootID int64, categoryID string) (MissingAssetSummary, error) {
	kinds := []string{"poster", "thumb", "fanart", "extrafanart", "trailer", "nfo", "subtitle"}
	sum := MissingAssetSummary{
		MissingByKind: make(map[string]int, len(kinds)),
	}
	for _, k := range kinds {
		sum.MissingByKind[k] = 0
	}

	clauses := make([]string, 0, 2)
	args := make([]any, 0, 2)
	if rootID > 0 {
		clauses = append(clauses, `m.root_id = ?`)
		args = append(args, rootID)
	}
	if c := strings.ToLower(strings.TrimSpace(categoryID)); c != "" {
		clauses = append(clauses, `m.category_id = ?`)
		args = append(args, c)
	}
	whereSQL := ""
	if len(clauses) > 0 {
		whereSQL = "WHERE " + strings.Join(clauses, " AND ")
	}

	sqlDB, err := d.rlockDB()
	if err != nil {
		return sum, err
	}
	defer d.connMu.RUnlock()

	tx, err := sqlDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return sum, err
	}
	defer tx.Rollback()

	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_items m `+whereSQL, args...).Scan(&sum.TotalItems); err != nil {
		return sum, fmt.Errorf("count items for missing assets summary: %w", err)
	}
	if sum.TotalItems == 0 {
		return sum, nil
	}

	// Count present items per kind in one query.
	presentMap := make(map[string]int, len(kinds))
	rows, err := tx.QueryContext(
		ctx,
		`SELECT LOWER(ma.kind), COUNT(DISTINCT m.id)
		FROM media_items m
		JOIN media_assets ma ON ma.media_item_id = m.id AND ma.status = 'present'
		`+whereSQL+`
		GROUP BY LOWER(ma.kind)`,
		args...,
	)
	if err != nil {
		return sum, fmt.Errorf("query present asset counts: %w", err)
	}
	for rows.Next() {
		var kind string
		var cnt int
		if err := rows.Scan(&kind, &cnt); err != nil {
			rows.Close()
			return sum, err
		}
		presentMap[kind] = cnt
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return sum, err
	}
	rows.Close()

	for _, k := range kinds {
		missing := sum.TotalItems - presentMap[k]
		if missing < 0 {
			missing = 0
		}
		sum.MissingByKind[k] = missing
	}

	coreClause := `(
		NOT EXISTS (SELECT 1 FROM media_assets ma WHERE ma.media_item_id = m.id AND ma.kind = 'poster' AND ma.status = 'present') OR
		NOT EXISTS (SELECT 1 FROM media_assets ma WHERE ma.media_item_id = m.id AND ma.kind = 'fanart' AND ma.status = 'present') OR
		NOT EXISTS (SELECT 1 FROM media_assets ma WHERE ma.media_item_id = m.id AND ma.kind = 'nfo' AND ma.status = 'present')
	)`
	coreWhere := "WHERE " + coreClause
	if len(clauses) > 0 {
		coreWhere = whereSQL + " AND " + coreClause
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_items m `+coreWhere, args...).Scan(&sum.ItemsMissingCore); err != nil {
		return sum, fmt.Errorf("count core missing items: %w", err)
	}
	return sum, nil
}

func scanMediaItemRow(s rowScanner) (MediaItem, error) {
	var (
		it                                             MediaItem
		genresJSON, tagsJSON, actorsJSON, userTagsJSON string
		lockedJSON                                     string
		hasSubInt, isUncenInt, isVRInt, isHDRInt       int
	)
	err := s.Scan(
		&it.ID, &it.HistoryID, &it.RootID, &it.ItemKey, &it.CategoryID, &it.Number, &it.OriginalNumber,
		&it.Title, &it.OriginalTitle, &it.TranslatedTitle, &it.Summary, &it.OriginalSummary, &it.TranslatedSummary,
		&it.Provider, &it.ProviderID, &it.Homepage, &it.ReleaseDate, &it.Year, &it.Runtime,
		&it.Director, &it.Maker, &it.Label, &it.Series, &genresJSON, &tagsJSON, &actorsJSON,
		&it.UserRating, &userTagsJSON, &it.Suffix, &it.QualityTier, &hasSubInt,
		&isUncenInt, &isVRInt, &isHDRInt, &it.TargetDir, &it.TargetDirID, &it.PrimaryFileID,
		&it.FileSize, &it.NFOXML, &it.NFOUpdatedAt, &lockedJSON, &it.FieldTracesJSON,
		&it.EmbyItemID, &it.EmbyStatus, &it.LinkStatus, &it.StorageScope, &it.IngestedAt, &it.CreatedAt, &it.UpdatedAt, &it.ScanRevision, &it.Revision,
	)
	if err != nil {
		return it, err
	}
	it.Genres = unmarshalStringSlice(genresJSON)
	it.Tags = unmarshalStringSlice(tagsJSON)
	it.Actors = unmarshalStringSlice(actorsJSON)
	it.UserTags = unmarshalStringSlice(userTagsJSON)
	it.LockedFields = unmarshalStringSlice(lockedJSON)
	it.HasSubtitle = hasSubInt != 0
	it.IsUncensored = isUncenInt != 0
	it.IsVR = isVRInt != 0
	it.IsHDR = isHDRInt != 0
	return it, nil
}
