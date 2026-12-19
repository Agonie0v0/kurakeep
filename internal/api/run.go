package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
)

func (s *Server) handleTriggerRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DryRun *bool `json:"dry_run"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	runID, err := s.engine.StartRun(req.DryRun, "manual")
	if err != nil {
		switch {
		case errors.Is(err, engine.ErrAlreadyRunning):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, engine.ErrNotConfigured):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"run_id": runID,
	})
}

func (s *Server) handleCancelRun(w http.ResponseWriter, _ *http.Request) {
	s.engine.CancelCurrentRun()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	limit := 30
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = min(parsed, 200)
		}
	}
	items, err := s.db.ListRuns(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []db.RunRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleQueryLogs(w http.ResponseWriter, r *http.Request) {
	limit := 500
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = min(parsed, 2000)
		}
	}
	level := strings.TrimSpace(r.URL.Query().Get("level"))
	module := strings.TrimSpace(r.URL.Query().Get("module"))
	query := strings.TrimSpace(r.URL.Query().Get("q"))

	var runIDPtr *int64
	if rawRun := strings.TrimSpace(r.URL.Query().Get("run_id")); rawRun != "" {
		parsedRun, err := strconv.ParseInt(rawRun, 10, 64)
		if err != nil || parsedRun < 0 {
			writeError(w, http.StatusBadRequest, "无效的 run_id 参数")
			return
		}
		runIDPtr = &parsedRun
	}

	var beforeID int64
	if rawBefore := strings.TrimSpace(r.URL.Query().Get("before_id")); rawBefore != "" {
		parsedBefore, err := strconv.ParseInt(rawBefore, 10, 64)
		if err != nil || parsedBefore <= 0 {
			writeError(w, http.StatusBadRequest, "无效的 before_id 参数")
			return
		}
		beforeID = parsedBefore
	}

	items, err := s.db.QueryLogsByFilter(r.Context(), db.LogFilter{
		Limit:    limit,
		Level:    level,
		Module:   module,
		Query:    query,
		RunID:    runIDPtr,
		BeforeID: beforeID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []db.LogEntry{}
	}
	// Reverse DESC query results into chronological order so SSE live logs append naturally at bottom.
	slices.Reverse(items)
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleSSEEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	// Clear any server-level write deadline for long-lived SSE connections.
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, unsubscribe := s.engine.Hub().Subscribe()
	defer unsubscribe()

	if statusJSON, err := json.Marshal(s.engine.Status()); err == nil {
		if writeSSEEvent(w, "status", statusJSON) != nil {
			return
		}
		flusher.Flush()
	}

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, open := <-ch:
			if !open {
				return
			}
			if writeSSEEvent(w, ev.Type, ev.Data) != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func writeSSEEvent(w http.ResponseWriter, eventType string, data []byte) error {
	_, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType, data)
	return err
}
