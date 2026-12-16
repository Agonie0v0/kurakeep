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
			reason = "匹配板块和分类目录"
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
	return strings.ToLower(cleaner.ToSimplified(s))
}

// Match complete Article directory labels. Neutral labels provide no evidence.
var articleLabels = map[string]string{
	"国产": "cn", "欧美": "western", "动漫": "anime", "日区": "jav",
	"国产原创区": "cn", "国产品牌": "cn", "国产探花": "cn", "麻豆国产": "cn", "国产自拍": "cn",
	"欧美原创区": "western", "欧美超清": "western",
	"动漫原创区": "anime", "韩国": "kr",
	"亚洲有码原创区": "jav", "高清有码": "jav",
}

func articlePathTarget(src articleSource, rules []config.ArticleRule) (string, string) {
	section, category := articleLabel(src.section), articleLabel(src.category)
	var target string
	var conflict bool
	best := 0
	for _, rule := range rules {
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
			target, best, conflict = id, rank, false
		} else if rank == best && target != id {
			conflict = true
		}
	}
	if conflict {
		return "", "Article 同等优先级的目录规则指向不同分类"
	}
	if best > 0 {
		if target == "review" || target == "" {
			return "", "Article 目录规则要求人工确认"
		}
		return target, ""
	}
	a, b := articleLabels[section], articleLabels[category]
	if a != "" && b != "" && a != b {
		return "", "Article 板块和分类目录的识别结果冲突"
	}
	return firstNonEmpty(a, b), ""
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
	target, reason := articlePathTarget(src, cfg.Article.Rules)
	if reason != "" {
		return review(reason)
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
	result := ClassificationResult{CategoryID: target, ParsedJAV: parsed, Confidence: "route", MatchedRule: src.section + "/" + src.category}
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
