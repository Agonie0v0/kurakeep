package library

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/netguard"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

const maxStrmFileBytes = 64 << 10

// StreamSource resolves a playable asset (feature video or trailer) for HTTP Range proxy streaming
// or optional FFmpeg remux/transcode pipe streaming.
type StreamSource struct {
	ItemID         int64                   `json:"item_id"`
	AssetKind      string                  `json:"asset_kind"` // feature | trailer
	FileID         string                  `json:"file_id,omitempty"`
	FileName       string                  `json:"file_name"`
	ContentType    string                  `json:"content_type"`
	Size           int64                   `json:"size"`
	DownloadSource *storage.DownloadSource `json:"download_source"`
	Transcode      bool                    `json:"transcode"`
	FFmpegPath     string                  `json:"ffmpeg_path,omitempty"`
	FFmpegArgs     []string                `json:"ffmpeg_args,omitempty"`
}

// ResolveStream locates the feature video or trailer DownloadSource for itemID, and optionally builds
// safe FFmpeg remux/transcode-to-MP4 pipe arguments (without executing any shell).
func (s *Service) ResolveStream(ctx context.Context, itemID int64, assetKind string, transcode bool) (*StreamSource, error) {
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	defer ic.close()
	acc, ok := ic.client.(storage.FileAccessClient)
	if !ok || acc == nil {
		return nil, fmt.Errorf("%w: backend %s does not support streaming", ErrUnsupported, ic.client.BackendName())
	}

	kind := strings.ToLower(strings.TrimSpace(assetKind))
	if kind == "" || kind == "video" {
		kind = "feature"
	}

	var (
		fileID   string
		fileName string
		size     int64
		isStrm   bool
	)
	switch kind {
	case "feature":
		files, err := s.db.ListMediaFiles(ctx, itemID)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if f.Kind == "video" || f.Kind == "strm" {
				fileID = f.StorageFileID
				fileName = f.FileName
				size = f.Size
				isStrm = f.Kind == "strm" || strings.EqualFold(filepath.Ext(strings.TrimSpace(f.FileName)), ".strm")
				break
			}
		}
		if fileID == "" && ic.item.PrimaryFileID != "" {
			fileID = ic.item.PrimaryFileID
			size = ic.item.FileSize
			isStrm = strings.EqualFold(filepath.Ext(strings.TrimSpace(fileID)), ".strm")
		}
	case "trailer":
		assets, err := s.db.ListMediaAssets(ctx, itemID)
		if err != nil {
			return nil, err
		}
		for _, a := range assets {
			if a.Kind == "trailer" && a.Status == "present" {
				fileID = firstNonEmpty(a.CloudFileID, a.LocalPath)
				fileName = filepath.Base(firstNonEmpty(a.LocalPath, "trailer.mp4"))
				size = a.Size
				break
			}
		}
		if fileID == "" && ic.item.TargetDirID != "" {
			if entries, lerr := ic.client.ListDir(ctx, ic.item.TargetDirID); lerr == nil {
				for _, e := range entries {
					if !e.IsDir && isTrailerName(e.Name) {
						fileID = e.ID
						fileName = e.Name
						size = e.Size
						break
					}
				}
			}
		}
	default:
		return nil, fmt.Errorf("%w: unsupported stream assetKind %q", ErrInvalidArgument, assetKind)
	}

	if fileID == "" {
		return nil, fmt.Errorf("%w: %s stream for item %d", ErrNotFound, kind, itemID)
	}
	dlOpts := downloadOptsFromConfig(ic.cfg)
	src, err := acc.GetDownloadSource(ctx, fileID, dlOpts)
	if err != nil {
		return nil, err
	}

	if !isStrm {
		isStrm = strings.EqualFold(filepath.Ext(strings.TrimSpace(fileName)), ".strm") ||
			(src != nil && strings.EqualFold(filepath.Ext(strings.TrimSpace(src.LocalPath)), ".strm"))
	}

	contentType := videoContentType(fileName)
	if isStrm {
		resolvedSrc, resolvedSize, resolvedCT, strmErr := s.resolveStrmDownloadSource(ctx, ic, acc, fileID, src, dlOpts)
		if strmErr != nil {
			return nil, strmErr
		}
		src = resolvedSrc
		size = resolvedSize
		contentType = resolvedCT
		if lp := strings.TrimSpace(src.LocalPath); lp != "" {
			fileName = filepath.Base(lp)
		}
	}

	out := &StreamSource{
		ItemID:         itemID,
		AssetKind:      kind,
		FileID:         fileID,
		FileName:       fileName,
		ContentType:    contentType,
		Size:           size,
		DownloadSource: src,
		Transcode:      transcode,
	}
	if transcode {
		args, err := buildFFmpegPipeArgs(ctx, src, true, 0)
		if err != nil {
			return nil, err
		}
		out.FFmpegPath = s.opts.FFmpegPath
		out.FFmpegArgs = args
		out.ContentType = "video/mp4"
	}
	return out, nil
}

type strmTarget struct {
	URL       string
	LocalPath string
}

func (s *Service) resolveStrmDownloadSource(
	ctx context.Context,
	ic *itemContext,
	acc storage.FileAccessClient,
	fileID string,
	src *storage.DownloadSource,
	opts storage.DownloadOptions,
) (*storage.DownloadSource, int64, string, error) {
	raw, err := readStrmRawBytes(ctx, acc, fileID, src, opts)
	if err != nil {
		return nil, 0, "", err
	}
	target, err := parseStrmTarget(raw)
	if err != nil {
		return nil, 0, "", err
	}
	if target.URL != "" {
		if err := netguard.ValidateNoCloudMetadataURLWithDNS(ctx, target.URL); err != nil {
			return nil, 0, "", fmt.Errorf("%w: .strm 播放地址不安全: %v", ErrInvalidArgument, err)
		}
		ct := "application/octet-stream"
		if parsed, perr := url.Parse(target.URL); perr == nil {
			ct = videoContentType(parsed.Path)
		}
		return &storage.DownloadSource{URL: target.URL}, 0, ct, nil
	}
	realPath, size, err := s.resolveTrustedStrmLocalPath(target.LocalPath, ic, src)
	if err != nil {
		return nil, 0, "", err
	}
	return &storage.DownloadSource{LocalPath: realPath}, size, videoContentType(realPath), nil
}

func readStrmRawBytes(
	ctx context.Context,
	acc storage.FileAccessClient,
	fileID string,
	src *storage.DownloadSource,
	opts storage.DownloadOptions,
) ([]byte, error) {
	if src != nil && strings.TrimSpace(src.LocalPath) != "" {
		f, err := os.Open(src.LocalPath)
		if err != nil {
			return nil, fmt.Errorf("%w: 读取本地 .strm 文件失败: %v", ErrInvalidArgument, err)
		}
		defer f.Close()
		raw, rerr := io.ReadAll(io.LimitReader(f, maxStrmFileBytes+1))
		if rerr != nil {
			return nil, fmt.Errorf("%w: 读取本地 .strm 文件失败: %v", ErrInvalidArgument, rerr)
		}
		if len(raw) > maxStrmFileBytes {
			return nil, fmt.Errorf("%w: .strm 文件体积超出上限 (%d 字节)", ErrInvalidArgument, maxStrmFileBytes)
		}
		return raw, nil
	}
	raw, derr := acc.DownloadBytes(ctx, fileID, maxStrmFileBytes, opts)
	if derr != nil {
		return nil, fmt.Errorf("%w: 读取远端 .strm 文件失败: %v", ErrInvalidArgument, derr)
	}
	return raw, nil
}

func isWindowsDrivePath(s string) bool {
	if len(s) < 3 {
		return false
	}
	c := s[0]
	if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
		return false
	}
	return s[1] == ':' && (s[2] == '\\' || s[2] == '/')
}

func parseStrmTarget(raw []byte) (strmTarget, error) {
	s := strings.TrimPrefix(string(raw), "\ufeff")
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.ContainsAny(line, "\r\n\x00") {
			return strmTarget{}, fmt.Errorf("%w: .strm 播放地址包含非法控制字符", ErrInvalidArgument)
		}
		if isWindowsDrivePath(line) {
			return strmTarget{LocalPath: line}, nil
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			u, err := url.Parse(line)
			if err != nil || u.Host == "" {
				return strmTarget{}, fmt.Errorf("%w: .strm 文件中的 HTTP/HTTPS 播放地址无效", ErrInvalidArgument)
			}
			return strmTarget{URL: line}, nil
		}
		if strings.Contains(line, "://") {
			u, _ := url.Parse(line)
			scheme := ""
			if u != nil {
				scheme = u.Scheme
			}
			return strmTarget{}, fmt.Errorf("%w: .strm 仅支持 HTTP/HTTPS 播放地址或受信任本地路径，不支持 %q", ErrInvalidArgument, scheme)
		}
		if u, err := url.Parse(line); err == nil && u.Scheme != "" {
			return strmTarget{}, fmt.Errorf("%w: .strm 仅支持 HTTP/HTTPS 播放地址或受信任本地路径，不支持 %q", ErrInvalidArgument, u.Scheme)
		}
		return strmTarget{LocalPath: line}, nil
	}
	return strmTarget{}, fmt.Errorf("%w: .strm 文件内容为空，缺少播放地址", ErrInvalidArgument)
}

func parseUNCPath(raw string) (origin, relPath string, isUNC bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", false
	}
	var rest string
	switch {
	case len(s) >= 8 && (strings.EqualFold(s[:8], `\\?\UNC\`) || strings.EqualFold(s[:8], `//?/UNC/`) ||
		strings.EqualFold(s[:8], `\\.\UNC\`) || strings.EqualFold(s[:8], `//./UNC/`)):
		rest = s[8:]
	case strings.HasPrefix(s, `\\?\`) || strings.HasPrefix(s, `\\.\`) ||
		strings.HasPrefix(s, `//?/`) || strings.HasPrefix(s, `//./`):
		// Windows NT device/namespace path (e.g. \\.\pipe\...) is never a trusted media share.
		return "", "", true
	case strings.HasPrefix(s, `\\`) || strings.HasPrefix(s, `//`):
		rest = s[2:]
	default:
		return "", "", false
	}

	parts := strings.Split(strings.ReplaceAll(rest, `\`, "/"), "/")
	if len(parts) < 2 {
		return "", "", true
	}
	server := strings.TrimSpace(parts[0])
	share := strings.TrimSpace(parts[1])
	if server == "" || share == "" || server == "." || server == ".." || share == "." || share == ".." {
		return "", "", true
	}
	var stack []string
	for _, seg := range parts[2:] {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			if len(stack) == 0 {
				return "", "", true
			}
			stack = stack[:len(stack)-1]
			continue
		}
		stack = append(stack, seg)
	}
	return "//" + strings.ToLower(server) + "/" + strings.ToLower(share), strings.Join(stack, "/"), true
}

func matchesTrustedUNCRoot(trustedRoots []string, candidate string) bool {
	candOrigin, candRel, isUNC := parseUNCPath(candidate)
	if !isUNC || candOrigin == "" || candRel == "" {
		return false
	}
	candRelLower := strings.ToLower(candRel)
	for _, root := range trustedRoots {
		rootOrigin, rootRel, rootIsUNC := parseUNCPath(root)
		if !rootIsUNC || rootOrigin == "" || rootOrigin != candOrigin {
			continue
		}
		if rootRel == "" {
			return true
		}
		rootRelLower := strings.ToLower(rootRel)
		if strings.HasPrefix(candRelLower, rootRelLower+"/") {
			return true
		}
	}
	return false
}

func (s *Service) resolveTrustedStrmLocalPath(rawPath string, ic *itemContext, strmSrc *storage.DownloadSource) (string, int64, error) {
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" {
		return "", 0, fmt.Errorf("%w: .strm 本地路径为空", ErrInvalidArgument)
	}
	if isSensitivePOSIXRawPath(rawPath) {
		return "", 0, fmt.Errorf("%w: 拒绝访问系统敏感目录中的 .strm 目标: %s", ErrInvalidArgument, rawPath)
	}

	trustedRoots := s.trustedStrmLocalRoots(ic, strmSrc)
	if len(trustedRoots) == 0 {
		return "", 0, fmt.Errorf("%w: 未配置受信任本地媒体根目录，拒绝访问本地 .strm 目标", ErrInvalidArgument)
	}

	// Reject untrusted UNC / Windows device paths BEFORE any filepath.Abs / EvalSymlinks / Stat call
	// so Windows never initiates an outbound SMB connection to an untrusted host.
	if _, _, isUNC := parseUNCPath(rawPath); isUNC {
		if !matchesTrustedUNCRoot(trustedRoots, rawPath) {
			return "", 0, fmt.Errorf("%w: .strm UNC 路径未命中受信任同源 UNC 根目录: %s", ErrInvalidArgument, rawPath)
		}
	}

	isAbs := filepath.IsAbs(rawPath) || isWindowsDrivePath(rawPath) || strings.HasPrefix(rawPath, "/") || strings.HasPrefix(rawPath, `\`)
	var candidate string
	if isAbs {
		candidate = filepath.Clean(rawPath)
	} else {
		baseDir := ""
		if strmSrc != nil && strings.TrimSpace(strmSrc.LocalPath) != "" {
			baseDir = filepath.Dir(strmSrc.LocalPath)
		} else if ic != nil && ic.client != nil && ic.item != nil && ic.item.TargetDirID != "" {
			if r, ok := ic.client.(storage.OSPathResolver); ok {
				if p, ok := r.ResolveOSPath(ic.item.TargetDirID); ok {
					baseDir = p
				}
			}
		}
		if baseDir == "" {
			return "", 0, fmt.Errorf("%w: 无法解析相对 .strm 路径（缺少本地目录上下文）: %s", ErrInvalidArgument, rawPath)
		}
		candidate = filepath.Join(baseDir, filepath.FromSlash(rawPath))
	}

	forbiddenRoots := s.forbiddenStrmLocalRoots()

	absCandidate, err := filepath.Abs(candidate)
	if err != nil {
		return "", 0, fmt.Errorf("%w: 规范化 .strm 本地路径失败: %v", ErrInvalidArgument, err)
	}
	if _, _, isUNC := parseUNCPath(absCandidate); isUNC {
		if !matchesTrustedUNCRoot(trustedRoots, absCandidate) {
			return "", 0, fmt.Errorf("%w: .strm UNC 路径未命中受信任同源 UNC 根目录: %s", ErrInvalidArgument, rawPath)
		}
	}
	for _, forb := range forbiddenRoots {
		if isPathSameOrUnderOS(forb, absCandidate) {
			return "", 0, fmt.Errorf("%w: 拒绝访问受限系统或数据目录中的 .strm 目标: %s", ErrInvalidArgument, rawPath)
		}
	}

	realTarget, err := filepath.EvalSymlinks(absCandidate)
	if err != nil {
		inTrusted := false
		for _, root := range trustedRoots {
			if isPathStrictlyInsideOS(root, absCandidate) {
				inTrusted = true
				break
			}
		}
		if !inTrusted {
			return "", 0, fmt.Errorf("%w: .strm 本地目标路径越界，不在受信任根目录内: %s", ErrInvalidArgument, rawPath)
		}
		if st, lerr := os.Lstat(absCandidate); lerr == nil && st.Mode()&os.ModeSymlink != 0 {
			return "", 0, fmt.Errorf("%w: .strm 指向的符号链接无效或越界: %s", ErrInvalidArgument, rawPath)
		}
		if errors.Is(err, os.ErrNotExist) {
			return "", 0, fmt.Errorf("%w: .strm 指向的本地媒体文件不存在: %s", ErrNotFound, rawPath)
		}
		return "", 0, fmt.Errorf("%w: 解析 .strm 本地目标路径失败: %v", ErrInvalidArgument, err)
	}

	realAbs, err := filepath.Abs(realTarget)
	if err != nil {
		return "", 0, fmt.Errorf("%w: 规范化 .strm 真实路径失败: %v", ErrInvalidArgument, err)
	}
	if isSensitivePOSIXRawPath(realAbs) {
		return "", 0, fmt.Errorf("%w: 拒绝访问系统敏感目录中的 .strm 目标: %s", ErrInvalidArgument, rawPath)
	}
	for _, forb := range forbiddenRoots {
		if isPathSameOrUnderOS(forb, realAbs) {
			return "", 0, fmt.Errorf("%w: 拒绝访问受限系统或数据目录中的 .strm 目标: %s", ErrInvalidArgument, rawPath)
		}
	}

	inTrusted := false
	for _, root := range trustedRoots {
		if isPathStrictlyInsideOS(root, realAbs) {
			inTrusted = true
			break
		}
	}
	if !inTrusted {
		return "", 0, fmt.Errorf("%w: .strm 本地目标路径越界，不在受信任根目录内: %s", ErrInvalidArgument, rawPath)
	}

	st, err := os.Stat(realAbs)
	if err != nil {
		return "", 0, fmt.Errorf("%w: 读取 .strm 本地目标失败: %v", ErrInvalidArgument, err)
	}
	if st.IsDir() {
		return "", 0, fmt.Errorf("%w: .strm 本地目标是目录而非媒体文件: %s", ErrInvalidArgument, rawPath)
	}
	if !st.Mode().IsRegular() {
		return "", 0, fmt.Errorf("%w: .strm 本地目标不是普通媒体文件: %s", ErrInvalidArgument, rawPath)
	}
	return realAbs, st.Size(), nil
}

func (s *Service) trustedStrmLocalRoots(ic *itemContext, strmSrc *storage.DownloadSource) []string {
	if ic == nil {
		return nil
	}
	seen := make(map[string]struct{})
	var roots []string
	addRoot := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" {
			return
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return
		}
		if real, err := filepath.EvalSymlinks(abs); err == nil && real != "" {
			abs = real
		}
		abs = filepath.Clean(abs)
		if abs == "/" || abs == `\` {
			return
		}
		if st, serr := os.Stat(abs); serr == nil && !st.IsDir() {
			return
		}
		key := abs
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		roots = append(roots, abs)
	}

	isLocalBackend := ic.root != nil && strings.EqualFold(ic.root.Backend, config.BackendLocal)
	isPureRemoteStrm := (strmSrc == nil || strings.TrimSpace(strmSrc.LocalPath) == "") && !isLocalBackend

	if isLocalBackend {
		if r, ok := ic.client.(storage.OSPathResolver); ok {
			if resolved, ok := r.ResolveOSPath(ic.root.RootPath); ok {
				addRoot(resolved)
			}
		}
		if strings.TrimSpace(ic.cfg.LocalRoot) == "" || isStandaloneLocalRootPath(ic.cfg.LocalRoot, ic.root.RootPath) {
			addRoot(ic.root.RootPath)
		}
	}
	if !isPureRemoteStrm && strings.TrimSpace(ic.cfg.LocalRoot) != "" {
		addRoot(ic.cfg.LocalRoot)
	}
	if strings.TrimSpace(ic.cfg.Cover.LocalMountPrefix) != "" {
		addRoot(ic.cfg.Cover.LocalMountPrefix)
	}
	return roots
}

func (s *Service) forbiddenStrmLocalRoots() []string {
	seen := make(map[string]struct{})
	var out []string
	addForb := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" {
			return
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return
		}
		abs = filepath.Clean(abs)
		key := abs
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if _, dup := seen[key]; !dup {
			seen[key] = struct{}{}
			out = append(out, abs)
		}
		if real, err := filepath.EvalSymlinks(abs); err == nil && real != "" {
			real = filepath.Clean(real)
			rkey := real
			if runtime.GOOS == "windows" {
				rkey = strings.ToLower(rkey)
			}
			if _, dup := seen[rkey]; !dup {
				seen[rkey] = struct{}{}
				out = append(out, real)
			}
		}
	}

	if s != nil && strings.TrimSpace(s.opts.DataDir) != "" {
		addForb(s.opts.DataDir)
	}
	for _, sysDir := range []string{"/etc", "/private/etc", "/proc", "/sys", "/dev", "/root", "/boot", "/var/run", "/run"} {
		addForb(sysDir)
	}
	if runtime.GOOS == "windows" {
		for _, envKey := range []string{"SystemRoot", "WINDIR", "ProgramData"} {
			if val := strings.TrimSpace(os.Getenv(envKey)); val != "" {
				addForb(val)
			}
		}
	}
	return out
}

func isSensitivePOSIXRawPath(raw string) bool {
	norm := strings.ToLower(cleanSlash(raw))
	if norm == "" {
		return false
	}
	for _, prefix := range []string{"/etc", "/private/etc", "/proc", "/sys", "/dev", "/root", "/boot", "/var/run", "/run"} {
		if norm == prefix || strings.HasPrefix(norm, prefix+"/") {
			return true
		}
	}
	return false
}

func isPathStrictlyInsideOS(base, target string) bool {
	b := filepath.Clean(base)
	t := filepath.Clean(target)
	if runtime.GOOS == "windows" {
		b = strings.ToLower(b)
		t = strings.ToLower(t)
	}
	rel, err := filepath.Rel(b, t)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// BuildFFmpegPipeArgs constructs safe FFmpeg CLI arguments for streaming remux or H.264/AAC fragmented MP4
// transcoding to stdout (`pipe:1`), never passing untrusted strings through a shell.
func BuildFFmpegPipeArgs(src *storage.DownloadSource, transcode bool, seekSec float64) ([]string, error) {
	return buildFFmpegPipeArgs(context.Background(), src, transcode, seekSec)
}

func buildFFmpegPipeArgs(ctx context.Context, src *storage.DownloadSource, transcode bool, seekSec float64) ([]string, error) {
	if src == nil {
		return nil, fmt.Errorf("%w: download source is nil", ErrInvalidArgument)
	}
	target := strings.TrimSpace(src.LocalPath)
	isLocal := target != ""
	if !isLocal {
		target = strings.TrimSpace(src.URL)
	}
	if target == "" {
		return nil, fmt.Errorf("%w: download source has neither local path nor URL", ErrInvalidArgument)
	}
	if !isLocal {
		if !strings.HasPrefix(strings.ToLower(target), "http://") && !strings.HasPrefix(strings.ToLower(target), "https://") {
			return nil, fmt.Errorf("%w: unsafe stream URL scheme", ErrInvalidArgument)
		}
		if err := netguard.ValidateNoCloudMetadataURLWithDNS(ctx, target); err != nil {
			return nil, fmt.Errorf("%w: unsafe stream URL: %v", ErrInvalidArgument, err)
		}
	}

	whitelist := "http,https,tcp,tls,crypto,pipe"
	if isLocal {
		whitelist = "file,pipe"
	}
	args := []string{
		"-nostdin",
		"-hide_banner",
		"-loglevel", "error",
		"-protocol_whitelist", whitelist,
	}
	if !isLocal {
		args = append(args, sanitizeFFmpegHeaders(src.Headers)...)
	}
	if seekSec > 0 {
		args = append(args, "-ss", fmt.Sprintf("%.3f", seekSec))
	}
	if isLocal {
		// Prevent filenames starting with "-" from being parsed as FFmpeg flags.
		abs := filepath.Clean(target)
		if strings.HasPrefix(abs, "-") {
			abs = "." + string(filepath.Separator) + abs
		}
		args = append(args, "-i", abs)
	} else {
		args = append(args, "-i", target)
	}

	args = append(args, "-threads", "2")
	if transcode {
		args = append(args,
			"-c:v", "libx264",
			"-preset", "veryfast",
			"-crf", "23",
			"-pix_fmt", "yuv420p",
			"-c:a", "aac",
			"-b:a", "192k",
		)
	} else {
		args = append(args, "-c", "copy")
	}
	args = append(args,
		"-movflags", "frag_keyframe+empty_moov+default_base_moof",
		"-f", "mp4",
		"pipe:1",
	)
	return args, nil
}

// BuildFFmpegCommand constructs an *exec.Cmd ready to stream fragmented MP4 on stdout.
func (s *Service) BuildFFmpegCommand(ctx context.Context, src *storage.DownloadSource, transcode bool, seekSec float64) (*exec.Cmd, error) {
	args, err := buildFFmpegPipeArgs(ctx, src, transcode, seekSec)
	if err != nil {
		return nil, err
	}
	bin := "ffmpeg"
	if s != nil && strings.TrimSpace(s.opts.FFmpegPath) != "" {
		bin = strings.TrimSpace(s.opts.FFmpegPath)
	}
	return exec.CommandContext(ctx, bin, args...), nil
}

func sanitizeFFmpegHeaders(headers map[string]string) []string {
	if len(headers) == 0 {
		return nil
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var args []string
	var buf strings.Builder
	stripCtl := func(s string) string {
		s = strings.ReplaceAll(s, "\r", "")
		s = strings.ReplaceAll(s, "\n", "")
		s = strings.ReplaceAll(s, "\x00", "")
		return strings.TrimSpace(s)
	}
	for _, rk := range keys {
		k := stripCtl(rk)
		v := stripCtl(headers[rk])
		if k == "" || v == "" || strings.Contains(k, ":") {
			continue
		}
		if strings.EqualFold(k, "user-agent") {
			args = append(args, "-user_agent", v)
			continue
		}
		buf.WriteString(k)
		buf.WriteString(": ")
		buf.WriteString(v)
		buf.WriteString("\r\n")
	}
	if buf.Len() > 0 {
		args = append(args, "-headers", buf.String())
	}
	return args
}

func videoContentType(name string) string {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(name))) {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".mkv":
		return "video/x-matroska"
	case ".mov":
		return "video/quicktime"
	case ".avi":
		return "video/x-msvideo"
	case ".ts", ".m2ts":
		return "video/mp2t"
	default:
		return "application/octet-stream"
	}
}
