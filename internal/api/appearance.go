package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
)

// KuraKeep has one console account. Only display preferences belong in its
// shared profile. Cover privacy and system color scheme stay device-local.
const appearanceKey = "console_appearance_v1"

var accentPattern = regexp.MustCompile("^#[a-fA-F0-9]{6}$")

type appearance struct {
	Mode         string  `json:"mode"`
	LightPreset  string  `json:"lightPreset"`
	DarkPreset   string  `json:"darkPreset"`
	CustomAccent string  `json:"customAccent"`
	AmbientGlow  bool    `json:"ambientGlow"`
	Density      string  `json:"density"`
	GlassOpacity float64 `json:"glassOpacity"`
}

func (a appearance) valid() bool {
	switch a.LightPreset {
	case "liquid-glass", "liquid-aurora", "liquid-dusk", "sakura-mist", "pure-light", "warm-parchment":
	default:
		return false
	}
	switch a.DarkPreset {
	case "liquid-dark", "midnight-emerald", "velvet-crimson", "obsidian-amber":
	default:
		return false
	}
	return (a.Mode == "light" || a.Mode == "dark" || a.Mode == "system") &&
		(a.CustomAccent == "" || accentPattern.MatchString(a.CustomAccent)) &&
		(a.Density == "modern" || a.Density == "compact") && a.GlassOpacity >= 0.35 && a.GlassOpacity <= 0.95
}

type appearanceProfile struct {
	Revision   int64      `json:"revision"`
	Appearance appearance `json:"appearance"`
}

func (s *Server) loadAppearance(ctx context.Context) (appearanceProfile, error) {
	var profile appearanceProfile
	raw, found, err := s.db.GetKV(ctx, appearanceKey)
	if err != nil || !found {
		return profile, err
	}
	err = json.Unmarshal([]byte(raw), &profile)
	return profile, err
}

func (s *Server) handleGetAppearance(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	profile, err := s.loadAppearance(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取外观设置失败")
		return
	}
	writeJSON(w, http.StatusOK, profile)
}

func (s *Server) handlePatchAppearance(w http.ResponseWriter, r *http.Request) {
	// On the first write only, use the browser's pre-upgrade preferences as
	// the base. A second device joining concurrently must not overwrite it.
	var req struct {
		Initial *appearance     `json:"initial"`
		Changes json.RawMessage `json:"changes"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF ||
		(req.Initial == nil && len(req.Changes) == 0) || (req.Initial != nil && !req.Initial.valid()) {
		writeError(w, http.StatusBadRequest, "外观设置格式有误")
		return
	}
	s.appearanceMu.Lock()
	defer s.appearanceMu.Unlock()
	profile, err := s.loadAppearance(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取外观设置失败")
		return
	}
	next := profile.Appearance
	if profile.Revision == 0 && req.Initial != nil {
		next = *req.Initial
	}
	if len(req.Changes) > 0 {
		patch := json.NewDecoder(bytes.NewReader(req.Changes))
		patch.DisallowUnknownFields()
		if patch.Decode(&next) != nil {
			writeError(w, http.StatusBadRequest, "外观设置字段有误")
			return
		}
	}
	if !next.valid() {
		writeError(w, http.StatusBadRequest, "请检查主题、强调色、密度和透明度")
		return
	}
	if next != profile.Appearance {
		profile.Appearance = next
		profile.Revision++
		data, err := json.Marshal(profile)
		if err != nil || s.db.SetKV(r.Context(), appearanceKey, string(data)) != nil {
			writeError(w, http.StatusInternalServerError, "保存外观设置失败")
			return
		}
		s.engine.Hub().PublishRaw("appearance", data)
	}
	writeJSON(w, http.StatusOK, profile)
}
