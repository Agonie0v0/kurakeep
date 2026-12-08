package config

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestDefaultConfigAndWords(t *testing.T) {
	cfg := DefaultConfig()

	if cfg.Backend != BackendCD2 {
		t.Fatalf("expected backend %q, got %q", BackendCD2, cfg.Backend)
	}
	if !cfg.MetaTube.Enabled || cfg.MetaTube.BaseURL != "http://metatube:8080" || cfg.MetaTube.TimeoutSec != 45 {
		t.Fatalf("unexpected MetaTube defaults: %+v", cfg.MetaTube)
	}
	if !cfg.MetaTube.TranslateTitle || cfg.MetaTube.TranslateTarget != "zh-CN" || cfg.MetaTube.OnScrapeFail != OnScrapeFailReview {
		t.Fatalf("unexpected MetaTube translation/fallback defaults: %+v", cfg.MetaTube)
	}
	wantProviders := []string{"FANZA", "AVBASE", "JAVBUS", "JAV321", "MGS", "DUGA", "FC2", "HEYZO", "1PONDO", "CARIBBEANCOM"}
	if !slices.Equal(cfg.MetaTube.ProviderPriority, wantProviders) {
		t.Fatalf("unexpected provider priority: got %v, want %v", cfg.MetaTube.ProviderPriority, wantProviders)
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
	cfg.MetaTube.Token = "mt-tok-5678"
	cfg.Ai.APIKey = "sk-test-key-4321"

	pub := cfg.ToPublic()
	if !pub.Cd2TokenSet || pub.Cd2TokenMasked != "••••••9876" {
		t.Fatalf("unexpected cd2 mask: set=%v masked=%q", pub.Cd2TokenSet, pub.Cd2TokenMasked)
	}
	if !pub.Cookies115Set || pub.Cookies115Masked != "••••••9999" {
		t.Fatalf("unexpected 115 cookie mask: set=%v masked=%q", pub.Cookies115Set, pub.Cookies115Masked)
	}
	if !pub.MetaTube.TokenSet || pub.MetaTube.TokenMasked != "••••••5678" {
		t.Fatalf("unexpected metatube mask: set=%v masked=%q", pub.MetaTube.TokenSet, pub.MetaTube.TokenMasked)
	}
	if !pub.Ai.APIKeySet || pub.Ai.APIKeyMasked != "••••••4321" {
		t.Fatalf("unexpected ai key mask: set=%v masked=%q", pub.Ai.APIKeySet, pub.Ai.APIKeyMasked)
	}

	raw, err := json.Marshal(pub)
	if err != nil {
		t.Fatalf("marshal public config: %v", err)
	}
	s := string(raw)
	for _, secret := range []string{"cd2-super-secret-9876", "UID=abc; CID=xyz; SEID=9999", "mt-tok-5678", "sk-test-key-4321"} {
		if strings.Contains(s, secret) {
			t.Fatalf("plaintext secret %q leaked into public JSON: %s", secret, s)
		}
	}
}

func TestNormalize(t *testing.T) {
	var cfg AppConfig
	cfg.Backend = "INVALID"
	cfg.MetaTube.BaseURL = " http://localhost:8080/ "
	cfg.MetaTube.OnScrapeFail = "unknown"
	cfg.Engine.OpDelayMinSec = 12
	cfg.Engine.OpDelayMaxSec = 4
	cfg.Normalize()

	if cfg.Backend != BackendCD2 {
		t.Fatalf("expected invalid backend normalized to cd2, got %q", cfg.Backend)
	}
	if cfg.MetaTube.BaseURL != "http://localhost:8080" {
		t.Fatalf("expected trimmed metatube URL, got %q", cfg.MetaTube.BaseURL)
	}
	if cfg.MetaTube.TimeoutSec != 45 || cfg.MetaTube.TranslateTarget != "zh-CN" || cfg.MetaTube.OnScrapeFail != OnScrapeFailReview {
		t.Fatalf("unexpected normalized MetaTube config: %+v", cfg.MetaTube)
	}
	if len(cfg.MetaTube.ProviderPriority) != 10 {
		t.Fatalf("expected default provider priority restored, got %v", cfg.MetaTube.ProviderPriority)
	}
	if cfg.Jav.DirTemplate != "{actor}/{number} {title}" || cfg.Jav.FileTemplate != "{number}{suffix}{part}" || cfg.Jav.MaxActors != 3 || cfg.Jav.MaxTitleLen != 60 {
		t.Fatalf("unexpected normalized Jav config: %+v", cfg.Jav)
	}
	if cfg.Engine.PollSeconds != 1800 || cfg.Engine.MinVideoMB != 50 || cfg.Engine.OpDelayMinSec != 12 || cfg.Engine.OpDelayMaxSec != 12 || cfg.Engine.MaxOpsPerRun != 60 || cfg.Engine.MaxItemsPerRun != 20 || cfg.Engine.SettleMinutes != 10 {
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
	cfg.MetaTube.Token = "existing-mt-token"
	cfg.Ai.APIKey = "existing-ai-key"

	patchJSON := `{
		"backend": "115",
		"cd2_token": "",
		"cookies_115": "   ",
		"jav_inbox": "/inbox/jav",
		"jav_library": "/media/jav",
		"metatube": {
			"token": "",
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
	if cfg.Cd2Token != "existing-cd2-token" || cfg.Cookies115 != "existing-115-cookie" || cfg.MetaTube.Token != "existing-mt-token" || cfg.Ai.APIKey != "existing-ai-key" {
		t.Fatalf("empty secret patch overwrote existing secret: %+v", cfg)
	}
	if cfg.MetaTube.OnScrapeFail != OnScrapeFailFallbackNumber || !cfg.MetaTube.Enabled || cfg.MetaTube.TimeoutSec != 45 {
		t.Fatalf("unexpected MetaTube state after partial patch: %+v", cfg.MetaTube)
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
