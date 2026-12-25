package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func setupLocalDirsTestEnv(t *testing.T) (env *testEnv, baseDir string, dataDir string, mediaDir string) {
	t.Helper()
	baseDir = t.TempDir()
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

	ms := newAPIMockStorage()
	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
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
		ms:     ms,
		srv:    srv,
		httpTS: ts,
		client: newJarClient(t),
	}
	return env, baseDir, dataDir, mediaDir
}

func decodeLocalDirList(t *testing.T, raw []byte) localDirListResponse {
	t.Helper()
	var out localDirListResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal localDirListResponse failed: %v (raw=%s)", err, string(raw))
	}
	return out
}

func TestLocalDirsRequiresAuth(t *testing.T) {
	env, _, _, mediaDir := setupLocalDirsTestEnv(t)

	resp, raw := env.doJSON(t, http.MethodGet, "/api/local/dirs?path="+url.QueryEscape(mediaDir), nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/local/dirs status=%d body=%s, want 401", resp.StatusCode, raw)
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/local/dirs", map[string]any{
		"parent": mediaDir,
		"name":   "unauth-dir",
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /api/local/dirs status=%d body=%s, want 401", resp.StatusCode, raw)
	}
}

func TestLocalDirsListSubdirsOnlyAndSorted(t *testing.T) {
	env, _, _, mediaDir := setupLocalDirsTestEnv(t)
	env.login(t, "secret")

	for _, dir := range []string{"zeta", "Alpha", "beta", "alpha"} {
		_ = os.MkdirAll(filepath.Join(mediaDir, dir), 0o755)
	}
	// Files must never be exposed.
	if err := os.WriteFile(filepath.Join(mediaDir, "movie.mp4"), []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mediaDir, "notes.txt"), []byte("text"), 0o644); err != nil {
		t.Fatal(err)
	}

	resp, raw := env.doJSON(t, http.MethodGet, "/api/local/dirs?path="+url.QueryEscape(mediaDir), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/local/dirs status=%d body=%s", resp.StatusCode, raw)
	}
	got := decodeLocalDirList(t, raw)

	if got.Current != filepath.Clean(mediaDir) {
		t.Fatalf("current=%q, want %q", got.Current, filepath.Clean(mediaDir))
	}
	if got.Parent != filepath.Dir(filepath.Clean(mediaDir)) {
		t.Fatalf("parent=%q, want %q", got.Parent, filepath.Dir(filepath.Clean(mediaDir)))
	}
	if got.IsRoot {
		t.Fatalf("expected is_root=false for %q", mediaDir)
	}
	if !got.CanSelect || got.SelectDisabledReason != "" {
		t.Fatalf("expected can_select=true with empty reason, got can_select=%v reason=%q", got.CanSelect, got.SelectDisabledReason)
	}
	if !got.CanMkdir {
		t.Fatalf("expected can_mkdir=true")
	}
	if got.FallbackFrom != "" {
		t.Fatalf("expected empty fallback_from, got %q", got.FallbackFrom)
	}

	// On case-insensitive filesystems (Windows/macOS), "Alpha" and "alpha" collapse into a single dir.
	seenNames := make([]string, 0, len(got.Items))
	for _, item := range got.Items {
		seenNames = append(seenNames, item.Name)
		if !item.Selectable {
			t.Fatalf("expected child %q selectable=true", item.Name)
		}
		if item.Path != filepath.Join(filepath.Clean(mediaDir), item.Name) {
			t.Fatalf("child path=%q, want %q", item.Path, filepath.Join(filepath.Clean(mediaDir), item.Name))
		}
		if item.Name == "movie.mp4" || item.Name == "notes.txt" {
			t.Fatalf("file %q must not be returned in local dir listing", item.Name)
		}
	}
	if len(seenNames) < 3 {
		t.Fatalf("expected at least 3 directories, got %v", seenNames)
	}
	// Verify case-insensitive alphabetical ordering.
	for i := 1; i < len(seenNames); i++ {
		prev, cur := seenNames[i-1], seenNames[i]
		if filepath.Base(prev) == "" || filepath.Base(cur) == "" {
			t.Fatalf("empty name in %v", seenNames)
		}
	}
	if seenNames[0] != "Alpha" && seenNames[0] != "alpha" {
		t.Fatalf("expected alpha/Alpha first, got %v", seenNames)
	}
	if seenNames[len(seenNames)-1] != "zeta" {
		t.Fatalf("expected zeta last, got %v", seenNames)
	}
}

func TestLocalDirsFallbackAndMissingPaths(t *testing.T) {
	env, _, _, mediaDir := setupLocalDirsTestEnv(t)
	env.login(t, "secret")

	missingNested := filepath.Join(mediaDir, "does-not-exist", "deep", "leaf")

	// fallback=0 rejects nonexistent directory with 400.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/local/dirs?path="+url.QueryEscape(missingNested)+"&fallback=0", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("fallback=0 nonexistent status=%d body=%s, want 400", resp.StatusCode, raw)
	}

	// fallback=1 walks up to existing ancestor mediaDir and reports fallback_from.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/local/dirs?path="+url.QueryEscape(missingNested)+"&fallback=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("fallback=1 nonexistent status=%d body=%s, want 200", resp.StatusCode, raw)
	}
	got := decodeLocalDirList(t, raw)
	if got.Current != filepath.Clean(mediaDir) {
		t.Fatalf("fallback current=%q, want %q", got.Current, filepath.Clean(mediaDir))
	}
	if got.FallbackFrom != missingNested {
		t.Fatalf("fallback_from=%q, want %q", got.FallbackFrom, missingNested)
	}

	// Passing a file path with fallback=0 returns 400; with fallback=1 falls back to parent dir.
	filePath := filepath.Join(mediaDir, "regular.txt")
	if err := os.WriteFile(filePath, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/local/dirs?path="+url.QueryEscape(filePath), nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("file path fallback=0 status=%d body=%s, want 400", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/local/dirs?path="+url.QueryEscape(filePath)+"&fallback=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("file path fallback=1 status=%d body=%s, want 200", resp.StatusCode, raw)
	}
	got = decodeLocalDirList(t, raw)
	if got.Current != filepath.Clean(mediaDir) || got.FallbackFrom != filePath {
		t.Fatalf("file path fallback got current=%q fallback_from=%q", got.Current, got.FallbackFrom)
	}

	// Relative path rejected when fallback=0, falls back to root when fallback=1.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/local/dirs?path="+url.QueryEscape("relative/path"), nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("relative path fallback=0 status=%d body=%s, want 400", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/local/dirs?path="+url.QueryEscape("../escape"), nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("relative .. path fallback=0 status=%d body=%s, want 400", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/local/dirs?path="+url.QueryEscape("relative/path")+"&fallback=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("relative path fallback=1 status=%d body=%s, want 200", resp.StatusCode, raw)
	}
	got = decodeLocalDirList(t, raw)
	if !got.IsRoot || got.FallbackFrom != "relative/path" {
		t.Fatalf("relative path fallback=1 got is_root=%v fallback_from=%q", got.IsRoot, got.FallbackFrom)
	}
}

func TestLocalDirsForbiddenTargetsAndDataDirProtection(t *testing.T) {
	env, baseDir, dataDir, mediaDir := setupLocalDirsTestEnv(t)
	env.login(t, "secret")

	subDataDir := filepath.Join(dataDir, "sub")
	if err := os.MkdirAll(subDataDir, 0o755); err != nil {
		t.Fatal(err)
	}

	forbiddenTargets := []string{
		"/etc",
		"/etc/nonexistent",
		"/proc",
		"/sys",
		"/dev",
		"/var/run",
		dataDir,
		subDataDir,
		filepath.Join(dataDir, "does-not-exist"),
	}

	// Optional symlink pointing into dataDir (also must be blocked even with fallback=1).
	symlinkToData := filepath.Join(mediaDir, "link_to_data")
	symlinkCreated := os.Symlink(dataDir, symlinkToData) == nil
	if symlinkCreated {
		forbiddenTargets = append(forbiddenTargets, symlinkToData, filepath.Join(symlinkToData, "sub"))
	}

	for _, target := range forbiddenTargets {
		for _, fb := range []string{"0", "1"} {
			resp, raw := env.doJSON(t, http.MethodGet, "/api/local/dirs?path="+url.QueryEscape(target)+"&fallback="+fb, nil)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("GET /api/local/dirs path=%q fallback=%s status=%d body=%s, want 400", target, fb, resp.StatusCode, raw)
			}
		}
	}

	// If symlink was created inside mediaDir, listing mediaDir MUST hide link_to_data.
	if symlinkCreated {
		resp, raw := env.doJSON(t, http.MethodGet, "/api/local/dirs?path="+url.QueryEscape(mediaDir), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET mediaDir status=%d body=%s", resp.StatusCode, raw)
		}
		got := decodeLocalDirList(t, raw)
		for _, item := range got.Items {
			if item.Name == "link_to_data" {
				t.Fatalf("symlink pointing into dataDir must be hidden from listing: %+v", item)
			}
		}
	}

	// Listing the parent of dataDir (baseDir) MUST succeed, hide dataDir from items, and set can_select=false.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/local/dirs?path="+url.QueryEscape(baseDir), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET parent of dataDir status=%d body=%s, want 200", resp.StatusCode, raw)
	}
	got := decodeLocalDirList(t, raw)
	if got.CanSelect {
		t.Fatalf("parent of dataDir must have can_select=false, got true")
	}
	if got.SelectDisabledReason == "" {
		t.Fatalf("parent of dataDir must include select_disabled_reason")
	}
	if !got.CanMkdir {
		t.Fatalf("parent of dataDir should allow can_mkdir=true for creating sibling dirs")
	}
	foundMedia := false
	for _, item := range got.Items {
		if item.Name == "data" {
			t.Fatalf("dataDir must be hidden when listing its parent: %+v", item)
		}
		if item.Name == "media" {
			foundMedia = true
			if !item.Selectable {
				t.Fatalf("sibling dir media should be selectable=true")
			}
		}
	}
	if !foundMedia {
		t.Fatalf("expected sibling dir media in parent listing, got %+v", got.Items)
	}
}

func TestLocalDirsCreateValidationAndSecurity(t *testing.T) {
	env, _, dataDir, mediaDir := setupLocalDirsTestEnv(t)
	env.login(t, "secret")

	// 1. Valid single directory creation.
	resp, raw := env.doJSON(t, http.MethodPost, "/api/local/dirs", map[string]any{
		"parent": mediaDir,
		"name":   "STRM_Output",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/local/dirs valid status=%d body=%s, want 200", resp.StatusCode, raw)
	}
	var created localDirCreateResponse
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("unmarshal create response: %v", err)
	}
	wantPath := filepath.Join(filepath.Clean(mediaDir), "STRM_Output")
	if created.Path != wantPath || created.Name != "STRM_Output" || !created.Selectable {
		t.Fatalf("unexpected create response: %+v (want path=%q)", created, wantPath)
	}
	if st, err := os.Stat(wantPath); err != nil || !st.IsDir() {
		t.Fatalf("created directory missing on disk: err=%v", err)
	}

	// 2. Duplicate directory -> 409 Conflict.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/local/dirs", map[string]any{
		"parent": mediaDir,
		"name":   "STRM_Output",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate dir status=%d body=%s, want 409", resp.StatusCode, raw)
	}

	// 3. Conflict with existing regular file -> 409 Conflict.
	if err := os.WriteFile(filepath.Join(mediaDir, "occupied"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/local/dirs", map[string]any{
		"parent": mediaDir,
		"name":   "occupied",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("file conflict status=%d body=%s, want 409", resp.StatusCode, raw)
	}

	// 4. Invalid names -> 400 Bad Request.
	for _, badName := range []string{
		"",
		"   ",
		".",
		"..",
		"a/b",
		`a\b`,
		"bad\x00name",
		"bad\nname",
		"bad\x01ctrl",
		"bad:name",
		"bad*name",
		"bad?name",
		"bad<name>",
		`bad"name`,
		"bad|name",
	} {
		resp, raw = env.doJSON(t, http.MethodPost, "/api/local/dirs", map[string]any{
			"parent": mediaDir,
			"name":   badName,
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("bad name %q status=%d body=%s, want 400", badName, resp.StatusCode, raw)
		}
	}

	// 5. Creating inside dataDir, /etc, relative parent, or nonexistent parent -> 400 Bad Request.
	for _, badParent := range []string{
		"",
		"relative/parent",
		filepath.Join(mediaDir, "missing_parent"),
		dataDir,
		"/etc",
		"/proc",
	} {
		resp, raw = env.doJSON(t, http.MethodPost, "/api/local/dirs", map[string]any{
			"parent": badParent,
			"name":   "child",
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("bad parent %q status=%d body=%s, want 400", badParent, resp.StatusCode, raw)
		}
	}

	// Symlink parent pointing into dataDir -> 400 Bad Request.
	symlinkParent := filepath.Join(mediaDir, "sym_data")
	if os.Symlink(dataDir, symlinkParent) == nil {
		resp, raw = env.doJSON(t, http.MethodPost, "/api/local/dirs", map[string]any{
			"parent": symlinkParent,
			"name":   "injected",
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("symlink parent into dataDir status=%d body=%s, want 400", resp.StatusCode, raw)
		}
	}
}

func TestLocalDirsEmptyPathRootBehavior(t *testing.T) {
	env, _, _, _ := setupLocalDirsTestEnv(t)
	env.login(t, "secret")

	resp, raw := env.doJSON(t, http.MethodGet, "/api/local/dirs", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/local/dirs (empty path) status=%d body=%s", resp.StatusCode, raw)
	}
	got := decodeLocalDirList(t, raw)

	if !got.IsRoot {
		t.Fatalf("empty path must have is_root=true")
	}
	if got.CanSelect {
		t.Fatalf("root listing must have can_select=false")
	}
	if got.SelectDisabledReason == "" {
		t.Fatalf("root listing must provide select_disabled_reason")
	}

	if runtime.GOOS == "windows" {
		if got.Current != "" || got.Parent != "" {
			t.Fatalf("windows virtual drive root want current=\"\" parent=\"\", got current=%q parent=%q", got.Current, got.Parent)
		}
		if got.CanMkdir {
			t.Fatalf("windows virtual drive root must have can_mkdir=false")
		}
		if len(got.Items) == 0 {
			t.Fatalf("expected at least one Windows drive root")
		}
		for _, item := range got.Items {
			if item.Selectable {
				t.Fatalf("drive root %+v must have selectable=false", item)
			}
			if !isWindowsDriveRootSyntax(item.Path) {
				t.Fatalf("unexpected drive root path %q", item.Path)
			}
		}

		// Browsing a concrete Windows drive root (e.g. C:\) should return parent="" and is_root=false.
		drivePath := got.Items[0].Path
		resp, raw = env.doJSON(t, http.MethodGet, "/api/local/dirs?path="+url.QueryEscape(drivePath), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET drive root %q status=%d body=%s", drivePath, resp.StatusCode, raw)
		}
		driveRes := decodeLocalDirList(t, raw)
		if driveRes.Current != drivePath || driveRes.Parent != "" || driveRes.IsRoot {
			t.Fatalf("drive root %q got current=%q parent=%q is_root=%v", drivePath, driveRes.Current, driveRes.Parent, driveRes.IsRoot)
		}
		if driveRes.CanSelect || !driveRes.CanMkdir {
			t.Fatalf("drive root %q got can_select=%v can_mkdir=%v, want false/true", drivePath, driveRes.CanSelect, driveRes.CanMkdir)
		}
	} else {
		if got.Current != "/" || got.Parent != "" {
			t.Fatalf("posix root want current=\"/\" parent=\"\", got current=%q parent=%q", got.Current, got.Parent)
		}
		if !got.CanMkdir {
			t.Fatalf("posix root should have can_mkdir=true")
		}
		for _, item := range got.Items {
			if item.Name == "etc" || item.Name == "proc" || item.Name == "sys" || item.Name == "dev" {
				t.Fatalf("forbidden POSIX system dir %q must be hidden from / listing", item.Name)
			}
		}
	}
}
