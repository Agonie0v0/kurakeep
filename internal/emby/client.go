package emby

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

const (
	defaultTimeoutSec    = 15
	maxResponseBodyBytes = 4 << 20 // 4 MiB safety cap for Emby item queries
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

func validateProxyURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("Emby 代理地址格式无效，请检查 http:// 或 https:// 代理 URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("Emby 代理地址协议不支持（%s），仅支持 http:// 或 https://", u.Scheme)
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return nil, errors.New("Emby 代理地址缺少主机名，请填写完整的 http:// 或 https:// 代理 URL")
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
	return nil
}

func buildHTTPClient(timeout time.Duration, proxyURL string) (*http.Client, error) {
	parsedProxy, err := validateProxyURL(proxyURL)
	if err != nil {
		return nil, err
	}
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	if parsedProxy != nil {
		transport.Proxy = http.ProxyURL(parsedProxy)
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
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
	normCloud := normalizeCloudSlashPath(cloudPath)
	if normCloud == "" || c == nil || len(c.opts.PathMappings) == 0 {
		return normCloud
	}

	bestLen := -1
	var bestCloudPrefix string
	var bestEmbyPrefix string

	for _, m := range c.opts.PathMappings {
		cp := normalizeCloudSlashPath(m.CloudPrefix)
		ep := strings.TrimSpace(m.EmbyPrefix)
		if cp == "" || ep == "" {
			continue
		}
		if !hasPathPrefix(normCloud, cp) {
			continue
		}
		if len(cp) > bestLen {
			bestLen = len(cp)
			bestCloudPrefix = cp
			bestEmbyPrefix = ep
		}
	}

	if bestLen < 0 {
		return normCloud
	}

	var suffix string
	switch {
	case normCloud == bestCloudPrefix:
		suffix = ""
	case bestCloudPrefix == "/":
		suffix = strings.TrimPrefix(normCloud, "/")
	default:
		suffix = strings.TrimPrefix(normCloud, bestCloudPrefix+"/")
	}

	return joinEmbyPath(bestEmbyPrefix, suffix)
}

func normalizeCloudSlashPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	for strings.Contains(s, "//") {
		s = strings.ReplaceAll(s, "//", "/")
	}
	if !strings.HasPrefix(s, "/") && !hasWindowsDrivePrefix(s) {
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
	ch := s[0]
	return (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z')
}

func hasPathPrefix(fullPath, prefix string) bool {
	if fullPath == prefix {
		return true
	}
	if prefix == "/" {
		return strings.HasPrefix(fullPath, "/")
	}
	return strings.HasPrefix(fullPath, prefix+"/")
}

func joinEmbyPath(embyPrefix, suffix string) string {
	embyPrefix = strings.TrimSpace(embyPrefix)
	isWindowsStyle := strings.Contains(embyPrefix, "\\") && !strings.Contains(embyPrefix, "/")
	if isWindowsStyle {
		cleanPrefix := strings.TrimRight(embyPrefix, "\\")
		if len(cleanPrefix) == 2 && cleanPrefix[1] == ':' {
			cleanPrefix += "\\"
		}
		if suffix == "" {
			return cleanPrefix
		}
		winSuffix := strings.ReplaceAll(suffix, "/", "\\")
		if strings.HasSuffix(cleanPrefix, "\\") {
			return cleanPrefix + winSuffix
		}
		return cleanPrefix + "\\" + winSuffix
	}

	cleanPrefix := strings.ReplaceAll(embyPrefix, "\\", "/")
	for strings.Contains(cleanPrefix, "//") {
		cleanPrefix = strings.ReplaceAll(cleanPrefix, "//", "/")
	}
	if len(cleanPrefix) > 1 {
		cleanPrefix = strings.TrimRight(cleanPrefix, "/")
	}
	if suffix == "" {
		return cleanPrefix
	}
	if cleanPrefix == "/" {
		return "/" + suffix
	}
	return cleanPrefix + "/" + suffix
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

// VerifyItemVisible queries Emby items by searchHint and verifies whether any item path
// matches the mapped Emby directory (including .strm files inside the target folder).
func (c *Client) VerifyItemVisible(ctx context.Context, cloudTargetDir, searchHint string) (VerifyResult, error) {
	if err := c.checkReady(); err != nil {
		return VerifyResult{}, err
	}
	embyDir := c.MapCloudPath(cloudTargetDir)
	if embyDir == "" {
		return VerifyResult{Found: false, Reason: "目标路径为空"}, errors.New("目标路径不能为空")
	}

	term := strings.TrimSpace(searchHint)
	if term == "" {
		term = path.Base(strings.ReplaceAll(embyDir, "\\", "/"))
	}

	params := url.Values{}
	params.Set("Recursive", "true")
	params.Set("Fields", "Path")
	if term != "" && term != "/" && term != "." {
		params.Set("SearchTerm", term)
	}
	endpoint := c.opts.BaseURL + "/Items?" + params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return VerifyResult{EmbyPath: embyDir}, fmt.Errorf("构造 Emby 查询请求失败: %s", c.sanitizeError(err))
	}
	req.Header.Set("X-Emby-Token", c.opts.APIKey)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return VerifyResult{EmbyPath: embyDir}, fmt.Errorf("查询 Emby 媒体项失败: %s", c.sanitizeError(err))
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if err != nil {
		return VerifyResult{EmbyPath: embyDir}, fmt.Errorf("读取 Emby 查询响应失败: %s", c.sanitize(err.Error()))
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return VerifyResult{EmbyPath: embyDir}, errors.New("Emby 认证失败，请检查 API Key 是否正确")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return VerifyResult{EmbyPath: embyDir}, fmt.Errorf("查询 Emby 媒体项失败 (HTTP %d)", resp.StatusCode)
	}

	var parsed embyItemsResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return VerifyResult{EmbyPath: embyDir}, errors.New("解析 Emby 媒体列表响应失败")
	}

	bestIdx := -1
	bestScore := 0
	for i, item := range parsed.Items {
		score := scoreItemPathMatch(embyDir, item.Path, item.Type)
		if score > bestScore {
			bestScore = score
			bestIdx = i
		}
	}

	if bestIdx >= 0 {
		matched := parsed.Items[bestIdx]
		matchedPath := strings.TrimSpace(matched.Path)
		if matchedPath == "" {
			matchedPath = embyDir
		}
		return VerifyResult{
			Found:    true,
			ItemID:   matched.ID,
			ItemName: matched.Name,
			EmbyPath: matchedPath,
		}, nil
	}

	reason := "Emby 未检索到匹配的媒体项"
	if len(parsed.Items) > 0 {
		reason = fmt.Sprintf("Emby 返回 %d 条候选，但路径均未命中目标目录", len(parsed.Items))
	}
	return VerifyResult{
		Found:    false,
		EmbyPath: embyDir,
		Reason:   reason,
	}, nil
}

func normalizeForMatch(p string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	for strings.Contains(s, "//") {
		s = strings.ReplaceAll(s, "//", "/")
	}
	s = strings.TrimRight(s, "/")
	return strings.ToLower(s)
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
		needle := strings.Trim(normDir, "/")
		hay := "/" + strings.Trim(normItem, "/") + "/"
		if needle != "" && (strings.Contains(hay, "/"+needle+"/") || strings.HasSuffix(normItem, "/"+needle+".strm")) {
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
