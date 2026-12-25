package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/archive"
	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

const errStorageNotConfigured = "云盘存储尚未配置，请先在设置中填写 CloudDrive2 / 115 连接信息"

var (
	junkExts     = map[string]struct{}{".txt": {}, ".url": {}, ".html": {}, ".htm": {}, ".apk": {}, ".torrent": {}, ".lnk": {}}
	subtitleExts = map[string]struct{}{".srt": {}, ".ass": {}, ".ssa": {}, ".sub": {}, ".vtt": {}, ".sup": {}, ".idx": {}}
	imageExts    = map[string]struct{}{".jpg": {}, ".jpeg": {}, ".png": {}, ".webp": {}, ".gif": {}, ".bmp": {}}

	maxExplorerFallbackUploadBytes int64 = 64 << 20
	maxExplorerSpoolBytes          int64 = 512 << 20
	maxExplorerStreamUploadBytes   int64 = 16 << 30
)

type explorerRoot struct {
	Key        string `json:"key"`
	Label      string `json:"label"`
	Tag        string `json:"tag"`
	Ref        string `json:"ref"`
	Configured bool   `json:"configured"`
	CategoryID string `json:"category_id,omitempty"`
}

type explorerBreadcrumb struct {
	Name string `json:"name"`
	Ref  string `json:"ref"`
}

type explorerCapabilities struct {
	CanSearch            bool `json:"can_search"`
	CanOfflineDownload   bool `json:"can_offline_download"`
	CanAddShareLink      bool `json:"can_add_share_link"`
	CanDeletePermanently bool `json:"can_delete_permanently"`
	CanSyncFromCloud     bool `json:"can_sync_from_cloud"`
	CanCopy              bool `json:"can_copy"`
	CanMove              bool `json:"can_move"`
	CanUpload            bool `json:"can_upload"`
	CanDownload          bool `json:"can_download"`
	ReadOnly             bool `json:"read_only"`
}

type explorerItem struct {
	ID                   string `json:"id"`
	Name                 string `json:"name"`
	FullPath             string `json:"full_path,omitempty"`
	IsDir                bool   `json:"is_dir"`
	Size                 int64  `json:"size"`
	Mtime                int64  `json:"mtime"`
	Kind                 string `json:"kind"`
	IsJunk               bool   `json:"is_junk"`
	CanDeletePermanently bool   `json:"can_delete_permanently,omitempty"`
	ReadOnly             bool   `json:"read_only,omitempty"`
	HasDetail            bool   `json:"has_detail,omitempty"`
}

func normalizedBackend(cfg config.AppConfig) string {
	b := strings.ToLower(strings.TrimSpace(cfg.Backend))
	if b == "" {
		return config.BackendCD2
	}
	return b
}

func backendRootRef(backend string) string {
	if backend == config.Backend115 {
		return "0"
	}
	return "/"
}

// openExplorerClient loads config and opens a storage client; on failure it writes the HTTP error itself.
func (s *Server) openExplorerClient(w http.ResponseWriter, r *http.Request) (config.AppConfig, storage.Client, func(), bool) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return cfg, nil, nil, false
	}
	if !hasStorageCreds(cfg) {
		writeError(w, http.StatusBadRequest, errStorageNotConfigured)
		return cfg, nil, nil, false
	}
	client, err := s.engine.NewStorageClient(cfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, "云盘存储连接失败: "+err.Error())
		return cfg, nil, nil, false
	}
	closeFn := func() {
		if closer, ok := client.(io.Closer); ok {
			_ = closer.Close()
		}
	}
	return cfg, client, closeFn, true
}

func explorerPacer(cfg config.AppConfig) *storage.Pacer {
	return storage.NewPacer(0, 0, cfg.Engine.MaxOpsPerRun, false, nil)
}

func (s *Server) auditExplorer(ctx context.Context, msg string) {
	_ = s.db.InsertLog(ctx, &db.LogEntry{Level: "INFO", Module: "explorer", Message: msg})
}

func (s *Server) handleExplorerRoots(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	backend := normalizedBackend(cfg)
	creds := hasStorageCreds(cfg)

	items := []explorerRoot{
		{Key: "root", Label: "云盘根目录", Tag: "root", Ref: backendRootRef(backend), Configured: creds},
	}
	mixedRef := strings.TrimSpace(cfg.MixedInbox)
	items = append(items, explorerRoot{
		Key:        "mixed_inbox",
		Label:      "混合收件箱",
		Tag:        "inbox",
		Ref:        mixedRef,
		Configured: creds && mixedRef != "",
	})
	if cfg.Article.Inbox != "" {
		items = append(items, explorerRoot{Key: "article_inbox", Label: "Article 收件箱", Tag: "inbox", Ref: cfg.Article.Inbox, Configured: creds})
	}
	cats := cfg.EnabledCategories()
	for _, cat := range cats {
		ref := strings.TrimSpace(cat.InboxDir)
		items = append(items, explorerRoot{
			Key:        cat.ID + "_inbox",
			Label:      cat.Name + "收件箱",
			Tag:        "inbox",
			Ref:        ref,
			Configured: creds && ref != "",
			CategoryID: cat.ID,
		})
	}
	for _, cat := range cats {
		ref := strings.TrimSpace(cat.LibraryDir)
		items = append(items, explorerRoot{
			Key:        cat.ID + "_library",
			Label:      cat.Name + "媒体库",
			Tag:        "library",
			Ref:        ref,
			Configured: creds && ref != "",
			CategoryID: cat.ID,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"backend": backend, "items": items})
}

func explorerMinVideoBytes(cfg config.AppConfig) int64 {
	return int64(max(0, cfg.Engine.MinVideoMB)) * 1024 * 1024
}

func classifyEntry(e storage.Entry, words config.WordsConfig, minVideoBytes int64) explorerItem {
	item := explorerItem{ID: e.ID, Name: e.Name, IsDir: e.IsDir, Size: e.Size, Mtime: e.Mtime, Kind: "dir"}
	if e.IsDir {
		return item
	}
	ext := strings.ToLower(path.Ext(e.Name))
	isVideo := cleaner.IsVideo(e.Name)
	isArchive := !isVideo && archive.IsArchiveName(e.Name)
	_, junkExt := junkExts[ext]
	item.IsJunk = junkExt
	// Ad-word matching skips video and archive files so a "delete all junk" action can never sweep up real videos or archives.
	if !item.IsJunk && !isVideo && !isArchive {
		lower := strings.ToLower(e.Name)
		for _, list := range [][]string{words.AdWords, words.BracketHints} {
			for _, word := range list {
				word = strings.ToLower(strings.TrimSpace(word))
				if word != "" && strings.Contains(lower, word) {
					item.IsJunk = true
					break
				}
			}
			if item.IsJunk {
				break
			}
		}
	}
	if !item.IsJunk && isVideo && minVideoBytes > 0 && item.Size < minVideoBytes && engine.IsPromotionalAdName(item.Name) {
		item.IsJunk = true
	}

	_, isSub := subtitleExts[ext]
	_, isImg := imageExts[ext]
	switch {
	case isVideo && item.IsJunk:
		item.Kind = "junk"
	case isVideo:
		item.Kind = "video"
	case isSub:
		item.Kind = "subtitle"
	case isImg:
		item.Kind = "image"
	case isArchive:
		item.Kind = "archive"
	case item.IsJunk:
		item.Kind = "junk"
	default:
		item.Kind = "other"
	}
	return item
}

func classifyCloudFileInfo(f storage.CloudFileInfo, words config.WordsConfig, minVideoBytes int64) explorerItem {
	id := f.FullPath
	if id == "" {
		id = f.ID
	}
	entry := storage.Entry{
		ID:    id,
		Name:  f.Name,
		IsDir: f.IsDir,
		Size:  f.Size,
		Mtime: f.ModTime,
	}
	item := classifyEntry(entry, words, minVideoBytes)
	item.FullPath = f.FullPath
	item.CanDeletePermanently = f.CanDeletePermanently
	item.ReadOnly = f.ReadOnly
	item.HasDetail = f.HasDetailProperties
	return item
}

func parseQueryBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func cleanSlashPath(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	if s == "" || s == "/" {
		return "/"
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	c := path.Clean(s)
	if c == "." {
		return "/"
	}
	return c
}

func buildBreadcrumbs(backend, resolved string) []explorerBreadcrumb {
	if backend == config.Backend115 || !strings.HasPrefix(resolved, "/") {
		crumbs := []explorerBreadcrumb{{Name: "根目录", Ref: "0"}}
		if resolved != "" && resolved != "0" {
			crumbs = append(crumbs, explorerBreadcrumb{Name: resolved, Ref: resolved})
		}
		return crumbs
	}
	cleaned := cleanSlashPath(resolved)
	crumbs := []explorerBreadcrumb{{Name: "根目录", Ref: "/"}}
	if cleaned == "/" {
		return crumbs
	}
	cur := ""
	for _, seg := range strings.Split(strings.TrimPrefix(cleaned, "/"), "/") {
		if seg == "" {
			continue
		}
		cur += "/" + seg
		crumbs = append(crumbs, explorerBreadcrumb{Name: seg, Ref: cur})
	}
	return crumbs
}

func buildExplorerCapabilities(backend, resolved string, dirInfo *storage.CloudFileInfo) explorerCapabilities {
	if backend == config.Backend115 {
		trimmed := strings.TrimSpace(resolved)
		isRoot := trimmed == "" || trimmed == "0" || trimmed == "/"
		return explorerCapabilities{
			CanSearch:          true,
			CanOfflineDownload: !isRoot,
			CanMove:            true,
			CanUpload:          !isRoot,
			CanDownload:        true,
			ReadOnly:           false,
		}
	}
	if backend == config.BackendLocal {
		return explorerCapabilities{
			CanSearch:   true,
			CanCopy:     true,
			CanMove:     true,
			CanUpload:   true,
			CanDownload: true,
			ReadOnly:    false,
		}
	}
	if backend != config.BackendCD2 {
		return explorerCapabilities{CanMove: true}
	}
	if cleanSlashPath(resolved) == "/" {
		canSearch := false
		if dirInfo != nil {
			canSearch = dirInfo.CanSearch
		}
		return explorerCapabilities{
			CanSearch: canSearch,
			ReadOnly:  true,
		}
	}
	if dirInfo != nil {
		ro := dirInfo.ReadOnly
		return explorerCapabilities{
			CanSearch:            dirInfo.CanSearch,
			CanOfflineDownload:   dirInfo.CanOfflineDownload && !ro,
			CanAddShareLink:      dirInfo.CanAddShareLink && !ro,
			CanDeletePermanently: dirInfo.CanDeletePermanently && !ro,
			CanSyncFromCloud:     dirInfo.CanSyncFileChangesFromCloud,
			CanCopy:              !ro,
			CanMove:              !ro,
			CanUpload:            !ro,
			CanDownload:          true,
			ReadOnly:             ro,
		}
	}
	// When FindFileByPath is unavailable on a non-root CD2 directory, use safe defaults
	// with can_delete_permanently strictly disabled.
	return explorerCapabilities{
		CanSearch:            true,
		CanOfflineDownload:   true,
		CanAddShareLink:      true,
		CanDeletePermanently: false,
		CanSyncFromCloud:     true,
		CanCopy:              true,
		CanMove:              true,
		CanUpload:            true,
		CanDownload:          true,
		ReadOnly:             false,
	}
}

func sortExplorerItems(items []explorerItem) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].IsDir != items[j].IsDir {
			return items[i].IsDir
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
}

func parentRef(current string) string {
	if !strings.HasPrefix(current, "/") || current == "/" {
		return ""
	}
	parent := path.Dir(current)
	if parent == "." {
		return ""
	}
	return parent
}

const (
	explorerSpaceCacheTTL = 5 * time.Minute
	explorerListTimeout   = 15 * time.Second
)

type explorerSpaceCacheEntry struct {
	space     storage.CloudSpaceInfo
	expiresAt time.Time
}

func explorerSpaceMountPrefix(resolved string, dirInfo *storage.CloudFileInfo) string {
	if dirInfo != nil && strings.TrimSpace(dirInfo.CloudPath) != "" {
		if cp := cleanSlashPath(dirInfo.CloudPath); cp != "/" {
			return cp
		}
	}
	p := cleanSlashPath(resolved)
	if p == "/" {
		return "/"
	}
	trimmed := strings.TrimPrefix(p, "/")
	if idx := strings.IndexByte(trimmed, '/'); idx >= 0 {
		return "/" + trimmed[:idx]
	}
	return "/" + trimmed
}

func (s *Server) getCachedExplorerSpace(key string) (*storage.CloudSpaceInfo, bool) {
	s.explorerSpaceMu.Lock()
	defer s.explorerSpaceMu.Unlock()
	if s.explorerSpace == nil {
		return nil, false
	}
	entry, ok := s.explorerSpace[key]
	if !ok || !time.Now().Before(entry.expiresAt) {
		if ok {
			delete(s.explorerSpace, key)
		}
		return nil, false
	}
	cp := entry.space
	return &cp, true
}

func (s *Server) setCachedExplorerSpace(key string, sp storage.CloudSpaceInfo) {
	s.explorerSpaceMu.Lock()
	defer s.explorerSpaceMu.Unlock()
	if s.explorerSpace == nil {
		s.explorerSpace = make(map[string]explorerSpaceCacheEntry)
	}
	if len(s.explorerSpace) >= 64 {
		now := time.Now()
		for k, v := range s.explorerSpace {
			if !now.Before(v.expiresAt) {
				delete(s.explorerSpace, k)
			}
		}
		if len(s.explorerSpace) >= 64 {
			s.explorerSpace = make(map[string]explorerSpaceCacheEntry)
		}
	}
	s.explorerSpace[key] = explorerSpaceCacheEntry{
		space:     sp,
		expiresAt: time.Now().Add(explorerSpaceCacheTTL),
	}
}

func (s *Server) handleExplorerList(w http.ResponseWriter, r *http.Request) {
	cfg, client, closeFn, ok := s.openExplorerClient(w, r)
	if !ok {
		return
	}
	defer closeFn()
	ctx, cancel := context.WithTimeout(r.Context(), explorerListTimeout)
	defer cancel()

	backendName := client.BackendName()
	if backendName == "" {
		backendName = normalizedBackend(cfg)
	}
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		ref = backendRootRef(backendName)
	}
	forceRefresh := parseQueryBool(r.URL.Query().Get("force"))

	resolved, err := client.ResolveDir(ctx, ref)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	var items []explorerItem
	var dirInfo *storage.CloudFileInfo
	var space *storage.CloudSpaceInfo

	minVideoBytes := explorerMinVideoBytes(cfg)
	if lister, ok := client.(storage.ExplorerSubFileLister); ok {
		files, err := lister.ListSubFiles(ctx, resolved, forceRefresh)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		items = make([]explorerItem, 0, len(files))
		for _, f := range files {
			items = append(items, classifyCloudFileInfo(f, cfg.Words, minVideoBytes))
		}
		if finder, ok := client.(storage.ExplorerInfoFinder); ok {
			if info, infoErr := finder.FindFileInfo(ctx, resolved); infoErr == nil {
				dirInfo = info
			}
		}
		if cleanSlashPath(resolved) != "/" {
			if sv, ok := client.(storage.ExplorerSpaceViewer); ok {
				spaceKey := storageConfigFingerprint(cfg) + "|" + explorerSpaceMountPrefix(resolved, dirInfo)
				if !forceRefresh {
					if cached, hit := s.getCachedExplorerSpace(spaceKey); hit {
						space = cached
					}
				}
				if space == nil {
					if sp, spErr := sv.GetSpaceInfo(ctx, resolved); spErr == nil && sp != nil && sp.TotalSpace > 0 {
						space = sp
						s.setCachedExplorerSpace(spaceKey, *sp)
					}
				}
			}
		}
	} else {
		entries, err := client.ListDir(ctx, resolved)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		items = make([]explorerItem, 0, len(entries))
		for _, e := range entries {
			items = append(items, classifyEntry(e, cfg.Words, minVideoBytes))
		}
	}
	sortExplorerItems(items)

	payload := map[string]any{
		"backend":      backendName,
		"ref":          resolved,
		"current":      resolved,
		"parent_ref":   parentRef(resolved),
		"parent":       parentRef(resolved),
		"breadcrumbs":  buildBreadcrumbs(backendName, resolved),
		"items":        items,
		"capabilities": buildExplorerCapabilities(backendName, resolved, dirInfo),
	}
	if space != nil {
		payload["space"] = space
	}
	writeJSON(w, http.StatusOK, payload)
}

func validateEntryName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return "", false
	}
	return name, true
}

func normalizeExplorerRef(backend, raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	if backend == config.Backend115 {
		if v == "/" {
			return "0"
		}
		if isAllDigits(v) {
			return v
		}
		return cleanSlashPath(v)
	}
	return cleanSlashPath(v)
}

func slashPathPrefixes(cleaned string) []string {
	cleaned = cleanSlashPath(cleaned)
	if cleaned == "/" {
		return nil
	}
	segs := strings.Split(strings.TrimPrefix(cleaned, "/"), "/")
	out := make([]string, 0, len(segs))
	cur := ""
	for _, seg := range segs {
		if seg == "" {
			continue
		}
		cur += "/" + seg
		out = append(out, cur)
	}
	return out
}

func configuredProtectedRawRefs(cfg config.AppConfig) []string {
	out := make([]string, 0, 5+len(cfg.EffectiveCategories())*2)
	out = append(out, cfg.MixedInbox, cfg.Article.Inbox, cfg.JavInbox, cfg.CnInbox, cfg.JavLibrary, cfg.CnLibrary)
	for _, cat := range cfg.EffectiveCategories() {
		out = append(out, cat.InboxDir, cat.LibraryDir)
	}
	return out
}

type protectedRefMatcher struct {
	backend        string
	protectedPaths []string
	protectedIDs   map[string]struct{}
}

func newProtectedRefMatcher(ctx context.Context, client storage.Client, cfg config.AppConfig) *protectedRefMatcher {
	backend := normalizedBackend(cfg)
	if client != nil && strings.TrimSpace(client.BackendName()) != "" {
		backend = strings.ToLower(strings.TrimSpace(client.BackendName()))
	}
	m := &protectedRefMatcher{
		backend:      backend,
		protectedIDs: make(map[string]struct{}),
	}
	seenPaths := make(map[string]struct{})
	resolvedCache := make(map[string]string)

	resolve115 := func(ref string) {
		if client == nil || ref == "" {
			return
		}
		if cid, ok := resolvedCache[ref]; ok {
			if cid != "" {
				m.protectedIDs[cid] = struct{}{}
			}
			return
		}
		if ctx != nil && ctx.Err() != nil {
			return
		}
		cid, err := client.ResolveDir(ctx, ref)
		cid = strings.TrimSpace(cid)
		if err == nil && cid != "" {
			resolvedCache[ref] = cid
			m.protectedIDs[cid] = struct{}{}
		} else {
			resolvedCache[ref] = ""
		}
	}

	for _, raw := range configuredProtectedRawRefs(cfg) {
		norm := normalizeExplorerRef(backend, raw)
		if norm == "" || norm == "/" || norm == "0" {
			continue
		}
		if backend == config.Backend115 {
			if isAllDigits(norm) {
				m.protectedIDs[norm] = struct{}{}
				continue
			}
			if _, ok := seenPaths[norm]; !ok {
				seenPaths[norm] = struct{}{}
				m.protectedPaths = append(m.protectedPaths, norm)
			}
			for _, prefix := range slashPathPrefixes(norm) {
				m.protectedIDs[prefix] = struct{}{}
				resolve115(prefix)
			}
			continue
		}
		if _, ok := seenPaths[norm]; !ok {
			seenPaths[norm] = struct{}{}
			m.protectedPaths = append(m.protectedPaths, norm)
		}
	}
	return m
}

func (m *protectedRefMatcher) matches(ctx context.Context, client storage.Client, targetRef string) bool {
	trimmed := strings.TrimSpace(targetRef)
	if trimmed == "" || trimmed == "/" || (m.backend == config.Backend115 && trimmed == "0") {
		return true
	}
	norm := normalizeExplorerRef(m.backend, trimmed)
	if norm == "" || norm == "/" || norm == "0" {
		return true
	}
	if _, ok := m.protectedIDs[norm]; ok {
		return true
	}
	if strings.HasPrefix(norm, "/") {
		for _, p := range m.protectedPaths {
			if p == norm || strings.HasPrefix(p, norm+"/") {
				return true
			}
		}
	}
	if m.backend == config.Backend115 && client != nil && !isAllDigits(norm) {
		if ctx == nil || ctx.Err() == nil {
			if resolved, err := client.ResolveDir(ctx, norm); err == nil {
				resolved = strings.TrimSpace(resolved)
				if resolved == "" || resolved == "0" {
					return true
				}
				if _, ok := m.protectedIDs[resolved]; ok {
					return true
				}
			}
		}
	}
	return false
}

// isProtectedRef reports whether id is a backend root, a configured inbox/library directory, or any ancestor parent directory thereof.
func isProtectedRef(cfg config.AppConfig, id string) bool {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || trimmed == "/" || trimmed == "0" {
		return true
	}
	return newProtectedRefMatcher(context.Background(), nil, cfg).matches(context.Background(), nil, id)
}

// isProtectedOrAncestorRef reports whether targetRef is a backend root, a configured inbox/library directory,
// or any ancestor parent directory thereof (resolving 115 path-configured directories & ancestors to numeric CIDs).
func isProtectedOrAncestorRef(ctx context.Context, client storage.Client, cfg config.AppConfig, targetRef string) bool {
	return newProtectedRefMatcher(ctx, client, cfg).matches(ctx, client, targetRef)
}

func isRootRef(ref string) bool {
	s := strings.TrimSpace(ref)
	if s == "" || s == "0" {
		return true
	}
	if strings.HasPrefix(s, "/") || strings.ContainsAny(s, `/\`) {
		return cleanSlashPath(s) == "/"
	}
	return false
}

func isSameOrSubpath(srcRef, destRef string) bool {
	return isSameOrSubpathForBackend("", srcRef, destRef)
}

func isSameOrSubpathForBackend(backend, srcRef, destRef string) bool {
	s := strings.TrimSpace(srcRef)
	d := strings.TrimSpace(destRef)
	if s == "" || d == "" {
		return false
	}
	b := strings.ToLower(strings.TrimSpace(backend))
	if b == config.BackendCD2 || b == config.BackendLocal || strings.ContainsAny(s, `/\`) || strings.ContainsAny(d, `/\`) || (!isAllDigits(s) && !isAllDigits(d)) {
		sc := cleanSlashPath(s)
		dc := cleanSlashPath(d)
		if b == config.BackendLocal && runtime.GOOS == "windows" {
			sc = strings.ToLower(sc)
			dc = strings.ToLower(dc)
		}
		if sc == "/" {
			return true
		}
		return sc == dc || strings.HasPrefix(dc, sc+"/")
	}
	return s == d
}

func cleanNonEmptyUniqueRefs(groups ...[]string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, list := range groups {
		for _, raw := range list {
			ref := strings.TrimSpace(raw)
			if ref == "" {
				continue
			}
			if _, ok := seen[ref]; ok {
				continue
			}
			seen[ref] = struct{}{}
			out = append(out, ref)
		}
	}
	return out
}

func parseConflictPolicy(raw string) (uint32, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "rename":
		return storage.CD2ConflictRename, true
	case "overwrite":
		return storage.CD2ConflictOverwrite, true
	case "skip":
		return storage.CD2ConflictSkip, true
	default:
		return 0, false
	}
}

func (s *Server) handleExplorerMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ParentRef string `json:"parent_ref"`
		Name      string `json:"name"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "新建目录请求格式错误")
		return
	}
	name, valid := validateEntryName(req.Name)
	if !valid {
		writeError(w, http.StatusBadRequest, "目录名不能为空，且不能包含 / 或 \\")
		return
	}
	cfg, client, closeFn, ok := s.openExplorerClient(w, r)
	if !ok {
		return
	}
	defer closeFn()
	ctx := r.Context()

	parent := strings.TrimSpace(req.ParentRef)
	if parent == "" {
		parent = backendRootRef(normalizedBackend(cfg))
	}
	resolved, err := client.ResolveDir(ctx, parent)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	id, err := client.Mkdir(ctx, resolved, name, explorerPacer(cfg))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.invalidateInboxCache()
	s.auditExplorer(ctx, fmt.Sprintf("云盘浏览器新建目录: %s / %s", resolved, name))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "name": name, "parent": resolved})
}

func (s *Server) handleExplorerRename(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID      string `json:"id"`
		NewName string `json:"new_name"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "重命名请求格式错误")
		return
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		writeError(w, http.StatusBadRequest, "id 不能为空")
		return
	}
	newName, valid := validateEntryName(req.NewName)
	if !valid {
		writeError(w, http.StatusBadRequest, "新名称不能为空，且不能包含 / 或 \\")
		return
	}
	cfg, client, closeFn, ok := s.openExplorerClient(w, r)
	if !ok {
		return
	}
	defer closeFn()
	ctx := r.Context()
	if isProtectedOrAncestorRef(ctx, client, cfg, id) {
		writeError(w, http.StatusBadRequest, "不能重命名云盘根目录或已配置的收件箱/目标库目录（含上级保护目录）")
		return
	}
	if err := client.Rename(ctx, id, newName, explorerPacer(cfg)); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.invalidateInboxCache()
	s.auditExplorer(ctx, fmt.Sprintf("云盘浏览器重命名: %s -> %s", id, newName))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "new_name": newName})
}

func (s *Server) handleExplorerDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Refs      []string `json:"refs"`
		IDs       []string `json:"ids"`
		Permanent bool     `json:"permanent"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "删除请求格式错误")
		return
	}
	refs := cleanNonEmptyUniqueRefs(req.Refs, req.IDs)
	if len(refs) == 0 {
		writeError(w, http.StatusBadRequest, "refs 不能为空")
		return
	}
	cfg, client, closeFn, ok := s.openExplorerClient(w, r)
	if !ok {
		return
	}
	defer closeFn()
	ctx := r.Context()
	matcher := newProtectedRefMatcher(ctx, client, cfg)
	for _, ref := range refs {
		if matcher.matches(ctx, client, ref) {
			writeError(w, http.StatusBadRequest, "不能删除云盘根目录或已配置的收件箱/目标库目录（含上级保护目录）: "+ref)
			return
		}
	}
	if req.Permanent {
		permDeleter, ok := client.(storage.ExplorerPermanentDeleter)
		if !ok {
			writeError(w, http.StatusBadRequest, "当前存储后端不支持永久删除")
			return
		}
		if err := permDeleter.DeleteFilesPermanently(ctx, refs); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		s.invalidateInboxCache()
		s.auditExplorer(ctx, fmt.Sprintf("云盘浏览器永久删除 %d 项: %s", len(refs), strings.Join(refs, ", ")))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": len(refs), "permanent": true})
		return
	}

	what := fmt.Sprintf("explorer:%d 项", len(refs))
	if err := client.Delete(ctx, refs, explorerPacer(cfg), what); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.invalidateInboxCache()
	s.auditExplorer(ctx, fmt.Sprintf("云盘浏览器删除 %d 项: %s", len(refs), strings.Join(refs, ", ")))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": len(refs), "permanent": false})
}

func (s *Server) handleExplorerMove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Refs             []string `json:"refs"`
		DestRef          string   `json:"dest_ref"`
		ConflictPolicy   string   `json:"conflict_policy"`
		MoveAcrossClouds bool     `json:"move_across_clouds"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "移动请求格式错误")
		return
	}
	refs := cleanNonEmptyUniqueRefs(req.Refs)
	if len(refs) == 0 {
		writeError(w, http.StatusBadRequest, "refs 不能为空")
		return
	}
	destRef := strings.TrimSpace(req.DestRef)
	if destRef == "" {
		writeError(w, http.StatusBadRequest, "目标目录 dest_ref 不能为空")
		return
	}
	policy, validPolicy := parseConflictPolicy(req.ConflictPolicy)
	if !validPolicy {
		writeError(w, http.StatusBadRequest, "不支持的 conflict_policy（可选 overwrite|rename|skip）")
		return
	}

	cfg, client, closeFn, ok := s.openExplorerClient(w, r)
	if !ok {
		return
	}
	defer closeFn()

	ctx := r.Context()
	matcher := newProtectedRefMatcher(ctx, client, cfg)
	for _, ref := range refs {
		if matcher.matches(ctx, client, ref) {
			writeError(w, http.StatusBadRequest, "不能移动云盘根目录或已配置的收件箱/目标库目录（含上级保护目录）: "+ref)
			return
		}
	}

	resolvedDest, err := client.ResolveDir(ctx, destRef)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	backendName := normalizedBackend(cfg)
	if strings.TrimSpace(client.BackendName()) != "" {
		backendName = strings.ToLower(strings.TrimSpace(client.BackendName()))
	}
	if backendName == config.BackendCD2 && cleanSlashPath(resolvedDest) == "/" {
		writeError(w, http.StatusBadRequest, "不能移动到云盘根目录 /")
		return
	}
	for _, ref := range refs {
		checkSrc := ref
		if backendName == config.Backend115 && !isAllDigits(strings.TrimSpace(ref)) {
			if rSrc, rErr := client.ResolveDir(ctx, ref); rErr == nil && strings.TrimSpace(rSrc) != "" {
				checkSrc = strings.TrimSpace(rSrc)
			}
		}
		if isSameOrSubpathForBackend(backendName, checkSrc, resolvedDest) {
			writeError(w, http.StatusBadRequest, "不能将目录移动到自身或其子目录下: "+ref)
			return
		}
	}

	if mover, ok := client.(storage.ExplorerMover); ok {
		if err := mover.MoveFiles(ctx, refs, resolvedDest, policy, req.MoveAcrossClouds); err != nil {
			s.invalidateInboxCache()
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
	} else {
		pacer := explorerPacer(cfg)
		movedAny := false
		for _, ref := range refs {
			if err := client.Move(ctx, ref, resolvedDest, pacer); err != nil {
				if movedAny {
					s.invalidateInboxCache()
				}
				writeError(w, http.StatusBadGateway, err.Error())
				return
			}
			movedAny = true
		}
	}

	s.invalidateInboxCache()
	s.auditExplorer(ctx, fmt.Sprintf("云盘浏览器移动 %d 项 -> %s", len(refs), resolvedDest))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "moved": len(refs)})
}

func (s *Server) handleExplorerCopy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Refs           []string `json:"refs"`
		DestRef        string   `json:"dest_ref"`
		ConflictPolicy string   `json:"conflict_policy"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "复制请求格式错误")
		return
	}
	refs := cleanNonEmptyUniqueRefs(req.Refs)
	if len(refs) == 0 {
		writeError(w, http.StatusBadRequest, "refs 不能为空")
		return
	}
	destRef := strings.TrimSpace(req.DestRef)
	if destRef == "" {
		writeError(w, http.StatusBadRequest, "目标目录 dest_ref 不能为空")
		return
	}
	policy, validPolicy := parseConflictPolicy(req.ConflictPolicy)
	if !validPolicy {
		writeError(w, http.StatusBadRequest, "不支持的 conflict_policy（可选 overwrite|rename|skip）")
		return
	}

	cfg, client, closeFn, ok := s.openExplorerClient(w, r)
	if !ok {
		return
	}
	defer closeFn()

	copier, isExplorerCopier := client.(storage.ExplorerCopier)
	fileCopier, isFileCopier := client.(storage.FileCopyClient)
	if !isExplorerCopier && !isFileCopier {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("当前存储后端 (%s) 暂不支持复制文件，请使用移动功能或切换到 CloudDrive2", normalizedBackend(cfg)))
		return
	}
	for _, ref := range refs {
		if isRootRef(ref) {
			writeError(w, http.StatusBadRequest, "不能复制云盘根目录: "+ref)
			return
		}
	}

	ctx := r.Context()
	resolvedDest, err := client.ResolveDir(ctx, destRef)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	backendName := normalizedBackend(cfg)
	if strings.TrimSpace(client.BackendName()) != "" {
		backendName = strings.ToLower(strings.TrimSpace(client.BackendName()))
	}
	if backendName == config.BackendCD2 && cleanSlashPath(resolvedDest) == "/" {
		writeError(w, http.StatusBadRequest, "不能复制到云盘根目录 /")
		return
	}
	for _, ref := range refs {
		if isSameOrSubpathForBackend(backendName, ref, resolvedDest) {
			writeError(w, http.StatusBadRequest, "不能将目录复制到自身或其子目录下: "+ref)
			return
		}
	}

	if isExplorerCopier {
		if err := copier.CopyFiles(ctx, refs, resolvedDest, policy); err != nil {
			s.invalidateInboxCache()
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
	} else {
		pacer := explorerPacer(cfg)
		copiedAny := false
		for _, ref := range refs {
			if _, err := fileCopier.CopyFile(ctx, ref, resolvedDest, "", pacer); err != nil {
				if copiedAny {
					s.invalidateInboxCache()
				}
				writeError(w, http.StatusBadGateway, err.Error())
				return
			}
			copiedAny = true
		}
	}
	s.invalidateInboxCache()
	s.auditExplorer(ctx, fmt.Sprintf("云盘浏览器复制 %d 项 -> %s", len(refs), resolvedDest))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "copied": len(refs)})
}

func (s *Server) handleExplorerSearch(w http.ResponseWriter, r *http.Request) {
	cfg, client, closeFn, ok := s.openExplorerClient(w, r)
	if !ok {
		return
	}
	defer closeFn()
	ctx := r.Context()

	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeError(w, http.StatusBadRequest, "搜索关键词 q 不能为空")
		return
	}
	backendName := client.BackendName()
	if backendName == "" {
		backendName = normalizedBackend(cfg)
	}
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		ref = backendRootRef(backendName)
	}
	fuzzy := true
	if rawFuzzy := strings.TrimSpace(r.URL.Query().Get("fuzzy")); rawFuzzy != "" {
		fuzzy = parseQueryBool(rawFuzzy)
	}
	forceRefresh := parseQueryBool(r.URL.Query().Get("force"))

	resolved, err := client.ResolveDir(ctx, ref)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	var items []explorerItem
	minVideoBytes := explorerMinVideoBytes(cfg)
	if searcher, ok := client.(storage.ExplorerSearcher); ok {
		files, err := searcher.SearchFiles(ctx, resolved, q, forceRefresh, fuzzy)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		items = make([]explorerItem, 0, len(files))
		for _, f := range files {
			items = append(items, classifyCloudFileInfo(f, cfg.Words, minVideoBytes))
		}
	} else {
		entries, err := client.ListDir(ctx, resolved)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		lowerQ := strings.ToLower(q)
		items = make([]explorerItem, 0)
		for _, e := range entries {
			if fuzzy {
				if !strings.Contains(strings.ToLower(e.Name), lowerQ) {
					continue
				}
			} else if !strings.EqualFold(e.Name, q) {
				continue
			}
			items = append(items, classifyEntry(e, cfg.Words, minVideoBytes))
		}
	}
	sortExplorerItems(items)

	writeJSON(w, http.StatusOK, map[string]any{
		"backend": backendName,
		"ref":     resolved,
		"query":   q,
		"items":   items,
	})
}

func (s *Server) handleExplorerDetail(w http.ResponseWriter, r *http.Request) {
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		writeError(w, http.StatusBadRequest, "ref 不能为空")
		return
	}
	forceRefresh := parseQueryBool(r.URL.Query().Get("force"))

	cfg, client, closeFn, ok := s.openExplorerClient(w, r)
	if !ok {
		return
	}
	defer closeFn()
	ctx := r.Context()

	finder, ok := client.(storage.ExplorerInfoFinder)
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("当前存储后端 (%s) 暂不支持获取文件详细属性", normalizedBackend(cfg)))
		return
	}
	info, err := finder.FindFileInfo(ctx, ref)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if info == nil {
		writeError(w, http.StatusNotFound, "未找到指定文件或目录")
		return
	}

	fullPath := info.FullPath
	if fullPath == "" {
		fullPath = ref
	}
	name := info.Name
	if name == "" {
		name = path.Base(fullPath)
	}
	id := info.ID
	if id == "" {
		id = fullPath
	}

	detail := info.Detail
	if dv, ok := client.(storage.ExplorerDetailViewer); ok {
		if info.HasDetailProperties || (info.IsDir && (detail == nil || forceRefresh)) {
			if dp, dpErr := dv.GetFileDetailProperties(ctx, fullPath, forceRefresh); dpErr == nil && dp != nil {
				if dp.OriginalPath == "" && detail != nil {
					dp.OriginalPath = detail.OriginalPath
				}
				detail = dp
			}
		}
	}

	hashes := info.Hashes
	if hashes == nil {
		hashes = map[string]string{}
	}

	payload := map[string]any{
		"id":          id,
		"name":        name,
		"full_path":   fullPath,
		"is_dir":      info.IsDir,
		"size":        info.Size,
		"create_time": info.CreateTime,
		"mod_time":    info.ModTime,
		"access_time": info.AccessTime,
		"cloud_name":  info.CloudName,
		"read_only":   info.ReadOnly,
		"hashes":      hashes,
	}
	if detail != nil {
		payload["detail"] = detail
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleExplorerDownload(w http.ResponseWriter, r *http.Request) {
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" || isRootRef(ref) {
		writeError(w, http.StatusBadRequest, "请指定要下载的有效文件 ref")
		return
	}
	mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
	if mode == "" {
		mode = "stream"
	}
	if mode != "url" && mode != "stream" {
		writeError(w, http.StatusBadRequest, "不支持的下载模式 mode（可选 url|stream）")
		return
	}

	cfg, client, closeFn, ok := s.openExplorerClient(w, r)
	if !ok {
		return
	}
	defer closeFn()
	ctx := r.Context()

	fac, ok := client.(storage.FileAccessClient)
	if !ok {
		writeError(w, http.StatusBadRequest, "当前存储后端不支持文件下载")
		return
	}

	fileName := strings.TrimSpace(r.URL.Query().Get("name"))
	if fileName == "" {
		if strings.HasPrefix(ref, "/") {
			fileName = path.Base(cleanSlashPath(ref))
		} else {
			fileName = path.Base(ref)
		}
	} else {
		fileName = path.Base(strings.ReplaceAll(fileName, `\`, "/"))
	}
	if fileName == "" || fileName == "/" || fileName == "." {
		fileName = "download"
	}

	// This URL only points back to our authenticated handler. Resolve the
	// remote ticket once, when the browser actually requests the stream.
	if mode == "url" {
		streamURL := "/api/explorer/download?ref=" + url.QueryEscape(ref) + "&mode=stream"
		if strings.TrimSpace(r.URL.Query().Get("name")) != "" {
			streamURL += "&name=" + url.QueryEscape(fileName)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"url":    streamURL,
			"name":   fileName,
			"direct": false,
		})
		return
	}

	src, err := fac.GetDownloadSource(ctx, ref, storage.DownloadOptions{
		Cd2HttpBaseURL:   cfg.Cover.Cd2HttpBaseURL,
		LocalMountPrefix: cfg.Cover.LocalMountPrefix,
	})
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if src.LocalPath != "" {
		f, err := os.Open(src.LocalPath)
		if err != nil {
			writeError(w, http.StatusBadGateway, "打开本地挂载文件失败: "+err.Error())
			return
		}
		defer f.Close()
		info, statErr := f.Stat()
		if statErr != nil || info.IsDir() {
			writeError(w, http.StatusBadRequest, "无法下载目录或无效文件")
			return
		}
		w.Header().Set("Content-Disposition", buildAttachmentDisposition(fileName))
		http.ServeContent(w, r, fileName, info.ModTime(), f)
		return
	}

	upReq, err := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, "构建下载请求失败: "+err.Error())
		return
	}
	if rng := r.Header.Get("Range"); rng != "" {
		upReq.Header.Set("Range", rng)
	}
	if ifRng := r.Header.Get("If-Range"); ifRng != "" {
		upReq.Header.Set("If-Range", ifRng)
	}
	for k, v := range src.Headers {
		upReq.Header.Set(k, v)
	}

	var upResp *http.Response
	if direct, ok := client.(*storage.P115Client); ok {
		upResp, err = direct.OpenDownload(safeStreamProxyClient, upReq)
	} else {
		upResp, err = safeStreamProxyClient.Do(upReq)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, "请求远端下载流失败: "+err.Error())
		return
	}
	defer upResp.Body.Close()

	if upResp.StatusCode >= 400 {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("远端下载返回错误状态 %d", upResp.StatusCode))
		return
	}

	ct := upResp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", buildAttachmentDisposition(fileName))
	for _, hdr := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
		if val := upResp.Header.Get(hdr); val != "" {
			w.Header().Set(hdr, val)
		}
	}
	w.WriteHeader(upResp.StatusCode)
	_, _ = io.Copy(w, upResp.Body)
}

func buildAttachmentDisposition(fileName string) string {
	clean := strings.TrimSpace(fileName)
	if clean == "" {
		clean = "download"
	}
	var ascii strings.Builder
	for _, r := range clean {
		if r >= 0x20 && r <= 0x7e && r != '"' && r != '\\' && r != ';' {
			ascii.WriteRune(r)
		} else if r > 0x7e {
			ascii.WriteByte('_')
		}
	}
	fallback := strings.TrimSpace(ascii.String())
	if fallback == "" {
		fallback = "download"
	}
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, fallback, url.PathEscape(clean))
}

type explorerBadRequestError struct {
	msg    string
	status int
}

func (e explorerBadRequestError) Error() string { return e.msg }

func writeExplorerUploadError(w http.ResponseWriter, err error, prefix string) {
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		writeError(w, http.StatusRequestEntityTooLarge, "上传文件体积超出当前存储后端或服务限制")
		return
	}
	var badReq explorerBadRequestError
	if errors.As(err, &badReq) {
		status := badReq.status
		if status == 0 {
			status = http.StatusBadRequest
		}
		writeError(w, status, badReq.Error())
		return
	}
	if prefix != "" {
		writeError(w, http.StatusBadRequest, prefix+err.Error())
		return
	}
	writeError(w, http.StatusBadGateway, err.Error())
}

func (s *Server) handleExplorerUpload(w http.ResponseWriter, r *http.Request) {
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || mediaType != "multipart/form-data" {
		writeError(w, http.StatusBadRequest, "请使用 multipart/form-data 格式上传文件")
		return
	}

	cfg, client, closeFn, ok := s.openExplorerClient(w, r)
	if !ok {
		return
	}
	defer closeFn()
	ctx := r.Context()

	_, isStreamUploader := client.(storage.ExplorerStreamUploader)
	_, isFallbackUploader := client.(storage.FileUploadClient)
	if !isStreamUploader && !isFallbackUploader {
		writeError(w, http.StatusBadRequest, "当前存储后端不支持文件上传")
		return
	}
	if isStreamUploader {
		r.Body = http.MaxBytesReader(w, r.Body, maxExplorerStreamUploadBytes)
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, maxExplorerFallbackUploadBytes+(1<<20))
	}

	mr, err := r.MultipartReader()
	if err != nil {
		writeExplorerUploadError(w, err, "解析上传表单失败: ")
		return
	}

	uploadFromReader := func(targetParent, name string, src io.Reader) (string, int64, error) {
		if strings.TrimSpace(targetParent) == "" {
			targetParent = backendRootRef(normalizedBackend(cfg))
		}
		resolvedParent, rerr := client.ResolveDir(ctx, targetParent)
		if rerr != nil {
			return "", 0, rerr
		}
		if normalizedBackend(cfg) == config.BackendCD2 && cleanSlashPath(resolvedParent) == "/" {
			return "", 0, explorerBadRequestError{msg: "不能直接上传到云盘根目录 /，请选择具体网盘目录"}
		}
		if su, ok := client.(storage.ExplorerStreamUploader); ok {
			return su.UploadStream(ctx, resolvedParent, name, src, explorerPacer(cfg))
		}
		if fu, ok := client.(storage.FileUploadClient); ok {
			maxFallback := maxExplorerFallbackUploadBytes
			data, rerr := io.ReadAll(io.LimitReader(src, maxFallback+1))
			if rerr != nil {
				return "", 0, rerr
			}
			if int64(len(data)) > maxFallback {
				return "", 0, explorerBadRequestError{
					msg:    "当前存储后端仅支持不超过 64MB 的文件上传",
					status: http.StatusRequestEntityTooLarge,
				}
			}
			p, uerr := fu.UploadFile(ctx, resolvedParent, name, data, explorerPacer(cfg))
			return p, int64(len(data)), uerr
		}
		return "", 0, explorerBadRequestError{msg: "当前存储后端不支持文件上传"}
	}

	parentRef := strings.TrimSpace(r.URL.Query().Get("parent_ref"))
	var (
		gotFile      bool
		fileName     string
		uploadedPath string
		writtenSize  int64
		spooledPath  string
	)
	defer func() {
		if spooledPath != "" {
			_ = os.Remove(spooledPath)
		}
	}()

	for {
		part, perr := mr.NextPart()
		if errors.Is(perr, io.EOF) {
			break
		}
		if perr != nil {
			writeExplorerUploadError(w, perr, "读取上传内容失败: ")
			return
		}

		switch part.FormName() {
		case "parent_ref":
			valBytes, rerr := io.ReadAll(io.LimitReader(part, 4096))
			_ = part.Close()
			if rerr != nil {
				writeExplorerUploadError(w, rerr, "读取 parent_ref 失败: ")
				return
			}
			parentRef = strings.TrimSpace(string(valBytes))
		case "file":
			if gotFile {
				_ = part.Close()
				continue
			}
			rawName := strings.ReplaceAll(strings.TrimSpace(part.FileName()), `\`, "/")
			baseName := path.Base(rawName)
			validName, valid := validateEntryName(baseName)
			if !valid {
				_ = part.Close()
				writeError(w, http.StatusBadRequest, "上传文件名无效")
				return
			}
			gotFile = true
			fileName = validName

			if parentRef != "" {
				var uerr error
				uploadedPath, writtenSize, uerr = uploadFromReader(parentRef, fileName, part)
				_ = part.Close()
				if uerr != nil {
					writeExplorerUploadError(w, uerr, "")
					return
				}
			} else {
				// If file part arrived before parent_ref, spool temporarily with a strict size cap so disk cannot fill up.
				spoolCap := maxExplorerSpoolBytes
				if !isStreamUploader && maxExplorerFallbackUploadBytes < spoolCap {
					spoolCap = maxExplorerFallbackUploadBytes
				}
				tmp, terr := os.CreateTemp("", "kurakeep-upload-*")
				if terr != nil {
					_ = part.Close()
					writeError(w, http.StatusInternalServerError, "创建上传临时文件失败: "+terr.Error())
					return
				}
				spooledPath = tmp.Name()
				spooledBytes, cerr := io.Copy(tmp, io.LimitReader(part, spoolCap+1))
				_ = part.Close()
				_ = tmp.Close()
				if cerr != nil {
					writeExplorerUploadError(w, cerr, "读取上传文件流失败: ")
					return
				}
				if spooledBytes > spoolCap {
					if !isStreamUploader {
						writeError(w, http.StatusRequestEntityTooLarge, "当前存储后端仅支持不超过 64MB 的文件上传")
					} else {
						writeError(w, http.StatusRequestEntityTooLarge, "上传文件超过临时缓冲落盘上限 (512MB)，请先传 parent_ref 字段后再传文件流")
					}
					return
				}
			}
		default:
			_ = part.Close()
		}
	}

	if !gotFile {
		writeError(w, http.StatusBadRequest, "缺少上传文件字段 file")
		return
	}

	if spooledPath != "" {
		f, oerr := os.Open(spooledPath)
		if oerr != nil {
			writeError(w, http.StatusInternalServerError, "打开上传临时文件失败: "+oerr.Error())
			return
		}
		var uerr error
		uploadedPath, writtenSize, uerr = uploadFromReader(parentRef, fileName, f)
		_ = f.Close()
		if uerr != nil {
			writeExplorerUploadError(w, uerr, "")
			return
		}
	}

	s.invalidateInboxCache()
	s.auditExplorer(ctx, fmt.Sprintf("云盘浏览器上传文件: %s (%d bytes)", uploadedPath, writtenSize))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"path": uploadedPath,
		"name": fileName,
		"size": writtenSize,
	})
}

func (s *Server) handleExplorerShareLink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ParentRef string `json:"parent_ref"`
		URL       string `json:"url"`
		Password  string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "分享转存请求格式错误")
		return
	}
	shareURL := strings.TrimSpace(req.URL)
	if shareURL == "" {
		writeError(w, http.StatusBadRequest, "分享链接 url 不能为空")
		return
	}
	parentRef := strings.TrimSpace(req.ParentRef)
	if parentRef == "" || isRootRef(parentRef) {
		writeError(w, http.StatusBadRequest, "转存目标目录不能为空，且不能为根目录 /")
		return
	}

	cfg, client, closeFn, ok := s.openExplorerClient(w, r)
	if !ok {
		return
	}
	defer closeFn()
	ctx := r.Context()

	slc, ok := client.(storage.ExplorerShareLinker)
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("当前存储后端 (%s) 不支持转存分享链接", normalizedBackend(cfg)))
		return
	}
	resolvedParent, err := client.ResolveDir(ctx, parentRef)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if cleanSlashPath(resolvedParent) == "/" {
		writeError(w, http.StatusBadRequest, "转存目标目录不能为根目录 /")
		return
	}
	if err := slc.AddSharedLink(ctx, shareURL, strings.TrimSpace(req.Password), resolvedParent); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.auditExplorer(ctx, fmt.Sprintf("云盘浏览器转存分享链接 -> %s", resolvedParent))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleExplorerSync(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ref string `json:"ref"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "云端同步请求格式错误")
		return
	}
	ref := strings.TrimSpace(req.Ref)
	if ref == "" || isRootRef(ref) {
		writeError(w, http.StatusBadRequest, "请指定要同步的网盘目录 ref（不能为根目录 /）")
		return
	}

	cfg, client, closeFn, ok := s.openExplorerClient(w, r)
	if !ok {
		return
	}
	defer closeFn()
	ctx := r.Context()

	syncer, ok := client.(storage.ExplorerCloudSyncer)
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("当前存储后端 (%s) 不支持从云端同步变更", normalizedBackend(cfg)))
		return
	}
	resolved, err := client.ResolveDir(ctx, ref)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if cleanSlashPath(resolved) == "/" {
		writeError(w, http.StatusBadRequest, "不能对根目录 / 执行云端同步")
		return
	}
	stats, err := syncer.SyncFileChangesFromCloud(ctx, resolved)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.auditExplorer(ctx, fmt.Sprintf("云盘浏览器同步云端变化: %s", resolved))
	payload := map[string]any{"ok": true}
	if stats != nil {
		payload["stats"] = stats
	}
	writeJSON(w, http.StatusOK, payload)
}
