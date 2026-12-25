package config

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"
)

func TestDefaultConfigAndWords(t *testing.T) {
	cfg := DefaultConfig()

	if cfg.Backend != BackendCD2 {
		t.Fatalf("expected backend %q, got %q", BackendCD2, cfg.Backend)
	}
	if !cfg.Scraper.Enabled || cfg.Scraper.TimeoutSec != 30 || cfg.Scraper.OnScrapeFail != OnScrapeFailReview {
		t.Fatalf("unexpected Scraper defaults: %+v", cfg.Scraper)
	}
	if !cfg.Translator.TranslateTitle || !cfg.Translator.TranslateSummary || cfg.Translator.Enabled || cfg.Translator.Provider != TranslatorGoogle || cfg.Translator.TargetLang != "zh-CN" || !cfg.Translator.PreserveActors || cfg.Translator.TimeoutSec != 20 {
		t.Fatalf("unexpected Translator defaults: %+v", cfg.Translator)
	}
	if !cfg.Subtitle.Enabled || !cfg.Subtitle.MatchLocal || !cfg.Subtitle.OnlineEnabled || !cfg.Subtitle.AutoBackfill || !cfg.Subtitle.SkipHardcodedSub || cfg.Subtitle.AutoTranslate {
		t.Fatalf("unexpected Subtitle defaults: %+v", cfg.Subtitle)
	}
	if !cfg.Replacement.Enabled || cfg.Replacement.AutoReplace || !cfg.Replacement.PreferSubtitle || !cfg.Replacement.LinkStrmOriginal {
		t.Fatalf("unexpected Replacement defaults: %+v", cfg.Replacement)
	}
	if cfg.Artwork.WatermarkEnabled {
		t.Fatalf("expected Artwork.WatermarkEnabled default false: %+v", cfg.Artwork)
	}
	if cfg.Strm.Enabled || cfg.Strm.ScheduleEnabled || cfg.Strm.CleanOrphans {
		t.Fatalf("expected Strm default disabled: %+v", cfg.Strm)
	}
	if len(cfg.Scraper.ProviderPriority) == 0 || cfg.Scraper.ProviderPriority[0] != "JAVDB" {
		t.Fatalf("unexpected provider priority: %v", cfg.Scraper.ProviderPriority)
	}
	for _, id := range []string{"JAVDB", "JAVBUS", "AVBASE", "FC2", "1PONDO", "CARIBBEANCOM", "HEYZO", "LOCAL_NFO"} {
		if !cfg.Scraper.Providers[id].Enabled {
			t.Fatalf("expected region-free provider %q enabled by default", id)
		}
	}
	for _, id := range []string{"FANZA", "MGS", "TPDB", "STASHDB"} {
		if cfg.Scraper.Providers[id].Enabled {
			t.Fatalf("expected provider %q disabled by default", id)
		}
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal default config: %v", err)
	}
	if strings.Contains(string(raw), `"metatube"`) {
		t.Fatalf("unexpected legacy scraper block in default config: %s", raw)
	}
	if cfg.Jav.DirTemplate != "{actor}/{number} {title}" || cfg.Jav.FileTemplate != "{number}{suffix}{part}" {
		t.Fatalf("unexpected Jav templates: %+v", cfg.Jav)
	}
	if cfg.Jav.MaxActors != 3 || cfg.Jav.MultiActorLabel != "多人" || cfg.Jav.UnknownActorLabel != "未知女优" || cfg.Jav.MaxTitleLen != 60 {
		t.Fatalf("unexpected Jav actor/title defaults: %+v", cfg.Jav)
	}
	if !cfg.Jav.KeepMultiParts || !cfg.Jav.KeepSubtitles || !cfg.Jav.KeepChineseSuffix || !cfg.Jav.KeepUncensoredSuffix {
		t.Fatalf("expected all Jav keep flags true: %+v", cfg.Jav)
	}
	if !cfg.Engine.DryRun || cfg.Engine.SchedulerEnabled || cfg.Engine.PollSeconds != 1800 || cfg.Engine.MinVideoMB != 50 {
		t.Fatalf("unexpected Engine defaults: %+v", cfg.Engine)
	}
	if cfg.Engine.OpDelayMinSec != 3 || cfg.Engine.OpDelayMaxSec != 8 || cfg.Engine.MaxOpsPerRun != 60 || cfg.Engine.MaxItemsPerRun != 20 || cfg.Engine.SettleMinutes != 10 {
		t.Fatalf("unexpected Engine limit defaults: %+v", cfg.Engine)
	}
	if cfg.Configured() {
		t.Fatal("default empty config must not be configured")
	}

	words := DefaultWords()
	if len(words.AdWords) != 33 {
		t.Fatalf("expected 33 ad_words, got %d", len(words.AdWords))
	}
	if len(words.BracketHints) < len(words.AdWords)+7 {
		t.Fatalf("expected bracket_hints to contain all ad_words + extras, got %d", len(words.BracketHints))
	}
	if len(words.TechTokens) < 19 {
		t.Fatalf("expected at least 19 tech_tokens, got %d", len(words.TechTokens))
	}
	for _, must := range []string{"永久地址", "威尼斯人", "搬运工"} {
		if !slices.Contains(words.AdWords, must) {
			t.Fatalf("missing ad word %q", must)
		}
	}
	for _, must := range []string{"论坛", ".com", ".cc", ".la"} {
		if !slices.Contains(words.BracketHints, must) {
			t.Fatalf("missing bracket hint %q", must)
		}
	}
	for _, must := range []string{"1080p", "hevc", "未删减版", "无水印版", "60帧率", "修复版"} {
		if !slices.Contains(words.TechTokens, must) {
			t.Fatalf("missing tech token %q", must)
		}
	}
}

func TestMaskSecretAndToPublic(t *testing.T) {
	if got := MaskSecret(""); got != "" {
		t.Fatalf("expected empty mask, got %q", got)
	}
	if got := MaskSecret("  "); got != "" {
		t.Fatalf("expected empty mask for whitespace, got %q", got)
	}
	if got := MaskSecret("abcd"); got != "••••" {
		t.Fatalf("expected 4-dot mask, got %q", got)
	}
	if got := MaskSecret("secret-1234"); got != "••••••1234" {
		t.Fatalf("expected masked suffix 1234, got %q", got)
	}

	cfg := DefaultConfig()
	cfg.Cd2Token = "cd2-super-secret-9876"
	cfg.Cookies115 = "UID=abc; CID=xyz; SEID=9999"
	cfg.Translator.APIKey = "tr-tok-5678"
	cfg.Ai.APIKey = "sk-test-key-4321"

	pub := cfg.ToPublic()
	if !pub.Cd2TokenSet || pub.Cd2TokenMasked != "••••••9876" {
		t.Fatalf("unexpected cd2 mask: set=%v masked=%q", pub.Cd2TokenSet, pub.Cd2TokenMasked)
	}
	if !pub.Cookies115Set || pub.Cookies115Masked != "••••••9999" {
		t.Fatalf("unexpected 115 cookie mask: set=%v masked=%q", pub.Cookies115Set, pub.Cookies115Masked)
	}
	if !pub.Translator.APIKeySet || pub.Translator.APIKeyMasked != "••••••5678" {
		t.Fatalf("unexpected translator mask: set=%v masked=%q", pub.Translator.APIKeySet, pub.Translator.APIKeyMasked)
	}
	if !pub.Ai.APIKeySet || pub.Ai.APIKeyMasked != "••••••4321" {
		t.Fatalf("unexpected ai key mask: set=%v masked=%q", pub.Ai.APIKeySet, pub.Ai.APIKeyMasked)
	}

	raw, err := json.Marshal(pub)
	if err != nil {
		t.Fatalf("marshal public config: %v", err)
	}
	s := string(raw)
	for _, secret := range []string{"cd2-super-secret-9876", "UID=abc; CID=xyz; SEID=9999", "tr-tok-5678", "sk-test-key-4321"} {
		if strings.Contains(s, secret) {
			t.Fatalf("plaintext secret %q leaked into public JSON: %s", secret, s)
		}
	}
}

func TestNormalize(t *testing.T) {
	var cfg AppConfig
	cfg.Backend = "INVALID"
	cfg.Engine.OpDelayMinSec = 12
	cfg.Engine.OpDelayMaxSec = 4
	cfg.Normalize()

	if cfg.Backend != BackendCD2 {
		t.Fatalf("expected invalid backend normalized to cd2, got %q", cfg.Backend)
	}
	if cfg.Jav.DirTemplate != "{actor}/{number} {title}" || cfg.Jav.FileTemplate != "{number}{suffix}{part}" || cfg.Jav.MaxActors != 3 || cfg.Jav.MaxTitleLen != 60 {
		t.Fatalf("unexpected normalized Jav config: %+v", cfg.Jav)
	}
	if cfg.Engine.PollSeconds != 1800 || cfg.Engine.MinVideoMB != 0 || cfg.Engine.OpDelayMinSec != 12 || cfg.Engine.OpDelayMaxSec != 12 || cfg.Engine.MaxOpsPerRun != 60 || cfg.Engine.MaxItemsPerRun != 20 || cfg.Engine.SettleMinutes != 0 {
		t.Fatalf("unexpected normalized Engine config: %+v", cfg.Engine)
	}
	defWords := DefaultWords()
	if len(cfg.Words.AdWords) != len(defWords.AdWords) || len(cfg.Words.BracketHints) != len(defWords.BracketHints) || len(cfg.Words.TechTokens) != len(defWords.TechTokens) {
		t.Fatalf("expected default words populated on zero config")
	}
}

func TestApplyUpdatePreservesSecretsAndPartialFields(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Cd2Address = "http://localhost:19798"
	cfg.Cd2Token = "existing-cd2-token"
	cfg.Cookies115 = "existing-115-cookie"
	cfg.Translator.APIKey = "existing-tr-token"
	cfg.Ai.APIKey = "existing-ai-key"

	patchJSON := `{
		"backend": "115",
		"cd2_token": "",
		"cookies_115": "   ",
		"jav_inbox": "/inbox/jav",
		"jav_library": "/media/jav",
		"translator": {
			"api_key": ""
		},
		"scraper": {
			"on_scrape_fail": "fallback_number"
		},
		"engine": {
			"dry_run": false,
			"max_items_per_run": 10
		},
		"ai": {
			"enabled": true,
			"api_key": "",
			"assist_jav_number": true
		},
		"words": {
			"ad_words": [" 广告词A ", "", "广告词B"]
		}
	}`

	var patch AppConfigPatch
	if err := json.Unmarshal([]byte(patchJSON), &patch); err != nil {
		t.Fatalf("unmarshal patch: %v", err)
	}

	cfg.ApplyUpdate(patch)

	if cfg.Backend != Backend115 {
		t.Fatalf("expected backend 115, got %q", cfg.Backend)
	}
	if cfg.Cd2Token != "existing-cd2-token" || cfg.Cookies115 != "existing-115-cookie" || cfg.Translator.APIKey != "existing-tr-token" || cfg.Ai.APIKey != "existing-ai-key" {
		t.Fatalf("empty secret patch overwrote existing secret: %+v", cfg)
	}
	if cfg.Scraper.OnScrapeFail != OnScrapeFailFallbackNumber || !cfg.Scraper.Enabled || cfg.Scraper.TimeoutSec != 30 {
		t.Fatalf("unexpected Scraper state after partial patch: %+v", cfg.Scraper)
	}
	if cfg.Engine.DryRun || cfg.Engine.MaxItemsPerRun != 10 || cfg.Engine.MaxOpsPerRun != 60 {
		t.Fatalf("unexpected Engine state after partial patch: %+v", cfg.Engine)
	}
	if !cfg.Ai.Enabled || !cfg.Ai.AssistJavNumber {
		t.Fatalf("unexpected Ai state after patch: %+v", cfg.Ai)
	}
	if !slices.Equal(cfg.Words.AdWords, []string{"广告词A", "广告词B"}) {
		t.Fatalf("unexpected ad_words after patch: %v", cfg.Words.AdWords)
	}
	if len(cfg.Words.TechTokens) != len(DefaultWords().TechTokens) {
		t.Fatalf("expected untouched tech_tokens (%d), got %d", len(DefaultWords().TechTokens), len(cfg.Words.TechTokens))
	}

	// Non-empty secret patch updates only that secret.
	newKey := "sk-new-9999"
	cfg.ApplyUpdate(AppConfigPatch{
		Ai: &AiConfigPatch{APIKey: &newKey},
	})
	if cfg.Ai.APIKey != newKey {
		t.Fatalf("expected api_key updated to %q, got %q", newKey, cfg.Ai.APIKey)
	}
}

func TestConfigured(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Configured() {
		t.Fatal("expected unconfigured initially")
	}

	cfg.Cd2Address = "http://127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	if cfg.Configured() {
		t.Fatal("expected unconfigured without any inbox/library route")
	}

	cfg.MixedInbox = "/downloads"
	if cfg.Configured() {
		t.Fatal("expected unconfigured with mixed_inbox but no target library")
	}

	cfg.JavLibrary = "/jav"
	if !cfg.Configured() {
		t.Fatal("expected configured with cd2 creds + mixed_inbox + jav_library")
	}

	cfg.MixedInbox = ""
	cfg.JavInbox = "/inbox/jav"
	if !cfg.Configured() {
		t.Fatal("expected configured with jav_inbox + jav_library")
	}

	cfg.JavInbox = ""
	cfg.JavLibrary = ""
	cfg.CnInbox = "/inbox/cn"
	cfg.CnLibrary = "/cn"
	if !cfg.Configured() {
		t.Fatal("expected configured with cn_inbox + cn_library")
	}

	cfg.Backend = Backend115
	if cfg.Configured() {
		t.Fatal("expected unconfigured for 115 without cookies_115")
	}
	cfg.Cookies115 = "UID=1; CID=2; SEID=3"
	if !cfg.Configured() {
		t.Fatal("expected configured for 115 with cookies_115 and cn route")
	}
}

func TestCoverConfigDefaultsNormalizeAndPatch(t *testing.T) {
	cfg := DefaultConfig()
	if !cfg.Cover.Enabled || cfg.Cover.Mode != CoverModeLocalStrm || !cfg.Cover.PreferBundledImage || !cfg.Cover.CaptureEnabled || !cfg.Cover.GenerateFanart {
		t.Fatalf("unexpected default CoverConfig: %+v", cfg.Cover)
	}
	if !slices.Equal(cfg.Cover.CapturePercents, []int{15, 30, 50}) {
		t.Fatalf("unexpected default CapturePercents: %v", cfg.Cover.CapturePercents)
	}

	// Normalize invalid mode, URL trailing slash, and out-of-range percents.
	cfg.Cover.Mode = "INVALID"
	cfg.Cover.Cd2HttpBaseURL = " http://192.168.1.5:19798/ "
	cfg.Cover.CapturePercents = []int{0, 120, 20, 20, 75}
	cfg.Normalize()
	if cfg.Cover.Mode != CoverModeLocalStrm {
		t.Fatalf("expected invalid mode normalized to local_strm, got %q", cfg.Cover.Mode)
	}
	if cfg.Cover.Cd2HttpBaseURL != "http://192.168.1.5:19798" {
		t.Fatalf("expected trimmed Cd2HttpBaseURL, got %q", cfg.Cover.Cd2HttpBaseURL)
	}
	if !slices.Equal(cfg.Cover.CapturePercents, []int{20, 75}) {
		t.Fatalf("expected deduplicated percents [20 75], got %v", cfg.Cover.CapturePercents)
	}

	// Partial patch preserves other Cover fields.
	bothMode := CoverModeBoth
	root := "/strm_cn"
	fanart := false
	cfg.ApplyUpdate(AppConfigPatch{
		Cover: &CoverConfigPatch{
			Mode:           &bothMode,
			LocalStrmRoot:  &root,
			GenerateFanart: &fanart,
		},
	})
	if cfg.Cover.Mode != CoverModeBoth || cfg.Cover.LocalStrmRoot != "/strm_cn" || cfg.Cover.GenerateFanart {
		t.Fatalf("Cover patch failed: %+v", cfg.Cover)
	}
	if !cfg.Cover.Enabled || !cfg.Cover.CaptureEnabled {
		t.Fatalf("Cover patch unintentionally cleared untouched flags: %+v", cfg.Cover)
	}
}

func TestV1ConfigDefaultsAndNormalization(t *testing.T) {
	cfg := DefaultConfig()

	if !cfg.Words.NormalizeSimplified {
		t.Fatal("expected Words.NormalizeSimplified default true")
	}
	if cfg.Words.BlockedSources == nil || len(cfg.Words.BlockedSources) != 0 {
		t.Fatalf("expected non-nil empty BlockedSources, got %#v", cfg.Words.BlockedSources)
	}
	if cfg.Engine.BlockedSourcePolicy != BlockedPolicyReview || !cfg.Engine.DuplicateIntercept || !cfg.Engine.CrossRunBackoff || !cfg.Engine.AutoOrganizeOffline || cfg.Engine.BackoffMaxMultiplier != 3.0 {
		t.Fatalf("unexpected v1 Engine defaults: %+v", cfg.Engine)
	}
	if !cfg.Cover.GenerateNfo || cfg.Cover.AntiFakeEnabled {
		t.Fatalf("unexpected v1 Cover defaults: %+v", cfg.Cover)
	}
	if !cfg.Backup.Enabled || cfg.Backup.Hour != 3 || cfg.Backup.KeepCount != 7 {
		t.Fatalf("unexpected Backup defaults: %+v", cfg.Backup)
	}
	if cfg.Notify.Enabled || !cfg.Notify.NotifyOnSuccess || !cfg.Notify.NotifyOnError || !cfg.Notify.SkipEmptyRun || !cfg.Notify.SkipDryRun {
		t.Fatalf("unexpected Notify boolean defaults: %+v", cfg.Notify)
	}
	if cfg.Notify.TelegramBaseURL != "https://api.telegram.org" || cfg.Notify.TelegramPollingEnabled || cfg.Notify.TelegramAllowedChatIDs == nil || cfg.Notify.BarkURL != "https://api.day.app" {
		t.Fatalf("unexpected Notify endpoint defaults: %+v", cfg.Notify)
	}
	if cfg.Emby.Enabled || cfg.Emby.PathMappings == nil || len(cfg.Emby.PathMappings) != 0 || cfg.Emby.RefreshDelaySec != 30 || cfg.Emby.VerifyDelayMin != 5 {
		t.Fatalf("unexpected Emby defaults: %+v", cfg.Emby)
	}
	if cfg.DeadLink.Enabled || cfg.DeadLink.IntervalDays != 7 || cfg.DeadLink.BatchLimit != 50 {
		t.Fatalf("unexpected DeadLink defaults: %+v", cfg.DeadLink)
	}

	// Zero-value normalization restores safe defaults.
	var zero AppConfig
	zero.Normalize()
	if zero.Engine.BlockedSourcePolicy != BlockedPolicyReview || zero.Engine.BackoffMaxMultiplier != 3.0 {
		t.Fatalf("unexpected zero Engine normalize: %+v", zero.Engine)
	}
	if zero.Backup.Hour != 0 || zero.Backup.KeepCount != 7 {
		t.Fatalf("unexpected zero Backup normalize: %+v", zero.Backup)
	}
	if zero.Notify.TelegramBaseURL != "https://api.telegram.org" || zero.Notify.BarkURL != "https://api.day.app" || zero.Notify.TelegramAllowedChatIDs == nil {
		t.Fatalf("unexpected zero Notify normalize: %+v", zero.Notify)
	}
	if zero.Emby.RefreshDelaySec != 0 || zero.Emby.VerifyDelayMin != 0 || zero.Emby.PathMappings == nil {
		t.Fatalf("unexpected zero Emby normalize: %+v", zero.Emby)
	}
	if zero.DeadLink.IntervalDays != 7 || zero.DeadLink.BatchLimit != 50 {
		t.Fatalf("unexpected zero DeadLink normalize: %+v", zero.DeadLink)
	}

	// Clamping boundaries and trimming.
	c := DefaultConfig()
	c.Engine.BlockedSourcePolicy = "  SKIP "
	c.Engine.BackoffMaxMultiplier = 0.25
	c.Backup.Hour = 99
	c.Backup.KeepCount = 120
	c.Notify.TelegramBaseURL = " https://tg.proxy.local/ "
	c.Notify.BarkURL = " https://bark.local/ "
	c.Notify.TelegramAllowedChatIDs = []string{" 1001 ", "", "2002"}
	c.Emby.BaseURL = " http://emby:8096/ "
	c.Emby.PathMappings = []PathMapping{
		{CloudPrefix: " /115 ", EmbyPrefix: " /media "},
		{CloudPrefix: "  ", EmbyPrefix: "/ignored"},
	}
	c.Emby.RefreshDelaySec = 999
	c.Emby.VerifyDelayMin = 240
	c.DeadLink.IntervalDays = 180
	c.DeadLink.BatchLimit = 2
	c.Normalize()

	if c.Engine.BlockedSourcePolicy != BlockedPolicySkip || c.Engine.BackoffMaxMultiplier != 1.0 {
		t.Fatalf("unexpected clamped Engine: %+v", c.Engine)
	}
	if c.Backup.Hour != 23 || c.Backup.KeepCount != 60 {
		t.Fatalf("unexpected clamped Backup: %+v", c.Backup)
	}
	if c.Notify.TelegramBaseURL != "https://tg.proxy.local" || c.Notify.BarkURL != "https://bark.local" {
		t.Fatalf("unexpected trimmed Notify URLs: %+v", c.Notify)
	}
	if !slices.Equal(c.Notify.TelegramAllowedChatIDs, []string{"1001", "2002"}) {
		t.Fatalf("unexpected cleaned TelegramAllowedChatIDs: %v", c.Notify.TelegramAllowedChatIDs)
	}
	if c.Emby.BaseURL != "http://emby:8096" || len(c.Emby.PathMappings) != 1 || c.Emby.PathMappings[0].CloudPrefix != "/115" || c.Emby.PathMappings[0].EmbyPrefix != "/media" {
		t.Fatalf("unexpected normalized Emby: %+v", c.Emby)
	}
	if c.Emby.RefreshDelaySec != 600 || c.Emby.VerifyDelayMin != 120 {
		t.Fatalf("unexpected clamped Emby delays: %+v", c.Emby)
	}
	if c.DeadLink.IntervalDays != 90 || c.DeadLink.BatchLimit != 5 {
		t.Fatalf("unexpected clamped DeadLink: %+v", c.DeadLink)
	}

	// Upper clamp for BackoffMaxMultiplier & BatchLimit, negative clamps for Hour/RefreshDelaySec, NaN fallback.
	c.Engine.BackoffMaxMultiplier = 15.0
	c.Backup.Hour = -4
	c.Emby.RefreshDelaySec = -10
	c.DeadLink.BatchLimit = 1000
	c.Normalize()
	if c.Engine.BackoffMaxMultiplier != 8.0 || c.Backup.Hour != 0 || c.Emby.RefreshDelaySec != 0 || c.DeadLink.BatchLimit != 500 {
		t.Fatalf("unexpected second-pass clamps: engine=%+v backup=%+v emby=%+v deadlink=%+v", c.Engine, c.Backup, c.Emby, c.DeadLink)
	}
	c.Engine.BackoffMaxMultiplier = math.NaN()
	c.Normalize()
	if c.Engine.BackoffMaxMultiplier != 3.0 {
		t.Fatalf("expected NaN backoff multiplier normalized to 3.0, got %v", c.Engine.BackoffMaxMultiplier)
	}
}

func TestV1MaskingRedactionAndClone(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Cd2Token = "cd2-token-1111"
	cfg.Cookies115 = "cookie-115-2222"
	cfg.Translator.APIKey = "mt-token-3333"
	cfg.Ai.APIKey = "ai-key-4444"
	cfg.Notify.TelegramBotToken = "tg-bot-token-5555"
	cfg.Notify.TelegramChatID = "987654"
	cfg.Notify.TelegramAllowedChatIDs = []string{"987654"}
	cfg.Notify.BarkKey = "bark-key-6666"
	cfg.Notify.WebhookSecret = "wh-secret-7777"
	cfg.Emby.BaseURL = "http://emby:8096"
	cfg.Emby.APIKey = "emby-key-8888"
	cfg.Emby.PathMappings = []PathMapping{{CloudPrefix: "/115", EmbyPrefix: "/media"}}
	cfg.Words.BlockedSources = []string{"spam.xyz"}

	pub := cfg.ToPublic()
	if !pub.Notify.TelegramBotTokenSet || pub.Notify.TelegramBotTokenMasked != "••••••5555" {
		t.Fatalf("unexpected TG token mask: set=%v masked=%q", pub.Notify.TelegramBotTokenSet, pub.Notify.TelegramBotTokenMasked)
	}
	if !pub.Notify.BarkKeySet || pub.Notify.BarkKeyMasked != "••••••6666" {
		t.Fatalf("unexpected Bark key mask: set=%v masked=%q", pub.Notify.BarkKeySet, pub.Notify.BarkKeyMasked)
	}
	if !pub.Notify.WebhookSecretSet || pub.Notify.WebhookSecretMasked != "••••••7777" {
		t.Fatalf("unexpected Webhook secret mask: set=%v masked=%q", pub.Notify.WebhookSecretSet, pub.Notify.WebhookSecretMasked)
	}
	if !pub.Emby.APIKeySet || pub.Emby.APIKeyMasked != "••••••8888" {
		t.Fatalf("unexpected Emby key mask: set=%v masked=%q", pub.Emby.APIKeySet, pub.Emby.APIKeyMasked)
	}

	raw, err := json.Marshal(pub)
	if err != nil {
		t.Fatalf("marshal PublicAppConfig: %v", err)
	}
	pubJSON := string(raw)
	allSecrets := []string{
		"cd2-token-1111", "cookie-115-2222", "mt-token-3333", "ai-key-4444",
		"tg-bot-token-5555", "bark-key-6666", "wh-secret-7777", "emby-key-8888",
	}
	for _, s := range allSecrets {
		if strings.Contains(pubJSON, s) {
			t.Fatalf("secret %q leaked into PublicAppConfig JSON", s)
		}
	}

	redacted := cfg.RedactedCopy()
	if redacted.Cd2Token != "" || redacted.Cookies115 != "" || redacted.Translator.APIKey != "" ||
		redacted.Ai.APIKey != "" || redacted.Notify.TelegramBotToken != "" || redacted.Notify.BarkKey != "" ||
		redacted.Notify.WebhookSecret != "" || redacted.Emby.APIKey != "" {
		t.Fatalf("RedactedCopy failed to clear all secrets: %+v", redacted)
	}
	if redacted.Notify.TelegramChatID != "987654" || redacted.Emby.BaseURL != "http://emby:8096" {
		t.Fatalf("RedactedCopy cleared non-secret fields: %+v", redacted)
	}
	// Mutating redacted slices must not affect original cfg.
	redacted.Words.BlockedSources[0] = "mutated"
	redacted.Notify.TelegramAllowedChatIDs[0] = "mutated"
	redacted.Emby.PathMappings[0].EmbyPrefix = "/mutated"
	if cfg.Words.BlockedSources[0] != "spam.xyz" || cfg.Notify.TelegramAllowedChatIDs[0] != "987654" || cfg.Emby.PathMappings[0].EmbyPrefix != "/media" {
		t.Fatalf("RedactedCopy/Clone shared slice backing arrays with original config")
	}
	if cfg.Emby.APIKey != "emby-key-8888" || cfg.Notify.TelegramBotToken != "tg-bot-token-5555" {
		t.Fatalf("RedactedCopy mutated original secrets")
	}
}

func TestV1ApplyUpdatePartialAndSecretPreservation(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Notify.TelegramBotToken = "keep-tg-token"
	cfg.Notify.BarkKey = "keep-bark-key"
	cfg.Notify.WebhookSecret = "keep-webhook-secret"
	cfg.Emby.APIKey = "keep-emby-key"

	patchJSON := `{
		"words": {
			"normalize_simplified": false,
			"blocked_sources": [" badsite.cc ", ""]
		},
		"engine": {
			"blocked_source_policy": "skip",
			"duplicate_intercept": true,
			"cross_run_backoff": true,
			"backoff_max_multiplier": 4.5
		},
		"cover": {
			"generate_nfo": true,
			"anti_fake_enabled": true
		},
		"backup": {
			"enabled": true,
			"hour": 4,
			"keep_count": 14
		},
		"notify": {
			"enabled": true,
			"skip_dry_run": false,
			"proxy_url": "http://127.0.0.1:7890",
			"telegram_enabled": true,
			"telegram_bot_token": "   ",
			"telegram_chat_id": "12345",
			"telegram_polling_enabled": true,
			"telegram_allowed_chat_ids": ["12345", "67890"],
			"bark_enabled": true,
			"bark_key": "",
			"webhook_enabled": true,
			"webhook_url": "https://hooks.example/run",
			"webhook_secret": ""
		},
		"emby": {
			"enabled": true,
			"base_url": "http://10.0.0.2:8096/",
			"api_key": " ",
			"path_mappings": [{"cloud_prefix": "/115/media", "emby_prefix": "/media"}],
			"refresh_delay_sec": 45,
			"verify_delay_min": 10
		},
		"deadlink": {
			"enabled": true,
			"interval_days": 14,
			"batch_limit": 100
		}
	}`

	var patch AppConfigPatch
	if err := json.Unmarshal([]byte(patchJSON), &patch); err != nil {
		t.Fatalf("unmarshal v1 patch: %v", err)
	}
	cfg.ApplyUpdate(patch)

	if cfg.Words.NormalizeSimplified || !slices.Equal(cfg.Words.BlockedSources, []string{"badsite.cc"}) {
		t.Fatalf("unexpected Words after v1 patch: %+v", cfg.Words)
	}
	if cfg.Engine.BlockedSourcePolicy != BlockedPolicySkip || !cfg.Engine.DuplicateIntercept || !cfg.Engine.CrossRunBackoff || cfg.Engine.BackoffMaxMultiplier != 4.5 {
		t.Fatalf("unexpected Engine after v1 patch: %+v", cfg.Engine)
	}
	if !cfg.Cover.GenerateNfo || !cfg.Cover.AntiFakeEnabled {
		t.Fatalf("unexpected Cover after v1 patch: %+v", cfg.Cover)
	}
	if !cfg.Backup.Enabled || cfg.Backup.Hour != 4 || cfg.Backup.KeepCount != 14 {
		t.Fatalf("unexpected Backup after v1 patch: %+v", cfg.Backup)
	}
	if cfg.Notify.TelegramBotToken != "keep-tg-token" || cfg.Notify.BarkKey != "keep-bark-key" || cfg.Notify.WebhookSecret != "keep-webhook-secret" || cfg.Emby.APIKey != "keep-emby-key" {
		t.Fatalf("empty secret patch overwrote v1 secrets: notify=%+v emby=%+v", cfg.Notify, cfg.Emby)
	}
	if !cfg.Notify.Enabled || cfg.Notify.SkipDryRun || !cfg.Notify.TelegramPollingEnabled || !slices.Equal(cfg.Notify.TelegramAllowedChatIDs, []string{"12345", "67890"}) {
		t.Fatalf("unexpected Notify after v1 patch: %+v", cfg.Notify)
	}
	if !cfg.Emby.Enabled || cfg.Emby.BaseURL != "http://10.0.0.2:8096" || cfg.Emby.RefreshDelaySec != 45 || cfg.Emby.VerifyDelayMin != 10 || len(cfg.Emby.PathMappings) != 1 {
		t.Fatalf("unexpected Emby after v1 patch: %+v", cfg.Emby)
	}
	if !cfg.DeadLink.Enabled || cfg.DeadLink.IntervalDays != 14 || cfg.DeadLink.BatchLimit != 100 {
		t.Fatalf("unexpected DeadLink after v1 patch: %+v", cfg.DeadLink)
	}

	// Non-empty secret patch replaces secrets.
	newTG := "new-tg-secret"
	newEmby := "new-emby-secret"
	cfg.ApplyUpdate(AppConfigPatch{
		Notify: &NotifyConfigPatch{TelegramBotToken: &newTG},
		Emby:   &EmbyConfigPatch{APIKey: &newEmby},
	})
	if cfg.Notify.TelegramBotToken != newTG || cfg.Emby.APIKey != newEmby {
		t.Fatalf("expected updated secrets, got tg=%q emby=%q", cfg.Notify.TelegramBotToken, cfg.Emby.APIKey)
	}
}

func TestDynamicCategoriesPresetsTPDBAndBidirectionalSync(t *testing.T) {
	// 1. DefaultCategories & CategoryPresets & TPDB defaults
	def := DefaultConfig()
	if len(def.Categories) != 2 || def.Categories[0].ID != "jav" || def.Categories[1].ID != "cn" {
		t.Fatalf("unexpected DefaultCategories: %+v", def.Categories)
	}
	if def.Categories[0].Pipeline != PipelineScrape || def.Categories[0].Scraper != ScraperBuiltin || def.Categories[0].Color != "sky" || def.Categories[0].MatchRules.Builtin != MatchBuiltinJav {
		t.Fatalf("unexpected default jav category: %+v", def.Categories[0])
	}
	if def.Categories[1].Pipeline != PipelineClean || def.Categories[1].Scraper != ScraperNone || def.Categories[1].Color != "rose" || def.Categories[1].MatchRules.Builtin != MatchBuiltinCn {
		t.Fatalf("unexpected default cn category: %+v", def.Categories[1])
	}
	if def.TPDB.Enabled || def.TPDB.BaseURL != "https://api.theporndb.net" || def.TPDB.TimeoutSec != 30 {
		t.Fatalf("unexpected TPDB defaults: %+v", def.TPDB)
	}

	presets := CategoryPresets()
	if len(presets) != 4 || presets[0].ID != "western" || presets[1].ID != "kr" || presets[2].ID != "anime" || presets[3].ID != "jav_amateur" {
		t.Fatalf("unexpected CategoryPresets: %+v", presets)
	}
	if presets[0].Scraper != ScraperTPDB || presets[0].DirTemplate != "{studio}/{date} {title}" || presets[0].FileTemplate != "{studio} - {date} - {title}" {
		t.Fatalf("unexpected western preset: %+v", presets[0])
	}
	if presets[1].Color != "violet" || !slices.Contains(presets[1].MatchRules.Keywords, "Afreeca") {
		t.Fatalf("unexpected kr preset: %+v", presets[1])
	}
	if presets[2].Color != "emerald" || !slices.Contains(presets[2].MatchRules.Keywords, "OVA") {
		t.Fatalf("unexpected anime preset: %+v", presets[2])
	}
	if presets[3].Name != "日区素人" || presets[3].Pipeline != PipelineClean || presets[3].Color != "teal" || presets[3].TranslateTitle == nil || !*presets[3].TranslateTitle {
		t.Fatalf("unexpected jav_amateur preset: %+v", presets[3])
	}

	// 2. Clone & RedactedCopy & ToPublic TPDB masking
	cov := true
	trTitle := true
	def.Categories[0].CoverEnabled = &cov
	def.Categories[0].TranslateTitle = &trTitle
	def.Categories[0].MatchRules.Keywords = []string{"kw1"}
	def.TPDB.Enabled = true
	def.TPDB.APIKey = "tpdb-secret-9999"

	redacted := def.RedactedCopy()
	if redacted.TPDB.APIKey != "" {
		t.Fatalf("RedactedCopy failed to clear TPDB.APIKey: %q", redacted.TPDB.APIKey)
	}
	*redacted.Categories[0].CoverEnabled = false
	*redacted.Categories[0].TranslateTitle = false
	redacted.Categories[0].MatchRules.Keywords[0] = "mutated"
	if !*def.Categories[0].CoverEnabled || !*def.Categories[0].TranslateTitle || def.Categories[0].MatchRules.Keywords[0] != "kw1" {
		t.Fatalf("Clone/RedactedCopy shared category pointers/slices with original")
	}

	pub := def.ToPublic()
	if !pub.TPDB.APIKeySet || pub.TPDB.APIKeyMasked != "••••••9999" || !pub.TPDB.Enabled {
		t.Fatalf("unexpected PublicTPDBConfig: %+v", pub.TPDB)
	}
	if rawPub, err := json.Marshal(pub); err != nil || strings.Contains(string(rawPub), "tpdb-secret-9999") {
		t.Fatalf("TPDB APIKey leaked into public JSON (err=%v)", err)
	}

	// 3. Normalize ID sanitization, dedup, fallbacks, and legacy struct compatibility
	var legacy AppConfig
	legacy.JavInbox = " /in/jav "
	legacy.JavLibrary = " /lib/jav "
	legacy.CnLibrary = " /lib/cn "
	legacy.TPDB.BaseURL = " https://tpdb.local/ "
	legacy.Normalize()
	if len(legacy.Categories) != 2 || legacy.CategoryLibraryDir("jav") != "/lib/jav" || legacy.CategoryInboxDir("jav") != "/in/jav" || legacy.CategoryLibraryDir("cn") != "/lib/cn" {
		t.Fatalf("legacy Normalize sync failed: cats=%+v", legacy.Categories)
	}
	if legacy.TPDB.BaseURL != "https://tpdb.local" || legacy.TPDB.TimeoutSec != 30 {
		t.Fatalf("unexpected normalized TPDB: %+v", legacy.TPDB)
	}

	var messy AppConfig
	messy.Categories = []CategoryConfig{
		{ID: " Western! ", Name: "", Enabled: true, Pipeline: "bad", Scraper: "unknown", Color: "neon", LibraryDir: "/w1"},
		{ID: "western", Name: "dup", Enabled: true, LibraryDir: "/w2"},
		{ID: "!!!", Name: "invalid", Enabled: true},
	}
	messy.Normalize()
	if len(messy.Categories) != 1 || messy.Categories[0].ID != "western" || messy.Categories[0].LibraryDir != "/w1" {
		t.Fatalf("expected sanitized deduplicated categories, got %+v", messy.Categories)
	}
	if messy.Categories[0].Pipeline != PipelineScrape || messy.Categories[0].Scraper != ScraperTPDB || messy.Categories[0].Color != "amber" {
		t.Fatalf("unexpected fallback normalization for western: %+v", messy.Categories[0])
	}

	// 4. Bidirectional ApplyUpdate sync (clearing/removing category clears legacy fields without resurrection!)
	cfg := DefaultConfig()
	cfg.Cd2Address = "http://127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.JavInbox = "/dl/jav"
	cfg.JavLibrary = "/media/jav"
	cfg.Normalize()

	emptyStr := ""
	cfg.ApplyUpdate(AppConfigPatch{
		Categories: &[]CategoryConfig{
			{ID: "jav", Name: "日区", Enabled: false, Pipeline: PipelineScrape, Scraper: legacyScraperConfigKey, InboxDir: "", LibraryDir: ""},
			{ID: "western", Name: "欧美", Enabled: true, Pipeline: PipelineScrape, Scraper: ScraperTPDB, InboxDir: "/dl/western", LibraryDir: "/media/western"},
		},
		TPDB: &TPDBConfigPatch{APIKey: &emptyStr},
	})
	if cfg.JavInbox != "" || cfg.JavLibrary != "" || cfg.CnInbox != "" || cfg.CnLibrary != "" {
		t.Fatalf("clearing/removing jav & cn in Categories patch must clear legacy fields, got jav=(%q,%q) cn=(%q,%q)", cfg.JavInbox, cfg.JavLibrary, cfg.CnInbox, cfg.CnLibrary)
	}
	if !cfg.Configured() {
		t.Fatal("expected Configured()=true when enabled western has InboxDir and LibraryDir")
	}
	if got := cfg.EnabledCategories(); len(got) != 1 || got[0].ID != "western" {
		t.Fatalf("expected only enabled western category, got %+v", got)
	}
	if cfg.CategoryPipeline("western") != PipelineScrape || cfg.CategoryLibraryDir("western") != "/media/western" || cfg.CategoryInboxDir("western") != "/dl/western" {
		t.Fatalf("helper mismatch for western: pipeline=%q lib=%q inbox=%q", cfg.CategoryPipeline("western"), cfg.CategoryLibraryDir("western"), cfg.CategoryInboxDir("western"))
	}

	// Legacy patch updates jav/cn categories when Categories patch is omitted.
	newJavLib := "/media/jav-v2"
	cfg.ApplyUpdate(AppConfigPatch{JavLibrary: &newJavLib})
	if cfg.CategoryLibraryDir("jav") != "/media/jav-v2" || cfg.JavLibrary != "/media/jav-v2" {
		t.Fatalf("legacy patch failed to update jav category: cat=%q field=%q", cfg.CategoryLibraryDir("jav"), cfg.JavLibrary)
	}
}

func TestDiagnosticsCacheMinDefaultsPatchAndBounds(t *testing.T) {
	def := DefaultConfig()
	if def.Engine.DiagnosticsCacheMin != 30 {
		t.Fatalf("DefaultConfig DiagnosticsCacheMin = %d, want 30", def.Engine.DiagnosticsCacheMin)
	}

	// Legacy JSON omitting diagnostics_cache_min unmarshaled onto DefaultConfig keeps 30.
	legacyCfg := DefaultConfig()
	if err := json.Unmarshal([]byte(`{"engine":{"poll_seconds":900}}`), &legacyCfg); err != nil {
		t.Fatalf("Unmarshal legacy JSON error = %v", err)
	}
	legacyCfg.Normalize()
	if legacyCfg.Engine.DiagnosticsCacheMin != 30 {
		t.Fatalf("legacy config DiagnosticsCacheMin = %d, want 30", legacyCfg.Engine.DiagnosticsCacheMin)
	}

	// Explicit 0 disables automatic cache usage and must be preserved across Normalize & ApplyUpdate.
	zero := 0
	legacyCfg.ApplyUpdate(AppConfigPatch{Engine: &EngineConfigPatch{DiagnosticsCacheMin: &zero}})
	if legacyCfg.Engine.DiagnosticsCacheMin != 0 {
		t.Fatalf("explicit 0 DiagnosticsCacheMin = %d, want 0", legacyCfg.Engine.DiagnosticsCacheMin)
	}
	var reloaded AppConfig = DefaultConfig()
	raw, _ := json.Marshal(legacyCfg)
	if err := json.Unmarshal(raw, &reloaded); err != nil {
		t.Fatalf("Unmarshal roundtrip error = %v", err)
	}
	reloaded.Normalize()
	if reloaded.Engine.DiagnosticsCacheMin != 0 {
		t.Fatalf("roundtrip explicit 0 DiagnosticsCacheMin = %d, want 0", reloaded.Engine.DiagnosticsCacheMin)
	}

	// Negative resets to 30; >1440 clamps to 1440.
	neg := -5
	reloaded.ApplyUpdate(AppConfigPatch{Engine: &EngineConfigPatch{DiagnosticsCacheMin: &neg}})
	if reloaded.Engine.DiagnosticsCacheMin != 30 {
		t.Fatalf("negative DiagnosticsCacheMin = %d, want 30", reloaded.Engine.DiagnosticsCacheMin)
	}
	over := 5000
	reloaded.ApplyUpdate(AppConfigPatch{Engine: &EngineConfigPatch{DiagnosticsCacheMin: &over}})
	if reloaded.Engine.DiagnosticsCacheMin != 1440 {
		t.Fatalf("clamped DiagnosticsCacheMin = %d, want 1440", reloaded.Engine.DiagnosticsCacheMin)
	}
}

func TestSecretClearingSentinelAllNineSecretsAndAutoOrganizeOffline(t *testing.T) {
	cfg := DefaultConfig()
	if !cfg.Engine.AutoOrganizeOffline {
		t.Fatal("expected AutoOrganizeOffline default true")
	}

	cfg.Cd2Token = "s-cd2"
	cfg.Cookies115 = "s-115"
	cfg.Translator.APIKey = "s-mt"
	cfg.TPDB.APIKey = "s-tpdb"
	cfg.Ai.APIKey = "s-ai"
	cfg.Notify.TelegramBotToken = "s-tg"
	cfg.Notify.BarkKey = "s-bark"
	cfg.Notify.WebhookSecret = "s-wh"
	cfg.Emby.APIKey = "s-emby"

	// Empty / whitespace strings still preserve all 9 secrets.
	emptyPatch := `{
		"cd2_token": "",
		"cookies_115": "  ",
		"translator": {"api_key": ""},
		"tpdb": {"api_key": "   "},
		"ai": {"api_key": ""},
		"notify": {"telegram_bot_token": "", "bark_key": " ", "webhook_secret": ""},
		"emby": {"api_key": ""},
		"engine": {"auto_organize_offline": false}
	}`
	var p1 AppConfigPatch
	if err := json.Unmarshal([]byte(emptyPatch), &p1); err != nil {
		t.Fatalf("unmarshal emptyPatch: %v", err)
	}
	cfg.ApplyUpdate(p1)
	if cfg.Cd2Token != "s-cd2" || cfg.Cookies115 != "s-115" || cfg.Translator.APIKey != "s-mt" ||
		cfg.TPDB.APIKey != "s-tpdb" || cfg.Ai.APIKey != "s-ai" || cfg.Notify.TelegramBotToken != "s-tg" ||
		cfg.Notify.BarkKey != "s-bark" || cfg.Notify.WebhookSecret != "s-wh" || cfg.Emby.APIKey != "s-emby" {
		t.Fatalf("empty strings must preserve all 9 secrets: %+v", cfg)
	}
	if cfg.Engine.AutoOrganizeOffline || cfg.ToPublic().Engine.AutoOrganizeOffline {
		t.Fatalf("expected AutoOrganizeOffline=false in config and ToPublic()")
	}

	// "__CLEAR__" sentinel (including surrounding whitespace) clears all 9 secrets to "".
	clearPatch := `{
		"cd2_token": "__CLEAR__",
		"cookies_115": " __CLEAR__ ",
		"translator": {"api_key": "__CLEAR__"},
		"tpdb": {"api_key": "__CLEAR__"},
		"ai": {"api_key": " __CLEAR__"},
		"notify": {
			"telegram_bot_token": "__CLEAR__",
			"bark_key": "__CLEAR__",
			"webhook_secret": "__CLEAR__ "
		},
		"emby": {"api_key": "__CLEAR__"},
		"engine": {"auto_organize_offline": true}
	}`
	var p2 AppConfigPatch
	if err := json.Unmarshal([]byte(clearPatch), &p2); err != nil {
		t.Fatalf("unmarshal clearPatch: %v", err)
	}
	cfg.ApplyUpdate(p2)
	if cfg.Cd2Token != "" || cfg.Cookies115 != "" || cfg.Translator.APIKey != "" ||
		cfg.TPDB.APIKey != "" || cfg.Ai.APIKey != "" || cfg.Notify.TelegramBotToken != "" ||
		cfg.Notify.BarkKey != "" || cfg.Notify.WebhookSecret != "" || cfg.Emby.APIKey != "" {
		t.Fatalf("__CLEAR__ failed to clear all 9 secrets: %+v", cfg)
	}
	pub := cfg.ToPublic()
	if pub.Cd2TokenSet || pub.Cookies115Set || pub.Translator.APIKeySet || pub.TPDB.APIKeySet ||
		pub.Ai.APIKeySet || pub.Notify.TelegramBotTokenSet || pub.Notify.BarkKeySet ||
		pub.Notify.WebhookSecretSet || pub.Emby.APIKeySet {
		t.Fatalf("expected all *_set flags false after __CLEAR__: %+v", pub)
	}
	if !cfg.Engine.AutoOrganizeOffline {
		t.Fatal("expected AutoOrganizeOffline updated back to true")
	}
}

func TestZeroValueDisablementAndNegativeFallback(t *testing.T) {
	cfg := DefaultConfig()
	zero := 0
	cfg.ApplyUpdate(AppConfigPatch{
		Engine: &EngineConfigPatch{
			SettleMinutes: &zero,
			OpDelayMinSec: &zero,
			OpDelayMaxSec: &zero,
			MinVideoMB:    &zero,
		},
		Emby: &EmbyConfigPatch{
			VerifyDelayMin: &zero,
		},
	})
	if cfg.Engine.SettleMinutes != 0 || cfg.Engine.OpDelayMinSec != 0 || cfg.Engine.OpDelayMaxSec != 0 ||
		cfg.Engine.MinVideoMB != 0 || cfg.Emby.VerifyDelayMin != 0 {
		t.Fatalf("zero disablement values were overwritten by Normalize: engine=%+v emby=%+v", cfg.Engine, cfg.Emby)
	}

	// Roundtrip through JSON onto DefaultConfig (simulating db.LoadConfig) preserves explicit 0s.
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	reloaded := DefaultConfig()
	if err := json.Unmarshal(raw, &reloaded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	reloaded.Normalize()
	if reloaded.Engine.SettleMinutes != 0 || reloaded.Engine.OpDelayMinSec != 0 || reloaded.Engine.OpDelayMaxSec != 0 ||
		reloaded.Engine.MinVideoMB != 0 || reloaded.Emby.VerifyDelayMin != 0 {
		t.Fatalf("roundtrip lost explicit 0 values: engine=%+v emby=%+v", reloaded.Engine, reloaded.Emby)
	}

	// Negative values reset to defaults.
	neg := -1
	reloaded.ApplyUpdate(AppConfigPatch{
		Engine: &EngineConfigPatch{
			SettleMinutes: &neg,
			OpDelayMinSec: &neg,
			OpDelayMaxSec: &neg,
			MinVideoMB:    &neg,
		},
		Emby: &EmbyConfigPatch{
			VerifyDelayMin: &neg,
		},
	})
	if reloaded.Engine.SettleMinutes != 10 || reloaded.Engine.OpDelayMinSec != 3 || reloaded.Engine.OpDelayMaxSec != 8 ||
		reloaded.Engine.MinVideoMB != 50 || reloaded.Emby.VerifyDelayMin != 5 {
		t.Fatalf("negative values did not fall back to defaults: engine=%+v emby=%+v", reloaded.Engine, reloaded.Emby)
	}
}

func TestV2ConfigLocalBackendArtworkSyncAndMigration(t *testing.T) {
	// 1. BackendLocal + LocalRoot Configured() & Normalize()
	cfg := DefaultConfig()
	cfg.Backend = " LOCAL "
	cfg.LocalRoot = "  /media/local_root  "
	cfg.JavInbox = "/inbox/jav"
	cfg.JavLibrary = "/library/jav"
	cfg.Normalize()
	if cfg.Backend != BackendLocal || cfg.LocalRoot != "/media/local_root" {
		t.Fatalf("unexpected local backend normalize: backend=%q root=%q", cfg.Backend, cfg.LocalRoot)
	}
	if !cfg.Configured() {
		t.Fatal("expected BackendLocal with LocalRoot and jav route to be Configured()")
	}
	cfg.LocalRoot = ""
	if cfg.Configured() {
		t.Fatal("expected BackendLocal without LocalRoot to be unconfigured")
	}
	if !cfg.Engine.ProtectUnknownFiles || cfg.Engine.PreviewBeforeLive {
		t.Fatalf("unexpected v2 Engine defaults: %+v", cfg.Engine)
	}

	// 2. All 12 built-in providers present by default
	expectedProviders := []string{
		"FANZA", "JAVDB", "JAVBUS", "AVBASE", "FC2", "MGS",
		"1PONDO", "CARIBBEANCOM", "HEYZO", "TPDB", "STASHDB", "LOCAL_NFO",
	}
	for _, id := range expectedProviders {
		if _, ok := cfg.Scraper.Providers[id]; !ok {
			t.Fatalf("missing default builtin provider %q", id)
		}
	}

	// 3. Migrate v1 scraper, AI, TPDB, and cover settings from JSON.
	legacyJSON := `{
		"backend": "cd2",
		"categories": [
			{"id": "jav", "name": "日区", "enabled": true, "pipeline": "scrape", "scraper": "metatube", "library_dir": "/lib/jav"}
		],
		"metatube": {
			"enabled": true,
			"base_url": "http://legacy:8080",
			"timeout_sec": 65,
			"translate_title": true,
			"translate_target": "zh-TW",
			"provider_priority": ["JAVDB", "FANZA"],
			"on_scrape_fail": "skip"
		},
		"ai": {
			"enabled": true,
			"base_url": "https://api.example.com/v1",
			"api_key": "sk-legacy-ai",
			"model": "gpt-4o-mini"
		},
		"tpdb": {
			"enabled": true,
			"api_key": "tpdb-legacy-key"
		},
		"cover": {
			"enabled": false,
			"mode": "both",
			"local_strm_root": "/strm_legacy",
			"generate_fanart": false,
			"generate_nfo": true
		}
	}`
	migrated := DefaultConfig()
	if err := json.Unmarshal([]byte(legacyJSON), &migrated); err != nil {
		t.Fatalf("unmarshal legacy JSON: %v", err)
	}
	migrated.Normalize()

	if migrated.Categories[0].Scraper != ScraperBuiltin {
		t.Fatalf("expected legacy category scraper to map to builtin, got %q", migrated.Categories[0].Scraper)
	}
	if migrated.Scraper.TimeoutSec != 65 || migrated.Scraper.OnScrapeFail != OnScrapeFailSkip {
		t.Fatalf("legacy scraper settings not migrated to Scraper: %+v", migrated.Scraper)
	}
	if !slices.Equal(migrated.Scraper.ProviderPriority, []string{"JAVDB", "FANZA"}) {
		t.Fatalf("legacy ProviderPriority not migrated: %v", migrated.Scraper.ProviderPriority)
	}
	if !migrated.Translator.Enabled || migrated.Translator.APIKey != "sk-legacy-ai" || migrated.Translator.TargetLang != "zh-TW" || migrated.Translator.Model != "gpt-4o-mini" {
		t.Fatalf("legacy AI and scraper settings not migrated to Translator: %+v", migrated.Translator)
	}
	if !migrated.Scraper.Providers["TPDB"].Enabled || migrated.Scraper.Providers["TPDB"].APIKey != "tpdb-legacy-key" {
		t.Fatalf("legacy TPDB settings not synced to Scraper.Providers[TPDB]: %+v", migrated.Scraper.Providers["TPDB"])
	}
	if migrated.Artwork.Enabled || migrated.Artwork.Mode != ArtworkModeBoth || migrated.Artwork.MetadataRoot != "/strm_legacy" || migrated.Artwork.DownloadFanart || !migrated.Artwork.GenerateNFO {
		t.Fatalf("legacy Cover settings not synced to Artwork: %+v", migrated.Artwork)
	}
	// Re-persisting the migrated config must drop the legacy block, and reloading must be stable.
	reRaw, err := json.Marshal(migrated)
	if err != nil {
		t.Fatalf("marshal migrated config: %v", err)
	}
	if strings.Contains(string(reRaw), `"metatube"`) || strings.Contains(string(reRaw), "http://legacy:8080") {
		t.Fatalf("unexpected legacy scraper data in migrated config: %s", reRaw)
	}
	var reloaded AppConfig
	if err := json.Unmarshal(reRaw, &reloaded); err != nil {
		t.Fatalf("unmarshal re-persisted config: %v", err)
	}
	reloaded.Normalize()
	if reloaded.Scraper.TimeoutSec != 65 || reloaded.Translator.TargetLang != "zh-TW" || reloaded.Categories[0].Scraper != ScraperBuiltin {
		t.Fatalf("reloaded migrated config drifted: scraper=%+v translator=%+v", reloaded.Scraper, reloaded.Translator)
	}

	// 4. Patching Artwork does NOT overwrite Cover & explicit __CLEAR__ on Translator does not resurrect Ai key
	metaMode := ArtworkModeMetadataDir
	metaRoot := "/meta_dir"
	nfoFalse := false
	clearTok := ClearSecretSentinel
	migrated.ApplyUpdate(AppConfigPatch{
		Artwork: &ArtworkConfigPatch{
			Mode:         &metaMode,
			MetadataRoot: &metaRoot,
			GenerateNFO:  &nfoFalse,
		},
		Translator: &TranslatorConfigPatch{
			APIKey: &clearTok,
		},
	})
	if migrated.Artwork.Mode != ArtworkModeMetadataDir || migrated.Artwork.MetadataRoot != "/meta_dir" || migrated.Artwork.GenerateNFO {
		t.Fatalf("Artwork patch failed: artwork=%+v", migrated.Artwork)
	}
	if migrated.Cover.Mode != CoverModeBoth || migrated.Cover.LocalStrmRoot != "/strm_legacy" || !migrated.Cover.GenerateNfo {
		t.Fatalf("Artwork patch must not silently overwrite Cover: artwork=%+v cover=%+v", migrated.Artwork, migrated.Cover)
	}
	if migrated.Translator.APIKey != "" {
		t.Fatalf("expected Translator.APIKey cleared cleanly, got %q", migrated.Translator.APIKey)
	}
}

func TestV2SecretsMaskingRedactionPatchAndCategoryExtensions(t *testing.T) {
	cfg := DefaultConfig()
	p := cfg.Scraper.Providers["JAVDB"]
	p.APIKey = "javdb-apikey-1111"
	p.Token = "javdb-token-2222"
	p.Cookie = "javdb-cookie-3333"
	cfg.Scraper.Providers["JAVDB"] = p
	cfg.Translator.APIKey = "trans-key-4444"
	cfg.Subtitle.GitHubToken = "ghp-key-5555"
	cfg.OpenAPI.WebhookSecret = "openapi-wh-6666"

	wm := true
	sub := false
	cfg.Categories[0].OrganizeMode = "hardlink"
	cfg.Categories[0].ScraperProviders = []string{"fanza", "javdb"}
	cfg.Categories[0].WatermarkOverride = &wm
	cfg.Categories[0].SubtitleEnabled = &sub
	cfg.Categories[0].WatchEnabled = true
	cfg.Categories[0].WatchIntervalSec = 120
	cfg.Normalize()

	if cfg.Categories[0].OrganizeMode != OrganizeModeHardlink || !slices.Equal(cfg.Categories[0].ScraperProviders, []string{"FANZA", "JAVDB"}) {
		t.Fatalf("unexpected normalized category extensions: %+v", cfg.Categories[0])
	}

	pub := cfg.ToPublic()
	if !pub.Scraper.Providers["JAVDB"].APIKeySet || pub.Scraper.Providers["JAVDB"].APIKeyMasked != "••••••1111" ||
		!pub.Scraper.Providers["JAVDB"].TokenSet || pub.Scraper.Providers["JAVDB"].TokenMasked != "••••••2222" ||
		!pub.Scraper.Providers["JAVDB"].CookieSet || pub.Scraper.Providers["JAVDB"].CookieMasked != "••••••3333" {
		t.Fatalf("unexpected public provider masking: %+v", pub.Scraper.Providers["JAVDB"])
	}
	if !pub.Translator.APIKeySet || pub.Translator.APIKeyMasked != "••••••4444" ||
		!pub.Subtitle.GitHubTokenSet || pub.Subtitle.GitHubTokenMasked != "••••••5555" ||
		!pub.OpenAPI.WebhookSecretSet || pub.OpenAPI.WebhookSecretMasked != "••••••6666" {
		t.Fatalf("unexpected v2 secret masking: trans=%+v sub=%+v openapi=%+v", pub.Translator, pub.Subtitle, pub.OpenAPI)
	}

	raw, err := json.Marshal(pub)
	if err != nil {
		t.Fatalf("marshal PublicAppConfig: %v", err)
	}
	for _, secret := range []string{
		"javdb-apikey-1111", "javdb-token-2222", "javdb-cookie-3333",
		"trans-key-4444", "ghp-key-5555", "openapi-wh-6666",
	} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("secret %q leaked into PublicAppConfig JSON", secret)
		}
	}

	redacted := cfg.RedactedCopy()
	if redacted.Scraper.Providers["JAVDB"].APIKey != "" ||
		redacted.Scraper.Providers["JAVDB"].Token != "" ||
		redacted.Scraper.Providers["JAVDB"].Cookie != "" ||
		redacted.Translator.APIKey != "" ||
		redacted.Subtitle.GitHubToken != "" ||
		redacted.OpenAPI.WebhookSecret != "" {
		t.Fatalf("RedactedCopy did not clear all v2 secrets")
	}
	// Mutating redacted category pointers/slices must not affect original cfg
	*redacted.Categories[0].WatermarkOverride = false
	redacted.Categories[0].ScraperProviders[0] = "MUTATED"
	if !*cfg.Categories[0].WatermarkOverride || cfg.Categories[0].ScraperProviders[0] != "FANZA" {
		t.Fatalf("RedactedCopy shared category slices/pointers with original")
	}

	// Empty secret patch preserves, __CLEAR__ clears
	emptyPatch := `{
		"scraper": {"providers": {"JAVDB": {"api_key": "", "token": " ", "cookie": ""}}},
		"translator": {"api_key": ""},
		"subtitle": {"github_token": " "},
		"openapi": {"webhook_secret": ""},
		"replacement": {"enabled": true, "min_size_gain_pct": 15}
	}`
	var p1 AppConfigPatch
	if err := json.Unmarshal([]byte(emptyPatch), &p1); err != nil {
		t.Fatalf("unmarshal v2 emptyPatch: %v", err)
	}
	cfg.ApplyUpdate(p1)
	if cfg.Scraper.Providers["JAVDB"].Cookie != "javdb-cookie-3333" || cfg.Translator.APIKey != "trans-key-4444" ||
		cfg.Subtitle.GitHubToken != "ghp-key-5555" || cfg.OpenAPI.WebhookSecret != "openapi-wh-6666" {
		t.Fatalf("empty v2 secret patch overwrote secrets")
	}
	if !cfg.Replacement.Enabled || cfg.Replacement.MinSizeGainPct != 15 {
		t.Fatalf("unexpected Replacement state: %+v", cfg.Replacement)
	}

	clearPatch := `{
		"scraper": {"providers": {"JAVDB": {"api_key": "__CLEAR__", "token": "__CLEAR__", "cookie": "__CLEAR__"}}},
		"translator": {"api_key": "__CLEAR__"},
		"subtitle": {"github_token": "__CLEAR__"},
		"openapi": {"webhook_secret": "__CLEAR__"}
	}`
	var p2 AppConfigPatch
	if err := json.Unmarshal([]byte(clearPatch), &p2); err != nil {
		t.Fatalf("unmarshal v2 clearPatch: %v", err)
	}
	cfg.ApplyUpdate(p2)
	if cfg.Scraper.Providers["JAVDB"].APIKey != "" || cfg.Scraper.Providers["JAVDB"].Token != "" ||
		cfg.Scraper.Providers["JAVDB"].Cookie != "" || cfg.Translator.APIKey != "" ||
		cfg.Subtitle.GitHubToken != "" || cfg.OpenAPI.WebhookSecret != "" {
		t.Fatalf("__CLEAR__ failed to clear v2 secrets")
	}
}

func TestRedactionProxyHeadersExtraAndDualSectionSync(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Scraper.ProxyURL = "http://proxyuser:proxypass99@127.0.0.1:7890"
	cfg.Notify.ProxyURL = "socks5://notifyuser:notifypass88@127.0.0.1:1080"
	p := cfg.Scraper.Providers["JAVDB"]
	p.Headers = map[string]string{
		"Authorization":       "Bearer header-secret-1234",
		"Cookie":              "session=cookie-secret-5678",
		"Proxy-Authorization": "Basic cHJveHk6c2VjcmV0",
		"X-Custom-Token":      "tok-9999",
		"User-Agent":          "KuraKeepTest/1.0",
	}
	p.Extra = map[string]string{
		"api_base":   "https://mirror.example.com",
		"api_secret": "extra-secret-abcd",
		"api_key":    "extra-key-efgh",
		"auth_token": "extra-token-ijkl",
	}
	cfg.Scraper.Providers["JAVDB"] = p
	cfg.Scraper.CustomPlugins = []CustomPluginConfig{{
		ID:      "custom1",
		Name:    "Custom One",
		Enabled: true,
		Kind:    "json_rule",
		BaseURL: "https://plugin.example.com",
		Headers: map[string]string{
			"Authorization": "Bearer plug-auth-1111",
			"X-API-Key":     "plug-key-2222",
			"Accept":        "application/json",
		},
	}}

	redacted := cfg.RedactedCopy()
	if strings.Contains(redacted.Scraper.ProxyURL, "proxypass99") || strings.Contains(redacted.Scraper.ProxyURL, "proxyuser") {
		t.Fatalf("RedactedCopy leaked Scraper.ProxyURL credentials: %q", redacted.Scraper.ProxyURL)
	}
	if redacted.Scraper.ProxyURL != "http://127.0.0.1:7890" {
		t.Fatalf("RedactedCopy unexpected Scraper.ProxyURL = %q", redacted.Scraper.ProxyURL)
	}
	if strings.Contains(redacted.Notify.ProxyURL, "notifypass88") || strings.Contains(redacted.Notify.ProxyURL, "notifyuser") {
		t.Fatalf("RedactedCopy leaked Notify.ProxyURL credentials: %q", redacted.Notify.ProxyURL)
	}
	for _, secret := range []string{"header-secret-1234", "cookie-secret-5678", "cHJveHk6c2VjcmV0", "tok-9999", "extra-secret-abcd", "extra-key-efgh", "extra-token-ijkl", "plug-auth-1111", "plug-key-2222"} {
		b, _ := json.Marshal(redacted)
		if strings.Contains(string(b), secret) {
			t.Fatalf("RedactedCopy leaked secret %q in %s", secret, string(b))
		}
	}
	if redacted.Scraper.Providers["JAVDB"].Headers["User-Agent"] != "KuraKeepTest/1.0" ||
		redacted.Scraper.Providers["JAVDB"].Extra["api_base"] != "https://mirror.example.com" ||
		redacted.Scraper.CustomPlugins[0].Headers["Accept"] != "application/json" {
		t.Fatalf("RedactedCopy cleared non-secret headers/extra: %+v %+v", redacted.Scraper.Providers["JAVDB"], redacted.Scraper.CustomPlugins[0])
	}

	pub := cfg.ToPublic()
	if strings.Contains(pub.Scraper.ProxyURL, "proxypass99") || !strings.Contains(pub.Scraper.ProxyURL, "127.0.0.1:7890") {
		t.Fatalf("ToPublic Scraper.ProxyURL invalid: %q", pub.Scraper.ProxyURL)
	}
	if strings.Contains(pub.Notify.ProxyURL, "notifypass88") || !strings.Contains(pub.Notify.ProxyURL, "127.0.0.1:1080") {
		t.Fatalf("ToPublic Notify.ProxyURL invalid: %q", pub.Notify.ProxyURL)
	}
	for _, secret := range []string{"proxypass99", "notifypass88", "header-secret-1234", "cookie-secret-5678", "cHJveHk6c2VjcmV0", "tok-9999", "extra-secret-abcd", "extra-key-efgh", "extra-token-ijkl", "plug-auth-1111", "plug-key-2222"} {
		b, _ := json.Marshal(pub)
		if strings.Contains(string(b), secret) {
			t.Fatalf("ToPublic leaked secret %q in %s", secret, string(b))
		}
	}
	if pub.Scraper.Providers["JAVDB"].Headers["User-Agent"] != "KuraKeepTest/1.0" ||
		pub.Scraper.Providers["JAVDB"].Extra["api_base"] != "https://mirror.example.com" {
		t.Fatalf("ToPublic lost non-secret headers/extra")
	}

	// Saving masked values returned by ToPublic must preserve original proxy passwords & sensitive headers/extra.
	pubJavdb := pub.Scraper.Providers["JAVDB"]
	roundTrip := cfg.Clone()
	roundTrip.ApplyUpdate(AppConfigPatch{
		Scraper: &ScraperConfigPatch{
			ProxyURL:      &pub.Scraper.ProxyURL,
			CustomPlugins: &pub.Scraper.CustomPlugins,
			Providers: &map[string]ProviderConfigPatch{
				"JAVDB": {
					Headers: &pubJavdb.Headers,
					Extra:   &pubJavdb.Extra,
				},
			},
		},
		Notify: &NotifyConfigPatch{
			ProxyURL: &pub.Notify.ProxyURL,
		},
	})
	if roundTrip.Scraper.ProxyURL != cfg.Scraper.ProxyURL || roundTrip.Notify.ProxyURL != cfg.Notify.ProxyURL {
		t.Fatalf("masked proxy round-trip clobbered credentials: scraper=%q notify=%q", roundTrip.Scraper.ProxyURL, roundTrip.Notify.ProxyURL)
	}
	if roundTrip.Scraper.Providers["JAVDB"].Headers["Authorization"] != "Bearer header-secret-1234" ||
		roundTrip.Scraper.Providers["JAVDB"].Extra["api_secret"] != "extra-secret-abcd" ||
		roundTrip.Scraper.CustomPlugins[0].Headers["Authorization"] != "Bearer plug-auth-1111" {
		t.Fatalf("masked headers/extra round-trip clobbered secrets: %+v %+v", roundTrip.Scraper.Providers["JAVDB"], roundTrip.Scraper.CustomPlugins[0])
	}

	// Dual-section patch: explicit fields on BOTH Artwork and Cover are preserved independently without mutual overwrite,
	// while Scraper.Providers["TPDB"] still wins over legacy TPDB.
	syncCfg := DefaultConfig()
	coverEnabled := false
	coverMode := CoverModeLocalStrm
	coverRoot := "/old/cover"
	coverFanart := false
	coverNfo := false

	artEnabled := true
	artMode := ArtworkModeCloud
	artRoot := "/new/artwork"
	artFanart := true
	artNfo := true

	tpdbEnabled := false
	tpdbBase := "https://old.tpdb.example"
	tpdbKey := "old-tpdb-key"
	tpdbTimeout := 10

	scrTPDBEnabled := true
	scrTPDBBase := "https://new.tpdb.example"
	scrTPDBKey := "new-scraper-tpdb-key"
	scrTPDBTimeout := 45

	syncCfg.ApplyUpdate(AppConfigPatch{
		Cover: &CoverConfigPatch{
			Enabled:        &coverEnabled,
			Mode:           &coverMode,
			LocalStrmRoot:  &coverRoot,
			GenerateFanart: &coverFanart,
			GenerateNfo:    &coverNfo,
		},
		Artwork: &ArtworkConfigPatch{
			Enabled:        &artEnabled,
			Mode:           &artMode,
			MetadataRoot:   &artRoot,
			DownloadFanart: &artFanart,
			GenerateNFO:    &artNfo,
		},
		TPDB: &TPDBConfigPatch{
			Enabled:    &tpdbEnabled,
			BaseURL:    &tpdbBase,
			APIKey:     &tpdbKey,
			TimeoutSec: &tpdbTimeout,
		},
		Scraper: &ScraperConfigPatch{
			Providers: &map[string]ProviderConfigPatch{
				"TPDB": {
					Enabled:    &scrTPDBEnabled,
					BaseURL:    &scrTPDBBase,
					APIKey:     &scrTPDBKey,
					TimeoutSec: &scrTPDBTimeout,
				},
			},
		},
	})
	if syncCfg.Cover.Enabled || syncCfg.Cover.Mode != CoverModeLocalStrm || syncCfg.Cover.LocalStrmRoot != "/old/cover" || syncCfg.Cover.GenerateFanart || syncCfg.Cover.GenerateNfo {
		t.Fatalf("explicit Cover fields must not be overwritten by Artwork in dual patch: cover=%+v artwork=%+v", syncCfg.Cover, syncCfg.Artwork)
	}
	if !syncCfg.Artwork.Enabled || syncCfg.Artwork.Mode != ArtworkModeCloud || syncCfg.Artwork.MetadataRoot != "/new/artwork" || !syncCfg.Artwork.DownloadFanart || !syncCfg.Artwork.GenerateNFO {
		t.Fatalf("explicit Artwork fields must not be overwritten by Cover in dual patch: cover=%+v artwork=%+v", syncCfg.Cover, syncCfg.Artwork)
	}
	if !syncCfg.TPDB.Enabled || syncCfg.TPDB.BaseURL != "https://new.tpdb.example" || syncCfg.TPDB.APIKey != "new-scraper-tpdb-key" || syncCfg.TPDB.TimeoutSec != 45 {
		t.Fatalf("Scraper.Providers[TPDB] did not win over TPDB in dual patch: tpdb=%+v scr=%+v", syncCfg.TPDB, syncCfg.Scraper.Providers["TPDB"])
	}
}

func TestApplyUpdateDisjointDualSectionSync(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Cover.GenerateNfo = false
	bTrue := true
	bFalse := false
	localRoot := "/disjoint/strm"
	tpdbBase := "https://disjoint.tpdb.example"
	tpdbTimeout := 55
	tpdbKey := "tpdb-disjoint-secret"

	cfg.ApplyUpdate(AppConfigPatch{
		Cover: &CoverConfigPatch{
			GenerateFanart: &bFalse,
			LocalStrmRoot:  &localRoot,
		},
		Artwork: &ArtworkConfigPatch{
			DownloadTrailer: &bTrue,
			GenerateNFO:     &bTrue,
		},
		TPDB: &TPDBConfigPatch{
			BaseURL:    &tpdbBase,
			TimeoutSec: &tpdbTimeout,
		},
		Scraper: &ScraperConfigPatch{
			Providers: &map[string]ProviderConfigPatch{
				"TPDB": {
					Enabled: &bTrue,
					APIKey:  &tpdbKey,
				},
			},
		},
	})

	// Cover and Artwork are completely independent in both directions.
	if cfg.Cover.GenerateFanart || !cfg.Artwork.DownloadFanart {
		t.Fatalf("expected Cover.GenerateFanart=false without mutating Artwork.DownloadFanart=true, got cover=%v artwork=%v", cfg.Cover.GenerateFanart, cfg.Artwork.DownloadFanart)
	}
	if cfg.Cover.LocalStrmRoot != localRoot || cfg.Artwork.MetadataRoot != "" {
		t.Fatalf("expected Cover.LocalStrmRoot=%q without mutating Artwork.MetadataRoot, got cover=%q artwork=%q", localRoot, cfg.Cover.LocalStrmRoot, cfg.Artwork.MetadataRoot)
	}
	if !cfg.Artwork.DownloadTrailer || !cfg.Artwork.GenerateNFO || cfg.Cover.GenerateNfo {
		t.Fatalf("expected Artwork.GenerateNFO=true without mutating Cover.GenerateNfo=false, got trailer=%v artwork_nfo=%v cover_nfo=%v", cfg.Artwork.DownloadTrailer, cfg.Artwork.GenerateNFO, cfg.Cover.GenerateNfo)
	}

	// Cover-only patch MUST NEVER touch Artwork.
	onlyCoverMode := CoverModeCloud
	onlyCoverRoot := "/cover_only_root"
	cfg.ApplyUpdate(AppConfigPatch{
		Cover: &CoverConfigPatch{
			Enabled:        &bFalse,
			Mode:           &onlyCoverMode,
			LocalStrmRoot:  &onlyCoverRoot,
			GenerateFanart: &bFalse,
			GenerateNfo:    &bFalse,
		},
	})
	if !cfg.Artwork.Enabled || cfg.Artwork.Mode != ArtworkModeLocalStrm || cfg.Artwork.MetadataRoot != "" || !cfg.Artwork.DownloadFanart || !cfg.Artwork.GenerateNFO {
		t.Fatalf("cover-only patch mutated Artwork: artwork=%+v cover=%+v", cfg.Artwork, cfg.Cover)
	}

	// Artwork-only incremental patch MUST NEVER touch Cover.
	onlyArtMode := ArtworkModeMetadataDir
	onlyArtRoot := "/artwork_only_root"
	cfg.ApplyUpdate(AppConfigPatch{
		Artwork: &ArtworkConfigPatch{
			Enabled:        &bFalse,
			Mode:           &onlyArtMode,
			MetadataRoot:   &onlyArtRoot,
			DownloadFanart: &bFalse,
			GenerateNFO:    &bFalse,
		},
	})
	if cfg.Artwork.Enabled || cfg.Artwork.Mode != ArtworkModeMetadataDir || cfg.Artwork.MetadataRoot != onlyArtRoot || cfg.Artwork.DownloadFanart || cfg.Artwork.GenerateNFO {
		t.Fatalf("artwork-only patch failed: artwork=%+v", cfg.Artwork)
	}
	if cfg.Cover.Enabled || cfg.Cover.Mode != CoverModeCloud || cfg.Cover.LocalStrmRoot != onlyCoverRoot || cfg.Cover.GenerateFanart || cfg.Cover.GenerateNfo {
		t.Fatalf("artwork-only patch mutated Cover: cover=%+v artwork=%+v", cfg.Cover, cfg.Artwork)
	}

	// Disjoint fields from both TPDB and Scraper.Providers["TPDB"] must persist and mirror accurately.
	scrTPDB := cfg.Scraper.Providers["TPDB"]
	if !cfg.TPDB.Enabled || !scrTPDB.Enabled {
		t.Fatalf("expected TPDB enabled across both structs, got tpdb=%v scr=%v", cfg.TPDB.Enabled, scrTPDB.Enabled)
	}
	if cfg.TPDB.BaseURL != tpdbBase || scrTPDB.BaseURL != tpdbBase {
		t.Fatalf("expected BaseURL=%q synced across both structs, got tpdb=%q scr=%q", tpdbBase, cfg.TPDB.BaseURL, scrTPDB.BaseURL)
	}
	if cfg.TPDB.TimeoutSec != tpdbTimeout || scrTPDB.TimeoutSec != tpdbTimeout {
		t.Fatalf("expected TimeoutSec=%d synced across both structs, got tpdb=%d scr=%d", tpdbTimeout, cfg.TPDB.TimeoutSec, scrTPDB.TimeoutSec)
	}
	if cfg.TPDB.APIKey != tpdbKey || scrTPDB.APIKey != tpdbKey {
		t.Fatalf("expected APIKey synced across both structs, got tpdb=%q scr=%q", cfg.TPDB.APIKey, scrTPDB.APIKey)
	}
}

func TestMaskedProxyURLEndpointChangeAndCustomTranslatorFields(t *testing.T) {
	// 1. Cross-origin (scheme / host / port) or username mismatch carrying "******" MUST NEVER leak stored password or persist "******".
	origScraper := "http://proxyuser:realPass88@127.0.0.1:7890"
	origNotify := "http://tokenSecretOnly@127.0.0.1:8080"
	crossOriginCases := []struct {
		name     string
		current  string
		incoming string
		want     string
	}{
		{
			name:     "scheme_and_host_changed",
			current:  origScraper,
			incoming: "socks5://proxyuser:******@192.168.1.10:1080",
			want:     "socks5://proxyuser@192.168.1.10:1080",
		},
		{
			name:     "scheme_only_changed",
			current:  origScraper,
			incoming: "https://proxyuser:******@127.0.0.1:7890",
			want:     "https://proxyuser@127.0.0.1:7890",
		},
		{
			name:     "host_only_changed",
			current:  origScraper,
			incoming: "http://proxyuser:******@evil.attacker:7890",
			want:     "http://proxyuser@evil.attacker:7890",
		},
		{
			name:     "port_only_changed",
			current:  origScraper,
			incoming: "http://proxyuser:******@127.0.0.1:7891",
			want:     "http://proxyuser@127.0.0.1:7891",
		},
		{
			name:     "username_changed_same_origin",
			current:  origScraper,
			incoming: "http://otheruser:******@127.0.0.1:7890",
			want:     "http://otheruser@127.0.0.1:7890",
		},
		{
			name:     "token_only_cross_origin",
			current:  origNotify,
			incoming: "socks5://******@192.168.1.20:1081",
			want:     "socks5://192.168.1.20:1081",
		},
		{
			name:     "token_sentinel_against_user_pass_same_origin",
			current:  origScraper,
			incoming: "http://******@127.0.0.1:7890",
			want:     "http://127.0.0.1:7890",
		},
		{
			name:     "same_origin_path_change_preserves_password",
			current:  origScraper,
			incoming: "http://proxyuser:******@127.0.0.1:7890/v2",
			want:     "http://proxyuser:realPass88@127.0.0.1:7890/v2",
		},
		{
			name:     "same_origin_token_only_path_change_preserves_token",
			current:  origNotify,
			incoming: "http://******@127.0.0.1:8080/sub",
			want:     "http://tokenSecretOnly@127.0.0.1:8080/sub",
		},
		{
			name:     "default_port_normalized_http_80",
			current:  "http://proxyuser:realPass88@proxy.local:80",
			incoming: "http://proxyuser:******@PROXY.LOCAL/path",
			want:     "http://proxyuser:realPass88@PROXY.LOCAL/path",
		},
		{
			name:     "default_port_normalized_socks5_1080",
			current:  "socks5://proxyuser:realPass88@proxy.local:1080",
			incoming: "socks5://proxyuser:******@proxy.local",
			want:     "socks5://proxyuser:realPass88@proxy.local:1080",
		},
		{
			name:     "non_default_port_differs_from_default",
			current:  "http://proxyuser:realPass88@proxy.local:8080",
			incoming: "http://proxyuser:******@proxy.local",
			want:     "http://proxyuser@proxy.local",
		},
		{
			name:     "switch_to_passwordless_proxy",
			current:  origScraper,
			incoming: "http://127.0.0.1:7890",
			want:     "http://127.0.0.1:7890",
		},
		{
			name:     "clear_password_keep_username",
			current:  origScraper,
			incoming: "http://proxyuser@127.0.0.1:7890",
			want:     "http://proxyuser@127.0.0.1:7890",
		},
		{
			name:     "clear_sentinel",
			current:  origScraper,
			incoming: ClearSecretSentinel,
			want:     "",
		},
	}
	for _, tc := range crossOriginCases {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveMaskedProxyURL(tc.incoming, tc.current)
			if got != tc.want {
				t.Fatalf("resolveMaskedProxyURL(%q, %q) = %q, want %q", tc.incoming, tc.current, got, tc.want)
			}
			if strings.Contains(got, maskedProxyPasswordSentinel) {
				t.Fatalf("literal masked sentinel persisted: %q", got)
			}
		})
	}

	// Verify MergeImportedProxyURL blocks cross-host leak while preserving same-origin redacted/masked imports.
	if got := MergeImportedProxyURL("http://proxyuser:******@evil.example:7890", origScraper); got != "http://proxyuser@evil.example:7890" {
		t.Fatalf("MergeImportedProxyURL leaked password across hosts: %q", got)
	}
	if got := MergeImportedProxyURL("http://proxy.local", "http://proxyuser:realPass88@proxy.local:80"); got != "http://proxyuser:realPass88@proxy.local:80" {
		t.Fatalf("MergeImportedProxyURL failed default-port redacted match: %q", got)
	}
	if got := MergeImportedProxyURL("http://proxyuser:******@127.0.0.1:7890/next", origScraper); got != "http://proxyuser:realPass88@127.0.0.1:7890/next" {
		t.Fatalf("MergeImportedProxyURL failed same-origin path update: %q", got)
	}
	if got := MergeImportedProxyURL(ClearSecretSentinel, origScraper); got != "" {
		t.Fatalf("MergeImportedProxyURL failed __CLEAR__: %q", got)
	}

	cfg := DefaultConfig()
	cfg.Scraper.ProxyURL = origScraper
	cfg.Notify.ProxyURL = origNotify

	// Patching proxy host/scheme with masked sentinel strips sentinel instead of copying old secret.
	newScraperProxy := "socks5://proxyuser:******@192.168.1.10:1080"
	newNotifyProxy := "socks5://******@192.168.1.20:1081"
	cfg.ApplyUpdate(AppConfigPatch{
		Scraper: &ScraperConfigPatch{ProxyURL: &newScraperProxy},
		Notify:  &NotifyConfigPatch{ProxyURL: &newNotifyProxy},
	})
	if cfg.Scraper.ProxyURL != "socks5://proxyuser@192.168.1.10:1080" {
		t.Fatalf("Scraper.ProxyURL leaked real password or wrote sentinel: %q", cfg.Scraper.ProxyURL)
	}
	if cfg.Notify.ProxyURL != "socks5://192.168.1.20:1081" {
		t.Fatalf("Notify.ProxyURL leaked real token or wrote sentinel: %q", cfg.Notify.ProxyURL)
	}

	// Literal "******" with no existing stored password must NEVER be persisted as a password.
	fresh := DefaultConfig()
	badMasked := "http://bob:******@10.0.0.1:7890"
	fresh.ApplyUpdate(AppConfigPatch{
		Scraper: &ScraperConfigPatch{ProxyURL: &badMasked},
	})
	if strings.Contains(fresh.Scraper.ProxyURL, "******") {
		t.Fatalf("literal masked sentinel was persisted into Scraper.ProxyURL: %q", fresh.Scraper.ProxyURL)
	}

	// Custom translator 4 fields: patch, ToPublic masking, RedactedCopy, round-trip, and ImportFromConfig.
	prov := TranslatorCustom
	method := "post"
	bodyTpl := `{"q":"{{text}}","to":"{{target}}"}`
	respPath := "data.translated_text"
	headers := map[string]string{
		"Authorization": "Bearer custom-tr-secret-9999",
		"X-API-Key":     "key-secret-8888",
		"X-Custom-Mode": "fast",
	}
	cfg.ApplyUpdate(AppConfigPatch{
		Translator: &TranslatorConfigPatch{
			Provider:           &prov,
			CustomMethod:       &method,
			CustomHeaders:      &headers,
			CustomBodyTemplate: &bodyTpl,
			CustomResponsePath: &respPath,
		},
	})
	if cfg.Translator.CustomMethod != "POST" || cfg.Translator.CustomBodyTemplate != bodyTpl || cfg.Translator.CustomResponsePath != respPath {
		t.Fatalf("unexpected custom translator fields: %+v", cfg.Translator)
	}

	pub := cfg.ToPublic()
	if pub.Translator.CustomMethod != "POST" || pub.Translator.CustomBodyTemplate != bodyTpl || pub.Translator.CustomResponsePath != respPath {
		t.Fatalf("unexpected public custom translator fields: %+v", pub.Translator)
	}
	if pub.Translator.CustomHeaders["Authorization"] != MaskSecret("Bearer custom-tr-secret-9999") ||
		pub.Translator.CustomHeaders["X-API-Key"] != MaskSecret("key-secret-8888") ||
		pub.Translator.CustomHeaders["X-Custom-Mode"] != "fast" {
		t.Fatalf("unexpected public CustomHeaders masking: %+v", pub.Translator.CustomHeaders)
	}

	redacted := cfg.RedactedCopy()
	if redacted.Translator.CustomHeaders["Authorization"] != "" || redacted.Translator.CustomHeaders["X-API-Key"] != "" || redacted.Translator.CustomHeaders["X-Custom-Mode"] != "fast" {
		t.Fatalf("RedactedCopy failed to redact Translator.CustomHeaders properly: %+v", redacted.Translator.CustomHeaders)
	}

	// Round-tripping masked headers preserves originals.
	rt := cfg.Clone()
	rt.ApplyUpdate(AppConfigPatch{
		Translator: &TranslatorConfigPatch{
			CustomHeaders: &pub.Translator.CustomHeaders,
		},
	})
	if rt.Translator.CustomHeaders["Authorization"] != "Bearer custom-tr-secret-9999" || rt.Translator.CustomHeaders["X-API-Key"] != "key-secret-8888" {
		t.Fatalf("masked CustomHeaders round-trip clobbered secrets: %+v", rt.Translator.CustomHeaders)
	}

	// Importing redacted copy preserves existing sensitive custom headers.
	impTarget := cfg.Clone()
	impTarget.ImportFromConfig(redacted)
	if impTarget.Translator.CustomHeaders["Authorization"] != "Bearer custom-tr-secret-9999" || impTarget.Translator.CustomHeaders["X-API-Key"] != "key-secret-8888" {
		t.Fatalf("ImportFromConfig lost Translator.CustomHeaders secrets: %+v", impTarget.Translator.CustomHeaders)
	}
}

func TestCustomWatermarkRulesDefaultsNormalizeMatchAndPatch(t *testing.T) {
	cfg := DefaultConfig()
	if len(cfg.Artwork.WatermarkCustomRules) != 1 || cfg.Artwork.WatermarkCustomRules[0].Label != "LTX" || !cfg.Artwork.WatermarkCustomRules[0].Enabled {
		t.Fatalf("expected default enabled LTX rule, got %+v", cfg.Artwork.WatermarkCustomRules)
	}

	rules := append(cfg.Artwork.WatermarkCustomRules,
		CustomWatermarkRule{Label: "AI-UP", Keywords: []string{"AI修复", "4K-AI"}, Color: "#8b5cf6", Enabled: true},
		CustomWatermarkRule{Label: "OFF", Keywords: []string{"LTX"}, Color: "#EF4444", Enabled: false},
	)
	if got := MatchCustomWatermarkRules(rules, "489155.com@IPTD-535-LTX.mp4"); !slices.Equal(got, []string{"LTX"}) {
		t.Fatalf("expected LTX matched on IPTD-535-LTX, got %v", got)
	}
	if got := MatchCustomWatermarkRules(rules, "中文LTX破解"); !slices.Equal(got, []string{"LTX"}) {
		t.Fatalf("expected LTX matched with CJK boundaries, got %v", got)
	}
	if got := MatchCustomWatermarkRules(rules, "myLTXfoo.mp4"); len(got) != 0 {
		t.Fatalf("expected ASCII word boundary to ignore myLTXfoo, got %v", got)
	}
	if got := MatchCustomWatermarkRules(rules, "[AI修复] 经典作品"); !slices.Equal(got, []string{"AI-UP"}) {
		t.Fatalf("expected CJK keyword matched AI-UP, got %v", got)
	}

	colors := CustomWatermarkColorMap(rules)
	if colors["LTX"] != "#10B981" || colors["AI-UP"] != "#8B5CF6" {
		t.Fatalf("unexpected CustomWatermarkColorMap: %+v", colors)
	}

	// Explicit empty slice via patch must survive Normalize and JSON round-trip.
	empty := []CustomWatermarkRule{}
	cfg.ApplyUpdate(AppConfigPatch{
		Artwork: &ArtworkConfigPatch{
			WatermarkCustomRules: &empty,
		},
	})
	if cfg.Artwork.WatermarkCustomRules == nil || len(cfg.Artwork.WatermarkCustomRules) != 0 {
		t.Fatalf("expected explicit empty rules preserved, got %#v", cfg.Artwork.WatermarkCustomRules)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var reloaded AppConfig
	if err := json.Unmarshal(raw, &reloaded); err != nil {
		t.Fatal(err)
	}
	reloaded.Normalize()
	if reloaded.Artwork.WatermarkCustomRules == nil || len(reloaded.Artwork.WatermarkCustomRules) != 0 {
		t.Fatalf("expected empty rules preserved after JSON reload, got %#v", reloaded.Artwork.WatermarkCustomRules)
	}

	// Legacy JSON without watermark_custom_rules upgrades with default LTX rule.
	var legacy AppConfig
	legacy.Normalize()
	if len(legacy.Artwork.WatermarkCustomRules) != 1 || legacy.Artwork.WatermarkCustomRules[0].Label != "LTX" {
		t.Fatalf("expected nil custom rules normalized to default LTX, got %+v", legacy.Artwork.WatermarkCustomRules)
	}
}

func TestEmbyWebhookDeleteConfigDefaultsNormalizePublicAndPatch(t *testing.T) {
	// 1. Defaults
	cfg := DefaultConfig()
	if cfg.Emby.WebhookDeleteEnabled {
		t.Fatal("expected Emby.WebhookDeleteEnabled default false")
	}
	if cfg.Emby.WebhookDeleteMaxOps != 10 {
		t.Fatalf("expected Emby.WebhookDeleteMaxOps default 10, got %d", cfg.Emby.WebhookDeleteMaxOps)
	}

	// 2. Normalize clamping: 0 -> 10, negative -> 10, 200 -> 100, valid values preserved
	var zero AppConfig
	zero.Normalize()
	if zero.Emby.WebhookDeleteEnabled || zero.Emby.WebhookDeleteMaxOps != 10 {
		t.Fatalf("unexpected zero Emby webhook delete normalize: %+v", zero.Emby)
	}

	cfg.Emby.WebhookDeleteMaxOps = -3
	cfg.Normalize()
	if cfg.Emby.WebhookDeleteMaxOps != 10 {
		t.Fatalf("negative WebhookDeleteMaxOps = %d, want 10", cfg.Emby.WebhookDeleteMaxOps)
	}

	cfg.Emby.WebhookDeleteMaxOps = 200
	cfg.Normalize()
	if cfg.Emby.WebhookDeleteMaxOps != 100 {
		t.Fatalf("clamped WebhookDeleteMaxOps = %d, want 100", cfg.Emby.WebhookDeleteMaxOps)
	}

	cfg.Emby.WebhookDeleteMaxOps = 25
	cfg.Emby.WebhookDeleteEnabled = true
	cfg.Normalize()
	if !cfg.Emby.WebhookDeleteEnabled || cfg.Emby.WebhookDeleteMaxOps != 25 {
		t.Fatalf("valid WebhookDelete fields altered by Normalize: %+v", cfg.Emby)
	}

	// 3. ToPublic + JSON tags
	pub := cfg.ToPublic()
	if !pub.Emby.WebhookDeleteEnabled || pub.Emby.WebhookDeleteMaxOps != 25 {
		t.Fatalf("ToPublic dropped Emby webhook delete fields: %+v", pub.Emby)
	}
	rawPub, err := json.Marshal(pub.Emby)
	if err != nil {
		t.Fatalf("marshal PublicEmbyConfig: %v", err)
	}
	if !strings.Contains(string(rawPub), `"webhook_delete_enabled":true`) || !strings.Contains(string(rawPub), `"webhook_delete_max_ops":25`) {
		t.Fatalf("unexpected PublicEmbyConfig JSON: %s", rawPub)
	}

	// 4. Clone / RedactedCopy / SanitizeForExport / ImportFromConfig preserve fields
	cloned := cfg.Clone()
	if !cloned.Emby.WebhookDeleteEnabled || cloned.Emby.WebhookDeleteMaxOps != 25 {
		t.Fatalf("Clone dropped webhook delete fields: %+v", cloned.Emby)
	}
	exported := cfg.SanitizeForExport(false)
	if !exported.Emby.WebhookDeleteEnabled || exported.Emby.WebhookDeleteMaxOps != 25 {
		t.Fatalf("SanitizeForExport dropped webhook delete fields: %+v", exported.Emby)
	}
	target := DefaultConfig()
	target.Emby.APIKey = "existing-key"
	target.ImportFromConfig(exported)
	if !target.Emby.WebhookDeleteEnabled || target.Emby.WebhookDeleteMaxOps != 25 || target.Emby.APIKey != "existing-key" {
		t.Fatalf("ImportFromConfig failed to preserve webhook delete fields & APIKey: %+v", target.Emby)
	}

	// 5. applyEmbyPatch partial updates & clamping
	patched := DefaultConfig()
	en := true
	patched.ApplyUpdate(AppConfigPatch{
		Emby: &EmbyConfigPatch{WebhookDeleteEnabled: &en},
	})
	if !patched.Emby.WebhookDeleteEnabled || patched.Emby.WebhookDeleteMaxOps != 10 {
		t.Fatalf("partial bool patch unexpected state: %+v", patched.Emby)
	}

	zeroOps := 0
	patched.ApplyUpdate(AppConfigPatch{
		Emby: &EmbyConfigPatch{WebhookDeleteMaxOps: &zeroOps},
	})
	if !patched.Emby.WebhookDeleteEnabled || patched.Emby.WebhookDeleteMaxOps != 10 {
		t.Fatalf("zero max_ops patch should clamp to 10 while keeping enabled=true: %+v", patched.Emby)
	}

	overOps := 200
	patched.ApplyUpdate(AppConfigPatch{
		Emby: &EmbyConfigPatch{WebhookDeleteMaxOps: &overOps},
	})
	if patched.Emby.WebhookDeleteMaxOps != 100 {
		t.Fatalf("over max_ops patch should clamp to 100, got %d", patched.Emby.WebhookDeleteMaxOps)
	}

	// JSON patch round-trip
	var jsonPatch AppConfigPatch
	if err := json.Unmarshal([]byte(`{"emby":{"webhook_delete_enabled":false,"webhook_delete_max_ops":42}}`), &jsonPatch); err != nil {
		t.Fatalf("unmarshal emby patch: %v", err)
	}
	patched.ApplyUpdate(jsonPatch)
	if patched.Emby.WebhookDeleteEnabled || patched.Emby.WebhookDeleteMaxOps != 42 {
		t.Fatalf("JSON patch unexpected state: %+v", patched.Emby)
	}
}

func TestNormalizePreservesExplicitTranslatorOverAiMigration(t *testing.T) {
	// 1. Explicit keyless provider (e.g. google) must NOT be overwritten to openai even when Ai is enabled with APIKey.
	for _, enabled := range []bool{false, true} {
		for _, prov := range []string{TranslatorGoogle, TranslatorDeepL, TranslatorDeepLX, TranslatorCustom} {
			cfg := DefaultConfig()
			cfg.Ai.Enabled = true
			cfg.Ai.BaseURL = "https://api.ai.example/v1"
			cfg.Ai.APIKey = "sk-ai-secret"
			cfg.Ai.Model = "gpt-4o-mini"
			cfg.Translator.Enabled = enabled
			cfg.Translator.Provider = prov
			cfg.Translator.BaseURL = ""
			cfg.Translator.APIKey = ""
			cfg.Normalize()

			if cfg.Translator.Provider != prov {
				t.Fatalf("enabled=%v prov=%q: Normalize overwrote Translator.Provider to %q", enabled, prov, cfg.Translator.Provider)
			}
			if cfg.Translator.Enabled != enabled {
				t.Fatalf("enabled=%v prov=%q: Normalize overwrote Translator.Enabled to %v", enabled, prov, cfg.Translator.Enabled)
			}
			if cfg.Translator.APIKey != "" || cfg.Translator.BaseURL != "" {
				t.Fatalf("enabled=%v prov=%q: Normalize copied Ai credentials into Translator: %+v", enabled, prov, cfg.Translator)
			}
		}
	}

	// 2. Explicitly enabled Translator (even with default/empty provider and empty key/url) must NOT be overwritten.
	cfgEnabled := DefaultConfig()
	cfgEnabled.Ai.Enabled = true
	cfgEnabled.Ai.APIKey = "sk-ai-secret"
	cfgEnabled.Ai.BaseURL = "https://api.ai.example/v1"
	cfgEnabled.Translator.Enabled = true
	cfgEnabled.Translator.Provider = ""
	cfgEnabled.Translator.BaseURL = ""
	cfgEnabled.Translator.APIKey = ""
	cfgEnabled.Normalize()
	if cfgEnabled.Translator.APIKey != "" || cfgEnabled.Translator.BaseURL != "" {
		t.Fatalf("explicitly enabled Translator was overwritten by Ai config: %+v", cfgEnabled.Translator)
	}

	// 3. Untouched legacy OpenAI/empty Translator still migrates from Ai when Ai is enabled with APIKey.
	for _, legacyProv := range []string{"", TranslatorOpenAI} {
		cfgLegacy := DefaultConfig()
		cfgLegacy.Translator.Provider = legacyProv
		cfgLegacy.Ai.Enabled = true
		cfgLegacy.Ai.BaseURL = "https://api.ai.example/v1"
		cfgLegacy.Ai.APIKey = "sk-ai-secret"
		cfgLegacy.Ai.Model = "gpt-4o-mini"
		cfgLegacy.Normalize()
		if !cfgLegacy.Translator.Enabled || cfgLegacy.Translator.Provider != TranslatorOpenAI || cfgLegacy.Translator.APIKey != "sk-ai-secret" {
			t.Fatalf("legacyProv=%q: untouched legacy Translator should still migrate from Ai: %+v", legacyProv, cfgLegacy.Translator)
		}
	}
}

func TestSubtitleConfigExtendedFieldsAndSecretsLifecycle(t *testing.T) {
	cfg := DefaultConfig()
	wantDefaultProviders := []string{"subtitlecat", "xunlei", "github", "local_dir"}
	if !slices.Equal(cfg.Subtitle.OnlineProviders, wantDefaultProviders) {
		t.Fatalf("DefaultSubtitleConfig OnlineProviders = %v, want %v", cfg.Subtitle.OnlineProviders, wantDefaultProviders)
	}
	if cfg.Subtitle.TranslateMode != "zh-Hans" || cfg.Subtitle.AutoTranslate {
		t.Fatalf("unexpected default translate settings: auto=%v mode=%q", cfg.Subtitle.AutoTranslate, cfg.Subtitle.TranslateMode)
	}
	if cfg.Subtitle.GitHubRepos == nil || cfg.Subtitle.LocalDirs == nil || cfg.Subtitle.CustomSources == nil {
		t.Fatalf("expected non-nil empty slices in DefaultSubtitleConfig: %+v", cfg.Subtitle)
	}

	cfg.Subtitle.OnlineEnabled = true
	cfg.Subtitle.GitHubToken = "ghp-token-4444"
	cfg.Subtitle.GitHubRepos = []string{" owner/subrepo@main ", ""}
	cfg.Subtitle.GitHubRawBaseURL = " https://gh.mirror.example/ "
	cfg.Subtitle.LocalDirs = []string{" /subs/jp ", ""}
	cfg.Subtitle.SubtitleCatBaseURL = " https://cat.mirror.example/ "
	cfg.Subtitle.XunleiBaseURL = " https://xunlei.mirror.example/ "
	cfg.Subtitle.AutoTranslate = true
	cfg.Subtitle.TranslateMode = "bilingual"
	cfg.Subtitle.CustomSources = []CustomSubtitleSource{{
		ID:          "my-sub",
		Name:        "My Custom Sub",
		Enabled:     true,
		URLTemplate: " https://sub.example/api?q={number} ",
		ListPath:    " data.items ",
		Headers: map[string]string{
			"Authorization": "Bearer custom-sub-5555",
			"X-API-Key":     "custom-key-6666",
			"Accept":        "application/json",
		},
		FieldID:    " id ",
		FieldTitle: " title ",
	}}
	cfg.Normalize()

	if cfg.Subtitle.GitHubRawBaseURL != "https://gh.mirror.example" ||
		cfg.Subtitle.SubtitleCatBaseURL != "https://cat.mirror.example" ||
		cfg.Subtitle.XunleiBaseURL != "https://xunlei.mirror.example" ||
		cfg.Subtitle.TranslateMode != "bilingual" {
		t.Fatalf("unexpected normalized SubtitleConfig: %+v", cfg.Subtitle)
	}
	if !slices.Equal(cfg.Subtitle.GitHubRepos, []string{"owner/subrepo@main"}) ||
		!slices.Equal(cfg.Subtitle.LocalDirs, []string{"/subs/jp"}) {
		t.Fatalf("unexpected cleaned subtitle slices: repos=%v dirs=%v", cfg.Subtitle.GitHubRepos, cfg.Subtitle.LocalDirs)
	}

	// 1. ToPublic masks GitHubToken + sensitive custom source headers and never leaks plaintext.
	pub := cfg.ToPublic()
	if !pub.Subtitle.GitHubTokenSet || pub.Subtitle.GitHubTokenMasked != "••••••4444" ||
		pub.Subtitle.XunleiBaseURL != "https://xunlei.mirror.example" {
		t.Fatalf("unexpected PublicSubtitleConfig fields: %+v", pub.Subtitle)
	}
	if len(pub.Subtitle.CustomSources) != 1 ||
		pub.Subtitle.CustomSources[0].Headers["Authorization"] != MaskSecret("Bearer custom-sub-5555") ||
		pub.Subtitle.CustomSources[0].Headers["X-API-Key"] != MaskSecret("custom-key-6666") ||
		pub.Subtitle.CustomSources[0].Headers["Accept"] != "application/json" {
		t.Fatalf("unexpected public CustomSources headers: %+v", pub.Subtitle.CustomSources)
	}
	rawPub, err := json.Marshal(pub)
	if err != nil {
		t.Fatalf("marshal PublicAppConfig: %v", err)
	}
	for _, secret := range []string{"ghp-token-4444", "custom-sub-5555", "custom-key-6666"} {
		if strings.Contains(string(rawPub), secret) {
			t.Fatalf("subtitle secret %q leaked into PublicAppConfig JSON", secret)
		}
	}

	// 2. RedactedCopy / SanitizeForExport(false) clears GitHubToken + sensitive headers and deep-copies slices/maps.
	redacted := cfg.SanitizeForExport(false)
	if redacted.Subtitle.GitHubToken != "" {
		t.Fatalf("SanitizeForExport(false) failed to clear subtitle secrets: %+v", redacted.Subtitle)
	}
	if redacted.Subtitle.CustomSources[0].Headers["Authorization"] != "" ||
		redacted.Subtitle.CustomSources[0].Headers["X-API-Key"] != "" ||
		redacted.Subtitle.CustomSources[0].Headers["Accept"] != "application/json" {
		t.Fatalf("SanitizeForExport(false) failed to redact custom_sources headers: %+v", redacted.Subtitle.CustomSources[0].Headers)
	}
	redacted.Subtitle.GitHubRepos[0] = "mutated/repo"
	redacted.Subtitle.LocalDirs[0] = "/mutated"
	redacted.Subtitle.CustomSources[0].Headers["Accept"] = "text/plain"
	if cfg.Subtitle.GitHubRepos[0] != "owner/subrepo@main" || cfg.Subtitle.LocalDirs[0] != "/subs/jp" || cfg.Subtitle.CustomSources[0].Headers["Accept"] != "application/json" {
		t.Fatal("RedactedCopy shared slice/map backing state with original SubtitleConfig")
	}

	// 3. ImportFromConfig preserves existing GitHubToken and custom_sources headers when imported values are empty.
	impTarget := cfg.Clone()
	impInput := cfg.SanitizeForExport(false)
	impInput.Subtitle.TranslateMode = "zh-Hant"
	impInput.Subtitle.XunleiBaseURL = "https://xunlei.imported.example/"
	impTarget.ImportFromConfig(impInput)
	if impTarget.Subtitle.GitHubToken != "ghp-token-4444" ||
		impTarget.Subtitle.CustomSources[0].Headers["Authorization"] != "Bearer custom-sub-5555" ||
		impTarget.Subtitle.TranslateMode != "zh-Hant" ||
		impTarget.Subtitle.XunleiBaseURL != "https://xunlei.imported.example" {
		t.Fatalf("ImportFromConfig lost subtitle secrets or fields: %+v", impTarget.Subtitle)
	}

	// 4. Round-trip masked headers & empty secret strings preserve secrets; __CLEAR__ clears GitHubToken.
	rt := cfg.Clone()
	empty := "  "
	invalidMode := "unknown-mode"
	nextXunlei := " https://xunlei.patched.example/ "
	rt.ApplyUpdate(AppConfigPatch{
		Subtitle: &SubtitleConfigPatch{
			GitHubToken:   &empty,
			XunleiBaseURL: &nextXunlei,
			CustomSources: &pub.Subtitle.CustomSources,
			TranslateMode: &invalidMode,
		},
	})
	if rt.Subtitle.GitHubToken != "ghp-token-4444" ||
		rt.Subtitle.XunleiBaseURL != "https://xunlei.patched.example" ||
		rt.Subtitle.CustomSources[0].Headers["Authorization"] != "Bearer custom-sub-5555" ||
		rt.Subtitle.TranslateMode != "zh-Hans" {
		t.Fatalf("empty/masked SubtitleConfigPatch failed: %+v", rt.Subtitle)
	}

	clr := ClearSecretSentinel
	rt.ApplyUpdate(AppConfigPatch{
		Subtitle: &SubtitleConfigPatch{
			GitHubToken: &clr,
		},
	})
	if rt.Subtitle.GitHubToken != "" {
		t.Fatalf("__CLEAR__ failed to clear subtitle GitHubToken: %+v", rt.Subtitle)
	}

	// 5. Legacy OnlineProviders migration: strips deprecated providers and auto-inserts "xunlei" right after "subtitlecat".
	mig := DefaultConfig()
	mig.Subtitle.OnlineProviders = []string{"subtitlecat", "assrt", "subhd", "zimuku", "github", "local_dir", "opensubtitles"}
	mig.Normalize()
	if !slices.Equal(mig.Subtitle.OnlineProviders, []string{"subtitlecat", "xunlei", "github", "local_dir"}) {
		t.Fatalf("legacy provider migration failed: got %v", mig.Subtitle.OnlineProviders)
	}

	// Legacy slice without subtitlecat inserts xunlei at front.
	migNoCat := DefaultConfig()
	migNoCat.Subtitle.OnlineProviders = []string{"ASSRT", "github"}
	migNoCat.Normalize()
	if !slices.Equal(migNoCat.Subtitle.OnlineProviders, []string{"xunlei", "github"}) {
		t.Fatalf("legacy migration without subtitlecat failed: got %v", migNoCat.Subtitle.OnlineProviders)
	}

	// Non-legacy explicit user selection is preserved as-is without forcing xunlei.
	keepUser := DefaultConfig()
	keepUser.Subtitle.OnlineProviders = []string{"subtitlecat", "github"}
	keepUser.Normalize()
	if !slices.Equal(keepUser.Subtitle.OnlineProviders, []string{"subtitlecat", "github"}) {
		t.Fatalf("explicit non-legacy providers should be preserved: got %v", keepUser.Subtitle.OnlineProviders)
	}

	// Nil OnlineProviders falls back to default 4 providers.
	nilProv := DefaultConfig()
	nilProv.Subtitle.OnlineProviders = nil
	nilProv.Normalize()
	if !slices.Equal(nilProv.Subtitle.OnlineProviders, wantDefaultProviders) {
		t.Fatalf("nil OnlineProviders did not fall back to defaults: got %v", nilProv.Subtitle.OnlineProviders)
	}
}

func TestSubtitleSkipHardcodedSubDefaultAndPatch(t *testing.T) {
	cfg := DefaultConfig()
	if !cfg.Subtitle.SkipHardcodedSub {
		t.Fatal("expected DefaultSubtitleConfig().SkipHardcodedSub to be true")
	}
	pub := cfg.ToPublic()
	if !pub.Subtitle.SkipHardcodedSub {
		t.Fatal("expected PublicSubtitleConfig.SkipHardcodedSub default true")
	}
	rawPub, err := json.Marshal(pub.Subtitle)
	if err != nil {
		t.Fatalf("marshal PublicSubtitleConfig: %v", err)
	}
	if !strings.Contains(string(rawPub), `"skip_hardcoded_sub":true`) {
		t.Fatalf("expected skip_hardcoded_sub:true in public JSON: %s", rawPub)
	}

	// Patch to false via JSON.
	var pFalse AppConfigPatch
	if err := json.Unmarshal([]byte(`{"subtitle":{"skip_hardcoded_sub":false}}`), &pFalse); err != nil {
		t.Fatalf("unmarshal patch false: %v", err)
	}
	cfg.ApplyUpdate(pFalse)
	if cfg.Subtitle.SkipHardcodedSub || cfg.ToPublic().Subtitle.SkipHardcodedSub || cfg.Clone().Subtitle.SkipHardcodedSub {
		t.Fatalf("expected SkipHardcodedSub=false across config/public/clone: %+v", cfg.Subtitle)
	}

	// Partial patch omitting skip_hardcoded_sub must preserve false.
	autoBackfill := false
	cfg.ApplyUpdate(AppConfigPatch{
		Subtitle: &SubtitleConfigPatch{AutoBackfill: &autoBackfill},
	})
	if cfg.Subtitle.SkipHardcodedSub || cfg.Subtitle.AutoBackfill {
		t.Fatalf("partial subtitle patch altered SkipHardcodedSub: %+v", cfg.Subtitle)
	}

	// Export + Import round-trip preserves SkipHardcodedSub=false.
	imported := DefaultConfig()
	imported.ImportFromConfig(cfg.SanitizeForExport(false))
	if imported.Subtitle.SkipHardcodedSub {
		t.Fatalf("ImportFromConfig dropped SkipHardcodedSub=false: %+v", imported.Subtitle)
	}

	// Patch back to true via JSON.
	var pTrue AppConfigPatch
	if err := json.Unmarshal([]byte(`{"subtitle":{"skip_hardcoded_sub":true}}`), &pTrue); err != nil {
		t.Fatalf("unmarshal patch true: %v", err)
	}
	cfg.ApplyUpdate(pTrue)
	if !cfg.Subtitle.SkipHardcodedSub || !cfg.ToPublic().Subtitle.SkipHardcodedSub {
		t.Fatalf("expected SkipHardcodedSub=true after patch: %+v", cfg.Subtitle)
	}
}

func TestLegacyFullConfigPreservesOldUserSettings(t *testing.T) {
	// Simulates a complete persisted JSON from an older version where all newly enabled
	// out-of-the-box defaults were explicitly false and translator.provider was "openai".
	legacyFullJSON := `{
		"backend": "cd2",
		"engine": {
			"dry_run": false,
			"scheduler_enabled": true,
			"duplicate_intercept": false,
			"cross_run_backoff": false,
			"auto_organize_offline": false
		},
		"cover": {
			"enabled": true,
			"mode": "local_strm",
			"generate_nfo": false,
			"anti_fake_enabled": false
		},
		"backup": {
			"enabled": false,
			"hour": 3,
			"keep_count": 7
		},
		"translator": {
			"enabled": false,
			"provider": "openai",
			"target_lang": "zh-CN",
			"translate_title": true,
			"translate_summary": false,
			"timeout_sec": 20,
			"preserve_actors": true
		},
		"subtitle": {
			"enabled": true,
			"match_local": true,
			"online_enabled": false,
			"auto_backfill": false,
			"auto_translate": false,
			"skip_hardcoded_sub": false
		},
		"replacement": {
			"enabled": false,
			"auto_replace": false,
			"prefer_subtitle": true,
			"link_strm_original": true
		},
		"artwork": {
			"enabled": true,
			"watermark_enabled": false
		}
	}`

	cfg := DefaultConfig()
	if err := json.Unmarshal([]byte(legacyFullJSON), &cfg); err != nil {
		t.Fatalf("unmarshal legacy full config: %v", err)
	}
	cfg.Normalize()

	if cfg.Engine.DryRun || !cfg.Engine.SchedulerEnabled {
		t.Fatalf("expected legacy dry_run/scheduler_enabled preserved: %+v", cfg.Engine)
	}
	if cfg.Engine.DuplicateIntercept || cfg.Engine.CrossRunBackoff || cfg.Engine.AutoOrganizeOffline {
		t.Fatalf("legacy Engine false flags were overwritten by new defaults: %+v", cfg.Engine)
	}
	if cfg.Cover.GenerateNfo {
		t.Fatalf("legacy Cover.GenerateNfo=false was overwritten: %+v", cfg.Cover)
	}
	if cfg.Backup.Enabled || cfg.Backup.Hour != 3 || cfg.Backup.KeepCount != 7 {
		t.Fatalf("legacy Backup.Enabled=false was overwritten: %+v", cfg.Backup)
	}
	if cfg.Translator.Enabled || cfg.Translator.Provider != TranslatorOpenAI || cfg.Translator.TranslateSummary {
		t.Fatalf("legacy Translator settings were overwritten: %+v", cfg.Translator)
	}
	if cfg.Subtitle.OnlineEnabled || cfg.Subtitle.AutoBackfill || cfg.Subtitle.SkipHardcodedSub {
		t.Fatalf("legacy Subtitle false flags were overwritten: %+v", cfg.Subtitle)
	}
	if cfg.Replacement.Enabled {
		t.Fatalf("legacy Replacement.Enabled=false was overwritten: %+v", cfg.Replacement)
	}
}

func TestArtworkNFOFileModeDefaultNormalizePatchAndResolve(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Artwork.NFOFileMode != NFOFileModeMovie {
		t.Fatalf("expected default NFOFileMode=%q, got %q", NFOFileModeMovie, cfg.Artwork.NFOFileMode)
	}
	if pub := cfg.ToPublic(); pub.Artwork.NFOFileMode != NFOFileModeMovie {
		t.Fatalf("expected public NFOFileMode=%q, got %q", NFOFileModeMovie, pub.Artwork.NFOFileMode)
	}

	// Normalize trims & lowercases valid "video", falls back invalid values to "movie".
	cfg.Artwork.NFOFileMode = "  VIDEO "
	cfg.Normalize()
	if cfg.Artwork.NFOFileMode != NFOFileModeVideo {
		t.Fatalf("expected normalized NFOFileMode=%q, got %q", NFOFileModeVideo, cfg.Artwork.NFOFileMode)
	}
	cfg.Artwork.NFOFileMode = "custom_invalid"
	cfg.Normalize()
	if cfg.Artwork.NFOFileMode != NFOFileModeMovie {
		t.Fatalf("expected invalid NFOFileMode normalized to %q, got %q", NFOFileModeMovie, cfg.Artwork.NFOFileMode)
	}

	// JSON patch updates NFOFileMode and partial patch omitting it preserves the value.
	var patchVideo AppConfigPatch
	if err := json.Unmarshal([]byte(`{"artwork":{"nfo_file_mode":"VIDEO"}}`), &patchVideo); err != nil {
		t.Fatalf("unmarshal artwork patch: %v", err)
	}
	cfg.ApplyUpdate(patchVideo)
	if cfg.Artwork.NFOFileMode != NFOFileModeVideo {
		t.Fatalf("expected patched NFOFileMode=%q, got %q", NFOFileModeVideo, cfg.Artwork.NFOFileMode)
	}
	gen := false
	cfg.ApplyUpdate(AppConfigPatch{
		Artwork: &ArtworkConfigPatch{GenerateNFO: &gen},
	})
	if cfg.Artwork.NFOFileMode != NFOFileModeVideo || cfg.Artwork.GenerateNFO {
		t.Fatalf("partial artwork patch altered NFOFileMode: %+v", cfg.Artwork)
	}

	// ResolveNFOFileName helper cases.
	if got := ResolveNFOFileName(NFOFileModeMovie, "SSIS-001-C.mp4", "SSIS-001"); got != "movie.nfo" {
		t.Fatalf("movie mode = %q, want movie.nfo", got)
	}
	if got := ResolveNFOFileName("video", "SSIS-001-C.mp4", "SSIS-001"); got != "SSIS-001-C.nfo" {
		t.Fatalf("video mode = %q, want SSIS-001-C.nfo", got)
	}
	if got := ResolveNFOFileName(" VIDEO ", `dir\sub\精彩国产.4K.mkv`, "fallback"); got != "精彩国产.4K.nfo" {
		t.Fatalf("video mode nested path = %q, want 精彩国产.4K.nfo", got)
	}
	if got := ResolveNFOFileName("video", "", "SSIS-001"); got != "SSIS-001.nfo" {
		t.Fatalf("video mode fallback stem = %q, want SSIS-001.nfo", got)
	}
	if got := ResolveNFOFileName("video", "", ""); got != "movie.nfo" {
		t.Fatalf("video mode empty fallback = %q, want movie.nfo", got)
	}
}

func TestCoverLowBandwidthAndCaptureOffsetConfig(t *testing.T) {
	// 1. DefaultConfig values.
	def := DefaultConfig()
	if !def.Cover.CaptureLowBandwidth || def.Cover.CaptureOffsetSec != 10 {
		t.Fatalf("expected default CaptureLowBandwidth=true and CaptureOffsetSec=10, got %+v", def.Cover)
	}
	pub := def.ToPublic()
	if !pub.Cover.CaptureLowBandwidth || pub.Cover.CaptureOffsetSec != 10 {
		t.Fatalf("expected public CaptureLowBandwidth=true and CaptureOffsetSec=10, got %+v", pub.Cover)
	}

	// 2. Legacy JSON smooth migration (tested against both zero-value AppConfig and DefaultConfig base).
	t.Run("legacy_normal_migrates_to_low_bandwidth_true_and_offset_10", func(t *testing.T) {
		raw := `{"cover":{"enabled":true,"mode":"local_strm","anti_fake_enabled":false}}`

		var fromZero AppConfig
		if err := json.Unmarshal([]byte(raw), &fromZero); err != nil {
			t.Fatalf("unmarshal fromZero: %v", err)
		}
		if !fromZero.Cover.CaptureLowBandwidth || fromZero.Cover.CaptureOffsetSec != 10 {
			t.Fatalf("fromZero expected CaptureLowBandwidth=true offset=10, got %+v", fromZero.Cover)
		}
		fromZero.Normalize()
		if !fromZero.Cover.CaptureLowBandwidth || fromZero.Cover.CaptureOffsetSec != 10 {
			t.Fatalf("fromZero after Normalize unexpected: %+v", fromZero.Cover)
		}

		fromDef := DefaultConfig()
		if err := json.Unmarshal([]byte(raw), &fromDef); err != nil {
			t.Fatalf("unmarshal fromDef: %v", err)
		}
		fromDef.Normalize()
		if !fromDef.Cover.CaptureLowBandwidth || fromDef.Cover.CaptureOffsetSec != 10 {
			t.Fatalf("fromDef expected CaptureLowBandwidth=true offset=10, got %+v", fromDef.Cover)
		}
	})

	t.Run("legacy_with_antifake_enabled_migrates_to_low_bandwidth_true", func(t *testing.T) {
		raw := `{"cover":{"enabled":true,"mode":"local_strm","anti_fake_enabled":true}}`

		var fromZero AppConfig
		if err := json.Unmarshal([]byte(raw), &fromZero); err != nil {
			t.Fatalf("unmarshal fromZero: %v", err)
		}
		if !fromZero.Cover.CaptureLowBandwidth || fromZero.Cover.CaptureOffsetSec != 10 {
			t.Fatalf("fromZero expected CaptureLowBandwidth=true offset=10, got %+v", fromZero.Cover)
		}

		fromDef := DefaultConfig()
		if err := json.Unmarshal([]byte(raw), &fromDef); err != nil {
			t.Fatalf("unmarshal fromDef: %v", err)
		}
		if !fromDef.Cover.CaptureLowBandwidth || fromDef.Cover.CaptureOffsetSec != 10 {
			t.Fatalf("fromDef expected CaptureLowBandwidth=true offset=10, got %+v", fromDef.Cover)
		}
	})

	t.Run("explicit_low_bandwidth_false_is_preserved", func(t *testing.T) {
		raw := `{"cover":{"enabled":true,"anti_fake_enabled":false,"capture_low_bandwidth":false,"capture_offset_sec":25}}`

		var fromZero AppConfig
		if err := json.Unmarshal([]byte(raw), &fromZero); err != nil {
			t.Fatalf("unmarshal fromZero: %v", err)
		}
		fromZero.Normalize()
		if fromZero.Cover.CaptureLowBandwidth || fromZero.Cover.CaptureOffsetSec != 25 {
			t.Fatalf("fromZero expected CaptureLowBandwidth=false offset=25, got %+v", fromZero.Cover)
		}

		fromDef := DefaultConfig()
		if err := json.Unmarshal([]byte(raw), &fromDef); err != nil {
			t.Fatalf("unmarshal fromDef: %v", err)
		}
		fromDef.Normalize()
		if fromDef.Cover.CaptureLowBandwidth || fromDef.Cover.CaptureOffsetSec != 25 {
			t.Fatalf("fromDef expected CaptureLowBandwidth=false offset=25, got %+v", fromDef.Cover)
		}
	})

	// 3. Normalize clamping for CaptureOffsetSec.
	for _, tc := range []struct {
		in   int
		want int
	}{
		{in: 0, want: 10},
		{in: -5, want: 10},
		{in: 1, want: 1},
		{in: 30, want: 30},
		{in: 600, want: 600},
		{in: 999, want: 600},
	} {
		cfg := DefaultConfig()
		cfg.Cover.CaptureOffsetSec = tc.in
		cfg.Normalize()
		if cfg.Cover.CaptureOffsetSec != tc.want {
			t.Fatalf("Normalize CaptureOffsetSec(%d) = %d, want %d", tc.in, cfg.Cover.CaptureOffsetSec, tc.want)
		}
	}

	// 4. Patch partial update tests.
	cfg := DefaultConfig()
	lowBWFalse := false
	offset45 := 45
	cfg.ApplyUpdate(AppConfigPatch{
		Cover: &CoverConfigPatch{
			CaptureLowBandwidth: &lowBWFalse,
			CaptureOffsetSec:    &offset45,
		},
	})
	if cfg.Cover.CaptureLowBandwidth || cfg.Cover.CaptureOffsetSec != 45 {
		t.Fatalf("expected patched CaptureLowBandwidth=false offset=45, got %+v", cfg.Cover)
	}
	if !cfg.Cover.Enabled || !cfg.Cover.CaptureEnabled || !cfg.Cover.GenerateNfo {
		t.Fatalf("partial cover patch altered untouched fields: %+v", cfg.Cover)
	}

	// Partial patch omitting new fields preserves existing values.
	fanartFalse := false
	cfg.ApplyUpdate(AppConfigPatch{
		Cover: &CoverConfigPatch{
			GenerateFanart: &fanartFalse,
		},
	})
	if cfg.Cover.CaptureLowBandwidth || cfg.Cover.CaptureOffsetSec != 45 || cfg.Cover.GenerateFanart {
		t.Fatalf("partial cover patch unexpectedly modified CaptureLowBandwidth/CaptureOffsetSec: %+v", cfg.Cover)
	}

	// Out-of-bounds offset in patch is normalized.
	tooBig := 999
	lowBWTrue := true
	cfg.ApplyUpdate(AppConfigPatch{
		Cover: &CoverConfigPatch{
			CaptureLowBandwidth: &lowBWTrue,
			CaptureOffsetSec:    &tooBig,
		},
	})
	if !cfg.Cover.CaptureLowBandwidth || cfg.Cover.CaptureOffsetSec != 600 {
		t.Fatalf("expected clamped offset=600 and lowBW=true, got %+v", cfg.Cover)
	}
}
