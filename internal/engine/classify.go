package engine

import (
	"context"
	"path"
	"regexp"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/ai"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// ClassificationResult describes how an inbox entry was matched to a category.
type ClassificationResult struct {
	CategoryID  string
	Confidence  string // "manual" | "route" | "keyword" | "regex" | "builtin" | "ai" | ""
	MatchedRule string
	ParsedJAV   jav.ParseResult
	AiUsed      bool
	Ambiguous   bool
}

var (
	westernDateRe   = regexp.MustCompile(`(?i)[a-z][a-z0-9._-]+\.(?:20\d{2}|\d{2})[._-]\d{2}[._-]\d{2}`)
	animeOvaRe      = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])ova(?:[^a-z0-9]|$)`)
	animePoroRe     = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])poro(?:[^a-z0-9]|$)`)
	latinWordSplit  = regexp.MustCompile(`[^a-zA-Z0-9]+`)
	westernTechSkip = map[string]struct{}{
		"1080p": {}, "720p": {}, "2160p": {}, "480p": {}, "4k": {}, "2k": {}, "hd": {}, "uhd": {}, "fhd": {},
		"x264": {}, "x265": {}, "h264": {}, "h265": {}, "hevc": {}, "avc": {}, "aac": {}, "ac3": {}, "dts": {},
		"60fps": {}, "120fps": {}, "mp4": {}, "mkv": {}, "avi": {}, "wmv": {}, "mov": {}, "ts": {}, "flv": {},
		"web": {}, "webrip": {}, "webdl": {}, "bluray": {}, "bdrip": {}, "dvdrip": {}, "xxx": {}, "uncensored": {},
		"part1": {}, "part2": {}, "cd1": {}, "cd2": {}, "sample": {}, "clip": {}, "video": {},
	}
	westernDistinctiveSubstrings = []string{
		"brazzers", "blackedraw", "blacked", "vixen", "tushy", "deeper", "slayed",
		"naughtyamerica", "naughty america", "bangbros", "realitykings", "reality kings",
		"mofos", "evilangel", "evil angel", "julesjordan", "jules jordan",
		"digitalplayground", "digital playground", "twistys", "teamskeet", "team skeet",
		"nubiles", "mylf", "puretaboo", "pure taboo", "adulttime", "adult time",
		"dorcel", "metart", "met-art", "sexart", "sex-art", "x-art", "hegre",
		"onlyfans", "fansly", "manyvids", "pornhub", "letsdoeit", "fakehub",
		"czechav", "czech av", "pornpros", "porn pros",
	}
	westernTokenStudios = map[string]struct{}{
		"private": {},
		"kink":    {},
	}
	koreanKeywords = []string{
		"afreeca", "pandatv", "flextv", "korean bj", "韩国bj",
	}
	animeSubstrings = []string{
		"hentai", "里番", "裏番", "3d动漫", "3d同人", "pink pineapple", "pinkpineapple", "bunnywalker",
	}
)

// ClassifyEntry assigns a target category ID to an entry by evaluating manual override,
// explicit route hints, user-defined keyword/regex rules, built-in heuristics, and optional AI fallback.
func ClassifyEntry(
	ctx context.Context,
	entryName string,
	videos []storage.Entry,
	routeHint string,
	overrideType string,
	cfg config.AppConfig,
	advisor *ai.Advisor,
	allowAI bool,
) ClassificationResult {
	return ClassifyEntryWithRelDirs(ctx, entryName, videos, nil, routeHint, overrideType, cfg, advisor, allowAI)
}

// ClassifyEntryWithRelDirs works like ClassifyEntry while also incorporating intermediate
// subfolder path segments (from fileRelDirs) into both JAV number parsing and category matching.
func ClassifyEntryWithRelDirs(
	ctx context.Context,
	entryName string,
	videos []storage.Entry,
	fileRelDirs map[string]string,
	routeHint string,
	overrideType string,
	cfg config.AppConfig,
	advisor *ai.Advisor,
	allowAI bool,
) ClassificationResult {
	relSegs := collectRelDirSegments(videos, fileRelDirs)
	javInputs := videos
	if len(relSegs) > 0 {
		javInputs = make([]storage.Entry, 0, len(videos)+len(relSegs))
		javInputs = append(javInputs, videos...)
		for _, seg := range relSegs {
			javInputs = append(javInputs, storage.Entry{Name: seg})
		}
	}
	parsedJAV := parseBestJAV(entryName, javInputs)

	if normOverride := strings.ToLower(strings.TrimSpace(overrideType)); normOverride != "" {
		if cat, ok := cfg.CategoryByID(normOverride); ok {
			return ClassificationResult{
				CategoryID:  cat.ID,
				Confidence:  "manual",
				MatchedRule: cat.ID,
				ParsedJAV:   parsedJAV,
			}
		}
	}

	if normRoute := strings.ToLower(strings.TrimSpace(routeHint)); normRoute != "" && normRoute != "mixed" {
		if cat, ok := cfg.CategoryByID(normRoute); ok {
			return ClassificationResult{
				CategoryID:  cat.ID,
				Confidence:  "route",
				MatchedRule: cat.ID,
				ParsedJAV:   parsedJAV,
			}
		}
	}

	enabledCats := cfg.EnabledCategories()
	candidates := collectClassificationNamesWithRelDirs(entryName, videos, relSegs)

	// Priority 1a: user-defined case-insensitive keywords.
	for _, cat := range enabledCats {
		if kw := matchCategoryKeywords(candidates, cat.MatchRules.Keywords); kw != "" {
			return ClassificationResult{
				CategoryID:  cat.ID,
				Confidence:  "keyword",
				MatchedRule: kw,
				ParsedJAV:   parsedJAV,
			}
		}
	}

	// Priority 1b: user-defined regular expression.
	for _, cat := range enabledCats {
		if rawRe := strings.TrimSpace(cat.MatchRules.Regex); rawRe != "" {
			if matchCategoryRegex(candidates, rawRe) {
				return ClassificationResult{
					CategoryID:  cat.ID,
					Confidence:  "regex",
					MatchedRule: rawRe,
					ParsedJAV:   parsedJAV,
				}
			}
		}
	}

	// Priority 2a: high-specificity built-in language/format heuristics (before generic Latin fallback).
	for _, cat := range enabledCats {
		if matchCategoryBuiltinSpecific(cat.MatchRules.Builtin, candidates, parsedJAV) {
			return ClassificationResult{
				CategoryID:  cat.ID,
				Confidence:  "builtin",
				MatchedRule: cat.MatchRules.Builtin,
				ParsedJAV:   parsedJAV,
			}
		}
	}

	// Priority 2b: broad pure-Latin multi-word fallback for western built-in rule.
	for _, cat := range enabledCats {
		if strings.EqualFold(strings.TrimSpace(cat.MatchRules.Builtin), config.MatchBuiltinWestern) &&
			matchBuiltinWesternLatinFallback(candidates, parsedJAV) {
			return ClassificationResult{
				CategoryID:  cat.ID,
				Confidence:  "builtin",
				MatchedRule: cat.MatchRules.Builtin,
				ParsedJAV:   parsedJAV,
			}
		}
	}

	// Priority 3: optional AI category fallback when enabled and deterministic rules did not match.
	aiUsed := false
	if allowAI && advisor != nil && advisor.Enabled() && len(enabledCats) > 0 && len(candidates) > 0 {
		aiCats := make([]ai.CategoryOption, 0, len(enabledCats))
		for _, cat := range enabledCats {
			aiCats = append(aiCats, ai.CategoryOption{
				ID:   cat.ID,
				Name: cat.Name,
				Hint: buildAICategoryHint(cat),
			})
		}
		if catID, err := advisor.ClassifyCategory(ctx, candidates, aiCats); err == nil && strings.TrimSpace(catID) != "" {
			if matchedCat, ok := cfg.CategoryByID(catID); ok && matchedCat.Enabled {
				return ClassificationResult{
					CategoryID:  matchedCat.ID,
					Confidence:  "ai",
					MatchedRule: "ai_category",
					ParsedJAV:   parsedJAV,
					AiUsed:      true,
				}
			}
		}

		// Legacy JAV number assist fallback if an enabled category uses builtin JAV matching.
		if advisor.AssistJavEnabled() {
			if javCat, ok := findEnabledBuiltinCategory(enabledCats, config.MatchBuiltinJav); ok {
				if guessed, err := advisor.GuessJavNumber(ctx, candidates); err == nil && strings.TrimSpace(guessed) != "" {
					aiUsed = true
					gp := jav.ParseName(guessed)
					if !gp.IsJAV || gp.Number == "" {
						gp = jav.ParseResult{
							IsJAV:      true,
							Number:     strings.ToUpper(strings.TrimSpace(guessed)),
							Confidence: "low",
						}
					}
					return ClassificationResult{
						CategoryID:  javCat.ID,
						Confidence:  "ai",
						MatchedRule: "ai_jav_number",
						ParsedJAV:   gp,
						AiUsed:      true,
					}
				}
			}
		}
	}

	return ClassificationResult{
		ParsedJAV: parsedJAV,
		AiUsed:    aiUsed,
		Ambiguous: true,
	}
}

func collectRelDirSegments(videos []storage.Entry, fileRelDirs map[string]string) []string {
	if len(fileRelDirs) == 0 {
		return nil
	}
	var out []string
	seen := make(map[string]struct{})
	addRel := func(raw string) {
		norm := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
		norm = strings.Trim(norm, "/")
		if norm == "" || norm == "." {
			return
		}
		for _, seg := range strings.Split(norm, "/") {
			seg = strings.TrimSpace(seg)
			if seg == "" || seg == "." || seg == ".." {
				continue
			}
			key := strings.ToLower(seg)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, seg)
		}
	}
	for _, v := range videos {
		if rel, ok := fileRelDirs[v.ID]; ok {
			addRel(rel)
		}
	}
	return out
}

func collectClassificationNames(entryName string, videos []storage.Entry) []string {
	return collectClassificationNamesWithRelDirs(entryName, videos, nil)
}

func collectClassificationNamesWithRelDirs(entryName string, videos []storage.Entry, relSegs []string) []string {
	out := make([]string, 0, 1+len(relSegs)+len(videos))
	seen := make(map[string]struct{}, 1+len(relSegs)+len(videos))
	add := func(s string) {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			return
		}
		if _, ok := seen[trimmed]; ok {
			return
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	add(entryName)
	for _, seg := range relSegs {
		add(seg)
	}
	for _, v := range videos {
		add(v.Name)
	}
	return out
}

func matchCategoryKeywords(candidates, keywords []string) string {
	for _, kw := range keywords {
		needle := strings.ToLower(strings.TrimSpace(kw))
		if needle == "" {
			continue
		}
		for _, name := range candidates {
			if strings.Contains(strings.ToLower(name), needle) {
				return kw
			}
		}
	}
	return ""
}

func matchCategoryRegex(candidates []string, pattern string) bool {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return false
	}
	for _, name := range candidates {
		if re.MatchString(name) {
			return true
		}
	}
	return false
}

func matchCategoryBuiltinSpecific(builtin string, candidates []string, parsedJAV jav.ParseResult) bool {
	switch strings.ToLower(strings.TrimSpace(builtin)) {
	case config.MatchBuiltinJav:
		return parsedJAV.IsJAV && strings.TrimSpace(parsedJAV.Number) != ""
	case config.MatchBuiltinKorean:
		return matchBuiltinKorean(candidates)
	case config.MatchBuiltinAnime:
		return matchBuiltinAnime(candidates)
	case config.MatchBuiltinWestern:
		return matchBuiltinWesternSpecific(candidates)
	case config.MatchBuiltinCn:
		return matchBuiltinCN(candidates)
	default:
		return false
	}
}

func matchBuiltinKorean(candidates []string) bool {
	for _, name := range candidates {
		if containsHangul(name) {
			return true
		}
		lower := strings.ToLower(name)
		for _, kw := range koreanKeywords {
			if strings.Contains(lower, kw) {
				return true
			}
		}
	}
	return false
}

func matchBuiltinAnime(candidates []string) bool {
	for _, name := range candidates {
		lower := strings.ToLower(name)
		for _, kw := range animeSubstrings {
			if strings.Contains(lower, kw) {
				return true
			}
		}
		if animeOvaRe.MatchString(name) || animePoroRe.MatchString(name) {
			return true
		}
	}
	return false
}

func matchBuiltinWesternSpecific(candidates []string) bool {
	for _, name := range candidates {
		lower := strings.ToLower(name)
		for _, studio := range westernDistinctiveSubstrings {
			if strings.Contains(lower, studio) {
				return true
			}
		}
		for _, tok := range latinWordSplit.Split(lower, -1) {
			if _, ok := westernTokenStudios[tok]; ok {
				return true
			}
		}
		if westernDateRe.MatchString(name) {
			return true
		}
	}
	return false
}

func matchBuiltinWesternLatinFallback(candidates []string, parsedJAV jav.ParseResult) bool {
	// Pure multi-word Latin titles only apply when no strong JAV code was matched.
	if parsedJAV.IsJAV && strings.TrimSpace(parsedJAV.Number) != "" {
		return false
	}
	for _, name := range candidates {
		if isPureLatinMultiWord(name) {
			return true
		}
	}
	return false
}

func matchBuiltinCN(candidates []string) bool {
	hasHanzi := false
	for _, name := range candidates {
		if containsJapaneseKana(name) || containsHangul(name) {
			return false
		}
		if containsHanzi(name) {
			hasHanzi = true
		}
	}
	return hasHanzi
}

func isPureLatinMultiWord(name string) bool {
	if containsHanzi(name) || containsJapaneseKana(name) || containsHangul(name) {
		return false
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return false
	}
	// Strip single video extension if present so "movie.mp4" does not count the extension as a word.
	ext := path.Ext(trimmed)
	if len(ext) >= 2 && len(ext) <= 6 {
		trimmed = strings.TrimSuffix(trimmed, ext)
	}
	realWords := 0
	for _, tok := range latinWordSplit.Split(strings.ToLower(trimmed), -1) {
		if len(tok) < 2 {
			continue
		}
		if _, skip := westernTechSkip[tok]; skip {
			continue
		}
		if hasASCIILetter(tok) {
			realWords++
			if realWords >= 2 {
				return true
			}
		}
	}
	return false
}

func hasASCIILetter(s string) bool {
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return true
		}
	}
	return false
}

func containsHanzi(s string) bool {
	for _, r := range s {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

func containsJapaneseKana(s string) bool {
	for _, r := range s {
		if (r >= 0x3041 && r <= 0x3096) || (r >= 0x30A1 && r <= 0x30FA) {
			return true
		}
	}
	return false
}

func containsHangul(s string) bool {
	for _, r := range s {
		if (r >= 0xAC00 && r <= 0xD7A3) || (r >= 0x1100 && r <= 0x11FF) || (r >= 0x3130 && r <= 0x318F) {
			return true
		}
	}
	return false
}

func buildAICategoryHint(cat config.CategoryConfig) string {
	var parts []string
	if b := strings.TrimSpace(cat.MatchRules.Builtin); b != "" && b != config.MatchBuiltinNone {
		parts = append(parts, "builtin="+b)
	}
	if len(cat.MatchRules.Keywords) > 0 {
		parts = append(parts, "keywords="+strings.Join(cat.MatchRules.Keywords, ","))
	}
	if p := strings.TrimSpace(cat.Pipeline); p != "" {
		parts = append(parts, "pipeline="+p)
	}
	return strings.Join(parts, "; ")
}

func findEnabledBuiltinCategory(cats []config.CategoryConfig, builtin string) (config.CategoryConfig, bool) {
	for _, cat := range cats {
		if strings.EqualFold(strings.TrimSpace(cat.MatchRules.Builtin), builtin) {
			return cat, true
		}
	}
	return config.CategoryConfig{}, false
}
