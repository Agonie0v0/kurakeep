package library

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/artwork"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/nfo"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

// ItemSummary represents a paginated media item plus incremental scan timestamps.
type ItemSummary struct {
	db.MediaItem
	ScanMeta ItemScanMeta `json:"scan_meta"`
}

// NFODeliveryResult reports the outcome of persisting and delivering movie.nfo.
type NFODeliveryResult struct {
	SavedToDB      bool     `json:"saved_to_db"`
	WrittenTargets []string `json:"written_targets,omitempty"`
	Warnings       []string `json:"warnings,omitempty"`
	Status         string   `json:"status"` // synced | partial | cached_only | failed
	Retryable      bool     `json:"retryable"`
}

// ItemDetail bundles full media item state, versions, files, assets, actors, and scan metadata.
type ItemDetail struct {
	Item        db.MediaItem          `json:"item"`
	Versions    []db.MediaVersion     `json:"versions"`
	Files       []db.MediaFile        `json:"files"`
	Assets      []db.MediaAsset       `json:"assets"`
	Actors      []db.MediaActorLink   `json:"actors"`
	FieldTraces []metadata.FieldTrace `json:"field_traces,omitempty"`
	ScanMeta    ItemScanMeta          `json:"scan_meta"`
	NFODelivery *NFODeliveryResult    `json:"nfo_delivery,omitempty"`
}

// ItemMetaUpdate updates editable metadata fields and per-field lock toggles.
type ItemMetaUpdate struct {
	Number            *string   `json:"number"`
	Title             *string   `json:"title"`
	OriginalTitle     *string   `json:"original_title"`
	TranslatedTitle   *string   `json:"translated_title"`
	Summary           *string   `json:"summary"`
	OriginalSummary   *string   `json:"original_summary"`
	TranslatedSummary *string   `json:"translated_summary"`
	ReleaseDate       *string   `json:"release_date"`
	Year              *int      `json:"year"`
	Runtime           *int      `json:"runtime"`
	Director          *string   `json:"director"`
	Maker             *string   `json:"maker"`
	Label             *string   `json:"label"`
	Series            *string   `json:"series"`
	Genres            *[]string `json:"genres"`
	Tags              *[]string `json:"tags"`
	Actors            *[]string `json:"actors"`
	UserRating        *int      `json:"user_rating"`
	UserTags          *[]string `json:"user_tags"`
	Suffix            *string   `json:"suffix"`
	HasSubtitle       *bool     `json:"has_subtitle"`
	IsUncensored      *bool     `json:"is_uncensored"`
	IsVR              *bool     `json:"is_vr"`
	IsHDR             *bool     `json:"is_hdr"`
	LockedFields      *[]string `json:"locked_fields"`
	LockFields        []string  `json:"lock_fields"`
	UnlockFields      []string  `json:"unlock_fields"`
	LockData          *bool     `json:"lock_data"`
	SyncNFO           *bool     `json:"sync_nfo"`
}

// NFODocumentView exposes both the raw movie.nfo XML and its parsed structured document.
type NFODocumentView struct {
	ItemID   int64         `json:"item_id"`
	XML      string        `json:"xml"`
	Document *nfo.Document `json:"document"`
}

// RescrapeOptions tunes an in-place item rescrape.
type RescrapeOptions struct {
	Number          string   `json:"number"`
	URL             string   `json:"url"`
	Provider        string   `json:"provider"`
	CandidateID     string   `json:"candidate_id"`
	Providers       []string `json:"providers"`
	ForceProviders  bool     `json:"force_providers"`
	OverwritePolicy string   `json:"overwrite_policy"` // fill_missing | overwrite
	DownloadArtwork *bool    `json:"download_artwork"`
	WriteNFO        *bool    `json:"write_nfo"`
	NoCache         bool     `json:"no_cache"`
}

// RescrapeResult reports the outcome of RescrapeItem.
type RescrapeResult struct {
	Item      *ItemDetail                `json:"item"`
	Movie     metadata.Movie             `json:"movie"`
	Traces    []metadata.ProviderTrace   `json:"traces,omitempty"`
	Delivered []string                   `json:"delivered,omitempty"`
	Warnings  []string                   `json:"warnings,omitempty"`
	Conflict  bool                       `json:"conflict,omitempty"`
	Reason    string                     `json:"reason,omitempty"`
	Cands     []metadata.SearchCandidate `json:"candidates,omitempty"`
}

// BatchItemStatus reports the per-item outcome of a batch operation.
type BatchItemStatus struct {
	ItemID int64  `json:"item_id"`
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
}

// BatchResult aggregates outcomes across multiple items.
type BatchResult struct {
	Total     int               `json:"total"`
	Succeeded int               `json:"succeeded"`
	Failed    int               `json:"failed"`
	Results   []BatchItemStatus `json:"results"`
}

// ReorganizeOptions configures reorganizing an indexed item via its existing metadata.
type ReorganizeOptions struct {
	Mode          string `json:"mode"` // move | copy | hardlink | symlink | inplace | reorganize
	TargetRootDir string `json:"target_root_dir"`
	DirTemplate   string `json:"dir_template"`
	FileTemplate  string `json:"file_template"`
	DryRun        bool   `json:"dry_run"`
}

// ReorganizeResult describes planned or applied file reorganizations for an item.
type ReorganizeResult struct {
	ItemID     int64    `json:"item_id"`
	Mode       string   `json:"mode"`
	DryRun     bool     `json:"dry_run"`
	OldDir     string   `json:"old_dir"`
	NewDir     string   `json:"new_dir"`
	NewDirID   string   `json:"new_dir_id"`
	NewRootID  int64    `json:"new_root_id,omitempty"`
	Operations []string `json:"operations"`
	Warnings   []string `json:"warnings,omitempty"`
}

// ListItems queries indexed media items with pagination and attaches scan metadata.
func (s *Service) ListItems(ctx context.Context, f db.MediaFilter) ([]ItemSummary, int, error) {
	items, total, err := s.db.QueryMediaItems(ctx, f)
	if err != nil {
		return nil, 0, err
	}
	out := make([]ItemSummary, len(items))
	for i, it := range items {
		out[i] = ItemSummary{
			MediaItem: it,
			ScanMeta:  s.loadItemScanMeta(ctx, it.ID),
		}
	}
	return out, total, nil
}

// GetItemDetail loads full detail (versions, files, assets, actors, traces, scan meta) for itemID.
func (s *Service) GetItemDetail(ctx context.Context, itemID int64) (*ItemDetail, error) {
	it, err := s.getItem(ctx, itemID)
	if err != nil {
		return nil, err
	}
	versions, err := s.db.ListMediaVersions(ctx, itemID)
	if err != nil {
		return nil, err
	}
	files, err := s.db.ListMediaFiles(ctx, itemID)
	if err != nil {
		return nil, err
	}
	assets, err := s.db.ListMediaAssets(ctx, itemID)
	if err != nil {
		return nil, err
	}
	actors, err := s.db.ListMediaActors(ctx, itemID)
	if err != nil {
		return nil, err
	}
	var traces []metadata.FieldTrace
	if strings.TrimSpace(it.FieldTracesJSON) != "" && it.FieldTracesJSON != "{}" {
		_ = json.Unmarshal([]byte(it.FieldTracesJSON), &traces)
	}
	return &ItemDetail{
		Item:        *it,
		Versions:    versions,
		Files:       files,
		Assets:      assets,
		Actors:      actors,
		FieldTraces: traces,
		ScanMeta:    s.loadItemScanMeta(ctx, itemID),
	}, nil
}

// UpdateItemMeta updates metadata fields, toggles per-field locks, and re-renders movie.nfo
// preserving existing unknown XML tags and untouched locked fields.
func (s *Service) UpdateItemMeta(ctx context.Context, itemID int64, upd ItemMetaUpdate) (*ItemDetail, error) {
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	defer ic.close()
	it := ic.item

	if upd.Number != nil {
		it.Number = strings.TrimSpace(*upd.Number)
	}
	if upd.Title != nil {
		it.Title = strings.TrimSpace(*upd.Title)
	}
	if upd.OriginalTitle != nil {
		it.OriginalTitle = strings.TrimSpace(*upd.OriginalTitle)
	}
	if upd.TranslatedTitle != nil {
		it.TranslatedTitle = strings.TrimSpace(*upd.TranslatedTitle)
		if upd.Title == nil && it.TranslatedTitle != "" {
			it.Title = it.TranslatedTitle
		}
	}
	if upd.Summary != nil {
		it.Summary = strings.TrimSpace(*upd.Summary)
	}
	if upd.OriginalSummary != nil {
		it.OriginalSummary = strings.TrimSpace(*upd.OriginalSummary)
	}
	if upd.TranslatedSummary != nil {
		it.TranslatedSummary = strings.TrimSpace(*upd.TranslatedSummary)
		if upd.Summary == nil && it.TranslatedSummary != "" {
			it.Summary = it.TranslatedSummary
		}
	}
	if upd.ReleaseDate != nil {
		it.ReleaseDate = strings.TrimSpace(*upd.ReleaseDate)
		if upd.Year == nil && len(it.ReleaseDate) >= 4 {
			if y, yerr := strconv.Atoi(it.ReleaseDate[:4]); yerr == nil && y > 0 {
				it.Year = y
			}
		}
	}
	if upd.Year != nil {
		it.Year = *upd.Year
	}
	if upd.Runtime != nil {
		it.Runtime = *upd.Runtime
	}
	if upd.Director != nil {
		it.Director = strings.TrimSpace(*upd.Director)
	}
	if upd.Maker != nil {
		it.Maker = strings.TrimSpace(*upd.Maker)
	}
	if upd.Label != nil {
		it.Label = strings.TrimSpace(*upd.Label)
	}
	if upd.Series != nil {
		it.Series = strings.TrimSpace(*upd.Series)
	}
	if upd.Genres != nil {
		it.Genres = uniqueStrings(*upd.Genres)
	}
	if upd.Tags != nil {
		it.Tags = uniqueStrings(*upd.Tags)
	}
	if upd.Actors != nil {
		it.Actors = uniqueStrings(*upd.Actors)
	}
	if upd.UserRating != nil {
		it.UserRating = *upd.UserRating
	}
	if upd.UserTags != nil {
		it.UserTags = uniqueStrings(*upd.UserTags)
	}
	if upd.Suffix != nil {
		it.Suffix = strings.TrimSpace(*upd.Suffix)
	}
	if upd.HasSubtitle != nil {
		it.HasSubtitle = *upd.HasSubtitle
	}
	if upd.IsUncensored != nil {
		it.IsUncensored = *upd.IsUncensored
	}
	if upd.IsVR != nil {
		it.IsVR = *upd.IsVR
	}
	if upd.IsHDR != nil {
		it.IsHDR = *upd.IsHDR
	}

	locksChanged := false
	if upd.LockedFields != nil {
		it.LockedFields = normalizeFieldNames(*upd.LockedFields)
		locksChanged = true
	}
	if len(upd.LockFields) > 0 || len(upd.UnlockFields) > 0 {
		it.LockedFields = applyLockToggles(it.LockedFields, upd.LockFields, upd.UnlockFields)
		locksChanged = true
	}

	if err := s.db.UpsertMediaItem(ctx, it); err != nil {
		return nil, err
	}
	if locksChanged {
		if err := s.db.UpdateMediaLockedFields(ctx, it.ID, it.LockedFields); err != nil {
			return nil, err
		}
	}
	if upd.Actors != nil {
		s.syncActorsFromItem(ctx, it.ID, it.Actors)
	}

	syncNFO := true
	if upd.SyncNFO != nil {
		syncNFO = *upd.SyncNFO
	}
	var nfoDelivery *NFODeliveryResult
	if syncNFO {
		delRes, nerr := s.writeUpdatedNFOFromItem(ctx, ic, upd)
		nfoDelivery = delRes
		if nerr != nil && (errors.Is(nerr, context.Canceled) || errors.Is(nerr, context.DeadlineExceeded) || nfoDelivery == nil) {
			return nil, nerr
		}
	}
	detail, err := s.GetItemDetail(ctx, itemID)
	if err != nil {
		return nil, err
	}
	detail.NFODelivery = nfoDelivery
	return detail, nil
}

func (s *Service) writeUpdatedNFOFromItem(ctx context.Context, ic *itemContext, upd ItemMetaUpdate) (*NFODeliveryResult, error) {
	existingDoc := s.loadExistingNFODoc(ctx, ic)
	doc := itemToNFODoc(ic.item)
	if existingDoc != nil {
		// Preserve manual actor thumbs/roles from existing NFO before falling back to DB avatar URLs.
		if len(existingDoc.Actors) > 0 && len(doc.Actors) > 0 {
			prevByNorm := make(map[string]nfo.Actor, len(existingDoc.Actors))
			for _, pa := range existingDoc.Actors {
				if nk := db.NormalizeActorName(pa.Name); nk != "" {
					if _, exists := prevByNorm[nk]; !exists {
						prevByNorm[nk] = pa
					}
				}
			}
			for i := range doc.Actors {
				if pa, ok := prevByNorm[db.NormalizeActorName(doc.Actors[i].Name)]; ok {
					if strings.TrimSpace(doc.Actors[i].Role) == "" {
						doc.Actors[i].Role = pa.Role
					}
					if strings.TrimSpace(doc.Actors[i].Thumb) == "" {
						doc.Actors[i].Thumb = pa.Thumb
					}
				}
			}
		}
		doc.ExtraNodes = existingDoc.ExtraNodes
		doc.Ratings = existingDoc.Ratings
		doc.UniqueIDs = existingDoc.UniqueIDs
		if existingDoc.DateAdded != "" {
			doc.DateAdded = existingDoc.DateAdded
		}
		if existingDoc.Thumb != "" {
			doc.Thumb = existingDoc.Thumb
		}
		if existingDoc.Poster != "" {
			doc.Poster = existingDoc.Poster
		}
		if len(existingDoc.Fanart) > 0 {
			doc.Fanart = existingDoc.Fanart
		}
		if len(existingDoc.ExtraFanart) > 0 {
			doc.ExtraFanart = existingDoc.ExtraFanart
		}
		if existingDoc.Trailer != "" {
			doc.Trailer = existingDoc.Trailer
		}
		doc.LockData = existingDoc.LockData
		// Preserve untouched locked fields from the existing NFO if the user did not edit them in this call.
		if !nfo.IsLocked([]string{}, "") && len(ic.item.LockedFields) > 0 {
			preserve := make([]string, 0, len(ic.item.LockedFields))
			for _, lf := range ic.item.LockedFields {
				if !editedInUpdate(lf, upd) {
					preserve = append(preserve, lf)
				}
			}
			if len(preserve) > 0 {
				doc = nfo.MergeLocked(existingDoc, doc, preserve)
			}
		}
	}
	if upd.LockData != nil {
		doc.LockData = *upd.LockData
	}
	if links, lerr := s.db.ListMediaActors(ctx, ic.item.ID); lerr == nil && len(links) > 0 {
		applyActorThumbsToNFODoc(doc, actorThumbsFromLinks(links), false)
	}
	if doc.Title == "" && doc.OriginalTitle == "" {
		return nil, nil
	}
	xmlBytes, err := nfo.Render(doc)
	if err != nil {
		return nil, err
	}
	return s.persistAndDeliverNFO(ctx, ic, xmlBytes, string(storage.OverwriteOverwrite))
}

func editedInUpdate(field string, upd ItemMetaUpdate) bool {
	switch metadata.NormalizeLockedField(field) {
	case "number":
		return upd.Number != nil
	case "title":
		return upd.Title != nil || upd.TranslatedTitle != nil
	case "original_title":
		return upd.OriginalTitle != nil
	case "summary", "outline":
		return upd.Summary != nil || upd.TranslatedSummary != nil || upd.OriginalSummary != nil
	case "release_date":
		return upd.ReleaseDate != nil
	case "year":
		return upd.Year != nil || upd.ReleaseDate != nil
	case "runtime":
		return upd.Runtime != nil
	case "director":
		return upd.Director != nil
	case "maker":
		return upd.Maker != nil
	case "label":
		return upd.Label != nil
	case "series":
		return upd.Series != nil
	case "genres":
		return upd.Genres != nil
	case "tags":
		return upd.Tags != nil || upd.UserTags != nil
	case "actors":
		return upd.Actors != nil
	default:
		return false
	}
}

func normalizeFieldNames(in []string) []string {
	seenCanon := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, f := range in {
		lf := strings.ToLower(strings.TrimSpace(f))
		canon := metadata.NormalizeLockedField(f)
		if lf == "" || canon == "" || seenCanon[canon] {
			continue
		}
		seenCanon[canon] = true
		out = append(out, lf)
	}
	return out
}

func applyLockToggles(cur, lock, unlock []string) []string {
	set := map[string]bool{}
	for _, f := range cur {
		if canon := metadata.NormalizeLockedField(f); canon != "" {
			set[canon] = true
		}
	}
	for _, f := range lock {
		if canon := metadata.NormalizeLockedField(f); canon != "" {
			set[canon] = true
		}
	}
	for _, f := range unlock {
		if canon := metadata.NormalizeLockedField(f); canon != "" {
			delete(set, canon)
		}
	}
	out := make([]string, 0, len(set))
	for _, f := range cur {
		lf := strings.ToLower(strings.TrimSpace(f))
		canon := metadata.NormalizeLockedField(f)
		if canon != "" && set[canon] {
			out = append(out, lf)
			delete(set, canon)
		}
	}
	for _, f := range lock {
		lf := strings.ToLower(strings.TrimSpace(f))
		canon := metadata.NormalizeLockedField(f)
		if canon != "" && set[canon] {
			out = append(out, lf)
			delete(set, canon)
		}
	}
	return out
}

func (s *Service) nfoFileNameForItem(ctx context.Context, ic *itemContext) string {
	if ic == nil || ic.item == nil {
		return "movie.nfo"
	}
	otherCount, err := s.db.CountOtherMediaItemsInDir(ctx, ic.item.ID, ic.item.TargetDir, ic.item.TargetDirID)
	multiWork := err == nil && otherCount > 0
	if !multiWork && !strings.EqualFold(strings.TrimSpace(ic.cfg.Artwork.NFOFileMode), config.NFOFileModeVideo) {
		return "movie.nfo"
	}
	primaryName := ""
	if files, ferr := s.db.ListMediaFiles(ctx, ic.item.ID); ferr == nil {
		var best *db.MediaFile
		for i := range files {
			f := &files[i]
			if f.Kind != "video" && f.Kind != "strm" {
				continue
			}
			if best == nil || (f.Part > 0 && (best.Part == 0 || f.Part < best.Part)) {
				best = f
			}
		}
		if best != nil {
			primaryName = strings.TrimSpace(best.FileName)
		}
	}
	fallback := firstNonEmpty(ic.item.Number, ic.item.OriginalNumber)
	return config.ResolveNFOFileName(config.NFOFileModeVideo, primaryName, fallback)
}

func findNFOAsset(assets []db.MediaAsset) *db.MediaAsset {
	var fallback *db.MediaAsset
	for i := range assets {
		if strings.EqualFold(assets[i].Kind, "nfo") {
			if strings.EqualFold(assets[i].AssetKey, "nfo") {
				return &assets[i]
			}
			if fallback == nil {
				fallback = &assets[i]
			}
		}
	}
	return fallback
}

func resolveLibraryLocalStrm(cfg config.AppConfig, categoryID, targetDir, relDir string) (string, string) {
	if !cfg.Strm.Enabled {
		return strings.TrimSpace(cfg.Cover.LocalStrmRoot), relDir
	}
	root := strings.TrimSpace(cfg.EffectiveStrmOutputRoot())
	effRel := relDir
	if resolved, err := strm.ResolveCloudTargetRelDir(cfg, categoryID, targetDir, relDir); err == nil && strings.TrimSpace(resolved) != "" {
		effRel = resolved
	}
	return root, effRel
}

func altNFOPathForItem(cfg config.AppConfig, ic *itemContext, nfoFileName, mode string) string {
	if ic == nil || ic.item == nil || ic.relDir == "" {
		return ""
	}
	art := effectiveArtworkConfig(cfg, ic.item.CategoryID)
	strmRoot, strmRelDir := resolveLibraryLocalStrm(cfg, ic.item.CategoryID, ic.item.TargetDir, ic.relDir)
	var root string
	rel := ic.relDir
	switch mode {
	case config.ArtworkModeMetadataDir:
		root = firstNonEmpty(art.MetadataRoot, strmRoot)
		if cfg.Strm.Enabled && (strings.TrimSpace(art.MetadataRoot) == "" || sameLocalPath(art.MetadataRoot, strmRoot)) {
			rel = strmRelDir
		}
	case config.ArtworkModeLocalStrm, config.ArtworkModeBoth:
		root = strmRoot
		rel = strmRelDir
	}
	if strings.TrimSpace(root) == "" || strings.TrimSpace(rel) == "" {
		return ""
	}
	dir, err := cover.ResolveLocalStrmDir(root, rel)
	if err != nil {
		return ""
	}
	return filepath.Join(dir, nfoFileName)
}

func (s *Service) hasAuthoritativeAltNFO(cfg config.AppConfig, root *db.LibraryRoot, item *db.MediaItem, assets []db.MediaAsset) bool {
	if item == nil {
		return false
	}
	if nfoAsset := findNFOAsset(assets); nfoAsset != nil && nfoAsset.Status == "present" {
		if nfoAsset.SourceURL == "local_strm" || nfoAsset.SourceURL == "metadata_dir" {
			return true
		}
		if nfoAsset.LocalPath != "" && item.TargetDir != "" && !isSameOrSubPath(nfoAsset.LocalPath, item.TargetDir) {
			return true
		}
	}
	if strings.TrimSpace(item.NFOXML) != "" {
		art := effectiveArtworkConfig(cfg, item.CategoryID)
		ic := &itemContext{cfg: cfg, item: item, root: root, relDir: relativeDirForItem(cfg, root, item.CategoryID, item.TargetDir)}
		mode := artworkDeliveryMode(cfg, ic, art)
		if mode == config.ArtworkModeLocalStrm || mode == config.ArtworkModeMetadataDir {
			return true
		}
	}
	return false
}

func verifyLocalOSFileIdentity(osPath string, expSize, expMtime int64, expFP string) error {
	st, err := os.Stat(osPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: %s 已移动或缺失", ErrIdentityConflict, osPath)
		}
		return err
	}
	if st.IsDir() || st.Size() != expSize || (expMtime > 0 && st.ModTime().Unix() != expMtime) {
		return fmt.Errorf("%w: %s 文件大小或修改时间已变化", ErrIdentityConflict, filepath.Base(osPath))
	}
	if storage.IsContentHash(expFP) {
		raw, err := os.ReadFile(osPath)
		if err != nil {
			return err
		}
		actual := fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
		if !strings.EqualFold(actual, expFP) {
			return fmt.Errorf("%w: %s 内容已被外部修改", ErrIdentityConflict, filepath.Base(osPath))
		}
	}
	return nil
}

func (s *Service) verifyNFOTargetBeforeOverwrite(ctx context.Context, ic *itemContext, nfoAsset *db.MediaAsset, nfoFileName, mode string) error {
	if nfoAsset == nil || nfoAsset.Status != "present" {
		return nil
	}
	if (mode == config.ArtworkModeCloud || mode == config.ArtworkModeBoth) &&
		nfoAsset.CloudFileID != "" && ic.item.TargetDir != "" && isSameOrSubPath(nfoAsset.LocalPath, ic.item.TargetDir) {
		assetBase := path.Base(cleanSlash(nfoAsset.LocalPath))
		if strings.EqualFold(assetBase, nfoFileName) {
			expected := fileIdentity{
				name:  assetBase,
				id:    nfoAsset.CloudFileID,
				size:  nfoAsset.Size,
				mtime: nfoAsset.Mtime,
				fp:    nfoAsset.Fingerprint,
			}
			if _, err := expected.verify(ctx, ic.client, ic.item.TargetDirID); err != nil {
				return err
			}
		}
	}
	if (mode == config.ArtworkModeLocalStrm || mode == config.ArtworkModeMetadataDir || mode == config.ArtworkModeBoth) &&
		(nfoAsset.SourceURL == "local_strm" || nfoAsset.SourceURL == "metadata_dir") && nfoAsset.LocalPath != "" {
		altPath := altNFOPathForItem(ic.cfg, ic, nfoFileName, mode)
		if altPath != "" && strings.EqualFold(filepath.ToSlash(altPath), filepath.ToSlash(nfoAsset.LocalPath)) {
			if err := verifyLocalOSFileIdentity(altPath, nfoAsset.Size, nfoAsset.Mtime, nfoAsset.Fingerprint); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) loadExistingNFOBytes(ctx context.Context, ic *itemContext) []byte {
	if ic == nil || ic.item == nil {
		return nil
	}
	assets, _ := s.db.ListMediaAssets(ctx, ic.item.ID)
	nfoAsset := findNFOAsset(assets)
	if nfoAsset != nil {
		st := strings.ToLower(strings.TrimSpace(nfoAsset.Status))
		if (st == "pending_sync" || st == "failed" || st == "partial" || st == "cached_only") && strings.TrimSpace(ic.item.NFOXML) != "" {
			return []byte(ic.item.NFOXML)
		}
	}

	nfoFileName := s.nfoFileNameForItem(ctx, ic)
	nfoCandidates := []string{nfoFileName}
	otherCount, oerr := s.db.CountOtherMediaItemsInDir(ctx, ic.item.ID, ic.item.TargetDir, ic.item.TargetDirID)
	if oerr == nil && otherCount <= 0 {
		if !strings.EqualFold(nfoFileName, "movie.nfo") {
			nfoCandidates = append(nfoCandidates, "movie.nfo")
		}
		if nfoAsset != nil && strings.TrimSpace(nfoAsset.LocalPath) != "" {
			assetBase := path.Base(cleanSlash(nfoAsset.LocalPath))
			if strings.HasSuffix(strings.ToLower(assetBase), ".nfo") && !slices.ContainsFunc(nfoCandidates, func(c string) bool { return strings.EqualFold(c, assetBase) }) {
				nfoCandidates = append(nfoCandidates, assetBase)
			}
		}
	}
	art := effectiveArtworkConfig(ic.cfg, ic.item.CategoryID)
	mode := artworkDeliveryMode(ic.cfg, ic, art)

	readLocalAlt := func(root, rel string) []byte {
		if strings.TrimSpace(root) == "" || strings.TrimSpace(rel) == "" {
			return nil
		}
		if dir, err := cover.ResolveLocalStrmDir(root, rel); err == nil {
			for _, cand := range nfoCandidates {
				if raw, rerr := os.ReadFile(filepath.Join(dir, cand)); rerr == nil && len(raw) > 0 {
					return raw
				}
			}
		}
		return nil
	}
	strmRoot, strmRelDir := resolveLibraryLocalStrm(ic.cfg, ic.item.CategoryID, ic.item.TargetDir, ic.relDir)
	readLocalStrmAlt := func() []byte {
		if b := readLocalAlt(strmRoot, strmRelDir); len(b) > 0 {
			return b
		}
		if ic.cfg.Strm.Enabled {
			return readLocalAlt(ic.cfg.Cover.LocalStrmRoot, ic.relDir)
		}
		return nil
	}
	readCloudMedia := func() []byte {
		if ic.client == nil || ic.item.TargetDirID == "" {
			return nil
		}
		acc, ok := ic.client.(storage.FileAccessClient)
		if !ok || acc == nil {
			return nil
		}
		entries, err := ic.client.ListDir(ctx, ic.item.TargetDirID)
		if err != nil {
			return nil
		}
		for _, cand := range nfoCandidates {
			for _, e := range entries {
				if !e.IsDir && strings.EqualFold(e.Name, cand) {
					if raw, derr := acc.DownloadBytes(ctx, e.ID, maxScanNFOSize, downloadOptsFromConfig(ic.cfg)); derr == nil && len(raw) > 0 {
						return raw
					}
					break
				}
			}
		}
		return nil
	}
	readAuthoritativeAlt := func() []byte {
		if nfoAsset == nil || nfoAsset.Status != "present" || nfoAsset.LocalPath == "" {
			return nil
		}
		if nfoAsset.SourceURL == "local_strm" || nfoAsset.SourceURL == "metadata_dir" ||
			(ic.item.TargetDir != "" && !isSameOrSubPath(nfoAsset.LocalPath, ic.item.TargetDir)) {
			if raw, err := os.ReadFile(filepath.FromSlash(nfoAsset.LocalPath)); err == nil && len(raw) > 0 {
				return raw
			}
		}
		return nil
	}
	readDB := func() []byte {
		if strings.TrimSpace(ic.item.NFOXML) != "" {
			return []byte(ic.item.NFOXML)
		}
		return nil
	}

	switch mode {
	case config.ArtworkModeMetadataDir:
		metaRoot := firstNonEmpty(art.MetadataRoot, strmRoot)
		metaRel := ic.relDir
		if ic.cfg.Strm.Enabled && (strings.TrimSpace(art.MetadataRoot) == "" || sameLocalPath(art.MetadataRoot, strmRoot)) {
			metaRel = strmRelDir
		}
		for _, b := range [][]byte{readLocalAlt(metaRoot, metaRel), readAuthoritativeAlt(), readDB(), readCloudMedia()} {
			if len(b) > 0 {
				return b
			}
		}
	case config.ArtworkModeLocalStrm:
		for _, b := range [][]byte{readLocalStrmAlt(), readAuthoritativeAlt(), readDB(), readCloudMedia()} {
			if len(b) > 0 {
				return b
			}
		}
	case config.ArtworkModeBoth:
		for _, b := range [][]byte{readLocalStrmAlt(), readCloudMedia(), readAuthoritativeAlt(), readDB()} {
			if len(b) > 0 {
				return b
			}
		}
	default:
		if nfoAsset != nil && nfoAsset.Status == "present" && (nfoAsset.SourceURL == "local_strm" || nfoAsset.SourceURL == "metadata_dir") {
			for _, b := range [][]byte{readAuthoritativeAlt(), readDB(), readCloudMedia()} {
				if len(b) > 0 {
					return b
				}
			}
		}
		for _, b := range [][]byte{readCloudMedia(), readLocalStrmAlt(), readLocalAlt(ic.cfg.Artwork.MetadataRoot, ic.relDir), readDB()} {
			if len(b) > 0 {
				return b
			}
		}
	}
	return nil
}

func (s *Service) loadExistingNFODoc(ctx context.Context, ic *itemContext) *nfo.Document {
	raw := s.loadExistingNFOBytes(ctx, ic)
	if len(raw) == 0 {
		return nil
	}
	doc, err := nfo.Parse(raw)
	if err != nil {
		return nil
	}
	return doc
}

func (s *Service) persistAndDeliverNFO(ctx context.Context, ic *itemContext, xmlBytes []byte, overwrite string) (*NFODeliveryResult, error) {
	if len(xmlBytes) == 0 {
		return nil, nil
	}
	nfoFileName := s.nfoFileNameForItem(ctx, ic)
	art := effectiveArtworkConfig(ic.cfg, ic.item.CategoryID)
	mode := artworkDeliveryMode(ic.cfg, ic, art)
	if storage.NormalizeOverwritePolicy(overwrite) == storage.OverwriteOverwrite {
		assets, _ := s.db.ListMediaAssets(ctx, ic.item.ID)
		if err := s.verifyNFOTargetBeforeOverwrite(ctx, ic, findNFOAsset(assets), nfoFileName, mode); err != nil {
			return nil, err
		}
	}

	fp := fmt.Sprintf("sha256:%x", sha256.Sum256(xmlBytes))
	rev, err := s.db.BeginMediaNFOSave(ctx, ic.item, string(xmlBytes), fp)
	if err != nil {
		return nil, err
	}

	res := &NFODeliveryResult{SavedToDB: true}
	delivered, warnings, fatalErr := s.deliverFile(ctx, ic, art, nfoFileName, xmlBytes, overwrite)
	res.WrittenTargets = slices.Clone(delivered)
	res.Warnings = uniqueStrings(warnings)
	if fatalErr != nil {
		if !slices.Contains(res.Warnings, fatalErr.Error()) {
			res.Warnings = append(res.Warnings, fatalErr.Error())
		}
		res.Status = "failed"
		res.Retryable = true
		_, _ = s.db.CompleteMediaNFODelivery(context.WithoutCancel(ctx), ic.item.ID, rev, &db.MediaAsset{
			Status:      "failed",
			Provider:    ic.item.Provider,
			ErrorMsg:    strings.Join(res.Warnings, "; "),
			Fingerprint: fp,
		})
		return res, fatalErr
	}
	switch {
	case len(delivered) > 0 && len(res.Warnings) == 0:
		res.Status = "synced"
		res.Retryable = false
	case len(delivered) > 0 && len(res.Warnings) > 0:
		res.Status = "partial"
		res.Retryable = true
	case len(res.Warnings) > 0:
		res.Status = "failed"
		res.Retryable = true
	default:
		res.Status = "cached_only"
		res.Retryable = true
	}

	nfoAsset := &db.MediaAsset{
		Provider:    ic.item.Provider,
		Fingerprint: fp,
	}
	hasCloud := slices.Contains(delivered, "cloud:"+nfoFileName)
	hasMeta := slices.Contains(delivered, "metadata:"+nfoFileName)
	hasLocalStrm := slices.Contains(delivered, nfoFileName)

	switch {
	case hasCloud:
		target := targetDeliveryIdentity(ctx, ic, delivered, nfoFileName, xmlBytes)
		nfoAsset.LocalPath = joinSlash(ic.item.TargetDir, nfoFileName)
		nfoAsset.CloudFileID = target.id
		nfoAsset.Size = int64(len(xmlBytes))
		nfoAsset.Mtime = target.mtime
		nfoAsset.Fingerprint = firstNonEmpty(target.fp, fp)
		if hasLocalStrm {
			nfoAsset.SourceURL = "both"
		} else {
			nfoAsset.SourceURL = "cloud"
		}
	case hasMeta:
		altPath := altNFOPathForItem(ic.cfg, ic, nfoFileName, config.ArtworkModeMetadataDir)
		nfoAsset.LocalPath = filepath.ToSlash(altPath)
		nfoAsset.SourceURL = "metadata_dir"
		nfoAsset.Size = int64(len(xmlBytes))
		if st, serr := os.Stat(altPath); serr == nil {
			nfoAsset.Mtime = st.ModTime().Unix()
		}
	case hasLocalStrm:
		altPath := altNFOPathForItem(ic.cfg, ic, nfoFileName, config.ArtworkModeLocalStrm)
		nfoAsset.LocalPath = filepath.ToSlash(altPath)
		nfoAsset.SourceURL = "local_strm"
		nfoAsset.Size = int64(len(xmlBytes))
		if st, serr := os.Stat(altPath); serr == nil {
			nfoAsset.Mtime = st.ModTime().Unix()
		}
	}

	switch res.Status {
	case "synced":
		nfoAsset.Status = "present"
	case "partial":
		nfoAsset.Status = "partial"
		nfoAsset.ErrorMsg = strings.Join(res.Warnings, "; ")
	case "failed":
		nfoAsset.Status = "failed"
		nfoAsset.ErrorMsg = strings.Join(res.Warnings, "; ")
		nfoAsset.LocalPath = ""
		nfoAsset.CloudFileID = ""
		nfoAsset.Size = 0
		nfoAsset.Mtime = 0
	default:
		nfoAsset.Status = "cached_only"
		nfoAsset.LocalPath = ""
		nfoAsset.CloudFileID = ""
		nfoAsset.Size = 0
		nfoAsset.Mtime = 0
	}

	if ok, cerr := s.db.CompleteMediaNFODelivery(ctx, ic.item.ID, rev, nfoAsset); cerr == nil && !ok {
		res.Warnings = append(res.Warnings, "NFO 在写入期间已被更新的编辑取代")
	}
	return res, nil
}

// GetNFO returns the current movie.nfo XML and parsed Document for itemID.
func (s *Service) GetNFO(ctx context.Context, itemID int64) (*NFODocumentView, error) {
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	defer ic.close()
	raw := s.loadExistingNFOBytes(ctx, ic)
	if len(raw) > 0 {
		doc, err := nfo.Parse(raw)
		if err == nil {
			return &NFODocumentView{ItemID: itemID, XML: string(raw), Document: doc}, nil
		}
	}
	doc := itemToNFODoc(ic.item)
	if links, lerr := s.db.ListMediaActors(ctx, ic.item.ID); lerr == nil && len(links) > 0 {
		applyActorThumbsToNFODoc(doc, actorThumbsFromLinks(links), false)
	}
	rendered, err := nfo.Render(doc)
	if err != nil {
		return nil, err
	}
	return &NFODocumentView{ItemID: itemID, XML: string(rendered), Document: doc}, nil
}

// SaveNFO parses xmlText, syncs its fields back into media_items & actors, and writes movie.nfo safely.
func (s *Service) SaveNFO(ctx context.Context, itemID int64, xmlText string) (*ItemDetail, error) {
	if strings.TrimSpace(xmlText) == "" {
		return nil, fmt.Errorf("%w: nfo xml is empty", ErrInvalidArgument)
	}
	doc, err := nfo.Parse([]byte(xmlText))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidArgument, err)
	}
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	defer ic.close()
	applyNFODocToItem(ic.item, doc, false)
	ic.item.NFOXML = xmlText
	ic.item.NFOUpdatedAt = s.now().Unix()
	nfoDelivery, err := s.persistAndDeliverNFO(ctx, ic, []byte(xmlText), string(storage.OverwriteOverwrite))
	if err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || nfoDelivery == nil) {
		return nil, err
	}
	if len(ic.item.Actors) > 0 {
		s.syncActorsFromItem(ctx, ic.item.ID, ic.item.Actors)
	}
	detail, err := s.GetItemDetail(ctx, itemID)
	if err != nil {
		return nil, err
	}
	detail.NFODelivery = nfoDelivery
	return detail, nil
}

// RescrapeItem performs an in-place rescrape honoring LockedFields and OverwritePolicy.
func (s *Service) RescrapeItem(ctx context.Context, itemID int64, opts RescrapeOptions) (*RescrapeResult, error) {
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	defer ic.close()
	eng, err := s.opts.ScraperFactory(ic.cfg)
	if err != nil {
		return nil, err
	}

	scrapeOpts := &scraper.ScrapeOptions{
		Providers:    opts.Providers,
		Force:        opts.ForceProviders,
		Dir:          ic.item.TargetDir,
		Existing:     itemToMetadataMovie(ic.item),
		LockedFields: slices.Clone(ic.item.LockedFields),
		NoCache:      opts.NoCache,
	}

	var (
		scrapeRes *metadata.ScrapeResult
		mv        *metadata.Movie
	)
	switch {
	case strings.TrimSpace(opts.URL) != "":
		scrapeRes, err = eng.ScrapeURL(ctx, opts.URL, scrapeOpts)
		if err != nil {
			return nil, err
		}
		mv = &scrapeRes.Movie
	case strings.TrimSpace(opts.Provider) != "" && strings.TrimSpace(opts.CandidateID) != "":
		mv, err = eng.GetMovie(ctx, opts.Provider, opts.CandidateID, scrapeOpts)
		if err != nil {
			return nil, err
		}
		scrapeRes = &metadata.ScrapeResult{Movie: *mv}
	default:
		num := firstNonEmpty(opts.Number, ic.item.Number, ic.item.OriginalNumber, ic.item.Title)
		if num == "" {
			return nil, fmt.Errorf("%w: item has no number or title to scrape", ErrInvalidArgument)
		}
		scrapeRes, err = eng.ScrapeByNumber(ctx, num, scrapeOpts)
		if err != nil {
			return nil, err
		}
		mv = &scrapeRes.Movie
	}

	out := &RescrapeResult{
		Movie:    *mv,
		Traces:   scrapeRes.Traces,
		Warnings: slices.Clone(scrapeRes.Warnings),
		Conflict: scrapeRes.Conflict,
		Reason:   scrapeRes.ConflictReason,
		Cands:    scrapeRes.Candidates,
	}
	if scrapeRes.Conflict {
		detail, _ := s.GetItemDetail(ctx, itemID)
		out.Item = detail
		return out, nil
	}

	applyMovieToItemRespectingLocks(ic.item, mv)
	if err := s.db.UpsertMediaItem(ctx, ic.item); err != nil {
		return nil, err
	}
	if !nfo.IsLocked(ic.item.LockedFields, "actors") && len(ic.item.Actors) > 0 {
		s.syncActorsFromItem(ctx, ic.item.ID, ic.item.Actors)
	}
	var actorAvatarMap map[string]string
	if len(ic.item.Actors) > 0 {
		actorAvatarMap = s.ensureActorAvatars(ctx, ic.item.Actors, mv.ActorAvatars)
	}

	art := effectiveArtworkConfig(ic.cfg, ic.item.CategoryID)
	policy := strings.TrimSpace(opts.OverwritePolicy)
	if policy == "" {
		policy = art.OverwritePolicy
	}
	if policy == "" {
		policy = config.OverwriteFillMissing
	}

	wantArt := art.Enabled
	if opts.DownloadArtwork != nil {
		wantArt = *opts.DownloadArtwork
	}
	wantNFO := art.GenerateNFO
	if opts.WriteNFO != nil {
		wantNFO = *opts.WriteNFO
	}

	var hasPoster, hasThumb, hasFanart, hasTrailer bool
	if wantArt {
		del, warns, fatalErr := s.deliverItemArtworkFromMovie(ctx, ic, art, mv, policy)
		out.Delivered = append(out.Delivered, del...)
		out.Warnings = append(out.Warnings, warns...)
		if fatalErr != nil {
			return nil, fatalErr
		}
		hasPoster = slices.Contains(del, "poster.jpg") || slices.Contains(del, "cloud:poster.jpg") || slices.Contains(del, "metadata:poster.jpg")
		hasThumb = slices.Contains(del, "thumb.jpg") || slices.Contains(del, "cloud:thumb.jpg") || slices.Contains(del, "metadata:thumb.jpg")
		hasFanart = slices.Contains(del, "fanart.jpg") || slices.Contains(del, "cloud:fanart.jpg") || slices.Contains(del, "metadata:fanart.jpg")
		hasTrailer = slices.Contains(del, "trailer.mp4") || slices.Contains(del, "cloud:trailer.mp4") || slices.Contains(del, "metadata:trailer.mp4")
	}

	var nfoDelivery *NFODeliveryResult
	if wantNFO {
		nfoFileName := s.nfoFileNameForItem(ctx, ic)
		incomingDoc := movieToNFODoc(mv, hasPoster, hasThumb, hasFanart, hasTrailer)
		applyActorThumbsToNFODoc(incomingDoc, actorAvatarMap, true)
		applyActorThumbsToNFODoc(incomingDoc, mv.ActorAvatars, false)
		existingDoc := s.loadExistingNFODoc(ctx, ic)
		merged := nfo.MergeLocked(existingDoc, incomingDoc, ic.item.LockedFields)
		if xmlBytes, merr := nfo.Render(merged); merr == nil {
			delRes, nerr := s.persistAndDeliverNFO(ctx, ic, xmlBytes, policy)
			nfoDelivery = delRes
			if delRes != nil {
				out.Warnings = append(out.Warnings, delRes.Warnings...)
				if len(delRes.WrittenTargets) > 0 {
					out.Delivered = append(out.Delivered, nfoFileName)
				}
			}
			if nerr != nil {
				if isFatal(nerr) || errors.Is(nerr, ErrIdentityConflict) {
					return nil, nerr
				}
				if delRes == nil {
					out.Warnings = append(out.Warnings, "deliver "+nfoFileName+": "+nerr.Error())
				}
			}
		}
	}

	detail, err := s.GetItemDetail(ctx, itemID)
	if err != nil {
		return nil, err
	}
	detail.NFODelivery = nfoDelivery
	out.Item = detail
	return out, nil
}

func (s *Service) deliverItemArtworkFromMovie(
	ctx context.Context,
	ic *itemContext,
	art config.ArtworkConfig,
	mv *metadata.Movie,
	policy string,
) (delivered []string, warnings []string, fatalErr error) {
	posterImg, fanartImg, posterURL, fanartURL, dlWarns := s.fetchRemoteArtworkImages(ctx, ic.cfg, mv, art.PreferHDPoster)
	warnings = append(warnings, dlWarns...)

	if posterImg != nil || fanartImg != nil {
		rendered, err := artwork.RenderArtwork(posterImg, fanartImg, artworkOptsForItem(art, ic.item))
		if err != nil {
			warnings = append(warnings, "render artwork: "+err.Error())
		} else {
			cacheName := s.saveArtworkCache(ic.item.ID, rendered.PosterJPEG, rendered.FanartJPEG)
			deliverPart := func(enabled bool, kind, relFile string, data []byte, srcURL string, img image.Image) {
				if !enabled || len(data) == 0 {
					return
				}
				del, warns, fErr := s.deliverFile(ctx, ic, art, relFile, data, policy)
				warnings = append(warnings, warns...)
				if fErr != nil {
					fatalErr = fErr
					return
				}
				delivered = append(delivered, del...)
				var w, h int
				if img != nil {
					w, h = img.Bounds().Dx(), img.Bounds().Dy()
				}
				cf := ""
				if kind == "poster" {
					cf = cacheName
				}
				s.recordArtworkDelivery(ctx, ic, del, relFile, data, kind, kind, srcURL, cf, ic.item.Provider, w, h)
			}
			deliverPart(art.DownloadPoster, "poster", "poster.jpg", rendered.PosterJPEG, posterURL, posterImg)
			if fatalErr != nil {
				return delivered, warnings, fatalErr
			}
			deliverPart(art.DownloadThumb, "thumb", "thumb.jpg", rendered.ThumbJPEG, fanartURL, fanartImg)
			if fatalErr != nil {
				return delivered, warnings, fatalErr
			}
			deliverPart(art.DownloadFanart, "fanart", "fanart.jpg", rendered.FanartJPEG, fanartURL, fanartImg)
			if fatalErr != nil {
				return delivered, warnings, fatalErr
			}
		}
	}

	if art.DownloadExtrafanart && len(mv.ExtraFanart) > 0 && art.MaxExtrafanart > 0 {
		if dl := s.effectiveArtworkDownloader(ic.cfg); dl != nil {
			extras, errs := dl.DownloadExtraFanart(ctx, mv.ExtraFanart, art.MaxExtrafanart, 400, 200)
			for _, e := range errs {
				warnings = append(warnings, e.Error())
			}
			for _, ex := range extras {
				rel := "extrafanart/" + ex.Name
				del, warns, fErr := s.deliverFile(ctx, ic, art, rel, ex.Data, policy)
				warnings = append(warnings, warns...)
				if fErr != nil {
					return delivered, warnings, fErr
				}
				delivered = append(delivered, del...)
				s.recordArtworkDelivery(ctx, ic, del, rel, ex.Data, "extrafanart", ex.Name, ex.SourceURL, "", ic.item.Provider, ex.Width, ex.Height)
			}
		}
	}

	if trailerFetcher := s.effectiveTrailerFetcher(ic.cfg); art.DownloadTrailer && strings.TrimSpace(mv.TrailerURL) != "" && trailerFetcher != nil {
		data, ext, err := trailerFetcher.DownloadTrailer(ctx, mv.TrailerURL, 0)
		if err != nil {
			warnings = append(warnings, "download trailer: "+err.Error())
			s.recordAssetWithMeta(ctx, ic.item.ID, "trailer", "trailer", mv.TrailerURL, "", "", "", "failed", ic.item.Provider, err.Error(), 0, 0, 0, 0, "")
		} else {
			if ext == "" {
				ext = ".mp4"
			}
			rel := "trailer" + ext
			del, warns, fErr := s.deliverFile(ctx, ic, art, rel, data, policy)
			warnings = append(warnings, warns...)
			if fErr != nil {
				return delivered, warnings, fErr
			}
			delivered = append(delivered, del...)
			s.recordArtworkDelivery(ctx, ic, del, rel, data, "trailer", "trailer", mv.TrailerURL, "", ic.item.Provider, 0, 0)
		}
	}
	return delivered, warnings, nil
}

// BatchRescrape runs RescrapeItem sequentially over itemIDs and aggregates per-item outcomes.
func (s *Service) BatchRescrape(ctx context.Context, itemIDs []int64, opts RescrapeOptions) (*BatchResult, error) {
	res := &BatchResult{
		Total:   len(itemIDs),
		Results: make([]BatchItemStatus, 0, len(itemIDs)),
	}
	for _, id := range itemIDs {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		_, err := s.RescrapeItem(ctx, id, opts)
		if err != nil {
			res.Failed++
			res.Results = append(res.Results, BatchItemStatus{ItemID: id, OK: false, Error: err.Error()})
			if isFatal(err) {
				return res, err
			}
			continue
		}
		res.Succeeded++
		res.Results = append(res.Results, BatchItemStatus{ItemID: id, OK: true})
	}
	return res, nil
}

// ReorganizeItem reorganizes an indexed item's directory and files using its existing metadata
// under the selected organize mode (move, copy, hardlink, symlink, inplace, reorganize).
func (s *Service) ReorganizeItem(ctx context.Context, itemID int64, opts ReorganizeOptions) (*ReorganizeResult, error) {
	initial, err := s.getItem(ctx, itemID)
	if err != nil {
		return nil, err
	}
	release, err := s.reserveRoot(initial.RootID, nil)
	if err != nil {
		return nil, err
	}
	defer release()
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	defer ic.close()
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "" {
		if ic.root != nil && ic.root.OrganizeMode != "" {
			mode = strings.ToLower(strings.TrimSpace(ic.root.OrganizeMode))
		} else {
			mode = config.OrganizeModeMove
		}
	}
	switch mode {
	case config.OrganizeModeMove, config.OrganizeModeCopy, config.OrganizeModeHardlink,
		config.OrganizeModeSymlink, config.OrganizeModeInplace, config.OrganizeModeReorganize:
	default:
		return nil, fmt.Errorf("%w: unsupported organize mode %q", ErrInvalidArgument, mode)
	}

	if err := validateBackendMode(ic.client, mode); err != nil {
		return nil, err
	}

	storageScope := s.storageScopeForRoot(ic.cfg, ic.root, ic.client)
	if ic.item.RootID != initial.RootID || storageScope == "" || db.NormalizeStorageScope(ic.item.StorageScope) != storageScope ||
		(ic.item.RootID > 0 && (ic.root == nil || db.NormalizeStorageScope(ic.root.StorageScope) != storageScope)) {
		return nil, fmt.Errorf("%w: 存储实例与原媒体库不匹配或尚未验证，请核对后扫描", ErrIdentityConflict)
	}
	if ic.item.TargetDirID == "" {
		return nil, fmt.Errorf("%w: 作品缺少来源目录，请先扫描", ErrIdentityConflict)
	}
	files, err := s.db.ListMediaFiles(ctx, itemID)
	if err != nil {
		return nil, err
	}
	meta := jav.Meta{
		Number:      firstNonEmpty(ic.item.Number, ic.item.OriginalNumber, "unknown"),
		Title:       firstNonEmpty(ic.item.TranslatedTitle, ic.item.Title, ic.item.OriginalTitle),
		Actors:      slices.Clone(ic.item.Actors),
		ReleaseDate: ic.item.ReleaseDate,
		Maker:       ic.item.Maker,
		Studio:      ic.item.Maker,
		Label:       ic.item.Label,
		Series:      ic.item.Series,
		Suffix:      ic.item.Suffix,
	}
	if ic.item.Year > 0 {
		meta.Year = strconv.Itoa(ic.item.Year)
	}

	baseRoot := strings.TrimSpace(opts.TargetRootDir)
	if baseRoot == "" && ic.root != nil {
		baseRoot = ic.root.RootPath
	}
	if baseRoot == "" {
		baseRoot = path.Dir(cleanSlash(ic.item.TargetDir))
	}

	var newRelDir string
	if mode == config.OrganizeModeInplace {
		newRelDir = ic.relDir
	} else {
		newRelDir = jav.RenderDir(opts.DirTemplate, meta, ic.cfg.Jav)
	}
	newDirPath := ic.item.TargetDir
	if mode != config.OrganizeModeInplace {
		if strings.EqualFold(ic.client.BackendName(), config.BackendLocal) && ic.root != nil && strings.EqualFold(cleanSlash(baseRoot), cleanSlash(ic.root.RootPath)) {
			newDirPath = joinSlash(ic.root.RootPath, newRelDir)
		} else {
			newDirPath = joinSlash(baseRoot, newRelDir)
		}
	}

	out := &ReorganizeResult{
		ItemID: itemID,
		Mode:   mode,
		DryRun: opts.DryRun,
		OldDir: ic.item.TargetDir,
		NewDir: newDirPath,
	}

	pacer := storage.NewPacerFromConfig(ic.cfg.Engine, opts.DryRun, nil)
	srcDirID := ic.item.TargetDirID
	assets, err := s.db.ListMediaAssets(ctx, itemID)
	if err != nil {
		return nil, err
	}

	// Snapshot original owned filenames and multi-work status BEFORE moving/copying files.
	ownOrigNames := make(map[string]bool, len(files))
	ownOrigStems := make(map[string]bool, len(files))
	for _, f := range files {
		cleanName := strings.TrimSpace(f.FileName)
		if cleanName == "" {
			continue
		}
		ownOrigNames[strings.ToLower(cleanName)] = true
		if f.Kind == "video" || f.Kind == "strm" {
			stem := strings.TrimSuffix(cleanName, filepath.Ext(cleanName))
			if stem != "" {
				ownOrigStems[strings.ToLower(stem)] = true
			}
		}
	}
	otherCount, err := s.db.CountOtherMediaItemsInDir(ctx, ic.item.ID, ic.item.TargetDir, srcDirID)
	if err != nil {
		return nil, err
	}
	isMultiWorkDir := otherCount > 0
	foreignSubNames := map[string]bool{}
	ownWorkKey := workKeyForReorganizedItem(ic.item, files)
	ents, err := ic.client.ListDir(ctx, srcDirID)
	if err != nil {
		return nil, err
	}
	var dirNames []string
	for _, e := range ents {
		if e.IsDir {
			continue
		}
		if isFeatureVideoName(e.Name) {
			dirNames = append(dirNames, e.Name)
			if !ownOrigNames[strings.ToLower(strings.TrimSpace(e.Name))] {
				isMultiWorkDir = true
			}
		} else if subtitle.ParseSubtitleFile(e.Name).IsSubtitle {
			dirNames = append(dirNames, e.Name)
		}
	}
	if len(dirNames) > 0 {
		for _, g := range jav.GroupFilesByWork(dirNames) {
			if g.WorkKey != "" && ownWorkKey != "" && !strings.EqualFold(g.WorkKey, ownWorkKey) {
				for _, sf := range g.Subtitles {
					foreignSubNames[strings.ToLower(strings.TrimSpace(sf.Name))] = true
				}
			}
		}
	}

	// Count video files for part naming.
	var videoCount int
	for _, f := range files {
		if f.Kind == "video" || f.Kind == "strm" {
			videoCount++
		}
	}

	if videoCount == 0 {
		return nil, fmt.Errorf("%w: 缺少已索引视频", ErrIdentityConflict)
	}
	var work []workTransfer
	partStems := map[int]string{}
	primaryStem := ""
	for _, f := range files {
		if f.Kind != "video" && f.Kind != "strm" {
			continue
		}
		m := meta
		if videoCount > 1 && f.Part > 0 {
			m.Part = jav.FormatPart(f.Part, ic.cfg.Jav)
		}
		ext := filepath.Ext(f.FileName)
		newName := jav.RenderFile(opts.FileTemplate, m, ext, ic.cfg.Jav)
		stem := strings.TrimSuffix(newName, filepath.Ext(newName))
		if primaryStem == "" {
			primaryStem = stem
		}
		partStems[f.Part] = stem
		work = append(work, workTransfer{srcParent: srcDirID, src: indexedIdentity(f), dstName: newName, file: &f})
	}

	// Handle subtitles belonging to this item; skip any subtitle owned by or matching another work.
	keptSubCount := 0
	for _, f := range files {
		if f.Kind != "subtitle" {
			continue
		}
		if foreignSubNames[strings.ToLower(strings.TrimSpace(f.FileName))] || isSubtitleOwnedByOtherWork(f.FileName, ic.item) {
			out.Warnings = append(out.Warnings, "skipped foreign subtitle "+f.FileName)
			continue
		}
		stem := firstNonEmpty(partStems[f.Part], primaryStem)
		info := jav.ParseSubtitle(f.FileName)
		newName := jav.RenderSubtitleName(stem, info, filepath.Ext(f.FileName))
		work = append(work, workTransfer{srcParent: srcDirID, src: indexedIdentity(f), dstName: newName, file: &f})
		keptSubCount++
	}
	if mode != config.OrganizeModeInplace {
		sidecars, warnings, err := s.planSidecars(ctx, ic, ents, assets, isMultiWorkDir, ownOrigStems)
		if err != nil {
			return nil, err
		}
		work = append(work, sidecars...)
		out.Warnings = append(out.Warnings, warnings...)
	}
	for i := range work {
		op := &work[i]
		if _, err := op.src.verify(ctx, ic.client, op.srcParent); err != nil {
			return nil, err
		}
		opVerb := mode
		if op.copyOnly {
			opVerb = config.OrganizeModeCopy
		}
		out.Operations = append(out.Operations, fmt.Sprintf("%s %s -> %s", opVerb, op.src.name, op.dstName))
	}

	targetRoot, err := s.resolveReorganizeTargetRoot(ctx, ic, mode, storageScope, baseRoot, newDirPath)
	if err != nil {
		return nil, err
	}
	if targetRoot != nil && targetRoot.ID != initial.RootID {
		releaseTarget, rerr := s.reserveRoot(targetRoot.ID, nil)
		if rerr != nil {
			return nil, rerr
		}
		defer releaseTarget()
	}

	destDirRef, err := resolveWorkDestination(ctx, ic, mode, baseRoot, newRelDir, pacer)
	if err != nil {
		return nil, err
	}
	out.NewDirID = destDirRef

	storedTargetDir := newDirPath
	if mode != config.OrganizeModeInplace && strings.EqualFold(ic.client.BackendName(), config.BackendLocal) && destDirRef != "" {
		effectiveRoot := targetRoot
		if effectiveRoot == nil {
			effectiveRoot = ic.root
		}
		targetUsesVirtual := effectiveRoot != nil &&
			strings.TrimSpace(ic.cfg.LocalRoot) != "" &&
			!isSameOrSubPath(cleanSlash(effectiveRoot.RootPath), cleanSlash(ic.cfg.LocalRoot)) &&
			!isStandaloneLocalRootPath(ic.cfg.LocalRoot, effectiveRoot.RootPath)
		if targetUsesVirtual {
			storedTargetDir = cleanSlash(destDirRef)
			out.NewDir = storedTargetDir
		} else {
			rootCfg, _ := rootStorageConfig(ic.cfg, effectiveRoot)
			localBase := strings.TrimSpace(rootCfg.LocalRoot)
			if localBase == "" && effectiveRoot != nil {
				localBase = effectiveRoot.RootPath
			}
			if localBase != "" {
				storedTargetDir = joinSlash(localBase, destDirRef)
			}
		}
	}
	if err := preflightWork(ctx, ic.client, work, mode, destDirRef, pacer); err != nil {
		return nil, err
	}
	targetCategoryID := ic.item.CategoryID
	if targetRoot != nil && strings.TrimSpace(targetRoot.CategoryID) != "" {
		targetCategoryID = targetRoot.CategoryID
	}
	targetRelDir := newRelDir
	if targetRoot != nil {
		if rel := relativeDirForItem(ic.cfg, targetRoot, targetCategoryID, storedTargetDir); rel != "" {
			targetRelDir = rel
		}
	} else if rel, ok := matchCategoryLibraryRelDir(ic.cfg, targetCategoryID, storedTargetDir); ok {
		targetRelDir = rel
	}
	_, srcStrmRel := resolveLibraryLocalStrm(ic.cfg, ic.item.CategoryID, ic.item.TargetDir, ic.relDir)
	_, dstStrmRel := resolveLibraryLocalStrm(ic.cfg, targetCategoryID, storedTargetDir, targetRelDir)
	if !isMultiWorkDir && (mode == config.OrganizeModeMove || mode == config.OrganizeModeReorganize) &&
		srcStrmRel != "" && dstStrmRel != "" &&
		(srcStrmRel != dstStrmRel || (targetRoot != nil && targetRoot.ID != initial.RootID)) {
		local, err := s.planLocalArtifacts(ctx, ic, targetCategoryID, storedTargetDir, targetRelDir, pacer, out)
		if err != nil {
			return nil, err
		}
		work = append(work, local...)
	}
	if targetRoot != nil {
		out.NewRootID = targetRoot.ID
	}
	if opts.DryRun {
		return out, nil
	}
	prevRootID := ic.item.RootID
	if targetRoot != nil {
		ic.root = targetRoot
		ic.item.RootID = targetRoot.ID
		ic.relDir = relativeDirForItem(ic.cfg, targetRoot, targetCategoryID, storedTargetDir)
	} else if rel, ok := matchCategoryLibraryRelDir(ic.cfg, targetCategoryID, storedTargetDir); ok {
		ic.relDir = rel
	}
	ic.item.HasSubtitle = keptSubCount > 0 || jav.ParseName(ic.item.Number+ic.item.Suffix).HasChineseSub || strings.Contains(strings.ToUpper(ic.item.Suffix), "C")
	ic.item.TargetDir = storedTargetDir
	ic.item.TargetDirID = destDirRef
	if err := s.applyWork(ctx, prevRootID, ic, work, assets, mode, pacer); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) resolveReorganizeTargetRoot(ctx context.Context, ic *itemContext, mode, storageScope, baseRoot, newDirPath string) (*db.LibraryRoot, error) {
	if mode == config.OrganizeModeInplace || ic == nil || ic.client == nil {
		return ic.root, nil
	}
	roots, err := s.db.ListLibraryRoots(ctx, "", ic.client.BackendName())
	if err != nil {
		return nil, err
	}
	candidates := []string{cleanSlash(newDirPath), cleanSlash(baseRoot)}
	if strings.EqualFold(ic.client.BackendName(), config.BackendLocal) && strings.TrimSpace(ic.cfg.LocalRoot) != "" {
		if base := cleanSlash(baseRoot); base != "" && !isSameOrSubPath(base, ic.cfg.LocalRoot) && !isStandaloneLocalRootPath(ic.cfg.LocalRoot, base) {
			candidates = append(candidates, joinSlash(ic.cfg.LocalRoot, newDirPath), joinSlash(ic.cfg.LocalRoot, base))
		}
	}

	var best *db.LibraryRoot
	bestLen := -1
	for i := range roots {
		r := &roots[i]
		rScope := db.NormalizeStorageScope(r.StorageScope)
		if rScope == "" {
			rScope = s.storageScopeForRoot(ic.cfg, r, ic.client)
		}
		matched := false
		for _, c := range candidates {
			if c != "" && isSameOrSubPath(c, r.RootPath) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		if rScope != storageScope {
			if strings.TrimSpace(baseRoot) != "" && isSameOrSubPath(baseRoot, r.RootPath) {
				return nil, fmt.Errorf("%w: 目标媒体库 %s 的存储实例 (%s) 与当前作品 (%s) 不一致", ErrStorageMismatch, r.RootPath, rScope, storageScope)
			}
			continue
		}
		rpLen := len(cleanSlash(r.RootPath))
		if best == nil || rpLen > bestLen ||
			(rpLen == bestLen && r.RootKind == "library" && best.RootKind != "library") ||
			(rpLen == bestLen && r.RootKind == best.RootKind && r.ID == ic.item.RootID) {
			cp := *r
			best = &cp
			bestLen = rpLen
		}
	}
	if best != nil {
		return best, nil
	}
	return ic.root, nil
}

func workKeyForReorganizedItem(item *db.MediaItem, files []db.MediaFile) string {
	var fnames []string
	for _, f := range files {
		if (f.Kind == "video" || f.Kind == "strm") && strings.TrimSpace(f.FileName) != "" {
			fnames = append(fnames, f.FileName)
		}
	}
	if len(fnames) > 0 {
		for _, g := range jav.GroupFilesByWork(fnames) {
			if len(g.Videos) > 0 && g.WorkKey != "" {
				return g.WorkKey
			}
		}
	}
	return db.WorkKeyFromMediaItem(item)
}

func validateBackendMode(client storage.Client, mode string) error {
	switch mode {
	case config.OrganizeModeCopy:
		if _, ok := client.(storage.FileCopyClient); !ok {
			return fmt.Errorf("%w: backend %s does not support copy", ErrUnsupported, client.BackendName())
		}
	case config.OrganizeModeHardlink, config.OrganizeModeSymlink:
		if _, ok := client.(storage.FileLinkClient); !ok {
			return fmt.Errorf("%w: backend %s does not support %s", ErrUnsupported, client.BackendName(), mode)
		}
	}
	return nil
}

func isSubtitleOwnedByOtherWork(subFileName string, item *db.MediaItem) bool {
	if item == nil {
		return false
	}
	p := jav.ParseName(subFileName)
	if !p.IsJAV || strings.TrimSpace(p.Number) == "" {
		return false
	}
	if item.Number != "" && strings.EqualFold(p.Number, item.Number) {
		return false
	}
	if item.OriginalNumber != "" && strings.EqualFold(p.Number, item.OriginalNumber) {
		return false
	}
	return item.Number != "" || item.OriginalNumber != ""
}

func isSidecarAssetName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "movie.nfo", "poster.jpg", "poster.jpeg", "poster.png",
		"thumb.jpg", "thumb.jpeg", "thumb.png",
		"fanart.jpg", "fanart.jpeg", "fanart.png":
		return true
	}
	return isTrailerName(lower)
}

func isOwnedItemSidecar(name string, item *db.MediaItem, ownStems map[string]bool) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	// Never transfer shared/generic sidecars in multi-work directories.
	switch lower {
	case "movie.nfo", "poster.jpg", "poster.jpeg", "poster.png",
		"thumb.jpg", "thumb.jpeg", "thumb.png",
		"fanart.jpg", "fanart.jpeg", "fanart.png":
		return false
	}
	ext := strings.ToLower(filepath.Ext(lower))
	stem := strings.TrimSuffix(lower, ext)
	if isTrailerName(lower) && stem == "trailer" {
		return false
	}
	// Only consider non-subtitle sidecar file types (NFO, artwork, item-prefixed trailer).
	isCandidateSidecar := ext == ".nfo" || isImageName(lower) || isTrailerName(lower)
	if !isCandidateSidecar {
		return false
	}
	if item != nil {
		if p := jav.ParseName(name); p.IsJAV {
			if (item.Number != "" && strings.EqualFold(p.Number, item.Number)) ||
				(item.OriginalNumber != "" && strings.EqualFold(p.Number, item.OriginalNumber)) {
				return true
			}
			return false
		}
		for _, num := range []string{item.Number, item.OriginalNumber} {
			ln := strings.ToLower(strings.TrimSpace(num))
			if ln != "" && (stem == ln || strings.HasPrefix(stem, ln+"-") || strings.HasPrefix(stem, ln+"_") || strings.HasPrefix(stem, ln+".")) {
				return true
			}
		}
	}
	for own := range ownStems {
		if own != "" && (stem == own || strings.HasPrefix(stem, own+"-") || strings.HasPrefix(stem, own+"_") || strings.HasPrefix(stem, own+".")) {
			return true
		}
	}
	return false
}
