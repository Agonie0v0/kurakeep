package artwork

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"

	xdraw "golang.org/x/image/draw"
)

const maxUpscale = 1.25

// Rendered 是渲染结果（均为 JPEG 字节）。
type Rendered struct {
	PosterJPEG, ThumbJPEG, FanartJPEG []byte
}

// RenderArtwork 生成 poster/thumb/fanart。posterSrc 与 fanartSrc 互为回退，两者皆 nil 报错。
func RenderArtwork(posterSrc, fanartSrc image.Image, opts Options) (*Rendered, error) {
	if posterSrc == nil && fanartSrc == nil {
		return nil, errors.New("artwork: no source image")
	}
	opts = opts.Normalize()
	if posterSrc == nil {
		posterSrc = fanartSrc
	}
	if fanartSrc == nil {
		fanartSrc = posterSrc
	}
	wm := opts.Watermark && len(opts.Badges) > 0

	// poster
	pr := PosterCropRect(posterSrc, float64(opts.PosterWidth)/float64(opts.PosterHeight), opts.SmartFaceCrop)
	poster := scaleCrop(posterSrc, pr, opts.PosterWidth, opts.PosterHeight)
	if wm {
		poster = ApplyWatermarksWithColors(poster, opts.Badges, opts.WatermarkPosition, opts.WatermarkStyle, opts.BadgeColors)
	}
	// thumb / fanart
	thumb := scaleCrop(fanartSrc, coverRect(fanartSrc.Bounds(), opts.ThumbWidth, opts.ThumbHeight), opts.ThumbWidth, opts.ThumbHeight)
	if wm {
		thumb = ApplyWatermarksWithColors(thumb, opts.Badges, opts.WatermarkPosition, opts.WatermarkStyle, opts.BadgeColors)
	}
	fanart := scaleCrop(fanartSrc, coverRect(fanartSrc.Bounds(), opts.FanartWidth, opts.FanartHeight), opts.FanartWidth, opts.FanartHeight)

	out := &Rendered{}
	var err error
	if out.PosterJPEG, err = encodeJPEG(poster, opts.JPEGQuality); err != nil {
		return nil, err
	}
	if out.ThumbJPEG, err = encodeJPEG(thumb, opts.JPEGQuality); err != nil {
		return nil, err
	}
	if out.FanartJPEG, err = encodeJPEG(fanart, opts.JPEGQuality); err != nil {
		return nil, err
	}
	return out, nil
}

// coverRect 返回 b 内宽高比为 tw:th 的居中（略偏上）"cover" 裁剪矩形。
func coverRect(b image.Rectangle, tw, th int) image.Rectangle {
	W, H := b.Dx(), b.Dy()
	target := float64(tw) / float64(th)
	cw, ch := W, H
	if float64(W)/float64(H) > target {
		cw = int(math.Round(float64(H) * target))
	} else {
		ch = int(math.Round(float64(W) / target))
	}
	cw, ch = clampInt(cw, 1, W), clampInt(ch, 1, H)
	x := b.Min.X + (W-cw)/2
	y := b.Min.Y + int(float64(H-ch)*0.4)
	return image.Rect(x, y, x+cw, y+ch)
}

// scaleCrop 将 src 的 r 区域缩放到比例精确为 tw:th 的 RGBA（放大倍数不超过 1.25，
// 因此可能小于目标尺寸，但比例保持精确）。
func scaleCrop(src image.Image, r image.Rectangle, tw, th int) *image.RGBA {
	ow, oh := outputSize(r.Dx(), r.Dy(), tw, th)
	dst := image.NewRGBA(image.Rect(0, 0, ow, oh))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, r, xdraw.Over, nil)
	return dst
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// outputSize 计算与 tw:th 比例精确一致、放大不超过 1.25 倍的输出尺寸。
func outputSize(cw, ch, tw, th int) (int, int) {
	g := gcd(tw, th)
	uw, uh := tw/g, th/g
	k := tw / uw // 目标全尺寸对应的倍数
	if kc := int(math.Floor(math.Min(float64(cw)*maxUpscale/float64(uw), float64(ch)*maxUpscale/float64(uh)))); kc < k {
		k = kc
	}
	if k < 1 {
		k = 1
	}
	return k * uw, k * uh
}

func encodeJPEG(img image.Image, q int) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: q}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
