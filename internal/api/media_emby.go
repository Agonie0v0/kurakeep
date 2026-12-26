package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/emby"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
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

func writeEmbyActionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, emby.ErrInvalidImageParam):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, emby.ErrDeleteForbidden):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, emby.ErrItemNotFound), strings.Contains(err.Error(), "未找到"):
		writeError(w, http.StatusNotFound, err.Error())
	default:
		writeError(w, http.StatusBadGateway, err.Error())
	}
}

// handleRefreshEmbyLibrary handles POST /api/emby/refresh.
func (s *Server) handleRefreshEmbyLibrary(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LibraryID string `json:"library_id"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求参数格式错误")
		return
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

	libID := strings.TrimSpace(req.LibraryID)
	if err := cli.TriggerLibraryRefresh(r.Context(), libID); err != nil {
		writeEmbyActionError(w, err)
		return
	}

	msg := "已触发 Emby 全库扫描刷新"
	if libID != "" {
		msg = "已触发指定 Emby 媒体库扫描刷新"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": msg,
	})
}

// handleSetEmbyItemPlayed handles POST /api/emby/items/{id}/played.
func (s *Server) handleSetEmbyItemPlayed(w http.ResponseWriter, r *http.Request) {
	itemID := strings.TrimSpace(chi.URLParam(r, "id"))
	var req struct {
		Played bool `json:"played"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求参数格式错误")
		return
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

	if err := cli.SetItemPlayed(r.Context(), itemID, req.Played); err != nil {
		writeEmbyActionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"item_id": itemID,
		"played":  req.Played,
	})
}

// handleSetEmbyItemFavorite handles POST /api/emby/items/{id}/favorite.
func (s *Server) handleSetEmbyItemFavorite(w http.ResponseWriter, r *http.Request) {
	itemID := strings.TrimSpace(chi.URLParam(r, "id"))
	var req struct {
		Favorite bool `json:"favorite"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求参数格式错误")
		return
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

	if err := cli.SetItemFavorite(r.Context(), itemID, req.Favorite); err != nil {
		writeEmbyActionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"item_id":  itemID,
		"favorite": req.Favorite,
	})
}

// handleRefreshEmbyItem handles POST /api/emby/items/{id}/refresh.
func (s *Server) handleRefreshEmbyItem(w http.ResponseWriter, r *http.Request) {
	itemID := strings.TrimSpace(chi.URLParam(r, "id"))
	var req struct {
		ReplaceMetadata bool `json:"replace_metadata"`
		ReplaceImages   bool `json:"replace_images"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求参数格式错误")
		return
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

	if err := cli.TriggerRefreshByID(r.Context(), itemID, req.ReplaceMetadata, req.ReplaceImages); err != nil {
		writeEmbyActionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"item_id": itemID,
	})
}

// handleDeleteEmbyItem handles DELETE /api/emby/items/{id}.
func (s *Server) handleDeleteEmbyItem(w http.ResponseWriter, r *http.Request) {
	itemID := strings.TrimSpace(chi.URLParam(r, "id"))

	var req struct {
		CleanKuraKeep     *bool `json:"clean_kurakeep"`
		DeleteCloudSource *bool `json:"delete_cloud_source"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求参数格式错误")
		return
	}

	cleanKuraKeep := true
	if req.CleanKuraKeep != nil {
		cleanKuraKeep = *req.CleanKuraKeep
	}
	deleteCloudSource := false
	if req.DeleteCloudSource != nil {
		deleteCloudSource = *req.DeleteCloudSource
	}
	q := r.URL.Query()
	if q.Has("clean_kurakeep") {
		cleanKuraKeep = parseQueryBool(q.Get("clean_kurakeep"))
	}
	if q.Has("delete_cloud_source") {
		deleteCloudSource = parseQueryBool(q.Get("delete_cloud_source"))
	}

	ctx := r.Context()
	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cli := s.embyClientForConfig(cfg)
	if !cli.Configured() {
		writeError(w, http.StatusBadRequest, "Emby 未启用或未配置地址与 API Key")
		return
	}

	// a) Best-effort fetch item detail before deleting so we have path/name for KuraKeep & cloud matching.
	var (
		embyPath string
		itemName string
		isFolder bool
	)
	if detail, dErr := cli.GetItemDetail(ctx, itemID); dErr == nil {
		embyPath = strings.TrimSpace(detail.Item.Path)
		itemName = strings.TrimSpace(detail.Item.Name)
		isFolder = detail.Item.IsFolder
	} else if errors.Is(dErr, emby.ErrInvalidImageParam) {
		writeError(w, http.StatusBadRequest, dErr.Error())
		return
	}

	// b) Native Emby deletion.
	if err := cli.DeleteItem(ctx, itemID); err != nil {
		writeEmbyActionError(w, err)
		return
	}

	warnings := make([]string, 0)
	kurakeepCleaned := 0
	cloudDeleted := false

	roots, _ := s.db.ListLibraryRoots(ctx, "", "")

	// Resolve reverse-mapped cloud path and candidate target directories.
	reverseCloudPath := ""
	if embyPath != "" {
		if mapped, ok := cli.ReverseMapEmbyPath(embyPath); ok {
			reverseCloudPath = mapped
		}
	}
	rawCandidateDirs := buildEmbyDeleteCandidateDirs(reverseCloudPath, isFolder)
	candidateDirs := make([]string, 0, len(rawCandidateDirs))
	for _, dir := range rawCandidateDirs {
		if !isProtectedCloudDeletePath(cfg, roots, dir) {
			candidateDirs = append(candidateDirs, dir)
		}
	}

	// Locate matching KuraKeep records when needed by either cleanup or cloud source deletion.
	var (
		matchedMediaItems []db.MediaItem
		matchedMediaFiles = make(map[int64][]db.MediaFile)
		matchedHistories  []db.HistoryItem
	)
	if cleanKuraKeep || deleteCloudSource {
		matchedMediaItems, matchedMediaFiles, matchedHistories = s.findKuraKeepRecordsForEmbyDelete(ctx, itemID, candidateDirs)
	}

	// c) Clean KuraKeep history, media_items, and local .strm files.
	if cleanKuraKeep {
		msg := "Emby 原生删除"
		if itemName != "" {
			msg = fmt.Sprintf("Emby 原生删除 (%s)", itemName)
		}
		for _, h := range matchedHistories {
			if strings.EqualFold(strings.TrimSpace(h.Action), "deleted_emby") {
				continue
			}
			if uErr := s.db.UpdateHistoryAction(ctx, h.ID, "deleted_emby", msg); uErr != nil {
				warnings = append(warnings, fmt.Sprintf("更新历史记录 #%d 状态失败: %v", h.ID, uErr))
			} else {
				kurakeepCleaned++
			}
		}
		for _, m := range matchedMediaItems {
			if dErr := s.db.DeleteMediaItem(ctx, m.ID); dErr != nil && !errors.Is(dErr, sql.ErrNoRows) {
				warnings = append(warnings, fmt.Sprintf("清理媒体库索引 #%d 失败: %v", m.ID, dErr))
			} else {
				kurakeepCleaned++
			}
		}
		if cfg.Strm.Enabled && strings.TrimSpace(cfg.Strm.OutputRoot) != "" {
			strmWarnings := cleanLocalStrmForEmbyDelete(cfg, embyPath, reverseCloudPath, matchedMediaItems, matchedMediaFiles, matchedHistories)
			warnings = append(warnings, strmWarnings...)
		}
	}

	// d) Optionally delete cloud storage source file or directory.
	if deleteCloudSource {
		deleted, cloudWarnings := s.deleteCloudSourceForEmbyItem(ctx, cfg, roots, reverseCloudPath, isFolder, matchedMediaItems, matchedHistories)
		cloudDeleted = deleted
		warnings = append(warnings, cloudWarnings...)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"item_id":          itemID,
		"emby_deleted":     true,
		"kurakeep_cleaned": kurakeepCleaned,
		"cloud_deleted":    cloudDeleted,
		"warnings":         warnings,
	})
}

func buildEmbyDeleteCandidateDirs(reverseCloudPath string, isFolder bool) []string {
	raw := strings.TrimSpace(reverseCloudPath)
	if raw == "" {
		return nil
	}
	norm := cleanSlashPath(raw)
	if norm == "" || norm == "/" {
		return nil
	}
	dirs := make([]string, 0, 2)
	seen := make(map[string]struct{}, 2)
	add := func(d string) {
		c := cleanSlashPath(d)
		if c == "" || c == "/" {
			return
		}
		k := strings.ToLower(c)
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		dirs = append(dirs, c)
	}
	if isFolder {
		add(norm)
	} else {
		parent := path.Dir(norm)
		if parent != "" && parent != "." && parent != "/" {
			add(parent)
		}
		add(norm)
	}
	return dirs
}

func (s *Server) findKuraKeepRecordsForEmbyDelete(
	ctx context.Context,
	embyItemID string,
	candidateDirs []string,
) ([]db.MediaItem, map[int64][]db.MediaFile, []db.HistoryItem) {
	mediaSeen := make(map[int64]struct{})
	mediaItems := make([]db.MediaItem, 0)
	mediaFiles := make(map[int64][]db.MediaFile)
	addMedia := func(it db.MediaItem) {
		if it.ID <= 0 {
			return
		}
		if _, dup := mediaSeen[it.ID]; dup {
			return
		}
		mediaSeen[it.ID] = struct{}{}
		mediaItems = append(mediaItems, it)
		if files, err := s.db.ListMediaFiles(ctx, it.ID); err == nil && len(files) > 0 {
			mediaFiles[it.ID] = files
		}
	}

	if item, err := s.db.FindMediaItemByEmbyItemID(ctx, embyItemID); err == nil && item != nil {
		addMedia(*item)
	}
	for _, dir := range candidateDirs {
		if items, err := s.db.FindMediaItemsByTargetDir(ctx, dir); err == nil {
			for _, it := range items {
				addMedia(it)
			}
		}
	}

	histSeen := make(map[int64]struct{})
	histories := make([]db.HistoryItem, 0)
	addHist := func(h db.HistoryItem) {
		if h.ID <= 0 {
			return
		}
		if _, dup := histSeen[h.ID]; dup {
			return
		}
		histSeen[h.ID] = struct{}{}
		histories = append(histories, h)
	}

	for _, m := range mediaItems {
		if m.HistoryID > 0 {
			if h, err := s.db.GetHistory(ctx, m.HistoryID); err == nil && h != nil {
				addHist(*h)
			}
		}
		if strings.TrimSpace(m.TargetDir) != "" {
			if hs, err := s.db.FindHistoryByTargetDir(ctx, m.TargetDir); err == nil {
				for _, h := range hs {
					addHist(h)
				}
			}
		}
	}
	for _, dir := range candidateDirs {
		if hs, err := s.db.FindHistoryByTargetDir(ctx, dir); err == nil {
			for _, h := range hs {
				addHist(h)
			}
		}
	}
	if liveHist, err := s.db.ListAllHistoryForExport(ctx, db.HistoryFilter{OnlyLive: true}); err == nil {
		for _, h := range liveHist {
			if strings.TrimSpace(h.EmbyItemID) == embyItemID {
				addHist(h)
			}
		}
	}
	return mediaItems, mediaFiles, histories
}

func cleanLocalStrmForEmbyDelete(
	cfg config.AppConfig,
	embyPath, reverseCloudPath string,
	mediaItems []db.MediaItem,
	mediaFiles map[int64][]db.MediaFile,
	histories []db.HistoryItem,
) []string {
	outputRoot := strings.TrimSpace(cfg.EffectiveStrmOutputRoot())
	if outputRoot == "" {
		return nil
	}
	absRoot, err := strm.ResolveOutputRoot(cfg)
	if err != nil {
		var absErr error
		absRoot, absErr = filepath.Abs(outputRoot)
		if absErr != nil {
			return []string{"解析本地 STRM 输出目录失败: " + absErr.Error()}
		}
		absRoot = filepath.Clean(absRoot)
	}

	var warnings []string
	removedDirs := make(map[string]struct{})
	removeStrmFile := func(targetAbs string) {
		rel, rErr := filepath.Rel(absRoot, targetAbs)
		if rErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return
		}
		safeTarget, sErr := strm.SafeJoinUnderRoot(absRoot, filepath.ToSlash(rel))
		if sErr != nil {
			return
		}
		if !strings.EqualFold(filepath.Ext(safeTarget), ".strm") {
			return
		}
		if err := os.Remove(safeTarget); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				warnings = append(warnings, fmt.Sprintf("清理本地 STRM 文件失败 (%s): %v", filepath.Base(safeTarget), err))
			}
			return
		}
		removedDirs[filepath.Dir(safeTarget)] = struct{}{}
	}

	// 1. Direct match when embyPath itself points to a .strm file inside outputRoot.
	if embyPath != "" && strings.EqualFold(filepath.Ext(embyPath), ".strm") {
		if candAbs, aErr := filepath.Abs(embyPath); aErr == nil {
			removeStrmFile(filepath.Clean(candAbs))
		}
	}

	// 2. Match via STRM layout mapping for matched media_items, histories, and reverseCloudPath.
	cleanForTarget := func(categoryID, targetDir string, videoNames []string) {
		if strings.TrimSpace(targetDir) == "" || len(videoNames) == 0 {
			return
		}
		relDir, rErr := strm.ResolveCloudTargetRelDir(cfg, categoryID, targetDir, "")
		if rErr != nil || strings.TrimSpace(relDir) == "" {
			return
		}
		for _, vn := range videoNames {
			strmName := strm.StrmFileNameForVideo(vn)
			if strmName == "" {
				continue
			}
			fullPath, jErr := strm.SafeJoinUnderRoot(absRoot, relDir+"/"+strmName)
			if jErr != nil {
				continue
			}
			removeStrmFile(fullPath)
		}
	}

	for _, m := range mediaItems {
		names := make([]string, 0, len(mediaFiles[m.ID])+1)
		for _, f := range mediaFiles[m.ID] {
			if strings.TrimSpace(f.FileName) != "" {
				names = append(names, f.FileName)
			}
		}
		if len(names) == 0 && embyPath != "" {
			names = append(names, path.Base(strings.ReplaceAll(embyPath, `\`, "/")))
		}
		cleanForTarget(m.CategoryID, m.TargetDir, names)
	}
	for _, h := range histories {
		names := make([]string, 0, len(h.KeptFiles)+1)
		names = append(names, h.KeptFiles...)
		if len(names) == 0 && embyPath != "" {
			names = append(names, path.Base(strings.ReplaceAll(embyPath, `\`, "/")))
		}
		cleanForTarget(h.MediaType, h.TargetDir, names)
	}
	if reverseCloudPath != "" {
		norm := cleanSlashPath(reverseCloudPath)
		parent := path.Dir(norm)
		base := path.Base(norm)
		if parent != "" && parent != "." && parent != "/" && base != "" && base != "." && base != "/" {
			cleanForTarget("", parent, []string{base})
		}
	}

	// Best-effort remove newly emptied leaf directories strictly inside absRoot.
	for dir := range removedDirs {
		rel, rErr := filepath.Rel(absRoot, dir)
		if rErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		_ = os.Remove(dir)
	}
	return warnings
}

func hasUnsafeCloudSegment(p string) bool {
	if strings.ContainsRune(p, '\x00') {
		return true
	}
	norm := strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

func isProtectedCloudDeletePath(cfg config.AppConfig, roots []db.LibraryRoot, candidate string) bool {
	raw := strings.TrimSpace(candidate)
	if raw == "" || raw == "/" || raw == `\` || raw == "0" || hasUnsafeCloudSegment(raw) {
		return true
	}
	norm := cleanSlashPath(raw)
	if norm == "" || norm == "/" {
		return true
	}
	// Reject Windows drive root (e.g. "C:" or "C:/").
	if len(raw) >= 2 && raw[1] == ':' && strings.Trim(strings.ReplaceAll(raw[2:], `\`, "/"), "/") == "" {
		return true
	}
	if strings.Contains(strings.ToLower(norm), "/.kurakeep_recycle") {
		return true
	}

	protected := make([]string, 0, len(cfg.Categories)*2+len(roots)+len(cfg.Emby.PathMappings)+8)
	addProtected := func(p string) {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			return
		}
		c := cleanSlashPath(trimmed)
		if c != "" && c != "/" {
			protected = append(protected, strings.ToLower(c))
		}
	}
	addProtected(cfg.MixedInbox)
	addProtected(cfg.JavInbox)
	addProtected(cfg.CnInbox)
	addProtected(cfg.JavLibrary)
	addProtected(cfg.CnLibrary)
	addProtected(cfg.LocalRoot)
	for _, cat := range cfg.Categories {
		addProtected(cat.LibraryDir)
		addProtected(cat.InboxDir)
	}
	for _, extra := range cfg.Strm.ExtraSyncDirs {
		addProtected(extra.CloudDir)
	}
	for _, rt := range roots {
		addProtected(rt.RootPath)
	}
	for _, pm := range cfg.Emby.PathMappings {
		addProtected(pm.CloudPrefix)
	}

	lowerNorm := strings.ToLower(norm)
	for _, p := range protected {
		if lowerNorm == p {
			return true
		}
	}
	return false
}

func stripFileExtLower(name string) string {
	base := path.Base(strings.ReplaceAll(strings.TrimSpace(name), `\`, "/"))
	if idx := strings.LastIndex(base, "."); idx > 0 {
		return strings.ToLower(base[:idx])
	}
	return strings.ToLower(base)
}

func (s *Server) deleteCloudSourceForEmbyItem(
	ctx context.Context,
	cfg config.AppConfig,
	roots []db.LibraryRoot,
	reverseCloudPath string,
	isFolder bool,
	mediaItems []db.MediaItem,
	histories []db.HistoryItem,
) (bool, []string) {

	// Determine deletion targets from matched KuraKeep records first, then reverse-mapped Emby path.
	type cloudTarget struct {
		path  string
		dirID string
		isDir bool
	}
	var targets []cloudTarget
	seenTarget := make(map[string]struct{})
	addTarget := func(p, dirID string, dirFlag bool) {
		p = strings.TrimSpace(p)
		dirID = strings.TrimSpace(dirID)
		if p == "" {
			return
		}
		k := strings.ToLower(cleanSlashPath(p))
		if _, dup := seenTarget[k]; dup {
			return
		}
		seenTarget[k] = struct{}{}
		targets = append(targets, cloudTarget{path: p, dirID: dirID, isDir: dirFlag})
	}

	for _, m := range mediaItems {
		addTarget(m.TargetDir, m.TargetDirID, true)
	}
	for _, h := range histories {
		addTarget(h.TargetDir, h.TargetDirID, true)
	}
	if len(targets) == 0 && strings.TrimSpace(reverseCloudPath) != "" {
		addTarget(reverseCloudPath, "", isFolder)
	}

	if len(targets) == 0 {
		return false, []string{"未找到可关联的云盘源路径（请检查 Emby 路径映射或 KuraKeep 索引记录）"}
	}

	client, err := s.engine.NewStorageClient(cfg)
	if err != nil {
		return false, []string{"初始化云盘存储客户端失败: " + err.Error()}
	}
	if closer, ok := client.(io.Closer); ok {
		defer closer.Close()
	}

	pacer := storage.NewPacer(0, 0, 0, false, nil)
	var warnings []string
	deletedAny := false

	for _, t := range targets {
		if isProtectedCloudDeletePath(cfg, roots, t.path) {
			warnings = append(warnings, fmt.Sprintf("安全防护已拦截受保护目录或根目录删除: %s", t.path))
			continue
		}

		if t.isDir {
			targetID := t.dirID
			if targetID == "" {
				resolved, rErr := client.ResolveDir(ctx, t.path)
				if rErr != nil {
					warnings = append(warnings, fmt.Sprintf("解析云盘目录失败 (%s): %v", t.path, rErr))
					continue
				}
				targetID = strings.TrimSpace(resolved)
			}
			if targetID == "" || targetID == "/" || targetID == "0" {
				warnings = append(warnings, fmt.Sprintf("安全防护已拦截空或根目录 ID 删除: %s", t.path))
				continue
			}
			if err := client.Delete(ctx, []string{targetID}, pacer, "Emby 删除联动清理云盘目录: "+t.path); err != nil {
				warnings = append(warnings, fmt.Sprintf("删除云盘目录失败 (%s): %v", t.path, err))
				continue
			}
			deletedAny = true
			continue
		}

		// File-level deletion from reverse-mapped path.
		normFile := cleanSlashPath(t.path)
		parentDir := path.Dir(normFile)
		baseName := path.Base(normFile)
		if parentDir == "" || parentDir == "." || baseName == "" || baseName == "." || baseName == "/" {
			warnings = append(warnings, fmt.Sprintf("无效的云盘文件路径: %s", t.path))
			continue
		}
		parentID, rErr := client.ResolveDir(ctx, parentDir)
		if rErr != nil {
			warnings = append(warnings, fmt.Sprintf("解析云盘父目录失败 (%s): %v", parentDir, rErr))
			continue
		}
		entries, lErr := client.ListDir(ctx, parentID)
		if lErr != nil {
			warnings = append(warnings, fmt.Sprintf("列举云盘目录失败 (%s): %v", parentDir, lErr))
			continue
		}
		wantStem := stripFileExtLower(baseName)
		isStrm := strings.EqualFold(path.Ext(baseName), ".strm")
		var deleteIDs []string
		for _, ent := range entries {
			if ent.IsDir || strings.TrimSpace(ent.ID) == "" {
				continue
			}
			if strings.EqualFold(ent.Name, baseName) || (isStrm && wantStem != "" && stripFileExtLower(ent.Name) == wantStem) {
				deleteIDs = append(deleteIDs, ent.ID)
			}
		}
		if len(deleteIDs) == 0 {
			warnings = append(warnings, fmt.Sprintf("云盘目录 %s 中未找到对应源文件: %s", parentDir, baseName))
			continue
		}
		if err := client.Delete(ctx, deleteIDs, pacer, "Emby 删除联动清理云盘源文件: "+t.path); err != nil {
			warnings = append(warnings, fmt.Sprintf("删除云盘源文件失败 (%s): %v", t.path, err))
			continue
		}
		deletedAny = true
	}

	return deletedAny, warnings
}
