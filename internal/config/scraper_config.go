package config

import (
	"maps"
	"net/url"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

const maskedProxyPasswordSentinel = "******"

const (
	// Organize modes for category output placement.
	OrganizeModeMove       = "move"
	OrganizeModeCopy       = "copy"
	OrganizeModeHardlink   = "hardlink"
	OrganizeModeSymlink    = "symlink"
	OrganizeModeInplace    = "inplace"
	OrganizeModeReorganize = "reorganize"

	// Artwork delivery modes and overwrite policies.
	ArtworkModeLocalStrm   = "local_strm"
	ArtworkModeCloud       = "cloud"
	ArtworkModeBoth        = "both"
	ArtworkModeMetadataDir = "metadata_dir"

	OverwriteFillMissing = "fill_missing"
	OverwriteReplace     = "overwrite"

	// NFO filename modes for single-work directories.
	NFOFileModeMovie = "movie"
	NFOFileModeVideo = "video"

	// Translator backends.
	TranslatorOpenAI = "openai"
	TranslatorDeepL  = "deepl"
	TranslatorDeepLX = "deeplx"
	TranslatorGoogle = "google"
	TranslatorCustom = "custom"

	// Watermark corners and styles.
	WatermarkPosTopLeft     = "top_left"
	WatermarkPosTopRight    = "top_right"
	WatermarkPosBottomLeft  = "bottom_left"
	WatermarkPosBottomRight = "bottom_right"

	WatermarkStylePill    = "pill"
	WatermarkStyleRibbon  = "ribbon"
	WatermarkStyleMinimal = "minimal"
)

var defaultScraperProviderPriority = []string{
	"JAVDB", "JAVBUS", "AVBASE", "FC2",
	"1PONDO", "CARIBBEANCOM", "HEYZO",
	"FANZA", "MGS", "TPDB", "STASHDB", "LOCAL_NFO",
}

var defaultBuiltinProviderIDs = []string{
	"JAVDB", "JAVBUS", "AVBASE", "FC2",
	"1PONDO", "CARIBBEANCOM", "HEYZO",
	"FANZA", "MGS", "TPDB", "STASHDB", "LOCAL_NFO",
}

var defaultQualityOrder = []string{"8K", "4K", "2K", "1080P", "720P", "SD"}

var defaultSubtitleOnlineProviders = []string{
	"subtitlecat", "xunlei", "github", "local_dir",
}

// ProviderConfig configures an individual metadata scraper provider.
type ProviderConfig struct {
	Enabled      bool              `json:"enabled"`
	BaseURL      string            `json:"base_url"`
	APIKey       string            `json:"api_key"`
	Token        string            `json:"token"`
	Cookie       string            `json:"cookie"`
	TimeoutSec   int               `json:"timeout_sec"`
	RateLimitRPS float64           `json:"rate_limit_rps"`
	Headers      map[string]string `json:"headers,omitempty"`
	Extra        map[string]string `json:"extra,omitempty"`
}

// PublicProviderConfig is the API-safe view of ProviderConfig with secrets masked.
type PublicProviderConfig struct {
	Enabled      bool              `json:"enabled"`
	BaseURL      string            `json:"base_url"`
	APIKeySet    bool              `json:"api_key_set"`
	APIKeyMasked string            `json:"api_key_masked"`
	TokenSet     bool              `json:"token_set"`
	TokenMasked  string            `json:"token_masked"`
	CookieSet    bool              `json:"cookie_set"`
	CookieMasked string            `json:"cookie_masked"`
	TimeoutSec   int               `json:"timeout_sec"`
	RateLimitRPS float64           `json:"rate_limit_rps"`
	Headers      map[string]string `json:"headers,omitempty"`
	Extra        map[string]string `json:"extra,omitempty"`
}

// ProviderConfigPatch represents a partial update for a single provider entry.
type ProviderConfigPatch struct {
	Enabled      *bool              `json:"enabled"`
	BaseURL      *string            `json:"base_url"`
	APIKey       *string            `json:"api_key"`
	Token        *string            `json:"token"`
	Cookie       *string            `json:"cookie"`
	TimeoutSec   *int               `json:"timeout_sec"`
	RateLimitRPS *float64           `json:"rate_limit_rps"`
	Headers      *map[string]string `json:"headers"`
	Extra        *map[string]string `json:"extra"`
}

// CustomPluginConfig defines a sandboxed custom scraper plugin (json_rule or script_rule).
type CustomPluginConfig struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Enabled        bool              `json:"enabled"`
	Kind           string            `json:"kind"` // json_rule | script_rule
	BaseURL        string            `json:"base_url"`
	URLTemplate    string            `json:"url_template"`
	AllowedDomains []string          `json:"allowed_domains"`
	TimeoutSec     int               `json:"timeout_sec"`
	MaxBytes       int64             `json:"max_bytes"`
	Headers        map[string]string `json:"headers,omitempty"`
	Rules          map[string]string `json:"rules,omitempty"`
	Script         string            `json:"script,omitempty"`
}

// ScraperConfig configures the built-in multi-source scraping engine.
type ScraperConfig struct {
	Enabled          bool                      `json:"enabled"`
	TimeoutSec       int                       `json:"timeout_sec"`
	ProxyURL         string                    `json:"proxy_url"`
	UserAgent        string                    `json:"user_agent"`
	OnScrapeFail     string                    `json:"on_scrape_fail"`
	CacheTTLHours    int                       `json:"cache_ttl_hours"`
	MaxConcurrency   int                       `json:"max_concurrency"`
	CooldownSec      int                       `json:"cooldown_sec"`
	ProviderPriority []string                  `json:"provider_priority"`
	FieldPriorities  map[string][]string       `json:"field_priorities"`
	Providers        map[string]ProviderConfig `json:"providers"`
	CustomPlugins    []CustomPluginConfig      `json:"custom_plugins"`
	ActorAliasMap    map[string]string         `json:"actor_alias_map"`
	ActorBlacklist   []string                  `json:"actor_blacklist"`
	TagAliasMap      map[string]string         `json:"tag_alias_map"`
	TagBlacklist     []string                  `json:"tag_blacklist"`
}

// PublicScraperConfig is the API-safe view of ScraperConfig.
type PublicScraperConfig struct {
	Enabled          bool                            `json:"enabled"`
	TimeoutSec       int                             `json:"timeout_sec"`
	ProxyURL         string                          `json:"proxy_url"`
	UserAgent        string                          `json:"user_agent"`
	OnScrapeFail     string                          `json:"on_scrape_fail"`
	CacheTTLHours    int                             `json:"cache_ttl_hours"`
	MaxConcurrency   int                             `json:"max_concurrency"`
	CooldownSec      int                             `json:"cooldown_sec"`
	ProviderPriority []string                        `json:"provider_priority"`
	FieldPriorities  map[string][]string             `json:"field_priorities"`
	Providers        map[string]PublicProviderConfig `json:"providers"`
	CustomPlugins    []CustomPluginConfig            `json:"custom_plugins"`
	ActorAliasMap    map[string]string               `json:"actor_alias_map"`
	ActorBlacklist   []string                        `json:"actor_blacklist"`
	TagAliasMap      map[string]string               `json:"tag_alias_map"`
	TagBlacklist     []string                        `json:"tag_blacklist"`
}

// ScraperConfigPatch represents a partial update payload for ScraperConfig.
type ScraperConfigPatch struct {
	Enabled          *bool                           `json:"enabled"`
	TimeoutSec       *int                            `json:"timeout_sec"`
	ProxyURL         *string                         `json:"proxy_url"`
	UserAgent        *string                         `json:"user_agent"`
	OnScrapeFail     *string                         `json:"on_scrape_fail"`
	CacheTTLHours    *int                            `json:"cache_ttl_hours"`
	MaxConcurrency   *int                            `json:"max_concurrency"`
	CooldownSec      *int                            `json:"cooldown_sec"`
	ProviderPriority *[]string                       `json:"provider_priority"`
	FieldPriorities  *map[string][]string            `json:"field_priorities"`
	Providers        *map[string]ProviderConfigPatch `json:"providers"`
	CustomPlugins    *[]CustomPluginConfig           `json:"custom_plugins"`
	ActorAliasMap    *map[string]string              `json:"actor_alias_map"`
	ActorBlacklist   *[]string                       `json:"actor_blacklist"`
	TagAliasMap      *map[string]string              `json:"tag_alias_map"`
	TagBlacklist     *[]string                       `json:"tag_blacklist"`
}

// TranslatorConfig configures metadata title and summary translation.
type TranslatorConfig struct {
	Enabled            bool              `json:"enabled"`
	Provider           string            `json:"provider"` // openai | deepl | deeplx | google | custom
	BaseURL            string            `json:"base_url"`
	APIKey             string            `json:"api_key"`
	Model              string            `json:"model"`
	TargetLang         string            `json:"target_lang"`
	TranslateTitle     bool              `json:"translate_title"`
	TranslateSummary   bool              `json:"translate_summary"`
	TimeoutSec         int               `json:"timeout_sec"`
	PreserveActors     bool              `json:"preserve_actors"`
	Glossary           map[string]string `json:"glossary"`
	CustomMethod       string            `json:"custom_method"`
	CustomHeaders      map[string]string `json:"custom_headers"`
	CustomBodyTemplate string            `json:"custom_body_template"`
	CustomResponsePath string            `json:"custom_response_path"`
}

// PublicTranslatorConfig is the API-safe view of TranslatorConfig with APIKey and sensitive CustomHeaders masked.
type PublicTranslatorConfig struct {
	Enabled            bool              `json:"enabled"`
	Provider           string            `json:"provider"`
	BaseURL            string            `json:"base_url"`
	APIKeySet          bool              `json:"api_key_set"`
	APIKeyMasked       string            `json:"api_key_masked"`
	Model              string            `json:"model"`
	TargetLang         string            `json:"target_lang"`
	TranslateTitle     bool              `json:"translate_title"`
	TranslateSummary   bool              `json:"translate_summary"`
	TimeoutSec         int               `json:"timeout_sec"`
	PreserveActors     bool              `json:"preserve_actors"`
	Glossary           map[string]string `json:"glossary"`
	CustomMethod       string            `json:"custom_method"`
	CustomHeaders      map[string]string `json:"custom_headers"`
	CustomBodyTemplate string            `json:"custom_body_template"`
	CustomResponsePath string            `json:"custom_response_path"`
}

// TranslatorConfigPatch represents a partial update payload for TranslatorConfig.
type TranslatorConfigPatch struct {
	Enabled            *bool              `json:"enabled"`
	Provider           *string            `json:"provider"`
	BaseURL            *string            `json:"base_url"`
	APIKey             *string            `json:"api_key"`
	Model              *string            `json:"model"`
	TargetLang         *string            `json:"target_lang"`
	TranslateTitle     *bool              `json:"translate_title"`
	TranslateSummary   *bool              `json:"translate_summary"`
	TimeoutSec         *int               `json:"timeout_sec"`
	PreserveActors     *bool              `json:"preserve_actors"`
	Glossary           *map[string]string `json:"glossary"`
	CustomMethod       *string            `json:"custom_method"`
	CustomHeaders      *map[string]string `json:"custom_headers"`
	CustomBodyTemplate *string            `json:"custom_body_template"`
	CustomResponsePath *string            `json:"custom_response_path"`
}

// CustomWatermarkRule defines a user-configurable keyword-triggered poster watermark badge.
type CustomWatermarkRule struct {
	Label    string   `json:"label"`
	Keywords []string `json:"keywords"`
	Color    string   `json:"color,omitempty"`
	Enabled  bool     `json:"enabled"`
}

// DefaultCustomWatermarkRules returns editable built-in custom watermark rules (e.g. LTX).
func DefaultCustomWatermarkRules() []CustomWatermarkRule {
	return []CustomWatermarkRule{
		{
			Label:    "LTX",
			Keywords: []string{"LTX"},
			Color:    "#10B981",
			Enabled:  true,
		},
	}
}

// ArtworkConfig configures poster/thumb/fanart/extrafanart/trailer/NFO and badge watermarks.
type ArtworkConfig struct {
	Enabled              bool                  `json:"enabled"`
	Mode                 string                `json:"mode"` // local_strm | cloud | both | metadata_dir
	MetadataRoot         string                `json:"metadata_root"`
	OverwritePolicy      string                `json:"overwrite_policy"` // fill_missing | overwrite
	DownloadPoster       bool                  `json:"download_poster"`
	DownloadThumb        bool                  `json:"download_thumb"`
	DownloadFanart       bool                  `json:"download_fanart"`
	DownloadExtrafanart  bool                  `json:"download_extrafanart"`
	MaxExtrafanart       int                   `json:"max_extrafanart"`
	DownloadTrailer      bool                  `json:"download_trailer"`
	PreferHDPoster       bool                  `json:"prefer_hd_poster"`
	SmartFaceCrop        bool                  `json:"smart_face_crop"`
	GenerateNFO          bool                  `json:"generate_nfo"`
	NFOFileMode          string                `json:"nfo_file_mode"` // movie | video
	WatermarkEnabled     bool                  `json:"watermark_enabled"`
	WatermarkPosition    string                `json:"watermark_position"`
	WatermarkStyle       string                `json:"watermark_style"`
	WatermarkBadges      []string              `json:"watermark_badges"`
	WatermarkCustomRules []CustomWatermarkRule `json:"watermark_custom_rules"`
}

// PublicArtworkConfig aliases ArtworkConfig (no secret fields).
type PublicArtworkConfig = ArtworkConfig

// ArtworkConfigPatch represents a partial update payload for ArtworkConfig.
type ArtworkConfigPatch struct {
	Enabled              *bool                  `json:"enabled"`
	Mode                 *string                `json:"mode"`
	MetadataRoot         *string                `json:"metadata_root"`
	OverwritePolicy      *string                `json:"overwrite_policy"`
	DownloadPoster       *bool                  `json:"download_poster"`
	DownloadThumb        *bool                  `json:"download_thumb"`
	DownloadFanart       *bool                  `json:"download_fanart"`
	DownloadExtrafanart  *bool                  `json:"download_extrafanart"`
	MaxExtrafanart       *int                   `json:"max_extrafanart"`
	DownloadTrailer      *bool                  `json:"download_trailer"`
	PreferHDPoster       *bool                  `json:"prefer_hd_poster"`
	SmartFaceCrop        *bool                  `json:"smart_face_crop"`
	GenerateNFO          *bool                  `json:"generate_nfo"`
	NFOFileMode          *string                `json:"nfo_file_mode"`
	WatermarkEnabled     *bool                  `json:"watermark_enabled"`
	WatermarkPosition    *string                `json:"watermark_position"`
	WatermarkStyle       *string                `json:"watermark_style"`
	WatermarkBadges      *[]string              `json:"watermark_badges"`
	WatermarkCustomRules *[]CustomWatermarkRule `json:"watermark_custom_rules"`
}

// CustomSubtitleSource defines a user-configurable JSON/direct-link subtitle source.
type CustomSubtitleSource struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Enabled     bool              `json:"enabled"`
	URLTemplate string            `json:"url_template"`
	ListPath    string            `json:"list_path,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	FieldID     string            `json:"field_id,omitempty"`
	FieldTitle  string            `json:"field_title,omitempty"`
	FieldLang   string            `json:"field_lang,omitempty"`
	FieldFile   string            `json:"field_filename,omitempty"`
	FieldURL    string            `json:"field_url,omitempty"`
	FieldDL     string            `json:"field_downloads,omitempty"`
}

// SubtitleConfig configures local subtitle pairing and online subtitle backfill.
type SubtitleConfig struct {
	Enabled            bool                   `json:"enabled"`
	MatchLocal         bool                   `json:"match_local"`
	OnlineEnabled      bool                   `json:"online_enabled"`
	OnlineProviders    []string               `json:"online_providers"`
	GitHubToken        string                 `json:"github_token"`
	GitHubRepos        []string               `json:"github_repos"`
	GitHubRawBaseURL   string                 `json:"github_raw_base_url"`
	LocalDirs          []string               `json:"local_dirs"`
	SubtitleCatBaseURL string                 `json:"subtitlecat_base_url"`
	XunleiBaseURL      string                 `json:"xunlei_base_url"`
	CustomSources      []CustomSubtitleSource `json:"custom_sources"`
	PreferredLangs     []string               `json:"preferred_langs"`
	AutoBackfill       bool                   `json:"auto_backfill"`
	AutoTranslate      bool                   `json:"auto_translate"`
	TranslateMode      string                 `json:"translate_mode"`
	SkipHardcodedSub   bool                   `json:"skip_hardcoded_sub"`
}

// PublicSubtitleConfig is the API-safe view of SubtitleConfig with secrets masked.
type PublicSubtitleConfig struct {
	Enabled            bool                   `json:"enabled"`
	MatchLocal         bool                   `json:"match_local"`
	OnlineEnabled      bool                   `json:"online_enabled"`
	OnlineProviders    []string               `json:"online_providers"`
	GitHubTokenSet     bool                   `json:"github_token_set"`
	GitHubTokenMasked  string                 `json:"github_token_masked"`
	GitHubRepos        []string               `json:"github_repos"`
	GitHubRawBaseURL   string                 `json:"github_raw_base_url"`
	LocalDirs          []string               `json:"local_dirs"`
	SubtitleCatBaseURL string                 `json:"subtitlecat_base_url"`
	XunleiBaseURL      string                 `json:"xunlei_base_url"`
	CustomSources      []CustomSubtitleSource `json:"custom_sources"`
	PreferredLangs     []string               `json:"preferred_langs"`
	AutoBackfill       bool                   `json:"auto_backfill"`
	AutoTranslate      bool                   `json:"auto_translate"`
	TranslateMode      string                 `json:"translate_mode"`
	SkipHardcodedSub   bool                   `json:"skip_hardcoded_sub"`
}

// SubtitleConfigPatch represents a partial update payload for SubtitleConfig.
type SubtitleConfigPatch struct {
	Enabled            *bool                   `json:"enabled"`
	MatchLocal         *bool                   `json:"match_local"`
	OnlineEnabled      *bool                   `json:"online_enabled"`
	OnlineProviders    *[]string               `json:"online_providers"`
	GitHubToken        *string                 `json:"github_token"`
	GitHubRepos        *[]string               `json:"github_repos"`
	GitHubRawBaseURL   *string                 `json:"github_raw_base_url"`
	LocalDirs          *[]string               `json:"local_dirs"`
	SubtitleCatBaseURL *string                 `json:"subtitlecat_base_url"`
	XunleiBaseURL      *string                 `json:"xunlei_base_url"`
	CustomSources      *[]CustomSubtitleSource `json:"custom_sources"`
	PreferredLangs     *[]string               `json:"preferred_langs"`
	AutoBackfill       *bool                   `json:"auto_backfill"`
	AutoTranslate      *bool                   `json:"auto_translate"`
	TranslateMode      *string                 `json:"translate_mode"`
	SkipHardcodedSub   *bool                   `json:"skip_hardcoded_sub"`
}

// ReplacementConfig configures media upgrade/replacement and recycle retention rules.
type ReplacementConfig struct {
	Enabled          bool     `json:"enabled"`
	AutoReplace      bool     `json:"auto_replace"`
	PreferSubtitle   bool     `json:"prefer_subtitle"`
	QualityOrder     []string `json:"quality_order"`
	MinSizeGainPct   int      `json:"min_size_gain_pct"`
	RecycleDir       string   `json:"recycle_dir"`
	RetentionDays    int      `json:"retention_days"`
	WhitelistNumbers []string `json:"whitelist_numbers"`
	LinkStrmOriginal bool     `json:"link_strm_original"`
}

// PublicReplacementConfig aliases ReplacementConfig (no secret fields).
type PublicReplacementConfig = ReplacementConfig

// ReplacementConfigPatch represents a partial update payload for ReplacementConfig.
type ReplacementConfigPatch struct {
	Enabled          *bool     `json:"enabled"`
	AutoReplace      *bool     `json:"auto_replace"`
	PreferSubtitle   *bool     `json:"prefer_subtitle"`
	QualityOrder     *[]string `json:"quality_order"`
	MinSizeGainPct   *int      `json:"min_size_gain_pct"`
	RecycleDir       *string   `json:"recycle_dir"`
	RetentionDays    *int      `json:"retention_days"`
	WhitelistNumbers *[]string `json:"whitelist_numbers"`
	LinkStrmOriginal *bool     `json:"link_strm_original"`
}

// OpenAPIConfig configures external OpenAPI access, rate limiting, and webhook callbacks.
type OpenAPIConfig struct {
	Enabled             bool   `json:"enabled"`
	DefaultRateLimitRPM int    `json:"default_rate_limit_rpm"`
	AllowOrganizeSubmit bool   `json:"allow_organize_submit"`
	WebhookURL          string `json:"webhook_url"`
	WebhookSecret       string `json:"webhook_secret"`
}

// OpenAPIValidScopes lists the canonical permission scopes supported by KuraKeep OpenAPI keys.
var OpenAPIValidScopes = []string{"metadata", "organize", "actors", "strm"}

// PublicOpenAPIConfig is the API-safe view of OpenAPIConfig with WebhookSecret masked.
type PublicOpenAPIConfig struct {
	Enabled             bool   `json:"enabled"`
	DefaultRateLimitRPM int    `json:"default_rate_limit_rpm"`
	AllowOrganizeSubmit bool   `json:"allow_organize_submit"`
	WebhookURL          string `json:"webhook_url"`
	WebhookSecretSet    bool   `json:"webhook_secret_set"`
	WebhookSecretMasked string `json:"webhook_secret_masked"`
}

// OpenAPIConfigPatch represents a partial update payload for OpenAPIConfig.
type OpenAPIConfigPatch struct {
	Enabled             *bool   `json:"enabled"`
	DefaultRateLimitRPM *int    `json:"default_rate_limit_rpm"`
	AllowOrganizeSubmit *bool   `json:"allow_organize_submit"`
	WebhookURL          *string `json:"webhook_url"`
	WebhookSecret       *string `json:"webhook_secret"`
}

// DefaultBuiltinProviders returns default configs for all 12 built-in providers.
func DefaultBuiltinProviders() map[string]ProviderConfig {
	return map[string]ProviderConfig{
		"JAVDB":        {Enabled: true, BaseURL: "https://javdb.com", TimeoutSec: 25},
		"JAVBUS":       {Enabled: true, BaseURL: "https://www.javbus.com", TimeoutSec: 25},
		"AVBASE":       {Enabled: true, BaseURL: "https://www.avbase.net", TimeoutSec: 25},
		"FC2":          {Enabled: true, BaseURL: "https://adult.contents.fc2.com", TimeoutSec: 25},
		"1PONDO":       {Enabled: true, BaseURL: "https://www.1pondo.tv", TimeoutSec: 25},
		"CARIBBEANCOM": {Enabled: true, BaseURL: "https://www.caribbeancom.com", TimeoutSec: 25},
		"HEYZO":        {Enabled: true, BaseURL: "https://www.heyzo.com", TimeoutSec: 25},
		"FANZA":        {Enabled: false, BaseURL: "https://www.dmm.co.jp", TimeoutSec: 25},
		"MGS":          {Enabled: false, BaseURL: "https://www.mgstage.com", TimeoutSec: 25},
		"TPDB":         {Enabled: false, BaseURL: "https://api.theporndb.net", TimeoutSec: 30},
		"STASHDB":      {Enabled: false, BaseURL: "https://stashdb.org", TimeoutSec: 30},
		"LOCAL_NFO":    {Enabled: true, TimeoutSec: 5},
	}
}

// DefaultScraperConfig returns the default scraper configuration.
func DefaultScraperConfig() ScraperConfig {
	return ScraperConfig{
		Enabled:          true,
		TimeoutSec:       30,
		OnScrapeFail:     OnScrapeFailReview,
		CacheTTLHours:    72,
		MaxConcurrency:   4,
		CooldownSec:      60,
		ProviderPriority: slices.Clone(defaultScraperProviderPriority),
		FieldPriorities:  map[string][]string{},
		Providers:        DefaultBuiltinProviders(),
		CustomPlugins:    []CustomPluginConfig{},
		ActorAliasMap:    map[string]string{},
		ActorBlacklist:   []string{},
		TagAliasMap:      map[string]string{},
		TagBlacklist:     []string{},
	}
}

// DefaultTranslatorConfig returns the default TranslatorConfig.
func DefaultTranslatorConfig() TranslatorConfig {
	return TranslatorConfig{
		Enabled:          false,
		Provider:         TranslatorGoogle,
		TargetLang:       "zh-CN",
		TranslateTitle:   true,
		TranslateSummary: true,
		TimeoutSec:       20,
		PreserveActors:   true,
		Glossary:         map[string]string{},
		CustomHeaders:    map[string]string{},
	}
}

// DefaultArtworkConfig returns the default ArtworkConfig.
func DefaultArtworkConfig() ArtworkConfig {
	return ArtworkConfig{
		Enabled:             true,
		Mode:                ArtworkModeLocalStrm,
		OverwritePolicy:     OverwriteFillMissing,
		DownloadPoster:      true,
		DownloadThumb:       true,
		DownloadFanart:      true,
		DownloadExtrafanart: false,
		MaxExtrafanart:      6,
		DownloadTrailer:     false,
		PreferHDPoster:       true,
		SmartFaceCrop:        true,
		GenerateNFO:          true,
		NFOFileMode:          NFOFileModeMovie,
		WatermarkEnabled:     false,
		WatermarkPosition:    WatermarkPosTopRight,
		WatermarkStyle:       WatermarkStylePill,
		WatermarkBadges:      []string{"4K", "HDR", "VR", "SUB", "UC"},
		WatermarkCustomRules: DefaultCustomWatermarkRules(),
	}
}

// DefaultSubtitleConfig returns the default SubtitleConfig.
func DefaultSubtitleConfig() SubtitleConfig {
	return SubtitleConfig{
		Enabled:          true,
		MatchLocal:       true,
		OnlineEnabled:    true,
		OnlineProviders:  slices.Clone(defaultSubtitleOnlineProviders),
		GitHubRepos:      []string{},
		LocalDirs:        []string{},
		CustomSources:    []CustomSubtitleSource{},
		PreferredLangs:   []string{"zh-Hans", "zh-Hant", "zh", "en"},
		AutoBackfill:     true,
		AutoTranslate:    false,
		TranslateMode:    "zh-Hans",
		SkipHardcodedSub: true,
	}
}

// DefaultReplacementConfig returns the default ReplacementConfig.
func DefaultReplacementConfig() ReplacementConfig {
	return ReplacementConfig{
		Enabled:          true,
		AutoReplace:      false,
		PreferSubtitle:   true,
		QualityOrder:     slices.Clone(defaultQualityOrder),
		MinSizeGainPct:   20,
		RecycleDir:       ".kurakeep_recycle",
		RetentionDays:    30,
		WhitelistNumbers: []string{},
		LinkStrmOriginal: true,
	}
}

// DefaultOpenAPIConfig returns the default OpenAPIConfig.
func DefaultOpenAPIConfig() OpenAPIConfig {
	return OpenAPIConfig{
		Enabled:             false,
		DefaultRateLimitRPM: 60,
		AllowOrganizeSubmit: false,
	}
}

func (p ProviderConfig) clone() ProviderConfig {
	out := p
	if p.Headers != nil {
		out.Headers = maps.Clone(p.Headers)
	}
	if p.Extra != nil {
		out.Extra = maps.Clone(p.Extra)
	}
	return out
}

func (s ScraperConfig) clone() ScraperConfig {
	out := s
	if s.ProviderPriority != nil {
		out.ProviderPriority = slices.Clone(s.ProviderPriority)
	}
	if s.FieldPriorities != nil {
		out.FieldPriorities = make(map[string][]string, len(s.FieldPriorities))
		for k, v := range s.FieldPriorities {
			out.FieldPriorities[k] = slices.Clone(v)
		}
	}
	if s.Providers != nil {
		out.Providers = make(map[string]ProviderConfig, len(s.Providers))
		for k, v := range s.Providers {
			out.Providers[k] = v.clone()
		}
	}
	if s.CustomPlugins != nil {
		out.CustomPlugins = make([]CustomPluginConfig, len(s.CustomPlugins))
		for i, pl := range s.CustomPlugins {
			cp := pl
			cp.AllowedDomains = slices.Clone(pl.AllowedDomains)
			if pl.Headers != nil {
				cp.Headers = maps.Clone(pl.Headers)
			}
			if pl.Rules != nil {
				cp.Rules = maps.Clone(pl.Rules)
			}
			out.CustomPlugins[i] = cp
		}
	}
	if s.ActorAliasMap != nil {
		out.ActorAliasMap = maps.Clone(s.ActorAliasMap)
	}
	if s.ActorBlacklist != nil {
		out.ActorBlacklist = slices.Clone(s.ActorBlacklist)
	}
	if s.TagAliasMap != nil {
		out.TagAliasMap = maps.Clone(s.TagAliasMap)
	}
	if s.TagBlacklist != nil {
		out.TagBlacklist = slices.Clone(s.TagBlacklist)
	}
	return out
}

func (s *ScraperConfig) redact() {
	s.ProxyURL = stripProxyURLCredentials(s.ProxyURL)
	for k, p := range s.Providers {
		p.APIKey = ""
		p.Token = ""
		p.Cookie = ""
		p.Headers = redactSensitiveMap(p.Headers)
		p.Extra = redactSensitiveMap(p.Extra)
		s.Providers[k] = p
	}
	for i := range s.CustomPlugins {
		s.CustomPlugins[i].Headers = redactSensitiveMap(s.CustomPlugins[i].Headers)
	}
}

func (s ScraperConfig) toPublic() PublicScraperConfig {
	pubProviders := make(map[string]PublicProviderConfig, len(s.Providers))
	for k, p := range s.Providers {
		pubProviders[k] = PublicProviderConfig{
			Enabled:      p.Enabled,
			BaseURL:      p.BaseURL,
			APIKeySet:    strings.TrimSpace(p.APIKey) != "",
			APIKeyMasked: MaskSecret(p.APIKey),
			TokenSet:     strings.TrimSpace(p.Token) != "",
			TokenMasked:  MaskSecret(p.Token),
			CookieSet:    strings.TrimSpace(p.Cookie) != "",
			CookieMasked: MaskSecret(p.Cookie),
			TimeoutSec:   p.TimeoutSec,
			RateLimitRPS: p.RateLimitRPS,
			Headers:      maskSensitiveMap(p.Headers),
			Extra:        maskSensitiveMap(p.Extra),
		}
	}
	pubPlugins := nonNilCustomPlugins(s.CustomPlugins)
	for i := range pubPlugins {
		pubPlugins[i].Headers = maskSensitiveMap(pubPlugins[i].Headers)
	}
	return PublicScraperConfig{
		Enabled:          s.Enabled,
		TimeoutSec:       s.TimeoutSec,
		ProxyURL:         maskProxyURLPassword(s.ProxyURL),
		UserAgent:        s.UserAgent,
		OnScrapeFail:     s.OnScrapeFail,
		CacheTTLHours:    s.CacheTTLHours,
		MaxConcurrency:   s.MaxConcurrency,
		CooldownSec:      s.CooldownSec,
		ProviderPriority: nonNilStringSlice(s.ProviderPriority),
		FieldPriorities:  nonNilStringSliceMap(s.FieldPriorities),
		Providers:        pubProviders,
		CustomPlugins:    pubPlugins,
		ActorAliasMap:    nonNilStringMap(s.ActorAliasMap),
		ActorBlacklist:   nonNilStringSlice(s.ActorBlacklist),
		TagAliasMap:      nonNilStringMap(s.TagAliasMap),
		TagBlacklist:     nonNilStringSlice(s.TagBlacklist),
	}
}

func (s *ScraperConfig) normalize() {
	if s.TimeoutSec <= 0 {
		s.TimeoutSec = 30
	} else if s.TimeoutSec > 180 {
		s.TimeoutSec = 180
	}
	s.ProxyURL = strings.TrimSpace(s.ProxyURL)
	s.UserAgent = strings.TrimSpace(s.UserAgent)

	s.OnScrapeFail = strings.ToLower(strings.TrimSpace(s.OnScrapeFail))
	switch s.OnScrapeFail {
	case OnScrapeFailReview, OnScrapeFailFallbackNumber, OnScrapeFailSkip:
	default:
		s.OnScrapeFail = OnScrapeFailReview
	}

	if s.CacheTTLHours < 0 {
		s.CacheTTLHours = 72
	} else if s.CacheTTLHours > 24*30 {
		s.CacheTTLHours = 24 * 30
	}
	if s.MaxConcurrency <= 0 {
		s.MaxConcurrency = 4
	} else if s.MaxConcurrency > 32 {
		s.MaxConcurrency = 32
	}
	if s.CooldownSec < 0 {
		s.CooldownSec = 60
	} else if s.CooldownSec > 3600 {
		s.CooldownSec = 3600
	}

	s.ProviderPriority = cleanUpperStringSlice(s.ProviderPriority)
	if len(s.ProviderPriority) == 0 {
		s.ProviderPriority = slices.Clone(defaultScraperProviderPriority)
	}

	if s.FieldPriorities == nil {
		s.FieldPriorities = map[string][]string{}
	} else {
		cleaned := make(map[string][]string, len(s.FieldPriorities))
		for field, list := range s.FieldPriorities {
			k := strings.ToLower(strings.TrimSpace(field))
			if k == "" {
				continue
			}
			cleaned[k] = cleanUpperStringSlice(list)
		}
		s.FieldPriorities = cleaned
	}

	defaults := DefaultBuiltinProviders()
	normalizedProviders := make(map[string]ProviderConfig, len(defaults)+len(s.Providers))
	for id, def := range defaults {
		normalizedProviders[id] = def
	}
	for rawID, p := range s.Providers {
		id := strings.ToUpper(strings.TrimSpace(rawID))
		if id == "" {
			continue
		}
		def := defaults[id]
		p.BaseURL = strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
		if p.BaseURL == "" {
			p.BaseURL = def.BaseURL
		}
		p.APIKey = normalizeSecretValue(p.APIKey)
		p.Token = normalizeSecretValue(p.Token)
		p.Cookie = normalizeSecretValue(p.Cookie)
		if p.TimeoutSec <= 0 {
			if def.TimeoutSec > 0 {
				p.TimeoutSec = def.TimeoutSec
			} else {
				p.TimeoutSec = s.TimeoutSec
			}
		}
		if p.RateLimitRPS < 0 {
			p.RateLimitRPS = 0
		}
		p.Headers = cleanStringMap(p.Headers)
		p.Extra = cleanStringMap(p.Extra)
		normalizedProviders[id] = p
	}
	s.Providers = normalizedProviders

	if s.CustomPlugins == nil {
		s.CustomPlugins = []CustomPluginConfig{}
	} else {
		seen := make(map[string]struct{}, len(s.CustomPlugins))
		plugins := make([]CustomPluginConfig, 0, len(s.CustomPlugins))
		for _, pl := range s.CustomPlugins {
			pl.ID = sanitizeCategoryID(pl.ID)
			if pl.ID == "" {
				continue
			}
			if _, dup := seen[pl.ID]; dup {
				continue
			}
			seen[pl.ID] = struct{}{}
			pl.Name = strings.TrimSpace(pl.Name)
			if pl.Name == "" {
				pl.Name = pl.ID
			}
			pl.Kind = strings.ToLower(strings.TrimSpace(pl.Kind))
			if pl.Kind != "json_rule" && pl.Kind != "script_rule" {
				pl.Kind = "json_rule"
			}
			pl.BaseURL = strings.TrimRight(strings.TrimSpace(pl.BaseURL), "/")
			pl.URLTemplate = strings.TrimSpace(pl.URLTemplate)
			pl.AllowedDomains = cleanStringSlice(pl.AllowedDomains)
			if pl.AllowedDomains == nil {
				pl.AllowedDomains = []string{}
			}
			if pl.TimeoutSec <= 0 {
				pl.TimeoutSec = 15
			}
			if pl.MaxBytes <= 0 {
				pl.MaxBytes = 2 << 20
			}
			pl.Headers = cleanStringMap(pl.Headers)
			pl.Rules = cleanStringMap(pl.Rules)
			plugins = append(plugins, pl)
		}
		s.CustomPlugins = plugins
	}

	s.ActorAliasMap = cleanStringMapNonNil(s.ActorAliasMap)
	if s.ActorBlacklist == nil {
		s.ActorBlacklist = []string{}
	} else {
		s.ActorBlacklist = cleanStringSlice(s.ActorBlacklist)
	}
	s.TagAliasMap = cleanStringMapNonNil(s.TagAliasMap)
	if s.TagBlacklist == nil {
		s.TagBlacklist = []string{}
	} else {
		s.TagBlacklist = cleanStringSlice(s.TagBlacklist)
	}
}

func (s *ScraperConfig) applyPatch(p ScraperConfigPatch) {
	if p.Enabled != nil {
		s.Enabled = *p.Enabled
	}
	if p.TimeoutSec != nil {
		s.TimeoutSec = *p.TimeoutSec
	}
	applyProxyURLPatch(&s.ProxyURL, p.ProxyURL)
	if p.UserAgent != nil {
		s.UserAgent = *p.UserAgent
	}
	if p.OnScrapeFail != nil {
		s.OnScrapeFail = *p.OnScrapeFail
	}
	if p.CacheTTLHours != nil {
		s.CacheTTLHours = *p.CacheTTLHours
	}
	if p.MaxConcurrency != nil {
		s.MaxConcurrency = *p.MaxConcurrency
	}
	if p.CooldownSec != nil {
		s.CooldownSec = *p.CooldownSec
	}
	if p.ProviderPriority != nil {
		s.ProviderPriority = cleanUpperStringSlice(*p.ProviderPriority)
	}
	if p.FieldPriorities != nil {
		s.FieldPriorities = *p.FieldPriorities
	}
	if p.Providers != nil {
		if s.Providers == nil {
			s.Providers = DefaultBuiltinProviders()
		}
		for rawID, pp := range *p.Providers {
			id := strings.ToUpper(strings.TrimSpace(rawID))
			if id == "" {
				continue
			}
			cur := s.Providers[id]
			if pp.Enabled != nil {
				cur.Enabled = *pp.Enabled
			}
			if pp.BaseURL != nil {
				cur.BaseURL = *pp.BaseURL
			}
			applySecretPatch(&cur.APIKey, pp.APIKey)
			applySecretPatch(&cur.Token, pp.Token)
			applySecretPatch(&cur.Cookie, pp.Cookie)
			if pp.TimeoutSec != nil {
				cur.TimeoutSec = *pp.TimeoutSec
			}
			if pp.RateLimitRPS != nil {
				cur.RateLimitRPS = *pp.RateLimitRPS
			}
			if pp.Headers != nil {
				cur.Headers = mergeSensitiveMapPatch(*pp.Headers, cur.Headers)
			}
			if pp.Extra != nil {
				cur.Extra = mergeSensitiveMapPatch(*pp.Extra, cur.Extra)
			}
			s.Providers[id] = cur
		}
	}
	if p.CustomPlugins != nil {
		prevByID := make(map[string]CustomPluginConfig, len(s.CustomPlugins))
		for _, prev := range s.CustomPlugins {
			if id := sanitizeCategoryID(prev.ID); id != "" {
				prevByID[id] = prev
			}
		}
		cloned := slices.Clone(*p.CustomPlugins)
		for i := range cloned {
			id := sanitizeCategoryID(cloned[i].ID)
			if prev, ok := prevByID[id]; ok {
				cloned[i].Headers = mergeSensitiveMapPatch(cloned[i].Headers, prev.Headers)
			} else {
				cloned[i].Headers = mergeSensitiveMapPatch(cloned[i].Headers, nil)
			}
		}
		s.CustomPlugins = cloned
	}
	if p.ActorAliasMap != nil {
		s.ActorAliasMap = maps.Clone(*p.ActorAliasMap)
	}
	if p.ActorBlacklist != nil {
		s.ActorBlacklist = cleanStringSlice(*p.ActorBlacklist)
	}
	if p.TagAliasMap != nil {
		s.TagAliasMap = maps.Clone(*p.TagAliasMap)
	}
	if p.TagBlacklist != nil {
		s.TagBlacklist = cleanStringSlice(*p.TagBlacklist)
	}
}

func (t TranslatorConfig) clone() TranslatorConfig {
	out := t
	if t.Glossary != nil {
		out.Glossary = maps.Clone(t.Glossary)
	}
	if t.CustomHeaders != nil {
		out.CustomHeaders = maps.Clone(t.CustomHeaders)
	}
	return out
}

func (t *TranslatorConfig) redact() {
	t.APIKey = ""
	t.CustomHeaders = redactSensitiveMap(t.CustomHeaders)
}

func (t TranslatorConfig) toPublic() PublicTranslatorConfig {
	return PublicTranslatorConfig{
		Enabled:            t.Enabled,
		Provider:           t.Provider,
		BaseURL:            t.BaseURL,
		APIKeySet:          strings.TrimSpace(t.APIKey) != "",
		APIKeyMasked:       MaskSecret(t.APIKey),
		Model:              t.Model,
		TargetLang:         t.TargetLang,
		TranslateTitle:     t.TranslateTitle,
		TranslateSummary:   t.TranslateSummary,
		TimeoutSec:         t.TimeoutSec,
		PreserveActors:     t.PreserveActors,
		Glossary:           nonNilStringMap(t.Glossary),
		CustomMethod:       t.CustomMethod,
		CustomHeaders:      nonNilStringMap(maskSensitiveMap(t.CustomHeaders)),
		CustomBodyTemplate: t.CustomBodyTemplate,
		CustomResponsePath: t.CustomResponsePath,
	}
}

func (t *TranslatorConfig) normalize() {
	t.Provider = strings.ToLower(strings.TrimSpace(t.Provider))
	switch t.Provider {
	case TranslatorOpenAI, TranslatorDeepL, TranslatorDeepLX, TranslatorGoogle, TranslatorCustom:
	default:
		t.Provider = TranslatorOpenAI
	}
	t.BaseURL = strings.TrimRight(strings.TrimSpace(t.BaseURL), "/")
	t.APIKey = normalizeSecretValue(t.APIKey)
	t.Model = strings.TrimSpace(t.Model)
	t.TargetLang = strings.TrimSpace(t.TargetLang)
	if t.TargetLang == "" {
		t.TargetLang = "zh-CN"
	}
	if t.TimeoutSec <= 0 {
		t.TimeoutSec = 20
	} else if t.TimeoutSec > 180 {
		t.TimeoutSec = 180
	}
	t.Glossary = cleanStringMapNonNil(t.Glossary)
	t.CustomMethod = strings.ToUpper(strings.TrimSpace(t.CustomMethod))
	t.CustomHeaders = cleanStringMapNonNil(t.CustomHeaders)
	t.CustomBodyTemplate = strings.TrimSpace(t.CustomBodyTemplate)
	t.CustomResponsePath = strings.TrimSpace(t.CustomResponsePath)
}

func (t *TranslatorConfig) applyPatch(p TranslatorConfigPatch) {
	if p.Enabled != nil {
		t.Enabled = *p.Enabled
	}
	if p.Provider != nil {
		t.Provider = *p.Provider
	}
	if p.BaseURL != nil {
		t.BaseURL = *p.BaseURL
	}
	applySecretPatch(&t.APIKey, p.APIKey)
	if p.Model != nil {
		t.Model = *p.Model
	}
	if p.TargetLang != nil {
		t.TargetLang = *p.TargetLang
	}
	if p.TranslateTitle != nil {
		t.TranslateTitle = *p.TranslateTitle
	}
	if p.TranslateSummary != nil {
		t.TranslateSummary = *p.TranslateSummary
	}
	if p.TimeoutSec != nil {
		t.TimeoutSec = *p.TimeoutSec
	}
	if p.PreserveActors != nil {
		t.PreserveActors = *p.PreserveActors
	}
	if p.Glossary != nil {
		t.Glossary = maps.Clone(*p.Glossary)
	}
	if p.CustomMethod != nil {
		t.CustomMethod = *p.CustomMethod
	}
	if p.CustomHeaders != nil {
		t.CustomHeaders = mergeSensitiveMapPatch(*p.CustomHeaders, t.CustomHeaders)
	}
	if p.CustomBodyTemplate != nil {
		t.CustomBodyTemplate = *p.CustomBodyTemplate
	}
	if p.CustomResponsePath != nil {
		t.CustomResponsePath = *p.CustomResponsePath
	}
}

func (a ArtworkConfig) clone() ArtworkConfig {
	out := a
	if a.WatermarkBadges != nil {
		out.WatermarkBadges = slices.Clone(a.WatermarkBadges)
	}
	if a.WatermarkCustomRules != nil {
		out.WatermarkCustomRules = make([]CustomWatermarkRule, len(a.WatermarkCustomRules))
		for i, r := range a.WatermarkCustomRules {
			r.Keywords = slices.Clone(r.Keywords)
			out.WatermarkCustomRules[i] = r
		}
	}
	return out
}

func sanitizeWatermarkLabel(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if r >= 'a' && r <= 'z' {
			r -= 'a' - 'A'
		}
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '+' || r == '-' || r == '.' || r == ' ' {
			b.WriteRune(r)
		}
	}
	label := strings.TrimSpace(b.String())
	if len(label) > 12 {
		label = strings.TrimSpace(label[:12])
	}
	return label
}

func normalizeHexColor(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "#") {
		s = "#" + s
	}
	hexPart := s[1:]
	if len(hexPart) == 3 {
		hexPart = string([]byte{hexPart[0], hexPart[0], hexPart[1], hexPart[1], hexPart[2], hexPart[2]})
	}
	if len(hexPart) != 6 {
		return ""
	}
	for i := 0; i < 6; i++ {
		c := hexPart[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return ""
		}
	}
	return "#" + strings.ToUpper(hexPart)
}

func normalizeCustomWatermarkRules(in []CustomWatermarkRule) []CustomWatermarkRule {
	out := make([]CustomWatermarkRule, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, r := range in {
		label := sanitizeWatermarkLabel(r.Label)
		if label == "" || seen[label] {
			continue
		}
		seen[label] = true
		kwSeen := make(map[string]bool, len(r.Keywords))
		kws := make([]string, 0, len(r.Keywords))
		for _, kw := range r.Keywords {
			kw = strings.TrimSpace(kw)
			if kw == "" {
				continue
			}
			lk := strings.ToLower(kw)
			if kwSeen[lk] {
				continue
			}
			kwSeen[lk] = true
			kws = append(kws, kw)
		}
		if len(kws) == 0 {
			kws = []string{label}
		}
		out = append(out, CustomWatermarkRule{
			Label:    label,
			Keywords: kws,
			Color:    normalizeHexColor(r.Color),
			Enabled:  r.Enabled,
		})
	}
	return out
}

func isASCIIAlphaNum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

func isPureASCIIAlphaNum(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !isASCIIAlphaNum(r) {
			return false
		}
	}
	return true
}

func matchesWatermarkKeyword(text, kw string) bool {
	kw = strings.TrimSpace(kw)
	if kw == "" || strings.TrimSpace(text) == "" {
		return false
	}
	lowerText := strings.ToLower(text)
	lowerKw := strings.ToLower(kw)
	if !isPureASCIIAlphaNum(lowerKw) {
		return strings.Contains(lowerText, lowerKw)
	}
	offset := 0
	for {
		idx := strings.Index(lowerText[offset:], lowerKw)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(lowerKw)
		leftOK := start == 0
		if !leftOK {
			r, _ := utf8.DecodeLastRuneInString(lowerText[:start])
			leftOK = !isASCIIAlphaNum(r)
		}
		rightOK := end == len(lowerText)
		if !rightOK {
			r, _ := utf8.DecodeRuneInString(lowerText[end:])
			rightOK = !isASCIIAlphaNum(r)
		}
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

// MatchCustomWatermarkRules returns enabled custom badge labels matching any provided text.
func MatchCustomWatermarkRules(rules []CustomWatermarkRule, texts ...string) []string {
	if len(rules) == 0 || len(texts) == 0 {
		return nil
	}
	var out []string
	seen := make(map[string]bool)
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		label := sanitizeWatermarkLabel(r.Label)
		if label == "" || seen[label] {
			continue
		}
		kws := r.Keywords
		if len(kws) == 0 {
			kws = []string{label}
		}
		matched := false
		for _, kw := range kws {
			for _, text := range texts {
				if matchesWatermarkKeyword(text, kw) {
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if matched {
			seen[label] = true
			out = append(out, label)
		}
	}
	return out
}

// CustomWatermarkColorMap builds a label -> #RRGGBB map for enabled/configured custom watermark rules.
func CustomWatermarkColorMap(rules []CustomWatermarkRule) map[string]string {
	if len(rules) == 0 {
		return nil
	}
	out := make(map[string]string, len(rules))
	for _, r := range rules {
		label := sanitizeWatermarkLabel(r.Label)
		col := normalizeHexColor(r.Color)
		if label != "" && col != "" {
			out[label] = col
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ResolveNFOFileName returns the target NFO filename for a single-work directory.
// When mode is "video", it uses "<primary_video_stem>.nfo" (falling back to fallbackStem),
// otherwise it returns "movie.nfo".
func ResolveNFOFileName(mode, primaryVideoName, fallbackStem string) string {
	if strings.EqualFold(strings.TrimSpace(mode), NFOFileModeVideo) {
		if base := strings.TrimSpace(primaryVideoName); base != "" {
			base = path.Base(strings.ReplaceAll(base, `\`, "/"))
			if base != "." && base != "/" {
				stem := strings.TrimSpace(strings.TrimSuffix(base, path.Ext(base)))
				if stem != "" {
					return stem + ".nfo"
				}
			}
		}
		if fb := strings.TrimSpace(fallbackStem); fb != "" {
			fb = path.Base(strings.ReplaceAll(fb, `\`, "/"))
			if fb != "." && fb != "/" {
				if strings.HasSuffix(strings.ToLower(fb), ".nfo") {
					return fb
				}
				return fb + ".nfo"
			}
		}
	}
	return "movie.nfo"
}

func (a *ArtworkConfig) normalize() {
	a.Mode = strings.ToLower(strings.TrimSpace(a.Mode))
	switch a.Mode {
	case ArtworkModeLocalStrm, ArtworkModeCloud, ArtworkModeBoth, ArtworkModeMetadataDir:
	default:
		a.Mode = ArtworkModeLocalStrm
	}
	a.MetadataRoot = strings.TrimSpace(a.MetadataRoot)
	a.OverwritePolicy = strings.ToLower(strings.TrimSpace(a.OverwritePolicy))
	switch a.OverwritePolicy {
	case OverwriteFillMissing, OverwriteReplace:
	default:
		a.OverwritePolicy = OverwriteFillMissing
	}
	a.NFOFileMode = strings.ToLower(strings.TrimSpace(a.NFOFileMode))
	switch a.NFOFileMode {
	case NFOFileModeVideo:
	default:
		a.NFOFileMode = NFOFileModeMovie
	}
	if a.MaxExtrafanart < 0 {
		a.MaxExtrafanart = 6
	} else if a.MaxExtrafanart > 30 {
		a.MaxExtrafanart = 30
	}
	a.WatermarkPosition = strings.ToLower(strings.TrimSpace(a.WatermarkPosition))
	switch a.WatermarkPosition {
	case WatermarkPosTopLeft, WatermarkPosTopRight, WatermarkPosBottomLeft, WatermarkPosBottomRight:
	default:
		a.WatermarkPosition = WatermarkPosTopRight
	}
	a.WatermarkStyle = strings.ToLower(strings.TrimSpace(a.WatermarkStyle))
	switch a.WatermarkStyle {
	case WatermarkStylePill, WatermarkStyleRibbon, WatermarkStyleMinimal:
	default:
		a.WatermarkStyle = WatermarkStylePill
	}
	if a.WatermarkBadges == nil {
		a.WatermarkBadges = []string{"4K", "HDR", "VR", "SUB", "UC"}
	} else {
		a.WatermarkBadges = cleanUpperStringSlice(a.WatermarkBadges)
	}
	if a.WatermarkCustomRules == nil {
		a.WatermarkCustomRules = DefaultCustomWatermarkRules()
	} else {
		a.WatermarkCustomRules = normalizeCustomWatermarkRules(a.WatermarkCustomRules)
	}
}

func (a *ArtworkConfig) applyPatch(p ArtworkConfigPatch) {
	if p.Enabled != nil {
		a.Enabled = *p.Enabled
	}
	if p.Mode != nil {
		a.Mode = *p.Mode
	}
	if p.MetadataRoot != nil {
		a.MetadataRoot = *p.MetadataRoot
	}
	if p.OverwritePolicy != nil {
		a.OverwritePolicy = *p.OverwritePolicy
	}
	if p.DownloadPoster != nil {
		a.DownloadPoster = *p.DownloadPoster
	}
	if p.DownloadThumb != nil {
		a.DownloadThumb = *p.DownloadThumb
	}
	if p.DownloadFanart != nil {
		a.DownloadFanart = *p.DownloadFanart
	}
	if p.DownloadExtrafanart != nil {
		a.DownloadExtrafanart = *p.DownloadExtrafanart
	}
	if p.MaxExtrafanart != nil {
		a.MaxExtrafanart = *p.MaxExtrafanart
	}
	if p.DownloadTrailer != nil {
		a.DownloadTrailer = *p.DownloadTrailer
	}
	if p.PreferHDPoster != nil {
		a.PreferHDPoster = *p.PreferHDPoster
	}
	if p.SmartFaceCrop != nil {
		a.SmartFaceCrop = *p.SmartFaceCrop
	}
	if p.GenerateNFO != nil {
		a.GenerateNFO = *p.GenerateNFO
	}
	if p.NFOFileMode != nil {
		a.NFOFileMode = *p.NFOFileMode
	}
	if p.WatermarkEnabled != nil {
		a.WatermarkEnabled = *p.WatermarkEnabled
	}
	if p.WatermarkPosition != nil {
		a.WatermarkPosition = *p.WatermarkPosition
	}
	if p.WatermarkStyle != nil {
		a.WatermarkStyle = *p.WatermarkStyle
	}
	if p.WatermarkBadges != nil {
		a.WatermarkBadges = cleanUpperStringSlice(*p.WatermarkBadges)
	}
	if p.WatermarkCustomRules != nil {
		a.WatermarkCustomRules = normalizeCustomWatermarkRules(*p.WatermarkCustomRules)
	}
}

func (s SubtitleConfig) clone() SubtitleConfig {
	out := s
	if s.OnlineProviders != nil {
		out.OnlineProviders = slices.Clone(s.OnlineProviders)
	}
	if s.GitHubRepos != nil {
		out.GitHubRepos = slices.Clone(s.GitHubRepos)
	}
	if s.LocalDirs != nil {
		out.LocalDirs = slices.Clone(s.LocalDirs)
	}
	if s.CustomSources != nil {
		out.CustomSources = make([]CustomSubtitleSource, len(s.CustomSources))
		for i, src := range s.CustomSources {
			cp := src
			if src.Headers != nil {
				cp.Headers = maps.Clone(src.Headers)
			}
			out.CustomSources[i] = cp
		}
	}
	if s.PreferredLangs != nil {
		out.PreferredLangs = slices.Clone(s.PreferredLangs)
	}
	return out
}

func (s *SubtitleConfig) redact() {
	s.GitHubToken = ""
	for i := range s.CustomSources {
		s.CustomSources[i].Headers = redactSensitiveMap(s.CustomSources[i].Headers)
	}
}

func nonNilCustomSubtitleSources(in []CustomSubtitleSource) []CustomSubtitleSource {
	if in == nil {
		return []CustomSubtitleSource{}
	}
	out := make([]CustomSubtitleSource, len(in))
	for i, src := range in {
		cp := src
		cp.Headers = maskSensitiveMap(src.Headers)
		out[i] = cp
	}
	return out
}

func normalizeSubtitleTranslateMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "zh-hant":
		return "zh-Hant"
	case "bilingual":
		return "bilingual"
	case "zh-hans":
		return "zh-Hans"
	default:
		return "zh-Hans"
	}
}

func isDeprecatedSubtitleProvider(id string) bool {
	switch id {
	case "opensubtitles", "assrt", "subhd", "zimuku":
		return true
	default:
		return false
	}
}

func normalizeSubtitleOnlineProviders(in []string) []string {
	if in == nil {
		return slices.Clone(defaultSubtitleOnlineProviders)
	}
	cleaned := cleanLowerStringSlice(in)
	out := make([]string, 0, len(cleaned)+1)
	hadDeprecated := false
	hasXunlei := false
	for _, p := range cleaned {
		if isDeprecatedSubtitleProvider(p) {
			hadDeprecated = true
			continue
		}
		if p == "xunlei" {
			hasXunlei = true
		}
		out = append(out, p)
	}
	if hadDeprecated && !hasXunlei {
		inserted := false
		for i, p := range out {
			if p == "subtitlecat" {
				out = slices.Insert(out, i+1, "xunlei")
				inserted = true
				break
			}
		}
		if !inserted {
			out = slices.Insert(out, 0, "xunlei")
		}
	}
	return out
}

func (s SubtitleConfig) toPublic() PublicSubtitleConfig {
	return PublicSubtitleConfig{
		Enabled:            s.Enabled,
		MatchLocal:         s.MatchLocal,
		OnlineEnabled:      s.OnlineEnabled,
		OnlineProviders:    nonNilStringSlice(s.OnlineProviders),
		GitHubTokenSet:     strings.TrimSpace(s.GitHubToken) != "",
		GitHubTokenMasked:  MaskSecret(s.GitHubToken),
		GitHubRepos:        nonNilStringSlice(s.GitHubRepos),
		GitHubRawBaseURL:   s.GitHubRawBaseURL,
		LocalDirs:          nonNilStringSlice(s.LocalDirs),
		SubtitleCatBaseURL: s.SubtitleCatBaseURL,
		XunleiBaseURL:      s.XunleiBaseURL,
		CustomSources:      nonNilCustomSubtitleSources(s.CustomSources),
		PreferredLangs:     nonNilStringSlice(s.PreferredLangs),
		AutoBackfill:       s.AutoBackfill,
		AutoTranslate:      s.AutoTranslate,
		TranslateMode:      normalizeSubtitleTranslateMode(s.TranslateMode),
		SkipHardcodedSub:   s.SkipHardcodedSub,
	}
}

func (s *SubtitleConfig) normalize() {
	s.GitHubToken = normalizeSecretValue(s.GitHubToken)
	s.GitHubRawBaseURL = strings.TrimRight(strings.TrimSpace(s.GitHubRawBaseURL), "/")
	s.SubtitleCatBaseURL = strings.TrimRight(strings.TrimSpace(s.SubtitleCatBaseURL), "/")
	s.XunleiBaseURL = strings.TrimRight(strings.TrimSpace(s.XunleiBaseURL), "/")
	s.OnlineProviders = normalizeSubtitleOnlineProviders(s.OnlineProviders)
	if s.GitHubRepos == nil {
		s.GitHubRepos = []string{}
	} else {
		s.GitHubRepos = cleanStringSlice(s.GitHubRepos)
	}
	if s.LocalDirs == nil {
		s.LocalDirs = []string{}
	} else {
		s.LocalDirs = cleanStringSlice(s.LocalDirs)
	}
	if s.CustomSources == nil {
		s.CustomSources = []CustomSubtitleSource{}
	} else {
		seen := make(map[string]struct{}, len(s.CustomSources))
		out := make([]CustomSubtitleSource, 0, len(s.CustomSources))
		for _, src := range s.CustomSources {
			src.ID = strings.TrimSpace(src.ID)
			src.Name = strings.TrimSpace(src.Name)
			src.URLTemplate = strings.TrimSpace(src.URLTemplate)
			if src.ID == "" && src.Name == "" && src.URLTemplate == "" {
				continue
			}
			if src.ID == "" {
				src.ID = sanitizeCategoryID(src.Name)
			}
			if src.ID == "" {
				continue
			}
			key := strings.ToLower(src.ID)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			if src.Name == "" {
				src.Name = src.ID
			}
			src.ListPath = strings.TrimSpace(src.ListPath)
			src.Headers = cleanStringMap(src.Headers)
			src.FieldID = strings.TrimSpace(src.FieldID)
			src.FieldTitle = strings.TrimSpace(src.FieldTitle)
			src.FieldLang = strings.TrimSpace(src.FieldLang)
			src.FieldFile = strings.TrimSpace(src.FieldFile)
			src.FieldURL = strings.TrimSpace(src.FieldURL)
			src.FieldDL = strings.TrimSpace(src.FieldDL)
			out = append(out, src)
		}
		s.CustomSources = out
	}
	if s.PreferredLangs == nil {
		s.PreferredLangs = []string{"zh-Hans", "zh-Hant", "zh", "en"}
	} else {
		s.PreferredLangs = cleanStringSlice(s.PreferredLangs)
	}
	s.TranslateMode = normalizeSubtitleTranslateMode(s.TranslateMode)
}

func (s *SubtitleConfig) applyPatch(p SubtitleConfigPatch) {
	if p.Enabled != nil {
		s.Enabled = *p.Enabled
	}
	if p.MatchLocal != nil {
		s.MatchLocal = *p.MatchLocal
	}
	if p.OnlineEnabled != nil {
		s.OnlineEnabled = *p.OnlineEnabled
	}
	if p.OnlineProviders != nil {
		s.OnlineProviders = normalizeSubtitleOnlineProviders(*p.OnlineProviders)
	}
	applySecretPatch(&s.GitHubToken, p.GitHubToken)
	if p.GitHubRepos != nil {
		s.GitHubRepos = cleanStringSlice(*p.GitHubRepos)
	}
	if p.GitHubRawBaseURL != nil {
		s.GitHubRawBaseURL = *p.GitHubRawBaseURL
	}
	if p.LocalDirs != nil {
		s.LocalDirs = cleanStringSlice(*p.LocalDirs)
	}
	if p.SubtitleCatBaseURL != nil {
		s.SubtitleCatBaseURL = *p.SubtitleCatBaseURL
	}
	if p.XunleiBaseURL != nil {
		s.XunleiBaseURL = *p.XunleiBaseURL
	}
	if p.CustomSources != nil {
		prevByID := make(map[string]CustomSubtitleSource, len(s.CustomSources))
		for _, prev := range s.CustomSources {
			if id := strings.ToLower(strings.TrimSpace(prev.ID)); id != "" {
				prevByID[id] = prev
			}
		}
		cloned := make([]CustomSubtitleSource, len(*p.CustomSources))
		for i, src := range *p.CustomSources {
			cp := src
			key := strings.ToLower(strings.TrimSpace(cp.ID))
			if prev, ok := prevByID[key]; ok {
				cp.Headers = mergeSensitiveMapPatch(cp.Headers, prev.Headers)
			} else {
				cp.Headers = mergeSensitiveMapPatch(cp.Headers, nil)
			}
			cloned[i] = cp
		}
		s.CustomSources = cloned
	}
	if p.PreferredLangs != nil {
		s.PreferredLangs = cleanStringSlice(*p.PreferredLangs)
	}
	if p.AutoBackfill != nil {
		s.AutoBackfill = *p.AutoBackfill
	}
	if p.AutoTranslate != nil {
		s.AutoTranslate = *p.AutoTranslate
	}
	if p.TranslateMode != nil {
		s.TranslateMode = *p.TranslateMode
	}
	if p.SkipHardcodedSub != nil {
		s.SkipHardcodedSub = *p.SkipHardcodedSub
	}
}

func (r ReplacementConfig) clone() ReplacementConfig {
	out := r
	if r.QualityOrder != nil {
		out.QualityOrder = slices.Clone(r.QualityOrder)
	}
	if r.WhitelistNumbers != nil {
		out.WhitelistNumbers = slices.Clone(r.WhitelistNumbers)
	}
	return out
}

func (r *ReplacementConfig) normalize() {
	r.QualityOrder = cleanUpperStringSlice(r.QualityOrder)
	if len(r.QualityOrder) == 0 {
		r.QualityOrder = slices.Clone(defaultQualityOrder)
	}
	if r.MinSizeGainPct < 0 {
		r.MinSizeGainPct = 0
	} else if r.MinSizeGainPct > 500 {
		r.MinSizeGainPct = 500
	}
	r.RecycleDir = strings.TrimSpace(r.RecycleDir)
	if r.RecycleDir == "" {
		r.RecycleDir = ".kurakeep_recycle"
	}
	if r.RetentionDays <= 0 {
		r.RetentionDays = 30
	} else if r.RetentionDays > 365 {
		r.RetentionDays = 365
	}
	if r.WhitelistNumbers == nil {
		r.WhitelistNumbers = []string{}
	} else {
		r.WhitelistNumbers = cleanUpperStringSlice(r.WhitelistNumbers)
	}
}

func (r *ReplacementConfig) applyPatch(p ReplacementConfigPatch) {
	if p.Enabled != nil {
		r.Enabled = *p.Enabled
	}
	if p.AutoReplace != nil {
		r.AutoReplace = *p.AutoReplace
	}
	if p.PreferSubtitle != nil {
		r.PreferSubtitle = *p.PreferSubtitle
	}
	if p.QualityOrder != nil {
		r.QualityOrder = cleanUpperStringSlice(*p.QualityOrder)
	}
	if p.MinSizeGainPct != nil {
		r.MinSizeGainPct = *p.MinSizeGainPct
	}
	if p.RecycleDir != nil {
		r.RecycleDir = *p.RecycleDir
	}
	if p.RetentionDays != nil {
		r.RetentionDays = *p.RetentionDays
	}
	if p.WhitelistNumbers != nil {
		r.WhitelistNumbers = cleanUpperStringSlice(*p.WhitelistNumbers)
	}
	if p.LinkStrmOriginal != nil {
		r.LinkStrmOriginal = *p.LinkStrmOriginal
	}
}

func (o OpenAPIConfig) toPublic() PublicOpenAPIConfig {
	return PublicOpenAPIConfig{
		Enabled:             o.Enabled,
		DefaultRateLimitRPM: o.DefaultRateLimitRPM,
		AllowOrganizeSubmit: o.AllowOrganizeSubmit,
		WebhookURL:          o.WebhookURL,
		WebhookSecretSet:    strings.TrimSpace(o.WebhookSecret) != "",
		WebhookSecretMasked: MaskSecret(o.WebhookSecret),
	}
}

func (o *OpenAPIConfig) normalize() {
	if o.DefaultRateLimitRPM <= 0 {
		o.DefaultRateLimitRPM = 60
	} else if o.DefaultRateLimitRPM > 6000 {
		o.DefaultRateLimitRPM = 6000
	}
	o.WebhookURL = strings.TrimSpace(o.WebhookURL)
	o.WebhookSecret = normalizeSecretValue(o.WebhookSecret)
}

func (o *OpenAPIConfig) applyPatch(p OpenAPIConfigPatch) {
	if p.Enabled != nil {
		o.Enabled = *p.Enabled
	}
	if p.DefaultRateLimitRPM != nil {
		o.DefaultRateLimitRPM = *p.DefaultRateLimitRPM
	}
	if p.AllowOrganizeSubmit != nil {
		o.AllowOrganizeSubmit = *p.AllowOrganizeSubmit
	}
	if p.WebhookURL != nil {
		o.WebhookURL = *p.WebhookURL
	}
	applySecretPatch(&o.WebhookSecret, p.WebhookSecret)
}

// migrateLegacyFromFlags fills missing settings from v1 config blocks and maps
// the legacy category scraper ID to ScraperBuiltin.
func (c *AppConfig) migrateLegacyFromFlags(
	fromJSON bool, legacy *legacyScraperImport, hasScraper, hasTranslator, hasTPDB, hasAi, hasCover, hasArtwork bool,
) {
	hasLegacyScraper := legacy != nil
	// 1. Migrate legacy scraper settings (only from imported v1 JSON).
	if fromJSON && hasLegacyScraper && !hasScraper {
		c.Scraper.Enabled = legacy.Enabled
		if legacy.TimeoutSec > 0 {
			c.Scraper.TimeoutSec = legacy.TimeoutSec
		}
		if strings.TrimSpace(legacy.OnScrapeFail) != "" {
			c.Scraper.OnScrapeFail = legacy.OnScrapeFail
		}
		if len(legacy.ProviderPriority) > 0 {
			c.Scraper.ProviderPriority = cleanUpperStringSlice(legacy.ProviderPriority)
		}
	}

	// 2. Migrate legacy scraper and AI settings to Translator when needed.
	translatorProvider := strings.ToLower(strings.TrimSpace(c.Translator.Provider))
	translatorExplicitlyConfigured := c.Translator.Enabled ||
		(translatorProvider != "" && translatorProvider != TranslatorOpenAI) ||
		strings.TrimSpace(c.Translator.APIKey) != "" ||
		strings.TrimSpace(c.Translator.BaseURL) != ""
	shouldMigrateTranslator := (fromJSON && (hasLegacyScraper || hasAi) && !hasTranslator) ||
		(!fromJSON && !translatorExplicitlyConfigured)
	if shouldMigrateTranslator {
		translateTitle := c.Translator.TranslateTitle
		if hasLegacyScraper {
			translateTitle = legacy.TranslateTitle
			c.Translator.TranslateTitle = legacy.TranslateTitle
			if strings.TrimSpace(legacy.TranslateTarget) != "" {
				c.Translator.TargetLang = legacy.TranslateTarget
			}
		}
		if c.Ai.Enabled && strings.TrimSpace(c.Ai.APIKey) != "" {
			c.Translator.Enabled = translateTitle
			c.Translator.Provider = TranslatorOpenAI
			c.Translator.BaseURL = c.Ai.BaseURL
			c.Translator.APIKey = c.Ai.APIKey
			c.Translator.Model = c.Ai.Model
		}
	}

	// 3. Keep legacy TPDB config synced with Scraper.Providers["TPDB"].
	if (fromJSON && hasTPDB && !hasScraper) || (!fromJSON && (c.TPDB.Enabled || strings.TrimSpace(c.TPDB.APIKey) != "")) {
		if tpdb, ok := c.Scraper.Providers["TPDB"]; !ok || strings.TrimSpace(tpdb.APIKey) == "" || (fromJSON && hasTPDB) {
			c.syncTPDBToScraperProvider()
		}
	} else if fromJSON && hasScraper && !hasTPDB {
		c.syncScraperProviderToTPDB()
	}

	// 4. Migrate legacy JSON Cover <-> Artwork when only one section is supplied in JSON.
	if fromJSON {
		if hasCover && !hasArtwork {
			c.syncArtworkFromCover()
		} else if hasArtwork && !hasCover {
			c.syncCoverFromArtwork()
		}
	}

	// 5. Map legacy category scraper values to "builtin".
	for i := range c.Categories {
		if strings.EqualFold(strings.TrimSpace(c.Categories[i].Scraper), legacyScraperConfigKey) {
			c.Categories[i].Scraper = ScraperBuiltin
		}
	}
}

func (c *AppConfig) syncTPDBToScraperProvider() {
	if c.Scraper.Providers == nil {
		c.Scraper.Providers = DefaultBuiltinProviders()
	}
	tpdb := c.Scraper.Providers["TPDB"]
	tpdb.Enabled = c.TPDB.Enabled
	if strings.TrimSpace(c.TPDB.BaseURL) != "" {
		tpdb.BaseURL = c.TPDB.BaseURL
	}
	if strings.TrimSpace(c.TPDB.APIKey) != "" {
		tpdb.APIKey = c.TPDB.APIKey
	} else if strings.TrimSpace(c.TPDB.APIKey) == "" {
		tpdb.APIKey = ""
	}
	if c.TPDB.TimeoutSec > 0 {
		tpdb.TimeoutSec = c.TPDB.TimeoutSec
	}
	c.Scraper.Providers["TPDB"] = tpdb
}

func (c *AppConfig) syncScraperProviderToTPDB() {
	tpdb, ok := c.Scraper.Providers["TPDB"]
	if !ok {
		return
	}
	c.TPDB.Enabled = tpdb.Enabled
	if strings.TrimSpace(tpdb.BaseURL) != "" {
		c.TPDB.BaseURL = tpdb.BaseURL
	}
	c.TPDB.APIKey = tpdb.APIKey
	if tpdb.TimeoutSec > 0 {
		c.TPDB.TimeoutSec = tpdb.TimeoutSec
	}
}

func (c *AppConfig) syncPatchedTPDBToScraperProvider(p TPDBConfigPatch) {
	if c.Scraper.Providers == nil {
		c.Scraper.Providers = DefaultBuiltinProviders()
	}
	tpdb := c.Scraper.Providers["TPDB"]
	if p.Enabled != nil {
		tpdb.Enabled = c.TPDB.Enabled
	}
	if p.BaseURL != nil && strings.TrimSpace(c.TPDB.BaseURL) != "" {
		tpdb.BaseURL = c.TPDB.BaseURL
	}
	if p.APIKey != nil && strings.TrimSpace(*p.APIKey) != "" {
		tpdb.APIKey = c.TPDB.APIKey
	}
	if p.TimeoutSec != nil && c.TPDB.TimeoutSec > 0 {
		tpdb.TimeoutSec = c.TPDB.TimeoutSec
	}
	c.Scraper.Providers["TPDB"] = tpdb
}

func (c *AppConfig) syncPatchedScraperProviderToTPDB(pp ProviderConfigPatch) {
	tpdb, ok := c.Scraper.Providers["TPDB"]
	if !ok {
		return
	}
	if pp.Enabled != nil {
		c.TPDB.Enabled = tpdb.Enabled
	}
	if pp.BaseURL != nil && strings.TrimSpace(tpdb.BaseURL) != "" {
		c.TPDB.BaseURL = tpdb.BaseURL
	}
	if pp.APIKey != nil && strings.TrimSpace(*pp.APIKey) != "" {
		c.TPDB.APIKey = tpdb.APIKey
	}
	if pp.TimeoutSec != nil && tpdb.TimeoutSec > 0 {
		c.TPDB.TimeoutSec = tpdb.TimeoutSec
	}
}

func (c *AppConfig) syncArtworkFromCover() {
	c.Artwork.Enabled = c.Cover.Enabled
	if m := strings.ToLower(strings.TrimSpace(c.Cover.Mode)); m != "" {
		c.Artwork.Mode = m
	}
	if strings.TrimSpace(c.Cover.LocalStrmRoot) != "" || c.Artwork.MetadataRoot == "" {
		c.Artwork.MetadataRoot = c.Cover.LocalStrmRoot
	}
	c.Artwork.DownloadFanart = c.Cover.GenerateFanart
	c.Artwork.GenerateNFO = c.Cover.GenerateNfo
}

func (c *AppConfig) syncCoverFromArtwork() {
	c.Cover.Enabled = c.Artwork.Enabled
	switch strings.ToLower(strings.TrimSpace(c.Artwork.Mode)) {
	case CoverModeLocalStrm, CoverModeCloud, CoverModeBoth, CoverModeMetadataDir:
		c.Cover.Mode = strings.ToLower(strings.TrimSpace(c.Artwork.Mode))
	}
	if strings.TrimSpace(c.Artwork.MetadataRoot) != "" || c.Cover.LocalStrmRoot == "" {
		c.Cover.LocalStrmRoot = c.Artwork.MetadataRoot
	}
	c.Cover.GenerateFanart = c.Artwork.DownloadFanart
	c.Cover.GenerateNfo = c.Artwork.GenerateNFO
}

func cleanUpperStringSlice(in []string) []string {
	if in == nil {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		u := strings.ToUpper(strings.TrimSpace(s))
		if u == "" {
			continue
		}
		if _, dup := seen[u]; dup {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out
}

func cleanLowerStringSlice(in []string) []string {
	if in == nil {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		l := strings.ToLower(strings.TrimSpace(s))
		if l == "" {
			continue
		}
		if _, dup := seen[l]; dup {
			continue
		}
		seen[l] = struct{}{}
		out = append(out, l)
	}
	return out
}

func cleanStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		kt := strings.TrimSpace(k)
		vt := strings.TrimSpace(v)
		if kt == "" || vt == "" {
			continue
		}
		out[kt] = vt
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cleanStringMapNonNil(in map[string]string) map[string]string {
	cleaned := cleanStringMap(in)
	if cleaned == nil {
		return map[string]string{}
	}
	return cleaned
}

func nonNilStringSlice(in []string) []string {
	if in == nil {
		return []string{}
	}
	return slices.Clone(in)
}

func nonNilStringMap(in map[string]string) map[string]string {
	if in == nil {
		return map[string]string{}
	}
	return maps.Clone(in)
}

func nonNilStringSliceMap(in map[string][]string) map[string][]string {
	if in == nil {
		return map[string][]string{}
	}
	out := make(map[string][]string, len(in))
	for k, v := range in {
		out[k] = nonNilStringSlice(v)
	}
	return out
}

func nonNilCustomPlugins(in []CustomPluginConfig) []CustomPluginConfig {
	if in == nil {
		return []CustomPluginConfig{}
	}
	out := make([]CustomPluginConfig, len(in))
	for i, pl := range in {
		cp := pl
		cp.AllowedDomains = nonNilStringSlice(pl.AllowedDomains)
		cp.Headers = nonNilStringMap(pl.Headers)
		cp.Rules = nonNilStringMap(pl.Rules)
		out[i] = cp
	}
	return out
}

func normalizeOrganizeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case OrganizeModeMove, OrganizeModeCopy, OrganizeModeHardlink, OrganizeModeSymlink, OrganizeModeInplace, OrganizeModeReorganize:
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return OrganizeModeMove
	}
}

func stripProxyURLCredentials(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if u, err := url.Parse(trimmed); err == nil {
		if u.User != nil {
			u.User = nil
			return u.String()
		}
		return trimmed
	}
	if sep := strings.Index(trimmed, "://"); sep >= 0 {
		rest := trimmed[sep+3:]
		if at := strings.IndexByte(rest, '@'); at >= 0 {
			slash := strings.IndexByte(rest, '/')
			if slash < 0 || at < slash {
				return trimmed[:sep+3] + rest[at+1:]
			}
		}
	}
	return trimmed
}

func maskProxyURLPassword(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if u, err := url.Parse(trimmed); err == nil {
		if u.User != nil {
			if _, hasPwd := u.User.Password(); hasPwd {
				u.User = url.UserPassword(u.User.Username(), maskedProxyPasswordSentinel)
			} else if u.User.Username() != "" {
				u.User = url.User(maskedProxyPasswordSentinel)
			}
			return u.String()
		}
		return trimmed
	}
	if sep := strings.Index(trimmed, "://"); sep >= 0 {
		rest := trimmed[sep+3:]
		if at := strings.IndexByte(rest, '@'); at >= 0 {
			slash := strings.IndexByte(rest, '/')
			if slash < 0 || at < slash {
				return trimmed[:sep+3] + maskedProxyPasswordSentinel + "@" + rest[at+1:]
			}
		}
	}
	return trimmed
}

func normalizedProxyOrigin(u *url.URL) (scheme, host, port string, ok bool) {
	if u == nil {
		return "", "", "", false
	}
	scheme = strings.ToLower(strings.TrimSpace(u.Scheme))
	host = strings.ToLower(strings.TrimSpace(u.Hostname()))
	if scheme == "" || host == "" {
		return "", "", "", false
	}
	port = strings.TrimSpace(u.Port())
	if port == "" {
		switch scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		case "socks", "socks4", "socks4a", "socks5", "socks5h":
			port = "1080"
		}
	}
	return scheme, host, port, true
}

func sameProxyOrigin(a, b *url.URL) bool {
	sa, ha, pa, okA := normalizedProxyOrigin(a)
	sb, hb, pb, okB := normalizedProxyOrigin(b)
	return okA && okB && sa == sb && ha == hb && pa == pb
}

func isMaskedProxyMatch(incoming, current string) bool {
	inU, err1 := url.Parse(strings.TrimSpace(incoming))
	curU, err2 := url.Parse(strings.TrimSpace(current))
	if err1 != nil || err2 != nil || curU.User == nil || inU.User == nil {
		return false
	}
	if !sameProxyOrigin(inU, curU) || inU.Path != curU.Path || inU.RawQuery != curU.RawQuery || inU.Fragment != curU.Fragment {
		return false
	}
	if pwd, hasPwd := inU.User.Password(); hasPwd {
		return pwd == maskedProxyPasswordSentinel && inU.User.Username() == curU.User.Username()
	}
	_, curHasPwd := curU.User.Password()
	return !curHasPwd && inU.User.Username() == maskedProxyPasswordSentinel
}

// resolveMaskedProxyURL resolves an incoming proxy URL against the persisted one.
// The persisted real credential is restored ONLY when incoming and current share the same
// normalized proxy origin (scheme + host + default-port normalized port) and matching username.
// If Scheme or Host/Port changed while carrying the masked sentinel ("******"), the stored
// credential is NEVER copied to the new endpoint and the literal sentinel "******" is NEVER persisted.
func resolveMaskedProxyURL(incoming, current string) string {
	trimmed := strings.TrimSpace(incoming)
	if trimmed == "" || trimmed == ClearSecretSentinel {
		return ""
	}
	if isMaskedProxyMatch(trimmed, current) {
		return current
	}
	inU, err1 := url.Parse(trimmed)
	if err1 != nil {
		if strings.Contains(trimmed, maskedProxyPasswordSentinel+"@") {
			return stripProxyURLCredentials(trimmed)
		}
		return trimmed
	}
	if inU.User == nil {
		return trimmed
	}
	curU, err2 := url.Parse(strings.TrimSpace(current))
	sameOrigin := err2 == nil && sameProxyOrigin(inU, curU)

	if pwd, hasPwd := inU.User.Password(); hasPwd {
		if pwd != maskedProxyPasswordSentinel {
			return trimmed
		}
		if sameOrigin && curU.User != nil {
			if curPwd, curHasPwd := curU.User.Password(); curHasPwd && curPwd != "" && inU.User.Username() == curU.User.Username() {
				inU.User = url.UserPassword(inU.User.Username(), curPwd)
				return inU.String()
			}
		}
		// Never persist the literal "******" sentinel when origin/user changed or no matching stored password exists.
		if u := inU.User.Username(); u != "" && u != maskedProxyPasswordSentinel {
			inU.User = url.User(u)
		} else {
			inU.User = nil
		}
		return inU.String()
	}

	if inU.User.Username() == maskedProxyPasswordSentinel {
		if sameOrigin && curU.User != nil {
			if _, curHasPwd := curU.User.Password(); !curHasPwd && curU.User.Username() != "" {
				inU.User = url.User(curU.User.Username())
				return inU.String()
			}
		}
		inU.User = nil
		return inU.String()
	}

	return trimmed
}

func applyProxyURLPatch(dst *string, src *string) {
	if dst == nil || src == nil {
		return
	}
	*dst = resolveMaskedProxyURL(*src, *dst)
}

// MergeImportedProxyURL merges an imported proxy URL against the currently persisted one,
// preserving existing userinfo when the import comes from a redacted/public export of the same endpoint
// or retains the masked password sentinel on the same normalized proxy origin.
func MergeImportedProxyURL(incoming, current string) string {
	trimmed := strings.TrimSpace(incoming)
	if trimmed == ClearSecretSentinel || trimmed == "" {
		return ""
	}
	resolved := resolveMaskedProxyURL(trimmed, current)
	if resolved != trimmed {
		return resolved
	}
	inU, err1 := url.Parse(trimmed)
	curU, err2 := url.Parse(strings.TrimSpace(current))
	if err1 == nil && err2 == nil && inU.User == nil && curU.User != nil &&
		sameProxyOrigin(inU, curU) &&
		inU.Path == curU.Path {
		return current
	}
	return trimmed
}

func isSensitiveHeaderOrExtraKey(k string) bool {
	lower := strings.ToLower(strings.TrimSpace(k))
	if lower == "" {
		return false
	}
	switch lower {
	case "authorization", "cookie", "set-cookie", "proxy-authorization", "x-api-key":
		return true
	}
	return strings.Contains(lower, "token") ||
		strings.Contains(lower, "key") ||
		strings.Contains(lower, "secret") ||
		strings.Contains(lower, "password") ||
		strings.Contains(lower, "cookie")
}

func redactSensitiveMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := maps.Clone(in)
	for k := range out {
		if isSensitiveHeaderOrExtraKey(k) {
			out[k] = ""
		}
	}
	return out
}

func maskSensitiveMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := maps.Clone(in)
	for k, v := range out {
		if isSensitiveHeaderOrExtraKey(k) && strings.TrimSpace(v) != "" {
			out[k] = MaskSecret(v)
		}
	}
	return out
}

func findMapValueCaseInsensitive(m map[string]string, target string) (string, bool) {
	if v, ok := m[target]; ok {
		return v, true
	}
	for k, v := range m {
		if strings.EqualFold(strings.TrimSpace(k), strings.TrimSpace(target)) {
			return v, true
		}
	}
	return "", false
}

func mergeSensitiveMapPatch(incoming, current map[string]string) map[string]string {
	if incoming == nil {
		return nil
	}
	out := maps.Clone(incoming)
	for k, v := range out {
		if !isSensitiveHeaderOrExtraKey(k) {
			continue
		}
		trimmed := strings.TrimSpace(v)
		if trimmed == ClearSecretSentinel {
			delete(out, k)
			continue
		}
		if curVal, ok := findMapValueCaseInsensitive(current, k); ok && trimmed != "" && trimmed == MaskSecret(curVal) {
			out[k] = curVal
		}
	}
	return out
}

// MergeImportedSensitiveMap preserves existing sensitive map values when an imported config
// contains empty or masked placeholders from RedactedCopy/ToPublic, and clears "__CLEAR__".
func MergeImportedSensitiveMap(incoming, current map[string]string) map[string]string {
	if incoming == nil {
		return nil
	}
	out := maps.Clone(incoming)
	for k, v := range out {
		if !isSensitiveHeaderOrExtraKey(k) {
			continue
		}
		trimmed := strings.TrimSpace(v)
		if trimmed == ClearSecretSentinel {
			delete(out, k)
			continue
		}
		if curVal, ok := findMapValueCaseInsensitive(current, k); ok && (trimmed == "" || trimmed == MaskSecret(curVal)) {
			out[k] = curVal
		}
	}
	return out
}
