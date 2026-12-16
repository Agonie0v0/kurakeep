package artwork

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"testing"
)

func solid(w, h int, c color.Color) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	return img
}

// gradient 生成带纹理的图（非平坦）。
func gradient(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 255 / w), uint8(y * 255 / h), uint8((x + y) % 256), 255})
		}
	}
	return img
}

func fillEllipse(img *image.RGBA, r image.Rectangle, c color.Color) {
	cx, cy := float64(r.Min.X+r.Max.X)/2, float64(r.Min.Y+r.Max.Y)/2
	rx, ry := float64(r.Dx())/2, float64(r.Dy())/2
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			dx, dy := (float64(x)+0.5-cx)/rx, (float64(y)+0.5-cy)/ry
			if dx*dx+dy*dy <= 1 {
				img.Set(x, y, c)
			}
		}
	}
}

var skinColor = color.RGBA{224, 172, 140, 255}
var bgBlue = color.RGBA{60, 80, 160, 255}

func TestOptionsNormalize(t *testing.T) {
	o := Options{Badges: []string{" 4k", "4K", "", "hdr"}, WatermarkPosition: "bogus", WatermarkStyle: "x", JPEGQuality: 500}.Normalize()
	if o.PosterWidth != 600 || o.PosterHeight != 900 || o.ThumbWidth != 1280 || o.ThumbHeight != 720 ||
		o.FanartWidth != 1280 || o.FanartHeight != 720 || o.JPEGQuality != 88 ||
		o.MinHDWidth != 1000 || o.MinHDHeight != 600 || o.MaxDownloadBytes != 20<<20 ||
		o.WatermarkPosition != "top_left" || o.WatermarkStyle != "pill" {
		t.Fatalf("bad defaults: %+v", o)
	}
	if len(o.Badges) != 2 || o.Badges[0] != "4K" || o.Badges[1] != "HDR" {
		t.Fatalf("badges: %v", o.Badges)
	}
}

func TestValidateHDPoster(t *testing.T) {
	good := gradient(1000, 1500)
	if err := ValidateHDPoster(good, 1000, 600); err != nil {
		t.Fatalf("good: %v", err)
	}
	cases := map[string]image.Image{
		"small":  gradient(500, 700),
		"banner": gradient(3000, 700),
		"strip":  gradient(1000, 3000),
		"flat":   solid(1200, 1800, color.RGBA{128, 128, 128, 255}),
	}
	for name, img := range cases {
		if err := ValidateHDPoster(img, 1000, 600); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	if ValidateHDPoster(nil, 1, 1) == nil {
		t.Error("nil image should fail")
	}
}

func TestSelectHDPoster(t *testing.T) {
	cands := []Candidate{
		{URL: "a", Width: 500, Height: 750, Kind: "poster"},
		{URL: "banner", Width: 4000, Height: 500, Kind: "poster", IsHD: true},
		{URL: "big", Width: 1000, Height: 1500, Kind: "thumb"},
		{URL: "bigposter", Width: 1000, Height: 1500, Kind: "poster"},
		{URL: "zero", Kind: "poster"},
	}
	i, err := SelectHDPoster(cands)
	if err != nil || cands[i].URL != "bigposter" {
		t.Fatalf("got %d %v", i, err)
	}
	cands[0].IsHD = true
	if i, _ = SelectHDPoster(cands); cands[i].URL != "a" {
		t.Fatalf("IsHD preference: got %s", cands[i].URL)
	}
	if _, err := SelectHDPoster([]Candidate{{Width: 4000, Height: 400}}); err == nil {
		t.Fatal("expected error")
	}
	if _, err := SelectHDPoster(nil); err == nil {
		t.Fatal("expected error for nil")
	}
}

func TestPosterCropRectLandscape(t *testing.T) {
	src := gradient(800, 538)
	for _, smart := range []bool{true, false} {
		r := PosterCropRect(src, 2.0/3.0, smart)
		if r.Min.X < 400 || r.Max.X > 800 {
			t.Errorf("smart=%v: crop x-range %v not in right half", smart, r)
		}
		if r.Min.Y < 0 || r.Max.Y > 538 {
			t.Errorf("smart=%v: bad y-range %v", smart, r)
		}
		if math.Abs(float64(r.Dx())-float64(r.Dy())*2/3) > 1 {
			t.Errorf("smart=%v: aspect off: %v", smart, r)
		}
	}
	sub := SmartCropPoster(src)
	if b := sub.Bounds(); b.Dx() != 359 || b.Dy() != 538 {
		t.Errorf("SmartCropPoster bounds %v", b)
	}
}

func TestPosterCropRectNarrowRegion(t *testing.T) {
	// 1240x1000: 右半区域 651 宽 < 2/3*1000 -> 取整宽、裁高度。
	src := gradient(1240, 1000)
	r := PosterCropRect(src, 2.0/3.0, true)
	if r.Min.X < 589-1 || r.Max.X != 1240 || r.Dy() >= 1000 {
		t.Errorf("rect %v", r)
	}
	if math.Abs(float64(r.Dx())-float64(r.Dy())*2/3) > 1 {
		t.Errorf("aspect off: %v", r)
	}
}

func TestSmartCropCoversSkinBlob(t *testing.T) {
	// 竖图：人脸在下部，裁剪窗口必须下移覆盖。
	img := solid(600, 1200, bgBlue)
	blob := image.Rect(200, 960, 400, 1160)
	fillEllipse(img, blob, skinColor)
	r := PosterCropRect(img, 2.0/3.0, true)
	if r.Dx() != 600 || r.Dy() != 900 {
		t.Fatalf("rect %v", r)
	}
	if !blob.In(r) {
		t.Errorf("crop %v does not cover blob %v", r, blob)
	}
	// 人脸在顶部
	img = solid(600, 1200, bgBlue)
	blob = image.Rect(200, 40, 400, 240)
	fillEllipse(img, blob, skinColor)
	if r = PosterCropRect(img, 2.0/3.0, true); !blob.In(r) {
		t.Errorf("crop %v does not cover top blob %v", r, blob)
	}
	// 非智能：不依赖肤色，偏上 1/4
	if r = PosterCropRect(img, 2.0/3.0, false); r.Min.Y != 75 {
		t.Errorf("non-smart y=%d", r.Min.Y)
	}
	// 无显著性 -> 上 1/3
	if r = PosterCropRect(solid(600, 1200, bgBlue), 2.0/3.0, true); r.Min.Y != 100 {
		t.Errorf("flat y=%d", r.Min.Y)
	}
}

func TestSmartCropTopRightBlobLandscape(t *testing.T) {
	// 近方形横图，右上角有人脸，竖向略有余量。
	img := solid(1240, 1000, bgBlue)
	blob := image.Rect(900, 5, 1100, 205)
	fillEllipse(img, blob, skinColor)
	r := PosterCropRect(img, 2.0/3.0, true)
	if r.Min.Y > blob.Min.Y {
		t.Errorf("crop %v cuts top-right blob %v", r, blob)
	}
	if r.Min.X < 588 {
		t.Errorf("crop %v outside right side", r)
	}
}

func TestManualCrop(t *testing.T) {
	src := gradient(200, 100)
	out, err := ManualCrop(src, 10, 20, 50, 40)
	if err != nil {
		t.Fatal(err)
	}
	if b := out.Bounds(); b.Dx() != 50 || b.Dy() != 40 {
		t.Fatalf("bounds %v", b)
	}
	if _, ok := out.(*image.RGBA); !ok {
		t.Error("expected *image.RGBA copy")
	}
	if got, want := out.At(0, 0), src.At(10, 20); got != want {
		t.Errorf("pixel mismatch %v %v", got, want)
	}
	// 截断到边界内
	out, err = ManualCrop(src, 180, 80, 100, 100)
	if err != nil || out.Bounds().Dx() != 20 || out.Bounds().Dy() != 20 {
		t.Fatalf("clamp: %v %v", out, err)
	}
	out, err = ManualCrop(src, -10, -10, 30, 30)
	if err != nil || out.Bounds().Dx() != 20 || out.Bounds().Dy() != 20 {
		t.Fatalf("negative clamp: %v", err)
	}
	for _, c := range [][4]int{{0, 0, 0, 10}, {0, 0, 10, -1}, {300, 0, 10, 10}, {0, 100, 10, 10}, {0, 0, 30000, 10}, {-50, 0, 40, 10}} {
		if _, err := ManualCrop(src, c[0], c[1], c[2], c[3]); err == nil {
			t.Errorf("expected error for %v", c)
		}
	}
}

func decodeJPEG(t *testing.T, data []byte) image.Image {
	t.Helper()
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestRenderArtworkDimensions(t *testing.T) {
	poster := gradient(1000, 1500)
	fan := gradient(1920, 1080)
	res, err := RenderArtwork(poster, fan, Options{SmartFaceCrop: true, Watermark: true, Badges: []string{"4K", "HDR"}})
	if err != nil {
		t.Fatal(err)
	}
	p := decodeJPEG(t, res.PosterJPEG).Bounds()
	if p.Dx() != 600 || p.Dy() != 900 {
		t.Errorf("poster %v", p)
	}
	th := decodeJPEG(t, res.ThumbJPEG).Bounds()
	fa := decodeJPEG(t, res.FanartJPEG).Bounds()
	for name, b := range map[string]image.Rectangle{"thumb": th, "fanart": fa} {
		if b.Dx() != 1280 || b.Dy() != 720 {
			t.Errorf("%s %v", name, b)
		}
	}
}

func TestRenderArtworkSmallSourceExactAspect(t *testing.T) {
	// 小源图：不放大超过 1.25 倍，但比例必须精确。
	res, err := RenderArtwork(gradient(200, 300), gradient(400, 225), Options{})
	if err != nil {
		t.Fatal(err)
	}
	p := decodeJPEG(t, res.PosterJPEG).Bounds()
	if p.Dx()*3 != p.Dy()*2 || p.Dx() > 250 || p.Dx() < 200 {
		t.Errorf("poster %v", p)
	}
	for _, d := range [][]byte{res.ThumbJPEG, res.FanartJPEG} {
		b := decodeJPEG(t, d).Bounds()
		if b.Dx()*9 != b.Dy()*16 || b.Dx() > 500 {
			t.Errorf("wide %v", b)
		}
	}
}

func TestRenderArtworkFallbackAndErrors(t *testing.T) {
	if _, err := RenderArtwork(nil, nil, Options{}); err == nil {
		t.Fatal("expected error")
	}
	cover := gradient(800, 538)
	for _, c := range [][2]image.Image{{cover, nil}, {nil, cover}} {
		res, err := RenderArtwork(c[0], c[1], Options{})
		if err != nil {
			t.Fatal(err)
		}
		if b := decodeJPEG(t, res.PosterJPEG).Bounds(); b.Dx()*3 != b.Dy()*2 {
			t.Errorf("poster %v", b)
		}
	}
}

func TestRenderWatermarkOnlyPosterAndThumb(t *testing.T) {
	src := solid(1280, 720, color.RGBA{128, 128, 128, 255})
	plain, _ := RenderArtwork(src, src, Options{})
	wm, _ := RenderArtwork(src, src, Options{Watermark: true, Badges: []string{"UC"}, WatermarkStyle: "pill"})
	if bytes.Equal(plain.PosterJPEG, wm.PosterJPEG) || bytes.Equal(plain.ThumbJPEG, wm.ThumbJPEG) {
		t.Error("poster/thumb should be watermarked")
	}
	if !bytes.Equal(plain.FanartJPEG, wm.FanartJPEG) {
		t.Error("fanart must not be watermarked")
	}
	noBadge, _ := RenderArtwork(src, src, Options{Watermark: true})
	if !bytes.Equal(plain.PosterJPEG, noBadge.PosterJPEG) {
		t.Error("no badges -> no watermark")
	}
}
