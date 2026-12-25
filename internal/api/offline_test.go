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
	listCalls   int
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
	m.listCalls++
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
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatalf("db.Open error = %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	var factoryCalls int
	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(config.AppConfig) (storage.Client, error) {
			factoryCalls++
			return plainStorage, nil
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
	env := &offlineTestEnv{
		testEnv: &testEnv{
			db:     database,
			srv:    srv,
			httpTS: ts,
			client: &http.Client{Jar: jar, Timeout: 5 * time.Second},
		},
		offlineTS: ts,
	}

	// Requires auth first.
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/offline/tasks status = %d, want 401", resp.StatusCode)
	}
	env.login(t, "secret")

	// Unconfigured storage -> HTTP 200 with supported=false, configured=false, tasks=[], 0 storage factory calls.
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
	if factoryCalls != 0 {
		t.Fatalf("unconfigured GET must make 0 storage factory calls, got %d", factoryCalls)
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

	// Configured credentials (CD2) -> default GET never constructs storage client (from_cache=true, supported=true).
	configureStorage(t, env.testEnv, map[string]any{
		"mixed_inbox": "/inbox/mixed",
		"jav_inbox":   "/inbox/jav",
	})
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default GET /api/offline/tasks status = %d, body=%s", resp.StatusCode, raw)
	}
	body = decodeMap(t, raw)
	if body["supported"] != true || body["configured"] != true || body["from_cache"] != true {
		t.Fatalf("expected supported=true configured=true from_cache=true before sync, got %s", raw)
	}
	if factoryCalls != 0 {
		t.Fatalf("default GET must make 0 storage factory calls, got %d", factoryCalls)
	}

	// Sync (?sync=1) discovers client does not implement OfflineClient and persists supported=false in snapshot.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks?sync=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unsupported sync GET /api/offline/tasks?sync=1 status = %d, body=%s", resp.StatusCode, raw)
	}
	body = decodeMap(t, raw)
	if body["supported"] != false || body["configured"] != true {
		t.Fatalf("expected supported=false configured=true after sync, got %s", raw)
	}
	if factoryCalls != 1 {
		t.Fatalf("expected 1 storage factory call on ?sync=1, got %d", factoryCalls)
	}

	// Subsequent default GET preserves snapshot's supported=false with 0 new factory calls.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cached unsupported GET /api/offline/tasks status = %d, body=%s", resp.StatusCode, raw)
	}
	body = decodeMap(t, raw)
	if body["supported"] != false || body["configured"] != true || body["from_cache"] != true {
		t.Fatalf("expected cached supported=false configured=true from_cache=true, got %s", raw)
	}
	if factoryCalls != 1 {
		t.Fatalf("cached GET must not invoke storage factory (got %d)", factoryCalls)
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

	// 1. Default GET /api/offline/tasks makes 0 upstream RPCs (from_cache=true, empty before sync).
	resp, raw := env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default GET /api/offline/tasks status = %d, body=%s", resp.StatusCode, raw)
	}
	defaultBody := decodeMap(t, raw)
	if defaultBody["from_cache"] != true || defaultBody["supported"] != true || defaultBody["configured"] != true {
		t.Fatalf("unexpected default GET meta: %s", raw)
	}
	mock.mu.Lock()
	if mock.listCalls != 0 {
		mock.mu.Unlock()
		t.Fatalf("expected 0 upstream calls on default GET, got %d", mock.listCalls)
	}
	mock.mu.Unlock()

	// 1b. GET /api/offline/tasks?sync=1 fetches upstream, sets synced_at & from_cache=false, and NO speed/peers.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks?sync=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/offline/tasks?sync=1 status = %d, body=%s", resp.StatusCode, raw)
	}
	listed := decodeMap(t, raw)
	if listed["supported"] != true || listed["configured"] != true || listed["backend"] != "115" {
		t.Fatalf("unexpected GET /api/offline/tasks?sync=1 meta: %s", raw)
	}
	if _, hasFromCache := listed["from_cache"]; hasFromCache && listed["from_cache"] != false {
		t.Fatalf("expected from_cache=false on sync, got %s", raw)
	}
	if syncedAt, ok := listed["synced_at"].(float64); !ok || syncedAt <= 0 {
		t.Fatalf("expected positive synced_at after sync, got %s", raw)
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
	mock.mu.Lock()
	if mock.listCalls != 1 {
		mock.mu.Unlock()
		t.Fatalf("expected 1 upstream call after ?sync=1, got %d", mock.listCalls)
	}
	mock.mu.Unlock()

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
	req.Header.Set("X-Requested-With", "KuraKeep")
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

	// 4b. Default GET after POST immediately surfaces newly submitted local tasks with 0 upstream RPCs.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET after POST status = %d, body=%s", resp.StatusCode, raw)
	}
	mock.mu.Lock()
	if mock.listCalls != 1 {
		mock.mu.Unlock()
		t.Fatalf("expected 0 new upstream calls on GET after POST, got listCalls=%d", mock.listCalls)
	}
	mock.mu.Unlock()
	afterAdd := decodeMap(t, raw)
	afterAddTasks := afterAdd["tasks"].([]any)
	if len(afterAddTasks) < 5 {
		t.Fatalf("expected snapshot task + 5 submitted tasks merged locally, got %d (%s)", len(afterAddTasks), raw)
	}
	foundTorrent2 := false
	for _, rawTask := range afterAddTasks {
		tm := rawTask.(map[string]any)
		if tm["info_hash"] == hash2 {
			foundTorrent2 = true
			if tm["name"] != "Movie Two.mp4" || tm["save_path"] != "/inbox/cn" || tm["status_text"] != storage.OfflineStatusRunning {
				t.Fatalf("unexpected local torrent task entry: %+v", tm)
			}
		}
	}
	if !foundTorrent2 {
		t.Fatalf("expected submitted torrent2 (%s) visible immediately in default GET: %s", hash2, raw)
	}

	// 5. POST /api/offline/tasks with corrupted .torrent -> HTTP 400.
	var badBuf bytes.Buffer
	badW := multipart.NewWriter(&badBuf)
	badFile, _ := badW.CreateFormFile("torrents", "bad.torrent")
	_, _ = badFile.Write([]byte("not-valid-bencode"))
	_ = badW.Close()
	badReq, _ := http.NewRequest(http.MethodPost, env.offlineTS.URL+"/api/offline/tasks", &badBuf)
	badReq.Header.Set("Content-Type", badW.FormDataContentType())
	badReq.Header.Set("X-Requested-With", "KuraKeep")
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

	// 9. Backend error on ?sync=1 propagates as 502 and preserves targets/backend/configured.
	mock.mu.Lock()
	mock.listErr = errors.New("upstream timeout")
	mock.mu.Unlock()
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks?sync=1", nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("upstream error GET /api/offline/tasks?sync=1 status = %d, want 502", resp.StatusCode)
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
	forceCalls       []bool
	setForceCalls    []bool
	retryCalls       []storage.OfflineRetryParams
	retryErr         error
}

func (m *apiMockCD2OfflineStorage) SetForceRefresh(force bool) {
	m.mu.Lock()
	m.setForceCalls = append(m.setForceCalls, force)
	m.mu.Unlock()
}

func (m *apiMockCD2OfflineStorage) ListOfflineTasksInPaths(ctx context.Context, candidatePaths []string) (storage.OfflineListResult, error) {
	m.mu.Lock()
	m.listInPathsCalls = append(m.listInPathsCalls, append([]string(nil), candidatePaths...))
	m.mu.Unlock()
	return m.ListOfflineTasks(ctx)
}

func (m *apiMockCD2OfflineStorage) ListOfflineTasksInPathsWithForce(ctx context.Context, candidatePaths []string, forceRefresh bool) (storage.OfflineListResult, error) {
	m.mu.Lock()
	m.forceCalls = append(m.forceCalls, forceRefresh)
	m.mu.Unlock()
	return m.ListOfflineTasksInPaths(ctx, candidatePaths)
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

	// 1. GET ?sync=1 passes configured candidate paths to ListOfflineTasksInPaths and exposes quota + CD2 fields.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/offline/tasks?sync=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/offline/tasks?sync=1 status = %d, body=%s", resp.StatusCode, raw)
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

	// 3. POST retry forwards all fields, succeeds, and updates local snapshot status to running.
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
	callsBeforeDefault := mock.listCalls
	mock.mu.Unlock()
	if rc.InfoHash != "h-fail" || rc.CloudName != "115" || rc.CloudAccountID != "u1" || rc.ParentID != "p1" || rc.SavePath != "/115/jav" {
		t.Fatalf("unexpected retry params: %+v", rc)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET after retry status = %d, body=%s", resp.StatusCode, raw)
	}
	mock.mu.Lock()
	if mock.listCalls != callsBeforeDefault {
		mock.mu.Unlock()
		t.Fatalf("expected 0 upstream calls after retry default GET, got %d -> %d", callsBeforeDefault, mock.listCalls)
	}
	mock.mu.Unlock()
	for _, item := range decodeMap(t, raw)["tasks"].([]any) {
		tm := item.(map[string]any)
		if tm["info_hash"] == "h-fail" {
			if int(tm["status"].(float64)) != 0 || tm["status_text"] != storage.OfflineStatusRunning || tm["percent"].(float64) != 0 {
				t.Fatalf("expected retried task locally updated to running (status=0, percent=0), got %+v", tm)
			}
		}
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

func (m *blockingCD2OfflineStorage) ListOfflineTasksInPathsWithForce(ctx context.Context, candidatePaths []string, forceRefresh bool) (storage.OfflineListResult, error) {
	m.mu.Lock()
	m.forceCalls = append(m.forceCalls, forceRefresh)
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
			Backend:     config.BackendCD2,
			QuotaTotal:  100,
			QuotaRemain: 80,
			Tasks: []storage.OfflineTask{
				{InfoHash: "h1", Name: "movie.mp4", Status: 3, StatusText: storage.OfflineStatusFailed, Percent: 12, URL: "magnet:?xt=urn:btih:h1"},
				{InfoHash: "h2", Name: "finished.mp4", Status: 2, StatusText: storage.OfflineStatusDone, Percent: 100, URL: "magnet:?xt=urn:btih:h2"},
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

	// 0. Default GET never triggers upstream RPCs.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default GET status = %d, body=%s", resp.StatusCode, raw)
	}
	mock.mu.Lock()
	if mock.callCount != 0 {
		mock.mu.Unlock()
		t.Fatalf("expected 0 upstream calls on default GET, got %d", mock.callCount)
	}
	mock.mu.Unlock()

	// 1. Concurrent ?sync=1 requests coalesce via singleflight into a single upstream call.
	const workers = 5
	var wg sync.WaitGroup
	statuses := make([]int, workers)
	bodies := make([][]byte, workers)
	wg.Add(workers)

	go func() {
		defer wg.Done()
		r, b := env.doJSON(t, http.MethodGet, "/api/offline/tasks?sync=1", nil)
		statuses[0] = r.StatusCode
		bodies[0] = b
	}()
	<-mock.started

	for i := 1; i < workers; i++ {
		idx := i
		go func() {
			defer wg.Done()
			r, b := env.doJSON(t, http.MethodGet, "/api/offline/tasks?sync=1", nil)
			statuses[idx] = r.StatusCode
			bodies[idx] = b
		}()
	}
	time.Sleep(30 * time.Millisecond)
	close(mock.release)
	wg.Wait()

	for i, st := range statuses {
		if st != http.StatusOK {
			t.Fatalf("concurrent worker %d status = %d, want 200", i, st)
		}
		m := decodeMap(t, bodies[i])
		if syncedAt, ok := m["synced_at"].(float64); !ok || syncedAt <= 0 {
			t.Fatalf("worker %d missing synced_at: %s", i, bodies[i])
		}
	}
	mock.mu.Lock()
	mock.release = nil
	mock.started = nil
	callsAfterConcurrent := mock.callCount
	mock.mu.Unlock()
	if callsAfterConcurrent != 1 {
		t.Fatalf("expected ?sync=1 singleflight to coalesce into 1 upstream call, got %d", callsAfterConcurrent)
	}

	// 2. Subsequent default GET hits SQLite snapshot (0 new upstream calls, from_cache=true, synced_at>0).
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cached GET status = %d, want 200", resp.StatusCode)
	}
	cachedBody := decodeMap(t, raw)
	if cachedBody["from_cache"] != true || cachedBody["synced_at"].(float64) <= 0 || len(cachedBody["tasks"].([]any)) != 2 {
		t.Fatalf("unexpected cached GET body: %s", raw)
	}
	mock.mu.Lock()
	if mock.callCount != 1 {
		mock.mu.Unlock()
		t.Fatalf("expected 0 new calls on cached GET (callCount=1), got %d", mock.callCount)
	}
	mock.mu.Unlock()

	// 3. ?sync=1 executes remote query (force=false), and ?force=1 executes remote query with SetForceRefresh(true).
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/offline/tasks?sync=1", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("second ?sync=1 GET status = %d, want 200", resp.StatusCode)
	}
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/offline/tasks?force=1", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("?force=1 GET status = %d, want 200", resp.StatusCode)
	}
	mock.mu.Lock()
	if mock.callCount != 3 || len(mock.forceCalls) != 3 || mock.forceCalls[1] || !mock.forceCalls[2] || len(mock.setForceCalls) != 1 || !mock.setForceCalls[0] {
		mock.mu.Unlock()
		t.Fatalf("expected ?sync=1 (force=false) and ?force=1 (force=true), callCount=%d forceCalls=%v setForce=%v", mock.callCount, mock.forceCalls, mock.setForceCalls)
	}
	mock.mu.Unlock()

	// 4. POST adds local task immediately visible on default GET with 0 upstream calls.
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/offline/tasks", map[string]any{
		"urls":       []string{"https://example.com/a.mp4"},
		"target_dir": "/115/mixed",
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("POST add status = %d", resp.StatusCode)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET after POST status = %d", resp.StatusCode)
	}
	afterAdd := decodeMap(t, raw)
	if len(afterAdd["tasks"].([]any)) != 3 {
		t.Fatalf("expected 3 tasks (1 local + 2 snapshot) on default GET, got %s", raw)
	}
	mock.mu.Lock()
	if mock.callCount != 3 {
		mock.mu.Unlock()
		t.Fatalf("expected 0 upstream calls on GET after POST (callCount=3), got %d", mock.callCount)
	}
	mock.mu.Unlock()

	// 5. Retry updates local snapshot status to running (status=0, percent=0) with 0 upstream calls on default GET.
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/offline/tasks/retry", map[string]any{
		"info_hash": "h1",
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("POST retry status = %d", resp.StatusCode)
	}
	_, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	for _, rawTask := range decodeMap(t, raw)["tasks"].([]any) {
		tm := rawTask.(map[string]any)
		if tm["info_hash"] == "h1" && (int(tm["status"].(float64)) != 0 || tm["status_text"] != storage.OfflineStatusRunning || tm["percent"].(float64) != 0) {
			t.Fatalf("expected h1 updated to running in cache, got %+v", tm)
		}
	}
	mock.mu.Lock()
	if mock.callCount != 3 {
		mock.mu.Unlock()
		t.Fatalf("expected 0 upstream calls on GET after retry (callCount=3), got %d", mock.callCount)
	}
	mock.mu.Unlock()

	// 6. DELETE by hash and by scope remove tasks from snapshot & local tasks immediately (0 upstream calls).
	if resp, _ := env.doJSON(t, http.MethodDelete, "/api/offline/tasks?hash=h1", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE by hash status = %d", resp.StatusCode)
	}
	_, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if len(decodeMap(t, raw)["tasks"].([]any)) != 2 {
		t.Fatalf("expected 2 remaining tasks after deleting h1, got %s", raw)
	}
	if resp, _ := env.doJSON(t, http.MethodDelete, "/api/offline/tasks?scope=done", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE by scope=done status = %d", resp.StatusCode)
	}
	_, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	remaining := decodeMap(t, raw)["tasks"].([]any)
	if len(remaining) != 1 || remaining[0].(map[string]any)["info_hash"] != "h-new" {
		t.Fatalf("expected only h-new local task after clearing done, got %s", raw)
	}
	mock.mu.Lock()
	if mock.callCount != 3 {
		mock.mu.Unlock()
		t.Fatalf("expected 0 upstream calls after DELETE (callCount=3), got %d", mock.callCount)
	}
	mock.mu.Unlock()

	// 7. ?sync=1 after POST/DELETE cleans local tasks and syncs remote snapshot.
	if resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks?sync=1", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("?sync=1 status = %d", resp.StatusCode)
	}
	syncedBody := decodeMap(t, raw)
	if len(syncedBody["tasks"].([]any)) != 2 || syncedBody["from_cache"] == true {
		t.Fatalf("expected 2 remote tasks with from_cache=false after sync, got %s", raw)
	}
	mock.mu.Lock()
	if mock.callCount != 4 {
		mock.mu.Unlock()
		t.Fatalf("expected callCount=4 after ?sync=1, got %d", mock.callCount)
	}
	mock.mu.Unlock()

	// 8. Config fingerprint change isolates old snapshot/local tasks with 0 upstream calls on default GET.
	configureStorage(t, env.testEnv, map[string]any{
		"cd2_token": "tok-2",
	})
	resp, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET after config change status = %d", resp.StatusCode)
	}
	changedBody := decodeMap(t, raw)
	if len(changedBody["tasks"].([]any)) != 0 || changedBody["from_cache"] != true {
		t.Fatalf("expected empty tasks on changed config fingerprint, got %s", raw)
	}
	mock.mu.Lock()
	if mock.callCount != 4 {
		mock.mu.Unlock()
		t.Fatalf("expected 0 upstream calls on default GET after config change (callCount=4), got %d", mock.callCount)
	}
	mock.mu.Unlock()

	// 9. Upstream errors on ?sync=1 are NOT persisted as snapshot and return 502.
	mock.mu.Lock()
	base.listErr = errors.New("upstream 502")
	mock.mu.Unlock()
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/offline/tasks?sync=1", nil); resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 on upstream error during ?sync=1, got %d", resp.StatusCode)
	}
	mock.mu.Lock()
	base.listErr = nil
	mock.mu.Unlock()
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/offline/tasks?sync=1", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("expected recovery after uncached error, got %d", resp.StatusCode)
	}
	mock.mu.Lock()
	if mock.callCount != 6 {
		mock.mu.Unlock()
		t.Fatalf("expected callCount=6 after recovery sync, got %d", mock.callCount)
	}
	mock.mu.Unlock()

	// 10. Local tasks cap at maxOfflineLocalTasks (200).
	cfgNow, _ := env.db.LoadConfig(context.Background())
	fpNow := offlineConfigFingerprint(cfgNow)
	many := make([]storage.OfflineTask, 205)
	for i := range many {
		many[i] = storage.OfflineTask{InfoHash: fmt.Sprintf("cap-%03d", i), Name: fmt.Sprintf("f%03d.mp4", i)}
	}
	env.srv.appendLocalOfflineTasks(context.Background(), fpNow, many)
	_, raw = env.doJSON(t, http.MethodGet, "/api/offline/tasks", nil)
	if got := len(decodeMap(t, raw)["tasks"].([]any)); got > maxOfflineLocalTasks+len(base.listResult.Tasks) {
		t.Fatalf("unexpected task count exceeding local cap: %d", got)
	}
	env.srv.offlineTrackMu.Lock()
	localStored, ok := env.srv.readPersistedOfflineLocalTasksLocked(context.Background(), fpNow)
	env.srv.offlineTrackMu.Unlock()
	if !ok || len(localStored.Tasks) != maxOfflineLocalTasks {
		t.Fatalf("expected persisted local tasks capped at %d, got ok=%v len=%d", maxOfflineLocalTasks, ok, len(localStored.Tasks))
	}
}

func TestOfflineURLExtractionAndFiltering(t *testing.T) {
	mock := &apiMockOfflineStorage{
		apiMockStorage: newAPIMockStorage(),
		backendName:    config.Backend115,
		addHashes:      nil,
	}
	env := setupOfflineTestEnv(t, mock)
	env.login(t, "secret")
	configureStorage(t, env.testEnv, map[string]any{
		"backend":     config.Backend115,
		"cookies_115": "UID=1001_A1_1; CID=c1; SEID=s1",
		"mixed_inbox": "777",
	})

	// 1. Issue #13 repro: note line + ed2k link must submit ONLY the 1 valid ed2k link.
	ed2kLink := "ed2k://|file|www.98T.la@EBWH-384_restored_LTX.mp4|9196110402|43053AB9544930D71585B2FFA1EF2215|/"
	resp, raw := env.doJSON(t, http.MethodPost, "/api/offline/tasks", map[string]any{
		"urls":       "8gb版本的ltx破解\n" + ed2kLink,
		"target_dir": "777",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Issue #13 POST status = %d, body=%s", resp.StatusCode, raw)
	}
	resMap := decodeMap(t, raw)
	if int(resMap["submitted"].(float64)) != 1 {
		t.Fatalf("expected submitted=1, got %s", raw)
	}
	mock.mu.Lock()
	if len(mock.addCalls) != 1 || len(mock.addCalls[0].URLs) != 1 || mock.addCalls[0].URLs[0] != ed2kLink {
		mock.mu.Unlock()
		t.Fatalf("unexpected addCalls for Issue #13: %+v", mock.addCalls)
	}
	mock.mu.Unlock()

	// Verify ED2K without returned hash recorded "url:<lowercased>" in kvOfflineTrackedHashes.
	kvRaw, ok, err := env.db.GetKV(context.Background(), kvOfflineTrackedHashes)
	if err != nil || !ok {
		t.Fatalf("expected %s populated for ed2k without addHashes, ok=%v err=%v", kvOfflineTrackedHashes, ok, err)
	}
	wantTracked := "url:" + strings.ToLower(ed2kLink)
	if !strings.Contains(kvRaw, wantTracked) {
		t.Fatalf("expected tracked hashes to contain %q, got %s", wantTracked, kvRaw)
	}

	// 2. Mixed schemes, prefix text, ed2k with spaces, and case-insensitive schemes.
	ed2kSpaces := "ed2k://|file|My Movie 2024 1080p.mp4|123456|ABCDEF0123456789ABCDEF0123456789|/"
	magnet := "MAGNET:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Sample"
	httpURL := "HTTPS://example.com/path/video.mp4"
	ftpURL := "ftp://files.example.com/pub/clip.mkv"
	thunderURL := "Thunder://QUFodHRwOi8vZXhhbXBsZS5jb20vYS5tcDRaWg=="

	mixedPayload := strings.Join([]string{
		"纯文本备注行，应被忽略",
		"片源：" + ed2kSpaces + " 后面有说明文字",
		"链接：" + magnet,
		"<" + httpURL + "> " + ftpURL,
		"迅雷：" + thunderURL + "。",
		"sftp://should.be.ignored/file.mp4",
		"http://",
		"magnet:?",
	}, "\n")

	resp, raw = env.doJSON(t, http.MethodPost, "/api/offline/tasks", map[string]any{
		"urls":       mixedPayload,
		"target_dir": "777",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mixed schemes POST status = %d, body=%s", resp.StatusCode, raw)
	}
	mock.mu.Lock()
	gotMixed := mock.addCalls[len(mock.addCalls)-1].URLs
	mock.mu.Unlock()
	wantMixed := []string{ed2kSpaces, magnet, httpURL, ftpURL, thunderURL}
	if len(gotMixed) != len(wantMixed) {
		t.Fatalf("extracted %d URLs %v, want %d %v", len(gotMixed), gotMixed, len(wantMixed), wantMixed)
	}
	for i := range wantMixed {
		if gotMixed[i] != wantMixed[i] {
			t.Fatalf("extracted[%d] = %q, want %q", i, gotMixed[i], wantMixed[i])
		}
	}

	// 3. Plain-text only or invalid scheme payload -> 400 with Chinese error hint.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/offline/tasks", map[string]any{
		"urls":       []string{"8gb版本的ltx破解", "只是备注没有链接", "sftp://bad/path"},
		"target_dir": "777",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("plain-text only POST status = %d, want 400 (body=%s)", resp.StatusCode, raw)
	}
	if !strings.Contains(string(raw), "未识别到有效的下载链接") {
		t.Fatalf("expected clear Chinese validation error, got %s", raw)
	}
}
