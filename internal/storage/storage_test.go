package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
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
	mu           sync.Mutex
	expectedAuth string
	subFiles     map[string][][]cd2File // path -> streamed chunks
	created      []createFolderRequest
	renamed      []renameFileRequest
	moved        []moveFileRequest
	deleted      []multiFileRequest
	failNext     string
	downloadInfo map[string]downloadUrlPathInfo
	uploaded     map[string][]byte
	nextHandle   uint64
	openHandles  map[uint64]string
	openBuffers  map[uint64][]byte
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
	chunks := m.subFiles[req.Path]
	m.mu.Unlock()

	for _, chunk := range chunks {
		if err := stream.SendMsg(&subFilesReply{SubFiles: chunk}); err != nil {
			return err
		}
	}
	return nil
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
	m.mu.Unlock()
	return &fileOperationResult{Success: true}, nil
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
	m.nextHandle++
	h := m.nextHandle
	if m.openHandles == nil {
		m.openHandles = make(map[uint64]string)
	}
	if m.openBuffers == nil {
		m.openBuffers = make(map[uint64][]byte)
	}
	m.openHandles[h] = joinCD2Path(req.ParentPath, req.FileName)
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
	fullPath := m.openHandles[req.FileHandle]
	buf := append(m.openBuffers[req.FileHandle], req.Buffer...)
	m.openBuffers[req.FileHandle] = buf
	if req.CloseFile && fullPath != "" {
		if m.uploaded == nil {
			m.uploaded = make(map[string][]byte)
		}
		m.uploaded[fullPath] = buf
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
	fullPath := m.openHandles[req.FileHandle]
	if fullPath != "" {
		if m.uploaded == nil {
			m.uploaded = make(map[string][]byte)
		}
		m.uploaded[fullPath] = m.openBuffers[req.FileHandle]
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

	// Recursive within depth=2
	files, err := CollectResource(ctx, client, Entry{ID: "/root", Name: "root", IsDir: true}, 2)
	if err != nil || len(files) != 3 {
		t.Fatalf("CollectResource(depth=2) = (%d files, %v), want 3", len(files), err)
	}

	// Exceeding maxDepth=1 must return *StopRunError
	_, err = CollectResource(ctx, client, Entry{ID: "/root", Name: "root", IsDir: true}, 1)
	var stopErr *StopRunError
	if !errors.As(err, &stopErr) {
		t.Fatalf("expected *StopRunError on maxDepth exceeded, got %T (%v)", err, err)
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
	if err != nil || localSrc.LocalPath != localImg {
		t.Fatalf("expected LocalPath %q, got (%+v, %v)", localImg, localSrc, err)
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
