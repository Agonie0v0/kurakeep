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
	"github.com/Agonie0v0/kurakeep/internal/replacement"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

// Storage paths may be case-sensitive, even for identically named works.
func isDisplayPathUnder(root, p string) bool {
	r := normalizeDisplaySlash(root)
	q := normalizeDisplaySlash(p)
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

func isAllDigitsString(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func (e *Engine) isMediaItemUnderLib(ctx context.Context, libRef string, item db.MediaItem) bool {
	ref := strings.TrimSpace(libRef)
	if ref == "" {
		return false
	}
	if isDisplayPathUnder(ref, item.TargetDir) {
		return true
	}
	if dirID := strings.TrimSpace(item.TargetDirID); dirID != "" && dirID == ref {
		return true
	}
	if item.RootID > 0 && e != nil && e.db != nil {
		if root, err := e.db.GetLibraryRoot(ctx, item.RootID); err == nil && root != nil {
			rp := strings.TrimSpace(root.RootPath)
			if rp != "" && (strings.EqualFold(rp, ref) || isDisplayPathUnder(ref, rp)) {
				return true
			}
		}
	}
	return false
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
	scope = db.NormalizeStorageScope(scope)
	candidates, err := e.db.ReplacementCandidates(ctx, strings.TrimSpace(plan.MediaType), num, providerID, scope)
	if err != nil {
		return nil, false, err
	}
	var matchID int64
	for _, item := range candidates {
		if !e.isMediaItemUnderLib(ctx, libRef, item) {
			continue
		}
		if matchID != 0 {
			return nil, true, nil
		}
		matchID = item.ID
	}
	if matchID == 0 {
		return nil, false, nil
	}
	mi, err = e.db.GetMediaItem(ctx, matchID)
	return mi, false, err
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
	targetDirID := strings.TrimSpace(mi.TargetDirID)
	var libraryRootID string
	if mi.RootID > 0 && e != nil && e.db != nil {
		if root, err := e.db.GetLibraryRoot(ctx, mi.RootID); err == nil && root != nil {
			if rp := strings.TrimSpace(root.RootPath); isAllDigitsString(rp) {
				libraryRootID = rp
			}
		}
	}
	existing := replacement.Version{
		Number:            firstNonEmpty(mi.Number, plan.Number),
		Dir:               mi.TargetDir,
		DirID:             targetDirID,
		LibraryRootID:     libraryRootID,
		AssetIDs:          make(map[string]string),
		AssetParentDirIDs: make(map[string]string),
		AssetMeta:         make(map[string]replacement.AssetIdentity),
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
	normTargetDir := normalizeDisplaySlash(mi.TargetDir)
	addAsset := func(p, id string, size, mtime int64, fp string) {
		if strings.TrimSpace(p) == "" || e.assetSharedWithOtherWork(ctx, mi, p, dirShared) {
			return
		}
		if !storage.IsContentHash(fp) {
			fp = ""
		}
		key := p
		found := false
		for _, a := range existing.Assets {
			if strings.EqualFold(a, p) {
				key = a
				found = true
				break
			}
		}
		if !found {
			existing.Assets = append(existing.Assets, p)
		}
		if id != "" && existing.AssetIDs[key] == "" {
			existing.AssetIDs[key] = id
		}
		if targetDirID != "" && existing.AssetParentDirIDs[key] == "" {
			if normTargetDir != "" && normalizeDisplaySlash(path.Dir(normalizeDisplaySlash(p))) == normTargetDir {
				existing.AssetParentDirIDs[key] = targetDirID
			}
		}
		meta := existing.AssetMeta[key]
		if meta.ID == "" && id != "" {
			meta.ID = id
		}
		if meta.Size == 0 && size > 0 {
			meta.Size = size
		}
		if meta.Mtime == 0 && mtime != 0 {
			meta.Mtime = mtime
		}
		if meta.Fingerprint == "" && fp != "" {
			meta.Fingerprint = fp
		}
		existing.AssetMeta[key] = meta
	}
	for _, f := range mediaFiles {
		switch f.Kind {
		case "video", "strm":
			fp := ""
			if storage.IsContentHash(f.Fingerprint) {
				fp = f.Fingerprint
			}
			existing.Files = append(existing.Files, replacement.VideoFile{
				Path:          f.FilePath,
				FileID:        f.StorageFileID,
				StorageFileID: f.StorageFileID,
				PickCode:      f.PickCode,
				ParentDirID:   targetDirID,
				Size:          f.Size,
				Mtime:         f.Mtime,
				Fingerprint:   fp,
				Quality:       mi.QualityTier,
				HasSubtitle:   mi.HasSubtitle,
				Part:          f.Part,
			})
			if f.Kind == "strm" && existing.StrmPath == "" {
				existing.StrmPath = f.FilePath
			}
		case "subtitle", "nfo":
			addAsset(f.FilePath, f.StorageFileID, f.Size, f.Mtime, f.Fingerprint)
		}
	}
	for _, a := range mediaAssets {
		if a.Status == "present" && a.LocalPath != "" {
			addAsset(a.LocalPath, a.CloudFileID, a.Size, a.Mtime, a.Fingerprint)
		}
	}
	return existing, nil
}

func buildIncomingReplacementVersion(unitItem inboxWorkItem, plan *resourcePlan, mi *db.MediaItem, backend string, isPathBased bool) replacement.Version {
	unitEntry := unitItem.entry
	incomingDir := ""
	incomingDirID := strings.TrimSpace(unitItem.inboxID)
	if unitEntry.IsDir {
		incomingDirID = strings.TrimSpace(unitEntry.ID)
		if isPathBased && strings.HasPrefix(unitEntry.ID, "/") {
			incomingDir = unitEntry.ID
		} else {
			incomingDir = joinDisplayPath(unitItem.inboxRef, unitEntry.Name)
		}
	}
	incoming := replacement.Version{
		Number:            firstNonEmpty(plan.Number, mi.Number),
		Dir:               incomingDir,
		DirID:             incomingDirID,
		AssetIDs:          make(map[string]string),
		AssetParentDirIDs: make(map[string]string),
		AssetTargetNames:  make(map[string]string),
	}
	for _, m := range plan.Moves {
		fp := m.Source.ID
		if !isPathBased || !strings.HasPrefix(fp, "/") {
			baseDir := firstNonEmpty(incomingDir, unitItem.inboxRef)
			fp = joinDisplayPath(baseDir, m.Source.Name)
		}
		normID := normalizeSourceID(backend, m.Source.ID)
		parentID := strings.TrimSpace(firstNonEmpty(plan.FileParents[m.Source.ID], plan.FileParents[normID], incomingDirID))
		targetName := strings.TrimSpace(m.TargetName)
		if cleaner.IsVideo(m.Source.Name) {
			vp := jav.ParseName(m.Source.Name)
			qTier := firstNonEmpty(cleaner.ParseQualityFromNames(m.Source.Name, unitEntry.Name).Tier, plan.Quality.Tier)
			hasSub := plan.Parsed.HasChineseSub || plan.HasLocalSub || vp.HasChineseSub
			incoming.Files = append(incoming.Files, replacement.VideoFile{
				Path:          fp,
				FileID:        m.Source.ID,
				StorageFileID: m.Source.ID,
				PickCode:      m.Source.PickCode,
				ParentDirID:   parentID,
				TargetName:    targetName,
				Size:          m.Source.Size,
				Mtime:         m.Source.Mtime,
				Quality:       qTier,
				HasSubtitle:   hasSub,
				Part:          vp.Part,
			})
		} else if jav.ParseSubtitle(m.Source.Name).IsSub || subtitle.ParseSubtitleFile(m.Source.Name).IsSubtitle {
			incoming.Assets = append(incoming.Assets, fp)
			incoming.AssetIDs[fp] = m.Source.ID
			if parentID != "" {
				incoming.AssetParentDirIDs[fp] = parentID
			}
			if targetName != "" {
				incoming.AssetTargetNames[fp] = targetName
			}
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
		hist.StorageScope = mi.StorageScope
		if res != nil && res.MediaSyncError != "" {
			hist.Message += "，索引同步失败：" + res.MediaSyncError
			e.logf("WARN", hist.MediaType, hist.RunID, "%s", hist.Message)
		}
		if err := e.db.AppendReplacementHistory(context.Background(), hist); err != nil {
			e.logf("ERROR", hist.MediaType, hist.RunID, "保存洗版历史失败: %v", err)
		}
	}
	return hist
}

// Populate identity only on the row created by this ingest in the current store.
func (e *Engine) enrichIngestedMediaIdentity(ctx context.Context, cfg config.AppConfig, client storage.Client, hist *db.HistoryItem, actions []db.RunAction, moves []fileMovePlan, movedFileIDs map[int]string) {
	if e == nil || e.db == nil || hist == nil || hist.DryRun || hist.ID <= 0 {
		return
	}
	scope := storageInstanceID(cfg, client)
	if scope == "" || client == nil {
		return
	}
	itemID, err := e.db.MediaItemIDForHistory(ctx, hist.ID, scope)
	if err != nil {
		return
	}
	files, fErr := e.db.ListMediaFiles(ctx, itemID)
	if fErr != nil || len(files) == 0 {
		return
	}
	type movedMeta struct {
		fileID   string
		pickCode string
		size     int64
		mtime    int64
	}
	metaByRel := make(map[string]movedMeta, len(moves)*2)
	for i, m := range moves {
		postID := ""
		if movedFileIDs != nil {
			postID = strings.TrimSpace(movedFileIDs[i])
		}
		mm := movedMeta{
			fileID:   postID,
			pickCode: strings.TrimSpace(m.Source.PickCode),
			size:     m.Source.Size,
			mtime:    m.Source.Mtime,
		}
		if rel := strings.TrimSpace(m.TargetRelPath()); rel != "" {
			metaByRel[strings.ToLower(rel)] = mm
		}
		if tn := strings.TrimSpace(m.TargetName); tn != "" {
			if _, exists := metaByRel[strings.ToLower(tn)]; !exists {
				metaByRel[strings.ToLower(tn)] = mm
			}
		}
		if sn := strings.TrimSpace(m.Source.Name); sn != "" {
			if _, exists := metaByRel[strings.ToLower(sn)]; !exists {
				metaByRel[strings.ToLower(sn)] = mm
			}
		}
	}
	verified := make(map[string]fileIdentity, len(actions))
	for _, act := range actions {
		meta, ok, err := parseRunActionMeta(act.MetaJSON)
		if err == nil && ok && meta.IdentityCaptured && !meta.IsDir && meta.StorageInstanceID == scope {
			verified[act.DstID] = meta.identity(act.DstID)
		}
	}
	var (
		dirEntries []storage.Entry
		dirListed  bool
	)
	_, supportsLocalHash := client.(storage.OSPathResolver)
	for i := range files {
		f := files[i]
		switch f.Kind {
		case "video", "strm", "subtitle", "nfo":
		default:
			continue
		}
		changed := false
		if mm, hit := metaByRel[strings.ToLower(strings.TrimSpace(f.FileName))]; hit {
			if mm.fileID != "" && f.StorageFileID == "" {
				f.StorageFileID = mm.fileID
				changed = true
			}
			if mm.pickCode != "" && f.PickCode != mm.pickCode {
				f.PickCode = mm.pickCode
				changed = true
			}
			if mm.size > 0 && f.Size == 0 {
				f.Size = mm.size
				changed = true
			}
			if mm.mtime != 0 && f.Mtime == 0 {
				f.Mtime = mm.mtime
				changed = true
			}
		}
		ref := firstNonEmpty(f.StorageFileID, f.FilePath)
		ident, ok := fileIdentity{}, false
		if ref != "" {
			ident, ok = verified[ref]
			if !ok {
				ident, ok = captureFileIdentity(ctx, client, ref)
			}
		}
		if !ok && strings.TrimSpace(hist.TargetDirID) != "" {
			if !dirListed {
				if entries, lErr := client.ListDir(ctx, hist.TargetDirID); lErr == nil {
					dirEntries = entries
				}
				dirListed = true
			}
			for _, ent := range dirEntries {
				if !ent.IsDir && strings.EqualFold(ent.Name, f.FileName) {
					if ent.ID != "" && f.StorageFileID != ent.ID {
						f.StorageFileID = ent.ID
						changed = true
					}
					if ent.PickCode != "" && f.PickCode != ent.PickCode {
						f.PickCode = ent.PickCode
						changed = true
					}
					if ent.Size > 0 && f.Size == 0 {
						f.Size = ent.Size
						changed = true
					}
					if ent.Mtime != 0 && f.Mtime != ent.Mtime {
						f.Mtime = ent.Mtime
						changed = true
					}
					if supportsLocalHash && !storage.IsContentHash(f.Fingerprint) {
						if li, lOK := captureFileIdentity(ctx, client, firstNonEmpty(ent.ID, f.FilePath)); lOK && storage.IsContentHash(li.Fingerprint) {
							f.Fingerprint = li.Fingerprint
							changed = true
						}
					}
					break
				}
			}
		} else if ok {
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
	block := func(reason string) (bool, bool, error) {
		in := planSnapshotInput{Client: client, TaskKind: snapshotTaskAmbiguousReplacement, LibDir: libRef}
		in.applyScope(scope)
		if _, upErr := e.enqueueOrSimulateReview(ctx, rec, cfg, dryRun, backend, in, unitItem, unitFiles, plan, reason, plan.MediaType, reason, dismissedMap, tgPromptsSent); upErr != nil {
			return true, false, upErr
		}
		return true, false, nil
	}
	if ambiguous {
		return block("库内存在多个同番号作品，无法确定洗版目标，请人工确认")
	}
	if mi == nil {
		return false, false, nil
	}
	if instanceID == "" || mi.StorageScope != instanceID {
		return block("旧版索引缺少可核对的存储实例，请确认归属后重扫")
	}

	existing, err := e.buildExistingReplacementVersion(ctx, mi, plan)
	if err != nil {
		return false, false, err
	}
	if len(existing.Files) == 0 {
		return block("旧版索引缺少目标文件，请重扫媒体库")
	}
	if client.BackendName() == config.BackendLocal {
		for _, f := range existing.Files {
			if cfg.Replacement.AutoReplace {
				if !storage.IsContentHash(f.Fingerprint) {
					return block("旧版索引缺少文件内容哈希，请核对后重扫媒体库")
				}
			} else if !storage.IsContentHash(f.Fingerprint) && (f.Mtime == 0 || f.Size <= 0) {
				return block("旧版索引缺少文件身份，请核对后重扫媒体库")
			}
		}
	}
	incoming := buildIncomingReplacementVersion(unitItem, plan, mi, backend, isPathBased)
	if len(incoming.Files) == 0 {
		return false, false, nil
	}

	libRootID := strings.TrimSpace(existing.LibraryRootID)
	if !isPathBased {
		if isAllDigitsString(strings.TrimSpace(libRef)) {
			libRootID = strings.TrimSpace(libRef)
		} else if libRootID == "" && client != nil && strings.TrimSpace(libRef) != "" {
			if id, rerr := client.ResolveDir(ctx, libRef); rerr == nil {
				libRootID = strings.TrimSpace(id)
			}
		}
	}

	replSvc := e.NewReplacementService(client, cfg.Replacement).WithStorageConfig(cfg)
	replSvc.Pacer = pacer
	replPlan, pErr := replSvc.Preview(ctx, replacement.PreviewRequest{
		Existing:      existing,
		Incoming:      incoming,
		LibraryRoot:   libRef,
		LibraryRootID: libRootID,
		MediaItemID:   mi.ID,
	})
	if pErr != nil {
		return false, false, pErr
	}
	if replPlan.Decision == replacement.DecisionReject {
		return block("洗版校验失败，请人工核对：" + strings.Join(replPlan.Reasons, "，"))
	}

	autoOK, autoWhy := replSvc.CanAutoExecute(replPlan)
	if autoOK && !dryRun && !cfg.Engine.PreviewBeforeLive {
		replPlan.RequireContentIdentity = true
		cleanup := prepareSourceCleanup(ctx, client, plan.Junk)
		replRes, execErr := replSvc.Execute(ctx, replPlan, mi.ID)
		if execErr != nil {
			if errors.Is(execErr, replacement.ErrNoContentIdentity) {
				return block(execErr.Error())
			}
			return true, false, execErr
		}
		junkDeleted := 0
		if unitEntry.IsDir && isDestructiveOrganizeMode(plan.OrganizeMode) {
			if err := cleanup.execute(ctx, client, pacer, unitEntry.ID, reserved, true, "清理洗版垃圾文件: "); err != nil {
				return true, false, err
			}
			junkDeleted = len(plan.Junk)
		}
		hist := e.insertReplacementHistory(ctx, replacementHistoryInput{
			RunID:        rec.ID,
			MediaType:    plan.MediaType,
			OriginalName: unitEntry.Name,
			SourcePath:   joinDisplayPath(unitItem.inboxRef, unitEntry.Name),
			Number:       plan.Number,
			Suffix:       plan.Suffix,
		}, mi, replRes)
		if !dryRun && cfg.Strm.Enabled && cfg.Strm.SyncOnLifecycle {
			e.syncStrmAfterReplacementExecute(ctx, cfg, client, plan.MediaType, existing.Dir, replRes)
		}
		if !dryRun && hist != nil && hist.ID > 0 {
			e.scheduleEmbyPostIngest(cfg, []db.HistoryItem{*hist})
		}
		recordIngestedRunStats(rec, plan.MediaType, junkDeleted)
		e.logf("INFO", plan.MediaType, rec.ID, "自动洗版完成 [%s] %s -> %s", plan.MediaType, unitEntry.Name, existing.Dir)
		return true, true, nil
	}

	if replPlan.Decision == replacement.DecisionReplace {
		if cfg.Replacement.AutoReplace && !autoOK && client.BackendName() == config.BackendLocal {
			return block(firstNonEmpty(autoWhy, "存在缺少内容哈希的本地文件，无法自动洗版，请人工核对"))
		}
		reason := "匹配库内已索引作品，等待确认洗版: " + strings.Join(replPlan.Reasons, "; ")
		if autoWhy != "" && replSvc.ShouldAutoExecute(replPlan) {
			reason += "（" + autoWhy + "）"
		}
		in := planSnapshotInput{
			LibDir:            libRef,
			Client:            client,
			TaskKind:          snapshotTaskReplacement,
			ReplacementPlan:   replPlan,
			ReplacementItemID: mi.ID,
		}
		in.applyScope(scope)
		if _, upErr := e.enqueueOrSimulateReview(ctx, rec, cfg, dryRun, backend, in, unitItem, unitFiles, plan, reason, plan.MediaType, reason, dismissedMap, tgPromptsSent); upErr != nil {
			return true, false, upErr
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
	if lib := firstNonEmpty(snap.ExplicitTargetDir, snap.LibDir); lib != "" && !e.isMediaItemUnderLib(ctx, lib, *mi) {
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
	svc := e.NewReplacementService(client, cfg.Replacement).WithStorageConfig(cfg)
	svc.Pacer = pacer
	cleanup := prepareSourceCleanup(ctx, client, snap.Junk)
	cleanup.requireHashes(snap.FileHashes)
	res, execErr := svc.Execute(ctx, snap.ReplacementPlan, mi.ID)
	if execErr != nil {
		return nil, execErr
	}
	if snap.IsDir && isDestructiveOrganizeMode(snap.OrganizeMode) && client != nil {
		if err := cleanup.execute(ctx, client, pacer, snap.SourceID, reserved, true, "清理洗版垃圾文件: "); err != nil {
			return nil, err
		}
	}
	if cfg.Strm.Enabled && cfg.Strm.SyncOnLifecycle {
		e.syncStrmAfterReplacementExecute(ctx, cfg, client, firstNonEmpty(snap.CategoryID, mi.CategoryID), mi.TargetDir, res)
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
