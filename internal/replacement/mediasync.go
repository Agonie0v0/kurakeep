package replacement

import (
	"context"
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
	incomingPaths := map[string]bool{}
	for _, f := range plan.Incoming.Files {
		partOf[pathKey(f.Path)] = f.Part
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
			Size: m.Size, Mtime: m.Mtime, Fingerprint: m.Fingerprint, Part: partOf[pathKey(m.OrigPath)],
		})
	}
	for _, st := range keepSteps {
		// Only incoming files already sitting in the library directory count as installed.
		if !incomingPaths[pathKey(st.FromPath)] || pathKey(path.Dir(st.FromPath)) != pathKey(plan.Existing.Dir) {
			continue
		}
		out = append(out, InstalledFile{
			Kind: st.Kind, Name: firstNonEmpty(st.Name, path.Base(st.FromPath)), Path: st.FromPath,
			FileID: firstNonEmpty(st.FileID, st.FromPath), Size: st.Size, Mtime: st.Mtime,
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
// Returns (false, nil) when there is nothing to sync (no media item / store without index support).
func (s *Service) syncMediaAfterExecute(ctx context.Context, mediaItemID int64, plan *Plan, snap *MediaSnapshot, performed []MoveEntry, installed []InstalledFile, libraryDirID string) (bool, error) {
	ms := s.mediaIndex()
	if ms == nil || mediaItemID <= 0 {
		return false, nil
	}
	item, err := ms.GetMediaItem(ctx, mediaItemID)
	if err != nil {
		if isNotFound(err) {
			return false, nil
		}
		return false, err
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
	return saveReplacementIndex(ctx, ms, item, files, performed, ActionInstall)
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
			return false, nil
		}
		return false, err
	}
	snap := manifest.PreviousMedia
	var base []db.MediaFile
	if snap != nil {
		base = slices.Clone(snap.Files)
	} else if base, err = ms.ListMediaFiles(ctx, mediaItemID); err != nil {
		return false, err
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
	files := make([]db.MediaFile, 0, len(base)+len(restored))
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
			Size:          m.Size,
			Mtime:         m.Mtime,
			Part:          part,
			Fingerprint:   contentFingerprint(m.Fingerprint),
		})
	}

	total, primary := summarizeVideos(files)
	if snap != nil {
		item.QualityTier = snap.QualityTier
		item.HasSubtitle = snap.HasSubtitle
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

func saveReplacementIndex(ctx context.Context, ms MediaIndexStore, item *db.MediaItem, files []db.MediaFile, moves []MoveEntry, arriving string) (bool, error) {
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
		added := move.Action == arriving
		for i := range assets {
			a := &assets[i]
			if !added {
				if cleanPath(a.LocalPath) == move.OrigPath || (a.CloudFileID != "" && a.CloudFileID == move.OrigFileID) {
					a.Status = "missing"
					a.CloudFileID = ""
					a.ErrorMsg = "文件已移入洗版回收目录"
				}
				continue
			}
			if cleanPath(a.LocalPath) == move.DestPath {
				a.Status = "present"
				a.ErrorMsg = ""
				a.CloudFileID = move.MovedID
				a.Size, a.Mtime, a.Fingerprint = move.Size, move.Mtime, move.Fingerprint
			}
		}
	}
	if err := index.SaveLibraryIndex(ctx, nil, item, files, assets); err != nil {
		return false, err
	}
	return true, nil
}
