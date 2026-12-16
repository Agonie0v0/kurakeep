package subtitle

import (
	"testing"
)

func TestNormalizeLang(t *testing.T) {
	cases := map[string]string{
		".zh-Hans": "zh-Hans", ".zh_cn": "zh-Hans", ".zh-cn": "zh-Hans", ".chs": "zh-Hans", ".sc": "zh-Hans", ".gb": "zh-Hans",
		".zh-Hant": "zh-Hant", ".zh-tw": "zh-Hant", ".zh-hk": "zh-Hant", ".cht": "zh-Hant", ".tc": "zh-Hant", ".big5": "zh-Hant",
		".zh": "zh", ".chi": "zh", ".zho": "zh", ".chinese": "zh", ".cn": "zh", ".中文": "zh",
		".jp": "ja", ".ja": "ja", ".jpn": "ja", ".japanese": "ja",
		".en": "en", ".eng": "en", ".english": "en", ".ko": "ko", ".kor": "ko",
		"chs&jp": "zh-Hans+ja", "zh-en": "zh+en", "chs_eng": "zh-Hans+en", "zh-Hans+ja": "zh-Hans+ja",
		"CHT-JPN": "zh-Hant+ja", "zh-hans-en": "zh-Hans+en",
		"": "", "xx": "", "forced": "", "chs&zzz": "",
	}
	for in, want := range cases {
		got, label := NormalizeLang(in)
		if got != want {
			t.Errorf("NormalizeLang(%q)=%q want %q", in, got, want)
		}
		if (got == "") != (label == "") {
			t.Errorf("NormalizeLang(%q) label=%q for code %q", in, label, got)
		}
	}
	if _, l := NormalizeLang("chs&jp"); l != "简体中文+日语" {
		t.Errorf("label=%q", l)
	}
	for code, want := range map[string]string{"zh-Hans": ".zh-Hans", "zh-Hant": ".zh-Hant", "zh": ".zh", "ja": ".ja", "en": ".en", "ko": ".ko", "chs": ".zh-Hans", "": "", "bogus": ""} {
		if got := LangSuffix(code); got != want {
			t.Errorf("LangSuffix(%q)=%q want %q", code, got, want)
		}
	}
}

func TestParseSubtitleFile(t *testing.T) {
	type want struct {
		sub                bool
		ext, lang, stem    string
		part               int
		forced, sdh, deflt bool
	}
	cases := map[string]want{
		"ABC-123.zh-Hans.srt":         {true, ".srt", "zh-Hans", "ABC-123", 0, false, false, false},
		"ABC-123-CD2.chs.ass":         {true, ".ass", "zh-Hans", "ABC-123-CD2", 2, false, false, false},
		"ABC-123_cht.srt":             {true, ".srt", "zh-Hant", "ABC-123", 0, false, false, false},
		"[SubGroup] ABC-123 中文字幕.ass": {true, ".ass", "zh", "[SubGroup] ABC-123", 0, false, false, false},
		"ABC-123.ja.forced.srt":       {true, ".srt", "ja", "ABC-123", 0, true, false, false},
		"ABC-123.zh.sdh.vtt":          {true, ".vtt", "zh", "ABC-123", 0, false, true, false},
		"ABC-123.en.default.SSA":      {true, ".ssa", "en", "ABC-123", 0, false, false, true},
		"D:\\x\\ABC-123.chs&jp.srt":   {true, ".srt", "zh-Hans+ja", "ABC-123", 0, false, false, false},
		"ABC-123.idx":                 {true, ".idx", "", "ABC-123", 0, false, false, false},
		"ABC-123.sup":                 {true, ".sup", "", "ABC-123", 0, false, false, false},
		"ABC-123-part2.sub":           {true, ".sub", "", "ABC-123-part2", 2, false, false, false},
		"ABC-123.mp4":                 {false, ".mp4", "", "", 0, false, false, false},
		"ABC-123.zh-Hans.forced.srt":  {true, ".srt", "zh-Hans", "ABC-123", 0, true, false, false},
	}
	for name, w := range cases {
		i := ParseSubtitleFile(name)
		if i.IsSubtitle != w.sub || i.Ext != w.ext || i.Lang != w.lang || i.Stem != w.stem || i.Part != w.part ||
			i.Forced != w.forced || i.SDH != w.sdh || i.Default != w.deflt {
			t.Errorf("%s: got %+v want %+v", name, i, w)
		}
		if i.IsSubtitle && i.LangSuffix != LangSuffix(i.Lang) {
			t.Errorf("%s: LangSuffix %q", name, i.LangSuffix)
		}
	}
}

func TestWorkKey(t *testing.T) {
	same := [][]string{
		{"ABC-123.mp4", "ABC123.mkv", "abc_123.srt", "[Grp] abc-123 1080p x265.mp4", "ABC-123-C.mp4", "ABC-123-UC.mp4", "ABC-123-CD1.mp4", "abc-123_part2.mp4", "ABC-123-A.mp4", "ABC-123-B.mp4", "hhd800.com@ABC-123.mp4", "ABC-123.zh-Hans.srt", "ABC-00123.mp4", "/a/b/ABC-123 中文字幕.ass"},
		{"200GANA-1234.mp4", "GANA-1234.srt", "gana1234.mkv"},
		{"FC2-PPV-1234567.mp4", "FC2PPV-1234567.srt", "fc2_ppv_1234567-cd2.mkv", "FC2-1234567.mp4"},
	}
	for _, g := range same {
		want := WorkKey(g[0])
		if want == "" {
			t.Fatalf("empty key for %s", g[0])
		}
		for _, n := range g[1:] {
			if got := WorkKey(n); got != want {
				t.Errorf("WorkKey(%q)=%q want %q", n, got, want)
			}
		}
	}
	for n, want := range map[string]string{
		"ABC-123.mp4": "ABC-123", "200GANA-1234.mp4": "GANA-1234", "FC2-PPV-1234567.mp4": "FC2-PPV-1234567",
		"010120-001.mp4": "010120-001", "ABC-1234.mp4": "ABC-1234",
	} {
		if got := WorkKey(n); got != want {
			t.Errorf("WorkKey(%q)=%q want %q", n, got, want)
		}
	}
	if WorkKey("ABC-123.mp4") == WorkKey("ABC-124.mp4") {
		t.Error("different works collide")
	}
	for n, want := range map[string]int{"ABC-123-CD2.mp4": 2, "ABC-123-A.mp4": 1, "ABC-123-B.mp4": 2, "abc123part3.mp4": 3, "ABC-123.mp4": 0, "ABC-123-C.mp4": 0, "ABC-123_2.mp4": 2} {
		if _, p, _, _ := analyzeFile(n); p != want {
			t.Errorf("part(%q)=%d want %d", n, p, want)
		}
	}
}

func TestMatch(t *testing.T) {
	videos := []string{
		"/m/ABC-123.mp4",
		"/m/DEF-456-CD1.mkv", "/m/DEF-456-CD2.mkv",
		"/m/200GANA-1234.mp4",
		"/m/FC2-PPV-1234567.mp4",
		"/m/NOSUB-001.mp4",
	}
	subs := []string{
		"/m/ABC-123.zh-Hans.srt",
		"/m/[Grp] ABC-123 中文字幕.ass",
		"/m/DEF-456.chs.srt",
		"/m/DEF-456-CD2.chs.ass",
		"/m/GANA1234.srt",
		"/m/fc2ppv-1234567.en.srt",
		"/m/ABC-124.srt",
		"/m/ZZZ-999.srt",
		"/m/readme.txt",
		"/m/ABC-123.zh-Hans.srt", // 重复
	}
	got := Match(videos, subs)
	type k struct{ v, s string }
	m := map[k]Pairing{}
	for _, p := range got {
		if _, dup := m[k{p.Video, p.Subtitle}]; dup {
			t.Errorf("duplicate pairing %+v", p)
		}
		m[k{p.Video, p.Subtitle}] = p
	}
	mustHave := func(v, s string, score int, lang string) {
		t.Helper()
		p, ok := m[k{v, s}]
		if !ok {
			t.Errorf("missing pairing %s <- %s", v, s)
			return
		}
		if p.Score != score || p.Lang != lang {
			t.Errorf("%s <- %s: score=%d lang=%q (want %d, %q) reason=%s", v, s, p.Score, p.Lang, score, lang, p.Reason)
		}
	}
	mustHave("/m/ABC-123.mp4", "/m/ABC-123.zh-Hans.srt", 105, "zh-Hans")
	mustHave("/m/ABC-123.mp4", "/m/[Grp] ABC-123 中文字幕.ass", 75, "zh")
	mustHave("/m/DEF-456-CD1.mkv", "/m/DEF-456.chs.srt", 55, "zh-Hans")
	mustHave("/m/DEF-456-CD2.mkv", "/m/DEF-456.chs.srt", 55, "zh-Hans")
	mustHave("/m/DEF-456-CD2.mkv", "/m/DEF-456-CD2.chs.ass", 105, "zh-Hans")
	mustHave("/m/200GANA-1234.mp4", "/m/GANA1234.srt", 75, "")
	mustHave("/m/FC2-PPV-1234567.mp4", "/m/fc2ppv-1234567.en.srt", 75, "en")
	if _, ok := m[k{"/m/DEF-456-CD1.mkv", "/m/DEF-456-CD2.chs.ass"}]; ok {
		t.Error("CD2 subtitle paired with CD1")
	}
	if len(got) != 7 {
		t.Errorf("want 7 pairings, got %d: %+v", len(got), got)
	}
	// 确定性
	again := Match(videos, subs)
	for i := range got {
		if got[i] != again[i] {
			t.Fatalf("non-deterministic order at %d", i)
		}
	}
	if len(Match(nil, subs)) != 0 || len(Match(videos, nil)) != 0 {
		t.Error("empty input should yield no pairings")
	}
}
