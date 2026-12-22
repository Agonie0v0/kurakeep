package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/engine"
)

func (s *Server) resolveEffectiveDryRun(ctx context.Context, explicit *bool) (bool, error) {
	if explicit != nil {
		return *explicit, nil
	}
	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		return true, err
	}
	return cfg.Engine.DryRun, nil
}

func isTruthyQuery(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (s *Server) handleListInbox(w http.ResponseWriter, r *http.Request) {
	route := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("route")))
	switch route {
	case "", "all", "mixed":
	default:
		cfg, err := s.db.LoadConfig(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if _, ok := cfg.CategoryByID(route); !ok {
			writeError(w, http.StatusBadRequest, "无效的 route 参数")
			return
		}
	}

	opts := engine.InboxListOptions{
		CacheOnly:    isTruthyQuery(r.URL.Query().Get("cache_only")),
		PreferCache:  isTruthyQuery(r.URL.Query().Get("prefer_cache")),
		ForceRefresh: isTruthyQuery(r.URL.Query().Get("refresh")),
	}
	res, err := s.engine.ListInboxEntriesWithOptions(r.Context(), route, opts)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func hasParentTraversalSegment(raw string) bool {
	s := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func normalizeInboxPathForCheck(cfg config.AppConfig, backend, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if backend == config.BackendLocal && strings.TrimSpace(cfg.LocalRoot) != "" {
		if absRoot, err := filepath.Abs(strings.TrimSpace(cfg.LocalRoot)); err == nil {
			if filepath.IsAbs(trimmed) {
				if absCandidate, cErr := filepath.Abs(trimmed); cErr == nil && isWithinOSDir(absRoot, absCandidate) {
					if rel, rErr := filepath.Rel(absRoot, absCandidate); rErr == nil {
						relSlash := filepath.ToSlash(rel)
						if relSlash == "." || relSlash == "" {
							return "/"
						}
						return cleanSlashPath("/" + relSlash)
					}
				}
			}
		}
	}
	return cleanSlashPath(trimmed)
}

func configuredInboxRoots(cfg config.AppConfig) []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		if _, ok := seen[trimmed]; ok {
			return
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	add(cfg.MixedInbox)
	add(cfg.Article.Inbox)
	add(cfg.JavInbox)
	add(cfg.CnInbox)
	for _, cat := range cfg.EffectiveCategories() {
		add(cat.InboxDir)
	}
	return out
}

func resolveLocalInboxOSPath(cfg config.AppConfig, raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	localRoot := strings.TrimSpace(cfg.LocalRoot)
	if localRoot == "" {
		abs, err := filepath.Abs(trimmed)
		if err != nil {
			return "", false
		}
		return filepath.Clean(abs), true
	}
	absRoot, err := filepath.Abs(localRoot)
	if err != nil {
		return "", false
	}
	absRoot = filepath.Clean(absRoot)
	if filepath.VolumeName(trimmed) != "" {
		absCandidate, cErr := filepath.Abs(trimmed)
		if cErr != nil {
			return "", false
		}
		absCandidate = filepath.Clean(absCandidate)
		if !isWithinOSDir(absRoot, absCandidate) {
			return "", false
		}
		return absCandidate, true
	}
	if filepath.IsAbs(trimmed) {
		if absCandidate, cErr := filepath.Abs(trimmed); cErr == nil && isWithinOSDir(absRoot, filepath.Clean(absCandidate)) {
			return filepath.Clean(absCandidate), true
		}
	}
	relSlash := strings.TrimPrefix(cleanSlashPath(trimmed), "/")
	return filepath.Clean(filepath.Join(absRoot, filepath.FromSlash(relSlash))), true
}

func isRefWithinConfiguredInboxes(cfg config.AppConfig, ref string) bool {
	backend := normalizedBackend(cfg)
	if backend != config.BackendCD2 && backend != config.BackendLocal {
		return true
	}
	roots := configuredInboxRoots(cfg)
	if len(roots) == 0 {
		return false
	}
	if hasParentTraversalSegment(ref) {
		return false
	}
	normRef := normalizeInboxPathForCheck(cfg, backend, ref)
	if normRef == "" {
		return false
	}
	var realRef string
	if backend == config.BackendLocal {
		refOS, ok := resolveLocalInboxOSPath(cfg, ref)
		if !ok {
			return false
		}
		realRef = evalSymlinksBestEffort(refOS)
	}
	caseFold := backend == config.BackendLocal && runtime.GOOS == "windows"
	cmpRef := normRef
	if caseFold {
		cmpRef = strings.ToLower(cmpRef)
	}
	for _, root := range roots {
		normRoot := normalizeInboxPathForCheck(cfg, backend, root)
		if normRoot == "" {
			continue
		}
		cmpRoot := normRoot
		if caseFold {
			cmpRoot = strings.ToLower(cmpRoot)
		}
		if !(cmpRoot == "/" || cmpRef == cmpRoot || strings.HasPrefix(cmpRef, cmpRoot+"/")) {
			continue
		}
		if backend == config.BackendLocal {
			rootOS, ok := resolveLocalInboxOSPath(cfg, root)
			if !ok {
				continue
			}
			realRoot := evalSymlinksBestEffort(rootOS)
			if !isWithinOSDir(realRoot, realRef) {
				continue
			}
		}
		return true
	}
	return false
}

func (s *Server) handleListInboxChildren(w http.ResponseWriter, r *http.Request) {
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		writeError(w, http.StatusBadRequest, "ref 参数不能为空")
		return
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !isRefWithinConfiguredInboxes(cfg, ref) {
		writeError(w, http.StatusForbidden, "禁止访问收件箱目录范围之外的路径")
		return
	}

	forceRefresh := isTruthyQuery(r.URL.Query().Get("refresh"))
	opts := engine.InboxListOptions{
		CacheOnly:    isTruthyQuery(r.URL.Query().Get("cache_only")),
		PreferCache:  !forceRefresh,
		ForceRefresh: forceRefresh,
	}
	res, err := s.engine.ListInboxChildrenWithOptions(r.Context(), ref, opts)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handlePrepareInbox(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items  []engine.InboxTargetItem `json:"items"`
		Scrape *bool                    `json:"scrape"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.Items) == 0 {
		writeError(w, http.StatusBadRequest, "items 不能为空")
		return
	}
	scrape := true
	if req.Scrape != nil {
		scrape = *req.Scrape
	}

	res, err := s.engine.PrepareInboxItems(r.Context(), req.Items, scrape)
	if err != nil {
		switch {
		case errors.Is(err, engine.ErrNotConfigured):
			writeError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, engine.ErrAlreadyRunning), errors.Is(err, engine.ErrMaintenanceBusy):
			writeError(w, http.StatusConflict, err.Error())
		default:
			writeError(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleOrganizeInbox(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items  []engine.InboxTargetItem `json:"items"`
		DryRun *bool                    `json:"dry_run"`
		Scrape *bool                    `json:"scrape"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.Items) == 0 {
		writeError(w, http.StatusBadRequest, "items 不能为空")
		return
	}
	dryRun, dryErr := s.resolveEffectiveDryRun(r.Context(), req.DryRun)
	if dryErr != nil {
		writeError(w, http.StatusInternalServerError, dryErr.Error())
		return
	}
	scrape := true
	if req.Scrape != nil {
		scrape = *req.Scrape
	}

	for i := range req.Items {
		req.Items[i].RequirePreviewVersion = !dryRun
	}
	res, err := s.engine.OrganizeInboxItems(r.Context(), req.Items, dryRun, scrape)
	if err != nil {
		switch {
		case errors.Is(err, engine.ErrAlreadyRunning), errors.Is(err, engine.ErrMaintenanceBusy):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, engine.ErrNotConfigured):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleOrganizeInboxStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items  []engine.InboxTargetItem `json:"items"`
		DryRun *bool                    `json:"dry_run"`
		Scrape *bool                    `json:"scrape"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.Items) == 0 {
		writeError(w, http.StatusBadRequest, "items 不能为空")
		return
	}
	dryRun, dryErr := s.resolveEffectiveDryRun(r.Context(), req.DryRun)
	if dryErr != nil {
		writeError(w, http.StatusInternalServerError, dryErr.Error())
		return
	}
	scrape := true
	if req.Scrape != nil {
		scrape = *req.Scrape
	}

	for i := range req.Items {
		req.Items[i].RequirePreviewVersion = !dryRun
	}
	snap, err := s.engine.StartOrganizeInboxAsync(req.Items, dryRun, scrape)
	if err != nil {
		switch {
		case errors.Is(err, engine.ErrAlreadyRunning), errors.Is(err, engine.ErrMaintenanceBusy):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, engine.ErrNotConfigured):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleDismissInbox(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items []engine.InboxTargetItem `json:"items"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.Items) == 0 {
		writeError(w, http.StatusBadRequest, "items 不能为空")
		return
	}

	dismissed, err := s.engine.DismissInboxItems(r.Context(), req.Items)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"dismissed": dismissed,
	})
}

func (s *Server) handleRestoreReview(w http.ResponseWriter, r *http.Request) {
	id, err := parseReviewID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的条目 ID")
		return
	}
	if err := s.engine.RestoreReviewItem(r.Context(), id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "待确认条目不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
