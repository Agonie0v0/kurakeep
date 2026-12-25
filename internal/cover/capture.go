package cover

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/netguard"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// MediaProbeInfo holds video stream dimensions, codec, bitrate, and duration probed by ffprobe.
type MediaProbeInfo struct {
	Width    int     `json:"width,omitempty"`
	Height   int     `json:"height,omitempty"`
	Codec    string  `json:"codec,omitempty"`
	Bitrate  int64   `json:"bitrate,omitempty"`
	Duration float64 `json:"duration,omitempty"`
}

// CaptureOptions configures frame capture behavior for CaptureBestWithOptions.
type CaptureOptions struct {
	CheckAntiFake            bool
	SkipProbeIfDurationKnown bool
	LargerProbe              bool
	ShallowFallbackOnly      bool
	FixedOffsetSec           *float64
}

var (
	// ErrCaptureTimeout indicates ffmpeg exceeded its capture timeout or was killed (e.g. slow 4K seek or OOM).
	ErrCaptureTimeout = errors.New("抽帧超时或进程被终止（可能为4K远程读取慢或内存受限）")
	// ErrCaptureRateLimited indicates remote storage rejected or throttled the request (HTTP 403/429/503).
	ErrCaptureRateLimited = errors.New("远端存储拒绝或限流（HTTP 403/429/503）")
	// ErrCaptureTransient indicates a transient remote stream/header error (e.g. moov atom not found or I/O reset).
	ErrCaptureTransient = errors.New("远端视频流瞬时读取失败")
)

// IsTimeoutCaptureError reports whether err was caused by capture timeout or SIGKILL/OOM.
func IsTimeoutCaptureError(err error) bool {
	return errors.Is(err, ErrCaptureTimeout)
}

// IsRateLimitCaptureError reports whether err indicates remote HTTP throttling or rejection.
func IsRateLimitCaptureError(err error) bool {
	return errors.Is(err, ErrCaptureRateLimited)
}

// IsTransientCaptureError reports whether err is a transient remote capture error worth a single paced retry.
func IsTransientCaptureError(err error) bool {
	return errors.Is(err, ErrCaptureTimeout) || errors.Is(err, ErrCaptureTransient)
}

// CaptureResult holds the best captured cover frame together with probe metadata and anti-fake findings.
type CaptureResult struct {
	Image         image.Image     `json:"-"`
	Timestamp     float64         `json:"timestamp"`
	Probe         *MediaProbeInfo `json:"probe,omitempty"`
	SuspectReason string          `json:"suspect_reason,omitempty"`
	FrameCount    int             `json:"frame_count"`
}

type capturedFrame struct {
	img   image.Image
	ts    float64
	score float64
	dhash uint64
}

const (
	defaultProbeTimeout     = 15 * time.Second
	defaultCaptureTimeout   = 45 * time.Second
	cmdWaitDelay            = 3 * time.Second
	minSampleGapSec         = 0.8
	earlyStopScoreThreshold = 40.0
	maxAntiFakeConcurrency  = 3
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
	target, isLocal, tErr := safeMediaInputTargetWithContext(ctx, src)
	if tErr != nil {
		return 0, tErr
	}
	if !c.Available() {
		return 0, errors.New("系统未安装 ffmpeg/ffprobe")
	}

	timeout := c.ProbeTimeout
	if timeout <= 0 {
		timeout = defaultProbeTimeout
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	args := buildProbeDurationArgs(target, isLocal, src.Headers)

	cmd := exec.CommandContext(pctx, c.ffprobeBin(), args...)
	cmd.WaitDelay = cmdWaitDelay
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
	return c.captureAtWithOptions(ctx, src, sec, false)
}

func (c *Capturer) captureAtWithOptions(ctx context.Context, src *storage.DownloadSource, sec float64, largerProbe bool) (image.Image, error) {
	if src == nil {
		return nil, errors.New("视频源为空")
	}
	target, isLocal, tErr := safeMediaInputTargetWithContext(ctx, src)
	if tErr != nil {
		return nil, tErr
	}
	if !c.Available() {
		return nil, errors.New("系统未安装 ffmpeg，无法抽帧")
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

	args := buildCaptureAtArgsWithProbe(target, isLocal, src.Headers, sec, largerProbe)

	cmd := exec.CommandContext(cctx, c.ffmpegBin(), args...)
	cmd.WaitDelay = cmdWaitDelay
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	data, readErr := io.ReadAll(io.LimitReader(stdout, MaxCoverBytes+1))
	overflow := int64(len(data)) > MaxCoverBytes
	if overflow || readErr != nil {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_, _ = io.Copy(io.Discard, stdout)
		_ = stdout.Close()
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			cause := waitErr
			if cause == nil {
				cause = readErr
			}
			return nil, classifyFFmpegCaptureError(ctx, cctx, isLocal, sec, cause, stderr.Bytes())
		}
		return nil, readErr
	}
	if overflow {
		return nil, fmt.Errorf("ffmpeg 输出图像体积超过 %d MB 上限 (ss=%.1fs)", MaxCoverBytes/(1024*1024), sec)
	}
	if waitErr != nil {
		return nil, classifyFFmpegCaptureError(ctx, cctx, isLocal, sec, waitErr, stderr.Bytes())
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("ffmpeg 未输出图像数据 (ss=%.1fs)", sec)
	}
	if _, cfgErr := decodeImageDimensions(data); cfgErr != nil {
		return nil, fmt.Errorf("校验 ffmpeg 输出帧尺寸失败: %w", cfgErr)
	}
	img, _, decErr := image.Decode(bytes.NewReader(data))
	if decErr != nil {
		return nil, fmt.Errorf("解码 ffmpeg 输出帧失败: %w", decErr)
	}
	return img, nil
}

func classifyFFmpegCaptureError(parentCtx, cmdCtx context.Context, isLocal bool, sec float64, waitErr error, stderr []byte) error {
	errMsg := trimCmdErr(stderr)
	if parentCtx != nil && parentCtx.Err() != nil {
		return parentCtx.Err()
	}
	timedOut := cmdCtx != nil && errors.Is(cmdCtx.Err(), context.DeadlineExceeded)
	lowerWait := strings.ToLower(waitErr.Error())
	if timedOut || strings.Contains(lowerWait, "signal: killed") {
		return fmt.Errorf("%w: ffmpeg 抽帧失败 (ss=%.1fs): %w (%s)", ErrCaptureTimeout, sec, waitErr, errMsg)
	}
	if !isLocal {
		lowerErr := strings.ToLower(errMsg)
		switch {
		case strings.Contains(lowerErr, "429 too many") ||
			strings.Contains(lowerErr, "server returned 429") ||
			strings.Contains(lowerErr, "http error 429") ||
			strings.Contains(lowerErr, "403 forbidden") ||
			strings.Contains(lowerErr, "server returned 403") ||
			strings.Contains(lowerErr, "http error 403") ||
			strings.Contains(lowerErr, "503 service") ||
			strings.Contains(lowerErr, "server returned 503") ||
			strings.Contains(lowerErr, "http error 503"):
			return fmt.Errorf("%w: ffmpeg 抽帧失败 (ss=%.1fs): %w (%s)", ErrCaptureRateLimited, sec, waitErr, errMsg)
		case strings.Contains(lowerErr, "moov atom not found") ||
			strings.Contains(lowerErr, "invalid data found") ||
			strings.Contains(lowerErr, "connection reset") ||
			strings.Contains(lowerErr, "connection refused") ||
			strings.Contains(lowerErr, "broken pipe") ||
			strings.Contains(lowerErr, "timed out") ||
			strings.Contains(lowerErr, "i/o error") ||
			strings.Contains(lowerErr, "end of file") ||
			strings.Contains(lowerErr, "server returned 5") ||
			strings.Contains(lowerErr, "http error 5"):
			return fmt.Errorf("%w: ffmpeg 抽帧失败 (ss=%.1fs): %w (%s)", ErrCaptureTransient, sec, waitErr, errMsg)
		}
	}
	return fmt.Errorf("ffmpeg 抽帧失败 (ss=%.1fs): %w (%s)", sec, waitErr, errMsg)
}

// ProbeMediaInfo probes video resolution, codec, bitrate, and duration in a single ffprobe JSON call.
func (c *Capturer) ProbeMediaInfo(ctx context.Context, src *storage.DownloadSource) (*MediaProbeInfo, error) {
	if src == nil {
		return nil, errors.New("视频源为空")
	}
	target, isLocal, tErr := safeMediaInputTargetWithContext(ctx, src)
	if tErr != nil {
		return nil, tErr
	}
	if !c.ffprobeAvailable() {
		return nil, errors.New("系统未安装 ffmpeg/ffprobe")
	}

	timeout := c.ProbeTimeout
	if timeout <= 0 {
		timeout = defaultProbeTimeout
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	args := buildProbeMediaInfoArgs(target, isLocal, src.Headers)

	cmd := exec.CommandContext(pctx, c.ffprobeBin(), args...)
	cmd.WaitDelay = cmdWaitDelay
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffprobe 探测媒体信息失败: %w (%s)", err, trimCmdErr(stderr.Bytes()))
	}

	var parsed struct {
		Streams []struct {
			Width     int    `json:"width"`
			Height    int    `json:"height"`
			CodecName string `json:"codec_name"`
			BitRate   string `json:"bit_rate"`
			Duration  string `json:"duration"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
			BitRate  string `json:"bit_rate"`
		} `json:"format"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		return nil, fmt.Errorf("解析 ffprobe JSON 失败: %w", err)
	}

	info := &MediaProbeInfo{}
	if len(parsed.Streams) > 0 {
		st := parsed.Streams[0]
		info.Width = st.Width
		info.Height = st.Height
		info.Codec = strings.ToLower(strings.TrimSpace(st.CodecName))
		if br, err := strconv.ParseInt(strings.TrimSpace(st.BitRate), 10, 64); err == nil && br > 0 {
			info.Bitrate = br
		}
		if d, err := strconv.ParseFloat(strings.TrimSpace(st.Duration), 64); err == nil && d > 0 {
			info.Duration = d
		}
	}
	if d, err := strconv.ParseFloat(strings.TrimSpace(parsed.Format.Duration), 64); err == nil && d > 0 {
		info.Duration = d
	}
	if br, err := strconv.ParseInt(strings.TrimSpace(parsed.Format.BitRate), 10, 64); err == nil && br > 0 {
		info.Bitrate = br
	}
	if info.Duration <= 0 && src.Duration > 0 {
		info.Duration = src.Duration
	}

	if info.Width <= 0 && info.Height <= 0 && info.Codec == "" && info.Duration <= 0 && info.Bitrate <= 0 {
		return nil, errors.New("ffprobe 未返回有效媒体流信息")
	}
	return info, nil
}

// CaptureBest probes duration (when possible), captures candidate frames at configured percents,
// and returns the frame with the highest visual score alongside the chosen timestamp.
func (c *Capturer) CaptureBest(ctx context.Context, src *storage.DownloadSource, percents []int) (image.Image, float64, error) {
	res, err := c.CaptureBestDetailed(ctx, src, percents, false)
	if err != nil {
		return nil, 0, err
	}
	if res == nil || res.Image == nil {
		return nil, 0, errors.New("未能抽取到有效视频帧")
	}
	return res.Image, res.Timestamp, nil
}

// CaptureBestDetailed probes media info once, captures frames at configured percents, picks the
// highest-scoring frame, and optionally runs 3-frame dHash / flatness anti-fake analysis with
// zero extra stream pulls.
func (c *Capturer) CaptureBestDetailed(ctx context.Context, src *storage.DownloadSource, percents []int, checkAntiFake bool) (*CaptureResult, error) {
	return c.CaptureBestWithOptions(ctx, src, percents, CaptureOptions{
		CheckAntiFake: checkAntiFake,
	})
}

// CaptureBestWithOptions captures frames with configurable early-stop, concurrent anti-fake
// sampling, and optional skipping of ffprobe when src.Duration is already known.
func (c *Capturer) CaptureBestWithOptions(ctx context.Context, src *storage.DownloadSource, percents []int, opts CaptureOptions) (*CaptureResult, error) {
	if !c.Available() {
		return nil, errors.New("系统未安装 ffmpeg，无法抽帧")
	}
	if src == nil {
		return nil, errors.New("视频源为空")
	}
	if opts.FixedOffsetSec != nil {
		offset := *opts.FixedOffsetSec
		if math.IsNaN(offset) || offset < 0.5 {
			offset = 0.5
		} else if offset > 600.0 {
			offset = 600.0
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		img, err := c.captureAtWithOptions(ctx, src, offset, opts.LargerProbe)
		if err == nil && img != nil {
			return &CaptureResult{
				Image:      img,
				Timestamp:  offset,
				FrameCount: 1,
			}, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if IsRateLimitCaptureError(err) {
			return &CaptureResult{
				FrameCount: 0,
			}, err
		}
		lastErr := err
		if offset > 2.0 {
			const shallowFallbackSec = 1.5
			sImg, sErr := c.captureAtWithOptions(ctx, src, shallowFallbackSec, opts.LargerProbe)
			if sErr == nil && sImg != nil {
				return &CaptureResult{
					Image:      sImg,
					Timestamp:  shallowFallbackSec,
					FrameCount: 1,
				}, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if sErr != nil {
				lastErr = sErr
			}
		}
		if IsRateLimitCaptureError(lastErr) || IsTimeoutCaptureError(lastErr) || errors.Is(lastErr, ErrCaptureTransient) {
			return &CaptureResult{
				FrameCount: 0,
			}, lastErr
		}
		const decodeReason = "视频无法解码或文件损坏"
		res := &CaptureResult{
			SuspectReason: decodeReason,
			FrameCount:    0,
		}
		if lastErr != nil {
			return res, fmt.Errorf("%s: %w", decodeReason, lastErr)
		}
		return res, errors.New(decodeReason)
	}
	if len(percents) == 0 {
		percents = []int{15, 30, 50}
	}

	var (
		probe *MediaProbeInfo
		dur   float64
	)
	if opts.ShallowFallbackOnly {
		dur = src.Duration
	} else if opts.SkipProbeIfDurationKnown && src.Duration > 0 {
		dur = src.Duration
	} else {
		var probeErr error
		probe, probeErr = c.ProbeMediaInfo(ctx, src)
		if probeErr != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if probeErr == nil && probe != nil && probe.Duration > 0 {
			dur = probe.Duration
		} else if src.Duration > 0 {
			dur = src.Duration
		}
	}

	var timestamps []float64
	if opts.ShallowFallbackOnly {
		timestamps = []float64{shallowFallbackTimestamp(dur)}
	} else {
		timestamps = buildSampleTimestamps(dur, percents)
	}

	var (
		frames              []capturedFrame
		bestImg             image.Image
		bestTs              float64
		bestScore           = -1e18
		lastErr             error
		firstSuccessIdx     = -1
		laterDecodeFailures = 0
	)

	if !opts.CheckAntiFake {
		sampleTimestamps := timestamps
		if !opts.ShallowFallbackOnly && dur > 0 && len(timestamps) >= 2 {
			sampleTimestamps = reorderTimestampsPrimaryFirst(timestamps)
		}
		triedShallowAfterTimeout := false
		for _, ts := range sampleTimestamps {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			img, err := c.captureAtWithOptions(ctx, src, ts, opts.LargerProbe)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				lastErr = err
				// Never hammer a rate-limited or broken remote stream with back-to-back retries.
				if IsRateLimitCaptureError(err) || errors.Is(err, ErrCaptureTransient) {
					break
				}
				// On deep-seek timeout, skip other deep offsets and try at most one shallow offset.
				if IsTimeoutCaptureError(err) && ts > 30 && !triedShallowAfterTimeout && !opts.ShallowFallbackOnly {
					triedShallowAfterTimeout = true
					shallowTS := shallowFallbackTimestamp(dur)
					if shallowTS < ts {
						if sImg, sErr := c.captureAtWithOptions(ctx, src, shallowTS, opts.LargerProbe); sErr == nil {
							sScore := ScoreFrame(sImg)
							frames = append(frames, capturedFrame{img: sImg, ts: shallowTS, score: sScore})
							if bestImg == nil || sScore > bestScore {
								bestImg = sImg
								bestTs = shallowTS
								bestScore = sScore
							}
						} else {
							if ctx.Err() != nil {
								return nil, ctx.Err()
							}
							lastErr = sErr
						}
					}
					break
				}
				continue
			}
			score := ScoreFrame(img)
			frames = append(frames, capturedFrame{
				img:   img,
				ts:    ts,
				score: score,
			})
			if bestImg == nil || score > bestScore {
				bestImg = img
				bestTs = ts
				bestScore = score
			}
			if score >= earlyStopScoreThreshold {
				break
			}
		}
	} else {
		type slotResult struct {
			img image.Image
			ts  float64
			err error
		}
		results := make([]slotResult, len(timestamps))
		workers := min(maxAntiFakeConcurrency, len(timestamps))
		if workers <= 1 {
			for idx, ts := range timestamps {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				img, err := c.captureAtWithOptions(ctx, src, ts, opts.LargerProbe)
				results[idx] = slotResult{img: img, ts: ts, err: err}
			}
		} else {
			sem := make(chan struct{}, workers)
			var wg sync.WaitGroup
		sampleLoop:
			for idx, ts := range timestamps {
				select {
				case <-ctx.Done():
					break sampleLoop
				case sem <- struct{}{}:
				}
				wg.Add(1)
				go func(i int, t float64) {
					defer wg.Done()
					defer func() { <-sem }()
					if ctx.Err() != nil {
						results[i] = slotResult{ts: t, err: ctx.Err()}
						return
					}
					img, err := c.captureAtWithOptions(ctx, src, t, opts.LargerProbe)
					results[i] = slotResult{img: img, ts: t, err: err}
				}(idx, ts)
			}
			wg.Wait()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}

		for idx, r := range results {
			if r.err != nil {
				lastErr = r.err
				if firstSuccessIdx >= 0 {
					laterDecodeFailures++
				}
				continue
			}
			if r.img == nil {
				continue
			}
			if firstSuccessIdx < 0 {
				firstSuccessIdx = idx
			}
			score := ScoreFrame(r.img)
			hash := ComputeDHash(r.img)
			frames = append(frames, capturedFrame{
				img:   r.img,
				ts:    r.ts,
				score: score,
				dhash: hash,
			})
			if bestImg == nil || score > bestScore {
				bestImg = r.img
				bestTs = r.ts
				bestScore = score
			}
		}
	}

	if len(frames) == 0 {
		if IsRateLimitCaptureError(lastErr) || IsTimeoutCaptureError(lastErr) || errors.Is(lastErr, ErrCaptureTransient) {
			return &CaptureResult{
				Probe:      probe,
				FrameCount: 0,
			}, lastErr
		}
		const decodeReason = "视频无法解码或文件损坏"
		res := &CaptureResult{
			Probe:         probe,
			SuspectReason: decodeReason,
			FrameCount:    0,
		}
		if lastErr != nil {
			return res, fmt.Errorf("%s: %w", decodeReason, lastErr)
		}
		return res, errors.New(decodeReason)
	}

	res := &CaptureResult{
		Image:      bestImg,
		Timestamp:  bestTs,
		Probe:      probe,
		FrameCount: len(frames),
	}
	if opts.CheckAntiFake {
		res.SuspectReason = evaluateAntiFakeFrames(frames)
		if res.SuspectReason == "" && dur >= 10.0 && firstSuccessIdx >= 0 && laterDecodeFailures >= 2 {
			res.SuspectReason = "视频后段多处抽帧解码失败，疑似流截断或文件损坏"
		}
	}
	return res, nil
}

func shallowFallbackTimestamp(dur float64) float64 {
	if dur <= 0 {
		return 5.0
	}
	if dur <= 2.0 {
		return max(0.1, dur*0.3)
	}
	ts := dur * 0.05
	if ts < 2.0 {
		ts = min(2.0, dur*0.3)
	}
	if ts > 10.0 {
		ts = 10.0
	}
	return ts
}

func reorderTimestampsPrimaryFirst(timestamps []float64) []float64 {
	if len(timestamps) <= 1 {
		return timestamps
	}
	mid := len(timestamps) / 2
	out := make([]float64, 0, len(timestamps))
	out = append(out, timestamps[mid])
	out = append(out, timestamps[:mid]...)
	out = append(out, timestamps[mid+1:]...)
	return out
}

func buildSampleTimestamps(dur float64, percents []int) []float64 {
	if len(percents) == 0 {
		percents = []int{15, 30, 50}
	}
	if dur <= 0 {
		return []float64{45, 180, 420, 2.0}
	}
	if dur < 1.0 {
		return []float64{max(0.0, dur*0.5)}
	}

	low, high := 0.5, dur-0.5
	if dur < 2.0 {
		low = 0.1
		high = max(low, dur-0.1)
	} else if high < low {
		high = low
	}

	var timestamps []float64
	for _, pct := range percents {
		ts := dur * float64(pct) / 100.0
		if ts < low {
			ts = low
		}
		if ts > high {
			ts = high
		}
		tooClose := false
		for _, prev := range timestamps {
			if math.Abs(ts-prev) < minSampleGapSec {
				tooClose = true
				break
			}
		}
		if !tooClose {
			timestamps = append(timestamps, ts)
		}
	}
	if len(timestamps) == 0 {
		timestamps = append(timestamps, low)
	}
	return timestamps
}

func evaluateAntiFakeFrames(frames []capturedFrame) string {
	if len(frames) == 0 {
		return "视频无法解码或文件损坏"
	}

	allFlat := true
	for _, f := range frames {
		if f.score >= -900 {
			allFlat = false
			break
		}
	}
	if allFlat {
		return "画面全程纯黑/纯白或无有效内容"
	}

	if len(frames) >= 2 {
		maxDist := 0
		for i := 0; i < len(frames); i++ {
			for j := i + 1; j < len(frames); j++ {
				if d := HammingDistance(frames[i].dhash, frames[j].dhash); d > maxDist {
					maxDist = d
				}
			}
		}
		if maxDist <= 3 {
			return "抽帧画面全程静止，疑似静态广告/假片"
		}
	}
	return ""
}

func (c *Capturer) ffprobeAvailable() bool {
	if c == nil {
		return false
	}
	_, err := exec.LookPath(c.ffprobeBin())
	return err == nil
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

func safeMediaInputTarget(src *storage.DownloadSource) (string, bool, error) {
	return safeMediaInputTargetWithContext(context.Background(), src)
}

func safeMediaInputTargetWithContext(ctx context.Context, src *storage.DownloadSource) (string, bool, error) {
	if src == nil {
		return "", false, errors.New("视频源为空")
	}
	if localPath := strings.TrimSpace(src.LocalPath); localPath != "" {
		clean := filepath.Clean(localPath)
		// Prevent filenames starting with "-" from being parsed as FFmpeg/FFprobe flags.
		if strings.HasPrefix(clean, "-") {
			clean = "." + string(filepath.Separator) + clean
		}
		return clean, true, nil
	}
	rawURL := strings.TrimSpace(src.URL)
	if rawURL == "" {
		return "", false, errors.New("缺少视频文件路径或直链")
	}
	lower := strings.ToLower(rawURL)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return "", false, errors.New("不安全的视频直链协议，仅支持 http/https")
	}
	if err := netguard.ValidateNoCloudMetadataURLWithDNS(ctx, rawURL); err != nil {
		return "", false, fmt.Errorf("不安全的视频直链目标: %w", err)
	}
	return rawURL, false, nil
}

func mediaProtocolWhitelist(isLocal, allowPipe bool) string {
	if isLocal {
		if allowPipe {
			return "file,pipe"
		}
		return "file"
	}
	if allowPipe {
		return "http,https,tcp,tls,crypto,pipe"
	}
	return "http,https,tcp,tls,crypto"
}

func buildProbeDurationArgs(target string, isLocal bool, headers map[string]string) []string {
	args := []string{"-v", "error", "-protocol_whitelist", mediaProtocolWhitelist(isLocal, false)}
	if !isLocal {
		args = append(args, buildHTTPHeaderArgs(headers)...)
	}
	args = append(args,
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
	)
	if isLocal {
		args = append(args, "--", target)
	} else {
		args = append(args, target)
	}
	return args
}

func buildCaptureAtArgs(target string, isLocal bool, headers map[string]string, sec float64) []string {
	return buildCaptureAtArgsWithProbe(target, isLocal, headers, sec, false)
}

func buildCaptureAtArgsWithProbe(target string, isLocal bool, headers map[string]string, sec float64, largerProbe bool) []string {
	args := []string{"-hide_banner", "-loglevel", "error", "-protocol_whitelist", mediaProtocolWhitelist(isLocal, true)}
	if !isLocal {
		args = append(args, "-rw_timeout", "30000000")
		args = append(args, buildHTTPHeaderArgs(headers)...)
	}
	analyzeDur := "2000000"
	probeSize := "2000000"
	if largerProbe {
		analyzeDur = "5000000"
		probeSize = "10000000"
	}
	args = append(args,
		"-threads", "2",
		"-analyzeduration", analyzeDur,
		"-probesize", probeSize,
		"-ss", fmt.Sprintf("%.3f", sec),
		"-i", target,
		"-an", "-sn", "-dn",
		"-frames:v", "1",
		"-q:v", "2",
		"-f", "image2pipe",
		"-vcodec", "mjpeg",
		"pipe:1",
	)
	return args
}

func buildProbeMediaInfoArgs(target string, isLocal bool, headers map[string]string) []string {
	args := []string{"-v", "error", "-protocol_whitelist", mediaProtocolWhitelist(isLocal, false)}
	if !isLocal {
		args = append(args, buildHTTPHeaderArgs(headers)...)
	}
	args = append(args,
		"-select_streams", "v:0",
		"-show_entries", "stream=width,height,codec_name:format=duration,bit_rate",
		"-of", "json",
	)
	if isLocal {
		args = append(args, "--", target)
	} else {
		args = append(args, target)
	}
	return args
}

func sanitizeHTTPHeaderPart(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\x00", "")
	return strings.TrimSpace(s)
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
	for _, rawKey := range keys {
		k := sanitizeHTTPHeaderPart(rawKey)
		val := sanitizeHTTPHeaderPart(headers[rawKey])
		if k == "" || val == "" || strings.Contains(k, ":") {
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
