package api

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/go-chi/chi/v5"
)

type apiMockOfflineStorage struct {
	*apiMockStorage

	mu          sync.Mutex
	backendName string
	listResult  storage.OfflineListResult
	listErr     error
	addCalls    []mockAddOfflineCall
	addHashes   []string
	addErr      error
	deleteCalls []mockDeleteOfflineCall
	deleteErr   error
	clearCalls  []string
	clearErr    error
}

type mockAddOfflineCall struct {
	URLs      []string
	TargetDir string
}

type mockDeleteOfflineCall struct {
	Hashes      []string
	DeleteFiles bool
}

func (m *apiMockOfflineStorage) BackendName() string {
	if m.backendName != "" {
		return m.backendName
	}
	return config.BackendCD2
}

func (m *apiMockOfflineStorage) ListOfflineTasks(ctx context.Context) (storage.OfflineListResult, error) {
	if err := ctx.Err(); err != nil {
		return storage.OfflineListResult{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.listErr != nil {
		return storage.OfflineListResult{}, m.listErr
	}
	return m.listResult, nil
}

func (m *apiMockOfflineStorage) AddOfflineURLs(ctx context.Context, urls []string, targetDirRef string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.addCalls = append(m.addCalls, mockAddOfflineCall{
		URLs:      append([]string(nil), urls...),
		TargetDir: targetDirRef,
	})
	if m.addErr != nil {
		return nil, m.addErr
	}
	return append([]string(nil), m.addHashes...), nil
}

func (m *apiMockOfflineStorage) DeleteOfflineTasks(ctx context.Context, hashes []string, deleteFiles bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deleteCalls = append(m.deleteCalls, mockDeleteOfflineCall{
		Hashes:      append([]string(nil), hashes...),
		DeleteFiles: deleteFiles,
	})
	return m.deleteErr
}

func (m *apiMockOfflineStorage) ClearOfflineTasks(ctx context.Context, scope string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clearCalls = append(m.clearCalls, scope)
	return m.clearErr
}

type offlineTestEnv struct {
	*testEnv
	offlineTS *httptest.Server
}

func setupOfflineTestEnv(t *testing.T, storageClient storage.Client) *offlineTestEnv {
	t.Helper()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatalf("db.Open error = %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) {
			return storageClient, nil
		}),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatalf("NewServer error = %v", err)
	}

	r := chi.NewRouter()
	r.Post("/api/auth/login", srv.handleLogin)
	r.Group(func(priv chi.Router) {
		priv.Use(srv.auth.RequireAuth)
		priv.Put("/api/config", srv.handleUpdateConfig)
		priv.Get("/api/offline", srv.handleListOfflineTasks)
		priv.Post("/api/offline", srv.handleAddOfflineTasks)
		priv.Delete("/api/offline", srv.handleDeleteOfflineTasks)
	})

	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	baseEnv := &testEnv{
		db:     database,
		srv:    srv,
		httpTS: ts,
		client: &http.Client{Jar: jar, Timeout: 5 * time.Second},
	}
	return &offlineTestEnv{testEnv: baseEnv, offlineTS: ts}
}

func makeTestTorrent(t *testing.T, name string) (data []byte, infoHash string) {
	t.Helper()
	rawInfo := fmt.Sprintf("d6:lengthi4096e4:name%d:%se", len(name), name)
	sum := sha1.Sum([]byte(rawInfo))
	infoHash = hex.EncodeToString(sum[:])
	data = []byte("d4:info" + rawInfo + "e")
	return data, infoHash
}

func TestOfflineUnconfiguredAndUnsupportedGracefulDegradation(t *testing.T) {
	// 1. Storage client without OfflineClient support (apiMockStorage).
	plainStorage := newAPIMockStorage()
	env := setupOfflineTestEnv(t, plainStorage)

	// Requires auth first.
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/offline", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/offline status = %d, want 401", resp.StatusCode)
	}
	env.login(t, "secret")

	// Unconfigured storage -> HTTP 200 with supported=false, configured=false, tasks=[].
	resp, raw := env.doJSON(t, http.MethodGet, "/api/offline", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unconfigured GET /api/offline status = %d, body=%s", resp.StatusCode, raw)
	}
	body := decodeMap(t, raw)
	if body["supported"] != false || body["configured"] != false {
		t.Fatalf("expected supported=false configured=false, got %s", raw)
	}
	if tasks, ok := body["tasks"].([]any); !ok || len(tasks) != 0 {
		t.Fatalf("expected tasks=[], got %v", body["tasks"])
	}
	if targets, ok := body["targets"].([]any); !ok || len(targets) != 3 {
		t.Fatalf("expected 3 targets, got %v", body["targets"])
	}

	// Unconfigured POST / DELETE -> HTTP 400.
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/offline", map[string]any{
		"urls": []string{"https://example.com/a.mp4"},
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unconfigured POST /api/offline status = %d, want 400", resp.StatusCode)
	}
	if resp, _ := env.doJSON(t, http.MethodDelete, "/api/offline?hash=h1", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unconfigured DELETE /api/offline status = %d, want 400", resp.StatusCode)
	}

	// Configured credentials but storage client does not implement OfflineClient -> HTTP 200 supported=false, configured=true.
	configureStorage(t, env.testEnv, map[string]any{
		"mixed_inbox": "/inbox/mixed",
		"jav_inbox":   "/inbox/jav",
	})
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unsupported GET /api/offline status = %d, body=%s", resp.StatusCode, raw)
	}
	body = decodeMap(t, raw)
	if body["supported"] != false || body["configured"] != true {
		t.Fatalf("expected supported=false configured=true, got %s", raw)
	}
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/offline", map[string]any{
		"urls": []string{"https://example.com/a.mp4"},
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unsupported POST /api/offline status = %d, want 400", resp.StatusCode)
	}
}

func TestOfflineEndpointsListAddJSONMultipartAndDelete(t *testing.T) {
	mock := &apiMockOfflineStorage{
		apiMockStorage: newAPIMockStorage(),
		backendName:    config.Backend115,
		listResult: storage.OfflineListResult{
			Backend:     config.Backend115,
			QuotaTotal:  200,
			QuotaRemain: 175,
			Tasks: []storage.OfflineTask{
				{
					InfoHash:   "h1",
					Name:       "SSIS-001.mp4",
					Size:       1024000,
					Status:     1,
					StatusText: storage.OfflineStatusRunning,
					Percent:    62.5,
					URL:        "magnet:?xt=urn:btih:h1",
					DirID:      "777",
					AddTime:    1700000000,
					UpdateTime: 1700000100,
				},
			},
		},
		addHashes: []string{"h-new-1", "h-new-2"},
	}
	env := setupOfflineTestEnv(t, mock)
	env.login(t, "secret")
	configureStorage(t, env.testEnv, map[string]any{
		"backend":     config.Backend115,
		"cookies_115": "UID=1001_A1_1; CID=c1; SEID=s1",
		"mixed_inbox": "/inbox/mixed",
		"jav_inbox":   "/inbox/jav",
		"cn_inbox":    "/inbox/cn",
	})

	// 1. GET /api/offline returns tasks, targets, quota, and NO speed/peers.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/offline", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/offline status = %d, body=%s", resp.StatusCode, raw)
	}
	listed := decodeMap(t, raw)
	if listed["supported"] != true || listed["configured"] != true || listed["backend"] != "115" {
		t.Fatalf("unexpected GET /api/offline meta: %s", raw)
	}
	if int(listed["quota_total"].(float64)) != 200 || int(listed["quota_remain"].(float64)) != 175 {
		t.Fatalf("unexpected quota: %s", raw)
	}
	taskMap := listed["tasks"].([]any)[0].(map[string]any)
	for _, forbidden := range []string{"speed", "peers"} {
		if _, ok := taskMap[forbidden]; ok {
			t.Fatalf("GET /api/offline task must not contain %q: %s", forbidden, raw)
		}
	}

	// 2. POST /api/offline with empty JSON payload -> 400.
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/offline", map[string]any{
		"urls":       []string{"  ", ""},
		"target_dir": "/inbox/jav",
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty POST /api/offline status = %d, want 400", resp.StatusCode)
	}

	// 3. POST /api/offline with application/json (deduplicates URLs).
	resp, raw = env.doJSON(t, http.MethodPost, "/api/offline", map[string]any{
		"urls": []string{
			"https://example.com/a.mp4",
			"https://example.com/a.mp4",
			"magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
		},
		"target_dir": "/inbox/jav",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("JSON POST /api/offline status = %d, body=%s", resp.StatusCode, raw)
	}
	addResp := decodeMap(t, raw)
	if addResp["ok"] != true || int(addResp["submitted"].(float64)) != 2 {
		t.Fatalf("unexpected JSON POST response: %s", raw)
	}
	if torrents, ok := addResp["torrents"].([]any); !ok || len(torrents) != 0 {
		t.Fatalf("expected empty torrents array, got %v", addResp["torrents"])
	}

	// 4. POST /api/offline with multipart/form-data (.torrent via torrents & files + text urls dedup).
	torrent1, hash1 := makeTestTorrent(t, "Movie One.mp4")
	torrent2, hash2 := makeTestTorrent(t, "Movie Two.mp4")

	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("target_dir", "/inbox/cn")
	// Duplicate of torrent1 magnet (uppercase) + extra http link.
	_ = mw.WriteField("urls", "magnet:?xt=urn:btih:"+strings.ToUpper(hash1)+"\ned2k://|file|a.mp4|10|abcd|/")
	fw1, _ := mw.CreateFormFile("torrents", "one.torrent")
	_, _ = fw1.Write(torrent1)
	fw2, _ := mw.CreateFormFile("files", "two.torrent")
	_, _ = fw2.Write(torrent2)
	_ = mw.Close()

	req, err := http.NewRequest(http.MethodPost, env.offlineTS.URL+"/api/offline", &mpBuf)
	if err != nil {
		t.Fatalf("NewRequest error = %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	mpHTTPResp, err := env.client.Do(req)
	if err != nil {
		t.Fatalf("multipart POST /api/offline error = %v", err)
	}
	mpRaw, _ := io.ReadAll(mpHTTPResp.Body)
	_ = mpHTTPResp.Body.Close()
	if mpHTTPResp.StatusCode != http.StatusOK {
		t.Fatalf("multipart POST /api/offline status = %d, body=%s", mpHTTPResp.StatusCode, mpRaw)
	}
	mpDecoded := decodeMap(t, mpRaw)
	// 1 uppercase magnet (deduped with torrent1), 1 ed2k, + torrent2 => 3 unique URLs submitted!
	if mpDecoded["ok"] != true || int(mpDecoded["submitted"].(float64)) != 3 {
		t.Fatalf("unexpected multipart submitted count: %s", mpRaw)
	}
	if len(mpDecoded["torrents"].([]any)) != 2 {
		t.Fatalf("expected 2 parsed torrents summary, got %s", mpRaw)
	}
	mock.mu.Lock()
	lastAdd := mock.addCalls[len(mock.addCalls)-1]
	mock.mu.Unlock()
	if lastAdd.TargetDir != "/inbox/cn" || len(lastAdd.URLs) != 3 {
		t.Fatalf("unexpected mock addCall: %+v (hash2=%s)", lastAdd, hash2)
	}

	// 5. POST /api/offline with corrupted .torrent -> HTTP 400.
	var badBuf bytes.Buffer
	badW := multipart.NewWriter(&badBuf)
	badFile, _ := badW.CreateFormFile("torrents", "bad.torrent")
	_, _ = badFile.Write([]byte("not-valid-bencode"))
	_ = badW.Close()
	badReq, _ := http.NewRequest(http.MethodPost, env.offlineTS.URL+"/api/offline", &badBuf)
	badReq.Header.Set("Content-Type", badW.FormDataContentType())
	badResp, err := env.client.Do(badReq)
	if err != nil {
		t.Fatalf("bad multipart error = %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("corrupted torrent status = %d, want 400", badResp.StatusCode)
	}

	// 6. DELETE /api/offline: missing params -> 400, invalid scope -> 400.
	if resp, _ := env.doJSON(t, http.MethodDelete, "/api/offline", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty DELETE /api/offline status = %d, want 400", resp.StatusCode)
	}
	if resp, _ := env.doJSON(t, http.MethodDelete, "/api/offline?scope=bogus", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid scope DELETE /api/offline status = %d, want 400", resp.StatusCode)
	}

	// 7. DELETE /api/offline?hash=h1,h2&delete_files=1
	resp, raw = env.doJSON(t, http.MethodDelete, "/api/offline?hash=h1,h2&delete_files=1", nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true {
		t.Fatalf("DELETE by hash failed: status=%d body=%s", resp.StatusCode, raw)
	}
	mock.mu.Lock()
	delCall := mock.deleteCalls[len(mock.deleteCalls)-1]
	mock.mu.Unlock()
	if !delCall.DeleteFiles || len(delCall.Hashes) != 2 || delCall.Hashes[0] != "h1" || delCall.Hashes[1] != "h2" {
		t.Fatalf("unexpected deleteCall: %+v", delCall)
	}

	// 8. DELETE /api/offline?scope=done
	resp, raw = env.doJSON(t, http.MethodDelete, "/api/offline?scope=done", nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true {
		t.Fatalf("DELETE by scope failed: status=%d body=%s", resp.StatusCode, raw)
	}
	mock.mu.Lock()
	lastClear := mock.clearCalls[len(mock.clearCalls)-1]
	mock.mu.Unlock()
	if lastClear != "done" {
		t.Fatalf("clearCalls last = %q, want done", lastClear)
	}

	// 8b. DELETE /api/offline?hashes=h3,h4 (plural param variant without delete_files).
	resp, raw = env.doJSON(t, http.MethodDelete, "/api/offline?hashes=h3,h4", nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true {
		t.Fatalf("DELETE by hashes param failed: status=%d body=%s", resp.StatusCode, raw)
	}
	mock.mu.Lock()
	delPlural := mock.deleteCalls[len(mock.deleteCalls)-1]
	mock.mu.Unlock()
	if delPlural.DeleteFiles || len(delPlural.Hashes) != 2 || delPlural.Hashes[0] != "h3" || delPlural.Hashes[1] != "h4" {
		t.Fatalf("unexpected plural deleteCall: %+v", delPlural)
	}

	// 9. Backend error propagates as 502.
	mock.mu.Lock()
	mock.listErr = errors.New("upstream timeout")
	mock.mu.Unlock()
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/offline", nil); resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("upstream error GET /api/offline status = %d, want 502", resp.StatusCode)
	}
}
