package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/netguard"
)

func TestConfiguredChannels(t *testing.T) {
	var nilNotifier *Notifier
	if got := nilNotifier.ConfiguredChannels(); len(got) != 0 {
		t.Fatalf("nil notifier channels = %v, want empty", got)
	}

	n := New(Options{
		TelegramEnabled:  true,
		TelegramBotToken: "tok",
		// missing TelegramChatID -> not configured
		BarkEnabled:    true,
		BarkKey:        "bark-key",
		WebhookEnabled: true,
		WebhookURL:     "https://example.com/hook",
	})
	got := n.ConfiguredChannels()
	want := []string{"bark", "webhook"}
	if !slices.Equal(got, want) {
		t.Fatalf("ConfiguredChannels() = %v, want %v", got, want)
	}

	nAll := New(Options{
		TelegramEnabled:  true,
		TelegramBotToken: "tok",
		TelegramChatID:   "12345",
		BarkEnabled:      true,
		BarkKey:          "bark-key",
		WebhookEnabled:   true,
		WebhookURL:       "https://example.com/hook",
	})
	if got := nAll.ConfiguredChannels(); !slices.Equal(got, []string{"telegram", "bark", "webhook"}) {
		t.Fatalf("ConfiguredChannels(all) = %v", got)
	}
}

func TestSendMessageAllChannelsWireFormats(t *testing.T) {
	var (
		mu          sync.Mutex
		tgPath      string
		tgPayload   map[string]any
		barkPath    string
		barkPayload map[string]any
		hookPath    string
		hookSecret  string
		hookPayload map[string]any
	)

	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		tgPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&tgPayload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":101}}`))
	}))
	defer tgSrv.Close()

	barkSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		barkPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&barkPayload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":200,"message":"success"}`))
	}))
	defer barkSrv.Close()

	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		hookPath = r.URL.Path
		hookSecret = r.Header.Get("X-KuraKeep-Secret")
		_ = json.NewDecoder(r.Body).Decode(&hookPayload)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer hookSrv.Close()

	n := New(Options{
		Enabled:          true,
		TelegramEnabled:  true,
		TelegramBotToken: "123456:TEST_TOKEN",
		TelegramChatID:   "-100998877",
		TelegramBaseURL:  tgSrv.URL + "/",
		BarkEnabled:      true,
		BarkURL:          barkSrv.URL + "/",
		BarkKey:          "bark-device-xyz",
		WebhookEnabled:   true,
		WebhookURL:       hookSrv.URL + "/notify",
		WebhookSecret:    "wh-secret-999",
	})

	results := n.SendMessage(context.Background(), "custom.event", "测试标题", "测试正文", map[string]any{"count": 3})
	if len(results) != 3 {
		t.Fatalf("len(results) = %d, want 3", len(results))
	}
	for i, wantCh := range []string{"telegram", "bark", "webhook"} {
		if results[i].Channel != wantCh || !results[i].OK {
			t.Fatalf("results[%d] = %+v, want channel=%s ok=true", i, results[i], wantCh)
		}
	}

	if tgPath != "/bot123456:TEST_TOKEN/sendMessage" {
		t.Fatalf("telegram path = %q", tgPath)
	}
	if tgPayload["chat_id"] != "-100998877" {
		t.Fatalf("telegram chat_id = %v", tgPayload["chat_id"])
	}
	if tgText, _ := tgPayload["text"].(string); !strings.Contains(tgText, "测试标题") || !strings.Contains(tgText, "测试正文") {
		t.Fatalf("telegram text = %q", tgText)
	}

	if barkPath != "/push" {
		t.Fatalf("bark path = %q, want /push", barkPath)
	}
	if barkPayload["title"] != "测试标题" || barkPayload["body"] != "测试正文" ||
		barkPayload["device_key"] != "bark-device-xyz" || barkPayload["group"] != "KuraKeep" {
		t.Fatalf("bark payload = %#v", barkPayload)
	}

	if hookPath != "/notify" {
		t.Fatalf("webhook path = %q", hookPath)
	}
	if hookSecret != "wh-secret-999" {
		t.Fatalf("webhook secret header = %q, want wh-secret-999", hookSecret)
	}
	if hookPayload["event"] != "custom.event" || hookPayload["title"] != "测试标题" || hookPayload["message"] != "测试正文" {
		t.Fatalf("webhook payload = %#v", hookPayload)
	}
	tsStr, _ := hookPayload["timestamp"].(string)
	if _, err := time.Parse(time.RFC3339, tsStr); err != nil {
		t.Fatalf("webhook timestamp %q invalid RFC3339: %v", tsStr, err)
	}
	dataMap, _ := hookPayload["data"].(map[string]any)
	if dataMap["count"] != float64(3) {
		t.Fatalf("webhook data = %#v", hookPayload["data"])
	}
}

func TestSendTestWorksWhenGlobalDisabled(t *testing.T) {
	var hits atomic.Int32
	var receivedSecretHeader atomic.Bool
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("X-KuraKeep-Secret") != "" {
			receivedSecretHeader.Store(true)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer hookSrv.Close()

	n := New(Options{
		Enabled:        false, // global switch OFF
		WebhookEnabled: true,
		WebhookURL:     hookSrv.URL,
		BarkEnabled:    true, // enabled but missing BarkKey
	})

	// SendMessage must respect global Enabled=false
	if res := n.SendMessage(context.Background(), "ev", "t", "b", nil); len(res) != 0 {
		t.Fatalf("SendMessage when Enabled=false returned %+v, want empty", res)
	}
	if hits.Load() != 0 {
		t.Fatalf("webhook hits = %d, want 0 when Enabled=false", hits.Load())
	}

	// SendTest must test every enabled channel even when Enabled=false
	results := n.SendTest(context.Background())
	if len(results) != 2 {
		t.Fatalf("SendTest results = %+v, want 2", results)
	}
	if results[0].Channel != "bark" || results[0].OK {
		t.Fatalf("expected bark incomplete failure, got %+v", results[0])
	}
	if results[1].Channel != "webhook" || !results[1].OK {
		t.Fatalf("expected webhook success, got %+v", results[1])
	}
	if hits.Load() != 1 {
		t.Fatalf("webhook hits = %d, want 1", hits.Load())
	}
	if receivedSecretHeader.Load() {
		t.Fatal("X-KuraKeep-Secret should not be sent when WebhookSecret is empty")
	}
}

func TestSendTelegramReviewPrompt(t *testing.T) {
	var body map[string]any
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/botsecret-tok/sendMessage" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer tgSrv.Close()

	n := New(Options{
		TelegramEnabled:  true,
		TelegramBotToken: "secret-tok",
		TelegramChatID:   "778899",
		TelegramBaseURL:  tgSrv.URL,
	})

	if err := n.SendTelegramReviewPrompt(context.Background(), 42, "待审核：测试影片"); err != nil {
		t.Fatalf("SendTelegramReviewPrompt error: %v", err)
	}

	if body["chat_id"] != "778899" || body["text"] != "待审核：测试影片" {
		t.Fatalf("unexpected body: %#v", body)
	}
	rm, ok := body["reply_markup"].(map[string]any)
	if !ok {
		t.Fatalf("missing reply_markup in %#v", body)
	}
	kb, _ := rm["inline_keyboard"].([]any)
	if len(kb) != 1 {
		t.Fatalf("inline_keyboard rows = %d, want 1", len(kb))
	}
	row, _ := kb[0].([]any)
	if len(row) != 2 {
		t.Fatalf("inline_keyboard buttons = %d, want 2", len(row))
	}
	btn0, _ := row[0].(map[string]any)
	btn1, _ := row[1].(map[string]any)
	if btn0["text"] != "批准入库" || btn0["callback_data"] != "kk:approve:42" {
		t.Fatalf("unexpected approve button: %#v", btn0)
	}
	if btn1["text"] != "忽略" || btn1["callback_data"] != "kk:dismiss:42" {
		t.Fatalf("unexpected dismiss button: %#v", btn1)
	}

	if err := n.SendTelegramReviewPrompt(context.Background(), 0, "invalid"); err == nil {
		t.Fatal("expected error for reviewID=0")
	}
	if err := n.SendTelegramReviewPreview(t.Context(), 42, 123, "preview"); err != nil {
		t.Fatal(err)
	}
	markup := body["reply_markup"].(map[string]any)
	button := markup["inline_keyboard"].([]any)[0].([]any)[0].(map[string]any)
	action, reviewID, planID, ok := parseReviewCallbackData(button["callback_data"].(string))
	if !ok || action != "approve" || reviewID != 42 || planID != 123 {
		t.Fatalf("incorrect preview binding: %v", button)
	}
}

func TestNotifyRunCompletedSkipRulesAndErrorAlert(t *testing.T) {
	var (
		mu       sync.Mutex
		payloads []map[string]any
	)
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p map[string]any
		_ = json.NewDecoder(r.Body).Decode(&p)
		mu.Lock()
		payloads = append(payloads, p)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer hookSrv.Close()

	baseOpts := Options{
		Enabled:         true,
		NotifyOnSuccess: true,
		NotifyOnError:   true,
		SkipEmptyRun:    true,
		SkipDryRun:      true,
		WebhookEnabled:  true,
		WebhookURL:      hookSrv.URL,
	}

	n := New(baseOpts)

	// 1. Skip dry-run when SkipDryRun=true
	if res := n.NotifyRunCompleted(context.Background(), RunSummary{RunID: 1, DryRun: true, EntriesTotal: 5}); len(res) != 0 {
		t.Fatalf("expected dry-run skipped, got %+v", res)
	}
	// 2. Skip empty run when SkipEmptyRun=true
	if res := n.NotifyRunCompleted(context.Background(), RunSummary{RunID: 2, DryRun: false, EntriesTotal: 0}); len(res) != 0 {
		t.Fatalf("expected empty run skipped, got %+v", res)
	}
	// 3. Normal non-empty run fires
	res := n.NotifyRunCompleted(context.Background(), RunSummary{
		RunID:        3,
		Mode:         "auto",
		Trigger:      "schedule",
		Status:       "done",
		EntriesTotal: 8,
		JavCount:     5,
		CnCount:      2,
		ReviewCount:  1,
		OpsUsed:      16,
	})
	if len(res) != 1 || !res[0].OK {
		t.Fatalf("expected completed notification sent, got %+v", res)
	}
	// 4. Urgent error alert fires even when EntriesTotal==0 and DryRun==true
	errRes := n.NotifyRunError(context.Background(), RunSummary{
		RunID:        4,
		Mode:         "auto",
		Trigger:      "manual",
		DryRun:       true,
		EntriesTotal: 0,
	}, "115 Cookie 已失效")
	if len(errRes) != 1 || !errRes[0].OK {
		t.Fatalf("expected error notification sent, got %+v", errRes)
	}

	// 5. Disabled NotifyOnSuccess / NotifyOnError respected
	quietOpts := baseOpts
	quietOpts.NotifyOnSuccess = false
	quietOpts.NotifyOnError = false
	nQuiet := New(quietOpts)
	if got := nQuiet.NotifyRunCompleted(context.Background(), RunSummary{RunID: 5, EntriesTotal: 3}); len(got) != 0 {
		t.Fatalf("expected NotifyOnSuccess=false skipped, got %+v", got)
	}
	if got := nQuiet.NotifyRunError(context.Background(), RunSummary{RunID: 6}, "boom"); len(got) != 0 {
		t.Fatalf("expected NotifyOnError=false skipped, got %+v", got)
	}

	// 6. Allow empty + dry-run when skip flags are false
	verboseOpts := baseOpts
	verboseOpts.SkipDryRun = false
	verboseOpts.SkipEmptyRun = false
	nVerbose := New(verboseOpts)
	if got := nVerbose.NotifyRunCompleted(context.Background(), RunSummary{RunID: 7, DryRun: true, EntriesTotal: 0}); len(got) != 1 || !got[0].OK {
		t.Fatalf("expected dry-run empty run sent when skip flags false, got %+v", got)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(payloads) != 3 {
		t.Fatalf("total webhook calls = %d, want 3", len(payloads))
	}
	if payloads[0]["event"] != "run.completed" {
		t.Fatalf("payload[0].event = %v", payloads[0]["event"])
	}
	if payloads[1]["event"] != "run.error" {
		t.Fatalf("payload[1].event = %v", payloads[1]["event"])
	}
	if msg, _ := payloads[1]["message"].(string); !strings.Contains(msg, "115 Cookie 已失效") {
		t.Fatalf("error message missing detail: %q", msg)
	}
	if title, _ := payloads[2]["title"].(string); !strings.Contains(title, "演练") {
		t.Fatalf("dry-run title should indicate dry-run: %q", title)
	}
}

func TestProxyValidationRoutingAndSecretRedaction(t *testing.T) {
	// Invalid proxies return friendly Chinese error without leaking proxy password
	badProxies := []string{
		"://bad-url",
		"ftp://127.0.0.1:1080",
		"http://",
		"http://:8080",
		"http://user:TOP_SECRET_PASS@",
	}
	for _, bad := range badProxies {
		n := New(Options{
			Enabled:        true,
			ProxyURL:       bad,
			WebhookEnabled: true,
			WebhookURL:     "http://example.invalid/hook",
		})
		res := n.SendMessage(context.Background(), "test", "t", "b", nil)
		if len(res) != 1 || res[0].OK {
			t.Fatalf("proxy %q: expected failure, got %+v", bad, res)
		}
		if strings.Contains(res[0].Message, "TOP_SECRET_PASS") {
			t.Fatalf("proxy password leaked in error: %q", res[0].Message)
		}
		if !strings.Contains(res[0].Message, "代理") {
			t.Fatalf("expected friendly Chinese proxy error, got %q", res[0].Message)
		}
	}

	// Valid HTTP proxy actually intercepts outbound request
	var proxied atomic.Bool
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.Store(true)
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer proxySrv.Close()

	nProxied := New(Options{
		Enabled:        true,
		ProxyURL:       proxySrv.URL,
		WebhookEnabled: true,
		WebhookURL:     "http://kurakeep-proxy-target.invalid/webhook",
	})
	res := nProxied.SendMessage(context.Background(), "proxy", "t", "b", nil)
	if len(res) != 1 || !res[0].OK {
		t.Fatalf("proxied send failed: %+v", res)
	}
	if !proxied.Load() {
		t.Fatal("expected request to flow through ProxyURL")
	}

	// Ensure bot token, bark key, and webhook secret never leak on transport/API errors
	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closedSrv.URL
	closedSrv.Close()

	tgToken := "999888:SUPER_SECRET_TG_TOKEN"
	barkKey := "SUPER_SECRET_BARK_KEY"
	whSecret := "SUPER_SECRET_WH_KEY"

	nFail := New(Options{
		Enabled:          true,
		TelegramEnabled:  true,
		TelegramBotToken: tgToken,
		TelegramChatID:   "123",
		TelegramBaseURL:  closedURL,
		BarkEnabled:      true,
		BarkURL:          closedURL,
		BarkKey:          barkKey,
		WebhookEnabled:   true,
		WebhookURL:       closedURL + "/hook",
		WebhookSecret:    whSecret,
	})
	failResults := nFail.SendMessage(context.Background(), "err", "t", "b", nil)
	for _, r := range failResults {
		if r.OK {
			t.Fatalf("expected failure against closed server for %s", r.Channel)
		}
		for _, sec := range []string{tgToken, barkKey, whSecret} {
			if strings.Contains(r.Message, sec) {
				t.Fatalf("secret %q leaked in %s error: %q", sec, r.Channel, r.Message)
			}
		}
	}

	if err := nFail.SendTelegramReviewPrompt(context.Background(), 5, "check"); err == nil {
		t.Fatal("expected error against closed server")
	} else if strings.Contains(err.Error(), tgToken) {
		t.Fatalf("telegram token leaked in SendTelegramReviewPrompt error: %q", err.Error())
	}

	// API-level non-OK JSON responses also redact echoed secrets
	apiErrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/push") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":400,"message":"invalid key ` + barkKey + `"}`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"bad token ` + tgToken + `"}`))
	}))
	defer apiErrSrv.Close()

	nAPIErr := New(Options{
		Enabled:          true,
		TelegramEnabled:  true,
		TelegramBotToken: tgToken,
		TelegramChatID:   "123",
		TelegramBaseURL:  apiErrSrv.URL,
		BarkEnabled:      true,
		BarkURL:          apiErrSrv.URL,
		BarkKey:          barkKey,
	})
	apiRes := nAPIErr.SendMessage(context.Background(), "err", "t", "b", nil)
	for _, r := range apiRes {
		if r.OK {
			t.Fatalf("expected API error for %s", r.Channel)
		}
		if strings.Contains(r.Message, tgToken) || strings.Contains(r.Message, barkKey) {
			t.Fatalf("secret leaked in %s API error: %q", r.Channel, r.Message)
		}
	}
}

func TestTelegramPollerWhitelistSecurity(t *testing.T) {
	var (
		mu            sync.Mutex
		answeredText  string
		answeredID    string
		edited        bool
		approveCalled bool
		dismissCalled bool
		warnLogged    bool
	)

	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/botpoll-token/answerCallbackQuery":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			answeredID, _ = req["callback_query_id"].(string)
			answeredText, _ = req["text"].(string)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/botpoll-token/editMessageText":
			edited = true
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			t.Errorf("unexpected TG API path: %s", r.URL.Path)
		}
	}))
	defer tgSrv.Close()

	poller := NewTelegramPoller(
		Options{
			TelegramEnabled:  true,
			TelegramBotToken: "poll-token",
			TelegramChatID:   "10001",
			TelegramBaseURL:  tgSrv.URL,
		},
		[]string{"20002"}, // explicit whitelist overrides fallback
		PollerCallbacks{
			OnApprove: func(ctx context.Context, reviewID int64) (string, error) {
				approveCalled = true
				return "ok", nil
			},
			OnDismiss: func(ctx context.Context, reviewID int64) error {
				dismissCalled = true
				return nil
			},
			OnLog: func(level, msg string) {
				if level == "WARN" {
					warnLogged = true
				}
			},
		},
	)

	// Unauthorized chat (even 10001 is unauthorized because explicit allowedChatIDs=["20002"] is non-empty!)
	err := poller.ProcessUpdate(context.Background(), TelegramUpdate{
		UpdateID: 1,
		CallbackQuery: &TelegramCallbackQuery{
			ID:      "cb-unauth-1",
			From:    &TelegramUser{ID: 999999},
			Message: &TelegramMessage{MessageID: 10, Chat: TelegramChat{ID: 10001}, Text: "review item"},
			Data:    "kk:approve:55",
		},
	})
	if err != nil {
		t.Fatalf("ProcessUpdate unauthorized should silently reject without error, got %v", err)
	}
	if approveCalled || dismissCalled {
		t.Fatal("unauthorized chat must NOT trigger OnApprove or OnDismiss")
	}
	if answeredID != "cb-unauth-1" || answeredText != "无权限操作" {
		t.Fatalf("answerCallbackQuery = (%q, %q), want (cb-unauth-1, 无权限操作)", answeredID, answeredText)
	}
	if edited {
		t.Fatal("unauthorized chat must NOT edit message")
	}
	if !warnLogged {
		t.Fatal("unauthorized chat must emit WARN log")
	}

	// Empty allowedChatIDs falls back to opts.TelegramChatID
	fallbackApproved := int64(0)
	pollerFallback := NewTelegramPoller(
		Options{
			TelegramEnabled:  true,
			TelegramBotToken: "poll-token",
			TelegramChatID:   "10001",
			TelegramBaseURL:  tgSrv.URL,
		},
		nil,
		PollerCallbacks{
			OnApprove: func(ctx context.Context, reviewID int64) (string, error) {
				fallbackApproved = reviewID
				return "已入库", nil
			},
		},
	)
	if err := pollerFallback.ProcessUpdate(context.Background(), TelegramUpdate{
		UpdateID: 2,
		CallbackQuery: &TelegramCallbackQuery{
			ID:      "cb-fallback-ok",
			Message: &TelegramMessage{MessageID: 11, Chat: TelegramChat{ID: 10001}, Text: "待审核"},
			Data:    "kk:approve:77",
		},
	}); err != nil {
		t.Fatalf("fallback allowed chat failed: %v", err)
	}
	if fallbackApproved != 77 {
		t.Fatalf("fallbackApproved = %d, want 77", fallbackApproved)
	}
}

func TestTelegramPollerApproveDismissAndErrorFlow(t *testing.T) {
	type apiCall struct {
		path string
		body map[string]any
	}
	var (
		mu    sync.Mutex
		calls []apiCall
	)

	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		calls = append(calls, apiCall{path: r.URL.Path, body: body})
		mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer tgSrv.Close()

	var approvedID, dismissedID int64
	poller := NewTelegramPoller(
		Options{
			TelegramEnabled:  true,
			TelegramBotToken: "tok-cb",
			TelegramBaseURL:  tgSrv.URL,
		},
		[]string{"-100123456"},
		PollerCallbacks{
			OnApprove: func(ctx context.Context, reviewID int64) (string, error) {
				approvedID = reviewID
				if reviewID == 999 {
					return "", errors.New("目标目录已存在")
				}
				return "已批准并移动到 /媒体库/JAV/ABC-123", nil
			},
			OnDismiss: func(ctx context.Context, reviewID int64) error {
				dismissedID = reviewID
				return nil
			},
		},
	)

	// 1. Approve success
	err := poller.ProcessUpdate(context.Background(), TelegramUpdate{
		UpdateID: 10,
		CallbackQuery: &TelegramCallbackQuery{
			ID:      "cb-approve",
			Message: &TelegramMessage{MessageID: 50, Chat: TelegramChat{ID: -100123456}, Text: "审核项 #88"},
			Data:    "kk:approve:88",
		},
	})
	if err != nil {
		t.Fatalf("approve ProcessUpdate error: %v", err)
	}
	if approvedID != 88 {
		t.Fatalf("approvedID = %d, want 88", approvedID)
	}

	// 2. Dismiss success
	err = poller.ProcessUpdate(context.Background(), TelegramUpdate{
		UpdateID: 11,
		CallbackQuery: &TelegramCallbackQuery{
			ID:      "cb-dismiss",
			Message: &TelegramMessage{MessageID: 51, Chat: TelegramChat{ID: -100123456}, Text: "审核项 #89"},
			Data:    "kk:dismiss:89",
		},
	})
	if err != nil {
		t.Fatalf("dismiss ProcessUpdate error: %v", err)
	}
	if dismissedID != 89 {
		t.Fatalf("dismissedID = %d, want 89", dismissedID)
	}

	// 3. Approve callback returns error
	err = poller.ProcessUpdate(context.Background(), TelegramUpdate{
		UpdateID: 12,
		CallbackQuery: &TelegramCallbackQuery{
			ID:      "cb-err",
			Message: &TelegramMessage{MessageID: 52, Chat: TelegramChat{ID: -100123456}, Text: "审核项 #999"},
			Data:    "kk:approve:999",
		},
	})
	if err == nil {
		t.Fatal("expected error when OnApprove fails")
	}

	// 4. Malformed kk: callback data answered with invalid instruction; non-kk: ignored cleanly
	if err := poller.ProcessUpdate(context.Background(), TelegramUpdate{
		UpdateID: 13,
		CallbackQuery: &TelegramCallbackQuery{
			ID:      "cb-bad-cmd",
			Message: &TelegramMessage{MessageID: 53, Chat: TelegramChat{ID: -100123456}},
			Data:    "kk:approve:not-a-number",
		},
	}); err != nil {
		t.Fatalf("malformed callback should not return error, got %v", err)
	}
	if err := poller.ProcessUpdate(context.Background(), TelegramUpdate{
		UpdateID: 14,
		CallbackQuery: &TelegramCallbackQuery{
			ID:      "cb-other",
			Message: &TelegramMessage{MessageID: 54, Chat: TelegramChat{ID: -100123456}},
			Data:    "other:action:1",
		},
	}); err != nil {
		t.Fatalf("non-kk callback should be ignored, got %v", err)
	}
	if err := poller.ProcessUpdate(context.Background(), TelegramUpdate{UpdateID: 15}); err != nil {
		t.Fatalf("empty update should be ignored, got %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	// Approve: answer + edit (2); Dismiss: answer + edit (2); Error: answer only (1); Bad cmd: answer only (1) => 6 calls
	if len(calls) != 6 {
		t.Fatalf("api calls = %d, want 6: %+v", len(calls), calls)
	}
	if calls[5].path != "/bottok-cb/answerCallbackQuery" || calls[5].body["text"] != "无效的操作指令" {
		t.Fatalf("call[5] unexpected: %+v", calls[5])
	}
	if calls[0].path != "/bottok-cb/answerCallbackQuery" || calls[0].body["text"] != "已批准并移动到 /媒体库/JAV/ABC-123" {
		t.Fatalf("call[0] unexpected: %+v", calls[0])
	}
	if calls[1].path != "/bottok-cb/editMessageText" || !strings.Contains(calls[1].body["text"].(string), "✅ 已批准并移动到 /媒体库/JAV/ABC-123") {
		t.Fatalf("call[1] unexpected: %+v", calls[1])
	}
	if calls[2].path != "/bottok-cb/answerCallbackQuery" || calls[2].body["text"] != "已忽略该审核项" {
		t.Fatalf("call[2] unexpected: %+v", calls[2])
	}
	if calls[3].path != "/bottok-cb/editMessageText" || !strings.Contains(calls[3].body["text"].(string), "🚫 已忽略") {
		t.Fatalf("call[3] unexpected: %+v", calls[3])
	}
	if calls[4].path != "/bottok-cb/answerCallbackQuery" || !strings.Contains(calls[4].body["text"].(string), "批准失败: 目标目录已存在") {
		t.Fatalf("call[4] unexpected: %+v", calls[4])
	}
}

func TestTelegramPollerRunBackoffAndCancel(t *testing.T) {
	var (
		pollCount atomic.Int32
		offsetsMu sync.Mutex
		offsets   []int64
		logsMu    sync.Mutex
		logs      []string
	)
	approvedCh := make(chan int64, 1)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	token := "555666:POLL_SECRET_TOKEN"
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bot" + token + "/getUpdates":
			var req getUpdatesReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			offsetsMu.Lock()
			offsets = append(offsets, req.Offset)
			offsetsMu.Unlock()

			n := pollCount.Add(1)
			if n == 1 {
				// Simulate transient error to verify backoff and secret redaction
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"ok":false,"description":"temporary error"}`))
				return
			}
			if n == 2 {
				_, _ = w.Write([]byte(`{"ok":true,"result":[{"update_id":300,"callback_query":{"id":"cb-300","message":{"message_id":7,"chat":{"id":4242},"text":"待审"},"data":"kk:approve:101"}}]}`))
				return
			}
			// Third poll: wait until context cancels
			<-r.Context().Done()
		case "/bot" + token + "/answerCallbackQuery", "/bot" + token + "/editMessageText":
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer tgSrv.Close()

	poller := NewTelegramPoller(
		Options{
			TelegramEnabled:  true,
			TelegramBotToken: token,
			TelegramChatID:   "4242",
			TelegramBaseURL:  tgSrv.URL,
		},
		nil,
		PollerCallbacks{
			OnApprove: func(ctx context.Context, reviewID int64) (string, error) {
				approvedCh <- reviewID
				return "通过", nil
			},
			OnLog: func(level, msg string) {
				logsMu.Lock()
				logs = append(logs, level+": "+msg)
				logsMu.Unlock()
			},
		},
	)
	// Fast timings for unit test determinism
	poller.pollTimeoutSec = 2
	poller.retryBackoff = 20 * time.Millisecond
	poller.maxBackoff = 50 * time.Millisecond

	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		poller.Run(ctx)
	}()

	select {
	case id := <-approvedCh:
		if id != 101 {
			t.Fatalf("approved reviewID = %d, want 101", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for poller to process update")
	}

	// Wait briefly for third poll carrying offset 301, then cancel
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if pollCount.Load() >= 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()

	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("TelegramPoller.Run did not exit promptly after context cancel")
	}

	offsetsMu.Lock()
	if len(offsets) < 3 || offsets[0] != 0 || offsets[1] != 0 || offsets[2] != 301 {
		t.Fatalf("unexpected offsets sequence: %v", offsets)
	}
	offsetsMu.Unlock()

	logsMu.Lock()
	for _, line := range logs {
		if strings.Contains(line, token) {
			t.Fatalf("bot token leaked in poller log: %q", line)
		}
	}
	logsMu.Unlock()
}

func TestTelegramPollerGroupChatUserAuthAndEarlyAck(t *testing.T) {
	type tgCall struct {
		path string
		body map[string]any
	}
	var (
		mu    sync.Mutex
		calls []tgCall
	)

	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		calls = append(calls, tgCall{path: r.URL.Path, body: body})
		mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer tgSrv.Close()

	var approved []int64
	poller := NewTelegramPoller(
		Options{
			TelegramEnabled:  true,
			TelegramBotToken: "grp-tok",
			TelegramChatID:   "-100987654", // Bot posts to group chat
			TelegramBaseURL:  tgSrv.URL,
		},
		[]string{"-100987654", "777001"}, // Group ID + Admin personal User ID
		PollerCallbacks{
			OnApprove: func(ctx context.Context, reviewID int64) (string, error) {
				mu.Lock()
				approved = append(approved, reviewID)
				mu.Unlock()
				if reviewID == 202 {
					time.Sleep(70 * time.Millisecond)
					return "慢速入库完成", nil
				}
				if reviewID == 203 {
					time.Sleep(70 * time.Millisecond)
					return "", errors.New("网盘移动超时")
				}
				return "群内管理员批准成功", nil
			},
		},
	)
	poller.earlyAckDelay = 20 * time.Millisecond

	// 1. Unauthorized group member (From.ID = 666999) in group -100987654 MUST be rejected
	// even though group ID -100987654 is in allowedChatIDs!
	err := poller.ProcessUpdate(context.Background(), TelegramUpdate{
		UpdateID: 1,
		CallbackQuery: &TelegramCallbackQuery{
			ID:      "cb-grp-member",
			From:    &TelegramUser{ID: 666999, Username: "intruder"},
			Message: &TelegramMessage{MessageID: 100, Chat: TelegramChat{ID: -100987654}, Text: "待确认 #200"},
			Data:    "kk:approve:200",
		},
	})
	if err != nil {
		t.Fatalf("unauthorized group member should return nil error, got %v", err)
	}
	mu.Lock()
	if len(approved) != 0 {
		t.Fatalf("unauthorized group member must not trigger OnApprove, got %v", approved)
	}
	if len(calls) != 1 || calls[0].body["text"] != "无权限操作" {
		t.Fatalf("expected unauthorized callback answer, got %+v", calls)
	}
	calls = nil
	mu.Unlock()

	// 2. Authorized admin (From.ID = 777001) clicking inside group -100987654 (or another group -100111222) MUST succeed!
	err = poller.ProcessUpdate(context.Background(), TelegramUpdate{
		UpdateID: 2,
		CallbackQuery: &TelegramCallbackQuery{
			ID:      "cb-grp-admin",
			From:    &TelegramUser{ID: 777001, Username: "admin"},
			Message: &TelegramMessage{MessageID: 101, Chat: TelegramChat{ID: -100111222}, Text: "待确认 #201"},
			Data:    "kk:approve:201",
		},
	})
	if err != nil {
		t.Fatalf("authorized admin in group failed: %v", err)
	}

	// 3. Slow OnApprove (> earlyAckDelay) sends early answerCallbackQuery first, then edits message once done
	err = poller.ProcessUpdate(context.Background(), TelegramUpdate{
		UpdateID: 3,
		CallbackQuery: &TelegramCallbackQuery{
			ID:      "cb-slow-ok",
			From:    &TelegramUser{ID: 777001},
			Message: &TelegramMessage{MessageID: 102, Chat: TelegramChat{ID: -100987654}, Text: "待确认 #202"},
			Data:    "kk:approve:202",
		},
	})
	if err != nil {
		t.Fatalf("slow approve failed: %v", err)
	}

	// 4. Slow OnApprove that fails sends early answerCallbackQuery and keeps inline buttons intact (no editMessageText)
	err = poller.ProcessUpdate(context.Background(), TelegramUpdate{
		UpdateID: 4,
		CallbackQuery: &TelegramCallbackQuery{
			ID:      "cb-slow-fail",
			From:    &TelegramUser{ID: 777001},
			Message: &TelegramMessage{MessageID: 103, Chat: TelegramChat{ID: -100987654}, Text: "待确认 #203"},
			Data:    "kk:approve:203",
		},
	})
	if err == nil {
		t.Fatal("expected error from failing slow OnApprove")
	}

	mu.Lock()
	defer mu.Unlock()
	// Step 2: answer + edit (2)
	// Step 3: early-answer + edit (2)
	// Step 4: early-answer only, NO edit (1) => total 5 calls
	if len(calls) != 5 {
		t.Fatalf("expected 5 TG API calls, got %d: %+v", len(calls), calls)
	}
	if calls[2].path != "/botgrp-tok/answerCallbackQuery" || !strings.Contains(calls[2].body["text"].(string), "正在处理") {
		t.Fatalf("expected early progress ack on slow approve, got %+v", calls[2])
	}
	if calls[3].path != "/botgrp-tok/editMessageText" || !strings.Contains(calls[3].body["text"].(string), "✅ 慢速入库完成") {
		t.Fatalf("expected message edit after slow approve completed, got %+v", calls[3])
	}
	if calls[4].path != "/botgrp-tok/answerCallbackQuery" {
		t.Fatalf("expected only early answerCallbackQuery (no editMessageText) on failed slow approve, got %+v", calls[4])
	}
}

func TestSocks5ProxyAndCloudMetadataSSRFHardening(t *testing.T) {
	// 1. socks5 and socks5h proxies are accepted by validateProxyURL.
	for _, validProxy := range []string{
		"socks5://127.0.0.1:1080",
		"socks5h://user:pass@192.168.1.2:1080",
		"http://10.0.0.2:7890",
		"https://proxy.example.com:8443",
	} {
		u, err := validateProxyURL(validProxy)
		if err != nil || u == nil {
			t.Fatalf("validateProxyURL(%q) unexpected err=%v", validProxy, err)
		}
	}

	// 2. Cloud metadata hosts (including Alibaba Cloud 100.100.100.200, AWS IPv6 fd00:ec2::254,
	// and decimal/octal/hex IPv4 encodings) must be rejected for both proxy and target URLs.
	metadataHosts := []string{
		"169.254.169.254",
		"100.100.100.200",
		"[fd00:ec2::254]",
		"2852039166",
		"0251.0376.0251.0376",
		"0xa9fea9fe",
		"1684301000",
		"0144.0144.0144.0310",
		"0x646464c8",
		"metadata.google.internal",
	}
	for _, host := range metadataHosts {
		if _, err := validateProxyURL("socks5://" + host + ":1080"); err == nil {
			t.Fatalf("validateProxyURL(socks5://%s:1080) must reject cloud metadata host", host)
		}
		if err := validateHTTPURL("http://"+host+"/hook", "Webhook"); err == nil {
			t.Fatalf("validateHTTPURL(http://%s/hook) must reject cloud metadata host", host)
		}
	}

	// 3. Legitimate LAN / loopback hosts must NOT be flagged as cloud metadata.
	for _, allowedHost := range []string{"127.0.0.1", "192.168.1.50", "10.0.0.8", "172.16.0.10", "100.64.0.1"} {
		if isCloudMetadataHost(allowedHost) {
			t.Fatalf("legitimate LAN/loopback host %q must not be blocked", allowedHost)
		}
	}

	// 4. DNS resolving to 100.100.100.200 or fd00:ec2::254 must be blocked at DialContext time.
	origLookup := notifyLookupNetIP
	t.Cleanup(func() { notifyLookupNetIP = origLookup })
	for _, badIP := range []string{"100.100.100.200", "fd00:ec2::254"} {
		ip := netip.MustParseAddr(badIP)
		notifyLookupNetIP = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{ip}, nil
		}
		if _, err := dialNotifySafeContext(context.Background(), "tcp", "rebind.example.invalid:80"); err == nil {
			t.Fatalf("dialNotifySafeContext must reject DNS resolving to %s", badIP)
		}
	}
}

func TestNotifyNoProxyAndProxyModeMetadataNipIOBlocking(t *testing.T) {
	// 1. sharedNotifyTransport MUST have Proxy == nil to prevent HTTP_PROXY env bypass.
	if sharedNotifyTransport.Proxy != nil {
		t.Fatal("sharedNotifyTransport.Proxy must be nil")
	}

	// 2. Proxy-mode Notifier MUST block domains resolving to cloud metadata IPs before hitting the proxy!
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(proxySrv.Close)

	origLookup := netguard.LookupNetIP
	t.Cleanup(func() { netguard.LookupNetIP = origLookup })
	netguard.LookupNetIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch strings.ToLower(strings.TrimSuffix(host, ".")) {
		case "169.254.169.254.nip.io":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "100.100.100.200.nip.io":
			return []netip.Addr{netip.MustParseAddr("100.100.100.200")}, nil
		default:
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
	}

	for _, badWebhook := range []string{
		"http://169.254.169.254.nip.io/hook",
		"http://100.100.100.200.nip.io/hook",
	} {
		n := New(Options{
			Enabled:        true,
			ProxyURL:       proxySrv.URL,
			WebhookEnabled: true,
			WebhookURL:     badWebhook,
		})
		res := n.SendTest(context.Background())
		if len(res) != 1 || res[0].OK {
			t.Fatalf("proxied Notifier must block %s, got %+v", badWebhook, res)
		}
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("proxy must receive 0 hits for cloud metadata domains, got %d", proxyHits.Load())
	}
}
