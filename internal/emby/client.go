package emby

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/netguard"
)

const (
	defaultTimeoutSec    = 15
	maxResponseBodyBytes = 4 << 20 // 4 MiB safety cap for Emby item queries
	verifyItemsLimit     = "50"
)

var (
	embyLookupNetIP func(ctx context.Context, host string) ([]netip.Addr, error)

	sharedEmbyTransport = func() *http.Transport {
		var tr *http.Transport
		if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
			tr = base.Clone()
		} else {
			tr = &http.Transport{}
		}
		tr.Proxy = nil
		tr.DialContext = dialEmbySafeContext
		return tr
	}()

	proxyTransportCache sync.Map // map[string]http.RoundTripper

	javCodeSearchRe = regexp.MustCompile(`(?i)(?:FC2-PPV-\d{5,7}|HEYZO-\d{3,4}|\d{6}[-_]\d{2,3}|\d{0,3}[A-Z]{2,6}-\d{2,5})`)

	genericPathSegments = map[string]struct{}{
		"media": {}, "movies": {}, "movie": {}, "video": {}, "videos": {},
		"tv": {}, "shows": {}, "mnt": {}, "data": {}, "share": {},
		"downloads": {}, "download": {}, "library": {}, "strm": {}, "cloud": {},
		"emby": {}, "jav": {}, "cn": {}, "115": {}, "cd2": {},
	}
)

// PathMapping maps a cloud storage prefix to the path visible inside Emby.
type PathMapping struct {
	CloudPrefix string `json:"cloud_prefix"`
	EmbyPrefix  string `json:"emby_prefix"`
}

// Options configures an Emby REST API client.
// It is intentionally decoupled from internal/config so this package compiles in isolation.
type Options struct {
	Enabled      bool
	BaseURL      string
	APIKey       string
	PathMappings []PathMapping
	TimeoutSec   int
	ProxyURL     string
}

// VerifyResult reports whether a target media folder or its .strm entry is visible in Emby.
type VerifyResult struct {
	Found    bool   `json:"found"`
	ItemID   string `json:"item_id,omitempty"`
	ItemName string `json:"item_name,omitempty"`
	EmbyPath string `json:"emby_path"`
	Reason   string `json:"reason,omitempty"`
}

// Client communicates with an Emby Server REST API.
type Client struct {
	opts       Options
	httpClient *http.Client
	proxyErr   error
	secrets    []string

	userMu       sync.Mutex
	cachedUserID string
	userResolved bool
}

// NewClient constructs an Emby Client with normalized options, timeout, and optional proxy.
func NewClient(opts Options) *Client {
	norm := Options{
		Enabled:    opts.Enabled,
		BaseURL:    strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/"),
		APIKey:     strings.TrimSpace(opts.APIKey),
		TimeoutSec: opts.TimeoutSec,
		ProxyURL:   strings.TrimSpace(opts.ProxyURL),
	}
	if norm.TimeoutSec <= 0 {
		norm.TimeoutSec = defaultTimeoutSec
	}
	if len(opts.PathMappings) > 0 {
		norm.PathMappings = make([]PathMapping, len(opts.PathMappings))
		copy(norm.PathMappings, opts.PathMappings)
	}

	httpClient, proxyErr := buildHTTPClient(time.Duration(norm.TimeoutSec)*time.Second, norm.ProxyURL)
	return &Client{
		opts:       norm,
		httpClient: httpClient,
		proxyErr:   proxyErr,
		secrets:    collectSecrets(norm),
	}
}

func collectSecrets(opts Options) []string {
	var out []string
	if opts.APIKey != "" {
		out = append(out, opts.APIKey)
	}
	if opts.ProxyURL != "" {
		if u, err := url.Parse(opts.ProxyURL); err == nil && u.User != nil {
			if pwd, ok := u.User.Password(); ok && pwd != "" {
				out = append(out, pwd)
			}
		}
	}
	return out
}

func isCloudMetadataIP(addr netip.Addr) bool {
	return netguard.IsCloudMetadataIP(addr)
}

func isCloudMetadataHost(host string) bool {
	return netguard.IsCloudMetadataHost(host)
}

func dialEmbySafeContext(ctx context.Context, network, address string) (net.Conn, error) {
	if embyLookupNetIP != nil {
		orig := netguard.LookupNetIP
		netguard.LookupNetIP = embyLookupNetIP
		defer func() { netguard.LookupNetIP = orig }()
	}
	return netguard.DialNoCloudMetadataContext(ctx, network, address)
}

func validateProxyURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("Emby 代理地址格式无效，请检查代理 URL")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("Emby 代理地址协议不支持（%s），仅支持 http://、https://、socks5:// 或 socks5h://", u.Scheme)
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return nil, errors.New("Emby 代理地址缺少主机名，请填写完整的代理 URL")
	}
	if netguard.IsCloudMetadataHost(u.Hostname()) {
		return nil, errors.New("Emby 代理地址禁止指向云元数据或链路本地地址")
	}
	return u, nil
}

func validateBaseURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return errors.New("Emby 服务地址不能为空")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("Emby 服务地址格式无效，请检查 URL 配置")
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || strings.TrimSpace(u.Hostname()) == "" {
		return errors.New("Emby 服务地址无效，需以 http:// 或 https:// 开头并包含主机名")
	}
	if netguard.IsCloudMetadataHost(u.Hostname()) {
		return fmt.Errorf("Emby 服务地址禁止访问云元数据或链路本地地址 (%s)", strings.ToLower(strings.TrimSpace(u.Hostname())))
	}
	return nil
}

var embyCheckRedirect = netguard.CheckNoCloudMetadataRedirect(5, "X-Emby-Token")

func buildHTTPClient(timeout time.Duration, proxyURL string) (*http.Client, error) {
	parsedProxy, err := validateProxyURL(proxyURL)
	if err != nil {
		return nil, err
	}
	if parsedProxy == nil {
		return &http.Client{
			Timeout:       timeout,
			Transport:     sharedEmbyTransport,
			CheckRedirect: embyCheckRedirect,
		}, nil
	}
	key := parsedProxy.String()
	if cached, ok := proxyTransportCache.Load(key); ok {
		return &http.Client{
			Timeout:       timeout,
			Transport:     cached.(http.RoundTripper),
			CheckRedirect: embyCheckRedirect,
		}, nil
	}
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	transport.DialContext = dialEmbySafeContext
	transport.Proxy = http.ProxyURL(parsedProxy)
	guarded := netguard.WrapProxyMetadataGuard(transport)
	actual, _ := proxyTransportCache.LoadOrStore(key, guarded)
	return &http.Client{
		Timeout:       timeout,
		Transport:     actual.(http.RoundTripper),
		CheckRedirect: embyCheckRedirect,
	}, nil
}

func (c *Client) sanitize(text string) string {
	out := text
	for _, s := range c.secrets {
		if s != "" {
			out = strings.ReplaceAll(out, s, "***")
		}
	}
	return out
}

func (c *Client) sanitizeError(err error) string {
	if err == nil {
		return ""
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		return c.sanitize(urlErr.Err.Error())
	}
	return c.sanitize(err.Error())
}

func (c *Client) checkReady() error {
	if c == nil {
		return errors.New("Emby 客户端未初始化")
	}
	if c.proxyErr != nil {
		return c.proxyErr
	}
	if err := validateBaseURL(c.opts.BaseURL); err != nil {
		return err
	}
	if c.opts.APIKey == "" {
		return errors.New("Emby 缺少 API Key 配置")
	}
	return nil
}

// Configured reports whether Emby integration is enabled and has both BaseURL and APIKey set.
func (c *Client) Configured() bool {
	return c != nil && c.opts.Enabled && c.opts.BaseURL != "" && c.opts.APIKey != ""
}

// MapCloudPath normalizes slashes and performs longest-prefix mapping from cloud path to Emby path.
func (c *Client) MapCloudPath(cloudPath string) string {
	rawTrim := strings.TrimSpace(cloudPath)
	if rawTrim == "" {
		return ""
	}
	// Distinguishes genuine UNC paths (\\NAS\Share or //NAS/Share without doubled internal slashes)
	// from accidental double-backslash POSIX cloud paths like `\\媒体库\\JAV\\SSIS-001\`.
	normCloud := normalizeCloudSlashPath(rawTrim)
	if normCloud == "" || c == nil || len(c.opts.PathMappings) == 0 {
		if strings.HasPrefix(normCloud, "//") && looksLikeDoubledCloudSlashes(rawTrim) {
			return normCloud[1:]
		}
		return normCloud
	}

	matchAgainstMappings := func(candidate string) (int, string, string) {
		bestLen := -1
		var bestCP, bestEP string
		for _, m := range c.opts.PathMappings {
			cp := normalizeCloudSlashPath(m.CloudPrefix)
			ep := strings.TrimSpace(m.EmbyPrefix)
			if cp == "" || ep == "" {
				continue
			}
			if !hasPathPrefix(candidate, cp) {
				continue
			}
			if len(cp) > bestLen {
				bestLen = len(cp)
				bestCP = cp
				bestEP = ep
			}
		}
		return bestLen, bestCP, bestEP
	}

	activeCloud := normCloud
	bestLen, bestCloudPrefix, bestEmbyPrefix := matchAgainstMappings(activeCloud)
	if bestLen < 0 && strings.HasPrefix(normCloud, "//") {
		singleSlash := normCloud[1:]
		if l, cp, ep := matchAgainstMappings(singleSlash); l >= 0 {
			activeCloud = singleSlash
			bestLen, bestCloudPrefix, bestEmbyPrefix = l, cp, ep
		}
	}

	if bestLen < 0 {
		if strings.HasPrefix(normCloud, "//") && looksLikeDoubledCloudSlashes(rawTrim) {
			return normCloud[1:]
		}
		return normCloud
	}

	suffix := extractRelativePathSuffix(activeCloud, bestCloudPrefix)
	return joinEmbyPath(bestEmbyPrefix, suffix)
}

// hasUnsafePathSegment reports whether raw contains NUL bytes or "." / ".." path segments.
func hasUnsafePathSegment(raw string) bool {
	if strings.ContainsRune(raw, '\x00') {
		return true
	}
	norm := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

// ReverseMapEmbyPath maps an Emby-visible path back to its cloud path using the longest matching EmbyPrefix.
// Returns ("", false) if c is nil, embyPath is empty, contains traversal segments, or no mapping matches.
func (c *Client) ReverseMapEmbyPath(embyPath string) (string, bool) {
	if c == nil || len(c.opts.PathMappings) == 0 {
		return "", false
	}
	rawTrim := strings.TrimSpace(embyPath)
	if rawTrim == "" || hasUnsafePathSegment(rawTrim) {
		return "", false
	}
	normEmby := normalizeCloudSlashPath(rawTrim)
	if normEmby == "" || hasUnsafePathSegment(normEmby) {
		return "", false
	}

	matchAgainstMappings := func(candidate string) (int, string, string) {
		bestLen := -1
		var bestCP, bestEP string
		for _, m := range c.opts.PathMappings {
			if hasUnsafePathSegment(m.CloudPrefix) || hasUnsafePathSegment(m.EmbyPrefix) {
				continue
			}
			cp := normalizeCloudSlashPath(m.CloudPrefix)
			ep := normalizeCloudSlashPath(m.EmbyPrefix)
			if cp == "" || ep == "" {
				continue
			}
			if !hasPathPrefix(candidate, ep) {
				continue
			}
			if len(ep) > bestLen {
				bestLen = len(ep)
				bestCP = cp
				bestEP = ep
			}
		}
		return bestLen, bestCP, bestEP
	}

	activeEmby := normEmby
	bestLen, bestCloudPrefix, bestEmbyPrefix := matchAgainstMappings(activeEmby)
	if bestLen < 0 && strings.HasPrefix(normEmby, "//") && looksLikeDoubledCloudSlashes(rawTrim) {
		singleSlash := normEmby[1:]
		if l, cp, ep := matchAgainstMappings(singleSlash); l >= 0 {
			activeEmby = singleSlash
			bestLen, bestCloudPrefix, bestEmbyPrefix = l, cp, ep
		}
	}
	if bestLen < 0 {
		return "", false
	}

	suffix := extractRelativePathSuffix(activeEmby, bestEmbyPrefix)
	if hasUnsafePathSegment(suffix) {
		return "", false
	}
	out := joinCloudPath(bestCloudPrefix, suffix)
	if out == "" || hasUnsafePathSegment(out) {
		return "", false
	}
	return out, true
}

func joinCloudPath(cloudPrefix, suffix string) string {
	cp := normalizeCloudSlashPath(cloudPrefix)
	cleanSuffix := strings.Trim(strings.ReplaceAll(suffix, "\\", "/"), "/")
	for strings.Contains(cleanSuffix, "//") {
		cleanSuffix = strings.ReplaceAll(cleanSuffix, "//", "/")
	}
	if cp == "" {
		if cleanSuffix == "" {
			return ""
		}
		return "/" + cleanSuffix
	}
	if cleanSuffix == "" {
		return cp
	}
	if cp == "/" {
		return "/" + cleanSuffix
	}
	if strings.HasSuffix(cp, "/") {
		return cp + cleanSuffix
	}
	return cp + "/" + cleanSuffix
}

func looksLikeDoubledCloudSlashes(raw string) bool {
	s := strings.TrimRight(strings.TrimSpace(raw), `/\`)
	if strings.HasPrefix(s, `\\`) {
		return strings.Contains(s[2:], `\\`)
	}
	if strings.HasPrefix(s, "//") {
		return strings.Contains(s[2:], "//")
	}
	return false
}

func collapseInternalSlashesPreserveUNC(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	isUNC := (strings.HasPrefix(s, `\\`) && !strings.HasPrefix(s, `\\\`)) ||
		(strings.HasPrefix(s, "//") && !strings.HasPrefix(s, "///"))
	s = strings.ReplaceAll(s, "\\", "/")
	for strings.Contains(s, "//") {
		s = strings.ReplaceAll(s, "//", "/")
	}
	if isUNC {
		if s == "/" {
			return "//"
		}
		return "/" + s
	}
	return s
}

func normalizeCloudSlashPath(raw string) string {
	s := collapseInternalSlashesPreserveUNC(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "//") {
		if len(s) > 2 {
			s = strings.TrimRight(s, "/")
		}
		return s
	}
	if hasWindowsDrivePrefix(s) {
		if len(s) == 2 {
			return s
		}
		trimmed := strings.TrimRight(s[2:], "/")
		if trimmed == "" {
			return s[:2] + "/"
		}
		return s[:2] + trimmed
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	if len(s) > 1 {
		s = strings.TrimRight(s, "/")
	}
	return s
}

func hasWindowsDrivePrefix(s string) bool {
	if len(s) < 2 || s[1] != ':' {
		return false
	}
	if len(s) > 2 && s[2] != '/' && s[2] != '\\' {
		return false
	}
	ch := s[0]
	return (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z')
}

func extractRelativePathSuffix(fullPath, prefix string) string {
	f := normalizeCloudSlashPath(fullPath)
	p := normalizeCloudSlashPath(prefix)
	if f == "" || p == "" {
		return ""
	}
	if hasWindowsDrivePrefix(p) && hasWindowsDrivePrefix(f) {
		fRest := strings.Trim(f[2:], "/")
		pRest := strings.Trim(p[2:], "/")
		if pRest == "" {
			return fRest
		}
		if strings.EqualFold(fRest, pRest) {
			return ""
		}
		if len(fRest) > len(pRest) && strings.EqualFold(fRest[:len(pRest)], pRest) && fRest[len(pRest)] == '/' {
			return strings.TrimLeft(fRest[len(pRest)+1:], "/")
		}
		return ""
	}
	if strings.HasPrefix(p, "//") && strings.HasPrefix(f, "//") {
		if strings.EqualFold(f, p) {
			return ""
		}
		if len(f) > len(p) && strings.EqualFold(f[:len(p)], p) && f[len(p)] == '/' {
			return strings.TrimLeft(f[len(p)+1:], "/")
		}
		return ""
	}
	if f == p {
		return ""
	}
	if p == "/" {
		return strings.TrimPrefix(f, "/")
	}
	return strings.TrimPrefix(f, p+"/")
}

func hasPathPrefix(fullPath, prefix string) bool {
	f := normalizeCloudSlashPath(fullPath)
	p := normalizeCloudSlashPath(prefix)
	if f == "" || p == "" {
		return false
	}

	// Windows drive paths (e.g. D:/Media or d:\media): case-insensitive drive & segments
	if hasWindowsDrivePrefix(f) || hasWindowsDrivePrefix(p) {
		if !hasWindowsDrivePrefix(f) || !hasWindowsDrivePrefix(p) {
			return false
		}
		if !strings.EqualFold(f[:2], p[:2]) {
			return false
		}
		fRest := strings.ToLower(strings.Trim(f[2:], "/"))
		pRest := strings.ToLower(strings.Trim(p[2:], "/"))
		if pRest == "" {
			return true
		}
		return fRest == pRest || strings.HasPrefix(fRest, pRest+"/")
	}

	// UNC paths (//NAS/Media or \\NAS\Media): case-insensitive server/share & segments
	if strings.HasPrefix(f, "//") || strings.HasPrefix(p, "//") {
		if !strings.HasPrefix(f, "//") || !strings.HasPrefix(p, "//") {
			return false
		}
		fl := strings.ToLower(strings.TrimRight(f, "/"))
		pl := strings.ToLower(strings.TrimRight(p, "/"))
		if pl == "" {
			return len(fl) > 2
		}
		return fl == pl || strings.HasPrefix(fl, pl+"/")
	}

	// POSIX paths (/media/jav)
	if f == p {
		return true
	}
	if p == "/" {
		return strings.HasPrefix(f, "/")
	}
	return strings.HasPrefix(f, p+"/")
}

func joinEmbyPath(embyPrefix, suffix string) string {
	embyPrefix = strings.TrimSpace(embyPrefix)
	if embyPrefix == "" {
		return strings.Trim(suffix, "/")
	}
	cleanSuffix := strings.Trim(strings.ReplaceAll(suffix, "\\", "/"), "/")
	for strings.Contains(cleanSuffix, "//") {
		cleanSuffix = strings.ReplaceAll(cleanSuffix, "//", "/")
	}

	// 1. UNC backslash style: \\NAS\Media
	if strings.HasPrefix(embyPrefix, `\\`) {
		rest := strings.ReplaceAll(embyPrefix[2:], "/", `\`)
		for strings.Contains(rest, `\\`) {
			rest = strings.ReplaceAll(rest, `\\`, `\`)
		}
		rest = strings.Trim(rest, `\`)
		base := `\\` + rest
		if cleanSuffix == "" {
			return base
		}
		winSuffix := strings.ReplaceAll(cleanSuffix, "/", `\`)
		if rest == "" {
			return `\\` + winSuffix
		}
		return base + `\` + winSuffix
	}

	// 2. UNC forward-slash style: //NAS/Media
	if strings.HasPrefix(embyPrefix, "//") {
		rest := strings.ReplaceAll(embyPrefix[2:], `\`, "/")
		for strings.Contains(rest, "//") {
			rest = strings.ReplaceAll(rest, "//", "/")
		}
		rest = strings.Trim(rest, "/")
		base := "//" + rest
		if cleanSuffix == "" {
			return base
		}
		if rest == "" {
			return "//" + cleanSuffix
		}
		return base + "/" + cleanSuffix
	}

	// 3. Windows drive letter: D:\Media (backslash) or D:/Media (forward slash)
	if hasWindowsDrivePrefix(embyPrefix) {
		drive := embyPrefix[:2]
		afterDrive := embyPrefix[2:]
		useBackslash := strings.HasPrefix(afterDrive, `\`) || (!strings.HasPrefix(afterDrive, "/") && strings.Contains(afterDrive, `\`))
		sep := "/"
		if useBackslash {
			sep = `\`
		}
		rest := strings.ReplaceAll(strings.ReplaceAll(afterDrive, `\`, "/"), "//", "/")
		for strings.Contains(rest, "//") {
			rest = strings.ReplaceAll(rest, "//", "/")
		}
		rest = strings.Trim(rest, "/")
		if useBackslash {
			rest = strings.ReplaceAll(rest, "/", `\`)
		}
		if rest == "" {
			if cleanSuffix == "" {
				return drive + sep
			}
			s := cleanSuffix
			if useBackslash {
				s = strings.ReplaceAll(s, "/", `\`)
			}
			return drive + sep + s
		}
		base := drive + sep + rest
		if cleanSuffix == "" {
			return base
		}
		s := cleanSuffix
		if useBackslash {
			s = strings.ReplaceAll(s, "/", `\`)
		}
		return base + sep + s
	}

	// 4. Backslash-only relative/Windows path without drive letter
	if strings.Contains(embyPrefix, `\`) && !strings.Contains(embyPrefix, "/") {
		cleanPrefix := strings.TrimRight(embyPrefix, `\`)
		if cleanSuffix == "" {
			return cleanPrefix
		}
		return cleanPrefix + `\` + strings.ReplaceAll(cleanSuffix, "/", `\`)
	}

	// 5. Standard POSIX path (/media/jav)
	cleanPrefix := strings.ReplaceAll(embyPrefix, `\`, "/")
	for strings.Contains(cleanPrefix, "//") {
		cleanPrefix = strings.ReplaceAll(cleanPrefix, "//", "/")
	}
	if len(cleanPrefix) > 1 {
		cleanPrefix = strings.TrimRight(cleanPrefix, "/")
	}
	if cleanSuffix == "" {
		return cleanPrefix
	}
	if cleanPrefix == "/" {
		return "/" + cleanSuffix
	}
	return cleanPrefix + "/" + cleanSuffix
}

type systemInfoResp struct {
	ServerName string `json:"ServerName"`
	Version    string `json:"Version"`
}

// TestConnection queries GET {baseURL}/System/Info to verify connectivity and API key validity.
func (c *Client) TestConnection(ctx context.Context) (serverName, version string, err error) {
	if err := c.checkReady(); err != nil {
		return "", "", err
	}
	endpoint := c.opts.BaseURL + "/System/Info"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", "", fmt.Errorf("构造 Emby 请求失败: %s", c.sanitizeError(err))
	}
	req.Header.Set("X-Emby-Token", c.opts.APIKey)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("连接 Emby 失败: %s", c.sanitizeError(err))
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if err != nil {
		return "", "", fmt.Errorf("读取 Emby 响应失败: %s", c.sanitize(err.Error()))
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", "", errors.New("Emby 认证失败，请检查 API Key 是否正确")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("Emby 连接失败 (HTTP %d)", resp.StatusCode)
	}

	var info systemInfoResp
	if err := json.Unmarshal(body, &info); err != nil {
		return "", "", errors.New("解析 Emby 系统信息失败，请确认地址是否为有效的 Emby 服务")
	}
	return strings.TrimSpace(info.ServerName), strings.TrimSpace(info.Version), nil
}

type mediaUpdateItem struct {
	Path       string `json:"Path"`
	UpdateType string `json:"UpdateType"`
}

type mediaUpdatedRequest struct {
	Updates []mediaUpdateItem `json:"Updates"`
}

// RefreshPaths maps cloud paths to Emby paths, deduplicates them, and notifies Emby to scan.
func (c *Client) RefreshPaths(ctx context.Context, cloudPaths []string) error {
	if err := c.checkReady(); err != nil {
		return err
	}
	seen := make(map[string]struct{}, len(cloudPaths))
	updates := make([]mediaUpdateItem, 0, len(cloudPaths))
	for _, p := range cloudPaths {
		mapped := c.MapCloudPath(p)
		if mapped == "" {
			continue
		}
		if _, dup := seen[mapped]; dup {
			continue
		}
		seen[mapped] = struct{}{}
		updates = append(updates, mediaUpdateItem{
			Path:       mapped,
			UpdateType: "Created",
		})
	}
	return c.postMediaUpdates(ctx, updates)
}

// RefreshDeletedPaths maps deleted cloud paths to Emby paths and notifies Emby of both
// the deleted entries ("Deleted") and their parent directories ("Modified"), skipping roots.
func (c *Client) RefreshDeletedPaths(ctx context.Context, cloudPaths []string) error {
	if err := c.checkReady(); err != nil {
		return err
	}
	type updateKey struct {
		path       string
		updateType string
	}
	seen := make(map[updateKey]struct{}, len(cloudPaths)*2)
	updates := make([]mediaUpdateItem, 0, len(cloudPaths)*2)
	addUpdate := func(p, updateType string) {
		if p == "" {
			return
		}
		k := updateKey{path: p, updateType: updateType}
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		updates = append(updates, mediaUpdateItem{
			Path:       p,
			UpdateType: updateType,
		})
	}
	for _, p := range cloudPaths {
		mapped := c.MapCloudPath(p)
		if mapped == "" {
			continue
		}
		addUpdate(mapped, "Deleted")
		if parent := embyParentDir(mapped); parent != "" {
			addUpdate(parent, "Modified")
		}
	}
	return c.postMediaUpdates(ctx, updates)
}

func (c *Client) postMediaUpdates(ctx context.Context, updates []mediaUpdateItem) error {
	if len(updates) == 0 {
		return nil
	}

	payload, err := json.Marshal(mediaUpdatedRequest{Updates: updates})
	if err != nil {
		return errors.New("序列化 Emby 刷新请求失败")
	}
	endpoint := c.opts.BaseURL + "/Library/Media/Updated"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("构造 Emby 刷新请求失败: %s", c.sanitizeError(err))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Emby-Token", c.opts.APIKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("通知 Emby 刷新媒体库失败: %s", c.sanitizeError(err))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBodyBytes))

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return errors.New("Emby 认证失败，请检查 API Key 是否正确")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Emby 刷新媒体库失败 (HTTP %d)", resp.StatusCode)
	}
	return nil
}

func embyParentDir(p string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	// UNC backslash style: \\server\share\dir\file
	if strings.HasPrefix(s, `\\`) {
		trimmed := strings.TrimRight(s[2:], `\`)
		if trimmed == "" {
			return ""
		}
		parts := strings.Split(trimmed, `\`)
		// Skip UNC share root (\\server\share) and shallower paths
		if len(parts) <= 3 {
			return ""
		}
		return `\\` + strings.Join(parts[:len(parts)-1], `\`)
	}
	// UNC forward-slash style: //server/share/dir/file
	if strings.HasPrefix(s, "//") {
		trimmed := strings.TrimRight(s[2:], "/")
		if trimmed == "" {
			return ""
		}
		parts := strings.Split(trimmed, "/")
		if len(parts) <= 3 {
			return ""
		}
		return "//" + strings.Join(parts[:len(parts)-1], "/")
	}
	// Windows drive letter: D:\... or D:/...
	if hasWindowsDrivePrefix(s) {
		drive := s[:2]
		rest := s[2:]
		sep := "/"
		if strings.HasPrefix(rest, `\`) || (!strings.HasPrefix(rest, "/") && strings.Contains(rest, `\`)) {
			sep = `\`
		}
		normRest := strings.Trim(strings.ReplaceAll(rest, `\`, "/"), "/")
		if normRest == "" {
			return ""
		}
		idx := strings.LastIndex(normRest, "/")
		if idx <= 0 {
			// Parent would be drive root (D:\ or D:/) -> skip
			return ""
		}
		parentRest := normRest[:idx]
		if sep == `\` {
			parentRest = strings.ReplaceAll(parentRest, "/", `\`)
		}
		return drive + sep + parentRest
	}
	// Backslash-only path without drive letter
	if strings.Contains(s, `\`) && !strings.Contains(s, "/") {
		trimmed := strings.TrimRight(s, `\`)
		idx := strings.LastIndex(trimmed, `\`)
		if idx <= 0 {
			return ""
		}
		return trimmed[:idx]
	}
	// POSIX path
	trimmed := strings.TrimRight(s, "/")
	if trimmed == "" {
		return ""
	}
	idx := strings.LastIndex(trimmed, "/")
	if idx <= 0 {
		// Parent would be "/" or relative root -> skip
		return ""
	}
	return trimmed[:idx]
}

type embyItem struct {
	ID   string `json:"Id"`
	Name string `json:"Name"`
	Path string `json:"Path"`
	Type string `json:"Type"`
}

type embyItemsResp struct {
	Items            []embyItem `json:"Items"`
	TotalRecordCount int        `json:"TotalRecordCount"`
}

// VerifyOptions configures enhanced Emby visibility verification.
type VerifyOptions struct {
	SearchHint         string
	ExtraTerms         []string // Additional fallback search terms (e.g. NFO title or inner video stems)
	AltMatchPaths      []string // Additional path/tail candidates (e.g. STRM relative category/folder path)
	FallbackRecentScan bool     // When SearchTerm queries miss, scan recently created items by Path
}

// VerifyItemVisible queries Emby items by searchHint (with fallback to leaf folder stem / JAV code)
// and verifies whether any item path matches the mapped Emby directory (including .strm files inside the target folder).
func (c *Client) VerifyItemVisible(ctx context.Context, cloudTargetDir, searchHint string) (VerifyResult, error) {
	return c.VerifyItemVisibleWithOptions(ctx, cloudTargetDir, VerifyOptions{
		SearchHint: searchHint,
	})
}

// VerifyItemVisibleWithOptions queries Emby using primary + fallback terms and matches against
// the mapped Emby directory as well as optional alternate paths/tails (e.g. STRM layout).
func (c *Client) VerifyItemVisibleWithOptions(ctx context.Context, cloudTargetDir string, opts VerifyOptions) (VerifyResult, error) {
	if err := c.checkReady(); err != nil {
		return VerifyResult{}, err
	}
	embyDir := c.MapCloudPath(cloudTargetDir)
	if embyDir == "" {
		return VerifyResult{Found: false, Reason: "目标路径为空"}, errors.New("目标路径不能为空")
	}

	matchDirs := make([]string, 0, 1+len(opts.AltMatchPaths))
	matchSeen := make(map[string]struct{}, 1+len(opts.AltMatchPaths))
	addMatchDir := func(p string) {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			return
		}
		key := normalizeForMatch(trimmed)
		if key == "" {
			return
		}
		if _, dup := matchSeen[key]; dup {
			return
		}
		matchSeen[key] = struct{}{}
		matchDirs = append(matchDirs, trimmed)
	}
	addMatchDir(embyDir)
	for _, alt := range opts.AltMatchPaths {
		addMatchDir(alt)
	}

	terms := buildVerifySearchTerms(embyDir, opts.SearchHint)
	termSeen := make(map[string]struct{}, len(terms)+len(opts.ExtraTerms))
	for _, t := range terms {
		termSeen[strings.ToLower(t)] = struct{}{}
	}
	for _, extra := range opts.ExtraTerms {
		t := strings.TrimSpace(extra)
		if t == "" || t == "/" || t == "//" || t == "." || t == `\` {
			continue
		}
		key := strings.ToLower(t)
		if _, dup := termSeen[key]; dup {
			continue
		}
		termSeen[key] = struct{}{}
		terms = append(terms, t)
	}

	totalCandidates := 0
	for _, term := range terms {
		items, err := c.searchVerifyItems(ctx, term)
		if err != nil {
			return VerifyResult{EmbyPath: embyDir}, err
		}
		totalCandidates += len(items)
		if vr, ok := matchBestVerifyItem(items, matchDirs, embyDir); ok {
			return vr, nil
		}
	}

	if opts.FallbackRecentScan {
		recent, err := c.searchVerifyRecentItems(ctx)
		if err != nil {
			return VerifyResult{EmbyPath: embyDir}, err
		}
		totalCandidates += len(recent)
		if vr, ok := matchBestVerifyItem(recent, matchDirs, embyDir); ok {
			return vr, nil
		}
	}

	reason := "Emby 未检索到匹配的媒体项"
	if totalCandidates > 0 {
		reason = fmt.Sprintf("Emby 返回 %d 条候选，但路径均未命中目标目录", totalCandidates)
	}
	return VerifyResult{
		Found:    false,
		EmbyPath: embyDir,
		Reason:   reason,
	}, nil
}

func matchBestVerifyItem(items []embyItem, matchDirs []string, embyDir string) (VerifyResult, bool) {
	bestIdx := -1
	bestScore := 0
	for i, item := range items {
		for dirIdx, candidateDir := range matchDirs {
			score := scoreItemPathMatch(candidateDir, item.Path, item.Type)
			if score > 0 && dirIdx == 0 {
				// Strongly prefer exact mapped Emby directory over fallback tail matches.
				score += 20
			}
			if score > bestScore {
				bestScore = score
				bestIdx = i
			}
		}
	}
	if bestIdx < 0 {
		return VerifyResult{}, false
	}
	matched := items[bestIdx]
	matchedPath := strings.TrimSpace(matched.Path)
	if matchedPath == "" {
		matchedPath = embyDir
	}
	return VerifyResult{
		Found:    true,
		ItemID:   matched.ID,
		ItemName: matched.Name,
		EmbyPath: matchedPath,
	}, true
}

func buildVerifySearchTerms(embyDir, searchHint string) []string {
	var terms []string
	seen := make(map[string]struct{}, 4)
	add := func(t string) {
		t = strings.TrimSpace(t)
		if t == "" || t == "/" || t == "//" || t == "." || t == `\` {
			return
		}
		if len(t) == 2 && t[1] == ':' {
			return
		}
		key := strings.ToLower(t)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		terms = append(terms, t)
	}

	leaf := path.Base(strings.TrimRight(strings.ReplaceAll(embyDir, "\\", "/"), "/"))
	if strings.HasSuffix(strings.ToLower(leaf), ".strm") {
		leaf = leaf[:len(leaf)-len(".strm")]
	}

	add(searchHint)
	add(leaf)
	if code := javCodeSearchRe.FindString(leaf); code != "" {
		add(code)
		if len(leaf) > len(code) && strings.EqualFold(leaf[:len(code)], code) {
			tail := strings.TrimLeft(leaf[len(code):], " \t-_—–·.")
			add(tail)
		}
	}
	if code := javCodeSearchRe.FindString(searchHint); code != "" {
		add(code)
	}
	if fields := strings.Fields(leaf); len(fields) >= 2 && len([]rune(fields[0])) >= 4 {
		add(fields[0])
	}

	if len(terms) == 0 {
		return []string{""}
	}
	return terms
}

func (c *Client) searchVerifyItems(ctx context.Context, term string) ([]embyItem, error) {
	params := url.Values{}
	params.Set("Recursive", "true")
	params.Set("Fields", "Path")
	params.Set("Limit", verifyItemsLimit)
	if term != "" {
		params.Set("SearchTerm", term)
	}
	return c.queryVerifyItems(ctx, params)
}

func (c *Client) searchVerifyRecentItems(ctx context.Context) ([]embyItem, error) {
	params := url.Values{}
	params.Set("Recursive", "true")
	params.Set("IncludeItemTypes", "Movie,Video,Episode")
	params.Set("Fields", "Path")
	params.Set("SortBy", "DateCreated")
	params.Set("SortOrder", "Descending")
	params.Set("Limit", "200")
	return c.queryVerifyItems(ctx, params)
}

func (c *Client) queryVerifyItems(ctx context.Context, params url.Values) ([]embyItem, error) {
	endpoint := c.opts.BaseURL + "/Items?" + params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("构造 Emby 查询请求失败: %s", c.sanitizeError(err))
	}
	req.Header.Set("X-Emby-Token", c.opts.APIKey)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("查询 Emby 媒体项失败: %s", c.sanitizeError(err))
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("读取 Emby 查询响应失败: %s", c.sanitize(err.Error()))
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, errors.New("Emby 认证失败，请检查 API Key 是否正确")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("查询 Emby 媒体项失败 (HTTP %d)", resp.StatusCode)
	}

	var parsed embyItemsResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, errors.New("解析 Emby 媒体列表响应失败")
	}
	return parsed.Items, nil
}

func normalizeForMatch(p string) string {
	s := collapseInternalSlashesPreserveUNC(p)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "//") {
		if len(s) > 2 {
			s = strings.TrimRight(s, "/")
		}
		return strings.ToLower(s)
	}
	s = strings.TrimRight(s, "/")
	return strings.ToLower(s)
}

func isSafeRelativeNeedle(normDir, normItem string) bool {
	if hasWindowsDrivePrefix(normDir) || strings.HasPrefix(normDir, "//") {
		return false
	}
	needle := strings.Trim(normDir, "/")
	if len(needle) < 5 {
		return false
	}
	segs := strings.Split(needle, "/")
	if len(segs) < 2 {
		return false
	}
	if len(segs) == 2 {
		_, g0 := genericPathSegments[segs[0]]
		_, g1 := genericPathSegments[segs[1]]
		if g0 && g1 {
			return false
		}
	}
	if strings.HasSuffix(normItem, "/"+needle) || strings.HasSuffix(normItem, "/"+needle+".strm") {
		return true
	}
	marker := "/" + needle + "/"
	idx := strings.LastIndex(normItem, marker)
	if idx < 0 {
		return false
	}
	rem := strings.Trim(normItem[idx+len(marker):], "/")
	if rem == "" {
		return true
	}
	// Allow at most 3 levels inside target directory (e.g. <movie>.strm, sub/<movie>.strm, or sub/part/<movie>.strm)
	return strings.Count(rem, "/") <= 2
}

// scoreItemPathMatch returns >0 when itemPath belongs to or matches embyDir (case-insensitive),
// preferring .strm / non-folder media items inside the target directory.
func scoreItemPathMatch(embyDir, itemPath, itemType string) int {
	normDir := normalizeForMatch(embyDir)
	normItem := normalizeForMatch(itemPath)
	if normDir == "" || normItem == "" {
		return 0
	}

	isStrm := strings.HasSuffix(normItem, ".strm")
	isFolder := strings.EqualFold(strings.TrimSpace(itemType), "Folder")

	baseScore := 0
	switch {
	case normItem == normDir:
		baseScore = 30
	case strings.HasPrefix(normItem, normDir+"/"):
		baseScore = 40
	case normItem == normDir+".strm":
		baseScore = 35
	default:
		if isSafeRelativeNeedle(normDir, normItem) {
			baseScore = 20
		}
	}

	if baseScore == 0 {
		return 0
	}
	if isStrm {
		baseScore += 10
	}
	if !isFolder {
		baseScore += 5
	}
	return baseScore
}
