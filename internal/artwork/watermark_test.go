package artwork

import (
	"image"
	"image/color"
	"testing"
)

func regionChanged(a, b *image.RGBA, r image.Rectangle) int {
	n := 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				n++
			}
		}
	}
	return n
}

func TestApplyWatermarksCorners(t *testing.T) {
	const W, H = 600, 900
	src := solid(W, H, color.RGBA{128, 128, 128, 255})
	ref := solid(W, H, color.RGBA{128, 128, 128, 255})
	const rs = 130
	corners := map[string]struct{ near, far image.Rectangle }{
		"top_left":     {image.Rect(0, 0, rs, rs), image.Rect(W-rs, H-rs, W, H)},
		"top_right":    {image.Rect(W-rs, 0, W, rs), image.Rect(0, H-rs, rs, H)},
		"bottom_left":  {image.Rect(0, H-rs, rs, H), image.Rect(W-rs, 0, W, rs)},
		"bottom_right": {image.Rect(W-rs, H-rs, W, H), image.Rect(0, 0, rs, rs)},
	}
	for pos, c := range corners {
		for _, style := range []string{"pill", "ribbon", "minimal"} {
			out := ApplyWatermarks(src, []string{"4K", "HDR"}, pos, style)
			if out.Bounds().Dx() != W || out.Bounds().Dy() != H {
				t.Fatalf("%s/%s dims %v", pos, style, out.Bounds())
			}
			if n := regionChanged(out, ref, c.near); n < 100 {
				t.Errorf("%s/%s: near corner changed only %d px", pos, style, n)
			}
			if n := regionChanged(out, ref, c.far); n != 0 {
				t.Errorf("%s/%s: opposite corner changed %d px", pos, style, n)
			}
		}
	}
	if regionChanged(src, ref, src.Bounds()) != 0 {
		t.Error("input mutated")
	}
}

func TestApplyWatermarksEdgeCases(t *testing.T) {
	const W, H = 600, 900
	src := solid(W, H, color.RGBA{128, 128, 128, 255})
	ref := solid(W, H, color.RGBA{128, 128, 128, 255})
	// 空徽章 -> 原样拷贝
	out := ApplyWatermarks(src, nil, "top_left", "pill")
	if out == nil || regionChanged(out, ref, ref.Bounds()) != 0 || out.Pix[0] != 128 {
		t.Error("empty badges should copy")
	}
	// 未知位置 -> top_left；未知样式 -> pill
	a := ApplyWatermarks(src, []string{"4K"}, "nowhere", "weird")
	b := ApplyWatermarks(src, []string{"4K"}, "top_left", "pill")
	if regionChanged(a, b, a.Bounds()) != 0 {
		t.Error("unknown position/style should fall back to top_left/pill")
	}
	// 未知徽章：中性灰，仍有墨迹
	u := ApplyWatermarks(src, []string{"foo"}, "top_left", "pill")
	if regionChanged(u, ref, image.Rect(0, 0, 200, 100)) == 0 {
		t.Error("unknown badge should render")
	}
	// 右对齐：top_right 的徽章右边缘靠近右侧
	r := ApplyWatermarks(src, []string{"4K"}, "top_right", "pill")
	if regionChanged(r, ref, image.Rect(0, 0, W/2, 200)) != 0 {
		t.Error("top_right badge leaked into left half")
	}
	// 非零 Min 的输入、子图
	sub := src.SubImage(image.Rect(100, 100, 400, 400))
	so := ApplyWatermarks(sub, []string{"VR"}, "bottom_right", "minimal")
	if so.Bounds() != image.Rect(0, 0, 300, 300) {
		t.Errorf("sub bounds %v", so.Bounds())
	}
}

func TestStackingDirection(t *testing.T) {
	const W, H = 600, 900
	src := solid(W, H, color.RGBA{128, 128, 128, 255})
	ref := solid(W, H, color.RGBA{128, 128, 128, 255})
	one := ApplyWatermarks(src, []string{"4K"}, "top_left", "pill")
	two := ApplyWatermarks(src, []string{"4K", "HDR", "SUB"}, "top_left", "pill")
	// 堆叠：多徽章在更靠下的位置有额外墨迹
	band := image.Rect(0, 60, 200, 200)
	if regionChanged(one, ref, band) >= regionChanged(two, ref, band) {
		t.Error("expected stacked badges downward")
	}
	bot := ApplyWatermarks(src, []string{"4K", "HDR", "SUB"}, "bottom_left", "pill")
	if regionChanged(bot, ref, image.Rect(0, H-200, 200, H-60)) == 0 {
		t.Error("bottom stack should grow upward")
	}
}

func TestFontRendersBadgeNames(t *testing.T) {
	for _, name := range []string{"4K", "8K", "HDR", "VR", "SUB", "UC", "LEAK"} {
		text := sanitizeText(name)
		if len(text) != len(name) {
			t.Errorf("%s: unsupported glyph", name)
		}
		ink := 0
		for cy := 0; cy < glyphH; cy++ {
			for cx := 0; cx < textCols(text); cx++ {
				if textInk(text, cx, cy) {
					ink++
				}
			}
		}
		if ink == 0 {
			t.Errorf("%s: no ink", name)
		}
	}
	for r, g := range glyphs {
		for _, row := range g {
			if len(row) != glyphW {
				t.Errorf("glyph %q row %q has wrong width", r, row)
			}
		}
	}
	for r := 'A'; r <= 'Z'; r++ {
		if _, ok := glyphs[r]; !ok {
			t.Errorf("missing %q", r)
		}
	}
	for r := '0'; r <= '9'; r++ {
		if _, ok := glyphs[r]; !ok {
			t.Errorf("missing %q", r)
		}
	}
}

func TestWatermarkHyphenPosAndChineseBadges(t *testing.T) {
	const W, H = 600, 900
	src := solid(W, H, color.RGBA{128, 128, 128, 255})
	ref := solid(W, H, color.RGBA{128, 128, 128, 255})

	// Hyphenated position matches underscore position
	dash := ApplyWatermarks(src, []string{"4K"}, "top-right", "pill")
	under := ApplyWatermarks(src, []string{"4K"}, "top_right", "pill")
	if regionChanged(dash, under, dash.Bounds()) != 0 {
		t.Fatal("top-right should render identically to top_right")
	}

	// Chinese badge names map to SUB / UC / LEAK and draw pixels
	zh := ApplyWatermarks(src, []string{"中字", "无码", "破解"}, "bottom-right", "pill")
	ascii := ApplyWatermarks(src, []string{"SUB", "UC", "LEAK"}, "bottom_right", "pill")
	if regionChanged(zh, ref, image.Rect(W-250, H-300, W, H)) < 100 {
		t.Fatal("expected Chinese badge aliases to render visible watermark pixels")
	}
	if regionChanged(zh, ascii, zh.Bounds()) != 0 {
		t.Fatal("Chinese badge aliases should render identically to SUB/UC/LEAK")
	}
}

func TestApplyWatermarksCustomBadgeColors(t *testing.T) {
	const W, H = 600, 900
	src := solid(W, H, color.RGBA{128, 128, 128, 255})
	ref := solid(W, H, color.RGBA{128, 128, 128, 255})

	// Built-in LTX badge draws with emerald color distinct from unknown gray fallback.
	ltx := ApplyWatermarksWithColors(src, []string{"LTX"}, "top_right", "pill", nil)
	if regionChanged(ltx, ref, image.Rect(W-220, 0, W, 120)) < 100 {
		t.Fatal("expected LTX watermark pixels in top_right")
	}
	ltxExplicit := ApplyWatermarksWithColors(src, []string{"LTX"}, "top_right", "pill", map[string]string{"LTX": "#10B981"})
	if regionChanged(ltx, ltxExplicit, ltx.Bounds()) != 0 {
		t.Fatal("expected built-in LTX color to match #10B981")
	}

	// Custom hex color overrides default neutral gray for arbitrary custom labels.
	customColored := ApplyWatermarksWithColors(src, []string{"AI"}, "top_left", "pill", map[string]string{"AI": "#FF00AA"})
	customDefault := ApplyWatermarksWithColors(src, []string{"AI"}, "top_left", "pill", nil)
	if regionChanged(customColored, customDefault, image.Rect(0, 0, 220, 120)) < 100 {
		t.Fatal("expected custom hex color to render differently from default gray")
	}
}
