package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/engine"
)

func TestArticleDirectoriesDraft(t *testing.T) {
	env := setupTestEnv(t, "article-test")
	const endpoint = "/api/article/directories"
	root := "/downloads/Article"
	env.ms.ensurePath(root + "/綜合區/甲組/作品目录")
	env.ms.ensurePath(root + "/x1080x-国产品牌/其他")
	env.ms.ensurePath(root + "/VR视频区/未分类")
	draft := map[string]any{
		"article": config.ArticleConfig{Inbox: root, Rules: []config.ArticleRule{
			{Section: "综合区", Category: "甲组", Target: "review"},
		}},
		"categories": []config.CategoryConfig{{ID: "cn", Enabled: true, LibraryDir: "/library/cn"}},
	}
	if resp, _ := env.doJSON(t, http.MethodPost, endpoint, draft); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated directory status = %d", resp.StatusCode)
	}
	env.login(t, "article-test")
	if resp, _ := env.doJSON(t, http.MethodPost, endpoint, draft); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unconfigured storage status = %d", resp.StatusCode)
	}
	cfg := config.DefaultConfig()
	cfg.Cd2Token, cfg.Cd2Address = "mock", "mock:1234"
	if err := env.db.SaveConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	resp, raw := env.doJSON(t, http.MethodPost, endpoint, draft)
	var got struct {
		Items []engine.ArticleDirectory `json:"items"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &got) != nil || len(got.Items) != 3 {
		t.Fatalf("directory status = %d, body = %s", resp.StatusCode, raw)
	}
	if item := got.Items[0]; item.Target != "" || item.Reason != "按文件识别" {
		t.Errorf("unexpected VR match: %+v", item)
	}
	if item := got.Items[1]; item.Target != "cn" || item.Reason != "" || item.MatchedRuleIndex != nil {
		t.Errorf("unexpected built-in match: %+v", item)
	}
	if item := got.Items[2]; item.Target != "" || item.Category != "甲組" || item.MatchedRuleIndex == nil || *item.MatchedRuleIndex != 0 {
		t.Errorf("missing exact review rule: %+v", item)
	}
	if saved, err := env.db.LoadConfig(t.Context()); err != nil || saved.Article.Inbox != "" || saved.CnLibrary != "" {
		t.Fatalf("reading directories must not save the draft: %v", err)
	}
}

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
