package scraper

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

func TestBuildEngineFromConfigExtractsProvidersPluginsAndTranslator(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Scraper.ProxyURL = "http://127.0.0.1:7890"
	cfg.Scraper.UserAgent = "KuraKeepTest/2.0"
	cfg.Scraper.TimeoutSec = 22
	cfg.Scraper.MaxConcurrency = 6
	cfg.Scraper.CooldownSec = 45
	cfg.Scraper.CacheTTLHours = 12
	cfg.Scraper.Providers["FANZA"] = config.ProviderConfig{
		Enabled:      true,
		BaseURL:      "https://dmm.example",
		APIKey:       "fanza-id",
		Token:        "legacy-secret",
		RateLimitRPS: 3.5,
		Extra:        map[string]string{"api_secret": "fanza-aff"},
	}
	cfg.Scraper.Providers["TPDB"] = config.ProviderConfig{
		Enabled: false,
		Token:   "tpdb-token-fallback",
	}
	cfg.TPDB = config.TPDBConfig{
		Enabled:    true,
		BaseURL:    "https://tpdb.example",
		TimeoutSec: 33,
	}
	cfg.Scraper.CustomPlugins = []config.CustomPluginConfig{
		{
			ID:             "my_plugin",
			Name:           "My Plugin",
			Enabled:        true,
			Kind:           "json_rule",
			BaseURL:        "https://plugin.example",
			URLTemplate:    "search?q={{number}}",
			AllowedDomains: []string{"plugin.example"},
			Rules: map[string]string{
				"detail_url":   "/detail/{{id}}",
				"results_path": "data.items",
				"title":        "json:title",
			},
			TimeoutSec: 12,
			MaxBytes:   1 << 20,
		},
		{
			ID:             "detail_plugin",
			Name:           "Detail Plugin",
			Enabled:        true,
			Kind:           "json_rule",
			BaseURL:        "https://plugin.example",
			AllowedDomains: []string{"plugin.example"},
			Rules: map[string]string{
				"detail_url": "/detail/{{id}}",
				"title":      "json:title",
			},
		},
	}
	cfg.Translator = config.TranslatorConfig{
		Enabled:          true,
		Provider:         config.TranslatorDeepLX,
		BaseURL:          "https://tr.example/translate",
		TargetLang:       "zh-CN",
		TranslateTitle:   true,
		TranslateSummary: true,
		TimeoutSec:       10,
	}

	cache := &MemoryCache{}
	eng, err := BuildEngineFromConfig(cfg, WithCache(cache))
	if err != nil {
		t.Fatalf("BuildEngineFromConfig error = %v", err)
	}
	ec := eng.Config()
	if ec.ProxyURL != "http://127.0.0.1:7890" || ec.UserAgent != "KuraKeepTest/2.0" {
		t.Fatalf("unexpected proxy/ua: %+v", ec)
	}
	if ec.Cache != cache || ec.CacheTTL != 12*time.Hour {
		t.Fatalf("cache not wired: %+v", ec)
	}
	if ec.Translator == nil || !ec.Translator.Enabled() {
		t.Fatalf("translator not wired")
	}
	fanza := ec.Providers["FANZA"]
	if fanza.APIKey != "fanza-id" || fanza.APISecret != "fanza-aff" || fanza.RateLimitRPS != 3.5 {
		t.Fatalf("unexpected FANZA settings: %+v", fanza)
	}
	tpdb := ec.Providers["TPDB"]
	if !tpdb.Enabled || tpdb.APIKey != "tpdb-token-fallback" || tpdb.BaseURL != "https://tpdb.example" || tpdb.TimeoutSec != 33 {
		t.Fatalf("unexpected TPDB settings: %+v", tpdb)
	}
	if len(ec.CustomPlugins) != 2 {
		t.Fatalf("expected 2 plugins, got %d", len(ec.CustomPlugins))
	}
	pl := ec.CustomPlugins[0]
	if pl.SearchURL != "https://plugin.example/search?q={{number}}" || pl.DetailURL != "https://plugin.example/detail/{{id}}" || pl.ResultsPath != "data.items" {
		t.Fatalf("unexpected plugin URLs/path: %+v", pl)
	}
	if _, has := pl.Rules["detail_url"]; has {
		t.Fatalf("meta rule keys should be stripped before plugins.New: %+v", pl.Rules)
	}
	// Must instantiate plugin without error.
	if _, err := eng.state("detail_plugin"); err != nil {
		t.Fatalf("instantiating built plugin failed: %v", err)
	}
}

func TestSharedEngineAndTranslatorCachingAndCloseIdle(t *testing.T) {
	var mu sync.Mutex
	closedConns := 0
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><title>404 Not Found</title></html>`))
	}))
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateClosed {
			mu.Lock()
			closedConns++
			mu.Unlock()
		}
	}
	srv.Start()
	defer srv.Close()

	cfg := config.DefaultConfig()
	cfg.Scraper.TimeoutSec = 10
	cfg.Scraper.Providers["AVBASE"] = config.ProviderConfig{Enabled: true, BaseURL: srv.URL, TimeoutSec: 5}
	cfg.Translator = config.TranslatorConfig{
		Enabled:          true,
		Provider:         config.TranslatorDeepLX,
		BaseURL:          srv.URL + "/tr",
		TargetLang:       "zh-CN",
		TranslateTitle:   true,
		TranslateSummary: false,
		TimeoutSec:       5,
	}

	cache1 := &MemoryCache{}
	cache2 := &MemoryCache{}

	e1, err := SharedEngineForConfig(cfg, cache1)
	if err != nil {
		t.Fatalf("SharedEngineForConfig e1: %v", err)
	}
	e2, err := SharedEngineForConfig(cfg, cache1)
	if err != nil {
		t.Fatalf("SharedEngineForConfig e2: %v", err)
	}
	if e1 != e2 {
		t.Fatalf("expected identical config+cache to reuse shared Engine instance")
	}

	// Unrelated config change must keep reusing the same shared Engine.
	cfgUnrelated := cfg.Clone()
	cfgUnrelated.Engine.PollSeconds = 999
	cfgUnrelated.Notify.Enabled = true
	e2b, err := SharedEngineForConfig(cfgUnrelated, cache1)
	if err != nil {
		t.Fatalf("SharedEngineForConfig e2b: %v", err)
	}
	if e2b != e1 {
		t.Fatalf("unrelated config change should not rebuild shared Engine")
	}

	// Distinct cache instances must not collide.
	eOtherCache, err := SharedEngineForConfig(cfg, cache2)
	if err != nil {
		t.Fatalf("SharedEngineForConfig eOtherCache: %v", err)
	}
	if eOtherCache == e1 {
		t.Fatalf("distinct Cache instances should not share Engine")
	}

	// Trigger an HTTP request on e1 so its transport holds an idle keep-alive connection.
	_ = e1.TestProvider(context.Background(), "AVBASE", "SSIS-001")

	// Changing scraper config must rebuild and call CloseIdleConnections on e1.
	cfgChanged := cfg.Clone()
	cfgChanged.Scraper.TimeoutSec = 11
	e3, err := SharedEngineForConfig(cfgChanged, cache1)
	if err != nil {
		t.Fatalf("SharedEngineForConfig e3: %v", err)
	}
	if e3 == e1 {
		t.Fatalf("changed scraper config must rebuild shared Engine")
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := closedConns
		mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			if n == 0 {
				t.Fatalf("expected superseded Engine idle connections to be closed")
			}
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// SharedTranslatorForConfig caching & invalidation.
	cfgDisabled := cfg.Clone()
	cfgDisabled.Translator.Enabled = false
	if tr := SharedTranslatorForConfig(cfgDisabled); tr != nil {
		t.Fatalf("disabled translator must return nil")
	}
	tr1 := SharedTranslatorForConfig(cfg)
	tr2 := SharedTranslatorForConfig(cfgUnrelated)
	if tr1 == nil || tr1 != tr2 {
		t.Fatalf("expected identical translator+proxy config to reuse SharedTranslatorForConfig")
	}
	cfgTrChanged := cfg.Clone()
	cfgTrChanged.Scraper.ProxyURL = "http://127.0.0.1:8888"
	tr3 := SharedTranslatorForConfig(cfgTrChanged)
	if tr3 == nil || tr3 == tr1 {
		t.Fatalf("changing ProxyURL must rebuild SharedTranslatorForConfig")
	}
}

func TestBuildEngineFromConfigPropagatesTranslateTimeout(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Translator.Enabled = true
	cfg.Translator.TimeoutSec = 45
	eng, err := BuildEngineFromConfig(cfg)
	if err != nil {
		t.Fatalf("BuildEngineFromConfig: %v", err)
	}
	if eng.cfg.TranslateTimeout != 45*time.Second {
		t.Fatalf("eng.cfg.TranslateTimeout = %v, want 45s", eng.cfg.TranslateTimeout)
	}
	mc := eng.mergerConfig([]string{"JAVDB"}, ScrapeOptions{})
	if mc.TranslateTimeout != 45*time.Second {
		t.Fatalf("mergerConfig.TranslateTimeout = %v, want 45s", mc.TranslateTimeout)
	}
}

func TestSharedTranslatorPropagatesCustomFieldsAndInvalidatesCache(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.Header.Get("X-Custom-Auth") != "tok-1" {
			http.Error(w, "bad custom request", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"res":{"text":"自定义翻译结果"}}`))
	}))
	defer srv.Close()

	cfg := config.DefaultConfig()
	cfg.Translator = config.TranslatorConfig{
		Enabled:            true,
		Provider:           config.TranslatorCustom,
		BaseURL:            srv.URL,
		TargetLang:         "zh-CN",
		TranslateTitle:     true,
		TimeoutSec:         5,
		CustomMethod:       "PUT",
		CustomHeaders:      map[string]string{"X-Custom-Auth": "tok-1"},
		CustomBodyTemplate: `{"input":"{{text}}"}`,
		CustomResponsePath: "res.text",
	}

	tr1 := SharedTranslatorForConfig(cfg)
	if tr1 == nil {
		t.Fatal("expected non-nil translator")
	}
	got, err := tr1.TranslateTitle(context.Background(), "Hello World", nil)
	if err != nil || got != "自定义翻译结果" {
		t.Fatalf("custom translator failed: got=%q err=%v", got, err)
	}

	cfg2 := cfg.Clone()
	cfg2.Translator.CustomResponsePath = "other.text"
	tr2 := SharedTranslatorForConfig(cfg2)
	if tr2 == nil || tr2 == tr1 {
		t.Fatal("changing CustomResponsePath must rebuild SharedTranslatorForConfig")
	}
}
