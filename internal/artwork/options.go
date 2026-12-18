// Package artwork 提供纯 Go（无 CGO、无外部字体）的媒体封面/缩略图/背景图处理能力：
// 智能 2:3 裁剪、HD 海报校验与挑选、徽章水印、带 SSRF 防护的下载。
package artwork

import "strings"

// Options 控制艺术图渲染；与配置包解耦，调用方自行映射。
type Options struct {
	PosterWidth, PosterHeight int // 默认 600x900
	ThumbWidth, ThumbHeight   int // 默认 1280x720
	FanartWidth, FanartHeight int // 默认 1280x720
	JPEGQuality               int // 默认 88
	SmartFaceCrop             bool
	Watermark                 bool
	WatermarkPosition         string            // top_left|top_right|bottom_left|bottom_right
	WatermarkStyle            string            // pill|ribbon|minimal
	Badges                    []string          // 4K 8K HDR VR SUB UC LEAK 或自定义徽章（如 LTX）
	BadgeColors               map[string]string // 可选：自定义徽章名 -> #RRGGBB
	PreferHD                  bool
	MinHDWidth, MinHDHeight   int // 默认 1000x600
	MaxExtraFanart            int
	MaxDownloadBytes          int64 // 默认 20 MiB
}

// 默认值。
const (
	defaultPosterW  = 600
	defaultPosterH  = 900
	defaultWideW    = 1280
	defaultWideH    = 720
	defaultQuality  = 88
	defaultMinHDW   = 1000
	defaultMinHDH   = 600
	defaultMaxBytes = 20 << 20
)

// 水印位置与样式常量。
const (
	PosTopLeft     = "top_left"
	PosTopRight    = "top_right"
	PosBottomLeft  = "bottom_left"
	PosBottomRight = "bottom_right"

	StylePill    = "pill"
	StyleRibbon  = "ribbon"
	StyleMinimal = "minimal"
)

// Normalize 返回填充默认值后的副本。
func (o Options) Normalize() Options {
	if o.PosterWidth <= 0 || o.PosterHeight <= 0 {
		o.PosterWidth, o.PosterHeight = defaultPosterW, defaultPosterH
	}
	if o.ThumbWidth <= 0 || o.ThumbHeight <= 0 {
		o.ThumbWidth, o.ThumbHeight = defaultWideW, defaultWideH
	}
	if o.FanartWidth <= 0 || o.FanartHeight <= 0 {
		o.FanartWidth, o.FanartHeight = defaultWideW, defaultWideH
	}
	if o.JPEGQuality < 1 || o.JPEGQuality > 100 {
		o.JPEGQuality = defaultQuality
	}
	o.WatermarkPosition = normalizePosition(o.WatermarkPosition)
	o.WatermarkStyle = normalizeStyle(o.WatermarkStyle)
	if o.MinHDWidth <= 0 {
		o.MinHDWidth = defaultMinHDW
	}
	if o.MinHDHeight <= 0 {
		o.MinHDHeight = defaultMinHDH
	}
	if o.MaxExtraFanart < 0 {
		o.MaxExtraFanart = 0
	}
	if o.MaxDownloadBytes <= 0 {
		o.MaxDownloadBytes = defaultMaxBytes
	}
	seen := map[string]bool{}
	var badges []string
	for _, b := range o.Badges {
		b = NormalizeBadge(b)
		if b == "" || seen[b] {
			continue
		}
		seen[b] = true
		badges = append(badges, b)
	}
	o.Badges = badges
	if len(o.BadgeColors) > 0 {
		colors := make(map[string]string, len(o.BadgeColors))
		for k, v := range o.BadgeColors {
			nk := NormalizeBadge(k)
			if nk != "" && strings.TrimSpace(v) != "" {
				colors[nk] = strings.TrimSpace(v)
			}
		}
		o.BadgeColors = colors
	}
	return o
}

// NormalizeBadge 将常见中文徽章或空白变体规范为点阵字体支持的 ASCII 徽章名。
func NormalizeBadge(b string) string {
	trimmed := strings.TrimSpace(b)
	switch trimmed {
	case "中字", "中文字幕", "字幕":
		return "SUB"
	case "无码", "無碼":
		return "UC"
	case "破解", "流出":
		return "LEAK"
	}
	return strings.ToUpper(trimmed)
}

func normalizePosition(p string) string {
	p = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(p)), "-", "_")
	switch p {
	case PosTopLeft, PosTopRight, PosBottomLeft, PosBottomRight:
		return p
	}
	return PosTopLeft
}

func normalizeStyle(s string) string {
	switch s = strings.ToLower(strings.TrimSpace(s)); s {
	case StylePill, StyleRibbon, StyleMinimal:
		return s
	}
	return StylePill
}
