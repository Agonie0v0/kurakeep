package subtitle

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var subExts = map[string]bool{
	".srt": true, ".ass": true, ".ssa": true, ".vtt": true, ".sub": true, ".idx": true, ".sup": true,
}

var videoExts = map[string]bool{
	".mp4": true, ".mkv": true, ".avi": true, ".wmv": true, ".mov": true, ".ts": true, ".m2ts": true,
	".flv": true, ".rmvb": true, ".rm": true, ".mpg": true, ".mpeg": true, ".iso": true, ".webm": true,
	".m4v": true, ".strm": true, ".vob": true,
}

// Info 是字幕文件名解析结果。
type Info struct {
	IsSubtitle bool
	Ext        string // 小写，含点
	Lang       string // 归一化语言代码，未知为 ""
	LangSuffix string // 规范后缀，如 ".zh-Hans"
	Part       int    // 分段（CD2 → 2），无则 0
	Stem       string // 去掉扩展名与语言标记后的名称
	Forced     bool
	SDH        bool
	Default    bool
}

// cjkTags 是文件名末尾的中文字幕标记（按长度降序匹配）。
var cjkTags = func() []string {
	t := []string{
		"简体中文字幕", "繁体中文字幕", "繁體中文字幕", "简体中文", "繁体中文", "繁體中文",
		"简体字幕", "繁体字幕", "繁體字幕", "中文字幕", "简日", "繁日", "简英", "繁英", "简繁",
		"简中", "繁中", "简体", "繁体", "繁體", "中字", "中文", "字幕",
	}
	sort.SliceStable(t, func(i, j int) bool { return len(t[i]) > len(t[j]) })
	return t
}()

// cjkLang 将中文字幕标记（如 "简体中文字幕"、"中字"）转为语言代码；"字幕" 本身不含语言信息。
func cjkLang(tag string) string {
	if tag == "中字" {
		return "zh"
	}
	c, _ := NormalizeLang(strings.TrimSuffix(tag, "字幕"))
	return c
}

func baseName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		return name[i+1:]
	}
	return name
}

func dirName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		return strings.ToLower(strings.ReplaceAll(name[:i], `\`, "/"))
	}
	return ""
}

func extOf(base string) string {
	i := strings.LastIndex(base, ".")
	if i <= 0 {
		return ""
	}
	return strings.ToLower(base[i:])
}

func mergeLang(newer, old string) string {
	if old == "" {
		return newer
	}
	var out []string
	seen := map[string]bool{}
	for _, c := range strings.Split(newer+"+"+old, "+") {
		if c != "" && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return strings.Join(out, "+")
}

const trailSeps = " _-.[(（【"

// stripTags 从 stem 末尾反复剥离语言/forced/sdh/default 标记。
func stripTags(stem string) (out, lang string, forced, sdh, def bool) {
	s := strings.TrimSpace(stem)
	for iter := 0; iter < 6; iter++ {
		t := strings.TrimRight(s, "])）】 ")
		// 1) .tag
		if i := strings.LastIndex(t, "."); i > 0 {
			tag := strings.ToLower(t[i+1:])
			matched := true
			switch tag {
			case "forced":
				forced = true
			case "sdh", "cc", "hi":
				sdh = true
			case "default":
				def = true
			default:
				if c, _ := NormalizeLang(tag); c != "" {
					lang = mergeLang(c, lang)
				} else {
					matched = false
				}
			}
			if matched {
				s = strings.TrimRight(t[:i], trailSeps)
				continue
			}
		}
		// 2) 中文字幕标记
		cjk := false
		for _, k := range cjkTags {
			if strings.HasSuffix(t, k) && len(t) > len(k) {
				if c := cjkLang(k); c != "" {
					lang = mergeLang(c, lang)
				}
				s = strings.TrimRight(t[:len(t)-len(k)], trailSeps)
				cjk = true
				break
			}
		}
		if cjk {
			continue
		}
		// 3) _tag / -tag / " tag"
		if i := strings.LastIndexAny(t, "_- []()（）【】"); i > 0 {
			tag := strings.ToLower(t[i+1:])
			matched := true
			switch tag {
			case "forced":
				forced = true
			case "sdh":
				sdh = true
			default:
				if c, _ := NormalizeLang(tag); c != "" {
					lang = mergeLang(c, lang)
				} else {
					matched = false
				}
			}
			if matched {
				s = strings.TrimRight(t[:i], trailSeps)
				continue
			}
		}
		break
	}
	return strings.TrimSpace(s), lang, forced, sdh, def
}

// ParseSubtitleFile 解析字幕文件名。
func ParseSubtitleFile(name string) Info {
	base := baseName(name)
	ext := extOf(base)
	if !subExts[ext] {
		return Info{Ext: ext}
	}
	stem, lang, forced, sdh, def := stripTags(base[:len(base)-len(ext)])
	_, part, _ := analyzeStem(stem)
	return Info{
		IsSubtitle: true, Ext: ext, Lang: lang, LangSuffix: LangSuffix(lang),
		Part: part, Stem: stem, Forced: forced, SDH: sdh, Default: def,
	}
}

var (
	reNoise = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:2160p|1080[pi]|720p|480p|4k|8k|uhd|fhd|hd|x264|x265|h\.?264|h\.?265|hevc|avc|aac|ac3|dts|flac|web-?dl|webrip|blu-?ray|bdrip|hdrip|uncensored|60fps|10bit|hdr)(?:[^A-Za-z0-9]|$)`)
	reSite  = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])[a-z0-9\-]+\.(?:com|net|org|cc|me|tv|xyz|vip|top|info|app)(?:[@\]\) _\-]|$)`)
	rePart  = regexp.MustCompile(`(?:^|[^A-Z])(CD|DISC|DISK|PART)[-_. ]?(\d{1,2})(?:[^A-Z0-9]|$)`)
	reFC2   = regexp.MustCompile(`(?:^|[^A-Z0-9])FC2[-_ ]?(?:PPV[-_ ]?)?(\d{5,8})(?:[^0-9]|$)`)
	reStd   = regexp.MustCompile(`(?:^|[^A-Z0-9])\d{0,4}([A-Z]{2,8})[-_]?(\d{2,5})(?:[^0-9]|$)`)
	reDate  = regexp.MustCompile(`(?:^|[^0-9])(\d{6})[-_](\d{2,3})(?:[^0-9]|$)`)
	reRestL = regexp.MustCompile(`^[-_. ]?(UC|C|U|A|B)(?:[^A-Z0-9]|$)`)
	reRestN = regexp.MustCompile(`^[-_]([1-9])(?:[^0-9A-Z]|$)`)
)

// analyzeStem 从（已去语言标记的）stem 提取作品 key 与分段。
// coded=true 表示识别出番号；否则 key 为规范化后的全名回退值。
func analyzeStem(stem string) (key string, part int, coded bool) {
	s := stem
	for i := 0; i < 4; i++ {
		n := reSite.ReplaceAllString(s, " ")
		n = reNoise.ReplaceAllString(n, " ")
		if n == s {
			break
		}
		s = n
	}
	s = strings.ToUpper(s)
	if m := rePart.FindStringSubmatchIndex(s); m != nil {
		part, _ = strconv.Atoi(s[m[4]:m[5]])
		s = s[:m[2]] + " " + s[m[5]:]
	}
	if m := reFC2.FindStringSubmatch(s); m != nil {
		return "FC2-PPV-" + strings.TrimLeft(m[1], "0"), part, true
	}
	if m := reStd.FindStringSubmatchIndex(s); m != nil {
		letters, digits := s[m[2]:m[3]], s[m[4]:m[5]]
		n := strings.TrimLeft(digits, "0")
		for len(n) < 3 {
			n = "0" + n
		}
		if part == 0 {
			rest := s[m[5]:]
			if r := reRestL.FindStringSubmatch(rest); r != nil {
				switch r[1] {
				case "A":
					part = 1
				case "B":
					part = 2
				}
			} else if r := reRestN.FindStringSubmatch(rest); r != nil {
				part, _ = strconv.Atoi(r[1])
			}
		}
		return letters + "-" + n, part, true
	}
	if m := reDate.FindStringSubmatch(s); m != nil {
		return m[1] + "-" + m[2], part, true
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r > 0x7f {
			b.WriteRune(r)
		}
	}
	return b.String(), part, false
}

func stripKnownExt(base string) string {
	if e := extOf(base); subExts[e] || videoExts[e] {
		return base[:len(base)-len(e)]
	}
	return base
}

// analyzeFile 对任意视频/字幕文件名提取 (key, part, stem, coded)。
func analyzeFile(name string) (key string, part int, stem string, coded bool) {
	stem, _, _, _, _ = stripTags(stripKnownExt(baseName(name)))
	key, part, coded = analyzeStem(stem)
	return
}

// WorkKey 返回文件名对应的作品标识，如 "ABC-123"、"FC2-PPV-1234567"、"GANA-1234"。
// 分辨率/编码/语言标记及 CD1/part2/-A/-B/-C 等后缀会被忽略。无法识别番号时返回规范化全名。
func WorkKey(name string) string {
	k, _, _, _ := analyzeFile(name)
	return k
}
