package cover

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/storage"
)

const (
	defaultProbeTimeout   = 15 * time.Second
	defaultCaptureTimeout = 25 * time.Second
)

// Capturer wraps ffmpeg and ffprobe to capture single remote or local video frames.
type Capturer struct {
	FFmpegPath     string
	FFprobePath    string
	ProbeTimeout   time.Duration
	CaptureTimeout time.Duration
}

// NewCapturer constructs a Capturer locating ffmpeg/ffprobe on PATH.
func NewCapturer() *Capturer {
	ffmpegBin := "ffmpeg"
	ffprobeBin := "ffprobe"
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		ffmpegBin = p
		sibling := filepath.Join(filepath.Dir(p), "ffprobe"+filepath.Ext(p))
		if _, statErr := exec.LookPath(sibling); statErr == nil {
			ffprobeBin = sibling
		}
	}
	if p, err := exec.LookPath("ffprobe"); err == nil {
		ffprobeBin = p
	}
	return &Capturer{
		FFmpegPath:     ffmpegBin,
		FFprobePath:    ffprobeBin,
		ProbeTimeout:   defaultProbeTimeout,
		CaptureTimeout: defaultCaptureTimeout,
	}
}

// Available reports whether an executable ffmpeg binary can be found.
func (c *Capturer) Available() bool {
	if c == nil {
		return false
	}
	bin := strings.TrimSpace(c.FFmpegPath)
	if bin == "" {
		bin = "ffmpeg"
	}
	_, err := exec.LookPath(bin)
	return err == nil
}

// ProbeDuration returns video duration in seconds via DownloadSource metadata or ffprobe.
func (c *Capturer) ProbeDuration(ctx context.Context, src *storage.DownloadSource) (float64, error) {
	if src == nil {
		return 0, errors.New("视频源为空")
	}
	if src.Duration > 0 {
		return src.Duration, nil
	}
	if !c.Available() {
		return 0, errors.New("系统未安装 ffmpeg/ffprobe")
	}
	target := sourceTarget(src)
	if target == "" {
		return 0, errors.New("缺少视频文件路径或直链")
	}

	timeout := c.ProbeTimeout
	if timeout <= 0 {
		timeout = defaultProbeTimeout
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var args []string
	args = append(args, "-v", "error")
	if src.LocalPath == "" {
		args = append(args, buildHTTPHeaderArgs(src.Headers)...)
	}
	args = append(args,
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		target,
	)

	cmd := exec.CommandContext(pctx, c.ffprobeBin(), args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("ffprobe 探测时长失败: %w (%s)", err, trimCmdErr(out))
	}
	durStr := strings.TrimSpace(string(out))
	dur, parseErr := strconv.ParseFloat(durStr, 64)
	if parseErr != nil || dur <= 0 {
		return 0, fmt.Errorf("无法解析视频时长: %q", durStr)
	}
	return dur, nil
}

// CaptureAt extracts a single frame at sec using fast input seeking.
func (c *Capturer) CaptureAt(ctx context.Context, src *storage.DownloadSource, sec float64) (image.Image, error) {
	if src == nil {
		return nil, errors.New("视频源为空")
	}
	if !c.Available() {
		return nil, errors.New("系统未安装 ffmpeg，无法抽帧")
	}
	target := sourceTarget(src)
	if target == "" {
		return nil, errors.New("缺少视频文件路径或直链")
	}
	if sec < 0 {
		sec = 0
	}

	timeout := c.CaptureTimeout
	if timeout <= 0 {
		timeout = defaultCaptureTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var args []string
	args = append(args, "-hide_banner", "-loglevel", "error")
	if src.LocalPath == "" {
		args = append(args, buildHTTPHeaderArgs(src.Headers)...)
	}
	args = append(args,
		"-ss", fmt.Sprintf("%.3f", sec),
		"-i", target,
		"-frames:v", "1",
		"-q:v", "2",
		"-f", "image2pipe",
		"-vcodec", "mjpeg",
		"pipe:1",
	)

	cmd := exec.CommandContext(cctx, c.ffmpegBin(), args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	data, readErr := io.ReadAll(io.LimitReader(stdout, MaxCoverBytes))
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, readErr
	}
	if waitErr != nil {
		return nil, fmt.Errorf("ffmpeg 抽帧失败 (ss=%.1fs): %w (%s)", sec, waitErr, trimCmdErr(stderr.Bytes()))
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("ffmpeg 未输出图像数据 (ss=%.1fs)", sec)
	}
	img, _, decErr := image.Decode(bytes.NewReader(data))
	if decErr != nil {
		return nil, fmt.Errorf("解码 ffmpeg 输出帧失败: %w", decErr)
	}
	return img, nil
}

// CaptureBest probes duration (when possible), captures candidate frames at configured percents,
// and returns the frame with the highest visual score alongside the chosen timestamp.
func (c *Capturer) CaptureBest(ctx context.Context, src *storage.DownloadSource, percents []int) (image.Image, float64, error) {
	if !c.Available() {
		return nil, 0, errors.New("系统未安装 ffmpeg，无法抽帧")
	}
	if len(percents) == 0 {
		percents = []int{15, 30, 50}
	}

	dur, durErr := c.ProbeDuration(ctx, src)
	var timestamps []float64
	if durErr == nil && dur >= 2.0 {
		for _, pct := range percents {
			ts := dur * float64(pct) / 100.0
			if ts < 0.5 {
				ts = 0.5
			}
			if ts > dur-0.5 {
				ts = max(0.1, dur-0.5)
			}
			timestamps = append(timestamps, ts)
		}
	} else {
		timestamps = []float64{45, 180, 420, 2.0}
	}

	var (
		bestImg   image.Image
		bestTs    float64
		bestScore = -1e18
		lastErr   error
	)
	for _, ts := range timestamps {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		img, err := c.CaptureAt(ctx, src, ts)
		if err != nil {
			lastErr = err
			continue
		}
		score := ScoreFrame(img)
		if bestImg == nil || score > bestScore {
			bestImg = img
			bestTs = ts
			bestScore = score
		}
	}
	if bestImg == nil {
		if lastErr != nil {
			return nil, 0, lastErr
		}
		return nil, 0, errors.New("未能抽取到有效视频帧")
	}
	return bestImg, bestTs, nil
}

func (c *Capturer) ffmpegBin() string {
	if strings.TrimSpace(c.FFmpegPath) != "" {
		return c.FFmpegPath
	}
	return "ffmpeg"
}

func (c *Capturer) ffprobeBin() string {
	if strings.TrimSpace(c.FFprobePath) != "" {
		return c.FFprobePath
	}
	return "ffprobe"
}

func sourceTarget(src *storage.DownloadSource) string {
	if src == nil {
		return ""
	}
	if strings.TrimSpace(src.LocalPath) != "" {
		return strings.TrimSpace(src.LocalPath)
	}
	return strings.TrimSpace(src.URL)
}

func buildHTTPHeaderArgs(headers map[string]string) []string {
	if len(headers) == 0 {
		return nil
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var args []string
	var headerLines strings.Builder
	for _, k := range keys {
		val := strings.TrimSpace(headers[k])
		if val == "" {
			continue
		}
		if strings.EqualFold(k, "user-agent") {
			args = append(args, "-user_agent", val)
			continue
		}
		headerLines.WriteString(k)
		headerLines.WriteString(": ")
		headerLines.WriteString(val)
		headerLines.WriteString("\r\n")
	}
	if headerLines.Len() > 0 {
		args = append(args, "-headers", headerLines.String())
	}
	return args
}

func trimCmdErr(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 240 {
		return s[:240] + "..."
	}
	return s
}
