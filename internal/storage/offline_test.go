package storage

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/deadblue/elevengo/lowlevel/types"
	"github.com/deadblue/elevengo/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
)

func bencodeStr(s string) string {
	return fmt.Sprintf("%d:%s", len(s), s)
}

func TestTorrentToMagnetSingleAndMultiFile(t *testing.T) {
	// Single-file torrent with extra top-level metadata and non-canonical key order inside info
	// to prove SHA-1 hashes the exact raw info byte span without re-encoding.
	rawInfo := "d6:lengthi1048576e4:name" + bencodeStr("SSIS-001 HD.mp4") + "12:piece lengthi262144e6:pieces" + bencodeStr("0123456789abcdefghij") + "e"
	singleTorrent := []byte("d8:announce" + bencodeStr("http://tracker.example/announce") + "4:info" + rawInfo + "e")

	sum := sha1.Sum([]byte(rawInfo))
	wantHash := hex.EncodeToString(sum[:])

	magnet, name, hash, err := TorrentToMagnet(singleTorrent)
	if err != nil {
		t.Fatalf("TorrentToMagnet(single) error = %v", err)
	}
	if hash != wantHash || len(hash) != 40 || strings.ToLower(hash) != hash {
		t.Fatalf("hash = %q, want lowercase 40-hex %q", hash, wantHash)
	}
	if name != "SSIS-001 HD.mp4" {
		t.Fatalf("name = %q, want %q", name, "SSIS-001 HD.mp4")
	}
	parsed, err := url.Parse(magnet)
	if err != nil {
		t.Fatalf("url.Parse(%q) error = %v", magnet, err)
	}
	if parsed.Scheme != "magnet" || parsed.Query().Get("xt") != "urn:btih:"+wantHash || parsed.Query().Get("dn") != name {
		t.Fatalf("unexpected magnet URL: %q", magnet)
	}

	// Multi-file torrent preferring name.utf-8 over legacy name.
	multiInfo := "d5:filesld6:lengthi500e4:pathl" + bencodeStr("CD1") + bencodeStr("video.mp4") + "eed6:lengthi12e4:pathl" + bencodeStr("sub.srt") + "eee4:name" + bencodeStr("legacy_name") + "10:name.utf-8" + bencodeStr("中文合集") + "e"
	multiTorrent := []byte("d4:info" + multiInfo + "e")
	multiSum := sha1.Sum([]byte(multiInfo))
	wantMultiHash := hex.EncodeToString(multiSum[:])

	magnet2, name2, hash2, err := TorrentToMagnet(multiTorrent)
	if err != nil {
		t.Fatalf("TorrentToMagnet(multi) error = %v", err)
	}
	if hash2 != wantMultiHash || name2 != "中文合集" {
		t.Fatalf("multi mismatch: hash=%q want=%q name=%q", hash2, wantMultiHash, name2)
	}
	if !strings.HasPrefix(magnet2, "magnet:?xt=urn:btih:"+wantMultiHash+"&dn=") {
		t.Fatalf("unexpected multi magnet: %q", magnet2)
	}
}

func TestTorrentToMagnetRejectsMalformedBencode(t *testing.T) {
	cases := []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"too_large", bytes.Repeat([]byte{'a'}, MaxTorrentSize+1)},
		{"root_int", []byte("i42e")},
		{"root_list", []byte("l4:infoe")},
		{"missing_info", []byte("d3:foo3:bare")},
		{"info_not_dict", []byte("d4:info4:teste")},
		{"missing_name", []byte("d4:infod6:lengthi10eee")},
		{"empty_name", []byte("d4:infod4:name0:ee")},
		{"nul_in_name", []byte("d4:infod4:name3:a\x00bee")},
		{"both_length_and_files", []byte("d4:infod5:filesld6:lengthi1e4:pathl1:aeee6:lengthi1e4:name1:aee")},
		{"invalid_files_entry", []byte("d4:infod5:filesld6:lengthi1ee4:name1:aee")},
		{"truncated_dict", []byte("d4:infod4:name1:a")},
		{"trailing_bytes", []byte("d4:infod4:name1:aeeEXTRA")},
		{"leading_zero_int", []byte("d4:infod6:lengthi01e4:name1:aee")},
		{"negative_zero_int", []byte("d4:infod6:lengthi-0e4:name1:aee")},
		{"leading_zero_strlen", []byte("d04:infod4:name1:aee")},
		{"strlen_out_of_bounds", []byte("d4:infod4:name99:aee")},
		{"duplicate_keys", []byte("d4:infod4:name1:ae4:infod4:name1:bee")},
		{"deep_nesting", []byte(strings.Repeat("l", 70) + strings.Repeat("e", 70))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, _, err := TorrentToMagnet(tc.data); err == nil {
				t.Fatalf("TorrentToMagnet(%s) expected error, got nil", tc.name)
			}
		})
	}
}

func TestOfflineTaskJSONOmitsSpeedAndPeers(t *testing.T) {
	res := OfflineListResult{
		Tasks: []OfflineTask{
			{
				InfoHash:   "0123456789abcdef0123456789abcdef01234567",
				Name:       "sample.mp4",
				Size:       1024,
				Status:     1,
				StatusText: OfflineStatusRunning,
				Percent:    42.5,
				URL:        "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
				FileID:     "f1",
				DirID:      "d1",
				AddTime:    1700000000,
				UpdateTime: 1700000060,
			},
		},
		QuotaTotal:  100,
		QuotaRemain: 90,
		Backend:     "115",
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal error = %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal error = %v", err)
	}
	tasks := decoded["tasks"].([]any)
	taskObj := tasks[0].(map[string]any)
	for _, forbidden := range []string{"speed", "peers"} {
		if _, exists := taskObj[forbidden]; exists {
			t.Fatalf("OfflineTask JSON must not contain %q: %s", forbidden, raw)
		}
	}
	expectedKeys := []string{"info_hash", "name", "size", "status", "status_text", "percent", "url", "file_id", "dir_id", "add_time", "update_time"}
	if len(taskObj) != len(expectedKeys) {
		t.Fatalf("OfflineTask key count = %d, want %d (%s)", len(taskObj), len(expectedKeys), raw)
	}
	for _, k := range expectedKeys {
		if _, ok := taskObj[k]; !ok {
			t.Fatalf("missing key %q in OfflineTask JSON: %s", k, raw)
		}
	}
}

func TestCD2OfflineProtowireRoundTrip(t *testing.T) {
	addReq := cd2AddOfflineFileRequest{
		URLs:                 "magnet:?xt=urn:btih:abc\nhttps://example.com/a.mp4",
		ToFolder:             "/115/inbox",
		CheckFolderAfterSecs: 15,
	}
	var addOut cd2AddOfflineFileRequest
	if err := addOut.unmarshalWire(addReq.marshalWire()); err != nil || addOut != addReq {
		t.Fatalf("cd2AddOfflineFileRequest round-trip = (%+v, %v), want %+v", addOut, err, addReq)
	}

	// Build raw cd2OfflineFile including field 10 (peers) to confirm it is skipped cleanly.
	fileMsg := cd2OfflineFile{
		Name:        "movie.mp4",
		Size:        2048000,
		URL:         "magnet:?xt=urn:btih:deadbeef",
		Status:      2,
		InfoHash:    "deadbeef",
		FileID:      "fid-1",
		AddTime:     1700000100,
		ParentID:    "/115/inbox",
		PercentDone: 99.75,
	}
	fileBytes := fileMsg.marshalWire()
	fileBytes = protowire.AppendTag(fileBytes, 10, protowire.VarintType)
	fileBytes = protowire.AppendVarint(fileBytes, 99) // peers=99 must be ignored

	var listBytes []byte
	listBytes = protowire.AppendTag(listBytes, 1, protowire.BytesType)
	listBytes = protowire.AppendBytes(listBytes, fileBytes)
	statusBytes := (cd2OfflineStatus{Quota: 88, Total: 100}).marshalWire()
	listBytes = protowire.AppendTag(listBytes, 2, protowire.BytesType)
	listBytes = protowire.AppendBytes(listBytes, statusBytes)

	var listOut cd2OfflineFileListResult
	if err := listOut.unmarshalWire(listBytes); err != nil {
		t.Fatalf("cd2OfflineFileListResult.unmarshalWire error = %v", err)
	}
	if len(listOut.OfflineFiles) != 1 || listOut.OfflineFiles[0] != fileMsg {
		t.Fatalf("unmarshaled OfflineFiles = %+v, want %+v", listOut.OfflineFiles, fileMsg)
	}
	if listOut.Status == nil || listOut.Status.Quota != 88 || listOut.Status.Total != 100 {
		t.Fatalf("unmarshaled Status = %+v", listOut.Status)
	}

	rmReq := cd2RemoveOfflineFilesRequest{
		CloudName:      "115",
		CloudAccountID: "acc-1",
		DeleteFiles:    true,
		InfoHashes:     []string{"h1", "h2"},
		Path:           "/115",
	}
	var rmOut cd2RemoveOfflineFilesRequest
	if err := rmOut.unmarshalWire(rmReq.marshalWire()); err != nil ||
		rmOut.CloudName != rmReq.CloudName ||
		rmOut.CloudAccountID != rmReq.CloudAccountID ||
		rmOut.DeleteFiles != rmReq.DeleteFiles ||
		len(rmOut.InfoHashes) != 2 ||
		rmOut.Path != rmReq.Path {
		t.Fatalf("cd2RemoveOfflineFilesRequest round-trip = (%+v, %v)", rmOut, err)
	}
}

type mockCD2OfflineServer struct {
	mu           sync.Mutex
	listsByPath  map[string]cd2OfflineFileListResult
	listErrors   map[string]error
	cloudAPIs    []cd2CloudAPI
	cloudAPIsErr error
	added        []cd2AddOfflineFileRequest
	addResp      fileOperationResult
	addErr       error
	removed      []cd2RemoveOfflineFilesRequest
	removeErr    error
	cleared      []cd2ClearOfflineFileRequest
	clearErr     error
}

func startMockCD2OfflineServer(t *testing.T, m *mockCD2OfflineServer) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	gs := grpc.NewServer(grpc.ForceServerCodec(wireCodec{}))
	gs.RegisterService(&grpc.ServiceDesc{
		ServiceName: "clouddrive.CloudDriveFileSrv",
		HandlerType: (*any)(nil),
		Methods: []grpc.MethodDesc{
			{
				MethodName: "AddOfflineFiles",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req cd2AddOfflineFileRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					m.added = append(m.added, req)
					if m.addErr != nil {
						return nil, m.addErr
					}
					resp := m.addResp
					return &resp, nil
				},
			},
			{
				MethodName: "ListOfflineFilesByPath",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req cd2OfflineFileRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					if err, ok := m.listErrors[req.Path]; ok && err != nil {
						return nil, err
					}
					res := m.listsByPath[req.Path]
					return &res, nil
				},
			},
			{
				MethodName: "RemoveOfflineFiles",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req cd2RemoveOfflineFilesRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					m.removed = append(m.removed, req)
					if m.removeErr != nil {
						return nil, m.removeErr
					}
					return &fileOperationResult{Success: true}, nil
				},
			},
			{
				MethodName: "ClearOfflineFiles",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req cd2ClearOfflineFileRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					if m.clearErr != nil {
						return nil, m.clearErr
					}
					m.cleared = append(m.cleared, req)
					return &cd2Empty{}, nil
				},
			},
			{
				MethodName: "GetAllCloudApis",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req cd2Empty
					_ = dec(&req)
					m.mu.Lock()
					defer m.mu.Unlock()
					if m.cloudAPIsErr != nil {
						return nil, m.cloudAPIsErr
					}
					return &cd2CloudAPIList{APIs: m.cloudAPIs}, nil
				},
			},
		},
	}, m)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.GracefulStop)
	return lis.Addr().String()
}

func TestCd2ClientOfflineLifecycleAndErrors(t *testing.T) {
	srv := &mockCD2OfflineServer{
		cloudAPIs: []cd2CloudAPI{
			{Name: "115", UserName: "u1001", Path: "/115"},
		},
		listErrors: map[string]error{
			"/": status.Error(codes.InvalidArgument, "root is not a cloud folder"),
		},
		listsByPath: map[string]cd2OfflineFileListResult{
			"/115": {
				Status: &cd2OfflineStatus{Quota: 45, Total: 50},
				OfflineFiles: []cd2OfflineFile{
					{Name: "downloading.mp4", Size: 1000, URL: "magnet:?xt=urn:btih:h1", Status: 1, InfoHash: "h1", ParentID: "/115/inbox", AddTime: 100, PercentDone: 55.5},
					{Name: "finished.mp4", Size: 2000, URL: "magnet:?xt=urn:btih:h2", Status: 2, InfoHash: "h2", FileID: "fid-2", ParentID: "/115/inbox", AddTime: 200, PercentDone: 100},
					{Name: "errored.mp4", Size: 3000, URL: "magnet:?xt=urn:btih:h3", Status: 3, InfoHash: "h3", ParentID: "/115/inbox", AddTime: 300, PercentDone: 10},
				},
			},
		},
		addResp:  fileOperationResult{Success: true},
		clearErr: status.Error(codes.Unimplemented, "ClearOfflineFiles not implemented"),
	}
	addr := startMockCD2OfflineServer(t, srv)
	client, err := NewCd2Client(addr, "tok")
	if err != nil {
		t.Fatalf("NewCd2Client error = %v", err)
	}
	defer client.Close()

	ctx := context.Background()

	// 1. ListOfflineTasks probes /115 when "/" returns non-fatal error.
	res, err := client.ListOfflineTasks(ctx)
	if err != nil {
		t.Fatalf("ListOfflineTasks error = %v", err)
	}
	if res.Backend != "cd2" || res.QuotaTotal != 50 || res.QuotaRemain != 45 || len(res.Tasks) != 3 {
		t.Fatalf("unexpected ListOfflineTasks result: %+v", res)
	}
	if res.Tasks[0].StatusText != OfflineStatusRunning || res.Tasks[1].StatusText != OfflineStatusDone || res.Tasks[2].StatusText != OfflineStatusFailed {
		t.Fatalf("unexpected status mapping: %+v", res.Tasks)
	}

	// 2. AddOfflineURLs joins URLs with \n and extracts magnet hash when ResultFilePaths is empty.
	hashes, err := client.AddOfflineURLs(ctx, []string{
		"magnet:?xt=urn:btih:0123456789ABCDEF0123456789ABCDEF01234567",
		"https://example.com/file.mp4",
	}, "/115/inbox")
	if err != nil {
		t.Fatalf("AddOfflineURLs error = %v", err)
	}
	if len(hashes) != 1 || hashes[0] != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("AddOfflineURLs hashes = %v", hashes)
	}
	srv.mu.Lock()
	addedReq := srv.added[0]
	srv.mu.Unlock()
	if addedReq.ToFolder != "/115/inbox" || !strings.Contains(addedReq.URLs, "\nhttps://example.com/file.mp4") {
		t.Fatalf("unexpected AddOfflineFileRequest: %+v", addedReq)
	}

	// 3. ClearOfflineTasks falls back to ListOfflineTasks + RemoveOfflineFiles when ClearOfflineFiles is Unimplemented.
	if err := client.ClearOfflineTasks(ctx, "done"); err != nil {
		t.Fatalf("ClearOfflineTasks(done) error = %v", err)
	}
	srv.mu.Lock()
	if len(srv.removed) != 1 || len(srv.removed[0].InfoHashes) != 1 || srv.removed[0].InfoHashes[0] != "h2" || srv.removed[0].CloudName != "115" {
		t.Fatalf("unexpected fallback RemoveOfflineFiles call: %+v", srv.removed)
	}
	srv.mu.Unlock()

	// 4. DeleteOfflineTasks passes deleteFiles flag.
	if err := client.DeleteOfflineTasks(ctx, []string{"h1", "h3"}, true); err != nil {
		t.Fatalf("DeleteOfflineTasks error = %v", err)
	}
	srv.mu.Lock()
	lastRm := srv.removed[len(srv.removed)-1]
	srv.mu.Unlock()
	if !lastRm.DeleteFiles || len(lastRm.InfoHashes) != 2 {
		t.Fatalf("unexpected DeleteOfflineTasks request: %+v", lastRm)
	}

	// 5. Direct ClearOfflineFiles RPC path (when ClearOfflineFiles is implemented).
	srv.mu.Lock()
	srv.clearErr = nil
	srv.mu.Unlock()
	if err := client.ClearOfflineTasks(ctx, "failed"); err != nil {
		t.Fatalf("ClearOfflineTasks(failed direct) error = %v", err)
	}
	srv.mu.Lock()
	if len(srv.cleared) != 1 || srv.cleared[0].Filter != 2 || srv.cleared[0].CloudName != "115" {
		t.Fatalf("unexpected direct ClearOfflineFiles call: %+v", srv.cleared)
	}
	srv.mu.Unlock()

	// 6. Unimplemented RPC must return explicit Chinese *StopRunError.
	srv.mu.Lock()
	srv.addErr = status.Error(codes.Unimplemented, "method AddOfflineFiles not implemented")
	srv.mu.Unlock()
	_, err = client.AddOfflineURLs(ctx, []string{"https://example.com/a.mp4"}, "/115")
	var stopErr *StopRunError
	if !errors.As(err, &stopErr) || !strings.Contains(err.Error(), "未实现") {
		t.Fatalf("expected Chinese Unimplemented StopRunError, got %v", err)
	}

	// 6. Canceled context returns *StopRunError immediately.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ListOfflineTasks(cctx); !errors.As(err, &stopErr) {
		t.Fatalf("expected StopRunError on canceled ctx, got %v", err)
	}
}

func TestP115OfflineStatusMappingAndMockHTTP(t *testing.T) {
	// Status mapping and percent clamping.
	cases := []struct {
		status  int
		percent float64
		want    string
		wantPct float64
	}{
		{-1, -5, OfflineStatusFailed, 0},
		{0, 0, OfflineStatusRunning, 0},
		{1, 66.6, OfflineStatusRunning, 66.6},
		{2, 120, OfflineStatusDone, 100},
		{1, math.NaN(), OfflineStatusRunning, 0},
	}
	for _, tc := range cases {
		mapped := mapP115TaskInfo(&types.TaskInfo{
			InfoHash:   "h",
			Name:       "n",
			Status:     tc.status,
			Percent:    tc.percent,
			AddTime:    10,
			UpdateTime: 20,
			DirId:      "777",
			FileId:     "999",
		})
		if mapped.StatusText != tc.want || mapped.Percent != tc.wantPct || mapped.AddTime != 10 || mapped.UpdateTime != 20 || mapped.DirID != "777" {
			t.Fatalf("mapP115TaskInfo(%d, %v) = %+v, want status=%q pct=%v", tc.status, tc.percent, mapped, tc.want, tc.wantPct)
		}
	}

	var calls []string
	var lastBody string
	tr := &mock115Transport{
		handler: func(req *http.Request, body string) (int, string) {
			calls = append(calls, req.URL.Path+"?"+req.URL.RawQuery)
			lastBody = body
			switch req.URL.Path {
			case "/app/uploadinfo":
				return 200, `{"state":true,"errno":0,"user_id":1001,"userkey":"ukey"}`
			case "/":
				return 200, `{"state":true,"data":{"user_id":1001,"user_name":"tester","vip":1}}`
			case "/files/getid":
				return 200, `{"state":false,"errno":99,"error":"dir not found"}`
			case "/lixian/":
				ac := req.URL.Query().Get("ac")
				switch ac {
				case "task_lists":
					if req.URL.Query().Get("page") == "1" {
						return 200, `{"state":true,"page":1,"page_count":2,"page_row":1,"total":100,"quota":87,"count":2,"tasks":[{"info_hash":"h1","name":"one.mp4","size":111,"status":1,"percentDone":45.5,"url":"magnet:?xt=urn:btih:h1","add_time":1700000001,"last_update":1700000010,"wp_path_id":"777"}]}`
					}
					return 200, `{"state":true,"page":2,"page_count":2,"page_row":1,"total":100,"quota":87,"count":2,"tasks":[{"info_hash":"h2","name":"two.mp4","size":222,"status":2,"percentDone":100,"url":"magnet:?xt=urn:btih:h2","file_id":"f2","add_time":1700000002,"last_update":1700000020,"wp_path_id":"777"}]}`
				case "task_del", "task_clear":
					return 200, `{"state":true}`
				}
			}
			return 404, `{"state":false}`
		},
	}

	client, err := NewP115Client(
		"UID=1001_A1_1700000000; CID=c1; SEID=s1",
		option.Agent().WithHttpClient(tr).WithVersion("27.0.5.7"),
	)
	if err != nil {
		t.Fatalf("NewP115Client error = %v", err)
	}
	ctx := context.Background()

	listRes, err := client.ListOfflineTasks(ctx)
	if err != nil {
		t.Fatalf("P115 ListOfflineTasks error = %v", err)
	}
	if listRes.Backend != "115" || listRes.QuotaTotal != 100 || listRes.QuotaRemain != 87 || len(listRes.Tasks) != 2 {
		t.Fatalf("unexpected P115 ListOfflineTasks result: %+v", listRes)
	}
	if listRes.Tasks[0].StatusText != OfflineStatusRunning || listRes.Tasks[1].StatusText != OfflineStatusDone || listRes.Tasks[1].FileID != "f2" {
		t.Fatalf("unexpected P115 tasks: %+v", listRes.Tasks)
	}

	if err := client.DeleteOfflineTasks(ctx, []string{"h1", "h2"}, true); err != nil {
		t.Fatalf("DeleteOfflineTasks error = %v", err)
	}
	formVals, _ := url.ParseQuery(lastBody)
	if formVals.Get("flag") != "1" || formVals.Get("hash[0]") != "h1" || formVals.Get("hash[1]") != "h2" {
		t.Fatalf("unexpected DeleteOfflineTasks form body: %q", lastBody)
	}

	for scope, wantFlag := range map[string]string{
		"done":    "0",
		"all":     "1",
		"failed":  "2",
		"running": "3",
	} {
		if err := client.ClearOfflineTasks(ctx, scope); err != nil {
			t.Fatalf("ClearOfflineTasks(%s) error = %v", scope, err)
		}
		vals, _ := url.ParseQuery(lastBody)
		if vals.Get("flag") != wantFlag {
			t.Fatalf("ClearOfflineTasks(%s) flag = %q, want %q", scope, vals.Get("flag"), wantFlag)
		}
	}

	var stopErr *StopRunError
	if err := client.ClearOfflineTasks(ctx, "invalid"); !errors.As(err, &stopErr) {
		t.Fatalf("expected StopRunError on invalid scope, got %v", err)
	}

	// Empty URLs shortcut returns empty slice without RPC.
	if hashes, err := client.AddOfflineURLs(ctx, []string{"  ", ""}, "777"); err != nil || len(hashes) != 0 {
		t.Fatalf("AddOfflineURLs(empty) = (%v, %v)", hashes, err)
	}
	// ResolveDir failure prevents AddOfflineURLs and returns StopRunError.
	if _, err := client.AddOfflineURLs(ctx, []string{"magnet:?xt=urn:btih:abc"}, "/MissingDir"); !errors.As(err, &stopErr) {
		t.Fatalf("expected StopRunError on ResolveDir failure, got %v", err)
	}
	// Upstream failure in AddOfflineURLs wraps in StopRunError.
	if _, err := client.AddOfflineURLs(ctx, []string{"magnet:?xt=urn:btih:abc"}, "777"); !errors.As(err, &stopErr) {
		t.Fatalf("expected StopRunError on OfflineAddUrl failure, got %v", err)
	}
	// Canceled ctx returns StopRunError.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ListOfflineTasks(cctx); !errors.As(err, &stopErr) {
		t.Fatalf("expected StopRunError on canceled ctx, got %v", err)
	}
}

func TestExtractMagnetInfoHash(t *testing.T) {
	hexHash := "0123456789abcdef0123456789abcdef01234567"
	if got := ExtractMagnetInfoHash("magnet:?xt=urn:btih:" + strings.ToUpper(hexHash) + "&dn=test"); got != hexHash {
		t.Fatalf("hex ExtractMagnetInfoHash = %q, want %q", got, hexHash)
	}
	rawBytes, _ := hex.DecodeString(hexHash)
	b32Hash := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(rawBytes)
	if got := ExtractMagnetInfoHash("magnet:?xt=urn:btih:" + b32Hash); got != hexHash {
		t.Fatalf("base32 ExtractMagnetInfoHash = %q, want %q", got, hexHash)
	}
	if got := ExtractMagnetInfoHash("https://example.com/a.mp4"); got != "" {
		t.Fatalf("non-magnet ExtractMagnetInfoHash = %q, want empty", got)
	}
}
