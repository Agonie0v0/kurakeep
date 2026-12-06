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

	// Domain and forum bracket removed, date placed first
	got1 := CleanTitle("[某某论坛发布] 糖心Vlog 小猫咪的日常 2024.05.01 www.abc123.com.mp4", 60, words)
	if got1 != "2024-05-01 糖心Vlog 小猫咪的日常" {
		t.Errorf("got1 = %q, want %q", got1, "2024-05-01 糖心Vlog 小猫咪的日常")
	}

	// Date preserved at start
	got2 := CleanTitle("主播小美 2023-12-31 直播回放.mp4", 60, words)
	if got2 != "2023-12-31 主播小美 直播回放" {
		t.Errorf("got2 = %q, want %q", got2, "2023-12-31 主播小美 直播回放")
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

	// NFKC fullwidth, emoji, tech tokens, non-ad bracket content kept, folder domain stripped
	got3 := CleanTitle("【原创】ＡＶＧ　小猫咪🔥 1080P x265 完整版 2024.05.01 www.xx.com", 60, words)
	if got3 != "2024-05-01 原创 AVG 小猫咪" {
		t.Errorf("got3 = %q, want %q", got3, "2024-05-01 原创 AVG 小猫咪")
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
