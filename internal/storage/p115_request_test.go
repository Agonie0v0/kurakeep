package storage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/deadblue/elevengo"
	llapi "github.com/deadblue/elevengo/lowlevel/api"
	eerrors "github.com/deadblue/elevengo/lowlevel/errors"
	lltypes "github.com/deadblue/elevengo/lowlevel/types"
	"github.com/deadblue/elevengo/option"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	mock115Cookie = "UID=1001_A1_1; CID=c1; SEID=s1"
	mock115Auth   = `{"state":true,"user_id":1001,"userkey":"temporary"}`
)

type p115DoFunc func(*http.Request) (*http.Response, error)

func (f p115DoFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

func p115Reply(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func mockP115(t *testing.T, do p115DoFunc) *P115Client {
	t.Helper()
	client, err := NewP115Client(mock115Cookie, option.Agent().WithHttpClient(do).WithVersion("27.0.5.7"))
	if err != nil {
		t.Fatal(err)
	}
	client.http.gate.interval = 0
	return client
}

func TestP115EngineSessionIsolationAndPacing(t *testing.T) {
	factory := NewClientFactory()
	cfg := config.AppConfig{Backend: config.Backend115, Cookies115: mock115Cookie}
	first, err := factory(cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := first.(*P115Client)
	if client.agent != nil || client.http.gate.interval != time.Second {
		t.Fatal("construction must be offline and default to one request per second")
	}
	const interval = 10 * time.Millisecond
	client.http.gate.interval = interval
	var mu sync.Mutex
	var paths []string
	var at []time.Time
	client.http.base = &mock115Transport{handler: func(r *http.Request, _ string) (int, string) {
		mu.Lock()
		defer mu.Unlock()
		paths = append(paths, r.URL.Path)
		at = append(at, time.Now())
		switch r.URL.Path {
		case "/1/web/1.0/api/getMultiVer":
			return 200, `{"state":true,"data":{"PC-115chrome":{"version_code":"27.0.5.7"}}}`
		case "/app/uploadinfo":
			return 200, mock115Auth
		case "/files/batch_rename":
			return 200, `{"state":true}`
		}
		return 404, ""
	}}
	ctx := t.Context()
	if _, err := first.ResolveDir(ctx, "777"); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Mkdir(ctx, "777", "test", NewPacer(0, 0, 1, true, nil)); err != nil {
		t.Fatal(err)
	}
	if len(paths) != 0 {
		t.Fatal("local operations issued requests")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			other, err := factory(cfg)
			if err != nil || other != first {
				t.Error("duplicate account session")
				return
			}
			if err := other.TestConnection(ctx); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	for _, id := range []string{"1", "2"} {
		if err := client.Rename(ctx, id, "test", nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(paths) != 4 || paths[1] != "/app/uploadinfo" {
		t.Fatalf("expected one version and auth request, two writes, got %v", paths)
	}
	for i, delay := range []time.Duration{interval, interval, 3 * interval} {
		if elapsed := at[i+1].Sub(at[i]); elapsed < delay {
			t.Fatalf("request %d only waited %v", i, elapsed)
		}
	}
	cfg.Cookies115 += "; KID=changed"
	next, err := factory(cfg)
	if err != nil || next == first || next.(*P115Client).http.gate != client.http.gate || next.(*P115Client).agent != nil {
		t.Fatal("new credentials must create a new session in the same lane")
	}
}

func TestP115RiskStopsPageAndQueuedRequests(t *testing.T) {
	var hits atomic.Int32
	c := mockP115(t, func(r *http.Request) (*http.Response, error) {
		hits.Add(1)
		if r.URL.Path == "/app/uploadinfo" {
			return p115Reply(200, mock115Auth), nil
		}
		if r.URL.Query().Get("offset") == "0" {
			return p115Reply(200, `{"state":true,"cid":"777","count":2,"data":[{"fid":"1","n":"a"}]}`), nil
		}
		return p115Reply(200, `{"state":false,"errno":911}`), nil
	})
	ctx := t.Context()
	entries, err := c.ListDir(ctx, "777")
	var stop *StopRunError
	if entries != nil || !errors.As(err, &stop) || !errors.Is(err, eerrors.ErrCaptchaRequired) {
		t.Fatalf("partial page or missing error: %v %v", entries, err)
	}
	if _, err = c.ListOfflineTasks(ctx); !errors.Is(err, eerrors.ErrCaptchaRequired) {
		t.Fatalf("offline request ignored cooldown: %v", err)
	}
	if err = c.Move(ctx, "1", "2", nil); !errors.Is(err, eerrors.ErrCaptchaRequired) {
		t.Fatalf("write ignored cooldown: %v", err)
	}
	if hits.Load() != 3 {
		t.Fatalf("unexpected requests during cooldown: %d", hits.Load())
	}
}

func TestP115HTTPBackoffAndTimeoutNoRetry(t *testing.T) {
	for _, tc := range []struct {
		name    string
		code    int
		after   string
		minWait time.Duration
	}{
		{"seconds", 429, "7200", 2 * time.Hour},
		{"date", 503, time.Now().Add(3 * time.Hour).UTC().Format(http.TimeFormat), 2 * time.Hour},
		{"short", 429, "1", p115RiskCooldown},
		{"timeout", 0, "", 30 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			c := mockP115(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/app/uploadinfo" {
					return p115Reply(200, mock115Auth), nil
				}
				if hits.Add(1) > 1 {
					return nil, errors.New("unexpected retry")
				}
				if tc.code == 0 {
					return nil, context.DeadlineExceeded
				}
				resp := p115Reply(tc.code, "limited")
				resp.Header.Set("Retry-After", tc.after)
				return resp, nil
			})
			start := time.Now()
			err := c.Rename(t.Context(), "1", "new", nil)
			if err == nil || c.http.gate.pauseUntil.Before(start.Add(tc.minWait)) {
				t.Fatalf("short cooldown: %v %v", c.http.gate.pauseUntil, err)
			}
			if err := c.TestConnection(t.Context()); err == nil || hits.Load() != 1 {
				t.Fatalf("replayed write or ignored cooldown: %d %v", hits.Load(), err)
			}
		})
	}
}

func TestP115CancellationReachesSDKAndQueue(t *testing.T) {
	entered, finished := make(chan struct{}), make(chan struct{})
	var hits atomic.Int32
	c := mockP115(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/app/uploadinfo" {
			return p115Reply(200, mock115Auth), nil
		}
		if hits.Add(1) > 1 {
			return p115Reply(200, `{"state":true,"cid":"777","count":1,"data":[{"fid":"25","n":"test"}]}`), nil
		}
		close(entered)
		select {
		case <-r.Context().Done():
			close(finished)
			return nil, r.Context().Err()
		case <-time.After(time.Second):
			return nil, errors.New("missing HTTP cancellation")
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := c.ListDir(ctx, "777")
		result <- err
	}()
	<-entered
	queued, stop := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer stop()
	if _, err := c.ListOfflineTasks(queued); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting request failed: %v", err)
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("missing cancellation: %v", err)
	}
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("HTTP request outlived caller")
	}
	if hits.Load() != 1 {
		t.Fatalf("canceled operation triggered %d requests", hits.Load())
	}
	entries, err := c.ListDir(t.Context(), "777")
	if err != nil || len(entries) != 1 || hits.Load() != 2 {
		t.Fatalf("cancellation unexpectedly blocked the next GET: %d %v", hits.Load(), err)
	}
}

func TestP115FailedGETKeepsOriginalCause(t *testing.T) {
	for _, code := range []int{401, 429, 502} {
		var hits atomic.Int32
		c := mockP115(t, func(*http.Request) (*http.Response, error) {
			hits.Add(1)
			return p115Reply(code, ""), nil
		})
		err := c.TestConnection(t.Context())
		if err == nil || !strings.Contains(err.Error(), strconv.Itoa(code)) {
			t.Fatalf("expected HTTP %d, got %v", code, err)
		}
		if c.TestConnection(t.Context()) == nil || hits.Load() != 1 {
			t.Fatalf("repeated GET after HTTP %d", code)
		}
		if (code == 429) != (time.Until(c.http.gate.pauseUntil) > time.Minute) {
			t.Fatalf("incorrect cooldown for HTTP %d: %v", code, c.http.gate.pauseUntil)
		}
	}
}

func TestP115UploadRejectsDuplicateBeforeAnyWrite(t *testing.T) {
	var writes atomic.Int32
	c := mockP115(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/app/uploadinfo":
			return p115Reply(200, mock115Auth), nil
		case "/files":
			return p115Reply(200, `{"state":true,"cid":"12","count":2,"data":[{"fid":"1","n":"poster.jpg"},{"fid":"2","n":"notes.txt"}]}`), nil
		}
		writes.Add(1)
		return nil, errors.New("unexpected request")
	})
	for _, name := range []string{"Poster.jpg", "notes.txt"} {
		_, err := c.UploadFile(t.Context(), "12", name, []byte("new content"), nil)
		var fatal *StopRunError
		if err == nil || !strings.Contains(err.Error(), "改名") || errors.As(err, &fatal) || writes.Load() != 0 {
			t.Fatalf("unsafe overwrite of %s: %v, writes=%d", name, err, writes.Load())
		}
	}
}

func TestP115UploadChallengeStopsBeforeContent(t *testing.T) {
	var paths []string
	c := mockP115(t, func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/app/uploadinfo":
			return p115Reply(200, mock115Auth), nil
		case "/files":
			return p115Reply(200, `{"state":true,"cid":"12","count":0,"data":[]}`), nil
		case "/3.0/sampleinitupload.php":
			return p115Reply(200, `{"state":false,"errno":911}`), nil
		}
		return p115Reply(200, `{"state":true}`), nil
	})
	_, err := c.UploadFile(t.Context(), "12", "poster.jpg", []byte("poster"), nil)
	var stop *StopRunError
	if !errors.As(err, &stop) || c.TestConnection(t.Context()) == nil || len(paths) != 3 || paths[2] != "/3.0/sampleinitupload.php" {
		t.Fatalf("upload ignored risk: %v %v", paths, err)
	}
}

func TestP115UploadAndDownloadFeedback(t *testing.T) {
	c := mockP115(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/app/uploadinfo":
			return p115Reply(200, mock115Auth), nil
		case "/files":
			return p115Reply(200, `{"state":true,"cid":"12","count":0,"data":[]}`), nil
		case "/3.0/sampleinitupload.php":
			return p115Reply(200, `{"host":"https://upload.invalid/form","object":"test"}`), nil
		case "/form":
			body, err := io.ReadAll(r.Body)
			if err != nil || !strings.Contains(string(body), "mock-poster") {
				t.Errorf("unexpected upload body: %v", err)
			}
			return p115Reply(200, `{"state":true,"data":{"file_id":"123"}}`), nil
		}
		return nil, errors.New("unexpected request")
	})
	id, err := c.UploadFile(t.Context(), "12", "poster.jpg", []byte("mock-poster"), nil)
	if err != nil || id != "123" {
		t.Fatalf("upload failed: %v %v", id, err)
	}
	stream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer stream.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, stream.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.OpenDownload(stream.Client(), req); err == nil {
		t.Fatal("download 429 must return an error")
	}
	if err := c.http.gate.check(); err != nil {
		t.Fatalf("CDN download 429 must not pause the SDK gate: %v", err)
	}
	if err := c.TestConnection(t.Context()); err != nil {
		t.Fatalf("main API must stay operational after CDN 429: %v", err)
	}
}

func TestCD2OfflineLimitStopsFallback(t *testing.T) {
	for _, upstream := range []error{status.Error(codes.ResourceExhausted, "quota"), status.Error(codes.Unknown, "115 请求过于频繁")} {
		srv := &mockCD2FullServer{cloudAPIs: []cd2CloudAPI{{Name: "115", UserName: "a", Path: "/115"}, {Name: "other", UserName: "b", Path: "/other"}}, listAllErr: upstream}
		client, err := NewCd2Client(startMockCD2FullServer(t, srv), "mock")
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.ListOfflineTasks(t.Context())
		client.Close()
		var stop *StopRunError
		srv.mu.Lock()
		calls, fallbacks := srv.listAllCalls, len(srv.listByPathCalls)
		srv.mu.Unlock()
		if !errors.As(err, &stop) || calls != 1 || fallbacks != 0 {
			t.Fatalf("probes after rate limit: %d/%d %v", calls, fallbacks, err)
		}
	}
}

func TestP115UploadOversizeReturnsRegularErrorAndSafeDeleteChecksEmpty(t *testing.T) {
	var deleted []string
	c := mockP115(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/app/uploadinfo":
			return p115Reply(200, mock115Auth), nil
		case "/files/get_info":
			switch r.URL.Query().Get("file_id") {
			case "101":
				return p115Reply(200, `{"state":true,"data":[{"fid":"","cid":"101","pid":"777","n":"empty-dir","te":"1700000000"}]}`), nil
			case "102":
				return p115Reply(200, `{"state":true,"data":[{"fid":"","cid":"102","pid":"777","n":"non-empty-dir","te":"1700000000"}]}`), nil
			case "201":
				return p115Reply(200, `{"state":true,"data":[{"fid":"201","cid":"102","n":"movie.mp4","s":"1024","te":"1700000100","sha":"AABBCC"}]}`), nil
			default:
				return p115Reply(200, `{"state":false,"errno":20008,"error":"not found"}`), nil
			}
		case "/files":
			switch r.URL.Query().Get("cid") {
			case "101":
				return p115Reply(200, `{"state":true,"cid":"101","count":0,"data":[]}`), nil
			case "102":
				return p115Reply(200, `{"state":true,"cid":"102","count":1,"data":[{"fid":"201","n":"movie.mp4","s":1024}]}`), nil
			}
			return p115Reply(200, `{"state":true,"cid":"0","count":0,"data":[]}`), nil
		case "/rb/delete":
			raw, _ := io.ReadAll(r.Body)
			deleted = append(deleted, string(raw))
			return p115Reply(200, `{"state":true}`), nil
		}
		return p115Reply(404, `{"state":false}`), nil
	})
	ctx := t.Context()

	// Oversized upload must return a normal error (never *StopRunError) so callers can continue batch runs.
	oversize := make([]byte, llapi.UploadMaxSizeSample+1)
	_, err := c.UploadFile(ctx, "101", "trailer.mp4", oversize, nil)
	var stop *StopRunError
	if err == nil || errors.As(err, &stop) {
		t.Fatalf("oversize upload returned wrong error type %T: %v", err, err)
	}

	// Empty upload size also returns normal error.
	_, err = c.UploadFile(ctx, "101", "empty.nfo", nil, nil)
	if err == nil || errors.As(err, &stop) {
		t.Fatalf("empty upload returned wrong error type %T: %v", err, err)
	}

	// StatObject captures SHA1 & parentID.
	ent, parentID, hash, err := c.StatObject(ctx, "201")
	if err != nil || ent.ID != "201" || parentID != "102" || hash != "sha1:aabbcc" || ent.Mtime != 1700000100 {
		t.Fatalf("StatObject(201) = (%+v, %q, %q, %v)", ent, parentID, hash, err)
	}

	// DeleteEmptyDir protects root, files, and non-empty directories.
	if err := c.DeleteEmptyDir(ctx, "0", nil, ""); !errors.As(err, &stop) {
		t.Fatalf("DeleteEmptyDir(0) = %v, want *StopRunError", err)
	}
	if err := c.DeleteEmptyDir(ctx, "201", nil, ""); !errors.Is(err, ErrNotDirectory) {
		t.Fatalf("DeleteEmptyDir(file) = %v, want ErrNotDirectory", err)
	}
	if err := c.DeleteEmptyDir(ctx, "102", nil, ""); !errors.Is(err, ErrDirNotEmpty) {
		t.Fatalf("DeleteEmptyDir(non-empty) = %v, want ErrDirNotEmpty", err)
	}
	if err := c.DeleteEmptyDir(ctx, "101", nil, ""); err != nil {
		t.Fatalf("DeleteEmptyDir(empty) failed: %v", err)
	}
	if err := c.DeleteFile(ctx, "102", nil, ""); !errors.Is(err, ErrIsDirectory) {
		t.Fatalf("DeleteFile(dir) = %v, want ErrIsDirectory", err)
	}
	if err := c.DeleteFile(ctx, "201", nil, ""); err != nil {
		t.Fatalf("DeleteFile(file) failed: %v", err)
	}
	if len(deleted) != 2 {
		t.Fatalf("expected 2 delete calls, got %d (%v)", len(deleted), deleted)
	}
}

func TestP115ListDirRejectsDirIDFallbackToRoot(t *testing.T) {
	c := mockP115(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/app/uploadinfo":
			return p115Reply(200, mock115Auth), nil
		case "/files":
			switch r.URL.Query().Get("cid") {
			case "0":
				return p115Reply(200, `{"state":true,"cid":"0","count":1,"data":[{"fid":"1","n":"root-file.mp4"}]}`), nil
			case "888":
				// 115 silently falls back to root cid=0 for deleted/non-existent directory!
				return p115Reply(200, `{"state":true,"cid":0,"count":1,"data":[{"fid":"1","n":"root-file.mp4"}]}`), nil
			case "999":
				// Mismatched directory returned.
				return p115Reply(200, `{"state":true,"cid":"123","count":1,"data":[{"fid":"2","n":"other.mp4"}]}`), nil
			}
		}
		return p115Reply(404, `{}`), nil
	})
	ctx := t.Context()

	// Root listing ("0") succeeds normally.
	rootEntries, err := c.ListDir(ctx, "0")
	if err != nil || len(rootEntries) != 1 || rootEntries[0].Name != "root-file.mp4" {
		t.Fatalf("ListDir(0) = (%+v, %v)", rootEntries, err)
	}

	// Deleted dir returning cid=0 MUST fail with not-found error and NEVER return root files.
	for _, cid := range []string{"888", "999"} {
		entries, err := c.ListDir(ctx, cid)
		var stop *StopRunError
		if err == nil || entries != nil {
			t.Fatalf("ListDir(%s) unexpectedly succeeded: entries=%+v err=%v", cid, entries, err)
		}
		if errors.As(err, &stop) {
			t.Fatalf("ListDir(%s) returned *StopRunError instead of not-found: %v", cid, err)
		}
		if !IsNotFoundError(err) {
			t.Fatalf("ListDir(%s) expected IsNotFoundError=true, got: %v", cid, err)
		}
	}
}

func TestP115GetDownloadSourceAndDownloadBytesUseCachesAndInvalidate(t *testing.T) {
	var cdnHits atomic.Int32
	var cdn403First atomic.Bool
	cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := cdnHits.Add(1)
		if cdn403First.Load() && n == 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte("file-payload-" + strconv.Itoa(int(n))))
	}))
	defer cdnSrv.Close()

	var fileGetCalls atomic.Int32
	var dlSpecCalls atomic.Int32

	c := mockP115(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == strings.TrimPrefix(cdnSrv.URL, "http://") {
			return http.DefaultClient.Do(r)
		}
		switch r.URL.Path {
		case "/app/uploadinfo":
			return p115Reply(200, mock115Auth), nil
		}
		return p115Reply(404, `{}`), nil
	})
	c.fileGetFn = func(_ context.Context, fileID string) (elevengo.File, error) {
		fileGetCalls.Add(1)
		return elevengo.File{
			FileId:        fileID,
			Name:          "movie.mp4",
			PickCode:      "pc-" + fileID,
			MediaDuration: 1842.5,
		}, nil
	}
	c.downloadSpecFn = func(_ context.Context, pickCode string) (lltypes.DownloadResult, error) {
		n := dlSpecCalls.Add(1)
		exp := time.Now().Add(45 * time.Minute).Unix()
		return lltypes.DownloadResult{
			"201": {
				FileName: "movie.mp4",
				FileSize: "4096",
				PickCode: pickCode,
				Url:      lltypes.DownloadUrl{Url: cdnSrv.URL + "/v" + strconv.Itoa(int(n)) + "?t=" + strconv.FormatInt(exp, 10)},
			},
		}, nil
	}

	ctx := t.Context()

	// 1. GetDownloadSource caches pickCode, MediaDuration, and directURL.
	src1, err := c.GetDownloadSource(ctx, "201", DownloadOptions{})
	if err != nil {
		t.Fatalf("GetDownloadSource(1) err = %v", err)
	}
	if src1.Duration != 1842.5 || !strings.Contains(src1.URL, "/v1?") {
		t.Fatalf("unexpected src1: %+v", src1)
	}
	src2, err := c.GetDownloadSource(ctx, "201", DownloadOptions{})
	if err != nil {
		t.Fatalf("GetDownloadSource(2) err = %v", err)
	}
	if src2.Duration != 1842.5 || src2.URL != src1.URL {
		t.Fatalf("expected cached src2 matching src1, got %+v", src2)
	}
	if fileGetCalls.Load() != 1 || dlSpecCalls.Load() != 1 {
		t.Fatalf("expected 1 FileGet and 1 DownloadSpec, got fileGet=%d dlSpec=%d", fileGetCalls.Load(), dlSpecCalls.Load())
	}

	// 2. DownloadBytes reuses cached directURL; when cached CDN returns 403, it invalidates and retries once WITHOUT locking API!
	cdn403First.Store(true)
	data, err := c.DownloadBytes(ctx, "201", 1024, DownloadOptions{})
	if err != nil {
		t.Fatalf("DownloadBytes after cached CDN 403 failed: %v", err)
	}
	if string(data) != "file-payload-2" {
		t.Fatalf("DownloadBytes = %q, want file-payload-2", string(data))
	}
	if dlSpecCalls.Load() != 2 || fileGetCalls.Load() != 1 {
		t.Fatalf("expected 1 re-resolve after 403 (dlSpec=2, fileGet=1), got dlSpec=%d fileGet=%d", dlSpecCalls.Load(), fileGetCalls.Load())
	}
	// Gate MUST NOT be paused after CDN 403.
	if err := c.http.gate.check(); err != nil {
		t.Fatalf("CDN 403 must not pause global 115 gate: %v", err)
	}

	// 3. Explicit InvalidateDirectURL evicts entry so next GetDownloadSource re-resolves.
	c.InvalidateDirectURL(DirectURLRequest{FileID: "201"})
	src3, err := c.GetDownloadSource(ctx, "201", DownloadOptions{})
	if err != nil || !strings.Contains(src3.URL, "/v3?") || dlSpecCalls.Load() != 3 {
		t.Fatalf("expected InvalidateDirectURL to force re-resolve: src3=%+v dlSpec=%d err=%v", src3, dlSpecCalls.Load(), err)
	}
}

func TestP115JitterHTMLWAFExpandedRiskKeywordsAndCDN403Isolation(t *testing.T) {
	// 1. Jitter disabled for small test intervals (<100ms) and enabled in [0, 500ms] for production intervals (>=100ms).
	fastGate := &p115Gate{slot: make(chan struct{}, 1), interval: 10 * time.Millisecond}
	for range 20 {
		if j := fastGate.nextJitter(); j != 0 {
			t.Fatalf("small interval jitter = %v, want 0", j)
		}
	}
	prodGate := newP115Gate()
	nonZero := false
	for range 30 {
		j := prodGate.nextJitter()
		if j < 0 || j > p115MaxJitter {
			t.Fatalf("prod jitter %v out of [0, %v]", j, p115MaxJitter)
		}
		if j > 0 {
			nonZero = true
		}
	}
	if !nonZero {
		t.Fatal("expected non-zero jitter samples for production interval")
	}

	// 2. HTTP 200 HTML/WAF challenge triggers 30m risk cooldown.
	cHTML := mockP115(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/app/uploadinfo" {
			return p115Reply(200, mock115Auth), nil
		}
		return p115Reply(200, `<html><body><h1>安全验证</h1></body></html>`), nil
	})
	start := time.Now()
	if _, err := cHTML.ListDir(t.Context(), "777"); err == nil {
		t.Fatal("expected error on HTML WAF page")
	}
	if cHTML.http.gate.pauseUntil.Before(start.Add(29 * time.Minute)) {
		t.Fatalf("HTML/WAF page must trigger 30m pause, got pauseUntil=%v", cHTML.http.gate.pauseUntil)
	}

	// 3. Expanded risk keywords trigger 30m risk cooldown.
	for _, kw := range []string{"安全验证", "系统繁忙", "访问频率", "操作太快", "账号异常", "访问异常", "操作异常", "环境异常", "ip异常", "频繁"} {
		t.Run("risk_"+kw, func(t *testing.T) {
			cRisk := mockP115(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/app/uploadinfo" {
					return p115Reply(200, mock115Auth), nil
				}
				return p115Reply(200, `{"state":false,"errno":50001,"error":"触发`+kw+`请稍后"}`), nil
			})
			t0 := time.Now()
			if _, err := cRisk.ListDir(t.Context(), "777"); err == nil {
				t.Fatalf("expected error for keyword %s", kw)
			}
			if cRisk.http.gate.pauseUntil.Before(t0.Add(29 * time.Minute)) {
				t.Fatalf("keyword %s did not trigger 30m pause: %v", kw, cRisk.http.gate.pauseUntil)
			}
		})
	}

	// 4. CDN 403 on OpenDownload MUST NOT lock the account API, whereas main API 403 MUST lock 30m!
	cCDN := mockP115(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/app/uploadinfo":
			return p115Reply(200, mock115Auth), nil
		case "/files":
			return p115Reply(200, `{"state":true,"cid":"777","count":0,"data":[]}`), nil
		}
		return p115Reply(200, `{"state":true}`), nil
	})
	cdn403Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer cdn403Srv.Close()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, cdn403Srv.URL+"/expired.mp4", nil)
	if _, err := cCDN.OpenDownload(cdn403Srv.Client(), req); err == nil {
		t.Fatal("expected error from CDN 403 OpenDownload")
	}
	if err := cCDN.http.gate.check(); err != nil {
		t.Fatalf("CDN 403 must not pause 115 gate: %v", err)
	}
	if _, err := cCDN.ListDir(t.Context(), "777"); err != nil {
		t.Fatalf("API ListDir after CDN 403 must still work: %v", err)
	}

	// Main API 403 (webapi.115.com) MUST trigger 30m pause.
	cAPI403 := mockP115(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/app/uploadinfo" {
			return p115Reply(200, mock115Auth), nil
		}
		return p115Reply(http.StatusForbidden, "forbidden"), nil
	})
	t0 := time.Now()
	if _, err := cAPI403.ListDir(t.Context(), "777"); err == nil {
		t.Fatal("expected error on main API 403")
	}
	if cAPI403.http.gate.pauseUntil.Before(t0.Add(29 * time.Minute)) {
		t.Fatalf("main API 403 must trigger 30m pause, got %v", cAPI403.http.gate.pauseUntil)
	}
}

func TestNewClientFactoryCachesUpToFourAndPreservesProdSession(t *testing.T) {
	factory := NewClientFactory()
	mkCfg := func(uid string) config.AppConfig {
		return config.AppConfig{
			Backend:    config.Backend115,
			Cookies115: "UID=" + uid + "_A1_1; CID=c" + uid + "; SEID=s" + uid,
		}
	}

	prodAny, err := factory(mkCfg("1001"))
	if err != nil {
		t.Fatal(err)
	}
	prod := prodAny.(*P115Client)
	prod.setCachedPickCode("file1", "pc1")
	_, _ = prod.directURLCache.Resolve(t.Context(), DirectURLCacheKey{
		Backend: "115", Scope: prod.StorageInstanceID(), Key: "pc1", UserAgent: "UA",
	}, func(context.Context) (*DirectURLResult, error) {
		return &DirectURLResult{URL: "https://cdn.115.com/keep"}, nil
	})

	// Test 3 temporary cookies (total 4 in cache): prod must stay cached & share gate.
	for _, uid := range []string{"2001", "2002", "2003"} {
		tmpAny, err := factory(mkCfg(uid))
		if err != nil {
			t.Fatal(err)
		}
		tmp := tmpAny.(*P115Client)
		if tmp == prod || tmp.http.gate != prod.http.gate {
			t.Fatalf("temp client %s must be separate instance sharing gate", uid)
		}
	}

	// Touch prod again: exact same instance with pickCodeCache & DirectURLCache intact!
	prodAgain, err := factory(mkCfg("1001"))
	if err != nil || prodAgain != prod {
		t.Fatalf("prod client was unexpectedly evicted after temp cookie tests")
	}
	if pc, ok := prod.getCachedPickCode("file1"); !ok || pc != "pc1" {
		t.Fatalf("prod pickCodeCache was wiped: ok=%v pc=%q", ok, pc)
	}
	if stats := prod.DirectURLCacheStats(); stats.Size != 1 {
		t.Fatalf("prod DirectURLCache was wiped: %+v", stats)
	}

	// Adding 5th distinct cookie evicts LRU (2001), keeping prod (recently used) intact!
	c2001, _ := factory(mkCfg("2001")) // Wait: don't touch 2001 first; let's inspect via 5th cookie directly.
	_ = c2001
	// Re-touch prod, 2002, 2003 so 2001 is strictly LRU.
	_, _ = factory(mkCfg("1001"))
	_, _ = factory(mkCfg("2002"))
	_, _ = factory(mkCfg("2003"))
	c2004, err := factory(mkCfg("2004"))
	if err != nil {
		t.Fatal(err)
	}
	if c2004.(*P115Client).http.gate != prod.http.gate {
		t.Fatal("5th client must share gate")
	}
	// Prod must still be the exact same pointer, while 2001 was evicted (returns a brand new pointer).
	if p, _ := factory(mkCfg("1001")); p != prod {
		t.Fatal("recently used prod client was evicted")
	}
	if c2001New, _ := factory(mkCfg("2001")); c2001New == c2001 {
		t.Fatal("LRU client 2001 should have been evicted when exceeding capacity 4")
	}
}
