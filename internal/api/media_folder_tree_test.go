package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
)

func TestMediaFolderTreeMultiCategoryAndAnchors(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	ctx := context.Background()

	cfg, err := env.db.LoadConfig(ctx)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	cfg.Categories = []config.CategoryConfig{
		{ID: "jav", Name: "日区", Enabled: true, Pipeline: config.PipelineScrape, Scraper: config.ScraperBuiltin, LibraryDir: "/115open/kurakeep/media/日区"},
		{ID: "cn", Name: "国产", Enabled: true, Pipeline: config.PipelineClean, Scraper: config.ScraperNone, LibraryDir: "/115open/kurakeep/media/国产"},
	}
	cfg.Normalize()
	if err := env.db.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	// Seed multi-category nested folder structure with varied ingested_at and preview signals.
	seed := []*db.MediaItem{
		{
			ItemKey:    "tree:cn:sizu:1",
			RootID:     1,
			CategoryID: "cn",
			Title:      "丝足玩家-1",
			TargetDir:  "/115open/kurakeep/media/国产/丝足玩家",
			EmbyItemID: "emby-sizu-1",
			IngestedAt: 100,
		},
		{
			ItemKey:    "tree:cn:sizu:2",
			RootID:     1,
			CategoryID: "cn",
			Title:      "丝足玩家-2",
			TargetDir:  "/115open/kurakeep/media/国产/丝足玩家/",
			IngestedAt: 200,
		},
		{
			ItemKey:    "tree:cn:91tims:direct",
			RootID:     1,
			CategoryID: "cn",
			Title:      "91Tims-直属",
			TargetDir:  "/115open/kurakeep/media/国产/91Tims原版福利",
			HistoryID:  42,
			IngestedAt: 300,
		},
		{
			ItemKey:    "tree:cn:91tims:288:1",
			RootID:     1,
			CategoryID: "cn",
			Title:      "91Tims-288VIP-1",
			TargetDir:  "/115open/kurakeep/media/国产/91Tims原版福利/288VIP",
			EmbyItemID: "emby-288-1",
			IngestedAt: 400,
		},
		{
			ItemKey:    "tree:cn:91tims:288:2",
			RootID:     1,
			CategoryID: "cn",
			Title:      "91Tims-288VIP-2",
			TargetDir:  "/115open/kurakeep/media/国产/91Tims原版福利/288VIP",
			IngestedAt: 500,
		},
		{
			ItemKey:    "tree:jav:ssis001",
			RootID:     2,
			CategoryID: "jav",
			Number:     "SSIS-001",
			Title:      "SSIS-001",
			TargetDir:  "/115open/kurakeep/media/日区/SSIS-001",
			EmbyItemID: "emby-ssis-001",
			IngestedAt: 600,
		},
		{
			ItemKey:    "tree:empty:dir",
			RootID:     2,
			CategoryID: "jav",
			Title:      "无目录项",
			TargetDir:  "   ",
			IngestedAt: 700,
		},
	}
	for _, it := range seed {
		if err := env.db.UpsertMediaItem(ctx, it); err != nil {
			t.Fatalf("upsert %s: %v", it.ItemKey, err)
		}
	}

	// 1. mode=tree without parent or category_id: automatically skips /115open/kurakeep/media.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/media/folders?mode=tree", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("top-level tree status=%d body=%s", resp.StatusCode, raw)
	}
	var top db.MediaFolderTreeResult
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("unmarshal top tree: %v", err)
	}
	if top.Parent != "/115open/kurakeep/media" {
		t.Fatalf("expected implicit root /115open/kurakeep/media, got %q", top.Parent)
	}
	if len(top.Breadcrumbs) != 0 || top.DirectItemCount != 0 {
		t.Fatalf("expected empty breadcrumbs & 0 direct items at top level, got %+v", top)
	}
	if len(top.Items) != 2 {
		t.Fatalf("expected 2 top-level folders (国产, 日区), got %+v", top.Items)
	}
	cnNode := top.Items[0]
	javNode := top.Items[1]
	if cnNode.Name != "国产" || cnNode.Path != "/115open/kurakeep/media/国产" || cnNode.CategoryID != "cn" {
		t.Fatalf("unexpected first top node: %+v", cnNode)
	}
	if cnNode.Count != 5 || cnNode.DirectCount != 0 || cnNode.ChildFolderCount != 2 || !cnNode.HasChildren {
		t.Fatalf("unexpected cn counts: %+v", cnNode)
	}
	if len(cnNode.PreviewItems) != 4 {
		t.Fatalf("expected 4 preview items for cn (3 priority + 1 latest fallback), got %+v", cnNode.PreviewItems)
	}
	// Priority items (emby_item_id or history_id) must come before fallback items, newest first.
	if cnNode.PreviewItems[0].EmbyItemID != "emby-288-1" ||
		cnNode.PreviewItems[1].HistoryID != 42 ||
		cnNode.PreviewItems[2].EmbyItemID != "emby-sizu-1" ||
		cnNode.PreviewItems[3].ID != seed[4].ID {
		t.Fatalf("unexpected cn preview ordering: %+v", cnNode.PreviewItems)
	}

	if javNode.Name != "日区" || javNode.Path != "/115open/kurakeep/media/日区" || javNode.CategoryID != "jav" {
		t.Fatalf("unexpected second top node: %+v", javNode)
	}
	if javNode.Count != 1 || javNode.DirectCount != 0 || javNode.ChildFolderCount != 1 || !javNode.HasChildren {
		t.Fatalf("unexpected jav counts: %+v", javNode)
	}
	if len(javNode.PreviewItems) != 1 || javNode.PreviewItems[0].EmbyItemID != "emby-ssis-001" {
		t.Fatalf("unexpected jav previews: %+v", javNode.PreviewItems)
	}

	// 2. mode=tree with category_id=cn and no parent: anchors directly to /115open/kurakeep/media/国产.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/folders?mode=tree&category_id=cn", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cn tree status=%d body=%s", resp.StatusCode, raw)
	}
	var cnTop db.MediaFolderTreeResult
	if err := json.Unmarshal(raw, &cnTop); err != nil {
		t.Fatalf("unmarshal cnTop: %v", err)
	}
	if cnTop.Parent != "/115open/kurakeep/media/国产" || len(cnTop.Breadcrumbs) != 0 || cnTop.DirectItemCount != 0 {
		t.Fatalf("unexpected cnTop header: %+v", cnTop)
	}
	if len(cnTop.Items) != 2 {
		t.Fatalf("expected 2 folders under cn anchor, got %+v", cnTop.Items)
	}
	if cnTop.Items[0].Name != "91Tims原版福利" || cnTop.Items[0].Count != 3 || cnTop.Items[0].DirectCount != 1 || cnTop.Items[0].ChildFolderCount != 1 || !cnTop.Items[0].HasChildren {
		t.Fatalf("unexpected 91Tims node: %+v", cnTop.Items[0])
	}
	if cnTop.Items[1].Name != "丝足玩家" || cnTop.Items[1].Count != 2 || cnTop.Items[1].DirectCount != 2 || cnTop.Items[1].ChildFolderCount != 0 || cnTop.Items[1].HasChildren {
		t.Fatalf("unexpected 丝足玩家 node: %+v", cnTop.Items[1])
	}

	// 3. Drill down with parent=/115open/kurakeep/media/国产/91Tims原版福利 (global scope).
	q := url.Values{}
	q.Set("mode", "tree")
	q.Set("parent", "/115open/kurakeep/media/国产/91Tims原版福利")
	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/folders?"+q.Encode(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("drill down status=%d body=%s", resp.StatusCode, raw)
	}
	var drill db.MediaFolderTreeResult
	if err := json.Unmarshal(raw, &drill); err != nil {
		t.Fatalf("unmarshal drill: %v", err)
	}
	if drill.Parent != "/115open/kurakeep/media/国产/91Tims原版福利" || drill.DirectItemCount != 1 {
		t.Fatalf("unexpected drill parent/direct count: %+v", drill)
	}
	if len(drill.Items) != 1 || drill.Items[0].Name != "288VIP" || drill.Items[0].Count != 2 || drill.Items[0].DirectCount != 2 || drill.Items[0].HasChildren {
		t.Fatalf("unexpected drill children: %+v", drill.Items)
	}
	if len(drill.Breadcrumbs) != 2 ||
		drill.Breadcrumbs[0].Name != "国产" || drill.Breadcrumbs[0].Path != "/115open/kurakeep/media/国产" ||
		drill.Breadcrumbs[1].Name != "91Tims原版福利" || drill.Breadcrumbs[1].Path != "/115open/kurakeep/media/国产/91Tims原版福利" {
		t.Fatalf("unexpected global breadcrumbs: %+v", drill.Breadcrumbs)
	}

	// 4. Drill down inside category_id=cn: breadcrumbs skip the anchored 国产 root.
	q.Set("category_id", "cn")
	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/folders?"+q.Encode(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cn drill status=%d body=%s", resp.StatusCode, raw)
	}
	var cnDrill db.MediaFolderTreeResult
	if err := json.Unmarshal(raw, &cnDrill); err != nil {
		t.Fatalf("unmarshal cnDrill: %v", err)
	}
	if len(cnDrill.Breadcrumbs) != 1 || cnDrill.Breadcrumbs[0].Name != "91Tims原版福利" {
		t.Fatalf("unexpected cn breadcrumbs: %+v", cnDrill.Breadcrumbs)
	}

	// 5. Leaf folder returns non-null empty items slice, accurate direct_item_count, and full breadcrumbs.
	qLeaf := url.Values{}
	qLeaf.Set("mode", "tree")
	qLeaf.Set("parent", "/115open/kurakeep/media/国产/91Tims原版福利/288VIP")
	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/folders?"+qLeaf.Encode(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("leaf status=%d body=%s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), `"items":null`) || strings.Contains(string(raw), `"breadcrumbs":null`) {
		t.Fatalf("expected non-null arrays in leaf response, got %s", raw)
	}
	var leaf db.MediaFolderTreeResult
	if err := json.Unmarshal(raw, &leaf); err != nil {
		t.Fatalf("unmarshal leaf: %v", err)
	}
	if len(leaf.Items) != 0 || leaf.DirectItemCount != 2 || len(leaf.Breadcrumbs) != 3 || leaf.Breadcrumbs[2].Name != "288VIP" {
		t.Fatalf("unexpected leaf response: %+v", leaf)
	}
}

func TestMediaFolderTreeEdgeCases(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	ctx := context.Background()

	// 1. Empty library returns non-null empty slices.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/media/folders?mode=tree", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty tree status=%d body=%s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), `"items":null`) || strings.Contains(string(raw), `"breadcrumbs":null`) {
		t.Fatalf("expected non-null empty arrays, got %s", raw)
	}

	// 2. Single leaf directory (no anchors configured): base root stops at its parent so the leaf card stays visible.
	if err := env.db.UpsertMediaItem(ctx, &db.MediaItem{
		ItemKey:    "edge:lone:1",
		CategoryID: "cn",
		Title:      "唯一目录影片",
		TargetDir:  "/media/国产/丝足玩家",
		IngestedAt: 100,
	}); err != nil {
		t.Fatalf("upsert lone leaf: %v", err)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/folders?mode=tree", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("lone leaf tree status=%d body=%s", resp.StatusCode, raw)
	}
	var lone db.MediaFolderTreeResult
	if err := json.Unmarshal(raw, &lone); err != nil {
		t.Fatalf("unmarshal lone: %v", err)
	}
	if lone.Parent != "/media/国产" || len(lone.Items) != 1 || lone.Items[0].Name != "丝足玩家" || lone.Items[0].Path != "/media/国产/丝足玩家" || lone.Items[0].Count != 1 {
		t.Fatalf("expected lone leaf card under /media/国产, got %+v", lone)
	}

	// 3. Mixed-category items in the same directory clear category_id, and missing parent still produces navigable breadcrumbs.
	if err := env.db.UpsertMediaItem(ctx, &db.MediaItem{
		ItemKey:    "edge:lone:2",
		CategoryID: "jav",
		Title:      "混合分类影片",
		TargetDir:  "/media/国产/丝足玩家",
		IngestedAt: 200,
	}); err != nil {
		t.Fatalf("upsert mixed cat: %v", err)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/folders?mode=tree", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mixed cat tree status=%d body=%s", resp.StatusCode, raw)
	}
	var mixed db.MediaFolderTreeResult
	_ = json.Unmarshal(raw, &mixed)
	if len(mixed.Items) != 1 || mixed.Items[0].Count != 2 || mixed.Items[0].CategoryID != "" {
		t.Fatalf("expected mixed category_id to be empty, got %+v", mixed.Items)
	}

	qMissing := url.Values{}
	qMissing.Set("mode", "tree")
	qMissing.Set("parent", "/media/国产/丝足玩家/已清空子目录")
	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/folders?"+qMissing.Encode(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("missing parent status=%d body=%s", resp.StatusCode, raw)
	}
	var missing db.MediaFolderTreeResult
	_ = json.Unmarshal(raw, &missing)
	if len(missing.Items) != 0 || missing.DirectItemCount != 0 || len(missing.Breadcrumbs) != 2 ||
		missing.Breadcrumbs[0].Name != "丝足玩家" || missing.Breadcrumbs[1].Name != "已清空子目录" {
		t.Fatalf("unexpected missing parent response: %+v", missing)
	}

	// 4. Category anchor still wins even if an extra item exists outside the category LibraryDir.
	cfg, err := env.db.LoadConfig(ctx)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	cfg.Categories = []config.CategoryConfig{
		{ID: "cn", Name: "国产", Enabled: true, Pipeline: config.PipelineClean, Scraper: config.ScraperNone, LibraryDir: "/media/国产"},
	}
	cfg.Normalize()
	if err := env.db.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	if err := env.db.UpsertMediaItem(ctx, &db.MediaItem{
		ItemKey:    "edge:outside:cn",
		CategoryID: "cn",
		Title:      "外部旧片",
		TargetDir:  "/legacy/cn/旧片",
		IngestedAt: 300,
	}); err != nil {
		t.Fatalf("upsert outside cn: %v", err)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/folders?mode=tree&category_id=cn", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("anchored cn status=%d body=%s", resp.StatusCode, raw)
	}
	var anchored db.MediaFolderTreeResult
	_ = json.Unmarshal(raw, &anchored)
	if anchored.Parent != "/media/国产" || len(anchored.Items) != 1 || anchored.Items[0].Name != "丝足玩家" {
		t.Fatalf("expected cn category to anchor to /media/国产, got %+v", anchored)
	}

	// 5. Case-insensitive & backslash path merging + root_id scoping + direct items stopping single-chain descent.
	rootA := &db.LibraryRoot{
		Name:       "RootA",
		CategoryID: "cn",
		Backend:    "local",
		RootKind:   "library",
		RootPath:   "/rootA/国产",
	}
	if err := env.db.UpsertLibraryRoot(ctx, rootA); err != nil {
		t.Fatalf("upsert rootA: %v", err)
	}
	for _, it := range []*db.MediaItem{
		{ItemKey: "edge:win:1", RootID: rootA.ID, CategoryID: "cn", Title: "直属1", TargetDir: `\rootA\国产\`},
		{ItemKey: "edge:win:2", RootID: rootA.ID, CategoryID: "cn", Title: "子目录1", TargetDir: "/ROOTA/国产/SubOne"},
		{ItemKey: "edge:win:3", RootID: rootA.ID, CategoryID: "cn", Title: "子目录2", TargetDir: "/rootA/国产/subone/"},
	} {
		if err := env.db.UpsertMediaItem(ctx, it); err != nil {
			t.Fatalf("upsert %s: %v", it.ItemKey, err)
		}
	}
	qRoot := url.Values{}
	qRoot.Set("mode", "tree")
	qRoot.Set("root_id", strconv.FormatInt(rootA.ID, 10))
	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/folders?"+qRoot.Encode(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("root_id tree status=%d body=%s", resp.StatusCode, raw)
	}
	var rootRes db.MediaFolderTreeResult
	_ = json.Unmarshal(raw, &rootRes)
	if rootRes.DirectItemCount != 1 || len(rootRes.Items) != 1 || rootRes.Items[0].Count != 2 || rootRes.Items[0].DirectCount != 2 {
		t.Fatalf("expected merged case-insensitive child & direct_item_count=1 under rootA, got %+v", rootRes)
	}
}

func TestMediaFolderRecursiveFilterAndBoundary(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	ctx := context.Background()

	seed := []*db.MediaItem{
		{ItemKey: "rec:91:direct", CategoryID: "cn", Title: "91直属", TargetDir: "/media/国产/91"},
		{ItemKey: "rec:91:288:1", CategoryID: "cn", Title: "288VIP-1", TargetDir: "/media/国产/91/288VIP"},
		{ItemKey: "rec:91:288:2", CategoryID: "cn", Title: "288VIP-2", TargetDir: "/media/国产/91/288VIP/"},
		{ItemKey: "rec:91:deep", CategoryID: "cn", Title: "深层特典", TargetDir: "/media/国产/91/288VIP/特典"},
		{ItemKey: "rec:910:direct", CategoryID: "cn", Title: "910干扰", TargetDir: "/media/国产/910"},
		{ItemKey: "rec:910:sub", CategoryID: "cn", Title: "910子目录干扰", TargetDir: "/media/国产/910/sub"},
		{ItemKey: "rec:91_under", CategoryID: "cn", Title: "下划线目录", TargetDir: "/media/国产/91_special"},
		{ItemKey: "rec:91Xunder", CategoryID: "cn", Title: "通配符干扰", TargetDir: "/media/国产/91Xspecial"},
		{ItemKey: "rec:empty", CategoryID: "cn", Title: "空目录", TargetDir: "   "},
	}
	for _, it := range seed {
		if err := env.db.UpsertMediaItem(ctx, it); err != nil {
			t.Fatalf("upsert %s: %v", it.ItemKey, err)
		}
	}

	queryTotal := func(folder string, recursive string) int {
		t.Helper()
		q := url.Values{}
		q.Set("folder", folder)
		if recursive != "" {
			q.Set("folder_recursive", recursive)
		}
		resp, raw := env.doJSON(t, http.MethodGet, "/api/media/items?"+q.Encode(), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/media/items?%s status=%d body=%s", q.Encode(), resp.StatusCode, raw)
		}
		return int(decodeMap(t, raw)["total"].(float64))
	}

	// Default (omitted) and explicit folder_recursive=false only match direct items.
	if got := queryTotal("/media/国产/91", ""); got != 1 {
		t.Fatalf("expected 1 direct item when folder_recursive omitted, got %d", got)
	}
	if got := queryTotal("/media/国产/91", "false"); got != 1 {
		t.Fatalf("expected 1 direct item when folder_recursive=false, got %d", got)
	}

	// folder_recursive=true includes /media/国产/91 and all descendants, strictly excluding /media/国产/910*.
	if got := queryTotal("/media/国产/91", "true"); got != 4 {
		t.Fatalf("expected 4 recursive items under /media/国产/91 (excluding 910), got %d", got)
	}
	if got := queryTotal("/media/国产/91/", "true"); got != 4 {
		t.Fatalf("expected trailing slash to yield same 4 recursive items, got %d", got)
	}

	// Underscore in folder name must be escaped so LIKE never treats '_' as a wildcard.
	if got := queryTotal("/media/国产/91_special", "true"); got != 1 {
		t.Fatalf("expected 1 item for /media/国产/91_special (excluding 91Xspecial), got %d", got)
	}

	// Root "/" recursive matches all absolute target_dir items and ignores blank target_dir.
	if got := queryTotal("/", "true"); got != 8 {
		t.Fatalf("expected 8 recursive items under /, got %d", got)
	}
}

func TestMediaFoldersLegacyCompatibility(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	ctx := context.Background()

	for _, it := range []*db.MediaItem{
		{ItemKey: "compat:1", RootID: 1, CategoryID: "cn", Title: "A1", TargetDir: "/media/国产/合集A"},
		{ItemKey: "compat:2", RootID: 1, CategoryID: "cn", Title: "A2", TargetDir: "/media/国产/合集A/"},
		{ItemKey: "compat:3", RootID: 1, CategoryID: "cn", Title: "B1", TargetDir: "/media/国产/合集A/子目录"},
	} {
		if err := env.db.UpsertMediaItem(ctx, it); err != nil {
			t.Fatalf("upsert %s: %v", it.ItemKey, err)
		}
	}

	resp, raw := env.doJSON(t, http.MethodGet, "/api/media/folders", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("legacy folders status=%d body=%s", resp.StatusCode, raw)
	}
	var legacy struct {
		Items []db.MediaFolderSummary `json:"items"`
	}
	if err := json.Unmarshal(raw, &legacy); err != nil {
		t.Fatalf("unmarshal legacy folders: %v", err)
	}
	if len(legacy.Items) != 2 || legacy.Items[0].Path != "/media/国产/合集A" || legacy.Items[0].Count != 2 ||
		legacy.Items[1].Path != "/media/国产/合集A/子目录" || legacy.Items[1].Count != 1 {
		t.Fatalf("unexpected legacy folders payload: %+v", legacy.Items)
	}

	// Invalid root_id returns 400 in both legacy and tree modes.
	resp, _ = env.doJSON(t, http.MethodGet, "/api/media/folders?mode=tree&root_id=-1", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid root_id in tree mode, got %d", resp.StatusCode)
	}
}
