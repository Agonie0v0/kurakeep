package api

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/metatube"
	"github.com/Agonie0v0/kurakeep/internal/notify"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

const secretClearSentinel = "__CLEAR__"

func resolveSecretOverride(incoming *string, current string) string {
	if incoming == nil {
		return current
	}
	trimmed := strings.TrimSpace(*incoming)
	if trimmed == secretClearSentinel {
		return ""
	}
	if trimmed == "" {
		return current
	}
	return trimmed
}

func mergeImportedSecret(incoming, current string) string {
	trimmed := strings.TrimSpace(incoming)
	if trimmed == secretClearSentinel {
		return ""
	}
	if trimmed == "" {
		return current
	}
	return incoming
}

func applySecretClearSentinels(cfg *config.AppConfig, patch config.AppConfigPatch) {
	isClear := func(p *string) bool {
		return p != nil && strings.TrimSpace(*p) == secretClearSentinel
	}
	if isClear(patch.Cd2Token) {
		cfg.Cd2Token = ""
	}
	if isClear(patch.Cookies115) {
		cfg.Cookies115 = ""
	}
	if patch.MetaTube != nil && isClear(patch.MetaTube.Token) {
		cfg.MetaTube.Token = ""
	}
	if patch.TPDB != nil && isClear(patch.TPDB.APIKey) {
		cfg.TPDB.APIKey = ""
	}
	if patch.Ai != nil && isClear(patch.Ai.APIKey) {
		cfg.Ai.APIKey = ""
	}
	if patch.Notify != nil {
		if isClear(patch.Notify.TelegramBotToken) {
			cfg.Notify.TelegramBotToken = ""
		}
		if isClear(patch.Notify.BarkKey) {
			cfg.Notify.BarkKey = ""
		}
		if isClear(patch.Notify.WebhookSecret) {
			cfg.Notify.WebhookSecret = ""
		}
	}
	if patch.Emby != nil && isClear(patch.Emby.APIKey) {
		cfg.Emby.APIKey = ""
	}
}

type apiPublicNotifyConfig struct {
	Enabled                bool   `json:"enabled"`
	NotifyOnSuccess        bool   `json:"notify_on_success"`
	NotifyOnError          bool   `json:"notify_on_error"`
	SkipEmptyRun           bool   `json:"skip_empty_run"`
	SkipDryRun             bool   `json:"skip_dry_run"`
	ProxyURL               string `json:"proxy_url"`
	TelegramEnabled        bool   `json:"telegram_enabled"`
	TelegramBotTokenSet    bool   `json:"telegram_bot_token_set"`
	TelegramBotTokenMasked string `json:"telegram_bot_token_masked"`
	TelegramChatID         string `json:"telegram_chat_id"`
	TelegramBaseURL        string `json:"telegram_base_url"`
	TelegramPollingEnabled bool   `json:"telegram_polling_enabled"`
	TelegramAllowedChatIDs string `json:"telegram_allowed_chat_ids"`
	BarkEnabled            bool   `json:"bark_enabled"`
	BarkURL                string `json:"bark_url"`
	BarkKeySet             bool   `json:"bark_key_set"`
	BarkKeyMasked          string `json:"bark_key_masked"`
	WebhookEnabled         bool   `json:"webhook_enabled"`
	WebhookURL             string `json:"webhook_url"`
	WebhookSecretSet       bool   `json:"webhook_secret_set"`
	WebhookSecretMasked    string `json:"webhook_secret_masked"`
}

type apiPublicAppConfig struct {
	config.PublicAppConfig
	Notify apiPublicNotifyConfig `json:"notify"`
}

type apiNotifyConfigPatch struct {
	config.NotifyConfigPatch
	TelegramAllowedChatIDs json.RawMessage `json:"telegram_allowed_chat_ids"`
}

type apiAppConfigPatch struct {
	config.AppConfigPatch
	Notify *apiNotifyConfigPatch `json:"notify"`
}

func toAPIPublicConfig(cfg config.AppConfig) apiPublicAppConfig {
	pub := cfg.ToPublic()
	if pub.Words.AdWords == nil {
		pub.Words.AdWords = []string{}
	}
	if pub.Words.BracketHints == nil {
		pub.Words.BracketHints = []string{}
	}
	if pub.Words.TechTokens == nil {
		pub.Words.TechTokens = []string{}
	}
	if pub.Words.BlockedSources == nil {
		pub.Words.BlockedSources = []string{}
	}
	return apiPublicAppConfig{
		PublicAppConfig: pub,
		Notify: apiPublicNotifyConfig{
			Enabled:                pub.Notify.Enabled,
			NotifyOnSuccess:        pub.Notify.NotifyOnSuccess,
			NotifyOnError:          pub.Notify.NotifyOnError,
			SkipEmptyRun:           pub.Notify.SkipEmptyRun,
			SkipDryRun:             pub.Notify.SkipDryRun,
			ProxyURL:               pub.Notify.ProxyURL,
			TelegramEnabled:        pub.Notify.TelegramEnabled,
			TelegramBotTokenSet:    pub.Notify.TelegramBotTokenSet,
			TelegramBotTokenMasked: pub.Notify.TelegramBotTokenMasked,
			TelegramChatID:         pub.Notify.TelegramChatID,
			TelegramBaseURL:        pub.Notify.TelegramBaseURL,
			TelegramPollingEnabled: pub.Notify.TelegramPollingEnabled,
			TelegramAllowedChatIDs: strings.Join(pub.Notify.TelegramAllowedChatIDs, ", "),
			BarkEnabled:            pub.Notify.BarkEnabled,
			BarkURL:                pub.Notify.BarkURL,
			BarkKeySet:             pub.Notify.BarkKeySet,
			BarkKeyMasked:          pub.Notify.BarkKeyMasked,
			WebhookEnabled:         pub.Notify.WebhookEnabled,
			WebhookURL:             pub.Notify.WebhookURL,
			WebhookSecretSet:       pub.Notify.WebhookSecretSet,
			WebhookSecretMasked:    pub.Notify.WebhookSecretMasked,
		},
	}
}

func parseFlexibleAllowedChatIDs(raw json.RawMessage) (*[]string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var list []string
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, err
		}
		out := make([]string, 0, len(list))
		for _, item := range list {
			if s := strings.TrimSpace(item); s != "" {
				out = append(out, s)
			}
		}
		return &out, nil
	}
	var joined string
	if err := json.Unmarshal(raw, &joined); err != nil {
		return nil, err
	}
	parts := strings.FieldsFunc(joined, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == ' ' || r == '\t' || r == '\n'
	})
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return &out, nil
}

func (p apiAppConfigPatch) toConfigPatch() (config.AppConfigPatch, error) {
	out := p.AppConfigPatch
	if p.Notify != nil {
		np := p.Notify.NotifyConfigPatch
		if len(p.Notify.TelegramAllowedChatIDs) > 0 {
			parsed, err := parseFlexibleAllowedChatIDs(p.Notify.TelegramAllowedChatIDs)
			if err != nil {
				return out, err
			}
			if parsed != nil {
				np.TelegramAllowedChatIDs = parsed
			}
		}
		out.Notify = &np
	}
	return out, nil
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toAPIPublicConfig(cfg))
}

func (s *Server) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	var apiPatch apiAppConfigPatch
	if err := readJSON(r, &apiPatch); err != nil {
		writeError(w, http.StatusBadRequest, "配置请求格式错误")
		return
	}
	patch, err := apiPatch.toConfigPatch()
	if err != nil {
		writeError(w, http.StatusBadRequest, "telegram_allowed_chat_ids 格式错误")
		return
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cfg.ApplyUpdate(patch)
	applySecretClearSentinels(&cfg, patch)
	if err := cfg.ValidateArticle(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.db.SaveConfig(r.Context(), cfg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.invalidateOfflineCache()
	s.invalidateDiagnosticsCache()
	if patch.MetaTube != nil {
		s.invalidateMetaTubeImageCache()
	}
	s.engine.NotifyConfigChanged()
	writeJSON(w, http.StatusOK, toAPIPublicConfig(cfg))
}

func (s *Server) handleGetWords(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ensureNonNilWords(cfg.Words))
}

func (s *Server) handleUpdateWords(w http.ResponseWriter, r *http.Request) {
	var patch config.WordsConfigPatch
	if err := readJSON(r, &patch); err != nil {
		writeError(w, http.StatusBadRequest, "词表请求格式错误")
		return
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cfg.ApplyUpdate(config.AppConfigPatch{Words: &patch})
	if err := s.db.SaveConfig(r.Context(), cfg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.engine.NotifyConfigChanged()
	writeJSON(w, http.StatusOK, ensureNonNilWords(cfg.Words))
}

func (s *Server) handleResetWords(w http.ResponseWriter, r *http.Request) {
	s.configMu.Lock()
	defer s.configMu.Unlock()

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cfg.Words = config.DefaultWords()
	if err := s.db.SaveConfig(r.Context(), cfg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.engine.NotifyConfigChanged()
	writeJSON(w, http.StatusOK, ensureNonNilWords(cfg.Words))
}

func ensureNonNilWords(w config.WordsConfig) config.WordsConfig {
	if w.AdWords == nil {
		w.AdWords = []string{}
	}
	if w.BracketHints == nil {
		w.BracketHints = []string{}
	}
	if w.TechTokens == nil {
		w.TechTokens = []string{}
	}
	if w.BlockedSources == nil {
		w.BlockedSources = []string{}
	}
	return w
}

type storageTestOverride struct {
	Backend    *string `json:"backend"`
	Cd2Address *string `json:"cd2_address"`
	Cd2Token   *string `json:"cd2_token"`
	Cookies115 *string `json:"cookies_115"`
}

func applyStorageTestOverride(base config.AppConfig, ov storageTestOverride) config.AppConfig {
	out := base.Clone()
	if ov.Backend != nil && strings.TrimSpace(*ov.Backend) != "" {
		out.Backend = strings.ToLower(strings.TrimSpace(*ov.Backend))
	}
	if ov.Cd2Address != nil && strings.TrimSpace(*ov.Cd2Address) != "" {
		out.Cd2Address = strings.TrimSpace(*ov.Cd2Address)
	}
	out.Cd2Token = resolveSecretOverride(ov.Cd2Token, out.Cd2Token)
	out.Cookies115 = resolveSecretOverride(ov.Cookies115, out.Cookies115)
	out.Normalize()
	return out
}

func (s *Server) handleTestStorage(w http.ResponseWriter, r *http.Request) {
	var ov storageTestOverride
	if err := readOptionalJSON(r, &ov); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	ctx := r.Context()
	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	testCfg := applyStorageTestOverride(cfg, ov)

	client, err := s.engine.NewStorageClient(testCfg)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"backend": testCfg.Backend,
			"message": err.Error(),
		})
		return
	}
	if closer, ok := client.(io.Closer); ok {
		defer closer.Close()
	}

	// CD2 verifies its connection by listing the root. Reuse that result.
	// A 115 credential check should not enumerate the user's entire drive.
	var entries []storage.Entry
	if strings.EqualFold(client.BackendName(), config.BackendCD2) {
		entries, err = client.ListDir(ctx, "/")
	} else {
		err = client.TestConnection(ctx)
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"backend": client.BackendName(),
			"message": err.Error(),
		})
		return
	}

	limit := min(len(entries), 10)
	previewEntries := make([]map[string]any, 0, limit)
	for _, e := range entries[:limit] {
		previewEntries = append(previewEntries, map[string]any{
			"id":     e.ID,
			"name":   e.Name,
			"is_dir": e.IsDir,
			"size":   e.Size,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"backend": client.BackendName(),
		"message": fmt.Sprintf("%s 后端连接正常", strings.ToUpper(client.BackendName())),
		"entries": previewEntries,
	})
}

func (s *Server) handleTestMetaTube(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled          *bool     `json:"enabled"`
		BaseURL          *string   `json:"base_url"`
		Token            *string   `json:"token"`
		TimeoutSec       *int      `json:"timeout_sec"`
		ProviderPriority *[]string `json:"provider_priority"`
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

	mtCfg := cfg.Clone().MetaTube
	if req.Enabled != nil {
		mtCfg.Enabled = *req.Enabled
	}
	if req.BaseURL != nil && strings.TrimSpace(*req.BaseURL) != "" {
		mtCfg.BaseURL = strings.TrimRight(strings.TrimSpace(*req.BaseURL), "/")
	}
	mtCfg.Token = resolveSecretOverride(req.Token, mtCfg.Token)
	if req.TimeoutSec != nil && *req.TimeoutSec > 0 {
		mtCfg.TimeoutSec = *req.TimeoutSec
	}
	if req.ProviderPriority != nil {
		prios := make([]string, 0, len(*req.ProviderPriority))
		for _, p := range *req.ProviderPriority {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				prios = append(prios, trimmed)
			}
		}
		mtCfg.ProviderPriority = prios
	}

	mt := metatube.NewClientFromConfig(mtCfg)
	info, err := mt.TestConnection(ctx)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"message": err.Error(),
		})
		return
	}

	prov, title, latencyMs, scrapeErr := mt.ProbeLiveScrape(ctx, mtCfg, "SSIS-001")
	scrapeOK := scrapeErr == nil
	scrapeMsg := ""
	if scrapeOK {
		scrapeMsg = fmt.Sprintf("外网实测刮削 SSIS-001 成功（%s · %dms · %s）", prov, latencyMs, title)
	} else {
		scrapeMsg = fmt.Sprintf("内网服务在线，但外网实测刮削 SSIS-001 失败 (%dms): %v。若 NAS 无透明代理，请检查 metatube 容器是否已配置 HTTP_PROXY / HTTPS_PROXY。", latencyMs, scrapeErr)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"movie_providers":   info.MovieProviders,
		"actor_providers":   info.ActorProviders,
		"message":           fmt.Sprintf("服务在线（影片源 %d 个）", len(info.MovieProviders)),
		"scrape_ok":         scrapeOK,
		"scrape_provider":   prov,
		"scrape_title":      title,
		"scrape_latency_ms": latencyMs,
		"scrape_message":    scrapeMsg,
	})
}

func (s *Server) handleListDirs(w http.ResponseWriter, r *http.Request) {
	var req struct {
		storageTestOverride
		Ref string `json:"ref"`
	}
	if r.Method == http.MethodPost {
		if err := readOptionalJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "请求格式错误")
			return
		}
	}

	ctx := r.Context()
	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	testCfg := applyStorageTestOverride(cfg, req.storageTestOverride)

	client, err := s.engine.NewStorageClient(testCfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if closer, ok := client.(io.Closer); ok {
		defer closer.Close()
	}

	ref := strings.TrimSpace(req.Ref)
	if ref == "" {
		ref = strings.TrimSpace(r.URL.Query().Get("ref"))
	}
	if ref == "" {
		if strings.EqualFold(client.BackendName(), config.Backend115) {
			ref = "0"
		} else {
			ref = "/"
		}
	}

	resolved, err := client.ResolveDir(ctx, ref)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	entries, err := client.ListDir(ctx, resolved)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	type dirItem struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	items := make([]dirItem, 0, len(entries))
	for _, e := range entries {
		if e.IsDir {
			items = append(items, dirItem{ID: e.ID, Name: e.Name})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Name < items[j].Name
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"current": resolved,
		"items":   items,
	})
}

var (
	metaTubeImageTimeout  = 15 * time.Second
	metaTubeImageCooldown = 15 * time.Second
)

const (
	metaTubeImgCacheMaxItems   = 128
	metaTubeImgCacheMaxBytes   = 32 << 20 // 32 MiB
	metaTubeImgCacheMaxItemCap = 8 << 20  // 8 MiB per single cached entry
)

type metaTubeImgCacheEntry struct {
	key         string
	data        []byte
	contentType string
}

type metaTubeImgFlight struct {
	done        chan struct{}
	data        []byte
	contentType string
	err         error
}

func isMetaTubeImageNetworkErr(parentCtx, callCtx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if parentCtx != nil && parentCtx.Err() != nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		(callCtx != nil && errors.Is(callCtx.Err(), context.DeadlineExceeded)) {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && strings.EqualFold(opErr.Op, "dial") && !opErr.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "no such host") ||
		strings.Contains(msg, "actively refused")
}

func (s *Server) isMetaTubeImageDown(baseURL string, now time.Time) bool {
	s.metaTubeImgMu.Lock()
	defer s.metaTubeImgMu.Unlock()
	return s.metaTubeImgDownURL == baseURL && now.Before(s.metaTubeImgDownUntil)
}

func (s *Server) invalidateMetaTubeImageCache() {
	s.metaTubeImgMu.Lock()
	s.metaTubeImgEpoch++
	s.metaTubeImgCache = nil
	s.metaTubeImgLRU = nil
	s.metaTubeImgBytes = 0
	s.metaTubeImgMu.Unlock()
}

func (s *Server) lookupMetaTubeImageCacheLocked(key string) ([]byte, string, bool) {
	if s.metaTubeImgCache == nil || s.metaTubeImgLRU == nil {
		return nil, "", false
	}
	elem, ok := s.metaTubeImgCache[key]
	if !ok {
		return nil, "", false
	}
	s.metaTubeImgLRU.MoveToFront(elem)
	ent := elem.Value.(*metaTubeImgCacheEntry)
	return ent.data, ent.contentType, true
}

func (s *Server) storeMetaTubeImageCacheLocked(key string, data []byte, ct string) {
	if len(data) == 0 || len(data) > metaTubeImgCacheMaxItemCap {
		return
	}
	if s.metaTubeImgCache == nil {
		s.metaTubeImgCache = make(map[string]*list.Element)
	}
	if s.metaTubeImgLRU == nil {
		s.metaTubeImgLRU = list.New()
	}
	if elem, ok := s.metaTubeImgCache[key]; ok {
		ent := elem.Value.(*metaTubeImgCacheEntry)
		s.metaTubeImgBytes -= int64(len(ent.data))
		ent.data = data
		ent.contentType = ct
		s.metaTubeImgBytes += int64(len(data))
		s.metaTubeImgLRU.MoveToFront(elem)
	} else {
		elem := s.metaTubeImgLRU.PushFront(&metaTubeImgCacheEntry{
			key:         key,
			data:        data,
			contentType: ct,
		})
		s.metaTubeImgCache[key] = elem
		s.metaTubeImgBytes += int64(len(data))
	}

	for (len(s.metaTubeImgCache) > metaTubeImgCacheMaxItems || s.metaTubeImgBytes > metaTubeImgCacheMaxBytes) && s.metaTubeImgLRU.Len() > 0 {
		back := s.metaTubeImgLRU.Back()
		if back == nil {
			break
		}
		ent := back.Value.(*metaTubeImgCacheEntry)
		s.metaTubeImgLRU.Remove(back)
		delete(s.metaTubeImgCache, ent.key)
		s.metaTubeImgBytes -= int64(len(ent.data))
	}
}

func writeMetaTubeImageOK(w http.ResponseWriter, data []byte, ct string) {
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleMetaTubeImage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kind := strings.ToLower(strings.TrimSpace(q.Get("kind")))
	switch kind {
	case "primary", "thumb", "backdrop":
	default:
		writeError(w, http.StatusBadRequest, "invalid image kind")
		return
	}

	provider := strings.TrimSpace(q.Get("provider"))
	id := strings.TrimSpace(q.Get("id"))
	if provider == "" || id == "" {
		writeError(w, http.StatusBadRequest, "provider and id are required")
		return
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.MetaTube.BaseURL), "/")
	if !cfg.MetaTube.Enabled || baseURL == "" {
		writeError(w, http.StatusBadRequest, "MetaTube 未启用或未配置服务地址")
		return
	}

	cacheKey := baseURL + "\x00" + kind + "\x00" + provider + "\x00" + id
	now := time.Now()

	s.metaTubeImgMu.Lock()
	if data, ct, hit := s.lookupMetaTubeImageCacheLocked(cacheKey); hit {
		s.metaTubeImgMu.Unlock()
		writeMetaTubeImageOK(w, data, ct)
		return
	}
	if s.metaTubeImgDownURL == baseURL && now.Before(s.metaTubeImgDownUntil) {
		s.metaTubeImgMu.Unlock()
		writeError(w, http.StatusBadGateway, "MetaTube 服务暂不可达（冷却中）")
		return
	}
	if flight, ok := s.metaTubeImgFlights[cacheKey]; ok {
		s.metaTubeImgMu.Unlock()
		select {
		case <-flight.done:
			if flight.err != nil {
				writeError(w, http.StatusBadGateway, flight.err.Error())
				return
			}
			writeMetaTubeImageOK(w, flight.data, flight.contentType)
		case <-r.Context().Done():
			writeError(w, http.StatusGatewayTimeout, "拉取 MetaTube 图片超时或已取消")
		}
		return
	}

	startEpoch := s.metaTubeImgEpoch
	flight := &metaTubeImgFlight{done: make(chan struct{})}
	if s.metaTubeImgFlights == nil {
		s.metaTubeImgFlights = make(map[string]*metaTubeImgFlight)
	}
	s.metaTubeImgFlights[cacheKey] = flight
	s.metaTubeImgMu.Unlock()

	go func() {
		imgCtx, cancel := context.WithTimeout(context.Background(), metaTubeImageTimeout)
		defer cancel()

		mt := metatube.NewClientFromConfig(cfg.MetaTube)
		data, ct, fetchErr := mt.FetchImage(imgCtx, kind, provider, id)
		if fetchErr == nil && strings.TrimSpace(ct) == "" {
			ct = http.DetectContentType(data)
		}

		s.metaTubeImgMu.Lock()
		if cur, ok := s.metaTubeImgFlights[cacheKey]; ok && cur == flight {
			delete(s.metaTubeImgFlights, cacheKey)
		}
		if fetchErr == nil {
			if s.metaTubeImgDownURL == baseURL {
				s.metaTubeImgDownURL = ""
				s.metaTubeImgDownUntil = time.Time{}
			}
			if s.metaTubeImgEpoch == startEpoch {
				s.storeMetaTubeImageCacheLocked(cacheKey, data, ct)
			}
		} else if isMetaTubeImageNetworkErr(nil, imgCtx, fetchErr) {
			s.metaTubeImgDownURL = baseURL
			s.metaTubeImgDownUntil = time.Now().Add(metaTubeImageCooldown)
		}
		flight.data = data
		flight.contentType = ct
		flight.err = fetchErr
		close(flight.done)
		s.metaTubeImgMu.Unlock()
	}()

	select {
	case <-flight.done:
		if flight.err != nil {
			writeError(w, http.StatusBadGateway, flight.err.Error())
			return
		}
		writeMetaTubeImageOK(w, flight.data, flight.contentType)
	case <-r.Context().Done():
		writeError(w, http.StatusGatewayTimeout, "拉取 MetaTube 图片超时或已取消")
	}
}

func hasNotifyPatchFields(p apiNotifyConfigPatch) bool {
	return p.Enabled != nil ||
		p.NotifyOnSuccess != nil ||
		p.NotifyOnError != nil ||
		p.SkipEmptyRun != nil ||
		p.SkipDryRun != nil ||
		p.ProxyURL != nil ||
		p.TelegramEnabled != nil ||
		p.TelegramBotToken != nil ||
		p.TelegramChatID != nil ||
		p.TelegramBaseURL != nil ||
		p.TelegramPollingEnabled != nil ||
		len(p.TelegramAllowedChatIDs) > 0 ||
		p.BarkEnabled != nil ||
		p.BarkURL != nil ||
		p.BarkKey != nil ||
		p.WebhookEnabled != nil ||
		p.WebhookURL != nil ||
		p.WebhookSecret != nil
}

func (s *Server) handleTestNotify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		apiNotifyConfigPatch
		Notify *apiNotifyConfigPatch `json:"notify"`
	}
	if err := readOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	patchIn := req.apiNotifyConfigPatch
	if req.Notify != nil {
		patchIn = *req.Notify
	}
	if !hasNotifyPatchFields(patchIn) {
		ok, results, err := s.engine.TestNotify(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      ok,
			"results": results,
		})
		return
	}

	apiWrapper := apiAppConfigPatch{Notify: &patchIn}
	cfgPatch, err := apiWrapper.toConfigPatch()
	if err != nil {
		writeError(w, http.StatusBadRequest, "telegram_allowed_chat_ids 格式错误")
		return
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	testCfg := cfg.Clone()
	testCfg.ApplyUpdate(cfgPatch)
	applySecretClearSentinels(&testCfg, cfgPatch)

	notifier := notify.New(notify.Options{
		Enabled:          testCfg.Notify.Enabled,
		NotifyOnSuccess:  testCfg.Notify.NotifyOnSuccess,
		NotifyOnError:    testCfg.Notify.NotifyOnError,
		SkipEmptyRun:     testCfg.Notify.SkipEmptyRun,
		SkipDryRun:       testCfg.Notify.SkipDryRun,
		ProxyURL:         testCfg.Notify.ProxyURL,
		TelegramEnabled:  testCfg.Notify.TelegramEnabled,
		TelegramBotToken: testCfg.Notify.TelegramBotToken,
		TelegramChatID:   testCfg.Notify.TelegramChatID,
		TelegramBaseURL:  testCfg.Notify.TelegramBaseURL,
		BarkEnabled:      testCfg.Notify.BarkEnabled,
		BarkURL:          testCfg.Notify.BarkURL,
		BarkKey:          testCfg.Notify.BarkKey,
		WebhookEnabled:   testCfg.Notify.WebhookEnabled,
		WebhookURL:       testCfg.Notify.WebhookURL,
		WebhookSecret:    testCfg.Notify.WebhookSecret,
	})
	results := notifier.SendTest(r.Context())
	if len(results) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"results": []notify.ChannelResult{},
		})
		return
	}
	allOK := true
	for _, res := range results {
		if !res.OK {
			allOK = false
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      allOK,
		"results": results,
	})
}

func (s *Server) handleExportConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	q := r.URL.Query()
	scope := strings.ToLower(strings.TrimSpace(q.Get("scope")))
	if scope == "" {
		scope = "all"
	}

	var (
		filename string
		payload  any
	)
	switch scope {
	case "words":
		filename = "kurakeep-words.json"
		payload = ensureNonNilWords(cfg.Words)
	case "all":
		filename = "kurakeep-config.json"
		includeSecrets := strings.EqualFold(q.Get("include_secrets"), "true") || q.Get("include_secrets") == "1"
		var exportCfg config.AppConfig
		if includeSecrets {
			exportCfg = cfg.Clone()
		} else {
			exportCfg = cfg.RedactedCopy()
		}
		exportCfg.Categories = exportCfg.EffectiveCategories()
		exportCfg.Words = ensureNonNilWords(exportCfg.Words)
		payload = exportCfg
	default:
		writeError(w, http.StatusBadRequest, "无效的导出范围 scope，可选 all 或 words")
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(payload)
}

func (s *Server) handleImportConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode string          `json:"mode"`
		Data json.RawMessage `json:"data"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "导入请求格式错误")
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "words_only" && mode != "full" {
		writeError(w, http.StatusBadRequest, "mode 必须为 words_only 或 full")
		return
	}
	if len(req.Data) == 0 || string(req.Data) == "null" {
		writeError(w, http.StatusBadRequest, "data 不能为空")
		return
	}

	var wordsPatch config.WordsConfigPatch
	if mode == "words_only" {
		var wrapper struct {
			Words *config.WordsConfigPatch `json:"words"`
		}
		if err := json.Unmarshal(req.Data, &wrapper); err == nil && wrapper.Words != nil {
			wordsPatch = *wrapper.Words
		} else if err := json.Unmarshal(req.Data, &wordsPatch); err != nil {
			writeError(w, http.StatusBadRequest, "词表 JSON 解析失败")
			return
		}
	}

	var fullIncoming config.AppConfig
	if mode == "full" {
		// Validate it parses as a JSON object before locking.
		var rawObj map[string]any
		if err := json.Unmarshal(req.Data, &rawObj); err != nil || len(rawObj) == 0 {
			writeError(w, http.StatusBadRequest, "完整配置 JSON 格式无效")
			return
		}
		fullIncoming = config.DefaultConfig()
		if err := json.Unmarshal(req.Data, &fullIncoming); err != nil {
			writeError(w, http.StatusBadRequest, "完整配置解析失败: "+err.Error())
			return
		}
		// Keep the incoming secret-clear sentinels intact until mergeImportedSecret.
		preview := fullIncoming.Clone()
		preview.Normalize()
		if err := preview.ValidateArticle(); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	var (
		preBackupName string
		savedCfg      config.AppConfig
	)
	lockErr := s.engine.WithMaintenanceLock(func() error {
		curCfg, err := s.db.LoadConfig(r.Context())
		if err != nil {
			return err
		}
		if s.db.BackupDir() != "" {
			bInfo, bErr := s.db.CreateBackup(r.Context(), "pre-import")
			if bErr != nil {
				return bErr
			}
			preBackupName = bInfo.Name
		}

		if mode == "words_only" {
			curCfg.ApplyUpdate(config.AppConfigPatch{Words: &wordsPatch})
			savedCfg = curCfg
		} else {
			fullIncoming.Cd2Token = mergeImportedSecret(fullIncoming.Cd2Token, curCfg.Cd2Token)
			fullIncoming.Cookies115 = mergeImportedSecret(fullIncoming.Cookies115, curCfg.Cookies115)
			fullIncoming.MetaTube.Token = mergeImportedSecret(fullIncoming.MetaTube.Token, curCfg.MetaTube.Token)
			fullIncoming.TPDB.APIKey = mergeImportedSecret(fullIncoming.TPDB.APIKey, curCfg.TPDB.APIKey)
			fullIncoming.Ai.APIKey = mergeImportedSecret(fullIncoming.Ai.APIKey, curCfg.Ai.APIKey)
			fullIncoming.Notify.TelegramBotToken = mergeImportedSecret(fullIncoming.Notify.TelegramBotToken, curCfg.Notify.TelegramBotToken)
			fullIncoming.Notify.BarkKey = mergeImportedSecret(fullIncoming.Notify.BarkKey, curCfg.Notify.BarkKey)
			fullIncoming.Notify.WebhookSecret = mergeImportedSecret(fullIncoming.Notify.WebhookSecret, curCfg.Notify.WebhookSecret)
			fullIncoming.Emby.APIKey = mergeImportedSecret(fullIncoming.Emby.APIKey, curCfg.Emby.APIKey)
			fullIncoming.Normalize()
			savedCfg = fullIncoming
		}

		if err := s.db.SaveConfig(r.Context(), savedCfg); err != nil {
			return err
		}
		s.invalidateOfflineCache()
		s.invalidateDiagnosticsCache()
		s.invalidateMetaTubeImageCache()
		s.engine.NotifyConfigChanged()
		return nil
	})
	if lockErr != nil {
		if errors.Is(lockErr, engine.ErrMaintenanceBusy) {
			writeError(w, http.StatusConflict, lockErr.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, lockErr.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"pre_import_backup": preBackupName,
		"config":            toAPIPublicConfig(savedCfg),
	})
}
