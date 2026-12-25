package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/nfo"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

const (
	maxScanDepth     = 6
	maxScanNFOSize   = 2 << 20
	scanMetaKVPrefix = "lib_item_scan:"
)

// RootInput describes parameters to create or update a library root.
type RootInput struct {
	Name             string `json:"name"`
	CategoryID       string `json:"category_id"`
	Backend          string `json:"backend"`
	RootKind         string `json:"root_kind"` // library | inbox | mixed
	RootPath         string `json:"root_path"`
	OrganizeMode     string `json:"organize_mode"`
	WatchEnabled     bool   `json:"watch_enabled"`
	WatchIntervalSec int    `json:"watch_interval_sec"`
}

// RemoveRootOptions controls root removal.
// DeleteFiles MUST be accompanied by Confirm=true and matching confirm metadata;
// otherwise ErrConfirmRequired or ErrConfirmStale is returned.
type RemoveRootOptions struct {
	DeleteIndexItems       bool   `json:"delete_index_items"`
	DeleteFiles            bool   `json:"delete_files"`
	Confirm                bool   `json:"confirm"`
	ConfirmStorageScope    string `json:"confirm_storage_scope,omitempty"`
	ConfirmRootPath        string `json:"confirm_root_path,omitempty"`
	ConfirmManifestVersion string `json:"confirm_manifest_version,omitempty"`
}

// RemoveRootPreview captures a point-in-time manifest and op budget estimate for deleting a root's tracked files.
type RemoveRootPreview struct {
	RootID                 int64  `json:"root_id"`
	RootName               string `json:"root_name"`
	Backend                string `json:"backend"`
	ConfirmStorageScope    string `json:"confirm_storage_scope"`
	ConfirmRootPath        string `json:"confirm_root_path"`
	ConfirmManifestVersion string `json:"confirm_manifest_version"`
	ItemCount              int    `json:"item_count"`
	TrackedFileCount       int    `json:"tracked_file_count"`
	CandidateDirCount      int    `json:"candidate_dir_count"`
	OpsNeeded              int    `json:"ops_needed"`
	MaxOpsPerRun           int    `json:"max_ops_per_run"`
	ExceedsBudget          bool   `json:"exceeds_budget"`
}

// RemoveRootResult reports progress of a tracked root file deletion run.
type RemoveRootResult struct {
	RootID         int64 `json:"root_id"`
	DeletedFiles   int   `json:"deleted_files"`
	RemainingFiles int   `json:"remaining_files"`
	RemainingItems int   `json:"remaining_items"`
	RootRemoved    bool  `json:"root_removed"`
}

// RemoveRootPartialError describes a root deletion that stopped mid-run after reconciling already-deleted items.
type RemoveRootPartialError struct {
	Result RemoveRootResult
	Cause  error
}

func (e *RemoveRootPartialError) Error() string {
	return fmt.Sprintf("已删除 %d 个文件，剩余 %d 个文件（%d 条索引）未完成: %v", e.Result.DeletedFiles, e.Result.RemainingFiles, e.Result.RemainingItems, e.Cause)
}

func (e *RemoveRootPartialError) Unwrap() error {
	return e.Cause
}

// ItemScanMeta tracks incremental scanning timestamps per indexed item.
type ItemScanMeta struct {
	FirstSeenAt      int64  `json:"first_seen_at"`
	SourceMtime      int64  `json:"source_mtime"`
	LastScannedAt    int64  `json:"last_scanned_at"`
	ListingSignature string `json:"listing_signature,omitempty"`
}

// ScanOptions binds a manual migration acknowledgement to the displayed root.
type ScanOptions struct {
	ConfirmStorageScope string `json:"confirm_storage_scope,omitempty"`
	ConfirmRootPath     string `json:"confirm_root_path,omitempty"`
}

// ScanResult summarizes an incremental root scan run.
type ScanResult struct {
	RootID           int64        `json:"root_id"`
	ScannedAt        int64        `json:"scanned_at"`
	DiscoveredDirs   int          `json:"discovered_dirs"`
	CreatedItems     int          `json:"created_items"`
	UpdatedItems     int          `json:"updated_items"`
	SkippedUnchanged int          `json:"skipped_unchanged"`
	Offline          bool         `json:"offline"`
	OfflineReason    string       `json:"offline_reason,omitempty"`
	TotalItems       int          `json:"total_items"`
	TotalBytes       int64        `json:"total_bytes"`
	Errors           []string     `json:"errors,omitempty"`
	ClaimRequired    *ScanOptions `json:"claim_required,omitempty"`
}

// ListRoots returns configured library roots optionally filtered by categoryID and backend.
func (s *Service) ListRoots(ctx context.Context, categoryID, backend string) ([]db.LibraryRoot, error) {
	return s.db.ListLibraryRoots(ctx, categoryID, backend)
}

// GetRoot returns a single library root by ID.
func (s *Service) GetRoot(ctx context.Context, id int64) (*db.LibraryRoot, error) {
	return s.getRoot(ctx, id)
}

// AddRoot registers a new library/inbox root in SQLite.
func (s *Service) AddRoot(ctx context.Context, in RootInput) (*db.LibraryRoot, error) {
	backend := strings.ToLower(strings.TrimSpace(in.Backend))
	if backend == "" {
		cfg, err := s.loadConfig(ctx)
		if err == nil && strings.TrimSpace(cfg.Backend) != "" {
			backend = strings.ToLower(strings.TrimSpace(cfg.Backend))
		}
	}
	if backend == "" {
		return nil, fmt.Errorf("%w: backend is required", ErrInvalidArgument)
	}
	rp := strings.TrimSpace(in.RootPath)
	if rp == "" {
		return nil, fmt.Errorf("%w: root_path is required", ErrInvalidArgument)
	}
	watchInterval := in.WatchIntervalSec
	if in.WatchEnabled || watchInterval > 0 {
		watchInterval = normalizeWatchIntervalSec(backend, watchInterval)
	}
	r := &db.LibraryRoot{
		Name:             strings.TrimSpace(in.Name),
		CategoryID:       strings.ToLower(strings.TrimSpace(in.CategoryID)),
		Backend:          backend,
		RootKind:         strings.ToLower(strings.TrimSpace(in.RootKind)),
		RootPath:         rp,
		OrganizeMode:     strings.ToLower(strings.TrimSpace(in.OrganizeMode)),
		Status:           "online",
		WatchEnabled:     in.WatchEnabled,
		WatchIntervalSec: watchInterval,
	}
	if cfg, err := s.loadConfig(ctx); err == nil {
		r.StorageScope = s.storageScopeForRoot(cfg, r, nil)
	}
	if err := s.db.UpsertLibraryRoot(ctx, r); err != nil {
		return nil, err
	}
	return r, nil
}

// UpdateRoot updates an existing library root's mutable settings (name, category, kind, mode, watch).
// When RootPath, Backend, or RootKind changes, existing items are detached (root_id=0) and scan state is reset.
func (s *Service) UpdateRoot(ctx context.Context, id int64, in RootInput) (*db.LibraryRoot, error) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	cancel, busy := s.scanning[id]
	if busy && cancel == nil {
		return nil, ErrBusy
	}
	cur, err := s.getRoot(ctx, id)
	if err != nil {
		return nil, err
	}
	oldBackend := cur.Backend
	oldKind := cur.RootKind
	oldPath := cleanSlash(cur.RootPath)

	if strings.TrimSpace(in.Name) != "" {
		cur.Name = strings.TrimSpace(in.Name)
	}
	if strings.TrimSpace(in.CategoryID) != "" {
		cur.CategoryID = strings.ToLower(strings.TrimSpace(in.CategoryID))
	}
	if strings.TrimSpace(in.RootKind) != "" {
		cur.RootKind = strings.ToLower(strings.TrimSpace(in.RootKind))
	}
	if strings.TrimSpace(in.OrganizeMode) != "" {
		cur.OrganizeMode = strings.ToLower(strings.TrimSpace(in.OrganizeMode))
	}
	if strings.TrimSpace(in.Backend) != "" {
		cur.Backend = strings.ToLower(strings.TrimSpace(in.Backend))
	}
	if strings.TrimSpace(in.RootPath) != "" {
		cur.RootPath = strings.TrimSpace(in.RootPath)
	}
	cur.WatchEnabled = in.WatchEnabled
	watchInterval := in.WatchIntervalSec
	if cur.WatchEnabled || watchInterval > 0 {
		watchInterval = normalizeWatchIntervalSec(cur.Backend, watchInterval)
	}
	cur.WatchIntervalSec = watchInterval

	newPath := cleanSlash(cur.RootPath)
	pathOrBackendChanged := !strings.EqualFold(oldBackend, cur.Backend) ||
		!strings.EqualFold(oldKind, cur.RootKind) ||
		oldPath != newPath
	if pathOrBackendChanged {
		cur.LastScannedAt = 0
		cur.ItemCount = 0
		cur.TotalBytes = 0
		cur.Status = "online"
		cur.OfflineReason = ""
		cfg, err := s.loadConfig(ctx)
		if err != nil {
			return nil, err
		}
		cur.StorageScope = s.storageScopeForRoot(cfg, cur, nil)
	}
	if err := s.db.UpsertLibraryRoot(ctx, cur); err != nil {
		return nil, err
	}
	if cancel != nil {
		cancel()
	}
	s.schedMu.Lock()
	delete(s.schedLastAttempt, id)
	s.schedMu.Unlock()
	return cur, nil
}

// RemoveRoot removes a library root from the index.
// When deleteFiles is false, cloud/local files are NEVER touched.
// When deleteFiles is true, confirm MUST also be true (otherwise ErrConfirmRequired is returned).
func (s *Service) RemoveRoot(ctx context.Context, id int64, deleteFiles bool, confirm bool) error {
	return s.RemoveRootWithOptions(ctx, id, RemoveRootOptions{
		DeleteIndexItems: deleteFiles,
		DeleteFiles:      deleteFiles,
		Confirm:          confirm,
	})
}

// A destructive operation owns its root until its filesystem and database work finish.
func (s *Service) reserveRoot(id int64, cancel context.CancelFunc) (func(), error) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if _, busy := s.scanning[id]; busy {
		return nil, fmt.Errorf("%w: root %d is busy", ErrBusy, id)
	}
	s.scanning[id] = cancel
	return func() {
		s.scanMu.Lock()
		delete(s.scanning, id)
		s.scanMu.Unlock()
	}, nil
}

// PrepareRemoveRoot computes the live confirmation token, deterministic manifest SHA-256,
// and required storage operation count before deleting a root's tracked files.
func (s *Service) PrepareRemoveRoot(ctx context.Context, id int64) (*RemoveRootPreview, error) {
	release, err := s.reserveRoot(id, nil)
	if err != nil {
		return nil, err
	}
	defer release()

	root, err := s.getRoot(ctx, id)
	if err != nil {
		return nil, err
	}
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return nil, err
	}
	plan, err := s.buildRootDeletePlan(ctx, cfg, root)
	if err != nil {
		return nil, err
	}
	return &plan.preview, nil
}

// RemoveRootWithOptions provides granular control over detaching vs deleting index items and underlying files.
func (s *Service) RemoveRootWithOptions(ctx context.Context, id int64, opts RemoveRootOptions) error {
	if opts.DeleteFiles && !opts.Confirm {
		return ErrConfirmRequired
	}
	release, err := s.reserveRoot(id, nil)
	if err != nil {
		return err
	}
	defer release()
	root, err := s.getRoot(ctx, id)
	if err != nil {
		return err
	}
	if opts.DeleteFiles {
		cfg, err := s.loadConfig(ctx)
		if err != nil {
			return err
		}
		plan, err := s.buildRootDeletePlan(ctx, cfg, root)
		if err != nil {
			return err
		}
		if strings.TrimSpace(opts.ConfirmStorageScope) == "" ||
			strings.TrimSpace(opts.ConfirmRootPath) == "" ||
			strings.TrimSpace(opts.ConfirmManifestVersion) == "" {
			return fmt.Errorf("%w: 请先获取删除预览并确认存储实例、目录路径与文件清单版本", ErrConfirmStale)
		}
		if db.NormalizeStorageScope(opts.ConfirmStorageScope) != plan.preview.ConfirmStorageScope ||
			cleanSlash(opts.ConfirmRootPath) != cleanSlash(plan.preview.ConfirmRootPath) ||
			strings.TrimSpace(opts.ConfirmManifestVersion) != plan.preview.ConfirmManifestVersion {
			return fmt.Errorf("%w: 媒体库路径、存储实例或文件清单已变更，请重新核对后删除", ErrConfirmStale)
		}
		if err := s.executeRootDeletePlan(ctx, cfg, root, plan); err != nil {
			return err
		}
		opts.DeleteIndexItems = true
	}
	return s.db.DeleteLibraryRoot(ctx, id, opts.DeleteIndexItems)
}

type recycleMatcher struct {
	segExcludes map[string]bool
	absExcludes []string
	activePaths []string
}

func newRecycleMatcher(ctx context.Context, d *db.DB, cfg config.AppConfig, rootPath string) *recycleMatcher {
	m := &recycleMatcher{
		segExcludes: map[string]bool{".kurakeep_recycle": true},
	}
	rec := cleanSlash(cfg.Replacement.RecycleDir)
	if rec != "" {
		if !strings.Contains(rec, "/") && filepath.VolumeName(rec) == "" {
			m.segExcludes[strings.ToLower(rec)] = true
		} else {
			trimmed := strings.ToLower(strings.TrimRight(rec, "/"))
			if trimmed != "" {
				m.absExcludes = append(m.absExcludes, trimmed)
			}
			if rootPath != "" && !strings.HasPrefix(rec, "/") && filepath.VolumeName(rec) == "" {
				joined := strings.ToLower(strings.TrimRight(joinSlash(rootPath, rec), "/"))
				if joined != "" {
					m.absExcludes = append(m.absExcludes, joined)
				}
			}
		}
	}
	if d != nil {
		if paths, err := d.ListActiveRecyclePaths(ctx); err == nil {
			for _, ap := range paths {
				nap := strings.ToLower(strings.TrimRight(cleanSlash(ap), "/"))
				if nap != "" {
					m.activePaths = append(m.activePaths, nap)
				}
			}
		}
	}
	return m
}

func (m *recycleMatcher) hasExcludedSegment(rawPath string) bool {
	if m == nil {
		return false
	}
	s := strings.ReplaceAll(strings.TrimSpace(rawPath), `\`, "/")
	for _, seg := range strings.Split(s, "/") {
		ls := strings.ToLower(strings.TrimSpace(seg))
		if ls == "" {
			continue
		}
		if m.segExcludes[ls] {
			return true
		}
	}
	return false
}

func (m *recycleMatcher) matchesPrefixOrExact(candidate string, list []string) bool {
	nc := strings.ToLower(strings.TrimRight(cleanSlash(candidate), "/"))
	if nc == "" {
		return false
	}
	for _, item := range list {
		if item == "" {
			continue
		}
		if nc == item || strings.HasPrefix(nc, item+"/") {
			return true
		}
	}
	return false
}

func (m *recycleMatcher) isExcludedDir(dirPath, dirID string) bool {
	if m == nil {
		return false
	}
	for _, cand := range []string{dirPath, dirID} {
		if cand == "" {
			continue
		}
		if storage.HasVirtualSearchPathSegment(cand) {
			return true
		}
		s := strings.ReplaceAll(strings.TrimSpace(cand), `\`, "/")
		for _, seg := range strings.Split(s, "/") {
			ls := strings.ToLower(strings.TrimSpace(seg))
			if ls != "" && (strings.HasPrefix(ls, ".kk_") || m.segExcludes[ls]) {
				return true
			}
		}
		if m.matchesPrefixOrExact(cand, m.absExcludes) || m.matchesPrefixOrExact(cand, m.activePaths) {
			return true
		}
	}
	return false
}

func (m *recycleMatcher) isExcludedFile(filePath, fileID string) bool {
	if m == nil {
		return false
	}
	for _, cand := range []string{filePath, fileID} {
		if cand == "" {
			continue
		}
		if storage.HasVirtualSearchPathSegment(cand) {
			return true
		}
		if m.hasExcludedSegment(cand) {
			return true
		}
		if m.matchesPrefixOrExact(cand, m.absExcludes) || m.matchesPrefixOrExact(cand, m.activePaths) {
			return true
		}
	}
	return false
}

func relInsideRoot(rootPath, candidate string, matcher *recycleMatcher) (string, bool) {
	rp := cleanSlash(rootPath)
	cp := cleanSlash(candidate)
	if rp == "" || cp == "" {
		return "", false
	}
	for _, seg := range strings.Split(cp, "/") {
		if seg == ".." {
			return "", false
		}
	}
	var rel string
	if rp == "/" {
		if !strings.HasPrefix(cp, "/") || cp == "/" {
			return "", false
		}
		rel = strings.TrimPrefix(cp, "/")
	} else {
		trimmedRoot := strings.TrimRight(rp, "/")
		if strings.EqualFold(cp, trimmedRoot) {
			return "", false
		}
		if !isSameOrSubPath(cp, trimmedRoot) {
			return "", false
		}
		rel = cp[len(trimmedRoot)+1:]
	}
	rel = strings.Trim(rel, "/")
	if rel == "" {
		return "", false
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." || isRecycleSegment(seg) {
			return "", false
		}
	}
	if matcher != nil && (matcher.isExcludedFile(cp, "") || matcher.isExcludedFile(rel, "")) {
		return "", false
	}
	return rel, true
}

func isRecycleSegment(seg string) bool {
	s := strings.ToLower(strings.TrimSpace(seg))
	return s == ".kurakeep_recycle"
}

func isRecyclePathID(id string, matcher *recycleMatcher) bool {
	s := strings.ReplaceAll(strings.TrimSpace(id), `\`, "/")
	for _, seg := range strings.Split(s, "/") {
		if isRecycleSegment(seg) {
			return true
		}
	}
	if matcher != nil && matcher.isExcludedFile(id, id) {
		return true
	}
	return false
}

type trackedDeleteTarget struct {
	parentID string
	relPath  string
	expected fileIdentity
	fileIDs  []int64
	assetIDs []int64
}

type rootDeletePlan struct {
	client       storage.Client
	rootDirID    string
	matcher      *recycleMatcher
	targetsByID  map[string]*trackedDeleteTarget
	targetOrder  []string
	sortedDirs   []string
	dirIDsByRel  map[string]string
	hasSafeDel   bool
	safeDel      storage.SafeDeleteClient
	preview      RemoveRootPreview
}

func (s *Service) buildRootDeletePlan(ctx context.Context, cfg config.AppConfig, root *db.LibraryRoot) (*rootDeletePlan, error) {
	client, rootRef, err := s.clientForRoot(cfg, root)
	if err != nil {
		return nil, err
	}
	defer closeStorageClient(client)
	liveScope := s.storageScopeForRoot(cfg, root, client)
	boundScope := db.NormalizeStorageScope(root.StorageScope)
	if liveScope == "" {
		return nil, fmt.Errorf("%w: 媒体库 %s 存储实例无法确认，请核对配置并手动扫描", ErrStorageMismatch, root.RootPath)
	}

	// Collect all indexed media_items belonging to root.ID across pages.
	var rootItems []db.MediaItem
	for page := 1; ; page++ {
		batch, total, qerr := s.db.QueryMediaItems(ctx, db.MediaFilter{
			RootID:   root.ID,
			Page:     page,
			PageSize: 500,
		})
		if qerr != nil {
			return nil, qerr
		}
		rootItems = append(rootItems, batch...)
		if len(batch) == 0 || len(rootItems) >= total {
			break
		}
	}

	if boundScope == "" {
		if len(rootItems) > 0 {
			return nil, fmt.Errorf("%w: 媒体库 %s 存储实例尚未验证，请核对配置并手动扫描", ErrStorageMismatch, root.RootPath)
		}
		boundScope = liveScope
	} else if boundScope != liveScope {
		return nil, fmt.Errorf("%w: 媒体库 %s 存储实例 (%s) 与当前存储 (%s) 不匹配", ErrStorageMismatch, root.RootPath, boundScope, liveScope)
	}

	rootDirID, err := client.ResolveDir(ctx, rootRef)
	if err != nil {
		return nil, err
	}
	rootEntries, err := client.ListDir(ctx, rootDirID)
	if err != nil {
		return nil, err
	}

	sort.Slice(rootItems, func(i, j int) bool {
		return rootItems[i].ID < rootItems[j].ID
	})

	matcher := newRecycleMatcher(ctx, s.db, cfg, root.RootPath)

	type cachedDir struct {
		id      string
		entries []storage.Entry
		missing bool
	}
	dirCache := map[string]cachedDir{
		"": {id: rootDirID, entries: rootEntries},
	}

	resolveRelDir := func(relDir string) (cachedDir, bool) {
		relDir = strings.Trim(cleanSlash(relDir), "/")
		if relDir == "." {
			relDir = ""
		}
		key := relDir
		if c, ok := dirCache[key]; ok {
			return c, !c.missing
		}
		curRel := ""
		for _, seg := range strings.Split(relDir, "/") {
			if seg == "" || seg == "." || seg == ".." || isRecycleSegment(seg) {
				return cachedDir{missing: true}, false
			}
			nextRel := seg
			if curRel != "" {
				nextRel = curRel + "/" + seg
			}
			if matcher.isExcludedDir(joinSlash(root.RootPath, nextRel), "") {
				return cachedDir{missing: true}, false
			}
			nextKey := nextRel
			if c, ok := dirCache[nextKey]; ok {
				if c.missing {
					dirCache[key] = cachedDir{missing: true}
					return cachedDir{missing: true}, false
				}
				curRel = nextRel
				continue
			}
			parentCached := dirCache[curRel]
			var foundEntry *storage.Entry
			for i := range parentCached.entries {
				e := &parentCached.entries[i]
				if e.IsDir && e.Name == seg {
					foundEntry = e
					break
				}
			}

			if foundEntry == nil || matcher.isExcludedDir(joinSlash(root.RootPath, nextRel), foundEntry.ID) {
				dirCache[nextKey] = cachedDir{missing: true}
				dirCache[key] = cachedDir{missing: true}
				return cachedDir{missing: true}, false
			}
			ents, lerr := client.ListDir(ctx, foundEntry.ID)
			if lerr != nil {
				dirCache[nextKey] = cachedDir{missing: true}
				dirCache[key] = cachedDir{missing: true}
				return cachedDir{missing: true}, false
			}
			cd := cachedDir{id: foundEntry.ID, entries: ents}
			dirCache[nextKey] = cd
			curRel = nextRel
		}
		c := dirCache[key]
		return c, !c.missing
	}

	candidateDirs := map[string]struct{}{}
	addCandidateDirAndAncestors := func(relDir string) {
		relDir = strings.Trim(cleanSlash(relDir), "/")
		if relDir == "" || relDir == "." {
			return
		}
		parts := strings.Split(relDir, "/")
		cur := ""
		for _, seg := range parts {
			if seg == "" || seg == "." || seg == ".." || isRecycleSegment(seg) {
				return
			}
			if cur == "" {
				cur = seg
			} else {
				cur += "/" + seg
			}
			if matcher.isExcludedDir(joinSlash(root.RootPath, cur), "") {
				return
			}
			candidateDirs[cur] = struct{}{}
		}
	}

	targetsByID := map[string]*trackedDeleteTarget{}
	var targetOrder []string

	collectTrackedFile := func(relPath, hintID string, expSize, expMtime int64, expFP string, fileID, assetID int64) {
		if hintID != "" && isRecyclePathID(hintID, matcher) {
			return
		}
		if matcher.isExcludedFile(joinSlash(root.RootPath, relPath), hintID) {
			return
		}
		relDir := path.Dir(relPath)
		if relDir == "." {
			relDir = ""
		}
		base := path.Base(relPath)
		if base == "" || base == "." || isRecycleSegment(base) {
			return
		}
		addCandidateDirAndAncestors(relDir)

		cd, ok := resolveRelDir(relDir)
		if !ok {
			return
		}
		var matched *storage.Entry
		for i := range cd.entries {
			e := &cd.entries[i]
			if !e.IsDir && e.Name == base {
				matched = e
				break
			}
		}

		if matched == nil || matched.IsDir || isRecyclePathID(matched.ID, matcher) {
			return
		}
		if matcher.isExcludedFile(joinSlash(root.RootPath, relPath), matched.ID) {
			return
		}
		expected := fileIdentity{name: base, id: hintID, size: expSize, mtime: expMtime, fp: expFP}
		if old, ok := targetsByID[matched.ID]; ok {
			if old.expected != expected {
				old.expected = fileIdentity{}
			}
			if fileID > 0 && !slices.Contains(old.fileIDs, fileID) {
				old.fileIDs = append(old.fileIDs, fileID)
			}
			if assetID > 0 && !slices.Contains(old.assetIDs, assetID) {
				old.assetIDs = append(old.assetIDs, assetID)
			}
			return
		}
		t := &trackedDeleteTarget{parentID: cd.id, relPath: relPath, expected: expected}
		if fileID > 0 {
			t.fileIDs = []int64{fileID}
		}
		if assetID > 0 {
			t.assetIDs = []int64{assetID}
		}
		targetsByID[matched.ID] = t
		targetOrder = append(targetOrder, matched.ID)
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "root:%d|%s|%s|%s|%s\n", root.ID, root.Backend, root.RootKind, cleanSlash(root.RootPath), boundScope)

	for _, it := range rootItems {
		if db.NormalizeStorageScope(it.StorageScope) != boundScope {
			return nil, fmt.Errorf("%w: %s 存储实例与媒体库不匹配或尚未验证，请核对并手动扫描", ErrStorageMismatch, it.TargetDir)
		}
		_, _ = fmt.Fprintf(h, "item:%d|%s|%s|%s\n", it.ID, it.ItemKey, cleanSlash(it.TargetDir), db.NormalizeStorageScope(it.StorageScope))
		if relDir, ok := relInsideRoot(root.RootPath, it.TargetDir, matcher); ok {
			addCandidateDirAndAncestors(relDir)
		}
		files, ferr := s.db.ListMediaFiles(ctx, it.ID)
		if ferr != nil {
			return nil, ferr
		}
		sort.Slice(files, func(i, j int) bool {
			if files[i].FileKey != files[j].FileKey {
				return files[i].FileKey < files[j].FileKey
			}
			return files[i].ID < files[j].ID
		})
		for _, f := range files {
			fp := strings.TrimSpace(f.FilePath)
			if fp == "" && strings.TrimSpace(f.FileName) != "" && strings.TrimSpace(it.TargetDir) != "" {
				fp = joinSlash(it.TargetDir, f.FileName)
			}
			_, _ = fmt.Fprintf(h, "file:%d|%s|%s|%s|%d|%d|%s\n", f.ID, f.FileKey, cleanSlash(fp), f.StorageFileID, f.Size, f.Mtime, strings.TrimSpace(f.Fingerprint))
			if rel, ok := relInsideRoot(root.RootPath, fp, matcher); ok {
				collectTrackedFile(rel, f.StorageFileID, f.Size, f.Mtime, strings.TrimSpace(f.Fingerprint), f.ID, 0)
			}
		}
		assets, aerr := s.db.ListMediaAssets(ctx, it.ID)
		if aerr != nil {
			return nil, aerr
		}
		sort.Slice(assets, func(i, j int) bool {
			if assets[i].Kind != assets[j].Kind {
				return assets[i].Kind < assets[j].Kind
			}
			if assets[i].AssetKey != assets[j].AssetKey {
				return assets[i].AssetKey < assets[j].AssetKey
			}
			return assets[i].ID < assets[j].ID
		})
		for _, a := range assets {
			_, _ = fmt.Fprintf(h, "asset:%d|%s|%s|%s|%s|%d|%d|%s|%s\n", a.ID, a.Kind, a.AssetKey, cleanSlash(a.LocalPath), a.CloudFileID, a.Size, a.Mtime, strings.TrimSpace(a.Fingerprint), a.Status)
			if a.Kind == "nfo" && (a.SourceURL == "local_strm" || a.SourceURL == "metadata_dir") {
				continue
			}
			if a.Status != "present" || strings.TrimSpace(a.LocalPath) == "" {
				continue
			}
			if rel, ok := relInsideRoot(root.RootPath, a.LocalPath, matcher); ok {
				collectTrackedFile(rel, a.CloudFileID, a.Size, a.Mtime, strings.TrimSpace(a.Fingerprint), 0, a.ID)
			}
		}
	}

	safeDel, hasSafeDelete := client.(storage.SafeDeleteClient)
	sortedDirs := make([]string, 0, len(candidateDirs))
	dirIDsByRel := make(map[string]string, len(candidateDirs))
	if hasSafeDelete && safeDel != nil {
		for relDir := range candidateDirs {
			cd, ok := resolveRelDir(relDir)
			if !ok || cd.id == "" || cd.id == rootDirID || isRecyclePathID(cd.id, matcher) {
				continue
			}
			sortedDirs = append(sortedDirs, relDir)
			dirIDsByRel[relDir] = cd.id
		}
		sort.Slice(sortedDirs, func(i, j int) bool {
			di := strings.Count(sortedDirs[i], "/")
			dj := strings.Count(sortedDirs[j], "/")
			if di != dj {
				return di > dj
			}
			return sortedDirs[i] > sortedDirs[j]
		})
	}

	for _, id := range targetOrder {
		_, _ = fmt.Fprintf(h, "target:%s|%s\n", id, targetsByID[id].relPath)
	}
	for _, relDir := range sortedDirs {
		_, _ = fmt.Fprintf(h, "dir:%s|%s\n", relDir, dirIDsByRel[relDir])
	}

	opsNeeded := len(targetOrder) + len(sortedDirs)
	maxOps := cfg.Engine.MaxOpsPerRun
	return &rootDeletePlan{
		client:      client,
		rootDirID:   rootDirID,
		matcher:     matcher,
		targetsByID: targetsByID,
		targetOrder: targetOrder,
		sortedDirs:  sortedDirs,
		dirIDsByRel: dirIDsByRel,
		hasSafeDel:  hasSafeDelete,
		safeDel:     safeDel,
		preview: RemoveRootPreview{
			RootID:                 root.ID,
			RootName:               root.Name,
			Backend:                root.Backend,
			ConfirmStorageScope:    boundScope,
			ConfirmRootPath:        cleanSlash(root.RootPath),
			ConfirmManifestVersion: hex.EncodeToString(h.Sum(nil)),
			ItemCount:              len(rootItems),
			TrackedFileCount:       len(targetOrder),
			CandidateDirCount:      len(sortedDirs),
			OpsNeeded:              opsNeeded,
			MaxOpsPerRun:           maxOps,
			ExceedsBudget:          maxOps > 0 && opsNeeded > maxOps,
		},
	}, nil
}

func (s *Service) deleteRootTrackedFiles(ctx context.Context, cfg config.AppConfig, root *db.LibraryRoot) error {
	plan, err := s.buildRootDeletePlan(ctx, cfg, root)
	if err != nil {
		return err
	}
	return s.executeRootDeletePlan(ctx, cfg, root, plan)
}

func (s *Service) executeRootDeletePlan(ctx context.Context, cfg config.AppConfig, root *db.LibraryRoot, plan *rootDeletePlan) error {
	if plan == nil || len(plan.targetOrder) == 0 && len(plan.sortedDirs) == 0 {
		return nil
	}
	pacer := storage.NewPacerFromConfig(cfg.Engine, false, nil)
	if pacer.MaxOps > 0 && plan.preview.OpsNeeded > pacer.MaxOps {
		return fmt.Errorf(
			"%w: 本次删除需要 %d 次操作（%d 个文件 + %d 个目录），超出单次操作上限 %d，请分批处理或调高单次操作上限",
			ErrOpsBudgetExceeded, plan.preview.OpsNeeded, plan.preview.TrackedFileCount, plan.preview.CandidateDirCount, pacer.MaxOps,
		)
	}

	recordConflict := func(relPath, reason string) {
		if s.db != nil {
			_ = s.db.InsertLog(ctx, &db.LogEntry{
				Level:   "WARN",
				Module:  "library",
				Message: fmt.Sprintf("root delete conflict: preserved %s (%s)", relPath, reason),
			})
		}
	}

	var (
		deletedFileIDs    []int64
		deletedAssetIDs   []int64
		deletedFilesCount int
		processedFiles    int
	)
	reconcilePartial := func(cause error) error {
		remItems := plan.preview.ItemCount
		if len(deletedFileIDs) > 0 || len(deletedAssetIDs) > 0 {
			if rem, rerr := s.db.ReconcileDeletedRootTracking(context.WithoutCancel(ctx), root.ID, deletedFileIDs, deletedAssetIDs); rerr == nil {
				remItems = rem
			}
		}
		remFiles := len(plan.targetOrder) - processedFiles
		if remFiles < 0 {
			remFiles = 0
		}
		return &RemoveRootPartialError{
			Result: RemoveRootResult{
				RootID:         root.ID,
				DeletedFiles:   deletedFilesCount,
				RemainingFiles: remFiles,
				RemainingItems: remItems,
				RootRemoved:    false,
			},
			Cause: cause,
		}
	}

	for _, id := range plan.targetOrder {
		t := plan.targetsByID[id]
		err := storage.DeleteFileChecked(ctx, plan.client, id, pacer, "删除媒体库已索引文件: "+t.relPath, func() error {
			_, err := t.expected.verify(ctx, plan.client, t.parentID)
			return err
		})
		if errors.Is(err, ErrIdentityConflict) || errors.Is(err, storage.ErrIsDirectory) {
			recordConflict(t.relPath, err.Error())
			processedFiles++
			continue
		}
		if errors.Is(err, os.ErrNotExist) {
			recordConflict(t.relPath, err.Error())
			deletedFileIDs = append(deletedFileIDs, t.fileIDs...)
			deletedAssetIDs = append(deletedAssetIDs, t.assetIDs...)
			processedFiles++
			continue
		}
		if err != nil {
			return reconcilePartial(err)
		}
		deletedFileIDs = append(deletedFileIDs, t.fileIDs...)
		deletedAssetIDs = append(deletedAssetIDs, t.assetIDs...)
		deletedFilesCount++
		processedFiles++
	}

	if !plan.hasSafeDel || plan.safeDel == nil {
		return nil
	}

	for _, relDir := range plan.sortedDirs {
		if ctx.Err() != nil {
			return reconcilePartial(ctx.Err())
		}
		dirID := plan.dirIDsByRel[relDir]
		if dirID == "" || dirID == plan.rootDirID || isRecyclePathID(dirID, plan.matcher) {
			continue
		}
		if derr := plan.safeDel.DeleteEmptyDir(ctx, dirID, pacer, "清理媒体库空目录: "+relDir); derr != nil {
			if errors.Is(derr, storage.ErrDirNotEmpty) || errors.Is(derr, os.ErrNotExist) || errors.Is(derr, storage.ErrNotDirectory) {
				continue
			}
			return reconcilePartial(derr)
		}
	}
	return nil
}

func (s *Service) loadItemScanMeta(ctx context.Context, itemID int64) ItemScanMeta {
	if s.db == nil || itemID <= 0 {
		return ItemScanMeta{}
	}
	raw, ok, err := s.db.GetKV(ctx, fmt.Sprintf("%s%d", scanMetaKVPrefix, itemID))
	if err != nil || !ok {
		return ItemScanMeta{}
	}
	var m ItemScanMeta
	_ = json.Unmarshal([]byte(raw), &m)
	return m
}

func (s *Service) saveItemScanMeta(ctx context.Context, itemID int64, m ItemScanMeta) {
	if s.db == nil || itemID <= 0 {
		return
	}
	if raw, err := json.Marshal(m); err == nil {
		_ = s.db.SetKV(ctx, fmt.Sprintf("%s%d", scanMetaKVPrefix, itemID), string(raw))
	}
}

type scannedDir struct {
	dirID      string
	dirPath    string
	dirMtime   int64
	files      []storage.Entry
	extraArt   []storage.Entry
	extraDirID string
}

// ScanRoot performs an incremental scan of root id across 115 / CD2 / local backends.
// If the root is offline or unreachable, it marks the root "offline" and NEVER wipes existing index records.
func (s *Service) ScanRoot(ctx context.Context, id int64) (*ScanResult, error) {
	return s.ScanRootWithOptions(ctx, id, ScanOptions{})
}

func (s *Service) ScanRootWithOptions(ctx context.Context, id int64, opts ScanOptions) (*ScanResult, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	release, err := s.reserveRoot(id, cancel)
	if err != nil {
		return nil, err
	}
	defer release()
	root, err := s.getRoot(ctx, id)
	if err != nil {
		return nil, err
	}

	nowUnix := s.now().Unix()
	res := &ScanResult{RootID: id, ScannedAt: nowUnix}

	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return res, err
	}

	markOffline := func(cause error) (*ScanResult, error) {
		s.scanMu.Lock()
		defer s.scanMu.Unlock()
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		reason := cause.Error()
		res.Offline = true
		res.OfflineReason = reason
		_ = s.db.UpdateLibraryRootStatus(ctx, id, "offline", reason)
		return res, fmt.Errorf("%w: %v", ErrRootOffline, cause)
	}

	client, rootRef, err := s.clientForRoot(cfg, root)
	if err != nil {
		return markOffline(err)
	}
	defer closeStorageClient(client)
	storageScope := s.storageScopeForRoot(cfg, root, client)
	if storageScope == "" || (root.StorageScope != "" && db.NormalizeStorageScope(root.StorageScope) != storageScope) {
		return markOffline(errors.New("当前存储与媒体库绑定的实例不匹配，请核对配置"))
	}
	snapshot, err := s.db.RootScanSnapshot(ctx, id)
	if err != nil {
		return res, err
	}
	claim := ScanOptions{ConfirmStorageScope: storageScope, ConfirmRootPath: root.RootPath}
	if opts != (ScanOptions{}) && opts != claim {
		return res, fmt.Errorf("%w: 存储或路径已变更，请重新核对", ErrInvalidArgument)
	}
	needsClaim := root.StorageScope == "" && len(snapshot) > 0
	for _, row := range snapshot {
		if row.Scope != "" && db.NormalizeStorageScope(row.Scope) != storageScope {
			return markOffline(fmt.Errorf("条目 %s 属于其他存储实例", row.TargetDir))
		}
		if row.WeakIdentity {
			needsClaim = true
		}
	}
	if needsClaim && opts != claim {
		res.ClaimRequired = &claim
		res.TotalItems = len(snapshot)
		res.Errors = append(res.Errors, "旧索引缺少原始存储或文件身份，请核对原目录与文件后再确认扫描")
		return res, nil
	}
	if err := client.TestConnection(ctx); err != nil {
		return markOffline(err)
	}
	rootDirID, err := client.ResolveDir(ctx, rootRef)
	if err != nil {
		return markOffline(err)
	}

	// Verify root listing works before scanning subtrees; any error aborts gracefully without wiping DB.
	rootChildren, err := client.ListDir(ctx, rootDirID)
	if err != nil {
		return markOffline(err)
	}

	if root.StorageScope == "" {
		if err := s.db.BindLibraryRoot(ctx, root, storageScope); err != nil {
			return res, err
		}
	}
	var dirs []scannedDir
	var walkErrs []string
	matcher := newRecycleMatcher(ctx, s.db, cfg, root.RootPath)

	var walk func(dirID, dirPath string, dirMtime int64, prelisted []storage.Entry, depth int) error
	walk = func(dirID, dirPath string, dirMtime int64, prelisted []storage.Entry, depth int) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if depth > maxScanDepth {
			return nil
		}
		if depth > 0 && matcher.isExcludedDir(dirPath, dirID) {
			return nil
		}
		entries := prelisted
		if entries == nil {
			var lerr error
			entries, lerr = client.ListDir(ctx, dirID)
			if lerr != nil {
				if isFatal(lerr) {
					return lerr
				}
				walkErrs = append(walkErrs, fmt.Sprintf("%s: %v", dirPath, lerr))
				return nil
			}
		}

		var (
			files     []storage.Entry
			extraArt  []storage.Entry
			extraDir  string
			hasVideos bool
			maxMtime  = dirMtime
		)
		for _, e := range entries {
			if e.Mtime > maxMtime {
				maxMtime = e.Mtime
			}
			childPath := joinSlash(dirPath, e.Name)
			if e.IsDir {
				if matcher.isExcludedDir(childPath, e.ID) {
					continue
				}
				lowerName := strings.ToLower(strings.TrimSpace(e.Name))
				if lowerName == "extrafanart" {
					extraDir = e.ID
					if ex, xerr := client.ListDir(ctx, e.ID); xerr == nil {
						for _, xf := range ex {
							if !xf.IsDir && isImageName(xf.Name) && !matcher.isExcludedFile(joinSlash(childPath, xf.Name), xf.ID) {
								extraArt = append(extraArt, xf)
								if xf.Mtime > maxMtime {
									maxMtime = xf.Mtime
								}
							}
						}
					}
					continue
				}
				if err := walk(e.ID, childPath, e.Mtime, nil, depth+1); err != nil {
					return err
				}
				continue
			}
			if matcher.isExcludedFile(childPath, e.ID) {
				continue
			}
			files = append(files, e)
			if isFeatureVideoName(e.Name) {
				hasVideos = true
			}
		}
		if hasVideos {
			dirs = append(dirs, scannedDir{
				dirID:      dirID,
				dirPath:    dirPath,
				dirMtime:   maxMtime,
				files:      files,
				extraArt:   extraArt,
				extraDirID: extraDir,
			})
		}
		return nil
	}

	if err := walk(rootDirID, cleanSlash(root.RootPath), 0, rootChildren, 0); err != nil {
		return markOffline(err)
	}

	res.DiscoveredDirs = len(dirs)
	res.Errors = walkErrs

	renamed, err := s.renamedItems(ctx, cfg, client, storageScope, dirs, snapshot)
	if err != nil {
		return res, err
	}
	seenItemKeys := map[string]struct{}{}
	for itemID, row := range snapshot {
		if s.db != nil && (s.db.IsMediaItemLocked(itemID) || s.db.IsMediaDirLocked(storageScope, row.TargetDir) || (row.Scope != "" && s.db.IsMediaDirLocked(row.Scope, row.TargetDir))) {
			if row.Key != "" {
				seenItemKeys[row.Key] = struct{}{}
			}
		}
	}
	hadDirErr := false
	for _, d := range dirs {
		if ctx.Err() != nil {
			break
		}
		created, updated, skipped, keys, dirErr := s.indexScannedDir(ctx, cfg, root, client, storageScope, d, nowUnix, snapshot, renamed, opts == claim, res)
		for _, k := range keys {
			if k != "" {
				seenItemKeys[k] = struct{}{}
			}
		}
		res.CreatedItems += created
		res.UpdatedItems += updated
		res.SkippedUnchanged += skipped
		if dirErr != nil {
			hadDirErr = true
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", d.dirPath, dirErr))
		}
	}

	if err := ctx.Err(); err != nil {
		return res, err
	}
	if len(walkErrs) == 0 && !hadDirErr {
		if _, err := s.db.PruneRootScan(ctx, id, seenItemKeys, snapshot); err != nil {
			return res, err
		}
	}

	res.TotalItems, res.TotalBytes, err = s.db.FinishRootScan(ctx, root, nowUnix)
	return res, err
}

func (s *Service) indexScannedDir(
	ctx context.Context,
	cfg config.AppConfig,
	root *db.LibraryRoot,
	client storage.Client,
	storageScope string,
	d scannedDir,
	nowUnix int64,
	snapshot map[int64]db.RootScanItem, renamed map[string]int64, confirmed bool, res *ScanResult,
) (created, updated, skipped int, seenKeys []string, err error) {
	if s.db != nil && s.db.IsMediaDirLocked(storageScope, d.dirPath) {
		normDir := cleanSlash(d.dirPath)
		for _, row := range snapshot {
			if strings.EqualFold(cleanSlash(row.TargetDir), normDir) && row.Key != "" {
				seenKeys = append(seenKeys, row.Key)
				skipped++
			}
		}
		return 0, 0, skipped, seenKeys, nil
	}
	var (
		videos    []storage.Entry
		subs      []storage.Entry
		nfoByName = map[string]storage.Entry{}
		nfoEntry  *storage.Entry
		posterEnt *storage.Entry
		thumbEnt  *storage.Entry
		fanartEnt *storage.Entry
		trailers  []*storage.Entry
		fileNames []string
	)

	for i := range d.files {
		f := &d.files[i]
		if storage.IsBackupName(f.Name) {
			continue
		}
		lower := strings.ToLower(strings.TrimSpace(f.Name))
		switch {
		case strings.HasSuffix(lower, ".nfo"):
			nfoByName[lower] = *f
			if lower == "movie.nfo" || nfoEntry == nil {
				nfoEntry = f
			}
		case lower == "poster.jpg" || lower == "poster.jpeg" || lower == "poster.png":
			posterEnt = f
		case lower == "thumb.jpg" || lower == "thumb.jpeg" || lower == "thumb.png":
			thumbEnt = f
		case lower == "fanart.jpg" || lower == "fanart.jpeg" || lower == "fanart.png":
			fanartEnt = f
		case isTrailerName(f.Name):
			trailers = append(trailers, f)
		case isFeatureVideoName(f.Name):
			videos = append(videos, *f)
			fileNames = append(fileNames, f.Name)
		case subtitle.ParseSubtitleFile(f.Name).IsSubtitle:
			subs = append(subs, *f)
			fileNames = append(fileNames, f.Name)
		}
	}
	if len(videos) == 0 {
		return 0, 0, 0, nil, nil
	}

	groups := jav.GroupFilesByWork(fileNames)
	multiWork := countVideoGroups(groups) > 1
	supportsLocalHash := supportsLocalContentHashForConfig(client, cfg) && !isCloudFUSEEntryForConfig(client, d.dirID, cfg)
	signature := listingSignature(d)

	// Fast lookup maps by file name.
	videoByName := make(map[string]storage.Entry, len(videos))
	for _, v := range videos {
		videoByName[v.Name] = v
	}
	subByName := make(map[string]storage.Entry, len(subs))
	for _, sub := range subs {
		subByName[sub.Name] = sub
	}

	for _, g := range groups {
		if len(g.Videos) == 0 {
			continue
		}
		catID := root.CategoryID
		if catID == "" {
			if g.IsJAV {
				catID = "jav"
			} else {
				catID = "cn"
			}
		}

		itemKey := db.CanonicalMediaItemKeyForScope(storageScope, d.dirPath, g.WorkKey)
		seenKeys = append(seenKeys, itemKey)

		existing, getErr := s.db.FindMediaItemForScopeDirWork(ctx, root.ID, storageScope, d.dirPath, g.WorkKey, g.Number)
		if isNoRows(getErr) && renamed[itemKey] > 0 {
			existing, getErr = s.db.GetMediaItem(ctx, renamed[itemKey])
		}
		if getErr != nil && !isNoRows(getErr) {
			return created, updated, skipped, seenKeys, getErr
		}

		subFiles := slices.Clone(g.Subtitles)
		if !multiWork && len(subFiles) == 0 && len(subs) > 0 {
			for _, se := range subs {
				info := subtitle.ParseSubtitleFile(se.Name)
				subFiles = append(subFiles, jav.WorkFile{Name: se.Name, Kind: "subtitle", Part: info.Part})
			}
		}

		// Pick per-work NFO in multi-work dirs (<primary_video_stem>.nfo), or configured NFO in single-work dirs.
		var effectiveNFO *storage.Entry
		if multiWork {
			primaryName := g.Videos[0].Name
			stem := strings.TrimSuffix(primaryName, path.Ext(primaryName))
			if stem != "" {
				if e, ok := nfoByName[strings.ToLower(stem+".nfo")]; ok {
					cp := e
					effectiveNFO = &cp
				}
			}
		} else {
			if strings.EqualFold(strings.TrimSpace(cfg.Artwork.NFOFileMode), config.NFOFileModeVideo) && len(g.Videos) > 0 {
				preferred := strings.ToLower(config.ResolveNFOFileName(config.NFOFileModeVideo, g.Videos[0].Name, g.Number))
				if e, ok := nfoByName[preferred]; ok {
					cp := e
					effectiveNFO = &cp
				}
			}
			if effectiveNFO == nil {
				effectiveNFO = nfoEntry
			}
		}

		var priorAssets []db.MediaAsset
		var priorFiles []db.MediaFile
		pending := false
		altNFO := false
		if existing != nil {
			if s.db != nil && (s.db.IsMediaItemLocked(existing.ID) || s.db.IsMediaDirLocked(storageScope, existing.TargetDir) || (existing.StorageScope != "" && s.db.IsMediaDirLocked(existing.StorageScope, existing.TargetDir))) {
				if existing.ItemKey != "" {
					seenKeys = append(seenKeys, existing.ItemKey)
				}
				skipped++
				continue
			}
			if existing.RootID != 0 && existing.RootID != root.ID || existing.StorageScope != "" && db.NormalizeStorageScope(existing.StorageScope) != storageScope {
				return created, updated, skipped, seenKeys, fmt.Errorf("%w: 作品 %d 属于其他媒体库", ErrIdentityConflict, existing.ID)
			}
			// Detached history rows are outside the root's opening snapshot.
			if existing.RootID == 0 && existing.StorageScope == "" && !confirmed {
				res.ClaimRequired = &ScanOptions{ConfirmStorageScope: storageScope, ConfirmRootPath: root.RootPath}
				return created, updated, skipped, seenKeys, fmt.Errorf("旧条目 %d 缺少存储身份，请核对文件归属后再确认扫描", existing.ID)
			}
			if existing.RootID == root.ID {
				old, ok := snapshot[existing.ID]
				if !ok || old.Revision != existing.ScanRevision {
					skipped++
					continue
				}
			}
			priorFiles, err = s.db.ListMediaFiles(ctx, existing.ID)
			if err != nil {
				return created, updated, skipped, seenKeys, err
			}
			priorAssets, err = s.db.ListMediaAssets(ctx, existing.ID)
			if err != nil {
				return created, updated, skipped, seenKeys, err
			}
			pending = existing.NFOXML != "" && pendingNFO(priorAssets)
			altNFO = s.hasAuthoritativeAltNFO(cfg, root, existing, priorAssets)
			if pending {
				difference := pendingNFODifference(ctx, client, cfg, effectiveNFO, existing)
				res.Errors = append(res.Errors, fmt.Sprintf("%s 有待同步的 NFO 编辑，%s。已保留库内编辑，请重试保存", d.dirPath, difference))
			}
			meta := s.loadItemScanMeta(ctx, existing.ID)
			expectedKeys := make(map[string]struct{}, len(g.Videos)+len(subFiles))
			expectedPickCodes := make(map[string]string, len(g.Videos)+len(subFiles))
			for _, vf := range g.Videos {
				k := fmt.Sprintf("item:%d:video:%s", existing.ID, strings.ToLower(vf.Name))
				expectedKeys[k] = struct{}{}
				if ent := videoByName[vf.Name]; ent.PickCode != "" {
					expectedPickCodes[k] = ent.PickCode
				}
			}
			for _, sf := range subFiles {
				k := fmt.Sprintf("item:%d:sub:%s", existing.ID, strings.ToLower(sf.Name))
				expectedKeys[k] = struct{}{}
				if ent := subByName[sf.Name]; ent.PickCode != "" {
					expectedPickCodes[k] = ent.PickCode
				}
			}
			if existing.RootID == root.ID &&
				existing.ItemKey == itemKey && db.NormalizeStorageScope(existing.StorageScope) == storageScope && meta.ListingSignature == signature &&
				d.dirMtime > 0 &&
				meta.SourceMtime == d.dirMtime &&
				existing.FileSize == sumWorkVideoBytes(g.Videos, videoByName) &&
				itemFilesMatchKeysAndIdentity(priorFiles, expectedKeys, expectedPickCodes, supportsLocalHash) {
				meta.LastScannedAt = nowUnix
				s.saveItemScanMeta(ctx, existing.ID, meta)
				skipped++
				continue
			}
		}

		var item *db.MediaItem
		isNew := existing == nil
		if existing != nil {
			cp := *existing
			item = &cp
		} else {
			primaryName := g.Videos[0].Name
			stemTitle := strings.TrimSuffix(primaryName, path.Ext(primaryName))
			item = &db.MediaItem{
				RootID:         root.ID,
				ItemKey:        itemKey,
				CategoryID:     catID,
				Number:         g.Number,
				OriginalNumber: g.Parsed.OriginalNumber,
				Title:          stemTitle,
				OriginalTitle:  stemTitle,
				Suffix:         g.Parsed.Suffix,
				IsUncensored:   g.Parsed.IsUncensored,
				IsVR:           g.Parsed.IsVR,
				IsHDR:          g.Parsed.IsHDR,
				TargetDir:      d.dirPath,
				TargetDirID:    d.dirID,
				StorageScope:   storageScope,
				IngestedAt:     nowUnix,
			}
		}
		item.RootID = root.ID
		item.TargetDir = d.dirPath
		item.TargetDirID = d.dirID
		item.StorageScope = storageScope
		item.ItemKey = itemKey

		// Quality hints from filenames if not already probed.
		qNames := make([]string, 0, len(g.Videos)+1)
		qNames = append(qNames, path.Base(d.dirPath))
		var totalSize int64
		for _, vf := range g.Videos {
			qNames = append(qNames, vf.Name)
			if ent, ok := videoByName[vf.Name]; ok {
				totalSize += ent.Size
			}
		}
		item.FileSize = totalSize
		if ent, ok := videoByName[g.Videos[0].Name]; ok {
			item.PrimaryFileID = ent.ID
		}
		if item.QualityTier == "" {
			q := cleaner.ParseQualityFromNames(qNames...)
			if q.Tier != "" {
				item.QualityTier = q.Tier
			}
		}
		item.HasSubtitle = g.Parsed.HasChineseSub || len(subFiles) > 0

		var trailer *storage.Entry
		for _, candidate := range trailers {
			if isOwnedItemSidecar(candidate.Name, item, nil) {
				trailer = candidate
				break
			}
			if !multiWork || strings.EqualFold(strings.TrimSuffix(candidate.Name, path.Ext(candidate.Name)), "trailer") {
				trailer = candidate
			}
		}
		// Parse NFO if present (respecting user locks and authoritative alternate/pending NFOs).
		var nfoParsed *nfo.Document
		if effectiveNFO != nil && !pending && !altNFO {
			if acc, ok := client.(storage.FileAccessClient); ok && acc != nil {
				if raw, rerr := acc.DownloadBytes(ctx, effectiveNFO.ID, maxScanNFOSize, downloadOptsFromConfig(cfg)); rerr == nil {
					if doc, perr := nfo.Parse(raw); perr == nil {
						nfoParsed = doc
						item.NFOXML = string(raw)
						item.NFOUpdatedAt = nowUnix
						applyNFODocToItem(item, doc, !isNew)
					}
				}
			}
		}

		files := make([]db.MediaFile, 0, len(g.Videos)+len(subFiles))

		// Sync media_files (videos + subtitles).
		for idx, vf := range g.Videos {
			ent := videoByName[vf.Name]
			q := cleaner.ParseQualityFromNames(vf.Name, path.Base(d.dirPath))
			part := vf.Part
			if part == 0 && len(g.Videos) > 1 {
				part = idx + 1
			}
			fp := s.computeFileFingerprint(ctx, client, ent, supportsLocalHash)
			if supportsLocalHash && !storage.IsContentHash(fp) {
				return created, updated, skipped, seenKeys, fmt.Errorf("%s 无法计算整文件哈希", ent.Name)
			}
			files = append(files, db.MediaFile{
				Kind:          videoFileKind(vf.Name),
				FileName:      vf.Name,
				FilePath:      joinSlash(d.dirPath, vf.Name),
				StorageFileID: ent.ID,
				PickCode:      ent.PickCode,
				Size:          ent.Size,
				Mtime:         ent.Mtime,
				Part:          part,
				Fingerprint:   fp,
				QualityJSON:   cleaner.MarshalQualityJSON(q),
			})
		}

		for _, sf := range subFiles {
			ent := subByName[sf.Name]
			info := subtitle.ParseSubtitleFile(sf.Name)
			fp := s.computeFileFingerprint(ctx, client, ent, supportsLocalHash)
			files = append(files, db.MediaFile{
				Kind:          "subtitle",
				FileName:      sf.Name,
				FilePath:      joinSlash(d.dirPath, sf.Name),
				StorageFileID: ent.ID,
				PickCode:      ent.PickCode,
				Size:          ent.Size,
				Mtime:         ent.Mtime,
				Part:          info.Part,
				Lang:          info.Lang,
				Fingerprint:   fp,
			})
		}
		if err := checkIndexedVideos(priorFiles, files, existing != nil && existing.ID == renamed[itemKey]); err != nil {
			return created, updated, skipped, seenKeys, err
		}
		assets := s.discoveredAssets(ctx, cfg, client, d, priorAssets, pending || altNFO, files, effectiveNFO, posterEnt, thumbEnt, fanartEnt, trailer)
		if err := s.db.SaveLibraryIndex(ctx, root, item, files, assets); err != nil {
			return created, updated, skipped, seenKeys, err
		}

		if nfoParsed != nil && len(item.Actors) > 0 {
			s.syncActorsFromItem(ctx, item.ID, item.Actors)
		} else if isNew && len(item.Actors) > 0 {
			s.syncActorsFromItem(ctx, item.ID, item.Actors)
		}

		scanMeta := s.loadItemScanMeta(ctx, item.ID)
		if scanMeta.FirstSeenAt == 0 {
			scanMeta.FirstSeenAt = nowUnix
		}
		scanMeta.SourceMtime = d.dirMtime
		scanMeta.ListingSignature = signature
		scanMeta.LastScannedAt = nowUnix
		s.saveItemScanMeta(ctx, item.ID, scanMeta)

		if isNew {
			created++
		} else {
			updated++
		}
	}
	return created, updated, skipped, seenKeys, nil
}

func (s *Service) computeFileFingerprint(ctx context.Context, client storage.Client, ent storage.Entry, supportsLocalHash bool) string {
	if !supportsLocalHash || client == nil || ent.ID == "" || ent.IsDir {
		return ""
	}
	fp, err := storage.ComputeFileSHA256(ctx, client, ent.ID)
	if err != nil {
		return ""
	}
	return fp
}

func itemFilesMatchKeysAndIdentity(files []db.MediaFile, expectedKeys map[string]struct{}, expectedPickCodes map[string]string, requireHash bool) bool {
	if len(files) != len(expectedKeys) {
		return false
	}
	for _, f := range files {
		if _, ok := expectedKeys[f.FileKey]; !ok {
			return false
		}
		if f.StorageFileID == "" || f.Mtime <= 0 || (requireHash && !storage.IsContentHash(f.Fingerprint)) {
			return false
		}
		if wantPC := expectedPickCodes[f.FileKey]; wantPC != "" && f.PickCode != wantPC {
			return false
		}
	}
	return true
}

func countVideoGroups(groups []jav.WorkGroup) int {
	n := 0
	for _, g := range groups {
		if len(g.Videos) > 0 {
			n++
		}
	}
	return n
}

func sumWorkVideoBytes(videos []jav.WorkFile, byName map[string]storage.Entry) int64 {
	var total int64
	for _, v := range videos {
		total += byName[v.Name].Size
	}
	return total
}

func downloadOptsFromConfig(cfg config.AppConfig) storage.DownloadOptions {
	return storage.DownloadOptions{
		Cd2HttpBaseURL:   cfg.Cover.Cd2HttpBaseURL,
		LocalMountPrefix: cfg.Cover.LocalMountPrefix,
	}
}

func isImageName(name string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(name))) {
	case ".jpg", ".jpeg", ".png", ".webp", ".bmp":
		return true
	default:
		return false
	}
}

func isTrailerName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	ext := filepath.Ext(lower)
	switch ext {
	case ".mp4", ".mkv", ".webm", ".mov", ".avi":
	default:
		return false
	}
	stem := strings.TrimSuffix(lower, ext)
	return stem == "trailer" || strings.HasSuffix(stem, "-trailer") || strings.HasSuffix(stem, "_trailer")
}

func isFeatureVideoName(name string) bool {
	if isTrailerName(name) {
		return false
	}
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(name))) {
	case ".mp4", ".mkv", ".avi", ".mov", ".wmv", ".ts", ".m2ts", ".flv", ".webm", ".rmvb", ".mpg", ".mpeg", ".m4v", ".3gp", ".strm":
		return true
	default:
		return false
	}
}

func videoFileKind(name string) string {
	if strings.EqualFold(filepath.Ext(strings.TrimSpace(name)), ".strm") {
		return "strm"
	}
	return "video"
}

// Re-export slices usage check so unused import never occurs.
var _ = slices.Contains[[]string, string]
