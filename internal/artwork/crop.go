package artwork

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
)

const (
	landscapeThreshold = 1.2
	frontCoverStart    = 0.475 // 横版 JAV 封面：右侧 ~52.5% 为封面正面
	maxManualCropSide  = 20000
)

func luma8(img image.Image, x, y int) float64 {
	r, g, b, _ := img.At(x, y).RGBA()
	return (0.299*float64(r>>8) + 0.587*float64(g>>8) + 0.114*float64(b>>8))
}

func isSkin(img image.Image, x, y int) bool {
	r, g, b, _ := img.At(x, y).RGBA()
	_, cb, cr := color.RGBToYCbCr(uint8(r>>8), uint8(g>>8), uint8(b>>8))
	return cb >= 77 && cb <= 127 && cr >= 133 && cr <= 173
}

// PosterCropRect 计算宽高比为 aspect (w/h) 的裁剪矩形（坐标与 img.Bounds() 同一坐标系）。
// 横版图 (w/h>1.2) 只取右侧封面正面区域；smart 时在垂直方向按肤色+边缘显著性选取偏移，
// 否则取偏上 1/4 位置。
func PosterCropRect(img image.Image, aspect float64, smart bool) image.Rectangle {
	b := img.Bounds()
	W, H := b.Dx(), b.Dy()
	if W <= 0 || H <= 0 || aspect <= 0 {
		return b
	}
	region := b
	if float64(W)/float64(H) > landscapeThreshold {
		x0 := b.Min.X + int(math.Round(frontCoverStart*float64(W)))
		region = image.Rect(x0, b.Min.Y, b.Max.X, b.Max.Y)
	}
	rw, rh := region.Dx(), region.Dy()
	var cw, ch int
	if float64(rw)/float64(rh) >= aspect {
		ch = rh
		cw = int(math.Round(float64(rh) * aspect))
	} else {
		cw = rw
		ch = int(math.Round(float64(rw) / aspect))
	}
	cw = clampInt(cw, 1, rw)
	ch = clampInt(ch, 1, rh)
	x := region.Min.X + (rw-cw)/2
	y := region.Min.Y
	if slack := rh - ch; slack > 0 {
		if smart {
			y += smartOffset(img, image.Rect(x, region.Min.Y, x+cw, region.Max.Y), ch)
		} else {
			y += slack / 4
		}
	}
	return image.Rect(x, y, x+cw, y+ch)
}

// smartOffset 在 area 内选择高度 ch 的窗口垂直偏移，使其覆盖最多的肤色/边缘显著性，
// 同分时偏向上方；无显著性则取上 1/3。
func smartOffset(img image.Image, area image.Rectangle, ch int) int {
	aw, ah := area.Dx(), area.Dy()
	slack := ah - ch
	if slack <= 0 {
		return 0
	}
	ystep := maxInt(1, ah/96)
	xstep := maxInt(1, aw/48)
	rows := (ah + ystep - 1) / ystep
	score := make([]float64, rows)
	for r := 0; r < rows; r++ {
		y := area.Min.Y + r*ystep
		y2 := minInt(y+ystep, area.Max.Y-1)
		for x := area.Min.X; x < area.Max.X; x += xstep {
			l := luma8(img, x, y)
			s := 0.0
			if isSkin(img, x, y) {
				s += 1
			}
			x2 := minInt(x+xstep, area.Max.X-1)
			s += 0.5 * (math.Abs(luma8(img, x2, y)-l) + math.Abs(luma8(img, x, y2)-l)) / 255
			score[r] += s
		}
	}
	prefix := make([]float64, rows+1)
	for i, s := range score {
		prefix[i+1] = prefix[i] + s
	}
	wn := maxInt(1, ch/ystep)
	kmax := slack / ystep
	bestK, bestV := 0, -1.0
	for k := 0; k <= kmax; k++ {
		lo, hi := minInt(k, rows), minInt(k+wn, rows)
		sum := prefix[hi] - prefix[lo]
		v := sum
		if kmax > 0 {
			v = sum * (1 - 0.1*float64(k)/float64(kmax)) // 轻微偏上
		}
		if v > bestV+1e-9 {
			bestK, bestV = k, v
		}
	}
	if bestV <= 0 {
		return slack / 3
	}
	return minInt(bestK*ystep, slack)
}

// SmartCropPoster 返回 2:3 的智能裁剪子图。
func SmartCropPoster(img image.Image) image.Image {
	return subImage(img, PosterCropRect(img, 2.0/3.0, true))
}

// ManualCrop 按相对图像左上角的坐标手动裁剪；越界部分会被截断到图像范围内，
// 完全在图像外或 w/h<=0 则报错。返回 RGBA 拷贝。
func ManualCrop(img image.Image, x, y, w, h int) (image.Image, error) {
	if img == nil {
		return nil, errors.New("image is nil")
	}
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("invalid crop size %dx%d", w, h)
	}
	if w > maxManualCropSide || h > maxManualCropSide {
		return nil, fmt.Errorf("crop size %dx%d exceeds limit %d", w, h, maxManualCropSide)
	}
	b := img.Bounds()
	r := image.Rect(b.Min.X+x, b.Min.Y+y, b.Min.X+x+w, b.Min.Y+y+h).Intersect(b)
	if r.Empty() {
		return nil, errors.New("crop region is outside the image")
	}
	dst := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(dst, dst.Bounds(), img, r.Min, draw.Src)
	return dst, nil
}

func subImage(img image.Image, r image.Rectangle) image.Image {
	if s, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	}); ok {
		return s.SubImage(r)
	}
	dst := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(dst, dst.Bounds(), img, r.Min, draw.Src)
	return dst
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
