package api

import (
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/metatube"
)

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cfg.ToPublic())
}

func (s *Server) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	var patch config.AppConfigPatch
	if err := readJSON(r, &patch); err != nil {
		writeError(w, http.StatusBadRequest, "配置请求格式错误")
		return
	}
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cfg.ApplyUpdate(patch)
	if err := s.db.SaveConfig(r.Context(), cfg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.engine.NotifyConfigChanged()
	writeJSON(w, http.StatusOK, cfg.ToPublic())
}

func (s *Server) handleGetWords(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cfg.Words)
}

func (s *Server) handleUpdateWords(w http.ResponseWriter, r *http.Request) {
	var words config.WordsConfig
	if err := readJSON(r, &words); err != nil {
		writeError(w, http.StatusBadRequest, "词表请求格式错误")
		return
	}
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var patch config.WordsConfigPatch
	if words.AdWords != nil {
		patch.AdWords = &words.AdWords
	}
	if words.BracketHints != nil {
		patch.BracketHints = &words.BracketHints
	}
	if words.TechTokens != nil {
		patch.TechTokens = &words.TechTokens
	}
	cfg.ApplyUpdate(config.AppConfigPatch{Words: &patch})
	if err := s.db.SaveConfig(r.Context(), cfg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cfg.Words)
}

func (s *Server) handleResetWords(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cfg.Words = config.DefaultWords()
	if err := s.db.SaveConfig(r.Context(), cfg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cfg.Words)
}

func (s *Server) handleTestStorage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	client, err := s.engine.NewStorageClient(cfg)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"backend": cfg.Backend,
			"message": err.Error(),
		})
		return
	}
	if closer, ok := client.(io.Closer); ok {
		defer closer.Close()
	}

	if err := client.TestConnection(ctx); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"backend": client.BackendName(),
			"message": err.Error(),
		})
		return
	}

	rootRef := "/"
	if strings.EqualFold(client.BackendName(), config.Backend115) {
		rootRef = "0"
	}
	var previewEntries []map[string]any
	if entries, listErr := client.ListDir(ctx, rootRef); listErr == nil {
		limit := min(len(entries), 10)
		previewEntries = make([]map[string]any, 0, limit)
		for _, e := range entries[:limit] {
			previewEntries = append(previewEntries, map[string]any{
				"id":     e.ID,
				"name":   e.Name,
				"is_dir": e.IsDir,
				"size":   e.Size,
			})
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"backend": client.BackendName(),
		"message": fmt.Sprintf("%s 后端连接正常", strings.ToUpper(client.BackendName())),
		"entries": previewEntries,
	})
}

func (s *Server) handleTestMetaTube(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	mt := metatube.NewClientFromConfig(cfg.MetaTube)
	info, err := mt.TestConnection(ctx)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"message": err.Error(),
		})
		return
	}

	prov, title, latencyMs, scrapeErr := mt.ProbeLiveScrape(ctx, cfg.MetaTube, "SSIS-001")
	scrapeOK := scrapeErr == nil
	scrapeMsg := ""
	if scrapeOK {
		scrapeMsg = fmt.Sprintf("外网实测刮削 SSIS-001 成功（%s · %dms · %s）", prov, latencyMs, title)
	} else {
		scrapeMsg = fmt.Sprintf("内网服务在线，但外网实测刮削 SSIS-001 失败 (%dms): %v。若 NAS 无透明代理，请检查 metatube 容器是否已配置 HTTP_PROXY / HTTPS_PROXY。", latencyMs, scrapeErr)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"movie_providers":   info.MovieProviders,
		"actor_providers":   info.ActorProviders,
		"message":           fmt.Sprintf("服务在线（影片源 %d 个）", len(info.MovieProviders)),
		"scrape_ok":         scrapeOK,
		"scrape_provider":   prov,
		"scrape_title":      title,
		"scrape_latency_ms": latencyMs,
		"scrape_message":    scrapeMsg,
	})
}

func (s *Server) handleListDirs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	client, err := s.engine.NewStorageClient(cfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if closer, ok := client.(io.Closer); ok {
		defer closer.Close()
	}

	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		if strings.EqualFold(client.BackendName(), config.Backend115) {
			ref = "0"
		} else {
			ref = "/"
		}
	}

	resolved, err := client.ResolveDir(ctx, ref)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	entries, err := client.ListDir(ctx, resolved)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	type dirItem struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	items := make([]dirItem, 0, len(entries))
	for _, e := range entries {
		if e.IsDir {
			items = append(items, dirItem{ID: e.ID, Name: e.Name})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Name < items[j].Name
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"current": resolved,
		"items":   items,
	})
}

func (s *Server) handleMetaTubeImage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kind := strings.ToLower(strings.TrimSpace(q.Get("kind")))
	switch kind {
	case "primary", "thumb", "backdrop":
	default:
		writeError(w, http.StatusBadRequest, "invalid image kind")
		return
	}

	provider := strings.TrimSpace(q.Get("provider"))
	id := strings.TrimSpace(q.Get("id"))
	if provider == "" || id == "" {
		writeError(w, http.StatusBadRequest, "provider and id are required")
		return
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	mt := metatube.NewClientFromConfig(cfg.MetaTube)
	data, ct, err := mt.FetchImage(r.Context(), kind, provider, id)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
