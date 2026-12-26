package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Agonie0v0/kurakeep/internal/ai"
	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
	"github.com/Agonie0v0/kurakeep/internal/tpdb"
	"github.com/Agonie0v0/kurakeep/internal/translator"
	"golang.org/x/text/unicode/norm"
)

const (
	mediaTypeJAV        = "jav"
	mediaTypeCN         = "cn"
	targetDirModeDirect = "direct"
	targetDirModeNested = "nested"
)

func normalizeManualTargetDir(dir, mode string) (string, string) {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		return "", ""
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case targetDirModeNested:
		return cleanDir, targetDirModeNested
	default:
		return cleanDir, targetDirModeDirect
	}
}

func resolvePlanTargetRoot(defaultLibDir string, opts planOptions) (baseDir string, direct bool) {
	overrideDir, overrideMode := normalizeManualTargetDir(opts.OverrideTargetDir, opts.OverrideTargetDirMode)
	if overrideDir == "" {
		return defaultLibDir, false
	}
	return overrideDir, overrideMode == targetDirModeDirect
}

type fileMovePlan struct {
	Source     storage.Entry `json:"source"`
	TargetName string        `json:"target_name"`
	SubDir     string        `json:"sub_dir,omitempty"`
}

// cleanMoveSubDir normalizes a relative target subdirectory path (slash-separated, no leading/trailing
// slashes, rejecting "." and ".."). Empty string means the move lands directly in plan.TargetDir.
func cleanMoveSubDir(raw string) string {
	s := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	s = strings.Trim(s, "/")
	if s == "" || s == "." {
		return ""
	}
	parts := strings.Split(s, "/")
	out := make([]string, 0, len(parts))
	for _, seg := range parts {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == ".." {
			return ""
		}
		out = append(out, seg)
	}
	return strings.Join(out, "/")
}

func joinRelSubDir(parent, child string) string {
	p := cleanMoveSubDir(parent)
	c := cleanMoveSubDir(child)
	switch {
	case p == "":
		return c
	case c == "":
		return p
	default:
		return p + "/" + c
	}
}

func (m fileMovePlan) TargetRelPath() string {
	sub := cleanMoveSubDir(m.SubDir)
	if sub == "" {
		return m.TargetName
	}
	return sub + "/" + m.TargetName
}

func hasNonEmptyMoveSubDir(moves []fileMovePlan) bool {
	for _, m := range moves {
		if cleanMoveSubDir(m.SubDir) != "" {
			return true
		}
	}
	return false
}

type resourcePlan struct {
	SourceHashes   map[string]string // Full file hashes from the approved snapshot, when present.
	MediaType      string
	RelDir         string
	TargetDir      string
	Moves          []fileMovePlan
	Junk           []storage.Entry
	BundledImages  []storage.Entry
	NoVideo        bool
	NeedsReview    bool
	Parsed         jav.ParseResult
	Number         string
	Suffix         string
	Movie          *metadata.Movie
	Candidates     []metadata.SearchCandidate
	Traces         []metadata.ProviderTrace
	Warnings       []string
	Conflict       bool
	ScrapeErr      string
	CleanTitle     string
	AiUsed         bool
	Reason         string
	FileSize       int64
	Quality        cleaner.QualityInfo
	SourceParentID string
	FileParents    map[string]string
	FileRelDirs    map[string]string
	ProtectedFiles []storage.Entry
	OrganizeMode   string
	HasLocalSub    bool
	// InplaceDir / InplaceSourceIsDir are set by executeStoragePlan for inplace mode (real source location).
	InplaceDir         string
	InplaceSourceIsDir bool
	supersededSubIDs   map[string]struct{}
}

func (p *resourcePlan) markSupersededSub(id string) {
	if p == nil || id == "" {
		return
	}
	if p.supersededSubIDs == nil {
		p.supersededSubIDs = make(map[string]struct{})
	}
	p.supersededSubIDs[id] = struct{}{}
}

func (p *resourcePlan) isSupersededSub(id string) bool {
	if p == nil || p.supersededSubIDs == nil {
		return false
	}
	_, ok := p.supersededSubIDs[id]
	return ok
}

func sumMovedVideoFileSize(moves []fileMovePlan) int64 {
	if len(moves) == 0 {
		return 0
	}
	var total int64
	hasVideo := false
	for _, m := range moves {
		if cleaner.IsVideo(m.Source.Name) {
			total += m.Source.Size
			hasVideo = true
		}
	}
	if !hasVideo {
		return moves[0].Source.Size
	}
	return total
}

type scrapedPayload struct {
	Movie      *metadata.Movie            `json:"movie,omitempty"`
	Candidates []metadata.SearchCandidate `json:"candidates,omitempty"`
}

type planOptions struct {
	Article               *articleSource
	OverrideType          string // "", "jav", "cn", or any configured category ID
	OverrideNumber        string
	OverrideTitle         string
	OverrideTargetDir     string
	OverrideTargetDirMode string
	LiveScrape            bool
	ExistingMovie  *metadata.Movie
	ExistingCands  []metadata.SearchCandidate
	ScraperEngine  *scraper.Engine
	Providers      []string
	LockedFields   []string
	ScrapeURL      string
	AllowAI        bool
	Aliases        []cleaner.TitleAlias
	TrackAliasHits bool
	IncrementHit   func(pattern string)
	SourceParentID   string
	SourceDirPath    string
	FileRelDirs      map[string]string
	GroupFolderTitle string
	CleanMatcher     *cleanTargetMatcher
}

type keptVideo struct {
	entry storage.Entry
	part  int
}

type subEntry struct {
	entry storage.Entry
	info  jav.SubtitleInfo
	part  int
}

func buildResourcePlan(
	ctx context.Context,
	entry storage.Entry,
	files []storage.Entry,
	routeHint string,
	cfg config.AppConfig,
	scraperEng *scraper.Engine,
	advisor *ai.Advisor,
	opts planOptions,
) (*resourcePlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, &storage.StopRunError{Message: "任务已取消", Err: err}
	}

	minBytes := int64(cfg.Engine.MinVideoMB) * 1024 * 1024
	if minBytes < 0 {
		minBytes = 0
	}

	qualifyingVideos := make([]storage.Entry, 0, len(files))
	for _, f := range files {
		if !f.IsDir && cleaner.IsVideo(f.Name) && f.Size >= minBytes {
			qualifyingVideos = append(qualifyingVideos, f)
		}
	}
	sort.SliceStable(qualifyingVideos, func(i, j int) bool {
		if qualifyingVideos[i].Size != qualifyingVideos[j].Size {
			return qualifyingVideos[i].Size > qualifyingVideos[j].Size
		}
		return qualifyingVideos[i].Name < qualifyingVideos[j].Name
	})

	effectiveRelDirs := effectiveFileRelDirs(entry, files, opts.FileRelDirs)
	plan := &resourcePlan{
		SourceParentID: opts.SourceParentID,
	}
	if len(qualifyingVideos) == 0 {
		plan.NoVideo = true
		if opts.Article != nil {
			return plan, nil
		}
		clf := ClassifyEntryWithRelDirs(ctx, entry.Name, files, effectiveRelDirs, routeHint, opts.OverrideType, cfg, advisor, false)
		clf.ParsedJAV.CustomSuffixes = jav.MatchCustomSuffixes(cfg.Jav.CustomSuffixTokens, entry.Name)
		plan.Parsed = clf.ParsedJAV
		plan.Number = clf.ParsedJAV.Number
		plan.Suffix = jav.BuildSuffix(clf.ParsedJAV, cfg.Jav)
		plan.MediaType = clf.CategoryID
		modeCatID := firstNonEmpty(clf.CategoryID, strings.TrimSpace(opts.OverrideType))
		if modeCatID == "" && routeHint != "" && routeHint != "mixed" {
			modeCatID = routeHint
		}
		if modeCatID != "" {
			cat, ok := cfg.CategoryByID(modeCatID)
			if !ok {
				cat = synthesizeFallbackCategory(modeCatID, cfg)
			}
			plan.OrganizeMode = strings.ToLower(strings.TrimSpace(cat.OrganizeMode))
			if plan.OrganizeMode == "" {
				plan.OrganizeMode = config.OrganizeModeMove
			}
		}
		// Unclassified entries (modeCatID == "") keep OrganizeMode empty: never default to a destructive mode.
		return plan, nil
	}

	var clf ClassificationResult
	if opts.Article != nil {
		clf, plan.Reason = classifyArticle(*opts.Article, entry.Name, qualifyingVideos, cfg)
		// Article requires independent evidence for routing and number lookup.
		opts.AllowAI = false
	} else {
		clf = ClassifyEntryWithRelDirs(ctx, entry.Name, qualifyingVideos, effectiveRelDirs, routeHint, opts.OverrideType, cfg, advisor, opts.AllowAI)
	}
	if clf.AiUsed {
		plan.AiUsed = true
	}
	plan.Parsed = clf.ParsedJAV

	if clf.Ambiguous || strings.TrimSpace(clf.CategoryID) == "" {
		plan.MediaType = ""
		plan.NeedsReview = true
		if opts.Article != nil {
			plan.Number = clf.ParsedJAV.Number
		} else {
			plan.Reason = "混合收件箱未能自动识别分类，请手动选择目标分类"
		}
		plan.FileSize = qualifyingVideos[0].Size
		plan.Quality = cleaner.ParseQualityFromNames(qualifyingVideos[0].Name, entry.Name)
		return plan, nil
	}

	cat, ok := cfg.CategoryByID(clf.CategoryID)
	if !ok {
		cat = synthesizeFallbackCategory(clf.CategoryID, cfg)
	}

	if opts.Article != nil {
		if reason := articlePlanRisk(cat, cfg, files, qualifyingVideos); reason != "" {
			plan.NeedsReview, plan.Reason, plan.Number = true, reason, clf.ParsedJAV.Number
			return plan, nil
		}
	}
	var err error
	plan.OrganizeMode = strings.ToLower(strings.TrimSpace(cat.OrganizeMode))
	if plan.OrganizeMode == "" {
		plan.OrganizeMode = config.OrganizeModeMove
	}
	if opts.ScraperEngine == nil {
		opts.ScraperEngine = scraperEng
	}
	switch strings.ToLower(strings.TrimSpace(cat.Pipeline)) {
	case config.PipelineScrape:
		if strings.EqualFold(strings.TrimSpace(cat.Scraper), config.ScraperTPDB) && len(cat.ScraperProviders) == 0 && strings.TrimSpace(opts.ScrapeURL) == "" {
			plan, err = buildTPDBPlan(ctx, entry, files, qualifyingVideos, cfg, cat, advisor, opts, plan)
		} else {
			plan, err = buildScraperPlan(ctx, entry, files, qualifyingVideos, clf.ParsedJAV, cfg, cat, scraperEng, advisor, opts, plan)
		}
	case config.PipelineArchive:
		plan, err = buildArchivePlan(ctx, entry, files, qualifyingVideos, cfg, cat, opts, plan)
	default:
		plan, err = buildCleanPlan(ctx, entry, files, qualifyingVideos, cfg, cat, advisor, opts, plan)
	}
	if err == nil && opts.Article != nil {
		checkArticlePlan(plan, cat, entry.Name, qualifyingVideos, minBytes)
	}
	return plan, err
}

func synthesizeFallbackCategory(id string, cfg config.AppConfig) config.CategoryConfig {
	normID := strings.ToLower(strings.TrimSpace(id))
	switch normID {
	case mediaTypeJAV:
		return config.CategoryConfig{
			ID:           mediaTypeJAV,
			Name:         "日区",
			Enabled:      true,
			Pipeline:     config.PipelineScrape,
			Scraper:      config.ScraperBuiltin,
			InboxDir:     cfg.JavInbox,
			LibraryDir:   cfg.JavLibrary,
			DirTemplate:  cfg.Jav.DirTemplate,
			FileTemplate: cfg.Jav.FileTemplate,
		}
	case mediaTypeCN:
		return config.CategoryConfig{
			ID:         mediaTypeCN,
			Name:       "国产",
			Enabled:    true,
			Pipeline:   config.PipelineClean,
			Scraper:    config.ScraperNone,
			InboxDir:   cfg.CnInbox,
			LibraryDir: cfg.CnLibrary,
		}
	default:
		return config.CategoryConfig{
			ID:       normID,
			Name:     normID,
			Enabled:  true,
			Pipeline: config.PipelineClean,
			Scraper:  config.ScraperNone,
		}
	}
}

func categoryLibraryDirFallback(cfg config.AppConfig, cat config.CategoryConfig) string {
	if lib := strings.TrimSpace(cat.LibraryDir); lib != "" {
		return lib
	}
	if lib := strings.TrimSpace(cfg.CategoryLibraryDir(cat.ID)); lib != "" {
		return lib
	}
	switch strings.ToLower(strings.TrimSpace(cat.ID)) {
	case mediaTypeJAV:
		return strings.TrimSpace(cfg.JavLibrary)
	case mediaTypeCN:
		return strings.TrimSpace(cfg.CnLibrary)
	default:
		return ""
	}
}

func effectiveKeepSubtitles(cfg config.AppConfig, cat config.CategoryConfig) bool {
	if cat.SubtitleEnabled != nil {
		return *cat.SubtitleEnabled
	}
	if !cfg.Jav.KeepSubtitles {
		return false
	}
	if cfg.Subtitle.Enabled {
		return cfg.Subtitle.MatchLocal
	}
	// Preserve legacy behavior when SubtitleConfig is zero-initialized in raw test structs.
	return len(cfg.Subtitle.OnlineProviders) == 0 && len(cfg.Subtitle.PreferredLangs) == 0
}

func selectKeptVideosAndSubs(
	files []storage.Entry,
	qualifyingVideos []storage.Entry,
	cfg config.AppConfig,
	cat config.CategoryConfig,
) ([]keptVideo, map[string]struct{}, []subEntry) {
	javCfg := cfg.Jav
	videoNames := make([]string, len(qualifyingVideos))
	for i, v := range qualifyingVideos {
		videoNames[i] = v.Name
	}
	partMap := jav.DetectFolderParts(videoNames)

	var keptVideos []keptVideo
	if javCfg.KeepMultiParts && len(partMap) >= 2 {
		byPart := make(map[int]storage.Entry)
		var partOrder []int
		for _, v := range qualifyingVideos {
			p := partMap[v.Name]
			if p <= 0 {
				continue
			}
			if _, exists := byPart[p]; !exists {
				byPart[p] = v
				partOrder = append(partOrder, p)
			}
		}
		sort.Ints(partOrder)
		for _, p := range partOrder {
			keptVideos = append(keptVideos, keptVideo{entry: byPart[p], part: p})
		}
	}
	if len(keptVideos) == 0 {
		p := 0
		if javCfg.KeepMultiParts {
			p = partMap[qualifyingVideos[0].Name]
			if p == 0 {
				p = jav.ParseName(qualifyingVideos[0].Name).Part
			}
		}
		keptVideos = []keptVideo{{entry: qualifyingVideos[0], part: p}}
	}

	keptVideoIDs := make(map[string]struct{}, len(keptVideos))
	keptVideoNames := make([]string, len(keptVideos))
	for i, kv := range keptVideos {
		keptVideoIDs[kv.entry.ID] = struct{}{}
		keptVideoNames[i] = kv.entry.Name
	}

	var subs []subEntry
	if effectiveKeepSubtitles(cfg, cat) {
		allNames := make([]string, 0, len(keptVideos)+len(files))
		allNames = append(allNames, keptVideoNames...)
		var rawSubNames []string
		for _, f := range files {
			if !f.IsDir && jav.ParseSubtitle(f.Name).IsSub {
				allNames = append(allNames, f.Name)
				rawSubNames = append(rawSubNames, f.Name)
			}
		}
		folderParts := jav.DetectFolderParts(allNames)
		subPairings := subtitle.Match(keptVideoNames, rawSubNames)
		bestPartBySub := make(map[string]int, len(subPairings))
		bestLangBySub := make(map[string]string, len(subPairings))
		for _, p := range subPairings {
			if _, ok := bestPartBySub[p.Subtitle]; !ok {
				bestPartBySub[p.Subtitle] = p.Part
				bestLangBySub[p.Subtitle] = p.Lang
			}
		}
		for _, f := range files {
			if f.IsDir {
				continue
			}
			si := jav.ParseSubtitle(f.Name)
			if !si.IsSub {
				continue
			}
			p := si.Part
			if p == 0 {
				p = folderParts[f.Name]
			}
			if p == 0 {
				if mp, ok := bestPartBySub[f.Name]; ok && mp > 0 {
					p = mp
				}
			}
			if si.LangSuffix == "" {
				if lang := bestLangBySub[f.Name]; lang != "" {
					if normTag := jav.ParseSubtitle("x." + lang + ".srt").LangSuffix; normTag != "" {
						si.LangSuffix = normTag
					}
				}
			}
			subs = append(subs, subEntry{entry: f, info: si, part: p})
		}
	}

	return keptVideos, keptVideoIDs, subs
}

var promotionalAdKeywords = []string{
	"最新网址", "最新網址", "最新位址", "最新地址", "最新域名",
	"地址发布", "地址發佈", "地址获取", "地址獲取", "位址获取", "位址獲取",
	"网址发布", "網址發佈", "永久地址", "永久域名", "回家地址",
	"防迷路", "收藏不迷路", "回家不迷路", "防失联", "防失聯",
	"发布页", "發佈頁", "导航页", "導航頁", "福利导航", "福利導航",
	"社区最新", "社區最新", "最新情报", "最新情報", "论坛最新", "論壇最新", "社区公告", "社區公告",
	"聚合全网", "聚合全網",
	"信誉保证", "信譽保證", "信誉老台", "信譽老台", "信誉平台", "信譽平台", "服务全球", "服務全球", "全球信誉", "全球信譽",
	"澳门赌场", "澳門賭場", "澳门新葡京", "澳門新葡京", "威尼斯人", "开云体育", "開雲體育", "体育投注", "體育投注",
	"美女荷官", "在线发牌", "在線發牌", "真人荷官", "真人视讯", "真人視訊", "棋牌游戏", "棋牌遊戲",
	"色情直播", "裸聊直播", "h直播",
	"同城约炮", "同城約炮", "免费看片", "免費看片", "手机看片", "手機看片", "永久免费", "永久免費",
	"扫码下载", "掃碼下載", "扫码进群", "掃碼進群", "下载app", "下載app", "官方app",
	"联系客服", "聯繫客服", "招代理", "充值送", "首存送", "注册送", "註冊送", "提现秒到", "提現秒到", "免费试玩", "免費試玩",
	"电报群", "電報群", "telegram群", "tg群", "tg频道", "tg頻道",
	"宣传视频", "宣傳視頻", "广告视频", "廣告視頻",
}

func parseCJKPartSuffix(stem string) (base string, order int, ok bool) {
	trimmed := strings.TrimSpace(stem)
	if trimmed == "" {
		return "", 0, false
	}
	suffixOrder := func(token string) (int, bool) {
		switch token {
		case "上集", "上部", "上辑", "上篇", "前篇", "前集":
			return 1, true
		case "中集", "中部", "中辑", "中篇":
			return 2, true
		case "下集", "下部", "下辑", "下篇", "后篇", "后集":
			return 3, true
		case "上":
			return 1, true
		case "中":
			return 2, true
		case "下":
			return 3, true
		default:
			return 0, false
		}
	}
	// Bracketed trailing part tag, e.g. "JJ(上)", "JJ（下）", "JJ[中]", "JJ【上集】".
	bracketPairs := [][2]string{{"(", ")"}, {"（", "）"}, {"[", "]"}, {"【", "】"}}
	for _, bp := range bracketPairs {
		if strings.HasSuffix(trimmed, bp[1]) {
			openIdx := strings.LastIndex(trimmed, bp[0])
			if openIdx > 0 {
				inner := strings.TrimSpace(trimmed[openIdx+len(bp[0]) : len(trimmed)-len(bp[1])])
				if ord, matched := suffixOrder(inner); matched {
					prefix := strings.TrimRight(trimmed[:openIdx], "-_ .")
					if prefix != "" {
						return prefix, ord, true
					}
				}
			}
		}
	}
	// Multi-char CJK part suffixes (allowed with or without separator).
	for _, cand := range []struct {
		suffix string
		order  int
	}{
		{"上集", 1}, {"上部", 1}, {"上辑", 1}, {"上篇", 1}, {"前篇", 1}, {"前集", 1},
		{"中集", 2}, {"中部", 2}, {"中辑", 2}, {"中篇", 2},
		{"下集", 3}, {"下部", 3}, {"下辑", 3}, {"下篇", 3}, {"后篇", 3}, {"后集", 3},
	} {
		if strings.HasSuffix(trimmed, cand.suffix) {
			prefix := strings.TrimRight(trimmed[:len(trimmed)-len(cand.suffix)], "-_ .")
			if prefix != "" {
				return prefix, cand.order, true
			}
		}
	}
	// Single-char 上/中/下 requires a preceding separator so ordinary words like "爱上" are unaffected.
	for _, cand := range []struct {
		suffix string
		order  int
	}{
		{"上", 1}, {"中", 2}, {"下", 3},
	} {
		if strings.HasSuffix(trimmed, cand.suffix) {
			rawPrefix := trimmed[:len(trimmed)-len(cand.suffix)]
			prefix := strings.TrimRight(rawPrefix, "-_ .")
			if prefix != "" && len(prefix) < len(rawPrefix) {
				return prefix, cand.order, true
			}
		}
	}
	return trimmed, 0, false
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func naturalCompareStrings(a, b string) int {
	la := strings.ToLower(a)
	lb := strings.ToLower(b)
	ia, ib := 0, 0
	tieBreak := 0
	for ia < len(la) && ib < len(lb) {
		if isASCIIDigit(la[ia]) && isASCIIDigit(lb[ib]) {
			ea := ia
			for ea < len(la) && isASCIIDigit(la[ea]) {
				ea++
			}
			eb := ib
			for eb < len(lb) && isASCIIDigit(lb[eb]) {
				eb++
			}
			sa, sb := ia, ib
			for sa < ea && la[sa] == '0' {
				sa++
			}
			for sb < eb && lb[sb] == '0' {
				sb++
			}
			sigLenA, sigLenB := ea-sa, eb-sb
			if sigLenA != sigLenB {
				if sigLenA < sigLenB {
					return -1
				}
				return 1
			}
			for k := 0; k < sigLenA; k++ {
				if la[sa+k] != lb[sb+k] {
					if la[sa+k] < lb[sb+k] {
						return -1
					}
					return 1
				}
			}
			if tieBreak == 0 && (ea-ia) != (eb-ib) {
				if (ea - ia) < (eb - ib) {
					tieBreak = -1
				} else {
					tieBreak = 1
				}
			}
			ia, ib = ea, eb
			continue
		}
		if la[ia] != lb[ib] {
			if la[ia] < lb[ib] {
				return -1
			}
			return 1
		}
		ia++
		ib++
	}
	if ia < len(la) {
		return 1
	}
	if ib < len(lb) {
		return -1
	}
	return tieBreak
}

func naturalNameLess(a, b string) bool {
	stemA := strings.TrimSuffix(a, filepathExtLower(a))
	stemB := strings.TrimSuffix(b, filepathExtLower(b))
	baseA, ordA, okA := parseCJKPartSuffix(stemA)
	baseB, ordB, okB := parseCJKPartSuffix(stemB)
	if cmp := naturalCompareStrings(baseA, baseB); cmp != 0 {
		return cmp < 0
	}
	if okA != okB {
		return !okA
	}
	if okA && ordA != ordB {
		return ordA < ordB
	}
	if cmp := naturalCompareStrings(stemA, stemB); cmp != 0 {
		return cmp < 0
	}
	if cmp := naturalCompareStrings(a, b); cmp != 0 {
		return cmp < 0
	}
	return a < b
}

func serialInfoMatchKey(si cleaner.SerialInfo) string {
	if !si.IsSerial {
		return ""
	}
	if si.CustomLabel {
		return "lbl:" + strings.ToLower(strings.TrimSpace(si.Label))
	}
	return fmt.Sprintf("ord:%d", si.Order)
}

// IsPromotionalAdName reports whether name matches known promotional/ad file keywords
// (ignoring whitespace, case, and full-width/half-width variants).
func IsPromotionalAdName(name string) bool {
	ext := filepathExtLower(name)
	stem := strings.TrimSuffix(name, ext)
	normalized := strings.ToLower(norm.NFKC.String(stem))
	var compact strings.Builder
	compact.Grow(len(normalized))
	for _, r := range normalized {
		if unicode.IsSpace(r) {
			continue
		}
		compact.WriteRune(r)
	}
	s := compact.String()
	if s == "" {
		return false
	}
	for _, kw := range promotionalAdKeywords {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

func isKnownJunkFile(f storage.Entry, minBytes int64) bool {
	if f.IsDir {
		return false
	}
	if isAlwaysProtectedFile(f.Name) {
		return false
	}
	base := strings.ToLower(strings.TrimSpace(f.Name))
	switch base {
	case "thumbs.db", ".ds_store", "desktop.ini":
		return true
	}
	switch filepathExtLower(f.Name) {
	case ".url", ".html", ".htm", ".mht", ".torrent", ".lnk", ".chm", ".apk":
		return true
	case ".txt":
		return IsPromotionalAdName(f.Name)
	}
	if minBytes > 0 && cleaner.IsVideo(f.Name) && f.Size < minBytes {
		return true
	}
	return false
}

func isAlwaysProtectedFile(name string) bool {
	ext := filepathExtLower(name)
	switch ext {
	case ".strm", ".nfo", ".zip", ".rar", ".7z", ".tar", ".gz", ".tgz", ".bz2", ".xz", ".iso", ".cab":
		return true
	}
	if jav.ParseSubtitle(name).IsSub || subtitle.ParseSubtitleFile(name).IsSubtitle {
		return true
	}
	return false
}

func isDestructiveOrganizeMode(mode string) bool {
	m := strings.ToLower(strings.TrimSpace(mode))
	return m == "" || m == config.OrganizeModeMove || m == config.OrganizeModeReorganize
}

func classifyNonKeptFiles(
	plan *resourcePlan,
	files []storage.Entry,
	keptIDs map[string]struct{},
	minBytes int64,
	protectUnknown bool,
	isArticle bool,
	allowExtraVideoAsJunk bool,
	cleanBelowMinSize bool,
) {
	for _, f := range files {
		if f.IsDir {
			continue
		}
		if _, ok := keptIDs[f.ID]; ok {
			continue
		}
		isSub := jav.ParseSubtitle(f.Name).IsSub || subtitle.ParseSubtitleFile(f.Name).IsSubtitle
		if cleanBelowMinSize && minBytes > 0 && f.Size < minBytes && filepathExtLower(f.Name) != ".strm" && !isSub {
			plan.Junk = append(plan.Junk, f)
			continue
		}
		if isArticle {
			if isAlwaysProtectedFile(f.Name) {
				plan.ProtectedFiles = append(plan.ProtectedFiles, f)
				continue
			}
			if isKnownJunkFile(f, minBytes) {
				plan.Junk = append(plan.Junk, f)
				continue
			}
			if !protectUnknown && (!cleaner.IsVideo(f.Name) || f.Size < minBytes) {
				plan.Junk = append(plan.Junk, f)
				continue
			}
			plan.ProtectedFiles = append(plan.ProtectedFiles, f)
			continue
		}
		if !protectUnknown {
			// Never silently treat a qualifying (>= minBytes) video as junk and delete it.
			if cleaner.IsVideo(f.Name) && f.Size >= minBytes && !allowExtraVideoAsJunk {
				plan.ProtectedFiles = append(plan.ProtectedFiles, f)
				plan.NeedsReview = true
				if plan.Reason == "" {
					plan.Reason = "目录包含多部视频或未归类影片文件，请拆分或人工核对"
				}
				continue
			}
			plan.Junk = append(plan.Junk, f)
			continue
		}
		if isKnownJunkFile(f, minBytes) || (allowExtraVideoAsJunk && cleaner.IsVideo(f.Name)) {
			plan.Junk = append(plan.Junk, f)
			continue
		}
		plan.ProtectedFiles = append(plan.ProtectedFiles, f)
		if (cleaner.IsVideo(f.Name) && f.Size >= minBytes) || jav.ParseSubtitle(f.Name).IsSub {
			plan.NeedsReview = true
			if plan.Reason == "" {
				if cleaner.IsVideo(f.Name) {
					plan.Reason = "目录包含多部视频或未归类影片文件，请拆分或人工核对"
				} else {
					plan.Reason = "目录存在未配对字幕文件，请核对后整理"
				}
			}
		}
	}
}

func appendSubtitlesAndCollectJunk(
	plan *resourcePlan,
	entryName string,
	files []storage.Entry,
	keptVideoIDs map[string]struct{},
	keptVideoCount int,
	subs []subEntry,
	usedTargetNames map[string]struct{},
	firstVideoStem string,
	videoStemsByPart map[int]string,
	minBytes int64,
	protectUnknown bool,
	isArticle bool,
) {
	keptSubIDs := make(map[string]struct{}, len(subs))
	supersededSubIDs := make(map[string]struct{})
	// Sort subtitles largest-first so collisions keep the richer subtitle file.
	sort.SliceStable(subs, func(i, j int) bool {
		if subs[i].entry.Size != subs[j].entry.Size {
			return subs[i].entry.Size > subs[j].entry.Size
		}
		return subs[i].entry.Name < subs[j].entry.Name
	})
	for _, s := range subs {
		stem := firstVideoStem
		if keptVideoCount > 1 && s.part > 0 {
			if matchedStem, ok := videoStemsByPart[s.part]; ok {
				stem = matchedStem
			} else {
				continue
			}
		}
		if stem == "" {
			continue
		}
		ext := filepathExtLower(s.entry.Name)
		subName := jav.RenderSubtitleName(stem, s.info, ext)
		if _, exists := usedTargetNames[strings.ToLower(subName)]; exists {
			supersededSubIDs[s.entry.ID] = struct{}{}
			plan.Junk = append(plan.Junk, s.entry)
			plan.markSupersededSub(s.entry.ID)
			continue
		}
		usedTargetNames[strings.ToLower(subName)] = struct{}{}
		keptSubIDs[s.entry.ID] = struct{}{}
		plan.Moves = append(plan.Moves, fileMovePlan{
			Source:     s.entry,
			TargetName: subName,
		})
	}
	plan.HasLocalSub = len(keptSubIDs) > 0

	keptAll := make(map[string]struct{}, len(keptVideoIDs)+len(keptSubIDs)+len(supersededSubIDs))
	for id := range keptVideoIDs {
		keptAll[id] = struct{}{}
	}
	for id := range keptSubIDs {
		keptAll[id] = struct{}{}
	}
	for id := range supersededSubIDs {
		keptAll[id] = struct{}{}
	}
	classifyNonKeptFiles(plan, files, keptAll, minBytes, protectUnknown, isArticle, false, false)

	if len(plan.Moves) > 0 {
		plan.FileSize = sumMovedVideoFileSize(plan.Moves)
		plan.Quality = cleaner.ParseQualityFromNames(plan.Moves[0].Source.Name, entryName)
	}
}

func shouldTranslateCleanCategory(cfg config.AppConfig, cat config.CategoryConfig) bool {
	if !cfg.Translator.Enabled {
		return false
	}
	if cat.TranslateTitle != nil {
		return *cat.TranslateTitle
	}
	return cfg.Translator.TranslateTitle
}

func isJAVScrapeCategory(cat config.CategoryConfig) bool {
	return strings.EqualFold(strings.TrimSpace(cat.ID), mediaTypeJAV) ||
		strings.EqualFold(strings.TrimSpace(cat.MatchRules.Builtin), config.MatchBuiltinJav)
}

func supportsFreeTextScrape(cat config.CategoryConfig, opts planOptions) bool {
	if strings.EqualFold(strings.TrimSpace(cat.Scraper), config.ScraperTPDB) ||
		strings.EqualFold(strings.TrimSpace(cat.Scraper), config.ScraperStashDB) {
		return true
	}
	return !isJAVScrapeCategory(cat) && len(effectiveScraperProviders(cat, opts)) > 0
}

func isUnidentifiedNumberScrape(cat config.CategoryConfig, number string, movie *metadata.Movie) bool {
	if !strings.EqualFold(strings.TrimSpace(cat.Pipeline), config.PipelineScrape) {
		return false
	}
	if supportsFreeTextScrape(cat, planOptions{}) {
		return false
	}
	return strings.TrimSpace(number) == "" && movie == nil
}

// translateCleanTitle strips ad/noise tokens while preserving the original script, then translates
// foreign titles via the configured Translator. Already-Chinese titles are skipped with zero API calls.
func translateCleanTitle(
	ctx context.Context,
	cfg config.AppConfig,
	cat config.CategoryConfig,
	titleSrc string,
	maxLen int,
	aliases []cleaner.TitleAlias,
) (translated string, originalClean string, didTranslate bool, err error) {
	if !shouldTranslateCleanCategory(cfg, cat) || strings.TrimSpace(titleSrc) == "" {
		return "", "", false, nil
	}
	rawWords := cfg.Words
	rawWords.NormalizeSimplified = false
	cleanLimit := max(maxLen*2, 160)
	originalClean = sanitizeCNTitle(cleanCNTitleWithAliases(titleSrc, cleanLimit, rawWords, aliases, false, nil), cleanLimit)
	if originalClean == "" {
		return "", "", false, nil
	}
	trCfg := cfg
	if cat.TranslateTitle != nil && *cat.TranslateTitle {
		trCfg.Translator.TranslateTitle = true
	}
	tr := buildTranslatorFromConfig(trCfg)
	if tr == nil || !tr.Enabled() {
		return "", originalClean, false, nil
	}
	out, trErr := tr.TranslateTitle(ctx, originalClean, nil)
	if trErr != nil {
		if ctx.Err() != nil {
			return "", originalClean, false, &storage.StopRunError{Message: "任务已取消", Err: ctx.Err()}
		}
		return "", originalClean, false, trErr
	}
	out = strings.TrimSpace(out)
	if out == "" || out == originalClean {
		return "", originalClean, false, nil
	}
	sanitized := sanitizeCNTitle(out, maxLen)
	if sanitized == "" {
		return "", originalClean, false, nil
	}
	return sanitized, originalClean, true, nil
}

func effectiveScraperProviders(cat config.CategoryConfig, opts planOptions) []string {
	if len(opts.Providers) > 0 {
		return opts.Providers
	}
	if len(cat.ScraperProviders) > 0 {
		return cat.ScraperProviders
	}
	if strings.EqualFold(strings.TrimSpace(cat.Scraper), config.ScraperStashDB) {
		return []string{"STASHDB"}
	}
	return nil
}

func buildScraperPlan(
	ctx context.Context,
	entry storage.Entry,
	files []storage.Entry,
	qualifyingVideos []storage.Entry,
	parsed jav.ParseResult,
	cfg config.AppConfig,
	cat config.CategoryConfig,
	scraperEng *scraper.Engine,
	advisor *ai.Advisor,
	opts planOptions,
	plan *resourcePlan,
) (*resourcePlan, error) {
	plan.MediaType = cat.ID
	keptVideos, keptVideoIDs, subs := selectKeptVideosAndSubs(files, qualifyingVideos, cfg, cat)

	// Merge flags across entry name and kept videos so folder/file tags combine cleanly.
	entryParsed := jav.ParseName(entry.Name)
	if entryParsed.HasChineseSub {
		parsed.HasChineseSub = true
	}
	if entryParsed.IsUncensored {
		parsed.IsUncensored = true
	}
	parsed.ResolutionTag = jav.MergeResolutionTag(parsed.ResolutionTag, entryParsed.ResolutionTag)
	customMatchInputs := make([]string, 0, 1+len(keptVideos))
	customMatchInputs = append(customMatchInputs, entry.Name)
	for _, kv := range keptVideos {
		customMatchInputs = append(customMatchInputs, kv.entry.Name)
		vp := jav.ParseName(kv.entry.Name)
		if vp.HasChineseSub && !(kv.part == 3 && vp.Part == 0) {
			parsed.HasChineseSub = true
		}
		if vp.IsUncensored {
			parsed.IsUncensored = true
		}
		parsed.ResolutionTag = jav.MergeResolutionTag(parsed.ResolutionTag, vp.ResolutionTag)
		if parsed.Number == "" && vp.IsJAV && vp.Number != "" {
			parsed.IsJAV = true
			parsed.Number = vp.Number
			parsed.Confidence = vp.Confidence
		}
	}
	parsed.CustomSuffixes = jav.MatchCustomSuffixes(cfg.Jav.CustomSuffixTokens, customMatchInputs...)

	explicitOverrideRes := false
	number := strings.TrimSpace(opts.OverrideNumber)
	if number != "" {
		rawOverride := number
		if np := jav.ParseName(rawOverride); np.IsJAV && np.Number != "" {
			number = np.Number
			if np.HasChineseSub {
				parsed.HasChineseSub = true
			}
			if np.IsUncensored {
				parsed.IsUncensored = true
			}
			expRes, expCustom := jav.ExtractExplicitOverrideSuffixes(rawOverride)
			if expRes != "" {
				parsed.ResolutionTag = expRes
				explicitOverrideRes = true
			}
			if len(expCustom) > 0 {
				parsed.CustomSuffixes = mergeUniqueStringsCI(parsed.CustomSuffixes, expCustom)
			}
		} else {
			number = strings.ToUpper(rawOverride)
		}
		parsed.IsJAV = true
		parsed.Number = number
	} else {
		number = parsed.Number
	}

	freeTextScrape := supportsFreeTextScrape(cat, opts)
	maxLen := cfg.Jav.MaxTitleLen
	if maxLen <= 0 {
		maxLen = 60
	}
	overrideTitle := sanitizeCNTitle(opts.OverrideTitle, maxLen)

	var fallbackTitle string
	if freeTextScrape {
		fallbackTitle = overrideTitle
		if fallbackTitle == "" {
			titleSrc := entry.Name
			if entry.IsDir && len(keptVideos) > 0 {
				titleSrc = cleaner.ChooseTitleSource(entry.Name, keptVideos[0].entry.Name)
			}
			fallbackTitle = sanitizeCNTitle(cleanCNTitleWithAliases(titleSrc, maxLen, cfg.Words, opts.Aliases, opts.TrackAliasHits, opts.IncrementHit), maxLen)
			if fallbackTitle == "" && len(keptVideos) > 0 {
				fallbackTitle = sanitizeCNTitle(strings.TrimSuffix(keptVideos[0].entry.Name, filepathExtLower(keptVideos[0].entry.Name)), maxLen)
			}
			if fallbackTitle == "" {
				fallbackTitle = sanitizeCNTitle(strings.TrimSuffix(entry.Name, filepathExtLower(entry.Name)), maxLen)
			}
		}
	}

	if number == "" && !freeTextScrape && opts.AllowAI && opts.ExistingMovie == nil && advisor != nil && advisor.AssistJavEnabled() {
		guessNames := collectGuessNames(entry.Name, qualifyingVideos)
		if guessed, err := advisor.GuessJavNumber(ctx, guessNames); err == nil && strings.TrimSpace(guessed) != "" {
			plan.AiUsed = true
			gp := jav.ParseName(guessed)
			if gp.IsJAV && gp.Number != "" {
				number = gp.Number
				parsed = gp
			} else {
				number = strings.ToUpper(strings.TrimSpace(guessed))
				parsed = jav.ParseResult{
					IsJAV:      true,
					Number:     number,
					Confidence: "low",
				}
			}
		}
	}

	suffixCfg := cfg.Jav
	if explicitOverrideRes {
		suffixCfg.KeepResolutionSuffix = true
	}
	suffix := jav.BuildSuffix(parsed, suffixCfg)
	plan.Parsed = parsed
	plan.Number = number
	plan.Suffix = suffix

	// Resolve multi-source metadata via scraper.Engine.
	plan.Candidates = opts.ExistingCands
	if opts.ExistingMovie != nil {
		m := *opts.ExistingMovie
		plan.Movie = &m
		if number == "" && strings.TrimSpace(m.Number) != "" {
			number = strings.TrimSpace(m.Number)
			plan.Number = number
		}
	} else if opts.LiveScrape && cfg.Scraper.Enabled && scraperEng != nil && (number != "" || strings.TrimSpace(opts.ScrapeURL) != "" || freeTextScrape) {
		scOpts := scraper.ScrapeOptions{
			Providers:    effectiveScraperProviders(cat, opts),
			Force:        strings.EqualFold(cat.Scraper, config.ScraperStashDB) || len(opts.Providers) > 0 || freeTextScrape,
			Dir:          opts.SourceDirPath,
			Existing:     opts.ExistingMovie,
			LockedFields: opts.LockedFields,
		}
		var (
			res *metadata.ScrapeResult
			err error
		)
		switch {
		case strings.TrimSpace(opts.ScrapeURL) != "":
			scOpts.NoCache = true
			res, err = scraperEng.ScrapeURL(ctx, opts.ScrapeURL, &scOpts)
		case number != "":
			res, err = scraperEng.ScrapeByNumber(ctx, number, &scOpts)
		default:
			cleanQuery := entry.Name
			if strings.EqualFold(strings.TrimSpace(cat.Scraper), config.ScraperStashDB) {
				if overrideTitle != "" {
					cleanQuery = overrideTitle
				} else if entry.IsDir && cleaner.IsGenericDirName(entry.Name) && len(keptVideos) > 0 {
					cleanQuery = keptVideos[0].entry.Name
				}
			} else if fallbackTitle != "" {
				cleanQuery = fallbackTitle
			}
			res, err = scraperEng.ScrapeFilename(ctx, cleanQuery, &scOpts)
		}
		if res != nil {
			plan.Traces = res.Traces
			plan.Warnings = res.Warnings
			plan.Candidates = res.Candidates
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, &storage.StopRunError{Message: "任务已取消", Err: ctx.Err()}
			}
			plan.ScrapeErr = err.Error()
		} else if res != nil {
			m := res.Movie
			plan.Movie = &m
			if number == "" && strings.TrimSpace(m.Number) != "" {
				number = strings.TrimSpace(m.Number)
				plan.Number = number
			}
			if res.Conflict {
				plan.Conflict = true
				plan.NeedsReview = true
				plan.Reason = firstNonEmpty(res.ConflictReason, "刮削候选存在冲突，请人工核对")
			}
		}
	} else if !freeTextScrape && number == "" {
		plan.ScrapeErr = "未识别出日区番号"
	} else if !cfg.Scraper.Enabled {
		plan.ScrapeErr = "刮削引擎已禁用"
	}

	if !freeTextScrape && isUnidentifiedNumberScrape(cat, number, plan.Movie) {
		plan.NeedsReview = true
		if strings.TrimSpace(plan.ScrapeErr) == "" {
			plan.ScrapeErr = "未识别出日区番号"
		}
		if strings.TrimSpace(plan.Reason) == "" {
			plan.Reason = "未识别出日区番号，请补充番号或切换至清洗分类（如日区素人）"
		}
		plan.RelDir = ""
		plan.TargetDir = ""
		for _, kv := range keptVideos {
			plan.FileSize += kv.entry.Size
		}
		if len(keptVideos) > 0 {
			plan.Quality = cleaner.ParseQualityFromNames(keptVideos[0].entry.Name, entry.Name)
		}
		return plan, nil
	}

	if overrideTitle != "" {
		if plan.Movie != nil {
			applyOverrideTitleToMovie(plan.Movie, overrideTitle)
		} else {
			plan.CleanTitle = overrideTitle
		}
	}

	meta := buildJavMeta(number, suffix, plan.Movie)
	meta.Resolution = parsed.ResolutionTag
	if overrideTitle != "" {
		meta.Title = overrideTitle
	} else if strings.TrimSpace(meta.Title) == "" && fallbackTitle != "" {
		meta.Title = fallbackTitle
	}
	if freeTextScrape && plan.CleanTitle == "" {
		plan.CleanTitle = firstNonEmpty(strings.TrimSpace(meta.Title), fallbackTitle)
	}

	dirTpl := strings.TrimSpace(cat.DirTemplate)
	if dirTpl == "" {
		if freeTextScrape && number == "" {
			dirTpl = "{title}"
		} else {
			dirTpl = cfg.Jav.DirTemplate
		}
	}
	fileTpl := strings.TrimSpace(cat.FileTemplate)
	if fileTpl == "" {
		if freeTextScrape && number == "" {
			fileTpl = "{title}{suffix}{part}"
		} else {
			fileTpl = cfg.Jav.FileTemplate
		}
	}

	baseLibDir, directTarget := resolvePlanTargetRoot(categoryLibraryDirFallback(cfg, cat), opts)
	if directTarget {
		plan.RelDir = ""
		plan.TargetDir = baseLibDir
	} else {
		plan.RelDir = jav.RenderDir(dirTpl, meta, cfg.Jav)
		if freeTextScrape && number == "" && (plan.RelDir == "" || plan.RelDir == "unknown") && strings.TrimSpace(meta.Title) != "" {
			plan.RelDir = jav.RenderDir("{title}", meta, cfg.Jav)
		}
		plan.TargetDir = joinDisplayPath(baseLibDir, plan.RelDir)
	}

	usedTargetNames := make(map[string]struct{}, len(keptVideos)+len(subs))
	videoStemsByPart := make(map[int]string, len(keptVideos))
	firstVideoStem := ""

	for i, kv := range keptVideos {
		vMeta := meta
		vMeta.Part = jav.FormatPart(kv.part, cfg.Jav)
		ext := filepathExtLower(kv.entry.Name)
		targetName := jav.RenderFile(fileTpl, vMeta, ext, cfg.Jav)
		if freeTextScrape && number == "" && targetName == "video"+ext && strings.TrimSpace(vMeta.Title) != "" {
			targetName = jav.RenderFile("{title}{suffix}{part}", vMeta, ext, cfg.Jav)
		}
		targetName = deduplicateFileName(targetName, usedTargetNames)
		usedTargetNames[strings.ToLower(targetName)] = struct{}{}

		stem := strings.TrimSuffix(targetName, ext)
		if i == 0 {
			firstVideoStem = stem
		}
		if kv.part > 0 {
			videoStemsByPart[kv.part] = stem
		}
		plan.Moves = append(plan.Moves, fileMovePlan{
			Source:     kv.entry,
			TargetName: targetName,
		})
	}

	appendSubtitlesAndCollectJunk(plan, entry.Name, files, keptVideoIDs, len(keptVideos), subs, usedTargetNames, firstVideoStem, videoStemsByPart, int64(max(0, cfg.Engine.MinVideoMB))*1024*1024, cfg.Engine.ProtectUnknownFiles, opts.Article != nil)
	return plan, nil
}

func newTPDBClient(cfg config.AppConfig) *tpdb.Client {
	return tpdb.NewRateLimitedClient(cfg.TPDB.BaseURL, cfg.TPDB.APIKey,
		time.Duration(cfg.TPDB.TimeoutSec)*time.Second, cfg.Scraper.Providers[tpdb.ProviderName].RateLimitRPS)
}

func buildTPDBPlan(
	ctx context.Context,
	entry storage.Entry,
	files []storage.Entry,
	qualifyingVideos []storage.Entry,
	cfg config.AppConfig,
	cat config.CategoryConfig,
	advisor *ai.Advisor,
	opts planOptions,
	plan *resourcePlan,
) (*resourcePlan, error) {
	if (!cfg.TPDB.Enabled || strings.TrimSpace(cfg.TPDB.APIKey) == "") && opts.ExistingMovie == nil {
		cleaned, err := buildCleanPlan(ctx, entry, files, qualifyingVideos, cfg, cat, advisor, opts, plan)
		if err != nil {
			return nil, err
		}
		if cleaned != nil {
			cleaned.Reason = "TPDB 未配置，已按清洗模式处理"
		}
		return cleaned, nil
	}

	plan.MediaType = cat.ID
	keptVideos, keptVideoIDs, subs := selectKeptVideosAndSubs(files, qualifyingVideos, cfg, cat)

	maxLen := cfg.Jav.MaxTitleLen
	if maxLen <= 0 {
		maxLen = 60
	}

	plan.Candidates = opts.ExistingCands
	if opts.ExistingMovie != nil {
		m := *opts.ExistingMovie
		plan.Movie = &m
	} else if opts.LiveScrape {
		queryName := strings.TrimSpace(opts.OverrideNumber)
		if queryName == "" {
			queryName = strings.TrimSpace(opts.OverrideTitle)
		}
		explicitQuery := queryName != ""
		if queryName == "" {
			queryName = entry.Name
			if entry.IsDir && cleaner.IsGenericDirName(entry.Name) && len(keptVideos) > 0 {
				queryName = keptVideos[0].entry.Name
			}
		}

		client := newTPDBClient(cfg)
		res, err := client.ScrapeFilename(ctx, queryName)
		if err != nil && ctx.Err() == nil && !explicitQuery && entry.IsDir && len(keptVideos) > 0 && keptVideos[0].entry.Name != "" && keptVideos[0].entry.Name != queryName {
			if res2, err2 := client.ScrapeFilename(ctx, keptVideos[0].entry.Name); err2 == nil {
				res = res2
				err = nil
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, &storage.StopRunError{Message: "任务已取消", Err: ctx.Err()}
			}
			plan.ScrapeErr = err.Error()
		} else if res != nil {
			plan.Candidates = res.Candidates
			if res.Conflict {
				plan.Conflict = true
				plan.NeedsReview = true
				plan.Reason = firstNonEmpty(res.ConflictReason, "TPDB 候选存在冲突，请人工核对")
			} else {
				m := res.Movie
				if cfg.Translator.Enabled {
					applyTranslatorToMovie(ctx, buildTranslatorFromConfig(cfg), &m)
				}
				plan.Movie = &m
			}
		}
	}

	overrideTitle := sanitizeCNTitle(opts.OverrideTitle, maxLen)
	var meta jav.Meta
	if plan.Movie != nil {
		applyOverrideTitleToMovie(plan.Movie, overrideTitle)
		num := strings.TrimSpace(plan.Movie.Number)
		if num == "" {
			num = strings.TrimSpace(plan.Movie.ID)
		}
		plan.Number = num
		plan.CleanTitle = strings.TrimSpace(plan.Movie.Title)
		meta = buildJavMeta(num, "", plan.Movie)
	} else {
		fallbackTitle := overrideTitle
		if fallbackTitle == "" {
			titleSrc := entry.Name
			if entry.IsDir && len(keptVideos) > 0 {
				titleSrc = cleaner.ChooseTitleSource(entry.Name, keptVideos[0].entry.Name)
			}
			fallbackTitle = sanitizeCNTitle(cleanCNTitleWithAliases(titleSrc, maxLen, cfg.Words, opts.Aliases, opts.TrackAliasHits, opts.IncrementHit), maxLen)
		}
		if fallbackTitle == "" && len(keptVideos) > 0 {
			fallbackTitle = sanitizeCNTitle(strings.TrimSuffix(keptVideos[0].entry.Name, filepathExtLower(keptVideos[0].entry.Name)), maxLen)
		}
		if fallbackTitle == "" {
			fallbackTitle = sanitizeCNTitle(entry.Name, maxLen)
		}
		if fallbackTitle == "" {
			fallbackTitle = "未命名欧美资源"
		}
		plan.CleanTitle = fallbackTitle
		plan.Number = strings.TrimSpace(opts.OverrideNumber)
		meta = jav.Meta{
			Number: plan.Number,
			Title:  fallbackTitle,
		}
	}

	dirTpl := strings.TrimSpace(cat.DirTemplate)
	if dirTpl == "" {
		dirTpl = "{studio}/{date} {title}"
	}
	fileTpl := strings.TrimSpace(cat.FileTemplate)
	if fileTpl == "" {
		fileTpl = "{studio} - {date} - {title}"
	}

	baseLibDir, directTarget := resolvePlanTargetRoot(categoryLibraryDirFallback(cfg, cat), opts)
	if directTarget {
		plan.RelDir = ""
		plan.TargetDir = baseLibDir
	} else {
		plan.RelDir = jav.RenderDir(dirTpl, meta, cfg.Jav)
		plan.TargetDir = joinDisplayPath(baseLibDir, plan.RelDir)
	}

	usedTargetNames := make(map[string]struct{}, len(keptVideos)+len(subs))
	videoStemsByPart := make(map[int]string, len(keptVideos))
	firstVideoStem := ""

	for i, kv := range keptVideos {
		vMeta := meta
		vMeta.Part = jav.FormatPart(kv.part, cfg.Jav)
		vFileTpl := fileTpl
		if vMeta.Part != "" && !strings.Contains(vFileTpl, "{part}") {
			vFileTpl += "{part}"
		}
		ext := filepathExtLower(kv.entry.Name)
		targetName := jav.RenderFile(vFileTpl, vMeta, ext, cfg.Jav)
		targetName = deduplicateFileName(targetName, usedTargetNames)
		usedTargetNames[strings.ToLower(targetName)] = struct{}{}

		stem := strings.TrimSuffix(targetName, ext)
		if i == 0 {
			firstVideoStem = stem
		}
		if kv.part > 0 {
			videoStemsByPart[kv.part] = stem
		}
		plan.Moves = append(plan.Moves, fileMovePlan{
			Source:     kv.entry,
			TargetName: targetName,
		})
	}

	appendSubtitlesAndCollectJunk(plan, entry.Name, files, keptVideoIDs, len(keptVideos), subs, usedTargetNames, firstVideoStem, videoStemsByPart, int64(max(0, cfg.Engine.MinVideoMB))*1024*1024, cfg.Engine.ProtectUnknownFiles, opts.Article != nil)
	return plan, nil
}

type cleanVideoSpec struct {
	name   string
	serial cleaner.SerialInfo
	part   int
}

// planCleanVideoTargetNames decides each CN/clean-pipeline video's target filename:
//   - Single video: keeps pure cleaned keywords (stripping URL ads, watermarks, resolutions,
//     frame rates, and export model tags); when the video itself carries no keywords, falls
//     back to the cleaned folder name.
//   - Multi-video folder: keeps pure cleaned keywords (stripping redundant leading folder/creator
//     prefix) for videos that carry distinct meaningful keywords, while numbering pure serials,
//     same-prefix series (JJ-1/JJ-2, 主播_01/02, JJ-上/下), random hashes / platform exports
//     (_source, ahq-12, VID_...), and folder-duplicate names sequentially from 01 (or 001 when
//     >= 100 files require numbering).
func planCleanVideoTargetNames(
	ordered []cleanVideoSpec,
	entryName string,
	entryIsDir bool,
	folderTitle string,
	normFolder string,
	normFullFolder string,
	preferFolderTitle bool,
	partCount int,
	maxLen int,
	cfg config.AppConfig,
	aliases []cleaner.TitleAlias,
	trackHits bool,
	incrementHit func(string),
) []string {
	n := len(ordered)
	out := make([]string, n)
	if n == 0 {
		return out
	}

	// Single-video work: prefer pure cleaned keyword filename.
	if n == 1 {
		v := ordered[0]
		ext := filepathExtLower(v.name)
		var stem string
		switch {
		case preferFolderTitle:
			stem = folderTitle
		case cleaner.HasMeaningfulKeyword(v.name, cfg.Words, cfg.Words.NormalizeSimplified):
			stem = sanitizeCNTitle(cleanCNVideoNameWithAliases(v.name, maxLen, cfg.Words, aliases, trackHits, incrementHit), maxLen)
		case entryIsDir && !cleaner.IsGenericDirName(entryName):
			stem = sanitizeCNTitle(cleanCNVideoNameWithAliases(entryName, maxLen, cfg.Words, aliases, false, nil), maxLen)
			if stem == "" {
				stem = folderTitle
			}
		default:
			stem = folderTitle
		}
		if stem == "" {
			stem = "01"
		}
		out[0] = stem + ext
		return out
	}

	// Multi-video folder: detect same-prefix series across the folder first.
	seriesPrefixes := make([]string, n)
	seriesPrefixCount := make(map[string]int, n)
	for i, v := range ordered {
		if pref, ok := cleaner.ExtractSeriesPrefix(v.name, cfg.Words, cfg.Words.NormalizeSimplified); ok && pref != "" {
			seriesPrefixes[i] = pref
			seriesPrefixCount[pref]++
		}
	}

	cleanOpts := cleaner.CleanOptions{
		NormalizeSimplified: cfg.Words.NormalizeSimplified,
		Aliases:             aliases,
	}

	seriesSubtitles := make([]string, n)
	useSerial := make([]bool, n)
	serialCount := 0
	for i, v := range ordered {
		serial := false
		if ep := cleaner.ExtractSeriesEpisode(v.name, cfg.Words, cleanOpts); ep.IsSeries && ep.SubtitleTitle != "" {
			if (normFolder != "" && ep.SeriesKey == normFolder) || (normFullFolder != "" && ep.SeriesKey == normFullFolder) {
				seriesSubtitles[i] = ep.SubtitleTitle
				useSerial[i] = false
				continue
			}
		}
		switch {
		case v.serial.IsSerial:
			serial = true
		case seriesPrefixes[i] != "" && seriesPrefixCount[seriesPrefixes[i]] >= 2:
			serial = true
		case partCount >= 2 && v.part > 0:
			stripped := stripTrailingPartTag(v.name)
			if !cleaner.HasMeaningfulKeyword(stripped, cfg.Words, cfg.Words.NormalizeSimplified) {
				serial = true
			} else {
				normStripped := normalizeCompactFold(sanitizeCNTitle(
					cleanCNTitleWithAliases(stripped, maxLen+24, cfg.Words, aliases, false, nil),
					maxLen+24,
				))
				if normStripped == "" || (normFolder != "" && normStripped == normFolder) || (normFullFolder != "" && normStripped == normFullFolder) {
					serial = true
				}
			}
		case !cleaner.HasMeaningfulKeyword(v.name, cfg.Words, cfg.Words.NormalizeSimplified):
			serial = true
		case isFolderSeriesEpisode(v.name, normFolder, normFullFolder, cfg.Words, cleanOpts):
			serial = true
		default:
			vidKeyword := sanitizeCNTitle(
				cleanCNTitleWithAliases(v.name, maxLen+24, cfg.Words, aliases, false, nil),
				maxLen+24,
			)
			normVid := normalizeCompactFold(vidKeyword)
			if normVid == "" || (normFolder != "" && normVid == normFolder) || (normFullFolder != "" && normVid == normFullFolder) {
				serial = true
			}
		}
		useSerial[i] = serial
		if serial {
			serialCount++
		}
	}

	padWidth := 2
	if serialCount >= 100 {
		padWidth = 3
	}

	usedNames := make(map[string]struct{}, n)
	seqNum := 0
	for i, v := range ordered {
		ext := filepathExtLower(v.name)
		var targetFile string
		if !useSerial[i] {
			var cleanStem string
			if seriesSubtitles[i] != "" {
				cleanStem = sanitizeCNTitle(seriesSubtitles[i], maxLen)
			} else {
				rawStem := cleanCNVideoNameWithAliases(v.name, maxLen, cfg.Words, aliases, trackHits, incrementHit)
				rawStem = stripRedundantFolderPrefix(rawStem, folderTitle)
				cleanStem = sanitizeCNTitle(rawStem, maxLen)
			}
			if cleanStem != "" {
				targetFile = deduplicateFileName(cleanStem+ext, usedNames)
			}
		}
		if targetFile == "" {
			seqNum++
			targetFile = deduplicateFileName(fmt.Sprintf("%0*d%s", padWidth, seqNum, ext), usedNames)
		}
		usedNames[strings.ToLower(targetFile)] = struct{}{}
		out[i] = targetFile
	}
	return out
}

var folderPrefixStopWords = map[string]struct{}{
	"the": {}, "and": {}, "for": {}, "with": {}, "from": {}, "this": {}, "that": {},
	"new": {}, "hot": {}, "top": {}, "all": {}, "pro": {}, "vip": {}, "sex": {}, "xxx": {},
	"best": {}, "full": {}, "part": {}, "vol": {}, "set": {}, "pack": {}, "only": {}, "fans": {},
	"free": {}, "real": {}, "live": {}, "show": {}, "video": {}, "videos": {}, "movie": {}, "movies": {},
	"clip": {}, "clips": {}, "girl": {}, "girls": {}, "boy": {}, "boys": {}, "our": {}, "you": {},
	"your": {}, "her": {}, "his": {}, "one": {}, "two": {}, "raw": {}, "cam": {},
}

func isFolderPrefixSep(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	switch r {
	case '-', '_', '·', ':', '：', '—', '–', '|', '/':
		return true
	default:
		return false
	}
}

func isASCIILatinOrDigit(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

func splitFolderPrefixTokens(s string) []string {
	var tokens []string
	var cur []rune
	for _, r := range s {
		if isFolderPrefixSep(r) {
			if len(cur) > 0 {
				tokens = append(tokens, string(cur))
				cur = cur[:0]
			}
			continue
		}
		cur = append(cur, r)
	}
	if len(cur) > 0 {
		tokens = append(tokens, string(cur))
	}
	return tokens
}

func matchNormalizedFolderPrefix(stemRunes []rune, tokens []string, requireExplicitSepAfterNonLatin bool) (string, bool) {
	if len(stemRunes) == 0 || len(tokens) == 0 {
		return "", false
	}
	idx := 0
	for ti, tok := range tokens {
		if ti > 0 {
			for idx < len(stemRunes) && isFolderPrefixSep(stemRunes[idx]) {
				idx++
			}
		}
		tokRunes := []rune(tok)
		if idx+len(tokRunes) > len(stemRunes) {
			return "", false
		}
		for j, tr := range tokRunes {
			if unicode.ToLower(stemRunes[idx+j]) != unicode.ToLower(tr) {
				return "", false
			}
		}
		idx += len(tokRunes)
	}
	if idx == 0 || idx >= len(stemRunes) {
		return "", false
	}

	lastMatched := stemRunes[idx-1]
	nextRune := stemRunes[idx]
	if isASCIILatinOrDigit(lastMatched) {
		if isASCIILatinOrDigit(nextRune) {
			return "", false
		}
	} else if requireExplicitSepAfterNonLatin && !isFolderPrefixSep(nextRune) {
		return "", false
	}

	for idx < len(stemRunes) && isFolderPrefixSep(stemRunes[idx]) {
		idx++
	}
	if idx >= len(stemRunes) {
		return "", false
	}
	return strings.TrimSpace(string(stemRunes[idx:])), true
}

func isValidStrippedStem(rest string) bool {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return false
	}
	validCount := 0
	hasLetter := false
	for _, r := range rest {
		if unicode.IsLetter(r) {
			hasLetter = true
			validCount++
		} else if unicode.IsDigit(r) {
			validCount++
		}
	}
	return hasLetter && validCount >= 2
}

// stripRedundantFolderPrefix strips a redundant leading folder/creator prefix from a cleaned video stem
// when the video sits inside folderTitle (e.g. "Nana taipei" -> "nana-我的老师第二部" becomes "我的老师第二部").
// It preserves cleanedVideoStem unchanged if stripping would leave an empty, numeric-only, or <2 char stem.
func stripRedundantFolderPrefix(cleanedVideoStem, folderTitle string) string {
	stem := strings.TrimSpace(cleanedVideoStem)
	folder := strings.TrimSpace(folderTitle)
	if stem == "" || folder == "" {
		return cleanedVideoStem
	}
	tokens := splitFolderPrefixTokens(folder)
	if len(tokens) == 0 {
		return cleanedVideoStem
	}
	stemRunes := []rune(stem)

	// 1. Try stripping the full folder title first (case- and separator-insensitive).
	fullValidChars := 0
	for _, tok := range tokens {
		for _, r := range tok {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				fullValidChars++
			}
		}
	}
	if fullValidChars >= 2 {
		if rest, ok := matchNormalizedFolderPrefix(stemRunes, tokens, false); ok {
			if _, afterEp, hasEp := parseLeadingExplicitEpisode(rest); hasEp && isValidStrippedStem(afterEp) && !startsWithDanglingChineseParticle(afterEp) {
				return afterEp
			}
			if isValidStrippedStem(rest) && !startsWithDanglingChineseParticle(rest) {
				return rest
			}
			// Full folder title matched but remaining stem is unsafe (e.g. "Nana taipei 1" or dangling Chinese particle); do not degrade to first-token strip.
			return cleanedVideoStem
		}
	}

	// 2. For multi-word folder titles (e.g. "Nana taipei"), also allow stripping a non-stopword first token.
	if len(tokens) >= 2 {
		first := tokens[0]
		firstRunes := []rune(first)
		allASCII := true
		hasLetter := false
		for _, r := range firstRunes {
			if !isASCIILatinOrDigit(r) {
				allASCII = false
			}
			if unicode.IsLetter(r) {
				hasLetter = true
			}
		}
		if hasLetter {
			if allASCII {
				if len(firstRunes) >= 3 {
					if _, stop := folderPrefixStopWords[strings.ToLower(first)]; !stop {
						if rest, ok := matchNormalizedFolderPrefix(stemRunes, []string{first}, false); ok && isValidStrippedStem(rest) && !startsWithDanglingChineseParticle(rest) {
							return rest
						}
					}
				}
			} else if len(firstRunes) >= 2 {
				if rest, ok := matchNormalizedFolderPrefix(stemRunes, []string{first}, true); ok && isValidStrippedStem(rest) && !startsWithDanglingChineseParticle(rest) {
					return rest
				}
			}
		}
	}

	return cleanedVideoStem
}

type cleanTreeVideoInput struct {
	idx    int
	entry  storage.Entry
	relDir string
}

type cleanTreeSubInput struct {
	idx    int
	entry  storage.Entry
	relDir string
}

type cleanTreeVideoTarget struct {
	idx        int
	subDir     string
	targetName string
	targetStem string
	sourceName string
	serial     cleaner.SerialInfo
	part       int
}

type cleanTreeSubTarget struct {
	idx        int
	subDir     string
	targetName string
	superseded bool
}

type cleanTreePlanOptions struct {
	rootRawName           string
	rootIsDir             bool
	rootCleanTitle        string
	preferRootTitle       bool
	singleVideoTargetName string
	allowSubDirs          bool
	maxLen                int
	cfg                   config.AppConfig
	aliases               []cleaner.TitleAlias
	trackAliasHits        bool
	incrementHit          func(string)
}

type cleanDirNode struct {
	rawName      string
	cleanName    string
	rawWeak      bool
	inferredName bool
	videos       []cleanTreeVideoInput
	subtitles    []cleanTreeSubInput
	children     []*cleanDirNode
	childByLo    map[string]*cleanDirNode
}

func (n *cleanDirNode) getOrCreateChild(seg string) *cleanDirNode {
	key := strings.ToLower(seg)
	if n.childByLo == nil {
		n.childByLo = make(map[string]*cleanDirNode)
	}
	if ch, ok := n.childByLo[key]; ok {
		return ch
	}
	ch := &cleanDirNode{rawName: seg}
	n.childByLo[key] = ch
	n.children = append(n.children, ch)
	return ch
}

func (n *cleanDirNode) pruneEmptySubtrees() int {
	total := len(n.videos)
	kept := n.children[:0]
	for _, ch := range n.children {
		subCount := ch.pruneEmptySubtrees()
		if subCount > 0 {
			kept = append(kept, ch)
			total += subCount
		}
	}
	n.children = kept
	return total
}

func resolveFileRelDir(entry storage.Entry, f storage.Entry, fileRelDirs map[string]string) string {
	if fileRelDirs != nil {
		if raw := strings.TrimSpace(fileRelDirs[f.ID]); raw != "" {
			return cleanMoveSubDir(raw)
		}
	}
	if !entry.IsDir {
		return ""
	}
	rootID := strings.ReplaceAll(strings.TrimSpace(entry.ID), `\`, "/")
	fileID := strings.ReplaceAll(strings.TrimSpace(f.ID), `\`, "/")
	if !strings.HasPrefix(rootID, "/") || !strings.HasPrefix(fileID, "/") {
		return ""
	}
	normRoot := strings.TrimRight(path.Clean(rootID), "/")
	normParent := strings.TrimRight(path.Clean(path.Dir(fileID)), "/")
	if normRoot == "" || normParent == normRoot {
		return ""
	}
	if strings.HasPrefix(normParent, normRoot+"/") {
		return cleanMoveSubDir(strings.TrimPrefix(normParent, normRoot+"/"))
	}
	return ""
}

func effectiveFileRelDirs(entry storage.Entry, files []storage.Entry, explicit map[string]string) map[string]string {
	if len(explicit) > 0 {
		out := explicit
		copied := false
		for _, f := range files {
			if f.IsDir {
				continue
			}
			if _, ok := out[f.ID]; ok {
				continue
			}
			if rel := resolveFileRelDir(entry, f, nil); rel != "" {
				if !copied {
					out = make(map[string]string, len(explicit)+len(files))
					for k, v := range explicit {
						out[k] = v
					}
					copied = true
				}
				out[f.ID] = rel
			}
		}
		return out
	}
	if !entry.IsDir {
		return nil
	}
	var inferred map[string]string
	for _, f := range files {
		if f.IsDir {
			continue
		}
		if rel := resolveFileRelDir(entry, f, nil); rel != "" {
			if inferred == nil {
				inferred = make(map[string]string, len(files))
			}
			inferred[f.ID] = rel
		}
	}
	return inferred
}

var weakCNSubdirNames = map[string]struct{}{
	"新建文件夹": {}, "新建文件夾": {}, "new folder": {}, "newfolder": {},
	"下载": {}, "download": {}, "downloads": {},
	"未命名": {}, "未命名合集": {}, "untitled": {},
	"资源": {}, "视频": {}, "影片": {}, "合集": {}, "视频合集": {}, "影片合集": {}, "资源合集": {},
	"video": {}, "videos": {}, "clip": {}, "clips": {}, "movie": {}, "movies": {},
	"file": {}, "files": {}, "folder": {}, "folders": {}, "media": {},
	"misc": {}, "other": {}, "others": {}, "temp": {}, "tmp": {},
	"其他": {}, "其它": {},
}

var genericSeriesStopwords = map[string]struct{}{
	"合集": {}, "合辑": {}, "特辑": {}, "特典": {}, "花絮": {}, "短片": {}, "视频": {},
	"私信": {}, "新作": {}, "正片": {}, "未命名合集": {}, "未命名": {}, "精选": {},
	"番外": {}, "预告": {}, "预览": {}, "片段": {}, "剪辑": {}, "直播": {}, "录屏": {},
	"回放": {}, "资源": {}, "影片": {}, "全集": {}, "下载": {},
	"video": {}, "videos": {}, "clip": {}, "clips": {}, "bonus": {},
	"extra": {}, "extras": {}, "special": {}, "misc": {}, "other": {},
}

var (
	weakGenericTrailingNumRe = regexp.MustCompile(`(?i)^(?:新建文件夹|new\s*folder|untitled|folder|video|videos|clips?)\s*(?:\(\d+\)|\d+)$`)
	seriesTailRe             = regexp.MustCompile(`(?i)^(?:\d{1,3}|(?:p|ep|part|cd|disc|no|vol|v)\s*\d{1,3}|第\s*\d{1,3}\s*(?:集|部|段|期|节|话|辑|篇|p)|(?:上集|中集|下集|上部|中部|下部|上篇|中篇|下篇|上辑|中辑|下辑|前篇|后篇|前集|后集|续集|续篇|番外篇|完结篇|终章|番外|续|终|完结|上|中|下)(?:\s*\d{1,3})?|[a-z])$`)
	attachedSeriesMarkerRe   = regexp.MustCompile(`(?i)^(?:\d{1,3}|(?:part|ep|cd|disc|vol|no|p|v)\s*\d{1,3}|第\s*\d{1,3}\s*(?:集|部|段|期|节|话|辑|篇|p)|(?:上集|中集|下集|上部|中部|下部|上篇|中篇|下篇|上辑|中辑|下辑|前篇|后篇|前集|后集|续集|续篇|番外篇|完结篇|终章|番外)(?:\d{1,3})?)$`)
	epTrailParenNumRe        = regexp.MustCompile(`(?i)[\(\[（【]\s*(?:(?:p|ep|part|cd|disc|no|vol|v)\s*)?(\d{1,3})\s*[\)\]）】]\s*$`)
	epTrailCJKSetRe          = regexp.MustCompile(`(?i)第\s*(\d{1,3})\s*(?:集|部|段|期|节|话|辑|篇|p)\s*$`)
	epTrailSepNumRe          = regexp.MustCompile(`(?i)[\s._\-—–]+(?:(?:p|ep|part|cd|disc|no|vol|v)\s*)?(\d{1,3})\s*$`)
	epTrailCJKAttachedRe     = regexp.MustCompile(`(?i)[\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}](?:ep|part|disc|vol|no|cd|p|v)\s*(\d{1,3})\s*$`)
	epTrailBracketAdjNumRe   = regexp.MustCompile(`[》】」』）\)\]]\s*(\d{1,3})\s*$`)
	epTrailSequelWordRe      = regexp.MustCompile(`(?:[\s._\-—–\(\[（【《]+)(续集|续篇|续|番外篇|番外|完结篇|完结|终章|终)[\)\]）】》]*\s*$`)
	epTrailLetterRe          = regexp.MustCompile(`[\s._\-—–]+([A-Za-z])\s*$`)
	epTrailEmptyBracketRe    = regexp.MustCompile(`(?:\s*[\(\[（【]\s*[\)\]）】])+\s*$`)
	epTrailTechBracketRe     = regexp.MustCompile(`(?i)(?:\s*[\(\[（【]\s*(?:ai[^\)\]）】]*|(?:\d{3,4}[pi]|4k|8k|2k|60fps|120fps|hevc|x265|x264|hdr\d*|10bit|高清|超清|无水印|修复版?)(?:[\s._\-]*(?:\d{3,4}[pi]|4k|8k|2k|60fps|120fps|hevc|x265|x264|hdr\d*|10bit|高清|超清|无水印|修复版?))*)\s*[\)\]）】])+\s*$`)
)

var promoWrapperSubdirKeywords = []string{
	"合集", "合辑", "福利", "自购", "流出", "未流出", "资源", "打包", "精选",
}

func sharedLeadingAlnumPrefixLen(a, b string) int {
	ra := []rune(strings.ToLower(norm.NFKC.String(strings.TrimSpace(a))))
	rb := []rune(strings.ToLower(norm.NFKC.String(strings.TrimSpace(b))))
	n := len(ra)
	if len(rb) < n {
		n = len(rb)
	}
	i := 0
	for i < n {
		r := ra[i]
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'z')) {
			break
		}
		if ra[i] != rb[i] {
			break
		}
		i++
	}
	return i
}

func isPromoWrapperSubdir(chClean, gcClean string) bool {
	if chClean == "" || gcClean == "" {
		return false
	}
	simpClean := cleaner.ToSimplified(chClean)
	if len([]rune(simpClean)) >= 12 {
		for _, kw := range promoWrapperSubdirKeywords {
			if strings.Contains(simpClean, kw) {
				return true
			}
		}
	}
	return sharedLeadingAlnumPrefixLen(chClean, gcClean) >= 3
}

// collapsePassThroughSubdir safely collapses non-root pass-through wrapper directories that have
// zero direct videos/subtitles and exactly one child directory:
//   - Case 1: ch is a weak/generic wrapper -> drop ch and promote gc.
//   - Case 2: gc is weak/generic or has the same normalized clean name as ch -> keep ch and absorb gc.
//   - Case 3: ch is a verbose promo/collection wrapper (or shares >=3 leading ASCII alnum chars with gc)
//     while gc has a meaningful non-weak name -> drop ch and promote gc.
//   - Case 4: distinct short semantic two-level folders (e.g. 娜娜/睡衣特辑) -> keep untouched.
func collapsePassThroughSubdir(
	ch *cleanDirNode,
	maxLen int,
	opts cleanTreePlanOptions,
) *cleanDirNode {
	normSimp := opts.cfg.Words.NormalizeSimplified
	for ch != nil && len(ch.videos) == 0 && len(ch.subtitles) == 0 && len(ch.children) == 1 {
		gc := ch.children[0]
		if isWeakCNSubdirName(ch.rawName, opts.cfg.Words, normSimp) {
			ch = gc
			continue
		}
		gcWeak := isWeakCNSubdirName(gc.rawName, opts.cfg.Words, normSimp)
		chClean := sanitizeCNTitle(
			cleanCNTitleWithAliases(ch.rawName, maxLen, opts.cfg.Words, opts.aliases, false, nil),
			maxLen,
		)
		gcClean := sanitizeCNTitle(
			cleanCNTitleWithAliases(gc.rawName, maxLen, opts.cfg.Words, opts.aliases, false, nil),
			maxLen,
		)
		if gcWeak || (chClean != "" && normalizeCompactFold(chClean) == normalizeCompactFold(gcClean)) {
			ch.videos = gc.videos
			ch.subtitles = gc.subtitles
			ch.children = gc.children
			ch.childByLo = gc.childByLo
			continue
		}
		if isPromoWrapperSubdir(chClean, gcClean) {
			ch = gc
			continue
		}
		break
	}
	return ch
}

func isWeakCNSubdirName(rawName string, words config.WordsConfig, normSimp bool) bool {
	trimmed := strings.TrimSpace(rawName)
	if trimmed == "" || cleaner.IsGenericDirName(trimmed) {
		return true
	}
	normRaw := norm.NFKC.String(trimmed)
	if normSimp {
		normRaw = cleaner.ToSimplified(normRaw)
	}
	normLower := strings.ToLower(strings.TrimSpace(normRaw))
	if _, ok := weakCNSubdirNames[normLower]; ok || weakGenericTrailingNumRe.MatchString(normLower) {
		return true
	}
	if !cleaner.HasMeaningfulKeyword(trimmed, words, normSimp) {
		return true
	}
	cleaned := sanitizeCNTitle(cleanCNTitleWithAliases(trimmed, 80, words, nil, false, nil), 80)
	if cleaned == "" || cleaner.IsGenericDirName(cleaned) {
		return true
	}
	cleanedLower := strings.ToLower(strings.TrimSpace(cleaned))
	if _, ok := weakCNSubdirNames[cleanedLower]; ok || weakGenericTrailingNumRe.MatchString(cleanedLower) {
		return true
	}
	return false
}

func collectNodeVideosForInference(n *cleanDirNode) []cleanTreeVideoInput {
	if len(n.videos) > 0 {
		return n.videos
	}
	var out []cleanTreeVideoInput
	var collect func(cur *cleanDirNode)
	collect = func(cur *cleanDirNode) {
		out = append(out, cur.videos...)
		for _, ch := range cur.children {
			collect(ch)
		}
	}
	collect(n)
	return out
}

func inferWeakSubdirTitle(
	ch *cleanDirNode,
	normParent string,
	normFullParent string,
	maxLen int,
	words config.WordsConfig,
	cleanOpts cleaner.CleanOptions,
) string {
	vids := collectNodeVideosForInference(ch)
	if len(vids) == 0 {
		return ""
	}
	counts := make(map[string]int, len(vids))
	display := make(map[string]string, len(vids))
	totalTitled := 0
	for _, v := range vids {
		gKey, gTitle, _ := cleaner.ExtractGroupKeyword(v.entry.Name, words, cleanOpts)
		if gKey == "" {
			continue
		}
		if (normParent != "" && gKey == normParent) || (normFullParent != "" && gKey == normFullParent) {
			continue
		}
		counts[gKey]++
		totalTitled++
		if _, exists := display[gKey]; !exists && gTitle != "" {
			display[gKey] = gTitle
		}
	}
	if totalTitled == 0 || len(counts) == 0 {
		return ""
	}
	topKey := ""
	topCount := 0
	for k, c := range counts {
		if c > topCount || (c == topCount && (topKey == "" || naturalNameLess(display[k], display[topKey]))) {
			topKey = k
			topCount = c
		}
	}
	if topCount >= 1 && (len(counts) == 1 || topCount*10 >= totalTitled*7) {
		return sanitizeCNTitle(display[topKey], maxLen)
	}
	return ""
}

func isSpecificSeriesKey(key string) bool {
	if key == "" {
		return false
	}
	cjk := 0
	asciiAlnum := 0
	allDigits := true
	for _, r := range key {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			cjk++
			allDigits = false
		} else if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			asciiAlnum++
			allDigits = false
		} else if r >= '0' && r <= '9' {
			asciiAlnum++
		}
	}
	if allDigits {
		return false
	}
	return cjk >= 2 || asciiAlnum >= 4
}

func isGenericSeriesStopword(key string) bool {
	_, ok := genericSeriesStopwords[strings.ToLower(strings.TrimSpace(key))]
	return ok
}

func splitTitleSegments(s string) []string {
	s = norm.NFKC.String(s)
	return strings.FieldsFunc(s, func(r rune) bool {
		if unicode.IsSpace(r) {
			return true
		}
		switch r {
		case '《', '》', '【', '】', '「', '」', '『', '』', '(', ')', '（', '）', '[', ']', '{', '}', '_', '-', '—', '–', '·', '•', '|', '/', '\\', ':', '：':
			return true
		}
		return false
	})
}

func isSeriesOrderTail(tail []string) bool {
	if len(tail) == 0 {
		return true
	}
	joined := strings.TrimSpace(strings.Join(tail, " "))
	if seriesTailRe.MatchString(joined) {
		return true
	}
	if len(tail) <= 2 {
		allMatch := true
		for _, seg := range tail {
			if !seriesTailRe.MatchString(strings.TrimSpace(seg)) {
				allMatch = false
				break
			}
		}
		if allMatch {
			return true
		}
	}
	return false
}

func matchesSeriesTitleSegments(gTitle, targetKey string) bool {
	if gTitle == "" || targetKey == "" {
		return false
	}
	segs := splitTitleSegments(gTitle)
	if len(segs) == 0 {
		return false
	}
	maxStart := 0
	if len(segs) >= 2 {
		maxStart = 1
	}
	for startIdx := 0; startIdx <= maxStart; startIdx++ {
		// 1. Multi-segment exact prefix match followed by empty or series-order tail.
		combined := ""
		for endIdx := startIdx; endIdx < len(segs); endIdx++ {
			combined += normalizeCompactFold(segs[endIdx])
			if combined == targetKey {
				if isSeriesOrderTail(segs[endIdx+1:]) {
					return true
				}
				break
			}
			if len(combined) >= len(targetKey) {
				break
			}
		}
		// 2. Attached marker within the segment itself (e.g. "老师3" or "睡衣特辑03").
		normSeg := normalizeCompactFold(segs[startIdx])
		if strings.HasPrefix(normSeg, targetKey) && len(normSeg) > len(targetKey) {
			rest := strings.TrimPrefix(normSeg, targetKey)
			if attachedSeriesMarkerRe.MatchString(rest) && isSeriesOrderTail(segs[startIdx+1:]) {
				return true
			}
		}
	}
	return false
}

func isFolderSeriesEpisode(
	videoName string,
	normFolder string,
	normFullFolder string,
	words config.WordsConfig,
	cleanOpts cleaner.CleanOptions,
) bool {
	if normFolder == "" && normFullFolder == "" {
		return false
	}
	gKey, gTitle, _ := cleaner.ExtractGroupKeyword(videoName, words, cleanOpts)
	if gKey == "" {
		return false
	}
	for _, targetKey := range []string{normFolder, normFullFolder} {
		if targetKey == "" {
			continue
		}
		if gKey == targetKey {
			return true
		}
		if isSpecificSeriesKey(targetKey) && !isGenericSeriesStopword(targetKey) && matchesSeriesTitleSegments(gTitle, targetKey) {
			return true
		}
	}
	return false
}

func extractSeriesEpisodeOrder(
	videoName string,
	serial cleaner.SerialInfo,
	normFolder string,
	words config.WordsConfig,
) (rankGroup int, order int, ok bool) {
	if serial.IsSerial {
		if !serial.CustomLabel {
			return 1, serial.Order, true
		}
		return 2, serial.Order, true
	}
	trimmed := strings.TrimSpace(videoName)
	ext := filepathExtLower(trimmed)
	stem := trimmed
	if ext != "" && len(trimmed) > len(ext) {
		stem = trimmed[:len(trimmed)-len(ext)]
	}
	if stem == "" {
		return 0, 0, false
	}
	cleaned := norm.NFKC.String(stem)
	if words.NormalizeSimplified {
		cleaned = cleaner.ToSimplified(cleaned)
	}
	// Strip media duration/size tags (e.g. "04分59秒", "109.12MB") and trailing tech-only parentheses
	// like "(AI增强4K)" so trailing numbers/parts remain visible.
	cleaned = cleaner.StripMediaMetaTags(cleaned)
	cleaned = strings.TrimSpace(epTrailEmptyBracketRe.ReplaceAllString(cleaned, ""))
	cleaned = strings.TrimRight(cleaned, " _-—–·•|/\\.")
	cleaned = strings.TrimSpace(epTrailTechBracketRe.ReplaceAllString(cleaned, ""))
	for _, re := range []*regexp.Regexp{epTrailParenNumRe, epTrailCJKSetRe, epTrailSepNumRe, epTrailCJKAttachedRe, epTrailBracketAdjNumRe} {
		if m := re.FindStringSubmatch(cleaned); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n >= 0 && n <= 999 {
				return 1, n, true
			}
		}
	}
	if normFolder != "" {
		normStem := normalizeCompactFold(cleaned)
		if strings.HasPrefix(normStem, normFolder) && len(normStem) > len(normFolder) {
			rest := strings.TrimPrefix(normStem, normFolder)
			if n, err := strconv.Atoi(rest); err == nil && n >= 0 && n <= 999 {
				return 1, n, true
			}
		}
	}
	if _, ord, matched := parseCJKPartSuffix(cleaned); matched {
		return 2, ord, true
	}
	if m := epTrailSequelWordRe.FindStringSubmatch(cleaned); len(m) == 2 {
		switch m[1] {
		case "续", "续集", "续篇":
			return 2, 4, true
		case "番外", "番外篇":
			return 2, 5, true
		case "终", "终章", "完结", "完结篇":
			return 2, 6, true
		}
	}
	if m := epTrailLetterRe.FindStringSubmatch(cleaned); len(m) == 2 {
		upper := strings.ToUpper(m[1])
		return 2, 10 + int(upper[0]-'A') + 1, true
	}
	return 0, 0, false
}

func extractParentAndCreatorPrefixes(
	node *cleanDirNode,
	normNode string,
	normFullNode string,
	maxLen int,
	words config.WordsConfig,
	aliases []cleaner.TitleAlias,
) map[string]struct{} {
	prefixes := make(map[string]struct{}, 8)
	addPrefix := func(raw string) {
		k := normalizeCompactFold(raw)
		if k != "" {
			prefixes[k] = struct{}{}
		}
	}
	addPrefix(normNode)
	addPrefix(normFullNode)
	for _, src := range []string{
		node.cleanName,
		sanitizeCNTitle(cleanCNTitleWithAliases(node.rawName, maxLen+24, words, aliases, false, nil), maxLen+24),
	} {
		for _, tok := range splitTitleSegments(src) {
			k := normalizeCompactFold(tok)
			if isSpecificSeriesKey(k) || len([]rune(k)) >= 2 {
				prefixes[k] = struct{}{}
			}
		}
		// Strip common collection suffixes like "娜娜合集" -> "娜娜".
		normSrc := normalizeCompactFold(src)
		for _, suf := range []string{"作品集", "合集", "合辑", "全集", "精选"} {
			if strings.HasSuffix(normSrc, suf) && len(normSrc) > len(suf) {
				base := strings.TrimSuffix(normSrc, suf)
				if isSpecificSeriesKey(base) {
					prefixes[base] = struct{}{}
				}
			}
		}
	}

	// Detect shared leading creator token when >= 3 children and >= 50% share the same leading token.
	if len(node.children) >= 3 {
		leadCounts := make(map[string]int, len(node.children))
		for _, ch := range node.children {
			segs := splitTitleSegments(ch.cleanName)
			if len(segs) < 2 {
				continue
			}
			lead := normalizeCompactFold(segs[0])
			if lead != "" {
				leadCounts[lead]++
			}
		}
		for lead, cnt := range leadCounts {
			if cnt*2 >= len(node.children) {
				prefixes[lead] = struct{}{}
			}
		}
	}
	return prefixes
}

func stripLeadingPrefixKey(title string, prefixes map[string]struct{}) string {
	if title == "" || len(prefixes) == 0 {
		return ""
	}
	segs := splitTitleSegments(title)
	if len(segs) >= 2 {
		lead := normalizeCompactFold(segs[0])
		if _, ok := prefixes[lead]; ok {
			rest := normalizeCompactFold(strings.Join(segs[1:], ""))
			if rest != "" {
				return rest
			}
		}
	}
	normTitle := normalizeCompactFold(title)
	bestPrefix := ""
	for p := range prefixes {
		if len([]rune(p)) < 2 || len(p) >= len(normTitle) {
			continue
		}
		if strings.HasPrefix(normTitle, p) && len(p) > len(bestPrefix) {
			bestPrefix = p
		}
	}
	if bestPrefix != "" {
		return strings.TrimPrefix(normTitle, bestPrefix)
	}
	return ""
}

func dominantDirectVideoGroupKey(
	videos []cleanTreeVideoInput,
	exclude map[string]struct{},
	words config.WordsConfig,
	cleanOpts cleaner.CleanOptions,
) string {
	if len(videos) == 0 {
		return ""
	}
	counts := make(map[string]int, len(videos))
	totalTitled := 0
	for _, v := range videos {
		gKey, _, _ := cleaner.ExtractGroupKeyword(v.entry.Name, words, cleanOpts)
		if gKey == "" {
			continue
		}
		totalTitled++
		if _, excluded := exclude[gKey]; excluded {
			continue
		}
		counts[gKey]++
	}
	if totalTitled == 0 || len(counts) == 0 {
		return ""
	}
	topKey := ""
	topCount := 0
	for k, c := range counts {
		if c > topCount || (c == topCount && (topKey == "" || k < topKey)) {
			topKey = k
			topCount = c
		}
	}
	if topCount >= 1 && topCount*10 >= totalTitled*7 && isSpecificSeriesKey(topKey) {
		return topKey
	}
	return ""
}

func mergeRootVideosIntoMatchingChildren(
	node *cleanDirNode,
	normNode string,
	normFullNode string,
	maxLen int,
	opts cleanTreePlanOptions,
	cleanOpts cleaner.CleanOptions,
) {
	if !opts.allowSubDirs || len(node.children) == 0 || len(node.videos) == 0 {
		return
	}

	parentPrefixes := extractParentAndCreatorPrefixes(node, normNode, normFullNode, maxLen, opts.cfg.Words, opts.aliases)

	type childSeriesKeys struct {
		child      *cleanDirNode
		exactKeys  map[string]struct{}
		partialKey map[string]struct{}
	}
	childEntries := make([]childSeriesKeys, 0, len(node.children))
	for _, ch := range node.children {
		exact := make(map[string]struct{}, 4)
		partial := make(map[string]struct{}, 4)
		addKey := func(k string) {
			if k == "" || !isSpecificSeriesKey(k) {
				return
			}
			if _, excluded := parentPrefixes[k]; excluded {
				return
			}
			if k == normalizeCompactFold("未命名合集") {
				return
			}
			exact[k] = struct{}{}
			if !isGenericSeriesStopword(k) {
				partial[k] = struct{}{}
			}
		}

		chKey := normalizeCompactFold(ch.cleanName)
		addKey(chKey)
		if stripped := stripLeadingPrefixKey(ch.cleanName, parentPrefixes); stripped != "" && stripped != chKey {
			addKey(stripped)
		}
		if domKey := dominantDirectVideoGroupKey(ch.videos, parentPrefixes, opts.cfg.Words, cleanOpts); domKey != "" {
			addKey(domKey)
			if strippedDom := stripLeadingPrefixKey(domKey, parentPrefixes); strippedDom != "" && strippedDom != domKey {
				addKey(strippedDom)
			}
		}

		if len(exact) > 0 {
			childEntries = append(childEntries, childSeriesKeys{
				child:      ch,
				exactKeys:  exact,
				partialKey: partial,
			})
		}
	}
	if len(childEntries) == 0 {
		return
	}

	mergedDestByVideoID := make(map[string]*cleanDirNode)
	keptRootVideos := make([]cleanTreeVideoInput, 0, len(node.videos))

	for _, v := range node.videos {
		gKey, gTitle, _ := cleaner.ExtractGroupKeyword(v.entry.Name, opts.cfg.Words, cleanOpts)
		if gKey == "" {
			keptRootVideos = append(keptRootVideos, v)
			continue
		}

		vExactCands := make([]string, 0, 2)
		vExactCands = append(vExactCands, gKey)
		if stripped := stripLeadingPrefixKey(gTitle, parentPrefixes); stripped != "" && stripped != gKey {
			vExactCands = append(vExactCands, stripped)
		}

		var level1Matches []*cleanDirNode
		for _, ce := range childEntries {
			matched := false
			for _, cand := range vExactCands {
				if _, ok := ce.exactKeys[cand]; ok {
					matched = true
					break
				}
			}
			if matched {
				level1Matches = append(level1Matches, ce.child)
			}
		}

		var targetChild *cleanDirNode
		if len(level1Matches) == 1 {
			targetChild = level1Matches[0]
		} else if len(level1Matches) == 0 {
			var level2Matches []*cleanDirNode
			for _, ce := range childEntries {
				matched := false
				for pk := range ce.partialKey {
					if matchesSeriesTitleSegments(gTitle, pk) {
						matched = true
						break
					}
				}
				if matched {
					level2Matches = append(level2Matches, ce.child)
				}
			}
			if len(level2Matches) == 1 {
				targetChild = level2Matches[0]
			}
		}

		if targetChild == nil {
			keptRootVideos = append(keptRootVideos, v)
			continue
		}
		targetChild.videos = append(targetChild.videos, v)
		mergedDestByVideoID[v.entry.ID] = targetChild
	}

	if len(mergedDestByVideoID) == 0 {
		return
	}

	// Move matched root subtitles alongside their merged root videos BEFORE trimming node.videos.
	if len(node.subtitles) > 0 {
		videoNames := make([]string, len(node.videos))
		videoByNameLower := make(map[string]cleanTreeVideoInput, len(node.videos))
		videoByStemLower := make(map[string]cleanTreeVideoInput, len(node.videos))
		for i, v := range node.videos {
			videoNames[i] = v.entry.Name
			videoByNameLower[strings.ToLower(v.entry.Name)] = v
			ext := filepathExtLower(v.entry.Name)
			if stem := strings.TrimSuffix(v.entry.Name, ext); stem != "" {
				videoByStemLower[strings.ToLower(strings.TrimSpace(stem))] = v
			}
		}
		rawSubNames := make([]string, len(node.subtitles))
		for i, s := range node.subtitles {
			rawSubNames[i] = s.entry.Name
		}
		allNames := make([]string, 0, len(videoNames)+len(rawSubNames))
		allNames = append(allNames, videoNames...)
		allNames = append(allNames, rawSubNames...)
		folderParts := jav.DetectFolderParts(allNames)

		bestVideoBySub := make(map[string]string, len(node.subtitles))
		bestPartBySub := make(map[string]int, len(node.subtitles))
		bestScoreBySub := make(map[string]int, len(node.subtitles))
		for _, p := range subtitle.Match(videoNames, rawSubNames) {
			if prev, ok := bestScoreBySub[p.Subtitle]; !ok || p.Score > prev {
				bestScoreBySub[p.Subtitle] = p.Score
				bestVideoBySub[p.Subtitle] = p.Video
				bestPartBySub[p.Subtitle] = p.Part
			}
		}

		videoByUniquePart := make(map[int]cleanTreeVideoInput)
		partDup := make(map[int]bool)
		for _, v := range node.videos {
			if p := folderParts[v.entry.Name]; p > 0 {
				if _, exists := videoByUniquePart[p]; exists {
					partDup[p] = true
				} else {
					videoByUniquePart[p] = v
				}
			}
		}

		keptRootSubs := make([]cleanTreeSubInput, 0, len(node.subtitles))
		for _, sub := range node.subtitles {
			sf := sub.entry
			subInfo := subtitle.ParseSubtitleFile(sf.Name)
			javSub := jav.ParseSubtitle(sf.Name)
			ext := filepathExtLower(sf.Name)
			rawSubStem := strings.TrimSuffix(sf.Name, ext)

			var matchedVideo *cleanTreeVideoInput
			if subInfo.Stem != "" {
				if v, ok := videoByStemLower[strings.ToLower(strings.TrimSpace(subInfo.Stem))]; ok {
					matchedVideo = &v
				}
			}
			if matchedVideo == nil && rawSubStem != "" {
				if v, ok := videoByStemLower[strings.ToLower(strings.TrimSpace(rawSubStem))]; ok {
					matchedVideo = &v
				}
			}
			if matchedVideo == nil {
				if vn := bestVideoBySub[sf.Name]; vn != "" {
					if v, ok := videoByNameLower[strings.ToLower(vn)]; ok {
						matchedVideo = &v
					}
				}
			}
			if matchedVideo == nil {
				p := javSub.Part
				if p == 0 {
					p = folderParts[sf.Name]
				}
				if p == 0 {
					p = bestPartBySub[sf.Name]
				}
				if p > 0 && !partDup[p] {
					if v, ok := videoByUniquePart[p]; ok {
						matchedVideo = &v
					}
				}
			}

			if matchedVideo != nil {
				if dest := mergedDestByVideoID[matchedVideo.entry.ID]; dest != nil {
					dest.subtitles = append(dest.subtitles, sub)
					continue
				}
			}
			keptRootSubs = append(keptRootSubs, sub)
		}
		node.subtitles = keptRootSubs
	}

	node.videos = keptRootVideos
}

type cleanClassifiedVideo struct {
	input            cleanTreeVideoInput
	serial           cleaner.SerialInfo
	part             int
	hasKW            bool
	groupKey         string
	groupTitle       string
	hasEpisodeOrder  bool
	episodeRankGroup int
	episodeOrder     int
}

func orderCleanClassifiedVideos(items []cleanClassifiedVideo, allowSerialLead bool) []cleanClassifiedVideo {
	if len(items) <= 1 {
		return append([]cleanClassifiedVideo(nil), items...)
	}
	var serialMatches, nonSerials []cleanClassifiedVideo
	partCount := 0
	for _, it := range items {
		if it.serial.IsSerial || it.hasEpisodeOrder {
			serialMatches = append(serialMatches, it)
		} else {
			nonSerials = append(nonSerials, it)
		}
		if it.part > 0 {
			partCount++
		}
	}
	switch {
	case allowSerialLead && len(serialMatches) >= 2:
		sort.SliceStable(serialMatches, func(i, j int) bool {
			gi, oi := serialMatches[i].episodeRankGroup, serialMatches[i].episodeOrder
			if !serialMatches[i].hasEpisodeOrder {
				gi, oi = 1, serialMatches[i].serial.Order
				if serialMatches[i].serial.CustomLabel {
					gi = 2
				}
			}
			gj, oj := serialMatches[j].episodeRankGroup, serialMatches[j].episodeOrder
			if !serialMatches[j].hasEpisodeOrder {
				gj, oj = 1, serialMatches[j].serial.Order
				if serialMatches[j].serial.CustomLabel {
					gj = 2
				}
			}
			if gi != gj {
				return gi < gj
			}
			if oi != oj {
				return oi < oj
			}
			return naturalNameLess(serialMatches[i].input.entry.Name, serialMatches[j].input.entry.Name)
		})
		sort.SliceStable(nonSerials, func(i, j int) bool {
			return naturalNameLess(nonSerials[i].input.entry.Name, nonSerials[j].input.entry.Name)
		})
		out := make([]cleanClassifiedVideo, 0, len(items))
		out = append(out, serialMatches...)
		out = append(out, nonSerials...)
		return out
	case partCount >= 2:
		out := append([]cleanClassifiedVideo(nil), items...)
		sort.SliceStable(out, func(i, j int) bool {
			pi, pj := out[i].part, out[j].part
			if (pi > 0) != (pj > 0) {
				return pi > 0
			}
			if pi != pj {
				return pi < pj
			}
			return naturalNameLess(out[i].input.entry.Name, out[j].input.entry.Name)
		})
		return out
	default:
		out := append([]cleanClassifiedVideo(nil), items...)
		sort.SliceStable(out, func(i, j int) bool {
			return naturalNameLess(out[i].input.entry.Name, out[j].input.entry.Name)
		})
		return out
	}
}

// planCleanDirectoryTree recursively plans target SubDirs and filenames for a CN/clean-pipeline
// directory tree (shared by buildCleanPlan and TestSandbox):
//   - Pre-existing video subfolders are preserved (not flattened), their folder names are cleaned,
//     and the same rules apply recursively inside them.
//   - Whenever a directory level has pre-existing subfolders or distinct similar-title clusters,
//     ALL videos at that level are placed into clean subfolders so the directory root has zero loose files:
//       * >=2 similar-title videos -> "<keyword>/01.ext", "02.ext"...
//       * all remaining root videos (garbled/hash/serial/self-titled + unique standalone titled)
//         -> ONE single "<parentDirTitle>/" subfolder (hashes/serials numbered 01.ext..., titled keep cleaned keywords + tech tags)
//   - Otherwise (no pre-existing subfolders and no distinct similar-title cluster), videos stay flat
//     in that directory using planCleanVideoTargetNames.
func planCleanDirectoryTree(
	videos []cleanTreeVideoInput,
	subs []cleanTreeSubInput,
	opts cleanTreePlanOptions,
) ([]cleanTreeVideoTarget, []cleanTreeSubTarget) {
	if len(videos) == 0 {
		return nil, nil
	}
	maxLen := opts.maxLen
	if maxLen <= 0 {
		maxLen = 60
	}

	root := &cleanDirNode{
		rawName:   opts.rootRawName,
		cleanName: opts.rootCleanTitle,
	}
	if opts.allowSubDirs {
		for _, v := range videos {
			cur := root
			if rel := cleanMoveSubDir(v.relDir); rel != "" {
				for _, seg := range strings.Split(rel, "/") {
					cur = cur.getOrCreateChild(seg)
				}
			}
			cur.videos = append(cur.videos, v)
		}
		for _, s := range subs {
			cur := root
			if rel := cleanMoveSubDir(s.relDir); rel != "" {
				for _, seg := range strings.Split(rel, "/") {
					cur = cur.getOrCreateChild(seg)
				}
			}
			cur.subtitles = append(cur.subtitles, s)
		}
		root.pruneEmptySubtrees()

		// Collapse redundant single wrapper child when root has no direct videos and the sole child
		// is generic (e.g. "新建文件夹") or has the exact same cleaned name as root.
		for len(root.videos) == 0 && len(root.children) == 1 {
			ch := root.children[0]
			chClean := sanitizeCNTitle(
				cleanCNTitleWithAliases(ch.rawName, maxLen, opts.cfg.Words, opts.aliases, false, nil),
				maxLen,
			)
			if cleaner.IsGenericDirName(ch.rawName) ||
				(chClean != "" && normalizeCompactFold(chClean) == normalizeCompactFold(root.cleanName)) {
				root.videos = ch.videos
				root.subtitles = append(root.subtitles, ch.subtitles...)
				root.children = ch.children
				root.childByLo = ch.childByLo
			} else {
				break
			}
		}
	} else {
		root.videos = append(root.videos, videos...)
		root.subtitles = append(root.subtitles, subs...)
	}

	var videoTargets []cleanTreeVideoTarget
	var subTargets []cleanTreeSubTarget
	usedNamesBySubDir := make(map[string]map[string]struct{})
	ensureUsedMap := func(subDir string) map[string]struct{} {
		key := strings.ToLower(cleanMoveSubDir(subDir))
		m := usedNamesBySubDir[key]
		if m == nil {
			m = make(map[string]struct{})
			usedNamesBySubDir[key] = m
		}
		return m
	}

	type videoMatchTarget struct {
		subDir     string
		targetStem string
	}

	var walkNode func(node *cleanDirNode, outSubDir string, isRoot bool)
	walkNode = func(node *cleanDirNode, outSubDir string, isRoot bool) {
		usedChildDirs := make(map[string]struct{}, len(node.children)+len(node.videos))

		nodeFullTitle := sanitizeCNTitle(
			cleanCNTitleWithAliases(node.rawName, maxLen+24, opts.cfg.Words, opts.aliases, false, nil),
			maxLen+24,
		)
		normNode := normalizeCompactFold(node.cleanName)
		normFullNode := normalizeCompactFold(nodeFullTitle)

		cleanOpts := cleaner.CleanOptions{
			NormalizeSimplified: opts.cfg.Words.NormalizeSimplified,
			Aliases:             opts.aliases,
		}

		// 1. Resolve pre-existing video-bearing subfolders: collapse safe pass-through wrapper shells,
		// infer weak/garbled folder names from internal videos (Requirement C.1), and merge
		// duplicate-topic sibling subfolders (Requirement C.2).
		if len(node.children) > 0 {
			for i, ch := range node.children {
				node.children[i] = collapsePassThroughSubdir(ch, maxLen, opts)
			}
			sort.SliceStable(node.children, func(i, j int) bool {
				return naturalNameLess(node.children[i].rawName, node.children[j].rawName)
			})
			mergedChildren := make([]*cleanDirNode, 0, len(node.children))
			childByTopic := make(map[string]*cleanDirNode, len(node.children))
			for _, ch := range node.children {
				ch.rawWeak = isWeakCNSubdirName(ch.rawName, opts.cfg.Words, opts.cfg.Words.NormalizeSimplified)
				var chTitle string
				if ch.rawWeak {
					if inferred := inferWeakSubdirTitle(ch, normNode, normFullNode, maxLen, opts.cfg.Words, cleanOpts); inferred != "" {
						chTitle = inferred
						ch.inferredName = true
					}
				}
				if chTitle == "" {
					chTitle = sanitizeCNTitle(
						cleanCNTitleWithAliases(ch.rawName, maxLen, opts.cfg.Words, opts.aliases, opts.trackAliasHits, opts.incrementHit),
						maxLen,
					)
				}
				if chTitle == "" {
					chTitle = sanitizeCNTitle(ch.rawName, maxLen)
				}
				if chTitle == "" {
					chTitle = "未命名合集"
				}

				topicKey := normalizeCompactFold(chTitle)
				if topicKey != "" && chTitle != "未命名合集" {
					if existing, dup := childByTopic[topicKey]; dup {
						existing.videos = append(existing.videos, ch.videos...)
						existing.subtitles = append(existing.subtitles, ch.subtitles...)
						existing.children = append(existing.children, ch.children...)
						if existing.rawWeak && !ch.rawWeak {
							existing.rawName = ch.rawName
							existing.rawWeak = false
							existing.inferredName = false
						}
						continue
					}
				}

				chTitle = deduplicateDirName(chTitle, usedChildDirs)
				usedChildDirs[strings.ToLower(chTitle)] = struct{}{}
				ch.cleanName = chTitle
				if topicKey != "" && chTitle != "未命名合集" {
					childByTopic[topicKey] = ch
				}
				mergedChildren = append(mergedChildren, ch)
			}
			node.children = mergedChildren

			// 2. Cross-level same-series merge (Requirement D): move root loose videos & matched
			// subtitles into uniquely matching existing child subfolders BEFORE walking children.
			mergeRootVideosIntoMatchingChildren(node, normNode, normFullNode, maxLen, opts, cleanOpts)

			// 3. Walk finalized children recursively.
			for _, ch := range node.children {
				walkNode(ch, joinRelSubDir(outSubDir, ch.cleanName), false)
			}
		}

		if len(node.videos) == 0 {
			return
		}

		videoNames := make([]string, len(node.videos))
		for i, v := range node.videos {
			videoNames[i] = v.entry.Name
		}
		partMap := jav.DetectFolderParts(videoNames)

		classified := make([]cleanClassifiedVideo, len(node.videos))
		groupCount := make(map[string]int, len(node.videos))
		groupDisplay := make(map[string]string, len(node.videos))
		for i, v := range node.videos {
			si := cleaner.ParseSerialVideoWithOptions(v.entry.Name, opts.cfg.Words, opts.cfg.Words.NormalizeSimplified)
			part := partMap[v.entry.Name]
			hasKW := cleaner.HasMeaningfulKeyword(v.entry.Name, opts.cfg.Words, opts.cfg.Words.NormalizeSimplified)
			gKey, gTitle, gHadSuffix := cleaner.ExtractGroupKeyword(v.entry.Name, opts.cfg.Words, cleanOpts)
			isSeriesEp := isFolderSeriesEpisode(v.entry.Name, normNode, normFullNode, opts.cfg.Words, cleanOpts)
			isSelfFolder := (gKey != "" && (gKey == normNode || (normFullNode != "" && gKey == normFullNode))) || isSeriesEp
			if gKey != "" && !isSelfFolder {
				groupCount[gKey]++
				if _, exists := groupDisplay[gKey]; !exists && gTitle != "" {
					groupDisplay[gKey] = gTitle
				}
			}
			var epGroup, epOrd int
			var hasEpOrd bool
			if si.IsSerial || isSeriesEp || gHadSuffix {
				epGroup, epOrd, hasEpOrd = extractSeriesEpisodeOrder(v.entry.Name, si, normNode, opts.cfg.Words)
			}
			classified[i] = cleanClassifiedVideo{
				input:            v,
				serial:           si,
				part:             part,
				hasKW:            hasKW && !isSelfFolder,
				groupKey:         gKey,
				groupTitle:       gTitle,
				hasEpisodeOrder:  hasEpOrd,
				episodeRankGroup: epGroup,
				episodeOrder:     epOrd,
			}
		}

		type similarBucket struct {
			key          string
			displayTitle string
			items        []cleanClassifiedVideo
		}
		similarMap := make(map[string]*similarBucket)
		var similarGroups []*similarBucket
		var remainingRoot []cleanClassifiedVideo

		for _, cv := range classified {
			if cv.groupKey != "" && groupCount[cv.groupKey] >= 2 {
				b := similarMap[cv.groupKey]
				if b == nil {
					b = &similarBucket{
						key:          cv.groupKey,
						displayTitle: firstNonEmpty(groupDisplay[cv.groupKey], cv.groupTitle),
					}
					similarMap[cv.groupKey] = b
					similarGroups = append(similarGroups, b)
				}
				b.items = append(b.items, cv)
				continue
			}
			remainingRoot = append(remainingRoot, cv)
		}

		sort.SliceStable(similarGroups, func(i, j int) bool {
			return naturalNameLess(similarGroups[i].displayTitle, similarGroups[j].displayTitle)
		})

		totalSimilarVideos := 0
		for _, g := range similarGroups {
			totalSimilarVideos += len(g.items)
		}
		hasExistingSubDirs := len(node.children) > 0
		hasNonGroupRootVideos := len(node.videos) > totalSimilarVideos

		shouldBucket := opts.allowSubDirs && (hasExistingSubDirs ||
			len(similarGroups) >= 2 ||
			(len(similarGroups) == 1 && hasNonGroupRootVideos))

		// Track target (subDir, stem) for subtitle matching within this source directory node.
		targetBySrcNameLower := make(map[string]videoMatchTarget, len(node.videos))
		targetBySrcStemLower := make(map[string]videoMatchTarget, len(node.videos))
		targetBySerialKey := make(map[string]videoMatchTarget, len(node.videos))
		targetByPart := make(map[int]videoMatchTarget, len(node.videos))
		var folderMatchTarget videoMatchTarget
		var firstNodeTarget videoMatchTarget
		hasFirstNodeTarget := false

		recordVideoTarget := func(cv cleanClassifiedVideo, subDir, targetFile string) {
			ext := filepathExtLower(cv.input.entry.Name)
			targetStem := strings.TrimSuffix(targetFile, ext)
			used := ensureUsedMap(subDir)
			used[strings.ToLower(targetFile)] = struct{}{}
			videoTargets = append(videoTargets, cleanTreeVideoTarget{
				idx:        cv.input.idx,
				subDir:     subDir,
				targetName: targetFile,
				targetStem: targetStem,
				sourceName: cv.input.entry.Name,
				serial:     cv.serial,
				part:       cv.part,
			})
			mt := videoMatchTarget{subDir: subDir, targetStem: targetStem}
			if !hasFirstNodeTarget {
				firstNodeTarget = mt
				hasFirstNodeTarget = true
			}
			srcStem := strings.TrimSuffix(cv.input.entry.Name, ext)
			targetBySrcNameLower[strings.ToLower(cv.input.entry.Name)] = mt
			if srcStem != "" {
				targetBySrcStemLower[strings.ToLower(srcStem)] = mt
			}
			if cv.serial.IsSerial {
				if k := serialInfoMatchKey(cv.serial); k != "" {
					targetBySerialKey[k] = mt
				}
			}
			if cv.part > 0 {
				if _, exists := targetByPart[cv.part]; !exists {
					targetByPart[cv.part] = mt
				}
			}
			if folderMatchTarget.targetStem == "" && srcStem != "" {
				normStem := normalizeCompactFold(sanitizeCNTitle(
					cleanCNTitleWithAliases(srcStem, maxLen+24, opts.cfg.Words, opts.aliases, false, nil),
					maxLen+24,
				))
				if normStem != "" && (normStem == normNode || (normFullNode != "" && normStem == normFullNode)) {
					folderMatchTarget = mt
				}
			}
		}

		if !shouldBucket {
			// Flat leaf folder: preserve existing Round-1 keyword + serial planning behavior.
			nodeIsDir := opts.rootIsDir || !isRoot
			allowSerialLead := nodeIsDir && (!cleaner.IsGenericDirName(node.rawName) || node.inferredName)
			ordered := orderCleanClassifiedVideos(classified, allowSerialLead)
			specs := make([]cleanVideoSpec, len(ordered))
			for i, cv := range ordered {
				specs[i] = cleanVideoSpec{
					name:   cv.input.entry.Name,
					serial: cv.serial,
					part:   cv.part,
				}
			}
			var targets []string
			if isRoot && len(ordered) == 1 && opts.singleVideoTargetName != "" {
				targets = []string{opts.singleVideoTargetName}
			} else {
				targets = planCleanVideoTargetNames(
					specs,
					node.rawName,
					nodeIsDir,
					node.cleanName,
					normNode,
					normFullNode,
					isRoot && opts.preferRootTitle,
					len(partMap),
					maxLen,
					opts.cfg,
					opts.aliases,
					opts.trackAliasHits,
					opts.incrementHit,
				)
			}
			for i, cv := range ordered {
				recordVideoTarget(cv, outSubDir, targets[i])
			}
		} else {
			// Bucketed directory: EVERY root video goes into a clean subfolder so root has ZERO loose files.
			// 2a. Similar-title groups (>=2 videos sharing core keyword) -> "<keyword>/01.ext", "02.ext"...
			for _, g := range similarGroups {
				grpDir := sanitizeCNTitle(g.displayTitle, maxLen)
				if grpDir == "" {
					grpDir = "未命名合集"
				}
				grpDir = deduplicateDirName(grpDir, usedChildDirs)
				usedChildDirs[strings.ToLower(grpDir)] = struct{}{}
				subDir := joinRelSubDir(outSubDir, grpDir)

				ordered := orderCleanClassifiedVideos(g.items, true)
				padWidth := 2
				if len(ordered) >= 100 {
					padWidth = 3
				}
				used := ensureUsedMap(subDir)
				for idx, cv := range ordered {
					ext := filepathExtLower(cv.input.entry.Name)
					targetFile := deduplicateFileName(fmt.Sprintf("%0*d%s", padWidth, idx+1, ext), used)
					recordVideoTarget(cv, subDir, targetFile)
				}
			}

			// 2b. All remaining root videos (garbled/hash/serial/self-titled + unique standalone titled)
			// -> ONE single "<parentDirTitle>/" subfolder (avoids per-video folder explosion).
			if len(remainingRoot) > 0 {
				parentBucket := sanitizeCNTitle(node.cleanName, maxLen)
				if parentBucket == "" {
					parentBucket = "未命名合集"
				}
				parentBucket = deduplicateDirName(parentBucket, usedChildDirs)
				usedChildDirs[strings.ToLower(parentBucket)] = struct{}{}
				subDir := joinRelSubDir(outSubDir, parentBucket)

				ordered := orderCleanClassifiedVideos(remainingRoot, true)
				used := ensureUsedMap(subDir)
				if len(ordered) == 1 {
					cv := ordered[0]
					ext := filepathExtLower(cv.input.entry.Name)
					var targetFile string
					if cv.hasKW {
						rawStem := cleanCNVideoNameWithAliases(cv.input.entry.Name, maxLen, opts.cfg.Words, opts.aliases, opts.trackAliasHits, opts.incrementHit)
						rawStem = stripRedundantFolderPrefix(rawStem, parentBucket)
						vidStem := sanitizeCNTitle(rawStem, maxLen)
						if vidStem == "" {
							vidStem = sanitizeCNTitle(cv.groupTitle, maxLen)
						}
						if vidStem == "" {
							vidStem = "01"
						}
						targetFile = deduplicateFileName(vidStem+ext, used)
					} else {
						targetFile = deduplicateFileName("01"+ext, used)
					}
					recordVideoTarget(cv, subDir, targetFile)
				} else {
					specs := make([]cleanVideoSpec, len(ordered))
					orderedPartCount := 0
					for i, cv := range ordered {
						specs[i] = cleanVideoSpec{
							name:   cv.input.entry.Name,
							serial: cv.serial,
							part:   cv.part,
						}
						if cv.part > 0 {
							orderedPartCount++
						}
					}
					targets := planCleanVideoTargetNames(
						specs,
						node.rawName,
						true,
						parentBucket,
						normalizeCompactFold(parentBucket),
						normFullNode,
						false,
						orderedPartCount,
						maxLen,
						opts.cfg,
						opts.aliases,
						opts.trackAliasHits,
						opts.incrementHit,
					)
					for i, cv := range ordered {
						targetFile := deduplicateFileName(targets[i], used)
						recordVideoTarget(cv, subDir, targetFile)
					}
				}
			}
		}

		// 3. Match external subtitles in this source directory level to their exact video's SubDir & stem.
		if len(node.subtitles) > 0 {
			rawSubNames := make([]string, len(node.subtitles))
			for i, s := range node.subtitles {
				rawSubNames[i] = s.entry.Name
			}
			allNames := make([]string, 0, len(videoNames)+len(rawSubNames))
			allNames = append(allNames, videoNames...)
			allNames = append(allNames, rawSubNames...)
			folderParts := jav.DetectFolderParts(allNames)

			bestVideoBySub := make(map[string]string, len(node.subtitles))
			bestPartBySub := make(map[string]int, len(node.subtitles))
			bestScoreBySub := make(map[string]int, len(node.subtitles))
			for _, p := range subtitle.Match(videoNames, rawSubNames) {
				if prev, ok := bestScoreBySub[p.Subtitle]; !ok || p.Score > prev {
					bestScoreBySub[p.Subtitle] = p.Score
					bestVideoBySub[p.Subtitle] = p.Video
					bestPartBySub[p.Subtitle] = p.Part
				}
			}

			sortedSubs := append([]cleanTreeSubInput(nil), node.subtitles...)
			sort.SliceStable(sortedSubs, func(i, j int) bool {
				if sortedSubs[i].entry.Size != sortedSubs[j].entry.Size {
					return sortedSubs[i].entry.Size > sortedSubs[j].entry.Size
				}
				return sortedSubs[i].entry.Name < sortedSubs[j].entry.Name
			})
			for _, sub := range sortedSubs {
				sf := sub.entry
				javSub := jav.ParseSubtitle(sf.Name)
				subInfo := subtitle.ParseSubtitleFile(sf.Name)
				if javSub.LangSuffix == "" && subInfo.Lang != "" {
					if normTag := jav.ParseSubtitle("x." + subInfo.Lang + ".srt").LangSuffix; normTag != "" {
						javSub.LangSuffix = normTag
					}
				}
				ext := filepathExtLower(sf.Name)
				rawSubStem := strings.TrimSuffix(sf.Name, ext)

				var matched videoMatchTarget
				if len(node.videos) == 1 && hasFirstNodeTarget {
					matched = firstNodeTarget
				}
				if matched.targetStem == "" && subInfo.Stem != "" {
					matched = targetBySrcStemLower[strings.ToLower(strings.TrimSpace(subInfo.Stem))]
				}
				if matched.targetStem == "" && rawSubStem != "" {
					matched = targetBySrcStemLower[strings.ToLower(strings.TrimSpace(rawSubStem))]
				}
				if matched.targetStem == "" {
					if vidName := bestVideoBySub[sf.Name]; vidName != "" {
						matched = targetBySrcNameLower[strings.ToLower(vidName)]
					}
				}
				if matched.targetStem == "" && subInfo.Stem != "" {
					si := cleaner.ParseSerialVideoWithOptions(subInfo.Stem+".mp4", opts.cfg.Words, opts.cfg.Words.NormalizeSimplified)
					if k := serialInfoMatchKey(si); k != "" {
						matched = targetBySerialKey[k]
					}
				}
				if matched.targetStem == "" {
					p := javSub.Part
					if p == 0 {
						p = folderParts[sf.Name]
					}
					if p == 0 {
						p = bestPartBySub[sf.Name]
					}
					if p > 0 {
						matched = targetByPart[p]
					}
				}
				if matched.targetStem == "" && subInfo.Stem != "" {
					normSubStem := normalizeCompactFold(sanitizeCNTitle(
						cleanCNTitleWithAliases(subInfo.Stem, maxLen+24, opts.cfg.Words, opts.aliases, false, nil),
						maxLen+24,
					))
					if normSubStem != "" && (normSubStem == normNode || (normFullNode != "" && normSubStem == normFullNode)) {
						matched = folderMatchTarget
						if matched.targetStem == "" && hasFirstNodeTarget {
							matched = firstNodeTarget
						}
					}
				}
				if matched.targetStem == "" {
					continue
				}
				subTarget := jav.RenderSubtitleName(matched.targetStem, javSub, ext)
				used := ensureUsedMap(matched.subDir)
				if _, exists := used[strings.ToLower(subTarget)]; exists {
					subTargets = append(subTargets, cleanTreeSubTarget{
						idx:        sub.idx,
						subDir:     matched.subDir,
						targetName: subTarget,
						superseded: true,
					})
					continue
				}
				used[strings.ToLower(subTarget)] = struct{}{}
				subTargets = append(subTargets, cleanTreeSubTarget{
					idx:        sub.idx,
					subDir:     matched.subDir,
					targetName: subTarget,
				})
			}
		}
	}

	walkNode(root, "", true)
	return videoTargets, subTargets
}

func isRawSourceTitleOverride(overrideTitle, entryName string, isDir bool, maxLen int) bool {
	ov := strings.TrimSpace(norm.NFKC.String(overrideTitle))
	raw := strings.TrimSpace(norm.NFKC.String(entryName))
	if ov == "" || raw == "" {
		return false
	}
	candidates := []string{raw}
	if !isDir {
		if ext := filepathExtLower(raw); ext != "" {
			if stem := strings.TrimSpace(strings.TrimSuffix(raw, raw[len(raw)-len(ext):])); stem != "" {
				candidates = append(candidates, stem)
			}
		}
	} else {
		if ext := filepathExtLower(raw); ext != "" && cleaner.IsVideo(raw) {
			if stem := strings.TrimSpace(strings.TrimSuffix(raw, raw[len(raw)-len(ext):])); stem != "" {
				candidates = append(candidates, stem)
			}
		}
	}
	sanitizedOv := sanitizeCNTitle(ov, maxLen)
	for _, c := range candidates {
		if strings.EqualFold(ov, c) {
			return true
		}
		if sanitizedOv != "" && strings.EqualFold(sanitizedOv, sanitizeCNTitle(c, maxLen)) {
			return true
		}
	}
	return false
}

func buildCleanPlan(
	ctx context.Context,
	entry storage.Entry,
	files []storage.Entry,
	qualifyingVideos []storage.Entry,
	cfg config.AppConfig,
	cat config.CategoryConfig,
	advisor *ai.Advisor,
	opts planOptions,
	plan *resourcePlan,
) (*resourcePlan, error) {
	plan.MediaType = cat.ID
	plan.BundledImages = cover.FilterBundledCandidates(files)
	libDir, directTarget := resolvePlanTargetRoot(categoryLibraryDirFallback(cfg, cat), opts)

	maxLen := cfg.Jav.MaxTitleLen
	if maxLen <= 0 {
		maxLen = 60
	}
	manualOverride := sanitizeCNTitle(opts.OverrideTitle, maxLen)
	if manualOverride != "" && isRawSourceTitleOverride(opts.OverrideTitle, entry.Name, entry.IsDir, maxLen) {
		manualOverride = ""
	}
	allowAI := opts.AllowAI && manualOverride == ""

	minBytes := int64(cfg.Engine.MinVideoMB) * 1024 * 1024
	if minBytes < 0 {
		minBytes = 0
	}

	videoNames := make([]string, len(qualifyingVideos))
	for i, v := range qualifyingVideos {
		videoNames[i] = v.Name
	}
	partMap := jav.DetectFolderParts(videoNames)

	// Choose folder title source; when folder name is generic, pick representative video (with optional AI advisor).
	mainIdx := 0
	if allowAI && (!entry.IsDir || cleaner.IsGenericDirName(entry.Name)) && len(qualifyingVideos) >= 2 && advisor != nil && advisor.Enabled() {
		// v1 rule: invoke AI when the second largest video is >= 70% of the largest.
		if qualifyingVideos[1].Size*100 >= qualifyingVideos[0].Size*70 {
			cands := make([]cleaner.VideoCandidate, len(qualifyingVideos))
			for i, v := range qualifyingVideos {
				cands[i] = cleaner.VideoCandidate{
					ID:    v.ID,
					Name:  v.Name,
					Size:  v.Size,
					Mtime: v.Mtime,
				}
			}
			if idx, err := advisor.PickMainIndex(ctx, cands); err == nil && idx >= 0 && idx < len(qualifyingVideos) {
				mainIdx = idx
				plan.AiUsed = true
			}
		}
	}
	repVideoName := qualifyingVideos[mainIdx].Name

	folderTitle := manualOverride
	titleTranslated := false
	if folderTitle == "" {
		titleSrc := repVideoName
		if entry.IsDir && !cleaner.IsGenericDirName(entry.Name) {
			titleSrc = entry.Name
		} else if !entry.IsDir {
			if strings.TrimSpace(opts.GroupFolderTitle) != "" {
				titleSrc = strings.TrimSpace(opts.GroupFolderTitle)
			} else if len(partMap) >= 2 {
				titleSrc = stripTrailingPartTag(entry.Name)
			} else {
				titleSrc = entry.Name
			}
		}
		if opts.LiveScrape && shouldTranslateCleanCategory(cfg, cat) {
			translated, _, didTr, trErr := translateCleanTitle(ctx, cfg, cat, titleSrc, maxLen, opts.Aliases)
			if trErr != nil {
				if isStopRunError(trErr) {
					return nil, trErr
				}
				plan.Warnings = append(plan.Warnings, "标题翻译失败，已保留清洗原标题: "+trErr.Error())
			} else if didTr && translated != "" {
				folderTitle = translated
				titleTranslated = true
			}
		}
		if folderTitle == "" {
			folderTitle = cleanCNTitleWithAliases(titleSrc, maxLen, cfg.Words, opts.Aliases, opts.TrackAliasHits, opts.IncrementHit)
			explicitMeaningfulDir := entry.IsDir &&
				!cleaner.IsGenericDirName(entry.Name) &&
				!isWeakCNSubdirName(entry.Name, cfg.Words, cfg.Words.NormalizeSimplified) &&
				strings.TrimSpace(folderTitle) != ""
			if allowAI && !explicitMeaningfulDir && advisor != nil && advisor.Enabled() {
				trimmedBody := strings.ReplaceAll(strings.TrimSpace(folderTitle), " ", "")
				if len([]rune(trimmedBody)) < 4 {
					origNames := collectUniqueNames(entry.Name, repVideoName)
					if refined, err := advisor.RefineTitle(ctx, origNames, folderTitle); err == nil {
						if sanitized := sanitizeCNTitle(refined, maxLen); sanitized != "" {
							folderTitle = sanitized
							plan.AiUsed = true
						}
					}
				}
			}
		}
		folderTitle = sanitizeCNTitle(folderTitle, maxLen)
		if folderTitle == "" {
			folderTitle = "未命名视频"
		}
	}

	var sharedSingleVideoTarget string
	if directTarget {
		if !entry.IsDir && len(qualifyingVideos) == 1 {
			v := qualifyingVideos[0]
			ext := filepathExtLower(v.Name)
			var stem string
			switch {
			case manualOverride != "" || plan.AiUsed || titleTranslated:
				stem = folderTitle
			case cleaner.HasMeaningfulKeyword(v.Name, cfg.Words, cfg.Words.NormalizeSimplified):
				stem = sanitizeCNTitle(cleanCNVideoNameWithAliases(v.Name, maxLen, cfg.Words, opts.Aliases, opts.TrackAliasHits, opts.IncrementHit), maxLen)
			default:
				stem = folderTitle
			}
			if stem == "" {
				stem = "01"
			}
			desired := stem + ext
			if opts.CleanMatcher != nil {
				desired = opts.CleanMatcher.ReserveDirectFileName(ctx, libDir, desired)
			}
			sharedSingleVideoTarget = desired
		}
		plan.CleanTitle = folderTitle
		plan.RelDir = ""
		plan.TargetDir = libDir
	} else {
		if !entry.IsDir && len(qualifyingVideos) == 1 && manualOverride == "" && strings.TrimSpace(opts.GroupFolderTitle) == "" && len(partMap) < 2 && !titleTranslated {
			matcher := opts.CleanMatcher
			if matcher == nil {
				matcher = newCleanTargetMatcher(nil, cfg, opts.Aliases)
			}
			matchLibRef := libDir
			if strings.EqualFold(strings.TrimSpace(plan.OrganizeMode), config.OrganizeModeInplace) {
				matchLibRef = ""
			}
			if matchedDir, matchedFile, ok := matcher.ResolveCleanSingleFileTarget(ctx, matchLibRef, entry.Name, folderTitle, maxLen); ok && matchedDir != "" && matchedFile != "" {
				folderTitle = matchedDir
				sharedSingleVideoTarget = matchedFile
			}
		}

		plan.CleanTitle = folderTitle
		plan.RelDir = folderTitle
		plan.TargetDir = joinDisplayPath(libDir, plan.RelDir)
	}

	qualIDs := make(map[string]struct{}, len(qualifyingVideos))
	treeVideos := make([]cleanTreeVideoInput, len(qualifyingVideos))
	for i, v := range qualifyingVideos {
		qualIDs[v.ID] = struct{}{}
		treeVideos[i] = cleanTreeVideoInput{
			idx:    i,
			entry:  v,
			relDir: resolveFileRelDir(entry, v, opts.FileRelDirs),
		}
	}

	var treeSubs []cleanTreeSubInput
	if effectiveKeepSubtitles(cfg, cat) {
		for i, f := range files {
			if f.IsDir {
				continue
			}
			if _, ok := qualIDs[f.ID]; ok {
				continue
			}
			if jav.ParseSubtitle(f.Name).IsSub || subtitle.ParseSubtitleFile(f.Name).IsSubtitle {
				treeSubs = append(treeSubs, cleanTreeSubInput{
					idx:    i,
					entry:  f,
					relDir: resolveFileRelDir(entry, f, opts.FileRelDirs),
				})
			}
		}
	}

	allowSubDirs := entry.IsDir && !strings.EqualFold(strings.TrimSpace(plan.OrganizeMode), config.OrganizeModeInplace)
	vidTargets, subTargets := planCleanDirectoryTree(treeVideos, treeSubs, cleanTreePlanOptions{
		rootRawName:           entry.Name,
		rootIsDir:             entry.IsDir,
		rootCleanTitle:        folderTitle,
		preferRootTitle:       manualOverride != "" || plan.AiUsed || titleTranslated,
		singleVideoTargetName: sharedSingleVideoTarget,
		allowSubDirs:          allowSubDirs,
		maxLen:                maxLen,
		cfg:                   cfg,
		aliases:               opts.Aliases,
		trackAliasHits:        opts.TrackAliasHits,
		incrementHit:          opts.IncrementHit,
	})

	if directTarget && opts.CleanMatcher != nil && (entry.IsDir || len(qualifyingVideos) > 1) {
		renamedStems := make(map[string]string)
		for i := range vidTargets {
			if cleanMoveSubDir(vidTargets[i].subDir) != "" {
				continue
			}
			origName := vidTargets[i].targetName
			reservedName := opts.CleanMatcher.ReserveDirectFileName(ctx, libDir, origName)
			if reservedName != origName {
				ext := filepathExtLower(origName)
				oldStem := strings.TrimSuffix(origName, ext)
				newStem := strings.TrimSuffix(reservedName, filepathExtLower(reservedName))
				if oldStem != "" && newStem != "" {
					renamedStems[oldStem] = newStem
				}
				vidTargets[i].targetName = reservedName
				vidTargets[i].targetStem = newStem
			}
		}
		for i := range subTargets {
			if subTargets[i].superseded || cleanMoveSubDir(subTargets[i].subDir) != "" {
				continue
			}
			for oldStem, newStem := range renamedStems {
				if strings.HasPrefix(subTargets[i].targetName, oldStem+".") {
					subTargets[i].targetName = newStem + subTargets[i].targetName[len(oldStem):]
					break
				}
			}
			subTargets[i].targetName = opts.CleanMatcher.ReserveDirectFileName(ctx, libDir, subTargets[i].targetName)
		}
	}

	keptIDs := make(map[string]struct{}, len(vidTargets)+len(subTargets))
	plan.Moves = make([]fileMovePlan, 0, len(vidTargets)+len(subTargets))
	firstVideoSourceName := ""
	for _, vt := range vidTargets {
		src := qualifyingVideos[vt.idx]
		if firstVideoSourceName == "" {
			firstVideoSourceName = src.Name
		}
		keptIDs[src.ID] = struct{}{}
		plan.Moves = append(plan.Moves, fileMovePlan{
			Source:     src,
			TargetName: vt.targetName,
			SubDir:     vt.subDir,
		})
	}

	keptSubCount := 0
	for _, st := range subTargets {
		sf := files[st.idx]
		keptIDs[sf.ID] = struct{}{}
		if st.superseded {
			plan.Junk = append(plan.Junk, sf)
			plan.markSupersededSub(sf.ID)
			continue
		}
		keptSubCount++
		plan.Moves = append(plan.Moves, fileMovePlan{
			Source:     sf,
			TargetName: st.targetName,
			SubDir:     st.subDir,
		})
	}
	plan.HasLocalSub = keptSubCount > 0

	classifyNonKeptFiles(plan, files, keptIDs, minBytes, cfg.Engine.ProtectUnknownFiles, opts.Article != nil, false, minBytes > 0)
	plan.FileSize = sumMovedVideoFileSize(plan.Moves)
	if firstVideoSourceName == "" && len(qualifyingVideos) > 0 {
		firstVideoSourceName = qualifyingVideos[0].Name
	}
	plan.Quality = cleaner.ParseQualityFromNames(firstVideoSourceName, entry.Name)
	return plan, nil
}

func buildArchivePlan(
	_ context.Context,
	entry storage.Entry,
	files []storage.Entry,
	qualifyingVideos []storage.Entry,
	cfg config.AppConfig,
	cat config.CategoryConfig,
	opts planOptions,
	plan *resourcePlan,
) (*resourcePlan, error) {
	plan.MediaType = cat.ID
	plan.BundledImages = cover.FilterBundledCandidates(files)
	libDir, directTarget := resolvePlanTargetRoot(categoryLibraryDirFallback(cfg, cat), opts)

	maxLen := cfg.Jav.MaxTitleLen
	if maxLen <= 0 {
		maxLen = 60
	}

	archiveTitle := sanitizeCNTitle(opts.OverrideTitle, maxLen)
	if archiveTitle == "" {
		titleSrc := entry.Name
		if !entry.IsDir {
			titleSrc = strings.TrimSuffix(entry.Name, filepathExtLower(entry.Name))
		} else if cleaner.IsGenericDirName(entry.Name) && len(qualifyingVideos) > 0 {
			vName := qualifyingVideos[0].Name
			titleSrc = strings.TrimSuffix(vName, filepathExtLower(vName))
		}
		archiveTitle = cleanArchiveName(titleSrc, cfg.Words, maxLen)
	}
	if archiveTitle == "" {
		archiveTitle = sanitizeCNTitle(entry.Name, maxLen)
	}
	if archiveTitle == "" {
		archiveTitle = "未命名归档"
	}

	plan.CleanTitle = archiveTitle
	if directTarget {
		plan.RelDir = ""
		plan.TargetDir = libDir
	} else {
		plan.RelDir = archiveTitle
		plan.TargetDir = joinDisplayPath(libDir, plan.RelDir)
	}

	usedNames := make(map[string]struct{}, len(qualifyingVideos)+4)
	keptIDs := make(map[string]struct{}, len(qualifyingVideos)+4)

	for _, v := range qualifyingVideos {
		ext := filepathExtLower(v.Name)
		stem := strings.TrimSuffix(v.Name, ext)
		cleanedStem := cleanArchiveName(stem, cfg.Words, maxLen)
		if cleanedStem == "" {
			cleanedStem = archiveTitle
		}
		targetName := deduplicateFileName(cleanedStem+ext, usedNames)
		usedNames[strings.ToLower(targetName)] = struct{}{}
		keptIDs[v.ID] = struct{}{}
		plan.Moves = append(plan.Moves, fileMovePlan{
			Source:     v,
			TargetName: targetName,
		})
	}

	for _, f := range files {
		if f.IsDir {
			continue
		}
		if _, ok := keptIDs[f.ID]; ok {
			continue
		}
		if jav.ParseSubtitle(f.Name).IsSub && effectiveKeepSubtitles(cfg, cat) {
			ext := filepathExtLower(f.Name)
			stem := strings.TrimSuffix(f.Name, ext)
			cleanedStem := cleanArchiveName(stem, cfg.Words, maxLen)
			if cleanedStem == "" {
				cleanedStem = strings.TrimSuffix(plan.Moves[0].TargetName, filepathExtLower(plan.Moves[0].TargetName))
			}
			targetName := deduplicateFileName(cleanedStem+ext, usedNames)
			usedNames[strings.ToLower(targetName)] = struct{}{}
			keptIDs[f.ID] = struct{}{}
			plan.Moves = append(plan.Moves, fileMovePlan{
				Source:     f,
				TargetName: targetName,
			})
			continue
		}
	}
	minBytes := int64(cfg.Engine.MinVideoMB) * 1024 * 1024
	if minBytes < 0 {
		minBytes = 0
	}
	classifyNonKeptFiles(plan, files, keptIDs, minBytes, cfg.Engine.ProtectUnknownFiles, opts.Article != nil, false, false)
	plan.HasLocalSub = len(keptIDs) > len(qualifyingVideos)

	if len(plan.Moves) > 0 {
		plan.FileSize = sumMovedVideoFileSize(plan.Moves)
		plan.Quality = cleaner.ParseQualityFromNames(plan.Moves[0].Source.Name, entry.Name)
	}
	return plan, nil
}

var trailingPartTagRe = regexp.MustCompile(`(?i)[\s._-]*(?:cd\s*\d+|disc\s*\d+|part\s*\d+)$`)

func stripTrailingPartTag(name string) string {
	ext := filepathExtLower(name)
	stem := strings.TrimSuffix(name, ext)
	stripped := strings.TrimSpace(trailingPartTagRe.ReplaceAllString(stem, ""))
	if stripped == "" {
		return name
	}
	return stripped + ext
}

var (
	archiveDomainAtRe = regexp.MustCompile(`(?i)(?:^|[\s\[【(（])(?:https?://)?(?:www\.)?[a-z0-9][a-z0-9.\-]{0,40}\.[a-z]{2,10}\s*@`)
	archiveURLRe      = regexp.MustCompile(`(?i)https?://[^\s\]\)】）}]+`)
	archiveBracketRe  = regexp.MustCompile(`[【\[]([^】\]]*)[】\]]`)
)

func cleanArchiveName(raw string, words config.WordsConfig, maxLen int) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = archiveDomainAtRe.ReplaceAllString(s, " ")
	s = archiveURLRe.ReplaceAllString(s, " ")

	s = archiveBracketRe.ReplaceAllStringFunc(s, func(full string) string {
		inner := strings.ToLower(strings.TrimSpace(full))
		for _, hint := range words.BracketHints {
			if h := strings.ToLower(strings.TrimSpace(hint)); h != "" && strings.Contains(inner, h) {
				return " "
			}
		}
		for _, ad := range words.AdWords {
			if a := strings.ToLower(strings.TrimSpace(ad)); a != "" && strings.Contains(inner, a) {
				return " "
			}
		}
		return full
	})

	for _, ad := range words.AdWords {
		trimmed := strings.TrimSpace(ad)
		if trimmed == "" {
			continue
		}
		adRe := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(trimmed))
		s = adRe.ReplaceAllString(s, " ")
	}
	return sanitizeCNTitle(s, maxLen)
}

func applyOverrideTitleToMovie(m *metadata.Movie, overrideTitle string) {
	if m == nil || overrideTitle == "" {
		return
	}
	if strings.TrimSpace(m.OriginalTitle) == "" && strings.TrimSpace(m.Title) != "" {
		m.OriginalTitle = m.Title
	}
	m.Title = overrideTitle
	m.TranslatedTitle = ""
}

func mergeUniqueStringsCI(base, extra []string) []string {
	out := make([]string, 0, len(base)+len(extra))
	seen := make(map[string]struct{}, len(base)+len(extra))
	for _, list := range [][]string{base, extra} {
		for _, item := range list {
			s := strings.TrimSpace(item)
			if s == "" {
				continue
			}
			key := strings.ToLower(s)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, s)
		}
	}
	return out
}

func buildJavMeta(number, suffix string, movie *metadata.Movie) jav.Meta {
	if movie == nil {
		return jav.Meta{
			Number: number,
			Suffix: suffix,
		}
	}
	num := strings.TrimSpace(movie.Number)
	if num == "" {
		num = number
	}
	return jav.Meta{
		Number:      num,
		Title:       movie.Title,
		Actors:      movie.Actors,
		ReleaseDate: movie.ReleaseDate,
		Studio:      movie.Maker,
		Maker:       movie.Maker,
		Label:       movie.Label,
		Series:      movie.Series,
		Suffix:      suffix,
	}
}

func parseBestJAV(entryName string, files []storage.Entry) jav.ParseResult {
	best := jav.ParseName(entryName)
	bestRank := javMatchRank(best, false)

	for _, f := range files {
		if f.IsDir {
			continue
		}
		cand := jav.ParseName(f.Name)
		rank := javMatchRank(cand, cleaner.IsVideo(f.Name))
		if rank > bestRank {
			best = cand
			bestRank = rank
		}
	}
	return best
}

func javMatchRank(r jav.ParseResult, isVideo bool) int {
	if !r.IsJAV {
		return 0
	}
	score := 10
	switch r.Confidence {
	case "high":
		score = 30
	case "medium":
		score = 20
	case "low":
		score = 10
	}
	if isVideo {
		score += 1
	}
	return score
}

func collectGuessNames(entryName string, videos []storage.Entry) []string {
	out := make([]string, 0, 1+len(videos))
	seen := make(map[string]struct{})
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	add(entryName)
	for i, v := range videos {
		if i >= 3 {
			break
		}
		add(v.Name)
	}
	return out
}

func collectUniqueNames(names ...string) []string {
	seen := make(map[string]struct{}, len(names))
	out := make([]string, 0, len(names))
	for _, n := range names {
		t := strings.TrimSpace(n)
		if t == "" {
			continue
		}
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out
}

func normalizeCompactFold(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range norm.NFKC.String(s) {
		if unicode.IsSpace(r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func sanitizeCNTitle(s string, maxLen int) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			b.WriteByte(' ')
			continue
		}
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	fields := strings.Fields(b.String())
	cleaned := strings.Trim(strings.Join(fields, " "), " .-")
	if maxLen > 0 {
		runes := []rune(cleaned)
		if len(runes) > maxLen {
			cleaned = strings.TrimRightFunc(string(runes[:maxLen]), unicode.IsSpace)
		}
	}
	return cleaned
}

func filepathExtLower(name string) string {
	trimmed := strings.TrimSpace(name)
	idx := strings.LastIndex(trimmed, ".")
	if idx <= 0 {
		return ""
	}
	return strings.ToLower(trimmed[idx:])
}

func deduplicateDirName(name string, used map[string]struct{}) string {
	base := strings.TrimSpace(name)
	if base == "" {
		base = "未命名合集"
	}
	if _, exists := used[strings.ToLower(base)]; !exists {
		return base
	}
	for i := 2; i < 1000; i++ {
		cand := fmt.Sprintf("%s (%d)", base, i)
		if _, exists := used[strings.ToLower(cand)]; !exists {
			return cand
		}
	}
	return base
}

func deduplicateFileName(name string, used map[string]struct{}) string {
	if _, exists := used[strings.ToLower(name)]; !exists {
		return name
	}
	ext := filepathExtLower(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 2; i < 100; i++ {
		cand := fmt.Sprintf("%s_%d%s", stem, i, ext)
		if _, exists := used[strings.ToLower(cand)]; !exists {
			return cand
		}
	}
	return name
}

func joinDisplayPath(base, rel string) string {
	b := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(base), `\`, "/"), "/")
	r := strings.Trim(strings.ReplaceAll(strings.TrimSpace(rel), `\`, "/"), "/")
	if b == "" {
		return r
	}
	if r == "" {
		return b
	}
	return b + "/" + r
}

func joinCD2ChildPath(parent, name string) string {
	p := strings.ReplaceAll(strings.TrimSpace(parent), `\`, "/")
	if p == "" || p == "." {
		p = "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = path.Clean(p)
	if p == "/" {
		return "/" + name
	}
	return p + "/" + name
}

func applyTranslatorToMovie(ctx context.Context, tr *translator.Translator, m *metadata.Movie) {
	applyTranslatorToMovieRespectingLocks(ctx, tr, m, nil, nil)
}

func applyTranslatorToMovieRespectingLocks(ctx context.Context, tr *translator.Translator, m, existing *metadata.Movie, locked []string) {
	if tr == nil || !tr.Enabled() || m == nil {
		return
	}
	var lockSet map[string]bool
	if existing != nil {
		combined := append([]string(nil), locked...)
		combined = append(combined, existing.LockedFields...)
		lockSet = metadata.NormalizeLockedFields(combined)
	}
	titleLocked := lockSet["title"] && existing != nil && (existing.Title != "" || existing.TranslatedTitle != "")
	summaryLocked := lockSet["summary"] && existing != nil && (existing.Summary != "" || existing.OriginalSummary != "" || existing.TranslatedSummary != "")

	if m.Title != "" && m.OriginalTitle == "" {
		m.OriginalTitle = m.Title
	}
	if !titleLocked && m.Title != "" {
		if tt, err := tr.TranslateTitle(ctx, m.Title, m.Actors); err == nil && strings.TrimSpace(tt) != "" && tt != m.Title {
			m.TranslatedTitle = tt
			m.Title = tt
		}
	}
	if m.Summary != "" && m.OriginalSummary == "" {
		m.OriginalSummary = m.Summary
	}
	if !summaryLocked && m.Summary != "" {
		if ts, err := tr.TranslateSummary(ctx, m.Summary, m.Actors); err == nil && strings.TrimSpace(ts) != "" && ts != m.Summary {
			m.TranslatedSummary = ts
			m.Summary = ts
		}
	}
}

func marshalScrapedPayload(movie *metadata.Movie, cands []metadata.SearchCandidate) string {
	if movie == nil && len(cands) == 0 {
		return "{}"
	}
	b, err := json.Marshal(scrapedPayload{
		Movie:      movie,
		Candidates: cands,
	})
	if err != nil {
		return "{}"
	}
	return string(b)
}

func unmarshalScrapedPayload(raw string) (*metadata.Movie, []metadata.SearchCandidate) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return nil, nil
	}
	var payload scrapedPayload
	if err := json.Unmarshal([]byte(trimmed), &payload); err == nil && (payload.Movie != nil || len(payload.Candidates) > 0) {
		return payload.Movie, payload.Candidates
	}
	var bare metadata.Movie
	if err := json.Unmarshal([]byte(trimmed), &bare); err == nil && (bare.Title != "" || bare.Number != "" || bare.ID != "") {
		return &bare, nil
	}
	return nil, nil
}

func isCancelError(ctx context.Context, err error) bool {
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
