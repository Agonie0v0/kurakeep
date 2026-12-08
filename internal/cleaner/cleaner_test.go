package cleaner

import (
	"slices"
	"testing"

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
			want: "91大神 18岁00后学妹 170cm 5000元 糖心Vlog OnlyFans Nana99",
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
