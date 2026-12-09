package api

import (
	"net/http"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/metatube"
)

// loadMetaTubeClient loads config and builds a MetaTube client; it writes a 400 when MetaTube is disabled.
func (s *Server) loadMetaTubeClient(w http.ResponseWriter, r *http.Request) (config.AppConfig, *metatube.Client, bool) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return cfg, nil, false
	}
	if !cfg.MetaTube.Enabled || strings.TrimSpace(cfg.MetaTube.BaseURL) == "" {
		writeError(w, http.StatusBadRequest, "MetaTube 未启用，请先在设置中配置并启用 MetaTube")
		return cfg, nil, false
	}
	return cfg, metatube.NewClientFromConfig(cfg.MetaTube), true
}

func (s *Server) handleMetaTubeSearch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Query    string `json:"query"`
		Provider string `json:"provider"`
		Fallback *bool  `json:"fallback"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "搜索请求格式错误")
		return
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		writeError(w, http.StatusBadRequest, "搜索关键词不能为空")
		return
	}
	fallback := true
	if req.Fallback != nil {
		fallback = *req.Fallback
	}

	_, mt, ok := s.loadMetaTubeClient(w, r)
	if !ok {
		return
	}
	items, err := mt.SearchMovies(r.Context(), query, strings.TrimSpace(req.Provider), fallback)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if items == nil {
		items = []metatube.MovieSearchResult{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleMetaTubeMovie(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	provider := strings.TrimSpace(q.Get("provider"))
	id := strings.TrimSpace(q.Get("id"))
	if provider == "" || id == "" {
		writeError(w, http.StatusBadRequest, "provider 与 id 不能为空")
		return
	}

	cfg, mt, ok := s.loadMetaTubeClient(w, r)
	if !ok {
		return
	}
	movie, err := mt.GetMovieInfo(r.Context(), provider, id, false)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if movie.Actors == nil {
		movie.Actors = []string{}
	}
	if movie.Genres == nil {
		movie.Genres = []string{}
	}

	number := strings.TrimSpace(movie.Number)
	meta := jav.Meta{
		Number:      number,
		Title:       movie.Title,
		Actors:      movie.Actors,
		ReleaseDate: movie.ReleaseDate,
		Studio:      movie.Maker,
		Maker:       movie.Maker,
		Label:       movie.Label,
		Series:      movie.Series,
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"movie":        movie,
		"preview_dir":  jav.RenderDir(cfg.Jav.DirTemplate, meta, cfg.Jav),
		"preview_file": jav.RenderFile(cfg.Jav.FileTemplate, meta, ".mp4", cfg.Jav),
	})
}
