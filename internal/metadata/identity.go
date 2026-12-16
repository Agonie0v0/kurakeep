package metadata

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Anchored whole-number patterns used by splitNumber.
var (
	amateurAlnumRe = regexp.MustCompile(`^\d{2,3}([A-Z]{2,6}\d+)$`)
	fc2NumRe       = regexp.MustCompile(`^FC2[-_ ]?(?:PPV)?[-_ ]?(\d{5,8})$`)
	heyzoNumRe     = regexp.MustCompile(`^HEYZO[-_ ]?(\d{3,4})$`)
	dateCodeNumRe  = regexp.MustCompile(`^(\d{6})[-_](\d{2,3})$`)
	tokyoHotNumRe  = regexp.MustCompile(`^([NK])(\d{3,5})$`)
	amateurNumRe   = regexp.MustCompile(`^(\d{2,3})([A-Z]{2,6})[-_ ]?(\d{2,5})$`)
	standardNumRe  = regexp.MustCompile(`^([A-Z]{2,6})[-_ ]?(\d{1,5})([A-Z]?)$`)
	hybridNumRe    = regexp.MustCompile(`^([A-Z][A-Z0-9]{1,7})[-_ ](\d{1,5})([A-Z]?)$`)
)

const idSep = `[\s._\-\[\]()【】（）{}「」『』@,/\\|+~～!！?？]`

// Unanchored patterns used to find a number inside a filename.
var (
	urlRe       = regexp.MustCompile(`(?i)https?://[^\s\]\)】）}]+`)
	domainAtRe  = regexp.MustCompile(`(?i)(?:^|` + idSep + `)(?:https?://)?(?:www\.)?[a-z0-9][a-z0-9.\-]{0,40}\.[a-z]{2,10}\s*@`)
	domainGenRe = regexp.MustCompile(`(?i)(?:^|` + idSep + `)(?:www\.[a-z0-9][a-z0-9\-]{0,30}\.[a-z]{2,10}|[a-z0-9][a-z0-9\-]{0,30}\.(?:com|net|cc|tv|org|io|vip|xyz|top|info|club|site|one|app|live|biz|pro|la|to|ws|pw|gg|sx|fm|bz|si|me|im|su|fun|icu|cyou|shop|work|link|online|space|world|tech|pub|moe|ac|sh))(?:/[^\s\]\)】）}]*)?(?:$|` + idSep + `)`)
	techTokenRe = regexp.MustCompile(`(?i)(^|` + idSep + `)(?:480[pi]|720[pi]|1080[pi]|2160[pi]|4320[pi]|4k|2k|8k|60fps|30fps|120fps|[xh]\.?26[45]|hevc|avc|aac|ac3|dts|flac|fhd|uhd|hdr10?|dvdrip|bdrip|webrip|web-?dl|bluray|hdtv|hdrip|10bit|8bit|remux|mp4|mkv|avi|mov|wmv|flv|s\d{1,2}e\d{1,4}|\d{3,4}x\d{3,4})($|` + idSep + `)`)

	fullDateSepRe     = regexp.MustCompile(`(?:^|[^0-9])((?:19|20)\d{2})[-_./年](0?[1-9]|1[0-2])[-_./月](0?[1-9]|[12]\d|3[01])日?(?:$|[^0-9])`)
	fullDateCompactRe = regexp.MustCompile(`(?:^|[^0-9])((?:19|20)\d{2})(0[1-9]|1[0-2])(0[1-9]|[12]\d|3[01])(?:$|[^0-9])`)

	fc2FindRe       = regexp.MustCompile(`(?i)(?:^|` + idSep + `)FC2[-_ ]?(?:PPV[-_ ]?)?(\d{5,8})([CcUu]?)(?:$|` + idSep + `)`)
	heyzoFindRe     = regexp.MustCompile(`(?i)(?:^|` + idSep + `)(HEYZO)[-_ ]?(\d{3,4})([CcUu]?)(?:$|` + idSep + `)`)
	uncenAttachRe   = regexp.MustCompile(`(?i)(?:^|` + idSep + `)(?:1pondo|carib(?:beancom)?|10musume|pacopacomama)[-_ ]?(\d{6}[-_]\d{2,3})([CcUu]?)(?:$|` + idSep + `)`)
	uncenHintRe     = regexp.MustCompile(`(?i)(?:^|` + idSep + `)(?:1pondo|carib(?:beancom)?|10musume|pacopacomama)(?:$|` + idSep + `)`)
	uncenCodeRe     = regexp.MustCompile(`(?:^|` + idSep + `)(\d{6}[-_]\d{2,3})([CcUu]?)(?:$|` + idSep + `)`)
	bareUncenRe     = regexp.MustCompile(`(?:^|` + idSep + `)(\d{6}[-_]\d{3})([CcUu]?)(?:$|` + idSep + `)`)
	amateurFindRe   = regexp.MustCompile(`(?i)(?:^|` + idSep + `)(\d{3}[A-Za-z]{3,5})([-_ ]?)(\d{3,5})([CcUu]?)(?:$|` + idSep + `)`)
	standardFindRe  = regexp.MustCompile(`(?:^|` + idSep + `)(([A-Za-z]{2,6})([-_ ]?)(\d{3,5})([A-Za-z]?))(?:$|` + idSep + `)`)
	standardShortRe = regexp.MustCompile(`(?:^|` + idSep + `)(([A-Za-z]{3,5})([-_])(\d{2}))(?:$|` + idSep + `)`)

	chSubDashRe   = regexp.MustCompile(`(?i)(?:[-_.(\[【（]C)(?:$|` + idSep + `)`)
	chSubWordRe   = regexp.MustCompile(`(?i)(?:^|` + idSep + `|[0-9])(CHS|CHT|CH)(?:$|` + idSep + `)`)
	chSubCJKRe    = regexp.MustCompile(`中字|中文|字幕`)
	ucRe          = regexp.MustCompile(`(?i)(?:[-_\s.\[\](【（]|[0-9])(?:UC|CU)(?:$|` + idSep + `)`)
	uncenOnlyRe   = regexp.MustCompile(`(?i)[-_\[【(（]U(?:$|` + idSep + `)`)
	uncenWordRe   = regexp.MustCompile(`(?i)(?:^|` + idSep + `)(?:UNCENSORED|LEAK)(?:$|` + idSep + `)|无码|無碼|破解|流出`)
	cdPartRe      = regexp.MustCompile(`(?i)(?:^|` + idSep + `)(?:CD|Part|Disc|Pt)[-_ ]?(\d{1,2})(?:$|` + idSep + `)`)
	trailABDCRe   = regexp.MustCompile(`(?i)[-_]([ABD])[-_]C$`)
	trailADRe     = regexp.MustCompile(`(?i)[-_]([A-D])$`)
	attachedTagRe = regexp.MustCompile(`(?i)([0-9])(CHS|CHT|CH|UC|CU)(?:$|` + idSep + `)`)
	resolutionRe  = regexp.MustCompile(`(?i)(?:^|` + idSep + `)(8k|4320p|4k|2160p|1080p|720p|480p)(?:$|` + idSep + `)`)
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
	"PXL": true, "MVI": true, "MOVIE": true, "VIDEO": true, "TRACK": true, "PAGE": true,
	"SCREEN": true, "SAMPLE": true, "TRAILER": true, "BACKUP": true, "NEW": true,
}

var standardTokenBlacklist = map[string]bool{
	"MP4": true, "MKV": true, "AVI": true, "MOV": true, "WMV": true, "FLV": true,
	"H264": true, "H265": true, "X264": true, "X265": true, "AAC": true, "DTS": true,
	"FHD": true, "UHD": true, "HDR": true, "ISO": true, "USB": true, "VPN": true,
	"IPV4": true, "IPV6": true, "WIN10": true, "WIN11": true,
	"CD1": true, "CD2": true, "PART1": true, "EP01": true, "DVDRIP": true, "BDRIP": true,
}

var knownExts = map[string]struct{}{
	".mp4": {}, ".mkv": {}, ".avi": {}, ".mov": {}, ".wmv": {}, ".ts": {}, ".m2ts": {},
	".flv": {}, ".webm": {}, ".rmvb": {}, ".mpg": {}, ".mpeg": {}, ".m4v": {}, ".3gp": {},
	".srt": {}, ".ass": {}, ".ssa": {}, ".vtt": {}, ".sub": {}, ".idx": {}, ".nfo": {},
	".jpg": {}, ".jpeg": {}, ".png": {}, ".webp": {}, ".gif": {}, ".iso": {}, ".strm": {},
	".txt": {}, ".url": {}, ".html": {}, ".htm": {}, ".zip": {}, ".rar": {}, ".7z": {}, ".torrent": {},
}

var langTagRe = regexp.MustCompile(`(?i)\.(?:zh|zho|chi|chs|cht|cn|sc|tc|zh-cn|zh-tw|zh-hans|zh-hant|jp|ja|jpn|en|eng)$`)

func stripExt(name string) string {
	t := strings.TrimSpace(name)
	if i := strings.LastIndex(t, "."); i > 0 {
		if _, ok := knownExts[strings.ToLower(t[i:])]; ok {
			stem := t[:i]
			if langTagRe.MatchString(stem) {
				stem = stem[:strings.LastIndex(stem, ".")]
			}
			return stem
		}
	}
	return t
}

func maskDates(s string) string {
	repl := func(m string) string {
		var b strings.Builder
		r := []rune(m)
		if len(r) > 0 && !unicode.IsDigit(r[0]) {
			b.WriteRune(r[0])
		}
		b.WriteByte(' ')
		if len(r) > 1 && !unicode.IsDigit(r[len(r)-1]) {
			b.WriteRune(r[len(r)-1])
		}
		return b.String()
	}
	for range 4 {
		next := fullDateSepRe.ReplaceAllStringFunc(s, repl)
		next = fullDateCompactRe.ReplaceAllStringFunc(next, repl)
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
	mm, e1 := strconv.Atoi(d6[:2])
	dd, e2 := strconv.Atoi(d6[2:4])
	return e1 == nil && e2 == nil && mm >= 1 && mm <= 12 && dd >= 1 && dd <= 31
}

func preprocess(raw string) string {
	s := stripExt(raw)
	s = norm.NFKC.String(s)
	s = urlRe.ReplaceAllString(s, " ")
	for range 4 {
		next := domainAtRe.ReplaceAllString(s, " ")
		next = domainGenRe.ReplaceAllString(next, " ")
		if next == s {
			break
		}
		s = next
	}
	return strings.TrimSpace(s)
}

func stripTech(s string) string {
	for range 6 {
		next := techTokenRe.ReplaceAllString(s, "$1 $2")
		if next == s {
			break
		}
		s = next
	}
	return s
}

// ParseIdentity extracts a work number (plus part / subtitle / uncensored / resolution flags)
// from a filename or a plain number string. When no number can be recognised the returned
// identity has an empty Canonical and Confidence "".
func ParseIdentity(input string) NumberIdentity {
	var id NumberIdentity
	pre := preprocess(input)
	if pre == "" {
		return id
	}
	if m := resolutionRe.FindStringSubmatch(pre); m != nil {
		id.ResolutionTag = strings.ToLower(m[1])
		switch id.ResolutionTag {
		case "2160p":
			id.ResolutionTag = "4k"
		case "4320p":
			id.ResolutionTag = "8k"
		}
	}
	cleaned := stripTech(pre)

	if chSubDashRe.MatchString(cleaned) || chSubWordRe.MatchString(cleaned) || chSubCJKRe.MatchString(cleaned) {
		id.HasChineseSub = true
	}
	if ucRe.MatchString(cleaned) {
		id.IsUncensored = true
		id.HasChineseSub = true
	}
	if uncenOnlyRe.MatchString(cleaned) || uncenWordRe.MatchString(cleaned) {
		id.IsUncensored = true
	}
	id.Part = extractPart(cleaned)

	numInput := maskDates(cleaned)
	numInput = attachedTagRe.ReplaceAllString(numInput, "$1 $2 ")
	original, conf, flag := matchNumber(numInput)
	if original == "" {
		id.Part = 0
		id.HasChineseSub = false
		id.IsUncensored = false
		return id
	}
	switch strings.ToUpper(flag) {
	case "C":
		id.HasChineseSub = true
	case "U":
		id.IsUncensored = true
	}
	fillIdentity(&id, original)
	id.Confidence = conf
	return id
}

// NewIdentity builds an identity from an already-clean number string (no filename extraction).
func NewIdentity(number string) NumberIdentity {
	n := strings.TrimSpace(number)
	var id NumberIdentity
	if n == "" {
		return id
	}
	fillIdentity(&id, n)
	id.Confidence = "high"
	return id
}

func fillIdentity(id *NumberIdentity, original string) {
	id.Original = original
	id.Canonical = CanonicalNumber(original)
	aliases := ExtractQueryAliases(original)
	ordered := []string{id.Canonical}
	ordered = append(ordered, aliases...)
	id.QueryAliases = UniqueStrings(ordered)
	id.ProductID = ProductID(original)
}

func extractPart(cleaned string) int {
	if m := cdPartRe.FindStringSubmatch(cleaned); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return n
		}
	}
	trimmed := strings.TrimRight(cleaned, " .-_")
	if m := trailABDCRe.FindStringSubmatch(trimmed); len(m) == 2 {
		return int(strings.ToUpper(m[1])[0]-'A') + 1
	}
	if m := trailADRe.FindStringSubmatch(trimmed); len(m) == 2 {
		l := strings.ToUpper(m[1])
		if l == "C" {
			return 0
		}
		return int(l[0]-'A') + 1
	}
	return 0
}

// matchNumber returns (original number text, confidence, attached C/U flag).
func matchNumber(s string) (string, string, string) {
	if m := fc2FindRe.FindStringSubmatch(s); len(m) == 3 {
		return "FC2-PPV-" + m[1], "high", m[2]
	}
	if m := heyzoFindRe.FindStringSubmatch(s); len(m) == 4 {
		return "HEYZO-" + m[2], "high", m[3]
	}
	if m := uncenAttachRe.FindStringSubmatch(s); len(m) == 3 {
		return strings.ReplaceAll(m[1], "_", "-"), "high", m[2]
	}
	if uncenHintRe.MatchString(s) {
		if m := uncenCodeRe.FindStringSubmatch(s); len(m) == 3 {
			return strings.ReplaceAll(m[1], "_", "-"), "high", m[2]
		}
	}
	if m := bareUncenRe.FindStringSubmatch(s); len(m) == 3 && validMMDDYY(m[1][:6]) {
		return strings.ReplaceAll(m[1], "_", "-"), "medium", m[2]
	}
	if m := amateurFindRe.FindStringSubmatch(s); len(m) == 5 {
		conf := "medium"
		if m[2] != "" {
			conf = "high"
		}
		return strings.ToUpper(m[1]) + "-" + m[3], conf, m[4]
	}
	for offset := 0; offset < len(s); {
		sub := s[offset:]
		loc := standardFindRe.FindStringSubmatchIndex(sub)
		if loc == nil || len(loc) < 12 {
			break
		}
		rawToken := sub[loc[2]:loc[3]]
		fullToken := strings.ToUpper(rawToken)
		prefix := strings.ToUpper(sub[loc[4]:loc[5]])
		sepChar := sub[loc[6]:loc[7]]
		digits := sub[loc[8]:loc[9]]
		trailing := strings.ToUpper(sub[loc[10]:loc[11]])
		next := offset + loc[3]
		if next <= offset {
			next = offset + 1
		}
		offset = next

		base := fullToken
		if trailing == "C" || trailing == "U" {
			base = fullToken[:len(fullToken)-1]
		}
		if standardPrefixBlacklist[prefix] || standardTokenBlacklist[fullToken] || standardTokenBlacklist[base] {
			continue
		}
		if len(prefix) == 2 && sepChar == "" && digits == "264" {
			continue
		}
		flag := ""
		if trailing == "C" || trailing == "U" {
			flag = trailing
			trailing = ""
		}
		conf := "low"
		switch {
		case sepChar == "-" || sepChar == "_":
			conf = "high"
		case sepChar == " " && len(prefix) >= 3:
			conf = "high"
		case len(prefix) >= 3:
			conf = "medium"
		}
		if conf == "low" {
			continue
		}
		return prefix + "-" + digits + trailing, conf, flag
	}
	// Short numbers (ABC-12) are only accepted with an explicit hyphen/underscore.
	if loc := standardShortRe.FindStringSubmatchIndex(s); loc != nil && len(loc) >= 10 {
		prefix := strings.ToUpper(s[loc[4]:loc[5]])
		digits := s[loc[8]:loc[9]]
		if !standardPrefixBlacklist[prefix] && len(prefix) >= 3 {
			return prefix + "-" + digits, "medium", ""
		}
	}
	return "", "", ""
}
