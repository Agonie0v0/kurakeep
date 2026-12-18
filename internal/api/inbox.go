package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/engine"
)

func (s *Server) resolveEffectiveDryRun(ctx context.Context, explicit *bool) (bool, error) {
	if explicit != nil {
		return *explicit, nil
	}
	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		return true, err
	}
	return cfg.Engine.DryRun, nil
}

func isTruthyQuery(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (s *Server) handleListInbox(w http.ResponseWriter, r *http.Request) {
	route := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("route")))
	switch route {
	case "", "all", "mixed":
	default:
		cfg, err := s.db.LoadConfig(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if _, ok := cfg.CategoryByID(route); !ok {
			writeError(w, http.StatusBadRequest, "无效的 route 参数")
			return
		}
	}

	opts := engine.InboxListOptions{
		CacheOnly:    isTruthyQuery(r.URL.Query().Get("cache_only")),
		PreferCache:  isTruthyQuery(r.URL.Query().Get("prefer_cache")),
		ForceRefresh: isTruthyQuery(r.URL.Query().Get("refresh")),
	}
	res, err := s.engine.ListInboxEntriesWithOptions(r.Context(), route, opts)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleListInboxChildren(w http.ResponseWriter, r *http.Request) {
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		writeError(w, http.StatusBadRequest, "ref 参数不能为空")
		return
	}

	forceRefresh := isTruthyQuery(r.URL.Query().Get("refresh"))
	opts := engine.InboxListOptions{
		CacheOnly:    isTruthyQuery(r.URL.Query().Get("cache_only")),
		PreferCache:  !forceRefresh,
		ForceRefresh: forceRefresh,
	}
	res, err := s.engine.ListInboxChildrenWithOptions(r.Context(), ref, opts)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handlePrepareInbox(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items  []engine.InboxTargetItem `json:"items"`
		Scrape *bool                    `json:"scrape"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.Items) == 0 {
		writeError(w, http.StatusBadRequest, "items 不能为空")
		return
	}
	scrape := true
	if req.Scrape != nil {
		scrape = *req.Scrape
	}

	res, err := s.engine.PrepareInboxItems(r.Context(), req.Items, scrape)
	if err != nil {
		switch {
		case errors.Is(err, engine.ErrNotConfigured):
			writeError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, engine.ErrAlreadyRunning), errors.Is(err, engine.ErrMaintenanceBusy):
			writeError(w, http.StatusConflict, err.Error())
		default:
			writeError(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleOrganizeInbox(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items  []engine.InboxTargetItem `json:"items"`
		DryRun *bool                    `json:"dry_run"`
		Scrape *bool                    `json:"scrape"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.Items) == 0 {
		writeError(w, http.StatusBadRequest, "items 不能为空")
		return
	}
	dryRun, dryErr := s.resolveEffectiveDryRun(r.Context(), req.DryRun)
	if dryErr != nil {
		writeError(w, http.StatusInternalServerError, dryErr.Error())
		return
	}
	scrape := true
	if req.Scrape != nil {
		scrape = *req.Scrape
	}

	for i := range req.Items {
		req.Items[i].RequirePreviewVersion = !dryRun
	}
	res, err := s.engine.OrganizeInboxItems(r.Context(), req.Items, dryRun, scrape)
	if err != nil {
		switch {
		case errors.Is(err, engine.ErrAlreadyRunning), errors.Is(err, engine.ErrMaintenanceBusy):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, engine.ErrNotConfigured):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDismissInbox(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items []engine.InboxTargetItem `json:"items"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.Items) == 0 {
		writeError(w, http.StatusBadRequest, "items 不能为空")
		return
	}

	dismissed, err := s.engine.DismissInboxItems(r.Context(), req.Items)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"dismissed": dismissed,
	})
}

func (s *Server) handleRestoreReview(w http.ResponseWriter, r *http.Request) {
	id, err := parseReviewID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的条目 ID")
		return
	}
	if err := s.engine.RestoreReviewItem(r.Context(), id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "待确认条目不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
