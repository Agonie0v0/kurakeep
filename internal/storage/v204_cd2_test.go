package storage

import (
	"context"
	"math"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestV204CD2MoveWithResult(t *testing.T) {
	ctx := t.Context()

	cases := []struct {
		name        string
		resultPaths []string
		want        string
	}{
		{
			name:        "full_renamed_path",
			resultPaths: []string{"/library/jav/SSIS-001/SSIS-001 (1).mp4"},
			want:        "/library/jav/SSIS-001/SSIS-001 (1).mp4",
		},
		{
			name:        "relative_renamed_name",
			resultPaths: []string{"SSIS-001 (1).mp4"},
			want:        "/library/jav/SSIS-001/SSIS-001 (1).mp4",
		},
		{
			name:        "empty_result_paths",
			resultPaths: nil,
			want:        "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lis, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			srv := &mockCD2Server{expectedAuth: "tok"}
			grpcServer := grpc.NewServer(grpc.ForceServerCodec(wireCodec{}))
			desc := grpc.ServiceDesc{
				ServiceName: "clouddrive.CloudDriveFileSrv",
				HandlerType: (*any)(nil),
				Methods: []grpc.MethodDesc{
					{
						MethodName: "MoveFile",
						Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
							if err := srv.checkAuth(ctx); err != nil {
								return nil, err
							}
							var req moveFileRequest
							if err := dec(&req); err != nil {
								return nil, err
							}
							return &fileOperationResult{
								Success:         true,
								ResultFilePaths: tc.resultPaths,
							}, nil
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

			client, err := NewCd2Client(lis.Addr().String(), "tok")
			if err != nil {
				t.Fatalf("NewCd2Client: %v", err)
			}
			defer client.Close()

			got, err := client.MoveWithResult(ctx, "/inbox/jav/SSIS-001.mp4", "/library/jav/SSIS-001", nil)
			if err != nil {
				t.Fatalf("MoveWithResult err = %v", err)
			}
			if got != tc.want {
				t.Fatalf("MoveWithResult = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestV204CollectResourceExcludingWithParents(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	for _, rel := range []string{
		"bundle/a/SSIS-001.mp4",
		"bundle/b/subs/ABP-123.zh.srt",
		"bundle/b/ABP-123.mp4",
	} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	lc, err := NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	files, parents, err := CollectResourceExcludingWithParents(ctx, lc, Entry{ID: "/bundle", Name: "bundle", IsDir: true}, DefaultMaxCollectDepth, nil)
	if err != nil {
		t.Fatalf("CollectResourceExcludingWithParents err = %v", err)
	}
	if len(files) != 3 {
		t.Fatalf("len(files) = %d, want 3", len(files))
	}
	wantParents := map[string]string{
		"/bundle/a/SSIS-001.mp4":         "/bundle/a",
		"/bundle/b/ABP-123.mp4":          "/bundle/b",
		"/bundle/b/subs/ABP-123.zh.srt":  "/bundle/b/subs",
	}
	for id, wantP := range wantParents {
		if parents[id] != wantP {
			t.Fatalf("parents[%q] = %q, want %q", id, parents[id], wantP)
		}
	}
}

func TestCD2Mkdir_RetriesAfterForceRefreshOnStaleParentNotFound(t *testing.T) {
	ctx := t.Context()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := &mockCD2Server{expectedAuth: "tok"}
	var (
		mu              sync.Mutex
		createAttempts  int
		refreshedPaths  []string
		refreshForceVal []bool
	)
	grpcServer := grpc.NewServer(grpc.ForceServerCodec(wireCodec{}))
	desc := grpc.ServiceDesc{
		ServiceName: "clouddrive.CloudDriveFileSrv",
		HandlerType: (*any)(nil),
		Methods: []grpc.MethodDesc{
			{
				MethodName: "CreateFolder",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					if err := srv.checkAuth(ctx); err != nil {
						return nil, err
					}
					var req createFolderRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					mu.Lock()
					createAttempts++
					attempt := createAttempts
					mu.Unlock()
					if attempt == 1 {
						return nil, status.Errorf(codes.NotFound, `find by path: %q not found under "/115open/kurakeep/media/国产"`, req.ParentPath)
					}
					return &createFolderResult{
						FolderCreated: &cd2File{
							FullPathName: joinCD2Path(req.ParentPath, req.FolderName),
							Name:         req.FolderName,
							IsDirectory:  true,
						},
						Result: &fileOperationResult{Success: true},
					}, nil
				},
			},
		},
		Streams: []grpc.StreamDesc{
			{
				StreamName: "GetSubFiles",
				Handler: func(_ any, stream grpc.ServerStream) error {
					if err := srv.checkAuth(stream.Context()); err != nil {
						return err
					}
					var req listSubFileRequest
					if err := stream.RecvMsg(&req); err != nil {
						return err
					}
					mu.Lock()
					refreshedPaths = append(refreshedPaths, req.Path)
					refreshForceVal = append(refreshForceVal, req.ForceRefresh)
					mu.Unlock()
					return stream.SendMsg(&subFilesReply{
						SubFiles: []cd2File{
							{
								Name:         "91Tims原版福利",
								FullPathName: "/115open/kurakeep/media/国产/91Tims原版福利",
								IsDirectory:  true,
							},
						},
					})
				},
				ServerStreams: true,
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

	client, err := NewCd2Client(lis.Addr().String(), "tok")
	if err != nil {
		t.Fatalf("NewCd2Client: %v", err)
	}
	defer client.Close()

	got, err := client.Mkdir(ctx, "/115open/kurakeep/media/国产/91Tims原版福利", "288VIP", nil)
	if err != nil {
		t.Fatalf("Mkdir err = %v", err)
	}
	want := "/115open/kurakeep/media/国产/91Tims原版福利/288VIP"
	if got != want {
		t.Fatalf("Mkdir = %q, want %q", got, want)
	}
	mu.Lock()
	defer mu.Unlock()
	if createAttempts != 2 {
		t.Fatalf("createAttempts = %d, want 2", createAttempts)
	}
	if len(refreshedPaths) != 1 || refreshedPaths[0] != "/115open/kurakeep/media/国产" || !refreshForceVal[0] {
		t.Fatalf("unexpected refresh calls: paths=%v force=%v", refreshedPaths, refreshForceVal)
	}
}

type trackingEnsureDirClient struct {
	Client
	listed []string
}

func (c *trackingEnsureDirClient) ListDir(ctx context.Context, dirID string) ([]Entry, error) {
	c.listed = append(c.listed, dirID)
	return c.Client.ListDir(ctx, dirID)
}

func TestEnsureDir_SkipsListDirOnNewlyCreatedIntermediate(t *testing.T) {
	ctx := t.Context()
	for _, dryRun := range []bool{false, true} {
		name := "real"
		if dryRun {
			name = "dry_run"
		}
		t.Run(name, func(t *testing.T) {
			lc, err := NewLocalClient(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			tc := &trackingEnsureDirClient{Client: lc}
			pacer := NewPacer(0, 0, 100, dryRun, nil)
			got, err := EnsureDir(ctx, tc, "/", "国产/91Tims原版福利/288VIP", pacer)
			if err != nil {
				t.Fatalf("EnsureDir(%s) err = %v", name, err)
			}
			if got != "/国产/91Tims原版福利/288VIP" {
				t.Fatalf("EnsureDir(%s) = %q", name, got)
			}
			// Only the existing root "/" should be listed; once "国产" is newly created,
			// subsequent segments must not invoke ListDir on newly created folders.
			if len(tc.listed) != 1 || tc.listed[0] != "/" {
				t.Fatalf("expected ListDir only on [/], got %v", tc.listed)
			}
		})
	}
}

func TestCD2ResolveDirectURLExpiresIn(t *testing.T) {
	ctx := t.Context()
	baseNow := time.Now().Truncate(time.Second)
	unixExpiry := uint64(baseNow.Add(5400 * time.Second).Unix())

	var rpcCalls atomic.Int32
	srv := &mockCD2Server{
		expectedAuth: "cd2-tok",
		downloadInfo: map[string]downloadUrlPathInfo{
			"/library/rel.mp4": {
				DirectURL:       "https://cdn.example.com/direct/rel.mp4",
				DownloadURLPath: "/static/rel.mp4",
				ExpiresIn:       7200,
			},
			"/library/unix.mp4": {
				DirectURL:       "https://cdn.example.com/direct/unix.mp4",
				DownloadURLPath: "/static/unix.mp4",
				ExpiresIn:       unixExpiry,
			},
			"/library/zero.mp4": {
				DirectURL: "https://cdn.example.com/direct/zero.mp4",
				ExpiresIn: 0,
			},
			"/library/capped.mp4": {
				DirectURL: "https://cdn.example.com/direct/capped.mp4",
				ExpiresIn: 999_999_999,
			},
			"/library/invalid.mp4": {
				DirectURL: "https://cdn.example.com/direct/invalid.mp4",
				ExpiresIn: math.MaxUint64,
			},
		},
	}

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
				MethodName: "GetDownloadUrlPath",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					rpcCalls.Add(1)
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

	// Verify both primary and fallback DownloadSource carry ExpiresAt.
	beforePair := time.Now().Unix()
	primary, fallback, err := client.getDownloadSourcePair(ctx, "/library/rel.mp4", DownloadOptions{})
	afterPair := time.Now().Unix()
	if err != nil {
		t.Fatalf("getDownloadSourcePair err = %v", err)
	}
	if primary == nil || fallback == nil {
		t.Fatalf("expected both primary and fallback sources, got primary=%+v fallback=%+v", primary, fallback)
	}
	if primary.ExpiresAt < beforePair+7200 || primary.ExpiresAt > afterPair+7200 {
		t.Fatalf("primary.ExpiresAt = %d, want in [%d, %d]", primary.ExpiresAt, beforePair+7200, afterPair+7200)
	}
	if fallback.ExpiresAt != primary.ExpiresAt {
		t.Fatalf("fallback.ExpiresAt = %d, want %d", fallback.ExpiresAt, primary.ExpiresAt)
	}

	// 1. Relative ExpiresIn (7200s): after subtracting 5m margin, cached TTL remains > 1h (~6900s).
	beforeRel := time.Now()
	relRes, err := client.ResolveDirectURL(ctx, DirectURLRequest{FilePath: "/library/rel.mp4"})
	afterRel := time.Now()
	if err != nil {
		t.Fatalf("ResolveDirectURL(rel) err = %v", err)
	}
	if relRes.Cached {
		t.Fatalf("expected first relative call to miss cache")
	}
	wantRelMin := beforeRel.Add(7200*time.Second - directURLExpiryMargin - 2*time.Second).Unix()
	wantRelMax := afterRel.Add(7200*time.Second - directURLExpiryMargin + 2*time.Second).Unix()
	if relRes.ExpiresAt < wantRelMin || relRes.ExpiresAt > wantRelMax {
		t.Fatalf("relative ExpiresAt = %d, want in [%d, %d]", relRes.ExpiresAt, wantRelMin, wantRelMax)
	}
	if time.Until(time.Unix(relRes.ExpiresAt, 0)) <= time.Hour {
		t.Fatalf("relative cached TTL = %v, want > 1h", time.Until(time.Unix(relRes.ExpiresAt, 0)))
	}
	// Cached hit preserves ExpiresAt without issuing another RPC.
	callsBeforeHit := rpcCalls.Load()
	relHit, err := client.ResolveDirectURL(ctx, DirectURLRequest{FilePath: "/library/rel.mp4"})
	if err != nil || !relHit.Cached || relHit.ExpiresAt != relRes.ExpiresAt || rpcCalls.Load() != callsBeforeHit {
		t.Fatalf("expected cache hit preserving ExpiresAt, got res=%+v err=%v calls=%d/%d", relHit, err, rpcCalls.Load(), callsBeforeHit)
	}

	// 2. Unix timestamp ExpiresIn (now + 5400s): subtracts 5m safety margin accurately.
	unixRes, err := client.ResolveDirectURL(ctx, DirectURLRequest{FilePath: "/library/unix.mp4"})
	if err != nil {
		t.Fatalf("ResolveDirectURL(unix) err = %v", err)
	}
	wantUnixExp := int64(unixExpiry) - int64(directURLExpiryMargin/time.Second)
	if unixRes.ExpiresAt != wantUnixExp {
		t.Fatalf("unix ExpiresAt = %d, want %d", unixRes.ExpiresAt, wantUnixExp)
	}

	// 3. ExpiresIn == 0 falls back to default 30-minute TTL.
	beforeZero := time.Now()
	zeroRes, err := client.ResolveDirectURL(ctx, DirectURLRequest{FilePath: "/library/zero.mp4"})
	afterZero := time.Now()
	if err != nil {
		t.Fatalf("ResolveDirectURL(zero) err = %v", err)
	}
	wantZeroMin := beforeZero.Add(defaultDirectURLTTL - 2*time.Second).Unix()
	wantZeroMax := afterZero.Add(defaultDirectURLTTL + 2*time.Second).Unix()
	if zeroRes.ExpiresAt < wantZeroMin || zeroRes.ExpiresAt > wantZeroMax {
		t.Fatalf("zero ExpiresIn ExpiresAt = %d, want in [%d, %d]", zeroRes.ExpiresAt, wantZeroMin, wantZeroMax)
	}

	// 4. Abnormally large relative ExpiresIn (< 1e9) is capped at 24h before margin deduction.
	beforeCap := time.Now()
	capRes, err := client.ResolveDirectURL(ctx, DirectURLRequest{FilePath: "/library/capped.mp4"})
	afterCap := time.Now()
	if err != nil {
		t.Fatalf("ResolveDirectURL(capped) err = %v", err)
	}
	wantCapMin := beforeCap.Add(24*time.Hour - directURLExpiryMargin - 2*time.Second).Unix()
	wantCapMax := afterCap.Add(24*time.Hour - directURLExpiryMargin + 2*time.Second).Unix()
	if capRes.ExpiresAt < wantCapMin || capRes.ExpiresAt > wantCapMax {
		t.Fatalf("capped ExpiresAt = %d, want in [%d, %d]", capRes.ExpiresAt, wantCapMin, wantCapMax)
	}

	// 5. Out-of-range uint64 ExpiresIn safely falls back to default 30-minute TTL instead of overflowing.
	beforeInv := time.Now()
	invRes, err := client.ResolveDirectURL(ctx, DirectURLRequest{FilePath: "/library/invalid.mp4"})
	afterInv := time.Now()
	if err != nil {
		t.Fatalf("ResolveDirectURL(invalid) err = %v", err)
	}
	wantInvMin := beforeInv.Add(defaultDirectURLTTL - 2*time.Second).Unix()
	wantInvMax := afterInv.Add(defaultDirectURLTTL + 2*time.Second).Unix()
	if invRes.ExpiresAt < wantInvMin || invRes.ExpiresAt > wantInvMax {
		t.Fatalf("invalid uint64 ExpiresAt = %d, want in [%d, %d]", invRes.ExpiresAt, wantInvMin, wantInvMax)
	}
}
