package api

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/actor"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/emby"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/library"
	"github.com/Agonie0v0/kurakeep/internal/netguard"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/updater"
	"github.com/Agonie0v0/kurakeep/web"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// ServerOption customizes Server construction.
type ServerOption func(*Server)

// WithInitialUsername overrides the initial username fallback used when no DB username exists.
func WithInitialUsername(username string) ServerOption {
	return func(s *Server) {
		s.initialUsername = username
	}
}

// WithInitialPassword overrides the initial password fallback used when no DB hash exists.
func WithInitialPassword(password string) ServerOption {
	return func(s *Server) {
		s.initialPassword = password
	}
}

// WithUpdater overrides the self-update Manager (primarily for tests).
func WithUpdater(mgr *updater.Manager) ServerOption {
	return func(s *Server) {
		if mgr != nil {
			s.updater = mgr
		}
	}
}

// WithLibraryService overrides the media library service.
func WithLibraryService(svc *library.Service) ServerOption {
	return func(s *Server) {
		if svc != nil {
			s.library = svc
		}
	}
}

// WithActorService overrides the actor management service.
func WithActorService(svc *actor.Service) ServerOption {
	return func(s *Server) {
		if svc != nil {
			s.actors = svc
		}
	}
}

// WithScraperFactory overrides how the API layer builds *scraper.Engine (primarily for tests).
func WithScraperFactory(fn func(config.AppConfig) (*scraper.Engine, error)) ServerOption {
	return func(s *Server) {
		if fn != nil {
			s.scraperFactory = fn
		}
	}
}

// WithShutdownContext attaches a parent lifecycle context whose cancellation aborts background API probes.
func WithShutdownContext(ctx context.Context) ServerOption {
	return func(s *Server) {
		if ctx != nil {
			s.shutdownCtx = ctx
		}
	}
}

// WithPlaybackClientFactory overrides how Server creates cached storage clients for /strm/play and test-play (primarily for tests).
func WithPlaybackClientFactory(fn func(config.AppConfig) (storage.Client, error)) ServerOption {
	return func(s *Server) {
		if fn != nil {
			s.playbackFactory = fn
		}
	}
}

type p115QRManager interface {
	Start(ctx context.Context, app string) (*storage.P115QRStartResult, error)
	Poll(ctx context.Context, sessionID string) (*storage.P115QRPollResult, error)
}

func withP115QRService(svc p115QRManager) ServerOption {
	return func(s *Server) {
		if svc != nil {
			s.p115QR = svc
		}
	}
}

// Server exposes the REST/SSE HTTP API and embedded SPA static assets.
type Server struct {
	db              *db.DB
	engine          *engine.Engine
	library         *library.Service
	actors          *actor.Service
	updater         *updater.Manager
	auth            *AuthManager
	router          chi.Router
	initialUsername string
	initialPassword string
	scraperFactory  func(config.AppConfig) (*scraper.Engine, error)
	configMu        sync.Mutex
	appearanceMu    sync.Mutex

	scraperImgMu      sync.Mutex
	scraperImgEpoch    uint64
	scraperImgCache    map[string]*list.Element
	scraperImgLRU      *list.List
	scraperImgBytes    int64
	scraperImgNegCache map[string]scraperImgNegEntry
	scraperImgFlights  map[string]*scraperImgFlight

	diagMu         sync.Mutex
	diagCache      *diagnosticsCacheEntry
	dashProbeCache *dashboardProbeCacheEntry
	diagFlights    map[string]*diagnosticsFlight
	diagEpoch      uint64
	shutdownCtx    context.Context
	shutdownCancel context.CancelFunc

	offlineCacheMu           sync.Mutex
	offlineCache             map[string]offlineListCacheEntry
	offlineFlights           map[string]*offlineListFlight
	offlineEpoch             uint64
	offline115Dirs           map[string]offline115DirCacheEntry
	offline115DirInvalidated bool
	offlineTrackMu           sync.Mutex
	explorerSpaceMu sync.Mutex
	explorerSpace   map[string]explorerSpaceCacheEntry
	embyClientMu    sync.Mutex
	embyClientKey   string
	embyClient      *emby.Client

	embyWebhookSyncRunning     atomic.Bool
	embyWebhookBackfillRunning atomic.Bool

	openAPIRateMu  sync.Mutex
	openAPIRate    map[int64]*openAPITokenBucket
	metadataSlots  chan struct{}
	transcodeSlots chan struct{}
	openAPITasksMu sync.Mutex
	openAPITasks   map[string]*openAPITask

	playbackMu      sync.Mutex
	playbackKey     string
	playbackBackend string
	playbackClient  storage.Client
	playbackFactory func(config.AppConfig) (storage.Client, error)

	strmCfgMu       sync.RWMutex
	strmCfgSnapshot *config.AppConfig
	strmCfgLoadedAt time.Time
	strmCfgEpoch    uint64

	strmTraceMu    sync.RWMutex
	strmPlayTraces []strmPlayTrace
	strmPlayStats  strmPlayMetricsSummary

	p115QR p115QRManager
}

// NewServer constructs and wires the HTTP router with auth middleware, API endpoints, and embedded SPA assets.
func NewServer(database *db.DB, eng *engine.Engine, opts ...ServerOption) (*Server, error) {
	if database == nil {
		return nil, errors.New("api: db is nil")
	}
	if eng == nil {
		return nil, errors.New("api: engine is nil")
	}
	s := &Server{
		db:             database,
		engine:         eng,
		diagFlights:    make(map[string]*diagnosticsFlight),
		openAPIRate:    make(map[int64]*openAPITokenBucket),
		metadataSlots:  make(chan struct{}, 2),
		transcodeSlots: make(chan struct{}, 2),
		openAPITasks:   make(map[string]*openAPITask),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	if s.p115QR == nil {
		s.p115QR = storage.NewP115QRLoginManager()
	}
	baseCtx := s.shutdownCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	s.shutdownCtx, s.shutdownCancel = context.WithCancel(baseCtx)

	dataDir := "./data"
	if p := database.Path(); p != "" && p != ":memory:" {
		dataDir = filepath.Dir(p)
	} else {
		dataDir = filepath.Join(os.TempDir(), "kurakeep-data")
	}
	if s.library == nil {
		s.library = library.New(database, eng.CoverService(), eng.NewStorageClient, library.Options{
			DataDir:        dataDir,
			ScraperFactory: s.newScraperEngine,
		})
	}
	if s.actors == nil {
		s.actors = actor.NewDefault(database, dataDir)
	}
	if setter, ok := any(s.actors).(interface {
		SetStorageFactory(func(config.AppConfig) (storage.Client, error))
	}); ok {
		setter.SetStorageFactory(eng.NewStorageClient)
	}
	avatarHook := func(ctx context.Context, names []string, hints map[string]string) map[string]string {
		return s.actors.EnsureActorsAvatarsAsync(s.shutdownCtx, ctx, names, hints)
	}
	eng.SetActorAvatarHook(avatarHook)
	eng.SetActressChecker(s.actors.IsKnownActressInCache)
	s.library.SetActorAvatarHook(avatarHook)

	am, err := NewAuthManagerWithUsername(database, s.initialUsername, s.initialPassword)
	if err != nil {
		return nil, err
	}
	s.auth = am
	if s.updater == nil {
		s.updater = updater.NewManager(
			updater.WithFFmpegChecker(func() bool {
				return s.engine.CoverService() != nil && s.engine.CoverService().FFmpegAvailable()
			}),
		)
	}
	s.updater.SetProgressCallback(func(st updater.UpdateState) {
		s.engine.Hub().Publish("update", st)
	})
	s.router = s.buildRouter()
	return s, nil
}

// Close cancels Server-owned background probe signals and closes cached playback storage clients.
func (s *Server) Close() {
	if s == nil {
		return
	}
	if s.shutdownCancel != nil {
		s.shutdownCancel()
	}
	if s.actors != nil {
		s.actors.WaitBackgroundAvatars()
	}
	s.invalidatePlaybackClient()
	s.invalidateStrmConfigCache()
}

func (s *Server) dbDataDir() string {
	if s == nil || s.db == nil {
		return ""
	}
	p := strings.TrimSpace(s.db.Path())
	if p == "" || p == ":memory:" {
		return ""
	}
	return filepath.Dir(p)
}

func (s *Server) invalidateInboxCache() {
	if s == nil {
		return
	}
	s.invalidateOffline115DirCache()
	if s.engine == nil {
		return
	}
	if inv, ok := any(s.engine).(interface{ InvalidateInboxCache() }); ok {
		inv.InvalidateInboxCache()
	}
}

const maxStreamProxyRedirects = 5

var safeStreamProxyClient = newSafeStreamProxyClient()

func newSafeStreamProxyClient() *http.Client {
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.Proxy = nil
	tr.DialContext = dialNoCloudMetadataContext
	tr.DisableCompression = true
	tr.ResponseHeaderTimeout = 30 * time.Second
	tr.MaxIdleConns = 128
	tr.MaxIdleConnsPerHost = 32
	tr.IdleConnTimeout = 90 * time.Second
	tr.WriteBufferSize = 128 * 1024
	tr.ReadBufferSize = 128 * 1024
	return &http.Client{
		Timeout:       0,
		Transport:     tr,
		CheckRedirect: netguard.CheckNoCloudMetadataRedirect(maxStreamProxyRedirects),
	}
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.router.ServeHTTP(w, r)
}

const defaultAppCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self' data:; img-src 'self' data: blob: https: http:; media-src 'self' blob: data:; connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", defaultAppCSP)
		next.ServeHTTP(w, r)
	})
}

func isMultipartUploadPath(p string) bool {
	switch p {
	case "/api/explorer/upload", "/api/offline/tasks":
		return true
	}
	if strings.HasPrefix(p, "/api/history/") && strings.HasSuffix(p, "/cover/upload") {
		return true
	}
	if strings.HasPrefix(p, "/api/media/items/") && strings.HasSuffix(p, "/artwork/upload") {
		return true
	}
	return false
}

func defaultPortForOriginScheme(scheme string) string {
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

func parseHostPortForCSRF(rawHost, fallbackPort string) (hostname, port string, explicitPort bool, ok bool) {
	h := strings.TrimSpace(rawHost)
	if h == "" || strings.ContainsAny(h, "/\\@?# \t\r\n") {
		return "", "", false, false
	}
	if host, p, err := net.SplitHostPort(h); err == nil {
		host = strings.ToLower(strings.TrimSuffix(strings.Trim(strings.TrimSpace(host), "[]"), "."))
		p = strings.TrimSpace(p)
		if host == "" {
			return "", "", false, false
		}
		if p != "" {
			if !isAllDigits(p) {
				return "", "", false, false
			}
			return host, p, true, true
		}
		return host, fallbackPort, false, fallbackPort != ""
	}
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		host := strings.ToLower(strings.TrimSpace(h[1 : len(h)-1]))
		if host == "" {
			return "", "", false, false
		}
		return host, fallbackPort, false, fallbackPort != ""
	}
	if strings.Contains(h, ":") {
		return "", "", false, false
	}
	host := strings.ToLower(strings.TrimSuffix(h, "."))
	if host == "" {
		return "", "", false, false
	}
	return host, fallbackPort, false, fallbackPort != ""
}

func firstForwardedPort(xfpHeader string) string {
	xfp := strings.TrimSpace(strings.Split(strings.TrimSpace(xfpHeader), ",")[0])
	if xfp == "" || !isAllDigits(xfp) {
		return ""
	}
	return xfp
}

func shouldTrustCSRFForwardedHeaders(r *http.Request) bool {
	if r == nil {
		return false
	}
	remoteIP, _ := remoteAddrFromRequest(r)
	if !remoteIP.IsValid() {
		return false
	}
	if strings.TrimSpace(os.Getenv("KURAKEEP_TRUSTED_PROXIES")) != "" {
		return isTrustedProxyAddr(remoteIP, parseTrustedProxyCIDRs())
	}
	return remoteIP.IsLoopback() || remoteIP.IsPrivate()
}

func csrfCandidateHostMatches(originHost, originPort, defaultPort, candidateHost, trustedXFP string) bool {
	candHost, candPort, explicitPort, ok := parseHostPortForCSRF(candidateHost, defaultPort)
	if !ok {
		return false
	}
	if !strings.EqualFold(originHost, candHost) {
		return false
	}
	if originPort == candPort {
		return true
	}
	// Reverse proxies (e.g. Synology/Nginx `proxy_set_header Host $host`) strip the non-default port
	// from Host/X-Forwarded-Host and pass it via X-Forwarded-Port.
	if !explicitPort && trustedXFP != "" && originPort == trustedXFP {
		return true
	}
	return false
}

func originMatchesRequestHost(originURL *url.URL, r *http.Request) bool {
	if originURL == nil || r == nil || originURL.Host == "" {
		return false
	}
	defaultPort := defaultPortForOriginScheme(originURL.Scheme)
	if defaultPort == "" {
		return false
	}
	originHost := strings.ToLower(strings.TrimSuffix(strings.Trim(strings.TrimSpace(originURL.Hostname()), "[]"), "."))
	if originHost == "" {
		return false
	}
	originPort := strings.TrimSpace(originURL.Port())
	if originPort == "" {
		originPort = defaultPort
	}

	trustedXFP := ""
	trustForwarded := shouldTrustCSRFForwardedHeaders(r)
	if trustForwarded {
		trustedXFP = firstForwardedPort(r.Header.Get("X-Forwarded-Port"))
	}

	if r.Host != "" && csrfCandidateHostMatches(originHost, originPort, defaultPort, r.Host, trustedXFP) {
		return true
	}
	if trustForwarded {
		if xfh := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); xfh != "" {
			firstHost := strings.TrimSpace(strings.Split(xfh, ",")[0])
			if firstHost != "" && csrfCandidateHostMatches(originHost, originPort, defaultPort, firstHost, trustedXFP) {
				return true
			}
		}
	}
	return false
}

func csrfProtectionMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			next.ServeHTTP(w, r)
			return
		}

		p := strings.TrimRight(path.Clean("/"+r.URL.Path), "/")
		if strings.HasPrefix(p, "/api/integrations/") || p == "/api/webhooks/emby" {
			next.ServeHTTP(w, r)
			return
		}
		_, sessionCookieErr := r.Cookie(sessionCookieName)
		hasSessionCookie := sessionCookieErr == nil
		if extractAPIKeyFromRequest(r) != "" && !hasSessionCookie {
			next.ServeHTTP(w, r)
			return
		}

		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin != "" {
			if strings.EqualFold(origin, "null") {
				writeError(w, http.StatusForbidden, "CSRF 校验失败：非法请求来源")
				return
			}
			u, err := url.Parse(origin)
			if err != nil || u == nil {
				writeError(w, http.StatusForbidden, "CSRF 校验失败：请求来源格式无效")
				return
			}
			scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
			if (scheme != "http" && scheme != "https") || u.Host == "" || !originMatchesRequestHost(u, r) {
				writeError(w, http.StatusForbidden, "CSRF 校验失败：请求来源不匹配")
				return
			}
		}

		sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
		if sfs != "" {
			if sfs != "same-origin" && sfs != "none" {
				writeError(w, http.StatusForbidden, "CSRF 校验失败：禁止跨站写请求")
				return
			}
		}

		rawCT := strings.TrimSpace(r.Header.Get("Content-Type"))
		mediaType := ""
		if rawCT != "" {
			mt, _, err := mime.ParseMediaType(rawCT)
			if err != nil {
				writeError(w, http.StatusUnsupportedMediaType, "不支持的 Content-Type")
				return
			}
			mediaType = strings.ToLower(strings.TrimSpace(mt))
			switch {
			case mediaType == "application/json" || strings.HasSuffix(mediaType, "+json"):
			case mediaType == "multipart/form-data" && isMultipartUploadPath(p):
			default:
				writeError(w, http.StatusUnsupportedMediaType, "写接口仅接受 application/json 请求")
				return
			}
		}

		if hasSessionCookie && origin == "" && sfs == "" && (rawCT == "" || mediaType == "multipart/form-data") {
			if strings.TrimSpace(r.Header.Get("X-Requested-With")) == "" {
				writeError(w, http.StatusForbidden, "CSRF 校验失败：缺少安全请求头")
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

func (s *Server) logf(level, module, format string, args ...any) {
	if s == nil || s.db == nil {
		return
	}
	lvl := strings.ToUpper(strings.TrimSpace(level))
	if lvl == "" {
		lvl = "INFO"
	}
	entry := &db.LogEntry{
		Ts:      time.Now().Unix(),
		Level:   lvl,
		Module:  strings.TrimSpace(module),
		Message: fmt.Sprintf(format, args...),
	}
	if err := s.db.InsertLog(context.Background(), entry); err == nil {
		if s.engine != nil && s.engine.Hub() != nil {
			s.engine.Hub().PublishLog(*entry)
		}
	}
}

type statusCaptureWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusCaptureWriter) WriteHeader(code int) {
	if !w.wroteHeader && (code < 100 || code >= 200 || code == http.StatusSwitchingProtocols) {
		w.status = code
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusCaptureWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.status = http.StatusOK
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusCaptureWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusCaptureWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

var httpLogLineReplacer = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ")

func isImageProxyPath(p string) bool {
	return p == "/api/scraper/image" || p == "/api/tpdb/image" || p == "/api/emby/image"
}

func (s *Server) httpErrorLogMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/strm/play/") {
			next.ServeHTTP(w, r)
			return
		}
		started := time.Now()
		sw := &statusCaptureWriter{
			ResponseWriter: w,
			status:         http.StatusOK,
		}
		next.ServeHTTP(sw, r)
		if sw.status >= http.StatusInternalServerError {
			// 外站图床预览代理的 502/504 属于上游资源不可用（前端已自动回退占位或本地缓存），
			// 不按严重 ERROR 写入运行日志，避免污染整理进度面板。
			if isImageProxyPath(r.URL.Path) && (sw.status == http.StatusBadGateway || sw.status == http.StatusGatewayTimeout) {
				return
			}
			safePath := httpLogLineReplacer.Replace(r.URL.Path)
			s.logf(
				"ERROR",
				"api",
				"%s %s -> %d (%dms) ip=%s",
				r.Method,
				safePath,
				sw.status,
				time.Since(started).Milliseconds(),
				clientIPFromRequest(r),
			)
		}
	})
}

func (s *Server) newScraperEngine(cfg config.AppConfig) (*scraper.Engine, error) {
	if s.scraperFactory != nil {
		return s.scraperFactory(cfg)
	}
	return s.engine.NewScraperEngine(cfg)
}

func (s *Server) buildRouter() chi.Router {
	r := chi.NewRouter()
	r.Use(s.httpErrorLogMiddleware)
	r.Use(middleware.Recoverer)
	r.Use(securityHeadersMiddleware)

	// Public HMAC-signed STRM playback endpoints (no session cookie or CSRF required).
	r.Get("/strm/play/{backend}/{ref}/{filename}", s.handleStrmPlay)
	r.Head("/strm/play/{backend}/{ref}/{filename}", s.handleStrmPlay)

	r.Route("/api", func(api chi.Router) {
		api.Use(csrfProtectionMiddleware)
		api.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		})
		api.Get("/auth/me", s.handleAuthMe)
		api.Post("/auth/login", s.handleLogin)
		api.Post("/auth/logout", s.handleLogout)
		api.Post("/webhooks/emby", s.handleEmbyWebhook)

		api.Route("/integrations", func(ext chi.Router) {
			ext.With(s.requireOpenAPIAuth("metadata")).Post("/metadata/scrape", s.handleIntegrationMetadataScrape)
			ext.With(s.requireOpenAPIAuth("metadata")).Post("/metadata/scrape/extended", s.handleIntegrationMetadataScrapeExtended)
			ext.With(s.requireOpenAPIAuth("metadata")).Post("/metadata/batch", s.handleIntegrationMetadataBatch)
			ext.With(s.requireOpenAPIAuth("metadata")).Get("/metadata/search", s.handleIntegrationMetadataSearch)
			ext.With(s.requireOpenAPIAuth("organize")).Post("/organize/submit", s.handleIntegrationOrganizeSubmit)
			ext.With(s.requireOpenAPIAuth("organize")).Get("/tasks/{id}", s.handleIntegrationGetTask)
			ext.With(s.requireOpenAPIAuth("actors")).Post("/actors/lookup", s.handleIntegrationActorsLookup)
			ext.With(s.requireOpenAPIAuth("strm", "organize")).Post("/strm/webhook", s.handleIntegrationStrmWebhook)
		})

		api.Group(func(priv chi.Router) {
			priv.Use(s.auth.RequireAuth)

			priv.Post("/auth/password", s.handleChangePassword)

			priv.Get("/status", s.handleGetStatus)
			priv.Get("/dashboard", s.handleGetDashboard)
			priv.Get("/panel", s.handleGetPanel)
			priv.Get("/panel/connections", s.handleGetPanelConnections)
			priv.Post("/setup/state", s.handleSetSetupState)

			priv.Post("/run", s.handleTriggerRun)
			priv.Post("/run/cancel", s.handleCancelRun)
			priv.Get("/runs", s.handleListRuns)
			priv.Get("/logs", s.handleQueryLogs)
			priv.Get("/events", s.handleSSEEvents)
			priv.Get("/tasks/bg", s.handleGetBgTasks)
			priv.Post("/tasks/bg/{kind}/cancel", s.handleCancelBgTask)
			priv.Delete("/tasks/bg/{kind}", s.handleDismissBgTask)

			priv.Get("/inbox", s.handleListInbox)
			priv.Get("/inbox/children", s.handleListInboxChildren)
			priv.Post("/inbox/prepare", s.handlePrepareInbox)
			priv.Post("/inbox/organize", s.handleOrganizeInbox)
			priv.Post("/inbox/organize/start", s.handleOrganizeInboxStart)
			priv.Post("/inbox/dismiss", s.handleDismissInbox)

			priv.Get("/review", s.handleListReview)
			priv.Post("/review/scan", s.handleScanReview)
			priv.Post("/review/approve-batch", s.handleApproveReviewBatch)
			priv.Post("/review/approve-batch/start", s.handleApproveReviewBatchStart)
			priv.Post("/review/batch-assign/start", s.handleBatchAssignReviewStart)
			priv.Post("/review/{id}/rescrape", s.handleRescrapeReview)
			priv.Post("/review/{id}/block-source", s.handleBlockReviewSource)
			priv.Post("/review/{id}/approve", s.handleApproveReview)
			priv.Post("/review/{id}/dismiss", s.handleDismissReview)
			priv.Post("/review/{id}/restore", s.handleRestoreReview)

			priv.Post("/sandbox/test", s.handleTestSandbox)
			priv.Post("/article/classify", s.handleClassifyArticle)
			priv.Post("/article/directories", s.handleArticleDirectories)
			priv.Post("/sandbox/replay", s.handleReplaySandbox)

			priv.Get("/learn/candidates", s.handleListLearnCandidates)
			priv.Post("/learn/candidates/{id}/accept", s.handleAcceptLearnCandidate)
			priv.Post("/learn/candidates/{id}/reject", s.handleRejectLearnCandidate)
			priv.Get("/aliases", s.handleListAliases)
			priv.Post("/aliases", s.handleUpsertAlias)
			priv.Delete("/aliases/{id}", s.handleDeleteAlias)

			priv.Post("/duplicates/scan", s.handleScanDuplicates)
			priv.Get("/duplicates", s.handleListDuplicates)
			priv.Post("/duplicates/{id}/resolve", s.handleResolveDuplicateGroup)

			priv.Post("/library/rewash/preview", s.handleRewashPreview)
			priv.Post("/library/rewash/execute", s.handleRewashExecute)
			priv.Post("/library/rewash/start", s.handleRewashStart)

			priv.Get("/deadlinks", s.handleGetDeadlinks)
			priv.Post("/deadlinks/scan", s.handleScanDeadlinks)
			priv.Post("/deadlinks/scan/start", s.handleDeadlinksScanStart)
			priv.Post("/deadlinks/{id}/clean", s.handleCleanDeadlink)

			priv.Post("/test/emby", s.handleTestEmby)
			priv.Get("/emby/status", s.handleGetEmbyStatus)
			priv.Post("/emby/verify", s.handleVerifyEmby)
			priv.Get("/emby/home", s.handleGetEmbyHome)
			priv.Get("/emby/library", s.handleBrowseEmbyLibrary)
			priv.Post("/emby/refresh", s.handleRefreshEmbyLibrary)
			priv.Get("/emby/items/{id}", s.handleGetEmbyItemDetail)
			priv.Post("/emby/items/{id}/played", s.handleSetEmbyItemPlayed)
			priv.Post("/emby/items/{id}/favorite", s.handleSetEmbyItemFavorite)
			priv.Post("/emby/items/{id}/refresh", s.handleRefreshEmbyItem)
			priv.Delete("/emby/items/{id}", s.handleDeleteEmbyItem)
			priv.Get("/emby/items/{id}/image/{kind}", s.handleGetEmbyItemImage)
			priv.Get("/emby/items/{id}/stream", s.handleStreamEmbyItem)
			priv.Get("/emby/genres", s.handleGetEmbyGenres)
			priv.Post("/test/notify", s.handleTestNotify)

			priv.Get("/runs/{id}/actions", s.handleListRunActions)
			priv.Post("/runs/{id}/rollback", s.handleRollbackRun)
			priv.Post("/runs/{id}/rollback/start", s.handleRollbackRunStart)

			priv.Get("/system/backups", s.handleListBackups)
			priv.Post("/system/backups", s.handleCreateBackup)
			priv.Get("/system/backups/{name}/download", s.handleDownloadBackup)
			priv.Post("/system/backups/{name}/restore", s.handleRestoreBackup)
			priv.Delete("/system/backups/{name}", s.handleDeleteBackup)

			priv.Get("/config/export", s.handleExportConfig)
			priv.Post("/config/import", s.handleImportConfig)

			priv.Get("/history", s.handleQueryHistory)
			priv.Get("/history/export", s.handleExportHistory)
			priv.Get("/history/{id}", s.handleGetHistoryItem)
			priv.Get("/history/{id}/stream", s.handleStreamHistoryItem)
			priv.Patch("/history/{id}/meta", s.handleUpdateHistoryMeta)

			priv.Get("/config", s.handleGetConfig)
			priv.Put("/config", s.handleUpdateConfig)
			priv.Get("/appearance", s.handleGetAppearance)
			priv.Patch("/appearance", s.handlePatchAppearance)
			priv.Get("/words", s.handleGetWords)
			priv.Put("/words", s.handleUpdateWords)
			priv.Post("/words/reset", s.handleResetWords)

			priv.Post("/test/storage", s.handleTestStorage)
			priv.Post("/test/tpdb", s.handleTestTPDB)
			priv.Get("/dirs", s.handleListDirs)
			priv.Post("/dirs", s.handleListDirs)
			priv.Post("/dirs/mkdir", s.handleCreateDir)
			priv.Get("/local/dirs", s.handleListLocalDirs)
			priv.Post("/local/dirs", s.handleCreateLocalDir)
			priv.Get("/tpdb/image", s.handleTPDBImage)
			priv.Get("/categories/presets", s.handleCategoryPresets)

			// Built-in scraper and translator
			priv.Get("/scraper/providers", s.handleListScraperProviders)
			priv.Post("/scraper/test", s.handleTestScraper)
			priv.Post("/scraper/search", s.handleScraperSearch)
			priv.Get("/scraper/movie", s.handleScraperMovie)
			priv.Post("/scraper/url", s.handleScraperURL)
			priv.Get("/scraper/image", s.handleScraperImage)
			priv.Post("/scraper/plugins/test", s.handleTestScraperPlugin)
			priv.Post("/scraper/cache/clear", s.handleClearScraperCache)
			priv.Post("/translator/test", s.handleTestTranslator)

			priv.Get("/library/summary", s.handleLibrarySummary)

			// Media library, jobs, and organize plans
			priv.Get("/media/roots", s.handleListMediaRoots)
			priv.Post("/media/roots", s.handleCreateMediaRoot)
			priv.Put("/media/roots/{id}", s.handleUpdateMediaRoot)
			priv.Get("/media/roots/{id}/delete-preview", s.handleDeleteMediaRootPreview)
			priv.Get("/library/roots/{id}/delete-preview", s.handleDeleteMediaRootPreview)
			priv.Delete("/media/roots/{id}", s.handleDeleteMediaRoot)
			priv.Post("/media/roots/{id}/scan", s.handleScanMediaRoot)

			priv.Get("/media/folders", s.handleListMediaFolders)
			priv.Get("/media/folders/item-ids", s.handleListMediaFolderItemIDs)
			priv.Post("/media/folders/purge", s.handlePurgeMediaFolder)
			priv.Get("/media/items", s.handleListMediaItems)
			priv.Get("/media/items/{id}", s.handleGetMediaItem)
			priv.Patch("/media/items/{id}", s.handleUpdateMediaItem)
			priv.Delete("/media/items/{id}", s.handleDeleteMediaItem)
			priv.Post("/media/items/{id}/purge", s.handlePurgeMediaItem)
			priv.Get("/media/items/{id}/nfo", s.handleGetMediaItemNFO)
			priv.Put("/media/items/{id}/nfo", s.handleUpdateMediaItemNFO)
			priv.Post("/media/items/{id}/rescrape", s.handleRescrapeMediaItem)
			priv.Post("/media/items/{id}/reorganize", s.handleReorganizeMediaItem)
			priv.Post("/media/items/{id}/probe", s.handleProbeMediaItem)
			priv.Post("/media/items/{id}/artwork/crop", s.handleCropMediaArtwork)
			priv.Post("/media/items/{id}/artwork/watermark", s.handleWatermarkMediaArtwork)
			priv.Post("/media/items/{id}/artwork/upload", s.handleUploadMediaArtwork)
			priv.Get("/media/items/{id}/artwork/{kind}", s.handleGetMediaArtwork)
			priv.Get("/media/items/{id}/subtitles", s.handleListMediaSubtitles)
			priv.Get("/media/items/{id}/subtitles/{assetId}", s.handleGetMediaSubtitle)
			priv.Put("/media/items/{id}/subtitles/{assetId}", s.handleUpdateMediaSubtitle)
			priv.Post("/media/items/{id}/subtitles/search", s.handleSearchMediaSubtitles)
			priv.Post("/media/items/{id}/subtitles/download", s.handleDownloadMediaSubtitle)
			priv.Get("/media/items/{id}/stream", s.handleStreamMediaItem)

			// Standalone Subtitle Center
			priv.Get("/subtitles/providers", s.handleListSubtitleProviders)
			priv.Post("/subtitles/search", s.handleStandaloneSearchSubtitles)
			priv.Post("/subtitles/preview", s.handlePreviewOnlineSubtitle)
			priv.Post("/subtitles/download-file", s.handleDownloadSubtitleFile)
			priv.Post("/subtitles/batch-match", s.handleBatchMatchSubtitles)
			priv.Post("/subtitles/backfill-all/start", s.handleStartSubtitleBackfillAll)

			priv.Get("/media/backfill/summary", s.handleBackfillSummary)
			priv.Post("/media/backfill/run", s.handleBackfillRun)
			priv.Get("/media/backfill/status", s.handleBackfillStatus)
			priv.Get("/media/backfill/misplaced/preview", s.handleBackfillMisplacedPreview)
			priv.Post("/media/backfill/misplaced/repair", s.handleBackfillMisplacedRepair)
			priv.Post("/media/batch/rescrape", s.handleBatchRescrape)
			priv.Post("/media/batch/rescrape/start", s.handleBatchRescrapeStart)
			priv.Post("/media/batch/probe", s.handleBatchProbe)
			priv.Post("/media/batch/probe/start", s.handleBatchProbeStart)
			priv.Post("/media/batch/purge", s.handleBatchPurgeMedia)
			priv.Post("/media/batch/purge/start", s.handleBatchPurgeMediaStart)

			priv.Get("/scrape/jobs", s.handleListScrapeJobs)
			priv.Delete("/scrape/jobs", s.handleClearScrapeJobs)
			priv.Post("/scrape/jobs/{id}/retry", s.handleRetryScrapeJob)
			priv.Get("/organize/plans", s.handleListOrganizePlans)
			priv.Post("/organize/plans/{id}/approve", s.handleApproveOrganizePlan)

			// Actor management
			priv.Post("/actors/sync", s.handleSyncActors)
			priv.Get("/actors/conflicts", s.handleListActorConflicts)
			priv.Post("/actors/merge/preview", s.handlePreviewActorMerge)
			priv.Post("/actors/merge", s.handleMergeActors)
			priv.Post("/actors/batch-delete", s.handleBatchDeleteActors)
			priv.Post("/actors/emby-sync", s.handleStartActorEmbySync)
			priv.Get("/actors/emby-sync/status", s.handleGetActorEmbySyncStatus)
			priv.Post("/actors/emby-sync/cancel", s.handleCancelActorEmbySync)
			priv.Post("/actors/avatar-scrape", s.handleStartActorAvatarScrape)
			priv.Get("/actors/avatar-scrape/status", s.handleGetActorAvatarScrapeStatus)
			priv.Post("/actors/avatar-scrape/cancel", s.handleCancelActorAvatarScrape)
			priv.Get("/actors", s.handleListActors)
			priv.Post("/actors", s.handleUpsertActor)
			priv.Get("/actors/{id}", s.handleGetActor)
			priv.Patch("/actors/{id}", s.handlePatchActor)
			priv.Delete("/actors/{id}", s.handleDeleteActor)
			priv.Get("/actors/{id}/avatar", s.handleGetActorAvatar)
			priv.Post("/actors/{id}/scrape-avatar", s.handleScrapeSingleActorAvatar)
			priv.Post("/actors/{id}/emby-sync", s.handleSyncSingleActorEmby)

			// Intelligent Replacement
			priv.Get("/replacement/records", s.handleListReplacementRecords)
			priv.Post("/replacement/preview", s.handlePreviewReplacement)
			priv.Post("/replacement/execute", s.handleExecuteReplacement)
			priv.Post("/replacement/records/{id}/restore", s.handleRestoreReplacement)

			// Open API Key Management
			priv.Get("/open-api/keys", s.handleListAPIKeys)
			priv.Post("/open-api/keys", s.handleCreateAPIKey)
			priv.Delete("/open-api/keys/{id}", s.handleDeleteAPIKey)

			priv.Get("/explorer/roots", s.handleExplorerRoots)
			priv.Get("/explorer/list", s.handleExplorerList)
			priv.Post("/explorer/mkdir", s.handleExplorerMkdir)
			priv.Post("/explorer/rename", s.handleExplorerRename)
			priv.Post("/explorer/delete", s.handleExplorerDelete)
			priv.Post("/explorer/move", s.handleExplorerMove)
			priv.Post("/explorer/copy", s.handleExplorerCopy)
			priv.Get("/explorer/search", s.handleExplorerSearch)
			priv.Get("/explorer/detail", s.handleExplorerDetail)
			priv.Get("/explorer/download", s.handleExplorerDownload)
			priv.Post("/explorer/upload", s.handleExplorerUpload)
			priv.Post("/explorer/share-link", s.handleExplorerShareLink)
			priv.Post("/explorer/sync", s.handleExplorerSync)
			priv.Get("/explorer/extract/capabilities", s.handleExtractCapabilities)
			priv.Post("/explorer/extract/inspect", s.handleExplorerExtractInspect)
			priv.Post("/explorer/extract/start", s.handleExplorerExtractStart)

			priv.Get("/diagnostics", s.handleGetDiagnostics)
			priv.Post("/diagnostics/check", s.handleDiagnosticsCheck)
			priv.Get("/diagnostics/export", s.handleExportDiagnostics)

			priv.Get("/system/version", s.handleSystemVersion)
			priv.Get("/system/update/check", s.handleCheckUpdate)
			priv.Post("/system/update/apply", s.handleApplyUpdate)

			priv.Get("/cover/{id}", s.handleGetHistoryCover)
			priv.Post("/history/{id}/cover/capture", s.handleCaptureHistoryCover)
			priv.Post("/history/{id}/cover/upload", s.handleUploadHistoryCover)

			priv.Get("/offline/tasks", s.handleListOfflineTasks)
			priv.Post("/offline/tasks", s.handleAddOfflineTasks)
			priv.Post("/offline/tasks/retry", s.handleRetryOfflineTask)
			priv.Delete("/offline/tasks", s.handleDeleteOfflineTasks)

			// Native STRM & 115 QR login
			priv.Get("/strm/status", s.handleStrmStatus)
			priv.Post("/strm/preview", s.handleStrmPreview)
			priv.Post("/strm/sync", s.handleStrmSync)
			priv.Post("/strm/sync/start", s.handleStrmSyncStart)
			priv.Post("/strm/test-play", s.handleStrmTestPlay)
			priv.Post("/strm/rotate-secret", s.handleStrmRotateSecret)
			priv.Get("/strm/files", s.handleListStrmFiles)
			priv.Get("/strm/files/content", s.handleReadStrmFileContent)
			priv.Put("/strm/files/content", s.handleWriteStrmFileContent)
			priv.Post("/strm/files/rename", s.handleRenameStrmFile)
			priv.Post("/strm/files/delete", s.handleDeleteStrmFiles)
			priv.Post("/strm/files/prune-empty", s.handlePruneEmptyStrmDirs)
			priv.Post("/storage/115/qr/start", s.handleP115QRStart)
			priv.Post("/storage/115/qr/poll", s.handleP115QRPoll)
		})

		api.NotFound(func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusNotFound, "not found")
		})
	})

	distFS, err := fs.Sub(web.DistFS, "dist")
	if err == nil {
		spaHandler := newSPAHandler(distFS)
		r.Handle("/*", spaHandler)
	}
	return r
}

func readJSON(r *http.Request, dst any) error {
	if r == nil || r.Body == nil {
		return io.EOF
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<20))
	return dec.Decode(dst)
}

func readOptionalJSON(r *http.Request, dst any) error {
	if r == nil || r.Body == nil {
		return nil
	}
	err := readJSON(r, dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
