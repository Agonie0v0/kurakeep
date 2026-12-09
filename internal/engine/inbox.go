package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/ai"
	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/metatube"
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
	RefreshedAt int64        `json:"refreshed_at"`
	Inboxes     []InboxInfo  `json:"inboxes"`
	Items       []InboxEntry `json:"items"`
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
	Ref   string           `json:"ref"`
	Items []InboxChildItem `json:"items"`
}

// InboxTargetItem identifies a user-selected inbox entry for prepare, organize, or dismiss operations.
type InboxTargetItem struct {
	SourceID   string `json:"source_id"`
	SourceName string `json:"source_name"`
	InboxRef   string `json:"inbox_ref"`
	RouteHint  string `json:"route_hint"`
	IsDir      bool   `json:"is_dir"`
	Size       int64  `json:"size"`
	Mtime      int64  `json:"mtime"`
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
	OK       bool             `json:"ok"`
	Approved int              `json:"approved"`
	Failed   int              `json:"failed"`
	Records  []db.HistoryItem `json:"records"`
	Errors   []string         `json:"errors"`
}

type inboxRouteSpec struct {
	ref       string
	routeHint string
}

// ListInboxEntries performs a shallow, zero-recursion listing of configured inboxes matching routeFilter.
// It never calls storage.CollectResource, MetaTube, or AI.
func (e *Engine) ListInboxEntries(ctx context.Context, routeFilter string) (*InboxResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	normalizedFilter := strings.ToLower(strings.TrimSpace(routeFilter))
	switch normalizedFilter {
	case "", "all", "mixed", mediaTypeJAV, mediaTypeCN:
	default:
		return nil, fmt.Errorf("无效的 route 参数: %s", routeFilter)
	}

	cfg, err := e.db.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}

	nowUnix := e.nowFn().Unix()
	resp := &InboxResponse{
		Backend:     cfg.Backend,
		Configured:  cfg.Configured(),
		RefreshedAt: nowUnix,
		Inboxes:     []InboxInfo{},
		Items:       []InboxEntry{},
	}
	if !resp.Configured {
		return resp, nil
	}

	routes := configuredInboxRoutes(cfg, normalizedFilter)
	if len(routes) == 0 {
		return resp, nil
	}

	reviews, err := e.db.ListReviewItems(ctx, "all")
	if err != nil {
		return nil, err
	}
	reviewByKey := make(map[string]db.ReviewItem, len(reviews))
	for _, rev := range reviews {
		reviewByKey[rev.SourceKey] = rev
	}

	client, err := e.storageFactory(cfg)
	if err != nil {
		return nil, err
	}
	defer closeIfCloser(client)

	isCD2 := strings.EqualFold(client.BackendName(), config.BackendCD2)
	reserved := e.resolveReservedDirs(ctx, client, cfg)
	aliases := e.loadTitleAliases(ctx)

	seenInboxes := make(map[string]struct{}, len(routes))
	seenEntries := make(map[string]struct{})

	for _, r := range routes {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		inboxID, err := client.ResolveDir(ctx, r.ref)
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
			if isReservedDirEntry(entry.ID, entry.IsDir, reserved, isCD2) {
				continue
			}
			if _, dup := seenEntries[entry.ID]; dup {
				continue
			}
			seenEntries[entry.ID] = struct{}{}
			count++

			sourceKey := fmt.Sprintf("%s:%s:%s", cfg.Backend, r.routeHint, entry.ID)
			guessType, guessNumber, guessSuffix, guessCleanTitle := classifyInboxEntryGuessWithAliases(entry.Name, r.routeHint, cfg, aliases)
			settling := cfg.Engine.SettleMinutes > 0 &&
				entry.Mtime > 0 &&
				entry.Mtime > nowUnix-int64(cfg.Engine.SettleMinutes)*60

			item := InboxEntry{
				SourceKey:       sourceKey,
				SourceID:        entry.ID,
				SourceName:      entry.Name,
				InboxRef:        r.ref,
				InboxID:         inboxID,
				RouteHint:       r.routeHint,
				IsDir:           entry.IsDir,
				Size:            entry.Size,
				Mtime:           entry.Mtime,
				Settling:        settling,
				GuessType:       guessType,
				GuessNumber:     guessNumber,
				GuessSuffix:     guessSuffix,
				GuessCleanTitle: guessCleanTitle,
			}
			if rev, ok := reviewByKey[sourceKey]; ok {
				revCopy := rev
				item.ReviewID = revCopy.ID
				item.ReviewStatus = revCopy.Status
				item.Review = &revCopy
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

	return resp, nil
}

// ListInboxChildren lists immediate children (depth 1 only) inside ref without recursion.
func (e *Engine) ListInboxChildren(ctx context.Context, ref string) (*InboxChildrenResponse, error) {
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

	return &InboxChildrenResponse{
		Ref:   resolved,
		Items: items,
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

	mtClient := metatube.NewClientFromConfig(cfg.MetaTube)
	advisor := ai.NewAdvisorFromConfig(cfg.Ai)
	isCD2 := strings.EqualFold(client.BackendName(), config.BackendCD2)
	reserved := e.resolveReservedDirs(ctx, client, cfg)

	for _, target := range targets {
		displayName := targetDisplayName(target)
		if ctx.Err() != nil {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("%s: 任务已取消", displayName))
			haltRemainingTargets(len(targets), res.Prepared, &res.Failed, &res.Errors)
			break
		}

		rev, _, err := e.prepareTargetReview(ctx, client, cfg, mtClient, advisor, reserved, isCD2, target, liveScrape)
		if err != nil {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", displayName, err))
			var stopErr *storage.StopRunError
			if errors.As(err, &stopErr) {
				haltRemainingTargets(len(targets), res.Prepared, &res.Failed, &res.Errors)
				break
			}
			continue
		}

		res.Prepared++
		res.Items = append(res.Items, *rev)
	}

	res.OK = res.Failed == 0
	return res, nil
}

// OrganizeInboxItems executes selective organization for user-selected inbox entries using a shared Pacer.
func (e *Engine) OrganizeInboxItems(ctx context.Context, targets []InboxTargetItem, dryRun bool, liveScrape bool) (*InboxOrganizeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !e.runMu.TryLock() {
		return nil, ErrAlreadyRunning
	}
	defer e.runMu.Unlock()

	res := &InboxOrganizeResult{
		OK:      true,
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

	pacer := e.newPacer(cfg.Engine, dryRun, nil)
	mtClient := metatube.NewClientFromConfig(cfg.MetaTube)
	advisor := ai.NewAdvisorFromConfig(cfg.Ai)
	isCD2 := strings.EqualFold(client.BackendName(), config.BackendCD2)
	reserved := e.resolveReservedDirs(ctx, client, cfg)

	for _, target := range targets {
		displayName := targetDisplayName(target)
		if ctx.Err() != nil {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("%s: 任务已取消", displayName))
			haltRemainingTargets(len(targets), res.Approved, &res.Failed, &res.Errors)
			break
		}

		if strings.TrimSpace(target.SourceID) == "" {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("%s: 缺少 source_id", displayName))
			continue
		}
		if isReservedDirEntry(target.SourceID, target.IsDir, reserved, isCD2) {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("%s: 不能直接整理保留目录", displayName))
			continue
		}

		routeHint := normalizeRouteHint(target.RouteHint)
		sourceKey := fmt.Sprintf("%s:%s:%s", cfg.Backend, routeHint, target.SourceID)

		var revID int64
		existing, dbErr := e.db.GetReviewItemBySourceKey(ctx, sourceKey)
		if dbErr != nil && !errors.Is(dbErr, sql.ErrNoRows) {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", displayName, dbErr))
			continue
		}

		if isPreparedPendingReview(existing) {
			effType := effectiveReviewMediaType(existing)
			existingMovie, _ := unmarshalScrapedPayload(existing.ScrapedJSON)
			if effType == mediaTypeJAV && existingMovie == nil && cfg.MetaTube.OnScrapeFail == config.OnScrapeFailReview {
				res.Failed++
				res.Errors = append(res.Errors, fmt.Sprintf("%s: 刮削失败，已转入待确认队列", displayName))
				continue
			}
			revID = existing.ID
		} else {
			rev, plan, err := e.prepareTargetReview(ctx, client, cfg, mtClient, advisor, reserved, isCD2, target, liveScrape)
			if err != nil {
				res.Failed++
				res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", displayName, err))
				var stopErr *storage.StopRunError
				if errors.As(err, &stopErr) {
					haltRemainingTargets(len(targets), res.Approved, &res.Failed, &res.Errors)
					break
				}
				continue
			}
			if plan.MediaType == mediaTypeJAV && plan.Movie == nil && cfg.MetaTube.OnScrapeFail == config.OnScrapeFailReview {
				res.Failed++
				res.Errors = append(res.Errors, fmt.Sprintf("%s: 刮削失败，已转入待确认队列", displayName))
				continue
			}
			revID = rev.ID
		}

		hist, err := e.approveOneWithDeps(ctx, revID, dryRun, cfg, client, pacer)
		if err != nil {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", displayName, err))
			var stopErr *storage.StopRunError
			if errors.As(err, &stopErr) {
				haltRemainingTargets(len(targets), res.Approved, &res.Failed, &res.Errors)
				break
			}
			continue
		}

		res.Approved++
		res.Records = append(res.Records, *hist)
	}

	res.OK = res.Failed == 0
	return res, nil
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

	dismissed := 0
	for _, target := range targets {
		sourceID := strings.TrimSpace(target.SourceID)
		if sourceID == "" {
			continue
		}
		routeHint := normalizeRouteHint(target.RouteHint)
		sourceKey := fmt.Sprintf("%s:%s:%s", cfg.Backend, routeHint, sourceID)

		existing, err := e.db.GetReviewItemBySourceKey(ctx, sourceKey)
		if err == nil && existing != nil {
			if err := e.db.UpdateReviewItemStatus(ctx, existing.ID, "dismissed"); err != nil {
				return dismissed, err
			}
			dismissed++
			continue
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return dismissed, err
		}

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
	return e.db.UpdateReviewItemStatus(ctx, id, "pending")
}

func (e *Engine) prepareTargetReview(
	ctx context.Context,
	client storage.Client,
	cfg config.AppConfig,
	mtClient *metatube.Client,
	advisor *ai.Advisor,
	reserved map[string]struct{},
	isCD2 bool,
	target InboxTargetItem,
	liveScrape bool,
) (*db.ReviewItem, *resourcePlan, error) {
	sourceID := strings.TrimSpace(target.SourceID)
	if sourceID == "" {
		return nil, nil, errors.New("缺少 source_id")
	}
	if isReservedDirEntry(sourceID, target.IsDir, reserved, isCD2) {
		return nil, nil, errors.New("不能直接操作保留目录")
	}

	routeHint := normalizeRouteHint(target.RouteHint)
	entry := storage.Entry{
		ID:    sourceID,
		Name:  target.SourceName,
		IsDir: target.IsDir,
		Size:  target.Size,
		Mtime: target.Mtime,
	}

	files, err := storage.CollectResource(ctx, client, entry, storage.DefaultMaxCollectDepth)
	if err != nil {
		return nil, nil, err
	}

	aliases := e.loadTitleAliases(ctx)
	plan, err := buildResourcePlan(ctx, entry, files, routeHint, cfg, mtClient, advisor, planOptions{
		LiveScrape: liveScrape && cfg.MetaTube.Enabled,
		AllowAI:    true,
		Aliases:    aliases,
	})
	if err != nil {
		return nil, nil, err
	}
	if plan.NoVideo {
		return nil, plan, errors.New("未找到大于最小体积的视频文件")
	}
	if plan.MediaType == mediaTypeJAV && strings.TrimSpace(cfg.JavLibrary) == "" {
		return nil, plan, errors.New("未配置日区目标库 (jav_library)")
	}
	if plan.MediaType == mediaTypeCN && strings.TrimSpace(cfg.CnLibrary) == "" {
		return nil, plan, errors.New("未配置国产目标库 (cn_library)")
	}

	reason := plan.ScrapeErr
	if reason == "" && plan.MediaType == mediaTypeJAV && plan.Parsed.Confidence == "low" {
		reason = "低置信度番号，请人工复核"
	}
	rev := buildReviewItemFromPlan(cfg.Backend, target.InboxRef, entry, routeHint, files, plan, reason)
	rev.Status = "pending"
	if err := e.db.UpsertReviewItem(ctx, rev); err != nil {
		return nil, plan, err
	}
	return rev, plan, nil
}

func configuredInboxRoutes(cfg config.AppConfig, routeFilter string) []inboxRouteSpec {
	var routes []inboxRouteSpec
	wantAll := routeFilter == "" || routeFilter == "all"

	if (wantAll || routeFilter == "mixed") &&
		strings.TrimSpace(cfg.MixedInbox) != "" &&
		(strings.TrimSpace(cfg.JavLibrary) != "" || strings.TrimSpace(cfg.CnLibrary) != "") {
		routes = append(routes, inboxRouteSpec{ref: cfg.MixedInbox, routeHint: "mixed"})
	}
	if (wantAll || routeFilter == mediaTypeJAV) &&
		strings.TrimSpace(cfg.JavInbox) != "" &&
		strings.TrimSpace(cfg.JavLibrary) != "" {
		routes = append(routes, inboxRouteSpec{ref: cfg.JavInbox, routeHint: mediaTypeJAV})
	}
	if (wantAll || routeFilter == mediaTypeCN) &&
		strings.TrimSpace(cfg.CnInbox) != "" &&
		strings.TrimSpace(cfg.CnLibrary) != "" {
		routes = append(routes, inboxRouteSpec{ref: cfg.CnInbox, routeHint: mediaTypeCN})
	}
	return routes
}

func classifyInboxEntryGuess(name, routeHint string, cfg config.AppConfig) (guessType, guessNumber, guessSuffix, guessCleanTitle string) {
	return classifyInboxEntryGuessWithAliases(name, routeHint, cfg, nil)
}

func classifyInboxEntryGuessWithAliases(name, routeHint string, cfg config.AppConfig, aliases []cleaner.TitleAlias) (guessType, guessNumber, guessSuffix, guessCleanTitle string) {
	parsed := jav.ParseName(name)
	if routeHint == mediaTypeJAV || (routeHint == "mixed" && parsed.IsJAV) {
		return mediaTypeJAV, parsed.Number, jav.BuildSuffix(parsed, cfg.Jav), ""
	}
	maxLen := cfg.Jav.MaxTitleLen
	if maxLen <= 0 {
		maxLen = 60
	}
	cleaned := cleaner.CleanTitleWithOptions(name, maxLen, cfg.Words, cleaner.CleanOptions{
		NormalizeSimplified: cfg.Words.NormalizeSimplified,
		Aliases:             aliases,
	})
	return mediaTypeCN, "", "", cleaned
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

func normalizeRouteHint(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case mediaTypeJAV:
		return mediaTypeJAV
	case mediaTypeCN:
		return mediaTypeCN
	default:
		return "mixed"
	}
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
		return mediaTypeJAV
	}
	eff := strings.ToLower(strings.TrimSpace(item.ManualType))
	if eff == mediaTypeJAV || eff == mediaTypeCN {
		return eff
	}
	eff = strings.ToLower(strings.TrimSpace(item.DetectedType))
	if eff == mediaTypeJAV || eff == mediaTypeCN {
		return eff
	}
	return mediaTypeJAV
}

func isPreparedPendingReview(item *db.ReviewItem) bool {
	if item == nil || !strings.EqualFold(item.Status, "pending") {
		return false
	}
	scraped := strings.TrimSpace(item.ScrapedJSON)
	if scraped != "" && scraped != "{}" {
		return true
	}
	return effectiveReviewMediaType(item) == mediaTypeCN && strings.TrimSpace(item.PreviewTargetDir) != ""
}

func haltRemainingTargets(total, succeeded int, failed *int, errs *[]string) {
	remaining := total - succeeded - *failed
	if remaining > 0 {
		*failed += remaining
		*errs = append(*errs, fmt.Sprintf("触发风控停机，剩余 %d 项中止", remaining))
	}
}
