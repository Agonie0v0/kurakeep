package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/go-chi/chi/v5"
)

func (s *Server) handleListReview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	status := "pending"
	if q.Has("status") {
		status = q.Get("status")
	}
	limit := 0
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, "limit 必须为正整数")
			return
		}
		limit = n
	}
	items, err := s.db.ListReviewItemsLimited(r.Context(), status, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []db.ReviewItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleScanReview(w http.ResponseWriter, r *http.Request) {
	scanned, pruned, items, err := s.engine.ScanToWorkbenchDetailed(r.Context())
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
	if items == nil {
		items = []db.ReviewItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"scanned": scanned,
		"pruned":  pruned,
		"items":   items,
	})
}

func (s *Server) handleRescrapeReview(w http.ResponseWriter, r *http.Request) {
	id, err := parseReviewID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的条目 ID")
		return
	}
	var req struct {
		PlanID        int64    `json:"plan_id"`
		Number        string   `json:"number"`
		Title         string   `json:"title"`
		Type          string   `json:"type"`
		Provider      string   `json:"provider"`
		MovieID       string   `json:"movie_id"`
		URL           string   `json:"url"`
		Providers     []string `json:"providers"`
		LockedFields  []string `json:"locked_fields"`
		TargetDir     *string  `json:"target_dir"`
		TargetDirMode *string  `json:"target_dir_mode"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	updated, err := s.engine.RescrapeReviewItemDetailed(r.Context(), id, engine.ReviewRescrapeOptions{
		PlanID:        req.PlanID,
		Number:        req.Number,
		MediaType:     req.Type,
		Provider:      req.Provider,
		MovieID:       req.MovieID,
		ManualTitle:   req.Title,
		URL:           req.URL,
		Providers:     req.Providers,
		LockedFields:  req.LockedFields,
		TargetDir:     req.TargetDir,
		TargetDirMode: req.TargetDirMode,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "待确认条目不存在")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleBlockReviewSource(w http.ResponseWriter, r *http.Request) {
	id, err := parseReviewID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的条目 ID")
		return
	}
	var req struct {
		Source string `json:"source"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	s.configMu.Lock()
	source, blocked, err := s.engine.BlockReviewSource(r.Context(), id, req.Source)
	s.configMu.Unlock()
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "待确认条目不存在")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if blocked == nil {
		blocked = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"source":          source,
		"blocked_sources": blocked,
	})
}

func (s *Server) handleApproveReview(w http.ResponseWriter, r *http.Request) {
	id, err := parseReviewID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的条目 ID")
		return
	}
	var req struct {
		PlanID int64 `json:"plan_id"`
		DryRun *bool `json:"dry_run"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	dryRun, dryErr := s.resolveEffectiveDryRun(r.Context(), req.DryRun)
	if dryErr != nil {
		writeError(w, http.StatusInternalServerError, dryErr.Error())
		return
	}

	if !dryRun && req.PlanID <= 0 {
		writeError(w, http.StatusConflict, engine.ErrNoValidSnapshot.Error())
		return
	}
	rec, err := s.engine.ApproveReviewItemVersion(r.Context(), id, dryRun, req.PlanID)
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			writeError(w, http.StatusNotFound, "待确认条目不存在")
		case errors.Is(err, engine.ErrAlreadyRunning), errors.Is(err, engine.ErrMaintenanceBusy), errors.Is(err, engine.ErrPlanStale), errors.Is(err, engine.ErrNoValidSnapshot):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, engine.ErrNotConfigured):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"record": rec,
	})
}

func (s *Server) handleDismissReview(w http.ResponseWriter, r *http.Request) {
	id, err := parseReviewID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的条目 ID")
		return
	}
	if err := s.engine.DismissReviewItem(r.Context(), id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "待确认条目不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleApproveReviewBatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs     []int64         `json:"ids"`
		PlanIDs map[int64]int64 `json:"plan_ids"`
		DryRun  *bool           `json:"dry_run"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.IDs) == 0 {
		writeError(w, http.StatusBadRequest, "ids 不能为空")
		return
	}
	dryRun, dryErr := s.resolveEffectiveDryRun(r.Context(), req.DryRun)
	if dryErr != nil {
		writeError(w, http.StatusInternalServerError, dryErr.Error())
		return
	}

	if !dryRun && len(req.PlanIDs) == 0 {
		writeError(w, http.StatusConflict, engine.ErrNoValidSnapshot.Error())
		return
	}
	approved, failed, errs := s.engine.ApproveReviewBatchVersions(r.Context(), req.IDs, dryRun, req.PlanIDs)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       failed == 0,
		"approved": approved,
		"failed":   failed,
		"errors":   errs,
	})
}

func (s *Server) handleApproveReviewBatchStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs     []int64         `json:"ids"`
		PlanIDs map[int64]int64 `json:"plan_ids"`
		DryRun  *bool           `json:"dry_run"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.IDs) == 0 {
		writeError(w, http.StatusBadRequest, "ids 不能为空")
		return
	}
	dryRun, dryErr := s.resolveEffectiveDryRun(r.Context(), req.DryRun)
	if dryErr != nil {
		writeError(w, http.StatusInternalServerError, dryErr.Error())
		return
	}
	if !dryRun && len(req.PlanIDs) == 0 {
		writeError(w, http.StatusConflict, engine.ErrNoValidSnapshot.Error())
		return
	}
	snap, err := s.engine.StartApproveReviewBatchAsync(req.IDs, dryRun, req.PlanIDs)
	if err != nil {
		switch {
		case errors.Is(err, engine.ErrAlreadyRunning), errors.Is(err, engine.ErrMaintenanceBusy), errors.Is(err, engine.ErrNoValidSnapshot):
			writeError(w, http.StatusConflict, err.Error())
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleBatchAssignReviewStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs    []int64 `json:"ids"`
		Type   string  `json:"type"`
		Title  string  `json:"title"`
		Replan bool    `json:"replan"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.IDs) == 0 {
		writeError(w, http.StatusBadRequest, "ids 不能为空")
		return
	}
	var (
		snap engine.BgTaskSnapshot
		err  error
	)
	if req.Replan {
		snap, err = s.engine.StartBatchReplanReviewAsync(req.IDs)
	} else {
		if strings.TrimSpace(req.Type) == "" {
			writeError(w, http.StatusBadRequest, "type 不能为空")
			return
		}
		snap, err = s.engine.StartBatchAssignReviewAsync(req.IDs, req.Type, req.Title)
	}
	if err != nil {
		switch {
		case errors.Is(err, engine.ErrAlreadyRunning), errors.Is(err, engine.ErrMaintenanceBusy):
			writeError(w, http.StatusConflict, err.Error())
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

func parseReviewID(r *http.Request) (int64, error) {
	raw := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("invalid id")
	}
	return id, nil
}
