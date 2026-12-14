package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Agonie0v0/kurakeep/internal/db"
	"golang.org/x/crypto/bcrypt"
)

const (
	sessionCookieName = "kurakeep_session"
	kvUsername        = "admin_username"
	kvPasswordHash    = "admin_password_hash"
	kvSessionSecret   = "session_secret"
	sessionTTL        = 7 * 24 * time.Hour

	loginMaxFailures     = 5
	loginFailureWindow   = 5 * time.Minute
	loginLockoutDuration = 1 * time.Minute
	loginMaxTrackedIPs   = 1024
	errTooManyLoginTries = "登录尝试过于频繁，请稍后再试"
)

var errInvalidOldPassword = errors.New("当前密码错误")

type loginAttemptEntry struct {
	failures    []time.Time
	lockedUntil time.Time
	lastSeen    time.Time
}

// AuthManager handles username/password verification, credential updates, login rate limiting, and HMAC-signed session cookies.
type AuthManager struct {
	db            *db.DB
	envUsername   string
	envPassword   string
	mu            sync.RWMutex
	secret        []byte
	nowFn         func() time.Time
	loginMu       sync.Mutex
	loginAttempts map[string]*loginAttemptEntry
}

func (a *AuthManager) now() time.Time {
	if a.nowFn != nil {
		return a.nowFn()
	}
	return time.Now()
}

func resolveEnvFallback(initial string, envKeys []string, fallback string) string {
	if v := strings.TrimSpace(initial); v != "" {
		return v
	}
	for _, key := range envKeys {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return fallback
}

// NewAuthManager initializes password fallback (with env/default username) and loads or generates the persistent HMAC session secret.
func NewAuthManager(database *db.DB, initialPassword string) (*AuthManager, error) {
	return NewAuthManagerWithUsername(database, "", initialPassword)
}

// NewAuthManagerWithUsername initializes username/password fallbacks and loads or generates the persistent HMAC session secret.
func NewAuthManagerWithUsername(database *db.DB, initialUsername, initialPassword string) (*AuthManager, error) {
	user := resolveEnvFallback(initialUsername, []string{"KURAKEEP_USERNAME", "RINSE_USERNAME", "WEB_USERNAME"}, "admin")
	pwd := resolveEnvFallback(initialPassword, []string{"KURAKEEP_PASSWORD", "RINSE_PASSWORD", "WEB_PASSWORD"}, "kurakeep")

	am := &AuthManager{
		db:          database,
		envUsername: user,
		envPassword: pwd,
	}
	if err := am.ensureSecret(context.Background()); err != nil {
		return nil, err
	}
	return am, nil
}

func (a *AuthManager) ensureSecret(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if len(a.secret) > 0 {
		return nil
	}
	if raw, ok, err := a.db.GetKV(ctx, kvSessionSecret); err == nil && ok && strings.TrimSpace(raw) != "" {
		if decoded, decErr := hex.DecodeString(strings.TrimSpace(raw)); decErr == nil && len(decoded) >= 16 {
			a.secret = decoded
			return nil
		}
	}

	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Errorf("generate session secret: %w", err)
	}
	if err := a.db.SetKV(ctx, kvSessionSecret, hex.EncodeToString(buf)); err != nil {
		return err
	}
	a.secret = buf
	return nil
}

// ReloadSecret reloads kvSessionSecret from SQLite, generating and persisting a new secret if missing
// (e.g. after database restore) without wiping the in-memory secret on transient DB errors.
func (a *AuthManager) ReloadSecret(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	raw, ok, err := a.db.GetKV(ctx, kvSessionSecret)
	if err != nil {
		return err
	}
	if ok && strings.TrimSpace(raw) != "" {
		if decoded, decErr := hex.DecodeString(strings.TrimSpace(raw)); decErr == nil && len(decoded) >= 16 {
			a.secret = decoded
			return nil
		}
	}

	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Errorf("generate session secret: %w", err)
	}
	if err := a.db.SetKV(ctx, kvSessionSecret, hex.EncodeToString(buf)); err != nil {
		return err
	}
	a.secret = buf
	return nil
}

// ValidateUsername trims and validates a console username (2-32 runes, no whitespace or control characters).
func ValidateUsername(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	count := utf8.RuneCountInString(trimmed)
	if count < 2 || count > 32 {
		return "", errors.New("用户名长度需在 2 至 32 个字符之间")
	}
	for _, r := range trimmed {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", errors.New("用户名不能包含空格或控制字符")
		}
	}
	return trimmed, nil
}

// CurrentUsername returns the active console username from SQLite kv (if set and valid), else env/default "admin".
func (a *AuthManager) CurrentUsername(ctx context.Context) string {
	if a.db != nil {
		if raw, ok, err := a.db.GetKV(ctx, kvUsername); err == nil && ok {
			if trimmed, vErr := ValidateUsername(raw); vErr == nil {
				return trimmed
			}
		}
	}
	if u := strings.TrimSpace(a.envUsername); u != "" {
		return u
	}
	return "admin"
}

// IsDefaultUsername reports whether the active console username still equals default "admin".
func (a *AuthManager) IsDefaultUsername(ctx context.Context) bool {
	return strings.EqualFold(a.CurrentUsername(ctx), "admin")
}

// IsDefaultPassword reports whether login still relies on the default "kurakeep" password.
func (a *AuthManager) IsDefaultPassword(ctx context.Context) bool {
	if raw, ok, err := a.db.GetKV(ctx, kvPasswordHash); err == nil && ok && strings.TrimSpace(raw) != "" {
		return false
	}
	return a.envPassword == "kurakeep"
}

// IsDefaultCredentials reports whether both password and username still rely on default values.
func (a *AuthManager) IsDefaultCredentials(ctx context.Context) bool {
	return a.IsDefaultPassword(ctx) && a.IsDefaultUsername(ctx)
}

// VerifyPassword checks password against the persisted bcrypt hash if set, otherwise env/default password.
func (a *AuthManager) VerifyPassword(ctx context.Context, password string) bool {
	if raw, ok, err := a.db.GetKV(ctx, kvPasswordHash); err == nil && ok && strings.TrimSpace(raw) != "" {
		return bcrypt.CompareHashAndPassword([]byte(raw), []byte(password)) == nil
	}
	h1 := sha256.Sum256([]byte(password))
	h2 := sha256.Sum256([]byte(a.envPassword))
	return subtle.ConstantTimeCompare(h1[:], h2[:]) == 1
}

// VerifyCredentials checks trimmed lowercase username via SHA256 constant-time comparison and password via VerifyPassword.
// Both checks are always evaluated before combining so timing does not leak whether username alone matched.
func (a *AuthManager) VerifyCredentials(ctx context.Context, username, password string) bool {
	gotUser := strings.ToLower(strings.TrimSpace(username))
	wantUser := strings.ToLower(strings.TrimSpace(a.CurrentUsername(ctx)))

	u1 := sha256.Sum256([]byte(gotUser))
	u2 := sha256.Sum256([]byte(wantUser))
	userMatch := subtle.ConstantTimeCompare(u1[:], u2[:])

	pwdMatch := 0
	if a.VerifyPassword(ctx, password) {
		pwdMatch = 1
	}
	return gotUser != "" && password != "" && (userMatch&pwdMatch) == 1
}

// UpdateCredentials verifies oldPassword, updates username and/or password in SQLite kv,
// and rotates kvSessionSecret under lock so previously issued session tokens are immediately invalidated.
func (a *AuthManager) UpdateCredentials(ctx context.Context, oldPassword, newPassword, newUsername string) error {
	if !a.VerifyPassword(ctx, oldPassword) {
		return errInvalidOldPassword
	}
	trimmedUser := strings.TrimSpace(newUsername)
	trimmedPwd := strings.TrimSpace(newPassword)
	if trimmedUser == "" && trimmedPwd == "" {
		return errors.New("请至少填写新用户名或新密码")
	}

	var validUser string
	if newUsername != "" {
		u, err := ValidateUsername(newUsername)
		if err != nil {
			return err
		}
		validUser = u
	}

	var hashedPwd string
	if newPassword != "" {
		if trimmedPwd == "" || len(newPassword) < 4 {
			return errors.New("新密码长度至少 4 位")
		}
		hashed, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
		if err != nil {
			return fmt.Errorf("hash password: %w", err)
		}
		hashedPwd = string(hashed)
	}

	newSecret := make([]byte, 32)
	if _, err := rand.Read(newSecret); err != nil {
		return fmt.Errorf("rotate session secret: %w", err)
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if validUser != "" {
		if err := a.db.SetKV(ctx, kvUsername, validUser); err != nil {
			return err
		}
	}
	if hashedPwd != "" {
		if err := a.db.SetKV(ctx, kvPasswordHash, hashedPwd); err != nil {
			return err
		}
	}
	if err := a.db.SetKV(ctx, kvSessionSecret, hex.EncodeToString(newSecret)); err != nil {
		return err
	}
	a.secret = newSecret
	return nil
}

// ChangePassword verifies oldPassword and persists a bcrypt hash of newPassword into SQLite kv.
func (a *AuthManager) ChangePassword(ctx context.Context, oldPassword, newPassword string) error {
	return a.UpdateCredentials(ctx, oldPassword, newPassword, "")
}

func (a *AuthManager) signToken(expiresAt int64) (string, error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	payload := fmt.Sprintf("%d.%s", expiresAt, hex.EncodeToString(nonce))

	a.mu.RLock()
	secret := a.secret
	a.mu.RUnlock()

	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))
	return payload + "." + sig, nil
}

func (a *AuthManager) verifyToken(token string) bool {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return false
	}
	expUnix, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || a.now().Unix() > expUnix {
		return false
	}
	payload := parts[0] + "." + parts[1]
	sigBytes, err := hex.DecodeString(parts[2])
	if err != nil {
		return false
	}

	a.mu.RLock()
	secret := a.secret
	a.mu.RUnlock()

	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(payload))
	expected := mac.Sum(nil)
	return hmac.Equal(sigBytes, expected)
}

// IsAuthenticated checks whether the HTTP request carries a valid signed session cookie.
func (a *AuthManager) IsAuthenticated(r *http.Request) bool {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie == nil {
		return false
	}
	return a.verifyToken(cookie.Value)
}

func (a *AuthManager) setSessionCookie(w http.ResponseWriter, r *http.Request) error {
	exp := a.now().Add(sessionTTL)
	tok, err := a.signToken(exp.Unix())
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    tok,
		Path:     "/",
		Expires:  exp,
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r),
	})
	return nil
}

func (a *AuthManager) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r),
	})
}

func isHTTPSRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// RequireAuth protects API routes, responding 401 {"error":"unauthorized"} when unauthenticated.
func (a *AuthManager) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.IsAuthenticated(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	authed := s.auth.IsAuthenticated(r)
	resp := map[string]any{
		"authenticated":       authed,
		"default_password":    s.auth.IsDefaultPassword(ctx),
		"default_credentials": s.auth.IsDefaultCredentials(ctx),
	}
	if authed {
		resp["username"] = s.auth.CurrentUsername(ctx)
	}
	writeJSON(w, http.StatusOK, resp)
}

func clientIPFromRequest(r *http.Request) string {
	if r == nil {
		return "unknown"
	}
	remoteHost := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(remoteHost); err == nil {
		remoteHost = h
	}
	if remoteHost == "" {
		remoteHost = "unknown"
	}
	if remoteAddr, err := netip.ParseAddr(remoteHost); err == nil {
		unmapped := remoteAddr.Unmap()
		if unmapped.IsLoopback() || unmapped.IsPrivate() {
			if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
				first, _, _ := strings.Cut(xff, ",")
				if candidate, pErr := netip.ParseAddr(strings.TrimSpace(first)); pErr == nil {
					return candidate.Unmap().String()
				}
			}
			if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
				if candidate, pErr := netip.ParseAddr(xri); pErr == nil {
					return candidate.Unmap().String()
				}
			}
		}
		return unmapped.String()
	}
	return remoteHost
}

func pruneFailureWindow(failures []time.Time, now time.Time) []time.Time {
	kept := failures[:0]
	for _, t := range failures {
		if now.Sub(t) < loginFailureWindow {
			kept = append(kept, t)
		}
	}
	return kept
}

func (a *AuthManager) checkLoginAllowed(ip string) (bool, time.Duration) {
	a.loginMu.Lock()
	defer a.loginMu.Unlock()

	if len(a.loginAttempts) == 0 {
		return true, 0
	}
	entry, ok := a.loginAttempts[ip]
	if !ok || entry == nil {
		return true, 0
	}
	now := a.now()
	if now.Before(entry.lockedUntil) {
		return false, entry.lockedUntil.Sub(now)
	}
	entry.failures = pruneFailureWindow(entry.failures, now)
	if len(entry.failures) == 0 {
		delete(a.loginAttempts, ip)
	}
	return true, 0
}

func (a *AuthManager) recordLoginFailure(ip string) bool {
	a.loginMu.Lock()
	defer a.loginMu.Unlock()

	now := a.now()
	if a.loginAttempts == nil {
		a.loginAttempts = make(map[string]*loginAttemptEntry)
	}
	entry, exists := a.loginAttempts[ip]
	if !exists {
		if len(a.loginAttempts) >= loginMaxTrackedIPs {
			var oldestKey string
			var oldestTime time.Time
			for k, v := range a.loginAttempts {
				if v == nil {
					delete(a.loginAttempts, k)
					continue
				}
				if !now.Before(v.lockedUntil) {
					v.failures = pruneFailureWindow(v.failures, now)
					if len(v.failures) == 0 {
						delete(a.loginAttempts, k)
						continue
					}
				}
				if oldestKey == "" || v.lastSeen.Before(oldestTime) {
					oldestKey = k
					oldestTime = v.lastSeen
				}
			}
			if len(a.loginAttempts) >= loginMaxTrackedIPs && oldestKey != "" {
				delete(a.loginAttempts, oldestKey)
			}
		}
		entry = &loginAttemptEntry{}
		a.loginAttempts[ip] = entry
	}
	entry.failures = pruneFailureWindow(entry.failures, now)
	entry.failures = append(entry.failures, now)
	entry.lastSeen = now
	if len(entry.failures) >= loginMaxFailures {
		entry.lockedUntil = now.Add(loginLockoutDuration)
		return true
	}
	return false
}

func (a *AuthManager) clearLoginFailures(ip string) {
	a.loginMu.Lock()
	delete(a.loginAttempts, ip)
	a.loginMu.Unlock()
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	clientIP := clientIPFromRequest(r)
	if allowed, retryAfter := s.auth.checkLoginAllowed(clientIP); !allowed {
		secs := max(1, int(math.Ceil(retryAfter.Seconds())))
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeError(w, http.StatusTooManyRequests, errTooManyLoginTries)
		return
	}

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if strings.TrimSpace(req.Username) == "" || req.Password == "" {
		writeError(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	ctx := r.Context()
	if !s.auth.VerifyCredentials(ctx, req.Username, req.Password) {
		s.auth.recordLoginFailure(clientIP)
		writeError(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	s.auth.clearLoginFailures(clientIP)
	if err := s.auth.setSessionCookie(w, r); err != nil {
		writeError(w, http.StatusInternalServerError, "创建会话失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"username": s.auth.CurrentUsername(ctx),
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
		Username    string `json:"username"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	ctx := r.Context()
	if err := s.auth.UpdateCredentials(ctx, req.OldPassword, req.NewPassword, req.Username); err != nil {
		// Return 400 rather than 401 so frontend shows inline error instead of forcing logout.
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.auth.setSessionCookie(w, r); err != nil {
		writeError(w, http.StatusInternalServerError, "刷新会话失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                  true,
		"username":            s.auth.CurrentUsername(ctx),
		"default_password":    s.auth.IsDefaultPassword(ctx),
		"default_credentials": s.auth.IsDefaultCredentials(ctx),
	})
}
