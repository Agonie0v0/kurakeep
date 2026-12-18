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
	llapi "github.com/deadblue/elevengo/lowlevel/api"
	eerrors "github.com/deadblue/elevengo/lowlevel/errors"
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
			return p115Reply(200, `{"state":true,"count":2,"data":[{"fid":"1","n":"a"}]}`), nil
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
			return p115Reply(200, `{"state":true,"count":1,"data":[{"fid":"25","n":"test"}]}`), nil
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
			return p115Reply(200, `{"state":true,"count":2,"data":[{"fid":"1","n":"poster.jpg"},{"fid":"2","n":"notes.txt"}]}`), nil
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
			return p115Reply(200, `{"state":true,"count":0,"data":[]}`), nil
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
			return p115Reply(200, `{"state":true,"count":0,"data":[]}`), nil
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
	if _, err := c.OpenDownload(stream.Client(), req); err == nil || c.TestConnection(t.Context()) == nil {
		t.Fatal("download 429 must pause the SDK too")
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
				return p115Reply(200, `{"state":true,"count":0,"data":[]}`), nil
			case "102":
				return p115Reply(200, `{"state":true,"count":1,"data":[{"fid":"201","n":"movie.mp4","s":1024}]}`), nil
			}
			return p115Reply(200, `{"state":true,"count":0,"data":[]}`), nil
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
