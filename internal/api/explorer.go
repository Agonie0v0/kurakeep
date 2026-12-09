package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path"
	"sort"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

const errStorageNotConfigured = "云盘存储尚未配置，请先在设置中填写 CloudDrive2 / 115 连接信息"

var (
	junkExts     = map[string]struct{}{".txt": {}, ".url": {}, ".html": {}, ".htm": {}, ".apk": {}, ".torrent": {}, ".lnk": {}}
	subtitleExts = map[string]struct{}{".srt": {}, ".ass": {}, ".ssa": {}, ".sub": {}, ".vtt": {}, ".sup": {}, ".idx": {}}
	imageExts    = map[string]struct{}{".jpg": {}, ".jpeg": {}, ".png": {}, ".webp": {}, ".gif": {}, ".bmp": {}}
)

type explorerRoot struct {
	Key        string `json:"key"`
	Label      string `json:"label"`
	Tag        string `json:"tag"`
	Ref        string `json:"ref"`
	Configured bool   `json:"configured"`
}

type explorerItem struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	IsDir  bool   `json:"is_dir"`
	Size   int64  `json:"size"`
	Mtime  int64  `json:"mtime"`
	Kind   string `json:"kind"`
	IsJunk bool   `json:"is_junk"`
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
	for _, p := range []struct{ key, label, tag, ref string }{
		{"mixed_inbox", "混合收件箱", "inbox", cfg.MixedInbox},
		{"jav_inbox", "日区收件箱", "inbox", cfg.JavInbox},
		{"cn_inbox", "国产收件箱", "inbox", cfg.CnInbox},
		{"jav_library", "日区目标库", "library", cfg.JavLibrary},
		{"cn_library", "国产目标库", "library", cfg.CnLibrary},
	} {
		ref := strings.TrimSpace(p.ref)
		items = append(items, explorerRoot{Key: p.key, Label: p.label, Tag: p.tag, Ref: ref, Configured: creds && ref != ""})
	}
	writeJSON(w, http.StatusOK, map[string]any{"backend": backend, "items": items})
}

func classifyEntry(e storage.Entry, words config.WordsConfig) explorerItem {
	item := explorerItem{ID: e.ID, Name: e.Name, IsDir: e.IsDir, Size: e.Size, Mtime: e.Mtime, Kind: "dir"}
	if e.IsDir {
		return item
	}
	ext := strings.ToLower(path.Ext(e.Name))
	isVideo := cleaner.IsVideo(e.Name)
	_, junkExt := junkExts[ext]
	item.IsJunk = junkExt
	// Ad-word matching skips video files so a "delete all junk" action can never sweep up real videos.
	if !item.IsJunk && !isVideo {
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

	_, isSub := subtitleExts[ext]
	_, isImg := imageExts[ext]
	switch {
	case isVideo:
		item.Kind = "video"
	case isSub:
		item.Kind = "subtitle"
	case isImg:
		item.Kind = "image"
	case item.IsJunk:
		item.Kind = "junk"
	default:
		item.Kind = "other"
	}
	return item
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

func (s *Server) handleExplorerList(w http.ResponseWriter, r *http.Request) {
	cfg, client, closeFn, ok := s.openExplorerClient(w, r)
	if !ok {
		return
	}
	defer closeFn()
	ctx := r.Context()

	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		ref = backendRootRef(normalizedBackend(cfg))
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

	items := make([]explorerItem, 0, len(entries))
	for _, e := range entries {
		items = append(items, classifyEntry(e, cfg.Words))
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].IsDir != items[j].IsDir {
			return items[i].IsDir
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"backend": client.BackendName(),
		"current": resolved,
		"parent":  parentRef(resolved),
		"items":   items,
	})
}

func validateEntryName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return "", false
	}
	return name, true
}

// isProtectedRef reports whether id is a backend root or a configured inbox/library directory.
func isProtectedRef(cfg config.AppConfig, id string) bool {
	norm := func(v string) string {
		v = strings.TrimSpace(v)
		if v != "/" {
			v = strings.TrimRight(v, "/")
		}
		return v
	}
	id = norm(id)
	if id == "" || id == "/" || id == "0" {
		return true
	}
	for _, p := range []string{cfg.MixedInbox, cfg.JavInbox, cfg.CnInbox, cfg.JavLibrary, cfg.CnLibrary} {
		if p = norm(p); p != "" && p == id {
			return true
		}
	}
	return false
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
	if isProtectedRef(cfg, id) {
		writeError(w, http.StatusBadRequest, "不能重命名云盘根目录或已配置的收件箱/目标库目录")
		return
	}
	ctx := r.Context()
	if err := client.Rename(ctx, id, newName, explorerPacer(cfg)); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.auditExplorer(ctx, fmt.Sprintf("云盘浏览器重命名: %s -> %s", id, newName))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "new_name": newName})
}

func (s *Server) handleExplorerDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "删除请求格式错误")
		return
	}
	ids := make([]string, 0, len(req.IDs))
	for _, id := range req.IDs {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		writeError(w, http.StatusBadRequest, "ids 不能为空")
		return
	}
	cfg, client, closeFn, ok := s.openExplorerClient(w, r)
	if !ok {
		return
	}
	defer closeFn()
	for _, id := range ids {
		if isProtectedRef(cfg, id) {
			writeError(w, http.StatusBadRequest, "不能删除云盘根目录或已配置的收件箱/目标库目录: "+id)
			return
		}
	}
	ctx := r.Context()
	what := fmt.Sprintf("explorer:%d 项", len(ids))
	if err := client.Delete(ctx, ids, explorerPacer(cfg), what); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.auditExplorer(ctx, fmt.Sprintf("云盘浏览器删除 %d 项: %s", len(ids), strings.Join(ids, ", ")))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": len(ids)})
}
