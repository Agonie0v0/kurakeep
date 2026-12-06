package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/updater"
)

func (s *Server) handleSystemVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.updater.VersionStatus(r.Context()))
}

func (s *Server) handleCheckUpdate(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("force"))
	force := strings.EqualFold(q, "true") || q == "1"
	res := s.updater.Check(r.Context(), force)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleApplyUpdate(w http.ResponseWriter, r *http.Request) {
	if s.engine.Status().Running {
		writeError(w, http.StatusConflict, "当前有整理任务正在运行，请先中止或等待完成后再升级")
		return
	}

	var req struct {
		Force bool `json:"force"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求参数格式错误")
		return
	}

	st, err := s.updater.StartUpdate(r.Context(), req.Force)
	if err != nil {
		switch {
		case errors.Is(err, updater.ErrUpdateInProgress):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, updater.ErrSelfUpdateUnavailable):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"state": st,
	})
}
