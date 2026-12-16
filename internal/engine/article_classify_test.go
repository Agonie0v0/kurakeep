package engine

import (
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func articleClassifierConfig() config.AppConfig {
	cfg := testClassifyAllPresetsConfig()
	for i := range cfg.Categories {
		cfg.Categories[i].LibraryDir = "/library/" + cfg.Categories[i].ID
	}
	cfg.Words.NormalizeSimplified = false // Directory matching is independent of renaming.
	return cfg
}

func checkArticleClassification(t *testing.T, cfg config.AppConfig, src articleSource, entry, video, want string) ClassificationResult {
	t.Helper()
	var videos []storage.Entry
	if video != "" {
		videos = []storage.Entry{{Name: video}}
	}
	got, reason := classifyArticle(src, entry, videos, cfg)
	if got.CategoryID != want || got.AiUsed || got.Ambiguous != (want == "") || (reason != "") != got.Ambiguous {
		t.Fatalf("%+v / %s / %s: got %+v (%s), want category %q", src, entry, video, got, reason, want)
	}
	return got
}

func TestClassifyArticleDirectoryLabels(t *testing.T) {
	cfg := articleClassifierConfig()
	for _, tc := range []struct{ section, category, want string }{
		{" 國產　原創區 ", "未分類", "cn"},
		{"其他", "國產", "cn"},
		{"其他", "歐美", "western"},
		{"其他", "動漫", "anime"},
		{"其他", "国产品牌", "cn"},
		{"其他", "國產探花", "cn"},
		{"其他", "麻豆國產", "cn"},
		{"其他", "國產自拍", "cn"},
		{"歐美原創區", "其他", "western"},
		{"其他", "歐美超清", "western"},
		{"動漫原創區", "其他", "anime"},
		{"未分类", "韓國", "kr"},
		{"歐美原創區", "国产品牌", ""},
		{"國產原創區備份", "非欧美超清", ""},
		{"亞洲", "中文字幕", ""},
		{"中字原創區", "破解", ""},
		{"未知", "直播", ""},
	} {
		checkArticleClassification(t, cfg, articleSource{tc.section, tc.category}, "中文片名.mp4", "", tc.want)
	}
}

func TestArticleSiteSectionsAndCrossChecks(t *testing.T) {
	cfg := articleClassifierConfig()
	for _, tc := range []struct{ section, category, name, want string }{
		{"国产原创", "未分类", "城市漫步.mp4", "cn"},
		{"歐美無碼", "未分類", "Demo.mp4", "western"},
		{"動漫原創", "其他", "第一集.mp4", "anime"},
		{"韩国主播", "其他", "Weekend.mp4", "kr"},
		{"x1080x-国产品牌", "其他", "片名.mp4", "cn"},
		{"Ｘ１０８０Ｘ－ＢＴ綜合區－國產品牌", "其他", "片名.mp4", "cn"},
		{"1080X-歷史資源", "歷史資源-歐美4K", "Demo.mp4", "western"},
		{"x1080x-历史资源-麻豆国产", "其他", "片名.mp4", "cn"},
		{"外部-国产品牌", "未分类", "片名.mp4", ""},
		{"亚洲有码原创", "其他", "SSIS-001.mp4", "jav"},
		{"亚洲无码原创", "其他", "HEYZO-1234.mp4", "jav"},
		{"亚洲无码原创", "其他", "clip.mp4", ""},
		{"亞洲無碼原創區", "其他", "Afreeca.mp4", ""},
		{"素人有码系列", "其他", "300MIUM-123.mp4", "jav"},
		{"x1080x-MGSHD", "其他", "300MIUM-123.mp4", "jav"},
		{"x1080x-有码HD", "其他", "SSIS-001.mp4", "jav"},
		{"x1080x-无码HD", "其他", "HEYZO-1234.mp4", "jav"},
		{"x1080x-FC2HD", "其他", "FC2-PPV-1234567.mp4", "jav"},
		{"x1080x-FC2HD", "其他", "SSIS-001.mp4", ""},
		{"其他", "1080X-FC2視頻", "SSIS-001.mp4", ""},
		{"x1080x-国产品牌", "高清中文字幕", "SSIS-001.mp4", ""},
		{"动漫原创", "韩国主播", "demo.mp4", ""},
		{"国产原创", "x1080x-无码HD", "Demo.mp4", ""},
		{"4K原版", "国产品牌", "城市漫步.mp4", "cn"},
		{"VR视频区", "未分类", "SSIS-001.mp4", "jav"},
		{"x1080x-中文字幕", "欧美无码", "Willow.mp4", "western"},
		{"高清中文字幕", "其他", "中文标题.mp4", ""},
		{"三级写真", "其他", "海边.mp4", ""},
		{"综合讨论区", "VR视频区", "海边.mp4", ""},
		{"转贴交流区", "4K原版", "海边.mp4", ""},
	} {
		checkArticleClassification(t, cfg, articleSource{tc.section, tc.category}, tc.name, "", tc.want)
	}
	cfg.Article.Rules = []config.ArticleRule{{Section: "国产原创", Target: "cn"}}
	src := articleSource{"国产原创", "动漫原创"}
	checkArticleClassification(t, cfg, src, "Demo.mp4", "", "")
	cfg.Article.Rules = append(cfg.Article.Rules, config.ArticleRule{Section: src.section, Category: src.category, Target: "anime"})
	checkArticleClassification(t, cfg, src, "Demo.mp4", "", "anime")
}

func TestClassifyArticleRulePriority(t *testing.T) {
	cfg := articleClassifierConfig()
	src := articleSource{"專區 ＨＤ", "國產 探花"}
	section := config.ArticleRule{Section: "专区 hd", Target: "anime"}
	category := config.ArticleRule{Category: "国产探花", Target: "cn"}
	full := config.ArticleRule{Section: "专区 HD", Category: "国产探花", Target: "KR"}
	manual := config.ArticleRule{Section: "專區hd", Category: "國產探花", Target: "review"}
	for _, tc := range []struct {
		rules []config.ArticleRule
		want  string
	}{
		{[]config.ArticleRule{section}, "anime"},
		{[]config.ArticleRule{category}, "cn"},
		{[]config.ArticleRule{section, category}, ""},
		{[]config.ArticleRule{section, category, full}, "kr"},
		{[]config.ArticleRule{full, category, section, full}, "kr"},
		{[]config.ArticleRule{full, manual}, ""},
		{[]config.ArticleRule{manual, category}, ""},
		{[]config.ArticleRule{{Section: "专区", Target: "review"}}, "cn"},
	} {
		cfg.Article.Rules = tc.rules
		checkArticleClassification(t, cfg, src, "clip.mp4", "", tc.want)
	}
	cfg.Article.Rules = []config.ArticleRule{manual}
	got, reason := classifyArticle(src, "SSIS-001.mp4", nil, cfg)
	if !got.Ambiguous || !strings.Contains(reason, "人工确认") || got.ParsedJAV.Number != "SSIS-001" {
		t.Fatalf("manual rule lost number hint or reason: %+v, %q", got, reason)
	}
}

func TestClassifyArticleFilenameEvidence(t *testing.T) {
	cfg := articleClassifierConfig()
	cfg.Categories = append(cfg.Categories, config.CategoryConfig{
		ID: "events", Enabled: true, LibraryDir: "/library/events", Pipeline: config.PipelineArchive,
		MatchRules: config.CategoryMatchRule{Keywords: []string{"展演實錄"}, Regex: "(?i)^(stage_|會場)"},
	})
	for _, tc := range []struct{ category, entry, video, want string }{
		{"未知", "Sunny Afternoon Adventure.mp4", "", ""},
		{"未知", "NOVA OBJECT.mp4", "", ""},
		{"国产品牌", "NOVA OBJECT.mp4", "", "cn"},
		{"未知", "片名", "[OVA] 01.mp4", "anime"},
		{"未知", "展演实录.mp4", "", "events"},
		{"未知", "會場.mp4", "", "events"},
		{"未知", "片名", "ＳＴＡＧＥ_01.mp4", "events"},
		{"未知", "展演实录", "Afreeca.mp4", ""},
		{"未知", "stage_01", "里番.mp4", ""},
		{"未知", "片名", "한국어.mp4", "kr"},
		{"未知", "site.24.09.03.Demo.mp4", "", "western"},
		{"韩国", "stage_01.mp4", "", ""},
		{"国产品牌", "片名", "한국어.mp4", ""},
		{"欧美超清", "BunnyWalker.mp4", "", ""},
		{"国产品牌", "ABP-123.mp4", "", ""},
	} {
		checkArticleClassification(t, cfg, articleSource{"其他", tc.category}, tc.entry, tc.video, tc.want)
	}
}

func TestClassifyArticleCustomLibrary(t *testing.T) {
	cfg := articleClassifierConfig()
	cfg.Categories = append(cfg.Categories, config.CategoryConfig{
		ID: "special", Enabled: true, LibraryDir: "/library/special", Pipeline: config.PipelineScrape,
		Scraper: config.ScraperMetaTube, MatchRules: config.CategoryMatchRule{Builtin: config.MatchBuiltinJav},
	})
	src := articleSource{"中字原創區", "专题"}
	// A filename alone cannot choose between two libraries using the same builtin.
	checkArticleClassification(t, cfg, src, "SSIS-001.mp4", "", "")
	cfg.Article.Rules = []config.ArticleRule{{Category: "专题", Target: "special"}}
	checkArticleClassification(t, cfg, src, "SSIS-001.mp4", "", "special")
	checkArticleClassification(t, cfg, src, "SSIS-001.mp4", "한국어.mp4", "")
	checkArticleClassification(t, cfg, src, "clip.mp4", "", "")
}

func TestClassifyArticleNumberChecks(t *testing.T) {
	cfg := articleClassifierConfig()
	for _, tc := range []struct{ label, entry, video, want, number string }{
		{"亞洲有碼原創區", "片名", "ＳＳＩＳ－００１.mp4", "jav", "SSIS-001"},
		{"高清有碼", "SSIS-001", "ssis_001-C.mp4", "jav", "SSIS-001"},
		{"未知", "片名", "FC2-PPV-1234567.mp4", "jav", "FC2-PPV-1234567"},
		{"高清有码", "片名", "01.mp4", "", ""},
		{"高清有码", "AB123.mp4", "", "", "AB-123"},
		{"未知", "SSIS-001", "ABP-123.mp4", "", "ABP-123"},
		{"未知", "SSIS-001+ABP-123", "", "", "SSIS-001"},
		{"未知", "SSIS-001+FC2-PPV-1234567", "", "", "FC2-PPV-1234567"},
	} {
		got := checkArticleClassification(t, cfg, articleSource{tc.label, "其他"}, tc.entry, tc.video, tc.want)
		if got.ParsedJAV.Number != tc.number {
			t.Errorf("%q: number hint = %q, want %q", tc.entry, got.ParsedJAV.Number, tc.number)
		}
	}
}

func TestClassifyArticleUnavailableLibrary(t *testing.T) {
	cfg := config.DefaultConfig()
	src := articleSource{"國產原創區", "其他"}
	checkArticleClassification(t, cfg, src, "片名.mp4", "", "") // no destination
	cfg.Categories[1].LibraryDir = "/library/cn"
	checkArticleClassification(t, cfg, src, "한국어.mp4", "", "") // conflicting preset not installed
	cfg.Categories[1].Enabled = false
	checkArticleClassification(t, cfg, src, "片名.mp4", "", "")
	cfg.Article.Rules = []config.ArticleRule{{Section: "国产原创区", Target: "missing"}}
	checkArticleClassification(t, cfg, src, "片名.mp4", "", "")
}
