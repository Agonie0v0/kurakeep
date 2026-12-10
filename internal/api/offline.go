package api

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

type offlineTargetOption struct {
	Key        string `json:"key"`
	Label      string `json:"label"`
	Ref        string `json:"ref"`
	Configured bool   `json:"configured"`
}

type offlineListResponse struct {
	Supported   bool                  `json:"supported"`
	Configured  bool                  `json:"configured"`
	Backend     string                `json:"backend"`
	Targets     []offlineTargetOption `json:"targets"`
	Tasks       []storage.OfflineTask `json:"tasks"`
	QuotaTotal  int                   `json:"quota_total"`
	QuotaRemain int                   `json:"quota_remain"`
}

type offlineTorrentSummary struct {
	FileName  string `json:"filename"`
	Name      string `json:"name"`
	InfoHash  string `json:"info_hash"`
	MagnetURL string `json:"magnet_url"`
}

func buildOfflineTargets(cfg config.AppConfig) []offlineTargetOption {
	creds := hasStorageCreds(cfg)
	defs := []struct {
		key   string
		label string
		ref   string
	}{
		{key: "mixed_inbox", label: "混合收件箱", ref: cfg.MixedInbox},
		{key: "jav_inbox", label: "日区收件箱", ref: cfg.JavInbox},
		{key: "cn_inbox", label: "国产收件箱", ref: cfg.CnInbox},
	}
	targets := make([]offlineTargetOption, 0, len(defs))
	for _, d := range defs {
		ref := strings.TrimSpace(d.ref)
		targets = append(targets, offlineTargetOption{
			Key:        d.key,
			Label:      d.label,
			Ref:        ref,
			Configured: creds && ref != "",
		})
	}
	return targets
}

func (s *Server) openOfflineClient(w http.ResponseWriter, r *http.Request) (config.AppConfig, storage.OfflineClient, func(), bool) {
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
	oc, ok := client.(storage.OfflineClient)
	if !ok {
		closeFn()
		writeError(w, http.StatusBadRequest, "当前存储后端不支持离线下载")
		return cfg, nil, nil, false
	}
	return cfg, oc, closeFn, true
}

func (s *Server) auditOffline(r *http.Request, msg string) {
	_ = s.db.InsertLog(r.Context(), &db.LogEntry{
		Level:   "INFO",
		Module:  "offline",
		Message: msg,
	})
}

func (s *Server) handleListOfflineTasks(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	targets := buildOfflineTargets(cfg)
	configured := hasStorageCreds(cfg)
	backend := normalizedBackend(cfg)

	if !configured {
		writeJSON(w, http.StatusOK, offlineListResponse{
			Supported:  false,
			Configured: false,
			Backend:    backend,
			Targets:    targets,
			Tasks:      []storage.OfflineTask{},
		})
		return
	}

	client, err := s.engine.NewStorageClient(cfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, "云盘存储连接失败: "+err.Error())
		return
	}
	if closer, ok := client.(io.Closer); ok {
		defer closer.Close()
	}

	oc, ok := client.(storage.OfflineClient)
	if !ok {
		writeJSON(w, http.StatusOK, offlineListResponse{
			Supported:  false,
			Configured: true,
			Backend:    client.BackendName(),
			Targets:    targets,
			Tasks:      []storage.OfflineTask{},
		})
		return
	}

	res, err := oc.ListOfflineTasks(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	tasks := res.Tasks
	if tasks == nil {
		tasks = []storage.OfflineTask{}
	}
	if res.Backend != "" {
		backend = res.Backend
	} else if client.BackendName() != "" {
		backend = client.BackendName()
	}

	writeJSON(w, http.StatusOK, offlineListResponse{
		Supported:   true,
		Configured:  true,
		Backend:     backend,
		Targets:     targets,
		Tasks:       tasks,
		QuotaTotal:  res.QuotaTotal,
		QuotaRemain: res.QuotaRemain,
	})
}

func (s *Server) handleAddOfflineTasks(w http.ResponseWriter, r *http.Request) {
	rawURLs, targetDir, torrents, err := parseAddOfflineRequest(w, r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	urls := dedupeOfflineURLs(rawURLs)
	if len(urls) == 0 {
		writeError(w, http.StatusBadRequest, "请至少提供一个下载链接或种子文件")
		return
	}

	_, oc, closeFn, ok := s.openOfflineClient(w, r)
	if !ok {
		return
	}
	defer closeFn()

	hashes, err := oc.AddOfflineURLs(r.Context(), urls, targetDir)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if hashes == nil {
		hashes = []string{}
	}
	if torrents == nil {
		torrents = []offlineTorrentSummary{}
	}

	s.auditOffline(r, fmt.Sprintf("提交离线任务 %d 条 (种子 %d 个) -> %s", len(urls), len(torrents), targetDir))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"submitted": len(urls),
		"hashes":    hashes,
		"torrents":  torrents,
	})
}

func (s *Server) handleDeleteOfflineTasks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	hashes := parseQueryHashes(q["hash"], q["hashes"])
	scope := strings.ToLower(strings.TrimSpace(q.Get("scope")))
	delRaw := strings.ToLower(strings.TrimSpace(q.Get("delete_files")))
	deleteFiles := delRaw == "true" || delRaw == "1"

	if len(hashes) == 0 && scope == "" {
		writeError(w, http.StatusBadRequest, "请指定要删除的任务 hash 或清理范围 scope")
		return
	}
	if scope != "" {
		var err error
		scope, err = storage.NormalizeOfflineScope(scope)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	_, oc, closeFn, ok := s.openOfflineClient(w, r)
	if !ok {
		return
	}
	defer closeFn()

	ctx := r.Context()
	if len(hashes) > 0 {
		if err := oc.DeleteOfflineTasks(ctx, hashes, deleteFiles); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		s.auditOffline(r, fmt.Sprintf("删除离线任务 %d 项 (delete_files=%v)", len(hashes), deleteFiles))
	}
	if scope != "" {
		if err := oc.ClearOfflineTasks(ctx, scope); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		s.auditOffline(r, fmt.Sprintf("清理离线任务: scope=%s", scope))
	}

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func parseAddOfflineRequest(w http.ResponseWriter, r *http.Request) (urls []string, targetDir string, torrents []offlineTorrentSummary, err error) {
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	mediaType := ""
	if ct != "" {
		mediaType, _, err = mime.ParseMediaType(ct)
		if err != nil {
			return nil, "", nil, fmt.Errorf("无效的 Content-Type")
		}
	}

	if mediaType == "multipart/form-data" {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			return nil, "", nil, fmt.Errorf("表单解析失败: %w", err)
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		targetDir = strings.TrimSpace(r.FormValue("target_dir"))
		urls = append(urls, parseMultipartURLValues(r.MultipartForm.Value["urls"])...)

		var headers []*multipart.FileHeader
		for _, field := range []string{"torrents", "files", "torrent", "file"} {
			headers = append(headers, r.MultipartForm.File[field]...)
		}
		for _, fh := range headers {
			if fh == nil {
				continue
			}
			magnetURL, summary, convErr := convertUploadedTorrent(fh)
			if convErr != nil {
				return nil, "", nil, convErr
			}
			urls = append(urls, magnetURL)
			torrents = append(torrents, summary)
		}
		return urls, targetDir, torrents, nil
	}

	if mediaType != "" && mediaType != "application/json" {
		return nil, "", nil, fmt.Errorf("不支持的 Content-Type: %s", mediaType)
	}

	var req struct {
		URLs      json.RawMessage `json:"urls"`
		TargetDir string          `json:"target_dir"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, "", nil, fmt.Errorf("请求 JSON 格式错误")
	}
	targetDir = strings.TrimSpace(req.TargetDir)
	urls, err = parseFlexibleURLList(req.URLs)
	if err != nil {
		return nil, "", nil, err
	}
	return urls, targetDir, nil, nil
}

func convertUploadedTorrent(fh *multipart.FileHeader) (string, offlineTorrentSummary, error) {
	f, err := fh.Open()
	if err != nil {
		return "", offlineTorrentSummary{}, fmt.Errorf("读取种子文件 %s 失败: %w", fh.Filename, err)
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, storage.MaxTorrentSize+1))
	if err != nil {
		return "", offlineTorrentSummary{}, fmt.Errorf("读取种子文件 %s 失败: %w", fh.Filename, err)
	}
	if len(data) > storage.MaxTorrentSize {
		return "", offlineTorrentSummary{}, fmt.Errorf("种子文件 %s 超过 16MB 大小限制", fh.Filename)
	}

	magnetURL, name, infoHash, err := storage.TorrentToMagnet(data)
	if err != nil {
		return "", offlineTorrentSummary{}, fmt.Errorf("解析种子文件 %s 失败: %w", fh.Filename, err)
	}
	return magnetURL, offlineTorrentSummary{
		FileName:  fh.Filename,
		Name:      name,
		InfoHash:  infoHash,
		MagnetURL: magnetURL,
	}, nil
}

func parseFlexibleURLList(raw json.RawMessage) ([]string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var list []string
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, fmt.Errorf("urls 数组格式错误")
		}
		return splitURLStrings(list), nil
	}
	var single string
	if err := json.Unmarshal(raw, &single); err != nil {
		return nil, fmt.Errorf("urls 参数格式错误")
	}
	return splitURLStrings([]string{single}), nil
}

func parseMultipartURLValues(values []string) []string {
	var out []string
	for _, v := range values {
		trimmed := strings.TrimSpace(v)
		if strings.HasPrefix(trimmed, "[") {
			var list []string
			if err := json.Unmarshal([]byte(trimmed), &list); err == nil {
				out = append(out, splitURLStrings(list)...)
				continue
			}
		}
		out = append(out, splitURLStrings([]string{v})...)
	}
	return out
}

func splitURLStrings(inputs []string) []string {
	var out []string
	for _, s := range inputs {
		for _, line := range strings.FieldsFunc(s, func(r rune) bool {
			return r == '\n' || r == '\r'
		}) {
			if t := strings.TrimSpace(line); t != "" {
				out = append(out, t)
			}
		}
	}
	return out
}

func dedupeOfflineURLs(urls []string) []string {
	seen := make(map[string]struct{}, len(urls))
	out := make([]string, 0, len(urls))
	for _, raw := range urls {
		u := strings.TrimSpace(raw)
		if u == "" {
			continue
		}
		key := "url:" + u
		if hash := storage.ExtractMagnetInfoHash(u); hash != "" {
			key = "btih:" + hash
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, u)
	}
	return out
}

func parseQueryHashes(groups ...[]string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, group := range groups {
		for _, raw := range group {
			for _, part := range strings.Split(raw, ",") {
				h := strings.TrimSpace(part)
				if h == "" {
					continue
				}
				if _, ok := seen[h]; ok {
					continue
				}
				seen[h] = struct{}{}
				out = append(out, h)
			}
		}
	}
	return out
}
