package library

import (
	"context"
	"encoding/json"
	"fmt"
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
func (s *Service) UpdateRoot(ctx context.Context, id int64, in RootInput) (*db.LibraryRoot, error) {
	cur, err := s.getRoot(ctx, id)
	if err != nil {
		return nil, err
	}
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

func relInsideRoot(rootPath, candidate string) (string, bool) {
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
	return rel, true
}

func isRecycleSegment(seg string) bool {
	s := strings.ToLower(strings.TrimSpace(seg))
	return s == ".kurakeep_recycle"
}

func isRecyclePathID(id string) bool {
	s := strings.ReplaceAll(strings.TrimSpace(id), `\`, "/")
	for _, seg := range strings.Split(s, "/") {
		if isRecycleSegment(seg) {
			return true
		}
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
			if foundEntry == nil {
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
			candidateDirs[cur] = struct{}{}
		}
	}

	seenFileIDs := map[string]bool{}
	var fileIDsToDelete []string
	collectTrackedFile := func(relPath, hintID string) {
		if hintID != "" && isRecyclePathID(hintID) {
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
		if matched == nil || matched.IsDir || isRecyclePathID(matched.ID) {
			return
		}
		if !seenFileIDs[matched.ID] {
			seenFileIDs[matched.ID] = true
			fileIDsToDelete = append(fileIDsToDelete, matched.ID)
		}
	}

	for _, it := range rootItems {
		if relDir, ok := relInsideRoot(root.RootPath, it.TargetDir); ok {
			addCandidateDirAndAncestors(relDir)
		}
		if files, ferr := s.db.ListMediaFiles(ctx, it.ID); ferr == nil {
			for _, f := range files {
				fp := strings.TrimSpace(f.FilePath)
				if fp == "" && strings.TrimSpace(f.FileName) != "" && strings.TrimSpace(it.TargetDir) != "" {
					fp = joinSlash(it.TargetDir, f.FileName)
				}
				if rel, ok := relInsideRoot(root.RootPath, fp); ok {
					collectTrackedFile(rel, f.StorageFileID)
				}
			}
		}
		if assets, aerr := s.db.ListMediaAssets(ctx, it.ID); aerr == nil {
			for _, a := range assets {
				if strings.TrimSpace(a.LocalPath) == "" {
					continue
				}
				if rel, ok := relInsideRoot(root.RootPath, a.LocalPath); ok {
					collectTrackedFile(rel, a.CloudFileID)
				}
			}
		}
	}

	pacer := storage.NewPacerFromConfig(cfg.Engine, false, nil)
	if len(fileIDsToDelete) > 0 {
		if err := client.Delete(ctx, fileIDsToDelete, pacer, "删除媒体库已索引文件: "+root.RootPath); err != nil {
			return err
		}
	}

	// Delete parent/item subdirs deepest-first strictly under root.RootPath ONLY when ListDir confirms 0 entries remaining.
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
		if !ok || cd.id == "" || cd.id == rootDirID || isRecyclePathID(cd.id) {
			continue
		}
		remaining, lerr := client.ListDir(ctx, cd.id)
		if lerr != nil || len(remaining) != 0 {
			continue
		}
		if derr := client.Delete(ctx, []string{cd.id}, pacer, "清理媒体库空目录: "+relDir); derr != nil {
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

	var walk func(dirID, dirPath string, dirMtime int64, prelisted []storage.Entry, depth int) error
	walk = func(dirID, dirPath string, dirMtime int64, prelisted []storage.Entry, depth int) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if depth > maxScanDepth {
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
			if e.IsDir {
				lowerName := strings.ToLower(strings.TrimSpace(e.Name))
				if lowerName == "extrafanart" {
					extraDir = e.ID
					if ex, xerr := client.ListDir(ctx, e.ID); xerr == nil {
						for _, xf := range ex {
							if !xf.IsDir && isImageName(xf.Name) {
								extraArt = append(extraArt, xf)
								if xf.Mtime > maxMtime {
									maxMtime = xf.Mtime
								}
							}
						}
					}
					continue
				}
				if strings.HasPrefix(lowerName, ".kk_") || lowerName == ".kurakeep_recycle" {
					continue
				}
				if err := walk(e.ID, joinSlash(dirPath, e.Name), e.Mtime, nil, depth+1); err != nil {
					return err
				}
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

	for _, d := range dirs {
		if ctx.Err() != nil {
			break
		}
		created, updated, skipped, dirErr := s.indexScannedDir(ctx, cfg, root, client, d, nowUnix)
		res.CreatedItems += created
		res.UpdatedItems += updated
		res.SkippedUnchanged += skipped
		if dirErr != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", d.dirPath, dirErr))
		}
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
	d scannedDir,
	nowUnix int64,
) (created, updated, skipped int, err error) {
	var (
		videos    []storage.Entry
		subs      []storage.Entry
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
		case lower == "movie.nfo" || (nfoEntry == nil && strings.HasSuffix(lower, ".nfo")):
			nfoEntry = f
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
		return 0, 0, 0, nil
	}

	groups := jav.GroupFilesByWork(fileNames)
	multiWork := countVideoGroups(groups) > 1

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

		itemKey := db.CanonicalMediaItemKey(d.dirPath, g.WorkKey)

		existing, getErr := s.db.GetMediaItemByKey(ctx, itemKey)
		if getErr != nil && isNoRows(getErr) {
			existing, getErr = s.db.FindMediaItemForDirWork(ctx, root.ID, d.dirPath, g.WorkKey, g.Number)
			if getErr == nil && existing != nil && existing.ItemKey != itemKey {
				if adoptErr := s.db.AdoptMediaItemKey(ctx, existing.ID, itemKey); adoptErr == nil {
					existing.ItemKey = itemKey
				}
			}
		}
		if getErr != nil && !isNoRows(getErr) {
			return created, updated, skipped, getErr
		}

		if existing != nil {
			meta := s.loadItemScanMeta(ctx, existing.ID)
			if existing.RootID == root.ID && d.dirMtime > 0 && meta.SourceMtime == d.dirMtime && existing.FileSize == sumWorkVideoBytes(g.Videos, videoByName) {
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
				IngestedAt:     nowUnix,
			}
		}
		item.RootID = root.ID
		item.TargetDir = d.dirPath
		item.TargetDirID = d.dirID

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
		if g.Parsed.HasChineseSub || len(g.Subtitles) > 0 || (!multiWork && len(subs) > 0) {
			item.HasSubtitle = true
		}

		// Parse movie.nfo if present (respecting user locks when updating an existing item).
		var nfoParsed *nfo.Document
		if nfoEntry != nil && !multiWork {
			if acc, ok := client.(storage.FileAccessClient); ok && acc != nil {
				if raw, rerr := acc.DownloadBytes(ctx, nfoEntry.ID, maxScanNFOSize, downloadOptsFromConfig(cfg)); rerr == nil {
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
			return created, updated, skipped, err
		}

		// Sync media_files (videos + subtitles).
		for idx, vf := range g.Videos {
			ent := videoByName[vf.Name]
			q := cleaner.ParseQualityFromNames(vf.Name, path.Base(d.dirPath))
			part := vf.Part
			if part == 0 && len(g.Videos) > 1 {
				part = idx + 1
			}
			_ = s.db.UpsertMediaFile(ctx, &db.MediaFile{
				MediaItemID:   item.ID,
				FileKey:       fmt.Sprintf("item:%d:video:%s", item.ID, strings.ToLower(vf.Name)),
				Kind:          videoFileKind(vf.Name),
				FileName:      vf.Name,
				FilePath:      joinSlash(d.dirPath, vf.Name),
				StorageFileID: ent.ID,
				Size:          ent.Size,
				Part:          part,
				QualityJSON:   cleaner.MarshalQualityJSON(q),
			})
		}

		subFiles := g.Subtitles
		if !multiWork && len(subFiles) == 0 && len(subs) > 0 {
			for _, se := range subs {
				info := subtitle.ParseSubtitleFile(se.Name)
				subFiles = append(subFiles, jav.WorkFile{Name: se.Name, Kind: "subtitle", Part: info.Part})
			}
		}
		for _, sf := range subFiles {
			ent := subByName[sf.Name]
			info := subtitle.ParseSubtitleFile(sf.Name)
			_ = s.db.UpsertMediaFile(ctx, &db.MediaFile{
				MediaItemID:   item.ID,
				FileKey:       fmt.Sprintf("item:%d:sub:%s", item.ID, strings.ToLower(sf.Name)),
				Kind:          "subtitle",
				FileName:      sf.Name,
				FilePath:      joinSlash(d.dirPath, sf.Name),
				StorageFileID: ent.ID,
				Size:          ent.Size,
				Part:          info.Part,
				Lang:          info.Lang,
			})
			s.recordAsset(ctx, item.ID, "subtitle", sf.Name, "", joinSlash(d.dirPath, sf.Name), ent.ID, "", "present", "", "", 0, 0, ent.Size)
		}

		// Record discovered artwork / NFO / trailer assets.
		s.syncDiscoveredAsset(ctx, item.ID, "nfo", "nfo", d.dirPath, nfoEntry)
		s.syncDiscoveredAsset(ctx, item.ID, "poster", "poster", d.dirPath, posterEnt)
		s.syncDiscoveredAsset(ctx, item.ID, "thumb", "thumb", d.dirPath, thumbEnt)
		s.syncDiscoveredAsset(ctx, item.ID, "fanart", "fanart", d.dirPath, fanartEnt)
		s.syncDiscoveredAsset(ctx, item.ID, "trailer", "trailer", d.dirPath, trailer)
		for _, xf := range d.extraArt {
			s.recordAsset(ctx, item.ID, "extrafanart", xf.Name, "", joinSlash(joinSlash(d.dirPath, "extrafanart"), xf.Name), xf.ID, "", "present", "", "", 0, 0, xf.Size)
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
	return created, updated, skipped, nil
}

func (s *Service) syncDiscoveredAsset(ctx context.Context, itemID int64, kind, key, dirPath string, ent *storage.Entry) {
	if ent != nil {
		s.recordAsset(ctx, itemID, kind, key, "", joinSlash(dirPath, ent.Name), ent.ID, "", "present", "", "", 0, 0, ent.Size)
		return
	}
	// Do not overwrite an existing present local_strm/metadata_dir asset if already cached.
	existing, err := s.db.ListMediaAssets(ctx, itemID)
	if err == nil {
		for _, a := range existing {
			if a.Kind == kind && a.AssetKey == key && a.Status == "present" {
				return
			}
		}
	}
	s.recordAsset(ctx, itemID, kind, key, "", "", "", "", "missing", "", "", 0, 0, 0)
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
