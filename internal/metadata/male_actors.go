package metadata

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// knownJAVMaleActorNames 仅收录明确、高频且无歧义的日区 AV 男优艺名及其常见简繁/假名写法。
// 遵循「宁缺毋滥」原则：绝不收录单字或可能与女优重名的中性艺名或常见姓氏。
var knownJAVMaleActorNames = []string{
	// 常见及截图高频日区男优
	"貞松大輔", "贞松大辅",
	"結城結弦", "结城结弦",
	"小田切ジュン", "小田切纯", "小田切純",
	"藍井優太", "蓝井优太",
	"イセドン内村",
	"吉村卓",
	"中田一平",
	"武田大樹", "武田大树",
	"Qべぇ", "Qべえ", "キューべぇ",
	"橋本誠吾", "桥本诚吾",
	"久保田裕也",
	"今井勇太",
	"上田昌宏",
	"山田万次郎", "山田万二郎",
	"阿部智広", "阿部智广", "阿部智廣",
	"北野翔",
	"くりぼ", "クリボ",
	"堀尾",
	"園田", "园田",
	"杉浦ボッ樹", "杉浦ボッキ",
	"ナルシス小林",
	"優生", "优生",
	"辻隼人",
	"松山伸也",
	"えりぐち",
	"吉野篤史", "吉野笃史",

	// 业界超高频日区男优
	"しみけん", "清水健", "清水けん",
	"森林原人",
	"黒田悠斗", "黑田悠斗", "黒田将稔", "黑田将稔",
	"沢井亮", "泽井亮", "澤井亮",
	"南佳也",
	"鮫島", "鮫島健介", "鲛岛", "鲛岛健介", "サメジマ",
	"玉木玲",
	"トニー大木", "东尼大木", "東尼大木",
	"向理来", "向理來",
	"東惣介", "东惣介", "東總介", "东总介",
	"加藤鷹", "加藤鹰",
	"チョコボール向井",
	"大島丈", "大岛丈",
	"沢木和也", "泽木和也", "澤木和也",
	"田淵正浩", "田渊正浩", "田渕正浩",
	"島袋浩", "岛袋浩",
	"山本竜二", "山本龙二", "山本龍二",
	"大沢真司", "大泽真司", "大澤真司",
	"平井シンジ", "平井シンヂ", "平井真司",
	"平田司",
	"横山一光",
	"鳴沢賢一", "鸣泽贤一", "鳴澤賢一",
	"マッスル澤野", "マッスル沢野", "マッスル泽野",
	"渡部拓哉",
	"羽田貴史", "羽田贵史",
	"安藤太一",
	"日森一",
	"市川哲也",
	"岩下たろう", "岩下太郎",
	"宇佐木",
	"小沢とおる", "小澤とおる", "小泽彻",
	"左慈半造",
	"澤野ヒロム", "沢野ヒロム", "泽野ヒロム",
	"志戸哲也", "志户哲也",
	"タツ",
	"太宰珍歩", "太宰珍步",
	"トイボーイ相沢", "トイボーイ相澤",
	"ナイアガラ翔",
	"中澤チュリン", "中沢チュリン",
	"野島誠", "野岛诚",
	"花岡じった", "花冈じった",
	"ピエール剣", "ピエール剑",
	"藤木一真",
	"堀内ハジメ",
	"マスオ",
	"ミートボール吉野",
	"村西とおる", "村西透",
	"矢野慎二",
	"ラヴズ",
	"ニック",

	// 其他明确且高频的日区男优全名
	"鈴木一徹", "铃木一彻",
	"有馬芳彦", "有马芳彦",
	"月野帯人", "月野带人",
	"東雲怜弥", "东云怜弥",
	"上原千明",
	"橘聖人", "橘圣人",
	"保志健斗",
}

var knownJAVMaleActorSet = func() map[string]struct{} {
	set := make(map[string]struct{}, len(knownJAVMaleActorNames))
	for _, raw := range knownJAVMaleActorNames {
		if k := normalizeMaleActorKey(raw); k != "" {
			set[k] = struct{}{}
		}
	}
	return set
}()

// normalizeMaleActorKey performs NFKC normalization, trims whitespace,
// strips spaces and common punctuation/symbols, and lowercases the result.
func normalizeMaleActorKey(raw string) string {
	s := norm.NFKC.String(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// NormalizeActorMatchKey performs NFKC normalization, trims whitespace,
// strips spaces and common punctuation/symbols, and lowercases the result.
func NormalizeActorMatchKey(raw string) string {
	return normalizeMaleActorKey(raw)
}

// BuildActorBlacklistSet builds a normalized lookup set from a user-configured actor blacklist.
func BuildActorBlacklistSet(blacklist []string) map[string]struct{} {
	if len(blacklist) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(blacklist))
	for _, raw := range blacklist {
		if k := normalizeMaleActorKey(raw); k != "" {
			set[k] = struct{}{}
		}
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

// IsActorBlacklisted reports whether name matches a normalized entry in blacklistSet.
func IsActorBlacklisted(name string, blacklistSet map[string]struct{}) bool {
	if len(blacklistSet) == 0 {
		return false
	}
	key := normalizeMaleActorKey(name)
	if key == "" {
		return false
	}
	_, ok := blacklistSet[key]
	return ok
}

// IsKnownJAVMaleActor reports whether name matches a known Japanese AV male actor.
func IsKnownJAVMaleActor(name string) bool {
	key := normalizeMaleActorKey(name)
	if key == "" {
		return false
	}
	_, ok := knownJAVMaleActorSet[key]
	return ok
}

// FilterKnownJAVMaleActors returns a copy of names with known Japanese AV male actors removed,
// preserving original order and formatting of remaining entries.
func FilterKnownJAVMaleActors(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	out := make([]string, 0, len(names))
	for _, name := range names {
		if IsKnownJAVMaleActor(name) {
			continue
		}
		out = append(out, name)
	}
	return out
}
