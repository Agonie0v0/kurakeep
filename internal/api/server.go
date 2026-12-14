package api

import (
	"container/list"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/emby"
	"github.com/Agonie0v0/kurakeep/internal/engine"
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

// Server exposes the REST/SSE HTTP API and embedded SPA static assets.
type Server struct {
	db                   *db.DB
	engine               *engine.Engine
	updater              *updater.Manager
	auth                 *AuthManager
	router               chi.Router
	initialUsername      string
	initialPassword      string
	configMu             sync.Mutex
	metaTubeImgMu        sync.Mutex
	metaTubeImgDownURL   string
	metaTubeImgDownUntil time.Time
	metaTubeImgEpoch     uint64
	metaTubeImgCache     map[string]*list.Element
	metaTubeImgLRU       *list.List
	metaTubeImgBytes     int64
	metaTubeImgFlights   map[string]*metaTubeImgFlight
	diagMu               sync.Mutex
	diagCache            *diagnosticsCacheEntry
	dashProbeCache       *dashboardProbeCacheEntry
	diagFlight           *diagnosticsFlight
	diagEpoch            uint64
	offlineCacheMu       sync.Mutex
	offlineCache         map[string]offlineListCacheEntry
	offlineFlights       map[string]*offlineListFlight
	offlineEpoch         uint64
	offlineTrackMu       sync.Mutex
	explorerSpaceMu      sync.Mutex
	explorerSpace        map[string]explorerSpaceCacheEntry
	embyClientMu         sync.Mutex
	embyClientKey        string
	embyClient           *emby.Client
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
		db:     database,
		engine: eng,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}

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

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.router.ServeHTTP(w, r)
}

func (s *Server) buildRouter() chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)

	r.Route("/api", func(api chi.Router) {
		api.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		})
		api.Get("/auth/me", s.handleAuthMe)
		api.Post("/auth/login", s.handleLogin)
		api.Post("/auth/logout", s.handleLogout)

		api.Group(func(priv chi.Router) {
			priv.Use(s.auth.RequireAuth)

			priv.Post("/auth/password", s.handleChangePassword)

			priv.Get("/status", s.handleGetStatus)
			priv.Get("/dashboard", s.handleGetDashboard)

			priv.Post("/run", s.handleTriggerRun)
			priv.Post("/run/cancel", s.handleCancelRun)
			priv.Get("/runs", s.handleListRuns)
			priv.Get("/logs", s.handleQueryLogs)
			priv.Get("/events", s.handleSSEEvents)

			priv.Get("/inbox", s.handleListInbox)
			priv.Get("/inbox/children", s.handleListInboxChildren)
			priv.Post("/inbox/prepare", s.handlePrepareInbox)
			priv.Post("/inbox/organize", s.handleOrganizeInbox)
			priv.Post("/inbox/dismiss", s.handleDismissInbox)

			priv.Get("/review", s.handleListReview)
			priv.Post("/review/scan", s.handleScanReview)
			priv.Post("/review/approve-batch", s.handleApproveReviewBatch)
			priv.Post("/review/{id}/rescrape", s.handleRescrapeReview)
			priv.Post("/review/{id}/block-source", s.handleBlockReviewSource)
			priv.Post("/review/{id}/approve", s.handleApproveReview)
			priv.Post("/review/{id}/dismiss", s.handleDismissReview)
			priv.Post("/review/{id}/restore", s.handleRestoreReview)

			priv.Post("/sandbox/test", s.handleTestSandbox)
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

			priv.Get("/deadlinks", s.handleGetDeadlinks)
			priv.Post("/deadlinks/scan", s.handleScanDeadlinks)
			priv.Post("/deadlinks/{id}/clean", s.handleCleanDeadlink)

			priv.Post("/test/emby", s.handleTestEmby)
			priv.Get("/emby/status", s.handleGetEmbyStatus)
			priv.Post("/emby/verify", s.handleVerifyEmby)
			priv.Get("/emby/library", s.handleBrowseEmbyLibrary)
			priv.Get("/emby/items/{id}", s.handleGetEmbyItemDetail)
			priv.Get("/emby/items/{id}/image/{kind}", s.handleGetEmbyItemImage)
			priv.Get("/emby/genres", s.handleGetEmbyGenres)
			priv.Post("/test/notify", s.handleTestNotify)

			priv.Get("/runs/{id}/actions", s.handleListRunActions)
			priv.Post("/runs/{id}/rollback", s.handleRollbackRun)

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
			priv.Patch("/history/{id}/meta", s.handleUpdateHistoryMeta)

			priv.Get("/config", s.handleGetConfig)
			priv.Put("/config", s.handleUpdateConfig)
			priv.Get("/words", s.handleGetWords)
			priv.Put("/words", s.handleUpdateWords)
			priv.Post("/words/reset", s.handleResetWords)

			priv.Post("/test/storage", s.handleTestStorage)
			priv.Post("/test/metatube", s.handleTestMetaTube)
			priv.Post("/test/tpdb", s.handleTestTPDB)
			priv.Get("/dirs", s.handleListDirs)
			priv.Post("/dirs", s.handleListDirs)
			priv.Get("/metatube/image", s.handleMetaTubeImage)
			priv.Get("/tpdb/image", s.handleTPDBImage)
			priv.Get("/categories/presets", s.handleCategoryPresets)

			priv.Get("/library/summary", s.handleLibrarySummary)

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

			priv.Post("/metatube/search", s.handleMetaTubeSearch)
			priv.Get("/metatube/movie", s.handleMetaTubeMovie)

			priv.Get("/diagnostics", s.handleGetDiagnostics)
			priv.Post("/diagnostics/check", s.handleDiagnosticsCheck)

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

func newSPAHandler(distFS fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		cleaned := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if cleaned == "" {
			cleaned = "index.html"
		}

		if info, err := fs.Stat(distFS, cleaned); err == nil && !info.IsDir() {
			serveEmbeddedFile(w, r, distFS, cleaned)
			return
		}

		// SPA fallback to index.html for client-side paths.
		serveEmbeddedFile(w, r, distFS, "index.html")
	})
}

func serveEmbeddedFile(w http.ResponseWriter, r *http.Request, fsys fs.FS, name string) {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if ct := mime.TypeByExtension(filepath.Ext(name)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if strings.HasPrefix(name, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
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
