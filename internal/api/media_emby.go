package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/emby"
	"github.com/go-chi/chi/v5"
)

func newEmbyClientFromAppConfig(cfg config.AppConfig) *emby.Client {
	mappings := make([]emby.PathMapping, 0, len(cfg.Emby.PathMappings))
	for _, m := range cfg.Emby.PathMappings {
		mappings = append(mappings, emby.PathMapping{
			CloudPrefix: m.CloudPrefix,
			EmbyPrefix:  m.EmbyPrefix,
		})
	}
	return emby.NewClient(emby.Options{
		Enabled:      cfg.Emby.Enabled,
		BaseURL:      strings.TrimSpace(cfg.Emby.BaseURL),
		APIKey:       strings.TrimSpace(cfg.Emby.APIKey),
		PathMappings: mappings,
		TimeoutSec:   15,
	})
}

func embyClientCacheKey(cfg config.AppConfig) string {
	var b strings.Builder
	b.WriteString(strconv.FormatBool(cfg.Emby.Enabled))
	b.WriteByte(0)
	b.WriteString(strings.TrimSpace(cfg.Emby.BaseURL))
	b.WriteByte(0)
	b.WriteString(strings.TrimSpace(cfg.Emby.APIKey))
	for _, m := range cfg.Emby.PathMappings {
		b.WriteByte(0)
		b.WriteString(m.CloudPrefix)
		b.WriteByte(0)
		b.WriteString(m.EmbyPrefix)
	}
	return b.String()
}

func (s *Server) embyClientForConfig(cfg config.AppConfig) *emby.Client {
	key := embyClientCacheKey(cfg)
	s.embyClientMu.Lock()
	defer s.embyClientMu.Unlock()
	if s.embyClient != nil && s.embyClientKey == key {
		return s.embyClient
	}
	cli := newEmbyClientFromAppConfig(cfg)
	s.embyClientKey = key
	s.embyClient = cli
	return cli
}

// handleUpdateHistoryMeta handles PATCH /api/history/{id}/meta.
func (s *Server) handleUpdateHistoryMeta(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var req struct {
		UserRating *int      `json:"user_rating"`
		UserTags   *[]string `json:"user_tags"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求参数格式错误")
		return
	}
	if req.UserRating == nil && req.UserTags == nil {
		writeError(w, http.StatusBadRequest, "请至少提供 user_rating 或 user_tags")
		return
	}
	if req.UserRating != nil && (*req.UserRating < 0 || *req.UserRating > 5) {
		writeError(w, http.StatusBadRequest, db.ErrInvalidRating.Error())
		return
	}

	updated, err := s.db.UpdateHistoryMeta(r.Context(), id, req.UserRating, req.UserTags)
	if err != nil {
		switch {
		case errors.Is(err, db.ErrInvalidRating):
			writeError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, sql.ErrNoRows):
			writeError(w, http.StatusNotFound, "历史记录不存在")
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"item": updated,
	})
}

// handleGetEmbyHome handles GET /api/emby/home.
func (s *Server) handleGetEmbyHome(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	cli := s.embyClientForConfig(cfg)
	if !cli.Configured() {
		writeJSON(w, http.StatusOK, map[string]any{
			"configured": false,
			"server_url": "",
			"views":      []emby.LibraryView{},
			"resume":     []emby.BrowseItem{},
			"sections":   []emby.HomeSection{},
		})
		return
	}

	res, err := cli.BrowseHome(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	views := res.Views
	if views == nil {
		views = []emby.LibraryView{}
	}
	resume := res.Resume
	if resume == nil {
		resume = []emby.BrowseItem{}
	}
	sections := res.Sections
	if sections == nil {
		sections = []emby.HomeSection{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"configured": true,
		"server_url": cli.BaseURL(),
		"views":      views,
		"resume":     resume,
		"sections":   sections,
	})
}

// handleBrowseEmbyLibrary handles GET /api/emby/library.
func (s *Server) handleBrowseEmbyLibrary(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	cli := s.embyClientForConfig(cfg)
	if !cli.Configured() {
		writeJSON(w, http.StatusOK, map[string]any{
			"configured": false,
			"server_url": "",
			"views":      []emby.LibraryView{},
			"items":      []emby.BrowseItem{},
			"total":      0,
		})
		return
	}

	q := r.URL.Query()
	limit := 50
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		if v, convErr := strconv.Atoi(raw); convErr == nil && v > 0 {
			limit = v
		}
	}
	start := 0
	if raw := strings.TrimSpace(q.Get("start")); raw != "" {
		if v, convErr := strconv.Atoi(raw); convErr == nil && v >= 0 {
			start = v
		}
	}

	query := emby.BrowseQuery{
		ParentID:       strings.TrimSpace(q.Get("parent_id")),
		SearchTerm:     strings.TrimSpace(q.Get("q")),
		Limit:          limit,
		StartIndex:     start,
		Mode:           strings.TrimSpace(q.Get("mode")),
		SortBy:         strings.TrimSpace(q.Get("sort_by")),
		SortOrder:      strings.TrimSpace(q.Get("sort_order")),
		Filter:         strings.TrimSpace(q.Get("filter")),
		Genre:          strings.TrimSpace(q.Get("genre")),
		NameStartsWith: strings.TrimSpace(q.Get("name_starts_with")),
		Person:         strings.TrimSpace(q.Get("person")),
	}

	ctx := r.Context()
	var (
		views    []emby.LibraryView
		viewsErr error
		res      emby.BrowseResult
		itemsErr error
		wg       sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		views, viewsErr = cli.ListViews(ctx)
	}()
	go func() {
		defer wg.Done()
		res, itemsErr = cli.BrowseItems(ctx, query)
	}()
	wg.Wait()

	if itemsErr != nil {
		writeError(w, http.StatusBadGateway, itemsErr.Error())
		return
	}
	if viewsErr != nil {
		writeError(w, http.StatusBadGateway, viewsErr.Error())
		return
	}
	if views == nil {
		views = []emby.LibraryView{}
	}
	if res.Items == nil {
		res.Items = []emby.BrowseItem{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"configured": true,
		"server_url": cli.BaseURL(),
		"views":      views,
		"items":      res.Items,
		"total":      res.Total,
	})
}

// handleGetEmbyItemDetail handles GET /api/emby/items/{id}.
func (s *Server) handleGetEmbyItemDetail(w http.ResponseWriter, r *http.Request) {
	itemID := strings.TrimSpace(chi.URLParam(r, "id"))
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cli := s.embyClientForConfig(cfg)
	if !cli.Configured() {
		writeJSON(w, http.StatusOK, map[string]any{
			"configured": false,
			"server_url": "",
			"ancestors":  []emby.AncestorNode{},
		})
		return
	}

	detail, err := cli.GetItemDetail(r.Context(), itemID)
	if err != nil {
		switch {
		case errors.Is(err, emby.ErrInvalidImageParam):
			writeError(w, http.StatusBadRequest, err.Error())
		case strings.Contains(err.Error(), "未找到"):
			writeError(w, http.StatusNotFound, err.Error())
		default:
			writeError(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	if detail.Ancestors == nil {
		detail.Ancestors = []emby.AncestorNode{}
	}
	writeJSON(w, http.StatusOK, detail)
}

// handleGetEmbyGenres handles GET /api/emby/genres.
func (s *Server) handleGetEmbyGenres(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cli := s.embyClientForConfig(cfg)
	if !cli.Configured() {
		writeJSON(w, http.StatusOK, map[string]any{
			"configured": false,
			"items":      []string{},
		})
		return
	}

	parentID := strings.TrimSpace(r.URL.Query().Get("parent_id"))
	items, err := cli.ListGenres(r.Context(), parentID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if items == nil {
		items = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"configured": true,
		"items":      items,
	})
}

// handleGetEmbyItemImage handles GET /api/emby/items/{id}/image/{kind}.
func (s *Server) handleGetEmbyItemImage(w http.ResponseWriter, r *http.Request) {
	itemID := chi.URLParam(r, "id")
	kind := chi.URLParam(r, "kind")
	if _, _, err := emby.ValidateImageParams(itemID, kind); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var maxWidth int
	if rawW := strings.TrimSpace(r.URL.Query().Get("maxWidth")); rawW != "" {
		parsedW, convErr := strconv.Atoi(rawW)
		if convErr != nil || parsedW <= 0 || parsedW > 2000 {
			writeError(w, http.StatusBadRequest, "maxWidth 参数必须为 1-2000 的正整数")
			return
		}
		maxWidth = parsedW
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cli := s.embyClientForConfig(cfg)
	if !cli.Configured() {
		writeError(w, http.StatusBadRequest, "Emby 未启用或未配置地址与 API Key")
		return
	}

	var (
		data []byte
	)
	if maxWidth > 0 {
		data, _, err = cli.FetchImageWithWidth(r.Context(), itemID, kind, maxWidth)
	} else {
		data, _, err = cli.FetchImage(r.Context(), itemID, kind)
	}
	if err != nil {
		switch {
		case errors.Is(err, emby.ErrInvalidImageParam):
			writeError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, emby.ErrImageNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		default:
			writeError(w, http.StatusBadGateway, err.Error())
		}
		return
	}

	if !writeSafeImageResponse(w, data, "private, max-age=3600") {
		writeError(w, http.StatusUnsupportedMediaType, "不支持的非栅格图片格式")
		return
	}
}
