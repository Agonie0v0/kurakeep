package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
	"github.com/Agonie0v0/kurakeep/internal/translator"
)

const (
	maxBatchMatchSubtitleItems  = 30
	errTranslatorNotEnabledText = "尚未启用翻译器，请先在「刮削中心 → 翻译与映射」配置翻译器"
)

var allBuiltinSubtitleProviders = []string{
	"subtitlecat",
	"xunlei",
	"github",
	"local_dir",
}

var (
	sharedGHSubMu   sync.Mutex
	sharedGHSubKey  string
	sharedGHSubProv *subtitle.GitHubRepoProvider

	sharedLocalSubMu   sync.Mutex
	sharedLocalSubKey  string
	sharedLocalSubProv *subtitle.LocalDirProvider
)

// SubtitleFileView describes one indexed or discovered subtitle file on a media item.
type SubtitleFileView struct {
	ID            int64  `json:"id"`
	MediaItemID   int64  `json:"media_item_id"`
	FileName      string `json:"file_name"`
	FilePath      string `json:"file_path"`
	StorageFileID string `json:"storage_file_id"`
	Size          int64  `json:"size"`
	Part          int    `json:"part"`
	Lang          string `json:"lang"`
	Format        string `json:"format,omitempty"`
	Translated    bool   `json:"translated,omitempty"`
	StrmSynced    bool   `json:"strm_synced,omitempty"`
}

// SubtitlePreview contains safely decoded (UTF-8/UTF-16/GBK) subtitle preview lines and full UTF-8 text.
type SubtitlePreview struct {
	File       SubtitleFileView  `json:"file"`
	Encoding   subtitle.Encoding `json:"encoding"`
	Format     string            `json:"format"`
	Lines      []string          `json:"lines"`
	TotalLines int               `json:"total_lines"`
	Truncated  bool              `json:"truncated"`
	Cues       int               `json:"cues"`
	Text       string            `json:"text"`
}

// SubtitleSearchQuery specifies search hints for online subtitle lookup.
type SubtitleSearchQuery struct {
	Number    string   `json:"number"`
	Title     string   `json:"title"`
	Langs     []string `json:"langs"`
	Providers []string `json:"providers"`
	Part      int      `json:"part"`
	Year      int      `json:"year"`
}

// SubtitleDownloadOptions tunes how a downloaded online subtitle is named and delivered.
type SubtitleDownloadOptions struct {
	Part            int    `json:"part"`
	OverwritePolicy string `json:"overwrite_policy"`
	TranslateMode   string `json:"translate_mode"`
	SyncStrm        *bool  `json:"sync_strm"`
}

// SubtitleProviderInfo describes the availability and metadata of a configured subtitle source.
type SubtitleProviderInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	Enabled     bool   `json:"enabled"`
	Configured  bool   `json:"configured"`
	RequiresKey bool   `json:"requires_key"`
	Description string `json:"description"`
}

// SubtitleProvidersResponse summarizes subtitle providers and translator settings for the UI.
type SubtitleProvidersResponse struct {
	OnlineEnabled      bool                   `json:"online_enabled"`
	TranslatorEnabled  bool                   `json:"translator_enabled"`
	TranslatorProvider string                 `json:"translator_provider"`
	AutoTranslate      bool                   `json:"auto_translate"`
	TranslateMode      string                 `json:"translate_mode"`
	PreferredLangs     []string               `json:"preferred_langs"`
	Providers          []SubtitleProviderInfo `json:"providers"`
}

// SubtitleMatchedMedia identifies a local library media item matched during standalone subtitle search.
type SubtitleMatchedMedia struct {
	ID          int64  `json:"id"`
	Number      string `json:"number"`
	Title       string `json:"title"`
	CategoryID  string `json:"category_id"`
	HasSubtitle bool   `json:"has_subtitle"`
	TargetDir   string `json:"target_dir"`
	Year        int    `json:"year,omitempty"`
}

// SubtitleStandaloneSearchResponse is returned by the standalone subtitle center search API.
type SubtitleStandaloneSearchResponse struct {
	Items            []subtitle.Result      `json:"items"`
	Warnings         []string               `json:"warnings"`
	QueriedProviders []string               `json:"queried_providers"`
	NumberVariants   []string               `json:"number_variants"`
	MatchedMedia     []SubtitleMatchedMedia `json:"matched_media"`
}

// SubtitleOnlinePreview contains a decoded preview of an online subtitle candidate.
type SubtitleOnlinePreview struct {
	Filename   string   `json:"filename"`
	Encoding   string   `json:"encoding"`
	Format     string   `json:"format"`
	Lines      []string `json:"lines"`
	TotalLines int      `json:"total_lines"`
	Truncated  bool     `json:"truncated"`
	Cues       int      `json:"cues"`
	Size       int      `json:"size"`
}

// SubtitleBatchMatchRequest configures batch online subtitle matching for multiple library items.
type SubtitleBatchMatchRequest struct {
	ItemIDs         []int64  `json:"item_ids"`
	Providers       []string `json:"providers"`
	Langs           []string `json:"langs"`
	AutoTranslate   bool     `json:"auto_translate"`
	TranslateMode   string   `json:"translate_mode"`
	OverwritePolicy string   `json:"overwrite_policy"`
}

// SubtitleBackfillAllRequest configures full-library async missing subtitle backfill.
type SubtitleBackfillAllRequest struct {
	CategoryID      string   `json:"category_id"`
	RootID          int64    `json:"root_id"`
	Providers       []string `json:"providers"`
	Langs           []string `json:"langs"`
	AutoTranslate   bool     `json:"auto_translate"`
	TranslateMode   string   `json:"translate_mode"`
	OverwritePolicy string   `json:"overwrite_policy"`
	SyncStrm        *bool    `json:"sync_strm"`
	IntervalMS      int      `json:"interval_ms,omitempty"` // 默认 400ms，测试可设 <0 跳过等待或显式传值
}

type subtitleMatchOptions struct {
	Providers       []string
	Langs           []string
	AutoTranslate   bool
	TranslateMode   string
	OverwritePolicy string
	SyncStrm        *bool
}

// SubtitleBatchMatchItemResult records the outcome of matching a single library item.
type SubtitleBatchMatchItemResult struct {
	ItemID     int64  `json:"item_id"`
	Number     string `json:"number"`
	Title      string `json:"title"`
	Status     string `json:"status"` // ok | not_found | skipped | failed
	FileName   string `json:"file_name,omitempty"`
	Provider   string `json:"provider,omitempty"`
	Lang       string `json:"lang,omitempty"`
	Translated bool   `json:"translated,omitempty"`
	StrmSynced bool   `json:"strm_synced,omitempty"`
	Error      string `json:"error,omitempty"`
}

// SubtitleBatchMatchResponse aggregates results across a batch subtitle match request.
type SubtitleBatchMatchResponse struct {
	Total     int                            `json:"total"`
	Succeeded int                            `json:"succeeded"`
	Failed    int                            `json:"failed"`
	Skipped   int                            `json:"skipped"`
	Results   []SubtitleBatchMatchItemResult `json:"results"`
}

func cleanNonEmptyStrings(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func sharedGitHubSubtitleProvider(repos []string, token, rawBaseURL, proxyURL string) *subtitle.GitHubRepoProvider {
	cleanRepos := cleanNonEmptyStrings(repos)
	cleanToken := strings.TrimSpace(token)
	cleanRaw := strings.TrimRight(strings.TrimSpace(rawBaseURL), "/")
	cleanProxy := strings.TrimSpace(proxyURL)

	keyBytes, _ := json.Marshal(struct {
		Repos      []string `json:"r"`
		Token      string   `json:"t"`
		RawBaseURL string   `json:"b"`
		ProxyURL   string   `json:"p"`
	}{
		Repos:      cleanRepos,
		Token:      cleanToken,
		RawBaseURL: cleanRaw,
		ProxyURL:   cleanProxy,
	})
	key := string(keyBytes)

	sharedGHSubMu.Lock()
	defer sharedGHSubMu.Unlock()
	if sharedGHSubProv != nil && sharedGHSubKey == key {
		return sharedGHSubProv
	}
	gp := subtitle.NewGitHubRepoProvider(cleanRepos, cleanToken)
	gp.RawBaseURL = cleanRaw
	gp.ProxyURL = cleanProxy
	sharedGHSubKey = key
	sharedGHSubProv = gp
	return gp
}

func sharedLocalDirSubtitleProvider(dirs []string) *subtitle.LocalDirProvider {
	cleanDirs := cleanNonEmptyStrings(dirs)
	keyBytes, _ := json.Marshal(cleanDirs)
	key := string(keyBytes)

	sharedLocalSubMu.Lock()
	defer sharedLocalSubMu.Unlock()
	if sharedLocalSubProv != nil && sharedLocalSubKey == key {
		return sharedLocalSubProv
	}
	lp := subtitle.NewLocalDirProvider(cleanDirs)
	sharedLocalSubKey = key
	sharedLocalSubProv = lp
	return lp
}

// BuildSubtitleRegistry builds a *subtitle.Registry from cfg.Subtitle.
// When forceOnline is false, both cfg.Subtitle.Enabled and cfg.Subtitle.OnlineEnabled must be true.
func BuildSubtitleRegistry(cfg config.AppConfig, forceOnline bool) *subtitle.Registry {
	reg := subtitle.NewRegistry()
	sc := cfg.Subtitle
	if !forceOnline && (!sc.Enabled || !sc.OnlineEnabled) {
		return reg
	}
	providers := sc.OnlineProviders
	if len(providers) == 0 && forceOnline {
		providers = allBuiltinSubtitleProviders
	}
	proxyURL := strings.TrimSpace(cfg.Scraper.ProxyURL)
	seen := make(map[string]bool, len(providers))
	for _, p := range providers {
		id := strings.ToLower(strings.TrimSpace(p))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		switch id {
		case "subtitlecat":
			sp := subtitle.NewSubtitleCatProvider(sc.SubtitleCatBaseURL)
			sp.ProxyURL = proxyURL
			reg.Register(sp)
		case "xunlei":
			xp := subtitle.NewXunleiProvider(sc.XunleiBaseURL)
			xp.ProxyURL = proxyURL
			reg.Register(xp)
		case "github":
			if cleanRepos := cleanNonEmptyStrings(sc.GitHubRepos); len(cleanRepos) > 0 {
				gp := sharedGitHubSubtitleProvider(cleanRepos, sc.GitHubToken, sc.GitHubRawBaseURL, proxyURL)
				reg.Register(gp)
			}
		case "local_dir":
			if cleanDirs := cleanNonEmptyStrings(sc.LocalDirs); len(cleanDirs) > 0 {
				lp := sharedLocalDirSubtitleProvider(cleanDirs)
				reg.Register(lp)
			}
		}
	}
	for _, cs := range sc.CustomSources {
		if !cs.Enabled || strings.TrimSpace(cs.URLTemplate) == "" {
			continue
		}
		name := firstNonEmpty(cs.ID, cs.Name, "custom")
		cp := subtitle.NewCustomProvider(name, strings.TrimSpace(cs.URLTemplate))
		if len(cs.Headers) > 0 {
			cp.Headers = maps.Clone(cs.Headers)
		}
		cp.ListPath = strings.TrimSpace(cs.ListPath)
		cp.Fields = subtitle.CustomFields{
			ID:        strings.TrimSpace(cs.FieldID),
			Title:     strings.TrimSpace(cs.FieldTitle),
			Lang:      strings.TrimSpace(cs.FieldLang),
			Filename:  strings.TrimSpace(cs.FieldFile),
			URL:       strings.TrimSpace(cs.FieldURL),
			Downloads: strings.TrimSpace(cs.FieldDL),
		}
		cp.ProxyURL = proxyURL
		reg.Register(cp)
	}
	return reg
}

// DefaultSubtitleRegistry builds a *subtitle.Registry from cfg.Subtitle honoring Enabled && OnlineEnabled.
func DefaultSubtitleRegistry(cfg config.AppConfig) *subtitle.Registry {
	return BuildSubtitleRegistry(cfg, false)
}

// BuildSubtitleTranslator builds a *translator.Translator configured for subtitle translation.
// It reuses cfg.Translator settings and overrides TargetLang to "zh-TW" for zh-Hant or "zh-CN" otherwise.
func BuildSubtitleTranslator(cfg config.AppConfig, translateMode string) *translator.Translator {
	if !cfg.Translator.Enabled {
		return nil
	}
	copyCfg := cfg.Clone()
	if strings.EqualFold(strings.TrimSpace(translateMode), subtitle.TranslateModeZhHant) {
		copyCfg.Translator.TargetLang = "zh-TW"
	} else {
		copyCfg.Translator.TargetLang = "zh-CN"
	}
	return scraper.SharedTranslatorForConfig(copyCfg)
}

func (s *Service) subtitleRegistry(cfg config.AppConfig, forceOnline bool) *subtitle.Registry {
	if s.opts.SubtitleRegistry == nil ||
		reflect.ValueOf(s.opts.SubtitleRegistry).Pointer() == reflect.ValueOf(DefaultSubtitleRegistry).Pointer() {
		return BuildSubtitleRegistry(cfg, forceOnline)
	}
	return s.opts.SubtitleRegistry(cfg)
}

func normalizeTranslateModeArg(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return subtitle.TranslateModeNone, nil
	}
	switch strings.ToLower(trimmed) {
	case "zh-hans":
		return subtitle.TranslateModeZhHans, nil
	case "zh-hant":
		return subtitle.TranslateModeZhHant, nil
	case "bilingual":
		return subtitle.TranslateModeBilingual, nil
	default:
		return "", fmt.Errorf("%w: 不支持的翻译模式 %q", ErrInvalidArgument, raw)
	}
}

func isChineseSubtitleLang(lang string) bool {
	code, _ := subtitle.NormalizeLang(lang)
	if code == "" {
		code = strings.TrimSpace(lang)
	}
	for _, part := range strings.Split(strings.ToLower(code), "+") {
		p := strings.TrimSpace(part)
		if p == "zh" || strings.HasPrefix(p, "zh-") || strings.HasPrefix(p, "zh_") {
			return true
		}
	}
	return false
}

func ensureFallbackForeignLangs(langs []string) []string {
	out := slices.Clone(langs)
	hasJa, hasEn := false, false
	for _, l := range out {
		c, _ := subtitle.NormalizeLang(l)
		low := strings.ToLower(firstNonEmpty(c, l))
		if low == "ja" || strings.Contains(low, "+ja") || strings.HasPrefix(low, "ja+") {
			hasJa = true
		}
		if low == "en" || strings.Contains(low, "+en") || strings.HasPrefix(low, "en+") {
			hasEn = true
		}
	}
	if !hasJa {
		out = append(out, "ja")
	}
	if !hasEn {
		out = append(out, "en")
	}
	return out
}

func dedupeStringsFold(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, s := range in {
		t := strings.TrimSpace(s)
		if t == "" {
			continue
		}
		k := strings.ToLower(t)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, t)
	}
	return out
}

const maxSubtitleCandidateAttempts = 5

type matchedSubtitleCandidate struct {
	result        subtitle.Result
	translateMode string
}

func rankMatchedSubtitleCandidates(cands []subtitle.Result, canAutoTranslate bool, translateMode string) []matchedSubtitleCandidate {
	if len(cands) == 0 {
		return nil
	}
	zhIndices := make([]int, 0, len(cands))
	otherIndices := make([]int, 0, len(cands))
	for i, c := range cands {
		if isChineseSubtitleLang(c.Lang) {
			zhIndices = append(zhIndices, i)
		} else {
			otherIndices = append(otherIndices, i)
		}
	}
	sort.SliceStable(zhIndices, func(a, b int) bool {
		return cands[zhIndices[a]].Score > cands[zhIndices[b]].Score
	})
	out := make([]matchedSubtitleCandidate, 0, len(cands))
	for _, idx := range zhIndices {
		out = append(out, matchedSubtitleCandidate{
			result:        cands[idx],
			translateMode: subtitle.TranslateModeNone,
		})
	}
	if canAutoTranslate && len(otherIndices) > 0 {
		sort.SliceStable(otherIndices, func(a, b int) bool {
			return cands[otherIndices[a]].Score > cands[otherIndices[b]].Score
		})
		mode := strings.TrimSpace(translateMode)
		if mode == "" {
			mode = subtitle.TranslateModeZhHans
		}
		for _, idx := range otherIndices {
			out = append(out, matchedSubtitleCandidate{
				result:        cands[idx],
				translateMode: mode,
			})
		}
	}
	return out
}

func pickMatchedSubtitleCandidate(cands []subtitle.Result, canAutoTranslate bool, translateMode string) (subtitle.Result, string, bool) {
	ranked := rankMatchedSubtitleCandidates(cands, canAutoTranslate, translateMode)
	if len(ranked) == 0 {
		return subtitle.Result{}, subtitle.TranslateModeNone, false
	}
	return ranked[0].result, ranked[0].translateMode, true
}

func pickBestSubtitleCandidate(cands []subtitle.Result, autoTranslate bool, translateMode string) (subtitle.Result, string) {
	for _, c := range cands {
		if isChineseSubtitleLang(c.Lang) {
			return c, subtitle.TranslateModeNone
		}
	}
	best := cands[0]
	if autoTranslate {
		mode := strings.TrimSpace(translateMode)
		if mode == "" {
			mode = subtitle.TranslateModeZhHans
		}
		return best, mode
	}
	return best, subtitle.TranslateModeNone
}

func validSubtitleExt(names ...string) string {
	for _, name := range names {
		ext := strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
		switch ext {
		case ".srt", ".ass", ".ssa", ".vtt":
			return ext
		}
	}
	return ".srt"
}

func sanitizeDownloadFilename(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, `\`, "/")
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		s = s[idx+1:]
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	cleaned := strings.Trim(strings.TrimSpace(b.String()), ".")
	if cleaned == "" {
		return "subtitle.srt"
	}
	return cleaned
}

func (s *Service) logWarn(ctx context.Context, module, format string, args ...any) {
	if s == nil || s.db == nil {
		return
	}
	_ = s.db.InsertLog(ctx, &db.LogEntry{
		Ts:      s.now().Unix(),
		Level:   "WARN",
		Module:  module,
		Message: fmt.Sprintf(format, args...),
	})
}

func (s *Service) mirrorSubtitleToStrm(ctx context.Context, ic *itemContext, fileName string, data []byte, policy string) bool {
	if ic == nil || !ic.cfg.Strm.Enabled || len(data) == 0 {
		return false
	}
	strmRoot, strmRelDir := resolveLibraryLocalStrm(ic.cfg, ic.item.CategoryID, ic.item.TargetDir, ic.relDir)
	if strings.TrimSpace(strmRoot) == "" || strings.TrimSpace(strmRelDir) == "" {
		return false
	}
	destDir, err := cover.ResolveLocalStrmDir(strmRoot, strmRelDir)
	if err != nil {
		s.logWarn(ctx, "subtitle", "STRM 字幕目录解析失败 (%s): %v", ic.item.TargetDir, err)
		return false
	}
	if isLocalStorage(ic.client) {
		var localTargetDir string
		if res, ok := ic.client.(storage.OSPathResolver); ok && ic.item.TargetDirID != "" {
			if p, okPath := res.ResolveOSPath(ic.item.TargetDirID); okPath {
				localTargetDir = p
			}
		}
		if localTargetDir == "" && strings.TrimSpace(ic.item.TargetDir) != "" {
			localTargetDir = filepath.FromSlash(ic.item.TargetDir)
		}
		if sameLocalPath(destDir, localTargetDir) {
			return false
		}
	}
	if s.cover != nil {
		delivered, warns, _ := s.cover.DeliverArtifact(ctx, strmRoot, "", config.ArtworkModeLocalStrm, strmRelDir, "", fileName, data, policy, nil, nil)
		for _, w := range warns {
			s.logWarn(ctx, "subtitle", "STRM 字幕同步告警 (%s): %s", fileName, w)
		}
		return len(delivered) > 0
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		s.logWarn(ctx, "subtitle", "创建本地 STRM 字幕目录失败 (%s): %v", destDir, err)
		return false
	}
	dstPath := filepath.Join(destDir, filepath.Base(fileName))
	if storage.NormalizeOverwritePolicy(policy) == storage.OverwriteFillMissing {
		if _, err := os.Stat(dstPath); err == nil {
			return true
		}
	}
	if err := os.WriteFile(dstPath, data, 0o644); err != nil {
		s.logWarn(ctx, "subtitle", "写入本地 STRM 字幕失败 (%s): %v", dstPath, err)
		return false
	}
	return true
}

// ListSubtitleProviders returns status and metadata for all built-in and custom subtitle providers.
func (s *Service) ListSubtitleProviders(ctx context.Context) (*SubtitleProvidersResponse, error) {
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return nil, err
	}
	sc := cfg.Subtitle
	enabledSet := make(map[string]bool, len(sc.OnlineProviders))
	for _, p := range sc.OnlineProviders {
		if id := strings.ToLower(strings.TrimSpace(p)); id != "" {
			enabledSet[id] = true
		}
	}

	cleanRepos := cleanNonEmptyStrings(sc.GitHubRepos)
	cleanDirs := cleanNonEmptyStrings(sc.LocalDirs)
	providers := []SubtitleProviderInfo{
		{
			ID:          "subtitlecat",
			Name:        "SubtitleCat",
			Category:    "jp_primary",
			Enabled:     enabledSet["subtitlecat"],
			Configured:  true,
			RequiresKey: false,
			Description: "日区番号主力字幕站，覆盖大量简繁日英字幕并支持站内按需翻译",
		},
		{
			ID:          "xunlei",
			Name:        "迅雷云字幕",
			Category:    "jp_primary",
			Enabled:     enabledSet["xunlei"],
			Configured:  true,
			RequiresKey: false,
			Description: "迅雷网友上传云字幕库，对热门日区番号与 FC2 命中率高、免登录直链下载",
		},
		{
			ID:          "github",
			Name:        "GitHub 字幕仓",
			Category:    "archive",
			Enabled:     enabledSet["github"],
			Configured:  len(cleanRepos) > 0,
			RequiresKey: false,
			Description: "拉取开源/自建日区字幕 GitHub 仓库目录树建立内存索引，零反爬秒匹配",
		},
		{
			ID:          "local_dir",
			Name:        "本地 / NAS 字幕库",
			Category:    "archive",
			Enabled:     enabledSet["local_dir"],
			Configured:  len(cleanDirs) > 0,
			RequiresKey: false,
			Description: "递归索引本地或 NAS 目录内的字幕文件与一层 ZIP 合集，离线毫秒命中",
		},
	}

	for _, cs := range sc.CustomSources {
		id := firstNonEmpty(cs.ID, cs.Name)
		if id == "" {
			continue
		}
		providers = append(providers, SubtitleProviderInfo{
			ID:          id,
			Name:        firstNonEmpty(cs.Name, id),
			Category:    "custom",
			Enabled:     cs.Enabled,
			Configured:  strings.TrimSpace(cs.URLTemplate) != "",
			RequiresKey: false,
			Description: firstNonEmpty(cs.URLTemplate, "自定义 JSON/直链字幕数据源"),
		})
	}

	preferredLangs := slices.Clone(sc.PreferredLangs)
	if preferredLangs == nil {
		preferredLangs = []string{}
	}
	translateMode := firstNonEmpty(sc.TranslateMode, subtitle.TranslateModeZhHans)

	return &SubtitleProvidersResponse{
		OnlineEnabled:      sc.OnlineEnabled,
		TranslatorEnabled:  cfg.Translator.Enabled,
		TranslatorProvider: cfg.Translator.Provider,
		AutoTranslate:      sc.AutoTranslate,
		TranslateMode:      translateMode,
		PreferredLangs:     preferredLangs,
		Providers:          providers,
	}, nil
}

// StandaloneSearchSubtitles searches configured subtitle providers independently of a specific media item,
// and also returns number variants and up to 10 matching library items.
func (s *Service) StandaloneSearchSubtitles(ctx context.Context, q SubtitleSearchQuery) (*SubtitleStandaloneSearchResponse, error) {
	num := strings.TrimSpace(q.Number)
	title := strings.TrimSpace(q.Title)
	if num == "" && title == "" {
		return nil, fmt.Errorf("%w: 请输入番号或片名关键词", ErrInvalidArgument)
	}
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return nil, err
	}
	reg := s.subtitleRegistry(cfg, true)
	langs := q.Langs
	if len(langs) == 0 {
		langs = cfg.Subtitle.PreferredLangs
	}

	queriedProviders := make([]string, 0)
	if reg != nil {
		regNames := reg.Names()
		if len(q.Providers) == 0 {
			queriedProviders = append(queriedProviders, regNames...)
		} else {
			allow := make(map[string]bool, len(q.Providers))
			for _, p := range q.Providers {
				if lp := strings.ToLower(strings.TrimSpace(p)); lp != "" {
					allow[lp] = true
				}
			}
			for _, name := range regNames {
				if allow[strings.ToLower(name)] {
					queriedProviders = append(queriedProviders, name)
				}
			}
		}
	}

	var (
		results []subtitle.Result
		errs    []error
	)
	if reg != nil {
		results, errs = reg.SearchAll(ctx, subtitle.Query{
			Number:    num,
			Title:     title,
			Langs:     langs,
			Part:      q.Part,
			Year:      q.Year,
			Providers: q.Providers,
		})
	}
	if results == nil {
		results = []subtitle.Result{}
	}
	warnings := make([]string, 0, len(errs))
	for _, e := range errs {
		warnings = append(warnings, e.Error())
	}

	variants := subtitle.NumberVariants(firstNonEmpty(num, title))
	if variants == nil {
		variants = []string{}
	}

	matched := make([]SubtitleMatchedMedia, 0)
	if s.db != nil {
		searchTerms := make([]string, 0, 1+len(variants))
		if num != "" {
			searchTerms = append(searchTerms, num)
		}
		searchTerms = append(searchTerms, variants...)
		if num == "" && title != "" {
			searchTerms = append(searchTerms, title)
		}
		seenTerms := make(map[string]bool, len(searchTerms))
		seenIDs := make(map[int64]bool, 10)
		for _, term := range searchTerms {
			if len(matched) >= 10 {
				break
			}
			t := strings.TrimSpace(term)
			if t == "" || seenTerms[strings.ToLower(t)] {
				continue
			}
			seenTerms[strings.ToLower(t)] = true
			items, _, qErr := s.db.QueryMediaItems(ctx, db.MediaFilter{
				Query:    t,
				Page:     1,
				PageSize: 10,
			})
			if qErr != nil {
				continue
			}
			for _, it := range items {
				if len(matched) >= 10 {
					break
				}
				if seenIDs[it.ID] {
					continue
				}
				seenIDs[it.ID] = true
				matched = append(matched, SubtitleMatchedMedia{
					ID:          it.ID,
					Number:      it.Number,
					Title:       firstNonEmpty(it.Title, it.OriginalTitle),
					CategoryID:  it.CategoryID,
					HasSubtitle: it.HasSubtitle,
					TargetDir:   it.TargetDir,
					Year:        it.Year,
				})
			}
		}
	}

	return &SubtitleStandaloneSearchResponse{
		Items:            results,
		Warnings:         warnings,
		QueriedProviders: queriedProviders,
		NumberVariants:   variants,
		MatchedMedia:     matched,
	}, nil
}

// PreviewOnlineSubtitle fetches an online subtitle candidate and returns a decoded preview.
func (s *Service) PreviewOnlineSubtitle(ctx context.Context, res subtitle.Result, maxLines int) (*SubtitleOnlinePreview, error) {
	if strings.TrimSpace(res.Provider) == "" {
		return nil, fmt.Errorf("%w: subtitle provider is required", ErrInvalidArgument)
	}
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return nil, err
	}
	reg := s.subtitleRegistry(cfg, true)
	if reg == nil {
		return nil, fmt.Errorf("%w: subtitle registry unavailable", ErrUnsupported)
	}
	if maxLines <= 0 {
		maxLines = 80
	} else if maxLines > 500 {
		maxLines = 500
	}
	prev, name, size, err := reg.FetchPreview(ctx, res.Provider, res, maxLines)
	if err != nil {
		return nil, err
	}
	lines := prev.Lines
	if lines == nil {
		lines = []string{}
	}
	return &SubtitleOnlinePreview{
		Filename:   firstNonEmpty(name, res.Filename, "subtitle.srt"),
		Encoding:   string(prev.Encoding),
		Format:     prev.Format,
		Lines:      lines,
		TotalLines: prev.TotalLines,
		Truncated:  prev.Truncated,
		Cues:       prev.Cues,
		Size:       size,
	}, nil
}

// DownloadSubtitleBytes downloads an online subtitle, converts it to UTF-8, optionally translates it,
// and returns the raw bytes along with a sanitized filename for direct browser download.
func (s *Service) DownloadSubtitleBytes(ctx context.Context, res subtitle.Result, translateMode, preferredFilename string) ([]byte, string, error) {
	if strings.TrimSpace(res.Provider) == "" {
		return nil, "", fmt.Errorf("%w: subtitle provider is required", ErrInvalidArgument)
	}
	mode, err := normalizeTranslateModeArg(translateMode)
	if err != nil {
		return nil, "", err
	}
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return nil, "", err
	}
	if mode != subtitle.TranslateModeNone && !cfg.Translator.Enabled {
		return nil, "", fmt.Errorf("%w: %s", ErrInvalidArgument, errTranslatorNotEnabledText)
	}
	reg := s.subtitleRegistry(cfg, true)
	if reg == nil {
		return nil, "", fmt.Errorf("%w: subtitle registry unavailable", ErrUnsupported)
	}
	hint := subtitle.ExtractHint{
		Number: firstNonEmpty(preferredFilename, res.Title, res.Filename),
		Langs:  cfg.Subtitle.PreferredLangs,
	}
	raw, origName, err := reg.FetchWithHint(ctx, res.Provider, res, hint)
	if err != nil {
		return nil, "", err
	}
	utf8Data, _, err := subtitle.ConvertToUTF8(raw)
	if err != nil {
		return nil, "", err
	}

	langCode := res.Lang
	if langCode == "" {
		langCode = subtitle.ParseSubtitleFile(firstNonEmpty(origName, res.Filename)).Lang
	}
	translated := false
	if mode != subtitle.TranslateModeNone {
		tr := BuildSubtitleTranslator(cfg, mode)
		if tr == nil {
			return nil, "", fmt.Errorf("%w: %s", ErrInvalidArgument, errTranslatorNotEnabledText)
		}
		trData, trLang, trErr := subtitle.TranslateSubtitle(ctx, utf8Data, tr, subtitle.TranslateOptions{Mode: mode})
		if trErr != nil {
			return nil, "", fmt.Errorf("翻译字幕失败: %w", trErr)
		}
		utf8Data = trData
		if trLang != "" {
			langCode = trLang
		}
		translated = true
	}

	ext := validSubtitleExt(origName, res.Filename, preferredFilename)
	baseName := firstNonEmpty(preferredFilename, origName, res.Filename, "subtitle"+ext)
	cleanBase := sanitizeDownloadFilename(baseName)
	curExt := strings.ToLower(filepath.Ext(cleanBase))
	stem := cleanBase
	switch curExt {
	case ".srt", ".ass", ".ssa", ".vtt", ".zip":
		stem = strings.TrimSuffix(cleanBase, filepath.Ext(cleanBase))
	}
	if strings.TrimSpace(stem) == "" {
		stem = "subtitle"
	}
	if translated {
		if suffix := subtitle.LangSuffix(langCode); suffix != "" && !strings.HasSuffix(strings.ToLower(stem), strings.ToLower(suffix)) {
			stem += suffix
		}
	}
	return utf8Data, sanitizeDownloadFilename(stem + ext), nil
}

// CheckTranslatorEnabled reports whether the global translator is currently enabled.
func (s *Service) CheckTranslatorEnabled(ctx context.Context) (bool, error) {
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return false, err
	}
	return cfg.Translator.Enabled, nil
}

// ListAllMissingSubtitleItems paginates through all media items that currently have no subtitles.
func (s *Service) ListAllMissingSubtitleItems(ctx context.Context, rootID int64, categoryID string) ([]db.MediaItem, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("database is nil")
	}
	const (
		pageSize = 200
		maxItems = 100000
	)
	hasSub := false
	cat := strings.TrimSpace(categoryID)
	seen := make(map[int64]bool)
	out := make([]db.MediaItem, 0)

	for page := 1; len(out) < maxItems; page++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		batch, total, err := s.db.QueryMediaItems(ctx, db.MediaFilter{
			RootID:      rootID,
			CategoryID:  cat,
			HasSubtitle: &hasSub,
			Page:        page,
			PageSize:    pageSize,
		})
		if err != nil {
			return nil, err
		}
		if len(batch) == 0 {
			break
		}
		for _, it := range batch {
			if it.ID <= 0 || seen[it.ID] {
				continue
			}
			seen[it.ID] = true
			out = append(out, it)
			if len(out) >= maxItems {
				break
			}
		}
		if len(batch) < pageSize || (total > 0 && page*pageSize >= total) {
			break
		}
	}
	return out, nil
}

func (s *Service) matchSingleMediaSubtitle(ctx context.Context, cfg config.AppConfig, item db.MediaItem, opts subtitleMatchOptions) SubtitleBatchMatchItemResult {
	itemTitle := firstNonEmpty(item.Title, item.OriginalTitle)
	itemNumber := firstNonEmpty(item.Number, item.OriginalNumber)

	policy := strings.TrimSpace(opts.OverwritePolicy)
	if policy == "" {
		policy = config.OverwriteFillMissing
	}
	if item.HasSubtitle && storage.NormalizeOverwritePolicy(policy) == storage.OverwriteFillMissing {
		return SubtitleBatchMatchItemResult{
			ItemID: item.ID,
			Number: itemNumber,
			Title:  itemTitle,
			Status: "skipped",
		}
	}
	if itemNumber == "" && itemTitle == "" {
		return SubtitleBatchMatchItemResult{
			ItemID: item.ID,
			Number: itemNumber,
			Title:  itemTitle,
			Status: "skipped",
		}
	}

	trMode, trErr := normalizeTranslateModeArg(opts.TranslateMode)
	if trErr != nil {
		return SubtitleBatchMatchItemResult{
			ItemID: item.ID,
			Number: itemNumber,
			Title:  itemTitle,
			Status: "failed",
			Error:  trErr.Error(),
		}
	}
	canAutoTranslate := opts.AutoTranslate && cfg.Translator.Enabled
	if canAutoTranslate && trMode == subtitle.TranslateModeNone {
		trMode = firstNonEmpty(cfg.Subtitle.TranslateMode, subtitle.TranslateModeZhHans)
	}

	searchLangs := dedupeStringsFold(opts.Langs)
	if len(searchLangs) == 0 {
		searchLangs = []string{"zh-Hans", "zh-Hant", "zh"}
	}
	if opts.AutoTranslate {
		searchLangs = ensureFallbackForeignLangs(searchLangs)
	}

	cands, _, sErr := s.SearchOnlineSubtitles(ctx, item.ID, SubtitleSearchQuery{
		Number:    itemNumber,
		Title:     firstNonEmpty(item.OriginalTitle, item.Title),
		Langs:     searchLangs,
		Providers: opts.Providers,
		Year:      item.Year,
	})
	if sErr != nil {
		return SubtitleBatchMatchItemResult{
			ItemID: item.ID,
			Number: itemNumber,
			Title:  itemTitle,
			Status: "failed",
			Error:  sErr.Error(),
		}
	}

	ranked := rankMatchedSubtitleCandidates(cands, canAutoTranslate, trMode)
	if len(ranked) == 0 {
		return SubtitleBatchMatchItemResult{
			ItemID: item.ID,
			Number: itemNumber,
			Title:  itemTitle,
			Status: "not_found",
		}
	}

	syncStrm := opts.SyncStrm
	if syncStrm == nil {
		v := true
		syncStrm = &v
	}

	limit := len(ranked)
	if limit > maxSubtitleCandidateAttempts {
		limit = maxSubtitleCandidateAttempts
	}
	var (
		lastErr  error
		lastCand subtitle.Result
		tried    int
	)
	for i := 0; i < limit; i++ {
		if ctx.Err() != nil {
			lastErr = ctx.Err()
			break
		}
		cand := ranked[i]
		tried++
		view, dErr := s.DownloadSubtitle(ctx, item.ID, cand.result, SubtitleDownloadOptions{
			OverwritePolicy: policy,
			TranslateMode:   cand.translateMode,
			SyncStrm:        syncStrm,
		})
		if dErr == nil {
			return SubtitleBatchMatchItemResult{
				ItemID:     item.ID,
				Number:     itemNumber,
				Title:      itemTitle,
				Status:     "ok",
				FileName:   view.FileName,
				Provider:   cand.result.Provider,
				Lang:       view.Lang,
				Translated: view.Translated,
				StrmSynced: view.StrmSynced,
			}
		}
		if errors.Is(dErr, storage.ErrAlreadyExists) {
			return SubtitleBatchMatchItemResult{
				ItemID:   item.ID,
				Number:   itemNumber,
				Title:    itemTitle,
				Status:   "skipped",
				Provider: cand.result.Provider,
				Lang:     cand.result.Lang,
				Error:    dErr.Error(),
			}
		}
		lastErr = dErr
		lastCand = cand.result
		if ctx.Err() != nil {
			break
		}
		if i+1 < limit {
			s.logWarn(ctx, "subtitle", "%s: 候选字幕下载/校验失败 (%s)，自动尝试下一条候选 (%d/%d): %v",
				firstNonEmpty(itemNumber, itemTitle), cand.result.Provider, i+2, limit, dErr)
		}
	}

	errText := ""
	if lastErr != nil {
		errText = lastErr.Error()
		if tried > 1 {
			errText = fmt.Sprintf("已尝试 %d 条候选均失败，最后错误: %s", tried, errText)
		}
	}
	return SubtitleBatchMatchItemResult{
		ItemID:   item.ID,
		Number:   itemNumber,
		Title:    itemTitle,
		Status:   "failed",
		Provider: lastCand.Provider,
		Lang:     lastCand.Lang,
		Error:    errText,
	}
}

// BackfillMissingSubtitleItem searches and downloads a subtitle for a single missing-subtitle library item.
func (s *Service) BackfillMissingSubtitleItem(ctx context.Context, item db.MediaItem, req SubtitleBackfillAllRequest) SubtitleBatchMatchItemResult {
	itemTitle := firstNonEmpty(item.Title, item.OriginalTitle)
	itemNumber := firstNonEmpty(item.Number, item.OriginalNumber)
	if ctx.Err() != nil {
		return SubtitleBatchMatchItemResult{
			ItemID: item.ID,
			Number: itemNumber,
			Title:  itemTitle,
			Status: "failed",
			Error:  ctx.Err().Error(),
		}
	}
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return SubtitleBatchMatchItemResult{
			ItemID: item.ID,
			Number: itemNumber,
			Title:  itemTitle,
			Status: "failed",
			Error:  err.Error(),
		}
	}
	return s.matchSingleMediaSubtitle(ctx, cfg, item, subtitleMatchOptions{
		Providers:       req.Providers,
		Langs:           req.Langs,
		AutoTranslate:   req.AutoTranslate,
		TranslateMode:   req.TranslateMode,
		OverwritePolicy: req.OverwritePolicy,
		SyncStrm:        req.SyncStrm,
	})
}

// BatchMatchSubtitles searches and downloads subtitles for up to 30 media items sequentially.
func (s *Service) BatchMatchSubtitles(ctx context.Context, req SubtitleBatchMatchRequest) (*SubtitleBatchMatchResponse, error) {
	itemIDs := make([]int64, 0, len(req.ItemIDs))
	seen := make(map[int64]bool, len(req.ItemIDs))
	for _, id := range req.ItemIDs {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		itemIDs = append(itemIDs, id)
	}
	if len(itemIDs) == 0 {
		return nil, fmt.Errorf("%w: 请至少选择一条媒体库条目", ErrInvalidArgument)
	}
	if len(itemIDs) > maxBatchMatchSubtitleItems {
		return nil, fmt.Errorf("%w: 单次批量匹配最多支持 %d 条作品", ErrInvalidArgument, maxBatchMatchSubtitleItems)
	}

	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return nil, err
	}
	trMode, err := normalizeTranslateModeArg(req.TranslateMode)
	if err != nil {
		return nil, err
	}

	opts := subtitleMatchOptions{
		Providers:       req.Providers,
		Langs:           req.Langs,
		AutoTranslate:   req.AutoTranslate,
		TranslateMode:   trMode,
		OverwritePolicy: req.OverwritePolicy,
	}

	resp := &SubtitleBatchMatchResponse{
		Total:   len(itemIDs),
		Results: make([]SubtitleBatchMatchItemResult, 0, len(itemIDs)),
	}

	for _, itemID := range itemIDs {
		if ctx.Err() != nil {
			return resp, ctx.Err()
		}
		it, gErr := s.getItem(ctx, itemID)
		if gErr != nil {
			resp.Failed++
			resp.Results = append(resp.Results, SubtitleBatchMatchItemResult{
				ItemID: itemID,
				Status: "failed",
				Error:  gErr.Error(),
			})
			continue
		}
		res := s.matchSingleMediaSubtitle(ctx, cfg, *it, opts)
		switch res.Status {
		case "ok":
			resp.Succeeded++
		case "not_found", "skipped":
			resp.Skipped++
		default:
			resp.Failed++
		}
		resp.Results = append(resp.Results, res)
	}

	return resp, nil
}

// ListSubtitles returns all subtitle files associated with itemID (checking DB and target dir).
func (s *Service) ListSubtitles(ctx context.Context, itemID int64) ([]SubtitleFileView, error) {
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	defer ic.close()
	files, err := s.db.ListMediaFiles(ctx, itemID)
	if err != nil {
		return nil, err
	}
	out := make([]SubtitleFileView, 0)
	seen := map[string]bool{}
	for _, f := range files {
		if f.Kind != "subtitle" {
			continue
		}
		seen[strings.ToLower(f.FileName)] = true
		info := subtitle.ParseSubtitleFile(f.FileName)
		lang := f.Lang
		if lang == "" {
			lang = info.Lang
		}
		out = append(out, SubtitleFileView{
			ID:            f.ID,
			MediaItemID:   f.MediaItemID,
			FileName:      f.FileName,
			FilePath:      f.FilePath,
			StorageFileID: f.StorageFileID,
			Size:          f.Size,
			Part:          f.Part,
			Lang:          lang,
			Format:        strings.TrimPrefix(info.Ext, "."),
		})
	}
	// Discover any untracked subtitle files sitting directly in TargetDirID.
	if ic.client != nil && ic.item.TargetDirID != "" {
		if entries, lerr := ic.client.ListDir(ctx, ic.item.TargetDirID); lerr == nil {
			for _, e := range entries {
				if e.IsDir || seen[strings.ToLower(e.Name)] {
					continue
				}
				info := subtitle.ParseSubtitleFile(e.Name)
				if !info.IsSubtitle || isSubtitleOwnedByOtherWork(e.Name, ic.item) {
					continue
				}
				mf := &db.MediaFile{
					MediaItemID:   itemID,
					FileKey:       fmt.Sprintf("item:%d:sub:%s", itemID, strings.ToLower(e.Name)),
					Kind:          "subtitle",
					FileName:      e.Name,
					FilePath:      joinSlash(ic.item.TargetDir, e.Name),
					StorageFileID: e.ID,
					Size:          e.Size,
					Mtime:         e.Mtime,
					Fingerprint:   s.computeFileFingerprint(ctx, ic.client, e, isLocalStorage(ic.client)),
					Part:          info.Part,
					Lang:          info.Lang,
				}
				_ = s.db.UpsertMediaFile(ctx, mf)
				out = append(out, SubtitleFileView{
					ID:            mf.ID,
					MediaItemID:   itemID,
					FileName:      mf.FileName,
					FilePath:      mf.FilePath,
					StorageFileID: mf.StorageFileID,
					Size:          mf.Size,
					Part:          mf.Part,
					Lang:          mf.Lang,
					Format:        strings.TrimPrefix(info.Ext, "."),
				})
			}
		}
	}
	return out, nil
}

func (s *Service) findSubtitleFile(ctx context.Context, ic *itemContext, fileID int64) (*db.MediaFile, error) {
	files, err := s.db.ListMediaFiles(ctx, ic.item.ID)
	if err != nil {
		return nil, err
	}
	for i := range files {
		if files[i].Kind == "subtitle" && (fileID <= 0 || files[i].ID == fileID) {
			return &files[i], nil
		}
	}
	return nil, fmt.Errorf("%w: subtitle file %d for item %d", ErrNotFound, fileID, ic.item.ID)
}

// ReadSubtitlePreview downloads and safely decodes (UTF-8 / UTF-16 / GBK) a subtitle file for preview/editing.
func (s *Service) ReadSubtitlePreview(ctx context.Context, itemID, fileID int64, maxLines int) (*SubtitlePreview, error) {
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	defer ic.close()
	mf, err := s.findSubtitleFile(ctx, ic, fileID)
	if err != nil {
		return nil, err
	}
	acc, ok := ic.client.(storage.FileAccessClient)
	if !ok || acc == nil {
		return nil, fmt.Errorf("%w: backend %s does not support reading files", ErrUnsupported, ic.client.BackendName())
	}
	data, err := acc.DownloadBytes(ctx, mf.StorageFileID, subtitle.MaxSubtitleBytes, downloadOptsFromConfig(ic.cfg))
	if err != nil {
		return nil, err
	}
	prev, err := subtitle.Preview(data, maxLines)
	if err != nil {
		return nil, err
	}
	text, _, err := subtitle.Decode(data)
	if err != nil {
		return nil, err
	}
	return &SubtitlePreview{
		File: SubtitleFileView{
			ID:            mf.ID,
			MediaItemID:   mf.MediaItemID,
			FileName:      mf.FileName,
			FilePath:      mf.FilePath,
			StorageFileID: mf.StorageFileID,
			Size:          mf.Size,
			Part:          mf.Part,
			Lang:          mf.Lang,
			Format:        prev.Format,
		},
		Encoding:   prev.Encoding,
		Format:     prev.Format,
		Lines:      prev.Lines,
		TotalLines: prev.TotalLines,
		Truncated:  prev.Truncated,
		Cues:       prev.Cues,
		Text:       text,
	}, nil
}

// SaveSubtitleEdit validates newText, normalizes it to UTF-8, and replaces the subtitle file safely.
func (s *Service) SaveSubtitleEdit(ctx context.Context, itemID, fileID int64, newText string) (*SubtitleFileView, error) {
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	defer ic.close()
	mf, err := s.findSubtitleFile(ctx, ic, fileID)
	if err != nil {
		return nil, err
	}
	if _, err := indexedIdentity(*mf).verify(ctx, ic.client, ic.item.TargetDirID); err != nil {
		return nil, err
	}
	var orig []byte
	if acc, ok := ic.client.(storage.FileAccessClient); ok && acc != nil && mf.StorageFileID != "" {
		orig, _ = acc.DownloadBytes(ctx, mf.StorageFileID, subtitle.MaxSubtitleBytes, downloadOptsFromConfig(ic.cfg))
	}
	edited, err := subtitle.Edit(orig, newText)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidArgument, err)
	}
	if err := s.writeSubtitleToTarget(ctx, ic, mf.FileName, edited, config.OverwriteReplace); err != nil {
		return nil, err
	}
	mf.Size = int64(len(edited))
	mf.Mtime, mf.Fingerprint = 0, ""
	// Refresh StorageFileID if backend recreated the file with a new ID.
	if ic.client != nil && ic.item.TargetDirID != "" {
		if entries, lerr := ic.client.ListDir(ctx, ic.item.TargetDirID); lerr == nil {
			for _, e := range entries {
				if !e.IsDir && strings.EqualFold(e.Name, mf.FileName) {
					mf.StorageFileID = e.ID
					mf.Size, mf.Mtime = e.Size, e.Mtime
					mf.Fingerprint = s.computeFileFingerprint(ctx, ic.client, e, isLocalStorage(ic.client))
					break
				}
			}
		}
	}
	if err := s.db.UpsertMediaFile(ctx, mf); err != nil {
		return nil, err
	}
	s.recordAssetWithMeta(ctx, itemID, "subtitle", mf.FileName, "", mf.FilePath, mf.StorageFileID, "", "present", "edit", "", 0, 0, mf.Size, mf.Mtime, mf.Fingerprint)
	return &SubtitleFileView{
		ID:            mf.ID,
		MediaItemID:   mf.MediaItemID,
		FileName:      mf.FileName,
		FilePath:      mf.FilePath,
		StorageFileID: mf.StorageFileID,
		Size:          mf.Size,
		Part:          mf.Part,
		Lang:          mf.Lang,
	}, nil
}

// SearchOnlineSubtitles searches configured online subtitle providers for itemID.
func (s *Service) SearchOnlineSubtitles(ctx context.Context, itemID int64, q SubtitleSearchQuery) ([]subtitle.Result, []string, error) {
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, nil, err
	}
	defer ic.close()
	reg := s.subtitleRegistry(ic.cfg, true)
	if reg == nil {
		return []subtitle.Result{}, nil, nil
	}
	num := firstNonEmpty(q.Number, ic.item.Number, ic.item.OriginalNumber)
	title := firstNonEmpty(q.Title, ic.item.OriginalTitle, ic.item.Title)
	langs := q.Langs
	if len(langs) == 0 {
		langs = ic.cfg.Subtitle.PreferredLangs
	}
	year := q.Year
	if year == 0 {
		year = ic.item.Year
	}
	results, errs := reg.SearchAll(ctx, subtitle.Query{
		Number:    num,
		Title:     title,
		Langs:     langs,
		Part:      q.Part,
		Year:      year,
		Providers: q.Providers,
	})
	var warnings []string
	for _, e := range errs {
		warnings = append(warnings, e.Error())
	}
	if results == nil {
		results = []subtitle.Result{}
	}
	return results, warnings, nil
}

// DownloadSubtitle fetches an online subtitle candidate, validates and converts it to UTF-8,
// optionally translates it, names it consistently with the item's video stem, delivers it safely
// (including optional STRM mirror sync), and updates DB records.
func (s *Service) DownloadSubtitle(ctx context.Context, itemID int64, res subtitle.Result, opts SubtitleDownloadOptions) (*SubtitleFileView, error) {
	if strings.TrimSpace(res.Provider) == "" {
		return nil, fmt.Errorf("%w: subtitle provider is required", ErrInvalidArgument)
	}
	translateMode, err := normalizeTranslateModeArg(opts.TranslateMode)
	if err != nil {
		return nil, err
	}
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	defer ic.close()
	if translateMode != subtitle.TranslateModeNone && !ic.cfg.Translator.Enabled {
		return nil, fmt.Errorf("%w: %s", ErrInvalidArgument, errTranslatorNotEnabledText)
	}
	reg := s.subtitleRegistry(ic.cfg, true)
	if reg == nil {
		return nil, fmt.Errorf("%w: subtitle registry unavailable", ErrUnsupported)
	}
	hint := subtitle.ExtractHint{
		Number: firstNonEmpty(ic.item.Number, ic.item.OriginalNumber),
		Part:   opts.Part,
		Langs:  ic.cfg.Subtitle.PreferredLangs,
	}
	raw, origName, err := reg.FetchWithHint(ctx, res.Provider, res, hint)
	if err != nil {
		return nil, err
	}
	utf8Data, _, err := subtitle.ConvertToUTF8(raw)
	if err != nil {
		return nil, err
	}

	langCode := res.Lang
	if langCode == "" {
		langCode = subtitle.ParseSubtitleFile(firstNonEmpty(origName, res.Filename)).Lang
	}
	translated := false
	if translateMode != subtitle.TranslateModeNone {
		tr := BuildSubtitleTranslator(ic.cfg, translateMode)
		if tr == nil {
			return nil, fmt.Errorf("%w: %s", ErrInvalidArgument, errTranslatorNotEnabledText)
		}
		trData, trLang, trErr := subtitle.TranslateSubtitle(ctx, utf8Data, tr, subtitle.TranslateOptions{Mode: translateMode})
		if trErr != nil {
			return nil, fmt.Errorf("翻译字幕失败: %w", trErr)
		}
		utf8Data = trData
		if trLang != "" {
			langCode = trLang
		}
		translated = true
	}

	files, err := s.db.ListMediaFiles(ctx, itemID)
	if err != nil {
		return nil, err
	}
	videoStem := ""
	for _, f := range files {
		if (f.Kind == "video" || f.Kind == "strm") && (opts.Part <= 0 || f.Part == opts.Part) {
			videoStem = strings.TrimSuffix(f.FileName, filepath.Ext(f.FileName))
			break
		}
	}
	if videoStem == "" {
		videoStem = firstNonEmpty(ic.item.Number, ic.item.OriginalNumber, "subtitle")
	}

	ext := validSubtitleExt(origName, res.Filename)
	langSuffix := subtitle.LangSuffix(langCode)
	fileName := jav.RenderSubtitleName(videoStem, jav.SubtitleInfo{IsSub: true, LangSuffix: langSuffix, Part: opts.Part}, ext)

	policy := strings.TrimSpace(opts.OverwritePolicy)
	if policy == "" {
		policy = config.OverwriteReplace
	}
	if storage.NormalizeOverwritePolicy(policy) == storage.OverwriteOverwrite {
		subKey := fmt.Sprintf("item:%d:sub:%s", itemID, strings.ToLower(fileName))
		for _, f := range files {
			if strings.EqualFold(f.Kind, "subtitle") && (strings.EqualFold(f.FileKey, subKey) || strings.EqualFold(f.FileName, fileName)) {
				if ic.client != nil && ic.item.TargetDirID != "" {
					if entries, lerr := ic.client.ListDir(ctx, ic.item.TargetDirID); lerr == nil {
						existsOnDisk := false
						for _, e := range entries {
							if !e.IsDir && strings.EqualFold(e.Name, fileName) {
								existsOnDisk = true
								break
							}
						}
						if existsOnDisk {
							if _, verr := indexedIdentity(f).verify(ctx, ic.client, ic.item.TargetDirID); verr != nil {
								return nil, verr
							}
						}
					}
				}
				break
			}
		}
	}
	if err := s.writeSubtitleToTarget(ctx, ic, fileName, utf8Data, policy); err != nil {
		return nil, err
	}

	strmSynced := false
	if ic.cfg.Strm.Enabled && (opts.SyncStrm == nil || *opts.SyncStrm) {
		strmSynced = s.mirrorSubtitleToStrm(ctx, ic, fileName, utf8Data, policy)
	}

	var entry storage.Entry
	if ic.client != nil && ic.item.TargetDirID != "" {
		if entries, lerr := ic.client.ListDir(ctx, ic.item.TargetDirID); lerr == nil {
			for _, e := range entries {
				if !e.IsDir && strings.EqualFold(e.Name, fileName) {
					entry = e
					break
				}
			}
		}
	}

	mf := &db.MediaFile{
		MediaItemID:   itemID,
		FileKey:       fmt.Sprintf("item:%d:sub:%s", itemID, strings.ToLower(fileName)),
		Kind:          "subtitle",
		FileName:      fileName,
		FilePath:      joinSlash(ic.item.TargetDir, fileName),
		StorageFileID: entry.ID,
		Size:          entry.Size,
		Mtime:         entry.Mtime,
		Fingerprint:   s.computeFileFingerprint(ctx, ic.client, entry, isLocalStorage(ic.client)),
		Part:          opts.Part,
		Lang:          langCode,
	}
	if err := s.db.UpsertMediaFile(ctx, mf); err != nil {
		return nil, err
	}
	s.recordAssetWithMeta(ctx, itemID, "subtitle", fileName, res.DownloadURL, mf.FilePath, mf.StorageFileID, "", "present", res.Provider, "", 0, 0, mf.Size, mf.Mtime, mf.Fingerprint)
	if !ic.item.HasSubtitle {
		ic.item.HasSubtitle = true
		_ = s.db.UpsertMediaItem(ctx, ic.item)
	}
	return &SubtitleFileView{
		ID:            mf.ID,
		MediaItemID:   itemID,
		FileName:      mf.FileName,
		FilePath:      mf.FilePath,
		StorageFileID: mf.StorageFileID,
		Size:          mf.Size,
		Part:          mf.Part,
		Lang:          mf.Lang,
		Format:        strings.TrimPrefix(path.Ext(fileName), "."),
		Translated:    translated,
		StrmSynced:    strmSynced,
	}, nil
}

func (s *Service) writeSubtitleToTarget(ctx context.Context, ic *itemContext, fileName string, data []byte, policy string) error {
	pacer := storage.NewPacerFromConfig(ic.cfg.Engine, false, nil)
	if ic.client != nil && ic.item.TargetDirID != "" {
		if rc, ok := ic.client.(storage.FileReplaceClient); ok {
			if _, err := rc.ReplaceFile(ctx, ic.item.TargetDirID, fileName, data, storage.NormalizeOverwritePolicy(policy), pacer); err != nil {
				return err
			}
			return nil
		}
		if up, ok := ic.client.(storage.FileUploadClient); ok {
			if _, err := storage.ReplaceFile(ctx, ic.client, up, ic.item.TargetDirID, fileName, data, storage.NormalizeOverwritePolicy(policy), pacer); err != nil {
				return err
			}
			return nil
		}
	}
	art := effectiveArtworkConfig(ic.cfg, ic.item.CategoryID)
	_, _, fatalErr := s.deliverFile(ctx, ic, art, fileName, data, policy)
	return fatalErr
}
