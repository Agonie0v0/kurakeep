package config

import (
	"fmt"
	"slices"
	"strings"
)

const (
	// STRM local directory layout modes.
	StrmLayoutPreserveCategory = "preserve_category"
	StrmLayoutFlatLegacy       = "flat_legacy"
	StrmLayoutPrefixMap        = "prefix_map"

	// STRM file content generation modes.
	StrmContentKuraKeep302 = "kurakeep_302"
	StrmContentPathReplace = "path_replace"
	StrmContentURLPrefix   = "url_prefix"

	// KuraKeep playback endpoint delivery modes.
	StrmPlaybackRedirect = "redirect"
	StrmPlaybackProxy    = "proxy"

	// Scheduled STRM sync sources.
	StrmScheduleSourceIndex   = "index"
	StrmScheduleSourceStorage = "storage"
)

var defaultStrmExcludeNames = []string{".kurakeep_recycle", "@eaDir", "#recycle"}

// StrmPrefixRule maps a cloud path prefix to a local STRM subdirectory and optional content prefix.
type StrmPrefixRule struct {
	CloudPrefix   string `json:"cloud_prefix"`
	LocalSubdir   string `json:"local_subdir"`
	ContentPrefix string `json:"content_prefix,omitempty"`
}

// StrmExtraSyncDir configures an additional cloud directory to mirror into the STRM output tree.
type StrmExtraSyncDir struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	CloudDir    string `json:"cloud_dir"`
	LocalSubdir string `json:"local_subdir"`
	Enabled     bool   `json:"enabled"`
}

// StrmConfig configures native STRM generation, URL signing, subtitle mirroring, and orphan cleanup.
type StrmConfig struct {
	Enabled         bool               `json:"enabled"`
	OutputRoot      string             `json:"output_root"`
	LayoutMode      string             `json:"layout_mode"`
	ContentMode     string             `json:"content_mode"`
	PlaybackBaseURL string             `json:"playback_base_url"`
	PlaybackMode    string             `json:"playback_mode"`
	SignSecret      string             `json:"sign_secret"`
	PathReplaceFrom string             `json:"path_replace_from"`
	PathReplaceTo   string             `json:"path_replace_to"`
	URLPrefix       string             `json:"url_prefix"`
	URLStripPrefix  string             `json:"url_strip_prefix"`
	URLEncode       bool               `json:"url_encode"`
	SyncSubtitles   bool               `json:"sync_subtitles"`
	MaxSubtitleMB   int                `json:"max_subtitle_mb"`
	SyncOnIngest    bool               `json:"sync_on_ingest"`
	SyncOnLifecycle bool               `json:"sync_on_lifecycle"`
	CleanOrphans      bool               `json:"clean_orphans"`
	ScheduleEnabled   bool               `json:"schedule_enabled"`
	ScheduleMinutes   int                `json:"schedule_minutes"`
	ScheduleSource    string             `json:"schedule_source"`
	ScheduleTargetDir string             `json:"schedule_target_dir"`
	MinVideoMB        int                `json:"min_video_mb"`
	ExcludeNames    []string           `json:"exclude_names"`
	PrefixRules     []StrmPrefixRule   `json:"prefix_rules"`
	ExtraSyncDirs   []StrmExtraSyncDir `json:"extra_sync_dirs"`
}

// PublicStrmConfig is the API-safe view of StrmConfig with SignSecret masked.
type PublicStrmConfig struct {
	Enabled          bool               `json:"enabled"`
	OutputRoot       string             `json:"output_root"`
	LayoutMode       string             `json:"layout_mode"`
	ContentMode      string             `json:"content_mode"`
	PlaybackBaseURL  string             `json:"playback_base_url"`
	PlaybackMode     string             `json:"playback_mode"`
	SignSecretSet    bool               `json:"sign_secret_set"`
	SignSecretMasked string             `json:"sign_secret_masked"`
	PathReplaceFrom  string             `json:"path_replace_from"`
	PathReplaceTo    string             `json:"path_replace_to"`
	URLPrefix        string             `json:"url_prefix"`
	URLStripPrefix   string             `json:"url_strip_prefix"`
	URLEncode        bool               `json:"url_encode"`
	SyncSubtitles    bool               `json:"sync_subtitles"`
	MaxSubtitleMB    int                `json:"max_subtitle_mb"`
	SyncOnIngest     bool               `json:"sync_on_ingest"`
	SyncOnLifecycle  bool               `json:"sync_on_lifecycle"`
	CleanOrphans      bool               `json:"clean_orphans"`
	ScheduleEnabled   bool               `json:"schedule_enabled"`
	ScheduleMinutes   int                `json:"schedule_minutes"`
	ScheduleSource    string             `json:"schedule_source"`
	ScheduleTargetDir string             `json:"schedule_target_dir"`
	MinVideoMB        int                `json:"min_video_mb"`
	ExcludeNames     []string           `json:"exclude_names"`
	PrefixRules      []StrmPrefixRule   `json:"prefix_rules"`
	ExtraSyncDirs    []StrmExtraSyncDir `json:"extra_sync_dirs"`
}

// StrmConfigPatch represents a partial update payload for StrmConfig.
// Nil pointer fields leave existing values untouched; empty SignSecret preserves existing secret.
type StrmConfigPatch struct {
	Enabled         *bool               `json:"enabled"`
	OutputRoot      *string             `json:"output_root"`
	LayoutMode      *string             `json:"layout_mode"`
	ContentMode     *string             `json:"content_mode"`
	PlaybackBaseURL *string             `json:"playback_base_url"`
	PlaybackMode    *string             `json:"playback_mode"`
	SignSecret      *string             `json:"sign_secret"`
	PathReplaceFrom *string             `json:"path_replace_from"`
	PathReplaceTo   *string             `json:"path_replace_to"`
	URLPrefix       *string             `json:"url_prefix"`
	URLStripPrefix  *string             `json:"url_strip_prefix"`
	URLEncode       *bool               `json:"url_encode"`
	SyncSubtitles   *bool               `json:"sync_subtitles"`
	MaxSubtitleMB   *int                `json:"max_subtitle_mb"`
	SyncOnIngest    *bool               `json:"sync_on_ingest"`
	SyncOnLifecycle *bool               `json:"sync_on_lifecycle"`
	CleanOrphans      *bool               `json:"clean_orphans"`
	ScheduleEnabled   *bool               `json:"schedule_enabled"`
	ScheduleMinutes   *int                `json:"schedule_minutes"`
	ScheduleSource    *string             `json:"schedule_source"`
	ScheduleTargetDir *string             `json:"schedule_target_dir"`
	MinVideoMB        *int                `json:"min_video_mb"`
	ExcludeNames    *[]string           `json:"exclude_names"`
	PrefixRules     *[]StrmPrefixRule   `json:"prefix_rules"`
	ExtraSyncDirs   *[]StrmExtraSyncDir `json:"extra_sync_dirs"`
}

// DefaultStrmConfig returns a StrmConfig populated with safe default values.
func DefaultStrmConfig() StrmConfig {
	return StrmConfig{
		Enabled:         false,
		LayoutMode:      StrmLayoutPreserveCategory,
		ContentMode:     StrmContentKuraKeep302,
		PlaybackMode:    StrmPlaybackRedirect,
		URLEncode:       true,
		SyncSubtitles:   true,
		MaxSubtitleMB:   10,
		SyncOnIngest:    true,
		SyncOnLifecycle: true,
		CleanOrphans:    false,
		ScheduleEnabled: false,
		ScheduleMinutes: 360,
		ScheduleSource:  StrmScheduleSourceIndex,
		MinVideoMB:      0,
		ExcludeNames:    slices.Clone(defaultStrmExcludeNames),
		PrefixRules:     []StrmPrefixRule{},
		ExtraSyncDirs:   []StrmExtraSyncDir{},
	}
}

func (s StrmConfig) clone() StrmConfig {
	out := s
	if s.ExcludeNames != nil {
		out.ExcludeNames = slices.Clone(s.ExcludeNames)
	}
	if s.PrefixRules != nil {
		out.PrefixRules = slices.Clone(s.PrefixRules)
	}
	if s.ExtraSyncDirs != nil {
		out.ExtraSyncDirs = slices.Clone(s.ExtraSyncDirs)
	}
	return out
}

func (s StrmConfig) toPublic() PublicStrmConfig {
	prefixRules := s.PrefixRules
	if prefixRules == nil {
		prefixRules = []StrmPrefixRule{}
	} else {
		prefixRules = slices.Clone(prefixRules)
	}
	extraDirs := s.ExtraSyncDirs
	if extraDirs == nil {
		extraDirs = []StrmExtraSyncDir{}
	} else {
		extraDirs = slices.Clone(extraDirs)
	}
	return PublicStrmConfig{
		Enabled:          s.Enabled,
		OutputRoot:       s.OutputRoot,
		LayoutMode:       s.LayoutMode,
		ContentMode:      s.ContentMode,
		PlaybackBaseURL:  s.PlaybackBaseURL,
		PlaybackMode:     s.PlaybackMode,
		SignSecretSet:    strings.TrimSpace(s.SignSecret) != "",
		SignSecretMasked: MaskSecret(s.SignSecret),
		PathReplaceFrom:  s.PathReplaceFrom,
		PathReplaceTo:    s.PathReplaceTo,
		URLPrefix:        s.URLPrefix,
		URLStripPrefix:   s.URLStripPrefix,
		URLEncode:        s.URLEncode,
		SyncSubtitles:    s.SyncSubtitles,
		MaxSubtitleMB:    s.MaxSubtitleMB,
		SyncOnIngest:     s.SyncOnIngest,
		SyncOnLifecycle:  s.SyncOnLifecycle,
		CleanOrphans:      s.CleanOrphans,
		ScheduleEnabled:   s.ScheduleEnabled,
		ScheduleMinutes:   s.ScheduleMinutes,
		ScheduleSource:    s.ScheduleSource,
		ScheduleTargetDir: s.ScheduleTargetDir,
		MinVideoMB:        s.MinVideoMB,
		ExcludeNames:     nonNilStringSlice(s.ExcludeNames),
		PrefixRules:      prefixRules,
		ExtraSyncDirs:    extraDirs,
	}
}

func (s *StrmConfig) normalize() {
	s.OutputRoot = strings.TrimSpace(s.OutputRoot)
	s.PlaybackBaseURL = strings.TrimRight(strings.TrimSpace(s.PlaybackBaseURL), "/")
	s.SignSecret = normalizeSecretValue(s.SignSecret)
	s.PathReplaceFrom = strings.TrimSpace(s.PathReplaceFrom)
	s.PathReplaceTo = strings.TrimSpace(s.PathReplaceTo)
	s.URLPrefix = strings.TrimRight(strings.TrimSpace(s.URLPrefix), "/")
	s.URLStripPrefix = strings.TrimSpace(s.URLStripPrefix)

	s.LayoutMode = strings.ToLower(strings.TrimSpace(s.LayoutMode))
	switch s.LayoutMode {
	case StrmLayoutPreserveCategory, StrmLayoutFlatLegacy, StrmLayoutPrefixMap:
	default:
		s.LayoutMode = StrmLayoutPreserveCategory
	}

	s.ContentMode = strings.ToLower(strings.TrimSpace(s.ContentMode))
	switch s.ContentMode {
	case StrmContentKuraKeep302, StrmContentPathReplace, StrmContentURLPrefix:
	default:
		s.ContentMode = StrmContentKuraKeep302
	}

	s.PlaybackMode = strings.ToLower(strings.TrimSpace(s.PlaybackMode))
	switch s.PlaybackMode {
	case StrmPlaybackRedirect, StrmPlaybackProxy:
	default:
		s.PlaybackMode = StrmPlaybackRedirect
	}

	if s.MaxSubtitleMB <= 0 {
		s.MaxSubtitleMB = 10
	} else if s.MaxSubtitleMB > 100 {
		s.MaxSubtitleMB = 100
	}

	if s.ScheduleMinutes <= 0 {
		s.ScheduleMinutes = 360
	} else if s.ScheduleMinutes < 10 {
		s.ScheduleMinutes = 10
	}

	s.ScheduleSource = strings.ToLower(strings.TrimSpace(s.ScheduleSource))
	switch s.ScheduleSource {
	case StrmScheduleSourceIndex, StrmScheduleSourceStorage:
	default:
		s.ScheduleSource = StrmScheduleSourceIndex
	}
	s.ScheduleTargetDir = strings.TrimSpace(s.ScheduleTargetDir)

	if s.MinVideoMB < 0 {
		s.MinVideoMB = 0
	}

	if s.ExcludeNames == nil {
		s.ExcludeNames = slices.Clone(defaultStrmExcludeNames)
	} else {
		s.ExcludeNames = cleanUniqueFoldSlice(s.ExcludeNames)
	}

	s.PrefixRules = normalizeStrmPrefixRules(s.PrefixRules)
	s.ExtraSyncDirs = normalizeStrmExtraSyncDirs(s.ExtraSyncDirs)
}

func (s *StrmConfig) applyPatch(p StrmConfigPatch) {
	if p.Enabled != nil {
		s.Enabled = *p.Enabled
	}
	if p.OutputRoot != nil {
		s.OutputRoot = *p.OutputRoot
	}
	if p.LayoutMode != nil {
		s.LayoutMode = *p.LayoutMode
	}
	if p.ContentMode != nil {
		s.ContentMode = *p.ContentMode
	}
	if p.PlaybackBaseURL != nil {
		s.PlaybackBaseURL = *p.PlaybackBaseURL
	}
	if p.PlaybackMode != nil {
		s.PlaybackMode = *p.PlaybackMode
	}
	applySecretPatch(&s.SignSecret, p.SignSecret)
	if p.PathReplaceFrom != nil {
		s.PathReplaceFrom = *p.PathReplaceFrom
	}
	if p.PathReplaceTo != nil {
		s.PathReplaceTo = *p.PathReplaceTo
	}
	if p.URLPrefix != nil {
		s.URLPrefix = *p.URLPrefix
	}
	if p.URLStripPrefix != nil {
		s.URLStripPrefix = *p.URLStripPrefix
	}
	if p.URLEncode != nil {
		s.URLEncode = *p.URLEncode
	}
	if p.SyncSubtitles != nil {
		s.SyncSubtitles = *p.SyncSubtitles
	}
	if p.MaxSubtitleMB != nil {
		s.MaxSubtitleMB = *p.MaxSubtitleMB
	}
	if p.SyncOnIngest != nil {
		s.SyncOnIngest = *p.SyncOnIngest
	}
	if p.SyncOnLifecycle != nil {
		s.SyncOnLifecycle = *p.SyncOnLifecycle
	}
	if p.CleanOrphans != nil {
		s.CleanOrphans = *p.CleanOrphans
	}
	if p.ScheduleEnabled != nil {
		s.ScheduleEnabled = *p.ScheduleEnabled
	}
	if p.ScheduleMinutes != nil {
		s.ScheduleMinutes = *p.ScheduleMinutes
	}
	if p.ScheduleSource != nil {
		s.ScheduleSource = *p.ScheduleSource
	}
	if p.ScheduleTargetDir != nil {
		s.ScheduleTargetDir = *p.ScheduleTargetDir
	}
	if p.MinVideoMB != nil {
		s.MinVideoMB = *p.MinVideoMB
	}
	if p.ExcludeNames != nil {
		s.ExcludeNames = cleanUniqueFoldSlice(*p.ExcludeNames)
	}
	if p.PrefixRules != nil {
		if *p.PrefixRules == nil {
			s.PrefixRules = []StrmPrefixRule{}
		} else {
			s.PrefixRules = slices.Clone(*p.PrefixRules)
		}
	}
	if p.ExtraSyncDirs != nil {
		if *p.ExtraSyncDirs == nil {
			s.ExtraSyncDirs = []StrmExtraSyncDir{}
		} else {
			s.ExtraSyncDirs = slices.Clone(*p.ExtraSyncDirs)
		}
	}
}

func cleanUniqueFoldSlice(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, raw := range in {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func normalizeStrmPrefixRules(in []StrmPrefixRule) []StrmPrefixRule {
	if len(in) == 0 {
		return []StrmPrefixRule{}
	}
	out := make([]StrmPrefixRule, 0, len(in))
	for _, r := range in {
		cp := strings.TrimSpace(r.CloudPrefix)
		ls := strings.Trim(strings.ReplaceAll(strings.TrimSpace(r.LocalSubdir), `\`, "/"), "/")
		ct := strings.TrimSpace(r.ContentPrefix)
		if cp == "" || (ls == "" && ct == "") {
			continue
		}
		out = append(out, StrmPrefixRule{
			CloudPrefix:   cp,
			LocalSubdir:   ls,
			ContentPrefix: ct,
		})
	}
	return out
}

func normalizeStrmExtraSyncDirs(in []StrmExtraSyncDir) []StrmExtraSyncDir {
	if len(in) == 0 {
		return []StrmExtraSyncDir{}
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]StrmExtraSyncDir, 0, len(in))
	for i, d := range in {
		cloudDir := strings.TrimSpace(d.CloudDir)
		if cloudDir == "" {
			continue
		}
		name := strings.TrimSpace(d.Name)
		localSubdir := strings.Trim(strings.ReplaceAll(strings.TrimSpace(d.LocalSubdir), `\`, "/"), "/")

		id := sanitizeCategoryID(d.ID)
		explicitID := id != ""
		if explicitID {
			if _, dup := seen[id]; dup {
				continue
			}
		} else {
			base := sanitizeCategoryID(name)
			if base == "" {
				base = fmt.Sprintf("extra-%d", i+1)
			}
			id = base
			for suffix := 2; ; suffix++ {
				if _, dup := seen[id]; !dup {
					break
				}
				id = fmt.Sprintf("%s-%d", base, suffix)
			}
		}
		seen[id] = struct{}{}

		if name == "" {
			name = id
		}
		out = append(out, StrmExtraSyncDir{
			ID:          id,
			Name:        name,
			CloudDir:    cloudDir,
			LocalSubdir: localSubdir,
			Enabled:     d.Enabled,
		})
	}
	return out
}
