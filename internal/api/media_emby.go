package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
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
	case errors.Is(err, emby.ErrItemNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, emby.ErrDeleteRequiresUserContext), errors.Is(err, emby.ErrDeleteReadOnly):
		writeError(w, http.StatusBadGateway, err.Error())
	case strings.Contains(err.Error(), "未找到对应的 Emby"):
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

	// a) Best-effort fetch item detail before deleting so we have path/name/type/parent/ancestors for guardrails & matching.
	var (
		embyPath  string
		itemName  string
		itemType  string
		parentID  string
		isFolder  bool
		ancestors []emby.AncestorNode
	)
	if detail, dErr := cli.GetItemDetail(ctx, itemID); dErr == nil {
		embyPath = strings.TrimSpace(detail.Item.Path)
		itemName = strings.TrimSpace(detail.Item.Name)
		itemType = strings.TrimSpace(detail.Item.Type)
		parentID = strings.TrimSpace(detail.Item.ParentID)
		isFolder = detail.Item.IsFolder
		ancestors = detail.Ancestors
	} else if errors.Is(dErr, emby.ErrInvalidImageParam) {
		writeError(w, http.StatusBadRequest, dErr.Error())
		return
	}

	// Block deleting top-level Emby library views (CollectionFolder / UserView) before touching Emby.
	if strings.EqualFold(itemType, "CollectionFolder") || strings.EqualFold(itemType, "UserView") {
		writeError(w, http.StatusBadRequest, "不支持直接删除 Emby 顶层媒体分库，请在 Emby 后台管理分库设置")
		return
	}

	isContainer := isFolder || isEmbyContainerType(itemType)

	// b) Native Emby deletion; fall back to KuraKeep-managed deletion when allowed.
	embyErr := cli.DeleteItem(ctx, itemID)
	canFallback := embyErr != nil &&
		!errors.Is(embyErr, emby.ErrInvalidImageParam) &&
		!errors.Is(embyErr, emby.ErrItemNotFound) &&
		(cleanKuraKeep || deleteCloudSource)
	if embyErr != nil && !canFallback {
		writeEmbyActionError(w, embyErr)
		return
	}

	warnings := make([]string, 0)
	kurakeepCleaned := 0
	strmDeleted := 0
	cloudDeleted := false
	embyRefreshTriggered := false

	roots, _ := s.db.ListLibraryRoots(ctx, "", "")

	// Resolve reverse-mapped cloud path and candidate target directories.
	reverseCloudPath := ""
	if embyPath != "" {
		if mapped, ok := cli.ReverseMapEmbyPath(embyPath); ok {
			reverseCloudPath = mapped
		} else if inferred, ok := inferCloudPathByEmbyTail(cfg, embyPath); ok {
			reverseCloudPath = inferred
		}
	}
	rawCandidateDirs := buildEmbyDeleteCandidateDirs(reverseCloudPath, isContainer)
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
		sharedCloudDirs   = make(map[string]bool)
	)
	if cleanKuraKeep || deleteCloudSource {
		matchedMediaItems, matchedMediaFiles, matchedHistories = s.findKuraKeepRecordsForEmbyDelete(
			ctx, itemID, embyPath, reverseCloudPath, candidateDirs, isContainer,
		)
	}

	// Pre-check whether any matched target_dir is shared by other KuraKeep records BEFORE deleting matchedMediaItems.
	if deleteCloudSource && !isContainer {
		markShared := func(dir string) {
			norm := strings.ToLower(cleanSlashPath(dir))
			if norm != "" && norm != "/" {
				sharedCloudDirs[norm] = true
			}
		}
		for _, m := range matchedMediaItems {
			if cnt, cErr := s.db.CountOtherMediaItemsInDir(ctx, m.ID, m.TargetDir, m.TargetDirID); cErr == nil && cnt > 0 {
				markShared(m.TargetDir)
			}
			if countDistinctVideoNames(collectMediaFileNames(matchedMediaFiles[m.ID])) > 1 {
				markShared(m.TargetDir)
			}
		}
		for _, h := range matchedHistories {
			if countDistinctVideoNames(h.KeptFiles) > 1 {
				markShared(h.TargetDir)
			}
		}
	}

	cleanKuraKeepDB := func(prefix string) {
		msg := prefix
		if itemName != "" {
			msg = fmt.Sprintf("%s (%s)", prefix, itemName)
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
	}

	if embyErr == nil {
		// c) Clean KuraKeep history, media_items, and local .strm files.
		if cleanKuraKeep {
			cleanKuraKeepDB("Emby 原生删除")
			if cfg.Strm.Enabled && strings.TrimSpace(cfg.EffectiveStrmOutputRoot()) != "" {
				nDeleted, strmWarnings := cleanLocalStrmForEmbyDelete(
					cfg, embyPath, reverseCloudPath, isContainer,
					matchedMediaItems, matchedMediaFiles, matchedHistories,
				)
				strmDeleted += nDeleted
				warnings = append(warnings, strmWarnings...)
			}
		}

		// d) Optionally delete cloud storage source file or directory.
		if deleteCloudSource {
			deleted, cloudWarnings := s.deleteCloudSourceForEmbyItem(
				ctx, cfg, roots, embyPath, reverseCloudPath, isContainer,
				sharedCloudDirs, matchedMediaItems, matchedMediaFiles, matchedHistories,
			)
			cloudDeleted = deleted
			warnings = append(warnings, cloudWarnings...)
		}
	} else {
		// KuraKeep-managed fallback: remove underlying local STRM / cloud source FIRST so we never
		// claim success or wipe KuraKeep DB indexes if no underlying media files were actually removed.
		if cleanKuraKeep && cfg.Strm.Enabled && strings.TrimSpace(cfg.EffectiveStrmOutputRoot()) != "" {
			nDeleted, strmWarnings := cleanLocalStrmForEmbyDelete(
				cfg, embyPath, reverseCloudPath, isContainer,
				matchedMediaItems, matchedMediaFiles, matchedHistories,
			)
			strmDeleted += nDeleted
			warnings = append(warnings, strmWarnings...)
		}
		if deleteCloudSource {
			deleted, cloudWarnings := s.deleteCloudSourceForEmbyItem(
				ctx, cfg, roots, embyPath, reverseCloudPath, isContainer,
				sharedCloudDirs, matchedMediaItems, matchedMediaFiles, matchedHistories,
			)
			cloudDeleted = deleted
			warnings = append(warnings, cloudWarnings...)
		}

		if strmDeleted == 0 && !cloudDeleted {
			detailMsg := "且未匹配到可删除的本地 STRM 或云盘源路径，请检查 STRM 配置或 Emby 路径映射"
			if len(warnings) > 0 {
				detailMsg += "（" + strings.Join(warnings, "；") + "）"
			}
			writeEmbyActionError(w, fmt.Errorf("%w；%s", embyErr, detailMsg))
			return
		}

		if cleanKuraKeep {
			cleanKuraKeepDB("KuraKeep 托管删除")
		}

		// Trigger Emby media update notification and scoped/full library scan so Emby drops the removed item.
		if embyPath != "" {
			if nErr := cli.NotifyMediaUpdated(ctx, embyPath, "Deleted"); nErr == nil {
				embyRefreshTriggered = true
			}
		}
		refreshed := false
		var lastRefreshErr error
		if parentID != "" {
			if rErr := cli.TriggerLibraryRefresh(ctx, parentID); rErr == nil {
				refreshed = true
			} else {
				lastRefreshErr = rErr
			}
		}
		if !refreshed {
			for _, anc := range ancestors {
				ancID := strings.TrimSpace(anc.ID)
				if ancID == "" || ancID == parentID {
					continue
				}
				if strings.EqualFold(strings.TrimSpace(anc.Type), "CollectionFolder") {
					if rErr := cli.TriggerLibraryRefresh(ctx, ancID); rErr == nil {
						refreshed = true
						break
					} else {
						lastRefreshErr = rErr
					}
				}
			}
		}
		if !refreshed {
			if rErr := cli.TriggerLibraryRefresh(ctx, ""); rErr == nil {
				refreshed = true
			} else {
				lastRefreshErr = rErr
			}
		}
		if refreshed {
			embyRefreshTriggered = true
		} else if lastRefreshErr != nil {
			warnings = append(warnings, fmt.Sprintf("触发 Emby 扫库刷新失败: %v", lastRefreshErr))
		}

		fallbackNote := "Emby 原生删除受限，已改由 KuraKeep 删除对应文件并触发 Emby 扫库移除"
		if !embyRefreshTriggered {
			fallbackNote = "Emby 原生删除受限，已改由 KuraKeep 删除对应文件（触发 Emby 扫库未成功，请手动刷新媒体库）"
		}
		warnings = append([]string{fallbackNote}, warnings...)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                     true,
		"item_id":                itemID,
		"emby_deleted":           embyErr == nil,
		"emby_refresh_triggered": embyRefreshTriggered,
		"strm_deleted":           strmDeleted,
		"kurakeep_cleaned":       kurakeepCleaned,
		"cloud_deleted":          cloudDeleted,
		"warnings":               warnings,
	})
}

func parseStreamSeekSec(raw string) float64 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0
	}
	v, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	return v
}

func sanitizeEmbyStreamErrSnippet(raw, apiKey string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	for _, marker := range []string{"<!doctype html", "<html", "<head", "<body", "<script", "<style"} {
		if strings.Contains(lower, marker) {
			return ""
		}
	}
	cleaned := html.UnescapeString(trimmed)
	if key := strings.TrimSpace(apiKey); key != "" {
		cleaned = strings.ReplaceAll(cleaned, key, "***")
	}
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	runes := []rune(cleaned)
	if len(runes) > 160 {
		return string(runes[:157]) + "..."
	}
	return cleaned
}

// handleStreamEmbyItem handles GET /api/emby/items/{id}/stream.
func (s *Server) handleStreamEmbyItem(w http.ResponseWriter, r *http.Request) {
	itemID := strings.TrimSpace(chi.URLParam(r, "id"))
	if _, _, err := emby.ValidateImageParams(itemID, "Primary"); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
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

	// Path 1: Prefer KuraKeep local/cloud direct stream when matched to a unique playable media_item.
	var triedMediaID int64
	if item, mErr := s.db.FindMediaItemByEmbyItemID(ctx, itemID); mErr == nil && item != nil && item.ID > 0 {
		triedMediaID = item.ID
		if s.tryServeMediaItemStream(w, r, item.ID) {
			return
		}
	}

	if detail, dErr := cli.GetItemDetail(ctx, itemID); dErr == nil {
		if detail.Item.IsFolder ||
			isEmbyContainerType(detail.Item.Type) ||
			strings.EqualFold(detail.Item.Type, "CollectionFolder") ||
			strings.EqualFold(detail.Item.Type, "UserView") {
			writeError(w, http.StatusBadRequest, "暂不支持直接播放文件夹或剧集容器，请选择具体影片或单集")
			return
		}
		if embyPath := strings.TrimSpace(detail.Item.Path); embyPath != "" {
			reverseCloudPath := ""
			if mapped, ok := cli.ReverseMapEmbyPath(embyPath); ok {
				reverseCloudPath = mapped
			} else if inferred, ok := inferCloudPathByEmbyTail(cfg, embyPath); ok {
				reverseCloudPath = inferred
			}
			candidateDirs := buildEmbyDeleteCandidateDirs(reverseCloudPath, false)
			matchedMediaItems, _, _ := s.findKuraKeepRecordsForEmbyDelete(
				ctx, itemID, embyPath, reverseCloudPath, candidateDirs, false,
			)
			if len(matchedMediaItems) == 1 && matchedMediaItems[0].ID > 0 && matchedMediaItems[0].ID != triedMediaID {
				if s.tryServeMediaItemStream(w, r, matchedMediaItems[0].ID) {
					return
				}
			}
		}
	} else if errors.Is(dErr, emby.ErrInvalidImageParam) {
		writeError(w, http.StatusBadRequest, dErr.Error())
		return
	}

	// Path 2: Fallback transparent proxy to Emby native video stream.
	s.proxyEmbyVideoStream(w, r, cfg, cli, itemID)
}

func (s *Server) proxyEmbyVideoStream(w http.ResponseWriter, r *http.Request, cfg config.AppConfig, cli *emby.Client, itemID string) {
	q := r.URL.Query()
	transcode := parseQueryBool(q.Get("transcode"))
	seekSec := parseStreamSeekSec(q.Get("seek"))

	resp, err := cli.OpenVideoStream(r.Context(), itemID, transcode, seekSec, r.Header.Get("Range"), r.Header.Get("If-Range"))
	if err != nil {
		writeEmbyActionError(w, err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		snippetRaw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		status := resp.StatusCode
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		msg := fmt.Sprintf("Emby 视频流响应异常 (HTTP %d)", resp.StatusCode)
		switch resp.StatusCode {
		case http.StatusNotFound:
			msg = "未找到对应的 Emby 视频流"
		case http.StatusUnauthorized, http.StatusForbidden:
			msg = "Emby 拒绝访问该视频流，请检查 API Key 权限"
		case http.StatusRequestedRangeNotSatisfiable:
			if cr := resp.Header.Get("Content-Range"); cr != "" {
				w.Header().Set("Content-Range", cr)
			}
			msg = "请求的视频分片范围无效"
		default:
			if s := sanitizeEmbyStreamErrSnippet(string(snippetRaw), cfg.Emby.APIKey); s != "" {
				msg = fmt.Sprintf("Emby 视频流响应异常 (HTTP %d): %s", resp.StatusCode, s)
			}
		}
		writeError(w, status, msg)
		return
	}

	for _, hdr := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if v := resp.Header.Get(hdr); v != "" {
			w.Header().Set(hdr, v)
		}
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "video/mp4")
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func isEmbyContainerType(itemType string) bool {
	switch strings.ToLower(strings.TrimSpace(itemType)) {
	case "folder", "series", "season", "boxset":
		return true
	default:
		return false
	}
}

func buildEmbyDeleteCandidateDirs(reverseCloudPath string, isContainer bool) []string {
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
	if isContainer {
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

func embyDeleteHintStem(embyPath, reverseCloudPath string) string {
	for _, raw := range []string{reverseCloudPath, embyPath} {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		base := path.Base(strings.ReplaceAll(trimmed, `\`, "/"))
		if base != "" && base != "." && base != "/" {
			if stem := stripFileExtLower(base); stem != "" {
				return stem
			}
		}
	}
	return ""
}

func mediaItemMatchesEmbyHint(m db.MediaItem, files []db.MediaFile, embyItemID, wantStem string) bool {
	if embyItemID != "" && strings.EqualFold(strings.TrimSpace(m.EmbyItemID), embyItemID) {
		return true
	}
	if wantStem == "" {
		return false
	}
	for _, f := range files {
		if strings.TrimSpace(f.FileName) != "" && stripFileExtLower(f.FileName) == wantStem {
			return true
		}
		if strings.TrimSpace(f.FilePath) != "" && stripFileExtLower(f.FilePath) == wantStem {
			return true
		}
	}
	if num := strings.TrimSpace(m.Number); num != "" && strings.EqualFold(num, wantStem) {
		return true
	}
	if title := strings.TrimSpace(m.Title); title != "" && stripFileExtLower(title) == wantStem {
		return true
	}
	return false
}

func historyMatchesEmbyHint(h db.HistoryItem, matchedHistIDs map[int64]struct{}, embyItemID, wantStem string) bool {
	if _, ok := matchedHistIDs[h.ID]; ok {
		return true
	}
	if embyItemID != "" && strings.EqualFold(strings.TrimSpace(h.EmbyItemID), embyItemID) {
		return true
	}
	if wantStem == "" {
		return false
	}
	for _, kf := range h.KeptFiles {
		if strings.TrimSpace(kf) != "" && stripFileExtLower(kf) == wantStem {
			return true
		}
	}
	if strings.TrimSpace(h.OriginalName) != "" && stripFileExtLower(h.OriginalName) == wantStem {
		return true
	}
	if num := strings.TrimSpace(h.JavNumber); num != "" && strings.EqualFold(num, wantStem) {
		return true
	}
	return false
}

func (s *Server) findKuraKeepRecordsForEmbyDelete(
	ctx context.Context,
	embyItemID string,
	embyPath string,
	reverseCloudPath string,
	candidateDirs []string,
	isContainer bool,
) ([]db.MediaItem, map[int64][]db.MediaFile, []db.HistoryItem) {
	mediaSeen := make(map[int64]struct{})
	mediaItems := make([]db.MediaItem, 0)
	mediaFiles := make(map[int64][]db.MediaFile)
	addMediaWithFiles := func(it db.MediaItem, files []db.MediaFile) {
		if it.ID <= 0 {
			return
		}
		if _, dup := mediaSeen[it.ID]; dup {
			return
		}
		mediaSeen[it.ID] = struct{}{}
		mediaItems = append(mediaItems, it)
		if files == nil {
			if loaded, err := s.db.ListMediaFiles(ctx, it.ID); err == nil && len(loaded) > 0 {
				files = loaded
			}
		}
		if len(files) > 0 {
			mediaFiles[it.ID] = files
		}
	}

	wantStem := ""
	if !isContainer {
		wantStem = embyDeleteHintStem(embyPath, reverseCloudPath)
	}

	if item, err := s.db.FindMediaItemByEmbyItemID(ctx, embyItemID); err == nil && item != nil {
		addMediaWithFiles(*item, nil)
	}

	sharedDirLookup := make(map[string]bool)
	for _, dir := range candidateDirs {
		if isContainer {
			if items, err := s.db.FindMediaItemsUnderTargetDir(ctx, dir); err == nil {
				for _, it := range items {
					addMediaWithFiles(it, nil)
				}
			}
			continue
		}
		items, err := s.db.FindMediaItemsByTargetDir(ctx, dir)
		if err != nil || len(items) == 0 {
			continue
		}
		if len(items) == 1 {
			it := items[0]
			itEmbyID := strings.TrimSpace(it.EmbyItemID)
			if itEmbyID == "" || strings.EqualFold(itEmbyID, embyItemID) {
				addMediaWithFiles(it, nil)
			} else {
				files, _ := s.db.ListMediaFiles(ctx, it.ID)
				if mediaItemMatchesEmbyHint(it, files, embyItemID, wantStem) {
					addMediaWithFiles(it, files)
				}
			}
			continue
		}
		// Multiple media_items share this directory: match only the deleted item to avoid removing siblings.
		sharedDirLookup[strings.ToLower(cleanSlashPath(dir))] = true
		for _, it := range items {
			files, _ := s.db.ListMediaFiles(ctx, it.ID)
			if mediaItemMatchesEmbyHint(it, files, embyItemID, wantStem) {
				addMediaWithFiles(it, files)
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

	matchedHistIDs := make(map[int64]struct{}, len(mediaItems))
	for _, m := range mediaItems {
		if m.HistoryID > 0 {
			matchedHistIDs[m.HistoryID] = struct{}{}
			if h, err := s.db.GetHistory(ctx, m.HistoryID); err == nil && h != nil {
				addHist(*h)
			}
		}
	}

	addFilteredHistoriesForDir := func(dir string, hs []db.HistoryItem) {
		if len(hs) == 0 {
			return
		}
		if isContainer {
			for _, h := range hs {
				addHist(h)
			}
			return
		}
		normKey := strings.ToLower(cleanSlashPath(dir))
		isShared := sharedDirLookup[normKey] || len(hs) > 1
		if !isShared && len(hs) == 1 {
			hEmbyID := strings.TrimSpace(hs[0].EmbyItemID)
			if hEmbyID == "" || strings.EqualFold(hEmbyID, embyItemID) {
				addHist(hs[0])
				return
			}
		}
		for _, h := range hs {
			if historyMatchesEmbyHint(h, matchedHistIDs, embyItemID, wantStem) {
				addHist(h)
			}
		}
	}

	for _, m := range mediaItems {
		if strings.TrimSpace(m.TargetDir) != "" {
			if !isContainer {
				if cnt, cErr := s.db.CountOtherMediaItemsInDir(ctx, m.ID, m.TargetDir, m.TargetDirID); cErr == nil && cnt > 0 {
					sharedDirLookup[strings.ToLower(cleanSlashPath(m.TargetDir))] = true
				}
			}
			if hs, err := s.db.FindHistoryByTargetDir(ctx, m.TargetDir); err == nil {
				addFilteredHistoriesForDir(m.TargetDir, hs)
			}
		}
	}
	for _, dir := range candidateDirs {
		if isContainer {
			if hs, err := s.db.FindHistoryUnderTargetDir(ctx, dir); err == nil {
				for _, h := range hs {
					addHist(h)
				}
			}
		} else {
			if hs, err := s.db.FindHistoryByTargetDir(ctx, dir); err == nil {
				addFilteredHistoriesForDir(dir, hs)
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

// isProtectedLocalStrmDir guards against deleting OutputRoot itself, outside paths, symlink escapes,
// configured category/extra/prefix root folders, or top-level (depth < 2) library folders in non-flat layouts.
func isProtectedLocalStrmDir(cfg config.AppConfig, absRoot, targetAbs string) bool {
	cleanRoot := filepath.Clean(strings.TrimSpace(absRoot))
	cleanTarget := filepath.Clean(strings.TrimSpace(targetAbs))
	if cleanRoot == "" || cleanTarget == "" {
		return true
	}

	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return true
	}
	relSlash := strings.Trim(filepath.ToSlash(rel), "/")
	if relSlash == "" || relSlash == "." {
		return true
	}
	if _, sErr := strm.SafeJoinUnderRoot(cleanRoot, relSlash); sErr != nil {
		return true
	}

	protectedRels := make(map[string]struct{})
	addProtectedRel := func(raw string) {
		trimmed := strings.Trim(strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/"), "/")
		if trimmed == "" || trimmed == "." {
			return
		}
		cleaned := strings.Trim(path.Clean("/"+trimmed), "/")
		if cleaned == "" || cleaned == "." {
			return
		}
		protectedRels[strings.ToLower(cleaned)] = struct{}{}
	}

	for _, cat := range cfg.Categories {
		addProtectedRel(cat.ID)
		addProtectedRel(cat.Name)
		addProtectedRel(strm.CategorySubdirName(cfg, cat.ID))
		if lib := strings.TrimSpace(cat.LibraryDir); lib != "" {
			normLib := cleanSlashPath(lib)
			if base := path.Base(normLib); base != "" && base != "/" && base != "." {
				addProtectedRel(base)
			}
			if rDir, rErr := strm.ResolveCloudTargetRelDir(cfg, cat.ID, normLib, ""); rErr == nil {
				addProtectedRel(rDir)
			}
		}
	}
	if lib := strings.TrimSpace(cfg.JavLibrary); lib != "" {
		normLib := cleanSlashPath(lib)
		if base := path.Base(normLib); base != "" && base != "/" && base != "." {
			addProtectedRel(base)
		}
		if rDir, rErr := strm.ResolveCloudTargetRelDir(cfg, "jav", normLib, ""); rErr == nil {
			addProtectedRel(rDir)
		}
	}
	if lib := strings.TrimSpace(cfg.CnLibrary); lib != "" {
		normLib := cleanSlashPath(lib)
		if base := path.Base(normLib); base != "" && base != "/" && base != "." {
			addProtectedRel(base)
		}
		if rDir, rErr := strm.ResolveCloudTargetRelDir(cfg, "cn", normLib, ""); rErr == nil {
			addProtectedRel(rDir)
		}
	}
	for _, extra := range cfg.Strm.ExtraSyncDirs {
		addProtectedRel(extra.LocalSubdir)
		if extraDir := strings.TrimSpace(extra.CloudDir); extraDir != "" {
			normExtra := cleanSlashPath(extraDir)
			if base := path.Base(normExtra); base != "" && base != "/" && base != "." {
				addProtectedRel(base)
			}
			if rDir, rErr := strm.ResolveCloudTargetRelDir(cfg, "", normExtra, ""); rErr == nil {
				addProtectedRel(rDir)
			}
		}
	}
	for _, rule := range cfg.Strm.PrefixRules {
		addProtectedRel(rule.LocalSubdir)
	}

	lowerRel := strings.ToLower(relSlash)
	for p := range protectedRels {
		if lowerRel == p || strings.HasPrefix(p, lowerRel+"/") {
			return true
		}
	}

	segs := strings.Split(relSlash, "/")
	layoutMode := strings.ToLower(strings.TrimSpace(cfg.Strm.LayoutMode))
	if layoutMode != config.StrmLayoutFlatLegacy && len(segs) < 2 {
		return true
	}

	return false
}

type embyTailPrefixRule struct {
	matchSegs     []string
	canonSegs     []string
	cloudDir      string
	cloudEligible bool
	priority      int
}

func splitCleanedPathSegments(raw string) []string {
	if strings.TrimSpace(raw) == "" || hasUnsafeCloudSegment(raw) {
		return nil
	}
	norm := strings.Trim(cleanSlashPath(raw), "/")
	if norm == "" {
		return nil
	}
	parts := strings.Split(norm, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" && p != "." {
			out = append(out, p)
		}
	}
	return out
}

func collectKnownEmbyTailPrefixes(cfg config.AppConfig) []embyTailPrefixRule {
	var rules []embyTailPrefixRule
	seen := make(map[string]struct{})
	addRule := func(matchRaw, canonRaw, cloudDir string, cloudEligible bool, prio int) {
		mSegs := splitCleanedPathSegments(matchRaw)
		if len(mSegs) == 0 {
			return
		}
		cSegs := splitCleanedPathSegments(canonRaw)
		normCloud := ""
		if strings.TrimSpace(cloudDir) != "" && !hasUnsafeCloudSegment(cloudDir) {
			c := cleanSlashPath(cloudDir)
			if c != "" && c != "/" {
				normCloud = c
			}
		}
		key := strings.ToLower(strings.Join(mSegs, "/")) + "\x00" + strings.ToLower(strings.Join(cSegs, "/")) + "\x00" + strings.ToLower(normCloud)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		rules = append(rules, embyTailPrefixRule{
			matchSegs:     mSegs,
			canonSegs:     cSegs,
			cloudDir:      normCloud,
			cloudEligible: cloudEligible && normCloud != "",
			priority:      prio,
		})
	}

	for _, extra := range cfg.Strm.ExtraSyncDirs {
		sub := strings.TrimSpace(extra.LocalSubdir)
		if sub == "" && strings.TrimSpace(extra.CloudDir) != "" && !hasUnsafeCloudSegment(extra.CloudDir) {
			base := path.Base(cleanSlashPath(extra.CloudDir))
			if base != "" && base != "/" && base != "." {
				sub = base
			}
		}
		addRule(sub, sub, extra.CloudDir, extra.Enabled, 3)
	}

	for _, rule := range cfg.Strm.PrefixRules {
		sub := strings.TrimSpace(rule.LocalSubdir)
		addRule(sub, sub, rule.CloudPrefix, true, 3)
	}

	for _, cat := range cfg.Categories {
		canon := strings.TrimSpace(strm.CategorySubdirName(cfg, cat.ID))
		addRule(canon, canon, cat.LibraryDir, true, 3)
		if strings.TrimSpace(cat.LibraryDir) != "" && !hasUnsafeCloudSegment(cat.LibraryDir) {
			base := path.Base(cleanSlashPath(cat.LibraryDir))
			if base != "" && base != "/" && base != "." {
				addRule(base, canon, cat.LibraryDir, true, 3)
			}
		}
		addRule(cat.Name, canon, cat.LibraryDir, true, 2)
		addRule(cat.ID, canon, cat.LibraryDir, true, 1)
	}

	// Fallback for callers that construct AppConfig without invoking Normalize().
	for _, legacy := range []struct {
		id  string
		lib string
	}{
		{id: "jav", lib: cfg.JavLibrary},
		{id: "cn", lib: cfg.CnLibrary},
	} {
		if strings.TrimSpace(legacy.lib) == "" || hasUnsafeCloudSegment(legacy.lib) {
			continue
		}
		canon := strings.TrimSpace(strm.CategorySubdirName(cfg, legacy.id))
		base := path.Base(cleanSlashPath(legacy.lib))
		if canon == "" && base != "" && base != "/" && base != "." {
			canon = base
		}
		if base != "" && base != "/" && base != "." {
			addRule(base, canon, legacy.lib, true, 3)
		}
		addRule(legacy.id, canon, legacy.lib, true, 1)
	}

	sort.SliceStable(rules, func(i, j int) bool {
		if len(rules[i].matchSegs) != len(rules[j].matchSegs) {
			return len(rules[i].matchSegs) > len(rules[j].matchSegs)
		}
		return rules[i].priority > rules[j].priority
	})
	return rules
}

func matchPrefixInSegments(embySegs, prefixSegs []string) (rest []string, matched bool) {
	if len(prefixSegs) == 0 || len(embySegs) < len(prefixSegs) {
		return nil, false
	}
	for i := 0; i <= len(embySegs)-len(prefixSegs); i++ {
		ok := true
		for j := range prefixSegs {
			if !strings.EqualFold(embySegs[i+j], prefixSegs[j]) {
				ok = false
				break
			}
		}
		if ok {
			return embySegs[i+len(prefixSegs):], true
		}
	}
	return nil, false
}

// resolveLocalStrmPathByEmbyTail resolves an Emby-visible path (even under a different Docker mount prefix,
// e.g. /media/国产/丝足玩家 -> <absRoot>/国产/丝足玩家) to an existing local path strictly under absRoot.
// Tail matching requires at least 2 segments (catSubdir/xxx) so category roots are never matched as deletable targets.
func resolveLocalStrmPathByEmbyTail(cfg config.AppConfig, absRoot, embyPath string) (string, bool) {
	trimmed := strings.TrimSpace(embyPath)
	if trimmed == "" || hasUnsafeCloudSegment(trimmed) {
		return "", false
	}

	// 1. Direct path already inside absRoot.
	if candAbs, aErr := filepath.Abs(trimmed); aErr == nil {
		cleanCand := filepath.Clean(candAbs)
		if rel, rErr := filepath.Rel(absRoot, cleanCand); rErr == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			if safePath, sErr := strm.SafeJoinUnderRoot(absRoot, filepath.ToSlash(rel)); sErr == nil {
				if _, stErr := os.Stat(safePath); stErr == nil {
					return safePath, true
				}
			}
		}
	}

	// 2. Cross-mount tail matching against known category/extra/prefix subdir names.
	embySegs := splitCleanedPathSegments(trimmed)
	if len(embySegs) < 2 {
		return "", false
	}
	for _, rule := range collectKnownEmbyTailPrefixes(cfg) {
		rest, ok := matchPrefixInSegments(embySegs, rule.matchSegs)
		if !ok || len(rest) == 0 {
			continue
		}
		candidates := make([][]string, 0, 2)
		candidates = append(candidates, append(append([]string(nil), rule.matchSegs...), rest...))
		if len(rule.canonSegs) > 0 && !strings.EqualFold(strings.Join(rule.canonSegs, "/"), strings.Join(rule.matchSegs, "/")) {
			candidates = append(candidates, append(append([]string(nil), rule.canonSegs...), rest...))
		}
		for _, candSegs := range candidates {
			if len(candSegs) < 2 {
				continue
			}
			tailRel := strings.Join(candSegs, "/")
			safePath, sErr := strm.SafeJoinUnderRoot(absRoot, tailRel)
			if sErr != nil {
				continue
			}
			if _, stErr := os.Stat(safePath); stErr == nil {
				return safePath, true
			}
		}
	}
	return "", false
}

// matchProtectedLocalStrmRootByEmbyTail detects when a cross-mount embyPath terminates directly on a
// protected local STRM category/extra/prefix root (e.g. /media/国产) so container deletion emits a safety warning.
func matchProtectedLocalStrmRootByEmbyTail(cfg config.AppConfig, absRoot, embyPath string) (string, bool) {
	embySegs := splitCleanedPathSegments(embyPath)
	if len(embySegs) == 0 {
		return "", false
	}
	for _, rule := range collectKnownEmbyTailPrefixes(cfg) {
		rest, ok := matchPrefixInSegments(embySegs, rule.matchSegs)
		if !ok || len(rest) != 0 {
			continue
		}
		candidates := make([][]string, 0, 2)
		if len(rule.canonSegs) > 0 {
			candidates = append(candidates, rule.canonSegs)
		}
		candidates = append(candidates, rule.matchSegs)
		for _, candSegs := range candidates {
			safeDir, sErr := strm.SafeJoinUnderRoot(absRoot, strings.Join(candSegs, "/"))
			if sErr != nil {
				continue
			}
			if isProtectedLocalStrmDir(cfg, absRoot, safeDir) {
				return safeDir, true
			}
		}
	}
	return "", false
}

// inferCloudPathByEmbyTail infers a cloud path from an Emby path when Emby.PathMappings is unconfigured
// or does not match the mount prefix (e.g. /media/国产/丝足玩家 -> <cn.LibraryDir>/丝足玩家).
// Requires at least one child segment under the matched category/extra/prefix root.
func inferCloudPathByEmbyTail(cfg config.AppConfig, embyPath string) (string, bool) {
	embySegs := splitCleanedPathSegments(embyPath)
	if len(embySegs) < 2 {
		return "", false
	}
	for _, rule := range collectKnownEmbyTailPrefixes(cfg) {
		if !rule.cloudEligible || rule.cloudDir == "" {
			continue
		}
		rest, ok := matchPrefixInSegments(embySegs, rule.matchSegs)
		if !ok || len(rest) == 0 {
			continue
		}
		inferred := cleanSlashPath(rule.cloudDir + "/" + strings.Join(rest, "/"))
		if inferred != "" && inferred != "/" && !hasUnsafeCloudSegment(inferred) {
			return inferred, true
		}
	}
	return "", false
}

func countStrmFilesInDir(dir string) int {
	count := 0
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d == nil || d.IsDir() {
			return nil
		}
		if strings.EqualFold(filepath.Ext(d.Name()), ".strm") {
			count++
		}
		return nil
	})
	return count
}

func cleanLocalStrmForEmbyDelete(
	cfg config.AppConfig,
	embyPath, reverseCloudPath string,
	isContainer bool,
	mediaItems []db.MediaItem,
	mediaFiles map[int64][]db.MediaFile,
	histories []db.HistoryItem,
) (int, []string) {
	outputRoot := strings.TrimSpace(cfg.EffectiveStrmOutputRoot())
	if outputRoot == "" {
		return 0, nil
	}
	absRoot, err := strm.ResolveOutputRoot(cfg)
	if err != nil {
		var absErr error
		absRoot, absErr = filepath.Abs(outputRoot)
		if absErr != nil {
			return 0, []string{"解析本地 STRM 输出目录失败: " + absErr.Error()}
		}
		absRoot = filepath.Clean(absRoot)
	}

	deletedCount := 0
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
		deletedCount++
		removedDirs[filepath.Dir(safeTarget)] = struct{}{}
	}

	// 1. Direct or cross-mount tail match for single-item .strm deletion under absRoot.
	if !isContainer && embyPath != "" {
		if resolved, ok := resolveLocalStrmPathByEmbyTail(cfg, absRoot, embyPath); ok {
			if info, stErr := os.Stat(resolved); stErr == nil && !info.IsDir() && strings.EqualFold(filepath.Ext(resolved), ".strm") {
				removeStrmFile(resolved)
			}
		} else if !strings.EqualFold(path.Ext(strings.ReplaceAll(strings.TrimSpace(embyPath), `\`, "/")), ".strm") {
			normEmby := strings.ReplaceAll(strings.TrimSpace(embyPath), `\`, "/")
			dirPart := path.Dir(normEmby)
			strmBase := strm.StrmFileNameForVideo(path.Base(normEmby))
			if strmBase != "" && dirPart != "" && dirPart != "." {
				altEmby := strings.TrimRight(dirPart, "/") + "/" + strmBase
				if resolved, ok := resolveLocalStrmPathByEmbyTail(cfg, absRoot, altEmby); ok {
					if info, stErr := os.Stat(resolved); stErr == nil && !info.IsDir() && strings.EqualFold(filepath.Ext(resolved), ".strm") {
						removeStrmFile(resolved)
					}
				}
			}
		}
	}

	// 2. Match via STRM layout mapping for matched media_items, histories, and (for non-containers) reverseCloudPath.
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
		if !isContainer && len(names) == 0 && embyPath != "" {
			names = append(names, path.Base(strings.ReplaceAll(embyPath, `\`, "/")))
		}
		cleanForTarget(m.CategoryID, m.TargetDir, names)
	}
	for _, h := range histories {
		names := make([]string, 0, len(h.KeptFiles)+1)
		names = append(names, h.KeptFiles...)
		if !isContainer && len(names) == 0 && embyPath != "" {
			names = append(names, path.Base(strings.ReplaceAll(embyPath, `\`, "/")))
		}
		cleanForTarget(h.MediaType, h.TargetDir, names)
	}
	if !isContainer && reverseCloudPath != "" {
		norm := cleanSlashPath(reverseCloudPath)
		parent := path.Dir(norm)
		base := path.Base(norm)
		if parent != "" && parent != "." && parent != "/" && base != "" && base != "." && base != "/" {
			cleanForTarget("", parent, []string{base})
		}
	}

	// 3. Container deletion: safely remove local STRM subtree when validated under absRoot and not a protected root.
	if isContainer {
		protectedWarned := make(map[string]struct{})
		warnProtected := func(p string) {
			k := strings.ToLower(filepath.Clean(p))
			if _, ok := protectedWarned[k]; ok {
				return
			}
			protectedWarned[k] = struct{}{}
			warnings = append(warnings, fmt.Sprintf("安全防护已拦截本地 STRM 受保护目录删除: %s", p))
		}

		containerDirs := make([]string, 0, 2)
		seenContainer := make(map[string]struct{}, 2)
		addContainerDir := func(candAbs string) {
			cleanCand := filepath.Clean(candAbs)
			if isProtectedLocalStrmDir(cfg, absRoot, cleanCand) {
				rel, rErr := filepath.Rel(absRoot, cleanCand)
				if rErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
					warnProtected(cleanCand)
				}
				return
			}
			info, statErr := os.Stat(cleanCand)
			if statErr != nil || !info.IsDir() {
				return
			}
			k := strings.ToLower(cleanCand)
			if _, dup := seenContainer[k]; dup {
				return
			}
			seenContainer[k] = struct{}{}
			containerDirs = append(containerDirs, cleanCand)
		}

		if embyPath != "" {
			if candAbs, aErr := filepath.Abs(embyPath); aErr == nil {
				cleanCand := filepath.Clean(candAbs)
				rel, rErr := filepath.Rel(absRoot, cleanCand)
				if rErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
					if rel == "." {
						warnProtected(cleanCand)
					} else if safeDir, sErr := strm.SafeJoinUnderRoot(absRoot, filepath.ToSlash(rel)); sErr == nil {
						addContainerDir(safeDir)
					} else {
						warnProtected(cleanCand)
					}
				}
			}
			if resolved, ok := resolveLocalStrmPathByEmbyTail(cfg, absRoot, embyPath); ok {
				if info, stErr := os.Stat(resolved); stErr == nil && info.IsDir() {
					if isProtectedLocalStrmDir(cfg, absRoot, resolved) {
						warnProtected(resolved)
					} else {
						addContainerDir(resolved)
					}
				}
			} else if protDir, ok := matchProtectedLocalStrmRootByEmbyTail(cfg, absRoot, embyPath); ok {
				warnProtected(protDir)
			}
		}

		if reverseCloudPath != "" {
			if relDir, rErr := strm.ResolveCloudTargetRelDir(cfg, "", reverseCloudPath, ""); rErr == nil {
				trimmedRel := strings.Trim(strings.ReplaceAll(strings.TrimSpace(relDir), `\`, "/"), "/")
				if trimmedRel != "" {
					if safeDir, sErr := strm.SafeJoinUnderRoot(absRoot, trimmedRel); sErr == nil {
						addContainerDir(safeDir)
					}
				}
			}
		}

		for _, dir := range containerDirs {
			if isProtectedLocalStrmDir(cfg, absRoot, dir) {
				warnProtected(dir)
				continue
			}
			info, statErr := os.Stat(dir)
			if statErr != nil {
				if !errors.Is(statErr, os.ErrNotExist) {
					warnings = append(warnings, fmt.Sprintf("检查本地 STRM 目录失败 (%s): %v", filepath.Base(dir), statErr))
				}
				continue
			}
			if !info.IsDir() {
				continue
			}
			strmCount := countStrmFilesInDir(dir)
			if rErr := os.RemoveAll(dir); rErr != nil && !errors.Is(rErr, os.ErrNotExist) {
				warnings = append(warnings, fmt.Sprintf("清理本地 STRM 目录失败 (%s): %v", filepath.Base(dir), rErr))
				continue
			}
			if strmCount > 0 {
				deletedCount += strmCount
			} else {
				deletedCount++
			}
			removedDirs[filepath.Dir(dir)] = struct{}{}
		}
	}

	// Best-effort prune newly emptied directories strictly inside absRoot (never absRoot or protected roots).
	for dir := range removedDirs {
		cur := filepath.Clean(dir)
		for {
			if isProtectedLocalStrmDir(cfg, absRoot, cur) {
				break
			}
			if err := os.Remove(cur); err != nil {
				break
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}
	return deletedCount, warnings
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

func isVideoFileName(name string) bool {
	ext := strings.ToLower(path.Ext(strings.TrimSpace(name)))
	switch ext {
	case ".mp4", ".mkv", ".avi", ".mov", ".wmv", ".flv", ".ts", ".m2ts", ".webm", ".rmvb", ".rm", ".mpg", ".mpeg", ".m4v", ".iso", ".vob", ".strm":
		return true
	default:
		return false
	}
}

func isCompanionMetadataSubdir(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "extrafanart", "extrathumbs", ".actors", "backdrop", "trailers", ".kurakeep_recycle":
		return true
	default:
		return false
	}
}

func collectMediaFileNames(files []db.MediaFile) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		if strings.TrimSpace(f.FileName) != "" {
			out = append(out, f.FileName)
		}
	}
	return out
}

func countDistinctVideoNames(names []string) int {
	seen := make(map[string]struct{}, len(names))
	for _, raw := range names {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || !isVideoFileName(trimmed) {
			continue
		}
		seen[strings.ToLower(path.Base(strings.ReplaceAll(trimmed, `\`, "/")))] = struct{}{}
	}
	return len(seen)
}

func matchCloudFileIDsInEntries(entries []storage.Entry, candidateNames []string) []string {
	if len(entries) == 0 || len(candidateNames) == 0 {
		return nil
	}
	seenID := make(map[string]struct{})
	var deleteIDs []string
	for _, rawName := range candidateNames {
		baseName := path.Base(strings.ReplaceAll(strings.TrimSpace(rawName), `\`, "/"))
		if baseName == "" || baseName == "." || baseName == "/" {
			continue
		}
		wantStem := stripFileExtLower(baseName)
		isStrm := strings.EqualFold(path.Ext(baseName), ".strm")
		for _, ent := range entries {
			if ent.IsDir || strings.TrimSpace(ent.ID) == "" {
				continue
			}
			if strings.EqualFold(ent.Name, baseName) || (isStrm && wantStem != "" && stripFileExtLower(ent.Name) == wantStem) {
				if _, dup := seenID[ent.ID]; !dup {
					seenID[ent.ID] = struct{}{}
					deleteIDs = append(deleteIDs, ent.ID)
				}
			}
		}
	}
	return deleteIDs
}

func (s *Server) deleteCloudSourceForEmbyItem(
	ctx context.Context,
	cfg config.AppConfig,
	roots []db.LibraryRoot,
	embyPath string,
	reverseCloudPath string,
	isContainer bool,
	sharedCloudDirs map[string]bool,
	mediaItems []db.MediaItem,
	mediaFiles map[int64][]db.MediaFile,
	histories []db.HistoryItem,
) (bool, []string) {

	type cloudTarget struct {
		path          string
		dirID         string
		isDir         bool
		fileHintNames []string
	}
	var targets []cloudTarget
	seenTarget := make(map[string]struct{})
	addTarget := func(p, dirID string, dirFlag bool, hints []string) {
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
		targets = append(targets, cloudTarget{path: p, dirID: dirID, isDir: dirFlag, fileHintNames: hints})
	}

	var preWarnings []string
	normReverse := ""
	reverseBase := ""
	if strings.TrimSpace(reverseCloudPath) != "" {
		normReverse = cleanSlashPath(reverseCloudPath)
		reverseBase = path.Base(normReverse)
	}
	embyBase := ""
	if strings.TrimSpace(embyPath) != "" {
		embyBase = path.Base(strings.ReplaceAll(strings.TrimSpace(embyPath), `\`, "/"))
	}

	if isContainer {
		// For containers (Folder / Series / Season / BoxSet), prefer reverseCloudPath directly so the
		// entire collection directory is removed cleanly without leaving an empty parent shell.
		if normReverse != "" {
			addTarget(normReverse, "", true, nil)
		} else {
			var fallbackDirs []cloudTarget
			seenFallback := make(map[string]struct{})
			addFallback := func(p, dirID string) {
				p = strings.TrimSpace(p)
				if p == "" {
					return
				}
				norm := cleanSlashPath(p)
				k := strings.ToLower(norm)
				if _, dup := seenFallback[k]; dup {
					return
				}
				seenFallback[k] = struct{}{}
				fallbackDirs = append(fallbackDirs, cloudTarget{path: norm, dirID: strings.TrimSpace(dirID), isDir: true})
			}
			for _, m := range mediaItems {
				addFallback(m.TargetDir, m.TargetDirID)
			}
			for _, h := range histories {
				addFallback(h.TargetDir, h.TargetDirID)
			}
			// Sort shallowest first and skip child dirs already covered by a non-protected ancestor dir.
			sort.Slice(fallbackDirs, func(i, j int) bool {
				if len(fallbackDirs[i].path) != len(fallbackDirs[j].path) {
					return len(fallbackDirs[i].path) < len(fallbackDirs[j].path)
				}
				return fallbackDirs[i].path < fallbackDirs[j].path
			})
			keptAncestors := make([]string, 0, len(fallbackDirs))
			for _, fd := range fallbackDirs {
				lowerPath := strings.ToLower(fd.path)
				covered := false
				for _, anc := range keptAncestors {
					if strings.HasPrefix(lowerPath, anc+"/") {
						covered = true
						break
					}
				}
				if covered {
					continue
				}
				addTarget(fd.path, fd.dirID, true, nil)
				if !isProtectedCloudDeletePath(cfg, roots, fd.path) {
					keptAncestors = append(keptAncestors, lowerPath)
				}
			}
		}
	} else {
		// Single item (Movie / Video / Episode): guard shared directories from whole-directory deletion.
		baseHints := make([]string, 0, 2)
		if reverseBase != "" && reverseBase != "." && reverseBase != "/" {
			baseHints = append(baseHints, reverseBase)
		}
		if embyBase != "" && embyBase != "." && embyBase != "/" && !strings.EqualFold(embyBase, reverseBase) {
			baseHints = append(baseHints, embyBase)
		}

		addFileFallbackForSharedDir := func(targetDir string, extraHints []string) {
			if normReverse != "" && reverseBase != "" && reverseBase != "." && reverseBase != "/" {
				addTarget(normReverse, "", false, nil)
				return
			}
			normDir := cleanSlashPath(targetDir)
			if normDir != "" && normDir != "/" {
				for _, name := range append(append([]string(nil), baseHints...), extraHints...) {
					b := path.Base(strings.ReplaceAll(strings.TrimSpace(name), `\`, "/"))
					if b != "" && b != "." && b != "/" {
						addTarget(normDir+"/"+b, "", false, nil)
						return
					}
				}
			}
			preWarnings = append(preWarnings, fmt.Sprintf("云盘目录 %s 为多文件共享目录且无法定位单文件，已安全阻止整目录删除", targetDir))
		}

		seenDirKeys := make(map[string]struct{})
		for _, m := range mediaItems {
			normDir := cleanSlashPath(m.TargetDir)
			if normDir == "" || normDir == "/" {
				continue
			}
			dirKey := strings.ToLower(normDir)
			seenDirKeys[dirKey] = struct{}{}

			hints := append([]string(nil), baseHints...)
			for _, fn := range collectMediaFileNames(mediaFiles[m.ID]) {
				if isVideoFileName(fn) {
					hints = append(hints, fn)
				}
			}
			isShared := sharedCloudDirs[dirKey] || isProtectedCloudDeletePath(cfg, roots, normDir)
			if !isShared {
				if cnt, cErr := s.db.CountOtherMediaItemsInDir(ctx, m.ID, m.TargetDir, m.TargetDirID); cErr == nil && cnt > 0 {
					isShared = true
				}
			}
			if isShared {
				addFileFallbackForSharedDir(normDir, hints)
			} else {
				addTarget(m.TargetDir, m.TargetDirID, true, hints)
			}
		}
		for _, h := range histories {
			normDir := cleanSlashPath(h.TargetDir)
			if normDir == "" || normDir == "/" {
				continue
			}
			dirKey := strings.ToLower(normDir)
			if _, handled := seenDirKeys[dirKey]; handled {
				continue
			}
			seenDirKeys[dirKey] = struct{}{}

			hints := append([]string(nil), baseHints...)
			for _, fn := range h.KeptFiles {
				if isVideoFileName(fn) {
					hints = append(hints, fn)
				}
			}
			isShared := sharedCloudDirs[dirKey] || isProtectedCloudDeletePath(cfg, roots, normDir)
			if !isShared {
				if cnt, cErr := s.db.CountOtherMediaItemsInDir(ctx, 0, h.TargetDir, h.TargetDirID); cErr == nil && cnt > 0 {
					isShared = true
				}
			}
			if isShared {
				addFileFallbackForSharedDir(normDir, hints)
			} else {
				addTarget(h.TargetDir, h.TargetDirID, true, hints)
			}
		}
		if len(targets) == 0 && normReverse != "" {
			addTarget(normReverse, "", false, nil)
		}
	}

	if len(targets) == 0 {
		if len(preWarnings) > 0 {
			return false, preWarnings
		}
		return false, []string{"未找到可关联的云盘源路径（请检查 Emby 路径映射或 KuraKeep 索引记录）"}
	}

	client, err := s.engine.NewStorageClient(cfg)
	if err != nil {
		return false, append(preWarnings, "初始化云盘存储客户端失败: "+err.Error())
	}
	if closer, ok := client.(io.Closer); ok {
		defer closer.Close()
	}

	pacer := storage.NewPacer(0, 0, 0, false, nil)
	warnings := append([]string(nil), preWarnings...)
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

			// For single-item deletion, inspect live cloud directory contents before removing the whole folder:
			// if sibling videos or real subdirectories exist, downgrade to file-level deletion instead.
			if !isContainer {
				if entries, lErr := client.ListDir(ctx, targetID); lErr == nil {
					videoCount := 0
					hasSubdir := false
					for _, ent := range entries {
						if ent.IsDir {
							if !isCompanionMetadataSubdir(ent.Name) {
								hasSubdir = true
							}
							continue
						}
						if isVideoFileName(ent.Name) {
							videoCount++
						}
					}
					if hasSubdir || videoCount > 1 {
						deleteIDs := matchCloudFileIDsInEntries(entries, t.fileHintNames)
						if len(deleteIDs) == 0 {
							warnings = append(warnings, fmt.Sprintf("云盘目录 %s 包含其他媒体文件或子目录，已阻止整目录删除且未定位到对应单文件", t.path))
							continue
						}
						if err := client.Delete(ctx, deleteIDs, pacer, "Emby 删除联动清理共享目录单文件: "+t.path); err != nil {
							warnings = append(warnings, fmt.Sprintf("删除云盘源文件失败 (%s): %v", t.path, err))
							continue
						}
						deletedAny = true
						continue
					}
				}
			}

			if err := client.Delete(ctx, []string{targetID}, pacer, "Emby 删除联动清理云盘目录: "+t.path); err != nil {
				warnings = append(warnings, fmt.Sprintf("删除云盘目录失败 (%s): %v", t.path, err))
				continue
			}
			deletedAny = true
			continue
		}

		// File-level deletion.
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
		deleteIDs := matchCloudFileIDsInEntries(entries, []string{baseName})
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
