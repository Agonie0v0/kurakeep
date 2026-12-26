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

const commonDomainTLDs = `online|group|store|space|world|today|cloud|click|adult|video|movie|film|info|mobi|site|asia|buzz|club|live|link|life|news|wiki|work|zone|cool|plus|best|love|sexy|porn|pics|shop|tech|cyou|wang|team|com|net|org|biz|top|vip|xyz|cfd|lol|lat|ink|fun|icu|pro|win|bid|red|kim|one|pub|run|moe|acg|ren|xin|ltd|xxx|sex|cam|tube|app|cc|la|cn|io|me|to|co|pw|gg|ws|in|tw|hk|jp|uk|de|ru|sx|fm|bz|si|us|im|su|ac|sh|vc|cx|li|st|so|is|ms|nu|eu|tv`

var (
	urlRe          = regexp.MustCompile(`(?i)https?://(?:www\.)?[a-z0-9][a-z0-9.\-]{0,60}\.[a-z]{2,10}(?::\d{2,5})?(?:/[a-z0-9._~:/?#\[\]!$&'()*+,;=%\-]*)?(?:\s*[@＠])?`)
	wwwDomainAtRe  = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(www\.[a-z0-9][a-z0-9\-]{0,30}(?:\.[a-z0-9\-]{1,24})*\.[a-z]{2,10}\s*[@＠])`)
	domainAtRe     = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])([a-z0-9][a-z0-9\-]{0,30}(?:\.[a-z0-9\-]{1,24})*\.[a-z]{2,10}\s*[@＠])`)
	leadingAtTagRe = regexp.MustCompile(`(?i)^\s*[a-z0-9][a-z0-9._\-]{1,30}\s*[@＠]`)
	wwwDomainRe    = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(www\.[a-z0-9][a-z0-9\-]{0,40}(?:\.[a-z0-9\-]{1,30})*\.[a-z]{2,10}(?:/[a-z0-9._~:/?#\[\]!$&'()*+,;=%\-]*)?)(?:$|[^a-z0-9])`)
	domainRe       = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])((?:[a-z0-9][a-z0-9\-]{0,20}\.[a-z0-9][a-z0-9\-]{0,30}|[a-z0-9][a-z0-9\-]{1,30})\.(?:` + commonDomainTLDs + `)(?:/[a-z0-9._~:/?#\[\]!$&'()*+,;=%\-]*)?)(?:$|[^a-z0-9])`)

	// Built-in technical spec & edition stripping (effective even when DB stores older custom word lists).
	mediaDurationCJKRe      = regexp.MustCompile(`(?:^|[^0-9])(\d{1,2}\s*(?:小时|小時|时|時)\s*\d{1,2}\s*分(?:\s*\d{1,2}\s*秒)?|\d{1,3}\s*分\s*\d{1,2}\s*秒)(?:$|[^0-9])`)
	mediaFileSizeRe         = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(\d+(?:\.\d+)?\s*(?:TB|GB|MB|KB|TiB|GiB|MiB|KiB)|\d+\.\d+\s*[GM])(?:$|[^a-z0-9])`)
	builtinFrameRateASCIIRe = regexp.MustCompile(`(?i)(?:^|[^0-9])((?:24|25|30|48|50|60|90|120|144|240)\s*(?:fps|hz))(?:$|[^a-z0-9])`)
	builtinFrameRateCJKRe   = regexp.MustCompile(`(?i)(?:^|[^0-9])((?:24|25|30|48|50|60|90|120|144|240)\s*(?:帧率|帧))`)
	builtinResCodecRe       = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])((?:480[pi]|540[pi]|720[pi]|1080[pi]|1440[pi]|2160[pi]|4320[pi]|(?:ai\s*)?(?:2k|4k|8k)|\d{3,4}[x×]\d{3,4}|10bit|8bit|hdr10\+?|uhd|fhd|topaz|x\.?26[45]|h\.?26[45]|hevc|avc|av1|aac|ac3|dts|flac|web-?dl|webrip|blu-?ray|bdrip|dvdrip|hdrip|hdtv|remux))(?:$|[^a-z0-9])`)
	builtinCNTechRe         = regexp.MustCompile(`(?i)(?:AI画质增强版?|AI高清修复版?|AI超清修复版?|AI增强(?:[248]K)?版?|AI修复(?:[248]K)?版?|AI超分(?:[248]K)?版?|AI高清版?|AI超清版?|(?:AI\s*)?[248]K(?:修复版?|超清版?|高清版?|重制版?|增强版?|画质)|画质增强版?|高清修复版?|超清修复版?|修复版|重制版|增强版|补帧版|插帧版|精修版|典藏版|珍藏版|无水印版?|去水印版?|未删减版?|无删减版?|完整无删减|完整版|高清版|超清版|蓝光原盘|蓝光版?|原画质|原画版?|纯享版|纯净版|加长版|国语中字|中文字幕|双语字幕|超高码率|高码率|高画质|补帧|插帧|超清|高清)`)
	builtinBracketHint      = regexp.MustCompile(`(?i)(?:永久地址|最新地址|发布页|最新域名|防走失|防屏蔽|论坛|社区|98堂|色花堂)`)
	platformWatermarkRe     = regexp.MustCompile(`(?i)onlyfans`)
	trailingCopyIndexRe     = regexp.MustCompile(`\s*\(\s*\d{1,2}\s*\)\s*$`)

	// Group 1: full date; Group 2/3/4: separated Y/M/D; Group 5/6/7: compact Y/M/D
	dateRe      = regexp.MustCompile(`(?:^|[^0-9])((199\d|20\d{2})[-年./](1[0-2]|0?[1-9])[-月./](3[01]|[12]\d|0?[1-9])日?|(199\d|20\d{2})(1[0-2]|0[1-9])(3[01]|[12]\d|0[1-9]))(?:$|[^0-9])`)
	yearMonthRe = regexp.MustCompile(`(?:^|[^0-9])((199\d|20\d{2})\s*年\s*(1[0-2]|0?[1-9])\s*月)`)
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
	domainExtractRe   = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:https?://)?(?:www\.)?((?:[a-z0-9][a-z0-9\-]{0,20}\.[a-z0-9][a-z0-9\-]{0,30}|[a-z0-9][a-z0-9\-]{1,30})\.(?:` + commonDomainTLDs + `))(?:$|[^a-z0-9])`)
	urlHostExtractRe  = regexp.MustCompile(`(?i)https?://(?:www\.)?([a-z0-9][a-z0-9.\-]{1,60}\.[a-z]{2,10})(?:[:/\s\]\)】）}?#@＠]|$)`)
	wwwHostExtractRe  = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])www\.([a-z0-9][a-z0-9\-]{0,40}(?:\.[a-z0-9\-]{1,30})*\.[a-z]{2,10})(?:$|[^a-z0-9])`)
	domainAtHostRe    = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:https?://)?(?:www\.)?([a-z0-9][a-z0-9\-]{0,30}(?:\.[a-z0-9\-]{1,24})*\.[a-z]{2,10})\s*[@＠]`)

	// Machine-generated noise patterns stripped before sepRe destroys delimiters.
	uuidRe         = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})(?:$|[^a-z0-9])`)
	timecodeRe     = regexp.MustCompile(`(?:^|[^0-9])(\d{1,2}[.:_-][0-5]\d[.:_-][0-5]\d(?:[.,_-]\d{1,4})?)(?:$|[^0-9])`)
	numericChainRe = regexp.MustCompile(`(?:^|[^0-9])(\d{2,4}[._\-]\d{2,4}[._\-]\d{2,4}(?:[._\-]\d{1,4})*)(?:$|[^0-9])`)
	deviceExportRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])((?:mmexport|wx_camera|rpreplay_final|screenrecorder|douyin|kuaishou|lv_\d+|share)[._\-]?\d{6,}|(?:s?vid|img|mov|pxl|dsc)[._\-]\d{8}[._\-]\d{4,6}(?:[._\-]\d{1,4})?)(?:$|[^a-z0-9])`)
	clipSegRe      = regexp.MustCompile(`(?i)(?:^|[\s._\-—–])((?:seg(?:ment)?|cut|clip|chunk)[._\-]?\d{1,4}|merged|trimmed|losslesscut)(?:$|[\s._\-—–])`)

	// Export / AI-upscale model tokens and generic placeholder names that carry no subject keywords by themselves.
	exportOnlyTokenRe = regexp.MustCompile(`(?i)^(?:source|original|orig|raw|export|output|final|master|main|part|full|copy|rec|record|stream|download|hd|sd|fhd|uhd|topaz|upscale|upscaled|enhanced|encoded|reencode|ahq|amq|alq|ghq|gcg|chf|chr|apo|apf|prob|iris|nyx|rhea|apollo|chronos|proteus|gaia|artemis|theia|dionysus|video|movie|clip|file|media|untitled|default|temp|tmp|unknown|new)$`)
	exportModelCodeRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])((?:ahq|amq|alq|ghq|gcg|chf|chr|apo|apf|prob|iris|nyx|rhea|apollo|chronos|proteus|gaia|artemis|theia|dionysus|thd|thf|thm|dtv|ddv|dtd)[-_]?\d{1,3}|(?:ahq|amq|alq|ghq|gcg|chf))(?:$|[^a-z0-9])`)

	// Pack / collection count watermarks such as "12V+30P", "12V30P", "30P+12V", "12V 30P", or standalone "12V".
	// Deliberately never strips standalone "\d+P" so plot keywords like "3P"/"4P"/"5P" remain intact.
	packCountPairRe  = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(\d{1,3}v(?:\s*[+＋&/_-]\s*|\s*)\d{1,3}p|\d{1,3}p\s*[+＋&/_-]\s*\d{1,3}v|\d{1,3}p\d{1,3}v|\d{2,3}p\s+\d{1,3}v)(?:$|[^a-z0-9])`)
	packVideoCountRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(\d{1,3}v)(?:$|[^a-z0-9])`)

	// Trailing series/part suffixes used to detect same-prefix multi-part collections (e.g. JJ-1/JJ-2, 主播_01/主播_02, JJ-上/JJ-下, 丝足玩家V86).
	seriesTrailNumRe         = regexp.MustCompile(`(?i)^(.+?)[\s._\-—–]+(?:(?:p|ep|part|cd|disc|no|vol|v)\s*)?(\d{1,3})$`)
	seriesTrailCJKAttachedRe = regexp.MustCompile(`(?i)^(.*[\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}])(?:ep|part|disc|vol|no|cd|p|v)\s*(\d{1,3})$`)
	seriesTrailParenRe       = regexp.MustCompile(`^(.+?)\s*[\(\[（【]\s*(\d{1,3})\s*[\)\]）】]$`)
	seriesTrailCJKSetRe      = regexp.MustCompile(`(?i)^(.+?)[\s._\-—–]*第\s*(\d{1,3})\s*(?:集|部|段|期|节|话|辑|篇|p)$`)
	seriesTrailCJKPartRe     = regexp.MustCompile(`^(.+?)[\s._\-—–]+(上集|中集|下集|上部|中部|下部|上篇|中篇|下篇|前篇|后篇|上|中|下)$`)
	seriesTrailCJKParBRe     = regexp.MustCompile(`^(.+?)\s*[\(\[（【]\s*(上集|中集|下集|上部|中部|下部|上篇|中篇|下篇|前篇|后篇|上|中|下)\s*[\)\]）】]$`)
	seriesTrailLetterRe      = regexp.MustCompile(`^(.+?)[\s._\-—–]+([A-Za-z])$`)

	// Inline CJK series name + explicit episode marker (V/EP/Part/Vol + digits) + independent subtitle.
	seriesInlineCJKRe = regexp.MustCompile(`(?i)^([\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}][\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}\s]{0,14}[\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}])[\s._\-—–]*(?:ep|part|vol|v)\s*(\d{1,3})(.+)$`)

	seriesPrefixStopwords = map[string]struct{}{
		"合集": {}, "特辑": {}, "视频": {}, "新作": {}, "原版": {}, "最新": {},
		"资源": {}, "影片": {}, "合辑": {}, "全集": {}, "精选": {}, "新增作品": {},
		"未命名": {}, "未命名视频": {}, "第": {}, "新片": {}, "首发": {}, "独家": {},
		"重磅": {}, "正片": {}, "作品": {}, "系列": {},
	}

	singleQuantifierOrVersion = map[string]struct{}{
		"版": {}, "集": {}, "部": {}, "期": {}, "篇": {}, "季": {}, "话": {}, "辑": {}, "段": {}, "节": {},
	}

	bracketRe         = regexp.MustCompile(`[【\[「『（(｟{]([^】\]」』）)｠}]*)[】\]」』）)｠}]`)
	emojiRe           = regexp.MustCompile(`[\x{1F000}-\x{1FAFF}\x{2600}-\x{27BF}\x{2190}-\x{21FF}\x{FE0F}\x{200D}]`)
	sepRe             = regexp.MustCompile(`[._\-—–·•|/\\:：;；,，、~～!！?？'"“”‘’#@*＊+]+`)
	nonDotHyphenSepRe = regexp.MustCompile(`[_—–·•|/\\:：;；,，、~～!！?？'"“”‘’#@*＊+\[\]【】()（）「」『』{}]+`)
	videoNoiseSepRe   = regexp.MustCompile(`[_—–·•|/\\:：;；,，、~～!！?？'"“”‘’#@*＊+]+`)
	spaceRe           = regexp.MustCompile(`\s+`)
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
	if !wwwDomainAtRe.MatchString(inner) && !domainAtRe.MatchString(inner) && (urlRe.MatchString(inner) || wwwDomainRe.MatchString(inner) || domainRe.MatchString(inner)) {
		return true
	}
	return false
}

func stripDomains(s string) string {
	s = urlRe.ReplaceAllString(s, " ")
	s = stripCaptureGroup1(s, wwwDomainAtRe)
	s = stripCaptureGroup1(s, domainAtRe)
	s = leadingAtTagRe.ReplaceAllString(s, " ")
	s = stripCaptureGroup1(s, wwwDomainRe)
	s = stripCaptureGroup1(s, domainRe)
	return s
}

// StripMediaMetaTags strips Chinese duration tags (e.g. "04分59秒", "1小时04分27秒", "1小时10分")
// and file size tags (e.g. "109.12MB", "1.41GB", "1.4 GB", "109.12M", "1.41G") while keeping
// normal plot/spec terms such as "一小时超长篇", "18岁", "3分钟", "10秒内", "5G", "3G", "G杯", "3M".
// If stripping leaves no letter or digit, s is returned unchanged.
func StripMediaMetaTags(s string) string {
	if !mediaFileSizeRe.MatchString(s) && !mediaDurationCJKRe.MatchString(s) {
		return s
	}
	candidate := stripCaptureGroup1(s, mediaFileSizeRe)
	candidate = stripCaptureGroup1(candidate, mediaDurationCJKRe)
	if !hasAnyLetterOrDigit(candidate) {
		return s
	}
	return strings.TrimSpace(spaceRe.ReplaceAllString(candidate, " "))
}

func stripNoise(s string, customTokRe *regexp.Regexp) string {
	s = stripDomains(s)
	s = StripMediaMetaTags(s)
	s = stripCaptureGroup1(s, builtinFrameRateASCIIRe)
	s = stripCaptureGroup1(s, builtinFrameRateCJKRe)
	s = builtinCNTechRe.ReplaceAllString(s, " ")
	s = stripCaptureGroup1(s, builtinResCodecRe)
	s = stripCaptureGroup1(s, exportModelCodeRe)
	if customTokRe != nil {
		s = customTokRe.ReplaceAllString(s, " ")
	}
	return s
}

func stripPlatformWatermarks(s string) string {
	if !platformWatermarkRe.MatchString(s) {
		return s
	}
	candidate := platformWatermarkRe.ReplaceAllString(s, " ")
	if strings.TrimSpace(sepRe.ReplaceAllString(candidate, " ")) == "" {
		return s
	}
	return candidate
}

func hasAnyLetterOrDigit(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// stripPackCountTags strips collection/pack count watermarks such as "12V+30P", "12V30P",
// "30P+12V", "12V 30P", and standalone "\d{1,3}V" while leaving standalone "\d+P" untouched
// (protecting plot terms like "3P"/"4P"/"5P") and keeping pure count filenames like "12V.mp4".
func stripPackCountTags(s string) string {
	if !packCountPairRe.MatchString(s) && !packVideoCountRe.MatchString(s) {
		return s
	}
	candidate := stripCaptureGroup1(s, packCountPairRe)
	candidate = stripCaptureGroup1(candidate, packVideoCountRe)
	if !hasAnyLetterOrDigit(candidate) {
		return s
	}
	return candidate
}

func stripTrailingCopyIndex(s string) string {
	for i := 0; i < 3; i++ {
		loc := trailingCopyIndexRe.FindStringIndex(s)
		if loc == nil {
			break
		}
		prefix := strings.TrimSpace(s[:loc[0]])
		if prefix == "" || strings.HasSuffix(prefix, "第") {
			break
		}
		if strings.TrimSpace(sepRe.ReplaceAllString(prefix, " ")) == "" {
			break
		}
		s = prefix
	}
	return s
}

func isInlineWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func isASCIILetterRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func isASCIIDigitRune(r rune) bool {
	return r >= '0' && r <= '9'
}

// isCodeHyphenAt reports whether runes[i] == '-' sits inside a JAV/code-style token
// such as SSIS-001 or IPZZ-938 (2-6 ASCII letters followed by '-' and 2-5 ASCII digits).
func isCodeHyphenAt(runes []rune, i int) bool {
	left := 0
	for j := i - 1; j >= 0 && isASCIILetterRune(runes[j]); j-- {
		left++
	}
	if left < 2 || left > 6 {
		return false
	}
	if i-1-left >= 0 && isInlineWordRune(runes[i-1-left]) {
		return false
	}
	right := 0
	for j := i + 1; j < len(runes) && isASCIIDigitRune(runes[j]); j++ {
		right++
	}
	if right < 2 || right > 5 {
		return false
	}
	if i+1+right < len(runes) && isInlineWordRune(runes[i+1+right]) {
		return false
	}
	return true
}

func normalizeInlinePunctuation(s string, keepInlineHyphen bool) string {
	s = nonDotHyphenSepRe.ReplaceAllString(s, " ")
	runes := []rune(s)
	var b strings.Builder
	b.Grow(len(s))
	for i, r := range runes {
		switch r {
		case '.':
			if i > 0 && i+1 < len(runes) && isASCIIDigitRune(runes[i-1]) && isASCIIDigitRune(runes[i+1]) {
				b.WriteRune('.')
			} else {
				b.WriteByte(' ')
			}
		case '-':
			keep := false
			if i > 0 && i+1 < len(runes) {
				if keepInlineHyphen {
					keep = isInlineWordRune(runes[i-1]) && isInlineWordRune(runes[i+1])
				} else {
					keep = isCodeHyphenAt(runes, i)
				}
			}
			if keep {
				b.WriteRune('-')
			} else {
				b.WriteByte(' ')
			}
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(spaceRe.ReplaceAllString(b.String(), " "))
}

func stripLeadingPromos(s string) string {
	for i := 0; i < 3; i++ {
		next := strings.TrimSpace(leadingPromoRe.ReplaceAllString(s, ""))
		next = strings.Trim(next, " -")
		if next == s {
			break
		}
		s = next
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
	s = stripPlatformWatermarks(s)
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
	return cleanNameCore(raw, maxLen, words, opts, false)
}

// CleanVideoNameWithOptions cleans a CN/clean-pipeline video filename into pure subject keywords,
// thoroughly stripping ad domains, URLs, ad words, platform watermarks, resolutions/4K/frame rates,
// codecs, AI enhancement and Topaz model tags, dates, machine noise, decorative brackets, and
// trailing duplicate download indices while preserving valid inline hyphens (e.g. 修女-续, SSIS-001)
// and decimal tokens (e.g. 2.8私信).
func CleanVideoNameWithOptions(raw string, maxLen int, words config.WordsConfig, opts CleanOptions) string {
	return cleanNameCore(raw, maxLen, words, opts, true)
}

func cleanNameCore(raw string, maxLen int, words config.WordsConfig, opts CleanOptions, keepInlineHyphen bool) string {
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
	// so fallback on date/pure-number filenames never resurrects ad domains.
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

	// 2) Drop tech-only, date-only, promo-only, and empty brackets before checking trailing copy indices
	// such as "(1)" so trailing "(1)(4K60帧)" exposes "(1)" cleanly while keeping content brackets intact.
	text = bracketRe.ReplaceAllStringFunc(text, func(match string) string {
		sub := bracketRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return " "
		}
		inner := sub[1]
		if strings.TrimSpace(inner) == "" {
			return " "
		}
		cleanedInner := cleanTextPass(inner, customTokRe, true, true)
		cleanedInner = stripLeadingPromos(cleanedInner)
		if cleanedInner == "" {
			return " "
		}
		return match
	})

	// 3) Strip domains, tech specs, Topaz model codes, ad/custom tokens, dates, machine noise, pack count tags, and emojis.
	text = stripNoise(text, customTokRe)
	text = stripPreDateNoise(text)
	text = stripDates(text)
	text = stripMachineNoise(text, true)
	text = stripPackCountTags(text)
	text = emojiRe.ReplaceAllString(text, " ")

	// 4) Strip trailing duplicate download copy indices like "(1)" / "(2)" when real title precedes them.
	text = stripTrailingCopyIndex(text)

	// 5) Unwrap remaining content brackets (e.g. [日理万机女房东], 【原创】) into plain keywords.
	text = bracketRe.ReplaceAllStringFunc(text, func(match string) string {
		sub := bracketRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return " "
		}
		inner := stripNoise(sub[1], customTokRe)
		inner = stripPreDateNoise(inner)
		inner = stripDates(inner)
		inner = stripMachineNoise(inner, true)
		inner = emojiRe.ReplaceAllString(inner, " ")
		inner = normalizeInlinePunctuation(inner, keepInlineHyphen)
		inner = stripGarbageTokens(inner)
		inner = stripLeadingPromos(inner)
		if inner == "" {
			return " "
		}
		return " " + inner + " "
	})

	// 6) Strip platform watermarks (e.g. OnlyFans) only when meaningful text remains.
	text = stripPlatformWatermarks(text)

	// 7) Normalize separators, remove isolated/dangling hyphens and stray brackets, and drop garbage tokens.
	text = normalizeInlinePunctuation(text, keepInlineHyphen)
	text = stripGarbageTokens(text)

	// 8) Strip leading promo words (e.g. 新作/最新/首发) without touching middle plot text.
	text = stripLeadingPromos(text)
	text = strings.Trim(text, " -._")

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
		text = strings.TrimRightFunc(string(runes[:maxLen]), func(r rune) bool {
			return unicode.IsSpace(r) || r == '-' || r == '.' || r == '_'
		})
	}
	return text
}

func isMeaningfulASCIIWord(tok string) bool {
	if len(tok) < 3 || isGarbageToken(tok) || exportOnlyTokenRe.MatchString(tok) {
		return false
	}
	letters := 0
	for i := 0; i < len(tok); i++ {
		b := tok[i]
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') {
			letters++
		} else if b < '0' || b > '9' {
			return false
		}
	}
	if letters < 3 {
		return false
	}
	return true
}

func hasCJKOrScriptRune(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) ||
			unicode.Is(unicode.Hiragana, r) ||
			unicode.Is(unicode.Katakana, r) ||
			unicode.Is(unicode.Hangul, r) {
			return true
		}
	}
	return false
}

// HasMeaningfulKeyword reports whether raw contains real descriptive subject keywords
// (as opposed to pure serial numbers, random hashes, device exports, platform "_source" /
// Topaz AI model tags, or bare resolution/codec labels).
func HasMeaningfulKeyword(raw string, words config.WordsConfig, normalizeSimplified bool) bool {
	if ParseSerialVideoWithOptions(raw, words, normalizeSimplified).IsSerial {
		return false
	}
	if words.AdWords == nil && words.BracketHints == nil && words.TechTokens == nil {
		words = config.DefaultWords()
	}
	stem, _ := stripKnownExt(raw)
	text := norm.NFKC.String(stem)
	if normalizeSimplified {
		text = ToSimplified(text)
	}
	adTokRe := buildWordListRegex(words.AdWords, normalizeSimplified)
	customTokRe := buildTokenRegex(words, normalizeSimplified)

	text = bracketRe.ReplaceAllStringFunc(text, func(match string) string {
		sub := bracketRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return " "
		}
		inner := sub[1]
		if isAdBracketInner(inner, words, normalizeSimplified) {
			return " "
		}
		innerNoAd := stripDomains(inner)
		if adTokRe != nil {
			innerNoAd = adTokRe.ReplaceAllString(innerNoAd, " ")
		}
		if strings.TrimSpace(sepRe.ReplaceAllString(innerNoAd, " ")) == "" {
			return " "
		}
		return " " + inner + " "
	})

	text = stripCaptureGroup1(text, exportModelCodeRe)
	text = cleanTextPass(text, customTokRe, true, true)
	for i := 0; i < 3; i++ {
		next := strings.TrimSpace(leadingPromoRe.ReplaceAllString(text, ""))
		if next == text {
			break
		}
		text = next
	}
	if text == "" {
		return false
	}

	for _, tok := range strings.Fields(text) {
		if hasCJKOrScriptRune(tok) {
			return true
		}
		if isMeaningfulASCIIWord(tok) {
			return true
		}
	}
	return false
}

func countCJKRunes(s string) int {
	n := 0
	for _, r := range s {
		if unicode.Is(unicode.Han, r) ||
			unicode.Is(unicode.Hiragana, r) ||
			unicode.Is(unicode.Katakana, r) ||
			unicode.Is(unicode.Hangul, r) {
			n++
		}
	}
	return n
}

func countEffectiveRunes(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n++
		}
	}
	return n
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isSeriesStopword(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return true
	}
	if _, ok := seriesPrefixStopwords[trimmed]; ok {
		return true
	}
	compact := compactGroupKey(trimmed)
	if compact == "" {
		return true
	}
	_, ok := seriesPrefixStopwords[compact]
	return ok
}

func isValidCJKAttachedPrefix(rawPrefix string) bool {
	cleaned := strings.Trim(strings.TrimSpace(sepRe.ReplaceAllString(rawPrefix, " ")), " -._")
	cleaned = stripLeadingPromos(cleaned)
	cleaned = strings.Trim(strings.TrimSpace(cleaned), " -._")
	if cleaned == "" || isAllDigits(compactGroupKey(cleaned)) || isSeriesStopword(cleaned) {
		return false
	}
	if countCJKRunes(cleaned) >= 2 {
		return true
	}
	for _, tok := range strings.Fields(cleaned) {
		if isMeaningfulASCIIWord(tok) {
			return true
		}
	}
	return false
}

// ExtractSeriesPrefix detects filenames of the form "<prefix>-1", "<prefix>_02", "<prefix>(1)",
// "<prefix> 第1集", "<prefix>-上", "<prefix>V86", or "<prefix>-A" and returns a normalized compact prefix key
// suitable for grouping same-prefix multi-part videos inside a folder.
func ExtractSeriesPrefix(raw string, words config.WordsConfig, normalizeSimplified bool) (string, bool) {
	if words.AdWords == nil && words.BracketHints == nil && words.TechTokens == nil {
		words = config.DefaultWords()
	}
	stem, _ := stripKnownExt(raw)
	text := norm.NFKC.String(stem)
	if normalizeSimplified {
		text = ToSimplified(text)
	}
	customTokRe := buildTokenRegex(words, normalizeSimplified)

	// Remove spam brackets and strip tech/domain noise before checking trailing sequence markers,
	// while keeping ordinary parentheses like "(1)" or "(上)".
	text = bracketRe.ReplaceAllStringFunc(text, func(match string) string {
		sub := bracketRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return " "
		}
		if isAdBracketInner(sub[1], words, normalizeSimplified) {
			return " "
		}
		return match
	})
	text = stripNoise(text, customTokRe)
	text = stripCaptureGroup1(text, exportModelCodeRe)
	text = stripPackCountTags(text)
	text = strings.TrimSpace(spaceRe.ReplaceAllString(text, " "))
	if text == "" {
		return "", false
	}

	var prefix string
	switch {
	case seriesTrailParenRe.MatchString(text):
		prefix = seriesTrailParenRe.FindStringSubmatch(text)[1]
	case seriesTrailCJKParBRe.MatchString(text):
		prefix = seriesTrailCJKParBRe.FindStringSubmatch(text)[1]
	case seriesTrailCJKSetRe.MatchString(text):
		prefix = seriesTrailCJKSetRe.FindStringSubmatch(text)[1]
	case seriesTrailCJKPartRe.MatchString(text):
		prefix = seriesTrailCJKPartRe.FindStringSubmatch(text)[1]
	case seriesTrailNumRe.MatchString(text):
		prefix = seriesTrailNumRe.FindStringSubmatch(text)[1]
	case seriesTrailCJKAttachedRe.MatchString(text):
		m := seriesTrailCJKAttachedRe.FindStringSubmatch(text)
		if n, err := strconv.Atoi(m[2]); err == nil && n >= 1 && n <= 999 && isValidCJKAttachedPrefix(m[1]) {
			prefix = m[1]
		} else {
			return "", false
		}
	case seriesTrailLetterRe.MatchString(text):
		prefix = seriesTrailLetterRe.FindStringSubmatch(text)[1]
	default:
		return "", false
	}

	prefix = strings.TrimSpace(sepRe.ReplaceAllString(prefix, " "))
	prefix = strings.ReplaceAll(strings.ToLower(prefix), " ", "")
	if prefix == "" || isAllDigits(prefix) {
		return "", false
	}
	return prefix, true
}

var (
	groupTrailSepTokenRe = regexp.MustCompile(`^(.+?)[\s._\-—–]+([A-Za-z0-9]+)$`)
	groupTrailParenIdxRe = regexp.MustCompile(`^(.+?)\s*[\(\[（【]\s*(?:\d{1,3}|上集|中集|下集|上部|中部|下部|上篇|中篇|下篇|前篇|后篇|上|中|下)\s*[\)\]）】]$`)
)

func isShortTrailingHashToken(tok string) bool {
	if len(tok) < 4 {
		return false
	}
	if isGarbageToken(tok) {
		return true
	}
	allHex := true
	hasDigit := false
	hasLetter := false
	transitions := 0
	prevDigit := false
	for i := 0; i < len(tok); i++ {
		b := tok[i]
		isDigit := b >= '0' && b <= '9'
		isLetter := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
		if !isDigit && !isLetter {
			return false
		}
		if isDigit {
			hasDigit = true
		} else {
			hasLetter = true
			if !((b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')) {
				allHex = false
			}
		}
		if i > 0 && isDigit != prevDigit {
			transitions++
		}
		prevDigit = isDigit
	}
	if !hasDigit || !hasLetter {
		return false
	}
	// Pure hex (e.g. a1b2, 9f3c1e) or rapidly alternating alnum (e.g. 9k3a1p, x7f2a).
	return allHex || transitions >= 2
}

func isShortCleanASCIIPrefix(s string) bool {
	if len(s) < 2 || exportOnlyTokenRe.MatchString(s) || isGarbageToken(s) {
		return false
	}
	letters := 0
	for i := 0; i < len(s); i++ {
		b := s[i]
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') {
			letters++
		} else if b != ' ' && (b < '0' || b > '9') {
			return false
		}
	}
	return letters >= 2
}

func compactGroupKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func preprocessGroupText(raw string, words config.WordsConfig, opts CleanOptions) string {
	stem, _ := stripKnownExt(raw)
	text := norm.NFKC.String(stem)
	if opts.NormalizeSimplified {
		text = ToSimplified(text)
	}
	customTokRe := buildTokenRegex(words, opts.NormalizeSimplified)

	// 1. Strip spam/ad brackets and tech-only brackets (e.g. (AI增强4K), [4K 60fps]), while keeping
	// trailing index parentheses like "(1)" / "(上)" for peeling.
	text = bracketRe.ReplaceAllStringFunc(text, func(match string) string {
		sub := bracketRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return " "
		}
		inner := strings.TrimSpace(sub[1])
		if inner == "" || isAdBracketInner(inner, words, opts.NormalizeSimplified) {
			return " "
		}
		if groupTrailParenIdxRe.MatchString("x" + match) {
			return match
		}
		// Check if bracket is purely tech/export/machine noise.
		probe := stripNoise(inner, customTokRe)
		probe = stripCaptureGroup1(probe, exportModelCodeRe)
		probe = stripMachineNoise(probe, true)
		probe = stripDates(probe)
		probe = emojiRe.ReplaceAllString(probe, " ")
		probe = sepRe.ReplaceAllString(probe, " ")
		probe = strings.TrimSpace(spaceRe.ReplaceAllString(probe, " "))
		meaningful := false
		for _, tok := range strings.Fields(probe) {
			if isGarbageToken(tok) || exportOnlyTokenRe.MatchString(tok) {
				continue
			}
			if hasCJKOrScriptRune(tok) || isMeaningfulASCIIWord(tok) {
				meaningful = true
				break
			}
		}
		if !meaningful {
			return " "
		}
		return " " + inner + " "
	})

	// 2. Strip ads, tech tokens, export model codes, dates, machine noise, pack count tags,
	// and emojis while keeping decimal dots (e.g. "2.8私信") and separators for trailing-suffix detection.
	text = stripNoise(text, customTokRe)
	text = stripCaptureGroup1(text, exportModelCodeRe)
	text = stripPreDateNoise(text)
	text = stripDates(text)
	text = stripCaptureGroup1(text, timecodeRe)
	text = stripCaptureGroup1(text, numericChainRe)
	text = stripCaptureGroup1(text, clipSegRe)
	text = stripPackCountTags(text)
	text = emojiRe.ReplaceAllString(text, " ")
	return strings.TrimSpace(spaceRe.ReplaceAllString(text, " "))
}

// ExtractGroupKeyword extracts a normalized core subject key and clean display title from raw
// by stripping ad domains/words, tech-only tags/brackets (e.g. (AI增强4K), 4K, 1080p, HEVC),
// machine noise, and trailing serial/part/random-hash suffixes.
// hadTrailingSuffix reports whether a trailing serial/part/random-hash/export token was peeled off
// (distinguishing multi-clip series like "温泉旅行_a1b2.mp4"+"温泉旅行_c3d4.mp4" from identical-stem
// format duplicates like "影片.mp4"+"影片.mkv").
// Pure random hashes, bare serials, and export-only filenames return ("", "", false).
func ExtractGroupKeyword(raw string, words config.WordsConfig, opts CleanOptions) (groupKey string, displayTitle string, hadTrailingSuffix bool) {
	if ParseSerialVideoWithOptions(raw, words, opts.NormalizeSimplified).IsSerial {
		return "", "", false
	}
	if words.AdWords == nil && words.BracketHints == nil && words.TechTokens == nil {
		words = config.DefaultWords()
	}

	text := preprocessGroupText(raw, words, opts)
	if text == "" {
		return "", "", false
	}

	// 3. Iteratively peel trailing serial/part/random-hash/export suffixes.
	strippedTrail := false
	for i := 0; i < 6; i++ {
		cur := strings.Trim(strings.TrimSpace(text), " -._")
		if cur == "" {
			break
		}
		next := cur
		switch {
		case groupTrailParenIdxRe.MatchString(cur):
			next = groupTrailParenIdxRe.FindStringSubmatch(cur)[1]
			strippedTrail = true
		case seriesTrailCJKSetRe.MatchString(cur):
			next = seriesTrailCJKSetRe.FindStringSubmatch(cur)[1]
			strippedTrail = true
		case seriesTrailCJKPartRe.MatchString(cur):
			next = seriesTrailCJKPartRe.FindStringSubmatch(cur)[1]
			strippedTrail = true
		case seriesTrailNumRe.MatchString(cur):
			next = seriesTrailNumRe.FindStringSubmatch(cur)[1]
			strippedTrail = true
		case seriesTrailCJKAttachedRe.MatchString(cur):
			m := seriesTrailCJKAttachedRe.FindStringSubmatch(cur)
			if n, err := strconv.Atoi(m[2]); err == nil && n >= 1 && n <= 999 && isValidCJKAttachedPrefix(m[1]) {
				next = m[1]
				strippedTrail = true
			}
		case seriesTrailLetterRe.MatchString(cur):
			next = seriesTrailLetterRe.FindStringSubmatch(cur)[1]
			strippedTrail = true
		case groupTrailSepTokenRe.MatchString(cur):
			m := groupTrailSepTokenRe.FindStringSubmatch(cur)
			if len(m) == 3 && (isShortTrailingHashToken(m[2]) || exportOnlyTokenRe.MatchString(m[2])) {
				next = m[1]
				strippedTrail = true
			}
		}
		next = strings.Trim(strings.TrimSpace(next), " -._")
		if next == cur || next == "" {
			break
		}
		text = next
	}

	// 4. Clean separators/garbage tokens and leading promos.
	text = videoNoiseSepRe.ReplaceAllString(text, " ")
	text = strings.TrimSpace(spaceRe.ReplaceAllString(text, " "))
	fields := strings.Fields(text)
	kept := make([]string, 0, len(fields))
	for _, tok := range fields {
		t := strings.Trim(tok, "-._")
		if t == "" || isGarbageToken(t) || exportOnlyTokenRe.MatchString(t) {
			if isGarbageToken(t) {
				strippedTrail = true
			}
			continue
		}
		kept = append(kept, t)
	}
	text = strings.Trim(strings.Join(kept, " "), " -._")
	for i := 0; i < 3; i++ {
		next := strings.TrimSpace(leadingPromoRe.ReplaceAllString(text, ""))
		next = strings.Trim(next, " -._")
		if next == text {
			break
		}
		text = next
	}
	if text == "" {
		return "", "", false
	}

	if len(opts.Aliases) > 0 {
		text = strings.TrimSpace(applyTitleAliases(text, opts.Aliases, opts.NormalizeSimplified))
	}

	meaningful := false
	for _, tok := range strings.Fields(text) {
		if hasCJKOrScriptRune(tok) || isMeaningfulASCIIWord(tok) {
			meaningful = true
			break
		}
	}
	if !meaningful && strippedTrail && isShortCleanASCIIPrefix(text) {
		meaningful = true
	}
	if !meaningful {
		return "", "", false
	}

	key := compactGroupKey(text)
	if key == "" || isAllDigits(key) {
		return "", "", false
	}
	return key, text, strippedTrail
}

// SeriesEpisodeInfo describes a clean-pipeline filename that belongs to a named multi-episode series.
type SeriesEpisodeInfo struct {
	IsSeries      bool   `json:"is_series"`
	SeriesKey     string `json:"series_key,omitempty"`
	SeriesTitle   string `json:"series_title,omitempty"`
	EpisodeOrder  int    `json:"episode_order,omitempty"`
	EpisodeLabel  string `json:"episode_label,omitempty"`
	SubtitleTitle string `json:"subtitle_title,omitempty"`
}

func parseCJKPartEpisode(part string) (order int, label string) {
	switch part {
	case "上", "上集", "上部", "上辑", "上篇":
		return 1, "上"
	case "中", "中集", "中部", "中辑", "中篇":
		return 2, "中"
	case "下", "下集", "下部", "下辑", "下篇":
		return 3, "下"
	case "前篇", "前集":
		return 1, "前篇"
	case "后篇", "后集":
		return 2, "后篇"
	default:
		return 0, part
	}
}

func cleanSeriesTitle(rawPrefix string, opts CleanOptions) string {
	t := videoNoiseSepRe.ReplaceAllString(rawPrefix, " ")
	t = strings.TrimSpace(spaceRe.ReplaceAllString(t, " "))
	fields := strings.Fields(t)
	kept := make([]string, 0, len(fields))
	for _, tok := range fields {
		tok = strings.Trim(tok, "-._")
		if tok == "" || isGarbageToken(tok) || exportOnlyTokenRe.MatchString(tok) {
			continue
		}
		kept = append(kept, tok)
	}
	t = strings.Trim(strings.Join(kept, " "), " -._")
	t = stripLeadingPromos(t)
	t = strings.Trim(t, " -._")
	if t == "" {
		return ""
	}
	if len(opts.Aliases) > 0 {
		t = strings.TrimSpace(applyTitleAliases(t, opts.Aliases, opts.NormalizeSimplified))
	}
	return t
}

func isValidSeriesTitle(title string, words config.WordsConfig, normalizeSimplified bool) bool {
	if title == "" {
		return false
	}
	key := compactGroupKey(title)
	if key == "" || isAllDigits(key) || isSeriesStopword(title) {
		return false
	}
	if countCJKRunes(title) >= 2 || isShortCleanASCIIPrefix(title) || HasMeaningfulKeyword(title, words, normalizeSimplified) {
		return true
	}
	return false
}

// ExtractSeriesEpisode detects whether a clean-pipeline filename belongs to a named multi-episode series,
// either as a pure numbered/labeled episode (e.g. "丝足玩家V86.mp4", "主播小美_02.mp4", "JJ-A.mp4")
// or as a named CJK series + explicit episode marker + independent plot subtitle
// (e.g. "丝足玩家V77瑜伽人妻日常，锻炼后换上丝袜让主人玩弄.mp4").
func ExtractSeriesEpisode(raw string, words config.WordsConfig, opts CleanOptions) SeriesEpisodeInfo {
	if ParseSerialVideoWithOptions(raw, words, opts.NormalizeSimplified).IsSerial {
		return SeriesEpisodeInfo{}
	}
	if words.AdWords == nil && words.BracketHints == nil && words.TechTokens == nil {
		words = config.DefaultWords()
	}

	text := preprocessGroupText(raw, words, opts)
	cur := strings.Trim(strings.TrimSpace(text), " -._")
	if cur == "" {
		return SeriesEpisodeInfo{}
	}

	// Case A: explicit trailing episode number/label without an independent subtitle.
	var (
		rawPrefix    string
		episodeOrder int
		episodeLabel string
		matchedA     bool
	)
	switch {
	case seriesTrailParenRe.MatchString(cur):
		m := seriesTrailParenRe.FindStringSubmatch(cur)
		if n, err := strconv.Atoi(m[2]); err == nil && n >= 1 && n <= 999 {
			rawPrefix, episodeOrder, matchedA = m[1], n, true
		}
	case seriesTrailCJKParBRe.MatchString(cur):
		m := seriesTrailCJKParBRe.FindStringSubmatch(cur)
		order, label := parseCJKPartEpisode(m[2])
		rawPrefix, episodeOrder, episodeLabel, matchedA = m[1], order, label, true
	case seriesTrailCJKSetRe.MatchString(cur):
		m := seriesTrailCJKSetRe.FindStringSubmatch(cur)
		if n, err := strconv.Atoi(m[2]); err == nil && n >= 1 && n <= 999 {
			rawPrefix, episodeOrder, matchedA = m[1], n, true
		}
	case seriesTrailCJKPartRe.MatchString(cur):
		m := seriesTrailCJKPartRe.FindStringSubmatch(cur)
		order, label := parseCJKPartEpisode(m[2])
		rawPrefix, episodeOrder, episodeLabel, matchedA = m[1], order, label, true
	case seriesTrailNumRe.MatchString(cur):
		m := seriesTrailNumRe.FindStringSubmatch(cur)
		if n, err := strconv.Atoi(m[2]); err == nil && n >= 1 && n <= 999 {
			rawPrefix, episodeOrder, matchedA = m[1], n, true
		}
	case seriesTrailCJKAttachedRe.MatchString(cur):
		m := seriesTrailCJKAttachedRe.FindStringSubmatch(cur)
		if n, err := strconv.Atoi(m[2]); err == nil && n >= 1 && n <= 999 && isValidCJKAttachedPrefix(m[1]) {
			rawPrefix, episodeOrder, matchedA = m[1], n, true
		}
	case seriesTrailLetterRe.MatchString(cur):
		m := seriesTrailLetterRe.FindStringSubmatch(cur)
		upper := strings.ToUpper(m[2])
		rawPrefix, episodeOrder, episodeLabel, matchedA = m[1], int(upper[0]-'A')+1, upper, true
	}

	if matchedA {
		title := cleanSeriesTitle(rawPrefix, opts)
		if isValidSeriesTitle(title, words, opts.NormalizeSimplified) {
			return SeriesEpisodeInfo{
				IsSeries:     true,
				SeriesKey:    compactGroupKey(title),
				SeriesTitle:  title,
				EpisodeOrder: episodeOrder,
				EpisodeLabel: episodeLabel,
			}
		}
		return SeriesEpisodeInfo{}
	}

	// Case B: CJK series name + explicit V/EP/Part/Vol + episode number + independent plot subtitle.
	inlineProbe := strings.Trim(stripLeadingPromos(cur), " -._")
	if m := seriesInlineCJKRe.FindStringSubmatch(inlineProbe); len(m) == 4 {
		rawSeries := strings.TrimSpace(m[1])
		order, err := strconv.Atoi(m[2])
		rest := m[3]
		if err != nil || order < 1 || order > 999 || rest == "" {
			return SeriesEpisodeInfo{}
		}
		// Reject split 4+ digit numbers (e.g. V2024...) or decimal versions (e.g. v2.1...).
		if isASCIIDigitRune(rune(rest[0])) || (rest[0] == '.' && len(rest) > 1 && isASCIIDigitRune(rune(rest[1]))) {
			return SeriesEpisodeInfo{}
		}

		cjkCount := countCJKRunes(rawSeries)
		if cjkCount < 2 || cjkCount > 12 || isSeriesStopword(rawSeries) {
			return SeriesEpisodeInfo{}
		}
		seriesTitle := cleanSeriesTitle(rawSeries, opts)
		if seriesTitle == "" || isSeriesStopword(seriesTitle) {
			return SeriesEpisodeInfo{}
		}
		seriesCJK := countCJKRunes(seriesTitle)
		if seriesCJK < 2 || seriesCJK > 12 {
			return SeriesEpisodeInfo{}
		}

		trimmedRest := strings.Trim(strings.TrimSpace(rest), " -._—–·•|/\\:：;；,，、~～!！?？")
		if trimmedRest == "" {
			return SeriesEpisodeInfo{}
		}
		if _, isQuant := singleQuantifierOrVersion[trimmedRest]; isQuant {
			return SeriesEpisodeInfo{}
		}

		subtitle := CleanVideoNameWithOptions(trimmedRest, 60, words, opts)
		if subtitle == "" || countEffectiveRunes(subtitle) < 2 {
			return SeriesEpisodeInfo{}
		}
		if !HasMeaningfulKeyword(subtitle, words, opts.NormalizeSimplified) {
			return SeriesEpisodeInfo{}
		}

		return SeriesEpisodeInfo{
			IsSeries:      true,
			SeriesKey:     compactGroupKey(seriesTitle),
			SeriesTitle:   seriesTitle,
			EpisodeOrder:  order,
			SubtitleTitle: subtitle,
		}
	}

	return SeriesEpisodeInfo{}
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
		if isAdBracketInner(inner, words, normalizeSimplified) {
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
