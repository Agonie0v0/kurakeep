package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/metatube"
	"github.com/Agonie0v0/kurakeep/internal/notify"
	"github.com/Agonie0v0/kurakeep/internal/tpdb"
)

const diagnosticsTimeout = 8 * time.Second

type diagnosticsCacheEntry struct {
	fingerprint string
	resp        diagnosticsResponse
	expiresAt   int64
}

type diagnosticsFlight struct {
	fingerprint string
	done        chan struct{}
	resp        diagnosticsResponse
}

type diagStorage struct {
	OK        bool   `json:"ok"`
	Backend   string `json:"backend"`
	LatencyMs int64  `json:"latency_ms"`
	Message   string `json:"message"`
}

type diagMetaTubeService struct {
	OK             bool   `json:"ok"`
	ProvidersCount int    `json:"providers_count"`
	LatencyMs      int64  `json:"latency_ms"`
	Message        string `json:"message"`
}

type diagMetaTubeScrape struct {
	OK        bool   `json:"ok"`
	Provider  string `json:"provider"`
	LatencyMs int64  `json:"latency_ms"`
	Message   string `json:"message"`
}

type diagFFmpeg struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

type diagAI struct {
	Enabled    bool   `json:"enabled"`
	Configured bool   `json:"configured"`
	Model      string `json:"model"`
	Message    string `json:"message"`
}

type diagScheduler struct {
	Enabled   bool  `json:"enabled"`
	NextRunAt int64 `json:"next_run_at"` // unix seconds, 0 when none
	LastRunAt int64 `json:"last_run_at"` // unix seconds, 0 when none
}

type diagNotify struct {
	Enabled    bool     `json:"enabled"`
	Configured bool     `json:"configured"`
	Channels   []string `json:"channels"`
	Message    string   `json:"message"`
}

type diagEmby struct {
	Enabled    bool   `json:"enabled"`
	Configured bool   `json:"configured"`
	OK         bool   `json:"ok"`
	Message    string `json:"message"`
}

type diagTPDB struct {
	Enabled    bool   `json:"enabled"`
	Configured bool   `json:"configured"`
	OK         bool   `json:"ok"`
	LatencyMs  int64  `json:"latency_ms"`
	Message    string `json:"message"`
}

type diagnosticsResponse struct {
	CheckedAt       int64               `json:"checked_at"`
	Cached          bool                `json:"cached"`
	Stale           bool                `json:"stale"`
	CacheTTLSec     int                 `json:"cache_ttl_sec"`
	ExpiresAt       int64               `json:"expires_at"`
	Storage         diagStorage         `json:"storage"`
	MetaTubeService diagMetaTubeService `json:"metatube_service"`
	MetaTubeScrape  diagMetaTubeScrape  `json:"metatube_scrape"`
	TPDB            *diagTPDB           `json:"tpdb,omitempty"`
	FFmpeg          diagFFmpeg          `json:"ffmpeg"`
	AI              diagAI              `json:"ai"`
	Scheduler       diagScheduler       `json:"scheduler"`
	Notify          *diagNotify         `json:"notify,omitempty"`
	Emby            *diagEmby           `json:"emby,omitempty"`
}

func cloneDiagnosticsResponse(in diagnosticsResponse) diagnosticsResponse {
	out := in
	if in.TPDB != nil {
		t := *in.TPDB
		out.TPDB = &t
	}
	if in.Notify != nil {
		n := *in.Notify
		if in.Notify.Channels != nil {
			n.Channels = slices.Clone(in.Notify.Channels)
		}
		out.Notify = &n
	}
	if in.Emby != nil {
		e := *in.Emby
		out.Emby = &e
	}
	return out
}

func diagnosticsTTLSec(cfg config.AppConfig) int {
	mins := cfg.Engine.DiagnosticsCacheMin
	if mins < 0 {
		mins = 30
	} else if mins > 1440 {
		mins = 1440
	}
	return mins * 60
}

func diagnosticsConfigFingerprint(cfg config.AppConfig) string {
	h := sha256.New()
	write := func(k, v string) {
		_, _ = h.Write([]byte(k))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strings.TrimSpace(v)))
		_, _ = h.Write([]byte{0})
	}
	writeBool := func(k string, b bool) {
		write(k, strconv.FormatBool(b))
	}
	writeInt := func(k string, n int) {
		write(k, strconv.Itoa(n))
	}

	write("storage", storageConfigFingerprint(cfg))

	writeBool("mt_en", cfg.MetaTube.Enabled)
	write("mt_url", cfg.MetaTube.BaseURL)
	write("mt_tok", cfg.MetaTube.Token)
	writeInt("mt_to", cfg.MetaTube.TimeoutSec)
	writeBool("mt_tr", cfg.MetaTube.TranslateTitle)
	write("mt_tt", cfg.MetaTube.TranslateTarget)
	write("mt_prio", strings.Join(cfg.MetaTube.ProviderPriority, ","))
	write("mt_fail", cfg.MetaTube.OnScrapeFail)

	writeBool("tpdb_en", cfg.TPDB.Enabled)
	write("tpdb_url", cfg.TPDB.BaseURL)
	write("tpdb_key", cfg.TPDB.APIKey)
	writeInt("tpdb_to", cfg.TPDB.TimeoutSec)

	writeBool("emby_en", cfg.Emby.Enabled)
	write("emby_url", cfg.Emby.BaseURL)
	write("emby_key", cfg.Emby.APIKey)

	writeBool("ai_en", cfg.Ai.Enabled)
	write("ai_url", cfg.Ai.BaseURL)
	write("ai_key", cfg.Ai.APIKey)
	write("ai_model", cfg.Ai.Model)
	writeBool("ai_jav", cfg.Ai.AssistJavNumber)

	writeBool("nf_en", cfg.Notify.Enabled)
	writeBool("nf_ok", cfg.Notify.NotifyOnSuccess)
	writeBool("nf_err", cfg.Notify.NotifyOnError)
	writeBool("nf_empty", cfg.Notify.SkipEmptyRun)
	writeBool("nf_dry", cfg.Notify.SkipDryRun)
	write("nf_proxy", cfg.Notify.ProxyURL)
	writeBool("nf_tg_en", cfg.Notify.TelegramEnabled)
	write("nf_tg_tok", cfg.Notify.TelegramBotToken)
	write("nf_tg_chat", cfg.Notify.TelegramChatID)
	write("nf_tg_url", cfg.Notify.TelegramBaseURL)
	writeBool("nf_bk_en", cfg.Notify.BarkEnabled)
	write("nf_bk_url", cfg.Notify.BarkURL)
	write("nf_bk_key", cfg.Notify.BarkKey)
	writeBool("nf_wh_en", cfg.Notify.WebhookEnabled)
	write("nf_wh_url", cfg.Notify.WebhookURL)
	write("nf_wh_sec", cfg.Notify.WebhookSecret)

	writeBool("eng_sched", cfg.Engine.SchedulerEnabled)
	writeInt("eng_poll", cfg.Engine.PollSeconds)
	writeBool("eng_dry", cfg.Engine.DryRun)
	writeInt("eng_diag_ttl", cfg.Engine.DiagnosticsCacheMin)

	return hex.EncodeToString(h.Sum(nil))
}

func (s *Server) invalidateDiagnosticsCache() {
	s.diagMu.Lock()
	s.diagEpoch++
	s.diagCache = nil
	s.dashProbeCache = nil
	s.diagMu.Unlock()
}

func (s *Server) populateStaticDiagnostics(cfg config.AppConfig, res *diagnosticsResponse) {
	if svc := s.engine.CoverService(); svc != nil && svc.FFmpegAvailable() {
		res.FFmpeg.OK = true
		res.FFmpeg.Message = "FFmpeg 可用"
	} else {
		res.FFmpeg.OK = false
		res.FFmpeg.Message = "FFmpeg 不可用"
	}

	res.Notify = checkDiagNotify(cfg)

	aiConfigured := strings.TrimSpace(cfg.Ai.BaseURL) != "" && strings.TrimSpace(cfg.Ai.APIKey) != "" && strings.TrimSpace(cfg.Ai.Model) != ""
	res.AI = diagAI{
		Enabled:    cfg.Ai.Enabled,
		Configured: aiConfigured,
		Model:      cfg.Ai.Model,
	}
	switch {
	case !cfg.Ai.Enabled:
		res.AI.Message = "AI 辅助未启用"
	case !aiConfigured:
		res.AI.Message = "AI 已启用，但 Base URL / API Key / 模型 未配置完整"
	default:
		res.AI.Message = "AI 已启用并完成配置"
	}

	st := s.engine.Status()
	res.Scheduler = diagScheduler{Enabled: st.SchedulerEnabled}
	if st.NextRunAt != nil {
		res.Scheduler.NextRunAt = *st.NextRunAt
	}
	if st.LastRunAt != nil {
		res.Scheduler.LastRunAt = *st.LastRunAt
	}
}

func (s *Server) buildOfflineDiagnosticsSkeleton(cfg config.AppConfig, ttlSec int) diagnosticsResponse {
	backend := normalizedBackend(cfg)
	mtReady := cfg.MetaTube.Enabled && strings.TrimSpace(cfg.MetaTube.BaseURL) != ""
	embyConfigured := cfg.Emby.Enabled && strings.TrimSpace(cfg.Emby.BaseURL) != "" && strings.TrimSpace(cfg.Emby.APIKey) != ""
	tpdbConfigured := cfg.TPDB.Enabled && strings.TrimSpace(cfg.TPDB.APIKey) != ""

	storageMsg := "尚未检测"
	if !hasStorageCreds(cfg) {
		storageMsg = "未配置云盘存储"
	}
	mtMsg := "MetaTube 未启用"
	if mtReady {
		mtMsg = "尚未检测"
	}
	embyMsg := "Emby 联动未启用"
	if cfg.Emby.Enabled {
		if embyConfigured {
			embyMsg = "尚未检测"
		} else {
			embyMsg = "Emby 已启用，但地址或 API Key 未配置完整"
		}
	}
	tpdbMsg := "TPDB 未启用"
	if cfg.TPDB.Enabled {
		if tpdbConfigured {
			tpdbMsg = "尚未检测"
		} else {
			tpdbMsg = "TPDB 已启用，但尚未配置 API Key"
		}
	}

	res := diagnosticsResponse{
		CheckedAt:   0,
		Cached:      false,
		Stale:       true,
		CacheTTLSec: ttlSec,
		ExpiresAt:   0,
		Storage:     diagStorage{Backend: backend, Message: storageMsg},
		MetaTubeService: diagMetaTubeService{
			Message: mtMsg,
		},
		MetaTubeScrape: diagMetaTubeScrape{
			Message: mtMsg,
		},
		TPDB: &diagTPDB{
			Enabled:    cfg.TPDB.Enabled,
			Configured: tpdbConfigured,
			Message:    tpdbMsg,
		},
		Emby: &diagEmby{
			Enabled:    cfg.Emby.Enabled,
			Configured: embyConfigured,
			Message:    embyMsg,
		},
	}
	s.populateStaticDiagnostics(cfg, &res)
	return res
}

// handleGetDiagnostics handles GET /api/diagnostics without issuing any external or storage network calls.
func (s *Server) handleGetDiagnostics(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	ttlSec := diagnosticsTTLSec(cfg)
	fp := diagnosticsConfigFingerprint(cfg)
	nowUnix := time.Now().Unix()

	s.diagMu.Lock()
	if s.diagCache != nil && s.diagCache.fingerprint == fp {
		res := cloneDiagnosticsResponse(s.diagCache.resp)
		expiresAt := s.diagCache.expiresAt
		s.diagMu.Unlock()

		res.Cached = true
		res.CacheTTLSec = ttlSec
		res.ExpiresAt = expiresAt
		res.Stale = ttlSec <= 0 || nowUnix >= expiresAt
		writeJSON(w, http.StatusOK, res)
		return
	}
	s.diagMu.Unlock()

	writeJSON(w, http.StatusOK, s.buildOfflineDiagnosticsSkeleton(cfg, ttlSec))
}

func (s *Server) handleDiagnosticsCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Force *bool `json:"force"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	force := parseQueryBool(r.URL.Query().Get("force"))
	if req.Force != nil && *req.Force {
		force = true
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	ttlSec := diagnosticsTTLSec(cfg)
	fp := diagnosticsConfigFingerprint(cfg)
	nowUnix := time.Now().Unix()

	if !force {
		s.diagMu.Lock()
		if ttlSec > 0 && s.diagCache != nil && s.diagCache.fingerprint == fp && nowUnix < s.diagCache.expiresAt {
			res := cloneDiagnosticsResponse(s.diagCache.resp)
			expiresAt := s.diagCache.expiresAt
			s.diagMu.Unlock()

			res.Cached = true
			res.Stale = false
			res.CacheTTLSec = ttlSec
			res.ExpiresAt = expiresAt
			writeJSON(w, http.StatusOK, res)
			return
		}
		if s.diagFlight != nil && s.diagFlight.fingerprint == fp {
			flight := s.diagFlight
			s.diagMu.Unlock()
			select {
			case <-flight.done:
				writeJSON(w, http.StatusOK, cloneDiagnosticsResponse(flight.resp))
			case <-r.Context().Done():
				writeError(w, http.StatusGatewayTimeout, "诊断检测超时或已取消")
			}
			return
		}

		startEpoch := s.diagEpoch
		flight := &diagnosticsFlight{
			fingerprint: fp,
			done:        make(chan struct{}),
		}
		s.diagFlight = flight
		s.diagMu.Unlock()

		res := s.executeAndStoreDiagnostics(cfg, fp, ttlSec, startEpoch)
		flight.resp = cloneDiagnosticsResponse(res)

		s.diagMu.Lock()
		if s.diagFlight == flight {
			s.diagFlight = nil
		}
		close(flight.done)
		s.diagMu.Unlock()

		writeJSON(w, http.StatusOK, res)
		return
	}

	s.diagMu.Lock()
	startEpoch := s.diagEpoch
	s.diagMu.Unlock()

	res := s.executeAndStoreDiagnostics(cfg, fp, ttlSec, startEpoch)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) executeAndStoreDiagnostics(cfg config.AppConfig, fp string, ttlSec int, startEpoch uint64) diagnosticsResponse {
	ctx, cancel := context.WithTimeout(context.Background(), diagnosticsTimeout)
	defer cancel()

	res := s.runLiveDiagnostics(ctx, cfg)
	checkedAt := time.Now().Unix()
	expiresAt := checkedAt
	if ttlSec > 0 {
		expiresAt = checkedAt + int64(ttlSec)
	}
	res.CheckedAt = checkedAt
	res.Cached = false
	res.Stale = false
	res.CacheTTLSec = ttlSec
	res.ExpiresAt = expiresAt

	s.diagMu.Lock()
	if s.diagEpoch == startEpoch {
		s.diagCache = &diagnosticsCacheEntry{
			fingerprint: fp,
			resp:        cloneDiagnosticsResponse(res),
			expiresAt:   expiresAt,
		}
		s.dashProbeCache = nil
	}
	s.diagMu.Unlock()

	return res
}

func (s *Server) runLiveDiagnostics(ctx context.Context, cfg config.AppConfig) diagnosticsResponse {
	backend := normalizedBackend(cfg)
	mtReady := cfg.MetaTube.Enabled && strings.TrimSpace(cfg.MetaTube.BaseURL) != ""

	res := diagnosticsResponse{
		CheckedAt: time.Now().Unix(),
		Storage:   diagStorage{Backend: backend, Message: "未配置云盘存储"},
		MetaTubeService: diagMetaTubeService{
			Message: "MetaTube 未启用",
		},
		MetaTubeScrape: diagMetaTubeScrape{Message: "MetaTube 未启用"},
		FFmpeg:         diagFFmpeg{Message: "FFmpeg 不可用"},
		AI:             diagAI{Enabled: cfg.Ai.Enabled, Model: cfg.Ai.Model},
	}

	var wg sync.WaitGroup
	run := func(failMsg func(string), fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if rec := recover(); rec != nil {
					failMsg(fmt.Sprintf("检测异常: %v", rec))
				}
			}()
			fn()
		}()
	}

	run(func(m string) { res.Storage.OK, res.Storage.Message = false, m }, func() {
		if !hasStorageCreds(cfg) {
			return
		}
		start := time.Now()
		client, cErr := s.engine.NewStorageClient(cfg)
		if cErr != nil {
			res.Storage.LatencyMs = time.Since(start).Milliseconds()
			res.Storage.Message = cErr.Error()
			return
		}
		defer func() {
			if closer, ok := client.(interface{ Close() error }); ok {
				_ = closer.Close()
			}
		}()
		res.Storage.Backend = client.BackendName()
		tErr := client.TestConnection(ctx)
		res.Storage.LatencyMs = time.Since(start).Milliseconds()
		if tErr != nil {
			res.Storage.Message = tErr.Error()
			return
		}
		res.Storage.OK = true
		res.Storage.Message = fmt.Sprintf("%s 后端连接正常", strings.ToUpper(res.Storage.Backend))
	})

	if mtReady {
		mt := metatube.NewClientFromConfig(cfg.MetaTube)
		run(func(m string) { res.MetaTubeService.OK, res.MetaTubeService.Message = false, m }, func() {
			start := time.Now()
			info, tErr := mt.TestConnection(ctx)
			res.MetaTubeService.LatencyMs = time.Since(start).Milliseconds()
			if tErr != nil {
				res.MetaTubeService.Message = tErr.Error()
				return
			}
			res.MetaTubeService.OK = true
			res.MetaTubeService.ProvidersCount = len(info.MovieProviders)
			res.MetaTubeService.Message = fmt.Sprintf("服务在线（影片源 %d 个）", len(info.MovieProviders))
		})
		run(func(m string) { res.MetaTubeScrape.OK, res.MetaTubeScrape.Message = false, m }, func() {
			prov, title, latency, pErr := mt.ProbeLiveScrape(ctx, cfg.MetaTube, "SSIS-001")
			res.MetaTubeScrape.LatencyMs = latency
			res.MetaTubeScrape.Provider = prov
			if pErr != nil {
				res.MetaTubeScrape.Message = pErr.Error()
				return
			}
			res.MetaTubeScrape.OK = true
			res.MetaTubeScrape.Message = fmt.Sprintf("外网实测刮削 SSIS-001 成功（%s）", title)
		})
	}

	tpdbKey := strings.TrimSpace(cfg.TPDB.APIKey)
	tpdbConfigured := cfg.TPDB.Enabled && tpdbKey != ""
	tpdbDiag := &diagTPDB{
		Enabled:    cfg.TPDB.Enabled,
		Configured: tpdbConfigured,
		Message:    "TPDB 未启用",
	}
	if cfg.TPDB.Enabled && !tpdbConfigured {
		tpdbDiag.Message = "TPDB 已启用，但尚未配置 API Key"
	}
	res.TPDB = tpdbDiag
	if tpdbConfigured {
		run(func(m string) { res.TPDB.OK, res.TPDB.Message = false, m }, func() {
			timeoutSec := cfg.TPDB.TimeoutSec
			if timeoutSec <= 0 {
				timeoutSec = 15
			}
			cli := tpdb.NewClient(cfg.TPDB.BaseURL, tpdbKey, time.Duration(timeoutSec)*time.Second)
			start := time.Now()
			tr, tErr := cli.TestConnection(ctx)
			res.TPDB.LatencyMs = time.Since(start).Milliseconds()
			if tErr != nil {
				msg := tErr.Error()
				if tr != nil && strings.TrimSpace(tr.Message) != "" {
					msg = tr.Message
				}
				res.TPDB.OK = false
				res.TPDB.Message = msg
				return
			}
			res.TPDB.OK = true
			if tr != nil && strings.TrimSpace(tr.Message) != "" {
				res.TPDB.Message = tr.Message
			} else {
				res.TPDB.Message = "TPDB 连接正常"
			}
		})
	}

	embyConfigured := cfg.Emby.Enabled && strings.TrimSpace(cfg.Emby.BaseURL) != "" && strings.TrimSpace(cfg.Emby.APIKey) != ""
	embyDiag := &diagEmby{
		Enabled:    cfg.Emby.Enabled,
		Configured: embyConfigured,
		Message:    "Emby 联动未启用",
	}
	if cfg.Emby.Enabled && !embyConfigured {
		embyDiag.Message = "Emby 已启用，但地址或 API Key 未配置完整"
	}
	res.Emby = embyDiag
	if embyConfigured {
		run(func(m string) { res.Emby.OK, res.Emby.Message = false, m }, func() {
			ok, _, _, msg := s.engine.TestEmby(ctx)
			res.Emby.OK = ok
			res.Emby.Message = msg
		})
	}

	wg.Wait()

	s.populateStaticDiagnostics(cfg, &res)
	return res
}

func checkDiagNotify(cfg config.AppConfig) *diagNotify {
	notifier := notify.New(notify.Options{
		Enabled:          cfg.Notify.Enabled,
		NotifyOnSuccess:  cfg.Notify.NotifyOnSuccess,
		NotifyOnError:    cfg.Notify.NotifyOnError,
		SkipEmptyRun:     cfg.Notify.SkipEmptyRun,
		SkipDryRun:       cfg.Notify.SkipDryRun,
		ProxyURL:         cfg.Notify.ProxyURL,
		TelegramEnabled:  cfg.Notify.TelegramEnabled,
		TelegramBotToken: cfg.Notify.TelegramBotToken,
		TelegramChatID:   cfg.Notify.TelegramChatID,
		TelegramBaseURL:  cfg.Notify.TelegramBaseURL,
		BarkEnabled:      cfg.Notify.BarkEnabled,
		BarkURL:          cfg.Notify.BarkURL,
		BarkKey:          cfg.Notify.BarkKey,
		WebhookEnabled:   cfg.Notify.WebhookEnabled,
		WebhookURL:       cfg.Notify.WebhookURL,
		WebhookSecret:    cfg.Notify.WebhookSecret,
	})
	channels := notifier.ConfiguredChannels()
	if channels == nil {
		channels = []string{}
	}
	d := &diagNotify{
		Enabled:    cfg.Notify.Enabled,
		Configured: len(channels) > 0,
		Channels:   channels,
	}
	switch {
	case !cfg.Notify.Enabled:
		d.Message = "消息推送未启用"
	case len(channels) == 0:
		d.Message = "消息推送已启用，但未配置有效推送通道"
	default:
		d.Message = fmt.Sprintf("已配置 %d 个通道 (%s)", len(channels), strings.Join(channels, ", "))
	}
	return d
}
