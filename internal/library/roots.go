package library

import (
	"context"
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
// DeleteFiles MUST be accompanied by Confirm=true; otherwise ErrConfirmRequired is returned.
type RemoveRootOptions struct {
	DeleteIndexItems bool `json:"delete_index_items"`
	DeleteFiles      bool `json:"delete_files"`
	Confirm          bool `json:"confirm"`
}

// ItemScanMeta tracks incremental scanning timestamps per indexed item.
type ItemScanMeta struct {
	FirstSeenAt   int64 `json:"first_seen_at"`
	SourceMtime   int64 `json:"source_mtime"`
	LastScannedAt int64 `json:"last_scanned_at"`
}

// ScanResult summarizes an incremental root scan run.
type ScanResult struct {
	RootID           int64    `json:"root_id"`
	ScannedAt        int64    `json:"scanned_at"`
	DiscoveredDirs   int      `json:"discovered_dirs"`
	CreatedItems     int      `json:"created_items"`
	UpdatedItems     int      `json:"updated_items"`
	SkippedUnchanged int      `json:"skipped_unchanged"`
	Offline          bool     `json:"offline"`
	OfflineReason    string   `json:"offline_reason,omitempty"`
	TotalItems       int      `json:"total_items"`
	TotalBytes       int64    `json:"total_bytes"`
	Errors           []string `json:"errors,omitempty"`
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
	r := &db.LibraryRoot{
		Name:             strings.TrimSpace(in.Name),
		CategoryID:       strings.ToLower(strings.TrimSpace(in.CategoryID)),
		Backend:          backend,
		RootKind:         strings.ToLower(strings.TrimSpace(in.RootKind)),
		RootPath:         rp,
		OrganizeMode:     strings.ToLower(strings.TrimSpace(in.OrganizeMode)),
		Status:           "online",
		WatchEnabled:     in.WatchEnabled,
		WatchIntervalSec: in.WatchIntervalSec,
	}
	if err := s.db.UpsertLibraryRoot(ctx, r); err != nil {
		return nil, err
	}
	return r, nil
}

// UpdateRoot updates an existing library root's mutable settings (name, category, kind, mode, watch).
// When RootPath, Backend, or RootKind changes, existing items are detached (root_id=0) and scan state is reset.
func (s *Service) UpdateRoot(ctx context.Context, id int64, in RootInput) (*db.LibraryRoot, error) {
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
	cur.WatchIntervalSec = in.WatchIntervalSec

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
		if derr := s.db.DetachRootMediaItems(ctx, cur.ID); derr != nil {
			return nil, derr
		}
	}

	s.schedMu.Lock()
	delete(s.schedLastAttempt, id)
	s.schedMu.Unlock()

	if err := s.db.UpsertLibraryRoot(ctx, cur); err != nil {
		return nil, err
	}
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

// RemoveRootWithOptions provides granular control over detaching vs deleting index items and underlying files.
func (s *Service) RemoveRootWithOptions(ctx context.Context, id int64, opts RemoveRootOptions) error {
	if opts.DeleteFiles && !opts.Confirm {
		return ErrConfirmRequired
	}
	root, err := s.getRoot(ctx, id)
	if err != nil {
		return err
	}
	if opts.DeleteFiles {
		cfg, err := s.loadConfig(ctx)
		if err != nil {
			return err
		}
		if err := s.deleteRootTrackedFiles(ctx, cfg, root); err != nil {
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
		if !strings.HasPrefix(strings.ToLower(cp), strings.ToLower(trimmedRoot)+"/") {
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

func (s *Service) deleteRootTrackedFiles(ctx context.Context, cfg config.AppConfig, root *db.LibraryRoot) error {
	client, rootRef, err := s.clientForRoot(cfg, root)
	if err != nil {
		return err
	}
	rootDirID, err := client.ResolveDir(ctx, rootRef)
	if err != nil {
		return err
	}
	rootEntries, err := client.ListDir(ctx, rootDirID)
	if err != nil {
		return err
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
			return qerr
		}
		rootItems = append(rootItems, batch...)
		if len(batch) == 0 || len(rootItems) >= total {
			break
		}
	}
	if len(rootItems) == 0 {
		return nil
	}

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
		key := strings.ToLower(relDir)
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
			nextKey := strings.ToLower(nextRel)
			if c, ok := dirCache[nextKey]; ok {
				if c.missing {
					dirCache[key] = cachedDir{missing: true}
					return cachedDir{missing: true}, false
				}
				curRel = nextRel
				continue
			}
			parentCached := dirCache[strings.ToLower(curRel)]
			var foundEntry *storage.Entry
			for i := range parentCached.entries {
				e := &parentCached.entries[i]
				if e.IsDir && e.Name == seg {
					foundEntry = e
					break
				}
			}
			if foundEntry == nil {
				for i := range parentCached.entries {
					e := &parentCached.entries[i]
					if e.IsDir && strings.EqualFold(e.Name, seg) {
						foundEntry = e
						break
					}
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

	type trackedDeleteTarget struct {
		entry       storage.Entry
		relPath     string
		expectSize  int64
		expectMtime int64
		expectFP    string
	}
	targetsByID := map[string]*trackedDeleteTarget{}
	var targetOrder []string

	collectTrackedFile := func(relPath, hintID string, expSize, expMtime int64, expFP string) {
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
		if matched == nil {
			for i := range cd.entries {
				e := &cd.entries[i]
				if !e.IsDir && (strings.EqualFold(e.Name, base) || (hintID != "" && e.ID == hintID)) {
					matched = e
					break
				}
			}
		}
		if matched == nil || matched.IsDir || isRecyclePathID(matched.ID, matcher) {
			return
		}
		if matcher.isExcludedFile(joinSlash(root.RootPath, relPath), matched.ID) {
			return
		}
		if existing, ok := targetsByID[matched.ID]; ok {
			if existing.expectSize == 0 && expSize > 0 {
				existing.expectSize = expSize
			}
			if existing.expectMtime == 0 && expMtime > 0 {
				existing.expectMtime = expMtime
			}
			if existing.expectFP == "" && expFP != "" {
				existing.expectFP = expFP
			}
			return
		}
		targetsByID[matched.ID] = &trackedDeleteTarget{
			entry:       *matched,
			relPath:     relPath,
			expectSize:  expSize,
			expectMtime: expMtime,
			expectFP:    expFP,
		}
		targetOrder = append(targetOrder, matched.ID)
	}

	for _, it := range rootItems {
		if relDir, ok := relInsideRoot(root.RootPath, it.TargetDir, matcher); ok {
			addCandidateDirAndAncestors(relDir)
		}
		if files, ferr := s.db.ListMediaFiles(ctx, it.ID); ferr == nil {
			for _, f := range files {
				fp := strings.TrimSpace(f.FilePath)
				if fp == "" && strings.TrimSpace(f.FileName) != "" && strings.TrimSpace(it.TargetDir) != "" {
					fp = joinSlash(it.TargetDir, f.FileName)
				}
				if rel, ok := relInsideRoot(root.RootPath, fp, matcher); ok {
					collectTrackedFile(rel, f.StorageFileID, f.Size, f.Mtime, strings.TrimSpace(f.Fingerprint))
				}
			}
		}
		if assets, aerr := s.db.ListMediaAssets(ctx, it.ID); aerr == nil {
			for _, a := range assets {
				if strings.TrimSpace(a.LocalPath) == "" {
					continue
				}
				if rel, ok := relInsideRoot(root.RootPath, a.LocalPath, matcher); ok {
					collectTrackedFile(rel, a.CloudFileID, a.Size, a.Mtime, strings.TrimSpace(a.Fingerprint))
				}
			}
		}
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

	var verifiedIDs []string
	for _, id := range targetOrder {
		t := targetsByID[id]
		if t.entry.IsDir {
			recordConflict(t.relPath, "live entry is a directory")
			continue
		}
		if t.expectSize > 0 && t.entry.Size != t.expectSize {
			recordConflict(t.relPath, fmt.Sprintf("size mismatch db=%d live=%d", t.expectSize, t.entry.Size))
			continue
		}
		if t.expectMtime > 0 && t.entry.Mtime != t.expectMtime {
			recordConflict(t.relPath, fmt.Sprintf("mtime mismatch db=%d live=%d", t.expectMtime, t.entry.Mtime))
			continue
		}
		if t.expectFP != "" {
			liveFP, herr := storage.ComputeFileSHA256(ctx, client, t.entry.ID)
			if herr != nil {
				if !errors.Is(herr, storage.ErrContentHashUnsupported) {
					recordConflict(t.relPath, fmt.Sprintf("fingerprint check failed: %v", herr))
					continue
				}
			} else if !strings.EqualFold(liveFP, t.expectFP) {
				recordConflict(t.relPath, fmt.Sprintf("fingerprint mismatch db=%s live=%s", t.expectFP, liveFP))
				continue
			}
		}
		verifiedIDs = append(verifiedIDs, id)
	}

	pacer := storage.NewPacerFromConfig(cfg.Engine, false, nil)
	safeDel, hasSafeDelete := client.(storage.SafeDeleteClient)
	if len(verifiedIDs) > 0 {
		if hasSafeDelete && safeDel != nil {
			for _, id := range verifiedIDs {
				t := targetsByID[id]
				if derr := safeDel.DeleteFile(ctx, id, pacer, "删除媒体库已索引文件: "+t.relPath); derr != nil {
					if errors.Is(derr, os.ErrNotExist) {
						continue
					}
					if errors.Is(derr, storage.ErrIsDirectory) {
						recordConflict(t.relPath, "became directory before delete")
						continue
					}
					return derr
				}
			}
		} else {
			if err := client.Delete(ctx, verifiedIDs, pacer, "删除媒体库已索引文件: "+root.RootPath); err != nil {
				return err
			}
		}
	}

	// Remove empty subdirectories deepest-first strictly via SafeDeleteClient.DeleteEmptyDir (atomic os.Remove).
	// If the backend does not support SafeDeleteClient, skip directory removal completely.
	if !hasSafeDelete || safeDel == nil {
		return nil
	}

	sortedDirs := make([]string, 0, len(candidateDirs))
	for d := range candidateDirs {
		sortedDirs = append(sortedDirs, d)
	}
	sort.Slice(sortedDirs, func(i, j int) bool {
		di := strings.Count(sortedDirs[i], "/")
		dj := strings.Count(sortedDirs[j], "/")
		if di != dj {
			return di > dj
		}
		return sortedDirs[i] > sortedDirs[j]
	})

	for _, relDir := range sortedDirs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		cd, ok := resolveRelDir(relDir)
		if !ok || cd.id == "" || cd.id == rootDirID || isRecyclePathID(cd.id, matcher) {
			continue
		}
		if derr := safeDel.DeleteEmptyDir(ctx, cd.id, pacer, "清理媒体库空目录: "+relDir); derr != nil {
			if errors.Is(derr, storage.ErrDirNotEmpty) || errors.Is(derr, os.ErrNotExist) || errors.Is(derr, storage.ErrNotDirectory) {
				continue
			}
			return derr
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
	root, err := s.getRoot(ctx, id)
	if err != nil {
		return nil, err
	}

	s.scanMu.Lock()
	if s.scanning[id] {
		s.scanMu.Unlock()
		return nil, fmt.Errorf("%w: root %d scan already active", ErrBusy, id)
	}
	s.scanning[id] = true
	s.scanMu.Unlock()
	defer func() {
		s.scanMu.Lock()
		delete(s.scanning, id)
		s.scanMu.Unlock()
	}()

	nowUnix := s.now().Unix()
	res := &ScanResult{RootID: id, ScannedAt: nowUnix}

	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return res, err
	}

	markOffline := func(cause error) (*ScanResult, error) {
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

	var dirs []scannedDir
	var walkErrs []string
	matcher := newRecycleMatcher(ctx, s.db, cfg, root.RootPath)
	storageScope := s.storageScopeForRoot(cfg, root, client)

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

	seenItemKeys := map[string]struct{}{}
	hadDirErr := false
	for _, d := range dirs {
		if ctx.Err() != nil {
			break
		}
		created, updated, skipped, keys, dirErr := s.indexScannedDir(ctx, cfg, root, client, storageScope, d, nowUnix)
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

	if len(walkErrs) == 0 && !hadDirErr && ctx.Err() == nil {
		_, _ = s.db.PruneMissingRootItems(ctx, id, seenItemKeys)
	}

	// Recompute root totals from indexed items for this root.
	var (
		totalBytes int64
		total      int
		qerr       error
	)
	for page := 1; ; page++ {
		items, cnt, err := s.db.QueryMediaItems(ctx, db.MediaFilter{RootID: id, Page: page, PageSize: 500})
		if err != nil {
			qerr = err
			break
		}
		total = cnt
		for _, it := range items {
			totalBytes += it.FileSize
		}
		if len(items) == 0 || page*500 >= total {
			break
		}
	}
	if qerr == nil {
		res.TotalItems = total
		res.TotalBytes = totalBytes
		_ = s.db.TouchLibraryRootScanned(ctx, id, nowUnix, total, totalBytes)
	}
	_ = s.db.UpdateLibraryRootStatus(ctx, id, "online", "")
	return res, nil
}

func (s *Service) indexScannedDir(
	ctx context.Context,
	cfg config.AppConfig,
	root *db.LibraryRoot,
	client storage.Client,
	storageScope string,
	d scannedDir,
	nowUnix int64,
) (created, updated, skipped int, seenKeys []string, err error) {
	var (
		videos    []storage.Entry
		subs      []storage.Entry
		nfoByName = map[string]storage.Entry{}
		nfoEntry  *storage.Entry
		posterEnt *storage.Entry
		thumbEnt  *storage.Entry
		fanartEnt *storage.Entry
		trailer   *storage.Entry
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
			trailer = f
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
	_, supportsLocalHash := client.(storage.OSPathResolver)
	if !supportsLocalHash {
		supportsLocalHash = strings.EqualFold(client.BackendName(), config.BackendLocal)
	}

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

		existing, getErr := s.db.GetMediaItemByKey(ctx, itemKey)
		if getErr != nil && isNoRows(getErr) {
			existing, getErr = s.db.FindMediaItemForScopeDirWork(ctx, root.ID, storageScope, d.dirPath, g.WorkKey, g.Number)
			if getErr == nil && existing != nil && existing.ItemKey != itemKey {
				if adoptErr := s.db.AdoptMediaItemKey(ctx, existing.ID, itemKey); adoptErr == nil {
					existing.ItemKey = itemKey
				}
			}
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

		if existing != nil {
			meta := s.loadItemScanMeta(ctx, existing.ID)
			expectedKeys := make(map[string]struct{}, len(g.Videos)+len(subFiles))
			for _, vf := range g.Videos {
				expectedKeys[fmt.Sprintf("item:%d:video:%s", existing.ID, strings.ToLower(vf.Name))] = struct{}{}
			}
			for _, sf := range subFiles {
				expectedKeys[fmt.Sprintf("item:%d:sub:%s", existing.ID, strings.ToLower(sf.Name))] = struct{}{}
			}
			if existing.RootID == root.ID &&
				strings.EqualFold(db.NormalizeStorageScope(existing.StorageScope), db.NormalizeStorageScope(storageScope)) &&
				d.dirMtime > 0 &&
				meta.SourceMtime == d.dirMtime &&
				existing.FileSize == sumWorkVideoBytes(g.Videos, videoByName) &&
				s.itemFilesMatchKeysAndIdentity(ctx, existing.ID, expectedKeys, supportsLocalHash) {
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

		// Pick per-work NFO in multi-work dirs (<primary_video_stem>.nfo), or shared movie.nfo in single-work dirs.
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
			effectiveNFO = nfoEntry
		}

		// Parse NFO if present (respecting user locks when updating an existing item).
		var nfoParsed *nfo.Document
		if effectiveNFO != nil {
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

		if err := s.db.UpsertMediaItem(ctx, item); err != nil {
			return created, updated, skipped, seenKeys, err
		}

		keepFileKeys := make(map[string]struct{}, len(g.Videos)+len(subFiles))

		// Sync media_files (videos + subtitles).
		for idx, vf := range g.Videos {
			ent := videoByName[vf.Name]
			q := cleaner.ParseQualityFromNames(vf.Name, path.Base(d.dirPath))
			part := vf.Part
			if part == 0 && len(g.Videos) > 1 {
				part = idx + 1
			}
			fk := fmt.Sprintf("item:%d:video:%s", item.ID, strings.ToLower(vf.Name))
			keepFileKeys[fk] = struct{}{}
			fp := s.computeFileFingerprint(ctx, client, ent, supportsLocalHash)
			_ = s.db.UpsertMediaFile(ctx, &db.MediaFile{
				MediaItemID:   item.ID,
				FileKey:       fk,
				Kind:          videoFileKind(vf.Name),
				FileName:      vf.Name,
				FilePath:      joinSlash(d.dirPath, vf.Name),
				StorageFileID: ent.ID,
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
			fk := fmt.Sprintf("item:%d:sub:%s", item.ID, strings.ToLower(sf.Name))
			keepFileKeys[fk] = struct{}{}
			fp := s.computeFileFingerprint(ctx, client, ent, supportsLocalHash)
			_ = s.db.UpsertMediaFile(ctx, &db.MediaFile{
				MediaItemID:   item.ID,
				FileKey:       fk,
				Kind:          "subtitle",
				FileName:      sf.Name,
				FilePath:      joinSlash(d.dirPath, sf.Name),
				StorageFileID: ent.ID,
				Size:          ent.Size,
				Mtime:         ent.Mtime,
				Part:          info.Part,
				Lang:          info.Lang,
				Fingerprint:   fp,
			})
			s.recordAssetWithMeta(ctx, item.ID, "subtitle", sf.Name, "", joinSlash(d.dirPath, sf.Name), ent.ID, "", "present", "", "", 0, 0, ent.Size, ent.Mtime, fp)
		}

		_ = s.db.PruneStaleMediaFiles(ctx, item.ID, keepFileKeys)

		// Record discovered artwork / NFO / trailer assets (with live Size, Mtime, Fingerprint).
		s.syncDiscoveredAsset(ctx, client, supportsLocalHash, item.ID, "nfo", "nfo", d.dirPath, effectiveNFO)
		s.syncDiscoveredAsset(ctx, client, supportsLocalHash, item.ID, "poster", "poster", d.dirPath, posterEnt)
		s.syncDiscoveredAsset(ctx, client, supportsLocalHash, item.ID, "thumb", "thumb", d.dirPath, thumbEnt)
		s.syncDiscoveredAsset(ctx, client, supportsLocalHash, item.ID, "fanart", "fanart", d.dirPath, fanartEnt)
		s.syncDiscoveredAsset(ctx, client, supportsLocalHash, item.ID, "trailer", "trailer", d.dirPath, trailer)
		for _, xf := range d.extraArt {
			xfCopy := xf
			fp := s.computeFileFingerprint(ctx, client, xfCopy, supportsLocalHash)
			s.recordAssetWithMeta(ctx, item.ID, "extrafanart", xf.Name, "", joinSlash(joinSlash(d.dirPath, "extrafanart"), xf.Name), xf.ID, "", "present", "", "", 0, 0, xf.Size, xf.Mtime, fp)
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

func (s *Service) itemFilesMatchKeysAndIdentity(ctx context.Context, itemID int64, expectedKeys map[string]struct{}, requireHash bool) bool {
	files, err := s.db.ListMediaFiles(ctx, itemID)
	if err != nil || len(files) != len(expectedKeys) {
		return false
	}
	for _, f := range files {
		if _, ok := expectedKeys[f.FileKey]; !ok {
			return false
		}
		if requireHash && f.Size > 0 && f.Fingerprint == "" {
			return false
		}
	}
	return true
}

func (s *Service) syncDiscoveredAsset(ctx context.Context, client storage.Client, supportsLocalHash bool, itemID int64, kind, key, dirPath string, ent *storage.Entry) {
	if ent != nil {
		fp := s.computeFileFingerprint(ctx, client, *ent, supportsLocalHash)
		s.recordAssetWithMeta(ctx, itemID, kind, key, "", joinSlash(dirPath, ent.Name), ent.ID, "", "present", "", "", 0, 0, ent.Size, ent.Mtime, fp)
		return
	}
	// Do not overwrite an existing present/failed/partial/cached_only asset if already tracked.
	existing, err := s.db.ListMediaAssets(ctx, itemID)
	if err == nil {
		for _, a := range existing {
			if a.Kind == kind && a.AssetKey == key && a.Status != "" && a.Status != "missing" {
				return
			}
		}
	}
	s.recordAssetWithMeta(ctx, itemID, kind, key, "", "", "", "", "missing", "", "", 0, 0, 0, 0, "")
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
