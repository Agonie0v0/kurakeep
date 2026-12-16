package artwork

import (
	"errors"
	"fmt"
	"image"
	"math"
)

const (
	minAspect = 0.4
	maxAspect = 2.6
	minStdDev = 6.0 // 亮度标准差低于此值视为纯色/平坦图
)

// ValidateHDPoster 校验图片是否可作为 HD 海报：尺寸足够、非横幅/竖条、非纯色。
func ValidateHDPoster(img image.Image, minW, minH int) error {
	if img == nil {
		return errors.New("image is nil")
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return errors.New("image is empty")
	}
	if w < minW || h < minH {
		return fmt.Errorf("image too small: %dx%d < %dx%d", w, h, minW, minH)
	}
	ar := float64(w) / float64(h)
	if ar < minAspect || ar > maxAspect {
		return fmt.Errorf("image aspect %.2f out of range [%.1f, %.1f] (banner/strip)", ar, minAspect, maxAspect)
	}
	if sd := lumaStdDev(img); sd < minStdDev {
		return fmt.Errorf("image is flat/solid (luma stddev %.2f)", sd)
	}
	return nil
}

// lumaStdDev 在 64x64 网格上采样计算亮度标准差。
func lumaStdDev(img image.Image) float64 {
	b := img.Bounds()
	const n = 64
	var sum, sum2, cnt float64
	for j := 0; j < n; j++ {
		y := b.Min.Y + (j*b.Dy()+b.Dy()/2)/n
		for i := 0; i < n; i++ {
			x := b.Min.X + (i*b.Dx()+b.Dx()/2)/n
			l := luma8(img, x, y)
			sum += l
			sum2 += l * l
			cnt++
		}
	}
	mean := sum / cnt
	v := sum2/cnt - mean*mean
	if v < 0 {
		v = 0
	}
	return math.Sqrt(v)
}

// Candidate 是一个候选图片。Kind: poster|thumb|cover|fanart。
type Candidate struct {
	URL           string
	Width, Height int
	Kind          string
	IsHD          bool
}

func kindRank(k string) int {
	switch k {
	case "poster":
		return 3
	case "cover":
		return 2
	case "thumb":
		return 1
	}
	return 0
}

// SelectHDPoster 选出最合适的海报候选（返回下标）：
// 过滤尺寸未知或比例为横幅/竖条的候选；优先 IsHD，其次像素面积最大，再次 Kind 排名
// (poster > cover > thumb > fanart)，最后取靠前者。
func SelectHDPoster(cands []Candidate) (int, error) {
	best := -1
	for i, c := range cands {
		if c.Width <= 0 || c.Height <= 0 {
			continue
		}
		ar := float64(c.Width) / float64(c.Height)
		if ar < minAspect || ar > maxAspect {
			continue
		}
		if best < 0 || better(c, cands[best]) {
			best = i
		}
	}
	if best < 0 {
		return -1, errors.New("no suitable poster candidate")
	}
	return best, nil
}

func better(a, b Candidate) bool {
	if a.IsHD != b.IsHD {
		return a.IsHD
	}
	pa, pb := int64(a.Width)*int64(a.Height), int64(b.Width)*int64(b.Height)
	if pa != pb {
		return pa > pb
	}
	return kindRank(a.Kind) > kindRank(b.Kind)
}
