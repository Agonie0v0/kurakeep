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

	"github.com/Agonie0v0/kurakeep/internal/db"
	"golang.org/x/crypto/bcrypt"
)

const (
	sessionCookieName = "kurakeep_session"
	kvPasswordHash    = "admin_password_hash"
	kvSessionSecret   = "session_secret"
	sessionTTL        = 7 * 24 * time.Hour
)

var errInvalidOldPassword = errors.New("当前密码错误")

// AuthManager handles password verification, password updates, and HMAC-signed session cookies.
type AuthManager struct {
	db          *db.DB
	envPassword string
	mu          sync.RWMutex
	secret      []byte
}

// NewAuthManager initializes password fallback and loads or generates the persistent HMAC session secret.
func NewAuthManager(database *db.DB, initialPassword string) (*AuthManager, error) {
	pwd := strings.TrimSpace(initialPassword)
	if pwd == "" {
		pwd = strings.TrimSpace(os.Getenv("KURAKEEP_PASSWORD"))
	}
	if pwd == "" {
		pwd = strings.TrimSpace(os.Getenv("RINSE_PASSWORD"))
	}
	if pwd == "" {
		pwd = strings.TrimSpace(os.Getenv("WEB_PASSWORD"))
	}
	if pwd == "" {
		pwd = "kurakeep"
	}

	am := &AuthManager{
		db:          database,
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

// IsDefaultPassword reports whether login still relies on the default "kurakeep" password.
func (a *AuthManager) IsDefaultPassword(ctx context.Context) bool {
	if raw, ok, err := a.db.GetKV(ctx, kvPasswordHash); err == nil && ok && strings.TrimSpace(raw) != "" {
		return false
	}
	return a.envPassword == "kurakeep"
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

// ChangePassword verifies oldPassword and persists a bcrypt hash of newPassword into SQLite kv.
func (a *AuthManager) ChangePassword(ctx context.Context, oldPassword, newPassword string) error {
	if !a.VerifyPassword(ctx, oldPassword) {
		return errInvalidOldPassword
	}
	if strings.TrimSpace(newPassword) == "" || len(newPassword) < 4 {
		return errors.New("新密码长度至少 4 位")
	}
	hashed, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	return a.db.SetKV(ctx, kvPasswordHash, string(hashed))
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
	writeJSON(w, http.StatusOK, map[string]bool{
		"authenticated":    s.auth.IsAuthenticated(r),
		"default_password": s.auth.IsDefaultPassword(r.Context()),
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if !s.auth.VerifyPassword(r.Context(), req.Password) {
		writeError(w, http.StatusUnauthorized, "管理密码错误")
		return
	}
	if err := s.auth.setSessionCookie(w, r); err != nil {
		writeError(w, http.StatusInternalServerError, "创建会话失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if err := s.auth.ChangePassword(r.Context(), req.OldPassword, req.NewPassword); err != nil {
		// Return 400 rather than 401 so frontend shows inline error instead of forcing logout.
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
