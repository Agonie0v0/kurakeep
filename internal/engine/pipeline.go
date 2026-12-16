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

	"github.com/Agonie0v0/kurakeep/internal/ai"
	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/metatube"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/tpdb"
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
	Movie          *metatube.MovieInfo
	Candidates     []metatube.MovieSearchResult
	ScrapeErr      string
	CleanTitle     string
	AiUsed         bool
	Reason         string
	FileSize       int64
	Quality        cleaner.QualityInfo
	SourceParentID string
}

type scrapedPayload struct {
	Movie      *metatube.MovieInfo          `json:"movie,omitempty"`
	Candidates []metatube.MovieSearchResult `json:"candidates,omitempty"`
}

type planOptions struct {
	Article        *articleSource
	OverrideType   string // "", "jav", "cn", or any configured category ID
	OverrideNumber string
	OverrideTitle  string
	LiveScrape     bool
	ExistingMovie  *metatube.MovieInfo
	ExistingCands  []metatube.MovieSearchResult
	AllowAI        bool
	Aliases        []cleaner.TitleAlias
	TrackAliasHits bool
	IncrementHit   func(pattern string)
	SourceParentID string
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
	mtClient *metatube.Client,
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
	switch strings.ToLower(strings.TrimSpace(cat.Pipeline)) {
	case config.PipelineScrape:
		if strings.EqualFold(strings.TrimSpace(cat.Scraper), config.ScraperTPDB) {
			plan, err = buildTPDBPlan(ctx, entry, files, qualifyingVideos, cfg, cat, advisor, opts, plan)
		} else {
			plan, err = buildMetaTubePlan(ctx, entry, files, qualifyingVideos, clf.ParsedJAV, cfg, cat, mtClient, advisor, opts, plan)
		}
	case config.PipelineArchive:
		plan, err = buildArchivePlan(ctx, entry, files, qualifyingVideos, cfg, cat, opts, plan)
	default:
		plan, err = buildCleanPlan(ctx, entry, files, qualifyingVideos, cfg, cat, advisor, opts, plan)
	}
	if err == nil && opts.Article != nil {
		checkArticlePlan(plan, cat, entry.Name, qualifyingVideos)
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
			Scraper:      config.ScraperMetaTube,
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

func selectKeptVideosAndSubs(
	files []storage.Entry,
	qualifyingVideos []storage.Entry,
	javCfg config.JavConfig,
) ([]keptVideo, map[string]struct{}, []subEntry) {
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
	for _, kv := range keptVideos {
		keptVideoIDs[kv.entry.ID] = struct{}{}
	}

	var subs []subEntry
	if javCfg.KeepSubtitles {
		allNames := make([]string, 0, len(keptVideos)+len(files))
		for _, kv := range keptVideos {
			allNames = append(allNames, kv.entry.Name)
		}
		for _, f := range files {
			if !f.IsDir && jav.ParseSubtitle(f.Name).IsSub {
				allNames = append(allNames, f.Name)
			}
		}
		folderParts := jav.DetectFolderParts(allNames)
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
			subs = append(subs, subEntry{entry: f, info: si, part: p})
		}
	}

	return keptVideos, keptVideoIDs, subs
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
) {
	keptSubIDs := make(map[string]struct{}, len(subs))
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
			continue
		}
		usedTargetNames[strings.ToLower(subName)] = struct{}{}
		keptSubIDs[s.entry.ID] = struct{}{}
		plan.Moves = append(plan.Moves, fileMovePlan{
			Source:     s.entry,
			TargetName: subName,
		})
	}

	for _, f := range files {
		if f.IsDir {
			continue
		}
		if _, ok := keptVideoIDs[f.ID]; ok {
			continue
		}
		if _, ok := keptSubIDs[f.ID]; ok {
			continue
		}
		plan.Junk = append(plan.Junk, f)
	}

	if len(plan.Moves) > 0 {
		plan.FileSize = plan.Moves[0].Source.Size
		plan.Quality = cleaner.ParseQualityFromNames(plan.Moves[0].Source.Name, entryName)
	}
}

func buildMetaTubePlan(
	ctx context.Context,
	entry storage.Entry,
	files []storage.Entry,
	qualifyingVideos []storage.Entry,
	parsed jav.ParseResult,
	cfg config.AppConfig,
	cat config.CategoryConfig,
	mtClient *metatube.Client,
	advisor *ai.Advisor,
	opts planOptions,
	plan *resourcePlan,
) (*resourcePlan, error) {
	plan.MediaType = cat.ID
	keptVideos, keptVideoIDs, subs := selectKeptVideosAndSubs(files, qualifyingVideos, cfg.Jav)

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

	// Resolve MetaTube movie metadata.
	plan.Candidates = opts.ExistingCands
	if opts.ExistingMovie != nil {
		m := *opts.ExistingMovie
		plan.Movie = &m
	} else if opts.LiveScrape && cfg.MetaTube.Enabled && number != "" && mtClient != nil {
		res, err := mtClient.ScrapeByNumber(ctx, number, cfg.MetaTube)
		if err != nil {
			if ctx.Err() != nil {
				return nil, &storage.StopRunError{Message: "任务已取消", Err: ctx.Err()}
			}
			plan.ScrapeErr = err.Error()
		} else if res != nil {
			m := res.Movie
			plan.Movie = &m
			plan.Candidates = res.Candidates
		}
	} else if number == "" {
		plan.ScrapeErr = "未识别出日区番号"
	} else if !cfg.MetaTube.Enabled {
		plan.ScrapeErr = "MetaTube 已禁用"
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

	appendSubtitlesAndCollectJunk(plan, entry.Name, files, keptVideoIDs, len(keptVideos), subs, usedTargetNames, firstVideoStem, videoStemsByPart)
	return plan, nil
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
	keptVideos, keptVideoIDs, subs := selectKeptVideosAndSubs(files, qualifyingVideos, cfg.Jav)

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

		client := tpdb.NewClient(cfg.TPDB.BaseURL, cfg.TPDB.APIKey, time.Duration(cfg.TPDB.TimeoutSec)*time.Second)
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
			m := res.Movie
			plan.Movie = &m
			plan.Candidates = res.Candidates
		}
	}

	var meta jav.Meta
	if plan.Movie != nil {
		num := strings.TrimSpace(plan.Movie.Number)
		if num == "" {
			num = strings.TrimSpace(plan.Movie.ID)
		}
		plan.Number = num
		plan.CleanTitle = strings.TrimSpace(plan.Movie.Title)
		meta = buildJavMeta(num, "", plan.Movie)
	} else {
		fallbackTitle := sanitizeCNTitle(opts.OverrideTitle, maxLen)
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

	appendSubtitlesAndCollectJunk(plan, entry.Name, files, keptVideoIDs, len(keptVideos), subs, usedTargetNames, firstVideoStem, videoStemsByPart)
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
		for _, v := range qualifyingVideos {
			si := cleaner.ParseSerialVideoWithOptions(v.Name, cfg.Words, cfg.Words.NormalizeSimplified)
			if si.IsSerial {
				serialMatches = append(serialMatches, serialMatch{entry: v, info: si})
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

				usedNames := make(map[string]struct{}, len(serialMatches))
				keptIDs := make(map[string]struct{}, len(serialMatches))
				plan.Moves = make([]fileMovePlan, 0, len(serialMatches))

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
				}

				for _, f := range files {
					if f.IsDir {
						continue
					}
					if _, ok := keptIDs[f.ID]; ok {
						continue
					}
					plan.Junk = append(plan.Junk, f)
				}
				if len(plan.Moves) > 0 {
					plan.FileSize = plan.Moves[0].Source.Size
					plan.Quality = cleaner.ParseQualityFromNames(plan.Moves[0].Source.Name, entry.Name)
				}
				return plan, nil
			}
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

	for _, f := range files {
		if f.IsDir || f.ID == mainVideo.ID {
			continue
		}
		plan.Junk = append(plan.Junk, f)
	}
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
		if jav.ParseSubtitle(f.Name).IsSub {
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
		plan.Junk = append(plan.Junk, f)
	}

	if len(plan.Moves) > 0 {
		plan.FileSize = plan.Moves[0].Source.Size
		plan.Quality = cleaner.ParseQualityFromNames(plan.Moves[0].Source.Name, entry.Name)
	}
	return plan, nil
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

func buildJavMeta(number, suffix string, movie *metatube.MovieInfo) jav.Meta {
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

func marshalScrapedPayload(movie *metatube.MovieInfo, cands []metatube.MovieSearchResult) string {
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

func unmarshalScrapedPayload(raw string) (*metatube.MovieInfo, []metatube.MovieSearchResult) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var payload scrapedPayload
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil, nil
	}
	return payload.Movie, payload.Candidates
}

func isCancelError(ctx context.Context, err error) bool {
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
