package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestSharedAppearance(t *testing.T) {
	env := setupTestEnv(t, "appearance-test")
	const path = "/api/appearance"
	for _, method := range []string{http.MethodGet, http.MethodPatch} {
		if resp, _ := env.doJSON(t, method, path, nil); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s = %d", method, resp.StatusCode)
		}
	}
	env.login(t, "appearance-test")
	check := func(body any, want int) appearanceProfile {
		t.Helper()
		method := http.MethodPatch
		if body == nil {
			method = http.MethodGet
		}
		resp, raw := env.doJSON(t, method, path, body)
		var result appearanceProfile
		if resp.StatusCode != want || (want == http.StatusOK && json.Unmarshal(raw, &result) != nil) {
			t.Fatalf("%s status = %d, body = %s", method, resp.StatusCode, raw)
		}
		return result
	}
	if check(nil, 200).Revision != 0 {
		t.Fatal("unexpected initial profile")
	}
	events, cancel := env.srv.engine.Hub().Subscribe()
	defer cancel()
	a := appearance{Mode: "system", LightPreset: "liquid-dusk", DarkPreset: "liquid-dark", Density: "compact", CustomAccent: "#456789", GlassOpacity: .7}
	first := check(map[string]any{"initial": a}, 200)
	if first.Revision != 1 || first.Appearance != a {
		t.Fatalf("initial: %+v", first)
	}
	select {
	case ev := <-events:
		var got appearanceProfile
		if ev.Type != "appearance" || json.Unmarshal(ev.Data, &got) != nil || got != first {
			t.Fatalf("broadcast: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("no appearance event")
	}
	// A later first login and concurrent edits of unrelated fields must merge.
	b := a
	b.Mode, b.Density = "dark", "modern"
	if check(map[string]any{"initial": b}, 200) != first {
		t.Fatal("second browser replaced migrated settings")
	}
	check(map[string]any{"changes": map[string]any{"mode": "dark"}}, 200)
	check(map[string]any{"changes": map[string]any{"customAccent": "", "ambientGlow": true}}, 200)
	check(map[string]any{"changes": map[string]any{"lightPreset": "sakura-mist", "darkPreset": "midnight-emerald"}}, 200)
	check(map[string]any{"changes": map[string]any{"lightPreset": "warm-parchment", "darkPreset": "obsidian-amber"}}, 200)
	a.Mode, a.CustomAccent, a.AmbientGlow = "dark", "", true
	a.LightPreset, a.DarkPreset = "warm-parchment", "obsidian-amber"
	for field, value := range map[string]any{"customAccent": "blue", "privacyMode": false, "glassOpacity": 1, "density": "full", "mode": "night", "darkPreset": "liquid-glass", "lightPreset": "liquid-dark"} {
		check(map[string]any{"changes": map[string]any{field: value}}, 400)
	}
	if last := check(nil, 200); last.Appearance != a || last.Revision != 5 {
		t.Fatalf("saved profile: %+v", last)
	}
}
