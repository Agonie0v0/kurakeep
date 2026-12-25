package engine

import (
	"context"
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

	defaultOfflinePollInterval = 120 * time.Second
	maxOrganizedHashesHistory  = 500
)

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
	if err != nil || !cfg.Engine.AutoOrganizeOffline || !cfg.Configured() {
		return
	}
	if e.IsRunning() {
		return
	}
	if !e.hasTrackedOrActiveOfflineTasks(ctx) {
		return
	}

	now := e.nowFn()
	e.stateMu.RLock()
	lastErrAt := e.lastOfflineErrAt
	e.stateMu.RUnlock()
	if !lastErrAt.IsZero() && now.Sub(lastErrAt) < 2*time.Minute {
		return
	}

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
	readySet := make(map[string]struct{})
	seenInListing := make(map[string]struct{}, len(listRes.Tasks))

	for _, task := range listRes.Tasks {
		hash := canonicalOfflineTaskHash(task)
		if hash == "" {
			continue
		}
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
			_, wasTracked := trackedSet[hash]
			_, wasActive := e.offlineActiveSeen[hash]
			if wasTracked || wasActive {
				if _, dup := readySet[hash]; !dup {
					readySet[hash] = struct{}{}
					readyHashes = append(readyHashes, hash)
				}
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

	if len(readyHashes) == 0 {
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

	e.markOfflineHashesOrganized(ctx, readyHashes)
	e.logf("INFO", "offline", runID, "检测到 %d 个离线下载任务完成，已自动触发整理任务", len(readyHashes))
}

func (e *Engine) hasTrackedOrActiveOfflineTasks(ctx context.Context) bool {
	if e == nil {
		return false
	}
	e.offlineMu.Lock()
	hasActive := len(e.offlineActiveSeen) > 0
	e.offlineMu.Unlock()
	if hasActive {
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

func (e *Engine) markOfflineHashesOrganized(ctx context.Context, hashes []string) {
	if e.db == nil || len(hashes) == 0 {
		return
	}
	organized := e.readKVHashList(ctx, KVOfflineOrganizedHashes)
	orgSet := make(map[string]struct{}, len(organized)+len(hashes))
	for _, h := range organized {
		orgSet[h] = struct{}{}
	}
	doneNow := make(map[string]struct{}, len(hashes))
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
