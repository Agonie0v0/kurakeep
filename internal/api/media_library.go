package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/library"
	"github.com/Agonie0v0/kurakeep/internal/netguard"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
	"github.com/go-chi/chi/v5"
)

func parsePathInt64(r *http.Request, param string) (int64, error) {
	raw := strings.TrimSpace(chi.URLParam(r, param))
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("无效的 ID 参数")
	}
	return id, nil
}

func writeLibraryError(w http.ResponseWriter, err error) {
	var partialErr *library.RemoveRootPartialError
	if errors.As(err, &partialErr) {
		status := http.StatusInternalServerError
		if errors.Is(err, library.ErrOpsBudgetExceeded) || errors.Is(err, library.ErrIdentityConflict) || errors.Is(err, library.ErrStorageMismatch) {
			status = http.StatusConflict
		} else {
			var stop *storage.StopRunError
			if errors.As(err, &stop) {
				status = http.StatusConflict
			}
		}
		writeJSON(w, status, map[string]any{
			"error":           err.Error(),
			"deleted_files":   partialErr.Result.DeletedFiles,
			"remaining_files": partialErr.Result.RemainingFiles,
			"remaining_items": partialErr.Result.RemainingItems,
			"root_removed":    partialErr.Result.RootRemoved,
		})
		return
	}
	switch {
	case errors.Is(err, library.ErrNotFound), errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, library.ErrBusy), errors.Is(err, engine.ErrMaintenanceBusy), errors.Is(err, library.ErrIdentityConflict), errors.Is(err, library.ErrStorageMismatch), errors.Is(err, library.ErrConfirmStale), errors.Is(err, library.ErrOpsBudgetExceeded), errors.Is(err, storage.ErrAlreadyExists):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, library.ErrInvalidArgument), errors.Is(err, library.ErrConfirmRequired), errors.Is(err, library.ErrUnsupported):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, library.ErrRootOffline):
		writeError(w, http.StatusBadGateway, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func (s *Server) handleListMediaRoots(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	roots, err := s.library.ListRoots(r.Context(), strings.TrimSpace(q.Get("category_id")), strings.TrimSpace(q.Get("backend")))
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	if roots == nil {
		roots = []db.LibraryRoot{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": roots})
}

func (s *Server) handleCreateMediaRoot(w http.ResponseWriter, r *http.Request) {
	var in library.RootInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	cfg, cfgErr := s.db.LoadConfig(r.Context())
	if cfgErr != nil {
		writeError(w, http.StatusInternalServerError, cfgErr.Error())
		return
	}
	effBackend := strings.ToLower(strings.TrimSpace(in.Backend))
	if effBackend == "" {
		effBackend = normalizedBackend(cfg)
	}
	if pathErr := validateMediaRootLocalPath(cfg, effBackend, in.RootPath, s.dbDataDir()); pathErr != nil {
		writeError(w, http.StatusBadRequest, pathErr.Error())
		return
	}
	root, err := s.library.AddRoot(r.Context(), in)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, root)
}

func sameMediaRootPath(backend, a, b string) bool {
	na := strings.TrimSpace(a)
	nb := strings.TrimSpace(b)
	if na == nb {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(backend), config.BackendLocal) {
		return normalizeOSPathForCompare(na) == normalizeOSPathForCompare(nb)
	}
	return cleanSlashPath(na) == cleanSlashPath(nb)
}

func (s *Server) handleUpdateMediaRoot(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var in library.RootInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	cfg, cfgErr := s.db.LoadConfig(r.Context())
	if cfgErr != nil {
		writeError(w, http.StatusInternalServerError, cfgErr.Error())
		return
	}
	effBackend := strings.ToLower(strings.TrimSpace(in.Backend))
	effRootPath := strings.TrimSpace(in.RootPath)
	curBackend := ""
	curRootPath := ""
	hasCur := false
	if cur, getErr := s.library.GetRoot(r.Context(), id); getErr == nil && cur != nil {
		hasCur = true
		curBackend = strings.ToLower(strings.TrimSpace(cur.Backend))
		curRootPath = strings.TrimSpace(cur.RootPath)
		if effBackend == "" {
			effBackend = curBackend
		}
		if effRootPath == "" {
			effRootPath = curRootPath
		}
	}
	if !hasCur || effBackend != curBackend || !sameMediaRootPath(effBackend, effRootPath, curRootPath) {
		if pathErr := validateMediaRootLocalPath(cfg, effBackend, effRootPath, s.dbDataDir()); pathErr != nil {
			writeError(w, http.StatusBadRequest, pathErr.Error())
			return
		}
	}
	root, err := s.library.UpdateRoot(r.Context(), id, in)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, root)
}

func (s *Server) handleDeleteMediaRootPreview(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	preview, err := s.library.PrepareRemoveRoot(r.Context(), id)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) handleDeleteMediaRoot(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req library.RemoveRootOptions
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	q := r.URL.Query()
	if parseQueryBool(q.Get("delete_files")) {
		req.DeleteFiles = true
	}
	if parseQueryBool(q.Get("confirm")) {
		req.Confirm = true
	}
	if parseQueryBool(q.Get("delete_index_items")) {
		req.DeleteIndexItems = true
	}
	if v := strings.TrimSpace(q.Get("confirm_storage_scope")); v != "" {
		req.ConfirmStorageScope = v
	}
	if v := strings.TrimSpace(q.Get("confirm_root_path")); v != "" {
		req.ConfirmRootPath = v
	}
	if v := strings.TrimSpace(q.Get("confirm_manifest_version")); v != "" {
		req.ConfirmManifestVersion = v
	}

	if err := s.library.RemoveRootWithOptions(r.Context(), id, req); err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleScanMediaRoot(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req library.ScanOptions
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	res, err := s.library.ScanRootWithOptions(r.Context(), id, req)
	if err != nil {
		if errors.Is(err, library.ErrRootOffline) && res != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"error":  err.Error(),
				"result": res,
			})
			return
		}
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleListMediaItems(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page := 1
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("page"))); err == nil && v > 0 {
		page = v
	}
	pageSize := 25
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("page_size"))); err == nil && v > 0 {
		pageSize = v
	}
	var rootID int64
	if raw := strings.TrimSpace(q.Get("root_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeError(w, http.StatusBadRequest, "root_id 参数无效")
			return
		}
		rootID = v
	}
	var hasSub *bool
	if raw := strings.TrimSpace(q.Get("has_subtitle")); raw != "" {
		b := parseQueryBool(raw)
		hasSub = &b
	}
	var minRating float64
	if raw := strings.TrimSpace(q.Get("min_rating")); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			writeError(w, http.StatusBadRequest, "min_rating 参数无效")
			return
		}
		minRating = v
	}

	items, total, err := s.library.ListItems(r.Context(), db.MediaFilter{
		Page:             page,
		PageSize:         pageSize,
		RootID:           rootID,
		CategoryID:       strings.TrimSpace(q.Get("category_id")),
		Folder:           strings.TrimSpace(q.Get("folder")),
		FolderRecursive:  parseQueryBool(q.Get("folder_recursive")),
		Query:            strings.TrimSpace(q.Get("q")),
		Actor:            strings.TrimSpace(q.Get("actor")),
		Tag:              strings.TrimSpace(q.Get("tag")),
		Quality:          strings.TrimSpace(q.Get("quality")),
		MissingAssetKind: strings.TrimSpace(q.Get("missing_asset_kind")),
		MinRating:        minRating,
		HasSubtitle:      hasSub,
		Sort:             strings.TrimSpace(q.Get("sort")),
		ExcludeFolders:   parseQueryBool(q.Get("exclude_folders")),
	})
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	if items == nil {
		items = []library.ItemSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

func (s *Server) collectFolderTreeAnchorDirs(ctx context.Context, catID string, rootID int64) []string {
	var anchors []string
	seen := make(map[string]struct{})
	add := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		key := strings.ToLower(cleanSlashPath(trimmed))
		if key == "" {
			return
		}
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		anchors = append(anchors, trimmed)
	}

	normCat := strings.ToLower(strings.TrimSpace(catID))
	if rootID > 0 {
		if root, err := s.db.GetLibraryRoot(ctx, rootID); err == nil && root != nil {
			add(root.RootPath)
		}
	}

	if cfg, err := s.db.LoadConfig(ctx); err == nil {
		if normCat != "" {
			add(cfg.CategoryLibraryDir(normCat))
			switch normCat {
			case "jav":
				add(cfg.JavLibrary)
			case "cn":
				add(cfg.CnLibrary)
			}
		} else if rootID == 0 {
			for _, cat := range cfg.EnabledCategories() {
				add(cat.LibraryDir)
			}
			add(cfg.JavLibrary)
			add(cfg.CnLibrary)
		}
	}

	if rootID == 0 {
		if roots, err := s.db.ListLibraryRoots(ctx, normCat, ""); err == nil {
			for _, rt := range roots {
				add(rt.RootPath)
			}
		}
	}
	return anchors
}

func (s *Server) handleListMediaFolders(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var rootID int64
	if raw := strings.TrimSpace(q.Get("root_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeError(w, http.StatusBadRequest, "root_id 参数无效")
			return
		}
		rootID = v
	}
	catID := strings.TrimSpace(q.Get("category_id"))
	mode := strings.ToLower(strings.TrimSpace(q.Get("mode")))
	if mode != "tree" {
		folders, err := s.db.ListMediaFolders(r.Context(), catID, rootID)
		if err != nil {
			writeLibraryError(w, err)
			return
		}
		if folders == nil {
			folders = []db.MediaFolderSummary{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": folders})
		return
	}

	anchorDirs := s.collectFolderTreeAnchorDirs(r.Context(), catID, rootID)
	res, err := s.db.ListMediaFolderTree(r.Context(), catID, rootID, strings.TrimSpace(q.Get("parent")), anchorDirs)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	if res.Items == nil {
		res.Items = []db.MediaFolderNode{}
	}
	if res.Breadcrumbs == nil {
		res.Breadcrumbs = []db.MediaFolderBreadcrumb{}
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleListMediaFolderItemIDs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rawFolder := strings.TrimSpace(q.Get("folder"))
	if rawFolder == "" || hasUnsafeCloudSegment(rawFolder) {
		writeError(w, http.StatusBadRequest, "文件夹路径不能为空")
		return
	}
	normFolder := cleanSlashPath(rawFolder)
	if normFolder == "" || normFolder == "/" {
		writeError(w, http.StatusBadRequest, "文件夹路径不能为空")
		return
	}

	var rootID int64
	if raw := strings.TrimSpace(q.Get("root_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeError(w, http.StatusBadRequest, "root_id 参数无效")
			return
		}
		rootID = v
	}
	catID := strings.ToLower(strings.TrimSpace(q.Get("category_id")))

	items, err := s.db.FindMediaItemsUnderTargetDir(r.Context(), normFolder)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	itemIDs := make([]int64, 0, len(items))
	for _, it := range items {
		if catID != "" && !strings.EqualFold(strings.TrimSpace(it.CategoryID), catID) {
			continue
		}
		if rootID > 0 && it.RootID != rootID {
			continue
		}
		itemIDs = append(itemIDs, it.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"folder":   normFolder,
		"item_ids": itemIDs,
		"total":    len(itemIDs),
	})
}

func isAncestorOfProtectedCloudPath(cfg config.AppConfig, roots []db.LibraryRoot, normFolder string) bool {
	lowerNorm := strings.ToLower(cleanSlashPath(normFolder))
	if lowerNorm == "" || lowerNorm == "/" {
		return true
	}
	prefix := lowerNorm + "/"
	check := func(p string) bool {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			return false
		}
		c := strings.ToLower(cleanSlashPath(trimmed))
		return c != "" && c != "/" && strings.HasPrefix(c, prefix)
	}
	for _, p := range []string{
		cfg.MixedInbox,
		cfg.JavInbox,
		cfg.CnInbox,
		cfg.JavLibrary,
		cfg.CnLibrary,
		cfg.LocalRoot,
	} {
		if check(p) {
			return true
		}
	}
	for _, cat := range cfg.Categories {
		if check(cat.LibraryDir) || check(cat.InboxDir) {
			return true
		}
	}
	for _, extra := range cfg.Strm.ExtraSyncDirs {
		if check(extra.CloudDir) {
			return true
		}
	}
	for _, rt := range roots {
		if check(rt.RootPath) {
			return true
		}
	}
	for _, pm := range cfg.Emby.PathMappings {
		if check(pm.CloudPrefix) {
			return true
		}
	}
	return false
}

func isFolderSourceNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	var stopErr *storage.StopRunError
	if errors.As(err, &stopErr) {
		return false
	}
	return storage.IsNotFoundError(err)
}

func inferSingleFolderCategory(items []db.MediaItem, histories []db.HistoryItem) string {
	cat := ""
	for _, m := range items {
		c := strings.ToLower(strings.TrimSpace(m.CategoryID))
		if c == "" {
			continue
		}
		if cat == "" {
			cat = c
		} else if cat != c {
			return ""
		}
	}
	if cat != "" {
		return cat
	}
	for _, h := range histories {
		c := strings.ToLower(strings.TrimSpace(h.MediaType))
		if c == "" {
			continue
		}
		if cat == "" {
			cat = c
		} else if cat != c {
			return ""
		}
	}
	return cat
}

func (s *Server) handlePurgeMediaFolder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Folder            string `json:"folder"`
		Confirm           bool   `json:"confirm"`
		DeleteSourceFiles *bool  `json:"delete_source_files"`
		DeleteLocalStrm   *bool  `json:"delete_local_strm"`
		NotifyEmby        *bool  `json:"notify_emby"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "请确认彻底删除操作")
		return
	}

	rawFolder := strings.TrimSpace(req.Folder)
	if rawFolder == "" {
		writeError(w, http.StatusBadRequest, "文件夹路径不能为空")
		return
	}
	normFolder := cleanSlashPath(rawFolder)
	if !hasUnsafeCloudSegment(rawFolder) && (normFolder == "" || normFolder == "/") {
		writeError(w, http.StatusBadRequest, "文件夹路径不能为空")
		return
	}

	deleteSourceFiles := true
	if req.DeleteSourceFiles != nil {
		deleteSourceFiles = *req.DeleteSourceFiles
	}
	deleteLocalStrm := true
	if req.DeleteLocalStrm != nil {
		deleteLocalStrm = *req.DeleteLocalStrm
	}
	notifyEmby := true
	if req.NotifyEmby != nil {
		notifyEmby = *req.NotifyEmby
	}

	ctx := r.Context()
	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	roots, _ := s.db.ListLibraryRoots(ctx, "", "")

	// Strict guardrail: never allow deleting protected roots, category roots, their ancestors, recycle bins, or traversal paths.
	if isProtectedCloudDeletePath(cfg, roots, rawFolder) ||
		isProtectedCloudDeletePath(cfg, roots, normFolder) ||
		isAncestorOfProtectedCloudPath(cfg, roots, normFolder) {
		writeError(w, http.StatusConflict, "安全防护已拦截受保护目录或分类根目录删除，请进入具体作品/合集文件夹后再操作")
		return
	}

	if deleteSourceFiles && s.engine.IsEngineBusy() {
		writeError(w, http.StatusConflict, "当前有整理或维护任务正在运行，请稍后再试")
		return
	}

	matchedItems, err := s.db.FindMediaItemsUnderTargetDir(ctx, normFolder)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	matchedHistories, err := s.db.FindHistoryUnderTargetDir(ctx, normFolder)
	if err != nil {
		writeLibraryError(w, err)
		return
	}

	warnings := make([]string, 0)
	sourceDeleted := false

	// Step 1: Delete entire source folder in one storage call when requested.
	if deleteSourceFiles {
		client, cErr := s.engine.NewStorageClient(cfg)
		if cErr != nil {
			writeError(w, http.StatusBadGateway, "初始化存储客户端失败: "+cErr.Error())
			return
		}
		if client == nil {
			writeError(w, http.StatusBadGateway, "存储客户端未初始化")
			return
		}
		if closer, ok := client.(io.Closer); ok {
			defer closer.Close()
		}

		liveScope := db.NormalizeStorageScope(storage.InstanceID(cfg, client))
		for _, m := range matchedItems {
			itemScope := db.NormalizeStorageScope(m.StorageScope)
			if itemScope == "" {
				continue
			}
			if liveScope == "" || itemScope != liveScope {
				writeError(w, http.StatusConflict, "目标文件夹所属存储实例与当前配置不一致，已拦截源文件删除")
				return
			}
		}

		targetID := ""
		for _, m := range matchedItems {
			if strings.EqualFold(cleanSlashPath(m.TargetDir), normFolder) && strings.TrimSpace(m.TargetDirID) != "" {
				targetID = strings.TrimSpace(m.TargetDirID)
				break
			}
		}
		if targetID == "" {
			resolved, rErr := client.ResolveDir(ctx, normFolder)
			if rErr != nil {
				if isFolderSourceNotFoundErr(rErr) {
					warnings = append(warnings, fmt.Sprintf("源目录已不存在，已继续清理索引记录: %s", normFolder))
				} else {
					writeError(w, http.StatusBadGateway, "解析源目录失败: "+rErr.Error())
					return
				}
			} else {
				targetID = strings.TrimSpace(resolved)
			}
		}

		if targetID != "" {
			if targetID == "/" || targetID == "0" {
				writeError(w, http.StatusConflict, "安全防护已拦截受保护目录或分类根目录删除，请进入具体作品/合集文件夹后再操作")
				return
			}
			pacer := storage.NewPacer(0, 0, 0, false, nil)
			if delErr := client.Delete(ctx, []string{targetID}, pacer, "媒体库整文件夹彻底删除: "+normFolder); delErr != nil {
				if isFolderSourceNotFoundErr(delErr) {
					warnings = append(warnings, fmt.Sprintf("源目录已不存在，已继续清理索引记录: %s", normFolder))
				} else {
					writeError(w, http.StatusBadGateway, "删除源目录失败: "+delErr.Error())
					return
				}
			} else {
				sourceDeleted = true
			}
		}
	}

	// Step 2: Clean KuraKeep media_items and history records.
	removedItems := 0
	for _, m := range matchedItems {
		if dErr := s.db.DeleteMediaItem(ctx, m.ID); dErr != nil {
			if !errors.Is(dErr, sql.ErrNoRows) {
				warnings = append(warnings, fmt.Sprintf("清理媒体库索引 #%d 失败: %v", m.ID, dErr))
			}
			continue
		}
		removedItems++
	}

	removedHistories := 0
	histMsg := "媒体库整文件夹删除 (" + path.Base(normFolder) + ")"
	for _, h := range matchedHistories {
		if strings.EqualFold(strings.TrimSpace(h.Action), "deleted_manual") {
			continue
		}
		if uErr := s.db.UpdateHistoryAction(ctx, h.ID, "deleted_manual", histMsg); uErr != nil {
			if !errors.Is(uErr, sql.ErrNoRows) {
				warnings = append(warnings, fmt.Sprintf("更新历史记录 #%d 状态失败: %v", h.ID, uErr))
			}
			continue
		}
		removedHistories++
	}

	// Step 3: Safely remove mirrored local STRM folder tree when enabled.
	strmDeleted := 0
	if deleteLocalStrm && cfg.Strm.Enabled && strings.TrimSpace(cfg.EffectiveStrmOutputRoot()) != "" {
		absRoot, rErr := strm.ResolveOutputRoot(cfg)
		if rErr != nil {
			warnings = append(warnings, "解析本地 STRM 输出目录失败: "+rErr.Error())
		} else {
			categoryHint := inferSingleFolderCategory(matchedItems, matchedHistories)
			relDir, relErr := strm.ResolveCloudTargetRelDir(cfg, categoryHint, normFolder, "")
			if relErr != nil {
				warnings = append(warnings, "解析本地 STRM 相对目录失败: "+relErr.Error())
			} else {
				trimmedRel := strings.Trim(strings.ReplaceAll(strings.TrimSpace(relDir), `\`, "/"), "/")
				if trimmedRel != "" {
					safeDir, sErr := strm.SafeJoinUnderRoot(absRoot, trimmedRel)
					if sErr != nil {
						warnings = append(warnings, "安全防护已拦截非法本地 STRM 路径: "+sErr.Error())
					} else if isProtectedLocalStrmDir(cfg, absRoot, safeDir) {
						warnings = append(warnings, fmt.Sprintf("安全防护已拦截本地 STRM 受保护目录删除: %s", safeDir))
					} else if info, statErr := os.Stat(safeDir); statErr == nil && info.IsDir() {
						if rmErr := os.RemoveAll(safeDir); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
							warnings = append(warnings, fmt.Sprintf("清理本地 STRM 目录失败 (%s): %v", filepath.Base(safeDir), rmErr))
						} else {
							strmDeleted++
							cur := filepath.Dir(safeDir)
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
					} else if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
						warnings = append(warnings, fmt.Sprintf("检查本地 STRM 目录失败 (%s): %v", filepath.Base(safeDir), statErr))
					}
				}
			}
		}
	}

	// Step 4: Best-effort Emby notification.
	embyNotified := false
	if notifyEmby {
		cli := s.embyClientForConfig(cfg)
		if cli.Configured() {
			notifiedByPath := false
			if len(cfg.Emby.PathMappings) > 0 {
				if pErr := cli.RefreshDeletedPaths(ctx, []string{normFolder}); pErr == nil {
					notifiedByPath = true
				}
			}
			if rErr := cli.TriggerLibraryRefresh(ctx, ""); rErr != nil {
				if notifiedByPath {
					embyNotified = true
				}
				warnings = append(warnings, "通知 Emby 刷新失败: "+rErr.Error())
			} else {
				embyNotified = true
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"folder":            normFolder,
		"removed_items":     removedItems,
		"removed_histories": removedHistories,
		"source_deleted":    sourceDeleted,
		"strm_deleted":      strmDeleted,
		"emby_notified":     embyNotified,
		"warnings":          warnings,
	})
}

func (s *Server) handleGetMediaItem(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	detail, err := s.library.GetItemDetail(r.Context(), id)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleUpdateMediaItem(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var upd library.ItemMetaUpdate
	if err := readJSON(r, &upd); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	detail, err := s.library.UpdateItemMeta(r.Context(), id, upd)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleDeleteMediaItem(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.db.DeleteMediaItem(r.Context(), id); err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func writePurgeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, engine.ErrPurgeConfirmRequired), errors.Is(err, engine.ErrPurgeBatchLimitExceeded):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, engine.ErrPurgeItemNotFound), errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, engine.ErrPurgeStorageMismatch),
		errors.Is(err, engine.ErrPurgeRootProtected),
		errors.Is(err, engine.ErrMaintenanceBusy),
		errors.Is(err, engine.ErrAlreadyRunning):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func (s *Server) handlePurgeMediaItem(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		Confirm         bool  `json:"confirm"`
		DeleteLocalStrm *bool `json:"delete_local_strm"`
		NotifyEmby      *bool `json:"notify_emby"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	deleteLocalStrm := true
	if req.DeleteLocalStrm != nil {
		deleteLocalStrm = *req.DeleteLocalStrm
	}
	notifyEmby := true
	if req.NotifyEmby != nil {
		notifyEmby = *req.NotifyEmby
	}
	res, err := s.engine.PurgeMediaItem(r.Context(), id, engine.PurgeMediaRequest{
		Confirm:         req.Confirm,
		DeleteLocalStrm: deleteLocalStrm,
		NotifyEmby:      notifyEmby,
	})
	if err != nil {
		writePurgeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetMediaItemNFO(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	view, err := s.library.GetNFO(r.Context(), id)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleUpdateMediaItemNFO(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		XML string `json:"xml"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	detail, err := s.library.SaveNFO(r.Context(), id, req.XML)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleRescrapeMediaItem(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var opts library.RescrapeOptions
	if err := readOptionalJSON(r, &opts); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	res, err := s.library.RescrapeItem(r.Context(), id, opts)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleReorganizeMediaItem(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var opts library.ReorganizeOptions
	if err := readOptionalJSON(r, &opts); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	res, err := s.library.ReorganizeItem(r.Context(), id, opts)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleProbeMediaItem(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.library.ProbeItem(r.Context(), id)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleCropMediaArtwork(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		X      int    `json:"x"`
		Y      int    `json:"y"`
		W      int    `json:"w"`
		H      int    `json:"h"`
		Source string `json:"source"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	src := strings.ToLower(strings.TrimSpace(req.Source))
	if src != "" && src != "fanart" && src != "poster" {
		writeError(w, http.StatusBadRequest, "不支持的裁切来源参数")
		return
	}
	if req.X < 0 || req.Y < 0 || req.W <= 0 || req.H <= 0 {
		writeError(w, http.StatusBadRequest, "裁切坐标或尺寸无效")
		return
	}
	res, err := s.library.ManualCropPoster(r.Context(), id, req.X, req.Y, req.W, req.H, src)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleWatermarkMediaArtwork(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		Badges   []string `json:"badges"`
		Position string   `json:"position"`
		Style    string   `json:"style"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	res, err := s.library.ApplyWatermarks(r.Context(), id, req.Badges, req.Position, req.Style)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleUploadMediaArtwork(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	kind := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("kind")))
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	var data []byte

	if strings.HasPrefix(ct, "multipart/form-data") {
		const maxUpload int64 = 50 << 20
		r.Body = http.MaxBytesReader(w, r.Body, maxUpload+64*1024)
		if err := r.ParseMultipartForm(cover.MaxCoverBytes); err != nil {
			writeError(w, http.StatusBadRequest, "读取上传文件失败")
			return
		}
		if k := strings.ToLower(strings.TrimSpace(r.FormValue("kind"))); k != "" {
			kind = k
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "缺少 file 上传字段")
			return
		}
		defer file.Close()
		data, err = io.ReadAll(io.LimitReader(file, maxUpload+1))
		if err != nil {
			writeError(w, http.StatusBadRequest, "读取上传内容失败")
			return
		}
		if int64(len(data)) > maxUpload {
			writeError(w, http.StatusBadRequest, "上传文件超过大小上限")
			return
		}
	} else {
		var req struct {
			Kind     string `json:"kind"`
			ImageURL string `json:"image_url"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "请求体格式错误")
			return
		}
		if k := strings.ToLower(strings.TrimSpace(req.Kind)); k != "" {
			kind = k
		}
		imgURL := strings.TrimSpace(req.ImageURL)
		if imgURL == "" {
			writeError(w, http.StatusBadRequest, "缺少 image_url")
			return
		}
		data, err = fetchRemoteImage(r.Context(), imgURL)
		if err != nil {
			writeError(w, http.StatusBadRequest, "拉取远程图片失败: "+err.Error())
			return
		}
	}

	if kind == "" {
		kind = "poster"
	}
	res, err := s.library.UploadArtwork(r.Context(), id, kind, data)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetMediaArtwork(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	kind, err := url.PathUnescape(chi.URLParam(r, "kind"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "资源类型参数无效")
		return
	}
	kind = strings.TrimSpace(kind)
	data, ct, err := s.library.GetArtworkBytes(r.Context(), id, kind)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	w.Header().Set("Content-Type", ct)
	if ct == "application/octet-stream" {
		w.Header().Set("Content-Disposition", "attachment")
	}
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleListMediaSubtitles(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	items, err := s.library.ListSubtitles(r.Context(), id)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	if items == nil {
		items = []library.SubtitleFileView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleGetMediaSubtitle(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	assetID, err := parsePathInt64(r, "assetId")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	maxLines := 200
	if v, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("max_lines"))); err == nil && v > 0 {
		maxLines = v
	}
	prev, err := s.library.ReadSubtitlePreview(r.Context(), id, assetID, maxLines)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, prev)
}

func (s *Server) handleUpdateMediaSubtitle(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	assetID, err := parsePathInt64(r, "assetId")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	view, err := s.library.SaveSubtitleEdit(r.Context(), id, assetID, req.Text)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleSearchMediaSubtitles(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var q library.SubtitleSearchQuery
	if err := readOptionalJSON(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	items, warnings, err := s.library.SearchOnlineSubtitles(r.Context(), id, q)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	if items == nil {
		items = []subtitle.Result{}
	}
	if warnings == nil {
		warnings = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":    items,
		"warnings": warnings,
	})
}

func (s *Server) handleDownloadMediaSubtitle(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		Result          *subtitle.Result `json:"result"`
		Part            int              `json:"part"`
		OverwritePolicy string           `json:"overwrite_policy"`
		TranslateMode   string           `json:"translate_mode"`
		SyncStrm        *bool            `json:"sync_strm"`
		Provider        string           `json:"provider"`
		SubID           string           `json:"id"`
		Title           string           `json:"title"`
		Lang            string           `json:"lang"`
		Filename        string           `json:"filename"`
		DownloadURL     string           `json:"download_url"`
		Score           float64          `json:"score"`
		Downloads       int              `json:"downloads"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	var res subtitle.Result
	if req.Result != nil {
		res = *req.Result
	} else {
		res = subtitle.Result{
			Provider:    req.Provider,
			ID:          req.SubID,
			Title:       req.Title,
			Lang:        req.Lang,
			Filename:    req.Filename,
			DownloadURL: req.DownloadURL,
			Score:       req.Score,
			Downloads:   req.Downloads,
		}
	}
	view, err := s.library.DownloadSubtitle(r.Context(), id, res, library.SubtitleDownloadOptions{
		Part:            req.Part,
		OverwritePolicy: req.OverwritePolicy,
		TranslateMode:   req.TranslateMode,
		SyncStrm:        req.SyncStrm,
	})
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func parseLocalStrmPlayTarget(rawURL string) (backend, ref string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil {
		return "", "", false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return "", "", false
	}
	parts := strings.Split(strings.TrimPrefix(u.EscapedPath(), "/"), "/")
	if len(parts) < 4 || parts[0] != "strm" || parts[1] != "play" {
		return "", "", false
	}
	rawBackend, bErr := url.PathUnescape(parts[2])
	rawRef, rErr := url.PathUnescape(parts[3])
	if bErr != nil || rErr != nil {
		return "", "", false
	}
	backend = strings.ToLower(strings.TrimSpace(rawBackend))
	ref = strings.TrimSpace(rawRef)
	if (backend != config.Backend115 && backend != config.BackendCD2) || ref == "" {
		return "", "", false
	}
	return backend, ref, true
}

func (s *Server) invalidateLocalStrmPlayCache(ctx context.Context, r *http.Request, rawURL string, dlSrc *storage.DownloadSource) bool {
	if s == nil || s.db == nil {
		return false
	}
	backend, ref, ok := parseLocalStrmPlayTarget(rawURL)
	if !ok {
		return false
	}
	s.playbackMu.Lock()
	pbCli := s.playbackClient
	s.playbackMu.Unlock()
	if pbCli == nil || !strings.EqualFold(pbCli.BackendName(), backend) {
		return false
	}
	inv, ok := any(pbCli).(interface{ InvalidateDirectURL(storage.DirectURLRequest) })
	if !ok || inv == nil {
		return false
	}
	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		return false
	}
	baseReq := storage.DirectURLRequest{
		Options: storage.DownloadOptions{
			Cd2HttpBaseURL:   cfg.Cover.Cd2HttpBaseURL,
			LocalMountPrefix: cfg.Cover.LocalMountPrefix,
		},
	}
	switch backend {
	case config.Backend115:
		pickCode, fileID, decErr := strm.DecodePlaybackRef115(ref)
		if decErr != nil {
			return false
		}
		baseReq.PickCode = pickCode
		baseReq.FileID = fileID
	case config.BackendCD2:
		cloudPath, decErr := strm.DecodePlaybackRefCD2(ref)
		if decErr != nil {
			return false
		}
		baseReq.FilePath = cloudPath
		baseReq.FileID = cloudPath
	default:
		return false
	}
	uas := []string{"", "Go-http-client/1.1"}
	if dlSrc != nil {
		if ua := strings.TrimSpace(resolvedHeaderValue(dlSrc.Headers, "User-Agent")); ua != "" {
			uas = append(uas, ua)
		}
	}
	if r != nil {
		if ua := strings.TrimSpace(r.UserAgent()); ua != "" {
			uas = append(uas, ua)
		}
	}
	seenUA := make(map[string]struct{}, len(uas))
	for _, ua := range uas {
		if _, dup := seenUA[ua]; dup {
			continue
		}
		seenUA[ua] = struct{}{}
		req := baseReq
		req.UserAgent = ua
		inv.InvalidateDirectURL(req)
	}
	return true
}

func (s *Server) invalidateMediaItemDirectURL(ctx context.Context, itemID int64, assetKind string, src *library.StreamSource) bool {
	if s == nil || s.db == nil || s.engine == nil {
		return false
	}
	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		return false
	}
	item, err := s.db.GetMediaItem(ctx, itemID)
	if err != nil || item == nil {
		return false
	}

	var fileID string
	var dlSrc *storage.DownloadSource
	if src != nil {
		fileID = strings.TrimSpace(src.FileID)
		dlSrc = src.DownloadSource
	}
	if fileID == "" {
		kind := strings.ToLower(strings.TrimSpace(assetKind))
		if kind == "" || kind == "video" {
			kind = "feature"
		}
		switch kind {
		case "feature":
			if files, ferr := s.db.ListMediaFiles(ctx, itemID); ferr == nil {
				for _, f := range files {
					if f.Kind == "video" || f.Kind == "strm" {
						fileID = strings.TrimSpace(f.StorageFileID)
						break
					}
				}
			}
			if fileID == "" {
				fileID = strings.TrimSpace(item.PrimaryFileID)
			}
		case "trailer":
			if assets, aerr := s.db.ListMediaAssets(ctx, itemID); aerr == nil {
				for _, a := range assets {
					if a.Kind == "trailer" && a.Status == "present" {
						fileID = strings.TrimSpace(firstNonEmptyStr(a.CloudFileID, a.LocalPath))
						break
					}
				}
			}
		}
	}
	if fileID == "" {
		return false
	}

	effCfg := cfg.Clone()
	if item.RootID > 0 {
		if root, rerr := s.db.GetLibraryRoot(ctx, item.RootID); rerr == nil && root != nil && strings.TrimSpace(root.Backend) != "" {
			effCfg.Backend = root.Backend
		}
	}

	dlOpts := storage.DownloadOptions{
		Cd2HttpBaseURL:   cfg.Cover.Cd2HttpBaseURL,
		LocalMountPrefix: cfg.Cover.LocalMountPrefix,
	}
	invalidateOn := func(cli storage.Client) bool {
		inv, ok := any(cli).(interface{ InvalidateDirectURL(storage.DirectURLRequest) })
		if !ok || inv == nil {
			return false
		}
		inv.InvalidateDirectURL(storage.DirectURLRequest{
			FileID:   fileID,
			FilePath: fileID,
			Options:  dlOpts,
		})
		if dlSrc != nil {
			if ua := strings.TrimSpace(resolvedHeaderValue(dlSrc.Headers, "User-Agent")); ua != "" {
				inv.InvalidateDirectURL(storage.DirectURLRequest{
					FileID:    fileID,
					FilePath:  fileID,
					UserAgent: ua,
					Options:   dlOpts,
				})
			}
		}
		return true
	}

	invalidated := false
	if cli, cliErr := s.engine.NewStorageClient(effCfg); cliErr == nil && cli != nil {
		if closer, ok := cli.(io.Closer); ok {
			defer closer.Close()
		}
		if invalidateOn(cli) {
			invalidated = true
		}
	}
	s.playbackMu.Lock()
	pbCli := s.playbackClient
	s.playbackMu.Unlock()
	if pbCli != nil && strings.EqualFold(pbCli.BackendName(), effCfg.Backend) {
		if invalidateOn(pbCli) {
			invalidated = true
		}
	}
	return invalidated
}

func (s *Server) handleStreamMediaItem(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.serveMediaItemStream(w, r, id)
}

func (s *Server) serveMediaItemStream(w http.ResponseWriter, r *http.Request, id int64) {
	s.serveMediaItemStreamWithFallback(w, r, id, false)
}

func (s *Server) tryServeMediaItemStream(w http.ResponseWriter, r *http.Request, id int64) bool {
	return s.serveMediaItemStreamWithFallback(w, r, id, true)
}

func canFallbackStreamResolveErr(err error) bool {
	return errors.Is(err, library.ErrNotFound) ||
		errors.Is(err, sql.ErrNoRows) ||
		errors.Is(err, library.ErrStorageMismatch) ||
		errors.Is(err, library.ErrIdentityConflict) ||
		errors.Is(err, library.ErrUnsupported)
}

func (s *Server) serveMediaItemStreamWithFallback(w http.ResponseWriter, r *http.Request, id int64, allowFallback bool) bool {
	q := r.URL.Query()
	kind := strings.TrimSpace(q.Get("kind"))
	transcode := parseQueryBool(q.Get("transcode"))
	var seekSec float64
	if raw := strings.TrimSpace(q.Get("seek")); raw != "" {
		if v, perr := strconv.ParseFloat(raw, 64); perr == nil && v > 0 {
			seekSec = v
		}
	}

	if transcode && s.transcodeSlots != nil {
		select {
		case s.transcodeSlots <- struct{}{}:
			defer func() { <-s.transcodeSlots }()
		default:
			w.Header().Set("Retry-After", "5")
			writeError(w, http.StatusTooManyRequests, "当前转码并发数已达上限，请稍后再试")
			return true
		}
	}

	src, err := s.library.ResolveStream(r.Context(), id, kind, transcode)
	if err != nil {
		if allowFallback && canFallbackStreamResolveErr(err) {
			return false
		}
		writeLibraryError(w, err)
		return true
	}
	if src == nil || src.DownloadSource == nil {
		if allowFallback {
			return false
		}
		writeError(w, http.StatusNotFound, "找不到可播放的流媒体源")
		return true
	}

	if transcode {
		if rawURL := strings.TrimSpace(src.DownloadSource.URL); rawURL != "" {
			if err := netguard.ValidateNoCloudMetadataURLWithDNS(r.Context(), rawURL); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return true
			}
		}
		cmd, err := s.library.BuildFFmpegCommand(r.Context(), src.DownloadSource, true, seekSec)
		if err != nil {
			writeLibraryError(w, err)
			return true
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return true
		}
		if err := cmd.Start(); err != nil {
			writeError(w, http.StatusInternalServerError, "启动转码进程失败: "+err.Error())
			return true
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, stdout)
		_ = cmd.Wait()
		return true
	}

	if lp := strings.TrimSpace(src.DownloadSource.LocalPath); lp != "" {
		f, err := os.Open(lp)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				if allowFallback {
					return false
				}
				writeError(w, http.StatusNotFound, "本地媒体文件不存在")
				return true
			}
			writeError(w, http.StatusInternalServerError, err.Error())
			return true
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return true
		}
		if src.ContentType != "" {
			w.Header().Set("Content-Type", src.ContentType)
		}
		http.ServeContent(w, r, src.FileName, st.ModTime(), f)
		return true
	}

	doStreamRequest := func(dlSrc *storage.DownloadSource) (*http.Response, error) {
		rawURL := strings.TrimSpace(dlSrc.URL)
		parsed, uerr := url.Parse(rawURL)
		if uerr != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return nil, errors.New("不支持的流媒体协议")
		}
		upReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		for k, v := range dlSrc.Headers {
			upReq.Header.Set(k, v)
		}
		if rng := r.Header.Get("Range"); rng != "" {
			upReq.Header.Set("Range", rng)
		}
		if ifRng := r.Header.Get("If-Range"); ifRng != "" {
			upReq.Header.Set("If-Range", ifRng)
		}
		return safeStreamProxyClient.Do(upReq)
	}

	rawURL := strings.TrimSpace(src.DownloadSource.URL)
	parsed, uerr := url.Parse(rawURL)
	if uerr != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		writeError(w, http.StatusBadRequest, "不支持的流媒体协议")
		return true
	}

	resp, err := doStreamRequest(src.DownloadSource)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return true
	}

	shouldRetry := false
	if resp.StatusCode == http.StatusForbidden {
		if src.DownloadSource.Cached {
			shouldRetry = s.invalidateMediaItemDirectURL(r.Context(), id, kind, src)
		} else {
			shouldRetry = s.invalidateLocalStrmPlayCache(r.Context(), r, rawURL, src.DownloadSource)
		}
	}
	if shouldRetry {
		_ = resp.Body.Close()
		freshSrc, freshErr := s.library.ResolveStream(r.Context(), id, kind, transcode)
		if freshErr != nil {
			writeLibraryError(w, freshErr)
			return true
		}
		if freshSrc == nil || freshSrc.DownloadSource == nil {
			writeError(w, http.StatusNotFound, "找不到可播放的流媒体源")
			return true
		}
		retryURL := strings.TrimSpace(freshSrc.DownloadSource.URL)
		retryParsed, retryUErr := url.Parse(retryURL)
		if retryUErr != nil || (retryParsed.Scheme != "http" && retryParsed.Scheme != "https") {
			writeError(w, http.StatusBadRequest, "不支持的流媒体协议")
			return true
		}
		retryResp, retryErr := doStreamRequest(freshSrc.DownloadSource)
		if retryErr != nil {
			writeError(w, http.StatusBadGateway, retryErr.Error())
			return true
		}
		src = freshSrc
		resp = retryResp
	}
	defer resp.Body.Close()

	for _, hdr := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if v := resp.Header.Get(hdr); v != "" {
			w.Header().Set(hdr, v)
		}
	}
	if w.Header().Get("Content-Type") == "" && src.ContentType != "" {
		w.Header().Set("Content-Type", src.ContentType)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
	return true
}

func (s *Server) matchMediaItemForHistory(ctx context.Context, h *db.HistoryItem, items []db.MediaItem) int64 {
	if h == nil || len(items) == 0 {
		return 0
	}
	wantStems := make([]string, 0, len(h.KeptFiles)+1)
	seenStem := make(map[string]struct{})
	addStem := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		stem := stripFileExtLower(trimmed)
		if stem == "" {
			return
		}
		if _, dup := seenStem[stem]; dup {
			return
		}
		seenStem[stem] = struct{}{}
		wantStems = append(wantStems, stem)
	}
	for _, kf := range h.KeptFiles {
		addStem(kf)
	}
	addStem(h.OriginalName)
	if len(wantStems) == 0 {
		return 0
	}

	var matchedID int64
	matchedCount := 0
	for _, it := range items {
		files, _ := s.db.ListMediaFiles(ctx, it.ID)
		hit := false
		for _, stem := range wantStems {
			if mediaItemMatchesEmbyHint(it, files, "", stem) {
				hit = true
				break
			}
		}
		if hit {
			matchedID = it.ID
			matchedCount++
		}
	}
	if matchedCount == 1 {
		return matchedID
	}
	return 0
}

// handleStreamHistoryItem handles GET /api/history/{id}/stream.
func (s *Server) handleStreamHistoryItem(w http.ResponseWriter, r *http.Request) {
	id, err := parseIDParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx := r.Context()
	h, err := s.db.GetHistory(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "历史记录不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if h == nil {
		writeError(w, http.StatusNotFound, "历史记录不存在")
		return
	}

	triedIDs := make(map[int64]struct{}, 3)
	tryItem := func(mediaID int64) bool {
		if mediaID <= 0 {
			return false
		}
		if _, tried := triedIDs[mediaID]; tried {
			return false
		}
		triedIDs[mediaID] = struct{}{}
		return s.tryServeMediaItemStream(w, r, mediaID)
	}

	if m, mErr := s.db.FindMediaItemByHistoryID(ctx, h.ID); mErr == nil && m != nil {
		if tryItem(m.ID) {
			return
		}
	}

	embyID := strings.TrimSpace(h.EmbyItemID)
	if embyID != "" {
		if m, mErr := s.db.FindMediaItemByEmbyItemID(ctx, embyID); mErr == nil && m != nil {
			if tryItem(m.ID) {
				return
			}
		}
	}

	if targetDir := strings.TrimSpace(h.TargetDir); targetDir != "" {
		if items, lErr := s.db.FindMediaItemsByTargetDir(ctx, targetDir); lErr == nil && len(items) > 0 {
			if len(items) == 1 {
				if tryItem(items[0].ID) {
					return
				}
			} else if matchedID := s.matchMediaItemForHistory(ctx, h, items); matchedID > 0 {
				if tryItem(matchedID) {
					return
				}
			}
		}
	}

	if embyID != "" {
		if cfg, cfgErr := s.db.LoadConfig(ctx); cfgErr == nil {
			cli := s.embyClientForConfig(cfg)
			if cli.Configured() {
				s.proxyEmbyVideoStream(w, r, cfg, cli, embyID)
				return
			}
		}
	}

	writeError(w, http.StatusNotFound, "该入库记录暂无可播放的媒体源（可能尚未建库或已删除）")
}

func (s *Server) handleBackfillSummary(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var rootID int64
	if raw := strings.TrimSpace(q.Get("root_id")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			rootID = v
		}
	}
	sum, err := s.library.GetBackfillSummary(r.Context(), rootID, strings.TrimSpace(q.Get("category_id")))
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	if sum.MissingByKind == nil {
		sum.MissingByKind = map[string]int{}
	}
	writeJSON(w, http.StatusOK, sum)
}

func (s *Server) handleBackfillRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		library.BackfillOptions
		Async bool `json:"async"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if req.Async {
		progress, err := s.library.StartBackfillAsync(context.Background(), req.BackfillOptions)
		if err != nil {
			writeLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{
			"ok":       true,
			"accepted": true,
			"progress": progress,
		})
		return
	}
	res, err := s.library.RunBackfill(r.Context(), req.BackfillOptions)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleBackfillStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.library.GetBackfillProgress())
}

func (s *Server) handleBackfillMisplacedPreview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var rootID int64
	if raw := strings.TrimSpace(q.Get("root_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeError(w, http.StatusBadRequest, "root_id 参数无效")
			return
		}
		rootID = v
	}
	preview, err := s.library.PreviewMisplacedLocalArtwork(r.Context(), rootID, strings.TrimSpace(q.Get("category_id")))
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	if preview.Items == nil {
		preview.Items = []library.MisplacedArtworkEntry{}
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) handleBackfillMisplacedRepair(w http.ResponseWriter, r *http.Request) {
	var opts library.MisplacedArtworkRepairOptions
	if err := readOptionalJSON(r, &opts); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	res, err := s.library.RepairMisplacedLocalArtwork(r.Context(), opts)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleBatchRescrape(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ItemIDs []int64                  `json:"item_ids"`
		Options *library.RescrapeOptions `json:"options"`
		library.RescrapeOptions
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.ItemIDs) == 0 {
		writeError(w, http.StatusBadRequest, "item_ids 不能为空")
		return
	}
	opts := req.RescrapeOptions
	if req.Options != nil {
		opts = *req.Options
	}
	res, err := s.library.BatchRescrape(r.Context(), req.ItemIDs, opts)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleBatchProbe(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ItemIDs []int64 `json:"item_ids"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.ItemIDs) == 0 {
		writeError(w, http.StatusBadRequest, "item_ids 不能为空")
		return
	}
	res, err := s.library.BatchProbe(r.Context(), req.ItemIDs)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func dedupeMediaItemIDs(itemIDs []int64) []int64 {
	out := make([]int64, 0, len(itemIDs))
	seen := make(map[int64]struct{}, len(itemIDs))
	for _, id := range itemIDs {
		if id <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func (s *Server) handleBatchRescrapeStart(w http.ResponseWriter, r *http.Request) {
	if s.library == nil {
		writeError(w, http.StatusServiceUnavailable, "媒体库服务未初始化")
		return
	}
	var req struct {
		ItemIDs []int64                  `json:"item_ids"`
		Options *library.RescrapeOptions `json:"options"`
		library.RescrapeOptions
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	ids := dedupeMediaItemIDs(req.ItemIDs)
	if len(ids) == 0 {
		writeError(w, http.StatusBadRequest, "item_ids 不能为空")
		return
	}
	opts := req.RescrapeOptions
	if req.Options != nil {
		opts = *req.Options
	}

	taskCtx, cancel := context.WithCancel(context.Background())
	snap, ok := s.engine.BgTasks().Begin(engine.BgKindMediaRescrape, "批量重新刮削", len(ids), 0, true, cancel, nil)
	if !ok {
		cancel()
		writeError(w, http.StatusConflict, "已有批量重新刮削任务正在运行")
		return
	}

	s.engine.RunBgTracked(func(bgCtx context.Context) {
		stop := context.AfterFunc(bgCtx, cancel)
		defer stop()
		defer cancel()

		var (
			succeeded int
			failed    int
			errs      []string
		)
		for i, id := range ids {
			if taskCtx.Err() != nil {
				remaining := len(ids) - i
				if remaining > 0 {
					failed += remaining
					errs = append(errs, fmt.Sprintf("任务已取消，剩余 %d 项中止", remaining))
				}
				break
			}
			label := fmt.Sprintf("#%d", id)
			if s.db != nil {
				if it, gErr := s.db.GetMediaItem(taskCtx, id); gErr == nil && it != nil {
					label = firstNonEmptyStr(it.Title, it.Number, label)
				}
			}
			s.engine.BgTasks().Update(engine.BgKindMediaRescrape, func(st *engine.BgTaskSnapshot) {
				st.Total = len(ids)
				st.Done = i
				st.Succeeded = succeeded
				st.Failed = failed
				st.Current = label
				st.Message = fmt.Sprintf("正在重新刮削 (%d/%d): %s", i+1, len(ids), label)
			})

			res, err := s.library.RescrapeItem(taskCtx, id, opts)
			if err != nil {
				failed++
				errs = append(errs, fmt.Sprintf("%s: %v", label, err))
				s.engine.BgTasks().Update(engine.BgKindMediaRescrape, func(st *engine.BgTaskSnapshot) {
					st.Total = len(ids)
					st.Done = i + 1
					st.Succeeded = succeeded
					st.Failed = failed
					st.Current = label
				})
				var stopErr *storage.StopRunError
				if errors.As(err, &stopErr) || taskCtx.Err() != nil {
					remaining := len(ids) - (i + 1)
					if remaining > 0 {
						failed += remaining
						errs = append(errs, fmt.Sprintf("任务中止，剩余 %d 项未执行", remaining))
					}
					break
				}
				continue
			}

			doneLabel := label
			if res != nil {
				if t := strings.TrimSpace(res.Movie.Title); t != "" {
					doneLabel = t
				} else if res.Item != nil && strings.TrimSpace(res.Item.Item.Title) != "" {
					doneLabel = strings.TrimSpace(res.Item.Item.Title)
				}
			}
			succeeded++
			s.engine.BgTasks().Update(engine.BgKindMediaRescrape, func(st *engine.BgTaskSnapshot) {
				st.Total = len(ids)
				st.Done = i + 1
				st.Succeeded = succeeded
				st.Failed = failed
				st.Current = doneLabel
			})
		}

		status := engine.BgTaskDone
		msg := ""
		if taskCtx.Err() != nil {
			status = engine.BgTaskCancelled
			msg = fmt.Sprintf("已停止：成功 %d，失败 %d", succeeded, failed)
		} else if failed > 0 && succeeded == 0 {
			status = engine.BgTaskFailed
			msg = fmt.Sprintf("批量重新刮削失败：%d 项未通过", failed)
		} else if failed > 0 {
			msg = fmt.Sprintf("部分完成：成功 %d，失败 %d", succeeded, failed)
		} else {
			msg = fmt.Sprintf("批量重新刮削完成：共 %d 项", succeeded)
		}

		s.engine.BgTasks().Finish(engine.BgKindMediaRescrape, status, msg, errs, func(st *engine.BgTaskSnapshot) {
			st.Total = len(ids)
			st.Done = succeeded + failed
			st.Succeeded = succeeded
			st.Failed = failed
			st.Current = ""
			if st.Meta == nil {
				st.Meta = make(map[string]any)
			}
			st.Meta["item_ids"] = ids
		})
	})

	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleBatchProbeStart(w http.ResponseWriter, r *http.Request) {
	if s.library == nil {
		writeError(w, http.StatusServiceUnavailable, "媒体库服务未初始化")
		return
	}
	var req struct {
		ItemIDs []int64 `json:"item_ids"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	ids := dedupeMediaItemIDs(req.ItemIDs)
	if len(ids) == 0 {
		writeError(w, http.StatusBadRequest, "item_ids 不能为空")
		return
	}
	if len(ids) > library.MaxBatchProbeItems {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("单次批量探测最多支持 %d 条，当前请求 %d 条，请分批执行", library.MaxBatchProbeItems, len(ids)))
		return
	}

	taskCtx, cancel := context.WithCancel(context.Background())
	snap, ok := s.engine.BgTasks().Begin(engine.BgKindMediaProbe, "批量画质探测", len(ids), 0, true, cancel, nil)
	if !ok {
		cancel()
		writeError(w, http.StatusConflict, "已有批量画质探测任务正在运行")
		return
	}

	s.engine.RunBgTracked(func(bgCtx context.Context) {
		stop := context.AfterFunc(bgCtx, cancel)
		defer stop()
		defer cancel()

		var (
			succeeded int
			failed    int
			errs      []string
		)
		for i, id := range ids {
			if taskCtx.Err() != nil {
				remaining := len(ids) - i
				if remaining > 0 {
					failed += remaining
					errs = append(errs, fmt.Sprintf("任务已取消，剩余 %d 项中止", remaining))
				}
				break
			}
			label := fmt.Sprintf("#%d", id)
			if s.db != nil {
				if it, gErr := s.db.GetMediaItem(taskCtx, id); gErr == nil && it != nil {
					label = firstNonEmptyStr(it.Title, it.Number, label)
				}
			}
			s.engine.BgTasks().Update(engine.BgKindMediaProbe, func(st *engine.BgTaskSnapshot) {
				st.Total = len(ids)
				st.Done = i
				st.Succeeded = succeeded
				st.Failed = failed
				st.Current = label
				st.Message = fmt.Sprintf("正在画质探测 (%d/%d): %s", i+1, len(ids), label)
			})

			pr, err := s.library.ProbeItem(taskCtx, id)
			if err != nil {
				failed++
				errs = append(errs, fmt.Sprintf("%s: %v", label, err))
				s.engine.BgTasks().Update(engine.BgKindMediaProbe, func(st *engine.BgTaskSnapshot) {
					st.Total = len(ids)
					st.Done = i + 1
					st.Succeeded = succeeded
					st.Failed = failed
					st.Current = label
				})
				var stopErr *storage.StopRunError
				if errors.As(err, &stopErr) || taskCtx.Err() != nil {
					remaining := len(ids) - (i + 1)
					if remaining > 0 {
						failed += remaining
						errs = append(errs, fmt.Sprintf("任务中止，剩余 %d 项未执行", remaining))
					}
					break
				}
				continue
			}
			if pr == nil || !pr.Probed {
				failed++
				errMsg := "探测失败"
				if pr != nil && strings.TrimSpace(pr.Error) != "" {
					errMsg = pr.Error
				}
				errs = append(errs, fmt.Sprintf("%s: %s", label, errMsg))
				s.engine.BgTasks().Update(engine.BgKindMediaProbe, func(st *engine.BgTaskSnapshot) {
					st.Total = len(ids)
					st.Done = i + 1
					st.Succeeded = succeeded
					st.Failed = failed
					st.Current = label
				})
				continue
			}

			succeeded++
			s.engine.BgTasks().Update(engine.BgKindMediaProbe, func(st *engine.BgTaskSnapshot) {
				st.Total = len(ids)
				st.Done = i + 1
				st.Succeeded = succeeded
				st.Failed = failed
				st.Current = label
			})
		}

		status := engine.BgTaskDone
		msg := ""
		if taskCtx.Err() != nil {
			status = engine.BgTaskCancelled
			msg = fmt.Sprintf("已停止：成功 %d，失败 %d", succeeded, failed)
		} else if failed > 0 && succeeded == 0 {
			status = engine.BgTaskFailed
			msg = fmt.Sprintf("批量画质探测失败：%d 项未通过", failed)
		} else if failed > 0 {
			msg = fmt.Sprintf("部分完成：成功 %d，失败 %d", succeeded, failed)
		} else {
			msg = fmt.Sprintf("批量画质探测完成：共 %d 项", succeeded)
		}

		s.engine.BgTasks().Finish(engine.BgKindMediaProbe, status, msg, errs, func(st *engine.BgTaskSnapshot) {
			st.Total = len(ids)
			st.Done = succeeded + failed
			st.Succeeded = succeeded
			st.Failed = failed
			st.Current = ""
			if st.Meta == nil {
				st.Meta = make(map[string]any)
			}
			st.Meta["item_ids"] = ids
		})
	})

	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleBatchPurgeMedia(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ItemIDs         []int64 `json:"item_ids"`
		Confirm         bool    `json:"confirm"`
		DeleteLocalStrm *bool   `json:"delete_local_strm"`
		NotifyEmby      *bool   `json:"notify_emby"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.ItemIDs) == 0 {
		writeError(w, http.StatusBadRequest, "item_ids 不能为空")
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, engine.ErrPurgeConfirmRequired.Error())
		return
	}
	deleteLocalStrm := true
	if req.DeleteLocalStrm != nil {
		deleteLocalStrm = *req.DeleteLocalStrm
	}
	notifyEmby := true
	if req.NotifyEmby != nil {
		notifyEmby = *req.NotifyEmby
	}
	res, err := s.engine.BatchPurgeMediaItems(r.Context(), req.ItemIDs, engine.PurgeMediaRequest{
		Confirm:         req.Confirm,
		DeleteLocalStrm: deleteLocalStrm,
		NotifyEmby:      notifyEmby,
	})
	if err != nil {
		writePurgeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleBatchPurgeMediaStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ItemIDs         []int64 `json:"item_ids"`
		Confirm         bool    `json:"confirm"`
		DeleteLocalStrm *bool   `json:"delete_local_strm"`
		NotifyEmby      *bool   `json:"notify_emby"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.ItemIDs) == 0 {
		writeError(w, http.StatusBadRequest, "item_ids 不能为空")
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, engine.ErrPurgeConfirmRequired.Error())
		return
	}
	deleteLocalStrm := true
	if req.DeleteLocalStrm != nil {
		deleteLocalStrm = *req.DeleteLocalStrm
	}
	notifyEmby := true
	if req.NotifyEmby != nil {
		notifyEmby = *req.NotifyEmby
	}
	snap, err := s.engine.StartBatchPurgeAsync(req.ItemIDs, engine.PurgeMediaRequest{
		Confirm:         req.Confirm,
		DeleteLocalStrm: deleteLocalStrm,
		NotifyEmby:      notifyEmby,
	})
	if err != nil {
		writePurgeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleListScrapeJobs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 100
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			limit = v
		}
	}
	jobs, err := s.engine.ListScrapeJobs(r.Context(), strings.TrimSpace(q.Get("status")), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if jobs == nil {
		jobs = []db.ScrapeJob{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": jobs})
}

func (s *Server) handleClearScrapeJobs(w http.ResponseWriter, r *http.Request) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	deleted, err := s.db.ClearScrapeJobs(r.Context(), status)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"deleted": deleted,
	})
}

func (s *Server) handleRetryScrapeJob(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	job, err := s.db.GetScrapeJob(r.Context(), id)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	var updated *db.ScrapeJob
	if strings.HasPrefix(job.JobKey, "backfill:") || job.MediaItemID > 0 {
		updated, err = s.library.RetryJob(r.Context(), id)
	} else {
		updated, err = s.engine.RetryScrapeJob(r.Context(), id)
	}
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleListOrganizePlans(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var runID int64
	if raw := strings.TrimSpace(q.Get("run_id")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			runID = v
		}
	}
	limit := 100
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			limit = v
		}
	}
	plans, err := s.engine.ListOrganizePlans(r.Context(), runID, strings.TrimSpace(q.Get("source_key")), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if plans == nil {
		plans = []db.OrganizePlanRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": plans})
}

func (s *Server) handleApproveOrganizePlan(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	hist, err := s.engine.ApproveOrganizePlan(r.Context(), id)
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			writeError(w, http.StatusNotFound, "整理计划不存在")
		case errors.Is(err, engine.ErrMaintenanceBusy), errors.Is(err, engine.ErrAlreadyRunning):
			writeError(w, http.StatusConflict, err.Error())
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"record": hist,
	})
}
