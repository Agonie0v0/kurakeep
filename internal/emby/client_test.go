package emby

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestClientConfigured(t *testing.T) {
	var nilClient *Client
	if nilClient.Configured() {
		t.Fatal("nil client should not be configured")
	}
	if NewClient(Options{Enabled: false, BaseURL: "http://emby:8096", APIKey: "k"}).Configured() {
		t.Fatal("disabled client should not be configured")
	}
	if NewClient(Options{Enabled: true, BaseURL: "http://emby:8096"}).Configured() {
		t.Fatal("missing APIKey should not be configured")
	}
	if !NewClient(Options{Enabled: true, BaseURL: "http://emby:8096", APIKey: "k"}).Configured() {
		t.Fatal("enabled client with BaseURL and APIKey should be configured")
	}
}

func TestMapCloudPath(t *testing.T) {
	c := NewClient(Options{
		PathMappings: []PathMapping{
			{CloudPrefix: "/", EmbyPrefix: "/root_fallback"},
			{CloudPrefix: "/媒体库", EmbyPrefix: "/media"},
			{CloudPrefix: "/媒体库/JAV/", EmbyPrefix: "/media/jav_strm/"},
			{CloudPrefix: "/115/WinLib", EmbyPrefix: `D:\Emby\WinLib\`},
		},
	})

	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "longest prefix match",
			in:   "/媒体库/JAV/ABC-123",
			want: "/media/jav_strm/ABC-123",
		},
		{
			name: "shorter prefix match",
			in:   "/媒体库/国产/2025-05-01 测试",
			want: "/media/国产/2025-05-01 测试",
		},
		{
			name: "backslashes and duplicate slashes normalized",
			in:   `\\媒体库\\JAV\\SSIS-001\`,
			want: "/media/jav_strm/SSIS-001",
		},
		{
			name: "missing leading slash normalized",
			in:   "媒体库/JAV/IPX-888",
			want: "/media/jav_strm/IPX-888",
		},
		{
			name: "exact prefix match without trailing suffix",
			in:   "/媒体库/JAV",
			want: "/media/jav_strm",
		},
		{
			name: "segment boundary prevents partial prefix false match",
			in:   "/媒体库2/JAV/ABC-123",
			want: "/root_fallback/媒体库2/JAV/ABC-123",
		},
		{
			name: "windows emby destination preserves backslashes",
			in:   "/115/WinLib/2025/VideoA",
			want: `D:\Emby\WinLib\2025\VideoA`,
		},
		{
			name: "empty path stays empty",
			in:   "   ",
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := c.MapCloudPath(tc.in)
			if got != tc.want {
				t.Fatalf("MapCloudPath(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	// Without mappings, still normalizes slashes cleanly
	noMapClient := NewClient(Options{})
	if got := noMapClient.MapCloudPath(`媒体库\JAV//ABC-123/`); got != "/媒体库/JAV/ABC-123" {
		t.Fatalf("no-mapping MapCloudPath = %q, want /媒体库/JAV/ABC-123", got)
	}
}

func TestTestConnection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/System/Info" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("X-Emby-Token") != "emby-secret-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ServerName":"KuraNAS Emby","Version":"4.8.10.0"}`))
	}))
	defer srv.Close()

	// Works even when Enabled=false so users can test before enabling
	c := NewClient(Options{
		Enabled:    false,
		BaseURL:    srv.URL + "/",
		APIKey:     "emby-secret-key",
		TimeoutSec: 5,
	})
	name, ver, err := c.TestConnection(context.Background())
	if err != nil {
		t.Fatalf("TestConnection error: %v", err)
	}
	if name != "KuraNAS Emby" || ver != "4.8.10.0" {
		t.Fatalf("TestConnection = (%q, %q), want (KuraNAS Emby, 4.8.10.0)", name, ver)
	}

	// Unauthorized returns friendly Chinese error without leaking key
	badKey := "WRONG_SUPER_SECRET_KEY"
	cBad := NewClient(Options{BaseURL: srv.URL, APIKey: badKey})
	_, _, err = cBad.TestConnection(context.Background())
	if err == nil {
		t.Fatal("expected auth error for wrong API key")
	}
	if strings.Contains(err.Error(), badKey) {
		t.Fatalf("API key leaked in error: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "认证失败") {
		t.Fatalf("expected friendly Chinese auth error, got %q", err.Error())
	}
}

func TestRefreshPathsTargetedPayload(t *testing.T) {
	var (
		reqCount atomic.Int32
		gotToken string
		gotBody  struct {
			Updates []struct {
				Path       string `json:"Path"`
				UpdateType string `json:"UpdateType"`
			} `json:"Updates"`
		}
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/Library/Media/Updated" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		gotToken = r.Header.Get("X-Emby-Token")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode body failed: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := NewClient(Options{
		Enabled: true,
		BaseURL: srv.URL,
		APIKey:  "refresh-api-key",
		PathMappings: []PathMapping{
			{CloudPrefix: "/媒体库/JAV", EmbyPrefix: "/media/jav"},
			{CloudPrefix: "/媒体库/国产", EmbyPrefix: "/media/cn"},
		},
	})

	// Empty slice should make zero HTTP requests
	if err := c.RefreshPaths(context.Background(), []string{"", "   "}); err != nil {
		t.Fatalf("RefreshPaths empty error: %v", err)
	}
	if reqCount.Load() != 0 {
		t.Fatalf("expected 0 requests for empty paths, got %d", reqCount.Load())
	}

	err := c.RefreshPaths(context.Background(), []string{
		"/媒体库/JAV/ABC-123",
		`\媒体库\JAV\ABC-123/`, // duplicate after normalization
		"/媒体库/国产/2025-05-01 精选",
		"",
	})
	if err != nil {
		t.Fatalf("RefreshPaths error: %v", err)
	}
	if reqCount.Load() != 1 {
		t.Fatalf("reqCount = %d, want 1", reqCount.Load())
	}
	if gotToken != "refresh-api-key" {
		t.Fatalf("X-Emby-Token = %q, want refresh-api-key", gotToken)
	}
	if len(gotBody.Updates) != 2 {
		t.Fatalf("Updates len = %d, want 2: %+v", len(gotBody.Updates), gotBody.Updates)
	}
	if gotBody.Updates[0].Path != "/media/jav/ABC-123" || gotBody.Updates[0].UpdateType != "Created" {
		t.Fatalf("Updates[0] = %+v", gotBody.Updates[0])
	}
	if gotBody.Updates[1].Path != "/media/cn/2025-05-01 精选" || gotBody.Updates[1].UpdateType != "Created" {
		t.Fatalf("Updates[1] = %+v", gotBody.Updates[1])
	}
}

func TestVerifyItemVisibleStrmAndEdgeCases(t *testing.T) {
	var lastQuery string
	var mockItems []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/Items" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("X-Emby-Token") != "verify-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		lastQuery = r.URL.RawQuery
		q := r.URL.Query()
		if q.Get("Recursive") != "true" || q.Get("Fields") != "Path" {
			t.Errorf("missing required query params: %s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Items":            mockItems,
			"TotalRecordCount": len(mockItems),
		})
	}))
	defer srv.Close()

	c := NewClient(Options{
		Enabled: true,
		BaseURL: srv.URL,
		APIKey:  "verify-key",
		PathMappings: []PathMapping{
			{CloudPrefix: "/媒体库/JAV", EmbyPrefix: "/media/jav"},
			{CloudPrefix: "/115/Win", EmbyPrefix: `D:\Emby\JAV`},
		},
	})

	// 1. Case-insensitive match preferring .strm Movie inside target folder over bare Folder
	mockItems = []map[string]any{
		{"Id": "folder-1", "Name": "ABC-123", "Path": "/media/jav/ABC-123", "Type": "Folder"},
		{"Id": "movie-42", "Name": "ABC-123 测试影片", "Path": "/MEDIA/JAV/abc-123/ABC-123.STRM", "Type": "Movie"},
		{"Id": "other-99", "Name": "ABC-1234", "Path": "/media/jav/ABC-1234/ABC-1234.strm", "Type": "Movie"},
	}
	res, err := c.VerifyItemVisible(context.Background(), "/媒体库/JAV/ABC-123", "ABC-123")
	if err != nil {
		t.Fatalf("VerifyItemVisible error: %v", err)
	}
	if !res.Found || res.ItemID != "movie-42" || res.ItemName != "ABC-123 测试影片" {
		t.Fatalf("unexpected verify result: %+v", res)
	}
	if res.EmbyPath != "/MEDIA/JAV/abc-123/ABC-123.STRM" {
		t.Fatalf("unexpected EmbyPath: %q", res.EmbyPath)
	}
	if !strings.Contains(lastQuery, "SearchTerm=ABC-123") {
		t.Fatalf("expected SearchTerm in query, got %q", lastQuery)
	}

	// 2. Sibling folder with longer name (ABC-1234) MUST NOT false-match ABC-123
	mockItems = []map[string]any{
		{"Id": "other-99", "Name": "ABC-1234", "Path": "/media/jav/ABC-1234/ABC-1234.strm", "Type": "Movie"},
	}
	res, err = c.VerifyItemVisible(context.Background(), "/媒体库/JAV/ABC-123", "")
	if err != nil {
		t.Fatalf("VerifyItemVisible error: %v", err)
	}
	if res.Found {
		t.Fatalf("sibling ABC-1234 must not match ABC-123: %+v", res)
	}
	if res.EmbyPath != "/media/jav/ABC-123" || res.Reason == "" {
		t.Fatalf("expected mapped EmbyPath and reason on miss, got %+v", res)
	}
	// Empty searchHint falls back to basename "ABC-123"
	if !strings.Contains(lastQuery, "SearchTerm=ABC-123") {
		t.Fatalf("expected fallback SearchTerm=ABC-123, got %q", lastQuery)
	}

	// 3. Windows backslash path + nested .strm inside Emby mount prefix
	mockItems = []map[string]any{
		{"Id": "win-7", "Name": "SSIS-555", "Path": `D:\Emby\JAV\SSIS-555\CD1\SSIS-555.strm`, "Type": "Movie"},
	}
	res, err = c.VerifyItemVisible(context.Background(), "/115/Win/SSIS-555", "SSIS-555")
	if err != nil {
		t.Fatalf("VerifyItemVisible windows error: %v", err)
	}
	if !res.Found || res.ItemID != "win-7" {
		t.Fatalf("expected windows .strm match, got %+v", res)
	}

	// 4. Empty Emby result list
	mockItems = nil
	res, err = c.VerifyItemVisible(context.Background(), "/媒体库/JAV/NOPE-001", "NOPE-001")
	if err != nil {
		t.Fatalf("VerifyItemVisible empty error: %v", err)
	}
	if res.Found || res.EmbyPath != "/media/jav/NOPE-001" || !strings.Contains(res.Reason, "未检索到") {
		t.Fatalf("unexpected miss result: %+v", res)
	}
}

func TestEmbyProxyValidationAndSecretRedaction(t *testing.T) {
	// Invalid ProxyURL returns friendly Chinese error without leaking password
	cBadProxy := NewClient(Options{
		Enabled:  true,
		BaseURL:  "http://emby.local:8096",
		APIKey:   "emby-key-123",
		ProxyURL: "socks5://user:PROXY_PASS_999@127.0.0.1:1080",
	})
	_, _, err := cBadProxy.TestConnection(context.Background())
	if err == nil {
		t.Fatal("expected invalid proxy error")
	}
	if strings.Contains(err.Error(), "PROXY_PASS_999") {
		t.Fatalf("proxy password leaked: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "代理") {
		t.Fatalf("expected friendly Chinese proxy error, got %q", err.Error())
	}

	// Valid HTTP proxy intercepts outbound Emby request
	var proxied atomic.Bool
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.Store(true)
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ServerName":"ProxiedEmby","Version":"4.9.0"}`))
	}))
	defer proxySrv.Close()

	cProxied := NewClient(Options{
		Enabled:  true,
		BaseURL:  "http://emby-proxy-target.invalid:8096",
		APIKey:   "emby-key-123",
		ProxyURL: proxySrv.URL,
	})
	name, ver, err := cProxied.TestConnection(context.Background())
	if err != nil {
		t.Fatalf("proxied TestConnection error: %v", err)
	}
	if !proxied.Load() || name != "ProxiedEmby" || ver != "4.9.0" {
		t.Fatalf("unexpected proxied result: proxied=%v name=%q ver=%q", proxied.Load(), name, ver)
	}

	// Closed server error never leaks APIKey
	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closedSrv.URL
	closedSrv.Close()

	secretKey := "EMBY_SUPER_SECRET_KEY"
	cClosed := NewClient(Options{Enabled: true, BaseURL: closedURL, APIKey: secretKey})
	if err := cClosed.RefreshPaths(context.Background(), []string{"/media/a"}); err == nil {
		t.Fatal("expected network error")
	} else if strings.Contains(err.Error(), secretKey) {
		t.Fatalf("API key leaked in error: %q", err.Error())
	}
}
