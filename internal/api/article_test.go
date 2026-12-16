package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

func TestArticleClassificationDraftAndInboxSettings(t *testing.T) {
	env := setupTestEnv(t, "article-test")
	const endpoint = "/api/article/classify"
	article := config.ArticleConfig{
		Inbox: "/downloads/article",
		Rules: []config.ArticleRule{{Section: "影像", Category: "甲组", Target: "cn"}},
	}
	sample := map[string]any{
		"section": "影像", "category": "甲组", "name": "Willow.mp4",
		"article":    article,
		"categories": []config.CategoryConfig{{ID: "cn", Enabled: true, LibraryDir: "/library/cn"}},
	}
	if resp, _ := env.doJSON(t, http.MethodPost, endpoint, sample); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated classification status = %d", resp.StatusCode)
	}
	env.login(t, "article-test")
	resp, raw := env.doJSON(t, http.MethodPost, endpoint, sample)
	result := decodeMap(t, raw)
	if resp.StatusCode != http.StatusOK || result["target"] != "cn" || result["reason"] == "" {
		t.Fatalf("draft classification status = %d, body = %s", resp.StatusCode, raw)
	}
	if cfg, err := env.db.LoadConfig(t.Context()); err != nil || cfg.Article.Inbox != "" || len(cfg.Article.Rules) != 0 || cfg.CnLibrary != "" {
		t.Fatalf("classification must not save the draft, err = %v", err)
	}

	resp, raw = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"article": article, "mixed_inbox": "/downloads/mixed", "cn_inbox": "/dedicated/cn", "cn_library": "/library/cn",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("saving Article settings returned %d, body = %s", resp.StatusCode, raw)
	}
	for _, inbox := range []string{"/", "0", "/downloads", "/downloads/mixed", "/dedicated/cn/child", "/library", "/library/cn/child", "/a/{section}/{category}"} {
		resp, raw = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{"article": config.ArticleConfig{Inbox: inbox}})
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("invalid inbox %q returned %d, body = %s", inbox, resp.StatusCode, raw)
		}
	}
	checkSaved := func(want config.ArticleConfig) {
		t.Helper()
		resp, raw := env.doJSON(t, http.MethodGet, "/api/config", nil)
		var cfg apiPublicAppConfig
		if err := json.Unmarshal(raw, &cfg); err != nil || resp.StatusCode != http.StatusOK || cfg.Article.Inbox != want.Inbox || !slices.Equal(cfg.Article.Rules, want.Rules) {
			t.Fatalf("saved Article settings = %+v, want %+v, err = %v", cfg.Article, want, err)
		}
	}
	checkSaved(article)
	article.Inbox = "" // Disabling discovery preserves the user's rules.
	if resp, raw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{"article": article}); resp.StatusCode != http.StatusOK {
		t.Fatalf("disabling Article returned %d, body = %s", resp.StatusCode, raw)
	}
	checkSaved(article)
}
