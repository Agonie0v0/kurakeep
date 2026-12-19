package storage

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/deadblue/elevengo"
	lltypes "github.com/deadblue/elevengo/lowlevel/types"
	"google.golang.org/grpc"
)

func TestDirectURLCacheHitMissUAAndTTL(t *testing.T) {
	now := time.Unix(1_750_000_000, 0)
	var mu sync.Mutex
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	cache := NewDirectURLCacheWithOptions(16, 30*time.Minute, 60*time.Second, 5*time.Minute)
	cache.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}

	ctx := t.Context()
	var upstreamCalls atomic.Int32

	// 1. 115 query t= timestamp expires 5 minutes early.
	tParam := now.Add(20 * time.Minute).Unix()
	key1 := DirectURLCacheKey{Backend: "115", Scope: "115:1001", Key: "pc1", UserAgent: " Infuse/1.0 "}
	res1, err := cache.Resolve(ctx, key1, func(context.Context) (*DirectURLResult, error) {
		upstreamCalls.Add(1)
		return &DirectURLResult{
			URL:      fmt.Sprintf("https://cdn.115.com/dl?t=%d", tParam),
			Headers:  map[string]string{"User-Agent": "Infuse/1.0"},
			PickCode: "pc1",
		}, nil
	})
	if err != nil {
		t.Fatalf("Resolve(1) error = %v", err)
	}
	if res1.Cached || upstreamCalls.Load() != 1 {
		t.Fatalf("expected cache miss on first call, got cached=%v calls=%d", res1.Cached, upstreamCalls.Load())
	}
	wantExp := now.Add(15 * time.Minute).Unix()
	if res1.ExpiresAt != wantExp {
		t.Fatalf("ExpiresAt = %d, want %d", res1.ExpiresAt, wantExp)
	}

	// Same UA after TrimSpace hits cache.
	key1Trimmed := DirectURLCacheKey{Backend: "115", Scope: "115:1001", Key: "pc1", UserAgent: "Infuse/1.0"}
	res1Hit, err := cache.Resolve(ctx, key1Trimmed, func(context.Context) (*DirectURLResult, error) {
		upstreamCalls.Add(1)
		return nil, errors.New("should not call loader on cache hit")
	})
	if err != nil || !res1Hit.Cached || upstreamCalls.Load() != 1 {
		t.Fatalf("expected cache hit for trimmed UA, got res=%+v err=%v calls=%d", res1Hit, err, upstreamCalls.Load())
	}

	// Different case or different player UA must not share cache.
	for _, ua := range []string{"infuse/1.0", "VLC/3.0"} {
		k := DirectURLCacheKey{Backend: "115", Scope: "115:1001", Key: "pc1", UserAgent: ua}
		resOther, err := cache.Resolve(ctx, k, func(context.Context) (*DirectURLResult, error) {
			n := upstreamCalls.Add(1)
			return &DirectURLResult{
				URL:     fmt.Sprintf("https://cdn.115.com/dl-%d", n),
				Headers: map[string]string{"User-Agent": ua},
			}, nil
		})
		if err != nil || resOther.Cached {
			t.Fatalf("UA %q unexpectedly hit another UA's cache: %+v err=%v", ua, resOther, err)
		}
	}
	if upstreamCalls.Load() != 3 {
		t.Fatalf("upstreamCalls = %d, want 3", upstreamCalls.Load())
	}

	// t= shorter than 5m + 60s clamps to minTTL (60s).
	shortT := now.Add(2 * time.Minute).Unix()
	shortRes, err := cache.Resolve(ctx, DirectURLCacheKey{Backend: "115", Scope: "115:1001", Key: "pc-short", UserAgent: "MPV"}, func(context.Context) (*DirectURLResult, error) {
		upstreamCalls.Add(1)
		return &DirectURLResult{URL: fmt.Sprintf("https://cdn.115.com/short?t=%d", shortT)}, nil
	})
	if err != nil {
		t.Fatalf("Resolve(short) err = %v", err)
	}
	if shortRes.ExpiresAt != now.Add(60*time.Second).Unix() {
		t.Fatalf("short ExpiresAt = %d, want %d", shortRes.ExpiresAt, now.Add(60*time.Second).Unix())
	}

	// Without t= and without explicit ExpiresAt, defaults to 30 minutes.
	defRes, err := cache.Resolve(ctx, DirectURLCacheKey{Backend: "cd2", Scope: "cd2:localhost:19798", Key: "/a.mp4"}, func(context.Context) (*DirectURLResult, error) {
		upstreamCalls.Add(1)
		return &DirectURLResult{URL: "http://localhost:19798/static/a.mp4"}, nil
	})
	if err != nil {
		t.Fatalf("Resolve(default) err = %v", err)
	}
	if defRes.ExpiresAt != now.Add(30*time.Minute).Unix() {
		t.Fatalf("default ExpiresAt = %d, want %d", defRes.ExpiresAt, now.Add(30*time.Minute).Unix())
	}

	// Advance 15m: pc1 (20m - 5m = 15m) expires; pc-short expired too.
	advance(15 * time.Minute)
	_, err = cache.Resolve(ctx, key1, func(context.Context) (*DirectURLResult, error) {
		upstreamCalls.Add(1)
		return &DirectURLResult{URL: "https://cdn.115.com/refreshed"}, nil
	})
	if err != nil {
		t.Fatalf("Resolve(refreshed) err = %v", err)
	}
	stats := cache.Stats()
	if stats.Hits != 1 || stats.Misses != 6 {
		t.Fatalf("Stats = %+v, want Hits=1 Misses=6", stats)
	}
}

func TestDirectURLCacheCapacityEviction(t *testing.T) {
	now := time.Unix(1_750_000_000, 0)
	cache := NewDirectURLCacheWithOptions(3, 30*time.Minute, 60*time.Second, 5*time.Minute)
	cache.now = func() time.Time { return now }

	ctx := t.Context()
	for i := 1; i <= 4; i++ {
		key := DirectURLCacheKey{Backend: "115", Scope: "s", Key: fmt.Sprintf("k%d", i), UserAgent: "UA"}
		_, err := cache.Resolve(ctx, key, func(context.Context) (*DirectURLResult, error) {
			return &DirectURLResult{URL: fmt.Sprintf("https://cdn.115.com/%d", i)}, nil
		})
		if err != nil {
			t.Fatalf("Resolve(k%d) err = %v", i, err)
		}
	}
	if stats := cache.Stats(); stats.Size != 3 {
		t.Fatalf("Size = %d, want 3", stats.Size)
	}

	// k1 should have been evicted; k2..k4 should remain cached.
	var k1Calls, k2Calls atomic.Int32
	_, _ = cache.Resolve(ctx, DirectURLCacheKey{Backend: "115", Scope: "s", Key: "k2", UserAgent: "UA"}, func(context.Context) (*DirectURLResult, error) {
		k2Calls.Add(1)
		return &DirectURLResult{URL: "https://cdn.115.com/2-new"}, nil
	})
	_, _ = cache.Resolve(ctx, DirectURLCacheKey{Backend: "115", Scope: "s", Key: "k1", UserAgent: "UA"}, func(context.Context) (*DirectURLResult, error) {
		k1Calls.Add(1)
		return &DirectURLResult{URL: "https://cdn.115.com/1-new"}, nil
	})
	if k2Calls.Load() != 0 || k1Calls.Load() != 1 {
		t.Fatalf("eviction mismatch: k2Calls=%d k1Calls=%d", k2Calls.Load(), k1Calls.Load())
	}
}

func TestDirectURLCacheSingleflightHeadersIsolationAndReset(t *testing.T) {
	cache := NewDirectURLCache()
	ctx := t.Context()

	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	const workers = 12
	results := make([]*DirectURLResult, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup

	key := DirectURLCacheKey{Backend: "115", Scope: "115:1001", Key: "pc-sf", UserAgent: "Infuse/1.0"}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			res, err := cache.Resolve(ctx, key, func(context.Context) (*DirectURLResult, error) {
				if calls.Add(1) == 1 {
					close(entered)
					<-release
				}
				return &DirectURLResult{
					URL:     "https://cdn.115.com/sf",
					Headers: map[string]string{"User-Agent": "Infuse/1.0", "Cookie": "UID=a"},
				}, nil
			})
			results[idx] = res
			errs[idx] = err
		}(i)
	}

	<-entered
	// Give waiters time to attach to inflight call.
	time.Sleep(25 * time.Millisecond)
	close(release)
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("singleflight calls = %d, want 1", calls.Load())
	}
	var freshCount, cachedCount int
	for i, res := range results {
		if errs[i] != nil || res == nil {
			t.Fatalf("worker %d failed: res=%+v err=%v", i, res, errs[i])
		}
		if res.Cached {
			cachedCount++
		} else {
			freshCount++
		}
		// Mutate returned map to ensure cloned Headers per caller.
		res.Headers["User-Agent"] = fmt.Sprintf("mutated-%d", i)
	}
	if freshCount != 1 || cachedCount != workers-1 {
		t.Fatalf("fresh=%d cached=%d, want 1 and %d", freshCount, cachedCount, workers-1)
	}

	// Cached entry must still hold the original User-Agent header.
	after, err := cache.Resolve(ctx, key, func(context.Context) (*DirectURLResult, error) {
		t.Fatal("unexpected loader call")
		return nil, nil
	})
	if err != nil || after.Headers["User-Agent"] != "Infuse/1.0" {
		t.Fatalf("mutated caller headers leaked into cache: %+v err=%v", after, err)
	}

	// Reset while an inflight call is running prevents stale result from populating cache.
	inFlightStarted := make(chan struct{})
	inFlightRelease := make(chan struct{})
	resetKey := DirectURLCacheKey{Backend: "115", Scope: "115:1001", Key: "pc-reset", UserAgent: "Infuse/1.0"}
	var wgReset sync.WaitGroup
	wgReset.Add(1)
	go func() {
		defer wgReset.Done()
		_, _ = cache.Resolve(ctx, resetKey, func(context.Context) (*DirectURLResult, error) {
			close(inFlightStarted)
			<-inFlightRelease
			return &DirectURLResult{URL: "https://cdn.115.com/stale"}, nil
		})
	}()
	<-inFlightStarted
	cache.Reset()
	close(inFlightRelease)
	wgReset.Wait()

	if stats := cache.Stats(); stats.Size != 0 || stats.Hits != 0 || stats.Misses != 0 {
		t.Fatalf("expected clean cache after Reset during inflight, got %+v", stats)
	}
}

func TestP115ListDirStatObjectPickCodeAndSha1(t *testing.T) {
	c := mockP115(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/app/uploadinfo":
			return p115Reply(200, mock115Auth), nil
		case "/files":
			return p115Reply(200, `{"state":true,"cid":"777","count":2,"data":[{"fid":"201","cid":"777","n":"movie.mp4","s":4096,"pc":"pc201","sha":"AABBCC1122","te":"1700000100"},{"fid":"","cid":"101","pid":"777","n":"sub","te":"1700000000"}]}`), nil
		case "/files/get_info":
			return p115Reply(200, `{"state":true,"data":[{"fid":"201","cid":"777","n":"movie.mp4","s":"4096","pc":"pc201","sha":"AABBCC1122","te":"1700000100"}]}`), nil
		}
		return p115Reply(404, `{}`), nil
	})
	ctx := t.Context()

	entries, err := c.ListDir(ctx, "777")
	if err != nil || len(entries) != 2 {
		t.Fatalf("ListDir = (%+v, %v)", entries, err)
	}
	if entries[0].ID != "201" || entries[0].PickCode != "pc201" || entries[0].Sha1 != "AABBCC1122" {
		t.Fatalf("ListDir[0] missing PickCode/Sha1: %+v", entries[0])
	}
	if !entries[1].IsDir || entries[1].PickCode != "" {
		t.Fatalf("ListDir[1] unexpected dir entry: %+v", entries[1])
	}

	ent, parentID, hash, err := c.StatObject(ctx, "201")
	if err != nil {
		t.Fatalf("StatObject err = %v", err)
	}
	if ent.PickCode != "pc201" || ent.Sha1 != "AABBCC1122" || parentID != "777" || hash != "sha1:aabbcc1122" {
		t.Fatalf("StatObject = (%+v, %q, %q)", ent, parentID, hash)
	}
}

func TestP115UserAgentPerRequestIsolation(t *testing.T) {
	var mu sync.Mutex
	seenUAs := make(map[string]string)

	c := mockP115(t, func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		seenUAs[r.URL.Path] = r.Header.Get("User-Agent")
		mu.Unlock()
		switch r.URL.Path {
		case "/app/uploadinfo":
			return p115Reply(200, mock115Auth), nil
		case "/files/get_info":
			return p115Reply(200, `{"state":true,"data":[{"fid":"201","cid":"777","n":"movie.mp4","s":"1024","pc":"pc201"}]}`), nil
		case "/files":
			return p115Reply(200, `{"state":true,"cid":"777","count":0,"data":[]}`), nil
		}
		return p115Reply(404, `{}`), nil
	})

	// Trigger a request with per-request UA override while ensureSession runs too.
	uaCtx := WithP115UserAgent(t.Context(), "Infuse-Direct/2.0")
	_, err := runP115WithContext(uaCtx, c, func() (elevengo.File, error) {
		var f elevengo.File
		err := c.agent.FileGet("201", &f)
		return f, err
	})
	if err != nil {
		t.Fatalf("runP115WithContext(uaCtx) err = %v", err)
	}

	// Follow-up standard request without UA override must restore SDK default UA.
	if _, err := c.ListDir(t.Context(), "777"); err != nil {
		t.Fatalf("ListDir err = %v", err)
	}

	defaultUA := c.agent.LowlevelClient().GetUserAgent()
	if defaultUA == "" || defaultUA == "Infuse-Direct/2.0" {
		t.Fatalf("unexpected SDK default UA: %q", defaultUA)
	}
	if seenUAs["/app/uploadinfo"] != defaultUA {
		t.Fatalf("ensureSession /app/uploadinfo UA = %q, want default %q", seenUAs["/app/uploadinfo"], defaultUA)
	}
	if seenUAs["/files/get_info"] != "Infuse-Direct/2.0" {
		t.Fatalf("/files/get_info UA = %q, want Infuse-Direct/2.0", seenUAs["/files/get_info"])
	}
	if seenUAs["/files"] != defaultUA {
		t.Fatalf("follow-up /files UA = %q, want default %q", seenUAs["/files"], defaultUA)
	}
}

func TestP115ResolveDirectURLPickCodeLookupCacheSingleflightAndSanitization(t *testing.T) {
	var fileGetHits atomic.Int32
	c := mockP115(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/app/uploadinfo":
			return p115Reply(200, mock115Auth), nil
		case "/files/get_info":
			fileGetHits.Add(1)
			return p115Reply(200, `{"state":true,"data":[{"fid":"201","cid":"777","n":"movie.mp4","s":"2048","pc":"pc201"}]}`), nil
		}
		return p115Reply(404, `{}`), nil
	})

	expFuture := time.Now().Add(45 * time.Minute).Unix()
	var dlCalls atomic.Int32
	var lastDownloadUA string
	var dlMu sync.Mutex
	c.downloadSpecFn = func(ctx context.Context, pickCode string) (lltypes.DownloadResult, error) {
		dlCalls.Add(1)
		dlMu.Lock()
		lastDownloadUA = p115UserAgentFromContext(ctx)
		dlMu.Unlock()
		return lltypes.DownloadResult{
			"201": {
				FileName: "movie.mp4",
				FileSize: "2048",
				PickCode: pickCode,
				Url:      lltypes.DownloadUrl{Url: fmt.Sprintf("https://cdn.115.com/file/movie.mp4?t=%d", expFuture)},
			},
		}, nil
	}

	ctx := t.Context()

	// 1. Missing PickCode triggers FileGet once and caches fileID->pickCode.
	res1, err := c.ResolveDirectURL(ctx, DirectURLRequest{
		FileID:    "201",
		UserAgent: "Infuse/1.0",
	})
	if err != nil {
		t.Fatalf("ResolveDirectURL(1) err = %v", err)
	}
	if res1.Cached || res1.PickCode != "pc201" || fileGetHits.Load() != 1 || dlCalls.Load() != 1 {
		t.Fatalf("unexpected res1=%+v fileGet=%d dlCalls=%d", res1, fileGetHits.Load(), dlCalls.Load())
	}
	if lastDownloadUA != "Infuse/1.0" {
		t.Fatalf("lastDownloadUA = %q, want Infuse/1.0", lastDownloadUA)
	}
	if res1.Headers["User-Agent"] != "Infuse/1.0" {
		t.Fatalf("Headers[User-Agent] = %q, want Infuse/1.0", res1.Headers["User-Agent"])
	}
	if !strings.Contains(res1.Headers["Cookie"], "UID=1001_A1_1") ||
		!strings.Contains(res1.Headers["Cookie"], "CID=c1") ||
		!strings.Contains(res1.Headers["Cookie"], "SEID=s1") {
		t.Fatalf("missing exported cookies in Headers: %q", res1.Headers["Cookie"])
	}

	// 2. Same request hits DirectURLCache.
	res2, err := c.ResolveDirectURL(ctx, DirectURLRequest{
		FileID:    "201",
		UserAgent: " Infuse/1.0 ",
	})
	if err != nil || !res2.Cached || fileGetHits.Load() != 1 || dlCalls.Load() != 1 {
		t.Fatalf("expected cache hit on res2, got res2=%+v err=%v fileGet=%d dlCalls=%d", res2, err, fileGetHits.Load(), dlCalls.Load())
	}

	// 3. Different UA misses DirectURLCache, but reuses fileID->pickCode cache (no second FileGet!).
	//    Empty UA falls back to SDK default UA.
	resEmptyUA, err := c.ResolveDirectURL(ctx, DirectURLRequest{FileID: "201"})
	if err != nil {
		t.Fatalf("ResolveDirectURL(empty UA) err = %v", err)
	}
	if resEmptyUA.Cached || fileGetHits.Load() != 1 || dlCalls.Load() != 2 {
		t.Fatalf("expected pickCode cache reuse and new download call: res=%+v fileGet=%d dlCalls=%d", resEmptyUA, fileGetHits.Load(), dlCalls.Load())
	}
	if lastDownloadUA != "" {
		t.Fatalf("expected empty context UA override when req.UserAgent is empty, got %q", lastDownloadUA)
	}
	if resEmptyUA.Headers["User-Agent"] != c.agent.LowlevelClient().GetUserAgent() {
		t.Fatalf("empty UA fallback = %q, want %q", resEmptyUA.Headers["User-Agent"], c.agent.LowlevelClient().GetUserAgent())
	}

	hits, misses, size := c.CacheStats()
	if hits != 1 || misses != 2 || size != 2 {
		t.Fatalf("CacheStats = (%d, %d, %d), want (1, 2, 2)", hits, misses, size)
	}

	// 4. ResetDirectURLCache clears both DirectURLCache and pickCodeCache.
	c.ResetDirectURLCache()
	if stats := c.DirectURLCacheStats(); stats.Hits != 0 || stats.Misses != 0 || stats.Size != 0 {
		t.Fatalf("expected zeroed stats after ResetDirectURLCache, got %+v", stats)
	}

	// 5. Singleflight deduplication on concurrent ResolveDirectURL calls.
	entered := make(chan struct{})
	release := make(chan struct{})
	dlCalls.Store(0)
	c.downloadSpecFn = func(ctx context.Context, pickCode string) (lltypes.DownloadResult, error) {
		if dlCalls.Add(1) == 1 {
			close(entered)
			<-release
		}
		return lltypes.DownloadResult{
			"202": {
				FileName: "sf.mp4",
				FileSize: "4096",
				PickCode: pickCode,
				Url:      lltypes.DownloadUrl{Url: fmt.Sprintf("https://cdn.115.com/file/sf.mp4?t=%d", expFuture)},
			},
		}, nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := c.ResolveDirectURL(ctx, DirectURLRequest{PickCode: "pc202", UserAgent: "VidHub/1.0"})
			if err != nil || r == nil || !strings.Contains(r.URL, "/sf.mp4") {
				t.Errorf("concurrent ResolveDirectURL failed: r=%+v err=%v", r, err)
			}
		}()
	}
	<-entered
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	if dlCalls.Load() != 1 {
		t.Fatalf("expected 1 singleflight downloadSpecFn call, got %d", dlCalls.Load())
	}

	// 6. Sensitive fields (signed URL, Cookie, SEID, UID) must never leak in error messages.
	c.ResetDirectURLCache()
	c.downloadSpecFn = func(ctx context.Context, pickCode string) (lltypes.DownloadResult, error) {
		return nil, &url.Error{
			Op:  "Get",
			URL: "https://cdn.115.com/signed_secret_path?t=123456&UID=1001_A1_1&SEID=s1",
			Err: errors.New("dial tcp failed UID=1001_A1_1 SEID=s1 CID=c1"),
		}
	}
	_, err = c.ResolveDirectURL(ctx, DirectURLRequest{PickCode: "pc-err", UserAgent: "Infuse/1.0"})
	if err == nil {
		t.Fatal("expected sanitized error")
	}
	errMsg := err.Error()
	for _, forbidden := range []string{"signed_secret_path", "https://", "1001_A1_1", "SEID=s1", "CID=c1"} {
		if strings.Contains(errMsg, forbidden) {
			t.Fatalf("error leaked sensitive value %q in %q", forbidden, errMsg)
		}
	}
}

func TestCd2ResolveDirectURLIgnoresMountPrefixAndCaches(t *testing.T) {
	mountRoot := t.TempDir()
	localVideo := filepath.Join(mountRoot, "library", "movie.mp4")
	if err := os.MkdirAll(filepath.Dir(localVideo), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localVideo, []byte("local-mount-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	var rpcCalls atomic.Int32
	srv := &mockCD2Server{
		expectedAuth: "cd2-tok",
		findFiles: map[string]cd2File{
			"/library/movie.mp4": {
				ID:           "f1",
				Name:         "movie.mp4",
				FullPathName: "/library/movie.mp4",
				IsDirectory:  false,
				Size:         17,
			},
		},
		downloadInfo: map[string]downloadUrlPathInfo{
			"/library/movie.mp4": {
				DownloadURLPath:   "/static/movie.mp4",
				UserAgent:         "CD2-UA/1.0",
				AdditionalHeaders: map[string]string{"X-Test": "ok"},
			},
		},
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	var blockOnce sync.Once
	var blockRPC atomic.Bool

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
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
				MethodName: "GetDownloadUrlPath",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					n := rpcCalls.Add(1)
					if blockRPC.Load() && n == 2 {
						blockOnce.Do(func() { close(entered) })
						<-release
					}
					return srv.getDownloadUrlPathHandler(ctx, dec)
				},
			},
		},
		Metadata: "clouddrive.proto",
	}
	grpcServer.RegisterService(&desc, srv)
	go func() { _ = grpcServer.Serve(lis) }()
	t.Cleanup(func() {
		grpcServer.Stop()
		_ = lis.Close()
	})

	client, err := NewCd2Client(lis.Addr().String(), "cd2-tok")
	if err != nil {
		t.Fatalf("NewCd2Client: %v", err)
	}
	defer client.Close()

	ctx := t.Context()

	// Sanity check: GetDownloadSource with LocalMountPrefix resolves local path.
	localSrc, err := client.GetDownloadSource(ctx, "/library/movie.mp4", DownloadOptions{LocalMountPrefix: mountRoot})
	if err != nil || localSrc.LocalPath == "" {
		t.Fatalf("expected GetDownloadSource to use local mount, got %+v err=%v", localSrc, err)
	}

	// ResolveDirectURL must ignore LocalMountPrefix and return HTTP direct URL.
	res1, err := client.ResolveDirectURL(ctx, DirectURLRequest{
		FileID:    "/ignored/id.mp4",
		FilePath:  `\library\movie.mp4`,
		UserAgent: "Infuse/1.0",
		Options: DownloadOptions{
			Cd2HttpBaseURL:   "https://cd2.example.com/",
			LocalMountPrefix: mountRoot,
		},
	})
	if err != nil {
		t.Fatalf("ResolveDirectURL err = %v", err)
	}
	if res1.Cached || res1.URL != "https://cd2.example.com/static/movie.mp4" {
		t.Fatalf("unexpected res1: %+v", res1)
	}
	if res1.Headers["Authorization"] != "Bearer cd2-tok" || res1.Headers["User-Agent"] != "CD2-UA/1.0" || res1.Headers["X-Test"] != "ok" {
		t.Fatalf("unexpected headers: %+v", res1.Headers)
	}
	if rpcCalls.Load() != 1 {
		t.Fatalf("rpcCalls = %d, want 1", rpcCalls.Load())
	}

	// Second call with FileID fallback (cleaned path) and trimmed UA hits cache.
	res2, err := client.ResolveDirectURL(ctx, DirectURLRequest{
		FileID:    "library/movie.mp4",
		UserAgent: " Infuse/1.0 ",
		Options: DownloadOptions{
			Cd2HttpBaseURL:   "https://cd2.example.com",
			LocalMountPrefix: mountRoot,
		},
	})
	if err != nil || !res2.Cached || rpcCalls.Load() != 1 {
		t.Fatalf("expected cache hit for normalized CD2 path, got res2=%+v err=%v rpcCalls=%d", res2, err, rpcCalls.Load())
	}

	// Different player UA MUST share the same CD2 cached direct URL (no extra RPC).
	res3, err := client.ResolveDirectURL(ctx, DirectURLRequest{
		FilePath:  "/library/movie.mp4",
		UserAgent: "VLC/3.0",
		Options:   DownloadOptions{Cd2HttpBaseURL: "https://cd2.example.com"},
	})
	if err != nil || !res3.Cached || rpcCalls.Load() != 1 {
		t.Fatalf("expected CD2 cache hit across different UAs, got res3=%+v err=%v rpcCalls=%d", res3, err, rpcCalls.Load())
	}

	// InvalidateDirectURL evicts the entry so concurrent mixed-UA callers trigger singleflight RPC #2.
	client.InvalidateDirectURL(DirectURLRequest{
		FilePath: "/library/movie.mp4",
		Options:  DownloadOptions{Cd2HttpBaseURL: "https://cd2.example.com"},
	})
	blockRPC.Store(true)
	var wg sync.WaitGroup
	uas := []string{"VLC/3.0", "Infuse/1.0", "MPV/0.38", "PotPlayer"}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		ua := uas[i%len(uas)]
		go func(playerUA string) {
			defer wg.Done()
			r, err := client.ResolveDirectURL(ctx, DirectURLRequest{
				FilePath:  "/library/movie.mp4",
				UserAgent: playerUA,
				Options:   DownloadOptions{Cd2HttpBaseURL: "https://cd2.example.com"},
			})
			if err != nil || r == nil || r.URL != "https://cd2.example.com/static/movie.mp4" {
				t.Errorf("concurrent CD2 ResolveDirectURL failed: %+v err=%v", r, err)
			}
		}(ua)
	}
	<-entered
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()

	if rpcCalls.Load() != 2 {
		t.Fatalf("rpcCalls after singleflight = %d, want 2", rpcCalls.Load())
	}

	hits, misses, size := client.CacheStats()
	if hits != 9 || misses != 2 || size != 1 {
		t.Fatalf("CD2 CacheStats = (%d, %d, %d), want (9, 2, 1)", hits, misses, size)
	}
	client.ResetDirectURLCache()
	if stats := client.DirectURLCacheStats(); stats.Hits != 0 || stats.Misses != 0 || stats.Size != 0 {
		t.Fatalf("expected reset CD2 stats, got %+v", stats)
	}
}

func TestDirectURLCacheShortAndExpiredTTLNotExtended(t *testing.T) {
	now := time.Unix(1_750_000_000, 0)
	cache := NewDirectURLCacheWithOptions(16, 30*time.Minute, 60*time.Second, 5*time.Minute)
	cache.now = func() time.Time { return now }
	ctx := t.Context()

	// 1. Remaining lifetime 30s (< minTTL 60s): MUST cap at exp - 5s (now + 25s), NEVER now + 60s.
	exp30s := now.Add(30 * time.Second).Unix()
	res30, err := cache.Resolve(ctx, DirectURLCacheKey{Backend: "115", Scope: "s", Key: "k30", UserAgent: "UA"}, func(context.Context) (*DirectURLResult, error) {
		return &DirectURLResult{URL: fmt.Sprintf("https://cdn.115.com/f?t=%d", exp30s)}, nil
	})
	if err != nil {
		t.Fatalf("Resolve(30s) err = %v", err)
	}
	wantExp30 := now.Add(25 * time.Second).Unix()
	if res30.ExpiresAt != wantExp30 {
		t.Fatalf("30s link ExpiresAt = %d, want %d (exp - 5s)", res30.ExpiresAt, wantExp30)
	}
	if stats := cache.Stats(); stats.Size != 1 {
		t.Fatalf("expected 30s link cached for 25s, size=%d", stats.Size)
	}

	// 2. Remaining lifetime 4s (exp - 5s <= now): MUST NOT be cached.
	var calls4s atomic.Int32
	exp4s := now.Add(4 * time.Second).Unix()
	key4s := DirectURLCacheKey{Backend: "115", Scope: "s", Key: "k4", UserAgent: "UA"}
	for range 2 {
		res4, err := cache.Resolve(ctx, key4s, func(context.Context) (*DirectURLResult, error) {
			calls4s.Add(1)
			return &DirectURLResult{URL: fmt.Sprintf("https://cdn.115.com/f?t=%d", exp4s)}, nil
		})
		if err != nil || res4.Cached {
			t.Fatalf("Resolve(4s) unexpected: res=%+v err=%v", res4, err)
		}
	}
	if calls4s.Load() != 2 {
		t.Fatalf("almost-expired link must not be cached: calls=%d, want 2", calls4s.Load())
	}

	// 3. Already expired link (t = now - 60s): MUST NOT be cached.
	var callsExpired atomic.Int32
	expPast := now.Add(-60 * time.Second).Unix()
	keyPast := DirectURLCacheKey{Backend: "115", Scope: "s", Key: "kpast", UserAgent: "UA"}
	for range 2 {
		resPast, err := cache.Resolve(ctx, keyPast, func(context.Context) (*DirectURLResult, error) {
			callsExpired.Add(1)
			return &DirectURLResult{URL: fmt.Sprintf("https://cdn.115.com/f?t=%d", expPast)}, nil
		})
		if err != nil || resPast.Cached {
			t.Fatalf("Resolve(past) unexpected: res=%+v err=%v", resPast, err)
		}
	}
	if callsExpired.Load() != 2 {
		t.Fatalf("expired link must not be cached: calls=%d, want 2", callsExpired.Load())
	}
}

func TestDirectURLCacheSingleflightSurvivesFirstCallerCancel(t *testing.T) {
	cache := NewDirectURLCache()
	key := DirectURLCacheKey{Backend: "115", Scope: "115:1001", Key: "pc-cancel", UserAgent: "Infuse/1.0"}

	started := make(chan struct{})
	release := make(chan struct{})
	var loaderCalls atomic.Int32
	var loaderCtxErr atomic.Value

	leaderCtx, cancelLeader := context.WithCancel(t.Context())
	leaderErrCh := make(chan error, 1)
	go func() {
		_, err := cache.Resolve(leaderCtx, key, func(loadCtx context.Context) (*DirectURLResult, error) {
			loaderCalls.Add(1)
			close(started)
			<-release
			if err := loadCtx.Err(); err != nil {
				loaderCtxErr.Store(err)
				return nil, err
			}
			return &DirectURLResult{URL: "https://cdn.115.com/survived"}, nil
		})
		leaderErrCh <- err
	}()

	<-started

	// Attach a second waiter with a live context.
	waiterResCh := make(chan *DirectURLResult, 1)
	waiterErrCh := make(chan error, 1)
	go func() {
		res, err := cache.Resolve(t.Context(), key, func(context.Context) (*DirectURLResult, error) {
			t.Error("waiter unexpectedly invoked loader")
			return nil, errors.New("unexpected")
		})
		waiterResCh <- res
		waiterErrCh <- err
	}()
	time.Sleep(20 * time.Millisecond)

	// Cancel leader's context: leader must return promptly, while loader & waiter succeed!
	cancelLeader()
	select {
	case err := <-leaderErrCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("leader error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("leader did not return promptly after cancellation")
	}

	close(release)
	select {
	case err := <-waiterErrCh:
		res := <-waiterResCh
		if err != nil || res == nil || res.URL != "https://cdn.115.com/survived" {
			t.Fatalf("waiter failed after leader cancel: res=%+v err=%v", res, err)
		}
	case <-time.After(time.Second):
		t.Fatal("waiter timed out")
	}
	if v := loaderCtxErr.Load(); v != nil {
		t.Fatalf("loader context was canceled by leader disconnect: %v", v)
	}
	if loaderCalls.Load() != 1 {
		t.Fatalf("loaderCalls = %d, want 1", loaderCalls.Load())
	}
	// Result should also be cached for subsequent requests.
	cachedRes, err := cache.Resolve(t.Context(), key, func(context.Context) (*DirectURLResult, error) {
		t.Fatal("expected cache hit after survived singleflight")
		return nil, nil
	})
	if err != nil || !cachedRes.Cached || cachedRes.URL != "https://cdn.115.com/survived" {
		t.Fatalf("unexpected cached result: %+v err=%v", cachedRes, err)
	}
}
