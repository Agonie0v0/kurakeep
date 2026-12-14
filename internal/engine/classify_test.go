package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/ai"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func testClassifyAllPresetsConfig() config.AppConfig {
	cfg := config.DefaultConfig()
	cfg.Categories = append(config.DefaultCategories(), config.CategoryPresets()...)
	cfg.Normalize()
	return cfg
}

func TestClassifyEntryPriorityAndBuiltins(t *testing.T) {
	cfg := testClassifyAllPresetsConfig()
	for i := range cfg.Categories {
		if cfg.Categories[i].ID == "western" {
			cfg.Categories[i].MatchRules.Keywords = []string{"custom-west"}
			cfg.Categories[i].MatchRules.Regex = `(?i)^CUSTOM-[0-9]+`
		}
	}
	cfg.Normalize()

	// Add a custom category with an invalid regex to ensure invalid patterns never panic.
	cfg.Categories = append(cfg.Categories, config.CategoryConfig{
		ID:       "badre",
		Name:     "BadRegex",
		Enabled:  true,
		Pipeline: config.PipelineArchive,
		MatchRules: config.CategoryMatchRule{
			Regex: "[unclosed",
		},
	})
	cfg.Normalize()

	ctx := context.Background()

	t.Run("manual override beats everything", func(t *testing.T) {
		res := ClassifyEntry(ctx, "SSIS-001.mp4", nil, "mixed", "cn", cfg, nil, false)
		if res.CategoryID != "cn" || res.Confidence != "manual" || res.Ambiguous {
			t.Fatalf("got %+v, want cn/manual", res)
		}
	})

	t.Run("explicit non-mixed routeHint", func(t *testing.T) {
		res := ClassifyEntry(ctx, "123456.mp4", nil, "western", "", cfg, nil, false)
		if res.CategoryID != "western" || res.Confidence != "route" || res.Ambiguous {
			t.Fatalf("got %+v, want western/route", res)
		}
	})

	t.Run("custom keyword overrides builtin jav", func(t *testing.T) {
		res := ClassifyEntry(ctx, "[custom-west] SSIS-001.mp4", nil, "mixed", "", cfg, nil, false)
		if res.CategoryID != "western" || res.Confidence != "keyword" {
			t.Fatalf("got %+v, want western/keyword", res)
		}
	})

	t.Run("custom regex matches case-insensitively", func(t *testing.T) {
		res := ClassifyEntry(ctx, "CUSTOM-9876 test.mp4", nil, "mixed", "", cfg, nil, false)
		if res.CategoryID != "western" || res.Confidence != "regex" {
			t.Fatalf("got %+v, want western/regex", res)
		}
	})

	t.Run("builtin jav", func(t *testing.T) {
		res := ClassifyEntry(ctx, "ABP-888 标题.mp4", []storage.Entry{{Name: "ABP-888.mp4"}}, "mixed", "", cfg, nil, false)
		if res.CategoryID != "jav" || res.Confidence != "builtin" || !res.ParsedJAV.IsJAV {
			t.Fatalf("got %+v, want jav/builtin", res)
		}
	})

	t.Run("builtin korean via hangul even when hanzi present", func(t *testing.T) {
		// Strip preset keywords to verify builtin Hangul detection directly.
		pureCfg := testClassifyAllPresetsConfig()
		for i := range pureCfg.Categories {
			if pureCfg.Categories[i].ID == "kr" {
				pureCfg.Categories[i].MatchRules.Keywords = nil
			}
		}
		pureCfg.Normalize()

		res := ClassifyEntry(ctx, "김지현 中文合集.mp4", nil, "mixed", "", pureCfg, nil, false)
		if res.CategoryID != "kr" || res.Confidence != "builtin" {
			t.Fatalf("got %+v, want kr/builtin", res)
		}
	})

	t.Run("builtin korean via platform keyword", func(t *testing.T) {
		pureCfg := testClassifyAllPresetsConfig()
		for i := range pureCfg.Categories {
			if pureCfg.Categories[i].ID == "kr" {
				pureCfg.Categories[i].MatchRules.Keywords = nil
			}
		}
		pureCfg.Normalize()

		res := ClassifyEntry(ctx, "PandaTV 20240501 1080p.mp4", nil, "mixed", "", pureCfg, nil, false)
		if res.CategoryID != "kr" || res.Confidence != "builtin" {
			t.Fatalf("got %+v, want kr/builtin", res)
		}
	})

	t.Run("builtin anime", func(t *testing.T) {
		pureCfg := testClassifyAllPresetsConfig()
		for i := range pureCfg.Categories {
			if pureCfg.Categories[i].ID == "anime" {
				pureCfg.Categories[i].MatchRules.Keywords = nil
			}
		}
		pureCfg.Normalize()

		res := ClassifyEntry(ctx, "[BunnyWalker] Episode 01.mp4", nil, "mixed", "", pureCfg, nil, false)
		if res.CategoryID != "anime" || res.Confidence != "builtin" {
			t.Fatalf("got %+v, want anime/builtin", res)
		}
	})

	t.Run("builtin western via studio, date pattern, and multi-word latin", func(t *testing.T) {
		cases := []string{
			"Brazzers - Hot Scene.mp4",
			"somesite.24.05.01.jane.doe.1080p.mp4",
			"Sunny Afternoon Adventure 1080p.mp4",
		}
		for _, name := range cases {
			res := ClassifyEntry(ctx, name, nil, "mixed", "", cfg, nil, false)
			if res.CategoryID != "western" || res.Confidence != "builtin" {
				t.Fatalf("%q: got %+v, want western/builtin", name, res)
			}
		}
	})

	t.Run("builtin cn", func(t *testing.T) {
		res := ClassifyEntry(ctx, "[91porn.com] 2025-02-14 深圳约拍实录 1080p.mp4", nil, "mixed", "", cfg, nil, false)
		if res.CategoryID != "cn" || res.Confidence != "builtin" {
			t.Fatalf("got %+v, want cn/builtin", res)
		}
	})

	t.Run("kana blocks cn builtin fallback", func(t *testing.T) {
		res := ClassifyEntry(ctx, "無修正 素人 タイトルあいう.mp4", nil, "mixed", "", cfg, nil, false)
		if res.CategoryID != "" || !res.Ambiguous {
			t.Fatalf("got %+v, want ambiguous when kana blocks cn", res)
		}
	})

	t.Run("fullwidth middle dot and dash do not block cn builtin", func(t *testing.T) {
		for _, name := range []string{
			"麻豆传媒・沈娜娜・新作特辑 1080p.mp4",
			"国产厂牌ー夏季合集.mp4",
		} {
			res := ClassifyEntry(ctx, name, nil, "mixed", "", cfg, nil, false)
			if res.CategoryID != "cn" || res.Confidence != "builtin" {
				t.Fatalf("%q: got %+v, want cn/builtin", name, res)
			}
		}
	})

	t.Run("ambiguous numeric or single-token filename is not forced into cn", func(t *testing.T) {
		for _, name := range []string{"123456.mp4", "video_1080p.mp4", "99887766"} {
			res := ClassifyEntry(ctx, name, []storage.Entry{{Name: "123456.mp4"}}, "mixed", "", cfg, nil, false)
			if res.CategoryID != "" || !res.Ambiguous {
				t.Fatalf("%q: got %+v, want empty Ambiguous=true", name, res)
			}
		}
	})
}

func TestClassifyEntryAICategoryFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": `{"ok": true, "category_id": "anime"}`,
					},
				},
			},
		})
	}))
	defer srv.Close()

	cfg := testClassifyAllPresetsConfig()
	cfg.Ai = config.AiConfig{
		Enabled: true,
		BaseURL: srv.URL,
		APIKey:  "test-key",
		Model:   "gpt-test",
	}
	advisor := ai.NewAdvisorFromConfig(cfg.Ai)

	res := ClassifyEntry(context.Background(), "999888777.mp4", nil, "mixed", "", cfg, advisor, true)
	if res.CategoryID != "anime" || res.Confidence != "ai" || !res.AiUsed || res.Ambiguous {
		t.Fatalf("got %+v, want anime/ai with AiUsed=true", res)
	}

	// Verify allowAI=false keeps it ambiguous instead of calling AI.
	resNoAI := ClassifyEntry(context.Background(), "999888777.mp4", nil, "mixed", "", cfg, advisor, false)
	if resNoAI.CategoryID != "" || !resNoAI.Ambiguous || resNoAI.AiUsed {
		t.Fatalf("allowAI=false: got %+v, want ambiguous", resNoAI)
	}
}
