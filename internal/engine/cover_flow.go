package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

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

	var (
		posterJPEG     []byte
		fanartJPEG     []byte
		coverDelivered []string
		nfoDelivered   []string
		nfoBytes       []byte
		hasPoster      bool
		hasFanart      bool
		coverFatalErr  error
		extraCNArts    []ingestedArtifactRecord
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
						type captureJob struct {
							videoIdx int
							video    movedVideoEntry
							src      *storage.DownloadSource
						}
						dlOpts := downloadOptsFromConfig(cfg)
						jobs := make([]captureJob, 0, len(needCaptureIdxs))
						for _, vi := range needCaptureIdxs {
							if ctx.Err() != nil {
								coverFatalErr = ctx.Err()
								break
							}
							v := videos[vi]
							src, srcErr := acc.GetDownloadSource(ctx, v.fileID, dlOpts)
							if srcErr != nil {
								if isStopRunError(srcErr) {
									coverFatalErr = srcErr
									e.logf("WARN", "cover", runID, "获取视频直链触发中止 (%s/%s): %v", plan.RelDir, v.targetName, srcErr)
									break
								}
								e.logf("WARN", "cover", runID, "获取视频直链失败，跳过抽帧 (%s/%s): %v", plan.RelDir, v.targetName, srcErr)
								continue
							}
							jobs = append(jobs, captureJob{videoIdx: vi, video: v, src: src})
						}

						if coverFatalErr == nil && len(jobs) > 0 {
							type captureOutcome struct {
								videoIdx int
								res      *cover.CaptureResult
								err      error
							}
							outcomes := make([]captureOutcome, len(jobs))
							const maxCaptureWorkers = 3
							workers := min(maxCaptureWorkers, len(jobs))
							jobCh := make(chan int, len(jobs))
							for ji := range jobs {
								jobCh <- ji
							}
							close(jobCh)

							totalToCapture := len(jobs)
							totalVideos := len(videos)
							var doneCount atomic.Int32
							var stepDone atomic.Int32
							stepDone.Store(int32(totalVideos - totalToCapture))
							var wg sync.WaitGroup
							for w := 0; w < workers; w++ {
								wg.Add(1)
								go func() {
									defer wg.Done()
									for ji := range jobCh {
										if ctx.Err() != nil {
											outcomes[ji] = captureOutcome{videoIdx: jobs[ji].videoIdx, err: ctx.Err()}
											continue
										}
										job := jobs[ji]
										var (
											capRes *cover.CaptureResult
											capErr error
										)
										if job.videoIdx == 0 {
											capRes, capErr = e.coverSvc.CaptureBestDetailed(ctx, job.src, cfg.Cover.CapturePercents, cfg.Cover.AntiFakeEnabled)
										} else {
											capRes, capErr = e.coverSvc.CaptureBestWithOptions(ctx, job.src, cfg.Cover.CapturePercents, cover.CaptureOptions{
												CheckAntiFake:            false,
												SkipProbeIfDurationKnown: true,
											})
										}
										outcomes[ji] = captureOutcome{
											videoIdx: job.videoIdx,
											res:      capRes,
											err:      capErr,
										}
										done := int(doneCount.Add(1))
										curStep := int(stepDone.Add(1))
										e.updateStepProgress("cover", fmt.Sprintf("已提取封面 (%d/%d): %s", curStep, totalVideos, job.video.targetName), curStep, totalVideos)
										if capRes != nil && capRes.Image != nil {
											e.logf("INFO", "cover", runID, "视频封面抽帧完成 (%d/%d) [%.1fs]: %s/%s", done, totalToCapture, capRes.Timestamp, plan.RelDir, joinRelSubDir(job.video.subDir, job.video.targetName))
										} else {
											e.logf("WARN", "cover", runID, "视频封面抽帧失败 (%d/%d): %s/%s (%v)", done, totalToCapture, plan.RelDir, joinRelSubDir(job.video.subDir, job.video.targetName), capErr)
										}
									}
								}()
							}
							wg.Wait()
							if coverFatalErr == nil && ctx.Err() != nil {
								coverFatalErr = ctx.Err()
							}
							for _, out := range outcomes {
								if out.videoIdx == 0 && out.res != nil {
									mergeProbeIntoHistory(hist, plan.Quality, out.res.Probe)
									if reason := trimNonEmpty(out.res.SuspectReason); reason != "" {
										hist.SuspectReason = reason
										e.logf("WARN", "cover", runID, "防假片检测发现异常 (%s): %s", plan.RelDir, reason)
									}
								}
								if out.res != nil && out.res.Image != nil {
									videoImgs[out.videoIdx] = out.res.Image
									videoImgSource[out.videoIdx] = "ffmpeg"
								}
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

			// Generate NFOs into each SubDir: multi-video dir -> <stem>.nfo; single-video nested subdir -> movie.nfo.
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
							e.updateStepProgress("cover", fmt.Sprintf("正在写入 NFO 文件 (%d/%d): %s/movie.nfo", nfoStep, len(videos), sub), nfoStep, len(videos))
							vNFODel, vNFOBytes, vNFOErr := e.deliverCNNamedNFODetailed(
								ctx, runID, cfg, hist,
								"movie.nfo", v.sourceName, originalName, subTitle,
								subStrmRel, subCloudDirID,
								subDirHasPoster[sub], "poster.jpg", subDirHasFanart[sub],
								client, pacer,
							)
							if slices.Contains(vNFODel, "cloud:movie.nfo") {
								hist.KeptFiles, _ = appendKeptFileIfMissing(hist.KeptFiles, joinRelSubDir(sub, "movie.nfo"))
							}
							if nTok := filterDeliveredTokens(vNFODel, "movie.nfo"); len(nTok) > 0 {
								relNFO := joinRelSubDir(sub, "movie.nfo")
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
						src, srcErr := acc.GetDownloadSource(ctx, primaryFileID, downloadOptsFromConfig(cfg))
						if srcErr != nil {
							if isStopRunError(srcErr) {
								coverFatalErr = srcErr
							}
							e.logf("WARN", "cover", runID, "获取视频直链失败，跳过自动抽帧 (%s): %v", plan.RelDir, srcErr)
						} else {
							capRes, capErr := e.coverSvc.CaptureBestDetailed(ctx, src, cfg.Cover.CapturePercents, cfg.Cover.AntiFakeEnabled)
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

			// Also write local <stem>-poster.jpg reusing the exact same posterJPEG bytes when mode writes locally (0 extra ffmpeg, no extra cloud upload).
			if coverEnabled && coverFatalErr == nil && len(posterJPEG) > 0 && len(videos) == 1 && videos[0].stem != "" && wantLocal && strings.TrimSpace(coverCfg.LocalStrmRoot) != "" {
				posterName := videos[0].stem + "-poster.jpg"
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

			if nfoEnabled && coverFatalErr == nil {
				e.updateStepProgress("cover", fmt.Sprintf("正在写入 NFO 文件: %s", plan.RelDir), 1, max(1, len(videos)))
				nfoDelivered, nfoBytes, coverFatalErr = e.deliverCNMetadataNFODetailed(ctx, runID, cfg, hist, originalName, plan.CleanTitle, strmRelDir, execRes.TargetDirID, hasPoster, hasFanart, client, pacer)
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
		if nTok := filterDeliveredTokens(nfoDelivered, "movie.nfo"); len(nTok) > 0 {
			cnArts = append(cnArts, ingestedArtifactRecord{
				Kind:      "nfo",
				AssetKey:  "nfo",
				RelPath:   "movie.nfo",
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
