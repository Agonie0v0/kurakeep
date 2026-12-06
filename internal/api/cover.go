package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/go-chi/chi/v5"
)

func parseIDParam(r *http.Request) (int64, error) {
	raw := strings.TrimSpace(chi.URLParam(r, "id"))
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("无效记录 ID")
	}
	return id, nil
}

func (s *Server) handleGetHistoryCover(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	data, err := s.engine.GetHistoryCoverBytes(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "暂无封面")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleCaptureHistoryCover(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var req struct {
		TimestampSec *float64 `json:"timestamp_sec"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求参数格式错误")
		return
	}

	updated, err := s.engine.RecaptureHistoryCover(r.Context(), id, req.TimestampSec)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "历史记录不存在")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"item": updated,
	})
}

func (s *Server) handleUploadHistoryCover(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	var imgBytes []byte

	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, cover.MaxCoverBytes+64*1024)
		if err := r.ParseMultipartForm(cover.MaxCoverBytes); err != nil {
			writeError(w, http.StatusBadRequest, "读取上传文件失败（单图上限 15MB）")
			return
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "缺少 file 上传字段")
			return
		}
		defer file.Close()
		imgBytes, err = io.ReadAll(io.LimitReader(file, cover.MaxCoverBytes+1))
		if err != nil {
			writeError(w, http.StatusBadRequest, "读取上传内容失败")
			return
		}
	} else {
		var req struct {
			ImageURL string `json:"image_url"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "请求体格式错误")
			return
		}
		imgURL := strings.TrimSpace(req.ImageURL)
		parsed, uErr := url.Parse(imgURL)
		if uErr != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			writeError(w, http.StatusBadRequest, "请输入有效的 http/https 图片链接")
			return
		}
		imgBytes, err = fetchRemoteImage(r.Context(), imgURL)
		if err != nil {
			writeError(w, http.StatusBadRequest, "拉取远程图片失败: "+err.Error())
			return
		}
	}

	updated, err := s.engine.UploadHistoryCover(r.Context(), id, imgBytes)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "历史记录不存在")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"item": updated,
	})
}

func fetchRemoteImage(ctx context.Context, rawURL string) ([]byte, error) {
	dlCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "KuraKeep-CoverFetcher/1.0")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, cover.MaxCoverBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > cover.MaxCoverBytes {
		return nil, errors.New("图片体积超过 15MB 上限")
	}
	return data, nil
}
