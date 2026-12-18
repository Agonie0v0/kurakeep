package artwork

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"strconv"
	"strings"
)

type badge struct {
	text []rune
	col  color.RGBA
}

var badgeColors = map[string]color.RGBA{
	"4K":   {230, 168, 23, 255},
	"8K":   {240, 110, 20, 255},
	"HDR":  {130, 70, 200, 255},
	"VR":   {0, 150, 150, 255},
	"SUB":  {40, 110, 220, 255},
	"UC":   {210, 40, 40, 255},
	"LEAK": {200, 30, 150, 255},
	"LTX":  {16, 185, 129, 255},
}

var neutralGray = color.RGBA{110, 110, 110, 255}

func parseHexColor(raw string) (color.RGBA, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return color.RGBA{}, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return color.RGBA{}, false
	}
	return color.RGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 255}, true
}

func parseBadges(names []string, customColors map[string]string) []badge {
	var out []badge
	for _, n := range names {
		n = NormalizeBadge(n)
		t := sanitizeText(n)
		if len(t) == 0 {
			continue
		}
		var col color.RGBA
		var ok bool
		if len(customColors) > 0 {
			if raw, exists := customColors[n]; exists {
				col, ok = parseHexColor(raw)
			}
		}
		if !ok {
			col, ok = badgeColors[n]
		}
		if !ok {
			col = neutralGray
		}
		out = append(out, badge{text: t, col: col})
	}
	return out
}

// ApplyWatermarks 在 img 的指定角落绘制徽章，返回 RGBA 拷贝，不修改输入。
// position: top_left|top_right|bottom_left|bottom_right（未知视为 top_left）；
// style: pill|ribbon|minimal（未知视为 pill）。多个徽章沿竖直边从该角落堆叠。
func ApplyWatermarks(img image.Image, badges []string, position, style string) *image.RGBA {
	return ApplyWatermarksWithColors(img, badges, position, style, nil)
}

// ApplyWatermarksWithColors 支持通过 customColors（徽章名 -> #RRGGBB）覆盖徽章配色。
func ApplyWatermarksWithColors(img image.Image, badges []string, position, style string, customColors map[string]string) *image.RGBA {
	b := img.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	specs := parseBadges(badges, customColors)
	if len(specs) == 0 || dst.Bounds().Empty() {
		return dst
	}
	pos, st := normalizePosition(position), normalizeStyle(style)
	W, H := dst.Bounds().Dx(), dst.Bounds().Dy()
	// 像素缩放系数：随图宽增长（5x7 字体，每像素放大 s 倍）。
	s := maxInt(2, W/150)
	right := pos == PosTopRight || pos == PosBottomRight
	bottom := pos == PosBottomLeft || pos == PosBottomRight

	if st == StyleRibbon {
		var parts []string
		for _, sp := range specs {
			parts = append(parts, string(sp.text))
		}
		drawRibbon(dst, sanitizeText(strings.Join(parts, " ")), specs[0].col, right, bottom, s)
		return dst
	}

	margin := maxInt(W/50, 4)
	gap := maxInt(margin/2, 2)
	padX, padY := 2*s, s*3/2
	bh := glyphH*s + 2*padY
	for i, sp := range specs {
		bw := textCols(sp.text)*s + 2*padX
		x := margin
		if right {
			x = W - margin - bw
		}
		y := margin + i*(bh+gap)
		if bottom {
			y = H - margin - bh - i*(bh+gap)
		}
		if y < 0 || y+bh > H || x < 0 {
			break
		}
		if st == StylePill {
			fillRoundRect(dst, x, y, bw, bh, float64(bh)/2, sp.col, 0.93)
			drawText(dst, sp.text, x+padX, y+padY, s, color.RGBA{255, 255, 255, 255})
		} else {
			fillRoundRect(dst, x, y, bw, bh, float64(bh)/4, color.RGBA{0, 0, 0, 255}, 0.6)
			tc := sp.col
			if tc == neutralGray {
				tc = color.RGBA{210, 210, 210, 255}
			}
			drawText(dst, sp.text, x+padX, y+padY, s, tc)
		}
	}
	return dst
}

func blendPixel(dst *image.RGBA, x, y int, c color.RGBA, a float64) {
	if a <= 0 || !image.Pt(x, y).In(dst.Rect) {
		return
	}
	if a > 1 {
		a = 1
	}
	i := dst.PixOffset(x, y)
	p := dst.Pix[i : i+4 : i+4]
	p[0] = uint8(float64(p[0])*(1-a) + float64(c.R)*a + 0.5)
	p[1] = uint8(float64(p[1])*(1-a) + float64(c.G)*a + 0.5)
	p[2] = uint8(float64(p[2])*(1-a) + float64(c.B)*a + 0.5)
	p[3] = 255
}

// fillRoundRect 以逐像素距离覆盖率绘制抗锯齿圆角矩形。
func fillRoundRect(dst *image.RGBA, x, y, w, h int, radius float64, c color.RGBA, alpha float64) {
	hx, hy := float64(w)/2, float64(h)/2
	for py := 0; py < h; py++ {
		for px := 0; px < w; px++ {
			qx := math.Abs(float64(px)+0.5-hx) - (hx - radius)
			qy := math.Abs(float64(py)+0.5-hy) - (hy - radius)
			d := math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - radius
			cov := math.Min(math.Max(0.5-d, 0), 1)
			blendPixel(dst, x+px, y+py, c, alpha*cov)
		}
	}
}

// drawText 在 (x, y) 处绘制不透明点阵文本，s 为放大倍数。
func drawText(dst *image.RGBA, text []rune, x, y, s int, c color.RGBA) {
	for cy := 0; cy < glyphH; cy++ {
		for cx := 0; cx < textCols(text); cx++ {
			if !textInk(text, cx, cy) {
				continue
			}
			for dy := 0; dy < s; dy++ {
				for dx := 0; dx < s; dx++ {
					blendPixel(dst, x+cx*s+dx, y+cy*s+dy, c, 1)
				}
			}
		}
	}
}

// drawRibbon 绘制横跨所选角落的 45° 斜带，文字沿斜带方向旋转。
func drawRibbon(dst *image.RGBA, text []rune, col color.RGBA, right, bottom bool, s int) {
	W, H := dst.Bounds().Dx(), dst.Bounds().Dy()
	textW, textH := textCols(text)*s, glyphH*s
	padY := s * 3 / 2
	bw := float64(textH + 2*padY)
	c := (float64(textW) + float64(4*s)) / math.Sqrt2 // 斜带外边缘到角落的 u+v 距离
	if lim := 0.45 * float64(minInt(W, H)); c > lim {
		c = lim
	}
	k0 := c + bw/2
	// 文字方向：top_left/bottom_right 为 -45°，其余为 +45°。
	theta := math.Pi / 4
	if right == bottom {
		theta = -math.Pi / 4
	}
	ex := [2]float64{math.Cos(theta), math.Sin(theta)}
	ey := [2]float64{-math.Sin(theta), math.Cos(theta)}
	cx, cy := k0/2, k0/2
	if right {
		cx = float64(W) - cx
	}
	if bottom {
		cy = float64(H) - cy
	}
	limit := int(c+bw) + 2
	for v := 0; v < limit && v < H; v++ {
		for u := 0; u < limit && u < W; u++ {
			sum := float64(u + v + 1)
			cov := math.Min(math.Max((sum-c)/math.Sqrt2+0.5, 0), 1) * math.Min(math.Max((c+bw-sum)/math.Sqrt2+0.5, 0), 1)
			if cov <= 0 {
				continue
			}
			px, py := u, v
			if right {
				px = W - 1 - u
			}
			if bottom {
				py = H - 1 - v
			}
			blendPixel(dst, px, py, col, 0.95*cov)
			rx, ry := float64(px)+0.5-cx, float64(py)+0.5-cy
			tx := rx*ex[0] + ry*ex[1] + float64(textW)/2
			ty := rx*ey[0] + ry*ey[1] + float64(textH)/2
			if tx >= 0 && ty >= 0 && textInk(text, int(tx)/s, int(ty)/s) {
				blendPixel(dst, px, py, color.RGBA{255, 255, 255, 255}, cov)
			}
		}
	}
}
