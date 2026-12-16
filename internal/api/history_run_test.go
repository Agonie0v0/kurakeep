package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/db"
)

func TestHistoryRunFilter(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	for _, item := range []db.HistoryItem{
		{RunID: 123, Ts: 10, DryRun: true, Action: "ingested", OriginalName: "first.mp4", KeptFiles: []string{"first.mp4"}},
		{RunID: 123, Ts: 10, DryRun: true, Action: "review", OriginalName: "second.mp4"},
		{RunID: 1234, Ts: 20, Action: "ingested", OriginalName: "other.mp4"},
	} {
		if err := env.db.InsertHistory(context.Background(), &item); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		query string
		total int
		first string
	}{
		{"", 3, "other.mp4"},
		{"run_id=", 3, "other.mp4"},
		{"run_id=123", 2, "second.mp4"},
		{"run_id=123&page=2&page_size=1", 2, "first.mp4"},
		{"run_id=123&action=ingested&q=first", 1, "first.mp4"},
		{"run_id=123&action=ingested&only_live=1", 0, ""},
		{"run_id=124", 0, ""},
	} {
		resp, raw := env.doJSON(t, http.MethodGet, "/api/history?"+tc.query, nil)
		var result struct {
			Total int              `json:"total"`
			Items []db.HistoryItem `json:"items"`
		}
		if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &result) != nil || result.Total != tc.total {
			t.Fatalf("query %q returned %d %s", tc.query, resp.StatusCode, raw)
		}
		if tc.total == 0 {
			if result.Items == nil || len(result.Items) != 0 {
				t.Fatalf("query %q expected empty array, got %s", tc.query, raw)
			}
		} else if len(result.Items) == 0 || result.Items[0].OriginalName != tc.first {
			t.Fatalf("query %q expected first file %q, got %s", tc.query, tc.first, raw)
		}
	}

	resp, raw := env.doJSON(t, http.MethodGet, "/api/history/export?run_id=123", nil)
	var exported []db.HistoryItem
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &exported) != nil || len(exported) != 2 {
		t.Fatalf("export returned %d %s", resp.StatusCode, raw)
	}
	for _, item := range exported {
		if item.RunID != 123 || !item.DryRun {
			t.Fatalf("unexpected export item: %+v", item)
		}
	}

	for _, path := range []string{"/api/history", "/api/history/export"} {
		for _, invalid := range []string{"0", "-1", "%20", "123x", "9223372036854775808", "&run_id=123", "%ZZ"} {
			resp, raw := env.doJSON(t, http.MethodGet, path+"?run_id="+invalid, nil)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("%s run_id=%q returned %d %s", path, invalid, resp.StatusCode, raw)
			}
		}
	}
}
