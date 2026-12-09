package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/engine"
)

func (s *Server) handleScanDuplicates(w http.ResponseWriter, r *http.Request) {
	groups, err := s.engine.ScanDuplicates(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"groups": groups,
	})
}

func (s *Server) handleListDuplicates(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	status := "pending"
	if q.Has("status") {
		status = strings.TrimSpace(q.Get("status"))
	}
	if strings.EqualFold(status, "all") {
		status = ""
	}
	items, err := s.engine.ListDuplicateGroups(r.Context(), status)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []engine.DuplicateGroupWithRecords{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleResolveDuplicateGroup(w http.ResponseWriter, r *http.Request) {
	id, err := parseReviewID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的重复组 ID")
		return
	}
	var req struct {
		Action  string  `json:"action"`
		KeepIDs []int64 `json:"keep_ids"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	deleted, errs, err := s.engine.ResolveDuplicateGroup(r.Context(), id, req.Action, req.KeepIDs)
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			writeError(w, http.StatusNotFound, "重复组不存在")
		case errors.Is(err, engine.ErrMaintenanceBusy):
			writeError(w, http.StatusConflict, err.Error())
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	resp := map[string]any{
		"ok":      len(errs) == 0,
		"deleted": deleted,
	}
	if len(errs) > 0 {
		resp["errors"] = errs
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleRewashPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DirRef string `json:"dir_ref"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	res, err := s.engine.RewashPreview(r.Context(), req.DirRef)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRewashExecute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DirRef string                     `json:"dir_ref"`
		Items  []engine.RewashExecuteItem `json:"items"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	res, err := s.engine.RewashExecute(r.Context(), req.DirRef, req.Items)
	if err != nil {
		if errors.Is(err, engine.ErrMaintenanceBusy) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetDeadlinks(w http.ResponseWriter, r *http.Request) {
	res, err := s.engine.GetDeadlinksOverview(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleScanDeadlinks(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Limit int `json:"limit"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	res, err := s.engine.ScanDeadLinks(r.Context(), req.Limit)
	if err != nil {
		if errors.Is(err, engine.ErrMaintenanceBusy) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleCleanDeadlink(w http.ResponseWriter, r *http.Request) {
	id, err := parseReviewID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的历史记录 ID")
		return
	}
	if err := s.engine.CleanDeadLink(r.Context(), id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "历史记录不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTestEmby(w http.ResponseWriter, r *http.Request) {
	ok, name, ver, msg := s.engine.TestEmby(r.Context())
	resp := map[string]any{
		"ok":      ok,
		"message": msg,
	}
	if name != "" {
		resp["server_name"] = name
	}
	if ver != "" {
		resp["version"] = ver
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGetEmbyStatus(w http.ResponseWriter, r *http.Request) {
	res, err := s.engine.GetEmbyStatus(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleVerifyEmby(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HistoryIDs []int64 `json:"history_ids"`
		Refresh    bool    `json:"refresh"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	res, err := s.engine.VerifyEmbyItems(r.Context(), req.HistoryIDs, req.Refresh)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}
