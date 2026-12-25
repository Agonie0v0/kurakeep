package config

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
)

const (
	BackendCD2   = "cd2"
	Backend115   = "115"
	BackendLocal = "local"

	OnScrapeFailReview         = "review"
	OnScrapeFailFallbackNumber = "fallback_number"
	OnScrapeFailSkip           = "skip"

	CoverModeLocalStrm   = "local_strm"
	CoverModeCloud       = "cloud"
	CoverModeBoth        = "both"
	CoverModeMetadataDir = "metadata_dir"

	BlockedPolicyReview = "review"
	BlockedPolicySkip   = "skip"

	PipelineScrape  = "scrape"
	PipelineClean   = "clean"
	PipelineArchive = "archive"

	ScraperNone    = ""
	ScraperBuiltin = "builtin"
	ScraperTPDB    = "tpdb"
	ScraperStashDB = "stashdb"

	// v1 used the same key for the scraper settings block and the category scraper ID.
	legacyScraperConfigKey = "metatube"

	MatchBuiltinNone    = ""
	MatchBuiltinJav     = "jav_number"
	MatchBuiltinCn      = "chinese"
	MatchBuiltinWestern = "western"
	MatchBuiltinKorean  = "korean"
	MatchBuiltinAnime   = "anime"

	// ClearSecretSentinel explicitly clears a persisted secret when passed in a config update or import.
	ClearSecretSentinel = "__CLEAR__"
)

// CategoryMatchRule defines built-in, keyword, and regex matching rules for auto-routing.
type CategoryMatchRule struct {
	Builtin  string   `json:"builtin"`
	Keywords []string `json:"keywords"`
	Regex    string   `json:"regex"`
}

// CategoryConfig defines a user-configurable media category, its pipeline, scraper, routes, and templates.
type CategoryConfig struct {
	ID                 string            `json:"id"`
	Name               string            `json:"name"`
	Enabled            bool              `json:"enabled"`
	Pipeline           string            `json:"pipeline"`
	Scraper            string            `json:"scraper"`
	InboxDir           string            `json:"inbox_dir"`
	LibraryDir         string            `json:"library_dir"`
	DirTemplate        string            `json:"dir_template"`
	FileTemplate       string            `json:"file_template"`
	Color              string            `json:"color"`
	CoverEnabled       *bool             `json:"cover_enabled,omitempty"`
	NfoEnabled         *bool             `json:"nfo_enabled,omitempty"`
	TranslateTitle     *bool             `json:"translate_title,omitempty"`
	OrganizeMode       string            `json:"organize_mode,omitempty"`
	ScraperProviders   []string          `json:"scraper_providers,omitempty"`
	WatermarkOverride  *bool             `json:"watermark_override,omitempty"`
	ExtraFanartEnabled *bool             `json:"extra_fanart_enabled,omitempty"`
	TrailerEnabled     *bool             `json:"trailer_enabled,omitempty"`
	SubtitleEnabled    *bool             `json:"subtitle_enabled,omitempty"`
	WatchEnabled       bool              `json:"watch_enabled,omitempty"`
	WatchIntervalSec   int               `json:"watch_interval_sec,omitempty"`
	MatchRules         CategoryMatchRule `json:"match_rules"`
}

// TPDBConfig configures ThePornDB metadata scraping service.
type TPDBConfig struct {
	Enabled    bool   `json:"enabled"`
	BaseURL    string `json:"base_url"`
	APIKey     string `json:"api_key"`
	TimeoutSec int    `json:"timeout_sec"`
}

// AppConfig defines the shared application configuration persisted in SQLite
// and shared across storage, scraper, cleaner, engine, and web API packages.
type AppConfig struct {
	Backend    string `json:"backend"`
	Cd2Address string `json:"cd2_address"`
	Cd2Token   string `json:"cd2_token"`
	Cookies115 string `json:"cookies_115"`
	LocalRoot  string `json:"local_root"`

	MixedInbox string           `json:"mixed_inbox"`
	Article    ArticleConfig    `json:"article"`
	JavInbox   string           `json:"jav_inbox"`
	CnInbox    string           `json:"cn_inbox"`
	JavLibrary string           `json:"jav_library"`
	CnLibrary  string           `json:"cn_library"`
	Categories []CategoryConfig `json:"categories"`

	TPDB        TPDBConfig        `json:"tpdb"`
	Scraper     ScraperConfig     `json:"scraper"`
	Translator  TranslatorConfig  `json:"translator"`
	Artwork     ArtworkConfig     `json:"artwork"`
	Subtitle    SubtitleConfig    `json:"subtitle"`
	Replacement ReplacementConfig `json:"replacement"`
	OpenAPI     OpenAPIConfig     `json:"openapi"`
	Jav         JavConfig         `json:"jav"`
	Engine      EngineConfig      `json:"engine"`
	Ai          AiConfig          `json:"ai"`
	Words       WordsConfig       `json:"words"`
	Cover       CoverConfig       `json:"cover"`
	Backup      BackupConfig      `json:"backup"`
	Notify      NotifyConfig      `json:"notify"`
	Emby        EmbyConfig        `json:"emby"`
	DeadLink    DeadLinkConfig    `json:"deadlink"`
	Strm        StrmConfig        `json:"strm"`

	jsonMigrated bool
}

// legacyScraperImport holds v1 scraper settings while decoding stored or imported JSON.
// Migration copies the relevant fields into Scraper and Translator.
type legacyScraperImport struct {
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
	DirTemplate          string   `json:"dir_template"`
	FileTemplate         string   `json:"file_template"`
	MaxActors            int      `json:"max_actors"`
	MultiActorLabel      string   `json:"multi_actor_label"`
	UnknownActorLabel    string   `json:"unknown_actor_label"`
	MaxTitleLen          int      `json:"max_title_len"`
	KeepMultiParts       bool     `json:"keep_multi_parts"`
	KeepSubtitles        bool     `json:"keep_subtitles"`
	KeepChineseSuffix    bool     `json:"keep_chinese_suffix"`
	KeepUncensoredSuffix bool     `json:"keep_uncensored_suffix"`
	KeepResolutionSuffix bool     `json:"keep_resolution_suffix"`
	CustomSuffixTokens   []string `json:"custom_suffix_tokens"`
}

// EngineConfig configures scan, rate-limiting, and scheduler behavior.
type EngineConfig struct {
	DryRun               bool    `json:"dry_run"`
	SchedulerEnabled     bool    `json:"scheduler_enabled"`
	PollSeconds          int     `json:"poll_seconds"`
	MinVideoMB           int     `json:"min_video_mb"`
	OpDelayMinSec        int     `json:"op_delay_min_sec"`
	OpDelayMaxSec        int     `json:"op_delay_max_sec"`
	MaxOpsPerRun         int     `json:"max_ops_per_run"`
	MaxItemsPerRun       int     `json:"max_items_per_run"`
	SettleMinutes        int     `json:"settle_minutes"`
	BlockedSourcePolicy  string  `json:"blocked_source_policy"`
	DuplicateIntercept   bool    `json:"duplicate_intercept"`
	CrossRunBackoff      bool    `json:"cross_run_backoff"`
	BackoffMaxMultiplier float64 `json:"backoff_max_multiplier"`
	DiagnosticsCacheMin  int     `json:"diagnostics_cache_min"`
	AutoOrganizeOffline   bool     `json:"auto_organize_offline"`
	PreviewBeforeLive     bool     `json:"preview_before_live"`
	ProtectUnknownFiles   bool     `json:"protect_unknown_files"`
	ExtractTempDir        string   `json:"extract_temp_dir,omitempty"`
	ExtractPasswords      []string `json:"extract_passwords,omitempty"`
	ExtractMaxNestedDepth int      `json:"extract_max_nested_depth,omitempty"`
}

// PublicEngineConfig aliases EngineConfig for API-safe views.
type PublicEngineConfig = EngineConfig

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
	AdWords             []string `json:"ad_words"`
	BracketHints        []string `json:"bracket_hints"`
	TechTokens          []string `json:"tech_tokens"`
	NormalizeSimplified bool     `json:"normalize_simplified"`
	BlockedSources      []string `json:"blocked_sources"`
}

// CoverConfig configures automatic cover extraction and delivery for CN media.
type CoverConfig struct {
	Enabled             bool   `json:"enabled"`
	Mode                string `json:"mode"` // local_strm | cloud | both
	LocalStrmRoot       string `json:"local_strm_root"`
	PreferBundledImage  bool   `json:"prefer_bundled_image"`
	CaptureEnabled      bool   `json:"capture_enabled"`
	CaptureLowBandwidth bool   `json:"capture_low_bandwidth"`
	CaptureOffsetSec    int    `json:"capture_offset_sec"`
	CapturePercents     []int  `json:"capture_percents"`
	GenerateFanart      bool   `json:"generate_fanart"`
	Cd2HttpBaseURL      string `json:"cd2_http_base_url"`
	LocalMountPrefix    string `json:"local_mount_prefix"`
	GenerateNfo         bool   `json:"generate_nfo"`
	AntiFakeEnabled     bool   `json:"anti_fake_enabled"`
}

// BackupConfig configures scheduled SQLite database backups and retention.
type BackupConfig struct {
	Enabled   bool `json:"enabled"`
	Hour      int  `json:"hour"`
	KeepCount int  `json:"keep_count"`
}

// NotifyConfig configures outbound notifications (Telegram, Bark, Webhook) and Telegram polling.
type NotifyConfig struct {
	Enabled                bool     `json:"enabled"`
	NotifyOnSuccess        bool     `json:"notify_on_success"`
	NotifyOnError          bool     `json:"notify_on_error"`
	SkipEmptyRun           bool     `json:"skip_empty_run"`
	SkipDryRun             bool     `json:"skip_dry_run"`
	ProxyURL               string   `json:"proxy_url"`
	TelegramEnabled        bool     `json:"telegram_enabled"`
	TelegramBotToken       string   `json:"telegram_bot_token"`
	TelegramChatID         string   `json:"telegram_chat_id"`
	TelegramBaseURL        string   `json:"telegram_base_url"`
	TelegramPollingEnabled bool     `json:"telegram_polling_enabled"`
	TelegramAllowedChatIDs []string `json:"telegram_allowed_chat_ids"`
	BarkEnabled            bool     `json:"bark_enabled"`
	BarkURL                string   `json:"bark_url"`
	BarkKey                string   `json:"bark_key"`
	WebhookEnabled         bool     `json:"webhook_enabled"`
	WebhookURL             string   `json:"webhook_url"`
	WebhookSecret          string   `json:"webhook_secret"`
}

// PathMapping maps a cloud storage path prefix to an Emby visible path prefix.
type PathMapping struct {
	CloudPrefix string `json:"cloud_prefix"`
	EmbyPrefix  string `json:"emby_prefix"`
}

// EmbyConfig configures Emby server refresh and visibility verification.
type EmbyConfig struct {
	Enabled              bool          `json:"enabled"`
	BaseURL              string        `json:"base_url"`
	APIKey               string        `json:"api_key"`
	PathMappings         []PathMapping `json:"path_mappings"`
	RefreshDelaySec      int           `json:"refresh_delay_sec"`
	VerifyDelayMin       int           `json:"verify_delay_min"`
	WebhookDeleteEnabled bool          `json:"webhook_delete_enabled"`
	WebhookDeleteMaxOps  int           `json:"webhook_delete_max_ops"`
}

// DeadLinkConfig configures periodic library dead-link verification.
type DeadLinkConfig struct {
	Enabled      bool `json:"enabled"`
	IntervalDays int  `json:"interval_days"`
	BatchLimit   int  `json:"batch_limit"`
}

// PublicAppConfig is the API-safe configuration view with all secrets masked.
type PublicAppConfig struct {
	Backend          string                  `json:"backend"`
	Cd2Address       string                  `json:"cd2_address"`
	Cd2TokenSet      bool                    `json:"cd2_token_set"`
	Cd2TokenMasked   string                  `json:"cd2_token_masked"`
	Cookies115Set    bool                    `json:"cookies_115_set"`
	Cookies115Masked string                  `json:"cookies_115_masked"`
	LocalRoot        string                  `json:"local_root"`
	MixedInbox       string                  `json:"mixed_inbox"`
	Article          ArticleConfig           `json:"article"`
	JavInbox         string                  `json:"jav_inbox"`
	CnInbox          string                  `json:"cn_inbox"`
	JavLibrary       string                  `json:"jav_library"`
	CnLibrary        string                  `json:"cn_library"`
	Categories       []CategoryConfig        `json:"categories"`
	TPDB             PublicTPDBConfig        `json:"tpdb"`
	Scraper          PublicScraperConfig     `json:"scraper"`
	Translator       PublicTranslatorConfig  `json:"translator"`
	Artwork          PublicArtworkConfig     `json:"artwork"`
	Subtitle         PublicSubtitleConfig    `json:"subtitle"`
	Replacement      PublicReplacementConfig `json:"replacement"`
	OpenAPI          PublicOpenAPIConfig     `json:"openapi"`
	Jav              JavConfig               `json:"jav"`
	Engine           PublicEngineConfig      `json:"engine"`
	Ai               PublicAiConfig          `json:"ai"`
	Words            WordsConfig             `json:"words"`
	Cover            CoverConfig             `json:"cover"`
	Backup           BackupConfig            `json:"backup"`
	Notify           PublicNotifyConfig      `json:"notify"`
	Emby             PublicEmbyConfig        `json:"emby"`
	DeadLink         DeadLinkConfig          `json:"deadlink"`
	Strm             PublicStrmConfig        `json:"strm"`
}

// PublicTPDBConfig is the API-safe view of TPDBConfig with APIKey masked.
type PublicTPDBConfig struct {
	Enabled      bool   `json:"enabled"`
	BaseURL      string `json:"base_url"`
	APIKeySet    bool   `json:"api_key_set"`
	APIKeyMasked string `json:"api_key_masked"`
	TimeoutSec   int    `json:"timeout_sec"`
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

// PublicNotifyConfig is the API-safe view of NotifyConfig with secrets masked.
type PublicNotifyConfig struct {
	Enabled                bool     `json:"enabled"`
	NotifyOnSuccess        bool     `json:"notify_on_success"`
	NotifyOnError          bool     `json:"notify_on_error"`
	SkipEmptyRun           bool     `json:"skip_empty_run"`
	SkipDryRun             bool     `json:"skip_dry_run"`
	ProxyURL               string   `json:"proxy_url"`
	TelegramEnabled        bool     `json:"telegram_enabled"`
	TelegramBotTokenSet    bool     `json:"telegram_bot_token_set"`
	TelegramBotTokenMasked string   `json:"telegram_bot_token_masked"`
	TelegramChatID         string   `json:"telegram_chat_id"`
	TelegramBaseURL        string   `json:"telegram_base_url"`
	TelegramPollingEnabled bool     `json:"telegram_polling_enabled"`
	TelegramAllowedChatIDs []string `json:"telegram_allowed_chat_ids"`
	BarkEnabled            bool     `json:"bark_enabled"`
	BarkURL                string   `json:"bark_url"`
	BarkKeySet             bool     `json:"bark_key_set"`
	BarkKeyMasked          string   `json:"bark_key_masked"`
	WebhookEnabled         bool     `json:"webhook_enabled"`
	WebhookURL             string   `json:"webhook_url"`
	WebhookSecretSet       bool     `json:"webhook_secret_set"`
	WebhookSecretMasked    string   `json:"webhook_secret_masked"`
}

// PublicEmbyConfig is the API-safe view of EmbyConfig with APIKey masked.
type PublicEmbyConfig struct {
	Enabled              bool          `json:"enabled"`
	BaseURL              string        `json:"base_url"`
	APIKeySet            bool          `json:"api_key_set"`
	APIKeyMasked         string        `json:"api_key_masked"`
	PathMappings         []PathMapping `json:"path_mappings"`
	RefreshDelaySec      int           `json:"refresh_delay_sec"`
	VerifyDelayMin       int           `json:"verify_delay_min"`
	WebhookDeleteEnabled bool          `json:"webhook_delete_enabled"`
	WebhookDeleteMaxOps  int           `json:"webhook_delete_max_ops"`
}

// AppConfigPatch represents a partial update payload for AppConfig.
// Nil pointer fields leave existing values untouched; empty secret strings do not overwrite.
type AppConfigPatch struct {
	Backend     *string                 `json:"backend"`
	Cd2Address  *string                 `json:"cd2_address"`
	Cd2Token    *string                 `json:"cd2_token"`
	Cookies115  *string                 `json:"cookies_115"`
	LocalRoot   *string                 `json:"local_root"`
	MixedInbox  *string                 `json:"mixed_inbox"`
	Article     *ArticleConfig          `json:"article"`
	JavInbox    *string                 `json:"jav_inbox"`
	CnInbox     *string                 `json:"cn_inbox"`
	JavLibrary  *string                 `json:"jav_library"`
	CnLibrary   *string                 `json:"cn_library"`
	Categories  *[]CategoryConfig       `json:"categories"`
	TPDB        *TPDBConfigPatch        `json:"tpdb"`
	Scraper     *ScraperConfigPatch     `json:"scraper"`
	Translator  *TranslatorConfigPatch  `json:"translator"`
	Artwork     *ArtworkConfigPatch     `json:"artwork"`
	Subtitle    *SubtitleConfigPatch    `json:"subtitle"`
	Replacement *ReplacementConfigPatch `json:"replacement"`
	OpenAPI     *OpenAPIConfigPatch     `json:"openapi"`
	Jav         *JavConfigPatch         `json:"jav"`
	Engine      *EngineConfigPatch      `json:"engine"`
	Ai          *AiConfigPatch          `json:"ai"`
	Words       *WordsConfigPatch       `json:"words"`
	Cover       *CoverConfigPatch       `json:"cover"`
	Backup      *BackupConfigPatch      `json:"backup"`
	Notify      *NotifyConfigPatch      `json:"notify"`
	Emby        *EmbyConfigPatch        `json:"emby"`
	DeadLink    *DeadLinkConfigPatch    `json:"deadlink"`
	Strm        *StrmConfigPatch        `json:"strm"`
}

// TPDBConfigPatch represents a partial update payload for TPDBConfig.
type TPDBConfigPatch struct {
	Enabled    *bool   `json:"enabled"`
	BaseURL    *string `json:"base_url"`
	APIKey     *string `json:"api_key"`
	TimeoutSec *int    `json:"timeout_sec"`
}

// JavConfigPatch represents a partial update payload for JavConfig.
type JavConfigPatch struct {
	DirTemplate          *string   `json:"dir_template"`
	FileTemplate         *string   `json:"file_template"`
	MaxActors            *int      `json:"max_actors"`
	MultiActorLabel      *string   `json:"multi_actor_label"`
	UnknownActorLabel    *string   `json:"unknown_actor_label"`
	MaxTitleLen          *int      `json:"max_title_len"`
	KeepMultiParts       *bool     `json:"keep_multi_parts"`
	KeepSubtitles        *bool     `json:"keep_subtitles"`
	KeepChineseSuffix    *bool     `json:"keep_chinese_suffix"`
	KeepUncensoredSuffix *bool     `json:"keep_uncensored_suffix"`
	KeepResolutionSuffix *bool     `json:"keep_resolution_suffix"`
	CustomSuffixTokens   *[]string `json:"custom_suffix_tokens"`
}

// EngineConfigPatch represents a partial update payload for EngineConfig.
type EngineConfigPatch struct {
	DryRun               *bool    `json:"dry_run"`
	SchedulerEnabled     *bool    `json:"scheduler_enabled"`
	PollSeconds          *int     `json:"poll_seconds"`
	MinVideoMB           *int     `json:"min_video_mb"`
	OpDelayMinSec        *int     `json:"op_delay_min_sec"`
	OpDelayMaxSec        *int     `json:"op_delay_max_sec"`
	MaxOpsPerRun         *int     `json:"max_ops_per_run"`
	MaxItemsPerRun       *int     `json:"max_items_per_run"`
	SettleMinutes        *int     `json:"settle_minutes"`
	BlockedSourcePolicy  *string  `json:"blocked_source_policy"`
	DuplicateIntercept   *bool    `json:"duplicate_intercept"`
	CrossRunBackoff      *bool    `json:"cross_run_backoff"`
	BackoffMaxMultiplier *float64 `json:"backoff_max_multiplier"`
	DiagnosticsCacheMin  *int     `json:"diagnostics_cache_min"`
	AutoOrganizeOffline   *bool     `json:"auto_organize_offline"`
	PreviewBeforeLive     *bool     `json:"preview_before_live"`
	ProtectUnknownFiles   *bool     `json:"protect_unknown_files"`
	ExtractTempDir        *string   `json:"extract_temp_dir"`
	ExtractPasswords      *[]string `json:"extract_passwords"`
	ExtractMaxNestedDepth *int      `json:"extract_max_nested_depth"`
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
	AdWords             *[]string `json:"ad_words"`
	BracketHints        *[]string `json:"bracket_hints"`
	TechTokens          *[]string `json:"tech_tokens"`
	NormalizeSimplified *bool     `json:"normalize_simplified"`
	BlockedSources      *[]string `json:"blocked_sources"`
}

// CoverConfigPatch represents a partial update payload for CoverConfig.
type CoverConfigPatch struct {
	Enabled             *bool   `json:"enabled"`
	Mode                *string `json:"mode"`
	LocalStrmRoot       *string `json:"local_strm_root"`
	PreferBundledImage  *bool   `json:"prefer_bundled_image"`
	CaptureEnabled      *bool   `json:"capture_enabled"`
	CaptureLowBandwidth *bool   `json:"capture_low_bandwidth"`
	CaptureOffsetSec    *int    `json:"capture_offset_sec"`
	CapturePercents     *[]int  `json:"capture_percents"`
	GenerateFanart      *bool   `json:"generate_fanart"`
	Cd2HttpBaseURL      *string `json:"cd2_http_base_url"`
	LocalMountPrefix    *string `json:"local_mount_prefix"`
	GenerateNfo         *bool   `json:"generate_nfo"`
	AntiFakeEnabled     *bool   `json:"anti_fake_enabled"`
}

// BackupConfigPatch represents a partial update payload for BackupConfig.
type BackupConfigPatch struct {
	Enabled   *bool `json:"enabled"`
	Hour      *int  `json:"hour"`
	KeepCount *int  `json:"keep_count"`
}

// NotifyConfigPatch represents a partial update payload for NotifyConfig.
type NotifyConfigPatch struct {
	Enabled                *bool     `json:"enabled"`
	NotifyOnSuccess        *bool     `json:"notify_on_success"`
	NotifyOnError          *bool     `json:"notify_on_error"`
	SkipEmptyRun           *bool     `json:"skip_empty_run"`
	SkipDryRun             *bool     `json:"skip_dry_run"`
	ProxyURL               *string   `json:"proxy_url"`
	TelegramEnabled        *bool     `json:"telegram_enabled"`
	TelegramBotToken       *string   `json:"telegram_bot_token"`
	TelegramChatID         *string   `json:"telegram_chat_id"`
	TelegramBaseURL        *string   `json:"telegram_base_url"`
	TelegramPollingEnabled *bool     `json:"telegram_polling_enabled"`
	TelegramAllowedChatIDs *[]string `json:"telegram_allowed_chat_ids"`
	BarkEnabled            *bool     `json:"bark_enabled"`
	BarkURL                *string   `json:"bark_url"`
	BarkKey                *string   `json:"bark_key"`
	WebhookEnabled         *bool     `json:"webhook_enabled"`
	WebhookURL             *string   `json:"webhook_url"`
	WebhookSecret          *string   `json:"webhook_secret"`
}

// EmbyConfigPatch represents a partial update payload for EmbyConfig.
type EmbyConfigPatch struct {
	Enabled              *bool          `json:"enabled"`
	BaseURL              *string        `json:"base_url"`
	APIKey               *string        `json:"api_key"`
	PathMappings         *[]PathMapping `json:"path_mappings"`
	RefreshDelaySec      *int           `json:"refresh_delay_sec"`
	VerifyDelayMin       *int           `json:"verify_delay_min"`
	WebhookDeleteEnabled *bool          `json:"webhook_delete_enabled"`
	WebhookDeleteMaxOps  *int           `json:"webhook_delete_max_ops"`
}

// DeadLinkConfigPatch represents a partial update payload for DeadLinkConfig.
type DeadLinkConfigPatch struct {
	Enabled      *bool `json:"enabled"`
	IntervalDays *int  `json:"interval_days"`
	BatchLimit   *int  `json:"batch_limit"`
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
		AdWords:             slices.Clone(defaultAdWords),
		BracketHints:        bracketHints,
		TechTokens:          slices.Clone(defaultTechTokens),
		NormalizeSimplified: true,
		BlockedSources:      []string{},
	}
}

// DefaultCategories returns the built-in default categories (jav and cn).
func DefaultCategories() []CategoryConfig {
	return []CategoryConfig{
		{
			ID:           "jav",
			Name:         "日区",
			Enabled:      true,
			Pipeline:     PipelineScrape,
			Scraper:      ScraperBuiltin,
			Color:        "sky",
			OrganizeMode: OrganizeModeMove,
			MatchRules: CategoryMatchRule{
				Builtin:  MatchBuiltinJav,
				Keywords: []string{},
			},
		},
		{
			ID:           "cn",
			Name:         "国产",
			Enabled:      true,
			Pipeline:     PipelineClean,
			Scraper:      ScraperNone,
			Color:        "rose",
			OrganizeMode: OrganizeModeMove,
			MatchRules: CategoryMatchRule{
				Builtin:  MatchBuiltinCn,
				Keywords: []string{},
			},
		},
	}
}

// CategoryPresets returns optional preset category templates users can enable with one click.
func CategoryPresets() []CategoryConfig {
	return []CategoryConfig{
		{
			ID:           "western",
			Name:         "欧美",
			Enabled:      true,
			Pipeline:     PipelineScrape,
			Scraper:      ScraperTPDB,
			DirTemplate:  "{studio}/{date} {title}",
			FileTemplate: "{studio} - {date} - {title}",
			Color:        "amber",
			OrganizeMode: OrganizeModeMove,
			MatchRules: CategoryMatchRule{
				Builtin:  MatchBuiltinWestern,
				Keywords: []string{},
			},
		},
		{
			ID:           "kr",
			Name:         "韩国",
			Enabled:      true,
			Pipeline:     PipelineClean,
			Scraper:      ScraperNone,
			Color:        "violet",
			OrganizeMode: OrganizeModeMove,
			MatchRules: CategoryMatchRule{
				Builtin:  MatchBuiltinKorean,
				Keywords: []string{"BJ", "Afreeca", "PandaTV", "韩国"},
			},
		},
		{
			ID:           "anime",
			Name:         "动漫",
			Enabled:      true,
			Pipeline:     PipelineClean,
			Scraper:      ScraperNone,
			Color:        "emerald",
			OrganizeMode: OrganizeModeMove,
			MatchRules: CategoryMatchRule{
				Builtin:  MatchBuiltinAnime,
				Keywords: []string{"里番", "动漫", "Hentai", "OVA"},
			},
		},
		{
			ID:             "jav_amateur",
			Name:           "日区素人",
			Enabled:        true,
			Pipeline:       PipelineClean,
			Scraper:        ScraperNone,
			Color:          "teal",
			CoverEnabled:   boolPtr(true),
			NfoEnabled:     boolPtr(true),
			TranslateTitle: boolPtr(true),
			OrganizeMode:   OrganizeModeMove,
			MatchRules: CategoryMatchRule{
				Builtin:  MatchBuiltinNone,
				Keywords: []string{},
			},
		},
	}
}

// DefaultConfig returns a complete AppConfig populated with defaults.
func DefaultConfig() AppConfig {
	return AppConfig{
		Backend:    BackendCD2,
		Categories: DefaultCategories(),
		Article:    ArticleConfig{Rules: []ArticleRule{}},
		TPDB: TPDBConfig{
			Enabled:    false,
			BaseURL:    "https://api.theporndb.net",
			TimeoutSec: 30,
		},
		Scraper:     DefaultScraperConfig(),
		Translator:  DefaultTranslatorConfig(),
		Artwork:     DefaultArtworkConfig(),
		Subtitle:    DefaultSubtitleConfig(),
		Replacement: DefaultReplacementConfig(),
		OpenAPI:     DefaultOpenAPIConfig(),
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
			KeepResolutionSuffix: false,
			CustomSuffixTokens:   []string{},
		},
		Engine: EngineConfig{
			DryRun:               true,
			SchedulerEnabled:     false,
			PollSeconds:          1800,
			MinVideoMB:           50,
			OpDelayMinSec:        3,
			OpDelayMaxSec:        8,
			MaxOpsPerRun:         60,
			MaxItemsPerRun:       20,
			SettleMinutes:        10,
			BlockedSourcePolicy:  BlockedPolicyReview,
			DuplicateIntercept:   true,
			CrossRunBackoff:      true,
			BackoffMaxMultiplier: 3.0,
			DiagnosticsCacheMin:  30,
			AutoOrganizeOffline:   true,
			ProtectUnknownFiles:   true,
			ExtractPasswords:      []string{},
			ExtractMaxNestedDepth: 2,
		},
		Words: DefaultWords(),
		Cover: CoverConfig{
			Enabled:             true,
			Mode:                CoverModeLocalStrm,
			PreferBundledImage:  true,
			CaptureEnabled:      true,
			CaptureLowBandwidth: true,
			CaptureOffsetSec:    10,
			CapturePercents:     []int{15, 30, 50},
			GenerateFanart:      true,
			GenerateNfo:         true,
			AntiFakeEnabled:     false,
		},
		Backup: BackupConfig{
			Enabled:   true,
			Hour:      3,
			KeepCount: 7,
		},
		Notify: NotifyConfig{
			Enabled:                false,
			NotifyOnSuccess:        true,
			NotifyOnError:          true,
			SkipEmptyRun:           true,
			SkipDryRun:             true,
			TelegramBaseURL:        "https://api.telegram.org",
			TelegramPollingEnabled: false,
			TelegramAllowedChatIDs: []string{},
			BarkURL:                "https://api.day.app",
		},
		Emby: EmbyConfig{
			Enabled:              false,
			PathMappings:         []PathMapping{},
			RefreshDelaySec:      30,
			VerifyDelayMin:       5,
			WebhookDeleteEnabled: false,
			WebhookDeleteMaxOps:  10,
		},
		DeadLink: DeadLinkConfig{
			Enabled:      false,
			IntervalDays: 7,
			BatchLimit:   50,
		},
		Strm: DefaultStrmConfig(),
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

// Clone returns a deep copy of AppConfig with independent slice and map backing arrays.
func (c AppConfig) Clone() AppConfig {
	out := c
	out.Article.Rules = slices.Clone(c.Article.Rules)
	out.Scraper = c.Scraper.clone()
	out.Translator = c.Translator.clone()
	out.Artwork = c.Artwork.clone()
	out.Subtitle = c.Subtitle.clone()
	out.Replacement = c.Replacement.clone()
	if c.Words.AdWords != nil {
		out.Words.AdWords = slices.Clone(c.Words.AdWords)
	}
	if c.Words.BracketHints != nil {
		out.Words.BracketHints = slices.Clone(c.Words.BracketHints)
	}
	if c.Words.TechTokens != nil {
		out.Words.TechTokens = slices.Clone(c.Words.TechTokens)
	}
	if c.Words.BlockedSources != nil {
		out.Words.BlockedSources = slices.Clone(c.Words.BlockedSources)
	}
	if c.Cover.CapturePercents != nil {
		out.Cover.CapturePercents = slices.Clone(c.Cover.CapturePercents)
	}
	if c.Notify.TelegramAllowedChatIDs != nil {
		out.Notify.TelegramAllowedChatIDs = slices.Clone(c.Notify.TelegramAllowedChatIDs)
	}
	if c.Emby.PathMappings != nil {
		out.Emby.PathMappings = slices.Clone(c.Emby.PathMappings)
	}
	if c.Categories != nil {
		out.Categories = cloneCategorySlice(c.Categories)
	}
	out.Strm = c.Strm.clone()
	return out
}

// RedactedCopy returns a deep copy of AppConfig with all credential/secret fields cleared.
func (c AppConfig) RedactedCopy() AppConfig {
	out := c.Clone()
	out.Cd2Token = ""
	out.Cookies115 = ""
	out.TPDB.APIKey = ""
	out.Scraper.redact()
	out.Translator.redact()
	out.Subtitle.redact()
	out.OpenAPI.WebhookSecret = ""
	out.Ai.APIKey = ""
	out.Notify.ProxyURL = stripProxyURLCredentials(out.Notify.ProxyURL)
	out.Notify.TelegramBotToken = ""
	out.Notify.BarkKey = ""
	out.Notify.WebhookSecret = ""
	out.Emby.APIKey = ""
	out.Strm.SignSecret = ""
	return out
}

// SanitizeForExport returns a deep copy of AppConfig prepared for export.
// When includeSecrets is false, all credential and signing secret fields are cleared.
func (c AppConfig) SanitizeForExport(includeSecrets bool) AppConfig {
	if includeSecrets {
		return c.Clone()
	}
	return c.RedactedCopy()
}

// ImportFromConfig merges incoming configuration into c, preserving existing persisted secrets
// when incoming secret fields are empty and clearing them when ClearSecretSentinel is passed.
func (c *AppConfig) ImportFromConfig(incoming AppConfig) {
	if c == nil {
		return
	}
	next := incoming.Clone()
	next.Cd2Token = mergeImportedSecret(next.Cd2Token, c.Cd2Token)
	next.Cookies115 = mergeImportedSecret(next.Cookies115, c.Cookies115)
	next.TPDB.APIKey = mergeImportedSecret(next.TPDB.APIKey, c.TPDB.APIKey)
	next.Translator.APIKey = mergeImportedSecret(next.Translator.APIKey, c.Translator.APIKey)
	next.Translator.CustomHeaders = MergeImportedSensitiveMap(next.Translator.CustomHeaders, c.Translator.CustomHeaders)
	next.Subtitle.GitHubToken = mergeImportedSecret(next.Subtitle.GitHubToken, c.Subtitle.GitHubToken)
	prevSubSources := make(map[string]CustomSubtitleSource, len(c.Subtitle.CustomSources))
	for _, src := range c.Subtitle.CustomSources {
		if id := strings.ToLower(strings.TrimSpace(src.ID)); id != "" {
			prevSubSources[id] = src
		}
	}
	for i := range next.Subtitle.CustomSources {
		id := strings.ToLower(strings.TrimSpace(next.Subtitle.CustomSources[i].ID))
		if prevSrc, ok := prevSubSources[id]; ok {
			next.Subtitle.CustomSources[i].Headers = MergeImportedSensitiveMap(next.Subtitle.CustomSources[i].Headers, prevSrc.Headers)
		}
	}
	next.OpenAPI.WebhookSecret = mergeImportedSecret(next.OpenAPI.WebhookSecret, c.OpenAPI.WebhookSecret)
	next.Scraper.ProxyURL = MergeImportedProxyURL(next.Scraper.ProxyURL, c.Scraper.ProxyURL)
	next.Notify.ProxyURL = MergeImportedProxyURL(next.Notify.ProxyURL, c.Notify.ProxyURL)

	for rawID, p := range next.Scraper.Providers {
		id := strings.ToUpper(strings.TrimSpace(rawID))
		if curP, ok := c.Scraper.Providers[id]; ok {
			p.APIKey = mergeImportedSecret(p.APIKey, curP.APIKey)
			p.Token = mergeImportedSecret(p.Token, curP.Token)
			p.Cookie = mergeImportedSecret(p.Cookie, curP.Cookie)
			p.Headers = MergeImportedSensitiveMap(p.Headers, curP.Headers)
			p.Extra = MergeImportedSensitiveMap(p.Extra, curP.Extra)
			next.Scraper.Providers[rawID] = p
		}
	}
	prevPlugins := make(map[string]CustomPluginConfig, len(c.Scraper.CustomPlugins))
	for _, pl := range c.Scraper.CustomPlugins {
		if id := sanitizeCategoryID(pl.ID); id != "" {
			prevPlugins[id] = pl
		}
	}
	for i := range next.Scraper.CustomPlugins {
		id := sanitizeCategoryID(next.Scraper.CustomPlugins[i].ID)
		if prevPL, ok := prevPlugins[id]; ok {
			next.Scraper.CustomPlugins[i].Headers = MergeImportedSensitiveMap(next.Scraper.CustomPlugins[i].Headers, prevPL.Headers)
		}
	}

	next.Ai.APIKey = mergeImportedSecret(next.Ai.APIKey, c.Ai.APIKey)
	next.Notify.TelegramBotToken = mergeImportedSecret(next.Notify.TelegramBotToken, c.Notify.TelegramBotToken)
	next.Notify.BarkKey = mergeImportedSecret(next.Notify.BarkKey, c.Notify.BarkKey)
	next.Notify.WebhookSecret = mergeImportedSecret(next.Notify.WebhookSecret, c.Notify.WebhookSecret)
	next.Emby.APIKey = mergeImportedSecret(next.Emby.APIKey, c.Emby.APIKey)
	next.Strm.SignSecret = mergeImportedSecret(next.Strm.SignSecret, c.Strm.SignSecret)
	next.Normalize()
	*c = next
}

// EffectiveStrmOutputRoot returns the effective local STRM output root directory,
// falling back from Strm.OutputRoot to Cover.LocalStrmRoot and then Artwork.MetadataRoot.
func (c AppConfig) EffectiveStrmOutputRoot() string {
	for _, raw := range []string{c.Strm.OutputRoot, c.Cover.LocalStrmRoot, c.Artwork.MetadataRoot} {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// UnmarshalJSON decodes AppConfig and migrates legacy v1 scraper, AI, and cover settings.
func (c *AppConfig) UnmarshalJSON(data []byte) error {
	type rawAppConfig AppConfig
	if err := json.Unmarshal(data, (*rawAppConfig)(c)); err != nil {
		return err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err == nil && len(keys) > 0 {
		has := func(k string) bool {
			raw, ok := keys[k]
			return ok && len(raw) > 0 && string(raw) != "null"
		}
		var legacy *legacyScraperImport
		if has(legacyScraperConfigKey) {
			legacy = &legacyScraperImport{}
			if err := json.Unmarshal(keys[legacyScraperConfigKey], legacy); err != nil {
				legacy = nil
			}
		}
		if has("cover") {
			var coverKeys map[string]json.RawMessage
			if err := json.Unmarshal(keys["cover"], &coverKeys); err == nil {
				hasCoverKey := func(k string) bool {
					raw, ok := coverKeys[k]
					return ok && len(raw) > 0 && string(raw) != "null"
				}
				if !hasCoverKey("capture_low_bandwidth") {
					c.Cover.CaptureLowBandwidth = !c.Cover.AntiFakeEnabled
				}
				if !hasCoverKey("capture_offset_sec") {
					c.Cover.CaptureOffsetSec = 10
				}
			}
		}
		c.migrateLegacyFromFlags(
			true,
			legacy,
			has("scraper"),
			has("translator"),
			has("tpdb"),
			has("ai"),
			has("cover"),
			has("artwork"),
		)
		c.jsonMigrated = true
	}
	return nil
}

// Normalize fills zero or invalid values with safe defaults in place.
func (c *AppConfig) Normalize() {
	c.normalize(!c.jsonMigrated)
}

func (c *AppConfig) normalize(runLegacyMigration bool) {
	c.Backend = strings.ToLower(strings.TrimSpace(c.Backend))
	if c.Backend != BackendCD2 && c.Backend != Backend115 && c.Backend != BackendLocal {
		c.Backend = BackendCD2
	}

	c.Cd2Address = strings.TrimSpace(c.Cd2Address)
	c.Cd2Token = normalizeSecretValue(c.Cd2Token)
	c.Cookies115 = normalizeSecretValue(c.Cookies115)
	c.LocalRoot = strings.TrimSpace(c.LocalRoot)
	c.MixedInbox = strings.TrimSpace(c.MixedInbox)
	c.Article.normalize()
	c.JavInbox = strings.TrimSpace(c.JavInbox)
	c.CnInbox = strings.TrimSpace(c.CnInbox)
	c.JavLibrary = strings.TrimSpace(c.JavLibrary)
	c.CnLibrary = strings.TrimSpace(c.CnLibrary)

	if runLegacyMigration {
		c.migrateLegacyFromFlags(false, nil, false, false, false, false, false, false)
	}

	c.Categories = normalizeCategories(c.Categories, c.JavInbox, c.JavLibrary, c.CnInbox, c.CnLibrary)
	syncLegacyRoutesFromCategories(c)

	c.TPDB.BaseURL = strings.TrimRight(strings.TrimSpace(c.TPDB.BaseURL), "/")
	if c.TPDB.BaseURL == "" {
		c.TPDB.BaseURL = "https://api.theporndb.net"
	}
	c.TPDB.APIKey = normalizeSecretValue(c.TPDB.APIKey)
	if c.TPDB.TimeoutSec <= 0 {
		c.TPDB.TimeoutSec = 30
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
	c.Jav.CustomSuffixTokens = normalizeCustomSuffixTokens(c.Jav.CustomSuffixTokens)

	if c.Engine.PollSeconds <= 0 {
		c.Engine.PollSeconds = 1800
	}
	if c.Engine.MinVideoMB < 0 {
		c.Engine.MinVideoMB = 50
	}
	if c.Engine.OpDelayMinSec < 0 {
		c.Engine.OpDelayMinSec = 3
	}
	if c.Engine.OpDelayMaxSec < 0 {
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
	if c.Engine.SettleMinutes < 0 {
		c.Engine.SettleMinutes = 10
	}
	c.Engine.BlockedSourcePolicy = strings.ToLower(strings.TrimSpace(c.Engine.BlockedSourcePolicy))
	switch c.Engine.BlockedSourcePolicy {
	case BlockedPolicyReview, BlockedPolicySkip:
	default:
		c.Engine.BlockedSourcePolicy = BlockedPolicyReview
	}
	if c.Engine.BackoffMaxMultiplier <= 0 || math.IsNaN(c.Engine.BackoffMaxMultiplier) {
		c.Engine.BackoffMaxMultiplier = 3.0
	} else if c.Engine.BackoffMaxMultiplier < 1.0 {
		c.Engine.BackoffMaxMultiplier = 1.0
	} else if c.Engine.BackoffMaxMultiplier > 8.0 {
		c.Engine.BackoffMaxMultiplier = 8.0
	}
	if c.Engine.DiagnosticsCacheMin < 0 {
		c.Engine.DiagnosticsCacheMin = 30
	} else if c.Engine.DiagnosticsCacheMin > 1440 {
		c.Engine.DiagnosticsCacheMin = 1440
	}
	c.Engine.ExtractTempDir = strings.TrimSpace(c.Engine.ExtractTempDir)
	if c.Engine.ExtractPasswords == nil {
		c.Engine.ExtractPasswords = []string{}
	} else {
		c.Engine.ExtractPasswords = cleanStringSlice(c.Engine.ExtractPasswords)
	}
	if c.Engine.ExtractMaxNestedDepth < 0 {
		c.Engine.ExtractMaxNestedDepth = 2
	} else if c.Engine.ExtractMaxNestedDepth > 5 {
		c.Engine.ExtractMaxNestedDepth = 5
	}

	c.Ai.BaseURL = strings.TrimRight(strings.TrimSpace(c.Ai.BaseURL), "/")
	c.Ai.APIKey = normalizeSecretValue(c.Ai.APIKey)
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
	if c.Words.BlockedSources == nil {
		c.Words.BlockedSources = []string{}
	} else {
		c.Words.BlockedSources = cleanStringSlice(c.Words.BlockedSources)
	}

	c.Cover.Mode = strings.ToLower(strings.TrimSpace(c.Cover.Mode))
	switch c.Cover.Mode {
	case CoverModeLocalStrm, CoverModeCloud, CoverModeBoth, CoverModeMetadataDir:
	default:
		c.Cover.Mode = CoverModeLocalStrm
	}
	c.Cover.LocalStrmRoot = strings.TrimSpace(c.Cover.LocalStrmRoot)
	c.Cover.Cd2HttpBaseURL = strings.TrimRight(strings.TrimSpace(c.Cover.Cd2HttpBaseURL), "/")
	c.Cover.LocalMountPrefix = strings.TrimSpace(c.Cover.LocalMountPrefix)
	c.Cover.CapturePercents = normalizePercents(c.Cover.CapturePercents)
	if c.Cover.CaptureOffsetSec <= 0 {
		c.Cover.CaptureOffsetSec = 10
	} else if c.Cover.CaptureOffsetSec > 600 {
		c.Cover.CaptureOffsetSec = 600
	}

	c.Scraper.normalize()
	c.Translator.normalize()
	c.Artwork.normalize()
	c.Subtitle.normalize()
	c.Replacement.normalize()
	c.OpenAPI.normalize()
	c.Strm.normalize()

	if c.Backup.Hour < 0 {
		c.Backup.Hour = 0
	} else if c.Backup.Hour > 23 {
		c.Backup.Hour = 23
	}
	if c.Backup.KeepCount <= 0 {
		c.Backup.KeepCount = 7
	} else if c.Backup.KeepCount > 60 {
		c.Backup.KeepCount = 60
	}

	c.Notify.ProxyURL = strings.TrimSpace(c.Notify.ProxyURL)
	c.Notify.TelegramBotToken = normalizeSecretValue(c.Notify.TelegramBotToken)
	c.Notify.TelegramChatID = strings.TrimSpace(c.Notify.TelegramChatID)
	c.Notify.TelegramBaseURL = strings.TrimRight(strings.TrimSpace(c.Notify.TelegramBaseURL), "/")
	if c.Notify.TelegramBaseURL == "" {
		c.Notify.TelegramBaseURL = "https://api.telegram.org"
	}
	if c.Notify.TelegramAllowedChatIDs == nil {
		c.Notify.TelegramAllowedChatIDs = []string{}
	} else {
		c.Notify.TelegramAllowedChatIDs = cleanStringSlice(c.Notify.TelegramAllowedChatIDs)
	}
	c.Notify.BarkURL = strings.TrimRight(strings.TrimSpace(c.Notify.BarkURL), "/")
	if c.Notify.BarkURL == "" {
		c.Notify.BarkURL = "https://api.day.app"
	}
	c.Notify.BarkKey = normalizeSecretValue(c.Notify.BarkKey)
	c.Notify.WebhookURL = strings.TrimSpace(c.Notify.WebhookURL)
	c.Notify.WebhookSecret = normalizeSecretValue(c.Notify.WebhookSecret)

	c.Emby.BaseURL = strings.TrimRight(strings.TrimSpace(c.Emby.BaseURL), "/")
	c.Emby.APIKey = normalizeSecretValue(c.Emby.APIKey)
	c.Emby.PathMappings = cleanPathMappings(c.Emby.PathMappings)
	if c.Emby.RefreshDelaySec < 0 {
		c.Emby.RefreshDelaySec = 0
	} else if c.Emby.RefreshDelaySec > 600 {
		c.Emby.RefreshDelaySec = 600
	}
	if c.Emby.VerifyDelayMin < 0 {
		c.Emby.VerifyDelayMin = 5
	} else if c.Emby.VerifyDelayMin > 120 {
		c.Emby.VerifyDelayMin = 120
	}
	if c.Emby.WebhookDeleteMaxOps <= 0 {
		c.Emby.WebhookDeleteMaxOps = 10
	} else if c.Emby.WebhookDeleteMaxOps > 100 {
		c.Emby.WebhookDeleteMaxOps = 100
	}

	if c.DeadLink.IntervalDays <= 0 {
		c.DeadLink.IntervalDays = 7
	} else if c.DeadLink.IntervalDays > 90 {
		c.DeadLink.IntervalDays = 90
	}
	if c.DeadLink.BatchLimit <= 0 {
		c.DeadLink.BatchLimit = 50
	} else if c.DeadLink.BatchLimit < 5 {
		c.DeadLink.BatchLimit = 5
	} else if c.DeadLink.BatchLimit > 500 {
		c.DeadLink.BatchLimit = 500
	}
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
	case BackendLocal:
		authReady = strings.TrimSpace(c.LocalRoot) != ""
	default:
		return false
	}
	if !authReady {
		return false
	}

	mixedReady := strings.TrimSpace(c.MixedInbox) != "" || strings.TrimSpace(c.Article.Inbox) != ""
	hasLib := false
	hasOwnRoute := false
	for _, cat := range c.EnabledCategories() {
		if strings.TrimSpace(cat.LibraryDir) == "" {
			continue
		}
		hasLib = true
		if strings.TrimSpace(cat.InboxDir) != "" {
			hasOwnRoute = true
			break
		}
	}
	return (mixedReady && hasLib) || hasOwnRoute
}

// EffectiveCategories returns a normalized slice of configured categories without mutating c,
// preserving compatibility for callers that populate legacy Jav*/Cn* fields directly.
func (c AppConfig) EffectiveCategories() []CategoryConfig {
	return normalizeCategories(c.Categories, c.JavInbox, c.JavLibrary, c.CnInbox, c.CnLibrary)
}

// EnabledCategories returns all enabled categories from EffectiveCategories.
func (c AppConfig) EnabledCategories() []CategoryConfig {
	eff := c.EffectiveCategories()
	out := make([]CategoryConfig, 0, len(eff))
	for _, cat := range eff {
		if cat.Enabled {
			out = append(out, cat)
		}
	}
	return out
}

// CategoryByID looks up a category by ID (case-insensitive) from EffectiveCategories.
func (c AppConfig) CategoryByID(id string) (CategoryConfig, bool) {
	target := strings.ToLower(strings.TrimSpace(id))
	if target == "" {
		return CategoryConfig{}, false
	}
	for _, cat := range c.EffectiveCategories() {
		if cat.ID == target {
			return cat, true
		}
	}
	return CategoryConfig{}, false
}

// CategoryLibraryDir returns the configured library directory for category id, or "".
func (c AppConfig) CategoryLibraryDir(id string) string {
	if cat, ok := c.CategoryByID(id); ok {
		return cat.LibraryDir
	}
	return ""
}

// CategoryInboxDir returns the configured inbox directory for category id, or "".
func (c AppConfig) CategoryInboxDir(id string) string {
	if cat, ok := c.CategoryByID(id); ok {
		return cat.InboxDir
	}
	return ""
}

// CategoryPipeline returns the configured pipeline for category id, or "".
func (c AppConfig) CategoryPipeline(id string) string {
	if cat, ok := c.CategoryByID(id); ok {
		return cat.Pipeline
	}
	return ""
}

// ToPublic converts AppConfig into a secret-safe PublicAppConfig for HTTP responses.
func (c AppConfig) ToPublic() PublicAppConfig {
	cloned := c.Clone()
	if cloned.Words.BlockedSources == nil {
		cloned.Words.BlockedSources = []string{}
	}
	if cloned.Notify.TelegramAllowedChatIDs == nil {
		cloned.Notify.TelegramAllowedChatIDs = []string{}
	}
	if cloned.Emby.PathMappings == nil {
		cloned.Emby.PathMappings = []PathMapping{}
	}
	effCats := cloned.EffectiveCategories()
	javInbox, javLib := cloned.JavInbox, cloned.JavLibrary
	cnInbox, cnLib := cloned.CnInbox, cloned.CnLibrary
	for _, cat := range effCats {
		if cat.ID == "jav" {
			javInbox, javLib = cat.InboxDir, cat.LibraryDir
		} else if cat.ID == "cn" {
			cnInbox, cnLib = cat.InboxDir, cat.LibraryDir
		}
	}
	return PublicAppConfig{
		Backend:          cloned.Backend,
		Cd2Address:       cloned.Cd2Address,
		Cd2TokenSet:      cloned.Cd2Token != "",
		Cd2TokenMasked:   MaskSecret(cloned.Cd2Token),
		Cookies115Set:    cloned.Cookies115 != "",
		Cookies115Masked: MaskSecret(cloned.Cookies115),
		LocalRoot:        cloned.LocalRoot,
		MixedInbox:       cloned.MixedInbox,
		Article:          cloned.Article,
		JavInbox:         javInbox,
		CnInbox:          cnInbox,
		JavLibrary:       javLib,
		CnLibrary:        cnLib,
		Categories:       effCats,
		TPDB: PublicTPDBConfig{
			Enabled:      cloned.TPDB.Enabled,
			BaseURL:      cloned.TPDB.BaseURL,
			APIKeySet:    cloned.TPDB.APIKey != "",
			APIKeyMasked: MaskSecret(cloned.TPDB.APIKey),
			TimeoutSec:   cloned.TPDB.TimeoutSec,
		},
		Scraper:     cloned.Scraper.toPublic(),
		Translator:  cloned.Translator.toPublic(),
		Artwork:     cloned.Artwork,
		Subtitle:    cloned.Subtitle.toPublic(),
		Replacement: cloned.Replacement,
		OpenAPI:     cloned.OpenAPI.toPublic(),
		Jav:         cloned.Jav,
		Engine:      cloned.Engine,
		Ai: PublicAiConfig{
			Enabled:         cloned.Ai.Enabled,
			BaseURL:         cloned.Ai.BaseURL,
			APIKeySet:       cloned.Ai.APIKey != "",
			APIKeyMasked:    MaskSecret(cloned.Ai.APIKey),
			Model:           cloned.Ai.Model,
			AssistJavNumber: cloned.Ai.AssistJavNumber,
		},
		Words:  cloned.Words,
		Cover:  cloned.Cover,
		Backup: cloned.Backup,
		Notify: PublicNotifyConfig{
			Enabled:                cloned.Notify.Enabled,
			NotifyOnSuccess:        cloned.Notify.NotifyOnSuccess,
			NotifyOnError:          cloned.Notify.NotifyOnError,
			SkipEmptyRun:           cloned.Notify.SkipEmptyRun,
			SkipDryRun:             cloned.Notify.SkipDryRun,
			ProxyURL:               maskProxyURLPassword(cloned.Notify.ProxyURL),
			TelegramEnabled:        cloned.Notify.TelegramEnabled,
			TelegramBotTokenSet:    strings.TrimSpace(cloned.Notify.TelegramBotToken) != "",
			TelegramBotTokenMasked: MaskSecret(cloned.Notify.TelegramBotToken),
			TelegramChatID:         cloned.Notify.TelegramChatID,
			TelegramBaseURL:        cloned.Notify.TelegramBaseURL,
			TelegramPollingEnabled: cloned.Notify.TelegramPollingEnabled,
			TelegramAllowedChatIDs: cloned.Notify.TelegramAllowedChatIDs,
			BarkEnabled:            cloned.Notify.BarkEnabled,
			BarkURL:                cloned.Notify.BarkURL,
			BarkKeySet:             strings.TrimSpace(cloned.Notify.BarkKey) != "",
			BarkKeyMasked:          MaskSecret(cloned.Notify.BarkKey),
			WebhookEnabled:         cloned.Notify.WebhookEnabled,
			WebhookURL:             cloned.Notify.WebhookURL,
			WebhookSecretSet:       strings.TrimSpace(cloned.Notify.WebhookSecret) != "",
			WebhookSecretMasked:    MaskSecret(cloned.Notify.WebhookSecret),
		},
		Emby: PublicEmbyConfig{
			Enabled:              cloned.Emby.Enabled,
			BaseURL:              cloned.Emby.BaseURL,
			APIKeySet:            strings.TrimSpace(cloned.Emby.APIKey) != "",
			APIKeyMasked:         MaskSecret(cloned.Emby.APIKey),
			PathMappings:         cloned.Emby.PathMappings,
			RefreshDelaySec:      cloned.Emby.RefreshDelaySec,
			VerifyDelayMin:       cloned.Emby.VerifyDelayMin,
			WebhookDeleteEnabled: cloned.Emby.WebhookDeleteEnabled,
			WebhookDeleteMaxOps:  cloned.Emby.WebhookDeleteMaxOps,
		},
		DeadLink: cloned.DeadLink,
		Strm:     cloned.Strm.toPublic(),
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
	applySecretPatch(&c.Cd2Token, patch.Cd2Token)
	applySecretPatch(&c.Cookies115, patch.Cookies115)
	if patch.LocalRoot != nil {
		c.LocalRoot = *patch.LocalRoot
	}
	if patch.MixedInbox != nil {
		c.MixedInbox = *patch.MixedInbox
	}
	if patch.Article != nil {
		c.Article = *patch.Article
		c.Article.Rules = slices.Clone(patch.Article.Rules)
	}
	if patch.Categories != nil {
		c.Categories = cloneCategorySlice(*patch.Categories)
		syncLegacyRoutesFromCategories(c)
	} else {
		if patch.JavInbox != nil {
			c.JavInbox = *patch.JavInbox
			c.setCategoryDir("jav", true, *patch.JavInbox)
		}
		if patch.CnInbox != nil {
			c.CnInbox = *patch.CnInbox
			c.setCategoryDir("cn", true, *patch.CnInbox)
		}
		if patch.JavLibrary != nil {
			c.JavLibrary = *patch.JavLibrary
			c.setCategoryDir("jav", false, *patch.JavLibrary)
		}
		if patch.CnLibrary != nil {
			c.CnLibrary = *patch.CnLibrary
			c.setCategoryDir("cn", false, *patch.CnLibrary)
		}
	}

	if patch.TPDB != nil {
		c.applyTPDBPatch(*patch.TPDB)
	}
	if patch.Scraper != nil {
		c.Scraper.applyPatch(*patch.Scraper)
	}
	if patch.Translator != nil {
		c.Translator.applyPatch(*patch.Translator)
	}
	if patch.Artwork != nil {
		c.Artwork.applyPatch(*patch.Artwork)
	}
	if patch.Subtitle != nil {
		c.Subtitle.applyPatch(*patch.Subtitle)
	}
	if patch.Replacement != nil {
		c.Replacement.applyPatch(*patch.Replacement)
	}
	if patch.OpenAPI != nil {
		c.OpenAPI.applyPatch(*patch.OpenAPI)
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
	if patch.Backup != nil {
		c.applyBackupPatch(*patch.Backup)
	}
	if patch.Notify != nil {
		c.applyNotifyPatch(*patch.Notify)
	}
	if patch.Emby != nil {
		c.applyEmbyPatch(*patch.Emby)
	}
	if patch.DeadLink != nil {
		c.applyDeadLinkPatch(*patch.DeadLink)
	}
	if patch.Strm != nil {
		c.Strm.applyPatch(*patch.Strm)
	}

	scraperPatchedTPDB := false
	var scraperTPDBPatch ProviderConfigPatch
	if patch.Scraper != nil && patch.Scraper.Providers != nil {
		for k, pp := range *patch.Scraper.Providers {
			if strings.EqualFold(strings.TrimSpace(k), "TPDB") {
				scraperPatchedTPDB = true
				scraperTPDBPatch = pp
				break
			}
		}
	}
	switch {
	case scraperPatchedTPDB && patch.TPDB != nil:
		filteredTPDB := *patch.TPDB
		if scraperTPDBPatch.Enabled != nil {
			filteredTPDB.Enabled = nil
		}
		if scraperTPDBPatch.BaseURL != nil {
			filteredTPDB.BaseURL = nil
		}
		if scraperTPDBPatch.APIKey != nil && strings.TrimSpace(*scraperTPDBPatch.APIKey) != "" {
			filteredTPDB.APIKey = nil
		}
		if scraperTPDBPatch.TimeoutSec != nil {
			filteredTPDB.TimeoutSec = nil
		}
		c.syncPatchedTPDBToScraperProvider(filteredTPDB)
		c.syncPatchedScraperProviderToTPDB(scraperTPDBPatch)
	case scraperPatchedTPDB:
		c.syncScraperProviderToTPDB()
	case patch.TPDB != nil:
		c.syncTPDBToScraperProvider()
	}

	c.normalize(false)
}

func (c *AppConfig) applyTPDBPatch(p TPDBConfigPatch) {
	if p.Enabled != nil {
		c.TPDB.Enabled = *p.Enabled
	}
	if p.BaseURL != nil {
		c.TPDB.BaseURL = *p.BaseURL
	}
	applySecretPatch(&c.TPDB.APIKey, p.APIKey)
	if p.TimeoutSec != nil {
		c.TPDB.TimeoutSec = *p.TimeoutSec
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
	if p.KeepResolutionSuffix != nil {
		c.Jav.KeepResolutionSuffix = *p.KeepResolutionSuffix
	}
	if p.CustomSuffixTokens != nil {
		c.Jav.CustomSuffixTokens = normalizeCustomSuffixTokens(*p.CustomSuffixTokens)
	}
}

func normalizeCustomSuffixTokens(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, tok := range raw {
		s := strings.TrimSpace(tok)
		s = strings.TrimLeft(s, "-_")
		s = strings.TrimSpace(s)
		if s == "" || strings.ContainsAny(s, `/\:*?"<>|`) {
			continue
		}
		key := strings.ToLower(s)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, s)
	}
	return out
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
	if p.BlockedSourcePolicy != nil {
		c.Engine.BlockedSourcePolicy = *p.BlockedSourcePolicy
	}
	if p.DuplicateIntercept != nil {
		c.Engine.DuplicateIntercept = *p.DuplicateIntercept
	}
	if p.CrossRunBackoff != nil {
		c.Engine.CrossRunBackoff = *p.CrossRunBackoff
	}
	if p.BackoffMaxMultiplier != nil {
		c.Engine.BackoffMaxMultiplier = *p.BackoffMaxMultiplier
	}
	if p.DiagnosticsCacheMin != nil {
		c.Engine.DiagnosticsCacheMin = *p.DiagnosticsCacheMin
	}
	if p.AutoOrganizeOffline != nil {
		c.Engine.AutoOrganizeOffline = *p.AutoOrganizeOffline
	}
	if p.PreviewBeforeLive != nil {
		c.Engine.PreviewBeforeLive = *p.PreviewBeforeLive
	}
	if p.ProtectUnknownFiles != nil {
		c.Engine.ProtectUnknownFiles = *p.ProtectUnknownFiles
	}
	if p.ExtractTempDir != nil {
		c.Engine.ExtractTempDir = strings.TrimSpace(*p.ExtractTempDir)
	}
	if p.ExtractPasswords != nil {
		c.Engine.ExtractPasswords = cleanStringSlice(*p.ExtractPasswords)
	}
	if p.ExtractMaxNestedDepth != nil {
		c.Engine.ExtractMaxNestedDepth = *p.ExtractMaxNestedDepth
	}
}

func (c *AppConfig) applyAiPatch(p AiConfigPatch) {
	if p.Enabled != nil {
		c.Ai.Enabled = *p.Enabled
	}
	if p.BaseURL != nil {
		c.Ai.BaseURL = *p.BaseURL
	}
	applySecretPatch(&c.Ai.APIKey, p.APIKey)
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
	if p.NormalizeSimplified != nil {
		c.Words.NormalizeSimplified = *p.NormalizeSimplified
	}
	if p.BlockedSources != nil {
		c.Words.BlockedSources = cleanStringSlice(*p.BlockedSources)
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
	if p.CaptureLowBandwidth != nil {
		c.Cover.CaptureLowBandwidth = *p.CaptureLowBandwidth
	}
	if p.CaptureOffsetSec != nil {
		c.Cover.CaptureOffsetSec = *p.CaptureOffsetSec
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
	if p.GenerateNfo != nil {
		c.Cover.GenerateNfo = *p.GenerateNfo
	}
	if p.AntiFakeEnabled != nil {
		c.Cover.AntiFakeEnabled = *p.AntiFakeEnabled
	}
}

func (c *AppConfig) applyBackupPatch(p BackupConfigPatch) {
	if p.Enabled != nil {
		c.Backup.Enabled = *p.Enabled
	}
	if p.Hour != nil {
		c.Backup.Hour = *p.Hour
	}
	if p.KeepCount != nil {
		c.Backup.KeepCount = *p.KeepCount
	}
}

func (c *AppConfig) applyNotifyPatch(p NotifyConfigPatch) {
	if p.Enabled != nil {
		c.Notify.Enabled = *p.Enabled
	}
	if p.NotifyOnSuccess != nil {
		c.Notify.NotifyOnSuccess = *p.NotifyOnSuccess
	}
	if p.NotifyOnError != nil {
		c.Notify.NotifyOnError = *p.NotifyOnError
	}
	if p.SkipEmptyRun != nil {
		c.Notify.SkipEmptyRun = *p.SkipEmptyRun
	}
	if p.SkipDryRun != nil {
		c.Notify.SkipDryRun = *p.SkipDryRun
	}
	applyProxyURLPatch(&c.Notify.ProxyURL, p.ProxyURL)
	if p.TelegramEnabled != nil {
		c.Notify.TelegramEnabled = *p.TelegramEnabled
	}
	applySecretPatch(&c.Notify.TelegramBotToken, p.TelegramBotToken)
	if p.TelegramChatID != nil {
		c.Notify.TelegramChatID = *p.TelegramChatID
	}
	if p.TelegramBaseURL != nil {
		c.Notify.TelegramBaseURL = *p.TelegramBaseURL
	}
	if p.TelegramPollingEnabled != nil {
		c.Notify.TelegramPollingEnabled = *p.TelegramPollingEnabled
	}
	if p.TelegramAllowedChatIDs != nil {
		c.Notify.TelegramAllowedChatIDs = cleanStringSlice(*p.TelegramAllowedChatIDs)
	}
	if p.BarkEnabled != nil {
		c.Notify.BarkEnabled = *p.BarkEnabled
	}
	if p.BarkURL != nil {
		c.Notify.BarkURL = *p.BarkURL
	}
	applySecretPatch(&c.Notify.BarkKey, p.BarkKey)
	if p.WebhookEnabled != nil {
		c.Notify.WebhookEnabled = *p.WebhookEnabled
	}
	if p.WebhookURL != nil {
		c.Notify.WebhookURL = *p.WebhookURL
	}
	applySecretPatch(&c.Notify.WebhookSecret, p.WebhookSecret)
}

func (c *AppConfig) applyEmbyPatch(p EmbyConfigPatch) {
	if p.Enabled != nil {
		c.Emby.Enabled = *p.Enabled
	}
	if p.BaseURL != nil {
		c.Emby.BaseURL = *p.BaseURL
	}
	applySecretPatch(&c.Emby.APIKey, p.APIKey)
	if p.PathMappings != nil {
		c.Emby.PathMappings = cleanPathMappings(*p.PathMappings)
	}
	if p.RefreshDelaySec != nil {
		c.Emby.RefreshDelaySec = *p.RefreshDelaySec
	}
	if p.VerifyDelayMin != nil {
		c.Emby.VerifyDelayMin = *p.VerifyDelayMin
	}
	if p.WebhookDeleteEnabled != nil {
		c.Emby.WebhookDeleteEnabled = *p.WebhookDeleteEnabled
	}
	if p.WebhookDeleteMaxOps != nil {
		c.Emby.WebhookDeleteMaxOps = *p.WebhookDeleteMaxOps
	}
}

func (c *AppConfig) applyDeadLinkPatch(p DeadLinkConfigPatch) {
	if p.Enabled != nil {
		c.DeadLink.Enabled = *p.Enabled
	}
	if p.IntervalDays != nil {
		c.DeadLink.IntervalDays = *p.IntervalDays
	}
	if p.BatchLimit != nil {
		c.DeadLink.BatchLimit = *p.BatchLimit
	}
}

func applySecretPatch(dst *string, src *string) {
	if dst == nil || src == nil {
		return
	}
	trimmed := strings.TrimSpace(*src)
	if trimmed == "" {
		return
	}
	if trimmed == ClearSecretSentinel {
		*dst = ""
		return
	}
	*dst = trimmed
}

func normalizeSecretValue(v string) string {
	trimmed := strings.TrimSpace(v)
	if trimmed == ClearSecretSentinel {
		return ""
	}
	return trimmed
}

func mergeImportedSecret(incoming, current string) string {
	trimmed := strings.TrimSpace(incoming)
	if trimmed == ClearSecretSentinel {
		return ""
	}
	if trimmed == "" {
		return current
	}
	return trimmed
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

func cleanPathMappings(in []PathMapping) []PathMapping {
	out := make([]PathMapping, 0, len(in))
	for _, m := range in {
		cp := strings.TrimSpace(m.CloudPrefix)
		ep := strings.TrimSpace(m.EmbyPrefix)
		if cp == "" || ep == "" {
			continue
		}
		out = append(out, PathMapping{
			CloudPrefix: cp,
			EmbyPrefix:  ep,
		})
	}
	return out
}

func boolPtr(v bool) *bool {
	return &v
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneCategorySlice(in []CategoryConfig) []CategoryConfig {
	if in == nil {
		return nil
	}
	out := make([]CategoryConfig, len(in))
	for i, cat := range in {
		out[i] = cat
		out[i].CoverEnabled = cloneBoolPtr(cat.CoverEnabled)
		out[i].NfoEnabled = cloneBoolPtr(cat.NfoEnabled)
		out[i].TranslateTitle = cloneBoolPtr(cat.TranslateTitle)
		out[i].WatermarkOverride = cloneBoolPtr(cat.WatermarkOverride)
		out[i].ExtraFanartEnabled = cloneBoolPtr(cat.ExtraFanartEnabled)
		out[i].TrailerEnabled = cloneBoolPtr(cat.TrailerEnabled)
		out[i].SubtitleEnabled = cloneBoolPtr(cat.SubtitleEnabled)
		if cat.ScraperProviders != nil {
			out[i].ScraperProviders = slices.Clone(cat.ScraperProviders)
		}
		if cat.MatchRules.Keywords != nil {
			out[i].MatchRules.Keywords = slices.Clone(cat.MatchRules.Keywords)
		} else {
			out[i].MatchRules.Keywords = []string{}
		}
	}
	return out
}

func sanitizeCategoryID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-_")
}

func normalizeCategoryColor(raw, id string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "sky", "rose", "amber", "violet", "emerald", "teal", "indigo", "slate":
		return strings.ToLower(strings.TrimSpace(raw))
	}
	switch id {
	case "jav":
		return "sky"
	case "cn":
		return "rose"
	case "western":
		return "amber"
	case "kr":
		return "violet"
	case "anime":
		return "emerald"
	case "jav_amateur":
		return "teal"
	default:
		return "slate"
	}
}

func normalizeCategoryPipeline(raw, id string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case PipelineScrape, PipelineClean, PipelineArchive:
		return strings.ToLower(strings.TrimSpace(raw))
	}
	if id == "jav" || id == "western" {
		return PipelineScrape
	}
	return PipelineClean
}

func normalizeCategoryScraper(raw, pipeline, id string) string {
	if pipeline != PipelineScrape {
		return ScraperNone
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case legacyScraperConfigKey, ScraperBuiltin:
		return ScraperBuiltin
	case ScraperTPDB:
		return ScraperTPDB
	case ScraperStashDB:
		return ScraperStashDB
	case ScraperNone:
		if id == "jav" {
			return ScraperBuiltin
		}
		if id == "western" {
			return ScraperTPDB
		}
		return ScraperNone
	default:
		if id == "jav" {
			return ScraperBuiltin
		}
		if id == "western" {
			return ScraperTPDB
		}
		return ScraperNone
	}
}

func normalizeMatchBuiltin(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case MatchBuiltinJav, MatchBuiltinCn, MatchBuiltinWestern, MatchBuiltinKorean, MatchBuiltinAnime:
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return MatchBuiltinNone
	}
}

func normalizeCategories(raw []CategoryConfig, javInbox, javLib, cnInbox, cnLib string) []CategoryConfig {
	source := raw
	if len(source) == 0 {
		source = DefaultCategories()
	}

	seen := make(map[string]struct{}, len(source))
	out := make([]CategoryConfig, 0, len(source))
	for _, cat := range source {
		id := sanitizeCategoryID(cat.ID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		name := strings.TrimSpace(cat.Name)
		if name == "" {
			switch id {
			case "jav":
				name = "日区"
			case "cn":
				name = "国产"
			default:
				name = id
			}
		}

		pipeline := normalizeCategoryPipeline(cat.Pipeline, id)
		scraper := normalizeCategoryScraper(cat.Scraper, pipeline, id)
		color := normalizeCategoryColor(cat.Color, id)

		kw := cleanStringSlice(cat.MatchRules.Keywords)
		if kw == nil {
			kw = []string{}
		}

		watchInterval := cat.WatchIntervalSec
		if watchInterval < 0 {
			watchInterval = 0
		} else if cat.WatchEnabled && watchInterval == 0 {
			watchInterval = 60
		}

		norm := CategoryConfig{
			ID:                 id,
			Name:               name,
			Enabled:            cat.Enabled,
			Pipeline:           pipeline,
			Scraper:            scraper,
			InboxDir:           strings.TrimSpace(cat.InboxDir),
			LibraryDir:         strings.TrimSpace(cat.LibraryDir),
			DirTemplate:        strings.TrimSpace(cat.DirTemplate),
			FileTemplate:       strings.TrimSpace(cat.FileTemplate),
			Color:              color,
			CoverEnabled:       cloneBoolPtr(cat.CoverEnabled),
			NfoEnabled:         cloneBoolPtr(cat.NfoEnabled),
			TranslateTitle:     cloneBoolPtr(cat.TranslateTitle),
			OrganizeMode:       normalizeOrganizeMode(cat.OrganizeMode),
			ScraperProviders:   cleanUpperStringSlice(cat.ScraperProviders),
			WatermarkOverride:  cloneBoolPtr(cat.WatermarkOverride),
			ExtraFanartEnabled: cloneBoolPtr(cat.ExtraFanartEnabled),
			TrailerEnabled:     cloneBoolPtr(cat.TrailerEnabled),
			SubtitleEnabled:    cloneBoolPtr(cat.SubtitleEnabled),
			WatchEnabled:       cat.WatchEnabled,
			WatchIntervalSec:   watchInterval,
			MatchRules: CategoryMatchRule{
				Builtin:  normalizeMatchBuiltin(cat.MatchRules.Builtin),
				Keywords: kw,
				Regex:    strings.TrimSpace(cat.MatchRules.Regex),
			},
		}
		if id == "jav" {
			if norm.InboxDir == "" && strings.TrimSpace(javInbox) != "" {
				norm.InboxDir = strings.TrimSpace(javInbox)
			}
			if norm.LibraryDir == "" && strings.TrimSpace(javLib) != "" {
				norm.LibraryDir = strings.TrimSpace(javLib)
			}
		} else if id == "cn" {
			if norm.InboxDir == "" && strings.TrimSpace(cnInbox) != "" {
				norm.InboxDir = strings.TrimSpace(cnInbox)
			}
			if norm.LibraryDir == "" && strings.TrimSpace(cnLib) != "" {
				norm.LibraryDir = strings.TrimSpace(cnLib)
			}
		}
		out = append(out, norm)
	}

	if len(out) == 0 {
		return normalizeCategories(DefaultCategories(), javInbox, javLib, cnInbox, cnLib)
	}
	return out
}

func syncLegacyRoutesFromCategories(c *AppConfig) {
	c.JavInbox = ""
	c.JavLibrary = ""
	c.CnInbox = ""
	c.CnLibrary = ""
	for _, cat := range c.Categories {
		switch sanitizeCategoryID(cat.ID) {
		case "jav":
			c.JavInbox = strings.TrimSpace(cat.InboxDir)
			c.JavLibrary = strings.TrimSpace(cat.LibraryDir)
		case "cn":
			c.CnInbox = strings.TrimSpace(cat.InboxDir)
			c.CnLibrary = strings.TrimSpace(cat.LibraryDir)
		}
	}
}

func (c *AppConfig) setCategoryDir(id string, isInbox bool, val string) {
	if len(c.Categories) == 0 {
		c.Categories = DefaultCategories()
	}
	trimmed := strings.TrimSpace(val)
	for i := range c.Categories {
		if sanitizeCategoryID(c.Categories[i].ID) == id {
			if isInbox {
				c.Categories[i].InboxDir = trimmed
			} else {
				c.Categories[i].LibraryDir = trimmed
			}
			return
		}
	}
	for _, def := range DefaultCategories() {
		if def.ID == id {
			if isInbox {
				def.InboxDir = trimmed
			} else {
				def.LibraryDir = trimmed
			}
			c.Categories = append(c.Categories, def)
			return
		}
	}
}
