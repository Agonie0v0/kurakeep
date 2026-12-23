package strm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// EntryPickCodeFunc optionally extracts a 115 pick code from a storage.Entry.
type EntryPickCodeFunc func(storage.Entry) string

// Service orchestrates STRM generation, index rebuilding, storage scanning, renames, and cleanup.
type Service struct {
	EntryPickCode EntryPickCodeFunc
	OnArtifact    ArtifactCallback
	OnProgress    func(SyncProgress)
}

// NewService constructs a STRM Service with default settings.
func NewService() *Service {
	return &Service{}
}

// SubtitleCandidate describes a remote subtitle file associated with a media item.
type SubtitleCandidate struct {
	FileID   string `json:"file_id"`
	FileName string `json:"file_name"`
	Size     int64  `json:"size"`
	Mtime    int64  `json:"mtime"`
}

// SyncVideoInput describes a single video file to materialize as a .strm entry.
type SyncVideoInput struct {
	CloudFilePath string `json:"cloud_file_path"`
	FileID        string `json:"file_id"`
	PickCode      string `json:"pick_code,omitempty"`
	FileName      string `json:"file_name"`
	Size          int64  `json:"size"`
	Mtime         int64  `json:"mtime"`
}

// SyncItemInput holds all videos and optional subtitles for a single media work.
type SyncItemInput struct {
	CategoryID     string              `json:"category_id"`
	CloudTargetDir string              `json:"cloud_target_dir"`
	RelDir         string              `json:"rel_dir"`
	Backend        string              `json:"backend,omitempty"`
	Videos         []SyncVideoInput    `json:"videos"`
	Subtitles      []SubtitleCandidate `json:"subtitles,omitempty"`
}

// IndexItemRecord represents a local media library index entry used for zero-request STRM sync.
type IndexItemRecord struct {
	ItemID         int64            `json:"item_id"`
	CategoryID     string           `json:"category_id"`
	CloudTargetDir string           `json:"cloud_target_dir"`
	RelDir         string           `json:"rel_dir"`
	Backend        string           `json:"backend,omitempty"`
	Videos         []SyncVideoInput `json:"videos"`
}

// IndexProvider supplies indexed media items from local storage/database without cloud API calls.
type IndexProvider interface {
	ListIndexItems(ctx context.Context) ([]IndexItemRecord, error)
}

// SyncStats summarizes counters produced during an STRM sync operation.
type SyncStats struct {
	ScannedDirs        int `json:"scanned_dirs"`
	TotalVideos        int `json:"total_videos"`
	Created            int `json:"created"`
	Updated            int `json:"updated"`
	Unchanged          int `json:"unchanged"`
	SkippedCollisions  int `json:"skipped_collisions"`
	SubtitlesCreated   int `json:"subtitles_created"`
	SubtitlesUpdated   int `json:"subtitles_updated"`
	SubtitlesUnchanged int `json:"subtitles_unchanged"`
	SubtitlesSkipped   int `json:"subtitles_skipped"`
	OrphansRemoved     int `json:"orphans_removed"`
	EmptyDirsRemoved   int `json:"empty_dirs_removed"`
	Errors             int `json:"errors"`
}

// SyncResult reports the outcome, statistics, collisions, and warnings of a sync run.
type SyncResult struct {
	OutputRoot string          `json:"output_root"`
	DryRun     bool            `json:"dry_run"`
	Incomplete bool            `json:"incomplete"`
	Stats      SyncStats       `json:"stats"`
	Collisions []CollisionSkip `json:"collisions,omitempty"`
	Warnings   []string        `json:"warnings,omitempty"`
}

// SyncProgress reports incremental progress during batch STRM operations.
type SyncProgress struct {
	Phase   string `json:"phase"`
	Current int    `json:"current"`
	Total   int    `json:"total"`
	Target  string `json:"target,omitempty"`
	Message string `json:"message,omitempty"`
}

// SyncStorageOptions scopes a storage scan sync to a specific directory, category, or extra sync dir.
type SyncStorageOptions struct {
	TargetDir    string `json:"target_dir,omitempty"`
	CategoryID   string `json:"category_id,omitempty"`
	ExtraDirID   string `json:"extra_dir_id,omitempty"`
	MaxDepth     int    `json:"max_depth,omitempty"`
	CleanOrphans *bool  `json:"clean_orphans,omitempty"`
}

// SubtitleRenamePair maps an old subtitle filename to its new filename during item rewash/rename.
type SubtitleRenamePair struct {
	OldName string `json:"old_name"`
	NewName string `json:"new_name"`
}

// RenameItemInput holds old and new paths/files for rewriting STRM and subtitle sidecars on item rename.
type RenameItemInput struct {
	CategoryID      string               `json:"category_id"`
	OldCloudDir     string               `json:"old_cloud_dir"`
	OldRelDir       string               `json:"old_rel_dir"`
	NewCloudDir     string               `json:"new_cloud_dir"`
	NewRelDir       string               `json:"new_rel_dir"`
	Backend         string               `json:"backend,omitempty"`
	OldVideoNames   []string             `json:"old_video_names,omitempty"`
	NewVideos       []SyncVideoInput     `json:"new_videos"`
	SubtitleRenames []SubtitleRenamePair `json:"subtitle_renames,omitempty"`
	Subtitles       []SubtitleCandidate  `json:"subtitles,omitempty"`
}

// PreviewRequest describes a pure-calculation preview of a single .strm file path and content.
type PreviewRequest struct {
	CategoryID     string `json:"category_id"`
	CloudTargetDir string `json:"cloud_target_dir"`
	RelDir         string `json:"rel_dir"`
	ExtraSubdir    string `json:"extra_subdir,omitempty"`
	ExtraRelSubDir string `json:"extra_rel_subdir,omitempty"`
	Backend        string `json:"backend,omitempty"`
	CloudFilePath  string `json:"cloud_file_path"`
	FileID         string `json:"file_id"`
	PickCode       string `json:"pick_code,omitempty"`
	FileName       string `json:"file_name"`
}

// PreviewResult returns the computed local path and .strm content without touching disk or network.
type PreviewResult struct {
	OutputRoot     string `json:"output_root"`
	RelDir         string `json:"rel_dir"`
	LocalDir       string `json:"local_dir"`
	StrmFileName   string `json:"strm_file_name"`
	TargetStrmPath string `json:"target_strm_path"`
	Content        string `json:"content"`
}

func (s *Service) pickCode(entry storage.Entry) string {
	if s == nil || s.EntryPickCode == nil {
		return ""
	}
	return strings.TrimSpace(s.EntryPickCode(entry))
}

func (s *Service) artifactCallback() ArtifactCallback {
	if s == nil {
		return nil
	}
	return s.OnArtifact
}

func (s *Service) emitProgress(p SyncProgress) {
	if s != nil && s.OnProgress != nil {
		s.OnProgress(p)
	}
}

// SyncItem synchronizes all video parts and optional subtitles for a single media work.
func (s *Service) SyncItem(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	input SyncItemInput,
	dryRun bool,
) (*SyncResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	outputRoot, err := ResolveOutputRoot(cfg)
	if err != nil {
		return nil, err
	}
	if err := validateStrmContentConfig(cfg); err != nil {
		return nil, err
	}
	localDir, err := ResolveLocalDir(cfg, input.CategoryID, input.CloudTargetDir, input.RelDir)
	if err != nil {
		return nil, err
	}

	backend := firstNonEmpty(input.Backend, backendFromClient(client), cfg.Backend, config.BackendCD2)
	res := &SyncResult{
		OutputRoot: outputRoot,
		DryRun:     dryRun,
	}

	candidates := make([]VideoCandidate, 0, len(input.Videos))
	for _, v := range input.Videos {
		strmName := StrmFileNameForVideo(v.FileName)
		if strmName == "" {
			res.Stats.Errors++
			res.Warnings = append(res.Warnings, fmt.Sprintf("跳过无效视频文件名: %q", v.FileName))
			continue
		}
		cloudPath := firstNonEmpty(v.CloudFilePath, joinCloudPath(input.CloudTargetDir, v.FileName))
		candidates = append(candidates, VideoCandidate{
			CategoryID:     input.CategoryID,
			CloudTargetDir: input.CloudTargetDir,
			RelDir:         input.RelDir,
			CloudFilePath:  cloudPath,
			FileID:         v.FileID,
			PickCode:       v.PickCode,
			FileName:       v.FileName,
			Size:           v.Size,
			Mtime:          v.Mtime,
			Backend:        backend,
			LocalDir:       localDir,
			TargetStrmPath: filepath.Join(localDir, strmName),
		})
	}

	res.Stats.TotalVideos = len(candidates)
	winners, skipped := ResolveStrmCollisions(candidates)
	res.Collisions = skipped
	res.Stats.SkippedCollisions = len(skipped)

	for i, w := range winners {
		if err := ctx.Err(); err != nil {
			res.Incomplete = true
			return res, err
		}
		s.emitProgress(SyncProgress{
			Phase:   "write",
			Current: i + 1,
			Total:   len(winners),
			Target:  w.TargetStrmPath,
		})
		s.writeCandidate(ctx, cfg, outputRoot, w, dryRun, res)
	}

	if cfg.Strm.SyncSubtitles && len(input.Subtitles) > 0 {
		var acc storage.FileAccessClient
		if fa, ok := client.(storage.FileAccessClient); ok {
			acc = fa
		}
		dlOpts := downloadOptsFromConfig(cfg)
		for _, sub := range input.Subtitles {
			if err := ctx.Err(); err != nil {
				res.Incomplete = true
				return res, err
			}
			subRes, subErr := SyncSubtitleLocal(
				ctx, outputRoot, localDir,
				sub.FileName, sub.FileID, backend, sub.Size, cfg.Strm.MaxSubtitleMB,
				acc, dlOpts, dryRun, s.artifactCallback(),
			)
			if subErr != nil {
				if isFatalStorageErr(subErr) {
					res.Incomplete = true
					return res, subErr
				}
				res.Stats.Errors++
				res.Warnings = append(res.Warnings, fmt.Sprintf("同步字幕失败 (%s): %v", sub.FileName, subErr))
				continue
			}
			recordSubtitleAction(res, subRes.Action)
		}
	}

	return res, nil
}

// SyncFromIndex generates/verifies .strm files from a local IndexProvider without making cloud requests.
func (s *Service) SyncFromIndex(
	ctx context.Context,
	cfg config.AppConfig,
	provider IndexProvider,
	dryRun bool,
) (*SyncResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if provider == nil {
		return nil, errors.New("索引数据提供者不能为空")
	}
	outputRoot, err := ResolveOutputRoot(cfg)
	if err != nil {
		return nil, err
	}
	if err := validateStrmContentConfig(cfg); err != nil {
		return nil, err
	}

	items, err := provider.ListIndexItems(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取本地媒体库索引失败: %w", err)
	}

	res := &SyncResult{
		OutputRoot: outputRoot,
		DryRun:     dryRun,
	}

	candidates := make([]VideoCandidate, 0, len(items))
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			res.Incomplete = true
			return res, err
		}
		localDir, dirErr := ResolveLocalDir(cfg, item.CategoryID, item.CloudTargetDir, item.RelDir)
		if dirErr != nil {
			res.Stats.Errors++
			res.Warnings = append(res.Warnings, fmt.Sprintf("解析作品目录失败 (item=%d): %v", item.ItemID, dirErr))
			continue
		}
		backend := firstNonEmpty(item.Backend, cfg.Backend, config.BackendCD2)
		for _, v := range item.Videos {
			strmName := StrmFileNameForVideo(v.FileName)
			if strmName == "" {
				res.Stats.Errors++
				res.Warnings = append(res.Warnings, fmt.Sprintf("跳过无效视频文件名 (item=%d): %q", item.ItemID, v.FileName))
				continue
			}
			cloudPath := firstNonEmpty(v.CloudFilePath, joinCloudPath(item.CloudTargetDir, v.FileName))
			candidates = append(candidates, VideoCandidate{
				CategoryID:     item.CategoryID,
				CloudTargetDir: item.CloudTargetDir,
				RelDir:         item.RelDir,
				CloudFilePath:  cloudPath,
				FileID:         v.FileID,
				PickCode:       v.PickCode,
				FileName:       v.FileName,
				Size:           v.Size,
				Mtime:          v.Mtime,
				Backend:        backend,
				LocalDir:       localDir,
				TargetStrmPath: filepath.Join(localDir, strmName),
			})
		}
	}

	res.Stats.TotalVideos = len(candidates)
	winners, skipped := ResolveStrmCollisions(candidates)
	res.Collisions = skipped
	res.Stats.SkippedCollisions = len(skipped)

	for i, w := range winners {
		if err := ctx.Err(); err != nil {
			res.Incomplete = true
			return res, err
		}
		s.emitProgress(SyncProgress{
			Phase:   "write",
			Current: i + 1,
			Total:   len(winners),
			Target:  w.TargetStrmPath,
		})
		s.writeCandidate(ctx, cfg, outputRoot, w, dryRun, res)
	}

	return res, nil
}

type scanTarget struct {
	kind           string // "category" | "extra" | "custom"
	categoryID     string
	cloudRoot      string
	baseRelFromLib string
	extraLocalDir  string
	scopeLocalDir  string
}

type subtitleTask struct {
	localDir string
	backend  string
	sub      SubtitleCandidate
}

// SyncFromStorage scans configured cloud library directories and extra sync directories,
// materializes STRM and subtitle files, and safely removes orphan .strm files only on a 100% complete scan.
func (s *Service) SyncFromStorage(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	pacer *storage.Pacer,
	opts SyncStorageOptions,
	dryRun bool,
) (*SyncResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if client == nil {
		return nil, errors.New("存储客户端不能为空")
	}
	outputRoot, err := ResolveOutputRoot(cfg)
	if err != nil {
		return nil, err
	}
	if err := validateStrmContentConfig(cfg); err != nil {
		return nil, err
	}

	targets, err := buildScanTargets(cfg, outputRoot, opts)
	if err != nil {
		return nil, err
	}

	res := &SyncResult{
		OutputRoot: outputRoot,
		DryRun:     dryRun,
	}
	if len(targets) == 0 {
		res.Warnings = append(res.Warnings, "未配置需要同步的分类媒体库或额外同步目录")
		return res, nil
	}

	maxDepth := opts.MaxDepth
	if maxDepth <= 0 {
		maxDepth = storage.DefaultMaxCollectDepth
	}
	minVideoMB := cfg.Strm.MinVideoMB
	if minVideoMB <= 0 {
		minVideoMB = cfg.Engine.MinVideoMB
	}
	if minVideoMB < 0 {
		minVideoMB = 0
	}
	minVideoBytes := int64(minVideoMB) << 20
	excludeSet := buildExcludeNameSet(cfg)
	backend := firstNonEmpty(backendFromClient(client), cfg.Backend, config.BackendCD2)

	var (
		allVideos      []VideoCandidate
		subtitleTasks  []subtitleTask
		scopeLocalDirs []string
	)
	seenScope := make(map[string]struct{}, len(targets))

	var lastProgressAt time.Time
	for idx, target := range targets {
		if ctx.Err() != nil {
			res.Incomplete = true
			res.Warnings = append(res.Warnings, fmt.Sprintf("同步任务已取消: %v", ctx.Err()))
			break
		}
		if target.scopeLocalDir != "" {
			key := normalizeTargetLockKey(target.scopeLocalDir)
			if _, ok := seenScope[key]; !ok {
				seenScope[key] = struct{}{}
				scopeLocalDirs = append(scopeLocalDirs, target.scopeLocalDir)
			}
		}

		s.emitProgress(SyncProgress{
			Phase:   "scan",
			Current: idx + 1,
			Total:   len(targets),
			Target:  target.cloudRoot,
			Message: fmt.Sprintf("扫描云端目录 (%d/%d): %s", idx+1, len(targets), target.cloudRoot),
		})
		lastProgressAt = time.Now()

		if pacer != nil {
			if pErr := pacer.Act(ctx, "解析STRM同步目录: "+target.cloudRoot); pErr != nil {
				res.Incomplete = true
				res.Stats.Errors++
				res.Warnings = append(res.Warnings, fmt.Sprintf("限速或取消中断 (%s): %v", target.cloudRoot, pErr))
				if isFatalStorageErr(pErr) {
					break
				}
				continue
			}
		}

		rootID, resErr := client.ResolveDir(ctx, target.cloudRoot)
		if resErr != nil {
			res.Incomplete = true
			res.Stats.Errors++
			res.Warnings = append(res.Warnings, fmt.Sprintf("解析云端目录失败 (%s): %v", target.cloudRoot, resErr))
			if isFatalStorageErr(resErr) && ctx.Err() != nil {
				break
			}
			continue
		}

		var walk func(dirID, cloudDir, relSubPath string, depth int) bool
		walk = func(dirID, cloudDir, relSubPath string, depth int) bool {
			if ctx.Err() != nil {
				res.Incomplete = true
				res.Warnings = append(res.Warnings, fmt.Sprintf("同步任务已取消: %v", ctx.Err()))
				return false
			}
			if depth > maxDepth {
				res.Incomplete = true
				res.Stats.Errors++
				res.Warnings = append(res.Warnings, fmt.Sprintf("目录嵌套超过最大深度 %d: %s", maxDepth, cloudDir))
				return true
			}
			if pacer != nil {
				if pErr := pacer.Act(ctx, "列举STRM目录: "+cloudDir); pErr != nil {
					res.Incomplete = true
					res.Stats.Errors++
					res.Warnings = append(res.Warnings, fmt.Sprintf("列举目录限速中断 (%s): %v", cloudDir, pErr))
					return !isFatalStorageErr(pErr)
				}
			}

			children, listErr := client.ListDir(ctx, dirID)
			if listErr != nil {
				res.Incomplete = true
				res.Stats.Errors++
				res.Warnings = append(res.Warnings, fmt.Sprintf("列举目录失败 (%s): %v", cloudDir, listErr))
				return !isFatalStorageErr(listErr) || ctx.Err() == nil
			}
			res.Stats.ScannedDirs++
			if res.Stats.ScannedDirs == 1 || time.Since(lastProgressAt) >= 200*time.Millisecond {
				lastProgressAt = time.Now()
				s.emitProgress(SyncProgress{
					Phase:   "scan",
					Current: idx + 1,
					Total:   len(targets),
					Target:  cloudDir,
					Message: fmt.Sprintf("扫描云端目录 (%d/%d): 已扫描 %d 个目录 · %s", idx+1, len(targets), res.Stats.ScannedDirs, cloudDir),
				})
			}

			var (
				subdirs     []storage.Entry
				dirSubs     []SubtitleCandidate
				dirVideoCnt int
			)
			for _, child := range children {
				nameLower := strings.ToLower(strings.TrimSpace(child.Name))
				if nameLower == "" {
					continue
				}
				if _, excluded := excludeSet[nameLower]; excluded {
					continue
				}
				if child.IsDir {
					if storage.IsVirtualSearchDirName(child.Name) || storage.HasVirtualSearchPathSegment(child.ID) {
						continue
					}
					subdirs = append(subdirs, child)
					continue
				}
				if storage.HasVirtualSearchPathSegment(child.ID) {
					continue
				}
				if cleaner.IsVideo(child.Name) {
					if minVideoBytes > 0 && child.Size < minVideoBytes {
						continue
					}
					localDir, lErr := resolveScanTargetLocalDir(cfg, outputRoot, target, cloudDir, relSubPath)
					if lErr != nil {
						res.Stats.Errors++
						res.Warnings = append(res.Warnings, fmt.Sprintf("解析本地 STRM 目录失败 (%s): %v", cloudDir, lErr))
						continue
					}
					strmName := StrmFileNameForVideo(child.Name)
					if strmName == "" {
						continue
					}
					dirVideoCnt++
					allVideos = append(allVideos, VideoCandidate{
						CategoryID:     target.categoryID,
						CloudTargetDir: cloudDir,
						RelDir:         relSubPath,
						CloudFilePath:  joinCloudPath(cloudDir, child.Name),
						FileID:         child.ID,
						PickCode:       s.pickCode(child),
						FileName:       child.Name,
						Size:           child.Size,
						Mtime:          child.Mtime,
						Backend:        backend,
						LocalDir:       localDir,
						TargetStrmPath: filepath.Join(localDir, strmName),
					})
					continue
				}
				if IsSubtitle(child.Name) {
					dirSubs = append(dirSubs, SubtitleCandidate{
						FileID:   child.ID,
						FileName: child.Name,
						Size:     child.Size,
						Mtime:    child.Mtime,
					})
				}
			}

			if dirVideoCnt > 0 && len(dirSubs) > 0 && cfg.Strm.SyncSubtitles {
				localDir, lErr := resolveScanTargetLocalDir(cfg, outputRoot, target, cloudDir, relSubPath)
				if lErr == nil {
					for _, sub := range dirSubs {
						subtitleTasks = append(subtitleTasks, subtitleTask{
							localDir: localDir,
							backend:  backend,
							sub:      sub,
						})
					}
				}
			}

			for _, sd := range subdirs {
				nextRel := sd.Name
				if relSubPath != "" {
					nextRel = relSubPath + "/" + sd.Name
				}
				if !walk(sd.ID, joinCloudPath(cloudDir, sd.Name), nextRel, depth+1) {
					return false
				}
			}
			return true
		}

		if !walk(rootID, normalizeCloudPath(target.cloudRoot), "", 0) && ctx.Err() != nil {
			break
		}
	}

	res.Stats.TotalVideos = len(allVideos)
	winners, skipped := ResolveStrmCollisions(allVideos)
	res.Collisions = skipped
	res.Stats.SkippedCollisions = len(skipped)

	expectedStrmKeys := make(map[string]struct{}, len(winners))
	for _, w := range winners {
		expectedStrmKeys[normalizeTargetLockKey(w.TargetStrmPath)] = struct{}{}
	}

	for i, w := range winners {
		if ctx.Err() != nil {
			res.Incomplete = true
			res.Warnings = append(res.Warnings, fmt.Sprintf("写入阶段已取消: %v", ctx.Err()))
			break
		}
		s.emitProgress(SyncProgress{
			Phase:   "write",
			Current: i + 1,
			Total:   len(winners),
			Target:  w.TargetStrmPath,
		})
		s.writeCandidate(ctx, cfg, outputRoot, w, dryRun, res)
	}

	if cfg.Strm.SyncSubtitles && len(subtitleTasks) > 0 && ctx.Err() == nil {
		var acc storage.FileAccessClient
		if fa, ok := client.(storage.FileAccessClient); ok {
			acc = fa
		}
		dlOpts := downloadOptsFromConfig(cfg)
		for i, task := range subtitleTasks {
			if ctx.Err() != nil {
				res.Incomplete = true
				res.Warnings = append(res.Warnings, fmt.Sprintf("字幕同步已取消: %v", ctx.Err()))
				break
			}
			s.emitProgress(SyncProgress{
				Phase:   "subtitle",
				Current: i + 1,
				Total:   len(subtitleTasks),
				Target:  filepath.Join(task.localDir, task.sub.FileName),
			})
			subRes, subErr := SyncSubtitleLocal(
				ctx, outputRoot, task.localDir,
				task.sub.FileName, task.sub.FileID, task.backend, task.sub.Size, cfg.Strm.MaxSubtitleMB,
				acc, dlOpts, dryRun, s.artifactCallback(),
			)
			if subErr != nil {
				if isFatalStorageErr(subErr) {
					res.Incomplete = true
					res.Stats.Errors++
					res.Warnings = append(res.Warnings, fmt.Sprintf("字幕同步中断 (%s): %v", task.sub.FileName, subErr))
					break
				}
				res.Stats.Errors++
				res.Warnings = append(res.Warnings, fmt.Sprintf("同步字幕失败 (%s): %v", task.sub.FileName, subErr))
				continue
			}
			recordSubtitleAction(res, subRes.Action)
		}
	}

	wantCleanOrphans := cfg.Strm.CleanOrphans
	if opts.CleanOrphans != nil {
		wantCleanOrphans = *opts.CleanOrphans
	}
	if wantCleanOrphans {
		if res.Incomplete || ctx.Err() != nil {
			res.Warnings = append(res.Warnings, "扫描未完整完成或任务已取消，已安全跳过孤儿 STRM 清理")
		} else {
			cleanOrphanStrms(ctx, outputRoot, scopeLocalDirs, expectedStrmKeys, dryRun, res)
		}
	}

	return res, nil
}

// RenameOrRewriteItem handles secondary rewash/rename by removing stale old .strm files,
// renaming matching local subtitles, rewriting new .strm contents, and pruning empty old directories.
func (s *Service) RenameOrRewriteItem(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	input RenameItemInput,
	dryRun bool,
) (*SyncResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	outputRoot, err := ResolveOutputRoot(cfg)
	if err != nil {
		return nil, err
	}
	if err := validateStrmContentConfig(cfg); err != nil {
		return nil, err
	}

	newLocalDir, err := ResolveLocalDir(cfg, input.CategoryID, input.NewCloudDir, input.NewRelDir)
	if err != nil {
		return nil, err
	}

	oldLocalDir := newLocalDir
	if strings.TrimSpace(input.OldCloudDir) != "" || strings.TrimSpace(input.OldRelDir) != "" {
		resolvedOld, oldErr := ResolveLocalDir(cfg, input.CategoryID, input.OldCloudDir, input.OldRelDir)
		if oldErr != nil {
			return nil, oldErr
		}
		oldLocalDir = resolvedOld
	}

	backend := firstNonEmpty(input.Backend, backendFromClient(client), cfg.Backend, config.BackendCD2)
	res := &SyncResult{
		OutputRoot: outputRoot,
		DryRun:     dryRun,
	}

	candidates := make([]VideoCandidate, 0, len(input.NewVideos))
	for _, v := range input.NewVideos {
		strmName := StrmFileNameForVideo(v.FileName)
		if strmName == "" {
			res.Stats.Errors++
			res.Warnings = append(res.Warnings, fmt.Sprintf("跳过无效新视频文件名: %q", v.FileName))
			continue
		}
		cloudPath := firstNonEmpty(v.CloudFilePath, joinCloudPath(input.NewCloudDir, v.FileName))
		candidates = append(candidates, VideoCandidate{
			CategoryID:     input.CategoryID,
			CloudTargetDir: input.NewCloudDir,
			RelDir:         input.NewRelDir,
			CloudFilePath:  cloudPath,
			FileID:         v.FileID,
			PickCode:       v.PickCode,
			FileName:       v.FileName,
			Size:           v.Size,
			Mtime:          v.Mtime,
			Backend:        backend,
			LocalDir:       newLocalDir,
			TargetStrmPath: filepath.Join(newLocalDir, strmName),
		})
	}

	res.Stats.TotalVideos = len(candidates)
	winners, skipped := ResolveStrmCollisions(candidates)
	res.Collisions = skipped
	res.Stats.SkippedCollisions = len(skipped)

	newStrmKeys := make(map[string]struct{}, len(winners))
	for _, w := range winners {
		newStrmKeys[normalizeTargetLockKey(w.TargetStrmPath)] = struct{}{}
	}

	// Remove stale old .strm files before/around rewriting.
	if len(input.OldVideoNames) > 0 {
		for _, oldName := range input.OldVideoNames {
			oldStrm := StrmFileNameForVideo(oldName)
			if oldStrm == "" {
				continue
			}
			oldPath := filepath.Join(oldLocalDir, oldStrm)
			if _, keep := newStrmKeys[normalizeTargetLockKey(oldPath)]; keep {
				continue
			}
			removeSingleStrmFile(outputRoot, oldPath, dryRun, res)
		}
	} else if normalizeTargetLockKey(oldLocalDir) != normalizeTargetLockKey(newLocalDir) {
		entries, readErr := os.ReadDir(oldLocalDir)
		if readErr == nil {
			for _, ent := range entries {
				if ent.IsDir() || !strings.EqualFold(filepath.Ext(ent.Name()), ".strm") {
					continue
				}
				oldPath := filepath.Join(oldLocalDir, ent.Name())
				if _, keep := newStrmKeys[normalizeTargetLockKey(oldPath)]; keep {
					continue
				}
				removeSingleStrmFile(outputRoot, oldPath, dryRun, res)
			}
		} else if !errors.Is(readErr, os.ErrNotExist) {
			res.Stats.Errors++
			res.Warnings = append(res.Warnings, fmt.Sprintf("读取旧 STRM 目录失败 (%s): %v", oldLocalDir, readErr))
		}
	}

	// Rename/move associated local subtitles if present.
	for _, pair := range input.SubtitleRenames {
		oldName := strings.TrimSpace(pair.OldName)
		newName := strings.TrimSpace(pair.NewName)
		if !isSafeSingleFileName(oldName) || !isSafeSingleFileName(newName) || !IsSubtitle(oldName) || !IsSubtitle(newName) {
			continue
		}
		_, absOldSub, errOld := resolvePathUnderRoot(outputRoot, filepath.Join(oldLocalDir, oldName))
		_, absNewSub, errNew := resolvePathUnderRoot(outputRoot, filepath.Join(newLocalDir, newName))
		if errOld != nil || errNew != nil || normalizeTargetLockKey(absOldSub) == normalizeTargetLockKey(absNewSub) {
			continue
		}
		st, statErr := os.Lstat(absOldSub)
		if statErr != nil || st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if dryRun {
			res.Stats.SubtitlesUpdated++
			continue
		}
		if mkErr := os.MkdirAll(filepath.Dir(absNewSub), 0o755); mkErr != nil {
			res.Stats.Errors++
			res.Warnings = append(res.Warnings, fmt.Sprintf("创建新字幕目录失败 (%s): %v", absNewSub, mkErr))
			continue
		}
		unlockOld := lockTargetPath(absOldSub)
		unlockNew := func() {}
		if normalizeTargetLockKey(absOldSub) != normalizeTargetLockKey(absNewSub) {
			unlockNew = lockTargetPath(absNewSub)
		}
		if rmErr := os.Rename(absOldSub, absNewSub); rmErr != nil {
			res.Stats.Errors++
			res.Warnings = append(res.Warnings, fmt.Sprintf("重命名本地字幕失败 (%s -> %s): %v", oldName, newName, rmErr))
		} else {
			res.Stats.SubtitlesUpdated++
		}
		unlockNew()
		unlockOld()
	}

	// Write or update new .strm files.
	for _, w := range winners {
		if err := ctx.Err(); err != nil {
			res.Incomplete = true
			return res, err
		}
		s.writeCandidate(ctx, cfg, outputRoot, w, dryRun, res)
	}

	// Optionally mirror any additional subtitles into the new directory.
	if cfg.Strm.SyncSubtitles && len(input.Subtitles) > 0 {
		var acc storage.FileAccessClient
		if fa, ok := client.(storage.FileAccessClient); ok {
			acc = fa
		}
		dlOpts := downloadOptsFromConfig(cfg)
		for _, sub := range input.Subtitles {
			if err := ctx.Err(); err != nil {
				res.Incomplete = true
				return res, err
			}
			subRes, subErr := SyncSubtitleLocal(
				ctx, outputRoot, newLocalDir,
				sub.FileName, sub.FileID, backend, sub.Size, cfg.Strm.MaxSubtitleMB,
				acc, dlOpts, dryRun, s.artifactCallback(),
			)
			if subErr != nil {
				if isFatalStorageErr(subErr) {
					res.Incomplete = true
					return res, subErr
				}
				res.Stats.Errors++
				res.Warnings = append(res.Warnings, fmt.Sprintf("同步字幕失败 (%s): %v", sub.FileName, subErr))
				continue
			}
			recordSubtitleAction(res, subRes.Action)
		}
	}

	if !dryRun && normalizeTargetLockKey(oldLocalDir) != normalizeTargetLockKey(newLocalDir) {
		res.Stats.EmptyDirsRemoved += pruneEmptyDirsUpward(outputRoot, oldLocalDir, outputRoot)
	}

	return res, nil
}

// RemoveStrmsForDir deletes only .strm files under the resolved local STRM directory
// and prunes directories that become empty without touching any non-.strm media/artwork files.
func (s *Service) RemoveStrmsForDir(
	cfg config.AppConfig,
	categoryID, cloudTargetDir, relDir string,
	dryRun bool,
) (*SyncResult, error) {
	outputRoot, err := ResolveOutputRoot(cfg)
	if err != nil {
		return nil, err
	}
	localDir, err := ResolveLocalDir(cfg, categoryID, cloudTargetDir, relDir)
	if err != nil {
		return nil, err
	}

	res := &SyncResult{
		OutputRoot: outputRoot,
		DryRun:     dryRun,
	}

	st, statErr := os.Stat(localDir)
	if errors.Is(statErr, os.ErrNotExist) {
		return res, nil
	}
	if statErr != nil {
		return res, statErr
	}
	if !st.IsDir() {
		return res, fmt.Errorf("目标本地 STRM 路径不是目录: %s", localDir)
	}

	var dirList []string
	walkErr := filepath.WalkDir(localDir, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			res.Stats.Errors++
			res.Warnings = append(res.Warnings, fmt.Sprintf("遍历目录失败 (%s): %v", p, wErr))
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			dirList = append(dirList, p)
			return nil
		}
		if strings.EqualFold(filepath.Ext(d.Name()), ".strm") {
			removeSingleStrmFile(outputRoot, p, dryRun, res)
		}
		return nil
	})
	if walkErr != nil {
		return res, walkErr
	}

	if !dryRun {
		sort.Slice(dirList, func(i, j int) bool {
			return len(dirList[i]) > len(dirList[j])
		})
		for _, d := range dirList {
			if !isStrictlyInsideDir(outputRoot, d) {
				continue
			}
			if os.Remove(d) == nil {
				res.Stats.EmptyDirsRemoved++
			}
		}
		parent := filepath.Dir(localDir)
		res.Stats.EmptyDirsRemoved += pruneEmptyDirsUpward(outputRoot, parent, outputRoot)
	}

	return res, nil
}

// Preview computes the target local .strm path and content in memory without disk or network I/O.
func (s *Service) Preview(cfg config.AppConfig, req PreviewRequest) (*PreviewResult, error) {
	return Preview(cfg, req)
}

// Preview computes the target local .strm path and content in memory without disk or network I/O.
func Preview(cfg config.AppConfig, req PreviewRequest) (*PreviewResult, error) {
	outputRoot, err := ResolveOutputRoot(cfg)
	if err != nil {
		return nil, err
	}

	var (
		localDir string
		relDir   string
	)
	if strings.TrimSpace(req.ExtraSubdir) != "" || strings.TrimSpace(req.ExtraRelSubDir) != "" {
		localDir, err = ResolveExtraDirLocalPath(outputRoot, req.ExtraSubdir, req.ExtraRelSubDir)
		if err != nil {
			return nil, err
		}
		relCheck, relErr := filepath.Rel(outputRoot, localDir)
		if relErr != nil {
			return nil, relErr
		}
		relDir = filepath.ToSlash(relCheck)
	} else {
		relDir, err = ResolveCategoryRelDir(cfg, req.CategoryID, req.CloudTargetDir, req.RelDir)
		if err != nil {
			return nil, err
		}
		localDir, err = SafeJoinUnderRoot(outputRoot, relDir)
		if err != nil {
			return nil, err
		}
	}

	fileName := strings.TrimSpace(req.FileName)
	if fileName == "" && strings.TrimSpace(req.CloudFilePath) != "" {
		fileName = path.Base(strings.ReplaceAll(strings.TrimSpace(req.CloudFilePath), `\`, "/"))
	}
	strmName := StrmFileNameForVideo(fileName)
	if strmName == "" {
		return nil, errors.New("缺少有效的视频文件名")
	}

	cloudFilePath := firstNonEmpty(req.CloudFilePath, joinCloudPath(req.CloudTargetDir, fileName))
	content, err := BuildStrmContent(cfg, ContentInput{
		Backend:       firstNonEmpty(req.Backend, cfg.Backend, config.BackendCD2),
		CloudFilePath: cloudFilePath,
		FileID:        req.FileID,
		PickCode:      req.PickCode,
		FileName:      fileName,
	})
	if err != nil {
		return nil, err
	}

	return &PreviewResult{
		OutputRoot:     outputRoot,
		RelDir:         relDir,
		LocalDir:       localDir,
		StrmFileName:   strmName,
		TargetStrmPath: filepath.Join(localDir, strmName),
		Content:        content,
	}, nil
}

func (s *Service) writeCandidate(
	ctx context.Context,
	cfg config.AppConfig,
	outputRoot string,
	w VideoCandidate,
	dryRun bool,
	res *SyncResult,
) {
	content, err := BuildStrmContent(cfg, ContentInput{
		Backend:       w.Backend,
		CloudFilePath: w.CloudFilePath,
		FileID:        w.FileID,
		PickCode:      w.PickCode,
		FileName:      w.FileName,
	})
	if err != nil {
		res.Stats.Errors++
		res.Warnings = append(res.Warnings, fmt.Sprintf("生成 STRM 内容失败 (%s): %v", w.FileName, err))
		return
	}

	wr, err := WriteStrmFile(ctx, outputRoot, w.TargetStrmPath, content, w.Mtime, dryRun, s.artifactCallback())
	if err != nil {
		res.Stats.Errors++
		res.Warnings = append(res.Warnings, fmt.Sprintf("写入 STRM 文件失败 (%s): %v", w.TargetStrmPath, err))
		return
	}
	switch wr.Action {
	case ActionCreated:
		res.Stats.Created++
	case ActionUpdated:
		res.Stats.Updated++
	case ActionUnchanged:
		res.Stats.Unchanged++
	}
}

func recordSubtitleAction(res *SyncResult, action string) {
	switch action {
	case ActionCreated:
		res.Stats.SubtitlesCreated++
	case ActionUpdated:
		res.Stats.SubtitlesUpdated++
	case ActionUnchanged:
		res.Stats.SubtitlesUnchanged++
	case ActionSkipped:
		res.Stats.SubtitlesSkipped++
	}
}

func validateStrmContentConfig(cfg config.AppConfig) error {
	mode := strings.ToLower(strings.TrimSpace(cfg.Strm.ContentMode))
	if mode == "" {
		mode = config.StrmContentKuraKeep302
	}
	switch mode {
	case config.StrmContentKuraKeep302:
		if strings.TrimSpace(cfg.Strm.PlaybackBaseURL) == "" {
			return errors.New("未配置 STRM 播放基础地址 (playback_base_url)")
		}
		if strings.TrimSpace(cfg.Strm.SignSecret) == "" {
			return errors.New("未配置 STRM 签名密钥 (sign_secret)，无法生成 kurakeep_302 播放地址")
		}
	case config.StrmContentURLPrefix:
		if strings.TrimSpace(cfg.Strm.URLPrefix) == "" {
			return errors.New("未配置 STRM URL 前缀 (url_prefix)")
		}
	case config.StrmContentPathReplace:
	default:
		return fmt.Errorf("不支持的 STRM 内容模式: %s", cfg.Strm.ContentMode)
	}
	return nil
}

func buildScanTargets(cfg config.AppConfig, outputRoot string, opts SyncStorageOptions) ([]scanTarget, error) {
	if targetDir := strings.TrimSpace(opts.TargetDir); targetDir != "" {
		normTarget := normalizeCloudPath(targetDir)
		// Match enabled categories by longest LibraryDir prefix.
		var bestCat *config.CategoryConfig
		bestCatPrefix := ""
		for _, cat := range cfg.EnabledCategories() {
			if strings.TrimSpace(cat.LibraryDir) == "" {
				continue
			}
			normLib := normalizeCloudPath(cat.LibraryDir)
			if _, matched := matchCloudPrefix(normTarget, normLib); matched {
				if bestCat == nil || len(normLib) > len(bestCatPrefix) {
					c := cat
					bestCat = &c
					bestCatPrefix = normLib
				}
			}
		}
		// Match enabled extra sync dirs by longest CloudDir prefix.
		var bestExtra *config.StrmExtraSyncDir
		bestExtraPrefix := ""
		for _, extra := range cfg.Strm.ExtraSyncDirs {
			if !extra.Enabled || strings.TrimSpace(extra.CloudDir) == "" {
				continue
			}
			normCloud := normalizeCloudPath(extra.CloudDir)
			if _, matched := matchCloudPrefix(normTarget, normCloud); matched {
				if bestExtra == nil || len(normCloud) > len(bestExtraPrefix) {
					e := extra
					bestExtra = &e
					bestExtraPrefix = normCloud
				}
			}
		}

		if bestExtra != nil && (bestCat == nil || len(bestExtraPrefix) > len(bestCatPrefix)) {
			suffix, _ := matchCloudPrefix(normTarget, bestExtraPrefix)
			effectiveSub := bestExtra.LocalSubdir
			if effectiveSub == "" {
				effectiveSub = sanitizeSingleDirSegment(path.Base(bestExtraPrefix))
			}
			if suffix != "" {
				if effectiveSub != "" {
					effectiveSub = effectiveSub + "/" + suffix
				} else {
					effectiveSub = suffix
				}
			}
			scopeDir, err := ResolveExtraDirLocalPath(outputRoot, effectiveSub, "")
			if err != nil {
				return nil, err
			}
			return []scanTarget{{
				kind:          "extra",
				cloudRoot:     targetDir,
				extraLocalDir: effectiveSub,
				scopeLocalDir: scopeDir,
			}}, nil
		}

		catID := strings.TrimSpace(opts.CategoryID)
		baseRel := ""
		if bestCat != nil {
			catID = bestCat.ID
			if suffix, matched := matchCloudPrefix(normTarget, bestCatPrefix); matched && suffix != "" {
				baseRel = suffix
			}
		}
		scopeRel, err := ResolveCategoryRelDir(cfg, catID, targetDir, baseRel)
		if err != nil {
			return nil, err
		}
		scopeDir := outputRoot
		if scopeRel != "" {
			scopeDir, err = SafeJoinUnderRoot(outputRoot, scopeRel)
			if err != nil {
				return nil, err
			}
		}
		kind := "custom"
		if bestCat != nil {
			kind = "category"
		}
		return []scanTarget{{
			kind:           kind,
			categoryID:     catID,
			cloudRoot:      targetDir,
			baseRelFromLib: baseRel,
			scopeLocalDir:  scopeDir,
		}}, nil
	}

	if catID := strings.TrimSpace(opts.CategoryID); catID != "" {
		cat, ok := cfg.CategoryByID(catID)
		if !ok || strings.TrimSpace(cat.LibraryDir) == "" {
			return nil, fmt.Errorf("分类 %q 不存在或未配置媒体库目录", catID)
		}
		scopeRel, err := ResolveCategoryRelDir(cfg, cat.ID, cat.LibraryDir, "")
		if err != nil {
			return nil, err
		}
		scopeDir := outputRoot
		if scopeRel != "" {
			scopeDir, err = SafeJoinUnderRoot(outputRoot, scopeRel)
			if err != nil {
				return nil, err
			}
		}
		return []scanTarget{{
			kind:          "category",
			categoryID:    cat.ID,
			cloudRoot:     cat.LibraryDir,
			scopeLocalDir: scopeDir,
		}}, nil
	}

	if extraID := strings.TrimSpace(opts.ExtraDirID); extraID != "" {
		for _, extra := range cfg.Strm.ExtraSyncDirs {
			if strings.EqualFold(strings.TrimSpace(extra.ID), extraID) {
				if strings.TrimSpace(extra.CloudDir) == "" {
					return nil, fmt.Errorf("额外同步目录 %q 未配置云端目录", extraID)
				}
				sub := extra.LocalSubdir
				if sub == "" {
					sub = sanitizeSingleDirSegment(path.Base(normalizeCloudPath(extra.CloudDir)))
				}
				scopeDir := outputRoot
				if sub != "" {
					var err error
					scopeDir, err = ResolveExtraDirLocalPath(outputRoot, sub, "")
					if err != nil {
						return nil, err
					}
				}
				return []scanTarget{{
					kind:          "extra",
					cloudRoot:     extra.CloudDir,
					extraLocalDir: sub,
					scopeLocalDir: scopeDir,
				}}, nil
			}
		}
		return nil, fmt.Errorf("额外同步目录 %q 不存在", extraID)
	}

	var targets []scanTarget
	for _, cat := range cfg.EnabledCategories() {
		if strings.TrimSpace(cat.LibraryDir) == "" {
			continue
		}
		scopeRel, err := ResolveCategoryRelDir(cfg, cat.ID, cat.LibraryDir, "")
		if err != nil {
			return nil, err
		}
		scopeDir := outputRoot
		if scopeRel != "" {
			scopeDir, err = SafeJoinUnderRoot(outputRoot, scopeRel)
			if err != nil {
				return nil, err
			}
		}
		targets = append(targets, scanTarget{
			kind:          "category",
			categoryID:    cat.ID,
			cloudRoot:     cat.LibraryDir,
			scopeLocalDir: scopeDir,
		})
	}

	for _, extra := range cfg.Strm.ExtraSyncDirs {
		if !extra.Enabled || strings.TrimSpace(extra.CloudDir) == "" {
			continue
		}
		sub := extra.LocalSubdir
		if sub == "" {
			sub = sanitizeSingleDirSegment(path.Base(normalizeCloudPath(extra.CloudDir)))
		}
		scopeDir := outputRoot
		if sub != "" {
			var err error
			scopeDir, err = ResolveExtraDirLocalPath(outputRoot, sub, "")
			if err != nil {
				return nil, err
			}
		}
		targets = append(targets, scanTarget{
			kind:          "extra",
			cloudRoot:     extra.CloudDir,
			extraLocalDir: sub,
			scopeLocalDir: scopeDir,
		})
	}

	return targets, nil
}

func resolveScanTargetLocalDir(
	cfg config.AppConfig,
	outputRoot string,
	target scanTarget,
	cloudDir, relSubPath string,
) (string, error) {
	if target.kind == "extra" {
		if target.extraLocalDir == "" && relSubPath == "" {
			fallback := sanitizeSingleDirSegment(path.Base(normalizeCloudPath(target.cloudRoot)))
			if fallback == "" {
				fallback = "extra"
			}
			return ResolveExtraDirLocalPath(outputRoot, fallback, "")
		}
		return ResolveExtraDirLocalPath(outputRoot, target.extraLocalDir, relSubPath)
	}
	fullRel := relSubPath
	if target.baseRelFromLib != "" {
		if fullRel != "" {
			fullRel = target.baseRelFromLib + "/" + fullRel
		} else {
			fullRel = target.baseRelFromLib
		}
	}
	if fullRel == "" && target.kind == "custom" {
		if rel, err := ResolveCategoryRelDir(cfg, target.categoryID, cloudDir, ""); err == nil && rel == "" {
			if base := sanitizeSingleDirSegment(path.Base(normalizeCloudPath(cloudDir))); base != "" {
				fullRel = base
			}
		}
	}
	return ResolveLocalDir(cfg, target.categoryID, cloudDir, fullRel)
}

func buildExcludeNameSet(cfg config.AppConfig) map[string]struct{} {
	set := map[string]struct{}{
		".kurakeep_recycle": {},
	}
	if rec := strings.ToLower(strings.TrimSpace(cfg.Replacement.RecycleDir)); rec != "" {
		set[rec] = struct{}{}
	}
	for _, raw := range cfg.Strm.ExcludeNames {
		if name := strings.ToLower(strings.TrimSpace(raw)); name != "" {
			set[name] = struct{}{}
		}
	}
	return set
}

func cleanOrphanStrms(
	ctx context.Context,
	outputRoot string,
	scopeLocalDirs []string,
	expectedStrmKeys map[string]struct{},
	dryRun bool,
	res *SyncResult,
) {
	for _, scopeDir := range scopeLocalDirs {
		if ctx.Err() != nil {
			res.Incomplete = true
			return
		}
		st, err := os.Stat(scopeDir)
		if errors.Is(err, os.ErrNotExist) || err != nil || !st.IsDir() {
			continue
		}

		var candidateSubdirs []string
		_ = filepath.WalkDir(scopeDir, func(p string, d fs.DirEntry, wErr error) error {
			if ctx.Err() != nil {
				res.Incomplete = true
				return ctx.Err()
			}
			if wErr != nil {
				res.Stats.Errors++
				res.Warnings = append(res.Warnings, fmt.Sprintf("扫描本地目录失败 (%s): %v", p, wErr))
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				if normalizeTargetLockKey(p) != normalizeTargetLockKey(scopeDir) && isStrictlyInsideDir(outputRoot, p) {
					candidateSubdirs = append(candidateSubdirs, p)
				}
				return nil
			}
			// Safety guardrail: ONLY remove orphan .strm files. Never remove real videos, posters, NFOs, or subtitles.
			if !strings.EqualFold(filepath.Ext(d.Name()), ".strm") {
				return nil
			}
			if _, ok := expectedStrmKeys[normalizeTargetLockKey(p)]; ok {
				return nil
			}
			removeSingleStrmFile(outputRoot, p, dryRun, res)
			return nil
		})

		if !dryRun && len(candidateSubdirs) > 0 {
			sort.Slice(candidateSubdirs, func(i, j int) bool {
				return len(candidateSubdirs[i]) > len(candidateSubdirs[j])
			})
			for _, dir := range candidateSubdirs {
				if !isStrictlyInsideDir(scopeDir, dir) || !isStrictlyInsideDir(outputRoot, dir) {
					continue
				}
				if os.Remove(dir) == nil {
					res.Stats.EmptyDirsRemoved++
				}
			}
		}
	}
}

func removeSingleStrmFile(outputRoot, targetPath string, dryRun bool, res *SyncResult) {
	_, absTarget, err := resolvePathUnderRoot(outputRoot, targetPath)
	if err != nil {
		res.Stats.Errors++
		res.Warnings = append(res.Warnings, fmt.Sprintf("拒绝删除越界 STRM (%s): %v", targetPath, err))
		return
	}
	if !strings.EqualFold(filepath.Ext(absTarget), ".strm") {
		return
	}
	st, statErr := os.Lstat(absTarget)
	if errors.Is(statErr, os.ErrNotExist) {
		return
	}
	if statErr != nil || st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return
	}
	if dryRun {
		res.Stats.OrphansRemoved++
		return
	}
	unlock := lockTargetPath(absTarget)
	defer unlock()
	if rmErr := os.Remove(absTarget); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		res.Stats.Errors++
		res.Warnings = append(res.Warnings, fmt.Sprintf("删除 STRM 失败 (%s): %v", absTarget, rmErr))
		return
	}
	res.Stats.OrphansRemoved++
}

func pruneEmptyDirsUpward(outputRoot, startDir, stopAtDir string) int {
	removed := 0
	cur := filepath.Clean(startDir)
	absOut := filepath.Clean(outputRoot)
	absStop := filepath.Clean(stopAtDir)
	for cur != "" && cur != "." {
		if normalizeTargetLockKey(cur) == normalizeTargetLockKey(absOut) ||
			normalizeTargetLockKey(cur) == normalizeTargetLockKey(absStop) ||
			!isStrictlyInsideDir(absOut, cur) {
			break
		}
		if os.Remove(cur) != nil {
			break
		}
		removed++
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return removed
}

func downloadOptsFromConfig(cfg config.AppConfig) storage.DownloadOptions {
	return storage.DownloadOptions{
		Cd2HttpBaseURL:   cfg.Cover.Cd2HttpBaseURL,
		LocalMountPrefix: cfg.Cover.LocalMountPrefix,
	}
}

func backendFromClient(client storage.Client) string {
	if client == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(client.BackendName()))
}

func isFatalStorageErr(err error) bool {
	if err == nil {
		return false
	}
	var stopErr *storage.StopRunError
	return errors.As(err, &stopErr) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
