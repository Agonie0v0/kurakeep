package library

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// StreamSource resolves a playable asset (feature video or trailer) for HTTP Range proxy streaming
// or optional FFmpeg remux/transcode pipe streaming.
type StreamSource struct {
	ItemID         int64                   `json:"item_id"`
	AssetKind      string                  `json:"asset_kind"` // feature | trailer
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
				break
			}
		}
		if fileID == "" && ic.item.PrimaryFileID != "" {
			fileID = ic.item.PrimaryFileID
			size = ic.item.FileSize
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
	src, err := acc.GetDownloadSource(ctx, fileID, downloadOptsFromConfig(ic.cfg))
	if err != nil {
		return nil, err
	}

	out := &StreamSource{
		ItemID:         itemID,
		AssetKind:      kind,
		FileName:       fileName,
		ContentType:    videoContentType(fileName),
		Size:           size,
		DownloadSource: src,
		Transcode:      transcode,
	}
	if transcode {
		args, err := BuildFFmpegPipeArgs(src, true, 0)
		if err != nil {
			return nil, err
		}
		out.FFmpegPath = s.opts.FFmpegPath
		out.FFmpegArgs = args
		out.ContentType = "video/mp4"
	}
	return out, nil
}

// BuildFFmpegPipeArgs constructs safe FFmpeg CLI arguments for streaming remux or H.264/AAC fragmented MP4
// transcoding to stdout (`pipe:1`), never passing untrusted strings through a shell.
func BuildFFmpegPipeArgs(src *storage.DownloadSource, transcode bool, seekSec float64) ([]string, error) {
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
	if !isLocal && !strings.HasPrefix(strings.ToLower(target), "http://") && !strings.HasPrefix(strings.ToLower(target), "https://") {
		return nil, fmt.Errorf("%w: unsafe stream URL scheme", ErrInvalidArgument)
	}

	args := []string{"-hide_banner", "-loglevel", "error"}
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
	args, err := BuildFFmpegPipeArgs(src, transcode, seekSec)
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
