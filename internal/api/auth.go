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
	"net/http"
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
)

var errInvalidOldPassword = errors.New("当前密码错误")

// AuthManager handles username/password verification, credential updates, and HMAC-signed session cookies.
type AuthManager struct {
	db          *db.DB
	envUsername string
	envPassword string
	mu          sync.RWMutex
	secret      []byte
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

// ReloadSecret clears the cached HMAC session secret and reloads kvSessionSecret from SQLite,
// generating and persisting a new secret if missing (e.g. after database restore).
func (a *AuthManager) ReloadSecret(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.secret = nil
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

// UpdateCredentials verifies oldPassword and atomically validates and updates username and/or password in SQLite kv.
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
	if err != nil || time.Now().Unix() > expUnix {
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
	exp := time.Now().Add(sessionTTL)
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

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	ctx := r.Context()
	if strings.TrimSpace(req.Username) == "" || req.Password == "" || !s.auth.VerifyCredentials(ctx, req.Username, req.Password) {
		writeError(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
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
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                  true,
		"username":            s.auth.CurrentUsername(ctx),
		"default_password":    s.auth.IsDefaultPassword(ctx),
		"default_credentials": s.auth.IsDefaultCredentials(ctx),
	})
}
