package engine

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"golang.org/x/text/unicode/norm"
)

type articleSource struct {
	section, category string
}

// PreviewArticle applies the same local evidence checks as an Article scan, using draft settings.
func PreviewArticle(cfg config.AppConfig, section, category, name string) (ClassificationResult, string) {
	result, reason := classifyArticle(articleSource{section: section, category: category}, name, nil, cfg)
	if reason == "" {
		switch result.Confidence {
		case "route":
			reason = "匹配目录「" + result.MatchedRule + "」"
		case "keyword":
			reason = "命中关键词「" + result.MatchedRule + "」"
		case "regex":
			reason = "命中文件名正则"
		case "builtin":
			reason = "命中文件名内置规则"
		}
	}
	return result, reason
}

func articleLabel(s string) string {
	s = strings.Join(strings.Fields(norm.NFKC.String(s)), "")
	// Article replaces slashes in section names with underscores when saving.
	return strings.ToLower(cleaner.ToSimplified(strings.ReplaceAll(s, "/", "_")))
}

// Match full SHT, t66y and X1080X labels. Quality, subtitle, VR, live and
// discussion labels are neutral: they can contain works from different regions.
var articleLabels = map[string]string{
	"国产": "cn", "欧美": "western", "动漫": "anime", "日区": "jav",
	"国产原创": "cn", "国产原创区": "cn", "国产品牌": "cn", "国产探花": "cn", "麻豆国产": "cn", "国产自拍": "cn",
	"欧美原创区": "western", "欧美无码": "western", "欧美超清": "western", "欧美4k": "western",
	"动漫原创": "anime", "动漫原创区": "anime", "韩国": "kr", "韩国主播": "kr",
	"亚洲有码原创区": "jav", "亚洲无码原创区": "jav", "亚洲有码原创": "jav", "亚洲无码原创": "jav",
	"素人有码系列": "jav", "高清有码": "jav", "有码hd": "jav", "无码hd": "jav", "有码bt": "jav", "无码bt": "jav",
	"fc2hd": "jav", "fc2视频": "jav", "fc2": "jav", "mgshd": "jav", "mgstage素人": "jav",
	"mgs素人_dmm素人": "jav", "s-cute_mywife": "jav",
}

// Strip only documented source prefixes for built-ins. An explicit mapping
// for one site must not also match a similarly named section at another site.
var articleSitePrefix = regexp.MustCompile(`^(?:x?1080x[-_])?(?:(?:bt综合区|历史资源|综合资源|订阅精品)[-_])?`)

func articleLeaf(label string) string {
	return strings.TrimPrefix(label, articleSitePrefix.FindString(label))
}

type articlePathMatch struct {
	target    string
	reason    string
	exactRule *int
}

func matchArticlePath(src articleSource, rules []config.ArticleRule) articlePathMatch {
	section, category := articleLabel(src.section), articleLabel(src.category)
	var match articlePathMatch
	var conflict bool
	best := 0
	for i, rule := range rules {
		s, c := articleLabel(rule.Section), articleLabel(rule.Category)
		if (s == "" && c == "") || (s != "" && s != section) || (c != "" && c != category) {
			continue
		}
		rank := 1
		if s != "" && c != "" {
			rank = 2
		}
		id := strings.ToLower(strings.TrimSpace(rule.Target))
		if rank > best {
			match.target, best, conflict = id, rank, false
			if rank == 2 {
				match.exactRule = &i
			}
		} else if rank == best && match.target != id {
			conflict = true
		}
	}
	a, b := articleLabels[articleLeaf(section)], articleLabels[articleLeaf(category)]
	if conflict {
		match.reason = "Article 同等优先级的目录规则指向不同分类"
	} else if best > 0 && (match.target == "review" || match.target == "") {
		match.reason = "Article 目录规则要求人工确认"
	} else if best < 2 && a != "" && b != "" && a != b {
		match.reason = "Article 板块和分类目录的识别结果冲突，请设置双字段映射"
	} else if best == 0 {
		match.target = firstNonEmpty(a, b)
	}
	if match.reason != "" {
		match.target = ""
	}
	return match
}

// ParseName returns one match. Mask it and check the same name again so a
// compilation with two numbers in its folder name is also held for review.
func articleMultipleNumbers(names []string, best jav.ParseResult) bool {
	if !best.IsJAV {
		return false
	}
	for _, name := range names {
		for {
			parsed := jav.ParseName(name)
			if !parsed.IsJAV || parsed.RawMatch == "" {
				break
			}
			if !metadata.SameNumber(parsed.Number, best.Number) {
				return true
			}
			rest := strings.Replace(name, parsed.RawMatch, " ", 1)
			if rest == name {
				break
			}
			name = rest
		}
	}
	return false
}

var articleBJ = regexp.MustCompile("(?i)(?:^|[^a-z0-9])bj(?:[^a-z0-9]|$)")

func articleKeyword(names, keywords []string) string {
	for _, kw := range keywords {
		kw = cleaner.ToSimplified(norm.NFKC.String(strings.TrimSpace(kw)))
		// Short preset tokens can occur inside unrelated words like NOVA or OBJECT.
		var token *regexp.Regexp
		switch strings.ToLower(kw) {
		case "bj":
			token = articleBJ
		case "ova":
			token = animeOvaRe
		default:
			if matchCategoryKeywords(names, []string{kw}) != "" {
				return kw
			}
			continue
		}
		for _, name := range names {
			if token.MatchString(name) {
				return kw
			}
		}
	}
	return ""
}

// Article checks independent signals for disagreement instead of choosing the
// first category by list order. It never uses AI or broad language fallbacks.
func classifyArticle(src articleSource, entryName string, videos []storage.Entry, cfg config.AppConfig) (ClassificationResult, string) {
	parsed := parseBestJAV(entryName, videos)
	review := func(reason string) (ClassificationResult, string) {
		return ClassificationResult{ParsedJAV: parsed, Ambiguous: true}, reason
	}
	match := matchArticlePath(src, cfg.Article.Rules)
	if match.reason != "" {
		return review(match.reason)
	}
	names := collectClassificationNames(entryName, videos)
	// Retain the original spelling for regular expressions that use it.
	for _, name := range names {
		if normalized := cleaner.ToSimplified(norm.NFKC.String(name)); normalized != name {
			names = append(names, normalized)
		}
	}
	if articleMultipleNumbers(names, parsed) {
		return review("Article 同一条目包含多个不同番号，请拆分或核对")
	}
	if parsed.IsJAV && !strings.HasPrefix(parsed.Number, "FC2-") {
		for _, label := range []string{src.section, src.category} {
			switch articleLeaf(articleLabel(label)) {
			case "fc2", "fc2hd", "fc2视频":
				return review("Article FC2 目录与作品番号不一致，请核对")
			}
		}
	}
	result := ClassificationResult{CategoryID: match.target, ParsedJAV: parsed, Confidence: "route", MatchedRule: src.section + "/" + src.category}
	categories := cfg.EnabledCategories()
	for _, cat := range categories {
		rules := cat.MatchRules
		kind, rule := "keyword", articleKeyword(names, rules.Keywords)
		if rule == "" && rules.Regex != "" && matchCategoryRegex(names, rules.Regex) {
			kind, rule = "regex", rules.Regex
		}
		if rule == "" {
			continue
		}
		if result.CategoryID == "" {
			result.CategoryID, result.Confidence, result.MatchedRule = cat.ID, kind, rule
		} else if result.CategoryID != cat.ID {
			return review(fmt.Sprintf("Article 文件名规则与其他分类证据冲突（%s / %s）", result.CategoryID, cat.ID))
		}
	}

	// An explicit mapping can select a more specific library of the same kind.
	// Check signals even for missing presets to catch e.g. a Korean file in CN.
	for _, signal := range []struct{ builtin, id string }{
		{config.MatchBuiltinJav, "jav"}, {config.MatchBuiltinWestern, "western"},
		{config.MatchBuiltinKorean, "kr"}, {config.MatchBuiltinAnime, "anime"},
	} {
		if !matchCategoryBuiltinSpecific(signal.builtin, names, parsed) {
			continue
		}
		if result.CategoryID != "" {
			cat, _ := cfg.CategoryByID(result.CategoryID)
			if cat.ID == signal.id || cat.MatchRules.Builtin == signal.builtin ||
				(signal.id == "jav" && (isJavScrapeCategory(cfg, cat.ID) || (result.Confidence == "regex" && customRegexClaimsParsedJAV(cat, parsed)))) {
				continue
			}
			return review(fmt.Sprintf("Article 文件名与其他分类证据冲突（%s / %s）", result.CategoryID, signal.id))
		}
		for _, cat := range categories {
			if cat.MatchRules.Builtin == signal.builtin {
				if result.CategoryID != "" {
					return review("Article 文件名匹配多个分类，请指定目录规则")
				}
				result.CategoryID, result.Confidence, result.MatchedRule = cat.ID, "builtin", signal.builtin
			}
		}
		if result.CategoryID == "" {
			return review(fmt.Sprintf("Article 文件名对应的分类 %s 未配置或未启用识别", signal.id))
		}
	}
	if result.CategoryID == "" {
		return review("Article 目录和文件名缺少明确的分类依据，请指定目录规则")
	}
	cat, ok := cfg.CategoryByID(result.CategoryID)
	if !ok || !cat.Enabled {
		return review(fmt.Sprintf("Article 目标分类 %s 未配置或未启用", result.CategoryID))
	}
	if cat.LibraryDir == "" {
		return review(fmt.Sprintf("Article 目标分类 %s 缺少存放目录", cat.Name))
	}
	if isJavScrapeCategory(cfg, cat.ID) && (!parsed.IsJAV || parsed.Number == "" || parsed.Confidence == "low") {
		return review("Article 未识别出可靠番号，请核对后刮削")
	}
	return result, ""
}
func customRegexClaimsParsedJAV(cat config.CategoryConfig, parsed jav.ParseResult) bool {
	rawRe := strings.TrimSpace(cat.MatchRules.Regex)
	if rawRe == "" || !parsed.IsJAV || strings.TrimSpace(parsed.RawMatch) == "" {
		return false
	}
	re, err := regexp.Compile(rawRe)
	if err != nil {
		return false
	}
	return re.MatchString(parsed.RawMatch) || re.MatchString(norm.NFKC.String(parsed.RawMatch))
}
