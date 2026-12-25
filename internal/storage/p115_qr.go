package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/deadblue/elevengo"
	eerrors "github.com/deadblue/elevengo/lowlevel/errors"
	"github.com/deadblue/elevengo/option"
)

const (
	// P115QRStatusPending indicates the QR code is waiting to be scanned/confirmed.
	P115QRStatusPending = "pending"
	// P115QRStatusConfirmed indicates QR code login succeeded and credentials were exported.
	P115QRStatusConfirmed = "confirmed"
	// P115QRStatusCancelled indicates the user cancelled the QR login on their device.
	P115QRStatusCancelled = "cancelled"
	// P115QRStatusExpired indicates the QR session expired or was already consumed/invalidated.
	P115QRStatusExpired = "expired"

	p115QRSessionTTL        = 5 * time.Minute
	p115QRMaxActiveSessions = 32
)

// P115QRStartResult describes a newly created 115 QR login session.
type P115QRStartResult struct {
	SessionID string `json:"session_id"`
	App       string `json:"app"`
	QRPNG     []byte `json:"qr_png"`
	ExpiresAt int64  `json:"expires_at"`
}

// P115QRPollResult describes the polled status and (when confirmed) exported session credentials.
type P115QRPollResult struct {
	SessionID    string `json:"session_id"`
	App          string `json:"app,omitempty"`
	Status       string `json:"status"`
	ExpiresAt    int64  `json:"expires_at,omitempty"`
	Cookie       string `json:"cookie,omitempty"`
	UserID       int    `json:"user_id,omitempty"`
	UserName     string `json:"user_name,omitempty"`
	IsVip        bool   `json:"is_vip,omitempty"`
	AccountScope string `json:"account_scope,omitempty"`
}

// NormalizeP115QRApp validates and maps a 115 QR login app identifier to its canonical name and elevengo option.
func NormalizeP115QRApp(app string) (string, *option.QrcodeOptions, error) {
	trimmed := strings.TrimSpace(app)
	var canonical string
	switch strings.ToLower(trimmed) {
	case "", "tv":
		canonical = "tv"
	case "apple_tv":
		canonical = "apple_tv"
	case "alipaymini":
		canonical = "alipaymini"
	case "wechatmini":
		canonical = "wechatmini"
	case "harmony":
		canonical = "harmony"
	case "qharmony":
		canonical = "qharmony"
	case "os_harmony":
		canonical = "os_harmony"
	case "os_linux", "linux":
		canonical = "os_linux"
	case "os_windows", "windows":
		canonical = "os_windows"
	case "os_mac", "mac", "macos":
		canonical = "os_mac"
	case "qandroid", "qandriod":
		canonical = "qandroid"
	case "qios":
		canonical = "qios"
	case "qipad":
		canonical = "qipad"
	case "web":
		canonical = "web"
	case "android":
		canonical = "android"
	case "ios":
		canonical = "ios"
	case "ipad":
		canonical = "ipad"
	case "115android":
		canonical = "115android"
	case "115ios":
		canonical = "115ios"
	case "115ipad":
		canonical = "115ipad"
	default:
		return "", nil, fmt.Errorf("不支持的 115 扫码登录终端类型: %s", trimmed)
	}
	return canonical, &option.QrcodeOptions{App: canonical}, nil
}

type p115QRAgent interface {
	QrcodeStart(session *elevengo.QrcodeSession, options ...*option.QrcodeOptions) error
	QrcodePoll(session *elevengo.QrcodeSession) (bool, error)
	CredentialExport(cr *elevengo.Credential)
	UserGet(info *elevengo.UserInfo) error
}

type p115QRAgentFactory func(ctx context.Context) p115QRAgent

func defaultP115QRAgentFactory(context.Context) p115QRAgent {
	return elevengo.Default()
}

type p115QRSession struct {
	id        string
	app       string
	agent     p115QRAgent
	qrSession elevengo.QrcodeSession
	expiresAt time.Time
	opMu      sync.Mutex
	consumed  bool
}

// P115QRLoginManager manages ephemeral 115 QR login sessions with bounded concurrency and automatic expiry.
type P115QRLoginManager struct {
	mu            sync.Mutex
	sessions      map[string]*p115QRSession
	pendingStarts int
	maxSessions   int
	ttl           time.Duration
	now           func() time.Time
	agentFactory  p115QRAgentFactory
}

// NewP115QRLoginManager creates a P115QRLoginManager backed by elevengo.Default(), 5-minute TTL, and 32-session cap.
func NewP115QRLoginManager() *P115QRLoginManager {
	return newP115QRLoginManager(defaultP115QRAgentFactory, time.Now, p115QRSessionTTL, p115QRMaxActiveSessions)
}

func newP115QRLoginManager(
	factory p115QRAgentFactory,
	now func() time.Time,
	ttl time.Duration,
	maxSessions int,
) *P115QRLoginManager {
	if factory == nil {
		factory = defaultP115QRAgentFactory
	}
	if now == nil {
		now = time.Now
	}
	if ttl <= 0 {
		ttl = p115QRSessionTTL
	}
	if maxSessions <= 0 {
		maxSessions = p115QRMaxActiveSessions
	}
	return &P115QRLoginManager{
		sessions:     make(map[string]*p115QRSession),
		maxSessions:  maxSessions,
		ttl:          ttl,
		now:          now,
		agentFactory: factory,
	}
}

func (m *P115QRLoginManager) currentTime() time.Time {
	if m != nil && m.now != nil {
		return m.now()
	}
	return time.Now()
}

func (m *P115QRLoginManager) cleanupExpiredLocked(now time.Time) {
	for id, sess := range m.sessions {
		if !now.Before(sess.expiresAt) {
			delete(m.sessions, id)
		}
	}
}

// ActiveSessions returns the number of active, non-expired QR login sessions.
func (m *P115QRLoginManager) ActiveSessions() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cleanupExpiredLocked(m.currentTime())
	return len(m.sessions)
}

// Start initiates a new 115 QR login session for the requested client app type.
func (m *P115QRLoginManager) Start(ctx context.Context, app string) (*P115QRStartResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("115 扫码登录管理器未初始化")
	}

	normApp, qrOpt, err := NormalizeP115QRApp(app)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	m.cleanupExpiredLocked(m.currentTime())
	if len(m.sessions)+m.pendingStarts >= m.maxSessions {
		m.mu.Unlock()
		return nil, fmt.Errorf("活跃 115 扫码会话数已达上限 (%d)，请稍后再试", m.maxSessions)
	}
	m.pendingStarts++
	m.mu.Unlock()

	reserved := true
	defer func() {
		if reserved {
			m.mu.Lock()
			m.pendingStarts--
			m.mu.Unlock()
		}
	}()

	agent := m.agentFactory(ctx)
	if agent == nil {
		return nil, errors.New("初始化 115 扫码会话客户端失败")
	}

	var qrSession elevengo.QrcodeSession
	if err := agent.QrcodeStart(&qrSession, qrOpt); err != nil {
		return nil, sanitizeQRError("启动 115 扫码登录失败", err)
	}
	if len(qrSession.Image) == 0 {
		return nil, errors.New("115 未返回有效的登录二维码")
	}

	sid, err := generateQRSessionID()
	if err != nil {
		return nil, fmt.Errorf("生成扫码会话 ID 失败: %w", err)
	}

	now := m.currentTime()
	expiresAt := now.Add(m.ttl)
	sess := &p115QRSession{
		id:        sid,
		app:       normApp,
		agent:     agent,
		qrSession: qrSession,
		expiresAt: expiresAt,
	}

	m.mu.Lock()
	m.pendingStarts--
	reserved = false
	m.cleanupExpiredLocked(now)
	m.sessions[sid] = sess
	m.mu.Unlock()

	return &P115QRStartResult{
		SessionID: sid,
		App:       normApp,
		QRPNG:     slices.Clone(qrSession.Image),
		ExpiresAt: expiresAt.Unix(),
	}, nil
}

// Poll checks the status of sessionID and destroys the session upon confirmation, cancellation, or expiry.
func (m *P115QRLoginManager) Poll(ctx context.Context, sessionID string) (*P115QRPollResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("115 扫码登录管理器未初始化")
	}

	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, errors.New("扫码会话 ID 不能为空")
	}

	m.mu.Lock()
	now := m.currentTime()
	sess, ok := m.sessions[sid]
	if ok && !now.Before(sess.expiresAt) {
		expiredApp := sess.app
		expiredAt := sess.expiresAt.Unix()
		delete(m.sessions, sid)
		m.cleanupExpiredLocked(now)
		m.mu.Unlock()
		return &P115QRPollResult{
			SessionID: sid,
			App:       expiredApp,
			Status:    P115QRStatusExpired,
			ExpiresAt: expiredAt,
		}, nil
	}
	m.cleanupExpiredLocked(now)
	if !ok {
		m.mu.Unlock()
		return &P115QRPollResult{
			SessionID: sid,
			Status:    P115QRStatusExpired,
		}, nil
	}
	m.mu.Unlock()

	sess.opMu.Lock()
	defer sess.opMu.Unlock()

	if sess.consumed || !m.currentTime().Before(sess.expiresAt) {
		m.deleteSession(sid, sess)
		return &P115QRPollResult{
			SessionID: sid,
			App:       sess.app,
			Status:    P115QRStatusExpired,
			ExpiresAt: sess.expiresAt.Unix(),
		}, nil
	}

	done, err := sess.agent.QrcodePoll(&sess.qrSession)
	if err != nil {
		switch {
		case errors.Is(err, elevengo.ErrQrcodeCancelled):
			sess.consumed = true
			m.deleteSession(sid, sess)
			return &P115QRPollResult{
				SessionID: sid,
				App:       sess.app,
				Status:    P115QRStatusCancelled,
				ExpiresAt: sess.expiresAt.Unix(),
			}, nil
		case errors.Is(err, eerrors.ErrQrcodeExpired):
			sess.consumed = true
			m.deleteSession(sid, sess)
			return &P115QRPollResult{
				SessionID: sid,
				App:       sess.app,
				Status:    P115QRStatusExpired,
				ExpiresAt: sess.expiresAt.Unix(),
			}, nil
		default:
			if !m.currentTime().Before(sess.expiresAt) {
				sess.consumed = true
				m.deleteSession(sid, sess)
				return &P115QRPollResult{
					SessionID: sid,
					App:       sess.app,
					Status:    P115QRStatusExpired,
					ExpiresAt: sess.expiresAt.Unix(),
				}, nil
			}
			return nil, sanitizeQRError("轮询 115 扫码状态失败", err)
		}
	}

	if !done {
		if !m.currentTime().Before(sess.expiresAt) {
			sess.consumed = true
			m.deleteSession(sid, sess)
			return &P115QRPollResult{
				SessionID: sid,
				App:       sess.app,
				Status:    P115QRStatusExpired,
				ExpiresAt: sess.expiresAt.Unix(),
			}, nil
		}
		return &P115QRPollResult{
			SessionID: sid,
			App:       sess.app,
			Status:    P115QRStatusPending,
			ExpiresAt: sess.expiresAt.Unix(),
		}, nil
	}

	// Destroy the session immediately upon confirmation so credentials can never be polled twice.
	sess.consumed = true
	m.deleteSession(sid, sess)

	var cred elevengo.Credential
	sess.agent.CredentialExport(&cred)
	cookie, err := format115CredentialCookie(&cred)
	if err != nil {
		return nil, err
	}

	var info elevengo.UserInfo
	if err := sess.agent.UserGet(&info); err != nil {
		return nil, sanitizeQRError("获取 115 用户信息失败", err)
	}

	scope := accountScope(cred.UID)
	if scope == "" && info.Id > 0 {
		scope = fmt.Sprintf("115:%d", info.Id)
	}

	return &P115QRPollResult{
		SessionID:    sid,
		App:          sess.app,
		Status:       P115QRStatusConfirmed,
		ExpiresAt:    sess.expiresAt.Unix(),
		Cookie:       cookie,
		UserID:       info.Id,
		UserName:     strings.TrimSpace(info.Name),
		IsVip:        info.IsVip,
		AccountScope: scope,
	}, nil
}

func (m *P115QRLoginManager) deleteSession(sid string, sess *p115QRSession) {
	m.mu.Lock()
	if cur, ok := m.sessions[sid]; ok && cur == sess {
		delete(m.sessions, sid)
	}
	m.mu.Unlock()
}

func format115CredentialCookie(cred *elevengo.Credential) (string, error) {
	if cred == nil {
		return "", errors.New("115 扫码登录未返回有效凭据")
	}
	uid := strings.TrimSpace(cred.UID)
	cid := strings.TrimSpace(cred.CID)
	seid := strings.TrimSpace(cred.SEID)
	kid := strings.TrimSpace(cred.KID)
	if uid == "" || cid == "" || seid == "" {
		return "", errors.New("115 扫码登录返回的凭据字段不完整")
	}
	if kid != "" {
		return fmt.Sprintf("UID=%s; CID=%s; SEID=%s; KID=%s", uid, cid, seid, kid), nil
	}
	return fmt.Sprintf("UID=%s; CID=%s; SEID=%s", uid, cid, seid), nil
}

func generateQRSessionID() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

func sanitizeQRError(prefix string, err error) error {
	if err == nil {
		return nil
	}
	var uerr *url.Error
	for errors.As(err, &uerr) && uerr.Err != nil {
		err = uerr.Err
		uerr = nil
	}
	clean := sanitizeSensitiveText(err.Error())
	if clean != err.Error() {
		return fmt.Errorf("%s: %s", prefix, clean)
	}
	return fmt.Errorf("%s: %w", prefix, err)
}
