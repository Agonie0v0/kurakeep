package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

type mockP115QRService struct {
	polls      atomic.Int32
	secretCook string
}

func (m *mockP115QRService) Start(_ context.Context, app string) (*storage.P115QRStartResult, error) {
	return &storage.P115QRStartResult{
		SessionID: "qr-sess-001",
		App:       app,
		QRPNG:     []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A},
		ExpiresAt: 1800000000,
	}, nil
}

func (m *mockP115QRService) Poll(_ context.Context, sessionID string) (*storage.P115QRPollResult, error) {
	n := m.polls.Add(1)
	if n == 1 {
		return &storage.P115QRPollResult{
			SessionID: sessionID,
			App:       "tv",
			Status:    storage.P115QRStatusPending,
			ExpiresAt: 1800000000,
		}, nil
	}
	return &storage.P115QRPollResult{
		SessionID:    sessionID,
		App:          "tv",
		Status:       storage.P115QRStatusConfirmed,
		Cookie:       m.secretCook,
		UserID:       889900,
		UserName:     "KuraUser",
		IsVip:        true,
		AccountScope: "115:889900",
	}, nil
}

func TestP115QRLoginStartPollAndAutoSaveNeverLeaksCookie(t *testing.T) {
	const secretCookie = "UID=889900_A1_abc; CID=777; SEID=super_secret_seid_999"
	mockQR := &mockP115QRService{secretCook: secretCookie}
	var playbackCloseCount atomic.Int32

	env := setupTestEnvWithOptions(t,
		WithInitialPassword("secret"),
		withP115QRService(mockQR),
		WithPlaybackClientFactory(func(c config.AppConfig) (storage.Client, error) {
			return &mockPlaybackClient{backend: c.Backend, closeCount: &playbackCloseCount}, nil
		}),
	)
	env.login(t, "secret")

	// Prime playback client cache so we can verify QR auto_save invalidates it.
	cfg := config.DefaultConfig()
	cfg.Strm.Enabled = true
	cfg.Strm.OutputRoot = t.TempDir()
	cfg.Strm.SignSecret = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	cfg.Cookies115 = "UID=old_1; CID=old; SEID=old"
	_ = env.db.SaveConfig(t.Context(), cfg)
	if _, err := env.srv.getPlaybackClient(cfg, config.Backend115); err != nil {
		t.Fatal(err)
	}

	// 1. Start QR session
	resp, raw := env.doJSON(t, http.MethodPost, "/api/storage/115/qr/start", map[string]string{"app": "tv"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("qr/start = %d body=%s", resp.StatusCode, raw)
	}
	var startPayload map[string]any
	if err := json.Unmarshal(raw, &startPayload); err != nil {
		t.Fatal(err)
	}
	if startPayload["session_id"] != "qr-sess-001" || startPayload["app"] != "tv" || strings.TrimSpace(startPayload["qr_png_base64"].(string)) == "" {
		t.Fatalf("unexpected qr/start payload: %s", raw)
	}

	// 2. First poll -> pending, Cookie NOT overwritten
	resp, raw = env.doJSON(t, http.MethodPost, "/api/storage/115/qr/poll", map[string]any{
		"session_id": "qr-sess-001",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("qr/poll(pending) = %d body=%s", resp.StatusCode, raw)
	}
	var pendingPayload map[string]any
	_ = json.Unmarshal(raw, &pendingPayload)
	if pendingPayload["status"] != "pending" || pendingPayload["saved"] != false {
		t.Fatalf("unexpected pending payload: %s", raw)
	}
	if strings.Contains(string(raw), secretCookie) || strings.Contains(string(raw), "super_secret_seid_999") {
		t.Fatalf("qr/poll response leaked cookie: %s", raw)
	}

	// 3. Second poll -> confirmed + default auto_save=true + switch_backend=true
	resp, raw = env.doJSON(t, http.MethodPost, "/api/storage/115/qr/poll", map[string]any{
		"session_id":     "qr-sess-001",
		"switch_backend": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("qr/poll(confirmed) = %d body=%s", resp.StatusCode, raw)
	}
	bodyStr := string(raw)
	if strings.Contains(bodyStr, secretCookie) || strings.Contains(bodyStr, "super_secret_seid_999") || strings.Contains(strings.ToLower(bodyStr), `"cookie"`) {
		t.Fatalf("CRITICAL: qr/poll response leaked plaintext cookie: %s", bodyStr)
	}
	var confPayload map[string]any
	_ = json.Unmarshal(raw, &confPayload)
	if confPayload["status"] != "confirmed" || confPayload["saved"] != true || confPayload["cookies_115_set"] != true ||
		confPayload["user_name"] != "KuraUser" || confPayload["is_vip"] != true || confPayload["account_scope"] != "115:889900" {
		t.Fatalf("unexpected confirmed payload: %s", bodyStr)
	}

	savedCfg, err := env.db.LoadConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if savedCfg.Cookies115 != secretCookie {
		t.Fatalf("expected Cookies115 saved to DB, got %q", savedCfg.Cookies115)
	}
	if savedCfg.Backend != config.Backend115 {
		t.Fatalf("expected Backend switched to 115, got %q", savedCfg.Backend)
	}
	if playbackCloseCount.Load() != 1 {
		t.Fatalf("expected cached playback client closed/invalidated on QR auto_save, closeCount=%d", playbackCloseCount.Load())
	}

	// 4. auto_save=false must not overwrite saved DB Cookie
	mockQR.secretCook = "UID=other; CID=2; SEID=other_secret"
	resp, raw = env.doJSON(t, http.MethodPost, "/api/storage/115/qr/poll", map[string]any{
		"session_id": "qr-sess-001",
		"auto_save":  false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("qr/poll(auto_save=false) = %d body=%s", resp.StatusCode, raw)
	}
	var noSavePayload map[string]any
	_ = json.Unmarshal(raw, &noSavePayload)
	if noSavePayload["saved"] != false {
		t.Fatalf("expected saved=false when auto_save=false: %s", raw)
	}
	afterCfg, _ := env.db.LoadConfig(t.Context())
	if afterCfg.Cookies115 != secretCookie {
		t.Fatalf("expected DB cookie untouched when auto_save=false, got %q", afterCfg.Cookies115)
	}
}
