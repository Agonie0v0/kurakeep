package cover

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// Service manages local cover cache, ffmpeg capture, and delivery to STRM directories and cloud storage.
type Service struct {
	cacheDir string
	capturer *Capturer
}

// NewService constructs a cover Service storing cached thumbnails inside {dataDir}/covers.
func NewService(dataDir string) *Service {
	base := strings.TrimSpace(dataDir)
	if base == "" {
		base = "./data"
	}
	return &Service{
		cacheDir: filepath.Join(base, "covers"),
		capturer: NewCapturer(),
	}
}

// FFmpegAvailable reports whether ffmpeg is available in the runtime environment.
func (s *Service) FFmpegAvailable() bool {
	if s == nil || s.capturer == nil {
		return false
	}
	return s.capturer.Available()
}

// CaptureAt extracts a single frame at sec from src.
func (s *Service) CaptureAt(ctx context.Context, src *storage.DownloadSource, sec float64) (image.Image, error) {
	if s == nil || s.capturer == nil {
		return nil, errors.New("cover service unavailable")
	}
	return s.capturer.CaptureAt(ctx, src, sec)
}

// CaptureBest captures and selects the highest scoring frame from src.
func (s *Service) CaptureBest(ctx context.Context, src *storage.DownloadSource, percents []int) (image.Image, float64, error) {
	if s == nil || s.capturer == nil {
		return nil, 0, errors.New("cover service unavailable")
	}
	return s.capturer.CaptureBest(ctx, src, percents)
}

// ProbeMediaInfo probes video dimensions, codec, bitrate, and duration via ffprobe.
func (s *Service) ProbeMediaInfo(ctx context.Context, src *storage.DownloadSource) (*MediaProbeInfo, error) {
	if s == nil || s.capturer == nil {
		return nil, errors.New("cover service unavailable")
	}
	return s.capturer.ProbeMediaInfo(ctx, src)
}

// CaptureBestDetailed captures frames, selects the best cover, probes metadata, and optionally runs anti-fake analysis.
func (s *Service) CaptureBestDetailed(ctx context.Context, src *storage.DownloadSource, percents []int, checkAntiFake bool) (*CaptureResult, error) {
	if s == nil || s.capturer == nil {
		return nil, errors.New("cover service unavailable")
	}
	return s.capturer.CaptureBestDetailed(ctx, src, percents, checkAntiFake)
}

// CaptureBestWithOptions captures frames with configurable early-stop, concurrency, and ffprobe skipping.
func (s *Service) CaptureBestWithOptions(ctx context.Context, src *storage.DownloadSource, percents []int, opts CaptureOptions) (*CaptureResult, error) {
	if s == nil || s.capturer == nil {
		return nil, errors.New("cover service unavailable")
	}
	return s.capturer.CaptureBestWithOptions(ctx, src, percents, opts)
}

// CachePosterName returns the canonical cached poster filename for a history record.
func CachePosterName(historyID int64) string {
	return fmt.Sprintf("h_%d_poster.jpg", historyID)
}

func cacheFanartName(historyID int64) string {
	return fmt.Sprintf("h_%d_fanart.jpg", historyID)
}

// SaveCache writes posterJPEG (and optional fanartJPEG) to {dataDir}/covers for WebUI serving.
func (s *Service) SaveCache(historyID int64, posterJPEG, fanartJPEG []byte) (string, error) {
	if s == nil || s.cacheDir == "" {
		return "", errors.New("cache directory is empty")
	}
	if historyID <= 0 || len(posterJPEG) == 0 {
		return "", errors.New("invalid history ID or empty poster data")
	}
	if err := os.MkdirAll(s.cacheDir, 0o755); err != nil {
		return "", err
	}
	posterName := CachePosterName(historyID)
	if err := os.WriteFile(filepath.Join(s.cacheDir, posterName), posterJPEG, 0o644); err != nil {
		return "", err
	}
	if len(fanartJPEG) > 0 {
		_ = os.WriteFile(filepath.Join(s.cacheDir, cacheFanartName(historyID)), fanartJPEG, 0o644)
	}
	return posterName, nil
}

// ReadCache reads a cached cover file from cacheDir with strict filename-only traversal protection.
func (s *Service) ReadCache(coverFile string) ([]byte, error) {
	if s == nil || s.cacheDir == "" {
		return nil, os.ErrNotExist
	}
	cleaned := strings.TrimSpace(coverFile)
	if cleaned == "" || strings.ContainsAny(cleaned, `/\`) || cleaned == "." || cleaned == ".." || filepath.Base(cleaned) != cleaned {
		return nil, errors.New("非法封面文件名")
	}
	return os.ReadFile(filepath.Join(s.cacheDir, cleaned))
}

// ResolveLocalStrmDir safely resolves relDir under localStrmRoot, preventing directory traversal.
func ResolveLocalStrmDir(localStrmRoot, relDir string) (string, error) {
	root := strings.TrimSpace(localStrmRoot)
	if root == "" {
		return "", errors.New("未配置本地 STRM 封面根目录")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	cleanRel := strings.Trim(strings.ReplaceAll(strings.TrimSpace(relDir), `\`, "/"), "/")
	if cleanRel == "" {
		return "", errors.New("缺少影片相对目录名")
	}
	target := filepath.Join(absRoot, filepath.FromSlash(cleanRel))
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	relCheck, err := filepath.Rel(absRoot, absTarget)
	if err != nil || relCheck == "." || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("拒绝写入越界路径: %s", relDir)
	}
	return absTarget, nil
}

// ReadLocalStrmPoster tries reading poster.jpg from localStrmRoot/{relDir}/poster.jpg as cache fallback.
func (s *Service) ReadLocalStrmPoster(localStrmRoot, relDir string) ([]byte, error) {
	dir, err := ResolveLocalStrmDir(localStrmRoot, relDir)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(dir, "poster.jpg"))
}

func isFatalCloudUploadErr(err error) bool {
	if err == nil {
		return false
	}
	var stopErr *storage.StopRunError
	return errors.As(err, &stopErr) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded)
}

// Deliver writes poster/fanart to local STRM directory and/or uploads them to cloud storage according to cfg.Mode.
func (s *Service) Deliver(
	ctx context.Context,
	cfg config.CoverConfig,
	relDir string,
	targetDirID string,
	posterJPEG []byte,
	fanartJPEG []byte,
	client storage.Client,
	pacer *storage.Pacer,
) (delivered []string, warnings []string) {
	delivered, warnings, _ = s.DeliverWithError(ctx, cfg, relDir, targetDirID, posterJPEG, fanartJPEG, client, pacer)
	return delivered, warnings
}

func uploadOrReplaceCloudFile(
	ctx context.Context,
	client storage.Client,
	targetDirID, fileName string,
	data []byte,
	pacer *storage.Pacer,
) (id string, created bool, warnings []string, err error) {
	if rc, ok := client.(storage.FileReplaceClient); ok {
		res, rerr := rc.ReplaceFile(ctx, targetDirID, fileName, data, storage.OverwriteOverwrite, pacer)
		return res.ID, res.Action == storage.ReplaceActionCreated, res.Warnings, rerr
	}
	uploader, ok := client.(storage.FileUploadClient)
	if !ok {
		return "", false, nil, errors.New("当前存储客户端不支持文件上传")
	}
	id, err = uploader.UploadFile(ctx, targetDirID, fileName, data, pacer)
	return id, err == nil, nil, err
}

func supportsCloudFileUpload(client storage.Client) bool {
	if client == nil {
		return false
	}
	if _, ok := client.(storage.FileReplaceClient); ok {
		return true
	}
	_, ok := client.(storage.FileUploadClient)
	return ok
}

// DeliverWithError writes poster/fanart according to cfg.Mode and surfaces fatal cloud stop/cancellation errors,
// aborting any remaining cloud uploads immediately when *storage.StopRunError or context cancellation occurs.
func (s *Service) DeliverWithError(
	ctx context.Context,
	cfg config.CoverConfig,
	relDir string,
	targetDirID string,
	posterJPEG []byte,
	fanartJPEG []byte,
	client storage.Client,
	pacer *storage.Pacer,
) (delivered []string, warnings []string, fatalErr error) {
	if len(posterJPEG) == 0 {
		return nil, nil, nil
	}

	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode == "" {
		mode = config.CoverModeLocalStrm
	}

	wantLocal := mode == config.CoverModeLocalStrm || mode == config.CoverModeBoth
	wantCloud := mode == config.CoverModeCloud || mode == config.CoverModeBoth

	if wantLocal {
		if strings.TrimSpace(cfg.LocalStrmRoot) == "" {
			if mode == config.CoverModeLocalStrm {
				warnings = append(warnings, "未设置本地 STRM 封面目录，已仅保存在 WebUI 缓存")
			}
		} else {
			destDir, err := ResolveLocalStrmDir(cfg.LocalStrmRoot, relDir)
			if err != nil {
				warnings = append(warnings, "本地 STRM 目录解析失败: "+err.Error())
			} else if err := os.MkdirAll(destDir, 0o755); err != nil {
				warnings = append(warnings, "创建本地 STRM 封面目录失败: "+err.Error())
			} else {
				posterPath := filepath.Join(destDir, "poster.jpg")
				if err := writeLocalFile(ctx, cfg.LocalStrmRoot, posterPath, posterJPEG, storage.OverwriteOverwrite); err != nil {
					warnings = append(warnings, "写入本地 poster.jpg 失败: "+err.Error())
				} else {
					delivered = append(delivered, "poster.jpg")
				}
				if len(fanartJPEG) > 0 {
					fanartPath := filepath.Join(destDir, "fanart.jpg")
					if err := writeLocalFile(ctx, cfg.LocalStrmRoot, fanartPath, fanartJPEG, storage.OverwriteOverwrite); err != nil {
						warnings = append(warnings, "写入本地 fanart.jpg 失败: "+err.Error())
					} else {
						delivered = append(delivered, "fanart.jpg")
					}
				}
			}
		}
	}

	if wantCloud {
		if ctx != nil && ctx.Err() != nil {
			fatalErr = ctx.Err()
			warnings = append(warnings, fmt.Sprintf("[中断] 任务已取消或超时，已中止云端封面上传: %v", fatalErr))
			return delivered, warnings, fatalErr
		}
		if targetDirID == "" {
			warnings = append(warnings, "缺少云端目标目录 ID，跳过上传封面到网盘")
		} else if !supportsCloudFileUpload(client) {
			warnings = append(warnings, "当前存储客户端不支持文件上传")
		} else {
			if id, created, warns, err := uploadOrReplaceCloudFile(ctx, client, targetDirID, "poster.jpg", posterJPEG, pacer); err != nil {
				warnings = append(warnings, warns...)
				if isFatalCloudUploadErr(err) {
					warnings = append(warnings, fmt.Sprintf("[中断] 云端上传已中止 (poster.jpg): %v", err))
					return delivered, warnings, err
				}
				warnings = append(warnings, "上传云端 poster.jpg 失败: "+err.Error())
			} else {
				warnings = append(warnings, warns...)
				if created {
					recordArtifact(ctx, "", id, posterJPEG)
				}
				delivered = append(delivered, "cloud:poster.jpg")
			}
			if len(fanartJPEG) > 0 {
				if ctx != nil && ctx.Err() != nil {
					fatalErr = ctx.Err()
					warnings = append(warnings, fmt.Sprintf("[中断] 任务已取消或超时，已中止云端 fanart.jpg 上传: %v", fatalErr))
					return delivered, warnings, fatalErr
				}
				if id, created, warns, err := uploadOrReplaceCloudFile(ctx, client, targetDirID, "fanart.jpg", fanartJPEG, pacer); err != nil {
					warnings = append(warnings, warns...)
					if isFatalCloudUploadErr(err) {
						warnings = append(warnings, fmt.Sprintf("[中断] 云端上传已中止 (fanart.jpg): %v", err))
						return delivered, warnings, err
					}
					warnings = append(warnings, "上传云端 fanart.jpg 失败: "+err.Error())
				} else {
					warnings = append(warnings, warns...)
					if created {
						recordArtifact(ctx, "", id, fanartJPEG)
					}
					delivered = append(delivered, "cloud:fanart.jpg")
				}
			}
		}
	}

	return delivered, warnings, nil
}

// DeliverNFO writes movie.nfo to the local STRM directory and/or uploads it to cloud storage according to cfg.Mode.
func (s *Service) DeliverNFO(
	ctx context.Context,
	cfg config.CoverConfig,
	relDir string,
	targetDirID string,
	nfoXML []byte,
	client storage.Client,
	pacer *storage.Pacer,
) (delivered []string, warnings []string) {
	delivered, warnings, _ = s.DeliverNFOWithError(ctx, cfg, relDir, targetDirID, nfoXML, client, pacer)
	return delivered, warnings
}

// DeliverNFOWithError writes movie.nfo according to cfg.Mode and surfaces fatal cloud stop/cancellation errors.
func (s *Service) DeliverNFOWithError(
	ctx context.Context,
	cfg config.CoverConfig,
	relDir string,
	targetDirID string,
	nfoXML []byte,
	client storage.Client,
	pacer *storage.Pacer,
) (delivered []string, warnings []string, fatalErr error) {
	return s.DeliverNamedNFOWithError(ctx, cfg, relDir, targetDirID, "movie.nfo", nfoXML, client, pacer)
}

// DeliverNamedPosterWithError writes a named poster file (e.g. "<videoStem>-poster.jpg") according to cfg.Mode
// using the same local_strm / cloud / both delivery and artifact tracking semantics as DeliverWithError.
func (s *Service) DeliverNamedPosterWithError(
	ctx context.Context,
	cfg config.CoverConfig,
	relDir string,
	targetDirID string,
	fileName string,
	posterJPEG []byte,
	client storage.Client,
	pacer *storage.Pacer,
) (delivered []string, warnings []string, fatalErr error) {
	name := strings.TrimSpace(fileName)
	if name == "" {
		name = "poster.jpg"
	}
	return s.deliverNamedFileWithError(ctx, cfg, relDir, targetDirID, name, posterJPEG, client, pacer)
}

// DeliverNamedNFOWithError writes a named NFO file (e.g. "<videoStem>.nfo" or "movie.nfo") according to cfg.Mode
// using the same local_strm / cloud / both delivery and artifact tracking semantics as DeliverNFOWithError.
func (s *Service) DeliverNamedNFOWithError(
	ctx context.Context,
	cfg config.CoverConfig,
	relDir string,
	targetDirID string,
	fileName string,
	nfoXML []byte,
	client storage.Client,
	pacer *storage.Pacer,
) (delivered []string, warnings []string, fatalErr error) {
	name := strings.TrimSpace(fileName)
	if name == "" {
		name = "movie.nfo"
	}
	return s.deliverNamedFileWithError(ctx, cfg, relDir, targetDirID, name, nfoXML, client, pacer)
}

func (s *Service) deliverNamedFileWithError(
	ctx context.Context,
	cfg config.CoverConfig,
	relDir string,
	targetDirID string,
	fileName string,
	data []byte,
	client storage.Client,
	pacer *storage.Pacer,
) (delivered []string, warnings []string, fatalErr error) {
	if len(data) == 0 {
		return nil, nil, nil
	}
	cleanName := strings.TrimSpace(fileName)
	if cleanName == "" || strings.ContainsAny(cleanName, "/\\\x00") || cleanName == "." || cleanName == ".." || filepath.Base(cleanName) != cleanName {
		return nil, []string{fmt.Sprintf("非法文件名: %q", fileName)}, nil
	}

	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode == "" {
		mode = config.CoverModeLocalStrm
	}

	wantLocal := mode == config.CoverModeLocalStrm || mode == config.CoverModeBoth
	wantCloud := mode == config.CoverModeCloud || mode == config.CoverModeBoth

	if wantLocal {
		if strings.TrimSpace(cfg.LocalStrmRoot) == "" {
			if mode == config.CoverModeLocalStrm {
				warnings = append(warnings, fmt.Sprintf("未设置本地 STRM 封面目录，跳过写入本地 %s", cleanName))
			}
		} else {
			destDir, err := ResolveLocalStrmDir(cfg.LocalStrmRoot, relDir)
			if err != nil {
				warnings = append(warnings, "本地 STRM 目录解析失败: "+err.Error())
			} else if err := os.MkdirAll(destDir, 0o755); err != nil {
				warnings = append(warnings, "创建本地 STRM 目录失败: "+err.Error())
			} else {
				dstPath := filepath.Join(destDir, cleanName)
				if err := writeLocalFile(ctx, cfg.LocalStrmRoot, dstPath, data, storage.OverwriteOverwrite); err != nil {
					warnings = append(warnings, fmt.Sprintf("写入本地 %s 失败: %v", cleanName, err))
				} else {
					delivered = append(delivered, cleanName)
				}
			}
		}
	}

	if wantCloud {
		if ctx != nil && ctx.Err() != nil {
			fatalErr = ctx.Err()
			warnings = append(warnings, fmt.Sprintf("[中断] 任务已取消或超时，已中止云端 %s 上传: %v", cleanName, fatalErr))
			return delivered, warnings, fatalErr
		}
		if targetDirID == "" {
			warnings = append(warnings, fmt.Sprintf("缺少云端目标目录 ID，跳过上传 %s 到网盘", cleanName))
		} else if !supportsCloudFileUpload(client) {
			warnings = append(warnings, "当前存储客户端不支持文件上传")
		} else {
			if id, created, warns, err := uploadOrReplaceCloudFile(ctx, client, targetDirID, cleanName, data, pacer); err != nil {
				warnings = append(warnings, warns...)
				if isFatalCloudUploadErr(err) {
					warnings = append(warnings, fmt.Sprintf("[中断] 云端上传已中止 (%s): %v", cleanName, err))
					return delivered, warnings, err
				}
				warnings = append(warnings, fmt.Sprintf("上传云端 %s 失败: %v", cleanName, err))
			} else {
				warnings = append(warnings, warns...)
				if created {
					recordArtifact(ctx, "", id, data)
				}
				delivered = append(delivered, "cloud:"+cleanName)
			}
		}
	}

	return delivered, warnings, nil
}

// RenameLocalStrmDir renames a local STRM directory (and its cover/NFO sidecars) during stock library rewash.
// If localStrmRoot is empty or the old directory does not exist, it returns nil without error.
func (s *Service) RenameLocalStrmDir(localStrmRoot, oldRelDir, newRelDir string) error {
	if strings.TrimSpace(localStrmRoot) == "" {
		return nil
	}
	oldDir, err := ResolveLocalStrmDir(localStrmRoot, oldRelDir)
	if err != nil {
		return err
	}
	newDir, err := ResolveLocalStrmDir(localStrmRoot, newRelDir)
	if err != nil {
		return err
	}
	if oldDir == newDir {
		return nil
	}

	oldInfo, err := os.Stat(oldDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !oldInfo.IsDir() {
		return fmt.Errorf("源本地 STRM 路径不是目录: %s", oldRelDir)
	}

	if err := os.MkdirAll(filepath.Dir(newDir), 0o755); err != nil {
		return err
	}

	newInfo, newErr := os.Stat(newDir)
	if errors.Is(newErr, os.ErrNotExist) {
		return os.Rename(oldDir, newDir)
	}
	if newErr != nil {
		return newErr
	}
	if os.SameFile(oldInfo, newInfo) {
		return os.Rename(oldDir, newDir)
	}
	if !newInfo.IsDir() {
		return fmt.Errorf("目标本地 STRM 路径已存在且不是目录: %s", newRelDir)
	}

	// Target directory already exists: recursively merge files and subdirectories from oldDir into newDir.
	return mergeMoveDir(oldDir, newDir)
}

func mergeMoveDir(srcDir, dstDir string) error {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	for _, entry := range entries {
		srcPath := filepath.Join(srcDir, entry.Name())
		dstPath := filepath.Join(dstDir, entry.Name())
		srcInfo, err := entry.Info()
		if err != nil {
			return err
		}
		dstInfo, dstErr := os.Lstat(dstPath)
		if errors.Is(dstErr, os.ErrNotExist) {
			if err := os.Rename(srcPath, dstPath); err != nil {
				return err
			}
			continue
		}
		if dstErr != nil {
			return dstErr
		}
		if srcInfo.IsDir() {
			if !dstInfo.IsDir() {
				return fmt.Errorf("无法合并本地 STRM 子目录到同名文件: %s", dstPath)
			}
			if err := mergeMoveDir(srcPath, dstPath); err != nil {
				return err
			}
			continue
		}
		if dstInfo.IsDir() {
			return fmt.Errorf("无法将本地 STRM 文件覆盖到同名目录: %s", dstPath)
		}
		if err := os.Remove(dstPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Rename(srcPath, dstPath); err != nil {
			return err
		}
	}
	return os.Remove(srcDir)
}

// ModeMetadataDir stores artifacts in a dedicated metadata directory tree (cfg.Artwork.MetadataRoot) instead of
// next to the media/STRM files.
const ModeMetadataDir = config.CoverModeMetadataDir

// CleanArtifactPath validates a slash-separated artifact path relative to a movie directory
// (for example "poster.jpg" or "extrafanart/extrafanart-1.jpg") and returns it normalized.
// Absolute paths, drive letters, empty/"."/".." segments and control characters are rejected.
func CleanArtifactPath(rel string) (string, error) {
	s := strings.ReplaceAll(strings.TrimSpace(rel), `\`, "/")
	if s == "" || strings.HasPrefix(s, "/") {
		return "", fmt.Errorf("非法产物路径: %q", rel)
	}
	segs := strings.Split(s, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, ":*?\"<>|\x00") || strings.TrimSpace(seg) != seg {
			return "", fmt.Errorf("非法产物路径: %q", rel)
		}
		for _, r := range seg {
			if r < 0x20 {
				return "", fmt.Errorf("非法产物路径: %q", rel)
			}
		}
	}
	return strings.Join(segs, "/"), nil
}

// DeliverArtifact writes one generated artifact (poster.jpg, thumb.jpg, fanart.jpg, movie.nfo, trailer.mp4,
// subtitles, or nested files such as extrafanart/extrafanart-1.jpg) according to mode:
//
//   - local_strm   : localStrmRoot/relDir/relFilePath
//   - metadata_dir : metadataRoot/relDir/relFilePath only
//   - cloud        : targetDirID/relFilePath through client (nested directories are created)
//   - both         : local_strm + cloud
//
// overwrite is a storage.OverwritePolicy name: "fail_if_exists" (default for unknown values), "fill_missing" or
// "overwrite". Cloud writes use storage.FileReplaceClient when implemented (115, CD2 and local clients: backup,
// upload, verify, delete backup, restore on failure) and otherwise the generic storage.ReplaceFile.
//
// delivered lists artifacts that are present at the destination afterwards ("poster.jpg" for local_strm,
// "metadata:poster.jpg" for metadata_dir, "cloud:poster.jpg" for cloud); files kept under fill_missing count as
// present. fatalErr is non-nil only for cancellation or *storage.StopRunError, in which case callers must stop.
func (s *Service) DeliverArtifact(
	ctx context.Context,
	localStrmRoot, metadataRoot, mode, relDir, targetDirID, relFilePath string,
	data []byte,
	overwrite string,
	client storage.Client,
	pacer *storage.Pacer,
) (delivered []string, warnings []string, fatalErr error) {
	if len(data) == 0 {
		return nil, nil, nil
	}
	cleanFile, err := CleanArtifactPath(relFilePath)
	if err != nil {
		return nil, []string{err.Error()}, nil
	}
	policy := storage.NormalizeOverwritePolicy(overwrite)

	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = config.CoverModeLocalStrm
	}
	wantLocal := mode == config.CoverModeLocalStrm || mode == config.CoverModeBoth
	wantMeta := mode == ModeMetadataDir
	wantCloud := mode == config.CoverModeCloud || mode == config.CoverModeBoth

	if wantLocal {
		if strings.TrimSpace(localStrmRoot) == "" {
			if mode == config.CoverModeLocalStrm {
				warnings = append(warnings, fmt.Sprintf("未设置本地 STRM 目录，跳过写入 %s", cleanFile))
			}
		} else if ok, warn := writeLocalArtifact(ctx, localStrmRoot, relDir, cleanFile, data, policy); warn != "" {
			warnings = append(warnings, warn)
		} else if ok {
			delivered = append(delivered, cleanFile)
		}
	}

	if wantMeta {
		if strings.TrimSpace(metadataRoot) == "" {
			warnings = append(warnings, fmt.Sprintf("未设置元数据目录 (metadata_dir)，跳过写入 %s", cleanFile))
		} else if ok, warn := writeLocalArtifact(ctx, metadataRoot, relDir, cleanFile, data, policy); warn != "" {
			warnings = append(warnings, warn)
		} else if ok {
			delivered = append(delivered, "metadata:"+cleanFile)
		}
	}

	if wantCloud {
		if ctx != nil && ctx.Err() != nil {
			fatalErr = ctx.Err()
			warnings = append(warnings, fmt.Sprintf("[中断] 任务已取消或超时，已中止云端 %s 上传: %v", cleanFile, fatalErr))
			return delivered, warnings, fatalErr
		}
		switch {
		case strings.TrimSpace(targetDirID) == "":
			warnings = append(warnings, fmt.Sprintf("缺少云端目标目录 ID，跳过上传 %s 到网盘", cleanFile))
		case client == nil:
			warnings = append(warnings, "当前存储客户端不可用，跳过云端上传")
		default:
			up, ok := client.(storage.FileUploadClient)
			if !ok {
				warnings = append(warnings, "当前存储客户端不支持文件上传")
				break
			}
			dirID := targetDirID
			dirPart, name := path.Split(cleanFile)
			if dirPart != "" {
				dirID, err = storage.EnsureDir(ctx, client, targetDirID, strings.Trim(dirPart, "/"), pacer)
				if err != nil {
					if isFatalCloudUploadErr(err) {
						warnings = append(warnings, fmt.Sprintf("[中断] 云端创建目录已中止 (%s): %v", dirPart, err))
						return delivered, warnings, err
					}
					warnings = append(warnings, fmt.Sprintf("创建云端目录 %s 失败: %v", dirPart, err))
					break
				}
			}
			var res storage.ReplaceResult
			if rc, ok := client.(storage.FileReplaceClient); ok {
				res, err = rc.ReplaceFile(ctx, dirID, name, data, policy, pacer)
			} else {
				res, err = storage.ReplaceFile(ctx, client, up, dirID, name, data, policy, pacer)
			}
			warnings = append(warnings, res.Warnings...)
			if err != nil {
				if isFatalCloudUploadErr(err) {
					warnings = append(warnings, fmt.Sprintf("[中断] 云端上传已中止 (%s): %v", cleanFile, err))
					return delivered, warnings, err
				}
				warnings = append(warnings, fmt.Sprintf("上传云端 %s 失败: %v", cleanFile, err))
			} else {
				if res.Action == storage.ReplaceActionCreated {
					recordArtifact(ctx, "", res.ID, data)
				}
				delivered = append(delivered, "cloud:"+cleanFile)
			}
		}
	}
	return delivered, warnings, nil
}

// writeLocalArtifact writes data to root/relDir/relFile honoring the overwrite policy. ok reports that the file is
// present afterwards; warn is non-empty on failure.
func writeLocalArtifact(ctx context.Context, root, relDir, relFile string, data []byte, policy storage.OverwritePolicy) (ok bool, warn string) {
	dir, err := ResolveLocalStrmDir(root, relDir)
	if err != nil {
		return false, "本地目录解析失败: " + err.Error()
	}
	target := filepath.Join(dir, filepath.FromSlash(relFile))
	if !isInsideDir(dir, target) {
		return false, fmt.Sprintf("拒绝写入越界路径: %s", relFile)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return false, "创建本地目录失败: " + err.Error()
	}
	if err := ensureNotEscapingBySymlink(root, filepath.Dir(target)); err != nil {
		return false, err.Error()
	}
	if err := writeLocalFile(ctx, root, target, data, policy); err != nil {
		return false, fmt.Sprintf("写入本地 %s 失败: %v", relFile, err)
	}
	return true, ""
}

func isInsideDir(dir, target string) bool {
	rel, err := filepath.Rel(dir, target)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// ensureNotEscapingBySymlink verifies that dir (which exists) resolves, after symlink evaluation, inside root.
func ensureNotEscapingBySymlink(root, dir string) error {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil // root does not exist yet / cannot be resolved: nothing to compare against
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	if realDir != realRoot && !isInsideDir(realRoot, realDir) {
		return fmt.Errorf("拒绝写入越界路径 (符号链接指向根目录之外): %s", dir)
	}
	return nil
}
