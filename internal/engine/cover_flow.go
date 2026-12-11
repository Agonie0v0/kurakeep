package engine

import (
	"context"
	"errors"
	"image"
	"os"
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
		return false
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
) (*db.HistoryItem, error) {
	var (
		bundledImg  image.Image
		coverSource string
	)

	coverEnabled := shouldRunCategoryCover(cfg, plan.MediaType)
	nfoEnabled := shouldRunCategoryNFO(cfg, plan.MediaType)

	// Extract and validate candidate bundled images BEFORE executeStoragePlan removes source junk files.
	if coverEnabled && !dryRun && cfg.Cover.PreferBundledImage && len(plan.BundledImages) > 0 && e.coverSvc != nil {
		if acc, ok := client.(storage.FileAccessClient); ok && acc != nil {
			dlOpts := downloadOptsFromConfig(cfg)
			limit := min(3, len(plan.BundledImages))
			for _, cand := range plan.BundledImages[:limit] {
				raw, err := acc.DownloadBytes(ctx, cand.ID, cover.MaxCoverBytes, dlOpts)
				if err != nil {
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

	execRes, err := e.executeStoragePlan(ctx, client, pacer, entry, targetLibID, plan, runID)
	if err != nil {
		if e.db != nil && runID > 0 && !dryRun && len(execRes.Actions) > 0 {
			e.recordRunActions(ctx, runID, 0, client.BackendName(), execRes.Actions)
		}
		return nil, err
	}

	hist := buildHistoryFromPlan(runID, e.nowFn().Unix(), dryRun, sourcePath, originalName, plan)
	hist.TargetDirID = execRes.TargetDirID
	hist.PrimaryFileID = execRes.PrimaryFileID
	if customMsg != "" {
		hist.Message = customMsg
	}

	chosenImg := bundledImg
	if (coverEnabled || nfoEnabled) && !dryRun && e.coverSvc != nil {
		if acc, ok := client.(storage.FileAccessClient); ok && acc != nil && execRes.PrimaryFileID != "" {
			if coverEnabled && chosenImg == nil && cfg.Cover.CaptureEnabled {
				if e.coverSvc.FFmpegAvailable() {
					src, srcErr := acc.GetDownloadSource(ctx, execRes.PrimaryFileID, downloadOptsFromConfig(cfg))
					if srcErr != nil {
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
			} else if coverEnabled && chosenImg != nil {
				// Reused bundled image; still enrich quality metadata via ffprobe if available.
				if src, srcErr := acc.GetDownloadSource(ctx, execRes.PrimaryFileID, downloadOptsFromConfig(cfg)); srcErr == nil {
					if probe, pErr := e.coverSvc.ProbeMediaInfo(ctx, src); pErr == nil && probe != nil {
						mergeProbeIntoHistory(hist, plan.Quality, probe)
					}
				}
			}
		}

		if nfoEnabled {
			e.deliverCNMetadataNFO(ctx, runID, cfg, hist, originalName, plan.CleanTitle, plan.RelDir, execRes.TargetDirID, chosenImg != nil, client, pacer)
		}
	}

	if e.db != nil {
		if err := e.db.InsertHistory(context.Background(), hist); err != nil {
			if runID > 0 && !dryRun && len(execRes.Actions) > 0 {
				e.recordRunActions(ctx, runID, 0, client.BackendName(), execRes.Actions)
			}
			return nil, err
		}
		if runID > 0 && !dryRun && len(execRes.Actions) > 0 {
			e.recordRunActions(ctx, runID, hist.ID, client.BackendName(), execRes.Actions)
		}
	}

	if coverEnabled && !dryRun && e.coverSvc != nil && chosenImg != nil {
		if err := e.persistAndDeliverCover(ctx, runID, cfg, hist, plan.RelDir, execRes.TargetDirID, chosenImg, coverSource, client, pacer); err != nil {
			e.logf("WARN", "cover", runID, "封面生成/分发未完全成功 (%s): %v", plan.RelDir, err)
		}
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

	delivered, warnings := e.coverSvc.Deliver(ctx, cfg.Cover, relDir, targetDirID, posterJPEG, fanartJPEG, client, pacer)
	for _, w := range warnings {
		e.logf("WARN", "cover", runID, "%s: %s", relDir, w)
	}
	if len(delivered) > 0 {
		e.logf("INFO", "cover", runID, "封面已输出 (%s): %s", strings.Join(delivered, ", "), relDir)
	}

	hist.CoverFile = coverFile
	hist.CoverSource = coverSource
	if e.db != nil && hist.ID > 0 {
		if err := e.db.UpdateHistoryCover(context.Background(), hist.ID, coverFile, coverSource); err != nil {
			return err
		}
	}
	return nil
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
	if cfg.Cover.LocalStrmRoot != "" && relDir != "" {
		if b, readErr := e.coverSvc.ReadLocalStrmPoster(cfg.Cover.LocalStrmRoot, relDir); readErr == nil && len(b) > 0 {
			if name, saveErr := e.coverSvc.SaveCache(item.ID, b, nil); saveErr == nil && name != item.CoverFile {
				_ = e.db.UpdateHistoryCover(ctx, item.ID, name, item.CoverSource)
			}
			return b, nil
		}
	}

	return nil, os.ErrNotExist
}

// RecaptureHistoryCover re-extracts a cover frame for non-scrape categories using ffmpeg (at timestampSec if provided, or best frame).
func (e *Engine) RecaptureHistoryCover(ctx context.Context, historyID int64, timestampSec *float64) (*db.HistoryItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.coverSvc == nil || !e.coverSvc.FFmpegAvailable() {
		return nil, errors.New("当前环境未安装 ffmpeg，无法重新抽帧")
	}

	item, err := e.db.GetHistory(ctx, historyID)
	if err != nil {
		return nil, err
	}
	if item.DryRun {
		return nil, errors.New("预演 (Dry-Run) 记录没有真实归档文件，无法抽帧")
	}

	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	if isScrapeCategory(cfg, item.MediaType) {
		return nil, errors.New("刮削分类使用元数据封面，不支持视频抽帧封面")
	}
	client, err := e.storageFactory(cfg)
	if err != nil {
		return nil, err
	}
	defer closeIfCloser(client)

	acc, ok := client.(storage.FileAccessClient)
	if !ok || acc == nil {
		return nil, errors.New("当前存储客户端不支持获取下载直链")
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
		return nil, errors.New("未找到该记录对应的云端视频文件（可能已移动或删除）")
	}

	src, err := acc.GetDownloadSource(ctx, fileID, downloadOptsFromConfig(cfg))
	if err != nil {
		return nil, err
	}

	var img image.Image
	if timestampSec != nil && *timestampSec >= 0 {
		img, err = e.coverSvc.CaptureAt(ctx, src, *timestampSec)
	} else {
		img, _, err = e.coverSvc.CaptureBest(ctx, src, cfg.Cover.CapturePercents)
	}
	if err != nil {
		return nil, err
	}

	relDir := deriveCategoryRelDir(item, cfg)
	pacer := e.newPacer(cfg.Engine, false, nil)
	if err := e.persistAndDeliverCover(ctx, 0, cfg, item, relDir, targetDirID, img, "ffmpeg", client, pacer); err != nil {
		return nil, err
	}
	return e.db.GetHistory(ctx, item.ID)
}

// UploadHistoryCover replaces a non-scrape history record's cover with user-provided image bytes.
func (e *Engine) UploadHistoryCover(ctx context.Context, historyID int64, imgBytes []byte) (*db.HistoryItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.coverSvc == nil {
		return nil, errors.New("封面服务未初始化")
	}
	item, err := e.db.GetHistory(ctx, historyID)
	if err != nil {
		return nil, err
	}

	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	if isScrapeCategory(cfg, item.MediaType) {
		return nil, errors.New("刮削分类使用元数据封面，不支持手动上传封面")
	}

	img, err := cover.DecodeUploadedImage(imgBytes)
	if err != nil {
		return nil, err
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
			pacer = e.newPacer(cfg.Engine, false, nil)
			if targetDirID == "" && item.TargetDir != "" {
				targetDirID, _ = client.ResolveDir(ctx, item.TargetDir)
			}
		} else {
			e.logf("WARN", "cover", 0, "手动替换封面时连接存储失败: %v", cErr)
		}
	}

	relDir := deriveCategoryRelDir(item, cfg)
	if err := e.persistAndDeliverCover(ctx, 0, cfg, item, relDir, targetDirID, img, "manual", client, pacer); err != nil {
		return nil, err
	}
	return e.db.GetHistory(ctx, item.ID)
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
