package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deadblue/elevengo/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
)

type mockCD2Server struct {
	mu               sync.Mutex
	expectedAuth     string
	subFiles         map[string][][]cd2File // path -> streamed chunks
	listErrors       map[string]error
	findFiles        map[string]cd2File
	created          []createFolderRequest
	renamed          []renameFileRequest
	moved            []moveFileRequest
	deleted          []multiFileRequest
	failNext         string
	downloadInfo     map[string]downloadUrlPathInfo
	uploaded         map[string][]byte
	nextHandle       uint64
	openHandles      map[uint64]string
	openBuffers      map[uint64][]byte
	closedReqs       []closeFileRequest
	writeFailAtChunk int
	writeCalls       int
	writeShortBytes  bool
	closeFailMsg     string
	existingFiles    map[string][]byte // if present, CreateFile returns AlreadyExists until renamed/deleted
	moveResultPaths  []string
	moveErrMsg       string
	onMoveFile       func(req moveFileRequest) (*fileOperationResult, error)
}

func (m *mockCD2Server) checkAuth(ctx context.Context) error {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return status.Error(codes.Unauthenticated, "missing metadata")
	}
	auths := md.Get("authorization")
	if len(auths) == 0 || auths[0] != "Bearer "+m.expectedAuth {
		return status.Error(codes.Unauthenticated, "invalid bearer token")
	}
	return nil
}

func (m *mockCD2Server) getSubFilesHandler(srv any, stream grpc.ServerStream) error {
	if err := m.checkAuth(stream.Context()); err != nil {
		return err
	}
	var req listSubFileRequest
	if err := stream.RecvMsg(&req); err != nil {
		return err
	}

	m.mu.Lock()
	listErr := m.listErrors[req.Path]
	chunks := m.subFiles[req.Path]
	m.mu.Unlock()
	if listErr != nil {
		return listErr
	}

	for _, chunk := range chunks {
		if err := stream.SendMsg(&subFilesReply{SubFiles: chunk}); err != nil {
			return err
		}
	}
	return nil
}

func (m *mockCD2Server) findFileByPathHandler(ctx context.Context, dec func(any) error) (any, error) {
	if err := m.checkAuth(ctx); err != nil {
		return nil, err
	}
	var req findFileByPathRequest
	if err := dec(&req); err != nil {
		return nil, err
	}
	m.mu.Lock()
	f, ok := m.findFiles[req.Path]
	if !ok && m.existingFiles != nil {
		if data, exists := m.existingFiles[req.Path]; exists {
			f = cd2File{
				ID:           "existing-" + req.Path,
				Name:         filepath.Base(req.Path),
				FullPathName: req.Path,
				Size:         int64(len(data)),
				IsDirectory:  false,
			}
			ok = true
		}
	}
	m.mu.Unlock()
	if !ok {
		return nil, status.Error(codes.NotFound, "file not found: "+req.Path)
	}
	return &f, nil
}

func (m *mockCD2Server) createFolderHandler(ctx context.Context, dec func(any) error) (any, error) {
	if err := m.checkAuth(ctx); err != nil {
		return nil, err
	}
	var req createFolderRequest
	if err := dec(&req); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.created = append(m.created, req)
	fail := m.failNext
	m.failNext = ""
	m.mu.Unlock()

	if fail != "" {
		return &createFolderResult{
			Result: &fileOperationResult{Success: false, ErrorMessage: fail},
		}, nil
	}
	full := joinCD2Path(req.ParentPath, req.FolderName)
	return &createFolderResult{
		FolderCreated: &cd2File{
			ID:           "dir-" + req.FolderName,
			Name:         req.FolderName,
			FullPathName: full,
			IsDirectory:  true,
		},
		Result: &fileOperationResult{Success: true},
	}, nil
}

func (m *mockCD2Server) renameFileHandler(ctx context.Context, dec func(any) error) (any, error) {
	if err := m.checkAuth(ctx); err != nil {
		return nil, err
	}
	var req renameFileRequest
	if err := dec(&req); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.renamed = append(m.renamed, req)
	if m.existingFiles != nil {
		if oldData, ok := m.existingFiles[req.TheFilePath]; ok {
			delete(m.existingFiles, req.TheFilePath)
			newPath := joinCD2Path(filepath.ToSlash(filepath.Dir(req.TheFilePath)), req.NewName)
			m.existingFiles[newPath] = oldData
		}
	}
	m.mu.Unlock()
	return &fileOperationResult{Success: true, ResultFilePaths: []string{req.NewName}}, nil
}

func (m *mockCD2Server) moveFileHandler(ctx context.Context, dec func(any) error) (any, error) {
	if err := m.checkAuth(ctx); err != nil {
		return nil, err
	}
	var req moveFileRequest
	if err := dec(&req); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.moved = append(m.moved, req)
	onMove := m.onMoveFile
	resPaths := append([]string(nil), m.moveResultPaths...)
	errMsg := m.moveErrMsg
	m.mu.Unlock()
	if onMove != nil {
		return onMove(req)
	}
	if errMsg != "" {
		return &fileOperationResult{Success: false, ErrorMessage: errMsg}, nil
	}
	return &fileOperationResult{Success: true, ResultFilePaths: resPaths}, nil
}

func (m *mockCD2Server) deleteFilesHandler(ctx context.Context, dec func(any) error) (any, error) {
	if err := m.checkAuth(ctx); err != nil {
		return nil, err
	}
	var req multiFileRequest
	if err := dec(&req); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.deleted = append(m.deleted, req)
	if m.existingFiles != nil {
		for _, p := range req.Paths {
			delete(m.existingFiles, p)
		}
	}
	m.mu.Unlock()
	return &fileOperationResult{Success: true}, nil
}

func (m *mockCD2Server) getDownloadUrlPathHandler(ctx context.Context, dec func(any) error) (any, error) {
	if err := m.checkAuth(ctx); err != nil {
		return nil, err
	}
	var req getDownloadUrlPathRequest
	if err := dec(&req); err != nil {
		return nil, err
	}
	m.mu.Lock()
	info, ok := m.downloadInfo[req.Path]
	m.mu.Unlock()
	if !ok {
		return &downloadUrlPathInfo{DownloadURLPath: "/static/default.mp4", ExpiresIn: 3600}, nil
	}
	return &info, nil
}

func (m *mockCD2Server) createFileHandler(ctx context.Context, dec func(any) error) (any, error) {
	if err := m.checkAuth(ctx); err != nil {
		return nil, err
	}
	var req createFileRequest
	if err := dec(&req); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	fullPath := joinCD2Path(req.ParentPath, req.FileName)
	if m.existingFiles != nil {
		if _, exists := m.existingFiles[fullPath]; exists {
			return nil, status.Error(codes.AlreadyExists, "file already exists: "+fullPath)
		}
	}
	m.nextHandle++
	h := m.nextHandle
	if m.openHandles == nil {
		m.openHandles = make(map[uint64]string)
	}
	if m.openBuffers == nil {
		m.openBuffers = make(map[uint64][]byte)
	}
	m.openHandles[h] = fullPath
	return &createFileResult{FileHandle: h}, nil
}

func (m *mockCD2Server) writeToFileHandler(ctx context.Context, dec func(any) error) (any, error) {
	if err := m.checkAuth(ctx); err != nil {
		return nil, err
	}
	var req writeFileRequest
	if err := dec(&req); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writeCalls++
	if m.writeFailAtChunk > 0 && m.writeCalls == m.writeFailAtChunk {
		return nil, status.Error(codes.DeadlineExceeded, "chunk write timed out")
	}
	if m.writeShortBytes && len(req.Buffer) > 1 {
		return &writeFileResult{BytesWritten: uint64(len(req.Buffer) - 1)}, nil
	}
	fullPath := m.openHandles[req.FileHandle]
	buf := append(m.openBuffers[req.FileHandle], req.Buffer...)
	m.openBuffers[req.FileHandle] = buf
	if req.CloseFile && fullPath != "" {
		if req.UploadImmediately {
			if m.uploaded == nil {
				m.uploaded = make(map[string][]byte)
			}
			m.uploaded[fullPath] = buf
			if m.existingFiles != nil {
				m.existingFiles[fullPath] = buf
			}
		}
		delete(m.openHandles, req.FileHandle)
		delete(m.openBuffers, req.FileHandle)
	}
	return &writeFileResult{BytesWritten: uint64(len(req.Buffer))}, nil
}

func (m *mockCD2Server) closeFileHandler(ctx context.Context, dec func(any) error) (any, error) {
	if err := m.checkAuth(ctx); err != nil {
		return nil, err
	}
	var req closeFileRequest
	if err := dec(&req); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closedReqs = append(m.closedReqs, req)
	if m.closeFailMsg != "" {
		return &fileOperationResult{Success: false, ErrorMessage: m.closeFailMsg}, nil
	}
	fullPath := m.openHandles[req.FileHandle]
	if fullPath != "" {
		if req.UploadImmediately {
			if m.uploaded == nil {
				m.uploaded = make(map[string][]byte)
			}
			m.uploaded[fullPath] = m.openBuffers[req.FileHandle]
		}
		delete(m.openHandles, req.FileHandle)
		delete(m.openBuffers, req.FileHandle)
	}
	return &fileOperationResult{Success: true}, nil
}

func startMockCD2Server(t *testing.T, srv *mockCD2Server) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen error = %v", err)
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
				MethodName: "CreateFolder",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					return srv.createFolderHandler(ctx, dec)
				},
			},
			{
				MethodName: "RenameFile",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					return srv.renameFileHandler(ctx, dec)
				},
			},
			{
				MethodName: "MoveFile",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					return srv.moveFileHandler(ctx, dec)
				},
			},
			{
				MethodName: "DeleteFiles",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					return srv.deleteFilesHandler(ctx, dec)
				},
			},
			{
				MethodName: "GetDownloadUrlPath",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					return srv.getDownloadUrlPathHandler(ctx, dec)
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
		},
		Streams: []grpc.StreamDesc{
			{
				StreamName:    "GetSubFiles",
				ServerStreams: true,
				Handler:       srv.getSubFilesHandler,
			},
		},
		Metadata: "clouddrive.proto",
	}
	grpcServer.RegisterService(&desc, srv)

	go func() {
		_ = grpcServer.Serve(lis)
	}()
	t.Cleanup(func() {
		grpcServer.Stop()
		_ = lis.Close()
	})
	return lis.Addr().String()
}

func TestNormalizeCd2Address(t *testing.T) {
	cases := []struct {
		raw     string
		target  string
		wantTLS bool
	}{
		{"http://127.0.0.1:19798/", "127.0.0.1:19798", false},
		{"https://cd2.example.com/", "cd2.example.com:443", true},
		{"https://cd2.example.com:8443/sub", "cd2.example.com:8443", true},
		{"192.168.1.2:19798", "192.168.1.2:19798", false},
	}
	for _, tc := range cases {
		gotTarget, gotTLS := NormalizeCd2Address(tc.raw)
		if gotTarget != tc.target || gotTLS != tc.wantTLS {
			t.Fatalf("NormalizeCd2Address(%q) = (%q, %v), want (%q, %v)", tc.raw, gotTarget, gotTLS, tc.target, tc.wantTLS)
		}
	}
}

func TestWireCodecUnknownFieldsAndBinaryEncoding(t *testing.T) {
	if (wireCodec{}).Name() != "proto" {
		t.Fatalf("wireCodec.Name() = %q, want proto", (wireCodec{}).Name())
	}

	// Build a cd2File payload containing unknown fields across all major wire types.
	base := cd2File{
		ID:           "f-1",
		Name:         "SSIS-001.mp4",
		FullPathName: "/inbox/SSIS-001.mp4",
		Size:         1024 * 1024 * 500,
		WriteTime:    &cd2Timestamp{Seconds: 1730000000, Nanos: 123},
		IsDirectory:  false,
	}.marshalWire()

	// Inject unknown varint (field 5), fixed32 (field 8), fixed64 (field 9), bytes (field 15).
	raw := append([]byte{}, base...)
	raw = protowire.AppendTag(raw, 5, protowire.VarintType)
	raw = protowire.AppendVarint(raw, 42)
	raw = protowire.AppendTag(raw, 8, protowire.Fixed32Type)
	raw = protowire.AppendFixed32(raw, 0x12345678)
	raw = protowire.AppendTag(raw, 9, protowire.Fixed64Type)
	raw = protowire.AppendFixed64(raw, 0x123456789abcdef0)
	raw = protowire.AppendTag(raw, 15, protowire.BytesType)
	raw = protowire.AppendString(raw, "extra-metadata")

	var decoded cd2File
	if err := decoded.unmarshalWire(raw); err != nil {
		t.Fatalf("unmarshalWire with unknown fields error = %v", err)
	}
	if decoded.ID != "f-1" || decoded.Name != "SSIS-001.mp4" || decoded.FullPathName != "/inbox/SSIS-001.mp4" {
		t.Fatalf("decoded string fields mismatch: %+v", decoded)
	}
	if decoded.Size != 1024*1024*500 || decoded.WriteTime == nil || decoded.WriteTime.Seconds != 1730000000 {
		t.Fatalf("decoded numeric/timestamp fields mismatch: %+v", decoded)
	}

	// Verify MoveFileRequest encodes conflictPolicy=1 as varint field 3.
	moveBytes := moveFileRequest{
		TheFilePaths:   []string{"/a.mp4"},
		DestPath:       "/dest",
		ConflictPolicy: 1,
	}.marshalWire()
	var decodedMove moveFileRequest
	if err := decodedMove.unmarshalWire(moveBytes); err != nil {
		t.Fatalf("move unmarshal error = %v", err)
	}
	if decodedMove.ConflictPolicy != 1 || decodedMove.DestPath != "/dest" || len(decodedMove.TheFilePaths) != 1 {
		t.Fatalf("decodedMove mismatch: %+v", decodedMove)
	}
}

func TestCd2ClientGRPCStreamOpsAndDryRun(t *testing.T) {
	srv := &mockCD2Server{
		expectedAuth: "secret-cd2-token",
		subFiles: map[string][][]cd2File{
			"/": {
				{
					{ID: "d1", Name: "inbox", FullPathName: "/inbox", IsDirectory: true},
				},
			},
			"/inbox": {
				{
					{
						ID:           "f1",
						Name:         "movie.mp4",
						FullPathName: "/inbox/movie.mp4",
						Size:         2048,
						WriteTime:    &cd2Timestamp{Seconds: 1700000000},
					},
				},
				{
					{
						ID:           "f2",
						Name:         "junk.txt",
						FullPathName: "/inbox/junk.txt",
						Size:         128,
					},
				},
			},
		},
	}
	addr := startMockCD2Server(t, srv)

	// Invalid bearer token must fail with *StopRunError.
	badClient, err := NewCd2Client("http://"+addr+"/", "wrong-token")
	if err != nil {
		t.Fatalf("NewCd2Client(bad) error = %v", err)
	}
	defer badClient.Close()

	ctx := context.Background()
	err = badClient.TestConnection(ctx)
	var stopErr *StopRunError
	if !errors.As(err, &stopErr) {
		t.Fatalf("expected *StopRunError for bad token, got %T (%v)", err, err)
	}

	// Valid client.
	client, err := NewCd2Client("http://"+addr+"/", "secret-cd2-token")
	if err != nil {
		t.Fatalf("NewCd2Client error = %v", err)
	}
	defer client.Close()

	if client.BackendName() != "cd2" {
		t.Fatalf("BackendName() = %q, want cd2", client.BackendName())
	}
	if err := client.TestConnection(ctx); err != nil {
		t.Fatalf("TestConnection error = %v", err)
	}

	resolved, err := client.ResolveDir(ctx, "inbox/")
	if err != nil || resolved != "/inbox" {
		t.Fatalf("ResolveDir = (%q, %v), want (/inbox, nil)", resolved, err)
	}

	entries, err := client.ListDir(ctx, resolved)
	if err != nil {
		t.Fatalf("ListDir(/inbox) error = %v", err)
	}
	if len(entries) != 2 || entries[0].Name != "movie.mp4" || entries[0].Mtime != 1700000000 || entries[1].Name != "junk.txt" {
		t.Fatalf("ListDir entries mismatch: %+v", entries)
	}

	// DryRun operations must NOT call server RPCs.
	dryPacer := NewPacer(0, 0, 10, true, nil)
	dryDir, err := client.Mkdir(ctx, "/library", "Actor/Title", dryPacer)
	if err != nil || dryDir != "/library/Actor/Title" {
		t.Fatalf("dry Mkdir = (%q, %v)", dryDir, err)
	}
	if err := client.Rename(ctx, "/inbox/movie.mp4", "SSIS-001.mp4", dryPacer); err != nil {
		t.Fatalf("dry Rename error = %v", err)
	}
	if err := client.Move(ctx, "/inbox/movie.mp4", "/library", dryPacer); err != nil {
		t.Fatalf("dry Move error = %v", err)
	}
	if err := client.Delete(ctx, []string{"/inbox/junk.txt"}, dryPacer, "clean junk"); err != nil {
		t.Fatalf("dry Delete error = %v", err)
	}
	if dryPacer.Ops() != 4 {
		t.Fatalf("dryPacer.Ops() = %d, want 4", dryPacer.Ops())
	}
	srv.mu.Lock()
	if len(srv.created)+len(srv.renamed)+len(srv.moved)+len(srv.deleted) != 0 {
		t.Fatalf("dryRun triggered server RPC calls unexpectedly")
	}
	srv.mu.Unlock()

	// Real operations must encode and send exact RPC payloads.
	livePacer := NewPacer(0, 0, 10, false, nil)
	newDir, err := client.Mkdir(ctx, "/library", "Actor", livePacer)
	if err != nil || newDir != "/library/Actor" {
		t.Fatalf("live Mkdir = (%q, %v)", newDir, err)
	}
	if err := client.Rename(ctx, "/inbox/movie.mp4", "SSIS-001.mp4", livePacer); err != nil {
		t.Fatalf("live Rename error = %v", err)
	}
	if err := client.Move(ctx, "/inbox/SSIS-001.mp4", "/library/Actor", livePacer); err != nil {
		t.Fatalf("live Move error = %v", err)
	}
	if err := client.Delete(ctx, []string{"/inbox/junk.txt"}, livePacer, "删除垃圾"); err != nil {
		t.Fatalf("live Delete error = %v", err)
	}

	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.created) != 1 || srv.created[0].ParentPath != "/library" || srv.created[0].FolderName != "Actor" {
		t.Fatalf("created mismatch: %+v", srv.created)
	}
	if len(srv.renamed) != 1 || srv.renamed[0].TheFilePath != "/inbox/movie.mp4" || srv.renamed[0].NewName != "SSIS-001.mp4" {
		t.Fatalf("renamed mismatch: %+v", srv.renamed)
	}
	if len(srv.moved) != 1 || srv.moved[0].DestPath != "/library/Actor" || srv.moved[0].ConflictPolicy != 1 {
		t.Fatalf("moved mismatch: %+v", srv.moved)
	}
	if len(srv.deleted) != 1 || len(srv.deleted[0].Paths) != 1 || srv.deleted[0].Paths[0] != "/inbox/junk.txt" {
		t.Fatalf("deleted mismatch: %+v", srv.deleted)
	}
}

func TestPacerMaxOpsSleepAndCancel(t *testing.T) {
	var events []bool
	p := NewPacer(15*time.Millisecond, 25*time.Millisecond, 2, false, func(ops, maxOps int, what string, sleeping bool) {
		events = append(events, sleeping)
	})

	ctx := context.Background()
	start := time.Now()
	if err := p.Act(ctx, "op1"); err != nil {
		t.Fatalf("op1 error = %v", err)
	}
	if err := p.Act(ctx, "op2"); err != nil {
		t.Fatalf("op2 error = %v", err)
	}
	if elapsed := time.Since(start); elapsed < 25*time.Millisecond {
		t.Fatalf("expected pacer sleep >= 25ms, got %v", elapsed)
	}
	if len(events) != 2 || !events[0] || !events[1] {
		t.Fatalf("expected OnOp sleeping=true twice, got %v", events)
	}

	// Exceeding MaxOps must return *StopRunError.
	err := p.Act(ctx, "op3")
	var stopErr *StopRunError
	if !errors.As(err, &stopErr) {
		t.Fatalf("expected *StopRunError on MaxOps exceeded, got %T (%v)", err, err)
	}
	if p.Ops() != 2 {
		t.Fatalf("p.Ops() = %d, want 2", p.Ops())
	}

	// Canceling context during sleep must unblock quickly and return *StopRunError.
	slowPacer := NewPacer(2*time.Second, 2*time.Second, 5, false, nil)
	cancelCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	t0 := time.Now()
	err = slowPacer.Act(cancelCtx, "slow-op")
	if !errors.As(err, &stopErr) {
		t.Fatalf("expected *StopRunError on cancel, got %T (%v)", err, err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected wrapped DeadlineExceeded, got %v", err)
	}
	if time.Since(t0) > 500*time.Millisecond {
		t.Fatalf("pacer cancel took too long: %v", time.Since(t0))
	}
}

func TestCollectResourceDepthAndSingleFile(t *testing.T) {
	srv := &mockCD2Server{
		expectedAuth: "tok",
		subFiles: map[string][][]cd2File{
			"/root": {
				{
					{Name: "a.mp4", FullPathName: "/root/a.mp4", Size: 100},
					{Name: "sub1", FullPathName: "/root/sub1", IsDirectory: true},
				},
			},
			"/root/sub1": {
				{
					{Name: "b.srt", FullPathName: "/root/sub1/b.srt", Size: 20},
					{Name: "sub2", FullPathName: "/root/sub1/sub2", IsDirectory: true},
				},
			},
			"/root/sub1/sub2": {
				{
					{Name: "c.nfo", FullPathName: "/root/sub1/sub2/c.nfo", Size: 10},
				},
			},
		},
	}
	addr := startMockCD2Server(t, srv)
	client, err := NewCd2Client(addr, "tok")
	if err != nil {
		t.Fatalf("NewCd2Client error = %v", err)
	}
	defer client.Close()

	ctx := context.Background()

	// Single file shortcut
	single, err := CollectResource(ctx, client, Entry{ID: "/single.mp4", Name: "single.mp4", IsDir: false}, 0)
	if err != nil || len(single) != 1 || single[0].Name != "single.mp4" {
		t.Fatalf("CollectResource(single) = (%+v, %v)", single, err)
	}

	// Recursive within depth=2 (verify both CollectResource and CollectResourceExcludingWithMeta relDirs)
	files, parents, relDirs, err := CollectResourceExcludingWithMeta(ctx, client, Entry{ID: "/root", Name: "root", IsDir: true}, 2, nil)
	if err != nil || len(files) != 3 {
		t.Fatalf("CollectResourceExcludingWithMeta(depth=2) = (%d files, %v), want 3", len(files), err)
	}
	if len(parents) != 3 {
		t.Fatalf("parents count = %d, want 3", len(parents))
	}
	if relDirs["/root/a.mp4"] != "" {
		t.Fatalf("root file relDir = %q, want empty", relDirs["/root/a.mp4"])
	}
	if relDirs["/root/sub1/b.srt"] != "sub1" {
		t.Fatalf("sub1 file relDir = %q, want sub1", relDirs["/root/sub1/b.srt"])
	}
	if relDirs["/root/sub1/sub2/c.nfo"] != "sub1/sub2" {
		t.Fatalf("sub1/sub2 file relDir = %q, want sub1/sub2", relDirs["/root/sub1/sub2/c.nfo"])
	}

	// Exceeding maxDepth=1 must return a regular descriptive error (NOT *StopRunError) so one deep folder does not abort the whole run.
	_, err = CollectResource(ctx, client, Entry{ID: "/root", Name: "root", IsDir: true}, 1)
	if err == nil {
		t.Fatal("expected error on maxDepth exceeded, got nil")
	}
	var stopErr *StopRunError
	if errors.As(err, &stopErr) {
		t.Fatalf("expected non-StopRunError on maxDepth exceeded, got %T (%v)", err, err)
	}
	if !strings.Contains(err.Error(), "超过最大深度") {
		t.Fatalf("unexpected maxDepth error message: %v", err)
	}
}

func TestParse115CookieEdgeCases(t *testing.T) {
	valid, err := Parse115Cookie("other=1; uid=\"123456_A1_1700000000\"; cid=abc=123; seid=deadbeef; kid='k99'")
	if err != nil {
		t.Fatalf("Parse115Cookie(valid) error = %v", err)
	}
	if valid.UID != "123456_A1_1700000000" || valid.CID != "abc=123" || valid.SEID != "deadbeef" || valid.KID != "k99" {
		t.Fatalf("unexpected parsed credential: %+v", valid)
	}

	// Optional KID omitted, multiline format.
	noKID, err := Parse115Cookie("UID=999\nCID=c1\r\nSEID=s1;")
	if err != nil {
		t.Fatalf("Parse115Cookie(noKID) error = %v", err)
	}
	if noKID.KID != "" || noKID.UID != "999" {
		t.Fatalf("unexpected noKID credential: %+v", noKID)
	}

	invalidCases := []string{
		"",
		"   ",
		"UID=123; CID=456",            // missing SEID
		"CID=456; SEID=789",           // missing UID
		"UID=123; SEID=789",           // missing CID
		"UID=123__789; CID=1; SEID=2", // malformed UID that could panic elevengo
	}
	for _, raw := range invalidCases {
		if _, err := Parse115Cookie(raw); err == nil {
			t.Fatalf("Parse115Cookie(%q) succeeded, expected error", raw)
		}
	}
}

type mock115Transport struct {
	mu      sync.Mutex
	handler func(req *http.Request, body string) (int, string)
}

func (m *mock115Transport) Do(req *http.Request) (*http.Response, error) {
	var bodyStr string
	if req.Body != nil {
		b, _ := io.ReadAll(req.Body)
		bodyStr = string(b)
	}
	m.mu.Lock()
	fn := m.handler
	m.mu.Unlock()
	code, respBody := fn(req, bodyStr)
	return &http.Response{
		StatusCode: code,
		Body:       io.NopCloser(bytes.NewBufferString(respBody)),
		Header:     make(http.Header),
		Request:    req,
	}, nil
}

func TestP115ClientWithMockHTTP(t *testing.T) {
	var seenPaths []string
	transport := &mock115Transport{
		handler: func(req *http.Request, body string) (int, string) {
			seenPaths = append(seenPaths, req.URL.Path)
			switch req.URL.Path {
			case "/app/uploadinfo":
				return 200, `{"state":true,"errno":0,"user_id":1001,"userkey":"ukey"}`
			case "/":
				return 200, `{"state":true,"data":{"user_id":1001,"user_name":"tester","vip":1}}`
			case "/files/getid":
				return 200, `{"state":true,"id":"777"}`
			case "/files":
				return 200, `{"state":true,"aid":"1","cid":"777","count":2,"order":"user_ptime","is_asc":0,"data":[{"fid":"9001","cid":"777","n":"video.mp4","s":1024,"te":"1700000100"},{"fid":"","cid":"778","pid":"777","n":"Existing","s":0,"te":"1700000100"}]}`
			case "/files/add":
				if strings.Contains(body, "cname=Existing") {
					return 200, `{"state":false,"errno":20004,"error":"target already exists"}`
				}
				return 200, `{"state":true,"file_id":"888","file_name":"Created"}`
			case "/files/batch_rename":
				return 200, `{"state":true}`
			case "/files/move":
				return 200, `{"state":true}`
			case "/rb/delete":
				return 200, `{"state":true}`
			default:
				return 404, `{"state":false}`
			}
		},
	}

	client, err := NewP115Client(
		"UID=1001_A1_1700000000; CID=cid1; SEID=seid1",
		option.Agent().WithHttpClient(transport).WithVersion("27.0.5.7"),
	)
	if err != nil {
		t.Fatalf("NewP115Client error = %v", err)
	}
	client.http.gate.interval = 0
	if client.BackendName() != "115" {
		t.Fatalf("BackendName() = %q", client.BackendName())
	}

	ctx := context.Background()
	if err := client.TestConnection(ctx); err != nil {
		t.Fatalf("TestConnection error = %v", err)
	}

	if id, err := client.ResolveDir(ctx, "12345"); err != nil || id != "12345" {
		t.Fatalf("ResolveDir(digits) = (%q, %v)", id, err)
	}
	if id, err := client.ResolveDir(ctx, "/Inbox"); err != nil || id != "777" {
		t.Fatalf("ResolveDir(path) = (%q, %v)", id, err)
	}

	entries, err := client.ListDir(ctx, "777")
	if err != nil || len(entries) != 2 || entries[0].ID != "9001" || entries[0].Name != "video.mp4" || !entries[1].IsDir || entries[1].ID != "778" {
		t.Fatalf("ListDir = (%+v, %v)", entries, err)
	}

	pacer := NewPacer(0, 0, 10, false, nil)
	dirID, err := client.Mkdir(ctx, "777", "Created", pacer)
	if err != nil || dirID != "888" {
		t.Fatalf("Mkdir = (%q, %v)", dirID, err)
	}
	// Existing dir error (20004) should resolve via ListDir fallback.
	existingID, err := client.Mkdir(ctx, "777", "Existing", pacer)
	if err != nil || existingID != "778" {
		t.Fatalf("Mkdir(Existing) = (%q, %v), want (778, nil)", existingID, err)
	}
	if err := client.Rename(ctx, "9001", "renamed.mp4", pacer); err != nil {
		t.Fatalf("Rename error = %v", err)
	}
	if err := client.Move(ctx, "9001", "888", pacer); err != nil {
		t.Fatalf("Move error = %v", err)
	}
	if err := client.Delete(ctx, []string{"9002"}, pacer, "clean"); err != nil {
		t.Fatalf("Delete error = %v", err)
	}
}

func TestEnsureDirLiveAndDryRun(t *testing.T) {
	srv := &mockCD2Server{
		expectedAuth: "tok",
		subFiles: map[string][][]cd2File{
			"/jav": {
				{
					{Name: "ExistingActor", FullPathName: "/jav/ExistingActor", IsDirectory: true},
				},
			},
			"/jav/ExistingActor": {{}},
		},
	}
	addr := startMockCD2Server(t, srv)
	client, err := NewCd2Client(addr, "tok")
	if err != nil {
		t.Fatalf("NewCd2Client error = %v", err)
	}
	defer client.Close()

	ctx := context.Background()

	// DryRun skips missing directories without RPC Mkdir calls, yet resolves nested path.
	dryPacer := NewPacer(0, 0, 10, true, nil)
	dryTarget, err := EnsureDir(ctx, client, "/jav", "NewActor/SSIS-001 Title", dryPacer)
	if err != nil || dryTarget != "/jav/NewActor/SSIS-001 Title" {
		t.Fatalf("EnsureDir(dry) = (%q, %v)", dryTarget, err)
	}
	if dryPacer.Ops() != 2 {
		t.Fatalf("dryPacer.Ops() = %d, want 2", dryPacer.Ops())
	}

	// Live skips existing first segment (0 ops) and creates only missing second segment (1 op).
	livePacer := NewPacer(0, 0, 10, false, nil)
	liveTarget, err := EnsureDir(ctx, client, "/jav", "ExistingActor/SSIS-001 Title", livePacer)
	if err != nil || liveTarget != "/jav/ExistingActor/SSIS-001 Title" {
		t.Fatalf("EnsureDir(live) = (%q, %v)", liveTarget, err)
	}
	if livePacer.Ops() != 1 {
		t.Fatalf("livePacer.Ops() = %d, want 1", livePacer.Ops())
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.created) != 1 || srv.created[0].ParentPath != "/jav/ExistingActor" || srv.created[0].FolderName != "SSIS-001 Title" {
		t.Fatalf("unexpected created folders: %+v", srv.created)
	}
}

func TestCd2ClientDownloadSourceAndUploadFile(t *testing.T) {
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Custom") != "ok" {
			http.Error(w, "missing header", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte("bundled-image-bytes"))
	}))
	defer httpSrv.Close()

	srv := &mockCD2Server{
		expectedAuth: "tok",
		findFiles: map[string]cd2File{
			"/cn/test/cover.jpg": {
				ID:           "f-cover",
				Name:         "cover.jpg",
				FullPathName: "/cn/test/cover.jpg",
				IsDirectory:  false,
			},
		},
		downloadInfo: map[string]downloadUrlPathInfo{
			"/cn/test/cover.jpg": {
				DownloadURLPath:   "/files/cover.jpg",
				UserAgent:         "KuraKeepTest/1.0",
				AdditionalHeaders: map[string]string{"X-Custom": "ok"},
			},
		},
	}
	addr := startMockCD2Server(t, srv)
	client, err := NewCd2Client(addr, "tok")
	if err != nil {
		t.Fatalf("NewCd2Client error = %v", err)
	}
	defer client.Close()

	ctx := context.Background()
	opts := DownloadOptions{Cd2HttpBaseURL: httpSrv.URL}

	// Verify wire round-trip and HTTP fetch with custom headers.
	data, err := client.DownloadBytes(ctx, "/cn/test/cover.jpg", 1024, opts)
	if err != nil {
		t.Fatalf("DownloadBytes error = %v", err)
	}
	if string(data) != "bundled-image-bytes" {
		t.Fatalf("DownloadBytes got %q", string(data))
	}

	// Verify local mount prefix shortcut avoids gRPC/HTTP when mounted file exists.
	mountDir := t.TempDir()
	localImg := filepath.Join(mountDir, "cn", "test", "cover.jpg")
	if err := os.MkdirAll(filepath.Dir(localImg), 0o755); err != nil {
		t.Fatalf("mkdir local mount: %v", err)
	}
	if err := os.WriteFile(localImg, []byte("local-fuse-bytes"), 0o644); err != nil {
		t.Fatalf("write local file: %v", err)
	}
	localSrc, err := client.GetDownloadSource(ctx, "/cn/test/cover.jpg", DownloadOptions{LocalMountPrefix: mountDir})
	realLocalImg, _ := filepath.EvalSymlinks(localImg)
	if realLocalImg == "" {
		realLocalImg = localImg
	}
	if err != nil || localSrc.LocalPath != realLocalImg {
		t.Fatalf("expected LocalPath %q, got (%+v, %v)", realLocalImg, localSrc, err)
	}
	localData, err := client.DownloadBytes(ctx, "/cn/test/cover.jpg", 1024, DownloadOptions{LocalMountPrefix: mountDir})
	if err != nil || string(localData) != "local-fuse-bytes" {
		t.Fatalf("local DownloadBytes = (%q, %v)", string(localData), err)
	}

	// Verify multi-chunk UploadFile via CreateFile + WriteToFile.
	payload := bytes.Repeat([]byte("A"), cd2WriteChunkSize+123)
	pacer := NewPacer(0, 0, 10, false, nil)
	uploadedPath, err := client.UploadFile(ctx, "/cn/MovieTitle", "poster.jpg", payload, pacer)
	if err != nil {
		t.Fatalf("UploadFile error = %v", err)
	}
	if uploadedPath != "/cn/MovieTitle/poster.jpg" {
		t.Fatalf("UploadFile path = %q", uploadedPath)
	}
	srv.mu.Lock()
	gotUploaded := srv.uploaded["/cn/MovieTitle/poster.jpg"]
	srv.mu.Unlock()
	if !bytes.Equal(gotUploaded, payload) {
		t.Fatalf("uploaded payload length = %d, want %d", len(gotUploaded), len(payload))
	}
}

func TestNotFoundErrorSemanticsCD2AndP115(t *testing.T) {
	srv := &mockCD2Server{
		expectedAuth: "tok",
		listErrors: map[string]error{
			"/missing":   status.Error(codes.NotFound, "directory does not exist"),
			"/ratelimit": status.Error(codes.ResourceExhausted, "too many requests"),
		},
	}
	addr := startMockCD2Server(t, srv)
	cd2Client, err := NewCd2Client(addr, "tok")
	if err != nil {
		t.Fatalf("NewCd2Client: %v", err)
	}
	defer cd2Client.Close()

	ctx := context.Background()
	_, err = cd2Client.ListDir(ctx, "/missing")
	if err == nil {
		t.Fatal("expected error for /missing")
	}
	var stopErr *StopRunError
	if errors.As(err, &stopErr) {
		t.Fatalf("expected regular not-found error on codes.NotFound, got *StopRunError: %v", err)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "not found") {
		t.Fatalf("expected 'not found' in error message, got %v", err)
	}

	_, err = cd2Client.ListDir(ctx, "/ratelimit")
	if !errors.As(err, &stopErr) {
		t.Fatalf("expected *StopRunError on ResourceExhausted, got %T (%v)", err, err)
	}

	// P115 NotFound vs auth failure.
	tr := &mock115Transport{
		handler: func(req *http.Request, _ string) (int, string) {
			switch req.URL.Path {
			case "/app/uploadinfo":
				return 200, `{"state":true,"errno":0,"user_id":1001,"userkey":"ukey"}`
			case "/files/getid":
				if strings.Contains(req.URL.RawQuery, "MissingPath") {
					return 200, `{"state":true,"id":0}`
				}
				return 200, `{"state":false,"errno":990001,"error":"user not login"}`
			case "/files":
				return 200, `{"state":false,"errno":20008,"error":"target does not exist"}`
			default:
				return 404, `{"state":false}`
			}
		},
	}
	p115, err := NewP115Client("UID=1001_A1_1; CID=c1; SEID=s1", option.Agent().WithHttpClient(tr).WithVersion("27.0.5.7"))
	if err != nil {
		t.Fatalf("NewP115Client: %v", err)
	}
	p115.http.gate.interval = 0

	_, err = p115.ResolveDir(ctx, "/MissingPath")
	if err == nil || errors.As(err, &stopErr) || !strings.Contains(strings.ToLower(err.Error()), "not found") {
		t.Fatalf("expected regular not-found error from P115 ResolveDir, got %T (%v)", err, err)
	}
	_, err = p115.ListDir(ctx, "99999")
	if err == nil || errors.As(err, &stopErr) || !strings.Contains(strings.ToLower(err.Error()), "not found") {
		t.Fatalf("expected regular not-found error from P115 ListDir, got %T (%v)", err, err)
	}
	_, err = p115.ResolveDir(ctx, "/AuthFail")
	if !errors.As(err, &stopErr) {
		t.Fatalf("expected *StopRunError on P115 auth failure, got %T (%v)", err, err)
	}
}

func TestCD2UploadAbortAlreadyExistsAndMountSecurity(t *testing.T) {
	// 1. Negative phrases must NEVER match isCD2AlreadyExists.
	for _, neg := range []string{
		"parent directory not exists",
		"file does not exist",
		"path doesn't exist",
		"no such file or directory",
		"not found",
		"父目录不存在",
	} {
		if isCD2AlreadyExists(neg) {
			t.Fatalf("isCD2AlreadyExists(%q) = true, want false", neg)
		}
	}
	for _, pos := range []string{
		"folder already exists",
		"file exists",
		"target exists",
		"目录已存在",
	} {
		if !isCD2AlreadyExists(pos) {
			t.Fatalf("isCD2AlreadyExists(%q) = false, want true", pos)
		}
	}

	srv := &mockCD2Server{
		expectedAuth: "tok",
		findFiles: map[string]cd2File{
			"/lib/ExistingDir":  {Name: "ExistingDir", FullPathName: "/lib/ExistingDir", IsDirectory: true},
			"/lib/ExistingFile": {Name: "ExistingFile", FullPathName: "/lib/ExistingFile", IsDirectory: false},
			"/mnt/dir_entry":    {Name: "dir_entry", FullPathName: "/mnt/dir_entry", IsDirectory: true},
			"/mnt/real.mp4":     {Name: "real.mp4", FullPathName: "/mnt/real.mp4", IsDirectory: false},
		},
	}
	addr := startMockCD2Server(t, srv)
	client, err := NewCd2Client(addr, "tok")
	if err != nil {
		t.Fatalf("NewCd2Client: %v", err)
	}
	defer client.Close()
	ctx := context.Background()
	pacer := NewPacer(0, 0, 50, false, nil)

	// 2. Mkdir with "parent directory not exists" must NOT succeed silently.
	srv.mu.Lock()
	srv.failNext = "parent directory not exists"
	srv.mu.Unlock()
	if _, err := client.Mkdir(ctx, "/missing", "Child", pacer); err == nil {
		t.Fatal("expected Mkdir to fail when parent directory not exists")
	}

	// 3. Mkdir AlreadyExists succeeds when FindFileInfo confirms IsDir, fails when path is a file.
	srv.mu.Lock()
	srv.failNext = "folder already exists"
	srv.mu.Unlock()
	if got, err := client.Mkdir(ctx, "/lib", "ExistingDir", pacer); err != nil || got != "/lib/ExistingDir" {
		t.Fatalf("Mkdir(ExistingDir) = (%q, %v), want (/lib/ExistingDir, nil)", got, err)
	}

	srv.mu.Lock()
	srv.failNext = "file already exists"
	srv.mu.Unlock()
	if _, err := client.Mkdir(ctx, "/lib", "ExistingFile", pacer); err == nil || !strings.Contains(err.Error(), "不是目录") {
		t.Fatalf("expected Mkdir(ExistingFile) to fail because existing target is a file, got %v", err)
	}

	// 4. Mid-upload chunk failure must abort with UploadImmediately=false and never commit corrupt data.
	big := bytes.Repeat([]byte("X"), cd2WriteChunkSize+200)
	srv.mu.Lock()
	srv.writeCalls = 0
	srv.writeFailAtChunk = 2
	srv.mu.Unlock()
	if _, err := client.UploadFile(ctx, "/lib", "partial.jpg", big, pacer); err == nil {
		t.Fatal("expected UploadFile error on chunk 2 timeout")
	}
	srv.mu.Lock()
	_, committed := srv.uploaded["/lib/partial.jpg"]
	closedReqs := append([]closeFileRequest(nil), srv.closedReqs...)
	srv.writeFailAtChunk = 0
	srv.writeShortBytes = true
	srv.mu.Unlock()
	if committed {
		t.Fatal("corrupt partial upload must NOT be committed to cloud storage")
	}
	if len(closedReqs) == 0 || closedReqs[len(closedReqs)-1].UploadImmediately {
		t.Fatalf("expected defer CloseFile with UploadImmediately=false, got %+v", closedReqs)
	}

	// Short BytesWritten must fail and abort cleanly.
	if _, err := client.UploadFile(ctx, "/lib", "short.jpg", []byte("abcdef"), pacer); err == nil || !strings.Contains(err.Error(), "字节数不完整") {
		t.Fatalf("expected short write error, got %v", err)
	}
	srv.mu.Lock()
	srv.writeShortBytes = false
	srv.closeFailMsg = "disk quota exceeded"
	srv.mu.Unlock()
	if _, err := client.UploadFile(ctx, "/lib", "empty.jpg", nil, pacer); err == nil || !strings.Contains(err.Error(), "disk quota exceeded") {
		t.Fatalf("expected empty UploadFile CloseFile failure, got %v", err)
	}
	srv.mu.Lock()
	srv.closeFailMsg = ""
	srv.mu.Unlock()

	// 5. GetDownloadSource LocalMountPrefix security checks.
	mountRoot := t.TempDir()
	outsideDir := t.TempDir()
	outsideSecret := filepath.Join(outsideDir, "kurakeep.db")
	_ = os.WriteFile(outsideSecret, []byte("sqlite-secret"), 0o600)

	// Local file exists under mountRoot, but NOT in CD2 -> must be rejected!
	untrackedLocal := filepath.Join(mountRoot, "data", "kurakeep.db")
	_ = os.MkdirAll(filepath.Dir(untrackedLocal), 0o755)
	_ = os.WriteFile(untrackedLocal, []byte("local-only-secret"), 0o600)
	if src, err := client.GetDownloadSource(ctx, "/data/kurakeep.db", DownloadOptions{LocalMountPrefix: mountRoot}); err == nil {
		t.Fatalf("expected local-only file missing from CD2 to be rejected, got %+v", src)
	}

	// Local file exists, but CD2 says it's a directory -> rejected!
	fakeFileForDir := filepath.Join(mountRoot, "mnt", "dir_entry")
	_ = os.MkdirAll(filepath.Dir(fakeFileForDir), 0o755)
	_ = os.WriteFile(fakeFileForDir, []byte("fake"), 0o644)
	if src, err := client.GetDownloadSource(ctx, "/mnt/dir_entry", DownloadOptions{LocalMountPrefix: mountRoot}); err == nil {
		t.Fatalf("expected CD2 directory entry to be rejected as file download, got %+v", src)
	}

	// Symlink pointing outside mountRoot -> rejected!
	symlinkPath := filepath.Join(mountRoot, "mnt", "real.mp4")
	if symErr := os.Symlink(outsideSecret, symlinkPath); symErr == nil {
		if src, err := client.GetDownloadSource(ctx, "/mnt/real.mp4", DownloadOptions{LocalMountPrefix: mountRoot}); err == nil {
			t.Fatalf("expected symlink escaping LocalMountPrefix to be rejected, got %+v", src)
		}
	}
}

func TestP115AutoResolveExplorerMoverAndContextCancellation(t *testing.T) {
	var (
		mu        sync.Mutex
		addBodies []string
		moveForms []url.Values
	)
	tr := &mock115Transport{
		handler: func(req *http.Request, body string) (int, string) {
			switch req.URL.Path {
			case "/app/uploadinfo":
				return 200, `{"state":true,"errno":0,"user_id":1001,"userkey":"ukey"}`
			case "/files/getid":
				if strings.Contains(req.URL.RawQuery, "SlowHang") {
					time.Sleep(2 * time.Second)
				}
				return 200, `{"state":true,"id":"777"}`
			case "/files/add":
				mu.Lock()
				addBodies = append(addBodies, body)
				mu.Unlock()
				return 200, `{"state":true,"file_id":"888","file_name":"Sub"}`
			case "/files/move":
				vals, _ := url.ParseQuery(body)
				mu.Lock()
				moveForms = append(moveForms, vals)
				mu.Unlock()
				return 200, `{"state":true}`
			default:
				return 404, `{"state":false}`
			}
		},
	}
	client, err := NewP115Client("UID=1001_A1_1; CID=c1; SEID=s1", option.Agent().WithHttpClient(tr).WithVersion("27.0.5.7"))
	if err != nil {
		t.Fatalf("NewP115Client: %v", err)
	}
	client.http.gate.interval = 0
	ctx := context.Background()
	pacer := NewPacer(0, 0, 20, false, nil)

	// Mkdir with non-numeric path resolves "/Library" -> "777" and "/" -> "0".
	if _, err := client.Mkdir(ctx, "/Library", "Sub", pacer); err != nil {
		t.Fatalf("Mkdir(/Library) error = %v", err)
	}
	if _, err := client.Mkdir(ctx, "/", "RootSub", pacer); err != nil {
		t.Fatalf("Mkdir(/) error = %v", err)
	}
	// Move with non-numeric path resolves "/Library" -> "777".
	if err := client.Move(ctx, "9001", "/Library", pacer); err != nil {
		t.Fatalf("Move(/Library) error = %v", err)
	}
	// ExplorerMover MoveFiles batch-moves after resolving destDirRef.
	var mover ExplorerMover = client
	if err := mover.MoveFiles(ctx, []string{"9001", "9002", "9001"}, "/Library", CD2ConflictRename, false); err != nil {
		t.Fatalf("MoveFiles error = %v", err)
	}

	mu.Lock()
	gotAdds := append([]string(nil), addBodies...)
	gotMoves := append([]url.Values(nil), moveForms...)
	mu.Unlock()
	if len(gotAdds) != 2 || !strings.Contains(gotAdds[0], "pid=777") || !strings.Contains(gotAdds[1], "pid=0") {
		t.Fatalf("expected Mkdir pid=777 and pid=0, got %v", gotAdds)
	}
	if len(gotMoves) != 2 || gotMoves[0].Get("pid") != "777" || gotMoves[1].Get("pid") != "777" || gotMoves[1].Get("fid[1]") != "9002" {
		t.Fatalf("unexpected Move/MoveFiles forms: %+v", gotMoves)
	}

	// Blocking elevengo call must return promptly when ctx times out.
	shortCtx, cancel := context.WithTimeout(context.Background(), 45*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	_, err = client.ResolveDir(shortCtx, "/SlowHang")
	var stopErr *StopRunError
	if !errors.As(err, &stopErr) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected *StopRunError wrapping DeadlineExceeded, got %T (%v)", err, err)
	}
	if elapsed := time.Since(t0); elapsed > 600*time.Millisecond {
		t.Fatalf("context cancellation took too long: %v", elapsed)
	}
}

func TestCd2SafeDeleteClientChecksEmptyAndRoots(t *testing.T) {
	srv := &mockCD2Server{
		expectedAuth: "tok",
		findFiles: map[string]cd2File{
			"/":                {Name: "", FullPathName: "/", IsDirectory: true, IsRoot: true},
			"/115":             {Name: "115", FullPathName: "/115", IsDirectory: true, IsCloudRoot: true},
			"/115/empty":       {Name: "empty", FullPathName: "/115/empty", IsDirectory: true},
			"/115/nonempty":    {Name: "nonempty", FullPathName: "/115/nonempty", IsDirectory: true},
			"/115/nonempty/a":  {Name: "a", FullPathName: "/115/nonempty/a", IsDirectory: false, Size: 42},
		},
		subFiles: map[string][][]cd2File{
			"/115/empty":    {},
			"/115/nonempty": {{{Name: "a", FullPathName: "/115/nonempty/a", IsDirectory: false, Size: 42}}},
		},
	}
	addr := startMockCD2Server(t, srv)
	client, err := NewCd2Client(addr, "tok")
	if err != nil {
		t.Fatalf("NewCd2Client: %v", err)
	}
	defer client.Close()

	var _ SafeDeleteClient = client
	ctx := t.Context()
	pacer := NewPacer(0, 0, 10, false, nil)
	var stop *StopRunError

	if err := client.DeleteEmptyDir(ctx, "/", pacer, ""); !errors.As(err, &stop) {
		t.Fatalf("DeleteEmptyDir(/) = %v, want *StopRunError", err)
	}
	if err := client.DeleteEmptyDir(ctx, "/115", pacer, ""); !errors.As(err, &stop) {
		t.Fatalf("DeleteEmptyDir(cloud root) = %v, want *StopRunError", err)
	}
	if err := client.DeleteEmptyDir(ctx, "/115/nonempty/a", pacer, ""); !errors.Is(err, ErrNotDirectory) {
		t.Fatalf("DeleteEmptyDir(file) = %v, want ErrNotDirectory", err)
	}
	if err := client.DeleteEmptyDir(ctx, "/115/nonempty", pacer, ""); !errors.Is(err, ErrDirNotEmpty) {
		t.Fatalf("DeleteEmptyDir(nonempty) = %v, want ErrDirNotEmpty", err)
	}
	if err := client.DeleteEmptyDir(ctx, "/115/empty", pacer, ""); err != nil {
		t.Fatalf("DeleteEmptyDir(empty) error = %v", err)
	}
	if err := client.DeleteFile(ctx, "/115/empty", pacer, ""); !errors.Is(err, ErrIsDirectory) {
		t.Fatalf("DeleteFile(dir) = %v, want ErrIsDirectory", err)
	}
	if err := client.DeleteFile(ctx, "/115/nonempty/a", pacer, ""); err != nil {
		t.Fatalf("DeleteFile(file) error = %v", err)
	}
	srv.mu.Lock()
	deleted := append([]multiFileRequest(nil), srv.deleted...)
	srv.mu.Unlock()
	if len(deleted) != 2 || deleted[0].Paths[0] != "/115/empty" || deleted[1].Paths[0] != "/115/nonempty/a" {
		t.Fatalf("unexpected deleted requests: %+v", deleted)
	}
}

func TestCD2UploadFileSafeBackupOverwriteAndRollback(t *testing.T) {
	origNow := replaceNow
	replaceNow = func() time.Time { return time.Unix(1700001234, 0) }
	t.Cleanup(func() { replaceNow = origNow })

	srv := &mockCD2Server{
		expectedAuth: "tok",
		existingFiles: map[string][]byte{
			"/lib/poster.jpg": []byte("original-poster-bytes"),
		},
	}
	addr := startMockCD2Server(t, srv)
	client, err := NewCd2Client(addr, "tok")
	if err != nil {
		t.Fatalf("NewCd2Client: %v", err)
	}
	defer client.Close()
	ctx := t.Context()

	// 1. Write fails mid-upload -> original file MUST be restored from backup, NEVER lost!
	srv.mu.Lock()
	srv.writeCalls = 0
	srv.writeFailAtChunk = 1
	srv.mu.Unlock()

	_, err = client.UploadFile(ctx, "/lib", "poster.jpg", []byte("corrupt-new-bytes"), nil)
	if err == nil {
		t.Fatal("expected UploadFile error on write failure")
	}
	srv.mu.Lock()
	restored := append([]byte(nil), srv.existingFiles["/lib/poster.jpg"]...)
	renamed := append([]renameFileRequest(nil), srv.renamed...)
	srv.writeFailAtChunk = 0
	srv.mu.Unlock()

	if string(restored) != "original-poster-bytes" {
		t.Fatalf("original file was lost or corrupted on failed overwrite: got %q", string(restored))
	}
	if len(renamed) != 2 || renamed[0].TheFilePath != "/lib/poster.jpg" || !strings.HasPrefix(renamed[0].NewName, BackupPrefix) || renamed[1].NewName != "poster.jpg" {
		t.Fatalf("expected backup rename + restore rename, got %+v", renamed)
	}

	// 2. Successful overwrite -> backup renamed, new bytes written, backup deleted AFTER write!
	srv.mu.Lock()
	srv.renamed = nil
	srv.deleted = nil
	srv.mu.Unlock()

	gotPath, err := client.UploadFile(ctx, "/lib", "poster.jpg", []byte("brand-new-poster"), nil)
	if err != nil || gotPath != "/lib/poster.jpg" {
		t.Fatalf("UploadFile(overwrite) = (%q, %v)", gotPath, err)
	}
	srv.mu.Lock()
	finalBytes := append([]byte(nil), srv.existingFiles["/lib/poster.jpg"]...)
	deleted := append([]multiFileRequest(nil), srv.deleted...)
	renamedOK := append([]renameFileRequest(nil), srv.renamed...)
	srv.mu.Unlock()

	if string(finalBytes) != "brand-new-poster" {
		t.Fatalf("final file content = %q, want brand-new-poster", string(finalBytes))
	}
	if len(renamedOK) != 1 || !strings.HasPrefix(renamedOK[0].NewName, BackupPrefix) {
		t.Fatalf("expected 1 backup rename, got %+v", renamedOK)
	}
	if len(deleted) != 1 || len(deleted[0].Paths) != 1 || !strings.Contains(deleted[0].Paths[0], BackupPrefix) {
		t.Fatalf("expected only backup deleted after write success, got %+v", deleted)
	}
}

func TestCloudFUSEDetectionAndComputeFileSHA256Skip(t *testing.T) {
	mounts := strings.Join([]string{
		`/dev/sda1 / ext4 rw,relatime 0 0`,
		`CloudDrive /mnt/clouddrive fuse.clouddrive rw,nosuid,nodev 0 0`,
		`115remote: /mnt/rclone\040drive fuse.rclone rw,nosuid 0 0`,
		`cd2fs /mnt/cd2 fuse.cd2 rw 0 0`,
		`/dev/sdb1 /mnt/clouddrive/local_disk ext4 rw 0 0`,
	}, "\n")

	cases := []struct {
		path string
		want bool
	}{
		{"/data/local/video.mp4", false},
		{"/mnt/clouddrive", true},
		{"/mnt/clouddrive/115/Movie/a.mp4", true},
		{"/mnt/rclone drive/video.mp4", true},
		{"/mnt/cd2/115/a.mkv", true},
		{"/mnt/clouddrive/local_disk/a.mp4", false}, // more-specific ext4 mount wins
		{"/mnt/clouddrive2/a.mp4", false},           // prefix boundary respected
	}
	for _, tc := range cases {
		if got := parseProcMountsIsCloudFUSE(mounts, tc.path); got != tc.want {
			t.Errorf("parseProcMountsIsCloudFUSE(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}

	// Verify ComputeFileSHA256 returns ErrContentHashUnsupported when procMountsReader reports a FUSE mount
	// (using a POSIX OSPathResolver stub so this runs identically on both Windows and Linux).
	origReader := procMountsReader
	procMountsReader = func() ([]byte, error) {
		return []byte(mounts), nil
	}
	t.Cleanup(func() { procMountsReader = origReader })

	fuseStub := &stubFUSEClient{rootPath: "/mnt/clouddrive", filePath: "/mnt/clouddrive/115/movie.mp4"}
	if !IsCloudFUSEClient(fuseStub) {
		t.Fatal("expected IsCloudFUSEClient(fuseStub) == true")
	}
	if _, err := ComputeFileSHA256(t.Context(), fuseStub, "/115/movie.mp4"); !errors.Is(err, ErrContentHashUnsupported) {
		t.Fatalf("ComputeFileSHA256 on FUSE mount = %v, want ErrContentHashUnsupported", err)
	}
}

type stubFUSEClient struct {
	Client
	rootPath string
	filePath string
}

func (s *stubFUSEClient) BackendName() string { return "local" }
func (s *stubFUSEClient) ResolveOSPath(idOrPath string) (string, bool) {
	if idOrPath == "/" {
		return s.rootPath, true
	}
	return s.filePath, true
}

func TestP115BatchRenameAndBatchMove(t *testing.T) {
	var (
		mu          sync.Mutex
		renameForms []url.Values
		moveForms   []url.Values
		getIDCalls  int
	)
	tr := &mock115Transport{
		handler: func(req *http.Request, body string) (int, string) {
			switch req.URL.Path {
			case "/app/uploadinfo":
				return 200, `{"state":true,"errno":0,"user_id":1001,"userkey":"ukey"}`
			case "/files/getid":
				mu.Lock()
				getIDCalls++
				mu.Unlock()
				return 200, `{"state":true,"id":"777"}`
			case "/files/batch_rename":
				vals, _ := url.ParseQuery(body)
				mu.Lock()
				renameForms = append(renameForms, vals)
				mu.Unlock()
				return 200, `{"state":true}`
			case "/files/move":
				vals, _ := url.ParseQuery(body)
				mu.Lock()
				moveForms = append(moveForms, vals)
				mu.Unlock()
				return 200, `{"state":true}`
			default:
				return 404, `{"state":false}`
			}
		},
	}

	client, err := NewP115Client("UID=1001_A1_1; CID=c1; SEID=s1", option.Agent().WithHttpClient(tr).WithVersion("27.0.5.7"))
	if err != nil {
		t.Fatalf("NewP115Client: %v", err)
	}
	client.http.gate.interval = 0
	ctx := t.Context()

	// Empty BatchRename -> 0 ops, 0 requests.
	pacer := NewPacer(0, 0, 20, false, nil)
	if err := client.BatchRename(ctx, nil, pacer); err != nil {
		t.Fatalf("BatchRename(nil) error = %v", err)
	}
	if pacer.Ops() != 0 {
		t.Fatalf("pacer.Ops() = %d, want 0", pacer.Ops())
	}

	// 55 renames -> chunked into 2 calls (50 + 5), spending 2 Pacer ops.
	renames := make(map[string]string, 55)
	for i := 1; i <= 55; i++ {
		renames[fmt.Sprintf("f%03d", i)] = fmt.Sprintf("%02d.mp4", i)
	}
	if err := client.BatchRename(ctx, renames, pacer); err != nil {
		t.Fatalf("BatchRename(55) error = %v", err)
	}
	if pacer.Ops() != 2 {
		t.Fatalf("BatchRename(55) ops = %d, want 2", pacer.Ops())
	}
	mu.Lock()
	gotRenames := len(renameForms)
	mu.Unlock()
	if gotRenames != 2 {
		t.Fatalf("BatchRename HTTP calls = %d, want 2", gotRenames)
	}

	// Invalid empty target name must return *StopRunError.
	var stopErr *StopRunError
	if err := client.BatchRename(ctx, map[string]string{"f1": "   "}, pacer); !errors.As(err, &stopErr) {
		t.Fatalf("BatchRename(empty name) = %v, want *StopRunError", err)
	}

	// DryRun BatchRename spends Pacer ops without HTTP calls.
	dryPacer := NewPacer(0, 0, 10, true, nil)
	if err := client.BatchRename(ctx, map[string]string{"f1": "01.mp4", "f2": "02.mp4"}, dryPacer); err != nil {
		t.Fatalf("BatchRename(dry) error = %v", err)
	}
	if dryPacer.Ops() != 1 {
		t.Fatalf("BatchRename(dry) ops = %d, want 1", dryPacer.Ops())
	}
	mu.Lock()
	if len(renameForms) != 2 {
		mu.Unlock()
		t.Fatalf("DryRun BatchRename triggered unexpected HTTP call")
	}
	mu.Unlock()

	// 105 IDs (plus 1 duplicate) -> 105 unique IDs chunked into 2 BatchMove calls (100 + 5), resolving dest once.
	moveIDs := make([]string, 0, 106)
	for i := 1; i <= 105; i++ {
		moveIDs = append(moveIDs, fmt.Sprintf("9%04d", i))
	}
	moveIDs = append(moveIDs, "90001") // duplicate
	dstMap, err := client.BatchMove(ctx, moveIDs, "/Library/CN", pacer)
	if err != nil {
		t.Fatalf("BatchMove(105) error = %v", err)
	}
	if pacer.Ops() != 4 { // 2 from BatchRename + 2 from BatchMove
		t.Fatalf("total ops after BatchMove(105) = %d, want 4", pacer.Ops())
	}
	if len(dstMap) != 105 || dstMap["90001"] != "90001" || dstMap["90105"] != "90105" {
		t.Fatalf("unexpected BatchMove dstMap len=%d sample=%q", len(dstMap), dstMap["90105"])
	}
	mu.Lock()
	gotMoves := len(moveForms)
	gotGetID := getIDCalls
	mu.Unlock()
	if gotMoves != 2 || gotGetID != 1 {
		t.Fatalf("BatchMove HTTP calls=%d (want 2), getIDCalls=%d (want 1)", gotMoves, gotGetID)
	}

	// DryRun BatchMove spends 1 op, returns id->id, 0 network calls.
	dryMap, err := client.BatchMove(ctx, []string{"90001", "90002"}, "/Library/CN", dryPacer)
	if err != nil || len(dryMap) != 2 || dryMap["90001"] != "90001" || dryMap["90002"] != "90002" {
		t.Fatalf("BatchMove(dry) = (%+v, %v)", dryMap, err)
	}
	mu.Lock()
	if len(moveForms) != 2 {
		mu.Unlock()
		t.Fatalf("DryRun BatchMove triggered unexpected HTTP call")
	}
	mu.Unlock()
}

func TestCd2BatchMoveAndResultFilePaths(t *testing.T) {
	srv := &mockCD2Server{
		expectedAuth:    "tok",
		moveResultPaths: []string{"/lib/cn/Work/01 (1).mp4", "02.mp4"},
	}
	addr := startMockCD2Server(t, srv)
	client, err := NewCd2Client(addr, "tok")
	if err != nil {
		t.Fatalf("NewCd2Client: %v", err)
	}
	defer client.Close()

	ctx := t.Context()
	pacer := NewPacer(0, 0, 10, false, nil)
	dstMap, err := client.BatchMove(ctx, []string{"/inbox/01.mp4", "/inbox/02.mp4"}, "/lib/cn/Work", pacer)
	if err != nil {
		t.Fatalf("Cd2Client.BatchMove error = %v", err)
	}
	if pacer.Ops() != 1 {
		t.Fatalf("BatchMove ops = %d, want 1", pacer.Ops())
	}
	if dstMap["/inbox/01.mp4"] != "/lib/cn/Work/01 (1).mp4" || dstMap["/inbox/02.mp4"] != "/lib/cn/Work/02.mp4" {
		t.Fatalf("unexpected BatchMove dstMap: %+v", dstMap)
	}
	srv.mu.Lock()
	if len(srv.moved) != 1 || len(srv.moved[0].TheFilePaths) != 2 || srv.moved[0].DestPath != "/lib/cn/Work" || srv.moved[0].ConflictPolicy != cd2ConflictPolicyRename {
		srv.mu.Unlock()
		t.Fatalf("unexpected MoveFile RPC payload: %+v", srv.moved)
	}
	srv.moveResultPaths = nil
	srv.mu.Unlock()

	// Empty ResultFilePaths returns empty map without error.
	emptyMap, err := client.BatchMove(ctx, []string{"/inbox/03.mp4", "/inbox/04.mp4"}, "/lib/cn/Work", pacer)
	if err != nil || len(emptyMap) != 0 {
		t.Fatalf("BatchMove(empty results) = (%+v, %v)", emptyMap, err)
	}

	// DryRun spends 1 op and sends 0 RPCs.
	dryPacer := NewPacer(0, 0, 5, true, nil)
	if _, err := client.BatchMove(ctx, []string{"/inbox/05.mp4", "/inbox/06.mp4"}, "/lib/cn/Work", dryPacer); err != nil {
		t.Fatalf("BatchMove(dry) error = %v", err)
	}
	if dryPacer.Ops() != 1 {
		t.Fatalf("dryPacer.Ops() = %d, want 1", dryPacer.Ops())
	}
	srv.mu.Lock()
	if len(srv.moved) != 2 {
		srv.mu.Unlock()
		t.Fatalf("DryRun BatchMove sent unexpected RPC")
	}
	srv.moveErrMsg = "destination not found"
	srv.mu.Unlock()

	// NotFound error message wraps as regular not-found error (not *StopRunError).
	_, err = client.BatchMove(ctx, []string{"/inbox/05.mp4"}, "/missing", pacer)
	var stopErr *StopRunError
	if err == nil || errors.As(err, &stopErr) || !IsNotFoundError(err) {
		t.Fatalf("expected regular not-found error, got %T (%v)", err, err)
	}
}

func TestCd2BatchMoveMixedParentsSplitsBySourceParent(t *testing.T) {
	srv := &mockCD2Server{
		expectedAuth: "tok",
		onMoveFile: func(req moveFileRequest) (*fileOperationResult, error) {
			if len(req.TheFilePaths) >= 2 {
				firstParent := path.Dir(req.TheFilePaths[0])
				for _, p := range req.TheFilePaths[1:] {
					if path.Dir(p) != firstParent {
						return nil, status.Errorf(codes.DataLoss, "move_entries error: %v are not in the same parent", req.TheFilePaths)
					}
				}
			}
			resPaths := make([]string, len(req.TheFilePaths))
			for i, p := range req.TheFilePaths {
				resPaths[i] = joinCD2Path(req.DestPath, path.Base(p))
			}
			return &fileOperationResult{Success: true, ResultFilePaths: resPaths}, nil
		},
	}
	addr := startMockCD2Server(t, srv)
	client, err := NewCd2Client(addr, "tok")
	if err != nil {
		t.Fatalf("NewCd2Client: %v", err)
	}
	defer client.Close()

	ctx := t.Context()

	// Mixed source parents: must split into 2 same-parent MoveFile RPCs in encounter order.
	mixedPacer := NewPacer(0, 0, 10, false, nil)
	dstMap, err := client.BatchMove(ctx, []string{"/inbox/sub/a.mp4", "/inbox/b.mp4", "/inbox/c.mp4"}, "/lib/cn/Work", mixedPacer)
	if err != nil {
		t.Fatalf("Cd2Client.BatchMove(mixed parents) error = %v", err)
	}
	if mixedPacer.Ops() != 2 {
		t.Fatalf("mixedPacer.Ops() = %d, want 2", mixedPacer.Ops())
	}
	if len(dstMap) != 3 ||
		dstMap["/inbox/sub/a.mp4"] != "/lib/cn/Work/a.mp4" ||
		dstMap["/inbox/b.mp4"] != "/lib/cn/Work/b.mp4" ||
		dstMap["/inbox/c.mp4"] != "/lib/cn/Work/c.mp4" {
		t.Fatalf("unexpected mixed BatchMove dstMap: %+v", dstMap)
	}

	srv.mu.Lock()
	mixedMoved := append([]moveFileRequest(nil), srv.moved...)
	srv.moved = nil
	srv.mu.Unlock()

	if len(mixedMoved) != 2 {
		t.Fatalf("expected 2 MoveFile RPCs for 2 source parents, got %d (%+v)", len(mixedMoved), mixedMoved)
	}
	for i, req := range mixedMoved {
		if req.DestPath != "/lib/cn/Work" || req.ConflictPolicy != cd2ConflictPolicyRename {
			t.Fatalf("RPC %d unexpected dest/policy: %+v", i, req)
		}
		if len(req.TheFilePaths) == 0 {
			t.Fatalf("RPC %d had empty TheFilePaths", i)
		}
		parent := path.Dir(req.TheFilePaths[0])
		for _, p := range req.TheFilePaths[1:] {
			if path.Dir(p) != parent {
				t.Fatalf("RPC %d mixed parents in single MoveFile: %+v", i, req.TheFilePaths)
			}
		}
	}
	if len(mixedMoved[0].TheFilePaths) != 1 || mixedMoved[0].TheFilePaths[0] != "/inbox/sub/a.mp4" {
		t.Fatalf("RPC 0 paths = %v, want [/inbox/sub/a.mp4]", mixedMoved[0].TheFilePaths)
	}
	if len(mixedMoved[1].TheFilePaths) != 2 || mixedMoved[1].TheFilePaths[0] != "/inbox/b.mp4" || mixedMoved[1].TheFilePaths[1] != "/inbox/c.mp4" {
		t.Fatalf("RPC 1 paths = %v, want [/inbox/b.mp4 /inbox/c.mp4]", mixedMoved[1].TheFilePaths)
	}

	// Same source parent: must still issue exactly 1 MoveFile RPC and spend 1 Pacer op.
	samePacer := NewPacer(0, 0, 10, false, nil)
	sameMap, err := client.BatchMove(ctx, []string{"/inbox/b.mp4", "/inbox/c.mp4"}, "/lib/cn/Work", samePacer)
	if err != nil {
		t.Fatalf("Cd2Client.BatchMove(same parent) error = %v", err)
	}
	if samePacer.Ops() != 1 {
		t.Fatalf("samePacer.Ops() = %d, want 1", samePacer.Ops())
	}
	if len(sameMap) != 2 || sameMap["/inbox/b.mp4"] != "/lib/cn/Work/b.mp4" || sameMap["/inbox/c.mp4"] != "/lib/cn/Work/c.mp4" {
		t.Fatalf("unexpected same-parent BatchMove dstMap: %+v", sameMap)
	}
	srv.mu.Lock()
	sameMoved := append([]moveFileRequest(nil), srv.moved...)
	srv.mu.Unlock()
	if len(sameMoved) != 1 || len(sameMoved[0].TheFilePaths) != 2 {
		t.Fatalf("expected 1 MoveFile RPC for same-parent batch, got %+v", sameMoved)
	}
}

func TestCd2ClientDownloadBytesDirectURLFallbackToProxy(t *testing.T) {
	var (
		mu          sync.Mutex
		directHits  int
		directAuth  string
		proxyHits   int
		proxyAuth   string
		proxyCustom string
		proxyUA     string
	)
	directSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		directHits++
		directAuth = r.Header.Get("Authorization")
		mu.Unlock()
		http.Error(w, "115 direct link expired", http.StatusForbidden)
	}))
	defer directSrv.Close()

	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		proxyHits++
		proxyAuth = r.Header.Get("Authorization")
		proxyCustom = r.Header.Get("X-Custom")
		proxyUA = r.Header.Get("User-Agent")
		mu.Unlock()
		if r.URL.Path != "/static/http/poster.jpg" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer secret-cd2-tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte("cd2-proxy-fallback-bytes"))
	}))
	defer proxySrv.Close()

	srv := &mockCD2Server{
		expectedAuth: "secret-cd2-tok",
		downloadInfo: map[string]downloadUrlPathInfo{
			"/115/Work/poster.jpg": {
				DirectURL:         directSrv.URL + "/expired-direct/poster.jpg",
				DownloadURLPath:   "/static/http/poster.jpg",
				UserAgent:         "KuraKeepTest/2.0",
				AdditionalHeaders: map[string]string{"X-Custom": "yes"},
			},
		},
	}
	addr := startMockCD2Server(t, srv)
	client, err := NewCd2Client(addr, "secret-cd2-tok")
	if err != nil {
		t.Fatalf("NewCd2Client: %v", err)
	}
	defer client.Close()

	ctx := t.Context()
	opts := DownloadOptions{Cd2HttpBaseURL: proxySrv.URL}

	// GetDownloadSource must preserve existing behavior: return DirectURL without leaking CD2 Authorization.
	src, err := client.GetDownloadSource(ctx, "/115/Work/poster.jpg", opts)
	if err != nil {
		t.Fatalf("GetDownloadSource error = %v", err)
	}
	if src.URL != directSrv.URL+"/expired-direct/poster.jpg" {
		t.Fatalf("GetDownloadSource URL = %q, want direct URL", src.URL)
	}
	if src.Headers["Authorization"] != "" {
		t.Fatalf("GetDownloadSource leaked Authorization header onto DirectURL: %q", src.Headers["Authorization"])
	}

	// DownloadBytes must try DirectURL first (403) and automatically fall back to CD2 HTTP proxy with Authorization.
	data, err := client.DownloadBytes(ctx, "/115/Work/poster.jpg", 1024, opts)
	if err != nil {
		t.Fatalf("DownloadBytes error = %v", err)
	}
	if string(data) != "cd2-proxy-fallback-bytes" {
		t.Fatalf("DownloadBytes = %q, want cd2-proxy-fallback-bytes", string(data))
	}

	mu.Lock()
	defer mu.Unlock()
	if directHits != 1 || proxyHits != 1 {
		t.Fatalf("hits mismatch: direct=%d proxy=%d, want 1 and 1", directHits, proxyHits)
	}
	if directAuth != "" {
		t.Fatalf("direct request should not include CD2 Authorization, got %q", directAuth)
	}
	if proxyAuth != "Bearer secret-cd2-tok" || proxyCustom != "yes" || proxyUA != "KuraKeepTest/2.0" {
		t.Fatalf("proxy headers mismatch: auth=%q custom=%q ua=%q", proxyAuth, proxyCustom, proxyUA)
	}
}
