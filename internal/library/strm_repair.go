package library

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/artwork"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/strm"
)

// MisplacedArtworkEntry describes one misplaced local artwork directory discovered under OutputRoot.
type MisplacedArtworkEntry struct {
	ItemID             int64    `json:"item_id"`
	Number             string   `json:"number"`
	Title              string   `json:"title"`
	CategoryID         string   `json:"category_id"`
	MisplacedDir       string   `json:"misplaced_dir"`
	TargetDir          string   `json:"target_dir"`
	TargetExists       bool     `json:"target_exists"`
	TargetHasStrm      bool     `json:"target_has_strm"`
	Files              []string `json:"files"`
	MissingLocalPoster bool     `json:"missing_local_poster"`
	CanRemoveDir       bool     `json:"can_remove_dir"`
	SkipReason         string   `json:"skip_reason,omitempty"`
}

// MisplacedArtworkPreview summarizes misplaced local artwork directories found during a read-only scan.
type MisplacedArtworkPreview struct {
	OutputRoot          string                  `json:"output_root"`
	TotalItemsChecked   int                     `json:"total_items_checked"`
	MisplacedDirs       int                     `json:"misplaced_dirs"`
	MovableFiles        int                     `json:"movable_files"`
	MissingLocalPosters int                     `json:"missing_local_posters"`
	Items               []MisplacedArtworkEntry `json:"items"`
	Warnings            []string                `json:"warnings,omitempty"`
}

// MisplacedArtworkRepairOptions configures repairing misplaced local artwork directories.
type MisplacedArtworkRepairOptions struct {
	RootID            int64   `json:"root_id"`
	CategoryID        string  `json:"category_id"`
	ItemIDs           []int64 `json:"item_ids"`
	SyncMissingPoster bool    `json:"sync_missing_poster"`
	OverwriteExisting bool    `json:"overwrite_existing"`
}

// MisplacedArtworkRepairResult summarizes the outcome of RepairMisplacedLocalArtwork.
type MisplacedArtworkRepairResult struct {
	OutputRoot    string   `json:"output_root"`
	RepairedItems int      `json:"repaired_items"`
	MovedFiles    int      `json:"moved_files"`
	SkippedFiles  int      `json:"skipped_files"`
	RemovedDirs   int      `json:"removed_dirs"`
	PostersSynced int      `json:"posters_synced"`
	FailedItems   int      `json:"failed_items"`
	Warnings      []string `json:"warnings,omitempty"`
	Errors        []string `json:"errors,omitempty"`
}

type misplacedRepairPlan struct {
	item      db.MediaItem
	entry     MisplacedArtworkEntry
	candAbs   string
	targetAbs string
}

type misplacedScanContext struct {
	cfg              config.AppConfig
	absRoot          string
	realRoot         string
	canonicalTargets map[string]bool
	protectedDirs    map[string]bool
	preview          *MisplacedArtworkPreview
	plans            []misplacedRepairPlan
}

// PreviewMisplacedLocalArtwork scans the configured local STRM root (read-only) for misplaced
// artwork directories created by legacy path bugs and returns a safe preview.
func (s *Service) PreviewMisplacedLocalArtwork(ctx context.Context, rootID int64, categoryID string) (*MisplacedArtworkPreview, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sc, err := s.scanMisplacedLocalArtwork(ctx, rootID, categoryID, nil, false)
	if err != nil {
		return nil, err
	}
	return sc.preview, nil
}

// RepairMisplacedLocalArtwork safely moves misplaced artwork files back into their canonical
// local STRM directories, optionally generates missing local posters purely offline, and removes
// empty misplaced shell directories.
func (s *Service) RepairMisplacedLocalArtwork(ctx context.Context, opts MisplacedArtworkRepairOptions) (*MisplacedArtworkRepairResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.backfillMu.Lock()
	running := s.backfill.Running
	s.backfillMu.Unlock()
	if running {
		return nil, fmt.Errorf("%w: backfill is currently running", ErrBusy)
	}
	if !s.repairMu.TryLock() {
		return nil, fmt.Errorf("%w: misplaced artwork repair already running", ErrBusy)
	}
	defer s.repairMu.Unlock()

	sc, err := s.scanMisplacedLocalArtwork(ctx, opts.RootID, opts.CategoryID, opts.ItemIDs, true)
	if err != nil {
		return nil, err
	}

	res := &MisplacedArtworkRepairResult{
		OutputRoot: sc.absRoot,
		Warnings:   slices.Clone(sc.preview.Warnings),
	}
	if len(sc.plans) == 0 {
		return res, nil
	}

	for _, plan := range sc.plans {
		if ctx.Err() != nil {
			res.Errors = append(res.Errors, ctx.Err().Error())
			break
		}
		if err := s.executeMisplacedPlan(ctx, sc, plan, opts, res); err != nil {
			res.FailedItems++
			res.Errors = append(res.Errors, fmt.Sprintf("[%s] %v", firstNonEmpty(plan.item.Number, plan.item.Title, fmt.Sprintf("#%d", plan.item.ID)), err))
		}
	}
	return res, nil
}

func (s *Service) scanMisplacedLocalArtwork(
	ctx context.Context,
	rootID int64,
	categoryID string,
	itemIDs []int64,
	requireRootConfig bool,
) (*misplacedScanContext, error) {
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return nil, err
	}
	rawRoot := strings.TrimSpace(cfg.Cover.LocalStrmRoot)
	if cfg.Strm.Enabled {
		rawRoot = strings.TrimSpace(cfg.EffectiveStrmOutputRoot())
	}
	if rawRoot == "" {
		if requireRootConfig {
			return nil, fmt.Errorf("%w: 未配置本地 STRM 根目录", ErrInvalidArgument)
		}
		return &misplacedScanContext{
			cfg: cfg,
			preview: &MisplacedArtworkPreview{
				Items:    []MisplacedArtworkEntry{},
				Warnings: []string{"未配置本地 STRM 根目录"},
			},
		}, nil
	}

	absRoot, err := filepath.Abs(rawRoot)
	if err != nil {
		return nil, fmt.Errorf("解析本地 STRM 根目录失败: %w", err)
	}
	absRoot = filepath.Clean(absRoot)

	st, statErr := os.Stat(absRoot)
	if statErr != nil || !st.IsDir() {
		return &misplacedScanContext{
			cfg:     cfg,
			absRoot: absRoot,
			preview: &MisplacedArtworkPreview{
				OutputRoot: absRoot,
				Items:      []MisplacedArtworkEntry{},
				Warnings:   []string{"本地 STRM 根目录不存在或不可访问"},
			},
		}, nil
	}
	realRoot, evalErr := filepath.EvalSymlinks(absRoot)
	if evalErr != nil {
		return nil, fmt.Errorf("解析本地 STRM 根目录真实路径失败: %w", evalErr)
	}
	realRoot = filepath.Clean(realRoot)

	roots, err := s.db.ListLibraryRoots(ctx, "", "")
	if err != nil {
		return nil, err
	}
	rootByID := make(map[int64]*db.LibraryRoot, len(roots))
	for i := range roots {
		r := roots[i]
		rootByID[r.ID] = &r
	}

	allItems, err := s.listAllMediaItems(ctx)
	if err != nil {
		return nil, err
	}

	protectedDirs := buildProtectedStrmDirs(cfg, absRoot, allItems)
	canonicalTargets := make(map[string]bool, len(allItems))

	type resolvedItem struct {
		item         db.MediaItem
		root         *db.LibraryRoot
		canonicalRel string
		targetAbs    string
	}
	resolved := make([]resolvedItem, 0, len(allItems))
	for _, item := range allItems {
		if strings.TrimSpace(item.TargetDir) == "" {
			continue
		}
		root := rootByID[item.RootID]
		rel := relativeDirForItem(cfg, root, item.CategoryID, item.TargetDir)
		_, canonicalRel := resolveLibraryLocalStrm(cfg, item.CategoryID, item.TargetDir, rel)
		if strings.TrimSpace(canonicalRel) == "" {
			continue
		}
		targetAbs, rerr := cover.ResolveLocalStrmDir(absRoot, canonicalRel)
		if rerr != nil {
			continue
		}
		targetAbs = filepath.Clean(targetAbs)
		if !isStrictlyInsidePath(absRoot, targetAbs) {
			continue
		}
		canonicalTargets[localPathKey(targetAbs)] = true
		resolved = append(resolved, resolvedItem{
			item:         item,
			root:         root,
			canonicalRel: canonicalRel,
			targetAbs:    targetAbs,
		})
	}

	var idFilter map[int64]bool
	if len(itemIDs) > 0 {
		idFilter = make(map[int64]bool, len(itemIDs))
		for _, id := range itemIDs {
			if id > 0 {
				idFilter[id] = true
			}
		}
	}
	catFilter := strings.TrimSpace(categoryID)

	preview := &MisplacedArtworkPreview{
		OutputRoot: absRoot,
		Items:      []MisplacedArtworkEntry{},
	}
	plans := make([]misplacedRepairPlan, 0)
	seenCandDirs := make(map[string]bool)

	for _, ri := range resolved {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if rootID > 0 && ri.item.RootID != rootID {
			continue
		}
		if catFilter != "" && !strings.EqualFold(strings.TrimSpace(ri.item.CategoryID), catFilter) {
			continue
		}
		if idFilter != nil && !idFilter[ri.item.ID] {
			continue
		}
		preview.TotalItemsChecked++

		candDirs := s.collectMisplacedCandidates(ctx, cfg, absRoot, ri.item, ri.root, ri.canonicalRel, ri.targetAbs, protectedDirs, canonicalTargets)
		for _, candAbs := range candDirs {
			candKey := localPathKey(candAbs)
			if seenCandDirs[candKey] {
				continue
			}
			movableFiles, canRemoveDir, skipReason, ok := inspectMisplacedCandidateDir(absRoot, realRoot, candAbs)
			if !ok || len(movableFiles) == 0 {
				continue
			}
			seenCandDirs[candKey] = true

			targetExists, targetHasStrm, targetHasPoster := inspectCanonicalTargetDir(ri.targetAbs)
			candHasPoster := false
			for _, f := range movableFiles {
				if isPosterFileName(strings.ToLower(f)) {
					candHasPoster = true
					break
				}
			}
			missingPoster := !targetHasPoster && !candHasPoster

			misplacedRel, _ := filepath.Rel(absRoot, candAbs)
			targetRel, _ := filepath.Rel(absRoot, ri.targetAbs)

			entry := MisplacedArtworkEntry{
				ItemID:             ri.item.ID,
				Number:             ri.item.Number,
				Title:              firstNonEmpty(ri.item.TranslatedTitle, ri.item.Title, ri.item.OriginalTitle),
				CategoryID:         ri.item.CategoryID,
				MisplacedDir:       filepath.ToSlash(misplacedRel),
				TargetDir:          filepath.ToSlash(targetRel),
				TargetExists:       targetExists,
				TargetHasStrm:      targetHasStrm,
				Files:              movableFiles,
				MissingLocalPoster: missingPoster,
				CanRemoveDir:       canRemoveDir,
				SkipReason:         skipReason,
			}
			preview.Items = append(preview.Items, entry)
			preview.MisplacedDirs++
			preview.MovableFiles += len(movableFiles)
			if missingPoster {
				preview.MissingLocalPosters++
			}
			plans = append(plans, misplacedRepairPlan{
				item:      ri.item,
				entry:     entry,
				candAbs:   candAbs,
				targetAbs: ri.targetAbs,
			})
		}
	}

	return &misplacedScanContext{
		cfg:              cfg,
		absRoot:          absRoot,
		realRoot:         realRoot,
		canonicalTargets: canonicalTargets,
		protectedDirs:    protectedDirs,
		preview:          preview,
		plans:            plans,
	}, nil
}

func (s *Service) listAllMediaItems(ctx context.Context) ([]db.MediaItem, error) {
	const pageSize = 500
	var out []db.MediaItem
	for page := 1; ; page++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		batch, total, err := s.db.QueryMediaItems(ctx, db.MediaFilter{
			Page:     page,
			PageSize: pageSize,
		})
		if err != nil {
			return nil, err
		}
		if len(batch) == 0 {
			break
		}
		out = append(out, batch...)
		if len(out) >= total || len(batch) < pageSize {
			break
		}
	}
	return out, nil
}

func buildProtectedStrmDirs(cfg config.AppConfig, absRoot string, allItems []db.MediaItem) map[string]bool {
	protected := map[string]bool{
		localPathKey(absRoot): true,
	}
	addRel := func(rel string) {
		rel = strings.TrimSpace(rel)
		if rel == "" {
			return
		}
		if dir, err := cover.ResolveLocalStrmDir(absRoot, rel); err == nil {
			protected[localPathKey(filepath.Clean(dir))] = true
		}
	}
	for _, cat := range cfg.Categories {
		addRel(strm.CategorySubdirName(cfg, cat.ID))
	}
	for _, item := range allItems {
		if strings.TrimSpace(item.CategoryID) != "" {
			addRel(strm.CategorySubdirName(cfg, item.CategoryID))
		}
	}
	for _, extra := range cfg.Strm.ExtraSyncDirs {
		if !extra.Enabled {
			continue
		}
		sub := strings.TrimSpace(extra.LocalSubdir)
		if sub == "" && strings.TrimSpace(extra.CloudDir) != "" {
			sub = path.Base(cleanSlash(extra.CloudDir))
		}
		addRel(sub)
	}
	for _, rule := range cfg.Strm.PrefixRules {
		addRel(rule.LocalSubdir)
	}
	return protected
}

func (s *Service) collectMisplacedCandidates(
	ctx context.Context,
	cfg config.AppConfig,
	absRoot string,
	item db.MediaItem,
	root *db.LibraryRoot,
	canonicalRel string,
	targetAbs string,
	protectedDirs map[string]bool,
	canonicalTargets map[string]bool,
) []string {
	targetKey := localPathKey(targetAbs)
	seen := make(map[string]bool)
	cands := make([]string, 0, 8)

	addAbs := func(candAbs string) {
		candAbs = filepath.Clean(candAbs)
		if !isStrictlyInsidePath(absRoot, candAbs) {
			return
		}
		key := localPathKey(candAbs)
		if key == targetKey || seen[key] || protectedDirs[key] || canonicalTargets[key] {
			return
		}
		// Never treat an ancestor directory of the canonical target as a misplaced folder.
		if isStrictlyInsidePath(candAbs, targetAbs) {
			return
		}
		seen[key] = true
		cands = append(cands, candAbs)
	}
	addRel := func(rel string) {
		rel = strings.Trim(strings.ReplaceAll(strings.TrimSpace(rel), `\`, "/"), "/")
		if rel == "" || rel == "." || rel == ".." {
			return
		}
		if dir, err := cover.ResolveLocalStrmDir(absRoot, rel); err == nil {
			addAbs(dir)
		}
	}

	catSub := strm.CategorySubdirName(cfg, item.CategoryID)
	leaf := ""
	if cleaned := cleanSlash(item.TargetDir); cleaned != "" && cleaned != "/" {
		if b := path.Base(cleaned); b != "" && b != "." && b != ".." && b != "/" {
			leaf = b
		}
	}

	// 1. <catSubdir>/<leaf> (e.g. lost actor directory under preserve_category)
	if catSub != "" && leaf != "" {
		addRel(catSub + "/" + leaf)
	}
	// 2. <leaf> (flat at output root)
	if leaf != "" {
		addRel(leaf)
	}
	// 3. canonicalRel with leading <catSubdir>/ stripped
	if catSub != "" {
		if first, rest, ok := strings.Cut(strings.Trim(canonicalRel, "/"), "/"); ok && strings.EqualFold(first, catSub) && rest != "" {
			addRel(rest)
		}
	}
	// 4. Legacy relativeDir(root, targetDir) variations + prefix_map double-nesting
	if oldRel := strings.Trim(relativeDir(root, item.TargetDir), "/"); oldRel != "" {
		if catSub != "" {
			addRel(catSub + "/" + oldRel)
		}
		addRel(oldRel)
		if canonicalRel != "" {
			addRel(strings.Trim(canonicalRel, "/") + "/" + oldRel)
		}
	}
	// 5. Recorded media_assets local_path inside absRoot whose parent differs from targetAbs
	if assets, err := s.db.ListMediaAssets(ctx, item.ID); err == nil {
		for _, a := range assets {
			lp := strings.TrimSpace(a.LocalPath)
			if lp == "" {
				continue
			}
			assetAbs := filepath.Clean(filepath.FromSlash(lp))
			if !filepath.IsAbs(assetAbs) || !isStrictlyInsidePath(absRoot, assetAbs) {
				continue
			}
			parent := filepath.Dir(assetAbs)
			if strings.EqualFold(filepath.Base(parent), "extrafanart") {
				parent = filepath.Dir(parent)
			}
			addAbs(parent)
		}
	}

	return cands
}

func inspectMisplacedCandidateDir(absRoot, realRoot, candAbs string) (files []string, canRemoveDir bool, skipReason string, ok bool) {
	if !isStrictlyInsidePath(absRoot, candAbs) {
		return nil, false, "", false
	}
	lstat, err := os.Lstat(candAbs)
	if err != nil || !lstat.IsDir() || lstat.Mode()&os.ModeSymlink != 0 {
		return nil, false, "", false
	}
	realCand, err := filepath.EvalSymlinks(candAbs)
	if err != nil {
		return nil, false, "", false
	}
	realCand = filepath.Clean(realCand)
	if !isStrictlyInsidePath(realRoot, realCand) {
		return nil, false, "", false
	}

	entries, err := os.ReadDir(candAbs)
	if err != nil || len(entries) == 0 {
		return nil, false, "", false
	}

	movable := make([]string, 0, len(entries))
	hasUnknown := false

	for _, de := range entries {
		name := de.Name()
		full := filepath.Join(candAbs, name)
		st, lerr := os.Lstat(full)
		if lerr != nil || st.Mode()&os.ModeSymlink != 0 {
			// Hard-skip any directory containing symlinks or unreadable entries.
			return nil, false, "", false
		}
		if st.IsDir() {
			if strings.EqualFold(name, "extrafanart") {
				realSub, serr := filepath.EvalSymlinks(full)
				if serr != nil || !isStrictlyInsidePath(realCand, filepath.Clean(realSub)) {
					return nil, false, "", false
				}
				subEntries, rerr := os.ReadDir(full)
				if rerr != nil {
					return nil, false, "", false
				}
				for _, se := range subEntries {
					subFull := filepath.Join(full, se.Name())
					sst, slerr := os.Lstat(subFull)
					if slerr != nil || sst.Mode()&os.ModeSymlink != 0 {
						return nil, false, "", false
					}
					if sst.IsDir() {
						hasUnknown = true
						continue
					}
					if strings.EqualFold(filepath.Ext(se.Name()), ".strm") || isFeatureVideoName(se.Name()) {
						return nil, false, "", false
					}
					if isImageName(se.Name()) {
						movable = append(movable, name+"/"+se.Name())
					} else {
						hasUnknown = true
					}
				}
				continue
			}
			hasUnknown = true
			continue
		}

		if strings.EqualFold(filepath.Ext(name), ".strm") || isFeatureVideoName(name) {
			return nil, false, "", false
		}
		if isMovableMisplacedFile(name) {
			movable = append(movable, name)
		} else {
			hasUnknown = true
		}
	}

	if len(movable) == 0 {
		return nil, false, "", false
	}
	slices.Sort(movable)
	canRemove := !hasUnknown
	reason := ""
	if !canRemove {
		reason = "目录包含其他非元数据文件，将保留原目录仅迁移封面"
	}
	return movable, canRemove, reason, true
}

func inspectCanonicalTargetDir(targetAbs string) (exists bool, hasStrm bool, hasPoster bool) {
	st, err := os.Stat(targetAbs)
	if err != nil || !st.IsDir() {
		return false, false, false
	}
	exists = true
	entries, err := os.ReadDir(targetAbs)
	if err != nil {
		return exists, false, false
	}
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		lower := strings.ToLower(de.Name())
		if strings.HasSuffix(lower, ".strm") {
			hasStrm = true
		}
		if isPosterFileName(lower) {
			if info, ierr := de.Info(); ierr == nil && info.Size() > 0 {
				hasPoster = true
			}
		}
	}
	return exists, hasStrm, hasPoster
}

func (s *Service) executeMisplacedPlan(
	ctx context.Context,
	sc *misplacedScanContext,
	plan misplacedRepairPlan,
	opts MisplacedArtworkRepairOptions,
	res *MisplacedArtworkRepairResult,
) error {
	if !isStrictlyInsidePath(sc.absRoot, plan.targetAbs) {
		return fmt.Errorf("拒绝写入越界目标目录: %s", plan.entry.TargetDir)
	}
	if err := ensureLocalDirSafe(sc.absRoot, sc.realRoot, plan.targetAbs); err != nil {
		return err
	}
	if err := ensureExistingDirSafe(sc.absRoot, sc.realRoot, plan.candAbs); err != nil {
		return err
	}
	if err := os.MkdirAll(plan.targetAbs, 0o755); err != nil {
		return fmt.Errorf("创建目标目录失败: %w", err)
	}
	if err := ensureExistingDirSafe(sc.absRoot, sc.realRoot, plan.targetAbs); err != nil {
		return err
	}

	existingAssets, _ := s.db.ListMediaAssets(ctx, plan.item.ID)
	assetByKindKey := make(map[string]db.MediaAsset, len(existingAssets))
	for _, a := range existingAssets {
		assetByKindKey[strings.ToLower(a.Kind)+"|"+strings.ToLower(a.AssetKey)] = a
	}

	var firstErr error
	didWork := false

	for _, relFile := range plan.entry.Files {
		srcPath := filepath.Join(plan.candAbs, filepath.FromSlash(relFile))
		dstPath := filepath.Join(plan.targetAbs, filepath.FromSlash(relFile))
		if !isStrictlyInsidePath(plan.candAbs, srcPath) || !isStrictlyInsidePath(plan.targetAbs, dstPath) {
			firstErr = fmt.Errorf("拒绝处理越界文件路径: %s", relFile)
			continue
		}
		srcStat, lerr := os.Lstat(srcPath)
		if lerr != nil {
			if errors.Is(lerr, os.ErrNotExist) {
				continue
			}
			firstErr = lerr
			continue
		}
		if srcStat.IsDir() || srcStat.Mode()&os.ModeSymlink != 0 {
			firstErr = fmt.Errorf("跳过非法源文件或符号链接: %s", relFile)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			firstErr = fmt.Errorf("创建目标子目录失败: %w", err)
			continue
		}
		if err := ensureExistingDirSafe(sc.absRoot, sc.realRoot, filepath.Dir(dstPath)); err != nil {
			firstErr = err
			continue
		}

		dstStat, dstErr := os.Lstat(dstPath)
		if dstErr == nil {
			if dstStat.IsDir() || dstStat.Mode()&os.ModeSymlink != 0 {
				firstErr = fmt.Errorf("目标路径为目录或符号链接，跳过: %s", relFile)
				continue
			}
			if dstStat.Size() > 0 && !opts.OverwriteExisting {
				if rmErr := os.Remove(srcPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
					firstErr = fmt.Errorf("删除错位冗余文件失败 (%s): %w", relFile, rmErr)
					continue
				}
				res.SkippedFiles++
				didWork = true
				s.upsertMovedLocalAsset(ctx, &plan.item, relFile, dstPath, assetByKindKey)
				continue
			}
		} else if !errors.Is(dstErr, os.ErrNotExist) {
			firstErr = dstErr
			continue
		}

		if err := moveLocalFileAtomic(srcPath, dstPath); err != nil {
			firstErr = fmt.Errorf("迁移文件 %s 失败: %w", relFile, err)
			continue
		}
		res.MovedFiles++
		didWork = true
		s.upsertMovedLocalAsset(ctx, &plan.item, relFile, dstPath, assetByKindKey)
	}

	if opts.SyncMissingPoster {
		_, _, hasPosterNow := inspectCanonicalTargetDir(plan.targetAbs)
		if !hasPosterNow {
			synced, syncWarn, syncErr := s.syncMissingLocalPosterOffline(ctx, sc.cfg, &plan.item, plan.targetAbs, assetByKindKey)
			if syncWarn != "" {
				res.Warnings = append(res.Warnings, syncWarn)
			}
			if syncErr != nil {
				if firstErr == nil {
					firstErr = syncErr
				}
			} else if synced {
				res.PostersSynced++
				didWork = true
			}
		}
	}

	// Clean empty extrafanart subdirectory inside candAbs if present.
	extraDir := filepath.Join(plan.candAbs, "extrafanart")
	if est, eerr := os.Lstat(extraDir); eerr == nil && est.IsDir() && est.Mode()&os.ModeSymlink == 0 {
		if entries, rerr := os.ReadDir(extraDir); rerr == nil && len(entries) == 0 {
			_ = os.Remove(extraDir)
		}
	}

	// Remove empty shell misplaced directory only when safe and strictly inside absRoot.
	if plan.entry.CanRemoveDir && firstErr == nil {
		candKey := localPathKey(plan.candAbs)
		if isStrictlyInsidePath(sc.absRoot, plan.candAbs) && !sc.protectedDirs[candKey] && !sc.canonicalTargets[candKey] {
			if rem, rerr := os.ReadDir(plan.candAbs); rerr == nil && len(rem) == 0 {
				if rmErr := os.Remove(plan.candAbs); rmErr == nil {
					res.RemovedDirs++
				} else if !errors.Is(rmErr, os.ErrNotExist) {
					res.Warnings = append(res.Warnings, fmt.Sprintf("删除空错位目录 %s 失败: %v", plan.entry.MisplacedDir, rmErr))
				}
			}
		}
	}

	if firstErr != nil {
		return firstErr
	}
	if didWork {
		res.RepairedItems++
	}
	return nil
}

func (s *Service) syncMissingLocalPosterOffline(
	ctx context.Context,
	cfg config.AppConfig,
	item *db.MediaItem,
	targetAbs string,
	assetByKindKey map[string]db.MediaAsset,
) (bool, string, error) {
	var posterBytes []byte
	var fanartBytes []byte

	// 1. Try WebUI local cache first.
	if s.cover != nil {
		if b, err := s.cover.ReadCache(cover.CachePosterName(cacheKeyID(item.ID))); err == nil && len(b) > 0 {
			posterBytes = b
		} else if item.HistoryID > 0 {
			if b, err := s.cover.ReadCache(cover.CachePosterName(item.HistoryID)); err == nil && len(b) > 0 {
				posterBytes = b
			}
		}
	}

	// 2. Fallback to local fanart or thumb inside targetAbs.
	if len(posterBytes) == 0 {
		artCfg := effectiveArtworkConfig(cfg, item.CategoryID)
		artOpts := artworkOptsForItem(artCfg, item)
		for _, candName := range []string{"fanart.jpg", "fanart.jpeg", "fanart.png", "thumb.jpg", "thumb.jpeg", "thumb.png"} {
			p := filepath.Join(targetAbs, candName)
			st, serr := os.Lstat(p)
			if serr != nil || st.IsDir() || st.Mode()&os.ModeSymlink != 0 || st.Size() <= 0 || st.Size() > maxArtworkReadBytes {
				continue
			}
			raw, rerr := os.ReadFile(p)
			if rerr != nil || len(raw) == 0 {
				continue
			}
			img, derr := artwork.DecodeImage(raw)
			if derr != nil {
				continue
			}
			rendered, renErr := artwork.RenderArtwork(nil, img, artOpts)
			if renErr != nil || len(rendered.PosterJPEG) == 0 {
				continue
			}
			posterBytes = rendered.PosterJPEG
			if strings.HasPrefix(candName, "fanart.") {
				fanartBytes = rendered.FanartJPEG
			}
			break
		}
	}

	if len(posterBytes) == 0 {
		return false, fmt.Sprintf("[%s] 本地缺少可用缓存或背景图，未能离线补齐 poster.jpg", firstNonEmpty(item.Number, item.Title, fmt.Sprintf("#%d", item.ID))), nil
	}

	posterPath := filepath.Join(targetAbs, "poster.jpg")
	if err := writeFileAtomic(posterPath, posterBytes); err != nil {
		return false, "", fmt.Errorf("写入本地 poster.jpg 失败: %w", err)
	}

	cacheFile := s.saveArtworkCache(item.ID, posterBytes, fanartBytes)
	st, _ := os.Stat(posterPath)
	var mtime int64
	if st != nil {
		mtime = st.ModTime().Unix()
	}
	fp := fmt.Sprintf("sha256:%x", sha256.Sum256(posterBytes))

	var w, h int
	if img, err := artwork.DecodeImage(posterBytes); err == nil && img != nil {
		w, h = img.Bounds().Dx(), img.Bounds().Dy()
	}

	prev := assetByKindKey["poster|poster"]
	sourceURL := strings.TrimSpace(prev.SourceURL)
	if sourceURL == "" {
		sourceURL = "local_strm"
	}
	provider := firstNonEmpty(prev.Provider, item.Provider)
	if cacheFile == "" {
		cacheFile = prev.CacheFile
	}

	s.recordAssetWithMeta(ctx, item.ID, "poster", "poster", sourceURL, filepath.ToSlash(posterPath), prev.CloudFileID, cacheFile, "present", provider, "", w, h, int64(len(posterBytes)), mtime, fp)
	return true, "", nil
}

func (s *Service) upsertMovedLocalAsset(
	ctx context.Context,
	item *db.MediaItem,
	relFile string,
	dstPath string,
	assetByKindKey map[string]db.MediaAsset,
) {
	if s.db == nil || item == nil {
		return
	}
	kind, key, ok := assetKindKeyForRelFile(relFile)
	if !ok {
		return
	}
	st, err := os.Stat(dstPath)
	if err != nil || st.IsDir() {
		return
	}
	fp, _ := fileSHA256Fingerprint(dstPath)

	prev := assetByKindKey[strings.ToLower(kind)+"|"+strings.ToLower(key)]
	sourceURL := strings.TrimSpace(prev.SourceURL)
	if sourceURL == "" {
		sourceURL = "local_strm"
	}
	provider := firstNonEmpty(prev.Provider, item.Provider)
	_ = s.db.UpsertMediaAsset(ctx, &db.MediaAsset{
		MediaItemID: item.ID,
		Kind:        kind,
		AssetKey:    key,
		SourceURL:   sourceURL,
		LocalPath:   filepath.ToSlash(dstPath),
		CloudFileID: prev.CloudFileID,
		CacheFile:   prev.CacheFile,
		Width:       prev.Width,
		Height:      prev.Height,
		Size:        st.Size(),
		Mtime:       st.ModTime().Unix(),
		Fingerprint: fp,
		Status:      "present",
		Provider:    provider,
		ErrorMsg:    "",
	})
}

func assetKindKeyForRelFile(relFile string) (kind, key string, ok bool) {
	slash := strings.ReplaceAll(strings.TrimSpace(relFile), `\`, "/")
	lower := strings.ToLower(slash)
	if strings.HasPrefix(lower, "extrafanart/") {
		base := slash[len("extrafanart/"):]
		if base == "" || strings.Contains(base, "/") {
			return "", "", false
		}
		return "extrafanart", base, true
	}
	switch {
	case isPosterFileName(lower):
		return "poster", "poster", true
	case lower == "thumb.jpg" || lower == "thumb.jpeg" || lower == "thumb.png":
		return "thumb", "thumb", true
	case lower == "fanart.jpg" || lower == "fanart.jpeg" || lower == "fanart.png":
		return "fanart", "fanart", true
	case lower == "trailer.mp4" || lower == "trailer.mkv" || lower == "trailer.webm":
		return "trailer", "trailer", true
	case strings.HasSuffix(lower, ".nfo") && len(lower) > 4:
		return "nfo", "nfo", true
	case strm.IsSubtitle(slash):
		return "subtitle", slash, true
	default:
		return "", "", false
	}
}

func isPosterFileName(lower string) bool {
	return lower == "poster.jpg" || lower == "poster.jpeg" || lower == "poster.png"
}

func isMovableMisplacedFile(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	switch lower {
	case "poster.jpg", "poster.jpeg", "poster.png",
		"thumb.jpg", "thumb.jpeg", "thumb.png",
		"fanart.jpg", "fanart.jpeg", "fanart.png",
		"movie.nfo",
		"trailer.mp4", "trailer.mkv", "trailer.webm":
		return true
	}
	if strings.HasSuffix(lower, ".nfo") && len(lower) > 4 {
		return true
	}
	return strm.IsSubtitle(name)
}

func localPathKey(p string) string {
	c := filepath.Clean(strings.TrimSpace(p))
	if runtime.GOOS == "windows" {
		return strings.ToLower(c)
	}
	return c
}

func isStrictlyInsidePath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func ensureExistingDirSafe(absRoot, realRoot, dir string) error {
	if !isStrictlyInsidePath(absRoot, dir) {
		return fmt.Errorf("拒绝访问根目录之外的路径: %s", dir)
	}
	lstat, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !lstat.IsDir() || lstat.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("拒绝访问非目录或符号链接路径: %s", dir)
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	realDir = filepath.Clean(realDir)
	if !isStrictlyInsidePath(realRoot, realDir) {
		return fmt.Errorf("拒绝访问符号链接越界路径: %s", dir)
	}
	return nil
}

func ensureLocalDirSafe(absRoot, realRoot, targetDir string) error {
	if !isStrictlyInsidePath(absRoot, targetDir) {
		return fmt.Errorf("拒绝写入根目录之外的路径: %s", targetDir)
	}
	// Walk upward from targetDir to absRoot verifying existing ancestors are not symlinks escaping realRoot.
	probe := filepath.Clean(targetDir)
	for {
		if localPathKey(probe) == localPathKey(absRoot) {
			return nil
		}
		if st, err := os.Lstat(probe); err == nil {
			if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
				return fmt.Errorf("目标路径包含符号链接或非目录: %s", probe)
			}
			realProbe, evalErr := filepath.EvalSymlinks(probe)
			if evalErr != nil {
				return evalErr
			}
			realProbe = filepath.Clean(realProbe)
			if realProbe != realRoot && !isStrictlyInsidePath(realRoot, realProbe) {
				return fmt.Errorf("目标路径符号链接越界: %s", targetDir)
			}
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return fmt.Errorf("无法校验目标目录路径: %s", targetDir)
		}
		probe = parent
	}
}

func moveLocalFileAtomic(srcPath, dstPath string) error {
	if err := os.Rename(srcPath, dstPath); err == nil {
		return nil
	}
	data, err := os.ReadFile(srcPath)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(dstPath, data); err != nil {
		return err
	}
	return os.Remove(srcPath)
}

func writeFileAtomic(dstPath string, data []byte) error {
	dir := filepath.Dir(dstPath)
	tmp, err := os.CreateTemp(dir, ".kurakeep-repair-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil && runtime.GOOS != "windows" {
		return err
	}
	if err := os.Rename(tmpName, dstPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func fileSHA256Fingerprint(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", h.Sum(nil)), nil
}
