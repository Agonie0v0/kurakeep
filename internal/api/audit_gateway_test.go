package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

type mock115PathExplorerStorage struct {
	*apiMock115ExplorerStorage
	pathToCID     map[string]string
	uploaded      map[string][]byte
	downloadByRef map[string]*storage.DownloadSource
}

func (m *mock115PathExplorerStorage) ResolveDir(_ context.Context, ref string) (string, error) {
	s := strings.TrimSpace(ref)
	if s == "" || s == "/" || s == "0" {
		return "0", nil
	}
	if isAllDigits(s) {
		return s, nil
	}
	cleaned := cleanSlashPath(s)
	if cid, ok := m.pathToCID[cleaned]; ok {
		return cid, nil
	}
	return "", fmt.Errorf("dir not found: %s", cleaned)
}

func (m *mock115PathExplorerStorage) UploadFile(_ context.Context, parentDirID, fileName string, content []byte, _ *storage.Pacer) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.uploaded == nil {
		m.uploaded = make(map[string][]byte)
	}
	key := parentDirID + "/" + fileName
	m.uploaded[key] = append([]byte(nil), content...)
	return key, nil
}

func (m *mock115PathExplorerStorage) GetDownloadSource(_ context.Context, fileID string, _ storage.DownloadOptions) (*storage.DownloadSource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if src, ok := m.downloadByRef[fileID]; ok {
		return src, nil
	}
	return nil, fmt.Errorf("missing download source for %s", fileID)
}

func (m *mock115PathExplorerStorage) DownloadBytes(_ context.Context, _ string, _ int64, _ storage.DownloadOptions) ([]byte, error) {
	return nil, nil
}

func TestExplorerNestedAnd115AncestorProtection(t *testing.T) {
	// Part A: CD2 nested ancestor & slash-less ref protection.
	cd2Mock := newAPIMockExplorerStorage(config.BackendCD2)
	cd2Env := setupExplorerTestEnv(t, cd2Mock)
	cd2Env.login(t, "secret")
	configureStorage(t, cd2Env, map[string]any{
		"backend":     config.BackendCD2,
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
		"mixed_inbox": "/115/Media/Inbox",
		"jav_library": "/115/Media/Library",
	})

	protectedCD2Refs := []string{
		"/",
		"/115",
		"115",
		"/115/Media",
		"115/Media",
		"115/Media/",
		"/115/Media/Inbox",
		"115/Media/Inbox",
		"/115/Media/Library",
	}
	for _, ref := range protectedCD2Refs {
		if resp, _ := cd2Env.doJSON(t, http.MethodPost, "/api/explorer/delete", map[string]any{
			"refs": []string{ref},
		}); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("CD2 delete(%q) status = %d, want 400", ref, resp.StatusCode)
		}
		if resp, _ := cd2Env.doJSON(t, http.MethodPost, "/api/explorer/delete", map[string]any{
			"refs":      []string{ref},
			"permanent": true,
		}); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("CD2 permanent delete(%q) status = %d, want 400", ref, resp.StatusCode)
		}
		if resp, _ := cd2Env.doJSON(t, http.MethodPost, "/api/explorer/rename", map[string]any{
			"id":       ref,
			"new_name": "hacked",
		}); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("CD2 rename(%q) status = %d, want 400", ref, resp.StatusCode)
		}
		if resp, _ := cd2Env.doJSON(t, http.MethodPost, "/api/explorer/move", map[string]any{
			"refs":     []string{ref},
			"dest_ref": "/115/Other",
		}); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("CD2 move(%q) status = %d, want 400", ref, resp.StatusCode)
		}
	}

	// Slash-less self/subpath move & copy on CD2 must also be blocked.
	for _, src := range []string{"115/Other", "115/Other/sub"} {
		if resp, _ := cd2Env.doJSON(t, http.MethodPost, "/api/explorer/move", map[string]any{
			"refs":     []string{src},
			"dest_ref": "/115/Other/sub/child",
		}); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("CD2 slash-less move(%q -> subpath) status = %d, want 400", src, resp.StatusCode)
		}
		if resp, _ := cd2Env.doJSON(t, http.MethodPost, "/api/explorer/copy", map[string]any{
			"refs":     []string{src},
			"dest_ref": "/115/Other/sub/child",
		}); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("CD2 slash-less copy(%q -> subpath) status = %d, want 400", src, resp.StatusCode)
		}
	}

	// Child file inside inbox and non-ancestor sibling directory remain operable.
	cd2Mock.ensurePath("/115/Media/Inbox")
	cd2Mock.addFile("/115/Media/Inbox", "junk.txt", 12, 100)
	cd2Mock.addDir("/115/Media", "Other", 100)
	for _, okRef := range []string{"/115/Media/Inbox/junk.txt", "/115/Media/Other"} {
		if resp, raw := cd2Env.doJSON(t, http.MethodPost, "/api/explorer/delete", map[string]any{
			"refs": []string{okRef},
		}); resp.StatusCode != http.StatusOK {
			t.Fatalf("CD2 delete allowed ref %q failed: status=%d body=%s", okRef, resp.StatusCode, raw)
		}
	}

	// Part B: 115 path-configured inbox resolves path & ancestor prefixes to numeric CIDs.
	p115 := &mock115PathExplorerStorage{
		apiMock115ExplorerStorage: &apiMock115ExplorerStorage{
			apiMockStorage: newAPIMockStorage(),
			dirItems:       map[string][]storage.Entry{},
		},
		pathToCID: map[string]string{
			"/A":         "10",
			"/A/B":       "20",
			"/A/B/Inbox": "30",
		},
	}
	p115.nodes["31"] = &apiMockNode{id: "31", parentID: "30", name: "file.txt", size: 5}
	p115.nodes["40"] = &apiMockNode{id: "40", parentID: "20", name: "Sibling", isDir: true}

	env115 := setupExplorerTestEnv(t, p115)
	env115.login(t, "secret")
	configureStorage(t, env115, map[string]any{
		"backend":     config.Backend115,
		"cookies_115": "UID=1_A1_1; CID=c; SEID=s",
		"mixed_inbox": "/A/B/Inbox",
		"cn_library":  "900",
	})

	protected115Refs := []string{"0", "/", "10", "20", "30", "900", "/A", "A", "A/B", "/A/B/Inbox"}
	for _, ref := range protected115Refs {
		if resp, _ := env115.doJSON(t, http.MethodPost, "/api/explorer/delete", map[string]any{
			"refs": []string{ref},
		}); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("115 delete(%q) status = %d, want 400", ref, resp.StatusCode)
		}
		if resp, _ := env115.doJSON(t, http.MethodPost, "/api/explorer/rename", map[string]any{
			"id":       ref,
			"new_name": "renamed",
		}); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("115 rename(%q) status = %d, want 400", ref, resp.StatusCode)
		}
		if resp, _ := env115.doJSON(t, http.MethodPost, "/api/explorer/move", map[string]any{
			"refs":     []string{ref},
			"dest_ref": "999",
		}); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("115 move(%q) status = %d, want 400", ref, resp.StatusCode)
		}
	}

	// Non-protected child CID "31" and sibling CID "40" are allowed on 115.
	if resp, raw := env115.doJSON(t, http.MethodPost, "/api/explorer/move", map[string]any{
		"refs":     []string{"31", "40"},
		"dest_ref": "999",
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("115 move allowed CIDs failed: status=%d body=%s", resp.StatusCode, raw)
	}
}

func TestExplorer115CapabilitiesUploadCapAndDownloadName(t *testing.T) {
	fileData := []byte("115-video-stream")
	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write(fileData)
	}))
	t.Cleanup(upSrv.Close)

	p115 := &mock115PathExplorerStorage{
		apiMock115ExplorerStorage: &apiMock115ExplorerStorage{
			apiMockStorage: newAPIMockStorage(),
			dirItems: map[string][]storage.Entry{
				"0":   {{ID: "100", Name: "Inbox", IsDir: true}},
				"100": {{ID: "555", Name: "SSIS-001.mp4", Size: int64(len(fileData))}},
			},
		},
		downloadByRef: map[string]*storage.DownloadSource{
			"555": {URL: upSrv.URL + "/dl"},
		},
	}

	env := setupExplorerTestEnv(t, p115)
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"backend":     config.Backend115,
		"cookies_115": "UID=1_A1_1; CID=c; SEID=s",
		"mixed_inbox": "100",
	})

	// 1. 115 root vs non-root capabilities.
	resp, raw := env.doJSON(t, http.MethodGet, "/api/explorer/list?ref=0", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("115 list root status=%d body=%s", resp.StatusCode, raw)
	}
	rootCaps := decodeMap(t, raw)["capabilities"].(map[string]any)
	if rootCaps["can_search"] != true || rootCaps["can_download"] != true || rootCaps["can_offline_download"] != false || rootCaps["can_upload"] != false {
		t.Fatalf("unexpected 115 root capabilities: %+v", rootCaps)
	}

	resp, raw = env.doJSON(t, http.MethodGet, "/api/explorer/list?ref=100", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("115 list subdir status=%d body=%s", resp.StatusCode, raw)
	}
	subCaps := decodeMap(t, raw)["capabilities"].(map[string]any)
	for _, k := range []string{"can_search", "can_offline_download", "can_move", "can_upload", "can_download"} {
		if subCaps[k] != true {
			t.Fatalf("expected 115 non-root %s=true, got %+v", k, subCaps)
		}
	}
	if subCaps["read_only"] != false {
		t.Fatalf("expected 115 non-root read_only=false, got %+v", subCaps)
	}

	// 2. Download ?name= forwards filename through mode=url -> mode=stream.
	resp, raw = env.doJSON(t, http.MethodGet, "/api/explorer/download?ref=555&mode=url&name="+url.QueryEscape("SSIS-001.mp4"), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("115 download mode=url status=%d body=%s", resp.StatusCode, raw)
	}
	dlMeta := decodeMap(t, raw)
	streamURL, _ := dlMeta["url"].(string)
	if dlMeta["name"] != "SSIS-001.mp4" || !strings.Contains(streamURL, "name=SSIS-001.mp4") {
		t.Fatalf("download mode=url lost name param: %s", raw)
	}
	dlResp, err := env.client.Get(env.httpTS.URL + streamURL)
	if err != nil {
		t.Fatalf("115 download stream error=%v", err)
	}
	dlBytes, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK || !bytes.Equal(dlBytes, fileData) {
		t.Fatalf("115 download stream status=%d body=%q", dlResp.StatusCode, dlBytes)
	}
	if cd := dlResp.Header.Get("Content-Disposition"); !strings.Contains(cd, "SSIS-001.mp4") {
		t.Fatalf("expected SSIS-001.mp4 in Content-Disposition, got %q", cd)
	}

	// 3. Upload body cap on 115 fallback uploader & spool cap on CD2 file-first multipart.
	origFallbackCap := maxExplorerFallbackUploadBytes
	origSpoolCap := maxExplorerSpoolBytes
	t.Cleanup(func() {
		maxExplorerFallbackUploadBytes = origFallbackCap
		maxExplorerSpoolBytes = origSpoolCap
	})
	maxExplorerFallbackUploadBytes = 128

	postUpload := func(targetEnv *testEnv, payload []byte, fileFirst bool, parent string) *http.Response {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		if !fileFirst {
			_ = mw.WriteField("parent_ref", parent)
		}
		fw, _ := mw.CreateFormFile("file", "sample.bin")
		_, _ = fw.Write(payload)
		if fileFirst {
			_ = mw.WriteField("parent_ref", parent)
		}
		_ = mw.Close()
		req, _ := http.NewRequest(http.MethodPost, targetEnv.httpTS.URL+"/api/explorer/upload", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("X-Requested-With", "KuraKeep")
		res, err := targetEnv.client.Do(req)
		if err != nil {
			t.Fatalf("upload request error=%v", err)
		}
		_, _ = io.ReadAll(res.Body)
		_ = res.Body.Close()
		return res
	}

	if res := postUpload(env, bytes.Repeat([]byte("a"), 64), false, "100"); res.StatusCode != http.StatusOK {
		t.Fatalf("small 115 upload status=%d, want 200", res.StatusCode)
	}
	if res := postUpload(env, bytes.Repeat([]byte("a"), 256), false, "100"); res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized 115 upload status=%d, want 413", res.StatusCode)
	}

	cd2Mock := newAPIMockExplorerStorage(config.BackendCD2)
	cd2Env := setupExplorerTestEnv(t, cd2Mock)
	cd2Env.login(t, "secret")
	configureStorage(t, cd2Env, map[string]any{
		"backend":     config.BackendCD2,
		"cd2_address": "127.0.0.1:19798",
		"cd2_token":   "tok",
	})
	maxExplorerSpoolBytes = 256
	if res := postUpload(cd2Env, bytes.Repeat([]byte("b"), 1024), true, "/115/inbox"); res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized file-first spooled upload status=%d, want 413", res.StatusCode)
	}
}

func TestOffline115RootFallbackAndTrackedHashesKV(t *testing.T) {
	mock := &apiMockOfflineStorage{
		apiMockStorage: newAPIMockStorage(),
		backendName:    config.Backend115,
		addHashes:      []string{"  HASH-FROM-BACKEND  "},
	}
	env := setupOfflineTestEnv(t, mock)
	env.login(t, "secret")
	configureStorage(t, env.testEnv, map[string]any{
		"backend":     config.Backend115,
		"cookies_115": "UID=1_A1_1; CID=c; SEID=s",
		"mixed_inbox": "777",
	})

	// 1. target_dir="0" falls back to configured inbox "777" on 115.
	magnetHash := "abcdef0123456789abcdef0123456789abcdef01"
	resp, raw := env.doJSON(t, http.MethodPost, "/api/offline/tasks", map[string]any{
		"urls":       []string{"magnet:?xt=urn:btih:" + strings.ToUpper(magnetHash)},
		"target_dir": "0",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["target_dir"] != "777" {
		t.Fatalf("115 target_dir=0 fallback failed: status=%d body=%s", resp.StatusCode, raw)
	}

	// Verify KV "offline_tracked_hashes" recorded both returned hash and magnet info_hash (lowercased).
	readTracked := func() []string {
		t.Helper()
		kvRaw, ok, err := env.db.GetKV(context.Background(), kvOfflineTrackedHashes)
		if err != nil || !ok {
			t.Fatalf("GetKV(%s) ok=%v err=%v", kvOfflineTrackedHashes, ok, err)
		}
		var list []string
		if err := json.Unmarshal([]byte(kvRaw), &list); err != nil {
			t.Fatalf("unmarshal tracked hashes %q: %v", kvRaw, err)
		}
		return list
	}
	tracked := readTracked()
	if len(tracked) != 2 || tracked[0] != "hash-from-backend" || tracked[1] != magnetHash {
		t.Fatalf("unexpected tracked hashes after magnet submit: %v", tracked)
	}

	// 2. Torrent upload also records torrent InfoHash and caps tracked list to 200 items.
	preseed := make([]string, 205)
	for i := range preseed {
		preseed[i] = fmt.Sprintf("old-hash-%03d", i)
	}
	seedBytes, _ := json.Marshal(preseed)
	if err := env.db.SetKV(context.Background(), kvOfflineTrackedHashes, string(seedBytes)); err != nil {
		t.Fatalf("SetKV seed: %v", err)
	}

	torBytes, torHash := makeTestTorrent(t, "CapTest.mp4")
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	_ = mw.WriteField("target_dir", "0")
	fw, _ := mw.CreateFormFile("torrent", "cap.torrent")
	_, _ = fw.Write(torBytes)
	_ = mw.Close()

	req, _ := http.NewRequest(http.MethodPost, env.offlineTS.URL+"/api/offline/tasks", &mp)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Requested-With", "KuraKeep")
	mpResp, err := env.client.Do(req)
	if err != nil {
		t.Fatalf("multipart offline add error=%v", err)
	}
	_, _ = io.ReadAll(mpResp.Body)
	_ = mpResp.Body.Close()
	if mpResp.StatusCode != http.StatusOK {
		t.Fatalf("multipart offline add status=%d", mpResp.StatusCode)
	}

	tracked = readTracked()
	if len(tracked) != maxOfflineTrackedHashes {
		t.Fatalf("tracked hashes len = %d, want %d", len(tracked), maxOfflineTrackedHashes)
	}
	if tracked[len(tracked)-1] != strings.ToLower(torHash) {
		t.Fatalf("expected newest torrent hash %q at tail, got %q", strings.ToLower(torHash), tracked[len(tracked)-1])
	}

	// 3. When no inbox is configured, target_dir="0" is rejected with 400.
	configureStorage(t, env.testEnv, map[string]any{
		"mixed_inbox": "",
		"jav_inbox":   "",
		"cn_inbox":    "",
	})
	if resp, _ := env.doJSON(t, http.MethodPost, "/api/offline/tasks", map[string]any{
		"urls":       []string{"https://example.com/v.mp4"},
		"target_dir": "0",
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unconfigured inbox with target_dir=0 status=%d, want 400", resp.StatusCode)
	}
}

func TestAuthSessionSecretRotationAndLoginRateLimit(t *testing.T) {
	env := setupTestEnv(t, "initpass")

	var curNow atomic.Int64
	curNow.Store(time.Unix(1700000000, 0).UnixNano())
	env.srv.auth.nowFn = func() time.Time {
		return time.Unix(0, curNow.Load())
	}

	// Browser A and Browser B both log in with initial credentials.
	jarB, _ := cookiejar.New(nil)
	clientB := &http.Client{Jar: jarB, Timeout: 5 * time.Second}

	env.login(t, "initpass")
	if resp, raw := doTestRequest(t, clientB, http.MethodPost, env.httpTS.URL+"/api/auth/login", map[string]string{
		"username": "admin",
		"password": "initpass",
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("clientB login failed: status=%d body=%s", resp.StatusCode, raw)
	}

	secretBefore, _, _ := env.db.GetKV(context.Background(), kvSessionSecret)

	// Browser A changes password -> kvSessionSecret rotates, Browser A stays logged in, Browser B is kicked out (401).
	resp, raw := env.doJSON(t, http.MethodPost, "/api/auth/password", map[string]string{
		"old_password": "initpass",
		"new_password": "rotated99",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("change password status=%d body=%s", resp.StatusCode, raw)
	}
	secretAfter, _, _ := env.db.GetKV(context.Background(), kvSessionSecret)
	if secretAfter == "" || secretAfter == secretBefore {
		t.Fatalf("expected kvSessionSecret to rotate, before=%q after=%q", secretBefore, secretAfter)
	}

	if respA, _ := env.doJSON(t, http.MethodGet, "/api/status", nil); respA.StatusCode != http.StatusOK {
		t.Fatalf("Browser A should remain authenticated with rotated cookie, got %d", respA.StatusCode)
	}
	if respB, _ := doTestRequest(t, clientB, http.MethodGet, env.httpTS.URL+"/api/status", nil); respB.StatusCode != http.StatusUnauthorized {
		t.Fatalf("Browser B old session token must be invalidated after password change, got %d", respB.StatusCode)
	}

	// Untrusted proxy check: without KURAKEEP_TRUSTED_PROXIES, X-Forwarded-For & X-Forwarded-Proto are ignored.
	loginAsIP := func(ip, password string) (*http.Response, []byte) {
		b, _ := json.Marshal(map[string]string{"username": "admin", "password": password})
		req, _ := http.NewRequest(http.MethodPost, env.httpTS.URL+"/api/auth/login", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", ip)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("loginAsIP(%s) error=%v", ip, err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res, body
	}

	t.Setenv("KURAKEEP_TRUSTED_PROXIES", "")
	for i := 1; i <= 5; i++ {
		res, _ := loginAsIP(fmt.Sprintf("198.51.100.%d", 100+i), "wrong-pass")
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("untrusted XFF attempt %d status=%d, want 401", i, res.StatusCode)
		}
	}
	// Rotating spoofed X-Forwarded-For still locks real RemoteAddr (127.0.0.1) without KURAKEEP_TRUSTED_PROXIES!
	if res, _ := loginAsIP("198.51.100.199", "rotated99"); res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("untrusted XFF bypass succeeded: status=%d, want 429", res.StatusCode)
	}
	curNow.Add(int64(61 * time.Second))
	if res, _ := loginAsIP("198.51.100.200", "rotated99"); res.StatusCode != http.StatusOK {
		t.Fatalf("real IP did not recover after lockout: status=%d", res.StatusCode)
	}

	// Enable trusted proxy parsing and verify right-to-left stripping + X-Forwarded-Proto gating.
	t.Setenv("KURAKEEP_TRUSTED_PROXIES", "127.0.0.1/32,10.0.0.0/8")
	spoofReq, _ := http.NewRequest(http.MethodPost, env.httpTS.URL+"/api/auth/login", nil)
	spoofReq.RemoteAddr = "127.0.0.1:12345"
	spoofReq.Header.Set("X-Forwarded-For", "192.0.2.99, 203.0.113.42, 10.0.0.7")
	spoofReq.Header.Set("X-Forwarded-Proto", "https")
	if got := clientIPFromRequest(spoofReq); got != "203.0.113.42" {
		t.Fatalf("right-to-left XFF extraction = %q, want 203.0.113.42", got)
	}
	if !isHTTPSRequest(spoofReq) {
		t.Fatal("expected isHTTPSRequest=true from trusted proxy")
	}
	untrustedProtoReq, _ := http.NewRequest(http.MethodGet, "http://example.com/", nil)
	untrustedProtoReq.RemoteAddr = "203.0.113.42:12345"
	untrustedProtoReq.Header.Set("X-Forwarded-Proto", "https")
	if isHTTPSRequest(untrustedProtoReq) {
		t.Fatal("expected isHTTPSRequest=false from untrusted RemoteAddr")
	}

	// Brute-force login rate limiting with trusted proxy: 5 failures within 5 minutes -> 6th attempt returns 429.
	for i := 1; i <= 5; i++ {
		res, _ := loginAsIP("198.51.100.10", "wrong-pass")
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d status=%d, want 401", i, res.StatusCode)
		}
	}
	// 6th attempt within lockout window must return 429 even if password is correct.
	res429, body429 := loginAsIP("198.51.100.10", "rotated99")
	if res429.StatusCode != http.StatusTooManyRequests || !strings.Contains(string(body429), "登录尝试过于频繁，请稍后再试") {
		t.Fatalf("expected 429 lockout message, got status=%d body=%s", res429.StatusCode, body429)
	}
	if res429.Header.Get("Retry-After") == "" {
		t.Fatalf("expected Retry-After header on 429 response")
	}

	// Different IP is unaffected; 4 failures cleared upon successful login.
	for i := 1; i <= 4; i++ {
		if r, _ := loginAsIP("198.51.100.20", "wrong-pass"); r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("ip2 attempt %d status=%d", i, r.StatusCode)
		}
	}
	if r, _ := loginAsIP("198.51.100.20", "rotated99"); r.StatusCode != http.StatusOK {
		t.Fatalf("ip2 valid login on 5th try status=%d, want 200", r.StatusCode)
	}
	if r, _ := loginAsIP("198.51.100.20", "wrong-pass"); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("ip2 counter should have reset after success, got %d", r.StatusCode)
	}

	// Advance clock past 1-minute lockout -> locked IP recovers.
	curNow.Add(int64(61 * time.Second))
	if r, _ := loginAsIP("198.51.100.10", "rotated99"); r.StatusCode != http.StatusOK {
		t.Fatalf("locked IP should recover after 1m lockout expires, got %d", r.StatusCode)
	}

	// Account-level lockout across rotating distinct IPs.
	for i := 1; i <= loginAccountMaxFailures; i++ {
		ip := fmt.Sprintf("198.51.101.%d", i)
		if r, _ := loginAsIP(ip, "wrong-pass"); r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("account spray %d status=%d", i, r.StatusCode)
		}
	}
	if r, _ := loginAsIP("198.51.101.250", "rotated99"); r.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected account-level 429 lockout from fresh IP, got %d", r.StatusCode)
	}
	curNow.Add(int64(61 * time.Second))

	// Session revocation on logout: replaying an issued cookie after POST /api/auth/logout MUST fail with 401.
	revJar, _ := cookiejar.New(nil)
	revClient := &http.Client{Jar: revJar, Timeout: 5 * time.Second}
	loginResp, loginRaw := doTestRequest(t, revClient, http.MethodPost, env.httpTS.URL+"/api/auth/login", map[string]string{
		"username": "admin",
		"password": "rotated99",
	})
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("revocation login failed: %d %s", loginResp.StatusCode, loginRaw)
	}
	var sessionCookie *http.Cookie
	for _, c := range loginResp.Cookies() {
		if c.Name == sessionCookieName {
			sessionCookie = c
			break
		}
	}
	if sessionCookie == nil || sessionCookie.Value == "" {
		t.Fatal("missing session cookie on login")
	}
	if resp, _ := doTestRequest(t, revClient, http.MethodPost, env.httpTS.URL+"/api/auth/logout", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("logout failed: %d", resp.StatusCode)
	}
	replayReq, _ := http.NewRequest(http.MethodGet, env.httpTS.URL+"/api/status", nil)
	replayReq.AddCookie(sessionCookie)
	replayResp, err := http.DefaultClient.Do(replayReq)
	if err != nil {
		t.Fatalf("replay request err=%v", err)
	}
	replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replayed revoked session token got %d, want 401", replayResp.StatusCode)
	}

	// Security response headers and CSRF protections on cookie-authenticated write routes.
	secResp, _ := env.doJSON(t, http.MethodGet, "/api/status", nil)
	if secResp.Header.Get("X-Content-Type-Options") != "nosniff" ||
		secResp.Header.Get("X-Frame-Options") != "DENY" ||
		secResp.Header.Get("Referrer-Policy") != "no-referrer" ||
		!strings.Contains(secResp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("missing security headers: %+v", secResp.Header)
	}

	// Cross-origin Origin, Sec-Fetch-Site, and text/plain / form-urlencoded disguise must be rejected.
	csrfCases := []struct {
		name        string
		origin      string
		secFetch    string
		contentType string
		wantStatus  int
	}{
		{"cross origin", "https://evil.example", "", "application/json", http.StatusForbidden},
		{"null origin", "null", "", "application/json", http.StatusForbidden},
		{"sec-fetch cross-site", "", "cross-site", "application/json", http.StatusForbidden},
		{"sec-fetch same-site", "", "same-site", "application/json", http.StatusForbidden},
		{"text/plain disguise", "", "same-origin", "text/plain", http.StatusUnsupportedMediaType},
		{"form-urlencoded disguise", "", "same-origin", "application/x-www-form-urlencoded", http.StatusUnsupportedMediaType},
	}
	for _, tc := range csrfCases {
		req, _ := http.NewRequest(http.MethodPut, env.httpTS.URL+"/api/words", strings.NewReader(`{}`))
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.secFetch != "" {
			req.Header.Set("Sec-Fetch-Site", tc.secFetch)
		}
		if tc.contentType != "" {
			req.Header.Set("Content-Type", tc.contentType)
		}
		resp, err := env.client.Do(req)
		if err != nil {
			t.Fatalf("%s request err=%v", tc.name, err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.wantStatus {
			t.Fatalf("CSRF case %q got %d, want %d", tc.name, resp.StatusCode, tc.wantStatus)
		}
	}
	// Cookie-authenticated empty-body write without Origin, Sec-Fetch-Site, Content-Type, or X-Requested-With MUST be rejected.
	bareWriteReq, _ := http.NewRequest(http.MethodPost, env.httpTS.URL+"/api/words/reset", nil)
	bareWriteResp, err := env.client.Do(bareWriteReq)
	if err != nil {
		t.Fatalf("bare write request err=%v", err)
	}
	bareWriteResp.Body.Close()
	if bareWriteResp.StatusCode != http.StatusForbidden {
		t.Fatalf("cookie-authenticated bare write without X-Requested-With got %d, want 403", bareWriteResp.StatusCode)
	}
	// Adding X-Requested-With allows cookie-authenticated empty-body write.
	xhrWriteReq, _ := http.NewRequest(http.MethodPost, env.httpTS.URL+"/api/words/reset", nil)
	xhrWriteReq.Header.Set("X-Requested-With", "KuraKeep")
	xhrWriteResp, err := env.client.Do(xhrWriteReq)
	if err != nil {
		t.Fatalf("xhr write request err=%v", err)
	}
	xhrWriteResp.Body.Close()
	if xhrWriteResp.StatusCode != http.StatusOK {
		t.Fatalf("cookie-authenticated bare write with X-Requested-With got %d, want 200", xhrWriteResp.StatusCode)
	}

	// Same-origin Origin + Sec-Fetch-Site=same-origin + JSON succeeds.
	sameOriginReq, _ := http.NewRequest(http.MethodPost, env.httpTS.URL+"/api/words/reset", nil)
	sameOriginReq.Header.Set("Origin", env.httpTS.URL)
	sameOriginReq.Header.Set("Sec-Fetch-Site", "same-origin")
	sameOriginResp, err := env.client.Do(sameOriginReq)
	if err != nil {
		t.Fatalf("same-origin request err=%v", err)
	}
	sameOriginResp.Body.Close()
	if sameOriginResp.StatusCode != http.StatusOK {
		t.Fatalf("same-origin write request got %d, want 200", sameOriginResp.StatusCode)
	}

	// Bounded map size check under 1200 distinct IPs.
	for i := range 1200 {
		ip := fmt.Sprintf("203.0.%d.%d", (i/250)%256, (i%250)+1)
		env.srv.auth.recordLoginFailure(ip)
	}
	env.srv.auth.loginMu.Lock()
	trackedCount := len(env.srv.auth.loginAttempts)
	env.srv.auth.loginMu.Unlock()
	if trackedCount > loginMaxTrackedIPs {
		t.Fatalf("loginAttempts map grew to %d, want <= %d", trackedCount, loginMaxTrackedIPs)
	}
}

func TestCoverRemoteImageSSRFAndRedirectProtection(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")

	h := &db.HistoryItem{
		Ts: 1700000100, MediaType: "cn", Action: "ingested",
		OriginalName: "cover.mp4", JavTitle: "封面测试", TargetDir: "/media/cn/封面测试",
	}
	if err := env.db.InsertHistory(context.Background(), h); err != nil {
		t.Fatalf("InsertHistory: %v", err)
	}

	// 1. Direct literal private / loopback / metadata / CGNAT / localhost URLs are blocked.
	blockedURLs := []string{
		"http://127.0.0.1:8080/a.jpg",
		"http://localhost:8080/a.jpg",
		"http://[::1]:8080/a.jpg",
		"http://[::ffff:127.0.0.1]/a.jpg",
		"http://10.0.0.8/a.jpg",
		"http://172.16.10.2/a.jpg",
		"http://192.168.1.1/a.jpg",
		"http://169.254.169.254/latest/meta-data/",
		"http://[fe80::1]/a.jpg",
		"http://100.100.100.200/latest/meta-data/",
		"http://0.0.0.0/a.jpg",
		"http://224.0.0.1/a.jpg",
		"ftp://93.184.216.34/a.jpg",
	}
	for _, bad := range blockedURLs {
		resp, raw := env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/history/%d/cover/upload", h.ID), map[string]string{
			"image_url": bad,
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("SSRF URL %q status=%d body=%s, want 400", bad, resp.StatusCode, raw)
		}
	}

	// Build a valid JPEG image for mock public image server tests.
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			img.SetRGBA(x, y, color.RGBA{R: 40, G: 120, B: 200, A: 255})
		}
	}
	var jpgBuf bytes.Buffer
	_ = jpeg.Encode(&jpgBuf, img, &jpeg.Options{Quality: 85})

	mockPublicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(jpgBuf.Bytes())
		case "/hop1":
			http.Redirect(w, r, "http://cdn.public.example/hop2", http.StatusFound)
		case "/hop2":
			http.Redirect(w, r, "http://cdn.public.example/hop3", http.StatusFound)
		case "/hop3":
			http.Redirect(w, r, "http://cdn.public.example/ok.jpg", http.StatusFound)
		case "/too-many-1":
			http.Redirect(w, r, "http://cdn.public.example/too-many-2", http.StatusFound)
		case "/too-many-2":
			http.Redirect(w, r, "http://cdn.public.example/too-many-3", http.StatusFound)
		case "/too-many-3":
			http.Redirect(w, r, "http://cdn.public.example/too-many-4", http.StatusFound)
		case "/too-many-4":
			http.Redirect(w, r, "http://cdn.public.example/ok.jpg", http.StatusFound)
		case "/redirect-metadata":
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
		case "/redirect-rebind":
			http.Redirect(w, r, "http://rebind.internal.example/secret.jpg", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mockPublicSrv.Close)

	origLookup := remoteImageLookupNetIP
	origDial := remoteImageDialTarget
	t.Cleanup(func() {
		remoteImageLookupNetIP = origLookup
		remoteImageDialTarget = origDial
	})

	remoteImageLookupNetIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "cdn.public.example":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		case "rebind.internal.example":
			return []netip.Addr{netip.MustParseAddr("10.10.0.5")}, nil
		default:
			return nil, fmt.Errorf("unknown test host %s", host)
		}
	}
	mockListenerAddr := mockPublicSrv.Listener.Addr().String()
	remoteImageDialTarget = func(ctx context.Context, network, target string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(target)
		if host != "93.184.216.34" {
			return nil, fmt.Errorf("unexpected dial to non-public IP %s", target)
		}
		var d net.Dialer
		return d.DialContext(ctx, network, mockListenerAddr)
	}

	// 2. DNS rebinding & 302 redirect to metadata/internal host & >3 redirects are all blocked.
	for _, bad := range []string{
		"http://rebind.internal.example/a.jpg",
		"http://cdn.public.example/redirect-metadata",
		"http://cdn.public.example/redirect-rebind",
		"http://cdn.public.example/too-many-1",
	} {
		if _, err := fetchRemoteImage(context.Background(), bad); err == nil {
			t.Fatalf("fetchRemoteImage(%q) succeeded, expected SSRF/redirect block", bad)
		}
	}

	// 3. Up to 3 safe public redirects succeed.
	gotBytes, err := fetchRemoteImage(context.Background(), "http://cdn.public.example/hop1")
	if err != nil || !bytes.Equal(gotBytes, jpgBuf.Bytes()) {
		t.Fatalf("3-redirect public image fetch failed: err=%v len=%d", err, len(gotBytes))
	}
}

func TestInstantOverridesSecretClearSentinelAndPrivateImageCache(t *testing.T) {
	var lastFactoryCfg config.AppConfig
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ms := newAPIMockStorage()
	ms.ensurePath("/unsaved-root/inbox")
	tpdbImgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xD9})
	}))
	t.Cleanup(tpdbImgSrv.Close)

	var overrideTokenSeen string
	overrideScraperFactory := func(cfg config.AppConfig) (*scraper.Engine, error) {
		overrideTokenSeen = cfg.Scraper.Providers["FANZA"].Token
		se, err := scraper.New(scraper.Config{
			TimeoutSec:             2,
			ProviderPriority:       []string{"FANZA"},
			AllowPrivateImageHosts: true,
		})
		if err != nil {
			return nil, err
		}
		se.Register(&diagMockProvider{name: "FANZA", imgURL: tpdbImgSrv.URL})
		return se, nil
	}

	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(func(cfg config.AppConfig) (storage.Client, error) {
			lastFactoryCfg = cfg
			if cfg.Cd2Token != "unsaved-cd2-token" {
				return nil, fmt.Errorf("invalid cd2 token %q", cfg.Cd2Token)
			}
			return ms, nil
		}),
		engine.WithScraperFactory(overrideScraperFactory),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithScraperFactory(overrideScraperFactory))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	env := &testEnv{
		db:     database,
		ms:     ms,
		srv:    srv,
		httpTS: ts,
		client: &http.Client{Jar: jar, Timeout: 5 * time.Second},
	}
	env.login(t, "secret")

	// Mock Emby and Webhook servers requiring specific tokens.
	embyOverrideSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "unsaved-emby-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ServerName":"UnsavedEmby","Version":"4.9.0"}`))
	}))
	t.Cleanup(embyOverrideSrv.Close)

	var webhookHits atomic.Int32
	webhookOverrideSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webhookHits.Add(1)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(webhookOverrideSrv.Close)

	// 1. Test /api/test/storage & POST /api/dirs with unsaved overrides (DB remains unconfigured!).
	resp, raw := env.doJSON(t, http.MethodPost, "/api/test/storage", map[string]any{
		"backend":     "cd2",
		"cd2_address": "10.9.8.7:19798",
		"cd2_token":   "unsaved-cd2-token",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true || lastFactoryCfg.Cd2Address != "10.9.8.7:19798" {
		t.Fatalf("test/storage override failed: status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/dirs", map[string]any{
		"ref":         "/unsaved-root",
		"backend":     "cd2",
		"cd2_address": "10.9.8.7:19798",
		"cd2_token":   "unsaved-cd2-token",
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "inbox") {
		t.Fatalf("POST /api/dirs override failed: status=%d body=%s", resp.StatusCode, raw)
	}

	// 2. Test /api/scraper/test, /api/test/emby, /api/test/notify with unsaved overrides.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/scraper/test", map[string]any{
		"provider": "FANZA",
		"providers": map[string]any{
			"FANZA": map[string]any{"enabled": true, "token": "unsaved-scr-token"},
		},
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true || overrideTokenSeen != "unsaved-scr-token" {
		t.Fatalf("scraper/test override failed: status=%d body=%s tokenSeen=%q", resp.StatusCode, raw, overrideTokenSeen)
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/test/emby", map[string]any{
		"enabled":  false, // testing connectivity even before flipping enabled switch
		"base_url": embyOverrideSrv.URL,
		"api_key":  "unsaved-emby-key",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true || decodeMap(t, raw)["server_name"] != "UnsavedEmby" {
		t.Fatalf("test/emby override failed: status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/test/notify", map[string]any{
		"enabled":         true,
		"webhook_enabled": true,
		"webhook_url":     webhookOverrideSrv.URL,
		"webhook_secret":  "unsaved-wh-secret",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["ok"] != true || webhookHits.Load() != 1 {
		t.Fatalf("test/notify override failed: status=%d body=%s hits=%d", resp.StatusCode, raw, webhookHits.Load())
	}

	// Verify DB config was NEVER mutated by any of the instant tests!
	savedAfterTests, _ := env.db.LoadConfig(context.Background())
	if savedAfterTests.Cd2Token != "" || savedAfterTests.Scraper.Providers["FANZA"].Token != "" || savedAfterTests.Emby.APIKey != "" || savedAfterTests.Notify.WebhookSecret != "" {
		t.Fatalf("instant-test endpoints leaked unsaved overrides into DB: %+v", savedAfterTests)
	}

	// 3. Secret clearing sentinel "__CLEAR__" in PUT /api/config and POST /api/config/import (mode=full).
	if resp, raw := env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"cd2_token":   "tok-1",
		"cookies_115": "UID=1_a_1;CID=2;SEID=3",
		"scraper": map[string]any{
			"enabled": true,
			"providers": map[string]any{
				"FANZA": map[string]any{"enabled": true, "token": "scr-1"},
			},
		},
		"translator": map[string]any{"api_key": "tr-1"},
		"subtitle": map[string]any{
			"github_token":    "gh-1",
			"xunlei_base_url": "https://xunlei.example",
			"custom_sources": []map[string]any{
				{
					"id":           "sub-custom-1",
					"name":         "Sub Custom",
					"enabled":      true,
					"url_template": "https://sub.example/api?q={number}",
					"headers": map[string]string{
						"Authorization": "Bearer sub-hdr-1",
					},
				},
			},
		},
		"openapi":    map[string]any{"webhook_secret": "oa-1"},
		"tpdb":       map[string]any{"enabled": true, "base_url": tpdbImgSrv.URL, "api_key": "tpdb-1"},
		"ai":         map[string]any{"api_key": "ai-1"},
		"emby":       map[string]any{"api_key": "emby-1"},
		"notify": map[string]any{
			"telegram_bot_token": "tg-1",
			"bark_key":           "bk-1",
			"webhook_secret":     "wh-1",
		},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("seed secrets PUT /api/config status=%d body=%s", resp.StatusCode, raw)
	}

	// Private Cache-Control check on /api/scraper/image and /api/tpdb/image.
	scrImgResp, _ := env.doJSON(t, http.MethodGet, "/api/scraper/image?kind=thumb&provider=FANZA&id=img1", nil)
	if scrImgResp.StatusCode != http.StatusOK || scrImgResp.Header.Get("Cache-Control") != "private, max-age=86400" {
		t.Fatalf("scraper image Cache-Control = %q (status=%d), want 'private, max-age=86400'", scrImgResp.Header.Get("Cache-Control"), scrImgResp.StatusCode)
	}
	tpdbImgResp, _ := env.doJSON(t, http.MethodGet, "/api/tpdb/image?url="+url.QueryEscape(tpdbImgSrv.URL+"/p.jpg"), nil)
	if tpdbImgResp.StatusCode != http.StatusOK || tpdbImgResp.Header.Get("Cache-Control") != "private, max-age=3600" {
		t.Fatalf("tpdb image Cache-Control = %q (status=%d), want 'private, max-age=3600'", tpdbImgResp.Header.Get("Cache-Control"), tpdbImgResp.StatusCode)
	}

	// Full config import: "__CLEAR__" clears specified secrets, while "" preserves remaining secrets.
	curCfg, _ := env.db.LoadConfig(context.Background())
	importPayload := curCfg.RedactedCopy()
	importPayload.Cd2Token = "__CLEAR__"
	fanza := importPayload.Scraper.Providers["FANZA"]
	fanza.Token = "__CLEAR__"
	importPayload.Scraper.Providers["FANZA"] = fanza
	importPayload.Translator.APIKey = "__CLEAR__"
	importPayload.Subtitle.GitHubToken = "__CLEAR__"
	importPayload.Notify.TelegramBotToken = "__CLEAR__"
	importPayload.Emby.APIKey = "__CLEAR__"
	// TPDB.APIKey, Ai.APIKey, Cookies115, BarkKey, WebhookSecret, Subtitle.CustomSources[].Headers, OpenAPI.WebhookSecret are "" -> must be preserved!

	resp, raw = env.doJSON(t, http.MethodPost, "/api/config/import", map[string]any{
		"mode": "full",
		"data": importPayload,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("config/import full with __CLEAR__ status=%d body=%s", resp.StatusCode, raw)
	}
	afterImport, _ := env.db.LoadConfig(context.Background())
	if afterImport.Cd2Token != "" || afterImport.Scraper.Providers["FANZA"].Token != "" || afterImport.Translator.APIKey != "" || afterImport.Notify.TelegramBotToken != "" || afterImport.Emby.APIKey != "" || afterImport.Subtitle.GitHubToken != "" {
		t.Fatalf("expected __CLEAR__ secrets to be cleared on full import: cd2=%q scr=%q tr=%q tg=%q emby=%q gh=%q",
			afterImport.Cd2Token, afterImport.Scraper.Providers["FANZA"].Token, afterImport.Translator.APIKey, afterImport.Notify.TelegramBotToken, afterImport.Emby.APIKey, afterImport.Subtitle.GitHubToken)
	}
	if afterImport.TPDB.APIKey != "tpdb-1" || afterImport.Ai.APIKey != "ai-1" || afterImport.Notify.BarkKey != "bk-1" || afterImport.Notify.WebhookSecret != "wh-1" || afterImport.Cookies115 == "" || afterImport.Subtitle.XunleiBaseURL != "https://xunlei.example" || len(afterImport.Subtitle.CustomSources) != 1 || afterImport.Subtitle.CustomSources[0].Headers["Authorization"] != "Bearer sub-hdr-1" || afterImport.OpenAPI.WebhookSecret != "oa-1" {
		t.Fatalf("expected empty secrets to be preserved on full import: %+v", afterImport)
	}
}

func TestGetHistoryByIDDryRunDefaultsDiagnosticsTPDBDashboardCacheAndUpdateLock(t *testing.T) {
	st := &countingDiagStorage{apiMockStorage: newAPIMockStorage()}
	var tpdbHits atomic.Int32

	tpdbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tpdbHits.Add(1)
		if r.Header.Get("Authorization") != "Bearer tpdb-live-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"id": "1", "title": "TPDB Diagnostic Scene"}},
		})
	}))
	t.Cleanup(tpdbSrv.Close)

	env, scrHits := setupDiagTestEnv(t, st, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	// Unauthenticated GET /api/history/1 -> 401.
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/history/1", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth GET /api/history/1 status=%d, want 401", resp.StatusCode)
	}
	env.login(t, "secret")

	// 1. GET /api/history/{id}: 400 on invalid ID, 404 on missing, 200 on existing.
	for _, bad := range []string{"0", "-5", "abc"} {
		if resp, _ := env.doJSON(t, http.MethodGet, "/api/history/"+bad, nil); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("GET /api/history/%s status=%d, want 400", bad, resp.StatusCode)
		}
	}
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/history/99999", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /api/history/99999 status=%d, want 404", resp.StatusCode)
	}
	hItem := &db.HistoryItem{
		Ts: 1700000500, MediaType: "jav", Action: "ingested",
		OriginalName: "SSIS-001.mp4", JavNumber: "SSIS-001", JavTitle: "单条查询测试", TargetDir: "/media/jav/SSIS-001",
	}
	if err := env.db.InsertHistory(context.Background(), hItem); err != nil {
		t.Fatalf("InsertHistory: %v", err)
	}
	resp, raw := env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/history/%d", hItem.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/history/%d status=%d body=%s", hItem.ID, resp.StatusCode, raw)
	}
	var gotHist db.HistoryItem
	if err := json.Unmarshal(raw, &gotHist); err != nil || gotHist.ID != hItem.ID || gotHist.JavTitle != "单条查询测试" {
		t.Fatalf("unexpected history item: %+v err=%v", gotHist, err)
	}

	// 2. Configure storage + Scraper + TPDB with Engine.DryRun = true (the safety default!).
	st.ensurePath("/inbox/cn")
	st.ensurePath("/library/cn")
	settled := time.Unix(1700000000, 0).Add(-1 * time.Hour).Unix()
	d1 := st.addDir("/inbox/cn", "默认演练收件箱片", settled)
	f1 := st.addFile(d1, "a.mp4", 100*1024*1024, settled)
	d2 := st.addDir("/inbox/cn", "默认演练单审片", settled)
	f2 := st.addFile(d2, "b.mp4", 100*1024*1024, settled)
	d3 := st.addDir("/inbox/cn", "默认演练批审片", settled)
	f3 := st.addFile(d3, "c.mp4", 100*1024*1024, settled)

	configureStorage(t, env, map[string]any{
		"cn_inbox":   "/inbox/cn",
		"cn_library": "/library/cn",
		"scraper":    map[string]any{"enabled": true},
		"translator": map[string]any{"enabled": false},
		"tpdb":       map[string]any{"enabled": true, "base_url": tpdbSrv.URL, "api_key": "tpdb-live-key", "timeout_sec": 10},
		"engine":     map[string]any{"dry_run": true, "diagnostics_cache_min": 30},
		"cover":      map[string]any{"enabled": false},
	})

	// Omitting dry_run on /api/inbox/organize must honor cfg.Engine.DryRun == true!
	resp, raw = env.doJSON(t, http.MethodPost, "/api/inbox/organize", map[string]any{
		"items": []engine.InboxTargetItem{{
			SourceID:   d1,
			SourceName: "默认演练收件箱片",
			InboxRef:   "/inbox/cn",
			RouteHint:  "cn",
			IsDir:      true,
			Mtime:      settled,
		}},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("organize without dry_run status=%d body=%s", resp.StatusCode, raw)
	}
	var orgRes engine.InboxOrganizeResult
	_ = json.Unmarshal(raw, &orgRes)
	if len(orgRes.Records) != 1 || !orgRes.Records[0].DryRun {
		t.Fatalf("expected organize without dry_run to default to cfg.Engine.DryRun=true, got %+v", orgRes)
	}
	st.mu.Lock()
	_, f1StillInInbox := st.nodes[f1]
	st.mu.Unlock()
	if !f1StillInInbox {
		t.Fatalf("dry_run default failed: file %s was moved out of inbox!", f1)
	}

	// Omitting dry_run on /api/review/{id}/approve and /api/review/approve-batch must also default to DryRun=true!
	resp, raw = env.doJSON(t, http.MethodPost, "/api/inbox/prepare", map[string]any{
		"items": []engine.InboxTargetItem{
			{InboxRef: "/inbox/cn", SourceID: d2, SourceName: "默认演练单审片", IsDir: true, RouteHint: "cn"},
			{InboxRef: "/inbox/cn", SourceID: d3, SourceName: "默认演练批审片", IsDir: true, RouteHint: "cn"},
		},
	})
	var prep engine.InboxPrepareResult
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &prep) != nil || len(prep.Items) != 2 {
		t.Fatalf("prepare review previews: %d body=%s", resp.StatusCode, raw)
	}
	rev2, rev3 := prep.Items[0], prep.Items[1]

	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/review/%d/approve", rev2.ID), map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve review without dry_run status=%d body=%s", resp.StatusCode, raw)
	}
	var appSingle struct {
		Record db.HistoryItem `json:"record"`
	}
	_ = json.Unmarshal(raw, &appSingle)
	if !appSingle.Record.DryRun {
		t.Fatalf("expected /api/review/{id}/approve without dry_run to default to DryRun=true, got %+v", appSingle.Record)
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/review/approve-batch", map[string]any{
		"ids": []int64{rev3.ID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve-batch without dry_run status=%d body=%s", resp.StatusCode, raw)
	}
	st.mu.Lock()
	_, f2Still := st.nodes[f2]
	_, f3Still := st.nodes[f3]
	st.mu.Unlock()
	if !f2Still || !f3Still {
		t.Fatalf("dry_run default failed on review approve: f2Still=%v f3Still=%v", f2Still, f3Still)
	}

	// 3. Diagnostics TPDB offline skeleton + live probe + Dashboard cache reuse.
	st.testCalls.Store(0)
	scrHits.Store(0)
	tpdbHits.Store(0)

	resp, raw = env.doJSON(t, http.MethodGet, "/api/diagnostics", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/diagnostics status=%d", resp.StatusCode)
	}
	var skel diagnosticsResponse
	_ = json.Unmarshal(raw, &skel)
	if skel.TPDB == nil || !skel.TPDB.Enabled || !skel.TPDB.Configured || skel.TPDB.OK || skel.TPDB.Message != "尚未检测" {
		t.Fatalf("unexpected offline TPDB skeleton: %+v", skel.TPDB)
	}
	if tpdbHits.Load() != 0 {
		t.Fatalf("offline GET /api/diagnostics must not probe TPDB, hits=%d", tpdbHits.Load())
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/diagnostics/check", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/diagnostics/check status=%d body=%s", resp.StatusCode, raw)
	}
	var liveDiag diagnosticsResponse
	_ = json.Unmarshal(raw, &liveDiag)
	if liveDiag.TPDB == nil || !liveDiag.TPDB.OK || tpdbHits.Load() != 1 {
		t.Fatalf("expected live TPDB diagnostic ok=true with 1 hit, got %+v hits=%d", liveDiag.TPDB, tpdbHits.Load())
	}

	// GET /api/dashboard must reuse fresh diagCache without firing new storage or scraper probes!
	storageBeforeDash := st.testCalls.Load()
	scrBeforeDash := scrHits.Load()
	for range 3 {
		resp, raw = env.doJSON(t, http.MethodGet, "/api/dashboard", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/dashboard status=%d body=%s", resp.StatusCode, raw)
		}
		var dash dashboardResponse
		_ = json.Unmarshal(raw, &dash)
		if !dash.StorageOK || !dash.ScraperOK {
			t.Fatalf("expected cached StorageOK=true ScraperOK=true on dashboard, got %+v", dash)
		}
	}
	if st.testCalls.Load() != storageBeforeDash || scrHits.Load() != scrBeforeDash {
		t.Fatalf("GET /api/dashboard fired live probes despite fresh diagCache: storage %d->%d, scr %d->%d",
			storageBeforeDash, st.testCalls.Load(), scrBeforeDash, scrHits.Load())
	}

	// 4. POST /api/system/update/apply rejects with 409 Conflict when maintenance lock is held!
	lockHeld := make(chan struct{})
	releaseLock := make(chan struct{})
	lockDone := make(chan struct{})
	go func() {
		defer close(lockDone)
		_ = env.srv.engine.WithMaintenanceLock(func() error {
			close(lockHeld)
			<-releaseLock
			return nil
		})
	}()
	<-lockHeld

	updResp, updRaw := env.doJSON(t, http.MethodPost, "/api/system/update/apply", map[string]any{"force": false})
	close(releaseLock)
	<-lockDone
	if updResp.StatusCode != http.StatusConflict {
		t.Fatalf("POST /api/system/update/apply during maintenance lock status=%d body=%s, want 409", updResp.StatusCode, updRaw)
	}

	// 5. Once idle, POST /api/system/update/apply must NOT self-lock with 409 Conflict;
	// it must reach updater.StartUpdate (which returns 400 ErrSelfUpdateUnavailable in test env).
	idleResp, idleRaw := env.doJSON(t, http.MethodPost, "/api/system/update/apply", map[string]any{"force": false})
	if idleResp.StatusCode == http.StatusConflict {
		t.Fatalf("POST /api/system/update/apply when idle self-locked with 409: body=%s", idleRaw)
	}
	if idleResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST /api/system/update/apply when idle status=%d body=%s, want 400 (self-update unavailable in test)", idleResp.StatusCode, idleRaw)
	}
}
