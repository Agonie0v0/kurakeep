package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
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
	env.ms.addFile("/inbox", "永久地址.mp4", 100<<20, 7)
	env.ms.addFile("/inbox", "社 區 最 新 情 報.mp4", 14<<20, 7)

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
		"社 區 最 新 情 報.mp4": {"junk", true},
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

func TestScraperPluginTestSSRFAndImageCSP(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	// 1. Both flat and nested plugin payloads must ignore allow_private_hosts=true and reject private hosts.
	for _, payload := range []map[string]any{
		{
			"mode":                "validate",
			"id":                  "local_probe",
			"name":                "Local Probe",
			"type":                "json_rule",
			"allowed_domains":     []string{"127.0.0.1"},
			"allow_private_hosts": true,
			"search_url":          "http://127.0.0.1:8080/s?q={{number}}",
			"detail_url":          "http://127.0.0.1:8080/d/{{id}}",
			"search_rules":        map[string]string{"id": "json:id"},
			"rules":               map[string]string{"title": "json:title"},
		},
		{
			"mode":   "live",
			"sample": "SSIS-001",
			"plugin": map[string]any{
				"id":                  "nested_probe",
				"name":                "Nested Probe",
				"type":                "json_rule",
				"allowed_domains":     []string{"localhost"},
				"allow_private_hosts": true,
				"search_url":          "http://localhost:8080/s?q={{number}}",
				"detail_url":          "http://localhost:8080/d/{{id}}",
				"search_rules":        map[string]string{"id": "json:id"},
				"rules":               map[string]string{"title": "json:title"},
			},
		},
	} {
		resp, raw := env.doJSON(t, http.MethodPost, "/api/scraper/plugins/test", payload)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("plugins/test status=%d body=%s", resp.StatusCode, raw)
		}
		res := decodeMap(t, raw)
		if res["valid"] != false || res["ok"] != false {
			t.Fatalf("expected private host plugin test to be rejected, got %s", raw)
		}
	}

	// 2. Live plugin test inherits global scraper proxy_url & user_agent.
	var sawProxy atomic.Bool
	var sawUA atomic.Value
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawProxy.Store(true)
		sawUA.Store(r.Header.Get("User-Agent"))
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/s") {
			_, _ = w.Write([]byte(`{"items":[{"id":"m1","title":"Proxy Title"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"number":"SSIS-001","title":"Proxy Movie"}`))
	}))
	t.Cleanup(proxySrv.Close)

	configureStorage(t, env, map[string]any{
		"scraper": map[string]any{
			"enabled":    true,
			"proxy_url":  proxySrv.URL,
			"user_agent": "KuraKeep-PluginTest-UA/2.0",
		},
	})
	resp, raw := env.doJSON(t, http.MethodPost, "/api/scraper/plugins/test", map[string]any{
		"mode":   "live",
		"sample": "SSIS-001",
		"plugin": map[string]any{
			"id":              "proxy_json",
			"name":            "Proxy JSON",
			"type":            "json_rule",
			"allowed_domains": []string{"93.184.216.34"},
			"search_url":      "http://93.184.216.34/s?q={{number}}",
			"detail_url":      "http://93.184.216.34/d/{{id}}",
			"results_path":    "items",
			"search_rules":    map[string]string{"id": "json:id", "title": "json:title"},
			"rules":           map[string]string{"number": "json:number", "title": "json:title"},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("live plugin test status=%d body=%s", resp.StatusCode, raw)
	}
	liveRes := decodeMap(t, raw)
	if liveRes["ok"] != true || !sawProxy.Load() || sawUA.Load() != "KuraKeep-PluginTest-UA/2.0" {
		t.Fatalf("expected plugin test to use global proxy & UA: res=%s proxy=%v ua=%v", raw, sawProxy.Load(), sawUA.Load())
	}

	// 3. /api/scraper/image sets CSP sandbox and rejects non-raster images (e.g., SVG / ICO).
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xD9})
		case "/evil.svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
		case "/icon.ico":
			w.Header().Set("Content-Type", "image/x-icon")
			_, _ = w.Write([]byte{0x00, 0x00, 0x01, 0x00, 0x01, 0x00})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(imgSrv.Close)

	allowPrivateScraperFactory := func(cfg config.AppConfig) (*scraper.Engine, error) {
		return scraper.New(scraper.Config{
			TimeoutSec:             5,
			AllowPrivateImageHosts: true,
		})
	}
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	eng := engine.New(database, engine.NewHub(), engine.WithScraperFactory(allowPrivateScraperFactory))
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithScraperFactory(allowPrivateScraperFactory))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	imgEnv := &testEnv{
		db:     database,
		srv:    srv,
		httpTS: ts,
		client: newJarClient(t),
	}
	imgEnv.login(t, "secret")
	configureStorage(t, imgEnv, map[string]any{"scraper": map[string]any{"enabled": true}})

	okResp, _ := imgEnv.doJSON(t, http.MethodGet, "/api/scraper/image?url="+url.QueryEscape(imgSrv.URL+"/ok.jpg"), nil)
	if okResp.StatusCode != http.StatusOK ||
		okResp.Header.Get("Content-Security-Policy") != "default-src 'none'; sandbox" ||
		okResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unexpected ok image headers: status=%d csp=%q xcto=%q",
			okResp.StatusCode, okResp.Header.Get("Content-Security-Policy"), okResp.Header.Get("X-Content-Type-Options"))
	}
	for _, bad := range []string{"/evil.svg", "/icon.ico"} {
		badResp, _ := imgEnv.doJSON(t, http.MethodGet, "/api/scraper/image?url="+url.QueryEscape(imgSrv.URL+bad), nil)
		if badResp.StatusCode == http.StatusOK || badResp.StatusCode < 400 {
			t.Fatalf("expected non-raster image %s to be rejected, got status=%d", bad, badResp.StatusCode)
		}
	}
	_ = time.Second
}

func TestEmbyImageProxyCSPAndSVGRejection(t *testing.T) {
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Items/emby-svg/Images/Primary":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
		case "/Items/emby-jpg/Images/Primary":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xD9})
		default:
			http.NotFound(w, r)
		}
	}))
	defer embySrv.Close()

	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	if resp, raw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"emby": map[string]any{
			"enabled":  true,
			"base_url": embySrv.URL,
			"api_key":  "emby-secret",
		},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config emby status=%d body=%s", resp.StatusCode, raw)
	}

	if resp, raw := env.doJSON(t, http.MethodGet, "/api/emby/items/emby-svg/image/Primary", nil); resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 UnsupportedMediaType for Emby SVG image, got %d body=%s", resp.StatusCode, raw)
	}

	imgResp, imgBody := env.doJSON(t, http.MethodGet, "/api/emby/items/emby-jpg/image/Primary", nil)
	if imgResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for valid Emby JPEG image, got %d body=%s", imgResp.StatusCode, imgBody)
	}
	if imgResp.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("unexpected Content-Type = %q", imgResp.Header.Get("Content-Type"))
	}
	if imgResp.Header.Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Fatalf("missing sandbox CSP on Emby image proxy: %q", imgResp.Header.Get("Content-Security-Policy"))
	}
	if imgResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header on Emby image proxy: %q", imgResp.Header.Get("X-Content-Type-Options"))
	}
}

func TestCategoryWatchSyncPreservesManualRootsAndDisablesRemovedOrDisabledCategories(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	ctx := context.Background()
	javRoot := &db.LibraryRoot{
		Name: "JAV Cat", CategoryID: "jav", Backend: config.BackendLocal,
		RootKind: "library", RootPath: "/lib/jav", WatchEnabled: false,
	}
	customRoot := &db.LibraryRoot{
		Name: "Custom Cat", CategoryID: "custom_cat", Backend: config.BackendLocal,
		RootKind: "library", RootPath: "/lib/custom", WatchEnabled: false,
	}
	manualRoot := &db.LibraryRoot{
		Name: "Manual Only", CategoryID: "manual_only", Backend: config.BackendLocal,
		RootKind: "library", RootPath: "/lib/manual", WatchEnabled: true, WatchIntervalSec: 120,
	}
	for _, r := range []*db.LibraryRoot{javRoot, customRoot, manualRoot} {
		if err := env.db.UpsertLibraryRoot(ctx, r); err != nil {
			t.Fatalf("UpsertLibraryRoot(%s): %v", r.Name, err)
		}
	}

	// Step 1: enable watch on jav & custom_cat; manualRoot must stay watched.
	resp, raw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"categories": []map[string]any{
			{"id": "jav", "name": "日区", "enabled": true, "pipeline": "scrape", "scraper": "builtin", "library_dir": "/lib/jav", "watch_enabled": true, "watch_interval_sec": 300},
			{"id": "cn", "name": "国产", "enabled": true, "pipeline": "direct", "scraper": "none", "library_dir": "/lib/cn", "watch_enabled": false, "watch_interval_sec": 600},
			{"id": "custom_cat", "name": "自定义", "enabled": true, "pipeline": "scrape", "scraper": "builtin", "library_dir": "/lib/custom", "watch_enabled": true, "watch_interval_sec": 450},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("step 1 PUT /api/config status=%d body=%s", resp.StatusCode, raw)
	}

	// Step 2: edit unrelated category (cn only), leaving jav & custom_cat untouched -> manualRoot and watched categories stay watched.
	resp, raw = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"categories": []map[string]any{
			{"id": "jav", "name": "日区", "enabled": true, "pipeline": "scrape", "scraper": "builtin", "library_dir": "/lib/jav", "watch_enabled": true, "watch_interval_sec": 300},
			{"id": "cn", "name": "国产更新", "enabled": true, "pipeline": "direct", "scraper": "none", "inbox_dir": "/inbox/cn2", "library_dir": "/lib/cn", "watch_enabled": false, "watch_interval_sec": 600},
			{"id": "custom_cat", "name": "自定义", "enabled": true, "pipeline": "scrape", "scraper": "builtin", "library_dir": "/lib/custom", "watch_enabled": true, "watch_interval_sec": 450},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("step 2 PUT /api/config status=%d body=%s", resp.StatusCode, raw)
	}
	gotManual, _ := env.db.GetLibraryRoot(ctx, manualRoot.ID)
	gotJav, _ := env.db.GetLibraryRoot(ctx, javRoot.ID)
	gotCustom, _ := env.db.GetLibraryRoot(ctx, customRoot.ID)
	if !gotManual.WatchEnabled || !gotJav.WatchEnabled || !gotCustom.WatchEnabled {
		t.Fatalf("unrelated category edit altered watch states: manual=%v jav=%v custom=%v", gotManual.WatchEnabled, gotJav.WatchEnabled, gotCustom.WatchEnabled)
	}

	// Step 3: disable jav and remove custom_cat -> both category roots disabled, manualRoot preserved.
	resp, raw = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"categories": []map[string]any{
			{"id": "jav", "name": "日区", "enabled": false, "pipeline": "scrape", "scraper": "builtin", "library_dir": "/lib/jav", "watch_enabled": true, "watch_interval_sec": 300},
			{"id": "cn", "name": "国产更新", "enabled": true, "pipeline": "direct", "scraper": "none", "inbox_dir": "/inbox/cn2", "library_dir": "/lib/cn", "watch_enabled": false, "watch_interval_sec": 600},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("step 3 PUT /api/config status=%d body=%s", resp.StatusCode, raw)
	}
	gotManual, _ = env.db.GetLibraryRoot(ctx, manualRoot.ID)
	gotJav, _ = env.db.GetLibraryRoot(ctx, javRoot.ID)
	gotCustom, _ = env.db.GetLibraryRoot(ctx, customRoot.ID)
	if !gotManual.WatchEnabled {
		t.Fatalf("manual root WatchEnabled should remain true, got false")
	}
	if gotJav.WatchEnabled {
		t.Fatalf("disabled category root should have WatchEnabled=false")
	}
	if gotCustom.WatchEnabled {
		t.Fatalf("removed watched category root should have WatchEnabled=false")
	}
}
