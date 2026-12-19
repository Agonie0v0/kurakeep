package storage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/deadblue/elevengo"
	lltypes "github.com/deadblue/elevengo/lowlevel/types"
)

func TestR3P115OSSUploadZeroPauseIsolation(t *testing.T) {
	ctx := t.Context()

	// Domain helper covers oss-*.115.com as well as *.aliyuncs.com.
	oss115Req, _ := http.NewRequest(http.MethodPost, "https://oss-cn-shenzhen.115.com/put", nil)
	if !isP115OSSUploadDomain(oss115Req) || isP115MainAPIDomain(oss115Req) {
		t.Fatal("oss-cn-shenzhen.115.com must be classified as OSS upload, not main API")
	}

	cases := []struct {
		name string
		host string
		code int
		err  error
	}{
		{"aliyuncs_403", "https://fhnfile.oss-cn-shenzhen.aliyuncs.com/put", http.StatusForbidden, nil},
		{"aliyuncs_503", "https://fhnfile.oss-cn-shenzhen.aliyuncs.com/put", http.StatusServiceUnavailable, nil},
		{"oss115_500", "https://oss-cn-shenzhen.115.com/put", http.StatusInternalServerError, nil},
		{"custom_host_403_via_ctx", "https://upload-edge.example.invalid/put", http.StatusForbidden, nil},
		{"oss_network_err", "https://fhnfile.oss-cn-shenzhen.aliyuncs.com/put", 0, errors.New("connection reset by peer")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := mockP115(t, func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/app/uploadinfo":
					return p115Reply(200, mock115Auth), nil
				case "/files":
					return p115Reply(200, `{"state":true,"cid":"12","count":0,"data":[]}`), nil
				case "/3.0/sampleinitupload.php":
					return p115Reply(200, fmt.Sprintf(`{"host":%q,"object":"obj"}`, tc.host)), nil
				case "/put":
					if tc.err != nil {
						return nil, tc.err
					}
					return p115Reply(tc.code, "oss failure"), nil
				}
				return p115Reply(404, `{}`), nil
			})

			_, err := c.UploadFile(ctx, "12", "poster.jpg", []byte("img-bytes"), nil)
			var ossErr *p115OSSUploadError
			var cdnForb *p115CDNForbiddenError
			var stopErr *StopRunError
			if err == nil || !errors.As(err, &ossErr) || errors.As(err, &cdnForb) || errors.As(err, &stopErr) {
				t.Fatalf("expected *p115OSSUploadError (not CDN/StopRunError), got %T: %v", err, err)
			}
			if gateErr := c.http.gate.check(); gateErr != nil {
				t.Fatalf("OSS failure must NOT pause global 115 gate (0s pause), got %v", gateErr)
			}
			if _, listErr := c.ListDir(ctx, "12"); listErr != nil {
				t.Fatalf("subsequent main API ListDir must succeed immediately after OSS error: %v", listErr)
			}
		})
	}
}

func TestR3P115CloudRiskPhrases(t *testing.T) {
	ctx := t.Context()
	for _, phrase := range []string{"请求过快", "访问过快", "高频"} {
		t.Run(phrase, func(t *testing.T) {
			if !cloudRiskMessage("触发" + phrase + "限制") {
				t.Fatalf("cloudRiskMessage must match %q", phrase)
			}
			c := mockP115(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/app/uploadinfo" {
					return p115Reply(200, mock115Auth), nil
				}
				return p115Reply(200, fmt.Sprintf(`{"state":false,"errno":50001,"error":"检测到%s，请稍后再试"}`, phrase)), nil
			})
			start := time.Now()
			if _, err := c.ListDir(ctx, "777"); err == nil {
				t.Fatalf("expected error for risk phrase %q", phrase)
			}
			if c.http.gate.pauseUntil.Before(start.Add(29 * time.Minute)) {
				t.Fatalf("risk phrase %q must pause gate for 30m, got %v", phrase, c.http.gate.pauseUntil)
			}
		})
	}
}

func TestR3P115DownloadHTTPClientIsolationAndMetadataGuard(t *testing.T) {
	c := mockP115(t, func(r *http.Request) (*http.Response, error) {
		return p115Reply(200, mock115Auth), nil
	})
	dc := c.downloadHTTPClient()
	if dc == nil {
		t.Fatal("downloadHTTPClient returned nil")
	}
	if baseHC, ok := c.http.base.(*http.Client); ok && dc == baseHC {
		t.Fatal("downloadHTTPClient must NOT reuse c.http.base")
	}
	if dc.Jar != nil {
		t.Fatal("downloadHTTPClient must have Jar == nil")
	}
	if dc.Timeout != 0 {
		t.Fatalf("downloadHTTPClient must have Timeout == 0 (no 30s hard cut), got %v", dc.Timeout)
	}
	tr, ok := dc.Transport.(*http.Transport)
	if !ok || tr == nil {
		t.Fatalf("downloadHTTPClient Transport = %T, want *http.Transport", dc.Transport)
	}
	if tr.ResponseHeaderTimeout != 30*time.Second {
		t.Fatalf("ResponseHeaderTimeout = %v, want 30s", tr.ResponseHeaderTimeout)
	}
	if tr.Proxy != nil {
		t.Fatal("downloadHTTPClient Transport.Proxy must be nil")
	}
	if tr.DialContext == nil {
		t.Fatal("downloadHTTPClient Transport.DialContext must be set")
	}
	if conn, err := tr.DialContext(context.Background(), "tcp", "169.254.169.254:80"); err == nil {
		_ = conn.Close()
		t.Fatal("downloadHTTPClient DialContext must block 169.254.169.254")
	}
	if conn, err := tr.DialContext(context.Background(), "tcp", "100.100.100.200:80"); err == nil {
		_ = conn.Close()
		t.Fatal("downloadHTTPClient DialContext must block 100.100.100.200")
	}
	if dc.CheckRedirect == nil {
		t.Fatal("downloadHTTPClient CheckRedirect must be set")
	}
	prevReq, _ := http.NewRequest(http.MethodGet, "https://cdn1.115cdn.net/a.mp4", nil)
	metaReq, _ := http.NewRequest(http.MethodGet, "http://169.254.169.254/latest/meta-data/", nil)
	if err := dc.CheckRedirect(metaReq, []*http.Request{prevReq}); err == nil {
		t.Fatal("downloadHTTPClient CheckRedirect must block redirect to metadata IP")
	}
	crossReq, _ := http.NewRequest(http.MethodGet, "https://cdn2.115cdn.net/a.mp4", nil)
	crossReq.Header.Set("Authorization", "Bearer secret")
	crossReq.Header.Set("Cookie", "UID=secret")
	if err := dc.CheckRedirect(crossReq, []*http.Request{prevReq}); err != nil {
		t.Fatalf("safe cross-host redirect failed: %v", err)
	}
	if crossReq.Header.Get("Authorization") != "" || crossReq.Header.Get("Cookie") != "" {
		t.Fatal("cross-host redirect must strip Authorization and Cookie")
	}
}

func TestR3P115ResolveDirectURLContextUAAndDownloadSourceCached(t *testing.T) {
	var specCalls atomic.Int32
	var seenUAs []string

	c := mockP115(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/app/uploadinfo" {
			return p115Reply(200, mock115Auth), nil
		}
		return p115Reply(404, `{}`), nil
	})
	c.fileGetFn = func(_ context.Context, fileID string) (elevengo.File, error) {
		return elevengo.File{FileId: fileID, Name: "m.mp4", PickCode: "pc-201", MediaDuration: 120}, nil
	}
	c.downloadSpecFn = func(callCtx context.Context, pickCode string) (lltypes.DownloadResult, error) {
		n := specCalls.Add(1)
		seenUAs = append(seenUAs, p115UserAgentFromContext(callCtx))
		exp := time.Now().Add(30 * time.Minute).Unix()
		return lltypes.DownloadResult{
			"201": {
				FileName: "m.mp4",
				FileSize: "4096",
				PickCode: pickCode,
				Url:      lltypes.DownloadUrl{Url: "https://cdn.115cdn.net/v" + strconv.Itoa(int(n)) + "?t=" + strconv.FormatInt(exp, 10)},
			},
		}, nil
	}

	ctxA := WithP115UserAgent(t.Context(), "PlayerUA-A/1.0")
	src1, err := c.GetDownloadSource(ctxA, "201", DownloadOptions{})
	if err != nil {
		t.Fatalf("GetDownloadSource(1) err = %v", err)
	}
	if src1.Cached {
		t.Fatal("first GetDownloadSource must have Cached=false")
	}
	if src1.Headers["User-Agent"] != "PlayerUA-A/1.0" {
		t.Fatalf("src1 User-Agent = %q, want PlayerUA-A/1.0", src1.Headers["User-Agent"])
	}

	src2, err := c.GetDownloadSource(ctxA, "201", DownloadOptions{})
	if err != nil {
		t.Fatalf("GetDownloadSource(2) err = %v", err)
	}
	if !src2.Cached || src2.URL != src1.URL || src2.Headers["User-Agent"] != "PlayerUA-A/1.0" {
		t.Fatalf("second GetDownloadSource expected cache hit with matching UA, got %+v", src2)
	}
	if specCalls.Load() != 1 {
		t.Fatalf("expected 1 DownloadSpec call for same context UA, got %d", specCalls.Load())
	}

	// Different context UA misses cache and gets its own signed UA + Cached=false.
	ctxB := WithP115UserAgent(t.Context(), "PlayerUA-B/2.0")
	srcB, err := c.GetDownloadSource(ctxB, "201", DownloadOptions{})
	if err != nil {
		t.Fatalf("GetDownloadSource(ctxB) err = %v", err)
	}
	if srcB.Cached || srcB.Headers["User-Agent"] != "PlayerUA-B/2.0" || specCalls.Load() != 2 {
		t.Fatalf("different context UA must resolve separately: srcB=%+v calls=%d", srcB, specCalls.Load())
	}
	if len(seenUAs) != 2 || seenUAs[0] != "PlayerUA-A/1.0" || seenUAs[1] != "PlayerUA-B/2.0" {
		t.Fatalf("seenUAs = %v, want [PlayerUA-A/1.0 PlayerUA-B/2.0]", seenUAs)
	}

	// InvalidateDirectURL with matching UserAgent evicts only PlayerUA-A/1.0.
	c.InvalidateDirectURL(DirectURLRequest{FileID: "201", UserAgent: "PlayerUA-A/1.0"})
	srcA3, err := c.GetDownloadSource(ctxA, "201", DownloadOptions{})
	if err != nil || srcA3.Cached || specCalls.Load() != 3 {
		t.Fatalf("expected re-resolve after invalidating PlayerUA-A/1.0: src=%+v calls=%d err=%v", srcA3, specCalls.Load(), err)
	}
	srcB2, err := c.GetDownloadSource(ctxB, "201", DownloadOptions{})
	if err != nil || !srcB2.Cached || specCalls.Load() != 3 {
		t.Fatalf("PlayerUA-B/2.0 cache entry must remain valid: src=%+v calls=%d err=%v", srcB2, specCalls.Load(), err)
	}
}

func TestR3LocalClientDanglingDoubleSymlinkAndCopyFilesNoLeftoverDir(t *testing.T) {
	c, root := newTestLocal(t)
	ctx := t.Context()

	t.Run("copy_files_self_copy_no_leftover_dir", func(t *testing.T) {
		_ = os.MkdirAll(filepath.Join(root, "src", "folder"), 0o755)
		_ = os.WriteFile(filepath.Join(root, "src", "a.txt"), []byte("hello"), 0o644)
		_ = os.WriteFile(filepath.Join(root, "src", "folder", "f1.txt"), []byte("f1"), 0o644)

		if err := c.CopyFiles(ctx, []string{"/src/folder"}, "/src/folder/newsub/deep", CD2ConflictSkip); err == nil {
			t.Fatal("self-copy into non-existent subdir must fail")
		}
		if _, err := os.Stat(filepath.Join(root, "src", "folder", "newsub")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed self-copy left empty directory /src/folder/newsub behind (stat err=%v)", err)
		}

		// Batch containing a valid file followed by a self-copied directory must also fail
		// BEFORE creating the target dir or copying the first file!
		if err := c.CopyFiles(ctx, []string{"/src/a.txt", "/src/folder"}, "/src/folder/batchsub", CD2ConflictSkip); err == nil {
			t.Fatal("batch self-copy into subdir must fail")
		}
		if _, err := os.Stat(filepath.Join(root, "src", "folder", "batchsub")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed batch self-copy created /src/folder/batchsub (stat err=%v)", err)
		}
	})

	t.Run("dangling_resolver_rejects_dotdot_in_missing_tail_and_escape", func(t *testing.T) {
		d2 := filepath.Join(root, "d1", "d2")
		_ = os.MkdirAll(d2, 0o755)

		// Non-existent tail with ".." MUST be rejected even if lexical Clean stays inside root.
		if _, err := c.resolveSymlinkFromDir(d2, "missing_dir/../ok.txt"); !errors.Is(err, ErrPathEscapesRoot) {
			t.Fatalf("missing_dir/../ok.txt expected ErrPathEscapesRoot, got %v", err)
		}
		if _, err := c.resolveSymlinkFromDir(d2, "missing_dir/../../../outside.txt"); !errors.Is(err, ErrPathEscapesRoot) {
			t.Fatalf("missing_dir/../../../outside.txt expected ErrPathEscapesRoot, got %v", err)
		}
		// Existing ancestor escaping root via ".." MUST be rejected.
		if _, err := c.resolveSymlinkFromDir(d2, "../../../outside_nonexistent"); !errors.Is(err, ErrPathEscapesRoot) {
			t.Fatalf("../../../outside_nonexistent expected ErrPathEscapesRoot, got %v", err)
		}
		// Valid dangling target strictly inside root (no ".." in missing tail) MUST succeed.
		resolved, err := c.resolveSymlinkFromDir(d2, "../future_dir/future.mp4")
		if err != nil {
			t.Fatalf("valid dangling target inside root rejected: %v", err)
		}
		wantValid := filepath.Join(c.realRoot, "d1", "future_dir", "future.mp4")
		if filepath.Clean(resolved) != filepath.Clean(wantValid) {
			t.Fatalf("resolved = %q, want %q", resolved, wantValid)
		}
	})

	t.Run("os_double_symlink_dangling_escape", func(t *testing.T) {
		probeLink := filepath.Join(root, "probe_sym")
		if err := os.Symlink(filepath.Join(root, "src"), probeLink); err != nil {
			t.Skipf("os.Symlink unavailable in this environment: %v", err)
		}
		_ = os.Remove(probeLink)

		// Self-copy through a symlinked destination pointing to /src/folder must ALSO fail
		// with zero leftover directories.
		if err := os.Symlink(filepath.Join(root, "src", "folder"), filepath.Join(root, "src", "folder_alias")); err != nil {
			t.Fatal(err)
		}
		if err := c.CopyFiles(ctx, []string{"/src/folder"}, "/src/folder_alias/ghostdir", CD2ConflictSkip); err == nil {
			t.Fatal("self-copy through symlinked destination must fail")
		}
		if _, err := os.Stat(filepath.Join(root, "src", "folder", "ghostdir")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed symlinked self-copy created /src/folder/ghostdir (stat err=%v)", err)
		}

		// Double-symlink dangling escape:
		// /d1/d2/s1 -> <root>
		// /d1/d2/s2 -> s1/../outside_nonexistent (lexical Clean would falsely collapse s1/..!)
		d2 := filepath.Join(root, "d1", "d2")
		_ = os.MkdirAll(d2, 0o755)
		_ = os.MkdirAll(filepath.Join(root, "dest"), 0o755)
		if err := os.Symlink(root, filepath.Join(d2, "s1")); err != nil {
			t.Fatal(err)
		}
		s2 := filepath.Join(d2, "s2")
		if err := os.Symlink("s1/../outside_nonexistent", s2); err != nil {
			t.Fatal(err)
		}
		if _, err := c.validateSymlinkTarget(s2); !errors.Is(err, ErrPathEscapesRoot) {
			t.Fatalf("double-symlink dangling escape s1/../outside_nonexistent expected ErrPathEscapesRoot, got %v", err)
		}
		if err := c.CopyFiles(ctx, []string{"/d1/d2/s2"}, "/dest", CD2ConflictSkip); !errors.Is(err, ErrPathEscapesRoot) {
			t.Fatalf("CopyFiles of escaping double-symlink expected ErrPathEscapesRoot, got %v", err)
		}

		// Non-existent tail containing ".." MUST be rejected.
		s3 := filepath.Join(d2, "s3")
		if err := os.Symlink("s1/missing_dir/../../outside", s3); err != nil {
			t.Fatal(err)
		}
		if _, err := c.validateSymlinkTarget(s3); !errors.Is(err, ErrPathEscapesRoot) {
			t.Fatalf("dangling symlink with '..' in non-existent tail expected ErrPathEscapesRoot, got %v", err)
		}

		// Chained dangling symlink escaping outside root MUST be rejected.
		outsideDir := t.TempDir()
		sOut := filepath.Join(d2, "s_out")
		if err := os.Symlink(filepath.Join(outsideDir, "missing_parent"), sOut); err != nil {
			t.Fatal(err)
		}
		sChain := filepath.Join(d2, "s_chain")
		if err := os.Symlink("s_out/leaf.txt", sChain); err != nil {
			t.Fatal(err)
		}
		if _, err := c.validateSymlinkTarget(sChain); !errors.Is(err, ErrPathEscapesRoot) {
			t.Fatalf("chained dangling symlink escaping root expected ErrPathEscapesRoot, got %v", err)
		}

		// Valid dangling symlink strictly inside root MUST still succeed.
		sValid := filepath.Join(d2, "s_valid")
		if err := os.Symlink("../future_dir/future.mp4", sValid); err != nil {
			t.Fatal(err)
		}
		resolved, err := c.validateSymlinkTarget(sValid)
		if err != nil {
			t.Fatalf("valid dangling symlink inside root rejected: %v", err)
		}
		wantValid := filepath.Join(c.realRoot, "d1", "future_dir", "future.mp4")
		if filepath.Clean(resolved) != filepath.Clean(wantValid) {
			t.Fatalf("resolved = %q, want %q", resolved, wantValid)
		}
	})
}
