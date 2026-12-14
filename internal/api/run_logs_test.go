package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/db"
)

func TestQueryLogsRunIDFilterAndChronologicalOrder(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	ctx := context.Background()
	entries := []*db.LogEntry{
		{Ts: 1000, Level: "INFO", Module: "engine", RunID: 101, Message: "run 101 start"},
		{Ts: 1001, Level: "WARN", Module: "metatube", RunID: 101, Message: "run 101 scrape warn"},
		{Ts: 1002, Level: "INFO", Module: "engine", RunID: 101, Message: "run 101 finish"},
	}
	for _, e := range entries {
		if err := env.db.InsertLog(ctx, e); err != nil {
			t.Fatalf("InsertLog(101): %v", err)
		}
	}
	// Seed >350 newer logs for run 202 so an unfiltered limit=300 query would completely miss run 101.
	for i := 0; i < 350; i++ {
		if err := env.db.InsertLog(ctx, &db.LogEntry{
			Ts:      2000 + int64(i),
			Level:   "INFO",
			Module:  "engine",
			RunID:   202,
			Message: fmt.Sprintf("run 202 item %03d", i),
		}); err != nil {
			t.Fatalf("InsertLog(202 #%d): %v", i, err)
		}
	}

	// 1. Querying ?run_id=101 retrieves all 3 older logs for run 101 in chronological order.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/logs?run_id=101&limit=300", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/logs?run_id=101 status = %d, body=%s", resp.StatusCode, raw)
	}
	var payload struct {
		Items []db.LogEntry `json:"items"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal logs: %v", err)
	}
	if len(payload.Items) != 3 {
		t.Fatalf("expected 3 logs for run 101, got %d: %+v", len(payload.Items), payload.Items)
	}
	if payload.Items[0].Message != "run 101 start" ||
		payload.Items[1].Message != "run 101 scrape warn" ||
		payload.Items[2].Message != "run 101 finish" {
		t.Fatalf("unexpected chronological order for run 101: %+v", payload.Items)
	}

	// 2. Combine run_id with level and substring query filters.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/logs?run_id=101&level=warn&q=scrape", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/logs combined filter status = %d, body=%s", resp.StatusCode, raw)
	}
	payload.Items = nil
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal combined logs: %v", err)
	}
	if len(payload.Items) != 1 || payload.Items[0].Level != "WARN" || payload.Items[0].RunID != 101 {
		t.Fatalf("unexpected combined filter result: %+v", payload.Items)
	}

	// 3. Invalid or negative run_id returns 400 Bad Request.
	for _, bad := range []string{"abc", "-5"} {
		resp, _ = env.doJSON(t, http.MethodGet, "/api/logs?run_id="+bad, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("GET /api/logs?run_id=%s status = %d, want 400", bad, resp.StatusCode)
		}
	}
}
