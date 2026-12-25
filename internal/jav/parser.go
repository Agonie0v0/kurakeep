package jav

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"golang.org/x/text/unicode/norm"
)

// ParseResult describes the parsed JAV number, tags, part index, and confidence.
type ParseResult struct {
	IsJAV          bool     `json:"is_jav"`
	Number         string   `json:"number"`
	OriginalNumber string   `json:"original_number"`
	QueryAliases   []string `json:"query_aliases,omitempty"`
	RawMatch       string   `json:"raw_match"`
	HasChineseSub  bool     `json:"has_chinese_sub"`
	IsUncensored   bool     `json:"is_uncensored"`
	ResolutionTag  string   `json:"resolution_tag,omitempty"`
	CustomSuffixes []string `json:"custom_suffixes,omitempty"`
	IsVR           bool     `json:"is_vr"`
	IsHDR          bool     `json:"is_hdr"`
	Suffix         string   `json:"suffix"`
	Part           int      `json:"part"`
	PartLabel      string   `json:"part_label"`
	Confidence     string   `json:"confidence"`
}

// WorkFile represents a classified file inside a WorkGroup.
type WorkFile struct {
	Path         string       `json:"path"`
	Name         string       `json:"name"`
	Kind         string       `json:"kind"` // video | subtitle | other
	Part         int          `json:"part"`
	Parsed       ParseResult  `json:"parsed"`
	SubtitleInfo SubtitleInfo `json:"subtitle_info,omitempty"`
}

// WorkGroup groups multi-work directory files (videos, parts, subtitles, sidecars) by work identity.
type WorkGroup struct {
	WorkKey   string      `json:"work_key"`
	Number    string      `json:"number"`
	IsJAV     bool        `json:"is_jav"`
	Parsed    ParseResult `json:"parsed"`
	Videos    []WorkFile  `json:"videos"`
	Subtitles []WorkFile  `json:"subtitles"`
	Others    []WorkFile  `json:"others,omitempty"`
}

// SubtitleInfo describes a subtitle file's extension match, language suffix, and part index.
type SubtitleInfo struct {
	IsSub      bool   `json:"is_sub"`
	LangSuffix string `json:"lang_suffix"`
	Part       int    `json:"part"`
}

var knownStripExts = map[string]struct{}{
	".mp4": {}, ".mkv": {}, ".avi": {}, ".mov": {}, ".wmv": {},
	".ts": {}, ".m2ts": {}, ".flv": {}, ".webm": {}, ".rmvb": {},
	".mpg": {}, ".mpeg": {}, ".m4v": {}, ".3gp": {},
	".srt": {}, ".ass": {}, ".ssa": {}, ".vtt": {}, ".sub": {}, ".idx": {},
	".nfo": {}, ".jpg": {}, ".jpeg": {}, ".png": {}, ".webp": {}, ".gif": {},
	".iso": {}, ".rar": {}, ".zip": {}, ".7z": {}, ".torrent": {}, ".strm": {},
	".txt": {}, ".url": {}, ".html": {}, ".htm": {},
}

var subtitleExts = map[string]struct{}{
	".srt": {}, ".ass": {}, ".ssa": {}, ".vtt": {}, ".sub": {}, ".idx": {},
}

var videoExts = map[string]struct{}{
	".mp4": {}, ".mkv": {}, ".avi": {}, ".mov": {}, ".wmv": {},
	".ts": {}, ".m2ts": {}, ".flv": {}, ".webm": {}, ".rmvb": {},
	".mpg": {}, ".mpeg": {}, ".m4v": {}, ".3gp": {}, ".strm": {},
}

var defaultJavCfg = config.DefaultConfig().Jav

// Delimiter class used around tokens (RE2 \b treats '_' as a word char, so we use explicit delimiters).
const sep = `[\s._\-\[\]()【】（）{}「」『』@,/\\|+~～!！?？]`

var (
	urlRe           = regexp.MustCompile(`(?i)https?://[^\s\]\)】）}]+`)
	domainAtRe      = regexp.MustCompile(`(?i)(?:^|` + sep + `)(?:https?://)?(?:www\.)?[a-z0-9][a-z0-9.\-]{0,40}\.[a-z]{2,10}\s*@`)
	domainGeneralRe = regexp.MustCompile(`(?i)(?:^|` + sep + `)(?:www\.[a-z0-9][a-z0-9\-]{0,30}\.[a-z]{2,10}|[a-z0-9][a-z0-9\-]{0,30}\.(?:com|net|cc|tv|org|io|vip|xyz|top|info|club|site|one|app|live|biz|pro|la|to|ws|pw|gg|sx|fm|bz|si|me|im|su|fun|icu|cyou|shop|work|link|online|space|world|tech|pub|moe|ac|sh))(?:/[^\s\]\)】）}]*)?(?:$|` + sep + `)`)

	// Tech tokens & dimensions stripped so codes like H264 / X265 / 1080p never look like JAV numbers.
	techTokenRe = regexp.MustCompile(`(?i)(^|` + sep + `)(?:480[pi]|720[pi]|1080[pi]|2160[pi]|4320[pi]|4k|2k|8k|60fps|30fps|120fps|[xh]\.?26[45]|hevc|avc|aac|ac3|dts|flac|fhd|uhd|hdr10?|dvdrip|bdrip|webrip|web-?dl|bluray|hdtv|hdrip|10bit|8bit|remux|mp4|mkv|avi|mov|wmv|flv|s\d{1,2}e\d{1,4}|\d{3,4}x\d{3,4})($|` + sep + `)`)

	// Resolution / VR / HDR tag detection (evaluated before techTokenRe strips tokens).
	resTokenRe = regexp.MustCompile(`(?i)(?:^|` + sep + `)(8k|4320[pi]|4k|2160[pi]|uhd|2k|1440[pi]|1080[pi]|fhd|720[pi]|480[pi])(?:$|` + sep + `|\d+fps)`)
	hdrTokenRe = regexp.MustCompile(`(?i)(?:^|` + sep + `)(?:hdr10\+?|hdr|dolby[-_. ]?vision|dovi)(?:$|` + sep + `)`)
	vrTokenRe  = regexp.MustCompile(`(?i)(?:^|` + sep + `)(?:3d[-_. ]?vr|vr[-_. ]?3d|vr[-_. ]?180|vr[-_. ]?360|180x180|3d[-_. ]?sbs|lr180|sbs|oculus|vr版?)(?:$|` + sep + `)`)

	// Full dates (YYYY-MM-DD / YYYY.MM.DD / YYYYMMDD / YYYY年MM月DD日) masked before standard matching.
	fullDateSepRe     = regexp.MustCompile(`(?:^|[^0-9])((?:19|20)\d{2})[-_./年](0?[1-9]|1[0-2])[-_./月](0?[1-9]|[12]\d|3[01])日?(?:$|[^0-9])`)
	fullDateCompactRe = regexp.MustCompile(`(?:^|[^0-9])((?:19|20)\d{2})(0[1-9]|1[0-2])(0[1-9]|[12]\d|3[01])(?:$|[^0-9])`)

	// Number tier regexes.
	fc2Re                = regexp.MustCompile(`(?i)(?:^|` + sep + `)FC2[-_ ]?(?:PPV[-_ ]?)?(\d{5,7})([CcUu]?)(?:$|` + sep + `)`)
	heyzoRe              = regexp.MustCompile(`(?i)(?:^|` + sep + `)(HEYZO)[-_ ]?(\d{3,4})([CcUu]?)(?:$|` + sep + `)`)
	tokyoHotHintRe       = regexp.MustCompile(`(?i)(?:^|` + sep + `)tokyo[-_ ]?hot(?:$|` + sep + `)`)
	tokyoHotCodeRe       = regexp.MustCompile(`(?i)(?:^|` + sep + `)([nk]\d{3,5})([CcUu]?)(?:$|` + sep + `)`)
	bareTokyoHotRe       = regexp.MustCompile(`(?i)(?:^|` + sep + `)(n\d{4})([CcUu]?)(?:$|` + sep + `)`)
	uncensoredAttachedRe = regexp.MustCompile(`(?i)(?:^|` + sep + `)(?:1pondo|carib(?:beancom)?|10musume|pacopacomama)[-_ ]?(\d{6}[-_]\d{2,3})([CcUu]?)(?:$|` + sep + `)`)
	uncensoredHintRe     = regexp.MustCompile(`(?i)(?:^|` + sep + `)(?:1pondo|carib(?:beancom)?|10musume|pacopacomama)(?:$|` + sep + `)`)
	uncensoredCodeRe     = regexp.MustCompile(`(?:^|` + sep + `)(\d{6}[-_]\d{2,3})([CcUu]?)(?:$|` + sep + `)`)
	bareUncensoredRe     = regexp.MustCompile(`(?:^|` + sep + `)(\d{6}[-_]\d{3})([CcUu]?)(?:$|` + sep + `)`)
	amateurRe            = regexp.MustCompile(`(?i)(?:^|` + sep + `)(\d{3}[A-Za-z]{3,5})([-_ ]?)(\d{3,5})([CcUu]?)(?:$|` + sep + `)`)
	t28Re                = regexp.MustCompile(`(?i)(?:^|` + sep + `)(T28)[-_ ]?(\d{3,4})([CcUu]?)(?:$|` + sep + `)`)
	s2mbdRe              = regexp.MustCompile(`(?i)(?:^|` + sep + `)(S2MBD)[-_ ]?(\d{3,4})([CcUu]?)(?:$|` + sep + `)`)
	mkdSRe               = regexp.MustCompile(`(?i)(?:^|` + sep + `)(MKD)[-_ ]?(S\d{2,3})([CcUu]?)(?:$|` + sep + `)`)
	mkyRe                = regexp.MustCompile(`(?i)(?:^|` + sep + `)(MKY)[-_ ]?([A-Za-z]{2})[-_ ]?(\d{3})([CcUu]?)(?:$|` + sep + `)`)
	standardRe           = regexp.MustCompile(`(?:^|` + sep + `)(([A-Za-z]{2,6})([-_ ]?)(\d{3,5})([A-Za-z]?))(?:$|` + sep + `)`)
	standardTwoDigitRe   = regexp.MustCompile(`(?:^|` + sep + `)(([A-Za-z]{2,6})([-_])(\d{2})([A-Za-z]?))(?:$|` + sep + `)`)

	// Subtitle / uncensored markers.
	chSubDashRe         = regexp.MustCompile(`(?i)(?:[-_.(\[【（]C)(?:$|` + sep + `)`)
	chSubWordRe         = regexp.MustCompile(`(?i)(?:^|` + sep + `|[0-9])(CHS|CHT|CH)(?:$|` + sep + `)`)
	chSubCJKRe          = regexp.MustCompile(`中字|中文|字幕`)
	uncensoredChineseRe = regexp.MustCompile(`(?i)(?:[-_\s.\[\](【（]|[0-9])(?:UC|CU)(?:$|` + sep + `)`)
	uncensoredOnlyRe    = regexp.MustCompile(`(?i)[-_\[【(（]U(?:$|` + sep + `)`)
	uncensoredWordRe    = regexp.MustCompile(`(?i)(?:^|` + sep + `)(?:UNCENSORED|LEAK)(?:$|` + sep + `)|无码|無碼|破解|流出`)

	// Part markers.
	cdPartRe        = regexp.MustCompile(`(?i)(?:^|` + sep + `)(?:CD|Part|Disc)[-_ ]?(\d{1,2})(?:$|` + sep + `)`)
	numericSerialRe = regexp.MustCompile(`(?i)^(?:p[-_ ]?)?(\d{1,2})$`)
	trailingABDCRe  = regexp.MustCompile(`(?i)[-_]([ABD])[-_]C$`)
	trailingADRe    = regexp.MustCompile(`(?i)[-_]([A-D])$`)

	// Trailing tag stripping on candidate string for number detection (e.g. SSIS-001UC / SSIS-001CH).
	attachedTagRe = regexp.MustCompile(`(?i)([0-9])(CHS|CHT|CH|UC|CU)(?:$|` + sep + `)`)
)

var standardPrefixBlacklist = map[string]bool{
	"MP": true, "MKV": true, "AVI": true, "MOV": true, "WMV": true, "FLV": true,
	"RMVB": true, "MPG": true, "MPEG": true, "WEBM": true, "TS": true,
	"SRT": true, "ASS": true, "SSA": true, "VTT": true,
	"H": true, "X": true, "HEVC": true, "AVC": true, "AAC": true, "DTS": true,
	"AC": true, "FLAC": true,
	"FHD": true, "UHD": true, "HDR": true, "HD": true, "SD": true,
	"ISO": true, "USB": true, "VPN": true, "IPV": true, "WIN": true, "OS": true,
	"CD": true, "PART": true, "DISC": true, "EP": true, "CH": true, "SP": true,
	"VOL": true, "NO": true, "NUM": true, "VER": true, "REV": true,
	"DVDRIP": true, "BDRIP": true, "WEBRIP": true, "WEBDL": true, "BLURAY": true,
	"HDTV": true, "HDRIP": true, "CAM": true,
	"HTTP": true, "HTTPS": true, "WWW": true, "FTP": true, "COM": true, "NET": true,
	"ORG": true, "VIP": true, "TOP": true, "XYZ": true,
	"FPS": true, "BIT": true, "RGB": true, "YUV": true, "IMG": true, "VID": true,
	"DSC": true, "REC": true, "DCIM": true, "PIC": true, "RAW": true,
	"RMB": true, "USD": true, "QQ": true, "VX": true, "WX": true, "SVIP": true,
	"APP": true, "APK": true, "EXE": true, "ZIP": true, "RAR": true,
	"SHA": true, "MD": true, "CRC": true, "UTF": true, "GBK": true, "ASCII": true,
	"JSON": true, "HTML": true, "XML": true, "SQL": true, "API": true,
	"CCTV": true, "BTV": true, "CNTV": true, "VLOG": true, "LIVE": true, "SHOW": true,
}

var standardTokenBlacklist = map[string]bool{
	"MP4": true, "MKV": true, "AVI": true, "MOV": true, "WMV": true, "FLV": true,
	"H264": true, "H265": true, "X264": true, "X265": true, "AAC": true, "DTS": true,
	"FHD": true, "UHD": true, "HDR": true, "ISO": true, "USB": true, "VPN": true,
	"IPV4": true, "IPV6": true, "WIN10": true, "WIN11": true,
	"CD1": true, "CD2": true, "PART1": true, "EP01": true, "DVDRIP": true, "BDRIP": true,
}

func stripKnownExt(name string) (stem string, ext string) {
	trimmed := strings.TrimSpace(name)
	idx := strings.LastIndex(trimmed, ".")
	if idx > 0 {
		candidate := strings.ToLower(trimmed[idx:])
		if _, ok := knownStripExts[candidate]; ok {
			return trimmed[:idx], candidate
		}
	}
	return trimmed, ""
}

// preprocessWithoutTech strips known file extensions, normalizes Unicode NFKC, and removes URLs/domains.
func preprocessWithoutTech(raw string) string {
	s, ext := stripKnownExt(raw)
	s = norm.NFKC.String(s)

	// If subtitle language tag immediately precedes stripped subtitle extension (e.g. "SSIS-001.zh.srt" -> "SSIS-001.zh"),
	// strip trailing known lang tag so it doesn't interfere with matching.
	if ext != "" {
		if _, isSub := subtitleExts[ext]; isSub {
			if idx := strings.LastIndex(s, "."); idx > 0 {
				if normalizeLangTag(s[idx+1:]) != "" {
					s = s[:idx]
				}
			}
		}
	}

	s = urlRe.ReplaceAllString(s, " ")
	for i := 0; i < 4; i++ {
		next := domainAtRe.ReplaceAllString(s, " ")
		next = domainGeneralRe.ReplaceAllString(next, " ")
		if next == s {
			break
		}
		s = next
	}
	return strings.TrimSpace(s)
}

// preprocess strips known file extensions, normalizes Unicode NFKC, removes domains/URLs and tech tokens.
func preprocess(raw string) string {
	s := preprocessWithoutTech(raw)
	for i := 0; i < 6; i++ {
		next := techTokenRe.ReplaceAllString(s, "$1 $2")
		if next == s {
			break
		}
		s = next
	}
	return strings.TrimSpace(s)
}

func resolutionRank(tag string) int {
	switch strings.ToUpper(tag) {
	case "8K":
		return 6
	case "4K":
		return 5
	case "2K":
		return 4
	case "1080P":
		return 3
	case "720P":
		return 2
	case "480P":
		return 1
	default:
		return 0
	}
}

func extractMediaTechFlags(withoutTech string) (resTag string, isVR, isHDR bool) {
	for _, m := range resTokenRe.FindAllStringSubmatch(withoutTech, -1) {
		if len(m) < 2 {
			continue
		}
		var cand string
		switch strings.ToLower(m[1]) {
		case "8k", "4320p", "4320i":
			cand = "8K"
		case "4k", "2160p", "2160i", "uhd":
			cand = "4K"
		case "2k", "1440p", "1440i":
			cand = "2K"
		case "1080p", "1080i", "fhd":
			cand = "1080P"
		case "720p", "720i":
			cand = "720P"
		case "480p", "480i":
			cand = "480P"
		}
		if resolutionRank(cand) > resolutionRank(resTag) {
			resTag = cand
		}
	}
	isHDR = hdrTokenRe.MatchString(withoutTech)
	isVR = vrTokenRe.MatchString(withoutTech)
	return resTag, isVR, isHDR
}

func maskDates(s string) string {
	for i := 0; i < 4; i++ {
		next := fullDateSepRe.ReplaceAllStringFunc(s, func(m string) string {
			var b strings.Builder
			if r := []rune(m); len(r) > 0 && !unicode.IsDigit(r[0]) {
				b.WriteRune(r[0])
			}
			b.WriteByte(' ')
			if r := []rune(m); len(r) > 1 && !unicode.IsDigit(r[len(r)-1]) {
				b.WriteRune(r[len(r)-1])
			}
			return b.String()
		})
		next = fullDateCompactRe.ReplaceAllStringFunc(next, func(m string) string {
			var b strings.Builder
			if r := []rune(m); len(r) > 0 && !unicode.IsDigit(r[0]) {
				b.WriteRune(r[0])
			}
			b.WriteByte(' ')
			if r := []rune(m); len(r) > 1 && !unicode.IsDigit(r[len(r)-1]) {
				b.WriteRune(r[len(r)-1])
			}
			return b.String()
		})
		if next == s {
			break
		}
		s = next
	}
	return s
}

func validMMDDYY(d6 string) bool {
	if len(d6) != 6 {
		return false
	}
	mm, err1 := strconv.Atoi(d6[:2])
	dd, err2 := strconv.Atoi(d6[2:4])
	if err1 != nil || err2 != nil {
		return false
	}
	return mm >= 1 && mm <= 12 && dd >= 1 && dd <= 31
}

// extractPartFromPreprocessed extracts single-file part markers and returns (part, hasExplicitPart, trailingLetter).
// In single-file mode without folder context, trailing -C/_C is treated as Chinese subtitle, not part 3.
func extractPartFromPreprocessed(cleaned string) (part int, hasExplicit bool, trailingLetter string) {
	if m := cdPartRe.FindStringSubmatch(cleaned); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return n, true, ""
		}
	}
	trimmed := strings.TrimRight(cleaned, " .-_")
	// Handle pattern like "SSIS-001-A-C" where -C is Chinese sub following -A/-B/-D part.
	if m := trailingABDCRe.FindStringSubmatch(trimmed); len(m) == 2 {
		letter := strings.ToUpper(m[1])
		return int(letter[0]-'A') + 1, false, letter
	}
	if m := trailingADRe.FindStringSubmatch(trimmed); len(m) == 2 {
		letter := strings.ToUpper(m[1])
		if letter == "C" {
			return 0, false, "C"
		}
		return int(letter[0]-'A') + 1, false, letter
	}
	return 0, false, ""
}

// ParseName parses a file or directory name into structured JAV metadata.
func ParseName(raw string) ParseResult {
	res := ParseResult{Confidence: "low"}
	withoutTech := preprocessWithoutTech(raw)
	if withoutTech == "" {
		return res
	}
	res.ResolutionTag, res.IsVR, res.IsHDR = extractMediaTechFlags(withoutTech)

	cleaned := preprocess(raw)
	if cleaned == "" {
		return res
	}

	// Detect Chinese subtitle & uncensored flags before masking/stripping tags.
	if chSubDashRe.MatchString(cleaned) || chSubWordRe.MatchString(cleaned) || chSubCJKRe.MatchString(cleaned) {
		res.HasChineseSub = true
	}
	if uncensoredChineseRe.MatchString(cleaned) {
		res.IsUncensored = true
		res.HasChineseSub = true
	}
	if uncensoredOnlyRe.MatchString(cleaned) || uncensoredWordRe.MatchString(cleaned) {
		res.IsUncensored = true
	}

	part, _, _ := extractPartFromPreprocessed(cleaned)
	res.Part = part

	// Prepare text for number extraction: strip dates and attached CH/UC tags on numbers.
	numInput := maskDates(cleaned)
	numInput = attachedTagRe.ReplaceAllString(numInput, "$1 $2 ")

	matchJAVNumber(&res, numInput)

	if !res.IsJAV {
		res.Part = 0
		res.PartLabel = ""
		res.Suffix = ""
		return res
	}

	res.OriginalNumber = res.Number
	res.QueryAliases = buildQueryAliases(res.Number)
	res.Suffix = BuildSuffix(res, defaultJavCfg)
	res.PartLabel = FormatPart(res.Part, defaultJavCfg)
	return res
}

func applyAttachedCU(res *ParseResult, suffix string) {
	switch strings.ToUpper(suffix) {
	case "C":
		res.HasChineseSub = true
	case "U":
		res.IsUncensored = true
	}
}

func matchJAVNumber(res *ParseResult, s string) {
	// 1. FC2
	if m := fc2Re.FindStringSubmatch(s); len(m) == 3 {
		res.IsJAV = true
		res.Number = "FC2-PPV-" + m[1]
		res.RawMatch = strings.TrimSpace(m[0])
		res.Confidence = "high"
		applyAttachedCU(res, m[2])
		return
	}

	// 2. Uncensored studios
	if m := heyzoRe.FindStringSubmatch(s); len(m) == 4 {
		res.IsJAV = true
		res.Number = "HEYZO-" + m[2]
		res.RawMatch = strings.TrimSpace(m[0])
		res.Confidence = "high"
		applyAttachedCU(res, m[3])
		return
	}
	if m := uncensoredAttachedRe.FindStringSubmatch(s); len(m) == 3 {
		res.IsJAV = true
		res.Number = m[1]
		res.RawMatch = m[1] + m[2]
		res.Confidence = "high"
		applyAttachedCU(res, m[2])
		return
	}
	if uncensoredHintRe.MatchString(s) {
		if m := uncensoredCodeRe.FindStringSubmatch(s); len(m) == 3 {
			res.IsJAV = true
			res.Number = m[1]
			res.RawMatch = m[1] + m[2]
			res.Confidence = "high"
			applyAttachedCU(res, m[2])
			return
		}
	}
	if tokyoHotHintRe.MatchString(s) {
		if m := tokyoHotCodeRe.FindStringSubmatch(s); len(m) == 3 {
			res.IsJAV = true
			res.Number = strings.ToLower(m[1])
			res.RawMatch = m[1] + m[2]
			res.Confidence = "high"
			applyAttachedCU(res, m[2])
			return
		}
	}
	if m := bareUncensoredRe.FindStringSubmatch(s); len(m) == 3 && validMMDDYY(m[1][:6]) {
		res.IsJAV = true
		res.Number = m[1]
		res.RawMatch = m[1] + m[2]
		res.Confidence = "medium"
		applyAttachedCU(res, m[2])
		return
	}
	if m := bareTokyoHotRe.FindStringSubmatch(s); len(m) == 3 {
		res.IsJAV = true
		res.Number = strings.ToLower(m[1])
		res.RawMatch = m[1] + m[2]
		res.Confidence = "medium"
		applyAttachedCU(res, m[2])
		return
	}

	// 3. Amateur numeric prefix (e.g. 200GANA-1234, 259LUXU-1234, 300MIUM-999)
	if m := amateurRe.FindStringSubmatch(s); len(m) == 5 {
		res.IsJAV = true
		res.Number = strings.ToUpper(m[1]) + "-" + m[3]
		res.RawMatch = m[1] + m[2] + m[3] + m[4]
		if m[2] != "" {
			res.Confidence = "high"
		} else {
			res.Confidence = "medium"
		}
		applyAttachedCU(res, m[4])
		return
	}

	// 4. Special hybrid numbers
	if m := t28Re.FindStringSubmatch(s); len(m) == 4 {
		res.IsJAV = true
		res.Number = "T28-" + m[2]
		res.RawMatch = strings.TrimSpace(m[0])
		res.Confidence = "high"
		applyAttachedCU(res, m[3])
		return
	}
	if m := s2mbdRe.FindStringSubmatch(s); len(m) == 4 {
		res.IsJAV = true
		res.Number = "S2MBD-" + m[2]
		res.RawMatch = strings.TrimSpace(m[0])
		res.Confidence = "high"
		applyAttachedCU(res, m[3])
		return
	}
	if m := mkdSRe.FindStringSubmatch(s); len(m) == 4 {
		res.IsJAV = true
		res.Number = "MKD-" + strings.ToUpper(m[2])
		res.RawMatch = strings.TrimSpace(m[0])
		res.Confidence = "high"
		applyAttachedCU(res, m[3])
		return
	}
	if m := mkyRe.FindStringSubmatch(s); len(m) == 5 {
		res.IsJAV = true
		res.Number = "MKY-" + strings.ToUpper(m[2]) + "-" + m[3]
		res.RawMatch = strings.TrimSpace(m[0])
		res.Confidence = "high"
		applyAttachedCU(res, m[4])
		return
	}

	// 5. Standard censored JAV (scan iteratively without consuming trailing separator on skipped tokens)
	if matchStandardRegex(res, s, standardRe, false) {
		return
	}
	// 6. Two-digit hyphen/underscore standard codes (e.g. ABC-12 -> alias ABC-012)
	matchStandardRegex(res, s, standardTwoDigitRe, true)
}

var twoDigitExtraBlacklist = map[string]bool{
	"TV": true, "AV": true, "ID": true, "KB": true, "MB": true, "GB": true,
	"TB": true, "PX": true, "HZ": true, "PT": true, "PG": true, "PM": true, "AM": true,
}

func matchStandardRegex(res *ParseResult, s string, re *regexp.Regexp, twoDigit bool) bool {
	for offset := 0; offset < len(s); {
		sub := s[offset:]
		loc := re.FindStringSubmatchIndex(sub)
		if loc == nil || len(loc) < 12 {
			break
		}
		rawToken := sub[loc[2]:loc[3]]
		fullToken := strings.ToUpper(rawToken)
		prefix := strings.ToUpper(sub[loc[4]:loc[5]])
		sepChar := sub[loc[6]:loc[7]]
		digits := sub[loc[8]:loc[9]]
		trailing := strings.ToUpper(sub[loc[10]:loc[11]])

		// Advance only to the end of group 1 (loc[3]) so any trailing separator remains
		// available as the leading delimiter for the immediately following token.
		nextOffset := offset + loc[3]
		if nextOffset <= offset {
			nextOffset = offset + 1
		}
		offset = nextOffset

		baseToken := fullToken
		if trailing == "C" || trailing == "U" {
			baseToken = fullToken[:len(fullToken)-1]
		}
		if standardPrefixBlacklist[prefix] || standardTokenBlacklist[fullToken] || standardTokenBlacklist[baseToken] {
			continue
		}
		if twoDigit && (twoDigitExtraBlacklist[prefix] || sepChar == "") {
			continue
		}
		if len(prefix) == 2 && sepChar == "" && digits == "264" {
			continue
		}

		if trailing == "C" || trailing == "U" {
			applyAttachedCU(res, trailing)
			trailing = ""
		}

		res.IsJAV = true
		res.Number = prefix + "-" + digits + trailing
		res.RawMatch = rawToken
		switch {
		case twoDigit && len(prefix) >= 3:
			res.Confidence = "high"
		case twoDigit:
			res.Confidence = "medium"
		case sepChar == "-" || sepChar == "_":
			res.Confidence = "high"
		case sepChar == " " && len(prefix) >= 3:
			res.Confidence = "high"
		case len(prefix) >= 3:
			res.Confidence = "medium"
		default:
			res.Confidence = "low"
		}
		return true
	}
	return false
}

var (
	amateurNumRe    = regexp.MustCompile(`^(\d{3})([A-Z]{3,5})-(\d+)$`)
	fc2AliasRe      = regexp.MustCompile(`^FC2-PPV-(\d+)$`)
	uncenAliasRe    = regexp.MustCompile(`^(\d{6})([_-])(\d{2,3})$`)
	stdNumberSplit  = regexp.MustCompile(`^([A-Z]{2,6})-(\d+)([A-Z]?)$`)
)

func buildQueryAliases(number string) []string {
	normNum := strings.ToUpper(strings.TrimSpace(number))
	if normNum == "" {
		return nil
	}
	seen := map[string]struct{}{normNum: {}}
	var aliases []string
	add := func(cand string) {
		cand = strings.ToUpper(strings.TrimSpace(cand))
		if cand == "" {
			return
		}
		if _, dup := seen[cand]; dup {
			return
		}
		seen[cand] = struct{}{}
		aliases = append(aliases, cand)
	}

	if m := amateurNumRe.FindStringSubmatch(normNum); len(m) == 4 {
		stripped := m[2] + "-" + m[3]
		add(stripped)
		if len(m[3]) == 2 {
			add(m[1] + m[2] + "-0" + m[3])
			add(m[2] + "-0" + m[3])
		} else if len(m[3]) > 3 && strings.HasPrefix(m[3], "0") {
			trimmed := strings.TrimLeft(m[3], "0")
			for len(trimmed) < 3 {
				trimmed = "0" + trimmed
			}
			add(m[1] + m[2] + "-" + trimmed)
			add(m[2] + "-" + trimmed)
		}
		return aliases
	}
	if m := fc2AliasRe.FindStringSubmatch(normNum); len(m) == 2 {
		add("FC2-" + m[1])
		add(m[1])
		return aliases
	}
	if m := uncenAliasRe.FindStringSubmatch(number); len(m) == 4 {
		if m[2] == "_" {
			add(m[1] + "-" + m[3])
		} else {
			add(m[1] + "_" + m[3])
		}
		return aliases
	}
	if m := stdNumberSplit.FindStringSubmatch(normNum); len(m) == 4 {
		prefix, digits, trailing := m[1], m[2], m[3]
		if len(digits) == 2 {
			add(prefix + "-0" + digits + trailing)
		} else if len(digits) > 3 && strings.HasPrefix(digits, "0") {
			trimmed := strings.TrimLeft(digits, "0")
			for len(trimmed) < 3 {
				trimmed = "0" + trimmed
			}
			add(prefix + "-" + trimmed + trailing)
		}
	}
	return aliases
}

// DetectFolderParts inspects multiple filenames in a directory to disambiguate trailing -C
// (treated as part 3 only when folder context contains -A/-B or CD1/Part1/Disc1).
func DetectFolderParts(fileNames []string) map[string]int {
	type parsedPart struct {
		name        string
		part        int
		hasExplicit bool
		letter      string
	}

	items := make([]parsedPart, 0, len(fileNames))
	hasPart1Or2Context := false

	for _, name := range fileNames {
		cleaned := preprocess(name)
		p, explicit, letter := extractPartFromPreprocessed(cleaned)
		items = append(items, parsedPart{
			name:        name,
			part:        p,
			hasExplicit: explicit,
			letter:      letter,
		})
		if explicit && (p == 1 || p == 2) {
			hasPart1Or2Context = true
		}
		if letter == "A" || letter == "B" {
			hasPart1Or2Context = true
		}
	}

	result := make(map[string]int)
	for _, it := range items {
		part := it.part
		if part == 0 && it.letter == "C" && hasPart1Or2Context {
			part = 3
		}
		if part > 0 {
			result[it.name] = part
		}
	}
	if len(result) == 0 && len(fileNames) >= 2 {
		numericParts := make(map[string]int)
		for _, name := range fileNames {
			cleaned := strings.Trim(preprocess(name), " ._-[]()【】（）")
			if m := numericSerialRe.FindStringSubmatch(cleaned); len(m) == 2 {
				if n, err := strconv.Atoi(m[1]); err == nil && n >= 1 && n <= 99 {
					numericParts[name] = n
				}
			}
		}
		if len(numericParts) >= 2 {
			return numericParts
		}
	}
	return result
}

// MergeResolutionTag returns the higher-ranked resolution tag between a and b.
func MergeResolutionTag(a, b string) string {
	if resolutionRank(b) > resolutionRank(a) {
		return strings.ToUpper(strings.TrimSpace(b))
	}
	return strings.ToUpper(strings.TrimSpace(a))
}

func isASCIIAlphaNumRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

func containsSuffixToken(text, token string) bool {
	tok := strings.TrimSpace(token)
	if tok == "" || strings.TrimSpace(text) == "" {
		return false
	}
	lowText := strings.ToLower(text)
	lowTok := strings.ToLower(tok)
	isASCIIWord := true
	for _, r := range lowTok {
		if !isASCIIAlphaNumRune(r) && r != '-' && r != '_' && r != '.' && r != '+' {
			isASCIIWord = false
			break
		}
	}
	if !isASCIIWord {
		return strings.Contains(lowText, lowTok)
	}
	searchFrom := 0
	for {
		idx := strings.Index(lowText[searchFrom:], lowTok)
		if idx < 0 {
			return false
		}
		absStart := searchFrom + idx
		absEnd := absStart + len(lowTok)
		leftOK := true
		if absStart > 0 {
			prev := rune(lowText[absStart-1])
			if isASCIIAlphaNumRune(prev) {
				leftOK = false
			}
		}
		rightOK := true
		if absEnd < len(lowText) {
			next := rune(lowText[absEnd])
			if isASCIIAlphaNumRune(next) {
				rightOK = false
			}
		}
		if leftOK && rightOK {
			return true
		}
		searchFrom = absStart + 1
		if searchFrom >= len(lowText) {
			return false
		}
	}
}

// MatchCustomSuffixes returns configured custom suffix tokens matched across the given filenames/paths
// in the configured order, deduplicated case-insensitively.
func MatchCustomSuffixes(tokens []string, texts ...string) []string {
	if len(tokens) == 0 || len(texts) == 0 {
		return nil
	}
	cleanedTexts := make([]string, 0, len(texts))
	for _, raw := range texts {
		if s := preprocessWithoutTech(raw); s != "" {
			cleanedTexts = append(cleanedTexts, s)
		}
	}
	if len(cleanedTexts) == 0 {
		return nil
	}
	var out []string
	seen := make(map[string]struct{}, len(tokens))
	for _, rawTok := range tokens {
		tok := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(rawTok), "-_"))
		if tok == "" || strings.ContainsAny(tok, `/\:*?"<>|`) {
			continue
		}
		key := strings.ToLower(tok)
		if _, dup := seen[key]; dup {
			continue
		}
		matched := false
		for _, text := range cleanedTexts {
			if containsSuffixToken(text, tok) {
				matched = true
				break
			}
		}
		if matched {
			seen[key] = struct{}{}
			out = append(out, tok)
		}
	}
	return out
}

// ExtractExplicitOverrideSuffixes extracts explicit resolution and trailing custom suffix tokens
// from a manually entered JAV number override string (e.g. "sone-666-C-4K-LTX" -> "4K", ["LTX"]).
func ExtractExplicitOverrideSuffixes(raw string) (resTag string, customTokens []string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	np := ParseName(trimmed)
	if !np.IsJAV || np.Number == "" {
		return "", nil
	}
	resTag = strings.ToUpper(strings.TrimSpace(np.ResolutionTag))

	withoutTech := preprocessWithoutTech(trimmed)
	low := strings.ToLower(withoutTech)
	rawMatch := strings.ToLower(strings.TrimSpace(np.RawMatch))
	tail := ""
	if rawMatch != "" {
		if idx := strings.Index(low, rawMatch); idx >= 0 {
			tail = withoutTech[idx+len(rawMatch):]
		}
	}
	if tail == "" {
		numLow := strings.ToLower(np.Number)
		if idx := strings.Index(low, numLow); idx >= 0 {
			tail = withoutTech[idx+len(numLow):]
		}
	}
	if strings.TrimSpace(tail) == "" {
		return resTag, nil
	}

	parts := strings.FieldsFunc(tail, func(r rune) bool {
		return r == '-' || r == '_' || r == ' ' || r == '.' || r == '[' || r == ']' || r == '(' || r == ')' || r == '【' || r == '】'
	})
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		tok := strings.TrimSpace(part)
		if tok == "" || strings.ContainsAny(tok, `/\:*?"<>|`) {
			continue
		}
		up := strings.ToUpper(tok)
		switch up {
		case "C", "U", "UC", "CU", "CH", "CHS", "CHT":
			continue
		}
		if resTag != "" && up == resTag {
			continue
		}
		switch up {
		case "8K", "4320P", "4320I", "4K", "2160P", "2160I", "UHD", "2K", "1440P", "1440I", "1080P", "1080I", "FHD", "720P", "720I", "480P", "480I":
			continue
		}
		if cdPartRe.MatchString(tok) {
			continue
		}
		key := strings.ToLower(tok)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		customTokens = append(customTokens, tok)
	}
	return resTag, customTokens
}

// BuildSuffix constructs the canonical file suffix (e.g. "-C", "-UC", "-C-4K-LTX") based on config toggles.
func BuildSuffix(res ParseResult, cfg config.JavConfig) string {
	var parts []string
	seen := make(map[string]struct{}, 4)
	addPart := func(tok string) {
		clean := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(tok), "-_"))
		if clean == "" {
			return
		}
		key := strings.ToLower(clean)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		parts = append(parts, clean)
	}

	hasSub := res.HasChineseSub && cfg.KeepChineseSuffix
	hasUncen := res.IsUncensored && cfg.KeepUncensoredSuffix
	switch {
	case hasUncen && hasSub:
		addPart("UC")
	case hasUncen:
		addPart("U")
	case hasSub:
		addPart("C")
	}

	if cfg.KeepResolutionSuffix && strings.TrimSpace(res.ResolutionTag) != "" {
		addPart(strings.ToUpper(strings.TrimSpace(res.ResolutionTag)))
	}

	for _, tok := range res.CustomSuffixes {
		addPart(tok)
	}

	if len(parts) == 0 {
		return ""
	}
	return "-" + strings.Join(parts, "-")
}

// FormatPart formats a multi-part index into a label (e.g. "-CD1") according to config.
func FormatPart(part int, cfg config.JavConfig) string {
	if !cfg.KeepMultiParts || part <= 0 {
		return ""
	}
	return fmt.Sprintf("-CD%d", part)
}

func normalizeLangTag(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "zh", "zho", "chi", "chinese":
		return ".zh"
	case "chs", "sc", "zh-cn", "zh_cn", "zh-hans", "zh_hans":
		return ".chs"
	case "cht", "tc", "zh-tw", "zh_tw", "zh-hk", "zh_hk", "zh-hant", "zh_hant":
		return ".cht"
	case "cn":
		return ".cn"
	case "jp", "ja", "jpn", "japanese":
		return ".jp"
	case "en", "eng", "english":
		return ".en"
	default:
		return ""
	}
}

// ParseSubtitle inspects a filename for subtitle extensions, language suffix, and part number.
func ParseSubtitle(name string) SubtitleInfo {
	stem, ext := stripKnownExt(name)
	if _, ok := subtitleExts[ext]; !ok {
		return SubtitleInfo{}
	}
	info := SubtitleInfo{IsSub: true}

	normStem := norm.NFKC.String(stem)
	if idx := strings.LastIndex(normStem, "."); idx > 0 {
		if lang := normalizeLangTag(normStem[idx+1:]); lang != "" {
			info.LangSuffix = lang
			normStem = normStem[:idx]
		}
	}
	if info.LangSuffix == "" {
		// Also inspect trailing hyphen/underscore-delimited language tag before ext (e.g. SSIS-001_chs.srt)
		if idx := strings.LastIndexAny(normStem, "_- "); idx > 0 {
			if lang := normalizeLangTag(normStem[idx+1:]); lang != "" {
				info.LangSuffix = lang
				normStem = normStem[:idx]
			}
		}
	}
	if info.LangSuffix == "" {
		// Also recognize bare language-named subtitle files (e.g. "chinese.srt", "chs.ass")
		if lang := normalizeLangTag(normStem); lang != "" {
			info.LangSuffix = lang
		}
	}

	cleaned := preprocess(normStem)
	part, _, _ := extractPartFromPreprocessed(cleaned)
	info.Part = part
	return info
}

// GroupFilesByWork groups a multi-work directory's file paths/names by canonical work identity,
// disambiguating multi-part videos per work group and pairing subtitles to their matching works.
func GroupFilesByWork(files []string) []WorkGroup {
	if len(files) == 0 {
		return []WorkGroup{}
	}

	var (
		order     []string
		groupsMap = make(map[string]*WorkGroup)
		aliasIdx  = make(map[string]string) // uppercase number/alias -> workKey
		stemIdx   = make(map[string]string) // normalized video stem -> workKey
		subQueue  []WorkFile
		otherList []WorkFile
	)

	ensureGroup := func(workKey, number string, parsed ParseResult) *WorkGroup {
		if g, ok := groupsMap[workKey]; ok {
			return g
		}
		g := &WorkGroup{
			WorkKey:   workKey,
			Number:    number,
			IsJAV:     parsed.IsJAV,
			Parsed:    parsed,
			Videos:    []WorkFile{},
			Subtitles: []WorkFile{},
		}
		groupsMap[workKey] = g
		order = append(order, workKey)
		if parsed.IsJAV {
			aliasIdx[strings.ToUpper(parsed.Number)] = workKey
			for _, a := range parsed.QueryAliases {
				u := strings.ToUpper(a)
				if _, exists := aliasIdx[u]; !exists {
					aliasIdx[u] = workKey
				}
			}
		}
		return g
	}

	// Pass 1: classify all entries and build primary video work groups.
	for _, rawPath := range files {
		base := path.Base(strings.ReplaceAll(strings.TrimSpace(rawPath), `\`, "/"))
		if base == "" || base == "." || base == "/" {
			continue
		}
		_, ext := stripKnownExt(base)
		if _, isVid := videoExts[ext]; isVid {
			p := ParseName(base)
			var wk, num string
			if p.IsJAV {
				num = p.Number
				wk = "jav:" + strings.ToUpper(p.Number)
			} else {
				wk = "stem:" + cleanGroupStem(base)
			}
			g := ensureGroup(wk, num, p)
			g.Videos = append(g.Videos, WorkFile{
				Path:   rawPath,
				Name:   base,
				Kind:   "video",
				Part:   p.Part,
				Parsed: p,
			})
			for _, st := range candidateWorkStems(base) {
				if _, exists := stemIdx[st]; !exists {
					stemIdx[st] = wk
				}
			}
			continue
		}
		if _, isSub := subtitleExts[ext]; isSub {
			subInfo := ParseSubtitle(base)
			subParsed := ParseName(base)
			subQueue = append(subQueue, WorkFile{
				Path:         rawPath,
				Name:         base,
				Kind:         "subtitle",
				Part:         subInfo.Part,
				Parsed:       subParsed,
				SubtitleInfo: subInfo,
			})
			continue
		}
		otherList = append(otherList, WorkFile{
			Path:   rawPath,
			Name:   base,
			Kind:   "other",
			Parsed: ParseName(base),
		})
	}

	// Pass 2: disambiguate parts per video group (-A/-B/-C vs -C) and aggregate group metadata.
	for _, wk := range order {
		g := groupsMap[wk]
		if len(g.Videos) == 0 {
			continue
		}
		vidNames := make([]string, len(g.Videos))
		for i, v := range g.Videos {
			vidNames[i] = v.Name
		}
		partMap := DetectFolderParts(vidNames)
		agg := g.Videos[0].Parsed
		for i := range g.Videos {
			if p, ok := partMap[g.Videos[i].Name]; ok && p > 0 {
				g.Videos[i].Part = p
				g.Videos[i].Parsed.Part = p
				g.Videos[i].Parsed.PartLabel = FormatPart(p, defaultJavCfg)
				// When -C is disambiguated as Part 3 in an A/B/C folder, clear standalone -C sub guess if no explicit sub marker exists.
				if p == 3 && g.Videos[i].Parsed.HasChineseSub && !hasExplicitSubMarker(g.Videos[i].Name) {
					g.Videos[i].Parsed.HasChineseSub = false
					g.Videos[i].Parsed.Suffix = BuildSuffix(g.Videos[i].Parsed, defaultJavCfg)
				}
			}
			mergeGroupParsed(&agg, g.Videos[i].Parsed)
		}
		// Keep group-level Parsed representative without forcing a single part if multi-part.
		if len(g.Videos) > 1 {
			agg.Part = 0
			agg.PartLabel = ""
		}
		agg.Suffix = BuildSuffix(agg, defaultJavCfg)
		g.Parsed = agg
		sort.SliceStable(g.Videos, func(i, j int) bool {
			if g.Videos[i].Part != g.Videos[j].Part {
				if g.Videos[i].Part == 0 {
					return false
				}
				if g.Videos[j].Part == 0 {
					return true
				}
				return g.Videos[i].Part < g.Videos[j].Part
			}
			return g.Videos[i].Name < g.Videos[j].Name
		})
	}

	// Pass 3: match subtitles to their respective work groups.
	matchGroupForFile := func(wf WorkFile) string {
		if wf.Parsed.IsJAV {
			if wk, ok := aliasIdx[strings.ToUpper(wf.Parsed.Number)]; ok {
				return wk
			}
			for _, a := range wf.Parsed.QueryAliases {
				if wk, ok := aliasIdx[strings.ToUpper(a)]; ok {
					return wk
				}
			}
		}
		for _, st := range candidateWorkStems(wf.Name) {
			if wk, ok := stemIdx[st]; ok {
				return wk
			}
		}
		if len(order) == 1 && wf.Kind == "subtitle" {
			return order[0]
		}
		return ""
	}

	var unmatchedSubs []WorkFile
	for _, sub := range subQueue {
		wk := matchGroupForFile(sub)
		if wk == "" {
			unmatchedSubs = append(unmatchedSubs, sub)
			continue
		}
		g := groupsMap[wk]
		// If group uses -A/-B/-C naming for videos, also check letter part on subtitle.
		if sub.Part == 0 && len(g.Videos) > 1 {
			names := make([]string, 0, len(g.Videos)+1)
			for _, v := range g.Videos {
				names = append(names, v.Name)
			}
			names = append(names, sub.Name)
			if pMap := DetectFolderParts(names); pMap[sub.Name] > 0 {
				sub.Part = pMap[sub.Name]
				sub.SubtitleInfo.Part = sub.Part
			}
		}
		g.Subtitles = append(g.Subtitles, sub)
		if isChineseSubtitleLang(sub.SubtitleInfo.LangSuffix) {
			g.Parsed.HasChineseSub = true
			g.Parsed.Suffix = BuildSuffix(g.Parsed, defaultJavCfg)
		}
	}

	for _, wk := range order {
		g := groupsMap[wk]
		sort.SliceStable(g.Subtitles, func(i, j int) bool {
			if g.Subtitles[i].Part != g.Subtitles[j].Part {
				return g.Subtitles[i].Part < g.Subtitles[j].Part
			}
			return g.Subtitles[i].Name < g.Subtitles[j].Name
		})
	}

	// Attach matching sidecar/NFO files to their work group when identifiable.
	for _, o := range otherList {
		if wk := matchGroupForFile(o); wk != "" {
			groupsMap[wk].Others = append(groupsMap[wk].Others, o)
		}
	}

	out := make([]WorkGroup, 0, len(order)+1)
	for _, wk := range order {
		out = append(out, *groupsMap[wk])
	}
	if len(unmatchedSubs) > 0 {
		out = append(out, WorkGroup{
			WorkKey:   "unmatched",
			IsJAV:     false,
			Videos:    []WorkFile{},
			Subtitles: unmatchedSubs,
		})
	}
	return out
}

func cleanGroupStem(name string) string {
	cleaned := preprocess(name)
	cleaned = stripPartMarkers(cleaned)
	cleaned = strings.Trim(strings.ToLower(cleaned), " ._-")
	if cleaned == "" {
		stem, _ := stripKnownExt(name)
		cleaned = strings.ToLower(strings.TrimSpace(stem))
	}
	return cleaned
}

func candidateWorkStems(name string) []string {
	stem, ext := stripKnownExt(name)
	normStem := norm.NFKC.String(stem)
	if _, isSub := subtitleExts[ext]; isSub {
		if idx := strings.LastIndex(normStem, "."); idx > 0 {
			if normalizeLangTag(normStem[idx+1:]) != "" {
				normStem = normStem[:idx]
			}
		} else if idx := strings.LastIndexAny(normStem, "_- "); idx > 0 {
			if normalizeLangTag(normStem[idx+1:]) != "" {
				normStem = normStem[:idx]
			}
		}
	}
	rawLower := strings.ToLower(strings.TrimSpace(normStem))
	noPartRaw := strings.ToLower(strings.Trim(stripPartMarkers(normStem), " ._-"))
	cleanPre := strings.ToLower(strings.Trim(stripPartMarkers(preprocess(name)), " ._-"))

	seen := make(map[string]struct{}, 3)
	var out []string
	for _, cand := range []string{noPartRaw, cleanPre, rawLower} {
		if cand == "" {
			continue
		}
		if _, dup := seen[cand]; dup {
			continue
		}
		seen[cand] = struct{}{}
		out = append(out, cand)
	}
	return out
}

func stripPartMarkers(s string) string {
	out := cdPartRe.ReplaceAllString(s, " ")
	out = trailingABDCRe.ReplaceAllString(out, "-$1")
	out = trailingADRe.ReplaceAllString(out, "")
	return strings.TrimSpace(out)
}

func hasExplicitSubMarker(name string) bool {
	cleaned := preprocess(name)
	return chSubWordRe.MatchString(cleaned) || chSubCJKRe.MatchString(cleaned) || uncensoredChineseRe.MatchString(cleaned)
}

func isChineseSubtitleLang(langSuffix string) bool {
	switch strings.ToLower(strings.TrimSpace(langSuffix)) {
	case ".zh", ".chs", ".cht", ".cn":
		return true
	default:
		return false
	}
}

func mergeGroupParsed(dst *ParseResult, src ParseResult) {
	if dst == nil {
		return
	}
	if src.HasChineseSub {
		dst.HasChineseSub = true
	}
	if src.IsUncensored {
		dst.IsUncensored = true
	}
	if src.IsVR {
		dst.IsVR = true
	}
	if src.IsHDR {
		dst.IsHDR = true
	}
	if resolutionRank(src.ResolutionTag) > resolutionRank(dst.ResolutionTag) {
		dst.ResolutionTag = src.ResolutionTag
	}
	if confRank(src.Confidence) > confRank(dst.Confidence) {
		dst.Confidence = src.Confidence
	}
	if len(dst.QueryAliases) == 0 && len(src.QueryAliases) > 0 {
		dst.QueryAliases = slices.Clone(src.QueryAliases)
	}
}

func confRank(c string) int {
	switch c {
	case "high":
		return 3
	case "medium":
		return 2
	default:
		return 1
	}
}
