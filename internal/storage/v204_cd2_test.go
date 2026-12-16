package storage

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/grpc"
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
