package cover

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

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
