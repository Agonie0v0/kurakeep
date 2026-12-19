package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

type apiMockExplorerStorage struct {
	*apiMockStorage

	mu                  sync.Mutex
	backendName         string
	subFilesByDir       map[string][]storage.CloudFileInfo
	findFilesByPath     map[string]*storage.CloudFileInfo
	findErr             error
	spaceByPath         map[string]*storage.CloudSpaceInfo
	spaceCalls          []string
	detailByPath        map[string]*storage.CloudFileDetail
	searchResults       []storage.CloudFileInfo
	lastSearchQuery     string
	lastSearchFuzzy     bool
	lastSearchForce     bool
	movedCalls          []mockExplorerMoveCall
	copiedCalls         []mockExplorerCopyCall
	permDeleteCalls     [][]string
	deleteCalls         [][]string
	shareLinkCalls      []mockExplorerShareCall
	syncCalls           []string
	downloadSources     map[string]*storage.DownloadSource
	uploadedFiles       map[string][]byte
	uploadStreamOrdered bool
}

type mockExplorerMoveCall struct {
	Paths            []string
	Dest             string
	Policy           uint32
	MoveAcrossClouds bool
}

type mockExplorerCopyCall struct {
	Paths  []string
	Dest   string
	Policy uint32
}

type mockExplorerShareCall struct {
	URL      string
	Password string
	ToFolder string
}

func newAPIMockExplorerStorage(backend string) *apiMockExplorerStorage {
	return &apiMockExplorerStorage{
		apiMockStorage:  newAPIMockStorage(),
		backendName:     backend,
		subFilesByDir:   make(map[string][]storage.CloudFileInfo),
		findFilesByPath: make(map[string]*storage.CloudFileInfo),
		spaceByPath:     make(map[string]*storage.CloudSpaceInfo),
		detailByPath:    make(map[string]*storage.CloudFileDetail),
		downloadSources: make(map[string]*storage.DownloadSource),
		uploadedFiles:   make(map[string][]byte),
	}
}

func (m *apiMockExplorerStorage) BackendName() string {
	return m.backendName
}

func (m *apiMockExplorerStorage) ResolveDir(ctx context.Context, ref string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if m.backendName == config.Backend115 {
		if strings.TrimSpace(ref) == "" {
			return "0", nil
		}
		return strings.TrimSpace(ref), nil
	}
	s := strings.ReplaceAll(strings.TrimSpace(ref), `\`, "/")
	if s == "" || s == "/" {
		return "/", nil
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	return strings.TrimRight(s, "/"), nil
}

func (m *apiMockExplorerStorage) Delete(ctx context.Context, ids []string, pacer *storage.Pacer, what string) error {
	m.mu.Lock()
	m.deleteCalls = append(m.deleteCalls, append([]string(nil), ids...))
	m.mu.Unlock()
	return m.apiMockStorage.Delete(ctx, ids, pacer, what)
}

func (m *apiMockExplorerStorage) ListSubFiles(ctx context.Context, dirPath string, forceRefresh bool) ([]storage.CloudFileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	files := m.subFilesByDir[dirPath]
	return append([]storage.CloudFileInfo(nil), files...), nil
}

func (m *apiMockExplorerStorage) FindFileInfo(ctx context.Context, fullPath string) (*storage.CloudFileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.findErr != nil {
		return nil, m.findErr
	}
	if info, ok := m.findFilesByPath[fullPath]; ok {
		cp := *info
		return &cp, nil
	}
	return nil, errors.New("not found")
}

func (m *apiMockExplorerStorage) SearchFiles(ctx context.Context, dirPath, query string, forceRefresh, fuzzy bool) ([]storage.CloudFileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastSearchQuery = query
	m.lastSearchFuzzy = fuzzy
	m.lastSearchForce = forceRefresh
	return append([]storage.CloudFileInfo(nil), m.searchResults...), nil
}

func (m *apiMockExplorerStorage) MoveFiles(ctx context.Context, paths []string, destPath string, conflictPolicy uint32, moveAcrossClouds bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.movedCalls = append(m.movedCalls, mockExplorerMoveCall{
		Paths:            append([]string(nil), paths...),
		Dest:             destPath,
		Policy:           conflictPolicy,
		MoveAcrossClouds: moveAcrossClouds,
	})
	return nil
}

func (m *apiMockExplorerStorage) CopyFiles(ctx context.Context, paths []string, destPath string, conflictPolicy uint32) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.copiedCalls = append(m.copiedCalls, mockExplorerCopyCall{
		Paths:  append([]string(nil), paths...),
		Dest:   destPath,
		Policy: conflictPolicy,
	})
	return nil
}

func (m *apiMockExplorerStorage) DeleteFilesPermanently(ctx context.Context, paths []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.permDeleteCalls = append(m.permDeleteCalls, append([]string(nil), paths...))
	return nil
}

func (m *apiMockExplorerStorage) GetFileDetailProperties(ctx context.Context, targetPath string, forceRefresh bool) (*storage.CloudFileDetail, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if d, ok := m.detailByPath[targetPath]; ok {
		cp := *d
		return &cp, nil
	}
	return nil, errors.New("no detail")
}

func (m *apiMockExplorerStorage) GetSpaceInfo(ctx context.Context, targetPath string) (*storage.CloudSpaceInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.spaceCalls = append(m.spaceCalls, targetPath)
	if sp, ok := m.spaceByPath[targetPath]; ok {
		cp := *sp
		return &cp, nil
	}
	return nil, errors.New("no space")
}

func (m *apiMockExplorerStorage) AddSharedLink(ctx context.Context, sharedURL, password, toFolder string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.shareLinkCalls = append(m.shareLinkCalls, mockExplorerShareCall{
		URL:      sharedURL,
		Password: password,
		ToFolder: toFolder,
	})
	return nil
}

func (m *apiMockExplorerStorage) SyncFileChangesFromCloud(ctx context.Context, targetPath string) (*storage.CloudSyncStats, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.syncCalls = append(m.syncCalls, targetPath)
	return &storage.CloudSyncStats{CreateCount: 2, DeleteCount: 1, RenameCount: 3}, nil
}

func (m *apiMockExplorerStorage) UploadStream(ctx context.Context, parentDirID, fileName string, r io.Reader, pacer *storage.Pacer) (string, int64, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return "", 0, err
	}
	target := strings.TrimRight(parentDirID, "/") + "/" + fileName
	m.mu.Lock()
	m.uploadedFiles[target] = data
	m.mu.Unlock()
	return target, int64(len(data)), nil
}

func (m *apiMockExplorerStorage) GetDownloadSource(ctx context.Context, fileID string, opts storage.DownloadOptions) (*storage.DownloadSource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if src, ok := m.downloadSources[fileID]; ok {
		return src, nil
	}
	return nil, errors.New("file not found")
}

func (m *apiMockExplorerStorage) DownloadBytes(ctx context.Context, fileID string, maxBytes int64, opts storage.DownloadOptions) ([]byte, error) {
	return nil, nil
}

type apiMock115ExplorerStorage struct {
	*apiMockStorage
	mu        sync.Mutex
	dirItems  map[string][]storage.Entry
	moveCalls [][2]string
}

func (m *apiMock115ExplorerStorage) BackendName() string { return config.Backend115 }

func (m *apiMock115ExplorerStorage) ResolveDir(_ context.Context, ref string) (string, error) {
	if strings.TrimSpace(ref) == "" {
		return "0", nil
	}
	return strings.TrimSpace(ref), nil
}

func (m *apiMock115ExplorerStorage) ListDir(_ context.Context, dirID string) ([]storage.Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]storage.Entry(nil), m.dirItems[dirID]...), nil
}

func (m *apiMock115ExplorerStorage) Move(_ context.Context, id, targetDirID string, _ *storage.Pacer) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.moveCalls = append(m.moveCalls, [2]string{id, targetDirID})
	return nil
}

func setupExplorerTestEnv(t *testing.T, storageClient storage.Client) *testEnv {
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
	return &testEnv{
		db:     database,
		srv:    srv,
		httpTS: ts,
		client: &http.Client{Jar: jar, Timeout: 10 * time.Second},
	}
}

func TestExplorerAuthGuardsOnNewRoutes(t *testing.T) {
	env := setupExplorerTestEnv(t, newAPIMockExplorerStorage(config.BackendCD2))
	routes := [][2]string{
		{http.MethodPost, "/api/explorer/move"},
		{http.MethodPost, "/api/explorer/copy"},
		{http.MethodGet, "/api/explorer/search?q=abc"},
		{http.MethodGet, "/api/explorer/detail?ref=/115/a.mp4"},
		{http.MethodGet, "/api/explorer/download?ref=/115/a.mp4&mode=url"},
		{http.MethodPost, "/api/explorer/upload"},
		{http.MethodPost, "/api/explorer/share-link"},
		{http.MethodPost, "/api/explorer/sync"},
	}
	for _, rt := range routes {
		if resp, _ := env.doJSON(t, rt[0], rt[1], map[string]any{}); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s unauthenticated status = %d, want 401", rt[0], rt[1], resp.StatusCode)
		}
	}
}

func TestExplorerCD2FullOperationsAndSecurity(t *testing.T) {
	const upstreamToken = "super-secret-cd2-bearer-token"
	filePayload := bytes.Repeat([]byte("VideoData1234567"), 2048)

	upstreamFileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+upstreamToken {
			http.Error(w, "unauthorized upstream", http.StatusUnauthorized)
			return
		}
		http.ServeContent(w, r, "测试电影.mp4", time.Unix(1700000000, 0), bytes.NewReader(filePayload))
	}))
	defer upstreamFileSrv.Close()

	mock := newAPIMockExplorerStorage(config.BackendCD2)
	mock.subFilesByDir["/"] = []storage.CloudFileInfo{
		{ID: "/115", Name: "115", FullPath: "/115", IsDir: true, IsCloudRoot: true},
	}
	mock.subFilesByDir["/115/inbox"] = []storage.CloudFileInfo{
		{
			ID:                   "/115/inbox/SSIS-001.mp4",
			Name:                 "SSIS-001.mp4",
			FullPath:             "/115/inbox/SSIS-001.mp4",
			Size:                 int64(len(filePayload)),
			ModTime:              1700000100,
			CanDeletePermanently: true,
			HasDetailProperties:  false,
			ReadOnly:             false,
		},
		{
			ID:                  "/115/inbox/subdir",
			Name:                "subdir",
			FullPath:            "/115/inbox/subdir",
			IsDir:               true,
			HasDetailProperties: true,
		},
	}
	mock.findFilesByPath["/115/inbox"] = &storage.CloudFileInfo{
		ID:                          "/115/inbox",
		Name:                        "inbox",
		FullPath:                    "/115/inbox",
		IsDir:                       true,
		CanSearch:                   true,
		CanOfflineDownload:          true,
		CanAddShareLink:             true,
		CanDeletePermanently:        true,
		CanSyncFileChangesFromCloud: true,
		ReadOnly:                    false,
	}
	mock.findFilesByPath["/115/inbox/SSIS-001.mp4"] = &storage.CloudFileInfo{
		ID:         "/115/inbox/SSIS-001.mp4",
		Name:       "SSIS-001.mp4",
		FullPath:   "/115/inbox/SSIS-001.mp4",
		Size:       int64(len(filePayload)),
		CreateTime: 1700000001,
		ModTime:    1700000100,
		AccessTime: 1700000200,
		CloudName:  "115",
		ReadOnly:   false,
		Hashes:     map[string]string{"md5": "abc123", "sha1": "def456"},
	}
	mock.findFilesByPath["/115/inbox/subdir"] = &storage.CloudFileInfo{
		ID:                  "/115/inbox/subdir",
		Name:                "subdir",
		FullPath:            "/115/inbox/subdir",
		IsDir:               true,
		HasDetailProperties: true,
		CloudName:           "115",
	}
	mock.detailByPath["/115/inbox/subdir"] = &storage.CloudFileDetail{
		TotalFileCount:   5,
		TotalFolderCount: 2,
		TotalSize:        987654,
		IsFaved:          true,
		IsShared:         false,
		OriginalPath:     "/115/inbox/subdir",
	}
	mock.spaceByPath["/115/inbox"] = &storage.CloudSpaceInfo{
		TotalSpace: 1000000,
		UsedSpace:  250000,
		FreeSpace:  750000,
	}
	mock.searchResults = []storage.CloudFileInfo{
		{ID: "/115/inbox/SSIS-001.mp4", Name: "SSIS-001.mp4", FullPath: "/115/inbox/SSIS-001.mp4", Size: 1234},
	}
	mock.downloadSources["/115/inbox/测试电影.mp4"] = &storage.DownloadSource{
		URL:     upstreamFileSrv.URL + "/static/file?token=" + upstreamToken,
		Headers: map[string]string{"Authorization": "Bearer " + upstreamToken},
	}

	env := setupExplorerTestEnv(t, mock)
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"backend":     config.BackendCD2,
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   upstreamToken,
		"mixed_inbox": "/115/inbox",
		"jav_library": "/115/jav_lib",
	})

	// 1. List "/" returns read_only=true and empty space.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/explorer/list?ref=/", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET list / status = %d body=%s", resp.StatusCode, raw)
	}
	rootBody := decodeMap(t, raw)
	rootCaps := rootBody["capabilities"].(map[string]any)
	if rootCaps["read_only"] != true || rootCaps["can_upload"] != false || rootCaps["can_delete_permanently"] != false {
		t.Fatalf("unexpected root capabilities: %+v", rootCaps)
	}
	if _, hasSpace := rootBody["space"]; hasSpace {
		t.Fatalf("root should not expose space: %s", raw)
	}

	// 2. List "/115/inbox" returns capabilities, space, breadcrumbs, and item flags.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/explorer/list?ref=/115/inbox&force=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET list /115/inbox status = %d body=%s", resp.StatusCode, raw)
	}
	inboxBody := decodeMap(t, raw)
	if inboxBody["ref"] != "/115/inbox" || inboxBody["current"] != "/115/inbox" || inboxBody["parent_ref"] != "/115" {
		t.Fatalf("unexpected ref/parent fields: %s", raw)
	}
	caps := inboxBody["capabilities"].(map[string]any)
	for _, wantTrue := range []string{"can_search", "can_offline_download", "can_add_share_link", "can_delete_permanently", "can_sync_from_cloud", "can_copy", "can_move", "can_upload", "can_download"} {
		if caps[wantTrue] != true {
			t.Fatalf("expected %s=true, got %+v", wantTrue, caps)
		}
	}
	spaceObj := inboxBody["space"].(map[string]any)
	if int64(spaceObj["total_space"].(float64)) != 1000000 || int64(spaceObj["free_space"].(float64)) != 750000 {
		t.Fatalf("unexpected space: %+v", spaceObj)
	}
	crumbs := inboxBody["breadcrumbs"].([]any)
	if len(crumbs) != 3 {
		t.Fatalf("expected 3 breadcrumbs, got %v", crumbs)
	}

	// 2b. When FindFileInfo fails on non-root dir, can_delete_permanently MUST default to false.
	mock.mu.Lock()
	mock.findErr = errors.New("unimplemented")
	mock.mu.Unlock()
	resp, raw = env.doJSON(t, http.MethodGet, "/api/explorer/list?ref=/115/inbox", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET list fallback status = %d", resp.StatusCode)
	}
	fallbackCaps := decodeMap(t, raw)["capabilities"].(map[string]any)
	if fallbackCaps["can_delete_permanently"] != false || fallbackCaps["can_move"] != true {
		t.Fatalf("unexpected fallback capabilities: %+v", fallbackCaps)
	}
	mock.mu.Lock()
	mock.findErr = nil
	mock.mu.Unlock()

	// 3. Delete: protected refs blocked (including path traversal and permanent=true).
	for _, badRef := range []string{"/", "/115/inbox", "/115/inbox/", "/115/jav_lib/../inbox"} {
		if resp, _ := env.doJSON(t, http.MethodPost, "/api/explorer/delete", map[string]any{
			"refs":      []string{badRef},
			"permanent": true,
		}); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("protected permanent delete(%q) status = %d, want 400", badRef, resp.StatusCode)
		}
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/explorer/delete", map[string]any{
		"refs":      []string{"/115/inbox/a.mp4", "/115/inbox/b.mp4"},
		"permanent": true,
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["permanent"] != true {
		t.Fatalf("permanent delete failed: status=%d body=%s", resp.StatusCode, raw)
	}
	mock.mu.Lock()
	if len(mock.permDeleteCalls) != 1 || len(mock.permDeleteCalls[0]) != 2 {
		t.Fatalf("expected DeleteFilesPermanently call, got %+v", mock.permDeleteCalls)
	}
	mock.mu.Unlock()

	// 4. Move: protects configured refs and forbids moving into self/subpath.
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/explorer/move", map[string]any{
		"refs":     []string{"/115/inbox"},
		"dest_ref": "/115/other",
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("move protected ref status = %d, want 400", resp.StatusCode)
	}
	for _, selfDest := range []string{"/115/inbox/subdir", "/115/inbox/subdir/nested"} {
		if resp, _ := env.doJSON(t, http.MethodPost, "/api/explorer/move", map[string]any{
			"refs":     []string{"/115/inbox/subdir"},
			"dest_ref": selfDest,
		}); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("move into self/subpath (%q) status = %d, want 400", selfDest, resp.StatusCode)
		}
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/explorer/move", map[string]any{
		"refs":               []string{"/115/inbox/a.mp4", "/115/inbox/b.mp4"},
		"dest_ref":           "/115/jav_lib",
		"conflict_policy":    "overwrite",
		"move_across_clouds": true,
	})
	if resp.StatusCode != http.StatusOK || int(decodeMap(t, raw)["moved"].(float64)) != 2 {
		t.Fatalf("move failed: status=%d body=%s", resp.StatusCode, raw)
	}
	mock.mu.Lock()
	if len(mock.movedCalls) != 1 || mock.movedCalls[0].Policy != storage.CD2ConflictOverwrite || !mock.movedCalls[0].MoveAcrossClouds {
		t.Fatalf("unexpected movedCalls: %+v", mock.movedCalls)
	}
	mock.mu.Unlock()

	// 5. Copy: forbids self/subpath, succeeds with skip policy.
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/explorer/copy", map[string]any{
		"refs":     []string{"/115/inbox/subdir"},
		"dest_ref": "/115/inbox/subdir/child",
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("copy into subpath status = %d, want 400", resp.StatusCode)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/explorer/copy", map[string]any{
		"refs":            []string{"/115/inbox/a.mp4"},
		"dest_ref":        "/115/jav_lib",
		"conflict_policy": "skip",
	})
	if resp.StatusCode != http.StatusOK || int(decodeMap(t, raw)["copied"].(float64)) != 1 {
		t.Fatalf("copy failed: status=%d body=%s", resp.StatusCode, raw)
	}
	mock.mu.Lock()
	if len(mock.copiedCalls) != 1 || mock.copiedCalls[0].Policy != storage.CD2ConflictSkip {
		t.Fatalf("unexpected copiedCalls: %+v", mock.copiedCalls)
	}
	mock.mu.Unlock()

	// 6. Search.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/explorer/search?ref=/115/inbox&q=SSIS&fuzzy=1&force=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search status = %d body=%s", resp.StatusCode, raw)
	}
	searchBody := decodeMap(t, raw)
	if searchBody["query"] != "SSIS" || len(searchBody["items"].([]any)) != 1 {
		t.Fatalf("unexpected search body: %s", raw)
	}

	// 7. Detail (file with hashes + dir with detail stats).
	resp, raw = env.doJSON(t, http.MethodGet, "/api/explorer/detail?ref=/115/inbox/SSIS-001.mp4", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detail file status = %d body=%s", resp.StatusCode, raw)
	}
	fileDetail := decodeMap(t, raw)
	hashes := fileDetail["hashes"].(map[string]any)
	if hashes["md5"] != "abc123" || hashes["sha1"] != "def456" || fileDetail["cloud_name"] != "115" {
		t.Fatalf("unexpected file detail: %s", raw)
	}

	resp, raw = env.doJSON(t, http.MethodGet, "/api/explorer/detail?ref=/115/inbox/subdir&force=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detail dir status = %d body=%s", resp.StatusCode, raw)
	}
	dirDetail := decodeMap(t, raw)["detail"].(map[string]any)
	if int(dirDetail["total_file_count"].(float64)) != 5 || dirDetail["is_faved"] != true {
		t.Fatalf("unexpected dir detail: %s", raw)
	}

	// 8. Download mode=url (must NEVER leak upstream URL or CD2 token) & mode=stream.
	dlRef := url.QueryEscape("/115/inbox/测试电影.mp4")
	resp, raw = env.doJSON(t, http.MethodGet, "/api/explorer/download?ref="+dlRef+"&mode=url", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download mode=url status = %d body=%s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), upstreamToken) || strings.Contains(string(raw), upstreamFileSrv.URL) {
		t.Fatalf("SECURITY VIOLATION: download mode=url leaked upstream credential/URL: %s", raw)
	}
	dlURLMap := decodeMap(t, raw)
	if dlURLMap["direct"] != false || dlURLMap["name"] != "测试电影.mp4" || !strings.Contains(dlURLMap["url"].(string), "mode=stream") {
		t.Fatalf("unexpected download url payload: %s", raw)
	}

	streamResp, err := env.client.Get(env.httpTS.URL + dlURLMap["url"].(string))
	if err != nil {
		t.Fatalf("GET download stream error = %v", err)
	}
	gotBytes, _ := io.ReadAll(streamResp.Body)
	_ = streamResp.Body.Close()
	if streamResp.StatusCode != http.StatusOK || !bytes.Equal(gotBytes, filePayload) {
		t.Fatalf("stream mismatch: status=%d len=%d want=%d", streamResp.StatusCode, len(gotBytes), len(filePayload))
	}
	cdHeader := streamResp.Header.Get("Content-Disposition")
	if !strings.Contains(cdHeader, "filename*=UTF-8''") {
		t.Fatalf("expected RFC 5987 filename*=UTF-8'' in Content-Disposition, got %q", cdHeader)
	}

	// 9. Upload multipart (both parent_ref-first streaming AND file-first fallback), plus root rejection.
	for _, fileFirst := range []bool{false, true} {
		var mp bytes.Buffer
		mw := multipart.NewWriter(&mp)
		uploadData := []byte("hello-upload-payload")
		targetName := "first.txt"
		if fileFirst {
			targetName = "second.txt"
			fw, _ := mw.CreateFormFile("file", targetName)
			_, _ = fw.Write(uploadData)
			_ = mw.WriteField("parent_ref", "/115/inbox")
		} else {
			_ = mw.WriteField("parent_ref", "/115/inbox")
			fw, _ := mw.CreateFormFile("file", targetName)
			_, _ = fw.Write(uploadData)
		}
		_ = mw.Close()

		req, _ := http.NewRequest(http.MethodPost, env.httpTS.URL+"/api/explorer/upload", &mp)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("X-Requested-With", "KuraKeep")
		upResp, err := env.client.Do(req)
		if err != nil {
			t.Fatalf("upload error = %v", err)
		}
		upRaw, _ := io.ReadAll(upResp.Body)
		_ = upResp.Body.Close()
		if upResp.StatusCode != http.StatusOK {
			t.Fatalf("upload (fileFirst=%v) status=%d body=%s", fileFirst, upResp.StatusCode, upRaw)
		}
		upMap := decodeMap(t, upRaw)
		if upMap["ok"] != true || upMap["path"] != "/115/inbox/"+targetName || int(upMap["size"].(float64)) != len(uploadData) {
			t.Fatalf("unexpected upload response: %s", upRaw)
		}
	}

	// Upload to "/" rejected on CD2.
	{
		var mp bytes.Buffer
		mw := multipart.NewWriter(&mp)
		_ = mw.WriteField("parent_ref", "/")
		fw, _ := mw.CreateFormFile("file", "bad.txt")
		_, _ = fw.Write([]byte("x"))
		_ = mw.Close()
		req, _ := http.NewRequest(http.MethodPost, env.httpTS.URL+"/api/explorer/upload", &mp)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("X-Requested-With", "KuraKeep")
		upResp, _ := env.client.Do(req)
		_ = upResp.Body.Close()
		if upResp.StatusCode != http.StatusBadRequest {
			t.Fatalf("upload to root / status = %d, want 400", upResp.StatusCode)
		}
	}

	// 10. Share-link & Sync.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/explorer/share-link", map[string]any{
		"parent_ref": "/115/inbox",
		"url":        "https://115.com/s/sw123",
		"password":   "pass",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true {
		t.Fatalf("share-link failed: status=%d body=%s", resp.StatusCode, raw)
	}
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/explorer/share-link", map[string]any{
		"parent_ref": "/",
		"url":        "https://115.com/s/sw123",
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("share-link to / status = %d, want 400", resp.StatusCode)
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/explorer/sync", map[string]any{"ref": "/115/inbox"})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true {
		t.Fatalf("sync failed: status=%d body=%s", resp.StatusCode, raw)
	}
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/explorer/sync", map[string]any{"ref": "/"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("sync root / status = %d, want 400", resp.StatusCode)
	}
}

func TestExplorer115FallbacksAndConservativeCapabilities(t *testing.T) {
	mock115 := &apiMock115ExplorerStorage{
		apiMockStorage: newAPIMockStorage(),
		dirItems: map[string][]storage.Entry{
			"100": {
				{ID: "101", Name: "SSIS-001.mp4", Size: 5000},
				{ID: "102", Name: "ABP-999.mp4", Size: 4000},
				{ID: "103", Name: "subdir", IsDir: true},
			},
		},
	}
	env := setupExplorerTestEnv(t, mock115)
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"backend":     config.Backend115,
		"cookies_115": "UID=1_A1_1; CID=c; SEID=s",
		"mixed_inbox": "100",
	})

	// 1. List 115 returns conservative capabilities (can_move=true, others false).
	resp, raw := env.doJSON(t, http.MethodGet, "/api/explorer/list?ref=100", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("115 list status = %d body=%s", resp.StatusCode, raw)
	}
	caps := decodeMap(t, raw)["capabilities"].(map[string]any)
	if caps["can_move"] != true || caps["can_delete_permanently"] != false || caps["can_copy"] != false {
		t.Fatalf("unexpected 115 capabilities: %+v", caps)
	}

	// 2. Move on 115 falls back to Client.Move.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/explorer/move", map[string]any{
		"refs":     []string{"101", "102"},
		"dest_ref": "200",
	})
	if resp.StatusCode != http.StatusOK || int(decodeMap(t, raw)["moved"].(float64)) != 2 {
		t.Fatalf("115 move failed: status=%d body=%s", resp.StatusCode, raw)
	}
	mock115.mu.Lock()
	if len(mock115.moveCalls) != 2 {
		t.Fatalf("expected 2 Move calls, got %d", len(mock115.moveCalls))
	}
	mock115.mu.Unlock()

	// 3. Copy & permanent delete on 115 return friendly 400.
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/explorer/copy", map[string]any{
		"refs":     []string{"101"},
		"dest_ref": "200",
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("115 copy status = %d, want 400", resp.StatusCode)
	}
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/explorer/delete", map[string]any{
		"refs":      []string{"101"},
		"permanent": true,
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("115 permanent delete status = %d, want 400", resp.StatusCode)
	}

	// 4. Search on 115 filters ListDir locally.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/explorer/search?ref=100&q=ssis&fuzzy=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("115 search status = %d body=%s", resp.StatusCode, raw)
	}
	items := decodeMap(t, raw)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["name"] != "SSIS-001.mp4" {
		t.Fatalf("unexpected 115 search result: %s", raw)
	}
}

func TestExplorerSpaceCacheAcrossSubdirsAndForce(t *testing.T) {
	mock := newAPIMockExplorerStorage(config.BackendCD2)
	mock.subFilesByDir["/115/inbox"] = []storage.CloudFileInfo{{ID: "/115/inbox/jav", Name: "jav", FullPath: "/115/inbox/jav", IsDir: true}}
	mock.subFilesByDir["/115/inbox/jav"] = []storage.CloudFileInfo{}
	mock.subFilesByDir["/115/library"] = []storage.CloudFileInfo{}
	mock.subFilesByDir["/alist/movies"] = []storage.CloudFileInfo{}
	mock.findFilesByPath["/115/inbox"] = &storage.CloudFileInfo{ID: "/115/inbox", Name: "inbox", FullPath: "/115/inbox", IsDir: true, CloudPath: "/115"}
	mock.findFilesByPath["/115/inbox/jav"] = &storage.CloudFileInfo{ID: "/115/inbox/jav", Name: "jav", FullPath: "/115/inbox/jav", IsDir: true, CloudPath: "/115"}
	mock.findFilesByPath["/115/library"] = &storage.CloudFileInfo{ID: "/115/library", Name: "library", FullPath: "/115/library", IsDir: true, CloudPath: "/115"}
	mock.findFilesByPath["/alist/movies"] = &storage.CloudFileInfo{ID: "/alist/movies", Name: "movies", FullPath: "/alist/movies", IsDir: true, CloudPath: "/alist"}
	mock.spaceByPath["/115/inbox"] = &storage.CloudSpaceInfo{TotalSpace: 1000, UsedSpace: 300, FreeSpace: 700}
	mock.spaceByPath["/115/inbox/jav"] = &storage.CloudSpaceInfo{TotalSpace: 2000, UsedSpace: 500, FreeSpace: 1500}
	mock.spaceByPath["/alist/movies"] = &storage.CloudSpaceInfo{TotalSpace: 5000, UsedSpace: 1000, FreeSpace: 4000}

	env := setupExplorerTestEnv(t, mock)
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"backend":     config.BackendCD2,
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
	})

	// 1. Initial visit to /115/inbox fetches space once.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/explorer/list?ref=/115/inbox", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list /115/inbox status = %d", resp.StatusCode)
	}
	sp1 := decodeMap(t, raw)["space"].(map[string]any)
	if int64(sp1["total_space"].(float64)) != 1000 {
		t.Fatalf("unexpected space: %+v", sp1)
	}

	// 2. Navigating to /115/inbox/jav and /115/library reuses cached /115 space without calling GetSpaceInfo again.
	for _, dir := range []string{"/115/inbox/jav", "/115/library"} {
		resp, raw = env.doJSON(t, http.MethodGet, "/api/explorer/list?ref="+url.QueryEscape(dir), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("list %s status = %d", dir, resp.StatusCode)
		}
		spSub := decodeMap(t, raw)["space"].(map[string]any)
		if int64(spSub["total_space"].(float64)) != 1000 {
			t.Fatalf("expected cached space 1000 on %s, got %+v", dir, spSub)
		}
	}
	mock.mu.Lock()
	if len(mock.spaceCalls) != 1 {
		t.Fatalf("expected 1 GetSpaceInfo call across same mount subdirs, got %v", mock.spaceCalls)
	}
	mock.mu.Unlock()

	// 3. ?force=1 bypasses space cache and refreshes cached entry.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/explorer/list?ref=/115/inbox/jav&force=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("force list status = %d", resp.StatusCode)
	}
	spForce := decodeMap(t, raw)["space"].(map[string]any)
	if int64(spForce["total_space"].(float64)) != 2000 {
		t.Fatalf("expected refreshed space 2000 on force=1, got %+v", spForce)
	}
	mock.mu.Lock()
	if len(mock.spaceCalls) != 2 {
		t.Fatalf("expected 2 GetSpaceInfo calls after force=1, got %v", mock.spaceCalls)
	}
	mock.mu.Unlock()

	// 4. Different mount prefix /alist/movies gets its own space entry.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/explorer/list?ref=/alist/movies", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list /alist/movies status = %d", resp.StatusCode)
	}
	spAlist := decodeMap(t, raw)["space"].(map[string]any)
	if int64(spAlist["total_space"].(float64)) != 5000 {
		t.Fatalf("expected /alist space 5000, got %+v", spAlist)
	}
	mock.mu.Lock()
	if len(mock.spaceCalls) != 3 {
		t.Fatalf("expected 3 GetSpaceInfo calls across 2 mounts, got %v", mock.spaceCalls)
	}
	mock.mu.Unlock()
}

func TestExplorerJunkDetectionForSmallPromoVideos(t *testing.T) {
	const mb = int64(1024 * 1024)

	t.Run("cd2_list_and_search", func(t *testing.T) {
		mock := newAPIMockExplorerStorage(config.BackendCD2)
		dir := "/115/inbox/pack"
		files := []storage.CloudFileInfo{
			{ID: dir + "/promo1.mp4", FullPath: dir + "/promo1.mp4", Name: "台湾uu美少女直播 20年信誉保证服务全球.mp4", Size: 13 * mb},
			{ID: dir + "/promo2.mp4", FullPath: dir + "/promo2.mp4", Name: "社 區 最 新 情 報.mp4", Size: 14 * mb},
			{ID: dir + "/promo_exact.mp4", FullPath: dir + "/promo_exact.mp4", Name: "台湾uu美少女直播 20年信誉保证服务全球_50mb.mp4", Size: 50 * mb},
			{ID: dir + "/promo_big.mp4", FullPath: dir + "/promo_big.mp4", Name: "台湾uu美少女直播 20年信誉保证服务全球_big.mp4", Size: 60 * mb},
			{ID: dir + "/normal_small.mp4", FullPath: dir + "/normal_small.mp4", Name: "花絮.mp4", Size: 10 * mb},
			{ID: dir + "/normal_big.mp4", FullPath: dir + "/normal_big.mp4", Name: "044.mp4", Size: 596 * mb},
			{ID: dir + "/ad.txt", FullPath: dir + "/ad.txt", Name: "最 新 位 址 獲 取.txt", Size: 136},
		}
		mock.subFilesByDir[dir] = files
		mock.searchResults = files

		env := setupExplorerTestEnv(t, mock)
		env.login(t, "secret")
		configureStorage(t, env, map[string]any{
			"backend":     config.BackendCD2,
			"cd2_address": "127.0.0.1:19798",
			"cd2_token":   "tok",
			"engine": map[string]any{
				"min_video_mb": 50,
			},
		})

		assertItems := func(t *testing.T, raw []byte) {
			t.Helper()
			items := decodeMap(t, raw)["items"].([]any)
			byName := make(map[string]map[string]any, len(items))
			for _, it := range items {
				m := it.(map[string]any)
				byName[m["name"].(string)] = m
			}
			for _, tc := range []struct {
				name     string
				wantJunk bool
				wantKind string
			}{
				{"台湾uu美少女直播 20年信誉保证服务全球.mp4", true, "junk"},
				{"社 區 最 新 情 報.mp4", true, "junk"},
				{"台湾uu美少女直播 20年信誉保证服务全球_50mb.mp4", false, "video"},
				{"台湾uu美少女直播 20年信誉保证服务全球_big.mp4", false, "video"},
				{"花絮.mp4", false, "video"},
				{"044.mp4", false, "video"},
				{"最 新 位 址 獲 取.txt", true, "junk"},
			} {
				got, ok := byName[tc.name]
				if !ok {
					t.Fatalf("missing item %q in response", tc.name)
				}
				if got["is_junk"] != tc.wantJunk || got["kind"] != tc.wantKind {
					t.Errorf("%q: got is_junk=%v kind=%v, want is_junk=%v kind=%q", tc.name, got["is_junk"], got["kind"], tc.wantJunk, tc.wantKind)
				}
			}
		}

		resp, raw := env.doJSON(t, http.MethodGet, "/api/explorer/list?ref="+url.QueryEscape(dir), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("list status=%d body=%s", resp.StatusCode, raw)
		}
		assertItems(t, raw)

		resp, raw = env.doJSON(t, http.MethodGet, "/api/explorer/search?ref="+url.QueryEscape(dir)+"&q=mp4", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("search status=%d body=%s", resp.StatusCode, raw)
		}
		assertItems(t, raw)
	})

	t.Run("115_listdir_and_zero_min_video_mb_guard", func(t *testing.T) {
		mock115 := &apiMock115ExplorerStorage{
			apiMockStorage: newAPIMockStorage(),
			dirItems: map[string][]storage.Entry{
				"100": {
					{ID: "1", Name: "社 區 最 新 情 報.mp4", Size: 14 * mb},
					{ID: "2", Name: "clip.mp4", Size: 14 * mb},
				},
			},
		}
		env := setupExplorerTestEnv(t, mock115)
		env.login(t, "secret")
		configureStorage(t, env, map[string]any{
			"backend":     config.Backend115,
			"cookies_115": "UID=1_A1_1; CID=c; SEID=s",
			"engine": map[string]any{
				"min_video_mb": 50,
			},
		})

		resp, raw := env.doJSON(t, http.MethodGet, "/api/explorer/list?ref=100", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("115 list status=%d body=%s", resp.StatusCode, raw)
		}
		items := decodeMap(t, raw)["items"].([]any)
		for _, it := range items {
			m := it.(map[string]any)
			switch m["name"].(string) {
			case "社 區 最 新 情 報.mp4":
				if m["is_junk"] != true || m["kind"] != "junk" {
					t.Fatalf("expected 115 small promo video as junk, got %+v", m)
				}
			case "clip.mp4":
				if m["is_junk"] != false || m["kind"] != "video" {
					t.Fatalf("expected 115 small normal video as video, got %+v", m)
				}
			}
		}

		// Unit check: minVideoBytes == 0 never marks any video as junk.
		item := classifyEntry(storage.Entry{ID: "1", Name: "社 區 最 新 情 報.mp4", Size: 14 * mb}, config.DefaultWords(), 0)
		if item.IsJunk || item.Kind != "video" {
			t.Fatalf("minVideoBytes=0 must never mark video as junk, got %+v", item)
		}
	})
}
