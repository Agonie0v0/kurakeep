package cover

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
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
