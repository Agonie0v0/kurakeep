package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/tpdb"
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

	if !writeSafeImageResponse(w, data, "no-cache") {
		writeError(w, http.StatusUnsupportedMediaType, "不支持的封面图片格式")
		return
	}
}

func writeSafeImageResponse(w http.ResponseWriter, data []byte, cacheControl string) bool {
	ct, ok := tpdb.SafeRasterImageMIME(http.DetectContentType(data))
	if !ok {
		return false
	}
	w.Header().Set("Content-Type", ct)
	if cacheControl != "" {
		w.Header().Set("Cache-Control", cacheControl)
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
	return true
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
		switch {
		case errors.Is(err, sql.ErrNoRows):
			writeError(w, http.StatusNotFound, "历史记录不存在")
		case errors.Is(err, engine.ErrMaintenanceBusy), errors.Is(err, engine.ErrAlreadyRunning):
			writeError(w, http.StatusConflict, err.Error())
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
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
		switch {
		case errors.Is(err, sql.ErrNoRows):
			writeError(w, http.StatusNotFound, "历史记录不存在")
		case errors.Is(err, engine.ErrMaintenanceBusy), errors.Is(err, engine.ErrAlreadyRunning):
			writeError(w, http.StatusConflict, err.Error())
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"item": updated,
	})
}

const maxRemoteImageRedirects = 3

var (
	zeroNetPrefix = netip.MustParsePrefix("0.0.0.0/8")
	cgnatPrefix   = netip.MustParsePrefix("100.64.0.0/10")

	remoteImageLookupNetIP = func(ctx context.Context, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}
	remoteImageDialTarget = func(ctx context.Context, network, target string) (net.Conn, error) {
		d := &net.Dialer{Timeout: 10 * time.Second}
		return d.DialContext(ctx, network, target)
	}
	remoteImageClient = newSafeRemoteImageClient()
)

func isBlockedRemoteImageIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	ip := addr.Unmap()
	if ip.IsUnspecified() ||
		ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		!ip.IsGlobalUnicast() {
		return true
	}
	if ip.Is4() && (zeroNetPrefix.Contains(ip) || cgnatPrefix.Contains(ip)) {
		return true
	}
	return false
}

func validateRemoteImageURL(u *url.URL) error {
	if u == nil || u.Opaque != "" || u.User != nil {
		return errors.New("仅支持标准的 http/https 图片链接")
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return errors.New("仅支持 http 或 https 协议的图片链接")
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" {
		return errors.New("图片链接缺少主机名")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return errors.New("禁止访问本地回环地址")
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if isBlockedRemoteImageIP(ip) {
			return fmt.Errorf("禁止访问内网或受限 IP 地址: %s", ip)
		}
	}
	return nil
}

func safeRemoteImageDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	cleanHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if cleanHost == "" {
		return nil, errors.New("目标主机名为空")
	}
	if cleanHost == "localhost" || strings.HasSuffix(cleanHost, ".localhost") {
		return nil, errors.New("禁止访问本地回环地址")
	}

	var ips []netip.Addr
	if literal, pErr := netip.ParseAddr(cleanHost); pErr == nil {
		ips = []netip.Addr{literal}
	} else {
		resolved, lErr := remoteImageLookupNetIP(ctx, cleanHost)
		if lErr != nil {
			return nil, lErr
		}
		ips = resolved
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("无法解析主机地址: %s", cleanHost)
	}
	for _, ip := range ips {
		if isBlockedRemoteImageIP(ip) {
			return nil, fmt.Errorf("禁止访问内网或受限地址: %s", ip)
		}
	}

	var lastErr error
	for _, ip := range ips {
		conn, dErr := remoteImageDialTarget(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if dErr == nil {
			return conn, nil
		}
		lastErr = dErr
	}
	return nil, lastErr
}

func newSafeRemoteImageClient() *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           safeRemoteImageDialContext,
		ResponseHeaderTimeout: 15 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       30 * time.Second,
	}
	return &http.Client{
		Timeout:   15 * time.Second,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRemoteImageRedirects {
				return fmt.Errorf("图片重定向次数超过上限 (%d 次)", maxRemoteImageRedirects)
			}
			if err := validateRemoteImageURL(req.URL); err != nil {
				return fmt.Errorf("禁止重定向到不安全的目标地址: %w", err)
			}
			return nil
		},
	}
}

func fetchRemoteImage(ctx context.Context, rawURL string) ([]byte, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, errors.New("无效的图片链接")
	}
	if err := validateRemoteImageURL(parsed); err != nil {
		return nil, err
	}

	dlCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "KuraKeep-CoverFetcher/1.0")

	resp, err := remoteImageClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if rawCT := strings.TrimSpace(resp.Header.Get("Content-Type")); rawCT != "" {
		mediaType, _, parseErr := mime.ParseMediaType(rawCT)
		if parseErr != nil {
			return nil, fmt.Errorf("%w: %s", tpdb.ErrUnsupportedImageType, rawCT)
		}
		lowerMT := strings.ToLower(strings.TrimSpace(mediaType))
		if lowerMT != "application/octet-stream" && lowerMT != "binary/octet-stream" {
			if _, ok := tpdb.SafeRasterImageMIME(lowerMT); !ok {
				return nil, fmt.Errorf("%w: %s", tpdb.ErrUnsupportedImageType, lowerMT)
			}
		}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, cover.MaxCoverBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > cover.MaxCoverBytes {
		return nil, errors.New("图片体积超过 15MB 上限")
	}
	if _, ok := tpdb.SafeRasterImageMIME(http.DetectContentType(data)); !ok {
		return nil, fmt.Errorf("%w: %s", tpdb.ErrUnsupportedImageType, http.DetectContentType(data))
	}
	return data, nil
}
