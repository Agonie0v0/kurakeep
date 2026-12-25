package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

type apiMockScraperProvider struct {
	name    string
	imgBase string
	hits    atomic.Int32
}

func (p *apiMockScraperProvider) Name() string { return p.name }

func (p *apiMockScraperProvider) MatchURL(raw string) (string, bool) {
	if strings.Contains(raw, "ssis001") {
		return "ssis001", true
	}
	return "", false
}

func (p *apiMockScraperProvider) Search(_ context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
	p.hits.Add(1)
	if strings.EqualFold(strings.TrimSpace(q.Number), "SSIS-001") {
		return []metadata.SearchCandidate{{
			ID:       "ssis001",
			Number:   "SSIS-001",
			Title:    "Test Movie",
			Provider: p.name,
			Score:    9.5,
			ThumbURL: p.imgBase + "/v1/images/thumb/FANZA/ssis001",
			CoverURL: p.imgBase + "/v1/images/cover/FANZA/ssis001",
		}}, nil
	}
	return nil, nil
}

func (p *apiMockScraperProvider) GetMovie(_ context.Context, id string) (*metadata.Movie, error) {
	p.hits.Add(1)
	if id == "ssis001" {
		return &metadata.Movie{
			ID:        "ssis001",
			Number:    "SSIS-001",
			Title:     "Test Movie",
			Provider:  p.name,
			Actors:    []string{"三上悠亚"},
			ThumbURL:  p.imgBase + "/v1/images/thumb/FANZA/ssis001",
			CoverURL:  p.imgBase + "/v1/images/cover/FANZA/ssis001",
			PosterURL: p.imgBase + "/v1/images/poster/FANZA/ssis001",
		}, nil
	}
	return nil, metadata.ErrNotFound
}

// --- Minimal mock storage for API tests ---

type apiMockNode struct {
	id       string
	parentID string
	name     string
	isDir    bool
	size     int64
	mtime    int64
}

type apiMockStorage struct {
	mu    sync.Mutex
	nodes map[string]*apiMockNode
	seq   int
}

func newAPIMockStorage() *apiMockStorage {
	m := &apiMockStorage{nodes: make(map[string]*apiMockNode)}
	m.nodes["/"] = &apiMockNode{id: "/", name: "/", isDir: true}
	return m
}

func (m *apiMockStorage) ensurePath(p string) string {
	cur := "/"
	for _, seg := range strings.Split(strings.Trim(p, "/"), "/") {
		if seg == "" {
			continue
		}
		cur = m.addDir(cur, seg, 0)
	}
	return cur
}

func (m *apiMockStorage) addDir(parentID, name string, mtime int64) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := joinPath(parentID, name)
	if _, ok := m.nodes[id]; ok {
		return id
	}
	m.nodes[id] = &apiMockNode{id: id, parentID: parentID, name: name, isDir: true, mtime: mtime}
	return id
}

func (m *apiMockStorage) addFile(parentID, name string, size, mtime int64) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := joinPath(parentID, name)
	m.nodes[id] = &apiMockNode{id: id, parentID: parentID, name: name, isDir: false, size: size, mtime: mtime}
	return id
}

func joinPath(parent, name string) string {
	if parent == "/" {
		return "/" + name
	}
	return strings.TrimRight(parent, "/") + "/" + name
}

func (m *apiMockStorage) BackendName() string                  { return config.BackendCD2 }
func (m *apiMockStorage) TestConnection(context.Context) error { return nil }
func (m *apiMockStorage) ResolveDir(_ context.Context, ref string) (string, error) {
	if strings.TrimSpace(ref) == "" {
		return "/", nil
	}
	if !strings.HasPrefix(ref, "/") {
		ref = "/" + ref
	}
	return path.Clean(ref), nil
}
func (m *apiMockStorage) ListDir(_ context.Context, dirID string) ([]storage.Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []storage.Entry
	for _, n := range m.nodes {
		if n.parentID == dirID {
			out = append(out, storage.Entry{ID: n.id, Name: n.name, IsDir: n.isDir, Size: n.size, Mtime: n.mtime})
		}
	}
	slices.SortFunc(out, func(a, b storage.Entry) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}
func (m *apiMockStorage) Mkdir(ctx context.Context, parentID, name string, pacer *storage.Pacer) (string, error) {
	if err := pacer.Act(ctx, "mkdir:"+name); err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	id := joinPath(parentID, name)
	if _, ok := m.nodes[id]; ok {
		return id, nil
	}
	if pacer != nil && pacer.DryRun {
		return id, nil
	}
	m.nodes[id] = &apiMockNode{id: id, parentID: parentID, name: name, isDir: true}
	return id, nil
}
func (m *apiMockStorage) Rename(ctx context.Context, id, newName string, pacer *storage.Pacer) error {
	if err := pacer.Act(ctx, "rename:"+newName); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.nodes[id]
	if !ok {
		return &storage.StopRunError{Message: "missing " + id}
	}
	newID := joinPath(n.parentID, newName)
	delete(m.nodes, id)
	n.id = newID
	n.name = newName
	m.nodes[newID] = n
	return nil
}
func (m *apiMockStorage) Move(ctx context.Context, id, targetDirID string, pacer *storage.Pacer) error {
	if err := pacer.Act(ctx, "move:"+id); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.nodes[id]
	if !ok {
		return &storage.StopRunError{Message: "missing " + id}
	}
	newID := joinPath(targetDirID, n.name)
	delete(m.nodes, id)
	n.id = newID
	n.parentID = targetDirID
	m.nodes[newID] = n
	return nil
}
func (m *apiMockStorage) Delete(ctx context.Context, ids []string, pacer *storage.Pacer, what string) error {
	if err := pacer.Act(ctx, "delete:"+what); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range ids {
		for k, n := range m.nodes {
			if n.parentID == id {
				delete(m.nodes, k)
			}
		}
		delete(m.nodes, id)
	}
	return nil
}

// --- Test Harness ---

type testEnv struct {
	db     *db.DB
	ms     *apiMockStorage
	imgSrv *httptest.Server
	prov   *apiMockScraperProvider
	srv    *Server
	httpTS *httptest.Server
	client *http.Client
}

func setupTestEnv(t *testing.T, initialPassword string) *testEnv {
	t.Helper()
	return setupTestEnvWithOptions(t, WithInitialPassword(initialPassword))
}

func setupTestEnvWithOptions(t *testing.T, opts ...ServerOption) *testEnv {
	t.Helper()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatalf("db.Open error = %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ms := newAPIMockStorage()
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/v1/images/"):
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xD9})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(imgSrv.Close)

	prov := &apiMockScraperProvider{name: "FANZA", imgBase: imgSrv.URL}
	now := time.Unix(1700000000, 0)
	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		engine.WithScraperFactory(func(cfg config.AppConfig) (*scraper.Engine, error) {
			se, err := scraper.New(scraper.Config{
				TimeoutSec:             5,
				ProviderPriority:       []string{"FANZA"},
				AllowPrivateImageHosts: true,
			})
			if err != nil {
				return nil, err
			}
			se.Register(prov)
			return se, nil
		}),
		engine.WithSubtitleRegistry(subtitle.NewRegistry()),
		engine.WithNowFunc(func() time.Time { return now }),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, opts...)
	if err != nil {
		t.Fatalf("NewServer error = %v", err)
	}
	t.Cleanup(srv.Close)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	return &testEnv{
		db:     database,
		ms:     ms,
		imgSrv: imgSrv,
		prov:   prov,
		srv:    srv,
		httpTS: ts,
		client: &http.Client{Jar: jar, Timeout: 5 * time.Second},
	}
}

func (e *testEnv) doJSON(t *testing.T, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.httpTS.URL+path, rdr)
	if err != nil {
		t.Fatalf("NewRequest error = %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		req.Header.Set("X-Requested-With", "KuraKeep")
	}
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s error = %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, raw
}

func (e *testEnv) login(t *testing.T, password string) {
	t.Helper()
	e.loginWith(t, "admin", password)
}

func (e *testEnv) loginWith(t *testing.T, username, password string) {
	t.Helper()
	resp, raw := e.doJSON(t, http.MethodPost, "/api/auth/login", map[string]string{
		"username": username,
		"password": password,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login(%q, %q) status = %d, body=%s", username, password, resp.StatusCode, raw)
	}
}

func decodeAuthMap(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal auth response %s: %v", raw, err)
	}
	return m
}

// --- Tests ---

func TestAuthMiddlewareLoginLogoutAndPasswordChange(t *testing.T) {
	t.Setenv("KURAKEEP_USERNAME", "")
	t.Setenv("RINSE_USERNAME", "")
	t.Setenv("WEB_USERNAME", "")
	t.Setenv("KURAKEEP_PASSWORD", "")
	t.Setenv("RINSE_PASSWORD", "")
	t.Setenv("WEB_PASSWORD", "")
	env := setupTestEnv(t, "") // defaults to "admin" / "kurakeep"

	// 1. Protected endpoints reject unauthenticated requests with 401 {"error":"unauthorized"}
	for _, ep := range []string{"/api/status", "/api/dashboard", "/api/config", "/api/review", "/api/history"} {
		resp, raw := env.doJSON(t, http.MethodGet, ep, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("GET %s unauth status = %d, want 401", ep, resp.StatusCode)
		}
		var errBody map[string]string
		_ = json.Unmarshal(raw, &errBody)
		if errBody["error"] != "unauthorized" {
			t.Fatalf("GET %s unauth body = %s, want error=unauthorized", ep, raw)
		}
	}

	// 2. /api/auth/me works unauthenticated, returning only {"authenticated": false} without leaking credential hints
	resp, raw := env.doJSON(t, http.MethodGet, "/api/auth/me", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("auth/me status = %d", resp.StatusCode)
	}
	me := decodeAuthMap(t, raw)
	if me["authenticated"] != false || len(me) != 1 {
		t.Fatalf("unexpected initial auth/me (must only return authenticated=false): %s", raw)
	}
	for _, forbiddenKey := range []string{"username", "default_password", "default_credentials"} {
		if _, leaked := me[forbiddenKey]; leaked {
			t.Fatalf("unauthenticated /api/auth/me leaked %q: %s", forbiddenKey, raw)
		}
	}

	// 3. Missing username, wrong username, or wrong password returns 401
	for _, payload := range []map[string]string{
		{"password": "kurakeep"},
		{"username": "   ", "password": "kurakeep"},
		{"username": "wronguser", "password": "kurakeep"},
		{"username": "admin", "password": "wrong"},
		{"username": "admin", "password": ""},
	} {
		resp, raw := env.doJSON(t, http.MethodPost, "/api/auth/login", payload)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("invalid login %v status = %d, want 401 body=%s", payload, resp.StatusCode, raw)
		}
	}

	// 4. Case-insensitive + trimmed username login sets HttpOnly kurakeep_session cookie and returns username
	resp, raw = env.doJSON(t, http.MethodPost, "/api/auth/login", map[string]string{
		"username": "  ADMIN ",
		"password": "kurakeep",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("case-insensitive login status = %d, body=%s", resp.StatusCode, raw)
	}
	loginBody := decodeAuthMap(t, raw)
	if loginBody["ok"] != true || loginBody["username"] != "admin" {
		t.Fatalf("unexpected login body: %s", raw)
	}

	resp, raw = env.doJSON(t, http.MethodGet, "/api/auth/me", nil)
	me = decodeAuthMap(t, raw)
	if me["authenticated"] != true || me["default_password"] != true || me["default_credentials"] != true || me["username"] != "admin" {
		t.Fatalf("expected authenticated default_credentials=true with username=admin, got %s", raw)
	}

	// 5. Wrong old_password returns 400 (NOT 401)
	resp, _ = env.doJSON(t, http.MethodPost, "/api/auth/password", map[string]string{
		"old_password": "bad",
		"new_password": "newpass123",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("wrong old password status = %d, want 400", resp.StatusCode)
	}

	// 6. Valid password change updates DB hash & clears default_password and default_credentials flags
	resp, raw = env.doJSON(t, http.MethodPost, "/api/auth/password", map[string]string{
		"old_password": "kurakeep",
		"new_password": "newpass123",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("change password status = %d, body=%s", resp.StatusCode, raw)
	}
	pwdBody := decodeAuthMap(t, raw)
	if pwdBody["ok"] != true || pwdBody["username"] != "admin" || pwdBody["default_password"] != false || pwdBody["default_credentials"] != false {
		t.Fatalf("unexpected password change body: %s", raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/auth/me", nil)
	me = decodeAuthMap(t, raw)
	if me["authenticated"] != true || me["default_password"] != false || me["default_credentials"] != false || me["username"] != "admin" {
		t.Fatalf("expected default_password=false, default_credentials=false after change, got %s", raw)
	}

	// 7. Logout clears session cookie & hides username again on /api/auth/me
	resp, _ = env.doJSON(t, http.MethodPost, "/api/auth/logout", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logout status = %d", resp.StatusCode)
	}
	resp, _ = env.doJSON(t, http.MethodGet, "/api/status", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status after logout = %d, want 401", resp.StatusCode)
	}
	_, raw = env.doJSON(t, http.MethodGet, "/api/auth/me", nil)
	me = decodeAuthMap(t, raw)
	if me["authenticated"] != false {
		t.Fatalf("expected authenticated=false after logout, got %s", raw)
	}
	if _, leaked := me["username"]; leaked {
		t.Fatalf("unauthenticated /api/auth/me leaked username after logout: %s", raw)
	}

	// 8. Old password fails, new password succeeds
	resp, _ = env.doJSON(t, http.MethodPost, "/api/auth/login", map[string]string{"username": "admin", "password": "kurakeep"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old password should fail after change, got %d", resp.StatusCode)
	}
	env.login(t, "newpass123")
}

func TestWebPasswordFallbackEnv(t *testing.T) {
	t.Setenv("KURAKEEP_USERNAME", "")
	t.Setenv("RINSE_USERNAME", "")
	t.Setenv("WEB_USERNAME", "")
	t.Setenv("KURAKEEP_PASSWORD", "")
	t.Setenv("RINSE_PASSWORD", "")
	t.Setenv("WEB_PASSWORD", "v1secret")

	env := setupTestEnv(t, "")
	resp, _ := env.doJSON(t, http.MethodPost, "/api/auth/login", map[string]string{"username": "admin", "password": "kurakeep"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("default kurakeep should fail when WEB_PASSWORD is set")
	}
	env.login(t, "v1secret")
}

func TestRinsePasswordFallbackEnv(t *testing.T) {
	t.Setenv("KURAKEEP_USERNAME", "")
	t.Setenv("RINSE_USERNAME", "")
	t.Setenv("WEB_USERNAME", "")
	t.Setenv("KURAKEEP_PASSWORD", "")
	t.Setenv("RINSE_PASSWORD", "rinsesecret")
	t.Setenv("WEB_PASSWORD", "v1secret")

	env := setupTestEnv(t, "")
	resp, _ := env.doJSON(t, http.MethodPost, "/api/auth/login", map[string]string{"username": "admin", "password": "kurakeep"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("default kurakeep should fail when RINSE_PASSWORD is set")
	}
	env.login(t, "rinsesecret")
}

func TestAuthUsernameUpdateFlowsAndValidation(t *testing.T) {
	t.Setenv("KURAKEEP_USERNAME", "")
	t.Setenv("RINSE_USERNAME", "")
	t.Setenv("WEB_USERNAME", "")
	t.Setenv("KURAKEEP_PASSWORD", "")
	t.Setenv("RINSE_PASSWORD", "")
	t.Setenv("WEB_PASSWORD", "")
	env := setupTestEnv(t, "")

	env.loginWith(t, "admin", "kurakeep")

	// 1. Update username-only (keep default password) -> default_credentials becomes false, default_password remains true
	resp, raw := env.doJSON(t, http.MethodPost, "/api/auth/password", map[string]string{
		"old_password": "kurakeep",
		"username":     "  kurator ",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("username-only update status = %d, body=%s", resp.StatusCode, raw)
	}
	upd := decodeAuthMap(t, raw)
	if upd["ok"] != true || upd["username"] != "kurator" || upd["default_password"] != true || upd["default_credentials"] != false {
		t.Fatalf("unexpected username-only update response: %s", raw)
	}

	// Logout and verify /api/auth/me returns only {"authenticated": false} and old cookie is revoked
	_, _ = env.doJSON(t, http.MethodPost, "/api/auth/logout", nil)
	_, raw = env.doJSON(t, http.MethodGet, "/api/auth/me", nil)
	me := decodeAuthMap(t, raw)
	if me["authenticated"] != false || len(me) != 1 {
		t.Fatalf("unexpected unauth auth/me after username update: %s", raw)
	}
	if _, leaked := me["username"]; leaked || strings.Contains(string(raw), "kurator") {
		t.Fatalf("unauthenticated /api/auth/me leaked custom username: %s", raw)
	}

	// Old username "admin" fails; new username works case-insensitively
	resp, _ = env.doJSON(t, http.MethodPost, "/api/auth/login", map[string]string{"username": "admin", "password": "kurakeep"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old username should fail after update, got %d", resp.StatusCode)
	}
	env.loginWith(t, "KURATOR", "kurakeep")
	_, raw = env.doJSON(t, http.MethodGet, "/api/auth/me", nil)
	me = decodeAuthMap(t, raw)
	if me["username"] != "kurator" || me["default_password"] != true || me["default_credentials"] != false {
		t.Fatalf("unexpected authenticated auth/me after username update: %s", raw)
	}

	// 2. Validation failures return 400 and leave credentials untouched
	badUpdates := []map[string]string{
		{"old_password": "kurakeep"},
		{"old_password": "kurakeep", "username": "  ", "new_password": "  "},
		{"old_password": "kurakeep", "username": "a"},
		{"old_password": "kurakeep", "username": strings.Repeat("x", 33)},
		{"old_password": "kurakeep", "username": "bad user"},
		{"old_password": "kurakeep", "username": "bad\tuser"},
		{"old_password": "kurakeep", "username": "bad\nuser"},
		{"old_password": "kurakeep", "username": "   ", "new_password": "validpass1"},
		{"old_password": "kurakeep", "username": "validname", "new_password": "123"},
		{"old_password": "kurakeep", "username": "validname", "new_password": "1234567"},
		{"old_password": "wrongpwd", "username": "validname", "new_password": "validpass1"},
	}
	for _, tc := range badUpdates {
		resp, raw = env.doJSON(t, http.MethodPost, "/api/auth/password", tc)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("bad update %v status = %d, want 400 body=%s", tc, resp.StatusCode, raw)
		}
	}
	if got := env.srv.auth.CurrentUsername(context.Background()); got != "kurator" {
		t.Fatalf("failed validation mutated username to %q", got)
	}

	// 3. Update both username and password together
	resp, raw = env.doJSON(t, http.MethodPost, "/api/auth/password", map[string]string{
		"old_password": "kurakeep",
		"username":     "Master01",
		"new_password": "strongpass",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update both status = %d, body=%s", resp.StatusCode, raw)
	}
	both := decodeAuthMap(t, raw)
	if both["ok"] != true || both["username"] != "Master01" || both["default_password"] != false || both["default_credentials"] != false {
		t.Fatalf("unexpected update both body: %s", raw)
	}

	_, _ = env.doJSON(t, http.MethodPost, "/api/auth/logout", nil)
	resp, _ = env.doJSON(t, http.MethodPost, "/api/auth/login", map[string]string{"username": "kurator", "password": "strongpass"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("previous username should fail after change, got %d", resp.StatusCode)
	}
	env.loginWith(t, "master01", "strongpass")
	_, raw = env.doJSON(t, http.MethodGet, "/api/auth/me", nil)
	me = decodeAuthMap(t, raw)
	if me["username"] != "Master01" || me["default_password"] != false || me["default_credentials"] != false {
		t.Fatalf("unexpected auth/me after both updates: %s", raw)
	}
}

func TestUsernameEnvFallbacksAndUpgradeCompatibility(t *testing.T) {
	// 1. Env precedence: KURAKEEP_USERNAME > RINSE_USERNAME > WEB_USERNAME > "admin"
	t.Setenv("KURAKEEP_PASSWORD", "")
	t.Setenv("RINSE_PASSWORD", "")
	t.Setenv("WEB_PASSWORD", "")

	t.Setenv("KURAKEEP_USERNAME", "")
	t.Setenv("RINSE_USERNAME", "")
	t.Setenv("WEB_USERNAME", "webuser")
	envWeb := setupTestEnvWithOptions(t, WithInitialPassword("secret"))
	envWeb.loginWith(t, "WEBUSER", "secret")

	t.Setenv("RINSE_USERNAME", "rinseuser")
	envRinse := setupTestEnvWithOptions(t, WithInitialPassword("secret"))
	envRinse.loginWith(t, "rinseuser", "secret")

	t.Setenv("KURAKEEP_USERNAME", "kurauser")
	envKura := setupTestEnvWithOptions(t, WithInitialPassword("secret"))
	envKura.loginWith(t, "kurauser", "secret")

	// WithInitialUsername overrides env fallback
	envOpt := setupTestEnvWithOptions(t, WithInitialUsername("optuser"), WithInitialPassword("secret"))
	envOpt.loginWith(t, "optuser", "secret")

	// 2. Upgrade compatibility: legacy DB with admin_password_hash only (no admin_username key)
	t.Setenv("KURAKEEP_USERNAME", "")
	t.Setenv("RINSE_USERNAME", "")
	t.Setenv("WEB_USERNAME", "")
	legacyEnv := setupTestEnv(t, "")
	if err := legacyEnv.srv.auth.ChangePassword(context.Background(), "kurakeep", "legacyPass99"); err != nil {
		t.Fatalf("legacy ChangePassword error = %v", err)
	}
	if _, ok, _ := legacyEnv.db.GetKV(context.Background(), kvUsername); ok {
		t.Fatalf("ChangePassword should not create admin_username key")
	}
	if got := legacyEnv.srv.auth.CurrentUsername(context.Background()); got != "admin" {
		t.Fatalf("legacy CurrentUsername = %q, want admin", got)
	}
	if !legacyEnv.srv.auth.IsDefaultUsername(context.Background()) || legacyEnv.srv.auth.IsDefaultPassword(context.Background()) || legacyEnv.srv.auth.IsDefaultCredentials(context.Background()) {
		t.Fatalf("unexpected legacy flags: defUser=%v defPwd=%v defCred=%v",
			legacyEnv.srv.auth.IsDefaultUsername(context.Background()),
			legacyEnv.srv.auth.IsDefaultPassword(context.Background()),
			legacyEnv.srv.auth.IsDefaultCredentials(context.Background()))
	}
	legacyEnv.loginWith(t, "admin", "legacyPass99")
}

func TestAuthManagerUnit(t *testing.T) {
	t.Setenv("KURAKEEP_USERNAME", "")
	t.Setenv("RINSE_USERNAME", "")
	t.Setenv("WEB_USERNAME", "")
	t.Setenv("KURAKEEP_PASSWORD", "")
	t.Setenv("RINSE_PASSWORD", "")
	t.Setenv("WEB_PASSWORD", "")

	// ValidateUsername edge cases
	validCases := map[string]string{
		"ab":                    "ab",
		"  alice  ":             "alice",
		"管理员":                   "管理员",
		strings.Repeat("a", 32): strings.Repeat("a", 32),
		strings.Repeat("汉", 32): strings.Repeat("汉", 32),
	}
	for raw, want := range validCases {
		got, err := ValidateUsername(raw)
		if err != nil || got != want {
			t.Fatalf("ValidateUsername(%q) = (%q, %v), want (%q, nil)", raw, got, err, want)
		}
	}
	for _, bad := range []string{"", "   ", "a", strings.Repeat("a", 33), "a b", "a\tb", "a\nb", "a\x00b"} {
		if got, err := ValidateUsername(bad); err == nil {
			t.Fatalf("ValidateUsername(%q) succeeded with %q, want error", bad, got)
		}
	}

	// Backward-compatible NewAuthManager
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatalf("db.Open error = %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	am, err := NewAuthManager(database, "")
	if err != nil {
		t.Fatalf("NewAuthManager error = %v", err)
	}
	ctx := context.Background()
	if !am.IsDefaultUsername(ctx) || !am.IsDefaultPassword(ctx) || !am.IsDefaultCredentials(ctx) {
		t.Fatalf("expected all default flags true initially")
	}
	if !am.VerifyCredentials(ctx, " Admin ", "kurakeep") {
		t.Fatalf("VerifyCredentials should accept trimmed case-insensitive username")
	}
	if am.VerifyCredentials(ctx, "other", "kurakeep") || am.VerifyCredentials(ctx, "admin", "bad") || am.VerifyCredentials(ctx, "", "kurakeep") {
		t.Fatalf("VerifyCredentials accepted invalid credentials")
	}

	// Invalid kv["admin_username"] falls back cleanly to envUsername ("admin")
	if err := database.SetKV(ctx, kvUsername, "x"); err != nil {
		t.Fatalf("SetKV error = %v", err)
	}
	if got := am.CurrentUsername(ctx); got != "admin" {
		t.Fatalf("invalid kv username fallback = %q, want admin", got)
	}
}

func TestConfigMaskingSecretPreservationAndWords(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	// Set initial secrets via PUT /api/config
	resp, raw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "cd2-super-secret-9999",
		"cookies_115": "UID=1_a_2;CID=3;SEID=4444",
		"mixed_inbox": "/downloads/mixed",
		"jav_library": "/media/jav",
		"cn_library":  "/media/cn",
		"scraper": map[string]any{
			"enabled": true,
			"providers": map[string]any{
				"FANZA": map[string]any{"enabled": true, "token": "scr-token-7777"},
			},
		},
		"translator": map[string]any{
			"enabled": true,
			"api_key": "tr-key-6666",
		},
		"ai": map[string]any{
			"enabled": true,
			"api_key": "sk-test-8888",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config status = %d, body=%s", resp.StatusCode, raw)
	}

	var pub config.PublicAppConfig
	_ = json.Unmarshal(raw, &pub)
	if !pub.Cd2TokenSet || pub.Cd2TokenMasked == "cd2-super-secret-9999" || !strings.HasSuffix(pub.Cd2TokenMasked, "9999") {
		t.Fatalf("unexpected masked cd2 token: set=%v masked=%q", pub.Cd2TokenSet, pub.Cd2TokenMasked)
	}
	if strings.Contains(string(raw), "cd2-super-secret-9999") || strings.Contains(string(raw), "sk-test-8888") || strings.Contains(string(raw), "scr-token-7777") || strings.Contains(string(raw), "tr-key-6666") {
		t.Fatalf("plaintext secret leaked in PublicAppConfig response: %s", raw)
	}

	// Empty secrets on subsequent PUT must preserve existing secrets!
	resp, raw = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"cd2_token": "",
		"scraper": map[string]any{
			"providers": map[string]any{
				"FANZA": map[string]any{"token": "   "},
			},
		},
		"translator": map[string]any{"api_key": ""},
		"ai":         map[string]any{"api_key": ""},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config empty secrets status = %d", resp.StatusCode)
	}
	_ = json.Unmarshal(raw, &pub)
	if !pub.Cd2TokenSet || !pub.Scraper.Providers["FANZA"].TokenSet || !pub.Translator.APIKeySet || !pub.Ai.APIKeySet {
		t.Fatalf("empty secret patch overwrote existing secrets: %+v", pub)
	}

	// Words GET / PUT / Reset
	resp, raw = env.doJSON(t, http.MethodPut, "/api/words", config.WordsConfig{
		AdWords:      []string{"custom_ad"},
		BracketHints: []string{"custom_hint"},
		TechTokens:   []string{"4k"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/words status = %d", resp.StatusCode)
	}
	var w config.WordsConfig
	_ = json.Unmarshal(raw, &w)
	if !slices.Equal(w.AdWords, []string{"custom_ad"}) {
		t.Fatalf("updated words mismatch: %+v", w)
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/words/reset", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/words/reset status = %d", resp.StatusCode)
	}
	_ = json.Unmarshal(raw, &w)
	if len(w.AdWords) < 10 {
		t.Fatalf("expected default ad_words after reset, got %d", len(w.AdWords))
	}
}

func TestStorageScraperDirsAndImageProxy(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	env.ms.ensurePath("/downloads/jav")
	env.ms.ensurePath("/downloads/cn")
	env.ms.addFile("/downloads", "ignore_file.txt", 10, 0)

	_, _ = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
		"scraper":     map[string]any{"enabled": true},
	})

	// Test storage
	resp, raw := env.doJSON(t, http.MethodPost, "/api/test/storage", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("test/storage status = %d", resp.StatusCode)
	}
	var stRes map[string]any
	_ = json.Unmarshal(raw, &stRes)
	if stRes["ok"] != true {
		t.Fatalf("test/storage expected ok=true: %s", raw)
	}

	// Test built-in scraper provider
	resp, raw = env.doJSON(t, http.MethodPost, "/api/scraper/test", map[string]any{"provider": "FANZA"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scraper/test status = %d", resp.StatusCode)
	}
	var scRes map[string]any
	_ = json.Unmarshal(raw, &scRes)
	if scRes["ok"] != true {
		t.Fatalf("scraper/test expected ok=true: %s", raw)
	}

	// List dirs (must exclude files and return sorted dirs)
	resp, raw = env.doJSON(t, http.MethodGet, "/api/dirs?ref=/downloads", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/dirs status = %d", resp.StatusCode)
	}
	var dirRes struct {
		Current string              `json:"current"`
		Items   []map[string]string `json:"items"`
	}
	_ = json.Unmarshal(raw, &dirRes)
	if dirRes.Current != "/downloads" || len(dirRes.Items) != 2 {
		t.Fatalf("unexpected /api/dirs response: %s", raw)
	}

	// Image proxy whitelist validation
	resp, _ = env.doJSON(t, http.MethodGet, "/api/scraper/image?kind=../../etc&provider=FANZA&id=ssis001", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid image kind status = %d, want 400", resp.StatusCode)
	}
	resp, imgBytes := env.doJSON(t, http.MethodGet, "/api/scraper/image?kind=thumb&provider=FANZA&id=ssis001", nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("valid image proxy status=%d ct=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if !bytes.Equal(imgBytes, []byte{0xFF, 0xD8, 0xFF, 0xD9}) {
		t.Fatalf("image bytes mismatch: %x", imgBytes)
	}
}

func TestSandboxReviewHistoryExportDashboardSSEAndSPA(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	env.ms.ensurePath("/downloads/mixed")
	env.ms.ensurePath("/media/jav")
	env.ms.ensurePath("/media/cn")

	oldMtime := time.Unix(1700000000, 0).Add(-1 * time.Hour).Unix()
	d1 := env.ms.addDir("/downloads/mixed", "WRONG-999-C", oldMtime)
	env.ms.addFile(d1, "video.mp4", 200*1024*1024, oldMtime)
	d2 := env.ms.addDir("/downloads/mixed", "[91porn.com] 2025-02-14 测试国产 1080p", oldMtime)
	env.ms.addFile(d2, "cn.mp4", 200*1024*1024, oldMtime)

	_, _ = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
		"mixed_inbox": "/downloads/mixed",
		"jav_library": "/media/jav",
		"cn_library":  "/media/cn",
		"scraper":     map[string]any{"enabled": true},
		"translator":  map[string]any{"enabled": false},
		"engine":      map[string]any{"dry_run": false},
	})

	// 1. Sandbox live + offline
	resp, raw := env.doJSON(t, http.MethodPost, "/api/sandbox/test", map[string]any{
		"inputs":      []string{"SSIS-001-C.mp4", "[91porn.com] 2025-02-14 深圳约拍 1080p.mp4"},
		"route_mode":  "mixed",
		"live_scrape": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sandbox status = %d, body=%s", resp.StatusCode, raw)
	}
	var sbRes struct {
		Results []engine.SandboxResultItem `json:"results"`
	}
	_ = json.Unmarshal(raw, &sbRes)
	if len(sbRes.Results) != 2 || sbRes.Results[0].MediaType != "jav" || sbRes.Results[0].ScrapedTitle != "Test Movie" || sbRes.Results[1].MediaType != "cn" {
		t.Fatalf("unexpected sandbox results: %s", raw)
	}

	// 2. Scan workbench, rescrape WRONG-999 -> SSIS-001, approve one, dismiss the other
	resp, raw = env.doJSON(t, http.MethodPost, "/api/review/scan", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("review/scan status = %d, body=%s", resp.StatusCode, raw)
	}
	var scanRes struct {
		Scanned int             `json:"scanned"`
		Items   []db.ReviewItem `json:"items"`
	}
	_ = json.Unmarshal(raw, &scanRes)
	if scanRes.Scanned != 2 || len(scanRes.Items) != 2 {
		t.Fatalf("expected 2 scanned items, got %s", raw)
	}

	var javItemID, cnItemID, initialPlanID int64
	for _, it := range scanRes.Items {
		if it.DetectedType == "jav" {
			javItemID = it.ID
			initialPlanID = it.PlanID
		} else {
			cnItemID = it.ID
		}
	}

	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/review/%d/rescrape", javItemID), map[string]any{
		"number": "SSIS-001",
		"type":   "jav",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rescrape status = %d, body=%s", resp.StatusCode, raw)
	}

	var revised db.ReviewItem
	if err := json.Unmarshal(raw, &revised); err != nil || revised.PlanID == 0 || revised.PlanID == initialPlanID {
		t.Fatalf("rescrape must return a new preview version: %s", raw)
	}
	approveURL := fmt.Sprintf("/api/review/%d/approve", javItemID)
	for _, id := range []int64{0, initialPlanID} {
		resp, raw = env.doJSON(t, http.MethodPost, approveURL, map[string]any{"dry_run": false, "plan_id": id})
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("old preview %d = %d, %s", id, resp.StatusCode, raw)
		}
	}
	resp, _ = env.doJSON(t, http.MethodPost, approveURL, map[string]any{"dry_run": false, "plan_id": revised.PlanID})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve status = %d", resp.StatusCode)
	}

	resp, _ = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/review/%d/dismiss", cnItemID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dismiss status = %d", resp.StatusCode)
	}

	// Check ?status= returns all items (1 approved, 1 dismissed)
	resp, raw = env.doJSON(t, http.MethodGet, "/api/review?status=", nil)
	var listAll struct {
		Items []db.ReviewItem `json:"items"`
	}
	_ = json.Unmarshal(raw, &listAll)
	if len(listAll.Items) != 2 {
		t.Fatalf("expected 2 items in status=all, got %d", len(listAll.Items))
	}

	// 3. History query + CSV/JSON export
	resp, raw = env.doJSON(t, http.MethodGet, "/api/history?only_live=true&media_type=jav", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("history status = %d", resp.StatusCode)
	}
	var histRes struct {
		Items []db.HistoryItem `json:"items"`
		Total int              `json:"total"`
	}
	_ = json.Unmarshal(raw, &histRes)
	if histRes.Total != 1 || histRes.Items[0].JavNumber != "SSIS-001" {
		t.Fatalf("unexpected history response: %s", raw)
	}

	resp, csvBytes := env.doJSON(t, http.MethodGet, "/api/history/export?format=csv", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Disposition"), "kurakeep-history.csv") {
		t.Fatalf("csv export headers unexpected: status=%d cd=%q", resp.StatusCode, resp.Header.Get("Content-Disposition"))
	}
	if !bytes.HasPrefix(csvBytes, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("expected UTF-8 BOM in CSV export")
	}
	rows, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(csvBytes, []byte{0xEF, 0xBB, 0xBF}))).ReadAll()
	if err != nil || len(rows) < 2 {
		t.Fatalf("invalid CSV export: len=%d err=%v", len(rows), err)
	}

	resp, jsonExport := env.doJSON(t, http.MethodGet, "/api/history/export?format=json", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Disposition"), "kurakeep-history.json") {
		t.Fatalf("json export unexpected: status=%d", resp.StatusCode)
	}
	var exportedItems []db.HistoryItem
	if err := json.Unmarshal(jsonExport, &exportedItems); err != nil || len(exportedItems) != 1 {
		t.Fatalf("json export parse error=%v len=%d", err, len(exportedItems))
	}

	// 4. Dashboard aggregates & health flags
	resp, raw = env.doJSON(t, http.MethodGet, "/api/dashboard", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dashboard status = %d", resp.StatusCode)
	}
	var dash dashboardResponse
	_ = json.Unmarshal(raw, &dash)
	if !dash.StorageOK || !dash.ScraperOK || dash.Totals.JavIngested != 1 || len(dash.Daily14d) != 14 {
		t.Fatalf("unexpected dashboard: %+v", dash)
	}

	// 5. SSE /api/events sends initial status event
	sseCtx, sseCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, env.httpTS.URL+"/api/events", nil)
	sseResp, err := env.client.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /api/events error = %v", err)
	}
	defer sseResp.Body.Close()
	if !strings.HasPrefix(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("SSE Content-Type = %q", sseResp.Header.Get("Content-Type"))
	}
	scanner := bufio.NewScanner(sseResp.Body)
	var gotStatusEvent bool
	for scanner.Scan() {
		line := scanner.Text()
		if line == "event: status" {
			gotStatusEvent = true
			break
		}
	}
	if !gotStatusEvent {
		t.Fatalf("expected initial 'event: status' on SSE stream")
	}

	// 6. Trigger async run + poll runs/logs
	resp, raw = env.doJSON(t, http.MethodPost, "/api/run", map[string]any{"dry_run": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/run status = %d, body=%s", resp.StatusCode, raw)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, stRaw := env.doJSON(t, http.MethodGet, "/api/status", nil)
		var st engine.SystemStatus
		_ = json.Unmarshal(stRaw, &st)
		if !st.Running {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/runs?limit=10", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"items"`) {
		t.Fatalf("GET /api/runs unexpected: %s", raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/logs?limit=50", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"items"`) {
		t.Fatalf("GET /api/logs unexpected: %s", raw)
	}

	// 7. Embedded SPA fallback vs /api/* 404
	resp, htmlRaw := env.doJSON(t, http.MethodGet, "/workbench", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(htmlRaw), "<html") {
		t.Fatalf("SPA fallback failed: status=%d body=%s", resp.StatusCode, htmlRaw)
	}
	resp, _ = env.doJSON(t, http.MethodGet, "/api/unknown-endpoint", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown /api route status = %d, want 404", resp.StatusCode)
	}

	// 8. Batch approve endpoint (1 valid CN item + 1 missing ID -> partial failure counts)
	d3 := env.ms.addDir("/downloads/mixed", "国产批量测试_01", oldMtime)
	env.ms.addFile(d3, "clip.mp4", 200*1024*1024, oldMtime)
	_, scanRaw := env.doJSON(t, http.MethodPost, "/api/review/scan", nil)
	var batchScan struct {
		Items []db.ReviewItem `json:"items"`
	}
	_ = json.Unmarshal(scanRaw, &batchScan)
	if len(batchScan.Items) != 1 {
		t.Fatalf("expected 1 pending item before batch approve, got %d", len(batchScan.Items))
	}
	resp, batchRaw := env.doJSON(t, http.MethodPost, "/api/review/approve-batch", map[string]any{
		"ids":      []int64{batchScan.Items[0].ID, 99999},
		"plan_ids": map[int64]int64{batchScan.Items[0].ID: batchScan.Items[0].PlanID, 99999: 1},
		"dry_run":  false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve-batch status = %d, body=%s", resp.StatusCode, batchRaw)
	}
	var batchRes struct {
		OK       bool     `json:"ok"`
		Approved int      `json:"approved"`
		Failed   int      `json:"failed"`
		Errors   []string `json:"errors"`
	}
	_ = json.Unmarshal(batchRaw, &batchRes)
	if batchRes.OK || batchRes.Approved != 1 || batchRes.Failed != 1 || len(batchRes.Errors) != 1 {
		t.Fatalf("unexpected approve-batch result: %+v", batchRes)
	}

	// 9. System version & CN manual cover upload + retrieval endpoints
	resp, raw = env.doJSON(t, http.MethodGet, "/api/system/version", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"current"`) {
		t.Fatalf("GET /api/system/version unexpected: status=%d body=%s", resp.StatusCode, raw)
	}

	// Fetch the ingested CN history ID created by step 8 above.
	_, cnHistRaw := env.doJSON(t, http.MethodGet, "/api/history?media_type=cn&only_live=true", nil)
	var cnHist struct {
		Items []db.HistoryItem `json:"items"`
	}
	_ = json.Unmarshal(cnHistRaw, &cnHist)
	if len(cnHist.Items) == 0 {
		t.Fatalf("expected at least 1 CN history record")
	}
	cnID := cnHist.Items[0].ID

	// Build a minimal valid JPEG and upload via multipart/form-data.
	img := image.NewRGBA(image.Rect(0, 0, 320, 240))
	for y := 0; y < 240; y++ {
		for x := 0; x < 320; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 255), G: uint8(y % 255), B: 120, A: 255})
		}
	}
	var jpgBuf bytes.Buffer
	_ = jpeg.Encode(&jpgBuf, img, &jpeg.Options{Quality: 85})

	var bodyBuf bytes.Buffer
	mw := multipart.NewWriter(&bodyBuf)
	fw, _ := mw.CreateFormFile("file", "custom.jpg")
	_, _ = fw.Write(jpgBuf.Bytes())
	_ = mw.Close()

	upReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/history/%d/cover/upload", env.httpTS.URL, cnID), &bodyBuf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.Header.Set("X-Requested-With", "KuraKeep")
	upResp, err := env.client.Do(upReq)
	if err != nil {
		t.Fatalf("POST cover/upload error = %v", err)
	}
	upBody, _ := io.ReadAll(upResp.Body)
	upResp.Body.Close()
	if upResp.StatusCode != http.StatusOK || !strings.Contains(string(upBody), `"manual"`) {
		t.Fatalf("POST cover/upload unexpected: status=%d body=%s", upResp.StatusCode, upBody)
	}

	resp, covBytes := env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/cover/%d", cnID), nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/jpeg" || len(covBytes) < 100 {
		t.Fatalf("GET /api/cover/%d unexpected: status=%d ct=%q len=%d", cnID, resp.StatusCode, resp.Header.Get("Content-Type"), len(covBytes))
	}
	if csp := resp.Header.Get("Content-Security-Policy"); csp != "default-src 'none'; sandbox" {
		t.Fatalf("GET /api/cover/%d CSP = %q, want default-src 'none'; sandbox", cnID, csp)
	}
}

func TestInboxEndpointsAndLifecycle(t *testing.T) {
	t.Setenv("KURAKEEP_PASSWORD", "")
	t.Setenv("RINSE_PASSWORD", "")
	t.Setenv("WEB_PASSWORD", "")
	env := setupTestEnv(t, "secret")

	// 1. Auth guard on all new endpoints
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/inbox"},
		{http.MethodGet, "/api/inbox/children?ref=/dl"},
		{http.MethodPost, "/api/inbox/prepare"},
		{http.MethodPost, "/api/inbox/organize"},
		{http.MethodPost, "/api/inbox/dismiss"},
		{http.MethodPost, "/api/review/1/restore"},
	} {
		resp, _ := env.doJSON(t, tc.method, tc.path, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s unauth status = %d, want 401", tc.method, tc.path, resp.StatusCode)
		}
	}

	env.login(t, "secret")

	// 2. Unconfigured /api/inbox returns configured: false cleanly
	resp, raw := env.doJSON(t, http.MethodGet, "/api/inbox", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/inbox unconfigured status = %d, body=%s", resp.StatusCode, raw)
	}
	var unconf engine.InboxResponse
	if err := json.Unmarshal(raw, &unconf); err != nil {
		t.Fatalf("unmarshal unconfigured inbox: %v", err)
	}
	if unconf.Configured || len(unconf.Inboxes) != 0 || len(unconf.Items) != 0 {
		t.Fatalf("expected unconfigured empty inbox response, got %+v", unconf)
	}
	dummyTarget := []engine.InboxTargetItem{{SourceID: "/dl/a", SourceName: "a", RouteHint: "mixed"}}
	resp, _ = env.doJSON(t, http.MethodPost, "/api/inbox/prepare", map[string]any{"items": dummyTarget})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST /api/inbox/prepare unconfigured status = %d, want 400", resp.StatusCode)
	}
	resp, _ = env.doJSON(t, http.MethodPost, "/api/inbox/organize", map[string]any{"items": dummyTarget})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST /api/inbox/organize unconfigured status = %d, want 400", resp.StatusCode)
	}

	// 3. Configure storage & populate nested inboxes
	env.ms.ensurePath("/dl")
	javInbox := env.ms.addDir("/dl", "jav", 0)
	env.ms.ensurePath("/media/jav")
	env.ms.ensurePath("/media/cn")

	now := time.Unix(1700000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()
	settlingMtime := now.Add(-2 * time.Minute).Unix()

	ssisDir := env.ms.addDir("/dl", "SSIS-001-C", settledMtime)
	subDir := env.ms.addDir(ssisDir, "extras", settledMtime)
	env.ms.addFile(subDir, "trailer.mp4", 10*1024*1024, settledMtime)
	env.ms.addFile(ssisDir, "main.mp4", 300*1024*1024, settledMtime)
	env.ms.addFile(ssisDir, "sub.srt", 1024, settledMtime)
	env.ms.addFile(ssisDir, "poster.jpg", 2048, settledMtime)
	env.ms.addFile(ssisDir, "readme.nfo", 256, settledMtime)

	cnDir := env.ms.addDir("/dl", "[91porn.com] 2025-02-14 测试国产", settlingMtime)
	env.ms.addFile(cnDir, "cn.mp4", 250*1024*1024, settlingMtime)

	badDir := env.ms.addDir(javInbox, "BAD-000", settledMtime)
	env.ms.addFile(badDir, "bad.mp4", 200*1024*1024, settledMtime)

	_, _ = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"backend":     "cd2",
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
		"mixed_inbox": "/dl",
		"jav_inbox":   "/dl/jav",
		"jav_library": "/media/jav",
		"cn_library":  "/media/cn",
		"scraper":     map[string]any{"enabled": true, "on_scrape_fail": "review"},
		"translator":  map[string]any{"enabled": false},
		"engine":      map[string]any{"dry_run": false, "settle_minutes": 10},
		"cover":       map[string]any{"enabled": false},
	})

	// 4. GET /api/inbox & route filtering
	resp, raw = env.doJSON(t, http.MethodGet, "/api/inbox", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/inbox status = %d, body=%s", resp.StatusCode, raw)
	}
	var inboxRes engine.InboxResponse
	if err := json.Unmarshal(raw, &inboxRes); err != nil {
		t.Fatalf("unmarshal inbox: %v", err)
	}
	if !inboxRes.Configured || len(inboxRes.Inboxes) != 2 || len(inboxRes.Items) != 3 {
		t.Fatalf("unexpected inbox response: %+v", inboxRes)
	}
	byKey := make(map[string]engine.InboxEntry, len(inboxRes.Items))
	for _, it := range inboxRes.Items {
		if it.SourceName == "jav" {
			t.Fatalf("nested jav_inbox dir leaked into items")
		}
		byKey[it.SourceKey] = it
	}
	if !byKey["cd2:mixed:"+cnDir].Settling || byKey["cd2:mixed:"+cnDir].GuessCleanTitle != "测试国产" {
		t.Fatalf("unexpected CN inbox item: %+v", byKey["cd2:mixed:"+cnDir])
	}
	if byKey["cd2:mixed:"+ssisDir].GuessNumber != "SSIS-001" || byKey["cd2:mixed:"+ssisDir].GuessSuffix != "-C" {
		t.Fatalf("unexpected JAV inbox item: %+v", byKey["cd2:mixed:"+ssisDir])
	}

	resp, raw = env.doJSON(t, http.MethodGet, "/api/inbox?route=jav", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/inbox?route=jav status = %d", resp.StatusCode)
	}
	var javOnly engine.InboxResponse
	_ = json.Unmarshal(raw, &javOnly)
	if len(javOnly.Items) != 1 || javOnly.Items[0].SourceName != "BAD-000" {
		t.Fatalf("unexpected route=jav items: %+v", javOnly.Items)
	}
	resp, _ = env.doJSON(t, http.MethodGet, "/api/inbox?route=bad", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid route status = %d, want 400", resp.StatusCode)
	}

	// 5. GET /api/inbox/children
	resp, _ = env.doJSON(t, http.MethodGet, "/api/inbox/children", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("children without ref status = %d, want 400", resp.StatusCode)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/inbox/children?ref="+url.QueryEscape(ssisDir), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/inbox/children status = %d, body=%s", resp.StatusCode, raw)
	}
	var childrenRes engine.InboxChildrenResponse
	_ = json.Unmarshal(raw, &childrenRes)
	if childrenRes.Ref != ssisDir || len(childrenRes.Items) != 5 {
		t.Fatalf("unexpected children response: %+v", childrenRes)
	}
	if childrenRes.Items[0].Kind != "dir" || childrenRes.Items[1].Kind != "video" {
		t.Fatalf("expected dirs then videos first, got %+v", childrenRes.Items)
	}

	// 6. POST /api/inbox/prepare
	resp, _ = env.doJSON(t, http.MethodPost, "/api/inbox/prepare", map[string]any{"items": []any{}})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty prepare status = %d, want 400", resp.StatusCode)
	}
	ssisTarget := engine.InboxTargetItem{
		SourceID:   ssisDir,
		SourceName: "SSIS-001-C",
		InboxRef:   "/dl",
		RouteHint:  "mixed",
		IsDir:      true,
		Mtime:      settledMtime,
	}
	cnTarget := engine.InboxTargetItem{
		SourceID:   cnDir,
		SourceName: "[91porn.com] 2025-02-14 测试国产",
		InboxRef:   "/dl",
		RouteHint:  "mixed",
		IsDir:      true,
		Mtime:      settlingMtime,
	}
	badTarget := engine.InboxTargetItem{
		SourceID:   badDir,
		SourceName: "BAD-000",
		InboxRef:   "/dl/jav",
		RouteHint:  "jav",
		IsDir:      true,
		Mtime:      settledMtime,
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/inbox/prepare", map[string]any{
		"items": []engine.InboxTargetItem{ssisTarget},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/inbox/prepare status = %d, body=%s", resp.StatusCode, raw)
	}
	var prepRes engine.InboxPrepareResult
	_ = json.Unmarshal(raw, &prepRes)
	if !prepRes.OK || prepRes.Prepared != 1 || len(prepRes.Items) != 1 || prepRes.Items[0].Status != "pending" {
		t.Fatalf("unexpected prepare response: %+v", prepRes)
	}

	// Verify GET /api/inbox reflects the prepared review item.
	_, raw = env.doJSON(t, http.MethodGet, "/api/inbox?route=mixed", nil)
	_ = json.Unmarshal(raw, &inboxRes)
	for _, it := range inboxRes.Items {
		if it.SourceID == ssisDir {
			if it.ReviewID != prepRes.Items[0].ID || it.ReviewStatus != "pending" || it.Review == nil {
				t.Fatalf("expected attached review on SSIS-001-C, got %+v", it)
			}
		}
	}

	// 7. POST /api/inbox/dismiss & POST /api/review/{id}/restore
	resp, raw = env.doJSON(t, http.MethodPost, "/api/inbox/dismiss", map[string]any{
		"items": []engine.InboxTargetItem{badTarget},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/inbox/dismiss status = %d, body=%s", resp.StatusCode, raw)
	}
	var disRes struct {
		OK        bool `json:"ok"`
		Dismissed int  `json:"dismissed"`
	}
	_ = json.Unmarshal(raw, &disRes)
	if !disRes.OK || disRes.Dismissed != 1 {
		t.Fatalf("unexpected dismiss result: %+v", disRes)
	}

	_, raw = env.doJSON(t, http.MethodGet, "/api/inbox?route=jav", nil)
	_ = json.Unmarshal(raw, &javOnly)
	if len(javOnly.Items) != 1 || javOnly.Items[0].ReviewStatus != "dismissed" || javOnly.Items[0].ReviewID == 0 {
		t.Fatalf("expected dismissed review attached to BAD-000, got %+v", javOnly.Items)
	}
	badRevID := javOnly.Items[0].ReviewID

	resp, _ = env.doJSON(t, http.MethodPost, "/api/review/99999/restore", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("restore missing id status = %d, want 404", resp.StatusCode)
	}
	resp, _ = env.doJSON(t, http.MethodPost, "/api/review/bad-id/restore", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("restore invalid id status = %d, want 400", resp.StatusCode)
	}
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/review/%d/restore", badRevID), nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"ok":true`) {
		t.Fatalf("restore review status = %d, body=%s", resp.StatusCode, raw)
	}

	// 8. POST /api/inbox/organize: dry-run, live, and scrape-fail hold
	resp, raw = env.doJSON(t, http.MethodPost, "/api/inbox/organize", map[string]any{
		"items":   []engine.InboxTargetItem{ssisTarget, cnTarget},
		"dry_run": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/inbox/organize(dry) status = %d, body=%s", resp.StatusCode, raw)
	}
	var orgDry engine.InboxOrganizeResult
	_ = json.Unmarshal(raw, &orgDry)
	if !orgDry.OK || orgDry.Approved != 2 || len(orgDry.Records) != 2 {
		t.Fatalf("unexpected dry organize result: %+v", orgDry)
	}
	ssisTarget.PlanID = orgDry.PlanIDs[ssisTarget.SourceID]
	cnTarget.PlanID = orgDry.PlanIDs[cnTarget.SourceID]
	if ssisTarget.PlanID == 0 || cnTarget.PlanID == 0 {
		t.Fatalf("missing selection plan IDs: %v", orgDry.PlanIDs)
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/inbox/organize", map[string]any{
		"items":   []engine.InboxTargetItem{ssisTarget, cnTarget},
		"dry_run": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/inbox/organize(live) status = %d, body=%s", resp.StatusCode, raw)
	}
	var orgLive engine.InboxOrganizeResult
	_ = json.Unmarshal(raw, &orgLive)
	if !orgLive.OK || orgLive.Approved != 2 || len(orgLive.Records) != 2 {
		t.Fatalf("unexpected live organize result: %+v", orgLive)
	}

	// Scrape failure under on_scrape_fail=review keeps BAD-000 pending and returns per-item error.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/inbox/organize", map[string]any{
		"items":   []engine.InboxTargetItem{badTarget},
		"dry_run": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/inbox/organize(bad) status = %d, body=%s", resp.StatusCode, raw)
	}
	var orgFail engine.InboxOrganizeResult
	_ = json.Unmarshal(raw, &orgFail)
	if orgFail.OK || orgFail.Approved != 0 || orgFail.Failed != 1 || len(orgFail.Errors) != 1 {
		t.Fatalf("expected scrape-fail review hold result, got %+v", orgFail)
	}
}

func TestScraperImageSSRFAndFastFail(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	const imgPath = "/api/scraper/image?kind=thumb&provider=FANZA&id=ssis001"

	// 1. Disabled Scraper returns 400 immediately without external dial.
	if r, raw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"scraper": map[string]any{"enabled": false},
	}); r.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config(disabled) = %d, %s", r.StatusCode, raw)
	}
	start := time.Now()
	resp, _ := env.doJSON(t, http.MethodGet, imgPath, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("disabled scraper image status = %d, want 400", resp.StatusCode)
	}
	if elapsed := time.Since(start); elapsed >= 500*time.Millisecond {
		t.Fatalf("disabled scraper image took %v, want <500ms", elapsed)
	}

	// 2. Production SSRF guard blocks loopback/private URLs when AllowPrivateImageHosts is false.
	if r, raw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"scraper": map[string]any{"enabled": true},
	}); r.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config(enabled) = %d, %s", r.StatusCode, raw)
	}
	ssrfSrv, err := NewServer(env.db, engine.New(env.db, engine.NewHub()), WithInitialPassword("secret"))
	if err != nil {
		t.Fatalf("NewServer(ssrf) = %v", err)
	}
	ssrfTS := httptest.NewServer(ssrfSrv)
	t.Cleanup(ssrfTS.Close)
	ssrfJar, _ := cookiejar.New(nil)
	ssrfClient := &http.Client{Jar: ssrfJar, Timeout: 5 * time.Second}
	loginBody, _ := json.Marshal(map[string]string{"username": "admin", "password": "secret"})
	loginResp, err := ssrfClient.Post(ssrfTS.URL+"/api/auth/login", "application/json", bytes.NewReader(loginBody))
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("ssrf login failed: err=%v resp=%v", err, loginResp)
	}
	loginResp.Body.Close()

	blockedResp, blockedBody := func() (*http.Response, []byte) {
		r, err := ssrfClient.Get(ssrfTS.URL + "/api/scraper/image?url=" + url.QueryEscape("http://127.0.0.1/secret.jpg"))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r, b
	}()
	if blockedResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("SSRF loopback status = %d, want 400: %s", blockedResp.StatusCode, blockedBody)
	}

	// 3. Remote HTTP 404 returns 502.
	notFoundSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	t.Cleanup(notFoundSrv.Close)
	resp, _ = env.doJSON(t, http.MethodGet, "/api/scraper/image?url="+url.QueryEscape(notFoundSrv.URL+"/missing.jpg"), nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("404 upstream status = %d, want 502", resp.StatusCode)
	}

	// 4. Valid image proxy returns 200 and serves JPEG bytes.
	resp, imgBytes := env.doJSON(t, http.MethodGet, imgPath, nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(imgBytes, []byte{0xFF, 0xD8, 0xFF, 0xD9}) {
		t.Fatalf("healthy scraper image status=%d len=%d", resp.StatusCode, len(imgBytes))
	}
}

func TestUpdateConfigCategoriesSyncsLibraryRootWatchSettings(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	root := &db.LibraryRoot{
		Name:             "日区库",
		CategoryID:       "jav",
		Backend:          config.BackendLocal,
		RootKind:         "library",
		RootPath:         "/library/jav",
		WatchEnabled:     false,
		WatchIntervalSec: 0,
	}
	if err := env.db.UpsertLibraryRoot(context.Background(), root); err != nil {
		t.Fatalf("UpsertLibraryRoot: %v", err)
	}

	resp, raw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"categories": []map[string]any{
			{
				"id":                 "jav",
				"name":               "日区",
				"enabled":            true,
				"pipeline":           "scrape",
				"scraper":            "builtin",
				"library_dir":        "/library/jav",
				"watch_enabled":      true,
				"watch_interval_sec": 180,
			},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config categories status=%d body=%s", resp.StatusCode, raw)
	}

	updated, err := env.db.GetLibraryRoot(context.Background(), root.ID)
	if err != nil {
		t.Fatalf("GetLibraryRoot: %v", err)
	}
	if !updated.WatchEnabled || updated.WatchIntervalSec != 180 {
		t.Fatalf("expected library_root watch synced to (true, 180), got (%v, %d)", updated.WatchEnabled, updated.WatchIntervalSec)
	}
}
