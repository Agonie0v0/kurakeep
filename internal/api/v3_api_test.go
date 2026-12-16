package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/db"
)

func decodeMap(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return m
}

func configureStorage(t *testing.T, env *testEnv, extra map[string]any) {
	t.Helper()
	body := map[string]any{"backend": "cd2", "cd2_address": "127.0.0.1:19798", "cd2_token": "tok"}
	for k, v := range extra {
		body[k] = v
	}
	if resp, raw := env.doJSON(t, http.MethodPut, "/api/config", body); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config status = %d, body=%s", resp.StatusCode, raw)
	}
}

func TestV3LibrarySummaryAndHistoryFilters(t *testing.T) {
	env := setupTestEnv(t, "secret")

	if resp, _ := env.doJSON(t, http.MethodGet, "/api/library/summary", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated library/summary status = %d, want 401", resp.StatusCode)
	}
	env.login(t, "secret")

	// Empty library must serialize [] / {} instead of null.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/library/summary", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("library/summary status = %d, body=%s", resp.StatusCode, raw)
	}
	empty := decodeMap(t, raw)
	if a, ok := empty["actors"].([]any); !ok || len(a) != 0 {
		t.Fatalf("empty actors = %v, want []", empty["actors"])
	}
	if p, ok := empty["providers"].([]any); !ok || len(p) != 0 {
		t.Fatalf("empty providers = %v, want []", empty["providers"])
	}
	if _, ok := empty["suffix_counts"].(map[string]any); !ok {
		t.Fatalf("suffix_counts = %v, want object", empty["suffix_counts"])
	}

	ctx := context.Background()
	for _, it := range []*db.HistoryItem{
		{Ts: 1700000001, MediaType: "jav", Action: "ingested", OriginalName: "a.mp4", JavProvider: "FANZA", JavActors: []string{"三上悠亚"}, JavSuffix: "-C"},
		{Ts: 1700000002, MediaType: "jav", Action: "ingested", OriginalName: "b.mp4", JavProvider: "AVBASE", JavActors: []string{"三上悠亚", "桥本有菜"}, JavSuffix: "-UC"},
		{Ts: 1700000003, MediaType: "jav", Action: "ingested", OriginalName: "c.mp4", JavProvider: "FANZA", JavActors: []string{"桥本有菜"}},
	} {
		if err := env.db.InsertHistory(ctx, it); err != nil {
			t.Fatalf("InsertHistory: %v", err)
		}
	}

	_, raw = env.doJSON(t, http.MethodGet, "/api/library/summary", nil)
	var sum db.LibrarySummary
	if err := json.Unmarshal(raw, &sum); err != nil {
		t.Fatalf("decode summary: %v", err)
	}
	if sum.Totals.TotalIngested != 3 || len(sum.Actors) != 2 || sum.Actors[0].Count != 2 {
		t.Fatalf("summary = %+v", sum)
	}
	if sum.SuffixCounts["C"] != 2 || sum.SuffixCounts["U"] != 1 {
		t.Fatalf("suffix counts = %+v", sum.SuffixCounts)
	}

	total := func(query string) int {
		t.Helper()
		resp, raw := env.doJSON(t, http.MethodGet, "/api/history?"+query, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/history?%s status = %d, body=%s", query, resp.StatusCode, raw)
		}
		return int(decodeMap(t, raw)["total"].(float64))
	}
	if got := total("actor=桥本有菜"); got != 2 {
		t.Fatalf("actor filter total = %d, want 2", got)
	}
	if got := total("provider=fanza"); got != 2 {
		t.Fatalf("provider filter total = %d, want 2", got)
	}
	if got := total("suffix=U"); got != 1 {
		t.Fatalf("suffix filter total = %d, want 1", got)
	}
	if got := total("actor=桥本有菜&provider=AVBASE&suffix=C"); got != 1 {
		t.Fatalf("combined filter total = %d, want 1", got)
	}

	resp, raw = env.doJSON(t, http.MethodGet, "/api/history/export?format=csv&actor=桥本有菜&provider=FANZA", nil)
	if resp.StatusCode != http.StatusOK || strings.Count(string(raw), "c.mp4") != 1 || strings.Contains(string(raw), "a.mp4") {
		t.Fatalf("export filter mismatch: status=%d body=%s", resp.StatusCode, raw)
	}
}

func TestV3ExplorerRequiresStorageConfig(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	resp, raw := env.doJSON(t, http.MethodGet, "/api/explorer/roots", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("roots status = %d, body=%s", resp.StatusCode, raw)
	}
	for _, it := range decodeMap(t, raw)["items"].([]any) {
		if it.(map[string]any)["configured"] != false {
			t.Fatalf("roots must be unconfigured without credentials: %s", raw)
		}
	}

	cases := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/explorer/list", nil},
		{http.MethodPost, "/api/explorer/mkdir", map[string]any{"parent_ref": "/", "name": "x"}},
		{http.MethodPost, "/api/explorer/rename", map[string]any{"id": "/a", "new_name": "b"}},
		{http.MethodPost, "/api/explorer/delete", map[string]any{"ids": []string{"/a"}}},
	}
	for _, c := range cases {
		resp, raw := env.doJSON(t, c.method, c.path, c.body)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "尚未配置") {
			t.Fatalf("%s %s status = %d, body=%s, want 400 with friendly message", c.method, c.path, resp.StatusCode, raw)
		}
	}
}

func TestV3ExplorerFlow(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{"mixed_inbox": "/inbox", "jav_library": "/lib/jav"})

	env.ms.ensurePath("/inbox")
	env.ms.ensurePath("/lib/jav")
	env.ms.addDir("/inbox", "Zeta", 5)
	env.ms.addDir("/inbox", "alpha", 6)
	env.ms.addFile("/inbox", "movie.mp4", 1000, 7)
	env.ms.addFile("/inbox", "movie.srt", 10, 7)
	env.ms.addFile("/inbox", "poster.jpg", 10, 7)
	env.ms.addFile("/inbox", "readme.txt", 1, 7)
	env.ms.addFile("/inbox", "最新地址 点击进入.jpg", 1, 7)
	env.ms.addFile("/inbox", "notes.dat", 1, 7)
	env.ms.addFile("/inbox", "永久地址.mp4", 1000, 7)

	resp, raw := env.doJSON(t, http.MethodGet, "/api/explorer/roots", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("roots status = %d", resp.StatusCode)
	}
	roots := decodeMap(t, raw)
	if roots["backend"] != "cd2" {
		t.Fatalf("roots backend = %v", roots["backend"])
	}
	configured := map[string]bool{}
	for _, it := range roots["items"].([]any) {
		m := it.(map[string]any)
		configured[m["key"].(string)] = m["configured"].(bool)
	}
	if !configured["root"] || !configured["mixed_inbox"] || !configured["jav_library"] || configured["cn_library"] || configured["jav_inbox"] {
		t.Fatalf("roots configured map = %v", configured)
	}

	resp, raw = env.doJSON(t, http.MethodGet, "/api/explorer/list?ref=/inbox", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d, body=%s", resp.StatusCode, raw)
	}
	var list struct {
		Backend string         `json:"backend"`
		Current string         `json:"current"`
		Parent  string         `json:"parent"`
		Items   []explorerItem `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	if list.Current != "/inbox" || list.Parent != "/" && list.Parent != "" || list.Backend != "cd2" {
		t.Fatalf("list envelope = %+v", list)
	}
	if len(list.Items) < 9 || !list.Items[0].IsDir || !list.Items[1].IsDir || list.Items[0].Name != "alpha" || list.Items[1].Name != "Zeta" {
		t.Fatalf("dirs must come first and sort by name: %+v", list.Items)
	}
	kinds := map[string]explorerItem{}
	for _, it := range list.Items {
		kinds[it.Name] = it
	}
	want := map[string]struct {
		kind string
		junk bool
	}{
		"movie.mp4":     {"video", false},
		"movie.srt":     {"subtitle", false},
		"poster.jpg":    {"image", false},
		"readme.txt":    {"junk", true},
		"最新地址 点击进入.jpg": {"image", true},
		"notes.dat":     {"other", false},
		"永久地址.mp4":      {"video", false},
		"alpha":         {"dir", false},
	}
	for name, w := range want {
		got, ok := kinds[name]
		if !ok || got.Kind != w.kind || got.IsJunk != w.junk {
			t.Fatalf("entry %q = %+v, want kind=%s junk=%v", name, got, w.kind, w.junk)
		}
	}

	// mkdir validation + success
	for _, bad := range []string{"", "  ", "a/b", `a\b`} {
		if resp, _ := env.doJSON(t, http.MethodPost, "/api/explorer/mkdir", map[string]any{"parent_ref": "/inbox", "name": bad}); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("mkdir name %q status = %d, want 400", bad, resp.StatusCode)
		}
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/explorer/mkdir", map[string]any{"parent_ref": "/inbox", "name": "新目录"})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["id"] != "/inbox/新目录" {
		t.Fatalf("mkdir status = %d, body=%s", resp.StatusCode, raw)
	}

	// rename validation + success
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/explorer/rename", map[string]any{"id": "/inbox/新目录", "new_name": "a/b"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("rename invalid name status = %d, want 400", resp.StatusCode)
	}
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/explorer/rename", map[string]any{"id": "", "new_name": "x"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("rename empty id status = %d, want 400", resp.StatusCode)
	}
	if resp, raw := env.doJSON(t, http.MethodPost, "/api/explorer/rename", map[string]any{"id": "/inbox/新目录", "new_name": "改名后"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("rename status = %d, body=%s", resp.StatusCode, raw)
	}

	// delete validation, protection and success
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/explorer/delete", map[string]any{"ids": []string{}}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("delete empty ids status = %d, want 400", resp.StatusCode)
	}
	for _, id := range []string{"/", "/inbox", "/lib/jav/"} {
		if resp, _ := env.doJSON(t, http.MethodPost, "/api/explorer/delete", map[string]any{"ids": []string{id}}); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("delete protected %q status = %d, want 400", id, resp.StatusCode)
		}
	}
	if resp, raw := env.doJSON(t, http.MethodPost, "/api/explorer/delete", map[string]any{"ids": []string{"/inbox/readme.txt", "/inbox/改名后"}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("delete status = %d, body=%s", resp.StatusCode, raw)
	}

	_, raw = env.doJSON(t, http.MethodGet, "/api/explorer/list?ref=/inbox", nil)
	if strings.Contains(string(raw), "readme.txt") || strings.Contains(string(raw), "改名后") {
		t.Fatalf("deleted entries still listed: %s", raw)
	}

	logs, err := env.db.QueryLogs(context.Background(), 50, "", "")
	if err != nil {
		t.Fatal(err)
	}
	audit := 0
	for _, l := range logs {
		if l.Module == "explorer" {
			audit++
		}
	}
	if audit != 3 {
		t.Fatalf("explorer audit logs = %d, want 3 (mkdir/rename/delete)", audit)
	}
}

func TestV3ScraperSearchAndMovie(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	if resp, _ := env.doJSON(t, http.MethodPost, "/api/scraper/search", map[string]any{"query": "   "}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty query status = %d, want 400", resp.StatusCode)
	}
	configureStorage(t, env, map[string]any{"scraper": map[string]any{"enabled": false}})
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/scraper/search", map[string]any{"query": "SSIS-001"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("disabled search status = %d, want 400", resp.StatusCode)
	}
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/scraper/movie?provider=FANZA&id=ssis001", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("disabled movie status = %d, want 400", resp.StatusCode)
	}

	configureStorage(t, env, map[string]any{"scraper": map[string]any{"enabled": true}})

	resp, raw := env.doJSON(t, http.MethodGet, "/api/scraper/providers", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("providers status = %d, body=%s", resp.StatusCode, raw)
	}
	if provs, ok := decodeMap(t, raw)["providers"].([]any); !ok || len(provs) == 0 {
		t.Fatalf("expected built-in providers list, got %s", raw)
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/scraper/search", map[string]any{"query": "SSIS-001"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search status = %d, body=%s", resp.StatusCode, raw)
	}
	if items := decodeMap(t, raw)["items"].([]any); len(items) != 1 || items[0].(map[string]any)["provider"] != "FANZA" {
		t.Fatalf("search items = %s", raw)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/scraper/search", map[string]any{"query": "NOPE-999"})
	if items, ok := decodeMap(t, raw)["items"].([]any); resp.StatusCode != http.StatusOK || !ok || len(items) != 0 {
		t.Fatalf("empty search must return items [], got %d %s", resp.StatusCode, raw)
	}

	if resp, _ := env.doJSON(t, http.MethodGet, "/api/scraper/movie?provider=FANZA", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("movie missing id status = %d, want 400", resp.StatusCode)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/scraper/movie?provider=FANZA&id=ssis001", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("movie status = %d, body=%s", resp.StatusCode, raw)
	}
	m := decodeMap(t, raw)
	if m["movie"].(map[string]any)["number"] != "SSIS-001" {
		t.Fatalf("movie = %s", raw)
	}
	dir, _ := m["preview_dir"].(string)
	file, _ := m["preview_file"].(string)
	nfoPrev, _ := m["nfo_preview"].(string)
	if !strings.Contains(dir, "SSIS-001") || !strings.Contains(dir, "三上悠亚") || !strings.HasPrefix(file, "SSIS-001") || !strings.HasSuffix(file, ".mp4") || !strings.Contains(nfoPrev, "<movie>") {
		t.Fatalf("preview_dir=%q preview_file=%q nfo=%q", dir, file, nfoPrev)
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/scraper/url", map[string]any{"url": "https://www.dmm.co.jp/digital/videoa/-/detail/=/cid=ssis001/"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scraper/url status = %d, body=%s", resp.StatusCode, raw)
	}
	if decodeMap(t, raw)["movie"].(map[string]any)["number"] != "SSIS-001" {
		t.Fatalf("scraper/url unexpected body: %s", raw)
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/scraper/plugins/test", map[string]any{
		"mode": "validate",
		"plugin": map[string]any{
			"id":              "custom_json",
			"name":            "Custom JSON",
			"type":            "json_rule",
			"allowed_domains": []string{"example.com"},
			"search_url":      "https://example.com/search?q={{number}}",
			"detail_url":      "https://example.com/movie/{{id}}",
			"search_rules":    map[string]string{"id": "json:id", "title": "json:title"},
			"rules":           map[string]string{"number": "json:number", "title": "json:title"},
		},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["valid"] != true {
		t.Fatalf("plugins/test status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/scraper/cache/clear", nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true {
		t.Fatalf("cache/clear status=%d body=%s", resp.StatusCode, raw)
	}
}

func TestV3DiagnosticsCheck(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	assertShape := func(raw []byte) map[string]any {
		t.Helper()
		m := decodeMap(t, raw)
		for _, key := range []string{"storage", "scraper", "translator", "openapi", "ffmpeg", "ai", "scheduler"} {
			if _, ok := m[key].(map[string]any); !ok {
				t.Fatalf("missing object %q in %s", key, raw)
			}
		}
		if _, ok := m["scraper_providers"].([]any); !ok {
			t.Fatalf("missing scraper_providers array in %s", raw)
		}
		if m["checked_at"].(float64) <= 0 {
			t.Fatalf("checked_at = %v", m["checked_at"])
		}
		for key, fields := range map[string][]string{
			"storage":    {"ok", "backend", "latency_ms", "message"},
			"scraper":    {"enabled", "ok", "providers_count", "latency_ms", "message"},
			"translator": {"enabled", "configured", "provider", "target_lang", "message"},
			"openapi":    {"enabled", "allow_organize_submit", "active_keys", "webhook_configured"},
			"ffmpeg":     {"ok", "message"},
			"ai":         {"enabled", "configured", "model", "message"},
			"scheduler":  {"enabled", "next_run_at", "last_run_at"},
		} {
			obj := m[key].(map[string]any)
			for _, f := range fields {
				if v, ok := obj[f]; !ok || v == nil {
					t.Fatalf("%s.%s missing or null in %s", key, f, raw)
				}
			}
		}
		return m
	}

	if resp, raw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{"scraper": map[string]any{"enabled": false}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("disable scraper status = %d, body=%s", resp.StatusCode, raw)
	}
	resp, raw := env.doJSON(t, http.MethodPost, "/api/diagnostics/check", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("diagnostics (no config) status = %d, body=%s", resp.StatusCode, raw)
	}
	m := assertShape(raw)
	if m["storage"].(map[string]any)["ok"] != false || m["scraper"].(map[string]any)["ok"] != false {
		t.Fatalf("unconfigured probes must report ok=false: %s", raw)
	}

	configureStorage(t, env, map[string]any{"scraper": map[string]any{"enabled": true}})
	resp, raw = env.doJSON(t, http.MethodPost, "/api/diagnostics/check", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("diagnostics (configured) status = %d, body=%s", resp.StatusCode, raw)
	}
	m = assertShape(raw)
	if m["storage"].(map[string]any)["ok"] != true {
		t.Fatalf("storage probe should pass with mock: %s", raw)
	}
	svc := m["scraper"].(map[string]any)
	if svc["ok"] != true || svc["providers_count"].(float64) < 1 {
		t.Fatalf("scraper = %v", svc)
	}

	// Sanitized diagnostics export must never leak plaintext secrets.
	_, _ = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"cd2_token": "super-secret-cd2-999",
		"translator": map[string]any{
			"enabled": true,
			"api_key": "super-secret-tr-999",
		},
	})
	resp, raw = env.doJSON(t, http.MethodGet, "/api/diagnostics/export", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("diagnostics/export status = %d, body=%s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), "super-secret-") {
		t.Fatalf("diagnostics/export leaked plaintext secrets: %s", raw)
	}
}
