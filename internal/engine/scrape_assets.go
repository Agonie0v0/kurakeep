package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/artwork"
	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/library"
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
	SourcePath       string              `json:"source_path,omitempty"`
	SourceFileNames  []string            `json:"source_file_names,omitempty"`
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
	ReviewID       int64           `json:"review_id,omitempty"`
	Backend        string          `json:"backend"`
	SourceID       string          `json:"source_id"`
	SourceDir      string          `json:"source_dir,omitempty"`
	SourceParentID string          `json:"source_parent_id,omitempty"`
	SourceName     string          `json:"source_name,omitempty"`
	IsDir          bool            `json:"is_dir"`
	CategoryID     string          `json:"category_id"`
	MediaType      string          `json:"media_type"`
	OrganizeMode   string          `json:"organize_mode"`
	LibDir         string          `json:"lib_dir,omitempty"`
	RelDir         string          `json:"rel_dir,omitempty"`
	TargetDir      string          `json:"target_dir,omitempty"`
	Number         string          `json:"number,omitempty"`
	Suffix         string          `json:"suffix,omitempty"`
	CleanTitle     string          `json:"clean_title,omitempty"`
	Movie          *metadata.Movie `json:"movie,omitempty"`
	Files          []storage.Entry `json:"files,omitempty"`
	Moves          []fileMovePlan  `json:"moves,omitempty"`
	Junk           []storage.Entry `json:"junk,omitempty"`
	ProtectedFiles []storage.Entry `json:"protected_files,omitempty"`
	RulesHash      string          `json:"rules_hash,omitempty"`
	DryRun         bool            `json:"dry_run,omitempty"`

	// v2 fields.
	Version           int               `json:"version,omitempty"`
	StorageInstanceID string            `json:"storage_instance_id,omitempty"`
	FileHashes        map[string]string `json:"file_hashes,omitempty"`   // normalized file ID -> "sha256:<hex>"
	FileParents       map[string]string `json:"file_parents,omitempty"`  // normalized file ID -> direct parent dir ID
	FileRelDirs       map[string]string `json:"file_rel_dirs,omitempty"` // normalized file ID -> relative subdir path under source dir
	// Explicit request overrides (OpenAPI scoped runs / manual choices) take precedence over category defaults.
	ExplicitMode           string                    `json:"explicit_mode,omitempty"`
	ExplicitTargetDir      string                    `json:"explicit_target_dir,omitempty"`
	ExplicitTargetDirMode  string                    `json:"explicit_target_dir_mode,omitempty"`
	ExplicitCategoryID     string                    `json:"explicit_category_id,omitempty"`
	TaskKind               string                    `json:"task_kind,omitempty"`
	ReplacementPolicy      *config.ReplacementConfig `json:"replacement_policy,omitempty"`
	ReplacementPlan        *replacement.Plan         `json:"replacement_plan,omitempty"`
	ReplacementMediaItemID int64                     `json:"replacement_media_item_id,omitempty"`
}

const (
	planSnapshotVersion              = 3
	snapshotTaskOrganize             = "organize"
	snapshotTaskReplacement          = "replacement"
	planStatusPlanned                = "planned"
	snapshotTaskAmbiguousReplacement = "replacement_pending_target"
	planStatusDraft                  = "draft"
	planStatusSuperseded             = "superseded"
	planStatusDismissed              = "dismissed"
	planStatusApplied                = "applied"
	planStatusStale                  = "stale"
)

// ErrReviewDismissed is returned when approving a review item or plan that has been dismissed.
var ErrReviewDismissed = errors.New("该项目已被忽略，请先恢复并重新扫描预览")

// ErrNoValidSnapshot means the review needs an executable preview before approval.
var ErrNoValidSnapshot = errors.New("当前条目尚未生成可执行的整理计划（草稿状态），请先应用分类/标题或重新刮削生成预览后再执行")

type planSnapshotInput struct {
	Review     *db.ReviewItem
	Cfg        config.AppConfig
	Backend    string
	SourceDir  string
	Entry      storage.Entry
	Files      []storage.Entry
	Plan       *resourcePlan
	LibDir     string
	SourcePath string

	// Client (optional) enables StorageInstanceID and full-content hashes of Files.
	Client                storage.Client
	FileParents           map[string]string
	ExplicitMode          string
	ExplicitTargetDir     string
	ExplicitTargetDirMode string
	ExplicitCategoryID    string
	TaskKind              string
	ReplacementPlan    *replacement.Plan
	ReplacementItemID  int64
}

// scopeExplicit copies explicit scoped-run overrides into a snapshot input.
func (in *planSnapshotInput) applyScope(scope *ScopedOrganizeRequest) {
	if in == nil || scope == nil {
		return
	}
	in.ExplicitMode = strings.ToLower(strings.TrimSpace(scope.Mode))
	in.ExplicitTargetDir = strings.TrimSpace(scope.TargetDir)
	in.ExplicitCategoryID = strings.ToLower(strings.TrimSpace(scope.CategoryID))
	if in.ExplicitTargetDir != "" {
		in.LibDir = in.ExplicitTargetDir
	}
}

func (in planSnapshotInput) applyOverrides(plan *resourcePlan) {
	if in.ExplicitMode != "" {
		plan.OrganizeMode = in.ExplicitMode
	}
	if in.ExplicitTargetDir != "" && !plan.NoVideo && plan.OrganizeMode != config.OrganizeModeInplace {
		if strings.EqualFold(strings.TrimSpace(in.ExplicitTargetDirMode), targetDirModeDirect) {
			plan.RelDir = ""
			plan.TargetDir = strings.TrimSpace(in.ExplicitTargetDir)
		} else {
			plan.TargetDir = joinDisplayPath(in.ExplicitTargetDir, plan.RelDir)
		}
	}
}

func computePlanRulesHash(cfg config.AppConfig, categoryID, explicitMode, explicitTargetDir string) string {
	return computePlanRulesHashWithTargetMode(cfg, categoryID, explicitMode, explicitTargetDir, "")
}

func computePlanRulesHashWithTargetMode(cfg config.AppConfig, categoryID, explicitMode, explicitTargetDir, explicitTargetDirMode string) string {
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
	targetMode := ""
	if td := strings.TrimSpace(explicitTargetDir); td != "" {
		cat.LibraryDir = td
		targetMode = strings.ToLower(strings.TrimSpace(explicitTargetDirMode))
	}
	payload := struct {
		Backend               string                   `json:"backend"`
		Category              config.CategoryConfig    `json:"category"`
		ExplicitTargetDirMode string                   `json:"explicit_target_dir_mode,omitempty"`
		MinVideoMB            int                      `json:"min_video_mb"`
		ProtectUnknownFiles   bool                     `json:"protect_unknown_files"`
		Jav                   config.JavConfig         `json:"jav"`
		Words                 config.WordsConfig       `json:"words"`
		Article               config.ArticleConfig     `json:"article"`
		Replacement           config.ReplacementConfig `json:"replacement"`
	}{
		Backend:               strings.ToLower(strings.TrimSpace(cfg.Backend)),
		Category:              cat,
		ExplicitTargetDirMode: targetMode,
		MinVideoMB:            cfg.Engine.MinVideoMB,
		ProtectUnknownFiles:   cfg.Engine.ProtectUnknownFiles,
		Jav:                   cfg.Jav,
		Words:                 cfg.Words,
		Article:               cfg.Article,
		Replacement:           cfg.Replacement,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (e *Engine) effectiveArtworkDownloader(cfg config.AppConfig) *artwork.Downloader {
	if e != nil && e.artworkDownloader != nil {
		return e.artworkDownloader
	}
	return artwork.SharedDownloaderForProxy(cfg.Scraper.ProxyURL)
}

func (e *Engine) buildOrganizePlanRecord(
	ctx context.Context,
	runID int64,
	sourceKey string,
	status string,
	in planSnapshotInput,
	dryRun bool,
) (*db.OrganizePlanRecord, bool) {
	if e == nil || e.db == nil || in.Plan == nil {
		return nil, false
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
		RulesHash:      computePlanRulesHashWithTargetMode(in.Cfg, plan.MediaType, in.ExplicitMode, in.ExplicitTargetDir, in.ExplicitTargetDirMode),
		DryRun:         dryRun,

		Version:                planSnapshotVersion,
		ExplicitMode:           strings.ToLower(strings.TrimSpace(in.ExplicitMode)),
		ExplicitTargetDir:      strings.TrimSpace(in.ExplicitTargetDir),
		ExplicitTargetDirMode:  strings.ToLower(strings.TrimSpace(in.ExplicitTargetDirMode)),
		ExplicitCategoryID:     strings.ToLower(strings.TrimSpace(in.ExplicitCategoryID)),
		TaskKind:               firstNonEmpty(strings.TrimSpace(in.TaskKind), snapshotTaskOrganize),
		ReplacementPlan:        in.ReplacementPlan,
		ReplacementMediaItemID: in.ReplacementItemID,
	}
	if in.Review != nil {
		snap.ReviewID = in.Review.ID
	}
	if snap.TaskKind == snapshotTaskReplacement {
		snap.ReplacementPolicy = &in.Cfg.Replacement
		if snap.ReplacementPlan != nil {
			snap.TargetDir = snap.ReplacementPlan.Existing.Dir
		}
	} else if snap.TaskKind == snapshotTaskAmbiguousReplacement {
		snap.TargetDir = ""
	}
	if in.Client != nil {
		snap.StorageInstanceID = storageInstanceID(in.Cfg, in.Client)
		if !dryRun {
			for _, f := range files {
				if f.IsDir || strings.TrimSpace(f.ID) == "" {
					continue
				}
				normID := normalizeSourceID(snap.Backend, f.ID)
				h := ""
				if plan.SourceHashes != nil {
					h = firstNonEmpty(plan.SourceHashes[f.ID], plan.SourceHashes[normID])
				}
				if !storage.IsContentHash(h) {
					h = contentHashIfCheap(ctx, in.Client, f.ID)
				}
				if h != "" {
					if snap.FileHashes == nil {
						snap.FileHashes = make(map[string]string, len(files))
					}
					snap.FileHashes[normID] = h
				}
			}
		}
	}
	if len(in.FileParents) > 0 || len(plan.FileParents) > 0 || isPathBasedBackend(in.Backend) {
		var fp map[string]string
		for _, f := range files {
			if f.IsDir || strings.TrimSpace(f.ID) == "" {
				continue
			}
			normID := normalizeSourceID(snap.Backend, f.ID)
			pID := ""
			if in.FileParents != nil {
				pID = firstNonEmpty(in.FileParents[f.ID], in.FileParents[normID])
			}
			if pID == "" && plan.FileParents != nil {
				pID = firstNonEmpty(plan.FileParents[f.ID], plan.FileParents[normID])
			}
			if pID == "" && isPathBasedBackend(snap.Backend) && strings.HasPrefix(normID, "/") {
				pID = path.Dir(normID)
			}
			if pID != "" {
				if fp == nil {
					fp = make(map[string]string, len(files))
				}
				fp[normID] = pID
			}
		}
		snap.FileParents = fp
	}
	if len(plan.FileRelDirs) > 0 {
		relDirs := make(map[string]string, len(plan.FileRelDirs))
		for k, v := range plan.FileRelDirs {
			if v = strings.TrimSpace(v); v != "" {
				relDirs[normalizeSourceID(snap.Backend, k)] = v
			}
		}
		if len(relDirs) > 0 {
			snap.FileRelDirs = relDirs
		}
	}
	if status == planStatusPlanned && !snap.hasSourceIdentity(in.Client) {
		status = planStatusDraft
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return nil, false
	}
	rec := &db.OrganizePlanRecord{
		RunID:        runID,
		SourceKey:    sourceKey,
		CategoryID:   plan.MediaType,
		OrganizeMode: mode,
		Status:       status,
		SourcePath:   in.SourcePath,
		TargetDir:    snap.TargetDir,
		PlanJSON:     string(raw),
	}
	rec.ReviewID = snap.ReviewID
	return rec, true
}

func (e *Engine) saveOrganizePlanSnapshot(
	ctx context.Context,
	runID int64,
	sourceKey string,
	status string,
	in planSnapshotInput,
	dryRun bool,
) int64 {
	rec, ok := e.buildOrganizePlanRecord(ctx, runID, sourceKey, status, in, dryRun)
	if !ok || rec == nil {
		return 0
	}
	if err := e.db.SaveOrganizePlan(ctx, rec); err != nil {
		return 0
	}
	if in.Review != nil {
		in.Review.PlanID = rec.ID
		in.Review.OrganizeMode = rec.OrganizeMode
		in.Review.PlanStatus = rec.Status
		in.Review.ProtectedFilesJSON = marshalEntriesJSON(in.Plan.ProtectedFiles)
	}
	return rec.ID
}

func (e *Engine) updateOrganizePlanSnapshotStatus(ctx context.Context, id int64, status string) {
	if e == nil || e.db == nil || id <= 0 {
		return
	}
	baseCtx := ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(baseCtx), 10*time.Second)
	defer cancel()
	_ = e.db.UpdateOrganizePlanStatus(dbCtx, id, status)
}

// markOrganizePlansForSource also retires drafts so dismissal applies to every pending version.
func (e *Engine) markOrganizePlansForSource(ctx context.Context, sourceKey, status string, keepRunID int64) {
	if e == nil || e.db == nil || strings.TrimSpace(sourceKey) == "" {
		return
	}
	plans, err := e.db.ListOrganizePlans(ctx, 0, sourceKey, 500)
	if err != nil {
		return
	}
	for _, p := range plans {
		if !strings.EqualFold(strings.TrimSpace(p.Status), planStatusPlanned) && p.Status != planStatusDraft {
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

// Status changes never advance the current preview revision.
func (e *Engine) latestOrganizePlanForSource(ctx context.Context, sourceKey string) (*db.OrganizePlanRecord, error) {
	if e == nil || e.db == nil || strings.TrimSpace(sourceKey) == "" {
		return nil, nil
	}
	plans, err := e.db.ListOrganizePlans(ctx, 0, sourceKey, 1)
	if err != nil || len(plans) == 0 {
		return nil, err
	}
	return &plans[0], nil
}

func (e *Engine) buildReviewSnapshotRecord(ctx context.Context, runID int64, sourceKey string, in planSnapshotInput) (*db.OrganizePlanRecord, bool) {
	if e == nil || e.db == nil || strings.TrimSpace(sourceKey) == "" || in.Plan == nil {
		return nil, false
	}
	plan := in.Plan
	status := planStatusPlanned
	if plan.NoVideo || plan.NeedsReview || plan.Conflict || strings.TrimSpace(plan.MediaType) == "" || len(plan.Moves) == 0 || in.TaskKind == snapshotTaskAmbiguousReplacement || shouldReviewOnScrapeFail(in.Cfg, plan.MediaType, plan.Movie) {
		status = planStatusDraft
	}
	return e.buildOrganizePlanRecord(ctx, runID, sourceKey, status, in, false)
}

// A draft retains scope and source identity, but cannot be executed.
func (e *Engine) persistReviewSnapshot(ctx context.Context, runID int64, sourceKey string, in planSnapshotInput) int64 {
	if e == nil || e.db == nil || strings.TrimSpace(sourceKey) == "" || in.Plan == nil {
		return 0
	}
	plan := in.Plan
	status := planStatusPlanned
	if plan.NoVideo || plan.NeedsReview || plan.Conflict || strings.TrimSpace(plan.MediaType) == "" || len(plan.Moves) == 0 || in.TaskKind == snapshotTaskAmbiguousReplacement || shouldReviewOnScrapeFail(in.Cfg, plan.MediaType, plan.Movie) {
		status = planStatusDraft
	}
	return e.saveOrganizePlanSnapshot(ctx, runID, sourceKey, status, in, false)
}

func collectArtworkBadges(
	parsed jav.ParseResult,
	q cleaner.QualityInfo,
	hasSub bool,
	movie *metadata.Movie,
	rawName string,
	extraTexts []string,
	allowed []string,
	customRules []config.CustomWatermarkRule,
) []string {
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
	matchTexts := make([]string, 0, 2+len(extraTexts))
	if rawName != "" {
		matchTexts = append(matchTexts, rawName)
	}
	matchTexts = append(matchTexts, extraTexts...)
	if movie != nil {
		for _, tag := range append(append([]string(nil), movie.Tags...), movie.Genres...) {
			ut := strings.ToUpper(tag)
			if strings.Contains(ut, "VR") {
				add("VR")
			}
			if strings.Contains(ut, "LEAK") || strings.Contains(tag, "流出") {
				add("LEAK")
			}
			matchTexts = append(matchTexts, tag)
		}
	}

	var out []string
	if len(allowed) == 0 {
		out = append(out, detected...)
	} else {
		allowedSet := make(map[string]bool, len(allowed))
		for _, a := range allowed {
			allowedSet[strings.ToUpper(strings.TrimSpace(a))] = true
		}
		out = make([]string, 0, len(detected))
		for _, b := range detected {
			if allowedSet[b] {
				out = append(out, b)
			}
		}
	}
	for _, custom := range config.MatchCustomWatermarkRules(customRules, matchTexts...) {
		if !slices.Contains(out, custom) {
			out = append(out, custom)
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
		movieAvatars := normalizeActorAvatarMap(movie.ActorAvatars)
		for i, name := range movie.Actors {
			if t := strings.TrimSpace(name); t != "" {
				doc.Actors = append(doc.Actors, nfo.Actor{
					Name:  t,
					Thumb: movieAvatars[db.NormalizeActorName(t)],
					Order: i,
				})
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

func normalizeActorAvatarMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		u := strings.TrimSpace(v)
		if u == "" {
			continue
		}
		if nk := db.NormalizeActorName(k); nk != "" {
			if _, exists := out[nk]; !exists {
				out[nk] = u
			}
		}
	}
	return out
}

func applyActorThumbsToNFODoc(doc *nfo.Document, resolved map[string]string, fallback map[string]string) {
	if doc == nil || len(doc.Actors) == 0 {
		return
	}
	resNorm := normalizeActorAvatarMap(resolved)
	fbNorm := normalizeActorAvatarMap(fallback)
	for i := range doc.Actors {
		nk := db.NormalizeActorName(doc.Actors[i].Name)
		if nk == "" {
			continue
		}
		if u := resNorm[nk]; u != "" {
			doc.Actors[i].Thumb = u
		} else if strings.TrimSpace(doc.Actors[i].Thumb) == "" {
			if u := fbNorm[nk]; u != "" {
				doc.Actors[i].Thumb = u
			}
		}
	}
}

func (e *Engine) ensureActorAvatars(ctx context.Context, names []string, hints map[string]string) map[string]string {
	hook := e.getActorAvatarHook()
	if hook == nil || len(names) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	hctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	return hook(hctx, names, hints)
}

func effectiveArtifactRoots(cfg config.AppConfig) (localStrmRoot, metadataRoot, mode, overwrite string) {
	mode = strings.ToLower(strings.TrimSpace(cfg.Artwork.Mode))
	if mode == "" {
		mode = strings.ToLower(strings.TrimSpace(cfg.Cover.Mode))
	}
	if mode == "" {
		mode = config.ArtworkModeLocalStrm
	}
	if cfg.Strm.Enabled {
		localStrmRoot = strings.TrimSpace(cfg.EffectiveStrmOutputRoot())
	} else {
		localStrmRoot = strings.TrimSpace(cfg.Cover.LocalStrmRoot)
	}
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
	localStrmRoot, metadataRoot, mode, relDir, targetDirID, nfoFileName string,
	client storage.Client,
	dlOpts storage.DownloadOptions,
) []byte {
	candNames := []string{strings.TrimSpace(nfoFileName)}
	if candNames[0] == "" {
		candNames[0] = "movie.nfo"
	} else if !strings.EqualFold(candNames[0], "movie.nfo") {
		candNames = append(candNames, "movie.nfo")
	}

	var localRoot string
	switch mode {
	case config.ArtworkModeMetadataDir:
		localRoot = metadataRoot
	case config.ArtworkModeLocalStrm, config.ArtworkModeBoth:
		localRoot = localStrmRoot
	}
	if localRoot != "" && relDir != "" {
		if dir, err := cover.ResolveLocalStrmDir(localRoot, relDir); err == nil {
			for _, name := range candNames {
				if b, rErr := os.ReadFile(filepath.Join(dir, name)); rErr == nil && len(b) > 0 {
					return b
				}
			}
		}
	}
	if (mode == config.ArtworkModeCloud || mode == config.ArtworkModeBoth) && client != nil && targetDirID != "" {
		if acc, ok := client.(storage.FileAccessClient); ok && acc != nil {
			if entries, err := client.ListDir(ctx, targetDirID); err == nil {
				for _, name := range candNames {
					for _, ent := range entries {
						if !ent.IsDir && strings.EqualFold(ent.Name, name) {
							if b, bErr := acc.DownloadBytes(ctx, ent.ID, 2<<20, dlOpts); bErr == nil && len(b) > 0 {
								return b
							}
							break
						}
					}
				}
			}
		}
	}
	return nil
}

func (e *Engine) captureScrapeFallbackFrame(
	ctx context.Context,
	cfg config.AppConfig,
	runID int64,
	hist *db.HistoryItem,
	st *scrapeJobState,
	client storage.Client,
) (image.Image, error) {
	if e == nil || e.coverSvc == nil || st == nil || strings.TrimSpace(st.PrimaryFileID) == "" {
		return nil, nil
	}
	if !e.coverSvc.FFmpegAvailable() {
		e.logf("WARN", "cover", runID, "运行环境未安装 ffmpeg，跳过无海报刮削条目抽帧回退 (%s)", st.RelDir)
		return nil, nil
	}
	acc, ok := client.(storage.FileAccessClient)
	if !ok || acc == nil {
		return nil, nil
	}
	dlOpts := downloadOptsFromConfig(cfg)
	src, srcErr := acc.GetDownloadSource(ctx, st.PrimaryFileID, dlOpts)
	if srcErr != nil {
		if isStopRunError(srcErr) {
			return nil, srcErr
		}
		e.logf("WARN", "cover", runID, "获取视频直链失败，跳过无海报刮削条目抽帧回退 (%s): %v", st.RelDir, srcErr)
		return nil, nil
	}
	capOpts := buildCoverCaptureOptions(cfg.Cover, true, false)
	capRes, _, retryStopErr, capErr := e.captureWithSingleTransientRetry(
		ctx, client, acc, st.PrimaryFileID, dlOpts, src, cfg.Cover.CapturePercents,
		func(s *storage.DownloadSource) (*cover.CaptureResult, error) {
			return e.coverSvc.CaptureBestWithOptions(ctx, s, cfg.Cover.CapturePercents, capOpts)
		},
	)
	if capRes != nil {
		mergeProbeIntoHistory(hist, st.Quality, capRes.Probe)
		if capRes.Image != nil {
			if cfg.Cover.CaptureLowBandwidth {
				e.logf("INFO", "cover", runID, "刮削无海报已回退远程省流抽帧封面 (%.1fs): %s", capRes.Timestamp, st.RelDir)
			} else {
				e.logf("INFO", "cover", runID, "刮削无海报已回退视频抽帧封面 (%.1fs): %s", capRes.Timestamp, st.RelDir)
			}
			return capRes.Image, retryStopErr
		}
	}
	if capErr != nil {
		e.logf("WARN", "cover", runID, "无海报刮削条目 ffmpeg 抽帧回退失败 (%s): %v", st.RelDir, capErr)
	}
	return nil, retryStopErr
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
	deliveryRelDir := st.RelDir
	if cfg.Strm.Enabled && (mode == config.ArtworkModeLocalStrm || mode == config.ArtworkModeBoth || (mode == config.ArtworkModeMetadataDir && strings.TrimSpace(cfg.Artwork.MetadataRoot) == "")) {
		deliveryRelDir = resolveEngineLocalStrmRelDir(cfg, st.CategoryID, st.TargetDir, st.RelDir)
	}
	dl := e.effectiveArtworkDownloader(cfg)

	var (
		failedStep       string
		errMsgs          []string
		posterJPEG       []byte
		fanartJPEG       []byte
		nfoBytes         []byte
		syncedArts       []ingestedArtifactRecord
		posterIdx        = -1
		posterFromFFmpeg bool
	)
	isNonJAVScrape := !isJAVScrapeCategory(cat)
	primaryVideoName := strings.TrimSpace(st.PrimaryVideoName)
	if primaryVideoName == "" && hist != nil {
		for _, k := range hist.KeptFiles {
			if cleaner.IsVideo(k) {
				primaryVideoName = k
				break
			}
		}
	}
	nfoFileName := config.ResolveNFOFileName(cfg.Artwork.NFOFileMode, primaryVideoName, st.Number)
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
		d, warns, fErr := e.coverSvc.DeliverArtifact(ctx, localStrmRoot, metadataRoot, mode, deliveryRelDir, st.TargetDirID, relPath, data, overwrite, client, pacer)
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
		if cfg.Subtitle.SkipHardcodedSub && st.Parsed.HasChineseSub {
			e.logf("INFO", "subtitle", runID, "%s: 已开启跳过硬字幕开关且文件含中字标识，跳过在线字幕搜索", st.RelDir)
			st.CompletedSteps["subtitle"] = true
		} else {
			reg := e.buildSubtitleRegistry(cfg)
			qTitle := ""
			if st.Movie != nil {
				qTitle = firstNonEmpty(st.Movie.Title, st.Movie.OriginalTitle)
			}
			searchLangs := slices.Clone(cfg.Subtitle.PreferredLangs)
			canAutoTranslate := cfg.Subtitle.AutoTranslate && cfg.Translator.Enabled
			if canAutoTranslate {
				hasJa, hasEn := false, false
				for _, l := range searchLangs {
					low := strings.ToLower(strings.TrimSpace(l))
					if low == "ja" || low == "jp" {
						hasJa = true
					}
					if low == "en" {
						hasEn = true
					}
				}
				if !hasJa {
					searchLangs = append(searchLangs, "ja")
				}
				if !hasEn {
					searchLangs = append(searchLangs, "en")
				}
			}
			res, _ := reg.SearchAll(ctx, subtitle.Query{
				Number: st.Number,
				Title:  qTitle,
				Langs:  searchLangs,
				Part:   st.Parsed.Part,
			})
			if len(res) > 0 {
				orderedCands := make([]subtitle.Result, 0, len(res))
				for _, cand := range res {
					if isChineseSubtitleCandidate(cand) {
						orderedCands = append(orderedCands, cand)
					}
				}
				if canAutoTranslate {
					for _, cand := range res {
						if !isChineseSubtitleCandidate(cand) {
							orderedCands = append(orderedCands, cand)
						}
					}
				}
				if len(orderedCands) == 0 {
					e.logf("INFO", "subtitle", runID, "%s: 未检索到中文字幕且未开启自动机翻，跳过外语字幕", st.RelDir)
					st.CompletedSteps["subtitle"] = true
				} else {
					const maxIngestSubAttempts = 5
					attemptLimit := len(orderedCands)
					if attemptLimit > maxIngestSubAttempts {
						attemptLimit = maxIngestSubAttempts
					}
					var (
						chosen   subtitle.Result
						rawSub   []byte
						subName  string
						lastErr  error
						fetched  bool
					)
					for i := 0; i < attemptLimit; i++ {
						if ctx.Err() != nil {
							lastErr = ctx.Err()
							break
						}
						cand := orderedCands[i]
						data, name, fErr := reg.FetchWithHint(ctx, cand.Provider, cand, subtitle.ExtractHint{
							Number: st.Number,
							Part:   st.Parsed.Part,
							Langs:  cfg.Subtitle.PreferredLangs,
						})
						if fErr != nil {
							lastErr = fErr
							if i+1 < attemptLimit && ctx.Err() == nil {
								e.logf("WARN", "subtitle", runID, "%s: 候选字幕获取失败 (%s)，自动尝试下一条 (%d/%d): %v",
									st.RelDir, cand.Provider, i+2, attemptLimit, fErr)
							}
							continue
						}
						utf8Sub, _, cErr := subtitle.ConvertToUTF8(data)
						if cErr != nil || len(utf8Sub) == 0 {
							if cErr == nil {
								cErr = subtitle.ErrEmpty
							}
							lastErr = cErr
							if i+1 < attemptLimit && ctx.Err() == nil {
								e.logf("WARN", "subtitle", runID, "%s: 候选字幕转码失败 (%s)，自动尝试下一条 (%d/%d): %v",
									st.RelDir, cand.Provider, i+2, attemptLimit, cErr)
							}
							continue
						}
						chosen = cand
						rawSub = utf8Sub
						subName = name
						fetched = true
						break
					}
					if !fetched {
						recordFailure("subtitle", lastErr)
					} else {
						ext := filepathExtLower(firstNonEmpty(subName, chosen.Filename))
						switch ext {
						case ".srt", ".ass", ".ssa", ".vtt":
						default:
							ext = ".srt"
						}
						stem := strings.TrimSuffix(st.PrimaryVideoName, filepathExtLower(st.PrimaryVideoName))
						if stem == "" {
							stem = firstNonEmpty(st.Number, "movie")
						}
						normLang, _ := subtitle.NormalizeLang(chosen.Lang)
						if normLang == "" && subName != "" {
							normLang = subtitle.ParseSubtitleFile(subName).Lang
						}
						if normLang == "" && chosen.Filename != "" {
							normLang = subtitle.ParseSubtitleFile(chosen.Filename).Lang
						}
						isZh := isChineseSubtitleLangCode(normLang)
						if !isZh && canAutoTranslate {
							trMode := strings.TrimSpace(cfg.Subtitle.TranslateMode)
							if trMode == "" {
								trMode = subtitle.TranslateModeZhHans
							}
							if tr := library.BuildSubtitleTranslator(cfg, trMode); tr != nil {
								trBytes, trLang, trErr := subtitle.TranslateSubtitle(ctx, rawSub, tr, subtitle.TranslateOptions{Mode: trMode})
								if trErr != nil {
									e.logf("WARN", "subtitle", runID, "%s: 自动翻译在线字幕失败，回退原字幕: %v", st.RelDir, trErr)
								} else if len(trBytes) > 0 {
									rawSub = trBytes
									if trLang != "" {
										normLang = trLang
									}
									isZh = true
								}
							}
						}
						langSuffix := ""
						if normLang != "" {
							langSuffix = "." + normLang
						}
						if isZh {
							hasSub = true
						}
						targetSubName := stem + langSuffix + ext
						if d, ok, fErr := deliverFile("subtitle", targetSubName, rawSub); fErr != nil {
							fatalErr = fErr
						} else if ok {
							st.CompletedSteps["subtitle"] = true
							if len(d) > 0 && cfg.Strm.Enabled && cfg.Strm.SyncSubtitles && mode == config.ArtworkModeCloud {
								for _, item := range e.mirrorCloudSubtitleToLocalStrm(ctx, cfg, runID, st, client, targetSubName, rawSub, overwrite) {
									if !slices.Contains(d, item) {
										d = append(d, item)
									}
								}
							}
							if len(d) > 0 {
								syncedArts = append(syncedArts, ingestedArtifactRecord{
									Kind:      "subtitle",
									AssetKey:  path.Base(targetSubName),
									RelPath:   targetSubName,
									Provider:  chosen.Provider,
									Delivered: d,
									Data:      rawSub,
								})
							}
						}
					}
				}
			} else {
				st.CompletedSteps["subtitle"] = true
			}
		}
	}

	// 2. Poster, Thumb, Fanart
	if fatalErr == nil && artEnabled && (st.Movie != nil || (isNonJAVScrape && cfg.Cover.CaptureEnabled)) && !st.CompletedSteps["artwork"] &&
		(cfg.Artwork.DownloadPoster || cfg.Artwork.DownloadThumb || cfg.Artwork.DownloadFanart) {
		var (
			posterImg image.Image
			fanartImg image.Image
			dlErr     error
		)
		if st.Movie != nil {
			posterImg, fanartImg, dlErr = downloadPosterAndFanartImages(ctx, dl, st.Movie, cfg.Artwork.PreferHDPoster)
		}
		if posterImg == nil && isNonJAVScrape && cfg.Cover.CaptureEnabled {
			capImg, capStopErr := e.captureScrapeFallbackFrame(ctx, cfg, runID, hist, st, client)
			if capStopErr != nil {
				fatalErr = capStopErr
				recordFailure("artwork", capStopErr)
			} else if capImg != nil {
				posterImg = capImg
				if fanartImg == nil {
					fanartImg = capImg
				}
				posterFromFFmpeg = true
				dlErr = nil
			}
		}
		if fatalErr == nil && dlErr != nil {
			recordFailure("artwork", dlErr)
		} else if fatalErr == nil && (posterImg != nil || fanartImg != nil) {
			extraTexts := make([]string, 0, 3+len(st.SourceFileNames))
			if st.SourcePath != "" {
				extraTexts = append(extraTexts, st.SourcePath)
			}
			if primaryVideoName != "" {
				extraTexts = append(extraTexts, primaryVideoName)
			}
			if st.TargetDir != "" {
				extraTexts = append(extraTexts, st.TargetDir)
			}
			extraTexts = append(extraTexts, st.SourceFileNames...)
			badges := collectArtworkBadges(st.Parsed, st.Quality, hasSub, st.Movie, st.OriginalName, extraTexts, cfg.Artwork.WatermarkBadges, cfg.Artwork.WatermarkCustomRules)
			rendered, rErr := artwork.RenderArtwork(posterImg, fanartImg, artwork.Options{
				SmartFaceCrop:     cfg.Artwork.SmartFaceCrop,
				Watermark:         watermarkEnabled,
				WatermarkPosition: cfg.Artwork.WatermarkPosition,
				WatermarkStyle:    cfg.Artwork.WatermarkStyle,
				Badges:            badges,
				BadgeColors:       config.CustomWatermarkColorMap(cfg.Artwork.WatermarkCustomRules),
				PreferHD:          cfg.Artwork.PreferHDPoster,
				MaxExtraFanart:    cfg.Artwork.MaxExtrafanart,
			})
			if rErr != nil {
				recordFailure("artwork", rErr)
			} else {
				posterJPEG = rendered.PosterJPEG
				fanartJPEG = rendered.FanartJPEG
				artAllOK := true
				var posterSrcURL, thumbSrcURL, fanartSrcURL, artProvider string
				if posterFromFFmpeg {
					artProvider = "ffmpeg"
				} else if st.Movie != nil {
					posterSrcURL = firstNonEmpty(st.Movie.HDPosterURL, st.Movie.PosterURL, st.Movie.BigCoverURL, st.Movie.CoverURL, st.Movie.BigThumbURL, st.Movie.ThumbURL)
					thumbSrcURL = firstNonEmpty(st.Movie.BigThumbURL, st.Movie.ThumbURL, st.Movie.BigCoverURL, st.Movie.CoverURL)
					fanartSrcURL = firstNonEmpty(st.Movie.BigCoverURL, st.Movie.CoverURL, st.Movie.BigThumbURL, st.Movie.ThumbURL, st.Movie.PosterURL)
					artProvider = st.Movie.Provider
				}
				if cfg.Artwork.DownloadPoster && len(rendered.PosterJPEG) > 0 && !st.CompletedSteps["poster"] {
					d, ok, fErr := deliverFile("artwork", "poster.jpg", rendered.PosterJPEG)
					if len(d) > 0 {
						st.HasPoster = true
						posterIdx = len(syncedArts)
						syncedArts = append(syncedArts, ingestedArtifactRecord{
							Kind:      "poster",
							AssetKey:  "poster",
							RelPath:   "poster.jpg",
							SourceURL: posterSrcURL,
							Provider:  artProvider,
							Delivered: d,
							Data:      rendered.PosterJPEG,
						})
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
						syncedArts = append(syncedArts, ingestedArtifactRecord{
							Kind:      "thumb",
							AssetKey:  "thumb",
							RelPath:   "thumb.jpg",
							SourceURL: thumbSrcURL,
							Provider:  artProvider,
							Delivered: d,
							Data:      rendered.ThumbJPEG,
						})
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
						syncedArts = append(syncedArts, ingestedArtifactRecord{
							Kind:      "fanart",
							AssetKey:  "fanart",
							RelPath:   "fanart.jpg",
							SourceURL: fanartSrcURL,
							Provider:  artProvider,
							Delivered: d,
							Data:      rendered.FanartJPEG,
						})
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
			if len(d) > 0 {
				if !slices.Contains(st.ExtraFanarts, rel) {
					st.ExtraFanarts = append(st.ExtraFanarts, rel)
				}
				prov := ""
				if st.Movie != nil {
					prov = st.Movie.Provider
				}
				syncedArts = append(syncedArts, ingestedArtifactRecord{
					Kind:      "extrafanart",
					AssetKey:  path.Base(rel),
					RelPath:   rel,
					Provider:  prov,
					Delivered: d,
					Data:      ex.Data,
				})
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
				syncedArts = append(syncedArts, ingestedArtifactRecord{
					Kind:      "trailer",
					AssetKey:  "trailer",
					RelPath:   trName,
					SourceURL: strings.TrimSpace(st.Movie.TrailerURL),
					Provider:  st.Movie.Provider,
					Delivered: d,
					Data:      trData,
				})
			}
			if fErr != nil {
				fatalErr = fErr
			} else if ok {
				st.CompletedSteps["trailer"] = true
			}
		}
	}

	// 5. Full NFO (movie.nfo or <video_stem>.nfo, preserving locked fields & unknown tags)
	actorAvatarsEnsured := false
	hasNFOSource := st.Movie != nil || st.Number != "" || (isNonJAVScrape && (primaryVideoName != "" || st.OriginalName != ""))
	if fatalErr == nil && nfoEnabled && hasNFOSource && !st.CompletedSteps["nfo"] {
		var actorAvatarMap map[string]string
		if st.Movie != nil && len(st.Movie.Actors) > 0 {
			actorAvatarMap = e.ensureActorAvatars(ctx, st.Movie.Actors, st.Movie.ActorAvatars)
			actorAvatarsEnsured = true
		}
		dateAdded := e.nowFn().Format("2006-01-02")
		doc := movieToNFODoc(st.Movie, st.Number, dateAdded, st.HasPoster, st.HasThumb, st.HasFanart, st.ExtraFanarts, st.TrailerFile)
		if st.Movie != nil {
			applyActorThumbsToNFODoc(doc, actorAvatarMap, st.Movie.ActorAvatars)
		} else if len(actorAvatarMap) > 0 {
			applyActorThumbsToNFODoc(doc, actorAvatarMap, nil)
		}
		if st.Movie == nil && st.Number == "" {
			fallbackTitle := firstNonEmpty(hist.JavTitle, videoStem(primaryVideoName), st.OriginalName)
			if fallbackTitle != "" {
				doc.Title = fallbackTitle
				doc.OriginalTitle = firstNonEmpty(st.OriginalName, fallbackTitle)
			}
		}
		existingXML := readExistingMovieNFOBytes(ctx, localStrmRoot, metadataRoot, mode, deliveryRelDir, st.TargetDirID, nfoFileName, client, downloadOptsFromConfig(cfg))
		var locked []string
		if st.Movie != nil {
			locked = st.Movie.LockedFields
		}
		var nErr error
		nfoBytes, nErr = cover.MergeMovieNFO(existingXML, doc, locked)
		if nErr != nil {
			recordFailure("nfo", nErr)
		} else {
			d, ok, fErr := deliverFile("nfo", nfoFileName, nfoBytes)
			if len(d) > 0 {
				prov := ""
				if st.Movie != nil {
					prov = st.Movie.Provider
				}
				syncedArts = append(syncedArts, ingestedArtifactRecord{
					Kind:      "nfo",
					AssetKey:  "nfo",
					RelPath:   nfoFileName,
					Provider:  prov,
					Delivered: d,
					Data:      nfoBytes,
				})
			}
			if fErr != nil {
				fatalErr = fErr
			} else if ok {
				st.CompletedSteps["nfo"] = true
			}
		}
	}

	// 6. Save local poster cache for WebUI preview
	if len(posterJPEG) > 0 && hist.ID > 0 {
		coverSource := "scraper"
		if posterFromFFmpeg {
			coverSource = "ffmpeg"
		}
		if coverFile, cErr := e.coverSvc.SaveCache(hist.ID, posterJPEG, fanartJPEG); cErr == nil {
			hist.CoverFile = coverFile
			hist.CoverSource = coverSource
			if e.db != nil {
				_ = e.db.UpdateHistoryCover(context.Background(), hist.ID, coverFile, coverSource)
			}
		}
	}
	if e.db != nil && hist.ID > 0 {
		_ = e.db.UpdateHistoryKeptFiles(context.Background(), hist.ID, hist.KeptFiles)
	}
	if posterIdx >= 0 && hist.CoverFile != "" {
		syncedArts[posterIdx].CacheFile = hist.CoverFile
	}
	e.syncIngestedMediaCatalogInternal(ctx, cfg, client, hist, deliveryRelDir, st.Movie, string(nfoBytes), hasSub, localStrmRoot, metadataRoot, syncedArts, actorAvatarsEnsured)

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

func isChineseSubtitleLangCode(lang string) bool {
	for _, part := range strings.Split(strings.ToLower(lang), "+") {
		if p := strings.TrimSpace(part); p == "zh" || strings.HasPrefix(p, "zh-") || strings.HasPrefix(p, "zh_") {
			return true
		}
	}
	return false
}

func isChineseSubtitleCandidate(cand subtitle.Result) bool {
	norm, _ := subtitle.NormalizeLang(cand.Lang)
	if norm == "" {
		if strings.TrimSpace(cand.Lang) == "" {
			norm = subtitle.ParseSubtitleFile(cand.Filename).Lang
		} else {
			norm = strings.TrimSpace(cand.Lang)
		}
	}
	return isChineseSubtitleLangCode(norm)
}

func sameLocalFSPath(a, b string) bool {
	ta := strings.TrimSpace(a)
	tb := strings.TrimSpace(b)
	if ta == "" || tb == "" {
		return false
	}
	aa, errA := filepath.Abs(ta)
	ab, errB := filepath.Abs(tb)
	if errA != nil || errB != nil {
		aa = filepath.Clean(ta)
		ab = filepath.Clean(tb)
	} else {
		aa = filepath.Clean(aa)
		ab = filepath.Clean(ab)
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(aa, ab)
	}
	return aa == ab
}

func (e *Engine) mirrorCloudSubtitleToLocalStrm(
	ctx context.Context,
	cfg config.AppConfig,
	runID int64,
	st *scrapeJobState,
	client storage.Client,
	targetSubName string,
	rawSub []byte,
	overwrite string,
) []string {
	if e == nil || e.coverSvc == nil || st == nil || len(rawSub) == 0 {
		return nil
	}
	strmRoot := strings.TrimSpace(cfg.EffectiveStrmOutputRoot())
	strmRelDir := resolveEngineLocalStrmRelDir(cfg, st.CategoryID, st.TargetDir, st.RelDir)
	if strmRoot == "" || strings.TrimSpace(strmRelDir) == "" {
		return nil
	}
	destDir, err := cover.ResolveLocalStrmDir(strmRoot, strmRelDir)
	if err != nil {
		e.logf("WARN", "subtitle", runID, "%s: 本地 STRM 字幕目录解析失败，跳过镜像同步: %v", st.RelDir, err)
		return nil
	}
	if res, ok := client.(storage.OSPathResolver); ok && res != nil {
		var localTargetDir string
		if strings.TrimSpace(st.TargetDirID) != "" {
			if p, okPath := res.ResolveOSPath(st.TargetDirID); okPath {
				localTargetDir = p
			}
		}
		if localTargetDir == "" && strings.TrimSpace(st.TargetDir) != "" {
			if p, okPath := res.ResolveOSPath(st.TargetDir); okPath {
				localTargetDir = p
			} else {
				localTargetDir = filepath.FromSlash(st.TargetDir)
			}
		}
		if sameLocalFSPath(destDir, localTargetDir) {
			return nil
		}
	}
	delivered, warns, _ := e.coverSvc.DeliverArtifact(ctx, strmRoot, "", config.ArtworkModeLocalStrm, strmRelDir, "", targetSubName, rawSub, overwrite, nil, nil)
	for _, w := range warns {
		e.logf("WARN", "subtitle", runID, "%s: 镜像同步字幕到本地 STRM 失败: %s", st.RelDir, w)
	}
	if len(delivered) > 0 {
		e.logf("INFO", "subtitle", runID, "%s: 已镜像同步字幕到本地 STRM 目录 (%s)", st.RelDir, filepath.ToSlash(filepath.Join(destDir, targetSubName)))
	}
	return delivered
}

type ingestedArtifactRecord struct {
	Kind      string
	AssetKey  string
	RelPath   string
	SourceURL string
	CacheFile string
	Provider  string
	Delivered []string
	Data      []byte
}

func filterDeliveredTokens(delivered []string, rel string) []string {
	if len(delivered) == 0 || rel == "" {
		return nil
	}
	out := make([]string, 0, len(delivered))
	for _, token := range delivered {
		if token == rel || token == "cloud:"+rel || token == "metadata:"+rel {
			out = append(out, token)
		}
	}
	return out
}

func (e *Engine) syncIngestedMediaCatalog(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	hist *db.HistoryItem,
	relDir string,
	movie *metadata.Movie,
	nfoXML string,
	hasSub bool,
	localStrmRoot string,
	metadataRoot string,
	arts []ingestedArtifactRecord,
) {
	e.syncIngestedMediaCatalogInternal(ctx, cfg, client, hist, relDir, movie, nfoXML, hasSub, localStrmRoot, metadataRoot, arts, false)
}

func (e *Engine) syncIngestedMediaCatalogInternal(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	hist *db.HistoryItem,
	relDir string,
	movie *metadata.Movie,
	nfoXML string,
	hasSub bool,
	localStrmRoot string,
	metadataRoot string,
	arts []ingestedArtifactRecord,
	avatarsAlreadyEnsured bool,
) {
	if e == nil || e.db == nil || hist == nil || hist.DryRun || hist.ID <= 0 {
		return
	}
	scope := firstNonEmpty(hist.StorageScope, storageInstanceID(cfg, client))
	itemID, err := e.db.MediaItemIDForHistory(ctx, hist.ID, scope)
	if err != nil || itemID <= 0 {
		return
	}
	mi, err := e.db.GetMediaItem(ctx, itemID)
	if err != nil || mi == nil {
		return
	}
	lockedSet := metadata.NormalizeLockedFields(mi.LockedFields)
	isLocked := func(field string, curEmpty bool) bool {
		if curEmpty {
			return false
		}
		return lockedSet[metadata.NormalizeLockedField(field)]
	}

	if movie != nil {
		if v := strings.TrimSpace(movie.Number); v != "" && !isLocked("number", mi.Number == "") {
			mi.Number = v
		}
		if v := strings.TrimSpace(movie.OriginalNumber); v != "" && mi.OriginalNumber == "" {
			mi.OriginalNumber = v
		}
		if v := strings.TrimSpace(movie.Title); v != "" && !isLocked("title", mi.Title == "") {
			mi.Title = v
		}
		if v := strings.TrimSpace(movie.OriginalTitle); v != "" && !isLocked("original_title", mi.OriginalTitle == "") {
			mi.OriginalTitle = v
		}
		if v := strings.TrimSpace(movie.TranslatedTitle); v != "" && !isLocked("translated_title", mi.TranslatedTitle == "") {
			mi.TranslatedTitle = v
		}
		if v := strings.TrimSpace(movie.Summary); v != "" && !isLocked("summary", mi.Summary == "") {
			mi.Summary = v
		}
		if v := strings.TrimSpace(movie.OriginalSummary); v != "" && !isLocked("original_summary", mi.OriginalSummary == "") {
			mi.OriginalSummary = v
		}
		if v := strings.TrimSpace(movie.TranslatedSummary); v != "" && !isLocked("translated_summary", mi.TranslatedSummary == "") {
			mi.TranslatedSummary = v
		}
		if v := strings.TrimSpace(movie.Provider); v != "" {
			mi.Provider = v
		}
		if v := strings.TrimSpace(movie.ID); v != "" {
			mi.ProviderID = v
		}
		if v := strings.TrimSpace(movie.Homepage); v != "" && !isLocked("homepage", mi.Homepage == "") {
			mi.Homepage = v
		}
		if v := strings.TrimSpace(movie.ReleaseDate); v != "" && !isLocked("release_date", mi.ReleaseDate == "") {
			mi.ReleaseDate = v
		}
		if !isLocked("year", mi.Year == 0) && len(mi.ReleaseDate) >= 4 {
			if y, yErr := strconv.Atoi(mi.ReleaseDate[:4]); yErr == nil && y > 0 {
				mi.Year = y
			}
		}
		if movie.Runtime > 0 && !isLocked("runtime", mi.Runtime == 0) {
			mi.Runtime = movie.Runtime
		}
		if v := strings.TrimSpace(movie.Director); v != "" && !isLocked("director", mi.Director == "") {
			mi.Director = v
		}
		if v := strings.TrimSpace(movie.Maker); v != "" && !isLocked("maker", mi.Maker == "") {
			mi.Maker = v
		}
		if v := strings.TrimSpace(movie.Label); v != "" && !isLocked("label", mi.Label == "") {
			mi.Label = v
		}
		if v := strings.TrimSpace(movie.Series); v != "" && !isLocked("series", mi.Series == "") {
			mi.Series = v
		}
		if len(movie.Genres) > 0 && !isLocked("genres", len(mi.Genres) == 0) {
			mi.Genres = metadata.UniqueStrings(movie.Genres)
		}
		if len(movie.Tags) > 0 && !isLocked("tags", len(mi.Tags) == 0) {
			mi.Tags = metadata.UniqueStrings(movie.Tags)
		}
		if len(movie.Actors) > 0 && !isLocked("actors", len(mi.Actors) == 0) {
			mi.Actors = metadata.UniqueStrings(movie.Actors)
		}
		if len(movie.FieldTraces) > 0 {
			if raw, jErr := json.Marshal(movie.FieldTraces); jErr == nil {
				mi.FieldTracesJSON = string(raw)
			}
		}
	}
	if strings.TrimSpace(nfoXML) != "" {
		mi.NFOXML = nfoXML
		mi.NFOUpdatedAt = e.nowFn().Unix()
	}
	if hasSub {
		mi.HasSubtitle = true
	}
	_ = e.db.UpsertMediaItem(ctx, mi)

	if len(mi.Actors) > 0 {
		links := make([]db.MediaActorLink, 0, len(mi.Actors))
		for i, name := range mi.Actors {
			if trimmed := strings.TrimSpace(name); trimmed != "" {
				links = append(links, db.MediaActorLink{Name: trimmed, SortOrder: i + 1})
			}
		}
		if len(links) > 0 {
			_ = e.db.SetMediaActors(ctx, mi.ID, links)
			if !avatarsAlreadyEnsured {
				var hints map[string]string
				if movie != nil {
					hints = movie.ActorAvatars
				}
				_ = e.ensureActorAvatars(ctx, mi.Actors, hints)
			}
		}
	}

	var (
		rootEntriesLoaded bool
		rootEntries       []storage.Entry
		extraLoaded       bool
		extraEntries      []storage.Entry
	)
	findLiveCloudEntry := func(relPath string) (storage.Entry, bool) {
		if client == nil || strings.TrimSpace(hist.TargetDirID) == "" {
			return storage.Entry{}, false
		}
		if !rootEntriesLoaded {
			if list, lErr := client.ListDir(ctx, hist.TargetDirID); lErr == nil {
				rootEntries = list
			}
			rootEntriesLoaded = true
		}
		cleanRel := strings.TrimLeft(strings.ReplaceAll(relPath, `\`, "/"), "/")
		if strings.HasPrefix(strings.ToLower(cleanRel), "extrafanart/") {
			if !extraLoaded {
				for _, e := range rootEntries {
					if e.IsDir && strings.EqualFold(e.Name, "extrafanart") {
						if list, lErr := client.ListDir(ctx, e.ID); lErr == nil {
							extraEntries = list
						}
						break
					}
				}
				extraLoaded = true
			}
			base := path.Base(cleanRel)
			for _, e := range extraEntries {
				if !e.IsDir && e.Name == base {
					return e, true
				}
			}
			return storage.Entry{}, false
		}
		base := path.Base(cleanRel)
		for _, e := range rootEntries {
			if !e.IsDir && e.Name == base {
				return e, true
			}
		}
		return storage.Entry{}, false
	}

	_, supportsLocalHash := client.(storage.OSPathResolver)
	backend := effectiveBackendName(cfg, client)
	syncedSubKeys := make(map[string]bool)

	for _, art := range arts {
		if len(art.Delivered) == 0 || art.Kind == "" || art.RelPath == "" {
			continue
		}
		key := art.AssetKey
		if key == "" {
			key = art.Kind
		}
		var (
			w, h      int
			localPath string
			cloudID   string
			srcURL    = strings.TrimSpace(art.SourceURL)
			size      = int64(len(art.Data))
			mtime     int64
			fp        string
			isCloud   = slices.Contains(art.Delivered, "cloud:"+art.RelPath)
		)
		switch art.Kind {
		case "poster", "thumb", "fanart", "extrafanart":
			if len(art.Data) > 0 {
				if ic, _, dErr := image.DecodeConfig(bytes.NewReader(art.Data)); dErr == nil {
					w, h = ic.Width, ic.Height
				}
			}
		}
		if len(art.Data) > 0 && supportsLocalHash {
			sum := sha256.Sum256(art.Data)
			fp = "sha256:" + hex.EncodeToString(sum[:])
		}
		switch {
		case isCloud:
			localPath = joinDisplayPath(mi.TargetDir, art.RelPath)
			if liveEnt, ok := findLiveCloudEntry(art.RelPath); ok {
				cloudID = liveEnt.ID
				if liveEnt.Size > 0 {
					size = liveEnt.Size
				}
				mtime = liveEnt.Mtime
			} else if isPathBasedBackend(backend) {
				cloudID = localPath
			}
		case slices.Contains(art.Delivered, "metadata:"+art.RelPath) && strings.TrimSpace(metadataRoot) != "":
			osPath := filepath.Join(metadataRoot, filepath.FromSlash(relDir), filepath.FromSlash(art.RelPath))
			localPath = filepath.ToSlash(osPath)
			if stInfo, sErr := os.Stat(osPath); sErr == nil {
				if stInfo.Size() > 0 {
					size = stInfo.Size()
				}
				mtime = stInfo.ModTime().Unix()
			}
			if len(art.Data) > 0 {
				sum := sha256.Sum256(art.Data)
				fp = "sha256:" + hex.EncodeToString(sum[:])
			}
			if art.Kind == "nfo" || srcURL == "" {
				srcURL = "metadata_dir"
			}
		case slices.Contains(art.Delivered, art.RelPath) && strings.TrimSpace(localStrmRoot) != "":
			osPath := filepath.Join(localStrmRoot, filepath.FromSlash(relDir), filepath.FromSlash(art.RelPath))
			localPath = filepath.ToSlash(osPath)
			if stInfo, sErr := os.Stat(osPath); sErr == nil {
				if stInfo.Size() > 0 {
					size = stInfo.Size()
				}
				mtime = stInfo.ModTime().Unix()
			}
			if len(art.Data) > 0 {
				sum := sha256.Sum256(art.Data)
				fp = "sha256:" + hex.EncodeToString(sum[:])
			}
			if art.Kind == "nfo" || srcURL == "" {
				srcURL = "local_strm"
			}
		default:
			continue
		}

		_ = e.db.UpsertMediaAsset(ctx, &db.MediaAsset{
			MediaItemID: mi.ID,
			Kind:        art.Kind,
			AssetKey:    key,
			SourceURL:   srcURL,
			LocalPath:   localPath,
			CloudFileID: cloudID,
			CacheFile:   art.CacheFile,
			Width:       w,
			Height:      h,
			Size:        size,
			Mtime:       mtime,
			Fingerprint: fp,
			Status:      "present",
			Provider:    art.Provider,
		})
		if art.Kind == "subtitle" {
			syncedSubKeys[strings.ToLower(key)] = true
		}

		if isCloud && (art.Kind == "subtitle" || art.Kind == "nfo") {
			baseName := path.Base(art.RelPath)
			fileKey := fmt.Sprintf("item:%d:%s:%s", mi.ID, art.Kind, strings.ToLower(baseName))
			if art.Kind == "subtitle" {
				fileKey = fmt.Sprintf("item:%d:sub:%s", mi.ID, strings.ToLower(baseName))
			}
			_ = e.db.UpsertMediaFile(ctx, &db.MediaFile{
				MediaItemID:   mi.ID,
				FileKey:       fileKey,
				Kind:          art.Kind,
				FileName:      baseName,
				FilePath:      localPath,
				StorageFileID: cloudID,
				Size:          size,
				Mtime:         mtime,
				Fingerprint:   fp,
			})
		}
	}

	// Ensure local subtitles moved alongside the video also have present media_assets rows.
	if files, fErr := e.db.ListMediaFiles(ctx, mi.ID); fErr == nil {
		for _, f := range files {
			if f.Kind != "subtitle" || f.FileName == "" || syncedSubKeys[strings.ToLower(f.FileName)] {
				continue
			}
			_ = e.db.UpsertMediaAsset(ctx, &db.MediaAsset{
				MediaItemID: mi.ID,
				Kind:        "subtitle",
				AssetKey:    f.FileName,
				LocalPath:   f.FilePath,
				CloudFileID: f.StorageFileID,
				Size:        f.Size,
				Mtime:       f.Mtime,
				Fingerprint: f.Fingerprint,
				Status:      "present",
			})
		}
	}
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

// ErrPlanAlreadyApplied indicates an organize plan snapshot was already applied.
var ErrPlanAlreadyApplied = errors.New("该整理计划已执行")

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
		return nil, ErrPlanAlreadyApplied
	case "stale", planStatusSuperseded:
		return nil, ErrPlanStale
	case planStatusDismissed:
		return nil, ErrReviewDismissed
	case planStatusPlanned:
	default:
		return nil, ErrNoValidSnapshot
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

	if snap.Version != planSnapshotVersion || !snap.matchesStorage(cfg, client) ||
		(snap.TaskKind != snapshotTaskOrganize && snap.TaskKind != snapshotTaskReplacement) {
		return nil, markStale()
	}
	if snap.ReviewID != 0 {
		// A queue merge can remove or reroute the original review. Detached
		// previews must also be rejected by the direct plan-ID endpoint.
		review, err := e.db.GetReviewItem(ctx, snap.ReviewID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if review == nil || review.PlanID != planRec.ID || review.SourceKey != planRec.SourceKey || !db.IsNonTerminalReviewStatus(review.Status) {
			return nil, markStale()
		}
	}
	if snap.TaskKind == snapshotTaskReplacement {
		if snap.ReplacementPolicy == nil || snap.ReplacementPlan == nil || snap.ReplacementMediaItemID <= 0 {
			return nil, markStale()
		}
		if changes := replacementPolicyChanges(*snap.ReplacementPolicy, cfg.Replacement); changes != "" {
			return nil, fmt.Errorf("%w，洗版策略已变更（%s），请按当前规则重新预览确认", markStale(), changes)
		}
	}

	catID := firstNonEmpty(snap.ExplicitCategoryID, snap.CategoryID, snap.MediaType, planRec.CategoryID)
	catCfg, catExists := cfg.CategoryByID(catID)
	if !catExists && catID != "" {
		catCfg = synthesizeFallbackCategory(catID, cfg)
	}
	if isUnidentifiedNumberScrape(catCfg, snap.Number, snap.Movie) {
		return nil, errors.New("未识别出日区番号且无刮削结果，请先补充番号/详情页链接，或切换至清洗分类（如日区素人）后再整理")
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
	if snap.TaskKind == snapshotTaskReplacement {
		if snap.TargetDir != snap.ReplacementPlan.Existing.Dir {
			return nil, markStale()
		}
	} else if effMode != config.OrganizeModeInplace && snap.TargetDir != "" {
		if snap.RelDir != "" {
			effTargetDir := joinDisplayPath(effLibDir, snap.RelDir)
			if normalizeDisplaySlash(effTargetDir) != normalizeDisplaySlash(snap.TargetDir) {
				return nil, markStale()
			}
		} else if strings.TrimSpace(snap.ExplicitTargetDir) != "" {
			if normalizeDisplaySlash(effLibDir) != normalizeDisplaySlash(snap.TargetDir) {
				return nil, markStale()
			}
		}
	}
	if snap.RulesHash == "" || computePlanRulesHashWithTargetMode(cfg, catID, snap.ExplicitMode, snap.ExplicitTargetDir, snap.ExplicitTargetDirMode) != snap.RulesHash {
		return nil, markStale()
	}

	if dryRun {
		return &snap, nil
	}

	artMatch, err := e.resolveArticleSubtree(ctx, client, cfg, snap.SourceDir, snap.SourceParentID, snap.SourceID)
	if err != nil {
		return nil, err
	}
	article := artMatch.article
	// An ordinary approval can move just the listed episodes. Downloads and
	// replacements require a complete, unchanged set of files.
	allowArrivals := !artMatch.inSubtree && article == nil && snap.TaskKind == snapshotTaskOrganize
	if err := e.verifySnapshotSource(ctx, client, &snap, reserved, allowArrivals); err != nil {
		if errors.Is(err, ErrPlanStale) {
			return nil, markStale()
		}
		return nil, err
	}
	if artMatch.inSubtree || article != nil {
		minBytes := int64(max(0, cfg.Engine.MinVideoMB)) * 1024 * 1024
		cleanBelowMinSize := minBytes > 0 && strings.EqualFold(strings.TrimSpace(catCfg.Pipeline), config.PipelineClean)
		filtered := snap.Junk[:0]
		for _, jf := range snap.Junk {
			if jf.IsDir || (cleaner.IsVideo(jf.Name) && jf.Size >= minBytes) {
				continue
			}
			if cleanBelowMinSize && jf.Size < minBytes && filepathExtLower(jf.Name) != ".strm" {
				filtered = append(filtered, jf)
				continue
			}
			if isAlwaysProtectedFile(jf.Name) {
				continue
			}
			if cfg.Engine.ProtectUnknownFiles && !isKnownJunkFile(jf, minBytes) {
				continue
			}
			filtered = append(filtered, jf)
		}
		snap.Junk = filtered
		entry := storage.Entry{ID: snap.SourceID, Name: snap.SourceName, IsDir: snap.IsDir}
		inboxID := firstNonEmpty(snap.SourceParentID, artMatch.categoryID)
		item := inboxWorkItem{entry: entry, inboxRef: snap.SourceDir, inboxID: inboxID, article: article}
		if err := e.checkArticleDownload(ctx, client, cfg, item, snap.Files, true); err != nil {
			return nil, err
		}
	}
	return &snap, nil
}

func replacementPolicyChanges(before, after config.ReplacementConfig) string {
	var changes []string
	add := func(name string, oldValue, newValue any) {
		oldJSON, _ := json.Marshal(oldValue)
		newJSON, _ := json.Marshal(newValue)
		if string(oldJSON) != string(newJSON) {
			changes = append(changes, fmt.Sprintf("%s %s → %s", name, oldJSON, newJSON))
		}
	}
	add("启用洗版", before.Enabled, after.Enabled)
	add("自动替换", before.AutoReplace, after.AutoReplace)
	add("优先字幕", before.PreferSubtitle, after.PreferSubtitle)
	add("画质顺序", before.QualityOrder, after.QualityOrder)
	add("最小体积增幅", before.MinSizeGainPct, after.MinSizeGainPct)
	add("回收目录", before.RecycleDir, after.RecycleDir)
	add("保留天数", before.RetentionDays, after.RetentionDays)
	add("白名单", before.WhitelistNumbers, after.WhitelistNumbers)
	add("关联 STRM 源文件", before.LinkStrmOriginal, after.LinkStrmOriginal)
	return strings.Join(changes, "，")
}

func (snap *organizePlanSnapshot) hasSourceIdentity(client storage.Client) bool {
	if client == nil || snap.StorageInstanceID == "" || snap.SourceID == "" || len(snap.Files) == 0 {
		return false
	}
	if _, local := client.(storage.OSPathResolver); local {
		for _, file := range snap.Files {
			if !file.IsDir && !storage.IsContentHash(snap.FileHashes[normalizeSourceID(snap.Backend, file.ID)]) {
				return false
			}
		}
	}
	return true
}

func (snap *organizePlanSnapshot) matchesStorage(cfg config.AppConfig, client storage.Client) bool {
	return snap.hasSourceIdentity(client) && strings.EqualFold(snap.Backend, effectiveBackendName(cfg, client)) &&
		snap.StorageInstanceID == storageInstanceID(cfg, client)
}

func (e *Engine) verifySnapshotSource(ctx context.Context, client storage.Client, snap *organizePlanSnapshot, reserved map[string]struct{}, allowArrivals bool) error {
	liveOK, err := e.verifySnapshotLiveFiles(ctx, client, snap.Backend, snap, reserved, allowArrivals)
	if err != nil && (isStopRunError(err) || isCancelError(ctx, err)) {
		return err
	}
	if !liveOK || err != nil {
		return ErrPlanStale
	}
	for _, f := range snap.Files {
		want := snap.FileHashes[normalizeSourceID(snap.Backend, f.ID)]
		if !storage.IsContentHash(want) {
			continue
		}
		got, err := storage.ComputeFileSHA256(ctx, client, f.ID)
		if err != nil && (isStopRunError(err) || isCancelError(ctx, err)) {
			return err
		}
		if err != nil || got != want {
			return ErrPlanStale
		}
	}
	return nil
}

func (e *Engine) verifySnapshotLiveFiles(
	ctx context.Context,
	client storage.Client,
	backend string,
	snap *organizePlanSnapshot,
	reserved map[string]struct{},
	allowArrivals bool,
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
		if !allowArrivals && len(current) != len(expected) {
			return false, nil
		}
		for _, cur := range current {
			id := normalizeSourceID(backend, cur.ID)
			exp, ok := expected[id]
			if !ok && allowArrivals {
				continue
			}
			if !ok || cur.Name != exp.Name || cur.IsDir != exp.IsDir || cur.Size != exp.Size || cur.Mtime != exp.Mtime {
				return false, nil
			}
			delete(expected, id)
		}
		return len(expected) == 0, nil
	}

	byParent := make(map[string]map[string]storage.Entry)
	isPathBased := isPathBasedBackend(backend)
	var resolvedSourceDir string
	for id, exp := range expected {
		parentID := ""
		if snap.FileParents != nil {
			parentID = strings.TrimSpace(firstNonEmpty(snap.FileParents[id], snap.FileParents[exp.ID]))
		}
		if parentID == "" && isPathBased && strings.HasPrefix(id, "/") {
			parentID = path.Dir(id)
		}
		if parentID == "" {
			parentID = strings.TrimSpace(snap.SourceParentID)
		}
		if parentID == "" && strings.TrimSpace(snap.SourceDir) != "" {
			if resolvedSourceDir == "" {
				resolvedSourceDir, _ = client.ResolveDir(ctx, snap.SourceDir)
			}
			parentID = resolvedSourceDir
		}
		if parentID == "" {
			return false, nil
		}
		if byParent[parentID] == nil {
			byParent[parentID] = make(map[string]storage.Entry)
		}
		byParent[parentID][id] = exp
	}
	// Do not pass reserved dirs to CollectResourceExcluding on parentID: parentID is often an inbox dir
	// (which is in reserved!). ListDir reads direct children without excluding the parent directory itself.
	for parentID, parentExpected := range byParent {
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
		for id, exp := range parentExpected {
			cur, ok := liveByID[id]
			if !ok || cur.Name != exp.Name || cur.IsDir != exp.IsDir || cur.Size != exp.Size || cur.Mtime != exp.Mtime {
				return false, nil
			}
		}
	}
	return true, nil
}

// refreshStaleSnapshotForRescrape attempts to re-verify and refresh a snapshot whose source
// metadata drifted slightly (e.g. mtime update or sibling arrival) while preserving strict
// rejection on deleted/moved sources and mutated local content hashes.
func (e *Engine) refreshStaleSnapshotForRescrape(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	item *db.ReviewItem,
	entry *storage.Entry,
	prior *organizePlanSnapshot,
	sourceParentID *string,
	reserved map[string]struct{},
) error {
	if client == nil || entry == nil || prior == nil {
		return ErrPlanStale
	}
	backend := effectiveBackendName(cfg, client)
	normEntryID := normalizeSourceID(backend, entry.ID)
	if normEntryID == "" {
		return ErrPlanStale
	}

	// Preserve content-hash safety invariant: if any previously hashed file still exists
	// on local storage with different content bytes, refuse to silently adopt the mutation.
	if len(prior.FileHashes) > 0 {
		for _, f := range prior.Files {
			if f.IsDir || strings.TrimSpace(f.ID) == "" {
				continue
			}
			want := prior.FileHashes[normalizeSourceID(prior.Backend, f.ID)]
			if !storage.IsContentHash(want) {
				continue
			}
			got, hErr := storage.ComputeFileSHA256(ctx, client, f.ID)
			if hErr != nil && (isStopRunError(hErr) || isCancelError(ctx, hErr)) {
				return hErr
			}
			if hErr == nil && got != want {
				return ErrPlanStale
			}
		}
	}

	if entry.IsDir {
		parentID := strings.TrimSpace(firstNonEmpty(prior.SourceParentID, *sourceParentID))
		if parentID == "" && isPathBasedBackend(backend) && strings.HasPrefix(normEntryID, "/") && normEntryID != "/" {
			parentID = path.Dir(normEntryID)
		}
		if parentID == "" && item != nil && strings.TrimSpace(item.SourceDir) != "" {
			if resolved, rErr := resolveSourceParent(ctx, client, cfg, item.SourceDir); rErr == nil {
				parentID = strings.TrimSpace(resolved)
			} else if isStopRunError(rErr) || isCancelError(ctx, rErr) {
				return rErr
			} else if isNotFoundError(rErr) {
				return fmt.Errorf("%w: 源目录已不存在或已被移动", ErrPlanStale)
			}
		}
		if parentID != "" {
			siblings, lErr := client.ListDir(ctx, parentID)
			if lErr != nil {
				if isStopRunError(lErr) || isCancelError(ctx, lErr) {
					return lErr
				}
				if isNotFoundError(lErr) {
					return fmt.Errorf("%w: 源目录已不存在或已被移动", ErrPlanStale)
				}
				return ErrPlanStale
			}
			var foundDir *storage.Entry
			for i := range siblings {
				s := siblings[i]
				if normalizeSourceID(backend, s.ID) == normEntryID && s.IsDir && (entry.Name == "" || s.Name == entry.Name) {
					foundDir = &s
					break
				}
			}
			if foundDir == nil {
				return fmt.Errorf("%w: 源目录已不存在或已被移动", ErrPlanStale)
			}
			entry.Size = foundDir.Size
			entry.Mtime = foundDir.Mtime
			entry.PickCode = foundDir.PickCode
			prior.SourceParentID = parentID
			*sourceParentID = parentID
		}

		collectedFiles, collectedParents, collectedRelDirs, cErr := storage.CollectResourceExcludingWithMeta(
			ctx, client, *entry, storage.DefaultMaxCollectDepth, reserved,
		)
		if cErr != nil {
			if isStopRunError(cErr) || isCancelError(ctx, cErr) {
				return cErr
			}
			return fmt.Errorf("%w: 源目录已不存在或无法读取 (%v)", ErrPlanStale, cErr)
		}
		if len(collectedFiles) == 0 {
			return fmt.Errorf("%w: 源目录为空或已不存在", ErrPlanStale)
		}

		fileParents := make(map[string]string, len(collectedFiles))
		for _, f := range collectedFiles {
			if f.IsDir || strings.TrimSpace(f.ID) == "" {
				continue
			}
			normID := normalizeSourceID(backend, f.ID)
			pID := ""
			if collectedParents != nil {
				pID = strings.TrimSpace(firstNonEmpty(collectedParents[f.ID], collectedParents[normID]))
			}
			if pID == "" && isPathBasedBackend(backend) && strings.HasPrefix(normID, "/") {
				pID = path.Dir(normID)
			}
			if pID != "" {
				fileParents[normID] = pID
			}
		}
		var relDirs map[string]string
		if len(collectedRelDirs) > 0 {
			relDirs = make(map[string]string, len(collectedRelDirs))
			for k, v := range collectedRelDirs {
				if v = strings.TrimSpace(v); v != "" {
					relDirs[normalizeSourceID(backend, k)] = v
				}
			}
		}
		prior.Files = collectedFiles
		prior.FileParents = fileParents
		prior.FileRelDirs = relDirs
	} else {
		parentID := ""
		if prior.FileParents != nil {
			parentID = strings.TrimSpace(firstNonEmpty(prior.FileParents[normEntryID], prior.FileParents[entry.ID]))
		}
		if parentID == "" {
			parentID = strings.TrimSpace(firstNonEmpty(prior.SourceParentID, *sourceParentID))
		}
		if parentID == "" && isPathBasedBackend(backend) && strings.HasPrefix(normEntryID, "/") {
			parentID = path.Dir(normEntryID)
		}
		if parentID == "" && item != nil && strings.TrimSpace(item.SourceDir) != "" {
			if resolved, rErr := resolveSourceParent(ctx, client, cfg, item.SourceDir); rErr == nil {
				parentID = strings.TrimSpace(resolved)
			} else if isStopRunError(rErr) || isCancelError(ctx, rErr) {
				return rErr
			} else if isNotFoundError(rErr) {
				return fmt.Errorf("%w: 源文件已不存在或已被移动", ErrPlanStale)
			}
		}
		if parentID == "" {
			return fmt.Errorf("%w: 源文件已不存在或已被移动", ErrPlanStale)
		}

		siblings, lErr := client.ListDir(ctx, parentID)
		if lErr != nil {
			if isStopRunError(lErr) || isCancelError(ctx, lErr) {
				return lErr
			}
			if isNotFoundError(lErr) {
				return fmt.Errorf("%w: 源文件已不存在或已被移动", ErrPlanStale)
			}
			return ErrPlanStale
		}
		liveByID := make(map[string]storage.Entry, len(siblings))
		for _, child := range siblings {
			liveByID[normalizeSourceID(backend, child.ID)] = child
		}
		child, ok := liveByID[normEntryID]
		if !ok || child.IsDir || (entry.Name != "" && child.Name != entry.Name) {
			return fmt.Errorf("%w: 源文件已不存在或已被移动", ErrPlanStale)
		}

		entry.Size = child.Size
		entry.Mtime = child.Mtime
		entry.PickCode = child.PickCode

		newFiles := make([]storage.Entry, 0, max(1, len(prior.Files)))
		newFileParents := make(map[string]string, max(1, len(prior.Files)))
		seen := make(map[string]struct{}, max(1, len(prior.Files)))

		newFiles = append(newFiles, child)
		newFileParents[normEntryID] = parentID
		seen[normEntryID] = struct{}{}

		for _, prev := range prior.Files {
			prevNorm := normalizeSourceID(backend, prev.ID)
			if prevNorm == "" {
				continue
			}
			if _, dup := seen[prevNorm]; dup {
				continue
			}
			if livePeer, exists := liveByID[prevNorm]; exists && !livePeer.IsDir {
				newFiles = append(newFiles, livePeer)
				newFileParents[prevNorm] = parentID
				seen[prevNorm] = struct{}{}
			}
		}

		prior.Files = newFiles
		prior.FileParents = newFileParents
		prior.SourceParentID = parentID
		*sourceParentID = parentID
	}

	if _, local := client.(storage.OSPathResolver); local {
		newHashes := make(map[string]string, len(prior.Files))
		for _, f := range prior.Files {
			if f.IsDir || strings.TrimSpace(f.ID) == "" {
				continue
			}
			normID := normalizeSourceID(backend, f.ID)
			if h := contentHashIfCheap(ctx, client, f.ID); h != "" {
				newHashes[normID] = h
			}
		}
		prior.FileHashes = newHashes
	}
	return nil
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
		SourceHashes:   snap.FileHashes,
		Junk:           slices.Clone(snap.Junk),
		ProtectedFiles: slices.Clone(snap.ProtectedFiles),
		BundledImages:  cover.FilterBundledCandidates(snap.Files),
		Parsed:         parsed,
		Number:         snap.Number,
		Suffix:         snap.Suffix,
		CleanTitle:     snap.CleanTitle,
		Movie:          movieCopy,
		SourceParentID: snap.SourceParentID,
		FileParents:    snap.FileParents,
		FileRelDirs:    snap.FileRelDirs,
		HasLocalSub:    hasSub,
	}
	if len(plan.Moves) > 0 {
		plan.FileSize = sumMovedVideoFileSize(plan.Moves)
		qualitySrc := plan.Moves[0].Source.Name
		for i := range plan.Moves {
			if cleaner.IsVideo(plan.Moves[i].Source.Name) {
				qualitySrc = plan.Moves[i].Source.Name
				break
			}
		}
		plan.Quality = cleaner.ParseQualityFromNames(qualitySrc, snap.SourceName)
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
		return nil, e.busyError(ErrAlreadyRunning)
	}
	defer e.runMu.Unlock()

	planRec, err := e.db.GetOrganizePlan(ctx, planID)
	if err != nil {
		return nil, err
	}
	review, err := e.db.GetReviewItemBySourceKey(ctx, planRec.SourceKey)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if review != nil {
		if strings.EqualFold(review.Status, "dismissed") {
			return nil, ErrReviewDismissed
		}
		if review.PlanID != planID {
			return nil, ErrPlanStale
		}
		if strings.EqualFold(review.Status, "approved") {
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
	var runID int64
	if rec != nil {
		runID = rec.ID
	}
	pacer := e.newTrackedPacer(runCtx, cfg, false, runID)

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
	if hist != nil && hist.Action == "replaced" {
		e.scheduleEmbyPostIngest(cfg, []db.HistoryItem{*hist})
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
		if snap.ExplicitTargetDir != "" {
			libDirID, err = resolveScopedTargetLibID(ctx, client, libRef, pacer, runID, snap.Backend)
		} else {
			libDirID, err = client.ResolveDir(ctx, libRef)
		}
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
	return e.executeIngestWithCover(ctx, cfg, client, pacer, entry, libDirID, sourcePath, snap.SourceName, plan, runID, dryRun, customMsg, reserved, planRec.ID)
}
