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

// TitleAlias defines a canonical replacement rule applied at the end of title cleaning.
type TitleAlias struct {
	Pattern   string `json:"pattern"`
	Canonical string `json:"canonical"`
}

// CleanOptions configures optional behaviors for CleanTitleWithOptions.
type CleanOptions struct {
	NormalizeSimplified bool         `json:"normalize_simplified"`
	Aliases             []TitleAlias `json:"aliases,omitempty"`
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
	serialCJKSetRe     = regexp.MustCompile(`(?i)^第\s*(\d{1,3})\s*(?:集|部|段|期|节|话|辑|篇|p)$`)
	serialSingleCharRe = regexp.MustCompile(`^([A-Za-z])$`)

	// Source tag helper patterns.
	leadingPrefixAtRe = regexp.MustCompile(`^\s*@([a-zA-Z0-9._\-\p{Han}]{2,32})`)
	leadingBracketRe  = regexp.MustCompile(`^\s*[【\[「『（(｟{]([^】\]」』）)｠}]+)[】\]」』）)｠}]`)
	domainExtractRe   = regexp.MustCompile(`(?i)(?:https?://)?(?:www\.)?([a-z0-9][a-z0-9\-]{0,40}(?:\.[a-z0-9\-]{1,30})*\.(?:com|net|cc|xyz|top|vip|cn|io|org|site|club|info|one|app|live|tv|la|me|to|co|pw|gg|ws|in|tw|hk|jp|uk|de|ru|biz|pro|sx|fm|bz|si|us|im|su|fun|icu|cyou|shop|work|link|online|space|world|tech|pub|moe|ac|sh))\b`)
	urlHostExtractRe  = regexp.MustCompile(`(?i)https?://(?:www\.)?([a-z0-9][a-z0-9.\-]{1,60}\.[a-z]{2,10})(?:[:/\s\]\)】）}?#]|$)`)
	wwwHostExtractRe  = regexp.MustCompile(`(?i)\bwww\.([a-z0-9][a-z0-9.\-]{1,60}\.[a-z]{2,10})(?:[:/\s\]\)】）}?#@]|$)`)
	domainAtHostRe    = regexp.MustCompile(`(?i)(?:^|[\s\[【(（])(?:https?://)?(?:www\.)?([a-z0-9][a-z0-9.\-]{0,40}\.[a-z]{2,10})\s*@`)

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

func buildWordListRegex(wordList []string, normalizeSimplified bool) *regexp.Regexp {
	if len(wordList) == 0 {
		return nil
	}
	tokens := make([]string, 0, len(wordList))
	seen := make(map[string]struct{}, len(wordList))
	for _, w := range wordList {
		t := strings.TrimSpace(w)
		if t == "" {
			continue
		}
		if normalizeSimplified {
			t = ToSimplified(t)
		}
		key := strings.ToLower(t)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		tokens = append(tokens, t)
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

func buildTokenRegex(words config.WordsConfig, normalizeSimplified bool) *regexp.Regexp {
	combined := make([]string, 0, len(words.AdWords)+len(words.TechTokens))
	combined = append(combined, words.AdWords...)
	combined = append(combined, words.TechTokens...)
	return buildWordListRegex(combined, normalizeSimplified)
}

func isAdBracketInner(inner string, words config.WordsConfig, normalizeSimplified bool) bool {
	lowerInner := strings.ToLower(inner)
	for _, hint := range words.BracketHints {
		h := strings.TrimSpace(hint)
		if normalizeSimplified && h != "" {
			h = ToSimplified(h)
		}
		if h != "" && strings.Contains(lowerInner, strings.ToLower(h)) {
			return true
		}
	}
	if builtinBracketHint.MatchString(inner) {
		return true
	}
	// If bracket contains a domain/URL without a following "@title" payload, treat the whole bracket as site spam.
	if !domainAtRe.MatchString(inner) && (urlRe.MatchString(inner) || wwwDomainRe.MatchString(inner) || domainRe.MatchString(inner)) {
		return true
	}
	return false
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

func isASCIIAlnum(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func applyTitleAliases(text string, aliases []TitleAlias, normalizeSimplified bool) string {
	if text == "" || len(aliases) == 0 {
		return text
	}

	type normalizedAlias struct {
		pattern   string
		canonical string
		lowerPat  string
		runeLen   int
	}
	valid := make([]normalizedAlias, 0, len(aliases))
	for _, a := range aliases {
		pat := strings.TrimSpace(norm.NFKC.String(a.Pattern))
		canon := strings.TrimSpace(norm.NFKC.String(a.Canonical))
		if pat == "" || canon == "" {
			continue
		}
		if normalizeSimplified {
			pat = ToSimplified(pat)
			canon = ToSimplified(canon)
		}
		valid = append(valid, normalizedAlias{
			pattern:   pat,
			canonical: canon,
			lowerPat:  strings.ToLower(pat),
			runeLen:   len([]rune(pat)),
		})
	}
	if len(valid) == 0 {
		return text
	}

	// Longest pattern first so more specific aliases take priority over shorter prefixes.
	sort.SliceStable(valid, func(i, j int) bool {
		return valid[i].runeLen > valid[j].runeLen
	})

	lookup := make(map[string]normalizedAlias, len(valid))
	escaped := make([]string, 0, len(valid))
	for _, a := range valid {
		if _, dup := lookup[a.lowerPat]; dup {
			continue
		}
		lookup[a.lowerPat] = a
		escaped = append(escaped, regexp.QuoteMeta(a.pattern))
	}
	if len(escaped) == 0 {
		return text
	}

	re := regexp.MustCompile(`(?i)(?:` + strings.Join(escaped, "|") + `)`)
	locs := re.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return text
	}

	var b strings.Builder
	b.Grow(len(text))
	cursor := 0
	for _, loc := range locs {
		start, end := loc[0], loc[1]
		if start < cursor {
			continue
		}
		b.WriteString(text[cursor:start])
		matched := text[start:end]
		a, ok := lookup[strings.ToLower(matched)]
		if !ok {
			b.WriteString(matched)
			cursor = end
			continue
		}

		// Protect ASCII word interiors when pattern starts/ends with ASCII alphanumeric characters.
		asciiConflict := false
		if len(a.pattern) > 0 && isASCIIAlnum(a.pattern[0]) && start > 0 && isASCIIAlnum(text[start-1]) {
			asciiConflict = true
		}
		if len(a.pattern) > 0 && isASCIIAlnum(a.pattern[len(a.pattern)-1]) && end < len(text) && isASCIIAlnum(text[end]) {
			asciiConflict = true
		}

		// Avoid double-expanding when text already contains the canonical form around this match
		// (e.g. alias "玩偶" -> "玩偶姐姐" on text already containing "玩偶姐姐",
		// or Traditional alias "麻豆" -> "麻豆傳媒" on "麻豆传媒 沈娜娜").
		alreadyCanonical := false
		lowerCanon := strings.ToLower(a.canonical)
		if len(lowerCanon) == len(a.canonical) && a.lowerPat != "" {
			for searchFrom := 0; searchFrom <= len(lowerCanon)-len(a.lowerPat); {
				idx := strings.Index(lowerCanon[searchFrom:], a.lowerPat)
				if idx < 0 {
					break
				}
				off := searchFrom + idx
				canonStart := start - off
				canonEnd := canonStart + len(a.canonical)
				if canonStart >= 0 && canonEnd <= len(text) && strings.EqualFold(text[canonStart:canonEnd], a.canonical) {
					alreadyCanonical = true
					break
				}
				searchFrom = off + 1
			}
		}

		if asciiConflict || alreadyCanonical {
			b.WriteString(matched)
		} else {
			b.WriteString(a.canonical)
		}
		cursor = end
	}
	b.WriteString(text[cursor:])
	return strings.TrimSpace(spaceRe.ReplaceAllString(b.String(), " "))
}

// CleanTitle cleans a noisy CN file/folder name into concise keywords without date clutter.
func CleanTitle(raw string, maxLen int, words config.WordsConfig) string {
	return CleanTitleWithOptions(raw, maxLen, words, CleanOptions{NormalizeSimplified: true})
}

// CleanTitleWithOptions cleans a noisy CN file/folder name with configurable Traditional->Simplified
// normalization and canonical alias replacements.
func CleanTitleWithOptions(raw string, maxLen int, words config.WordsConfig, opts CleanOptions) string {
	if maxLen <= 0 {
		maxLen = 60
	}
	if words.AdWords == nil && words.BracketHints == nil && words.TechTokens == nil {
		words = config.DefaultWords()
	}

	stem, _ := stripKnownExt(raw)
	originalStem := stem
	text := norm.NFKC.String(stem)
	if opts.NormalizeSimplified {
		text = ToSimplified(text)
	}
	adTokRe := buildWordListRegex(words.AdWords, opts.NormalizeSimplified)
	customTokRe := buildTokenRegex(words, opts.NormalizeSimplified)

	// 1) Strip ad-brackets FIRST (before stripDomains removes domain hints inside brackets),
	// and capture adStrippedStem right after ad-brackets, domains, and ad-words removal
	// so fallback on date/pure-number filenames never resurrects ad domains!
	text = bracketRe.ReplaceAllStringFunc(text, func(match string) string {
		sub := bracketRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return " "
		}
		inner := sub[1]
		if isAdBracketInner(inner, words, opts.NormalizeSimplified) {
			return " "
		}
		innerNoAd := stripDomains(inner)
		if adTokRe != nil {
			innerNoAd = adTokRe.ReplaceAllString(innerNoAd, " ")
		}
		if strings.TrimSpace(sepRe.ReplaceAllString(innerNoAd, " ")) == "" {
			return " "
		}
		return match
	})

	adStripped := stripDomains(text)
	if adTokRe != nil {
		adStripped = adTokRe.ReplaceAllString(adStripped, " ")
	}
	adStrippedStem := strings.Trim(strings.TrimSpace(spaceRe.ReplaceAllString(adStripped, " ")), " _-")

	// Clean remaining non-ad brackets.
	text = bracketRe.ReplaceAllStringFunc(text, func(match string) string {
		sub := bracketRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return " "
		}
		cleanedInner := cleanTextPass(sub[1], customTokRe, true, true)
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
		text = adStrippedStem
	}
	if text == "" {
		text = strings.TrimSpace(spaceRe.ReplaceAllString(originalStem, " "))
	}

	if len(opts.Aliases) > 0 {
		text = applyTitleAliases(text, opts.Aliases, opts.NormalizeSimplified)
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
	return ParseSerialVideoWithOptions(name, words, true)
}

// ParseSerialVideoWithOptions parses a serial/episode filename with optional Traditional->Simplified normalization.
func ParseSerialVideoWithOptions(name string, words config.WordsConfig, normalizeSimplified bool) SerialInfo {
	if words.AdWords == nil && words.BracketHints == nil && words.TechTokens == nil {
		words = config.DefaultWords()
	}
	stem, _ := stripKnownExt(name)
	text := norm.NFKC.String(stem)
	if normalizeSimplified {
		text = ToSimplified(text)
	}
	customTokRe := buildTokenRegex(words, normalizeSimplified)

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
			if normalizeSimplified && h != "" {
				h = ToSimplified(h)
			}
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
	case "上", "上集", "上部", "上辑", "上篇":
		return SerialInfo{IsSerial: true, Order: 1, Label: "上", CustomLabel: true}
	case "中", "中集", "中部", "中辑", "中篇":
		return SerialInfo{IsSerial: true, Order: 2, Label: "中", CustomLabel: true}
	case "下", "下集", "下部", "下辑", "下篇":
		return SerialInfo{IsSerial: true, Order: 3, Label: "下", CustomLabel: true}
	case "前篇", "前集":
		return SerialInfo{IsSerial: true, Order: 1, Label: "前篇", CustomLabel: true}
	case "后篇", "后集":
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

// ExtractSourceTag extracts a normalized lowercase domain (e.g. "sehuatang.org"),
// "@tag" prefix, or leading spam bracket site label from raw. Returns "" if none found.
func ExtractSourceTag(raw string) string {
	stem, _ := stripKnownExt(raw)
	text := strings.TrimSpace(ToSimplified(norm.NFKC.String(stem)))
	if text == "" {
		return ""
	}

	// 1. Explicit URL, domain@, www.domain, or recognized domain TLD
	for _, re := range []*regexp.Regexp{urlHostExtractRe, domainAtHostRe, wwwHostExtractRe, domainExtractRe} {
		if m := re.FindStringSubmatch(text); len(m) >= 2 {
			host := strings.ToLower(strings.TrimSpace(m[1]))
			host = strings.TrimPrefix(host, "www.")
			host = strings.Trim(host, ".@/")
			if host != "" && strings.Contains(host, ".") {
				return host
			}
		}
	}

	// 2. Leading @tag or tag@ prefix
	if m := leadingPrefixAtRe.FindStringSubmatch(text); len(m) >= 2 {
		tag := strings.ToLower(strings.TrimSpace(m[1]))
		if tag != "" {
			return "@" + tag
		}
	}
	if m := leadingAtTagRe.FindString(text); m != "" {
		tag := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(m), "@")))
		if tag != "" {
			return tag + "@"
		}
	}

	// 3. Leading spam bracket site label
	if m := leadingBracketRe.FindStringSubmatch(text); len(m) >= 2 {
		inner := strings.TrimSpace(spaceRe.ReplaceAllString(m[1], " "))
		if inner != "" && isSpamBracketLabel(inner) {
			return strings.ToLower(inner)
		}
	}

	return ""
}

func isSpamBracketLabel(inner string) bool {
	if builtinBracketHint.MatchString(inner) {
		return true
	}
	lower := strings.ToLower(inner)
	for _, hint := range config.DefaultWords().BracketHints {
		h := strings.TrimSpace(hint)
		if h != "" && strings.Contains(lower, strings.ToLower(h)) {
			return true
		}
	}
	return false
}

// MatchBlockedSource checks raw and Traditional->Simplified forms of names case-insensitively
// against blocked source rules, returning the first matched rule or "".
func MatchBlockedSource(names []string, blocked []string) string {
	if len(names) == 0 || len(blocked) == 0 {
		return ""
	}
	type normName struct {
		raw  string
		simp string
	}
	prepared := make([]normName, 0, len(names))
	for _, n := range names {
		if strings.TrimSpace(n) == "" {
			continue
		}
		nfkc := norm.NFKC.String(n)
		prepared = append(prepared, normName{
			raw:  strings.ToLower(nfkc),
			simp: strings.ToLower(ToSimplified(nfkc)),
		})
	}
	if len(prepared) == 0 {
		return ""
	}

	for _, rule := range blocked {
		trimmed := strings.TrimSpace(rule)
		if trimmed == "" {
			continue
		}
		ruleNFKC := norm.NFKC.String(trimmed)
		ruleLower := strings.ToLower(ruleNFKC)
		ruleSimp := strings.ToLower(ToSimplified(ruleNFKC))
		for _, item := range prepared {
			if strings.Contains(item.raw, ruleLower) ||
				strings.Contains(item.simp, ruleLower) ||
				strings.Contains(item.simp, ruleSimp) {
				return trimmed
			}
		}
	}
	return ""
}

// ComputeCNFingerprint computes a stable duplicate-detection fingerprint for a CN item.
// Returns "" if cleanTitle is empty, "未命名视频", or has fewer than 4 runes after stripping spaces.
func ComputeCNFingerprint(rawName, cleanTitle string) string {
	trimmed := strings.TrimSpace(cleanTitle)
	if trimmed == "" || trimmed == "未命名视频" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	runeCount := 0
	for _, r := range trimmed {
		if unicode.IsSpace(r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
		runeCount++
	}
	if runeCount < 4 {
		return ""
	}
	date, _ := ExtractDate(norm.NFKC.String(rawName))
	return "cn:" + b.String() + ":" + date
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
