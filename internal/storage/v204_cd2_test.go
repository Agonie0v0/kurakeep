package storage

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"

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
