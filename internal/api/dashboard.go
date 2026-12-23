package api

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
)

const kvSetupWizardDismissed = "setup_wizard_dismissed"

type dashboardProbeCacheEntry struct {
	fingerprint string
	storageOK   bool
	scraperOK   bool
	expiresAt   int64
}

type dashboardResponse struct {
	Status         engine.SystemStatus `json:"status"`
	Totals         db.Totals           `json:"totals"`
	Daily14d       []db.DailyStat      `json:"daily_14d"`
	Recent         []db.HistoryItem    `json:"recent"`
	StorageOK      bool                `json:"storage_ok"`
	ScraperOK      bool                `json:"scraper_ok"`
	ScraperEnabled bool                `json:"scraper_enabled"`
	ProvidersCount int                 `json:"providers_count"`
}

type panelResponse struct {
	db.PanelStats
	Status            engine.SystemStatus     `json:"status"`
	Backend           string                  `json:"backend"`
	StorageConfigured bool                    `json:"storage_configured"`
	ScraperEnabled    bool                    `json:"scraper_enabled"`
	ProvidersCount    int                     `json:"providers_count"`
	EmbyEnabled       bool                    `json:"emby_enabled"`
	Categories        []config.CategoryConfig `json:"categories"`
	SetupDismissed    bool                    `json:"setup_dismissed"`
}

type panelConnections struct {
	StorageOK bool `json:"storage_ok"`
	ScraperOK bool `json:"scraper_ok"`
}

func (s *Server) handleGetStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.engine.Status())
}

// Keep initial rendering independent of storage and scraper latency. Only expose
// the config fields needed by the shell, never the complete AppConfig.
func (s *Server) handleGetPanel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	stats, cfg, err := s.db.GetPanelStats(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取面板统计失败，请刷新重试")
		return
	}
	st := s.engine.StatusWithConfig(cfg)
	setupDismissed := false
	if raw, found, kvErr := s.db.GetKV(ctx, kvSetupWizardDismissed); kvErr == nil && found {
		v := strings.ToLower(strings.TrimSpace(raw))
		setupDismissed = v == "1" || v == "true"
	}
	writeJSON(w, http.StatusOK, panelResponse{
		PanelStats:        stats,
		Status:            st,
		Backend:           cfg.Backend,
		StorageConfigured: hasStorageCreds(cfg),
		ScraperEnabled:    cfg.Scraper.Enabled,
		ProvidersCount:    st.ProvidersCount,
		EmbyEnabled:       cfg.Emby.Enabled,
		Categories:        cfg.Categories,
		SetupDismissed:    setupDismissed,
	})
}

func (s *Server) handleSetSetupState(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Dismissed bool `json:"dismissed"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求参数格式错误")
		return
	}
	val := "0"
	if req.Dismissed {
		val = "1"
	}
	if err := s.db.SetKV(r.Context(), kvSetupWizardDismissed, val); err != nil {
		writeError(w, http.StatusInternalServerError, "保存引导状态失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"setup_dismissed": req.Dismissed})
}

func (s *Server) handleGetPanelConnections(w http.ResponseWriter, r *http.Request) {
	connections, err := s.dashboardConnections(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取连接配置失败，请检查系统设置")
		return
	}
	writeJSON(w, http.StatusOK, connections)
}

func (s *Server) handleGetDashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	status := s.engine.Status()

	stats, err := s.db.GetDashboardStats(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if stats.Daily14d == nil {
		stats.Daily14d = []db.DailyStat{}
	}

	recent, _, err := s.db.QueryHistory(ctx, db.HistoryFilter{
		Page:     1,
		PageSize: 10,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if recent == nil {
		recent = []db.HistoryItem{}
	}

	connections, err := s.dashboardConnections(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, dashboardResponse{
		Status:         status,
		Totals:         stats.Totals,
		Daily14d:       stats.Daily14d,
		Recent:         recent,
		StorageOK:      connections.StorageOK,
		ScraperOK:      connections.ScraperOK,
		ScraperEnabled: status.ScraperEnabled,
		ProvidersCount: status.ProvidersCount,
	})
}

func countEnabledScraperProviders(cfg config.AppConfig) int {
	seen := make(map[string]bool)
	provs := cfg.Scraper.Providers
	if len(provs) == 0 {
		provs = config.DefaultBuiltinProviders()
	}
	for id, p := range provs {
		if p.Enabled {
			seen[strings.ToUpper(strings.TrimSpace(id))] = true
		}
	}
	for _, cp := range cfg.Scraper.CustomPlugins {
		if cp.Enabled {
			seen[strings.ToUpper(strings.TrimSpace(cp.ID))] = true
		}
	}
	return len(seen)
}

func (s *Server) dashboardConnections(ctx context.Context) (panelConnections, error) {
	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		return panelConnections{}, err
	}

	var (
		storageOK          bool
		scraperOK          bool
		cacheHit           bool
		hasPriorDiag       bool
		priorDiagStorageOK bool
	)
	ttlSec := diagnosticsTTLSec(cfg)
	fp := diagnosticsConfigFingerprint(cfg)
	nowUnix := time.Now().Unix()

	s.diagMu.Lock()
	if s.diagCache != nil && s.diagCache.fingerprint == fp {
		hasPriorDiag = true
		priorDiagStorageOK = s.diagCache.resp.Storage.OK
	}
	if ttlSec > 0 && s.diagCache != nil && s.diagCache.fingerprint == fp && nowUnix < s.diagCache.expiresAt {
		storageOK = s.diagCache.resp.Storage.OK
		scraperOK = s.diagCache.resp.Scraper.OK
		cacheHit = true
	} else if ttlSec > 0 && s.dashProbeCache != nil && s.dashProbeCache.fingerprint == fp && nowUnix < s.dashProbeCache.expiresAt {
		storageOK = s.dashProbeCache.storageOK
		scraperOK = s.dashProbeCache.scraperOK
		cacheHit = true
	}
	startEpoch := s.diagEpoch
	s.diagMu.Unlock()

	// Never issue external scrape requests on dashboard page loads. Built-in scraper readiness
	// reflects local engine configuration; live provider probing runs via POST /api/diagnostics/check.
	if !cacheHit {
		scraperOK = cfg.Scraper.Enabled && countEnabledScraperProviders(cfg) > 0
		if cfg.Backend == config.Backend115 {
			// Skip live 115 online probing on passive dashboard loads and avoid writing a fake
			// storageOK=false into the 30-minute probe cache; reflect explicit diagnostic state
			// when available or configured credentials otherwise.
			if hasPriorDiag {
				storageOK = priorDiagStorageOK
			} else {
				storageOK = hasStorageCreds(cfg)
			}
		} else {
			if hasStorageCreds(cfg) {
				var wg sync.WaitGroup
				probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				defer cancel()
				wg.Add(1)
				go func() {
					defer wg.Done()
					client, clientErr := s.engine.NewStorageClient(cfg)
					if clientErr != nil {
						return
					}
					if closer, ok := client.(io.Closer); ok {
						defer closer.Close()
					}
					if testErr := client.TestConnection(probeCtx); testErr == nil {
						storageOK = true
					}
				}()
				wg.Wait()
			}

			if ttlSec > 0 && ctx.Err() == nil {
				checkedAt := time.Now().Unix()
				s.diagMu.Lock()
				if s.diagEpoch == startEpoch {
					s.dashProbeCache = &dashboardProbeCacheEntry{
						fingerprint: fp,
						storageOK:   storageOK,
						scraperOK:   scraperOK,
						expiresAt:   checkedAt + int64(ttlSec),
					}
				}
				s.diagMu.Unlock()
			}
		}
	}

	return panelConnections{StorageOK: storageOK, ScraperOK: scraperOK}, nil
}

func hasStorageCreds(cfg config.AppConfig) bool {
	switch strings.ToLower(strings.TrimSpace(cfg.Backend)) {
	case config.Backend115:
		return strings.TrimSpace(cfg.Cookies115) != ""
	case config.BackendLocal:
		return strings.TrimSpace(cfg.LocalRoot) != ""
	case config.BackendCD2, "":
		return strings.TrimSpace(cfg.Cd2Address) != "" && strings.TrimSpace(cfg.Cd2Token) != ""
	default:
		return false
	}
}
