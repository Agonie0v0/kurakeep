package config

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

// Article renders {section}/{category} below this dedicated inbox. A blank
// inbox disables discovery without losing the user's mappings.
type ArticleConfig struct {
	Inbox string        `json:"inbox"`
	Rules []ArticleRule `json:"rules"`
}

type ArticleRule struct {
	Section  string `json:"section"`
	Category string `json:"category"`
	Target   string `json:"target"` // category ID or "review"
}

func (a *ArticleConfig) normalize() {
	a.Inbox = strings.TrimSpace(a.Inbox)
	if a.Rules == nil {
		a.Rules = []ArticleRule{}
	}
	for i := range a.Rules {
		r := &a.Rules[i]
		r.Section = strings.TrimSpace(r.Section)
		r.Category = strings.TrimSpace(r.Category)
		r.Target = strings.ToLower(strings.TrimSpace(r.Target))
	}
}

// ValidateArticle prevents an ordinary scan from treating a section or a
// category directory as one movie. Resolved IDs are also checked at runtime.
func (c AppConfig) ValidateArticle() error {
	if c.Article.Inbox == "" {
		return nil
	}
	clean := func(ref string) string {
		return path.Clean("/" + strings.ReplaceAll(strings.TrimSpace(ref), "\\", "/"))
	}
	root := clean(c.Article.Inbox)
	if root == "/" || root == "/0" || strings.ContainsAny(root, "{}") {
		return errors.New("请选择 Article 的专用目录，填写板块和分类上方的固定路径或 CID")
	}
	refs := []string{c.MixedInbox}
	for _, cat := range c.EffectiveCategories() {
		refs = append(refs, cat.InboxDir, cat.LibraryDir)
	}
	for _, ref := range refs {
		if ref == "" {
			continue
		}
		other := clean(ref)
		if other == "/" || other == "/0" || strings.HasPrefix(root+"/", other+"/") || strings.HasPrefix(other+"/", root+"/") {
			return fmt.Errorf("Article 目录需要与其他收件箱和存放目录分开，请检查 %s", ref)
		}
	}
	for i, rule := range c.Article.Rules {
		if (rule.Section == "" && rule.Category == "") || rule.Target == "" {
			return fmt.Errorf("Article 第 %d 条规则需要填写板块或分类，并选择目标", i+1)
		}
	}
	return nil
}
