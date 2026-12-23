package config

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestStrmConfigDefaults(t *testing.T) {
	cfg := DefaultConfig()
	s := cfg.Strm

	if s.Enabled {
		t.Fatal("expected Strm.Enabled default false")
	}
	if s.LayoutMode != StrmLayoutPreserveCategory {
		t.Fatalf("expected LayoutMode %q, got %q", StrmLayoutPreserveCategory, s.LayoutMode)
	}
	if s.ContentMode != StrmContentKuraKeep302 {
		t.Fatalf("expected ContentMode %q, got %q", StrmContentKuraKeep302, s.ContentMode)
	}
	if s.PlaybackMode != StrmPlaybackRedirect {
		t.Fatalf("expected PlaybackMode %q, got %q", StrmPlaybackRedirect, s.PlaybackMode)
	}
	if !s.URLEncode || !s.SyncSubtitles || !s.SyncOnIngest || !s.SyncOnLifecycle {
		t.Fatalf("expected default Strm boolean flags true: %+v", s)
	}
	if s.CleanOrphans || s.ScheduleEnabled {
		t.Fatalf("expected CleanOrphans and ScheduleEnabled false by default: %+v", s)
	}
	if s.MaxSubtitleMB != 10 || s.ScheduleMinutes != 360 || s.MinVideoMB != 0 {
		t.Fatalf("unexpected numeric Strm defaults: %+v", s)
	}
	if s.ScheduleSource != StrmScheduleSourceIndex || s.ScheduleTargetDir != "" {
		t.Fatalf("unexpected Strm schedule defaults: source=%q target=%q", s.ScheduleSource, s.ScheduleTargetDir)
	}
	if !slices.Equal(s.ExcludeNames, []string{".kurakeep_recycle", "@eaDir", "#recycle"}) {
		t.Fatalf("unexpected default ExcludeNames: %v", s.ExcludeNames)
	}
	if s.PrefixRules == nil || len(s.PrefixRules) != 0 {
		t.Fatalf("expected non-nil empty PrefixRules, got %#v", s.PrefixRules)
	}
	if s.ExtraSyncDirs == nil || len(s.ExtraSyncDirs) != 0 {
		t.Fatalf("expected non-nil empty ExtraSyncDirs, got %#v", s.ExtraSyncDirs)
	}
}

func TestStrmConfigNormalize(t *testing.T) {
	var zero AppConfig
	zero.Normalize()
	if zero.Strm.LayoutMode != StrmLayoutPreserveCategory ||
		zero.Strm.ContentMode != StrmContentKuraKeep302 ||
		zero.Strm.PlaybackMode != StrmPlaybackRedirect {
		t.Fatalf("unexpected zero Strm enum normalize: %+v", zero.Strm)
	}
	if zero.Strm.MaxSubtitleMB != 10 || zero.Strm.ScheduleMinutes != 360 || zero.Strm.MinVideoMB != 0 {
		t.Fatalf("unexpected zero Strm numeric normalize: %+v", zero.Strm)
	}
	if zero.Strm.ScheduleSource != StrmScheduleSourceIndex || zero.Strm.ScheduleTargetDir != "" {
		t.Fatalf("unexpected zero Strm schedule normalize: %+v", zero.Strm)
	}
	if !slices.Equal(zero.Strm.ExcludeNames, []string{".kurakeep_recycle", "@eaDir", "#recycle"}) {
		t.Fatalf("expected default ExcludeNames on nil slice, got %v", zero.Strm.ExcludeNames)
	}

	c := DefaultConfig()
	c.Strm.OutputRoot = "  /strm/out  "
	c.Strm.LayoutMode = "BAD_MODE"
	c.Strm.ContentMode = "BAD_CONTENT"
	c.Strm.PlaybackMode = "PROXY"
	c.Strm.PlaybackBaseURL = " https://kura.example.com/ "
	c.Strm.URLPrefix = " https://cdn.example.com/files/ "
	c.Strm.MaxSubtitleMB = 500
	c.Strm.ScheduleMinutes = 3
	c.Strm.ScheduleSource = "STORAGE"
	c.Strm.ScheduleTargetDir = "  /115/日区/  "
	c.Strm.MinVideoMB = -10
	c.Strm.ExcludeNames = []string{" @eaDir ", "@EADIR", "", "custom"}
	c.Strm.PrefixRules = []StrmPrefixRule{
		{CloudPrefix: " /115/movies ", LocalSubdir: " /movies/ ", ContentPrefix: " /mnt/movies "},
		{CloudPrefix: "  ", LocalSubdir: "ignored"},
		{CloudPrefix: "/115/empty", LocalSubdir: "  ", ContentPrefix: ""},
	}
	c.Strm.ExtraSyncDirs = []StrmExtraSyncDir{
		{ID: "", Name: " 4K 合集 ", CloudDir: " /extra/4k ", LocalSubdir: "/4k/", Enabled: true},
		{ID: "dup", Name: "First", CloudDir: "/extra/a", LocalSubdir: "a", Enabled: true},
		{ID: "DUP", Name: "Second", CloudDir: "/extra/b", LocalSubdir: "b", Enabled: true},
		{ID: "no_cloud", Name: "NoCloud", CloudDir: "  ", LocalSubdir: "x", Enabled: true},
	}
	c.Normalize()

	if c.Strm.OutputRoot != "/strm/out" ||
		c.Strm.LayoutMode != StrmLayoutPreserveCategory ||
		c.Strm.ContentMode != StrmContentKuraKeep302 ||
		c.Strm.PlaybackMode != StrmPlaybackProxy {
		t.Fatalf("unexpected normalized Strm modes: %+v", c.Strm)
	}
	if c.Strm.PlaybackBaseURL != "https://kura.example.com" || c.Strm.URLPrefix != "https://cdn.example.com/files" {
		t.Fatalf("unexpected trimmed Strm URLs: %+v", c.Strm)
	}
	if c.Strm.MaxSubtitleMB != 100 || c.Strm.ScheduleMinutes != 10 || c.Strm.MinVideoMB != 0 {
		t.Fatalf("unexpected clamped Strm limits: %+v", c.Strm)
	}
	if c.Strm.ScheduleSource != StrmScheduleSourceStorage || c.Strm.ScheduleTargetDir != "/115/日区/" {
		t.Fatalf("unexpected normalized Strm schedule settings: source=%q target=%q", c.Strm.ScheduleSource, c.Strm.ScheduleTargetDir)
	}
	c.Strm.ScheduleSource = "INVALID_SOURCE"
	c.Normalize()
	if c.Strm.ScheduleSource != StrmScheduleSourceIndex {
		t.Fatalf("expected invalid ScheduleSource to normalize to %q, got %q", StrmScheduleSourceIndex, c.Strm.ScheduleSource)
	}
	if !slices.Equal(c.Strm.ExcludeNames, []string{"@eaDir", "custom"}) {
		t.Fatalf("unexpected cleaned ExcludeNames: %v", c.Strm.ExcludeNames)
	}
	if len(c.Strm.PrefixRules) != 1 || c.Strm.PrefixRules[0].CloudPrefix != "/115/movies" || c.Strm.PrefixRules[0].LocalSubdir != "movies" || c.Strm.PrefixRules[0].ContentPrefix != "/mnt/movies" {
		t.Fatalf("unexpected normalized PrefixRules: %+v", c.Strm.PrefixRules)
	}
	if len(c.Strm.ExtraSyncDirs) != 2 || c.Strm.ExtraSyncDirs[0].ID != "4k" || c.Strm.ExtraSyncDirs[1].ID != "dup" || c.Strm.ExtraSyncDirs[1].Name != "First" {
		t.Fatalf("unexpected normalized ExtraSyncDirs: %+v", c.Strm.ExtraSyncDirs)
	}

	// Explicit empty ExcludeNames must stay empty instead of snapping back to defaults.
	c.Strm.ExcludeNames = []string{}
	c.Normalize()
	if c.Strm.ExcludeNames == nil || len(c.Strm.ExcludeNames) != 0 {
		t.Fatalf("expected explicit empty ExcludeNames preserved, got %#v", c.Strm.ExcludeNames)
	}
}

func TestStrmConfigPatchMaskingAndClearSentinel(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Strm.SignSecret = "strm-secret-9876"

	patchJSON := `{
		"strm": {
			"enabled": true,
			"output_root": "/mnt/strm",
			"layout_mode": "prefix_map",
			"content_mode": "kurakeep_302",
			"playback_base_url": "https://play.example.com/",
			"sign_secret": "   ",
			"max_subtitle_mb": 25,
			"clean_orphans": true,
			"schedule_source": "storage",
			"schedule_target_dir": " /library/jav/ActressA "
		}
	}`
	var patch AppConfigPatch
	if err := json.Unmarshal([]byte(patchJSON), &patch); err != nil {
		t.Fatalf("unmarshal Strm patch: %v", err)
	}
	cfg.ApplyUpdate(patch)

	if !cfg.Strm.Enabled || cfg.Strm.OutputRoot != "/mnt/strm" || cfg.Strm.LayoutMode != StrmLayoutPrefixMap {
		t.Fatalf("Strm patch did not apply fields: %+v", cfg.Strm)
	}
	if cfg.Strm.MaxSubtitleMB != 25 || !cfg.Strm.CleanOrphans || cfg.Strm.PlaybackBaseURL != "https://play.example.com" {
		t.Fatalf("unexpected Strm state after patch: %+v", cfg.Strm)
	}
	if cfg.Strm.ScheduleSource != StrmScheduleSourceStorage || cfg.Strm.ScheduleTargetDir != "/library/jav/ActressA" {
		t.Fatalf("unexpected Strm schedule state after patch: source=%q target=%q", cfg.Strm.ScheduleSource, cfg.Strm.ScheduleTargetDir)
	}
	if cfg.Strm.SignSecret != "strm-secret-9876" {
		t.Fatalf("empty sign_secret patch overwrote existing secret: %q", cfg.Strm.SignSecret)
	}
	if !cfg.Strm.URLEncode || !cfg.Strm.SyncSubtitles {
		t.Fatalf("partial patch overwrote untouched Strm booleans: %+v", cfg.Strm)
	}

	pub := cfg.ToPublic()
	if !pub.Strm.SignSecretSet || pub.Strm.SignSecretMasked != "••••••9876" {
		t.Fatalf("unexpected PublicStrmConfig masking: %+v", pub.Strm)
	}
	if pub.Strm.ScheduleSource != StrmScheduleSourceStorage || pub.Strm.ScheduleTargetDir != "/library/jav/ActressA" {
		t.Fatalf("unexpected PublicStrmConfig schedule fields: %+v", pub.Strm)
	}
	pubRaw, err := json.Marshal(pub)
	if err != nil {
		t.Fatalf("marshal PublicAppConfig: %v", err)
	}
	if strings.Contains(string(pubRaw), "strm-secret-9876") {
		t.Fatalf("SignSecret leaked into PublicAppConfig JSON: %s", string(pubRaw))
	}

	newSecret := "rotated-secret-1234"
	cfg.ApplyUpdate(AppConfigPatch{
		Strm: &StrmConfigPatch{SignSecret: &newSecret},
	})
	if cfg.Strm.SignSecret != newSecret {
		t.Fatalf("expected rotated SignSecret %q, got %q", newSecret, cfg.Strm.SignSecret)
	}

	clearVal := ClearSecretSentinel
	cfg.ApplyUpdate(AppConfigPatch{
		Strm: &StrmConfigPatch{SignSecret: &clearVal},
	})
	if cfg.Strm.SignSecret != "" {
		t.Fatalf("expected SignSecret cleared via ClearSecretSentinel, got %q", cfg.Strm.SignSecret)
	}
}

func TestStrmConfigExportImportAndEffectiveOutputRoot(t *testing.T) {
	cfg := DefaultConfig()
	if got := cfg.EffectiveStrmOutputRoot(); got != "" {
		t.Fatalf("expected empty EffectiveStrmOutputRoot, got %q", got)
	}
	cfg.Artwork.MetadataRoot = " /meta_root "
	if got := cfg.EffectiveStrmOutputRoot(); got != "/meta_root" {
		t.Fatalf("expected fallback to Artwork.MetadataRoot, got %q", got)
	}
	cfg.Cover.LocalStrmRoot = " /cover_strm "
	if got := cfg.EffectiveStrmOutputRoot(); got != "/cover_strm" {
		t.Fatalf("expected fallback to Cover.LocalStrmRoot, got %q", got)
	}
	cfg.Strm.OutputRoot = " /strm_root "
	if got := cfg.EffectiveStrmOutputRoot(); got != "/strm_root" {
		t.Fatalf("expected Strm.OutputRoot priority, got %q", got)
	}

	cfg.Cd2Token = "cd2-tok-1"
	cfg.Strm.SignSecret = "sign-secret-abc"
	cfg.Strm.ExcludeNames = []string{"@eaDir"}

	redactedExport := cfg.SanitizeForExport(false)
	if redactedExport.Strm.SignSecret != "" || redactedExport.Cd2Token != "" {
		t.Fatalf("SanitizeForExport(false) leaked secrets: strm=%q cd2=%q", redactedExport.Strm.SignSecret, redactedExport.Cd2Token)
	}
	secretExport := cfg.SanitizeForExport(true)
	if secretExport.Strm.SignSecret != "sign-secret-abc" || secretExport.Cd2Token != "cd2-tok-1" {
		t.Fatalf("SanitizeForExport(true) dropped secrets: strm=%q cd2=%q", secretExport.Strm.SignSecret, secretExport.Cd2Token)
	}
	secretExport.Strm.ExcludeNames[0] = "mutated"
	if cfg.Strm.ExcludeNames[0] != "@eaDir" {
		t.Fatal("SanitizeForExport shared Strm slice backing array with source")
	}

	// Importing a redacted export preserves existing SignSecret; __CLEAR__ clears it; new value replaces it.
	imported := cfg.SanitizeForExport(false)
	imported.Strm.Enabled = true
	target := cfg.Clone()
	target.ImportFromConfig(imported)
	if !target.Strm.Enabled || target.Strm.SignSecret != "sign-secret-abc" {
		t.Fatalf("ImportFromConfig failed to preserve SignSecret: %+v", target.Strm)
	}

	imported.Strm.SignSecret = ClearSecretSentinel
	target.ImportFromConfig(imported)
	if target.Strm.SignSecret != "" {
		t.Fatalf("ImportFromConfig failed to clear SignSecret with sentinel: %q", target.Strm.SignSecret)
	}

	imported.Strm.SignSecret = "brand-new-secret"
	target.ImportFromConfig(imported)
	if target.Strm.SignSecret != "brand-new-secret" {
		t.Fatalf("ImportFromConfig failed to replace SignSecret: %q", target.Strm.SignSecret)
	}
}
