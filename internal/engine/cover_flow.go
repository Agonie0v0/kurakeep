package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"slices"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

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
		bundledImg  image.Image
		coverSource string
	)

	coverEnabled := shouldRunCategoryCover(cfg, plan.MediaType)
	nfoEnabled := shouldRunCategoryNFO(cfg, plan.MediaType)
	isScrape := isScrapeCategory(cfg, plan.MediaType)

	// Extract and validate candidate bundled images BEFORE executeStoragePlan removes source junk files.
	if !isScrape && coverEnabled && !dryRun && cfg.Cover.PreferBundledImage && len(plan.BundledImages) > 0 && e.coverSvc != nil {
		if acc, ok := client.(storage.FileAccessClient); ok && acc != nil {
			dlOpts := downloadOptsFromConfig(cfg)
			limit := min(3, len(plan.BundledImages))
			for _, cand := range plan.BundledImages[:limit] {
				raw, err := acc.DownloadBytes(ctx, cand.ID, cover.MaxCoverBytes, dlOpts)
				if err != nil {
					if isStopRunError(err) {
						return nil, err
					}
					e.logf("DEBUG", "cover", runID, "读取包内图片失败 (%s): %v", cand.Name, err)
					continue
				}
				img, err := cover.DecodeAndValidateBundled(raw)
				if err != nil {
					e.logf("DEBUG", "cover", runID, "跳过不合格包内图片 (%s): %v", cand.Name, err)
					continue
				}
				bundledImg = img
				coverSource = "bundled"
				e.logf("INFO", "cover", runID, "已复用包内合规图片作封面: %s", cand.Name)
				break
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
				e.enrichIngestedMediaIdentity(ctx, cfg, client, hist, execRes.Actions, plan.Moves)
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
			for i, mv := range plan.Moves {
				if i == 0 {
					primaryName = mv.TargetName
				}
				if mv.Source.Name != "" {
					sourceFileNames = append(sourceFileNames, mv.Source.Name)
				}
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

	chosenImg := bundledImg
	var (
		posterJPEG     []byte
		fanartJPEG     []byte
		coverDelivered []string
		nfoDelivered   []string
		nfoBytes       []byte
		hasPoster      bool
		hasFanart      bool
		coverFatalErr  error
	)

	if (coverEnabled || nfoEnabled) && !dryRun && e.coverSvc != nil {
		if acc, ok := client.(storage.FileAccessClient); ok && acc != nil && execRes.PrimaryFileID != "" {
			if coverEnabled && chosenImg == nil && cfg.Cover.CaptureEnabled {
				if e.coverSvc.FFmpegAvailable() {
					src, srcErr := acc.GetDownloadSource(ctx, execRes.PrimaryFileID, downloadOptsFromConfig(cfg))
					if srcErr != nil {
						if isStopRunError(srcErr) {
							coverFatalErr = srcErr
						}
						e.logf("WARN", "cover", runID, "获取视频直链失败，跳过自动抽帧 (%s): %v", plan.RelDir, srcErr)
					} else {
						capRes, capErr := e.coverSvc.CaptureBestDetailed(ctx, src, cfg.Cover.CapturePercents, cfg.Cover.AntiFakeEnabled)
						if capRes != nil {
							mergeProbeIntoHistory(hist, plan.Quality, capRes.Probe)
							if reason := trimNonEmpty(capRes.SuspectReason); reason != "" {
								hist.SuspectReason = reason
								e.logf("WARN", "cover", runID, "防假片检测发现异常 (%s): %s", plan.RelDir, reason)
							}
							if capRes.Image != nil {
								chosenImg = capRes.Image
								coverSource = "ffmpeg"
								e.logf("INFO", "cover", runID, "远程抽帧择优完成 (%.1fs): %s", capRes.Timestamp, plan.RelDir)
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
				if src, srcErr := acc.GetDownloadSource(ctx, execRes.PrimaryFileID, downloadOptsFromConfig(cfg)); srcErr == nil {
					if probe, pErr := e.coverSvc.ProbeMediaInfo(ctx, src); pErr == nil && probe != nil {
						mergeProbeIntoHistory(hist, plan.Quality, probe)
					}
				} else if isStopRunError(srcErr) {
					coverFatalErr = srcErr
				}
			}
		}

		// Deliver cover image FIRST so movie.nfo reflects actual cover delivery and cloud sidecars are recorded in KeptFiles.
		coverCfg := effectiveCoverConfigForLocalStrm(cfg)
		strmRelDir := resolveEngineLocalStrmRelDir(cfg, plan.MediaType, plan.TargetDir, plan.RelDir)
		if coverEnabled && chosenImg != nil && coverFatalErr == nil {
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

		if nfoEnabled && coverFatalErr == nil {
			nfoDelivered, nfoBytes, coverFatalErr = e.deliverCNMetadataNFODetailed(ctx, runID, cfg, hist, originalName, plan.CleanTitle, strmRelDir, execRes.TargetDirID, hasPoster, hasFanart, client, pacer)
		}
	}

	if e.db != nil {
		if err := e.db.InsertHistory(context.Background(), hist); err != nil {
			recordActions(0)
			return nil, err
		}
		if !dryRun {
			e.enrichIngestedMediaIdentity(ctx, cfg, client, hist, execRes.Actions, plan.Moves)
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
		if nTok := filterDeliveredTokens(nfoDelivered, "movie.nfo"); len(nTok) > 0 {
			cnArts = append(cnArts, ingestedArtifactRecord{
				Kind:      "nfo",
				AssetKey:  "nfo",
				RelPath:   "movie.nfo",
				Delivered: nTok,
				Data:      nfoBytes,
			})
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

		src, err := acc.GetDownloadSource(ctx, fileID, downloadOptsFromConfig(cfg))
		if err != nil {
			return err
		}

		var img image.Image
		if timestampSec != nil && *timestampSec >= 0 {
			img, err = e.coverSvc.CaptureAt(ctx, src, *timestampSec)
		} else {
			img, _, err = e.coverSvc.CaptureBest(ctx, src, cfg.Cover.CapturePercents)
		}
		if err != nil {
			return err
		}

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
