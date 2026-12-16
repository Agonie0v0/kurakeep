package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	defaultPollTimeoutSec   = 30
	defaultRetryBackoff     = 2 * time.Second
	defaultMaxBackoff       = 30 * time.Second
	defaultCallbackEarlyAck = 2 * time.Second
	maxCallbackAlertRunes   = 180
	maxEditMessageRunes     = 4000
)

// PollerCallbacks wires Telegram interactive review actions into the host application.
type PollerCallbacks struct {
	OnApprove        func(ctx context.Context, reviewID int64) (string, error)
	OnApprovePreview func(ctx context.Context, reviewID, planID int64) (string, error)
	OnDismiss        func(ctx context.Context, reviewID int64) error
	OnLog            func(level, msg string)
}

// TelegramChat represents a Telegram chat object inside a message.
type TelegramChat struct {
	ID int64 `json:"id"`
}

// TelegramUser represents a Telegram user object inside a callback query.
type TelegramUser struct {
	ID        int64  `json:"id"`
	Username  string `json:"username,omitempty"`
	FirstName string `json:"first_name,omitempty"`
}

// TelegramMessage represents the message attached to a callback query.
type TelegramMessage struct {
	MessageID int64        `json:"message_id"`
	Chat      TelegramChat `json:"chat"`
	Text      string       `json:"text,omitempty"`
}

// TelegramCallbackQuery represents an inline button click sent by Telegram Bot API.
type TelegramCallbackQuery struct {
	ID      string           `json:"id"`
	From    *TelegramUser    `json:"from,omitempty"`
	Message *TelegramMessage `json:"message,omitempty"`
	Data    string           `json:"data,omitempty"`
}

// TelegramUpdate represents one update item returned by getUpdates.
type TelegramUpdate struct {
	UpdateID      int64                  `json:"update_id"`
	CallbackQuery *TelegramCallbackQuery `json:"callback_query,omitempty"`
}

// TelegramPoller polls Telegram getUpdates behind NAT/NAS without requiring a public webhook.
type TelegramPoller struct {
	opts           Options
	allowedChatIDs map[string]struct{}
	cb             PollerCallbacks
	httpClient     *http.Client
	pollClient     *http.Client
	proxyErr       error
	secrets        []string
	pollTimeoutSec int
	retryBackoff   time.Duration
	maxBackoff     time.Duration
	earlyAckDelay  time.Duration
}

// NewTelegramPoller creates a Telegram long-polling reviewer with strict chat ID whitelist enforcement.
func NewTelegramPoller(opts Options, allowedChatIDs []string, cb PollerCallbacks) *TelegramPoller {
	norm := normalizeOptions(opts)
	allowed := make(map[string]struct{})
	for _, id := range allowedChatIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			allowed[id] = struct{}{}
		}
	}
	if len(allowed) == 0 && norm.TelegramChatID != "" {
		allowed[norm.TelegramChatID] = struct{}{}
	}

	pollTimeoutSec := defaultPollTimeoutSec
	httpClient, proxyErr := buildHTTPClient(defaultNotifyTimeout, norm.ProxyURL)
	var pollClient *http.Client
	if proxyErr == nil {
		pollClient, proxyErr = buildHTTPClient(time.Duration(pollTimeoutSec+15)*time.Second, norm.ProxyURL)
	}

	return &TelegramPoller{
		opts:           norm,
		allowedChatIDs: allowed,
		cb:             cb,
		httpClient:     httpClient,
		pollClient:     pollClient,
		proxyErr:       proxyErr,
		secrets:        collectSecrets(norm),
		pollTimeoutSec: pollTimeoutSec,
		retryBackoff:   defaultRetryBackoff,
		maxBackoff:     defaultMaxBackoff,
		earlyAckDelay:  defaultCallbackEarlyAck,
	}
}

// Run executes the Telegram getUpdates long-polling loop until ctx is canceled.
func (p *TelegramPoller) Run(ctx context.Context) {
	if p == nil || ctx.Err() != nil {
		return
	}
	if p.proxyErr != nil {
		p.logf("ERROR", "Telegram 轮询启动失败: %s", p.proxyErr.Error())
		return
	}
	if !p.opts.TelegramEnabled || p.opts.TelegramBotToken == "" {
		p.logf("INFO", "Telegram 轮询未启用或缺少 Bot Token，已跳过")
		return
	}
	if len(p.allowedChatIDs) == 0 {
		p.logf("WARN", "Telegram 轮询未配置允许的 Chat ID 白名单，已停止启动")
		return
	}
	if err := validateHTTPURL(p.opts.TelegramBaseURL, "Telegram API"); err != nil {
		p.logf("ERROR", "Telegram 轮询启动失败: %s", err.Error())
		return
	}

	var offset int64
	backoff := p.retryBackoff
	if backoff <= 0 {
		backoff = defaultRetryBackoff
	}
	maxBackoff := p.maxBackoff
	if maxBackoff < backoff {
		maxBackoff = backoff
	}

	for {
		if ctx.Err() != nil {
			return
		}
		updates, err := p.getUpdates(ctx, offset)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			p.logf("WARN", "Telegram 轮询获取更新失败: %s（将在 %s 后重试）", sanitizeText(err.Error(), p.secrets), backoff)
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}

		backoff = p.retryBackoff
		if backoff <= 0 {
			backoff = defaultRetryBackoff
		}

		for _, upd := range updates {
			if upd.UpdateID >= offset {
				offset = upd.UpdateID + 1
			}
			if ctx.Err() != nil {
				return
			}
			if err := p.ProcessUpdate(ctx, upd); err != nil {
				p.logf("WARN", "处理 Telegram 回调更新 #%d 失败: %s", upd.UpdateID, sanitizeText(err.Error(), p.secrets))
			}
		}
	}
}

// ProcessUpdate handles a single TelegramUpdate, enforcing strict chat/user whitelist checks
// and dispatching kk:approve:<id> / kk:dismiss:<id> review actions.
func (p *TelegramPoller) ProcessUpdate(ctx context.Context, upd TelegramUpdate) error {
	if p == nil || upd.CallbackQuery == nil {
		return nil
	}
	cbq := upd.CallbackQuery
	allowed, actorDesc := p.authorizeCallback(cbq)
	if !allowed {
		p.logf("WARN", "拦截未授权的 Telegram 回调操作 (%s)", actorDesc)
		if cbq.ID != "" {
			if err := p.answerCallbackQuery(ctx, cbq.ID, "无权限操作", true); err != nil {
				p.logf("WARN", "回复未授权 Telegram 回调失败: %s", sanitizeText(err.Error(), p.secrets))
			}
		}
		return nil
	}

	data := strings.TrimSpace(cbq.Data)
	if !strings.HasPrefix(data, "kk:") {
		return nil
	}

	action, reviewID, planID, ok := parseReviewCallbackData(data)
	if !ok {
		p.logf("WARN", "收到格式无效的 Telegram 审核指令: %s", sanitizeText(data, p.secrets))
		if cbq.ID != "" {
			_ = p.answerCallbackQuery(ctx, cbq.ID, "无效的操作指令", true)
		}
		return nil
	}

	switch action {
	case "approve":
		if p.cb.OnApprove == nil && p.cb.OnApprovePreview == nil {
			if cbq.ID != "" {
				_ = p.answerCallbackQuery(ctx, cbq.ID, "审核批准处理器未配置", true)
			}
			return errors.New("Telegram 审核批准回调未配置")
		}
		feedback, answeredEarly, err := p.runActionWithEarlyAck(ctx, cbq.ID, "⏳ 正在处理入库，请稍候...", func() (string, error) {
			if p.cb.OnApprovePreview != nil {
				return p.cb.OnApprovePreview(ctx, reviewID, planID)
			}
			return p.cb.OnApprove(ctx, reviewID)
		})
		if err != nil {
			errMsg := sanitizeText(err.Error(), p.secrets)
			if cbq.ID != "" && !answeredEarly {
				_ = p.answerCallbackQuery(ctx, cbq.ID, truncateRunes("批准失败: "+errMsg, maxCallbackAlertRunes), true)
			}
			return err
		}
		feedback = strings.TrimSpace(feedback)
		if feedback == "" {
			feedback = "已批准入库"
		}
		if cbq.ID != "" && !answeredEarly {
			if err := p.answerCallbackQuery(ctx, cbq.ID, truncateRunes(feedback, maxCallbackAlertRunes), false); err != nil {
				p.logf("WARN", "回执 Telegram 批准提示失败: %s", sanitizeText(err.Error(), p.secrets))
			}
		}
		p.tryEditReviewMessage(ctx, cbq.Message, "✅ "+feedback)
		return nil

	case "dismiss":
		if p.cb.OnDismiss == nil {
			if cbq.ID != "" {
				_ = p.answerCallbackQuery(ctx, cbq.ID, "审核忽略处理器未配置", true)
			}
			return errors.New("Telegram 审核忽略回调未配置")
		}
		_, answeredEarly, err := p.runActionWithEarlyAck(ctx, cbq.ID, "⏳ 正在处理忽略，请稍候...", func() (string, error) {
			return "", p.cb.OnDismiss(ctx, reviewID)
		})
		if err != nil {
			errMsg := sanitizeText(err.Error(), p.secrets)
			if cbq.ID != "" && !answeredEarly {
				_ = p.answerCallbackQuery(ctx, cbq.ID, truncateRunes("忽略失败: "+errMsg, maxCallbackAlertRunes), true)
			}
			return err
		}
		if cbq.ID != "" && !answeredEarly {
			if err := p.answerCallbackQuery(ctx, cbq.ID, "已忽略该审核项", false); err != nil {
				p.logf("WARN", "回执 Telegram 忽略提示失败: %s", sanitizeText(err.Error(), p.secrets))
			}
		}
		p.tryEditReviewMessage(ctx, cbq.Message, "🚫 已忽略")
		return nil
	}

	return nil
}

func (p *TelegramPoller) runActionWithEarlyAck(
	ctx context.Context,
	callbackID string,
	progressText string,
	fn func() (string, error),
) (feedback string, answeredEarly bool, err error) {
	type actionResult struct {
		feedback string
		err      error
	}
	resCh := make(chan actionResult, 1)
	go func() {
		fb, fnErr := fn()
		resCh <- actionResult{feedback: fb, err: fnErr}
	}()

	earlyAck := p.earlyAckDelay
	if earlyAck <= 0 {
		earlyAck = defaultCallbackEarlyAck
	}
	timer := time.NewTimer(earlyAck)
	defer timer.Stop()

	select {
	case res := <-resCh:
		return res.feedback, false, res.err
	case <-timer.C:
		if callbackID != "" {
			if ackErr := p.answerCallbackQuery(ctx, callbackID, progressText, false); ackErr != nil {
				p.logf("WARN", "预回执 Telegram 回调失败: %s", sanitizeText(ackErr.Error(), p.secrets))
			} else {
				answeredEarly = true
			}
		}
		res := <-resCh
		return res.feedback, answeredEarly, res.err
	}
}

func (p *TelegramPoller) isAllowedChat(chatID string) bool {
	if chatID == "" || len(p.allowedChatIDs) == 0 {
		return false
	}
	_, ok := p.allowedChatIDs[chatID]
	return ok
}

// authorizeCallback validates both the clicking user (cbq.From.ID) and chat context (cbq.Message.Chat.ID).
//  1. If cbq.From.ID is in allowedChatIDs, allow immediately (supports admin personal User ID clicking inside a group).
//  2. In group/supergroup chats (Chat.ID < 0) where cbq.From is present, require cbq.From.ID to match allowedChatIDs
//     so arbitrary group members cannot approve or dismiss items just because the bot posts to the group.
//  3. For private chats (Chat.ID > 0) or synthetic updates without From, allow when Chat.ID matches allowedChatIDs.
func (p *TelegramPoller) authorizeCallback(cbq *TelegramCallbackQuery) (bool, string) {
	if cbq == nil || len(p.allowedChatIDs) == 0 {
		return false, "chat_id=unknown"
	}
	var (
		fromID  string
		chatID  string
		chatNum int64
	)
	if cbq.From != nil && cbq.From.ID != 0 {
		fromID = strconv.FormatInt(cbq.From.ID, 10)
	}
	if cbq.Message != nil && cbq.Message.Chat.ID != 0 {
		chatNum = cbq.Message.Chat.ID
		chatID = strconv.FormatInt(chatNum, 10)
	}

	desc := fmt.Sprintf("chat_id=%s, from_id=%s", fallbackText(chatID, "unknown"), fallbackText(fromID, "unknown"))
	if fromID != "" && p.isAllowedChat(fromID) {
		return true, desc
	}
	if chatNum < 0 && cbq.From != nil {
		return false, desc
	}
	if chatID != "" && p.isAllowedChat(chatID) {
		return true, desc
	}
	return false, desc
}

func parseReviewCallbackData(data string) (action string, reviewID, planID int64, ok bool) {
	parts := strings.Split(data, ":")
	if (len(parts) != 3 && len(parts) != 4) || parts[0] != "kk" {
		return "", 0, 0, false
	}
	if parts[1] != "approve" && parts[1] != "dismiss" {
		return "", 0, 0, false
	}
	id, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || id <= 0 {
		return "", 0, 0, false
	}
	if len(parts) == 4 {
		planID, err = strconv.ParseInt(parts[3], 10, 64)
		if err != nil || planID <= 0 || parts[1] != "approve" {
			return "", 0, 0, false
		}
	}
	return parts[1], id, planID, true
}

type getUpdatesReq struct {
	Offset         int64    `json:"offset,omitempty"`
	Timeout        int      `json:"timeout"`
	AllowedUpdates []string `json:"allowed_updates"`
}

func (p *TelegramPoller) getUpdates(ctx context.Context, offset int64) ([]TelegramUpdate, error) {
	if p.proxyErr != nil {
		return nil, p.proxyErr
	}
	endpoint := fmt.Sprintf("%s/bot%s/getUpdates", p.opts.TelegramBaseURL, p.opts.TelegramBotToken)
	reqBody := getUpdatesReq{
		Offset:         offset,
		Timeout:        p.pollTimeoutSec,
		AllowedUpdates: []string{"callback_query"},
	}
	rawResp, statusCode, err := doJSONPost(ctx, p.pollClient, endpoint, reqBody, nil, p.secrets)
	if err != nil {
		return nil, err
	}
	if statusCode == http.StatusUnauthorized {
		return nil, errors.New("Telegram Bot Token 无效或已被吊销 (HTTP 401)")
	}
	if statusCode == http.StatusConflict {
		return nil, errors.New("Telegram 轮询冲突 (HTTP 409)，可能有其他实例正在使用同一 Bot")
	}

	var apiResp telegramAPIResponse
	if err := json.Unmarshal(rawResp, &apiResp); err != nil {
		if statusCode < 200 || statusCode >= 300 {
			return nil, fmt.Errorf("Telegram 轮询返回异常状态 (HTTP %d)", statusCode)
		}
		return nil, errors.New("解析 Telegram 轮询响应失败")
	}
	if !apiResp.OK {
		desc := sanitizeText(strings.TrimSpace(apiResp.Description), p.secrets)
		if desc == "" {
			desc = fmt.Sprintf("HTTP %d", statusCode)
		}
		return nil, fmt.Errorf("Telegram 接口错误: %s", desc)
	}
	if len(apiResp.Result) == 0 || string(apiResp.Result) == "null" {
		return nil, nil
	}
	var updates []TelegramUpdate
	if err := json.Unmarshal(apiResp.Result, &updates); err != nil {
		return nil, errors.New("解析 Telegram 更新列表失败")
	}
	return updates, nil
}

type answerCallbackQueryReq struct {
	CallbackQueryID string `json:"callback_query_id"`
	Text            string `json:"text,omitempty"`
	ShowAlert       bool   `json:"show_alert,omitempty"`
}

func (p *TelegramPoller) answerCallbackQuery(ctx context.Context, callbackID, text string, showAlert bool) error {
	if p.proxyErr != nil {
		return p.proxyErr
	}
	if p.opts.TelegramBotToken == "" {
		return errors.New("Telegram 缺少 Bot Token")
	}
	if err := validateHTTPURL(p.opts.TelegramBaseURL, "Telegram API"); err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/bot%s/answerCallbackQuery", p.opts.TelegramBaseURL, p.opts.TelegramBotToken)
	rawResp, statusCode, err := doJSONPost(ctx, p.httpClient, endpoint, answerCallbackQueryReq{
		CallbackQueryID: callbackID,
		Text:            text,
		ShowAlert:       showAlert,
	}, nil, p.secrets)
	if err != nil {
		return err
	}
	var apiResp telegramAPIResponse
	if json.Unmarshal(rawResp, &apiResp) == nil && !apiResp.OK {
		desc := sanitizeText(strings.TrimSpace(apiResp.Description), p.secrets)
		if desc == "" {
			desc = fmt.Sprintf("HTTP %d", statusCode)
		}
		return fmt.Errorf("answerCallbackQuery 失败: %s", desc)
	}
	if statusCode < 200 || statusCode >= 300 {
		return fmt.Errorf("answerCallbackQuery 失败 (HTTP %d)", statusCode)
	}
	return nil
}

type editMessageTextReq struct {
	ChatID      int64                        `json:"chat_id"`
	MessageID   int64                        `json:"message_id"`
	Text        string                       `json:"text"`
	ReplyMarkup telegramInlineKeyboardMarkup `json:"reply_markup"`
}

func (p *TelegramPoller) tryEditReviewMessage(ctx context.Context, msg *TelegramMessage, statusLine string) {
	if msg == nil || msg.MessageID == 0 || msg.Chat.ID == 0 {
		return
	}
	baseText := strings.TrimSpace(msg.Text)
	var updated string
	if baseText != "" {
		updated = baseText + "\n\n" + statusLine
	} else {
		updated = statusLine
	}
	updated = truncateRunes(updated, maxEditMessageRunes)

	if err := p.editMessageText(ctx, msg.Chat.ID, msg.MessageID, updated); err != nil {
		p.logf("WARN", "更新 Telegram 审核消息失败: %s", sanitizeText(err.Error(), p.secrets))
	}
}

func (p *TelegramPoller) editMessageText(ctx context.Context, chatID, messageID int64, text string) error {
	if p.proxyErr != nil {
		return p.proxyErr
	}
	if p.opts.TelegramBotToken == "" {
		return errors.New("Telegram 缺少 Bot Token")
	}
	if err := validateHTTPURL(p.opts.TelegramBaseURL, "Telegram API"); err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/bot%s/editMessageText", p.opts.TelegramBaseURL, p.opts.TelegramBotToken)
	reqBody := editMessageTextReq{
		ChatID:    chatID,
		MessageID: messageID,
		Text:      text,
		ReplyMarkup: telegramInlineKeyboardMarkup{
			InlineKeyboard: [][]telegramInlineKeyboardButton{},
		},
	}
	rawResp, statusCode, err := doJSONPost(ctx, p.httpClient, endpoint, reqBody, nil, p.secrets)
	if err != nil {
		return err
	}
	var apiResp telegramAPIResponse
	if json.Unmarshal(rawResp, &apiResp) == nil && !apiResp.OK {
		desc := sanitizeText(strings.TrimSpace(apiResp.Description), p.secrets)
		if desc == "" {
			desc = fmt.Sprintf("HTTP %d", statusCode)
		}
		return fmt.Errorf("editMessageText 失败: %s", desc)
	}
	if statusCode < 200 || statusCode >= 300 {
		return fmt.Errorf("editMessageText 失败 (HTTP %d)", statusCode)
	}
	return nil
}

func (p *TelegramPoller) logf(level, format string, args ...any) {
	if p == nil || p.cb.OnLog == nil {
		return
	}
	msg := fmt.Sprintf(format, args...)
	p.cb.OnLog(level, sanitizeText(msg, p.secrets))
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max <= 3 {
		return string(runes[:max])
	}
	return string(runes[:max-3]) + "..."
}
