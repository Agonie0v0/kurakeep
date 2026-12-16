package engine

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/replacement"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

// isDisplayPathUnder reports whether p equals root or lies below it (slash-normalized, case-insensitive).
func isDisplayPathUnder(root, p string) bool {
	r := strings.ToLower(normalizeDisplaySlash(root))
	q := strings.ToLower(normalizeDisplaySlash(p))
	if r == "" || q == "" {
		return false
	}
	if !strings.HasPrefix(r, "/") {
		r = "/" + r
	}
	if !strings.HasPrefix(q, "/") {
		q = "/" + q
	}
	r = path.Clean(r)
	q = path.Clean(q)
	if r == "/" {
		return true
	}
	return q == r || strings.HasPrefix(q, r+"/")
}

// replacementAllowedForMode reports whether auto-replacement may run for an organize mode: only modes that
// already move the incoming source (move/reorganize) may replace library files.
func replacementAllowedForMode(mode string) bool {
	m := strings.ToLower(strings.TrimSpace(mode))
	return m == "" || m == config.OrganizeModeMove || m == config.OrganizeModeReorganize
}

// findMatchingMediaItemForReplacement returns the single indexed media item matching plan that lives on the
// same storage scope, in the same category, inside the effective target library root libRef.
// ambiguous=true when more than one item qualifies.
func (e *Engine) findMatchingMediaItemForReplacement(ctx context.Context, plan *resourcePlan, scope, libRef string) (mi *db.MediaItem, ambiguous bool, err error) {
	if e == nil || e.db == nil || plan == nil || strings.TrimSpace(libRef) == "" {
		return nil, false, nil
	}
	num := strings.TrimSpace(plan.Number)
	if num == "" && plan.Movie != nil {
		num = strings.TrimSpace(plan.Movie.Number)
	}
	providerID := ""
	if plan.Movie != nil {
		providerID = strings.TrimSpace(plan.Movie.ID)
	}
	if num == "" && providerID == "" {
		return nil, false, nil
	}
	seen := make(map[int64]db.MediaItem)
	collect := func(f db.MediaFilter) error {
		items, _, qErr := e.db.QueryMediaItems(ctx, f)
		if qErr != nil {
			return qErr
		}
		for _, it := range items {
			seen[it.ID] = it
		}
		return nil
	}
	if num != "" {
		if err := collect(db.MediaFilter{Query: num, PageSize: 200}); err != nil {
			return nil, false, err
		}
	}
	if strings.TrimSpace(plan.MediaType) != "" {
		if err := collect(db.MediaFilter{CategoryID: plan.MediaType, PageSize: 500}); err != nil {
			return nil, false, err
		}
	}
	wantScope := db.NormalizeStorageScope(scope)
	var hits []db.MediaItem
	for _, it := range seen {
		matched := false
		if num != "" && it.Number != "" && (metadata.SameNumber(it.Number, num) || metadata.CanonicalNumber(it.Number) == metadata.CanonicalNumber(num)) {
			matched = true
		}
		if !matched && num == "" && providerID != "" && strings.EqualFold(strings.TrimSpace(it.ProviderID), providerID) {
			matched = true
		}
		if !matched {
			continue
		}
		if strings.TrimSpace(plan.MediaType) != "" && !strings.EqualFold(strings.TrimSpace(it.CategoryID), strings.TrimSpace(plan.MediaType)) {
			continue
		}
		if itScope := db.NormalizeStorageScope(it.StorageScope); itScope != "" && wantScope != "" && itScope != wantScope {
			continue
		}
		if !isDisplayPathUnder(libRef, it.TargetDir) {
			continue
		}
		hits = append(hits, it)
	}
	switch len(hits) {
	case 0:
		return nil, false, nil
	case 1:
		return &hits[0], false, nil
	default:
		return nil, true, nil
	}
}

// genericSharedAssetName reports sidecar names that are not tied to a specific video stem and therefore are
// shared by every work in the same directory.
func genericSharedAssetName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "movie.nfo", "poster.jpg", "poster.png", "fanart.jpg", "fanart.png", "thumb.jpg", "thumb.png",
		"folder.jpg", "folder.png", "landscape.jpg", "banner.jpg", "clearlogo.png", "extrafanart":
		return true
	}
	return false
}

// assetSharedWithOtherWork reports whether assetPath is referenced by another media item or is a generic
// sidecar inside a directory shared by another indexed work.
func (e *Engine) assetSharedWithOtherWork(ctx context.Context, mi *db.MediaItem, assetPath string, dirShared bool) bool {
	if e == nil || e.db == nil || mi == nil {
		return false
	}
	if n, err := e.db.CountMediaAssetReferences(ctx, assetPath, mi.ID); err != nil || n > 0 {
		return true
	}
	return dirShared && genericSharedAssetName(path.Base(normalizeDisplaySlash(assetPath)))
}

func (e *Engine) buildExistingReplacementVersion(ctx context.Context, mi *db.MediaItem, plan *resourcePlan) (replacement.Version, error) {
	existing := replacement.Version{
		Number:   firstNonEmpty(mi.Number, plan.Number),
		Dir:      mi.TargetDir,
		AssetIDs: make(map[string]string),
	}
	mediaFiles, err := e.db.ListMediaFiles(ctx, mi.ID)
	if err != nil {
		return existing, err
	}
	mediaAssets, err := e.db.ListMediaAssets(ctx, mi.ID)
	if err != nil {
		return existing, err
	}
	dirShared := false
	if n, cErr := e.db.CountOtherMediaItemsInDir(ctx, mi.ID, mi.TargetDir, mi.TargetDirID); cErr != nil || n > 0 {
		dirShared = true
	}
	addAsset := func(p, id string) {
		if strings.TrimSpace(p) == "" || e.assetSharedWithOtherWork(ctx, mi, p, dirShared) {
			return
		}
		for _, a := range existing.Assets {
			if strings.EqualFold(a, p) {
				return
			}
		}
		existing.Assets = append(existing.Assets, p)
		if id != "" {
			existing.AssetIDs[p] = id
		}
	}
	for _, f := range mediaFiles {
		switch f.Kind {
		case "video", "strm":
			fp := ""
			if storage.IsContentHash(f.Fingerprint) {
				fp = f.Fingerprint
			}
			existing.Files = append(existing.Files, replacement.VideoFile{
				Path:        f.FilePath,
				FileID:      f.StorageFileID,
				Size:        f.Size,
				Mtime:       f.Mtime,
				Fingerprint: fp,
				Quality:     mi.QualityTier,
				HasSubtitle: mi.HasSubtitle,
				Part:        f.Part,
			})
			if f.Kind == "strm" && existing.StrmPath == "" {
				existing.StrmPath = f.FilePath
			}
		case "subtitle", "nfo":
			addAsset(f.FilePath, f.StorageFileID)
		}
	}
	for _, a := range mediaAssets {
		if a.Status == "present" && a.LocalPath != "" {
			addAsset(a.LocalPath, a.CloudFileID)
		}
	}
	return existing, nil
}

func buildIncomingReplacementVersion(unitItem inboxWorkItem, plan *resourcePlan, mi *db.MediaItem, isPathBased bool) replacement.Version {
	unitEntry := unitItem.entry
	incomingDir := ""
	if unitEntry.IsDir {
		if isPathBased && strings.HasPrefix(unitEntry.ID, "/") {
			incomingDir = unitEntry.ID
		} else {
			incomingDir = joinDisplayPath(unitItem.inboxRef, unitEntry.Name)
		}
	}
	incoming := replacement.Version{
		Number:   firstNonEmpty(plan.Number, mi.Number),
		Dir:      incomingDir,
		AssetIDs: make(map[string]string),
	}
	for _, m := range plan.Moves {
		fp := m.Source.ID
		if !isPathBased || !strings.HasPrefix(fp, "/") {
			baseDir := firstNonEmpty(incomingDir, unitItem.inboxRef)
			fp = joinDisplayPath(baseDir, m.Source.Name)
		}
		if cleaner.IsVideo(m.Source.Name) {
			vp := jav.ParseName(m.Source.Name)
			qTier := firstNonEmpty(cleaner.ParseQualityFromNames(m.Source.Name, unitEntry.Name).Tier, plan.Quality.Tier)
			hasSub := plan.Parsed.HasChineseSub || plan.HasLocalSub || vp.HasChineseSub
			incoming.Files = append(incoming.Files, replacement.VideoFile{
				Path:        fp,
				FileID:      m.Source.ID,
				Size:        m.Source.Size,
				Mtime:       m.Source.Mtime,
				Quality:     qTier,
				HasSubtitle: hasSub,
				Part:        vp.Part,
			})
		} else if jav.ParseSubtitle(m.Source.Name).IsSub || subtitle.ParseSubtitleFile(m.Source.Name).IsSubtitle {
			incoming.Assets = append(incoming.Assets, fp)
			incoming.AssetIDs[fp] = m.Source.ID
		}
	}
	return incoming
}

// replacementKeptFiles returns installed file names (videos ordered by part, then subtitles) and the primary
// video's storage ID / size from an Execute result.
func replacementKeptFiles(res *replacement.Result) (kept []string, primaryID string, primarySize int64) {
	if res == nil {
		return nil, "", 0
	}
	if len(res.InstalledFiles) > 0 {
		for _, f := range res.InstalledFiles {
			if f.Kind == replacement.KindVideo && primaryID == "" {
				primaryID = firstNonEmpty(f.FileID, f.Path)
				primarySize = f.Size
			}
		}
		if len(res.KeptFiles) > 0 {
			kept = append([]string(nil), res.KeptFiles...)
		} else {
			for _, f := range res.InstalledFiles {
				if f.Name != "" {
					kept = append(kept, f.Name)
				}
			}
		}
	}
	if len(kept) == 0 {
		type inst struct {
			name string
			id   string
			size int64
			part int
		}
		var videos []inst
		var others []string
		for _, mv := range res.Moves {
			if mv.Action != replacement.ActionInstall {
				continue
			}
			name := firstNonEmpty(mv.Name, path.Base(normalizeDisplaySlash(mv.DestPath)))
			if name == "" {
				continue
			}
			if mv.Kind == replacement.KindVideo || cleaner.IsVideo(name) {
				videos = append(videos, inst{name: name, id: firstNonEmpty(mv.MovedID, mv.DestPath), size: mv.Size, part: jav.ParseName(name).Part})
			} else {
				others = append(others, name)
			}
		}
		sort.SliceStable(videos, func(i, j int) bool {
			if videos[i].part != videos[j].part {
				return videos[i].part < videos[j].part
			}
			return videos[i].name < videos[j].name
		})
		for _, v := range videos {
			kept = append(kept, v.name)
		}
		kept = append(kept, others...)
		if len(videos) > 0 && primaryID == "" {
			primaryID, primarySize = videos[0].id, videos[0].size
		}
	}
	if res.Record != nil {
		if primaryID == "" {
			primaryID = res.Record.NewFileID
		}
		if primarySize == 0 {
			primarySize = res.Record.NewSize
		}
		if len(kept) == 0 && res.Record.NewPath != "" {
			kept = []string{path.Base(res.Record.NewPath)}
		}
	}
	return kept, primaryID, primarySize
}

type replacementHistoryInput struct {
	RunID        int64
	MediaType    string
	OriginalName string
	SourcePath   string
	Number       string
	Suffix       string
	Message      string
}

func (e *Engine) insertReplacementHistory(ctx context.Context, in replacementHistoryInput, mi *db.MediaItem, res *replacement.Result) *db.HistoryItem {
	kept, primaryID, primarySize := replacementKeptFiles(res)
	var newQuality, oldQuality string
	if res != nil && res.Record != nil {
		newQuality = res.Record.NewQuality
		oldQuality = res.Record.OldQuality
	}
	msg := in.Message
	if msg == "" {
		msg = fmt.Sprintf("自动洗版完成: %s -> %s", firstNonEmpty(oldQuality, "未知"), firstNonEmpty(newQuality, "未知"))
	}
	hist := &db.HistoryItem{
		RunID:         in.RunID,
		Ts:            e.nowFn().Unix(),
		DryRun:        false,
		MediaType:     firstNonEmpty(in.MediaType, mi.CategoryID),
		Action:        "replaced",
		OriginalName:  in.OriginalName,
		SourcePath:    in.SourcePath,
		JavNumber:     firstNonEmpty(in.Number, mi.Number),
		JavSuffix:     in.Suffix,
		JavTitle:      mi.Title,
		TargetDir:     mi.TargetDir,
		TargetDirID:   mi.TargetDirID,
		PrimaryFileID: primaryID,
		KeptFiles:     kept,
		FileSize:      primarySize,
		QualityTier:   newQuality,
		Message:       msg,
	}
	if e.db != nil {
		var syncedItem *db.MediaItem
		var syncedFiles []db.MediaFile
		if res != nil && res.MediaSynced && mi.ID > 0 {
			syncedItem, _ = e.db.GetMediaItem(ctx, mi.ID)
			syncedFiles, _ = e.db.ListMediaFiles(ctx, mi.ID)
		}
		_ = e.db.InsertHistory(context.Background(), hist)
		// Preserve exact multi-part FileSize / QualityTier / media_files (Mtime, SHA-256) written by replSvc.Execute.
		if syncedItem != nil {
			_ = e.db.UpsertMediaItem(context.Background(), syncedItem)
			_ = e.db.ReplaceMediaFilesForItem(context.Background(), syncedItem.ID, syncedFiles)
		}
	}
	return hist
}

// enrichIngestedMediaIdentity stamps StorageScope on the v2 media_item created by InsertHistory and
// populates Mtime + SHA-256 Fingerprint on local media_files so subsequent replacement checks have full identity.
func (e *Engine) enrichIngestedMediaIdentity(ctx context.Context, cfg config.AppConfig, client storage.Client, hist *db.HistoryItem) {
	if e == nil || e.db == nil || hist == nil || hist.DryRun || hist.ID <= 0 {
		return
	}
	scope := storageInstanceID(cfg, client)
	if scope == "" && client == nil {
		return
	}
	items, _, err := e.db.QueryMediaItems(ctx, db.MediaFilter{CategoryID: hist.MediaType, PageSize: 200})
	if err != nil {
		return
	}
	var target *db.MediaItem
	for i := range items {
		if items[i].HistoryID == hist.ID {
			target = &items[i]
			break
		}
	}
	if target == nil {
		return
	}
	if scope != "" && target.StorageScope == "" {
		target.StorageScope = scope
		_ = e.db.UpsertMediaItem(ctx, target)
	}
	if client == nil {
		return
	}
	files, fErr := e.db.ListMediaFiles(ctx, target.ID)
	if fErr != nil || len(files) == 0 {
		return
	}
	for i := range files {
		f := files[i]
		if f.Kind != "video" && f.Kind != "strm" {
			continue
		}
		ref := firstNonEmpty(f.StorageFileID, f.FilePath)
		if ref == "" {
			continue
		}
		ident, ok := captureFileIdentity(ctx, client, ref)
		if !ok {
			continue
		}
		changed := false
		if ident.Size > 0 && f.Size == 0 {
			f.Size = ident.Size
			changed = true
		}
		if ident.Mtime != 0 && f.Mtime != ident.Mtime {
			f.Mtime = ident.Mtime
			changed = true
		}
		if storage.IsContentHash(ident.Fingerprint) && f.Fingerprint != ident.Fingerprint {
			f.Fingerprint = ident.Fingerprint
			changed = true
		}
		if changed {
			_ = e.db.UpsertMediaFile(ctx, &f)
		}
	}
}

func (e *Engine) tryAutoReplaceOnIngest(
	ctx context.Context,
	rec *db.RunRecord,
	cfg config.AppConfig,
	client storage.Client,
	pacer *storage.Pacer,
	backend string,
	unitItem inboxWorkItem,
	unitFiles []storage.Entry,
	plan *resourcePlan,
	libRef string,
	dryRun bool,
	reserved map[string]struct{},
	isPathBased bool,
	dismissedMap map[string]int64,
	tgPromptsSent *int,
	scope *ScopedOrganizeRequest,
) (handled bool, handledAll bool, err error) {
	// Non-destructive modes (copy/hardlink/symlink/inplace) never move or recycle library/source files.
	if !replacementAllowedForMode(plan.OrganizeMode) {
		return false, false, nil
	}
	instanceID := storageInstanceID(cfg, client)
	mi, ambiguous, err := e.findMatchingMediaItemForReplacement(ctx, plan, instanceID, libRef)
	if err != nil {
		return false, false, err
	}
	unitEntry := unitItem.entry
	if ambiguous {
		reason := "库内存在多个同番号作品，无法确定洗版目标，请人工确认"
		if _, upErr := e.enqueueOrSimulateReview(ctx, rec, cfg, dryRun, backend, unitItem, unitFiles, plan, reason, plan.MediaType, reason, dismissedMap, tgPromptsSent); upErr != nil {
			return true, false, upErr
		}
		return true, false, nil
	}
	if mi == nil {
		return false, false, nil
	}

	existing, err := e.buildExistingReplacementVersion(ctx, mi, plan)
	if err != nil {
		return false, false, err
	}
	if len(existing.Files) == 0 {
		return false, false, nil
	}
	incoming := buildIncomingReplacementVersion(unitItem, plan, mi, isPathBased)
	if len(incoming.Files) == 0 {
		return false, false, nil
	}

	replSvc := e.NewReplacementService(client, cfg.Replacement)
	replSvc.Pacer = pacer
	replPlan, pErr := replSvc.Preview(ctx, replacement.PreviewRequest{
		Existing:    existing,
		Incoming:    incoming,
		LibraryRoot: libRef,
		MediaItemID: mi.ID,
	})
	if pErr != nil {
		return false, false, pErr
	}

	autoOK, autoWhy := replSvc.CanAutoExecute(replPlan)
	if autoOK && !dryRun && !cfg.Engine.PreviewBeforeLive {
		replPlan.RequireContentIdentity = true
		replRes, execErr := replSvc.Execute(ctx, replPlan, mi.ID)
		if execErr != nil {
			return true, false, execErr
		}
		junkDeleted := 0
		if unitEntry.IsDir && isDestructiveOrganizeMode(plan.OrganizeMode) {
			if len(plan.Junk) > 0 {
				junkIDs := make([]string, 0, len(plan.Junk))
				for _, j := range plan.Junk {
					junkIDs = append(junkIDs, j.ID)
				}
				if dErr := client.Delete(ctx, junkIDs, pacer, "清理洗版垃圾文件: "+unitEntry.Name); dErr != nil {
					return true, false, dErr
				}
				junkDeleted = len(junkIDs)
			}
			if !isReservedDirEntry(unitEntry.ID, true, reserved, isPathBased) {
				if canDel, checkErr := canSafelyDeleteLiveSourceDir(ctx, client, unitEntry.ID, reserved, isPathBased); checkErr == nil && canDel {
					_ = client.Delete(ctx, []string{unitEntry.ID}, pacer, "清理洗版空源目录: "+unitEntry.Name)
				}
			}
		}
		e.insertReplacementHistory(ctx, replacementHistoryInput{
			RunID:        rec.ID,
			MediaType:    plan.MediaType,
			OriginalName: unitEntry.Name,
			SourcePath:   joinDisplayPath(unitItem.inboxRef, unitEntry.Name),
			Number:       plan.Number,
			Suffix:       plan.Suffix,
		}, mi, replRes)
		recordIngestedRunStats(rec, plan.MediaType, junkDeleted)
		e.logf("INFO", plan.MediaType, rec.ID, "自动洗版完成 [%s] %s -> %s", plan.MediaType, unitEntry.Name, existing.Dir)
		return true, true, nil
	}

	if replPlan.Decision == replacement.DecisionReplace {
		reason := "匹配库内已索引作品，等待确认洗版: " + strings.Join(replPlan.Reasons, "; ")
		if autoWhy != "" && replSvc.ShouldAutoExecute(replPlan) {
			reason += "（" + autoWhy + "）"
		}
		enqueued, upErr := e.enqueueOrSimulateReview(ctx, rec, cfg, dryRun, backend, unitItem, unitFiles, plan, reason, plan.MediaType, reason, dismissedMap, tgPromptsSent)
		if upErr != nil {
			return true, false, upErr
		}
		if enqueued && !dryRun {
			normID := normalizeSourceID(backend, unitEntry.ID)
			effRoute := resolveEffectiveRoute(cfg, backend, normID, unitItem.routeHint)
			sk := fmt.Sprintf("%s:%s:%s", backend, effRoute, normID)
			in := planSnapshotInput{
				Cfg:               cfg,
				Backend:           backend,
				SourceDir:         unitItem.inboxRef,
				Entry:             unitEntry,
				Files:             unitFiles,
				Plan:              plan,
				LibDir:            libRef,
				SourcePath:        joinDisplayPath(unitItem.inboxRef, unitEntry.Name),
				Client:            client,
				TaskKind:          snapshotTaskReplacement,
				ReplacementPlan:   replPlan,
				ReplacementItemID: mi.ID,
			}
			in.applyScope(scope)
			e.persistReviewSnapshot(ctx, rec.ID, sk, in)
		}
		return true, false, nil
	}

	rec.SkippedCount++
	msg := "库内已存在相同或更优版本，保留原版: " + strings.Join(replPlan.Reasons, "; ")
	_ = e.db.InsertHistory(context.Background(), &db.HistoryItem{
		RunID:        rec.ID,
		Ts:           e.nowFn().Unix(),
		DryRun:       dryRun,
		MediaType:    plan.MediaType,
		Action:       "skipped",
		OriginalName: unitEntry.Name,
		SourcePath:   joinDisplayPath(unitItem.inboxRef, unitEntry.Name),
		JavNumber:    plan.Number,
		JavSuffix:    plan.Suffix,
		TargetDir:    existing.Dir,
		Message:      msg,
	})
	e.logf("INFO", plan.MediaType, rec.ID, "%s: %s", msg, unitEntry.Name)
	return true, false, nil
}

// executeReplacementSnapshot executes an approved pending replacement snapshot.
func (e *Engine) executeReplacementSnapshot(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	pacer *storage.Pacer,
	planRec *db.OrganizePlanRecord,
	snap *organizePlanSnapshot,
	runID int64,
	dryRun bool,
	reserved map[string]struct{},
	customMsg string,
) (*db.HistoryItem, error) {
	if snap == nil || snap.ReplacementPlan == nil || snap.ReplacementMediaItemID <= 0 {
		return nil, ErrPlanStale
	}
	if !replacementAllowedForMode(snap.OrganizeMode) {
		return nil, fmt.Errorf("整理模式 %s 不允许执行洗版替换", snap.OrganizeMode)
	}
	mi, err := e.db.GetMediaItem(ctx, snap.ReplacementMediaItemID)
	if err != nil || mi == nil {
		return nil, errors.Join(ErrPlanStale, err)
	}
	if lib := firstNonEmpty(snap.ExplicitTargetDir, snap.LibDir); lib != "" && !isDisplayPathUnder(lib, mi.TargetDir) {
		return nil, fmt.Errorf("洗版目标 %s 不在目标库 %s 内，拒绝执行", mi.TargetDir, lib)
	}
	sourcePath := ""
	if planRec != nil {
		sourcePath = planRec.SourcePath
	}
	if sourcePath == "" {
		sourcePath = joinDisplayPath(snap.SourceDir, snap.SourceName)
	}
	if dryRun {
		return &db.HistoryItem{
			RunID:        runID,
			Ts:           e.nowFn().Unix(),
			DryRun:       true,
			MediaType:    firstNonEmpty(snap.CategoryID, mi.CategoryID),
			Action:       "replaced",
			OriginalName: snap.SourceName,
			SourcePath:   sourcePath,
			JavNumber:    snap.Number,
			TargetDir:    mi.TargetDir,
			Message:      firstNonEmpty(customMsg, "洗版预演"),
		}, nil
	}
	svc := e.NewReplacementService(client, cfg.Replacement)
	svc.Pacer = pacer
	res, execErr := svc.Execute(ctx, snap.ReplacementPlan, mi.ID)
	if execErr != nil {
		return nil, execErr
	}
	isPathBased := client != nil && isPathBasedBackend(client.BackendName())
	if snap.IsDir && isDestructiveOrganizeMode(snap.OrganizeMode) && client != nil {
		if len(snap.Junk) > 0 {
			junkIDs := make([]string, 0, len(snap.Junk))
			for _, j := range snap.Junk {
				junkIDs = append(junkIDs, j.ID)
			}
			if dErr := client.Delete(ctx, junkIDs, pacer, "清理洗版垃圾文件: "+snap.SourceName); dErr != nil {
				return nil, dErr
			}
		}
		if snap.SourceID != "" && !isReservedDirEntry(snap.SourceID, true, reserved, isPathBased) {
			if canDel, checkErr := canSafelyDeleteLiveSourceDir(ctx, client, snap.SourceID, reserved, isPathBased); checkErr == nil && canDel {
				_ = client.Delete(ctx, []string{snap.SourceID}, pacer, "清理洗版空源目录: "+snap.SourceName)
			}
		}
	}
	msg := ""
	if res != nil && res.Record != nil {
		msg = fmt.Sprintf("确认洗版完成: %s -> %s", firstNonEmpty(res.Record.OldQuality, "未知"), firstNonEmpty(res.Record.NewQuality, "未知"))
	}
	return e.insertReplacementHistory(ctx, replacementHistoryInput{
		RunID:        runID,
		MediaType:    firstNonEmpty(snap.CategoryID, snap.MediaType),
		OriginalName: snap.SourceName,
		SourcePath:   sourcePath,
		Number:       snap.Number,
		Suffix:       snap.Suffix,
		Message:      msg,
	}, mi, res), nil
}
