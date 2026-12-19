package notify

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
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/netguard"
)

const (
	defaultTelegramBaseURL = "https://api.telegram.org"
	defaultBarkURL         = "https://api.day.app"
	defaultNotifyTimeout   = 15 * time.Second
	maxResponseBodyBytes   = 1 << 20 // 1 MiB safety cap
)

var telegramBotPathRe = regexp.MustCompile(`/bot[^/\s?]+`)

var notifyLookupNetIP func(ctx context.Context, host string) ([]netip.Addr, error)

var sharedNotifyTransport = func() *http.Transport {
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.Proxy = nil
	tr.DialContext = dialNotifySafeContext
	return tr
}()

func isCloudMetadataIP(addr netip.Addr) bool {
	return netguard.IsCloudMetadataIP(addr)
}

func isCloudMetadataHost(host string) bool {
	return netguard.IsCloudMetadataHost(host)
}

func dialNotifySafeContext(ctx context.Context, network, address string) (net.Conn, error) {
	if notifyLookupNetIP != nil {
		orig := netguard.LookupNetIP
		netguard.LookupNetIP = notifyLookupNetIP
		defer func() { netguard.LookupNetIP = orig }()
	}
	return netguard.DialNoCloudMetadataContext(ctx, network, address)
}

// Options configures notification behavior and channel credentials.
// It is intentionally decoupled from internal/config so this package compiles in isolation.
type Options struct {
	Enabled          bool
	NotifyOnSuccess  bool
	NotifyOnError    bool
	SkipEmptyRun     bool
	SkipDryRun       bool
	ProxyURL         string
	TelegramEnabled  bool
	TelegramBotToken string
	TelegramChatID   string
	TelegramBaseURL  string // default "https://api.telegram.org" (supports reverse proxy)
	BarkEnabled      bool
	BarkURL          string // default "https://api.day.app"
	BarkKey          string
	WebhookEnabled   bool
	WebhookURL       string
	WebhookSecret    string
}

// RunSummary captures key metrics of a completed or failed KuraKeep run for notifications.
type RunSummary struct {
	RunID        int64  `json:"run_id"`
	Mode         string `json:"mode"`
	Trigger      string `json:"trigger"`
	Status       string `json:"status"`
	DryRun       bool   `json:"dry_run"`
	EntriesTotal int    `json:"entries_total"`
	JavCount     int    `json:"jav_count"`
	CnCount      int    `json:"cn_count"`
	SkippedCount int    `json:"skipped_count"`
	ReviewCount  int    `json:"review_count"`
	DeletedCount int    `json:"deleted_count"`
	OpsUsed      int    `json:"ops_used"`
	ErrorMsg     string `json:"error_msg,omitempty"`
}

// ChannelResult describes the delivery result of a single notification channel.
type ChannelResult struct {
	Channel string `json:"channel"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

// Notifier dispatches notifications across Telegram, Bark, and Webhook channels.
type Notifier struct {
	opts       Options
	httpClient *http.Client
	proxyErr   error
	secrets    []string
}

// New constructs a Notifier with normalized defaults and validated proxy configuration.
func New(opts Options) *Notifier {
	norm := normalizeOptions(opts)
	client, proxyErr := buildHTTPClient(defaultNotifyTimeout, norm.ProxyURL)
	return &Notifier{
		opts:       norm,
		httpClient: client,
		proxyErr:   proxyErr,
		secrets:    collectSecrets(norm),
	}
}

func normalizeOptions(opts Options) Options {
	opts.ProxyURL = strings.TrimSpace(opts.ProxyURL)
	opts.TelegramBotToken = strings.TrimSpace(opts.TelegramBotToken)
	opts.TelegramChatID = strings.TrimSpace(opts.TelegramChatID)
	opts.TelegramBaseURL = strings.TrimRight(strings.TrimSpace(opts.TelegramBaseURL), "/")
	if opts.TelegramBaseURL == "" {
		opts.TelegramBaseURL = defaultTelegramBaseURL
	}
	opts.BarkURL = strings.TrimRight(strings.TrimSpace(opts.BarkURL), "/")
	if opts.BarkURL == "" {
		opts.BarkURL = defaultBarkURL
	}
	opts.BarkKey = strings.TrimSpace(opts.BarkKey)
	opts.WebhookURL = strings.TrimSpace(opts.WebhookURL)
	opts.WebhookSecret = strings.TrimSpace(opts.WebhookSecret)
	return opts
}

func collectSecrets(opts Options) []string {
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	add(opts.TelegramBotToken)
	add(opts.BarkKey)
	add(opts.WebhookSecret)
	if opts.ProxyURL != "" {
		if u, err := url.Parse(opts.ProxyURL); err == nil && u.User != nil {
			if pwd, ok := u.User.Password(); ok {
				add(pwd)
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
		return nil, errors.New("代理地址格式无效，请检查代理 URL")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("代理地址协议不支持（%s），仅支持 http://、https://、socks5:// 或 socks5h://", u.Scheme)
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return nil, errors.New("代理地址缺少主机名，请填写完整的代理 URL")
	}
	if isCloudMetadataHost(u.Hostname()) {
		return nil, errors.New("代理地址禁止指向云元数据或链路本地地址")
	}
	return u, nil
}

func validateHTTPURL(raw, label string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fmt.Errorf("%s 地址不能为空", label)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%s 地址格式无效，请检查 URL 配置", label)
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || strings.TrimSpace(u.Hostname()) == "" {
		return fmt.Errorf("%s 地址无效，需以 http:// 或 https:// 开头并包含主机名", label)
	}
	if isCloudMetadataHost(u.Hostname()) {
		return fmt.Errorf("%s 地址禁止访问云元数据或链路本地地址", label)
	}
	return nil
}

var notifyCheckRedirect = netguard.CheckNoCloudMetadataRedirect(5, "X-KuraKeep-Secret")

func buildHTTPClient(timeout time.Duration, proxyURL string) (*http.Client, error) {
	if timeout <= 0 {
		timeout = defaultNotifyTimeout
	}
	parsedProxy, err := validateProxyURL(proxyURL)
	if err != nil {
		return nil, err
	}
	if parsedProxy == nil {
		return &http.Client{
			Timeout:       timeout,
			Transport:     sharedNotifyTransport,
			CheckRedirect: notifyCheckRedirect,
		}, nil
	}
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	transport.DialContext = dialNotifySafeContext
	transport.Proxy = http.ProxyURL(parsedProxy)
	return &http.Client{
		Timeout:       timeout,
		Transport:     netguard.WrapProxyMetadataGuard(transport),
		CheckRedirect: notifyCheckRedirect,
	}, nil
}

func sanitizeText(text string, secrets []string) string {
	out := telegramBotPathRe.ReplaceAllString(text, "/bot***")
	for _, s := range secrets {
		if s != "" {
			out = strings.ReplaceAll(out, s, "***")
		}
	}
	return out
}

func sanitizeRequestError(err error, secrets []string) string {
	if err == nil {
		return ""
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		return sanitizeText(urlErr.Err.Error(), secrets)
	}
	return sanitizeText(err.Error(), secrets)
}

// ConfiguredChannels returns the names of enabled channels that have required credentials filled.
func (n *Notifier) ConfiguredChannels() []string {
	if n == nil {
		return []string{}
	}
	channels := make([]string, 0, 3)
	if n.opts.TelegramEnabled && n.opts.TelegramBotToken != "" && n.opts.TelegramChatID != "" {
		channels = append(channels, "telegram")
	}
	if n.opts.BarkEnabled && n.opts.BarkKey != "" {
		channels = append(channels, "bark")
	}
	if n.opts.WebhookEnabled && n.opts.WebhookURL != "" {
		channels = append(channels, "webhook")
	}
	return channels
}

// SendTest tests every enabled channel even if global Enabled is false.
func (n *Notifier) SendTest(ctx context.Context) []ChannelResult {
	if n == nil {
		return []ChannelResult{}
	}
	return n.dispatch(
		ctx,
		"test",
		"KuraKeep 通知测试",
		"这是一条来自 KuraKeep 的测试通知，当前通知渠道工作正常。",
		map[string]any{"test": true},
	)
}

// SendMessage sends a notification to all enabled channels when global Enabled is true.
func (n *Notifier) SendMessage(ctx context.Context, event, title, body string, extra any) []ChannelResult {
	if n == nil || !n.opts.Enabled {
		return []ChannelResult{}
	}
	return n.dispatch(ctx, event, title, body, extra)
}

// NotifyRunCompleted sends a run completion summary respecting Enabled, NotifyOnSuccess,
// SkipDryRun, and SkipEmptyRun rules.
func (n *Notifier) NotifyRunCompleted(ctx context.Context, sum RunSummary) []ChannelResult {
	if n == nil || !n.opts.Enabled || !n.opts.NotifyOnSuccess {
		return []ChannelResult{}
	}
	if n.opts.SkipDryRun && sum.DryRun {
		return []ChannelResult{}
	}
	if n.opts.SkipEmptyRun && sum.EntriesTotal == 0 {
		return []ChannelResult{}
	}

	title := "KuraKeep 整理完成"
	if sum.DryRun {
		title = "KuraKeep 整理完成（演练）"
	}
	var lines []string
	lines = append(lines, fmt.Sprintf("任务 #%d（模式: %s / 触发: %s）", sum.RunID, fallbackText(sum.Mode, "auto"), fallbackText(sum.Trigger, "manual")))
	if sum.Status != "" {
		lines = append(lines, fmt.Sprintf("状态: %s", sum.Status))
	}
	if sum.DryRun {
		lines = append(lines, "演练模式: 是（未执行实际改动）")
	}
	lines = append(lines, fmt.Sprintf(
		"总计: %d | JAV: %d | 国产: %d | 跳过: %d | 待审核: %d | 清理: %d | API调用: %d",
		sum.EntriesTotal, sum.JavCount, sum.CnCount, sum.SkippedCount, sum.ReviewCount, sum.DeletedCount, sum.OpsUsed,
	))
	return n.dispatch(ctx, "run.completed", title, strings.Join(lines, "\n"), sum)
}

// NotifyRunError sends an urgent error alert respecting Enabled and NotifyOnError rules.
func (n *Notifier) NotifyRunError(ctx context.Context, sum RunSummary, errMsg string) []ChannelResult {
	if n == nil || !n.opts.Enabled || !n.opts.NotifyOnError {
		return []ChannelResult{}
	}
	msg := strings.TrimSpace(errMsg)
	if msg == "" {
		msg = strings.TrimSpace(sum.ErrorMsg)
	}
	if msg == "" {
		msg = "未知错误"
	}
	msg = sanitizeText(msg, n.secrets)
	sum.ErrorMsg = msg

	title := "KuraKeep 任务异常告警"
	var lines []string
	lines = append(lines, fmt.Sprintf("任务 #%d（模式: %s / 触发: %s）执行失败", sum.RunID, fallbackText(sum.Mode, "auto"), fallbackText(sum.Trigger, "manual")))
	lines = append(lines, fmt.Sprintf("错误信息: %s", msg))
	if sum.EntriesTotal > 0 || sum.OpsUsed > 0 {
		lines = append(lines, fmt.Sprintf(
			"已处理: %d | JAV: %d | 国产: %d | 待审核: %d | API调用: %d",
			sum.EntriesTotal, sum.JavCount, sum.CnCount, sum.ReviewCount, sum.OpsUsed,
		))
	}
	return n.dispatch(ctx, "run.error", title, strings.Join(lines, "\n"), sum)
}

func (n *Notifier) dispatch(ctx context.Context, event, title, body string, extra any) []ChannelResult {
	type target struct {
		name string
		fn   func(context.Context) error
	}
	var targets []target
	if n.opts.TelegramEnabled {
		targets = append(targets, target{
			name: "telegram",
			fn: func(c context.Context) error {
				return n.sendTelegram(c, formatTelegramMessage(title, body))
			},
		})
	}
	if n.opts.BarkEnabled {
		targets = append(targets, target{
			name: "bark",
			fn: func(c context.Context) error {
				return n.sendBark(c, title, body)
			},
		})
	}
	if n.opts.WebhookEnabled {
		targets = append(targets, target{
			name: "webhook",
			fn: func(c context.Context) error {
				return n.sendWebhook(c, event, title, body, extra)
			},
		})
	}
	if len(targets) == 0 {
		return []ChannelResult{}
	}

	results := make([]ChannelResult, len(targets))
	if len(targets) == 1 {
		results[0] = n.runTarget(ctx, targets[0].name, targets[0].fn)
		return results
	}

	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		go func(idx int, tgt target) {
			defer wg.Done()
			results[idx] = n.runTarget(ctx, tgt.name, tgt.fn)
		}(i, t)
	}
	wg.Wait()
	return results
}

func (n *Notifier) runTarget(ctx context.Context, name string, fn func(context.Context) error) ChannelResult {
	if err := fn(ctx); err != nil {
		return ChannelResult{
			Channel: name,
			OK:      false,
			Message: sanitizeText(err.Error(), n.secrets),
		}
	}
	return ChannelResult{
		Channel: name,
		OK:      true,
		Message: "发送成功",
	}
}

func formatTelegramMessage(title, body string) string {
	title = strings.TrimSpace(title)
	body = strings.TrimSpace(body)
	switch {
	case title != "" && body != "":
		return title + "\n\n" + body
	case title != "":
		return title
	default:
		return body
	}
}

type telegramInlineKeyboardButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data"`
}

type telegramInlineKeyboardMarkup struct {
	InlineKeyboard [][]telegramInlineKeyboardButton `json:"inline_keyboard"`
}

type telegramSendMessageReq struct {
	ChatID      string                        `json:"chat_id"`
	Text        string                        `json:"text"`
	ReplyMarkup *telegramInlineKeyboardMarkup `json:"reply_markup,omitempty"`
}

type telegramAPIResponse struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result,omitempty"`
	ErrorCode   int             `json:"error_code,omitempty"`
	Description string          `json:"description,omitempty"`
}

func (n *Notifier) sendTelegram(ctx context.Context, text string) error {
	return n.sendTelegramPayload(ctx, telegramSendMessageReq{
		ChatID: n.opts.TelegramChatID,
		Text:   text,
	})
}

// SendTelegramReviewPrompt sends an interactive review message with inline approve/dismiss buttons.
func (n *Notifier) SendTelegramReviewPrompt(ctx context.Context, reviewID int64, text string) error {
	return n.SendTelegramReviewPreview(ctx, reviewID, 0, text)
}

func (n *Notifier) SendTelegramReviewPreview(ctx context.Context, reviewID, planID int64, text string) error {
	if n == nil {
		return errors.New("通知服务未初始化")
	}
	if reviewID <= 0 {
		return errors.New("无效的审核项 ID")
	}
	if !n.opts.TelegramEnabled {
		return errors.New("Telegram 通知渠道未启用")
	}
	approveData := fmt.Sprintf("kk:approve:%d", reviewID)
	if planID > 0 {
		approveData += fmt.Sprintf(":%d", planID)
	}
	payload := telegramSendMessageReq{
		ChatID: n.opts.TelegramChatID,
		Text:   strings.TrimSpace(text),
		ReplyMarkup: &telegramInlineKeyboardMarkup{
			InlineKeyboard: [][]telegramInlineKeyboardButton{
				{
					{Text: "批准入库", CallbackData: approveData},
					{Text: "忽略", CallbackData: fmt.Sprintf("kk:dismiss:%d", reviewID)},
				},
			},
		},
	}
	return n.sendTelegramPayload(ctx, payload)
}

func (n *Notifier) sendTelegramPayload(ctx context.Context, payload telegramSendMessageReq) error {
	if n.proxyErr != nil {
		return n.proxyErr
	}
	if n.opts.TelegramBotToken == "" || n.opts.TelegramChatID == "" {
		return errors.New("Telegram 配置不完整：缺少 Bot Token 或 Chat ID")
	}
	if err := validateHTTPURL(n.opts.TelegramBaseURL, "Telegram API"); err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", n.opts.TelegramBaseURL, n.opts.TelegramBotToken)
	rawResp, statusCode, err := doJSONPost(ctx, n.httpClient, endpoint, payload, nil, n.secrets)
	if err != nil {
		return fmt.Errorf("Telegram 发送失败: %s", err.Error())
	}

	var apiResp telegramAPIResponse
	if json.Unmarshal(rawResp, &apiResp) == nil && (apiResp.Description != "" || apiResp.ErrorCode != 0 || !apiResp.OK) {
		if !apiResp.OK {
			desc := sanitizeText(strings.TrimSpace(apiResp.Description), n.secrets)
			if desc == "" {
				desc = fmt.Sprintf("HTTP %d", statusCode)
			}
			return fmt.Errorf("Telegram 接口返回错误: %s", desc)
		}
	}
	if statusCode < 200 || statusCode >= 300 {
		return fmt.Errorf("Telegram 请求失败 (HTTP %d)", statusCode)
	}
	return nil
}

type barkPushReq struct {
	Title     string `json:"title"`
	Body      string `json:"body"`
	DeviceKey string `json:"device_key"`
	Group     string `json:"group"`
}

type barkAPIResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (n *Notifier) sendBark(ctx context.Context, title, body string) error {
	if n.proxyErr != nil {
		return n.proxyErr
	}
	if n.opts.BarkKey == "" {
		return errors.New("Bark 配置不完整：缺少 Device Key")
	}
	if err := validateHTTPURL(n.opts.BarkURL, "Bark"); err != nil {
		return err
	}
	payload := barkPushReq{
		Title:     title,
		Body:      body,
		DeviceKey: n.opts.BarkKey,
		Group:     "KuraKeep",
	}
	endpoint := n.opts.BarkURL + "/push"
	rawResp, statusCode, err := doJSONPost(ctx, n.httpClient, endpoint, payload, nil, n.secrets)
	if err != nil {
		return fmt.Errorf("Bark 发送失败: %s", err.Error())
	}
	var apiResp barkAPIResponse
	if json.Unmarshal(rawResp, &apiResp) == nil && apiResp.Code != 0 && apiResp.Code != 200 {
		msg := sanitizeText(strings.TrimSpace(apiResp.Message), n.secrets)
		if msg == "" {
			msg = fmt.Sprintf("错误码 %d", apiResp.Code)
		}
		return fmt.Errorf("Bark 接口返回错误: %s", msg)
	}
	if statusCode < 200 || statusCode >= 300 {
		return fmt.Errorf("Bark 请求失败 (HTTP %d)", statusCode)
	}
	return nil
}

type webhookReq struct {
	Event     string `json:"event"`
	Title     string `json:"title"`
	Message   string `json:"message"`
	Timestamp string `json:"timestamp"`
	Data      any    `json:"data,omitempty"`
}

func (n *Notifier) sendWebhook(ctx context.Context, event, title, body string, extra any) error {
	if n.proxyErr != nil {
		return n.proxyErr
	}
	if n.opts.WebhookURL == "" {
		return errors.New("Webhook 配置不完整：缺少目标 URL")
	}
	if err := validateHTTPURL(n.opts.WebhookURL, "Webhook"); err != nil {
		return err
	}
	payload := webhookReq{
		Event:     event,
		Title:     title,
		Message:   body,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Data:      extra,
	}
	headers := map[string]string{
		"User-Agent": "KuraKeep/1.0",
	}
	if n.opts.WebhookSecret != "" {
		headers["X-KuraKeep-Secret"] = n.opts.WebhookSecret
	}
	_, statusCode, err := doJSONPost(ctx, n.httpClient, n.opts.WebhookURL, payload, headers, n.secrets)
	if err != nil {
		return fmt.Errorf("Webhook 发送失败: %s", err.Error())
	}
	if statusCode < 200 || statusCode >= 300 {
		return fmt.Errorf("Webhook 请求失败 (HTTP %d)", statusCode)
	}
	return nil
}

func doJSONPost(ctx context.Context, client *http.Client, endpoint string, payload any, headers map[string]string, secrets []string) ([]byte, int, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, errors.New("请求数据序列化失败")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, 0, errors.New(sanitizeRequestError(err, secrets))
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, errors.New(sanitizeRequestError(err, secrets))
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if readErr != nil {
		return nil, resp.StatusCode, fmt.Errorf("读取响应失败: %s", sanitizeText(readErr.Error(), secrets))
	}
	return raw, resp.StatusCode, nil
}

func fallbackText(v, def string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return def
	}
	return v
}
