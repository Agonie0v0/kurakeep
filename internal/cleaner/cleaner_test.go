package cleaner

import (
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

const mb = 1024 * 1024

func TestIsVideo(t *testing.T) {
	valid := []string{
		"a.mp4", "a.MKV", "b.avi", "c.mov", "d.wmv", "e.ts", "f.m2ts",
		"g.flv", "h.webm", "i.rmvb", "j.mpg", "k.mpeg", "l.m4v", "m.3gp",
	}
	for _, name := range valid {
		if !IsVideo(name) {
			t.Errorf("IsVideo(%q) = false, want true", name)
		}
	}

	invalid := []string{"a.srt", "b.ass", "cover.jpg", ".mp4", "noext"}
	for _, name := range invalid {
		if IsVideo(name) {
			t.Errorf("IsVideo(%q) = true, want false", name)
		}
	}
}

func TestExtractDate(t *testing.T) {
	cases := []struct {
		in       string
		wantDate string
		wantRest string
	}{
		{"主播小美 2023-12-31 直播回放", "2023-12-31", "主播小美   直播回放"},
		{"糖心 2024.5.1 Vlog", "2024-05-01", "糖心   Vlog"},
		{"2024年08月09日 合集", "2024-08-09", "合集"},
		{"20240501_test", "2024-05-01", "_test"},
		{"编号2024123456无日期", "", "编号2024123456无日期"},
		{"无日期视频", "", "无日期视频"},
	}

	for _, tc := range cases {
		d, r := ExtractDate(tc.in)
		if d != tc.wantDate || r != tc.wantRest {
			t.Errorf("ExtractDate(%q) = (%q, %q), want (%q, %q)", tc.in, d, r, tc.wantDate, tc.wantRest)
		}
	}
}

func TestCleanTitleFromV1Suite(t *testing.T) {
	words := config.DefaultWords()

	// Domain, forum bracket, and date removed cleanly
	got1 := CleanTitle("[某某论坛发布] 糖心Vlog 小猫咪的日常 2024.05.01 www.abc123.com.mp4", 60, words)
	if got1 != "糖心Vlog 小猫咪的日常" {
		t.Errorf("got1 = %q, want %q", got1, "糖心Vlog 小猫咪的日常")
	}

	// Date stripped, subject keywords kept
	got2 := CleanTitle("主播小美 2023-12-31 直播回放.mp4", 60, words)
	if got2 != "主播小美 直播回放" {
		t.Errorf("got2 = %q, want %q", got2, "主播小美 直播回放")
	}

	// Custom words respected without mutating defaults
	custom := config.DefaultWords()
	custom.AdWords = append(slices.Clone(custom.AdWords), "夜店邂逅")
	if got := CleanTitle("国产剧情 夜店邂逅.mp4", 60, custom); got != "国产剧情" {
		t.Errorf("custom words clean = %q, want 国产剧情", got)
	}
	if got := CleanTitle("国产剧情 夜店邂逅.mp4", 60, words); got != "国产剧情 夜店邂逅" {
		t.Errorf("default words clean = %q, want 国产剧情 夜店邂逅", got)
	}

	// NFKC fullwidth, emoji, tech tokens, date, non-ad bracket content kept, folder domain stripped
	got3 := CleanTitle("【原创】ＡＶＧ　小猫咪🔥 1080P x265 完整版 2024.05.01 www.xx.com", 60, words)
	if got3 != "原创 AVG 小猫咪" {
		t.Errorf("got3 = %q, want %q", got3, "原创 AVG 小猫咪")
	}

	// Fallback to original stem when everything was stripped
	got4 := CleanTitle("[永久地址发布].mp4", 60, words)
	if got4 != "[永久地址发布]" {
		t.Errorf("got4 = %q, want %q", got4, "[永久地址发布]")
	}

	// Rune truncation (never splits multi-byte CJK runes)
	got5 := CleanTitle("中文标题测试非常长的内容截断验证.mp4", 6, words)
	if got5 != "中文标题测试" {
		t.Errorf("got5 = %q, want 中文标题测试", got5)
	}
}

func TestChooseTitleSource(t *testing.T) {
	if got := ChooseTitleSource("糖心 小猫咪 2024.05.01", "正片.mp4"); got != "糖心 小猫咪 2024.05.01" {
		t.Errorf("got %q, want folder name", got)
	}
	for _, generic := range []string{"新建文件夹", "新建文件夾", "New Folder", "下载", "Download", "未命名", "Untitled", "资源", "视频", "影片", ""} {
		if got := ChooseTitleSource(generic, "视频正片.mp4"); got != "视频正片.mp4" {
			t.Errorf("ChooseTitleSource(%q) = %q, want 视频正片.mp4", generic, got)
		}
	}
}

func TestPickMainVideo(t *testing.T) {
	files := []VideoCandidate{
		{ID: "1", Name: "广告.mp4", Size: 5 * mb},
		{ID: "2", Name: "小预览.mp4", Size: 49 * mb},
		{ID: "3", Name: "正片.mp4", Size: 900 * mb},
		{ID: "4", Name: "花絮.mkv", Size: 120 * mb},
		{ID: "5", Name: "说明.txt", Size: 2000 * mb},
	}

	got := PickMainVideo(files, 50*mb)
	if got == nil || got.ID != "3" || got.Name != "正片.mp4" {
		t.Fatalf("PickMainVideo = %+v, want ID 3", got)
	}

	if none := PickMainVideo([]VideoCandidate{{ID: "1", Name: "广告.mp4", Size: 5 * mb}}, 50*mb); none != nil {
		t.Fatalf("expected nil when no video meets minSizeBytes, got %+v", none)
	}
}

func TestCleanTitleRealWorldNoisyCases(t *testing.T) {
	// Deliberately use a minimal legacy WordsConfig (empty custom lists) to verify built-in rules
	// protect deployments whose SQLite DB still holds older word lists.
	legacyWords := config.WordsConfig{
		AdWords:      []string{"永久地址"},
		BracketHints: []string{"论坛"},
		TechTokens:   []string{"1080p"},
	}

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "user reported 98T.la + short date + promo + 4K修复版60帧率",
			raw:  "www.98T.la@3月11日新作日理万机女房东-娜娜（4K修复版60帧率）.mp4",
			want: "日理万机女房东 娜娜",
		},
		{
			name: "hhd800 + full date + promo bracket + 1080P高清60帧无水印版",
			raw:  "hhd800.com@2024.05.01【最新首发】糖心Vlog-小猫咪的日常(1080P高清60帧无水印版).mp4",
			want: "糖心Vlog 小猫咪的日常",
		},
		{
			name: "domain in bracket + 重磅新作 + AI修复4K高码率",
			raw:  "【98堂最新地址 sehuatang.org】重磅新作 玩偶姐姐 森林第一集 [AI修复4K高码率].mkv",
			want: "玩偶姐姐 森林第一集",
		},
		{
			name: "91porn.cc@ + CJK full date + 原画无删减60FPS",
			raw:  "91porn.cc@极品女神 2025年02月14日 情人节特辑 (原画无删减60FPS).mp4",
			want: "极品女神 情人节特辑",
		},
		{
			name: "leading @tag + short date 号 + 蓝光120帧补帧版",
			raw:  "98T@3月5号最新首发 娜娜 温泉旅行（蓝光120帧补帧版）.mp4",
			want: "娜娜 温泉旅行",
		},
		{
			name: "year-month and bracketed date stripped while keeping middle semantic words",
			raw:  "[2024.05.01] 2024年5月 娜娜温泉特辑 女房东独家秘闻.mp4",
			want: "娜娜温泉特辑 女房东独家秘闻",
		},
		{
			name: "AI4K adjacent and nested promo prefixes",
			raw:  "abc123.fun@最新 独家 玩偶姐姐（AI4K重制版）.mp4",
			want: "玩偶姐姐",
		},
		{
			name: "double domain + LosslessCut timecode range + seg1",
			raw:  "www.98T.la@www.98T.la@01幼师-00.00.00.000-00.17.35.133-seg1.mp4",
			want: "01幼师",
		},
		{
			name: "LosslessCut timecode range + merged",
			raw:  "小美-00.12.34.567-01.05.20.000-merged.mp4",
			want: "小美",
		},
		{
			name: "underscore timecode + cut2",
			raw:  "女房东_00_05_10_cut2.mp4",
			want: "女房东",
		},
		{
			name: "WeChat mmexport prefix + timestamp",
			raw:  "热舞_mmexport1712345678901.mp4",
			want: "热舞",
		},
		{
			name: "camera VID_YYYYMMDD_HHMMSS_N export",
			raw:  "闺蜜自拍 VID_20250311_153022_1.mp4",
			want: "闺蜜自拍",
		},
		{
			name: "standalone numeric timestamp + pure hex hash",
			raw:  "黑丝女神 1712345678901 a1b2c3d4e5f6.mp4",
			want: "黑丝女神",
		},
		{
			name: "UUID + high-alternation random ID",
			raw:  "娜娜 550e8400-e29b-41d4-a716-446655440000 k9x2p8m4q7.mp4",
			want: "娜娜",
		},
		{
			name: "false-positive protection for CJK numbers units and handles",
			raw:  "91大神 18岁00后学妹 170cm 5000元 糖心Vlog OnlyFans Nana99.mp4",
			want: "91大神 18岁00后学妹 170cm 5000元 糖心Vlog Nana99",
		},
		{
			name: "pure-timestamp fallback preserves original stem",
			raw:  "1712345678901.mp4",
			want: "1712345678901",
		},
		{
			name: "bracketed machine noise and Bilibili BV id stripped",
			raw:  "[550e8400-e29b-41d4-a716-446655440000] 小美 [00.01.00.000-00.05.00.000] BV1xx411c7mD.mp4",
			want: "小美",
		},
		{
			name: "numeric chain and date followed by serial does not leak year",
			raw:  "2024.05.01_02_小美 123_456_789.mp4",
			want: "02 小美",
		},
		{
			name: "ad bracket + date + tech fallback never resurrects ad domain",
			raw:  "【最新地址www.xxx.com】2024-05-20_1080p.mp4",
			want: "2024-05-20_1080p",
		},
		{
			name: "ad bracket + pure digits fallback never resurrects ad forum bracket",
			raw:  "【广告论坛】886699.mp4",
			want: "886699",
		},
		{
			name: "leading domain@ + date fallback never resurrects domain",
			raw:  "www.98T.la@2024-05-20.mp4",
			want: "2024-05-20",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CleanTitle(tc.raw, 60, legacyWords)
			if got != tc.want {
				t.Errorf("CleanTitle(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestParseSerialVideo(t *testing.T) {
	words := config.DefaultWords()

	serialCases := []struct {
		name      string
		wantOK    bool
		wantLabel string
		wantOrder int
		padWidth  int
	}{
		{"01.mp4", true, "01", 1, 2},
		{"2.mkv", true, "02", 2, 2},
		{"010.mp4", true, "10", 10, 2},
		{"001.mp4", true, "001", 1, 3},
		{"P1.mp4", true, "01", 1, 2},
		{"EP02_1080p.mp4", true, "02", 2, 2},
		{"Part 3 (4K修复版).mkv", true, "03", 3, 2},
		{"VID_004.mp4", true, "004", 4, 3},
		{"20240501_02.mp4", true, "02", 2, 2},
		{"2024.05.01_02.mp4", true, "02", 2, 2},
		{"00.00.00.000-00.17.35.133-seg1.mp4", true, "01", 1, 2},
		{"00.17.35.133-00.35.00.000-seg2.mp4", true, "02", 2, 2},
		{"segment_03.mp4", true, "03", 3, 2},
		{"cut-4.mp4", true, "04", 4, 2},
		{"第1集.mp4", true, "01", 1, 2},
		{"第05部.mp4", true, "05", 5, 2},
		{"上集.mp4", true, "上", 1, 2},
		{"下.mp4", true, "下", 3, 2},
		{"前篇.mp4", true, "前篇", 1, 2},
		{"后篇.mp4", true, "后篇", 2, 2},
		{"A.mp4", true, "A", 1, 2},
		// Non-serial videos must NOT be flagged
		{"正片.mp4", false, "", 0, 2},
		{"1080p.mp4", false, "", 0, 2},
		{"2024-05-01.mp4", false, "", 0, 2},
		{"日理万机女房东 01.mp4", false, "", 0, 2},
		{"小美_1.mp4", false, "", 0, 2},
	}

	for _, tc := range serialCases {
		got := ParseSerialVideo(tc.name, words)
		if got.IsSerial != tc.wantOK {
			t.Errorf("ParseSerialVideo(%q).IsSerial = %v, want %v (got=%+v)", tc.name, got.IsSerial, tc.wantOK, got)
			continue
		}
		if !tc.wantOK {
			continue
		}
		if got.Order != tc.wantOrder {
			t.Errorf("ParseSerialVideo(%q).Order = %d, want %d", tc.name, got.Order, tc.wantOrder)
		}
		if lbl := FormatSerialLabel(got, tc.padWidth); lbl != tc.wantLabel {
			t.Errorf("FormatSerialLabel(%q) = %q, want %q", tc.name, lbl, tc.wantLabel)
		}
	}
}

func TestToSimplifiedTableInvariants(t *testing.T) {
	if len(trad2simpMap) < 900 {
		t.Fatalf("trad2simpMap size = %d, want >= 900", len(trad2simpMap))
	}
	for k, v := range trad2simpMap {
		if k == v {
			t.Errorf("identity mapping in trad2simpMap: %q", k)
		}
		if !unicode.Is(unicode.Han, k) || !unicode.Is(unicode.Han, v) {
			t.Errorf("non-Han mapping in trad2simpMap: %q -> %q", k, v)
		}
		if v2, chained := trad2simpMap[v]; chained {
			t.Errorf("chained mapping in trad2simpMap: %q -> %q -> %q", k, v, v2)
		}
	}

	// Default simplified word lists must remain untouched.
	defaults := config.DefaultWords()
	for _, list := range [][]string{defaults.AdWords, defaults.BracketHints, defaults.TechTokens} {
		for _, w := range list {
			if got := ToSimplified(w); got != w {
				t.Errorf("ToSimplified altered simplified default word %q -> %q", w, got)
			}
		}
	}
}

func TestToSimplifiedPhrasesAndCharacters(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"Hello 1080p x265.mp4", "Hello 1080p x265.mp4"},
		{"檔案夾", "文件夹"},
		{"網路連結", "网络链接"},
		{"軟體記憶體", "软件内存"},
		{"發布頁 發佈頁", "发布页 发布页"},
		{"無刪減 無碼 畫質", "无删减 无码 画质"},
		{"論壇 社區 廣告 視頻 影片 字幕 完整版 藍光 臺灣", "论坛 社区 广告 视频 影片 字幕 完整版 蓝光 台湾"},
		{"【最新發布頁】2025-05-01 台灣正妹無刪減高清版.mp4", "【最新发布页】2025-05-01 台湾正妹无删减高清版.mp4"},
		{"澳門威尼斯人 獨家首發 國語中字 重製版 補幀", "澳门威尼斯人 独家首发 国语中字 重制版 补帧"},
		{"長髮正妹在房間裡面吃拉麵 紀錄影片", "长发正妹在房间里面吃拉面 纪录影片"},
	}
	for _, tc := range cases {
		got := ToSimplified(tc.in)
		if got != tc.want {
			t.Errorf("ToSimplified(%q) = %q, want %q", tc.in, got, tc.want)
		}
		// Must be strictly idempotent.
		if again := ToSimplified(got); again != got {
			t.Errorf("ToSimplified not idempotent: %q -> %q -> %q", tc.in, got, again)
		}
	}
}

func TestCleanTitleWithOptionsTraditionalAndAliases(t *testing.T) {
	words := config.DefaultWords()

	// Traditional Chinese ad bracket & edition tokens are fully stripped when NormalizeSimplified is true.
	rawTrad := "【最新發布頁】2025-05-01 台灣正妹無刪減高清版.mp4"
	if got := CleanTitle(rawTrad, 60, words); got != "台湾正妹" {
		t.Errorf("CleanTitle(%q) = %q, want %q", rawTrad, got, "台湾正妹")
	}

	// Disabling NormalizeSimplified keeps Traditional characters intact.
	gotRaw := CleanTitleWithOptions("2025-05-01 台灣正妹.mp4", 60, words, CleanOptions{NormalizeSimplified: false})
	if gotRaw != "台灣正妹" {
		t.Errorf("CleanTitleWithOptions(NormalizeSimplified=false) = %q, want %q", gotRaw, "台灣正妹")
	}

	// Aliases: case-insensitive, longest pattern first, no double expansion, ASCII boundary safety.
	aliases := []TitleAlias{
		{Pattern: "tx", Canonical: "糖心"},
		{Pattern: "txvlog", Canonical: "糖心Vlog"},
		{Pattern: "玩偶", Canonical: "玩偶姐姐"},
		{Pattern: "麻豆", Canonical: "麻豆傳媒"},
	}

	aliasCases := []struct {
		raw    string
		maxLen int
		want   string
	}{
		{"TXVlog 小猫咪的日常 2024.05.01.mp4", 60, "糖心Vlog 小猫咪的日常"},
		{"TX 小猫咪的日常.mp4", 60, "糖心 小猫咪的日常"},
		{"玩偶 森林第一集.mp4", 60, "玩偶姐姐 森林第一集"},
		{"玩偶姐姐 森林第一集.mp4", 60, "玩偶姐姐 森林第一集"},
		{"麻豆传媒 沈娜娜.mp4", 60, "麻豆传媒 沈娜娜"},
		{"麻豆傳媒 沈娜娜.mp4", 60, "麻豆传媒 沈娜娜"},
		{"麻豆 沈娜娜.mp4", 60, "麻豆传媒 沈娜娜"},
		{"Matrix 黑客帝国.mp4", 60, "Matrix 黑客帝国"},
		{"TXVlog 超长标题截断测试内容.mp4", 8, "糖心Vlog 超"},
	}
	for _, tc := range aliasCases {
		got := CleanTitleWithOptions(tc.raw, tc.maxLen, words, CleanOptions{
			NormalizeSimplified: true,
			Aliases:             aliases,
		})
		if got != tc.want {
			t.Errorf("CleanTitleWithOptions(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestParseSerialVideoWithOptionsTraditional(t *testing.T) {
	words := config.DefaultWords()

	cases := []struct {
		name      string
		wantOK    bool
		wantOrder int
		wantLabel string
	}{
		{"第1話.mp4", true, 1, "01"},
		{"第02節.mp4", true, 2, "02"},
		{"後篇.mp4", true, 2, "后篇"},
		{"上輯.mp4", true, 1, "上"},
		{"下輯.mkv", true, 3, "下"},
		{"【最新發布頁】第3話.mp4", true, 3, "03"},
	}
	for _, tc := range cases {
		got := ParseSerialVideo(tc.name, words)
		if got.IsSerial != tc.wantOK || got.Order != tc.wantOrder || FormatSerialLabel(got, 2) != tc.wantLabel {
			t.Errorf("ParseSerialVideo(%q) = %+v (label=%q), want ok=%v order=%d label=%q",
				tc.name, got, FormatSerialLabel(got, 2), tc.wantOK, tc.wantOrder, tc.wantLabel)
		}
	}

	if got := ParseSerialVideoWithOptions("第1話.mp4", words, false); got.IsSerial {
		t.Errorf("expected IsSerial=false when normalizeSimplified=false on 第1話.mp4, got %+v", got)
	}
}

func TestExtractSourceTag(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"www.98T.la@3月11日新作日理万机女房东.mp4", "98t.la"},
		{"【98堂最新地址 sehuatang.org】重磅新作 玩偶姐姐.mkv", "sehuatang.org"},
		{"https://www.Abc123.COM/path/v1 小猫咪.mp4", "abc123.com"},
		{"98T@3月5号最新首发 娜娜.mp4", "98t@"},
		{"@TGChannel_VIP 精彩合集.mp4", "@tgchannel_vip"},
		{"【色花堂最新發布頁】台灣正妹.mp4", "色花堂最新发布页"},
		{"[某某论坛发布] 糖心Vlog 小猫咪.mp4", "某某论坛发布"},
		{"【原创】小猫咪的日常.mp4", ""},
		{"主播小美 2023-12-31 直播回放.mp4", ""},
	}
	for _, tc := range cases {
		if got := ExtractSourceTag(tc.raw); got != tc.want {
			t.Errorf("ExtractSourceTag(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestMatchBlockedSource(t *testing.T) {
	blocked := []string{"sehuatang.org", "澳门威尼斯人", "98t@"}

	if got := MatchBlockedSource([]string{"www.SehuaTang.ORG@foo.mp4"}, blocked); got != "sehuatang.org" {
		t.Errorf("got %q, want sehuatang.org", got)
	}
	if got := MatchBlockedSource([]string{"【澳門威尼斯人】正片.mp4"}, blocked); got != "澳门威尼斯人" {
		t.Errorf("got %q, want 澳门威尼斯人", got)
	}
	if got := MatchBlockedSource([]string{"【澳门威尼斯人】正片.mp4"}, []string{"澳門威尼斯人"}); got != "澳門威尼斯人" {
		t.Errorf("got %q, want 澳門威尼斯人", got)
	}
	if got := MatchBlockedSource([]string{"dir", "98T@新片.mp4"}, blocked); got != "98t@" {
		t.Errorf("got %q, want 98t@", got)
	}
	if got := MatchBlockedSource([]string{"正常标题.mp4"}, blocked); got != "" {
		t.Errorf("got %q, want empty", got)
	}
}

func TestComputeCNFingerprint(t *testing.T) {
	cases := []struct {
		raw   string
		title string
		want  string
	}{
		{"主播小美 2024-05-01 直播.mp4", "主播小美 直播回放", "cn:主播小美直播回放:2024-05-01"},
		{"玩偶姐姐 森林第一集.mp4", "玩偶姐姐 森林第一集", "cn:玩偶姐姐森林第一集:"},
		{"2024.05.01_test.mp4", "糖心 Vlog 小猫", "cn:糖心vlog小猫:2024-05-01"},
		{"2024-05-01.mp4", "玩偶姐姐", "cn:玩偶姐姐:2024-05-01"},
		{"2024-05-01.mp4", "小 美", ""},
		{"2024-05-01.mp4", "未命名视频", ""},
		{"2024-05-01.mp4", "", ""},
		{"2024-05-01.mp4", "   ", ""},
	}
	for _, tc := range cases {
		if got := ComputeCNFingerprint(tc.raw, tc.title); got != tc.want {
			t.Errorf("ComputeCNFingerprint(%q, %q) = %q, want %q", tc.raw, tc.title, got, tc.want)
		}
	}
}

func TestQualityParsingAndJSON(t *testing.T) {
	if got := TierFromHeight(2160); got != "4K" {
		t.Errorf("TierFromHeight(2160) = %q", got)
	}
	if got := TierFromHeight(1080); got != "1080p" {
		t.Errorf("TierFromHeight(1080) = %q", got)
	}
	if got := TierFromHeight(720); got != "720p" {
		t.Errorf("TierFromHeight(720) = %q", got)
	}
	if got := TierFromHeight(480); got != "SD" {
		t.Errorf("TierFromHeight(480) = %q", got)
	}
	if got := TierFromHeight(0); got != "" {
		t.Errorf("TierFromHeight(0) = %q", got)
	}

	if QualityRank("4K") != 4 || QualityRank("1080p") != 3 || QualityRank("720p") != 2 || QualityRank("SD") != 1 || QualityRank("") != 0 {
		t.Fatalf("unexpected QualityRank values")
	}

	cases := []struct {
		names     []string
		wantTier  string
		wantCodec string
		wantW     int
		wantH     int
		wantSrc   string
	}{
		{[]string{"玩偶姐姐 4K修复版 HEVC.mp4"}, "4K", "hevc", 0, 0, "filename"},
		{[]string{"movie.2160p.x265.mkv"}, "4K", "hevc", 0, 0, "filename"},
		{[]string{"movie.UHD.AV1.mp4"}, "4K", "av1", 0, 0, "filename"},
		{[]string{"video_3840x2160_H.265.mp4"}, "4K", "hevc", 3840, 2160, "filename"},
		{[]string{"小猫咪 1080p60fps x264.mp4"}, "1080p", "h264", 0, 0, "filename"},
		{[]string{"video_FHD_AVC.mkv"}, "1080p", "h264", 0, 0, "filename"},
		{[]string{"clip_1920x1080.mp4"}, "1080p", "", 1920, 1080, "filename"},
		{[]string{"vertical_1080x1920.mp4"}, "1080p", "", 1080, 1920, "filename"},
		{[]string{"vertical_720x1280.mp4"}, "720p", "", 720, 1280, "filename"},
		{[]string{"clip.720i.mp4"}, "720p", "", 0, 0, "filename"},
		{[]string{"clip_HD.mp4"}, "720p", "", 0, 0, "filename"},
		{[]string{"clip_480p.mp4"}, "SD", "", 0, 0, "filename"},
		{[]string{"clip_540p.mp4"}, "SD", "", 0, 0, "filename"},
		{[]string{"clip_SD.mp4"}, "SD", "", 0, 0, "filename"},
		{[]string{"合集目录 4K", "01_H265.mkv"}, "4K", "hevc", 0, 0, "filename"},
		// False positive guards
		{[]string{"hhd800.com@小猫咪的日常.mp4"}, "", "", 0, 0, ""},
		{[]string{"SDDE-123.mp4"}, "", "", 0, 0, ""},
		{[]string{"HDKA-001.mp4"}, "", "", 0, 0, ""},
	}
	for _, tc := range cases {
		got := ParseQualityFromNames(tc.names...)
		if got.Tier != tc.wantTier || got.Codec != tc.wantCodec || got.Width != tc.wantW || got.Height != tc.wantH || got.Source != tc.wantSrc {
			t.Errorf("ParseQualityFromNames(%v) = %+v, want tier=%q codec=%q %dx%d src=%q",
				tc.names, got, tc.wantTier, tc.wantCodec, tc.wantW, tc.wantH, tc.wantSrc)
		}
	}

	if empty := MarshalQualityJSON(QualityInfo{}); empty != "" {
		t.Errorf("MarshalQualityJSON(empty) = %q, want empty", empty)
	}
	orig := QualityInfo{Width: 1920, Height: 1080, Codec: "hevc", Bitrate: 4500000, Duration: 123.5, Tier: "1080p", Source: "ffprobe"}
	encoded := MarshalQualityJSON(orig)
	decoded := UnmarshalQualityJSON(encoded)
	if decoded != orig {
		t.Errorf("QualityInfo JSON round-trip mismatch: got %+v, want %+v (json=%s)", decoded, orig, encoded)
	}
	if bad := UnmarshalQualityJSON("{not-json"); bad != (QualityInfo{}) {
		t.Errorf("expected zero QualityInfo on invalid JSON, got %+v", bad)
	}
}

func TestHasMeaningfulKeywordAndSeriesPrefixAndVideoNamePreservesTechTags(t *testing.T) {
	words := config.DefaultWords()

	// 1. HasMeaningfulKeyword distinguishes real subject keywords from random hashes, exports, Topaz tags, and serials.
	keywordCases := []struct {
		name string
		want bool
	}{
		{"0h22jsrtbpem31p3ht7a7_source_3840x2160_ahq-12.mp4", false},
		{"0hg3k0d30fernzdzuquiq_source.mp4", false},
		{"1.mp4", false},
		{"044.mp4", false},
		{"P2.mkv", false},
		{"VID_20250311_153022_1.mp4", false},
		{"mmexport1712345678901.mp4", false},
		{"raw_video.mp4", false},
		{"main.mp4", false},
		{"1080p_4K_HEVC_60fps.mp4", false},
		{"JJ-1.mp4", false},
		{"1被吃 绑架强制.mp4", true},
		{"2.8私信 萝卜插入双洞（AI增强4K）.mp4", true},
		{"Shower POV Play 4K.mp4", true},
		{"花絮.mkv", true},
		{"日落.mp4", true},
	}
	for _, tc := range keywordCases {
		if got := HasMeaningfulKeyword(tc.name, words, true); got != tc.want {
			t.Errorf("HasMeaningfulKeyword(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}

	// 2. ExtractSeriesPrefix groups same-prefix multi-part series cleanly.
	prefixCases := []struct {
		name    string
		wantPfx string
		wantOK  bool
	}{
		{"JJ-1.mp4", "jj", true},
		{"JJ-10.mp4", "jj", true},
		{"JJ-上.mp4", "jj", true},
		{"JJ-下.mp4", "jj", true},
		{"主播_01.mp4", "主播", true},
		{"主播(2).mp4", "主播", true},
		{"清冷御姐 第1集.mp4", "清冷御姐", true},
		{"1被吃 绑架强制.mp4", "", false},
		{"2.8私信 萝卜插入双洞（AI增强4K）.mp4", "", false},
	}
	for _, tc := range prefixCases {
		pfx, ok := ExtractSeriesPrefix(tc.name, words, true)
		if ok != tc.wantOK || pfx != tc.wantPfx {
			t.Errorf("ExtractSeriesPrefix(%q) = (%q, %v), want (%q, %v)", tc.name, pfx, ok, tc.wantPfx, tc.wantOK)
		}
	}

	// 3. CleanVideoNameWithOptions strips ad/domain noise AND technical tags (AI增强4K, 4K, 1080p, 60fps, HEVC, etc.)
	// to retain only pure subject keywords.
	videoNameCases := []struct {
		raw  string
		want string
	}{
		{
			raw:  "2.8私信 萝卜插入双洞（AI增强4K）.mp4",
			want: "2.8私信 萝卜插入双洞",
		},
		{
			raw:  "1被吃 绑架强制.mp4",
			want: "1被吃 绑架强制",
		},
		{
			raw:  "www.98T.la@小美 温泉旅行 (4K修复版 60fps HEVC).mp4",
			want: "小美 温泉旅行",
		},
		{
			raw:  "【98堂最新地址 sehuatang.org】重磅新作 玩偶姐姐 森林第一集 [AI修复4K高码率].mkv",
			want: "玩偶姐姐 森林第一集",
		},
		{
			raw:  "hhd800.com@2024.05.01【最新首发】糖心Vlog-小猫咪的日常(1080P高清60帧无水印版).mp4",
			want: "糖心Vlog-小猫咪的日常",
		},
		{
			raw:  "[91porn.com] 单集测试片 1080p.mp4",
			want: "单集测试片",
		},
	}
	for _, tc := range videoNameCases {
		got := CleanVideoNameWithOptions(tc.raw, 60, words, CleanOptions{NormalizeSimplified: true})
		if got != tc.want {
			t.Errorf("CleanVideoNameWithOptions(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestCleanPureKeywords_RealUserSamples(t *testing.T) {
	words := config.DefaultWords()
	opts := CleanOptions{NormalizeSimplified: true}

	forbiddenNoise := []string{
		"www.", "98t", ".la", "@", "＠", "onlyfans", "2024-", "2023-", "20240311",
		"3840x2160", "4k", "60帧", "ai增强", "ghq", "ahq", "chf", "iris3",
		"?", "~", "- -", "[]", "()", "【】", "（）",
	}

	samples := []struct {
		name          string
		raw           string
		wantVideoName string
		wantTitle     string
		mustContain   []string
	}{
		{
			name:          "sample 01 - 98T.la@ + nana_taipei + date + Onlyfans + trailing (1)",
			raw:           "www.98T.la@nana_taipei娜娜2024-02-19Onlyfans正片SM调教系列我的主人是舅妈(1).mp4",
			wantVideoName: "nana taipei娜娜 正片SM调教系列我的主人是舅妈",
			wantTitle:     "nana taipei娜娜 正片SM调教系列我的主人是舅妈",
			mustContain:   []string{"nana taipei", "娜娜", "我的主人是舅妈"},
		},
		{
			name:          "sample 02 - 98T.la@ + tilde separators + _iris3",
			raw:           "www.98T.la@nana_taipei娜娜~榨精女王~富婆攻略手册第二部~女S调教公狗~一小时超长篇_iris3.mp4",
			wantVideoName: "nana taipei娜娜 榨精女王 富婆攻略手册第二部 女S调教公狗 一小时超长篇",
			wantTitle:     "nana taipei娜娜 榨精女王 富婆攻略手册第二部 女S调教公狗 一小时超长篇",
			mustContain:   []string{"榨精女王", "富婆攻略手册第二部", "一小时超长篇"},
		},
		{
			name:          "sample 03 - 98T.la@ + glued Onlyfansnana_taipei + date",
			raw:           "www.98T.la@Onlyfansnana_taipei娜娜2024-03-31精液搜查官第一部职责所在.mp4",
			wantVideoName: "nana taipei娜娜 精液搜查官第一部职责所在",
			wantTitle:     "nana taipei娜娜 精液搜查官第一部职责所在",
			mustContain:   []string{"nana taipei", "精液搜查官第一部职责所在"},
		},
		{
			name:          "sample 04 - 98T.la@ + Onlyfans + date + (4K60帧)",
			raw:           "www.98T.la@Onlyfans极品白虎网红小姐姐NANA2024-01-16富婆攻略(4K60帧).mp4",
			wantVideoName: "极品白虎网红小姐姐NANA 富婆攻略",
			wantTitle:     "极品白虎网红小姐姐NANA 富婆攻略",
			mustContain:   []string{"极品白虎网红小姐姐NANA", "富婆攻略"},
		},
		{
			name:          "sample 05 - Onlyfans + date + 完整版(4K60帧)",
			raw:           "Onlyfans极品白虎网红小姐姐NANA2023-12-28傲娇麋鹿奉命榨精完整版(4K60帧).mp4",
			wantVideoName: "极品白虎网红小姐姐NANA 傲娇麋鹿奉命榨精",
			wantTitle:     "极品白虎网红小姐姐NANA 傲娇麋鹿奉命榨精",
			mustContain:   []string{"极品白虎网红小姐姐NANA", "傲娇麋鹿奉命榨精"},
		},
		{
			name:          "sample 06 - 98T.la@ + nana-YYYYMMDD-[bracketed title]",
			raw:           "www.98T.la@nana-20240311-[日理万机女房东].mp4",
			wantVideoName: "nana 日理万机女房东",
			wantTitle:     "nana 日理万机女房东",
			mustContain:   []string{"nana", "日理万机女房东"},
		},
		{
			name:          "sample 07 - question marks + 3840x2160 + ahq-12",
			raw:           "buling?buling?的鞋_3840x2160_ahq-12.mp4",
			wantVideoName: "buling buling 的鞋",
			wantTitle:     "buling buling 的鞋",
			mustContain:   []string{"buling", "的鞋"},
		},
		{
			name:          "sample 08 - single CJK char + 3840x2160 + ghq-5",
			raw:           "足_3840x2160_ghq-5.mp4",
			wantVideoName: "足",
			wantTitle:     "足",
			mustContain:   []string{"足"},
		},
		{
			name:          "sample 09 - inline hyphen 修女-续 + 3840x2160 + ghq-5",
			raw:           "修女-续_3840x2160_ghq-5.mp4",
			wantVideoName: "修女-续",
			wantTitle:     "修女 续",
			mustContain:   []string{"修女", "续"},
		},
		{
			name:          "sample 10 - CJK + _3840x2160_ghq-5",
			raw:           "御姐女上司肉欲勾引男下属_3840x2160_ghq-5.mp4",
			wantVideoName: "御姐女上司肉欲勾引男下属",
			wantTitle:     "御姐女上司肉欲勾引男下属",
			mustContain:   []string{"御姐女上司肉欲勾引男下属"},
		},
		{
			name:          "sample 11 - space-separated 3840x2160 ghq-5",
			raw:           "心理医生的催眠治疗 3840x2160 ghq-5.mp4",
			wantVideoName: "心理医生的催眠治疗",
			wantTitle:     "心理医生的催眠治疗",
			mustContain:   []string{"心理医生的催眠治疗"},
		},
		{
			name:          "sample 12 - CJK + _3840x2160_chf-12",
			raw:           "我想你啦_3840x2160_chf-12.mp4",
			wantVideoName: "我想你啦",
			wantTitle:     "我想你啦",
			mustContain:   []string{"我想你啦"},
		},
		{
			name:          "sample 13 - decimal 2.8私信 + (AI增强4K)",
			raw:           "2.8私信 萝卜插入双洞 (AI增强4K).mp4",
			wantVideoName: "2.8私信 萝卜插入双洞",
			wantTitle:     "2.8私信 萝卜插入双洞",
			mustContain:   []string{"2.8私信", "萝卜插入双洞"},
		},
		{
			name:          "sample 14 - 98T.la@ + long CJK sentence",
			raw:           "www.98T.la@这是妈妈特地为你准备的，要全部喝下去喔。还要把妈妈脚上的也舔干净才行.mp4",
			wantVideoName: "这是妈妈特地为你准备的 要全部喝下去喔。还要把妈妈脚上的也舔干净才行",
			wantTitle:     "这是妈妈特地为你准备的 要全部喝下去喔。还要把妈妈脚上的也舔干净才行",
			mustContain:   []string{"这是妈妈特地为你准备的", "还要把妈妈脚上的也舔干净才行"},
		},
	}

	for _, tc := range samples {
		t.Run(tc.name, func(t *testing.T) {
			gotVideo := CleanVideoNameWithOptions(tc.raw, 60, words, opts)
			if gotVideo != tc.wantVideoName {
				t.Errorf("CleanVideoNameWithOptions(%q) = %q, want %q", tc.raw, gotVideo, tc.wantVideoName)
			}
			gotTitle := CleanTitleWithOptions(tc.raw, 60, words, opts)
			if gotTitle != tc.wantTitle {
				t.Errorf("CleanTitleWithOptions(%q) = %q, want %q", tc.raw, gotTitle, tc.wantTitle)
			}

			for label, got := range map[string]string{"video": gotVideo, "title": gotTitle} {
				lower := strings.ToLower(got)
				for _, bad := range forbiddenNoise {
					if strings.Contains(lower, bad) {
						t.Errorf("%s result %q still contains forbidden noise %q", label, got, bad)
					}
				}
				for _, kw := range tc.mustContain {
					if !strings.Contains(got, kw) {
						t.Errorf("%s result %q missing expected keyword %q", label, got, kw)
					}
				}
			}
		})
	}
}

func TestCleanPureKeywords_DomainAndTechAndFalsePositiveGuards(t *testing.T) {
	words := config.DefaultWords()
	opts := CleanOptions{NormalizeSimplified: true}

	cases := []struct {
		name          string
		raw           string
		wantVideoName string
		wantTitle     string
	}{
		// Enhanced domain & URL edge cases
		{
			name:          "CJK glued domain@",
			raw:           "国产98t.la@极品学妹.mp4",
			wantVideoName: "国产 极品学妹",
			wantTitle:     "国产 极品学妹",
		},
		{
			name:          "bare domain glued to CJK",
			raw:           "sis001.com精液搜查官.mp4",
			wantVideoName: "精液搜查官",
			wantTitle:     "精液搜查官",
		},
		{
			name:          "fullwidth @ domain prefix",
			raw:           "www.98T.la＠温泉旅行.mp4",
			wantVideoName: "温泉旅行",
			wantTitle:     "温泉旅行",
		},
		{
			name:          "underscore wrapped www domain and extra TLDs",
			raw:           "小美_www.t66y.com_1024.cc_abc.buzz_def.cfd_ghi.click_温泉旅行.mp4",
			wantVideoName: "小美 温泉旅行",
			wantTitle:     "小美 温泉旅行",
		},
		{
			name:          "https URL with @ glued to CJK",
			raw:           "https://www.sehuatang.org@玩偶姐姐.mp4",
			wantVideoName: "玩偶姐姐",
			wantTitle:     "玩偶姐姐",
		},
		{
			name:          "hyphen before www domain@ preserves prefix",
			raw:           "nana-www.98T.la@温泉旅行.mp4",
			wantVideoName: "nana 温泉旅行",
			wantTitle:     "nana 温泉旅行",
		},
		// Topaz & technical model variants
		{
			name:          "Topaz model variants stripped",
			raw:           "温泉旅行_iris-2_prob-4_amq-13_alq-13_gcg-5_nyx-3_rhea-1_apollo-8_chronos-2_proteus-4_gaia-5_artemis-13_theia-2_dionysus-1.mp4",
			wantVideoName: "温泉旅行",
			wantTitle:     "温泉旅行",
		},
		{
			name:          "AI tech and resolution specs stripped",
			raw:           "温泉旅行 2560x1440 1920x1080 1280x720 8K 2K 4K60fps UHD FHD HDR10 10bit HEVC x265 H265 x264 H264 AV1 AAC REMUX WEB-DL WEBRip BluRay BDRip Topaz AI超分 AI画质增强 AI高清 4K超清 高清修复 (2).mp4",
			wantVideoName: "温泉旅行",
			wantTitle:     "温泉旅行",
		},
		{
			name:          "1990s embedded date stripped",
			raw:           "经典合集1999-12-31跨年特辑.mp4",
			wantVideoName: "经典合集 跨年特辑",
			wantTitle:     "经典合集 跨年特辑",
		},
		{
			name:          "trailing copy index before tech tag",
			raw:           "我的主人是舅妈（2）(4K60帧).mp4",
			wantVideoName: "我的主人是舅妈",
			wantTitle:     "我的主人是舅妈",
		},
		// False-positive protection guards
		{
			name:          "standalone OnlyFans directory name not wiped",
			raw:           "OnlyFans",
			wantVideoName: "OnlyFans",
			wantTitle:     "OnlyFans",
		},
		{
			name:          "OnlyFans with domain and 4K only keeps OnlyFans",
			raw:           "www.98T.la@OnlyFans (4K60帧).mp4",
			wantVideoName: "OnlyFans",
			wantTitle:     "OnlyFans",
		},
		{
			name:          "decimal 2.8私信 preserved",
			raw:           "2.8私信.mp4",
			wantVideoName: "2.8私信",
			wantTitle:     "2.8私信",
		},
		{
			name:          "version v2.1 preserved",
			raw:           "演示视频 v2.1.mp4",
			wantVideoName: "演示视频 v2.1",
			wantTitle:     "演示视频 v2.1",
		},
		{
			name:          "JAV code SSIS-001 preserved",
			raw:           "SSIS-001 温泉旅行.mp4",
			wantVideoName: "SSIS-001 温泉旅行",
			wantTitle:     "SSIS-001 温泉旅行",
		},
		{
			name:          "Nana_taipei preserved as Nana taipei",
			raw:           "Nana_taipei",
			wantVideoName: "Nana taipei",
			wantTitle:     "Nana taipei",
		},
		{
			name:          "inline hyphen 修女-续 preserved in video name",
			raw:           "修女-续.mp4",
			wantVideoName: "修女-续",
			wantTitle:     "修女 续",
		},
		{
			name:          "normal English words Iris and Apollo not stripped without model digits",
			raw:           "Iris Apollo Dancing.mp4",
			wantVideoName: "Iris Apollo Dancing",
			wantTitle:     "Iris Apollo Dancing",
		},
		{
			name:          "middle parenthesized episode number not stripped",
			raw:           "第(1)集 温泉旅行.mp4",
			wantVideoName: "第 1 集 温泉旅行",
			wantTitle:     "第 1 集 温泉旅行",
		},
		{
			name:          "bare (1) filename not wiped empty",
			raw:           "(1).mp4",
			wantVideoName: "1",
			wantTitle:     "1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CleanVideoNameWithOptions(tc.raw, 60, words, opts); got != tc.wantVideoName {
				t.Errorf("CleanVideoNameWithOptions(%q) = %q, want %q", tc.raw, got, tc.wantVideoName)
			}
			if got := CleanTitleWithOptions(tc.raw, 60, words, opts); got != tc.wantTitle {
				t.Errorf("CleanTitleWithOptions(%q) = %q, want %q", tc.raw, got, tc.wantTitle)
			}
		})
	}
}

func TestExtractGroupKeyword(t *testing.T) {
	words := config.DefaultWords()
	opts := CleanOptions{NormalizeSimplified: true}

	cases := []struct {
		name      string
		wantKey   string
		wantTitle string
		wantTrail bool
	}{
		{"温泉旅行_0h22jsrtbpem31p3ht7a7_source.mp4", "温泉旅行", "温泉旅行", true},
		{"温泉旅行_9k3a1p8z (AI增强4K).mp4", "温泉旅行", "温泉旅行", true},
		{"温泉旅行_a1b2c3.mp4", "温泉旅行", "温泉旅行", true},
		{"温泉旅行_d4e5f6.mp4", "温泉旅行", "温泉旅行", true},
		{"JJ-1.mp4", "jj", "JJ", true},
		{"JJ-2.mp4", "jj", "JJ", true},
		{"JJ-上.mp4", "jj", "JJ", true},
		{"主播小美_01.mp4", "主播小美", "主播小美", true},
		{"主播小美_02 (AI增强4K).mp4", "主播小美", "主播小美", true},
		{"2.8私信 萝卜插入双洞（AI增强4K）.mp4", "28私信萝卜插入双洞", "2.8私信 萝卜插入双洞", false},
		{"已批准影片.mp4", "已批准影片", "已批准影片", false},
		{"已批准影片.mkv", "已批准影片", "已批准影片", false},
		{"独特主题001剧情实录.mp4", "独特主题001剧情实录", "独特主题001剧情实录", false},
		{"独特主题002剧情实录.mp4", "独特主题002剧情实录", "独特主题002剧情实录", false},
		{"0h22jsrtbpem31p3ht7a7_source_3840x2160_ahq-12.mp4", "", "", false},
		{"0hg3k0d30fernzdzuquiq_source.mp4", "", "", false},
		{"1.mp4", "", "", false},
		{"044.mp4", "", "", false},
		{"raw_video.mp4", "", "", false},
		{"main.mp4", "", "", false},
	}

	for _, tc := range cases {
		gotKey, gotTitle, gotTrail := ExtractGroupKeyword(tc.name, words, opts)
		if gotKey != tc.wantKey || gotTitle != tc.wantTitle || gotTrail != tc.wantTrail {
			t.Errorf("ExtractGroupKeyword(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.name, gotKey, gotTitle, gotTrail, tc.wantKey, tc.wantTitle, tc.wantTrail)
		}
	}
}

func TestStripPackCountTags(t *testing.T) {
	words := config.DefaultWords()
	opts := CleanOptions{NormalizeSimplified: true}

	cases := []struct {
		name      string
		raw       string
		wantTitle string
		wantVideo string
	}{
		{
			name:      "real user sample trailing 12V stripped",
			raw:       "0016 最新 原版 推特顶级巨乳女神 奶味91tims奶妹 新增作品1 一对车大灯乱颤 最完美性爱 12V",
			wantTitle: "0016 最新 原版 推特顶级巨乳女神 奶味91tims奶妹 新增作品1 一对车大灯乱颤 最完美性爱",
			wantVideo: "0016 最新 原版 推特顶级巨乳女神 奶味91tims奶妹 新增作品1 一对车大灯乱颤 最完美性爱",
		},
		{
			name:      "compound 12V+30P stripped",
			raw:       "某女神私拍合集 12V+30P.mp4",
			wantTitle: "某女神私拍合集",
			wantVideo: "某女神私拍合集",
		},
		{
			name:      "compound 12V30P stripped",
			raw:       "某女神私拍合集 12V30P.mp4",
			wantTitle: "某女神私拍合集",
			wantVideo: "某女神私拍合集",
		},
		{
			name:      "compound 30P+12V stripped",
			raw:       "某女神私拍合集 30P+12V.mp4",
			wantTitle: "某女神私拍合集",
			wantVideo: "某女神私拍合集",
		},
		{
			name:      "compound 12V 30P stripped",
			raw:       "某女神私拍合集 12V 30P.mp4",
			wantTitle: "某女神私拍合集",
			wantVideo: "某女神私拍合集",
		},
		{
			name:      "bracketed compound pack count stripped",
			raw:       "某女神私拍合集 [12V+30P].mp4",
			wantTitle: "某女神私拍合集",
			wantVideo: "某女神私拍合集",
		},
		{
			name:      "CJK glued trailing 12V stripped",
			raw:       "某女神私拍合集12V.mp4",
			wantTitle: "某女神私拍合集",
			wantVideo: "某女神私拍合集",
		},
		{
			name:      "plot keyword 3P preserved",
			raw:       "某主播 3P 实录.mp4",
			wantTitle: "某主播 3P 实录",
			wantVideo: "某主播 3P 实录",
		},
		{
			name:      "plot keyword 4P and 5P preserved",
			raw:       "某主播 4P 5P 实录.mp4",
			wantTitle: "某主播 4P 5P 实录",
			wantVideo: "某主播 4P 5P 实录",
		},
		{
			name:      "plot keyword 3P preserved while trailing 12V stripped",
			raw:       "某主播 3P 12V.mp4",
			wantTitle: "某主播 3P",
			wantVideo: "某主播 3P",
		},
		{
			name:      "pure 12V filename not wiped empty",
			raw:       "12V.mp4",
			wantTitle: "12V",
			wantVideo: "12V",
		},
		{
			name:      "domain + pure 12V filename keeps 12V",
			raw:       "www.98T.la@12V.mp4",
			wantTitle: "12V",
			wantVideo: "12V",
		},
		{
			name:      "series V86 not misidentified as pack count",
			raw:       "www.98T.la@丝足玩家V86.mp4",
			wantTitle: "丝足玩家V86",
			wantVideo: "丝足玩家V86",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CleanTitle(tc.raw, 60, words); got != tc.wantTitle {
				t.Errorf("CleanTitle(%q) = %q, want %q", tc.raw, got, tc.wantTitle)
			}
			if got := CleanVideoNameWithOptions(tc.raw, 60, words, opts); got != tc.wantVideo {
				t.Errorf("CleanVideoNameWithOptions(%q) = %q, want %q", tc.raw, got, tc.wantVideo)
			}
		})
	}

	// Verify ExtractGroupKeyword also strips trailing pack count tags without flagging a series suffix.
	key, title, hadTrail := ExtractGroupKeyword(
		"0016 最新 原版 推特顶级巨乳女神 奶味91tims奶妹 新增作品1 一对车大灯乱颤 最完美性爱 12V",
		words, opts,
	)
	if hadTrail || strings.Contains(strings.ToLower(title), "12v") || strings.Contains(key, "12v") {
		t.Errorf("ExtractGroupKeyword on pack-count sample = (%q, %q, %v), want 12V stripped and hadTrail=false", key, title, hadTrail)
	}
}

func TestCJKAttachedSeriesPrefixAndGroupKeyword(t *testing.T) {
	words := config.DefaultWords()
	opts := CleanOptions{NormalizeSimplified: true}

	positive := []struct {
		raw       string
		wantPfx   string
		wantKey   string
		wantTitle string
	}{
		{"www.98T.la@丝足玩家V86.mp4", "丝足玩家", "丝足玩家", "丝足玩家"},
		{"www.98T.la@丝足玩家V85.mp4", "丝足玩家", "丝足玩家", "丝足玩家"},
		{"www.98T.la@丝足玩家V60.mp4", "丝足玩家", "丝足玩家", "丝足玩家"},
		{"www.98T.la@丝足玩家V9.MP4", "丝足玩家", "丝足玩家", "丝足玩家"},
		{"www.98T.la@丝足玩家V6.MP4", "丝足玩家", "丝足玩家", "丝足玩家"},
		{"主播小美P02.mp4", "主播小美", "主播小美", "主播小美"},
		{"某系列EP12.mp4", "某系列", "某系列", "某系列"},
		{"清冷御姐Vol05.mkv", "清冷御姐", "清冷御姐", "清冷御姐"},
		{"温泉日记Part3.mp4", "温泉日记", "温泉日记", "温泉日记"},
	}

	for _, tc := range positive {
		pfx, ok := ExtractSeriesPrefix(tc.raw, words, true)
		if !ok || pfx != tc.wantPfx {
			t.Errorf("ExtractSeriesPrefix(%q) = (%q, %v), want (%q, true)", tc.raw, pfx, ok, tc.wantPfx)
		}
		key, title, hadTrail := ExtractGroupKeyword(tc.raw, words, opts)
		if key != tc.wantKey || title != tc.wantTitle || !hadTrail {
			t.Errorf("ExtractGroupKeyword(%q) = (%q, %q, %v), want (%q, %q, true)",
				tc.raw, key, title, hadTrail, tc.wantKey, tc.wantTitle)
		}
	}

	negativePrefix := []string{
		"国产AV1部.mp4",
		"国产AV1.mp4",
		"合集V12.mp4",
		"视频P02.mp4",
		"最新V5.mp4",
		"原版V2.mp4",
		"新增作品V1.mp4",
		"第V1.mp4",
		"我V1.mp4",
		"某主播 3P 实录.mp4",
		"2024-01.mp4",
	}
	for _, raw := range negativePrefix {
		if pfx, ok := ExtractSeriesPrefix(raw, words, true); ok {
			t.Errorf("ExtractSeriesPrefix(%q) = (%q, true), want false", raw, pfx)
		}
	}
}

func TestExtractSeriesEpisode(t *testing.T) {
	words := config.DefaultWords()
	opts := CleanOptions{NormalizeSimplified: true}

	cases := []struct {
		name string
		raw  string
		opts CleanOptions
		want SeriesEpisodeInfo
	}{
		// Real user pure-episode samples (Case A - CJK attached)
		{
			name: "丝足玩家V86",
			raw:  "www.98T.la@丝足玩家V86.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{IsSeries: true, SeriesKey: "丝足玩家", SeriesTitle: "丝足玩家", EpisodeOrder: 86},
		},
		{
			name: "丝足玩家V85",
			raw:  "www.98T.la@丝足玩家V85.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{IsSeries: true, SeriesKey: "丝足玩家", SeriesTitle: "丝足玩家", EpisodeOrder: 85},
		},
		{
			name: "丝足玩家V60",
			raw:  "www.98T.la@丝足玩家V60.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{IsSeries: true, SeriesKey: "丝足玩家", SeriesTitle: "丝足玩家", EpisodeOrder: 60},
		},
		{
			name: "丝足玩家V9 uppercase ext",
			raw:  "www.98T.la@丝足玩家V9.MP4",
			opts: opts,
			want: SeriesEpisodeInfo{IsSeries: true, SeriesKey: "丝足玩家", SeriesTitle: "丝足玩家", EpisodeOrder: 9},
		},
		{
			name: "丝足玩家V6 uppercase ext",
			raw:  "www.98T.la@丝足玩家V6.MP4",
			opts: opts,
			want: SeriesEpisodeInfo{IsSeries: true, SeriesKey: "丝足玩家", SeriesTitle: "丝足玩家", EpisodeOrder: 6},
		},
		{
			name: "主播小美P02",
			raw:  "主播小美P02.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{IsSeries: true, SeriesKey: "主播小美", SeriesTitle: "主播小美", EpisodeOrder: 2},
		},
		{
			name: "某系列EP12",
			raw:  "某系列EP12.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{IsSeries: true, SeriesKey: "某系列", SeriesTitle: "某系列", EpisodeOrder: 12},
		},
		// Other Case A explicit trailing patterns
		{
			name: "space separated V86",
			raw:  "丝足玩家 V86.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{IsSeries: true, SeriesKey: "丝足玩家", SeriesTitle: "丝足玩家", EpisodeOrder: 86},
		},
		{
			name: "parenthesized index",
			raw:  "某系列(3).mp4",
			opts: opts,
			want: SeriesEpisodeInfo{IsSeries: true, SeriesKey: "某系列", SeriesTitle: "某系列", EpisodeOrder: 3},
		},
		{
			name: "parenthesized CJK part",
			raw:  "某系列(上).mp4",
			opts: opts,
			want: SeriesEpisodeInfo{IsSeries: true, SeriesKey: "某系列", SeriesTitle: "某系列", EpisodeOrder: 1, EpisodeLabel: "上"},
		},
		{
			name: "CJK set 第3集",
			raw:  "某系列 第3集.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{IsSeries: true, SeriesKey: "某系列", SeriesTitle: "某系列", EpisodeOrder: 3},
		},
		{
			name: "hyphen CJK part 上",
			raw:  "某系列-上.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{IsSeries: true, SeriesKey: "某系列", SeriesTitle: "某系列", EpisodeOrder: 1, EpisodeLabel: "上"},
		},
		{
			name: "space CJK part 上集",
			raw:  "某系列 上集.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{IsSeries: true, SeriesKey: "某系列", SeriesTitle: "某系列", EpisodeOrder: 1, EpisodeLabel: "上"},
		},
		{
			name: "short ASCII series JJ-1",
			raw:  "JJ-1.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{IsSeries: true, SeriesKey: "jj", SeriesTitle: "JJ", EpisodeOrder: 1},
		},
		{
			name: "short ASCII letter suffix JJ-A",
			raw:  "JJ-A.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{IsSeries: true, SeriesKey: "jj", SeriesTitle: "JJ", EpisodeOrder: 1, EpisodeLabel: "A"},
		},
		{
			name: "underscore numeric suffix with tech bracket",
			raw:  "主播小美_02 (AI增强4K).mp4",
			opts: opts,
			want: SeriesEpisodeInfo{IsSeries: true, SeriesKey: "主播小美", SeriesTitle: "主播小美", EpisodeOrder: 2},
		},
		// Case B: CJK series + V/EP/Part/Vol + episode number + independent plot subtitle
		{
			name: "real user sample 丝足玩家V77 with subtitle",
			raw:  "www.98T.la@丝足玩家V77瑜伽人妻日常，锻炼后换上丝袜让主人玩弄.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{
				IsSeries:      true,
				SeriesKey:     "丝足玩家",
				SeriesTitle:   "丝足玩家",
				EpisodeOrder:  77,
				SubtitleTitle: "瑜伽人妻日常 锻炼后换上丝袜让主人玩弄",
			},
		},
		{
			name: "real user sample 丝足玩家V5 with subtitle",
			raw:  "www.98T.la@丝足玩家V5这算不算顶级蜜大腿，你们喜欢嘛.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{
				IsSeries:      true,
				SeriesKey:     "丝足玩家",
				SeriesTitle:   "丝足玩家",
				EpisodeOrder:  5,
				SubtitleTitle: "这算不算顶级蜜大腿 你们喜欢嘛",
			},
		},
		{
			name: "space separated series + V77 + subtitle",
			raw:  "丝足玩家 V77 瑜伽人妻日常.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{
				IsSeries:      true,
				SeriesKey:     "丝足玩家",
				SeriesTitle:   "丝足玩家",
				EpisodeOrder:  77,
				SubtitleTitle: "瑜伽人妻日常",
			},
		},
		{
			name: "EP marker with tech tag in subtitle",
			raw:  "www.98T.la@丝足玩家EP12温泉旅行实录（AI增强4K）.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{
				IsSeries:      true,
				SeriesKey:     "丝足玩家",
				SeriesTitle:   "丝足玩家",
				EpisodeOrder:  12,
				SubtitleTitle: "温泉旅行实录",
			},
		},
		{
			name: "alias applied to series title in Case B",
			raw:  "www.98T.la@丝足玩家V77瑜伽人妻日常.mp4",
			opts: CleanOptions{
				NormalizeSimplified: true,
				Aliases:             []TitleAlias{{Pattern: "丝足玩家", Canonical: "丝足大玩家"}},
			},
			want: SeriesEpisodeInfo{
				IsSeries:      true,
				SeriesKey:     "丝足大玩家",
				SeriesTitle:   "丝足大玩家",
				EpisodeOrder:  77,
				SubtitleTitle: "瑜伽人妻日常",
			},
		},
		// Negative cases (must all return IsSeries: false)
		{
			name: "negative - pack count 12V sample",
			raw:  "0016 最新 原版 推特顶级巨乳女神 奶味91tims奶妹 新增作品1 一对车大灯乱颤 最完美性爱 12V",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - 糖心Vlog christmas special",
			raw:  "www.98T.la@糖心Vlog【萌宅卡】12.24新作【圣诞特辑】专属圣诞宠物兼职被炮机捆绑SM调教萌狗狗中出.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - 独特主题001剧情实录",
			raw:  "独特主题001剧情实录.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - 2.8私信 decimal title",
			raw:  "2.8私信 萝卜插入双洞（AI增强4K）.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - random hash _source",
			raw:  "温泉旅行_0h22jsrtbpem31p3ht7a7_source.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - short random hash _a1b2c3",
			raw:  "温泉旅行_a1b2c3.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - 国产AV1部",
			raw:  "国产AV1部.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - 某主播 3P 实录",
			raw:  "某主播 3P 实录.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - pure digit prefix 2024-01",
			raw:  "2024-01.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - bare serial 1.mp4",
			raw:  "1.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - bare serial 044.mp4",
			raw:  "044.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - single quantifier remainder 版",
			raw:  "丝足玩家V1版.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - single quantifier remainder 部",
			raw:  "丝足玩家V2部.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - version number v2.1",
			raw:  "演示视频 v2.1 完整教程.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - 4-digit number V2024",
			raw:  "某系列V2024新年特辑.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - generic stopword prefix 合集-1",
			raw:  "合集-1.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - generic stopword prefix 最新V5",
			raw:  "最新V5.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - generic stopword prefix 新增作品V1",
			raw:  "新增作品V1.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
		{
			name: "negative - generic stopword prefix 未命名-2",
			raw:  "未命名-2.mp4",
			opts: opts,
			want: SeriesEpisodeInfo{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractSeriesEpisode(tc.raw, words, tc.opts)
			if got != tc.want {
				t.Errorf("ExtractSeriesEpisode(%q) = %+v, want %+v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestStripMediaMetaTags(t *testing.T) {
	words := config.DefaultWords()
	opts := CleanOptions{NormalizeSimplified: true}

	directCases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "duration mm分ss秒 and MB size",
			in:   "91Tims 16 04分59秒 109.12MB",
			want: "91Tims 16",
		},
		{
			name: "duration hh小时mm分ss秒 and GB size",
			in:   "91Tims 90 2小时58分03秒 1.41GB",
			want: "91Tims 90",
		},
		{
			name: "duration 1时mm分ss秒 and 1小时mm分",
			in:   "合集 1时04分27秒 1小时10分 22分08秒 58分02秒",
			want: "合集",
		},
		{
			name: "traditional duration 1小時04分27秒",
			in:   "合集 1小時04分27秒",
			want: "合集",
		},
		{
			name: "file size variants case and spaces",
			in:   "视频 816.94MB 512KB 2.5TB 1.4 GB 109.12M 1.41G 512kb 1.5GiB 256MiB 64KiB 1TiB",
			want: "视频",
		},
		{
			name: "false positive protection - Chinese plot words and specs",
			in:   "娜娜 一小时超长篇 18岁 3分钟 10秒内 5G 3G G杯 3M 170cm 5000元",
			want: "娜娜 一小时超长篇 18岁 3分钟 10秒内 5G 3G G杯 3M 170cm 5000元",
		},
		{
			name: "fallback keeps pure size unchanged",
			in:   "109.12MB",
			want: "109.12MB",
		},
		{
			name: "fallback keeps pure duration unchanged",
			in:   "04分59秒",
			want: "04分59秒",
		},
		{
			name: "fallback keeps pure duration plus size unchanged",
			in:   "04分59秒 109.12MB",
			want: "04分59秒 109.12MB",
		},
	}

	for _, tc := range directCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := StripMediaMetaTags(tc.in); got != tc.want {
				t.Errorf("StripMediaMetaTags(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	// Integration checks across CleanVideoNameWithOptions, CleanTitle, ExtractGroupKeyword, ExtractSeriesPrefix.
	if got := CleanVideoNameWithOptions("91Tims 16 04分59秒 109.12MB.mov", 60, words, opts); got != "91Tims 16" {
		t.Errorf("CleanVideoNameWithOptions(91Tims 16) = %q, want %q", got, "91Tims 16")
	}
	if got := CleanTitle("91Tims 90 2小时58分03秒 1.41GB.mp4", 60, words); got != "91Tims 90" {
		t.Errorf("CleanTitle(91Tims 90) = %q, want %q", got, "91Tims 90")
	}
	if got := CleanVideoNameWithOptions("极品G杯学妹 5G直播 3分钟预告 10秒内高潮 3M胶带 一小时超长篇.mp4", 60, words, opts); got != "极品G杯学妹 5G直播 3分钟预告 10秒内高潮 3M胶带 一小时超长篇" {
		t.Errorf("CleanVideoNameWithOptions(false-positive guard) = %q", got)
	}

	for _, raw := range []string{
		"91Tims 16 04分59秒 109.12MB.mov",
		"91Tims 90 2小时58分03秒 1.41GB.mp4",
		"91Tims 109 1小时10分02秒 898.92MB.mp4",
	} {
		gKey, gTitle, hadTrail := ExtractGroupKeyword(raw, words, opts)
		if gKey != "91tims" || gTitle != "91Tims" || !hadTrail {
			t.Errorf("ExtractGroupKeyword(%q) = (%q, %q, %v), want (91tims, 91Tims, true)", raw, gKey, gTitle, hadTrail)
		}
	}

	if pfx, ok := ExtractSeriesPrefix("91Tims 146 58分02秒 466.65MB.mp4", words, true); !ok || pfx != "91tims" {
		t.Errorf("ExtractSeriesPrefix(91Tims 146) = (%q, %v), want (91tims, true)", pfx, ok)
	}
}
