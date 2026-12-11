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

	ts := httptest.NewServer(srv)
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
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/offline/tasks status = %d, want 401", resp.StatusCode)
	}
	env.login(t, "secret")

	// Unconfigured storage -> HTTP 200 with supported=false, configured=false, tasks=[].
	resp, raw := env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unconfigured GET /api/offline/tasks status = %d, body=%s", resp.StatusCode, raw)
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
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/offline/tasks", map[string]any{
		"urls": []string{"https://example.com/a.mp4"},
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unconfigured POST /api/offline/tasks status = %d, want 400", resp.StatusCode)
	}
	if resp, _ := env.doJSON(t, http.MethodDelete, "/api/offline/tasks?hash=h1", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unconfigured DELETE /api/offline/tasks status = %d, want 400", resp.StatusCode)
	}

	// Configured credentials but storage client does not implement OfflineClient -> HTTP 200 supported=false, configured=true.
	configureStorage(t, env.testEnv, map[string]any{
		"mixed_inbox": "/inbox/mixed",
		"jav_inbox":   "/inbox/jav",
	})
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unsupported GET /api/offline/tasks status = %d, body=%s", resp.StatusCode, raw)
	}
	body = decodeMap(t, raw)
	if body["supported"] != false || body["configured"] != true {
		t.Fatalf("expected supported=false configured=true, got %s", raw)
	}
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/offline/tasks", map[string]any{
		"urls": []string{"https://example.com/a.mp4"},
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unsupported POST /api/offline/tasks status = %d, want 400", resp.StatusCode)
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

	// 1. GET /api/offline/tasks returns tasks, targets, quota, and NO speed/peers.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/offline/tasks status = %d, body=%s", resp.StatusCode, raw)
	}
	listed := decodeMap(t, raw)
	if listed["supported"] != true || listed["configured"] != true || listed["backend"] != "115" {
		t.Fatalf("unexpected GET /api/offline/tasks meta: %s", raw)
	}
	if int(listed["quota_total"].(float64)) != 200 || int(listed["quota_remain"].(float64)) != 175 {
		t.Fatalf("unexpected quota: %s", raw)
	}
	taskMap := listed["tasks"].([]any)[0].(map[string]any)
	for _, forbidden := range []string{"speed", "peers"} {
		if _, ok := taskMap[forbidden]; ok {
			t.Fatalf("GET /api/offline/tasks task must not contain %q: %s", forbidden, raw)
		}
	}

	// 2. POST /api/offline/tasks with empty JSON payload -> 400.
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/offline/tasks", map[string]any{
		"urls":       []string{"  ", ""},
		"target_dir": "/inbox/jav",
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty POST /api/offline/tasks status = %d, want 400", resp.StatusCode)
	}

	// 3. POST /api/offline/tasks with application/json (deduplicates URLs).
	resp, raw = env.doJSON(t, http.MethodPost, "/api/offline/tasks", map[string]any{
		"urls": []string{
			"https://example.com/a.mp4",
			"https://example.com/a.mp4",
			"magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
		},
		"target_dir": "/inbox/jav",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("JSON POST /api/offline/tasks status = %d, body=%s", resp.StatusCode, raw)
	}
	addResp := decodeMap(t, raw)
	if addResp["ok"] != true || int(addResp["submitted"].(float64)) != 2 {
		t.Fatalf("unexpected JSON POST response: %s", raw)
	}
	if torrents, ok := addResp["torrents"].([]any); !ok || len(torrents) != 0 {
		t.Fatalf("expected empty torrents array, got %v", addResp["torrents"])
	}

	// 4. POST /api/offline/tasks with multipart/form-data (.torrent via torrents & files + text urls dedup).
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

	req, err := http.NewRequest(http.MethodPost, env.offlineTS.URL+"/api/offline/tasks", &mpBuf)
	if err != nil {
		t.Fatalf("NewRequest error = %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	mpHTTPResp, err := env.client.Do(req)
	if err != nil {
		t.Fatalf("multipart POST /api/offline/tasks error = %v", err)
	}
	mpRaw, _ := io.ReadAll(mpHTTPResp.Body)
	_ = mpHTTPResp.Body.Close()
	if mpHTTPResp.StatusCode != http.StatusOK {
		t.Fatalf("multipart POST /api/offline/tasks status = %d, body=%s", mpHTTPResp.StatusCode, mpRaw)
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

	// 5. POST /api/offline/tasks with corrupted .torrent -> HTTP 400.
	var badBuf bytes.Buffer
	badW := multipart.NewWriter(&badBuf)
	badFile, _ := badW.CreateFormFile("torrents", "bad.torrent")
	_, _ = badFile.Write([]byte("not-valid-bencode"))
	_ = badW.Close()
	badReq, _ := http.NewRequest(http.MethodPost, env.offlineTS.URL+"/api/offline/tasks", &badBuf)
	badReq.Header.Set("Content-Type", badW.FormDataContentType())
	badResp, err := env.client.Do(badReq)
	if err != nil {
		t.Fatalf("bad multipart error = %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("corrupted torrent status = %d, want 400", badResp.StatusCode)
	}

	// 6. DELETE /api/offline/tasks: missing params -> 400, invalid scope -> 400.
	if resp, _ := env.doJSON(t, http.MethodDelete, "/api/offline/tasks", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty DELETE /api/offline/tasks status = %d, want 400", resp.StatusCode)
	}
	if resp, _ := env.doJSON(t, http.MethodDelete, "/api/offline/tasks?scope=bogus", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid scope DELETE /api/offline/tasks status = %d, want 400", resp.StatusCode)
	}

	// 7. DELETE /api/offline/tasks?hash=h1,h2&delete_files=1
	resp, raw = env.doJSON(t, http.MethodDelete, "/api/offline/tasks?hash=h1,h2&delete_files=1", nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true {
		t.Fatalf("DELETE by hash failed: status=%d body=%s", resp.StatusCode, raw)
	}
	mock.mu.Lock()
	delCall := mock.deleteCalls[len(mock.deleteCalls)-1]
	mock.mu.Unlock()
	if !delCall.DeleteFiles || len(delCall.Hashes) != 2 || delCall.Hashes[0] != "h1" || delCall.Hashes[1] != "h2" {
		t.Fatalf("unexpected deleteCall: %+v", delCall)
	}

	// 8. DELETE /api/offline/tasks?scope=done
	resp, raw = env.doJSON(t, http.MethodDelete, "/api/offline/tasks?scope=done", nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true {
		t.Fatalf("DELETE by scope failed: status=%d body=%s", resp.StatusCode, raw)
	}
	mock.mu.Lock()
	lastClear := mock.clearCalls[len(mock.clearCalls)-1]
	mock.mu.Unlock()
	if lastClear != "done" {
		t.Fatalf("clearCalls last = %q, want done", lastClear)
	}

	// 8b. DELETE /api/offline/tasks?hashes=h3,h4 (plural param variant without delete_files).
	resp, raw = env.doJSON(t, http.MethodDelete, "/api/offline/tasks?hashes=h3,h4", nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true {
		t.Fatalf("DELETE by hashes param failed: status=%d body=%s", resp.StatusCode, raw)
	}
	mock.mu.Lock()
	delPlural := mock.deleteCalls[len(mock.deleteCalls)-1]
	mock.mu.Unlock()
	if delPlural.DeleteFiles || len(delPlural.Hashes) != 2 || delPlural.Hashes[0] != "h3" || delPlural.Hashes[1] != "h4" {
		t.Fatalf("unexpected plural deleteCall: %+v", delPlural)
	}

	// 9. Backend error propagates as 502 and preserves targets/backend/configured.
	mock.mu.Lock()
	mock.listErr = errors.New("upstream timeout")
	mock.mu.Unlock()
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("upstream error GET /api/offline/tasks status = %d, want 502", resp.StatusCode)
	}
	errBody := decodeMap(t, raw)
	if errBody["backend"] != config.Backend115 || errBody["configured"] != true || errBody["error"] == "" {
		t.Fatalf("502 response missing metadata: %s", raw)
	}
	if targets, ok := errBody["targets"].([]any); !ok || len(targets) != 3 {
		t.Fatalf("502 response must include 3 targets: %s", raw)
	}
}

type apiMockCD2OfflineStorage struct {
	*apiMockOfflineStorage
	listInPathsCalls [][]string
	retryCalls       []storage.OfflineRetryParams
	retryErr         error
}

func (m *apiMockCD2OfflineStorage) ListOfflineTasksInPaths(ctx context.Context, candidatePaths []string) (storage.OfflineListResult, error) {
	m.mu.Lock()
	m.listInPathsCalls = append(m.listInPathsCalls, append([]string(nil), candidatePaths...))
	m.mu.Unlock()
	return m.ListOfflineTasks(ctx)
}

func (m *apiMockCD2OfflineStorage) RestartOfflineTask(ctx context.Context, params storage.OfflineRetryParams) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.retryCalls = append(m.retryCalls, params)
	return m.retryErr
}

func TestOfflineCD2PathsFallbackAndRetry(t *testing.T) {
	base := &apiMockOfflineStorage{
		apiMockStorage: newAPIMockStorage(),
		backendName:    config.BackendCD2,
		listResult: storage.OfflineListResult{
			Backend:     config.BackendCD2,
			QuotaTotal:  80,
			QuotaRemain: 60,
			Quota:       &storage.OfflineQuota{Total: 80, Used: 20, Left: 60},
			Tasks: []storage.OfflineTask{
				{
					InfoHash:       "h-fail",
					Name:           "broken.mp4",
					Status:         3,
					StatusText:     storage.OfflineStatusFailed,
					URL:            "magnet:?xt=urn:btih:h-fail",
					CloudName:      "115",
					CloudAccountID: "u1",
					ParentID:       "p1",
					SavePath:       "/115/jav",
				},
			},
		},
		addHashes: []string{"h-ok"},
	}
	mock := &apiMockCD2OfflineStorage{apiMockOfflineStorage: base}
	env := setupOfflineTestEnv(t, mock)

	// Retry endpoint requires auth.
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/offline/tasks/retry", map[string]any{"info_hash": "h"}); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /api/offline/tasks/retry status = %d, want 401", resp.StatusCode)
	}
	env.login(t, "secret")

	// Configure CD2 with only jav_inbox and cn_inbox (no mixed_inbox) to test ordered fallback.
	configureStorage(t, env.testEnv, map[string]any{
		"backend":     config.BackendCD2,
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
		"mixed_inbox": "",
		"jav_inbox":   "/115/jav",
		"cn_inbox":    "/115/cn",
	})

	// 1. GET passes configured candidate paths to ListOfflineTasksInPaths and exposes quota + CD2 fields.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/offline/tasks status = %d, body=%s", resp.StatusCode, raw)
	}
	listed := decodeMap(t, raw)
	quotaObj, ok := listed["quota"].(map[string]any)
	if !ok || int(quotaObj["total"].(float64)) != 80 || int(quotaObj["used"].(float64)) != 20 || int(quotaObj["left"].(float64)) != 60 {
		t.Fatalf("unexpected quota object: %s", raw)
	}
	mock.mu.Lock()
	pathsCalled := mock.listInPathsCalls[0]
	mock.mu.Unlock()
	if len(pathsCalled) != 2 || pathsCalled[0] != "/115/jav" || pathsCalled[1] != "/115/cn" {
		t.Fatalf("unexpected candidatePaths: %v", pathsCalled)
	}

	// 2. POST with empty or "/" target_dir falls back to first configured inbox (/115/jav).
	for _, target := range []string{"", "/", "//"} {
		resp, raw = env.doJSON(t, http.MethodPost, "/api/offline/tasks", map[string]any{
			"urls":       []string{"https://example.com/a.mp4"},
			"target_dir": target,
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST fallback target=%q status=%d body=%s", target, resp.StatusCode, raw)
		}
		mock.mu.Lock()
		lastCall := mock.addCalls[len(mock.addCalls)-1]
		mock.mu.Unlock()
		if lastCall.TargetDir != "/115/jav" {
			t.Fatalf("target=%q fell back to %q, want /115/jav", target, lastCall.TargetDir)
		}
	}

	// 3. POST retry forwards all fields and succeeds.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/offline/tasks/retry", map[string]any{
		"info_hash":        "h-fail",
		"url":              "magnet:?xt=urn:btih:h-fail",
		"save_path":        "/115/jav",
		"cloud_name":       "115",
		"cloud_account_id": "u1",
		"parent_id":        "p1",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true {
		t.Fatalf("POST /api/offline/tasks/retry failed: status=%d body=%s", resp.StatusCode, raw)
	}
	mock.mu.Lock()
	rc := mock.retryCalls[0]
	mock.mu.Unlock()
	if rc.InfoHash != "h-fail" || rc.CloudName != "115" || rc.CloudAccountID != "u1" || rc.ParentID != "p1" || rc.SavePath != "/115/jav" {
		t.Fatalf("unexpected retry params: %+v", rc)
	}

	// 4. Retry missing hash/url -> 400; upstream retry error -> 502.
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/offline/tasks/retry", map[string]any{}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty retry status = %d, want 400", resp.StatusCode)
	}
	mock.mu.Lock()
	mock.retryErr = errors.New("cd2 retry failed")
	mock.mu.Unlock()
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/offline/tasks/retry", map[string]any{"info_hash": "h-fail"}); resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("upstream retry error status = %d, want 502", resp.StatusCode)
	}

	// 5. POST with empty target_dir when ALL inboxes unconfigured -> 400.
	configureStorage(t, env.testEnv, map[string]any{
		"mixed_inbox": "",
		"jav_inbox":   "",
		"cn_inbox":    "",
	})
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/offline/tasks", map[string]any{
		"urls":       []string{"https://example.com/a.mp4"},
		"target_dir": "/",
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("all-unconfigured root target status = %d, want 400", resp.StatusCode)
	}

	// 6. 115 backend (non-OfflineRetryClient) returns 400 on /retry.
	env115 := setupOfflineTestEnv(t, &apiMockOfflineStorage{
		apiMockStorage: newAPIMockStorage(),
		backendName:    config.Backend115,
	})
	env115.login(t, "secret")
	configureStorage(t, env115.testEnv, map[string]any{
		"backend":     config.Backend115,
		"cookies_115": "UID=1_A1_1; CID=c; SEID=s",
	})
	if resp, _ := env115.doJSON(t, http.MethodPost, "/api/offline/tasks/retry", map[string]any{"info_hash": "h1"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("115 retry status = %d, want 400", resp.StatusCode)
	}
}

type blockingCD2OfflineStorage struct {
	*apiMockCD2OfflineStorage
	callCount int
	started   chan struct{}
	release   chan struct{}
}

func (m *blockingCD2OfflineStorage) ListOfflineTasksInPaths(ctx context.Context, candidatePaths []string) (storage.OfflineListResult, error) {
	m.mu.Lock()
	m.callCount++
	n := m.callCount
	started := m.started
	release := m.release
	m.mu.Unlock()

	if n == 1 && started != nil {
		close(started)
	}
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return storage.OfflineListResult{}, ctx.Err()
		}
	}
	return m.apiMockCD2OfflineStorage.ListOfflineTasksInPaths(ctx, candidatePaths)
}

func TestOfflineCacheSingleflightForceAndInvalidation(t *testing.T) {
	base := &apiMockOfflineStorage{
		apiMockStorage: newAPIMockStorage(),
		backendName:    config.BackendCD2,
		listResult: storage.OfflineListResult{
			Backend: config.BackendCD2,
			Tasks: []storage.OfflineTask{
				{InfoHash: "h1", Name: "movie.mp4", Status: 1, StatusText: storage.OfflineStatusRunning},
			},
		},
		addHashes: []string{"h-new"},
	}
	cd2 := &apiMockCD2OfflineStorage{apiMockOfflineStorage: base}
	mock := &blockingCD2OfflineStorage{
		apiMockCD2OfflineStorage: cd2,
		started:                  make(chan struct{}),
		release:                  make(chan struct{}),
	}
	env := setupOfflineTestEnv(t, mock)
	env.login(t, "secret")
	configureStorage(t, env.testEnv, map[string]any{
		"backend":     config.BackendCD2,
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok-1",
		"mixed_inbox": "/115/mixed",
	})

	// 1. Concurrent requests coalesce via singleflight into a single upstream call.
	const workers = 5
	var wg sync.WaitGroup
	statuses := make([]int, workers)
	wg.Add(workers)

	// Start first request to hit the blocking gate.
	go func() {
		defer wg.Done()
		resp, _ := env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
		statuses[0] = resp.StatusCode
	}()
	<-mock.started

	// Launch remaining concurrent requests while flight #1 is still in progress.
	for i := 1; i < workers; i++ {
		idx := i
		go func() {
			defer wg.Done()
			resp, _ := env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
			statuses[idx] = resp.StatusCode
		}()
	}
	// Give goroutines a moment to enter singleflight wait, then release.
	time.Sleep(30 * time.Millisecond)
	close(mock.release)
	wg.Wait()

	for i, st := range statuses {
		if st != http.StatusOK {
			t.Fatalf("concurrent worker %d status = %d, want 200", i, st)
		}
	}
	mock.mu.Lock()
	mock.release = nil
	mock.started = nil
	callsAfterConcurrent := mock.callCount
	mock.mu.Unlock()
	if callsAfterConcurrent != 1 {
		t.Fatalf("expected singleflight to coalesce into 1 upstream call, got %d", callsAfterConcurrent)
	}

	// 2. Subsequent non-force GET hits 30s TTL cache (0 new upstream calls).
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("cached GET status = %d, want 200", resp.StatusCode)
	}
	mock.mu.Lock()
	if mock.callCount != 1 {
		t.Fatalf("expected cache hit (callCount=1), got %d", mock.callCount)
	}
	mock.mu.Unlock()

	// 3. ?force=1 bypasses cache.
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/offline/tasks?force=1", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("force GET status = %d, want 200", resp.StatusCode)
	}
	mock.mu.Lock()
	if mock.callCount != 2 {
		t.Fatalf("expected ?force=1 to bypass cache (callCount=2), got %d", mock.callCount)
	}
	mock.mu.Unlock()

	// 4. Add / Retry / Delete invalidate cache.
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/offline/tasks", map[string]any{
		"urls": []string{"https://example.com/a.mp4"},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("POST add status = %d", resp.StatusCode)
	}
	_, _ = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	mock.mu.Lock()
	if mock.callCount != 3 {
		t.Fatalf("expected Add to invalidate cache (callCount=3), got %d", mock.callCount)
	}
	mock.mu.Unlock()

	if resp, _ := env.doJSON(t, http.MethodPost, "/api/offline/tasks/retry", map[string]any{
		"info_hash": "h1",
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("POST retry status = %d", resp.StatusCode)
	}
	_, _ = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	mock.mu.Lock()
	if mock.callCount != 4 {
		t.Fatalf("expected Retry to invalidate cache (callCount=4), got %d", mock.callCount)
	}
	mock.mu.Unlock()

	if resp, _ := env.doJSON(t, http.MethodDelete, "/api/offline/tasks?hash=h1", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE status = %d", resp.StatusCode)
	}
	_, _ = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	mock.mu.Lock()
	if mock.callCount != 5 {
		t.Fatalf("expected Delete to invalidate cache (callCount=5), got %d", mock.callCount)
	}
	mock.mu.Unlock()

	// 5. Config change misses old cache naturally.
	configureStorage(t, env.testEnv, map[string]any{
		"cd2_token": "tok-2",
	})
	_, _ = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	mock.mu.Lock()
	if mock.callCount != 6 {
		t.Fatalf("expected config fingerprint change to miss cache (callCount=6), got %d", mock.callCount)
	}
	mock.mu.Unlock()

	// 6. Upstream errors on a cache miss are NOT cached.
	configureStorage(t, env.testEnv, map[string]any{
		"cd2_token": "tok-3",
	})
	mock.mu.Lock()
	base.listErr = errors.New("upstream 502")
	mock.mu.Unlock()
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil); resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 on upstream error, got %d", resp.StatusCode)
	}
	mock.mu.Lock()
	base.listErr = nil
	mock.mu.Unlock()
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("expected recovery after uncached error, got %d", resp.StatusCode)
	}
	mock.mu.Lock()
	if mock.callCount != 8 {
		t.Fatalf("expected uncached error not to pollute cache (callCount=8), got %d", mock.callCount)
	}
	mock.mu.Unlock()
}
