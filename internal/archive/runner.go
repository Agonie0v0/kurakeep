package archive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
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

const (
	maxFallbackUploadBytes int64 = 256 << 20 // 256 MB cap for non-streaming fallback UploadFile backends
	streamCopyBufSize            = 256 * 1024
)

var progressEmitInterval = 200 * time.Millisecond

// Progress reports live phase, file, and byte progress during an archive extraction run.
type Progress struct {
	Phase       string `json:"phase"` // "preparing" | "downloading" | "extracting" | "uploading" | "cleaning"
	Message     string `json:"message"`
	Current     string `json:"current,omitempty"`
	FilesDone   int    `json:"files_done"`
	FilesTotal  int    `json:"files_total"`
	BytesDone   int64  `json:"bytes_done"`
	BytesTotal  int64  `json:"bytes_total"`
	Percent     int    `json:"percent,omitempty"`      // 当前阶段百分比 0..100（配合 HasPercent 区分未知与 0%）
	HasPercent  bool   `json:"has_percent,omitempty"`  // true 表示 Percent 为有效百分比
	DirectLocal bool   `json:"direct_local,omitempty"` // true 表示命中本地直读加速（跳过了云端下载阶段）
}

// RunRequest configures an end-to-end streaming archive extraction job.
type RunRequest struct {
	Client        storage.Client
	Cfg           config.AppConfig
	DataDir       string
	ParentRef     string
	Target        storage.Entry
	Siblings      []storage.Entry // 同目录所有条目，用于自动聚齐分卷；若为空则自动通过 Client.ListDir 获取
	DestDir       string          // 目标云端目录路径（留空使用默认同名目录）
	Password      string          // 本次临时输入的密码（优先于配置密码本）
	OnlyMedia     bool            // true=仅回传 >=MinVideoMB 的视频及字幕，过滤广告/小附件
	ExtractNested bool            // 是否递归套娃解压
	DeleteSource  bool            // 仅在全部解压+回传校验成功后删除云端原压缩包（含全部分卷）
	ForceArchive  bool            // 强制将非标准后缀文件当作压缩包解压
	Pacer         *storage.Pacer
	OnProgress    func(Progress)
}

// RunResult summarizes a completed extraction job.
type RunResult struct {
	DestDir        string `json:"dest_dir"`
	VolumesCount   int    `json:"volumes_count"`
	ExtractedFiles int    `json:"extracted_files"`
	UploadedFiles  int    `json:"uploaded_files"`
	FilteredFiles  int    `json:"filtered_files"`
	UploadedBytes  int64  `json:"uploaded_bytes"`
	DeletedSource  bool   `json:"deleted_source"`
	UsedPassword   bool   `json:"used_password"`
}

type streamUploader interface {
	UploadStream(ctx context.Context, parentDirID, fileName string, r io.Reader, pacer *storage.Pacer) (string, int64, error)
}

type volumeSource struct {
	entry     storage.Entry
	localPath string
	dlSource  *storage.DownloadSource
}

type resolvedGroup struct {
	group           VolumeGroup
	sources         []volumeSource
	directLocal     bool
	localPrimary    string
	downloadIndices []int
}

type extractedFile struct {
	localPath string
	relDir    string // slash-separated relative subdir under dest root ("" for root)
	name      string
	size      int64
}

// Run executes the complete streaming extract workflow:
// resolve volumes -> check free space -> stream download (or direct local read) -> 7zz extract ->
// filter -> stream upload -> optionally delete cloud source archives.
func Run(ctx context.Context, req RunRequest) (*RunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if req.Client == nil {
		return nil, errors.New("存储客户端未初始化")
	}
	if strings.TrimSpace(req.Target.ID) == "" && strings.TrimSpace(req.Target.Name) == "" {
		return nil, errors.New("未指定要解压的目标压缩包")
	}

	emit := func(p Progress) {
		if req.OnProgress != nil {
			req.OnProgress(p)
		}
	}

	emit(Progress{Phase: "preparing", Message: "正在检查解压环境与分卷信息..."})

	// Fail fast before creating temp dirs or downloading gigabytes if 7zz/7z is missing.
	binPath, _, err := findBinaryFunc()
	if err != nil {
		return nil, err
	}

	// 1. Create isolated per-job temp working directory and guarantee cleanup on every exit path.
	tempRoot := resolveTempRoot(req.Cfg.Engine.ExtractTempDir, req.DataDir)
	if err := os.MkdirAll(tempRoot, 0o755); err != nil {
		return nil, fmt.Errorf("创建临时解压根目录失败 (%s): %w", tempRoot, err)
	}
	workDir, err := os.MkdirTemp(tempRoot, "job-*")
	if err != nil {
		return nil, fmt.Errorf("创建临时解压任务目录失败: %w", err)
	}
	defer os.RemoveAll(workDir)

	srcDir := filepath.Join(workDir, "src")
	outDir := filepath.Join(workDir, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建解压输出目录失败: %w", err)
	}

	// 2. Resolve archive groups and constituent volumes.
	groups, defaultBaseName, err := resolveRunGroups(ctx, req)
	if err != nil {
		return nil, err
	}

	totalVolumes := 0
	for _, g := range groups {
		totalVolumes += len(g.Volumes)
	}
	if totalVolumes == 0 {
		return nil, errors.New("未找到任何可解压的压缩包文件")
	}

	// 3. Probe local direct-read vs streaming HTTP download and verify disk free space.
	dlOpts := storage.DownloadOptions{
		Cd2HttpBaseURL:   req.Cfg.Cover.Cd2HttpBaseURL,
		LocalMountPrefix: req.Cfg.Cover.LocalMountPrefix,
	}
	resolvedGroups, allLocalDirect, totalArchiveBytes, totalDownloadBytes, totalDownloadFiles, err := probeGroupSources(ctx, req.Client, groups, dlOpts)
	if err != nil {
		return nil, err
	}

	if totalArchiveBytes > 0 {
		var estimated uint64
		if allLocalDirect {
			estimated = uint64(totalArchiveBytes) * 11 / 10
		} else {
			estimated = uint64(totalArchiveBytes) * 21 / 10
		}
		if freeBytes, ferr := freeSpaceFunc(tempRoot); ferr == nil && freeBytes > 0 && estimated > freeBytes {
			return nil, fmt.Errorf(
				"%w: 预计需要约 %.2f GB，当前可用 %.2f GB（临时目录：%s）",
				ErrInsufficientSpace,
				float64(estimated)/(1<<30),
				float64(freeBytes)/(1<<30),
				tempRoot,
			)
		}
	}

	// 4. Stream download remote volumes into srcDir (never buffered in memory).
	if totalDownloadFiles > 0 {
		if err := downloadVolumes(ctx, srcDir, resolvedGroups, totalDownloadFiles, totalDownloadBytes, emit); err != nil {
			return nil, err
		}
	}

	// 5. Extract all resolved archive groups via 7zz.
	passwords := buildRunPasswords(req.Password, req.Cfg.Engine.ExtractPasswords)
	maxNestedDepth := 0
	if req.ExtractNested {
		maxNestedDepth = req.Cfg.Engine.ExtractMaxNestedDepth
		if maxNestedDepth <= 0 {
			maxNestedDepth = 2
		}
		maxNestedDepth = clampNestedDepth(maxNestedDepth)
	}

	result := &RunResult{
		VolumesCount: totalVolumes,
	}

	groupCount := len(resolvedGroups)
	for gi, rg := range resolvedGroups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		groupOutDir := outDir
		if groupCount > 1 {
			groupOutDir = uniqueLocalSubdir(outDir, rg.group.BaseName)
		}
		groupBasePct := (gi * 100) / groupCount
		emit(Progress{
			Phase:       "extracting",
			Message:     fmt.Sprintf("正在解压 %s...", rg.group.Primary.Name),
			Current:     rg.group.Primary.Name,
			FilesDone:   gi,
			FilesTotal:  groupCount,
			Percent:     groupBasePct,
			HasPercent:  true,
			DirectLocal: allLocalDirect,
		})
		usedPw, err := extractArchiveWithProgressFunc(ctx, binPath, rg.localPrimary, groupOutDir, passwords, maxNestedDepth, func(groupPct int, hasPct bool, msg string, currentFile string) {
			overallPct := groupBasePct
			if hasPct {
				clamped := groupPct
				if clamped < 0 {
					clamped = 0
				} else if clamped > 100 {
					clamped = 100
				}
				overallPct = (gi*100 + clamped) / groupCount
			}
			current := rg.group.Primary.Name
			displayMsg := msg
			if currentFile != "" {
				baseName := path.Base(strings.ReplaceAll(currentFile, `\`, "/"))
				if baseName != "" && baseName != "." && baseName != "/" {
					current = baseName
				} else {
					current = currentFile
				}
				if hasPct {
					displayMsg = fmt.Sprintf("正在解压 (%d%%): %s", overallPct, current)
				}
			} else if groupCount > 1 && hasPct && strings.HasPrefix(displayMsg, "正在解压 ") {
				displayMsg = fmt.Sprintf("正在解压 %s (%d%%)...", rg.group.Primary.Name, overallPct)
			}
			if displayMsg == "" {
				if hasPct {
					displayMsg = fmt.Sprintf("正在解压 %s (%d%%)...", rg.group.Primary.Name, overallPct)
				} else {
					displayMsg = fmt.Sprintf("正在解压 %s...", rg.group.Primary.Name)
				}
			}
			emit(Progress{
				Phase:       "extracting",
				Message:     displayMsg,
				Current:     current,
				FilesDone:   gi,
				FilesTotal:  groupCount,
				Percent:     overallPct,
				HasPercent:  true,
				DirectLocal: allLocalDirect,
			})
		})
		if err != nil {
			return nil, err
		}
		if usedPw != "" {
			result.UsedPassword = true
		}
		emit(Progress{
			Phase:       "extracting",
			Message:     fmt.Sprintf("已解压 (%d/%d): %s", gi+1, groupCount, rg.group.Primary.Name),
			Current:     rg.group.Primary.Name,
			FilesDone:   gi + 1,
			FilesTotal:  groupCount,
			Percent:     ((gi + 1) * 100) / groupCount,
			HasPercent:  true,
			DirectLocal: allLocalDirect,
		})
	}

	// 6. Walk extracted output and apply optional OnlyMedia filter.
	allExtracted, err := collectExtractedFiles(outDir, defaultBaseName)
	if err != nil {
		return nil, fmt.Errorf("扫描解压结果失败: %w", err)
	}
	result.ExtractedFiles = len(allExtracted)
	if result.ExtractedFiles == 0 {
		return nil, errors.New("压缩包解压完成，但未包含任何文件")
	}

	minVideoBytes := int64(req.Cfg.Engine.MinVideoMB) * 1024 * 1024
	if minVideoBytes < 0 {
		minVideoBytes = 0
	}

	toUpload := make([]extractedFile, 0, len(allExtracted))
	for _, f := range allExtracted {
		if req.OnlyMedia {
			isQualifyingVideo := cleaner.IsVideo(f.name) && f.size >= minVideoBytes
			isSub := IsSubtitleName(f.name)
			if !isQualifyingVideo && !isSub {
				result.FilteredFiles++
				continue
			}
		}
		toUpload = append(toUpload, f)
	}

	if len(toUpload) == 0 {
		return nil, fmt.Errorf(
			"解压共得到 %d 个文件，但启用「仅保留媒体」过滤后无可回传的视频或字幕（最小视频阈值 %d MB），已保留原压缩包",
			result.ExtractedFiles,
			req.Cfg.Engine.MinVideoMB,
		)
	}

	// 7. Stream upload extracted files back to target cloud/local storage.
	destRootID, destDisplay, err := ensureDestRoot(ctx, req.Client, req.ParentRef, req.DestDir, defaultBaseName, req.Pacer)
	if err != nil {
		return nil, fmt.Errorf("准备目标目录失败: %w", err)
	}
	result.DestDir = destDisplay

	var totalUploadBytes int64
	for _, f := range toUpload {
		totalUploadBytes += f.size
	}

	dirIDCache := map[string]string{"": destRootID}
	var uploadedBytesSoFar int64

	for i, f := range toUpload {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		parentDirID, err := ensureCachedSubDir(ctx, req.Client, destRootID, f.relDir, dirIDCache, req.Pacer)
		if err != nil {
			return nil, fmt.Errorf("创建目标子目录失败 (%s): %w", f.relDir, err)
		}

		startPct, startHasPct := calcTransferPercent(uploadedBytesSoFar, totalUploadBytes, i, len(toUpload))
		emit(Progress{
			Phase:       "uploading",
			Message:     fmt.Sprintf("正在回传 (%d/%d): %s", i+1, len(toUpload), f.name),
			Current:     f.name,
			FilesDone:   i,
			FilesTotal:  len(toUpload),
			BytesDone:   uploadedBytesSoFar,
			BytesTotal:  totalUploadBytes,
			Percent:     startPct,
			HasPercent:  startHasPct,
			DirectLocal: allLocalDirect,
		})

		baseBytes := uploadedBytesSoFar
		onFileBytes := func(fileDone int64) {
			curBytes := baseBytes + fileDone
			pct, hasPct := calcTransferPercent(curBytes, totalUploadBytes, i, len(toUpload))
			emit(Progress{
				Phase:       "uploading",
				Message:     fmt.Sprintf("正在回传 (%d/%d): %s", i+1, len(toUpload), f.name),
				Current:     f.name,
				FilesDone:   i,
				FilesTotal:  len(toUpload),
				BytesDone:   curBytes,
				BytesTotal:  totalUploadBytes,
				Percent:     pct,
				HasPercent:  hasPct,
				DirectLocal: allLocalDirect,
			})
		}

		if err := uploadSingleExtractedFile(ctx, req.Client, parentDirID, f, req.Pacer, onFileBytes); err != nil {
			return nil, fmt.Errorf("回传文件 %s 失败: %w", f.name, err)
		}

		uploadedBytesSoFar += f.size
		result.UploadedFiles++
		result.UploadedBytes += f.size

		donePct, doneHasPct := calcTransferPercent(uploadedBytesSoFar, totalUploadBytes, i+1, len(toUpload))
		emit(Progress{
			Phase:       "uploading",
			Message:     fmt.Sprintf("已回传 (%d/%d): %s", i+1, len(toUpload), f.name),
			Current:     f.name,
			FilesDone:   i + 1,
			FilesTotal:  len(toUpload),
			BytesDone:   uploadedBytesSoFar,
			BytesTotal:  totalUploadBytes,
			Percent:     donePct,
			HasPercent:  doneHasPct,
			DirectLocal: allLocalDirect,
		})
	}

	// 8. Optionally delete original cloud archive volumes ONLY after all uploads succeed.
	if req.DeleteSource && result.UploadedFiles > 0 && result.UploadedFiles == len(toUpload) {
		sourceIDs := collectUniqueVolumeIDs(resolvedGroups)
		if len(sourceIDs) > 0 {
			emit(Progress{
				Phase:       "cleaning",
				Message:     fmt.Sprintf("正在删除原压缩包（共 %d 卷）...", len(sourceIDs)),
				FilesDone:   result.UploadedFiles,
				FilesTotal:  len(toUpload),
				BytesDone:   result.UploadedBytes,
				BytesTotal:  totalUploadBytes,
				Percent:     99,
				HasPercent:  true,
				DirectLocal: allLocalDirect,
			})
			if err := req.Client.Delete(ctx, sourceIDs, req.Pacer, "清理已解压压缩包"); err != nil {
				return result, fmt.Errorf("解压并回传成功，但删除原压缩包失败: %w", err)
			}
			result.DeletedSource = true
		}
	}

	return result, nil
}

func resolveTempRoot(cfgTempDir, dataDir string) string {
	if s := strings.TrimSpace(cfgTempDir); s != "" {
		return s
	}
	if d := strings.TrimSpace(dataDir); d != "" {
		return filepath.Join(d, "tmp", "extract")
	}
	return filepath.Join(os.TempDir(), "kurakeep-extract")
}

func buildRunPasswords(tempPassword string, book []string) []string {
	raw := make([]string, 0, len(book)+2)
	if tempPassword != "" {
		raw = append(raw, tempPassword)
	}
	raw = append(raw, "")
	raw = append(raw, book...)
	return dedupePasswordCandidates(raw)
}

func resolveRunGroups(ctx context.Context, req RunRequest) ([]VolumeGroup, string, error) {
	if req.Target.IsDir {
		entries, err := req.Client.ListDir(ctx, req.Target.ID)
		if err != nil {
			return nil, "", fmt.Errorf("列举压缩包目录失败: %w", err)
		}
		groups := GroupArchives(entries)
		if len(groups) == 0 {
			return nil, "", fmt.Errorf("目录 %s 中未找到可解压的压缩包文件", req.Target.Name)
		}
		return groups, cleanBaseName(req.Target.Name), nil
	}

	if !req.ForceArchive && !IsArchiveName(req.Target.Name) {
		return nil, "", fmt.Errorf("文件 %q 不是已知压缩包格式（如需强制解压请开启强制模式）", req.Target.Name)
	}

	siblings := req.Siblings
	if len(siblings) == 0 && strings.TrimSpace(req.ParentRef) != "" {
		if parentID, err := req.Client.ResolveDir(ctx, req.ParentRef); err == nil {
			if listed, lerr := req.Client.ListDir(ctx, parentID); lerr == nil {
				siblings = listed
			} else if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
		} else if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
	}

	primary, vols, baseName := ResolveVolumeGroup(req.Target, siblings)
	return []VolumeGroup{{
		Primary:  primary,
		Volumes:  vols,
		BaseName: baseName,
	}}, baseName, nil
}

func probeGroupSources(
	ctx context.Context,
	client storage.Client,
	groups []VolumeGroup,
	dlOpts storage.DownloadOptions,
) (resolved []resolvedGroup, allLocalDirect bool, totalArchiveBytes, totalDownloadBytes int64, totalDownloadFiles int, err error) {
	osResolver, hasOSResolver := client.(storage.OSPathResolver)
	fileAccess, hasFileAccess := client.(storage.FileAccessClient)

	resolved = make([]resolvedGroup, 0, len(groups))
	allLocalDirect = true

	for _, g := range groups {
		rg := resolvedGroup{
			group:   g,
			sources: make([]volumeSource, 0, len(g.Volumes)),
		}
		groupAllLocal := true
		localParentDir := ""

		for _, vol := range g.Volumes {
			if err := ctx.Err(); err != nil {
				return nil, false, 0, 0, 0, err
			}
			vs := volumeSource{entry: vol}

			// Prefer direct OS path when available.
			if hasOSResolver {
				if p, ok := osResolver.ResolveOSPath(vol.ID); ok {
					if st, serr := os.Stat(p); serr == nil && !st.IsDir() {
						vs.localPath = p
						if vs.entry.Size <= 0 {
							vs.entry.Size = st.Size()
						}
					}
				}
			}

			if vs.localPath == "" {
				if !hasFileAccess {
					return nil, false, 0, 0, 0, fmt.Errorf("当前存储后端（%s）不支持读取压缩包文件", client.BackendName())
				}
				src, serr := fileAccess.GetDownloadSource(ctx, vol.ID, dlOpts)
				if serr != nil {
					return nil, false, 0, 0, 0, fmt.Errorf("获取压缩包 %s 下载地址失败: %w", vol.Name, serr)
				}
				if src == nil {
					return nil, false, 0, 0, 0, fmt.Errorf("存储后端未返回压缩包 %s 的有效读取来源", vol.Name)
				}
				if strings.TrimSpace(src.LocalPath) != "" {
					if st, stErr := os.Stat(src.LocalPath); stErr == nil && !st.IsDir() {
						vs.localPath = src.LocalPath
						if vs.entry.Size <= 0 {
							vs.entry.Size = st.Size()
						}
					}
				}
				if vs.localPath == "" {
					if strings.TrimSpace(src.URL) == "" {
						return nil, false, 0, 0, 0, fmt.Errorf("压缩包 %s 既无本地路径也无可用下载链接", vol.Name)
					}
					vs.dlSource = src
				}
			}

			if vs.entry.Size > 0 {
				totalArchiveBytes += vs.entry.Size
			}

			if vs.localPath == "" {
				groupAllLocal = false
			} else {
				dir := filepath.Dir(vs.localPath)
				if localParentDir == "" {
					localParentDir = dir
				} else if localParentDir != dir {
					// Multi-volume parts must reside in the same directory for 7zz to locate sibling volumes.
					groupAllLocal = false
				}
			}

			rg.sources = append(rg.sources, vs)
		}

		if groupAllLocal {
			rg.directLocal = true
			for _, vs := range rg.sources {
				if entryKey(vs.entry) == entryKey(g.Primary) {
					rg.localPrimary = vs.localPath
					break
				}
			}
			if rg.localPrimary == "" && len(rg.sources) > 0 {
				rg.localPrimary = rg.sources[0].localPath
			}
		} else {
			allLocalDirect = false
			for i, vs := range rg.sources {
				rg.downloadIndices = append(rg.downloadIndices, i)
				totalDownloadFiles++
				if vs.entry.Size > 0 {
					totalDownloadBytes += vs.entry.Size
				}
			}
		}

		resolved = append(resolved, rg)
	}

	return resolved, allLocalDirect, totalArchiveBytes, totalDownloadBytes, totalDownloadFiles, nil
}

func newLargeDownloadHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   30 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          16,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   30 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		},
		// Intentionally omit Timeout so multi-GB streaming downloads rely solely on ctx cancellation.
	}
}

func downloadVolumes(
	ctx context.Context,
	srcDir string,
	resolvedGroups []resolvedGroup,
	totalFiles int,
	totalBytes int64,
	emit func(Progress),
) error {
	httpClient := newLargeDownloadHTTPClient()
	copyBuf := make([]byte, streamCopyBufSize)
	filesDone := 0
	var bytesDone int64

	for gi := range resolvedGroups {
		rg := &resolvedGroups[gi]
		if rg.directLocal {
			continue
		}
		groupSrcDir := srcDir
		if len(resolvedGroups) > 1 {
			groupSrcDir = filepath.Join(srcDir, fmt.Sprintf("g%d", gi))
		}
		if err := os.MkdirAll(groupSrcDir, 0o755); err != nil {
			return fmt.Errorf("创建临时下载目录失败: %w", err)
		}

		for _, si := range rg.downloadIndices {
			if err := ctx.Err(); err != nil {
				return err
			}
			vs := &rg.sources[si]
			safeName := safeLeafFileName(vs.entry.Name)
			dstPath := filepath.Join(groupSrcDir, safeName)

			startPct, startHasPct := calcBytePercent(bytesDone, totalBytes)
			emit(Progress{
				Phase:       "downloading",
				Message:     fmt.Sprintf("正在下载分卷 (%d/%d): %s", filesDone+1, totalFiles, vs.entry.Name),
				Current:     vs.entry.Name,
				FilesDone:   filesDone,
				FilesTotal:  totalFiles,
				BytesDone:   bytesDone,
				BytesTotal:  totalBytes,
				Percent:     startPct,
				HasPercent:  startHasPct,
				DirectLocal: false,
			})

			baseBytes := bytesDone
			onBytes := func(n int64) {
				curBytes := baseBytes + n
				pct, hasPct := calcBytePercent(curBytes, totalBytes)
				emit(Progress{
					Phase:       "downloading",
					Message:     fmt.Sprintf("正在下载分卷 (%d/%d): %s", filesDone+1, totalFiles, vs.entry.Name),
					Current:     vs.entry.Name,
					FilesDone:   filesDone,
					FilesTotal:  totalFiles,
					BytesDone:   curBytes,
					BytesTotal:  totalBytes,
					Percent:     pct,
					HasPercent:  hasPct,
					DirectLocal: false,
				})
			}

			var written int64
			var err error
			if vs.localPath != "" {
				written, err = copyLocalFileStreaming(ctx, vs.localPath, dstPath, copyBuf, onBytes)
			} else {
				written, err = downloadHTTPToFile(ctx, httpClient, vs.dlSource, dstPath, copyBuf, onBytes)
			}
			if err != nil {
				return fmt.Errorf("下载压缩包 %s 失败: %w", vs.entry.Name, err)
			}

			bytesDone += written
			filesDone++
			vs.localPath = dstPath
			if entryKey(vs.entry) == entryKey(rg.group.Primary) {
				rg.localPrimary = dstPath
			}

			donePct, doneHasPct := calcBytePercent(bytesDone, totalBytes)
			emit(Progress{
				Phase:       "downloading",
				Message:     fmt.Sprintf("已下载分卷 (%d/%d): %s", filesDone, totalFiles, vs.entry.Name),
				Current:     vs.entry.Name,
				FilesDone:   filesDone,
				FilesTotal:  totalFiles,
				BytesDone:   bytesDone,
				BytesTotal:  totalBytes,
				Percent:     donePct,
				HasPercent:  doneHasPct,
				DirectLocal: false,
			})
		}

		if rg.localPrimary == "" && len(rg.sources) > 0 {
			rg.localPrimary = rg.sources[0].localPath
		}
	}
	return nil
}

func downloadHTTPToFile(
	ctx context.Context,
	httpClient *http.Client,
	src *storage.DownloadSource,
	dstPath string,
	copyBuf []byte,
	onBytes func(int64),
) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	if err != nil {
		return 0, err
	}
	for k, v := range src.Headers {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("HTTP %d %s", resp.StatusCode, resp.Status)
	}

	out, err := os.Create(dstPath)
	if err != nil {
		return 0, err
	}
	pr := newProgressReader(ctx, resp.Body, onBytes)
	n, copyErr := io.CopyBuffer(out, pr, copyBuf)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dstPath)
		return 0, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dstPath)
		return 0, closeErr
	}
	pr.Flush()
	return n, nil
}

func copyLocalFileStreaming(
	ctx context.Context,
	srcPath, dstPath string,
	copyBuf []byte,
	onBytes func(int64),
) (int64, error) {
	in, err := os.Open(srcPath)
	if err != nil {
		return 0, err
	}
	defer in.Close()

	out, err := os.Create(dstPath)
	if err != nil {
		return 0, err
	}
	pr := newProgressReader(ctx, in, onBytes)
	n, copyErr := io.CopyBuffer(out, pr, copyBuf)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dstPath)
		return 0, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dstPath)
		return 0, closeErr
	}
	pr.Flush()
	return n, nil
}

func calcBytePercent(done, total int64) (int, bool) {
	if total <= 0 {
		return 0, false
	}
	if done <= 0 {
		return 0, true
	}
	if done >= total {
		return 100, true
	}
	pct := int((done * 100) / total)
	if pct > 100 {
		pct = 100
	}
	return pct, true
}

func calcTransferPercent(bytesDone, bytesTotal int64, filesDone, filesTotal int) (int, bool) {
	if bytesTotal > 0 {
		return calcBytePercent(bytesDone, bytesTotal)
	}
	if filesTotal > 0 {
		if filesDone <= 0 {
			return 0, true
		}
		if filesDone >= filesTotal {
			return 100, true
		}
		return (filesDone * 100) / filesTotal, true
	}
	return 0, false
}

type progressReader struct {
	ctx          context.Context
	r            io.Reader
	read         int64
	lastReported int64
	lastEmit     time.Time
	onBytes      func(int64)
}

func newProgressReader(ctx context.Context, r io.Reader, onBytes func(int64)) *progressReader {
	return &progressReader{
		ctx:          ctx,
		r:            r,
		lastReported: -1,
		onBytes:      onBytes,
	}
}

func (p *progressReader) Read(buf []byte) (int, error) {
	if p.ctx != nil {
		if err := p.ctx.Err(); err != nil {
			return 0, err
		}
	}
	n, err := p.r.Read(buf)
	if n > 0 {
		p.read += int64(n)
		if p.onBytes != nil {
			now := time.Now()
			if p.lastEmit.IsZero() || now.Sub(p.lastEmit) >= progressEmitInterval {
				p.lastEmit = now
				p.lastReported = p.read
				p.onBytes(p.read)
			}
		}
	}
	if err == io.EOF {
		p.Flush()
	}
	return n, err
}

func (p *progressReader) Flush() {
	if p.onBytes == nil {
		return
	}
	if p.lastReported == p.read {
		return
	}
	p.lastEmit = time.Now()
	p.lastReported = p.read
	p.onBytes(p.read)
}

func collectExtractedFiles(outDir, defaultBaseName string) ([]extractedFile, error) {
	scanRoot := outDir

	// Unwrap a redundant single top-level directory whose name matches defaultBaseName
	// (e.g. "Movie.zip" containing only "Movie/video.mp4" -> avoid "/inbox/Movie/Movie/video.mp4").
	if entries, err := os.ReadDir(outDir); err == nil && len(entries) == 1 && entries[0].IsDir() {
		if strings.EqualFold(strings.TrimSpace(entries[0].Name()), strings.TrimSpace(defaultBaseName)) {
			scanRoot = filepath.Join(outDir, entries[0].Name())
		}
	}

	files := make([]extractedFile, 0)
	err := filepath.WalkDir(scanRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(scanRoot, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		relDir := path.Dir(relSlash)
		if relDir == "." || relDir == "/" {
			relDir = ""
		}
		files = append(files, extractedFile{
			localPath: p,
			relDir:    relDir,
			name:      d.Name(),
			size:      info.Size(),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].relDir != files[j].relDir {
			return files[i].relDir < files[j].relDir
		}
		return files[i].name < files[j].name
	})
	return files, nil
}

func defaultRootRef(backend string) string {
	if strings.EqualFold(strings.TrimSpace(backend), config.Backend115) {
		return "0"
	}
	return "/"
}

func ensureDestRoot(
	ctx context.Context,
	client storage.Client,
	parentRef, destDir, defaultBaseName string,
	pacer *storage.Pacer,
) (dirID string, displayDest string, err error) {
	rawDest := strings.TrimSpace(strings.ReplaceAll(destDir, `\`, "/"))
	rawParent := strings.TrimSpace(strings.ReplaceAll(parentRef, `\`, "/"))

	if rawDest == "" {
		effectiveParent := rawParent
		if effectiveParent == "" {
			effectiveParent = defaultRootRef(client.BackendName())
		}
		parentID, err := client.ResolveDir(ctx, effectiveParent)
		if err != nil {
			return "", "", err
		}
		createdID, err := storage.EnsureDir(ctx, client, parentID, defaultBaseName, pacer)
		if err != nil {
			return "", "", err
		}
		display := DefaultDestDir(rawParent, defaultBaseName)
		if strings.HasPrefix(createdID, "/") {
			display = createdID
		}
		return createdID, display, nil
	}

	for _, seg := range strings.Split(rawDest, "/") {
		if seg == ".." {
			return "", "", fmt.Errorf("目标目录路径不允许包含路径穿越段: %s", destDir)
		}
	}

	if strings.HasPrefix(rawDest, "/") {
		cleanDest := path.Clean(rawDest)
		if strings.HasPrefix(rawParent, "/") {
			cleanParent := path.Clean(rawParent)
			if cleanDest == cleanParent {
				id, err := client.ResolveDir(ctx, cleanParent)
				return id, cleanDest, err
			}
			prefix := cleanParent
			if prefix != "/" {
				prefix += "/"
			}
			if strings.HasPrefix(cleanDest, prefix) {
				rel := strings.TrimPrefix(cleanDest, prefix)
				parentID, err := client.ResolveDir(ctx, cleanParent)
				if err != nil {
					return "", "", err
				}
				createdID, err := storage.EnsureDir(ctx, client, parentID, rel, pacer)
				return createdID, cleanDest, err
			}
		}
		rootID, err := client.ResolveDir(ctx, defaultRootRef(client.BackendName()))
		if err != nil {
			return "", "", err
		}
		rel := strings.TrimPrefix(cleanDest, "/")
		createdID, err := storage.EnsureDir(ctx, client, rootID, rel, pacer)
		return createdID, cleanDest, err
	}

	// Relative destDir (or 115 CID-prefixed default path such as "12345/Movie").
	if rawParent != "" {
		trimmedParent := strings.TrimRight(rawParent, "/")
		if strings.HasPrefix(rawDest, trimmedParent+"/") {
			rel := strings.TrimPrefix(rawDest, trimmedParent+"/")
			parentID, err := client.ResolveDir(ctx, rawParent)
			if err != nil {
				return "", "", err
			}
			createdID, err := storage.EnsureDir(ctx, client, parentID, rel, pacer)
			return createdID, rawDest, err
		}
	}

	effectiveParent := rawParent
	if effectiveParent == "" {
		effectiveParent = defaultRootRef(client.BackendName())
	}
	parentID, err := client.ResolveDir(ctx, effectiveParent)
	if err != nil {
		return "", "", err
	}
	createdID, err := storage.EnsureDir(ctx, client, parentID, rawDest, pacer)
	if err != nil {
		return "", "", err
	}
	display := rawDest
	if rawParent != "" {
		if strings.HasPrefix(rawParent, "/") {
			display = path.Clean(rawParent + "/" + rawDest)
		} else {
			display = strings.TrimRight(rawParent, "/") + "/" + strings.TrimLeft(rawDest, "/")
		}
	}
	if strings.HasPrefix(createdID, "/") {
		display = createdID
	}
	return createdID, display, nil
}

func ensureCachedSubDir(
	ctx context.Context,
	client storage.Client,
	destRootID, relDir string,
	cache map[string]string,
	pacer *storage.Pacer,
) (string, error) {
	if relDir == "" {
		return destRootID, nil
	}
	if id, ok := cache[relDir]; ok {
		return id, nil
	}
	id, err := storage.EnsureDir(ctx, client, destRootID, relDir, pacer)
	if err != nil {
		return "", err
	}
	cache[relDir] = id
	return id, nil
}

func uploadSingleExtractedFile(
	ctx context.Context,
	client storage.Client,
	parentDirID string,
	f extractedFile,
	pacer *storage.Pacer,
	onBytes func(int64),
) error {
	// 1. Streaming uploader (e.g. CloudDrive2 UploadStream): zero full-file buffering.
	if uploader, ok := client.(streamUploader); ok {
		in, err := os.Open(f.localPath)
		if err != nil {
			return err
		}
		defer in.Close()

		pr := newProgressReader(ctx, in, onBytes)
		_, _, err = uploader.UploadStream(ctx, parentDirID, f.name, pr, pacer)
		if err == nil {
			pr.Flush()
		}
		return err
	}

	// 2. Local storage backend (OSPathResolver): move or stream-copy directly into destination dir.
	if resolver, ok := client.(storage.OSPathResolver); ok {
		if parentOSDir, resolved := resolver.ResolveOSPath(parentDirID); resolved {
			if err := pacer.Act(ctx, "写入文件: "+f.name); err != nil {
				return err
			}
			if pacer != nil && pacer.DryRun {
				return nil
			}
			if err := os.MkdirAll(parentOSDir, 0o755); err != nil {
				return err
			}
			dstPath := filepath.Join(parentOSDir, safeLeafFileName(f.name))
			if _, err := os.Lstat(dstPath); err == nil {
				return fmt.Errorf("本地目标文件已存在 %s: %w", f.name, storage.ErrAlreadyExists)
			}
			// Fast zero-copy move when temp dir and local storage are on the same filesystem.
			if err := os.Rename(f.localPath, dstPath); err == nil {
				if onBytes != nil {
					onBytes(f.size)
				}
				return nil
			}
			// Cross-device fallback: streaming copy to temp file + atomic rename.
			tmpFile, err := os.CreateTemp(parentOSDir, ".kk_extract_*")
			if err != nil {
				return err
			}
			tmpPath := tmpFile.Name()
			_ = tmpFile.Close()
			copyBuf := make([]byte, streamCopyBufSize)
			if _, err := copyLocalFileStreaming(ctx, f.localPath, tmpPath, copyBuf, onBytes); err != nil {
				_ = os.Remove(tmpPath)
				return err
			}
			if err := os.Rename(tmpPath, dstPath); err != nil {
				_ = os.Remove(tmpPath)
				return err
			}
			return nil
		}
	}

	// 3. Fallback FileUploadClient (e.g. 115 small-file UploadFile): reject files > 256 MB.
	if fu, ok := client.(storage.FileUploadClient); ok {
		if f.size > maxFallbackUploadBytes {
			return fmt.Errorf(
				"文件 %s 大小 %.1f MB 超过 256 MB，当前存储后端（%s）暂不支持超大文件流式回传，推荐使用 CloudDrive2 或本地存储",
				f.name,
				float64(f.size)/(1<<20),
				client.BackendName(),
			)
		}
		data, err := os.ReadFile(f.localPath)
		if err != nil {
			return err
		}
		if _, err := fu.UploadFile(ctx, parentDirID, f.name, data, pacer); err != nil {
			return err
		}
		if onBytes != nil {
			onBytes(int64(len(data)))
		}
		return nil
	}

	return fmt.Errorf("当前存储后端（%s）不支持文件回传", client.BackendName())
}

func safeLeafFileName(name string) string {
	s := strings.TrimSpace(name)
	s = strings.ReplaceAll(s, "\x00", "")
	s = strings.ReplaceAll(s, "/", "_")
	s = strings.ReplaceAll(s, `\`, "_")
	if s == "" || s == "." || s == ".." {
		return "file"
	}
	return s
}

func collectUniqueVolumeIDs(groups []resolvedGroup) []string {
	ids := make([]string, 0)
	seen := make(map[string]struct{})
	for _, rg := range groups {
		for _, vol := range rg.group.Volumes {
			id := strings.TrimSpace(vol.ID)
			if id == "" {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	return ids
}
