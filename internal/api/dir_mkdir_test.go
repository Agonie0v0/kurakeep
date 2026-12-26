package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

type dirMkdirMock115Storage struct {
	*apiMockStorage

	mu          sync.Mutex
	nextID      int
	mkdirCalls  []dirMkdirCall
	resolveErr  error
	mkdirErr    error
}

type dirMkdirCall struct {
	Parent string
	Name   string
}

func newDirMkdirMock115Storage() *dirMkdirMock115Storage {
	return &dirMkdirMock115Storage{
		apiMockStorage: newAPIMockStorage(),
		nextID:         10000,
	}
}

func (m *dirMkdirMock115Storage) BackendName() string {
	return config.Backend115
}

func (m *dirMkdirMock115Storage) ResolveDir(ctx context.Context, ref string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if m.resolveErr != nil {
		return "", m.resolveErr
	}
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" || trimmed == "/" {
		return "0", nil
	}
	return trimmed, nil
}

func (m *dirMkdirMock115Storage) Mkdir(ctx context.Context, parentID, name string, pacer *storage.Pacer) (string, error) {
	if err := pacer.Act(ctx, "mkdir:"+name); err != nil {
		return "", err
	}
	if m.mkdirErr != nil {
		return "", m.mkdirErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	id := fmt.Sprintf("%d", m.nextID)
	m.mkdirCalls = append(m.mkdirCalls, dirMkdirCall{Parent: parentID, Name: name})
	return id, nil
}

type dirMkdirResp struct {
	OK     bool   `json:"ok"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Parent string `json:"parent"`
	Error  string `json:"error"`
}

func setupDirMkdirTestEnv(
	t *testing.T,
	factory func(config.AppConfig) (storage.Client, error),
) (env *testEnv, dataDir string, mediaDir string) {
	t.Helper()
	baseDir := t.TempDir()
	dataDir = filepath.Join(baseDir, "data")
	mediaDir = filepath.Join(baseDir, "media")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir dataDir: %v", err)
	}
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatalf("mkdir mediaDir: %v", err)
	}

	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(factory),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(srv.Close)

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	env = &testEnv{
		db:     database,
		srv:    srv,
		httpTS: ts,
		client: newJarClient(t),
	}
	return env, dataDir, mediaDir
}

func decodeDirMkdirResp(t *testing.T, raw []byte) dirMkdirResp {
	t.Helper()
	var out dirMkdirResp
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal dirMkdirResp failed: %v (raw=%s)", err, string(raw))
	}
	return out
}

func TestHandleCreateDirRequiresAuth(t *testing.T) {
	ms := newAPIMockStorage()
	env, _, _ := setupDirMkdirTestEnv(t, func(config.AppConfig) (storage.Client, error) {
		return ms, nil
	})

	resp, raw := env.doJSON(t, http.MethodPost, "/api/dirs/mkdir", map[string]any{
		"parent_ref": "/",
		"name":       "unauth",
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /api/dirs/mkdir status=%d body=%s, want 401", resp.StatusCode, raw)
	}
}

func TestDirMkdirCD2(t *testing.T) {
	ms := newAPIMockStorage()
	ms.ensurePath("/115/Inbox")

	env, _, _ := setupDirMkdirTestEnv(t, func(cfg config.AppConfig) (storage.Client, error) {
		if cfg.Backend != config.BackendCD2 {
			return nil, fmt.Errorf("unexpected backend %q", cfg.Backend)
		}
		return ms, nil
	})
	env.login(t, "secret")

	cfg, err := env.db.LoadConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "cd2-token"
	if err := env.db.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	// Explicit parent_ref
	resp, raw := env.doJSON(t, http.MethodPost, "/api/dirs/mkdir", map[string]any{
		"parent_ref": "/115/Inbox",
		"name":       "新建子目录",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/dirs/mkdir (CD2) status=%d body=%s", resp.StatusCode, raw)
	}
	got := decodeDirMkdirResp(t, raw)
	if !got.OK || got.ID != "/115/Inbox/新建子目录" || got.Name != "新建子目录" || got.Parent != "/115/Inbox" {
		t.Fatalf("unexpected CD2 mkdir response: %+v", got)
	}

	// Empty parent_ref defaults to "/"
	resp, raw = env.doJSON(t, http.MethodPost, "/api/dirs/mkdir", map[string]any{
		"name": "root_folder",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/dirs/mkdir (CD2 default root) status=%d body=%s", resp.StatusCode, raw)
	}
	got = decodeDirMkdirResp(t, raw)
	if !got.OK || got.ID != "/root_folder" || got.Name != "root_folder" || got.Parent != "/" {
		t.Fatalf("unexpected CD2 default root response: %+v", got)
	}
}

func TestDirMkdir115(t *testing.T) {
	ms := newDirMkdirMock115Storage()

	env, _, _ := setupDirMkdirTestEnv(t, func(cfg config.AppConfig) (storage.Client, error) {
		if cfg.Backend != config.Backend115 {
			return nil, fmt.Errorf("unexpected backend %q", cfg.Backend)
		}
		return ms, nil
	})
	env.login(t, "secret")

	cfg, err := env.db.LoadConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend = config.Backend115
	cfg.Cookies115 = "UID=123; CID=456; SEID=789"
	if err := env.db.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	// Empty parent_ref defaults to "0" for 115
	resp, raw := env.doJSON(t, http.MethodPost, "/api/dirs/mkdir", map[string]any{
		"name": "115根目录新建",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/dirs/mkdir (115 default root) status=%d body=%s", resp.StatusCode, raw)
	}
	got := decodeDirMkdirResp(t, raw)
	if !got.OK || got.ID != "10001" || got.Name != "115根目录新建" || got.Parent != "0" {
		t.Fatalf("unexpected 115 default root response: %+v", got)
	}

	// Explicit parent_ref
	resp, raw = env.doJSON(t, http.MethodPost, "/api/dirs/mkdir", map[string]any{
		"parent_ref": "889900",
		"name":       "子目录A",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/dirs/mkdir (115 parent) status=%d body=%s", resp.StatusCode, raw)
	}
	got = decodeDirMkdirResp(t, raw)
	if !got.OK || got.ID != "10002" || got.Name != "子目录A" || got.Parent != "889900" {
		t.Fatalf("unexpected 115 explicit parent response: %+v", got)
	}
}

func TestDirMkdirLocal(t *testing.T) {
	env, _, mediaDir := setupDirMkdirTestEnv(t, func(cfg config.AppConfig) (storage.Client, error) {
		if cfg.Backend != config.BackendLocal {
			return nil, fmt.Errorf("unexpected backend %q", cfg.Backend)
		}
		return storage.NewLocalClient(cfg.LocalRoot)
	})
	env.login(t, "secret")

	if err := os.MkdirAll(filepath.Join(mediaDir, "shows"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg, err := env.db.LoadConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = mediaDir
	if err := env.db.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	resp, raw := env.doJSON(t, http.MethodPost, "/api/dirs/mkdir", map[string]any{
		"parent_ref": "/shows",
		"name":       "Season 1",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/dirs/mkdir (Local) status=%d body=%s", resp.StatusCode, raw)
	}
	got := decodeDirMkdirResp(t, raw)
	if !got.OK || got.ID != "/shows/Season 1" || got.Name != "Season 1" || got.Parent != "/shows" {
		t.Fatalf("unexpected Local mkdir response: %+v", got)
	}
	st, err := os.Stat(filepath.Join(mediaDir, "shows", "Season 1"))
	if err != nil || !st.IsDir() {
		t.Fatalf("expected created directory on disk, err=%v", err)
	}

	// Empty parent_ref defaults to "/"
	resp, raw = env.doJSON(t, http.MethodPost, "/api/dirs/mkdir", map[string]any{
		"name": "Inbox",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/dirs/mkdir (Local default root) status=%d body=%s", resp.StatusCode, raw)
	}
	got = decodeDirMkdirResp(t, raw)
	if !got.OK || got.ID != "/Inbox" || got.Name != "Inbox" || got.Parent != "/" {
		t.Fatalf("unexpected Local default root response: %+v", got)
	}
	st, err = os.Stat(filepath.Join(mediaDir, "Inbox"))
	if err != nil || !st.IsDir() {
		t.Fatalf("expected /Inbox on disk, err=%v", err)
	}
}

func TestDirMkdirInvalidNameReturns400(t *testing.T) {
	called := false
	ms := newAPIMockStorage()
	env, _, _ := setupDirMkdirTestEnv(t, func(config.AppConfig) (storage.Client, error) {
		called = true
		return ms, nil
	})
	env.login(t, "secret")

	cfg, err := env.db.LoadConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	if err := env.db.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		label string
		name  string
	}{
		{"empty", ""},
		{"whitespace", "   "},
		{"dot", "."},
		{"dotdot", ".."},
		{"slash", "a/b"},
		{"backslash", `a\b`},
		{"leading_slash", "/etc"},
	}

	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			resp, raw := env.doJSON(t, http.MethodPost, "/api/dirs/mkdir", map[string]any{
				"parent_ref": "/",
				"name":       tc.name,
			})
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("name=%q status=%d body=%s, want 400", tc.name, resp.StatusCode, raw)
			}
		})
	}
	if called {
		t.Fatalf("storage factory should not be called for invalid directory names")
	}

	// Malformed JSON body must return 400
	req, err := http.NewRequest(http.MethodPost, env.httpTS.URL+"/api/dirs/mkdir", bytes.NewBufferString("{bad json"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed JSON status=%d, want 400", resp.StatusCode)
	}
}

func TestDirMkdirLocalPathBoundaryReturns400(t *testing.T) {
	called := false
	env, dataDir, _ := setupDirMkdirTestEnv(t, func(cfg config.AppConfig) (storage.Client, error) {
		called = true
		return storage.NewLocalClient(cfg.LocalRoot)
	})
	env.login(t, "secret")

	subDataDir := filepath.Join(dataDir, "nested")
	if err := os.MkdirAll(subDataDir, 0o755); err != nil {
		t.Fatal(err)
	}

	forbiddenRoots := []string{
		dataDir,
		subDataDir,
		"/",
		"/etc",
		"/proc",
	}
	if runtime.GOOS == "windows" {
		forbiddenRoots = append(forbiddenRoots, `C:\`)
	}

	for _, badRoot := range forbiddenRoots {
		resp, raw := env.doJSON(t, http.MethodPost, "/api/dirs/mkdir", map[string]any{
			"backend":    config.BackendLocal,
			"local_root": badRoot,
			"parent_ref": "/",
			"name":       "escape",
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("forbidden local_root=%q status=%d body=%s, want 400", badRoot, resp.StatusCode, raw)
		}
	}

	// Even when backend stays CD2, supplying a forbidden local_root override must still be rejected.
	cfg, err := env.db.LoadConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	if err := env.db.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	resp, raw := env.doJSON(t, http.MethodPost, "/api/dirs/mkdir", map[string]any{
		"local_root": dataDir,
		"parent_ref": "/",
		"name":       "escape",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("CD2 with forbidden local_root override status=%d body=%s, want 400", resp.StatusCode, raw)
	}

	if called {
		t.Fatalf("storage factory should not be called when local_root violates path boundary")
	}
}

func TestDirMkdirUnsavedBackendOverride(t *testing.T) {
	mock115 := newDirMkdirMock115Storage()
	var seenCfg config.AppConfig

	env, _, mediaDir := setupDirMkdirTestEnv(t, func(cfg config.AppConfig) (storage.Client, error) {
		seenCfg = cfg
		switch cfg.Backend {
		case config.BackendLocal:
			return storage.NewLocalClient(cfg.LocalRoot)
		case config.Backend115:
			return mock115, nil
		default:
			return newAPIMockStorage(), nil
		}
	})
	env.login(t, "secret")

	// Saved config is CD2 with a saved token.
	cfg, err := env.db.LoadConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "saved-secret-token"
	if err := env.db.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	// 1. Unsaved override to Local backend creates directory in overridden local_root.
	resp, raw := env.doJSON(t, http.MethodPost, "/api/dirs/mkdir", map[string]any{
		"backend":    config.BackendLocal,
		"local_root": mediaDir,
		"parent_ref": "/",
		"name":       "wizard_local_dir",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("override to local status=%d body=%s", resp.StatusCode, raw)
	}
	got := decodeDirMkdirResp(t, raw)
	if !got.OK || got.ID != "/wizard_local_dir" || got.Name != "wizard_local_dir" || got.Parent != "/" {
		t.Fatalf("unexpected local override response: %+v", got)
	}
	if seenCfg.Backend != config.BackendLocal || seenCfg.LocalRoot != mediaDir {
		t.Fatalf("expected factory cfg backend=local local_root=%q, got backend=%q local_root=%q", mediaDir, seenCfg.Backend, seenCfg.LocalRoot)
	}
	if st, err := os.Stat(filepath.Join(mediaDir, "wizard_local_dir")); err != nil || !st.IsDir() {
		t.Fatalf("expected overridden local dir on disk, err=%v", err)
	}

	// 2. Unsaved override to 115 backend with unsaved cookies uses "0" as default parent.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/dirs/mkdir", map[string]any{
		"backend":     config.Backend115,
		"cookies_115": "UID=unsaved; CID=1; SEID=2",
		"name":        "wizard_115_dir",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("override to 115 status=%d body=%s", resp.StatusCode, raw)
	}
	got = decodeDirMkdirResp(t, raw)
	if !got.OK || got.ID != "10001" || got.Name != "wizard_115_dir" || got.Parent != "0" {
		t.Fatalf("unexpected 115 override response: %+v", got)
	}
	if seenCfg.Backend != config.Backend115 || seenCfg.Cookies115 != "UID=unsaved; CID=1; SEID=2" {
		t.Fatalf("unexpected factory cfg for 115 override: backend=%q cookies=%q", seenCfg.Backend, seenCfg.Cookies115)
	}

	// 3. Changing CD2 origin without supplying a new cd2_token must be rejected (400).
	resp, raw = env.doJSON(t, http.MethodPost, "/api/dirs/mkdir", map[string]any{
		"backend":     config.BackendCD2,
		"cd2_address": "10.0.0.99:19798",
		"parent_ref":  "/",
		"name":        "should_fail",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("CD2 origin change without new token status=%d body=%s, want 400", resp.StatusCode, raw)
	}

	// 4. Empty cd2_address for CD2 override must be rejected (400).
	resp, raw = env.doJSON(t, http.MethodPost, "/api/dirs/mkdir", map[string]any{
		"backend":     config.BackendCD2,
		"cd2_address": "",
		"parent_ref":  "/",
		"name":        "should_fail",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty cd2_address status=%d body=%s, want 400", resp.StatusCode, raw)
	}
}
