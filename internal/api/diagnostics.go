package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/metatube"
	"github.com/Agonie0v0/kurakeep/internal/notify"
)

const diagnosticsTimeout = 8 * time.Second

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

type diagnosticsResponse struct {
	CheckedAt       int64               `json:"checked_at"`
	Storage         diagStorage         `json:"storage"`
	MetaTubeService diagMetaTubeService `json:"metatube_service"`
	MetaTubeScrape  diagMetaTubeScrape  `json:"metatube_scrape"`
	FFmpeg          diagFFmpeg          `json:"ffmpeg"`
	AI              diagAI              `json:"ai"`
	Scheduler       diagScheduler       `json:"scheduler"`
	Notify          *diagNotify         `json:"notify,omitempty"`
	Emby            *diagEmby           `json:"emby,omitempty"`
}

func (s *Server) handleDiagnosticsCheck(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), diagnosticsTimeout)
	defer cancel()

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

	run(func(m string) { res.FFmpeg.OK, res.FFmpeg.Message = false, m }, func() {
		if svc := s.engine.CoverService(); svc != nil && svc.FFmpegAvailable() {
			res.FFmpeg.OK = true
			res.FFmpeg.Message = "FFmpeg 可用"
		}
	})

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

	notifyRes := checkDiagNotify(cfg)
	res.Notify = notifyRes

	aiConfigured := strings.TrimSpace(cfg.Ai.BaseURL) != "" && strings.TrimSpace(cfg.Ai.APIKey) != "" && strings.TrimSpace(cfg.Ai.Model) != ""
	res.AI.Configured = aiConfigured
	switch {
	case !cfg.Ai.Enabled:
		res.AI.Message = "AI 辅助未启用"
	case !aiConfigured:
		res.AI.Message = "AI 已启用，但 Base URL / API Key / 模型 未配置完整"
	default:
		res.AI.Message = "AI 已启用并完成配置"
	}

	st := s.engine.Status()
	res.Scheduler.Enabled = st.SchedulerEnabled
	if st.NextRunAt != nil {
		res.Scheduler.NextRunAt = *st.NextRunAt
	}
	if st.LastRunAt != nil {
		res.Scheduler.LastRunAt = *st.LastRunAt
	}

	writeJSON(w, http.StatusOK, res)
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
