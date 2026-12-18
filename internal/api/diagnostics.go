package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/notify"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/strm"
	"github.com/Agonie0v0/kurakeep/internal/tpdb"
)

const diagnosticsTimeout = 8 * time.Second

type diagnosticsCacheEntry struct {
	fingerprint  string
	probeScraper bool
	resp         diagnosticsResponse
	expiresAt    int64
}

type diagnosticsFlight struct {
	fingerprint  string
	probeScraper bool
	done         chan struct{}
	resp         diagnosticsResponse
}

type diagStorage struct {
	OK        bool   `json:"ok"`
	Backend   string `json:"backend"`
	LatencyMs int64  `json:"latency_ms"`
	Message   string `json:"message"`
}

type diagScraper struct {
	Enabled        bool     `json:"enabled"`
	OK             bool     `json:"ok"`
	ProvidersCount int      `json:"providers_count"`
	EnabledSources []string `json:"enabled_sources"`
	CustomPlugins  int      `json:"custom_plugins"`
	LatencyMs      int64    `json:"latency_ms"`
	Message        string   `json:"message"`
}

type diagTranslator struct {
	Enabled    bool   `json:"enabled"`
	Configured bool   `json:"configured"`
	Provider   string `json:"provider"`
	TargetLang string `json:"target_lang"`
	Message    string `json:"message"`
}

type diagOpenAPI struct {
	Enabled             bool `json:"enabled"`
	AllowOrganizeSubmit bool `json:"allow_organize_submit"`
	ActiveKeys          int  `json:"active_keys"`
	WebhookConfigured   bool `json:"webhook_configured"`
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

type diagStrm struct {
	Enabled    bool   `json:"enabled"`
	OK         bool   `json:"ok"`
	Status     string `json:"status"`
	OutputRoot string `json:"output_root"`
	Writable   bool   `json:"writable"`
	Message    string `json:"message"`
}

type diagnosticsResponse struct {
	CheckedAt        int64                        `json:"checked_at"`
	Cached           bool                         `json:"cached"`
	Stale            bool                         `json:"stale"`
	CacheTTLSec      int                          `json:"cache_ttl_sec"`
	ExpiresAt        int64                        `json:"expires_at"`
	Storage          diagStorage                  `json:"storage"`
	Scraper          diagScraper                  `json:"scraper"`
	ScraperProviders []scraper.ProviderTestResult `json:"scraper_providers"`
	Translator       diagTranslator               `json:"translator"`
	OpenAPI          diagOpenAPI                  `json:"openapi"`
	TPDB             *diagTPDB                    `json:"tpdb,omitempty"`
	FFmpeg           diagFFmpeg                   `json:"ffmpeg"`
	AI               diagAI                       `json:"ai"`
	Scheduler        diagScheduler                `json:"scheduler"`
	Notify           *diagNotify                  `json:"notify,omitempty"`
	Emby             *diagEmby                    `json:"emby,omitempty"`
	Strm             *diagStrm                    `json:"strm,omitempty"`
}

func cloneDiagnosticsResponse(in diagnosticsResponse) diagnosticsResponse {
	out := in
	if in.Scraper.EnabledSources != nil {
		out.Scraper.EnabledSources = slices.Clone(in.Scraper.EnabledSources)
	}
	if in.ScraperProviders != nil {
		out.ScraperProviders = slices.Clone(in.ScraperProviders)
	}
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
	if in.Strm != nil {
		st := *in.Strm
		out.Strm = &st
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

	writeBool("scr_en", cfg.Scraper.Enabled)
	writeInt("scr_to", cfg.Scraper.TimeoutSec)
	write("scr_proxy", cfg.Scraper.ProxyURL)
	write("scr_ua", cfg.Scraper.UserAgent)
	write("scr_fail", cfg.Scraper.OnScrapeFail)
	write("scr_prio", strings.Join(cfg.Scraper.ProviderPriority, ","))
	provIDs := make([]string, 0, len(cfg.Scraper.Providers))
	for k := range cfg.Scraper.Providers {
		provIDs = append(provIDs, k)
	}
	sort.Strings(provIDs)
	for _, id := range provIDs {
		p := cfg.Scraper.Providers[id]
		write("scr_p_"+id, fmt.Sprintf("%v|%s|%s|%s|%s|%d", p.Enabled, p.BaseURL, p.APIKey, p.Token, p.Cookie, p.TimeoutSec))
	}
	for _, pl := range cfg.Scraper.CustomPlugins {
		write("scr_pl_"+pl.ID, fmt.Sprintf("%v|%s|%s", pl.Enabled, pl.Kind, pl.URLTemplate))
	}

	writeBool("tr_en", cfg.Translator.Enabled)
	write("tr_prov", cfg.Translator.Provider)
	write("tr_url", cfg.Translator.BaseURL)
	write("tr_key", cfg.Translator.APIKey)
	write("tr_model", cfg.Translator.Model)
	write("tr_lang", cfg.Translator.TargetLang)
	writeBool("tr_title", cfg.Translator.TranslateTitle)
	writeBool("tr_sum", cfg.Translator.TranslateSummary)

	writeBool("oa_en", cfg.OpenAPI.Enabled)
	writeInt("oa_rpm", cfg.OpenAPI.DefaultRateLimitRPM)
	writeBool("oa_org", cfg.OpenAPI.AllowOrganizeSubmit)
	write("oa_wh", cfg.OpenAPI.WebhookURL)
	write("oa_sec", cfg.OpenAPI.WebhookSecret)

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

	writeBool("strm_en", cfg.Strm.Enabled)
	write("strm_root", cfg.EffectiveStrmOutputRoot())
	write("strm_mount", cfg.Cover.LocalMountPrefix)
	write("strm_mode", cfg.Strm.ContentMode)
	write("strm_play", cfg.Strm.PlaybackMode)

	return hex.EncodeToString(h.Sum(nil))
}

func (s *Server) invalidateDiagnosticsCache() {
	s.diagMu.Lock()
	s.diagEpoch++
	s.diagCache = nil
	s.dashProbeCache = nil
	s.diagMu.Unlock()
}

func enabledScraperSources(cfg config.AppConfig) ([]string, int) {
	provs := cfg.Scraper.Providers
	if len(provs) == 0 {
		provs = config.DefaultBuiltinProviders()
	}
	seen := make(map[string]bool)
	out := make([]string, 0, len(provs))
	for _, id := range cfg.Scraper.ProviderPriority {
		up := strings.ToUpper(strings.TrimSpace(id))
		if p, ok := provs[up]; ok && p.Enabled && !seen[up] {
			seen[up] = true
			out = append(out, up)
		}
	}
	var rest []string
	for id, p := range provs {
		up := strings.ToUpper(strings.TrimSpace(id))
		if p.Enabled && !seen[up] {
			seen[up] = true
			rest = append(rest, up)
		}
	}
	sort.Strings(rest)
	out = append(out, rest...)
	pluginsCount := 0
	for _, pl := range cfg.Scraper.CustomPlugins {
		if pl.Enabled {
			pluginsCount++
			up := strings.ToUpper(strings.TrimSpace(pl.ID))
			if up != "" && !seen[up] {
				seen[up] = true
				out = append(out, up)
			}
		}
	}
	return out, pluginsCount
}

func checkDiagTranslator(cfg config.AppConfig) diagTranslator {
	t := cfg.Translator
	configured := t.Enabled
	switch strings.ToLower(strings.TrimSpace(t.Provider)) {
	case config.TranslatorOpenAI, config.TranslatorCustom:
		configured = configured && strings.TrimSpace(t.BaseURL) != "" && strings.TrimSpace(t.APIKey) != ""
	case config.TranslatorDeepL:
		configured = configured && strings.TrimSpace(t.APIKey) != ""
	case config.TranslatorDeepLX:
		configured = configured && strings.TrimSpace(t.BaseURL) != ""
	}
	msg := "翻译器未启用"
	if t.Enabled {
		if configured {
			msg = fmt.Sprintf("翻译器已就绪（%s -> %s）", t.Provider, t.TargetLang)
		} else {
			msg = fmt.Sprintf("翻译器已启用 (%s)，但地址或 API Key 未配置完整", t.Provider)
		}
	}
	return diagTranslator{
		Enabled:    t.Enabled,
		Configured: configured,
		Provider:   t.Provider,
		TargetLang: t.TargetLang,
		Message:    msg,
	}
}

func (s *Server) checkDiagOpenAPI(ctx context.Context, cfg config.AppConfig) diagOpenAPI {
	active := 0
	if keys, err := s.db.ListAPIKeys(ctx); err == nil {
		now := time.Now().Unix()
		for _, k := range keys {
			if k.Enabled && k.RevokedAt == 0 && (k.ExpiresAt == 0 || k.ExpiresAt > now) {
				active++
			}
		}
	}
	return diagOpenAPI{
		Enabled:             cfg.OpenAPI.Enabled,
		AllowOrganizeSubmit: cfg.OpenAPI.AllowOrganizeSubmit,
		ActiveKeys:          active,
		WebhookConfigured:   strings.TrimSpace(cfg.OpenAPI.WebhookURL) != "",
	}
}

func (s *Server) populateStaticDiagnostics(ctx context.Context, cfg config.AppConfig, res *diagnosticsResponse) {
	if svc := s.engine.CoverService(); svc != nil && svc.FFmpegAvailable() {
		res.FFmpeg.OK = true
		res.FFmpeg.Message = "FFmpeg 可用"
	} else {
		res.FFmpeg.OK = false
		res.FFmpeg.Message = "FFmpeg 不可用"
	}

	res.Notify = checkDiagNotify(cfg)
	res.Translator = checkDiagTranslator(cfg)
	res.OpenAPI = s.checkDiagOpenAPI(ctx, cfg)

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
	res.Strm = checkDiagStrm(cfg)
}

func checkDiagStrm(cfg config.AppConfig) *diagStrm {
	if !cfg.Strm.Enabled {
		return nil
	}
	d := &diagStrm{
		Enabled:    true,
		OutputRoot: strings.TrimSpace(cfg.EffectiveStrmOutputRoot()),
	}
	root, err := strm.ResolveOutputRoot(cfg)
	if err != nil {
		d.OK = false
		d.Status = "error"
		d.Message = err.Error()
		return d
	}
	d.OutputRoot = root
	writable, errMsg := probeDirectoryWritable(root)
	d.Writable = writable
	if !writable {
		d.OK = false
		d.Status = "error"
		d.Message = errMsg
		return d
	}
	d.OK = true
	d.Status = "ok"
	d.Message = "STRM 输出目录存在且可写"
	return d
}

func probeDirectoryWritable(dir string) (bool, string) {
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return false, "STRM 输出目录不存在: " + dir
		}
		return false, "访问 STRM 输出目录失败: " + err.Error()
	}
	if !info.IsDir() {
		return false, "STRM 输出路径不是目录: " + dir
	}
	f, err := os.CreateTemp(dir, ".kurakeep_write_probe_*")
	if err != nil {
		return false, "STRM 输出目录不可写: " + err.Error()
	}
	probeName := f.Name()
	_ = f.Close()
	_ = os.Remove(probeName)
	return true, ""
}

func (s *Server) buildOfflineDiagnosticsSkeleton(ctx context.Context, cfg config.AppConfig, ttlSec int) diagnosticsResponse {
	backend := normalizedBackend(cfg)
	enabledSources, pluginsCount := enabledScraperSources(cfg)
	embyConfigured := cfg.Emby.Enabled && strings.TrimSpace(cfg.Emby.BaseURL) != "" && strings.TrimSpace(cfg.Emby.APIKey) != ""
	tpdbConfigured := cfg.TPDB.Enabled && strings.TrimSpace(cfg.TPDB.APIKey) != ""

	storageMsg := "尚未检测"
	if !hasStorageCreds(cfg) {
		storageMsg = "未配置云盘存储"
	}
	scraperMsg := "内置刮削引擎未启用"
	if cfg.Scraper.Enabled {
		scraperMsg = fmt.Sprintf("内置刮削引擎已启用（%d 个数据源就绪，尚未实测）", len(enabledSources))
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
		Scraper: diagScraper{
			Enabled:        cfg.Scraper.Enabled,
			OK:             false,
			ProvidersCount: len(enabledSources),
			EnabledSources: enabledSources,
			CustomPlugins:  pluginsCount,
			Message:        scraperMsg,
		},
		ScraperProviders: []scraper.ProviderTestResult{},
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
	s.populateStaticDiagnostics(ctx, cfg, &res)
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

	writeJSON(w, http.StatusOK, s.buildOfflineDiagnosticsSkeleton(r.Context(), cfg, ttlSec))
}

func (s *Server) handleDiagnosticsCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Force        *bool `json:"force"`
		ProbeScraper *bool `json:"probe_scraper"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	force := parseQueryBool(r.URL.Query().Get("force"))
	if req.Force != nil && *req.Force {
		force = true
	}
	probeScraper := parseQueryBool(r.URL.Query().Get("probe_scraper"))
	if req.ProbeScraper != nil && *req.ProbeScraper {
		probeScraper = true
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	ttlSec := diagnosticsTTLSec(cfg)
	fp := diagnosticsConfigFingerprint(cfg)
	flightKey := fp + "|" + strconv.FormatBool(probeScraper)
	nowUnix := time.Now().Unix()

	s.diagMu.Lock()
	if !force && ttlSec > 0 && s.diagCache != nil && s.diagCache.fingerprint == fp && nowUnix < s.diagCache.expiresAt && (!probeScraper || s.diagCache.probeScraper) {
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
	// Force bypasses a previous result, but joins an identical check (including probeScraper) in progress.
	if flight := s.diagFlights[flightKey]; flight != nil {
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
		fingerprint:  fp,
		probeScraper: probeScraper,
		done:         make(chan struct{}),
	}
	if s.diagFlights == nil {
		s.diagFlights = make(map[string]*diagnosticsFlight)
	}
	s.diagFlights[flightKey] = flight
	s.diagMu.Unlock()

	go func() {
		defer func() {
			s.diagMu.Lock()
			if cur, ok := s.diagFlights[flightKey]; ok && cur == flight {
				delete(s.diagFlights, flightKey)
			}
			close(flight.done)
			s.diagMu.Unlock()
		}()
		res := s.executeAndStoreDiagnostics(cfg, fp, ttlSec, startEpoch, probeScraper)
		flight.resp = cloneDiagnosticsResponse(res)
	}()

	select {
	case <-flight.done:
		writeJSON(w, http.StatusOK, cloneDiagnosticsResponse(flight.resp))
	case <-r.Context().Done():
		writeError(w, http.StatusGatewayTimeout, "诊断检测超时或已取消")
	}
}

func (s *Server) executeAndStoreDiagnostics(cfg config.AppConfig, fp string, ttlSec int, startEpoch uint64, probeScraper bool) diagnosticsResponse {
	probeCtx, cancel := context.WithTimeout(context.WithoutCancel(context.Background()), diagnosticsTimeout)
	stopWatch := func() bool { return false }
	if s.shutdownCtx != nil {
		stopWatch = context.AfterFunc(s.shutdownCtx, cancel)
	}
	defer stopWatch()
	defer cancel()

	res := s.runLiveDiagnostics(probeCtx, cfg, probeScraper)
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

	shutdownCanceled := s.shutdownCtx != nil && s.shutdownCtx.Err() != nil
	s.diagMu.Lock()
	if s.diagEpoch == startEpoch && !shutdownCanceled {
		s.diagCache = &diagnosticsCacheEntry{
			fingerprint:  fp,
			probeScraper: probeScraper,
			resp:         cloneDiagnosticsResponse(res),
			expiresAt:    expiresAt,
		}
		s.dashProbeCache = nil
	}
	s.diagMu.Unlock()

	return res
}

func selectProvidersToDiagProbe(cfg config.AppConfig, enabled []string, probeAll bool, hasCustomFactory bool) []string {
	if probeAll || hasCustomFactory {
		return enabled
	}
	defaults := config.DefaultBuiltinProviders()
	var targets []string
	for _, id := range enabled {
		if id == "LOCAL_NFO" {
			targets = append(targets, id)
			continue
		}
		if p, ok := cfg.Scraper.Providers[id]; ok {
			if def, isBuiltin := defaults[id]; !isBuiltin || (p.BaseURL != "" && p.BaseURL != def.BaseURL) {
				targets = append(targets, id)
			}
		}
	}
	return targets
}

func (s *Server) runLiveDiagnostics(ctx context.Context, cfg config.AppConfig, probeScraper bool) diagnosticsResponse {
	backend := normalizedBackend(cfg)
	enabledSources, pluginsCount := enabledScraperSources(cfg)

	res := diagnosticsResponse{
		CheckedAt: time.Now().Unix(),
		Storage:   diagStorage{Backend: backend, Message: "未配置云盘存储"},
		Scraper: diagScraper{
			Enabled:        cfg.Scraper.Enabled,
			ProvidersCount: len(enabledSources),
			EnabledSources: enabledSources,
			CustomPlugins:  pluginsCount,
			Message:        "内置刮削引擎未启用",
		},
		ScraperProviders: []scraper.ProviderTestResult{},
		FFmpeg:           diagFFmpeg{Message: "FFmpeg 不可用"},
		AI:               diagAI{Enabled: cfg.Ai.Enabled, Model: cfg.Ai.Model},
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

	if cfg.Scraper.Enabled {
		run(func(m string) { res.Scraper.OK, res.Scraper.Message = false, m }, func() {
			start := time.Now()
			eng, err := s.newScraperEngine(cfg)
			res.Scraper.LatencyMs = time.Since(start).Milliseconds()
			if err != nil {
				res.Scraper.OK = false
				res.Scraper.Message = err.Error()
				return
			}
			targets := selectProvidersToDiagProbe(cfg, enabledSources, probeScraper, s.scraperFactory != nil)
			if len(targets) > 0 {
				probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
				defer cancel()
				results := testProvidersBatch(probeCtx, eng, targets, "")
				res.ScraperProviders = results
				res.Scraper.LatencyMs = time.Since(start).Milliseconds()
				passed := 0
				for _, r := range results {
					if r.OK {
						passed++
					}
				}
				res.Scraper.OK = len(enabledSources) > 0 && (passed > 0 || !probeScraper)
				res.Scraper.Message = fmt.Sprintf("内置刮削引擎就绪（%d/%d 已探活通过，共 %d 个启用源）", passed, len(results), len(enabledSources))
				return
			}
			res.Scraper.OK = len(enabledSources) > 0
			if res.Scraper.OK {
				res.Scraper.Message = fmt.Sprintf("内置刮削引擎就绪（%d 个数据源已启用）", len(enabledSources))
			} else {
				res.Scraper.Message = "内置刮削引擎已启用，但未开启任何数据源"
			}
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

	s.populateStaticDiagnostics(ctx, cfg, &res)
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

// handleExportDiagnostics handles GET /api/diagnostics/export and returns a redacted JSON diagnostic bundle.
func (s *Server) handleExportDiagnostics(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	ttlSec := diagnosticsTTLSec(cfg)
	fp := diagnosticsConfigFingerprint(cfg)
	nowUnix := time.Now().Unix()

	var diag diagnosticsResponse
	s.diagMu.Lock()
	if s.diagCache != nil && s.diagCache.fingerprint == fp {
		diag = cloneDiagnosticsResponse(s.diagCache.resp)
		diag.Cached = true
		diag.CacheTTLSec = ttlSec
		diag.ExpiresAt = s.diagCache.expiresAt
		diag.Stale = ttlSec <= 0 || nowUnix >= s.diagCache.expiresAt
	} else {
		diag = s.buildOfflineDiagnosticsSkeleton(ctx, cfg, ttlSec)
	}
	s.diagMu.Unlock()

	logs, _ := s.db.QueryLogs(ctx, 100, "", "")
	runs, _ := s.db.ListRuns(ctx, 20)
	jobs, _ := s.db.ListScrapeJobs(ctx, "", 20)
	redactedCfg := toAPIPublicConfig(cfg)

	bundle := map[string]any{
		"exported_at":   nowUnix,
		"version":       s.updater.VersionStatus(ctx),
		"system_status": s.engine.StatusWithConfig(cfg),
		"diagnostics":   diag,
		"config":        redactedCfg,
		"recent_runs":   runs,
		"recent_jobs":   jobs,
		"recent_logs":   logs,
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="kurakeep-diagnostics.json"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(bundle)
}
