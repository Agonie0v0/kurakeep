package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
	"github.com/go-chi/chi/v5"
)

type strmCacheStatsPayload struct {
	Hits   int64 `json:"hits"`
	Misses int64 `json:"misses"`
	Size   int   `json:"size"`
}

const (
	strmCfgSnapshotTTL = 2 * time.Second
	maxStrmPlayTraces  = 30
	strmProxyBufSize   = 128 * 1024
)

var strmProxyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, strmProxyBufSize)
		return &b
	},
}

type strmPlayTrace struct {
	Ts             int64  `json:"ts"`
	Method         string `json:"method"`
	Backend        string `json:"backend"`
	Filename       string `json:"filename"`
	Mode           string `json:"mode"`
	FallbackReason string `json:"fallback_reason,omitempty"`
	Cached         bool   `json:"cached"`
	ResolveMs      int64  `json:"resolve_ms"`
	TTFBMs         int64  `json:"ttfb_ms,omitempty"`
	TotalMs        int64  `json:"total_ms"`
	Status         int    `json:"status"`
	TargetHost     string `json:"target_host,omitempty"`
	UA             string `json:"ua,omitempty"`
	Error          string `json:"error,omitempty"`
}

type strmPlayMetricsSummary struct {
	TotalRequests  int64 `json:"total_requests"`
	CacheHits      int64 `json:"cache_hits"`
	ProxyFallbacks int64 `json:"proxy_fallbacks"`
	AvgResolveMs   int64 `json:"avg_resolve_ms"`
	AvgTTFBMs      int64 `json:"avg_ttfb_ms"`
}

func (s *Server) invalidateStrmConfigCache() {
	if s == nil {
		return
	}
	s.strmCfgMu.Lock()
	s.strmCfgEpoch++
	s.strmCfgSnapshot = nil
	s.strmCfgLoadedAt = time.Time{}
	s.strmCfgMu.Unlock()
}

func (s *Server) loadStrmPlayConfig(ctx context.Context) (config.AppConfig, error) {
	now := time.Now()
	s.strmCfgMu.RLock()
	if s.strmCfgSnapshot != nil && now.Sub(s.strmCfgLoadedAt) < strmCfgSnapshotTTL {
		cfg := s.strmCfgSnapshot.Clone()
		s.strmCfgMu.RUnlock()
		return cfg, nil
	}
	epoch := s.strmCfgEpoch
	s.strmCfgMu.RUnlock()

	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		return config.AppConfig{}, err
	}
	snap := cfg.Clone()
	s.strmCfgMu.Lock()
	if s.strmCfgEpoch == epoch {
		s.strmCfgSnapshot = &snap
		s.strmCfgLoadedAt = time.Now()
	}
	s.strmCfgMu.Unlock()
	return cfg, nil
}

func (s *Server) recordStrmPlayTrace(t strmPlayTrace) {
	if s == nil {
		return
	}
	if t.Ts == 0 {
		t.Ts = time.Now().Unix()
	}
	if t.ResolveMs < 0 {
		t.ResolveMs = 0
	}
	if t.TTFBMs < 0 {
		t.TTFBMs = 0
	}
	if t.TotalMs < 0 {
		t.TotalMs = 0
	}

	s.strmTraceMu.Lock()
	defer s.strmTraceMu.Unlock()

	s.strmPlayStats.TotalRequests++
	if t.Cached {
		s.strmPlayStats.CacheHits++
	}
	if t.FallbackReason != "" {
		s.strmPlayStats.ProxyFallbacks++
	}

	if len(s.strmPlayTraces) < maxStrmPlayTraces {
		s.strmPlayTraces = append(s.strmPlayTraces, strmPlayTrace{})
	}
	copy(s.strmPlayTraces[1:], s.strmPlayTraces[:len(s.strmPlayTraces)-1])
	s.strmPlayTraces[0] = t

	var (
		resolveSum   int64
		resolveCount int64
		ttfbSum      int64
		ttfbCount    int64
	)
	for _, item := range s.strmPlayTraces {
		if item.Mode == config.StrmPlaybackRedirect || item.Mode == config.StrmPlaybackProxy || item.ResolveMs > 0 {
			resolveSum += item.ResolveMs
			resolveCount++
		}
		if item.Mode == config.StrmPlaybackProxy && (item.TTFBMs > 0 || (item.Status >= 200 && item.Status < 400)) {
			ttfbSum += item.TTFBMs
			ttfbCount++
		}
	}
	if resolveCount > 0 {
		s.strmPlayStats.AvgResolveMs = resolveSum / resolveCount
	} else {
		s.strmPlayStats.AvgResolveMs = 0
	}
	if ttfbCount > 0 {
		s.strmPlayStats.AvgTTFBMs = ttfbSum / ttfbCount
	} else {
		s.strmPlayStats.AvgTTFBMs = 0
	}
}

func (s *Server) snapshotStrmPlayTraces() ([]strmPlayTrace, strmPlayMetricsSummary) {
	if s == nil {
		return []strmPlayTrace{}, strmPlayMetricsSummary{}
	}
	s.strmTraceMu.RLock()
	defer s.strmTraceMu.RUnlock()

	traces := make([]strmPlayTrace, len(s.strmPlayTraces))
	copy(traces, s.strmPlayTraces)
	return traces, s.strmPlayStats
}

func playbackClientFingerprint(cfg config.AppConfig, backend string) string {
	b := strings.ToLower(strings.TrimSpace(backend))
	h := sha256.New()
	write := func(k, v string) {
		_, _ = h.Write([]byte(k))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strings.TrimSpace(v)))
		_, _ = h.Write([]byte{0})
	}
	write("backend", b)
	switch b {
	case config.Backend115:
		write("cookies_115", cfg.Cookies115)
	case config.BackendCD2:
		write("cd2_addr", cfg.Cd2Address)
		write("cd2_token", cfg.Cd2Token)
		write("cd2_http", cfg.Cover.Cd2HttpBaseURL)
		write("local_mount", cfg.Cover.LocalMountPrefix)
	case config.BackendLocal:
		write("local_root", cfg.LocalRoot)
	default:
		write("cookies_115", cfg.Cookies115)
		write("cd2_addr", cfg.Cd2Address)
		write("cd2_token", cfg.Cd2Token)
		write("local_root", cfg.LocalRoot)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Server) invalidatePlaybackClient() {
	if s == nil {
		return
	}
	s.playbackMu.Lock()
	old := s.playbackClient
	s.playbackClient = nil
	s.playbackKey = ""
	s.playbackBackend = ""
	s.playbackMu.Unlock()

	s.invalidateStrmConfigCache()

	if closer, ok := old.(io.Closer); ok && closer != nil {
		_ = closer.Close()
	}
}

func (s *Server) invalidatePlaybackClientIfChanged(prevCfg, nextCfg config.AppConfig) {
	if s == nil {
		return
	}
	if strings.TrimSpace(prevCfg.Strm.SignSecret) != strings.TrimSpace(nextCfg.Strm.SignSecret) {
		s.invalidatePlaybackClient()
		return
	}

	prevBackend := normalizedBackend(prevCfg)
	nextBackend := normalizedBackend(nextCfg)
	if prevBackend != nextBackend || playbackClientFingerprint(prevCfg, prevBackend) != playbackClientFingerprint(nextCfg, nextBackend) {
		s.invalidatePlaybackClient()
		return
	}

	s.playbackMu.Lock()
	hasClient := s.playbackClient != nil
	activeBackend := s.playbackBackend
	activeKey := s.playbackKey
	s.playbackMu.Unlock()

	if !hasClient || activeBackend == "" {
		return
	}
	prevActiveKey := playbackClientFingerprint(prevCfg, activeBackend)
	nextActiveKey := playbackClientFingerprint(nextCfg, activeBackend)
	if prevActiveKey != nextActiveKey || activeKey != nextActiveKey {
		s.invalidatePlaybackClient()
	}
}

func (s *Server) getPlaybackClient(cfg config.AppConfig, backend string) (storage.Client, error) {
	b := strings.ToLower(strings.TrimSpace(backend))
	if b == "" {
		b = normalizedBackend(cfg)
	}
	key := playbackClientFingerprint(cfg, b)

	s.playbackMu.Lock()
	defer s.playbackMu.Unlock()

	if s.playbackClient != nil && s.playbackKey == key {
		return s.playbackClient, nil
	}

	effCfg := cfg.Clone()
	effCfg.Backend = b
	var (
		cli storage.Client
		err error
	)
	if s.playbackFactory != nil {
		cli, err = s.playbackFactory(effCfg)
	} else {
		cli, err = s.engine.NewStorageClient(effCfg)
	}
	if err != nil {
		return nil, err
	}

	old := s.playbackClient
	s.playbackClient = cli
	s.playbackKey = key
	s.playbackBackend = b
	if old != nil && old != cli {
		if closer, ok := old.(io.Closer); ok && closer != nil {
			_ = closer.Close()
		}
	}
	return cli, nil
}

func (s *Server) playbackCacheStats() strmCacheStatsPayload {
	if s == nil {
		return strmCacheStatsPayload{}
	}
	s.playbackMu.Lock()
	cli := s.playbackClient
	s.playbackMu.Unlock()
	if cli == nil {
		return strmCacheStatsPayload{}
	}
	type cacheStatsProvider interface {
		CacheStats() (hits, misses int64, size int)
	}
	if cp, ok := cli.(cacheStatsProvider); ok {
		hits, misses, size := cp.CacheStats()
		return strmCacheStatsPayload{
			Hits:   hits,
			Misses: misses,
			Size:   size,
		}
	}
	return strmCacheStatsPayload{}
}

func strmRouteParam(r *http.Request, key string) string {
	val := chi.URLParam(r, key)
	if r != nil && r.URL != nil && r.URL.RawPath != "" {
		if unescaped, err := url.PathUnescape(val); err == nil {
			return unescaped
		}
	}
	return val
}

func sanitizePlayError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, os.ErrNotExist) {
		return "目标云端文件不存在"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "解析直链超时"
	}
	if errors.Is(err, context.Canceled) {
		return "请求已取消"
	}
	return "解析直链失败"
}

var (
	strmLogURLRegex      = regexp.MustCompile(`https?://[^\s"'<>]+`)
	strmLogHeaderSecRe   = regexp.MustCompile(`(?i)\b(authorization|cookie|set-cookie)\s*[:=]\s*(?:bearer\s+|basic\s+)?[^\s,;]+`)
	strmLogKeyValSecRe   = regexp.MustCompile(`(?i)\b(sig|sign|signature|token|access_token|refresh_token|secret|sign_secret|password|passwd|cookie|cookies|seid|cid|uid|kid|auth|apikey|api_key)\s*[:=]\s*[^\s&;,"')]+`)
)

func truncateStrmUA(raw string) string {
	cleaned := strings.TrimSpace(httpLogLineReplacer.Replace(raw))
	if cleaned == "" {
		return "-"
	}
	runes := []rune(cleaned)
	if len(runes) <= 80 {
		return cleaned
	}
	return string(runes[:77]) + "..."
}

func extractURLHostname(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil {
		return ""
	}
	return strings.TrimSpace(u.Hostname())
}

func sanitizeStrmLogField(raw string) string {
	return strings.TrimSpace(httpLogLineReplacer.Replace(raw))
}

func sanitizeStrmLogError(err error, secrets ...string) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(httpLogLineReplacer.Replace(err.Error()))
	if msg == "" {
		return ""
	}
	msg = strmLogURLRegex.ReplaceAllStringFunc(msg, func(match string) string {
		trimmed := strings.TrimRight(match, ".,;:)]}")
		suffix := match[len(trimmed):]
		u, parseErr := url.Parse(trimmed)
		if parseErr != nil || u == nil || u.Scheme == "" || u.Host == "" {
			return "[redacted-url]" + suffix
		}
		host := strings.TrimSpace(u.Hostname())
		if host == "" {
			return "[redacted-url]" + suffix
		}
		if port := strings.TrimSpace(u.Port()); port != "" {
			host = host + ":" + port
		}
		hasExtra := (u.Path != "" && u.Path != "/") || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != ""
		if hasExtra {
			return u.Scheme + "://" + host + "/[redacted]" + suffix
		}
		return u.Scheme + "://" + host + suffix
	})
	msg = strmLogHeaderSecRe.ReplaceAllString(msg, "$1=[redacted]")
	msg = strmLogKeyValSecRe.ReplaceAllString(msg, "$1=[redacted]")
	for _, sec := range secrets {
		s := strings.TrimSpace(sec)
		if len(s) >= 4 {
			msg = strings.ReplaceAll(msg, s, "[redacted]")
		}
	}
	runes := []rune(msg)
	if len(runes) > 500 {
		msg = string(runes[:497]) + "..."
	}
	return msg
}

func resolvedHeaderValue(headers map[string]string, name string) string {
	for k, v := range headers {
		if strings.EqualFold(strings.TrimSpace(k), name) {
			return v
		}
	}
	return ""
}

func (s *Server) handleStrmPlay(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	method := r.Method
	clientIP := clientIPFromRequest(r)
	ua := truncateStrmUA(r.UserAgent())
	backend := strings.ToLower(strings.TrimSpace(strmRouteParam(r, "backend")))
	ref := strmRouteParam(r, "ref")
	filename := strmRouteParam(r, "filename")

	logBackend := sanitizeStrmLogField(backend)
	if logBackend == "" {
		logBackend = "-"
	}
	logFile := sanitizeStrmLogField(filename)
	logPlay := func(level, format string, args ...any) {
		detail := fmt.Sprintf(format, args...)
		s.logf(
			level,
			"strm",
			"play method=%s backend=%s filename=%q ip=%s ua=%q elapsed_ms=%d %s",
			method,
			logBackend,
			logFile,
			clientIP,
			ua,
			time.Since(started).Milliseconds(),
			detail,
		)
	}

	cfg, err := s.loadStrmPlayConfig(r.Context())
	if err != nil {
		logPlay("ERROR", "status=%d reason=config_load_error err=%s", http.StatusInternalServerError, sanitizeStrmLogError(err))
		writeError(w, http.StatusInternalServerError, "加载配置失败")
		return
	}
	if !cfg.Strm.Enabled || strings.TrimSpace(cfg.Strm.SignSecret) == "" {
		reason := "strm_disabled"
		if cfg.Strm.Enabled {
			reason = "sign_secret_missing"
		}
		logPlay("WARN", "status=%d reason=%s", http.StatusNotFound, reason)
		writeError(w, http.StatusNotFound, "STRM 播放未启用")
		return
	}

	sig := strings.TrimSpace(r.URL.Query().Get("sig"))
	if !strm.VerifySignature(cfg.Strm.SignSecret, backend, ref, filename, sig) {
		logPlay("WARN", "status=%d reason=invalid_signature", http.StatusForbidden)
		writeError(w, http.StatusForbidden, "无效的播放签名")
		return
	}

	secrets := []string{cfg.Strm.SignSecret, cfg.Cd2Token, cfg.Cookies115}

	if backend == config.BackendLocal {
		recordLocal := func(status int, errMsg string) {
			s.recordStrmPlayTrace(strmPlayTrace{
				Ts:       time.Now().Unix(),
				Method:   method,
				Backend:  logBackend,
				Filename: logFile,
				Mode:     config.BackendLocal,
				TotalMs:  time.Since(started).Milliseconds(),
				Status:   status,
				UA:       ua,
				Error:    errMsg,
			})
		}
		localPathRef, decErr := strm.DecodePlaybackRefCD2(ref)
		if decErr != nil {
			logPlay("WARN", "status=%d reason=invalid_ref", http.StatusBadRequest)
			recordLocal(http.StatusBadRequest, "无效的本地播放引用")
			writeError(w, http.StatusBadRequest, "无效的本地播放引用")
			return
		}
		cli, cliErr := s.getPlaybackClient(cfg, config.BackendLocal)
		if cliErr != nil {
			logPlay("ERROR", "status=%d reason=storage_client_init_error err=%s", http.StatusBadGateway, sanitizeStrmLogError(cliErr, secrets...))
			recordLocal(http.StatusBadGateway, "存储客户端不可用")
			writeError(w, http.StatusBadGateway, "存储客户端不可用")
			return
		}
		pathResolver, ok := cli.(storage.OSPathResolver)
		if !ok || pathResolver == nil {
			logPlay("ERROR", "status=%d reason=unsupported_path_resolver", http.StatusBadRequest)
			recordLocal(http.StatusBadRequest, "当前存储后端不支持本地路径解析")
			writeError(w, http.StatusBadRequest, "当前存储后端不支持本地路径解析")
			return
		}
		osPath, ok := pathResolver.ResolveOSPath(localPathRef)
		if !ok || strings.TrimSpace(osPath) == "" {
			logPlay("WARN", "status=%d reason=local_path_out_of_bounds", http.StatusForbidden)
			recordLocal(http.StatusForbidden, "播放路径越界或无效")
			writeError(w, http.StatusForbidden, "播放路径越界或无效")
			return
		}
		st, statErr := os.Stat(osPath)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				logPlay("WARN", "status=%d reason=local_file_missing", http.StatusNotFound)
				recordLocal(http.StatusNotFound, "目标本地文件不存在")
				writeError(w, http.StatusNotFound, "目标本地文件不存在")
				return
			}
			logPlay("ERROR", "status=%d reason=local_stat_error err=%s", http.StatusBadGateway, sanitizeStrmLogError(statErr, secrets...))
			recordLocal(http.StatusBadGateway, "读取本地媒体文件失败")
			writeError(w, http.StatusBadGateway, "读取本地媒体文件失败")
			return
		}
		if st.IsDir() {
			logPlay("WARN", "status=%d reason=local_path_is_dir", http.StatusBadRequest)
			recordLocal(http.StatusBadRequest, "目标播放路径不是有效文件")
			writeError(w, http.StatusBadRequest, "目标播放路径不是有效文件")
			return
		}
		recordLocal(http.StatusOK, "")
		logPlay("INFO", "mode=local status=%d", http.StatusOK)
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, osPath)
		return
	}

	// Never allow unauthenticated ?mode=proxy to bypass an admin's redirect global policy.
	// Query param may only downgrade from proxy to redirect.
	mode := strings.ToLower(strings.TrimSpace(cfg.Strm.PlaybackMode))
	if mode != config.StrmPlaybackProxy {
		mode = config.StrmPlaybackRedirect
	}
	if qMode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode"))); qMode == config.StrmPlaybackRedirect {
		mode = config.StrmPlaybackRedirect
	}

	dlReq := storage.DirectURLRequest{
		UserAgent: r.UserAgent(),
		Options: storage.DownloadOptions{
			Cd2HttpBaseURL:   cfg.Cover.Cd2HttpBaseURL,
			LocalMountPrefix: cfg.Cover.LocalMountPrefix,
		},
	}
	switch backend {
	case config.Backend115:
		pickCode, fileID, decErr := strm.DecodePlaybackRef115(ref)
		if decErr != nil {
			logPlay("WARN", "status=%d reason=invalid_ref", http.StatusBadRequest)
			s.recordStrmPlayTrace(strmPlayTrace{
				Ts:       time.Now().Unix(),
				Method:   method,
				Backend:  logBackend,
				Filename: logFile,
				Mode:     mode,
				TotalMs:  time.Since(started).Milliseconds(),
				Status:   http.StatusBadRequest,
				UA:       ua,
				Error:    "无效的 115 播放引用",
			})
			writeError(w, http.StatusBadRequest, "无效的 115 播放引用")
			return
		}
		dlReq.PickCode = pickCode
		dlReq.FileID = fileID
	case config.BackendCD2:
		cloudPath, decErr := strm.DecodePlaybackRefCD2(ref)
		if decErr != nil {
			logPlay("WARN", "status=%d reason=invalid_ref", http.StatusBadRequest)
			s.recordStrmPlayTrace(strmPlayTrace{
				Ts:       time.Now().Unix(),
				Method:   method,
				Backend:  logBackend,
				Filename: logFile,
				Mode:     mode,
				TotalMs:  time.Since(started).Milliseconds(),
				Status:   http.StatusBadRequest,
				UA:       ua,
				Error:    "无效的 CD2 播放引用",
			})
			writeError(w, http.StatusBadRequest, "无效的 CD2 播放引用")
			return
		}
		dlReq.FilePath = cloudPath
		dlReq.FileID = cloudPath
	default:
		logPlay("WARN", "status=%d reason=unsupported_backend", http.StatusBadRequest)
		s.recordStrmPlayTrace(strmPlayTrace{
			Ts:       time.Now().Unix(),
			Method:   method,
			Backend:  logBackend,
			Filename: logFile,
			Mode:     mode,
			TotalMs:  time.Since(started).Milliseconds(),
			Status:   http.StatusBadRequest,
			UA:       ua,
			Error:    "不支持的播放存储后端",
		})
		writeError(w, http.StatusBadRequest, "不支持的播放存储后端")
		return
	}

	cli, err := s.getPlaybackClient(cfg, backend)
	if err != nil {
		logPlay("ERROR", "status=%d reason=storage_client_init_error err=%s", http.StatusBadGateway, sanitizeStrmLogError(err, secrets...))
		s.recordStrmPlayTrace(strmPlayTrace{
			Ts:       time.Now().Unix(),
			Method:   method,
			Backend:  logBackend,
			Filename: logFile,
			Mode:     mode,
			TotalMs:  time.Since(started).Milliseconds(),
			Status:   http.StatusBadGateway,
			UA:       ua,
			Error:    "存储客户端不可用",
		})
		writeError(w, http.StatusBadGateway, "存储客户端不可用")
		return
	}
	resolver, ok := cli.(storage.DirectURLResolver)
	if !ok || resolver == nil {
		logPlay("ERROR", "status=%d reason=unsupported_direct_url_resolver", http.StatusBadRequest)
		s.recordStrmPlayTrace(strmPlayTrace{
			Ts:       time.Now().Unix(),
			Method:   method,
			Backend:  logBackend,
			Filename: logFile,
			Mode:     mode,
			TotalMs:  time.Since(started).Milliseconds(),
			Status:   http.StatusBadRequest,
			UA:       ua,
			Error:    "当前存储后端不支持直链解析",
		})
		writeError(w, http.StatusBadRequest, "当前存储后端不支持直链解析")
		return
	}

	resolveStart := time.Now()
	resolved, err := resolver.ResolveDirectURL(r.Context(), dlReq)
	resolveMs := time.Since(resolveStart).Milliseconds()
	if err != nil {
		status := http.StatusBadGateway
		clientMsg := sanitizePlayError(err)
		if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
			clientMsg = "目标云端文件不存在"
		}
		logPlay("ERROR", "status=%d reason=resolve_direct_url_error err=%s", status, sanitizeStrmLogError(err, secrets...))
		s.recordStrmPlayTrace(strmPlayTrace{
			Ts:        time.Now().Unix(),
			Method:    method,
			Backend:   logBackend,
			Filename:  logFile,
			Mode:      mode,
			ResolveMs: resolveMs,
			TotalMs:   time.Since(started).Milliseconds(),
			Status:    status,
			UA:        ua,
			Error:     clientMsg,
		})
		writeError(w, status, clientMsg)
		return
	}
	if resolved == nil || strings.TrimSpace(resolved.URL) == "" {
		logPlay("ERROR", "status=%d reason=empty_direct_url", http.StatusBadGateway)
		s.recordStrmPlayTrace(strmPlayTrace{
			Ts:        time.Now().Unix(),
			Method:    method,
			Backend:   logBackend,
			Filename:  logFile,
			Mode:      mode,
			ResolveMs: resolveMs,
			TotalMs:   time.Since(started).Milliseconds(),
			Status:    http.StatusBadGateway,
			UA:        ua,
			Error:     "上游未返回有效播放直链",
		})
		writeError(w, http.StatusBadGateway, "上游未返回有效播放直链")
		return
	}

	// Auto-proxy CD2 direct URLs that require server-held Authorization headers or a bound
	// upstream User-Agent differing from the player's UA (prevents 401/403 on 302).
	// For 115, never let an unauthenticated empty User-Agent bypass global redirect or ?mode=redirect.
	playerUA := strings.TrimSpace(r.UserAgent())
	fallbackReason := ""
	if backend == config.BackendCD2 {
		upUA := strings.TrimSpace(resolvedHeaderValue(resolved.Headers, "User-Agent"))
		upAuth := strings.TrimSpace(resolvedHeaderValue(resolved.Headers, "Authorization"))
		if (upUA != "" && upUA != playerUA) || upAuth != "" {
			reason := "ua_mismatch"
			if upAuth != "" && upUA != "" && upUA != playerUA {
				reason = "auth_header_and_ua_mismatch"
			} else if upAuth != "" {
				reason = "auth_header_required"
			}
			if mode != config.StrmPlaybackProxy {
				fallbackReason = reason
				logPlay("INFO", "cd2 auto-proxy fallback reason=%s target_host=%s", fallbackReason, extractURLHostname(resolved.URL))
			}
			mode = config.StrmPlaybackProxy
		}
	}

	if mode == config.StrmPlaybackProxy {
		s.proxyStrmStream(w, r, cli, resolver, dlReq, resolved, started, resolveMs, fallbackReason, logBackend, logFile, ua, logPlay, secrets)
		return
	}

	targetHost := extractURLHostname(resolved.URL)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Location", resolved.URL)
	w.WriteHeader(http.StatusFound)
	s.recordStrmPlayTrace(strmPlayTrace{
		Ts:         time.Now().Unix(),
		Method:     method,
		Backend:    logBackend,
		Filename:   logFile,
		Mode:       config.StrmPlaybackRedirect,
		Cached:     resolved.Cached,
		ResolveMs:  resolveMs,
		TotalMs:    time.Since(started).Milliseconds(),
		Status:     http.StatusFound,
		TargetHost: targetHost,
		UA:         ua,
	})
	logPlay("INFO", "mode=redirect cached=%t target_host=%s status=%d", resolved.Cached, targetHost, http.StatusFound)
}

type plainWriter struct {
	io.Writer
}

func copyStreamWithFirstChunkFlush(w http.ResponseWriter, src io.Reader) (int64, error) {
	bufPtr := strmProxyBufPool.Get().(*[]byte)
	buf := *bufPtr
	defer strmProxyBufPool.Put(bufPtr)

	var written int64
	n, readErr := src.Read(buf)
	if n > 0 {
		nw, writeErr := w.Write(buf[:n])
		if nw > 0 {
			written += int64(nw)
		}
		if writeErr != nil {
			return written, writeErr
		}
		if nw != n {
			return written, io.ErrShortWrite
		}
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}
	if readErr != nil {
		if errors.Is(readErr, io.EOF) {
			return written, nil
		}
		return written, readErr
	}

	copied, copyErr := io.CopyBuffer(plainWriter{w}, src, buf)
	return written + copied, copyErr
}

func doStrmProxyRequest(r *http.Request, resolved *storage.DirectURLResult) (*http.Response, error) {
	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, resolved.URL, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range resolved.Headers {
		if strings.TrimSpace(k) != "" && v != "" {
			upReq.Header.Set(k, v)
		}
	}
	if upReq.Header.Get("User-Agent") == "" && r.UserAgent() != "" {
		upReq.Header.Set("User-Agent", r.UserAgent())
	}
	for _, hdr := range []string{
		"Range",
		"If-Range",
		"If-Match",
		"If-None-Match",
		"If-Modified-Since",
		"If-Unmodified-Since",
	} {
		if val := r.Header.Get(hdr); val != "" {
			upReq.Header.Set(hdr, val)
		}
	}
	return safeStreamProxyClient.Do(upReq)
}

func (s *Server) proxyStrmStream(
	w http.ResponseWriter,
	r *http.Request,
	cli storage.Client,
	resolver storage.DirectURLResolver,
	dlReq storage.DirectURLRequest,
	resolved *storage.DirectURLResult,
	started time.Time,
	resolveMs int64,
	fallbackReason string,
	logBackend string,
	logFile string,
	ua string,
	logPlay func(level, format string, args ...any),
	secrets []string,
) {
	targetHost := extractURLHostname(resolved.URL)
	recordProxy := func(status int, cached bool, host string, ttfbMs int64, errMsg string) {
		totalMs := time.Since(started).Milliseconds()
		if sum := resolveMs + ttfbMs; totalMs < sum {
			totalMs = sum
		}
		s.recordStrmPlayTrace(strmPlayTrace{
			Ts:             time.Now().Unix(),
			Method:         r.Method,
			Backend:        logBackend,
			Filename:       logFile,
			Mode:           config.StrmPlaybackProxy,
			FallbackReason: fallbackReason,
			Cached:         cached,
			ResolveMs:      resolveMs,
			TTFBMs:         ttfbMs,
			TotalMs:        totalMs,
			Status:         status,
			TargetHost:     host,
			UA:             ua,
			Error:          errMsg,
		})
	}

	upStart := time.Now()
	upResp, err := doStrmProxyRequest(r, resolved)
	ttfbMs := time.Since(upStart).Milliseconds()
	if err != nil {
		if r.Context().Err() != nil {
			recordProxy(0, resolved.Cached, targetHost, ttfbMs, "请求已取消")
			logPlay("WARN", "mode=proxy cached=%t target_host=%s reason=client_canceled err=%s", resolved.Cached, targetHost, sanitizeStrmLogError(err, secrets...))
			return
		}
		recordProxy(http.StatusBadGateway, resolved.Cached, targetHost, ttfbMs, "请求上游媒体流失败")
		logPlay("ERROR", "mode=proxy cached=%t target_host=%s status=%d reason=upstream_request_error err=%s", resolved.Cached, targetHost, http.StatusBadGateway, sanitizeStrmLogError(err, secrets...))
		writeError(w, http.StatusBadGateway, "请求上游媒体流失败")
		return
	}

	// On upstream 403 for a cached direct URL, evict cache and retry once with a freshly resolved URL.
	if upResp.StatusCode == http.StatusForbidden && resolved.Cached && resolver != nil {
		if inv, ok := any(cli).(interface{ InvalidateDirectURL(storage.DirectURLRequest) }); ok {
			logPlay("WARN", "mode=proxy cached=true target_host=%s status=%d reason=upstream_403_cache_retry", targetHost, upResp.StatusCode)
			_ = upResp.Body.Close()
			inv.InvalidateDirectURL(dlReq)
			reResolveStart := time.Now()
			fresh, reErr := resolver.ResolveDirectURL(r.Context(), dlReq)
			resolveMs += time.Since(reResolveStart).Milliseconds()
			if reErr != nil {
				status := http.StatusBadGateway
				clientMsg := sanitizePlayError(reErr)
				if errors.Is(reErr, os.ErrNotExist) {
					status = http.StatusNotFound
					clientMsg = "目标云端文件不存在"
				}
				recordProxy(status, false, targetHost, ttfbMs, clientMsg)
				logPlay("ERROR", "mode=proxy cached=false target_host=%s status=%d reason=retry_resolve_error err=%s", targetHost, status, sanitizeStrmLogError(reErr, secrets...))
				writeError(w, status, clientMsg)
				return
			}
			if fresh == nil || strings.TrimSpace(fresh.URL) == "" {
				recordProxy(http.StatusBadGateway, false, targetHost, ttfbMs, "上游未返回有效播放直链")
				logPlay("ERROR", "mode=proxy cached=false target_host=%s status=%d reason=retry_empty_direct_url", targetHost, http.StatusBadGateway)
				writeError(w, http.StatusBadGateway, "上游未返回有效播放直链")
				return
			}
			resolved = fresh
			targetHost = extractURLHostname(resolved.URL)
			retryUpStart := time.Now()
			retryResp, retryErr := doStrmProxyRequest(r, fresh)
			ttfbMs += time.Since(retryUpStart).Milliseconds()
			if retryErr != nil {
				if r.Context().Err() != nil {
					recordProxy(0, resolved.Cached, targetHost, ttfbMs, "请求已取消")
					logPlay("WARN", "mode=proxy cached=%t target_host=%s reason=retry_client_canceled err=%s", resolved.Cached, targetHost, sanitizeStrmLogError(retryErr, secrets...))
					return
				}
				recordProxy(http.StatusBadGateway, resolved.Cached, targetHost, ttfbMs, "请求上游媒体流失败")
				logPlay("ERROR", "mode=proxy cached=%t target_host=%s status=%d reason=retry_upstream_request_error err=%s", resolved.Cached, targetHost, http.StatusBadGateway, sanitizeStrmLogError(retryErr, secrets...))
				writeError(w, http.StatusBadGateway, "请求上游媒体流失败")
				return
			}
			upResp = retryResp
		}
	}
	defer upResp.Body.Close()

	// Security allowlist: never forward Set-Cookie, Authorization, tokens, or signed redirect locations.
	for _, hdr := range []string{
		"Content-Type",
		"Content-Length",
		"Content-Range",
		"Accept-Ranges",
		"ETag",
		"Last-Modified",
		"Content-Disposition",
	} {
		if val := upResp.Header.Get(hdr); val != "" {
			w.Header().Set(hdr, val)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(upResp.StatusCode)

	traceErr := ""
	if upResp.StatusCode >= 400 {
		traceErr = fmt.Sprintf("上游返回 HTTP %d", upResp.StatusCode)
	}
	recordProxy(upResp.StatusCode, resolved.Cached, targetHost, ttfbMs, traceErr)

	switch {
	case upResp.StatusCode >= 200 && upResp.StatusCode < 300:
		logPlay("INFO", "mode=proxy cached=%t target_host=%s status=%d", resolved.Cached, targetHost, upResp.StatusCode)
	case upResp.StatusCode >= 500:
		logPlay("ERROR", "mode=proxy cached=%t target_host=%s status=%d reason=upstream_non_2xx", resolved.Cached, targetHost, upResp.StatusCode)
	default:
		logPlay("WARN", "mode=proxy cached=%t target_host=%s status=%d reason=upstream_non_2xx", resolved.Cached, targetHost, upResp.StatusCode)
	}

	if r.Method != http.MethodHead {
		_, _ = copyStreamWithFirstChunkFlush(w, upResp.Body)
	}
}

func countStrmFilesUnderRoot(root string) int {
	if strings.TrimSpace(root) == "" {
		return 0
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return 0
	}
	count := 0
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, wErr error) error {
		if wErr != nil || d == nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.IsDir() && strings.EqualFold(filepath.Ext(d.Name()), ".strm") {
			count++
		}
		return nil
	})
	return count
}

func (s *Server) handleStrmStatus(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	outputRoot := strings.TrimSpace(cfg.EffectiveStrmOutputRoot())
	writable := false
	rootErrMsg := ""
	fileCount := 0

	if resolvedRoot, rErr := strm.ResolveOutputRoot(cfg); rErr != nil {
		rootErrMsg = rErr.Error()
	} else {
		outputRoot = resolvedRoot
		writable, rootErrMsg = probeDirectoryWritable(resolvedRoot)
		fileCount = countStrmFilesUnderRoot(resolvedRoot)
	}

	layoutMode := cfg.Strm.LayoutMode
	if layoutMode == "" {
		layoutMode = config.StrmLayoutPreserveCategory
	}
	contentMode := cfg.Strm.ContentMode
	if contentMode == "" {
		contentMode = config.StrmContentKuraKeep302
	}
	playbackMode := cfg.Strm.PlaybackMode
	if playbackMode == "" {
		playbackMode = config.StrmPlaybackRedirect
	}

	recentPlays, playMetrics := s.snapshotStrmPlayTraces()

	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":              cfg.Strm.Enabled,
		"output_root":          outputRoot,
		"output_root_writable": writable,
		"output_root_error":    rootErrMsg,
		"strm_file_count":      fileCount,
		"layout_mode":          layoutMode,
		"content_mode":         contentMode,
		"playback_mode":        playbackMode,
		"sign_secret_set":      strings.TrimSpace(cfg.Strm.SignSecret) != "",
		"cache_stats":          s.playbackCacheStats(),
		"last_sync":            s.engine.GetStrmLastSync(r.Context()),
		"recent_plays":         recentPlays,
		"play_metrics":         playMetrics,
	})
}

func (s *Server) handleStrmPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CloudPath      string                 `json:"cloud_path"`
		CloudTargetDir string                 `json:"cloud_target_dir"`
		RelDir         string                 `json:"rel_dir"`
		FileName       string                 `json:"file_name"`
		CategoryID     string                 `json:"category_id"`
		Backend        string                 `json:"backend"`
		PickCode       string                 `json:"pick_code"`
		FileID         string                 `json:"file_id"`
		StrmOverride   *config.StrmConfigPatch `json:"strm_override"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	previewCfg := cfg.Clone()
	if req.StrmOverride != nil {
		previewCfg.ApplyUpdate(config.AppConfigPatch{Strm: req.StrmOverride})
		if req.StrmOverride.SignSecret != nil && strings.TrimSpace(*req.StrmOverride.SignSecret) == secretClearSentinel {
			previewCfg.Strm.SignSecret = ""
		}
	}

	warnings := make([]string, 0)
	mode := strings.ToLower(strings.TrimSpace(previewCfg.Strm.ContentMode))
	if mode == "" {
		mode = config.StrmContentKuraKeep302
	}
	if mode == config.StrmContentKuraKeep302 && strings.TrimSpace(previewCfg.Strm.SignSecret) == "" {
		previewCfg.Strm.SignSecret = "preview_placeholder_secret"
		warnings = append(warnings, "尚未生成签名密钥 (sign_secret)，预览链接使用临时占位签名")
	}

	cloudPath := strings.TrimSpace(req.CloudPath)
	cloudTargetDir := strings.TrimSpace(req.CloudTargetDir)
	fileName := strings.TrimSpace(req.FileName)
	if cloudPath != "" {
		norm := strings.ReplaceAll(cloudPath, `\`, "/")
		if fileName == "" {
			fileName = path.Base(norm)
		}
		if cloudTargetDir == "" {
			d := path.Dir(norm)
			if d != "." {
				cloudTargetDir = d
			}
		}
	}

	categoryID := strings.TrimSpace(req.CategoryID)
	relDir := strings.TrimSpace(req.RelDir)
	var extraSubdir, extraRelSub string
	if cloudTargetDir != "" && (categoryID == "" || relDir == "") {
		// Derive category/extra mapping from normalized cloud directory when omitted.
		bestPrefix := ""
		if categoryID == "" {
			for _, cat := range previewCfg.EffectiveCategories() {
				lib := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(cat.LibraryDir), `\`, "/"), "/")
				normCloud := strings.TrimRight(strings.ReplaceAll(cloudTargetDir, `\`, "/"), "/")
				if lib != "" && (normCloud == lib || strings.HasPrefix(normCloud, lib+"/")) && len(lib) > len(bestPrefix) {
					bestPrefix = lib
					categoryID = cat.ID
					if relDir == "" {
						relDir = strings.Trim(strings.TrimPrefix(normCloud, lib), "/")
					}
				}
			}
		}
		normCloud := strings.TrimRight(strings.ReplaceAll(cloudTargetDir, `\`, "/"), "/")
		bestExtraLen := len(bestPrefix)
		for _, extra := range previewCfg.Strm.ExtraSyncDirs {
			if !extra.Enabled || strings.TrimSpace(extra.CloudDir) == "" {
				continue
			}
			exPrefix := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(extra.CloudDir), `\`, "/"), "/")
			if exPrefix != "" && (normCloud == exPrefix || strings.HasPrefix(normCloud, exPrefix+"/")) && len(exPrefix) > bestExtraLen {
				bestExtraLen = len(exPrefix)
				categoryID = ""
				extraSubdir = strings.TrimSpace(extra.LocalSubdir)
				if extraSubdir == "" {
					extraSubdir = path.Base(exPrefix)
				}
				extraRelSub = strings.Trim(strings.TrimPrefix(normCloud, exPrefix), "/")
			}
		}
	}

	res, err := s.engine.StrmService().Preview(previewCfg, strm.PreviewRequest{
		CategoryID:     categoryID,
		CloudTargetDir: cloudTargetDir,
		RelDir:         relDir,
		ExtraSubdir:    extraSubdir,
		ExtraRelSubDir: extraRelSub,
		Backend:        strings.TrimSpace(req.Backend),
		CloudFilePath:  cloudPath,
		FileID:         strings.TrimSpace(req.FileID),
		PickCode:       strings.TrimSpace(req.PickCode),
		FileName:       fileName,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"output_root":     res.OutputRoot,
		"rel_dir":         res.RelDir,
		"local_dir":       res.LocalDir,
		"strm_file_name":  res.StrmFileName,
		"local_strm_path": res.TargetStrmPath,
		"strm_content":    res.Content,
		"warnings":        warnings,
	})
}

func (s *Server) handleStrmSync(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Source       string `json:"source"`
		DryRun       bool   `json:"dry_run"`
		CleanOrphans *bool  `json:"clean_orphans"`
		TargetDir    string `json:"target_dir"`
		CategoryID   string `json:"category_id"`
		ExtraDirID   string `json:"extra_dir_id"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	cleanOrphans := false
	if req.CleanOrphans != nil {
		cleanOrphans = *req.CleanOrphans
	}
	res, err := s.engine.SyncStrm(r.Context(), engine.StrmSyncRequest{
		Source:       req.Source,
		DryRun:       req.DryRun,
		CleanOrphans: cleanOrphans,
		TargetDir:    req.TargetDir,
		CategoryID:   req.CategoryID,
		ExtraDirID:   req.ExtraDirID,
	})
	if err != nil {
		if errors.Is(err, engine.ErrMaintenanceBusy) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, engine.ErrNotConfigured) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleStrmSyncStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Source       string `json:"source"`
		DryRun       bool   `json:"dry_run"`
		CleanOrphans *bool  `json:"clean_orphans"`
		TargetDir    string `json:"target_dir"`
		CategoryID   string `json:"category_id"`
		ExtraDirID   string `json:"extra_dir_id"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	cleanOrphans := false
	if req.CleanOrphans != nil {
		cleanOrphans = *req.CleanOrphans
	}
	snap, err := s.engine.StartSyncStrmAsync(engine.StrmSyncRequest{
		Source:       req.Source,
		DryRun:       req.DryRun,
		CleanOrphans: cleanOrphans,
		TargetDir:    req.TargetDir,
		CategoryID:   req.CategoryID,
		ExtraDirID:   req.ExtraDirID,
	})
	if err != nil {
		if errors.Is(err, engine.ErrMaintenanceBusy) || errors.Is(err, engine.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, engine.ErrNotConfigured) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleStrmTestPlay(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Backend   string `json:"backend"`
		FileID    string `json:"file_id"`
		PickCode  string `json:"pick_code"`
		CloudPath string `json:"cloud_path"`
		UserAgent string `json:"user_agent"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	backend := strings.ToLower(strings.TrimSpace(req.Backend))
	if backend == "" {
		backend = normalizedBackend(cfg)
	}
	ua := strings.TrimSpace(req.UserAgent)
	if ua == "" {
		ua = r.UserAgent()
	}
	playbackMode := strings.ToLower(strings.TrimSpace(cfg.Strm.PlaybackMode))
	if playbackMode == "" {
		playbackMode = config.StrmPlaybackRedirect
	}

	if strings.TrimSpace(req.FileID) == "" && strings.TrimSpace(req.PickCode) == "" && strings.TrimSpace(req.CloudPath) == "" {
		writeError(w, http.StatusBadRequest, "请提供 file_id、pick_code 或 cloud_path")
		return
	}

	secrets := []string{cfg.Strm.SignSecret, cfg.Cd2Token, cfg.Cookies115}

	cli, err := s.getPlaybackClient(cfg, backend)
	if err != nil {
		s.logf("WARN", "strm", "test-play backend=%s playback_mode=%s ok=false reason=storage_client_init_error err=%s", sanitizeStrmLogField(backend), playbackMode, sanitizeStrmLogError(err, secrets...))
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            false,
			"backend":       backend,
			"playback_mode": playbackMode,
			"error":         "存储客户端初始化失败",
		})
		return
	}
	resolver, ok := cli.(storage.DirectURLResolver)
	if !ok || resolver == nil {
		s.logf("WARN", "strm", "test-play backend=%s playback_mode=%s ok=false reason=unsupported_direct_url_resolver", sanitizeStrmLogField(backend), playbackMode)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            false,
			"backend":       backend,
			"playback_mode": playbackMode,
			"error":         "当前存储后端不支持直链解析",
		})
		return
	}

	start := time.Now()
	resolved, err := resolver.ResolveDirectURL(r.Context(), storage.DirectURLRequest{
		FileID:    strings.TrimSpace(req.FileID),
		PickCode:  strings.TrimSpace(req.PickCode),
		FilePath:  strings.TrimSpace(req.CloudPath),
		UserAgent: ua,
		Options: storage.DownloadOptions{
			Cd2HttpBaseURL:   cfg.Cover.Cd2HttpBaseURL,
			LocalMountPrefix: cfg.Cover.LocalMountPrefix,
		},
	})
	elapsedMs := time.Since(start).Milliseconds()
	if err != nil {
		s.logf("WARN", "strm", "test-play backend=%s playback_mode=%s elapsed_ms=%d ok=false err=%s", sanitizeStrmLogField(backend), playbackMode, elapsedMs, sanitizeStrmLogError(err, secrets...))
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            false,
			"backend":       backend,
			"elapsed_ms":    elapsedMs,
			"playback_mode": playbackMode,
			"error":         sanitizePlayError(err),
		})
		return
	}

	targetHost := ""
	logHost := ""
	if resolved != nil && strings.TrimSpace(resolved.URL) != "" {
		if parsed, pErr := url.Parse(resolved.URL); pErr == nil {
			targetHost = parsed.Host
		}
		logHost = extractURLHostname(resolved.URL)
	}
	var expiresAt int64
	cached := false
	if resolved != nil {
		cached = resolved.Cached
		if resolved.ExpiresAt > 0 {
			expiresAt = resolved.ExpiresAt
		}
	}

	s.logf("INFO", "strm", "test-play backend=%s playback_mode=%s target_host=%s cached=%t elapsed_ms=%d ok=true", sanitizeStrmLogField(backend), playbackMode, logHost, cached, elapsedMs)

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"backend":       backend,
		"target_host":   targetHost,
		"cached":        cached,
		"expires_at":    expiresAt,
		"elapsed_ms":    elapsedMs,
		"playback_mode": playbackMode,
	})
}

func (s *Server) handleStrmRotateSecret(w http.ResponseWriter, r *http.Request) {
	newSecret, err := strm.GenerateSignSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	var updatedCfg config.AppConfig
	lockErr := s.engine.WithMaintenanceLock(func() error {
		cfg, loadErr := s.db.LoadConfig(r.Context())
		if loadErr != nil {
			return loadErr
		}
		cfg.Strm.SignSecret = newSecret
		if saveErr := s.db.SaveConfig(r.Context(), cfg); saveErr != nil {
			return saveErr
		}
		s.invalidateStrmConfigCache()
		s.invalidatePlaybackClient()
		s.invalidateDiagnosticsCache()
		s.engine.NotifyConfigChanged()
		updatedCfg = cfg
		return nil
	})
	if lockErr != nil {
		if errors.Is(lockErr, engine.ErrMaintenanceBusy) {
			writeError(w, http.StatusConflict, lockErr.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, lockErr.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"strm":    toAPIPublicConfig(updatedCfg).Strm,
		"message": "STRM 签名密钥已轮换，旧签名播放链接已立即失效；请执行一次 STRM 同步以更新现有 .strm 文件",
	})
}

func (s *Server) handleIntegrationStrmWebhook(w http.ResponseWriter, r *http.Request) {
	var req engine.StrmWebhookRequest
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	key, _ := r.Context().Value(apiKeyCtxKey{}).(*db.APIKey)
	if key != nil && len(key.AllowedDirs) > 0 {
		checkPath := func(p string) bool {
			trimmed := strings.TrimSpace(p)
			if trimmed == "" {
				return true
			}
			return isPathAllowedByDirs(trimmed, key.AllowedDirs)
		}
		if !checkPath(req.Path) || !checkPath(req.DirectoryPath) {
			writeError(w, http.StatusForbidden, "目标路径不在 API Key 允许目录范围内")
			return
		}
		for _, item := range req.Items {
			if !checkPath(item.Path) {
				writeError(w, http.StatusForbidden, "批量文件包含不在 API Key 允许目录范围内的路径")
				return
			}
		}
	}

	res, err := s.engine.TriggerStrmWebhook(r.Context(), req)
	if err != nil {
		if errors.Is(err, engine.ErrMaintenanceBusy) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, engine.ErrNotConfigured) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}
