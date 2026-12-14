package cover

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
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
				if err := os.WriteFile(posterPath, posterJPEG, 0o644); err != nil {
					warnings = append(warnings, "写入本地 poster.jpg 失败: "+err.Error())
				} else {
					delivered = append(delivered, "poster.jpg")
				}
				if len(fanartJPEG) > 0 {
					fanartPath := filepath.Join(destDir, "fanart.jpg")
					if err := os.WriteFile(fanartPath, fanartJPEG, 0o644); err != nil {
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
		} else if uploader, ok := client.(storage.FileUploadClient); !ok || client == nil {
			warnings = append(warnings, "当前存储客户端不支持文件上传")
		} else {
			if _, err := uploader.UploadFile(ctx, targetDirID, "poster.jpg", posterJPEG, pacer); err != nil {
				if isFatalCloudUploadErr(err) {
					warnings = append(warnings, fmt.Sprintf("[中断] 云端上传已中止 (poster.jpg): %v", err))
					return delivered, warnings, err
				}
				warnings = append(warnings, "上传云端 poster.jpg 失败: "+err.Error())
			} else {
				delivered = append(delivered, "cloud:poster.jpg")
			}
			if len(fanartJPEG) > 0 {
				if ctx != nil && ctx.Err() != nil {
					fatalErr = ctx.Err()
					warnings = append(warnings, fmt.Sprintf("[中断] 任务已取消或超时，已中止云端 fanart.jpg 上传: %v", fatalErr))
					return delivered, warnings, fatalErr
				}
				if _, err := uploader.UploadFile(ctx, targetDirID, "fanart.jpg", fanartJPEG, pacer); err != nil {
					if isFatalCloudUploadErr(err) {
						warnings = append(warnings, fmt.Sprintf("[中断] 云端上传已中止 (fanart.jpg): %v", err))
						return delivered, warnings, err
					}
					warnings = append(warnings, "上传云端 fanart.jpg 失败: "+err.Error())
				} else {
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
	if len(nfoXML) == 0 {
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
				warnings = append(warnings, "未设置本地 STRM 封面目录，跳过写入本地 movie.nfo")
			}
		} else {
			destDir, err := ResolveLocalStrmDir(cfg.LocalStrmRoot, relDir)
			if err != nil {
				warnings = append(warnings, "本地 STRM 目录解析失败: "+err.Error())
			} else if err := os.MkdirAll(destDir, 0o755); err != nil {
				warnings = append(warnings, "创建本地 STRM 目录失败: "+err.Error())
			} else {
				nfoPath := filepath.Join(destDir, "movie.nfo")
				if err := os.WriteFile(nfoPath, nfoXML, 0o644); err != nil {
					warnings = append(warnings, "写入本地 movie.nfo 失败: "+err.Error())
				} else {
					delivered = append(delivered, "movie.nfo")
				}
			}
		}
	}

	if wantCloud {
		if ctx != nil && ctx.Err() != nil {
			fatalErr = ctx.Err()
			warnings = append(warnings, fmt.Sprintf("[中断] 任务已取消或超时，已中止云端 movie.nfo 上传: %v", fatalErr))
			return delivered, warnings, fatalErr
		}
		if targetDirID == "" {
			warnings = append(warnings, "缺少云端目标目录 ID，跳过上传 movie.nfo 到网盘")
		} else if uploader, ok := client.(storage.FileUploadClient); !ok || client == nil {
			warnings = append(warnings, "当前存储客户端不支持文件上传")
		} else {
			if _, err := uploader.UploadFile(ctx, targetDirID, "movie.nfo", nfoXML, pacer); err != nil {
				if isFatalCloudUploadErr(err) {
					warnings = append(warnings, fmt.Sprintf("[中断] 云端上传已中止 (movie.nfo): %v", err))
					return delivered, warnings, err
				}
				warnings = append(warnings, "上传云端 movie.nfo 失败: "+err.Error())
			} else {
				delivered = append(delivered, "cloud:movie.nfo")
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
