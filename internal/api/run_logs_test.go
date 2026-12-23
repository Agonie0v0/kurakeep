package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/db"
)

func TestQueryLogsRunIDFilterAndChronologicalOrder(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	ctx := context.Background()
	entries := []*db.LogEntry{
		{Ts: 1000, Level: "INFO", Module: "engine", RunID: 101, Message: "run 101 start"},
		{Ts: 1001, Level: "WARN", Module: "scraper", RunID: 101, Message: "run 101 scrape warn"},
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

func TestQueryLogsBeforeIDModuleAndLimits(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	ctx := context.Background()
	// Seed 2050 entries across engine and strm modules.
	for i := 1; i <= 2050; i++ {
		mod := "engine"
		if i%10 == 0 {
			mod = "strm"
		}
		if err := env.db.InsertLog(ctx, &db.LogEntry{
			Ts:      int64(10000 + i),
			Level:   "INFO",
			Module:  mod,
			RunID:   0,
			Message: fmt.Sprintf("entry-%04d", i),
		}); err != nil {
			t.Fatalf("InsertLog(%d): %v", i, err)
		}
	}

	fetch := func(path string) []db.LogEntry {
		t.Helper()
		resp, raw := env.doJSON(t, http.MethodGet, path, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, body=%s", path, resp.StatusCode, raw)
		}
		var payload struct {
			Items []db.LogEntry `json:"items"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatalf("unmarshal %s: %v", path, err)
		}
		return payload.Items
	}

	// 1. Default limit is 500, returned chronologically.
	defItems := fetch("/api/logs")
	if len(defItems) != 500 {
		t.Fatalf("default /api/logs len = %d, want 500", len(defItems))
	}
	if defItems[0].Message != "entry-1551" || defItems[499].Message != "entry-2050" {
		t.Fatalf("default range = [%s .. %s], want [entry-1551 .. entry-2050]", defItems[0].Message, defItems[499].Message)
	}

	// 2. Limit up to 2000 is honored; >2000 is capped at 2000.
	maxItems := fetch("/api/logs?limit=2500")
	if len(maxItems) != 2000 {
		t.Fatalf("max /api/logs?limit=2500 len = %d, want 2000", len(maxItems))
	}
	if maxItems[0].Message != "entry-0051" || maxItems[1999].Message != "entry-2050" {
		t.Fatalf("max range = [%s .. %s], want [entry-0051 .. entry-2050]", maxItems[0].Message, maxItems[1999].Message)
	}

	// 3. before_id paginates strictly backward in chronological order.
	older := fetch(fmt.Sprintf("/api/logs?limit=100&before_id=%d", defItems[0].ID))
	if len(older) != 100 {
		t.Fatalf("before_id len = %d, want 100", len(older))
	}
	if older[0].Message != "entry-1451" || older[99].Message != "entry-1550" {
		t.Fatalf("before_id range = [%s .. %s], want [entry-1451 .. entry-1550]", older[0].Message, older[99].Message)
	}
	for _, it := range older {
		if it.ID >= defItems[0].ID {
			t.Fatalf("expected all older IDs < %d, got %d", defItems[0].ID, it.ID)
		}
	}

	// 4. Invalid before_id returns 400.
	for _, bad := range []string{"0", "-10", "notanumber"} {
		resp, _ := env.doJSON(t, http.MethodGet, "/api/logs?before_id="+bad, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("GET /api/logs?before_id=%s status = %d, want 400", bad, resp.StatusCode)
		}
	}

	// 5. module filter is case-insensitive, and module=all returns all modules.
	strmItems := fetch("/api/logs?module=STRM&limit=500")
	if len(strmItems) != 205 {
		t.Fatalf("module=STRM len = %d, want 205", len(strmItems))
	}
	for _, it := range strmItems {
		if !strings.EqualFold(it.Module, "strm") {
			t.Fatalf("expected only strm logs, got %+v", it)
		}
	}
	allItems := fetch("/api/logs?module=all&limit=50")
	if len(allItems) != 50 {
		t.Fatalf("module=all len = %d, want 50", len(allItems))
	}
}

func TestHTTPErrorLogMiddleware(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	// Normal 200 /api/status polls must NOT spam api logs.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/status", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/status = %d body=%s", resp.StatusCode, raw)
	}
	apiLogs, err := env.db.QueryLogsByFilter(context.Background(), db.LogFilter{Module: "api", Limit: 50})
	if err != nil {
		t.Fatalf("QueryLogsByFilter(api): %v", err)
	}
	if len(apiLogs) != 0 {
		t.Fatalf("expected 0 api logs for 200 /api/status, got %+v", apiLogs)
	}

	// Directly exercise middleware with a 500 handler and a skipped /strm/play/ 500 handler.
	mw := env.srv.httpErrorLogMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))

	rec500 := httptest.NewRecorder()
	req500 := httptest.NewRequest(http.MethodGet, "/api/boom?secret=must_not_log", nil)
	req500.RemoteAddr = "10.0.0.5:12345"
	mw.ServeHTTP(rec500, req500)

	recStrm := httptest.NewRecorder()
	reqStrm := httptest.NewRequest(http.MethodGet, "/strm/play/115/ref/movie.mp4?sig=abc", nil)
	mw.ServeHTTP(recStrm, reqStrm)

	// Upstream 502/504 from image proxy endpoints must NOT spam ERROR api logs.
	mw502 := env.srv.httpErrorLogMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	for _, imgPath := range []string{"/api/scraper/image?url=https://example.com/a.jpg", "/api/tpdb/image?url=https://example.com/b.jpg", "/api/emby/image?id=1"} {
		recImg := httptest.NewRecorder()
		reqImg := httptest.NewRequest(http.MethodGet, imgPath, nil)
		mw502.ServeHTTP(recImg, reqImg)
	}

	apiLogs, err = env.db.QueryLogsByFilter(context.Background(), db.LogFilter{Module: "api", Limit: 50})
	if err != nil {
		t.Fatalf("QueryLogsByFilter(api) after 500: %v", err)
	}
	if len(apiLogs) != 1 {
		t.Fatalf("expected exactly 1 api ERROR log (skipping /strm/play/), got %d: %+v", len(apiLogs), apiLogs)
	}
	got := apiLogs[0]
	if got.Level != "ERROR" || !strings.Contains(got.Message, "GET /api/boom -> 500") || !strings.Contains(got.Message, "10.0.0.5") {
		t.Fatalf("unexpected api error log: %+v", got)
	}
	if strings.Contains(got.Message, "must_not_log") {
		t.Fatalf("middleware must not log query string secrets: %+v", got)
	}
}
