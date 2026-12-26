package api

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/engine"
)

func (s *Server) handleScanDuplicates(w http.ResponseWriter, r *http.Request) {
	groups, err := s.engine.ScanDuplicates(r.Context())
	if err != nil {
		if errors.Is(err, engine.ErrMaintenanceBusy) || errors.Is(err, engine.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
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
		if errors.Is(err, engine.ErrMaintenanceBusy) || errors.Is(err, engine.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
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

func (s *Server) handleRewashStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DirRef string                     `json:"dir_ref"`
		Items  []engine.RewashExecuteItem `json:"items"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	snap, err := s.engine.StartRewashAsync(req.DirRef, req.Items)
	if err != nil {
		if errors.Is(err, engine.ErrMaintenanceBusy) || errors.Is(err, engine.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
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
		Limit int    `json:"limit"`
		Scope string `json:"scope"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	res, err := s.engine.ScanDeadLinksWithScope(r.Context(), req.Limit, req.Scope)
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

func (s *Server) handleDeadlinksScanStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Limit int    `json:"limit"`
		Scope string `json:"scope"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	snap, err := s.engine.StartDeadlinksScanAsyncWithScope(req.Limit, req.Scope)
	if err != nil {
		if errors.Is(err, engine.ErrMaintenanceBusy) || errors.Is(err, engine.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleCleanDeadlink(w http.ResponseWriter, r *http.Request) {
	id, err := parseReviewID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的历史记录 ID")
		return
	}
	if err := s.engine.CleanDeadLink(r.Context(), id); err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			writeError(w, http.StatusNotFound, "历史记录不存在")
		case errors.Is(err, engine.ErrMaintenanceBusy), errors.Is(err, engine.ErrAlreadyRunning):
			writeError(w, http.StatusConflict, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTestEmby(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled *bool   `json:"enabled"`
		BaseURL *string `json:"base_url"`
		APIKey  *string `json:"api_key"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	var (
		ok   bool
		name string
		ver  string
		msg  string
	)
	if req.Enabled == nil && req.BaseURL == nil && req.APIKey == nil {
		ok, name, ver, msg = s.engine.TestEmby(r.Context())
	} else {
		cfg, err := s.db.LoadConfig(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		testCfg := cfg.Clone()
		baseURLOverridden := false
		if req.BaseURL != nil {
			testCfg.Emby.BaseURL = strings.TrimRight(strings.TrimSpace(*req.BaseURL), "/")
			baseURLOverridden = true
		}
		crossOriginBlocked := false
		if baseURLOverridden && testCfg.Emby.BaseURL == "" {
			testCfg.Emby.APIKey = ""
		} else if baseURLOverridden && !sameHTTPOrigin(cfg.Emby.BaseURL, testCfg.Emby.BaseURL, "") {
			if isExplicitNewSecret(req.APIKey) {
				testCfg.Emby.APIKey = strings.TrimSpace(*req.APIKey)
			} else if isSecretClear(req.APIKey) {
				testCfg.Emby.APIKey = ""
			} else {
				testCfg.Emby.APIKey = ""
				crossOriginBlocked = true
				ok = false
				msg = "Emby 目标地址已变更，请显式提供新的 API Key"
			}
		} else {
			testCfg.Emby.APIKey = resolveSecretOverride(req.APIKey, testCfg.Emby.APIKey)
		}

		if crossOriginBlocked {
			// Reject cross-origin test without explicit credentials.
		} else if metaErr := validateNoCloudMetadataURL(testCfg.Emby.BaseURL); metaErr != nil {
			ok = false
			msg = metaErr.Error()
		} else if strings.TrimSpace(testCfg.Emby.BaseURL) == "" || strings.TrimSpace(testCfg.Emby.APIKey) == "" {
			ok = false
			msg = "Emby 未启用或未配置地址与 API Key"
		} else {
			// Allow testing unsaved URL + API Key connectivity even before toggling Emby enabled in DB.
			testCfg.Emby.Enabled = true
			cli := newEmbyClientFromAppConfig(testCfg)
			var testErr error
			name, ver, testErr = cli.TestConnection(r.Context())
			if testErr != nil {
				ok = false
				msg = testErr.Error()
			} else {
				ok = true
				msg = fmt.Sprintf("连接成功：%s (v%s)", name, ver)
			}
		}
	}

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
