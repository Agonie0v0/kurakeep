package cover

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"math/bits"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/storage"
	_ "golang.org/x/image/bmp"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	// MaxCoverBytes limits cover upload/download sizes to 15 MB.
	MaxCoverBytes = 15 * 1024 * 1024
	// MinBundledBytes filters out tiny icons and promo badges.
	MinBundledBytes = 20 * 1024

	// MinBundledWidth and MinBundledHeight prevent using low-res thumbnails/QR codes as covers.
	MinBundledWidth  = 300
	MinBundledHeight = 300

	PosterMaxWidth  = 600
	PosterMaxHeight = 900
	FanartMaxWidth  = 1280
	FanartMaxHeight = 720

	// MaxImageDimension and MaxImagePixels guard against decompression-bomb OOMs.
	MaxImageDimension = 12000
	MaxImagePixels    = 64_000_000
)

var (
	imageExts = map[string]struct{}{
		".jpg":  {},
		".jpeg": {},
		".png":  {},
		".webp": {},
		".bmp":  {},
	}

	adImageLatinWordRe = regexp.MustCompile(`(?i)(^|[^a-z0-9])(qr|wx|qq|ad|promo|banner|logo|icon|favicon)([^a-z0-9]|$)`)
	adImageSubstrings  = []string{
		"qrcode", "watermark",
		"二维码", "扫码", "加群", "进群", "微信", "广告", "宣传",
		"发布页", "最新地址", "永久地址", "网址", "防走失", "澳门",
	}
	preferCoverHints = []string{
		"poster", "cover", "folder", "thumb", "fanart", "backdrop",
		"封面", "海报", "剧照", "截图",
	}
)

// IsImageFile reports whether filename has a supported cover image extension.
func IsImageFile(name string) bool {
	ext := strings.ToLower(strings.TrimSpace(filepath.Ext(name)))
	_, ok := imageExts[ext]
	return ok
}

// FilterBundledCandidates selects non-ad image files from a directory and orders them by cover likelihood.
func FilterBundledCandidates(files []storage.Entry) []storage.Entry {
	type ranked struct {
		entry storage.Entry
		score int
	}
	var cands []ranked
	for _, f := range files {
		if f.IsDir || !IsImageFile(f.Name) {
			continue
		}
		if f.Size < MinBundledBytes || f.Size > MaxCoverBytes {
			continue
		}
		if isLikelyAdImageName(f.Name) {
			continue
		}

		lower := strings.ToLower(f.Name)
		score := 0
		for _, hint := range preferCoverHints {
			if strings.Contains(lower, hint) {
				score += 100
				break
			}
		}
		if strings.ToLower(filepath.Ext(lower)) != ".bmp" {
			score += 10
		}
		cands = append(cands, ranked{entry: f, score: score})
	}

	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		if cands[i].entry.Size != cands[j].entry.Size {
			return cands[i].entry.Size > cands[j].entry.Size
		}
		return cands[i].entry.Name < cands[j].entry.Name
	})

	out := make([]storage.Entry, len(cands))
	for i, c := range cands {
		out[i] = c.entry
	}
	return out
}

func isLikelyAdImageName(name string) bool {
	stem := strings.TrimSuffix(strings.TrimSpace(name), filepath.Ext(name))
	if adImageLatinWordRe.MatchString(stem) {
		return true
	}
	lower := strings.ToLower(stem)
	for _, kw := range adImageSubstrings {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func decodeImageDimensions(data []byte) (image.Config, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return image.Config{}, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return image.Config{}, fmt.Errorf("图片尺寸无效 (%dx%d)", cfg.Width, cfg.Height)
	}
	if cfg.Width > MaxImageDimension || cfg.Height > MaxImageDimension || int64(cfg.Width)*int64(cfg.Height) > MaxImagePixels {
		return image.Config{}, fmt.Errorf("图片分辨率过大 (%dx%d)，超过安全上限 (%dx%d / %d MP)", cfg.Width, cfg.Height, MaxImageDimension, MaxImageDimension, MaxImagePixels/1_000_000)
	}
	return cfg, nil
}

// DecodeAndValidateBundled decodes image bytes and rejects tiny, banner-shaped, oversized, or blank images.
func DecodeAndValidateBundled(data []byte) (image.Image, error) {
	if len(data) == 0 {
		return nil, errors.New("图片数据为空")
	}
	if len(data) > MaxCoverBytes {
		return nil, fmt.Errorf("图片体积超过 %d MB 上限", MaxCoverBytes/(1024*1024))
	}
	cfg, err := decodeImageDimensions(data)
	if err != nil {
		return nil, fmt.Errorf("无法解析或校验图片尺寸: %w", err)
	}
	if cfg.Width < MinBundledWidth || cfg.Height < MinBundledHeight {
		return nil, fmt.Errorf("图片分辨率过小 (%dx%d)", cfg.Width, cfg.Height)
	}
	ratio := float64(cfg.Width) / float64(cfg.Height)
	if ratio < 0.45 || ratio > 2.4 {
		return nil, fmt.Errorf("图片比例异常 (%.2f)，疑似横幅广告或长条截图", ratio)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("无法解析图片格式: %w", err)
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < MinBundledWidth || h < MinBundledHeight {
		return nil, fmt.Errorf("图片分辨率过小 (%dx%d)", w, h)
	}
	m := analyzeMetrics(img)
	if m.stdLuma < 6.0 {
		return nil, errors.New("图片画面过于单调或纯色，已跳过")
	}
	return img, nil
}

// DecodeUploadedImage decodes a user-provided cover image without strict minimum-dimension rejection.
func DecodeUploadedImage(data []byte) (image.Image, error) {
	if len(data) == 0 {
		return nil, errors.New("图片数据为空")
	}
	if len(data) > MaxCoverBytes {
		return nil, fmt.Errorf("图片体积超过 %d MB 上限", MaxCoverBytes/(1024*1024))
	}
	cfg, err := decodeImageDimensions(data)
	if err != nil {
		return nil, fmt.Errorf("无法解码或校验上传的图片尺寸（支持 JPG/PNG/WebP/BMP）: %w", err)
	}
	if cfg.Width < 16 || cfg.Height < 16 {
		return nil, fmt.Errorf("图片尺寸过小 (%dx%d)", cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("无法解码上传的图片（支持 JPG/PNG/WebP/BMP）: %w", err)
	}
	b := img.Bounds()
	if b.Dx() < 16 || b.Dy() < 16 {
		return nil, fmt.Errorf("图片尺寸过小 (%dx%d)", b.Dx(), b.Dy())
	}
	return img, nil
}

type imageMetrics struct {
	meanLuma float64
	stdLuma  float64
	meanGrad float64
	meanSat  float64
}

func analyzeMetrics(img image.Image) imageMetrics {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return imageMetrics{}
	}

	const grid = 48
	cols := min(grid, w)
	rows := min(grid, h)
	lumas := make([][]float64, rows)
	var sumL, sumL2, sumSat float64
	n := float64(rows * cols)

	for r := 0; r < rows; r++ {
		lumas[r] = make([]float64, cols)
		y := b.Min.Y + (r*h)/rows
		for c := 0; c < cols; c++ {
			x := b.Min.X + (c*w)/cols
			cr, cg, cb, _ := img.At(x, y).RGBA()
			rf := float64(cr >> 8)
			gf := float64(cg >> 8)
			bf := float64(cb >> 8)
			luma := 0.299*rf + 0.587*gf + 0.114*bf
			lumas[r][c] = luma
			sumL += luma
			sumL2 += luma * luma
			maxC := max(rf, max(gf, bf))
			minC := min(rf, min(gf, bf))
			sumSat += maxC - minC
		}
	}

	var sumGrad float64
	gradSamples := 0
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			if c > 0 {
				sumGrad += math.Abs(lumas[r][c] - lumas[r][c-1])
				gradSamples++
			}
			if r > 0 {
				sumGrad += math.Abs(lumas[r][c] - lumas[r-1][c])
				gradSamples++
			}
		}
	}

	meanL := sumL / n
	variance := max(0, (sumL2/n)-(meanL*meanL))
	meanGrad := 0.0
	if gradSamples > 0 {
		meanGrad = sumGrad / float64(gradSamples)
	}
	return imageMetrics{
		meanLuma: meanL,
		stdLuma:  math.Sqrt(variance),
		meanGrad: meanGrad,
		meanSat:  sumSat / n,
	}
}

// ScoreFrame evaluates frame visual richness, rejecting black/white/flat frames.
func ScoreFrame(img image.Image) float64 {
	m := analyzeMetrics(img)
	if m.meanLuma < 18 || m.meanLuma > 240 || m.stdLuma < 8 {
		return -1000 + m.stdLuma
	}
	// Reward contrast, edge detail (sharpness), and color saturation; slightly prefer balanced brightness ~120.
	brightnessPenalty := math.Abs(m.meanLuma-120.0) * 0.25
	return m.stdLuma*2.2 + m.meanGrad*1.8 + m.meanSat*0.35 - brightnessPenalty
}

// ComputeDHash computes a 64-bit grayscale difference hash (8x8 horizontal luminance gradient)
// for fast, zero-dependency perceptual frame similarity checks.
func ComputeDHash(img image.Image) uint64 {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return 0
	}

	const (
		cols = 9
		rows = 8
	)
	var grid [rows][cols]float64
	for r := 0; r < rows; r++ {
		y0 := b.Min.Y + (r*h)/rows
		y1 := b.Min.Y + ((r+1)*h)/rows
		if y1 <= y0 {
			y1 = y0 + 1
		}
		ySteps := min(4, y1-y0)
		for c := 0; c < cols; c++ {
			x0 := b.Min.X + (c*w)/cols
			x1 := b.Min.X + ((c+1)*w)/cols
			if x1 <= x0 {
				x1 = x0 + 1
			}
			xSteps := min(4, x1-x0)

			var sum float64
			samples := 0
			for sy := 0; sy < ySteps; sy++ {
				y := y0 + ((sy*2+1)*(y1-y0))/(2*ySteps)
				if y >= b.Max.Y {
					y = b.Max.Y - 1
				}
				for sx := 0; sx < xSteps; sx++ {
					x := x0 + ((sx*2+1)*(x1-x0))/(2*xSteps)
					if x >= b.Max.X {
						x = b.Max.X - 1
					}
					cr, cg, cb, _ := img.At(x, y).RGBA()
					rf := float64(cr >> 8)
					gf := float64(cg >> 8)
					bf := float64(cb >> 8)
					sum += 0.299*rf + 0.587*gf + 0.114*bf
					samples++
				}
			}
			if samples > 0 {
				grid[r][c] = sum / float64(samples)
			}
		}
	}

	var hash uint64
	for r := 0; r < rows; r++ {
		for c := 0; c < cols-1; c++ {
			if grid[r][c] > grid[r][c+1] {
				hash |= 1 << uint(r*8+c)
			}
		}
	}
	return hash
}

// HammingDistance returns the number of differing bits between two 64-bit dHashes.
func HammingDistance(a, b uint64) int {
	return bits.OnesCount64(a ^ b)
}

// RenderCovers smart-crops img into Emby-ready 2:3 poster.jpg and optional 16:9 fanart.jpg JPEG bytes.
func RenderCovers(img image.Image, generateFanart bool) (posterJPEG, fanartJPEG []byte, err error) {
	posterJPEG, err = renderAspectJPEG(img, PosterMaxWidth, PosterMaxHeight, 0.42, 88)
	if err != nil {
		return nil, nil, fmt.Errorf("render poster: %w", err)
	}
	if generateFanart {
		fanartJPEG, err = renderAspectJPEG(img, FanartMaxWidth, FanartMaxHeight, 0.50, 86)
		if err != nil {
			return nil, nil, fmt.Errorf("render fanart: %w", err)
		}
	}
	return posterJPEG, fanartJPEG, nil
}

func renderAspectJPEG(img image.Image, maxW, maxH int, focusY float64, quality int) ([]byte, error) {
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil, errors.New("empty image bounds")
	}

	targetAspect := float64(maxW) / float64(maxH)
	srcAspect := float64(srcW) / float64(srcH)

	cropRect := b
	if srcAspect > targetAspect {
		// Source is wider than target aspect: crop horizontally around center.
		newW := max(1, int(math.Round(float64(srcH)*targetAspect)))
		if newW < srcW {
			dx := (srcW - newW) / 2
			cropRect = image.Rect(b.Min.X+dx, b.Min.Y, b.Min.X+dx+newW, b.Max.Y)
		}
	} else if srcAspect < targetAspect {
		// Source is taller than target aspect: crop vertically using focusY (0.42 favors upper subject).
		newH := max(1, int(math.Round(float64(srcW)/targetAspect)))
		if newH < srcH {
			maxOffset := srcH - newH
			dy := int(math.Round(float64(maxOffset) * focusY))
			if dy < 0 {
				dy = 0
			}
			if dy > maxOffset {
				dy = maxOffset
			}
			cropRect = image.Rect(b.Min.X, b.Min.Y+dy, b.Max.X, b.Min.Y+dy+newH)
		}
	}

	// Avoid excessive upscaling while preserving exact target aspect ratio.
	outW, outH := maxW, maxH
	cw := cropRect.Dx()
	if cw > 0 && cw < maxW {
		maxAllowedW := int(math.Round(float64(cw) * 1.25))
		if maxAllowedW < outW {
			outW = max(2, maxAllowedW)
			outH = max(2, int(math.Round(float64(outW)/targetAspect)))
		}
	}

	dst := image.NewRGBA(image.Rect(0, 0, outW, outH))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, cropRect, xdraw.Over, nil)

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
