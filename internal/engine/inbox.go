package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/ai"
	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// InboxInfo describes one configured inbox directory and any per-inbox listing error.
type InboxInfo struct {
	Route string `json:"route"`
	Ref   string `json:"ref"`
	ID    string `json:"id"`
	Count int    `json:"count"`
	Error string `json:"error"`
}

// InboxEntry describes one top-level entry in an inbox directory with local guesses and review state.
type InboxEntry struct {
	SourceKey       string         `json:"source_key"`
	SourceID        string         `json:"source_id"`
	SourceName      string         `json:"source_name"`
	InboxRef        string         `json:"inbox_ref"`
	InboxID         string         `json:"inbox_id"`
	RouteHint       string         `json:"route_hint"`
	IsDir           bool           `json:"is_dir"`
	Size            int64          `json:"size"`
	Mtime           int64          `json:"mtime"`
	Settling        bool           `json:"settling"`
	GuessType       string         `json:"guess_type"`
	GuessNumber     string         `json:"guess_number"`
	GuessSuffix     string         `json:"guess_suffix"`
	GuessCleanTitle string         `json:"guess_clean_title"`
	ReviewID        int64          `json:"review_id"`
	ReviewStatus    string         `json:"review_status"`
	Review          *db.ReviewItem `json:"review"`
}

// InboxResponse is returned by ListInboxEntries and GET /api/inbox.
type InboxResponse struct {
	Backend     string       `json:"backend"`
	Configured  bool         `json:"configured"`
	Cached      bool         `json:"cached"`
	RefreshedAt int64        `json:"refreshed_at"`
	Inboxes     []InboxInfo  `json:"inboxes"`
	Items       []InboxEntry `json:"items"`
}

// InboxListOptions controls inbox cache read/refresh behavior.
type InboxListOptions struct {
	CacheOnly    bool
	PreferCache  bool
	ForceRefresh bool
}

type inboxCacheEntry struct {
	backend     string
	refreshedAt int64
	inboxes     []InboxInfo
	items       []InboxEntry
}

const maxInboxChildrenCacheEntries = 256

type inboxChildrenCacheEntry struct {
	ref   string
	items []InboxChildItem
	seq   uint64
}

// InboxChildItem describes one immediate child inside an inbox folder.
type InboxChildItem struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	IsDir bool   `json:"is_dir"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
	Kind  string `json:"kind"`
}

// InboxChildrenResponse is returned by ListInboxChildren and GET /api/inbox/children.
type InboxChildrenResponse struct {
	Ref    string           `json:"ref"`
	Cached bool             `json:"cached"`
	Items  []InboxChildItem `json:"items"`
}

// InboxTargetItem identifies a user-selected inbox entry for prepare, organize, or dismiss operations.
type InboxTargetItem struct {
	articleParent         string
	SourceID              string `json:"source_id"`
	PlanID                int64  `json:"plan_id,omitempty"`
	RequirePreviewVersion bool   `json:"-"`
	SourceName            string `json:"source_name"`
	InboxRef              string `json:"inbox_ref"`
	RouteHint             string `json:"route_hint"`
	ForceRoute            bool   `json:"force_route,omitempty"`
	TargetDir             string `json:"target_dir,omitempty"`
	TargetDirMode         string `json:"target_dir_mode,omitempty"`
	IsDir                 bool   `json:"is_dir"`
	Size                  int64  `json:"size"`
	Mtime                 int64  `json:"mtime"`
}

// InboxPrepareResult summarizes selective preparation into review_queue.
type InboxPrepareResult struct {
	OK       bool            `json:"ok"`
	Prepared int             `json:"prepared"`
	Failed   int             `json:"failed"`
	Items    []db.ReviewItem `json:"items"`
	Errors   []string        `json:"errors"`
}

// InboxOrganizeResult summarizes selective organization execution.
type InboxOrganizeResult struct {
	OK                bool             `json:"ok"`
	PlanIDs           map[string]int64 `json:"plan_ids,omitempty"`
	Approved          int              `json:"approved"`
	ApprovedSourceIDs []string         `json:"approved_source_ids,omitempty"`
	Failed            int              `json:"failed"`
	Records           []db.HistoryItem `json:"records"`
	Errors            []string         `json:"errors"`
}

type inboxRouteSpec struct {
	ref       string
	routeHint string
	id        string
	article   *articleSource
}

func inboxCacheSignature(cfg config.AppConfig) string {
	type catSig struct {
		ID         string                   `json:"id"`
		InboxDir   string                   `json:"inbox_dir"`
		LibraryDir string                   `json:"library_dir"`
		Pipeline   string                   `json:"pipeline"`
		Scraper    string                   `json:"scraper"`
		MatchRules config.CategoryMatchRule `json:"match_rules"`
	}
	enabled := cfg.EnabledCategories()
	cats := make([]catSig, 0, len(enabled))
	for _, c := range enabled {
		cats = append(cats, catSig{
			ID:         c.ID,
			InboxDir:   strings.TrimSpace(c.InboxDir),
			LibraryDir: strings.TrimSpace(c.LibraryDir),
			Pipeline:   strings.TrimSpace(c.Pipeline),
			Scraper:    strings.TrimSpace(c.Scraper),
			MatchRules: c.MatchRules,
		})
	}
	snap := struct {
		Backend                 string               `json:"backend"`
		Cd2Address              string               `json:"cd2_address"`
		Cd2Token                string               `json:"cd2_token"`
		Cookies115              string               `json:"cookies_115"`
		LocalRoot               string               `json:"local_root"`
		MixedInbox              string               `json:"mixed_inbox"`
		ArticleInbox            string               `json:"article_inbox"`
		ArticleRules            []config.ArticleRule `json:"article_rules,omitempty"`
		Categories              []catSig             `json:"categories,omitempty"`
		Words                   config.WordsConfig   `json:"words"`
		JavMaxTitleLen          int                  `json:"jav_max_title_len"`
		JavKeepChineseSuffix    bool                 `json:"jav_keep_chinese_suffix"`
		JavKeepUncensoredSuffix bool                 `json:"jav_keep_uncensored_suffix"`
		JavKeepResolutionSuffix bool                 `json:"jav_keep_resolution_suffix"`
		JavCustomSuffixTokens   []string             `json:"jav_custom_suffix_tokens,omitempty"`
		EngineMinVideoMB        int                  `json:"engine_min_video_mb"`
	}{
		Backend:                 strings.TrimSpace(cfg.Backend),
		Cd2Address:              strings.TrimSpace(cfg.Cd2Address),
		Cd2Token:                strings.TrimSpace(cfg.Cd2Token),
		Cookies115:              strings.TrimSpace(cfg.Cookies115),
		LocalRoot:               strings.TrimSpace(cfg.LocalRoot),
		MixedInbox:              strings.TrimSpace(cfg.MixedInbox),
		ArticleInbox:            strings.TrimSpace(cfg.Article.Inbox),
		ArticleRules:            cfg.Article.Rules,
		Categories:              cats,
		Words:                   cfg.Words,
		JavMaxTitleLen:          cfg.Jav.MaxTitleLen,
		JavKeepChineseSuffix:    cfg.Jav.KeepChineseSuffix,
		JavKeepUncensoredSuffix: cfg.Jav.KeepUncensoredSuffix,
		JavKeepResolutionSuffix: cfg.Jav.KeepResolutionSuffix,
		JavCustomSuffixTokens:   cfg.Jav.CustomSuffixTokens,
		EngineMinVideoMB:        cfg.Engine.MinVideoMB,
	}
	raw, _ := json.Marshal(snap)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// InvalidateInboxCache clears all cached inbox listings and children snapshots and bumps
// the mutation sequence so in-flight scans cannot write back stale snapshots.
func (e *Engine) InvalidateInboxCache() {
	if e == nil {
		return
	}
	e.inboxCacheMu.Lock()
	e.inboxMutationSeq++
	e.inboxCache = make(map[string]*inboxCacheEntry)
	e.inboxChildrenCache = make(map[string]*inboxChildrenCacheEntry)
	e.inboxCacheMu.Unlock()
}

func (e *Engine) currentInboxMutationSeq() uint64 {
	if e == nil {
		return 0
	}
	e.inboxCacheMu.RLock()
	seq := e.inboxMutationSeq
	e.inboxCacheMu.RUnlock()
	return seq
}

func (e *Engine) putInboxChildrenCacheLocked(key string, entry *inboxChildrenCacheEntry) {
	if e.inboxChildrenCache == nil {
		e.inboxChildrenCache = make(map[string]*inboxChildrenCacheEntry)
	}
	if _, exists := e.inboxChildrenCache[key]; !exists {
		for len(e.inboxChildrenCache) >= maxInboxChildrenCacheEntries {
			var oldestKey string
			var oldestSeq uint64
			first := true
			for k, v := range e.inboxChildrenCache {
				var s uint64
				if v != nil {
					s = v.seq
				}
				if first || s < oldestSeq {
					first = false
					oldestKey = k
					oldestSeq = s
				}
			}
			if first {
				break
			}
			delete(e.inboxChildrenCache, oldestKey)
		}
	}
	e.inboxChildrenCache[key] = entry
}

func (e *Engine) ensureInboxCacheSigLocked(sig string) {
	if e.inboxCacheSig != sig {
		e.inboxCacheSig = sig
		e.inboxCache = make(map[string]*inboxCacheEntry)
		e.inboxChildrenCache = make(map[string]*inboxChildrenCacheEntry)
		return
	}
	if e.inboxCache == nil {
		e.inboxCache = make(map[string]*inboxCacheEntry)
	}
	if e.inboxChildrenCache == nil {
		e.inboxChildrenCache = make(map[string]*inboxChildrenCacheEntry)
	}
}

func (e *Engine) readInboxCache(sig, cacheKey string) (*inboxCacheEntry, bool) {
	e.inboxCacheMu.RLock()
	defer e.inboxCacheMu.RUnlock()
	if e.inboxCacheSig != sig || len(e.inboxCache) == 0 {
		return nil, false
	}
	if ent, ok := e.inboxCache[cacheKey]; ok && ent != nil {
		return &inboxCacheEntry{
			backend:     ent.backend,
			refreshedAt: ent.refreshedAt,
			inboxes:     slices.Clone(ent.inboxes),
			items:       slices.Clone(ent.items),
		}, true
	}
	if cacheKey != "all" {
		if allEnt, ok := e.inboxCache["all"]; ok && allEnt != nil {
			filteredInboxes := make([]InboxInfo, 0, len(allEnt.inboxes))
			for _, box := range allEnt.inboxes {
				if strings.EqualFold(strings.TrimSpace(box.Route), cacheKey) {
					filteredInboxes = append(filteredInboxes, box)
				}
			}
			filteredItems := make([]InboxEntry, 0, len(allEnt.items))
			for _, it := range allEnt.items {
				if strings.EqualFold(strings.TrimSpace(it.RouteHint), cacheKey) {
					filteredItems = append(filteredItems, it)
				}
			}
			return &inboxCacheEntry{
				backend:     allEnt.backend,
				refreshedAt: allEnt.refreshedAt,
				inboxes:     filteredInboxes,
				items:       filteredItems,
			}, true
		}
	}
	return nil, false
}

func (e *Engine) writeInboxCache(sig, cacheKey string, expectedSeq uint64, backend string, refreshedAt int64, inboxes []InboxInfo, items []InboxEntry, clearChildren bool) {
	cleanItems := make([]InboxEntry, len(items))
	for i, it := range items {
		it.ReviewID = 0
		it.ReviewStatus = ""
		it.Review = nil
		cleanItems[i] = it
	}
	e.inboxCacheMu.Lock()
	defer e.inboxCacheMu.Unlock()
	if e.inboxMutationSeq != expectedSeq {
		return
	}
	e.ensureInboxCacheSigLocked(sig)
	if clearChildren {
		e.inboxChildrenCache = make(map[string]*inboxChildrenCacheEntry)
	}
	if cacheKey == "all" {
		e.inboxCache = make(map[string]*inboxCacheEntry)
	} else if clearChildren {
		delete(e.inboxCache, "all")
	}
	e.inboxCache[cacheKey] = &inboxCacheEntry{
		backend:     backend,
		refreshedAt: refreshedAt,
		inboxes:     slices.Clone(inboxes),
		items:       cleanItems,
	}
}

func (e *Engine) pruneInboxCache(cfg config.AppConfig, sourceIDs ...string) {
	if e == nil || len(sourceIDs) == 0 {
		return
	}
	backend := effectiveBackendName(cfg, nil)
	idSet := make(map[string]struct{}, len(sourceIDs)*2)
	for _, raw := range sourceIDs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		idSet[trimmed] = struct{}{}
		if norm := normalizeSourceID(backend, trimmed); norm != "" {
			idSet[norm] = struct{}{}
		}
	}
	if len(idSet) == 0 {
		return
	}
	e.inboxCacheMu.Lock()
	defer e.inboxCacheMu.Unlock()
	e.inboxMutationSeq++
	for _, ent := range e.inboxCache {
		if ent == nil || len(ent.items) == 0 {
			continue
		}
		removedByInbox := make(map[string]int)
		kept := make([]InboxEntry, 0, len(ent.items))
		for _, it := range ent.items {
			if _, hit := idSet[it.SourceID]; hit {
				key := it.InboxID
				if key == "" {
					key = it.InboxRef
				}
				removedByInbox[key]++
				continue
			}
			kept = append(kept, it)
		}
		if len(removedByInbox) > 0 {
			ent.items = kept
			for i := range ent.inboxes {
				key := ent.inboxes[i].ID
				if key == "" {
					key = ent.inboxes[i].Ref
				}
				if dec := removedByInbox[key]; dec > 0 {
					ent.inboxes[i].Count = max(0, ent.inboxes[i].Count-dec)
				}
			}
		}
	}
	for key, child := range e.inboxChildrenCache {
		if _, hit := idSet[key]; hit {
			delete(e.inboxChildrenCache, key)
			continue
		}
		if child != nil {
			if _, hit := idSet[child.ref]; hit {
				delete(e.inboxChildrenCache, key)
			}
		}
	}
}

func attachReviewsAndSettling(cfg config.AppConfig, backend string, nowUnix int64, reviews []db.ReviewItem, items []InboxEntry) {
	reviewByKey := make(map[string]db.ReviewItem, len(reviews))
	reviewByNormKey := make(map[string]db.ReviewItem, len(reviews))
	reviewByNormID := make(map[string]db.ReviewItem, len(reviews))
	for _, rev := range reviews {
		reviewByKey[rev.SourceKey] = rev
		if normID := normalizeSourceID(backend, rev.SourceID); normID != "" {
			normRoute := resolveEffectiveRoute(cfg, backend, normID, rev.RouteHint)
			normKey := fmt.Sprintf("%s:%s:%s", backend, normRoute, normID)
			if _, ok := reviewByNormKey[normKey]; !ok {
				reviewByNormKey[normKey] = rev
			}
			prev, exists := reviewByNormID[normID]
			if !exists || (isReviewTerminalStatus(prev.Status) && !isReviewTerminalStatus(rev.Status)) {
				reviewByNormID[normID] = rev
			}
		}
	}
	for i := range items {
		it := &items[i]
		it.Settling = cfg.Engine.SettleMinutes > 0 &&
			it.Mtime > 0 &&
			it.Mtime > nowUnix-int64(cfg.Engine.SettleMinutes)*60
		it.ReviewID = 0
		it.ReviewStatus = ""
		it.Review = nil

		rev, ok := reviewByKey[it.SourceKey]
		if !ok {
			rev, ok = reviewByNormKey[it.SourceKey]
		}
		if !ok {
			rev, ok = reviewByNormID[it.SourceID]
		}
		if ok {
			revCopy := rev
			it.ReviewID = revCopy.ID
			it.ReviewStatus = revCopy.Status
			it.Review = &revCopy
		}
	}
}

// ListInboxEntries lists immediate resource entries from storage (and refreshes the in-memory snapshot cache).
// It never calls storage.CollectResource, scraper, or AI.
func (e *Engine) ListInboxEntries(ctx context.Context, routeFilter string) (*InboxResponse, error) {
	return e.ListInboxEntriesWithOptions(ctx, routeFilter, InboxListOptions{ForceRefresh: true})
}

// ListInboxEntriesWithOptions lists inbox entries with optional in-memory cache reuse.
func (e *Engine) ListInboxEntriesWithOptions(ctx context.Context, routeFilter string, opts InboxListOptions) (*InboxResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	normalizedFilter := strings.ToLower(strings.TrimSpace(routeFilter))

	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	switch normalizedFilter {
	case "", "all", "mixed":
	default:
		if _, ok := cfg.CategoryByID(normalizedFilter); !ok {
			return nil, fmt.Errorf("无效的 route 参数: %s", routeFilter)
		}
	}

	cacheKey := normalizedFilter
	if cacheKey == "" {
		cacheKey = "all"
	}

	nowUnix := e.nowFn().Unix()
	resp := &InboxResponse{
		Backend:     cfg.Backend,
		Configured:  cfg.Configured(),
		Cached:      false,
		RefreshedAt: nowUnix,
		Inboxes:     []InboxInfo{},
		Items:       []InboxEntry{},
	}
	if !resp.Configured {
		return resp, nil
	}

	sig := inboxCacheSignature(cfg)
	if (opts.CacheOnly || opts.PreferCache) && !opts.ForceRefresh {
		if hit, ok := e.readInboxCache(sig, cacheKey); ok {
			reviews, err := e.db.ListReviewItems(ctx, "all")
			if err != nil {
				return nil, err
			}
			attachReviewsAndSettling(cfg, hit.backend, nowUnix, reviews, hit.items)
			resp.Cached = true
			resp.RefreshedAt = hit.refreshedAt
			resp.Inboxes = hit.inboxes
			resp.Items = hit.items
			return resp, nil
		}
		if opts.CacheOnly {
			resp.RefreshedAt = 0
			return resp, nil
		}
	}

	startSeq := e.currentInboxMutationSeq()
	routes := configuredInboxRoutes(cfg, normalizedFilter)
	includeArticle := cfg.Article.Inbox != "" && (normalizedFilter == "" || normalizedFilter == "all" || normalizedFilter == "mixed")
	if len(routes) == 0 && !includeArticle {
		e.writeInboxCache(sig, cacheKey, startSeq, effectiveBackendName(cfg, nil), nowUnix, resp.Inboxes, resp.Items, opts.ForceRefresh)
		return resp, nil
	}

	reviews, err := e.db.ListReviewItems(ctx, "all")
	if err != nil {
		return nil, err
	}

	client, err := e.storageFactory(cfg)
	if err != nil {
		return nil, err
	}
	defer closeIfCloser(client)

	backend := effectiveBackendName(cfg, client)
	isCD2 := isPathBasedBackend(client.BackendName())
	reserved, nonMixedReserved := e.resolveReservedDirsWithNonMixed(ctx, client, cfg)
	if includeArticle {
		articleRoutes, err := articleInboxRoutes(ctx, client, cfg, reserved)
		if err != nil {
			return nil, err
		}
		routes = append(routes, articleRoutes...)
	}
	aliases := e.loadTitleAliases(ctx)

	seenInboxes := make(map[string]struct{}, len(routes))
	seenEntries := make(map[string]struct{})

	for _, r := range routes {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		inboxID, err := r.resolveID(ctx, client)
		if err != nil {
			resp.Inboxes = append(resp.Inboxes, InboxInfo{
				Route: r.routeHint,
				Ref:   r.ref,
				Error: err.Error(),
			})
			continue
		}

		normInboxID := normalizeReservedID(inboxID, isCD2)
		if _, dup := seenInboxes[normInboxID]; dup {
			continue
		}
		seenInboxes[normInboxID] = struct{}{}

		entries, err := client.ListDir(ctx, inboxID)
		if err != nil {
			resp.Inboxes = append(resp.Inboxes, InboxInfo{
				Route: r.routeHint,
				Ref:   r.ref,
				ID:    inboxID,
				Error: err.Error(),
			})
			continue
		}

		count := 0
		for _, entry := range entries {
			normEntryID := normalizeSourceID(backend, entry.ID)
			if r.skipEntry(entry, normInboxID, reserved, nonMixedReserved, isCD2) {
				continue
			}
			if _, dup := seenEntries[normEntryID]; dup {
				continue
			}
			seenEntries[normEntryID] = struct{}{}
			count++

			effectiveRoute := resolveEffectiveRoute(cfg, backend, normEntryID, r.routeHint)
			sourceKey := fmt.Sprintf("%s:%s:%s", backend, effectiveRoute, normEntryID)
			var clf ClassificationResult
			if r.article != nil {
				clf, _ = classifyArticle(*r.article, entry.Name, nil, cfg)
			} else {
				clf = ClassifyEntry(ctx, entry.Name, nil, effectiveRoute, "", cfg, nil, false)
			}
			guessType, guessNumber, guessSuffix, guessCleanTitle := inboxEntryGuess(entry.Name, clf, cfg, aliases)

			item := InboxEntry{
				SourceKey:       sourceKey,
				SourceID:        normEntryID,
				SourceName:      entry.Name,
				InboxRef:        r.ref,
				InboxID:         inboxID,
				RouteHint:       effectiveRoute,
				IsDir:           entry.IsDir,
				Size:            entry.Size,
				Mtime:           entry.Mtime,
				GuessType:       guessType,
				GuessNumber:     guessNumber,
				GuessSuffix:     guessSuffix,
				GuessCleanTitle: guessCleanTitle,
			}
			resp.Items = append(resp.Items, item)
		}

		resp.Inboxes = append(resp.Inboxes, InboxInfo{
			Route: r.routeHint,
			Ref:   r.ref,
			ID:    inboxID,
			Count: count,
		})
	}

	sort.SliceStable(resp.Items, func(i, j int) bool {
		if resp.Items[i].Mtime != resp.Items[j].Mtime {
			return resp.Items[i].Mtime > resp.Items[j].Mtime
		}
		if resp.Items[i].SourceName != resp.Items[j].SourceName {
			return resp.Items[i].SourceName < resp.Items[j].SourceName
		}
		return resp.Items[i].SourceID < resp.Items[j].SourceID
	})

	attachReviewsAndSettling(cfg, backend, nowUnix, reviews, resp.Items)
	e.writeInboxCache(sig, cacheKey, startSeq, backend, nowUnix, resp.Inboxes, resp.Items, opts.ForceRefresh)

	return resp, nil
}

// ListInboxChildren lists immediate children (depth 1 only) inside ref without recursion.
func (e *Engine) ListInboxChildren(ctx context.Context, ref string) (*InboxChildrenResponse, error) {
	return e.ListInboxChildrenWithOptions(ctx, ref, InboxListOptions{ForceRefresh: true})
}

// ListInboxChildrenWithOptions lists immediate children (depth 1 only) with optional cache reuse.
func (e *Engine) ListInboxChildrenWithOptions(ctx context.Context, ref string, opts InboxListOptions) (*InboxChildrenResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return nil, errors.New("目录引用不能为空")
	}

	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	sig := inboxCacheSignature(cfg)
	if (opts.CacheOnly || opts.PreferCache) && !opts.ForceRefresh {
		e.inboxCacheMu.RLock()
		var hit *inboxChildrenCacheEntry
		if e.inboxCacheSig == sig && e.inboxChildrenCache != nil {
			hit = e.inboxChildrenCache[trimmed]
		}
		var out *InboxChildrenResponse
		if hit != nil {
			out = &InboxChildrenResponse{
				Ref:    hit.ref,
				Cached: true,
				Items:  slices.Clone(hit.items),
			}
		}
		e.inboxCacheMu.RUnlock()
		if out != nil {
			return out, nil
		}
		if opts.CacheOnly {
			return &InboxChildrenResponse{Ref: trimmed, Cached: false, Items: []InboxChildItem{}}, nil
		}
	}

	startSeq := e.currentInboxMutationSeq()
	client, err := e.storageFactory(cfg)
	if err != nil {
		return nil, err
	}
	defer closeIfCloser(client)

	resolved, err := client.ResolveDir(ctx, trimmed)
	if err != nil {
		return nil, err
	}
	entries, err := client.ListDir(ctx, resolved)
	if err != nil {
		return nil, err
	}

	items := make([]InboxChildItem, 0, len(entries))
	for _, entry := range entries {
		items = append(items, InboxChildItem{
			ID:    entry.ID,
			Name:  entry.Name,
			IsDir: entry.IsDir,
			Size:  entry.Size,
			Mtime: entry.Mtime,
			Kind:  classifyChildKind(entry),
		})
	}

	sort.SliceStable(items, func(i, j int) bool {
		ri, rj := childSortRank(items[i].Kind), childSortRank(items[j].Kind)
		if ri != rj {
			return ri < rj
		}
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].ID < items[j].ID
	})

	e.inboxCacheMu.Lock()
	if e.inboxMutationSeq == startSeq {
		e.ensureInboxCacheSigLocked(sig)
		e.inboxChildrenSeq++
		cachedEntry := &inboxChildrenCacheEntry{ref: resolved, items: slices.Clone(items), seq: e.inboxChildrenSeq}
		e.putInboxChildrenCacheLocked(trimmed, cachedEntry)
		if resolved != trimmed {
			e.putInboxChildrenCacheLocked(resolved, cachedEntry)
		}
	}
	e.inboxCacheMu.Unlock()

	return &InboxChildrenResponse{
		Ref:    resolved,
		Cached: false,
		Items:  items,
	}, nil
}

// PrepareInboxItems collects, plans, and upserts selected inbox targets into review_queue as pending.
func (e *Engine) PrepareInboxItems(ctx context.Context, targets []InboxTargetItem, liveScrape bool) (*InboxPrepareResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	res := &InboxPrepareResult{
		OK:     true,
		Items:  []db.ReviewItem{},
		Errors: []string{},
	}
	if len(targets) == 0 {
		return res, nil
	}

	lockErr := e.WithMaintenanceTask(ctx, "scanning", "预处理收件箱", true, func(ctx context.Context) error {
		startTime := time.Now()
		cfg, err := e.db.LoadConfig(ctx)
		if err != nil {
			return err
		}
		if !cfg.Configured() {
			return ErrNotConfigured
		}

		client, err := e.storageFactory(cfg)
		if err != nil {
			return err
		}
		defer closeIfCloser(client)

		scraperEng, err := e.NewScraperEngine(cfg)
		if err != nil {
			return formatScraperInitError(err)
		}
		advisor := ai.NewAdvisorFromConfig(cfg.Ai)
		isCD2 := isPathBasedBackend(client.BackendName())
		resolved, reserved, err := e.prepareInboxTargets(ctx, client, cfg, targets)
		if err != nil {
			return err
		}
		backend := effectiveBackendName(cfg, client)
		resMatcher, err := e.newPendingReservationMatcher(ctx, client, cfg, backend, false, true)
		if err != nil {
			return err
		}

		e.logf("INFO", "workbench", 0, "开始预处理收件箱条目: 共 %d 项 (live_scrape=%v, backend=%s)", len(resolved), liveScrape, backend)

		cleanMatcher := newCleanTargetMatcher(client, cfg, e.loadTitleAliases(ctx))
		looseNames := make([]string, 0, len(resolved))
		for _, t := range resolved {
			tDir, tMode := normalizeManualTargetDir(t.TargetDir, t.TargetDirMode)
			if tDir != "" && tMode == targetDirModeDirect {
				continue
			}
			if !t.IsDir && cleaner.IsVideo(t.SourceName) {
				looseNames = append(looseNames, t.SourceName)
			}
		}
		cleanMatcher.Precluster(looseNames)

		for _, target := range resolved {
			displayName := targetDisplayName(target)
			if ctx.Err() != nil {
				res.Failed++
				res.Errors = append(res.Errors, fmt.Sprintf("%s: 任务已取消", displayName))
				e.logf("WARN", "workbench", 0, "预处理已中止 (%s): 任务已取消", displayName)
				haltRemainingTargets(len(targets), res.Prepared, &res.Failed, &res.Errors)
				break
			}

			if resMatcher != nil && resMatcher.isDirectlyReserved(normalizeSourceID(backend, target.SourceID), joinDisplayPath(target.InboxRef, target.SourceName), target.IsDir) {
				res.Failed++
				res.Errors = append(res.Errors, displayName+" 已有指定范围或洗版任务，请到工作台核对后处理")
				e.logf("WARN", "workbench", 0, "预处理跳过 (%s): 已有指定范围或洗版任务", displayName)
				continue
			}
			rev, _, err := e.prepareTargetReview(ctx, client, cfg, scraperEng, advisor, reserved, isCD2, target, liveScrape, cleanMatcher)
			if err != nil {
				res.Failed++
				res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", displayName, err))
				e.logf("ERROR", "workbench", 0, "预处理失败 (%s): %v", displayName, err)
				var stopErr *storage.StopRunError
				if errors.As(err, &stopErr) {
					haltRemainingTargets(len(targets), res.Prepared, &res.Failed, &res.Errors)
					break
				}
				continue
			}

			res.Prepared++
			res.Items = append(res.Items, *rev)
			e.logf("INFO", "workbench", 0, "预处理完成 (%d/%d): %s -> %s", res.Prepared, len(resolved), displayName, rev.PreviewTargetDir)
		}

		res.OK = res.Failed == 0
		e.logf("INFO", "workbench", 0, "预处理结束: 成功=%d 失败=%d 耗时=%s", res.Prepared, res.Failed, time.Since(startTime).Round(time.Millisecond))
		return nil
	})
	if lockErr != nil {
		return nil, lockErr
	}
	return res, nil
}

// OrganizeInboxItems executes selective organization for user-selected inbox entries using a shared Pacer.
func (e *Engine) OrganizeInboxItems(ctx context.Context, targets []InboxTargetItem, dryRun bool, liveScrape bool) (*InboxOrganizeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !e.runMu.TryLock() {
		return nil, e.busyError(ErrAlreadyRunning)
	}
	defer e.runMu.Unlock()

	res := &InboxOrganizeResult{
		OK:      true,
		PlanIDs: make(map[string]int64),
		Records: []db.HistoryItem{},
		Errors:  []string{},
	}
	if len(targets) == 0 {
		return res, nil
	}

	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	if !cfg.Configured() {
		return nil, ErrNotConfigured
	}

	client, err := e.storageFactory(cfg)
	if err != nil {
		return nil, err
	}
	defer closeIfCloser(client)

	targets, reserved, err := e.prepareInboxTargets(ctx, client, cfg, targets)
	if err != nil {
		return nil, err
	}
	held, err := e.db.PendingReviewSources(ctx, effectiveBackendName(cfg, client), true)
	if err != nil {
		return nil, err
	}
	runCtx, rec, finish, err := e.beginInteractiveSession(ctx, cfg, dryRun, "inbox_organize", len(targets))
	if err != nil {
		return nil, err
	}
	var runID int64
	if rec != nil {
		runID = rec.ID
	}
	startTime := time.Now()
	pacer := e.newTrackedPacer(runCtx, cfg, dryRun, runID)

	scraperEng, err := e.NewScraperEngine(cfg)
	if err != nil {
		e.logf("ERROR", "workbench", runID, "初始化刮削引擎失败: %v", err)
		finish(pacer, "failed", err.Error())
		return nil, formatScraperInitError(err)
	}
	advisor := ai.NewAdvisorFromConfig(cfg.Ai)
	backend := effectiveBackendName(cfg, client)
	isCD2 := isPathBasedBackend(client.BackendName())
	tgPromptsSent := 0
	hitRisk := false

	modeLabel := "live"
	if dryRun {
		modeLabel = "dry_run"
	}
	e.logf("INFO", "workbench", runID, "开始手动整理收件箱条目: 共 %d 项 (mode=%s, live_scrape=%v, backend=%s)", len(targets), modeLabel, liveScrape, backend)

	cleanMatcher := newCleanTargetMatcher(client, cfg, e.loadTitleAliases(runCtx))
	looseNames := make([]string, 0, len(targets))
	for _, t := range targets {
		tDir, tMode := normalizeManualTargetDir(t.TargetDir, t.TargetDirMode)
		if tDir != "" && tMode == targetDirModeDirect {
			continue
		}
		if !t.IsDir && cleaner.IsVideo(t.SourceName) {
			looseNames = append(looseNames, t.SourceName)
		}
	}
	cleanMatcher.Precluster(looseNames)

	upsertPendingIfLive := func(rev *db.ReviewItem, wasPending bool, plan *resourcePlan, entry storage.Entry) error {
		if dryRun || rev == nil {
			return nil
		}
		if err := e.db.UpsertReviewItem(runCtx, rev); err != nil {
			return err
		}
		if err := e.persistTargetReviewSnapshot(runCtx, cfg, client, rev, plan, entry); err != nil {
			return err
		}
		if !wasPending && tgPromptsSent < maxTelegramReviewPrompts {
			tgPromptsSent++
			e.maybeSendTelegramReviewPromptAsync(cfg, rev, runID)
		}
		return nil
	}

	for idx, target := range targets {
		displayName := targetDisplayName(target)
		itemName := firstNonEmpty(target.SourceName, target.SourceID)
		e.updateRunProgress("organizing", idx, len(targets))
		e.updateStepProgress("organizing", fmt.Sprintf("正在整理 (%d/%d): %s", idx+1, len(targets), displayName), 0, 0)
		e.bgTasks.Update(BgKindInboxOrganize, func(s *BgTaskSnapshot) {
			s.Total = len(targets)
			s.Done = idx
			s.Succeeded = res.Approved
			s.Failed = res.Failed
			s.Current = itemName
			s.Message = fmt.Sprintf("正在整理 (%d/%d): %s", idx+1, len(targets), itemName)
		})
		e.logf("INFO", "workbench", runID, "正在整理 (%d/%d): %s", idx+1, len(targets), displayName)
		if runCtx.Err() != nil {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("%s: 任务已取消", displayName))
			e.logf("WARN", "workbench", runID, "手动整理已中止 (%d/%d): %s", idx+1, len(targets), displayName)
			haltRemainingTargetsWithCancel(len(targets), res.Approved, &res.Failed, &res.Errors, true)
			break
		}

		sourceID := normalizeSourceID(backend, target.SourceID)
		if sourceID == "" {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("%s: 缺少 source_id", displayName))
			e.logf("WARN", "workbench", runID, "跳过整理 (%s): 缺少 source_id", displayName)
			continue
		}
		if isReservedDirEntry(sourceID, target.IsDir, reserved, isCD2) {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("%s: 不能直接整理保留目录", displayName))
			e.logf("WARN", "workbench", runID, "跳过整理 (%s): 不能直接整理保留目录", displayName)
			continue
		}

		routeHint := resolveTargetEffectiveRouteForTarget(runCtx, client, cfg, target)
		sourceKey := fmt.Sprintf("%s:%s:%s", backend, routeHint, sourceID)

		existing, dbErr := e.db.GetReviewItemBySourceKey(runCtx, sourceKey)
		if dbErr != nil && !errors.Is(dbErr, sql.ErrNoRows) {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", displayName, dbErr))
			e.logf("ERROR", "workbench", runID, "读取待确认状态失败 (%s): %v", displayName, dbErr)
			continue
		}
		wasPending := existing != nil && db.IsNonTerminalReviewStatus(existing.Status)

		var (
			hist    *db.HistoryItem
			execErr error
		)

		latest, err := e.latestOrganizePlanForSource(runCtx, sourceKey)
		if err != nil {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", displayName, err))
			e.logf("ERROR", "workbench", runID, "读取整理计划快照失败 (%s): %v", displayName, err)
			continue
		}
		reqTargetDir, reqTargetDirMode := normalizeManualTargetDir(target.TargetDir, target.TargetDirMode)
		usePrepared := isPreparedPendingReview(existing)
		targetDirChanged := false
		if usePrepared && target.ForceRoute && effectiveReviewMediaType(existing) != routeHint {
			usePrepared = false
		}
		if reqTargetDir != "" {
			if existing != nil && db.IsNonTerminalReviewStatus(existing.Status) {
				exDir, exMode := normalizeManualTargetDir(existing.ManualTargetDir, existing.ManualTargetDirMode)
				if normalizeDisplaySlash(exDir) != normalizeDisplaySlash(reqTargetDir) || exMode != reqTargetDirMode {
					usePrepared = false
					targetDirChanged = true
				}
			} else if latest != nil && target.PlanID == 0 {
				var latestSnap organizePlanSnapshot
				if json.Unmarshal([]byte(latest.PlanJSON), &latestSnap) == nil {
					lDir, lMode := normalizeManualTargetDir(latestSnap.ExplicitTargetDir, latestSnap.ExplicitTargetDirMode)
					if normalizeDisplaySlash(lDir) != normalizeDisplaySlash(reqTargetDir) || lMode != reqTargetDirMode {
						targetDirChanged = true
					}
				}
			}
		}
		if held[sourceID] != 0 && (!usePrepared || existing.PlanID != held[sourceID]) {
			execErr = ErrNoValidSnapshot
		} else if target.RequirePreviewVersion && target.PlanID == 0 && latest != nil && latest.Status != planStatusApplied {
			execErr = ErrNoValidSnapshot
		} else if target.PlanID != 0 && (latest == nil || latest.ID != target.PlanID) {
			execErr = ErrPlanStale
		} else if existing != nil && existing.Status == "dismissed" {
			execErr = ErrReviewDismissed
		} else if usePrepared {
			effType := effectiveReviewMediaType(existing)
			if effType == "" {
				res.Failed++
				res.Errors = append(res.Errors, fmt.Sprintf("%s: 未能自动识别分类，请在工作台选择目标分类", displayName))
				e.logf("WARN", "workbench", runID, "%s: 未能自动识别分类，请在工作台选择目标分类", displayName)
				continue
			}
			existingMovie, _ := unmarshalScrapedPayload(existing.ScrapedJSON)
			if shouldReviewOnScrapeFail(cfg, effType, existingMovie) {
				res.Failed++
				res.Errors = append(res.Errors, fmt.Sprintf("%s: 刮削失败，已转入待确认队列", displayName))
				e.logf("WARN", "workbench", runID, "%s: 刮削失败，已转入待确认队列", displayName)
				continue
			}
			hist, execErr = e.approveOneWithDeps(runCtx, existing.ID, dryRun, cfg, client, pacer, runID, reserved, target.PlanID)
			res.PlanIDs[target.SourceID] = existing.PlanID
		} else if !dryRun && !targetDirChanged && latest != nil && (target.PlanID != 0 || latest.Status != planStatusApplied) {
			// A dry run of an unprepared selection has a version, but no review_queue row.
			// Never re-plan it during approval, even with PreviewBeforeLive disabled.
			if wasPending {
				execErr = ErrNoValidSnapshot
			} else {
				hist, execErr = e.approveSnapshot(runCtx, latest, false, cfg, client, pacer, runID, reserved)
			}
		} else {
			rev, plan, entry, err := e.planTargetReview(runCtx, client, cfg, scraperEng, advisor, reserved, isCD2, target, liveScrape, !dryRun, cleanMatcher)
			if err != nil {
				res.Failed++
				res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", displayName, err))
				e.logf("ERROR", "workbench", runID, "规划整理失败 (%s): %v", displayName, err)
				var stopErr *storage.StopRunError
				if errors.As(err, &stopErr) {
					if !isCancelError(runCtx, err) {
						hitRisk = true
					}
					haltRemainingTargetsWithCancel(len(targets), res.Approved, &res.Failed, &res.Errors, isCancelError(runCtx, err))
					break
				}
				continue
			}
			if plan.NeedsReview || plan.Conflict || strings.TrimSpace(plan.MediaType) == "" {
				if upErr := upsertPendingIfLive(rev, wasPending, plan, entry); upErr != nil {
					res.Failed++
					res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", displayName, upErr))
					e.logf("ERROR", "workbench", runID, "写入待确认队列失败 (%s): %v", displayName, upErr)
					continue
				}
				if rec != nil {
					rec.ReviewCount++
				}
				res.Failed++
				res.Errors = append(res.Errors, fmt.Sprintf("%s: 未能自动识别分类，已转入待确认队列", displayName))
				e.logf("WARN", "workbench", runID, "%s: %s，已转入待确认队列", displayName, firstNonEmpty(plan.Reason, "未能自动识别分类"))
				continue
			}

			// Enforce blocked-source policy on unreviewed clean-pipeline items.
			if strings.EqualFold(cfg.CategoryPipeline(plan.MediaType), config.PipelineClean) {
				if rule := cleaner.MatchBlockedSource([]string{entry.Name, target.InboxRef}, cfg.Words.BlockedSources); rule != "" {
					blockReason := "命中屏蔽来源: " + rule
					if cfg.Engine.BlockedSourcePolicy == config.BlockedPolicySkip {
						if rec != nil {
							rec.SkippedCount++
						}
						res.Failed++
						res.Errors = append(res.Errors, fmt.Sprintf("%s: %s（按策略跳过）", displayName, blockReason))
						e.logf("WARN", "workbench", runID, "%s: %s（按策略跳过）", displayName, blockReason)
						continue
					}
					rev.Reason = blockReason
					if upErr := upsertPendingIfLive(rev, wasPending, plan, entry); upErr != nil {
						res.Failed++
						res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", displayName, upErr))
						e.logf("ERROR", "workbench", runID, "写入待确认队列失败 (%s): %v", displayName, upErr)
						continue
					}
					if rec != nil {
						rec.ReviewCount++
					}
					res.Failed++
					res.Errors = append(res.Errors, fmt.Sprintf("%s: %s，已转入待确认队列", displayName, blockReason))
					e.logf("WARN", "workbench", runID, "%s: %s，已转入待确认队列", displayName, blockReason)
					continue
				}
			}

			if shouldReviewOnScrapeFail(cfg, plan.MediaType, plan.Movie) {
				if upErr := upsertPendingIfLive(rev, wasPending, plan, entry); upErr != nil {
					res.Failed++
					res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", displayName, upErr))
					e.logf("ERROR", "workbench", runID, "写入待确认队列失败 (%s): %v", displayName, upErr)
					continue
				}
				if rec != nil {
					rec.ReviewCount++
				}
				res.Failed++
				res.Errors = append(res.Errors, fmt.Sprintf("%s: 刮削失败，已转入待确认队列", displayName))
				e.logf("WARN", "workbench", runID, "%s: 刮削失败，已转入待确认队列 (%s)", displayName, plan.ScrapeErr)
				continue
			}

			// Enforce duplicate-intercept policy on unreviewed items.
			if cfg.Engine.DuplicateIntercept {
				if fp := computePlanFingerprint(entry.Name, plan); fp != "" {
					if dupHits, dupErr := e.db.FindIngestedByFingerprint(runCtx, fp); dupErr == nil && len(dupHits) > 0 {
						dupTitle := firstNonEmpty(dupHits[0].JavTitle, dupHits[0].JavNumber, dupHits[0].OriginalName)
						dupReason := "命中库内疑似重复: " + dupTitle
						rev.Reason = dupReason
						if upErr := upsertPendingIfLive(rev, wasPending, plan, entry); upErr != nil {
							res.Failed++
							res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", displayName, upErr))
							e.logf("ERROR", "workbench", runID, "写入待确认队列失败 (%s): %v", displayName, upErr)
							continue
						}
						if rec != nil {
							rec.ReviewCount++
						}
						res.Failed++
						res.Errors = append(res.Errors, fmt.Sprintf("%s: %s，已转入待确认队列", displayName, dupReason))
						e.logf("WARN", "workbench", runID, "%s: %s，已转入待确认队列", displayName, dupReason)
						continue
					}
				}
			}

			if dryRun {
				hist, execErr = e.simulatePlannedTargetIngest(runCtx, cfg, client, pacer, entry, rev.SourceDir, rev.ManualTargetDir, plan, reserved)
				if execErr == nil {
					execErr = e.persistTargetReviewSnapshot(runCtx, cfg, client, rev, plan, entry)
					res.PlanIDs[target.SourceID] = rev.PlanID
				}
			} else if upErr := upsertPendingIfLive(rev, wasPending, plan, entry); upErr != nil {
				execErr = upErr
			} else if cfg.Engine.PreviewBeforeLive {
				execErr = errors.New("已生成整理预览，请到工作台确认后执行")
				if rec != nil {
					rec.ReviewCount++
				}
			} else {
				hist, execErr = e.approveOneWithDeps(runCtx, rev.ID, false, cfg, client, pacer, runID, reserved, rev.PlanID)
			}
		}

		if execErr != nil {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", displayName, execErr))
			e.logf("ERROR", "workbench", runID, "执行整理失败 (%s): %v", displayName, execErr)
			var stopErr *storage.StopRunError
			if errors.As(execErr, &stopErr) {
				if !isCancelError(runCtx, execErr) {
					hitRisk = true
				}
				haltRemainingTargetsWithCancel(len(targets), res.Approved, &res.Failed, &res.Errors, isCancelError(runCtx, execErr))
				break
			}
			continue
		}

		res.Approved++
		res.ApprovedSourceIDs = append(res.ApprovedSourceIDs, target.SourceID)
		res.Records = append(res.Records, *hist)
		if !dryRun {
			e.pruneInboxCache(cfg, sourceID, target.SourceID)
		}
		if rec != nil && hist != nil {
			recordIngestedRunStats(rec, hist.MediaType, len(hist.DeletedFiles))
		}
		e.logf("INFO", "workbench", runID, "整理完成 (%d/%d): %s -> %s (cover=%s)", idx+1, len(targets), displayName, hist.TargetDir, hist.CoverSource)
		e.updateRunProgress("organizing", idx+1, len(targets))
		e.bgTasks.Update(BgKindInboxOrganize, func(s *BgTaskSnapshot) {
			s.Total = len(targets)
			s.Done = idx + 1
			s.Succeeded = res.Approved
			s.Failed = res.Failed
		})
	}
	e.bgTasks.Update(BgKindInboxOrganize, func(s *BgTaskSnapshot) {
		s.Total = len(targets)
		s.Done = res.Approved + res.Failed
		s.Succeeded = res.Approved
		s.Failed = res.Failed
	})

	if !dryRun {
		if hitRisk {
			e.recordRiskBackoffOutcome(context.Background(), cfg, true)
		} else if res.Failed == 0 {
			e.recordRiskBackoffOutcome(context.Background(), cfg, false)
		}
	}

	res.OK = res.Failed == 0
	status := "completed"
	errMsg := ""
	if runCtx.Err() != nil {
		status = "cancelled"
		errMsg = "用户手动中止"
	} else if res.Failed > 0 && res.Approved == 0 {
		status = "failed"
		if len(res.Errors) > 0 {
			errMsg = res.Errors[0]
		}
	}
	e.logf("INFO", "workbench", runID, "手动整理结束: 成功=%d 失败=%d 操作=%d 耗时=%s (status=%s)", res.Approved, res.Failed, pacer.Ops(), time.Since(startTime).Round(time.Millisecond), status)
	finish(pacer, status, errMsg)
	return res, nil
}

// StartOrganizeInboxAsync validates and launches selective inbox organization asynchronously in the background.
func (e *Engine) StartOrganizeInboxAsync(items []InboxTargetItem, dryRun bool, scrape bool) (*BgTaskSnapshot, error) {
	if e == nil || e.db == nil {
		return nil, errors.New("database is nil")
	}
	if len(items) == 0 {
		return nil, errors.New("items 不能为空")
	}
	if e.IsEngineBusy() {
		return nil, e.busyError(ErrAlreadyRunning)
	}

	itemsCopy := append([]InboxTargetItem(nil), items...)
	taskCtx, cancel := context.WithCancel(e.effectiveCtx())
	title := "收件箱批量入库"
	if dryRun {
		title = "收件箱模拟整理"
	}
	snap, ok := e.bgTasks.Begin(BgKindInboxOrganize, title, len(itemsCopy), 0, true, cancel, map[string]any{
		"dry_run": dryRun,
	})
	if !ok {
		cancel()
		return nil, ErrMaintenanceBusy
	}

	e.RunBgTracked(func(_ context.Context) {
		defer cancel()
		res, err := e.OrganizeInboxItems(taskCtx, itemsCopy, dryRun, scrape)
		if err != nil {
			status := BgTaskFailed
			msg := err.Error()
			if taskCtx.Err() != nil {
				status = BgTaskCancelled
				msg = "收件箱整理已停止"
			}
			e.bgTasks.Finish(BgKindInboxOrganize, status, msg, []string{err.Error()}, func(s *BgTaskSnapshot) {
				s.Current = ""
			})
			return
		}

		status := BgTaskDone
		summaryMsg := ""
		if taskCtx.Err() != nil {
			status = BgTaskCancelled
			summaryMsg = fmt.Sprintf("已停止：成功 %d，未完成/失败 %d", res.Approved, res.Failed)
		} else if res.Failed > 0 && res.Approved == 0 {
			status = BgTaskFailed
			summaryMsg = fmt.Sprintf("批量整理失败：%d 项未通过", res.Failed)
		} else if res.Failed > 0 {
			summaryMsg = fmt.Sprintf("部分完成：成功 %d，失败 %d", res.Approved, res.Failed)
		} else if dryRun {
			summaryMsg = fmt.Sprintf("模拟整理完成：共通过 %d 项", res.Approved)
		} else {
			summaryMsg = fmt.Sprintf("批量入库完成：共入库 %d 项", res.Approved)
		}

		firstTargetDir := ""
		for _, rec := range res.Records {
			if td := strings.TrimSpace(rec.TargetDir); td != "" {
				firstTargetDir = td
				break
			}
		}

		e.bgTasks.Finish(BgKindInboxOrganize, status, summaryMsg, res.Errors, func(s *BgTaskSnapshot) {
			done := res.Approved + res.Failed
			if done > s.Total {
				s.Total = done
			}
			s.Done = done
			s.Succeeded = res.Approved
			s.Failed = res.Failed
			s.Current = ""
			if s.Meta == nil {
				s.Meta = make(map[string]any)
			}
			s.Meta["dry_run"] = dryRun
			if len(res.ApprovedSourceIDs) > 0 {
				s.Meta["approved_source_ids"] = append([]string(nil), res.ApprovedSourceIDs...)
			}
			if len(res.PlanIDs) > 0 {
				planIDsCopy := make(map[string]int64, len(res.PlanIDs))
				for k, v := range res.PlanIDs {
					planIDsCopy[k] = v
				}
				s.Meta["plan_ids"] = planIDsCopy
			}
			if firstTargetDir != "" {
				s.Meta["first_target_dir"] = firstTargetDir
			}
		})
	})

	return &snap, nil
}

func (e *Engine) simulatePlannedTargetIngest(
	ctx context.Context,
	cfg config.AppConfig,
	client storage.Client,
	pacer *storage.Pacer,
	entry storage.Entry,
	sourceDir string,
	overrideTargetDir string,
	plan *resourcePlan,
	reserved map[string]struct{},
) (*db.HistoryItem, error) {
	catCfg, catExists := cfg.CategoryByID(plan.MediaType)
	if !catExists {
		catCfg = synthesizeFallbackCategory(plan.MediaType, cfg)
	}
	libRef := strings.TrimSpace(firstNonEmpty(overrideTargetDir, categoryLibraryDirFallback(cfg, catCfg)))
	if libRef == "" {
		return nil, fmt.Errorf("目标库 (%s) 未配置", plan.MediaType)
	}
	libDirID, err := client.ResolveDir(ctx, libRef)
	if err != nil {
		if strings.TrimSpace(overrideTargetDir) != "" && isNotFoundError(err) && isPathBasedBackend(effectiveBackendName(cfg, client)) {
			libDirID = ""
		} else {
			return nil, err
		}
	}
	return e.executeIngestWithCover(ctx, cfg, client, pacer, entry, libDirID, joinDisplayPath(sourceDir, entry.Name), entry.Name, plan, 0, true, "工作台预演确认", reserved, 0)
}

// DismissInboxItems marks selected inbox entries as dismissed in review_queue without touching cloud files.
func (e *Engine) DismissInboxItems(ctx context.Context, targets []InboxTargetItem) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(targets) == 0 {
		return 0, nil
	}

	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return 0, err
	}

	backend := effectiveBackendName(cfg, nil)
	dismissed := 0
	for _, target := range targets {
		sourceID := normalizeSourceID(backend, target.SourceID)
		if sourceID == "" {
			continue
		}
		routeHint := resolveTargetEffectiveRouteForTarget(ctx, nil, cfg, target)
		sourceKey := fmt.Sprintf("%s:%s:%s", backend, routeHint, sourceID)

		existing, err := e.db.GetReviewItemBySourceKey(ctx, sourceKey)
		if err == nil && existing != nil {
			if strings.EqualFold(strings.TrimSpace(existing.Status), "approved") {
				return dismissed, ErrReviewAlreadyApproved
			}
			if err := e.db.UpdateReviewItemStatus(ctx, existing.ID, "dismissed"); err != nil {
				return dismissed, err
			}
			e.markOrganizePlansForSource(ctx, existing.SourceKey, planStatusDismissed, -1)
			dismissed++
			continue
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return dismissed, err
		}
		e.markOrganizePlansForSource(ctx, sourceKey, planStatusDismissed, -1)

		item := &db.ReviewItem{
			SourceKey:  sourceKey,
			SourceDir:  target.InboxRef,
			SourceID:   sourceID,
			SourceName: target.SourceName,
			IsDir:      target.IsDir,
			RouteHint:  routeHint,
			Status:     "dismissed",
			Reason:     "手动忽略",
		}
		if err := e.db.UpsertReviewItem(ctx, item); err != nil {
			return dismissed, err
		}
		dismissed++
	}
	return dismissed, nil
}

// RestoreReviewItem restores a dismissed review item back to pending status.
func (e *Engine) RestoreReviewItem(ctx context.Context, id int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.db == nil {
		return errors.New("database is nil")
	}
	item, err := e.db.GetReviewItem(ctx, id)
	if err != nil {
		return err
	}
	if strings.EqualFold(strings.TrimSpace(item.Status), "approved") {
		return ErrReviewAlreadyApproved
	}
	if err := e.db.UpdateReviewItemStatus(ctx, id, "pending"); err != nil {
		return err
	}
	e.reopenDismissedPlansForSource(ctx, item.SourceKey)
	return nil
}

func (e *Engine) prepareTargetReview(
	ctx context.Context,
	client storage.Client,
	cfg config.AppConfig,
	scraperEng *scraper.Engine,
	advisor *ai.Advisor,
	reserved map[string]struct{},
	isCD2 bool,
	target InboxTargetItem,
	liveScrape bool,
	cleanMatcher *cleanTargetMatcher,
) (*db.ReviewItem, *resourcePlan, error) {
	rev, plan, entry, err := e.planTargetReview(ctx, client, cfg, scraperEng, advisor, reserved, isCD2, target, liveScrape, false, cleanMatcher)
	if err != nil {
		return nil, plan, err
	}
	if err := e.db.UpsertReviewItem(ctx, rev); err != nil {
		return nil, plan, err
	}
	if err := e.persistTargetReviewSnapshot(ctx, cfg, client, rev, plan, entry); err != nil {
		return nil, plan, err
	}
	return rev, plan, nil
}

// persistTargetReviewSnapshot stores a fresh planned snapshot for a selected-inbox review item (superseding old ones).
func (e *Engine) persistTargetReviewSnapshot(ctx context.Context, cfg config.AppConfig, client storage.Client, rev *db.ReviewItem, plan *resourcePlan, entry storage.Entry) error {
	if rev == nil || plan == nil {
		return ErrNoValidSnapshot
	}
	var files []storage.Entry
	if strings.TrimSpace(rev.FilesJSON) != "" {
		_ = json.Unmarshal([]byte(rev.FilesJSON), &files)
	}
	explicitDir, explicitMode := normalizeManualTargetDir(rev.ManualTargetDir, rev.ManualTargetDirMode)
	in := planSnapshotInput{
		Review:                rev,
		Cfg:                   cfg,
		Backend:               effectiveBackendName(cfg, client),
		SourceDir:             rev.SourceDir,
		Entry:                 entry,
		Files:                 files,
		Plan:                  plan,
		SourcePath:            joinDisplayPath(rev.SourceDir, entry.Name),
		Client:                client,
		FileParents:           plan.FileParents,
		ExplicitTargetDir:     explicitDir,
		ExplicitTargetDirMode: explicitMode,
	}
	if explicitDir != "" {
		in.LibDir = explicitDir
	}
	rev.PlanID = e.persistReviewSnapshot(ctx, 0, rev.SourceKey, in)
	if rev.PlanID == 0 {
		return ErrNoValidSnapshot
	}
	return nil
}

func (e *Engine) planTargetReview(
	ctx context.Context,
	client storage.Client,
	cfg config.AppConfig,
	scraperEng *scraper.Engine,
	advisor *ai.Advisor,
	reserved map[string]struct{},
	isCD2 bool,
	target InboxTargetItem,
	liveScrape bool,
	trackAliasHits bool,
	cleanMatcher *cleanTargetMatcher,
) (*db.ReviewItem, *resourcePlan, storage.Entry, error) {
	backend := effectiveBackendName(cfg, client)
	sourceID := normalizeSourceID(backend, target.SourceID)
	if sourceID == "" {
		return nil, nil, storage.Entry{}, errors.New("缺少 source_id")
	}
	if isReservedDirEntry(sourceID, target.IsDir, reserved, isCD2) {
		return nil, nil, storage.Entry{}, errors.New("不能直接操作保留目录")
	}

	routeHint := resolveTargetEffectiveRouteForTarget(ctx, client, cfg, target)
	sourceDir := strings.TrimSpace(target.InboxRef)
	artMatch, err := e.resolveArticleSubtree(ctx, client, cfg, sourceDir, target.articleParent, sourceID)
	if err != nil {
		return nil, nil, storage.Entry{}, err
	}
	article := artMatch.article
	if routeHint != "mixed" {
		if catInbox := strings.TrimSpace(cfg.CategoryInboxDir(routeHint)); catInbox != "" {
			normSrcDir := normalizeSourceID(backend, sourceDir)
			if sourceDir == "" || (!target.ForceRoute && normSrcDir == normalizeSourceID(backend, cfg.MixedInbox)) {
				sourceDir = catInbox
			}
		}
	}

	sourceName := strings.TrimSpace(target.SourceName)
	if sourceName == "" && isCD2 && sourceID != "/" {
		sourceName = path.Base(sourceID)
	}
	entry := storage.Entry{
		ID:    sourceID,
		Name:  sourceName,
		IsDir: target.IsDir,
		Size:  target.Size,
		Mtime: target.Mtime,
	}
	var sourceParentID string
	if article != nil {
		sourceParentID = target.articleParent
		if sourceParentID == "" {
			sourceParentID, err = resolveSourceParent(ctx, client, cfg, sourceDir)
			if err != nil {
				return nil, nil, entry, err
			}
		}
		entry, err = readArticleEntry(ctx, client, sourceParentID, entry)
		if err != nil {
			return nil, nil, entry, err
		}
	} else if !entry.IsDir && client != nil {
		parentDir := strings.TrimSpace(sourceDir)
		if isCD2 && sourceID != "/" {
			parentDir = path.Dir(sourceID)
		}
		if parentDir != "" {
			dirID := target.articleParent
			var rErr error
			if dirID == "" {
				dirID, rErr = client.ResolveDir(ctx, parentDir)
				if article != nil && rErr != nil {
					return nil, nil, entry, rErr
				}
			}
			if rErr == nil && strings.TrimSpace(dirID) != "" {
				sourceParentID = dirID
				if entry.Size <= 0 || entry.Mtime == 0 || entry.Name == "" {
					if children, lErr := client.ListDir(ctx, dirID); lErr == nil {
						for _, child := range children {
							if !child.IsDir && normalizeSourceID(backend, child.ID) == sourceID {
								if entry.Size <= 0 {
									entry.Size = child.Size
								}
								if entry.Mtime == 0 {
									entry.Mtime = child.Mtime
								}
								if entry.Name == "" {
									entry.Name = child.Name
								}
								break
							}
						}
					}
				}
			}
		}
	}

	files, fileParents, fileRelDirs, err := storage.CollectResourceExcludingWithMeta(ctx, client, entry, storage.DefaultMaxCollectDepth, reserved)
	if err != nil {
		return nil, nil, entry, err
	}
	initialHashes := captureInitialLocalCleanableHashes(ctx, client, cfg, files)
	articleOrigin := artMatch.inSubtree || article != nil
	if articleOrigin {
		inboxID := firstNonEmpty(sourceParentID, artMatch.categoryID)
		item := inboxWorkItem{entry: entry, inboxRef: sourceDir, inboxID: inboxID, article: article}
		forLiveWrite := trackAliasHits && !cfg.Engine.PreviewBeforeLive
		if err := e.checkArticleDownload(ctx, client, cfg, item, files, forLiveWrite); err != nil {
			return nil, nil, entry, err
		}
		if target.ForceRoute {
			article = nil
		}
	}

	reqTargetDir, reqTargetDirMode := normalizeManualTargetDir(target.TargetDir, target.TargetDirMode)
	aliases := e.loadTitleAliases(ctx)
	planOpts := planOptions{
		Article:               article,
		OverrideTargetDir:     reqTargetDir,
		OverrideTargetDirMode: reqTargetDirMode,
		LiveScrape:            liveScrape,
		AllowAI:               true,
		Aliases:               aliases,
		TrackAliasHits:        trackAliasHits,
		IncrementHit: func(pattern string) {
			if trackAliasHits && e.db != nil {
				_ = e.db.IncrementAliasHits(context.Background(), pattern)
			}
		},
		SourceParentID: sourceParentID,
		SourceDirPath:  resolveSourceOSDir(client, entry, sourceParentID),
		FileRelDirs:    fileRelDirs,
		CleanMatcher:   cleanMatcher,
	}
	var existingRev *db.ReviewItem
	var preservedManualNum, preservedManualTitle, preservedManualType, manualConflictReason string
	if !target.ForceRoute && e.db != nil {
		sourceKey := fmt.Sprintf("%s:%s:%s", backend, routeHint, sourceID)
		if revFound, findErr := e.db.FindPendingReviewBySource(ctx, backend, sourceKey, sourceID); findErr == nil && revFound != nil {
			existingRev = revFound
			hasManualOverride := strings.TrimSpace(existingRev.ManualType) != "" ||
				strings.TrimSpace(existingRev.ManualNumber) != "" ||
				strings.TrimSpace(existingRev.ManualTitle) != "" ||
				strings.TrimSpace(existingRev.ManualTargetDir) != ""
			if article == nil {
				preservedManualNum, preservedManualTitle, preservedManualType, manualConflictReason = applyPreservedManualReviewOptions(cfg, existingRev, &planOpts)
			} else if hasManualOverride {
				// Article download/settling checks already passed above; honor the user's explicit
				// manual classification/edits instead of clobbering back into an ambiguous Article draft.
				article = nil
				planOpts.Article = nil
				preservedManualNum, preservedManualTitle, preservedManualType, manualConflictReason = applyPreservedManualReviewOptions(cfg, existingRev, &planOpts)
			}
		}
	}
	plan, err := buildResourcePlan(ctx, entry, files, routeHint, cfg, scraperEng, advisor, planOpts)
	if err != nil {
		return nil, nil, entry, err
	}
	if initialHashes != nil {
		plan.SourceHashes = initialHashes
	}
	if len(fileParents) > 0 {
		plan.FileParents = fileParents
	}
	if len(fileRelDirs) > 0 {
		plan.FileRelDirs = fileRelDirs
	}
	if manualConflictReason != "" {
		plan.Conflict = true
		plan.NeedsReview = true
		plan.Reason = manualConflictReason
	} else if preservedManualNum != "" && plan.Movie != nil && !metadata.SameNumber(plan.Movie.Number, preservedManualNum) {
		plan.Conflict = true
		plan.NeedsReview = true
		plan.Reason = fmt.Sprintf("手动指定番号 %s 与刮削详情番号 %s 不一致，请重新核对", preservedManualNum, plan.Movie.Number)
	}
	if plan.NoVideo {
		return nil, plan, entry, errors.New("未找到大于最小体积的视频文件")
	}
	if articleOrigin && article == nil && len(plan.Junk) > 0 {
		minBytes := int64(max(0, cfg.Engine.MinVideoMB)) * 1024 * 1024
		cleanBelowMinSize := minBytes > 0 && strings.EqualFold(cfg.CategoryPipeline(plan.MediaType), config.PipelineClean)
		filtered := plan.Junk[:0]
		for _, jf := range plan.Junk {
			if jf.IsDir || (cleaner.IsVideo(jf.Name) && jf.Size >= minBytes) {
				plan.ProtectedFiles = append(plan.ProtectedFiles, jf)
				continue
			}
			if cleanBelowMinSize && jf.Size < minBytes && filepathExtLower(jf.Name) != ".strm" {
				filtered = append(filtered, jf)
				continue
			}
			if !plan.isSupersededSub(jf.ID) && isAlwaysProtectedFile(jf.Name) {
				plan.ProtectedFiles = append(plan.ProtectedFiles, jf)
				continue
			}
			filtered = append(filtered, jf)
		}
		plan.Junk = filtered
	}

	effectiveTargetDir, effectiveTargetDirMode := normalizeManualTargetDir(planOpts.OverrideTargetDir, planOpts.OverrideTargetDirMode)
	if !plan.NeedsReview && strings.TrimSpace(plan.MediaType) != "" && plan.OrganizeMode != config.OrganizeModeInplace && effectiveTargetDir == "" {
		cat, ok := cfg.CategoryByID(plan.MediaType)
		if !ok {
			cat = synthesizeFallbackCategory(plan.MediaType, cfg)
		}
		if strings.TrimSpace(categoryLibraryDirFallback(cfg, cat)) == "" {
			switch plan.MediaType {
			case mediaTypeJAV:
				return nil, plan, entry, errors.New("未配置日区目标库 (jav_library)")
			case mediaTypeCN:
				return nil, plan, entry, errors.New("未配置国产目标库 (cn_library)")
			default:
				return nil, plan, entry, fmt.Errorf("未配置分类 %q 的目标库目录", cat.Name)
			}
		}
	}

	reason := strings.TrimSpace(plan.ScrapeErr)
	if reason == "" {
		reason = strings.TrimSpace(plan.Reason)
	}
	if reason == "" && isJavScrapeCategory(cfg, plan.MediaType) && plan.Parsed.Confidence == "low" {
		reason = "低置信度番号，请人工复核"
	}
	rev := buildReviewItemFromPlan(backend, sourceDir, entry, routeHint, files, plan, reason)
	if existingRev != nil {
		if rev.ManualNumber == "" {
			rev.ManualNumber = preservedManualNum
		}
		if rev.ManualType == "" {
			rev.ManualType = preservedManualType
		}
		if rev.ManualTitle == "" {
			rev.ManualTitle = preservedManualTitle
		}
	}
	if effectiveTargetDir != "" {
		rev.ManualTargetDir = effectiveTargetDir
		rev.ManualTargetDirMode = effectiveTargetDirMode
	}
	if target.ForceRoute && routeHint != "mixed" {
		rev.ManualType = routeHint
	}
	rev.Status = "pending"
	return rev, plan, entry, nil
}

func configuredInboxRoutes(cfg config.AppConfig, routeFilter string) []inboxRouteSpec {
	var routes []inboxRouteSpec
	normFilter := strings.ToLower(strings.TrimSpace(routeFilter))
	wantAll := normFilter == "" || normFilter == "all"

	hasAnyLib := false
	for _, cat := range cfg.EnabledCategories() {
		if strings.TrimSpace(cat.LibraryDir) != "" {
			hasAnyLib = true
		}
		if strings.TrimSpace(cat.InboxDir) == "" || strings.TrimSpace(cat.LibraryDir) == "" {
			continue
		}
		if wantAll || normFilter == cat.ID {
			routes = append(routes, inboxRouteSpec{ref: cat.InboxDir, routeHint: cat.ID})
		}
	}

	if (wantAll || normFilter == "mixed") &&
		strings.TrimSpace(cfg.MixedInbox) != "" &&
		hasAnyLib {
		routes = append(routes, inboxRouteSpec{ref: cfg.MixedInbox, routeHint: "mixed"})
	}
	return routes
}

func inboxEntryGuess(name string, clf ClassificationResult, cfg config.AppConfig, aliases []cleaner.TitleAlias) (guessType, guessNumber, guessSuffix, guessCleanTitle string) {
	if clf.Ambiguous || strings.TrimSpace(clf.CategoryID) == "" {
		return "", "", "", ""
	}
	cat, ok := cfg.CategoryByID(clf.CategoryID)
	if !ok {
		cat = synthesizeFallbackCategory(clf.CategoryID, cfg)
	}
	maxLen := cfg.Jav.MaxTitleLen
	if maxLen <= 0 {
		maxLen = 60
	}
	switch strings.ToLower(strings.TrimSpace(cat.Pipeline)) {
	case config.PipelineScrape:
		if strings.EqualFold(strings.TrimSpace(cat.Scraper), config.ScraperTPDB) {
			cleaned := cleaner.CleanTitleWithOptions(name, maxLen, cfg.Words, cleaner.CleanOptions{
				NormalizeSimplified: cfg.Words.NormalizeSimplified,
				Aliases:             aliases,
			})
			return clf.CategoryID, "", "", cleaned
		}
		parsedWithCustom := clf.ParsedJAV
		parsedWithCustom.CustomSuffixes = jav.MatchCustomSuffixes(cfg.Jav.CustomSuffixTokens, name)
		return clf.CategoryID, parsedWithCustom.Number, jav.BuildSuffix(parsedWithCustom, cfg.Jav), ""
	case config.PipelineArchive:
		return clf.CategoryID, "", "", cleanArchiveName(name, cfg.Words, maxLen)
	default:
		cleaned := cleaner.CleanTitleWithOptions(name, maxLen, cfg.Words, cleaner.CleanOptions{
			NormalizeSimplified: cfg.Words.NormalizeSimplified,
			Aliases:             aliases,
		})
		return clf.CategoryID, "", "", cleaned
	}
}

func classifyChildKind(entry storage.Entry) string {
	if entry.IsDir {
		return "dir"
	}
	if cleaner.IsVideo(entry.Name) {
		return "video"
	}
	switch filepathExtLower(entry.Name) {
	case ".srt", ".ass", ".ssa", ".vtt", ".sub", ".idx":
		return "subtitle"
	case ".jpg", ".jpeg", ".png", ".webp", ".gif":
		return "image"
	default:
		return "other"
	}
}

func childSortRank(kind string) int {
	switch kind {
	case "dir":
		return 0
	case "video":
		return 1
	default:
		return 2
	}
}

func normalizeRouteHint(cfg config.AppConfig, raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "mixed" {
		return "mixed"
	}
	if cat, ok := cfg.CategoryByID(s); ok {
		return cat.ID
	}
	return "mixed"
}

func effectiveBackendName(cfg config.AppConfig, client storage.Client) string {
	if b := strings.TrimSpace(cfg.Backend); b != "" {
		return b
	}
	if client != nil {
		if b := strings.TrimSpace(client.BackendName()); b != "" {
			return b
		}
	}
	return config.BackendCD2
}

func normalizeSourceID(backend, id string) string {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return ""
	}
	if !isPathBasedBackend(backend) {
		return trimmed
	}
	s := strings.ReplaceAll(trimmed, `\`, "/")
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	cleaned := path.Clean(s)
	if cleaned == "." {
		return "/"
	}
	return cleaned
}

func resolveEffectiveRoute(cfg config.AppConfig, backend, sourceID, fallbackRoute string) string {
	fallback := normalizeRouteHint(cfg, fallbackRoute)
	normID := normalizeSourceID(backend, sourceID)
	if normID == "" {
		return fallback
	}
	isCD2 := isPathBasedBackend(backend)

	bestID := ""
	bestLen := -1
	for _, cat := range cfg.EnabledCategories() {
		if strings.TrimSpace(cat.InboxDir) == "" {
			continue
		}
		normInbox := normalizeSourceID(backend, cat.InboxDir)
		matched, matchLen := matchInboxRouteID(normID, normInbox, isCD2)
		if !matched {
			continue
		}
		if matchLen > bestLen || (matchLen == bestLen && cat.ID == fallback) {
			bestLen = matchLen
			bestID = cat.ID
		}
	}
	if bestID != "" {
		return bestID
	}
	return fallback
}

func matchInboxRouteID(normID, normInbox string, isCD2 bool) (bool, int) {
	if normInbox == "" {
		return false, 0
	}
	if normID == normInbox {
		return true, len(normInbox)
	}
	if isCD2 && normInbox != "/" && strings.HasPrefix(normID, normInbox+"/") {
		return true, len(normInbox)
	}
	return false, 0
}

func resolveTargetEffectiveRouteForTarget(ctx context.Context, client storage.Client, cfg config.AppConfig, target InboxTargetItem) string {
	if target.ForceRoute {
		return normalizeRouteHint(cfg, target.RouteHint)
	}
	backend := effectiveBackendName(cfg, client)
	sourceID := normalizeSourceID(backend, target.SourceID)
	return resolveTargetEffectiveRoute(ctx, client, cfg, sourceID, target.InboxRef, target.RouteHint)
}

func resolveTargetEffectiveRoute(ctx context.Context, client storage.Client, cfg config.AppConfig, sourceID, inboxRef, fallbackRoute string) string {
	backend := effectiveBackendName(cfg, client)
	route := resolveEffectiveRoute(cfg, backend, sourceID, fallbackRoute)
	if route != "mixed" {
		return route
	}
	if trimmedRef := strings.TrimSpace(inboxRef); trimmedRef != "" {
		if src, _ := articleRef(cfg, trimmedRef); src != nil {
			return "mixed"
		}
		if refRoute := resolveEffectiveRoute(cfg, backend, trimmedRef, "mixed"); refRoute != "mixed" {
			return refRoute
		}
		if client != nil && !isPathBasedBackend(client.BackendName()) {
			if refID, err := client.ResolveDir(ctx, trimmedRef); err == nil && strings.TrimSpace(refID) != "" {
				for _, cat := range cfg.EnabledCategories() {
					if strings.TrimSpace(cat.InboxDir) == "" {
						continue
					}
					if catID, err := client.ResolveDir(ctx, cat.InboxDir); err == nil && refID == catID {
						return cat.ID
					}
				}
			}
		}
	}
	return route
}

func isMixedSkippedEntry(normEntryID, normInboxID string, nonMixedReserved map[string]struct{}, isCD2 bool) bool {
	if normEntryID == "" || len(nonMixedReserved) == 0 {
		return false
	}
	for resID := range nonMixedReserved {
		if resID == "" || resID == normInboxID {
			continue
		}
		if normEntryID == resID {
			return true
		}
		if isCD2 && resID != "/" && strings.HasPrefix(normEntryID, resID+"/") {
			return true
		}
	}
	return false
}

func isReviewTerminalStatus(status string) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	return s == "approved" || s == "dismissed"
}

func targetDisplayName(target InboxTargetItem) string {
	if name := strings.TrimSpace(target.SourceName); name != "" {
		return name
	}
	if id := strings.TrimSpace(target.SourceID); id != "" {
		return id
	}
	return "未命名条目"
}

func effectiveReviewMediaType(item *db.ReviewItem) string {
	if item == nil {
		return ""
	}
	if eff := strings.ToLower(strings.TrimSpace(item.ManualType)); eff != "" {
		return eff
	}
	if eff := strings.ToLower(strings.TrimSpace(item.DetectedType)); eff != "" {
		return eff
	}
	return ""
}

func isPreparedPendingReview(item *db.ReviewItem) bool {
	if item == nil || !db.IsNonTerminalReviewStatus(item.Status) {
		return false
	}
	scraped := strings.TrimSpace(item.ScrapedJSON)
	if scraped != "" && scraped != "{}" {
		return true
	}
	return effectiveReviewMediaType(item) != "" && strings.TrimSpace(item.PreviewTargetDir) != ""
}

func isJavScrapeCategory(cfg config.AppConfig, mediaType string) bool {
	cat, ok := cfg.CategoryByID(mediaType)
	if !ok {
		return strings.EqualFold(strings.TrimSpace(mediaType), mediaTypeJAV)
	}
	return strings.EqualFold(cat.Pipeline, config.PipelineScrape) && !strings.EqualFold(cat.Scraper, config.ScraperTPDB)
}

func shouldReviewOnScrapeFail(cfg config.AppConfig, mediaType string, movie *metadata.Movie) bool {
	if movie != nil {
		return false
	}
	cat, ok := cfg.CategoryByID(mediaType)
	if !ok {
		return false
	}
	if !strings.EqualFold(cat.Pipeline, config.PipelineScrape) {
		return false
	}
	if strings.EqualFold(cat.Scraper, config.ScraperTPDB) && (!cfg.TPDB.Enabled || strings.TrimSpace(cfg.TPDB.APIKey) == "") {
		return false
	}
	return cfg.Scraper.OnScrapeFail == config.OnScrapeFailReview
}

func haltRemainingTargets(total, succeeded int, failed *int, errs *[]string) {
	haltRemainingTargetsWithCancel(total, succeeded, failed, errs, false)
}

func haltRemainingTargetsWithCancel(total, succeeded int, failed *int, errs *[]string, cancelled bool) {
	remaining := total - succeeded - *failed
	if remaining > 0 {
		*failed += remaining
		if cancelled {
			*errs = append(*errs, fmt.Sprintf("任务已取消，剩余 %d 项中止", remaining))
		} else {
			*errs = append(*errs, fmt.Sprintf("触发风控停机，剩余 %d 项中止", remaining))
		}
	}
}
