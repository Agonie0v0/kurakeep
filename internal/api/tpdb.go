package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/tpdb"
)

const tpdbImageTimeout = 15 * time.Second

func (s *Server) handleTestTPDB(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BaseURL    *string `json:"base_url"`
		APIKey     *string `json:"api_key"`
		TimeoutSec *int    `json:"timeout_sec"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	baseURL := strings.TrimSpace(cfg.TPDB.BaseURL)
	baseURLOverridden := false
	if req.BaseURL != nil {
		baseURL = strings.TrimSpace(*req.BaseURL)
		baseURLOverridden = true
	}
	var apiKey string
	if baseURLOverridden && !sameHTTPOrigin(cfg.TPDB.BaseURL, baseURL, tpdb.DefaultBaseURL) {
		if isExplicitNewSecret(req.APIKey) {
			apiKey = strings.TrimSpace(*req.APIKey)
		} else if isSecretClear(req.APIKey) {
			apiKey = ""
		} else {
			writeJSON(w, http.StatusOK, tpdb.TestResult{
				OK:      false,
				Message: "TPDB 目标地址已变更，请显式提供新的 API Key",
			})
			return
		}
	} else {
		apiKey = resolveSecretOverride(req.APIKey, strings.TrimSpace(cfg.TPDB.APIKey))
	}
	timeoutSec := cfg.TPDB.TimeoutSec
	if req.TimeoutSec != nil && *req.TimeoutSec > 0 {
		timeoutSec = *req.TimeoutSec
	}
	if timeoutSec <= 0 {
		timeoutSec = 30
	}

	client := tpdb.NewClient(baseURL, apiKey, time.Duration(timeoutSec)*time.Second)
	res, testErr := client.TestConnection(r.Context())
	if testErr != nil {
		msg := testErr.Error()
		if res != nil && strings.TrimSpace(res.Message) != "" {
			msg = res.Message
		}
		writeJSON(w, http.StatusOK, tpdb.TestResult{
			OK:      false,
			Message: msg,
		})
		return
	}
	if res == nil {
		writeJSON(w, http.StatusOK, tpdb.TestResult{
			OK:      true,
			Message: "TPDB 连接正常",
		})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleTPDBImage(w http.ResponseWriter, r *http.Request) {
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if rawURL == "" {
		writeError(w, http.StatusBadRequest, "url 参数不能为空")
		return
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !tpdb.IsAllowedImageURL(rawURL, cfg.TPDB.BaseURL) {
		writeError(w, http.StatusBadRequest, "不支持的图片地址或未在白名单中")
		return
	}

	imgCtx, cancel := context.WithTimeout(r.Context(), tpdbImageTimeout)
	defer cancel()

	client := tpdb.NewClient(cfg.TPDB.BaseURL, cfg.TPDB.APIKey, tpdbImageTimeout)
	data, _, err := client.FetchImage(imgCtx, rawURL)
	if err != nil {
		if errors.Is(err, tpdb.ErrUnsupportedImageType) {
			writeError(w, http.StatusUnsupportedMediaType, err.Error())
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if !writeSafeImageResponse(w, data, "private, max-age=3600") {
		writeError(w, http.StatusUnsupportedMediaType, "不支持的非栅格图片格式")
		return
	}
}

func (s *Server) handleCategoryPresets(w http.ResponseWriter, _ *http.Request) {
	presets := config.CategoryPresets()
	if presets == nil {
		presets = []config.CategoryConfig{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": presets})
}
