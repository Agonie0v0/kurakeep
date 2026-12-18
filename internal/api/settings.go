package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/notify"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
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
	if patch.TPDB != nil && isClear(patch.TPDB.APIKey) {
		cfg.TPDB.APIKey = ""
	}
	if patch.Scraper != nil && patch.Scraper.Providers != nil {
		for rawID, pp := range *patch.Scraper.Providers {
			id := strings.ToUpper(strings.TrimSpace(rawID))
			if id == "" {
				continue
			}
			cur, ok := cfg.Scraper.Providers[id]
			if !ok {
				continue
			}
			if isClear(pp.APIKey) {
				cur.APIKey = ""
			}
			if isClear(pp.Token) {
				cur.Token = ""
			}
			if isClear(pp.Cookie) {
				cur.Cookie = ""
			}
			cfg.Scraper.Providers[id] = cur
		}
	}
	if patch.Translator != nil && isClear(patch.Translator.APIKey) {
		cfg.Translator.APIKey = ""
	}
	if patch.Subtitle != nil && isClear(patch.Subtitle.OpenSubtitlesAPIKey) {
		cfg.Subtitle.OpenSubtitlesAPIKey = ""
	}
	if patch.OpenAPI != nil && isClear(patch.OpenAPI.WebhookSecret) {
		cfg.OpenAPI.WebhookSecret = ""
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
	if patch.Strm != nil && isClear(patch.Strm.SignSecret) {
		cfg.Strm.SignSecret = ""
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
	prevCats := cfg.EffectiveCategories()
	cfg.ApplyUpdate(patch)
	applySecretClearSentinels(&cfg, patch)
	if cfg.Strm.Enabled && strings.TrimSpace(cfg.Strm.SignSecret) == "" {
		secret, genErr := strm.GenerateSignSecret()
		if genErr != nil {
			writeError(w, http.StatusInternalServerError, genErr.Error())
			return
		}
		cfg.Strm.SignSecret = secret
	}
	if err := cfg.ValidateArticle(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.db.SaveConfig(r.Context(), cfg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if patch.Categories != nil {
		s.syncCategoryWatchToLibraryRoots(r.Context(), prevCats, cfg.EffectiveCategories())
	}
	s.invalidateOfflineCache()
	s.invalidateDiagnosticsCache()
	s.invalidatePlaybackClient()
	if patch.Scraper != nil || patch.Translator != nil || patch.TPDB != nil {
		s.invalidateScraperImageCache()
	}
	s.engine.NotifyConfigChanged()
	writeJSON(w, http.StatusOK, toAPIPublicConfig(cfg))
}

func (s *Server) syncCategoryWatchToLibraryRoots(ctx context.Context, prevCats, newCats []config.CategoryConfig) {
	roots, err := s.db.ListLibraryRoots(ctx, "", "")
	if err != nil || len(roots) == 0 {
		return
	}
	prevByID := make(map[string]config.CategoryConfig, len(prevCats))
	for _, c := range prevCats {
		prevByID[strings.ToLower(strings.TrimSpace(c.ID))] = c
	}
	newByID := make(map[string]config.CategoryConfig, len(newCats))
	for _, c := range newCats {
		newByID[strings.ToLower(strings.TrimSpace(c.ID))] = c
	}
	for _, r := range roots {
		if r.RootKind != "" && r.RootKind != "library" {
			continue
		}
		catID := strings.ToLower(strings.TrimSpace(r.CategoryID))
		cat, ok := newByID[catID]
		prevCat, hadPrev := prevByID[catID]
		if !ok {
			if hadPrev && prevCat.Enabled && prevCat.WatchEnabled && r.WatchEnabled {
				r.WatchEnabled = false
				_ = s.db.UpsertLibraryRoot(ctx, &r)
			}
			continue
		}
		catChanged := !hadPrev || prevCat.Enabled != cat.Enabled || prevCat.WatchEnabled != cat.WatchEnabled || prevCat.WatchIntervalSec != cat.WatchIntervalSec
		if !catChanged {
			continue
		}
		desiredWatch := cat.Enabled && cat.WatchEnabled
		if r.WatchEnabled == desiredWatch && r.WatchIntervalSec == cat.WatchIntervalSec {
			continue
		}
		r.WatchEnabled = desiredWatch
		r.WatchIntervalSec = cat.WatchIntervalSec
		_ = s.db.UpsertLibraryRoot(ctx, &r)
	}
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
	LocalRoot  *string `json:"local_root"`
}

func applyStorageTestOverride(base config.AppConfig, ov storageTestOverride) config.AppConfig {
	out := base.Clone()
	if ov.Backend != nil && strings.TrimSpace(*ov.Backend) != "" {
		out.Backend = strings.ToLower(strings.TrimSpace(*ov.Backend))
	}
	if ov.Cd2Address != nil && strings.TrimSpace(*ov.Cd2Address) != "" {
		out.Cd2Address = strings.TrimSpace(*ov.Cd2Address)
	}
	if ov.LocalRoot != nil && strings.TrimSpace(*ov.LocalRoot) != "" {
		out.LocalRoot = strings.TrimSpace(*ov.LocalRoot)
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

	// CD2 and local verify connection by listing the root. Reuse that result.
	// A 115 credential check should not enumerate the user's entire drive.
	var entries []storage.Entry
	if strings.EqualFold(client.BackendName(), config.BackendCD2) || strings.EqualFold(client.BackendName(), config.BackendLocal) {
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
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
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
			fullIncoming.TPDB.APIKey = mergeImportedSecret(fullIncoming.TPDB.APIKey, curCfg.TPDB.APIKey)
			fullIncoming.Translator.APIKey = mergeImportedSecret(fullIncoming.Translator.APIKey, curCfg.Translator.APIKey)
			fullIncoming.Subtitle.OpenSubtitlesAPIKey = mergeImportedSecret(fullIncoming.Subtitle.OpenSubtitlesAPIKey, curCfg.Subtitle.OpenSubtitlesAPIKey)
			fullIncoming.OpenAPI.WebhookSecret = mergeImportedSecret(fullIncoming.OpenAPI.WebhookSecret, curCfg.OpenAPI.WebhookSecret)
			fullIncoming.Scraper.ProxyURL = config.MergeImportedProxyURL(fullIncoming.Scraper.ProxyURL, curCfg.Scraper.ProxyURL)
			fullIncoming.Notify.ProxyURL = config.MergeImportedProxyURL(fullIncoming.Notify.ProxyURL, curCfg.Notify.ProxyURL)
			for rawID, p := range fullIncoming.Scraper.Providers {
				id := strings.ToUpper(strings.TrimSpace(rawID))
				if curP, ok := curCfg.Scraper.Providers[id]; ok {
					p.APIKey = mergeImportedSecret(p.APIKey, curP.APIKey)
					p.Token = mergeImportedSecret(p.Token, curP.Token)
					p.Cookie = mergeImportedSecret(p.Cookie, curP.Cookie)
					p.Headers = config.MergeImportedSensitiveMap(p.Headers, curP.Headers)
					p.Extra = config.MergeImportedSensitiveMap(p.Extra, curP.Extra)
					fullIncoming.Scraper.Providers[rawID] = p
				}
			}
			prevPlugins := make(map[string]config.CustomPluginConfig, len(curCfg.Scraper.CustomPlugins))
			for _, pl := range curCfg.Scraper.CustomPlugins {
				if id := strings.ToLower(strings.TrimSpace(pl.ID)); id != "" {
					prevPlugins[id] = pl
				}
			}
			for i := range fullIncoming.Scraper.CustomPlugins {
				id := strings.ToLower(strings.TrimSpace(fullIncoming.Scraper.CustomPlugins[i].ID))
				if prevPL, ok := prevPlugins[id]; ok {
					fullIncoming.Scraper.CustomPlugins[i].Headers = config.MergeImportedSensitiveMap(fullIncoming.Scraper.CustomPlugins[i].Headers, prevPL.Headers)
				}
			}
			fullIncoming.Ai.APIKey = mergeImportedSecret(fullIncoming.Ai.APIKey, curCfg.Ai.APIKey)
			fullIncoming.Notify.TelegramBotToken = mergeImportedSecret(fullIncoming.Notify.TelegramBotToken, curCfg.Notify.TelegramBotToken)
			fullIncoming.Notify.BarkKey = mergeImportedSecret(fullIncoming.Notify.BarkKey, curCfg.Notify.BarkKey)
			fullIncoming.Notify.WebhookSecret = mergeImportedSecret(fullIncoming.Notify.WebhookSecret, curCfg.Notify.WebhookSecret)
			fullIncoming.Emby.APIKey = mergeImportedSecret(fullIncoming.Emby.APIKey, curCfg.Emby.APIKey)
			fullIncoming.Strm.SignSecret = mergeImportedSecret(fullIncoming.Strm.SignSecret, curCfg.Strm.SignSecret)
			fullIncoming.Normalize()
			if fullIncoming.Strm.Enabled && strings.TrimSpace(fullIncoming.Strm.SignSecret) == "" {
				secret, genErr := strm.GenerateSignSecret()
				if genErr != nil {
					return genErr
				}
				fullIncoming.Strm.SignSecret = secret
			}
			savedCfg = fullIncoming
		}

		if err := s.db.SaveConfig(r.Context(), savedCfg); err != nil {
			return err
		}
		if mode == "full" {
			s.syncCategoryWatchToLibraryRoots(r.Context(), curCfg.EffectiveCategories(), savedCfg.EffectiveCategories())
		}
		s.invalidateOfflineCache()
		s.invalidateDiagnosticsCache()
		s.invalidateScraperImageCache()
		s.invalidatePlaybackClient()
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
