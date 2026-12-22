package emby

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/netguard"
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
		ProxyURL: "ftp://user:PROXY_PASS_999@127.0.0.1:1080",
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

func TestSharedTransportWindowsForwardSlashUNCAndVerifyFallback(t *testing.T) {
	// 1. Multiple NewClient instances share the same underlying *http.Transport (preventing goroutine/conn pool leaks)
	c1 := NewClient(Options{Enabled: true, BaseURL: "http://emby:8096", APIKey: "k1", TimeoutSec: 5})
	c2 := NewClient(Options{Enabled: true, BaseURL: "http://emby:8096", APIKey: "k2", TimeoutSec: 20})
	if c1.httpClient.Transport != c2.httpClient.Transport || c1.httpClient.Transport == nil {
		t.Fatal("expected NewClient instances without proxy to share package-level *http.Transport")
	}
	if c1.httpClient.Timeout == c2.httpClient.Timeout {
		t.Fatal("expected per-client http.Client timeouts to remain independent")
	}

	// 2. Windows forward-slash paths, case-insensitive drive letters, and UNC paths (//NAS/Media & \\NAS\Media)
	cPaths := NewClient(Options{
		PathMappings: []PathMapping{
			{CloudPrefix: "/115/WinFwd", EmbyPrefix: "D:/Media/JAV/"},
			{CloudPrefix: "D:/CloudWin", EmbyPrefix: "E:/EmbyWin"},
			{CloudPrefix: "/115/UNCFwd", EmbyPrefix: "//NAS/Media/JAV"},
			{CloudPrefix: "/115/UNCBack", EmbyPrefix: `\\NAS\Media\CN`},
			{CloudPrefix: "//NAS/CloudShare", EmbyPrefix: "/mnt/nas_share"},
		},
	})
	pathCases := []struct {
		in   string
		want string
	}{
		{"/115/WinFwd/SSIS-001", "D:/Media/JAV/SSIS-001"},
		{`d:\cloudwin\Actor\SSIS-002`, "E:/EmbyWin/Actor/SSIS-002"},
		{"/115/UNCFwd/IPX-123", "//NAS/Media/JAV/IPX-123"},
		{"/115/UNCBack/2024-05-01 测试", `\\NAS\Media\CN\2024-05-01 测试`},
		{`\\nas\cloudshare\JAV\ABP-456`, "/mnt/nas_share/JAV/ABP-456"},
	}
	for _, tc := range pathCases {
		if got := cPaths.MapCloudPath(tc.in); got != tc.want {
			t.Errorf("MapCloudPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := joinEmbyPath("D:/", "JAV/SSIS-001"); got != "D:/JAV/SSIS-001" {
		t.Errorf("joinEmbyPath(D:/, JAV/SSIS-001) = %q, want D:/JAV/SSIS-001", got)
	}
	if got := joinEmbyPath("D:/", ""); got != "D:/" {
		t.Errorf("joinEmbyPath(D:/, \"\") = %q, want D:/", got)
	}
	if !hasPathPrefix("d:/media/jav/ssis-001", "D:/Media") {
		t.Error("expected case-insensitive Windows drive hasPathPrefix match")
	}
	if hasPathPrefix("d:/media2/ssis-001", "D:/Media") {
		t.Error("unexpected partial segment match on Windows drive path")
	}
	if !hasPathPrefix(`\\nas\media\jav`, "//NAS/Media") {
		t.Error("expected UNC case-insensitive hasPathPrefix match")
	}

	// 3. scoreItemPathMatch tightening: single generic segment or mismatched drive must NOT false-positive
	if s := scoreItemPathMatch("/Movies", "/mnt/other_drive/Movies/Avatar/Avatar.mkv", "Movie"); s != 0 {
		t.Errorf("single generic segment /Movies must not match across drives, got score=%d", s)
	}
	if s := scoreItemPathMatch("D:/Emby/JAV/SSIS-001", "E:/Emby/JAV/SSIS-001/SSIS-001.strm", "Movie"); s != 0 {
		t.Errorf("different Windows drive must not match, got score=%d", s)
	}
	if s := scoreItemPathMatch("/115/JAV/SSIS-001", "/mnt/cd2/115/JAV/SSIS-001/SSIS-001.strm", "Movie"); s == 0 {
		t.Error("valid multi-segment unmapped cloud suffix should still match Emby mount path")
	}

	// 4. VerifyItemVisible passes Limit=50 and falls back from mismatched translated title to JAV code / leaf stem
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("Limit") != "50" {
			t.Errorf("expected Limit=50 on VerifyItemVisible /Items query, got %q", q.Get("Limit"))
		}
		term := q.Get("SearchTerm")
		queries = append(queries, term)
		w.Header().Set("Content-Type", "application/json")
		if term == "SSIS-777" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Items": []map[string]any{
					{"Id": "m-777", "Name": "SSIS-777 原版日文标题", "Path": "//NAS/Media/JAV/三上悠亚/SSIS-777 译名目录/SSIS-777.strm", "Type": "Movie"},
				},
				"TotalRecordCount": 1,
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Items": []any{}, "TotalRecordCount": 0})
	}))
	defer srv.Close()

	cVerify := NewClient(Options{
		Enabled: true,
		BaseURL: srv.URL,
		APIKey:  "k",
		PathMappings: []PathMapping{
			{CloudPrefix: "/115/JAV", EmbyPrefix: "//NAS/Media/JAV"},
		},
	})
	vr, err := cVerify.VerifyItemVisible(context.Background(), "/115/JAV/三上悠亚/SSIS-777 译名目录", "搜不到的中文长译名")
	if err != nil {
		t.Fatalf("VerifyItemVisible fallback failed: %v", err)
	}
	if !vr.Found || vr.ItemID != "m-777" {
		t.Fatalf("expected fallback to find m-777 via JAV code, got %+v (queries=%v)", vr, queries)
	}
}

func TestEmbyCloudMetadataSSRFRedirectAndSocks5Proxy(t *testing.T) {
	// 1. socks5 / socks5h proxy URLs are accepted; cloud metadata proxies are rejected.
	for _, validProxy := range []string{"socks5://127.0.0.1:1080", "socks5h://192.168.1.5:1080"} {
		if _, err := validateProxyURL(validProxy); err != nil {
			t.Fatalf("validateProxyURL(%q) unexpected err=%v", validProxy, err)
		}
	}
	for _, badProxy := range []string{"socks5://169.254.169.254:1080", "socks5://100.100.100.200:1080", "http://[fd00:ec2::254]:8080", "http://2852039166:8080"} {
		if _, err := validateProxyURL(badProxy); err == nil {
			t.Fatalf("validateProxyURL(%q) must block cloud metadata host", badProxy)
		}
	}

	// 2. Direct cloud metadata URLs (including 100.100.100.200, fd00:ec2::254, decimal/octal/hex IPv4) are blocked.
	for _, badBase := range []string{
		"http://169.254.169.254",
		"http://100.100.100.200",
		"http://[fd00:ec2::254]",
		"http://2852039166",
		"http://0251.0376.0251.0376",
		"http://0xa9fea9fe",
		"http://1684301000",
		"http://metadata.google.internal",
	} {
		c := NewClient(Options{Enabled: true, BaseURL: badBase, APIKey: "k"})
		if _, _, err := c.TestConnection(context.Background()); err == nil {
			t.Fatalf("Emby TestConnection(%q) must block cloud metadata host", badBase)
		}
	}

	// Legitimate LAN/loopback hosts must remain allowed.
	for _, okHost := range []string{"127.0.0.1", "192.168.1.100", "10.0.0.5"} {
		if isCloudMetadataHost(okHost) {
			t.Fatalf("legitimate LAN host %q must not be flagged as cloud metadata", okHost)
		}
	}

	// 3. Cross-host redirect strips X-Emby-Token / Authorization / Cookie.
	var gotToken, gotAuth, gotCookie string
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get("X-Emby-Token")
		gotAuth = r.Header.Get("Authorization")
		gotCookie = r.Header.Get("Cookie")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ServerName":"Redirected","Version":"4.8"}`))
	}))
	defer targetSrv.Close()

	redirToTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+"/System/Info", http.StatusFound)
	}))
	defer redirToTarget.Close()

	cRedir := NewClient(Options{Enabled: true, BaseURL: redirToTarget.URL, APIKey: "emby-secret-tok"})
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, redirToTarget.URL+"/System/Info", nil)
	req.Header.Set("X-Emby-Token", "emby-secret-tok")
	req.Header.Set("Authorization", "Bearer secret-auth")
	req.Header.Set("Cookie", "sid=secret-cookie")
	resp, err := cRedir.httpClient.Do(req)
	if err != nil {
		t.Fatalf("cross-host redirect to legitimate server failed: %v", err)
	}
	resp.Body.Close()
	if gotToken != "" || gotAuth != "" || gotCookie != "" {
		t.Fatalf("cross-host redirect leaked credentials: token=%q auth=%q cookie=%q", gotToken, gotAuth, gotCookie)
	}

	// 4. Redirect to cloud metadata host MUST be blocked.
	for _, metaTarget := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://100.100.100.200/latest/meta-data/",
		"http://[fd00:ec2::254]/latest/meta-data/",
		"http://2852039166/latest/meta-data/",
	} {
		metaRedir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, metaTarget, http.StatusFound)
		}))
		cMeta := NewClient(Options{Enabled: true, BaseURL: metaRedir.URL, APIKey: "k"})
		_, _, err := cMeta.TestConnection(context.Background())
		metaRedir.Close()
		if err == nil {
			t.Fatalf("Emby redirect to %q must be blocked", metaTarget)
		}
	}

	// 5. DNS rebinding to cloud metadata IP is blocked by dialEmbySafeContext.
	origLookup := embyLookupNetIP
	t.Cleanup(func() { embyLookupNetIP = origLookup })
	for _, badIP := range []string{"169.254.169.254", "100.100.100.200", "fd00:ec2::254"} {
		ip := netip.MustParseAddr(badIP)
		embyLookupNetIP = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{ip}, nil
		}
		if _, err := dialEmbySafeContext(context.Background(), "tcp", "emby-rebind.invalid:8096"); err == nil {
			t.Fatalf("dialEmbySafeContext must block DNS resolving to %s", badIP)
		}
	}
}

func TestEmbyNoProxyAndProxyModeMetadataNipIOBlocking(t *testing.T) {
	// 1. sharedEmbyTransport MUST have Proxy == nil to prevent HTTP_PROXY env bypass.
	if sharedEmbyTransport.Proxy != nil {
		t.Fatal("sharedEmbyTransport.Proxy must be nil")
	}

	// 2. Proxy-mode client MUST block domains resolving to cloud metadata IPs before hitting the proxy!
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(proxySrv.Close)

	origLookup := netguard.LookupNetIP
	t.Cleanup(func() { netguard.LookupNetIP = origLookup })
	netguard.LookupNetIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch strings.ToLower(strings.TrimSuffix(host, ".")) {
		case "169.254.169.254.nip.io":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "100.100.100.200.nip.io":
			return []netip.Addr{netip.MustParseAddr("100.100.100.200")}, nil
		default:
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
	}

	for _, badBase := range []string{
		"http://169.254.169.254.nip.io:8096",
		"http://100.100.100.200.nip.io:8096",
	} {
		c := NewClient(Options{
			Enabled:  true,
			BaseURL:  badBase,
			APIKey:   "k",
			ProxyURL: proxySrv.URL,
		})
		if _, _, err := c.TestConnection(context.Background()); err == nil {
			t.Fatalf("proxied Emby client must block %s", badBase)
		}
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("proxy must receive 0 hits for cloud metadata domains, got %d", proxyHits.Load())
	}
}

func TestReverseMapEmbyPath(t *testing.T) {
	var nilClient *Client
	if got, ok := nilClient.ReverseMapEmbyPath("/media/strm/a.strm"); ok || got != "" {
		t.Fatalf("nil client ReverseMapEmbyPath = (%q, %v), want (\"\", false)", got, ok)
	}

	noMapClient := NewClient(Options{})
	if got, ok := noMapClient.ReverseMapEmbyPath("/media/strm/a.strm"); ok || got != "" {
		t.Fatalf("no-mapping ReverseMapEmbyPath = (%q, %v), want (\"\", false)", got, ok)
	}

	c := NewClient(Options{
		PathMappings: []PathMapping{
			{CloudPrefix: "/115/媒体库", EmbyPrefix: "/media/strm"},
			{CloudPrefix: "/115/国产", EmbyPrefix: "/media/strm/cn/"},
			{CloudPrefix: "/115/WinLib", EmbyPrefix: `D:\strm\`},
			{CloudPrefix: "/115/WinSub", EmbyPrefix: "D:/strm/sub"},
			{CloudPrefix: "/115/DriveRoot", EmbyPrefix: `E:\`},
			{CloudPrefix: "/115/NAS", EmbyPrefix: `\\NAS\strm\`},
			{CloudPrefix: "D:/CloudLocal", EmbyPrefix: "/emby/local"},
			{CloudPrefix: "//NAS/CloudShare", EmbyPrefix: "/emby/share"},
		},
	})

	cases := []struct {
		name      string
		in        string
		wantCloud string
		wantMatch bool
	}{
		{
			name:      "empty path",
			in:        "   ",
			wantCloud: "",
			wantMatch: false,
		},
		{
			name:      "posix longest prefix wins",
			in:        "/media/strm/cn/foo/01.strm",
			wantCloud: "/115/国产/foo/01.strm",
			wantMatch: true,
		},
		{
			name:      "posix shorter prefix",
			in:        "/media/strm/jav/ABC-123/ABC-123.strm",
			wantCloud: "/115/媒体库/jav/ABC-123/ABC-123.strm",
			wantMatch: true,
		},
		{
			name:      "posix exact prefix match",
			in:        "/media/strm/cn",
			wantCloud: "/115/国产",
			wantMatch: true,
		},
		{
			name:      "posix segment boundary prevents partial match",
			in:        "/media/strm2/foo/01.strm",
			wantCloud: "",
			wantMatch: false,
		},
		{
			name:      "windows backslash path case-insensitive",
			in:        `d:\STRM\foo\01.strm`,
			wantCloud: "/115/WinLib/foo/01.strm",
			wantMatch: true,
		},
		{
			name:      "windows forward-slash longest prefix wins",
			in:        "D:/STRM/SUB/bar/02.strm",
			wantCloud: "/115/WinSub/bar/02.strm",
			wantMatch: true,
		},
		{
			name:      "windows drive root prefix",
			in:        `e:\Movies\01.strm`,
			wantCloud: "/115/DriveRoot/Movies/01.strm",
			wantMatch: true,
		},
		{
			name:      "windows segment boundary prevents partial match",
			in:        `D:\strm2\foo\01.strm`,
			wantCloud: "",
			wantMatch: false,
		},
		{
			name:      "unc backslash path case-insensitive",
			in:        `\\nas\STRM\foo\01.strm`,
			wantCloud: "/115/NAS/foo/01.strm",
			wantMatch: true,
		},
		{
			name:      "unc forward-slash path",
			in:        "//NAS/strm/foo/01.strm",
			wantCloud: "/115/NAS/foo/01.strm",
			wantMatch: true,
		},
		{
			name:      "unc segment boundary prevents partial match",
			in:        `\\NAS\strm2\foo\01.strm`,
			wantCloud: "",
			wantMatch: false,
		},
		{
			name:      "preserves drive prefix when CloudPrefix uses it",
			in:        "/emby/local/JAV/SSIS-001",
			wantCloud: "D:/CloudLocal/JAV/SSIS-001",
			wantMatch: true,
		},
		{
			name:      "preserves UNC prefix when CloudPrefix uses it",
			in:        "/emby/share/CN/01.strm",
			wantCloud: "//NAS/CloudShare/CN/01.strm",
			wantMatch: true,
		},
		{
			name:      "unmatched path returns false",
			in:        "/other/mount/video.mkv",
			wantCloud: "",
			wantMatch: false,
		},
		{
			name:      "rejects parent traversal dot-dot segment",
			in:        "/media/strm/cn/../../Personal/video.mp4",
			wantCloud: "",
			wantMatch: false,
		},
		{
			name:      "rejects dot segment",
			in:        "/media/strm/cn/./01.strm",
			wantCloud: "",
			wantMatch: false,
		},
		{
			name:      "rejects windows backslash traversal",
			in:        `D:\strm\sub\..\..\secret\video.mp4`,
			wantCloud: "",
			wantMatch: false,
		},
		{
			name:      "rejects NUL byte in path",
			in:        "/media/strm/cn/foo\x00/01.strm",
			wantCloud: "",
			wantMatch: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := c.ReverseMapEmbyPath(tc.in)
			if ok != tc.wantMatch || got != tc.wantCloud {
				t.Fatalf("ReverseMapEmbyPath(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.wantCloud, tc.wantMatch)
			}
		})
	}
}

func TestRefreshDeletedPaths(t *testing.T) {
	var (
		reqCount atomic.Int32
		gotToken string
		gotBody  mediaUpdatedRequest
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/Library/Media/Updated" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		gotToken = r.Header.Get("X-Emby-Token")
		gotBody = mediaUpdatedRequest{}
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode body failed: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := NewClient(Options{
		Enabled: true,
		BaseURL: srv.URL,
		APIKey:  "del-api-key",
		PathMappings: []PathMapping{
			{CloudPrefix: "/115/JAV", EmbyPrefix: "/media/jav"},
			{CloudPrefix: "/115/Win", EmbyPrefix: `D:\Emby`},
			{CloudPrefix: "/115/WinFwd", EmbyPrefix: "E:/Emby"},
			{CloudPrefix: "/115/UNC", EmbyPrefix: `\\NAS\Share`},
			{CloudPrefix: "/115/UNCFwd", EmbyPrefix: "//NAS/Share"},
		},
	})

	// Empty paths make zero HTTP requests.
	if err := c.RefreshDeletedPaths(context.Background(), []string{"", "  "}); err != nil {
		t.Fatalf("RefreshDeletedPaths empty error: %v", err)
	}
	if reqCount.Load() != 0 {
		t.Fatalf("expected 0 requests for empty paths, got %d", reqCount.Load())
	}

	// Sibling POSIX paths deduplicate shared parent Modified, plus Windows backslash and UNC paths.
	err := c.RefreshDeletedPaths(context.Background(), []string{
		"/115/JAV/ABC-123/01.strm",
		"/115/JAV/ABC-123/02.strm",
		"/115/JAV/ABC-123/01.strm", // duplicate
		"/115/Win/JAV/SSIS-001",
		"/115/UNC/CN/clip.strm",
	})
	if err != nil {
		t.Fatalf("RefreshDeletedPaths error: %v", err)
	}
	if reqCount.Load() != 1 {
		t.Fatalf("reqCount = %d, want 1", reqCount.Load())
	}
	if gotToken != "del-api-key" {
		t.Fatalf("X-Emby-Token = %q, want del-api-key", gotToken)
	}

	want := []mediaUpdateItem{
		{Path: "/media/jav/ABC-123/01.strm", UpdateType: "Deleted"},
		{Path: "/media/jav/ABC-123", UpdateType: "Modified"},
		{Path: "/media/jav/ABC-123/02.strm", UpdateType: "Deleted"},
		{Path: `D:\Emby\JAV\SSIS-001`, UpdateType: "Deleted"},
		{Path: `D:\Emby\JAV`, UpdateType: "Modified"},
		{Path: `\\NAS\Share\CN\clip.strm`, UpdateType: "Deleted"},
		{Path: `\\NAS\Share\CN`, UpdateType: "Modified"},
	}
	if len(gotBody.Updates) != len(want) {
		t.Fatalf("Updates len = %d, want %d: %+v", len(gotBody.Updates), len(want), gotBody.Updates)
	}
	for i := range want {
		if gotBody.Updates[i] != want[i] {
			t.Fatalf("Updates[%d] = %+v, want %+v", i, gotBody.Updates[i], want[i])
		}
	}

	// Root parents (POSIX "/", drive roots "D:\" & "E:/", UNC share roots "\\NAS\Share" & "//NAS/Share") must be skipped!
	cRoot := NewClient(Options{
		Enabled: true,
		BaseURL: srv.URL,
		APIKey:  "del-api-key",
		PathMappings: []PathMapping{
			{CloudPrefix: "/115/WinRoot", EmbyPrefix: `D:\`},
			{CloudPrefix: "/115/WinFwdRoot", EmbyPrefix: "E:/"},
			{CloudPrefix: "/115/UNCRoot", EmbyPrefix: `\\NAS\Share`},
			{CloudPrefix: "/115/UNCFwdRoot", EmbyPrefix: "//NAS/Share"},
		},
	})
	err = cRoot.RefreshDeletedPaths(context.Background(), []string{
		"/toponly",
		"/115/WinRoot/topdir",
		"/115/WinFwdRoot/topdir",
		"/115/UNCRoot/topdir",
		"/115/UNCFwdRoot/topdir",
	})
	if err != nil {
		t.Fatalf("RefreshDeletedPaths root parent test error: %v", err)
	}
	for _, u := range gotBody.Updates {
		if u.UpdateType != "Deleted" {
			t.Fatalf("expected root parents to be skipped (only Deleted updates), got %+v", gotBody.Updates)
		}
	}
	if len(gotBody.Updates) != 5 {
		t.Fatalf("expected 5 Deleted updates for top-level paths, got %+v", gotBody.Updates)
	}
}

func TestVerifyItemVisibleWithOptions_StrmTailAndExtraTerms(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Items" {
			term := r.URL.Query().Get("SearchTerm")
			w.Header().Set("Content-Type", "application/json")
			// Folder name "玩偶" returns nothing (inner videos stripped folder prefix);
			// inner video stem "日理万机女房东" hits the STRM item under /strm/OnlyFans/玩偶/.
			if term == "日理万机女房东" {
				_, _ = w.Write([]byte(`{"Items":[{"Id":"emby-of-1","Name":"日理万机女房东","Type":"Movie","Path":"/strm/OnlyFans/玩偶/睡衣特辑/日理万机女房东.strm"}],"TotalRecordCount":1}`))
				return
			}
			_, _ = w.Write([]byte(`{"Items":[],"TotalRecordCount":0}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	// No PathMappings configured at all: cloud path is /115open/kurakeep/media/OnlyFans/玩偶,
	// while Emby sees /strm/OnlyFans/玩偶/睡衣特辑/日理万机女房东.strm.
	c := NewClient(Options{
		Enabled: true,
		BaseURL: srv.URL,
		APIKey:  "k",
	})

	vr, err := c.VerifyItemVisibleWithOptions(context.Background(), "/115open/kurakeep/media/OnlyFans/玩偶", VerifyOptions{
		SearchHint:    "玩偶",
		ExtraTerms:    []string{"日理万机女房东"},
		AltMatchPaths: []string{"OnlyFans/玩偶"},
	})
	if err != nil {
		t.Fatalf("VerifyItemVisibleWithOptions error: %v", err)
	}
	if !vr.Found || vr.ItemID != "emby-of-1" {
		t.Fatalf("expected Found=true ItemID=emby-of-1 via STRM tail + extra term, got %+v", vr)
	}
}

func TestVerifyItemVisibleWithOptions_JavNfoTitleAndRecentScanFallback(t *testing.T) {
	// 1. JAV movie whose Emby Name comes from movie.nfo <title> (without the JAV code prefix).
	// SearchTerm="FSDSS-281" returns 0 items, while stripped leaf title / ExtraTerms hits it.
	const nfoTitle = "昏●ドラッグを飲まされ裸で助けを求めてきた社長の娘を追撃レ×プ 桃尻かなめ"
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/Items" && r.URL.Query().Get("SearchTerm") == nfoTitle {
			_, _ = w.Write([]byte(`{"Items":[{"Id":"emby-jav-281","Name":"` + nfoTitle + `","Type":"Movie","Path":"/strm/日区/多人/FSDSS-281 ` + nfoTitle + `/FSDSS-281.strm"}],"TotalRecordCount":1}`))
			return
		}
		_, _ = w.Write([]byte(`{"Items":[],"TotalRecordCount":0}`))
	}))
	defer srv1.Close()

	c1 := NewClient(Options{
		Enabled: true,
		BaseURL: srv1.URL,
		APIKey:  "k",
		PathMappings: []PathMapping{
			{CloudPrefix: "/115open/kurakeep/media", EmbyPrefix: "/strm"},
		},
	})
	vr1, err := c1.VerifyItemVisibleWithOptions(
		context.Background(),
		"/115open/kurakeep/media/日区/多人/FSDSS-281 "+nfoTitle,
		VerifyOptions{SearchHint: "FSDSS-281", ExtraTerms: []string{nfoTitle}},
	)
	if err != nil {
		t.Fatalf("VerifyItemVisibleWithOptions JAV NFO title error: %v", err)
	}
	if !vr1.Found || vr1.ItemID != "emby-jav-281" {
		t.Fatalf("expected JAV NFO title match emby-jav-281, got %+v", vr1)
	}

	// 2. When Emby item Name differs completely from SearchTerm/title, FallbackRecentScan matches by exact Path.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		q := r.URL.Query()
		if r.URL.Path == "/Items" && q.Get("SearchTerm") == "" && q.Get("SortBy") == "DateCreated" {
			_, _ = w.Write([]byte(`{"Items":[{"Id":"emby-recent-1","Name":"完全不同的自定义标题","Type":"Movie","Path":"/strm/日区/多人/FSDSS-281 昏●ドラッグ/FSDSS-281.strm"}],"TotalRecordCount":1}`))
			return
		}
		_, _ = w.Write([]byte(`{"Items":[],"TotalRecordCount":0}`))
	}))
	defer srv2.Close()

	c2 := NewClient(Options{
		Enabled: true,
		BaseURL: srv2.URL,
		APIKey:  "k",
		PathMappings: []PathMapping{
			{CloudPrefix: "/115open/kurakeep/media", EmbyPrefix: "/strm"},
		},
	})
	vr2, err := c2.VerifyItemVisibleWithOptions(
		context.Background(),
		"/115open/kurakeep/media/日区/多人/FSDSS-281 昏●ドラッグ",
		VerifyOptions{SearchHint: "FSDSS-281", FallbackRecentScan: true},
	)
	if err != nil {
		t.Fatalf("VerifyItemVisibleWithOptions FallbackRecentScan error: %v", err)
	}
	if !vr2.Found || vr2.ItemID != "emby-recent-1" {
		t.Fatalf("expected FallbackRecentScan path match emby-recent-1, got %+v", vr2)
	}
}
