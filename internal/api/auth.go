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

	loginMaxFailures        = 5
	loginAccountMaxFailures = 15
	loginGlobalMaxFailures  = 50
	loginFailureWindow      = 5 * time.Minute
	loginLockoutDuration    = 1 * time.Minute
	loginMaxTrackedIPs      = 1024
	maxRevokedTokens        = 4096
	errTooManyLoginTries    = "登录尝试过于频繁，请稍后再试"
)

var errInvalidOldPassword = errors.New("当前密码错误")

type loginAttemptEntry struct {
	failures    []time.Time
	lockedUntil time.Time
	lastSeen    time.Time
}

// AuthManager handles username/password verification, credential updates, login rate limiting, and HMAC-signed session cookies.
type AuthManager struct {
	db              *db.DB
	envUsername     string
	envPassword     string
	mu              sync.RWMutex
	secret          []byte
	nowFn           func() time.Time
	loginMu         sync.Mutex
	loginAttempts   map[string]*loginAttemptEntry
	accountAttempts map[string]*loginAttemptEntry
	globalAttempts  loginAttemptEntry
	revokedMu       sync.Mutex
	revokedTokens   map[string]int64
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
		if trimmedPwd == "" || utf8.RuneCountInString(newPassword) < 8 {
			return errors.New("新密码长度至少 8 位")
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

func (a *AuthManager) parseAndVerifyToken(token string) (int64, bool) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return 0, false
	}
	expUnix, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || a.now().Unix() > expUnix {
		return 0, false
	}
	payload := parts[0] + "." + parts[1]
	sigBytes, err := hex.DecodeString(parts[2])
	if err != nil {
		return 0, false
	}

	a.mu.RLock()
	secret := a.secret
	a.mu.RUnlock()

	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(payload))
	expected := mac.Sum(nil)
	if !hmac.Equal(sigBytes, expected) {
		return 0, false
	}
	return expUnix, true
}

func tokenRevocationKey(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}

func (a *AuthManager) pruneRevokedLocked(nowUnix int64) {
	for k, exp := range a.revokedTokens {
		if exp < nowUnix {
			delete(a.revokedTokens, k)
		}
	}
}

func (a *AuthManager) revokeToken(token string) {
	expUnix, ok := a.parseAndVerifyToken(token)
	if !ok {
		return
	}
	key := tokenRevocationKey(token)
	nowUnix := a.now().Unix()

	a.revokedMu.Lock()
	defer a.revokedMu.Unlock()
	if a.revokedTokens == nil {
		a.revokedTokens = make(map[string]int64)
	}
	a.pruneRevokedLocked(nowUnix)
	if len(a.revokedTokens) >= maxRevokedTokens {
		var oldestKey string
		var oldestExp int64
		for k, exp := range a.revokedTokens {
			if oldestKey == "" || exp < oldestExp {
				oldestKey = k
				oldestExp = exp
			}
		}
		if oldestKey != "" {
			delete(a.revokedTokens, oldestKey)
		}
	}
	a.revokedTokens[key] = expUnix
}

func (a *AuthManager) isTokenRevoked(token string) bool {
	key := tokenRevocationKey(token)
	nowUnix := a.now().Unix()

	a.revokedMu.Lock()
	defer a.revokedMu.Unlock()
	if len(a.revokedTokens) == 0 {
		return false
	}
	a.pruneRevokedLocked(nowUnix)
	exp, exists := a.revokedTokens[key]
	return exists && exp >= nowUnix
}

func (a *AuthManager) verifyToken(token string) bool {
	if _, ok := a.parseAndVerifyToken(token); !ok {
		return false
	}
	return !a.isTokenRevoked(token)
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

func parseTrustedProxyCIDRs() []netip.Prefix {
	raw := strings.TrimSpace(os.Getenv("KURAKEEP_TRUSTED_PROXIES"))
	if raw == "" {
		return nil
	}
	var out []netip.Prefix
	for _, part := range strings.Split(raw, ",") {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		if p, err := netip.ParsePrefix(item); err == nil {
			if p.Addr().Is4In6() {
				unmapped := p.Addr().Unmap()
				bits := p.Bits() - 96
				if bits >= 0 && bits <= 32 {
					p = netip.PrefixFrom(unmapped, bits)
				}
			}
			out = append(out, p)
			continue
		}
		if addr, err := netip.ParseAddr(item); err == nil {
			unmapped := addr.Unmap()
			out = append(out, netip.PrefixFrom(unmapped, unmapped.BitLen()))
		}
	}
	return out
}

func isTrustedProxyAddr(addr netip.Addr, trusted []netip.Prefix) bool {
	if !addr.IsValid() || len(trusted) == 0 {
		return false
	}
	unmapped := addr.Unmap()
	for _, p := range trusted {
		if p.Contains(unmapped) {
			return true
		}
	}
	return false
}

func remoteAddrFromRequest(r *http.Request) (netip.Addr, string) {
	if r == nil {
		return netip.Addr{}, "unknown"
	}
	remoteHost := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(remoteHost); err == nil {
		remoteHost = strings.TrimSpace(h)
	}
	if remoteHost == "" {
		return netip.Addr{}, "unknown"
	}
	if addr, err := netip.ParseAddr(remoteHost); err == nil {
		unmapped := addr.Unmap()
		return unmapped, unmapped.String()
	}
	return netip.Addr{}, remoteHost
}

func isHTTPSRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	remoteIP, _ := remoteAddrFromRequest(r)
	if isTrustedProxyAddr(remoteIP, parseTrustedProxyCIDRs()) {
		return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
	}
	return false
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
	if !s.auth.IsAuthenticated(r) {
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": false,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":       true,
		"username":            s.auth.CurrentUsername(ctx),
		"default_password":    s.auth.IsDefaultPassword(ctx),
		"default_credentials": s.auth.IsDefaultCredentials(ctx),
	})
}

func clientIPFromRequest(r *http.Request) string {
	remoteIP, fallback := remoteAddrFromRequest(r)
	if !remoteIP.IsValid() {
		return fallback
	}
	trusted := parseTrustedProxyCIDRs()
	if !isTrustedProxyAddr(remoteIP, trusted) {
		return remoteIP.String()
	}

	// Walk X-Forwarded-For right-to-left, stripping trusted proxy hops until the first untrusted client IP.
	if xffValues := r.Header.Values("X-Forwarded-For"); len(xffValues) > 0 {
		var hops []string
		for _, hdr := range xffValues {
			for _, part := range strings.Split(hdr, ",") {
				if p := strings.TrimSpace(part); p != "" {
					hops = append(hops, p)
				}
			}
		}
		var lastTrusted netip.Addr
		for i := len(hops) - 1; i >= 0; i-- {
			cand, err := netip.ParseAddr(hops[i])
			if err != nil {
				break
			}
			unmapped := cand.Unmap()
			if !isTrustedProxyAddr(unmapped, trusted) {
				return unmapped.String()
			}
			lastTrusted = unmapped
		}
		if lastTrusted.IsValid() {
			return lastTrusted.String()
		}
	}

	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		if cand, err := netip.ParseAddr(xri); err == nil {
			return cand.Unmap().String()
		}
	}
	return remoteIP.String()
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

func checkAttemptEntryAllowed(attempts map[string]*loginAttemptEntry, key string, now time.Time) (bool, time.Duration) {
	if len(attempts) == 0 || key == "" {
		return true, 0
	}
	entry, ok := attempts[key]
	if !ok || entry == nil {
		return true, 0
	}
	if now.Before(entry.lockedUntil) {
		return false, entry.lockedUntil.Sub(now)
	}
	entry.failures = pruneFailureWindow(entry.failures, now)
	if len(entry.failures) == 0 {
		delete(attempts, key)
	}
	return true, 0
}

func recordAttemptEntryFailure(attempts map[string]*loginAttemptEntry, key string, maxFailures int, now time.Time) bool {
	entry, exists := attempts[key]
	if !exists {
		if len(attempts) >= loginMaxTrackedIPs {
			var oldestKey string
			var oldestTime time.Time
			for k, v := range attempts {
				if v == nil {
					delete(attempts, k)
					continue
				}
				if !now.Before(v.lockedUntil) {
					v.failures = pruneFailureWindow(v.failures, now)
					if len(v.failures) == 0 {
						delete(attempts, k)
						continue
					}
				}
				if oldestKey == "" || v.lastSeen.Before(oldestTime) {
					oldestKey = k
					oldestTime = v.lastSeen
				}
			}
			if len(attempts) >= loginMaxTrackedIPs && oldestKey != "" {
				delete(attempts, oldestKey)
			}
		}
		entry = &loginAttemptEntry{}
		attempts[key] = entry
	}
	entry.failures = pruneFailureWindow(entry.failures, now)
	entry.failures = append(entry.failures, now)
	entry.lastSeen = now
	if len(entry.failures) >= maxFailures {
		entry.lockedUntil = now.Add(loginLockoutDuration)
		return true
	}
	return false
}

func (a *AuthManager) checkLoginAllowed(ip string) (bool, time.Duration) {
	return a.checkLoginAllowedFor(ip, "")
}

func (a *AuthManager) checkLoginAllowedFor(ip, username string) (bool, time.Duration) {
	a.loginMu.Lock()
	defer a.loginMu.Unlock()

	now := a.now()
	if now.Before(a.globalAttempts.lockedUntil) {
		return false, a.globalAttempts.lockedUntil.Sub(now)
	}
	a.globalAttempts.failures = pruneFailureWindow(a.globalAttempts.failures, now)

	if ok, rem := checkAttemptEntryAllowed(a.loginAttempts, ip, now); !ok {
		return false, rem
	}
	acctKey := strings.ToLower(strings.TrimSpace(username))
	if acctKey != "" {
		if ok, rem := checkAttemptEntryAllowed(a.accountAttempts, acctKey, now); !ok {
			return false, rem
		}
	}
	return true, 0
}

func (a *AuthManager) recordLoginFailure(ip string) bool {
	return a.recordLoginFailureFor(ip, "")
}

func (a *AuthManager) recordLoginFailureFor(ip, username string) bool {
	a.loginMu.Lock()
	defer a.loginMu.Unlock()

	now := a.now()
	if a.loginAttempts == nil {
		a.loginAttempts = make(map[string]*loginAttemptEntry)
	}
	if a.accountAttempts == nil {
		a.accountAttempts = make(map[string]*loginAttemptEntry)
	}

	locked := recordAttemptEntryFailure(a.loginAttempts, ip, loginMaxFailures, now)
	if acctKey := strings.ToLower(strings.TrimSpace(username)); acctKey != "" {
		if recordAttemptEntryFailure(a.accountAttempts, acctKey, loginAccountMaxFailures, now) {
			locked = true
		}
	}
	a.globalAttempts.failures = pruneFailureWindow(a.globalAttempts.failures, now)
	a.globalAttempts.failures = append(a.globalAttempts.failures, now)
	a.globalAttempts.lastSeen = now
	if len(a.globalAttempts.failures) >= loginGlobalMaxFailures {
		a.globalAttempts.lockedUntil = now.Add(loginLockoutDuration)
		locked = true
	}
	return locked
}

func (a *AuthManager) clearLoginFailures(ip string) {
	a.clearLoginFailuresFor(ip, "")
}

func (a *AuthManager) clearLoginFailuresFor(ip, username string) {
	a.loginMu.Lock()
	delete(a.loginAttempts, ip)
	if acctKey := strings.ToLower(strings.TrimSpace(username)); acctKey != "" {
		delete(a.accountAttempts, acctKey)
	}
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
	if allowed, retryAfter := s.auth.checkLoginAllowedFor(clientIP, req.Username); !allowed {
		secs := max(1, int(math.Ceil(retryAfter.Seconds())))
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeError(w, http.StatusTooManyRequests, errTooManyLoginTries)
		return
	}
	if strings.TrimSpace(req.Username) == "" || req.Password == "" {
		writeError(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	ctx := r.Context()
	if !s.auth.VerifyCredentials(ctx, req.Username, req.Password) {
		s.auth.recordLoginFailureFor(clientIP, req.Username)
		writeError(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	s.auth.clearLoginFailuresFor(clientIP, req.Username)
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
	if cookie, err := r.Cookie(sessionCookieName); err == nil && cookie != nil {
		s.auth.revokeToken(cookie.Value)
	}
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
