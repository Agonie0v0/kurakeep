package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/netguard"
	"github.com/Agonie0v0/kurakeep/internal/notify"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
)

const secretClearSentinel = "__CLEAR__"

func isExplicitNewSecret(incoming *string) bool {
	if incoming == nil {
		return false
	}
	trimmed := strings.TrimSpace(*incoming)
	return trimmed != "" && trimmed != secretClearSentinel
}

func isSecretClear(incoming *string) bool {
	return incoming != nil && strings.TrimSpace(*incoming) == secretClearSentinel
}

func canonicalHTTPOrigin(raw, defaultURL string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		s = strings.TrimSpace(defaultURL)
	}
	if s == "" {
		return "", false
	}
	u, err := url.Parse(s)
	if err != nil || u == nil {
		return "", false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if (scheme != "http" && scheme != "https") || host == "" {
		return "", false
	}
	port := strings.TrimSpace(u.Port())
	if port == "" {
		if scheme == "http" {
			port = "80"
		} else {
			port = "443"
		}
	}
	return scheme + "://" + net.JoinHostPort(host, port), true
}

func sameHTTPOrigin(savedRaw, incomingRaw, defaultURL string) bool {
	so, ok1 := canonicalHTTPOrigin(savedRaw, defaultURL)
	io, ok2 := canonicalHTTPOrigin(incomingRaw, defaultURL)
	return ok1 && ok2 && so == io
}

func canonicalCD2Origin(raw string) (string, bool) {
	target, useTLS := storage.NormalizeCd2Address(raw)
	target = strings.TrimSpace(target)
	if target == "" {
		return "", false
	}
	scheme := "http"
	if useTLS {
		scheme = "https"
	}
	if h, p, err := net.SplitHostPort(target); err == nil {
		host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), "."))
		port := strings.TrimSpace(p)
		if host == "" || port == "" {
			return "", false
		}
		return scheme + "://" + net.JoinHostPort(host, port), true
	}
	host := strings.ToLower(strings.TrimSuffix(strings.Trim(strings.TrimSpace(target), "[]"), "."))
	if host == "" {
		return "", false
	}
	port := "80"
	if useTLS {
		port = "443"
	}
	return scheme + "://" + net.JoinHostPort(host, port), true
}

func sameCD2Origin(savedRaw, incomingRaw string) bool {
	so, ok1 := canonicalCD2Origin(savedRaw)
	io, ok2 := canonicalCD2Origin(incomingRaw)
	return ok1 && ok2 && so == io
}

var metadataLookupNetIP func(ctx context.Context, host string) ([]netip.Addr, error)

func isCloudMetadataIP(addr netip.Addr) bool {
	return netguard.IsCloudMetadataIP(addr)
}

func isCloudMetadataHost(host string) bool {
	return netguard.IsCloudMetadataHost(host)
}

func validateNoCloudMetadataURL(rawURL string) error {
	return netguard.ValidateNoCloudMetadataURL(rawURL)
}

func dialNoCloudMetadataContext(ctx context.Context, network, address string) (net.Conn, error) {
	if metadataLookupNetIP != nil {
		orig := netguard.LookupNetIP
		netguard.LookupNetIP = metadataLookupNetIP
		defer func() { netguard.LookupNetIP = orig }()
	}
	return netguard.DialNoCloudMetadataContext(ctx, network, address)
}

func newMetadataSafeHTTPClient(timeout time.Duration, proxyURL string) (*http.Client, error) {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.Proxy = nil
	tr.DialContext = dialNoCloudMetadataContext
	var rt http.RoundTripper = tr
	if p := strings.TrimSpace(proxyURL); p != "" {
		u, err := url.Parse(p)
		if err != nil || u == nil || strings.TrimSpace(u.Host) == "" || strings.TrimSpace(u.Hostname()) == "" {
			return nil, errors.New("代理地址格式无效")
		}
		scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
		switch scheme {
		case "http", "https", "socks5", "socks5h":
		default:
			return nil, errors.New("代理地址仅支持 http、https、socks5 或 socks5h 协议")
		}
		if netguard.IsCloudMetadataHost(u.Hostname()) {
			return nil, errors.New("代理地址禁止指向云元数据或链路本地地址")
		}
		tr.Proxy = http.ProxyURL(u)
		rt = netguard.WrapProxyMetadataGuard(tr)
	}
	return &http.Client{
		Timeout:       timeout,
		Transport:     rt,
		CheckRedirect: netguard.CheckNoCloudMetadataRedirect(5),
	}, nil
}

var forbiddenPosixSystemDirs = []string{
	"/etc",
	"/proc",
	"/sys",
	"/dev",
	"/var/run",
}

func isWindowsDriveRootSyntax(raw string) bool {
	if len(raw) < 2 {
		return false
	}
	c := raw[0]
	isDrive := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
	if !isDrive || raw[1] != ':' {
		return false
	}
	rest := strings.Trim(strings.ReplaceAll(raw[2:], `\`, "/"), "/")
	return rest == ""
}

func matchForbiddenPosixSystemDir(rawSlash string) (string, bool) {
	cleaned := path.Clean(strings.ReplaceAll(strings.TrimSpace(rawSlash), `\`, "/"))
	if cleaned == "/" {
		return "/", true
	}
	lower := strings.ToLower(cleaned)
	for _, fp := range forbiddenPosixSystemDirs {
		if lower == fp || strings.HasPrefix(lower, fp+"/") {
			return fp, true
		}
	}
	return "", false
}

func normalizeOSPathForCompare(p string) string {
	c := filepath.Clean(p)
	if runtime.GOOS == "windows" {
		return strings.ToLower(c)
	}
	return c
}

func isWithinOSDir(parent, child string) bool {
	p := normalizeOSPathForCompare(parent)
	c := normalizeOSPathForCompare(child)
	rel, err := filepath.Rel(p, c)
	if err != nil {
		return false
	}
	rel = filepath.Clean(rel)
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func pathsOverlap(a, b string) bool {
	return isWithinOSDir(a, b) || isWithinOSDir(b, a)
}

func evalSymlinksBestEffort(absPath string) string {
	cur := filepath.Clean(absPath)
	var tail []string
	for {
		if realPath, err := filepath.EvalSymlinks(cur); err == nil {
			out := filepath.Clean(realPath)
			for i := len(tail) - 1; i >= 0; i-- {
				out = filepath.Join(out, tail[i])
			}
			return filepath.Clean(out)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(absPath)
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func validateLocalPathBoundary(rawPath, label, dataDir string) error {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return nil
	}
	if strings.ContainsRune(trimmed, 0) {
		return fmt.Errorf("%s 包含非法空字符", label)
	}
	if isWindowsDriveRootSyntax(trimmed) {
		return fmt.Errorf("%s 不能指向系统根目录 (%s)", label, trimmed)
	}
	if matched, bad := matchForbiddenPosixSystemDir(trimmed); bad {
		if matched == "/" {
			return fmt.Errorf("%s 不能指向系统根目录 (/)", label)
		}
		return fmt.Errorf("%s 不能指向系统敏感目录 (%s)", label, matched)
	}

	absPath, err := filepath.Abs(trimmed)
	if err != nil {
		return fmt.Errorf("%s 路径无效: %w", label, err)
	}
	absPath = filepath.Clean(absPath)
	if filepath.Dir(absPath) == absPath {
		return fmt.Errorf("%s 不能指向系统根目录 (%s)", label, absPath)
	}

	realPath := evalSymlinksBestEffort(absPath)
	if filepath.Dir(realPath) == realPath {
		return fmt.Errorf("%s 不能指向系统根目录 (%s)", label, realPath)
	}
	if matched, bad := matchForbiddenPosixSystemDir(filepath.ToSlash(realPath)); bad {
		if matched == "/" {
			return fmt.Errorf("%s 不能指向系统根目录 (/)", label)
		}
		return fmt.Errorf("%s 不能指向系统敏感目录 (%s)", label, matched)
	}

	if strings.TrimSpace(dataDir) != "" {
		if absData, dErr := filepath.Abs(strings.TrimSpace(dataDir)); dErr == nil {
			absData = filepath.Clean(absData)
			realData := evalSymlinksBestEffort(absData)
			if pathsOverlap(absPath, absData) || pathsOverlap(realPath, realData) {
				return fmt.Errorf("%s 不能等于、包含或位于服务器数据目录内", label)
			}
		}
	}
	return nil
}

func normalizedProxyOrigin(u *url.URL) (string, bool) {
	if u == nil {
		return "", false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if scheme == "" || host == "" {
		return "", false
	}
	port := strings.TrimSpace(u.Port())
	if port == "" {
		switch scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		case "socks5", "socks5h":
			port = "1080"
		}
	}
	if port != "" {
		return scheme + "://" + net.JoinHostPort(host, port), true
	}
	return scheme + "://" + host, true
}

func stripCrossHostMaskedProxyPassword(savedProxy, rawIncoming, resolvedProxy string) string {
	const maskedSentinel = "******"
	trimmedIn := strings.TrimSpace(rawIncoming)
	trimmedRes := strings.TrimSpace(resolvedProxy)
	if trimmedIn == "" || trimmedRes == "" {
		return resolvedProxy
	}
	inU, err1 := url.Parse(trimmedIn)
	if err1 != nil || inU == nil || inU.User == nil {
		return resolvedProxy
	}
	pwd, hasPwd := inU.User.Password()
	usedMask := (hasPwd && pwd == maskedSentinel) || inU.User.Username() == maskedSentinel
	if !usedMask {
		return resolvedProxy
	}
	savedU, err2 := url.Parse(strings.TrimSpace(savedProxy))
	savedOrig, okSaved := normalizedProxyOrigin(savedU)
	inOrig, okIn := normalizedProxyOrigin(inU)
	sameEndpoint := err2 == nil && okSaved && okIn && savedOrig == inOrig
	if sameEndpoint {
		return resolvedProxy
	}
	resU, err3 := url.Parse(trimmedRes)
	if err3 != nil || resU == nil {
		return resolvedProxy
	}
	if u := inU.User.Username(); u != "" && u != maskedSentinel {
		resU.User = url.User(u)
	} else {
		resU.User = nil
	}
	return resU.String()
}

func validateConfigLocalPaths(cfg config.AppConfig, dataDir string) error {
	checks := []struct {
		val   string
		label string
	}{
		{cfg.LocalRoot, "local_root"},
		{cfg.Strm.OutputRoot, "strm.output_root"},
		{cfg.Cover.LocalStrmRoot, "cover.local_strm_root"},
		{cfg.Cover.LocalMountPrefix, "cover.local_mount_prefix"},
		{cfg.Artwork.MetadataRoot, "artwork.metadata_root"},
	}
	for _, c := range checks {
		if err := validateLocalPathBoundary(c.val, c.label, dataDir); err != nil {
			return err
		}
	}
	return nil
}

func validatePatchedConfigLocalPaths(prevCfg, nextCfg config.AppConfig, patch config.AppConfigPatch, dataDir string) error {
	checks := []struct {
		passed bool
		prev   string
		next   string
		label  string
	}{
		{patch.LocalRoot != nil, prevCfg.LocalRoot, nextCfg.LocalRoot, "local_root"},
		{patch.Strm != nil && patch.Strm.OutputRoot != nil, prevCfg.Strm.OutputRoot, nextCfg.Strm.OutputRoot, "strm.output_root"},
		{patch.Cover != nil && patch.Cover.LocalStrmRoot != nil, prevCfg.Cover.LocalStrmRoot, nextCfg.Cover.LocalStrmRoot, "cover.local_strm_root"},
		{patch.Cover != nil && patch.Cover.LocalMountPrefix != nil, prevCfg.Cover.LocalMountPrefix, nextCfg.Cover.LocalMountPrefix, "cover.local_mount_prefix"},
		{patch.Artwork != nil && patch.Artwork.MetadataRoot != nil, prevCfg.Artwork.MetadataRoot, nextCfg.Artwork.MetadataRoot, "artwork.metadata_root"},
	}
	for _, c := range checks {
		if !c.passed {
			continue
		}
		if strings.TrimSpace(c.next) == strings.TrimSpace(c.prev) {
			continue
		}
		if err := validateLocalPathBoundary(c.next, c.label, dataDir); err != nil {
			return err
		}
	}
	return nil
}

func validateMediaRootLocalPath(cfg config.AppConfig, backend, rootPath, dataDir string) error {
	if !strings.EqualFold(strings.TrimSpace(backend), config.BackendLocal) {
		return nil
	}
	rp := strings.TrimSpace(rootPath)
	if rp == "" {
		return nil
	}
	if strings.ContainsRune(rp, 0) {
		return errors.New("本地媒体库根目录包含非法空字符")
	}
	if hasParentTraversalSegment(rp) {
		return errors.New("本地媒体库根目录不能包含路径穿越段 (..)")
	}

	lr := strings.TrimSpace(cfg.LocalRoot)
	if lr == "" {
		return validateLocalPathBoundary(rp, "本地媒体库根目录", dataDir)
	}

	// Explicit Windows drive root or Windows volume path (e.g. "C:\", "D:\Movies") is an independent
	// host path and must be validated directly without being blocked by an unused legacy cfg.LocalRoot.
	if isWindowsDriveRootSyntax(rp) || filepath.VolumeName(rp) != "" {
		return validateLocalPathBoundary(rp, "本地媒体库根目录", dataDir)
	}

	absLR, absLRErr := filepath.Abs(lr)
	if absLRErr == nil {
		absLR = filepath.Clean(absLR)
	}

	// Standalone POSIX absolute path (matching library.isStandaloneLocalRootPath): if rp is not "/" and
	// not inside absLR and not an existing virtual subdir under absLR, and exists as a standalone host
	// directory, validate rp directly without failing on an unused legacy cfg.LocalRoot.
	if filepath.IsAbs(rp) && cleanSlashPath(rp) != "/" {
		inLR := false
		if absLRErr == nil {
			if absRP, rpErr := filepath.Abs(rp); rpErr == nil && isWithinOSDir(absLR, filepath.Clean(absRP)) {
				inLR = true
			}
		}
		if !inLR {
			virtualExists := false
			if absLRErr == nil {
				relSlash := strings.TrimPrefix(cleanSlashPath(rp), "/")
				virtualOS := filepath.Join(absLR, filepath.FromSlash(relSlash))
				if st, statErr := os.Stat(virtualOS); statErr == nil && st.IsDir() {
					virtualExists = true
				}
			}
			if !virtualExists {
				if st, statErr := os.Stat(rp); statErr == nil && st.IsDir() {
					return validateLocalPathBoundary(rp, "本地媒体库根目录", dataDir)
				}
			}
		}
	}

	if err := validateLocalPathBoundary(lr, "local_root", dataDir); err != nil {
		return err
	}
	if absLRErr != nil {
		return fmt.Errorf("local_root 路径无效: %w", absLRErr)
	}

	// Virtual root "/" inside a validated cfg.LocalRoot maps directly to cfg.LocalRoot.
	if cleanSlashPath(rp) == "/" {
		return nil
	}

	// If rp is already an absolute OS path inside absLR (e.g. Linux localRoot or localRoot/sub), validate directly.
	if filepath.IsAbs(rp) {
		if absRP, rpErr := filepath.Abs(rp); rpErr == nil && isWithinOSDir(absLR, filepath.Clean(absRP)) {
			return validateLocalPathBoundary(absRP, "本地媒体库根目录", dataDir)
		}
	}

	// Resolve as a virtual subpath inside cfg.LocalRoot and check symlink/boundary containment.
	relSlash := strings.TrimPrefix(cleanSlashPath(rp), "/")
	virtualOS := filepath.Join(absLR, filepath.FromSlash(relSlash))
	if err := validateLocalPathBoundary(virtualOS, "本地媒体库根目录", dataDir); err != nil {
		return err
	}

	// Match library.isStandaloneLocalRootPath: if virtualOS exists as a directory inside localRoot,
	// it is strictly a virtual subpath and never falls back to a host OS path.
	if st, statErr := os.Stat(virtualOS); statErr == nil && st.IsDir() {
		return nil
	}

	// Otherwise, if rp could fall back to a host OS path (POSIX absolute path) or targets a forbidden
	// POSIX system path like /etc, validate rp itself against host boundaries.
	if filepath.IsAbs(rp) {
		return validateLocalPathBoundary(rp, "本地媒体库根目录", dataDir)
	}
	if matched, bad := matchForbiddenPosixSystemDir(rp); bad && matched != "/" {
		return fmt.Errorf("本地媒体库根目录不能指向系统敏感目录 (%s)", matched)
	}
	return nil
}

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
	if patch.Subtitle != nil && isClear(patch.Subtitle.GitHubToken) {
		cfg.Subtitle.GitHubToken = ""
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
	prevCfg := cfg.Clone()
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
	if err := validatePatchedConfigLocalPaths(prevCfg, cfg, patch, s.dbDataDir()); err != nil {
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
	s.invalidateStrmConfigCache()
	s.invalidatePlaybackClientIfChanged(prevCfg, cfg)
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
	s.invalidateStrmConfigCache()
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
	s.invalidateStrmConfigCache()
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

func applyStorageTestOverride(base config.AppConfig, ov storageTestOverride) (config.AppConfig, error) {
	out := base.Clone()
	if ov.Backend != nil && strings.TrimSpace(*ov.Backend) != "" {
		out.Backend = strings.ToLower(strings.TrimSpace(*ov.Backend))
	}
	cd2AddrOverridden := false
	if ov.Cd2Address != nil {
		cd2AddrOverridden = true
		out.Cd2Address = strings.TrimSpace(*ov.Cd2Address)
	}
	if ov.LocalRoot != nil {
		out.LocalRoot = strings.TrimSpace(*ov.LocalRoot)
	}
	if cd2AddrOverridden && !sameCD2Origin(base.Cd2Address, out.Cd2Address) {
		if isExplicitNewSecret(ov.Cd2Token) {
			out.Cd2Token = strings.TrimSpace(*ov.Cd2Token)
		} else if isSecretClear(ov.Cd2Token) {
			out.Cd2Token = ""
		} else {
			out.Cd2Token = ""
			if out.Backend == config.BackendCD2 && out.Cd2Address != "" && strings.TrimSpace(base.Cd2Token) != "" {
				return out, errors.New("CloudDrive2 目标地址已变更，请显式提供新的 Token")
			}
		}
	} else {
		out.Cd2Token = resolveSecretOverride(ov.Cd2Token, out.Cd2Token)
	}
	out.Cookies115 = resolveSecretOverride(ov.Cookies115, out.Cookies115)
	out.Normalize()
	return out, nil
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
	testCfg, ovErr := applyStorageTestOverride(cfg, ov)
	if ovErr != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"backend": testCfg.Backend,
			"message": ovErr.Error(),
		})
		return
	}
	if testCfg.Backend == config.BackendCD2 && strings.TrimSpace(testCfg.Cd2Address) == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"backend": testCfg.Backend,
			"message": "CloudDrive2 地址不能为空",
		})
		return
	}
	if testCfg.Backend == config.BackendLocal && strings.TrimSpace(testCfg.LocalRoot) == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"backend": testCfg.Backend,
			"message": "本地存储根目录不能为空",
		})
		return
	}
	if testCfg.Backend == config.BackendLocal || (ov.LocalRoot != nil && strings.TrimSpace(*ov.LocalRoot) != "") {
		if pathErr := validateLocalPathBoundary(testCfg.LocalRoot, "local_root", s.dbDataDir()); pathErr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"ok":      false,
				"backend": testCfg.Backend,
				"error":   pathErr.Error(),
				"message": pathErr.Error(),
			})
			return
		}
	}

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
	testCfg, ovErr := applyStorageTestOverride(cfg, req.storageTestOverride)
	if ovErr != nil {
		writeError(w, http.StatusBadRequest, ovErr.Error())
		return
	}
	if testCfg.Backend == config.BackendCD2 && strings.TrimSpace(testCfg.Cd2Address) == "" {
		writeError(w, http.StatusBadRequest, "CloudDrive2 地址不能为空")
		return
	}
	if testCfg.Backend == config.BackendLocal && strings.TrimSpace(testCfg.LocalRoot) == "" {
		writeError(w, http.StatusBadRequest, "本地存储根目录不能为空")
		return
	}
	if testCfg.Backend == config.BackendLocal || (req.storageTestOverride.LocalRoot != nil && strings.TrimSpace(*req.storageTestOverride.LocalRoot) != "") {
		if pathErr := validateLocalPathBoundary(testCfg.LocalRoot, "local_root", s.dbDataDir()); pathErr != nil {
			writeError(w, http.StatusBadRequest, pathErr.Error())
			return
		}
	}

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

func (s *Server) handleCreateDir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		storageTestOverride
		ParentRef string `json:"parent_ref"`
		Name      string `json:"name"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "新建目录请求格式错误")
		return
	}
	name, valid := validateEntryName(req.Name)
	if !valid {
		writeError(w, http.StatusBadRequest, "目录名不能为空，且不能包含 / 或 \\")
		return
	}

	ctx := r.Context()
	cfg, err := s.db.LoadConfig(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	testCfg, ovErr := applyStorageTestOverride(cfg, req.storageTestOverride)
	if ovErr != nil {
		writeError(w, http.StatusBadRequest, ovErr.Error())
		return
	}
	if testCfg.Backend == config.BackendCD2 && strings.TrimSpace(testCfg.Cd2Address) == "" {
		writeError(w, http.StatusBadRequest, "CloudDrive2 地址不能为空")
		return
	}
	if testCfg.Backend == config.BackendLocal && strings.TrimSpace(testCfg.LocalRoot) == "" {
		writeError(w, http.StatusBadRequest, "本地存储根目录不能为空")
		return
	}
	if testCfg.Backend == config.BackendLocal || (req.storageTestOverride.LocalRoot != nil && strings.TrimSpace(*req.storageTestOverride.LocalRoot) != "") {
		if pathErr := validateLocalPathBoundary(testCfg.LocalRoot, "local_root", s.dbDataDir()); pathErr != nil {
			writeError(w, http.StatusBadRequest, pathErr.Error())
			return
		}
	}

	client, err := s.engine.NewStorageClient(testCfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if closer, ok := client.(io.Closer); ok {
		defer closer.Close()
	}

	parent := strings.TrimSpace(req.ParentRef)
	if parent == "" {
		if strings.EqualFold(client.BackendName(), config.Backend115) {
			parent = "0"
		} else {
			parent = "/"
		}
	}

	resolved, err := client.ResolveDir(ctx, parent)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	id, err := client.Mkdir(ctx, resolved, name, explorerPacer(testCfg))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	s.invalidateInboxCache()
	s.auditExplorer(ctx, fmt.Sprintf("目录选择器新建文件夹: %s / %s", resolved, name))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"id":     id,
		"name":   name,
		"parent": resolved,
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

	var preflightErrors []notify.ChannelResult
	if np := cfgPatch.Notify; np != nil {
		if np.ProxyURL != nil {
			testCfg.Notify.ProxyURL = stripCrossHostMaskedProxyPassword(cfg.Notify.ProxyURL, *np.ProxyURL, testCfg.Notify.ProxyURL)
		}
		// Cross-origin credential protection: never inherit stored secrets when target URL changes origin.
		if np.TelegramBaseURL != nil && !sameHTTPOrigin(cfg.Notify.TelegramBaseURL, testCfg.Notify.TelegramBaseURL, "https://api.telegram.org") {
			if !isExplicitNewSecret(np.TelegramBotToken) {
				testCfg.Notify.TelegramBotToken = ""
				if testCfg.Notify.TelegramEnabled && !isSecretClear(np.TelegramBotToken) && strings.TrimSpace(cfg.Notify.TelegramBotToken) != "" {
					testCfg.Notify.TelegramEnabled = false
					preflightErrors = append(preflightErrors, notify.ChannelResult{
						Channel: "telegram",
						OK:      false,
						Message: "Telegram 目标地址已变更，请显式提供新的 Bot Token",
					})
				}
			}
		}
		if np.BarkURL != nil && !sameHTTPOrigin(cfg.Notify.BarkURL, testCfg.Notify.BarkURL, "https://api.day.app") {
			if !isExplicitNewSecret(np.BarkKey) {
				testCfg.Notify.BarkKey = ""
				if testCfg.Notify.BarkEnabled && !isSecretClear(np.BarkKey) && strings.TrimSpace(cfg.Notify.BarkKey) != "" {
					testCfg.Notify.BarkEnabled = false
					preflightErrors = append(preflightErrors, notify.ChannelResult{
						Channel: "bark",
						OK:      false,
						Message: "Bark 目标地址已变更，请显式提供新的 Device Key",
					})
				}
			}
		}
		if np.WebhookURL != nil && !sameHTTPOrigin(cfg.Notify.WebhookURL, testCfg.Notify.WebhookURL, "") {
			if !isExplicitNewSecret(np.WebhookSecret) {
				testCfg.Notify.WebhookSecret = ""
				if testCfg.Notify.WebhookEnabled && !isSecretClear(np.WebhookSecret) && strings.TrimSpace(cfg.Notify.WebhookSecret) != "" {
					testCfg.Notify.WebhookEnabled = false
					preflightErrors = append(preflightErrors, notify.ChannelResult{
						Channel: "webhook",
						OK:      false,
						Message: "Webhook 目标地址已变更，请显式提供新的 Webhook Secret",
					})
				}
			}
		}
	}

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
	results := append(preflightErrors, notifier.SendTest(r.Context())...)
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
		if err := validateConfigLocalPaths(preview, s.dbDataDir()); err != nil {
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
			fullIncoming.Translator.CustomHeaders = config.MergeImportedSensitiveMap(fullIncoming.Translator.CustomHeaders, curCfg.Translator.CustomHeaders)
			fullIncoming.Subtitle.GitHubToken = mergeImportedSecret(fullIncoming.Subtitle.GitHubToken, curCfg.Subtitle.GitHubToken)
			prevSubSources := make(map[string]config.CustomSubtitleSource, len(curCfg.Subtitle.CustomSources))
			for _, src := range curCfg.Subtitle.CustomSources {
				if id := strings.ToLower(strings.TrimSpace(src.ID)); id != "" {
					prevSubSources[id] = src
				}
			}
			for i := range fullIncoming.Subtitle.CustomSources {
				id := strings.ToLower(strings.TrimSpace(fullIncoming.Subtitle.CustomSources[i].ID))
				if prevSrc, ok := prevSubSources[id]; ok {
					fullIncoming.Subtitle.CustomSources[i].Headers = config.MergeImportedSensitiveMap(fullIncoming.Subtitle.CustomSources[i].Headers, prevSrc.Headers)
				}
			}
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
		s.invalidateStrmConfigCache()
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
