package storage

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deadblue/elevengo"
	eerrors "github.com/deadblue/elevengo/lowlevel/errors"
	"github.com/deadblue/elevengo/option"
)

type fakeQRAgent struct {
	mu           sync.Mutex
	startedApp   string
	startErr     error
	qrPNG        []byte
	pollCount    int
	pollFn       func(call int, session *elevengo.QrcodeSession) (bool, error)
	cred         elevengo.Credential
	userInfo     elevengo.UserInfo
	userGetErr   error
	userGetCalls int
}

func (f *fakeQRAgent) QrcodeStart(session *elevengo.QrcodeSession, options ...*option.QrcodeOptions) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(options) > 0 && options[0] != nil {
		f.startedApp = options[0].App
	}
	if f.startErr != nil {
		return f.startErr
	}
	session.Image = slices.Clone(f.qrPNG)
	_ = session.Unmarshal(fmt.Sprintf("%s|uid-1|1700000000|sign-1", f.startedApp))
	return nil
}

func (f *fakeQRAgent) QrcodePoll(session *elevengo.QrcodeSession) (bool, error) {
	f.mu.Lock()
	f.pollCount++
	call := f.pollCount
	fn := f.pollFn
	f.mu.Unlock()
	if fn != nil {
		return fn(call, session)
	}
	return false, nil
}

func (f *fakeQRAgent) CredentialExport(cr *elevengo.Credential) {
	f.mu.Lock()
	defer f.mu.Unlock()
	*cr = f.cred
}

func (f *fakeQRAgent) UserGet(info *elevengo.UserInfo) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.userGetCalls++
	if f.userGetErr != nil {
		return f.userGetErr
	}
	*info = f.userInfo
	return nil
}

func TestNormalizeP115QRAppWhitelistAndInvalid(t *testing.T) {
	cases := []struct {
		input   string
		wantApp string
	}{
		// Default & all 20 verified canonical apps
		{"", "tv"},
		{"  ", "tv"},
		{"tv", "tv"},
		{" TV ", "tv"},
		{"apple_tv", "apple_tv"},
		{"APPLE_TV", "apple_tv"},
		{"alipaymini", "alipaymini"},
		{"wechatmini", "wechatmini"},
		{"harmony", "harmony"},
		{" Harmony ", "harmony"},
		{"qharmony", "qharmony"},
		{"os_harmony", "os_harmony"},
		{"os_linux", "os_linux"},
		{"OS_LINUX", "os_linux"},
		{"os_windows", "os_windows"},
		{"os_mac", "os_mac"},
		{"qandroid", "qandroid"},
		{"qios", "qios"},
		{"qipad", "qipad"},
		{"web", "web"},
		{"WEB", "web"},
		{"android", "android"},
		{"ios", "ios"},
		{"ipad", "ipad"},
		{"115android", "115android"},
		{"115ios", "115ios"},
		{"115ipad", "115ipad"},
		{" 115iPad ", "115ipad"},
		// Convenient aliases
		{"linux", "os_linux"},
		{"LINUX", "os_linux"},
		{"windows", "os_windows"},
		{" Windows ", "os_windows"},
		{"mac", "os_mac"},
		{"macos", "os_mac"},
		{"MacOS", "os_mac"},
		{"qandriod", "qandroid"},
		{"QAndriod", "qandroid"},
	}

	seenCanonical := make(map[string]bool)
	for _, tc := range cases {
		gotApp, opt, err := NormalizeP115QRApp(tc.input)
		if err != nil {
			t.Fatalf("NormalizeP115QRApp(%q) err = %v", tc.input, err)
		}
		if gotApp != tc.wantApp || opt == nil || opt.App != tc.wantApp {
			t.Fatalf("NormalizeP115QRApp(%q) = (%q, %+v), want %q", tc.input, gotApp, opt, tc.wantApp)
		}
		seenCanonical[gotApp] = true
	}
	if len(seenCanonical) != 20 {
		t.Fatalf("expected 20 distinct canonical QR apps covered, got %d", len(seenCanonical))
	}

	for _, invalid := range []string{"pc", "desktop", "bad-app", "harmonyos", "win"} {
		_, _, err := NormalizeP115QRApp(invalid)
		if err == nil || !strings.Contains(err.Error(), "不支持") {
			t.Fatalf("NormalizeP115QRApp(%q) err = %v, want Chinese validation error", invalid, err)
		}
	}
}

func TestP115QRLoginManagerStateMachineAndSingleUse(t *testing.T) {
	now := time.Unix(1_750_000_000, 0)

	t.Run("pending_to_confirmed_with_and_without_kid", func(t *testing.T) {
		for _, withKID := range []bool{true, false} {
			cred := elevengo.Credential{UID: "1001_A1_1", CID: "cid-1", SEID: "seid-1"}
			if withKID {
				cred.KID = "kid-1"
			}
			agent := &fakeQRAgent{
				qrPNG: []byte("PNG-BYTES"),
				cred:  cred,
				userInfo: elevengo.UserInfo{
					Id:    1001,
					Name:  "Alice",
					IsVip: true,
				},
				pollFn: func(call int, _ *elevengo.QrcodeSession) (bool, error) {
					if call == 1 {
						return false, nil
					}
					return true, nil
				},
			}
			mgr := newP115QRLoginManager(func(context.Context) p115QRAgent { return agent }, func() time.Time { return now }, 5*time.Minute, 32)

			startRes, err := mgr.Start(t.Context(), "web")
			if err != nil {
				t.Fatalf("Start err = %v", err)
			}
			if startRes.App != "web" || startRes.SessionID == "" || string(startRes.QRPNG) != "PNG-BYTES" {
				t.Fatalf("unexpected startRes: %+v", startRes)
			}
			if startRes.ExpiresAt != now.Add(5*time.Minute).Unix() {
				t.Fatalf("ExpiresAt = %d", startRes.ExpiresAt)
			}
			// Mutate returned slice to confirm clone.
			startRes.QRPNG[0] = 'X'

			poll1, err := mgr.Poll(t.Context(), startRes.SessionID)
			if err != nil || poll1.Status != P115QRStatusPending || poll1.Cookie != "" {
				t.Fatalf("poll1 = (%+v, %v)", poll1, err)
			}

			poll2, err := mgr.Poll(t.Context(), startRes.SessionID)
			if err != nil || poll2.Status != P115QRStatusConfirmed {
				t.Fatalf("poll2 = (%+v, %v)", poll2, err)
			}
			wantCookie := "UID=1001_A1_1; CID=cid-1; SEID=seid-1"
			if withKID {
				wantCookie += "; KID=kid-1"
			}
			if poll2.Cookie != wantCookie || poll2.UserID != 1001 || poll2.UserName != "Alice" || !poll2.IsVip || poll2.AccountScope != "115:1001" {
				t.Fatalf("unexpected confirmed poll2: %+v", poll2)
			}

			// Session must be destroyed immediately so subsequent poll cannot replay credentials.
			if mgr.ActiveSessions() != 0 {
				t.Fatalf("ActiveSessions = %d, want 0", mgr.ActiveSessions())
			}
			poll3, err := mgr.Poll(t.Context(), startRes.SessionID)
			if err != nil || poll3.Status != P115QRStatusExpired || poll3.Cookie != "" {
				t.Fatalf("poll3 after destruction = (%+v, %v)", poll3, err)
			}
			if agent.pollCount != 2 || agent.userGetCalls != 1 {
				t.Fatalf("upstream called after session destruction: poll=%d userGet=%d", agent.pollCount, agent.userGetCalls)
			}
		}
	})

	t.Run("concurrent_poll_consumes_only_once", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		var gateOnce sync.Once
		agent := &fakeQRAgent{
			qrPNG:    []byte("PNG"),
			cred:     elevengo.Credential{UID: "2002_A1_1", CID: "c2", SEID: "s2"},
			userInfo: elevengo.UserInfo{Id: 2002, Name: "Bob"},
			pollFn: func(call int, _ *elevengo.QrcodeSession) (bool, error) {
				gateOnce.Do(func() { close(entered) })
				<-release
				return call == 1, nil
			},
		}
		mgr := newP115QRLoginManager(func(context.Context) p115QRAgent { return agent }, func() time.Time { return now }, 5*time.Minute, 32)
		st, err := mgr.Start(t.Context(), "")
		if err != nil {
			t.Fatal(err)
		}

		resCh := make(chan *P115QRPollResult, 2)
		for i := 0; i < 2; i++ {
			go func() {
				r, err := mgr.Poll(t.Context(), st.SessionID)
				if err != nil {
					t.Errorf("Poll err = %v", err)
				}
				resCh <- r
			}()
		}
		<-entered
		time.Sleep(15 * time.Millisecond)
		close(release)

		r1, r2 := <-resCh, <-resCh
		statuses := []string{r1.Status, r2.Status}
		slices.Sort(statuses)
		if !slices.Equal(statuses, []string{P115QRStatusConfirmed, P115QRStatusExpired}) {
			t.Fatalf("expected exactly one confirmed and one expired, got %v (%+v, %+v)", statuses, r1, r2)
		}
	})
}

func TestP115QRLoginManagerCancelledExpiredAndSanitizedError(t *testing.T) {
	now := time.Unix(1_750_000_000, 0)

	t.Run("cancelled", func(t *testing.T) {
		agent := &fakeQRAgent{
			qrPNG: []byte("PNG"),
			pollFn: func(int, *elevengo.QrcodeSession) (bool, error) {
				return false, elevengo.ErrQrcodeCancelled
			},
		}
		mgr := newP115QRLoginManager(func(context.Context) p115QRAgent { return agent }, func() time.Time { return now }, 5*time.Minute, 32)
		st, err := mgr.Start(t.Context(), "android")
		if err != nil {
			t.Fatal(err)
		}
		p, err := mgr.Poll(t.Context(), st.SessionID)
		if err != nil || p.Status != P115QRStatusCancelled {
			t.Fatalf("Poll(cancelled) = (%+v, %v)", p, err)
		}
		if mgr.ActiveSessions() != 0 {
			t.Fatalf("expected session removed after cancel")
		}
	})

	t.Run("upstream_expired", func(t *testing.T) {
		agent := &fakeQRAgent{
			qrPNG: []byte("PNG"),
			pollFn: func(int, *elevengo.QrcodeSession) (bool, error) {
				return false, eerrors.ErrQrcodeExpired
			},
		}
		mgr := newP115QRLoginManager(func(context.Context) p115QRAgent { return agent }, func() time.Time { return now }, 5*time.Minute, 32)
		st, err := mgr.Start(t.Context(), "ios")
		if err != nil {
			t.Fatal(err)
		}
		p, err := mgr.Poll(t.Context(), st.SessionID)
		if err != nil || p.Status != P115QRStatusExpired {
			t.Fatalf("Poll(expired) = (%+v, %v)", p, err)
		}
		if mgr.ActiveSessions() != 0 {
			t.Fatalf("expected session removed after upstream expiry")
		}
	})

	t.Run("error_sanitization", func(t *testing.T) {
		agent := &fakeQRAgent{
			qrPNG: []byte("PNG"),
			pollFn: func(int, *elevengo.QrcodeSession) (bool, error) {
				return false, &url.Error{
					Op:  "Get",
					URL: "https://qrcodeapi.115.com/get/status/?sign=secret",
					Err: errors.New("network down SEID=secret_seid UID=1001_A1_1"),
				}
			},
		}
		mgr := newP115QRLoginManager(func(context.Context) p115QRAgent { return agent }, func() time.Time { return now }, 5*time.Minute, 32)
		st, err := mgr.Start(t.Context(), "tv")
		if err != nil {
			t.Fatal(err)
		}
		_, err = mgr.Poll(t.Context(), st.SessionID)
		if err == nil {
			t.Fatal("expected error")
		}
		for _, forbidden := range []string{"https://", "secret_seid", "1001_A1_1"} {
			if strings.Contains(err.Error(), forbidden) {
				t.Fatalf("QR poll error leaked %q in %q", forbidden, err.Error())
			}
		}
	})
}

func TestP115QRLoginManagerTTLAndMaxActiveSessions(t *testing.T) {
	var mu sync.Mutex
	now := time.Unix(1_750_000_000, 0)
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	mgr := newP115QRLoginManager(
		func(context.Context) p115QRAgent {
			return &fakeQRAgent{
				qrPNG:    []byte("PNG"),
				cred:     elevengo.Credential{UID: "3003_A1_1", CID: "c", SEID: "s"},
				userInfo: elevengo.UserInfo{Id: 3003, Name: "Carol"},
				pollFn:   func(int, *elevengo.QrcodeSession) (bool, error) { return true, nil },
			}
		},
		func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		},
		5*time.Minute,
		32,
	)

	// Start 32 concurrent sessions cleanly.
	var wg sync.WaitGroup
	sessionIDs := make([]string, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			res, err := mgr.Start(t.Context(), "tv")
			if err != nil {
				t.Errorf("Start(%d) err = %v", idx, err)
				return
			}
			sessionIDs[idx] = res.SessionID
		}(i)
	}
	wg.Wait()

	if mgr.ActiveSessions() != 32 {
		t.Fatalf("ActiveSessions = %d, want 32", mgr.ActiveSessions())
	}

	// 33rd session must be rejected by cap.
	if _, err := mgr.Start(t.Context(), "tv"); err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("33rd Start err = %v, want max session limit error", err)
	}

	// Confirming one session frees a slot immediately.
	confirmed, err := mgr.Poll(t.Context(), sessionIDs[0])
	if err != nil || confirmed.Status != P115QRStatusConfirmed {
		t.Fatalf("Poll(0) = (%+v, %v)", confirmed, err)
	}
	res33, err := mgr.Start(t.Context(), "qandroid")
	if err != nil || res33.App != "qandroid" {
		t.Fatalf("Start after slot freed = (%+v, %v)", res33, err)
	}

	// Advancing past 5m TTL expires all remaining sessions and frees all slots.
	advance(5*time.Minute + time.Second)
	if mgr.ActiveSessions() != 0 {
		t.Fatalf("ActiveSessions after TTL = %d, want 0", mgr.ActiveSessions())
	}
	expiredPoll, err := mgr.Poll(t.Context(), sessionIDs[1])
	if err != nil || expiredPoll.Status != P115QRStatusExpired {
		t.Fatalf("Poll(expired) = (%+v, %v)", expiredPoll, err)
	}
	if _, err := mgr.Start(t.Context(), "wechatmini"); err != nil {
		t.Fatalf("Start after TTL expiry err = %v", err)
	}
}
