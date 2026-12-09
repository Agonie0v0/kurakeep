package cleaner

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// QualityInfo captures video resolution, codec, bitrate, duration, tier, and provenance.
type QualityInfo struct {
	Width    int     `json:"width,omitempty"`
	Height   int     `json:"height,omitempty"`
	Codec    string  `json:"codec,omitempty"`
	Bitrate  int64   `json:"bitrate,omitempty"`
	Duration float64 `json:"duration,omitempty"`
	Tier     string  `json:"tier,omitempty"`
	Source   string  `json:"source,omitempty"`
}

var (
	qualityDimRe     = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])(\d{3,4})\s*[x×]\s*(\d{3,4})(?:$|[^0-9a-z])`)
	quality4KNumRe   = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])(?:(?:ai\s*)?4k|2160[pi])(?:$|[^a-z])`)
	qualityUHDRe     = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])uhd(?:$|[^0-9a-z])`)
	quality1080NumRe = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])1080[pi](?:$|[^a-z])`)
	qualityFHDRe     = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])fhd(?:$|[^0-9a-z])`)
	quality720NumRe  = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])720[pi](?:$|[^a-z])`)
	qualityHDRe      = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])hd(?:$|[^0-9a-z])`)
	qualitySDNumRe   = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])(?:540|480|360)[pi](?:$|[^a-z])`)
	qualitySDRe      = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])sd(?:$|[^0-9a-z])`)

	qualityAV1Re  = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])av1(?:$|[^0-9a-z])`)
	qualityHEVCRe = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])(?:hevc|h\.?265|x\.?265)(?:$|[^0-9a-z])`)
	qualityH264Re = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])(?:avc|h\.?264|x\.?264)(?:$|[^0-9a-z])`)
)

// TierFromHeight maps video height in pixels to a canonical quality tier label.
func TierFromHeight(height int) string {
	switch {
	case height >= 2160:
		return "4K"
	case height >= 1080:
		return "1080p"
	case height >= 720:
		return "720p"
	case height > 0:
		return "SD"
	default:
		return ""
	}
}

// QualityRank returns a comparable numeric rank for a quality tier.
func QualityRank(tier string) int {
	switch strings.ToUpper(strings.TrimSpace(tier)) {
	case "4K":
		return 4
	case "1080P":
		return 3
	case "720P":
		return 2
	case "SD":
		return 1
	default:
		return 0
	}
}

// ParseQualityFromNames extracts resolution tier, dimensions, and codec hints from
// one or more file/folder names with zero cloud/network calls.
func ParseQualityFromNames(names ...string) QualityInfo {
	var best QualityInfo
	bestPixels := 0

	upgradeTier := func(tier string) {
		if QualityRank(tier) > QualityRank(best.Tier) {
			best.Tier = tier
		}
	}

	for _, raw := range names {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		text := norm.NFKC.String(raw)

		// 1. Explicit WxH dimensions (e.g., 3840x2160, 1920x1080, 1080x1920)
		for _, m := range qualityDimRe.FindAllStringSubmatch(text, -1) {
			if len(m) < 3 {
				continue
			}
			w, err1 := strconv.Atoi(m[1])
			h, err2 := strconv.Atoi(m[2])
			if err1 != nil || err2 != nil {
				continue
			}
			if w < 240 || w > 8192 || h < 240 || h > 8192 {
				continue
			}
			pixels := w * h
			if pixels > bestPixels {
				bestPixels = pixels
				best.Width = w
				best.Height = h
			}
			upgradeTier(TierFromHeight(min(w, h)))
		}

		// 2. Resolution tier tokens
		if quality4KNumRe.MatchString(text) || qualityUHDRe.MatchString(text) {
			upgradeTier("4K")
		}
		if quality1080NumRe.MatchString(text) || qualityFHDRe.MatchString(text) {
			upgradeTier("1080p")
		}
		if quality720NumRe.MatchString(text) || qualityHDRe.MatchString(text) {
			upgradeTier("720p")
		}
		if qualitySDNumRe.MatchString(text) || qualitySDRe.MatchString(text) {
			upgradeTier("SD")
		}

		// 3. Video codecs
		if best.Codec == "" {
			switch {
			case qualityHEVCRe.MatchString(text):
				best.Codec = "hevc"
			case qualityAV1Re.MatchString(text):
				best.Codec = "av1"
			case qualityH264Re.MatchString(text):
				best.Codec = "h264"
			}
		}
	}

	if best.Tier != "" || best.Codec != "" || best.Width > 0 || best.Height > 0 {
		best.Source = "filename"
	}
	return best
}

// MarshalQualityJSON encodes q into compact JSON, or returns "" when empty.
func MarshalQualityJSON(q QualityInfo) string {
	if q == (QualityInfo{}) {
		return ""
	}
	b, err := json.Marshal(q)
	if err != nil {
		return ""
	}
	return string(b)
}

// UnmarshalQualityJSON decodes a QualityInfo JSON string, returning zero value on empty or invalid input.
func UnmarshalQualityJSON(raw string) QualityInfo {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return QualityInfo{}
	}
	var q QualityInfo
	if err := json.Unmarshal([]byte(trimmed), &q); err != nil {
		return QualityInfo{}
	}
	return q
}
