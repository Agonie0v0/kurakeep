package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/deadblue/elevengo"
	eerrors "github.com/deadblue/elevengo/lowlevel/errors"
	lltypes "github.com/deadblue/elevengo/lowlevel/types"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestR2P115RiskMessagePrecisionAndJSONTruncation(t *testing.T) {
	ctx := t.Context()

	// 1. Broad "异常" in non-risk messages like "磁力链接异常" must NOT trigger gate pause.
	t.Run("magnet_abnormal_no_pause", func(t *testing.T) {
		var listCalls atomic.Int32
		c := mockP115(t, func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/app/uploadinfo":
				return p115Reply(200, mock115Auth), nil
			case "/files":
				if listCalls.Add(1) == 1 {
					return p115Reply(200, `{"state":false,"errno":10004,"error":"磁力链接异常"}`), nil
				}
				return p115Reply(200, `{"state":true,"cid":"777","count":0,"data":[]}`), nil
			}
			return p115Reply(404, `{}`), nil
		})
		if _, err := c.ListDir(ctx, "777"); err == nil {
			t.Fatal("expected error on 10004 ApiError")
		}
		if err := c.http.gate.check(); err != nil {
			t.Fatalf("磁力链接异常 must NOT pause 115 gate: %v", err)
		}
		if _, err := c.ListDir(ctx, "777"); err != nil {
			t.Fatalf("follow-up ListDir must succeed without cooldown: %v", err)
		}
	})

	// 2. Precise risk phrases in ApiError DO trigger 30m pause.
	for _, phrase := range []string{"账号异常", "访问异常", "操作异常", "环境异常", "IP异常"} {
		t.Run("precise_risk_"+phrase, func(t *testing.T) {
			c := mockP115(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/app/uploadinfo" {
					return p115Reply(200, mock115Auth), nil
				}
				return p115Reply(200, fmt.Sprintf(`{"state":false,"errno":50001,"error":"检测到%s，请稍后再试"}`, phrase)), nil
			})
			start := time.Now()
			if _, err := c.ListDir(ctx, "777"); err == nil {
				t.Fatalf("expected error for %s", phrase)
			}
			if c.http.gate.pauseUntil.Before(start.Add(29 * time.Minute)) {
				t.Fatalf("phrase %s must trigger 30m pause, got pauseUntil=%v", phrase, c.http.gate.pauseUntil)
			}
		})
	}

	// 3. Outer wrapped error text containing risk words must NOT trigger 30m pause.
	t.Run("wrapped_error_outer_text_no_pause", func(t *testing.T) {
		c := mockP115(t, func(r *http.Request) (*http.Response, error) {
			return p115Reply(200, mock115Auth), nil
		})
		c.http.ctx = ctx

		outer1 := fmt.Errorf("业务目录(账号异常/风控测试): %w", eerrors.ErrNotExist)
		_ = c.handleError(outer1)
		if err := c.http.gate.check(); err != nil {
			t.Fatalf("outer wrapped non-API error triggered pause: %v", err)
		}

		outer2 := fmt.Errorf("外层包装含账号异常与频繁: %w", &eerrors.ApiError{Code: 10004, Message: "磁力链接异常"})
		_ = c.handleError(outer2)
		if err := c.http.gate.check(); err != nil {
			t.Fatalf("outer text around benign ApiError triggered pause: %v", err)
		}

		// Real ApiError with risk phrase inside a wrapper DOES trigger pause (via ApiError.Message).
		outer3 := fmt.Errorf("outer: %w", &eerrors.ApiError{Code: 50001, Message: "访问异常"})
		start := time.Now()
		_ = c.handleError(outer3)
		if c.http.gate.pauseUntil.Before(start.Add(29 * time.Minute)) {
			t.Fatalf("wrapped risk ApiError must trigger 30m pause, got %v", c.http.gate.pauseUntil)
		}
	})

	// 4. Truncated JSON ("unexpected end of JSON input" / io.ErrUnexpectedEOF) must NOT trigger 30m pause,
	//    while HTML interception ("invalid character '<'") MUST trigger 30m pause.
	t.Run("json_truncation_vs_html_waf", func(t *testing.T) {
		var dummy map[string]any
		truncErr := json.Unmarshal([]byte(`{"state":true,"data":`), &dummy)
		if truncErr == nil || isHTMLOrJSONSyntaxError(truncErr) {
			t.Fatalf("expected truncated JSON SyntaxError to return isHTMLOrJSONSyntaxError=false, err=%v", truncErr)
		}
		htmlErr := json.Unmarshal([]byte(`<html><body>WAF</body></html>`), &dummy)
		if htmlErr == nil || !isHTMLOrJSONSyntaxError(htmlErr) {
			t.Fatalf("expected HTML SyntaxError to return isHTMLOrJSONSyntaxError=true, err=%v", htmlErr)
		}

		var calls atomic.Int32
		c := mockP115(t, func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/app/uploadinfo" {
				return p115Reply(200, mock115Auth), nil
			}
			if calls.Add(1) == 1 {
				return p115Reply(200, `{"state":true,"cid":"777","count":1,"data":[{"fid":"1"`), nil
			}
			return p115Reply(200, `{"state":true,"cid":"777","count":0,"data":[]}`), nil
		})
		if _, err := c.ListDir(ctx, "777"); err == nil {
			t.Fatal("expected error on truncated JSON response")
		}
		if err := c.http.gate.check(); err != nil {
			t.Fatalf("truncated JSON must NOT trigger 115 gate pause: %v", err)
		}
		if _, err := c.ListDir(ctx, "777"); err != nil {
			t.Fatalf("follow-up ListDir after truncated JSON must succeed: %v", err)
		}
	})
}

func TestR2P115CDNAndOSSIsolationAndDownloadBytes(t *testing.T) {
	ctx := t.Context()

	// 1. Domain classification: main API vs OSS upload vs download CDN.
	mainReq, _ := http.NewRequest(http.MethodGet, "https://webapi.115.com/files", nil)
	ossReq, _ := http.NewRequest(http.MethodPost, "https://fhnfile.oss-cn-shenzhen.aliyuncs.com/upload", nil)
	cdnReq, _ := http.NewRequest(http.MethodGet, "https://cdnfhnfile.115cdn.net/dl/file.mp4", nil)
	if !isP115MainAPIDomain(mainReq) || isP115OSSUploadDomain(mainReq) {
		t.Fatal("webapi.115.com must be main API and not OSS")
	}
	if isP115MainAPIDomain(ossReq) || !isP115OSSUploadDomain(ossReq) {
		t.Fatal("*.aliyuncs.com must be OSS upload domain and not main API")
	}
	if isP115MainAPIDomain(cdnReq) || isP115OSSUploadDomain(cdnReq) {
		t.Fatal("cdnfhnfile.115cdn.net must be neither main API nor OSS")
	}

	// OSS 403 must NOT be misclassified as p115CDNForbiddenError and must NOT lock main API for 30m.
	cOSS := mockP115(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/app/uploadinfo":
			return p115Reply(200, mock115Auth), nil
		case "/files":
			return p115Reply(200, `{"state":true,"cid":"12","count":0,"data":[]}`), nil
		case "/3.0/sampleinitupload.php":
			return p115Reply(200, `{"host":"https://fhnfile.oss-cn-shenzhen.aliyuncs.com/put","object":"obj"}`), nil
		case "/put":
			return p115Reply(http.StatusForbidden, "oss signature expired"), nil
		}
		return p115Reply(404, `{}`), nil
	})
	_, ossErr := cOSS.UploadFile(ctx, "12", "a.jpg", []byte("data"), nil)
	var cdnForb *p115CDNForbiddenError
	var ossUploadErr *p115OSSUploadError
	if ossErr == nil || errors.As(ossErr, &cdnForb) || !errors.As(ossErr, &ossUploadErr) {
		t.Fatalf("OSS 403 must fail as *p115OSSUploadError, not p115CDNForbiddenError: %v", ossErr)
	}
	if err := cOSS.http.gate.check(); err != nil {
		t.Fatalf("OSS 403 must NOT pause main API gate (0s pause): %v", err)
	}

	// 2. CDN errors via OpenDownload (429, 509, 405, 403+Retry-After, 404, 410, 502, timeout) NEVER pause main API.
	for _, tc := range []struct {
		name  string
		code  int
		retry string
	}{
		{"429", 429, "120"},
		{"509", 509, ""},
		{"405", 405, ""},
		{"403_retry_after", 403, "300"},
		{"404", 404, ""},
		{"410", 410, ""},
		{"502", 502, ""},
	} {
		t.Run("cdn_"+tc.name, func(t *testing.T) {
			c := mockP115(t, func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/app/uploadinfo":
					return p115Reply(200, mock115Auth), nil
				case "/files":
					return p115Reply(200, `{"state":true,"cid":"777","count":0,"data":[]}`), nil
				}
				return p115Reply(404, `{}`), nil
			})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.retry != "" {
					w.Header().Set("Retry-After", tc.retry)
				}
				w.WriteHeader(tc.code)
			}))
			defer srv.Close()

			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/dl.mp4", nil)
			if _, err := c.OpenDownload(srv.Client(), req); err == nil {
				t.Fatalf("expected error for CDN HTTP %d", tc.code)
			}
			if err := c.http.gate.check(); err != nil {
				t.Fatalf("CDN HTTP %d must NOT pause main API gate: %v", tc.code, err)
			}
			if _, err := c.ListDir(ctx, "777"); err != nil {
				t.Fatalf("main API ListDir failed after CDN HTTP %d: %v", tc.code, err)
			}
		})
	}

	// CDN timeout via OpenDownload must NOT pause main API gate either.
	t.Run("cdn_timeout_no_pause", func(t *testing.T) {
		c := mockP115(t, func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/app/uploadinfo":
				return p115Reply(200, mock115Auth), nil
			case "/files":
				return p115Reply(200, `{"state":true,"cid":"777","count":0,"data":[]}`), nil
			}
			return p115Reply(404, `{}`), nil
		})
		timeoutClient := &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, context.DeadlineExceeded
			}),
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://cdnfhnfile.115cdn.net/slow.mp4", nil)
		if _, err := c.OpenDownload(timeoutClient, req); err == nil {
			t.Fatal("expected error on CDN timeout")
		}
		if err := c.http.gate.check(); err != nil {
			t.Fatalf("CDN timeout must NOT pause main API gate: %v", err)
		}
		if _, err := c.ListDir(ctx, "777"); err != nil {
			t.Fatalf("main API ListDir failed after CDN timeout: %v", err)
		}
	})

	// 3. DownloadBytes:
	//    - releases gate.slot before reading response body (concurrent ListDir succeeds while body streams)
	//    - CDN 404/502 does not pause main API (no 30s pause)
	//    - custom SetDownloadHTTPClient is used
	t.Run("download_bytes_nongated_body_and_no_pause", func(t *testing.T) {
		headersSent := make(chan struct{})
		releaseBody := make(chan struct{})
		var mode atomic.Int32 // 0=slow-ok, 1=404, 2=502

		cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch mode.Load() {
			case 1:
				w.WriteHeader(http.StatusNotFound)
				return
			case 2:
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusOK)
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			select {
			case <-headersSent:
			default:
				close(headersSent)
			}
			<-releaseBody
			_, _ = w.Write([]byte("streamed-body-ok"))
		}))
		defer cdnSrv.Close()

		c := mockP115(t, func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/app/uploadinfo":
				return p115Reply(200, mock115Auth), nil
			case "/files":
				return p115Reply(200, `{"state":true,"cid":"777","count":0,"data":[]}`), nil
			}
			return p115Reply(404, `{}`), nil
		})
		var customTransportHits atomic.Int32
		baseRT := cdnSrv.Client().Transport
		c.SetDownloadHTTPClient(&http.Client{
			Timeout: 10 * time.Second,
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				customTransportHits.Add(1)
				return baseRT.RoundTrip(req)
			}),
		})
		c.setCachedPickCode("301", "pc301")
		exp := time.Now().Add(30 * time.Minute).Unix()
		c.downloadSpecFn = func(_ context.Context, pickCode string) (lltypes.DownloadResult, error) {
			return lltypes.DownloadResult{
				"301": {
					FileName: "cover.jpg",
					FileSize: "1024",
					PickCode: pickCode,
					Url:      lltypes.DownloadUrl{Url: cdnSrv.URL + "/cover.jpg?t=" + strconv.FormatInt(exp, 10)},
				},
			}, nil
		}

		// Start DownloadBytes in background; it blocks in body read after headers arrive.
		type dlRes struct {
			data []byte
			err  error
		}
		dlCh := make(chan dlRes, 1)
		go func() {
			b, err := c.DownloadBytes(ctx, "301", 1<<20, DownloadOptions{})
			dlCh <- dlRes{b, err}
		}()

		select {
		case <-headersSent:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for CDN headers")
		}

		// While DownloadBytes is reading the body, gate.slot MUST already be released so ListDir completes immediately!
		listDone := make(chan error, 1)
		go func() {
			_, err := c.ListDir(ctx, "777")
			listDone <- err
		}()
		select {
		case err := <-listDone:
			if err != nil {
				t.Fatalf("concurrent ListDir during DownloadBytes body read failed: %v", err)
			}
		case <-time.After(2 * time.Second):
			close(releaseBody)
			t.Fatal("DownloadBytes held gate.slot during body io.ReadAll, blocking ListDir")
		}

		close(releaseBody)
		res := <-dlCh
		if res.err != nil || string(res.data) != "streamed-body-ok" {
			t.Fatalf("DownloadBytes = (%q, %v)", string(res.data), res.err)
		}
		if customTransportHits.Load() != 1 {
			t.Fatalf("expected custom download HTTP client to be used once, got %d", customTransportHits.Load())
		}

		// CDN 404 & 502 in DownloadBytes must NOT pause main API gate.
		for _, m := range []int32{1, 2} {
			mode.Store(m)
			if _, err := c.DownloadBytes(ctx, "301", 1<<20, DownloadOptions{}); err == nil {
				t.Fatalf("expected error for CDN mode %d", m)
			}
			if err := c.http.gate.check(); err != nil {
				t.Fatalf("DownloadBytes CDN error (mode %d) paused main gate: %v", m, err)
			}
			if _, err := c.ListDir(ctx, "777"); err != nil {
				t.Fatalf("ListDir failed after DownloadBytes CDN error (mode %d): %v", m, err)
			}
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestR2P115ListDirPrewarmsPickCodeAndDuration(t *testing.T) {
	ctx := t.Context()
	var fileGetCalls atomic.Int32
	c := mockP115(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/app/uploadinfo":
			return p115Reply(200, mock115Auth), nil
		case "/files":
			return p115Reply(200, `{"state":true,"cid":"777","count":1,"data":[{"fid":"501","cid":"777","n":"video.mp4","s":8192,"pc":"pc501","play_long":1234.5,"te":"1700000100"}]}`), nil
		}
		return p115Reply(404, `{}`), nil
	})
	c.fileGetFn = func(_ context.Context, fileID string) (elevengo.File, error) {
		fileGetCalls.Add(1)
		return elevengo.File{FileId: fileID, PickCode: "from-fileget", MediaDuration: 999}, nil
	}
	exp := time.Now().Add(30 * time.Minute).Unix()
	c.downloadSpecFn = func(_ context.Context, pickCode string) (lltypes.DownloadResult, error) {
		return lltypes.DownloadResult{
			"501": {
				FileName: "video.mp4",
				FileSize: "8192",
				PickCode: pickCode,
				Url:      lltypes.DownloadUrl{Url: "https://cdn.115.com/video.mp4?t=" + strconv.FormatInt(exp, 10)},
			},
		}, nil
	}

	entries, err := c.ListDir(ctx, "777")
	if err != nil || len(entries) != 1 {
		t.Fatalf("ListDir = (%+v, %v)", entries, err)
	}

	// setCachedPickCode without duration must NOT clobber the cached MediaDuration from ListDir.
	c.setCachedPickCode("501", "pc501")

	src, err := c.GetDownloadSource(ctx, "501", DownloadOptions{})
	if err != nil {
		t.Fatalf("GetDownloadSource err = %v", err)
	}
	if fileGetCalls.Load() != 0 {
		t.Fatalf("expected 0 redundant FileGet calls after ListDir prewarm, got %d", fileGetCalls.Load())
	}
	if src.Duration != 1234.5 {
		t.Fatalf("src.Duration = %v, want 1234.5", src.Duration)
	}
}

func TestR2DirectURLCacheExpiryTimestampBounds(t *testing.T) {
	now := time.Unix(1_750_000_000, 0)
	cache := NewDirectURLCacheWithOptions(16, 30*time.Minute, 60*time.Second, 5*time.Minute)
	cache.now = func() time.Time { return now }
	ctx := t.Context()

	// 1. Small version-like ?t=1 or ?t=12345 must NOT be treated as expired Unix timestamp; fall back to defaultTTL (30m).
	for _, rawT := range []string{"1", "12345", "999999999", "99999999999999"} {
		var calls atomic.Int32
		key := DirectURLCacheKey{Backend: "115", Scope: "s", Key: "ver-" + rawT, UserAgent: "UA"}
		res1, err := cache.Resolve(ctx, key, func(context.Context) (*DirectURLResult, error) {
			calls.Add(1)
			return &DirectURLResult{URL: "https://cdn.example.com/a.mp4?t=" + rawT}, nil
		})
		if err != nil {
			t.Fatalf("Resolve(t=%s) err = %v", rawT, err)
		}
		wantExp := now.Add(30 * time.Minute).Unix()
		if res1.ExpiresAt != wantExp {
			t.Fatalf("t=%s ExpiresAt = %d, want defaultTTL %d", rawT, res1.ExpiresAt, wantExp)
		}
		res2, err := cache.Resolve(ctx, key, func(context.Context) (*DirectURLResult, error) {
			calls.Add(1)
			return &DirectURLResult{URL: "https://cdn.example.com/a.mp4?t=" + rawT}, nil
		})
		if err != nil || !res2.Cached || calls.Load() != 1 {
			t.Fatalf("t=%s expected cached hit, got res2=%+v calls=%d err=%v", rawT, res2, calls.Load(), err)
		}
	}

	// 2. 13-digit millisecond timestamp ?t=<ms> is converted to seconds and clamped with 5m margin.
	expSec := now.Add(20 * time.Minute).Unix()
	expMs := expSec * 1000
	msRes, err := cache.Resolve(ctx, DirectURLCacheKey{Backend: "115", Scope: "s", Key: "ms", UserAgent: "UA"}, func(context.Context) (*DirectURLResult, error) {
		return &DirectURLResult{URL: fmt.Sprintf("https://cdn.example.com/a.mp4?t=%d", expMs)}, nil
	})
	if err != nil {
		t.Fatalf("Resolve(ms) err = %v", err)
	}
	wantMsExp := now.Add(15 * time.Minute).Unix()
	if msRes.ExpiresAt != wantMsExp {
		t.Fatalf("13-digit ms ExpiresAt = %d, want %d", msRes.ExpiresAt, wantMsExp)
	}
}

func TestR2CD2UploadFileRefusesDirectoryAndChecksRestoreDeleteSuccess(t *testing.T) {
	ctx := t.Context()

	// 1. Existing directory at targetPath -> UploadFile MUST refuse with ErrAlreadyExists,
	//    NEVER calling RenameFile or DeleteFiles!
	t.Run("refuses_existing_directory_via_find", func(t *testing.T) {
		srv := &mockCD2Server{
			expectedAuth: "tok",
			findFiles: map[string]cd2File{
				"/lib/SubDir": {ID: "d-1", Name: "SubDir", FullPathName: "/lib/SubDir", IsDirectory: true},
			},
			existingFiles: map[string][]byte{
				"/lib/SubDir": []byte("dir-marker"),
			},
		}
		addr := startMockCD2Server(t, srv)
		client, err := NewCd2Client(addr, "tok")
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()

		_, err = client.UploadFile(ctx, "/lib", "SubDir", []byte("file-bytes"), nil)
		if !errors.Is(err, ErrAlreadyExists) {
			t.Fatalf("expected ErrAlreadyExists when target is directory, got %v", err)
		}
		srv.mu.Lock()
		renamed, deleted := len(srv.renamed), len(srv.deleted)
		srv.mu.Unlock()
		if renamed != 0 || deleted != 0 {
			t.Fatalf("directory must NEVER be renamed or deleted: renamed=%d deleted=%d", renamed, deleted)
		}
	})

	// 2. When FindFileByPath is Unimplemented, fallback to ListDir STILL refuses existing directory.
	t.Run("refuses_existing_directory_via_listdir_fallback", func(t *testing.T) {
		lis, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		srv := &mockCD2Server{
			expectedAuth: "tok",
			existingFiles: map[string][]byte{
				"/lib/SubDir": []byte("dir-marker"),
			},
			subFiles: map[string][][]cd2File{
				"/lib": {{{ID: "d-1", Name: "SubDir", FullPathName: "/lib/SubDir", IsDirectory: true}}},
			},
		}
		grpcServer := grpc.NewServer(grpc.ForceServerCodec(wireCodec{}))
		desc := grpc.ServiceDesc{
			ServiceName: "clouddrive.CloudDriveFileSrv",
			HandlerType: (*any)(nil),
			Methods: []grpc.MethodDesc{
				{
					MethodName: "FindFileByPath",
					Handler: func(_ any, _ context.Context, _ func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
						return nil, status.Error(codes.Unimplemented, "unimplemented")
					},
				},
				{
					MethodName: "CreateFile",
					Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
						return srv.createFileHandler(ctx, dec)
					},
				},
				{
					MethodName: "RenameFile",
					Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
						return srv.renameFileHandler(ctx, dec)
					},
				},
				{
					MethodName: "DeleteFiles",
					Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
						return srv.deleteFilesHandler(ctx, dec)
					},
				},
			},
			Streams: []grpc.StreamDesc{
				{StreamName: "GetSubFiles", ServerStreams: true, Handler: srv.getSubFilesHandler},
			},
			Metadata: "clouddrive.proto",
		}
		grpcServer.RegisterService(&desc, srv)
		go func() { _ = grpcServer.Serve(lis) }()
		t.Cleanup(func() { grpcServer.Stop(); _ = lis.Close() })

		client, err := NewCd2Client(lis.Addr().String(), "tok")
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()

		_, err = client.UploadFile(ctx, "/lib", "SubDir", []byte("file-bytes"), nil)
		if !errors.Is(err, ErrAlreadyExists) {
			t.Fatalf("expected ErrAlreadyExists via ListDir fallback, got %v", err)
		}
		srv.mu.Lock()
		renamed, deleted := len(srv.renamed), len(srv.deleted)
		srv.mu.Unlock()
		if renamed != 0 || deleted != 0 {
			t.Fatalf("directory must NEVER be renamed or deleted: renamed=%d deleted=%d", renamed, deleted)
		}
	})

	// 3. restoreBackup records delResp.Success == false in returned error.
	t.Run("restore_backup_checks_delete_success", func(t *testing.T) {
		lis, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		srv := &mockCD2Server{
			expectedAuth:     "tok",
			writeFailAtChunk: 1,
			existingFiles: map[string][]byte{
				"/lib/poster.jpg": []byte("orig"),
			},
		}
		grpcServer := grpc.NewServer(grpc.ForceServerCodec(wireCodec{}))
		desc := grpc.ServiceDesc{
			ServiceName: "clouddrive.CloudDriveFileSrv",
			HandlerType: (*any)(nil),
			Methods: []grpc.MethodDesc{
				{
					MethodName: "FindFileByPath",
					Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
						return srv.findFileByPathHandler(ctx, dec)
					},
				},
				{
					MethodName: "CreateFile",
					Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
						return srv.createFileHandler(ctx, dec)
					},
				},
				{
					MethodName: "WriteToFile",
					Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
						return srv.writeToFileHandler(ctx, dec)
					},
				},
				{
					MethodName: "CloseFile",
					Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
						return srv.closeFileHandler(ctx, dec)
					},
				},
				{
					MethodName: "RenameFile",
					Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
						return srv.renameFileHandler(ctx, dec)
					},
				},
				{
					MethodName: "DeleteFiles",
					Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
						if err := srv.checkAuth(ctx); err != nil {
							return nil, err
						}
						var req multiFileRequest
						_ = dec(&req)
						return &fileOperationResult{Success: false, ErrorMessage: "partial delete denied"}, nil
					},
				},
			},
			Metadata: "clouddrive.proto",
		}
		grpcServer.RegisterService(&desc, srv)
		go func() { _ = grpcServer.Serve(lis) }()
		t.Cleanup(func() { grpcServer.Stop(); _ = lis.Close() })

		client, err := NewCd2Client(lis.Addr().String(), "tok")
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()

		_, err = client.UploadFile(ctx, "/lib", "poster.jpg", []byte("new-bytes"), nil)
		if err == nil || !strings.Contains(err.Error(), "partial delete denied") {
			t.Fatalf("expected error mentioning delResp.Success=false ('partial delete denied'), got %v", err)
		}
	})

	// 4. backupName generates unique names even within the exact same timestamp.
	t.Run("backup_name_unique_within_same_second", func(t *testing.T) {
		fixed := time.Unix(1700001234, 567890)
		seen := make(map[string]struct{}, 32)
		for range 32 {
			bn := backupName("poster.jpg", fixed)
			if !IsBackupName(bn) || !strings.HasSuffix(bn, "_poster.jpg") {
				t.Fatalf("unexpected backupName: %q", bn)
			}
			if _, dup := seen[bn]; dup {
				t.Fatalf("duplicate backupName within same timestamp: %q", bn)
			}
			seen[bn] = struct{}{}
		}
	})
}

func TestR2LocalClientCopyFilesPoliciesDirsAndSecurity(t *testing.T) {
	c, root := newTestLocal(t)
	ctx := t.Context()

	var _ ExplorerCopier = c

	// Seed source file and nested source directory.
	_ = os.MkdirAll(filepath.Join(root, "src", "folder", "nested"), 0o755)
	_ = os.MkdirAll(filepath.Join(root, "dest"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "src", "a.txt"), []byte("new-a"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "src", "folder", "f1.txt"), []byte("new-f1"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "src", "folder", "nested", "f2.txt"), []byte("new-f2"), 0o644)

	// 1. Fresh copy of both a file and a recursive directory.
	if err := c.CopyFiles(ctx, []string{"/src/a.txt", "/src/folder"}, "/dest", CD2ConflictSkip); err != nil {
		t.Fatalf("CopyFiles fresh: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "dest", "a.txt")); string(b) != "new-a" {
		t.Fatalf("dest/a.txt = %q", string(b))
	}
	if b, _ := os.ReadFile(filepath.Join(root, "dest", "folder", "nested", "f2.txt")); string(b) != "new-f2" {
		t.Fatalf("dest/folder/nested/f2.txt = %q", string(b))
	}

	// Mutate destination to test all 3 conflict policies.
	_ = os.WriteFile(filepath.Join(root, "dest", "a.txt"), []byte("existing-a"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "dest", "folder", "f1.txt"), []byte("existing-f1"), 0o644)

	// 2. CD2ConflictSkip keeps existing targets untouched.
	if err := c.CopyFiles(ctx, []string{"/src/a.txt", "/src/folder"}, "/dest", CD2ConflictSkip); err != nil {
		t.Fatalf("CopyFiles skip: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "dest", "a.txt")); string(b) != "existing-a" {
		t.Fatalf("skip modified dest/a.txt: %q", string(b))
	}
	if b, _ := os.ReadFile(filepath.Join(root, "dest", "folder", "f1.txt")); string(b) != "existing-f1" {
		t.Fatalf("skip modified dest/folder/f1.txt: %q", string(b))
	}

	// 3. CD2ConflictRename creates "a (1).txt" and "folder (1)" while preserving existing ones.
	if err := c.CopyFiles(ctx, []string{"/src/a.txt", "/src/folder"}, "/dest", CD2ConflictRename); err != nil {
		t.Fatalf("CopyFiles rename: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "dest", "a.txt")); string(b) != "existing-a" {
		t.Fatalf("rename modified original dest/a.txt: %q", string(b))
	}
	if b, _ := os.ReadFile(filepath.Join(root, "dest", "a (1).txt")); string(b) != "new-a" {
		t.Fatalf("dest/a (1).txt = %q", string(b))
	}
	if b, _ := os.ReadFile(filepath.Join(root, "dest", "folder (1)", "nested", "f2.txt")); string(b) != "new-f2" {
		t.Fatalf("dest/folder (1)/nested/f2.txt = %q", string(b))
	}

	// 4. CD2ConflictOverwrite replaces both file and directory cleanly without leftover backup/temp files.
	if err := c.CopyFiles(ctx, []string{"/src/a.txt", "/src/folder"}, "/dest", CD2ConflictOverwrite); err != nil {
		t.Fatalf("CopyFiles overwrite: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "dest", "a.txt")); string(b) != "new-a" {
		t.Fatalf("overwrite dest/a.txt = %q", string(b))
	}
	if b, _ := os.ReadFile(filepath.Join(root, "dest", "folder", "f1.txt")); string(b) != "new-f1" {
		t.Fatalf("overwrite dest/folder/f1.txt = %q", string(b))
	}
	des, _ := os.ReadDir(filepath.Join(root, "dest"))
	for _, de := range des {
		if IsBackupName(de.Name()) || strings.HasPrefix(de.Name(), ".kk_copy_") {
			t.Fatalf("leftover temp/backup entry after overwrite: %s", de.Name())
		}
	}

	// Copying a file onto itself with Overwrite must be a safe no-op (never delete source!).
	if err := c.CopyFiles(ctx, []string{"/src/a.txt"}, "/src", CD2ConflictOverwrite); err != nil {
		t.Fatalf("self overwrite copy failed: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "src", "a.txt")); string(b) != "new-a" {
		t.Fatalf("self overwrite damaged source: %q", string(b))
	}

	// 5. Reject copying directory into itself or its subdirectory, root copy, traversal, and invalid policy.
	if err := c.CopyFiles(ctx, []string{"/src/folder"}, "/src/folder", CD2ConflictRename); err == nil {
		t.Fatal("copying directory into itself must fail")
	}
	if err := c.CopyFiles(ctx, []string{"/src/folder"}, "/src/folder/nested", CD2ConflictRename); err == nil {
		t.Fatal("copying directory into its subdirectory must fail")
	}
	if err := c.CopyFiles(ctx, []string{"/"}, "/dest", CD2ConflictSkip); err == nil {
		t.Fatal("copying root must fail")
	}
	if err := c.CopyFiles(ctx, []string{"../escape.txt"}, "/dest", CD2ConflictSkip); !errors.Is(err, ErrPathEscapesRoot) {
		t.Fatalf("traversal source expected ErrPathEscapesRoot, got %v", err)
	}
	if err := c.CopyFiles(ctx, []string{"/src/a.txt"}, "/../outside", CD2ConflictSkip); !errors.Is(err, ErrPathEscapesRoot) {
		t.Fatalf("traversal dest expected ErrPathEscapesRoot, got %v", err)
	}
	if err := c.CopyFiles(ctx, []string{"/src/a.txt"}, "/dest", 99); err == nil {
		t.Fatal("unknown conflict policy must fail")
	}

	// 6. Symlink escaping LocalRoot (both top-level and nested inside a copied dir) must be rejected.
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	_ = os.WriteFile(outsideFile, []byte("top-secret"), 0o644)

	topLink := filepath.Join(root, "src", "escape_link.txt")
	if err := os.Symlink(outsideFile, topLink); err == nil {
		if err := c.CopyFiles(ctx, []string{"/src/escape_link.txt"}, "/dest", CD2ConflictOverwrite); !errors.Is(err, ErrPathEscapesRoot) {
			t.Fatalf("escaping top-level symlink expected ErrPathEscapesRoot, got %v", err)
		}
		_ = os.MkdirAll(filepath.Join(root, "src", "bad_dir"), 0o755)
		_ = os.Symlink(outsideFile, filepath.Join(root, "src", "bad_dir", "leak.txt"))
		if err := c.CopyFiles(ctx, []string{"/src/bad_dir"}, "/dest", CD2ConflictOverwrite); !errors.Is(err, ErrPathEscapesRoot) {
			t.Fatalf("escaping nested symlink expected ErrPathEscapesRoot, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(root, "dest", "bad_dir")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed directory copy should clean up partial destination, stat err=%v", err)
		}
	}
}

func TestR2ProcMountsTTLCacheAndWindowsMountDetection(t *testing.T) {
	// 1. /proc/mounts cache hits within 5s TTL and refreshes after TTL expires.
	origReader := procMountsReader
	origNow := procMountsNow
	t.Cleanup(func() {
		procMountsReader = origReader
		procMountsNow = origNow
		resetProcMountsCache()
	})
	resetProcMountsCache()

	var mu sync.Mutex
	fakeNow := time.Unix(1_750_000_000, 0)
	procMountsNow = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return fakeNow
	}

	var readCount atomic.Int32
	procMountsReader = func() ([]byte, error) {
		n := readCount.Add(1)
		if n == 1 {
			return []byte("CloudDrive /mnt/cd2 fuse.clouddrive rw 0 0\n"), nil
		}
		return []byte("/dev/sda1 / ext4 rw 0 0\n"), nil
	}

	if !IsCloudFUSEPath("/mnt/cd2/115/movie.mp4") {
		t.Fatal("expected /mnt/cd2 to be detected as FUSE")
	}
	if !IsCloudFUSEPath("/mnt/cd2/115/other.mp4") {
		t.Fatal("expected cached /mnt/cd2 hit")
	}
	if readCount.Load() != 1 {
		t.Fatalf("expected /proc/mounts read once within 5s TTL, got %d", readCount.Load())
	}

	mu.Lock()
	fakeNow = fakeNow.Add(procMountsCacheTTL + time.Second)
	mu.Unlock()
	if IsCloudFUSEPath("/mnt/cd2/115/movie.mp4") {
		t.Fatal("expected refreshed /proc/mounts after TTL to report non-FUSE")
	}
	if readCount.Load() != 2 {
		t.Fatalf("expected /proc/mounts re-read after TTL expiry, got %d", readCount.Load())
	}

	// 2. Windows UNC and WinFsp/rclone/DRIVE_REMOTE helpers.
	if !isWindowsUNCPath(`\\nas\media\SSIS-001.mp4`) || !isWindowsUNCPath(`\\?\UNC\127.0.0.1\CloudDrive\a.mp4`) {
		t.Fatal("UNC paths must be recognized as network/cloud mounts")
	}
	if isWindowsUNCPath(`\\?\C:\local\a.mp4`) || isWindowsUNCPath(`C:\local\a.mp4`) || isWindowsUNCPath(`/mnt/local`) {
		t.Fatal("local paths must not be misclassified as UNC")
	}
	if !IsCloudFUSEPath(`\\127.0.0.1\CloudDrive\115\movie.mp4`) {
		t.Fatal("IsCloudFUSEPath must return true for UNC path")
	}
	if !isWindowsCloudOrNetworkMount(winDriveRemote, "Media", "NTFS") {
		t.Fatal("DRIVE_REMOTE must be recognized as cloud/network mount")
	}
	for _, tc := range []struct {
		vol, fs string
		want    bool
	}{
		{"CloudDrive", "WinFsp", true},
		{"", "FUSE-rclone", true},
		{"", "Dokan", true},
		{"rclone_115", "NTFS", true},
		{"LocalDisk", "NTFS", false},
		{"Data", "ReFS", false},
	} {
		if got := isWindowsCloudOrNetworkMount(3, tc.vol, tc.fs); got != tc.want {
			t.Errorf("isWindowsCloudOrNetworkMount(FIXED, %q, %q) = %v, want %v", tc.vol, tc.fs, got, tc.want)
		}
	}
	_ = bytes.Equal
}
