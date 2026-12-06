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
	shortDateRe = regexp.MustCompile(`(?:^|[^0-9])((1[0-2]|0?[1-9])月(3[01]|[12]\d|0?[1-9])[日号])`)
	// Leading promotional prefixes stripped only from the beginning of the remaining title body.
	leadingPromoRe = regexp.MustCompile(`^(?:最新新作|重磅新作|最新首发|重磅首发|独家首发|最新流出|内部流出|会员专享|付费资源|精品推荐|强烈推荐|每日更新|新作|新片|首发|独家|最新|重磅)`)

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

func extractShortDate(text string) (date string, rest string) {
	loc := shortDateRe.FindStringSubmatchIndex(text)
	if loc == nil {
		return "", text
	}
	mo, err1 := strconv.Atoi(text[loc[4]:loc[5]])
	da, err2 := strconv.Atoi(text[loc[6]:loc[7]])
	if err1 != nil || err2 != nil {
		return "", text
	}
	date = fmt.Sprintf("%02d-%02d", mo, da)
	rest = strings.TrimSpace(text[:loc[2]] + " " + text[loc[3]:])
	return date, rest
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

// CleanTitle cleans a noisy CN file/folder name into a readable title with optional leading date.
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
	// drop whole block if hint/domain matches or if stripping noise leaves it empty.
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
		cleanedInner := stripNoise(inner, customTokRe)
		cleanedInner = emojiRe.ReplaceAllString(cleanedInner, " ")
		cleanedInner = sepRe.ReplaceAllString(cleanedInner, " ")
		cleanedInner = strings.TrimSpace(spaceRe.ReplaceAllString(cleanedInner, " "))
		if cleanedInner == "" {
			return " "
		}
		return " " + cleanedInner + " "
	})

	// 2) Strip website URLs, domain@ prefixes, www.*, domain suffixes, built-in tech specs & custom words
	text = stripNoise(text, customTokRe)

	// 4) Extract full YYYY-MM-DD date first; fall back to MM-DD short date if absent
	date, text := ExtractDate(text)
	if date == "" {
		date, text = extractShortDate(text)
	}

	// 5) Strip emojis and normalize separators
	text = emojiRe.ReplaceAllString(text, " ")
	text = sepRe.ReplaceAllString(text, " ")
	text = spaceRe.ReplaceAllString(text, " ")
	text = strings.Trim(text, " -")

	// 6) Strip leading promo words (e.g. 新作/最新/首发) without touching middle plot text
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
	if date != "" && !strings.HasPrefix(text, date) {
		if text != "" {
			text = date + " " + text
		} else {
			text = date
		}
	}

	runes := []rune(text)
	if len(runes) > maxLen {
		text = strings.TrimRightFunc(string(runes[:maxLen]), unicode.IsSpace)
	}
	return text
}

// ChooseTitleSource prefers dirName when it is informative and not a generic folder placeholder.
func ChooseTitleSource(dirName, videoName string) string {
	trimmed := strings.TrimSpace(dirName)
	if trimmed != "" {
		if _, isGeneric := genericDirNames[strings.ToLower(trimmed)]; !isGeneric {
			return dirName
		}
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
