// Package subtitle 提供字幕文件识别、匹配、解码/预览/编辑以及在线字幕搜索下载框架。
// 纯 Go 实现（CGO_ENABLED=0），不依赖项目内其他业务包。
package subtitle

import "strings"

// 语言别名表（key 均为小写）。value 可以是 "a+b" 形式的双语代码。
var langAliases = map[string]string{
	// 简体
	"zh-hans": "zh-Hans", "zh-cn": "zh-Hans", "zh-sg": "zh-Hans", "zh-chs": "zh-Hans",
	"zh-hans-cn": "zh-Hans", "zhs": "zh-Hans", "chs": "zh-Hans", "sc": "zh-Hans",
	"gb": "zh-Hans", "gbk": "zh-Hans", "gb2312": "zh-Hans", "gb18030": "zh-Hans", "hans": "zh-Hans",
	"简体": "zh-Hans", "简中": "zh-Hans", "简体中文": "zh-Hans",
	// 繁体
	"zh-hant": "zh-Hant", "zh-tw": "zh-Hant", "zh-hk": "zh-Hant", "zh-mo": "zh-Hant", "zh-cht": "zh-Hant",
	"zh-hant-tw": "zh-Hant", "zh-hant-hk": "zh-Hant", "zht": "zh-Hant", "cht": "zh-Hant", "tc": "zh-Hant",
	"big5": "zh-Hant", "hant": "zh-Hant",
	"繁体": "zh-Hant", "繁體": "zh-Hant", "繁中": "zh-Hant", "繁体中文": "zh-Hant", "繁體中文": "zh-Hant",
	// 中文（未区分）
	"zh": "zh", "chi": "zh", "zho": "zh", "chinese": "zh", "cn": "zh", "chn": "zh", "中文": "zh",
	// 日语
	"ja": "ja", "jp": "ja", "jpn": "ja", "jap": "ja", "japanese": "ja", "ja-jp": "ja",
	"日语": "ja", "日文": "ja", "日語": "ja",
	// 英语
	"en": "en", "eng": "en", "english": "en", "en-us": "en", "en-gb": "en", "英语": "en", "英文": "en",
	// 韩语
	"ko": "ko", "kor": "ko", "korean": "ko", "ko-kr": "ko", "韩语": "ko", "韩文": "ko", "韓語": "ko",
	// 常见中文双语简写
	"简日": "zh-Hans+ja", "繁日": "zh-Hant+ja", "简英": "zh-Hans+en", "繁英": "zh-Hant+en",
	"简繁": "zh-Hans+zh-Hant", "中日": "zh+ja", "中英": "zh+en",
}

var langLabels = map[string]string{
	"zh-Hans": "简体中文", "zh-Hant": "繁体中文", "zh": "中文",
	"ja": "日语", "en": "英语", "ko": "韩语",
}

// NormalizeLang 将各种语言标记归一化为 (code, label)。
// 双语标记（如 chs&jp、zh-en、chs_eng）按出现顺序输出，如 "zh-Hans+ja"；未知返回 ("", "")。
func NormalizeLang(tag string) (code string, label string) {
	t := strings.ToLower(strings.TrimSpace(tag))
	t = strings.TrimLeft(t, ".")
	if t == "" {
		return "", ""
	}
	var codes []string
	seg := strings.FieldsFunc(t, func(r rune) bool {
		return r == '&' || r == '+' || r == ',' || r == '/' || r == '、'
	})
	for _, s := range seg {
		c := normSegment(s)
		if c == "" {
			return "", ""
		}
		for _, p := range strings.Split(c, "+") {
			dup := false
			for _, e := range codes {
				if e == p {
					dup = true
					break
				}
			}
			if !dup {
				codes = append(codes, p)
			}
		}
	}
	if len(codes) == 0 {
		return "", ""
	}
	labels := make([]string, len(codes))
	for i, c := range codes {
		labels[i] = langLabels[c]
	}
	return strings.Join(codes, "+"), strings.Join(labels, "+")
}

func normSegment(seg string) string {
	seg = strings.NewReplacer("_", "-", " ", "-").Replace(strings.TrimSpace(seg))
	if seg == "" {
		return ""
	}
	if v, ok := langAliases[seg]; ok {
		return v
	}
	toks := strings.Split(seg, "-")
	var out []string
	for i := 0; i < len(toks); {
		if i+1 < len(toks) {
			if v, ok := langAliases[toks[i]+"-"+toks[i+1]]; ok {
				out = append(out, v)
				i += 2
				continue
			}
		}
		v, ok := langAliases[toks[i]]
		if !ok {
			return ""
		}
		out = append(out, v)
		i++
	}
	return strings.Join(out, "+")
}

// LangSuffix 返回规范文件后缀（含点），如 ".zh-Hans"；未知返回 ""。
func LangSuffix(code string) string {
	c, _ := NormalizeLang(code)
	if c == "" {
		return ""
	}
	return "." + c
}

// langMatches 判断结果语言 have 是否满足期望语言 want（zh 与 zh-Hans/zh-Hant 互相兼容）。
func langMatches(have, want string) bool {
	if have == "" || want == "" || have == want {
		return true
	}
	hz, wz := strings.HasPrefix(have, "zh"), strings.HasPrefix(want, "zh")
	if hz && wz && (have == "zh" || want == "zh") {
		return true
	}
	return false
}
