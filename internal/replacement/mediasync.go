package replacement

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// MediaSnapshot is the media index state of a media item captured before a replacement (stored in the manifest).
type MediaSnapshot struct {
	MediaItemID   int64          `json:"media_item_id"`
	QualityTier   string         `json:"quality_tier"`
	HasSubtitle   bool           `json:"has_subtitle"`
	FileSize      int64          `json:"file_size"`
	PrimaryFileID string         `json:"primary_file_id"`
	TargetDir     string         `json:"target_dir"`
	TargetDirID   string         `json:"target_dir_id"`
	Files         []db.MediaFile `json:"files"`
}

func (s *Service) mediaIndex() MediaIndexStore {
	if s == nil || s.store == nil {
		return nil
	}
	ms, _ := s.store.(MediaIndexStore)
	return ms
}

// snapshotMedia captures media_items/media_files of mediaItemID (nil when unavailable).
func (s *Service) snapshotMedia(ctx context.Context, mediaItemID int64) *MediaSnapshot {
	ms := s.mediaIndex()
	if ms == nil || mediaItemID <= 0 {
		return nil
	}
	item, err := ms.GetMediaItem(ctx, mediaItemID)
	if err != nil || item == nil {
		return nil
	}
	files, err := ms.ListMediaFiles(ctx, mediaItemID)
	if err != nil {
		return nil
	}
	return &MediaSnapshot{
		MediaItemID:   mediaItemID,
		QualityTier:   item.QualityTier,
		HasSubtitle:   item.HasSubtitle,
		FileSize:      item.FileSize,
		PrimaryFileID: item.PrimaryFileID,
		TargetDir:     item.TargetDir,
		TargetDirID:   item.TargetDirID,
		Files:         files,
	}
}

// installedFiles lists the incoming files present in the library after Execute: install moves plus incoming
// files that were already in the target directory (keep steps). Videos first, ordered by part then name.
func installedFiles(plan *Plan, performed []MoveEntry, keepSteps []Step) []InstalledFile {
	partOf := map[string]int{}
	pickCodeOf := map[string]string{}
	incomingPaths := map[string]bool{}
	for _, f := range plan.Incoming.Files {
		partOf[pathKey(f.Path)] = f.Part
		if f.PickCode != "" {
			pickCodeOf[pathKey(f.Path)] = f.PickCode
		}
		incomingPaths[pathKey(f.Path)] = true
	}
	for _, a := range plan.Incoming.Assets {
		incomingPaths[pathKey(a)] = true
	}
	var out []InstalledFile
	for _, m := range performed {
		if m.Action != ActionInstall {
			continue
		}
		out = append(out, InstalledFile{
			Kind: m.Kind, Name: m.Name, Path: m.DestPath, FileID: firstNonEmpty(m.MovedID, m.DestPath),
			PickCode: firstNonEmpty(m.PickCode, pickCodeOf[pathKey(m.OrigPath)]),
			Size:     m.Size, Mtime: m.Mtime, Fingerprint: m.Fingerprint, Part: partOf[pathKey(m.OrigPath)],
		})
	}
	for _, st := range keepSteps {
		// Only incoming files already sitting in the library directory count as installed.
		if !incomingPaths[pathKey(st.FromPath)] || pathKey(path.Dir(st.FromPath)) != pathKey(plan.Existing.Dir) {
			continue
		}
		out = append(out, InstalledFile{
			Kind: st.Kind, Name: firstNonEmpty(st.Name, path.Base(st.FromPath)), Path: st.FromPath,
			FileID:   firstNonEmpty(st.FileID, st.FromPath),
			PickCode: firstNonEmpty(st.PickCode, pickCodeOf[pathKey(st.FromPath)]),
			Size:     st.Size, Mtime: st.Mtime,
			Fingerprint: st.Fingerprint, Part: partOf[pathKey(st.FromPath)],
		})
	}
	slices.SortStableFunc(out, func(a, b InstalledFile) int {
		if (a.Kind == KindVideo) != (b.Kind == KindVideo) {
			if a.Kind == KindVideo {
				return -1
			}
			return 1
		}
		if a.Part != b.Part {
			return a.Part - b.Part
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out
}

// mediaFileKind maps a file to a media_files kind; "" means the file is not tracked in media_files
// (artwork lives in media_assets).
func mediaFileKind(stepKind, name string) string {
	ext := strings.ToLower(path.Ext(name))
	switch {
	case ext == ".strm":
		return "strm"
	case stepKind == KindVideo || cleaner.IsVideo(name):
		return "video"
	case isSubtitleAsset(name):
		return "subtitle"
	case ext == ".nfo":
		return "nfo"
	}
	return ""
}

// dbQualityTier converts a normalized quality (4K, 1080P...) to the media_items.quality_tier spelling.
func dbQualityTier(q string) string {
	switch n := normalizeQuality(q); n {
	case "1080P", "720P":
		return strings.ToLower(n)
	default:
		return n
	}
}

func contentFingerprint(fp string) string {
	if storage.IsContentHash(fp) {
		return strings.TrimSpace(fp)
	}
	return ""
}

// summarizeVideos returns total size and primary file ID (lowest part, then name) of the video rows.
func summarizeVideos(files []db.MediaFile) (int64, string) {
	var total int64
	var primary *db.MediaFile
	for i := range files {
		f := &files[i]
		if f.Kind != "video" && f.Kind != "strm" {
			continue
		}
		total += f.Size
		if primary == nil || f.Part < primary.Part || (f.Part == primary.Part && strings.ToLower(f.FileName) < strings.ToLower(primary.FileName)) {
			primary = f
		}
	}
	if primary == nil {
		return total, ""
	}
	return total, firstNonEmpty(primary.StorageFileID, primary.FilePath)
}

// syncMediaAfterExecute points media_items/media_files of mediaItemID at the installed files.
// Returns (false, nil) when there is nothing to sync (no media item ID / store without index support).
func (s *Service) syncMediaAfterExecute(ctx context.Context, mediaItemID int64, plan *Plan, snap *MediaSnapshot, performed []MoveEntry, installed []InstalledFile, libraryDirID string) (bool, error) {
	ms := s.mediaIndex()
	if ms == nil || mediaItemID <= 0 {
		return false, nil
	}
	item, err := ms.GetMediaItem(ctx, mediaItemID)
	if err != nil {
		if isNotFound(err) {
			return false, fmt.Errorf("未找到媒体库条目 %d，无法同步索引: %w", mediaItemID, err)
		}
		return false, err
	}
	if item == nil {
		return false, fmt.Errorf("未找到媒体库条目 %d，无法同步索引", mediaItemID)
	}
	var base []db.MediaFile
	if snap != nil {
		base = slices.Clone(snap.Files)
	} else if base, err = ms.ListMediaFiles(ctx, mediaItemID); err != nil {
		return false, err
	}

	gonePaths := map[string]bool{}
	goneIDs := map[string]bool{}
	for _, m := range performed {
		if m.Action == ActionRecycle {
			gonePaths[pathKey(m.OrigPath)] = true
			if m.OrigFileID != "" {
				goneIDs[m.OrigFileID] = true
			}
		}
	}
	for _, f := range installed {
		gonePaths[pathKey(f.Path)] = true
	}
	files := make([]db.MediaFile, 0, len(base)+len(installed))
	for _, f := range base {
		if gonePaths[pathKey(f.FilePath)] || (f.StorageFileID != "" && goneIDs[f.StorageFileID]) {
			continue
		}
		files = append(files, f)
	}
	for _, f := range installed {
		kind := mediaFileKind(f.Kind, f.Name)
		if kind == "" {
			continue
		}
		files = append(files, db.MediaFile{
			MediaItemID:   mediaItemID,
			Kind:          kind,
			FileName:      f.Name,
			FilePath:      f.Path,
			StorageFileID: f.FileID,
			PickCode:      f.PickCode,
			Size:          f.Size,
			Mtime:         f.Mtime,
			Part:          f.Part,
			Fingerprint:   contentFingerprint(f.Fingerprint),
		})
	}

	var total int64
	primary := ""
	for _, f := range installed {
		if f.Kind != KindVideo {
			continue
		}
		total += f.Size
		if primary == "" {
			primary = f.FileID
		}
	}
	if q := dbQualityTier(plan.IncomingScore.Quality); q != "" {
		item.QualityTier = q
	}
	item.HasSubtitle = plan.IncomingScore.HasSubtitle
	for _, f := range files {
		if f.Kind == "subtitle" {
			item.HasSubtitle = true
			break
		}
	}
	item.FileSize = total
	if primary != "" {
		item.PrimaryFileID = primary
	}
	if dir := cleanPath(plan.Existing.Dir); dir != "" {
		item.TargetDir = dir
	}
	if libraryDirID != "" {
		item.TargetDirID = libraryDirID
	}
	moves := slices.Clone(performed)
	seenInstalled := make(map[string]bool, len(performed))
	for _, m := range performed {
		if m.Action == ActionInstall && m.Kind == KindAsset {
			seenInstalled[pathKey(m.DestPath)] = true
		}
	}
	for _, f := range installed {
		if f.Kind == KindAsset && !seenInstalled[pathKey(f.Path)] {
			moves = append(moves, MoveEntry{
				Kind:        KindAsset,
				Action:      ActionInstall,
				Name:        f.Name,
				DestPath:    f.Path,
				MovedID:     f.FileID,
				Size:        f.Size,
				Mtime:       f.Mtime,
				Fingerprint: f.Fingerprint,
			})
		}
	}
	return saveReplacementIndex(ctx, ms, item, files, moves, ActionInstall)
}

// syncMediaAfterRestore reverts media_items/media_files of the record's media item to the restored files.
func (s *Service) syncMediaAfterRestore(ctx context.Context, rec *db.ReplacementRecord, manifest *Manifest, restored, aside []MoveEntry) (bool, error) {
	ms := s.mediaIndex()
	if ms == nil || rec == nil || rec.MediaItemID <= 0 {
		return false, nil
	}
	mediaItemID := rec.MediaItemID
	item, err := ms.GetMediaItem(ctx, mediaItemID)
	if err != nil {
		if isNotFound(err) {
			return false, fmt.Errorf("未找到媒体库条目 %d，无法同步恢复索引: %w", mediaItemID, err)
		}
		return false, err
	}
	if item == nil {
		return false, fmt.Errorf("未找到媒体库条目 %d，无法同步恢复索引", mediaItemID)
	}
	currentFiles, err := ms.ListMediaFiles(ctx, mediaItemID)
	if err != nil {
		return false, err
	}
	snap := manifest.PreviousMedia
	var base []db.MediaFile
	if snap != nil {
		base = slices.Clone(snap.Files)
	} else {
		base = slices.Clone(currentFiles)
	}

	restoredPaths := map[string]bool{}
	for _, m := range restored {
		restoredPaths[pathKey(m.DestPath)] = true
	}
	asidePaths := map[string]bool{}
	asideIDs := map[string]bool{}
	for _, m := range aside {
		if !restoredPaths[pathKey(m.OrigPath)] {
			asidePaths[pathKey(m.OrigPath)] = true
			if m.OrigFileID != "" {
				asideIDs[m.OrigFileID] = true
			}
		}
	}
	files := make([]db.MediaFile, 0, len(base)+len(restored)+len(currentFiles))
	index := map[string]int{}
	for _, f := range base {
		if asidePaths[pathKey(f.FilePath)] || (f.StorageFileID != "" && asideIDs[f.StorageFileID]) {
			continue
		}
		f.Fingerprint = contentFingerprint(f.Fingerprint)
		index[pathKey(f.FilePath)] = len(files)
		files = append(files, f)
	}
	hasSub := false
	for _, m := range restored {
		if isSubtitleAsset(m.Name) || jav.ParseName(m.Name).HasChineseSub {
			hasSub = true
		}
		if i, ok := index[pathKey(m.DestPath)]; ok {
			f := &files[i]
			f.StorageFileID = firstNonEmpty(m.MovedID, m.DestPath)
			if m.PickCode != "" {
				f.PickCode = m.PickCode
			}
			if m.Size > 0 {
				f.Size = m.Size
			}
			f.Mtime = m.Mtime
			if fp := contentFingerprint(m.Fingerprint); fp != "" {
				f.Fingerprint = fp
			}
			continue
		}
		kind := mediaFileKind(m.Kind, m.Name)
		if kind == "" {
			continue
		}
		part := 0
		if parsed := jav.ParseName(m.Name); parsed.IsJAV && parsed.Part > 0 && kind == "video" {
			part = parsed.Part
		}
		index[pathKey(m.DestPath)] = len(files)
		files = append(files, db.MediaFile{
			MediaItemID:   mediaItemID,
			Kind:          kind,
			FileName:      m.Name,
			FilePath:      m.DestPath,
			StorageFileID: firstNonEmpty(m.MovedID, m.DestPath),
			PickCode:      m.PickCode,
			Size:          m.Size,
			Mtime:         m.Mtime,
			Part:          part,
			Fingerprint:   contentFingerprint(m.Fingerprint),
		})
	}

	targetDir := firstNonEmpty(cleanPath(manifest.TargetDir), cleanPath(item.TargetDir))
	targetDirID := firstNonEmpty(manifest.TargetDirID, item.TargetDirID)
	dirCache := make(map[string][]storage.Entry)
	if snap != nil {
		// Preserve/re-probe untouched files (e.g. subtitles added after Execute) that remain on disk.
		for _, cf := range currentFiles {
			if asidePaths[pathKey(cf.FilePath)] || (cf.StorageFileID != "" && asideIDs[cf.StorageFileID]) {
				continue
			}
			if _, seen := index[pathKey(cf.FilePath)]; seen {
				continue
			}
			if s.client != nil {
				ent, ok := s.lookupLiveStepEntry(ctx, dirCache, cf.FilePath, cf.StorageFileID, targetDirID, targetDir, targetDirID)
				if !ok {
					continue
				}
				cf.StorageFileID = ent.ID
				if ent.PickCode != "" {
					cf.PickCode = ent.PickCode
				}
				cf.Size = ent.Size
				cf.Mtime = ent.Mtime
				if !storage.IsContentHash(cf.Fingerprint) {
					cf.Fingerprint = contentHashOrEmpty(ctx, s.client, ent.ID)
				}
			} else {
				cf.Fingerprint = contentFingerprint(cf.Fingerprint)
			}
			index[pathKey(cf.FilePath)] = len(files)
			files = append(files, cf)
		}
	}
	for _, f := range files {
		if f.Kind == "subtitle" || ((f.Kind == "video" || f.Kind == "strm") && jav.ParseName(f.FileName).HasChineseSub) {
			hasSub = true
			break
		}
	}

	total, primary := summarizeVideos(files)
	if snap != nil {
		item.QualityTier = snap.QualityTier
		item.HasSubtitle = snap.HasSubtitle || hasSub
		item.TargetDir = firstNonEmpty(snap.TargetDir, item.TargetDir)
		item.TargetDirID = firstNonEmpty(snap.TargetDirID, item.TargetDirID)
		for _, f := range files {
			if snap.PrimaryFileID != "" && f.StorageFileID == snap.PrimaryFileID {
				primary = snap.PrimaryFileID
				break
			}
		}
	} else {
		if q := dbQualityTier(rec.OldQuality); q != "" {
			item.QualityTier = q
		}
		item.HasSubtitle = hasSub
		if dir := cleanPath(manifest.TargetDir); dir != "" {
			item.TargetDir = dir
		}
	}
	item.FileSize = total
	if primary != "" {
		item.PrimaryFileID = primary
	}
	moves := append(slices.Clone(aside), restored...)
	return saveReplacementIndex(ctx, ms, item, files, moves, "restore")
}

// The production index commits the work, media files and affected attachments
// together. Only assets in the move manifest change. Shared references stay put.
type replacementIndex interface {
	ListMediaAssets(context.Context, int64) ([]db.MediaAsset, error)
	SaveLibraryIndex(context.Context, *db.LibraryRoot, *db.MediaItem, []db.MediaFile, []db.MediaAsset) error
}

func classifyAssetKindKey(destPath string) (kind, assetKey string) {
	cleaned := cleanPath(destPath)
	name := path.Base(cleaned)
	if name == "" || name == "." || name == "/" {
		return "", ""
	}
	lower := strings.ToLower(name)
	ext := strings.ToLower(path.Ext(name))
	if isSubtitleAsset(name) {
		return "subtitle", name
	}
	if ext == ".nfo" {
		return "nfo", "nfo"
	}
	if strings.EqualFold(path.Base(path.Dir(cleaned)), "extrafanart") {
		return "extrafanart", name
	}
	switch lower {
	case "poster.jpg", "poster.jpeg", "poster.png":
		return "poster", "poster"
	case "thumb.jpg", "thumb.jpeg", "thumb.png":
		return "thumb", "thumb"
	case "fanart.jpg", "fanart.jpeg", "fanart.png":
		return "fanart", "fanart"
	case "trailer.mp4", "trailer.mkv", "trailer.webm":
		return "trailer", "trailer"
	}
	stem := strings.TrimSuffix(lower, ext)
	switch {
	case stem == "trailer" || strings.HasSuffix(stem, "-trailer") || strings.HasSuffix(stem, "_trailer"):
		return "trailer", "trailer"
	case strings.HasSuffix(stem, "-poster") || strings.HasSuffix(stem, "_poster"):
		return "poster", "poster"
	case strings.HasSuffix(stem, "-thumb") || strings.HasSuffix(stem, "_thumb"):
		return "thumb", "thumb"
	case strings.HasSuffix(stem, "-fanart") || strings.HasSuffix(stem, "_fanart"):
		return "fanart", "fanart"
	case strings.Contains(stem, "poster"):
		return "poster", name
	case strings.Contains(stem, "fanart"):
		return "fanart", name
	case strings.Contains(stem, "thumb"):
		return "thumb", name
	default:
		return "extrafanart", name
	}
}

func mediaFileKey(itemID int64, f db.MediaFile) string {
	kind := "file"
	switch f.Kind {
	case "video", "strm":
		kind = "video"
	case "subtitle":
		kind = "sub"
	case "nfo":
		kind = "nfo"
	}
	return fmt.Sprintf("item:%d:%s:%s", itemID, kind, strings.ToLower(f.FileName))
}

func dedupeMediaFiles(itemID int64, files []db.MediaFile) []db.MediaFile {
	if len(files) <= 1 {
		return files
	}
	out := make([]db.MediaFile, 0, len(files))
	idx := make(map[string]int, len(files))
	for _, f := range files {
		k := mediaFileKey(itemID, f)
		if pos, exists := idx[k]; exists {
			out[pos] = f
			continue
		}
		idx[k] = len(out)
		out = append(out, f)
	}
	return out
}

func saveReplacementIndex(ctx context.Context, ms MediaIndexStore, item *db.MediaItem, files []db.MediaFile, moves []MoveEntry, arriving string) (bool, error) {
	files = dedupeMediaFiles(item.ID, files)
	index, ok := ms.(replacementIndex)
	if !ok {
		if err := ms.ReplaceMediaFilesForItem(ctx, item.ID, files); err != nil {
			return false, err
		}
		if err := ms.UpsertMediaItem(ctx, item); err != nil {
			return false, err
		}
		return true, nil
	}
	assets, err := index.ListMediaAssets(ctx, item.ID)
	if err != nil {
		return false, err
	}
	for _, move := range moves {
		if move.Kind != KindAsset {
			continue
		}
		if move.Action != arriving {
			for i := range assets {
				a := &assets[i]
				if cleanPath(a.LocalPath) == cleanPath(move.OrigPath) || (a.CloudFileID != "" && a.CloudFileID == move.OrigFileID) {
					a.Status = "missing"
					a.CloudFileID = ""
					a.ErrorMsg = "文件已移入洗版回收目录"
				}
			}
			continue
		}
		destPath := cleanPath(move.DestPath)
		kind, assetKey := classifyAssetKindKey(destPath)
		matchedIdx := -1
		for i := range assets {
			if cleanPath(assets[i].LocalPath) == destPath {
				matchedIdx = i
				break
			}
		}
		if matchedIdx < 0 && kind != "" && assetKey != "" {
			for i := range assets {
				if strings.EqualFold(assets[i].Kind, kind) && strings.EqualFold(assets[i].AssetKey, assetKey) {
					matchedIdx = i
					break
				}
			}
		}
		cloudID := firstNonEmpty(move.MovedID, destPath)
		fp := contentFingerprint(move.Fingerprint)
		if matchedIdx >= 0 {
			a := &assets[matchedIdx]
			a.LocalPath = destPath
			a.Status = "present"
			a.ErrorMsg = ""
			a.CloudFileID = cloudID
			a.Size, a.Mtime, a.Fingerprint = move.Size, move.Mtime, fp
		} else if kind != "" && assetKey != "" {
			assets = append(assets, db.MediaAsset{
				MediaItemID: item.ID,
				Kind:        kind,
				AssetKey:    assetKey,
				LocalPath:   destPath,
				CloudFileID: cloudID,
				Size:        move.Size,
				Mtime:       move.Mtime,
				Fingerprint: fp,
				Status:      "present",
			})
		}
	}
	// Ensure preserved/restored subtitle files also have a matching present subtitle asset row.
	for _, f := range files {
		if f.Kind != "subtitle" || strings.TrimSpace(f.FileName) == "" {
			continue
		}
		found := false
		for i := range assets {
			if strings.EqualFold(assets[i].Kind, "subtitle") &&
				(strings.EqualFold(assets[i].AssetKey, f.FileName) || cleanPath(assets[i].LocalPath) == cleanPath(f.FilePath)) {
				assets[i].LocalPath = cleanPath(f.FilePath)
				assets[i].CloudFileID = firstNonEmpty(f.StorageFileID, cleanPath(f.FilePath))
				assets[i].Size = f.Size
				assets[i].Mtime = f.Mtime
				if fp := contentFingerprint(f.Fingerprint); fp != "" {
					assets[i].Fingerprint = fp
				}
				assets[i].Status = "present"
				assets[i].ErrorMsg = ""
				found = true
				break
			}
		}
		if !found {
			assets = append(assets, db.MediaAsset{
				MediaItemID: item.ID,
				Kind:        "subtitle",
				AssetKey:    f.FileName,
				LocalPath:   cleanPath(f.FilePath),
				CloudFileID: firstNonEmpty(f.StorageFileID, cleanPath(f.FilePath)),
				Size:        f.Size,
				Mtime:       f.Mtime,
				Fingerprint: contentFingerprint(f.Fingerprint),
				Status:      "present",
			})
		}
	}
	if err := index.SaveLibraryIndex(ctx, nil, item, files, assets); err != nil {
		return false, err
	}
	return true, nil
}
