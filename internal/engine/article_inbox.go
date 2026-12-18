package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// Bound directory requests even when every category is empty. The next batch
// resumes within the current section page, route and ordered list of entries.
const articleDirectoryBatch = 16

type articleScanCursor struct {
	section int
	route   string
	after   string
}

// Duplicate display names can refer to distinct 115 categories.
func (r inboxRouteSpec) scanKey() string {
	if r.article != nil {
		return r.id
	}
	return r.routeHint + "\x00" + r.ref
}

func articleEntryKey(entry storage.Entry) string {
	return entry.Name + "\x00" + entry.ID
}

func sortArticleEntries(entries []storage.Entry) {
	slices.SortFunc(entries, func(a, b storage.Entry) int {
		if a.Name != b.Name {
			return strings.Compare(a.Name, b.Name)
		}
		return strings.Compare(a.ID, b.ID)
	})
}

// The two template levels are routing metadata, never a resource. Keep the
// readable ref for history and the actual leaf ID for 115 moves and rollback.
func articleInboxRoutes(ctx context.Context, client storage.Client, cfg config.AppConfig, reserved map[string]struct{}) ([]inboxRouteSpec, error) {
	routes, _, err := articleInboxPage(ctx, client, cfg, reserved, 0, false)
	return routes, err
}

// With opaque 115 CIDs, all section listings are needed to check whether a
// configured destination or ordinary inbox is itself an Article category.
func canPageArticleSections(cfg config.AppConfig, isCD2 bool) bool {
	if isCD2 {
		return true
	}
	byPath := func(ref string) bool { return ref == "" || strings.HasPrefix(ref, "/") }
	if !byPath(cfg.Article.Inbox) || !byPath(cfg.MixedInbox) {
		return false
	}
	for _, cat := range cfg.EnabledCategories() {
		if !byPath(cat.InboxDir) || !byPath(cat.LibraryDir) {
			return false
		}
	}
	return true
}

func articleInboxPage(ctx context.Context, client storage.Client, cfg config.AppConfig, reserved map[string]struct{}, start int, batch bool) ([]inboxRouteSpec, int, error) {
	if cfg.Article.Inbox == "" {
		return nil, 0, nil
	}
	if err := cfg.ValidateArticle(); err != nil {
		return nil, 0, err
	}
	root, err := client.ResolveDir(ctx, cfg.Article.Inbox)
	if err != nil {
		return nil, 0, err
	}
	isCD2 := client.BackendName() == config.BackendCD2
	reserve := func(id string) error {
		key := normalizeReservedID(id, isCD2)
		// Checking the CD2 root also rules out all reserved descendants.
		_, exact := reserved[key]
		if key == "" || key == "/" || key == "0" || exact || (id == root && isReservedDirEntry(key, true, reserved, isCD2)) {
			return fmt.Errorf("Article 目录 %s 无效或与其他收件箱、存放目录重叠", id)
		}
		reserved[key] = struct{}{}
		return nil
	}
	if err := reserve(root); err != nil {
		return nil, 0, err
	}
	sections, err := client.ListDir(ctx, root)
	if err != nil {
		return nil, 0, err
	}
	sections = slices.DeleteFunc(sections, func(s storage.Entry) bool {
		return !s.IsDir || !articleSegment(s.Name)
	})
	for _, section := range sections {
		if err := reserve(section.ID); err != nil {
			return nil, 0, err
		}
	}
	next := 0
	if batch {
		sortArticleEntries(sections)
		if canPageArticleSections(cfg, isCD2) && len(sections) > articleDirectoryBatch {
			if start >= len(sections) {
				start = 0
			}
			end := min(start+articleDirectoryBatch, len(sections))
			if end < len(sections) {
				next = end
			}
			sections = sections[start:end]
		}
	}
	var routes []inboxRouteSpec
	for _, section := range sections {
		categories, err := client.ListDir(ctx, section.ID)
		if err != nil {
			if !isStopRunError(err) && isNotFoundError(err) {
				continue
			}
			return nil, 0, err
		}
		if batch {
			sortArticleEntries(categories)
		}
		for _, category := range categories {
			if !category.IsDir || !articleSegment(category.Name) {
				continue
			}
			if err := reserve(category.ID); err != nil {
				return nil, 0, err
			}
			routes = append(routes, inboxRouteSpec{
				ref: joinDisplayPath(cfg.Article.Inbox, section.Name+"/"+category.Name),
				id:  category.ID, routeHint: "mixed",
				article: &articleSource{section: section.Name, category: category.Name},
			})
		}
	}
	return routes, next, nil
}

func articleSegment(name string) bool {
	name = strings.TrimSpace(name)
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\{}")
}

// Directory-browser selections on 115 may carry only a CID. Reconstruct the
// same source labels as automatic scans, and reserve both routing levels.
func (e *Engine) prepareInboxTargets(ctx context.Context, client storage.Client, cfg config.AppConfig, targets []InboxTargetItem) ([]InboxTargetItem, map[string]struct{}, error) {
	reserved, _ := e.resolveReservedDirsWithNonMixed(ctx, client, cfg)
	if cfg.Article.Inbox == "" {
		return targets, reserved, nil
	}
	routes, err := articleInboxRoutes(ctx, client, cfg, reserved)
	if err != nil {
		return nil, nil, err
	}
	byRef := make(map[string]inboxRouteSpec, len(routes)*2)
	for _, r := range routes {
		byRef[r.id], byRef[r.ref] = r, r
	}
	resolved := append([]InboxTargetItem(nil), targets...)
	for i, target := range resolved {
		ref := normalizeDisplaySlash(target.InboxRef)
		if client.BackendName() == config.BackendCD2 && target.SourceID != "" {
			ref = pathDirDisplay(target.SourceID)
		}
		if route, ok := byRef[ref]; ok {
			resolved[i].InboxRef = route.ref
			resolved[i].articleParent = route.id
		}
	}
	return resolved, reserved, nil
}

func (r inboxRouteSpec) resolveID(ctx context.Context, client storage.Client) (string, error) {
	if r.id != "" {
		return r.id, nil
	}
	return client.ResolveDir(ctx, r.ref)
}

func (r inboxRouteSpec) skipEntry(entry storage.Entry, inboxID string, reserved, nonMixed map[string]struct{}, isCD2 bool) bool {
	if isReservedDirEntry(entry.ID, entry.IsDir, reserved, isCD2) {
		return true
	}
	if r.article != nil {
		// Article can download standalone archives and images alongside videos.
		return !entry.IsDir && !cleaner.IsVideo(entry.Name)
	}
	return r.routeHint == "mixed" && isMixedSkippedEntry(entry.ID, inboxID, nonMixed, isCD2)
}

// Manual inbox selections carry the same display ref as the automatic scan.
func articleRef(cfg config.AppConfig, ref string) (*articleSource, error) {
	root := normalizeDisplaySlash(cfg.Article.Inbox)
	ref = normalizeDisplaySlash(ref)
	if root == "" || (ref != root && !strings.HasPrefix(ref, root+"/")) {
		return nil, nil
	}
	parts := strings.Split(strings.TrimPrefix(ref, root+"/"), "/")
	if ref == root || len(parts) != 2 || !articleSegment(parts[0]) || !articleSegment(parts[1]) {
		return nil, errors.New("请在 Article 板块和分类目录下选择单个作品")
	}
	return &articleSource{section: parts[0], category: parts[1]}, nil
}

type articleSubtreeMatch struct {
	article    *articleSource
	categoryID string
	inSubtree  bool
}

// resolveArticleSubtree unifies Article detection across display path prefixes,
// ancestor directory resolution (handling 115 CIDs vs display paths), and Article leaf IDs.
func (e *Engine) resolveArticleSubtree(
	ctx context.Context,
	client storage.Client,
	cfg config.AppConfig,
	sourceDirRef string,
	sourceParentID string,
	sourceID string,
) (articleSubtreeMatch, error) {
	if strings.TrimSpace(cfg.Article.Inbox) == "" {
		return articleSubtreeMatch{}, nil
	}
	if src, err := articleRef(cfg, sourceDirRef); err != nil {
		root := normalizeDisplaySlash(cfg.Article.Inbox)
		ref := normalizeDisplaySlash(sourceDirRef)
		if root != "" && strings.HasPrefix(ref, root+"/") {
			parts := strings.Split(strings.TrimPrefix(ref, root+"/"), "/")
			if len(parts) > 2 && articleSegment(parts[0]) && articleSegment(parts[1]) {
				var catID string
				if client != nil {
					catID, _ = client.ResolveDir(ctx, joinDisplayPath(root, parts[0]+"/"+parts[1]))
				}
				return articleSubtreeMatch{
					article:    &articleSource{section: parts[0], category: parts[1]},
					categoryID: catID,
					inSubtree:  true,
				}, nil
			}
		}
		return articleSubtreeMatch{inSubtree: true}, err
	} else if src != nil {
		var catID string
		if client != nil && strings.TrimSpace(sourceParentID) == "" {
			catID, _ = resolveSourceParent(ctx, client, cfg, sourceDirRef)
		}
		return articleSubtreeMatch{article: src, categoryID: catID, inSubtree: true}, nil
	}

	if client == nil {
		return articleSubtreeMatch{}, nil
	}
	isCD2 := isPathBasedBackend(client.BackendName())
	norm := func(id string) string { return normalizeReservedID(id, isCD2) }

	articleRootID, rootErr := client.ResolveDir(ctx, cfg.Article.Inbox)
	if rootErr != nil {
		if isStopRunError(rootErr) {
			return articleSubtreeMatch{}, rootErr
		}
		return articleSubtreeMatch{}, nil
	}
	normRootID := norm(articleRootID)

	ref := normalizeDisplaySlash(sourceDirRef)
	if strings.HasPrefix(ref, "/") && ref != "/" {
		if id, rErr := client.ResolveDir(ctx, ref); rErr == nil {
			if norm(id) == normRootID {
				return articleSubtreeMatch{inSubtree: true}, errors.New("请在 Article 板块和分类目录下选择单个作品")
			}
		} else if isStopRunError(rErr) {
			return articleSubtreeMatch{}, rErr
		}
		segs := strings.Split(strings.TrimPrefix(ref, "/"), "/")
		for i := len(segs) - 1; i >= 1; i-- {
			anc := "/" + strings.Join(segs[:i], "/")
			ancID, aErr := client.ResolveDir(ctx, anc)
			if aErr != nil {
				if isStopRunError(aErr) {
					return articleSubtreeMatch{}, aErr
				}
				continue
			}
			if norm(ancID) == normRootID {
				rem := segs[i:]
				if len(rem) < 2 || !articleSegment(rem[0]) || !articleSegment(rem[1]) {
					return articleSubtreeMatch{inSubtree: true}, errors.New("请在 Article 板块和分类目录下选择单个作品")
				}
				catID, _ := client.ResolveDir(ctx, anc+"/"+rem[0]+"/"+rem[1])
				return articleSubtreeMatch{
					article:    &articleSource{section: rem[0], category: rem[1]},
					categoryID: catID,
					inSubtree:  true,
				}, nil
			}
		}
		if isCD2 {
			// For path-based backends, a display path outside articleRootID cannot be inside Article
			// unless sourceParentID/sourceID points directly inside normRootID.
			pNorm := norm(sourceParentID)
			sNorm := norm(sourceID)
			if (pNorm == "" || (pNorm != normRootID && !strings.HasPrefix(pNorm, normRootID+"/"))) &&
				(sNorm == "" || (sNorm != normRootID && !strings.HasPrefix(sNorm, normRootID+"/"))) {
				return articleSubtreeMatch{}, nil
			}
		}
	}

	reserved := make(map[string]struct{})
	routes, rErr := articleInboxRoutes(ctx, client, cfg, reserved)
	if rErr != nil {
		if isStopRunError(rErr) {
			return articleSubtreeMatch{}, rErr
		}
		return articleSubtreeMatch{}, nil
	}
	candidates := make([]string, 0, 3)
	for _, raw := range []string{sourceParentID, sourceDirRef, sourceID} {
		if t := strings.TrimSpace(raw); t != "" {
			candidates = append(candidates, norm(t))
		}
	}
	for _, r := range routes {
		rid := norm(r.id)
		rref := normalizeDisplaySlash(r.ref)
		for _, c := range candidates {
			if c == rid || c == rref || (isCD2 && rid != "/" && strings.HasPrefix(c, rid+"/")) {
				return articleSubtreeMatch{article: r.article, categoryID: r.id, inSubtree: true}, nil
			}
		}
	}
	for _, c := range candidates {
		if c == normRootID {
			return articleSubtreeMatch{inSubtree: true}, errors.New("请在 Article 板块和分类目录下选择单个作品")
		}
		if _, isRes := reserved[c]; isRes {
			return articleSubtreeMatch{inSubtree: true}, errors.New("请在 Article 板块和分类目录下选择单个作品")
		}
	}
	return articleSubtreeMatch{}, nil
}

// Re-read the parent as 115 IDs can survive a move, and a CD2 path can now
// point to a different file. Single-file collection otherwise trusts the UI.
func readArticleEntry(ctx context.Context, client storage.Client, parentID string, expected storage.Entry) (storage.Entry, error) {
	children, err := client.ListDir(ctx, parentID)
	if err != nil {
		return storage.Entry{}, err
	}
	for _, child := range children {
		child.ID = normalizeSourceID(client.BackendName(), child.ID)
		if child.ID == expected.ID && child.IsDir == expected.IsDir && (expected.Name == "" || child.Name == expected.Name) {
			return child, nil
		}
	}
	return storage.Entry{}, errors.New("Article 来源已移动、改名或删除，请在收件箱重新扫描并预览")
}

func sameArticleFiles(previous, current []storage.Entry) bool {
	if len(previous) != len(current) {
		return false
	}
	// Listings can change order. Match every file, including sidecars, by
	// ID and the metadata that was shown when this review was prepared.
	byID := make(map[string]storage.Entry, len(previous))
	for _, file := range previous {
		byID[file.ID] = file
	}
	for _, file := range current {
		if old, ok := byID[file.ID]; !ok || file != old {
			return false
		}
		delete(byID, file.ID)
	}
	return true
}

// Recheck a manual selection before live write, including previously queued items.
// Manual operations take priority over the automated settle period; read-only previews
// never modify cloud files and skip live-write guards.
func (e *Engine) checkArticleDownload(ctx context.Context, client storage.Client, cfg config.AppConfig, item inboxWorkItem, files []storage.Entry, forLiveWrite bool) error {
	if !forLiveWrite {
		return nil
	}
	if articleIncomplete(item.entry, files) {
		return errors.New("Article 下载目录仍有临时文件，请在下载完成后重试")
	}
	snapshot, err := loadOfflineTaskSnapshot(ctx, client, cfg)
	if err != nil {
		return fmt.Errorf("Article 任务状态查询失败: %w", err)
	}
	if reason := snapshot.skipReason(effectiveBackendName(cfg, client), item); reason != "" {
		return errors.New(reason)
	}
	return nil
}

// A CID plus two labels is useful for display but isn't a 115 absolute path.
func resolveSourceParent(ctx context.Context, client storage.Client, cfg config.AppConfig, ref string) (string, error) {
	src, err := articleRef(cfg, ref)
	if err != nil {
		return "", err
	}
	if src == nil || client.BackendName() == config.BackendCD2 || strings.HasPrefix(cfg.Article.Inbox, "/") {
		return client.ResolveDir(ctx, ref)
	}
	id, err := client.ResolveDir(ctx, cfg.Article.Inbox)
	if err != nil {
		return "", err
	}
	for _, name := range []string{src.section, src.category} {
		entries, err := client.ListDir(ctx, id)
		if err != nil {
			return "", err
		}
		id = ""
		for _, entry := range entries {
			if entry.IsDir && entry.Name == name {
				if id != "" {
					return "", errors.New("Article 来源目录有重名，请检查目录")
				}
				id = entry.ID
			}
		}
		if id == "" {
			return "", errors.New("Article 来源目录已不存在，请刷新收件箱")
		}
	}
	return id, nil
}
