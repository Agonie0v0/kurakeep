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
	domainRe = regexp.MustCompile(`(?i)(?:https?://)?(?:www\.)?[a-z0-9][a-z0-9\-]{1,30}\.(?:com|net|cc|xyz|top|vip|cn|io|org|site|club|info|one|app|live|tv)\b`)
	// Group 1: full date; Group 2/3/4: separated Y/M/D; Group 5/6/7: compact Y/M/D
	dateRe    = regexp.MustCompile(`(?:^|[^0-9])((20\d{2})[-年./](1[0-2]|0?[1-9])[-月./](3[01]|[12]\d|0?[1-9])日?|(20\d{2})(1[0-2]|0[1-9])(3[01]|[12]\d|0[1-9]))(?:$|[^0-9])`)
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

	// 1) Strip website domains / URLs
	text = domainRe.ReplaceAllString(text, " ")

	// 2) Brackets: drop whole block if any hint matches, else drop brackets keeping inner content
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
		return " " + inner + " "
	})

	// 3) Strip ad words and tech tokens (longest first to avoid partial leftovers)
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
	if len(tokens) > 0 {
		escaped := make([]string, len(tokens))
		for i, tok := range tokens {
			escaped[i] = regexp.QuoteMeta(tok)
		}
		tokRe := regexp.MustCompile(`(?i)(?:` + strings.Join(escaped, "|") + `)`)
		text = tokRe.ReplaceAllString(text, " ")
	}

	// 4) Extract date before normalizing '.' and '-' separators
	date, text := ExtractDate(text)

	// 5) Strip emojis and normalize separators
	text = emojiRe.ReplaceAllString(text, " ")
	text = sepRe.ReplaceAllString(text, " ")
	text = spaceRe.ReplaceAllString(text, " ")
	text = strings.Trim(text, " -")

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
