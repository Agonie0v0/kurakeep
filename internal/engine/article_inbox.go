package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// The two template levels are routing metadata, never a resource. Keep the
// readable ref for history and the actual leaf ID for 115 moves and rollback.
func articleInboxRoutes(ctx context.Context, client storage.Client, cfg config.AppConfig, reserved map[string]struct{}) ([]inboxRouteSpec, error) {
	if cfg.Article.Inbox == "" {
		return nil, nil
	}
	if err := cfg.ValidateArticle(); err != nil {
		return nil, err
	}
	root, err := client.ResolveDir(ctx, cfg.Article.Inbox)
	if err != nil {
		return nil, err
	}
	isCD2 := client.BackendName() == config.BackendCD2
	reserve := func(id string) error {
		key := normalizeReservedID(id, isCD2)
		if key == "" || key == "/" || key == "0" || isReservedDirEntry(key, true, reserved, isCD2) {
			return fmt.Errorf("Article 目录 %s 无效或与其他收件箱、存放目录重叠", id)
		}
		reserved[key] = struct{}{}
		return nil
	}
	if err := reserve(root); err != nil {
		return nil, err
	}
	sections, err := client.ListDir(ctx, root)
	if err != nil {
		return nil, err
	}
	var routes []inboxRouteSpec
	for _, section := range sections {
		if !section.IsDir || !articleSegment(section.Name) {
			continue
		}
		if err := reserve(section.ID); err != nil {
			return nil, err
		}
		categories, err := client.ListDir(ctx, section.ID)
		if err != nil {
			return nil, err
		}
		for _, category := range categories {
			if !category.IsDir || !articleSegment(category.Name) {
				continue
			}
			if err := reserve(category.ID); err != nil {
				return nil, err
			}
			routes = append(routes, inboxRouteSpec{
				ref: joinDisplayPath(cfg.Article.Inbox, section.Name+"/"+category.Name),
				id:  category.ID, routeHint: "mixed",
				article: &articleSource{section: section.Name, category: category.Name},
			})
		}
	}
	return routes, nil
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

// Recheck a manual selection before approval, including previously queued items.
func (e *Engine) checkArticleDownload(ctx context.Context, client storage.Client, cfg config.AppConfig, item inboxWorkItem, files []storage.Entry) error {
	if articleIncomplete(item.entry, files) {
		return errors.New("Article 下载目录仍有临时文件，请在下载完成后重试")
	}
	if settled, msg := e.checkSettling(item.entry, files, cfg.Engine.SettleMinutes); !settled {
		return errors.New(msg)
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
