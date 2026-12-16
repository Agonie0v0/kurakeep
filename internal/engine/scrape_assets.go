package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/artwork"
	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/nfo"
	"github.com/Agonie0v0/kurakeep/internal/replacement"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

type scrapeJobState struct {
	HistoryID        int64               `json:"history_id,omitempty"`
	TargetDir        string              `json:"target_dir,omitempty"`
	RelDir           string              `json:"rel_dir,omitempty"`
	TargetDirID      string              `json:"target_dir_id,omitempty"`
	PrimaryFileID    string              `json:"primary_file_id,omitempty"`
	PrimaryVideoName string              `json:"primary_video_name,omitempty"`
	OriginalName     string              `json:"original_name,omitempty"`
	CategoryID       string              `json:"category_id,omitempty"`
	Number           string              `json:"number,omitempty"`
	Suffix           string              `json:"suffix,omitempty"`
	Parsed           jav.ParseResult     `json:"parsed,omitempty"`
	Quality          cleaner.QualityInfo `json:"quality,omitempty"`
	HasLocalSub      bool                `json:"has_local_sub,omitempty"`
	Movie            *metadata.Movie     `json:"movie,omitempty"`
	CompletedSteps   map[string]bool     `json:"completed_steps,omitempty"`
	HasPoster        bool                `json:"has_poster,omitempty"`
	HasThumb         bool                `json:"has_thumb,omitempty"`
	HasFanart        bool                `json:"has_fanart,omitempty"`
	ExtraFanarts     []string            `json:"extra_fanarts,omitempty"`
	TrailerFile      string              `json:"trailer_file,omitempty"`
}

// ErrPlanStale is returned when a preview organize snapshot no longer matches current config or live files.
var ErrPlanStale = errors.New("预览快照已过期，请重新扫描预览")

type organizePlanSnapshot struct {
	Backend        string            `json:"backend"`
	SourceID       string            `json:"source_id"`
	SourceDir      string            `json:"source_dir,omitempty"`
	SourceParentID string            `json:"source_parent_id,omitempty"`
	SourceName     string            `json:"source_name,omitempty"`
	IsDir          bool              `json:"is_dir"`
	CategoryID     string            `json:"category_id"`
	MediaType      string            `json:"media_type"`
	OrganizeMode   string            `json:"organize_mode"`
	LibDir         string            `json:"lib_dir,omitempty"`
	RelDir         string            `json:"rel_dir,omitempty"`
	TargetDir      string            `json:"target_dir,omitempty"`
	Number         string            `json:"number,omitempty"`
	Suffix         string            `json:"suffix,omitempty"`
	CleanTitle     string            `json:"clean_title,omitempty"`
	Movie          *metadata.Movie   `json:"movie,omitempty"`
	Files          []storage.Entry   `json:"files,omitempty"`
	Moves          []fileMovePlan    `json:"moves,omitempty"`
	Junk           []storage.Entry   `json:"junk,omitempty"`
	ProtectedFiles []storage.Entry   `json:"protected_files,omitempty"`
	RulesHash      string            `json:"rules_hash,omitempty"`
	DryRun         bool              `json:"dry_run,omitempty"`

	// v2 fields.
	Version           int               `json:"version,omitempty"`
	StorageInstanceID string            `json:"storage_instance_id,omitempty"`
	FileHashes        map[string]string `json:"file_hashes,omitempty"` // normalized file ID -> "sha256:<hex>"
	// Explicit request overrides (OpenAPI scoped runs / manual choices) take precedence over category defaults.
	ExplicitMode       string `json:"explicit_mode,omitempty"`
	ExplicitTargetDir  string `json:"explicit_target_dir,omitempty"`
	ExplicitCategoryID string `json:"explicit_category_id,omitempty"`
	// TaskKind is "organize" (default) or "replacement" (pending quality replacement awaiting approval).
	TaskKind               string            `json:"task_kind,omitempty"`
	ReplacementPlan        *replacement.Plan `json:"replacement_plan,omitempty"`
	ReplacementMediaItemID int64             `json:"replacement_media_item_id,omitempty"`
}

const (
	planSnapshotVersion        = 2
	snapshotTaskOrganize       = "organize"
	snapshotTaskReplacement    = "replacement"
	planStatusPlanned          = "planned"
	planStatusSuperseded       = "superseded"
	planStatusDismissed        = "dismissed"
	planStatusApplied          = "applied"
	planStatusStale            = "stale"
)

// ErrReviewDismissed is returned when approving a review item or plan that has been dismissed.
var ErrReviewDismissed = errors.New("该项目已被忽略，请先恢复并重新扫描预览")

// ErrNoValidSnapshot is returned when PreviewBeforeLive requires a planned snapshot but none is valid.
var ErrNoValidSnapshot = errors.New("未找到有效的整理预览快照（已开启执行前预览），请重新扫描预览")

type planSnapshotInput struct {
	Cfg        config.AppConfig
	Backend    string
	SourceDir  string
	Entry      storage.Entry
	Files      []storage.Entry
	Plan       *resourcePlan
	LibDir     string
	SourcePath string

	// Client (optional) enables StorageInstanceID and full-content hashes of Files.
	Client             storage.Client
	ExplicitMode       string
	ExplicitTargetDir  string
	ExplicitCategoryID string
	TaskKind           string
	ReplacementPlan    *replacement.Plan
	ReplacementItemID  int64
	// Supersede marks all other planned snapshots of the same source key as superseded.
	Supersede bool
	// PreservePendingReplacement keeps an existing planned replacement snapshot (passive rescans only).
	PreservePendingReplacement bool
}

// scopeExplicit copies explicit scoped-run overrides into a snapshot input.
func (in *planSnapshotInput) applyScope(scope *ScopedOrganizeRequest) {
	if in == nil || scope == nil {
		return
	}
	in.ExplicitMode = strings.ToLower(strings.TrimSpace(scope.Mode))
	in.ExplicitTargetDir = strings.TrimSpace(scope.TargetDir)
	in.ExplicitCategoryID = strings.ToLower(strings.TrimSpace(scope.CategoryID))
}

func computePlanRulesHash(cfg config.AppConfig, categoryID, explicitMode, explicitTargetDir string) string {
	catID := strings.ToLower(strings.TrimSpace(categoryID))
	var cat config.CategoryConfig
	if catID != "" {
		var ok bool
		cat, ok = cfg.CategoryByID(catID)
		if !ok {
			cat = synthesizeFallbackCategory(catID, cfg)
		}
	}
	if m := strings.ToLower(strings.TrimSpace(explicitMode)); m != "" {
		cat.OrganizeMode = m
	}
	if td := strings.TrimSpace(explicitTargetDir); td != "" {
		cat.LibraryDir = td
	}
	payload := struct {
		Backend             string                `json:"backend"`
		Category            config.CategoryConfig `json:"category"`
		MinVideoMB          int                   `json:"min_video_mb"`
		ProtectUnknownFiles bool                  `json:"protect_unknown_files"`
		Jav                 config.JavConfig      `json:"jav"`
		Words               config.WordsConfig    `json:"words"`
	}{
		Backend:             strings.ToLower(strings.TrimSpace(cfg.Backend)),
		Category:            cat,
		MinVideoMB:          cfg.Engine.MinVideoMB,
		ProtectUnknownFiles: cfg.Engine.ProtectUnknownFiles,
		Jav:                 cfg.Jav,
		Words:               cfg.Words,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (e *Engine) effectiveArtworkDownloader() *artwork.Downloader {
	if e != nil && e.artworkDownloader != nil {
		return e.artworkDownloader
	}
	return artwork.NewDownloader()
}

func (e *Engine) saveOrganizePlanSnapshot(
	ctx context.Context,
	runID int64,
	sourceKey string,
	status string,
	in planSnapshotInput,
	dryRun bool,
) int64 {
	if e == nil || e.db == nil || in.Plan == nil {
		return 0
	}
	plan := in.Plan
	mode := strings.ToLower(strings.TrimSpace(plan.OrganizeMode))
	if mode == "" {
		mode = config.OrganizeModeMove
	}
	libDir := strings.TrimSpace(in.LibDir)
	if libDir == "" && strings.TrimSpace(plan.MediaType) != "" {
		cat, ok := in.Cfg.CategoryByID(plan.MediaType)
		if !ok {
			cat = synthesizeFallbackCategory(plan.MediaType, in.Cfg)
		}
		libDir = categoryLibraryDirFallback(in.Cfg, cat)
	}
	files := slices.Clone(in.Files)
	if len(files) == 0 && !in.Entry.IsDir && in.Entry.ID != "" {
		files = []storage.Entry{in.Entry}
	}
	var movieCopy *metadata.Movie
	if plan.Movie != nil {
		m := *plan.Movie
		movieCopy = &m
	}
	snap := organizePlanSnapshot{
		Backend:        strings.ToLower(strings.TrimSpace(in.Backend)),
		SourceID:       in.Entry.ID,
		SourceDir:      strings.TrimSpace(in.SourceDir),
		SourceParentID: strings.TrimSpace(plan.SourceParentID),
		SourceName:     in.Entry.Name,
		IsDir:          in.Entry.IsDir,
		CategoryID:     strings.ToLower(strings.TrimSpace(plan.MediaType)),
		MediaType:      strings.ToLower(strings.TrimSpace(plan.MediaType)),
		OrganizeMode:   mode,
		LibDir:         libDir,
		RelDir:         plan.RelDir,
		TargetDir:      plan.TargetDir,
		Number:         plan.Number,
		Suffix:         plan.Suffix,
		CleanTitle:     plan.CleanTitle,
		Movie:          movieCopy,
		Files:          files,
		Moves:          slices.Clone(plan.Moves),
		Junk:           slices.Clone(plan.Junk),
		ProtectedFiles: slices.Clone(plan.ProtectedFiles),
		RulesHash:      computePlanRulesHash(in.Cfg, plan.MediaType, in.ExplicitMode, in.ExplicitTargetDir),
		DryRun:         dryRun,

		Version:                planSnapshotVersion,
		ExplicitMode:           strings.ToLower(strings.TrimSpace(in.ExplicitMode)),
		ExplicitTargetDir:      strings.TrimSpace(in.ExplicitTargetDir),
		ExplicitCategoryID:     strings.ToLower(strings.TrimSpace(in.ExplicitCategoryID)),
		TaskKind:               firstNonEmpty(strings.TrimSpace(in.TaskKind), snapshotTaskOrganize),
		ReplacementPlan:        in.ReplacementPlan,
		ReplacementMediaItemID: in.ReplacementItemID,
	}
	if in.Client != nil {
		snap.StorageInstanceID = storageInstanceID(in.Cfg, in.Client)
		if !dryRun {
			for _, f := range files {
				if f.IsDir || strings.TrimSpace(f.ID) == "" {
					continue
				}
				if h := contentHashIfCheap(ctx, in.Client, f.ID); h != "" {
					if snap.FileHashes == nil {
						snap.FileHashes = make(map[string]string, len(files))
					}
					snap.FileHashes[normalizeSourceID(snap.Backend, f.ID)] = h
				}
			}
		}
	}
	if in.Supersede && strings.TrimSpace(sourceKey) != "" {
		e.markOrganizePlansForSource(ctx, sourceKey, planStatusSuperseded, runID)
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		raw = []byte("{}")
	}
	rec := &db.OrganizePlanRecord{
		RunID:        runID,
		SourceKey:    sourceKey,
		CategoryID:   plan.MediaType,
		OrganizeMode: mode,
		Status:       status,
		SourcePath:   in.SourcePath,
		TargetDir:    plan.TargetDir,
		PlanJSON:     string(raw),
	}
	if err := e.db.SaveOrganizePlan(ctx, rec); err != nil {
		return 0
	}
	return rec.ID
}

func (e *Engine) updateOrganizePlanSnapshotStatus(ctx context.Context, id int64, status string) {
	if e == nil || e.db == nil || id <= 0 {
		return
	}
	_ = e.db.UpdateOrganizePlanStatus(ctx, id, status)
}

// markOrganizePlansForSource moves every "planned" snapshot of sourceKey to status, except the one
// keyed by (keepRunID, sourceKey) which the caller is about to overwrite (keepRunID < 0 keeps none).
func (e *Engine) markOrganizePlansForSource(ctx context.Context, sourceKey, status string, keepRunID int64) {
	if e == nil || e.db == nil || strings.TrimSpace(sourceKey) == "" {
		return
	}
	plans, err := e.db.ListOrganizePlans(ctx, 0, sourceKey, 500)
	if err != nil {
		return
	}
	for _, p := range plans {
		if !strings.EqualFold(strings.TrimSpace(p.Status), planStatusPlanned) {
			continue
		}
		if keepRunID >= 0 && p.RunID == keepRunID {
			continue
		}
		_ = e.db.UpdateOrganizePlanStatus(ctx, p.ID, status)
	}
}

// reopenDismissedPlansForSource transitions dismissed snapshots of sourceKey to stale so a restored review
// item can be rescanned/rescraped without returning ErrReviewDismissed.
func (e *Engine) reopenDismissedPlansForSource(ctx context.Context, sourceKey string) {
	if e == nil || e.db == nil || strings.TrimSpace(sourceKey) == "" {
		return
	}
	plans, err := e.db.ListOrganizePlans(ctx, 0, sourceKey, 500)
	if err != nil {
		return
	}
	for _, p := range plans {
		if strings.EqualFold(strings.TrimSpace(p.Status), planStatusDismissed) {
			_ = e.db.UpdateOrganizePlanStatus(ctx, p.ID, planStatusStale)
		}
	}
}

// latestOrganizePlanForSource returns the most recently updated snapshot of sourceKey (nil when none).
func (e *Engine) latestOrganizePlanForSource(ctx context.Context, sourceKey string) (*db.OrganizePlanRecord, error) {
	if e == nil || e.db == nil || strings.TrimSpace(sourceKey) == "" {
		return nil, nil
	}
	plans, err := e.db.ListOrganizePlans(ctx, 0, sourceKey, 500)
	if err != nil || len(plans) == 0 {
		return nil, err
	}
	best := 0
	for i := 1; i < len(plans); i++ {
		if plans[i].UpdatedAt > plans[best].UpdatedAt || (plans[i].UpdatedAt == plans[best].UpdatedAt && plans[i].ID > plans[best].ID) {
			best = i
		}
	}
	p := plans[best]
	return &p, nil
}

// persistReviewSnapshot supersedes previous planned snapshots of sourceKey and, when the plan is executable,
// stores a fresh versioned "planned" snapshot (runID 0 for workbench/rescrape/prepare contexts).
func (e *Engine) persistReviewSnapshot(ctx context.Context, runID int64, sourceKey string, in planSnapshotInput) int64 {
	if e == nil || e.db == nil || strings.TrimSpace(sourceKey) == "" {
		return 0
	}
	plan := in.Plan
	if in.PreservePendingReplacement {
		if latest, _ := e.latestOrganizePlanForSource(ctx, sourceKey); latest != nil && strings.EqualFold(latest.Status, planStatusPlanned) && strings.Contains(latest.PlanJSON, `"task_kind":"`+snapshotTaskReplacement+`"`) {
			return latest.ID
		}
	}
	if plan == nil || plan.NoVideo || plan.NeedsReview || strings.TrimSpace(plan.MediaType) == "" || len(plan.Moves) == 0 {
		e.markOrganizePlansForSource(ctx, sourceKey, planStatusSuperseded, -1)
		return 0
	}
	in.Supersede = true
	return e.saveOrganizePlanSnapshot(ctx, runID, sourceKey, planStatusPlanned, in, false)
}

func collectArtworkBadges(parsed jav.ParseResult, q cleaner.QualityInfo, hasSub bool, movie *metadata.Movie, rawName string, allowed []string) []string {
	var detected []string
	add := func(b string) {
		if !slices.Contains(detected, b) {
			detected = append(detected, b)
		}
	}

	res := strings.ToUpper(strings.TrimSpace(firstNonEmpty(parsed.ResolutionTag, q.Tier)))
	switch {
	case strings.Contains(res, "8K"):
		add("8K")
	case strings.Contains(res, "4K"):
		add("4K")
	}
	if parsed.IsHDR {
		add("HDR")
	}
	if parsed.IsVR {
		add("VR")
	}
	if parsed.HasChineseSub || hasSub {
		add("SUB")
	}
	if parsed.IsUncensored {
		add("UC")
	}
	upper := strings.ToUpper(rawName)
	if strings.Contains(upper, "LEAK") || strings.Contains(rawName, "流出") {
		add("LEAK")
	}
	if movie != nil {
		for _, tag := range append(append([]string(nil), movie.Tags...), movie.Genres...) {
			ut := strings.ToUpper(tag)
			if strings.Contains(ut, "VR") {
				add("VR")
			}
			if strings.Contains(ut, "LEAK") || strings.Contains(tag, "流出") {
				add("LEAK")
			}
		}
	}

	if len(allowed) == 0 {
		return detected
	}
	allowedSet := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		allowedSet[strings.ToUpper(strings.TrimSpace(a))] = true
	}
	out := make([]string, 0, len(detected))
	for _, b := range detected {
		if allowedSet[b] {
			out = append(out, b)
		}
	}
	return out
}

func movieToNFODoc(
	movie *metadata.Movie,
	number string,
	dateAdded string,
	hasPoster, hasThumb, hasFanart bool,
	extraFanarts []string,
	trailerFile string,
) *nfo.Document {
	doc := &nfo.Document{
		Num:       strings.TrimSpace(number),
		DateAdded: dateAdded,
	}
	if movie != nil {
		doc.Title = firstNonEmpty(movie.Title, movie.TranslatedTitle, movie.OriginalTitle, number)
		doc.OriginalTitle = firstNonEmpty(movie.OriginalTitle, movie.Title)
		doc.Plot = firstNonEmpty(movie.Summary, movie.TranslatedSummary, movie.OriginalSummary)
		doc.Outline = doc.Plot
		doc.Premiered = strings.TrimSpace(movie.ReleaseDate)
		doc.ReleaseDate = strings.TrimSpace(movie.ReleaseDate)
		if len(doc.Premiered) >= 4 {
			doc.Year = doc.Premiered[:4]
		}
		doc.Runtime = movie.Runtime
		doc.Rating = movie.Score
		if strings.TrimSpace(movie.Number) != "" {
			doc.Num = strings.TrimSpace(movie.Number)
		}
		doc.ID = firstNonEmpty(movie.ID, doc.Num)
		doc.Studio = strings.TrimSpace(movie.Maker)
		doc.Maker = strings.TrimSpace(movie.Maker)
		doc.Label = strings.TrimSpace(movie.Label)
		doc.Set = strings.TrimSpace(movie.Series)
		doc.Director = strings.TrimSpace(movie.Director)
		doc.Genres = slices.Clone(movie.Genres)
		doc.Tags = slices.Clone(movie.Tags)
		for i, name := range movie.Actors {
			if t := strings.TrimSpace(name); t != "" {
				doc.Actors = append(doc.Actors, nfo.Actor{Name: t, Order: i})
			}
		}
		for prov, pid := range movie.SourceIDs {
			if strings.TrimSpace(prov) != "" && strings.TrimSpace(pid) != "" {
				doc.UniqueIDs = append(doc.UniqueIDs, nfo.UniqueID{
					Type:    strings.ToLower(strings.TrimSpace(prov)),
					Value:   strings.TrimSpace(pid),
					Default: strings.EqualFold(prov, movie.Provider),
				})
			}
		}
		if len(doc.UniqueIDs) == 0 && doc.ID != "" && movie.Provider != "" {
			doc.UniqueIDs = append(doc.UniqueIDs, nfo.UniqueID{
				Type:    strings.ToLower(strings.TrimSpace(movie.Provider)),
				Value:   doc.ID,
				Default: true,
			})
		}
	}
	if doc.Title == "" {
		doc.Title = firstNonEmpty(doc.Num, "Unknown")
	}
	if hasPoster {
		doc.Poster = "poster.jpg"
	}
	if hasThumb {
		doc.Thumb = "thumb.jpg"
	} else if hasPoster {
		doc.Thumb = "poster.jpg"
	}
	if hasFanart {
		doc.Fanart = []string{"fanart.jpg"}
	}
	if len(extraFanarts) > 0 {
		doc.ExtraFanart = slices.Clone(extraFanarts)
	}
	if trailerFile != "" {
		doc.Trailer = trailerFile
	}
	return doc
}

func effectiveArtifactRoots(cfg config.AppConfig) (localStrmRoot, metadataRoot, mode, overwrite string) {
	mode = strings.ToLower(strings.TrimSpace(cfg.Artwork.Mode))
	if mode == "" {
		mode = strings.ToLower(strings.TrimSpace(cfg.Cover.Mode))
	}
	if mode == "" {
		mode = config.ArtworkModeLocalStrm
	}
	localStrmRoot = strings.TrimSpace(cfg.Cover.LocalStrmRoot)
	metadataRoot = strings.TrimSpace(cfg.Artwork.MetadataRoot)
	if localStrmRoot == "" && mode != config.ArtworkModeMetadataDir {
		localStrmRoot = metadataRoot
	}
	overwrite = strings.TrimSpace(cfg.Artwork.OverwritePolicy)
	if overwrite == "" {
		overwrite = config.OverwriteFillMissing
	}
	return localStrmRoot, metadataRoot, mode, overwrite
}

func readExistingMovieNFOBytes(
	ctx context.Context,
	localStrmRoot, metadataRoot, mode, relDir, targetDirID string,
	client storage.Client,
	dlOpts storage.DownloadOptions,
) []byte {
	var localRoot string
	switch mode {
	case config.ArtworkModeMetadataDir:
		localRoot = metadataRoot
	case config.ArtworkModeLocalStrm, config.ArtworkModeBoth:
		localRoot = localStrmRoot
	}
	if localRoot != "" && relDir != "" {
		if dir, err := cover.ResolveLocalStrmDir(localRoot, relDir); err == nil {
			if b, rErr := os.ReadFile(filepath.Join(dir, "movie.nfo")); rErr == nil && len(b) > 0 {
				return b
			}
		}
	}
	if (mode == config.ArtworkModeCloud || mode == config.ArtworkModeBoth) && client != nil && targetDirID != "" {
		if acc, ok := client.(storage.FileAccessClient); ok && acc != nil {
			if entries, err := client.ListDir(ctx, targetDirID); err == nil {
				for _, ent := range entries {
					if !ent.IsDir && strings.EqualFold(ent.Name, "movie.nfo") {
						if b, bErr := acc.DownloadBytes(ctx, ent.ID, 2<<20, dlOpts); bErr == nil && len(b) > 0 {
							return b
						}
						break
					}
				}
			}
		}
	}
	return nil
}

func isDeliveryWarningFailure(warnings []string) bool {
	for _, w := range warnings {
		if strings.Contains(w, "失败") || strings.Contains(w, "中止") || strings.Contains(w, "不支持") {
			return true
		}
	}
	return false
}

func downloadPosterAndFanartImages(
	ctx context.Context,
	dl *artwork.Downloader,
	movie *metadata.Movie,
	preferHD bool,
) (posterImg, fanartImg image.Image, err error) {
	if movie == nil || dl == nil {
		return nil, nil, nil
	}
	type urlSpec struct {
		url  string
		kind string
		isHD bool
	}
	var posterSpecs []urlSpec
	addPoster := func(u, kind string, isHD bool) {
		u = strings.TrimSpace(u)
		if u == "" {
			return
		}
		for _, s := range posterSpecs {
			if s.url == u {
				return
			}
		}
		posterSpecs = append(posterSpecs, urlSpec{url: u, kind: kind, isHD: isHD})
	}
	addPoster(movie.HDPosterURL, "poster", true)
	addPoster(movie.PosterURL, "poster", false)
	addPoster(movie.BigCoverURL, "cover", true)
	addPoster(movie.CoverURL, "cover", false)
	addPoster(movie.BigThumbURL, "thumb", true)
	addPoster(movie.ThumbURL, "thumb", false)

	downloaded := make(map[string]image.Image, len(posterSpecs))
	var cands []artwork.Candidate
	var firstErr error
	for _, sp := range posterSpecs {
		img, _, dErr := dl.DownloadImage(ctx, sp.url)
		if dErr != nil {
			if firstErr == nil {
				firstErr = dErr
			}
			continue
		}
		downloaded[sp.url] = img
		b := img.Bounds()
		isHD := sp.isHD && artwork.ValidateHDPoster(img, 1000, 600) == nil
		cands = append(cands, artwork.Candidate{
			URL:    sp.url,
			Width:  b.Dx(),
			Height: b.Dy(),
			Kind:   sp.kind,
			IsHD:   isHD,
		})
		if !preferHD || isHD {
			break
		}
		if len(cands) >= 2 {
			break
		}
	}
	if len(cands) > 0 {
		if idx, sErr := artwork.SelectHDPoster(cands); sErr == nil && idx >= 0 {
			posterImg = downloaded[cands[idx].URL]
		} else {
			posterImg = downloaded[cands[0].URL]
		}
	}

	fanartURLs := metadata.UniqueStrings([]string{
		strings.TrimSpace(movie.BigCoverURL),
		strings.TrimSpace(movie.CoverURL),
		strings.TrimSpace(movie.BigThumbURL),
		strings.TrimSpace(movie.ThumbURL),
		strings.TrimSpace(movie.PosterURL),
	})
	for _, u := range fanartURLs {
		if img, ok := downloaded[u]; ok {
			fanartImg = img
			break
		}
		img, _, dErr := dl.DownloadImage(ctx, u)
		if dErr != nil {
			if firstErr == nil {
				firstErr = dErr
			}
			continue
		}
		fanartImg = img
		break
	}
	if posterImg == nil && fanartImg == nil && len(posterSpecs) > 0 && firstErr != nil {
		return nil, nil, firstErr
	}
	return posterImg, fanartImg, nil
}

func scrapeCategoryArtworkFlags(cfg config.AppConfig, cat config.CategoryConfig) (artEnabled, nfoEnabled, watermarkEnabled, extraEnabled, trailerEnabled, onlineSubEnabled bool) {
	artEnabled = cfg.Artwork.Enabled
	if cat.CoverEnabled != nil {
		artEnabled = *cat.CoverEnabled
	}
	nfoEnabled = cfg.Artwork.GenerateNFO
	if cat.NfoEnabled != nil {
		nfoEnabled = *cat.NfoEnabled
	}
	watermarkEnabled = cfg.Artwork.WatermarkEnabled
	if cat.WatermarkOverride != nil {
		watermarkEnabled = *cat.WatermarkOverride
	}
	extraEnabled = cfg.Artwork.DownloadExtrafanart
	if cat.ExtraFanartEnabled != nil {
		extraEnabled = *cat.ExtraFanartEnabled
	}
	trailerEnabled = cfg.Artwork.DownloadTrailer
	if cat.TrailerEnabled != nil {
		trailerEnabled = *cat.TrailerEnabled
	}
	onlineSubEnabled = cfg.Subtitle.Enabled && cfg.Subtitle.OnlineEnabled && cfg.Subtitle.AutoBackfill
	if cat.SubtitleEnabled != nil {
		onlineSubEnabled = *cat.SubtitleEnabled && cfg.Subtitle.Enabled && cfg.Subtitle.OnlineEnabled
	}
	return
}

func (e *Engine) executeScrapeAssetDelivery(
	ctx context.Context,
	cfg config.AppConfig,
	cat config.CategoryConfig,
	runID int64,
	hist *db.HistoryItem,
	st *scrapeJobState,
	job *db.ScrapeJob,
	client storage.Client,
	pacer *storage.Pacer,
) (fatalErr error) {
	if e == nil || e.coverSvc == nil || hist == nil || st == nil {
		return nil
	}
	if st.CompletedSteps == nil {
		st.CompletedSteps = make(map[string]bool)
	}
	artEnabled, nfoEnabled, watermarkEnabled, extraEnabled, trailerEnabled, onlineSubEnabled := scrapeCategoryArtworkFlags(cfg, cat)
	localStrmRoot, metadataRoot, mode, overwrite := effectiveArtifactRoots(cfg)
	dl := e.effectiveArtworkDownloader()

	var (
		failedStep string
		errMsgs    []string
		posterJPEG []byte
		fanartJPEG []byte
	)
	recordFailure := func(step string, err error) {
		if err == nil {
			return
		}
		if failedStep == "" {
			failedStep = step
		}
		errMsgs = append(errMsgs, fmt.Sprintf("%s: %v", step, err))
	}
	deliverFile := func(step, relPath string, data []byte) (delivered []string, ok bool, fatal error) {
		if len(data) == 0 {
			return nil, true, nil
		}
		d, warns, fErr := e.coverSvc.DeliverArtifact(ctx, localStrmRoot, metadataRoot, mode, st.RelDir, st.TargetDirID, relPath, data, overwrite, client, pacer)
		for _, w := range warns {
			e.logf("WARN", "artwork", runID, "%s: %s", st.RelDir, w)
		}
		for _, item := range d {
			if strings.HasPrefix(item, "cloud:") {
				hist.KeptFiles, _ = appendKeptFileIfMissing(hist.KeptFiles, strings.TrimPrefix(item, "cloud:"))
			}
		}
		if fErr != nil {
			recordFailure(step, fErr)
			return d, false, fErr
		}
		if isDeliveryWarningFailure(warns) {
			recordFailure(step, errors.New(strings.Join(warns, "; ")))
			return d, false, nil
		}
		return d, true, nil
	}

	// 1. Optional online subtitle download (before artwork watermark so SUB badge reflects downloaded subtitle).
	hasSub := st.HasLocalSub || st.Parsed.HasChineseSub
	if onlineSubEnabled && !st.HasLocalSub && !st.CompletedSteps["subtitle"] && (st.Number != "" || st.Movie != nil) {
		reg := e.buildSubtitleRegistry(cfg)
		qTitle := ""
		if st.Movie != nil {
			qTitle = firstNonEmpty(st.Movie.Title, st.Movie.OriginalTitle)
		}
		res, _ := reg.SearchAll(ctx, subtitle.Query{
			Number: st.Number,
			Title:  qTitle,
			Langs:  cfg.Subtitle.PreferredLangs,
			Part:   st.Parsed.Part,
		})
		if len(res) > 0 {
			rawSub, subName, fErr := reg.Fetch(ctx, res[0].Provider, res[0])
			if fErr != nil {
				recordFailure("subtitle", fErr)
			} else {
				utf8Sub, _, cErr := subtitle.ConvertToUTF8(rawSub)
				if cErr == nil && len(utf8Sub) > 0 {
					rawSub = utf8Sub
				}
				ext := filepathExtLower(subName)
				if ext == "" {
					ext = ".srt"
				}
				stem := strings.TrimSuffix(st.PrimaryVideoName, filepathExtLower(st.PrimaryVideoName))
				if stem == "" {
					stem = firstNonEmpty(st.Number, "movie")
				}
				langSuffix := ""
				if normLang, _ := subtitle.NormalizeLang(res[0].Lang); normLang != "" {
					langSuffix = "." + normLang
					if strings.HasPrefix(strings.ToLower(normLang), "zh") {
						hasSub = true
					}
				}
				targetSubName := stem + langSuffix + ext
				if _, ok, fErr := deliverFile("subtitle", targetSubName, rawSub); fErr != nil {
					fatalErr = fErr
				} else if ok {
					st.CompletedSteps["subtitle"] = true
				}
			}
		} else {
			st.CompletedSteps["subtitle"] = true
		}
	}

	// 2. Poster, Thumb, Fanart
	if fatalErr == nil && artEnabled && st.Movie != nil && !st.CompletedSteps["artwork"] &&
		(cfg.Artwork.DownloadPoster || cfg.Artwork.DownloadThumb || cfg.Artwork.DownloadFanart) {
		posterImg, fanartImg, dlErr := downloadPosterAndFanartImages(ctx, dl, st.Movie, cfg.Artwork.PreferHDPoster)
		if dlErr != nil {
			recordFailure("artwork", dlErr)
		} else if posterImg != nil || fanartImg != nil {
			badges := collectArtworkBadges(st.Parsed, st.Quality, hasSub, st.Movie, st.OriginalName, cfg.Artwork.WatermarkBadges)
			rendered, rErr := artwork.RenderArtwork(posterImg, fanartImg, artwork.Options{
				SmartFaceCrop:     cfg.Artwork.SmartFaceCrop,
				Watermark:         watermarkEnabled,
				WatermarkPosition: cfg.Artwork.WatermarkPosition,
				WatermarkStyle:    cfg.Artwork.WatermarkStyle,
				Badges:            badges,
				PreferHD:          cfg.Artwork.PreferHDPoster,
				MaxExtraFanart:    cfg.Artwork.MaxExtrafanart,
			})
			if rErr != nil {
				recordFailure("artwork", rErr)
			} else {
				posterJPEG = rendered.PosterJPEG
				fanartJPEG = rendered.FanartJPEG
				artAllOK := true
				if cfg.Artwork.DownloadPoster && len(rendered.PosterJPEG) > 0 && !st.CompletedSteps["poster"] {
					d, ok, fErr := deliverFile("artwork", "poster.jpg", rendered.PosterJPEG)
					if len(d) > 0 {
						st.HasPoster = true
					}
					if fErr != nil {
						fatalErr = fErr
						artAllOK = false
					} else if ok {
						st.CompletedSteps["poster"] = true
					} else {
						artAllOK = false
					}
				}
				if fatalErr == nil && cfg.Artwork.DownloadThumb && len(rendered.ThumbJPEG) > 0 && !st.CompletedSteps["thumb"] {
					d, ok, fErr := deliverFile("artwork", "thumb.jpg", rendered.ThumbJPEG)
					if len(d) > 0 {
						st.HasThumb = true
					}
					if fErr != nil {
						fatalErr = fErr
						artAllOK = false
					} else if ok {
						st.CompletedSteps["thumb"] = true
					} else {
						artAllOK = false
					}
				}
				if fatalErr == nil && cfg.Artwork.DownloadFanart && len(rendered.FanartJPEG) > 0 && !st.CompletedSteps["fanart"] {
					d, ok, fErr := deliverFile("artwork", "fanart.jpg", rendered.FanartJPEG)
					if len(d) > 0 {
						st.HasFanart = true
					}
					if fErr != nil {
						fatalErr = fErr
						artAllOK = false
					} else if ok {
						st.CompletedSteps["fanart"] = true
					} else {
						artAllOK = false
					}
				}
				if artAllOK {
					st.CompletedSteps["artwork"] = true
				}
			}
		}
	}

	// 3. ExtraFanart
	if fatalErr == nil && extraEnabled && st.Movie != nil && len(st.Movie.ExtraFanart) > 0 && !st.CompletedSteps["extrafanart"] {
		maxExtra := cfg.Artwork.MaxExtrafanart
		if maxExtra <= 0 {
			maxExtra = 6
		}
		extras, dlErrs := dl.DownloadExtraFanart(ctx, st.Movie.ExtraFanart, maxExtra, 400, 225)
		extraOK := len(extras) > 0 || len(dlErrs) == 0
		if len(extras) == 0 && len(dlErrs) > 0 {
			recordFailure("extrafanart", dlErrs[0])
		}
		for _, ex := range extras {
			rel := path.Join("extrafanart", ex.Name)
			d, ok, fErr := deliverFile("extrafanart", rel, ex.Data)
			if len(d) > 0 && !slices.Contains(st.ExtraFanarts, rel) {
				st.ExtraFanarts = append(st.ExtraFanarts, rel)
			}
			if fErr != nil {
				fatalErr = fErr
				extraOK = false
				break
			}
			if !ok {
				extraOK = false
			}
		}
		if extraOK {
			st.CompletedSteps["extrafanart"] = true
		}
	}

	// 4. Trailer
	if fatalErr == nil && trailerEnabled && st.Movie != nil && strings.TrimSpace(st.Movie.TrailerURL) != "" && !st.CompletedSteps["trailer"] {
		trData, trExt, tErr := dl.DownloadTrailer(ctx, st.Movie.TrailerURL, 0)
		if tErr != nil {
			recordFailure("trailer", tErr)
		} else {
			trName := "trailer" + trExt
			d, ok, fErr := deliverFile("trailer", trName, trData)
			if len(d) > 0 {
				st.TrailerFile = trName
			}
			if fErr != nil {
				fatalErr = fErr
			} else if ok {
				st.CompletedSteps["trailer"] = true
			}
		}
	}

	// 5. Full movie.nfo (preserving locked fields & unknown tags)
	if fatalErr == nil && nfoEnabled && (st.Movie != nil || st.Number != "") && !st.CompletedSteps["nfo"] {
		dateAdded := e.nowFn().Format("2006-01-02")
		doc := movieToNFODoc(st.Movie, st.Number, dateAdded, st.HasPoster, st.HasThumb, st.HasFanart, st.ExtraFanarts, st.TrailerFile)
		existingXML := readExistingMovieNFOBytes(ctx, localStrmRoot, metadataRoot, mode, st.RelDir, st.TargetDirID, client, downloadOptsFromConfig(cfg))
		var locked []string
		if st.Movie != nil {
			locked = st.Movie.LockedFields
		}
		nfoBytes, nErr := cover.MergeMovieNFO(existingXML, doc, locked)
		if nErr != nil {
			recordFailure("nfo", nErr)
		} else {
			_, ok, fErr := deliverFile("nfo", "movie.nfo", nfoBytes)
			if fErr != nil {
				fatalErr = fErr
			} else if ok {
				st.CompletedSteps["nfo"] = true
			}
		}
	}

	// 6. Save local poster cache for WebUI preview
	if len(posterJPEG) > 0 && hist.ID > 0 {
		if coverFile, cErr := e.coverSvc.SaveCache(hist.ID, posterJPEG, fanartJPEG); cErr == nil {
			hist.CoverFile = coverFile
			hist.CoverSource = "scraper"
			if e.db != nil {
				_ = e.db.UpdateHistoryCover(context.Background(), hist.ID, coverFile, "scraper")
			}
		}
	}
	if e.db != nil && hist.ID > 0 {
		_ = e.db.UpdateHistoryKeptFiles(context.Background(), hist.ID, hist.KeptFiles)
	}

	if job != nil && e.db != nil && job.ID > 0 {
		st.HistoryID = hist.ID
		stateRaw, _ := json.Marshal(st)
		if failedStep != "" || len(errMsgs) > 0 {
			_ = e.db.UpdateScrapeJobProgress(context.Background(), job.ID, "partial_assets", "assets", failedStep, strings.Join(errMsgs, "; "), "", string(stateRaw))
		} else {
			_ = e.db.UpdateScrapeJobProgress(context.Background(), job.ID, "done", "done", "", "", "", string(stateRaw))
		}
	}
	return fatalErr
}

// RetryScrapeJob retries only the failed/incomplete asset steps of a partial_assets or failed scrape job.
func (e *Engine) RetryScrapeJob(ctx context.Context, jobID int64) (*db.ScrapeJob, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	var out *db.ScrapeJob
	err := e.WithMaintenanceLock(func() error {
		job, err := e.db.GetScrapeJob(ctx, jobID)
		if err != nil {
			return err
		}
		if strings.EqualFold(job.Status, "done") {
			out = job
			return nil
		}
		var st scrapeJobState
		if err := json.Unmarshal([]byte(job.ResultJSON), &st); err != nil || st.HistoryID <= 0 {
			return errors.New("该任务缺少已入库状态，无法仅重试资产步骤")
		}
		hist, err := e.db.GetHistory(ctx, st.HistoryID)
		if err != nil {
			return err
		}
		cfg, err := e.db.LoadConfig(ctx)
		if err != nil {
			return err
		}
		if err := e.db.IncrementScrapeJobAttempt(ctx, job.ID); err != nil {
			return err
		}

		var client storage.Client
		if cfg.Configured() && e.storageFactory != nil {
			c, cErr := e.storageFactory(cfg)
			if cErr != nil {
				_ = e.db.UpdateScrapeJobProgress(ctx, job.ID, "partial_assets", "assets", job.FailedStep, cErr.Error(), "", "")
				return cErr
			}
			client = c
			defer closeIfCloser(client)
		}
		cat, ok := cfg.CategoryByID(st.CategoryID)
		if !ok {
			cat = synthesizeFallbackCategory(st.CategoryID, cfg)
		}
		pacer := e.newPacerWithBackoff(ctx, cfg, false, nil)
		if fatalErr := e.executeScrapeAssetDelivery(ctx, cfg, cat, 0, hist, &st, job, client, pacer); fatalErr != nil {
			return fatalErr
		}
		out, err = e.db.GetScrapeJob(ctx, job.ID)
		return err
	})
	return out, err
}

func (e *Engine) validateOrganizePlanSnapshot(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	planRec *db.OrganizePlanRecord,
	reserved map[string]struct{},
	dryRun bool,
) (*organizePlanSnapshot, error) {
	if planRec == nil {
		return nil, ErrPlanStale
	}
	switch strings.ToLower(strings.TrimSpace(planRec.Status)) {
	case "applied":
		return nil, errors.New("该整理计划已执行")
	case "stale", planStatusSuperseded:
		return nil, ErrPlanStale
	case planStatusDismissed:
		return nil, ErrReviewDismissed
	}
	var snap organizePlanSnapshot
	if err := json.Unmarshal([]byte(planRec.PlanJSON), &snap); err != nil {
		if !dryRun {
			e.updateOrganizePlanSnapshotStatus(ctx, planRec.ID, "stale")
		}
		return nil, ErrPlanStale
	}
	markStale := func() error {
		if !dryRun {
			e.updateOrganizePlanSnapshotStatus(ctx, planRec.ID, "stale")
		}
		return ErrPlanStale
	}

	backend := effectiveBackendName(cfg, client)
	if snap.Backend != "" && !strings.EqualFold(snap.Backend, backend) {
		return nil, markStale()
	}
	if snap.StorageInstanceID != "" && !strings.EqualFold(snap.StorageInstanceID, storageInstanceID(cfg, client)) {
		return nil, markStale()
	}

	catID := firstNonEmpty(snap.ExplicitCategoryID, snap.CategoryID, snap.MediaType, planRec.CategoryID)
	catCfg, catExists := cfg.CategoryByID(catID)
	if !catExists && catID != "" {
		catCfg = synthesizeFallbackCategory(catID, cfg)
	}
	effMode := strings.ToLower(strings.TrimSpace(firstNonEmpty(snap.ExplicitMode, catCfg.OrganizeMode)))
	if effMode == "" {
		effMode = config.OrganizeModeMove
	}
	snapMode := strings.ToLower(strings.TrimSpace(firstNonEmpty(snap.OrganizeMode, planRec.OrganizeMode)))
	if effMode != snapMode {
		return nil, markStale()
	}

	effLibDir := categoryLibraryDirFallback(cfg, catCfg)
	if strings.TrimSpace(snap.ExplicitTargetDir) != "" {
		effLibDir = snap.ExplicitTargetDir
	}
	if normalizeDisplaySlash(effLibDir) != normalizeDisplaySlash(snap.LibDir) {
		return nil, markStale()
	}
	if effMode != config.OrganizeModeInplace && snap.RelDir != "" && snap.TargetDir != "" {
		effTargetDir := joinDisplayPath(effLibDir, snap.RelDir)
		if normalizeDisplaySlash(effTargetDir) != normalizeDisplaySlash(snap.TargetDir) {
			return nil, markStale()
		}
	}
	if snap.RulesHash == "" || computePlanRulesHash(cfg, catID, snap.ExplicitMode, snap.ExplicitTargetDir) != snap.RulesHash {
		return nil, markStale()
	}

	if dryRun {
		return &snap, nil
	}

	liveOK, err := e.verifySnapshotLiveFiles(ctx, client, backend, &snap, reserved)
	if err != nil {
		if isStopRunError(err) || isCancelError(ctx, err) {
			return nil, err
		}
		return nil, markStale()
	}
	if !liveOK {
		return nil, markStale()
	}
	for _, f := range snap.Files {
		want := snap.FileHashes[normalizeSourceID(backend, f.ID)]
		if !storage.IsContentHash(want) {
			continue
		}
		got, hErr := storage.ComputeFileSHA256(ctx, client, f.ID)
		if hErr != nil || got != want {
			if hErr != nil && (isStopRunError(hErr) || isCancelError(ctx, hErr)) {
				return nil, hErr
			}
			return nil, markStale()
		}
	}
	return &snap, nil
}

func (e *Engine) verifySnapshotLiveFiles(
	ctx context.Context,
	client storage.Client,
	backend string,
	snap *organizePlanSnapshot,
	reserved map[string]struct{},
) (bool, error) {
	if client == nil || snap == nil || strings.TrimSpace(snap.SourceID) == "" {
		return false, nil
	}
	normSourceID := normalizeSourceID(backend, snap.SourceID)
	expected := make(map[string]storage.Entry, len(snap.Files))
	for _, f := range snap.Files {
		expected[normalizeSourceID(backend, f.ID)] = f
	}
	if len(expected) == 0 && !snap.IsDir {
		return false, nil
	}

	if snap.IsDir {
		if snap.SourceParentID != "" {
			siblings, err := client.ListDir(ctx, snap.SourceParentID)
			if err != nil {
				if isNotFoundError(err) {
					return false, nil
				}
				return false, err
			}
			dirFound := false
			for _, s := range siblings {
				if normalizeSourceID(backend, s.ID) == normSourceID && s.IsDir && (snap.SourceName == "" || s.Name == snap.SourceName) {
					dirFound = true
					break
				}
			}
			if !dirFound {
				return false, nil
			}
		}
		current, err := storage.CollectResourceExcluding(ctx, client, storage.Entry{
			ID:    snap.SourceID,
			Name:  snap.SourceName,
			IsDir: true,
		}, storage.DefaultMaxCollectDepth, reserved)
		if err != nil {
			if isNotFoundError(err) {
				return false, nil
			}
			return false, err
		}
		if len(current) != len(expected) {
			return false, nil
		}
		for _, cur := range current {
			exp, ok := expected[normalizeSourceID(backend, cur.ID)]
			if !ok || cur.Name != exp.Name || cur.IsDir != exp.IsDir || cur.Size != exp.Size || cur.Mtime != exp.Mtime {
				return false, nil
			}
		}
		return true, nil
	}

	parentID := strings.TrimSpace(snap.SourceParentID)
	if parentID == "" && isPathBasedBackend(backend) && strings.HasPrefix(normSourceID, "/") {
		parentID = path.Dir(normSourceID)
	}
	if parentID == "" && strings.TrimSpace(snap.SourceDir) != "" {
		parentID, _ = client.ResolveDir(ctx, snap.SourceDir)
	}
	if parentID == "" {
		return false, nil
	}
	// Do not pass reserved dirs to CollectResourceExcluding on parentID: parentID is often an inbox dir
	// (which is in reserved!). ListDir reads direct children without excluding the parent directory itself.
	current, err := client.ListDir(ctx, parentID)
	if err != nil {
		if isNotFoundError(err) {
			return false, nil
		}
		return false, err
	}
	liveByID := make(map[string]storage.Entry, len(current))
	for _, cur := range current {
		liveByID[normalizeSourceID(backend, cur.ID)] = cur
	}
	for id, exp := range expected {
		cur, ok := liveByID[id]
		if !ok || cur.Name != exp.Name || cur.IsDir != exp.IsDir || cur.Size != exp.Size || cur.Mtime != exp.Mtime {
			return false, nil
		}
	}
	return true, nil
}

func buildResourcePlanFromSnapshot(snap *organizePlanSnapshot) *resourcePlan {
	if snap == nil {
		return nil
	}
	catID := firstNonEmpty(snap.CategoryID, snap.MediaType)
	var movieCopy *metadata.Movie
	if snap.Movie != nil {
		m := *snap.Movie
		movieCopy = &m
	}
	hasSub := false
	for _, m := range snap.Moves {
		if jav.ParseSubtitle(m.TargetName).IsSub || jav.ParseSubtitle(m.Source.Name).IsSub {
			hasSub = true
			break
		}
	}
	parsed := jav.ParseName(snap.SourceName)
	if snap.Number != "" {
		parsed.IsJAV = true
		parsed.Number = snap.Number
	}
	if snap.Suffix != "" {
		parsed.Suffix = snap.Suffix
	}
	plan := &resourcePlan{
		MediaType:      catID,
		OrganizeMode:   snap.OrganizeMode,
		RelDir:         snap.RelDir,
		TargetDir:      snap.TargetDir,
		Moves:          slices.Clone(snap.Moves),
		Junk:           slices.Clone(snap.Junk),
		ProtectedFiles: slices.Clone(snap.ProtectedFiles),
		BundledImages:  cover.FilterBundledCandidates(snap.Files),
		Parsed:         parsed,
		Number:         snap.Number,
		Suffix:         snap.Suffix,
		CleanTitle:     snap.CleanTitle,
		Movie:          movieCopy,
		SourceParentID: snap.SourceParentID,
		HasLocalSub:    hasSub,
	}
	if len(plan.Moves) > 0 {
		plan.FileSize = plan.Moves[0].Source.Size
		plan.Quality = cleaner.ParseQualityFromNames(plan.Moves[0].Source.Name, snap.SourceName)
	}
	return plan
}

// ApproveOrganizePlan executes a previously persisted OrganizePlanRecord (e.g., when PreviewBeforeLive held a plan).
func (e *Engine) ApproveOrganizePlan(ctx context.Context, planID int64) (*db.HistoryItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.db == nil {
		return nil, errors.New("database is nil")
	}
	if !e.runMu.TryLock() {
		return nil, ErrAlreadyRunning
	}
	defer e.runMu.Unlock()

	planRec, err := e.db.GetOrganizePlan(ctx, planID)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(planRec.Status)) {
	case "applied":
		return nil, errors.New("该整理计划已执行")
	case "stale", planStatusSuperseded:
		return nil, ErrPlanStale
	case planStatusDismissed:
		return nil, ErrReviewDismissed
	}
	if review, rErr := e.db.GetReviewItemBySourceKey(ctx, planRec.SourceKey); rErr == nil && review != nil {
		switch strings.ToLower(strings.TrimSpace(review.Status)) {
		case "dismissed":
			return nil, ErrReviewDismissed
		case "approved":
			return nil, ErrReviewAlreadyApproved
		}
	}

	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	if !cfg.Configured() {
		return nil, ErrNotConfigured
	}
	client, err := e.storageFactory(cfg)
	if err != nil {
		return nil, err
	}
	defer closeIfCloser(client)

	reserved := e.resolveReservedDirs(ctx, client, cfg)
	snap, err := e.validateOrganizePlanSnapshot(ctx, cfg, client, planRec, reserved, false)
	if err != nil {
		return nil, err
	}

	runCtx, rec, finish, err := e.beginInteractiveSession(ctx, cfg, false, "review_approve", 1)
	if err != nil {
		return nil, err
	}
	pacer := e.newPacerWithBackoff(runCtx, cfg, false, func(ops, maxOps int, what string, sleeping bool) {
		e.updateOps(ops, maxOps)
	})
	var runID int64
	if rec != nil {
		runID = rec.ID
	}

	hist, execErr := e.executeValidatedSnapshot(runCtx, cfg, client, pacer, planRec, snap, runID, false, reserved, "工作台手动批准入库")
	if execErr != nil {
		if isCancelError(runCtx, execErr) {
			finish(pacer, "cancelled", "用户手动中止")
		} else {
			if isStopRunError(execErr) {
				e.recordRiskBackoffOutcome(context.Background(), cfg, true)
			}
			finish(pacer, "failed", execErr.Error())
		}
		e.updateOrganizePlanSnapshotStatus(ctx, planID, "failed")
		return nil, execErr
	}

	if rec != nil && hist != nil {
		junkDeleted := 0
		if snap.IsDir && isDestructiveOrganizeMode(snap.OrganizeMode) {
			junkDeleted = len(snap.Junk)
		}
		recordIngestedRunStats(rec, hist.MediaType, junkDeleted)
	}
	e.updateRunProgress("organizing", 1, 1)
	e.recordRiskBackoffOutcome(context.Background(), cfg, false)
	finish(pacer, "completed", "")

	e.updateOrganizePlanSnapshotStatus(ctx, planID, "applied")
	if review, rErr := e.db.GetReviewItemBySourceKey(ctx, planRec.SourceKey); rErr == nil && review != nil {
		_ = e.db.UpdateReviewItemStatus(ctx, review.ID, "approved")
	}
	return hist, nil
}

func (e *Engine) executeValidatedSnapshot(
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
	plan := buildResourcePlanFromSnapshot(snap)
	if plan == nil {
		return nil, ErrPlanStale
	}
	if strings.EqualFold(snap.TaskKind, snapshotTaskReplacement) {
		return e.executeReplacementSnapshot(ctx, cfg, client, pacer, planRec, snap, runID, dryRun, reserved, customMsg)
	}
	if len(plan.Moves) == 0 {
		return nil, errors.New("未找到可执行的文件移动计划")
	}
	var libDirID string
	if plan.OrganizeMode != config.OrganizeModeInplace {
		libRef := strings.TrimSpace(firstNonEmpty(snap.ExplicitTargetDir, snap.LibDir))
		if libRef == "" {
			return nil, fmt.Errorf("目标库 (%s) 未配置", plan.MediaType)
		}
		var err error
		libDirID, err = client.ResolveDir(ctx, libRef)
		if err != nil {
			return nil, err
		}
	}
	entry := storage.Entry{
		ID:    snap.SourceID,
		Name:  snap.SourceName,
		IsDir: snap.IsDir,
	}
	if !entry.IsDir && len(snap.Files) > 0 {
		entry = snap.Files[0]
	}
	sourcePath := planRec.SourcePath
	if sourcePath == "" {
		sourcePath = joinDisplayPath(snap.SourceDir, snap.SourceName)
	}
	return e.executeIngestWithCover(ctx, cfg, client, pacer, entry, libDirID, sourcePath, snap.SourceName, plan, runID, dryRun, customMsg, reserved)
}
