package jav

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"golang.org/x/text/unicode/norm"
)

// ParseResult describes the parsed JAV number, tags, part index, and confidence.
type ParseResult struct {
	IsJAV         bool   `json:"is_jav"`
	Number        string `json:"number"`
	RawMatch      string `json:"raw_match"`
	HasChineseSub bool   `json:"has_chinese_sub"`
	IsUncensored  bool   `json:"is_uncensored"`
	Suffix        string `json:"suffix"`
	Part          int    `json:"part"`
	PartLabel     string `json:"part_label"`
	Confidence    string `json:"confidence"`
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

var defaultJavCfg = config.DefaultConfig().Jav

// Delimiter class used around tokens (RE2 \b treats '_' as a word char, so we use explicit delimiters).
const sep = `[\s._\-\[\]()【】（）{}「」『』@,/\\|+~～!！?？]`

var (
	urlRe           = regexp.MustCompile(`(?i)https?://[^\s\]\)】）}]+`)
	domainAtRe      = regexp.MustCompile(`(?i)(?:^|` + sep + `)(?:https?://)?(?:www\.)?[a-z0-9][a-z0-9.\-]{0,40}\.[a-z]{2,10}\s*@`)
	domainGeneralRe = regexp.MustCompile(`(?i)(?:^|` + sep + `)(?:www\.[a-z0-9][a-z0-9\-]{0,30}\.[a-z]{2,10}|[a-z0-9][a-z0-9\-]{0,30}\.(?:com|net|cc|tv|org|io|vip|xyz|top|info|club|site|one|app|live|biz|pro|la|to|ws|pw|gg|sx|fm|bz|si|me|im|su|fun|icu|cyou|shop|work|link|online|space|world|tech|pub|moe|ac|sh))(?:/[^\s\]\)】）}]*)?(?:$|` + sep + `)`)

	// Tech tokens & dimensions stripped so codes like H264 / X265 / 1080p never look like JAV numbers.
	techTokenRe = regexp.MustCompile(`(?i)(^|` + sep + `)(?:480[pi]|720[pi]|1080[pi]|2160[pi]|4320[pi]|4k|2k|8k|60fps|30fps|120fps|[xh]\.?26[45]|hevc|avc|aac|ac3|dts|flac|fhd|uhd|hdr10?|dvdrip|bdrip|webrip|web-?dl|bluray|hdtv|hdrip|10bit|8bit|remux|mp4|mkv|avi|mov|wmv|flv|s\d{1,2}e\d{1,4}|\d{3,4}x\d{3,4})($|` + sep + `)`)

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

// preprocess strips known file extensions, normalizes Unicode NFKC, removes domains/URLs and tech tokens.
func preprocess(raw string) string {
	s, _ := stripKnownExt(raw)
	s = norm.NFKC.String(s)

	// If subtitle language tag immediately precedes stripped subtitle extension (e.g. "SSIS-001.zh.srt" -> "SSIS-001.zh"),
	// strip trailing known lang tag so it doesn't interfere with matching.
	if _, ext := stripKnownExt(raw); ext != "" {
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
	for i := 0; i < 6; i++ {
		next := techTokenRe.ReplaceAllString(s, "$1 $2")
		if next == s {
			break
		}
		s = next
	}
	return strings.TrimSpace(s)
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
	for offset := 0; offset < len(s); {
		sub := s[offset:]
		loc := standardRe.FindStringSubmatchIndex(sub)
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
		case sepChar == "-" || sepChar == "_":
			res.Confidence = "high"
		case sepChar == " " && len(prefix) >= 3:
			res.Confidence = "high"
		case len(prefix) >= 3:
			res.Confidence = "medium"
		default:
			res.Confidence = "low"
		}
		return
	}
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

// BuildSuffix constructs the canonical file suffix ("", "-C", "-U", or "-UC") based on config toggles.
func BuildSuffix(res ParseResult, cfg config.JavConfig) string {
	hasSub := res.HasChineseSub && cfg.KeepChineseSuffix
	hasUncen := res.IsUncensored && cfg.KeepUncensoredSuffix
	switch {
	case hasUncen && hasSub:
		return "-UC"
	case hasUncen:
		return "-U"
	case hasSub:
		return "-C"
	default:
		return ""
	}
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

	cleaned := preprocess(normStem)
	part, _, _ := extractPartFromPreprocessed(cleaned)
	info.Part = part
	return info
}
