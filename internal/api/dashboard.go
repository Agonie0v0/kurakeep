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
	"github.com/Agonie0v0/kurakeep/internal/metatube"
)

type dashboardProbeCacheEntry struct {
	fingerprint string
	storageOK   bool
	metatubeOK  bool
	expiresAt   int64
}

type dashboardResponse struct {
	Status     engine.SystemStatus `json:"status"`
	Totals     db.Totals           `json:"totals"`
	Daily14d   []db.DailyStat      `json:"daily_14d"`
	Recent     []db.HistoryItem    `json:"recent"`
	StorageOK  bool                `json:"storage_ok"`
	MetaTubeOK bool                `json:"metatube_ok"`
}

type panelResponse struct {
	db.PanelStats
	Status            engine.SystemStatus     `json:"status"`
	Backend           string                  `json:"backend"`
	StorageConfigured bool                    `json:"storage_configured"`
	MetaTubeEnabled   bool                    `json:"metatube_enabled"`
	EmbyEnabled       bool                    `json:"emby_enabled"`
	Categories        []config.CategoryConfig `json:"categories"`
}

type panelConnections struct {
	StorageOK  bool `json:"storage_ok"`
	MetaTubeOK bool `json:"metatube_ok"`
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
	writeJSON(w, http.StatusOK, panelResponse{
		PanelStats:        stats,
		Status:            s.engine.StatusWithConfig(cfg),
		Backend:           cfg.Backend,
		StorageConfigured: hasStorageCreds(cfg),
		MetaTubeEnabled:   cfg.MetaTube.Enabled,
		EmbyEnabled:       cfg.Emby.Enabled,
		Categories:        cfg.Categories,
	})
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
		Status:     status,
		Totals:     stats.Totals,
		Daily14d:   stats.Daily14d,
		Recent:     recent,
		StorageOK:  connections.StorageOK,
		MetaTubeOK: connections.MetaTubeOK,
	})
}

func (s *Server) dashboardConnections(ctx context.Context) (panelConnections, error) {
	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		return panelConnections{}, err
	}

	var (
		storageOK  bool
		metatubeOK bool
		cacheHit   bool
	)
	ttlSec := diagnosticsTTLSec(cfg)
	fp := diagnosticsConfigFingerprint(cfg)
	nowUnix := time.Now().Unix()

	s.diagMu.Lock()
	if ttlSec > 0 && s.diagCache != nil && s.diagCache.fingerprint == fp && nowUnix < s.diagCache.expiresAt {
		storageOK = s.diagCache.resp.Storage.OK
		metatubeOK = s.diagCache.resp.MetaTubeService.OK
		cacheHit = true
	} else if ttlSec > 0 && s.dashProbeCache != nil && s.dashProbeCache.fingerprint == fp && nowUnix < s.dashProbeCache.expiresAt {
		storageOK = s.dashProbeCache.storageOK
		metatubeOK = s.dashProbeCache.metatubeOK
		cacheHit = true
	}
	startEpoch := s.diagEpoch
	s.diagMu.Unlock()

	// Legacy dashboards must not turn a page load into a 115 login. A
	// deliberate diagnostic check populates the same cache above.
	if !cacheHit && cfg.Backend != config.Backend115 {
		var wg sync.WaitGroup
		probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()

		if hasStorageCreds(cfg) {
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
		}

		if cfg.MetaTube.Enabled && strings.TrimSpace(cfg.MetaTube.BaseURL) != "" {
			wg.Add(1)
			go func() {
				defer wg.Done()
				mt := metatube.NewClientFromConfig(cfg.MetaTube)
				if _, testErr := mt.TestConnection(probeCtx); testErr == nil {
					metatubeOK = true
				}
			}()
		}

		wg.Wait()

		if ttlSec > 0 && ctx.Err() == nil {
			checkedAt := time.Now().Unix()
			s.diagMu.Lock()
			if s.diagEpoch == startEpoch {
				s.dashProbeCache = &dashboardProbeCacheEntry{
					fingerprint: fp,
					storageOK:   storageOK,
					metatubeOK:  metatubeOK,
					expiresAt:   checkedAt + int64(ttlSec),
				}
			}
			s.diagMu.Unlock()
		}
	}

	return panelConnections{StorageOK: storageOK, MetaTubeOK: metatubeOK}, nil
}

func hasStorageCreds(cfg config.AppConfig) bool {
	switch strings.ToLower(strings.TrimSpace(cfg.Backend)) {
	case config.Backend115:
		return strings.TrimSpace(cfg.Cookies115) != ""
	case config.BackendCD2, "":
		return strings.TrimSpace(cfg.Cd2Address) != "" && strings.TrimSpace(cfg.Cd2Token) != ""
	default:
		return false
	}
}
