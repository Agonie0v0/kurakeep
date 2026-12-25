package metadata

import (
	"slices"
	"testing"
)

func TestIsKnownJAVMaleActor(t *testing.T) {
	knownMales := []string{
		// 截图与高频男优
		"貞松大輔", "贞松大辅", "貞松 大輔", "貞松・大輔",
		"結城結弦", "结城结弦", "結城　結弦",
		"小田切ジュン", "小田切纯", "小田切純",
		"藍井優太", "蓝井优太",
		"イセドン内村",
		"吉村卓",
		"中田一平",
		"武田大樹", "武田大树",
		"Qべぇ", "Ｑべぇ", "qべぇ",
		"橋本誠吾", "桥本诚吾",
		"久保田裕也",
		"今井勇太",
		"上田昌宏",
		"山田万次郎",
		"阿部智広", "阿部智广",
		"北野翔",
		"くりぼ",
		"堀尾",
		"園田",
		"杉浦ボッ樹", "杉浦ボッキ",
		"ナルシス小林",
		"優生", "优生",
		"辻隼人",
		"松山伸也",
		"えりぐち",
		"吉野篤史", "吉野笃史",
		// 业界超高频男优
		"しみけん", "清水健",
		"森林原人",
		"黒田悠斗", "黑田悠斗", "黒田将稔",
		"沢井亮", "泽井亮",
		"南佳也",
		"鮫島", "鮫島健介", "鲛岛",
		"玉木玲",
		"トニー大木", "东尼大木",
		"向理来",
		"東惣介", "东惣介",
		"加藤鷹", "加藤鹰",
		"チョコボール向井",
		"大島丈", "大岛丈",
		"沢木和也", "泽木和也",
		"田淵正浩", "田渊正浩",
		"島袋浩", "岛袋浩",
		"山本竜二", "山本龙二",
		"大沢真司", "大泽真司",
		"平井シンジ",
		"平田司",
		"横山一光",
		"鳴沢賢一", "鸣泽贤一",
		"マッスル澤野", "マッスル沢野",
		"渡部拓哉",
		"羽田貴史",
		"安藤太一",
		"日森一",
		"市川哲也",
		"岩下たろう",
		"宇佐木",
		"小沢とおる",
		"左慈半造",
		"澤野ヒロム",
		"志戸哲也",
		"タツ",
		"太宰珍歩",
		"トイボーイ相沢",
		"ナイアガラ翔",
		"中澤チュリン",
		"野島誠",
		"花岡じった",
		"ピエール剣",
		"藤木一真",
		"堀内ハジメ",
		"マスオ",
		"ミートボール吉野",
		"村西とおる",
		"矢野慎二",
		"ラヴズ",
		"ニック",
	}
	for _, name := range knownMales {
		if !IsKnownJAVMaleActor(name) {
			t.Errorf("IsKnownJAVMaleActor(%q) = false, want true", name)
		}
	}

	// 知名女优与短姓/中性词必须绝对零误杀
	mustNotMatch := []string{
		"",
		"   ",
		"松岡すず",
		"桜井",
		"葵",
		"北野未奈",
		"明里つむぎ",
		"白峰ミウ",
		"田中レモン",
		"桃尻かなめ",
		"石川澪",
		"葵つかさ",
		"愛里るい",
		"椎名のあ",
		"楪カレン",
		"山岸逢花",
		"JULIA",
		"春陽モカ",
		"AIKA",
		"星宮一花",
		"広瀬ゆり",
		"竹内有紀",
		"三上悠亜",
		"橋本ありな",
		"新ありな",
		"河北彩花",
		"園田みおん",
		"宇佐木あいか",
		"松島かえで",
		"楓カレン",
		"篠田ゆう",
		"長谷川夕奈",
		"流川莉央",
		"乙アリス",
		"尾崎えりか",
		"櫻井まみ",
		// 明确不收录的短姓/中性词
		"大村",
		"菊池",
		"黒井",
		"千葉",
		"ポチ",
		"望月",
	}
	for _, name := range mustNotMatch {
		if IsKnownJAVMaleActor(name) {
			t.Errorf("IsKnownJAVMaleActor(%q) = true, want false (false positive!)", name)
		}
	}
}

func TestFilterKnownJAVMaleActors(t *testing.T) {
	in := []string{"白峰ミウ", "貞松大輔", "結城結弦", "三上悠亜", "Ｑべぇ", "北野未奈", "北野翔"}
	got := FilterKnownJAVMaleActors(in)
	want := []string{"白峰ミウ", "三上悠亜", "北野未奈"}
	if !slices.Equal(got, want) {
		t.Fatalf("FilterKnownJAVMaleActors = %v, want %v", got, want)
	}

	if gotEmpty := FilterKnownJAVMaleActors(nil); len(gotEmpty) != 0 {
		t.Fatalf("expected empty for nil input, got %v", gotEmpty)
	}
	if gotAllMale := FilterKnownJAVMaleActors([]string{"貞松大輔", "しみけん"}); len(gotAllMale) != 0 {
		t.Fatalf("expected empty when all male, got %v", gotAllMale)
	}
}

func TestActorBlacklistSetAndMatch(t *testing.T) {
	if set := BuildActorBlacklistSet(nil); set != nil {
		t.Fatalf("BuildActorBlacklistSet(nil) = %v, want nil", set)
	}
	if set := BuildActorBlacklistSet([]string{"", "   ", "・・・"}); set != nil {
		t.Fatalf("BuildActorBlacklistSet(blank) = %v, want nil", set)
	}
	if IsActorBlacklisted("John Doe", nil) {
		t.Fatal("IsActorBlacklisted with nil set must return false")
	}

	if got := NormalizeActorMatchKey(" Ｊｏｈｎ・Ｄｏｅ　"); got != "johndoe" {
		t.Fatalf("NormalizeActorMatchKey = %q, want johndoe", got)
	}

	set := BuildActorBlacklistSet([]string{
		" Ｊｏｈｎ　Ｄｏｅ ",
		"テスト・男優",
		"Ｑべぇ",
		"  ",
	})
	if len(set) != 3 {
		t.Fatalf("expected 3 entries in blacklist set, got %d: %v", len(set), set)
	}

	shouldMatch := []string{
		"John Doe",
		"john doe",
		"JOHN-DOE",
		"ＪＯＨＮ　ＤＯＥ",
		"テスト男優",
		"テスト　男優",
		"qべぇ",
		"Qべぇ",
	}
	for _, name := range shouldMatch {
		if !IsActorBlacklisted(name, set) {
			t.Errorf("IsActorBlacklisted(%q) = false, want true", name)
		}
	}

	shouldNotMatch := []string{
		"",
		"   ",
		"Jane Doe",
		"三上悠亜",
		"松島かえで",
	}
	for _, name := range shouldNotMatch {
		if IsActorBlacklisted(name, set) {
			t.Errorf("IsActorBlacklisted(%q) = true, want false", name)
		}
	}
}
