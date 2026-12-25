package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"math/rand/v2"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

const (
	remoteInterFetchMin        = 1500 * time.Millisecond
	remoteInterFetchMax        = 3000 * time.Millisecond
	transientCooldown          = 5 * time.Second
	rateLimitCooldown          = 15 * time.Second
	retryBackoffMin            = 3 * time.Second
	retryBackoffMax            = 6 * time.Second
	consecFailSerialThreshold  = 2
	consecFailBreakerThreshold = 5
	consecRiskBreakerThreshold = 3
)

type directURLInvalidator interface {
	InvalidateDirectURL(req storage.DirectURLRequest)
}

func isRemoteCoverCapture(client storage.Client, dlOpts storage.DownloadOptions) bool {
	if strings.TrimSpace(dlOpts.LocalMountPrefix) != "" {
		return false
	}
	if client != nil && strings.EqualFold(strings.TrimSpace(client.BackendName()), config.BackendLocal) {
		return false
	}
	return true
}

func isLocalDownloadSource(src *storage.DownloadSource) bool {
	return src != nil && strings.TrimSpace(src.LocalPath) != ""
}

func invalidateCachedDirectURL(client storage.Client, fileID string) {
	if inv, ok := client.(directURLInvalidator); ok && inv != nil {
		inv.InvalidateDirectURL(storage.DirectURLRequest{FileID: fileID, FilePath: fileID})
	}
}

func sleepContextDuration(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (e *Engine) remoteCaptureJitter(minD, maxD time.Duration) time.Duration {
	if e != nil && e.delayOverride {
		return 0
	}
	if maxD <= minD {
		return max(0, minD)
	}
	return minD + time.Duration(rand.Int64N(int64(maxD-minD)+1))
}

func (e *Engine) remoteCaptureCooldown(d time.Duration) time.Duration {
	if e != nil && e.delayOverride {
		return 0
	}
	return max(0, d)
}

type remoteCaptureGuard struct {
	mu                sync.Mutex
	consecFailures    int
	consecRiskErrors  int
	serialOnly        bool
	breakerOpen       bool
	coolUntil         time.Time
	retriesUsed       int
	maxBatchRetries   int
	transientCooldown time.Duration
	rateLimitCooldown time.Duration
}

func newRemoteCaptureGuard(totalVideos int, transientCD, rateLimitCD time.Duration) *remoteCaptureGuard {
	return &remoteCaptureGuard{
		maxBatchRetries:   min(10, max(2, totalVideos/5)),
		transientCooldown: transientCD,
		rateLimitCooldown: rateLimitCD,
	}
}

func (g *remoteCaptureGuard) isBreakerOpen() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.breakerOpen
}

func (g *remoteCaptureGuard) isSerialOnly() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.serialOnly
}

func (g *remoteCaptureGuard) waitCooldown(ctx context.Context) bool {
	for {
		g.mu.Lock()
		if g.breakerOpen {
			g.mu.Unlock()
			return false
		}
		until := g.coolUntil
		g.mu.Unlock()
		if until.IsZero() {
			return ctx.Err() == nil
		}
		rem := time.Until(until)
		if rem <= 0 {
			return ctx.Err() == nil
		}
		if !sleepContextDuration(ctx, rem) {
			return false
		}
	}
}

func (g *remoteCaptureGuard) recordSuccess() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.consecFailures = 0
	g.consecRiskErrors = 0
	// Keep serialOnly sticky once degraded for stability.
}

func (g *remoteCaptureGuard) recordRateLimit(now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.consecRiskErrors++
	g.consecFailures++
	g.serialOnly = true
	if g.rateLimitCooldown > 0 {
		if target := now.Add(g.rateLimitCooldown); target.After(g.coolUntil) {
			g.coolUntil = target
		}
	}
	if g.consecRiskErrors >= consecRiskBreakerThreshold || g.consecFailures >= consecFailBreakerThreshold {
		g.breakerOpen = true
	}
}

func (g *remoteCaptureGuard) recordTransientFailure(now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.consecFailures++
	if g.consecFailures >= consecFailSerialThreshold {
		g.serialOnly = true
		if g.transientCooldown > 0 {
			if target := now.Add(g.transientCooldown); target.After(g.coolUntil) {
				g.coolUntil = target
			}
		}
	}
	if g.consecFailures >= consecFailBreakerThreshold {
		g.breakerOpen = true
	}
}

func (g *remoteCaptureGuard) tryClaimRetry() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.breakerOpen || g.retriesUsed >= g.maxBatchRetries {
		return false
	}
	g.retriesUsed++
	return true
}

func buildCoverCaptureOptions(coverCfg config.CoverConfig, allowAntiFake, skipProbeIfDurationKnown bool) cover.CaptureOptions {
	if coverCfg.CaptureLowBandwidth {
		offset := float64(coverCfg.CaptureOffsetSec)
		if offset <= 0 {
			offset = 10.0
		} else if offset > 600 {
			offset = 600.0
		}
		return cover.CaptureOptions{
			FixedOffsetSec:           &offset,
			CheckAntiFake:            false,
			SkipProbeIfDurationKnown: true,
		}
	}
	return cover.CaptureOptions{
		CheckAntiFake:            allowAntiFake && coverCfg.AntiFakeEnabled,
		SkipProbeIfDurationKnown: skipProbeIfDurationKnown,
	}
}

func (e *Engine) captureWithSingleTransientRetry(
	ctx context.Context,
	client storage.Client,
	acc storage.FileAccessClient,
	fileID string,
	dlOpts storage.DownloadOptions,
	src *storage.DownloadSource,
	percents []int,
	initialFn func(src *storage.DownloadSource) (*cover.CaptureResult, error),
) (res *cover.CaptureResult, retried bool, stopErr error, err error) {
	res, err = initialFn(src)
	if err == nil && res != nil && res.Image != nil {
		return res, false, nil, nil
	}
	if ctx.Err() != nil || isLocalDownloadSource(src) {
		return res, false, nil, err
	}
	if cover.IsRateLimitCaptureError(err) || !cover.IsTransientCaptureError(err) {
		return res, false, nil, err
	}
	if !sleepContextDuration(ctx, e.remoteCaptureJitter(retryBackoffMin, retryBackoffMax)) {
		return res, false, nil, ctx.Err()
	}
	invalidateCachedDirectURL(client, fileID)
	retrySrc, srcErr := acc.GetDownloadSource(ctx, fileID, dlOpts)
	if srcErr != nil {
		if isStopRunError(srcErr) {
			return res, true, srcErr, srcErr
		}
		return res, true, nil, err
	}
	// Retry uses shallow head-of-file fallback with LargerProbe and no FixedOffsetSec so both
	// low-bandwidth and percentage captures stay shallow and never invoke ffprobe on retry.
	retryRes, retryErr := e.coverSvc.CaptureBestWithOptions(ctx, retrySrc, percents, cover.CaptureOptions{
		CheckAntiFake:            false,
		SkipProbeIfDurationKnown: true,
		LargerProbe:              true,
		ShallowFallbackOnly:      true,
	})
	if retryErr == nil && retryRes != nil && retryRes.Image != nil {
		if retryRes.Probe == nil && res != nil {
			retryRes.Probe = res.Probe
		}
		return retryRes, true, nil, nil
	}
	if retryErr != nil {
		return res, true, nil, retryErr
	}
	return res, true, nil, err
}

func downloadOptsFromConfig(cfg config.AppConfig) storage.DownloadOptions {
	return storage.DownloadOptions{
		Cd2HttpBaseURL:   cfg.Cover.Cd2HttpBaseURL,
		LocalMountPrefix: cfg.Cover.LocalMountPrefix,
	}
}

func categoryCoverSetting(cfg config.AppConfig, mediaType string, isNFO bool) bool {
	norm := strings.ToLower(strings.TrimSpace(mediaType))
	cat, ok := cfg.CategoryByID(norm)
	if !ok {
		if norm == mediaTypeCN {
			if isNFO {
				return cfg.Cover.GenerateNfo
			}
			return cfg.Cover.Enabled
		}
		return false
	}
	switch strings.ToLower(strings.TrimSpace(cat.Pipeline)) {
	case config.PipelineScrape:
		if isNFO {
			if cat.NfoEnabled != nil {
				return *cat.NfoEnabled
			}
			return cfg.Artwork.GenerateNFO
		}
		if cat.CoverEnabled != nil {
			return *cat.CoverEnabled
		}
		return cfg.Artwork.Enabled
	case config.PipelineArchive:
		if isNFO {
			return cat.NfoEnabled != nil && *cat.NfoEnabled
		}
		return cat.CoverEnabled != nil && *cat.CoverEnabled
	default:
		if isNFO {
			if cat.NfoEnabled != nil {
				return *cat.NfoEnabled
			}
			return cfg.Cover.GenerateNfo
		}
		if cat.CoverEnabled != nil {
			return *cat.CoverEnabled
		}
		return cfg.Cover.Enabled
	}
}

func shouldRunCategoryCover(cfg config.AppConfig, mediaType string) bool {
	return categoryCoverSetting(cfg, mediaType, false)
}

func shouldRunCategoryNFO(cfg config.AppConfig, mediaType string) bool {
	return categoryCoverSetting(cfg, mediaType, true)
}

func isScrapeCategory(cfg config.AppConfig, mediaType string) bool {
	if p := strings.ToLower(strings.TrimSpace(cfg.CategoryPipeline(mediaType))); p != "" {
		return p == config.PipelineScrape
	}
	norm := strings.ToLower(strings.TrimSpace(mediaType))
	return norm == mediaTypeJAV || norm == "western"
}

func appendKeptFileIfMissing(kept []string, fileName string) ([]string, bool) {
	trimmed := strings.TrimSpace(fileName)
	if trimmed == "" {
		return kept, false
	}
	for _, existing := range kept {
		if strings.EqualFold(strings.TrimSpace(existing), trimmed) {
			return kept, false
		}
	}
	return append(kept, trimmed), true
}

type movedVideoEntry struct {
	moveIdx    int
	fileID     string
	sourceName string
	targetName string
	subDir     string
	stem       string
}

func videoStem(name string) string {
	ext := filepathExtLower(name)
	if ext != "" && len(name) > len(ext) && strings.EqualFold(name[len(name)-len(ext):], ext) {
		return name[:len(name)-len(ext)]
	}
	return strings.TrimSuffix(name, ext)
}

func collectMovedVideos(plan *resourcePlan, execRes execStorageResult) []movedVideoEntry {
	if plan == nil {
		return nil
	}
	var videos []movedVideoEntry
	for i, m := range plan.Moves {
		if !cleaner.IsVideo(m.TargetName) {
			continue
		}
		var movedID string
		if execRes.MovedFileIDs != nil {
			movedID = execRes.MovedFileIDs[i]
		}
		var fileID string
		if len(videos) == 0 && i == 0 {
			fileID = firstNonEmpty(movedID, execRes.PrimaryFileID, m.Source.ID)
		} else if len(videos) == 0 {
			fileID = firstNonEmpty(movedID, m.Source.ID, execRes.PrimaryFileID)
		} else {
			fileID = firstNonEmpty(movedID, m.Source.ID)
		}
		videos = append(videos, movedVideoEntry{
			moveIdx:    i,
			fileID:     fileID,
			sourceName: m.Source.Name,
			targetName: m.TargetName,
			subDir:     cleanMoveSubDir(m.SubDir),
			stem:       videoStem(m.TargetName),
		})
	}
	return videos
}

func formatMultiVideoNFOTitle(cleanTitle, stem string) string {
	clean := strings.TrimSpace(cleanTitle)
	st := strings.TrimSpace(stem)
	if clean == "" {
		return st
	}
	if st == "" {
		return clean
	}
	if strings.HasPrefix(strings.ToLower(st), strings.ToLower(clean)) {
		return st
	}
	return clean + " " + st
}

func isSharedSeriesSingleVideo(entry storage.Entry, plan *resourcePlan, videos []movedVideoEntry) bool {
	if entry.IsDir || plan == nil || len(videos) != 1 {
		return false
	}
	v := videos[0]
	if v.subDir != "" {
		return false
	}
	stem := strings.TrimSpace(v.stem)
	title := strings.TrimSpace(plan.CleanTitle)
	if stem == "" || title == "" {
		return false
	}
	return normalizeCompactFold(stem) != normalizeCompactFold(title)
}

func (e *Engine) executeIngestWithCover(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	pacer *storage.Pacer,
	entry storage.Entry,
	targetLibID string,
	sourcePath string,
	originalName string,
	plan *resourcePlan,
	runID int64,
	dryRun bool,
	customMsg string,
	reserved map[string]struct{},
	approvedPlanID int64,
) (*db.HistoryItem, error) {
	var (
		bundledImg        image.Image
		coverSource       string
		bundledByVideoIdx map[int]image.Image
	)

	coverEnabled := shouldRunCategoryCover(cfg, plan.MediaType)
	nfoEnabled := shouldRunCategoryNFO(cfg, plan.MediaType)
	isScrape := isScrapeCategory(cfg, plan.MediaType)

	// Extract and validate candidate bundled images BEFORE executeStoragePlan removes source junk files.
	if !isScrape && coverEnabled && !dryRun && cfg.Cover.PreferBundledImage && len(plan.BundledImages) > 0 && e.coverSvc != nil {
		if acc, ok := client.(storage.FileAccessClient); ok && acc != nil {
			dlOpts := downloadOptsFromConfig(cfg)
			decodedCache := make(map[string]image.Image, min(8, len(plan.BundledImages)))
			failedCache := make(map[string]bool)
			loadBundled := func(cand storage.Entry) (image.Image, error) {
				if img, ok := decodedCache[cand.ID]; ok {
					return img, nil
				}
				if failedCache[cand.ID] {
					return nil, nil
				}
				raw, err := acc.DownloadBytes(ctx, cand.ID, cover.MaxCoverBytes, dlOpts)
				if err != nil {
					if isStopRunError(err) {
						return nil, err
					}
					e.logf("DEBUG", "cover", runID, "读取包内图片失败 (%s): %v", cand.Name, err)
					failedCache[cand.ID] = true
					return nil, nil
				}
				img, err := cover.DecodeAndValidateBundled(raw)
				if err != nil {
					e.logf("DEBUG", "cover", runID, "跳过不合格包内图片 (%s): %v", cand.Name, err)
					failedCache[cand.ID] = true
					return nil, nil
				}
				decodedCache[cand.ID] = img
				return img, nil
			}

			limit := min(3, len(plan.BundledImages))
			for _, cand := range plan.BundledImages[:limit] {
				img, stopErr := loadBundled(cand)
				if stopErr != nil {
					return nil, stopErr
				}
				if img != nil {
					bundledImg = img
					coverSource = "bundled"
					e.logf("INFO", "cover", runID, "已复用包内合规图片作封面: %s", cand.Name)
					break
				}
			}

			var plannedVideos []fileMovePlan
			for _, m := range plan.Moves {
				if cleaner.IsVideo(m.TargetName) {
					plannedVideos = append(plannedVideos, m)
				}
			}
			if len(plannedVideos) >= 2 {
				bundledByVideoIdx = make(map[int]image.Image, len(plannedVideos))
				for vi, mv := range plannedVideos {
					targetStem := videoStem(mv.TargetName)
					sourceStem := videoStem(mv.Source.Name)
					for _, cand := range plan.BundledImages {
						imgStem := videoStem(cand.Name)
						if imgStem == "" {
							continue
						}
						if (targetStem != "" && (strings.EqualFold(imgStem, targetStem) || strings.EqualFold(imgStem, targetStem+"-poster"))) ||
							(sourceStem != "" && (strings.EqualFold(imgStem, sourceStem) || strings.EqualFold(imgStem, sourceStem+"-poster"))) {
							img, stopErr := loadBundled(cand)
							if stopErr != nil {
								return nil, stopErr
							}
							if img != nil {
								bundledByVideoIdx[vi] = img
								e.logf("INFO", "cover", runID, "已复用包内同名图片作视频封面: %s -> %s", cand.Name, mv.TargetName)
								break
							}
						}
					}
				}
			}
		}
	}

	var planSnapshotID int64
	// An approval already owns an immutable snapshot. The caller updates its status.
	if !dryRun && e.db != nil && approvedPlanID == 0 {
		backend := effectiveBackendName(cfg, client)
		sourceKey := fmt.Sprintf("%s:%s:%s", backend, plan.MediaType, normalizeSourceID(backend, entry.ID))
		planSnapshotID = e.saveOrganizePlanSnapshot(ctx, runID, sourceKey, "executing", planSnapshotInput{
			Cfg:        cfg,
			Backend:    backend,
			Entry:      entry,
			Plan:       plan,
			SourcePath: sourcePath,
		}, false)
	}

	execRes, err := e.executeStoragePlan(ctx, cfg, client, pacer, entry, targetLibID, plan, runID, reserved)
	// Only the delivery that actually created a file can claim it for rollback.
	ctx = cover.TrackArtifacts(ctx)
	recordActions := func(historyID int64) {
		if e.db != nil && runID > 0 && !dryRun {
			e.recordRunActions(ctx, cfg, client, runID, historyID, execRes.Actions)
		}
	}
	if err != nil {
		e.updateOrganizePlanSnapshotStatus(ctx, planSnapshotID, "failed")
		recordActions(0)
		return nil, err
	}
	e.updateOrganizePlanSnapshotStatus(ctx, planSnapshotID, "applied")

	hist := buildHistoryFromPlan(runID, e.nowFn().Unix(), dryRun, sourcePath, originalName, plan)
	hist.StorageScope = storageInstanceID(cfg, client)
	hist.TargetDirID = execRes.TargetDirID
	hist.PrimaryFileID = execRes.PrimaryFileID
	if customMsg != "" {
		hist.Message = customMsg
	}

	if isScrape {
		if e.db != nil {
			if err := e.db.InsertHistory(context.Background(), hist); err != nil {
				recordActions(0)
				return nil, err
			}
			if !dryRun {
				e.enrichIngestedMediaIdentity(ctx, cfg, client, hist, execRes.Actions, plan.Moves, execRes.MovedFileIDs)
			}
		}
		// Record after asset/STRM delivery (deferred so the fatal-error return path records too).
		defer recordActions(hist.ID)
		if !dryRun && cfg.Strm.Enabled && cfg.Strm.SyncOnIngest {
			e.syncIngestedStrm(ctx, cfg, client, plan, execRes, hist, runID)
		}
		if !dryRun && e.coverSvc != nil {
			cat, ok := cfg.CategoryByID(plan.MediaType)
			if !ok {
				cat = synthesizeFallbackCategory(plan.MediaType, cfg)
			}
			primaryName := ""
			sourceFileNames := make([]string, 0, len(plan.Moves))
			for _, mv := range plan.Moves {
				if primaryName == "" && cleaner.IsVideo(mv.TargetName) {
					primaryName = mv.TargetName
				}
				if mv.Source.Name != "" {
					sourceFileNames = append(sourceFileNames, mv.Source.Name)
				}
			}
			if primaryName == "" && len(plan.Moves) > 0 {
				primaryName = plan.Moves[0].TargetName
			}
			jobState := scrapeJobState{
				HistoryID:        hist.ID,
				TargetDir:        plan.TargetDir,
				RelDir:           plan.RelDir,
				TargetDirID:      execRes.TargetDirID,
				PrimaryFileID:    execRes.PrimaryFileID,
				PrimaryVideoName: primaryName,
				OriginalName:     originalName,
				SourcePath:       hist.SourcePath,
				SourceFileNames:  sourceFileNames,
				CategoryID:       plan.MediaType,
				Number:           plan.Number,
				Suffix:           plan.Suffix,
				Parsed:           plan.Parsed,
				Quality:          plan.Quality,
				HasLocalSub:      plan.HasLocalSub,
				Movie:            plan.Movie,
				CompletedSteps:   map[string]bool{"scrape": plan.Movie != nil, "organize": true},
			}
			var job *db.ScrapeJob
			if e.db != nil {
				tracesRaw, _ := json.Marshal(plan.Traces)
				stateRaw, _ := json.Marshal(jobState)
				job = &db.ScrapeJob{
					JobKey:      fmt.Sprintf("run:%d:%s:%s:%d", runID, plan.MediaType, firstNonEmpty(plan.Number, entry.ID), hist.ID),
					SourceKey:   fmt.Sprintf("%s:%s:%s", effectiveBackendName(cfg, client), plan.MediaType, normalizeSourceID(effectiveBackendName(cfg, client), entry.ID)),
					Number:      plan.Number,
					CategoryID:  plan.MediaType,
					Status:      "running",
					Step:        "assets",
					Attempts:    1,
					MaxAttempts: 3,
					TracesJSON:  string(tracesRaw),
					ResultJSON:  string(stateRaw),
				}
				if jErr := e.db.CreateScrapeJob(ctx, job); jErr != nil {
					job = nil
				}
			}
			if fatalErr := e.executeScrapeAssetDelivery(ctx, cfg, cat, runID, hist, &jobState, job, client, pacer); fatalErr != nil {
				return hist, fatalErr
			}
		}
		return hist, nil
	}

	var (
		posterJPEG        []byte
		fanartJPEG        []byte
		coverDelivered    []string
		nfoDelivered      []string
		nfoBytes          []byte
		singleNFOFileName = "movie.nfo"
		singleNFOAssetKey = "nfo"
		hasPoster         bool
		hasFanart         bool
		coverFatalErr     error
		extraCNArts       []ingestedArtifactRecord
	)

	if (coverEnabled || nfoEnabled) && !dryRun && e.coverSvc != nil {
		coverCfg := effectiveCoverConfigForLocalStrm(cfg)
		strmRelDir := resolveEngineLocalStrmRelDir(cfg, plan.MediaType, plan.TargetDir, plan.RelDir)
		mode := strings.ToLower(strings.TrimSpace(coverCfg.Mode))
		if mode == "" {
			mode = config.CoverModeLocalStrm
		}
		wantLocal := mode == config.CoverModeLocalStrm || mode == config.CoverModeBoth
		hasDestination := !(mode == config.CoverModeLocalStrm && strings.TrimSpace(coverCfg.LocalStrmRoot) == "")

		videos := collectMovedVideos(plan, execRes)
		hasVideoSubDirs := false
		for _, v := range videos {
			if v.subDir != "" {
				hasVideoSubDirs = true
				break
			}
		}

		if len(videos) >= 2 || hasVideoSubDirs {
			// Multi-video or nested-subdir folder: per-video cover extraction, top-level & per-subdir
			// folder poster/fanart, per-video <stem>-poster.jpg, and per-subdir / per-video NFO.
			videoImgs := make([]image.Image, len(videos))
			videoImgSource := make([]string, len(videos))
			videoHasPoster := make([]bool, len(videos))
			videoPosterJPEG := make([][]byte, len(videos))

			if coverEnabled {
				e.logf("INFO", "cover", runID, "开始为 %s 抽取 %d 个视频封面", plan.RelDir, len(videos))
				e.updateStepProgress("cover", fmt.Sprintf("正在抽取封面 (%d 个视频): %s", len(videos), plan.RelDir), 0, len(videos))

				var needCaptureIdxs []int
				for i := range videos {
					if img, ok := bundledByVideoIdx[i]; ok && img != nil {
						videoImgs[i] = img
						videoImgSource[i] = "bundled"
					} else if videos[i].fileID != "" {
						needCaptureIdxs = append(needCaptureIdxs, i)
					}
				}

				if len(needCaptureIdxs) > 0 && cfg.Cover.CaptureEnabled {
					if !e.coverSvc.FFmpegAvailable() {
						e.logf("WARN", "cover", runID, "运行环境未安装 ffmpeg，跳过远程抽帧 (%s)", plan.RelDir)
					} else if acc, ok := client.(storage.FileAccessClient); ok && acc != nil {
						type captureOutcome struct {
							videoIdx int
							res      *cover.CaptureResult
							err      error
						}
						dlOpts := downloadOptsFromConfig(cfg)
						isRemote := isRemoteCoverCapture(client, dlOpts)
						maxCaptureWorkers := 3
						if isRemote {
							maxCaptureWorkers = 2
						}
						totalToCapture := len(needCaptureIdxs)
						totalVideos := len(videos)
						workers := min(maxCaptureWorkers, totalToCapture)

						guard := newRemoteCaptureGuard(
							totalToCapture,
							e.remoteCaptureCooldown(transientCooldown),
							e.remoteCaptureCooldown(rateLimitCooldown),
						)

						captureCtx, captureCancel := context.WithCancel(ctx)
						defer captureCancel()

						outcomes := make([]captureOutcome, totalToCapture)
						var (
							srcMu             sync.Mutex
							serialMu          sync.Mutex
							fatalMu           sync.Mutex
							nextJobIdx        int
							fetchedCount      int
							skippedAfterFetch atomic.Int32
							doneCount         atomic.Int32
							stepDone          atomic.Int32
						)
						stepDone.Store(int32(totalVideos - totalToCapture))

						setFatalErr := func(err error) {
							fatalMu.Lock()
							if coverFatalErr == nil {
								coverFatalErr = err
							}
							fatalMu.Unlock()
							captureCancel()
						}
						hasFatalErr := func() bool {
							fatalMu.Lock()
							defer fatalMu.Unlock()
							return coverFatalErr != nil
						}

						fetchNextJobAndSource := func() (ji int, vi int, v movedVideoEntry, src *storage.DownloadSource, ok bool) {
							srcMu.Lock()
							defer srcMu.Unlock()

							if hasFatalErr() || captureCtx.Err() != nil || guard.isBreakerOpen() {
								return 0, 0, movedVideoEntry{}, nil, false
							}
							if nextJobIdx >= totalToCapture {
								return 0, 0, movedVideoEntry{}, nil, false
							}
							if fetchedCount > 0 && isRemote {
								if !sleepContextDuration(captureCtx, e.remoteCaptureJitter(remoteInterFetchMin, remoteInterFetchMax)) {
									return 0, 0, movedVideoEntry{}, nil, false
								}
								if hasFatalErr() || captureCtx.Err() != nil || guard.isBreakerOpen() {
									return 0, 0, movedVideoEntry{}, nil, false
								}
							}

							ji = nextJobIdx
							nextJobIdx++
							vi = needCaptureIdxs[ji]
							v = videos[vi]
							fetchedCount++

							s, srcErr := acc.GetDownloadSource(captureCtx, v.fileID, dlOpts)
							if srcErr != nil {
								if isStopRunError(srcErr) {
									e.logf("WARN", "cover", runID, "获取视频直链触发中止 (%s/%s): %v", plan.RelDir, v.targetName, srcErr)
									setFatalErr(srcErr)
									return 0, 0, movedVideoEntry{}, nil, false
								}
								if captureCtx.Err() == nil {
									e.logf("WARN", "cover", runID, "获取视频直链失败，跳过抽帧 (%s/%s): %v", plan.RelDir, v.targetName, srcErr)
									if isRemote {
										guard.recordTransientFailure(time.Now())
									}
									outcomes[ji] = captureOutcome{videoIdx: vi, err: srcErr}
									doneCount.Add(1)
									curStep := int(stepDone.Add(1))
									e.updateStepProgress("cover", fmt.Sprintf("已提取封面 (%d/%d): %s", curStep, totalVideos, v.targetName), curStep, totalVideos)
								}
								return ji, vi, v, nil, true
							}
							return ji, vi, v, s, true
						}

						refetchSourceSerialized := func(v movedVideoEntry) (*storage.DownloadSource, error) {
							srcMu.Lock()
							defer srcMu.Unlock()

							if hasFatalErr() || captureCtx.Err() != nil || guard.isBreakerOpen() {
								return nil, captureCtx.Err()
							}
							invalidateCachedDirectURL(client, v.fileID)
							fetchedCount++
							s, srcErr := acc.GetDownloadSource(captureCtx, v.fileID, dlOpts)
							if srcErr != nil && isStopRunError(srcErr) {
								e.logf("WARN", "cover", runID, "获取视频直链触发中止 (%s/%s): %v", plan.RelDir, v.targetName, srcErr)
								setFatalErr(srcErr)
								return nil, srcErr
							}
							return s, srcErr
						}

						runOneJob := func() bool {
							if hasFatalErr() || captureCtx.Err() != nil || guard.isBreakerOpen() {
								return false
							}
							if !guard.waitCooldown(captureCtx) {
								return false
							}

							holdingSerial := false
							defer func() {
								if holdingSerial {
									serialMu.Unlock()
								}
							}()
							if isRemote && guard.isSerialOnly() {
								serialMu.Lock()
								holdingSerial = true
								if hasFatalErr() || captureCtx.Err() != nil || guard.isBreakerOpen() {
									return false
								}
								if !guard.waitCooldown(captureCtx) {
									return false
								}
							}

							ji, vi, v, src, ok := fetchNextJobAndSource()
							if !ok {
								return false
							}
							if src == nil {
								return true
							}

							if guard.isBreakerOpen() || hasFatalErr() || captureCtx.Err() != nil {
								if guard.isBreakerOpen() && !hasFatalErr() && captureCtx.Err() == nil {
									skippedAfterFetch.Add(1)
								}
								return false
							}

							if isRemote && !holdingSerial && guard.isSerialOnly() {
								serialMu.Lock()
								holdingSerial = true
								if hasFatalErr() || captureCtx.Err() != nil || guard.isBreakerOpen() {
									if guard.isBreakerOpen() && !hasFatalErr() && captureCtx.Err() == nil {
										skippedAfterFetch.Add(1)
									}
									return false
								}
								if !guard.waitCooldown(captureCtx) {
									if guard.isBreakerOpen() && !hasFatalErr() && captureCtx.Err() == nil {
										skippedAfterFetch.Add(1)
									}
									return false
								}
							}

							var (
								capRes  *cover.CaptureResult
								capErr  error
								retried bool
							)
							capOpts := buildCoverCaptureOptions(cfg.Cover, vi == 0, vi > 0)
							capRes, capErr = e.coverSvc.CaptureBestWithOptions(captureCtx, src, cfg.Cover.CapturePercents, capOpts)

							if captureCtx.Err() != nil {
								outcomes[ji] = captureOutcome{videoIdx: vi, res: capRes, err: captureCtx.Err()}
								return false
							}

							localSrc := isLocalDownloadSource(src)
							if capRes != nil && capRes.Image != nil {
								guard.recordSuccess()
							} else if capErr != nil {
								switch {
								case cover.IsRateLimitCaptureError(capErr):
									// Never retry immediately on rate limit / HTTP 403 / 429 / 503.
									guard.recordRateLimit(time.Now())
								case cover.IsTransientCaptureError(capErr) && !localSrc:
									guard.recordTransientFailure(time.Now())
									if !guard.isBreakerOpen() && guard.tryClaimRetry() {
										if sleepContextDuration(captureCtx, e.remoteCaptureJitter(retryBackoffMin, retryBackoffMax)) &&
											!guard.isBreakerOpen() && !hasFatalErr() && captureCtx.Err() == nil {
											retrySrc, retrySrcErr := refetchSourceSerialized(v)
											if retrySrcErr == nil && retrySrc != nil && !guard.isBreakerOpen() && captureCtx.Err() == nil {
												retryRes, retryErr := e.coverSvc.CaptureBestWithOptions(captureCtx, retrySrc, cfg.Cover.CapturePercents, cover.CaptureOptions{
													CheckAntiFake:            false,
													SkipProbeIfDurationKnown: true,
													LargerProbe:              true,
													ShallowFallbackOnly:      true,
												})
												if captureCtx.Err() != nil {
													outcomes[ji] = captureOutcome{videoIdx: vi, res: capRes, err: captureCtx.Err()}
													return false
												}
												if retryErr == nil && retryRes != nil && retryRes.Image != nil {
													if retryRes.Probe == nil && capRes != nil {
														retryRes.Probe = capRes.Probe
													}
													capRes, capErr = retryRes, nil
													retried = true
													guard.recordSuccess()
												} else if retryErr != nil {
													capErr = retryErr
													if cover.IsRateLimitCaptureError(retryErr) {
														guard.recordRateLimit(time.Now())
													}
												}
											} else if retrySrcErr != nil && !isStopRunError(retrySrcErr) && captureCtx.Err() == nil {
												e.logf("WARN", "cover", runID, "重试获取视频直链失败 (%s/%s): %v", plan.RelDir, v.targetName, retrySrcErr)
											}
										}
									}
								default:
									if !localSrc {
										guard.recordTransientFailure(time.Now())
									}
								}
							}

							outcomes[ji] = captureOutcome{
								videoIdx: vi,
								res:      capRes,
								err:      capErr,
							}
							done := int(doneCount.Add(1))
							curStep := int(stepDone.Add(1))
							e.updateStepProgress("cover", fmt.Sprintf("已提取封面 (%d/%d): %s", curStep, totalVideos, v.targetName), curStep, totalVideos)
							if capRes != nil && capRes.Image != nil {
								switch {
								case retried:
									e.logf("INFO", "cover", runID, "视频封面重试抽帧完成 (%d/%d) [%.1fs]: %s/%s", done, totalToCapture, capRes.Timestamp, plan.RelDir, joinRelSubDir(v.subDir, v.targetName))
								case cfg.Cover.CaptureLowBandwidth:
									e.logf("INFO", "cover", runID, "视频封面省流抽帧完成 (%d/%d) [%.1fs]: %s/%s", done, totalToCapture, capRes.Timestamp, plan.RelDir, joinRelSubDir(v.subDir, v.targetName))
								default:
									e.logf("INFO", "cover", runID, "视频封面抽帧完成 (%d/%d) [%.1fs]: %s/%s", done, totalToCapture, capRes.Timestamp, plan.RelDir, joinRelSubDir(v.subDir, v.targetName))
								}
							} else {
								e.logf("WARN", "cover", runID, "视频封面抽帧失败 (%d/%d): %s/%s (%v)", done, totalToCapture, plan.RelDir, joinRelSubDir(v.subDir, v.targetName), capErr)
							}
							return true
						}

						var wg sync.WaitGroup
						for w := 0; w < workers; w++ {
							wg.Add(1)
							go func() {
								defer wg.Done()
								for runOneJob() {
								}
							}()
						}
						wg.Wait()

						if coverFatalErr == nil && ctx.Err() != nil {
							coverFatalErr = ctx.Err()
						}
						if coverFatalErr == nil && ctx.Err() == nil && guard.isBreakerOpen() {
							remaining := (totalToCapture - nextJobIdx) + int(skippedAfterFetch.Load())
							if remaining > 0 {
								e.logf("WARN", "cover", runID, "连续触发远端抽帧限流或超时，为保护网盘风控已暂停剩余 %d 个视频抽帧，其余视频将复用目录主封面", remaining)
							}
						}
						for _, out := range outcomes {
							if out.res == nil {
								continue
							}
							if out.videoIdx == 0 {
								mergeProbeIntoHistory(hist, plan.Quality, out.res.Probe)
								if reason := trimNonEmpty(out.res.SuspectReason); reason != "" {
									hist.SuspectReason = reason
									e.logf("WARN", "cover", runID, "防假片检测发现异常 (%s): %s", plan.RelDir, reason)
								}
							}
							if out.res.Image != nil {
								videoImgs[out.videoIdx] = out.res.Image
								videoImgSource[out.videoIdx] = "ffmpeg"
							}
						}
					}
				}

				folderImg := bundledImg
				folderImgFromVideoIdx := -1
				if folderImg == nil {
					for i, img := range videoImgs {
						if img != nil {
							folderImg = img
							folderImgFromVideoIdx = i
							if coverSource == "" {
								coverSource = videoImgSource[i]
							}
							break
						}
					}
				}

				// Deliver top-level folder cover (poster.jpg + optional fanart.jpg).
				if folderImg != nil && coverFatalErr == nil {
					e.updateStepProgress("cover", fmt.Sprintf("正在写入封面文件: %s", plan.RelDir), 0, len(videos))
					var renderErr error
					posterJPEG, fanartJPEG, renderErr = cover.RenderCovers(folderImg, cfg.Cover.GenerateFanart)
					if renderErr != nil {
						e.logf("WARN", "cover", runID, "封面渲染失败 (%s): %v", plan.RelDir, renderErr)
					} else {
						delivered, warnings, deliverErr := e.coverSvc.DeliverWithError(ctx, coverCfg, strmRelDir, execRes.TargetDirID, posterJPEG, fanartJPEG, client, pacer)
						coverDelivered = delivered
						for _, w := range warnings {
							e.logf("WARN", "cover", runID, "%s: %s", plan.RelDir, w)
						}
						if len(delivered) > 0 {
							e.logf("INFO", "cover", runID, "封面已输出 (%s): %s", strings.Join(delivered, ", "), plan.RelDir)
						}
						hasPoster = slices.Contains(delivered, "poster.jpg") || slices.Contains(delivered, "cloud:poster.jpg")
						hasFanart = slices.Contains(delivered, "fanart.jpg") || slices.Contains(delivered, "cloud:fanart.jpg")
						if slices.Contains(delivered, "cloud:poster.jpg") {
							hist.KeptFiles, _ = appendKeptFileIfMissing(hist.KeptFiles, "poster.jpg")
						}
						if slices.Contains(delivered, "cloud:fanart.jpg") {
							hist.KeptFiles, _ = appendKeptFileIfMissing(hist.KeptFiles, "fanart.jpg")
						}
						if deliverErr != nil {
							coverFatalErr = deliverErr
						}
					}
				}

				// Pre-render each video's poster bytes (reusing top-level posterJPEG when matching).
				for i := range videos {
					if videoImgs[i] != nil {
						if i == folderImgFromVideoIdx && len(posterJPEG) > 0 {
							videoPosterJPEG[i] = posterJPEG
						} else {
							pBytes, _, renderErr := cover.RenderCovers(videoImgs[i], false)
							if renderErr != nil {
								e.logf("WARN", "cover", runID, "视频封面渲染失败，回退目录封面 (%s/%s): %v", plan.RelDir, videos[i].targetName, renderErr)
								videoPosterJPEG[i] = posterJPEG
							} else {
								videoPosterJPEG[i] = pBytes
							}
						}
					} else {
						videoPosterJPEG[i] = posterJPEG
					}
				}
			}

			// Group videos by target SubDir ("" for root, or "温泉旅行", "睡衣特辑", etc.).
			var subDirOrder []string
			idxsBySubDir := make(map[string][]int)
			for i, v := range videos {
				if _, exists := idxsBySubDir[v.subDir]; !exists {
					subDirOrder = append(subDirOrder, v.subDir)
				}
				idxsBySubDir[v.subDir] = append(idxsBySubDir[v.subDir], i)
			}

			subDirHasPoster := make(map[string]bool, len(subDirOrder))
			subDirHasFanart := make(map[string]bool, len(subDirOrder))
			subDirHasPoster[""] = hasPoster
			subDirHasFanart[""] = hasFanart

			resolveSubTargets := func(sub string) (subStrmRel, subCloudDirID, subTitle string) {
				subStrmRel = joinRelSubDir(strmRelDir, sub)
				subCloudDirID = execRes.TargetDirID
				if sub != "" && execRes.TargetSubDirIDs != nil {
					if id := strings.TrimSpace(execRes.TargetSubDirIDs[sub]); id != "" {
						subCloudDirID = id
					}
				}
				subTitle = plan.CleanTitle
				if sub != "" {
					subTitle = path.Base(sub)
				}
				return subStrmRel, subCloudDirID, subTitle
			}

			// Deliver per-SubDir folder covers (poster.jpg + optional fanart.jpg) when nested SubDirs exist.
			if coverEnabled && coverFatalErr == nil && hasDestination && hasVideoSubDirs {
				for _, sub := range subDirOrder {
					if sub == "" {
						continue
					}
					idxs := idxsBySubDir[sub]
					subStrmRel, subCloudDirID, _ := resolveSubTargets(sub)
					var subPoster, subFanart []byte
					var subImg image.Image
					var subSrc string
					for _, vi := range idxs {
						if videoImgs[vi] != nil {
							subImg = videoImgs[vi]
							subSrc = videoImgSource[vi]
							break
						}
					}
					if subImg != nil {
						pBytes, fBytes, rErr := cover.RenderCovers(subImg, cfg.Cover.GenerateFanart)
						if rErr == nil {
							subPoster, subFanart = pBytes, fBytes
						}
					}
					if len(subPoster) == 0 {
						subPoster = posterJPEG
						subFanart = fanartJPEG
						subSrc = coverSource
					}
					if len(subPoster) == 0 {
						continue
					}
					sDel, sWarns, sFatalErr := e.coverSvc.DeliverWithError(ctx, coverCfg, subStrmRel, subCloudDirID, subPoster, subFanart, client, pacer)
					for _, w := range sWarns {
						e.logf("WARN", "cover", runID, "%s/%s: %s", plan.RelDir, sub, w)
					}
					subDirHasPoster[sub] = slices.Contains(sDel, "poster.jpg") || slices.Contains(sDel, "cloud:poster.jpg")
					subDirHasFanart[sub] = slices.Contains(sDel, "fanart.jpg") || slices.Contains(sDel, "cloud:fanart.jpg")
					if slices.Contains(sDel, "cloud:poster.jpg") {
						hist.KeptFiles, _ = appendKeptFileIfMissing(hist.KeptFiles, joinRelSubDir(sub, "poster.jpg"))
					}
					if slices.Contains(sDel, "cloud:fanart.jpg") {
						hist.KeptFiles, _ = appendKeptFileIfMissing(hist.KeptFiles, joinRelSubDir(sub, "fanart.jpg"))
					}
					if pTok := filterDeliveredTokens(sDel, "poster.jpg"); len(pTok) > 0 {
						extraCNArts = append(extraCNArts, ingestedArtifactRecord{
							Kind:      "poster",
							AssetKey:  "poster:" + joinRelSubDir(sub, "poster.jpg"),
							RelPath:   joinRelSubDir(sub, "poster.jpg"),
							Provider:  subSrc,
							Delivered: pTok,
							Data:      subPoster,
						})
					}
					if fTok := filterDeliveredTokens(sDel, "fanart.jpg"); len(fTok) > 0 {
						extraCNArts = append(extraCNArts, ingestedArtifactRecord{
							Kind:      "fanart",
							AssetKey:  "fanart:" + joinRelSubDir(sub, "fanart.jpg"),
							RelPath:   joinRelSubDir(sub, "fanart.jpg"),
							Provider:  subSrc,
							Delivered: fTok,
							Data:      subFanart,
						})
					}
					if sFatalErr != nil {
						coverFatalErr = sFatalErr
						break
					}
				}
			}

			// Deliver per-video <stem>-poster.jpg into each video's exact SubDir.
			if coverEnabled && coverFatalErr == nil && hasDestination {
				writtenCount := 0
				for _, sub := range subDirOrder {
					idxs := idxsBySubDir[sub]
					subStrmRel, subCloudDirID, _ := resolveSubTargets(sub)
					for _, i := range idxs {
						v := videos[i]
						if v.stem == "" {
							continue
						}
						vidPosterJPEG := videoPosterJPEG[i]
						if len(vidPosterJPEG) == 0 {
							continue
						}
						posterName := v.stem + "-poster.jpg"
						// Single-video subdir: reuse posterJPEG locally only (no redundant cloud upload alongside poster.jpg).
						if sub != "" && len(idxs) == 1 {
							if wantLocal && strings.TrimSpace(coverCfg.LocalStrmRoot) != "" {
								localOnlyCfg := coverCfg
								localOnlyCfg.Mode = config.CoverModeLocalStrm
								vDelivered, vWarns, _ := e.coverSvc.DeliverNamedPosterWithError(ctx, localOnlyCfg, subStrmRel, subCloudDirID, posterName, vidPosterJPEG, nil, nil)
								for _, w := range vWarns {
									e.logf("WARN", "cover", runID, "%s/%s: %s", plan.RelDir, sub, w)
								}
								if slices.Contains(vDelivered, posterName) {
									videoHasPoster[i] = true
								}
								if vTok := filterDeliveredTokens(vDelivered, posterName); len(vTok) > 0 {
									relPoster := joinRelSubDir(sub, posterName)
									extraCNArts = append(extraCNArts, ingestedArtifactRecord{
										Kind:      "poster",
										AssetKey:  "poster:" + joinRelSubDir(sub, v.stem),
										RelPath:   relPoster,
										Provider:  firstNonEmpty(videoImgSource[i], coverSource),
										Delivered: vTok,
										Data:      vidPosterJPEG,
									})
								}
							}
							continue
						}
						writtenCount++
						e.updateStepProgress("cover", fmt.Sprintf("正在写入封面文件 (%d/%d): %s", writtenCount, len(videos), posterName), writtenCount, len(videos))
						vDelivered, vWarns, vFatalErr := e.coverSvc.DeliverNamedPosterWithError(ctx, coverCfg, subStrmRel, subCloudDirID, posterName, vidPosterJPEG, client, pacer)
						for _, w := range vWarns {
							e.logf("WARN", "cover", runID, "%s: %s", joinRelSubDir(plan.RelDir, sub), w)
						}
						if slices.Contains(vDelivered, posterName) || slices.Contains(vDelivered, "cloud:"+posterName) {
							videoHasPoster[i] = true
						}
						if slices.Contains(vDelivered, "cloud:"+posterName) {
							hist.KeptFiles, _ = appendKeptFileIfMissing(hist.KeptFiles, joinRelSubDir(sub, posterName))
						}
						if vTok := filterDeliveredTokens(vDelivered, posterName); len(vTok) > 0 {
							relPoster := joinRelSubDir(sub, posterName)
							extraCNArts = append(extraCNArts, ingestedArtifactRecord{
								Kind:      "poster",
								AssetKey:  "poster:" + joinRelSubDir(sub, v.stem),
								RelPath:   relPoster,
								Provider:  firstNonEmpty(videoImgSource[i], coverSource),
								Delivered: vTok,
								Data:      vidPosterJPEG,
							})
						}
						if vFatalErr != nil {
							coverFatalErr = vFatalErr
							break
						}
					}
					if coverFatalErr != nil {
						break
					}
				}
			}

			// Generate NFOs into each SubDir: multi-video dir -> <stem>.nfo; single-video nested subdir -> configured NFO filename.
			if nfoEnabled && coverFatalErr == nil {
				if !hasDestination {
					e.logf("WARN", "nfo", runID, "未设置本地 STRM 封面目录，跳过写入本地视频 NFO (%s)", plan.RelDir)
				} else {
					nfoStep := 0
					for _, sub := range subDirOrder {
						idxs := idxsBySubDir[sub]
						subStrmRel, subCloudDirID, subTitle := resolveSubTargets(sub)
						if sub != "" && len(idxs) == 1 {
							nfoStep++
							v := videos[idxs[0]]
							subNFOFileName := config.ResolveNFOFileName(cfg.Artwork.NFOFileMode, v.targetName, v.stem)
							e.updateStepProgress("cover", fmt.Sprintf("正在写入 NFO 文件 (%d/%d): %s/%s", nfoStep, len(videos), sub, subNFOFileName), nfoStep, len(videos))
							vNFODel, vNFOBytes, vNFOErr := e.deliverCNNamedNFODetailed(
								ctx, runID, cfg, hist,
								subNFOFileName, v.sourceName, originalName, subTitle,
								subStrmRel, subCloudDirID,
								subDirHasPoster[sub], "poster.jpg", subDirHasFanart[sub],
								client, pacer,
							)
							if slices.Contains(vNFODel, "cloud:"+subNFOFileName) {
								hist.KeptFiles, _ = appendKeptFileIfMissing(hist.KeptFiles, joinRelSubDir(sub, subNFOFileName))
							}
							if nTok := filterDeliveredTokens(vNFODel, subNFOFileName); len(nTok) > 0 {
								relNFO := joinRelSubDir(sub, subNFOFileName)
								extraCNArts = append(extraCNArts, ingestedArtifactRecord{
									Kind:      "nfo",
									AssetKey:  "nfo:" + relNFO,
									RelPath:   relNFO,
									Delivered: nTok,
									Data:      vNFOBytes,
								})
								if len(nfoBytes) == 0 {
									nfoBytes = vNFOBytes
								}
							}
							if vNFOErr != nil {
								coverFatalErr = vNFOErr
								break
							}
							continue
						}

						for _, i := range idxs {
							v := videos[i]
							if v.stem == "" {
								continue
							}
							nfoStep++
							nfoName := v.stem + ".nfo"
							posterName := v.stem + "-poster.jpg"
							nfoTitle := formatMultiVideoNFOTitle(subTitle, v.stem)
							e.updateStepProgress("cover", fmt.Sprintf("正在写入 NFO 文件 (%d/%d): %s", nfoStep, len(videos), nfoName), nfoStep, len(videos))
							vNFODel, vNFOBytes, vNFOErr := e.deliverCNNamedNFODetailed(
								ctx, runID, cfg, hist,
								nfoName, v.sourceName, originalName, nfoTitle,
								subStrmRel, subCloudDirID,
								videoHasPoster[i], posterName, subDirHasFanart[sub],
								client, pacer,
							)
							if sub != "" && slices.Contains(vNFODel, "cloud:"+nfoName) {
								hist.KeptFiles, _ = appendKeptFileIfMissing(hist.KeptFiles, joinRelSubDir(sub, nfoName))
							}
							if nTok := filterDeliveredTokens(vNFODel, nfoName); len(nTok) > 0 {
								relNFO := joinRelSubDir(sub, nfoName)
								extraCNArts = append(extraCNArts, ingestedArtifactRecord{
									Kind:      "nfo",
									AssetKey:  "nfo:" + joinRelSubDir(sub, v.stem),
									RelPath:   relNFO,
									Delivered: nTok,
									Data:      vNFOBytes,
								})
								if len(nfoBytes) == 0 {
									nfoBytes = vNFOBytes
								}
							}
							if vNFOErr != nil {
								coverFatalErr = vNFOErr
								break
							}
						}
						if coverFatalErr != nil {
							break
						}
					}
				}
			}
		} else {
			// Single-video folder (or zero-video fallback): keep existing poster.jpg + optional fanart.jpg + movie.nfo behavior,
			// and also write local <stem>-poster.jpg reusing posterJPEG when mode writes locally.
			chosenImg := bundledImg
			primaryFileID := execRes.PrimaryFileID
			if len(videos) == 1 && videos[0].fileID != "" {
				primaryFileID = videos[0].fileID
			}
			if acc, ok := client.(storage.FileAccessClient); ok && acc != nil && primaryFileID != "" {
				if coverEnabled && chosenImg == nil && cfg.Cover.CaptureEnabled {
					if e.coverSvc.FFmpegAvailable() {
						totalVids := max(1, len(videos))
						targetLabel := plan.RelDir
						if len(videos) == 1 && videos[0].targetName != "" {
							targetLabel = videos[0].targetName
						}
						e.updateStepProgress("cover", fmt.Sprintf("正在抽取封面 (%d 个视频): %s", totalVids, plan.RelDir), 0, totalVids)
						dlOpts := downloadOptsFromConfig(cfg)
						src, srcErr := acc.GetDownloadSource(ctx, primaryFileID, dlOpts)
						if srcErr != nil {
							if isStopRunError(srcErr) {
								coverFatalErr = srcErr
							}
							e.logf("WARN", "cover", runID, "获取视频直链失败，跳过自动抽帧 (%s): %v", plan.RelDir, srcErr)
						} else {
							capOpts := buildCoverCaptureOptions(cfg.Cover, true, false)
							capRes, retried, retryStopErr, capErr := e.captureWithSingleTransientRetry(
								ctx, client, acc, primaryFileID, dlOpts, src, cfg.Cover.CapturePercents,
								func(s *storage.DownloadSource) (*cover.CaptureResult, error) {
									return e.coverSvc.CaptureBestWithOptions(ctx, s, cfg.Cover.CapturePercents, capOpts)
								},
							)
							if retryStopErr != nil {
								coverFatalErr = retryStopErr
							}
							e.updateStepProgress("cover", fmt.Sprintf("已提取封面 (1/%d): %s", totalVids, targetLabel), 1, totalVids)
							if capRes != nil {
								mergeProbeIntoHistory(hist, plan.Quality, capRes.Probe)
								if reason := trimNonEmpty(capRes.SuspectReason); reason != "" {
									hist.SuspectReason = reason
									e.logf("WARN", "cover", runID, "防假片检测发现异常 (%s): %s", plan.RelDir, reason)
								}
								if capRes.Image != nil {
									chosenImg = capRes.Image
									coverSource = "ffmpeg"
									switch {
									case cfg.Cover.CaptureLowBandwidth && retried:
										e.logf("INFO", "cover", runID, "远程省流抽帧重试完成 (%.1fs): %s", capRes.Timestamp, plan.RelDir)
									case cfg.Cover.CaptureLowBandwidth:
										e.logf("INFO", "cover", runID, "远程省流抽帧完成 (%.1fs): %s", capRes.Timestamp, plan.RelDir)
									case retried:
										e.logf("INFO", "cover", runID, "远程抽帧重试择优完成 (%.1fs): %s", capRes.Timestamp, plan.RelDir)
									default:
										e.logf("INFO", "cover", runID, "远程抽帧择优完成 (%.1fs): %s", capRes.Timestamp, plan.RelDir)
									}
								}
							}
							if capErr != nil {
								e.logf("WARN", "cover", runID, "ffmpeg 远程抽帧失败 (%s): %v", plan.RelDir, capErr)
							}
						}
					} else {
						e.logf("WARN", "cover", runID, "运行环境未安装 ffmpeg，跳过远程抽帧 (%s)", plan.RelDir)
					}
				} else if coverEnabled && chosenImg != nil && !isCloudStorageBackend(cfg, client) {
					// Reused bundled image on local storage; enrich quality metadata via local ffprobe if available.
					// Skip unconditional remote download-ticket + ffprobe on cloud backends (115/cd2) to avoid API probe storms.
					if src, srcErr := acc.GetDownloadSource(ctx, primaryFileID, downloadOptsFromConfig(cfg)); srcErr == nil {
						if probe, pErr := e.coverSvc.ProbeMediaInfo(ctx, src); pErr == nil && probe != nil {
							mergeProbeIntoHistory(hist, plan.Quality, probe)
						}
					} else if isStopRunError(srcErr) {
						coverFatalErr = srcErr
					}
				}
			}

			// Deliver cover image FIRST so movie.nfo reflects actual cover delivery and cloud sidecars are recorded in KeptFiles.
			if coverEnabled && chosenImg != nil && coverFatalErr == nil {
				e.updateStepProgress("cover", fmt.Sprintf("正在写入封面文件: %s", plan.RelDir), 1, max(1, len(videos)))
				var renderErr error
				posterJPEG, fanartJPEG, renderErr = cover.RenderCovers(chosenImg, cfg.Cover.GenerateFanart)
				if renderErr != nil {
					e.logf("WARN", "cover", runID, "封面渲染失败 (%s): %v", plan.RelDir, renderErr)
				} else {
					delivered, warnings, deliverErr := e.coverSvc.DeliverWithError(ctx, coverCfg, strmRelDir, execRes.TargetDirID, posterJPEG, fanartJPEG, client, pacer)
					coverDelivered = delivered
					for _, w := range warnings {
						e.logf("WARN", "cover", runID, "%s: %s", plan.RelDir, w)
					}
					if len(delivered) > 0 {
						e.logf("INFO", "cover", runID, "封面已输出 (%s): %s", strings.Join(delivered, ", "), plan.RelDir)
					}
					hasPoster = slices.Contains(delivered, "poster.jpg") || slices.Contains(delivered, "cloud:poster.jpg")
					hasFanart = slices.Contains(delivered, "fanart.jpg") || slices.Contains(delivered, "cloud:fanart.jpg")
					if slices.Contains(delivered, "cloud:poster.jpg") {
						hist.KeptFiles, _ = appendKeptFileIfMissing(hist.KeptFiles, "poster.jpg")
					}
					if slices.Contains(delivered, "cloud:fanart.jpg") {
						hist.KeptFiles, _ = appendKeptFileIfMissing(hist.KeptFiles, "fanart.jpg")
					}
					if deliverErr != nil {
						coverFatalErr = deliverErr
					}
				}
			}

			// For single videos landing into a shared series directory (e.g. /cn/Series/86.mp4),
			// deliver per-video <stem>-poster.jpg according to coverCfg (local + cloud) and write
			// <stem>.nfo so each episode keeps its own artwork and metadata without overwriting others.
			// For regular standalone single videos, keep existing local-only <stem>-poster.jpg and movie.nfo.
			sharedSeriesSingle := isSharedSeriesSingleVideo(entry, plan, videos)
			dedicatedPosterName := ""
			hasDedicatedPoster := false
			if coverEnabled && coverFatalErr == nil && len(posterJPEG) > 0 && len(videos) == 1 && videos[0].stem != "" {
				posterName := videos[0].stem + "-poster.jpg"
				if sharedSeriesSingle {
					if hasDestination {
						vDelivered, vWarns, vFatalErr := e.coverSvc.DeliverNamedPosterWithError(ctx, coverCfg, strmRelDir, execRes.TargetDirID, posterName, posterJPEG, client, pacer)
						for _, w := range vWarns {
							e.logf("WARN", "cover", runID, "%s: %s", plan.RelDir, w)
						}
						if slices.Contains(vDelivered, posterName) || slices.Contains(vDelivered, "cloud:"+posterName) {
							dedicatedPosterName = posterName
							hasDedicatedPoster = true
						}
						if slices.Contains(vDelivered, "cloud:"+posterName) {
							hist.KeptFiles, _ = appendKeptFileIfMissing(hist.KeptFiles, posterName)
						}
						if vTok := filterDeliveredTokens(vDelivered, posterName); len(vTok) > 0 {
							extraCNArts = append(extraCNArts, ingestedArtifactRecord{
								Kind:      "poster",
								AssetKey:  "poster:" + videos[0].stem,
								RelPath:   posterName,
								Provider:  coverSource,
								Delivered: vTok,
								Data:      posterJPEG,
							})
						}
						if vFatalErr != nil {
							coverFatalErr = vFatalErr
						}
					}
				} else if wantLocal && strings.TrimSpace(coverCfg.LocalStrmRoot) != "" {
					localOnlyCfg := coverCfg
					localOnlyCfg.Mode = config.CoverModeLocalStrm
					vDelivered, vWarns, _ := e.coverSvc.DeliverNamedPosterWithError(ctx, localOnlyCfg, strmRelDir, execRes.TargetDirID, posterName, posterJPEG, nil, nil)
					for _, w := range vWarns {
						e.logf("WARN", "cover", runID, "%s: %s", plan.RelDir, w)
					}
					if vTok := filterDeliveredTokens(vDelivered, posterName); len(vTok) > 0 {
						extraCNArts = append(extraCNArts, ingestedArtifactRecord{
							Kind:      "poster",
							AssetKey:  "poster:" + videos[0].stem,
							RelPath:   posterName,
							Provider:  coverSource,
							Delivered: vTok,
							Data:      posterJPEG,
						})
					}
				}
			}

			primaryVideoName := ""
			if len(videos) == 1 {
				primaryVideoName = videos[0].targetName
			}
			singleNFOFileName = config.ResolveNFOFileName(cfg.Artwork.NFOFileMode, primaryVideoName, "")
			nfoTitle := plan.CleanTitle
			nfoHasPoster := hasPoster
			nfoPosterRef := ""
			if sharedSeriesSingle {
				singleNFOFileName = videos[0].stem + ".nfo"
				singleNFOAssetKey = "nfo:" + videos[0].stem
				nfoTitle = formatMultiVideoNFOTitle(plan.CleanTitle, videos[0].stem)
				if hasDedicatedPoster && dedicatedPosterName != "" {
					nfoHasPoster = true
					nfoPosterRef = dedicatedPosterName
				} else if hasPoster {
					nfoHasPoster = true
					nfoPosterRef = "poster.jpg"
				}
			}
			if nfoEnabled && coverFatalErr == nil {
				e.updateStepProgress("cover", fmt.Sprintf("正在写入 NFO 文件: %s", plan.RelDir), 1, max(1, len(videos)))
				nfoDelivered, nfoBytes, coverFatalErr = e.deliverCNNamedNFODetailed(
					ctx, runID, cfg, hist,
					singleNFOFileName, originalName, "", nfoTitle,
					strmRelDir, execRes.TargetDirID,
					nfoHasPoster, nfoPosterRef, hasFanart,
					client, pacer,
				)
			}
		}
	}

	if e.db != nil {
		if err := e.db.InsertHistory(context.Background(), hist); err != nil {
			recordActions(0)
			return nil, err
		}
		if !dryRun {
			e.enrichIngestedMediaIdentity(ctx, cfg, client, hist, execRes.Actions, plan.Moves, execRes.MovedFileIDs)
			if cfg.Strm.Enabled && cfg.Strm.SyncOnIngest {
				e.syncIngestedStrm(ctx, cfg, client, plan, execRes, hist, runID)
			}
		}
		recordActions(hist.ID)
	} else if !dryRun && cfg.Strm.Enabled && cfg.Strm.SyncOnIngest {
		e.syncIngestedStrm(ctx, cfg, client, plan, execRes, hist, runID)
	}

	if coverEnabled && !dryRun && e.coverSvc != nil && len(posterJPEG) > 0 {
		coverFile, cacheErr := e.coverSvc.SaveCache(hist.ID, posterJPEG, fanartJPEG)
		if cacheErr != nil {
			e.logf("WARN", "cover", runID, "封面本地缓存保存失败 (%s): %v", plan.RelDir, cacheErr)
		} else {
			hist.CoverFile = coverFile
			hist.CoverSource = coverSource
			if e.db != nil && hist.ID > 0 {
				if updErr := e.db.UpdateHistoryCover(context.Background(), hist.ID, coverFile, coverSource); updErr != nil {
					e.logf("WARN", "cover", runID, "更新封面记录失败 (%s): %v", plan.RelDir, updErr)
				}
			}
		}
	}

	if !dryRun && hist.ID > 0 {
		var cnArts []ingestedArtifactRecord
		if pTok := filterDeliveredTokens(coverDelivered, "poster.jpg"); len(pTok) > 0 {
			cnArts = append(cnArts, ingestedArtifactRecord{
				Kind:      "poster",
				AssetKey:  "poster",
				RelPath:   "poster.jpg",
				CacheFile: hist.CoverFile,
				Provider:  coverSource,
				Delivered: pTok,
				Data:      posterJPEG,
			})
		}
		if fTok := filterDeliveredTokens(coverDelivered, "fanart.jpg"); len(fTok) > 0 {
			cnArts = append(cnArts, ingestedArtifactRecord{
				Kind:      "fanart",
				AssetKey:  "fanart",
				RelPath:   "fanart.jpg",
				Provider:  coverSource,
				Delivered: fTok,
				Data:      fanartJPEG,
			})
		}
		if nTok := filterDeliveredTokens(nfoDelivered, singleNFOFileName); len(nTok) > 0 {
			cnArts = append(cnArts, ingestedArtifactRecord{
				Kind:      "nfo",
				AssetKey:  singleNFOAssetKey,
				RelPath:   singleNFOFileName,
				Delivered: nTok,
				Data:      nfoBytes,
			})
		}
		if len(extraCNArts) > 0 {
			cnArts = append(cnArts, extraCNArts...)
		}
		coverCfg := effectiveCoverConfigForLocalStrm(cfg)
		strmRelDir := resolveEngineLocalStrmRelDir(cfg, plan.MediaType, plan.TargetDir, plan.RelDir)
		e.syncIngestedMediaCatalog(ctx, cfg, client, hist, strmRelDir, nil, string(nfoBytes), plan.HasLocalSub, coverCfg.LocalStrmRoot, "", cnArts)
	}

	if coverFatalErr != nil {
		return hist, coverFatalErr
	}
	return hist, nil
}

func (e *Engine) persistAndDeliverCover(
	ctx context.Context,
	runID int64,
	cfg config.AppConfig,
	hist *db.HistoryItem,
	relDir string,
	targetDirID string,
	img image.Image,
	coverSource string,
	client storage.Client,
	pacer *storage.Pacer,
) error {
	posterJPEG, fanartJPEG, err := cover.RenderCovers(img, cfg.Cover.GenerateFanart)
	if err != nil {
		return err
	}
	coverFile, err := e.coverSvc.SaveCache(hist.ID, posterJPEG, fanartJPEG)
	if err != nil {
		return err
	}

	coverCfg := effectiveCoverConfigForLocalStrm(cfg)
	strmRelDir := relDir
	if hist != nil {
		strmRelDir = resolveEngineLocalStrmRelDir(cfg, hist.MediaType, hist.TargetDir, relDir)
	}
	delivered, warnings, deliverErr := e.coverSvc.DeliverWithError(ctx, coverCfg, strmRelDir, targetDirID, posterJPEG, fanartJPEG, client, pacer)
	for _, w := range warnings {
		e.logf("WARN", "cover", runID, "%s: %s", relDir, w)
	}
	if len(delivered) > 0 {
		e.logf("INFO", "cover", runID, "封面已输出 (%s): %s", strings.Join(delivered, ", "), relDir)
	}

	keptChanged := false
	if slices.Contains(delivered, "cloud:poster.jpg") {
		var added bool
		hist.KeptFiles, added = appendKeptFileIfMissing(hist.KeptFiles, "poster.jpg")
		if added {
			keptChanged = true
		}
	}
	if slices.Contains(delivered, "cloud:fanart.jpg") {
		var added bool
		hist.KeptFiles, added = appendKeptFileIfMissing(hist.KeptFiles, "fanart.jpg")
		if added {
			keptChanged = true
		}
	}

	hist.CoverFile = coverFile
	hist.CoverSource = coverSource
	if e.db != nil && hist.ID > 0 {
		if err := e.db.UpdateHistoryCover(context.Background(), hist.ID, coverFile, coverSource); err != nil {
			return err
		}
		if keptChanged {
			_ = e.db.UpdateHistoryKeptFiles(context.Background(), hist.ID, hist.KeptFiles)
		}
	}
	return deliverErr
}

// GetHistoryCoverBytes returns JPEG bytes for a CN history record from local cache, local STRM dir, or cloud storage.
func (e *Engine) GetHistoryCoverBytes(ctx context.Context, historyID int64) ([]byte, error) {
	if e.db == nil || e.coverSvc == nil {
		return nil, os.ErrNotExist
	}
	item, err := e.db.GetHistory(ctx, historyID)
	if err != nil {
		return nil, err
	}

	if item.CoverFile != "" {
		if b, readErr := e.coverSvc.ReadCache(item.CoverFile); readErr == nil && len(b) > 0 {
			return b, nil
		}
	}

	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, os.ErrNotExist
	}
	relDir := deriveCategoryRelDir(item, cfg)
	if relDir != "" {
		type rootRelPair struct {
			root string
			rel  string
		}
		var pairs []rootRelPair
		if cfg.Strm.Enabled {
			effRoot := strings.TrimSpace(cfg.EffectiveStrmOutputRoot())
			effRel := resolveEngineLocalStrmRelDir(cfg, item.MediaType, item.TargetDir, relDir)
			if effRoot != "" && effRel != "" {
				pairs = append(pairs, rootRelPair{root: effRoot, rel: effRel})
			}
		}
		for _, root := range []string{cfg.Cover.LocalStrmRoot, cfg.Artwork.MetadataRoot} {
			if strings.TrimSpace(root) != "" {
				pairs = append(pairs, rootRelPair{root: root, rel: relDir})
			}
		}
		for _, p := range pairs {
			if b, readErr := e.coverSvc.ReadLocalStrmPoster(p.root, p.rel); readErr == nil && len(b) > 0 {
				if name, saveErr := e.coverSvc.SaveCache(item.ID, b, nil); saveErr == nil && name != item.CoverFile {
					_ = e.db.UpdateHistoryCover(ctx, item.ID, name, item.CoverSource)
				}
				return b, nil
			}
		}
	}

	return nil, os.ErrNotExist
}

// RecaptureHistoryCover re-extracts a cover frame for non-scrape categories using ffmpeg (at timestampSec if provided, or best frame).
func (e *Engine) RecaptureHistoryCover(ctx context.Context, historyID int64, timestampSec *float64) (*db.HistoryItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var out *db.HistoryItem
	err := e.WithMaintenanceLock(func() error {
		if e.coverSvc == nil || !e.coverSvc.FFmpegAvailable() {
			return errors.New("当前环境未安装 ffmpeg，无法重新抽帧")
		}

		item, err := e.db.GetHistory(ctx, historyID)
		if err != nil {
			return err
		}
		if item.DryRun {
			return errors.New("预演 (Dry-Run) 记录没有真实归档文件，无法抽帧")
		}

		cfg, err := e.db.LoadConfig(ctx)
		if err != nil {
			return err
		}
		if isScrapeCategory(cfg, item.MediaType) {
			return errors.New("刮削分类使用元数据封面，不支持视频抽帧封面")
		}
		client, err := e.storageFactory(cfg)
		if err != nil {
			return err
		}
		defer closeIfCloser(client)

		acc, ok := client.(storage.FileAccessClient)
		if !ok || acc == nil {
			return errors.New("当前存储客户端不支持获取下载直链")
		}

		targetDirID := item.TargetDirID
		fileID := item.PrimaryFileID
		if fileID == "" {
			if targetDirID == "" && item.TargetDir != "" {
				targetDirID, _ = client.ResolveDir(ctx, item.TargetDir)
			}
			if targetDirID != "" {
				entries, listErr := client.ListDir(ctx, targetDirID)
				if listErr == nil {
					fileID = pickPrimaryVideoEntryID(entries, item.KeptFiles)
				}
			}
		}
		if fileID == "" {
			return errors.New("未找到该记录对应的云端视频文件（可能已移动或删除）")
		}

		dlOpts := downloadOptsFromConfig(cfg)
		src, err := acc.GetDownloadSource(ctx, fileID, dlOpts)
		if err != nil {
			return err
		}

		capRes, _, _, err := e.captureWithSingleTransientRetry(
			ctx, client, acc, fileID, dlOpts, src, cfg.Cover.CapturePercents,
			func(s *storage.DownloadSource) (*cover.CaptureResult, error) {
				if timestampSec != nil && *timestampSec >= 0 {
					img, cErr := e.coverSvc.CaptureAt(ctx, s, *timestampSec)
					if cErr != nil {
						return nil, cErr
					}
					return &cover.CaptureResult{Image: img, Timestamp: *timestampSec}, nil
				}
				return e.coverSvc.CaptureBestWithOptions(ctx, s, cfg.Cover.CapturePercents, buildCoverCaptureOptions(cfg.Cover, false, false))
			},
		)
		if err != nil {
			return err
		}
		if capRes == nil || capRes.Image == nil {
			return errors.New("未能抽取到有效视频帧")
		}
		img := capRes.Image

		relDir := deriveCategoryRelDir(item, cfg)
		pacer := e.newPacerWithBackoff(ctx, cfg, false, nil)
		if err := e.persistAndDeliverCover(ctx, 0, cfg, item, relDir, targetDirID, img, "ffmpeg", client, pacer); err != nil {
			return err
		}
		out, err = e.db.GetHistory(ctx, item.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// UploadHistoryCover replaces a non-scrape history record's cover with user-provided image bytes.
func (e *Engine) UploadHistoryCover(ctx context.Context, historyID int64, imgBytes []byte) (*db.HistoryItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var out *db.HistoryItem
	err := e.WithMaintenanceLock(func() error {
		if e.coverSvc == nil {
			return errors.New("封面服务未初始化")
		}
		item, err := e.db.GetHistory(ctx, historyID)
		if err != nil {
			return err
		}

		cfg, err := e.db.LoadConfig(ctx)
		if err != nil {
			return err
		}
		if isScrapeCategory(cfg, item.MediaType) {
			return errors.New("刮削分类使用元数据封面，不支持手动上传封面")
		}

		img, err := cover.DecodeUploadedImage(imgBytes)
		if err != nil {
			return err
		}

		var (
			client      storage.Client
			pacer       *storage.Pacer
			targetDirID = item.TargetDirID
		)
		mode := strings.ToLower(strings.TrimSpace(cfg.Cover.Mode))
		needCloud := !item.DryRun && (mode == config.CoverModeCloud || mode == config.CoverModeBoth)
		if needCloud && cfg.Configured() {
			if c, cErr := e.storageFactory(cfg); cErr == nil {
				client = c
				defer closeIfCloser(client)
				pacer = e.newPacerWithBackoff(ctx, cfg, false, nil)
				if targetDirID == "" && item.TargetDir != "" {
					targetDirID, _ = client.ResolveDir(ctx, item.TargetDir)
				}
			} else {
				e.logf("WARN", "cover", 0, "手动替换封面时连接存储失败: %v", cErr)
			}
		}

		relDir := deriveCategoryRelDir(item, cfg)
		if err := e.persistAndDeliverCover(ctx, 0, cfg, item, relDir, targetDirID, img, "manual", client, pacer); err != nil {
			return err
		}
		out, err = e.db.GetHistory(ctx, item.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func deriveCategoryRelDir(item *db.HistoryItem, cfg config.AppConfig) string {
	if item == nil {
		return ""
	}
	libRaw := strings.TrimSpace(cfg.CategoryLibraryDir(item.MediaType))
	if libRaw == "" {
		switch strings.ToLower(strings.TrimSpace(item.MediaType)) {
		case mediaTypeCN:
			libRaw = cfg.CnLibrary
		case mediaTypeJAV:
			libRaw = cfg.JavLibrary
		}
	}
	lib := strings.TrimRight(strings.ReplaceAll(libRaw, `\`, "/"), "/")
	td := strings.Trim(strings.ReplaceAll(strings.TrimSpace(item.TargetDir), `\`, "/"), "/")
	if lib != "" {
		libClean := strings.Trim(lib, "/")
		if strings.HasPrefix(td, libClean+"/") {
			return strings.Trim(strings.TrimPrefix(td, libClean+"/"), "/")
		}
	}
	if idx := strings.LastIndex(td, "/"); idx >= 0 && idx+1 < len(td) {
		return td[idx+1:]
	}
	if strings.TrimSpace(item.JavTitle) != "" {
		return sanitizeCNTitle(item.JavTitle, cfg.Jav.MaxTitleLen)
	}
	return ""
}

func pickPrimaryVideoEntryID(entries []storage.Entry, keptFiles []string) string {
	for _, k := range keptFiles {
		for _, e := range entries {
			if !e.IsDir && e.Name == k && cleaner.IsVideo(e.Name) {
				return e.ID
			}
		}
	}
	var best storage.Entry
	for _, e := range entries {
		if !e.IsDir && cleaner.IsVideo(e.Name) && e.Size >= best.Size {
			best = e
		}
	}
	if best.ID != "" {
		return best.ID
	}
	return ""
}
