package api

import (
	"net/http"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/go-chi/chi/v5"
)

func isEngineManagedBgKind(kind string) bool {
	switch kind {
	case engine.BgKindRewash,
		engine.BgKindStrmSync,
		engine.BgKindDeadlinks,
		engine.BgKindRollback,
		engine.BgKindInboxOrganize,
		engine.BgKindReviewApprove,
		engine.BgKindMediaPurge:
		return true
	default:
		return false
	}
}

func (s *Server) handleGetBgTasks(w http.ResponseWriter, r *http.Request) {
	if s.engine == nil || s.engine.BgTasks() == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []engine.BgTaskSnapshot{}})
		return
	}
	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	if kind != "" {
		writeJSON(w, http.StatusOK, s.engine.BgTasks().Get(kind))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": s.engine.BgTasks().List(),
	})
}

func (s *Server) handleCancelBgTask(w http.ResponseWriter, r *http.Request) {
	kind := strings.TrimSpace(chi.URLParam(r, "kind"))
	if kind == "" {
		writeError(w, http.StatusBadRequest, "缺少任务类型 kind")
		return
	}
	if s.engine == nil || s.engine.BgTasks() == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false})
		return
	}
	cancelled := s.engine.BgTasks().Cancel(kind)
	if isEngineManagedBgKind(kind) && s.engine.Status().Running {
		if s.engine.CancelCurrentRun() {
			cancelled = true
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        cancelled,
		"cancelled": cancelled,
		"task":      s.engine.BgTasks().Get(kind),
	})
}

func (s *Server) handleDismissBgTask(w http.ResponseWriter, r *http.Request) {
	kind := strings.TrimSpace(chi.URLParam(r, "kind"))
	if kind == "" {
		writeError(w, http.StatusBadRequest, "缺少任务类型 kind")
		return
	}
	if s.engine == nil || s.engine.BgTasks() == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false})
		return
	}
	dismissed := s.engine.BgTasks().Dismiss(kind)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": dismissed,
	})
}
