package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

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
	mediaTypeJAV = "jav"
	mediaTypeCN  = "cn"
)

type fileMovePlan struct {
	Source     storage.Entry
	TargetName string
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
	Article        *articleSource
	OverrideType   string // "", "jav", "cn", or any configured category ID
	OverrideNumber string
	OverrideTitle  string
	LiveScrape     bool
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
	SourceParentID string
	SourceDirPath  string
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

	plan := &resourcePlan{
		SourceParentID: opts.SourceParentID,
	}
	if len(qualifyingVideos) == 0 {
		plan.NoVideo = true
		if opts.Article != nil {
			return plan, nil
		}
		clf := ClassifyEntry(ctx, entry.Name, files, routeHint, opts.OverrideType, cfg, advisor, false)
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
		clf = ClassifyEntry(ctx, entry.Name, qualifyingVideos, routeHint, opts.OverrideType, cfg, advisor, opts.AllowAI)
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

var (
	serialCompanionFeatureRe       = regexp.MustCompile(`(?i)(?:^|[^a-z])(making|extra|bonus|sp|ova|special)(?:[^a-z]|$)`)
	serialCompanionChineseKeywords = []string{
		"花絮", "彩蛋", "特典", "番外", "幕后", "幕後", "特别篇", "特別篇", "采访", "採訪",
	}
)

func isSerialCompanionKeywordMatch(rawStem, cleanedStem string) bool {
	for _, s := range []string{rawStem, cleanedStem} {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		for _, kw := range serialCompanionChineseKeywords {
			if strings.Contains(trimmed, kw) {
				return true
			}
		}
		if serialCompanionFeatureRe.MatchString(trimmed) {
			return true
		}
	}
	return false
}

func isRelatedSerialCompanion(normFolder, normStem, rawStem, cleanedStem string) bool {
	if isSerialCompanionKeywordMatch(rawStem, cleanedStem) {
		return true
	}
	if normFolder != "" && normStem != "" {
		if normStem == normFolder || strings.Contains(normStem, normFolder) {
			return true
		}
		if len([]rune(normStem)) >= 2 && strings.Contains(normFolder, normStem) {
			return true
		}
	}
	return false
}

func stripLeadingFolderPrefix(cleanedStem, origFolder string) (string, bool) {
	target := normalizeCompactFold(origFolder)
	if target == "" || strings.TrimSpace(cleanedStem) == "" {
		return "", false
	}
	targetRunes := []rune(target)
	matched := 0
	endByte := -1
	for i, r := range cleanedStem {
		if unicode.IsSpace(r) {
			continue
		}
		folded := normalizeCompactFold(string(r))
		for _, fr := range folded {
			if matched >= len(targetRunes) || fr != targetRunes[matched] {
				return "", false
			}
			matched++
		}
		if matched == len(targetRunes) {
			endByte = i + utf8.RuneLen(r)
			break
		}
	}
	if endByte < 0 {
		return "", false
	}
	rest := strings.TrimLeft(cleanedStem[endByte:], " \t-_.·—–：:|/\\")
	return strings.TrimSpace(rest), true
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
	if minBytes > 0 && cleaner.IsVideo(f.Name) && f.Size < minBytes && IsPromotionalAdName(f.Name) {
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
) {
	for _, f := range files {
		if f.IsDir {
			continue
		}
		if _, ok := keptIDs[f.ID]; ok {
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
	classifyNonKeptFiles(plan, files, keptAll, minBytes, protectUnknown, isArticle, false)

	if len(plan.Moves) > 0 {
		plan.FileSize = sumMovedVideoFileSize(plan.Moves)
		plan.Quality = cleaner.ParseQualityFromNames(plan.Moves[0].Source.Name, entryName)
	}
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
	for _, kv := range keptVideos {
		vp := jav.ParseName(kv.entry.Name)
		if vp.HasChineseSub && !(kv.part == 3 && vp.Part == 0) {
			parsed.HasChineseSub = true
		}
		if vp.IsUncensored {
			parsed.IsUncensored = true
		}
		if parsed.Number == "" && vp.IsJAV && vp.Number != "" {
			parsed.IsJAV = true
			parsed.Number = vp.Number
			parsed.Confidence = vp.Confidence
		}
	}

	number := strings.TrimSpace(opts.OverrideNumber)
	if number != "" {
		if np := jav.ParseName(number); np.IsJAV && np.Number != "" {
			number = np.Number
			if np.HasChineseSub {
				parsed.HasChineseSub = true
			}
			if np.IsUncensored {
				parsed.IsUncensored = true
			}
		} else {
			number = strings.ToUpper(number)
		}
		parsed.IsJAV = true
		parsed.Number = number
	} else {
		number = parsed.Number
	}

	if number == "" && opts.AllowAI && opts.ExistingMovie == nil && advisor != nil && advisor.AssistJavEnabled() {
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

	suffix := jav.BuildSuffix(parsed, cfg.Jav)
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
	} else if opts.LiveScrape && cfg.Scraper.Enabled && scraperEng != nil && (number != "" || strings.TrimSpace(opts.ScrapeURL) != "" || strings.EqualFold(cat.Scraper, config.ScraperStashDB)) {
		scOpts := scraper.ScrapeOptions{
			Providers:    effectiveScraperProviders(cat, opts),
			Force:        strings.EqualFold(cat.Scraper, config.ScraperStashDB) || len(opts.Providers) > 0,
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
			res, err = scraperEng.ScrapeFilename(ctx, entry.Name, &scOpts)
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
			if res.Conflict {
				plan.Conflict = true
				plan.NeedsReview = true
				plan.Reason = firstNonEmpty(res.ConflictReason, "刮削候选存在冲突，请人工核对")
			}
		}
	} else if number == "" {
		plan.ScrapeErr = "未识别出日区番号"
	} else if !cfg.Scraper.Enabled {
		plan.ScrapeErr = "刮削引擎已禁用"
	}

	maxLen := cfg.Jav.MaxTitleLen
	if maxLen <= 0 {
		maxLen = 60
	}
	overrideTitle := sanitizeCNTitle(opts.OverrideTitle, maxLen)
	if overrideTitle != "" {
		if plan.Movie != nil {
			applyOverrideTitleToMovie(plan.Movie, overrideTitle)
		} else {
			plan.CleanTitle = overrideTitle
		}
	}

	dirTpl := strings.TrimSpace(cat.DirTemplate)
	if dirTpl == "" {
		dirTpl = cfg.Jav.DirTemplate
	}
	fileTpl := strings.TrimSpace(cat.FileTemplate)
	if fileTpl == "" {
		fileTpl = cfg.Jav.FileTemplate
	}

	meta := buildJavMeta(number, suffix, plan.Movie)
	if overrideTitle != "" {
		meta.Title = overrideTitle
	}
	plan.RelDir = jav.RenderDir(dirTpl, meta, cfg.Jav)
	plan.TargetDir = joinDisplayPath(categoryLibraryDirFallback(cfg, cat), plan.RelDir)

	usedTargetNames := make(map[string]struct{}, len(keptVideos)+len(subs))
	videoStemsByPart := make(map[int]string, len(keptVideos))
	firstVideoStem := ""

	for i, kv := range keptVideos {
		vMeta := meta
		vMeta.Part = jav.FormatPart(kv.part, cfg.Jav)
		ext := filepathExtLower(kv.entry.Name)
		targetName := jav.RenderFile(fileTpl, vMeta, ext, cfg.Jav)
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

	plan.RelDir = jav.RenderDir(dirTpl, meta, cfg.Jav)
	plan.TargetDir = joinDisplayPath(categoryLibraryDirFallback(cfg, cat), plan.RelDir)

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
	libDir := categoryLibraryDirFallback(cfg, cat)

	maxLen := cfg.Jav.MaxTitleLen
	if maxLen <= 0 {
		maxLen = 60
	}
	manualOverride := sanitizeCNTitle(opts.OverrideTitle, maxLen)
	allowAI := opts.AllowAI && manualOverride == ""

	// Special multi-file case: folder carries keywords while >= 2 qualifying videos are serial numbers (01.mp4, 02.mp4, P1, 第1集, 上/下...).
	if entry.IsDir && !cleaner.IsGenericDirName(entry.Name) && len(qualifyingVideos) >= 2 {
		type serialMatch struct {
			entry storage.Entry
			info  cleaner.SerialInfo
		}
		serialMatches := make([]serialMatch, 0, len(qualifyingVideos))
		companions := make([]storage.Entry, 0, len(qualifyingVideos))
		for _, v := range qualifyingVideos {
			si := cleaner.ParseSerialVideoWithOptions(v.Name, cfg.Words, cfg.Words.NormalizeSimplified)
			if si.IsSerial {
				serialMatches = append(serialMatches, serialMatch{entry: v, info: si})
			} else {
				companions = append(companions, v)
			}
		}

		if len(serialMatches) >= 2 {
			folderTitle := manualOverride
			if folderTitle == "" {
				folderTitle = cleanCNTitleWithAliases(entry.Name, maxLen, cfg.Words, opts.Aliases, opts.TrackAliasHits, opts.IncrementHit)
				if allowAI && advisor != nil && advisor.Enabled() && len([]rune(strings.ReplaceAll(folderTitle, " ", ""))) < 4 {
					if refined, err := advisor.RefineTitle(ctx, []string{entry.Name}, folderTitle); err == nil {
						if sanitized := sanitizeCNTitle(refined, maxLen); sanitized != "" {
							folderTitle = sanitized
							plan.AiUsed = true
						}
					}
				}
				folderTitle = sanitizeCNTitle(folderTitle, maxLen)
			}
			if folderTitle != "" {
				sort.SliceStable(serialMatches, func(i, j int) bool {
					if serialMatches[i].info.Order != serialMatches[j].info.Order {
						return serialMatches[i].info.Order < serialMatches[j].info.Order
					}
					return serialMatches[i].entry.Name < serialMatches[j].entry.Name
				})

				maxOrder := 0
				for _, sm := range serialMatches {
					if !sm.info.CustomLabel && sm.info.Order > maxOrder {
						maxOrder = sm.info.Order
					}
				}
				padWidth := 2
				if maxOrder >= 100 {
					padWidth = 3
				}

				plan.CleanTitle = folderTitle
				plan.RelDir = folderTitle
				plan.TargetDir = joinDisplayPath(libDir, plan.RelDir)

				usedNames := make(map[string]struct{}, len(qualifyingVideos))
				keptIDs := make(map[string]struct{}, len(qualifyingVideos))
				plan.Moves = make([]fileMovePlan, 0, len(qualifyingVideos))
				targetStemBySrcNameLower := make(map[string]string, len(qualifyingVideos))
				targetStemBySrcStemLower := make(map[string]string, len(qualifyingVideos))
				targetStemBySerialKey := make(map[string]string, len(serialMatches))
				folderTargetStem := ""

				recordMovedVideo := func(src storage.Entry, targetFile string, si *cleaner.SerialInfo) {
					ext := filepathExtLower(targetFile)
					targetStem := strings.TrimSuffix(targetFile, ext)
					srcExt := filepathExtLower(src.Name)
					srcStem := strings.TrimSuffix(src.Name, srcExt)
					targetStemBySrcNameLower[strings.ToLower(src.Name)] = targetStem
					if srcStem != "" {
						targetStemBySrcStemLower[strings.ToLower(srcStem)] = targetStem
					}
					if si != nil {
						if k := serialInfoMatchKey(*si); k != "" {
							targetStemBySerialKey[k] = targetStem
						}
					}
					if strings.EqualFold(targetStem, folderTitle) && folderTargetStem == "" {
						folderTargetStem = targetStem
					}
				}

				for _, sm := range serialMatches {
					label := cleaner.FormatSerialLabel(sm.info, padWidth)
					ext := filepathExtLower(sm.entry.Name)
					fileStem := sanitizeCNTitle(folderTitle+" "+label, maxLen+len([]rune(label))+1)
					if fileStem == "" {
						fileStem = label
					}
					targetFile := deduplicateFileName(fileStem+ext, usedNames)
					usedNames[strings.ToLower(targetFile)] = struct{}{}
					keptIDs[sm.entry.ID] = struct{}{}
					plan.Moves = append(plan.Moves, fileMovePlan{
						Source:     sm.entry,
						TargetName: targetFile,
					})
					siCopy := sm.info
					recordMovedVideo(sm.entry, targetFile, &siCopy)
				}

				minBytes := int64(cfg.Engine.MinVideoMB) * 1024 * 1024
				if minBytes < 0 {
					minBytes = 0
				}

				// Include only related or bonus/extra companion qualifying videos in the same serial collection.
				// Unrelated feature videos remain unkept and are routed to ProtectedFiles for manual review.
				fullFolderTitle := sanitizeCNTitle(
					cleanCNTitleWithAliases(entry.Name, maxLen+24, cfg.Words, opts.Aliases, false, nil),
					maxLen+24,
				)
				normFolder := normalizeCompactFold(folderTitle)
				normFullFolder := normalizeCompactFold(fullFolderTitle)
				if len(companions) > 0 {
					sort.SliceStable(companions, func(i, j int) bool {
						return companions[i].Name < companions[j].Name
					})
					for _, v := range companions {
						if v.Size < minBytes {
							continue
						}
						ext := filepathExtLower(v.Name)
						rawStem := strings.TrimSpace(v.Name)
						if ext != "" && len(rawStem) > len(ext) && strings.EqualFold(rawStem[len(rawStem)-len(ext):], ext) {
							rawStem = rawStem[:len(rawStem)-len(ext)]
						}
						cleanedStem := sanitizeCNTitle(
							cleanCNTitleWithAliases(rawStem, maxLen+24, cfg.Words, opts.Aliases, opts.TrackAliasHits, opts.IncrementHit),
							maxLen+24,
						)
						normStem := normalizeCompactFold(cleanedStem)

						if !isRelatedSerialCompanion(normFolder, normStem, rawStem, cleanedStem) &&
							!isRelatedSerialCompanion(normFullFolder, normStem, rawStem, cleanedStem) {
							continue
						}

						keywordMatch := isSerialCompanionKeywordMatch(rawStem, cleanedStem)
						var targetBase string
						switch {
						case cleanedStem == "" || normStem == "" || normStem == normFolder ||
							(normFullFolder != "" && normStem == normFullFolder) ||
							(!keywordMatch && strings.Contains(normFolder, normStem)):
							targetBase = folderTitle
						case manualOverride != "" && normFullFolder != "" && normFullFolder != normFolder:
							suffix, stripped := stripLeadingFolderPrefix(cleanedStem, fullFolderTitle)
							if !stripped {
								if rawOrig := sanitizeCNTitle(entry.Name, maxLen+24); rawOrig != "" && rawOrig != fullFolderTitle {
									suffix, stripped = stripLeadingFolderPrefix(cleanedStem, rawOrig)
								}
							}
							switch {
							case stripped && suffix == "":
								targetBase = folderTitle
							case stripped:
								targetBase = sanitizeCNTitle(folderTitle+" "+suffix, maxLen+24)
							case !keywordMatch && strings.Contains(normFullFolder, normStem):
								targetBase = folderTitle
							case normFolder != "" && strings.Contains(normStem, normFolder):
								targetBase = cleanedStem
							default:
								targetBase = sanitizeCNTitle(folderTitle+" "+cleanedStem, maxLen+24)
							}
						case normFolder != "" && strings.Contains(normStem, normFolder):
							// Keep cleanedStem intact so subtitles such as "幕后花絮"/"彩蛋" are preserved.
							targetBase = cleanedStem
						default:
							targetBase = sanitizeCNTitle(folderTitle+" "+cleanedStem, maxLen+24)
						}
						if targetBase == "" {
							targetBase = cleanedStem
						}
						if targetBase == "" {
							targetBase = folderTitle
						}
						targetFile := deduplicateFileName(targetBase+ext, usedNames)
						usedNames[strings.ToLower(targetFile)] = struct{}{}
						keptIDs[v.ID] = struct{}{}
						plan.Moves = append(plan.Moves, fileMovePlan{
							Source:     v,
							TargetName: targetFile,
						})
						recordMovedVideo(v, targetFile, nil)
					}
				}

				// Match and move external subtitles alongside serial/companion videos.
				if effectiveKeepSubtitles(cfg, cat) {
					var subCandidates []storage.Entry
					var rawSubNames []string
					for _, f := range files {
						if f.IsDir {
							continue
						}
						if _, ok := keptIDs[f.ID]; ok {
							continue
						}
						if jav.ParseSubtitle(f.Name).IsSub || subtitle.ParseSubtitleFile(f.Name).IsSubtitle {
							subCandidates = append(subCandidates, f)
							rawSubNames = append(rawSubNames, f.Name)
						}
					}
					if len(subCandidates) > 0 {
						movedVideoNames := make([]string, 0, len(plan.Moves))
						for _, m := range plan.Moves {
							if cleaner.IsVideo(m.Source.Name) {
								movedVideoNames = append(movedVideoNames, m.Source.Name)
							}
						}
						bestVideoBySub := make(map[string]string, len(subCandidates))
						bestScoreBySub := make(map[string]int, len(subCandidates))
						for _, p := range subtitle.Match(movedVideoNames, rawSubNames) {
							if prev, ok := bestScoreBySub[p.Subtitle]; !ok || p.Score > prev {
								bestScoreBySub[p.Subtitle] = p.Score
								bestVideoBySub[p.Subtitle] = p.Video
							}
						}
						sort.SliceStable(subCandidates, func(i, j int) bool {
							if subCandidates[i].Size != subCandidates[j].Size {
								return subCandidates[i].Size > subCandidates[j].Size
							}
							return subCandidates[i].Name < subCandidates[j].Name
						})
						keptSubCount := 0
						for _, sf := range subCandidates {
							javSub := jav.ParseSubtitle(sf.Name)
							subInfo := subtitle.ParseSubtitleFile(sf.Name)
							if javSub.LangSuffix == "" && subInfo.Lang != "" {
								if normTag := jav.ParseSubtitle("x." + subInfo.Lang + ".srt").LangSuffix; normTag != "" {
									javSub.LangSuffix = normTag
								}
							}
							ext := filepathExtLower(sf.Name)
							rawSubStem := strings.TrimSuffix(sf.Name, ext)

							matchedStem := ""
							if subInfo.Stem != "" {
								matchedStem = targetStemBySrcStemLower[strings.ToLower(strings.TrimSpace(subInfo.Stem))]
							}
							if matchedStem == "" && rawSubStem != "" {
								matchedStem = targetStemBySrcStemLower[strings.ToLower(strings.TrimSpace(rawSubStem))]
							}
							if matchedStem == "" {
								if vidName := bestVideoBySub[sf.Name]; vidName != "" {
									matchedStem = targetStemBySrcNameLower[strings.ToLower(vidName)]
								}
							}
							if matchedStem == "" && subInfo.Stem != "" {
								si := cleaner.ParseSerialVideoWithOptions(subInfo.Stem+".mp4", cfg.Words, cfg.Words.NormalizeSimplified)
								if k := serialInfoMatchKey(si); k != "" {
									matchedStem = targetStemBySerialKey[k]
								}
							}
							if matchedStem == "" && subInfo.Stem != "" {
								normSubStem := normalizeCompactFold(sanitizeCNTitle(
									cleanCNTitleWithAliases(subInfo.Stem, maxLen+24, cfg.Words, opts.Aliases, false, nil),
									maxLen+24,
								))
								if normSubStem != "" && (normSubStem == normFolder || (normFullFolder != "" && normSubStem == normFullFolder)) {
									matchedStem = folderTargetStem
									if matchedStem == "" && len(plan.Moves) > 0 {
										firstExt := filepathExtLower(plan.Moves[0].TargetName)
										matchedStem = strings.TrimSuffix(plan.Moves[0].TargetName, firstExt)
									}
								}
							}
							if matchedStem == "" {
								continue
							}
							subTarget := jav.RenderSubtitleName(matchedStem, javSub, ext)
							if _, exists := usedNames[strings.ToLower(subTarget)]; exists {
								// Smaller same-language duplicate for an already-matched video is superseded,
								// not an unmatched subtitle; mark handled and queue in plan.Junk so destructive
								// move/reorganize modes delete it cleanly without leaving a residual source dir.
								keptIDs[sf.ID] = struct{}{}
								plan.Junk = append(plan.Junk, sf)
								plan.markSupersededSub(sf.ID)
								continue
							}
							usedNames[strings.ToLower(subTarget)] = struct{}{}
							keptIDs[sf.ID] = struct{}{}
							keptSubCount++
							plan.Moves = append(plan.Moves, fileMovePlan{
								Source:     sf,
								TargetName: subTarget,
							})
						}
						plan.HasLocalSub = keptSubCount > 0
					}
				}

				classifyNonKeptFiles(plan, files, keptIDs, minBytes, cfg.Engine.ProtectUnknownFiles, opts.Article != nil, false)
				plan.FileSize = sumMovedVideoFileSize(plan.Moves)
				for i := range plan.Moves {
					if cleaner.IsVideo(plan.Moves[i].Source.Name) {
						plan.Quality = cleaner.ParseQualityFromNames(plan.Moves[i].Source.Name, entry.Name)
						break
					}
				}
				return plan, nil
			}
		}
	}

	videoNames := make([]string, len(qualifyingVideos))
	for i, v := range qualifyingVideos {
		videoNames[i] = v.Name
	}
	partMap := jav.DetectFolderParts(videoNames)
	if cfg.Jav.KeepMultiParts && len(partMap) >= 2 {
		keptVideos, keptVideoIDs, subs := selectKeptVideosAndSubs(files, qualifyingVideos, cfg, cat)
		if len(keptVideos) >= 2 {
			titleSrc := entry.Name
			if entry.IsDir && len(keptVideos) > 0 {
				titleSrc = cleaner.ChooseTitleSource(entry.Name, keptVideos[0].entry.Name)
			} else if !entry.IsDir {
				titleSrc = stripTrailingPartTag(entry.Name)
			}
			cleanTitle := manualOverride
			if cleanTitle == "" {
				cleanTitle = cleanCNTitleWithAliases(titleSrc, maxLen, cfg.Words, opts.Aliases, opts.TrackAliasHits, opts.IncrementHit)
				cleanTitle = sanitizeCNTitle(cleanTitle, maxLen)
				if cleanTitle == "" {
					cleanTitle = "未命名视频"
				}
			}
			plan.CleanTitle = cleanTitle
			plan.RelDir = cleanTitle
			plan.TargetDir = joinDisplayPath(libDir, plan.RelDir)

			usedTargetNames := make(map[string]struct{}, len(keptVideos)+len(subs))
			videoStemsByPart := make(map[int]string, len(keptVideos))
			firstVideoStem := ""
			for i, kv := range keptVideos {
				ext := filepathExtLower(kv.entry.Name)
				partTag := jav.FormatPart(kv.part, cfg.Jav)
				targetName := deduplicateFileName(cleanTitle+partTag+ext, usedTargetNames)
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
			minBytes := int64(cfg.Engine.MinVideoMB) * 1024 * 1024
			if minBytes < 0 {
				minBytes = 0
			}
			appendSubtitlesAndCollectJunk(plan, entry.Name, files, keptVideoIDs, len(keptVideos), subs, usedTargetNames, firstVideoStem, videoStemsByPart, minBytes, cfg.Engine.ProtectUnknownFiles, opts.Article != nil)
			return plan, nil
		}
	}

	mainIdx := 0
	if allowAI && len(qualifyingVideos) >= 2 && advisor != nil && advisor.Enabled() {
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

	mainVideo := qualifyingVideos[mainIdx]
	titleSrc := mainVideo.Name
	if entry.IsDir {
		titleSrc = cleaner.ChooseTitleSource(entry.Name, mainVideo.Name)
	}

	cleanTitle := manualOverride
	if cleanTitle == "" {
		cleanTitle = cleanCNTitleWithAliases(titleSrc, maxLen, cfg.Words, opts.Aliases, opts.TrackAliasHits, opts.IncrementHit)

		if allowAI && advisor != nil && advisor.Enabled() {
			trimmedBody := strings.ReplaceAll(strings.TrimSpace(cleanTitle), " ", "")
			if len([]rune(trimmedBody)) < 4 {
				origNames := collectUniqueNames(entry.Name, mainVideo.Name)
				if refined, err := advisor.RefineTitle(ctx, origNames, cleanTitle); err == nil {
					sanitized := sanitizeCNTitle(refined, maxLen)
					if sanitized != "" {
						cleanTitle = sanitized
						plan.AiUsed = true
					}
				}
			}
		}

		cleanTitle = sanitizeCNTitle(cleanTitle, maxLen)
		if cleanTitle == "" {
			cleanTitle = "未命名视频"
		}
	}

	plan.CleanTitle = cleanTitle
	plan.RelDir = cleanTitle
	plan.TargetDir = joinDisplayPath(libDir, plan.RelDir)

	ext := filepathExtLower(mainVideo.Name)
	targetFile := cleanTitle + ext
	plan.Moves = []fileMovePlan{{
		Source:     mainVideo,
		TargetName: targetFile,
	}}
	plan.FileSize = mainVideo.Size
	plan.Quality = cleaner.ParseQualityFromNames(mainVideo.Name, entry.Name)

	minBytes := int64(cfg.Engine.MinVideoMB) * 1024 * 1024
	if minBytes < 0 {
		minBytes = 0
	}
	classifyNonKeptFiles(plan, files, map[string]struct{}{mainVideo.ID: {}}, minBytes, cfg.Engine.ProtectUnknownFiles, opts.Article != nil, false)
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
	libDir := categoryLibraryDirFallback(cfg, cat)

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
	plan.RelDir = archiveTitle
	plan.TargetDir = joinDisplayPath(libDir, plan.RelDir)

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
	classifyNonKeptFiles(plan, files, keptIDs, minBytes, cfg.Engine.ProtectUnknownFiles, opts.Article != nil, false)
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
