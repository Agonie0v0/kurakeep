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
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

const (
	offlineListCacheTTL     = 30 * time.Second
	offline115DirCacheTTL   = 10 * time.Minute
	offlineListRPCTimeout   = 25 * time.Second
	kvOfflineTrackedHashes  = "offline_tracked_hashes"
	kvOfflineSnapshot       = "offline_snapshot_v1"
	kvOfflineLocalTasks     = "offline_local_tasks_v1"
	maxOfflineTrackedHashes = 200
	maxOfflineLocalTasks    = 200
)

type offlineListCacheEntry struct {
	resp      offlineListResponse
	expiresAt time.Time
}

type offline115DirCacheEntry struct {
	resolved  map[string]string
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
	Key         string `json:"key"`
	Label       string `json:"label"`
	Ref         string `json:"ref"`
	ResolvedRef string `json:"resolved_ref,omitempty"`
	Configured  bool   `json:"configured"`
}

type offlineListResponse struct {
	Supported          bool                  `json:"supported"`
	Configured         bool                  `json:"configured"`
	Backend            string                `json:"backend"`
	Targets            []offlineTargetOption `json:"targets"`
	InboxRefs          []string              `json:"inbox_refs,omitempty"`
	HasUnresolvedInbox bool                  `json:"has_unresolved_inbox,omitempty"`
	Tasks              []storage.OfflineTask `json:"tasks"`
	QuotaTotal         int                   `json:"quota_total"`
	QuotaRemain        int                   `json:"quota_remain"`
	Quota              *storage.OfflineQuota `json:"quota,omitempty"`
	SyncedAt           int64                 `json:"synced_at,omitempty"`
	FromCache          bool                  `json:"from_cache,omitempty"`
}

type persistedOfflineSnapshot struct {
	Fingerprint       string                `json:"fingerprint"`
	SyncedAt          int64                 `json:"synced_at"`
	Backend           string                `json:"backend"`
	Supported         bool                  `json:"supported"`
	Tasks             []storage.OfflineTask `json:"tasks"`
	InboxRefs         []string              `json:"inbox_refs,omitempty"`
	ResolvedTargetMap map[string]string     `json:"resolved_target_map,omitempty"`
	QuotaTotal        int                   `json:"quota_total"`
	QuotaRemain       int                   `json:"quota_remain"`
	Quota             *storage.OfflineQuota `json:"quota,omitempty"`
}

type persistedOfflineLocalTasks struct {
	Fingerprint string                `json:"fingerprint"`
	Tasks       []storage.OfflineTask `json:"tasks"`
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

func collectArticleRuleSubdirRefs(cfg config.AppConfig) []string {
	root := strings.TrimSpace(cfg.Article.Inbox)
	if root == "" || isAllDigits(root) || len(cfg.Article.Rules) == 0 {
		return nil
	}
	base := strings.TrimRight(strings.ReplaceAll(root, "\\", "/"), "/")
	if base == "" {
		return nil
	}
	seen := make(map[string]struct{}, len(cfg.Article.Rules))
	out := make([]string, 0, len(cfg.Article.Rules))
	add := func(p string) {
		if p == "" {
			return
		}
		if _, dup := seen[p]; dup {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	for _, rule := range cfg.Article.Rules {
		sec := strings.Trim(strings.ReplaceAll(strings.TrimSpace(rule.Section), "\\", "/"), "/")
		cat := strings.Trim(strings.ReplaceAll(strings.TrimSpace(rule.Category), "\\", "/"), "/")
		switch {
		case sec != "" && cat != "":
			add(base + "/" + sec + "/" + cat)
		case sec != "":
			add(base + "/" + sec)
		case cat != "":
			add(base + "/" + cat)
		}
	}
	return out
}

func collectConfiguredOfflineInboxRefs(cfg config.AppConfig, targets []offlineTargetOption, resolvedByRaw map[string]string, extra ...[]string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0, len(targets)+4)
	add := func(v string) {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return
		}
		if _, dup := seen[trimmed]; dup {
			return
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	addWithResolved := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		add(trimmed)
		if resolvedByRaw != nil {
			if resolved := strings.TrimSpace(resolvedByRaw[trimmed]); resolved != "" {
				add(resolved)
			}
		}
	}

	addWithResolved(cfg.MixedInbox)
	for _, t := range targets {
		addWithResolved(t.Ref)
		add(t.ResolvedRef)
	}
	for _, cat := range cfg.EnabledCategories() {
		addWithResolved(cat.InboxDir)
	}
	addWithResolved(cfg.Article.Inbox)
	for _, sub := range collectArticleRuleSubdirRefs(cfg) {
		addWithResolved(sub)
	}
	for _, list := range extra {
		for _, v := range list {
			add(v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func hasUnresolved115Inbox(backend string, cfg config.AppConfig, targets []offlineTargetOption, resolvedMap map[string]string) bool {
	if !strings.EqualFold(strings.TrimSpace(backend), config.Backend115) {
		return false
	}
	isUnresolved := func(raw string) bool {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || isAllDigits(trimmed) {
			return false
		}
		if resolvedMap != nil {
			if cid := strings.TrimSpace(resolvedMap[trimmed]); isAllDigits(cid) {
				return false
			}
		}
		return true
	}
	if isUnresolved(cfg.MixedInbox) {
		return true
	}
	for _, t := range targets {
		if !t.Configured {
			continue
		}
		ref := strings.TrimSpace(t.Ref)
		if ref == "" || isAllDigits(ref) {
			continue
		}
		if isAllDigits(strings.TrimSpace(t.ResolvedRef)) {
			continue
		}
		if isUnresolved(ref) {
			return true
		}
	}
	for _, cat := range cfg.EnabledCategories() {
		if isUnresolved(cat.InboxDir) {
			return true
		}
	}
	if isUnresolved(cfg.Article.Inbox) {
		return true
	}
	return false
}

func collect115OfflineRawRefs(cfg config.AppConfig, targets []offlineTargetOption) []string {
	rawRefs := make([]string, 0, len(targets)+4)
	seenRaw := make(map[string]struct{})
	addRaw := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		if _, dup := seenRaw[trimmed]; dup {
			return
		}
		seenRaw[trimmed] = struct{}{}
		rawRefs = append(rawRefs, trimmed)
	}
	addRaw(cfg.MixedInbox)
	for _, t := range targets {
		if t.Configured {
			addRaw(t.Ref)
		}
	}
	for _, cat := range cfg.EnabledCategories() {
		addRaw(cat.InboxDir)
	}
	addRaw(cfg.Article.Inbox)
	for _, sub := range collectArticleRuleSubdirRefs(cfg) {
		addRaw(sub)
	}
	return rawRefs
}

func applyResolved115Targets(targets []offlineTargetOption, resolvedMap map[string]string) []offlineTargetOption {
	outTargets := append([]offlineTargetOption(nil), targets...)
	if len(resolvedMap) == 0 {
		return outTargets
	}
	for i := range outTargets {
		if !outTargets[i].Configured {
			continue
		}
		ref := strings.TrimSpace(outTargets[i].Ref)
		if ref == "" {
			continue
		}
		if cid := strings.TrimSpace(resolvedMap[ref]); cid != "" {
			outTargets[i].ResolvedRef = cid
		}
	}
	return outTargets
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func resolve115OfflineInboxRefs(ctx context.Context, client storage.Client, cfg config.AppConfig, targets []offlineTargetOption) ([]offlineTargetOption, map[string]string) {
	return resolve115OfflineInboxRefsWithSeed(ctx, client, cfg, targets, nil)
}

func resolve115OfflineInboxRefsWithSeed(ctx context.Context, client storage.Client, cfg config.AppConfig, targets []offlineTargetOption, seed map[string]string) ([]offlineTargetOption, map[string]string) {
	outTargets := append([]offlineTargetOption(nil), targets...)
	if client == nil {
		return outTargets, nil
	}
	resolvedMap := make(map[string]string)
	for k, v := range seed {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" && v != "" {
			resolvedMap[k] = v
		}
	}
	rawRefs := collect115OfflineRawRefs(cfg, outTargets)
	for _, raw := range rawRefs {
		if isAllDigits(raw) {
			resolvedMap[raw] = raw
			continue
		}
		if existing := strings.TrimSpace(resolvedMap[raw]); isAllDigits(existing) {
			continue
		}
		if ctx != nil && ctx.Err() != nil {
			break
		}
		if cid, err := client.ResolveDir(ctx, raw); err == nil {
			cid = strings.TrimSpace(cid)
			if cid != "" {
				resolvedMap[raw] = cid
			}
		}
	}
	outTargets = applyResolved115Targets(outTargets, resolvedMap)
	if len(resolvedMap) == 0 {
		return outTargets, nil
	}
	return outTargets, resolvedMap
}

func (s *Server) resolve115OfflineInboxRefsCached(ctx context.Context, client storage.Client, cfg config.AppConfig, targets []offlineTargetOption, fp string, force bool) ([]offlineTargetOption, map[string]string) {
	if s == nil || client == nil {
		return resolve115OfflineInboxRefs(ctx, client, cfg, targets)
	}
	now := time.Now()
	var invalidated bool
	if !force {
		s.offlineCacheMu.Lock()
		invalidated = s.offline115DirInvalidated
		if entry, ok := s.offline115Dirs[fp]; ok && now.Before(entry.expiresAt) {
			cached := cloneStringMap(entry.resolved)
			s.offlineCacheMu.Unlock()
			return applyResolved115Targets(targets, cached), cached
		}
		s.offlineCacheMu.Unlock()
	}

	var seed map[string]string
	if !force && !invalidated {
		s.offlineTrackMu.Lock()
		snap, hasSnap := s.readPersistedOfflineSnapshotLocked(ctx, fp)
		s.offlineTrackMu.Unlock()
		if hasSnap && len(snap.ResolvedTargetMap) > 0 {
			seed = snap.ResolvedTargetMap
		}
	}

	outTargets, resolvedMap := resolve115OfflineInboxRefsWithSeed(ctx, client, cfg, targets, seed)

	if ctx == nil || ctx.Err() == nil {
		cachedCopy := cloneStringMap(resolvedMap)
		if cachedCopy == nil {
			cachedCopy = map[string]string{}
		}
		s.offlineCacheMu.Lock()
		if s.offline115Dirs == nil {
			s.offline115Dirs = make(map[string]offline115DirCacheEntry)
		}
		if len(s.offline115Dirs) >= 32 {
			expNow := time.Now()
			for k, v := range s.offline115Dirs {
				if !expNow.Before(v.expiresAt) {
					delete(s.offline115Dirs, k)
				}
			}
			if len(s.offline115Dirs) >= 32 {
				s.offline115Dirs = make(map[string]offline115DirCacheEntry)
			}
		}
		s.offline115Dirs[fp] = offline115DirCacheEntry{
			resolved:  cachedCopy,
			expiresAt: time.Now().Add(offline115DirCacheTTL),
		}
		s.offline115DirInvalidated = false
		s.offlineCacheMu.Unlock()
	}
	return outTargets, resolvedMap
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
	writeField("local_root", cfg.LocalRoot)
	return hex.EncodeToString(h.Sum(nil))
}

func offlineConfigFingerprint(cfg config.AppConfig) string {
	return engine.OfflineConfigFingerprint(cfg)
}

func cloneOfflineListResponse(in offlineListResponse) offlineListResponse {
	out := in
	if in.Targets != nil {
		out.Targets = append([]offlineTargetOption(nil), in.Targets...)
	}
	if in.InboxRefs != nil {
		out.InboxRefs = append([]string(nil), in.InboxRefs...)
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

func (s *Server) invalidateOffline115DirCache() {
	if s == nil {
		return
	}
	s.offlineCacheMu.Lock()
	s.offline115Dirs = nil
	s.offline115DirInvalidated = true
	s.offlineCacheMu.Unlock()
}

func (s *Server) invalidateOfflineCache() {
	s.offlineCacheMu.Lock()
	s.offlineEpoch++
	s.offlineCache = nil
	s.offline115Dirs = nil
	s.offline115DirInvalidated = true
	s.offlineCacheMu.Unlock()
}

func (s *Server) currentOfflineEpoch() uint64 {
	s.offlineCacheMu.Lock()
	ep := s.offlineEpoch
	s.offlineCacheMu.Unlock()
	return ep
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
			InboxRefs:  collectConfiguredOfflineInboxRefs(cfg, targets, nil),
			Tasks:      []storage.OfflineTask{},
		})
		return
	}

	candidatePaths := make([]string, 0, len(targets))
	// Probe Article's mount for externally submitted tasks. Only its leaf
	// directories are destinations, so the root stays out of the add form.
	if cfg.Article.Inbox != "" {
		candidatePaths = append(candidatePaths, cfg.Article.Inbox)
	}
	for _, t := range targets {
		if t.Configured && t.Ref != "" {
			candidatePaths = append(candidatePaths, t.Ref)
		}
	}

	force := parseQueryBool(r.URL.Query().Get("force"))
	sync := force || parseQueryBool(r.URL.Query().Get("sync"))
	if !sync {
		resp := s.loadCachedOfflineResponse(ctx, cfg, targets)
		writeJSON(w, http.StatusOK, resp)
		return
	}

	fetchOfflineList := func(parentCtx context.Context, forceRefresh bool) (offlineListResponse, map[string]string, int, map[string]any, error) {
		queryCtx, cancel := context.WithTimeout(parentCtx, offlineListRPCTimeout)
		defer cancel()

		client, cerr := s.engine.NewStorageClient(cfg)
		if cerr != nil {
			return offlineListResponse{}, nil, http.StatusBadRequest, map[string]any{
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
				InboxRefs:  collectConfiguredOfflineInboxRefs(cfg, targets, nil),
				Tasks:      []storage.OfflineTask{},
			}, nil, http.StatusOK, nil, nil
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
			return offlineListResponse{}, nil, http.StatusBadGateway, map[string]any{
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

		respTargets := append([]offlineTargetOption(nil), targets...)
		var resolvedMap map[string]string
		if strings.EqualFold(curBackend, config.Backend115) {
			respTargets, resolvedMap = s.resolve115OfflineInboxRefsCached(queryCtx, client, cfg, respTargets, offlineConfigFingerprint(cfg), forceRefresh)
		}
		inboxRefs := collectConfiguredOfflineInboxRefs(cfg, respTargets, resolvedMap)
		hasUnresolved := hasUnresolved115Inbox(curBackend, cfg, respTargets, resolvedMap)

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
			Supported:          true,
			Configured:         true,
			Backend:            curBackend,
			Targets:            respTargets,
			InboxRefs:          inboxRefs,
			HasUnresolvedInbox: hasUnresolved,
			Tasks:              tasks,
			QuotaTotal:         res.QuotaTotal,
			QuotaRemain:        res.QuotaRemain,
			Quota:              quota,
		}, resolvedMap, http.StatusOK, nil, nil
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
	flightKey := cacheKey + ":sync"
	if force {
		flightKey = cacheKey + ":force"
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
	if flight, ok := s.offlineFlights[flightKey]; ok {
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
	s.offlineFlights[flightKey] = flight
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
			s.finishOfflineFlight(flightKey, flight, startEpoch, false)
		}
	}()

	resp, resolvedMap, statusCode, errBody, ferr := fetchOfflineList(ctx, force)
	if ferr == nil && statusCode == http.StatusOK {
		s.persistSyncedOfflineSnapshot(context.Background(), cacheKey, startEpoch, time.Now().Unix(), resolvedMap, &resp)
	}
	flight.resp = resp
	flight.statusCode = statusCode
	flight.errBody = errBody
	flight.err = ferr
	completed = true
	s.finishOfflineFlight(flightKey, flight, startEpoch, false)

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
		writeError(w, http.StatusBadRequest, "未识别到有效的下载链接（支持 magnet、ed2k、http/https、ftp、thunder）")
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
	if hashes == nil {
		hashes = []string{}
	}
	if torrents == nil {
		torrents = []offlineTorrentSummary{}
	}
	noCancelCtx := context.WithoutCancel(r.Context())
	newTasks := buildSubmittedOfflineTasks(urls, targetDir, torrents, hashes, time.Now().Unix())
	s.appendLocalOfflineTasks(noCancelCtx, offlineConfigFingerprint(cfg), newTasks)
	s.recordTrackedOfflineHashes(noCancelCtx, hashes, torrents, urls)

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
	s.markLocalAndSnapshotTaskRunning(context.WithoutCancel(r.Context()), offlineConfigFingerprint(cfg), infoHash, rawURL, time.Now().Unix())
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

	cfg, oc, closeFn, ok := s.openOfflineClient(w, r)
	if !ok {
		return
	}
	defer closeFn()

	ctx := r.Context()
	fp := offlineConfigFingerprint(cfg)
	if len(hashes) > 0 {
		if err := oc.DeleteOfflineTasks(ctx, hashes, deleteFiles); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		s.removeLocalAndSnapshotByHashes(context.WithoutCancel(ctx), fp, hashes)
		s.invalidateOfflineCache()
		s.auditOffline(r, fmt.Sprintf("删除离线任务 %d 项 (delete_files=%v)", len(hashes), deleteFiles))
	}
	if scope != "" {
		if err := oc.ClearOfflineTasks(ctx, scope); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		s.removeLocalAndSnapshotByScope(context.WithoutCancel(ctx), fp, scope)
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

var offlineURLSchemes = []string{
	"ed2k://",
	"magnet:?",
	"https://",
	"http://",
	"ftp://",
	"thunder://",
}

func isSchemePrefixChar(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '+' || b == '-' || b == '.'
}

func findNextOfflineScheme(lower string, from int) (idx int, scheme string) {
	bestIdx := -1
	bestScheme := ""
	for _, s := range offlineURLSchemes {
		searchPos := from
		for searchPos < len(lower) {
			rel := strings.Index(lower[searchPos:], s)
			if rel < 0 {
				break
			}
			cand := searchPos + rel
			if cand > 0 && isSchemePrefixChar(lower[cand-1]) {
				searchPos = cand + 1
				continue
			}
			if bestIdx < 0 || cand < bestIdx {
				bestIdx = cand
				bestScheme = s
			}
			break
		}
	}
	return bestIdx, bestScheme
}

func trimOfflineURLTrailingPunct(raw string) string {
	return strings.TrimRight(raw, "，。；、！？）】》」』")
}

func isValidExtractedOfflineURL(scheme, candidate string) bool {
	if len(candidate) <= len(scheme) {
		return false
	}
	body := strings.TrimSpace(candidate[len(scheme):])
	if body == "" {
		return false
	}
	switch scheme {
	case "ed2k://":
		return body != "|/" && body != "/"
	case "http://", "https://", "ftp://":
		return body[0] != '/'
	default:
		return true
	}
}

func asciiLower(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			if b.Len() == 0 {
				b.Grow(len(s))
				b.WriteString(s[:i])
			}
			b.WriteByte(c + ('a' - 'A'))
		} else if b.Len() > 0 {
			b.WriteByte(c)
		}
	}
	if b.Len() == 0 {
		return s
	}
	return b.String()
}

func extractOfflineURLsFromLine(line string) []string {
	if strings.TrimSpace(line) == "" {
		return nil
	}
	lower := asciiLower(line)
	var out []string
	pos := 0
	for pos < len(line) {
		idx, scheme := findNextOfflineScheme(lower, pos)
		if idx < 0 {
			break
		}
		afterScheme := idx + len(scheme)
		if scheme == "ed2k://" {
			var cand string
			if termRel := strings.Index(line[afterScheme:], "|/"); termRel >= 0 {
				end := afterScheme + termRel + 2
				cand = strings.TrimSpace(line[idx:end])
				pos = end
			} else {
				nextIdx, _ := findNextOfflineScheme(lower, afterScheme)
				end := len(line)
				if nextIdx >= 0 {
					end = nextIdx
				}
				cand = strings.TrimRight(strings.TrimSpace(line[idx:end]), "\"'<>")
				cand = trimOfflineURLTrailingPunct(cand)
				pos = end
			}
			if isValidExtractedOfflineURL(scheme, cand) {
				out = append(out, cand)
			}
			continue
		}

		end := afterScheme
		for end < len(line) {
			r, size := utf8.DecodeRuneInString(line[end:])
			if unicode.IsSpace(r) || r == '<' || r == '>' || r == '"' || r == '\'' {
				break
			}
			end += size
		}
		cand := trimOfflineURLTrailingPunct(line[idx:end])
		if isValidExtractedOfflineURL(scheme, cand) {
			out = append(out, cand)
		}
		pos = end
	}
	return out
}

func splitURLStrings(inputs []string) []string {
	var out []string
	for _, s := range inputs {
		for _, line := range strings.FieldsFunc(s, func(r rune) bool {
			return r == '\n' || r == '\r'
		}) {
			out = append(out, extractOfflineURLsFromLine(line)...)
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
	hasReturnedHashFor := func(idx int) bool {
		if len(returnedHashes) == 0 {
			return false
		}
		if len(returnedHashes) == len(submittedURLs) {
			return strings.TrimSpace(returnedHashes[idx]) != ""
		}
		for _, h := range returnedHashes {
			if strings.TrimSpace(h) != "" {
				return true
			}
		}
		return false
	}
	for i, u := range submittedURLs {
		if mh := storage.ExtractMagnetInfoHash(u); mh != "" {
			addHash(mh)
			continue
		}
		if !hasReturnedHashFor(i) {
			if norm := strings.ToLower(strings.TrimSpace(u)); norm != "" {
				addHash("url:" + norm)
			}
		}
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

func localOfflineTaskKey(t storage.OfflineTask) string {
	if h := strings.ToLower(strings.TrimSpace(t.InfoHash)); h != "" {
		return "h:" + h
	}
	if h := strings.ToLower(strings.TrimSpace(storage.ExtractMagnetInfoHash(t.URL))); h != "" {
		return "h:" + h
	}
	if u := strings.ToLower(strings.TrimSpace(t.URL)); u != "" {
		return "u:" + u
	}
	return "n:" + strings.ToLower(strings.TrimSpace(t.Name))
}

func offlineTaskMatchesHashSet(t storage.OfflineTask, hashSet map[string]struct{}) bool {
	if len(hashSet) == 0 {
		return false
	}
	if h := strings.ToLower(strings.TrimSpace(t.InfoHash)); h != "" {
		if _, ok := hashSet[h]; ok {
			return true
		}
	}
	if h := strings.ToLower(strings.TrimSpace(storage.ExtractMagnetInfoHash(t.URL))); h != "" {
		if _, ok := hashSet[h]; ok {
			return true
		}
	}
	return false
}

func offlineTaskMatchesScope(t storage.OfflineTask, normScope string) bool {
	st := strings.ToLower(strings.TrimSpace(t.StatusText))
	isDone := st == storage.OfflineStatusDone || st == "completed" || st == "complete" || st == "finished" || st == "success" || (st == "" && t.Status == 2)
	isFailed := st == storage.OfflineStatusFailed || st == "error" || (st == "" && t.Status < 0)
	switch normScope {
	case storage.OfflineScopeAll:
		return true
	case storage.OfflineScopeDone:
		return isDone
	case storage.OfflineScopeFailed:
		return isFailed
	case storage.OfflineScopeRunning:
		return !isDone && !isFailed
	default:
		return false
	}
}

func mergeOfflineTasks(localTasks, snapTasks []storage.OfflineTask) []storage.OfflineTask {
	out := make([]storage.OfflineTask, 0, len(localTasks)+len(snapTasks))
	seen := make(map[string]struct{}, len(localTasks)+len(snapTasks))
	for i := len(localTasks) - 1; i >= 0; i-- {
		t := localTasks[i]
		key := localOfflineTaskKey(t)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, t)
	}
	for _, t := range snapTasks {
		key := localOfflineTaskKey(t)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, t)
	}
	return out
}

func extractOfflineTaskName(rawURL string, torrentsByMagnet, torrentsByHash map[string]offlineTorrentSummary, infoHash string) string {
	if t, ok := torrentsByMagnet[rawURL]; ok {
		if n := strings.TrimSpace(t.Name); n != "" {
			return n
		}
		if n := strings.TrimSpace(t.FileName); n != "" {
			return n
		}
	}
	if infoHash != "" {
		if t, ok := torrentsByHash[infoHash]; ok {
			if n := strings.TrimSpace(t.Name); n != "" {
				return n
			}
			if n := strings.TrimSpace(t.FileName); n != "" {
				return n
			}
		}
	}
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	if strings.HasPrefix(lower, "magnet:") {
		if parsed, err := url.Parse(rawURL); err == nil {
			if dn := strings.TrimSpace(parsed.Query().Get("dn")); dn != "" {
				return dn
			}
		}
	}
	if strings.HasPrefix(lower, "ed2k://") {
		parts := strings.Split(rawURL, "|")
		if len(parts) >= 4 && strings.EqualFold(parts[1], "file") {
			if name := strings.TrimSpace(parts[2]); name != "" {
				return name
			}
		}
	}
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "ftp://") {
		if parsed, err := url.Parse(rawURL); err == nil {
			base := strings.TrimSpace(path.Base(parsed.Path))
			if base != "" && base != "/" && base != "." {
				return base
			}
		}
	}
	return rawURL
}

func buildSubmittedOfflineTasks(urls []string, targetDir string, torrents []offlineTorrentSummary, returnedHashes []string, nowUnix int64) []storage.OfflineTask {
	torrentsByMagnet := make(map[string]offlineTorrentSummary, len(torrents))
	torrentsByHash := make(map[string]offlineTorrentSummary, len(torrents))
	for _, t := range torrents {
		if t.MagnetURL != "" {
			torrentsByMagnet[t.MagnetURL] = t
		}
		if h := strings.ToLower(strings.TrimSpace(t.InfoHash)); h != "" {
			torrentsByHash[h] = t
		}
	}

	out := make([]storage.OfflineTask, 0, len(urls))
	for i, u := range urls {
		infoHash := strings.ToLower(strings.TrimSpace(storage.ExtractMagnetInfoHash(u)))
		if infoHash == "" && len(returnedHashes) == len(urls) {
			cand := strings.TrimSpace(returnedHashes[i])
			if cand != "" && !strings.ContainsAny(cand, `/\`) {
				infoHash = strings.ToLower(cand)
			}
		}
		name := extractOfflineTaskName(u, torrentsByMagnet, torrentsByHash, infoHash)
		out = append(out, storage.OfflineTask{
			InfoHash:   infoHash,
			Name:       name,
			Status:     0,
			StatusText: storage.OfflineStatusRunning,
			Percent:    0,
			URL:        u,
			SavePath:   targetDir,
			AddTime:    nowUnix,
			UpdateTime: nowUnix,
		})
	}
	return out
}

func (s *Server) readPersistedOfflineSnapshotLocked(ctx context.Context, fp string) (persistedOfflineSnapshot, bool) {
	if s.db == nil {
		return persistedOfflineSnapshot{}, false
	}
	raw, ok, err := s.db.GetKV(ctx, kvOfflineSnapshot)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return persistedOfflineSnapshot{}, false
	}
	var snap persistedOfflineSnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil || snap.Fingerprint != fp {
		return persistedOfflineSnapshot{}, false
	}
	if snap.Tasks == nil {
		snap.Tasks = []storage.OfflineTask{}
	}
	return snap, true
}

func (s *Server) writePersistedOfflineSnapshotLocked(ctx context.Context, snap persistedOfflineSnapshot) {
	if s.db == nil {
		return
	}
	if snap.Tasks == nil {
		snap.Tasks = []storage.OfflineTask{}
	}
	if encoded, err := json.Marshal(snap); err == nil {
		_ = s.db.SetKV(ctx, kvOfflineSnapshot, string(encoded))
	}
}

func (s *Server) readPersistedOfflineLocalTasksLocked(ctx context.Context, fp string) (persistedOfflineLocalTasks, bool) {
	if s.db == nil {
		return persistedOfflineLocalTasks{}, false
	}
	raw, ok, err := s.db.GetKV(ctx, kvOfflineLocalTasks)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return persistedOfflineLocalTasks{}, false
	}
	var local persistedOfflineLocalTasks
	if err := json.Unmarshal([]byte(raw), &local); err != nil || local.Fingerprint != fp {
		return persistedOfflineLocalTasks{}, false
	}
	if local.Tasks == nil {
		local.Tasks = []storage.OfflineTask{}
	}
	return local, true
}

func (s *Server) writePersistedOfflineLocalTasksLocked(ctx context.Context, local persistedOfflineLocalTasks) {
	if s.db == nil {
		return
	}
	if local.Tasks == nil {
		local.Tasks = []storage.OfflineTask{}
	}
	if encoded, err := json.Marshal(local); err == nil {
		_ = s.db.SetKV(ctx, kvOfflineLocalTasks, string(encoded))
	}
}

func (s *Server) loadCachedOfflineResponse(ctx context.Context, cfg config.AppConfig, targets []offlineTargetOption) offlineListResponse {
	backend := normalizedBackend(cfg)
	fp := offlineConfigFingerprint(cfg)
	supported := backend == config.BackendCD2 || backend == config.Backend115

	s.offlineTrackMu.Lock()
	snap, hasSnap := s.readPersistedOfflineSnapshotLocked(ctx, fp)
	local, _ := s.readPersistedOfflineLocalTasksLocked(ctx, fp)
	s.offlineTrackMu.Unlock()

	cachedTargets := append([]offlineTargetOption(nil), targets...)
	var (
		syncedAt    int64
		quotaTotal  int
		quotaRemain int
		quota       *storage.OfflineQuota
		resolvedMap map[string]string
		snapRefs    []string
	)
	if hasSnap {
		if !snap.Supported {
			supported = false
		}
		if snap.Backend != "" {
			backend = snap.Backend
		}
		syncedAt = snap.SyncedAt
		quotaTotal = snap.QuotaTotal
		quotaRemain = snap.QuotaRemain
		resolvedMap = snap.ResolvedTargetMap
		snapRefs = snap.InboxRefs
		if len(resolvedMap) > 0 {
			for i := range cachedTargets {
				if !cachedTargets[i].Configured {
					continue
				}
				if cid := strings.TrimSpace(resolvedMap[strings.TrimSpace(cachedTargets[i].Ref)]); cid != "" {
					cachedTargets[i].ResolvedRef = cid
				}
			}
		}
		if snap.Quota != nil {
			q := *snap.Quota
			quota = &q
		}
	}

	return offlineListResponse{
		Supported:          supported,
		Configured:         true,
		Backend:            backend,
		Targets:            cachedTargets,
		InboxRefs:          collectConfiguredOfflineInboxRefs(cfg, cachedTargets, resolvedMap, snapRefs),
		HasUnresolvedInbox: hasUnresolved115Inbox(backend, cfg, cachedTargets, resolvedMap),
		Tasks:              mergeOfflineTasks(local.Tasks, snap.Tasks),
		QuotaTotal:         quotaTotal,
		QuotaRemain:        quotaRemain,
		Quota:              quota,
		SyncedAt:           syncedAt,
		FromCache:          true,
	}
}

func (s *Server) persistSyncedOfflineSnapshot(ctx context.Context, fp string, startEpoch uint64, syncedAt int64, resolvedMap map[string]string, resp *offlineListResponse) {
	if resp == nil {
		return
	}
	if resp.Tasks == nil {
		resp.Tasks = []storage.OfflineTask{}
	}

	s.offlineTrackMu.Lock()
	defer s.offlineTrackMu.Unlock()

	local, hasLocal := s.readPersistedOfflineLocalTasksLocked(ctx, fp)
	if hasLocal && len(local.Tasks) > 0 {
		localByKey := make(map[string]storage.OfflineTask, len(local.Tasks))
		for _, lt := range local.Tasks {
			localByKey[localOfflineTaskKey(lt)] = lt
		}
		for i := range resp.Tasks {
			if lt, ok := localByKey[localOfflineTaskKey(resp.Tasks[i])]; ok {
				if strings.TrimSpace(resp.Tasks[i].SavePath) == "" && strings.TrimSpace(lt.SavePath) != "" {
					resp.Tasks[i].SavePath = lt.SavePath
				}
				if strings.TrimSpace(resp.Tasks[i].Name) == "" && strings.TrimSpace(lt.Name) != "" {
					resp.Tasks[i].Name = lt.Name
				}
			}
		}

		if s.currentOfflineEpoch() == startEpoch {
			s.writePersistedOfflineLocalTasksLocked(ctx, persistedOfflineLocalTasks{
				Fingerprint: fp,
				Tasks:       []storage.OfflineTask{},
			})
		} else {
			remoteKeys := make(map[string]struct{}, len(resp.Tasks))
			for _, rt := range resp.Tasks {
				remoteKeys[localOfflineTaskKey(rt)] = struct{}{}
			}
			remaining := make([]storage.OfflineTask, 0, len(local.Tasks))
			for _, lt := range local.Tasks {
				if _, synced := remoteKeys[localOfflineTaskKey(lt)]; synced {
					continue
				}
				remaining = append(remaining, lt)
			}
			s.writePersistedOfflineLocalTasksLocked(ctx, persistedOfflineLocalTasks{
				Fingerprint: fp,
				Tasks:       remaining,
			})
			resp.Tasks = mergeOfflineTasks(remaining, resp.Tasks)
		}
	}

	resp.SyncedAt = syncedAt
	resp.FromCache = false
	var quotaCopy *storage.OfflineQuota
	if resp.Quota != nil {
		q := *resp.Quota
		quotaCopy = &q
	}
	var resolvedCopy map[string]string
	if len(resolvedMap) > 0 {
		resolvedCopy = make(map[string]string, len(resolvedMap))
		for k, v := range resolvedMap {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				resolvedCopy[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
	}
	for _, t := range resp.Targets {
		if strings.TrimSpace(t.Ref) != "" && strings.TrimSpace(t.ResolvedRef) != "" {
			if resolvedCopy == nil {
				resolvedCopy = make(map[string]string)
			}
			resolvedCopy[strings.TrimSpace(t.Ref)] = strings.TrimSpace(t.ResolvedRef)
		}
	}
	s.writePersistedOfflineSnapshotLocked(ctx, persistedOfflineSnapshot{
		Fingerprint:       fp,
		SyncedAt:          syncedAt,
		Backend:           resp.Backend,
		Supported:         resp.Supported,
		Tasks:             append([]storage.OfflineTask(nil), resp.Tasks...),
		InboxRefs:         append([]string(nil), resp.InboxRefs...),
		ResolvedTargetMap: resolvedCopy,
		QuotaTotal:        resp.QuotaTotal,
		QuotaRemain:       resp.QuotaRemain,
		Quota:             quotaCopy,
	})
}

func (s *Server) appendLocalOfflineTasks(ctx context.Context, fp string, incoming []storage.OfflineTask) {
	if s.db == nil || len(incoming) == 0 {
		return
	}
	s.offlineTrackMu.Lock()
	defer s.offlineTrackMu.Unlock()

	local, _ := s.readPersistedOfflineLocalTasksLocked(ctx, fp)
	incomingKeys := make(map[string]struct{}, len(incoming))
	for _, t := range incoming {
		incomingKeys[localOfflineTaskKey(t)] = struct{}{}
	}

	merged := make([]storage.OfflineTask, 0, len(local.Tasks)+len(incoming))
	seen := make(map[string]struct{}, len(local.Tasks)+len(incoming))
	for _, t := range local.Tasks {
		k := localOfflineTaskKey(t)
		if _, inNew := incomingKeys[k]; inNew {
			continue
		}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		merged = append(merged, t)
	}
	for _, t := range incoming {
		k := localOfflineTaskKey(t)
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		merged = append(merged, t)
	}
	if len(merged) > maxOfflineLocalTasks {
		merged = merged[len(merged)-maxOfflineLocalTasks:]
	}
	s.writePersistedOfflineLocalTasksLocked(ctx, persistedOfflineLocalTasks{
		Fingerprint: fp,
		Tasks:       merged,
	})
	s.invalidateOfflineCache()
}

func (s *Server) removeLocalAndSnapshotByHashes(ctx context.Context, fp string, hashes []string) {
	if s.db == nil || len(hashes) == 0 {
		return
	}
	hashSet := make(map[string]struct{}, len(hashes))
	for _, raw := range hashes {
		if h := strings.ToLower(strings.TrimSpace(raw)); h != "" {
			hashSet[h] = struct{}{}
		}
	}
	if len(hashSet) == 0 {
		return
	}

	s.offlineTrackMu.Lock()
	defer s.offlineTrackMu.Unlock()

	if snap, ok := s.readPersistedOfflineSnapshotLocked(ctx, fp); ok && len(snap.Tasks) > 0 {
		filtered := make([]storage.OfflineTask, 0, len(snap.Tasks))
		changed := false
		for _, t := range snap.Tasks {
			if offlineTaskMatchesHashSet(t, hashSet) {
				changed = true
				continue
			}
			filtered = append(filtered, t)
		}
		if changed {
			snap.Tasks = filtered
			s.writePersistedOfflineSnapshotLocked(ctx, snap)
		}
	}

	if local, ok := s.readPersistedOfflineLocalTasksLocked(ctx, fp); ok && len(local.Tasks) > 0 {
		filtered := make([]storage.OfflineTask, 0, len(local.Tasks))
		changed := false
		for _, t := range local.Tasks {
			if offlineTaskMatchesHashSet(t, hashSet) {
				changed = true
				continue
			}
			filtered = append(filtered, t)
		}
		if changed {
			local.Tasks = filtered
			s.writePersistedOfflineLocalTasksLocked(ctx, local)
		}
	}
}

func (s *Server) removeLocalAndSnapshotByScope(ctx context.Context, fp, normScope string) {
	if s.db == nil || normScope == "" {
		return
	}
	s.offlineTrackMu.Lock()
	defer s.offlineTrackMu.Unlock()

	if snap, ok := s.readPersistedOfflineSnapshotLocked(ctx, fp); ok && len(snap.Tasks) > 0 {
		filtered := make([]storage.OfflineTask, 0, len(snap.Tasks))
		changed := false
		for _, t := range snap.Tasks {
			if offlineTaskMatchesScope(t, normScope) {
				changed = true
				continue
			}
			filtered = append(filtered, t)
		}
		if changed {
			snap.Tasks = filtered
			s.writePersistedOfflineSnapshotLocked(ctx, snap)
		}
	}

	if local, ok := s.readPersistedOfflineLocalTasksLocked(ctx, fp); ok && len(local.Tasks) > 0 {
		filtered := make([]storage.OfflineTask, 0, len(local.Tasks))
		changed := false
		for _, t := range local.Tasks {
			if offlineTaskMatchesScope(t, normScope) {
				changed = true
				continue
			}
			filtered = append(filtered, t)
		}
		if changed {
			local.Tasks = filtered
			s.writePersistedOfflineLocalTasksLocked(ctx, local)
		}
	}
}

func (s *Server) markLocalAndSnapshotTaskRunning(ctx context.Context, fp, infoHash, rawURL string, nowUnix int64) {
	if s.db == nil {
		return
	}
	normHash := strings.ToLower(strings.TrimSpace(infoHash))
	normURL := strings.TrimSpace(rawURL)
	if normHash == "" {
		normHash = strings.ToLower(strings.TrimSpace(storage.ExtractMagnetInfoHash(normURL)))
	}
	if normHash == "" && normURL == "" {
		return
	}

	matchesTarget := func(t storage.OfflineTask) bool {
		if normHash != "" {
			if strings.EqualFold(strings.TrimSpace(t.InfoHash), normHash) {
				return true
			}
			if strings.EqualFold(strings.TrimSpace(storage.ExtractMagnetInfoHash(t.URL)), normHash) {
				return true
			}
		}
		if normURL != "" && strings.TrimSpace(t.URL) == normURL {
			return true
		}
		return false
	}

	updateList := func(tasks []storage.OfflineTask) bool {
		changed := false
		for i := range tasks {
			if matchesTarget(tasks[i]) {
				tasks[i].Status = 0
				tasks[i].StatusText = storage.OfflineStatusRunning
				tasks[i].Percent = 0
				tasks[i].UpdateTime = nowUnix
				changed = true
			}
		}
		return changed
	}

	s.offlineTrackMu.Lock()
	defer s.offlineTrackMu.Unlock()

	if snap, ok := s.readPersistedOfflineSnapshotLocked(ctx, fp); ok && len(snap.Tasks) > 0 {
		if updateList(snap.Tasks) {
			s.writePersistedOfflineSnapshotLocked(ctx, snap)
		}
	}
	if local, ok := s.readPersistedOfflineLocalTasksLocked(ctx, fp); ok && len(local.Tasks) > 0 {
		if updateList(local.Tasks) {
			s.writePersistedOfflineLocalTasksLocked(ctx, local)
		}
	}
}
