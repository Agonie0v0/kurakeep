package cleaner

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"golang.org/x/text/unicode/norm"
)

// VideoCandidate represents a candidate video file inside a resource folder or entry.
type VideoCandidate struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
}

var videoExts = map[string]struct{}{
	".mp4": {}, ".mkv": {}, ".avi": {}, ".mov": {}, ".wmv": {},
	".ts": {}, ".m2ts": {}, ".flv": {}, ".webm": {}, ".rmvb": {},
	".mpg": {}, ".mpeg": {}, ".m4v": {}, ".3gp": {},
}

var knownMediaExts = map[string]struct{}{
	".mp4": {}, ".mkv": {}, ".avi": {}, ".mov": {}, ".wmv": {},
	".ts": {}, ".m2ts": {}, ".flv": {}, ".webm": {}, ".rmvb": {},
	".mpg": {}, ".mpeg": {}, ".m4v": {}, ".3gp": {},
	".srt": {}, ".ass": {}, ".ssa": {}, ".vtt": {}, ".sub": {}, ".idx": {},
	".nfo": {}, ".jpg": {}, ".jpeg": {}, ".png": {}, ".webp": {}, ".gif": {},
	".iso": {}, ".rar": {}, ".zip": {}, ".7z": {}, ".torrent": {}, ".strm": {},
	".txt": {}, ".url": {}, ".html": {}, ".htm": {},
}

var genericDirNames = map[string]struct{}{
	"新建文件夹": {}, "新建文件夾": {}, "new folder": {}, "下载": {}, "download": {},
	"未命名": {}, "untitled": {}, "资源": {}, "视频": {}, "影片": {},
}

var (
	urlRe          = regexp.MustCompile(`(?i)https?://[^\s\]\)】）}]+`)
	domainAtRe     = regexp.MustCompile(`(?i)(?:^|[\s\[【(（])(?:https?://)?(?:www\.)?[a-z0-9][a-z0-9.\-]{0,40}\.[a-z]{2,10}\s*@`)
	leadingAtTagRe = regexp.MustCompile(`(?i)^\s*[a-z0-9][a-z0-9._\-]{1,30}\s*@`)
	wwwDomainRe    = regexp.MustCompile(`(?i)\bwww\.[a-z0-9][a-z0-9\-]{0,40}(?:\.[a-z0-9\-]{1,30})*\.[a-z]{2,10}(?:/[^\s\]\)】）}]*)?`)
	domainRe       = regexp.MustCompile(`(?i)\b[a-z0-9][a-z0-9\-]{1,30}\.(?:com|net|cc|xyz|top|vip|cn|io|org|site|club|info|one|app|live|tv|la|me|to|co|pw|gg|ws|in|tw|hk|jp|uk|de|ru|biz|pro|sx|fm|bz|si|us|im|su|fun|icu|cyou|shop|work|link|online|space|world|tech|pub|moe|ac|sh)\b(?:/[^\s\]\)】）}]*)?`)

	// Built-in technical spec & edition stripping (effective even when DB stores older custom word lists).
	builtinFrameRateRe = regexp.MustCompile(`(?i)(^|[^0-9])(?:24|25|30|48|50|60|90|120|144|240)\s*(?:fps\b|hz\b|帧率|帧)`)
	builtinResCodecRe  = regexp.MustCompile(`(?i)\b(?:480[pi]|720[pi]|1080[pi]|1440[pi]|2160[pi]|4320[pi]|(?:ai\s*)?(?:2k|4k|8k)|\d{3,4}x\d{3,4}|10bit|8bit|hdr10?|x\.?26[45]|h\.?26[45]|hevc|avc|av1|aac|ac3|dts|flac|web-?dl|webrip|bluray|bdrip|dvdrip|hdrip|hdtv|remux|60fps|30fps|120fps)\b`)
	builtinCNTechRe    = regexp.MustCompile(`(?i)(?:AI高清修复版?|AI超清修复版?|AI修复版?|AI增强版?|高清修复版?|超清修复版?|4K修复版?|修复版|重制版|增强版|补帧版|插帧版|精修版|典藏版|珍藏版|无水印版?|去水印版?|未删减版?|无删减版?|完整无删减|完整版|高清版|超清版|蓝光原盘|蓝光版?|原画质|原画版?|纯享版|纯净版|加长版|国语中字|中文字幕|双语字幕|超高码率|高码率|高画质|补帧|插帧|超清|高清)`)
	builtinBracketHint = regexp.MustCompile(`(?i)(?:永久地址|最新地址|发布页|最新域名|防走失|防屏蔽|论坛|社区|98堂|色花堂)`)

	// Group 1: full date; Group 2/3/4: separated Y/M/D; Group 5/6/7: compact Y/M/D
	dateRe      = regexp.MustCompile(`(?:^|[^0-9])((20\d{2})[-年./](1[0-2]|0?[1-9])[-月./](3[01]|[12]\d|0?[1-9])日?|(20\d{2})(1[0-2]|0[1-9])(3[01]|[12]\d|0[1-9]))(?:$|[^0-9])`)
	yearMonthRe = regexp.MustCompile(`(?:^|[^0-9])((20\d{2})\s*年\s*(1[0-2]|0?[1-9])\s*月)`)
	shortDateRe = regexp.MustCompile(`(?:^|[^0-9])((1[0-2]|0?[1-9])月(3[01]|[12]\d|0?[1-9])[日号])`)
	// Leading promotional prefixes stripped only from the beginning of the remaining title body.
	leadingPromoRe = regexp.MustCompile(`^(?:最新新作|重磅新作|最新首发|重磅首发|独家首发|全网首发|网盘首发|最新流出|内部流出|会员专享|付费资源|精品推荐|强烈推荐|每日更新|免费观看|在线观看|合集下载|新作|新片|首发|独家|最新|重磅)`)

	// Serial filename patterns (when subfiles inside a named folder are purely numbered/indexed).
	serialDigitsRe     = regexp.MustCompile(`^(\d{1,3})$`)
	serialPrefixRe     = regexp.MustCompile(`(?i)^(?:p|ep|part|cd|disc|no|vol|vid|mov|img|rec|video|clip|file|ch|v|seg|segment|cut)\s*(\d{1,3})$`)
	serialCJKSetRe     = regexp.MustCompile(`(?i)^第\s*(\d{1,3})\s*(?:集|部|段|期|节|话|p)$`)
	serialSingleCharRe = regexp.MustCompile(`^([A-Za-z])$`)

	// Machine-generated noise patterns stripped before sepRe destroys delimiters.
	uuidRe         = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})(?:$|[^a-z0-9])`)
	timecodeRe     = regexp.MustCompile(`(?:^|[^0-9])(\d{1,2}[.:_-][0-5]\d[.:_-][0-5]\d(?:[.,_-]\d{1,4})?)(?:$|[^0-9])`)
	numericChainRe = regexp.MustCompile(`(?:^|[^0-9])(\d{2,4}[._\-]\d{2,4}[._\-]\d{2,4}(?:[._\-]\d{1,4})*)(?:$|[^0-9])`)
	deviceExportRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])((?:mmexport|wx_camera|rpreplay_final|screenrecorder|douyin|kuaishou|lv_\d+|share)[._\-]?\d{6,}|(?:s?vid|img|mov|pxl|dsc)[._\-]\d{8}[._\-]\d{4,6}(?:[._\-]\d{1,4})?)(?:$|[^a-z0-9])`)
	clipSegRe      = regexp.MustCompile(`(?i)(?:^|[\s._\-—–])((?:seg(?:ment)?|cut|clip|chunk)[._\-]?\d{1,4}|merged|trimmed|losslesscut)(?:$|[\s._\-—–])`)

	bracketRe = regexp.MustCompile(`[【\[「『（(｟{]([^】\]」』）)｠}]*)[】\]」』）)｠}]`)
	emojiRe   = regexp.MustCompile(`[\x{1F000}-\x{1FAFF}\x{2600}-\x{27BF}\x{2190}-\x{21FF}\x{FE0F}\x{200D}]`)
	sepRe     = regexp.MustCompile(`[._\-—–·•|/\\:：;；,，、~～!！?？'"“”‘’#@*＊+]+`)
	spaceRe   = regexp.MustCompile(`\s+`)
)

func stripKnownExt(name string) (stem string, ext string) {
	trimmed := strings.TrimSpace(name)
	idx := strings.LastIndex(trimmed, ".")
	if idx > 0 {
		candidate := strings.ToLower(trimmed[idx:])
		if _, ok := knownMediaExts[candidate]; ok {
			return trimmed[:idx], candidate
		}
	}
	return trimmed, ""
}

func stripAnyExt(name string) (stem string, ext string) {
	idx := strings.LastIndex(name, ".")
	if idx > 0 {
		return name[:idx], strings.ToLower(name[idx:])
	}
	return name, ""
}

// IsVideo reports whether name has a supported video extension (case-insensitive).
func IsVideo(name string) bool {
	_, ext := stripAnyExt(strings.TrimSpace(name))
	_, ok := videoExts[ext]
	return ok
}

// ExtractDate extracts the first YYYY-MM-DD date from text and returns (date, rest).
// If no date is found, date is "" and rest is the original text.
func ExtractDate(text string) (date string, rest string) {
	loc := dateRe.FindStringSubmatchIndex(text)
	if loc == nil {
		return "", text
	}
	dateStart, dateEnd := loc[2], loc[3]
	var yStr, mStr, dStr string
	if loc[4] >= 0 {
		yStr = text[loc[4]:loc[5]]
		mStr = text[loc[6]:loc[7]]
		dStr = text[loc[8]:loc[9]]
	} else {
		yStr = text[loc[10]:loc[11]]
		mStr = text[loc[12]:loc[13]]
		dStr = text[loc[14]:loc[15]]
	}
	mo, err1 := strconv.Atoi(mStr)
	da, err2 := strconv.Atoi(dStr)
	if err1 != nil || err2 != nil {
		return "", text
	}
	date = fmt.Sprintf("%s-%02d-%02d", yStr, mo, da)
	rest = strings.TrimSpace(text[:dateStart] + " " + text[dateEnd:])
	return date, rest
}

func stripDates(text string) string {
	for i := 0; i < 4; i++ {
		d, rest := ExtractDate(text)
		if d == "" {
			break
		}
		text = rest
	}
	for i := 0; i < 4; i++ {
		loc := yearMonthRe.FindStringSubmatchIndex(text)
		if loc == nil {
			break
		}
		text = strings.TrimSpace(text[:loc[2]] + " " + text[loc[3]:])
	}
	for i := 0; i < 4; i++ {
		loc := shortDateRe.FindStringSubmatchIndex(text)
		if loc == nil {
			break
		}
		text = strings.TrimSpace(text[:loc[2]] + " " + text[loc[3]:])
	}
	return text
}

func buildTokenRegex(words config.WordsConfig) *regexp.Regexp {
	tokens := make([]string, 0, len(words.AdWords)+len(words.TechTokens))
	for _, w := range words.AdWords {
		if t := strings.TrimSpace(w); t != "" {
			tokens = append(tokens, t)
		}
	}
	for _, w := range words.TechTokens {
		if t := strings.TrimSpace(w); t != "" {
			tokens = append(tokens, t)
		}
	}
	sort.SliceStable(tokens, func(i, j int) bool {
		return len([]rune(tokens[i])) > len([]rune(tokens[j]))
	})
	if len(tokens) == 0 {
		return nil
	}
	escaped := make([]string, len(tokens))
	for i, tok := range tokens {
		escaped[i] = regexp.QuoteMeta(tok)
	}
	return regexp.MustCompile(`(?i)(?:` + strings.Join(escaped, "|") + `)`)
}

func stripDomains(s string) string {
	s = urlRe.ReplaceAllString(s, " ")
	for i := 0; i < 3; i++ {
		next := domainAtRe.ReplaceAllString(s, " ")
		if next == s {
			break
		}
		s = next
	}
	s = leadingAtTagRe.ReplaceAllString(s, " ")
	s = wwwDomainRe.ReplaceAllString(s, " ")
	s = domainRe.ReplaceAllString(s, " ")
	return s
}

func stripNoise(s string, customTokRe *regexp.Regexp) string {
	s = stripDomains(s)
	s = builtinFrameRateRe.ReplaceAllString(s, "${1} ")
	s = builtinResCodecRe.ReplaceAllString(s, " ")
	s = builtinCNTechRe.ReplaceAllString(s, " ")
	if customTokRe != nil {
		s = customTokRe.ReplaceAllString(s, " ")
	}
	return s
}

func stripCaptureGroup1(s string, re *regexp.Regexp) string {
	for {
		loc := re.FindStringSubmatchIndex(s)
		if loc == nil || len(loc) < 4 || loc[2] < 0 || loc[3] <= loc[2] {
			break
		}
		s = s[:loc[2]] + " " + s[loc[3]:]
	}
	return s
}

// stripPreDateNoise removes UUIDs and device export tokens before stripDates so
// dateRe does not amputate an embedded YYYYMMDD out of VID_20250311_153022_1 or a UUID.
func stripPreDateNoise(s string) string {
	s = stripCaptureGroup1(s, uuidRe)
	s = stripCaptureGroup1(s, deviceExportRe)
	return s
}

func stripMachineNoise(s string, stripClipSeg bool) string {
	s = stripPreDateNoise(s)
	s = stripCaptureGroup1(s, timecodeRe)
	s = stripCaptureGroup1(s, numericChainRe)
	if stripClipSeg {
		s = stripCaptureGroup1(s, clipSegRe)
	}
	return s
}

func isGarbageToken(tok string) bool {
	if tok == "" {
		return false
	}
	allDigits := true
	allHex := true
	hasDigit := false
	hasHexLetter := false
	transitions := 0
	prevIsDigit := false

	for i := 0; i < len(tok); i++ {
		b := tok[i]
		isDigit := b >= '0' && b <= '9'
		isLetter := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
		if !isDigit && !isLetter {
			return false
		}
		if !isDigit {
			allDigits = false
		} else {
			hasDigit = true
		}
		isHex := isDigit || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
		if !isHex {
			allHex = false
		} else if !isDigit {
			hasHexLetter = true
		}
		if i > 0 && isDigit != prevIsDigit {
			transitions++
		}
		prevIsDigit = isDigit
	}

	if allDigits && len(tok) >= 6 {
		return true
	}
	if len(tok) >= 8 {
		if allHex && hasDigit && hasHexLetter {
			return true
		}
		if transitions >= 3 {
			return true
		}
	}
	return false
}

func stripGarbageTokens(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	kept := make([]string, 0, len(fields))
	for _, tok := range fields {
		if !isGarbageToken(tok) {
			kept = append(kept, tok)
		}
	}
	return strings.Join(kept, " ")
}

func cleanTextPass(s string, customTokRe *regexp.Regexp, stripClipSeg, filterGarbage bool) string {
	s = stripNoise(s, customTokRe)
	s = stripPreDateNoise(s)
	s = stripDates(s)
	s = stripMachineNoise(s, stripClipSeg)
	s = emojiRe.ReplaceAllString(s, " ")
	s = sepRe.ReplaceAllString(s, " ")
	s = strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
	if filterGarbage {
		s = stripGarbageTokens(s)
	}
	return s
}

// CleanTitle cleans a noisy CN file/folder name into concise keywords without date clutter.
func CleanTitle(raw string, maxLen int, words config.WordsConfig) string {
	if maxLen <= 0 {
		maxLen = 60
	}
	if words.AdWords == nil && words.BracketHints == nil && words.TechTokens == nil {
		words = config.DefaultWords()
	}

	stem, _ := stripKnownExt(raw)
	originalStem := stem
	text := norm.NFKC.String(stem)
	customTokRe := buildTokenRegex(words)

	// 1) Brackets FIRST (before stripDomains removes domain hints inside brackets):
	// drop whole block if hint/domain matches or if stripping noise/dates leaves it empty.
	text = bracketRe.ReplaceAllStringFunc(text, func(match string) string {
		sub := bracketRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return " "
		}
		inner := sub[1]
		lowerInner := strings.ToLower(inner)
		for _, hint := range words.BracketHints {
			h := strings.TrimSpace(hint)
			if h != "" && strings.Contains(lowerInner, strings.ToLower(h)) {
				return " "
			}
		}
		if builtinBracketHint.MatchString(inner) {
			return " "
		}
		// If bracket contains a domain/URL without a following "@title" payload, treat the whole bracket as site spam.
		if !domainAtRe.MatchString(inner) && (urlRe.MatchString(inner) || wwwDomainRe.MatchString(inner) || domainRe.MatchString(inner)) {
			return " "
		}
		cleanedInner := cleanTextPass(inner, customTokRe, true, true)
		if cleanedInner == "" {
			return " "
		}
		return " " + cleanedInner + " "
	})

	// 2) Strip domains/tech specs, dates, machine noise, emojis/separators, and meaningless numeric/hash tokens
	text = cleanTextPass(text, customTokRe, true, true)

	// 5) Strip leading promo words (e.g. 新作/最新/首发) without touching middle plot text
	for i := 0; i < 3; i++ {
		next := strings.TrimSpace(leadingPromoRe.ReplaceAllString(text, ""))
		next = strings.Trim(next, " -")
		if next == text {
			break
		}
		text = next
	}

	if text == "" {
		text = strings.TrimSpace(spaceRe.ReplaceAllString(originalStem, " "))
	}

	runes := []rune(text)
	if len(runes) > maxLen {
		text = strings.TrimRightFunc(string(runes[:maxLen]), unicode.IsSpace)
	}
	return text
}

// SerialInfo describes a video filename that carries only an episode/index marker rather than full title keywords.
type SerialInfo struct {
	IsSerial    bool   `json:"is_serial"`
	Order       int    `json:"order"`
	Label       string `json:"label"`
	CustomLabel bool   `json:"custom_label"`
}

// ParseSerialVideo reports whether a video filename is purely an index/episode label (e.g. 01.mp4, P2.mp4, 第1集.mp4, 上.mp4).
func ParseSerialVideo(name string, words config.WordsConfig) SerialInfo {
	if words.AdWords == nil && words.BracketHints == nil && words.TechTokens == nil {
		words = config.DefaultWords()
	}
	stem, _ := stripKnownExt(name)
	text := norm.NFKC.String(stem)
	customTokRe := buildTokenRegex(words)

	// Drop spam/domain brackets, keep content of ordinary brackets (e.g. [01] or (P2)) for index extraction.
	text = bracketRe.ReplaceAllStringFunc(text, func(match string) string {
		sub := bracketRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return " "
		}
		inner := sub[1]
		lowerInner := strings.ToLower(inner)
		for _, hint := range words.BracketHints {
			h := strings.TrimSpace(hint)
			if h != "" && strings.Contains(lowerInner, strings.ToLower(h)) {
				return " "
			}
		}
		if builtinBracketHint.MatchString(inner) {
			return " "
		}
		if !domainAtRe.MatchString(inner) && (urlRe.MatchString(inner) || wwwDomainRe.MatchString(inner) || domainRe.MatchString(inner)) {
			return " "
		}
		return " " + inner + " "
	})

	text = cleanTextPass(text, customTokRe, false, false)
	if text == "" {
		return SerialInfo{}
	}

	if m := serialDigitsRe.FindStringSubmatch(text); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 0 && n <= 999 {
			return SerialInfo{IsSerial: true, Order: n}
		}
	}
	if m := serialPrefixRe.FindStringSubmatch(text); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 0 && n <= 999 {
			return SerialInfo{IsSerial: true, Order: n}
		}
	}
	if m := serialCJKSetRe.FindStringSubmatch(text); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 0 && n <= 999 {
			return SerialInfo{IsSerial: true, Order: n}
		}
	}

	switch text {
	case "上", "上集", "上部":
		return SerialInfo{IsSerial: true, Order: 1, Label: "上", CustomLabel: true}
	case "中", "中集", "中部":
		return SerialInfo{IsSerial: true, Order: 2, Label: "中", CustomLabel: true}
	case "下", "下集", "下部":
		return SerialInfo{IsSerial: true, Order: 3, Label: "下", CustomLabel: true}
	case "前篇":
		return SerialInfo{IsSerial: true, Order: 1, Label: "前篇", CustomLabel: true}
	case "后篇":
		return SerialInfo{IsSerial: true, Order: 2, Label: "后篇", CustomLabel: true}
	}

	if m := serialSingleCharRe.FindStringSubmatch(text); len(m) == 2 {
		upper := strings.ToUpper(m[1])
		return SerialInfo{
			IsSerial:    true,
			Order:       int(upper[0]-'A') + 1,
			Label:       upper,
			CustomLabel: true,
		}
	}

	return SerialInfo{}
}

// FormatSerialLabel renders a normalized file suffix label for serial subfiles (e.g. 01, 02, 上, A).
func FormatSerialLabel(info SerialInfo, padWidth int) string {
	if !info.IsSerial {
		return ""
	}
	if info.CustomLabel && info.Label != "" {
		return info.Label
	}
	if padWidth < 2 {
		padWidth = 2
	}
	return fmt.Sprintf("%0*d", padWidth, info.Order)
}

// IsGenericDirName reports whether dirName is a generic placeholder without useful title keywords.
func IsGenericDirName(dirName string) bool {
	trimmed := strings.TrimSpace(dirName)
	if trimmed == "" {
		return true
	}
	_, isGeneric := genericDirNames[strings.ToLower(trimmed)]
	return isGeneric
}

// ChooseTitleSource prefers dirName when it is informative and not a generic folder placeholder.
func ChooseTitleSource(dirName, videoName string) string {
	if !IsGenericDirName(dirName) {
		return dirName
	}
	return videoName
}

// PickMainVideo returns the largest qualifying video candidate at or above minSizeBytes.
func PickMainVideo(files []VideoCandidate, minSizeBytes int64) *VideoCandidate {
	var best *VideoCandidate
	for i := range files {
		f := files[i]
		if !IsVideo(f.Name) || f.Size < minSizeBytes {
			continue
		}
		if best == nil || f.Size > best.Size {
			copyItem := f
			best = &copyItem
		}
	}
	return best
}
