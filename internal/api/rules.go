package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/db"
)

func (s *Server) handleListLearnCandidates(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	status := "pending"
	if q.Has("status") {
		status = strings.TrimSpace(q.Get("status"))
	}
	if strings.EqualFold(status, "all") {
		status = ""
	}

	minHits := 0
	if raw := strings.TrimSpace(q.Get("min_hits")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			minHits = n
		}
	}

	items, err := s.db.ListLearnCandidates(r.Context(), status, minHits)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []db.LearnCandidate{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleAcceptLearnCandidate(w http.ResponseWriter, r *http.Request) {
	id, err := parseReviewID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的候选词条 ID")
		return
	}

	s.configMu.Lock()
	err = s.engine.AcceptLearnCandidate(r.Context(), id)
	s.configMu.Unlock()
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "候选词条不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleRejectLearnCandidate(w http.ResponseWriter, r *http.Request) {
	id, err := parseReviewID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的候选词条 ID")
		return
	}
	if err := s.engine.RejectLearnCandidate(r.Context(), id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "候选词条不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListAliases(w http.ResponseWriter, r *http.Request) {
	items, err := s.db.ListTitleAliases(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []db.TitleAlias{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleUpsertAlias(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pattern   string `json:"pattern"`
		Canonical string `json:"canonical"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	pattern := strings.TrimSpace(req.Pattern)
	canonical := strings.TrimSpace(req.Canonical)
	if pattern == "" || canonical == "" {
		writeError(w, http.StatusBadRequest, "匹配词和规范标题均不能为空")
		return
	}
	item, err := s.db.UpsertTitleAlias(r.Context(), pattern, canonical)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": item})
}

func (s *Server) handleDeleteAlias(w http.ResponseWriter, r *http.Request) {
	id, err := parseReviewID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的别名 ID")
		return
	}
	if err := s.db.DeleteTitleAlias(r.Context(), id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "别名映射不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
