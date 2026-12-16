package engine

import (
	"context"
	"sort"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

// ArticleDirectory previews one real {section}/{category} pair. Directory hints
// are provisional: number, title and metadata checks happen per work.
type ArticleDirectory struct {
	Section          string `json:"section"`
	Category         string `json:"category"`
	Target           string `json:"target"`
	Reason           string `json:"reason"`
	MatchedRuleIndex *int   `json:"matched_rule_index,omitempty"`
}

// ListArticleDirectories reads only the two routing levels, on explicit request.
func (e *Engine) ListArticleDirectories(ctx context.Context, cfg config.AppConfig) ([]ArticleDirectory, error) {
	client, err := e.NewStorageClient(cfg)
	if err != nil {
		return nil, err
	}
	defer closeIfCloser(client)
	routes, err := articleInboxRoutes(ctx, client, cfg, make(map[string]struct{}))
	if err != nil {
		return nil, err
	}
	items := make([]ArticleDirectory, 0, len(routes))
	for _, route := range routes {
		src := *route.article
		match := matchArticlePath(src, cfg.Article.Rules)
		item := ArticleDirectory{
			Section: src.section, Category: src.category, Target: match.target,
			Reason: match.reason, MatchedRuleIndex: match.exactRule,
		}
		if item.Target != "" {
			cat, ok := cfg.CategoryByID(item.Target)
			switch {
			case !ok || !cat.Enabled:
				item.Reason = "目标分类未启用"
			case cat.LibraryDir == "":
				item.Reason = "缺少存放目录"
			case cat.Scraper == config.ScraperTPDB && (!cfg.TPDB.Enabled || cfg.TPDB.APIKey == ""):
				item.Reason = "需要 TPDB 密钥"
			case cat.Scraper == config.ScraperMetaTube:
				item.Reason = "需核对番号"
			}
		} else if item.Reason == "" {
			item.Reason = "按文件识别"
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Section != items[j].Section {
			return items[i].Section < items[j].Section
		}
		return items[i].Category < items[j].Category
	})
	return items, nil
}
