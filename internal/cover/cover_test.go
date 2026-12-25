package cover

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func encodeTestJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode test jpeg: %v", err)
	}
	return buf.Bytes()
}

func makeRichImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r := uint8((x * 255) / max(1, w))
			g := uint8((y * 255) / max(1, h))
			b := uint8(((x ^ y) * 3) % 255)
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	return img
}

func makeSolidImage(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestFilterBundledCandidates(t *testing.T) {
	files := []storage.Entry{
		{ID: "1", Name: "tiny_icon.jpg", Size: 4096},
		{ID: "2", Name: "扫码加群二维码.png", Size: 200 * 1024},
		{ID: "3", Name: "qr_code.jpg", Size: 180 * 1024},
		{ID: "4", Name: "最新地址发布页.jpg", Size: 250 * 1024},
		{ID: "5", Name: "snapshot_01.jpg", Size: 300 * 1024},
		{ID: "6", Name: "cover.jpg", Size: 120 * 1024},
		{ID: "7", Name: "sub", IsDir: true, Size: 0},
		{ID: "8", Name: "movie.mp4", Size: 900 * 1024 * 1024},
	}

	got := FilterBundledCandidates(files)
	if len(got) != 2 {
		t.Fatalf("expected 2 valid image candidates, got %+v", got)
	}
	if got[0].Name != "cover.jpg" || got[1].Name != "snapshot_01.jpg" {
		t.Fatalf("unexpected candidate ranking: %+v", got)
	}
}

func TestValidateBundledScoreAndRenderCovers(t *testing.T) {
	// Reject small or banner aspect ratio or solid black images.
	smallBytes := encodeTestJPEG(t, makeRichImage(200, 200))
	if _, err := DecodeAndValidateBundled(smallBytes); err == nil {
		t.Fatal("expected error for 200x200 small image")
	}

	bannerBytes := encodeTestJPEG(t, makeRichImage(1200, 300))
	if _, err := DecodeAndValidateBundled(bannerBytes); err == nil {
		t.Fatal("expected error for 4:1 ad banner aspect ratio")
	}

	blackImg := makeSolidImage(800, 600, color.RGBA{R: 2, G: 2, B: 2, A: 255})
	if _, err := DecodeAndValidateBundled(encodeTestJPEG(t, blackImg)); err == nil {
		t.Fatal("expected error for solid black image")
	}

	rich := makeRichImage(1280, 720)
	if ScoreFrame(rich) <= ScoreFrame(blackImg) {
		t.Fatalf("expected rich frame score (%.1f) > black frame score (%.1f)", ScoreFrame(rich), ScoreFrame(blackImg))
	}

	posterBytes, fanartBytes, err := RenderCovers(rich, true)
	if err != nil {
		t.Fatalf("RenderCovers error = %v", err)
	}
	posterImg, _, err := image.Decode(bytes.NewReader(posterBytes))
	if err != nil {
		t.Fatalf("decode poster error = %v", err)
	}
	fanartImg, _, err := image.Decode(bytes.NewReader(fanartBytes))
	if err != nil {
		t.Fatalf("decode fanart error = %v", err)
	}
	if posterImg.Bounds().Dx() != PosterMaxWidth || posterImg.Bounds().Dy() != PosterMaxHeight {
		t.Fatalf("poster dimensions = %v, want %dx%d", posterImg.Bounds(), PosterMaxWidth, PosterMaxHeight)
	}
	if fanartImg.Bounds().Dx() != FanartMaxWidth || fanartImg.Bounds().Dy() != FanartMaxHeight {
		t.Fatalf("fanart dimensions = %v, want %dx%d", fanartImg.Bounds(), FanartMaxWidth, FanartMaxHeight)
	}
}

func TestStoreCacheTraversalAndLocalStrmDeliver(t *testing.T) {
	dataDir := t.TempDir()
	strmRoot := t.TempDir()
	svc := NewService(dataDir)

	rich := makeRichImage(800, 600)
	posterBytes, fanartBytes, err := RenderCovers(rich, true)
	if err != nil {
		t.Fatalf("RenderCovers error = %v", err)
	}

	cacheName, err := svc.SaveCache(42, posterBytes, fanartBytes)
	if err != nil || cacheName != "h_42_poster.jpg" {
		t.Fatalf("SaveCache = (%q, %v)", cacheName, err)
	}
	readBack, err := svc.ReadCache(cacheName)
	if err != nil || !bytes.Equal(readBack, posterBytes) {
		t.Fatalf("ReadCache mismatch: len=%d err=%v", len(readBack), err)
	}
	if _, err := svc.ReadCache("../secret.txt"); err == nil {
		t.Fatal("expected traversal error on ReadCache")
	}
	if _, err := ResolveLocalStrmDir(strmRoot, "../../etc"); err == nil {
		t.Fatal("expected traversal error on ResolveLocalStrmDir")
	}

	delivered, warnings := svc.Deliver(context.Background(), config.CoverConfig{
		Enabled:        true,
		Mode:           config.CoverModeLocalStrm,
		LocalStrmRoot:  strmRoot,
		GenerateFanart: true,
	}, "测试标题", "", posterBytes, fanartBytes, nil, nil)
	if len(warnings) > 0 || len(delivered) != 2 {
		t.Fatalf("Deliver = (%v, %v)", delivered, warnings)
	}

	strmPoster, err := os.ReadFile(filepath.Join(strmRoot, "测试标题", "poster.jpg"))
	if err != nil || !bytes.Equal(strmPoster, posterBytes) {
		t.Fatalf("local strm poster mismatch: err=%v len=%d", err, len(strmPoster))
	}
	if _, err := os.Stat(filepath.Join(strmRoot, "测试标题", "fanart.jpg")); err != nil {
		t.Fatalf("expected fanart.jpg in local strm dir: %v", err)
	}
}

func TestCapturerWithFFmpegIfInstalled(t *testing.T) {
	cap := NewCapturer()
	if !cap.Available() {
		t.Skip("ffmpeg not installed in test environment")
	}

	// Generate a tiny 4-second synthetic MP4 clip locally to test real ProbeDuration & CaptureBest end-to-end.
	clipPath := filepath.Join(t.TempDir(), "sample.mp4")
	genCmd := exec.Command(cap.ffmpegBin(),
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=4:size=640x360:rate=15",
		"-pix_fmt", "yuv420p",
		clipPath,
	)
	if out, err := genCmd.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg synthetic clip skipped: %v (%s)", err, string(out))
	}

	src := &storage.DownloadSource{LocalPath: clipPath}
	ctx := context.Background()
	dur, err := cap.ProbeDuration(ctx, src)
	if err != nil || dur < 3.0 {
		t.Fatalf("ProbeDuration = (%.2f, %v)", dur, err)
	}

	img, chosenTs, err := cap.CaptureBest(ctx, src, []int{25, 50, 75})
	if err != nil {
		t.Fatalf("CaptureBest failed: %v", err)
	}
	if img.Bounds().Dx() != 640 || img.Bounds().Dy() != 360 {
		t.Fatalf("captured dimensions = %v, want 640x360", img.Bounds())
	}
	if chosenTs <= 0 || ScoreFrame(img) <= 0 {
		t.Fatalf("unexpected chosenTs=%.2f or score=%.1f", chosenTs, ScoreFrame(img))
	}
}

func makeStripedImage(w, h int, vertical bool) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var v uint8
			if vertical {
				if (x/40)%2 == 0 {
					v = 230
				} else {
					v = 30
				}
			} else {
				if ((x + y) / 40 % 2) == 0 {
					v = 220
				} else {
					v = 25
				}
			}
			img.SetRGBA(x, y, color.RGBA{R: v, G: uint8((v + uint8(x%50)) % 255), B: 255 - v, A: 255})
		}
	}
	return img
}

func TestComputeDHashAndHammingDistance(t *testing.T) {
	if got := ComputeDHash(nil); got != 0 {
		t.Fatalf("ComputeDHash(nil) = %d, want 0", got)
	}
	if d := HammingDistance(0b10110, 0b00101); d != 3 {
		t.Fatalf("HammingDistance = %d, want 3", d)
	}

	imgA := makeRichImage(640, 360)
	hA := ComputeDHash(imgA)
	if hA == 0 {
		t.Fatal("expected non-zero dHash for rich gradient image")
	}
	if d := HammingDistance(hA, ComputeDHash(imgA)); d != 0 {
		t.Fatalf("identical image dHash distance = %d, want 0", d)
	}

	// Re-encoding as JPEG should preserve perceptual dHash within <= 3 bits.
	jpgBytes := encodeTestJPEG(t, imgA)
	redecoded, _, err := image.Decode(bytes.NewReader(jpgBytes))
	if err != nil {
		t.Fatalf("decode jpeg: %v", err)
	}
	if d := HammingDistance(hA, ComputeDHash(redecoded)); d > 3 {
		t.Fatalf("re-encoded JPEG dHash distance = %d, want <= 3", d)
	}

	// Visually different pattern should have large Hamming distance.
	imgB := makeStripedImage(640, 360, true)
	if d := HammingDistance(hA, ComputeDHash(imgB)); d <= 3 {
		t.Fatalf("different image dHash distance = %d, want > 3", d)
	}
}

func TestEvaluateAntiFakeFrames(t *testing.T) {
	if reason := evaluateAntiFakeFrames(nil); reason != "视频无法解码或文件损坏" {
		t.Fatalf("empty frames reason = %q", reason)
	}

	black := makeSolidImage(640, 360, color.RGBA{R: 5, G: 5, B: 5, A: 255})
	white := makeSolidImage(640, 360, color.RGBA{R: 250, G: 250, B: 250, A: 255})
	flatFrames := []capturedFrame{
		{img: black, score: ScoreFrame(black), dhash: ComputeDHash(black)},
		{img: white, score: ScoreFrame(white), dhash: ComputeDHash(white)},
	}
	if reason := evaluateAntiFakeFrames(flatFrames); reason != "画面全程纯黑/纯白或无有效内容" {
		t.Fatalf("flat frames reason = %q", reason)
	}

	rich := makeRichImage(640, 360)
	hRich := ComputeDHash(rich)
	staticFrames := []capturedFrame{
		{img: rich, score: ScoreFrame(rich), dhash: hRich},
		{img: rich, score: ScoreFrame(rich), dhash: hRich ^ 1},
		{img: rich, score: ScoreFrame(rich), dhash: hRich ^ 3},
	}
	if reason := evaluateAntiFakeFrames(staticFrames); reason != "抽帧画面全程静止，疑似静态广告/假片" {
		t.Fatalf("static frames reason = %q", reason)
	}

	img2 := makeStripedImage(640, 360, true)
	img3 := makeStripedImage(640, 360, false)
	dynamicFrames := []capturedFrame{
		{img: rich, score: ScoreFrame(rich), dhash: hRich},
		{img: img2, score: ScoreFrame(img2), dhash: ComputeDHash(img2)},
		{img: img3, score: ScoreFrame(img3), dhash: ComputeDHash(img3)},
	}
	if reason := evaluateAntiFakeFrames(dynamicFrames); reason != "" {
		t.Fatalf("dynamic frames unexpectedly flagged: %q", reason)
	}
}

func TestRenderCNNFO(t *testing.T) {
	nfoBytes, err := RenderCNNFO(CNMovieNFO{
		Title:         "玩偶姐姐 & 森林第一集",
		OriginalTitle: "[98堂] 玩偶姐姐 <原版>.mp4",
		Premiered:     "2024-05-01",
		DateAdded:     "2024-05-02 10:30:00",
		Tag:           "国产精选",
		HasPoster:     true,
		HasFanart:     true,
	})
	if err != nil {
		t.Fatalf("RenderCNNFO error = %v", err)
	}
	xmlStr := string(nfoBytes)
	if !strings.HasPrefix(xmlStr, `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`) {
		t.Fatalf("missing UTF-8 XML header: %s", xmlStr)
	}

	var parsed struct {
		XMLName       xml.Name `xml:"movie"`
		Title         string   `xml:"title"`
		OriginalTitle string   `xml:"originaltitle"`
		Premiered     string   `xml:"premiered"`
		Year          string   `xml:"year"`
		DateAdded     string   `xml:"dateadded"`
		Tag           string   `xml:"tag"`
		Thumb         string   `xml:"thumb"`
		FanartThumb   string   `xml:"fanart>thumb"`
	}
	if err := xml.Unmarshal(nfoBytes, &parsed); err != nil {
		t.Fatalf("generated NFO is not valid XML: %v\n%s", err, xmlStr)
	}
	if parsed.Title != "玩偶姐姐 & 森林第一集" || parsed.OriginalTitle != "[98堂] 玩偶姐姐 <原版>.mp4" {
		t.Errorf("titles mismatch: %+v", parsed)
	}
	if parsed.Premiered != "2024-05-01" || parsed.Year != "2024" {
		t.Errorf("date/year mismatch: %+v", parsed)
	}
	if parsed.DateAdded != "2024-05-02 10:30:00" || parsed.Tag != "国产精选" {
		t.Errorf("dateadded/tag mismatch: %+v", parsed)
	}
	if parsed.Thumb != "poster.jpg" || parsed.FanartThumb != "fanart.jpg" {
		t.Errorf("artwork tags mismatch: %+v", parsed)
	}

	// Optional fields omitted when unset.
	minimal, err := RenderCNNFO(CNMovieNFO{Title: "纯标题"})
	if err != nil {
		t.Fatalf("minimal RenderCNNFO error = %v", err)
	}
	minStr := string(minimal)
	for _, forbidden := range []string{"<year>", "<premiered>", "<thumb>", "<fanart>", "<tag>"} {
		if strings.Contains(minStr, forbidden) {
			t.Errorf("unexpected tag %s in minimal NFO:\n%s", forbidden, minStr)
		}
	}

	if _, err := RenderCNNFO(CNMovieNFO{}); err == nil {
		t.Fatal("expected error when both Title and OriginalTitle are empty")
	}
}

type mockUploadClient struct {
	storage.Client
	uploaded  map[string][]byte
	callOrder []string
	failMap   map[string]error
}

func (m *mockUploadClient) UploadFile(_ context.Context, parentDirID, fileName string, data []byte, _ *storage.Pacer) (string, error) {
	m.callOrder = append(m.callOrder, fileName)
	if m.failMap != nil {
		if err, ok := m.failMap[fileName]; ok && err != nil {
			return "", err
		}
	}
	if m.uploaded == nil {
		m.uploaded = make(map[string][]byte)
	}
	m.uploaded[parentDirID+"/"+fileName] = append([]byte(nil), data...)
	return "uploaded-" + fileName, nil
}

func TestDeliverNFOAndRenameLocalStrmDir(t *testing.T) {
	dataDir := t.TempDir()
	strmRoot := t.TempDir()
	svc := NewService(dataDir)

	nfoBytes, err := RenderCNNFO(CNMovieNFO{
		Title:     "糖心Vlog 小猫咪",
		Premiered: "2024-06-01",
		HasPoster: true,
	})
	if err != nil {
		t.Fatalf("RenderCNNFO: %v", err)
	}

	mockClient := &mockUploadClient{}
	delivered, warnings := svc.DeliverNFO(context.Background(), config.CoverConfig{
		Enabled:       true,
		Mode:          config.CoverModeBoth,
		LocalStrmRoot: strmRoot,
	}, "旧目录名", "dir-99", nfoBytes, mockClient, nil)
	if len(warnings) > 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if len(delivered) != 2 || delivered[0] != "movie.nfo" || delivered[1] != "cloud:movie.nfo" {
		t.Fatalf("unexpected delivered = %v", delivered)
	}

	localNFO, err := os.ReadFile(filepath.Join(strmRoot, "旧目录名", "movie.nfo"))
	if err != nil || !bytes.Equal(localNFO, nfoBytes) {
		t.Fatalf("local movie.nfo mismatch: err=%v", err)
	}
	if !bytes.Equal(mockClient.uploaded["dir-99/movie.nfo"], nfoBytes) {
		t.Fatalf("cloud movie.nfo upload mismatch: %v", mockClient.uploaded)
	}

	// Also place poster.jpg in old dir, then rename during rewash.
	posterPath := filepath.Join(strmRoot, "旧目录名", "poster.jpg")
	if err := os.WriteFile(posterPath, []byte("fake-jpg"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.RenameLocalStrmDir(strmRoot, "旧目录名", "新目录名"); err != nil {
		t.Fatalf("RenameLocalStrmDir failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(strmRoot, "旧目录名")); !os.IsNotExist(err) {
		t.Fatalf("expected old dir to be gone, stat err=%v", err)
	}
	movedNFO, err := os.ReadFile(filepath.Join(strmRoot, "新目录名", "movie.nfo"))
	if err != nil || !bytes.Equal(movedNFO, nfoBytes) {
		t.Fatalf("renamed movie.nfo mismatch: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(strmRoot, "新目录名", "poster.jpg")); err != nil {
		t.Fatalf("expected poster.jpg in renamed dir: %v", err)
	}

	// Merging into an already existing target dir moves files cleanly and removes oldDir.
	if err := os.MkdirAll(filepath.Join(strmRoot, "待合并源"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(strmRoot, "待合并源", "movie.nfo"), nfoBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.RenameLocalStrmDir(strmRoot, "待合并源", "新目录名"); err != nil {
		t.Fatalf("RenameLocalStrmDir merge failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(strmRoot, "待合并源")); !os.IsNotExist(err) {
		t.Fatalf("expected merged old dir to be removed, stat err=%v", err)
	}

	// Non-existent source dir and empty root should be safe no-ops.
	if err := svc.RenameLocalStrmDir(strmRoot, "不存在目录", "目标目录"); err != nil {
		t.Fatalf("expected nil on missing old dir, got %v", err)
	}
	if err := svc.RenameLocalStrmDir("", "a", "b"); err != nil {
		t.Fatalf("expected nil on empty root, got %v", err)
	}
	// Traversal must be rejected.
	if err := svc.RenameLocalStrmDir(strmRoot, "../escape", "新目录名"); err == nil {
		t.Fatal("expected traversal error in RenameLocalStrmDir")
	}
}

func TestProbeMediaInfoAndAntiFakeWithFFmpegIfInstalled(t *testing.T) {
	cap := NewCapturer()
	if !cap.Available() || !cap.ffprobeAvailable() {
		t.Skip("ffmpeg/ffprobe not installed in test environment")
	}
	ctx := context.Background()
	tmp := t.TempDir()

	// 1. Dynamic moving video: probe metadata + anti-fake passes cleanly.
	dynamicPath := filepath.Join(tmp, "dynamic.mp4")
	dynCmd := exec.Command(cap.ffmpegBin(),
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "mandelbrot=size=640x360:rate=15",
		"-t", "4",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		dynamicPath,
	)
	if out, err := dynCmd.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg dynamic clip skipped: %v (%s)", err, string(out))
	}

	probe, err := cap.ProbeMediaInfo(ctx, &storage.DownloadSource{LocalPath: dynamicPath})
	if err != nil {
		t.Fatalf("ProbeMediaInfo failed: %v", err)
	}
	if probe.Width != 640 || probe.Height != 360 || probe.Codec != "h264" || probe.Duration < 3.0 || probe.Bitrate <= 0 {
		t.Fatalf("unexpected ProbeMediaInfo: %+v", probe)
	}

	svc := NewService(tmp)
	svcProbe, err := svc.ProbeMediaInfo(ctx, &storage.DownloadSource{LocalPath: dynamicPath})
	if err != nil || svcProbe.Width != 640 || svcProbe.Height != 360 {
		t.Fatalf("Service.ProbeMediaInfo = (%+v, %v)", svcProbe, err)
	}
	svcRes, err := svc.CaptureBestDetailed(ctx, &storage.DownloadSource{LocalPath: dynamicPath}, []int{25, 50, 75}, true)
	if err != nil || svcRes == nil || svcRes.Image == nil || svcRes.SuspectReason != "" {
		t.Fatalf("Service.CaptureBestDetailed = (%+v, %v)", svcRes, err)
	}

	dynRes, err := cap.CaptureBestDetailed(ctx, &storage.DownloadSource{LocalPath: dynamicPath}, []int{15, 50, 85}, true)
	if err != nil {
		t.Fatalf("CaptureBestDetailed(dynamic) failed: %v", err)
	}
	if dynRes.FrameCount != 3 || dynRes.Image == nil || dynRes.Probe == nil || dynRes.Probe.Width != 640 {
		t.Fatalf("unexpected dynamic CaptureResult: %+v", dynRes)
	}
	if dynRes.SuspectReason != "" {
		t.Fatalf("expected dynamic video to pass anti-fake, got SuspectReason=%q", dynRes.SuspectReason)
	}

	// 2. Static looped single image video: anti-fake flags static ad/fake!
	stillImgPath := filepath.Join(tmp, "still.png")
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, makeRichImage(640, 360)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stillImgPath, pngBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	staticPath := filepath.Join(tmp, "static_ad.mp4")
	staticCmd := exec.Command(cap.ffmpegBin(),
		"-y", "-hide_banner", "-loglevel", "error",
		"-loop", "1", "-i", stillImgPath,
		"-t", "4", "-r", "10",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		staticPath,
	)
	if out, err := staticCmd.CombinedOutput(); err != nil {
		t.Fatalf("generate static clip failed: %v (%s)", err, string(out))
	}
	staticRes, err := cap.CaptureBestDetailed(ctx, &storage.DownloadSource{LocalPath: staticPath}, []int{20, 50, 80}, true)
	if err != nil {
		t.Fatalf("CaptureBestDetailed(static) failed: %v", err)
	}
	if staticRes.FrameCount != 3 || staticRes.SuspectReason != "抽帧画面全程静止，疑似静态广告/假片" {
		t.Fatalf("expected static ad suspect reason, got %+v", staticRes)
	}

	// 3. Solid black video: anti-fake flags pure black/flat video!
	blackPath := filepath.Join(tmp, "black.mp4")
	blackCmd := exec.Command(cap.ffmpegBin(),
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=black:s=640x360:d=4:r=10",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		blackPath,
	)
	if out, err := blackCmd.CombinedOutput(); err != nil {
		t.Fatalf("generate black clip failed: %v (%s)", err, string(out))
	}
	blackRes, err := cap.CaptureBestDetailed(ctx, &storage.DownloadSource{LocalPath: blackPath}, []int{20, 50, 80}, true)
	if err != nil {
		t.Fatalf("CaptureBestDetailed(black) failed: %v", err)
	}
	if blackRes.SuspectReason != "画面全程纯黑/纯白或无有效内容" {
		t.Fatalf("expected pure black suspect reason, got %+v", blackRes)
	}

	// 4. Corrupted non-video file: returns error AND decode-failure SuspectReason!
	corruptPath := filepath.Join(tmp, "corrupt.mp4")
	if err := os.WriteFile(corruptPath, []byte("not-a-valid-mp4-stream"), 0o644); err != nil {
		t.Fatal(err)
	}
	corruptRes, err := cap.CaptureBestDetailed(ctx, &storage.DownloadSource{LocalPath: corruptPath}, []int{20, 50, 80}, true)
	if err == nil {
		t.Fatal("expected error for corrupted file")
	}
	if corruptRes == nil || corruptRes.SuspectReason != "视频无法解码或文件损坏" {
		t.Fatalf("expected decode-failure suspect reason, got %+v (err=%v)", corruptRes, err)
	}
}

func makeMinimalPNGHeader(width, height uint32) []byte {
	var buf bytes.Buffer
	buf.Write([]byte("\x89PNG\r\n\x1a\n"))
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], width)
	binary.BigEndian.PutUint32(ihdr[4:8], height)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 2 // RGB truecolor
	var lenBytes [4]byte
	binary.BigEndian.PutUint32(lenBytes[:], uint32(len(ihdr)))
	buf.Write(lenBytes[:])
	crc := crc32.NewIEEE()
	_, _ = crc.Write([]byte("IHDR"))
	_, _ = crc.Write(ihdr[:])
	buf.WriteString("IHDR")
	buf.Write(ihdr[:])
	var crcBytes [4]byte
	binary.BigEndian.PutUint32(crcBytes[:], crc.Sum32())
	buf.Write(crcBytes[:])
	return buf.Bytes()
}

func TestImageDecompressionBombProtection(t *testing.T) {
	// 1. Dimension > 12000 rejected before pixel allocation.
	wideBomb := makeMinimalPNGHeader(20000, 1000)
	if _, err := DecodeAndValidateBundled(wideBomb); err == nil || !strings.Contains(err.Error(), "分辨率过大") {
		t.Fatalf("expected DecodeAndValidateBundled to reject 20000x1000 bomb, got %v", err)
	}
	if _, err := DecodeUploadedImage(wideBomb); err == nil || !strings.Contains(err.Error(), "分辨率过大") {
		t.Fatalf("expected DecodeUploadedImage to reject 20000x1000 bomb, got %v", err)
	}

	// 2. Total pixels > 64_000_000 (e.g. 9000x9000 = 81_000_000) rejected even though width & height <= 12000.
	pixelBomb := makeMinimalPNGHeader(9000, 9000)
	if _, err := DecodeAndValidateBundled(pixelBomb); err == nil || !strings.Contains(err.Error(), "分辨率过大") {
		t.Fatalf("expected DecodeAndValidateBundled to reject 9000x9000 (81MP) bomb, got %v", err)
	}
	if _, err := DecodeUploadedImage(pixelBomb); err == nil || !strings.Contains(err.Error(), "分辨率过大") {
		t.Fatalf("expected DecodeUploadedImage to reject 9000x9000 (81MP) bomb, got %v", err)
	}
}

func TestSampleTimestampDeduplicationCRLFAndShortOrTruncatedVideo(t *testing.T) {
	// 1. Short video (1.5s and 2.0s) timestamp clamping must deduplicate timestamps closer than 0.8s.
	ts15 := buildSampleTimestamps(1.5, []int{15, 30, 50})
	if len(ts15) != 1 {
		t.Fatalf("expected 1.5s clip timestamps to deduplicate to 1 sample, got %v", ts15)
	}
	ts20 := buildSampleTimestamps(2.0, []int{10, 20, 25})
	if len(ts20) != 1 || ts20[0] != 0.5 {
		t.Fatalf("expected clamped 2.0s [10,20,25] timestamps to deduplicate to [0.5], got %v", ts20)
	}

	// 2. HTTP header args must strip \r and \n to block CRLF injection.
	hdrArgs := buildHTTPHeaderArgs(map[string]string{
		"User-Agent":    "Mozilla/5.0\r\nX-Injected: bad",
		"Authorization": "Bearer tok\r\nEvil: yes",
	})
	for _, a := range hdrArgs {
		if strings.Contains(a, "X-Injected:\r\n") || strings.Contains(a, "\r\nEvil:") {
			t.Fatalf("CRLF injection was not stripped from header arg: %q", a)
		}
	}
	joined := strings.Join(hdrArgs, "|")
	if strings.Contains(joined, "Mozilla/5.0\r") || strings.Contains(joined, "Mozilla/5.0\n") {
		t.Fatalf("expected User-Agent CRLF stripped, got %q", joined)
	}

	cap := NewCapturer()
	if !cap.Available() || !cap.ffprobeAvailable() {
		return
	}
	ctx := context.Background()
	tmp := t.TempDir()

	// 3. Real 1.5s short video must NOT be falsely flagged as static fake video, AND leading '-' local filename works with "--".
	shortDir := filepath.Join(tmp, "dashdir")
	if err := os.MkdirAll(shortDir, 0o755); err != nil {
		t.Fatal(err)
	}
	shortClip := filepath.Join(shortDir, "-short_clip.mp4")
	genShort := exec.Command(cap.ffmpegBin(),
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=1.5:size=640x360:rate=10",
		"-pix_fmt", "yuv420p",
		shortClip,
	)
	if out, err := genShort.CombinedOutput(); err == nil {
		// Test relative "-short_clip.mp4" inside working dir to verify "--" prevents ffprobe option parsing!
		origWD, wdErr := os.Getwd()
		if wdErr == nil {
			_ = os.Chdir(shortDir)
			_, probeDashErr := cap.ProbeDuration(ctx, &storage.DownloadSource{LocalPath: "-short_clip.mp4"})
			_, infoDashErr := cap.ProbeMediaInfo(ctx, &storage.DownloadSource{LocalPath: "-short_clip.mp4"})
			_ = os.Chdir(origWD)
			if probeDashErr != nil || infoDashErr != nil {
				t.Fatalf("expected ffprobe '--' to handle leading-dash filename, got durErr=%v infoErr=%v", probeDashErr, infoDashErr)
			}
		}

		shortRes, err := cap.CaptureBestDetailed(ctx, &storage.DownloadSource{LocalPath: shortClip}, []int{15, 30, 50}, true)
		if err != nil {
			t.Fatalf("CaptureBestDetailed(1.5s short) failed: %v", err)
		}
		if shortRes.SuspectReason != "" {
			t.Fatalf("1.5s short video falsely flagged as suspect: %q (frames=%d)", shortRes.SuspectReason, shortRes.FrameCount)
		}
	} else {
		t.Logf("skip synthetic short clip: %v (%s)", err, string(out))
	}

	// 4. Duration >= 10s where frame 1 succeeds (at 1.5s) but actual video stream ends at 3s (so 30%=4.5s and 60%=9.0s fail to output a frame):
	// simulate stream header claiming Duration=15s via DownloadSource.Duration with non-existent ffprobe so dur=15s,
	// while real stream only has 2.5s of frames!
	truncClip := filepath.Join(tmp, "truncated_tail.mp4")
	genTrunc := exec.Command(cap.ffmpegBin(),
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "mandelbrot=size=640x360:rate=10",
		"-t", "2.2",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		truncClip,
	)
	if out, err := genTrunc.CombinedOutput(); err == nil {
		truncCap := &Capturer{
			FFmpegPath:  cap.FFmpegPath,
			FFprobePath: "nonexistent-ffprobe-binary-for-test",
		}
		// Duration metadata claims 15.0s -> samples at 10% (1.5s -> succeeds), 50% (7.5s -> fails), 80% (12.0s -> fails).
		truncRes, err := truncCap.CaptureBestDetailed(ctx, &storage.DownloadSource{
			LocalPath: truncClip,
			Duration:  15.0,
		}, []int{10, 50, 80}, true)
		if err != nil {
			t.Fatalf("expected partial capture to return first valid frame, got err=%v", err)
		}
		if truncRes.FrameCount != 1 || !strings.Contains(truncRes.SuspectReason, "疑似流截断或文件损坏") {
			t.Fatalf("expected truncated stream suspect reason with 1 frame, got %+v", truncRes)
		}
	} else {
		t.Logf("skip synthetic truncated clip: %v (%s)", err, string(out))
	}
}

func TestDeliverFatalStopAbortsRemainingAndRecursiveStrmDirMerge(t *testing.T) {
	svc := NewService(t.TempDir())
	strmRoot := t.TempDir()

	// 1. StopRunError on poster.jpg MUST abort remaining fanart.jpg upload and surface fatal error.
	stopClient := &mockUploadClient{
		failMap: map[string]error{
			"poster.jpg": &storage.StopRunError{Message: "操作次数已达上限"},
		},
	}
	delivered, warnings, fatalErr := svc.DeliverWithError(
		context.Background(),
		config.CoverConfig{Mode: config.CoverModeCloud},
		"MovieA",
		"dir-1",
		[]byte("poster-data"),
		[]byte("fanart-data"),
		stopClient,
		nil,
	)
	var stopErr *storage.StopRunError
	if !errors.As(fatalErr, &stopErr) {
		t.Fatalf("expected *storage.StopRunError from DeliverWithError, got %v", fatalErr)
	}
	if len(delivered) != 0 || len(stopClient.callOrder) != 1 || stopClient.callOrder[0] != "poster.jpg" {
		t.Fatalf("expected fanart.jpg upload to be aborted after poster.jpg StopRunError, calls=%v delivered=%v", stopClient.callOrder, delivered)
	}
	if len(warnings) == 0 || !strings.Contains(warnings[0], "[中断]") {
		t.Fatalf("expected fatal stop marker in warnings, got %v", warnings)
	}

	// Canceled context before DeliverNFO aborts immediately without calling UploadFile.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	nfoClient := &mockUploadClient{}
	_, nfoWarns, nfoFatal := svc.DeliverNFOWithError(
		cctx,
		config.CoverConfig{Mode: config.CoverModeCloud},
		"MovieA",
		"dir-1",
		[]byte("<movie/>"),
		nfoClient,
		nil,
	)
	if !errors.Is(nfoFatal, context.Canceled) || len(nfoClient.callOrder) != 0 || len(nfoWarns) == 0 {
		t.Fatalf("expected canceled DeliverNFOWithError to abort before UploadFile, err=%v calls=%v warns=%v", nfoFatal, nfoClient.callOrder, nfoWarns)
	}

	// 2. RenameLocalStrmDir must recursively merge nested subdirectories when both old and new dirs contain them.
	oldSub := filepath.Join(strmRoot, "OldMovie", "extrafanart", "nested")
	newSub := filepath.Join(strmRoot, "NewMovie", "extrafanart", "nested")
	if err := os.MkdirAll(oldSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(newSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldSub, "shot1.jpg"), []byte("new-shot1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldSub, "shot2.jpg"), []byte("only-in-old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newSub, "shot1.jpg"), []byte("stale-shot1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newSub, "keep.jpg"), []byte("keep-in-new"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := svc.RenameLocalStrmDir(strmRoot, "OldMovie", "NewMovie"); err != nil {
		t.Fatalf("RenameLocalStrmDir recursive merge failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(strmRoot, "OldMovie")); !os.IsNotExist(err) {
		t.Fatalf("expected OldMovie removed after recursive merge, stat err=%v", err)
	}
	if got, err := os.ReadFile(filepath.Join(newSub, "shot1.jpg")); err != nil || string(got) != "new-shot1" {
		t.Fatalf("shot1.jpg = (%q, %v), want new-shot1", string(got), err)
	}
	if got, err := os.ReadFile(filepath.Join(newSub, "shot2.jpg")); err != nil || string(got) != "only-in-old" {
		t.Fatalf("shot2.jpg = (%q, %v), want only-in-old", string(got), err)
	}
	if got, err := os.ReadFile(filepath.Join(newSub, "keep.jpg")); err != nil || string(got) != "keep-in-new" {
		t.Fatalf("keep.jpg = (%q, %v), want keep-in-new", string(got), err)
	}
}

func TestCaptureAtOverflowNoPipeDeadlock(t *testing.T) {
	if os.Getenv("KURAKEEP_FAKE_FFMPEG_OVERFLOW") == "1" {
		// Emit 20 MB (> MaxCoverBytes 15 MB) to stdout; without kill/drain before Wait(), parent & child would deadlock!
		chunk := bytes.Repeat([]byte("A"), 64*1024)
		for written := 0; written < 20*1024*1024; written += len(chunk) {
			if _, err := os.Stdout.Write(chunk); err != nil {
				os.Exit(0)
			}
		}
		os.Exit(0)
	}

	selfExe, err := os.Executable()
	if err != nil {
		t.Skipf("os.Executable unavailable: %v", err)
	}
	// Wrap self test binary via tiny cmd/sh shim or env var so exec.CommandContext invokes TestCaptureAtOverflowNoPipeDeadlock.
	t.Setenv("KURAKEEP_FAKE_FFMPEG_OVERFLOW", "1")
	shimDir := t.TempDir()
	var shimPath string
	if filepath.Ext(selfExe) == ".exe" {
		shimPath = filepath.Join(shimDir, "fake-ffmpeg.bat")
		script := "@echo off\r\n\"" + selfExe + "\" -test.run=^TestCaptureAtOverflowNoPipeDeadlock$\r\n"
		if err := os.WriteFile(shimPath, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	} else {
		shimPath = filepath.Join(shimDir, "fake-ffmpeg")
		script := "#!/bin/sh\nexec \"" + selfExe + "\" -test.run='^TestCaptureAtOverflowNoPipeDeadlock$'\n"
		if err := os.WriteFile(shimPath, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	cap := &Capturer{
		FFmpegPath:     shimPath,
		CaptureTimeout: 10 * time.Second,
	}
	t0 := time.Now()
	_, capErr := cap.CaptureAt(context.Background(), &storage.DownloadSource{LocalPath: "dummy.mp4"}, 1.0)
	elapsed := time.Since(t0)
	if capErr == nil || !strings.Contains(capErr.Error(), "上限") {
		t.Fatalf("expected overflow limit error from CaptureAt, got %v", capErr)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("CaptureAt overflow took %v (pipe deadlock not prevented)", elapsed)
	}
}

func TestCapturerTargetSchemeWhitelistAndLeadingDashProtection(t *testing.T) {
	for _, badURL := range []string{
		"file:///etc/passwd",
		"concat:/etc/passwd|/etc/hosts",
		"subfile,,start,0,end,100,,:/etc/passwd",
		"ftp://example.com/a.mp4",
		"javascript:alert(1)",
	} {
		if _, _, err := safeMediaInputTarget(&storage.DownloadSource{URL: badURL}); err == nil {
			t.Fatalf("expected unsafe URL scheme %q to be rejected", badURL)
		}
		cap := &Capturer{FFmpegPath: "nonexistent-ffmpeg-bin", FFprobePath: "nonexistent-ffprobe-bin"}
		if _, err := cap.CaptureAt(context.Background(), &storage.DownloadSource{URL: badURL}, 1.0); err == nil || !strings.Contains(err.Error(), "协议") {
			t.Fatalf("CaptureAt(%q) err = %v, want unsafe scheme rejection", badURL, err)
		}
		if _, err := cap.ProbeDuration(context.Background(), &storage.DownloadSource{URL: badURL}); err == nil || !strings.Contains(err.Error(), "协议") {
			t.Fatalf("ProbeDuration(%q) err = %v, want unsafe scheme rejection", badURL, err)
		}
		if _, err := cap.ProbeMediaInfo(context.Background(), &storage.DownloadSource{URL: badURL}); err == nil || !strings.Contains(err.Error(), "协议") {
			t.Fatalf("ProbeMediaInfo(%q) err = %v, want unsafe scheme rejection", badURL, err)
		}
	}

	for _, goodURL := range []string{"http://cdn.example/video.mp4", "HTTPS://cdn.example/video.mp4"} {
		target, isLocal, err := safeMediaInputTarget(&storage.DownloadSource{URL: goodURL})
		if err != nil || isLocal || target != goodURL {
			t.Fatalf("safeMediaInputTarget(%q) = (%q, %v, %v)", goodURL, target, isLocal, err)
		}
	}

	target, isLocal, err := safeMediaInputTarget(&storage.DownloadSource{LocalPath: "-evil.mp4"})
	wantPrefix := "." + string(filepath.Separator) + "-evil.mp4"
	if err != nil || !isLocal || target != wantPrefix {
		t.Fatalf("safeMediaInputTarget(-evil.mp4) = (%q, %v, %v), want %q", target, isLocal, err, wantPrefix)
	}
	args := buildCaptureAtArgs(target, isLocal, nil, 1.5)
	foundInput := false
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-i" && args[i+1] == wantPrefix {
			foundInput = true
			break
		}
	}
	if !foundInput {
		t.Fatalf("expected -i %q in capture args: %v", wantPrefix, args)
	}
}

type mockReplaceClient struct {
	storage.Client
	replaceCalls []struct {
		dirID    string
		fileName string
		policy   storage.OverwritePolicy
		data     []byte
	}
	uploadCalls int
	existing    map[string]bool
}

func (m *mockReplaceClient) UploadFile(_ context.Context, parentDirID, fileName string, data []byte, _ *storage.Pacer) (string, error) {
	m.uploadCalls++
	return "", errors.New("UploadFile must not be called when FileReplaceClient is implemented")
}

func (m *mockReplaceClient) ReplaceFile(_ context.Context, parentDirID, fileName string, data []byte, policy storage.OverwritePolicy, _ *storage.Pacer) (storage.ReplaceResult, error) {
	m.replaceCalls = append(m.replaceCalls, struct {
		dirID    string
		fileName string
		policy   storage.OverwritePolicy
		data     []byte
	}{
		dirID:    parentDirID,
		fileName: fileName,
		policy:   policy,
		data:     append([]byte(nil), data...),
	})
	action := storage.ReplaceActionCreated
	if m.existing[fileName] {
		action = storage.ReplaceActionReplaced
	}
	if m.existing == nil {
		m.existing = map[string]bool{}
	}
	m.existing[fileName] = true
	return storage.ReplaceResult{ID: "id-" + fileName, Action: action}, nil
}

func TestDeliverAndDeliverNFOPreferFileReplaceClientOverwrite(t *testing.T) {
	svc := NewService(t.TempDir())
	rc := &mockReplaceClient{
		existing: map[string]bool{
			"poster.jpg": true,
			"movie.nfo":  true,
		},
	}

	ctx := TrackArtifacts(context.Background())
	delivered, warnings, fatalErr := svc.DeliverWithError(
		ctx,
		config.CoverConfig{Mode: config.CoverModeCloud},
		"MovieA",
		"dir-77",
		[]byte("new-poster"),
		[]byte("new-fanart"),
		rc,
		nil,
	)
	if fatalErr != nil || len(warnings) != 0 || len(delivered) != 2 {
		t.Fatalf("DeliverWithError = (%v, %v, %v)", delivered, warnings, fatalErr)
	}
	nfoDelivered, nfoWarnings, nfoFatal := svc.DeliverNFOWithError(
		ctx,
		config.CoverConfig{Mode: config.CoverModeCloud},
		"MovieA",
		"dir-77",
		[]byte("<movie><title>Updated</title></movie>"),
		rc,
		nil,
	)
	if nfoFatal != nil || len(nfoWarnings) != 0 || len(nfoDelivered) != 1 {
		t.Fatalf("DeliverNFOWithError = (%v, %v, %v)", nfoDelivered, nfoWarnings, nfoFatal)
	}
	if rc.uploadCalls != 0 {
		t.Fatalf("UploadFile was called %d times instead of ReplaceFile", rc.uploadCalls)
	}
	if len(rc.replaceCalls) != 3 {
		t.Fatalf("expected 3 ReplaceFile calls (poster, fanart, nfo), got %d", len(rc.replaceCalls))
	}
	wantNames := []string{"poster.jpg", "fanart.jpg", "movie.nfo"}
	for i, want := range wantNames {
		call := rc.replaceCalls[i]
		if call.dirID != "dir-77" || call.fileName != want || call.policy != storage.OverwriteOverwrite {
			t.Fatalf("replaceCalls[%d] = %+v, want dir-77/%s policy=%s", i, call, want, storage.OverwriteOverwrite)
		}
	}
	// Only newly created fanart.jpg should be recorded in TrackArtifacts; replaced poster.jpg & movie.nfo must not be deleted on rollback.
	arts := CreatedArtifacts(ctx)
	if len(arts) != 1 || arts[0].ID != "id-fanart.jpg" {
		t.Fatalf("CreatedArtifacts = %+v, want only newly created fanart.jpg", arts)
	}
}

func TestBuildCaptureAtArgsFastFlags(t *testing.T) {
	if defaultCaptureTimeout != 45*time.Second {
		t.Fatalf("defaultCaptureTimeout = %v, want 45s", defaultCaptureTimeout)
	}

	indexOf := func(args []string, flag string) int {
		for i, a := range args {
			if a == flag {
				return i
			}
		}
		return -1
	}

	// Local file: -threads 2 and fast probe limits before -i, disable audio/sub/data after -i, no -rw_timeout.
	localArgs := buildCaptureAtArgs("clip.mp4", true, nil, 12.5)
	iIdx := indexOf(localArgs, "-i")
	if iIdx < 0 || iIdx+1 >= len(localArgs) || localArgs[iIdx+1] != "clip.mp4" {
		t.Fatalf("missing -i clip.mp4 in localArgs: %v", localArgs)
	}
	if th := indexOf(localArgs, "-threads"); th < 0 || th > iIdx || localArgs[th+1] != "2" {
		t.Fatalf("expected -threads 2 before -i in localArgs: %v", localArgs)
	}
	if ad := indexOf(localArgs, "-analyzeduration"); ad < 0 || ad > iIdx || localArgs[ad+1] != "2000000" {
		t.Fatalf("expected -analyzeduration 2000000 before -i: %v", localArgs)
	}
	if ps := indexOf(localArgs, "-probesize"); ps < 0 || ps > iIdx || localArgs[ps+1] != "2000000" {
		t.Fatalf("expected -probesize 2000000 before -i: %v", localArgs)
	}
	if indexOf(localArgs, "-rw_timeout") >= 0 {
		t.Fatalf("unexpected -rw_timeout for local input: %v", localArgs)
	}
	for _, disableFlag := range []string{"-an", "-sn", "-dn"} {
		if idx := indexOf(localArgs, disableFlag); idx <= iIdx {
			t.Fatalf("expected %s after -i in localArgs: %v", disableFlag, localArgs)
		}
	}

	// Remote HTTP(S) URL: must include -rw_timeout 30000000 and -threads 2 before -i in addition to fast probe & stream disable flags.
	remoteArgs := buildCaptureAtArgs("https://cdn.example/video.mp4", false, map[string]string{"User-Agent": "KuraKeep/1.0"}, 30.0)
	riIdx := indexOf(remoteArgs, "-i")
	if riIdx < 0 || riIdx+1 >= len(remoteArgs) || remoteArgs[riIdx+1] != "https://cdn.example/video.mp4" {
		t.Fatalf("missing -i URL in remoteArgs: %v", remoteArgs)
	}
	if rw := indexOf(remoteArgs, "-rw_timeout"); rw < 0 || rw > riIdx || remoteArgs[rw+1] != "30000000" {
		t.Fatalf("expected -rw_timeout 30000000 before -i: %v", remoteArgs)
	}
	if th := indexOf(remoteArgs, "-threads"); th < 0 || th > riIdx || remoteArgs[th+1] != "2" {
		t.Fatalf("expected -threads 2 before -i in remoteArgs: %v", remoteArgs)
	}
	if ad := indexOf(remoteArgs, "-analyzeduration"); ad < 0 || ad > riIdx || remoteArgs[ad+1] != "2000000" {
		t.Fatalf("expected -analyzeduration 2000000 before -i: %v", remoteArgs)
	}
	if ps := indexOf(remoteArgs, "-probesize"); ps < 0 || ps > riIdx || remoteArgs[ps+1] != "2000000" {
		t.Fatalf("expected -probesize 2000000 before -i: %v", remoteArgs)
	}
	for _, disableFlag := range []string{"-an", "-sn", "-dn"} {
		if idx := indexOf(remoteArgs, disableFlag); idx <= riIdx {
			t.Fatalf("expected %s after -i in remoteArgs: %v", disableFlag, remoteArgs)
		}
	}

	// Larger probe mode: -analyzeduration 5000000 and -probesize 10000000 before -i (plus -threads 2 and remote -rw_timeout 30000000).
	largerRemoteArgs := buildCaptureAtArgsWithProbe("https://cdn.example/4k.mp4", false, nil, 5.0, true)
	liIdx := indexOf(largerRemoteArgs, "-i")
	if liIdx < 0 || liIdx+1 >= len(largerRemoteArgs) || largerRemoteArgs[liIdx+1] != "https://cdn.example/4k.mp4" {
		t.Fatalf("missing -i URL in largerRemoteArgs: %v", largerRemoteArgs)
	}
	if rw := indexOf(largerRemoteArgs, "-rw_timeout"); rw < 0 || rw > liIdx || largerRemoteArgs[rw+1] != "30000000" {
		t.Fatalf("expected -rw_timeout 30000000 before -i in largerRemoteArgs: %v", largerRemoteArgs)
	}
	if th := indexOf(largerRemoteArgs, "-threads"); th < 0 || th > liIdx || largerRemoteArgs[th+1] != "2" {
		t.Fatalf("expected -threads 2 before -i in largerRemoteArgs: %v", largerRemoteArgs)
	}
	if ad := indexOf(largerRemoteArgs, "-analyzeduration"); ad < 0 || ad > liIdx || largerRemoteArgs[ad+1] != "5000000" {
		t.Fatalf("expected -analyzeduration 5000000 before -i in largerRemoteArgs: %v", largerRemoteArgs)
	}
	if ps := indexOf(largerRemoteArgs, "-probesize"); ps < 0 || ps > liIdx || largerRemoteArgs[ps+1] != "10000000" {
		t.Fatalf("expected -probesize 10000000 before -i in largerRemoteArgs: %v", largerRemoteArgs)
	}

	largerLocalArgs := buildCaptureAtArgsWithProbe("clip.mp4", true, nil, 5.0, true)
	lliIdx := indexOf(largerLocalArgs, "-i")
	if indexOf(largerLocalArgs, "-rw_timeout") >= 0 {
		t.Fatalf("unexpected -rw_timeout for largerLocalArgs: %v", largerLocalArgs)
	}
	if ad := indexOf(largerLocalArgs, "-analyzeduration"); ad < 0 || ad > lliIdx || largerLocalArgs[ad+1] != "5000000" {
		t.Fatalf("expected -analyzeduration 5000000 before -i in largerLocalArgs: %v", largerLocalArgs)
	}
	if ps := indexOf(largerLocalArgs, "-probesize"); ps < 0 || ps > lliIdx || largerLocalArgs[ps+1] != "10000000" {
		t.Fatalf("expected -probesize 10000000 before -i in largerLocalArgs: %v", largerLocalArgs)
	}
}

// TestFakeMediaBinHelper acts as a controllable fake ffmpeg/ffprobe child process when KURAKEEP_FAKE_BIN_DIR is set.
func TestFakeMediaBinHelper(t *testing.T) {
	logDir := os.Getenv("KURAKEEP_FAKE_BIN_DIR")
	if logDir == "" {
		return
	}
	// Args after "--": [tool, ...toolArgs]
	dashIdx := -1
	for i, a := range os.Args {
		if a == "--" {
			dashIdx = i
			break
		}
	}
	if dashIdx < 0 || dashIdx+1 >= len(os.Args) {
		os.Exit(2)
	}
	tool := os.Args[dashIdx+1]
	toolArgs := os.Args[dashIdx+2:]
	mode := os.Getenv("KURAKEEP_FAKE_BIN_MODE")

	ssVal := ""
	for i := 0; i+1 < len(toolArgs); i++ {
		if toolArgs[i] == "-ss" {
			ssVal = toolArgs[i+1]
			break
		}
	}
	startNs := time.Now().UnixNano()
	argsJSON, _ := json.Marshal(toolArgs)
	logFile := filepath.Join(logDir, fmt.Sprintf("%020d_%d_%s.log", startNs, os.Getpid(), tool))
	writeLog := func(end int64) {
		_ = os.WriteFile(logFile, []byte(fmt.Sprintf("%s|%s|%d|%d\n%s\n", tool, ssVal, startNs, end, string(argsJSON))), 0o644)
	}
	// Persist an initial log entry before any sleep so timeout-killed runs are still recorded.
	writeLog(startNs)
	if sleepMs, err := strconv.Atoi(os.Getenv("KURAKEEP_FAKE_SLEEP_MS")); err == nil && sleepMs > 0 && tool == "ffmpeg" {
		time.Sleep(time.Duration(sleepMs) * time.Millisecond)
	}
	endNs := time.Now().UnixNano()
	writeLog(endNs)

	if tool == "ffprobe" {
		_, _ = os.Stdout.WriteString(`{"streams":[{"width":1280,"height":720,"codec_name":"h264","bit_rate":"2500000","duration":"100.0"}],"format":{"duration":"100.0","bit_rate":"2500000"}}`)
		os.Exit(0)
	}

	var img image.Image
	switch mode {
	case "early_stop_rich":
		img = makeRichImage(640, 360)
	case "mid_dark_first_rich":
		if ssVal == "30.000" {
			img = makeSolidImage(640, 360, color.RGBA{R: 5, G: 5, B: 5, A: 255})
		} else {
			img = makeRichImage(640, 360)
		}
	case "mid_fail_first_dark_last_rich":
		switch ssVal {
		case "30.000":
			os.Exit(1)
		case "15.000":
			img = makeSolidImage(640, 360, color.RGBA{R: 8, G: 8, B: 8, A: 255})
		default:
			img = makeRichImage(640, 360)
		}
	case "antifake_distinct":
		switch ssVal {
		case "15.000":
			img = makeRichImage(640, 360)
		case "30.000":
			img = makeStripedImage(640, 360, true)
		default:
			img = makeStripedImage(640, 360, false)
		}
	case "remote_429":
		_, _ = os.Stderr.WriteString("[https @ 0x0] HTTP error 429 Too Many Requests: Server returned 429 Too Many Requests\n")
		os.Exit(1)
	case "moov_not_found":
		_, _ = os.Stderr.WriteString("[mov,mp4,m4a,3gp,3g2,mj2 @ 0x0] moov atom not found\n")
		os.Exit(1)
	case "deep_timeout_shallow_ok":
		ssNum, parseErr := strconv.ParseFloat(ssVal, 64)
		if parseErr != nil {
			os.Exit(1)
		}
		if ssNum > 30 {
			time.Sleep(3200 * time.Millisecond)
			os.Exit(1)
		}
		if ssNum <= 10 {
			img = makeRichImage(320, 180)
		} else {
			os.Exit(1)
		}
	case "short_video_eof_fallback":
		ssNum, parseErr := strconv.ParseFloat(ssVal, 64)
		if parseErr != nil {
			os.Exit(1)
		}
		if ssNum > 5.0 {
			// Simulate seeking past EOF on a short clip: exit 0 with empty stdout.
			os.Exit(0)
		}
		img = makeRichImage(640, 360)
	default:
		img = makeRichImage(640, 360)
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		os.Exit(3)
	}
	_, _ = os.Stdout.Write(buf.Bytes())
	os.Exit(0)
}

func makeFakeMediaShims(t *testing.T) (ffmpegShim, ffprobeShim string) {
	t.Helper()
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	shimDir := t.TempDir()
	build := func(tool string) string {
		if filepath.Ext(selfExe) == ".exe" {
			p := filepath.Join(shimDir, "fake-"+tool+".bat")
			script := "@echo off\r\n\"" + selfExe + "\" -test.run=^TestFakeMediaBinHelper$ -- " + tool + " %*\r\n"
			if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			return p
		}
		p := filepath.Join(shimDir, "fake-"+tool)
		script := "#!/bin/sh\nexec \"" + selfExe + "\" -test.run='^TestFakeMediaBinHelper$' -- " + tool + " \"$@\"\n"
		if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	return build("ffmpeg"), build("ffprobe")
}

type fakeBinCall struct {
	tool    string
	ss      string
	startNs int64
	endNs   int64
	args    []string
}

func readFakeBinCalls(t *testing.T, logDir string) []fakeBinCall {
	t.Helper()
	entries, err := os.ReadDir(logDir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", logDir, err)
	}
	var calls []fakeBinCall
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(logDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		if len(lines) == 0 {
			continue
		}
		parts := strings.Split(strings.TrimSpace(lines[0]), "|")
		if len(parts) != 4 {
			continue
		}
		sNs, _ := strconv.ParseInt(parts[2], 10, 64)
		eNs, _ := strconv.ParseInt(parts[3], 10, 64)
		var parsedArgs []string
		if len(lines) >= 2 && strings.TrimSpace(lines[1]) != "" {
			_ = json.Unmarshal([]byte(strings.TrimSpace(lines[1])), &parsedArgs)
		}
		calls = append(calls, fakeBinCall{tool: parts[0], ss: parts[1], startNs: sNs, endNs: eNs, args: parsedArgs})
	}
	sort.Slice(calls, func(i, j int) bool { return calls[i].startNs < calls[j].startNs })
	return calls
}

func TestCaptureBestFastEarlyStopSkipProbeAndConcurrentAntiFake(t *testing.T) {
	ffmpegShim, ffprobeShim := makeFakeMediaShims(t)
	newCap := func() *Capturer {
		return &Capturer{
			FFmpegPath:     ffmpegShim,
			FFprobePath:    ffprobeShim,
			ProbeTimeout:   10 * time.Second,
			CaptureTimeout: 10 * time.Second,
		}
	}

	t.Run("early_stop_single_ffmpeg_and_skip_probe", func(t *testing.T) {
		logDir := t.TempDir()
		t.Setenv("KURAKEEP_FAKE_BIN_DIR", logDir)
		t.Setenv("KURAKEEP_FAKE_BIN_MODE", "early_stop_rich")
		t.Setenv("KURAKEEP_FAKE_SLEEP_MS", "0")

		res, err := newCap().CaptureBestWithOptions(context.Background(), &storage.DownloadSource{
			LocalPath: "clip.mp4",
			Duration:  100.0,
		}, []int{15, 30, 50}, CaptureOptions{
			CheckAntiFake:            false,
			SkipProbeIfDurationKnown: true,
		})
		if err != nil {
			t.Fatalf("CaptureBestWithOptions err = %v", err)
		}
		if res.FrameCount != 1 || res.Timestamp != 30.0 || res.Probe != nil || res.Image == nil {
			t.Fatalf("unexpected res: %+v", res)
		}
		calls := readFakeBinCalls(t, logDir)
		if len(calls) != 1 || calls[0].tool != "ffmpeg" || calls[0].ss != "30.000" {
			t.Fatalf("expected exactly 1 ffmpeg call at 30.000 and 0 ffprobe calls, got %+v", calls)
		}
	})

	t.Run("fallback_when_middle_scores_below_40", func(t *testing.T) {
		logDir := t.TempDir()
		t.Setenv("KURAKEEP_FAKE_BIN_DIR", logDir)
		t.Setenv("KURAKEEP_FAKE_BIN_MODE", "mid_dark_first_rich")
		t.Setenv("KURAKEEP_FAKE_SLEEP_MS", "0")

		res, err := newCap().CaptureBestWithOptions(context.Background(), &storage.DownloadSource{
			LocalPath: "clip.mp4",
			Duration:  100.0,
		}, []int{15, 30, 50}, CaptureOptions{
			CheckAntiFake:            false,
			SkipProbeIfDurationKnown: true,
		})
		if err != nil {
			t.Fatalf("CaptureBestWithOptions err = %v", err)
		}
		if res.FrameCount != 2 || res.Timestamp != 15.0 || ScoreFrame(res.Image) < 40 {
			t.Fatalf("unexpected res: frameCount=%d ts=%.1f score=%.1f", res.FrameCount, res.Timestamp, ScoreFrame(res.Image))
		}
		calls := readFakeBinCalls(t, logDir)
		if len(calls) != 2 || calls[0].ss != "30.000" || calls[1].ss != "15.000" {
			t.Fatalf("expected order [30.000, 15.000] stopping before 50.000, got %+v", calls)
		}
	})

	t.Run("fallback_through_all_percents_when_mid_fails_and_first_dark", func(t *testing.T) {
		logDir := t.TempDir()
		t.Setenv("KURAKEEP_FAKE_BIN_DIR", logDir)
		t.Setenv("KURAKEEP_FAKE_BIN_MODE", "mid_fail_first_dark_last_rich")
		t.Setenv("KURAKEEP_FAKE_SLEEP_MS", "0")

		res, err := newCap().CaptureBestWithOptions(context.Background(), &storage.DownloadSource{
			LocalPath: "clip.mp4",
			Duration:  100.0,
		}, []int{15, 30, 50}, CaptureOptions{
			CheckAntiFake:            false,
			SkipProbeIfDurationKnown: true,
		})
		if err != nil {
			t.Fatalf("CaptureBestWithOptions err = %v", err)
		}
		if res.Timestamp != 50.0 || ScoreFrame(res.Image) < 40 {
			t.Fatalf("expected 50.0s rich frame selected, got ts=%.1f score=%.1f", res.Timestamp, ScoreFrame(res.Image))
		}
		calls := readFakeBinCalls(t, logDir)
		if len(calls) != 3 || calls[0].ss != "30.000" || calls[1].ss != "15.000" || calls[2].ss != "50.000" {
			t.Fatalf("expected call order [30.000, 15.000, 50.000], got %+v", calls)
		}
	})

	t.Run("probes_when_skip_disabled_or_duration_unknown", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			dur      float64
			skipFlag bool
		}{
			{name: "skip_false_known_dur", dur: 100.0, skipFlag: false},
			{name: "skip_true_unknown_dur", dur: 0, skipFlag: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				logDir := t.TempDir()
				t.Setenv("KURAKEEP_FAKE_BIN_DIR", logDir)
				t.Setenv("KURAKEEP_FAKE_BIN_MODE", "early_stop_rich")
				t.Setenv("KURAKEEP_FAKE_SLEEP_MS", "0")

				res, err := newCap().CaptureBestWithOptions(context.Background(), &storage.DownloadSource{
					LocalPath: "clip.mp4",
					Duration:  tc.dur,
				}, []int{15, 30, 50}, CaptureOptions{
					CheckAntiFake:            false,
					SkipProbeIfDurationKnown: tc.skipFlag,
				})
				if err != nil {
					t.Fatalf("CaptureBestWithOptions err = %v", err)
				}
				if res.Probe == nil || res.Probe.Width != 1280 || res.Probe.Height != 720 {
					t.Fatalf("expected ffprobe metadata populated, got %+v", res.Probe)
				}
				calls := readFakeBinCalls(t, logDir)
				if len(calls) != 2 || calls[0].tool != "ffprobe" || calls[1].tool != "ffmpeg" {
					t.Fatalf("expected 1 ffprobe + 1 early-stop ffmpeg call, got %+v", calls)
				}
			})
		}
	})

	t.Run("antifake_samples_all_three_concurrently", func(t *testing.T) {
		logDir := t.TempDir()
		t.Setenv("KURAKEEP_FAKE_BIN_DIR", logDir)
		t.Setenv("KURAKEEP_FAKE_BIN_MODE", "antifake_distinct")
		t.Setenv("KURAKEEP_FAKE_SLEEP_MS", "250")

		res, err := newCap().CaptureBestWithOptions(context.Background(), &storage.DownloadSource{
			LocalPath: "clip.mp4",
			Duration:  100.0,
		}, []int{15, 30, 50}, CaptureOptions{
			CheckAntiFake:            true,
			SkipProbeIfDurationKnown: true,
		})
		if err != nil {
			t.Fatalf("CaptureBestWithOptions(antifake) err = %v", err)
		}
		if res.FrameCount != 3 || res.SuspectReason != "" || res.Image == nil {
			t.Fatalf("unexpected antifake result: %+v", res)
		}
		calls := readFakeBinCalls(t, logDir)
		if len(calls) != 3 {
			t.Fatalf("expected 3 ffmpeg calls for anti-fake, got %+v", calls)
		}
		var seenSS []string
		for _, c := range calls {
			seenSS = append(seenSS, c.ss)
		}
		sort.Strings(seenSS)
		if !slices.Equal(seenSS, []string{"15.000", "30.000", "50.000"}) {
			t.Fatalf("expected all 3 percents sampled, got %v", seenSS)
		}
		// Verify concurrency: the latest start timestamp occurred BEFORE the earliest end timestamp.
		earliestEnd := calls[0].endNs
		latestStart := calls[0].startNs
		for _, c := range calls[1:] {
			if c.endNs < earliestEnd {
				earliestEnd = c.endNs
			}
			if c.startNs > latestStart {
				latestStart = c.startNs
			}
		}
		if latestStart >= earliestEnd {
			t.Fatalf("expected concurrent overlap among 3 anti-fake captures, calls=%+v", calls)
		}
	})
}

func TestRenderCNNFOThumbFileAndDeliverNamedHelpers(t *testing.T) {
	// 1. Custom ThumbFile overrides default poster.jpg.
	customXML, err := RenderCNNFO(CNMovieNFO{
		Title:         "合集 01",
		OriginalTitle: "01.mp4",
		HasPoster:     true,
		HasFanart:     true,
		ThumbFile:     "01-poster.jpg",
	})
	if err != nil {
		t.Fatalf("RenderCNNFO custom ThumbFile err = %v", err)
	}
	if !strings.Contains(string(customXML), "<thumb>01-poster.jpg</thumb>") {
		t.Fatalf("expected custom thumb in NFO:\n%s", string(customXML))
	}

	// 2. Empty ThumbFile with HasPoster=true defaults to poster.jpg.
	defaultXML, err := RenderCNNFO(CNMovieNFO{
		Title:     "默认封面",
		HasPoster: true,
	})
	if err != nil {
		t.Fatalf("RenderCNNFO default thumb err = %v", err)
	}
	if !strings.Contains(string(defaultXML), "<thumb>poster.jpg</thumb>") {
		t.Fatalf("expected default poster.jpg thumb in NFO:\n%s", string(defaultXML))
	}

	// 3. DeliverNamedPosterWithError & DeliverNamedNFOWithError in both mode with FileReplaceClient + artifact tracking.
	svc := NewService(t.TempDir())
	strmRoot := t.TempDir()
	rc := &mockReplaceClient{}
	ctx := TrackArtifacts(context.Background())
	cfg := config.CoverConfig{
		Mode:          config.CoverModeBoth,
		LocalStrmRoot: strmRoot,
	}

	pDel, pWarn, pErr := svc.DeliverNamedPosterWithError(ctx, cfg, "多集作品", "dir-88", "01-poster.jpg", []byte("jpeg-01"), rc, nil)
	if pErr != nil || len(pWarn) != 0 || !slices.Equal(pDel, []string{"01-poster.jpg", "cloud:01-poster.jpg"}) {
		t.Fatalf("DeliverNamedPosterWithError = (%v, %v, %v)", pDel, pWarn, pErr)
	}
	nDel, nWarn, nErr := svc.DeliverNamedNFOWithError(ctx, cfg, "多集作品", "dir-88", "01.nfo", customXML, rc, nil)
	if nErr != nil || len(nWarn) != 0 || !slices.Equal(nDel, []string{"01.nfo", "cloud:01.nfo"}) {
		t.Fatalf("DeliverNamedNFOWithError = (%v, %v, %v)", nDel, nWarn, nErr)
	}

	if got, err := os.ReadFile(filepath.Join(strmRoot, "多集作品", "01-poster.jpg")); err != nil || string(got) != "jpeg-01" {
		t.Fatalf("local 01-poster.jpg = (%q, %v)", string(got), err)
	}
	if got, err := os.ReadFile(filepath.Join(strmRoot, "多集作品", "01.nfo")); err != nil || !bytes.Equal(got, customXML) {
		t.Fatalf("local 01.nfo mismatch: err=%v", err)
	}
	if len(rc.replaceCalls) != 2 || rc.replaceCalls[0].fileName != "01-poster.jpg" || rc.replaceCalls[1].fileName != "01.nfo" {
		t.Fatalf("unexpected replaceCalls: %+v", rc.replaceCalls)
	}
	// Expect 4 tracked artifacts (2 local + 2 cloud).
	if arts := CreatedArtifacts(ctx); len(arts) != 4 {
		t.Fatalf("expected 4 tracked artifacts (2 local + 2 cloud), got %d: %+v", len(arts), arts)
	}

	// 4. Reject traversal file names safely.
	for _, bad := range []string{"../evil.jpg", `sub\01.nfo`, "a/b.jpg"} {
		if d, w, e := svc.DeliverNamedPosterWithError(ctx, cfg, "多集作品", "dir-88", bad, []byte("x"), rc, nil); e != nil || len(d) != 0 || len(w) == 0 {
			t.Fatalf("expected traversal rejection for %q, got (%v, %v, %v)", bad, d, w, e)
		}
	}

	// 5. StopRunError surfaces as fatalErr.
	stopClient := &mockUploadClient{
		failMap: map[string]error{"02-poster.jpg": &storage.StopRunError{Message: "rate limited"}},
	}
	_, _, fatalErr := svc.DeliverNamedPosterWithError(context.Background(), config.CoverConfig{Mode: config.CoverModeCloud}, "多集作品", "dir-88", "02-poster.jpg", []byte("x"), stopClient, nil)
	var stopErr *storage.StopRunError
	if !errors.As(fatalErr, &stopErr) {
		t.Fatalf("expected *storage.StopRunError, got %v", fatalErr)
	}
}

func TestCaptureErrorClassification_TimeoutRateLimitTransientAndLocalCorrupt(t *testing.T) {
	baseCtx := context.Background()

	// 1. Deadline exceeded on command context -> ErrCaptureTimeout (and transient, not rate-limit).
	expiredCtx, cancel := context.WithDeadline(baseCtx, time.Now().Add(-time.Second))
	defer cancel()
	timeoutErr := classifyFFmpegCaptureError(baseCtx, expiredCtx, false, 180.0, errors.New("exit status 1"), []byte("read timeout"))
	if !IsTimeoutCaptureError(timeoutErr) || !errors.Is(timeoutErr, ErrCaptureTimeout) {
		t.Fatalf("expected timeout error for expired cmdCtx, got %v", timeoutErr)
	}
	if !IsTransientCaptureError(timeoutErr) || IsRateLimitCaptureError(timeoutErr) {
		t.Fatalf("unexpected helper flags for timeout error: transient=%v rateLimit=%v", IsTransientCaptureError(timeoutErr), IsRateLimitCaptureError(timeoutErr))
	}

	// 2. signal: killed (e.g. OOM killer) -> ErrCaptureTimeout even on local file.
	killedErr := classifyFFmpegCaptureError(baseCtx, baseCtx, true, 90.0, errors.New("signal: killed"), nil)
	if !IsTimeoutCaptureError(killedErr) || !errors.Is(killedErr, ErrCaptureTimeout) {
		t.Fatalf("expected timeout error for signal: killed, got %v", killedErr)
	}
	if IsRateLimitCaptureError(killedErr) {
		t.Fatalf("killed error must not be classified as rate-limit: %v", killedErr)
	}

	// 3. Parent context cancellation propagates unchanged (not misclassified).
	canceledParent, cancelParent := context.WithCancel(baseCtx)
	cancelParent()
	if got := classifyFFmpegCaptureError(canceledParent, baseCtx, false, 10.0, errors.New("exit status 1"), []byte("Server returned 429")); !errors.Is(got, context.Canceled) {
		t.Fatalf("expected parent context.Canceled to propagate, got %v", got)
	}

	// 4. Remote HTTP 403 / 429 / 503 -> ErrCaptureRateLimited (not timeout, not transient).
	for _, msg := range []string{
		"Server returned 403 Forbidden (access denied)",
		"HTTP error 429 Too Many Requests",
		"Server returned 503 Service Unavailable",
	} {
		err := classifyFFmpegCaptureError(baseCtx, baseCtx, false, 30.0, errors.New("exit status 1"), []byte(msg))
		if !IsRateLimitCaptureError(err) || !errors.Is(err, ErrCaptureRateLimited) {
			t.Fatalf("stderr %q: expected rate-limit error, got %v", msg, err)
		}
		if IsTimeoutCaptureError(err) || IsTransientCaptureError(err) {
			t.Fatalf("stderr %q: rate-limit error must not be timeout/transient (timeout=%v transient=%v)", msg, IsTimeoutCaptureError(err), IsTransientCaptureError(err))
		}
	}

	// 5. Remote transient stream/network errors -> ErrCaptureTransient (and NOT rate-limit or timeout).
	for _, msg := range []string{
		"[mov,mp4,m4a,3gp,3g2,mj2 @ 0x0] moov atom not found",
		"Invalid data found when processing input",
		"Connection reset by peer",
		"Server returned 500 Internal Server Error",
		"Connection timed out",
	} {
		err := classifyFFmpegCaptureError(baseCtx, baseCtx, false, 30.0, errors.New("exit status 1"), []byte(msg))
		if !IsTransientCaptureError(err) || !errors.Is(err, ErrCaptureTransient) {
			t.Fatalf("stderr %q: expected transient error, got %v", msg, err)
		}
		if IsRateLimitCaptureError(err) || IsTimeoutCaptureError(err) {
			t.Fatalf("stderr %q: transient error must not be rate-limit or timeout (rateLimit=%v timeout=%v)", msg, IsRateLimitCaptureError(err), IsTimeoutCaptureError(err))
		}
	}

	// 6. Local corrupt file (moov atom not found / Invalid data found) -> plain decode error (neither timeout, rate-limit, nor transient).
	for _, msg := range []string{
		"[mov,mp4,m4a,3gp,3g2,mj2 @ 0x0] moov atom not found",
		"Invalid data found when processing input",
	} {
		err := classifyFFmpegCaptureError(baseCtx, baseCtx, true, 30.0, errors.New("exit status 1"), []byte(msg))
		if err == nil {
			t.Fatalf("expected non-nil error for local stderr %q", msg)
		}
		if IsTimeoutCaptureError(err) || IsRateLimitCaptureError(err) || IsTransientCaptureError(err) {
			t.Fatalf("local stderr %q must remain plain decode error, got timeout=%v rateLimit=%v transient=%v (%v)",
				msg, IsTimeoutCaptureError(err), IsRateLimitCaptureError(err), IsTransientCaptureError(err), err)
		}
	}
}

func TestCaptureBestWithOptions_AntiRiskShortCircuitAndShallowFallback(t *testing.T) {
	ffmpegShim, ffprobeShim := makeFakeMediaShims(t)
	remoteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer remoteSrv.Close()
	remoteURL := remoteSrv.URL + "/movie.mp4"

	newCap := func(timeout time.Duration) *Capturer {
		return &Capturer{
			FFmpegPath:     ffmpegShim,
			FFprobePath:    ffprobeShim,
			ProbeTimeout:   10 * time.Second,
			CaptureTimeout: timeout,
		}
	}

	hasFlagPair := func(args []string, flag, value string) bool {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == flag && args[i+1] == value {
				return true
			}
		}
		return false
	}

	t.Run("remote_429_rate_limit_short_circuits_after_one_call", func(t *testing.T) {
		logDir := t.TempDir()
		t.Setenv("KURAKEEP_FAKE_BIN_DIR", logDir)
		t.Setenv("KURAKEEP_FAKE_BIN_MODE", "remote_429")
		t.Setenv("KURAKEEP_FAKE_SLEEP_MS", "0")

		res, err := newCap(10*time.Second).CaptureBestWithOptions(context.Background(), &storage.DownloadSource{
			URL:      remoteURL,
			Duration: 600.0,
		}, []int{15, 30, 50}, CaptureOptions{
			CheckAntiFake:            false,
			SkipProbeIfDurationKnown: true,
		})
		if err == nil {
			t.Fatal("expected error on remote 429 rate-limit")
		}
		if !IsRateLimitCaptureError(err) {
			t.Fatalf("expected IsRateLimitCaptureError(err)==true, got %v", err)
		}
		if res == nil || res.SuspectReason != "" || res.FrameCount != 0 {
			t.Fatalf("expected empty SuspectReason and FrameCount=0 on rate-limit, got %+v", res)
		}
		calls := readFakeBinCalls(t, logDir)
		if len(calls) != 1 || calls[0].tool != "ffmpeg" {
			t.Fatalf("expected exactly 1 ffmpeg call (immediate break on 429), got %d calls: %+v", len(calls), calls)
		}
	})

	t.Run("remote_moov_not_found_short_circuits_but_local_corrupt_marks_decode_failure", func(t *testing.T) {
		// Remote URL: transient error breaks immediately after 1 call, SuspectReason stays "".
		logDir := t.TempDir()
		t.Setenv("KURAKEEP_FAKE_BIN_DIR", logDir)
		t.Setenv("KURAKEEP_FAKE_BIN_MODE", "moov_not_found")
		t.Setenv("KURAKEEP_FAKE_SLEEP_MS", "0")

		res, err := newCap(10*time.Second).CaptureBestWithOptions(context.Background(), &storage.DownloadSource{
			URL:      remoteURL,
			Duration: 600.0,
		}, []int{15, 30, 50}, CaptureOptions{
			CheckAntiFake:            false,
			SkipProbeIfDurationKnown: true,
		})
		if err == nil {
			t.Fatal("expected error on remote moov atom not found")
		}
		if !IsTransientCaptureError(err) || !errors.Is(err, ErrCaptureTransient) || IsRateLimitCaptureError(err) {
			t.Fatalf("expected transient (non-rate-limit) error, got %v", err)
		}
		if res == nil || res.SuspectReason != "" || res.FrameCount != 0 {
			t.Fatalf("expected empty SuspectReason on remote transient error, got %+v", res)
		}
		calls := readFakeBinCalls(t, logDir)
		if len(calls) != 1 || calls[0].tool != "ffmpeg" {
			t.Fatalf("expected exactly 1 ffmpeg call (immediate break on remote moov error), got %d calls: %+v", len(calls), calls)
		}

		// Local file: genuine corrupt file does NOT classify as transient and still marks SuspectReason.
		localLogDir := t.TempDir()
		t.Setenv("KURAKEEP_FAKE_BIN_DIR", localLogDir)
		localRes, localErr := newCap(10*time.Second).CaptureBestWithOptions(context.Background(), &storage.DownloadSource{
			LocalPath: "corrupt.mp4",
			Duration:  600.0,
		}, []int{15, 30, 50}, CaptureOptions{
			CheckAntiFake:            false,
			SkipProbeIfDurationKnown: true,
		})
		if localErr == nil {
			t.Fatal("expected error on local corrupt file")
		}
		if IsTransientCaptureError(localErr) || IsRateLimitCaptureError(localErr) || IsTimeoutCaptureError(localErr) {
			t.Fatalf("local corrupt file must not be classified as transient/rate-limit/timeout: %v", localErr)
		}
		if localRes == nil || localRes.SuspectReason != "视频无法解码或文件损坏" {
			t.Fatalf("expected local corrupt SuspectReason=%q, got %+v", "视频无法解码或文件损坏", localRes)
		}
		localCalls := readFakeBinCalls(t, localLogDir)
		if len(localCalls) != 3 {
			t.Fatalf("expected local corrupt file to try all 3 timestamps, got %d calls: %+v", len(localCalls), localCalls)
		}
	})

	t.Run("deep_seek_timeout_falls_back_to_single_shallow_frame", func(t *testing.T) {
		logDir := t.TempDir()
		t.Setenv("KURAKEEP_FAKE_BIN_DIR", logDir)
		t.Setenv("KURAKEEP_FAKE_BIN_MODE", "deep_timeout_shallow_ok")
		t.Setenv("KURAKEEP_FAKE_SLEEP_MS", "0")

		res, err := newCap(2000*time.Millisecond).CaptureBestWithOptions(context.Background(), &storage.DownloadSource{
			URL:      remoteURL,
			Duration: 600.0,
		}, []int{15, 30, 50}, CaptureOptions{
			CheckAntiFake:            false,
			SkipProbeIfDurationKnown: true,
		})
		if err != nil {
			t.Fatalf("expected shallow fallback to succeed after deep-seek timeout, got err=%v", err)
		}
		if res == nil || res.Image == nil || res.FrameCount != 1 || res.SuspectReason != "" {
			t.Fatalf("unexpected shallow fallback result: %+v", res)
		}
		if res.Timestamp > 10.0 || res.Timestamp <= 0 {
			t.Fatalf("expected shallow fallback timestamp in (0, 10], got %.3f", res.Timestamp)
		}
		calls := readFakeBinCalls(t, logDir)
		if len(calls) != 2 {
			t.Fatalf("expected exactly 2 calls (1 deep timeout + 1 shallow fallback), got %d: %+v", len(calls), calls)
		}
		firstSS, err1 := strconv.ParseFloat(calls[0].ss, 64)
		secondSS, err2 := strconv.ParseFloat(calls[1].ss, 64)
		if err1 != nil || err2 != nil || firstSS <= 30 || secondSS > 10 {
			t.Fatalf("expected call 1 ss>30 and call 2 ss<=10, got calls=%+v", calls)
		}
	})

	t.Run("shallow_fallback_only_with_larger_probe_skips_ffprobe_and_uses_larger_probe_flags", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			dur    float64
			wantTS float64
		}{
			{name: "known_long_duration", dur: 600.0, wantTS: 10.0},
			{name: "unknown_duration", dur: 0, wantTS: 5.0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				logDir := t.TempDir()
				t.Setenv("KURAKEEP_FAKE_BIN_DIR", logDir)
				t.Setenv("KURAKEEP_FAKE_BIN_MODE", "early_stop_rich")
				t.Setenv("KURAKEEP_FAKE_SLEEP_MS", "0")

				res, err := newCap(10*time.Second).CaptureBestWithOptions(context.Background(), &storage.DownloadSource{
					URL:      remoteURL,
					Duration: tc.dur,
				}, []int{15, 30, 50}, CaptureOptions{
					CheckAntiFake:       false,
					LargerProbe:         true,
					ShallowFallbackOnly: true,
				})
				if err != nil {
					t.Fatalf("CaptureBestWithOptions err = %v", err)
				}
				if res == nil || res.Image == nil || res.FrameCount != 1 || res.Probe != nil {
					t.Fatalf("unexpected res: %+v", res)
				}
				if res.Timestamp > 10.0 || math.Abs(res.Timestamp-tc.wantTS) > 1e-6 {
					t.Fatalf("res.Timestamp = %.3f, want %.3f (<= 10s)", res.Timestamp, tc.wantTS)
				}
				calls := readFakeBinCalls(t, logDir)
				if len(calls) != 1 || calls[0].tool != "ffmpeg" {
					t.Fatalf("expected exactly 1 ffmpeg call and 0 ffprobe calls, got %+v", calls)
				}
				if !hasFlagPair(calls[0].args, "-probesize", "10000000") {
					t.Fatalf("expected -probesize 10000000 in args: %v", calls[0].args)
				}
				if !hasFlagPair(calls[0].args, "-analyzeduration", "5000000") {
					t.Fatalf("expected -analyzeduration 5000000 in args: %v", calls[0].args)
				}
				if !hasFlagPair(calls[0].args, "-threads", "2") {
					t.Fatalf("expected -threads 2 in args: %v", calls[0].args)
				}
				if !hasFlagPair(calls[0].args, "-rw_timeout", "30000000") {
					t.Fatalf("expected -rw_timeout 30000000 in args: %v", calls[0].args)
				}
				ssNum, err := strconv.ParseFloat(calls[0].ss, 64)
				if err != nil || ssNum > 10.0 || math.Abs(ssNum-tc.wantTS) > 1e-6 {
					t.Fatalf("expected -ss %.3f (<= 10s), got %q", tc.wantTS, calls[0].ss)
				}
			})
		}
	})

	t.Run("shallow_fallback_timestamp_edge_durations", func(t *testing.T) {
		cases := []struct {
			dur  float64
			want float64
		}{
			{dur: -5.0, want: 5.0},
			{dur: 0, want: 5.0},
			{dur: 0.2, want: 0.1},
			{dur: 1.0, want: 0.3},
			{dur: 2.0, want: 0.6},
			{dur: 10.0, want: 2.0},
			{dur: 60.0, want: 3.0},
			{dur: 3600.0, want: 10.0},
		}
		for _, tc := range cases {
			got := shallowFallbackTimestamp(tc.dur)
			if math.Abs(got-tc.want) > 1e-9 {
				t.Errorf("shallowFallbackTimestamp(%.1f) = %.6f, want %.6f", tc.dur, got, tc.want)
			}
			if got <= 0 || got > 10.0 {
				t.Errorf("shallowFallbackTimestamp(%.1f) = %.6f out of (0, 10] bounds", tc.dur, got)
			}
		}
	})
}

func TestCaptureBestWithOptions_FixedOffsetLowBandwidthMode(t *testing.T) {
	ffmpegShim, ffprobeShim := makeFakeMediaShims(t)
	remoteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer remoteSrv.Close()
	remoteURL := remoteSrv.URL + "/movie.mp4"

	newCap := func() *Capturer {
		return &Capturer{
			FFmpegPath:     ffmpegShim,
			FFprobePath:    ffprobeShim,
			ProbeTimeout:   10 * time.Second,
			CaptureTimeout: 10 * time.Second,
		}
	}

	t.Run("single_ffmpeg_zero_ffprobe_and_exact_offset", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			inSec  float64
			wantSS string
			wantTS float64
		}{
			{name: "custom_10s", inSec: 10.0, wantSS: "10.000", wantTS: 10.0},
			{name: "custom_25s", inSec: 25.0, wantSS: "25.000", wantTS: 25.0},
			{name: "clamp_low_to_0_5s", inSec: 0.1, wantSS: "0.500", wantTS: 0.5},
			{name: "clamp_high_to_600s", inSec: 999.0, wantSS: "600.000", wantTS: 600.0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				logDir := t.TempDir()
				t.Setenv("KURAKEEP_FAKE_BIN_DIR", logDir)
				t.Setenv("KURAKEEP_FAKE_BIN_MODE", "early_stop_rich")
				t.Setenv("KURAKEEP_FAKE_SLEEP_MS", "0")

				offset := tc.inSec
				res, err := newCap().CaptureBestWithOptions(context.Background(), &storage.DownloadSource{
					URL: remoteURL,
				}, []int{15, 30, 50}, CaptureOptions{
					CheckAntiFake:  true, // Must be bypassed when FixedOffsetSec is set.
					FixedOffsetSec: &offset,
				})
				if err != nil {
					t.Fatalf("CaptureBestWithOptions err = %v", err)
				}
				if res == nil || res.Image == nil || res.FrameCount != 1 || res.Probe != nil || math.Abs(res.Timestamp-tc.wantTS) > 1e-9 {
					t.Fatalf("unexpected res: %+v (want ts=%.3f)", res, tc.wantTS)
				}
				calls := readFakeBinCalls(t, logDir)
				if len(calls) != 1 || calls[0].tool != "ffmpeg" || calls[0].ss != tc.wantSS {
					t.Fatalf("expected 0 ffprobe + 1 ffmpeg with -ss %s, got %+v", tc.wantSS, calls)
				}
			})
		}
	})

	t.Run("short_video_falls_back_once_to_1_5s_without_ffprobe", func(t *testing.T) {
		logDir := t.TempDir()
		t.Setenv("KURAKEEP_FAKE_BIN_DIR", logDir)
		t.Setenv("KURAKEEP_FAKE_BIN_MODE", "short_video_eof_fallback")
		t.Setenv("KURAKEEP_FAKE_SLEEP_MS", "0")

		offset := 15.0
		res, err := newCap().CaptureBestWithOptions(context.Background(), &storage.DownloadSource{
			URL: remoteURL,
		}, []int{15, 30, 50}, CaptureOptions{
			FixedOffsetSec: &offset,
		})
		if err != nil {
			t.Fatalf("expected 1.5s fallback to succeed, got err = %v", err)
		}
		if res == nil || res.Image == nil || res.FrameCount != 1 || res.Probe != nil || math.Abs(res.Timestamp-1.5) > 1e-9 {
			t.Fatalf("unexpected fallback res: %+v", res)
		}
		calls := readFakeBinCalls(t, logDir)
		if len(calls) != 2 {
			t.Fatalf("expected exactly 2 ffmpeg calls (15.000 then 1.500) and 0 ffprobe calls, got %+v", calls)
		}
		if calls[0].tool != "ffmpeg" || calls[0].ss != "15.000" || calls[1].tool != "ffmpeg" || calls[1].ss != "1.500" {
			t.Fatalf("unexpected call sequence: %+v", calls)
		}
	})

	t.Run("rate_limit_does_not_trigger_fallback", func(t *testing.T) {
		logDir := t.TempDir()
		t.Setenv("KURAKEEP_FAKE_BIN_DIR", logDir)
		t.Setenv("KURAKEEP_FAKE_BIN_MODE", "remote_429")
		t.Setenv("KURAKEEP_FAKE_SLEEP_MS", "0")

		offset := 10.0
		res, err := newCap().CaptureBestWithOptions(context.Background(), &storage.DownloadSource{
			URL: remoteURL,
		}, []int{15, 30, 50}, CaptureOptions{
			FixedOffsetSec: &offset,
		})
		if err == nil {
			t.Fatal("expected error on remote 429 rate-limit")
		}
		if !IsRateLimitCaptureError(err) {
			t.Fatalf("expected IsRateLimitCaptureError(err)==true, got %v", err)
		}
		if res == nil || res.FrameCount != 0 || res.SuspectReason != "" {
			t.Fatalf("expected FrameCount=0 and empty SuspectReason, got %+v", res)
		}
		calls := readFakeBinCalls(t, logDir)
		if len(calls) != 1 || calls[0].tool != "ffmpeg" || calls[0].ss != "10.000" {
			t.Fatalf("expected strictly 1 ffmpeg call with no fallback on 429, got %+v", calls)
		}
	})
}
