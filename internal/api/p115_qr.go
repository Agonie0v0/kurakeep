package api

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

type p115QRPollResponse struct {
	Status        string `json:"status"`
	UserID        int    `json:"user_id,omitempty"`
	UserName      string `json:"user_name,omitempty"`
	IsVip         bool   `json:"is_vip,omitempty"`
	AccountScope  string `json:"account_scope,omitempty"`
	Saved         bool   `json:"saved"`
	Cookies115Set bool   `json:"cookies_115_set"`
}

func (s *Server) handleP115QRStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		App string `json:"app"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if s.p115QR == nil {
		writeError(w, http.StatusInternalServerError, "115 扫码登录管理器未初始化")
		return
	}

	appName := strings.TrimSpace(req.App)
	if appName == "" {
		appName = "tv"
	}
	res, err := s.p115QR.Start(r.Context(), appName)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"session_id":    res.SessionID,
		"app":           res.App,
		"qr_png_base64": base64.StdEncoding.EncodeToString(res.QRPNG),
		"expires_at":    res.ExpiresAt,
	})
}

func (s *Server) handleP115QRPoll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionID     string `json:"session_id"`
		AutoSave      *bool  `json:"auto_save"`
		SwitchBackend bool   `json:"switch_backend"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		writeError(w, http.StatusBadRequest, "session_id 不能为空")
		return
	}
	if s.p115QR == nil {
		writeError(w, http.StatusInternalServerError, "115 扫码登录管理器未初始化")
		return
	}

	res, err := s.p115QR.Poll(r.Context(), sessionID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	autoSave := true
	if req.AutoSave != nil {
		autoSave = *req.AutoSave
	}

	saved := false
	cookiesSet := false
	if res.Status == storage.P115QRStatusConfirmed && autoSave {
		cookie := strings.TrimSpace(res.Cookie)
		if cookie == "" {
			writeError(w, http.StatusBadGateway, "115 扫码已确认但未导出有效 Cookie")
			return
		}
		s.configMu.Lock()
		lockErr := s.engine.WithMaintenanceLock(func() error {
			cfg, loadErr := s.db.LoadConfig(r.Context())
			if loadErr != nil {
				return loadErr
			}
			cfg.Cookies115 = cookie
			if req.SwitchBackend {
				cfg.Backend = config.Backend115
			}
			cfg.Normalize()
			if saveErr := s.db.SaveConfig(r.Context(), cfg); saveErr != nil {
				return saveErr
			}
			s.invalidatePlaybackClient()
			s.invalidateOfflineCache()
			s.invalidateDiagnosticsCache()
			_ = s.engine.ReloadConfigAndNotify(r.Context())
			s.engine.NotifyConfigChanged()
			return nil
		})
		s.configMu.Unlock()
		if lockErr != nil {
			if errors.Is(lockErr, engine.ErrMaintenanceBusy) {
				writeError(w, http.StatusConflict, lockErr.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, lockErr.Error())
			return
		}
		saved = true
		cookiesSet = true
	} else if curCfg, cErr := s.db.LoadConfig(r.Context()); cErr == nil {
		cookiesSet = strings.TrimSpace(curCfg.Cookies115) != ""
	}

	// Never return plaintext Cookie in the JSON response.
	writeJSON(w, http.StatusOK, p115QRPollResponse{
		Status:        res.Status,
		UserID:        res.UserID,
		UserName:      res.UserName,
		IsVip:         res.IsVip,
		AccountScope:  res.AccountScope,
		Saved:         saved,
		Cookies115Set: cookiesSet,
	})
}
