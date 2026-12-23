package api

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/nfo"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/scraper/plugins"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
	"github.com/Agonie0v0/kurakeep/internal/tpdb"
	"github.com/Agonie0v0/kurakeep/internal/translator"
)

const (
	scraperImageTimeout       = 15 * time.Second
	scraperImgCacheMaxItems   = 128
	scraperImgCacheMaxBytes   = 32 << 20
	scraperImgCacheMaxItemCap = 8 << 20
	scraperImgNegCacheTTL     = 5 * time.Minute
	scraperImgNegCacheMax     = 256
)

type scraperImgCacheEntry struct {
	key         string
	data        []byte
	contentType string
}

type scraperImgNegEntry struct {
	err       error
	expiresAt time.Time
}

type scraperImgFlight struct {
	done        chan struct{}
	data        []byte
	contentType string
	err         error
}

func (s *Server) invalidateScraperImageCache() {
	s.scraperImgMu.Lock()
	s.scraperImgEpoch++
	s.scraperImgCache = nil
	s.scraperImgLRU = nil
	s.scraperImgBytes = 0
	s.scraperImgNegCache = nil
	s.scraperImgMu.Unlock()
}

func (s *Server) lookupScraperImageNegCacheLocked(key string) (error, bool) {
	if s.scraperImgNegCache == nil {
		return nil, false
	}
	ent, ok := s.scraperImgNegCache[key]
	if !ok {
		return nil, false
	}
	if time.Now().After(ent.expiresAt) {
		delete(s.scraperImgNegCache, key)
		return nil, false
	}
	return ent.err, true
}

func (s *Server) storeScraperImageNegCacheLocked(key string, err error) {
	if err == nil {
		return
	}
	now := time.Now()
	if s.scraperImgNegCache == nil {
		s.scraperImgNegCache = make(map[string]scraperImgNegEntry)
	}
	if len(s.scraperImgNegCache) >= scraperImgNegCacheMax {
		for k, v := range s.scraperImgNegCache {
			if now.After(v.expiresAt) {
				delete(s.scraperImgNegCache, k)
			}
		}
		if len(s.scraperImgNegCache) >= scraperImgNegCacheMax {
			for k := range s.scraperImgNegCache {
				delete(s.scraperImgNegCache, k)
				break
			}
		}
	}
	s.scraperImgNegCache[key] = scraperImgNegEntry{
		err:       err,
		expiresAt: now.Add(scraperImgNegCacheTTL),
	}
}

func (s *Server) lookupScraperImageCacheLocked(key string) ([]byte, string, bool) {
	if s.scraperImgCache == nil || s.scraperImgLRU == nil {
		return nil, "", false
	}
	elem, ok := s.scraperImgCache[key]
	if !ok {
		return nil, "", false
	}
	s.scraperImgLRU.MoveToFront(elem)
	ent := elem.Value.(*scraperImgCacheEntry)
	return ent.data, ent.contentType, true
}

func (s *Server) storeScraperImageCacheLocked(key string, data []byte, ct string) {
	if len(data) == 0 || len(data) > scraperImgCacheMaxItemCap {
		return
	}
	if s.scraperImgCache == nil {
		s.scraperImgCache = make(map[string]*list.Element)
	}
	if s.scraperImgLRU == nil {
		s.scraperImgLRU = list.New()
	}
	if elem, ok := s.scraperImgCache[key]; ok {
		ent := elem.Value.(*scraperImgCacheEntry)
		s.scraperImgBytes -= int64(len(ent.data))
		ent.data = data
		ent.contentType = ct
		s.scraperImgBytes += int64(len(data))
		s.scraperImgLRU.MoveToFront(elem)
	} else {
		elem := s.scraperImgLRU.PushFront(&scraperImgCacheEntry{
			key:         key,
			data:        data,
			contentType: ct,
		})
		s.scraperImgCache[key] = elem
		s.scraperImgBytes += int64(len(data))
	}

	for (len(s.scraperImgCache) > scraperImgCacheMaxItems || s.scraperImgBytes > scraperImgCacheMaxBytes) && s.scraperImgLRU.Len() > 0 {
		back := s.scraperImgLRU.Back()
		if back == nil {
			break
		}
		ent := back.Value.(*scraperImgCacheEntry)
		s.scraperImgLRU.Remove(back)
		delete(s.scraperImgCache, ent.key)
		s.scraperImgBytes -= int64(len(ent.data))
	}
}

func writeScraperImageOK(w http.ResponseWriter, data []byte, _ string) {
	if !writeSafeImageResponse(w, data, "private, max-age=86400") {
		writeError(w, http.StatusUnsupportedMediaType, "不支持的非栅格图片格式")
	}
}

type scraperProviderItem struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Kind           string  `json:"kind"` // builtin | custom_plugin
	Enabled        bool    `json:"enabled"`
	BaseURL        string  `json:"base_url"`
	DefaultBaseURL string  `json:"default_base_url,omitempty"`
	APIKeySet      bool    `json:"api_key_set"`
	TokenSet       bool    `json:"token_set"`
	CookieSet      bool    `json:"cookie_set"`
	TimeoutSec     int     `json:"timeout_sec"`
	RateLimitRPS   float64 `json:"rate_limit_rps"`
	PluginType     string  `json:"plugin_type,omitempty"`
}

func (s *Server) handleListScraperProviders(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	defaults := config.DefaultBuiltinProviders()
	provs := cfg.Scraper.Providers
	if len(provs) == 0 {
		provs = defaults
	}

	seen := make(map[string]bool)
	items := make([]scraperProviderItem, 0, len(provs)+len(cfg.Scraper.CustomPlugins))
	addBuiltin := func(id string) {
		up := strings.ToUpper(strings.TrimSpace(id))
		if up == "" || seen[up] {
			return
		}
		p, ok := provs[up]
		if !ok {
			if def, isDef := defaults[up]; isDef {
				p = def
			} else {
				return
			}
		}
		seen[up] = true
		items = append(items, scraperProviderItem{
			ID:             up,
			Name:           up,
			Kind:           "builtin",
			Enabled:        p.Enabled,
			BaseURL:        p.BaseURL,
			DefaultBaseURL: defaults[up].BaseURL,
			APIKeySet:      strings.TrimSpace(p.APIKey) != "",
			TokenSet:       strings.TrimSpace(p.Token) != "",
			CookieSet:      strings.TrimSpace(p.Cookie) != "",
			TimeoutSec:     p.TimeoutSec,
			RateLimitRPS:   p.RateLimitRPS,
		})
	}

	for _, id := range cfg.Scraper.ProviderPriority {
		addBuiltin(id)
	}
	var remaining []string
	for id := range provs {
		if !seen[strings.ToUpper(strings.TrimSpace(id))] {
			remaining = append(remaining, strings.ToUpper(strings.TrimSpace(id)))
		}
	}
	for id := range defaults {
		if !seen[id] {
			remaining = append(remaining, id)
		}
	}
	sort.Strings(remaining)
	for _, id := range remaining {
		addBuiltin(id)
	}

	for _, pl := range cfg.Scraper.CustomPlugins {
		up := strings.ToUpper(strings.TrimSpace(pl.ID))
		if up == "" || seen[up] {
			continue
		}
		seen[up] = true
		items = append(items, scraperProviderItem{
			ID:         pl.ID,
			Name:       firstNonEmptyStr(pl.Name, pl.ID),
			Kind:       "custom_plugin",
			Enabled:    pl.Enabled,
			BaseURL:    pl.BaseURL,
			TimeoutSec: pl.TimeoutSec,
			PluginType: pl.Kind,
		})
	}

	defAppCfg := config.DefaultConfig()
	defPub := defAppCfg.ToPublic()
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":           cfg.Scraper.Enabled,
		"provider_priority": nonNilStrings(cfg.Scraper.ProviderPriority),
		"providers":         items,
		"custom_plugins":    cfg.ToPublic().Scraper.CustomPlugins,
		"defaults": map[string]any{
			"provider_priority": defPub.Scraper.ProviderPriority,
			"providers":         defPub.Scraper.Providers,
		},
	})
}

func testProvidersBatch(ctx context.Context, eng *scraper.Engine, names []string, sample string) []scraper.ProviderTestResult {
	results := make([]scraper.ProviderTestResult, len(names))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func(idx int, prov string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[idx] = scraper.ProviderTestResult{
					Provider: prov,
					OK:       false,
					Message:  ctx.Err().Error(),
				}
				return
			}
			results[idx] = eng.TestProvider(ctx, prov, sample)
		}(i, name)
	}
	wg.Wait()
	return results
}

func (s *Server) recordScraperLog(level, format string, args ...any) {
	if s == nil || s.db == nil {
		return
	}
	entry := &db.LogEntry{
		Ts:      time.Now().Unix(),
		Level:   level,
		Module:  "scraper",
		Message: fmt.Sprintf(format, args...),
	}
	if err := s.db.InsertLog(context.Background(), entry); err == nil {
		if s.engine != nil && s.engine.Hub() != nil {
			s.engine.Hub().PublishLog(*entry)
		}
	}
}

func redactScraperProxyURL(msg, proxyRaw string) string {
	proxy := strings.TrimSpace(proxyRaw)
	if proxy == "" || msg == "" {
		return msg
	}
	if u, err := url.Parse(proxy); err == nil && u.User != nil {
		msg = strings.ReplaceAll(msg, u.String(), u.Redacted())
		msg = strings.ReplaceAll(msg, u.User.String()+"@", "***@")
		if pw, ok := u.User.Password(); ok && pw != "" {
			msg = strings.ReplaceAll(msg, pw, "***")
			msg = strings.ReplaceAll(msg, url.QueryEscape(pw), "***")
		}
		return msg
	}
	if sep := strings.Index(proxy, "://"); sep >= 0 {
		rest := proxy[sep+3:]
		if at := strings.IndexByte(rest, '@'); at >= 0 {
			slash := strings.IndexByte(rest, '/')
			if slash < 0 || at < slash {
				redacted := proxy[:sep+3] + "***@" + rest[at+1:]
				msg = strings.ReplaceAll(msg, proxy, redacted)
				userinfo := rest[:at]
				msg = strings.ReplaceAll(msg, userinfo+"@", "***@")
				if _, pw, ok := strings.Cut(userinfo, ":"); ok && pw != "" {
					msg = strings.ReplaceAll(msg, pw, "***")
				}
			}
		}
	}
	return msg
}

func sanitizeCrossOriginSensitiveMap(patchMap *map[string]string, savedMap, appliedMap map[string]string) (map[string]string, bool) {
	blocked := false
	if patchMap == nil {
		cleaned := make(map[string]string, len(appliedMap))
		for k, v := range appliedMap {
			if isSensitivePluginHeaderKey(k) {
				if strings.TrimSpace(v) != "" {
					blocked = true
				}
				continue
			}
			cleaned[k] = v
		}
		if len(cleaned) == 0 {
			return nil, blocked
		}
		return cleaned, blocked
	}
	cleaned := make(map[string]string, len(*patchMap))
	for k, rawVal := range *patchMap {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		if !isSensitivePluginHeaderKey(key) {
			cleaned[key] = rawVal
			continue
		}
		trimmed := strings.TrimSpace(rawVal)
		if trimmed == "" || trimmed == secretClearSentinel {
			continue
		}
		savedVal, hasSavedVal := findHeaderCaseInsensitive(savedMap, key)
		if strings.Contains(trimmed, "••••") || (hasSavedVal && trimmed == config.MaskSecret(savedVal)) {
			blocked = true
			continue
		}
		cleaned[key] = rawVal
	}
	if len(cleaned) == 0 {
		return nil, blocked
	}
	return cleaned, blocked
}

func (s *Server) handleTestScraper(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider   string                                 `json:"provider"`
		Sample     string                                 `json:"sample"`
		Scraper    *config.ScraperConfigPatch             `json:"scraper"`
		TPDB       *config.TPDBConfigPatch                `json:"tpdb"`
		ProxyURL   *string                                `json:"proxy_url"`
		TimeoutSec *int                                   `json:"timeout_sec"`
		Providers  *map[string]config.ProviderConfigPatch `json:"providers"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	ctx := r.Context()
	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	testCfg := cfg.Clone()
	patch := config.AppConfigPatch{
		Scraper: req.Scraper,
		TPDB:    req.TPDB,
	}
	if req.ProxyURL != nil || req.TimeoutSec != nil || req.Providers != nil {
		if patch.Scraper == nil {
			patch.Scraper = &config.ScraperConfigPatch{}
		}
		if req.ProxyURL != nil {
			patch.Scraper.ProxyURL = req.ProxyURL
		}
		if req.TimeoutSec != nil {
			patch.Scraper.TimeoutSec = req.TimeoutSec
		}
		if req.Providers != nil {
			patch.Scraper.Providers = req.Providers
		}
	}
	testCfg.ApplyUpdate(patch)
	applySecretClearSentinels(&testCfg, patch)
	if patch.Scraper != nil && patch.Scraper.ProxyURL != nil {
		testCfg.Scraper.ProxyURL = stripCrossHostMaskedProxyPassword(cfg.Scraper.ProxyURL, *patch.Scraper.ProxyURL, testCfg.Scraper.ProxyURL)
	}

	targetProv := strings.ToUpper(strings.TrimSpace(req.Provider))
	writeBlockedProvider := func(blockedID, msg string) {
		res := scraper.ProviderTestResult{
			Provider: blockedID,
			OK:       false,
			Message:  msg,
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       false,
			"provider": blockedID,
			"message":  msg,
			"result":   res,
			"results":  []scraper.ProviderTestResult{res},
		})
	}

	// Cross-origin credential protection for scraper test overrides.
	var tpdbProvPatchAPIKey *string
	if patch.Scraper != nil && patch.Scraper.Providers != nil {
		for rawID, pp := range *patch.Scraper.Providers {
			if strings.EqualFold(strings.TrimSpace(rawID), "TPDB") {
				tpdbProvPatchAPIKey = pp.APIKey
				break
			}
		}
	}
	if patch.TPDB != nil && patch.TPDB.BaseURL != nil {
		if !sameHTTPOrigin(cfg.TPDB.BaseURL, testCfg.TPDB.BaseURL, tpdb.DefaultBaseURL) &&
			!isExplicitNewSecret(patch.TPDB.APIKey) && !isExplicitNewSecret(tpdbProvPatchAPIKey) {
			testCfg.TPDB.APIKey = ""
			if tp, ok := testCfg.Scraper.Providers["TPDB"]; ok {
				tp.APIKey = ""
				testCfg.Scraper.Providers["TPDB"] = tp
			}
			if !isSecretClear(patch.TPDB.APIKey) && !isSecretClear(tpdbProvPatchAPIKey) && strings.TrimSpace(cfg.TPDB.APIKey) != "" {
				if targetProv == "" || targetProv == "TPDB" {
					writeBlockedProvider("TPDB", "TPDB 目标地址已变更，请显式提供新的 API Key")
					return
				}
			}
		}
	}
	if patch.Scraper != nil && patch.Scraper.Providers != nil {
		defaults := config.DefaultBuiltinProviders()
		rawIDs := make([]string, 0, len(*patch.Scraper.Providers))
		for rawID := range *patch.Scraper.Providers {
			rawIDs = append(rawIDs, rawID)
		}
		sort.Strings(rawIDs)

		for _, rawID := range rawIDs {
			pp := (*patch.Scraper.Providers)[rawID]
			if pp.BaseURL == nil {
				continue
			}
			id := strings.ToUpper(strings.TrimSpace(rawID))
			savedP := cfg.Scraper.Providers[id]
			curP, ok := testCfg.Scraper.Providers[id]
			if !ok {
				continue
			}
			defBase := defaults[id].BaseURL
			if sameHTTPOrigin(savedP.BaseURL, curP.BaseURL, defBase) {
				continue
			}
			blocked := false
			effectiveAPIKeyPatch := pp.APIKey
			if id == "TPDB" && !isExplicitNewSecret(effectiveAPIKeyPatch) && patch.TPDB != nil && (isExplicitNewSecret(patch.TPDB.APIKey) || isSecretClear(patch.TPDB.APIKey)) {
				effectiveAPIKeyPatch = patch.TPDB.APIKey
			}
			if !isExplicitNewSecret(effectiveAPIKeyPatch) {
				curP.APIKey = ""
				if !isSecretClear(effectiveAPIKeyPatch) && strings.TrimSpace(savedP.APIKey) != "" {
					blocked = true
				}
			}
			if !isExplicitNewSecret(pp.Token) {
				curP.Token = ""
				if !isSecretClear(pp.Token) && strings.TrimSpace(savedP.Token) != "" {
					blocked = true
				}
			}
			if !isExplicitNewSecret(pp.Cookie) {
				curP.Cookie = ""
				if !isSecretClear(pp.Cookie) && strings.TrimSpace(savedP.Cookie) != "" {
					blocked = true
				}
			}
			cleanedHeaders, headersBlocked := sanitizeCrossOriginSensitiveMap(pp.Headers, savedP.Headers, curP.Headers)
			curP.Headers = cleanedHeaders
			if headersBlocked {
				blocked = true
			}
			cleanedExtra, extraBlocked := sanitizeCrossOriginSensitiveMap(pp.Extra, savedP.Extra, curP.Extra)
			curP.Extra = cleanedExtra
			if extraBlocked {
				blocked = true
			}

			testCfg.Scraper.Providers[id] = curP
			if id == "TPDB" {
				testCfg.TPDB.APIKey = curP.APIKey
			}
			if blocked && (targetProv == "" || targetProv == id) {
				writeBlockedProvider(id, fmt.Sprintf("数据源 %s 目标地址已变更，请显式提供新的凭证", id))
				return
			}
		}
	}

	eng, err := s.newScraperEngine(testCfg)
	if err != nil {
		safeErr := redactScraperProxyURL(err.Error(), testCfg.Scraper.ProxyURL)
		s.recordScraperLog("ERROR", "刮削引擎初始化失败: %s", safeErr)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"message": safeErr,
			"results": []scraper.ProviderTestResult{},
		})
		return
	}

	if prov := strings.TrimSpace(req.Provider); prov != "" {
		res := eng.TestProvider(ctx, prov, strings.TrimSpace(req.Sample))
		safeMsg := redactScraperProxyURL(res.Message, testCfg.Scraper.ProxyURL)
		if res.OK {
			s.recordScraperLog("INFO", "数据源测试成功 [%s] (sample=%s, %dms): %s", res.Provider, res.SampleNum, res.LatencyMs, safeMsg)
		} else {
			s.recordScraperLog("WARN", "数据源测试失败 [%s] (sample=%s, %dms): %s", res.Provider, res.SampleNum, res.LatencyMs, safeMsg)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       res.OK,
			"provider": res.Provider,
			"message":  res.Message,
			"result":   res,
			"results":  []scraper.ProviderTestResult{res},
		})
		return
	}

	enabled, _ := enabledScraperSources(testCfg)
	if len(enabled) == 0 {
		s.recordScraperLog("WARN", "数据源批量测试跳过: 没有已启用的刮削数据源")
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"message": "没有已启用的刮削数据源",
			"results": []scraper.ProviderTestResult{},
		})
		return
	}

	results := testProvidersBatch(ctx, eng, enabled, strings.TrimSpace(req.Sample))
	passed := 0
	for _, res := range results {
		if res.OK {
			passed++
		} else {
			safeMsg := redactScraperProxyURL(res.Message, testCfg.Scraper.ProxyURL)
			s.recordScraperLog("WARN", "数据源测试失败 [%s] (sample=%s, %dms): %s", res.Provider, res.SampleNum, res.LatencyMs, safeMsg)
		}
	}
	sumLevel := "INFO"
	if passed == 0 {
		sumLevel = "ERROR"
	} else if passed < len(results) {
		sumLevel = "WARN"
	}
	sampleText := strings.TrimSpace(req.Sample)
	if sampleText == "" {
		sampleText = "default"
	}
	s.recordScraperLog(sumLevel, "数据源批量测试完成 (sample=%s): 成功 %d/%d", sampleText, passed, len(results))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      passed > 0,
		"tested":  len(results),
		"passed":  passed,
		"message": fmt.Sprintf("已测试 %d 个数据源，成功 %d 个", len(results), passed),
		"results": results,
	})
}

func (s *Server) handleScraperSearch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Query     string   `json:"query"`
		Provider  string   `json:"provider"`
		Providers []string `json:"providers"`
		Force     bool     `json:"force"`
		NoCache   bool     `json:"no_cache"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "搜索请求格式错误")
		return
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		writeError(w, http.StatusBadRequest, "搜索关键词不能为空")
		return
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !cfg.Scraper.Enabled {
		writeError(w, http.StatusBadRequest, "内置刮削引擎未启用，请先在设置中启用刮削引擎")
		return
	}

	eng, err := s.newScraperEngine(cfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	opts := &scraper.ScrapeOptions{
		Providers: req.Providers,
		Force:     req.Force,
		NoCache:   req.NoCache,
	}
	if prov := strings.TrimSpace(req.Provider); prov != "" {
		opts.Providers = []string{prov}
		opts.Force = true
	}

	items, traces, err := eng.Search(r.Context(), query, opts)
	for _, tr := range traces {
		if strings.TrimSpace(tr.Error) != "" {
			s.recordScraperLog("WARN", "番号直搜源失败 [%s] (query=%s, %dms): %s", tr.Provider, query, tr.LatencyMs, redactScraperProxyURL(tr.Error, cfg.Scraper.ProxyURL))
		}
	}
	if err != nil && len(items) == 0 {
		s.recordScraperLog("WARN", "番号直搜失败 (query=%s): %s", query, redactScraperProxyURL(err.Error(), cfg.Scraper.ProxyURL))
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if items == nil {
		items = []metadata.SearchCandidate{}
	}
	if traces == nil {
		traces = []metadata.ProviderTrace{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  items,
		"traces": traces,
	})
}

func (s *Server) handleScraperMovie(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	provider := strings.TrimSpace(q.Get("provider"))
	id := strings.TrimSpace(q.Get("id"))
	if provider == "" || id == "" {
		writeError(w, http.StatusBadRequest, "provider 与 id 不能为空")
		return
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !cfg.Scraper.Enabled {
		writeError(w, http.StatusBadRequest, "内置刮削引擎未启用，请先在设置中启用刮削引擎")
		return
	}

	eng, err := s.newScraperEngine(cfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	noCache := parseQueryBool(q.Get("no_cache"))
	movie, err := eng.GetMovie(r.Context(), provider, id, &scraper.ScrapeOptions{NoCache: noCache})
	if err != nil {
		if errors.Is(err, metadata.ErrNotFound) {
			writeError(w, http.StatusNotFound, "未找到影片详情")
			return
		}
		if errors.Is(err, scraper.ErrUnknownProvider) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	normalizeMovieSlices(movie)
	previewDir, previewFile, nfoPreview := buildScraperMoviePreviews(cfg, movie)
	writeJSON(w, http.StatusOK, map[string]any{
		"movie":        movie,
		"preview_dir":  previewDir,
		"preview_file": previewFile,
		"nfo_preview":  nfoPreview,
	})
}

func (s *Server) handleScraperURL(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL       string   `json:"url"`
		Providers []string `json:"providers"`
		NoCache   bool     `json:"no_cache"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	rawURL := strings.TrimSpace(req.URL)
	if rawURL == "" {
		writeError(w, http.StatusBadRequest, "url 不能为空")
		return
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !cfg.Scraper.Enabled {
		writeError(w, http.StatusBadRequest, "内置刮削引擎未启用，请先在设置中启用刮削引擎")
		return
	}

	eng, err := s.newScraperEngine(cfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	res, err := eng.ScrapeURL(r.Context(), rawURL, &scraper.ScrapeOptions{
		Providers: req.Providers,
		NoCache:   req.NoCache,
	})
	if err != nil {
		s.recordScraperLog("WARN", "URL 刮削失败 (url=%s): %s", rawURL, redactScraperProxyURL(err.Error(), cfg.Scraper.ProxyURL))
		if errors.Is(err, scraper.ErrNoURLProvider) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	normalizeMovieSlices(&res.Movie)
	previewDir, previewFile, nfoPreview := buildScraperMoviePreviews(cfg, &res.Movie)
	writeJSON(w, http.StatusOK, map[string]any{
		"result":       res,
		"movie":        res.Movie,
		"traces":       res.Traces,
		"warnings":     nonNilStrings(res.Warnings),
		"preview_dir":  previewDir,
		"preview_file": previewFile,
		"nfo_preview":  nfoPreview,
	})
}

func (s *Server) handleScraperImage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rawURL := strings.TrimSpace(q.Get("url"))
	provider := strings.TrimSpace(q.Get("provider"))
	id := strings.TrimSpace(q.Get("id"))
	kind := strings.ToLower(strings.TrimSpace(q.Get("kind")))

	if rawURL == "" && (provider == "" || id == "") {
		writeError(w, http.StatusBadRequest, "需要提供 url 或 provider 与 id 参数")
		return
	}
	if kind != "" {
		switch kind {
		case "poster", "primary", "thumb", "cover", "backdrop", "fanart":
		default:
			writeError(w, http.StatusBadRequest, "invalid image kind")
			return
		}
	} else if rawURL == "" {
		kind = "thumb"
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !cfg.Scraper.Enabled {
		writeError(w, http.StatusBadRequest, "内置刮削引擎未启用")
		return
	}

	cacheKey := rawURL
	if cacheKey == "" {
		cacheKey = "ref\x00" + strings.ToUpper(provider) + "\x00" + id + "\x00" + kind
	}

	s.scraperImgMu.Lock()
	if data, ct, hit := s.lookupScraperImageCacheLocked(cacheKey); hit {
		s.scraperImgMu.Unlock()
		writeScraperImageOK(w, data, ct)
		return
	}
	if negErr, hit := s.lookupScraperImageNegCacheLocked(cacheKey); hit {
		s.scraperImgMu.Unlock()
		status := http.StatusBadGateway
		if isImageClientRejectErr(negErr) {
			status = http.StatusBadRequest
		}
		writeError(w, status, negErr.Error())
		return
	}
	if flight, ok := s.scraperImgFlights[cacheKey]; ok {
		s.scraperImgMu.Unlock()
		select {
		case <-flight.done:
			if flight.err != nil {
				status := http.StatusBadGateway
				if isImageClientRejectErr(flight.err) {
					status = http.StatusBadRequest
				}
				writeError(w, status, flight.err.Error())
				return
			}
			writeScraperImageOK(w, flight.data, flight.contentType)
		case <-r.Context().Done():
			writeError(w, http.StatusGatewayTimeout, "拉取刮削图片超时或已取消")
		}
		return
	}

	startEpoch := s.scraperImgEpoch
	flight := &scraperImgFlight{done: make(chan struct{})}
	if s.scraperImgFlights == nil {
		s.scraperImgFlights = make(map[string]*scraperImgFlight)
	}
	s.scraperImgFlights[cacheKey] = flight
	s.scraperImgMu.Unlock()

	go func() {
		imgCtx, cancel := context.WithTimeout(context.Background(), scraperImageTimeout)
		defer cancel()

		var (
			data     []byte
			ct       string
			fetchErr error
		)
		eng, err := s.newScraperEngine(cfg)
		if err != nil {
			fetchErr = err
		} else {
			targetURL := rawURL
			if targetURL == "" {
				mv, merr := eng.GetMovie(imgCtx, provider, id, nil)
				if merr != nil {
					fetchErr = merr
				} else {
					targetURL = selectMovieImageURL(mv, kind)
					if targetURL == "" {
						fetchErr = errors.New("该影片未提供对应类型的图片地址")
					}
				}
			}
			if fetchErr == nil {
				data, ct, fetchErr = eng.FetchImage(imgCtx, targetURL)
				if fetchErr == nil {
					if safeCT, ok := tpdb.SafeRasterImageMIME(http.DetectContentType(data)); !ok {
						fetchErr = fmt.Errorf("scraper: response is not an image (%s)", http.DetectContentType(data))
						data = nil
						ct = ""
					} else {
						ct = safeCT
					}
				}
			}
		}

		s.scraperImgMu.Lock()
		if cur, ok := s.scraperImgFlights[cacheKey]; ok && cur == flight {
			delete(s.scraperImgFlights, cacheKey)
		}
		if s.scraperImgEpoch == startEpoch {
			if fetchErr == nil {
				delete(s.scraperImgNegCache, cacheKey)
				s.storeScraperImageCacheLocked(cacheKey, data, ct)
			} else if !errors.Is(fetchErr, context.Canceled) {
				s.storeScraperImageNegCacheLocked(cacheKey, fetchErr)
			}
		}
		flight.data = data
		flight.contentType = ct
		flight.err = fetchErr
		close(flight.done)
		s.scraperImgMu.Unlock()
	}()

	select {
	case <-flight.done:
		if flight.err != nil {
			status := http.StatusBadGateway
			if isImageClientRejectErr(flight.err) {
				status = http.StatusBadRequest
			}
			writeError(w, status, flight.err.Error())
			return
		}
		writeScraperImageOK(w, flight.data, flight.contentType)
	case <-r.Context().Done():
		writeError(w, http.StatusGatewayTimeout, "拉取刮削图片超时或已取消")
	}
}

func isImageClientRejectErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "invalid image url") ||
		strings.Contains(msg, "not allowed") ||
		strings.Contains(msg, "private/loopback") ||
		strings.Contains(msg, "local name") ||
		strings.Contains(msg, "blocked image") ||
		strings.Contains(msg, "blocked address") ||
		strings.Contains(msg, "redirect blocked") ||
		strings.Contains(msg, "not an image")
}

func selectMovieImageURL(mv *metadata.Movie, kind string) string {
	if mv == nil {
		return ""
	}
	switch kind {
	case "poster", "primary":
		return firstNonEmptyStr(mv.HDPosterURL, mv.PosterURL, mv.BigThumbURL, mv.ThumbURL, mv.BigCoverURL, mv.CoverURL)
	case "thumb":
		return firstNonEmptyStr(mv.BigThumbURL, mv.ThumbURL, mv.PosterURL, mv.CoverURL)
	case "cover", "backdrop", "fanart":
		return firstNonEmptyStr(mv.BigCoverURL, mv.CoverURL, mv.BigThumbURL, mv.ThumbURL)
	default:
		return firstNonEmptyStr(mv.ThumbURL, mv.CoverURL, mv.PosterURL)
	}
}

type pluginTestRequest struct {
	Plugin            *json.RawMessage  `json:"plugin"`
	Sample            string            `json:"sample"`
	Mode              string            `json:"mode"` // validate | live
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	Type              string            `json:"type"`
	Kind              string            `json:"kind"`
	Enabled           bool              `json:"enabled"`
	BaseURL           string            `json:"base_url"`
	URLTemplate       string            `json:"url_template"`
	AllowedDomains    []string          `json:"allowed_domains"`
	AllowPrivateHosts bool              `json:"allow_private_hosts"`
	SearchURL         string            `json:"search_url"`
	DetailURL         string            `json:"detail_url"`
	Method            string            `json:"method"`
	Body              string            `json:"body"`
	Headers           map[string]string `json:"headers"`
	Rules             map[string]string `json:"rules"`
	ResultsPath       string            `json:"results_path"`
	SearchRules       map[string]string `json:"search_rules"`
	Script            string            `json:"script"`
	TimeoutSec        int               `json:"timeout_sec"`
	MaxBytes          int64             `json:"max_bytes"`
	MaxRequests       int               `json:"max_requests"`
}

func (r pluginTestRequest) toPluginConfig() plugins.Config {
	typ := strings.TrimSpace(r.Type)
	if typ == "" {
		typ = strings.TrimSpace(r.Kind)
	}
	searchURL := strings.TrimSpace(r.SearchURL)
	if searchURL == "" {
		searchURL = strings.TrimSpace(r.URLTemplate)
	}
	if searchURL != "" && r.BaseURL != "" && !strings.HasPrefix(searchURL, "http://") && !strings.HasPrefix(searchURL, "https://") {
		searchURL = strings.TrimRight(strings.TrimSpace(r.BaseURL), "/") + "/" + strings.TrimLeft(searchURL, "/")
	}
	detailURL := strings.TrimSpace(r.DetailURL)
	resultsPath := strings.TrimSpace(r.ResultsPath)
	if r.Rules != nil {
		if detailURL == "" {
			detailURL = strings.TrimSpace(r.Rules["detail_url"])
		}
		if resultsPath == "" {
			resultsPath = strings.TrimSpace(r.Rules["results_path"])
		}
	}
	if detailURL != "" && r.BaseURL != "" && !strings.HasPrefix(detailURL, "http://") && !strings.HasPrefix(detailURL, "https://") {
		detailURL = strings.TrimRight(strings.TrimSpace(r.BaseURL), "/") + "/" + strings.TrimLeft(detailURL, "/")
	}
	return plugins.Config{
		ID:                strings.TrimSpace(r.ID),
		Name:              strings.TrimSpace(r.Name),
		Type:              typ,
		Enabled:           r.Enabled,
		AllowedDomains:    slices.Clone(r.AllowedDomains),
		AllowPrivateHosts: false, // 禁止通过测试接口显式关闭内网 SSRF 隔离
		SearchURL:         searchURL,
		DetailURL:         detailURL,
		Method:            r.Method,
		Body:              r.Body,
		Headers:           r.Headers,
		Rules:             r.Rules,
		ResultsPath:       resultsPath,
		SearchRules:       r.SearchRules,
		Script:            r.Script,
		TimeoutSec:        r.TimeoutSec,
		MaxBytes:          r.MaxBytes,
		MaxRequests:       r.MaxRequests,
	}
}

var pluginTemplatePlaceholderRe = regexp.MustCompile(`\{\{[^}]*\}\}`)

func isSensitivePluginHeaderKey(k string) bool {
	lower := strings.ToLower(strings.TrimSpace(k))
	if lower == "" {
		return false
	}
	switch lower {
	case "authorization", "cookie", "set-cookie", "proxy-authorization", "x-api-key":
		return true
	}
	return strings.Contains(lower, "token") ||
		strings.Contains(lower, "key") ||
		strings.Contains(lower, "secret") ||
		strings.Contains(lower, "password") ||
		strings.Contains(lower, "cookie")
}

func isPureMaskDots(s string) bool {
	if s == "" {
		return false
	}
	count := 0
	for _, r := range s {
		if r != '•' {
			return false
		}
		count++
	}
	return count >= 4
}

func findHeaderCaseInsensitive(m map[string]string, key string) (string, bool) {
	if v, ok := m[key]; ok {
		return v, true
	}
	for k, v := range m {
		if strings.EqualFold(strings.TrimSpace(k), strings.TrimSpace(key)) {
			return v, true
		}
	}
	return "", false
}

func normalizePluginDomain(raw string) string {
	d := strings.ToLower(strings.TrimSpace(raw))
	d = strings.TrimPrefix(d, "*.")
	d = strings.TrimPrefix(d, ".")
	d = strings.TrimSuffix(d, ".")
	return d
}

func domainMatchesAllowed(candidate string, allowed []string) bool {
	c := normalizePluginDomain(candidate)
	if c == "" {
		return false
	}
	for _, raw := range allowed {
		a := normalizePluginDomain(raw)
		if a == "" {
			continue
		}
		if c == a || strings.HasSuffix(c, "."+a) {
			return true
		}
	}
	return false
}

func canonicalPluginURLOrigin(raw string) (string, string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false
	}
	// Replace template placeholders in path/query so url.Parse can inspect scheme://host:port cleanly.
	sanitized := pluginTemplatePlaceholderRe.ReplaceAllString(trimmed, "placeholder")
	origin, ok := canonicalHTTPOrigin(sanitized, "")
	if !ok {
		return "", "", false
	}
	u, err := url.Parse(sanitized)
	if err != nil || u == nil {
		return "", "", false
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	return origin, host, true
}

func pluginTargetSameOrigin(pc plugins.Config, rawBaseURL string, saved config.CustomPluginConfig) bool {
	pcType := strings.ToLower(strings.TrimSpace(pc.Type))
	savedKind := strings.ToLower(strings.TrimSpace(saved.Kind))
	if pcType == "" || savedKind == "" || !strings.EqualFold(pcType, savedKind) {
		return false
	}
	if len(saved.AllowedDomains) == 0 || len(pc.AllowedDomains) == 0 {
		return false
	}
	for _, d := range pc.AllowedDomains {
		if !domainMatchesAllowed(d, saved.AllowedDomains) {
			return false
		}
	}
	if pcType == "script_rule" {
		if strings.TrimSpace(pc.Script) != strings.TrimSpace(saved.Script) {
			return false
		}
	}

	savedBase := strings.TrimRight(strings.TrimSpace(saved.BaseURL), "/")
	resolveSaved := func(raw string) string {
		u := strings.TrimSpace(raw)
		if u != "" && savedBase != "" && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return savedBase + "/" + strings.TrimLeft(u, "/")
		}
		return u
	}
	savedOrigins := make(map[string]struct{})
	for _, uStr := range []string{saved.BaseURL, resolveSaved(saved.URLTemplate), resolveSaved(saved.Rules["detail_url"])} {
		if strings.TrimSpace(uStr) == "" {
			continue
		}
		if origin, _, ok := canonicalPluginURLOrigin(uStr); ok {
			savedOrigins[origin] = struct{}{}
		}
	}

	checkedIncoming := 0
	for _, inURL := range []string{rawBaseURL, pc.SearchURL, pc.DetailURL} {
		if strings.TrimSpace(inURL) == "" {
			continue
		}
		checkedIncoming++
		origin, host, ok := canonicalPluginURLOrigin(inURL)
		if !ok {
			return false
		}
		if len(savedOrigins) > 0 {
			if _, exists := savedOrigins[origin]; !exists {
				return false
			}
		} else if !domainMatchesAllowed(host, saved.AllowedDomains) {
			return false
		}
	}
	if len(savedOrigins) > 0 && checkedIncoming == 0 {
		if pcType != "script_rule" || strings.TrimSpace(saved.Script) == "" || strings.TrimSpace(pc.Script) != strings.TrimSpace(saved.Script) {
			return false
		}
	}
	return true
}

func restorePluginTestMaskedHeaders(pc *plugins.Config, rawBaseURL string, savedPlugins []config.CustomPluginConfig, isLive bool) error {
	if pc == nil || len(pc.Headers) == 0 {
		return nil
	}
	var (
		savedPL  config.CustomPluginConfig
		hasSaved bool
	)
	if id := strings.TrimSpace(pc.ID); id != "" {
		for _, pl := range savedPlugins {
			if strings.EqualFold(strings.TrimSpace(pl.ID), id) {
				savedPL = pl
				hasSaved = true
				break
			}
		}
	}

	cloned := maps.Clone(pc.Headers)
	hasMasked := false
	for k, v := range cloned {
		if !isSensitivePluginHeaderKey(k) {
			continue
		}
		trimmed := strings.TrimSpace(v)
		if trimmed == secretClearSentinel {
			delete(cloned, k)
			continue
		}
		savedVal, okSavedVal := "", false
		if hasSaved {
			savedVal, okSavedVal = findHeaderCaseInsensitive(savedPL.Headers, k)
		}
		isMasked := strings.Contains(trimmed, "••••") || (okSavedVal && trimmed != "" && trimmed == config.MaskSecret(savedVal))
		if isMasked {
			hasMasked = true
		}
	}

	if hasMasked {
		if !hasSaved || !pluginTargetSameOrigin(*pc, rawBaseURL, savedPL) {
			if isLive {
				return errors.New("插件目标域名或源已变更，禁止继承已保存的敏感 Header，请重新填写完整凭证")
			}
		} else {
			for k, v := range cloned {
				if !isSensitivePluginHeaderKey(k) {
					continue
				}
				trimmed := strings.TrimSpace(v)
				savedVal, okSavedVal := findHeaderCaseInsensitive(savedPL.Headers, k)
				if okSavedVal && (trimmed == config.MaskSecret(savedVal) || isPureMaskDots(trimmed)) {
					cloned[k] = savedVal
				} else if strings.Contains(trimmed, "••••") && isLive {
					return errors.New("无法还原脱敏的敏感 Header，请重新填写完整凭证")
				}
			}
		}
	}

	pc.Headers = cloned
	return nil
}

func (s *Server) handleTestScraperPlugin(w http.ResponseWriter, r *http.Request) {
	var rawReq pluginTestRequest
	if err := readJSON(r, &rawReq); err != nil {
		writeError(w, http.StatusBadRequest, "插件测试请求格式错误")
		return
	}

	var (
		pc         plugins.Config
		rawBaseURL string
	)
	if rawReq.Plugin != nil && len(*rawReq.Plugin) > 0 && string(*rawReq.Plugin) != "null" {
		var nested pluginTestRequest
		if err := json.Unmarshal(*rawReq.Plugin, &nested); err != nil {
			writeError(w, http.StatusBadRequest, "plugin 配置格式错误")
			return
		}
		pc = nested.toPluginConfig()
		rawBaseURL = strings.TrimSpace(nested.BaseURL)
	} else {
		pc = rawReq.toPluginConfig()
		rawBaseURL = strings.TrimSpace(rawReq.BaseURL)
	}

	mode := strings.ToLower(strings.TrimSpace(rawReq.Mode))
	sample := strings.TrimSpace(rawReq.Sample)
	isLive := mode != "validate" && sample != ""

	var (
		savedCfg    config.AppConfig
		hasSavedCfg bool
	)
	if cfg, cfgErr := s.db.LoadConfig(r.Context()); cfgErr == nil {
		savedCfg = cfg
		hasSavedCfg = true
	}

	if err := restorePluginTestMaskedHeaders(&pc, rawBaseURL, savedCfg.Scraper.CustomPlugins, isLive); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"valid":   false,
			"error":   err.Error(),
			"message": err.Error(),
		})
		return
	}

	if err := plugins.Validate(pc); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"valid":   false,
			"error":   err.Error(),
			"message": err.Error(),
		})
		return
	}

	if !isLive {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"valid":   true,
			"message": "插件规则校验通过",
		})
		return
	}

	var provOpts providers.Options
	if hasSavedCfg {
		provOpts = providers.Options{
			ProxyURL:   savedCfg.Scraper.ProxyURL,
			UserAgent:  savedCfg.Scraper.UserAgent,
			TimeoutSec: savedCfg.Scraper.TimeoutSec,
		}
	}
	prov, err := plugins.New(pc, provOpts)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"valid":   false,
			"error":   err.Error(),
			"message": err.Error(),
		})
		return
	}
	if closer, ok := prov.(interface{ CloseIdleConnections() }); ok {
		defer closer.CloseIdleConnections()
	}

	start := time.Now()
	id := metadata.ParseIdentity(sample)
	if id.Canonical == "" {
		id = metadata.NewIdentity(sample)
	}
	q := providers.Query{
		Number:   firstNonEmptyStr(id.Original, sample),
		Identity: id,
		Text:     sample,
	}
	cands, err := prov.Search(r.Context(), q)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         false,
			"valid":      true,
			"latency_ms": time.Since(start).Milliseconds(),
			"error":      err.Error(),
			"message":    err.Error(),
		})
		return
	}

	var mv *metadata.Movie
	if len(cands) > 0 {
		mv, err = prov.GetMovie(r.Context(), cands[0].ID)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":         false,
				"valid":      true,
				"latency_ms": time.Since(start).Milliseconds(),
				"candidates": cands,
				"error":      err.Error(),
				"message":    "搜索成功，详情提取失败: " + err.Error(),
			})
			return
		}
	}

	if cands == nil {
		cands = []metadata.SearchCandidate{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"valid":      true,
		"latency_ms": time.Since(start).Milliseconds(),
		"candidates": cands,
		"movie":      mv,
		"message":    fmt.Sprintf("插件实测成功（候选 %d 条）", len(cands)),
	})
}

func (s *Server) handleClearScraperCache(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider string `json:"provider"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	provider := strings.TrimSpace(req.Provider)
	if provider == "" {
		provider = strings.TrimSpace(r.URL.Query().Get("provider"))
	}

	deleted, err := s.db.ClearScrapeCache(r.Context(), provider)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.invalidateScraperImageCache()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"deleted": deleted,
	})
}

func countJapaneseKana(s string) int {
	n := 0
	for _, r := range s {
		if unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) {
			n++
		}
	}
	return n
}

func looksChineseText(s string) bool {
	han, letters := 0, 0
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r):
			return false
		case unicode.Is(unicode.Han, r):
			han++
			letters++
		case unicode.IsLetter(r):
			letters++
		}
	}
	return han > 0 && han*2 >= letters
}

func validateTranslatorTestOutput(targetLang, sample, translated string) string {
	src := strings.TrimSpace(sample)
	out := strings.TrimSpace(translated)
	if src == "" || out == "" {
		return ""
	}
	targetZh := strings.HasPrefix(strings.ToLower(strings.TrimSpace(targetLang)), "zh")
	if targetZh && !looksChineseText(src) {
		if out == src {
			return "返回内容与原文完全一致，接口可能未执行翻译"
		}
		if countJapaneseKana(src) > 0 && countJapaneseKana(out) >= 3 {
			return "译文仍包含大量日文假名，接口可能忽略了翻译指令或返回了对话回复"
		}
	}
	srcRunes := utf8.RuneCountInString(src)
	outRunes := utf8.RuneCountInString(out)
	if srcRunes <= 30 && outRunes >= 80 && outRunes > srcRunes*4 {
		return "返回内容异常冗长，模型可能将原文当成了对话提问或触发了拒答"
	}
	return ""
}

const maxTranslatorTestResponseRunes = 2048

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes])
}

func translatorDefaultBaseURL(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case config.TranslatorOpenAI, "":
		return "https://api.openai.com/v1"
	case config.TranslatorDeepL:
		return "https://api-free.deepl.com"
	case config.TranslatorGoogle:
		return "https://translate.googleapis.com/translate_a/single"
	default:
		return ""
	}
}

func isLoopbackHTTPOrigin(origin string) bool {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || u == nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "localhost" {
		return true
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Unmap().IsLoopback()
	}
	return false
}

func (s *Server) handleTestTranslator(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text       string                        `json:"text"`
		Actors     []string                      `json:"actors"`
		Translator *config.TranslatorConfigPatch `json:"translator"`
		Scraper    *config.ScraperConfigPatch    `json:"scraper"`
		ProxyURL   *string                       `json:"proxy_url"`
		config.TranslatorConfigPatch
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	testCfg := cfg.Clone()
	var incomingProxy *string
	if req.Scraper != nil && req.Scraper.ProxyURL != nil {
		incomingProxy = req.Scraper.ProxyURL
	}
	if req.ProxyURL != nil {
		incomingProxy = req.ProxyURL
	}
	if incomingProxy != nil {
		proxyPatch := config.AppConfigPatch{
			Scraper: &config.ScraperConfigPatch{ProxyURL: incomingProxy},
		}
		testCfg.ApplyUpdate(proxyPatch)
		testCfg.Scraper.ProxyURL = stripCrossHostMaskedProxyPassword(cfg.Scraper.ProxyURL, *incomingProxy, testCfg.Scraper.ProxyURL)
	}
	if req.Translator != nil {
		patch := config.AppConfigPatch{Translator: req.Translator}
		testCfg.ApplyUpdate(patch)
		applySecretClearSentinels(&testCfg, patch)
	}
	flatPatch := config.AppConfigPatch{Translator: &req.TranslatorConfigPatch}
	testCfg.ApplyUpdate(flatPatch)
	applySecretClearSentinels(&testCfg, flatPatch)

	apiKeyPatch := req.APIKey
	if !isExplicitNewSecret(apiKeyPatch) && req.Translator != nil && (apiKeyPatch == nil || isExplicitNewSecret(req.Translator.APIKey)) {
		apiKeyPatch = req.Translator.APIKey
	}
	customHeadersPatch := req.CustomHeaders
	if customHeadersPatch == nil && req.Translator != nil {
		customHeadersPatch = req.Translator.CustomHeaders
	}

	targetProvider := strings.ToLower(strings.TrimSpace(testCfg.Translator.Provider))
	if targetProvider != config.TranslatorCustom {
		testCfg.Translator.CustomHeaders = nil
	}

	baseURLOverridden := req.BaseURL != nil || (req.Translator != nil && req.Translator.BaseURL != nil)
	providerChanged := !strings.EqualFold(strings.TrimSpace(cfg.Translator.Provider), targetProvider)
	savedSanitizedBase := pluginTemplatePlaceholderRe.ReplaceAllString(cfg.Translator.BaseURL, "placeholder")
	newSanitizedBase := pluginTemplatePlaceholderRe.ReplaceAllString(testCfg.Translator.BaseURL, "placeholder")
	savedOrigin, okSaved := canonicalHTTPOrigin(savedSanitizedBase, translatorDefaultBaseURL(cfg.Translator.Provider))
	newOrigin, okNew := canonicalHTTPOrigin(newSanitizedBase, translatorDefaultBaseURL(testCfg.Translator.Provider))
	sameOrigin := okSaved && okNew && savedOrigin == newOrigin

	if (baseURLOverridden || providerChanged) && !sameOrigin {
		if !isExplicitNewSecret(apiKeyPatch) {
			testCfg.Translator.APIKey = ""
			keylessAllowed := targetProvider == config.TranslatorGoogle ||
				targetProvider == config.TranslatorDeepLX ||
				(targetProvider == config.TranslatorOpenAI && okNew && isLoopbackHTTPOrigin(newOrigin))
			if !keylessAllowed && !isSecretClear(apiKeyPatch) && strings.TrimSpace(cfg.Translator.APIKey) != "" {
				writeJSON(w, http.StatusOK, map[string]any{
					"ok":       false,
					"provider": testCfg.Translator.Provider,
					"message":  "翻译器目标地址已变更，请显式提供新的 API Key",
				})
				return
			}
		}

		// Never inherit saved sensitive CustomHeaders across origins (only applicable to custom provider).
		if targetProvider == config.TranslatorCustom {
			if customHeadersPatch == nil {
				hadSavedSensitive := false
				cleaned := make(map[string]string, len(testCfg.Translator.CustomHeaders))
				for k, v := range testCfg.Translator.CustomHeaders {
					if isSensitivePluginHeaderKey(k) {
						if strings.TrimSpace(v) != "" {
							hadSavedSensitive = true
						}
						continue
					}
					cleaned[k] = v
				}
				testCfg.Translator.CustomHeaders = cleaned
				if hadSavedSensitive {
					writeJSON(w, http.StatusOK, map[string]any{
						"ok":       false,
						"provider": testCfg.Translator.Provider,
						"message":  "翻译器目标地址已变更，禁止自动继承已保存的敏感 CustomHeaders，请显式提供新凭证",
					})
					return
				}
			} else {
				cleaned := make(map[string]string, len(*customHeadersPatch))
				for k, rawVal := range *customHeadersPatch {
					key := strings.TrimSpace(k)
					if key == "" {
						continue
					}
					if !isSensitivePluginHeaderKey(key) {
						cleaned[key] = rawVal
						continue
					}
					trimmed := strings.TrimSpace(rawVal)
					if trimmed == "" || trimmed == secretClearSentinel {
						continue
					}
					savedVal, hasSavedVal := findHeaderCaseInsensitive(cfg.Translator.CustomHeaders, key)
					if strings.Contains(trimmed, "••••") || (hasSavedVal && trimmed == config.MaskSecret(savedVal)) {
						writeJSON(w, http.StatusOK, map[string]any{
							"ok":       false,
							"provider": testCfg.Translator.Provider,
							"message":  "翻译器目标地址已变更，禁止继承已保存的敏感 CustomHeaders，请重新填写完整凭证",
						})
						return
					}
					cleaned[key] = rawVal
				}
				testCfg.Translator.CustomHeaders = cleaned
			}
		}
	} else if targetProvider == config.TranslatorCustom && customHeadersPatch != nil && len(testCfg.Translator.CustomHeaders) > 0 {
		// Same-origin: also restore pure "••••••" placeholders for saved sensitive headers.
		restored := maps.Clone(testCfg.Translator.CustomHeaders)
		for k, v := range restored {
			if !isSensitivePluginHeaderKey(k) {
				continue
			}
			if isPureMaskDots(strings.TrimSpace(v)) {
				if savedVal, ok := findHeaderCaseInsensitive(cfg.Translator.CustomHeaders, k); ok {
					restored[k] = savedVal
				}
			}
		}
		testCfg.Translator.CustomHeaders = restored
	}

	tc := testCfg.Translator
	if req.Enabled == nil && (req.Translator == nil || req.Translator.Enabled == nil) {
		// Allow testing unsaved translator settings before toggling Enabled on.
		if tc.BaseURL != "" || tc.APIKey != "" || tc.Provider == config.TranslatorGoogle || tc.Provider == config.TranslatorDeepLX || tc.Provider == config.TranslatorCustom {
			tc.Enabled = true
		}
	}
	if !tc.Enabled {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"message": "翻译器未启用",
		})
		return
	}

	if metaErr := validateNoCloudMetadataURL(pluginTemplatePlaceholderRe.ReplaceAllString(tc.BaseURL, "placeholder")); metaErr != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       false,
			"provider": tc.Provider,
			"message":  metaErr.Error(),
		})
		return
	}

	timeoutSec := tc.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = 15
	}
	safeClient, clientErr := newMetadataSafeHTTPClient(time.Duration(timeoutSec)*time.Second, testCfg.Scraper.ProxyURL)
	if clientErr != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       false,
			"provider": tc.Provider,
			"message":  clientErr.Error(),
		})
		return
	}

	sample := strings.TrimSpace(req.Text)
	if sample == "" {
		sample = "新人女優デビュー作品"
	}

	tr := translator.New(translator.Options{
		Enabled:            true,
		Provider:           tc.Provider,
		BaseURL:            tc.BaseURL,
		APIKey:             tc.APIKey,
		Model:              tc.Model,
		TargetLang:         tc.TargetLang,
		TranslateTitle:     true,
		TranslateSummary:   true,
		TimeoutSec:         timeoutSec,
		ProxyURL:           testCfg.Scraper.ProxyURL,
		PreserveActors:     tc.PreserveActors,
		Glossary:           tc.Glossary,
		CustomMethod:       tc.CustomMethod,
		CustomBodyTemplate: tc.CustomBodyTemplate,
		CustomHeaders:      tc.CustomHeaders,
		CustomResponsePath: tc.CustomResponsePath,
		HTTPClient:         safeClient,
	})

	start := time.Now()
	var translated string
	if len(req.Actors) > 0 {
		translated, err = tr.TranslateTitle(r.Context(), sample, req.Actors)
	} else {
		translated, err = tr.Translate(r.Context(), sample)
	}
	latency := time.Since(start).Milliseconds()
	if err != nil {
		s.recordScraperLog("WARN", "翻译测试失败 [%s] (%dms): %s", tc.Provider, latency, redactScraperProxyURL(err.Error(), testCfg.Scraper.ProxyURL))
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         false,
			"provider":   tc.Provider,
			"latency_ms": latency,
			"message":    err.Error(),
		})
		return
	}

	warnMsg := validateTranslatorTestOutput(tc.TargetLang, sample, translated)
	truncatedTranslated := truncateRunes(translated, maxTranslatorTestResponseRunes)
	if warnMsg != "" {
		s.recordScraperLog("WARN", "翻译测试结果异常 [%s] (%dms): %s", tc.Provider, latency, warnMsg)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":          false,
			"provider":    tc.Provider,
			"target_lang": tc.TargetLang,
			"original":    sample,
			"translated":  truncatedTranslated,
			"latency_ms":  latency,
			"message":     warnMsg,
		})
		return
	}

	s.recordScraperLog("INFO", "翻译测试成功 [%s] (%dms)", tc.Provider, latency)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"provider":    tc.Provider,
		"target_lang": tc.TargetLang,
		"original":    sample,
		"translated":  truncatedTranslated,
		"latency_ms":  latency,
		"message":     "翻译测试成功",
	})
}

func normalizeMovieSlices(mv *metadata.Movie) {
	if mv == nil {
		return
	}
	if mv.Actors == nil {
		mv.Actors = []string{}
	}
	if mv.Genres == nil {
		mv.Genres = []string{}
	}
	if mv.Tags == nil {
		mv.Tags = []string{}
	}
	if mv.ExtraFanart == nil {
		mv.ExtraFanart = []string{}
	}
	if mv.LockedFields == nil {
		mv.LockedFields = []string{}
	}
	if mv.Warnings == nil {
		mv.Warnings = []string{}
	}
}

func buildScraperMoviePreviews(cfg config.AppConfig, mv *metadata.Movie) (previewDir, previewFile, nfoPreview string) {
	if mv == nil {
		return "", "", ""
	}
	meta := jav.Meta{
		Number:      strings.TrimSpace(mv.Number),
		Title:       firstNonEmptyStr(mv.TranslatedTitle, mv.Title, mv.OriginalTitle),
		Actors:      mv.Actors,
		ReleaseDate: mv.ReleaseDate,
		Studio:      mv.Maker,
		Maker:       mv.Maker,
		Label:       mv.Label,
		Series:      mv.Series,
	}
	previewDir = jav.RenderDir(cfg.Jav.DirTemplate, meta, cfg.Jav)
	previewFile = jav.RenderFile(cfg.Jav.FileTemplate, meta, ".mp4", cfg.Jav)

	doc := &nfo.Document{
		Title:         firstNonEmptyStr(mv.TranslatedTitle, mv.Title, mv.OriginalTitle, mv.Number),
		OriginalTitle: firstNonEmptyStr(mv.OriginalTitle, mv.Title),
		Plot:          firstNonEmptyStr(mv.TranslatedSummary, mv.Summary, mv.OriginalSummary),
		Premiered:     mv.ReleaseDate,
		ReleaseDate:   mv.ReleaseDate,
		Runtime:       mv.Runtime,
		Rating:        mv.Score,
		Num:           mv.Number,
		ID:            firstNonEmptyStr(mv.ID, mv.Number),
		Studio:        mv.Maker,
		Maker:         mv.Maker,
		Label:         mv.Label,
		Set:           mv.Series,
		Director:      mv.Director,
		Genres:        slices.Clone(mv.Genres),
		Tags:          slices.Clone(mv.Tags),
		Thumb:         firstNonEmptyStr(mv.ThumbURL, mv.CoverURL),
		Poster:        firstNonEmptyStr(mv.HDPosterURL, mv.PosterURL),
		ExtraFanart:   slices.Clone(mv.ExtraFanart),
		Trailer:       mv.TrailerURL,
	}
	if len(mv.ReleaseDate) >= 4 {
		doc.Year = mv.ReleaseDate[:4]
	}
	for i, a := range mv.Actors {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		doc.Actors = append(doc.Actors, nfo.Actor{Name: a, Order: i + 1})
	}
	if rendered, err := nfo.Render(doc); err == nil {
		nfoPreview = string(rendered)
	}
	return previewDir, previewFile, nfoPreview
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
