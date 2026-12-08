package config

import (
	"slices"
	"strings"
)

const (
	BackendCD2 = "cd2"
	Backend115 = "115"

	OnScrapeFailReview         = "review"
	OnScrapeFailFallbackNumber = "fallback_number"
	OnScrapeFailSkip           = "skip"

	CoverModeLocalStrm = "local_strm"
	CoverModeCloud     = "cloud"
	CoverModeBoth      = "both"
)

// AppConfig defines the shared application configuration persisted in SQLite
// and shared across storage, scraper, cleaner, engine, and web API packages.
type AppConfig struct {
	Backend    string `json:"backend"`
	Cd2Address string `json:"cd2_address"`
	Cd2Token   string `json:"cd2_token"`
	Cookies115 string `json:"cookies_115"`

	MixedInbox string `json:"mixed_inbox"`
	JavInbox   string `json:"jav_inbox"`
	CnInbox    string `json:"cn_inbox"`
	JavLibrary string `json:"jav_library"`
	CnLibrary  string `json:"cn_library"`

	MetaTube MetaTubeConfig `json:"metatube"`
	Jav      JavConfig      `json:"jav"`
	Engine   EngineConfig   `json:"engine"`
	Ai       AiConfig       `json:"ai"`
	Words    WordsConfig    `json:"words"`
	Cover    CoverConfig    `json:"cover"`
}

// MetaTubeConfig configures the MetaTube metadata scraping service.
type MetaTubeConfig struct {
	Enabled          bool     `json:"enabled"`
	BaseURL          string   `json:"base_url"`
	Token            string   `json:"token"`
	TimeoutSec       int      `json:"timeout_sec"`
	TranslateTitle   bool     `json:"translate_title"`
	TranslateTarget  string   `json:"translate_target"`
	ProviderPriority []string `json:"provider_priority"`
	OnScrapeFail     string   `json:"on_scrape_fail"`
}

// JavConfig configures JAV naming templates and organizer formatting rules.
type JavConfig struct {
	DirTemplate          string `json:"dir_template"`
	FileTemplate         string `json:"file_template"`
	MaxActors            int    `json:"max_actors"`
	MultiActorLabel      string `json:"multi_actor_label"`
	UnknownActorLabel    string `json:"unknown_actor_label"`
	MaxTitleLen          int    `json:"max_title_len"`
	KeepMultiParts       bool   `json:"keep_multi_parts"`
	KeepSubtitles        bool   `json:"keep_subtitles"`
	KeepChineseSuffix    bool   `json:"keep_chinese_suffix"`
	KeepUncensoredSuffix bool   `json:"keep_uncensored_suffix"`
}

// EngineConfig configures scan, rate-limiting, and scheduler behavior.
type EngineConfig struct {
	DryRun           bool `json:"dry_run"`
	SchedulerEnabled bool `json:"scheduler_enabled"`
	PollSeconds      int  `json:"poll_seconds"`
	MinVideoMB       int  `json:"min_video_mb"`
	OpDelayMinSec    int  `json:"op_delay_min_sec"`
	OpDelayMaxSec    int  `json:"op_delay_max_sec"`
	MaxOpsPerRun     int  `json:"max_ops_per_run"`
	MaxItemsPerRun   int  `json:"max_items_per_run"`
	SettleMinutes    int  `json:"settle_minutes"`
}

// AiConfig configures optional OpenAI-compatible AI fallback assistance.
type AiConfig struct {
	Enabled         bool   `json:"enabled"`
	BaseURL         string `json:"base_url"`
	APIKey          string `json:"api_key"`
	Model           string `json:"model"`
	AssistJavNumber bool   `json:"assist_jav_number"`
}

// WordsConfig stores custom cleaning word lists for CN titles.
type WordsConfig struct {
	AdWords      []string `json:"ad_words"`
	BracketHints []string `json:"bracket_hints"`
	TechTokens   []string `json:"tech_tokens"`
}

// CoverConfig configures automatic cover extraction and delivery for CN media.
type CoverConfig struct {
	Enabled            bool   `json:"enabled"`
	Mode               string `json:"mode"` // local_strm | cloud | both
	LocalStrmRoot      string `json:"local_strm_root"`
	PreferBundledImage bool   `json:"prefer_bundled_image"`
	CaptureEnabled     bool   `json:"capture_enabled"`
	CapturePercents    []int  `json:"capture_percents"`
	GenerateFanart     bool   `json:"generate_fanart"`
	Cd2HttpBaseURL     string `json:"cd2_http_base_url"`
	LocalMountPrefix   string `json:"local_mount_prefix"`
}

// PublicAppConfig is the API-safe configuration view with all secrets masked.
type PublicAppConfig struct {
	Backend          string               `json:"backend"`
	Cd2Address       string               `json:"cd2_address"`
	Cd2TokenSet      bool                 `json:"cd2_token_set"`
	Cd2TokenMasked   string               `json:"cd2_token_masked"`
	Cookies115Set    bool                 `json:"cookies_115_set"`
	Cookies115Masked string               `json:"cookies_115_masked"`
	MixedInbox       string               `json:"mixed_inbox"`
	JavInbox         string               `json:"jav_inbox"`
	CnInbox          string               `json:"cn_inbox"`
	JavLibrary       string               `json:"jav_library"`
	CnLibrary        string               `json:"cn_library"`
	MetaTube         PublicMetaTubeConfig `json:"metatube"`
	Jav              JavConfig            `json:"jav"`
	Engine           EngineConfig         `json:"engine"`
	Ai               PublicAiConfig       `json:"ai"`
	Words            WordsConfig          `json:"words"`
	Cover            CoverConfig          `json:"cover"`
}

// PublicMetaTubeConfig is the API-safe view of MetaTubeConfig.
type PublicMetaTubeConfig struct {
	Enabled          bool     `json:"enabled"`
	BaseURL          string   `json:"base_url"`
	TokenSet         bool     `json:"token_set"`
	TokenMasked      string   `json:"token_masked"`
	TimeoutSec       int      `json:"timeout_sec"`
	TranslateTitle   bool     `json:"translate_title"`
	TranslateTarget  string   `json:"translate_target"`
	ProviderPriority []string `json:"provider_priority"`
	OnScrapeFail     string   `json:"on_scrape_fail"`
}

// PublicAiConfig is the API-safe view of AiConfig.
type PublicAiConfig struct {
	Enabled         bool   `json:"enabled"`
	BaseURL         string `json:"base_url"`
	APIKeySet       bool   `json:"api_key_set"`
	APIKeyMasked    string `json:"api_key_masked"`
	Model           string `json:"model"`
	AssistJavNumber bool   `json:"assist_jav_number"`
}

// AppConfigPatch represents a partial update payload for AppConfig.
// Nil pointer fields leave existing values untouched; empty secret strings do not overwrite.
type AppConfigPatch struct {
	Backend    *string              `json:"backend"`
	Cd2Address *string              `json:"cd2_address"`
	Cd2Token   *string              `json:"cd2_token"`
	Cookies115 *string              `json:"cookies_115"`
	MixedInbox *string              `json:"mixed_inbox"`
	JavInbox   *string              `json:"jav_inbox"`
	CnInbox    *string              `json:"cn_inbox"`
	JavLibrary *string              `json:"jav_library"`
	CnLibrary  *string              `json:"cn_library"`
	MetaTube   *MetaTubeConfigPatch `json:"metatube"`
	Jav        *JavConfigPatch      `json:"jav"`
	Engine     *EngineConfigPatch   `json:"engine"`
	Ai         *AiConfigPatch       `json:"ai"`
	Words      *WordsConfigPatch    `json:"words"`
	Cover      *CoverConfigPatch    `json:"cover"`
}

// MetaTubeConfigPatch represents a partial update payload for MetaTubeConfig.
type MetaTubeConfigPatch struct {
	Enabled          *bool     `json:"enabled"`
	BaseURL          *string   `json:"base_url"`
	Token            *string   `json:"token"`
	TimeoutSec       *int      `json:"timeout_sec"`
	TranslateTitle   *bool     `json:"translate_title"`
	TranslateTarget  *string   `json:"translate_target"`
	ProviderPriority *[]string `json:"provider_priority"`
	OnScrapeFail     *string   `json:"on_scrape_fail"`
}

// JavConfigPatch represents a partial update payload for JavConfig.
type JavConfigPatch struct {
	DirTemplate          *string `json:"dir_template"`
	FileTemplate         *string `json:"file_template"`
	MaxActors            *int    `json:"max_actors"`
	MultiActorLabel      *string `json:"multi_actor_label"`
	UnknownActorLabel    *string `json:"unknown_actor_label"`
	MaxTitleLen          *int    `json:"max_title_len"`
	KeepMultiParts       *bool   `json:"keep_multi_parts"`
	KeepSubtitles        *bool   `json:"keep_subtitles"`
	KeepChineseSuffix    *bool   `json:"keep_chinese_suffix"`
	KeepUncensoredSuffix *bool   `json:"keep_uncensored_suffix"`
}

// EngineConfigPatch represents a partial update payload for EngineConfig.
type EngineConfigPatch struct {
	DryRun           *bool `json:"dry_run"`
	SchedulerEnabled *bool `json:"scheduler_enabled"`
	PollSeconds      *int  `json:"poll_seconds"`
	MinVideoMB       *int  `json:"min_video_mb"`
	OpDelayMinSec    *int  `json:"op_delay_min_sec"`
	OpDelayMaxSec    *int  `json:"op_delay_max_sec"`
	MaxOpsPerRun     *int  `json:"max_ops_per_run"`
	MaxItemsPerRun   *int  `json:"max_items_per_run"`
	SettleMinutes    *int  `json:"settle_minutes"`
}

// AiConfigPatch represents a partial update payload for AiConfig.
type AiConfigPatch struct {
	Enabled         *bool   `json:"enabled"`
	BaseURL         *string `json:"base_url"`
	APIKey          *string `json:"api_key"`
	Model           *string `json:"model"`
	AssistJavNumber *bool   `json:"assist_jav_number"`
}

// WordsConfigPatch represents a partial update payload for WordsConfig.
type WordsConfigPatch struct {
	AdWords      *[]string `json:"ad_words"`
	BracketHints *[]string `json:"bracket_hints"`
	TechTokens   *[]string `json:"tech_tokens"`
}

// CoverConfigPatch represents a partial update payload for CoverConfig.
type CoverConfigPatch struct {
	Enabled            *bool   `json:"enabled"`
	Mode               *string `json:"mode"`
	LocalStrmRoot      *string `json:"local_strm_root"`
	PreferBundledImage *bool   `json:"prefer_bundled_image"`
	CaptureEnabled     *bool   `json:"capture_enabled"`
	CapturePercents    *[]int  `json:"capture_percents"`
	GenerateFanart     *bool   `json:"generate_fanart"`
	Cd2HttpBaseURL     *string `json:"cd2_http_base_url"`
	LocalMountPrefix   *string `json:"local_mount_prefix"`
}

var defaultProviderPriority = []string{
	"FANZA", "AVBASE", "JAVBUS", "JAV321", "MGS", "DUGA", "FC2", "HEYZO", "1PONDO", "CARIBBEANCOM",
}

var defaultAdWords = []string{
	"永久地址", "永久发布", "发布页", "发布站", "最新地址", "最新域名",
	"防走失", "防屏蔽", "收藏本站", "收藏不迷路", "不迷路",
	"点击进入", "点我进入", "扫码观看", "二维码",
	"加微信", "加QQ", "联系方式", "招商代理",
	"注册送", "免费注册", "首充", "娱乐城", "棋牌", "博彩",
	"体育投注", "真人视讯", "澳门", "威尼斯人",
	"独家发布", "首发发布", "转载请注明", "搬运工",
}

var defaultBracketExtraHints = []string{
	"论坛", "社区", "发布", "官网", ".com", ".net", ".cc", ".la", ".tv", ".org", ".vip", ".xyz", ".top",
}

var defaultTechTokens = []string{
	"1080p", "720p", "2160p", "480p", "4k", "2k", "x264", "x265",
	"h264", "h265", "hevc", "avc", "aac", "60fps", "60帧", "60帧率", "120帧",
	"高清版", "超清版", "完整版", "未删减版", "未删减", "无水印版", "无水印",
	"修复版", "AI修复", "高码率", "蓝光", "原画", "国语中字",
}

// DefaultWords returns a fresh copy of the built-in v1 CN cleaning word lists.
func DefaultWords() WordsConfig {
	bracketHints := make([]string, 0, len(defaultAdWords)+len(defaultBracketExtraHints))
	bracketHints = append(bracketHints, defaultAdWords...)
	bracketHints = append(bracketHints, defaultBracketExtraHints...)
	return WordsConfig{
		AdWords:      slices.Clone(defaultAdWords),
		BracketHints: bracketHints,
		TechTokens:   slices.Clone(defaultTechTokens),
	}
}

// DefaultConfig returns a complete AppConfig populated with v2 defaults.
func DefaultConfig() AppConfig {
	return AppConfig{
		Backend: BackendCD2,
		MetaTube: MetaTubeConfig{
			Enabled:          true,
			BaseURL:          "http://metatube:8080",
			TimeoutSec:       45,
			TranslateTitle:   true,
			TranslateTarget:  "zh-CN",
			ProviderPriority: slices.Clone(defaultProviderPriority),
			OnScrapeFail:     OnScrapeFailReview,
		},
		Jav: JavConfig{
			DirTemplate:          "{actor}/{number} {title}",
			FileTemplate:         "{number}{suffix}{part}",
			MaxActors:            3,
			MultiActorLabel:      "多人",
			UnknownActorLabel:    "未知女优",
			MaxTitleLen:          60,
			KeepMultiParts:       true,
			KeepSubtitles:        true,
			KeepChineseSuffix:    true,
			KeepUncensoredSuffix: true,
		},
		Engine: EngineConfig{
			DryRun:           true,
			SchedulerEnabled: false,
			PollSeconds:      1800,
			MinVideoMB:       50,
			OpDelayMinSec:    3,
			OpDelayMaxSec:    8,
			MaxOpsPerRun:     60,
			MaxItemsPerRun:   20,
			SettleMinutes:    10,
		},
		Words: DefaultWords(),
		Cover: CoverConfig{
			Enabled:            true,
			Mode:               CoverModeLocalStrm,
			PreferBundledImage: true,
			CaptureEnabled:     true,
			CapturePercents:    []int{15, 30, 50},
			GenerateFanart:     true,
		},
	}
}

// MaskSecret masks sensitive strings while keeping at most the last 4 runes visible.
func MaskSecret(secret string) string {
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		return ""
	}
	r := []rune(trimmed)
	if len(r) > 4 {
		return "••••••" + string(r[len(r)-4:])
	}
	return "••••"
}

// Clone returns a deep copy of AppConfig with independent slice backing arrays.
func (c AppConfig) Clone() AppConfig {
	out := c
	if c.MetaTube.ProviderPriority != nil {
		out.MetaTube.ProviderPriority = slices.Clone(c.MetaTube.ProviderPriority)
	}
	if c.Words.AdWords != nil {
		out.Words.AdWords = slices.Clone(c.Words.AdWords)
	}
	if c.Words.BracketHints != nil {
		out.Words.BracketHints = slices.Clone(c.Words.BracketHints)
	}
	if c.Words.TechTokens != nil {
		out.Words.TechTokens = slices.Clone(c.Words.TechTokens)
	}
	if c.Cover.CapturePercents != nil {
		out.Cover.CapturePercents = slices.Clone(c.Cover.CapturePercents)
	}
	return out
}

// Normalize fills zero or invalid values with safe defaults in place.
func (c *AppConfig) Normalize() {
	c.Backend = strings.ToLower(strings.TrimSpace(c.Backend))
	if c.Backend != BackendCD2 && c.Backend != Backend115 {
		c.Backend = BackendCD2
	}

	c.Cd2Address = strings.TrimSpace(c.Cd2Address)
	c.Cd2Token = strings.TrimSpace(c.Cd2Token)
	c.Cookies115 = strings.TrimSpace(c.Cookies115)
	c.MixedInbox = strings.TrimSpace(c.MixedInbox)
	c.JavInbox = strings.TrimSpace(c.JavInbox)
	c.CnInbox = strings.TrimSpace(c.CnInbox)
	c.JavLibrary = strings.TrimSpace(c.JavLibrary)
	c.CnLibrary = strings.TrimSpace(c.CnLibrary)

	c.MetaTube.BaseURL = strings.TrimRight(strings.TrimSpace(c.MetaTube.BaseURL), "/")
	if c.MetaTube.BaseURL == "" {
		c.MetaTube.BaseURL = "http://metatube:8080"
	}
	c.MetaTube.Token = strings.TrimSpace(c.MetaTube.Token)
	if c.MetaTube.TimeoutSec <= 0 {
		c.MetaTube.TimeoutSec = 45
	}
	c.MetaTube.TranslateTarget = strings.TrimSpace(c.MetaTube.TranslateTarget)
	if c.MetaTube.TranslateTarget == "" {
		c.MetaTube.TranslateTarget = "zh-CN"
	}
	c.MetaTube.ProviderPriority = cleanStringSlice(c.MetaTube.ProviderPriority)
	if len(c.MetaTube.ProviderPriority) == 0 {
		c.MetaTube.ProviderPriority = slices.Clone(defaultProviderPriority)
	}
	c.MetaTube.OnScrapeFail = strings.ToLower(strings.TrimSpace(c.MetaTube.OnScrapeFail))
	switch c.MetaTube.OnScrapeFail {
	case OnScrapeFailReview, OnScrapeFailFallbackNumber, OnScrapeFailSkip:
	default:
		c.MetaTube.OnScrapeFail = OnScrapeFailReview
	}

	c.Jav.DirTemplate = strings.TrimSpace(c.Jav.DirTemplate)
	if c.Jav.DirTemplate == "" {
		c.Jav.DirTemplate = "{actor}/{number} {title}"
	}
	c.Jav.FileTemplate = strings.TrimSpace(c.Jav.FileTemplate)
	if c.Jav.FileTemplate == "" {
		c.Jav.FileTemplate = "{number}{suffix}{part}"
	}
	if c.Jav.MaxActors <= 0 {
		c.Jav.MaxActors = 3
	}
	c.Jav.MultiActorLabel = strings.TrimSpace(c.Jav.MultiActorLabel)
	if c.Jav.MultiActorLabel == "" {
		c.Jav.MultiActorLabel = "多人"
	}
	c.Jav.UnknownActorLabel = strings.TrimSpace(c.Jav.UnknownActorLabel)
	if c.Jav.UnknownActorLabel == "" {
		c.Jav.UnknownActorLabel = "未知女优"
	}
	if c.Jav.MaxTitleLen <= 0 {
		c.Jav.MaxTitleLen = 60
	}

	if c.Engine.PollSeconds <= 0 {
		c.Engine.PollSeconds = 1800
	}
	if c.Engine.MinVideoMB <= 0 {
		c.Engine.MinVideoMB = 50
	}
	if c.Engine.OpDelayMinSec <= 0 {
		c.Engine.OpDelayMinSec = 3
	}
	if c.Engine.OpDelayMaxSec <= 0 {
		c.Engine.OpDelayMaxSec = 8
	}
	if c.Engine.OpDelayMaxSec < c.Engine.OpDelayMinSec {
		c.Engine.OpDelayMaxSec = c.Engine.OpDelayMinSec
	}
	if c.Engine.MaxOpsPerRun <= 0 {
		c.Engine.MaxOpsPerRun = 60
	}
	if c.Engine.MaxItemsPerRun <= 0 {
		c.Engine.MaxItemsPerRun = 20
	}
	if c.Engine.SettleMinutes <= 0 {
		c.Engine.SettleMinutes = 10
	}

	c.Ai.BaseURL = strings.TrimRight(strings.TrimSpace(c.Ai.BaseURL), "/")
	c.Ai.APIKey = strings.TrimSpace(c.Ai.APIKey)
	c.Ai.Model = strings.TrimSpace(c.Ai.Model)

	defaults := DefaultWords()
	if c.Words.AdWords == nil {
		c.Words.AdWords = defaults.AdWords
	} else {
		c.Words.AdWords = cleanStringSlice(c.Words.AdWords)
	}
	if c.Words.BracketHints == nil {
		c.Words.BracketHints = defaults.BracketHints
	} else {
		c.Words.BracketHints = cleanStringSlice(c.Words.BracketHints)
	}
	if c.Words.TechTokens == nil {
		c.Words.TechTokens = defaults.TechTokens
	} else {
		c.Words.TechTokens = cleanStringSlice(c.Words.TechTokens)
	}

	c.Cover.Mode = strings.ToLower(strings.TrimSpace(c.Cover.Mode))
	switch c.Cover.Mode {
	case CoverModeLocalStrm, CoverModeCloud, CoverModeBoth:
	default:
		c.Cover.Mode = CoverModeLocalStrm
	}
	c.Cover.LocalStrmRoot = strings.TrimSpace(c.Cover.LocalStrmRoot)
	c.Cover.Cd2HttpBaseURL = strings.TrimRight(strings.TrimSpace(c.Cover.Cd2HttpBaseURL), "/")
	c.Cover.LocalMountPrefix = strings.TrimSpace(c.Cover.LocalMountPrefix)
	c.Cover.CapturePercents = normalizePercents(c.Cover.CapturePercents)
}

// Configured reports whether backend credentials and at least one inbox->library route are set.
func (c AppConfig) Configured() bool {
	backend := strings.ToLower(strings.TrimSpace(c.Backend))
	if backend == "" {
		backend = BackendCD2
	}

	var authReady bool
	switch backend {
	case Backend115:
		authReady = strings.TrimSpace(c.Cookies115) != ""
	case BackendCD2:
		authReady = strings.TrimSpace(c.Cd2Address) != "" && strings.TrimSpace(c.Cd2Token) != ""
	default:
		return false
	}
	if !authReady {
		return false
	}

	mixedReady := strings.TrimSpace(c.MixedInbox) != "" &&
		(strings.TrimSpace(c.JavLibrary) != "" || strings.TrimSpace(c.CnLibrary) != "")
	javReady := strings.TrimSpace(c.JavInbox) != "" && strings.TrimSpace(c.JavLibrary) != ""
	cnReady := strings.TrimSpace(c.CnInbox) != "" && strings.TrimSpace(c.CnLibrary) != ""

	return mixedReady || javReady || cnReady
}

// ToPublic converts AppConfig into a secret-safe PublicAppConfig for HTTP responses.
func (c AppConfig) ToPublic() PublicAppConfig {
	cloned := c.Clone()
	return PublicAppConfig{
		Backend:          cloned.Backend,
		Cd2Address:       cloned.Cd2Address,
		Cd2TokenSet:      cloned.Cd2Token != "",
		Cd2TokenMasked:   MaskSecret(cloned.Cd2Token),
		Cookies115Set:    cloned.Cookies115 != "",
		Cookies115Masked: MaskSecret(cloned.Cookies115),
		MixedInbox:       cloned.MixedInbox,
		JavInbox:         cloned.JavInbox,
		CnInbox:          cloned.CnInbox,
		JavLibrary:       cloned.JavLibrary,
		CnLibrary:        cloned.CnLibrary,
		MetaTube: PublicMetaTubeConfig{
			Enabled:          cloned.MetaTube.Enabled,
			BaseURL:          cloned.MetaTube.BaseURL,
			TokenSet:         cloned.MetaTube.Token != "",
			TokenMasked:      MaskSecret(cloned.MetaTube.Token),
			TimeoutSec:       cloned.MetaTube.TimeoutSec,
			TranslateTitle:   cloned.MetaTube.TranslateTitle,
			TranslateTarget:  cloned.MetaTube.TranslateTarget,
			ProviderPriority: cloned.MetaTube.ProviderPriority,
			OnScrapeFail:     cloned.MetaTube.OnScrapeFail,
		},
		Jav:    cloned.Jav,
		Engine: cloned.Engine,
		Ai: PublicAiConfig{
			Enabled:         cloned.Ai.Enabled,
			BaseURL:         cloned.Ai.BaseURL,
			APIKeySet:       cloned.Ai.APIKey != "",
			APIKeyMasked:    MaskSecret(cloned.Ai.APIKey),
			Model:           cloned.Ai.Model,
			AssistJavNumber: cloned.Ai.AssistJavNumber,
		},
		Words: cloned.Words,
		Cover: cloned.Cover,
	}
}

// ApplyUpdate applies non-nil fields from patch onto c and normalizes the result.
// Secret fields ignore empty or whitespace-only values so existing credentials are preserved.
func (c *AppConfig) ApplyUpdate(patch AppConfigPatch) {
	if patch.Backend != nil {
		c.Backend = *patch.Backend
	}
	if patch.Cd2Address != nil {
		c.Cd2Address = *patch.Cd2Address
	}
	if patch.Cd2Token != nil && strings.TrimSpace(*patch.Cd2Token) != "" {
		c.Cd2Token = *patch.Cd2Token
	}
	if patch.Cookies115 != nil && strings.TrimSpace(*patch.Cookies115) != "" {
		c.Cookies115 = *patch.Cookies115
	}
	if patch.MixedInbox != nil {
		c.MixedInbox = *patch.MixedInbox
	}
	if patch.JavInbox != nil {
		c.JavInbox = *patch.JavInbox
	}
	if patch.CnInbox != nil {
		c.CnInbox = *patch.CnInbox
	}
	if patch.JavLibrary != nil {
		c.JavLibrary = *patch.JavLibrary
	}
	if patch.CnLibrary != nil {
		c.CnLibrary = *patch.CnLibrary
	}

	if patch.MetaTube != nil {
		c.applyMetaTubePatch(*patch.MetaTube)
	}
	if patch.Jav != nil {
		c.applyJavPatch(*patch.Jav)
	}
	if patch.Engine != nil {
		c.applyEnginePatch(*patch.Engine)
	}
	if patch.Ai != nil {
		c.applyAiPatch(*patch.Ai)
	}
	if patch.Words != nil {
		c.applyWordsPatch(*patch.Words)
	}
	if patch.Cover != nil {
		c.applyCoverPatch(*patch.Cover)
	}

	c.Normalize()
}

func (c *AppConfig) applyMetaTubePatch(p MetaTubeConfigPatch) {
	if p.Enabled != nil {
		c.MetaTube.Enabled = *p.Enabled
	}
	if p.BaseURL != nil {
		c.MetaTube.BaseURL = *p.BaseURL
	}
	if p.Token != nil && strings.TrimSpace(*p.Token) != "" {
		c.MetaTube.Token = *p.Token
	}
	if p.TimeoutSec != nil {
		c.MetaTube.TimeoutSec = *p.TimeoutSec
	}
	if p.TranslateTitle != nil {
		c.MetaTube.TranslateTitle = *p.TranslateTitle
	}
	if p.TranslateTarget != nil {
		c.MetaTube.TranslateTarget = *p.TranslateTarget
	}
	if p.ProviderPriority != nil {
		c.MetaTube.ProviderPriority = cleanStringSlice(*p.ProviderPriority)
	}
	if p.OnScrapeFail != nil {
		c.MetaTube.OnScrapeFail = *p.OnScrapeFail
	}
}

func (c *AppConfig) applyJavPatch(p JavConfigPatch) {
	if p.DirTemplate != nil {
		c.Jav.DirTemplate = *p.DirTemplate
	}
	if p.FileTemplate != nil {
		c.Jav.FileTemplate = *p.FileTemplate
	}
	if p.MaxActors != nil {
		c.Jav.MaxActors = *p.MaxActors
	}
	if p.MultiActorLabel != nil {
		c.Jav.MultiActorLabel = *p.MultiActorLabel
	}
	if p.UnknownActorLabel != nil {
		c.Jav.UnknownActorLabel = *p.UnknownActorLabel
	}
	if p.MaxTitleLen != nil {
		c.Jav.MaxTitleLen = *p.MaxTitleLen
	}
	if p.KeepMultiParts != nil {
		c.Jav.KeepMultiParts = *p.KeepMultiParts
	}
	if p.KeepSubtitles != nil {
		c.Jav.KeepSubtitles = *p.KeepSubtitles
	}
	if p.KeepChineseSuffix != nil {
		c.Jav.KeepChineseSuffix = *p.KeepChineseSuffix
	}
	if p.KeepUncensoredSuffix != nil {
		c.Jav.KeepUncensoredSuffix = *p.KeepUncensoredSuffix
	}
}

func (c *AppConfig) applyEnginePatch(p EngineConfigPatch) {
	if p.DryRun != nil {
		c.Engine.DryRun = *p.DryRun
	}
	if p.SchedulerEnabled != nil {
		c.Engine.SchedulerEnabled = *p.SchedulerEnabled
	}
	if p.PollSeconds != nil {
		c.Engine.PollSeconds = *p.PollSeconds
	}
	if p.MinVideoMB != nil {
		c.Engine.MinVideoMB = *p.MinVideoMB
	}
	if p.OpDelayMinSec != nil {
		c.Engine.OpDelayMinSec = *p.OpDelayMinSec
	}
	if p.OpDelayMaxSec != nil {
		c.Engine.OpDelayMaxSec = *p.OpDelayMaxSec
	}
	if p.MaxOpsPerRun != nil {
		c.Engine.MaxOpsPerRun = *p.MaxOpsPerRun
	}
	if p.MaxItemsPerRun != nil {
		c.Engine.MaxItemsPerRun = *p.MaxItemsPerRun
	}
	if p.SettleMinutes != nil {
		c.Engine.SettleMinutes = *p.SettleMinutes
	}
}

func (c *AppConfig) applyAiPatch(p AiConfigPatch) {
	if p.Enabled != nil {
		c.Ai.Enabled = *p.Enabled
	}
	if p.BaseURL != nil {
		c.Ai.BaseURL = *p.BaseURL
	}
	if p.APIKey != nil && strings.TrimSpace(*p.APIKey) != "" {
		c.Ai.APIKey = *p.APIKey
	}
	if p.Model != nil {
		c.Ai.Model = *p.Model
	}
	if p.AssistJavNumber != nil {
		c.Ai.AssistJavNumber = *p.AssistJavNumber
	}
}

func (c *AppConfig) applyWordsPatch(p WordsConfigPatch) {
	if p.AdWords != nil {
		c.Words.AdWords = cleanStringSlice(*p.AdWords)
	}
	if p.BracketHints != nil {
		c.Words.BracketHints = cleanStringSlice(*p.BracketHints)
	}
	if p.TechTokens != nil {
		c.Words.TechTokens = cleanStringSlice(*p.TechTokens)
	}
}

func (c *AppConfig) applyCoverPatch(p CoverConfigPatch) {
	if p.Enabled != nil {
		c.Cover.Enabled = *p.Enabled
	}
	if p.Mode != nil {
		c.Cover.Mode = *p.Mode
	}
	if p.LocalStrmRoot != nil {
		c.Cover.LocalStrmRoot = *p.LocalStrmRoot
	}
	if p.PreferBundledImage != nil {
		c.Cover.PreferBundledImage = *p.PreferBundledImage
	}
	if p.CaptureEnabled != nil {
		c.Cover.CaptureEnabled = *p.CaptureEnabled
	}
	if p.CapturePercents != nil {
		c.Cover.CapturePercents = slices.Clone(*p.CapturePercents)
	}
	if p.GenerateFanart != nil {
		c.Cover.GenerateFanart = *p.GenerateFanart
	}
	if p.Cd2HttpBaseURL != nil {
		c.Cover.Cd2HttpBaseURL = *p.Cd2HttpBaseURL
	}
	if p.LocalMountPrefix != nil {
		c.Cover.LocalMountPrefix = *p.LocalMountPrefix
	}
}

func normalizePercents(in []int) []int {
	seen := make(map[int]struct{}, len(in))
	out := make([]int, 0, len(in))
	for _, p := range in {
		if p < 1 || p > 95 {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	if len(out) == 0 {
		return []int{15, 30, 50}
	}
	return out
}

func cleanStringSlice(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
