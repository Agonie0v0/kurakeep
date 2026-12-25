package jav

import (
	"slices"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

func TestParseNameCorpus(t *testing.T) {
	tests := []struct {
		name       string
		raw        string
		wantJAV    bool
		wantNumber string
		wantSub    bool
		wantUncen  bool
		wantSuffix string
		wantPart   int
		wantPartLb string
		wantConf   string
	}{
		// --- Standard censored JAV ---
		{
			name:       "standard with domain prefix and tech tokens",
			raw:        "[ThZu.Cc]hhd800.com@SSIS-001-C.1080p.x264.mp4",
			wantJAV:    true,
			wantNumber: "SSIS-001",
			wantSub:    true,
			wantSuffix: "-C",
			wantConf:   "high",
		},
		{
			name:       "standard with 98t.tv prefix and chinese uncensored leak",
			raw:        "98t.tv@ABP-123 中文无码破解.mkv",
			wantJAV:    true,
			wantNumber: "ABP-123",
			wantSub:    true,
			wantUncen:  true,
			wantSuffix: "-UC",
			wantConf:   "high",
		},
		{
			name:       "standard underscore and attached CH",
			raw:        "ipx_952CH.2160p.HEVC.AAC.mp4",
			wantJAV:    true,
			wantNumber: "IPX-952",
			wantSub:    true,
			wantSuffix: "-C",
			wantConf:   "high",
		},
		{
			name:       "standard no separator medium confidence",
			raw:        "ssis001.mp4",
			wantJAV:    true,
			wantNumber: "SSIS-001",
			wantConf:   "medium",
		},
		{
			name:       "standard 5-digit number with underscore C",
			raw:        "MIDV-00123_C.mp4",
			wantJAV:    true,
			wantNumber: "MIDV-00123",
			wantSub:    true,
			wantSuffix: "-C",
			wantConf:   "high",
		},
		{
			name:       "standard trailing edition letter",
			raw:        "SNIS-123R.avi",
			wantJAV:    true,
			wantNumber: "SNIS-123R",
			wantConf:   "high",
		},
		{
			name:       "standard with fullwidth characters",
			raw:        "ＳＴＡＲ－８８８ 中字.mp4",
			wantJAV:    true,
			wantNumber: "STAR-888",
			wantSub:    true,
			wantSuffix: "-C",
			wantConf:   "high",
		},
		{
			name:       "standard with UC suffix",
			raw:        "JUQ-500-UC.4K.mp4",
			wantJAV:    true,
			wantNumber: "JUQ-500",
			wantSub:    true,
			wantUncen:  true,
			wantSuffix: "-UC",
			wantConf:   "high",
		},
		{
			name:       "standard with -U and UNCENSORED LEAK (no chinese sub)",
			raw:        "SONE-100-U.UNCENSORED.LEAK.mp4",
			wantJAV:    true,
			wantNumber: "SONE-100",
			wantUncen:  true,
			wantSuffix: "-U",
			wantConf:   "high",
		},
		{
			name:       "real user screenshot IPZZ-938-U without chinese sub",
			raw:        "489155.com@IPZZ-938-U.mp4",
			wantJAV:    true,
			wantNumber: "IPZZ-938",
			wantSub:    false,
			wantUncen:  true,
			wantSuffix: "-U",
			wantConf:   "high",
		},
		{
			name:       "real user screenshot JUR-107_4K60FPS",
			raw:        "489155.com@JUR-107_4K60FPS.mp4",
			wantJAV:    true,
			wantNumber: "JUR-107",
			wantSub:    false,
			wantUncen:  false,
			wantSuffix: "",
			wantConf:   "high",
		},
		{
			name:       "standard with blacklisted tokens before code",
			raw:        "[FHD][1080P][WIN10][CD1] MIAA-789 CHS.mp4",
			wantJAV:    true,
			wantNumber: "MIAA-789",
			wantSub:    true,
			wantSuffix: "-C",
			wantPart:   1,
			wantPartLb: "-CD1",
			wantConf:   "high",
		},
		// --- FC2 ---
		{
			name:       "fc2 standard",
			raw:        "FC2-PPV-1234567.mp4",
			wantJAV:    true,
			wantNumber: "FC2-PPV-1234567",
			wantConf:   "high",
		},
		{
			name:       "fc2 without ppv and with website",
			raw:        "https://abc.com/watch [98t.tv]fc2_987654_中文字幕.mp4",
			wantJAV:    true,
			wantNumber: "FC2-PPV-987654",
			wantSub:    true,
			wantSuffix: "-C",
			wantConf:   "high",
		},
		{
			name:       "fc2 5 digits with CHT",
			raw:        "FC2PPV 12345 CHT.mkv",
			wantJAV:    true,
			wantNumber: "FC2-PPV-12345",
			wantSub:    true,
			wantSuffix: "-C",
			wantConf:   "high",
		},
		// --- Uncensored studios ---
		{
			name:       "heyzo",
			raw:        "HEYZO-1234 流出.mp4",
			wantJAV:    true,
			wantNumber: "HEYZO-1234",
			wantUncen:  true,
			wantSuffix: "-U",
			wantConf:   "high",
		},
		{
			name:       "1pondo with underscore",
			raw:        "[1pondo] 010123_001 1080p.mp4",
			wantJAV:    true,
			wantNumber: "010123_001",
			wantConf:   "high",
		},
		{
			name:       "caribbeancom with hyphen and -C",
			raw:        "caribbeancom-021422-001-C.mkv",
			wantJAV:    true,
			wantNumber: "021422-001",
			wantSub:    true,
			wantSuffix: "-C",
			wantConf:   "high",
		},
		{
			name:       "10musume two-digit suffix",
			raw:        "10musume_030521_01.mp4",
			wantJAV:    true,
			wantNumber: "030521_01",
			wantConf:   "high",
		},
		{
			name:       "pacopacomama",
			raw:        "pacopacomama-041020_001.mp4",
			wantJAV:    true,
			wantNumber: "041020_001",
			wantConf:   "high",
		},
		{
			name:       "tokyo-hot n1234",
			raw:        "Tokyo-Hot n1234 FHD.wmv",
			wantJAV:    true,
			wantNumber: "n1234",
			wantConf:   "high",
		},
		{
			name:       "bare 1pondo style code",
			raw:        "010123_001.mp4",
			wantJAV:    true,
			wantNumber: "010123_001",
			wantConf:   "medium",
		},
		{
			name:       "bare tokyo hot n1234",
			raw:        "n1234.mp4",
			wantJAV:    true,
			wantNumber: "n1234",
			wantConf:   "medium",
		},
		// --- Amateur numeric prefix ---
		{
			name:       "amateur 200GANA",
			raw:        "200GANA-1234.mp4",
			wantJAV:    true,
			wantNumber: "200GANA-1234",
			wantConf:   "high",
		},
		{
			name:       "amateur 259LUXU with chinese sub",
			raw:        "259LUXU-1234-C.mp4",
			wantJAV:    true,
			wantNumber: "259LUXU-1234",
			wantSub:    true,
			wantSuffix: "-C",
			wantConf:   "high",
		},
		{
			name:       "amateur 300MIUM with Part2",
			raw:        "300MIUM-999_Part2.mp4",
			wantJAV:    true,
			wantNumber: "300MIUM-999",
			wantPart:   2,
			wantPartLb: "-CD2",
			wantConf:   "high",
		},
		// --- Special hybrid numbers ---
		{
			name:       "T28 hybrid",
			raw:        "T28-654.mp4",
			wantJAV:    true,
			wantNumber: "T28-654",
			wantConf:   "high",
		},
		{
			name:       "S2MBD hybrid",
			raw:        "S2MBD-050.mkv",
			wantJAV:    true,
			wantNumber: "S2MBD-050",
			wantConf:   "high",
		},
		{
			name:       "MKD-S hybrid",
			raw:        "MKD-S99.mp4",
			wantJAV:    true,
			wantNumber: "MKD-S99",
			wantConf:   "high",
		},
		{
			name:       "MKY-XX-NNN hybrid",
			raw:        "MKY-NS-001.mp4",
			wantJAV:    true,
			wantNumber: "MKY-NS-001",
			wantConf:   "high",
		},
		// --- Multi-part single file ---
		{
			name:       "part Disc 2",
			raw:        "SSIS-001 Disc 2.mp4",
			wantJAV:    true,
			wantNumber: "SSIS-001",
			wantPart:   2,
			wantPartLb: "-CD2",
			wantConf:   "high",
		},
		{
			name:       "part trailing -A with -C sub",
			raw:        "SSIS-001-A-C.mp4",
			wantJAV:    true,
			wantNumber: "SSIS-001",
			wantSub:    true,
			wantSuffix: "-C",
			wantPart:   1,
			wantPartLb: "-CD1",
			wantConf:   "high",
		},
		// --- Non-JAV CN / false positive prevention ---
		{
			name:     "cn date hyphen video",
			raw:      "主播小美 2024-05-01 直播回放 1080p.mp4",
			wantJAV:  false,
			wantConf: "low",
		},
		{
			name:     "cn date compact with latin prefix",
			raw:      "Live20240501 糖心Vlog x265 AAC.mp4",
			wantJAV:  false,
			wantConf: "low",
		},
		{
			name:     "cn date hyphen with latin prefix",
			raw:      "Vlog-2024-05-01.mp4",
			wantJAV:  false,
			wantConf: "low",
		},
		{
			name:     "cn 1080p h264 blacklist",
			raw:      "国产剧情_1080p_h264_x265_HEVC_AAC_DVDRIP_BDRIP.mp4",
			wantJAV:  false,
			wantConf: "low",
		},
		{
			name:     "cn website prefix hhd800 should not parse as HHD-800",
			raw:      "hhd800.com@国产自拍小姐姐.mp4",
			wantJAV:  false,
			wantConf: "low",
		},
		{
			name:     "system/tech tokens blacklist WIN10 IPV4 USB CD1 PART1 EP01",
			raw:      "WIN10_IPV4_IPV6_USB_VPN_FHD_UHD_HDR_CD1_CD2_PART1_EP01.iso",
			wantJAV:  false,
			wantConf: "low",
		},
		{
			name:       "uncommon TLD watermark www.98T.la@ before JAV code",
			raw:        "www.98T.la@SSIS-001.mp4",
			wantJAV:    true,
			wantNumber: "SSIS-001",
			wantConf:   "high",
		},
		{
			name:       "uncommon TLD watermark abc999.icu@ before JAV code with -C",
			raw:        "abc999.icu@IPX-123-C.mp4",
			wantJAV:    true,
			wantNumber: "IPX-123",
			wantSub:    true,
			wantSuffix: "-C",
			wantConf:   "high",
		},
		{
			name:     "uncommon TLD watermark www.98T.la@ before CN video",
			raw:      "www.98T.la@3月11日新作日理万机女房东-娜娜（4K修复版60帧率）.mp4",
			wantJAV:  false,
			wantConf: "low",
		},
		// --- Blacklisted prefix single-separator consumption regression cases ---
		{
			name:       "blacklisted prefix VIP-888 single hyphen before SSIS-001",
			raw:        "VIP-888-SSIS-001.mp4",
			wantJAV:    true,
			wantNumber: "SSIS-001",
			wantConf:   "high",
		},
		{
			name:       "blacklisted prefix LIVE-2024 single underscore before IPX-123",
			raw:        "LIVE-2024_IPX-123.mp4",
			wantJAV:    true,
			wantNumber: "IPX-123",
			wantConf:   "high",
		},
		{
			name:       "blacklisted prefix EP-01 single underscore before ABP-456",
			raw:        "EP-01_ABP-456.mp4",
			wantJAV:    true,
			wantNumber: "ABP-456",
			wantConf:   "high",
		},
		{
			name:       "blacklisted prefix EP-001 3-digit single underscore before ABP-456",
			raw:        "EP-001_ABP-456.mp4",
			wantJAV:    true,
			wantNumber: "ABP-456",
			wantConf:   "high",
		},
		{
			name:       "chained blacklisted prefixes before real JAV number",
			raw:        "VIP-888-LIVE-2024_RAW-001-SONE-205.mp4",
			wantJAV:    true,
			wantNumber: "SONE-205",
			wantConf:   "high",
		},
		// --- Attached single-letter C / U / UC suffixes without hyphen ---
		{
			name:       "attached C suffix without hyphen SSIS-001C",
			raw:        "SSIS-001C.mp4",
			wantJAV:    true,
			wantNumber: "SSIS-001",
			wantSub:    true,
			wantSuffix: "-C",
			wantConf:   "high",
		},
		{
			name:       "attached lowercase c without separator ssis001c",
			raw:        "ssis001c.mp4",
			wantJAV:    true,
			wantNumber: "SSIS-001",
			wantSub:    true,
			wantSuffix: "-C",
			wantConf:   "medium",
		},
		{
			name:       "attached U suffix without hyphen IPX-123U",
			raw:        "IPX-123U.mp4",
			wantJAV:    true,
			wantNumber: "IPX-123",
			wantUncen:  true,
			wantSuffix: "-U",
			wantConf:   "high",
		},
		{
			name:       "attached UC suffix without hyphen SONE-205UC",
			raw:        "SONE-205UC.mp4",
			wantJAV:    true,
			wantNumber: "SONE-205",
			wantSub:    true,
			wantUncen:  true,
			wantSuffix: "-UC",
			wantConf:   "high",
		},
		{
			name:       "attached C suffix on FC2 and amateur codes",
			raw:        "259LUXU-1234C.mp4",
			wantJAV:    true,
			wantNumber: "259LUXU-1234",
			wantSub:    true,
			wantSuffix: "-C",
			wantConf:   "high",
		},
		{
			name:       "preserve genuine non-C/U edition letter Z",
			raw:        "IBW-512Z.mp4",
			wantJAV:    true,
			wantNumber: "IBW-512Z",
			wantConf:   "high",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseName(tc.raw)
			if got.IsJAV != tc.wantJAV {
				t.Fatalf("IsJAV = %v, want %v (got=%+v)", got.IsJAV, tc.wantJAV, got)
			}
			if got.Number != tc.wantNumber {
				t.Errorf("Number = %q, want %q", got.Number, tc.wantNumber)
			}
			if got.HasChineseSub != tc.wantSub {
				t.Errorf("HasChineseSub = %v, want %v", got.HasChineseSub, tc.wantSub)
			}
			if got.IsUncensored != tc.wantUncen {
				t.Errorf("IsUncensored = %v, want %v", got.IsUncensored, tc.wantUncen)
			}
			if got.Suffix != tc.wantSuffix {
				t.Errorf("Suffix = %q, want %q", got.Suffix, tc.wantSuffix)
			}
			if got.Part != tc.wantPart {
				t.Errorf("Part = %d, want %d", got.Part, tc.wantPart)
			}
			if got.PartLabel != tc.wantPartLb {
				t.Errorf("PartLabel = %q, want %q", got.PartLabel, tc.wantPartLb)
			}
			if tc.wantConf != "" && got.Confidence != tc.wantConf {
				t.Errorf("Confidence = %q, want %q", got.Confidence, tc.wantConf)
			}
		})
	}
}

func TestDetectFolderPartsDisambiguation(t *testing.T) {
	// Single -C should NOT be treated as part 3
	singleC := DetectFolderParts([]string{"SSIS-001-C.mp4", "SSIS-001-C.zh.srt"})
	if len(singleC) != 0 {
		t.Fatalf("expected no parts for single -C folder, got %v", singleC)
	}
	resSingle := ParseName("SSIS-001-C.mp4")
	if !resSingle.HasChineseSub || resSingle.Part != 0 || resSingle.Suffix != "-C" {
		t.Fatalf("single -C parse mismatch: %+v", resSingle)
	}

	// Folder with -A, -B, -C -> -C becomes part 3!
	abc := DetectFolderParts([]string{"SSIS-001-A.mp4", "SSIS-001-B.mp4", "SSIS-001-C.mp4"})
	if abc["SSIS-001-A.mp4"] != 1 || abc["SSIS-001-B.mp4"] != 2 || abc["SSIS-001-C.mp4"] != 3 {
		t.Fatalf("A/B/C folder parts mismatch: %v", abc)
	}

	// Folder with CD1, CD2, -C -> -C becomes part 3!
	cdMixed := DetectFolderParts([]string{"SSIS-001-CD1.mp4", "SSIS-001-CD2.mp4", "SSIS-001-C.mp4"})
	if cdMixed["SSIS-001-CD1.mp4"] != 1 || cdMixed["SSIS-001-CD2.mp4"] != 2 || cdMixed["SSIS-001-C.mp4"] != 3 {
		t.Fatalf("CD1/CD2/-C folder parts mismatch: %v", cdMixed)
	}

	// Folder with -A-C, -B-C -> parts 1 and 2 (trailing -C follows -A/-B so it's Chinese sub, not part 3)
	abSub := DetectFolderParts([]string{"SSIS-001-A-C.mp4", "SSIS-001-B-C.mp4"})
	if abSub["SSIS-001-A-C.mp4"] != 1 || abSub["SSIS-001-B-C.mp4"] != 2 {
		t.Fatalf("A-C/B-C folder parts mismatch: %v", abSub)
	}

	// Folder with purely numeric serial files (e.g. SSIS-001/01.mp4, SSIS-001/02.mp4)
	numParts := DetectFolderParts([]string{"01.mp4", "02.mp4", "P3.mp4"})
	if numParts["01.mp4"] != 1 || numParts["02.mp4"] != 2 || numParts["P3.mp4"] != 3 {
		t.Fatalf("numeric serial parts mismatch: %v", numParts)
	}
}

func TestBuildSuffixAndFormatPartToggles(t *testing.T) {
	cfg := config.DefaultConfig().Jav

	rSub := ParseResult{HasChineseSub: true}
	rUncen := ParseResult{IsUncensored: true}
	rBoth := ParseResult{HasChineseSub: true, IsUncensored: true}

	if got := BuildSuffix(rSub, cfg); got != "-C" {
		t.Errorf("BuildSuffix(sub) = %q, want -C", got)
	}
	if got := BuildSuffix(rUncen, cfg); got != "-U" {
		t.Errorf("BuildSuffix(uncen) = %q, want -U", got)
	}
	if got := BuildSuffix(rBoth, cfg); got != "-UC" {
		t.Errorf("BuildSuffix(both) = %q, want -UC", got)
	}

	cfgNoUncen := cfg
	cfgNoUncen.KeepUncensoredSuffix = false
	if got := BuildSuffix(rBoth, cfgNoUncen); got != "-C" {
		t.Errorf("BuildSuffix(both, no uncen) = %q, want -C", got)
	}
	if got := BuildSuffix(rUncen, cfgNoUncen); got != "" {
		t.Errorf("BuildSuffix(uncen, no uncen) = %q, want empty", got)
	}

	cfgNoSub := cfg
	cfgNoSub.KeepChineseSuffix = false
	if got := BuildSuffix(rBoth, cfgNoSub); got != "-U" {
		t.Errorf("BuildSuffix(both, no sub) = %q, want -U", got)
	}

	cfgNone := cfg
	cfgNone.KeepChineseSuffix = false
	cfgNone.KeepUncensoredSuffix = false
	if got := BuildSuffix(rBoth, cfgNone); got != "" {
		t.Errorf("BuildSuffix(both, all false) = %q, want empty", got)
	}

	if got := FormatPart(2, cfg); got != "-CD2" {
		t.Errorf("FormatPart(2) = %q, want -CD2", got)
	}
	cfgNoPart := cfg
	cfgNoPart.KeepMultiParts = false
	if got := FormatPart(2, cfgNoPart); got != "" {
		t.Errorf("FormatPart(2, false) = %q, want empty", got)
	}
}

func TestParseSubtitleAndRenderSubtitleName(t *testing.T) {
	cases := []struct {
		name     string
		wantSub  bool
		wantLang string
		wantPart int
	}{
		{"SSIS-001.zh.srt", true, ".zh", 0},
		{"SSIS-001.chs.ass", true, ".chs", 0},
		{"SSIS-001-CD2.cht.ssa", true, ".cht", 2},
		{"SSIS-001.cn.vtt", true, ".cn", 0},
		{"SSIS-001.jp.sub", true, ".jp", 0},
		{"SSIS-001_en.idx", true, ".en", 0},
		{"SSIS-001-CD1.srt", true, "", 1},
		{"SSIS-001.mp4", false, "", 0},
	}

	for _, tc := range cases {
		got := ParseSubtitle(tc.name)
		if got.IsSub != tc.wantSub || got.LangSuffix != tc.wantLang || got.Part != tc.wantPart {
			t.Errorf("ParseSubtitle(%q) = %+v, want {IsSub:%v Lang:%q Part:%d}",
				tc.name, got, tc.wantSub, tc.wantLang, tc.wantPart)
		}
	}

	sub := ParseSubtitle("SSIS-001-CD1.chs.ass")
	if got := RenderSubtitleName("SSIS-001-C-CD1", sub, ".ASS"); got != "SSIS-001-C-CD1.chs.ass" {
		t.Errorf("RenderSubtitleName = %q, want SSIS-001-C-CD1.chs.ass", got)
	}
	subNoLang := ParseSubtitle("subtitle.srt")
	if got := RenderSubtitleName("SSIS-001", subNoLang, "srt"); got != "SSIS-001.srt" {
		t.Errorf("RenderSubtitleName(no lang) = %q, want SSIS-001.srt", got)
	}
}

func TestTemplateRenderingAndSanitization(t *testing.T) {
	cfg := config.DefaultConfig().Jav
	cfg.MaxActors = 2
	cfg.MaxTitleLen = 12

	// Single actor + illegal characters + title rune truncation + orphan hyphen cleanup
	meta := Meta{
		Number:      "SSIS-001",
		Title:       `超长标题:包含/非法*字符?"测试<一下>|多余内容`,
		Actors:      []string{"三上悠亚"},
		ReleaseDate: "2023-05-01T00:00:00Z",
		Maker:       "S1 NO.1 STYLE",
		Suffix:      "-C",
		Part:        "-CD1",
	}

	dir := RenderDir("{actor}/{year}/{number} - {title} - {series}", meta, cfg)
	// Title sanitized: "超长标题 包含 非法 字符 测试 一下 多余内容" -> truncated to 12 runes: "超长标题 包含 非法 字"
	wantDir := "三上悠亚/2023/SSIS-001 - 超长标题 包含 非法 字"
	if dir != wantDir {
		t.Errorf("RenderDir = %q, want %q", dir, wantDir)
	}

	file := RenderFile("{number}{suffix}{part}", meta, "MP4", cfg)
	if file != "SSIS-001-C-CD1.mp4" {
		t.Errorf("RenderFile = %q, want SSIS-001-C-CD1.mp4", file)
	}

	// MaxActors exceeded -> MultiActorLabel
	metaMulti := meta
	metaMulti.Actors = []string{"A", "B", "C"}
	dirMulti := RenderDir("{actor}/{number}", metaMulti, cfg)
	if dirMulti != "多人/SSIS-001" {
		t.Errorf("RenderDir(multi) = %q, want 多人/SSIS-001", dirMulti)
	}

	// No actors -> UnknownActorLabel, studio fallback to maker, actors placeholder
	metaNoActor := Meta{
		Number:      "ABP-123",
		Title:       "简单标题",
		ReleaseDate: "2024-01-15",
		Maker:       "Prestige",
	}
	dirUnknown := RenderDir("{studio}/{actors}/{date} {number} {title}", metaNoActor, cfg)
	if dirUnknown != "Prestige/未知女优/2024-01-15 ABP-123 简单标题" {
		t.Errorf("RenderDir(unknown) = %q", dirUnknown)
	}

	// Trailing/leading dots and pure "." / ".." segments trimmed/rejected for Windows/SMB STRM parity
	metaDots := Meta{
		Number: "SSIS-001",
		Title:  "标题末尾句号...",
		Actors: []string{".三上悠亚."},
		Studio: "S1 NO.1 STYLE.",
		Series: "..",
	}
	cfgFull := cfg
	cfgFull.MaxTitleLen = 60
	dirDots := RenderDir("{studio}/{series}/./../{actor}/{number} {title}", metaDots, cfgFull)
	wantDirDots := "S1 NO.1 STYLE/三上悠亚/SSIS-001 标题末尾句号"
	if dirDots != wantDirDots {
		t.Errorf("RenderDir(dots) = %q, want %q", dirDots, wantDirDots)
	}
	fileDots := RenderFile("{number} {title}", metaDots, "mp4", cfgFull)
	if fileDots != "SSIS-001 标题末尾句号.mp4" {
		t.Errorf("RenderFile(dots) = %q, want %q", fileDots, "SSIS-001 标题末尾句号.mp4")
	}
}

func TestV2ParseAliasesResolutionVRHDR(t *testing.T) {
	cases := []struct {
		name         string
		raw          string
		wantJAV      bool
		wantNum      string
		wantOrig     string
		wantAliases  []string
		wantRes      string
		wantVR       bool
		wantHDR      bool
	}{
		{
			name:        "amateur 200GANA yields stripped alias",
			raw:         "200GANA-1234 1080p.mp4",
			wantJAV:     true,
			wantNum:     "200GANA-1234",
			wantOrig:    "200GANA-1234",
			wantAliases: []string{"GANA-1234"},
			wantRes:     "1080P",
		},
		{
			name:        "two-digit code ABC-12 yields ABC-012 alias",
			raw:         "ABC-12.mp4",
			wantJAV:     true,
			wantNum:     "ABC-12",
			wantOrig:    "ABC-12",
			wantAliases: []string{"ABC-012"},
		},
		{
			name:        "five-digit zero-padded MIDV-00123 yields MIDV-123 alias",
			raw:         "MIDV-00123.mp4",
			wantJAV:     true,
			wantNum:     "MIDV-00123",
			wantOrig:    "MIDV-00123",
			wantAliases: []string{"MIDV-123"},
		},
		{
			name:        "FC2 yields FC2-digits and bare digits aliases",
			raw:         "FC2-PPV-1234567 4K.mp4",
			wantJAV:     true,
			wantNum:     "FC2-PPV-1234567",
			wantOrig:    "FC2-PPV-1234567",
			wantAliases: []string{"FC2-1234567", "1234567"},
			wantRes:     "4K",
		},
		{
			name:    "8K VR HDR10 detection",
			raw:     "SAVR-001_8K_VR_HDR10.mp4",
			wantJAV: true,
			wantNum: "SAVR-001",
			wantOrig: "SAVR-001",
			wantRes: "8K",
			wantVR:  true,
			wantHDR: true,
		},
		{
			name:    "attached 4K60FPS resolution",
			raw:     "489155.com@JUR-107_4K60FPS.mp4",
			wantJAV: true,
			wantNum: "JUR-107",
			wantOrig: "JUR-107",
			wantRes: "4K",
		},
		{
			name:    "domain containing 4k should not trigger ResolutionTag",
			raw:     "www.4k.tv@SSIS-001.mp4",
			wantJAV: true,
			wantNum: "SSIS-001",
			wantOrig: "SSIS-001",
			wantRes: "",
		},
		{
			name:    "non-JAV keeps resolution and HDR flags",
			raw:     "国产实录 2025-01-02 4K HDR.mp4",
			wantJAV: false,
			wantRes: "4K",
			wantHDR: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseName(tc.raw)
			if got.IsJAV != tc.wantJAV || got.Number != tc.wantNum || got.OriginalNumber != tc.wantOrig {
				t.Fatalf("got (IsJAV=%v Num=%q Orig=%q), want (%v %q %q)",
					got.IsJAV, got.Number, got.OriginalNumber, tc.wantJAV, tc.wantNum, tc.wantOrig)
			}
			for _, a := range tc.wantAliases {
				if !slices.Contains(got.QueryAliases, a) {
					t.Errorf("QueryAliases %v missing %q", got.QueryAliases, a)
				}
			}
			if got.ResolutionTag != tc.wantRes || got.IsVR != tc.wantVR || got.IsHDR != tc.wantHDR {
				t.Errorf("flags=(Res:%q VR:%v HDR:%v), want (Res:%q VR:%v HDR:%v)",
					got.ResolutionTag, got.IsVR, got.IsHDR, tc.wantRes, tc.wantVR, tc.wantHDR)
			}
		})
	}
}

func TestGroupFilesByWorkMultiWorkDirectory(t *testing.T) {
	files := []string{
		"/inbox/mixed/SSIS-001-CD2.mp4",
		"/inbox/mixed/SSIS-001-CD1.mp4",
		"/inbox/mixed/SSIS-001-CD1.chs.srt",
		"/inbox/mixed/SSIS-001-CD2.chs.srt",
		"/inbox/mixed/200GANA-1234.mp4",
		"/inbox/mixed/GANA-1234.zh.srt",
		"/inbox/mixed/ABP-123-A.mp4",
		"/inbox/mixed/ABP-123-B.mp4",
		"/inbox/mixed/ABP-123-C.mp4",
		"/inbox/mixed/JUQ-500-C.mp4",
		"/inbox/mixed/国产短片.mp4",
		"/inbox/mixed/国产短片.cht.ass",
		"/inbox/mixed/stray.srt",
		"/inbox/mixed/readme.txt",
	}

	groups := GroupFilesByWork(files)
	byKey := make(map[string]WorkGroup, len(groups))
	for _, g := range groups {
		byKey[g.WorkKey] = g
	}

	// Expect: jav:SSIS-001, jav:200GANA-1234, jav:ABP-123, jav:JUQ-500, stem:..., unmatched (stray.srt)
	ssis, ok := byKey["jav:SSIS-001"]
	if !ok || len(ssis.Videos) != 2 || len(ssis.Subtitles) != 2 || !ssis.Parsed.HasChineseSub {
		t.Fatalf("unexpected SSIS-001 group: %+v", ssis)
	}
	if ssis.Videos[0].Part != 1 || ssis.Videos[1].Part != 2 || ssis.Subtitles[0].Part != 1 || ssis.Subtitles[1].Part != 2 {
		t.Fatalf("SSIS-001 parts not ordered/matched: videos=%+v subs=%+v", ssis.Videos, ssis.Subtitles)
	}

	gana, ok := byKey["jav:200GANA-1234"]
	if !ok || len(gana.Videos) != 1 || len(gana.Subtitles) != 1 || gana.Subtitles[0].Name != "GANA-1234.zh.srt" {
		t.Fatalf("expected GANA-1234.zh.srt matched to 200GANA-1234 via alias, got %+v", gana)
	}

	abp, ok := byKey["jav:ABP-123"]
	if !ok || len(abp.Videos) != 3 || abp.Videos[0].Part != 1 || abp.Videos[1].Part != 2 || abp.Videos[2].Part != 3 || abp.Parsed.HasChineseSub {
		t.Fatalf("expected ABP-123 A/B/C disambiguated as parts 1,2,3 without false C sub: %+v", abp)
	}

	juq, ok := byKey["jav:JUQ-500"]
	if !ok || len(juq.Videos) != 1 || juq.Videos[0].Part != 0 || !juq.Parsed.HasChineseSub || juq.Parsed.Suffix != "-C" {
		t.Fatalf("expected standalone JUQ-500-C to stay Chinese sub without part: %+v", juq)
	}

	cn, ok := byKey["stem:国产短片"]
	if !ok || len(cn.Videos) != 1 || len(cn.Subtitles) != 1 || cn.IsJAV {
		t.Fatalf("expected stem-based non-JAV group with matched sub, got %+v", cn)
	}

	unmatched, ok := byKey["unmatched"]
	if !ok || len(unmatched.Subtitles) != 1 || unmatched.Subtitles[0].Name != "stray.srt" {
		t.Fatalf("expected stray.srt in unmatched group, got %+v", unmatched)
	}

	// Single-work directory attaches unnumbered subtitle automatically.
	single := GroupFilesByWork([]string{"SSIS-999.mp4", "chinese.srt"})
	if len(single) != 1 || len(single[0].Videos) != 1 || len(single[0].Subtitles) != 1 || !single[0].Parsed.HasChineseSub {
		t.Fatalf("single-work unnumbered subtitle attachment failed: %+v", single)
	}
}

func TestResolutionAndCustomSuffixMatchingAndRendering(t *testing.T) {
	raw := "sone-666-C-4K-LTX.mp4"
	parsed := ParseName(raw)
	if !parsed.IsJAV || parsed.Number != "SONE-666" || !parsed.HasChineseSub || parsed.ResolutionTag != "4K" {
		t.Fatalf("unexpected ParseName(%q) = %+v", raw, parsed)
	}

	matched := MatchCustomSuffixes([]string{"LTX", "HDR", "AI"}, raw)
	if !slices.Equal(matched, []string{"LTX"}) {
		t.Fatalf("MatchCustomSuffixes = %v, want [LTX]", matched)
	}
	if noMatch := MatchCustomSuffixes([]string{"LTX"}, "SONE-666-myLTXfoo.mp4"); len(noMatch) != 0 {
		t.Fatalf("expected word boundary to reject myLTXfoo, got %v", noMatch)
	}

	parsed.CustomSuffixes = matched
	cfg := config.DefaultConfig().Jav
	cfg.KeepResolutionSuffix = true
	cfg.CustomSuffixTokens = []string{"LTX"}

	if got := BuildSuffix(parsed, cfg); got != "-C-4K-LTX" {
		t.Fatalf("BuildSuffix = %q, want -C-4K-LTX", got)
	}

	meta := Meta{
		Number:     parsed.Number,
		Title:      "示例标题",
		Resolution: parsed.ResolutionTag,
		Suffix:     BuildSuffix(parsed, cfg),
	}
	if got := RenderFile("{number}{suffix}{part}", meta, ".mp4", cfg); got != "SONE-666-C-4K-LTX.mp4" {
		t.Fatalf("RenderFile default = %q, want SONE-666-C-4K-LTX.mp4", got)
	}
	if got := RenderFile("{number}-{resolution}{suffix}{part}", meta, ".mp4", cfg); got != "SONE-666-4K-C-LTX.mp4" {
		t.Fatalf("RenderFile with {resolution} dedup = %q, want SONE-666-4K-C-LTX.mp4", got)
	}

	expRes, expCustom := ExtractExplicitOverrideSuffixes("sone-666-C-4K-LTX")
	if expRes != "4K" || !slices.Equal(expCustom, []string{"LTX"}) {
		t.Fatalf("ExtractExplicitOverrideSuffixes = (%q, %v), want (4K, [LTX])", expRes, expCustom)
	}
}
