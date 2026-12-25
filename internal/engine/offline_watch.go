package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

const (
	// KVOfflineTrackedHashes stores newly submitted offline task hashes written by api-gateway.
	KVOfflineTrackedHashes = "offline_tracked_hashes"
	// KVOfflineOrganizedHashes stores offline task hashes that have already triggered auto-organize.
	KVOfflineOrganizedHashes = "offline_organized_hashes"
	// KVOfflineSnapshot stores the latest synced offline task snapshot (shared with api/offline.go).
	KVOfflineSnapshot = "offline_snapshot_v1"
	// KVOfflineLocalTasks stores locally submitted pending offline tasks awaiting cloud sync (shared with api/offline.go).
	KVOfflineLocalTasks = "offline_local_tasks_v1"

	defaultOfflinePollInterval = 120 * time.Second
	maxOrganizedHashesHistory  = 500
)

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

func normalizedOfflineBackend(cfg config.AppConfig) string {
	b := strings.ToLower(strings.TrimSpace(cfg.Backend))
	if b == "" {
		return config.BackendCD2
	}
	return b
}

func storageOfflineFingerprint(cfg config.AppConfig) string {
	h := sha256.New()
	writeField := func(k, v string) {
		_, _ = h.Write([]byte(k))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strings.TrimSpace(v)))
		_, _ = h.Write([]byte{0})
	}
	writeField("backend", normalizedOfflineBackend(cfg))
	writeField("cd2_addr", cfg.Cd2Address)
	writeField("cd2_tok", cfg.Cd2Token)
	writeField("115_ck", cfg.Cookies115)
	writeField("local_root", cfg.LocalRoot)
	return hex.EncodeToString(h.Sum(nil))
}

// OfflineConfigFingerprint computes the offline cache namespace fingerprint shared with internal/api.
func OfflineConfigFingerprint(cfg config.AppConfig) string {
	h := sha256.New()
	_, _ = h.Write([]byte(storageOfflineFingerprint(cfg)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.TrimSpace(cfg.MixedInbox)))
	if cfg.Article.Inbox != "" {
		_, _ = h.Write([]byte("\x00article\x00" + cfg.Article.Inbox))
		for _, rule := range cfg.Article.Rules {
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(strings.TrimSpace(rule.Section)))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(strings.TrimSpace(rule.Category)))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(strings.TrimSpace(rule.Target)))
		}
	}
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

// WithOfflinePollInterval overrides the offline auto-organize polling interval (primarily for deterministic tests).
func WithOfflinePollInterval(d time.Duration) Option {
	return func(e *Engine) {
		if d > 0 {
			e.offlinePollInterval = d
		}
	}
}

func (e *Engine) offlineWatchLoop(ctx context.Context) {
	interval := e.offlinePollInterval
	if interval <= 0 {
		interval = defaultOfflinePollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-e.offlineWake:
			e.maybeTriggerOfflineAutoOrganize(ctx)
		case <-ticker.C:
			e.maybeTriggerOfflineAutoOrganize(ctx)
		}
	}
}

func (e *Engine) maybeTriggerOfflineAutoOrganize(ctx context.Context) {
	if e == nil || e.db == nil || ctx.Err() != nil {
		return
	}
	cfg, err := e.db.LoadConfig(ctx)
	if err != nil || !cfg.Configured() {
		return
	}
	if e.IsRunning() {
		return
	}
	fp := OfflineConfigFingerprint(cfg)
	autoOrg := cfg.Engine.AutoOrganizeOffline
	if autoOrg {
		if !e.hasTrackedOrActiveOfflineTasksWithFP(ctx, fp) {
			return
		}
	} else {
		if !e.hasOfflineActiveSeen() && !e.hasPendingLocalOfflineTasks(ctx, fp) && !e.hasActiveCachedOfflineTasks(ctx, fp) {
			return
		}
	}

	now := e.nowFn()
	e.stateMu.RLock()
	lastErrAt := e.lastOfflineErrAt
	e.stateMu.RUnlock()
	if !lastErrAt.IsZero() && now.Sub(lastErrAt) < 2*time.Minute {
		return
	}

	preLocalKeys := e.readLocalOfflineTaskKeys(ctx, fp)

	client, err := e.storageFactory(cfg)
	if err != nil {
		e.stateMu.Lock()
		e.lastOfflineErrAt = now
		e.stateMu.Unlock()
		return
	}
	defer closeIfCloser(client)

	listRes, supported, err := listOfflineTasksForConfig(ctx, client, cfg)
	if !supported {
		return
	}
	if err != nil {
		e.stateMu.Lock()
		e.lastOfflineErrAt = now
		e.stateMu.Unlock()
		e.logf("WARN", "offline", 0, "轮询离线任务状态失败: %v", err)
		return
	}
	e.stateMu.Lock()
	e.lastOfflineErrAt = time.Time{}
	e.stateMu.Unlock()

	e.persistOfflineWatchSnapshot(ctx, cfg, client, fp, now.Unix(), listRes, preLocalKeys)

	trackedList := e.readKVHashList(ctx, KVOfflineTrackedHashes)
	organizedList := e.readKVHashList(ctx, KVOfflineOrganizedHashes)

	trackedSet := make(map[string]struct{}, len(trackedList))
	for _, h := range trackedList {
		trackedSet[h] = struct{}{}
	}
	organizedSet := make(map[string]struct{}, len(organizedList))
	for _, h := range organizedList {
		organizedSet[h] = struct{}{}
	}

	e.offlineMu.Lock()
	if e.offlineActiveSeen == nil {
		e.offlineActiveSeen = make(map[string]struct{})
	}
	var readyHashes []string
	var readyTrackedAliases []string
	readySet := make(map[string]struct{})
	seenInListing := make(map[string]struct{}, len(listRes.Tasks))

	for _, task := range listRes.Tasks {
		hash := canonicalOfflineTaskHash(task)
		if hash == "" {
			continue
		}
		urlKey := offlineTaskURLKey(task)
		seenInListing[hash] = struct{}{}
		if isOfflineTaskActive(task) {
			if _, alreadyOrg := organizedSet[hash]; !alreadyOrg {
				e.offlineActiveSeen[hash] = struct{}{}
			}
			continue
		}
		if isOfflineTaskDone(task) {
			if _, alreadyOrg := organizedSet[hash]; alreadyOrg {
				delete(e.offlineActiveSeen, hash)
				continue
			}
			_, wasTrackedByHash := trackedSet[hash]
			wasTrackedByURL := false
			if urlKey != "" {
				_, wasTrackedByURL = trackedSet[urlKey]
			}
			wasTracked := wasTrackedByHash || wasTrackedByURL
			_, wasActive := e.offlineActiveSeen[hash]
			if wasTracked || wasActive {
				if _, dup := readySet[hash]; !dup {
					readySet[hash] = struct{}{}
					readyHashes = append(readyHashes, hash)
				}
				if wasTrackedByURL && urlKey != hash {
					readyTrackedAliases = append(readyTrackedAliases, urlKey)
				}
			}
			if !autoOrg {
				delete(e.offlineActiveSeen, hash)
			}
			continue
		}
		delete(e.offlineActiveSeen, hash)
	}
	for prev := range e.offlineActiveSeen {
		if _, ok := seenInListing[prev]; !ok {
			delete(e.offlineActiveSeen, prev)
		}
	}
	e.offlineMu.Unlock()

	if !autoOrg || len(readyHashes) == 0 {
		return
	}

	runID, startErr := e.StartRun(nil, "offline_auto")
	if startErr != nil {
		return
	}

	e.offlineMu.Lock()
	for _, h := range readyHashes {
		delete(e.offlineActiveSeen, h)
	}
	e.offlineMu.Unlock()

	e.markOfflineHashesOrganized(ctx, readyHashes, readyTrackedAliases...)
	e.logf("INFO", "offline", runID, "检测到 %d 个离线下载任务完成，已自动触发整理任务", len(readyHashes))
}

func (e *Engine) hasOfflineActiveSeen() bool {
	if e == nil {
		return false
	}
	e.offlineMu.Lock()
	hasActive := len(e.offlineActiveSeen) > 0
	e.offlineMu.Unlock()
	return hasActive
}

func (e *Engine) hasPendingLocalOfflineTasks(ctx context.Context, fp string) bool {
	if e == nil || e.db == nil {
		return false
	}
	raw, found, err := e.db.GetKV(ctx, KVOfflineLocalTasks)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return false
	}
	var local persistedOfflineLocalTasks
	if err := json.Unmarshal([]byte(raw), &local); err != nil {
		return false
	}
	if fp != "" && local.Fingerprint != fp {
		return false
	}
	return len(local.Tasks) > 0
}

func (e *Engine) hasActiveCachedOfflineTasks(ctx context.Context, fp string) bool {
	if e == nil || e.db == nil {
		return false
	}
	raw, found, err := e.db.GetKV(ctx, KVOfflineSnapshot)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return false
	}
	var snap persistedOfflineSnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return false
	}
	if fp != "" && snap.Fingerprint != fp {
		return false
	}
	for _, t := range snap.Tasks {
		if isOfflineTaskActive(t) {
			return true
		}
	}
	return false
}

func offlineTaskURLKey(task storage.OfflineTask) string {
	if u := strings.ToLower(strings.TrimSpace(task.URL)); u != "" {
		return "url:" + u
	}
	return ""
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

func (e *Engine) readLocalOfflineTaskKeys(ctx context.Context, fp string) map[string]struct{} {
	if e == nil || e.db == nil {
		return nil
	}
	raw, found, err := e.db.GetKV(ctx, KVOfflineLocalTasks)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return nil
	}
	var local persistedOfflineLocalTasks
	if err := json.Unmarshal([]byte(raw), &local); err != nil || local.Fingerprint != fp || len(local.Tasks) == 0 {
		return nil
	}
	keys := make(map[string]struct{}, len(local.Tasks))
	for _, t := range local.Tasks {
		keys[localOfflineTaskKey(t)] = struct{}{}
	}
	return keys
}

func (e *Engine) persistOfflineWatchSnapshot(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	fp string,
	syncedAt int64,
	listRes storage.OfflineListResult,
	preLocalKeys map[string]struct{},
) {
	if e == nil || e.db == nil {
		return
	}
	bgCtx := context.Background()

	tasks := append([]storage.OfflineTask(nil), listRes.Tasks...)
	if tasks == nil {
		tasks = []storage.OfflineTask{}
	}

	// Preserve existing snapshot metadata (InboxRefs / ResolvedTargetMap) for the same fingerprint.
	var prevSnap persistedOfflineSnapshot
	if raw, found, err := e.db.GetKV(ctx, KVOfflineSnapshot); err == nil && found && strings.TrimSpace(raw) != "" {
		var parsed persistedOfflineSnapshot
		if json.Unmarshal([]byte(raw), &parsed) == nil && parsed.Fingerprint == fp {
			prevSnap = parsed
		}
	}

	// Reconcile and prune local tasks submitted before this cloud poll.
	if raw, found, err := e.db.GetKV(ctx, KVOfflineLocalTasks); err == nil && found && strings.TrimSpace(raw) != "" {
		var local persistedOfflineLocalTasks
		if json.Unmarshal([]byte(raw), &local) == nil && local.Fingerprint == fp && len(local.Tasks) > 0 {
			localByKey := make(map[string]storage.OfflineTask, len(local.Tasks))
			localByURL := make(map[string]storage.OfflineTask, len(local.Tasks))
			localByName := make(map[string]storage.OfflineTask, len(local.Tasks))
			for _, lt := range local.Tasks {
				localByKey[localOfflineTaskKey(lt)] = lt
				if u := strings.ToLower(strings.TrimSpace(lt.URL)); u != "" {
					localByURL[u] = lt
				}
				if n := strings.ToLower(strings.TrimSpace(lt.Name)); n != "" {
					localByName[n] = lt
				}
			}
			remoteKeys := make(map[string]struct{}, len(tasks))
			remoteURLs := make(map[string]struct{}, len(tasks))
			remoteNames := make(map[string]struct{}, len(tasks))
			for i := range tasks {
				rt := &tasks[i]
				k := localOfflineTaskKey(*rt)
				remoteKeys[k] = struct{}{}
				u := strings.ToLower(strings.TrimSpace(rt.URL))
				if u != "" {
					remoteURLs[u] = struct{}{}
				}
				n := strings.ToLower(strings.TrimSpace(rt.Name))
				if n != "" {
					remoteNames[n] = struct{}{}
				}
				lt, matched := localByKey[k]
				if !matched && u != "" {
					lt, matched = localByURL[u]
				}
				if !matched && n != "" {
					lt, matched = localByName[n]
				}
				if matched {
					if strings.TrimSpace(rt.SavePath) == "" && strings.TrimSpace(lt.SavePath) != "" {
						rt.SavePath = lt.SavePath
					}
					if strings.TrimSpace(rt.Name) == "" && strings.TrimSpace(lt.Name) != "" {
						rt.Name = lt.Name
					}
				}
			}

			remaining := make([]storage.OfflineTask, 0, len(local.Tasks))
			for _, lt := range local.Tasks {
				k := localOfflineTaskKey(lt)
				if _, existedBefore := preLocalKeys[k]; existedBefore {
					continue
				}
				if _, synced := remoteKeys[k]; synced {
					continue
				}
				if u := strings.ToLower(strings.TrimSpace(lt.URL)); u != "" {
					if _, synced := remoteURLs[u]; synced {
						continue
					}
				}
				if n := strings.ToLower(strings.TrimSpace(lt.Name)); n != "" {
					if _, synced := remoteNames[n]; synced {
						continue
					}
				}
				remaining = append(remaining, lt)
			}
			if encoded, err := json.Marshal(persistedOfflineLocalTasks{
				Fingerprint: fp,
				Tasks:       remaining,
			}); err == nil {
				_ = e.db.SetKV(bgCtx, KVOfflineLocalTasks, string(encoded))
			}
		}
	}

	backend := strings.TrimSpace(listRes.Backend)
	if backend == "" && client != nil {
		backend = strings.TrimSpace(client.BackendName())
	}
	if backend == "" {
		backend = normalizedOfflineBackend(cfg)
	}

	var quotaCopy *storage.OfflineQuota
	if listRes.Quota != nil {
		q := *listRes.Quota
		quotaCopy = &q
	} else if listRes.QuotaTotal > 0 || listRes.QuotaRemain > 0 {
		used := listRes.QuotaTotal - listRes.QuotaRemain
		if used < 0 {
			used = 0
		}
		quotaCopy = &storage.OfflineQuota{
			Total: listRes.QuotaTotal,
			Used:  used,
			Left:  listRes.QuotaRemain,
		}
	}

	snap := persistedOfflineSnapshot{
		Fingerprint:       fp,
		SyncedAt:          syncedAt,
		Backend:           backend,
		Supported:         true,
		Tasks:             tasks,
		InboxRefs:         prevSnap.InboxRefs,
		ResolvedTargetMap: prevSnap.ResolvedTargetMap,
		QuotaTotal:        listRes.QuotaTotal,
		QuotaRemain:       listRes.QuotaRemain,
		Quota:             quotaCopy,
	}
	if encoded, err := json.Marshal(snap); err == nil {
		_ = e.db.SetKV(bgCtx, KVOfflineSnapshot, string(encoded))
	}
}

func (e *Engine) hasTrackedOrActiveOfflineTasks(ctx context.Context) bool {
	if e == nil {
		return false
	}
	fp := ""
	if e.db != nil {
		if cfg, err := e.db.LoadConfig(ctx); err == nil {
			fp = OfflineConfigFingerprint(cfg)
		}
	}
	return e.hasTrackedOrActiveOfflineTasksWithFP(ctx, fp)
}

func (e *Engine) hasTrackedOrActiveOfflineTasksWithFP(ctx context.Context, fp string) bool {
	if e == nil {
		return false
	}
	if e.hasOfflineActiveSeen() {
		return true
	}
	if e.hasPendingLocalOfflineTasks(ctx, fp) {
		return true
	}
	tracked := e.readKVHashList(ctx, KVOfflineTrackedHashes)
	if len(tracked) == 0 {
		return false
	}
	organized := e.readKVHashList(ctx, KVOfflineOrganizedHashes)
	if len(organized) == 0 {
		return true
	}
	orgSet := make(map[string]struct{}, len(organized))
	for _, h := range organized {
		orgSet[h] = struct{}{}
	}
	for _, h := range tracked {
		if _, done := orgSet[h]; !done {
			return true
		}
	}
	return false
}

func (e *Engine) markOfflineHashesOrganized(ctx context.Context, hashes []string, extraPruneTracked ...string) {
	if e.db == nil || len(hashes) == 0 {
		return
	}
	organized := e.readKVHashList(ctx, KVOfflineOrganizedHashes)
	orgSet := make(map[string]struct{}, len(organized)+len(hashes))
	for _, h := range organized {
		orgSet[h] = struct{}{}
	}
	doneNow := make(map[string]struct{}, len(hashes)+len(extraPruneTracked))
	for _, h := range hashes {
		norm := strings.ToLower(strings.TrimSpace(h))
		if norm == "" {
			continue
		}
		doneNow[norm] = struct{}{}
		if _, exists := orgSet[norm]; !exists {
			orgSet[norm] = struct{}{}
			organized = append(organized, norm)
		}
	}
	for _, alias := range extraPruneTracked {
		if norm := strings.ToLower(strings.TrimSpace(alias)); norm != "" {
			doneNow[norm] = struct{}{}
		}
	}
	if len(organized) > maxOrganizedHashesHistory {
		organized = organized[len(organized)-maxOrganizedHashesHistory:]
	}
	if b, err := json.Marshal(organized); err == nil {
		_ = e.db.SetKV(context.Background(), KVOfflineOrganizedHashes, string(b))
	}

	// Best-effort prune completed hashes from offline_tracked_hashes while keeping still-active hashes intact.
	tracked := e.readKVHashList(ctx, KVOfflineTrackedHashes)
	if len(tracked) > 0 {
		remaining := make([]string, 0, len(tracked))
		changed := false
		for _, h := range tracked {
			if _, done := doneNow[h]; done {
				changed = true
				continue
			}
			remaining = append(remaining, h)
		}
		if changed {
			if b, err := json.Marshal(remaining); err == nil {
				_ = e.db.SetKV(context.Background(), KVOfflineTrackedHashes, string(b))
			}
		}
	}
}

func (e *Engine) readKVHashList(ctx context.Context, key string) []string {
	if e.db == nil {
		return nil
	}
	raw, found, err := e.db.GetKV(ctx, key)
	if err != nil || !found {
		return nil
	}
	return parseKVHashList(raw)
}

func parseKVHashList(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	addUnique := func(dst []string, seen map[string]struct{}, items []string) []string {
		for _, item := range items {
			norm := strings.ToLower(strings.TrimSpace(item))
			if norm == "" {
				continue
			}
			if _, dup := seen[norm]; dup {
				continue
			}
			seen[norm] = struct{}{}
			dst = append(dst, norm)
		}
		return dst
	}

	seen := make(map[string]struct{})
	var arr []string
	if err := json.Unmarshal([]byte(trimmed), &arr); err == nil {
		return addUnique(nil, seen, arr)
	}

	var wrapped struct {
		Hashes []string `json:"hashes"`
		Items  []string `json:"items"`
	}
	if err := json.Unmarshal([]byte(trimmed), &wrapped); err == nil && (len(wrapped.Hashes) > 0 || len(wrapped.Items) > 0) {
		out := addUnique(nil, seen, wrapped.Hashes)
		return addUnique(out, seen, wrapped.Items)
	}

	var objMap map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &objMap); err == nil && len(objMap) > 0 {
		if _, hasHashesKey := objMap["hashes"]; hasHashesKey && len(objMap) == 1 {
			return nil
		}
		keys := make([]string, 0, len(objMap))
		for k := range objMap {
			if k == "hashes" || k == "items" {
				continue
			}
			keys = append(keys, k)
		}
		return addUnique(nil, seen, keys)
	}

	return nil
}

func offlineInboxPaths(cfg config.AppConfig) []string {
	var paths []string
	for _, r := range configuredInboxRoutes(cfg, "all") {
		if ref := strings.TrimSpace(r.ref); ref != "" {
			paths = append(paths, ref)
		}
	}
	return paths
}

func listOfflineTasksForConfig(ctx context.Context, client storage.Client, cfg config.AppConfig) (storage.OfflineListResult, bool, error) {
	oc, ok := client.(storage.OfflineClient)
	if !ok || oc == nil {
		return storage.OfflineListResult{}, false, nil
	}
	if pl, ok := client.(storage.OfflinePathLister); ok && pl != nil {
		var paths []string
		if cfg.Article.Inbox != "" {
			paths = append(paths, cfg.Article.Inbox)
		}
		paths = append(paths, offlineInboxPaths(cfg)...)
		res, err := pl.ListOfflineTasksInPaths(ctx, paths)
		return res, true, err
	}
	res, err := oc.ListOfflineTasks(ctx)
	return res, true, err
}

func canonicalOfflineTaskHash(task storage.OfflineTask) string {
	if h := strings.ToLower(strings.TrimSpace(task.InfoHash)); h != "" {
		return h
	}
	if h := strings.ToLower(strings.TrimSpace(storage.ExtractMagnetInfoHash(task.URL))); h != "" {
		return h
	}
	if u := strings.ToLower(strings.TrimSpace(task.URL)); u != "" {
		return "url:" + u
	}
	return ""
}

func isOfflineTaskDone(task storage.OfflineTask) bool {
	st := strings.ToLower(strings.TrimSpace(task.StatusText))
	switch st {
	case storage.OfflineStatusDone, "completed", "complete", "finished", "success":
		return true
	case storage.OfflineStatusFailed, "error", storage.OfflineStatusRunning, "pending", "downloading", "queued":
		return false
	}
	return task.Status == 2
}

func isOfflineTaskActive(task storage.OfflineTask) bool {
	if isOfflineTaskDone(task) {
		return false
	}
	st := strings.ToLower(strings.TrimSpace(task.StatusText))
	switch st {
	case storage.OfflineStatusFailed, "error", "cancelled", "canceled":
		return false
	case storage.OfflineStatusRunning, "pending", "downloading", "queued", "waiting":
		return true
	}
	return task.Status == 0 || task.Status == 1
}

type offlineTaskSnapshot struct {
	partial bool
	active  []storage.OfflineTask
	done    []storage.OfflineTask
	other   []storage.OfflineTask
}

func loadOfflineTaskSnapshot(ctx context.Context, client storage.Client, cfg config.AppConfig) (offlineTaskSnapshot, error) {
	return loadOfflineTaskSnapshotForBatch(ctx, client, cfg, cfg.Article.Inbox != "")
}

func loadOfflineTaskSnapshotForBatch(ctx context.Context, client storage.Client, cfg config.AppConfig, hasArticle bool) (offlineTaskSnapshot, error) {
	var snap offlineTaskSnapshot
	var listRes storage.OfflineListResult
	var err error
	if lister, ok := client.(storage.OfflineSnapshotLister); hasArticle && ok {
		listRes, err = lister.ListOfflineSnapshot(ctx, cfg.Article.Inbox, offlineInboxPaths(cfg))
	} else {
		listRes, _, err = listOfflineTasksForConfig(ctx, client, cfg)
	}
	if err != nil {
		return snap, err
	}
	snap.partial = listRes.SnapshotPartial
	for _, task := range listRes.Tasks {
		if isOfflineTaskActive(task) {
			snap.active = append(snap.active, task)
		} else if isOfflineTaskDone(task) {
			snap.done = append(snap.done, task)
		} else {
			snap.other = append(snap.other, task)
		}
	}
	return snap, nil
}

func (s offlineTaskSnapshot) skipReason(backend string, item inboxWorkItem) string {
	for _, t := range s.active {
		if offlineTaskMatchesWorkItem(backend, t, item) {
			return fmt.Sprintf("离线下载进行中 (%.0f%%)，跳过未完成条目", t.Percent)
		}
	}
	if item.article != nil {
		for _, t := range s.other {
			if offlineTaskMatchesWorkItem(backend, t, item) {
				return "Article 离线任务失败、取消或状态未知，保留原处"
			}
		}
		if s.partial && !s.matchesDoneTask(backend, item) {
			return "Article 离线任务列表超出本轮查询范围，尚未核实下载完成，保留原处"
		}
	}
	return ""
}

func (s offlineTaskSnapshot) matchesDoneTask(backend string, item inboxWorkItem) bool {
	for _, t := range s.done {
		if offlineTaskMatchesWorkItem(backend, t, item) {
			return true
		}
	}
	return false
}

func offlineTaskMatchesWorkItem(backend string, task storage.OfflineTask, item inboxWorkItem) bool {
	isCD2 := isPathBasedBackend(backend)
	entryID := normalizeSourceID(backend, item.entry.ID)
	entryName := strings.TrimSpace(item.entry.Name)

	if fid := normalizeSourceID(backend, task.FileID); fid != "" && entryID != "" && fid == entryID {
		return true
	}

	taskName := strings.TrimSpace(task.Name)
	savePath := normalizeDisplaySlash(task.SavePath)
	normEntryPath := normalizeDisplaySlash(item.entry.ID)
	normInboxRef := normalizeDisplaySlash(item.inboxRef)
	normInboxID := normalizeDisplaySlash(item.inboxID)

	if savePath != "" {
		if isCD2 && normEntryPath != "" {
			if strings.EqualFold(savePath, normEntryPath) {
				return true
			}
			if taskName != "" && strings.EqualFold(normalizeDisplaySlash(joinDisplayPath(savePath, taskName)), normEntryPath) {
				return true
			}
		}
		if taskName != "" && strings.EqualFold(taskName, entryName) {
			if strings.EqualFold(savePath, normInboxRef) || strings.EqualFold(savePath, normInboxID) {
				return true
			}
			if isCD2 && normEntryPath != "" {
				prefix := strings.TrimRight(strings.ToLower(savePath), "/") + "/"
				if strings.HasPrefix(strings.ToLower(normEntryPath), prefix) {
					return true
				}
			}
		}
		// SavePath explicitly targets another folder that does not match this inbox item.
		return false
	}

	if taskName == "" || entryName == "" || !strings.EqualFold(taskName, entryName) {
		return false
	}

	dirID := strings.TrimSpace(firstNonEmpty(task.DirID, task.ParentID))
	if dirID == "" || dirID == "0" {
		return true
	}
	return dirID == strings.TrimSpace(item.inboxID) || normalizeDisplaySlash(dirID) == normInboxRef
}
