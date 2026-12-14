package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

const (
	offlineListCacheTTL     = 30 * time.Second
	offlineListRPCTimeout   = 12 * time.Second
	kvOfflineTrackedHashes  = "offline_tracked_hashes"
	maxOfflineTrackedHashes = 200
)

type offlineListCacheEntry struct {
	resp      offlineListResponse
	expiresAt time.Time
}

type offlineListFlight struct {
	done       chan struct{}
	resp       offlineListResponse
	errBody    map[string]any
	statusCode int
	err        error
}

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
	Quota       *storage.OfflineQuota `json:"quota,omitempty"`
}

type offlineTorrentSummary struct {
	FileName  string `json:"filename"`
	Name      string `json:"name"`
	InfoHash  string `json:"info_hash"`
	MagnetURL string `json:"magnet_url"`
}

func buildOfflineTargets(cfg config.AppConfig) []offlineTargetOption {
	creds := hasStorageCreds(cfg)
	cats := cfg.EnabledCategories()
	targets := make([]offlineTargetOption, 0, 1+len(cats))
	mixedRef := strings.TrimSpace(cfg.MixedInbox)
	targets = append(targets, offlineTargetOption{
		Key:        "mixed_inbox",
		Label:      "混合收件箱",
		Ref:        mixedRef,
		Configured: creds && mixedRef != "",
	})
	for _, cat := range cats {
		ref := strings.TrimSpace(cat.InboxDir)
		targets = append(targets, offlineTargetOption{
			Key:        cat.ID + "_inbox",
			Label:      cat.Name + "收件箱",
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

func storageConfigFingerprint(cfg config.AppConfig) string {
	h := sha256.New()
	writeField := func(k, v string) {
		_, _ = h.Write([]byte(k))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strings.TrimSpace(v)))
		_, _ = h.Write([]byte{0})
	}
	writeField("backend", normalizedBackend(cfg))
	writeField("cd2_addr", cfg.Cd2Address)
	writeField("cd2_tok", cfg.Cd2Token)
	writeField("115_ck", cfg.Cookies115)
	return hex.EncodeToString(h.Sum(nil))
}

func offlineConfigFingerprint(cfg config.AppConfig) string {
	h := sha256.New()
	_, _ = h.Write([]byte(storageConfigFingerprint(cfg)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.TrimSpace(cfg.MixedInbox)))
	for _, cat := range cfg.EnabledCategories() {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(cat.ID))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(cat.Name))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strings.TrimSpace(cat.InboxDir)))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func cloneOfflineListResponse(in offlineListResponse) offlineListResponse {
	out := in
	if in.Targets != nil {
		out.Targets = append([]offlineTargetOption(nil), in.Targets...)
	}
	if in.Tasks != nil {
		out.Tasks = append([]storage.OfflineTask(nil), in.Tasks...)
	}
	if in.Quota != nil {
		q := *in.Quota
		out.Quota = &q
	}
	return out
}

func (s *Server) invalidateOfflineCache() {
	s.offlineCacheMu.Lock()
	s.offlineEpoch++
	s.offlineCache = nil
	s.offlineCacheMu.Unlock()
}

func (s *Server) currentOfflineEpoch() uint64 {
	s.offlineCacheMu.Lock()
	ep := s.offlineEpoch
	s.offlineCacheMu.Unlock()
	return ep
}

func (s *Server) storeOfflineCacheIfUnchanged(key string, resp offlineListResponse, startEpoch uint64) {
	s.offlineCacheMu.Lock()
	defer s.offlineCacheMu.Unlock()
	if s.offlineEpoch != startEpoch {
		return
	}
	if s.offlineCache == nil {
		s.offlineCache = make(map[string]offlineListCacheEntry)
	}
	if len(s.offlineCache) >= 32 {
		now := time.Now()
		for k, v := range s.offlineCache {
			if !now.Before(v.expiresAt) {
				delete(s.offlineCache, k)
			}
		}
		if len(s.offlineCache) >= 32 {
			s.offlineCache = make(map[string]offlineListCacheEntry)
		}
	}
	s.offlineCache[key] = offlineListCacheEntry{
		resp:      cloneOfflineListResponse(resp),
		expiresAt: time.Now().Add(offlineListCacheTTL),
	}
}

func (s *Server) finishOfflineFlight(key string, flight *offlineListFlight, startEpoch uint64, cacheable bool) {
	s.offlineCacheMu.Lock()
	if cur, ok := s.offlineFlights[key]; ok && cur == flight {
		delete(s.offlineFlights, key)
	}
	if cacheable && s.offlineEpoch == startEpoch {
		if s.offlineCache == nil {
			s.offlineCache = make(map[string]offlineListCacheEntry)
		}
		if len(s.offlineCache) >= 32 {
			now := time.Now()
			for k, v := range s.offlineCache {
				if !now.Before(v.expiresAt) {
					delete(s.offlineCache, k)
				}
			}
			if len(s.offlineCache) >= 32 {
				s.offlineCache = make(map[string]offlineListCacheEntry)
			}
		}
		s.offlineCache[key] = offlineListCacheEntry{
			resp:      cloneOfflineListResponse(flight.resp),
			expiresAt: time.Now().Add(offlineListCacheTTL),
		}
	}
	close(flight.done)
	s.offlineCacheMu.Unlock()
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

	candidatePaths := make([]string, 0, len(targets))
	for _, t := range targets {
		if t.Configured && t.Ref != "" {
			candidatePaths = append(candidatePaths, t.Ref)
		}
	}

	force := parseQueryBool(r.URL.Query().Get("force"))

	fetchOfflineList := func(parentCtx context.Context, forceRefresh bool) (offlineListResponse, int, map[string]any, error) {
		queryCtx, cancel := context.WithTimeout(parentCtx, offlineListRPCTimeout)
		defer cancel()

		client, cerr := s.engine.NewStorageClient(cfg)
		if cerr != nil {
			return offlineListResponse{}, http.StatusBadRequest, map[string]any{
				"error":      "云盘存储连接失败: " + cerr.Error(),
				"supported":  false,
				"configured": true,
				"backend":    backend,
				"targets":    targets,
			}, cerr
		}
		if closer, ok := client.(io.Closer); ok {
			defer closer.Close()
		}

		curBackend := backend
		if client.BackendName() != "" {
			curBackend = client.BackendName()
		}

		oc, ok := client.(storage.OfflineClient)
		if !ok {
			return offlineListResponse{
				Supported:  false,
				Configured: true,
				Backend:    curBackend,
				Targets:    targets,
				Tasks:      []storage.OfflineTask{},
			}, http.StatusOK, nil, nil
		}

		var res storage.OfflineListResult
		var lerr error
		if forceRefresh {
			if setter, ok := oc.(interface{ SetForceRefresh(bool) }); ok {
				setter.SetForceRefresh(true)
			}
		}
		if fl, ok := oc.(interface {
			ListOfflineTasksInPathsWithForce(context.Context, []string, bool) (storage.OfflineListResult, error)
		}); ok && curBackend == config.BackendCD2 {
			res, lerr = fl.ListOfflineTasksInPathsWithForce(queryCtx, candidatePaths, forceRefresh)
		} else if lister, ok := oc.(storage.OfflinePathLister); ok && curBackend == config.BackendCD2 {
			res, lerr = lister.ListOfflineTasksInPaths(queryCtx, candidatePaths)
		} else {
			res, lerr = oc.ListOfflineTasks(queryCtx)
		}
		if lerr != nil {
			return offlineListResponse{}, http.StatusBadGateway, map[string]any{
				"error":      lerr.Error(),
				"supported":  true,
				"configured": true,
				"backend":    curBackend,
				"targets":    targets,
			}, lerr
		}

		tasks := res.Tasks
		if tasks == nil {
			tasks = []storage.OfflineTask{}
		}
		if res.Backend != "" {
			curBackend = res.Backend
		}

		quota := res.Quota
		if quota == nil && (res.QuotaTotal > 0 || res.QuotaRemain > 0) {
			used := res.QuotaTotal - res.QuotaRemain
			if used < 0 {
				used = 0
			}
			quota = &storage.OfflineQuota{
				Total: res.QuotaTotal,
				Used:  used,
				Left:  res.QuotaRemain,
			}
		}

		return offlineListResponse{
			Supported:   true,
			Configured:  true,
			Backend:     curBackend,
			Targets:     targets,
			Tasks:       tasks,
			QuotaTotal:  res.QuotaTotal,
			QuotaRemain: res.QuotaRemain,
			Quota:       quota,
		}, http.StatusOK, nil, nil
	}

	writeOfflineResult := func(resp offlineListResponse, statusCode int, errBody map[string]any, ferr error) {
		if ferr != nil || statusCode != http.StatusOK {
			if errBody != nil {
				writeJSON(w, statusCode, errBody)
			} else {
				writeError(w, statusCode, ferr.Error())
			}
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}

	cacheKey := offlineConfigFingerprint(cfg)

	if force {
		startEpoch := s.currentOfflineEpoch()
		resp, statusCode, errBody, ferr := fetchOfflineList(ctx, true)
		if ferr == nil && statusCode == http.StatusOK && resp.Supported {
			s.storeOfflineCacheIfUnchanged(cacheKey, resp, startEpoch)
		}
		writeOfflineResult(resp, statusCode, errBody, ferr)
		return
	}

	if err := ctx.Err(); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":      "请求已取消",
			"supported":  true,
			"configured": true,
			"backend":    backend,
			"targets":    targets,
		})
		return
	}

	s.offlineCacheMu.Lock()
	if entry, ok := s.offlineCache[cacheKey]; ok && time.Now().Before(entry.expiresAt) {
		cached := cloneOfflineListResponse(entry.resp)
		s.offlineCacheMu.Unlock()
		writeJSON(w, http.StatusOK, cached)
		return
	}
	if flight, ok := s.offlineFlights[cacheKey]; ok {
		s.offlineCacheMu.Unlock()
		select {
		case <-flight.done:
			writeOfflineResult(cloneOfflineListResponse(flight.resp), flight.statusCode, flight.errBody, flight.err)
		case <-ctx.Done():
			writeJSON(w, http.StatusGatewayTimeout, map[string]any{
				"error":      "获取离线任务列表超时或已取消",
				"supported":  true,
				"configured": true,
				"backend":    backend,
				"targets":    targets,
			})
		}
		return
	}
	startEpoch := s.offlineEpoch
	flight := &offlineListFlight{done: make(chan struct{})}
	if s.offlineFlights == nil {
		s.offlineFlights = make(map[string]*offlineListFlight)
	}
	s.offlineFlights[cacheKey] = flight
	s.offlineCacheMu.Unlock()

	completed := false
	defer func() {
		if !completed {
			flight.statusCode = http.StatusInternalServerError
			flight.err = fmt.Errorf("查询离线任务异常中断")
			flight.errBody = map[string]any{
				"error":      flight.err.Error(),
				"supported":  true,
				"configured": true,
				"backend":    backend,
				"targets":    targets,
			}
			s.finishOfflineFlight(cacheKey, flight, startEpoch, false)
		}
	}()

	resp, statusCode, errBody, ferr := fetchOfflineList(context.Background(), false)
	flight.resp = resp
	flight.statusCode = statusCode
	flight.errBody = errBody
	flight.err = ferr
	completed = true
	s.finishOfflineFlight(cacheKey, flight, startEpoch, ferr == nil && statusCode == http.StatusOK && resp.Supported)

	writeOfflineResult(resp, statusCode, errBody, ferr)
}

func isEmptyOrRootOfflineTarget(dir string) bool {
	s := strings.ReplaceAll(strings.TrimSpace(dir), `\`, "/")
	if s == "" || s == "0" {
		return true
	}
	return strings.Trim(s, "/") == ""
}

func firstConfiguredOfflineInbox(cfg config.AppConfig) string {
	if trimmed := strings.TrimSpace(cfg.MixedInbox); !isEmptyOrRootOfflineTarget(trimmed) {
		return trimmed
	}
	for _, cat := range cfg.EnabledCategories() {
		if trimmed := strings.TrimSpace(cat.InboxDir); !isEmptyOrRootOfflineTarget(trimmed) {
			return trimmed
		}
	}
	for _, p := range []string{cfg.JavInbox, cfg.CnInbox} {
		if trimmed := strings.TrimSpace(p); !isEmptyOrRootOfflineTarget(trimmed) {
			return trimmed
		}
	}
	return ""
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func resolveOfflineTargetDir(cfg config.AppConfig, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if isEmptyOrRootOfflineTarget(trimmed) {
		first := firstConfiguredOfflineInbox(cfg)
		if first == "" {
			return "", fmt.Errorf("请先在设置中配置至少一个收件箱目录，或手动指定保存目录")
		}
		return first, nil
	}

	lower := strings.ToLower(trimmed)
	if lower == "mixed_inbox" || lower == "mixed" {
		if p := strings.TrimSpace(cfg.MixedInbox); p != "" {
			return p, nil
		}
		return "", fmt.Errorf("混合收件箱目录尚未配置")
	}

	if !strings.ContainsAny(trimmed, `/\`) && !isAllDigits(trimmed) {
		for _, cat := range cfg.EnabledCategories() {
			if lower == cat.ID+"_inbox" || lower == cat.ID {
				if p := strings.TrimSpace(cat.InboxDir); p != "" {
					return p, nil
				}
				return "", fmt.Errorf("分类「%s」的收件箱目录尚未配置", cat.Name)
			}
		}
	}

	return trimmed, nil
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

	cfg, oc, closeFn, ok := s.openOfflineClient(w, r)
	if !ok {
		return
	}
	defer closeFn()

	resolvedTarget, targetErr := resolveOfflineTargetDir(cfg, targetDir)
	if targetErr != nil {
		writeError(w, http.StatusBadRequest, targetErr.Error())
		return
	}
	targetDir = resolvedTarget

	hashes, err := oc.AddOfflineURLs(r.Context(), urls, targetDir)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.invalidateOfflineCache()
	if hashes == nil {
		hashes = []string{}
	}
	if torrents == nil {
		torrents = []offlineTorrentSummary{}
	}
	s.recordTrackedOfflineHashes(context.WithoutCancel(r.Context()), hashes, torrents, urls)

	s.auditOffline(r, fmt.Sprintf("提交离线任务 %d 条 (种子 %d 个) -> %s", len(urls), len(torrents), targetDir))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"submitted":  len(urls),
		"target_dir": targetDir,
		"hashes":     hashes,
		"torrents":   torrents,
	})
}

func (s *Server) handleRetryOfflineTask(w http.ResponseWriter, r *http.Request) {
	var req struct {
		InfoHash       string `json:"info_hash"`
		URL            string `json:"url"`
		SavePath       string `json:"save_path"`
		CloudName      string `json:"cloud_name"`
		CloudAccountID string `json:"cloud_account_id"`
		ParentID       string `json:"parent_id"`
		DirID          string `json:"dir_id"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "重试请求 JSON 格式错误")
		return
	}
	infoHash := strings.TrimSpace(req.InfoHash)
	rawURL := strings.TrimSpace(req.URL)
	if infoHash == "" && rawURL == "" {
		writeError(w, http.StatusBadRequest, "请提供任务的 info_hash 或下载链接 url")
		return
	}

	cfg, oc, closeFn, ok := s.openOfflineClient(w, r)
	if !ok {
		return
	}
	defer closeFn()

	retryClient, ok := oc.(storage.OfflineRetryClient)
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("当前存储后端 (%s) 暂不支持重试离线任务，请删除后重新提交", normalizedBackend(cfg)))
		return
	}

	parentID := strings.TrimSpace(req.ParentID)
	if parentID == "" {
		parentID = strings.TrimSpace(req.DirID)
	}
	params := storage.OfflineRetryParams{
		CloudName:      strings.TrimSpace(req.CloudName),
		CloudAccountID: strings.TrimSpace(req.CloudAccountID),
		InfoHash:       infoHash,
		URL:            rawURL,
		ParentID:       parentID,
		SavePath:       strings.TrimSpace(req.SavePath),
	}
	if err := retryClient.RestartOfflineTask(r.Context(), params); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.invalidateOfflineCache()

	s.auditOffline(r, fmt.Sprintf("重试离线任务: hash=%s path=%s", infoHash, params.SavePath))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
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
		s.invalidateOfflineCache()
		s.auditOffline(r, fmt.Sprintf("删除离线任务 %d 项 (delete_files=%v)", len(hashes), deleteFiles))
	}
	if scope != "" {
		if err := oc.ClearOfflineTasks(ctx, scope); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		s.invalidateOfflineCache()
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
		if targetDir == "" {
			targetDir = strings.TrimSpace(r.FormValue("target"))
		}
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
		Target    string          `json:"target"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, "", nil, fmt.Errorf("请求 JSON 格式错误")
	}
	targetDir = strings.TrimSpace(req.TargetDir)
	if targetDir == "" {
		targetDir = strings.TrimSpace(req.Target)
	}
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

func (s *Server) recordTrackedOfflineHashes(ctx context.Context, returnedHashes []string, torrents []offlineTorrentSummary, submittedURLs []string) {
	if s.db == nil {
		return
	}
	var incoming []string
	seenIncoming := make(map[string]struct{})
	addHash := func(raw string) {
		h := strings.ToLower(strings.TrimSpace(raw))
		if h == "" {
			return
		}
		if _, exists := seenIncoming[h]; exists {
			return
		}
		seenIncoming[h] = struct{}{}
		incoming = append(incoming, h)
	}
	for _, h := range returnedHashes {
		addHash(h)
	}
	for _, t := range torrents {
		addHash(t.InfoHash)
	}
	for _, u := range submittedURLs {
		addHash(storage.ExtractMagnetInfoHash(u))
	}
	if len(incoming) == 0 {
		return
	}

	s.offlineTrackMu.Lock()
	defer s.offlineTrackMu.Unlock()

	var existing []string
	if raw, ok, err := s.db.GetKV(ctx, kvOfflineTrackedHashes); err == nil && ok && strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &existing)
	}

	merged := make([]string, 0, len(existing)+len(incoming))
	seenExisting := make(map[string]struct{}, len(existing))
	for _, raw := range existing {
		h := strings.ToLower(strings.TrimSpace(raw))
		if h == "" {
			continue
		}
		if _, inNew := seenIncoming[h]; inNew {
			continue
		}
		if _, dup := seenExisting[h]; dup {
			continue
		}
		seenExisting[h] = struct{}{}
		merged = append(merged, h)
	}
	merged = append(merged, incoming...)
	if len(merged) > maxOfflineTrackedHashes {
		merged = merged[len(merged)-maxOfflineTrackedHashes:]
	}
	if encoded, err := json.Marshal(merged); err == nil {
		_ = s.db.SetKV(ctx, kvOfflineTrackedHashes, string(encoded))
	}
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
